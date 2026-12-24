package core

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"

	"downplus/internal/task"
)

// ErrMoveSourceRetained means the new path was committed. Retrying would be
// unsafe: the old path could now belong to another file.
var ErrMoveSourceRetained = errors.New("已更新任务路径，但未能移除原文件，请手动检查")
var errLibraryCleanup = errors.New("操作失败，目标目录可能有残留文件，请手动检查")

func (m *Manager) MoveCompletedFiles(ctx context.Context, refs []LibraryRef, directory string) ([]LibraryResult, error) {
	return libraryBatch(ctx, refs, func(ref LibraryRef, row *LibraryResult) error {
		row.Code = "moved"
		return m.MoveCompletedFile(ctx, ref.ID, ref.Revision, directory)
	})
}

func (m *Manager) MoveCompletedFile(ctx context.Context, id string, revision int64, directory string) error {
	return m.transferLibraryFile(ctx, LibraryRef{id, revision}, directory, true)
}

// CopyCompletedFile uses exactly the same ownership and publication checks,
// but neither changes the task revision nor removes its original file.
func (m *Manager) CopyCompletedFile(ctx context.Context, id string, revision int64, directory string) error {
	return m.transferLibraryFile(ctx, LibraryRef{id, revision}, directory, false)
}

func (m *Manager) transferLibraryFile(ctx context.Context, ref LibraryRef, directory string, move bool) error {
	return m.withLibraryTask(ctx, ref, func(ctx context.Context, lease libraryLease) (result error) {
		t := lease.task
		source, err := openLibraryFile(t.Directory, t.Name)
		if err != nil {
			return err
		}
		defer source.root.Close()
		if !libraryMetadata(t, source.info) {
			return errLibraryChanged
		}
		next := t
		next.Directory = filepath.FromSlash(directory)
		next.Checkpoint.PartialPath = ""
		dest, err := openLibraryRoot(next.Directory)
		if err != nil {
			return errLibraryPath
		}
		defer dest.Close()
		m.mu.Lock()
		err = m.libraryDestination(next, dest, false)
		m.mu.Unlock()
		if err != nil {
			return err
		}
		proof, err := m.libraryProof(t)
		if err != nil {
			return err
		}

		// Never copy a same-size replacement to a backup or shared volume,
		// even temporarily. Validate before writing the first byte there.
		buf := make([]byte, min(t.Total, task.BlockSize))
		original, err := streamLibraryFile(ctx, source, nil, buf)
		if err != nil {
			return err
		}
		if _, err := original.compare(t, proof); err != nil {
			return err
		}
		if !libraryUnchanged(t.Directory, source) || !libraryRootCurrent(next.Directory, dest) {
			return errLibraryChanged
		}

		// Stage on the target volume. Linking there, rather than renaming
		// across volumes, gives atomic create-if-absent publication.
		name := ".downplus-" + rand.Text() + ".downplus"
		out, err := dest.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		created, err := out.Stat()
		if err != nil || !os.SameFile(created, created) {
			out.Close()
			return errLibraryCleanup
		}
		defer func() {
			if name == "" {
				return
			}
			current, err := dest.Lstat(name)
			if err != nil || !current.Mode().IsRegular() || !os.SameFile(created, current) || dest.Remove(name) != nil {
				result = errLibraryCleanup
			}
		}()
		transferred, err := streamLibraryFile(ctx, source, out, buf)
		if err == nil && transferred != original {
			err = errLibraryMismatch
		}
		if err == nil {
			err = out.Sync()
		}
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		written, err := dest.Lstat(name)
		if err != nil || !written.Mode().IsRegular() || !os.SameFile(created, written) || written.Size() != t.Total {
			return errLibraryChanged
		}
		stage := fileCareFile{root: dest, name: name, info: written}
		copied, err := streamLibraryFile(ctx, stage, nil, buf)
		if err != nil {
			return err
		}
		if copied != original {
			return errLibraryMismatch
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		if err := m.checkLibraryLease(ctx, lease); err != nil {
			return err
		}
		if !libraryUnchanged(t.Directory, source) || !libraryUnchanged(next.Directory, stage) {
			return errLibraryChanged
		}
		if err := m.libraryDestination(next, dest, false); err != nil {
			return err
		}
		if err := dest.Link(name, next.Name); err != nil {
			return err
		}
		if !unchanged(dest, next.Name, written) {
			return errLibraryCleanup
		}
		rollback := func(cause error) error {
			if !unchanged(dest, next.Name, written) || dest.Remove(next.Name) != nil {
				return errLibraryCleanup
			}
			return cause
		}
		if !unchanged(dest, name, written) || dest.Remove(name) != nil {
			return rollback(errLibraryCleanup)
		}
		name = ""
		if !move {
			return nil
		}
		next.Checkpoint.ModTime = written.ModTime().UnixNano()
		if err := m.persist(lease.owner, next); err != nil {
			return rollback(err)
		}
		// Never remove a source until both the published copy and SQLite
		// update are durable. Re-check both names after the transaction.
		if !libraryUnchanged(next.Directory, fileCareFile{dest, next.Name, written}) || !libraryUnchanged(t.Directory, source) || source.root.Remove(t.Name) != nil {
			return ErrMoveSourceRetained
		}
		return nil
	})
}
