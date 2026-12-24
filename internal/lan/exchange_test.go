package lan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"downplus/internal/lan/batch"
)

type exchangeTestPeer struct {
	*Exchange
	id   *Identity
	conn *Connection
}

func exchangeTestOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func exchangeTestOpen(t *testing.T, dir string) *Exchange {
	t.Helper()
	e, err := NewExchange(testStore(t, dir), dir, nil)
	exchangeTestOK(t, err)
	return e
}

func exchangeTestPeers(t *testing.T, g Grants, quota int64, ttl time.Duration) (*exchangeTestPeer, *exchangeTestPeer) {
	t.Helper()
	a := &exchangeTestPeer{Exchange: exchangeTestOpen(t, t.TempDir()), id: newIdentity(t)}
	b := &exchangeTestPeer{Exchange: exchangeTestOpen(t, t.TempDir()), id: newIdentity(t)}
	for local, remote := range map[*exchangeTestPeer]*exchangeTestPeer{a: b, b: a} {
		exchangeTestOK(t, local.store.Save(Device{Fingerprint: remote.id.Fingerprint(), Name: "peer", PairedAt: 1, Grants: g}))
	}
	exchangeTestConnect(t, a, b, quota, ttl)
	return a, b
}

func exchangeTestConnect(t *testing.T, a, b *exchangeTestPeer, quota int64, ttl time.Duration) {
	t.Helper()
	exchangeTestOK(t, a.start(a.id, loopLink(), b.id.Fingerprint(), "", quota, ttl))
	address := a.status(t).Address
	if address == "" {
		t.Fatal("missing loopback address")
	}
	exchangeTestOK(t, b.start(b.id, loopLink(), a.id.Fingerprint(), address, quota, ttl))
	for _, peer := range []*exchangeTestPeer{a, b} {
		c, err := peer.Active()
		exchangeTestOK(t, err)
		peer.conn = c
	}
}

func (p *exchangeTestPeer) status(t *testing.T) ExchangeStatus {
	t.Helper()
	st, err := p.Status()
	exchangeTestOK(t, err)
	return st
}

// Offers complete before Send/Pull returns; only the accepted transfer and
// its receipt are asynchronous. Never infer a job ID from timestamp order.
func (p *exchangeTestPeer) pending(t *testing.T, kind string) Item {
	t.Helper()
	st := p.status(t)
	var found Item
	for _, it := range st.Items {
		if it.Incoming && it.Kind == kind && it.State == "pending" {
			if found.ID != "" {
				t.Fatalf("multiple pending %s offers", kind)
			}
			found = it
		}
	}
	if found.ID == "" {
		t.Fatalf("no pending %s offer: %+v", kind, st.Items)
	}
	return found
}

func (p *exchangeTestPeer) wait(t *testing.T, id, state string) Item {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for {
		st := p.status(t)
		for _, it := range st.History {
			if it.ID == id {
				if it.State != state || it.Text != "" || len(it.Entries) != 0 {
					t.Fatalf("want %s receipt without payload, got %+v", state, it)
				}
				return it
			}
		}
		for _, it := range st.Items {
			if it.ID == id && it.State == state {
				return it
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("waiting for %s=%s: active=%v items=%+v", id, state, st.Active, st.Items)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func exchangeTestDone(t *testing.T, sender, receiver *exchangeTestPeer, id string, size int64) {
	t.Helper()
	for _, p := range []*exchangeTestPeer{receiver, sender} {
		it := p.wait(t, id, "done")
		if it.Incoming != (p == receiver) || it.Done != size || it.Total != size {
			t.Fatalf("wrong direction or byte count (want %d): %+v", size, it)
		}
	}
}

func exchangeTestEntry(t *testing.T, it Item, name string) batch.Entry {
	t.Helper()
	for _, entry := range it.Entries {
		if entry.Path == name {
			return entry
		}
	}
	t.Fatalf("missing %q in %+v", name, it.Entries)
	return batch.Entry{}
}

func exchangeTestChoices(it Item) []batch.Choice {
	var choices []batch.Choice
	for _, entry := range it.Entries {
		choices = append(choices, batch.Choice{ID: entry.ID})
	}
	return choices
}

func (p *exchangeTestPeer) preview(t *testing.T, it Item, dir string) Preview {
	t.Helper()
	plan, err := p.conn.Preview(it.ID, dir)
	exchangeTestOK(t, err)
	if plan.Folder != filepath.Base(dir) {
		t.Fatal("incorrect destination label", plan.Folder)
	}
	return plan
}

func exchangeTestContent(t *testing.T, dir, relative, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(relative)))
	exchangeTestOK(t, err)
	if string(data) != want {
		t.Fatalf("wrong contents of %s: got %d bytes, want %d", relative, len(data), len(want))
	}
}

func exchangeTestAbsent(t *testing.T, dir, relative string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(dir, relative)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing %s: %v", relative, err)
	}
}

func TestExchangeDuplexFiles(t *testing.T) {
	a, b := exchangeTestPeers(t, Grants{SendFiles: true, ReceiveFiles: true}, 16, sessionLifetime)
	src, dst, reverse := t.TempDir(), t.TempDir(), t.TempDir()
	data := string(bytes.Repeat([]byte{0, 1, 255}, batch.BlockSize/2))
	diffWrite(t, src, "tree/sub/data.bin", data)
	diffWrite(t, src, "tree/zero", "")
	exchangeTestOK(t, os.Mkdir(filepath.Join(src, "tree", "empty"), 0700))
	skip := diffWrite(t, src, "skip.txt", "not selected")
	other := diffWrite(t, t.TempDir(), "reply.txt", "reply")
	diffWrite(t, dst, "tree/sub/data.bin", "local")
	exchangeTestOK(t, a.conn.SendFiles([]string{filepath.Join(src, "tree"), skip}))
	exchangeTestOK(t, b.conn.SendFiles([]string{other}))
	forward, back := b.pending(t, "files"), a.pending(t, "files")
	if a.conn.Accept(back.ID, exchangeTestChoices(back), "") == nil {
		t.Fatal("accepted without a destination preview")
	}
	a.preview(t, back, reverse)
	plan := b.preview(t, forward, dst)
	conflict := exchangeTestEntry(t, forward, "tree/sub/data.bin")
	copyName := plan.Names[conflict.ID]
	if !slices.Equal(plan.Conflicts, []string{conflict.ID}) || copyName == "" {
		t.Fatal("missing copy suggestion", plan)
	}
	if b.conn.Accept(forward.ID, []batch.Choice{{ID: conflict.ID}}, "") == nil {
		t.Fatal("accepted implicit overwrite")
	}
	exchangeTestAbsent(t, dst, "tree/empty")
	exchangeTestAbsent(t, reverse, "reply.txt")
	var choices []batch.Choice
	for _, entry := range forward.Entries {
		if entry.Path != "skip.txt" {
			choices = append(choices, batch.Choice{ID: entry.ID, Name: plan.Names[entry.ID]})
		}
	}
	exchangeTestOK(t, b.conn.Accept(forward.ID, choices, ""))
	exchangeTestOK(t, a.conn.Accept(back.ID, exchangeTestChoices(back), ""))
	exchangeTestDone(t, a, b, forward.ID, int64(len(data)))
	exchangeTestDone(t, b, a, back.ID, 5)
	exchangeTestContent(t, dst, "tree/sub/data.bin", "local")
	exchangeTestContent(t, dst, "tree/sub/"+copyName, data)
	exchangeTestContent(t, dst, "tree/zero", "")
	exchangeTestContent(t, reverse, "reply.txt", "reply")
	exchangeTestAbsent(t, dst, "skip.txt")
	if entries, err := os.ReadDir(filepath.Join(dst, "tree", "empty")); err != nil || len(entries) != 0 {
		t.Fatal("empty directory not preserved", entries, err)
	}
}

func TestExchangeSessionQuotaAndExpiry(t *testing.T) {
	a, b := exchangeTestPeers(t, Grants{SendFiles: true, ReceiveFiles: true}, 1, sessionLifetime)
	dst := t.TempDir()
	data := string(bytes.Repeat([]byte("x"), 1<<19))
	for _, name := range []string{"first", "second"} {
		file := diffWrite(t, t.TempDir(), name, data)
		exchangeTestOK(t, a.conn.SendFiles([]string{file}))
		it := b.pending(t, "files")
		b.preview(t, it, dst)
		exchangeTestOK(t, b.conn.Accept(it.ID, exchangeTestChoices(it), ""))
		exchangeTestDone(t, a, b, it.ID, int64(len(data)))
		exchangeTestContent(t, dst, name, data)
	}
	probe := diffWrite(t, t.TempDir(), "probe", "x")
	if a.conn.SendFiles([]string{probe}) == nil || len(b.status(t).Items) != 0 {
		t.Fatal("session quota reset between offers")
	}
	a.Stop()
	b.Stop()
	exchangeTestConnect(t, a, b, 1, time.Second)
	exchangeTestOK(t, a.conn.SendFiles([]string{probe}))
	it := b.pending(t, "files")
	exchangeTestOK(t, b.Action(it.ID, "reject"))
	a.wait(t, it.ID, "rejected")
	for _, p := range []*exchangeTestPeer{a, b} {
		wireWait(t, p.conn.w.Done())
		if p.status(t).Active || p.conn.SendFiles([]string{probe}) == nil {
			t.Fatal("expired session still usable")
		}
	}
}

func TestExchangeRevokePending(t *testing.T) {
	a, b := exchangeTestPeers(t, Grants{SendFiles: true, ReceiveFiles: true}, 8, sessionLifetime)
	file := diffWrite(t, t.TempDir(), "offer", "pending")
	dst := t.TempDir()
	exchangeTestOK(t, a.conn.SendFiles([]string{file}))
	it := b.pending(t, "files")
	b.preview(t, it, dst)
	exchangeTestOK(t, b.store.SetGrants(a.id.Fingerprint(), Grants{}))
	wireWait(t, a.conn.w.Done())
	b.wait(t, it.ID, "cancelled")
	if b.conn.Accept(it.ID, exchangeTestChoices(it), "") == nil {
		t.Fatal("stale preview survived grant revocation")
	}
	a.Stop()
	exchangeTestConnect(t, a, b, 8, sessionLifetime)
	if a.conn.SendFiles([]string{file}) == nil || len(b.status(t).Items) != 0 {
		t.Fatal("revoked send permission survived reconnect")
	}
	exchangeTestAbsent(t, dst, "offer")
}

func TestExchangeTextDecisions(t *testing.T) {
	a, b := exchangeTestPeers(t, Grants{Text: true}, 8, sessionLifetime)
	for _, state := range []string{"rejected", "done", "expired"} {
		text := "private message: " + state
		exchangeTestOK(t, a.conn.SendText(text))
		it := b.pending(t, "text")
		if it.Text != text || a.wait(t, it.ID, "pending").Text != "" {
			t.Fatal("wrong text preview")
		}
		checkJournal := func() {
			t.Helper()
			for _, peer := range []*exchangeTestPeer{a, b} {
				var data []byte
				exchangeTestOK(t, peer.store.db.QueryRow(`SELECT data FROM lan_jobs WHERE id=?`, it.ID).Scan(&data))
				if bytes.Contains(data, []byte(text)) {
					t.Fatal("message body written to journal")
				}
			}
		}
		checkJournal()
		var copied []string
		write := func(s string) bool { copied = append(copied, s); return true }
		if state == "expired" {
			// Advance the message deadline without sleeping for its two-minute TTL.
			for _, p := range []*exchangeTestPeer{a, b} {
				p.mu.Lock()
				j := p.jobs[it.ID]
				j.timer.Stop()
				j.ExpiresAt = time.Now().Add(-time.Second).UnixMilli()
				p.arm(j)
				p.mu.Unlock()
			}
		} else {
			exchangeTestOK(t, b.DecideText(it.ID, state == "done", write))
		}
		b.wait(t, it.ID, state)
		a.wait(t, it.ID, state)
		if b.DecideText(it.ID, true, write) == nil {
			t.Fatal("accepted stale copy decision")
		}
		if state == "done" && !slices.Equal(copied, []string{text}) || state != "done" && len(copied) != 0 {
			t.Fatalf("unexpected writer calls for %s", state)
		}
		checkJournal()
	}
}

func TestExchangeExplicitTextAndLibraryPermissions(t *testing.T) {
	a, b := exchangeTestPeers(t, Grants{}, 4, sessionLifetime)
	root := filepath.Join(t.TempDir(), "docs")
	diffWrite(t, root, "sample", "kept")
	if a.conn.SendText("not granted") == nil || a.conn.ShareLibrary(root) == nil {
		t.Fatal("ungranted operation accepted")
	}
	exchangeTestOK(t, a.store.SetGrants(b.id.Fingerprint(), Grants{Text: true, ReadLibrary: true}))
	b.Stop()
	exchangeTestConnect(t, a, b, 4, sessionLifetime)
	if a.conn.SendText("not granted by receiver") == nil || len(b.status(t).Items) != 0 {
		t.Fatal("receiver accepted unapproved text")
	}
	exchangeTestOK(t, a.conn.ShareLibrary(root))
	page, err := b.conn.Browse(0)
	exchangeTestOK(t, err)
	if len(page.Entries) != 1 || b.conn.Pull("sample") == nil || b.conn.Pull("../other") == nil {
		t.Fatal("library selection must use a listed ID")
	}
	exchangeTestOK(t, b.conn.Pull(page.Entries[0].ID))
	it := b.pending(t, "library")
	dir := t.TempDir()
	b.preview(t, it, dir)
	exchangeTestOK(t, a.store.SetGrants(b.id.Fingerprint(), Grants{Text: true}))
	wireWait(t, b.conn.w.Done())
	b.Stop()
	if b.conn.Accept(it.ID, exchangeTestChoices(it), "") == nil || len(b.status(t).Items) != 0 {
		t.Fatal("withdrawn grant retained a pending pull")
	}
	exchangeTestAbsent(t, dir, "docs")
	exchangeTestContent(t, root, "sample", "kept")
	exchangeTestOK(t, b.store.SetGrants(a.id.Fingerprint(), Grants{Text: true}))
	exchangeTestConnect(t, a, b, 4, sessionLifetime)
	exchangeTestOK(t, a.conn.SendText("manual copy"))
	text := b.pending(t, "text")
	if b.DecideText(text.ID, true, func(string) bool { return false }) == nil || b.pending(t, "text").ID != text.ID {
		t.Fatal("a failed clipboard write must leave the decision pending")
	}
	exchangeTestOK(t, b.store.SetGrants(a.id.Fingerprint(), Grants{}))
	if b.DecideText(text.ID, true, func(string) bool { t.Error("copied after revoke"); return true }) == nil || len(b.status(t).Items) != 0 {
		t.Fatal("text survived revocation")
	}
}

func TestExchangeReadOnlyLibrary(t *testing.T) {
	a, b := exchangeTestPeers(t, Grants{ReadLibrary: true}, 8, sessionLifetime)
	root := filepath.Join(t.TempDir(), "library")
	for i := range 34 {
		diffWrite(t, root, fmt.Sprintf("%02d.txt", i), fmt.Sprintf("data-%02d", i))
	}
	exchangeTestOK(t, a.conn.ShareLibrary(root))
	var chosen batch.Entry
	for page, want := range []int{32, 2} {
		listing, err := b.conn.Browse(page)
		exchangeTestOK(t, err)
		if listing.Root != "library" || len(listing.Entries) != want || listing.More != (page == 0) {
			t.Fatalf("wrong page %d: %+v", page, listing)
		}
		for i, entry := range listing.Entries {
			if entry.Path != fmt.Sprintf("library/%02d.txt", page*32+i) {
				t.Fatal("wrong relative path", entry.Path)
			}
			chosen = entry
		}
	}
	dst := t.TempDir()
	exchangeTestOK(t, b.conn.Pull(chosen.ID))
	it := b.pending(t, "library")
	if !slices.Equal(it.Entries, []batch.Entry{chosen}) {
		t.Fatal("pull returned wrong selection")
	}
	b.preview(t, it, dst)
	exchangeTestAbsent(t, dst, "library")
	exchangeTestOK(t, b.conn.Accept(it.ID, exchangeTestChoices(it), ""))
	exchangeTestDone(t, a, b, it.ID, chosen.Size)
	exchangeTestContent(t, dst, chosen.Path, "data-33")
	exchangeTestContent(t, root, "33.txt", "data-33")
	exchangeTestAbsent(t, dst, "library/32.txt")
	exchangeTestOK(t, b.conn.Pull(chosen.ID))
	pending := b.pending(t, "library")
	exchangeTestOK(t, a.conn.ShareLibrary(""))
	b.wait(t, pending.ID, "cancelled")
	if _, err := b.conn.Browse(0); err == nil || b.conn.Pull(chosen.ID) == nil {
		t.Fatal("withdrawn library remained available")
	}
}

func TestExchangeSyncIncremental(t *testing.T) {
	a, b := exchangeTestPeers(t, Grants{Sync: true}, 8, sessionLifetime)
	src, dst := t.TempDir(), t.TempDir()
	root := filepath.Join(src, "tree")
	diffWrite(t, root, "a.txt", "original")
	keep := diffWrite(t, root, "keep.txt", "keep")
	offer := func(both bool) (Item, Preview) {
		t.Helper()
		exchangeTestOK(t, a.conn.SendSync(root, both))
		it := b.pending(t, "sync")
		if it.Bidirectional != both {
			t.Fatal("incorrect sync direction")
		}
		return it, b.preview(t, it, dst)
	}
	it, p := offer(false)
	if len(p.Unchanged)+len(p.Conflicts) != 0 {
		t.Fatal("unexpected initial preview", p)
	}
	exchangeTestOK(t, b.conn.Accept(it.ID, exchangeTestChoices(it), ""))
	exchangeTestDone(t, a, b, it.ID, 12)
	exchangeTestContent(t, dst, "tree/a.txt", "original")
	exchangeTestContent(t, dst, "tree/keep.txt", "keep")

	// Even the return direction needs an independent native selection and consent.
	replyDir := filepath.Join(dst, "tree")
	diffWrite(t, replyDir, "reply.txt", "reply")
	it, p = offer(true)
	if len(p.Unchanged) != len(it.Entries) || len(p.Conflicts) != 0 {
		t.Fatal("expected unchanged preview", p)
	}
	exchangeTestOK(t, b.conn.Accept(it.ID, nil, replyDir))
	exchangeTestDone(t, a, b, it.ID, 0)
	reply := a.pending(t, "sync")
	if reply.Bidirectional {
		t.Fatal("reply requested another return trip")
	}
	a.preview(t, reply, src)
	exchangeTestAbsent(t, root, "reply.txt")
	r := exchangeTestEntry(t, reply, "tree/reply.txt")
	exchangeTestOK(t, a.conn.Accept(reply.ID, []batch.Choice{{ID: r.ID}}, ""))
	exchangeTestDone(t, b, a, reply.ID, 5)
	exchangeTestContent(t, root, "reply.txt", "reply")

	exchangeTestOK(t, os.Remove(keep))
	diffWrite(t, root, "a.txt", "remote")
	diffWrite(t, replyDir, "a.txt", "local")
	it, p = offer(false)
	entry := exchangeTestEntry(t, it, "tree/a.txt")
	name := p.Names[entry.ID]
	if !slices.Equal(p.Conflicts, []string{entry.ID}) || name == "" {
		t.Fatal("missing sync conflict", p)
	}
	exchangeTestOK(t, b.conn.Accept(it.ID, []batch.Choice{{ID: entry.ID, Name: name}}, ""))
	exchangeTestDone(t, a, b, it.ID, 6)
	it, p = offer(false)
	if len(p.Unchanged) != len(it.Entries) || len(p.Conflicts) != 0 {
		t.Fatal("kept copy not recognized", p)
	}
	exchangeTestOK(t, b.conn.Accept(it.ID, nil, ""))
	exchangeTestDone(t, a, b, it.ID, 0)
	exchangeTestContent(t, replyDir, "a.txt", "local")
	exchangeTestContent(t, replyDir, name, "remote")
	exchangeTestContent(t, replyDir, "keep.txt", "keep")
}

func TestExchangeSyncChangesOnBothSides(t *testing.T) {
	a, b := exchangeTestPeers(t, Grants{Sync: true}, 8, sessionLifetime)
	left, right := t.TempDir(), t.TempDir()
	lroot, rroot := filepath.Join(left, "tree"), filepath.Join(right, "tree")
	diffWrite(t, lroot, "left.txt", "left")
	diffWrite(t, rroot, "right.txt", "right")
	exchangeTestOK(t, a.conn.SendSync(lroot, true))
	forward := b.pending(t, "sync")
	b.preview(t, forward, right)
	first := exchangeTestEntry(t, forward, "tree/left.txt")
	exchangeTestOK(t, b.conn.Accept(forward.ID, []batch.Choice{{ID: first.ID}}, rroot))
	exchangeTestDone(t, a, b, forward.ID, 4)
	exchangeTestContent(t, rroot, "left.txt", "left")
	back := a.pending(t, "sync")
	a.preview(t, back, left)
	if len(back.Entries) != 2 || back.Bidirectional {
		t.Fatal("reply should only include the original selection", back)
	}
	exchangeTestAbsent(t, lroot, "right.txt")
	second := exchangeTestEntry(t, back, "tree/right.txt")
	exchangeTestOK(t, a.conn.Accept(back.ID, []batch.Choice{{ID: second.ID}}, ""))
	exchangeTestDone(t, b, a, back.ID, 5)
	exchangeTestContent(t, lroot, "right.txt", "right")
}

// Perform exactly one real read and checkpoint it. This models a stopped worker
// without racing the scheduler to pause a fast loopback copy between blocks.
func exchangeTestPartial(t *testing.T, b *exchangeTestPeer, it Item, dst string) {
	t.Helper()
	b.preview(t, it, dst)
	choices := exchangeTestChoices(it)
	m := batch.Manifest{ID: it.ID, Entries: it.Entries}
	recv, err := batch.Open(dst, m, choices, false)
	exchangeTestOK(t, err)
	defer recv.Close()
	q := request{ID: it.ID, Digest: m.Digest()}
	for _, choice := range choices {
		q.IDs = append(q.IDs, choice.ID)
	}
	exchangeTestOK(t, b.conn.call(packet("start", q)))
	q.IDs = nil
	q.Cursor, _ = recv.Next()
	answer, err := b.conn.w.Call(t.Context(), packet("read", q))
	exchangeTestOK(t, err)
	var digest string
	exchangeTestOK(t, json.Unmarshal(answer.Data, &digest))
	exchangeTestOK(t, recv.Write(t.Context(), q.Cursor, answer.Block, digest))
	b.mu.Lock()
	j := b.jobs[it.ID]
	j.Choices, j.State = choices, "running"
	j.Done, j.Total = recv.Progress()
	err = b.save(j, true)
	b.mu.Unlock()
	exchangeTestOK(t, err)
}

func TestExchangeSyncOfflineThenResume(t *testing.T) {
	a, b := exchangeTestPeers(t, Grants{Sync: true}, 8, sessionLifetime)
	src := filepath.Join(t.TempDir(), "tree")
	dst := filepath.Join(t.TempDir(), "volume")
	exchangeTestOK(t, os.Mkdir(dst, 0700))
	data := string(bytes.Repeat([]byte("x"), batch.BlockSize)) + "remainder"
	diffWrite(t, src, "partial.bin", data)
	exchangeTestOK(t, a.conn.SendSync(src, false))
	it := b.pending(t, "sync")
	exchangeTestPartial(t, b, it, dst)
	// Interrupt the connection without an explicit pause. The original offer
	// must survive the restart, not expand to include newly added siblings.
	b.Stop()
	a.Stop()
	exchangeTestOK(t, os.Rename(dst, dst+"-offline"))
	diffWrite(t, src, "later.txt", "not approved")
	for _, peer := range []*exchangeTestPeer{a, b} {
		exchangeTestOK(t, peer.store.Close())
		peer.Exchange = exchangeTestOpen(t, peer.profile)
		if peer.status(t).Active || peer.wait(t, it.ID, "paused").Done != batch.BlockSize {
			t.Fatal("unexpected sync recovery")
		}
	}
	exchangeTestConnect(t, a, b, 8, sessionLifetime)
	exchangeTestOK(t, a.Action(it.ID, "resume"))
	if b.Action(it.ID, "resume") == nil {
		t.Fatal("resumed into an offline root")
	}
	exchangeTestAbsent(t, filepath.Dir(dst), filepath.Base(dst))
	exchangeTestOK(t, os.Rename(dst+"-offline", dst))
	exchangeTestOK(t, b.Action(it.ID, "resume"))
	exchangeTestDone(t, a, b, it.ID, int64(len(data)))
	exchangeTestContent(t, dst, "tree/partial.bin", data)
	exchangeTestAbsent(t, dst, "tree/later.txt")
}

func TestExchangeRestartCommittedPartial(t *testing.T) {
	for _, action := range []string{"resume", "cancel", "damaged"} {
		t.Run(action, func(t *testing.T) {
			a, b := exchangeTestPeers(t, Grants{SendFiles: true, ReceiveFiles: true}, 8, sessionLifetime)
			data := string(bytes.Repeat([]byte{0, 1}, batch.BlockSize/2)) + "tail after checkpoint"
			file := diffWrite(t, t.TempDir(), "partial.bin", data)
			dst := t.TempDir()
			exchangeTestOK(t, a.conn.SendFiles([]string{file}))
			it := b.pending(t, "files")
			exchangeTestPartial(t, b, it, dst)
			exchangeTestOK(t, b.Action(it.ID, "pause"))
			a.wait(t, it.ID, "paused")
			for _, peer := range []*exchangeTestPeer{a, b} {
				exchangeTestOK(t, peer.store.Close())
				peer.Exchange = exchangeTestOpen(t, peer.profile)
				if peer.status(t).Active || peer.wait(t, it.ID, "paused").Done != batch.BlockSize || peer.Action(it.ID, "resume") == nil {
					t.Fatal("invalid offline recovery")
				}
			}
			exchangeTestAbsent(t, dst, "partial.bin")
			exchangeTestConnect(t, a, b, 8, sessionLifetime)
			exchangeTestOK(t, a.Action(it.ID, "resume"))
			if st := b.status(t); len(st.Items) != 1 || st.Items[0].State != "paused" || st.Items[0].Done != batch.BlockSize {
				t.Fatal("re-offer lost checkpoint or started automatically", st.Items)
			}
			if action == "damaged" {
				parts, err := filepath.Glob(filepath.Join(dst, ".downplus", "*.part"))
				exchangeTestOK(t, err)
				if len(parts) != 1 {
					t.Fatal(parts)
				}
				exchangeTestOK(t, os.WriteFile(parts[0], bytes.Repeat([]byte{7}, batch.BlockSize), 0600))
				exchangeTestOK(t, b.Action(it.ID, "resume"))
				for _, peer := range []*exchangeTestPeer{b, a} {
					if peer.wait(t, it.ID, "failed").Done != batch.BlockSize {
						t.Fatal("read beyond a damaged checkpoint")
					}
				}
				exchangeTestAbsent(t, dst, "partial.bin")
			} else {
				exchangeTestOK(t, b.Action(it.ID, action))
				if action == "resume" {
					exchangeTestDone(t, a, b, it.ID, int64(len(data)))
					exchangeTestContent(t, dst, "partial.bin", data)
				} else {
					b.wait(t, it.ID, "cancelled")
					a.wait(t, it.ID, "cancelled")
					exchangeTestAbsent(t, dst, "partial.bin")
				}
			}
			entries, err := os.ReadDir(filepath.Join(dst, ".downplus"))
			if len(entries) != 0 || err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal("staging files not released", entries, err)
			}
		})
	}
}

func TestExchangeHistoryRetention(t *testing.T) {
	const limit = 16
	profile := t.TempDir()
	e := exchangeTestOpen(t, profile)
	pin := newIdentity(t).Fingerprint()
	exchangeTestOK(t, e.store.Save(Device{Fingerprint: pin, Name: "peer", PairedAt: 1, Grants: Grants{ReceiveFiles: true}}))
	live := &job{record: record{Item: Item{ID: "paused-transfer-00001", Kind: "files", Fingerprint: pin, State: "paused",
		Entries: []batch.Entry{{ID: "item", Path: "some.bin", SHA256: sha256Hex(nil)}}}, Paired: 1}}
	exchangeTestOK(t, e.add(live))
	cutoff := time.Now().Add(-24 * time.Hour).UnixMilli()
	stamp := func(id string, at int64) {
		t.Helper()
		_, err := e.store.db.Exec(`UPDATE lan_jobs SET updated=? WHERE id=?`, at, id)
		exchangeTestOK(t, err)
	}
	count := func(want int) {
		t.Helper()
		var n int
		exchangeTestOK(t, e.store.db.QueryRow(`SELECT count(*) FROM lan_jobs WHERE live=0`).Scan(&n))
		if n != want {
			t.Fatalf("stored %d receipts, want %d", n, want)
		}
	}
	// A live transfer is governed by its own expiry, never by receipt age or cap.
	stamp(live.ID, cutoff-1)
	for i := 0; i < limit+2; i++ {
		j := &job{record: record{Item: Item{ID: fmt.Sprintf("receipt-%02d", i), Kind: "files", State: "done", Fingerprint: pin,
			Text: "private", Folder: "private", Entries: live.Entries}, Sources: []string{"private"}, Dest: "private", Spool: "private"}}
		exchangeTestOK(t, e.save(j, false))
		stamp(j.ID, cutoff+time.Hour.Milliseconds()+int64(i))
	}
	count(limit)
	rows, err := e.records(false)
	exchangeTestOK(t, err)
	if len(rows) != limit || rows[0].ID != "receipt-17" || rows[limit-1].ID != "receipt-02" {
		t.Fatal("did not retain newest receipts", rows)
	}
	for _, r := range rows {
		if r.Text != "" || r.Folder != "" || r.Dest != "" || r.Spool != "" || len(r.Entries)+len(r.Sources) != 0 {
			t.Fatal("private job data in receipt")
		}
	}
	stamp("receipt-02", cutoff)
	stamp("receipt-03", cutoff+1)
	exchangeTestOK(t, e.pruneHistory(cutoff))
	count(limit - 1)
	// Polling must also prune, without waiting for the next terminal write.
	stamp("receipt-03", cutoff-1)
	st, err := e.Status()
	exchangeTestOK(t, err)
	if len(st.History) != limit-2 || len(st.Items) != 1 || st.Items[0].ID != live.ID {
		t.Fatal(st)
	}
	count(limit - 2)
	stamp("receipt-04", cutoff-1)
	exchangeTestOK(t, e.store.Close())
	e = exchangeTestOpen(t, profile)
	count(limit - 3)
	st, err = e.Status()
	exchangeTestOK(t, err)
	if len(st.Items) != 1 || st.Items[0].State != "paused" || st.Items[0].ID != live.ID {
		t.Fatal("history pruning evicted a resumable transfer", st.Items)
	}
}
