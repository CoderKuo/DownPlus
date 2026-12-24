package core

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

var (
	ErrPreviewUnavailable = errors.New("视频区间尚未下载并确认")
	ErrPreviewRevoked     = errors.New("视频预览已失效")
	ErrPreviewRange       = errors.New("视频范围无效")
)

// VideoPreview binds one task, transfer attempt and file identity. It never
// takes a path from the player or keeps a file open between requests.
type VideoPreview struct {
	manager             *Manager
	owner               *entry
	control             *engine.TransferControl
	initial             os.FileInfo
	id, url, path, mime string
	size, revision      int64
}

func (p *VideoPreview) MIME() string { return p.mime }
func (p *VideoPreview) Size() int64  { return p.size }

func previewMIME(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".ogv":
		return "video/ogg"
	}
	return ""
}

// A video suffix alone is not sufficient. Only inspect the authenticated
// prefix, never a fixed-size read that might cross its first unconfirmed byte.
func videoHeader(mime string, data []byte) bool {
	switch mime {
	case "video/mp4":
		if len(data) < 12 || string(data[4:8]) != "ftyp" {
			return false
		}
		box := binary.BigEndian.Uint32(data)
		if box < 12 || box%4 != 0 {
			return false
		}
		for at := 8; at+4 <= min(len(data), int(box), 512); at += 4 {
			if at == 12 { // minor version, not a compatible brand
				continue
			}
			switch string(data[at : at+4]) {
			case "isom", "iso2", "iso3", "iso4", "iso5", "iso6", "iso7", "iso8", "iso9", "mp41", "mp42", "M4V ", "avc1", "dash":
				return true
			}
		}
	case "video/webm":
		return bytes.HasPrefix(data, []byte("\x1a\x45\xdf\xa3")) && bytes.Contains(data[:min(512, len(data))], []byte("webm"))
	case "video/ogg":
		return bytes.HasPrefix(data, []byte("OggS\x00")) && bytes.Contains(data[:min(4096, len(data))], []byte("\x80theora"))
	}
	return false
}

func previewTask(t task.Task) bool {
	if t.Trashed || t.Checkpoint.Conflict || t.Checkpoint.Media != "" || t.BT != nil || t.Issue != "" ||
		t.ID == "" || !filepath.IsLocal(t.Name) || filepath.Base(t.Name) != t.Name ||
		strings.ContainsAny(t.ID+t.Name, `<>:"/\|?*`) || !filepath.IsAbs(t.Directory) ||
		filepath.Clean(t.Directory) != t.Directory || strings.HasPrefix(t.Directory, `\\`) ||
		strings.HasPrefix(t.Directory, "//") || t.Downloaded < 0 || t.Downloaded > t.Total {
		return false
	}
	switch t.Status {
	case task.Downloading:
		// Never adopt an alternate path, even if another file has this suffix.
		return t.Partial() == t.Path()+"."+t.ID+".downplus"
	case task.Completed:
		return t.Checkpoint.Sealed && t.Downloaded == t.Total && t.Checkpoint.ModTime != 0
	}
	return false
}

func previewPath(t task.Task) string {
	if t.Status == task.Completed {
		return t.Path()
	}
	return t.Partial()
}

func (m *Manager) OpenVideoPreview(id string) (*VideoPreview, error) {
	m.mu.Lock()
	e := m.items[id]
	if m.closed || e == nil || e.fileOp || e.task.ID != id || task.Protocol(e.task.URL) != "http" || previewMIME(e.task.Name) == "" {
		m.mu.Unlock()
		return nil, ErrPreviewRevoked
	}
	t := e.task // not e.view(): live totals and counts are not a checkpoint
	control := e.control
	m.mu.Unlock()
	if t.Status == task.Downloading && control != nil && t.Total < 0 {
		control.Prioritize(0)
		return nil, ErrPreviewUnavailable
	}
	if !previewTask(t) || t.Total <= 0 || t.Status == task.Downloading && control == nil {
		return nil, ErrPreviewRevoked
	}
	p := &VideoPreview{manager: m, owner: e, control: control, id: id, url: t.URL, path: t.Path(),
		mime: previewMIME(t.Name), size: t.Total, revision: t.Revision}
	if t.Status == task.Downloading {
		control.Prioritize(0)
	}
	// Bind identity and check the media signature before issuing a URL.
	// With no committed head, not even a signature read is permitted.
	if _, err := p.readBlock(0); err != nil {
		return nil, err
	}
	return p, nil
}

// currentLocked is also checked after every unlocked file read. Publishing a
// completed file may change its name but must preserve the very same inode.
func (p *VideoPreview) currentLocked() (task.Task, bool) {
	m := p.manager
	e := m.items[p.id]
	if m.closed || e != p.owner || e.fileOp {
		return task.Task{}, false
	}
	t := e.task
	if !previewTask(t) || t.ID != p.id || t.URL != p.url || t.Path() != p.path || t.Total != p.size {
		return task.Task{}, false
	}
	if t.Status == task.Downloading {
		return t, p.control != nil && e.control == p.control
	}
	if p.control != nil {
		// After publication, later edits (including trash then restore) must
		// invalidate the URL just like a preview opened after completion.
		p.control, p.revision = nil, t.Revision
	}
	return t, t.Revision == p.revision
}

func (p *VideoPreview) Valid() bool {
	m := p.manager
	m.mu.Lock()
	t, ok := p.currentLocked()
	m.mu.Unlock()
	if !ok {
		return false
	}
	st, err := os.Lstat(previewPath(t))
	return err == nil && p.validFile(t, st)
}

func (p *VideoPreview) Prioritize(offset int64) {
	if offset < 0 || offset >= p.size {
		return
	}
	p.manager.mu.Lock()
	defer p.manager.mu.Unlock()
	if t, ok := p.currentLocked(); ok && t.Status == task.Downloading {
		p.control.Prioritize(offset)
	}
}

func (p *VideoPreview) validFile(t task.Task, st os.FileInfo) bool {
	if !st.Mode().IsRegular() || st.Size() > p.size || st.Size() < t.Downloaded ||
		p.initial != nil && (st.Size() < p.initial.Size() || !os.SameFile(p.initial, st)) {
		return false
	}
	// Active writers legitimately update mtime between checkpoints. Hash the
	// exact committed prefix instead; apparent file size cannot prove coverage.
	return t.Status != task.Completed || st.ModTime().UnixNano() == t.Checkpoint.ModTime
}

func (p *VideoPreview) openFile(t task.Task) (*os.File, os.FileInfo, error) {
	dir, err := os.Lstat(t.Directory)
	if err != nil || !dir.IsDir() {
		return nil, nil, ErrPreviewRevoked
	}
	root, err := os.OpenRoot(t.Directory)
	if err != nil {
		return nil, nil, ErrPreviewRevoked
	}
	defer root.Close()
	name := filepath.Base(previewPath(t))
	before, err := root.Lstat(name)
	if err != nil || !p.validFile(t, before) {
		return nil, nil, ErrPreviewRevoked
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, nil, ErrPreviewRevoked
	}
	actual, err := file.Stat()
	if err != nil || !p.validFile(t, actual) || !os.SameFile(before, actual) {
		file.Close()
		return nil, nil, ErrPreviewRevoked
	}
	return file, actual, nil
}

func (p *VideoPreview) readBlock(offset int64) ([]byte, error) {
	m := p.manager
	m.mu.Lock()
	t, ok := p.currentLocked()
	if !ok {
		m.mu.Unlock()
		return nil, ErrPreviewRevoked
	}
	index := offset / task.BlockSize
	b, err := m.store.BlockAt(p.id, index)
	m.mu.Unlock()
	if errors.Is(err, sql.ErrNoRows) && t.Status == task.Downloading {
		return nil, ErrPreviewUnavailable
	}
	if err != nil || b.Index != index || b.Length <= 0 || b.Length > task.BlockSize ||
		b.Length > t.Downloaded || b.Length > p.size-b.Start() {
		return nil, ErrPreviewRevoked
	}
	if offset >= b.End() || index == 0 && b.Length < min(12, p.size) {
		if t.Status == task.Downloading {
			return nil, ErrPreviewUnavailable
		}
		return nil, ErrPreviewRevoked
	}
	f, st, err := p.openFile(t)
	if err != nil {
		return nil, err
	}
	if st.Size() < b.End() {
		f.Close()
		return nil, ErrPreviewRevoked
	}
	if p.initial == nil { // initial head check, before publishing p
		p.initial = st
	}
	data := make([]byte, b.Length)
	_, err = f.ReadAt(data, b.Start())
	f.Close() // don't keep a Windows handle open during hashing or publication
	if err != nil || blake3.Sum256(data) != b.Hash {
		return nil, ErrPreviewRevoked
	}
	if index == 0 && !videoHeader(p.mime, data) {
		if b.Length < min(4096, p.size) && t.Status == task.Downloading {
			return nil, ErrPreviewUnavailable
		}
		return nil, ErrPreviewRevoked
	}
	if !p.Valid() {
		return nil, ErrPreviewRevoked
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := p.currentLocked(); !ok {
		return nil, ErrPreviewRevoked
	}
	current, err := m.store.BlockAt(p.id, index)
	if err != nil || current.Length < b.Length || current.Length == b.Length && current.Hash != b.Hash {
		return nil, ErrPreviewRevoked
	}
	// Growth by this same worker cannot invalidate the prefix just checked.
	return data[offset-b.Start():], nil
}

// ReadRange returns a bounded contiguous prefix, never skipping past a gap.
// Wails buffers each Windows response, including open-ended media requests.
func (p *VideoPreview) ReadRange(offset, limit int64) ([]byte, error) {
	if offset < 0 || offset >= p.size || limit <= 0 || limit > task.BlockSize || limit > p.size-offset {
		return nil, ErrPreviewRange
	}
	data, err := p.readBlock(offset)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) >= limit {
		return data[:limit:limit], nil
	}
	next := offset + int64(len(data))
	if next%task.BlockSize != 0 {
		return data, nil
	}
	more, err := p.readBlock(next)
	if errors.Is(err, ErrPreviewUnavailable) {
		return data, nil
	}
	if err != nil {
		return nil, err
	}
	return append(data, more[:min(int64(len(more)), limit-int64(len(data)))]...), nil
}
