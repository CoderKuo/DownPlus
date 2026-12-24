package batch

import (
	"context"
	"errors"
	"os"
	"strings"
)

// Inspect checks exactly one portable path. Strip native path information from
// errors and never enumerate an unrelated sibling or descend into a leaf dir.
func Inspect(ctx context.Context, dir string, relative string) (Entry, error) {
	if len(relative) > maxPath || strings.Count(relative, "/") >= maxDepth {
		return Entry{}, errInvalid
	}
	for part := range strings.SplitSeq(relative, "/") {
		if !validName(part) {
			return Entry{}, errInvalid
		}
	}
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}
	e, err := inspect(ctx, dir, relative)
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			return Entry{}, pe.Err
		}
		return Entry{}, err
	}
	return e, nil
}

func inspect(ctx context.Context, dir string, relative string) (Entry, error) {
	root, err := openDir(dir, nil)
	if err != nil {
		return Entry{}, err
	}
	defer func() { root.Close() }()
	rest := relative
	for {
		part, next, more := strings.Cut(rest, "/")
		st, err := root.Lstat(part)
		if err != nil {
			return Entry{}, err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return Entry{}, errInvalid
		}
		if !more {
			e := Entry{Path: relative, Directory: st.IsDir()}
			if e.Directory {
				return e, nil
			}
			if !st.Mode().IsRegular() || st.Size() < 0 || st.Size() > maxTotal {
				return Entry{}, errInvalid
			}
			f, err := openRegular(root, part, os.O_RDONLY)
			if err != nil {
				return Entry{}, err
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil || !matches(info, st) {
				return Entry{}, errChanged
			}
			e.Size = info.Size()
			e.SHA256, err = stream(ctx, f, info, make([]byte, BlockSize), nil)
			return e, err
		}
		if !st.IsDir() {
			return Entry{}, errInvalid
		}
		child, err := root.OpenRoot(part)
		if err != nil {
			return Entry{}, err
		}
		root.Close()
		root = child
		actual, err := root.Stat(".")
		if err != nil || !os.SameFile(st, actual) {
			return Entry{}, errChanged
		}
		rest = next
	}
}
