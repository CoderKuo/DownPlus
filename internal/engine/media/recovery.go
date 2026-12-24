package media

import (
	"bytes"
	"io"
	"math"
	"os"
	"sort"

	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

// Recover validates the local tail, then checks changed locations and partial
// HTTP objects. Committed, unchanged VOD segments are independent resources:
// a clean pause between two such segments never fetches the first one again.
func (s *session) recover(p engine.PreparedTask, plan cursor) error {
	stat, err := s.file.Stat()
	if err != nil {
		return disk()
	}
	cp := s.t.Checkpoint
	checkAll := p.FullCheck || cp.Conflict || stat.ModTime().UnixNano() != cp.ModTime && (!cp.Interrupted || stat.Size() <= s.count)
	offsets := make([]int64, len(s.meta.Done)+1)
	for i, v := range s.meta.Done {
		part := s.segments[i]
		if part.length > 0 && v.Length != part.length || part.start > math.MaxInt64-v.Length || v.Object.Size >= 0 && (part.start+v.Length > v.Object.Size || part.length == 0 && v.Length != v.Object.Size) {
			return badCheckpoint()
		}
		offsets[i+1] = offsets[i] + v.Length
	}
	idx := len(s.meta.Done)
	var part segment
	if s.prefix > 0 {
		if idx >= len(s.segments) {
			return badCheckpoint()
		}
		part = s.segments[idx]
		if part.start > math.MaxInt64-s.prefix || part.length > 0 && s.prefix >= part.length || s.meta.Current.Size >= 0 && part.start+s.prefix >= s.meta.Current.Size {
			return badCheckpoint()
		}
	}
	buf := make([]byte, min(task.BlockSize, s.count))
	for i, b := range s.blocks {
		if err = s.ctx.Err(); err != nil {
			return err
		}
		if !checkAll && i < len(s.blocks)-1 && b.End() <= stat.Size() {
			continue
		}
		data := buf[:b.Length]
		_, err = s.file.ReadAt(data, b.Start())
		if err != nil && err != io.EOF {
			return disk()
		}
		if err != nil || blake3.Sum256(data) != b.Hash {
			// Read into an independent buffer. A different source can never
			// overwrite the old block merely because its byte count matches.
			if err = s.repair(b, data, offsets); err != nil {
				return err
			}
		}
		if b.Length < task.BlockSize {
			s.hash.Write(data)
		}
	}
	changed := s.meta.Locations != plan.Locations || cp.Resource.Source != digest(s.t.URL)
	strict := s.t.Policy == task.Strict && s.t.ExpectedSHA256 == "" && s.t.ExpectedSHA512 == ""
	if s.count > 0 && (changed || !s.complete && (cp.Conflict || p.FullCheck || strict)) && idx > 0 {
		if changed && s.t.Policy == task.Relaxed && !p.AllowUncertain && !cp.Conflict {
			return engine.ProblemFor("uncertain", "媒体分片地址已变化，请确认后继续校验")
		}
		for i, pc := range s.meta.Done {
			if !strict && !cp.Conflict && i != 0 && i != idx/2 && i != idx-1 {
				continue
			}
			if err = s.sample(i, offsets[i], pc.Length, pc.Object, strict); err != nil {
				return err
			}
		}
	}
	if s.prefix > 0 {
		obj := s.meta.Current
		if changed || cp.Conflict || !strong(obj.ETag) || obj.Scope != digest(part.uri) || p.FullCheck {
			if err = s.sample(idx, offsets[idx], s.prefix, obj, strict); err != nil {
				return err
			}
			s.sampled = true
		}
	}
	s.meta.Locations = plan.Locations
	s.t.Checkpoint.Conflict = false
	return nil
}

func (s *session) sample(i int, offset, length int64, prior object, strict bool) error {
	part := s.segments[i]
	if strict && !strong(prior.ETag) {
		return engine.ProblemFor("uncertain", "严格续传缺少可比的媒体分片强校验信息，已保留进度")
	}
	n := min(int64(64<<10), length)
	buf := make([]byte, n)
	local := make([]byte, n)
	positions := []int64{0}
	if length > n {
		positions = append(positions, length-n)
	}
	if length > 2*n {
		positions = append(positions, (length-n)/2)
	}
	for _, pos := range positions {
		sample := segment{uri: part.uri, start: part.start + pos, length: n}
		current, err := s.readRange(sample, prior, buf)
		if err != nil {
			return err
		}
		if strict && (current.Scope != prior.Scope || current.ETag != prior.ETag) {
			return engine.ProblemFor("uncertain", "严格续传未能确认媒体分片版本，已保留进度")
		}
		if _, err = s.file.ReadAt(local, offset+pos); err != nil {
			return disk()
		}
		if !bytes.Equal(local, buf) {
			return conflict("远端媒体分片与历史数据不符，已保留原文件")
		}
	}
	return nil
}

func (s *session) readRange(seg segment, prior object, buf []byte) (object, error) {
	r, err := s.request(seg, prior)
	if err != nil {
		return object{}, err
	}
	defer r.close()
	if _, err = io.ReadFull(r, buf); err != nil {
		return object{}, network(s.ctx, err)
	}
	if n, err := r.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		if err != nil && err != io.EOF {
			return object{}, err
		}
		return object{}, badRange()
	}
	return r.obj, nil
}

func (s *session) repair(b task.Block, data []byte, offsets []int64) error {
	pos := b.Start()
	i := sort.Search(len(offsets), func(i int) bool { return offsets[i] > pos }) - 1
	for pos < b.End() {
		if i < 0 || i >= len(offsets) {
			return badCheckpoint()
		}
		end, prior := s.count, s.meta.Current
		if i < len(s.meta.Done) {
			end = offsets[i+1]
			prior = s.meta.Done[i].Object
		}
		end = min(end, b.End())
		seg := s.segments[i]
		seg.start += pos - offsets[i]
		seg.length = end - pos
		if _, err := s.readRange(seg, prior, data[pos-b.Start():end-b.Start()]); err != nil {
			return err
		}
		pos = end
		i++
	}
	if blake3.Sum256(data) != b.Hash {
		return conflict("无法用远端媒体恢复损坏块，已保留原件")
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if _, err := s.file.WriteAt(data, b.Start()); err != nil {
		return disk()
	}
	if err := s.file.Sync(); err != nil {
		return disk()
	}
	return nil
}

func sameFile(f *os.File, path string) bool {
	original, e1 := f.Stat()
	actual, e2 := os.Lstat(path)
	return e1 == nil && e2 == nil && actual.Mode().IsRegular() && os.SameFile(original, actual)
}
