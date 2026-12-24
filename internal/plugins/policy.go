package plugins

import (
	"encoding/json"
	"net/netip"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	hostPattern      = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	extensionPattern = regexp.MustCompile(`^[A-Za-z0-9]{1,12}$`)
	keyPattern       = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)
	colorPattern     = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	reservedName     = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])(\.|$)`)
)

func plain(s string, n int) bool {
	return len(s) <= n && strings.TrimSpace(s) != "" && utf8.ValidString(s) && strings.IndexFunc(s, func(c rune) bool { return unicode.IsControl(c) || unicode.Is(unicode.Cf, c) }) < 0
}
func optionalText(s string, n int) bool { return s == "" || plain(s, n) }
func validKV(m map[string]string) bool {
	if len(m) > 128 {
		return false
	}
	for k, v := range m {
		if !keyPattern.MatchString(k) || len(v) > 8192 {
			return false
		}
	}
	b, err := json.Marshal(m)
	return err == nil && len(b) <= maxKV
}

func validHost(host string) bool {
	if len(host) > 253 || !hostPattern.MatchString(host) {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".lan", ".internal", ".localdomain", ".home.arpa", ".onion"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return true
}

// Only canonical public HTTPS origins are supported. Actual DNS answers are
// checked separately at dial time; matching a hostname alone is not enough.
func secureURL(raw string) (*url.URL, bool) {
	if !plain(raw, maxURL) || strings.ContainsAny(raw, "\\ #") {
		return nil, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return nil, false
	}
	if strings.IndexFunc(u.Host, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
		return nil, false
	}
	host := strings.ToLower(u.Hostname())
	if !validHost(host) || (u.Host != u.Hostname() && u.Host != u.Hostname()+":443") {
		return nil, false
	}
	u.Host = host
	return u, true
}

func validScope(p Manifest) bool {
	switch p.Type {
	case "resolver":
		if len(p.Matches) == 0 || len(p.Permissions.Network) == 0 {
			return false
		}
	case "processor", "subscription", "notification", "automation", "theme", "storage":
		if p.Permissions.Refresh || len(p.Matches) != 0 {
			return false
		}
	default:
		return false
	}
	if len(p.Matches) > 16 || len(p.Permissions.Network) > 16 {
		return false
	}
	if p.Permissions.Task && len(p.Permissions.Network) == 0 {
		return false
	}
	for _, host := range p.Permissions.Network {
		if !validHost(host) {
			return false
		}
	}
	for _, match := range p.Matches {
		prefix := strings.TrimSuffix(match, "*")
		u, ok := secureURL(prefix)
		if !ok || len(match) > 512 || strings.ContainsAny(prefix, "*?%") || u.Path == "" || u.String() != prefix || !safePath(u) {
			return false
		}
	}
	return true
}

func safePath(u *url.URL) bool {
	if strings.ContainsAny(u.Path, "\\%") || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") {
		return false
	}
	for part := range strings.SplitSeq(u.Path, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func (p Manifest) matches(raw string) bool {
	u, ok := secureURL(raw)
	if !ok || !safePath(u) {
		return false
	}
	for _, pattern := range p.Matches {
		m, ok := secureURL(strings.TrimSuffix(pattern, "*"))
		if ok && m.Host == u.Host && (m.Path == u.Path || strings.HasSuffix(pattern, "*") && strings.HasPrefix(u.Path, m.Path)) {
			return true
		}
	}
	return false
}

func (p Permissions) allows(raw string) bool {
	u, ok := secureURL(raw)
	return ok && slices.Contains(p.Network, u.Host)
}
func (p Permissions) validFormat(f Format) bool {
	return p.allows(f.URL) && f.Size >= 0 && f.Size <= 1<<53-1 && optionalText(f.Quality, 80) && extensionPattern.MatchString(f.Extension)
}
func (p Permissions) validResult(r Result) bool {
	if !plain(r.Title, 512) || !optionalText(r.Type, 64) || !optionalText(r.Author, 120) || (r.Cover != "" && !p.allows(r.Cover)) || len(r.Formats) == 0 || len(r.Formats) > maxFormats {
		return false
	}
	for _, f := range r.Formats {
		if !p.validFormat(f) {
			return false
		}
	}
	return true
}
func safeName(s string) bool {
	return plain(s, 210) && strings.TrimSpace(s) == s && !strings.HasPrefix(s, ".") && !strings.HasSuffix(s, ".") && filepath.IsLocal(s) && !strings.ContainsAny(s, `<>:"/\|?*`) && !reservedName.MatchString(s)
}
func validFile(f File) bool { return safeName(f.Name) && f.Size >= 0 && f.Size <= 1<<53-1 }
func validAction(f File, a Action) bool {
	return safeName(a.Name) && strings.EqualFold(path.Ext(f.Name), path.Ext(a.Name)) && (a.Category == "" || safeName(a.Category))
}
func (p Manifest) validEffects(e Effects) bool {
	if len(e.Tasks) > 16 || len(e.Messages) > 8 || len(e.Colors) > 32 || len(e.Tasks) != 0 && !p.Permissions.Task || len(e.Messages) != 0 && !p.Permissions.UI || len(e.Colors) != 0 && p.Type != "theme" {
		return false
	}
	for _, t := range e.Tasks {
		if !p.Permissions.validFormat(t) {
			return false
		}
	}
	for _, s := range e.Messages {
		if !plain(s, 512) || strings.ContainsAny(s, "<>") {
			return false
		}
	}
	for k, v := range e.Colors {
		if !keyPattern.MatchString(k) || !colorPattern.MatchString(v) {
			return false
		}
	}
	return true
}
