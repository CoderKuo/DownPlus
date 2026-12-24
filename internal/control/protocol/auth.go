package protocol

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const TokenName = "access.token"

func DefaultDataDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "DownPlus", "daemon"), nil
}

var errToken = errors.New("令牌文件应为私有的普通文件，包含 32 字节随机数的 64 位十六进制编码")

func ValidToken(token string) bool {
	if len(token) != 64 {
		return false
	}
	decoded, err := hex.DecodeString(token)
	if err != nil {
		return false
	}
	// Reject placeholder keys (all zeros or a repeated short pattern). This
	// does not replace generating real random bytes for externally supplied keys.
	var seen [256]bool
	distinct := 0
	for _, b := range decoded {
		if !seen[b] {
			seen[b] = true
			distinct++
		}
	}
	return distinct >= 16
}

// LoadToken creates a fresh 256-bit token only when explicitly asked to do so.
// Never repair or replace an existing file, even an empty or invalid one.
func LoadToken(name string, create bool) (string, error) {
	if create {
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			var b [32]byte
			var token string
			for !ValidToken(token) {
				rand.Read(b[:])
				token = hex.EncodeToString(b[:])
			}
			_, writeErr := io.WriteString(f, token+"\n")
			if closeErr := f.Close(); writeErr != nil || closeErr != nil {
				return "", errToken
			}
			return token, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", errToken
		}
	}
	st, err := os.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 128 || runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		return "", errToken
	}
	f, err := os.Open(name)
	if err != nil {
		return "", errToken
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) {
		return "", errToken
	}
	data, err := io.ReadAll(io.LimitReader(f, 129))
	token := strings.TrimSpace(string(data))
	if err != nil || len(data) > 128 || !ValidToken(token) {
		return "", errToken
	}
	return token, nil
}

// Origin accepts only a bare server origin. DNS names must use authenticated TLS,
// including 'localhost'; plain HTTP is limited to numeric loopback addresses.
func Origin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	invalid := errors.New("服务地址应为 HTTPS 源或数字回环 HTTP 源，不含路径、参数和用户信息")
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.Path != "" || u.String() != raw || strings.ContainsAny(raw, "?#%\\") || strings.HasSuffix(u.Host, ":") {
		return nil, invalid
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 || p != strconv.Itoa(int(n)) {
			return nil, invalid
		}
	}
	if u.Scheme != "https" {
		ip, err := netip.ParseAddr(u.Hostname())
		if u.Scheme != "http" || err != nil || !ip.IsLoopback() {
			return nil, invalid
		}
	}
	if u.Scheme == "https" && u.Port() == "443" || u.Scheme == "http" && u.Port() == "80" {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	return u, nil
}
