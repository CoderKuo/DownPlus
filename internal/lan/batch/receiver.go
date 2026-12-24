package batch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"sync"
)

// Receiver accepts one sequential stream of blocks in manifest order. It owns
// the exclusive checkpoint lease until Close, Cancel, or successful Finish.
type Receiver struct {
	mu          sync.Mutex
	root        *os.Root
	stage       checkpoint
	plan        Manifest
	done, total int64
	recheck     bool
}

func openStage(ctx context.Context, root *os.Root, create bool) (*os.Root, error) {
	bad, err := aliases(ctx, root, ".", map[string]string{fold(stageName): stageName})
	if err != nil {
		return nil, err
	}
	if bad[stageName] {
		return nil, errStage
	}
	if create {
		if err := ensureDirs(root, stageName); err != nil {
			return nil, err
		}
	}
	info, err := root.Lstat(stageName)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errStage
	}
	stage, err := root.OpenRoot(stageName)
	if err != nil {
		return nil, err
	}
	st, err := stage.Stat(".")
	if err != nil || !os.SameFile(st, info) {
		stage.Close()
		return nil, errStage
	}
	return stage, nil
}

// Open never creates the user-selected directory. Resume only opens a matching
// checkpoint; a fresh transfer never implicitly discards an older one.
func Open(dir string, m Manifest, choices []Choice, resume bool) (*Receiver, error) {
	return OpenContext(context.Background(), dir, m, choices, resume)
}

// OpenContext also allows stopping a session between staging files. Never
// discard a prior checkpoint if the interrupted operation was a resume.
func OpenContext(ctx context.Context, dir string, m Manifest, choices []Choice, resume bool) (*Receiver, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	plan, err := selected(m, choices)
	if err != nil {
		return nil, err
	}
	root, err := openDir(dir, nil)
	if err != nil {
		return nil, err
	}
	if err := noConflicts(ctx, root, plan); err != nil {
		root.Close()
		return nil, err
	}
	stage, err := openStage(ctx, root, !resume)
	if err != nil {
		root.Close()
		return nil, err
	}
	r := &Receiver{root: root, plan: plan, total: plan.Total(), stage: checkpoint{dir: stage}}
	r.done, err = r.stage.acquire(ctx, m, plan, resume)
	if err == nil && resume {
		err = r.stage.checkParts(ctx, plan, r.done)
		r.recheck = r.done > 0
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		r.close(!resume)
		return nil, err
	}
	return r, nil
}

// Discard may run even when the final paths now conflict. Never remove a
// mismatched selection, another active receiver's files or a published path.
func Discard(dir string, m Manifest, choices []Choice) error {
	plan, err := selected(m, choices)
	if err != nil {
		return err
	}
	root, err := openDir(dir, nil)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	stage, err := openStage(context.Background(), root, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer stage.Close()
	p := checkpoint{dir: stage}
	if _, err := p.acquire(context.Background(), m, plan, true); err != nil {
		p.release(false)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return p.release(true)
}

func (r *Receiver) next() (int, Cursor) {
	if r.root != nil {
		left := r.done
		for i, e := range r.plan.Entries {
			if left < e.Size {
				return i, Cursor{e.ID, left}
			}
			left -= e.Size
		}
	}
	return -1, Cursor{}
}
func (r *Receiver) Next() (Cursor, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i, c := r.next()
	return c, i >= 0
}
func (r *Receiver) Progress() (done, total int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.done, r.total
}

func (r *Receiver) check() error {
	if r.root == nil {
		return os.ErrClosed
	}
	current, err := nativeDir(r.root.Name())
	if err != nil {
		return err
	}
	pinned, err := r.root.Stat(".")
	if err != nil || !os.SameFile(current, pinned) {
		return errChanged
	}
	stage, err := r.root.Lstat(stageName)
	if err != nil {
		return err
	}
	actual, err := r.stage.dir.Stat(".")
	if err != nil || !stage.IsDir() || !os.SameFile(stage, actual) {
		return errChanged
	}
	st, err := r.stage.dir.Lstat(r.stage.name)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || !os.SameFile(st, r.stage.info) {
		return errStage
	}
	if _, err := identity(r.stage.file); err != nil {
		return err
	}
	return nil
}

// VerifyPrefix runs on the transfer worker before the first network request,
// not under the exchange mutex. Direct writers use the same gate below.
func (r *Receiver) VerifyPrefix(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.verifyPrefix(ctx)
}

func (r *Receiver) verifyPrefix(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.root == nil {
		return os.ErrClosed
	}
	if !r.recheck {
		return nil
	}
	if err := r.check(); err != nil {
		return err
	}
	if err := r.stage.verifyPrefix(ctx, r.plan, r.done); err != nil {
		return err
	}
	r.recheck = false
	return nil
}

func (r *Receiver) Write(ctx context.Context, c Cursor, data []byte, digest string) error {
	return r.write(ctx, c, data, digest, (*os.File).WriteAt)
}

// Keep the write boundary local to this call so tests can exercise short
// writes and ENOSPC without altering the host disk or other receivers.
func (r *Receiver) write(ctx context.Context, c Cursor, data []byte, digest string, writeAt func(*os.File, []byte, int64) (int, error)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	i, expected := r.next()
	if i < 0 || c != expected || int64(len(data)) != min(int64(BlockSize), r.plan.Entries[i].Size-c.Offset) || len(digest) != 64 {
		return errBlock
	}
	hash := sha256.Sum256(data)
	if !strings.EqualFold(hex.EncodeToString(hash[:]), digest) {
		return errBlock
	}
	if err := r.verifyPrefix(ctx); err != nil {
		return err
	}
	if err := r.check(); err != nil {
		return err
	}
	f, err := r.stage.openPart(i, os.O_RDWR)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err == nil && (st.Size() < c.Offset || st.Size() > c.Offset+int64(len(data))) {
		err = errStage
	}
	if err == nil {
		var n int
		n, err = writeAt(f, data, c.Offset)
		if err == nil && n != len(data) {
			err = io.ErrShortWrite
		}
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	done := r.done + int64(len(data))
	if err := r.stage.commit(done, hash); err != nil {
		return err
	}
	r.done = done
	return nil
}

func (r *Receiver) verify(ctx context.Context, i int, e Entry, buf []byte) (os.FileInfo, error) {
	f, err := r.stage.openPart(i, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() != e.Size {
		return nil, errStage
	}
	digest, err := stream(ctx, f, st, buf, nil)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(e.SHA256, digest) {
		return nil, errIntegrity
	}
	return st, nil
}

// Finish checks every file before publishing any. Each link atomically claims
// one absent path. On a later I/O failure previously published files are never
// rolled back: they may already have been opened or replaced by the user.
func (r *Receiver) Finish(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.done != r.total {
		return errBlock
	}
	if err := r.check(); err != nil {
		return err
	}
	if err := r.verifyPrefix(ctx); err != nil {
		return err
	}
	verified := make([]os.FileInfo, len(r.plan.Entries))
	buf := make([]byte, BlockSize)
	for i, e := range r.plan.Entries {
		if e.Directory {
			continue
		}
		st, err := r.verify(ctx, i, e, buf)
		if err != nil {
			return err
		}
		verified[i] = st
	}
	publishMu.Lock()
	defer publishMu.Unlock()
	if err := r.check(); err != nil {
		return err
	}
	if err := noConflicts(ctx, r.root, r.plan); err != nil {
		return err
	}
	for _, e := range r.plan.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		dir := path.Dir(e.Path)
		if e.Directory {
			dir = e.Path
		}
		if err := ensureDirs(r.root, dir); err != nil {
			return err
		}
	}
	for i, e := range r.plan.Entries {
		if e.Directory {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		part := stageName + "/" + r.stage.part(i)
		st, err := r.root.Lstat(part)
		if err != nil || !matches(st, verified[i]) {
			return errStage
		}
		if err := r.root.Link(part, e.Path); err != nil {
			return err
		}
		dst, err := r.root.Lstat(e.Path)
		if err != nil || !matches(dst, verified[i]) {
			return errChanged
		}
	}
	return r.close(true)
}

func (r *Receiver) close(remove bool) error {
	if r.root == nil {
		return nil
	}
	err := errors.Join(r.stage.release(remove), r.stage.dir.Close(), r.root.Close())
	r.root = nil
	return err
}
func (r *Receiver) Close()  { r.mu.Lock(); defer r.mu.Unlock(); r.close(false) }
func (r *Receiver) Cancel() { r.mu.Lock(); defer r.mu.Unlock(); r.close(true) }
