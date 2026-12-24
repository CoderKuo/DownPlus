// Package batch transfers a fixed selection of local files by opaque IDs.
package batch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	BlockSize  = 1 << 20
	maxEntries = 1000
	maxPath    = 600
	maxDepth   = 32
	maxTotal   = 64 << 30
	stageName  = ".downplus"
)

var (
	errInvalid   = errors.New("batch: invalid manifest, choice or path")
	errChanged   = errors.New("batch: selection or directory changed")
	errBlock     = errors.New("batch: invalid block or offset")
	errIntegrity = errors.New("batch: file checksum mismatch")
	errStage     = errors.New("batch: invalid checkpoint or staging file")
)

type Entry struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Directory bool   `json:"directory"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
}
type Manifest struct {
	ID      string  `json:"id"`
	Entries []Entry `json:"entries"`
}
type Choice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type Cursor struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
}

func sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func (m Manifest) Digest() string {
	b, _ := json.Marshal(m) // Only primitive fields, no custom marshalers.
	return sum(b)
}

func (m Manifest) Total() int64 {
	var total int64
	for _, e := range m.Entries {
		total += e.Size
	}
	return total
}

func validID(id string) bool {
	if len(id) == 0 || len(id) > 128 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// Use the same comparison for implicit parents, choices and existing disk names.
func fold(s string) string {
	return norm.NFKC.String(strings.ToUpper(cases.Fold().String(norm.NFKC.String(s))))
}

func validName(name string) bool {
	if name == "" || len(name) > 255 || !utf8.ValidString(name) {
		return false
	}
	n := fold(name)
	if strings.HasSuffix(n, ".") || n != strings.TrimSpace(n) || strings.ContainsAny(n, `<>:"/\|?*`) ||
		strings.IndexFunc(n, func(c rune) bool { return unicode.IsControl(c) || unicode.Is(unicode.Cf, c) }) >= 0 ||
		strings.HasSuffix(n, ".DOWNPLUS") || n == "DESKTOP.INI" || n == "AUTORUN.INF" {
		return false
	}
	stem, ext, _ := strings.Cut(n, ".")
	stem = strings.TrimRight(stem, " ")
	// DOS short names can address an existing long directory (including
	// the staging tree) without using its actual name.
	if len(stem) <= 8 && len(ext) <= 3 {
		if i := strings.LastIndexByte(stem, '~'); i > 0 && i+1 < len(stem) && strings.Trim(stem[i+1:], "0123456789") == "" {
			return false
		}
	}
	switch stem {
	case "NUL", "AUX", "CON", "PRN", "CONOUT$", "CONIN$", "CLOCK$":
		return false
	}
	return !(len(stem) == 4 && (stem[:3] == "COM" || stem[:3] == "LPT") && stem[3] >= '0' && stem[3] <= '9')
}

func (m Manifest) Validate() error {
	if !validID(m.ID) || len(m.Entries) == 0 || len(m.Entries) > maxEntries {
		return errInvalid
	}
	ids := make(map[string]bool)
	type node struct {
		spelling            string
		directory, explicit bool
	}
	paths := make(map[string]node)
	var total int64
	for _, e := range m.Entries {
		if !validID(e.ID) || ids[e.ID] || len(e.Path) > maxPath || strings.Count(e.Path, "/") >= maxDepth || e.Size < 0 || e.Size > maxTotal-total {
			return errInvalid
		}
		ids[e.ID] = true
		total += e.Size
		if e.Directory {
			if e.Size != 0 || e.SHA256 != "" {
				return errInvalid
			}
		} else {
			if len(e.SHA256) != sha256.Size*2 {
				return errInvalid
			}
			if _, err := hex.DecodeString(e.SHA256); err != nil {
				return errInvalid
			}
		}
		// Record all prefixes, even if no explicit directory entry was sent.
		var key strings.Builder
		for start := 0; ; {
			name, _, more := strings.Cut(e.Path[start:], "/")
			if !validName(name) {
				return errInvalid
			}
			key.WriteByte('/')
			key.WriteString(fold(name))
			end := start + len(name)
			prev, exists := paths[key.String()]
			dir := more || e.Directory
			if exists && (prev.spelling != e.Path[:end] || prev.directory != dir || prev.explicit && !more) {
				return errInvalid
			}
			paths[key.String()] = node{e.Path[:end], dir, prev.explicit || !more}
			if !more {
				break
			}
			start = end + 1
		}
	}
	return nil
}

// Canonical order is manifest order, not the order in which boxes were checked.
func selected(m Manifest, choices []Choice) (Manifest, error) {
	if err := m.Validate(); err != nil || len(choices) == 0 || len(choices) > len(m.Entries) {
		return Manifest{}, errInvalid
	}
	names := make(map[string]string, len(choices))
	for _, c := range choices {
		if _, dup := names[c.ID]; dup || c.Name != "" && !validName(c.Name) {
			return Manifest{}, errInvalid
		}
		names[c.ID] = c.Name
	}
	out := Manifest{ID: m.ID}
	for _, e := range m.Entries {
		name, ok := names[e.ID]
		if !ok {
			continue
		}
		if name != "" {
			if e.Directory {
				return Manifest{}, errInvalid
			}
			e.Path = path.Join(path.Dir(e.Path), name)
		}
		out.Entries = append(out.Entries, e)
	}
	if len(out.Entries) != len(choices) {
		return Manifest{}, errInvalid
	}
	return out, out.Validate()
}
