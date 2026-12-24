package core

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func readerRecord(t *testing.T, m *Manager, name string, data []byte) task.Task {
	t.Helper()
	record, err := task.New(task.Input{URL: "https://example.invalid/reader", Name: name, Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record.Path(), data, 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(record.Path())
	if err != nil {
		t.Fatal(err)
	}
	record.Status, record.Total, record.Downloaded = task.Completed, st.Size(), st.Size()
	record.Checkpoint = task.Checkpoint{Sealed: true, ModTime: st.ModTime().UnixNano()}
	var blocks []task.Block
	for offset := int64(0); offset < record.Total; offset += task.BlockSize {
		part := data[offset:min(offset+task.BlockSize, record.Total)]
		blocks = append(blocks, task.Block{Index: offset / task.BlockSize, Length: int64(len(part)), Hash: blake3.Sum256(part)})
	}
	if err := m.store.Save(record, blocks...); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.items[record.ID] = &entry{task: record}
	m.mu.Unlock()
	return record
}

func TestTaskReaderBoundToPublishedFile(t *testing.T) {
	m := openManagerWithEngine(t, t.TempDir(), nil, nil)
	text := "<img src=x onerror='bad()'>\n" + strings.Repeat("你", 50000)
	record := readerRecord(t, m, "test.MD", []byte(text))
	preview, err := m.ReadTaskPreview(record.ID, false)
	if err != nil || preview.Kind != "text" || !preview.Truncated || len(preview.Text) > 128<<10 || !utf8.ValidString(preview.Text) || !strings.HasPrefix(text, preview.Text) || len(preview.Data) != 0 {
		t.Fatalf("bad text preview: %q %d %v", preview.Kind, len(preview.Text), err)
	}
	if _, err := m.ReadTaskPreview(record.Path(), false); err == nil {
		t.Fatal("accepted a file path instead of an ID")
	}
	if _, err := m.ReadTaskPreview(record.ID, true); err == nil {
		t.Fatal("accepted a non-image thumbnail")
	}
	for name, change := range map[string]func(*entry){
		"in progress": func(e *entry) { e.task.Status = task.Downloading },
		"missing":     func(e *entry) { e.task.Issue = "missing" },
		"conflict":    func(e *entry) { e.task.Checkpoint.Conflict = true },
		"trash":       func(e *entry) { e.task.Trashed = true },
		"unsealed":    func(e *entry) { e.task.Checkpoint.Sealed = false },
		"torrent":     func(e *entry) { e.task.BT = &task.TorrentInfo{} },
		"mismatch":    func(e *entry) { e.task.Downloaded-- },
		"operation":   func(e *entry) { e.fileOp = true },
		"nonlocal":    func(e *entry) { e.task.Directory = `\\server\share` },
		"traversal":   func(e *entry) { e.task.Name = "../test.MD" },
	} {
		t.Run(name, func(t *testing.T) {
			m.mu.Lock()
			e := m.items[record.ID]
			change(e)
			m.mu.Unlock()
			_, err := m.ReadTaskPreview(record.ID, false)
			m.mu.Lock()
			e.task, e.fileOp = record, false
			m.mu.Unlock()
			if err == nil {
				t.Fatal("accepted an ineligible record")
			}
		})
	}
}

func TestTaskReaderAuthenticatesEveryBlock(t *testing.T) {
	m := openManagerWithEngine(t, t.TempDir(), nil, nil)
	data := make([]byte, task.BlockSize+42)
	copy(data, "RIFF\x10\x00\x00\x00WAVE")
	record := readerRecord(t, m, "track.wav", data)
	p, err := m.ReadTaskPreview(record.ID, false)
	if err != nil || p.MIME != "audio/wav" || !bytes.Equal(p.Data, data) {
		t.Fatal("could not read valid audio", err)
	}
	st, err := os.Stat(record.Path())
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1]++
	if err := os.WriteFile(record.Path(), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(record.Path(), st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if p, err := m.ReadTaskPreview(record.ID, false); err == nil || len(p.Data) > 0 {
		t.Fatal("accepted a rewritten second block with matching size and time")
	}
}

func TestTaskReaderRejectsLinksAndDirectories(t *testing.T) {
	m := openManagerWithEngine(t, t.TempDir(), nil, nil)
	record := readerRecord(t, m, "report.txt", []byte("same bytes"))
	other := filepath.Join(record.Directory, "unrelated.txt")
	if err := os.Rename(record.Path(), other); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(record.Path(), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadTaskPreview(record.ID, false); err == nil {
		t.Fatal("accepted a directory")
	}
	if err := os.Remove(record.Path()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, record.Path()); err != nil {
		t.Skip("symlink not available", err)
	}
	if _, err := m.ReadTaskPreview(record.ID, false); err == nil {
		t.Fatal("accepted a symlink")
	}
}

func TestTaskReaderRejectsSymlinkAncestors(t *testing.T) {
	m := openManagerWithEngine(t, t.TempDir(), nil, nil)
	record := readerRecord(t, m, "report.txt", []byte("same bytes"))
	alias := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(record.Directory), alias); err != nil {
		t.Skip("symlink not available", err)
	}
	m.mu.Lock()
	m.items[record.ID].task.Directory = filepath.Join(alias, filepath.Base(record.Directory))
	m.mu.Unlock()
	if _, err := m.ReadTaskPreview(record.ID, false); err == nil {
		t.Fatal("accepted symlink in a parent directory")
	}
}

func TestTaskReaderImageAndThumbnail(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 640, 480))); err != nil {
		t.Fatal(err)
	}
	m := openManagerWithEngine(t, t.TempDir(), nil, nil)
	record := readerRecord(t, m, "image.PNG", buf.Bytes())
	p, err := m.ReadTaskPreview(record.ID, false)
	if err != nil || p.MIME != "image/png" || !bytes.Equal(p.Data, buf.Bytes()) {
		t.Fatalf("incorrect image: %s %v", p.MIME, err)
	}
	p, err = m.ReadTaskPreview(record.ID, true)
	cfg, decodeErr := png.DecodeConfig(bytes.NewReader(p.Data))
	if err != nil || decodeErr != nil || cfg.Width != 256 || cfg.Height != 192 {
		t.Fatalf("invalid thumbnail: %+v %v %v", cfg, err, decodeErr)
	}
	if _, err := readerImage(".jpeg", buf.Bytes(), false); err == nil {
		t.Fatal("accepted a PNG file renamed to JPEG")
	}
}

func TestTaskReaderFormatAndSizeChecks(t *testing.T) {
	m := openManagerWithEngine(t, t.TempDir(), nil, nil)
	for name, data := range map[string]string{
		"picture.svg": "<svg></svg>", "html.png": "<b>not an image</b>", "app.exe": "hello",
		"binary.txt": "\x00\x01", "invalid.md": "\xfe", "fake.pdf": "<html>%%EOF",
		"fake.mp3": "ID3\x04\x00\x00\x7f\x7f\x7f\x7ffake", "fake.wav": "#EXTM3U\nhttps://example.invalid",
		"invalid.zip": "PK\x03\x04no directory", "big.txt": strings.Repeat("x", (4<<20)+1),
	} {
		record := readerRecord(t, m, name, []byte(data))
		if _, err := m.ReadTaskPreview(record.ID, false); err == nil {
			t.Fatalf("accepted malformed %q", name)
		}
	}
	pdf := readerRecord(t, m, "sample.PDF", []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n"))
	p, err := m.ReadTaskPreview(pdf.ID, false)
	if err != nil || p.MIME != "application/pdf" || p.Kind != "pdf" {
		t.Fatal("PDF not recognized", err)
	}
}
