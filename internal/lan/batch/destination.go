package batch

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"sync"
)

// Serialize the last conflict scan and publication across receivers, including
// on case-sensitive disks where a hard link alone can't enforce Unicode folds.
var publishMu sync.Mutex

// Only remember matching names. An existing destination may be arbitrarily large.
func aliases(ctx context.Context, root *os.Root, parent string, wanted map[string]string) (map[string]bool, error) {
	f, err := root.Open(parent)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	bad := make(map[string]bool)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		names, err := f.Readdirnames(128)
		for _, name := range names {
			if expected, ok := wanted[fold(strings.TrimRight(name, " ."))]; ok && expected != name {
				bad[expected] = true
			}
		}
		if err == io.EOF {
			return bad, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func isDir(root *os.Root, name string) (bool, error) {
	st, err := root.Lstat(name)
	if err != nil {
		return false, err
	}
	return st.IsDir() && st.Mode()&os.ModeSymlink == 0, nil
}

// Inspect each existing parent before descending. A mismatched parent spelling,
// symlink or regular file conflicts with all entries in that subtree.
func conflicts(ctx context.Context, root *os.Root, m Manifest) ([]string, error) {
	children := make(map[string]map[string]string)
	for _, e := range m.Entries {
		for p := e.Path; p != "."; p = path.Dir(p) {
			d, b := path.Dir(p), path.Base(p)
			if children[d] == nil {
				children[d] = make(map[string]string)
			}
			children[d][fold(b)] = b
		}
	}
	scanned := make(map[string]map[string]bool)
	var ids []string
	for _, e := range m.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		parent := "."
		for name := range strings.SplitSeq(e.Path, "/") {
			if scanned[parent] == nil {
				bad, err := aliases(ctx, root, parent, children[parent])
				if err != nil {
					return nil, err
				}
				scanned[parent] = bad
			}
			if scanned[parent][name] {
				ids = append(ids, e.ID)
				break
			}
			p := path.Join(parent, name)
			dir, err := isDir(root, p)
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			if err != nil {
				return nil, err
			}
			if !dir || p == e.Path && !e.Directory {
				ids = append(ids, e.ID)
				break
			}
			parent = p
		}
	}
	return ids, nil
}

// Conflicts is a read-only preflight; it does not reserve names or create staging.
func Conflicts(dir string, m Manifest) ([]string, error) {
	return ConflictsContext(context.Background(), dir, m)
}

// ConflictsContext can interrupt scans of large existing destination directories.
func ConflictsContext(ctx context.Context, dir string, m Manifest) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	root, err := openDir(dir, nil)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return conflicts(ctx, root, m)
}

func noConflicts(ctx context.Context, root *os.Root, m Manifest) error {
	ids, err := conflicts(ctx, root, m)
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		return os.ErrExist
	}
	return nil
}

func ensureDirs(root *os.Root, name string) error {
	if name == "." {
		return nil
	}
	current := "."
	for part := range strings.SplitSeq(name, "/") {
		current = path.Join(current, part)
		if err := root.Mkdir(current, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		ok, err := isDir(root, current)
		if err != nil {
			return err
		}
		if !ok {
			return errChanged
		}
	}
	return nil
}
