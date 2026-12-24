package core

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"downplus/internal/task"
)

type LibrarySearch struct {
	Items   []LibraryResult `json:"items"`
	Checked int             `json:"checked"`
	Skipped int             `json:"skipped"`
	Limited bool            `json:"limited"`
}

type LibraryRecovery struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Relative string `json:"relative"`
}

const (
	librarySearchDepth   = 32
	librarySearchEntries = 100000
	libraryMatchLimit    = 32
)

type missingLibraryFile struct {
	task  task.Task
	proof string
	index int
}

// Discovery never adopts a match. Use a snapshot of the missing records and
// release their leases before walking a potentially large user-selected tree.
func (m *Manager) FindMissingFiles(ctx context.Context, refs []LibraryRef, directory string) (LibrarySearch, error) {
	var out LibrarySearch
	if !validLibraryBatch(refs) {
		return out, errLibraryBatch
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return out, closing
	}
	ctx, release := m.migrationContext(ctx)
	reserved := make(map[string]bool, 2*len(m.items))
	for _, e := range m.items {
		reserved[strings.ToLower(e.task.Path())] = true
		reserved[strings.ToLower(e.task.Partial())] = true
	}
	m.mu.Unlock()
	defer release()
	directory = filepath.FromSlash(directory)
	root, err := openLibraryRoot(directory)
	if err != nil {
		return out, errLibraryPath
	}
	defer root.Close()
	bySize := make(map[int64][]missingLibraryFile)
	out.Items = make([]LibraryResult, len(refs))
	for i, ref := range refs {
		row := &out.Items[i]
		row.ID, row.Code = ref.ID, "noMatch"
		err := m.withLibraryTask(ctx, ref, func(ctx context.Context, lease libraryLease) error {
			t := lease.task
			if err := libraryMissing(t); err != nil {
				return err
			}
			proof, err := m.libraryProof(t)
			if err != nil {
				return err
			}
			if proof == "" && firstDigest(t.ExpectedSHA256, t.ExpectedSHA512, t.SHA256, t.SHA512, t.Checkpoint.Resource.SHA256, t.Checkpoint.Resource.SHA512) == "" {
				return errLibraryNoProof
			}
			bySize[t.Total] = append(bySize[t.Total], missingLibraryFile{t, proof, i})
			return ctx.Err()
		})
		if err != nil {
			row.Code = libraryCode(err)
		}
	}
	if len(bySize) == 0 {
		return out, nil
	}
	buf := make([]byte, task.BlockSize)
	visited := 0
	err = walkLibrary(ctx, root, "", 0, &visited, &out, func(parent *os.Root, rel string, info os.FileInfo) {
		candidates := bySize[info.Size()]
		if len(candidates) == 0 || reserved[strings.ToLower(filepath.Join(directory, rel))] || !validLibraryRelative(rel) {
			return
		}
		file := fileCareFile{root: parent, name: filepath.Base(rel), info: info}
		d, err := streamLibraryFile(ctx, file, nil, buf)
		if err != nil {
			out.Skipped++
			return
		}
		out.Checked++
		for _, target := range candidates {
			if _, err := d.compare(target.task, target.proof); err != nil {
				continue
			}
			if _, err := recoveryTask(target.task, directory, rel); err != nil {
				continue
			}
			row := &out.Items[target.index]
			if len(row.Matches) >= libraryMatchLimit {
				out.Limited = true
				continue
			}
			row.Code = "found"
			row.Matches = append(row.Matches, rel)
		}
	})
	if err != nil {
		return LibrarySearch{}, err
	}
	if !libraryRootCurrent(directory, root) {
		return LibrarySearch{}, errLibraryChanged
	}
	for i := range out.Items {
		row := &out.Items[i]
		if row.Code != "found" {
			continue
		}
		item, err := m.Get(row.ID)
		if err != nil || item.Revision != refs[i].Revision || libraryMissing(item) != nil {
			row.Code, row.Matches = "changed", nil
			continue
		}
		slices.Sort(row.Matches)
	}
	return out, ctx.Err()
}

// Read directories in bounded pages. Descend using pinned directory handles,
// never a joined absolute path. Ignore links, device files and partial files.
func walkLibrary(ctx context.Context, dir *os.Root, prefix string, depth int, visited *int, out *LibrarySearch, visit func(*os.Root, string, os.FileInfo)) error {
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		entries, readErr := f.ReadDir(128)
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if *visited >= librarySearchEntries {
				out.Limited = true
				return nil
			}
			*visited++
			name := entry.Name()
			rel := filepath.Join(prefix, name)
			info, err := dir.Lstat(name)
			if err != nil || info.Mode()&os.ModeSymlink != 0 || !utf8.ValidString(name) {
				out.Skipped++
				continue
			}
			if info.Mode().IsRegular() {
				visit(dir, rel, info)
				continue
			}
			if !info.IsDir() {
				continue
			}
			if depth >= librarySearchDepth {
				out.Limited = true
				continue
			}
			child, err := libraryChild(dir, name, info)
			if err != nil {
				out.Skipped++
				continue
			}
			err = walkLibrary(ctx, child, rel, depth+1, visited, out, visit)
			child.Close()
			if err != nil {
				out.Skipped++
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

func libraryChild(dir *os.Root, name string, info os.FileInfo) (*os.Root, error) {
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, info) {
		return nil, errLibraryPath
	}
	child, err := dir.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if actual, err := child.Stat("."); err != nil || !os.SameFile(info, actual) {
		child.Close()
		return nil, errLibraryChanged
	}
	return child, nil
}

// Keep the selected search root pinned during confirmation too. Each opened
// child must be the very directory we inspected, not a replacement link.
func openRecoveryFile(root *os.Root, rel string) (fileCareFile, error) {
	dir, err := root.OpenRoot(".")
	if err != nil {
		return fileCareFile{}, err
	}
	rest := filepath.ToSlash(filepath.FromSlash(rel))
	for {
		part, next, more := strings.Cut(rest, "/")
		if !more {
			return libraryFileIn(dir, part)
		}
		st, err := dir.Lstat(part)
		if err != nil {
			dir.Close()
			return fileCareFile{}, err
		}
		child, err := libraryChild(dir, part, st)
		dir.Close()
		if err != nil {
			return fileCareFile{}, err
		}
		dir, rest = child, next
	}
}

func validLibraryRelative(rel string) bool {
	native := filepath.FromSlash(rel)
	slash := filepath.ToSlash(native)
	if !filepath.IsLocal(native) || filepath.Clean(native) != native || !utf8.ValidString(native) ||
		strings.ContainsAny(slash, `:\`) || strings.Count(slash, "/") > librarySearchDepth {
		return false
	}
	for part := range strings.SplitSeq(slash, "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || strings.HasSuffix(strings.ToLower(part), ".downplus") {
			return false
		}
	}
	return true
}

func recoveryTask(t task.Task, dir, rel string) (task.Task, error) {
	if !validLibraryRelative(rel) {
		return task.Task{}, errLibraryPath
	}
	path := filepath.Join(dir, rel)
	t.Directory, t.Name = filepath.Dir(path), filepath.Base(path)
	t.Checkpoint.PartialPath = ""
	validated, err := task.New(t.Input)
	if err != nil || validated.Name != t.Name || validated.Directory != t.Directory {
		return task.Task{}, errLibraryPath
	}
	return t, nil
}

// Only the selected relative name is accepted from the result. The original
// must still be absent and we independently hash the candidate again before
// updating the record. Recovery never moves, deletes or writes a user's file.
func (m *Manager) RecoverCompletedFiles(ctx context.Context, picks []LibraryRecovery, directory string) ([]LibraryResult, error) {
	if len(picks) < 1 || len(picks) > 100 {
		return nil, errLibraryBatch
	}
	refs := make([]LibraryRef, len(picks))
	paths := make(map[string]string, len(picks))
	for i, pick := range picks {
		refs[i] = LibraryRef{pick.ID, pick.Revision}
		paths[pick.ID] = pick.Relative
	}
	directory = filepath.FromSlash(directory)
	root, err := openLibraryRoot(directory)
	if err != nil {
		return nil, errLibraryPath
	}
	defer root.Close()
	return libraryBatch(ctx, refs, func(ref LibraryRef, row *LibraryResult) error {
		return m.withLibraryTask(ctx, ref, func(ctx context.Context, lease libraryLease) error {
			t := lease.task
			if err := libraryMissing(t); err != nil {
				return err
			}
			next, err := recoveryTask(t, directory, paths[ref.ID])
			if err != nil {
				return err
			}
			candidate, err := openRecoveryFile(root, paths[ref.ID])
			if err != nil {
				return err
			}
			defer candidate.root.Close()
			if candidate.info.Size() != t.Total {
				return errLibraryMismatch
			}
			if !libraryRootCurrent(directory, root) {
				return errLibraryChanged
			}
			proof, err := m.libraryProof(t)
			if err != nil {
				return err
			}
			d, err := streamLibraryFile(ctx, candidate, nil, nil)
			if err != nil {
				return err
			}
			if _, err := d.compare(t, proof); err != nil {
				return err
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if err := m.checkLibraryLease(ctx, lease); err != nil {
				return err
			}
			if err := libraryMissing(t); err != nil {
				return err
			}
			if !libraryRootCurrent(directory, root) || !libraryUnchanged(next.Directory, candidate) {
				return errLibraryChanged
			}
			if err := m.libraryDestination(next, candidate.root, true); err != nil {
				return err
			}
			next.Checkpoint.ModTime = candidate.info.ModTime().UnixNano()
			if err := m.persist(lease.owner, next); err != nil {
				return err
			}
			row.Code = "recovered"
			return nil
		})
	})
}
