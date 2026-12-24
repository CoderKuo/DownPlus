package task

import (
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Torrent metadata is an immutable snapshot; runtime peer handles and any
// tracker credentials stay in the engine, not in progress events.
type TorrentInfo struct {
	Hash            string        `json:"hash"`
	Name            string        `json:"name"`
	Files           []TorrentFile `json:"files"`
	Trackers        []string      `json:"trackers"`
	Peers           []string      `json:"peers"`
	Pieces          int           `json:"pieces"`
	CompletedPieces int           `json:"completedPieces"`
	Seeds           int           `json:"seeds"`
	Leeches         int           `json:"leeches"`
}
type TorrentFile struct {
	Index      int    `json:"index"`
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	Downloaded int64  `json:"downloaded"`
	Priority   int    `json:"priority"`
}

var invalidSource = errors.New("不支持该下载地址，请检查协议、文件路径和资源标识")
var cidPattern = regexp.MustCompile(`^(Qm[1-9A-HJ-NP-Za-km-z]{44}|[bB][a-zA-Z2-7]{20,120})$`)

func infoHash(s string) string {
	if len(s) == 40 {
		if _, err := hex.DecodeString(s); err == nil {
			return strings.ToLower(s)
		}
	}
	if len(s) == 32 {
		if b, err := base32.StdEncoding.DecodeString(strings.ToUpper(s)); err == nil && len(b) == 20 {
			return hex.EncodeToString(b)
		}
	}
	return ""
}

// Keep ParseURL strictly HTTP-only: resolving a share link must never broaden
// the protocols allowed in an existing HTTP task, redirect, or remote API.
func ParseSource(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 65536 || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return nil, invalidSource
	}
	if hash := infoHash(raw); hash != "" {
		raw = "magnet:?xt=urn:btih:" + hash
	}
	if len(raw) > 10 && strings.EqualFold(raw[:10], "thunder://") {
		encoded := strings.TrimRight(raw[10:], "=")
		b, err := base64.RawStdEncoding.DecodeString(encoded)
		if err != nil || len(b) <= 4 || !utf8.Valid(b) || string(b[:2]) != "AA" || string(b[len(b)-2:]) != "ZZ" {
			return nil, invalidSource
		}
		raw = string(b[2 : len(b)-2])
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return nil, invalidSource
	}
	u.Fragment = ""
	u.RawFragment = ""
	if u.Scheme == "magnet" {
		if u.Host != "" || u.Path != "" {
			return nil, invalidSource
		}
		for _, xt := range u.Query()["xt"] {
			if len(xt) > 9 && strings.EqualFold(xt[:9], "urn:btih:") && infoHash(xt[9:]) != "" {
				return u, nil
			}
		}
		return nil, invalidSource
	}
	if u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return nil, invalidSource
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return nil, invalidSource
		}
	}
	switch u.Scheme {
	case "http", "https":
		return u, nil
	case "ftp", "ftps", "sftp":
		if u.RawQuery != "" || !strings.HasPrefix(u.Path, "/") || strings.HasSuffix(u.Path, "/") || strings.Contains(u.Path, `\`) {
			return nil, invalidSource
		}
		return u, nil
	case "torrent":
		if len(u.Host) != 40 || infoHash(u.Host) == "" || u.Path != "" || u.RawQuery != "" {
			return nil, invalidSource
		}
		u.Host = strings.ToLower(u.Host)
		return u, nil
	case "ipfs":
		if !cidPattern.MatchString(u.Host) || u.RawQuery != "" || strings.Contains(u.Path, `\`) {
			return nil, invalidSource
		}
		for _, part := range strings.Split(u.Path, "/") {
			if part == ".." || part == "." {
				return nil, invalidSource
			}
		}
		return &url.URL{Scheme: "https", Host: "ipfs.io", Path: "/ipfs/" + u.Host + u.Path}, nil
	}
	return nil, invalidSource
}

func Protocol(raw string) string {
	u, err := ParseSource(raw)
	if err != nil {
		return ""
	}
	switch u.Scheme {
	case "magnet", "torrent":
		return "bt"
	case "http", "https":
		switch strings.ToLower(path.Ext(u.Path)) {
		case ".mpd", ".m3u8":
			return "media"
		}
		return "http"
	default:
		return u.Scheme
	}
}

func sourceName(u *url.URL) string {
	name := path.Base(u.Path)
	switch u.Scheme {
	case "magnet":
		name = strings.TrimSpace(u.Query().Get("dn"))
		if !validName(name) {
			for _, xt := range u.Query()["xt"] {
				if len(xt) > 9 && strings.EqualFold(xt[:9], "urn:btih:") && infoHash(xt[9:]) != "" {
					name = "BT-" + infoHash(xt[9:])
					break
				}
			}
		}
	case "torrent":
		name = "BT-" + u.Host
	default:
		if strings.HasSuffix(u.Path, "/") {
			return "download"
		}
		if Protocol(u.String()) == "media" {
			ext := ".mp4"
			if strings.EqualFold(path.Ext(name), ".m3u8") {
				ext = ".ts"
			}
			name = strings.TrimSuffix(name, path.Ext(name)) + ext
		}
	}
	if !validName(name) {
		return "download"
	}
	return name
}

func (in Input) validateSourceOptions() error {
	protocol := Protocol(in.URL)
	if protocol == "http" {
		if in.MaxConnections < 0 || in.MaxConnections > MaxHTTPConnections {
			return errors.New("HTTP(S) 连接数应为 0（自动）或 1 到 64")
		}
	} else if in.MaxConnections < 0 || in.MaxConnections > DefaultMaxConnections {
		return errors.New("连接数应为 0（自动）或 1 到 8")
	}
	if in.Priority < -1 || in.Priority > 1 || in.StartAt < 0 || in.StartAt > 253402300799999 {
		return errors.New("无效的优先级或计划时间")
	}
	if !ValidSpeedLimit(in.UploadLimit) || math.IsNaN(in.SeedRatio) || in.SeedRatio < 0 || in.SeedRatio > 10000 {
		return errors.New("请检查上传速度或分享率")
	}
	if len(in.Mirrors) > 32 || len(in.SelectedFiles) > 100000 || len(in.FilePriorities) > 100000 {
		return errors.New("文件或镜像数量过多")
	}
	if len(in.Username) > 256 || len(in.HostKey) > 1024 || strings.IndexFunc(in.Username+in.HostKey, unicode.IsControl) >= 0 {
		return errors.New("账号或主机指纹无效")
	}
	if in.Username != "" || in.HostKey != "" {
		if protocol != "ftp" && protocol != "ftps" && protocol != "sftp" {
			return errors.New("仅文件传输协议可设置登录账号")
		}
	}
	if in.HTTP3 && (protocol != "http" || !strings.HasPrefix(in.URL, "https://")) {
		return errors.New("HTTP/3 仅支持 HTTPS 文件")
	}
	if in.PluginID != "" || in.SourceURL != "" {
		if _, err := ParseURL(in.SourceURL); err != nil || len(in.PluginID) > 128 || in.PluginID == "" || protocol != "http" && protocol != "media" {
			return errors.New("解析插件与原始地址不匹配")
		}
	}
	for _, m := range in.Mirrors {
		if _, err := ParseURL(m); err != nil || protocol != "http" || Protocol(m) != "http" {
			return errors.New("下载镜像必须是 HTTP 或 HTTPS 文件地址")
		}
	}
	for _, i := range in.SelectedFiles {
		if i < 0 || i >= 100000 {
			return invalidSource
		}
	}
	for i, n := range in.FilePriorities {
		if i < 0 || i >= 100000 || n < 0 || n > 3 {
			return invalidSource
		}
	}
	return nil
}
