package core

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"downplus/internal/porting"
	"downplus/internal/task"
)

func assertLANNoImport(t *testing.T, m *Manager, dir string) {
	t.Helper()
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("leftover partial", files, err)
	}
	if rows, err := m.store.Load(); err != nil || len(rows) != 0 || len(m.List().Tasks) != 0 {
		t.Fatal("unexpected task", rows, err)
	}
}

func TestLANMigrationStrictRollbackAndPause(t *testing.T) {
	source := openManagerWithEngine(t, t.TempDir(), nil, nil)
	data := make([]byte, task.BlockSize+64)
	copy(data, "first")
	copy(data[task.BlockSize:], "second-block")
	x := migrationSource(t, source, "https://example.test/demo.bin", data, 5, 12)
	path := filepath.Join(t.TempDir(), "demo.dppart")
	want, err := source.ExportLANMigration(t.Context(), x.ID, path)
	if err != nil || want.Skipped != 0 || want.Blocks != 2 || want.Bytes != 17 {
		t.Fatal(want, err)
	}
	if preview, err := porting.PreviewLAN(t.Context(), path); err != nil || preview != want {
		t.Fatal(preview, err)
	}
	m := openManagerWithEngine(t, t.TempDir(), nil, nil)
	dir := t.TempDir()
	for _, name := range []string{"", "Demo.bin", "demo.bin ", "another.bin"} {
		if _, err := m.ImportLANMigration(t.Context(), path, dir, name); !errors.Is(err, porting.ErrInvalid) {
			t.Fatal(name, err)
		}
		assertLANNoImport(t, m, dir)
	}
	// A valid first block must be rolled back if a later one changed after preview.
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	bad := bytes.Replace(original, []byte("second-block"), []byte("broken-block"), 1)
	if err := os.WriteFile(path, bad, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ImportLANMigration(t.Context(), path, dir, x.Name); !errors.Is(err, porting.ErrInvalid) {
		t.Fatal(err)
	}
	assertLANNoImport(t, m, dir)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := m.ImportLANMigration(t.Context(), path, dir, x.Name)
	if err != nil || got != want {
		t.Fatal(got, err)
	}
	rows, err := m.store.Load()
	if err != nil || len(rows) != 1 || rows[0].Status != task.Paused || rows[0].Downloaded != x.Downloaded || rows[0].ID == x.ID || rows[0].Name != x.Name {
		t.Fatal(rows, err)
	}
	if tasks := m.List().Tasks; len(tasks) != 1 || tasks[0].Status != task.Paused {
		t.Fatal(tasks)
	}
	if _, err := m.ImportLANMigration(t.Context(), path, dir, x.Name); !errors.Is(err, nameTaken) {
		t.Fatal(err)
	}
	// A bad local prefix remains recoverable manually, never through LAN.
	if err := os.WriteFile(x.Partial(), []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := source.ExportLANMigration(t.Context(), x.ID, path); !errors.Is(err, porting.ErrOutput) {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, original) {
		t.Fatal("replaced existing bundle", err)
	}
	other := filepath.Join(t.TempDir(), "damaged.dppart")
	if _, err := source.ExportLANMigration(t.Context(), x.ID, other); !errors.Is(err, porting.ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Fatal("left rejected bundle", err)
	}
	if report, err := source.ExportMigration(t.Context(), x.ID, other); err != nil || report.Skipped != 1 || report.Blocks != 1 {
		t.Fatal(report, err)
	}
}

func TestLANMigrationLoopbackRejectedWithoutRequests(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	source := openManagerWithEngine(t, t.TempDir(), nil, nil)
	x := migrationSource(t, source, srv.URL+"/demo.bin", []byte("prefix and suffix"), 6)
	path := filepath.Join(t.TempDir(), "demo.dppart")
	if _, err := source.ExportLANMigration(t.Context(), x.ID, path); !errors.Is(err, porting.ErrPrivate) {
		t.Fatal(err)
	}
	if _, err := source.ExportMigration(t.Context(), x.ID, path); err != nil {
		t.Fatal(err)
	}
	if _, err := porting.PreviewLAN(t.Context(), path); !errors.Is(err, porting.ErrPrivate) {
		t.Fatal(err)
	}
	m := openManagerWithEngine(t, t.TempDir(), nil, nil)
	dir := t.TempDir()
	if _, err := m.ImportLANMigration(t.Context(), path, dir, x.Name); !errors.Is(err, porting.ErrPrivate) {
		t.Fatal(err)
	}
	assertLANNoImport(t, m, dir)
	if hits.Load() != 0 {
		t.Fatal("migration contacted the source")
	}
}
