package bt

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"

	"downplus/internal/task"
)

// Cleanup is deliberately separate from Run. The manager calls it only after
// the completed task has been durably persisted, closing the publication gap.
func (e *Engine) Cleanup(t task.Task) error {
	s, err := validate(t)
	if err != nil {
		return err
	}
	if !t.Checkpoint.Sealed || t.Checkpoint.Resource.Source != s.hash.HexString() || t.Status != task.Completed || t.Total < 0 || t.Total != t.Downloaded {
		return occupied
	}
	root, err := os.OpenRoot(t.Directory)
	if err != nil {
		return diskError
	}
	defer root.Close()
	name := filepath.Base(t.Partial())
	st, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() < sha256.Size+t.Total || st.ModTime().UnixNano() != t.Checkpoint.ModTime {
		return occupied
	}
	cache, err := e.cache()
	if err != nil {
		return err
	}
	defer cache.Close()
	mi, err := loadCache(cache, s.hash)
	if err != nil {
		return err
	}
	m, err := describe(mi)
	if err != nil {
		return err
	}
	if err := m.selectFiles(t.Input); err != nil {
		return err
	}
	if m.total != t.Total || len(t.Checkpoint.BTPieces) != (m.info.Pieces+7)/8 {
		return occupied
	}
	for i, pos := range m.positions() {
		if pos >= 0 && !has(t.Checkpoint.BTPieces, i) {
			return occupied
		}
	}
	f, err := root.Open(name)
	if err != nil {
		return diskError
	}
	opened, statErr := f.Stat()
	buf := make([]byte, sha256.Size)
	_, readErr := f.ReadAt(buf, 0)
	valid := statErr == nil && readErr == nil && os.SameFile(st, opened) && singleLink(f, opened) && bytes.Equal(buf, m.header(t))
	if f.Close() != nil || !valid {
		return occupied
	}
	current, err := root.Lstat(name)
	if err != nil || !os.SameFile(st, current) {
		return occupied
	}
	return root.Remove(name)
}
