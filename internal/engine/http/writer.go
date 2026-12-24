package httpengine

import (
	"bytes"
	"io"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

// An unfinished block can be extended over multiple requests. Only unfinished
// blocks need hash state. Completed blocks queue a 32-byte digest until Sync.
type partialBlock struct {
	task.Block
	hash *blake3.Hasher
}
type blockWriter struct {
	open                map[int64]*partialBlock
	changed             []task.Block
	dirty               bool
	lastEvent, lastSync time.Time
	lastCount, speed    int64
}

func (s *session) blockAt(pos int64) (*partialBlock, error) {
	w := &s.writer
	if w.open == nil {
		w.open = make(map[int64]*partialBlock)
	}
	index := pos / task.BlockSize
	if b := w.open[index]; b != nil {
		if b.End() != pos {
			return nil, badRange()
		}
		return b, nil
	}
	b := &partialBlock{Block: task.Block{Index: index, Length: pos % task.BlockSize}, hash: blake3.New()}
	if b.Length != 0 {
		// Recreate only this prefix's streaming state, not a hash over the file.
		n, err := io.Copy(b.hash, io.NewSectionReader(s.file, b.Start(), b.Length))
		if err != nil || n != b.Length {
			return nil, disk()
		}
		b.hash.Sum(b.Hash[:0])
		found := false
		for _, old := range s.blocks {
			if old == b.Block {
				found = true
				break
			}
		}
		if !found {
			return nil, conflict("本地尾块与检查点不一致，请重新校验")
		}
	}
	w.open[index] = b
	return b, nil
}

// The segment coordinator serializes this method, Sync, and all reports. No
// checkpoint can include the byte count of a partially recorded file write.
func (s *session) appendAt(pos int64, data []byte) error {
	w := &s.writer
	for len(data) > 0 {
		b, err := s.blockAt(pos)
		if err != nil {
			return err
		}
		n := min(int64(len(data)), task.BlockSize-b.Length)
		if pos < s.unconfirmedEnd && pos >= s.originalHigh {
			n = min(n, s.unconfirmedEnd-pos)
			onDisk := make([]byte, n)
			if _, err := s.file.ReadAt(onDisk, pos); err != nil {
				return disk()
			}
			if !bytes.Equal(onDisk, data[:n]) {
				return conflict("中断时未确认的本地数据与远端不符")
			}
		} else if _, err := s.file.WriteAt(data[:n], pos); err != nil {
			return writeFailure(err)
		}
		b.hash.Write(data[:n])
		b.Length += n
		pos += n
		data = data[n:]
		s.count += n
		if s.mapView != nil {
			s.mapView.add(pos-n, pos, false)
		}
		s.high = max(s.high, pos)
		w.dirty = true
		if b.Length == task.BlockSize {
			b.hash.Sum(b.Hash[:0])
			w.changed = append(w.changed, b.Block)
			delete(w.open, b.Index)
		}
	}
	if time.Since(w.lastSync) >= 2*time.Second || time.Now().Before(s.previewUntil) && time.Since(w.lastSync) >= 350*time.Millisecond {
		if err := s.commit(false); err != nil {
			return err
		}
	}
	if time.Since(w.lastEvent) >= 250*time.Millisecond {
		return s.progress(s.connections)
	}
	return nil
}

func (s *session) progress(connections int) error {
	w := &s.writer
	now := time.Now()
	s.connections = connections
	if w.lastEvent.IsZero() {
		w.lastEvent = now
		w.lastCount = s.count
		w.lastSync = now
	} else if elapsed := now.Sub(w.lastEvent); elapsed >= 250*time.Millisecond {
		w.speed = int64(float64(s.count-w.lastCount) / elapsed.Seconds())
		w.lastCount = s.count
		w.lastEvent = now
	}
	return s.report(engine.Progress{Status: task.Downloading, Connections: connections, Segmented: s.segmented, Downloaded: s.count, Total: s.total, Speed: w.speed})
}

func (s *session) commit(sealed bool) error {
	if err := s.file.Sync(); err != nil {
		return writeFailure(err)
	}
	st, err := s.file.Stat()
	if err != nil {
		return disk()
	}
	cp := s.t.Checkpoint
	cp.Resource = s.remote
	// Do not forget whole-file verification obligations when a mirror omits them.
	if cp.Resource.SHA256 == "" {
		cp.Resource.SHA256 = s.t.Checkpoint.Resource.SHA256
	}
	if cp.Resource.SHA512 == "" {
		cp.Resource.SHA512 = s.t.Checkpoint.Resource.SHA512
	}
	s.remote = cp.Resource
	cp.ModTime = st.ModTime().UnixNano()
	cp.Sealed = sealed
	cp.Interrupted = false
	cp.Conflict = false
	cp.Sparse = cp.Sparse || s.segmented
	cp.MismatchStart, cp.MismatchLen = 0, 0
	w := &s.writer
	blocks := w.changed
	if w.dirty {
		for _, b := range w.open {
			if b.Length == 0 {
				continue
			}
			b.hash.Sum(b.Hash[:0])
			blocks = append(blocks, b.Block)
		}
	}
	p := engine.Progress{Downloaded: s.count, Total: s.total, Checkpoint: &cp, Blocks: blocks, SHA256: s.t.SHA256, SHA512: s.t.SHA512, Segmented: s.segmented, Connections: s.connections}
	if err := s.report(p); err != nil {
		return err
	}
	s.stats.Synced = s.count
	if s.mapView != nil {
		s.mapView.saved = s.mapView.written
	}
	if sealed || s.connections == 0 {
		s.display(nil)
	} else {
		s.control.Store(s.stats)
	}
	w.lastSync = time.Now()
	w.changed = nil
	w.dirty = false
	return nil
}
