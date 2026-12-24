package core

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"downplus/internal/aftercare"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

// A preview is a bounded snapshot, not a reusable file handle or URL. Only
// typed media bytes (base64 in JSON), plain text or directory rows cross IPC.
type TaskPreview struct {
	Kind      string                   `json:"kind"`
	MIME      string                   `json:"mime,omitempty"`
	Data      []byte                   `json:"data,omitempty"`
	Text      string                   `json:"text,omitempty"`
	Truncated bool                     `json:"truncated,omitempty"`
	Entries   []aftercare.ArchiveEntry `json:"entries,omitempty"`
	Count     int                      `json:"count,omitempty"`
}

var errTaskPreview = errors.New("无法预览该文件，请检查文件是否更改或格式是否受支持")

func readerFormat(name string) (string, int64) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif":
		return "image", 12 << 20
	case ".mp3", ".wav", ".flac", ".ogg", ".opus", ".aac", ".m4a":
		return "audio", 16 << 20
	case ".pdf":
		return "pdf", 12 << 20
	case ".txt", ".md", ".log", ".csv", ".json", ".xml", ".yaml", ".yml", ".ini", ".srt", ".vtt":
		return "text", 4 << 20
	case ".zip", ".tar", ".tgz":
		return "archive", aftercare.MaxPreviewArchive
	case ".gz":
		if strings.HasSuffix(strings.ToLower(name), ".tar.gz") {
			return "archive", aftercare.MaxPreviewArchive
		}
	}
	return "", 0
}

func readerEligible(t task.Task) bool {
	return t.Status == task.Completed && t.ID != "" && !t.Trashed && t.Issue == "" &&
		t.Checkpoint.Sealed && !t.Checkpoint.Conflict && !t.Checkpoint.Interrupted && t.Checkpoint.ModTime != 0 &&
		t.Total > 0 && t.Downloaded == t.Total && t.BT == nil && task.Protocol(t.URL) != "bt" &&
		filepath.IsLocal(t.Name) && !strings.ContainsAny(t.Name, `<>:"/\|?*`) &&
		filepath.IsAbs(t.Directory) && filepath.Clean(t.Directory) == t.Directory && !strings.HasPrefix(filepath.ToSlash(t.Directory), "//")
}

// Resolve exclusively from the manager's committed record. A file operation,
// removal, or revision change during decoding invalidates the result. Do not
// hold the scheduler lock during disk reads, digest checks or image decoding.
func (m *Manager) ReadTaskPreview(id string, thumbnail bool) (TaskPreview, error) {
	m.mu.Lock()
	e := m.items[id]
	if m.closed || e == nil || e.fileOp || e.task.ID != id || !readerEligible(e.task) {
		m.mu.Unlock()
		return TaskPreview{}, errTaskPreview
	}
	t := e.task
	kind, limit := readerFormat(t.Name)
	if t.Total > limit || thumbnail && kind != "image" {
		m.mu.Unlock()
		return TaskPreview{}, errTaskPreview
	}
	m.wg.Add(1)
	m.mu.Unlock()
	defer m.wg.Done()

	file, err := openLibraryFile(t.Directory, t.Name)
	if err != nil {
		return TaskPreview{}, errTaskPreview
	}
	defer file.root.Close()
	if !libraryMetadata(t, file.info) {
		return TaskPreview{}, errTaskPreview
	}
	data, err := m.readPreviewBlocks(t, file)
	if err != nil {
		return TaskPreview{}, errTaskPreview
	}
	result, err := renderTaskPreview(kind, t.Name, data, thumbnail)
	if err != nil || !libraryUnchanged(t.Directory, file) {
		return TaskPreview{}, errTaskPreview
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.items[id] != e || e.fileOp || e.task.Revision != t.Revision || !readerEligible(e.task) {
		return TaskPreview{}, errTaskPreview
	}
	return result, nil
}

// Authenticate the bytes actually returned. A separate verification pass
// followed by reopening the file would leave a replacement/write window.
func (m *Manager) readPreviewBlocks(t task.Task, file fileCareFile) ([]byte, error) {
	f, err := file.root.Open(file.name)
	if err != nil {
		return nil, errTaskPreview
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(file.info, opened) || opened.Size() != t.Total || !file.info.ModTime().Equal(opened.ModTime()) {
		return nil, errTaskPreview
	}
	data := make([]byte, t.Total)
	for start := int64(0); start < t.Total; start += task.BlockSize {
		select {
		case <-m.stop:
			return nil, closing
		default:
		}
		part := data[start:min(start+task.BlockSize, t.Total)]
		b, err := m.store.BlockAt(t.ID, start/task.BlockSize)
		if err != nil || b.Index != start/task.BlockSize || b.Length != int64(len(part)) {
			return nil, errTaskPreview
		}
		if _, err := f.ReadAt(part, start); err != nil || blake3.Sum256(part) != b.Hash {
			return nil, errTaskPreview
		}
	}
	return data, nil
}
