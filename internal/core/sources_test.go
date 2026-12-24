package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"downplus/internal/engine"
	"downplus/internal/task"
)

func TestDetailsPageSparseCursor(t *testing.T) {
	runs := make(heldEngine)
	m := openManagerWithEngine(t, t.TempDir(), runs, nil)
	must(t, m.Create(task.Input{URL: "https://example.test/big"}))
	r := receive(t, runs)
	id := r.Task.ID
	blocks := make([]task.Block, 61)
	for i := range blocks {
		blocks[i] = task.Block{Index: int64(i) * 4096, Length: 1}
	}
	must(t, r.report(engine.Progress{Downloaded: 61, Total: 1 << 40, Checkpoint: &task.Checkpoint{Sparse: true}, Blocks: blocks, Segmented: true}))
	first := int64(0)
	for i, n := range []int{30, 30, 1} {
		d, err := m.DetailPage(id, first)
		must(t, err)
		if len(d.Blocks) != n || d.HasMore != (i < 2) || d.Blocks[0].Index != int64(i*30*4096) {
			t.Fatal(i, d)
		}
		first = d.Blocks[n-1].Index + 1
	}
	if _, err := m.DetailPage(id, -1); err == nil {
		t.Fatal("accepted negative cursor")
	}
	r.done <- context.Canceled
}
func TestAuthorizedRefreshThenMirrorsKeepCheckpoints(t *testing.T) {
	runs := make(heldEngine)
	m := openManagerWithEngine(t, t.TempDir(), runs, nil)
	var calls atomic.Int32
	m.SetRefresh(func(ctx context.Context, x task.Task) (string, error) {
		calls.Add(1)
		if x.PluginID != "granted" || x.SourceURL == "" || x.Downloaded != 10 {
			return "", errors.New("unauthorized")
		}
		if _, err := m.Get(x.ID); err != nil {
			return "", err
		} // resolver must not run under mu
		return "https://example.test/refreshed?token=hidden", nil
	})
	in := task.Input{URL: "https://example.test/original", PluginID: "granted", SourceURL: "https://source.test", Mirrors: []string{"https://example.test/one", "https://example.test/two"}}
	must(t, m.Create(in))
	r := receive(t, runs)
	cp := task.Checkpoint{Resource: task.Resource{Source: "original", ETag: "old"}}
	block := task.Block{Length: 10, Hash: [32]byte{1}}
	must(t, r.report(engine.Progress{Downloaded: 10, Total: 50, Checkpoint: &cp, Blocks: []task.Block{block}}))
	for i, issue := range []string{"auth", "auth", "network"} {
		r.done <- engine.ProblemFor(issue, "https://example.test/?token=hidden")
		r = receive(t, runs)
		want := []string{"https://example.test/refreshed?token=hidden", in.Mirrors[0], in.Mirrors[1]}[i]
		if r.Task.URL != want || r.Task.Downloaded != 10 || r.Task.Checkpoint.Resource != cp.Resource || len(r.Blocks) != 1 || r.Blocks[0] != block || r.AllowUncertain {
			t.Fatal("wrong source or missing verification baseline", i)
		}
	}
	r.done <- engine.ProblemFor("conflict", "hidden")
	id := r.Task.ID
	x := stopped(t, m, id, task.NeedsAction)
	if calls.Load() != 1 || !x.Checkpoint.Conflict || m.TryResume(id) == nil {
		t.Fatal("bypassed conflict or repeated refresh")
	}
	d, err := m.Details(id)
	must(t, err)
	if len(d.Blocks) != 1 || d.Blocks[0].Length != 10 || len(d.Events) < 3 {
		t.Fatal(d)
	}
	for _, event := range d.Events {
		if event.At <= 0 || strings.Contains(event.Message, "hidden") || strings.Contains(event.Message, "https://") {
			t.Fatal("leaked private information")
		}
	}
	if m.UpdateURL(id, "https://example.test/stream.m3u8") == nil || m.UpdateURL(id, "ftp://example.test/file") == nil {
		t.Fatal("cross-protocol address update")
	}
	must(t, m.Create(task.Input{URL: "https://example.test/no-plugin"}))
	r = receive(t, runs)
	r.done <- engine.ProblemFor("auth", "denied")
	stopped(t, m, r.Task.ID, task.NeedsAction)
	if calls.Load() != 1 {
		t.Fatal("refresh ran without a plugin")
	}
}

func TestBTAndProcessingPauseWithoutPromotingLiveBytes(t *testing.T) {
	runs := make(heldEngine)
	dir := t.TempDir()
	m := openManagerWithEngine(t, dir, runs, nil)
	must(t, m.Create(task.Input{URL: strings.Repeat("a", 40), Seed: true}))
	r := receive(t, runs)
	id := r.Task.ID
	cp := task.Checkpoint{BTPieces: []byte{1, 2}}
	must(t, r.report(engine.Progress{Checkpoint: &cp, Downloaded: 7, Total: 20}))
	must(t, r.report(engine.Progress{Status: task.Seeding, Downloaded: 20, Total: 20, Uploaded: 15, UploadSpeed: 512, BT: &task.TorrentInfo{Pieces: 2}}))
	x, err := m.Get(id)
	must(t, err)
	if x.Status != task.Seeding || x.UploadSpeed != 512 || x.Uploaded != 15 || x.BT == nil || m.Trash(id) == nil {
		t.Fatal(x)
	}
	must(t, m.Pause(id))
	x = stopped(t, m, id, task.Paused)
	if x.UploadSpeed != 0 || x.Uploaded != 15 || x.Downloaded != 7 {
		t.Fatal("live bytes or stale speed persisted", x)
	}
	must(t, m.Close())
	m = openManagerWithEngine(t, dir, runs, nil)
	if m.UpdateURL(id, "https://example.test/file") == nil || m.Relocate(id, x.Partial()) == nil || m.Rename(id, "other") == nil || m.RemoveWithFile(id) == nil {
		t.Fatal("allowed single-file operation on BT task")
	}
	must(t, m.Resume(id))
	r = receive(t, runs)
	if r.Task.BT == nil || r.Task.BT.Pieces != 2 || r.Task.Uploaded != 15 || len(r.Task.Checkpoint.BTPieces) != 2 {
		t.Fatal("BT metrics lost", r.Task)
	}
	must(t, r.report(engine.Progress{Status: task.Processing, Downloaded: 7, Total: 20}))
	if m.Remove(id) == nil {
		t.Fatal("removed an active processor")
	}
	must(t, m.Pause(id))
	stopped(t, m, id, task.Paused)
}

func TestPortableInputImportIsAtomicAndRedacted(t *testing.T) {
	m := openManagerWithEngine(t, t.TempDir(), make(heldEngine), nil)
	inputs := make([]task.Input, 101)
	for i := range inputs {
		inputs[i] = task.Input{URL: fmt.Sprintf("https://example.test/file-%d", i), StartPaused: true}
	}
	inputs[100].Priority = 2
	if m.Import(inputs) == nil || len(m.List().Tasks) != 0 {
		t.Fatal("partial import")
	}
	inputs[100].Priority = 0
	inputs[0].Directory = t.TempDir()
	inputs[0].Mirrors = []string{"https://example.test/signed?secret"}
	must(t, m.Import(inputs))
	s := m.List()
	if len(s.Tasks) != 101 {
		t.Fatal(len(s.Tasks))
	}
	ids := make([]string, 0, len(s.Tasks))
	for _, x := range s.Tasks {
		if x.Directory != s.Directory || len(x.Mirrors) != 0 {
			t.Fatal("untrusted options imported")
		}
		ids = append(ids, x.ID)
	}
	out, err := m.Export(ids)
	must(t, err)
	if len(out) != 101 || out[0].Directory != "" {
		t.Fatal("export includes local directory")
	}
	hash := strings.Repeat("a", 40)
	safe, err := portable(task.Input{URL: "magnet:?xt=urn:btih:" + hash + "&xt=https://hidden&tr=private"})
	must(t, err)
	if safe.URL != "magnet:?xt=urn:btih:"+hash {
		t.Fatal("unexpected tracker or extra magnet metadata")
	}
	must(t, m.Create(task.Input{URL: "https://example.test/signed?secret", StartPaused: true}))
	for _, x := range m.List().Tasks {
		if x.Name == "signed" {
			if _, err := m.Export([]string{x.ID}); err == nil {
				t.Fatal("signed link exported")
			}
		}
	}
}
