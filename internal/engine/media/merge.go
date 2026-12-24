package media

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func validStream(tr stream) bool {
	switch tr.Kind {
	case "video", "audio", "subtitle":
	default:
		return false
	}
	switch tr.Demux {
	case "mpegts", "mov", "matroska", "mkv", "aac", "mp3", "webvtt":
		return true
	}
	return false
}

func ffmpeg(ctx context.Context, args ...string) (*exec.Cmd, error) {
	tool, err := exec.LookPath("ffmpeg")
	if err != nil || !filepath.IsAbs(tool) || runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(tool), ".exe") {
		return nil, engine.ProblemFor("ffmpeg", "未找到 FFmpeg，已保留全部媒体分片。请安装 FFmpeg 并将其加入 PATH 后继续任务")
	}
	return exec.CommandContext(ctx, tool, args...), nil
}

func (s *session) finish(e *Engine) error {
	if err := s.progress(task.Verifying); err != nil {
		return err
	}
	tracks := s.meta.Tracks
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(s.t.Name)), ".")
	defaultExt := extension(tracks[0].Demux, tracks[0].Kind)
	native := len(tracks) == 1 && (ext == defaultExt || ext == "" || ext == "bin" || tracks[0].Demux == "mov" && ext == "mp4")
	if !sameFile(s.file, s.t.Partial()) {
		return disk()
	}
	if native {
		blocks, h256, h512, err := verify(s.ctx, s.file, s.t, s.blocks)
		if err != nil {
			return err
		}
		return s.seal(s.file, s.t.Partial(), blocks, h256, h512)
	}
	// A remux may be smaller than the source. Do not mutate the spool or its
	// block records until a fully verified output has a durable second name.
	if _, _, _, err := verify(s.ctx, s.file, task.Task{}, s.blocks); err != nil {
		return err
	}
	if err := s.progress(task.Processing); err != nil {
		return err
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(s.t.Directory, ".downplus-media-")
	if err != nil {
		return disk()
	}
	defer os.RemoveAll(dir)
	output, err := s.merge(e, dir, ext)
	if err != nil {
		return err
	}
	info, err := os.Lstat(output)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return engine.ProblemFor("ffmpeg", "FFmpeg 未生成有效的文件，已保留媒体分片")
	}
	f, err := os.OpenFile(output, os.O_RDWR, 0)
	if err != nil {
		return disk()
	}
	defer f.Close()
	if !sameFile(f, output) || f.Sync() != nil {
		return disk()
	}
	if err = s.progress(task.Verifying); err != nil {
		return err
	}
	blocks, h256, h512, err := verify(s.ctx, f, s.t, nil)
	if err != nil {
		return err
	}
	partial := filepath.Join(s.t.Directory, "media-"+rand.Text()+".downplus")
	if err = os.Link(output, partial); err != nil {
		return disk()
	}
	return s.seal(f, partial, blocks, h256, h512)
}

func (s *session) seal(f *os.File, partial string, blocks []task.Block, h256, h512 string) error {
	replaced := f != s.file
	committed := false
	defer func() {
		if replaced && !committed && sameFile(f, partial) {
			os.Remove(partial)
		}
	}()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if !sameFile(f, partial) {
		return disk()
	}
	st, err := f.Stat()
	if err != nil || len(blocks) == 0 || st.Size() != blocks[len(blocks)-1].End() {
		return disk()
	}
	cp := s.t.Checkpoint
	cp.PartialPath = partial
	cp.Sealed = true
	cp.Interrupted = false
	cp.Conflict = false
	cp.ModTime = st.ModTime().UnixNano()
	data, _ := json.Marshal(cursor{Version: 1, Choice: selection(s.t)})
	cp.Media = string(data)
	if err = s.report(engine.Progress{Downloaded: st.Size(), Total: st.Size(), Checkpoint: &cp, Blocks: blocks, SHA256: h256, SHA512: h512, Segmented: true}); err != nil {
		return err
	}
	committed = true
	if replaced && sameFile(s.file, s.t.Partial()) {
		// The database now owns the sealed output even if publication races
		// a new file or cancellation. The obsolete spool may be unlinked.
		old := s.t.Partial()
		own, statErr := s.file.Stat()
		s.file.Close()
		s.file = nil
		if current, err := os.Lstat(old); err == nil && statErr == nil && os.SameFile(own, current) {
			os.Remove(old)
		}
	}
	s.t.Checkpoint = cp
	if !sameFile(f, partial) {
		return disk()
	}
	return s.publish()
}

// The only file names visible to the child are constants generated below.
// Force a fixed input demuxer as well as the file-only protocol whitelist:
// downloaded bytes must never be auto-detected as a playlist or concat script.
func (s *session) merge(e *Engine, dir, ext string) (string, error) {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-xerror", "-n"}
	var mapping []string
	audio, sub := false, false
	for i, tr := range s.meta.Tracks {
		if !validStream(tr) {
			return "", badCheckpoint()
		}
		demux := tr.Demux
		if demux == "mkv" {
			demux = "matroska"
		}
		args = append(args, "-protocol_whitelist", "file", "-f", demux)
		if tr.Demux == "mov" {
			args = append(args, "-enable_drefs", "0", "-use_absolute_path", "0")
		}
		args = append(args, "-i", fmt.Sprintf("track-%d.dat", i))
		switch tr.Kind {
		case "video":
			mapping = append(mapping, "-map", fmt.Sprintf("%d:v:0", i))
		case "audio":
			audio = true
			mapping = append(mapping, "-map", fmt.Sprintf("%d:a:0", i))
		case "subtitle":
			sub = true
			mapping = append(mapping, "-map", fmt.Sprintf("%d:s:0", i))
		}
	}
	if !audio {
		mapping = append(mapping, "-map", "0:a:0?")
	}
	args = append(args, mapping...)
	args = append(args, "-map_metadata", "-1", "-map_chapters", "-1", "-c", "copy")
	var muxer string
	switch ext {
	case "mp4", "bin", "":
		muxer = "mp4"
	case "m4a":
		if len(s.meta.Tracks) != 1 || s.meta.Tracks[0].Kind != "audio" {
			return "", invalid("M4A 仅适用于单独的音频轨道")
		}
		muxer = "ipod"
	case "mkv":
		muxer = "matroska"
	case "webm":
		muxer = "webm"
	case "ts":
		muxer = "mpegts"
	default:
		return "", invalid("不支持指定的媒体封装格式，请使用 MP4、MKV、WebM 或 TS")
	}
	if sub && muxer == "mp4" {
		args = append(args, "-c:s", "mov_text")
	}
	if sub && (muxer == "matroska" || muxer == "webm") {
		args = append(args, "-c:s", "webvtt")
	}
	if sub && muxer == "mpegts" {
		return "", invalid("含字幕的合并结果请使用 MP4 或 MKV 文件名")
	}
	args = append(args, "-f", muxer, "result.dat")
	cmd, err := e.command(s.ctx, args...)
	if err != nil {
		return "", err
	}
	cmd.Dir = dir
	if err = s.split(dir); err != nil {
		return "", err
	}
	if err = cmd.Run(); err != nil {
		if s.ctx.Err() != nil {
			return "", s.ctx.Err()
		}
		return "", engine.ProblemFor("ffmpeg", "FFmpeg 合并失败，请检查工具版本、媒体格式和磁盘空间，已保留全部媒体分片")
	}
	return filepath.Join(dir, "result.dat"), nil
}

func (s *session) split(dir string) error {
	var offset int64
	var part int
	buf := make([]byte, 256<<10)
	for i, tr := range s.meta.Tracks {
		var length int64
		for range tr.Count {
			length += s.meta.Done[part].Length
			part++
		}
		name := filepath.Join(dir, fmt.Sprintf("track-%d.dat", i))
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return disk()
		}
		for length > 0 {
			if err = s.ctx.Err(); err != nil {
				f.Close()
				return err
			}
			b := buf[:min(int64(len(buf)), length)]
			if _, err = s.file.ReadAt(b, offset); err != nil {
				f.Close()
				return disk()
			}
			if _, err = f.Write(b); err != nil {
				f.Close()
				return disk()
			}
			offset += int64(len(b))
			length -= int64(len(b))
		}
		if err = f.Close(); err != nil {
			return disk()
		}
	}
	if offset != s.count {
		return badCheckpoint()
	}
	return nil
}

func verify(ctx context.Context, f *os.File, t task.Task, expected []task.Block) ([]task.Block, string, string, error) {
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return nil, "", "", disk()
	}
	h256, h512 := sha256.New(), sha512.New()
	var blocks []task.Block
	buf := make([]byte, min(task.BlockSize, st.Size()))
	for pos := int64(0); pos < st.Size(); {
		if err = ctx.Err(); err != nil {
			return nil, "", "", err
		}
		b := buf[:min(int64(len(buf)), st.Size()-pos)]
		if _, err = f.ReadAt(b, pos); err != nil && err != io.EOF {
			return nil, "", "", disk()
		}
		block := task.Block{Index: pos / task.BlockSize, Length: int64(len(b)), Hash: blake3.Sum256(b)}
		if err != nil || expected != nil && (len(blocks) >= len(expected) || expected[len(blocks)] != block) {
			return nil, "", "", conflict("本地媒体分块校验失败，已保留原件")
		}
		blocks = append(blocks, block)
		h256.Write(b)
		h512.Write(b)
		pos += int64(len(b))
	}
	if expected != nil && len(expected) != len(blocks) {
		return nil, "", "", badCheckpoint()
	}
	sha, s512 := hex.EncodeToString(h256.Sum(nil)), hex.EncodeToString(h512.Sum(nil))
	if t.ExpectedSHA256 != "" && !strings.EqualFold(t.ExpectedSHA256, sha) || t.ExpectedSHA512 != "" && !strings.EqualFold(t.ExpectedSHA512, s512) {
		return nil, "", "", engine.ProblemFor("digest", "媒体成片摘要校验失败，已保留原始媒体，未发布")
	}
	return blocks, sha, s512, nil
}
