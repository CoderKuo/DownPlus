package httpengine

import (
	"bytes"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"

	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

const sampleSize int64 = 64 << 10

// Reconstruct coverage from durable blocks, never from the apparent length of
// a potentially sparse temporary file. Every gap becomes a separate request.
func coverage(t task.Task, blocks []task.Block) ([]interval, int64, error) {
	var gaps []interval
	var high, count int64
	invalid := engine.ProblemFor("io", "检查点与分块记录不一致，已保留原文件")
	for _, b := range blocks {
		if b.Length <= 0 || b.Length > task.BlockSize || b.Index < 0 || b.Index > (math.MaxInt64-b.Length)/task.BlockSize || b.Start() < high {
			return nil, 0, invalid
		}
		if b.Start() > high {
			gaps = append(gaps, interval{high, b.Start()})
		}
		high = b.End()
		count += b.Length
	}
	if count != t.Downloaded || t.Total < -1 || (t.Total >= 0 && high > t.Total) {
		return nil, 0, invalid
	}
	if t.Total < 0 || high < t.Total {
		gaps = append(gaps, interval{high, -1})
	}
	return gaps, high, nil
}

func (s *session) open() error {
	name := s.t.Partial()
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		if s.count > 0 || s.t.Checkpoint.Sealed || s.t.Checkpoint.PartialPath != "" {
			return engine.ProblemFor("missing", "找不到临时文件，请重新指定文件位置")
		}
		s.file, err = os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return writeFailure(err)
		}
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return disk()
	}
	if s.total >= 0 && info.Size() > s.total {
		return oversizedPartial()
	}
	if info.Size() > s.high && !s.t.Checkpoint.Sparse {
		// A single-stream tail is contiguous; compare it on retry. With sparse
		// writes file length may include holes: only confirmed blocks are data.
		s.unconfirmedEnd = info.Size()
	}
	if final, err := os.Stat(s.t.Path()); err == nil {
		if s.t.Checkpoint.Sealed && os.SameFile(info, final) {
			s.published = true
		} else {
			return engine.ProblemFor("io", "同名文件已存在，未覆盖文件")
		}
	}
	s.file, err = os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return disk()
	}
	actual, err := s.file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		s.file.Close()
		return disk()
	}
	return nil
}

func oversizedPartial() error {
	return engine.ProblemFor("io", "临时文件大于记录的总长度，未截断原文件")
}

func noSpace() error {
	return engine.ProblemFor("io", "保存目录空间不足，请释放空间后继续。已有进度已保留")
}

func writeFailure(err error) error {
	if diskFull(err) {
		return noSpace()
	}
	return disk()
}

// Reserve once, before starting any writers. Allocation is independent of both
// the logical EOF and the checkpoint: neither is advanced by a reservation.
func (s *session) reserveSpace() error {
	if s.total <= 0 {
		return nil
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	st, err := s.file.Stat()
	if err != nil {
		return disk()
	}
	// A length learned after open may be shorter than an unconfirmed tail.
	// Setting a smaller allocation on Windows would truncate the original.
	if st.Size() > s.total {
		return oversizedPartial()
	}
	if s.count == s.total && len(s.bad) == 0 && st.Size() == s.total {
		return nil
	}
	allocated := allocatedBytes(s.file, st)
	if allocated >= s.total {
		return nil
	}
	if free, err := availableSpace(filepath.Dir(s.file.Name())); err == nil && uint64(s.total-allocated) > free {
		return noSpace()
	}
	// Some network volumes and filesystems only support the free-space
	// check. Never substitute Truncate or ignore quota and I/O failures.
	if err := reserveFile(s.file, s.total, allocated); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return writeFailure(err)
	}
	return s.ctx.Err()
}

func (s *session) checkLocal(all bool) error {
	st, err := s.file.Stat()
	if err != nil {
		return disk()
	}
	// Extra bytes after an interrupted write aren't committed. Recheck the
	// boundary blocks, not an otherwise intact 100 GiB file.
	modified := st.ModTime().UnixNano() != s.t.Checkpoint.ModTime
	all = all || s.published || (modified && (!s.t.Checkpoint.Interrupted || (!s.t.Checkpoint.Sparse && st.Size() <= s.high)))
	var buf []byte
	for i, b := range s.blocks {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		interior := i > 0 && i+1 < len(s.blocks) && s.blocks[i-1].End() == b.Start() && b.End() == s.blocks[i+1].Start()
		if !all && b.Length == task.BlockSize && b.End() <= st.Size() && (interior || !s.t.Checkpoint.Sparse && i < len(s.blocks)-1) {
			continue
		}
		ok, err := s.validBlock(b, &buf)
		if err != nil {
			return err
		}
		if !ok {
			if s.published {
				return conflict("已发布文件与原分块记录不同")
			}
			s.bad[b.Index] = true
		}
	}
	return nil
}

func (s *session) validBlock(b task.Block, buf *[]byte) (bool, error) {
	if cap(*buf) < int(b.Length) {
		*buf = make([]byte, task.BlockSize)
	}
	p := (*buf)[:b.Length]
	_, err := s.file.ReadAt(p, b.Start())
	if err != nil && !errors.Is(err, io.EOF) {
		return false, disk()
	}
	return err == nil && blake3.Sum256(p) == b.Hash, nil
}

// Samples stay inside confirmed blocks; a hole or the unconfirmed tail is
// never evidence against a remote representation.
func samples(blocks []task.Block, bad map[int64]bool, enhanced bool) []interval {
	var good []task.Block
	var size int64
	for _, b := range blocks {
		if !bad[b.Index] {
			good = append(good, b)
			size += b.Length
		}
	}
	if size == 0 {
		return nil
	}
	var result []interval
	add := func(pos int64) {
		for _, b := range good {
			if pos >= b.Length {
				pos -= b.Length
				continue
			}
			length := min(sampleSize, b.Length)
			start := b.Start() + min(pos, b.Length-length)
			q := interval{start, start + length}
			for _, old := range result {
				if q.start < old.end && q.end > old.start {
					return
				}
			}
			result = append(result, q)
			return
		}
	}
	add(0)
	add(max(0, (size-sampleSize)/2))
	add(size - 1)
	if enhanced {
		for tries := 0; len(result) < 5 && tries < 24; tries++ {
			add(rand.Int64N(size))
		}
	}
	return result
}

func (s *session) compare(q interval) error {
	data, err := s.readRange(q)
	if err != nil {
		return err
	}
	local := make([]byte, len(data))
	_, err = s.file.ReadAt(local, q.start)
	if err == nil && bytes.Equal(local, data) {
		return nil
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return disk()
	}
	idx := q.start / task.BlockSize
	for _, b := range s.blocks {
		if b.Index != idx {
			continue
		}
		var buf []byte
		ok, err := s.validBlock(b, &buf)
		if err != nil {
			return err
		}
		if ok {
			return &engine.Problem{Issue: "conflict", Message: "远端抽样内容与原始数据不一致，已保留原始数据", MismatchStart: q.start, MismatchLen: q.end - q.start}
		}
		s.bad[idx] = true
		return nil
	}
	return badRange()
}

func (s *session) repair() error {
	if len(s.bad) == 0 {
		return nil
	}
	for _, b := range s.blocks {
		if !s.bad[b.Index] {
			continue
		}
		data, err := s.readRange(interval{b.Start(), b.End()})
		if err != nil {
			return err
		}
		if blake3.Sum256(data) != b.Hash {
			return conflict("损坏区块的远端副本与历史摘要不符")
		}
		if err := s.ctx.Err(); err != nil {
			return err
		}
		if _, err := s.file.WriteAt(data, b.Start()); err != nil {
			return writeFailure(err)
		}
	}
	if err := s.file.Sync(); err != nil {
		return writeFailure(err)
	}
	return nil
}

// Compare the first actual 206 metadata with the original resource, not with
// the replacement URL. Neither missing validators nor a new URL imply conflict.
func (s *session) authorize() error {
	old, now := s.t.Checkpoint.Resource, s.remote
	moved := old.Source != now.Source || different(old.Effective, now.Effective)
	modified := different(old.Modified, now.Modified)
	match := strong(old.ETag) && old.ETag == now.ETag
	trusted := s.t.ExpectedSHA256 != "" || s.t.ExpectedSHA512 != "" || old.SHA256 != "" || old.SHA512 != ""
	sample := !match || moved || modified || s.t.Checkpoint.Conflict
	if cp := s.t.Checkpoint; cp.MismatchLen > 0 {
		if cp.MismatchStart < 0 || cp.MismatchLen > sampleSize || cp.MismatchStart > s.high-cp.MismatchLen {
			return badRange()
		}
		q := interval{cp.MismatchStart, cp.MismatchStart + cp.MismatchLen}
		if s.firstSample == nil || q != *s.firstSample {
			if err := s.compare(q); err != nil {
				return err
			}
		}
	}
	switch s.t.Policy {
	case task.Strict:
		if (!match || moved) && !trusted {
			return engine.ProblemFor("uncertain", "严格模式缺少可比的强 ETag 或可信摘要，请保留任务或切换策略")
		}
	case task.Relaxed:
		if (moved || modified) && !s.allow {
			return engine.ProblemFor("uncertain", "下载地址或修改时间变化，是否接受不确定性并继续？")
		}
		sample = s.t.Checkpoint.Conflict
	}
	if sample {
		for _, q := range samples(s.blocks, s.bad, moved || modified || s.t.Checkpoint.Conflict || s.t.Policy == task.Strict) {
			if s.firstSample != nil && q == *s.firstSample {
				continue
			}
			if err := s.compare(q); err != nil {
				return err
			}
		}
	}
	// When all local blocks are bad, repair verifies each against its stored
	// digest. No mismatching response can overwrite even one byte of a block.
	return s.repair()
}
