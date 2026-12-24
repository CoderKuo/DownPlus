// Package automation evaluates local, opt-in download defaults and weekly limits.
// Neither evaluating rules nor previewing a sample resolves URLs or touches files.
package automation

import (
	"errors"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"downplus/internal/task"
	"golang.org/x/net/idna"
)

type Config struct {
	Sites     []Rule     `json:"sites"`
	Schedules []Schedule `json:"schedules"`
	Rules     []Rule     `json:"rules"`
}

// The order within each list is the priority, highest first. A site is a
// domain-only fallback. Zero-valued actions leave a field open to later rules.
type Rule struct {
	Enabled    bool     `json:"enabled"`
	Name       string   `json:"name"`
	Domain     string   `json:"domain"`
	Extensions []string `json:"extensions"`
	MinBytes   int64    `json:"minBytes"`
	MaxBytes   int64    `json:"maxBytes"`
	Action     Action   `json:"action"`
}

type Action struct {
	MaxConnections int    `json:"maxConnections"`
	SpeedLimit     int64  `json:"speedLimit"`
	Directory      string `json:"directory"`
	Priority       int    `json:"priority"`
}

const maxSafeBytes = 1<<53 - 1 // Integer bytes must round-trip through the WebView.

var extension = regexp.MustCompile(`^[a-z0-9][a-z0-9_+-]*(\.[a-z0-9][a-z0-9_+-]*)*$`)

// Hostnames are compared as whole DNS labels; a wildcard does not match its apex.
func hostKey(value string) string {
	if ip, err := netip.ParseAddr(value); err == nil && ip.Zone() == "" {
		return ip.String()
	}
	s, err := idna.Lookup.ToASCII(value)
	if err != nil {
		return ""
	}
	s = strings.TrimSuffix(strings.ToLower(s), ".")
	if len(s) > 253 {
		return ""
	}
	for part := range strings.SplitSeq(s, ".") {
		if len(part) == 0 || len(part) > 63 {
			return ""
		}
	}
	return s
}

func validText(s string, maxLen int) bool {
	return len(s) <= maxLen && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (r *Rule) normalize(site bool) error {
	if site {
		r.Name = "" // A site is identified by its normalized domain.
	}
	r.Name = strings.TrimSpace(r.Name)
	if !validText(r.Name, 180) || !site && r.Name == "" {
		return errors.New("请填写简短的下载规则名称")
	}
	r.Domain = strings.TrimSpace(r.Domain)
	if r.Domain != "" {
		host, wildcard := strings.CutPrefix(r.Domain, "*.")
		key := hostKey(host)
		_, ipErr := netip.ParseAddr(key)
		if key == "" || wildcard && ipErr == nil {
			return errors.New("请输入域名或以 *. 开头的子域名，不含协议、端口或路径")
		}
		r.Domain = key
		if wildcard {
			r.Domain = "*." + key
		}
	}
	if site && (r.Domain == "" || len(r.Extensions) != 0 || r.MinBytes != 0 || r.MaxBytes != 0 || r.Action.Priority != 0) {
		return errors.New("站点规则须指定域名，且只能设置连接数、限速和目录")
	}
	if len(r.Extensions) > 32 {
		return errors.New("每条规则最多设置 32 个扩展名")
	}
	exts := make([]string, 0, len(r.Extensions))
	for _, item := range r.Extensions {
		ext := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(item), "."))
		if len(ext) > 32 || !extension.MatchString(ext) {
			return errors.New("请使用有效的文件扩展名，例如 mp4 或 tar.gz")
		}
		if !slices.Contains(exts, ext) {
			exts = append(exts, ext)
		}
	}
	r.Extensions = exts
	if r.MinBytes < 0 || r.MaxBytes < 0 || r.MinBytes > maxSafeBytes || r.MaxBytes > maxSafeBytes || r.MaxBytes > 0 && r.MinBytes > r.MaxBytes {
		return errors.New("请检查规则的文件大小范围")
	}
	if r.Domain == "" && len(exts) == 0 && r.MinBytes == 0 && r.MaxBytes == 0 {
		return errors.New("请至少设置一个匹配条件")
	}
	a := &r.Action
	a.Directory = strings.TrimSpace(a.Directory)
	if a.Directory != "" {
		// Do not normalize a relative path into a different profile, or silently
		// send file operations to a network share selected by a matching URL.
		if !validText(a.Directory, 4096) || !filepath.IsAbs(a.Directory) || strings.HasPrefix(filepath.ToSlash(a.Directory), "//") {
			return errors.New("请为规则选择本地绝对目录")
		}
		a.Directory = filepath.Clean(a.Directory)
	}
	switch {
	case a.MaxConnections < 0 || a.MaxConnections > task.MaxHTTPConnections:
		return errors.New("HTTP(S) 连接数应为 0（自动）或 1 到 64")
	case !task.ValidSpeedLimit(a.SpeedLimit):
		return task.ErrInvalidSpeedLimit
	case a.Priority < -1 || a.Priority > 1:
		return errors.New("无效的任务优先级")
	case *a == (Action{}):
		return errors.New("请至少设置一项规则动作")
	}
	return nil
}

// Clone isolates editable API responses from the live scheduler and matcher.
func (c Config) Clone() Config {
	c.Sites = slices.Clone(c.Sites)
	c.Rules = slices.Clone(c.Rules)
	c.Schedules = slices.Clone(c.Schedules)
	for _, list := range [][]Rule{c.Sites, c.Rules} {
		for i := range list {
			list[i].Extensions = slices.Clone(list[i].Extensions)
		}
	}
	for i := range c.Schedules {
		c.Schedules[i].Weekdays = slices.Clone(c.Schedules[i].Weekdays)
	}
	return c
}

// Normalize produces an independent, immutable snapshot. Validate disabled
// entries as well so switching one on cannot publish malformed configuration.
func (c Config) Normalize() (Config, error) {
	if len(c.Sites) > 128 || len(c.Rules) > 128 || len(c.Schedules) > 64 {
		return Config{}, errors.New("最多可设置 128 条站点规则、128 条下载规则和 64 个限速时段")
	}
	c.Sites = append([]Rule{}, c.Sites...)
	c.Schedules = append([]Schedule{}, c.Schedules...)
	c.Rules = append([]Rule{}, c.Rules...)
	for i := range c.Sites {
		if err := c.Sites[i].normalize(true); err != nil {
			return Config{}, err
		}
	}
	for i := range c.Schedules {
		if err := c.Schedules[i].normalize(); err != nil {
			return Config{}, err
		}
	}
	for i := range c.Rules {
		if err := c.Rules[i].normalize(false); err != nil {
			return Config{}, err
		}
	}
	return c, nil
}
