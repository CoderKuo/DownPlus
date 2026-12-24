// Package sources resolves explicitly supplied resources and delivers public
// feed items to the task manager. Authenticated transfers do not create tasks:
// a presigned URL must not appear in the queue, on disk, or in an error.
package sources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"downplus/internal/task"
	"github.com/zalando/go-keyring"
)

const (
	maxURL          = 16 << 10
	maxXML          = 2 << 20
	metadataTimeout = 30 * time.Second
)

var (
	errURL     = errors.New("请使用有效的 HTTP(S) 地址，不要在地址中填写账号或密码")
	errPrivate = errors.New("不能保存含授权参数的地址，请通过云文件操作使用临时授权链接")
	errSize    = errors.New("资源超过大小限制")
	errData    = errors.New("资源格式错误或超出解析限制")
	errIO      = errors.New("读取或写入失败，请检查连接、磁盘空间和目录权限")
	errTarget  = errors.New("目标已存在，未覆盖原文件")
)

type Manager struct {
	client *http.Client
	create func(task.Input) error
	lookup func(string, string) (string, error)
	slots  chan struct{}
	keys   chan struct{}

	mu       sync.Mutex
	dir      string
	feeds    map[string]*feedState
	wake     chan struct{}
	running  bool
	interval time.Duration
}

// New borrows the transport, not cookies or redirect permissions. Redirects
// are never implicit authorization for a new endpoint, path or HTTP method.
func New(dataDir string, client *http.Client, create func(task.Input) error) (*Manager, error) {
	if dataDir == "" {
		return nil, errStorage
	}
	if client == nil {
		client = http.DefaultClient
	}
	dir, err := filepath.Abs(filepath.Join(dataDir, "subscriptions"))
	if err != nil || os.MkdirAll(dir, 0700) != nil {
		return nil, errStorage
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return nil, errStorage
	}
	m := &Manager{
		client: &http.Client{Transport: client.Transport, Timeout: client.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		create: create, lookup: keyring.Get, slots: make(chan struct{}, 4), keys: make(chan struct{}, 1),
		dir: dir, feeds: make(map[string]*feedState), wake: make(chan struct{}, 1), interval: 30 * time.Minute,
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

// All network operations share the same budget, including manual polls.
func (m *Manager) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case m.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) release() { <-m.slots }

func fingerprint(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func validText(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) == -1
}

func httpURL(raw string) (*url.URL, error) {
	if len(raw) > maxURL || !validText(raw) || strings.ContainsAny(raw, "\\#") || strings.TrimSpace(raw) != raw {
		return nil, errURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		strings.HasSuffix(u.Host, ":") || strings.Contains(u.Host, "%") || !validText(u.Path) || strings.Contains(u.Path, `\`) {
		return nil, errURL
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil, errURL
		}
	}
	return u, nil
}

func origin(u *url.URL) string {
	host := strings.ToLower(u.Host)
	if u.Scheme == "https" && u.Port() == "443" || u.Scheme == "http" && u.Port() == "80" {
		host = strings.TrimSuffix(host, ":"+u.Port())
	}
	return u.Scheme + "://" + host
}

// Permit public selectors, never arbitrary query strings in persistent data.
// Unknown parameters (including vendor-specific signatures) fail closed.
func publicURL(raw string) (*url.URL, error) {
	u, err := httpURL(raw)
	if err != nil {
		return nil, err
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, errPrivate
	}
	for k, values := range q {
		switch strings.ToLower(k) {
		case "id", "v", "version", "file", "download", "format", "type", "feed", "page", "category", "lang":
		default:
			return nil, errPrivate
		}
		for _, v := range values {
			if len(v) > 128 || strings.ContainsAny(v, "?&=;%#@:") || !validText(v) {
				return nil, errPrivate
			}
		}
	}
	u.Host = strings.TrimPrefix(origin(u), u.Scheme+"://")
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

func loopback(u *url.URL) bool { return net.ParseIP(u.Hostname()).IsLoopback() }

func publicReference(base *url.URL, value string) (*url.URL, error) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxURL || strings.HasPrefix(value, "#") {
		return nil, errURL
	}
	u, err := base.Parse(value)
	if err != nil {
		return nil, errURL
	}
	u.Fragment, u.RawFragment = "", ""
	return publicURL(u.String())
}

func request(ctx context.Context, method string, u *url.URL, body io.Reader) (*http.Request, error) {
	r, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, errURL
	}
	r.Header.Set("Accept-Encoding", "identity")
	return r, nil
}

func (m *Manager) send(r *http.Request, allowed ...int) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	resp, err := m.client.Do(r)
	if err != nil {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("无法连接已授权的资源服务器，请检查地址或网络")
	}
	for _, code := range allowed {
		if code == resp.StatusCode {
			if enc := resp.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") || resp.Header.Get("Content-Range") != "" {
				resp.Body.Close()
				return nil, errors.New("服务器返回了编码或范围不符的数据")
			}
			return resp, nil
		}
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusPreconditionFailed {
		return nil, errors.New("远端目标已存在或资源已变化，操作已停止")
	}
	return nil, fmt.Errorf("资源服务器返回 HTTP %d", resp.StatusCode)
}

// Bound the decoded input as well as the number of XML elements. A preflight
// scan also rejects DTDs, multiple roots and trailing garbage before delivery.
func decodeXML(ctx context.Context, r io.Reader, out any) error {
	b, err := io.ReadAll(io.LimitReader(r, maxXML+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return errIO
	}
	if len(b) > maxXML {
		return errSize
	}
	b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
	d := xml.NewDecoder(bytes.NewReader(b))
	depth, roots, count := 0, 0, 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		t, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errData
		}
		switch v := t.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
			}
			depth++
			count++
			if depth > 48 || count > 24000 || roots > 1 || len(v.Attr) > 64 {
				return errData
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(v)) != 0 {
				return errData
			}
		case xml.Directive:
			return errData
		}
	}
	if roots != 1 || xml.Unmarshal(b, out) != nil {
		return errData
	}
	return ctx.Err()
}

func (m *Manager) getXML(ctx context.Context, u *url.URL, out any) error {
	r, err := request(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := m.send(r, http.StatusOK)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength > maxXML {
		return errSize
	}
	return decodeXML(ctx, resp.Body, out)
}
