package lan

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"downplus/internal/lan/batch"
)

// Only locally selected paused tasks may enter the migration exporter. Its
// guarded snapshot is the source, not an arbitrary file with a .dppart suffix.
func (c *Connection) SendTask(taskID string) error {
	if taskID == "" || c.e.migration == nil || c.begin("task", false) != nil {
		return errExchange
	}
	defer c.finish()
	dir, err := os.MkdirTemp(c.e.profile, "lan-package-")
	if err != nil {
		return errExchange
	}
	file := filepath.Join(dir, bundleName)
	report, err := c.e.migration.ExportLANMigration(c.ctx, taskID, file)
	if err != nil || report.Skipped != 0 || report.Blocks < 1 || c.send("task", []string{file}, false, report.Name, dir) != nil {
		c.e.dropSpool(dir)
		return errExchange
	}
	return nil
}

// One local import at a time. Register it under lifecycle, but never hold
// that lock across package verification or the download manager's file I/O.
type taskImport struct {
	pin    string
	cancel context.CancelFunc
	done   chan struct{}
}

// Import is a separate local action after transport and full DPPART preview.
// It may occur offline, but never after a grant change, expiry or revocation.
func (e *Exchange) ImportTask(id string) error {
	e.lifecycle.Lock()
	e.mu.Lock()
	j := e.jobs[id]
	if e.closed || e.importing != nil || e.migration == nil || j == nil || j.Kind != "task" || j.State != "review" || !j.Incoming || j.cancel != nil || expired(j) || !e.authorized(j) || !e.ownsSpool(j.Spool) {
		e.mu.Unlock()
		e.lifecycle.Unlock()
		return errExchange
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.UnixMilli(j.ExpiresAt))
	j.cancel = cancel
	work := &taskImport{pin: j.Fingerprint, cancel: cancel, done: make(chan struct{})}
	e.importing = work
	e.mu.Unlock()
	e.lifecycle.Unlock()
	defer close(work.done)
	defer cancel()
	// Recheck the received envelope as well as the internal BLAKE3 block
	// records and the name bound to the local confirmation.
	entry, err := batch.Inspect(ctx, j.Spool, bundleName)
	if err == nil && entry.SHA256 == j.Entries[0].SHA256 && entry.Size == j.Entries[0].Size && (j.destination == nil || sameDirectory(j.Dest, j.destination)) {
		_, err = e.migration.ImportLANMigration(ctx, filepath.Join(j.Spool, bundleName), j.Dest, j.Label)
	} else {
		err = errExchange
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.importing = nil
	j.cancel = nil
	if err != nil {
		if j.after != "" {
			e.end(j, j.after)
		}
		return errExchange
	}
	e.end(j, "done")
	return e.fault
}
