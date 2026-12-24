package core

import (
	"bytes"
	"os"
	"testing"

	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

type previewFixture struct {
	manager *Manager
	task    task.Task
	control *engine.TransferControl
	path    string
	head    []byte
	tail    []byte
}

func makePreviewFixture(t *testing.T) previewFixture {
	t.Helper()
	dir := t.TempDir()
	m := openManagerWithEngine(t, dir, nil, nil)
	record, err := task.New(task.Input{URL: "https://example.invalid/movie.mp4", Name: "movie.mp4", Directory: dir})
	if err != nil {
		t.Fatal(err)
	}
	record.Status = task.Downloading
	record.Total = 3 * task.BlockSize
	record.Checkpoint.Sparse = true
	control := engine.NewTransferControl(1)
	head := make([]byte, 32)
	copy(head, []byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'})
	for i := 12; i < len(head); i++ {
		head[i] = byte(i)
	}
	tail := bytes.Repeat([]byte("confirmed-tail"), 3)[:32]
	blocks := []task.Block{
		{Index: 0, Length: int64(len(head)), Hash: blake3.Sum256(head)},
		{Index: 2, Length: int64(len(tail)), Hash: blake3.Sum256(tail)},
	}
	record.Downloaded = blocks[0].Length + blocks[1].Length
	path := record.Partial()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt(head, 0); err == nil {
		_, err = f.WriteAt(tail, 2*task.BlockSize)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	record.Checkpoint.ModTime = info.ModTime().UnixNano()
	record.Checkpoint.Resource.Source = "test-source"
	if err := m.store.Save(record, blocks...); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.items[record.ID] = &entry{task: record, control: control}
	m.mu.Unlock()
	return previewFixture{manager: m, task: record, control: control, path: path, head: head, tail: tail}
}

func TestVideoPreviewReadsOnlyConfirmedSparseRanges(t *testing.T) {
	fixture := makePreviewFixture(t)
	preview, err := fixture.manager.OpenVideoPreview(fixture.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := preview.ReadRange(8, 12)
	if err != nil || !bytes.Equal(got, fixture.head[8:20]) {
		t.Fatalf("confirmed head = %x, %v", got, err)
	}
	if _, err := preview.ReadRange(task.BlockSize+4, 16); err != ErrPreviewUnavailable {
		t.Fatalf("sparse hole error = %v", err)
	}
	got, err = preview.ReadRange(2*task.BlockSize+5, 20)
	if err != nil || !bytes.Equal(got, fixture.tail[5:25]) {
		t.Fatalf("confirmed tail = %x, %v", got, err)
	}
	if !preview.Valid() {
		t.Fatal("preview lease became invalid for the current transfer")
	}
}

func TestVideoPreviewRejectsUnrelatedAndNonVideoTasks(t *testing.T) {
	fixture := makePreviewFixture(t)
	if _, err := fixture.manager.OpenVideoPreview("not-the-current-task"); err == nil {
		t.Fatal("opened an unrelated task")
	}
	fixture.manager.mu.Lock()
	e := fixture.manager.items[fixture.task.ID]
	e.task.Name = "notes.pdf"
	fixture.manager.mu.Unlock()
	if _, err := fixture.manager.OpenVideoPreview(fixture.task.ID); err == nil {
		t.Fatal("opened a non-video filename")
	}
}

func TestVideoPreviewRevokesChangedFileAndTask(t *testing.T) {
	t.Run("replaced file", func(t *testing.T) {
		fixture := makePreviewFixture(t)
		preview, err := fixture.manager.OpenVideoPreview(fixture.task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(fixture.path, fixture.path+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fixture.path, bytes.Repeat([]byte{1}, int(2*task.BlockSize+32)), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := preview.ReadRange(0, 16); err != ErrPreviewRevoked {
			t.Fatalf("replaced file read error = %v", err)
		}
	})
	t.Run("task paused", func(t *testing.T) {
		fixture := makePreviewFixture(t)
		preview, err := fixture.manager.OpenVideoPreview(fixture.task.ID)
		if err != nil {
			t.Fatal(err)
		}
		fixture.manager.mu.Lock()
		fixture.manager.items[fixture.task.ID].task.Status = task.Paused
		fixture.manager.mu.Unlock()
		if _, err := preview.ReadRange(0, 16); err != ErrPreviewRevoked {
			t.Fatalf("paused task read error = %v", err)
		}
	})
}

func TestVideoPreviewChecksBoundsAndBlockDigest(t *testing.T) {
	fixture := makePreviewFixture(t)
	preview, err := fixture.manager.OpenVideoPreview(fixture.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, bounds := range [][2]int64{{-1, 1}, {0, 0}, {0, task.BlockSize + 1}, {preview.Size() - 1, 2}, {preview.Size(), 1}} {
		if data, err := preview.ReadRange(bounds[0], bounds[1]); data != nil || err != ErrPreviewRange {
			t.Fatalf("unexpected result for %v: %x, %v", bounds, data, err)
		}
	}
	got, err := preview.ReadRange(30, 100)
	if err != nil || !bytes.Equal(got, fixture.head[30:]) {
		t.Fatalf("read crossed into an uncommitted prefix: %x %v", got, err)
	}
	f, err := os.OpenFile(fixture.path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt([]byte("X"), 2*task.BlockSize+20)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	// Tampering outside the requested slice but inside its authenticated
	// block must be detected even if the file has the same identity and size.
	if data, err := preview.ReadRange(2*task.BlockSize, 4); data != nil || err != ErrPreviewRevoked {
		t.Fatalf("bad digest returned %x, %v", data, err)
	}
}

func TestVideoPreviewRejectsSwitches(t *testing.T) {
	for name, change := range map[string]func(*entry){
		"new attempt":       func(e *entry) { e.control = engine.NewTransferControl(2) },
		"different partial": func(e *entry) { e.task.Checkpoint.PartialPath = e.task.Path() },
		"new source":        func(e *entry) { e.task.URL = "https://example.invalid/second.mp4" },
		"new name":          func(e *entry) { e.task.Name = "other.mp4" },
		"deleted":           func(e *entry) { e.task.Trashed = true },
		"conflict":          func(e *entry) { e.task.Checkpoint.Conflict = true },
	} {
		t.Run(name, func(t *testing.T) {
			x := makePreviewFixture(t)
			p, err := x.manager.OpenVideoPreview(x.task.ID)
			if err != nil {
				t.Fatal(err)
			}
			x.manager.mu.Lock()
			change(x.manager.items[x.task.ID])
			x.manager.mu.Unlock()
			if data, err := p.ReadRange(0, 1); err != ErrPreviewRevoked || data != nil || p.Valid() {
				t.Fatalf("old task returned %x %v", data, err)
			}
		})
	}
}

func TestVideoPreviewContinuesOnlyOnSealedPublication(t *testing.T) {
	x := makePreviewFixture(t)
	p, err := x.manager.OpenVideoPreview(x.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Complete the existing inode with data in every block, then publish it.
	movie := bytes.Repeat([]byte{0x58}, int(x.task.Total))
	copy(movie, x.head)
	copy(movie[2*task.BlockSize:], x.tail)
	var blocks []task.Block
	for offset := int64(0); offset < x.task.Total; offset += task.BlockSize {
		blocks = append(blocks, task.Block{Index: offset / task.BlockSize, Length: task.BlockSize, Hash: blake3.Sum256(movie[offset : offset+task.BlockSize])})
	}
	f, err := os.OpenFile(x.path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(movie, 0)
	if err == nil {
		err = f.Sync()
	}
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(x.path, x.task.Path()); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(x.task.Path())
	if err != nil {
		t.Fatal(err)
	}
	x.manager.mu.Lock()
	e := x.manager.items[x.task.ID]
	e.control = nil
	record := x.task
	record.Downloaded, record.Status = record.Total, task.Completed
	record.Checkpoint.Sealed, record.Checkpoint.ModTime = true, st.ModTime().UnixNano()
	err = x.manager.persist(e, record, blocks...)
	x.manager.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	start := 2*task.BlockSize - 2
	if got, err := p.ReadRange(start, 10); err != nil || !bytes.Equal(got, movie[start:start+10]) {
		t.Fatalf("contiguous cross-block seek: %x %v", got, err)
	}
	completed, err := x.manager.OpenVideoPreview(record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.manager.Trash(record.ID); err != nil {
		t.Fatal(err)
	}
	if err := x.manager.Restore(record.ID); err != nil {
		t.Fatal(err)
	}
	if p.Valid() || completed.Valid() {
		t.Fatal("restoration revived a prior lease")
	}
	if err := x.manager.Remove(record.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := x.manager.OpenVideoPreview(record.ID); err == nil {
		t.Fatal("opened an orphan file")
	}
}

func TestVideoPreviewNoHeaderFallback(t *testing.T) {
	x := makePreviewFixture(t)
	// Replace the head with non-video bytes and make their hash valid. The
	// media suffix and a confirmed tail must still not grant a readable URL.
	bad := []byte("<!doctype html><title>movie</title>")
	f, err := os.OpenFile(x.path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(bad, 0)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	x.manager.mu.Lock()
	record := x.task
	record.Downloaded = int64(len(bad) + len(x.tail))
	err = x.manager.persist(x.manager.items[x.task.ID], record, task.Block{Index: 0, Length: int64(len(bad)), Hash: blake3.Sum256(bad)})
	x.manager.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.manager.OpenVideoPreview(x.task.ID); err == nil {
		t.Fatal("accepted HTML as a video")
	}
	if got := x.control.TakePriority(); got != 0 {
		t.Fatalf("first priority = %d", got)
	}
}
