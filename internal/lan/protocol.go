package lan

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"downplus/internal/lan/batch"
)

// The sender only offers immutable metadata. The receiver explicitly selects
// IDs, then requests one block at a time. No remote path or destination RPC.
type offer struct {
	Kind     string         `json:"kind"`
	Manifest batch.Manifest `json:"manifest"`
	Both     bool           `json:"both,omitempty"`
	Task     string         `json:"task,omitempty"`
}
type message struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}
type request struct {
	ID     string       `json:"id"`
	Digest string       `json:"digest,omitempty"`
	IDs    []string     `json:"ids,omitempty"`
	Done   int64        `json:"done,omitempty"`
	Cursor batch.Cursor `json:"cursor"`
}

func packet(op string, v any) wireRequest {
	data, _ := json.Marshal(v)
	return wireRequest{Op: op, Data: data}
}
func parse(r wireRequest, v any) bool {
	return len(r.Block) == 0 && json.Unmarshal(r.Data, v) == nil && bytes.Equal(packet("", v).Data, r.Data)
}
func (c *Connection) call(r wireRequest) error {
	reply, err := c.w.Call(c.ctx, r)
	if err != nil || reply.Op != "ok" || len(reply.Block) != 0 || len(reply.Data) != 0 {
		return errExchange
	}
	return nil
}

func validFileOffer(o offer) bool {
	m := o.Manifest
	if m.Validate() != nil || len(m.ID) < 20 || o.Kind != "sync" && o.Both || o.Kind != "task" && o.Task != "" {
		return false
	}
	switch o.Kind {
	case "files":
		return true
	case "library":
		return len(m.Entries) == 1 && !m.Entries[0].Directory
	case "sync":
		return validSync(m) && m.Entries[0].Directory && !strings.Contains(m.Entries[0].Path, "/")
	case "task":
		if len(m.Entries) != 1 || m.Entries[0].Directory || m.Entries[0].Path != bundleName || strings.Contains(o.Task, "/") {
			return false
		}
		test := m.Entries[0]
		test.Path = o.Task
		return (batch.Manifest{ID: m.ID, Entries: []batch.Entry{test}}).Validate() == nil
	}
	return false
}
func validText(t string) bool {
	return len(t) <= 4096 && utf8.ValidString(t) && strings.TrimSpace(t) != "" && !strings.ContainsRune(t, 0)
}

func (c *Connection) create(kind, id string, incoming bool) *job {
	return &job{record: record{Paired: c.paired, Item: Item{ID: id, Kind: kind, State: "pending", Incoming: incoming, Fingerprint: c.pin}}}
}
func (c *Connection) fileJob(o offer, incoming bool) *job {
	j := c.create(o.Kind, o.Manifest.ID, incoming)
	j.Entries = o.Manifest.Entries
	j.Bidirectional = o.Both
	j.Total = o.Manifest.Total()
	j.digest = o.Manifest.Digest()
	j.Label = path.Base(j.Entries[0].Path)
	if o.Kind == "task" {
		j.Label = o.Task
	}
	return j
}

func (c *Connection) reserve(j *job) bool {
	if c.reserved[j.ID] {
		return true
	}
	cost := j.manifest().Total()
	if j.Kind == "text" {
		cost = int64(len(j.message))
	}
	if cost < 0 || c.used > c.quota-cost || len(c.reserved) >= 256 {
		return false
	}
	c.used += cost
	c.reserved[j.ID] = true
	return true
}

func (c *Connection) receiveOffer(o offer, explicitPull bool) error {
	if !validFileOffer(o) || (o.Kind == "library") != explicitPull {
		return errExchange
	}
	j := c.fileJob(o, true)
	e := c.e
	e.mu.Lock()
	defer e.mu.Unlock()
	if !c.allowed(j.Kind, true) || !c.reserve(j) {
		return errExchange
	}
	if old := e.jobs[j.ID]; old != nil {
		// Re-advertising a resumable source is not a new consent decision.
		if old.Incoming && c.owns(old) && (old.State == "pending" || old.State == "paused") && old.Kind == j.Kind && old.Bidirectional == j.Bidirectional && old.Label == j.Label && old.manifest().Digest() == j.digest {
			return nil
		}
		return errExchange
	}
	return e.add(j)
}

func (c *Connection) receiveMessage(m message) error {
	if !validText(m.Text) || len(m.ID) != 26 || strings.Trim(m.ID, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
		return errExchange
	}
	e := c.e
	e.mu.Lock()
	defer e.mu.Unlock()
	j := c.create("text", m.ID, true)
	j.message = m.Text
	if !c.allowed("text", true) || !c.reserve(j) {
		return errExchange
	}
	return e.add(j)
}

func (c *Connection) SendText(text string) error {
	if !validText(text) {
		return errExchange
	}
	if err := c.begin("text", false); err != nil {
		return err
	}
	defer c.finish()
	e := c.e
	j := c.create("text", rand.Text(), false)
	e.mu.Lock()
	if !c.allowed("text", false) || e.add(j) != nil {
		e.mu.Unlock()
		return errExchange
	}
	e.mu.Unlock()
	if err := c.call(packet("text", message{j.ID, text})); err != nil {
		e.mu.Lock()
		e.end(j, "failed")
		e.mu.Unlock()
		return err
	}
	return nil
}

// Only this local decision may invoke the clipboard writer. Never read it.
func (e *Exchange) DecideText(id string, copyText bool, write func(string) bool) error {
	e.mu.Lock()
	c, j := e.current, e.jobs[id]
	if c == nil || !c.owns(j) || j.Kind != "text" || !j.Incoming || j.State != "pending" || !validText(j.message) {
		e.mu.Unlock()
		return errExchange
	}
	state := "rejected"
	if copyText {
		if write == nil || !write(j.message) {
			e.mu.Unlock()
			return errExchange
		}
		state = "done"
	}
	e.end(j, state)
	err := e.fault
	e.mu.Unlock()
	// Local copy/rejection is final even if delivery of the receipt fails.
	_ = c.call(packet(state, id))
	return err
}

func (c *Connection) handle(ctx context.Context, r wireRequest) (wireRequest, error) {
	if ctx.Err() != nil || len(r.Block) != 0 {
		return wireRequest{}, errExchange
	}
	ok := wireRequest{Op: "ok"}
	switch r.Op {
	case "text":
		var m message
		if len(r.Data) <= 26<<10 && parse(r, &m) {
			return ok, c.receiveMessage(m)
		}
	case "offer":
		var o offer
		if parse(r, &o) {
			return ok, c.receiveOffer(o, false)
		}
	case "start", "read", "verify":
		var q request
		if parse(r, &q) {
			return c.serveFile(ctx, r.Op, q)
		}
	case "done", "rejected", "cancelled", "paused", "failed":
		var id string
		if parse(r, &id) {
			return ok, c.control(id, r.Op)
		}
	case "list", "pull":
		return c.serveLibrary(r)
	}
	return wireRequest{}, errExchange
}

func (c *Connection) control(id, state string) error {
	e := c.e
	e.mu.Lock()
	defer e.mu.Unlock()
	j := e.jobs[id]
	if !c.owns(j) || j.State == "review" {
		return errExchange
	}
	switch state {
	case "done":
		if j.Incoming || j.Kind != "text" && (j.State != "running" || j.Done != j.Total) {
			return errExchange
		}
	case "rejected":
		if j.Incoming || j.State != "pending" {
			return errExchange
		}
	case "paused":
		if j.Kind == "text" || j.State != "running" {
			return errExchange
		}
		return e.pause(j)
	case "cancelled", "failed":
	default:
		return errExchange
	}
	e.end(j, state)
	return e.fault
}

func selection(entries []batch.Entry, ids []string) ([]batch.Entry, int64, bool) {
	if len(ids) > len(entries) {
		return nil, 0, false
	}
	chosen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if chosen[id] {
			return nil, 0, false
		}
		chosen[id] = true
	}
	var total int64
	list := make([]batch.Entry, 0, len(ids))
	for _, it := range entries {
		if chosen[it.ID] {
			list = append(list, it)
			total += it.Size
		}
	}
	return list, total, len(list) == len(ids)
}

func nextCursor(entries []batch.Entry, done int64) batch.Cursor {
	for _, it := range entries {
		if done < it.Size {
			return batch.Cursor{ID: it.ID, Offset: done}
		}
		done -= it.Size
	}
	return batch.Cursor{}
}

// The sender checks both the manifest and the negotiated selection. The peer
// can request only the next cursor, never a local path or arbitrary byte range.
func (c *Connection) serveFile(ctx context.Context, op string, q request) (wireRequest, error) {
	e := c.e
	e.mu.Lock()
	defer e.mu.Unlock()
	j := e.jobs[q.ID]
	if !c.owns(j) || j.Incoming || j.src == nil || j.reading || j.digest != q.Digest || j.Kind == "library" && c.library == nil {
		return wireRequest{}, errExchange
	}
	src := j.src
	switch op {
	case "start":
		if j.localPause || (j.State != "pending" && j.State != "running" && j.State != "paused") || len(q.IDs) == 0 && j.Kind != "sync" || q.Cursor != (batch.Cursor{}) {
			return wireRequest{}, errExchange
		}
		list, total, valid := selection(j.Entries, q.IDs)
		if !valid || q.Done < 0 || q.Done > total || nextCursor(list, q.Done).Offset%batch.BlockSize != 0 || len(j.reader) > 0 && !slices.Equal(j.reader, list) {
			return wireRequest{}, errExchange
		}
		if src.CheckContext(ctx) != nil {
			if ctx.Err() == nil && c.live() {
				e.end(j, "failed")
			}
			return wireRequest{}, errExchange
		}
		j.reader = list
		j.Done = q.Done
		j.Total = total
		j.State = "running"
		return wireRequest{Op: "ok"}, e.save(j, true)
	case "verify":
		if j.State != "running" || j.Done != j.Total || src.CheckContext(ctx) != nil {
			return wireRequest{}, errExchange
		}
		return wireRequest{Op: "ok"}, nil
	case "read":
		if j.State != "running" || j.Done >= j.Total || q.Cursor != nextCursor(j.reader, j.Done) || len(q.IDs) != 0 {
			return wireRequest{}, errExchange
		}
		j.reading = true
		e.mu.Unlock()
		block, err := src.Read(ctx, q.Cursor)
		e.mu.Lock()
		j.reading = false
		if !c.owns(j) || j.State != "running" || j.src != src || ctx.Err() != nil {
			return wireRequest{}, errExchange
		}
		if err != nil {
			e.end(j, "failed")
			return wireRequest{}, errExchange
		}
		j.Done += int64(len(block))
		result := packet("block", sha256Hex(block))
		result.Block = block
		return result, nil
	}
	return wireRequest{}, errExchange
}
