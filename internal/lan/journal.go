package lan

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"downplus/internal/lan/batch"
)

const (
	maxItems     = 16
	retention    = 24 * time.Hour
	textLifetime = 2 * time.Minute
	bundleName   = "transfer.dppart"
)

// Item is the desktop projection. Absolute source and destination names never
// appear in it. Text is delivered only as a pending, in-memory local preview.
type Item struct {
	ID            string        `json:"id"`
	Kind          string        `json:"kind"`
	Incoming      bool          `json:"incoming"`
	Fingerprint   string        `json:"fingerprint"`
	State         string        `json:"state"`
	Label         string        `json:"label"`
	Total         int64         `json:"total"`
	Done          int64         `json:"done"`
	UpdatedAt     int64         `json:"updatedAt"`
	ExpiresAt     int64         `json:"expiresAt"`
	Text          string        `json:"text,omitempty"`
	Entries       []batch.Entry `json:"entries,omitempty"`
	Folder        string        `json:"folder,omitempty"`
	Bidirectional bool          `json:"bidirectional,omitempty"`
}

// Only live resumable jobs have a private record. The history row is reduced
// to a receipt, with neither paths, entry lists nor message bodies.
type record struct {
	Item
	Paired  int64
	Sources []string
	Dest    string
	Choices []batch.Choice
	Spool   string
}

func (r record) manifest() batch.Manifest { return batch.Manifest{ID: r.ID, Entries: r.Entries} }
func (r record) target() string {
	if r.Kind == "task" {
		return r.Spool
	}
	return r.Dest
}

type job struct {
	record
	message     string
	src         *batch.Source
	preview     *Preview
	destination os.FileInfo
	reader      []batch.Entry
	reading     bool
	digest      string
	localPause  bool
	cancel      context.CancelFunc
	after       string
	timer       *time.Timer
}

const journalSchema = `CREATE TABLE IF NOT EXISTS lan_jobs (
    id TEXT PRIMARY KEY NOT NULL, updated INTEGER NOT NULL,
    live INTEGER NOT NULL CHECK(live IN (0,1)), data BLOB NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS lan_recent ON lan_jobs(live,updated DESC);`

// Only terminal receipts are subject to the history cap. A paused transfer
// has its own deadline and must not be evicted by unrelated receipts.
func (e *Exchange) pruneHistory(cutoff int64) error {
	_, err := e.store.db.Exec(`DELETE FROM lan_jobs WHERE live=0 AND id NOT IN (
		SELECT id FROM lan_jobs WHERE live=0 AND updated>? ORDER BY updated DESC,id LIMIT ?
	)`, cutoff, maxItems)
	return err
}

func (e *Exchange) save(j *job, live bool) error {
	j.UpdatedAt = time.Now().UnixMilli()
	r := j.record
	if !live {
		r = record{Item: j.Item}
		r.Entries = nil
		r.Folder = ""
	}
	r.Text = ""
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = e.store.db.Exec(`INSERT INTO lan_jobs(id,updated,live,data) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET updated=excluded.updated,live=excluded.live,data=excluded.data`, r.ID, r.UpdatedAt, live, data)
	if err == nil && !live {
		return e.pruneHistory(time.Now().Add(-retention).UnixMilli())
	}
	return err
}

func (e *Exchange) records(live bool) ([]record, error) {
	cutoff := time.Now().Add(-retention).UnixMilli()
	rows, err := e.store.db.Query(`SELECT id,updated,data FROM lan_jobs WHERE live=? ORDER BY updated DESC,id LIMIT ?`, live, maxItems+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []record
	for rows.Next() {
		var id string
		var data []byte
		var r record
		var updated int64
		if err := rows.Scan(&id, &updated, &data); err != nil {
			return nil, err
		}
		if !live && (updated <= cutoff || len(list) == maxItems) {
			// One database connection: release the cursor before pruning. Avoid a
			// write transaction on every status poll when all receipts are fresh.
			if err := rows.Close(); err != nil {
				return nil, err
			}
			return list, e.pruneHistory(cutoff)
		}
		if json.Unmarshal(data, &r) != nil || r.ID != id || !validFingerprint(r.Fingerprint) || r.Text != "" || (live && len(list) >= maxItems) {
			return nil, errExchange
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

func (e *Exchange) recover() error {
	if _, err := e.store.db.Exec(journalSchema); err != nil {
		return err
	}
	if err := e.pruneHistory(time.Now().Add(-retention).UnixMilli()); err != nil {
		return err
	}
	rows, err := e.records(true)
	if err != nil {
		return err
	}
	for _, r := range rows {
		j := &job{record: r}
		if r.Kind != "text" && (r.manifest().Validate() != nil || !validFileOffer(r.offer())) {
			return errExchange
		}
		if r.Spool != "" && (r.Kind != "task" || !e.ownsSpool(r.Spool)) {
			return errExchange
		}
		e.jobs[j.ID] = j
		switch {
		case j.Kind == "text" || j.Kind == "library" || expired(j):
			e.end(j, "expired")
		case !e.authorized(j):
			e.end(j, "cancelled")
		default:
			// Nothing reconnects, reopens a source, or writes a user file during
			// recovery. Only a fresh, pinned session and a local click can resume.
			if j.State != "review" {
				if j.Incoming && len(j.Choices) == 0 {
					j.State = "pending"
					j.Dest = ""
					j.Folder = ""
				} else {
					j.State = "paused"
				}
			}
			if err := e.save(j, true); err != nil {
				return err
			}
			e.arm(j)
		}
	}
	return nil
}

func (r record) offer() offer {
	o := offer{Kind: r.Kind, Manifest: r.manifest(), Both: r.Bidirectional}
	if r.Kind == "task" {
		o.Task = r.Label
	}
	return o
}

func (e *Exchange) ownsSpool(dir string) bool {
	return filepath.Dir(dir) == e.profile && strings.HasPrefix(filepath.Base(dir), "lan-package-") && filepath.Clean(dir) == dir
}

func (e *Exchange) dropSpool(dir string) {
	if !e.ownsSpool(dir) {
		return
	}
	// The private directory is exclusively created by this app. Never recursively
	// delete a directory passed by a peer, the picker or a stored selection.
	root, err := os.OpenRoot(e.profile)
	if err != nil {
		return
	}
	defer root.Close()
	base := filepath.Base(dir)
	if st, err := root.Lstat(base); err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return
	}
	_ = root.Remove(filepath.Join(base, bundleName))
	_ = root.Remove(filepath.Join(base, ".downplus"))
	_ = root.Remove(base)
}

func expired(j *job) bool { return time.Now().UnixMilli() >= j.ExpiresAt }

// All journal transitions and timer callbacks run under Exchange.mu.
func (e *Exchange) arm(j *job) {
	j.timer = time.AfterFunc(time.Until(time.UnixMilli(j.ExpiresAt)), func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if !e.closed && e.jobs[j.ID] == j {
			e.end(j, "expired")
		}
	})
}

func (e *Exchange) add(j *job) error {
	if len(e.jobs) >= maxItems || e.jobs[j.ID] != nil {
		return errExchange
	}
	var exists bool
	if e.store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM lan_jobs WHERE id=?)`, j.ID).Scan(&exists) != nil || exists {
		return errExchange
	}
	lifetime := retention
	if j.Kind == "text" {
		lifetime = textLifetime
	}
	j.ExpiresAt = time.Now().Add(lifetime).UnixMilli()
	if err := e.save(j, true); err != nil {
		return err
	}
	e.jobs[j.ID] = j
	e.arm(j)
	return nil
}

func (e *Exchange) end(j *job, state string) {
	if e.jobs[j.ID] != j {
		return
	}
	if j.cancel != nil {
		if j.after == "" || j.after == "paused" {
			j.after = state
		}
		j.cancel()
		return
	}
	if j.timer != nil {
		j.timer.Stop()
	}
	if j.src != nil {
		j.src.Close()
		j.src = nil
	}
	j.message = ""
	j.State = state
	if state != "done" && j.Incoming && len(j.Choices) > 0 && j.target() != "" {
		_ = batch.Discard(j.target(), j.manifest(), j.Choices)
	}
	if j.Spool != "" {
		e.dropSpool(j.Spool)
	}
	delete(e.jobs, j.ID)
	if err := e.save(j, false); err != nil {
		e.fault = err
	}
}

func (e *Exchange) snapshot() (ExchangeStatus, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.fault != nil {
		return ExchangeStatus{}, errExchange
	}
	out := ExchangeStatus{Items: []Item{}, History: []Item{}}
	if c := e.current; c != nil && c.live() {
		out.Active = true
		out.NetworkID = c.network
		out.Address = c.w.Address()
		out.Peer = c.w.Peer()
		out.Fingerprint = c.pin
		out.ExpiresAt = c.expires.UnixMilli()
		out.QuotaMiB = c.quota >> 20
		if c.library != nil {
			out.Library = c.library.Manifest().Entries[0].Path
		}
	}
	for _, j := range e.jobs {
		if expired(j) {
			e.end(j, "expired")
			continue
		}
		it := j.Item
		if j.Kind == "text" && it.Incoming && it.State == "pending" && e.authorized(j) {
			it.Text = j.message
		}
		if !it.Incoming || it.State != "pending" {
			it.Entries = nil
		} else {
			it.Entries = slices.Clone(it.Entries)
		}
		out.Items = append(out.Items, it)
	}
	slices.SortFunc(out.Items, func(a, b Item) int {
		if a.UpdatedAt > b.UpdatedAt {
			return -1
		}
		if a.UpdatedAt < b.UpdatedAt {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	rows, err := e.records(false)
	if err != nil {
		return ExchangeStatus{}, err
	}
	for _, r := range rows {
		out.History = append(out.History, r.Item)
	}
	return out, nil
}

var errExchange = errors.New("lan: action unavailable, unapproved or expired")
