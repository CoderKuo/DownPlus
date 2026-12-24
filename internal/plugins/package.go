package plugins

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"downplus/packages/sdk"
	"downplus/plugins/official"
)

var (
	idPattern      = regexp.MustCompile(`^[a-z][a-z0-9-]*(\.[a-z0-9][a-z0-9-]*)+$`)
	versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})(\.(0|[1-9][0-9]{0,8})){2}$`)
	entryPattern   = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}\.(js|ts)$`)
	localePattern  = regexp.MustCompile(`^locales/([a-z]{2}(-[A-Z]{2})?)\.json$`)
)

type module struct {
	Manifest
	source       string
	translations map[string]map[string]string
	digest       string
}

func strictJSON(data []byte, target any) error {
	if !utf8.Valid(data) {
		return ErrPackage
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil || d.Decode(new(any)) != io.EOF {
		return ErrPackage
	}
	return nil
}

// Reject ambiguous grants (including case aliases of a field) before they can
// be interpreted differently by a publisher, the UI and the runtime.
func metadataJSON(data []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	var walk func(int) bool
	walk = func(depth int) bool {
		if depth > 8 {
			return false
		}
		t, err := d.Token()
		if err != nil {
			return false
		}
		delim, ok := t.(json.Delim)
		if !ok {
			return depth > 0
		}
		if depth == 0 && delim != '{' {
			return false
		}
		seen := make(map[string]bool)
		for d.More() {
			if delim == '{' {
				name, err := d.Token()
				s, ok := name.(string)
				s = strings.ToLower(s)
				if err != nil || !ok || seen[s] {
					return false
				}
				seen[s] = true
			}
			if !walk(depth + 1) {
				return false
			}
		}
		_, err = d.Token()
		return err == nil
	}
	if !walk(0) {
		return ErrPackage
	}
	return strictJSON(data, target)
}

func parseModule(files map[string][]byte) (*module, error) {
	var p module
	raw := files["manifest.json"]
	if len(raw) > 16<<10 || metadataJSON(raw, &p.Manifest) != nil || p.Builtin || p.Enabled ||
		!idPattern.MatchString(p.ID) || len(p.ID) > 120 || !versionPattern.MatchString(p.Version) ||
		p.APIVersion != 1 || !entryPattern.MatchString(p.Entry) || !plain(p.Name, 120) ||
		!optionalText(p.Description, 1024) || !optionalText(p.Author, 120) || !validScope(p.Manifest) {
		return nil, ErrPackage
	}
	if p.Matches == nil {
		p.Matches = []string{}
	}
	if p.Permissions.Network == nil {
		p.Permissions.Network = []string{}
	}
	source := files[p.Entry]
	if len(source) == 0 || len(source) > maxSource || !utf8.Valid(source) {
		return nil, ErrPackage
	}
	p.source = string(source)
	p.translations = make(map[string]map[string]string)
	for name, data := range files {
		switch name {
		case "manifest.json", p.Entry, "icon.png", "README.md", "LICENSE":
		default:
			m := localePattern.FindStringSubmatch(name)
			var table map[string]string
			if len(m) == 0 || len(data) > maxKV || strictJSON(data, &table) != nil || !validKV(table) {
				return nil, ErrPackage
			}
			p.translations[m[1]] = table
		}
	}
	return &p, nil
}

// Do not extract untrusted paths. No ZIP entry (including optional metadata)
// becomes a filesystem name, and no public key is accepted from the package.
func verify(data []byte, trust map[string]ed25519.PublicKey) (*module, error) {
	if len(data) > maxPackage {
		return nil, ErrPackage
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) < 3 || len(z.File) > 32 {
		return nil, ErrPackage
	}
	files := make(map[string][]byte)
	left := maxPackage
	for _, f := range z.File {
		_, duplicate := files[f.Name]
		if duplicate || !fs.ValidPath(f.Name) || len(f.Name) > 128 || strings.ContainsAny(f.Name, `\:`) ||
			!f.Mode().IsRegular() || f.Flags&1 != 0 || f.UncompressedSize64 > uint64(left) {
			return nil, ErrPackage
		}
		r, err := f.Open()
		if err != nil {
			return nil, ErrPackage
		}
		b, err := io.ReadAll(io.LimitReader(r, int64(left)+1))
		if r.Close() != nil || err != nil || len(b) > left || uint64(len(b)) != f.UncompressedSize64 {
			return nil, ErrPackage
		}
		left -= len(b)
		files[f.Name] = b
	}
	var sig sdk.Signature
	if len(files[sdk.SignatureFile]) > 512 || metadataJSON(files[sdk.SignatureFile], &sig) != nil {
		return nil, ErrSignature
	}
	delete(files, sdk.SignatureFile)
	digest := sdk.Digest(files)
	if sig.SHA256 != hex.EncodeToString(digest[:]) {
		return nil, ErrSignature
	}
	p, err := parseModule(files)
	if err != nil {
		return nil, err
	}
	key := trust[p.ID]
	signature, err := base64.StdEncoding.Strict().DecodeString(sig.Signature)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, digest[:], signature) {
		return nil, ErrSignature
	}
	// Bind the persisted bytes too, so a changed ZIP is never silently reused.
	sum := sha256.Sum256(data)
	p.digest = hex.EncodeToString(sum[:])
	return p, nil
}

func readArchive(file *os.File) ([]byte, error) {
	defer file.Close()
	s, err := file.Stat()
	if err != nil || !s.Mode().IsRegular() || s.Size() > maxPackage {
		return nil, ErrPackage
	}
	data, err := io.ReadAll(io.LimitReader(file, maxPackage+1))
	if err != nil || int64(len(data)) != s.Size() {
		return nil, ErrPackage
	}
	return data, nil
}

func loadArchive(path string) ([]byte, error) {
	if !strings.EqualFold(filepath.Ext(path), ".dpp") || strings.HasPrefix(filepath.ToSlash(path), "//") || strings.Contains(strings.TrimPrefix(path, filepath.VolumeName(path)), ":") {
		return nil, ErrPackage
	}
	stat, err := os.Lstat(path)
	if err != nil || !stat.Mode().IsRegular() {
		return nil, ErrPackage
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrPackage
	}
	return readArchive(f)
}

func embedded() (map[string]*module, error) {
	out := make(map[string]*module)
	dirs, err := official.Modules.ReadDir(".")
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		files := make(map[string][]byte)
		for _, name := range []string{"manifest.json", "index.ts"} {
			if files[name], err = official.Modules.ReadFile(dir.Name() + "/" + name); err != nil {
				return nil, err
			}
		}
		p, err := parseModule(files)
		if err != nil {
			return nil, err
		}
		if out[p.ID] != nil {
			return nil, errors.New("重复的内置插件标识")
		}
		p.Enabled, p.Builtin = true, true
		out[p.ID] = p
	}
	return out, nil
}

func newer(version, old string) bool {
	if !versionPattern.MatchString(old) {
		return false
	}
	a, b := strings.Split(version, "."), strings.Split(old, ".")
	for i, s := range a {
		x, _ := strconv.Atoi(s)
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

func sameScope(a, b Manifest) bool {
	x, y := a.Permissions, b.Permissions
	return a.Type == b.Type && slices.Equal(a.Matches, b.Matches) && slices.Equal(x.Network, y.Network) &&
		x.Refresh == y.Refresh && x.Storage == y.Storage && x.Settings == y.Settings && x.UI == y.UI && x.Task == y.Task
}
