package lan

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"downplus/internal/core"
	"downplus/internal/lan/batch"
	"downplus/internal/porting"
	"downplus/internal/storage"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

// Use two independent download databases and the real migration guards. There
// is deliberately no downloader: preview/import must never start a request.
func handoffManager(t *testing.T, seed []byte) (*core.Manager, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "downplus.db"))
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if len(seed) != 0 {
		x, err := task.New(task.Input{URL: "https://example.test/asset.bin", Directory: dir, StartPaused: true})
		if err != nil {
			t.Fatal(err)
		}
		id = x.ID
		x.Status, x.Total, x.Downloaded = task.Paused, int64(len(seed)+500), int64(len(seed))
		x.Checkpoint.Sparse = true
		if err := os.WriteFile(x.Partial(), seed, 0600); err != nil {
			t.Fatal(err)
		}
		if err := db.InsertMigration(x, []task.Block{{Length: x.Downloaded, Hash: blake3.Sum256(seed)}}); err != nil {
			t.Fatal(err)
		}
	}
	m, err := core.New(db, nil, dir, nil)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m, id
}

func TestHandoffTwoManagers(t *testing.T) {
	prefix := []byte("verified prefix")
	source, id := handoffManager(t, prefix)
	dest, _ := handoffManager(t, nil)
	a, b := wirePeers(t)
	open := func(local, peer *Pairing, m *core.Manager) *Exchange {
		t.Helper()
		if err := local.store.SetGrants(peer.id.Fingerprint(), Grants{TaskHandoff: true}); err != nil {
			t.Fatal(err)
		}
		e, err := NewExchange(local.store, t.TempDir(), m)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(e.Close)
		return e
	}
	sender, receiver := open(a, b, source), open(b, a, dest)
	if err := sender.start(a.id, loopLink(), b.id.Fingerprint(), "", 4, time.Minute); err != nil {
		t.Fatal(err)
	}
	status, err := sender.Status()
	if err != nil {
		t.Fatal(err)
	}
	if err := receiver.start(b.id, loopLink(), a.id.Fingerprint(), status.Address, 4, time.Minute); err != nil {
		t.Fatal(err)
	}
	send, err := sender.Active()
	if err != nil {
		t.Fatal(err)
	}
	recv, err := receiver.Active()
	if err != nil {
		t.Fatal(err)
	}
	checkEmpty := func(dir string) {
		t.Helper()
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatalf("unexpected output: %v, %v", files, err)
		}
	}
	for _, decision := range []string{"reject", "damaged", "import", "revoke"} {
		out := t.TempDir()
		before := len(dest.List().Tasks)
		if err := send.SendTask(id); err != nil {
			t.Fatal(decision, err)
		}
		s, err := receiver.Status()
		if err != nil || len(s.Items) != 1 {
			t.Fatal(s, err)
		}
		it := s.Items[0]
		if it.Kind != "task" || it.State != "pending" || !it.Incoming || it.Label != "asset.bin" || len(it.Entries) != 1 || it.ID == id {
			t.Fatal(it)
		}
		choices := []batch.Choice{{ID: it.Entries[0].ID}}
		if receiver.ImportTask(it.ID) == nil || recv.Accept(it.ID, choices, "") == nil {
			t.Fatal("accepted a task before preview")
		}
		if p, err := recv.Preview(it.ID, out); err != nil || len(p.Conflicts) != 0 {
			t.Fatal(p, err)
		}
		if err := recv.Accept(it.ID, choices, ""); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			s, err = receiver.Status()
			r, sendErr := sender.Status()
			if err != nil || sendErr != nil || len(s.Items) != 1 || time.Now().After(deadline) {
				t.Fatal(decision, s, r, err, sendErr)
			}
			if s.Items[0].State == "review" && len(r.Items) == 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		checkEmpty(sender.profile)
		checkEmpty(out)
		if len(dest.List().Tasks) != before {
			t.Fatal("receipt automatically imported a task")
		}
		switch decision {
		case "damaged":
			receiver.mu.Lock()
			file := filepath.Join(receiver.jobs[it.ID].Spool, bundleName)
			receiver.mu.Unlock()
			if err := os.WriteFile(file, []byte("incomplete"), 0600); err != nil {
				t.Fatal(err)
			}
			if receiver.ImportTask(it.ID) == nil {
				t.Fatal("imported a changed bundle")
			}
			fallthrough
		case "reject":
			if err := receiver.Action(it.ID, "reject"); err != nil {
				t.Fatal(err)
			}
		case "revoke":
			if err := b.store.Revoke(a.id.Fingerprint()); err != nil {
				t.Fatal(err)
			}
		case "import":
			if err := receiver.ImportTask(it.ID); err != nil {
				t.Fatal(err)
			}
			rows := dest.List().Tasks
			if len(rows) != 1 || rows[0].ID == id || rows[0].Status != task.Paused || rows[0].Directory != out || rows[0].Downloaded != int64(len(prefix)) {
				t.Fatal(rows)
			}
			if got, err := os.ReadFile(rows[0].Partial()); err != nil || !bytes.Equal(got, prefix) {
				t.Fatal(got, err)
			}
		}
		if receiver.ImportTask(it.ID) == nil {
			t.Fatal("reused a completed decision")
		}
		checkEmpty(receiver.profile)
		if decision != "import" {
			checkEmpty(out)
			if len(dest.List().Tasks) != before {
				t.Fatal("unexpected registration", decision)
			}
		}
	}
}

// Suspend the migration at its cancellable I/O boundary, not via a timing
// race with the machine's filesystem or a large temporary download.
type waitingMigration struct {
	started   chan struct{}
	cancelled chan struct{}
	release   chan struct{}
}

func (m *waitingMigration) wait(ctx context.Context) (porting.Report, error) {
	close(m.started)
	select {
	case <-ctx.Done():
		close(m.cancelled)
		<-m.release
	case <-m.release:
	}
	return porting.Report{}, context.Canceled
}

func (m *waitingMigration) ExportLANMigration(ctx context.Context, _, _ string) (porting.Report, error) {
	return m.wait(ctx)
}

func (m *waitingMigration) ImportLANMigration(ctx context.Context, _, _, _ string) (porting.Report, error) {
	return m.wait(ctx)
}

func TestExchangeStopMigration(t *testing.T) {
	for _, mode := range []string{"export", "import", "revoke"} {
		t.Run(mode, func(t *testing.T) {
			a, b := exchangeTestPeers(t, Grants{TaskHandoff: true}, 4, sessionLifetime)
			block := &waitingMigration{make(chan struct{}), make(chan struct{}), make(chan struct{})}
			unblock := sync.OnceFunc(func() { close(block.release) })
			defer unblock()
			out := t.TempDir()
			var id string
			var dest *core.Manager
			b.migration = block
			start := func() error { return b.conn.SendTask("paused-task") }
			if mode != "export" {
				source, taskID := handoffManager(t, []byte("verified prefix"))
				a.migration = source
				dest, _ = handoffManager(t, nil)
				exchangeTestOK(t, a.conn.SendTask(taskID))
				offer := b.pending(t, "task")
				id = offer.ID
				b.preview(t, offer, out)
				exchangeTestOK(t, b.conn.Accept(id, exchangeTestChoices(offer), ""))
				b.wait(t, id, "review")
				a.wait(t, id, "done")
				start = func() error { return b.ImportTask(id) }
			}
			result := make(chan error, 1)
			go func() { result <- start() }()
			wireWait(t, block.started)
			stopped := make(chan error, 1)
			go func() {
				if mode == "revoke" {
					stopped <- b.store.Revoke(a.id.Fingerprint())
				} else {
					b.Stop()
					stopped <- nil
				}
			}()
			wireWait(t, block.cancelled)
			wireWait(t, b.conn.w.Done())
			select {
			case <-stopped:
				t.Fatal("stop returned before the worker released its files")
			default:
			}
			unblock()
			select {
			case err := <-stopped:
				exchangeTestOK(t, err)
			case <-time.After(3 * time.Second):
				t.Fatal("stop did not complete after cancellation")
			}
			if <-result == nil || b.status(t).Active {
				t.Fatal("interrupted operation succeeded or session still active")
			}
			if dest != nil && len(dest.List().Tasks) != 0 {
				t.Fatal("interruption registered a task")
			}
			switch mode {
			case "import":
				b.wait(t, id, "review")
				b.migration = dest
				exchangeTestOK(t, b.ImportTask(id))
				if rows := dest.List().Tasks; len(rows) != 1 || rows[0].Status != task.Paused {
					t.Fatal("offline retry did not create exactly one paused task")
				}
			case "revoke":
				b.wait(t, id, "cancelled")
				if b.ImportTask(id) == nil {
					t.Fatal("revoked import was allowed")
				}
			case "export":
				if len(b.status(t).Items) != 0 || len(a.status(t).Items) != 0 {
					t.Fatal("interrupted preparation sent an offer")
				}
			}
			if spools, err := filepath.Glob(filepath.Join(b.profile, "lan-package-*")); err != nil || len(spools) != 0 {
				t.Fatal("leftover packages", spools, err)
			}
		})
	}
}
