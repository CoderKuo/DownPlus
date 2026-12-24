package sources

import (
	"context"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"net"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"downplus/internal/task"
)

const maxMirrors = 8

var (
	errFilename   = errors.New("资源文件名无效，请勿包含目录、设备名或特殊字符")
	errDigest     = errors.New("资源的完整文件校验值无效、冲突或不受支持")
	bucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
)

// validName applies the same portable restrictions to untrusted manifest
// names and to individual components of a local cloud path.
func validName(s string) bool {
	if s == "" || len(s) > 210 || strings.TrimSpace(s) != s || strings.HasSuffix(s, ".") ||
		!filepath.IsLocal(s) || strings.ContainsAny(s, `<>:"/\|?*`) || !validText(s) {
		return false
	}
	stem, _, _ := strings.Cut(strings.ToUpper(s), ".")
	switch strings.TrimSpace(stem) {
	case "CON", "CONIN$", "CONOUT$", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return true
}

func safePath(u *url.URL) bool {
	if strings.ContainsAny(u.Path, `\%`) || strings.Contains(u.Path, "//") || !validText(u.Path) {
		return false
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func s3URL(u *url.URL) (*url.URL, error) {
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || !bucketPattern.MatchString(u.Host) ||
		net.ParseIP(u.Host) != nil || strings.Contains(u.Host, "..") || !safePath(u) || u.Path == "" || strings.HasSuffix(u.Path, "/") {
		return nil, errors.New("请输入公开的 s3://存储桶/对象地址；授权链接请使用云文件操作")
	}
	if strings.Contains(u.Host, ".") {
		// The wildcard TLS certificate doesn't match dotted bucket names.
		return httpURL("https://s3.amazonaws.com/" + u.Host + u.EscapedPath())
	}
	return httpURL("https://" + u.Host + ".s3.amazonaws.com" + u.EscapedPath())
}

// Resolve performs no background delegation and never queues a task itself.
// Mirror URLs must be reviewed as part of the user's batch authorisation.
func (m *Manager) Resolve(ctx context.Context, raw string) ([]task.Input, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw = strings.TrimSpace(raw)
	if len(raw) > maxURL || !validText(raw) {
		return nil, errURL
	}
	if strings.HasPrefix(strings.ToLower(raw), "ed2k://") {
		return m.resolveED2K(ctx, raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errURL
	}
	switch u.Scheme {
	case "s3":
		u, err = s3URL(u)
	case "webdavs", "webdav":
		if u.Scheme == "webdav" && loopback(u) {
			u.Scheme = "http"
		} else {
			u.Scheme = "https"
		}
		if !safePath(u) || u.Path == "" || strings.HasSuffix(u.Path, "/") {
			return nil, errURL
		}
		u, err = publicURL(u.String())
	case "http", "https":
		if strings.EqualFold(path.Ext(u.Path), ".meta4") {
			// The manifest URL itself is never a task or a mirror. Do not
			// propagate its transient query string when resolving references.
			u, err = httpURL(raw)
			if err != nil {
				return nil, err
			}
			if _, err := publicURL(raw); err != nil && u.Scheme != "https" && !loopback(u) {
				return nil, errPrivate
			}
			return m.resolveMetalink(ctx, u)
		}
		u, err = publicURL(raw)
	default:
		return nil, errors.New("仅支持 HTTP(S)、Metalink、公开云对象或附带 HTTP 来源的 ED2K 链接")
	}
	if err != nil {
		return nil, err
	}
	return []task.Input{{URL: u.String()}}, nil
}

type metalink struct {
	XMLName xml.Name    `xml:"metalink"`
	Files   []metalFile `xml:"file"`
}

type metalFile struct {
	Name string `xml:"name,attr"`
	URLs []struct {
		Priority *int   `xml:"priority,attr"`
		Value    string `xml:",chardata"`
	} `xml:"url"`
	Hashes []struct {
		Type  string `xml:"type,attr"`
		Value string `xml:",chardata"`
	} `xml:"hash"`
}

func (m *Manager) resolveMetalink(parent context.Context, u *url.URL) ([]task.Input, error) {
	ctx, cancel := context.WithTimeout(parent, metadataTimeout)
	defer cancel()
	if err := m.acquire(ctx); err != nil {
		return nil, err
	}
	defer m.release()
	var doc metalink
	if err := m.getXML(ctx, u, &doc); err != nil {
		return nil, err
	}
	u.RawQuery, u.ForceQuery = "", false
	if doc.XMLName.Space != "" && doc.XMLName.Space != "urn:ietf:params:xml:ns:metalink" || len(doc.Files) == 0 || len(doc.Files) > 100 {
		return nil, errData
	}
	out := make([]task.Input, 0, len(doc.Files))
	names := make(map[string]bool)
	for _, f := range doc.Files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := strings.ToLower(f.Name)
		if !validName(f.Name) || names[key] {
			return nil, errFilename
		}
		names[key] = true
		in := task.Input{Name: f.Name, SameOriginOnly: true}
		if err := f.digests(&in); err != nil {
			return nil, err
		}
		if err := f.mirrors(&in, u); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, nil
}

func (f metalFile) digests(in *task.Input) error {
	for _, hash := range f.Hashes {
		var field *string
		var size int
		switch strings.ToLower(strings.TrimSpace(hash.Type)) {
		case "sha-256", "sha256":
			field, size = &in.ExpectedSHA256, 32
		case "sha-512", "sha512":
			field, size = &in.ExpectedSHA512, 64
		default:
			continue
		}
		v := strings.ToLower(strings.TrimSpace(hash.Value))
		b, err := hex.DecodeString(v)
		if err != nil || len(b) != size || *field != "" && *field != v {
			return errDigest
		}
		*field = v
	}
	if len(f.Hashes) != 0 && in.ExpectedSHA256 == "" && in.ExpectedSHA512 == "" {
		return errDigest
	}
	return nil
}

// Never expand a manifest's scope to a different local endpoint. External
// DNS mirror names are returned for review only, not contacted by Resolve.
func allowedMirror(base, u *url.URL) bool {
	if origin(base) == origin(u) {
		return true
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsGlobalUnicast() && !ip.IsPrivate()
	}
	if !strings.Contains(host, ".") || strings.Trim(host, "0123456789.") == "" {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return true
}

func (f metalFile) mirrors(in *task.Input, base *url.URL) error {
	if len(f.URLs) == 0 || len(f.URLs) > 128 {
		return errData
	}
	priority := func(i int) int {
		if p := f.URLs[i].Priority; p != nil {
			return *p
		}
		return 999999
	}
	for i := range f.URLs {
		if p := priority(i); p < 1 || p > 999999 {
			return errData
		}
	}
	sort.SliceStable(f.URLs, func(i, j int) bool { return priority(i) < priority(j) })
	seen := make(map[string]bool)
	for _, mirror := range f.URLs {
		u, err := publicReference(base, mirror.Value)
		if err != nil || !allowedMirror(base, u) || task.Protocol(u.String()) != "http" || u.String() == base.String() {
			continue
		}
		if seen[u.String()] {
			continue
		}
		seen[u.String()] = true
		if in.URL == "" {
			in.URL = u.String()
		} else {
			in.Mirrors = append(in.Mirrors, u.String())
		}
		if len(in.Mirrors) == maxMirrors {
			break
		}
	}
	if in.URL == "" {
		return errors.New("Metalink 文件没有可用的公开 HTTP(S) 镜像")
	}
	return nil
}
