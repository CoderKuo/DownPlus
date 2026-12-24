package bt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
)

var (
	diskError = engine.ProblemFor("io", "无法读写 BT 数据，请检查目录权限和剩余空间，已有数据已保留")
	occupied  = engine.ProblemFor("io", "BT 目标或暂存路径已被占用，未覆盖已有数据")
	missing   = engine.ProblemFor("missing", "BT 暂存文件已移动或缺失，已保留检查点")
)

// The swarm never opens a path from metadata. One task-bound, appendable
// container holds just the requested pieces (including any shared edges).
// This avoids creating unselected files and huge sparse gaps on Windows.
type pieceStore struct {
	ctx       context.Context
	limit     limiter.Pair
	file      *os.File
	positions []int64 // -1 for unwanted pieces, otherwise offset after packing
	fault     chan error

	mu       sync.Mutex
	bits     []byte // only pieces the library has actually hash-verified
	checking []bool
	pending  int
}

func (m *layout) positions() []int64 {
	out := make([]int64, m.info.Pieces)
	for i, f := range m.info.Files {
		if f.Priority == 0 || f.Size == 0 {
			continue
		}
		begin, end := m.offsets[i]/m.pieceLength, (m.offsets[i]+f.Size-1)/m.pieceLength
		for j := begin; j <= end; j++ {
			out[j] = 1
		}
	}
	offset := int64(sha256.Size)
	for j, wanted := range out {
		out[j] = -1
		if wanted > 0 {
			out[j] = offset
			offset += m.pieceLength
		}
	}
	return out
}

func (m *layout) header(t task.Task) []byte {
	h := sha256.New()
	io.WriteString(h, "DownPlus BT 1\x00"+t.ID+"\x00"+m.info.Hash)
	for _, f := range m.info.Files {
		if f.Priority == 0 {
			h.Write([]byte{0})
		} else {
			h.Write([]byte{1})
		}
	}
	return h.Sum(nil)
}

func openPartial(root *os.Root, t task.Task, header []byte) (*os.File, error) {
	name := filepath.Base(t.Partial())
	st, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		if t.Downloaded > 0 || t.Checkpoint.Sealed || t.Checkpoint.Resource.Source != "" {
			return nil, missing
		}
		f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return nil, diskError
		}
		if _, err := f.Write(header); err != nil {
			f.Close()
			return nil, diskError
		}
		return f, nil
	}
	if err != nil || !st.Mode().IsRegular() {
		return nil, occupied
	}
	f, err := root.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return nil, diskError
	}
	opened, err := f.Stat()
	buf := make([]byte, len(header))
	if err != nil || !os.SameFile(st, opened) || !singleLink(f, opened) {
		f.Close()
		return nil, occupied
	}
	if _, err := f.ReadAt(buf, 0); err != nil || !bytes.Equal(header, buf) {
		f.Close()
		return nil, wrongHash
	}
	return f, nil
}

func newStore(ctx context.Context, p engine.PreparedTask, m *layout, info *metainfo.Info, file *os.File) (*pieceStore, error) {
	st, err := file.Stat()
	if err != nil {
		return nil, diskError
	}
	cp := p.Task.Checkpoint
	s := &pieceStore{ctx: ctx, file: file, limit: limiter.Pair{Global: p.GlobalLimit, Task: p.TaskLimit}, positions: m.positions(), fault: make(chan error, 1),
		bits: make([]byte, (m.info.Pieces+7)/8), checking: make([]bool, m.info.Pieces)}
	if s.limit.Task == nil && p.Task.SpeedLimit > 0 {
		s.limit.Task = limiter.New(p.Task.SpeedLimit)
	}
	trusted := !p.FullCheck && !cp.Interrupted && !cp.Conflict && cp.ModTime == st.ModTime().UnixNano() && cp.Resource.Source == m.info.Hash && len(cp.BTPieces) == len(s.bits)
	for j, pos := range s.positions {
		if pos < 0 || pos >= st.Size() {
			continue
		}
		if st.Size()-pos < m.pieceLength && st.Size()-pos < info.Piece(j).Length() {
			continue // definitely truncated; no point hashing the partial tail
		}
		if !trusted {
			// Completion.Ok=false asks anacrolix to rehash the local bytes.
			s.checking[j] = true
			s.pending++
		} else if has(cp.BTPieces, j) {
			s.bits[j/8] |= 1 << (j % 8)
		}
	}
	return s, nil
}

func has(bits []byte, i int) bool { return bits[i/8]&(1<<(i%8)) != 0 }

func (s *pieceStore) snapshot() ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.bits), s.pending > 0
}

func (s *pieceStore) fail(err error) {
	if err == nil || s.ctx.Err() != nil {
		return
	}
	select {
	case s.fault <- diskError:
	default:
	}
}

func (s *pieceStore) OpenTorrent(ctx context.Context, info *metainfo.Info, hash metainfo.Hash) (storage.TorrentImpl, error) {
	if s.file == nil || info.NumPieces() != len(s.positions) {
		return storage.TorrentImpl{}, badMetadata
	}
	return storage.TorrentImpl{Piece: func(p metainfo.Piece) storage.PieceImpl {
		return piece{s, p.Index()}
	}}, nil
}

type piece struct {
	store *pieceStore
	index int
}

func (p piece) Completion() storage.Completion {
	s := p.store
	s.mu.Lock()
	defer s.mu.Unlock()
	return storage.Completion{Ok: !s.checking[p.index], Complete: has(s.bits, p.index)}
}

func (p piece) mark(complete bool) error {
	s, i := p.store, p.index
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checking[i] {
		s.checking[i] = false
		s.pending--
	}
	if complete {
		s.bits[i/8] |= 1 << (i % 8)
	} else {
		s.bits[i/8] &^= 1 << (i % 8)
	}
	return nil
}
func (p piece) MarkComplete() error    { return p.mark(true) }
func (p piece) MarkNotComplete() error { return p.mark(false) }

func (p piece) ReadAt(data []byte, off int64) (int, error) {
	s := p.store
	pos := s.positions[p.index]
	if pos < 0 || off < 0 {
		return 0, io.EOF
	}
	n, err := s.file.ReadAt(data, pos+off)
	if err != nil && !errors.Is(err, io.EOF) {
		s.fail(err)
	}
	return n, err
}

func (p piece) WriteAt(data []byte, off int64) (int, error) {
	s := p.store
	pos := s.positions[p.index]
	if pos < 0 || off < 0 {
		return 0, os.ErrInvalid
	}
	// Chunk writes run outside the torrent client lock. Throttle them using
	// the same live buckets as the other engines, rather than one per peer.
	for remaining := len(data); remaining > 0; {
		n, err := s.limit.Take(s.ctx, remaining)
		if err != nil {
			return 0, err
		}
		remaining -= n
	}
	n, err := s.file.WriteAt(data, pos+off)
	if err != nil {
		s.fail(err)
	}
	return n, err
}

// Counts the intersection with each selected file, not a sum of whole pieces.
func (m *layout) progress(bits []byte) (*task.TorrentInfo, int64) {
	view := m.info
	view.Files = slices.Clone(m.info.Files)
	view.Trackers = slices.Clone(m.info.Trackers)
	for i := range view.Pieces {
		if has(bits, i) {
			view.CompletedPieces++
		}
	}
	var total int64
	for i := range view.Files {
		f := &view.Files[i]
		if f.Priority == 0 || f.Size == 0 {
			continue
		}
		lo, hi := m.offsets[i], m.offsets[i]+f.Size
		for j := lo / m.pieceLength; j*m.pieceLength < hi; j++ {
			if has(bits, int(j)) {
				f.Downloaded += min(hi, (j+1)*m.pieceLength) - max(lo, j*m.pieceLength)
			}
		}
		total += f.Downloaded
	}
	return &view, total
}
