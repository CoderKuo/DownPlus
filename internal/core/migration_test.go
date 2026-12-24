package core

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	httpengine "downplus/internal/engine/http"
	"downplus/internal/porting"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func migrationSource(t *testing.T, m *Manager, raw string, data []byte, lengths ...int64) task.Task {
	t.Helper()
	if err := m.Create(task.Input{URL: raw, StartPaused: true, ExpectedSHA256: fmt.Sprintf("%x", sha256.Sum256(data))}); err != nil {
		t.Fatal(err)
	}
	x := m.List().Tasks[0]
	x.Total = int64(len(data))
	fingerprint := fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
	x.Checkpoint = task.Checkpoint{Sparse: true, Resource: task.Resource{Source: fingerprint, Effective: fingerprint, ETag: `"asset-v1"`}}
	f, err := os.OpenFile(x.Partial(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	var blocks []task.Block
	for i, length := range lengths {
		if length == 0 {
			continue
		}
		b := task.Block{Index: int64(i), Length: length}
		p := data[b.Start():b.End()]
		b.Hash = blake3.Sum256(p)
		if _, err = f.WriteAt(p, b.Start()); err != nil {
			t.Fatal(err)
		}
		x.Downloaded += length
		blocks = append(blocks, b)
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.persist(m.items[x.ID], x, blocks...); err != nil {
		t.Fatal(err)
	}
	return x
}

func TestPortingMigrationRepairOnlyMissing(t *testing.T) {
	const prefix, end = 32 << 10, 100 << 10
	data := make([]byte, 2*task.BlockSize+end)
	for i := range data {
		data[i] = byte(i*17 + 13)
	}
	var mu sync.Mutex
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		w.Header().Set("ETag", `"asset-v1"`)
		http.ServeContent(w, r, "demo.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	engine := &httpengine.Engine{Client: srv.Client()}
	source := openManagerWithEngine(t, t.TempDir(), engine, nil)
	x := migrationSource(t, source, srv.URL+"/demo.bin", data, prefix, task.BlockSize, end)
	path := filepath.Join(t.TempDir(), "demo.dppart")
	report, err := source.ExportMigration(t.Context(), x.ID, path)
	if err != nil || report.Blocks != 3 || report.Bytes != x.Downloaded {
		t.Fatal(report, err)
	}
	if st, err := os.Stat(path); err != nil || st.Size() > report.Bytes+4096 {
		t.Fatal("copied holes", err)
	}
	if _, err := source.ExportMigration(t.Context(), x.ID, path); err == nil {
		t.Fatal("overwrote bundle")
	}
	// Offset is inside the second packed block, not in the index or a gap.
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte{0, 0}, 2<<20); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	m := openManagerWithEngine(t, dir, engine, nil)
	report, err = m.ImportMigration(t.Context(), path, dir)
	if err != nil || report.Skipped != 1 || report.Blocks != 2 || report.Bytes != prefix+end {
		t.Fatal(report, err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = openManagerWithEngine(t, dir, engine, nil)
	got := m.List().Tasks[0]
	if got.ID == x.ID || got.Status != task.Paused || got.Downloaded != report.Bytes || got.Total != x.Total || !got.Checkpoint.Sparse || got.Directory != dir {
		t.Fatal(got)
	}
	if _, err = m.ImportMigration(t.Context(), path, dir); !errors.Is(err, nameTaken) {
		t.Fatal("overwrote task", err)
	}
	if _, err = os.Stat(got.Path()); !os.IsNotExist(err) {
		t.Fatal("premature publication", err)
	}
	mu.Lock()
	n := len(ranges)
	mu.Unlock()
	if n != 0 {
		t.Fatal("network activity before resume")
	}
	if err := m.Resume(got.ID); err != nil {
		t.Fatal(err)
	}
	finished := stopped(t, m, got.ID, task.Completed)
	if body, err := os.ReadFile(finished.Path()); err != nil || !bytes.Equal(body, data) {
		t.Fatal("incorrect bytes", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ranges) != 1 || ranges[0] != fmt.Sprintf("bytes=%d-%d", prefix, 2*task.BlockSize-1) {
		t.Fatal("downloaded confirmed bytes", ranges)
	}
}

func TestPortingMigrationAtomicAndNoReplace(t *testing.T) {
	m := openManagerWithEngine(t, t.TempDir(), nil, nil)
	x := migrationSource(t, m, "http://127.0.0.1/file.bin", []byte("prefix and a missing suffix"), 6)
	path := filepath.Join(t.TempDir(), "test.dppart")
	if _, err := m.ExportMigration(t.Context(), x.ID, x.Path()); err != nameTaken {
		t.Fatal(err)
	}
	if _, err := m.ExportMigration(t.Context(), x.ID, path); err != nil {
		t.Fatal(err)
	}
	dbDir, target := t.TempDir(), t.TempDir()
	other := openManagerWithEngine(t, dbDir, nil, nil)
	occupied := filepath.Join(target, x.Name)
	if err := os.WriteFile(occupied, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := other.ImportMigration(t.Context(), path, target); err != nameTaken {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(occupied); err != nil || string(got) != "untouched" {
		t.Fatal("replaced target")
	}
	db, err := sql.Open("sqlite", filepath.Join(dbDir, "downplus.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER reject_block BEFORE INSERT ON blocks BEGIN SELECT RAISE(ABORT,'block'); END;`); err != nil {
		t.Fatal(err)
	}
	target = t.TempDir()
	if _, err = other.ImportMigration(t.Context(), path, target); !errors.Is(err, databaseError) {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(target); err != nil || len(files) > 0 {
		t.Fatal("leftover partial", files, err)
	}
	if rows, err := other.store.Load(); err != nil || len(rows) > 0 || len(other.List().Tasks) > 0 {
		t.Fatal("partial DB commit", rows, err)
	}
	if _, err := os.Stat(x.Partial()); err != nil {
		t.Fatal("source removed")
	}
	if _, err = db.Exec(`DROP TRIGGER reject_block`); err != nil {
		t.Fatal(err)
	}
	// Two simultaneous imports may both pass preflight. Exactly one may
	// commit, and the losing import must clean up only its own partial.
	attempts := make(chan error, 2)
	for range 2 {
		go func() { _, err := other.ImportMigration(t.Context(), path, target); attempts <- err }()
	}
	wins := 0
	for range 2 {
		if err := <-attempts; err == nil {
			wins++
		} else if !errors.Is(err, nameTaken) {
			t.Fatal(err)
		}
	}
	files, err := os.ReadDir(target)
	if err != nil || wins != 1 || len(files) != 1 || len(other.List().Tasks) != 1 {
		t.Fatal("overlapping imports", wins, files, err)
	}
	if err := m.Trash(x.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ExportMigration(t.Context(), x.ID, filepath.Join(t.TempDir(), "trash.dppart")); err == nil || errors.Is(err, porting.ErrOutput) || strings.Contains(err.Error(), "127.") {
		t.Fatal(err)
	}
}
