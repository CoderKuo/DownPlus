package engine

import (
	"sync/atomic"

	"downplus/internal/task"
)

// TransferControl belongs to one attempt. The scheduler never takes the
// coordinator's lock: progress callbacks already run in the other direction.
type TransferControl struct {
	maximum  atomic.Int32
	seek     atomic.Int64
	changed  chan struct{}
	snapshot atomic.Pointer[TransferStats]
}

type TransferStats struct {
	Target    int    `json:"target"`
	Ceiling   int    `json:"ceiling"`
	Mode      string `json:"mode"`
	Decision  string `json:"decision"`
	Mirrors   int    `json:"mirrors"`
	Replaced  int    `json:"replaced"`
	Synced    int64  `json:"synced"`
	Cells     string `json:"cells,omitempty"`
	CellBytes int64  `json:"cellBytes,omitempty"`
}

func NewTransferControl(n int) *TransferControl {
	c := &TransferControl{changed: make(chan struct{}, 1)}
	c.seek.Store(-1)
	c.maximum.Store(int32(n))
	return c
}
func (c *TransferControl) signal() {
	select {
	case c.changed <- struct{}{}:
	default:
	}
}
func (c *TransferControl) SetMaximum(n int) {
	if c != nil && n >= 0 && n <= task.MaxHTTPConnections && c.maximum.Swap(int32(n)) != int32(n) {
		c.signal()
	}
}
func (c *TransferControl) Maximum() int { return int(c.maximum.Load()) }
func (c *TransferControl) Changed() <-chan struct{} {
	if c == nil {
		return nil
	}
	return c.changed
}
func (c *TransferControl) Prioritize(offset int64) {
	if c != nil && offset >= 0 {
		c.seek.Store(offset)
		c.signal()
	}
}
func (c *TransferControl) TakePriority() int64 {
	if c == nil {
		return -1
	}
	return c.seek.Swap(-1)
}
func (c *TransferControl) Store(stats TransferStats) {
	if c != nil {
		c.snapshot.Store(&stats)
	}
}
func (c *TransferControl) Stats() TransferStats {
	if c != nil {
		if p := c.snapshot.Load(); p != nil {
			return *p
		}
	}
	return TransferStats{}
}
