package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"time"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

// A single .downplus spool holds tracks in presentation order. Its fixed
// BLAKE3 blocks are independent of HTTP segment boundaries. Checkpoint.Media
// describes how to continue or split the spool; it never stores media URLs.
type stream struct {
	Kind  string `json:"kind"`
	Demux string `json:"demux"`
	Count int    `json:"count"`
}
type piece struct {
	Length int64  `json:"n"`
	Object object `json:"obj"`
}
type cursor struct {
	Version   int      `json:"version"`
	Choice    string   `json:"choice"`
	Layout    string   `json:"layout,omitempty"`
	Locations string   `json:"locations,omitempty"`
	Tracks    []stream `json:"tracks,omitempty"`
	Done      []piece  `json:"done,omitempty"`
	Current   object   `json:"current"`
}

func selection(t task.Task) string {
	return digest(t.MediaFormat + "\x00" + t.MediaAudio + "\x00" + t.MediaSubtitle)
}

func plan(t task.Task, tracks []*track) (cursor, []segment, error) {
	m := cursor{Version: 1, Choice: selection(t)}
	layout, locations := sha256.New(), sha256.New()
	var segments []segment
	for _, tr := range tracks {
		m.Tracks = append(m.Tracks, stream{tr.kind, tr.demux, len(tr.parts)})
		fmt.Fprintf(layout, "%s:%s:%d:%s:%s\n", tr.kind, tr.demux, len(tr.parts), tr.key, tr.layout)
		for _, s := range tr.parts {
			// Changing the host or refreshing expiring query parameters permits
			// revalidation. A different sequence of named segments does not.
			u, err := url.Parse(s.uri)
			if err != nil {
				return m, nil, invalid("清单包含无效地址")
			}
			fmt.Fprintf(layout, "%q:%d:%d;", u.EscapedPath(), s.start, s.length)
			fmt.Fprintln(locations, s.uri)
			segments = append(segments, s)
		}
	}
	if len(segments) == 0 || len(segments) > maxSegments {
		return m, nil, tooLarge()
	}
	m.Layout = hex.EncodeToString(layout.Sum(nil))
	m.Locations = hex.EncodeToString(locations.Sum(nil))
	return m, segments, nil
}

func disk() error {
	return engine.ProblemFor("io", "无法读写媒体临时文件，请检查文件位置、权限或磁盘空间")
}
func exists() error {
	return engine.ProblemFor("io", "同名文件已存在，未覆盖文件，已保留原进度")
}
func badCheckpoint() error {
	return conflict("媒体检查点与分块记录不一致，已保留临时文件")
}

type session struct {
	transfer
	t                                  task.Task
	report                             engine.Reporter
	meta                               cursor
	segments                           []segment
	file                               *os.File
	blocks                             []task.Block
	hash                               *blake3.Hasher
	firstChanged                       int
	count, prefix, unconfirmed         int64
	dirty, failed, complete, published bool
	sampled                            bool
	lastSync, lastReport               time.Time
	lastCount                          int64
}

func (e *Engine) Run(ctx context.Context, p engine.PreparedTask, report engine.Reporter) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	t := p.Task
	if _, loaded := e.running.LoadOrStore(t.ID, true); loaded {
		return invalid("该媒体任务已在运行")
	}
	defer e.running.Delete(t.ID)
	s := &session{transfer: transfer{ctx: ctx, client: e.client, limits: limiter.Pair{Global: p.GlobalLimit, Task: p.TaskLimit}}, t: t, report: report, count: t.Downloaded, blocks: append([]task.Block(nil), p.Blocks...), firstChanged: len(p.Blocks), hash: blake3.New()}
	if p.TaskLimit == nil && t.SpeedLimit > 0 {
		s.limits.Task = limiter.New(t.SpeedLimit)
	}
	defer func() {
		if s.file != nil {
			// The manager still accepts durable progress while a pause is pending.
			if s.dirty && !s.failed {
				if err := s.commit(); err != nil {
					result = err
				}
			}
			if err := s.file.Close(); err != nil && result == nil {
				result = disk()
			}
		}
	}()
	if err := s.restore(p.FullCheck); err != nil {
		return err
	}
	if t.Checkpoint.Sealed {
		if err := s.progress(task.Verifying); err != nil {
			return err
		}
		if _, _, _, err := verify(ctx, s.file, t, s.blocks); err != nil {
			return err
		}
		return s.publish()
	}
	// Complete sources can be processed offline. Only an explicit recheck
	// reopens them for range-based repair before retrying the merge.
	if !s.complete || p.FullCheck {
		tracks, err := s.selectTracks(t)
		if err != nil {
			return err
		}
		m, parts, err := plan(t, tracks)
		if err != nil {
			return err
		}
		s.segments = parts
		if s.file == nil {
			s.meta = m
			if err = s.create(); err != nil {
				return err
			}
		} else {
			if m.Layout != s.meta.Layout || len(m.Tracks) != len(s.meta.Tracks) || len(s.meta.Done) > len(parts) {
				return conflict("媒体清单或所选轨道发生变化，未拼接不同版本")
			}
			for i, tr := range m.Tracks {
				if tr != s.meta.Tracks[i] {
					return badCheckpoint()
				}
			}
			if err = s.progress(task.Verifying); err != nil {
				return err
			}
			if err = s.recover(p, m); err != nil {
				return err
			}
		}
		if s.complete {
			if err = s.commit(); err != nil {
				return err
			}
			return s.finish(e)
		}
		s.lastSync, s.lastReport, s.lastCount = time.Now(), time.Now(), s.count
		if err = s.progress(task.Downloading); err != nil {
			return err
		}
		if err = s.download(); err != nil {
			return err
		}
		if err = s.commit(); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.finish(e)
}

func (s *session) restore(full bool) error {
	t := s.t
	cp := t.Checkpoint
	if s.count < 0 || t.Total < -1 || t.Total >= 0 && t.Total < s.count {
		return badCheckpoint()
	}
	var end int64
	for i, b := range s.blocks {
		if b.Index != int64(i) || b.Start() != end || b.Length <= 0 || b.Length > task.BlockSize {
			return badCheckpoint()
		}
		end = b.End()
	}
	if end != s.count {
		return badCheckpoint()
	}
	info, err := os.Lstat(t.Partial())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return disk()
	}
	final, err := os.Lstat(t.Path())
	if err == nil {
		if !cp.Sealed || info == nil || !final.Mode().IsRegular() || !os.SameFile(info, final) {
			return exists()
		}
		s.published = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return disk()
	}
	if cp.Media == "" {
		if s.count != 0 || cp.Sealed || cp.PartialPath != "" || cp.Resource.Source != "" {
			return badCheckpoint()
		}
		if info != nil {
			return exists()
		}
		return nil
	}
	if json.Unmarshal([]byte(cp.Media), &s.meta) != nil || s.meta.Version != 1 || s.meta.Choice != selection(t) {
		return badCheckpoint()
	}
	if info == nil {
		return engine.ProblemFor("missing", "媒体临时文件已移动，请重新指定位置")
	}
	if !info.Mode().IsRegular() {
		return disk()
	}
	if cp.Sealed {
		if t.Total != s.count || s.count <= 0 || info.Size() != s.count {
			return badCheckpoint()
		}
		s.complete = true
	} else {
		var n int
		for _, tr := range s.meta.Tracks {
			if tr.Count <= 0 || tr.Count > maxSegments-n || !validStream(tr) {
				return badCheckpoint()
			}
			n += tr.Count
		}
		if n == 0 || len(s.meta.Tracks) > 3 || len(s.meta.Done) > n || len(s.meta.Layout) != 64 || len(s.meta.Locations) != 64 {
			return badCheckpoint()
		}
		s.prefix = s.count
		for _, p := range s.meta.Done {
			if p.Length <= 0 || p.Length > s.prefix {
				return badCheckpoint()
			}
			s.prefix -= p.Length
		}
		s.complete = len(s.meta.Done) == n
		if s.complete && (s.prefix != 0 || info.Size() > s.count || info.Size() < s.count && !full || t.Total != s.count) || s.prefix > 0 && s.meta.Current.Scope == "" {
			return badCheckpoint()
		}
		s.unconfirmed = info.Size()
	}
	mode := os.O_RDONLY
	if !s.complete || full && !cp.Sealed {
		mode = os.O_RDWR
	}
	f, err := os.OpenFile(t.Partial(), mode, 0)
	if err != nil {
		return disk()
	}
	s.file = f
	st, err := f.Stat()
	if err != nil || !os.SameFile(st, info) {
		return disk()
	}
	return nil
}

func (s *session) create() error {
	f, err := os.OpenFile(s.t.Partial(), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return disk()
	}
	s.file = f
	if err = s.commit(); err != nil {
		own, statErr := f.Stat()
		f.Close()
		s.file = nil
		// No data was written. Do not strand a zero-byte file if the first
		// database transaction failed before taking ownership of it.
		if st, e := os.Lstat(s.t.Partial()); e == nil && statErr == nil && st.Mode().IsRegular() && st.Size() == 0 && os.SameFile(own, st) {
			os.Remove(s.t.Partial())
		}
		return err
	}
	return nil
}

func (s *session) total() int64 {
	if s.complete {
		return s.count
	}
	return -1
}

func (s *session) progress(status task.Status) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	p := engine.Progress{Status: status, Downloaded: s.count, Total: s.total(), Segmented: true}
	if status == task.Downloading {
		p.Connections = 1
		now := time.Now()
		if elapsed := now.Sub(s.lastReport); elapsed > 0 {
			p.Speed = int64(float64(s.count-s.lastCount) / elapsed.Seconds())
		}
		s.lastReport, s.lastCount = now, s.count
	}
	return s.report(p)
}

func (s *session) commit() error {
	if err := s.file.Sync(); err != nil {
		return disk()
	}
	st, err := s.file.Stat()
	if err != nil || st.Size() < s.count {
		return disk()
	}
	if s.complete && st.Size() != s.count {
		return conflict("本地存在未确认的尾部数据，未截断或发布")
	}
	if s.count%task.BlockSize != 0 && s.firstChanged < len(s.blocks) {
		b := &s.blocks[len(s.blocks)-1]
		s.hash.Sum(b.Hash[:0])
	}
	data, err := json.Marshal(s.meta)
	if err != nil {
		return badCheckpoint()
	}
	cp := s.t.Checkpoint
	cp.Resource = task.Resource{Source: digest(s.t.URL)}
	cp.Interrupted = false
	cp.Media = string(data)
	cp.ModTime = st.ModTime().UnixNano()
	if err = s.report(engine.Progress{Downloaded: s.count, Total: s.total(), Segmented: true, Checkpoint: &cp, Blocks: append([]task.Block(nil), s.blocks[s.firstChanged:]...)}); err != nil {
		s.failed = true
		return err
	}
	s.t.Checkpoint = cp
	s.firstChanged = len(s.blocks)
	s.dirty = false
	s.lastSync = time.Now()
	return nil
}

func (s *session) append(data []byte, final bool) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if int64(len(data)) > math.MaxInt64-s.count {
		return tooLarge()
	}
	for len(data) > 0 {
		idx := int(s.count / task.BlockSize)
		n := min(int64(len(data)), task.BlockSize-s.count%task.BlockSize)
		if s.count < s.unconfirmed {
			n = min(n, s.unconfirmed-s.count)
			buf := make([]byte, n)
			if _, err := s.file.ReadAt(buf, s.count); err != nil {
				return disk()
			}
			if !bytes.Equal(data[:n], buf) {
				return conflict("未确认的本地尾部与媒体分片不符，已保留原件")
			}
		} else if _, err := s.file.WriteAt(data[:n], s.count); err != nil {
			return disk()
		}
		if idx == len(s.blocks) {
			s.blocks = append(s.blocks, task.Block{Index: int64(idx)})
		}
		s.firstChanged = min(s.firstChanged, idx)
		b := &s.blocks[idx]
		s.hash.Write(data[:n])
		b.Length += n
		if b.Length == task.BlockSize {
			s.hash.Sum(b.Hash[:0])
			s.hash.Reset()
		}
		s.prefix += n
		s.count += n
		s.dirty = true
		data = data[n:]
	}
	if final {
		return nil
	} // first advance the durable segment cursor
	return s.tick()
}

func (s *session) tick() error {
	if time.Since(s.lastSync) >= 2*time.Second {
		if err := s.commit(); err != nil {
			return err
		}
	}
	if time.Since(s.lastReport) >= 250*time.Millisecond {
		return s.progress(task.Downloading)
	}
	return nil
}

func (s *session) download() error {
	type cached struct{ from, length int64 }
	seen := make(map[segment]cached)
	versions := make(map[string]object)
	buf := make([]byte, 64<<10)
	var offset int64
	for i, seg := range s.segments {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		prior := versions[seg.uri]
		if i >= len(s.meta.Done) {
			if s.prefix > 0 {
				prior = s.meta.Current
			}
			if start, ok := seen[seg]; ok {
				// A repeated URI + range denotes repeated playback, not a second
				// network transfer. Replay the original bytes from the local spool.
				s.meta.Current = prior
				from, length := start.from, start.length
				if s.prefix > length {
					return badCheckpoint()
				}
				for s.prefix < length {
					data := buf[:min(int64(len(buf)), length-s.prefix)]
					if _, err := s.file.ReadAt(data, from+s.prefix); err != nil {
						return disk()
					}
					if err := s.append(data, s.prefix+int64(len(data)) == length); err != nil {
						return err
					}
				}
			} else if err := s.fetch(seg, prior, buf); err != nil {
				return err
			}
			s.meta.Done = append(s.meta.Done, piece{s.prefix, s.meta.Current})
			s.prefix = 0
			s.meta.Current = object{}
			s.dirty = true
			s.complete = len(s.meta.Done) == len(s.segments)
			if !s.complete && i == 0 {
				if err := s.commit(); err != nil {
					return err
				}
			}
			if !s.complete {
				if err := s.tick(); err != nil {
					return err
				}
			}
		}
		p := s.meta.Done[i]
		if p.Length <= 0 || seg.length != 0 && seg.length != p.Length {
			return badCheckpoint()
		}
		if err := prior.compare(p.Object); err != nil {
			return err
		}
		versions[seg.uri] = p.Object
		seen[seg] = cached{offset, p.Length}
		offset += p.Length
	}
	if offset != s.count || !s.complete {
		return badCheckpoint()
	}
	return nil
}

func (s *session) fetch(seg segment, prior object, buf []byte) error {
	if s.prefix > math.MaxInt64-seg.start || seg.length > 0 && s.prefix >= seg.length {
		return badCheckpoint()
	}
	seg.start += s.prefix
	if seg.length > 0 {
		seg.length -= s.prefix
	}
	r, err := s.request(seg, prior)
	if err != nil {
		return err
	}
	defer r.close()
	if s.prefix > 0 && !s.sampled && (r.obj.Scope != prior.Scope || r.obj.ETag != prior.ETag) {
		// An omitted validator is not a version conflict, but it invalidates
		// the fast path. Close the response before probing a single-conn host.
		r.close()
		strict := s.t.Policy == task.Strict && s.t.ExpectedSHA256 == "" && s.t.ExpectedSHA512 == ""
		if strict {
			return engine.ProblemFor("uncertain", "严格续传缺少可比的媒体分片版本标记，已保留进度")
		}
		idx := len(s.meta.Done)
		if err := s.sample(idx, s.count-s.prefix, s.prefix, prior, false); err != nil {
			return err
		}
		r, err = s.request(seg, prior)
		if err != nil {
			return err
		}
		defer r.close()
	}
	s.meta.Current = r.obj
	var n int64
	for {
		read, err := r.Read(buf)
		n += int64(read)
		if r.length >= 0 && n > r.length {
			return badRange()
		}
		// Keep the last byte out of the checkpoint until EOF has proved that
		// there is no unadvertised suffix on a chunked range response.
		if read > 0 && n == r.length && err == nil {
			var extra [1]byte
			var k int
			k, err = io.ReadFull(r, extra[:])
			if k != 0 {
				return badRange()
			}
		}
		if read > 0 {
			if n == r.length && err != io.EOF {
				return network(s.ctx, err)
			}
			if writeErr := s.append(buf[:read], err == io.EOF); writeErr != nil {
				return writeErr
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if n == 0 || r.length >= 0 && n != r.length {
		return network(s.ctx, io.ErrUnexpectedEOF)
	}
	if r.obj.Size < 0 {
		s.meta.Current.Size = s.prefix
	}
	return nil
}

func (s *session) publish() error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.published {
		return nil
	}
	if err := os.Link(s.t.Partial(), s.t.Path()); err != nil {
		if errors.Is(err, os.ErrExist) {
			return exists()
		}
		return engine.ProblemFor("io", "无法发布媒体文件，请检查保存目录与硬链接支持，已保留合并结果")
	}
	return nil
}
