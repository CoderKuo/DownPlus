// Package update checks and stages signed native installers. It never patches
// the running executable, writes to the install directory, or installs silently.
package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// Official builds may pin these two strings with linker -X flags. No URL,
// signing key or trust-on-first-use fallback is provided by development builds.
var feedBaseURL, publicKeyBase64 string

var (
	ErrDisabled     = errors.New("未配置可信的更新服务或不支持当前平台")
	ErrNoUpdate     = errors.New("没有更新的版本")
	ErrUnauthorized = errors.New("安装更新需要用户明确确认")
	errManifest     = errors.New("更新清单无效或签名校验失败")
	errIntegrity    = errors.New("更新包长度或 SHA-256 校验失败")
	errTransport    = errors.New("更新服务请求失败或响应不符合安全要求")
)

const (
	manifestLimit  = 64 << 10
	packageLimit   = 256 << 20
	signatureScope = "DownPlus/update/v1\x00"
)

// Release exposes only presentation data. Retain the original value in Go;
// round-tripping version and notes through a UI does not confer install rights.
type Release struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
	current string
	proof   []byte
}

// <base>/<GOOS>/<GOARCH>/latest.json contains two standard-base64 fields.
// Ed25519 signs signatureScope followed by the exact UTF-8 manifest JSON bytes.
// The companion installer is in the same directory; the feed cannot supply URLs.
type envelope struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}

type manifest struct {
	Version string    `json:"version"`
	Notes   string    `json:"notes"`
	OS      string    `json:"os"`
	Arch    string    `json:"arch"`
	Size    int64     `json:"size"`
	SHA256  string    `json:"sha256"`
	Expires time.Time `json:"expires"`
}

func (m manifest) filename() string {
	ext := map[string]string{"windows": ".exe", "darwin": ".pkg", "linux": ".deb"}[m.OS]
	return "DownPlus-" + m.Version + "-" + m.OS + "-" + m.Arch + ext
}

type source struct {
	base string
	key  ed25519.PublicKey
}

func newSource(base, key string) source {
	if (runtime.GOOS != "windows" && runtime.GOOS != "darwin" && runtime.GOOS != "linux") ||
		(runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return source{}
	}
	k, err := base64.StdEncoding.Strict().DecodeString(key)
	if err != nil || len(k) != ed25519.PublicKeySize || bytes.Equal(k, make([]byte, ed25519.PublicKeySize)) {
		return source{}
	}
	u, err := url.Parse(strings.TrimSuffix(base, "/"))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(base, "?#%\\") || (u.Path != "" && path.Clean(u.Path) != u.Path) {
		return source{}
	}
	return source{base: u.JoinPath(runtime.GOOS, runtime.GOARCH).String() + "/", key: k}
}

func configured() source { return newSource(feedBaseURL, publicKeyBase64) }

// Enabled reports whether this build can check for updates without doing I/O.
func Enabled() bool { return configured().key != nil }

// Check returns only a newer, unexpired release for the current platform.
func Check(ctx context.Context, client *http.Client, current string) (Release, error) {
	return configured().check(ctx, client, current)
}

func (s source) check(ctx context.Context, client *http.Client, current string) (Release, error) {
	if s.key == nil {
		return Release{}, ErrDisabled
	}
	if parseVersion(current) == nil {
		return Release{}, errors.New("当前版本号无效")
	}
	body, err := s.get(ctx, client, "latest.json", manifestLimit, 20*time.Second)
	if err != nil {
		return Release{}, err
	}
	defer body.Close()
	proof, err := io.ReadAll(io.LimitReader(body, manifestLimit+1))
	if err != nil {
		return Release{}, err
	}
	m, err := s.verify(proof, current)
	if err != nil {
		return Release{}, err
	}
	return Release{Version: m.Version, Notes: m.Notes, current: current, proof: proof}, nil
}

func decode(data []byte, v any) bool {
	if !utf8.Valid(data) || !json.Valid(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil
}

func (s source) verify(proof []byte, current string) (manifest, error) {
	if s.key == nil {
		return manifest{}, ErrDisabled
	}
	var e envelope
	var m manifest
	if len(proof) > manifestLimit || !decode(proof, &e) ||
		!ed25519.Verify(s.key, append([]byte(signatureScope), e.Payload...), e.Signature) || !decode(e.Payload, &m) {
		return manifest{}, errManifest
	}
	digest, err := hex.DecodeString(m.SHA256)
	next, prev := parseVersion(m.Version), parseVersion(current)
	if next == nil || prev == nil || err != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != m.SHA256 ||
		m.Size <= 0 || m.Size > packageLimit || !m.Expires.After(time.Now()) {
		return manifest{}, errManifest
	}
	if m.OS != runtime.GOOS || m.Arch != runtime.GOARCH {
		return manifest{}, errors.New("更新包与当前操作系统或架构不匹配")
	}
	if !newer(next, prev) {
		return manifest{}, ErrNoUpdate
	}
	return m, nil
}

func (s source) recheck(r Release) (manifest, error) {
	m, err := s.verify(r.proof, r.current)
	if err != nil {
		return manifest{}, err
	}
	if m.Version != r.Version || m.Notes != r.Notes {
		return manifest{}, errManifest
	}
	return m, nil
}

// Keep the caller's proxy/CA configuration and shorter timeout, but never
// forward cookies, follow redirects, relax TLS, or decode compressed bodies.
func (s source) get(ctx context.Context, client *http.Client, name string, limit int64, timeout time.Duration) (io.ReadCloser, error) {
	c := http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	if client != nil {
		c.Transport = client.Transport
		if client.Timeout > 0 {
			c.Timeout = min(c.Timeout, client.Timeout)
		}
	}
	if t, ok := c.Transport.(*http.Transport); ok && t.TLSClientConfig != nil && t.TLSClientConfig.InsecureSkipVerify {
		return nil, errTransport
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+name, nil)
	if err != nil {
		return nil, errTransport
	}
	req.Header.Set("Accept-Encoding", "identity")
	res, err := c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errTransport
	}
	if res.StatusCode != http.StatusOK || res.TLS == nil || len(res.TLS.VerifiedChains) == 0 || res.ContentLength > limit ||
		res.Header.Get("Content-Range") != "" || (res.Header.Get("Content-Encoding") != "" && res.Header.Get("Content-Encoding") != "identity") {
		res.Body.Close()
		return nil, errTransport
	}
	return res.Body, nil
}
