package batch

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// A native picker path must be absolute and may not go through a symlink,
// junction or device namespace. Capture Windows' lazy file identity now.
func nativeDir(name string) (os.FileInfo, error) {
	if !filepath.IsAbs(name) || strings.HasPrefix(filepath.VolumeName(name), `\\`) || filepath.Clean(name) != filepath.FromSlash(name) {
		return nil, errInvalid
	}
	name = filepath.FromSlash(name)
	// Check parents first: an invalid intermediate link must not even cause
	// an Lstat of a child in a different directory or on a network share.
	for i := len(filepath.VolumeName(name)) + 1; i <= len(name); i++ {
		if i < len(name) && !os.IsPathSeparator(name[i]) {
			continue
		}
		st, err := os.Lstat(name[:i])
		if err != nil {
			return nil, err
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return nil, errChanged
		}
		if i == len(name) && os.SameFile(st, st) {
			return st, nil
		}
	}
	return nil, errChanged
}

func openDir(name string, expected os.FileInfo) (*os.Root, error) {
	st, err := nativeDir(name)
	if err != nil {
		return nil, err
	}
	if expected != nil && !os.SameFile(expected, st) {
		return nil, errChanged
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(st, actual) {
		root.Close()
		return nil, errChanged
	}
	return root, nil
}

func matches(st, expected os.FileInfo) bool {
	return st != nil && st.Mode().Type() == expected.Mode().Type() && os.SameFile(st, expected) && st.ModTime().Equal(expected.ModTime()) && st.Size() == expected.Size()
}

// stream hashes at most one block at a time. Source selections also keep the
// 32-byte fingerprint of each block (at most ~2 MiB for a full batch), so a
// same-size in-place edit with a restored mtime cannot leak replacement data.
func stream(ctx context.Context, f *os.File, st os.FileInfo, buf []byte, blocks *[][sha256.Size]byte) (string, error) {
	h := sha256.New()
	for left := st.Size(); left > 0; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		b := buf[:min(int64(len(buf)), left)]
		if _, err := io.ReadFull(f, b); err != nil {
			return "", err
		}
		h.Write(b)
		if blocks != nil {
			*blocks = append(*blocks, sha256.Sum256(b))
		}
		left -= int64(len(b))
	}
	now, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !matches(now, st) {
		return "", errChanged
	}
	return hex.EncodeToString(h.Sum(nil)), ctx.Err()
}

type snapshot struct {
	parent string
	info   os.FileInfo
	// Directory and file identities relative to this native parent.
	nodes map[string]os.FileInfo
	// A sync may add siblings to this tree while the original selection is
	// being sent. Its directory identities stay pinned; its list never grows.
	syncTree bool
}

type item struct {
	entry  Entry
	tree   *snapshot
	blocks [][sha256.Size]byte
}

// Source owns a view of immutable snapshots. Reads reopen under the pinned
// identity and verify every component; no descriptors are kept per tree node.
type Source struct {
	mu       sync.RWMutex
	manifest Manifest
	items    map[string]*item
}

func Select(ctx context.Context, paths []string) (*Source, error) {
	return selectSource(ctx, paths, false, nil)
}

// SyncSource restores only paths from the previously approved manifest. Never
// enumerate or hash new children that arrived in the other direction.
func SyncSource(ctx context.Context, dir string, prior *Manifest) (*Source, error) {
	if prior == nil {
		return selectSource(ctx, []string{dir}, true, nil)
	}
	return restore(ctx, []string{dir}, *prior, true)
}

func selectSource(ctx context.Context, paths []string, syncTree bool, children map[string][]string) (*Source, error) {
	if len(paths) == 0 || len(paths) > maxEntries {
		return nil, errInvalid
	}
	s := &Source{manifest: Manifest{ID: rand.Text()}, items: make(map[string]*item)}
	buf := make([]byte, BlockSize)
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !filepath.IsAbs(p) || filepath.Clean(p) != filepath.FromSlash(p) || !validName(filepath.Base(p)) {
			return nil, errInvalid
		}
		parent := filepath.Dir(p)
		root, err := openDir(parent, nil)
		if err != nil {
			return nil, err
		}
		info, err := root.Stat(".")
		if err == nil {
			tree := &snapshot{parent: parent, info: info, nodes: make(map[string]os.FileInfo), syncTree: syncTree}
			err = s.scan(ctx, tree, root, filepath.Base(p), buf, children)
		}
		root.Close()
		if err != nil {
			return nil, err
		}
	}
	if err := s.manifest.Validate(); err != nil {
		return nil, err
	}
	if err := s.CheckContext(ctx); err != nil {
		return nil, err
	}
	return s, ctx.Err()
}

func (s *Source) scan(ctx context.Context, t *snapshot, root *os.Root, name string, buf []byte, children map[string][]string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(s.items) >= maxEntries || len(name) > maxPath || strings.Count(name, "/") >= maxDepth || !validName(filepath.Base(name)) {
		return errInvalid
	}
	st, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !st.IsDir() && !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return errInvalid
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !matches(info, st) {
		return errChanged
	}
	it := &item{entry: Entry{ID: rand.Text(), Path: name, Directory: st.IsDir()}, tree: t}
	if !st.IsDir() {
		if st.Size() < 0 || st.Size() > maxTotal-s.manifest.Total() {
			return errInvalid
		}
		it.entry.Size = st.Size()
		it.blocks = make([][sha256.Size]byte, 0, (st.Size()+BlockSize-1)/BlockSize)
		it.entry.SHA256, err = stream(ctx, f, info, buf, &it.blocks)
		if err != nil {
			return err
		}
	}
	t.nodes[name] = info
	s.items[it.entry.ID] = it
	s.manifest.Entries = append(s.manifest.Entries, it.entry)
	if st.IsDir() {
		names := children[name]
		if children == nil {
			// Never materialize an unbounded directory listing.
			names, err = f.Readdirnames(maxEntries - len(s.items) + 1)
			if err != nil && err != io.EOF {
				return err
			}
			if len(names) > maxEntries-len(s.items) {
				return errInvalid
			}
			slices.Sort(names)
		}
		for _, child := range names {
			if err := s.scan(ctx, t, root, name+"/"+child, buf, children); err != nil {
				return err
			}
		}
	}
	return nil
}

func Restore(ctx context.Context, paths []string, expected Manifest) (*Source, error) {
	return restore(ctx, paths, expected, false)
}

func restore(ctx context.Context, paths []string, expected Manifest, syncTree bool) (*Source, error) {
	if err := expected.Validate(); err != nil {
		return nil, err
	}
	var children map[string][]string
	if syncTree {
		children = make(map[string][]string)
		for _, entry := range expected.Entries {
			parent := path.Dir(entry.Path)
			children[parent] = append(children[parent], path.Base(entry.Path))
		}
		if roots := children["."]; len(roots) != 1 || roots[0] != filepath.Base(paths[0]) {
			return nil, errChanged
		}
	}
	s, err := selectSource(ctx, paths, syncTree, children)
	if err != nil {
		return nil, err
	}
	if len(s.items) != len(expected.Entries) {
		return nil, errChanged
	}
	byPath := make(map[string]*item, len(s.items))
	for _, it := range s.items {
		byPath[it.entry.Path] = it
	}
	clear(s.items)
	for _, e := range expected.Entries {
		it := byPath[e.Path]
		if it == nil || it.entry.Directory != e.Directory || it.entry.Size != e.Size || !strings.EqualFold(it.entry.SHA256, e.SHA256) {
			return nil, errChanged
		}
		it.entry = e
		s.items[e.ID] = it
	}
	s.manifest = Manifest{expected.ID, slices.Clone(expected.Entries)}
	return s, nil
}

func (s *Source) Manifest() Manifest {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Manifest{s.manifest.ID, slices.Clone(s.manifest.Entries)}
}

func (s *Source) Subset(ids []string) (*Source, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.items == nil {
		return nil, os.ErrClosed
	}
	if len(ids) == 0 || len(ids) > len(s.items) {
		return nil, errInvalid
	}
	sub := &Source{manifest: Manifest{ID: rand.Text()}, items: make(map[string]*item)}
	for _, id := range ids {
		if s.items[id] == nil || sub.items[id] != nil {
			return nil, errInvalid
		}
		sub.items[id] = s.items[id]
	}
	for _, e := range s.manifest.Entries {
		if sub.items[e.ID] != nil {
			sub.manifest.Entries = append(sub.manifest.Entries, e)
		}
	}
	return sub, nil
}

func (it *item) check(root *os.Root) error {
	for name := it.entry.Path; ; {
		st, err := root.Lstat(name)
		if err != nil {
			return err
		}
		expected := it.tree.nodes[name]
		if it.tree.syncTree && expected.IsDir() {
			if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || !os.SameFile(st, expected) {
				return errChanged
			}
		} else if !matches(st, expected) {
			return errChanged
		}
		i := strings.LastIndexByte(name, '/')
		if i < 0 {
			return nil
		}
		name = name[:i]
	}
}

func (s *Source) Check() error {
	return s.CheckContext(context.Background())
}

func (s *Source) CheckContext(ctx context.Context) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.items == nil {
		return os.ErrClosed
	}
	var last *snapshot
	var root *os.Root
	defer func() {
		if root != nil {
			root.Close()
		}
	}()
	for _, e := range s.manifest.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		it := s.items[e.ID]
		if last != it.tree {
			if root != nil {
				root.Close()
			}
			last = it.tree
			var err error
			root, err = openDir(last.parent, last.info)
			if err != nil {
				return err
			}
		}
		if err := it.check(root); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (s *Source) Read(ctx context.Context, c Cursor) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.items == nil {
		return nil, os.ErrClosed
	}
	it := s.items[c.ID]
	if it == nil || c.Offset < 0 || c.Offset%BlockSize != 0 || c.Offset >= it.entry.Size {
		return nil, errBlock
	}
	root, err := openDir(it.tree.parent, it.tree.info)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := it.check(root); err != nil {
		return nil, err
	}
	f, err := root.Open(it.entry.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !matches(info, it.tree.nodes[it.entry.Path]) {
		return nil, errChanged
	}
	b := make([]byte, min(int64(BlockSize), it.entry.Size-c.Offset))
	if _, err := f.ReadAt(b, c.Offset); err != nil {
		return nil, err
	}
	if sha256.Sum256(b) != it.blocks[c.Offset/BlockSize] {
		return nil, errChanged
	}
	if err := it.check(root); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return b, nil
}

func (s *Source) Close() { s.mu.Lock(); defer s.mu.Unlock(); s.items = nil }
