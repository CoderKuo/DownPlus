package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"downplus/internal/task"
)

// Check every component before touching its children. In particular, do not
// mistake a dangling symlink (including a parent junction) for a missing file.
func libraryDirectory(path string) (os.FileInfo, error) {
	path = filepath.FromSlash(path)
	volume := filepath.VolumeName(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !utf8.ValidString(path) || strings.HasPrefix(volume, `\\`) {
		return nil, errLibraryPath
	}
	for i := len(volume) + 1; i <= len(path); i++ {
		if i < len(path) && !os.IsPathSeparator(path[i]) {
			continue
		}
		st, err := os.Lstat(path[:i])
		if err != nil {
			return nil, err
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return nil, errLibraryPath
		}
		// Windows loads volume/file IDs lazily: pin identity before any I/O.
		if i == len(path) && os.SameFile(st, st) {
			return st, nil
		}
	}
	return nil, errLibraryPath
}

func openLibraryRoot(path string) (*os.Root, error) {
	st, err := libraryDirectory(path)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	if actual, err := root.Stat("."); err != nil || !os.SameFile(st, actual) {
		root.Close()
		return nil, errLibraryChanged
	}
	return root, nil
}

func libraryRootCurrent(path string, root *os.Root) bool {
	st, err := libraryDirectory(path)
	if err != nil {
		return false
	}
	actual, err := root.Stat(".")
	return err == nil && os.SameFile(st, actual)
}

func openLibraryFile(dir, name string) (fileCareFile, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." || strings.ContainsAny(name, `:\`) {
		return fileCareFile{}, errLibraryPath
	}
	root, err := openLibraryRoot(dir)
	if err != nil {
		return fileCareFile{}, err
	}
	return libraryFileIn(root, name)
}

// Takes ownership of root, including on failure.
func libraryFileIn(root *os.Root, name string) (fileCareFile, error) {
	info, err := root.Lstat(name)
	if err == nil && (!info.Mode().IsRegular() || !os.SameFile(info, info)) {
		err = errLibraryPath
	}
	if err != nil {
		root.Close()
		return fileCareFile{}, err
	}
	return fileCareFile{root: root, name: name, info: info}, nil
}

func libraryUnchanged(dir string, f fileCareFile) bool {
	return libraryRootCurrent(dir, f.root) && unchanged(f.root, f.name, f.info)
}

func libraryMetadata(t task.Task, info os.FileInfo) bool {
	return t.Checkpoint.ModTime != 0 && t.Checkpoint.ModTime == info.ModTime().UnixNano() && t.Total == info.Size()
}

func libraryMissing(t task.Task) error {
	file, err := openLibraryFile(t.Directory, t.Name)
	if err == nil {
		file.root.Close()
		return errLibraryChanged
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Existing task names also reserve paths when absent from disk. BT task roots
// own their whole subtree. Called under m.mu, including at the point of commit.
func (m *Manager) libraryReserved(path string) bool {
	for _, e := range m.items {
		p := e.task.Path()
		if strings.EqualFold(p, path) || strings.EqualFold(e.task.Partial(), path) {
			return true
		}
		if len(path) > len(p) && os.IsPathSeparator(path[len(p)]) && strings.EqualFold(path[:len(p)], p) && task.Protocol(e.task.URL) == "bt" {
			return true
		}
	}
	return false
}

func (m *Manager) libraryDestination(t task.Task, dir *os.Root, existing bool) error {
	if m.libraryReserved(t.Path()) || m.libraryReserved(t.Partial()) {
		return nameTaken
	}
	if !existing {
		if _, err := dir.Lstat(t.Name); !errors.Is(err, os.ErrNotExist) {
			return nameTaken
		}
	}
	if _, err := dir.Lstat(filepath.Base(t.Partial())); !errors.Is(err, os.ErrNotExist) {
		return nameTaken
	}
	return nil
}
