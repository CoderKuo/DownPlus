// Package aftercare handles completed archives. Archive metadata is never used
// to set permissions, create links, run commands or replace existing files.
package aftercare

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const (
	maxEntries = 10000
	maxFile    = 1 << 30
	maxTotal   = 4 << 30
	maxArchive = 2 << 30
	maxIndex   = 4 << 20
	Suffix     = ".extracted"
)

var (
	ErrLimit    = errors.New("archive exceeds extraction limits")
	ErrUnsafe   = errors.New("unsafe archive entry")
	ErrConflict = errors.New("archive name conflict")
	ErrMissing  = errors.New("7-Zip is not installed")
)

func Supported(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".zip", ".rar", ".7z":
		return true
	}
	return false
}

// Both backends submit the same plan. Only this package's writer can touch the
// destination, and it checks actual output against the declared size.
type member struct {
	name  string
	dir   bool
	size  uint64
	write func(io.Writer) error
}

func Extract(ctx context.Context, dir, name, sevenZip string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if !filepath.IsAbs(dir) || !Supported(name) || !validName(name) || strings.Contains(name, "/") {
		return ErrUnsafe
	}
	base, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer base.Close()
	st, err := base.Lstat(name)
	if err != nil || !st.Mode().IsRegular() {
		return ErrUnsafe
	}
	if st.Size() > maxArchive {
		return ErrLimit
	}
	f, err := base.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(st, opened) {
		return ErrUnsafe
	}
	var items []member
	if strings.EqualFold(filepath.Ext(name), ".zip") {
		items, err = zipPlan(ctx, f, st.Size())
	} else {
		if sevenZip == "" {
			return ErrMissing
		}
		path := filepath.Join(dir, name)
		run := command(sevenZip)
		// The external decoder reopens the path for each stream. Refuse a
		// replacement or symlink between the listing and any subsequent read.
		items, err = sevenPlan(ctx, f, path, func(ctx context.Context, w io.Writer, args ...string) error {
			current, err := os.Lstat(path)
			if err != nil || !current.Mode().IsRegular() || !os.SameFile(st, current) || current.Size() != st.Size() || !current.ModTime().Equal(st.ModTime()) {
				return ErrUnsafe
			}
			return run(ctx, w, args...)
		})
	}
	if err != nil {
		return err
	}
	return publish(ctx, base, name+Suffix, st.Size(), items)
}

// Keep Windows streams, device aliases and path separators out even when the
// same archive is unpacked on a POSIX filesystem.
func validName(name string) bool {
	if !fs.ValidPath(name) || name == "." || len(name) > 1024 || strings.Count(name, "/") >= 32 ||
		strings.ContainsAny(name, `\:*?"<>|`) || strings.IndexFunc(name, unicode.IsControl) >= 0 ||
		strings.IndexFunc(name, func(r rune) bool { return unicode.Is(unicode.Bidi_Control, r) }) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if len(part) > 255 || strings.TrimRight(part, ". ") != part {
			return false
		}
		stem, _, _ := strings.Cut(part, ".")
		switch strings.ToUpper(strings.TrimSpace(stem)) {
		case "AUX", "CON", "PRN", "NUL", "CONIN$", "CONOUT$",
			"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
			"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
			return false
		}
	}
	return filepath.IsLocal(filepath.FromSlash(name))
}

// Reserve all names first, including implicit directories. Reject rather than
// silently merge case aliases, duplicates or a file used as a parent.
func validate(items []member, packed int64) ([]string, error) {
	if len(items) > maxEntries {
		return nil, ErrLimit
	}
	if len(items) == 0 {
		return nil, ErrUnsafe
	}
	type node struct {
		name          string
		dir, explicit bool
	}
	seen := map[string]node{}
	var dirs []string
	var total uint64
	for _, m := range items {
		if !validName(m.name) || (m.dir && m.size != 0) {
			return nil, ErrUnsafe
		}
		if m.size > maxFile {
			return nil, ErrLimit
		}
		total += m.size
		if total > maxTotal || total > uint64(packed)*200+(2<<20) {
			return nil, ErrLimit
		}
		var prefix string
		for part := range strings.SplitSeq(m.name, "/") {
			prefix += part
			key := strings.ToUpper(prefix)
			last := prefix == m.name
			isDir := !last || m.dir
			old, exists := seen[key]
			if exists && (prefix != old.name || !old.dir || !isDir || (last && old.explicit)) {
				return nil, ErrConflict
			}
			if !exists && isDir {
				dirs = append(dirs, filepath.FromSlash(prefix))
			}
			seen[key] = node{prefix, isDir, last || old.explicit}
			if len(seen) > maxEntries {
				return nil, ErrLimit
			}
			prefix += "/"
		}
	}
	return dirs, nil
}

func publish(ctx context.Context, base *os.Root, dest string, packed int64, items []member) (err error) {
	dirs, err := validate(items, packed)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Mkdir, not MkdirAll or Rename: even an existing empty directory wins.
	if err := base.Mkdir(dest, 0700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ErrConflict
		}
		return err
	}
	out, err := base.OpenRoot(dest)
	if err != nil {
		base.Remove(dest)
		return err
	}
	var created []string
	defer func() {
		// Never recursively remove a directory another process may have used.
		if err != nil {
			for i := len(created) - 1; i >= 0; i-- {
				out.Remove(created[i])
			}
		}
		out.Close()
		if err != nil {
			base.Remove(dest)
		}
	}()
	for _, path := range dirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := out.Mkdir(path, 0700); err != nil {
			return err
		}
		created = append(created, path)
	}
	for _, m := range items {
		if m.dir {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.FromSlash(m.name)
		file, err := out.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		created = append(created, path)
		w := &boundedWriter{ctx, file, int64(m.size)}
		if err := errors.Join(m.write(w), file.Close()); err != nil {
			return err
		}
		if w.left != 0 {
			return io.ErrUnexpectedEOF
		}
	}
	return ctx.Err()
}

type boundedWriter struct {
	ctx  context.Context
	out  io.Writer
	left int64
}

func (w *boundedWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > w.left {
		return 0, ErrLimit
	}
	n, err := w.out.Write(p)
	w.left -= int64(n)
	return n, err
}

// Old Unix extra records can carry a link target even when the creator does not
// advertise a Unix mode in ExternalAttrs. Ignore ordinary timestamp/UID fields.
func linkMetadata(extra []byte) bool {
	le := binary.LittleEndian
	for len(extra) >= 4 {
		kind, n := le.Uint16(extra), int(le.Uint16(extra[2:]))
		extra = extra[4:]
		if n > len(extra) {
			return true
		}
		switch kind {
		case 0x000d: // PKWARE Unix: fixed fields followed by optional target
			if n > 12 {
				return true
			}
		case 0x756e: // ASi Unix: CRC, mode, size/device, uid, gid, optional target
			if n != 14 || le.Uint16(extra[4:])&0170000 == 0120000 {
				return true
			}
		}
		extra = extra[n:]
	}
	return len(extra) != 0
}

// Follow cancellation on compressed input too, even if the decoder is still
// consuming bytes before its next write to the bounded output stream.
type archiveReader struct {
	ctx context.Context
	r   io.ReaderAt
}

func (r archiveReader) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.ReadAt(p, off)
}

// Check the ordinary single-volume central directory before archive/zip can
// preallocate from a ZIP64 count. Do not process split or oversized indexes.
func zipPlan(ctx context.Context, f io.ReaderAt, size int64) ([]member, error) {
	buf := make([]byte, min(size, 65<<10))
	if _, err := f.ReadAt(buf, size-int64(len(buf))); err != nil {
		return nil, err
	}
	i := bytes.LastIndex(buf, []byte("PK\x05\x06"))
	if i < 0 || len(buf)-i < 22 {
		return nil, zip.ErrFormat
	}
	end := buf[i:]
	le := binary.LittleEndian
	count, length, offset := le.Uint16(end[10:]), le.Uint32(end[12:]), le.Uint32(end[16:])
	if count > maxEntries || length > maxIndex {
		return nil, ErrLimit
	}
	if le.Uint32(end[4:]) != 0 || le.Uint16(end[8:]) != count || int(le.Uint16(end[20:]))+22 != len(end) ||
		int64(offset)+int64(length) != size-int64(len(end)) || length == 0xffff {
		return nil, zip.ErrFormat
	}
	z, err := zip.NewReader(archiveReader{ctx, f}, size)
	if err != nil {
		return nil, err
	}
	if len(z.File) != int(count) {
		return nil, zip.ErrFormat
	}
	items := make([]member, 0, len(z.File))
	remaining := uint64(offset)
	for _, entry := range z.File {
		if entry.CompressedSize64 > remaining {
			return nil, ErrLimit
		}
		remaining -= entry.CompressedSize64
		mode := entry.Mode().Type()
		if (mode != 0 && mode != fs.ModeDir) || entry.Flags&1 != 0 || entry.ExternalAttrs&0x400 != 0 ||
			(entry.ExternalAttrs>>16)&0170000 == 0120000 || linkMetadata(entry.Extra) {
			return nil, ErrUnsafe
		}
		m := member{name: strings.TrimSuffix(entry.Name, "/"), dir: mode == fs.ModeDir, size: entry.UncompressedSize64}
		m.write = func(w io.Writer) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			r, err := entry.Open()
			if err != nil {
				return err
			}
			_, err = io.Copy(w, r) // read EOF to verify the ZIP checksum
			return errors.Join(err, r.Close())
		}
		items = append(items, m)
	}
	return items, nil
}
