package lan

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"downplus/internal/lan/batch"
	"downplus/internal/porting"
)

func (c *Connection) SendFiles(paths []string) error {
	if err := c.begin("files", false); err != nil {
		return err
	}
	defer c.finish()
	return c.send("files", paths, false, "", "")
}

func (c *Connection) SendSync(dir string, both bool) error {
	if err := c.begin("sync", false); err != nil {
		return err
	}
	defer c.finish()
	return c.send("sync", []string{dir}, both, "", "")
}

func (c *Connection) send(kind string, paths []string, both bool, task, spool string) error {
	var src *batch.Source
	var err error
	if kind == "sync" {
		src, err = batch.SyncSource(c.ctx, paths[0], nil)
	} else {
		src, err = batch.Select(c.ctx, paths)
	}
	if err != nil {
		return errExchange
	}
	o := offer{kind, src.Manifest(), both, task}
	if !validFileOffer(o) {
		src.Close()
		return errExchange
	}
	j := c.fileJob(o, false)
	j.src = src
	j.Sources = slices.Clone(paths)
	j.Spool = spool
	e := c.e
	e.mu.Lock()
	if !c.allowed(kind, false) || e.add(j) != nil {
		e.mu.Unlock()
		src.Close()
		return errExchange
	}
	e.mu.Unlock()
	if err := c.call(packet("offer", o)); err != nil {
		e.mu.Lock()
		e.end(j, "failed")
		e.mu.Unlock()
		return errExchange
	}
	return nil
}

func (c *Connection) Preview(id, dir string) (Preview, error) {
	e := c.e
	e.mu.Lock()
	j := e.jobs[id]
	if !c.owns(j) || !j.Incoming || j.Kind == "text" || j.State != "pending" {
		e.mu.Unlock()
		return Preview{}, errExchange
	}
	m := j.manifest()
	kind := j.Kind
	e.mu.Unlock()
	if err := c.begin(kind, true); err != nil {
		return Preview{}, err
	}
	defer c.finish()
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || !os.SameFile(st, st) {
		return Preview{}, errExchange
	}
	var p Preview
	if kind == "task" {
		// Check the destination chosen for the eventual paused task. The
		// package itself is always received in a private profile directory.
		names := batch.Manifest{ID: id, Entries: slices.Clone(m.Entries)}
		names.Entries[0].Path = j.Label
		p, err = e.store.preview(c.ctx, c.pin, dir, "files", names)
	} else {
		p, err = e.store.preview(c.ctx, c.pin, dir, kind, m)
	}
	if err != nil {
		return Preview{}, errExchange
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !c.owns(j) || j.State != "pending" {
		return Preview{}, errExchange
	}
	j.Dest = dir
	j.Folder = p.Folder
	j.preview = &p
	j.destination = st
	return p, nil
}

func sameDirectory(dir string, expected os.FileInfo) bool {
	st, err := os.Lstat(dir)
	return err == nil && st.IsDir() && expected != nil && os.SameFile(st, expected)
}

func (c *Connection) Accept(id string, choices []batch.Choice, replyDir string) error {
	e := c.e
	e.mu.Lock()
	j := e.jobs[id]
	if !c.owns(j) || !j.Incoming || j.State != "pending" || j.preview == nil || j.Kind == "text" || !sameDirectory(j.Dest, j.destination) || !c.reserve(j) {
		e.mu.Unlock()
		return errExchange
	}
	m, kind, p, dest := j.manifest(), j.Kind, j.preview, j.Dest
	e.mu.Unlock()
	if err := c.begin(kind, true); err != nil {
		return err
	}
	defer c.finish()
	if len(choices) == 0 && (kind != "sync" || len(p.Unchanged) != len(m.Entries)) || len(choices) > len(m.Entries) {
		return errExchange
	}
	for _, ch := range choices {
		if slices.Contains(p.Unchanged, ch.ID) || ch.Name == "" && slices.Contains(p.Conflicts, ch.ID) || kind == "task" && ch.Name != "" {
			return errExchange
		}
	}
	if replyDir != "" {
		if kind != "sync" || !j.Bidirectional || replyDir != filepath.Join(dest, m.Entries[0].Path) {
			return errExchange
		}
		// A fresh native selection is mandatory. This offers the other side
		// its own independent preview, never permission to write either root.
		if err := c.send("sync", []string{replyDir}, false, "", ""); err != nil {
			return err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !c.owns(j) || j.State != "pending" || j.preview != p || !sameDirectory(j.Dest, j.destination) {
		return errExchange
	}
	if kind == "task" {
		var err error
		j.Spool, err = os.MkdirTemp(e.profile, "lan-package-")
		if err != nil {
			return errExchange
		}
	}
	j.Choices = slices.Clone(choices)
	if err := c.startReceive(j, false); err != nil {
		if j.Spool != "" {
			e.dropSpool(j.Spool)
			j.Spool = ""
		}
		j.Choices = nil
		return err
	}
	j.preview = nil
	return nil
}

// Requires e.mu. The receiver owns the only live checkpoint handle. A bounded
// worker group keeps polling independent of hashing, disk sync and network IO.
func (c *Connection) startReceive(j *job, resume bool) error {
	e := c.e
	if !c.owns(j) || j.cancel != nil || !j.Incoming || !c.reserve(j) {
		return errExchange
	}
	running := 0
	for _, it := range e.jobs {
		if it.cancel != nil {
			running++
		}
	}
	if running >= 3 {
		return errExchange
	}
	var recv *batch.Receiver
	var err error
	if len(j.Choices) > 0 {
		recv, err = batch.OpenContext(c.ctx, j.target(), j.manifest(), j.Choices, resume)
		if err != nil {
			return errExchange
		}
		j.Done, j.Total = recv.Progress()
	} else if j.Kind == "sync" && !resume {
		j.Done, j.Total = 0, 0
	} else {
		return errExchange
	}
	prev := j.State
	j.State = "running"
	j.after = ""
	j.digest = j.manifest().Digest()
	if e.save(j, true) != nil {
		j.State = prev
		if recv != nil {
			if resume {
				recv.Close()
			} else {
				recv.Cancel()
			}
		}
		return errExchange
	}
	ctx, cancel := context.WithDeadline(c.ctx, time.UnixMilli(j.ExpiresAt))
	j.cancel = cancel
	c.wg.Go(func() { c.receive(ctx, j, recv) })
	return nil
}

func (c *Connection) receive(ctx context.Context, j *job, recv *batch.Receiver) {
	e := c.e
	state := c.copyBlocks(ctx, j, recv)
	if recv != nil {
		recv.Close()
	}
	e.mu.Lock()
	j.cancel()
	j.cancel = nil
	if state != "done" && state != "review" {
		if j.after != "" {
			state = j.after
		} else if expired(j) {
			state = "expired"
		} else if !c.live() {
			state = "paused"
		}
	}
	j.after = ""
	switch state {
	case "review", "paused":
		j.State = state
		if err := e.save(j, true); err != nil {
			e.fault = err
		}
	default:
		e.end(j, state)
	}
	e.mu.Unlock()
	if state == "review" {
		state = "done"
	}
	if state == "expired" {
		state = "cancelled"
	}
	if c.live() && state != "paused" {
		_ = c.call(packet(state, j.ID))
	}
}

func (c *Connection) copyBlocks(ctx context.Context, j *job, recv *batch.Receiver) string {
	if recv != nil && recv.VerifyPrefix(ctx) != nil {
		return "failed"
	}
	e := c.e
	ids := make([]string, 0, len(j.Choices))
	for _, v := range j.Choices {
		ids = append(ids, v.ID)
	}
	q := request{ID: j.ID, Digest: j.digest, IDs: ids, Done: j.Done}
	if ctx.Err() != nil || c.call(packet("start", q)) != nil {
		return "paused"
	}
	q.IDs = nil
	q.Done = 0
	for recv != nil {
		cur, ok := recv.Next()
		if !ok {
			break
		}
		if ctx.Err() != nil {
			return "paused"
		}
		q.Cursor = cur
		// A UI pause cancels the local writer, not the duplex connection.
		// Let the current bounded request finish and discard its reply.
		answer, err := c.w.Call(c.ctx, packet("read", q))
		if err != nil || ctx.Err() != nil {
			return "paused"
		}
		var digest string
		if answer.Op != "block" || json.Unmarshal(answer.Data, &digest) != nil || len(digest) != 64 || sha256Hex(answer.Block) != digest {
			return "failed"
		}
		if err := recv.Write(ctx, cur, answer.Block, digest); err != nil {
			return "paused"
		}
		e.mu.Lock()
		j.Done, _ = recv.Progress()
		e.mu.Unlock()
	}
	q.Cursor = batch.Cursor{}
	if ctx.Err() != nil || c.call(packet("verify", q)) != nil {
		return "paused"
	}
	e.mu.Lock()
	ready := c.owns(j) && j.after == ""
	e.mu.Unlock()
	if !ready || ctx.Err() != nil {
		return "paused"
	}
	if recv != nil && recv.Finish(ctx) != nil {
		return "failed"
	}
	if j.Kind == "sync" && e.store.baseline(c.pin, j.Dest, j.manifest(), j.Choices) != nil {
		return "failed"
	}
	if j.Kind == "task" {
		r, err := porting.PreviewLAN(ctx, filepath.Join(j.Spool, bundleName))
		if err != nil || r.Name != j.Label {
			return "failed"
		}
		return "review"
	}
	return "done"
}

func (e *Exchange) pause(j *job) error {
	if j.cancel != nil {
		j.after = "paused"
		j.cancel()
		return nil
	}
	j.State = "paused"
	return e.save(j, true)
}

func (e *Exchange) Action(id, action string) error {
	e.mu.Lock()
	j, c := e.jobs[id], e.current
	if e.closed || j == nil || expired(j) {
		e.mu.Unlock()
		return errExchange
	}
	live := c != nil && c.owns(j)
	notify := ""
	switch action {
	case "resume":
		if !live || j.Kind == "text" || j.State != "paused" || j.cancel != nil {
			e.mu.Unlock()
			return errExchange
		}
		if j.Incoming {
			err := c.startReceive(j, true)
			e.mu.Unlock()
			return err
		}
		e.mu.Unlock()
		return c.resumeSource(j)
	case "pause":
		if !live || j.State != "running" || j.Kind == "text" {
			e.mu.Unlock()
			return errExchange
		}
		if !j.Incoming {
			j.localPause = true
		}
		if err := e.pause(j); err != nil {
			e.mu.Unlock()
			return err
		}
		notify = "paused"
	case "cancel", "reject":
		notify = "cancelled"
		if action == "reject" {
			if !j.Incoming || j.State != "pending" && j.State != "review" {
				e.mu.Unlock()
				return errExchange
			}
			notify = "rejected"
		}
		if j.State == "review" {
			live = false
		}
		e.end(j, notify)
	default:
		e.mu.Unlock()
		return errExchange
	}
	err := e.fault
	e.mu.Unlock()
	if live {
		_ = c.call(packet(notify, id))
	}
	return err
}

func (c *Connection) resumeSource(j *job) error {
	if err := c.begin(j.Kind, false); err != nil {
		return err
	}
	defer c.finish()
	e := c.e
	e.mu.Lock()
	if !c.owns(j) || j.State != "paused" || j.Incoming {
		e.mu.Unlock()
		return errExchange
	}
	if j.src != nil {
		j.State = "pending"
		j.localPause = false
		err := e.save(j, true)
		e.mu.Unlock()
		return err
	}
	m := j.manifest()
	paths := j.Sources
	e.mu.Unlock()
	var src *batch.Source
	var err error
	if j.Kind == "sync" && len(paths) == 1 {
		src, err = batch.SyncSource(c.ctx, paths[0], &m)
	} else {
		src, err = batch.Restore(c.ctx, paths, m)
	}
	e.mu.Lock()
	if err != nil {
		if c.owns(j) {
			e.end(j, "failed")
		}
		e.mu.Unlock()
		return errExchange
	}
	if !c.owns(j) || j.State != "paused" {
		e.mu.Unlock()
		src.Close()
		return errExchange
	}
	j.src = src
	j.digest = m.Digest()
	j.State = "pending"
	j.localPause = false
	o := j.offer()
	e.mu.Unlock()
	if c.call(packet("offer", o)) != nil {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.jobs[j.ID] == j {
			j.src.Close()
			j.src = nil
			j.State = "paused"
		}
		return errExchange
	}
	return nil
}
