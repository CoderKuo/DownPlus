package core

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
)

// Keep the worker alive while the test drives progress and changes settings.
type heldRun struct {
	engine.PreparedTask
	report engine.Reporter
	done   chan error
}

type heldEngine chan heldRun

func (heldEngine) Name() string                      { return "held" }
func (heldEngine) Capabilities() engine.Capabilities { return engine.Capabilities{} }
func (heldEngine) Prepare(ctx context.Context, t task.Task) (engine.PreparedTask, error) {
	return engine.PreparedTask{Task: t}, ctx.Err()
}
func (e heldEngine) Run(ctx context.Context, p engine.PreparedTask, report engine.Reporter) error {
	run := heldRun{p, report, make(chan error, 1)}
	select {
	case e <- run:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-run.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("no worker or event received")
		var zero T
		return zero
	}
}

func TestBatchFailureIsAtomic(t *testing.T) {
	dir := t.TempDir()
	runs := make(heldEngine, 2)
	m := openManagerWithEngine(t, dir, runs, nil)
	in := task.Input{URL: " https://example.test/file?token=secret#first "}
	if err := m.CreateBatch(nil); err == nil {
		t.Fatal("empty batch accepted")
	}
	if err := m.CreateBatch(make([]task.Input, 101)); err == nil || !strings.Contains(err.Error(), "100") {
		t.Fatal("invalid batch size accepted", err)
	}
	duplicate := task.Input{URL: "https://EXAMPLE.test:443/file?token=secret#other"}
	if err := m.CreateBatch([]task.Input{in, duplicate}); err == nil || !strings.Contains(err.Error(), "1") || !strings.Contains(err.Error(), "2") || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "example.test") {
		t.Fatal("duplicate links must be identified by position only", err)
	}
	for _, last := range []task.Input{
		{URL: "https://example.test/%zz?token=secret"},
		{URL: "https://example.test/another", SpeedLimit: 1023},
		{URL: "https://example.test/another", Directory: filepath.Join(dir, "missing")},
	} {
		err := m.CreateBatch([]task.Input{in, last})
		if err == nil || !strings.Contains(err.Error(), "2") || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "example.test") {
			t.Fatal("missing item number or leaked URL", err)
		}
	}
	// Force an error after SQLite has already accepted the first row.
	db, err := sql.Open("sqlite", filepath.Join(dir, "downplus.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER reject_second BEFORE INSERT ON tasks WHEN (SELECT COUNT(*) FROM tasks) = 1 BEGIN SELECT RAISE(ABORT, 'second row'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := m.CreateBatch([]task.Input{in, {URL: "https://example.test/other"}}); err != databaseError {
		t.Fatal("expected transaction failure", err)
	}
	stored, err := m.store.Load()
	if err != nil || len(stored) != 0 || len(m.List().Tasks) != 0 || m.List().Sequence != 0 || len(runs) != 0 {
		t.Fatal("published or scheduled a failed batch", err)
	}
}

func TestBatchReservesNamesAndSharesGlobalLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.bin")
	if err := os.WriteFile(path, []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	runs := make(heldEngine, maxTransfers)
	m := openManagerWithEngine(t, dir, runs, nil)
	inputs := make([]task.Input, 100)
	for i := range inputs {
		inputs[i] = task.Input{URL: fmt.Sprintf("https://example.test/file.bin?q=%d#test", i)}
	}
	if err := m.Create(inputs[0]); err != nil {
		t.Fatal(err)
	}
	first := receive(t, runs)
	if err := m.CreateBatch(inputs); err != nil {
		t.Fatal(err)
	}
	second := receive(t, runs)
	if first.GlobalLimit == nil || first.GlobalLimit != second.GlobalLimit || first.TaskLimit == nil || second.TaskLimit == nil || first.TaskLimit == second.TaskLimit {
		t.Fatal("workers need one shared global bucket and a separate bucket per task")
	}
	names := make(map[string]bool)
	for _, item := range m.List().Tasks {
		if names[item.Name] || item.Name == "file.bin" || strings.Contains(item.URL, "#") {
			t.Fatal("name collision or fragment retained", item.Name)
		}
		names[item.Name] = true
	}
	if len(names) != 101 || !names["file (101).bin"] {
		t.Fatal("missing task or unexpected renaming", len(names))
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "kept" {
		t.Fatal("existing file overwritten", err)
	}
}

func checkBucket(t *testing.T, b *limiter.Bucket, limited bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	const request = 32 << 10
	n, err := (limiter.Pair{Task: b}).Take(ctx, request)
	if b == nil || err != nil || n <= 0 || (n < request) != limited {
		t.Fatalf("want limited=%t, got %d/%d: %v", limited, n, request, err)
	}
}

func TestSpeedLimitEventsAndDurableProgress(t *testing.T) {
	dir := t.TempDir()
	runs := make(heldEngine)
	events := make(chan Delta, 16)
	m := openManagerWithEngine(t, dir, runs, func(d Delta) { events <- d })
	if m.SetGlobalSpeedLimit(-1) == nil || m.SetSpeedLimit("missing", 0) != notFound {
		t.Fatal("invalid limit or missing task accepted")
	}
	if err := m.SetGlobalSpeedLimit(2048); err != nil {
		t.Fatal(err)
	}
	d := receive(t, events)
	if d.GlobalSpeedLimit != 2048 || d.Sequence != 1 || len(d.Tasks) != 0 || len(d.Removed) != 0 {
		t.Fatal("missing global-only event", d)
	}
	if err := m.Create(task.Input{URL: "https://example.test/file", MaxConnections: 4, SpeedLimit: 1024}); err != nil {
		t.Fatal(err)
	}
	r := receive(t, runs)
	id := r.Task.ID
	checkBucket(t, r.TaskLimit, true)
	checkBucket(t, r.GlobalLimit, true)
	if err := m.SetGlobalSpeedLimit(0); err != nil {
		t.Fatal(err)
	}
	checkBucket(t, r.GlobalLimit, false)
	if err := m.SetGlobalSpeedLimit(4096); err != nil {
		t.Fatal(err)
	}
	if err := r.report(engine.Progress{Status: task.Downloading, Connections: 3, Segmented: true, Speed: 800, Downloaded: 30, Total: 100}); err != nil {
		t.Fatal(err)
	}
	block := task.Block{Length: 50, Hash: [32]byte{1}}
	cp := task.Checkpoint{Sparse: true, ModTime: 123}
	if err := r.report(engine.Progress{Downloaded: 50, Total: 100, Checkpoint: &cp, Blocks: []task.Block{block}}); err != nil {
		t.Fatal(err)
	}
	x, err := m.Get(id)
	if err != nil || x.Downloaded != 50 || x.Speed != 800 || x.Connections != 3 || !x.Segmented {
		t.Fatal("checkpoint lost live transfer stats", x, err)
	}
	if err := r.report(engine.Progress{Status: task.Downloading, Connections: 2, Segmented: true, Speed: 700, Downloaded: 80, Total: 100}); err != nil {
		t.Fatal(err)
	}
	if m.SetSpeedLimit(id, 5) == nil {
		t.Fatal("invalid task limit accepted")
	}
	if err := m.SetSpeedLimit(id, 0); err != nil {
		t.Fatal(err)
	}
	checkBucket(t, r.TaskLimit, false)
	if err := m.SetSpeedLimit(id, 2048); err != nil {
		t.Fatal(err)
	}
	checkBucket(t, r.TaskLimit, true)
	for {
		d = receive(t, events)
		if len(d.Tasks) == 1 && d.Tasks[0].SpeedLimit == 2048 {
			break
		}
	}
	x = d.Tasks[0]
	if d.GlobalSpeedLimit != 4096 || x.Downloaded != 80 || x.Speed != 700 || x.Connections != 2 || !x.Segmented {
		t.Fatal("speed change lost active progress", d)
	}
	rows, err := m.store.Load()
	if err != nil || len(rows) != 1 || rows[0].Downloaded != 50 || !reflect.DeepEqual(rows[0].Checkpoint, cp) || rows[0].SpeedLimit != 2048 || rows[0].Connections != 0 {
		t.Fatal("speed change corrupted checkpoint", rows, err)
	}
	if err := m.Pause(id); err != nil {
		t.Fatal(err)
	}
	x = stopped(t, m, id, task.Paused)
	if x.Connections != 0 || x.Speed != 0 || x.Downloaded != 50 {
		t.Fatal("stale transfer stats", x)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = openManagerWithEngine(t, dir, runs, nil)
	if s := m.List(); s.GlobalSpeedLimit != 4096 || len(s.Tasks) != 1 || s.Tasks[0].MaxConnections != 4 || s.Tasks[0].SpeedLimit != 2048 {
		t.Fatal("settings did not survive restart", s)
	}
	if err := m.Resume(id); err != nil {
		t.Fatal(err)
	}
	r = receive(t, runs)
	if r.Task.Connections != 0 || r.Task.Segmented || len(r.Blocks) != 1 || r.Blocks[0] != block {
		t.Fatal("bad resume state", r.Task, r.Blocks)
	}
	checkBucket(t, r.TaskLimit, true)
	checkBucket(t, r.GlobalLimit, true)
	if err := r.report(engine.Progress{Status: task.Downloading, Connections: 2, Segmented: true}); err != nil {
		t.Fatal(err)
	}
	if err := r.report(engine.Progress{Status: task.Verifying, Connections: 2}); err != nil {
		t.Fatal(err)
	}
	if x, err = m.Get(id); err != nil || x.Connections != 0 || !x.Segmented {
		t.Fatal("invalid verification stats", x, err)
	}
	close(r.done)
	x = stopped(t, m, id, task.Completed)
	if x.Connections != 0 || !x.Segmented {
		t.Fatal("invalid completion stats", x)
	}
}
