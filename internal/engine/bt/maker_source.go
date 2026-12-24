package bt

import (
	"context"
	"crypto/sha1"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// Files are relative to a pinned root, never resolved from torrent metadata.
// offset is the file's start in the concatenated v1 byte stream.
type makerFile struct {
	path   string
	info   os.FileInfo
	offset int64
}

func (f makerFile) matches(st os.FileInfo) bool {
	return st != nil && st.Mode().Type() == f.info.Mode().Type() && st.Size() == f.info.Size() &&
		st.ModTime().Equal(f.info.ModTime()) && os.SameFile(f.info, st)
}

func (f makerFile) open(root *os.Root) (*os.File, error) {
	if st, err := root.Lstat(f.path); err != nil || !f.matches(st) {
		return nil, errMakerChanged
	}
	r, err := root.Open(f.path)
	if err != nil {
		return nil, errMakerSource
	}
	st, err := r.Stat()
	if err != nil || !f.matches(st) {
		r.Close()
		return nil, errMakerChanged
	}
	if !singleLink(r, st) {
		r.Close()
		return nil, errMakerSource
	}
	return r, nil
}

type makerJob struct {
	choice *MakerSelection
	status *MakerStatus
	report func(MakerStatus)
	last   time.Time
	root   *os.Root
	files  []makerFile
	dirs   []makerFile
}

func (j *makerJob) close() {
	if j.root != nil {
		j.root.Close()
	}
}

func (j *makerJob) notify(force bool) {
	if j.report != nil && (force || time.Since(j.last) >= 100*time.Millisecond) {
		j.report(*j.status)
		j.last = time.Now()
	}
}

func (j *makerJob) scan(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c, p := j.choice, j.status
	dir, first := c.path, "."
	if !c.Directory {
		dir, first = filepath.Dir(c.path), c.Name
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errMakerSource
	}
	j.root = root
	if st, err := os.Lstat(c.path); err != nil || st.Mode()&os.ModeSymlink != 0 || !os.SameFile(c.info, st) {
		return errMakerChanged
	}
	pathBytes := 0
	err = fs.WalkDir(root.FS(), first, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return errMakerSource
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path != "." && (!component(entry.Name()) || strings.Count(path, "/") >= 128 || len(path) > 4096) {
			return errMakerSource
		}
		rel := filepath.FromSlash(path)
		st, err := root.Lstat(rel)
		if err != nil || st.IsDir() != entry.IsDir() || (!st.IsDir() && !st.Mode().IsRegular()) || st.Mode()&os.ModeSymlink != 0 {
			return errMakerSource
		}
		f := makerFile{path: rel, info: st}
		if path == first && (!os.SameFile(c.info, st) || !c.Directory && !f.matches(c.info)) {
			return errMakerChanged
		}
		if st.IsDir() {
			if len(j.dirs) >= 100000 {
				return errMakerLimit
			}
			j.dirs = append(j.dirs, f)
			return nil
		}
		pathBytes += len(path)
		if pathBytes > maxMetadata || p.Files >= 100000 || st.Size() < 0 || st.Size() > int64(math.MaxUint32)*(16<<10)-p.Size {
			return errMakerLimit
		}
		j.files = append(j.files, f)
		p.Files++
		p.Size += st.Size()
		j.notify(false)
		return nil
	})
	if err != nil {
		return err
	}
	if p.Size == 0 {
		return errMakerEmpty
	}
	// Match the library's bytewise slash-separated ordering on every OS.
	slices.SortFunc(j.files, func(a, b makerFile) int {
		return strings.Compare(filepath.ToSlash(a.path), filepath.ToSlash(b.path))
	})
	var off int64
	for i := range j.files {
		j.files[i].offset = off
		off += j.files[i].info.Size()
	}
	p.PieceLength = metainfo.ChoosePieceLengthEx(metainfo.ChoosePieceLengthOpts{TotalLength: p.Size, MaxPieceSize: 16 << 20})
	count := (p.Size + p.PieceLength - 1) / p.PieceLength
	if count*sha1.Size > maxMetadata || count*(p.PieceLength/(16<<10)) > math.MaxUint32 {
		return errMakerLimit
	}
	p.Pieces, p.Phase = int(count), "hashing"
	j.notify(true)
	return nil
}

// Recheck the entire snapshot, not just the last file read: an earlier file
// may have changed, or a directory gained or lost a file during hashing.
func (j *makerJob) recheck(ctx context.Context) error {
	if st, err := os.Lstat(j.choice.path); err != nil || !os.SameFile(j.choice.info, st) || st.Mode()&os.ModeSymlink != 0 {
		return errMakerChanged
	}
	for _, entries := range [][]makerFile{j.dirs, j.files} {
		for _, f := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if st, err := j.root.Lstat(f.path); err != nil || !f.matches(st) {
				return errMakerChanged
			}
		}
	}
	return nil
}

// Hash a continuous stream, carrying incomplete pieces across file boundaries.
// Only one input is open at a time, even for a very large directory tree.
func (j *makerJob) hash(ctx context.Context) (*metainfo.Info, error) {
	p := j.status
	info := &metainfo.Info{Name: p.Name, PieceLength: p.PieceLength, Pieces: make([]byte, 0, p.Pieces*sha1.Size)}
	if !p.Directory {
		info.Length = p.Size
	}
	h := sha1.New()
	buf := make([]byte, 128<<10)
	for _, src := range j.files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		left := src.info.Size()
		if p.Directory {
			info.Files = append(info.Files, metainfo.FileInfo{Length: left, Path: strings.Split(filepath.ToSlash(src.path), "/")})
		}
		f, err := src.open(j.root)
		if err != nil {
			return nil, err
		}
		for left > 0 {
			if ctx.Err() != nil {
				f.Close()
				return nil, ctx.Err()
			}
			n := min(left, int64(len(buf)), p.PieceLength-p.Done%p.PieceLength)
			if _, err := io.ReadFull(f, buf[:n]); err != nil {
				f.Close()
				return nil, errMakerChanged
			}
			h.Write(buf[:n])
			left, p.Done = left-n, p.Done+n
			if p.Done%p.PieceLength == 0 || p.Done == p.Size {
				info.Pieces = h.Sum(info.Pieces)
				h.Reset()
			}
			j.notify(false)
		}
		f.Close()
	}
	j.notify(true)
	return info, ctx.Err()
}
