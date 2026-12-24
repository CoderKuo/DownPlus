package handoff

import (
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxBytes = 256 << 20

var errSelection = errors.New("handoff: invalid or changed selection")

// Selection is created only by the native picker. An ID refers to this exact
// selection, not to a path supplied by a WebView or a network client.
type Selection struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Size  int64  `json:"size"`
	path  string
	info  os.FileInfo
}

func Select(path string, directory bool) (*Selection, error) {
	if !filepath.IsAbs(path) || strings.HasPrefix(filepath.VolumeName(path), `\\`) {
		return nil, errSelection
	}
	st, err := os.Lstat(path)
	// Windows may resolve a path-based FileInfo's identity lazily. Resolve it
	// now, not after the user has selected a different window or changed files.
	if err != nil || st.IsDir() != directory || st.Mode()&os.ModeSymlink != 0 || !os.SameFile(st, st) {
		return nil, errSelection
	}
	c := &Selection{ID: rand.Text(), Label: path, path: path, info: st}
	if !directory {
		if !st.Mode().IsRegular() || st.Size() > MaxBytes || !validName(st.Name()) {
			return nil, errSelection
		}
		c.Label, c.Size = st.Name(), st.Size()
	}
	return c, nil
}

// A portable basename, never a user-provided filesystem path. In particular,
// Windows device names and alternate streams must also be rejected on Unix.
func validName(name string) bool {
	if name == "" || len(name) > 210 || !utf8.ValidString(name) || !filepath.IsLocal(name) ||
		strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || name != strings.TrimSpace(name) ||
		strings.ContainsAny(name, `<>:"/\|?*`) || strings.HasSuffix(strings.ToLower(name), ".downplus") ||
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) >= 0 {
		return false
	}
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
		if utf8.RuneCountInString(base[3:]) == 1 && strings.Contains("0123456789¹²³", base[3:]) {
			return false
		}
	}
	return !strings.EqualFold(name, "desktop.ini")
}

func (c *Selection) matches(st os.FileInfo, directory bool) bool {
	if c.info == nil || st == nil || !os.SameFile(c.info, st) || st.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if directory {
		return st.IsDir()
	}
	return st.Mode().IsRegular() && st.Size() == c.Size && st.ModTime().Equal(c.info.ModTime())
}

// Keep the actual handles for the entire session. Reopening the selected path
// on every request could share a replacement file or follow a swapped folder.
type handles struct {
	file *os.File
	dir  *os.Root
}

func (h *handles) close() {
	if h.file != nil {
		h.file.Close()
	}
	if h.dir != nil {
		h.dir.Close()
	}
}

func (h *handles) open(file, folder *Selection) error {
	if file == nil && folder == nil {
		return errSelection
	}
	if file != nil {
		st, err := os.Lstat(file.path)
		if err != nil || !file.matches(st, false) {
			return errSelection
		}
		h.file, err = os.Open(file.path)
		if err != nil {
			return errSelection
		}
		if st, err = h.file.Stat(); err != nil || !file.matches(st, false) {
			return errSelection
		}
	}
	if folder != nil {
		st, err := os.Lstat(folder.path)
		if err != nil || !folder.matches(st, true) {
			return errSelection
		}
		h.dir, err = os.OpenRoot(folder.path)
		if err != nil {
			return errSelection
		}
		if st, err = h.dir.Stat("."); err != nil || !folder.matches(st, true) {
			return errSelection
		}
	}
	return nil
}

func (s *Session) receive(w http.ResponseWriter, r *http.Request) int {
	name, err := url.PathUnescape(r.Header.Get("X-Handoff-Name"))
	if err != nil || !validName(name) || r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("Content-Encoding") != "" {
		return http.StatusBadRequest
	}
	if r.ContentLength < 0 || r.ContentLength > MaxBytes {
		return http.StatusRequestEntityTooLarge
	}
	dir := s.files.dir
	if _, err := dir.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return http.StatusConflict
	}
	tmp := "." + rand.Text() + ".downplus"
	f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return http.StatusInternalServerError
	}
	defer dir.Remove(tmp)
	defer f.Close()
	n, err := io.Copy(f, http.MaxBytesReader(w, r.Body, r.ContentLength))
	if err != nil || n != r.ContentLength || f.Sync() != nil || f.Close() != nil {
		return http.StatusInternalServerError
	}
	// Publish only a complete file. Link never replaces a concurrently created
	// file or symlink. A filesystem without hard links must fail closed.
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live() || r.Context().Err() != nil {
		return http.StatusGone
	}
	if err := dir.Link(tmp, name); err != nil {
		if errors.Is(err, os.ErrExist) {
			return http.StatusConflict
		}
		return http.StatusInternalServerError
	}
	s.status.Received = name
	return http.StatusCreated
}
