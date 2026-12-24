package bt

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"downplus/internal/engine"
	"downplus/internal/task"
)

// Every file spans a contiguous sequence of selected pieces in the packed
// container. Neighbour bytes needed for piece verification are never exported.
func (j *transfer) reader(f task.TorrentFile) io.Reader {
	if f.Size == 0 {
		return bytes.NewReader(nil)
	}
	pos := j.m.offsets[f.Index]
	base := j.store.positions[pos/j.m.pieceLength]
	return io.NewSectionReader(j.store.file, base+pos%j.m.pieceLength, f.Size)
}

type cancellable struct {
	ctx context.Context
	r   io.Reader
}

func (c cancellable) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

func (j *transfer) digest(ctx context.Context) error {
	for _, f := range j.m.info.Files {
		if f.Priority == 0 {
			continue
		}
		a, b := sha256.New(), sha512.New()
		n, err := io.Copy(io.MultiWriter(a, b), cancellable{ctx, j.reader(f)})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || n != f.Size {
			return diskError
		}
		j.t.SHA256, j.t.SHA512 = hex.EncodeToString(a.Sum(nil)), hex.EncodeToString(b.Sum(nil))
		if (j.t.ExpectedSHA256 != "" && !strings.EqualFold(j.t.SHA256, j.t.ExpectedSHA256)) || (j.t.ExpectedSHA512 != "" && !strings.EqualFold(j.t.SHA512, j.t.ExpectedSHA512)) {
			return engine.ProblemFor("digest", "选中文件摘要不匹配，未发布文件，已保留分片")
		}
	}
	return nil
}

func ensureDir(root *os.Root, name string, reuse bool) error {
	err := root.Mkdir(name, 0700)
	if err == nil {
		return nil
	}
	if !errors.Is(err, os.ErrExist) {
		return diskError
	}
	if !reuse {
		return occupied
	}
	st, err := root.Lstat(name)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return occupied
	}
	return nil
}

func (j *transfer) publish(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ensureDir(j.root, j.t.Name, j.t.Checkpoint.Sealed); err != nil {
		return err
	}
	out, err := j.root.OpenRoot(j.t.Name)
	if err != nil {
		return diskError
	}
	defer out.Close()
	buf := make([]byte, 256<<10)
	for _, f := range j.m.info.Files {
		if f.Priority == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		dir := ""
		parts := strings.Split(f.Path, "/")
		for _, part := range parts[:len(parts)-1] {
			dir = filepath.Join(dir, part)
			if err := ensureDir(out, dir, true); err != nil {
				return err
			}
		}
		if err := j.publishFile(ctx, out, f, buf); err != nil {
			return err
		}
	}
	return nil
}

func (j *transfer) publishFile(ctx context.Context, out *os.Root, f task.TorrentFile, buf []byte) error {
	name := filepath.FromSlash(f.Path)
	st, err := out.Lstat(name)
	if !errors.Is(err, os.ErrNotExist) {
		if err != nil || !j.t.Checkpoint.Sealed || !st.Mode().IsRegular() || st.Size() != f.Size {
			return occupied
		}
		// A previous run may have linked this file before pausing or crashing.
		// Accept an exact match only; never reopen an existing file for writing.
		prior, err := out.Open(name)
		if err != nil {
			return occupied
		}
		defer prior.Close()
		if opened, err := prior.Stat(); err != nil || !os.SameFile(st, opened) {
			return occupied
		}
		a, b := sha256.New(), sha256.New()
		n, err := io.CopyBuffer(a, cancellable{ctx, j.reader(f)}, buf)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || n != f.Size {
			return diskError
		}
		n, err = io.CopyBuffer(b, cancellable{ctx, prior}, buf)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || n != f.Size || !bytes.Equal(a.Sum(nil), b.Sum(nil)) {
			return occupied
		}
		return nil
	}
	tmp := "." + rand.Text() + ".downplus"
	file, err := out.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return diskError
	}
	defer out.Remove(tmp)
	n, err := io.CopyBuffer(file, cancellable{ctx, j.reader(f)}, buf)
	if err == nil {
		err = file.Sync()
	}
	if file.Close() != nil || err != nil || n != f.Size {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return diskError
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := out.Link(tmp, name); err != nil {
		if errors.Is(err, os.ErrExist) {
			return occupied
		}
		return engine.ProblemFor("io", "无法安全发布 BT 文件，请检查下载目录是否支持硬链接")
	}
	return nil
}
