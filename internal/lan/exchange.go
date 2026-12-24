package lan

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"downplus/internal/lan/batch"
	"downplus/internal/porting"
)

const sessionLifetime = 30 * time.Minute

// Migration is implemented by the existing download manager. Neither task IDs
// nor picker paths are accepted by any remote operation.
type Migration interface {
	ExportLANMigration(context.Context, string, string) (porting.Report, error)
	ImportLANMigration(context.Context, string, string, string) (porting.Report, error)
}

type ExchangeStatus struct {
	Active      bool   `json:"active"`
	NetworkID   string `json:"networkID"`
	Fingerprint string `json:"fingerprint"`
	Address     string `json:"address"`
	Peer        string `json:"peer"`
	ExpiresAt   int64  `json:"expiresAt"`
	QuotaMiB    int64  `json:"quotaMiB"`
	Library     string `json:"library"`
	Items       []Item `json:"items"`
	History     []Item `json:"history"`
}

// Serialise session replacement and trust changes. Never wait on the network,
// a user prompt, or the worker group while holding mu.
type Exchange struct {
	lifecycle sync.Mutex
	mu        sync.Mutex
	store     *Store
	profile   string
	migration Migration
	jobs      map[string]*job
	current   *Connection
	importing *taskImport
	closed    bool
	fault     error
}

// Connection is a session-bound local capability. Retain it across a native
// picker: a selection made for one computer must never be sent to another.
type Connection struct {
	e            *Exchange
	ctx          context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	w            *wire
	pin, network string
	paired       int64
	expires      time.Time
	quota, used  int64
	reserved     map[string]bool
	library      *batch.Source
	pages        map[string]batch.Entry
	pageRoot     string
	preparing    bool
}

func NewExchange(store *Store, profile string, migration Migration) (*Exchange, error) {
	if store == nil || !filepath.IsAbs(profile) {
		return nil, errExchange
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.exchange != nil {
		return nil, errExchange
	}
	e := &Exchange{store: store, profile: filepath.Clean(profile), migration: migration, jobs: make(map[string]*job)}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.recover(); err != nil {
		e.closed = true
		for _, j := range e.jobs {
			if j.timer != nil {
				j.timer.Stop()
			}
		}
		return nil, err
	}
	store.exchange = e
	return e, nil
}

func (e *Exchange) Status() (ExchangeStatus, error) { return e.snapshot() }

func (e *Exchange) Start(id *Identity, network, pin, address string, quotaMiB int64) error {
	link, err := selectedLink(network)
	if err != nil {
		return errExchange
	}
	return e.start(id, link, pin, address, quotaMiB, sessionLifetime)
}

func (e *Exchange) start(id *Identity, link pairLink, pin, address string, quotaMiB int64, ttl time.Duration) error {
	e.lifecycle.Lock()
	defer e.lifecycle.Unlock()
	if quotaMiB < 1 || quotaMiB > 65536 || ttl <= 0 || ttl > sessionLifetime {
		return errExchange
	}
	e.mu.Lock()
	old, closed := e.current, e.closed || e.fault != nil
	e.mu.Unlock()
	if closed || old != nil && old.live() {
		return errExchange
	}
	if old != nil {
		e.shutdown(old)
	}
	d, err := e.store.Lookup(pin)
	if err != nil {
		return errExchange
	}
	expires := time.Now().Add(ttl)
	ctx, cancel := context.WithDeadline(context.Background(), expires)
	c := &Connection{e: e, ctx: ctx, cancel: cancel, pin: pin, network: link.id, paired: d.PairedAt, expires: expires, quota: quotaMiB << 20, reserved: map[string]bool{}, pages: map[string]batch.Entry{}}
	ready := make(chan struct{})
	handler := func(ctx context.Context, r wireRequest) (wireRequest, error) {
		select {
		case <-ready:
			return c.handle(ctx, r)
		case <-ctx.Done():
			return wireRequest{}, errExchange
		}
	}
	if address == "" {
		c.w, err = listenWire(ctx, link, id, e.store, pin, handler)
	} else {
		c.w, err = dialWire(ctx, link, id, e.store, pin, address, handler)
	}
	if err != nil {
		cancel()
		return errExchange
	}
	e.mu.Lock()
	e.current = c
	e.mu.Unlock()
	close(ready)
	go func() {
		<-c.w.Done()
		c.cancel()
		e.lifecycle.Lock()
		defer e.lifecycle.Unlock()
		e.shutdown(c)
	}()
	return nil
}

func (c *Connection) live() bool {
	if c == nil || c.ctx.Err() != nil || !time.Now().Before(c.expires) {
		return false
	}
	select {
	case <-c.w.Done():
		return false
	default:
		return true
	}
}

func (e *Exchange) Active() (*Connection, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.fault != nil || !e.current.live() || e.current.w.Peer() == "" {
		return nil, errExchange
	}
	return e.current, nil
}

func allows(g Grants, kind string, incoming bool) bool {
	switch kind {
	case "files":
		if incoming {
			return g.SendFiles
		}
		return g.ReceiveFiles
	case "sync":
		return g.Sync
	case "text":
		return g.Text
	case "task":
		return g.TaskHandoff
	case "library":
		return incoming || g.ReadLibrary
	}
	return false
}

func (e *Exchange) authorized(j *job) bool {
	d, err := e.store.Lookup(j.Fingerprint)
	return err == nil && d.PairedAt == j.Paired && allows(d.Grants, j.Kind, j.Incoming)
}

// Requires e.mu. Library downloads additionally require an explicit local Pull
// for an entry seen on the current encrypted connection.
func (c *Connection) allowed(kind string, incoming bool) bool {
	if c == nil || !c.live() || c.e.closed || c.e.fault != nil || c.e.current != c || c.w.Peer() == "" {
		return false
	}
	d, err := c.e.store.Lookup(c.pin)
	return err == nil && d.PairedAt == c.paired && allows(d.Grants, kind, incoming)
}

func (c *Connection) owns(j *job) bool {
	return j != nil && j.Fingerprint == c.pin && j.Paired == c.paired && !expired(j) && c.e.jobs[j.ID] == j && c.allowed(j.Kind, j.Incoming)
}

// Work joining the group must be admitted under the same mutex used to detach
// the connection. Cap native hashing/export work at one per session.
func (c *Connection) begin(kind string, incoming bool) error {
	c.e.mu.Lock()
	defer c.e.mu.Unlock()
	if c.preparing || !c.allowed(kind, incoming) {
		return errExchange
	}
	c.preparing = true
	c.wg.Add(1)
	return nil
}
func (c *Connection) finish() {
	c.e.mu.Lock()
	c.preparing = false
	c.e.mu.Unlock()
	c.wg.Done()
}

func (e *Exchange) Stop() {
	e.lifecycle.Lock()
	defer e.lifecycle.Unlock()
	e.stopWork("")
}

// Caller holds lifecycle, so no import or session can start while stopping.
// A local import may be confirmed offline. An explicit stop interrupts it,
// but a dropped connection alone must not undo a local confirmation.
func (e *Exchange) stopWork(pin string) {
	c := e.current
	if c != nil && pin != "" && c.pin != pin {
		c = nil
	}
	if c != nil {
		// An initializing receiver may still be holding mu during disk I/O.
		c.cancel()
	}
	e.mu.Lock()
	work := e.importing
	e.mu.Unlock()
	if work != nil && (pin == "" || work.pin == pin) {
		work.cancel()
		e.shutdown(c)
		<-work.done
		return
	}
	e.shutdown(c)
}

func (e *Exchange) shutdown(c *Connection) {
	if c == nil || e.current != c {
		return
	}
	e.mu.Lock()
	e.current = nil
	c.cancel()
	e.mu.Unlock()
	c.w.Close()
	c.wg.Wait()
	e.mu.Lock()
	defer e.mu.Unlock()
	if c.library != nil {
		c.library.Close()
		c.library = nil
	}
	for _, j := range e.jobs {
		if j.Fingerprint != c.pin || j.State == "review" {
			continue
		}
		if j.Kind == "text" || j.Kind == "library" {
			e.end(j, "expired")
			continue
		}
		if j.src != nil {
			j.src.Close()
			j.src = nil
		}
		j.preview = nil
		j.destination = nil
		j.reader = nil
		if j.Incoming && len(j.Choices) == 0 {
			j.State = "pending"
			j.Folder = ""
			j.Dest = ""
		} else {
			j.State = "paused"
		}
		if err := e.save(j, true); err != nil {
			e.fault = err
		}
	}
}

// A trust change invalidates the old channel before the database mutation. A
// matching pin re-paired later has a new generation and cannot inherit a job.
func (e *Exchange) changeTrust(pin string, mutate func() error) error {
	if !validFingerprint(pin) {
		return errExchange
	}
	e.lifecycle.Lock()
	defer e.lifecycle.Unlock()
	e.stopWork(pin)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return errExchange
	}
	if err := mutate(); err != nil {
		return err
	}
	for _, j := range e.jobs {
		if j.Fingerprint == pin && !e.authorized(j) {
			e.end(j, "cancelled")
		}
	}
	return e.fault
}

func (e *Exchange) Close() {
	e.lifecycle.Lock()
	defer e.lifecycle.Unlock()
	e.stopWork("")
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	for _, j := range e.jobs {
		if j.timer != nil {
			j.timer.Stop()
		}
	}
}
