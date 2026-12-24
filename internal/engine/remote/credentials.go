package remote

import (
	"crypto/sha256"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/zalando/go-keyring"
	"golang.org/x/net/idna"
)

type endpoint struct {
	raw, scheme, host, addr, path, username string
}

func parseEndpoint(raw, username string) (endpoint, error) {
	bad := engine.ProblemFor("auth", "请使用不含账号、密码及查询参数的 FTP、FTPS 或 SFTP 文件地址")
	scheme, _, _ := strings.Cut(strings.TrimSpace(raw), ":")
	u, err := task.ParseSource(raw)
	if err != nil || (u.Scheme != "ftp" && u.Scheme != "ftps" && u.Scheme != "sftp") ||
		!strings.EqualFold(scheme, u.Scheme) || strings.Contains(raw, "#") || u.ForceQuery {
		return endpoint{}, bad
	}
	if len(username) > 256 || strings.IndexFunc(username, unicode.IsControl) >= 0 ||
		(username != "" || u.Scheme == "sftp") && strings.TrimSpace(username) == "" {
		return endpoint{}, engine.ProblemFor("auth", "请提供有效的登录账号")
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return endpoint{}, bad
		}
		host = ip.String()
	} else {
		host, err = idna.Lookup.ToASCII(host)
		host = strings.TrimSuffix(strings.ToLower(host), ".")
		if err != nil || host == "" || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
			return endpoint{}, bad
		}
	}
	port := "21" // ftps:// uses explicit AUTH TLS, not implicit TLS.
	if u.Scheme == "sftp" {
		port = "22"
	}
	if u.Port() != "" {
		p, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || p == 0 {
			return endpoint{}, bad
		}
		port = strconv.FormatUint(p, 10)
	}
	return endpoint{raw: u.String(), scheme: u.Scheme, host: host, addr: net.JoinHostPort(host, port), path: u.Path, username: username}, nil
}

// Include the exact username in the hash: some credential managers compare
// their target names case-insensitively, while a remote account need not.
func (ep endpoint) service() string {
	return fmt.Sprintf("DownPlus:%s://%s/%x", ep.scheme, ep.addr, sha256.Sum256([]byte(ep.username)))
}

func validPassword(s string) bool { return s != "" && !strings.ContainsAny(s, "\x00\r\n") }

// SetPassword stores a named account in the system keyring. Paths on the same
// origin share credentials; plaintext FTP and explicit FTPS never do.
func SetPassword(raw, username, password string) error {
	ep, err := parseEndpoint(raw, username)
	if err != nil {
		return err
	}
	if username == "" || !validPassword(password) {
		return engine.ProblemFor("auth", "请输入有效的账号和密码")
	}
	if err := keyring.Set(ep.service(), ep.username, password); err != nil {
		return engine.ProblemFor("auth", "密码无法保存到系统密钥环，请检查密钥环及密码长度")
	}
	return nil
}

func (ep endpoint) password() (string, error) {
	if ep.username == "" && ep.scheme != "sftp" {
		return "anonymous@", nil
	}
	password, err := keyring.Get(ep.service(), ep.username)
	if err != nil || !validPassword(password) {
		return "", engine.ProblemFor("auth", "无法从系统密钥环读取密码，请检查账号并重新保存密码")
	}
	return password, nil
}
