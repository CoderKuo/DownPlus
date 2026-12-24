// Package foldersync copies missing files between two explicitly selected trees.
package foldersync

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

var (
	ErrFolder  = errors.New("invalid or unavailable folder")
	ErrOverlap = errors.New("overlapping sync roots")
	ErrLimit   = errors.New("folder depth or entry limit exceeded")
	ErrChanged = errors.New("file changed during sync")
)

// A native picker may return the root of a mapped drive or UNC share. Do not
// resolve it to a different path or silently create a missing network mount.
func validPath(path string) bool {
	if !utf8.ValidString(path) || !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return false
	}
	if runtime.GOOS == "windows" {
		v := filepath.VolumeName(path)
		if strings.HasPrefix(v, `\\`) {
			server, share, ok := strings.Cut(v[2:], `\`)
			return ok && server != "" && server != "?" && server != "." && share != "" && !strings.ContainsAny(v, ":@")
		}
		return len(v) == 2 && v[1] == ':'
	}
	return true
}

// Check every component: a link above the chosen folder can redirect a rule
// after restart. ModeIrregular also excludes Windows junctions/reparse points.
func ancestors(path string) ([]os.FileInfo, error) {
	if !validPath(path) {
		return nil, ErrFolder
	}
	var paths []string
	for {
		paths = append(paths, path)
		parent := filepath.Dir(path)
		if parent == path {
			break
		}
		path = parent
	}
	var result []os.FileInfo
	for i := len(paths) - 1; i >= 0; i-- {
		info, err := os.Lstat(paths[i])
		if err != nil || info.Mode().Type() != os.ModeDir {
			return nil, ErrFolder
		}
		result = append(result, info)
	}
	return result, nil
}

func overlaps(a, b []os.FileInfo) bool {
	for _, d := range a {
		if os.SameFile(d, b[len(b)-1]) {
			return true
		}
	}
	for _, d := range b {
		if os.SameFile(d, a[len(a)-1]) {
			return true
		}
	}
	return false
}

type Change struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

type Report struct {
	Files     int      `json:"files"`
	Folders   int      `json:"folders"`
	Bytes     int64    `json:"bytes"`
	Same      int      `json:"same"`
	Conflicts int      `json:"conflicts"`
	Skipped   int      `json:"skipped"`
	Changes   []Change `json:"changes"`
}

func (r *Report) record(path, kind string, size int64) {
	switch kind {
	case "copy":
		r.Files++
		r.Bytes += size
	case "folder":
		r.Folders++
	case "conflict":
		r.Conflicts++
	case "skip":
		r.Skipped++
	case "same":
		r.Same++
		return
	}
	if len(r.Changes) < 100 {
		r.Changes = append(r.Changes, Change{path, kind})
	}
}

type scan struct {
	ctx         context.Context
	rule        Rule
	preview     bool
	entries     int
	stack       []os.FileInfo
	target      os.FileInfo
	report      Report
	left, right []byte
}

func Sync(ctx context.Context, rule Rule, preview bool) (Report, error) {
	a, err := ancestors(rule.Source)
	if err != nil {
		return Report{}, err
	}
	b, err := ancestors(rule.Target)
	if err != nil {
		return Report{}, err
	}
	if overlaps(a, b) {
		return Report{}, ErrOverlap
	}
	src, err := openDirectory(nil, rule.Source, a[len(a)-1])
	if err != nil {
		return Report{}, err
	}
	defer src.Close()
	dst, err := openDirectory(nil, rule.Target, b[len(b)-1])
	if err != nil {
		return Report{}, err
	}
	defer dst.Close()
	s := scan{ctx: ctx, rule: rule, preview: preview, stack: a, target: b[len(b)-1], left: make([]byte, 128<<10), right: make([]byte, 128<<10)}
	err = s.walk(src, dst, "", 0)
	return s.report, err
}

func openDirectory(parent *os.Root, name string, want os.FileInfo) (*os.Root, error) {
	var dir *os.Root
	var err error
	if parent == nil {
		dir, err = os.OpenRoot(name)
	} else {
		dir, err = parent.OpenRoot(name)
	}
	if err != nil {
		return nil, ErrFolder
	}
	got, err := dir.Stat(".")
	if err != nil || !os.SameFile(want, got) {
		dir.Close()
		return nil, ErrFolder
	}
	return dir, nil
}

// A nil destination represents a missing subtree in a read-only preview.
func (s *scan) walk(src, dst *os.Root, prefix string, depth int) error {
	if depth > 128 {
		return ErrLimit
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	f, err := src.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		names, err := f.Readdirnames(128)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		for _, name := range names {
			if err := s.ctx.Err(); err != nil {
				return err
			}
			s.entries++
			if s.entries > 250000 {
				return ErrLimit
			}
			path := filepath.Join(prefix, name)
			if !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name || !utf8.ValidString(name) {
				s.report.record(path, "skip", 0)
				continue
			}
			info, err := src.Lstat(name)
			if err != nil {
				return err
			}
			if (!info.Mode().IsRegular() && info.Mode().Type() != os.ModeDir) || (info.IsDir() && !s.rule.Recursive) {
				s.report.record(path, "skip", 0)
				continue
			}
			var existing os.FileInfo
			if dst != nil {
				existing, err = dst.Lstat(name)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			if existing != nil && existing.Mode().Type() != info.Mode().Type() {
				s.report.record(path, "conflict", 0)
				continue
			}
			if info.IsDir() {
				if err := s.subdir(src, dst, path, name, info, existing, depth); err != nil {
					return err
				}
				continue
			}
			kind, err := s.file(src, dst, name, info, existing)
			if err != nil {
				return err
			}
			s.report.record(path, kind, info.Size())
		}
	}
}

func (s *scan) subdir(src, dst *os.Root, path, name string, info, existing os.FileInfo, depth int) error {
	if os.SameFile(info, s.target) {
		return ErrOverlap
	}
	for _, d := range s.stack {
		if os.SameFile(info, d) {
			return ErrOverlap
		}
	}
	child, err := openDirectory(src, name, info)
	if err != nil {
		return err
	}
	defer child.Close()
	var out *os.Root
	missing := existing == nil
	if missing && !s.preview {
		if err := dst.Mkdir(name, 0700); err != nil {
			return err
		}
		existing, err = dst.Lstat(name)
		if err != nil || existing.Mode().Type() != os.ModeDir {
			return ErrFolder
		}
	}
	if missing {
		s.report.record(path, "folder", 0)
	}
	if existing != nil {
		if os.SameFile(existing, info) {
			return ErrOverlap
		}
		for _, d := range s.stack {
			if os.SameFile(existing, d) {
				return ErrOverlap
			}
		}
		out, err = openDirectory(dst, name, existing)
		if err != nil {
			return err
		}
		defer out.Close()
	}
	s.stack = append(s.stack, info)
	err = s.walk(child, out, path, depth+1)
	s.stack = s.stack[:len(s.stack)-1]
	return err
}

func stable(f *os.File, info os.FileInfo) bool {
	got, err := f.Stat()
	return err == nil && os.SameFile(got, info) && got.Size() == info.Size() && got.ModTime().Equal(info.ModTime())
}

func (s *scan) file(src, dst *os.Root, name string, info, existing os.FileInfo) (string, error) {
	if existing != nil && existing.Size() != info.Size() {
		return "conflict", nil
	}
	if existing == nil && s.preview {
		return "copy", nil
	}
	in, err := src.Open(name)
	if err != nil {
		return "", err
	}
	defer in.Close()
	if !stable(in, info) {
		return "", ErrChanged
	}
	if existing != nil {
		other, err := dst.Open(name)
		if err != nil {
			return "", err
		}
		defer other.Close()
		if !stable(other, existing) {
			return "", ErrChanged
		}
		for left := info.Size(); left > 0; {
			if err := s.ctx.Err(); err != nil {
				return "", err
			}
			n := min(left, int64(len(s.left)))
			if _, err := io.ReadFull(in, s.left[:n]); err != nil {
				return "", err
			}
			if _, err := io.ReadFull(other, s.right[:n]); err != nil {
				return "", err
			}
			if !bytes.Equal(s.left[:n], s.right[:n]) {
				return "conflict", nil
			}
			left -= n
		}
		if !stable(in, info) || !stable(other, existing) {
			return "", ErrChanged
		}
		return "same", nil
	}
	// Stage on the destination volume. A disconnect must not leave partial
	// bytes at the final name where they would block a later retry.
	temp := ".downplus-sync-" + rand.Text() + ".tmp"
	out, err := dst.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	created, err := out.Stat()
	defer func() {
		if now, e := dst.Lstat(temp); e == nil && created != nil && os.SameFile(now, created) {
			_ = dst.Remove(temp)
		}
	}()
	if err == nil {
		err = s.copy(in, out, info)
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return "", err
	}
	now, err := dst.Lstat(temp)
	if err != nil || !os.SameFile(now, created) || now.Size() != info.Size() {
		return "", ErrChanged
	}
	dir, err := dst.Open(".")
	if err != nil {
		return "", err
	}
	defer dir.Close()
	if err := s.ctx.Err(); err != nil {
		return "", err
	}
	if err := publish(dir, temp, name); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "conflict", nil
		}
		return "", err
	}
	return "copy", nil
}

func (s *scan) copy(in, out *os.File, info os.FileInfo) error {
	for left := info.Size(); left > 0; {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		n := min(left, int64(len(s.left)))
		if _, err := io.ReadFull(in, s.left[:n]); err != nil {
			return err
		}
		if _, err := out.Write(s.left[:n]); err != nil {
			return err
		}
		left -= n
	}
	if !stable(in, info) {
		return ErrChanged
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	return out.Sync()
}
