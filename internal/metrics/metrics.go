// Package metrics records progress observed by one desktop profile. It is not
// a network counter: the scheduler exposes task snapshots, not wire bytes.
package metrics

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"sync"
	"time"

	"downplus/internal/task"
)

// Keep sums, not daily percentages or rounded averages: a range must be
// weighted by its actual observations and outcomes, not by calendar days.
type counters struct {
	bytes, samples, peak, successes, failures int64
	speedSum                                  float64
}

type Summary struct {
	Bytes       int64    `json:"bytes"`
	Average     *float64 `json:"average"`
	Peak        *int64   `json:"peak"`
	SuccessRate *float64 `json:"successRate"`
	Successes   int64    `json:"successes"`
	Failures    int64    `json:"failures"`
}

func (c counters) summary() Summary {
	s := Summary{Bytes: c.bytes, Successes: c.successes, Failures: c.failures}
	if c.samples > 0 {
		s.Average = new(c.speedSum / float64(c.samples))
		s.Peak = &c.peak
	}
	if outcomes := c.successes + c.failures; outcomes > 0 {
		s.SuccessRate = new(float64(c.successes) / float64(outcomes))
	}
	return s
}

type Day struct {
	Date string `json:"date"`
	Summary
}

type Report struct {
	Started    string  `json:"started"`
	Updated    string  `json:"updated"`
	From       string  `json:"from"`
	To         string  `json:"to"`
	Days       []Day   `json:"days"`
	Total      Summary `json:"total"`
	SaveFailed bool    `json:"saveFailed"`
}

// A progress rollback often reflects a checkpoint lagging behind live bytes.
// Persist the high-water mark together with the corresponding daily counters.
// A real Restart creates a new task ID in core.
type watermark struct {
	high              int64
	succeeded, failed bool
}

type cursor struct {
	watermark
	revision int64
	trashed  bool
}

type rate struct {
	at  time.Time
	bps int64
}

type key = [sha256.Size]byte

type Tracker struct {
	mu                 sync.Mutex
	db                 *sql.DB
	started            string
	baseline           int64
	sequence           int64
	days               map[string]counters
	tasks              map[key]cursor
	rates              map[key]rate
	pending            batch
	saveFailed, closed bool
	closeOnce          sync.Once
	closeErr           error
	stop, done         chan struct{}
}

var errUnavailable = errors.New("下载统计不可用")

// Observe only touches memory. The manager's event goroutine must never wait
// for a database transaction, the UI, or a queue that might drop a transition.
func (m *Tracker) Observe(now time.Time, sequence int64, tasks []task.Task, removed []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || sequence <= m.sequence {
		return
	}
	m.sequence = sequence
	for _, id := range removed {
		k := sha256.Sum256([]byte(id))
		delete(m.tasks, k)
		delete(m.rates, k)
		m.pending.marks[k] = watermark{}
	}
	date := now.Format(time.DateOnly)
	d := m.days[date]
	sample := false
	for i := range tasks {
		t := &tasks[i]
		if t.ID == "" {
			continue
		}
		k := sha256.Sum256([]byte(t.ID))
		prev, known := m.tasks[k]
		if known && t.Revision > 0 && t.Revision <= prev.revision {
			continue
		}
		// A migration can add a paused task with verified blocks. Those
		// blocks and previously unseen older tasks are inventory too.
		record := &d
		if !known && (t.Status == task.Paused || t.CreatedAt > 0 && t.CreatedAt < m.baseline) ||
			t.Trashed || prev.trashed || prev.succeeded {
			record = nil
		}
		next := advance(prev, t, record)
		m.tasks[k] = next
		if next.watermark != prev.watermark {
			m.pending.marks[k] = next.watermark
		}
		delete(m.rates, k)
		if record != nil && t.Status == task.Downloading && t.Speed > 0 {
			m.rates[k] = rate{now, t.Speed}
			sample = true
		}
	}
	// One aggregate observation per delta with a fresh positive speed.
	// Do not carry stale, pre-midnight, paused or removed rates forward.
	if sample {
		var sum int64
		for k, r := range m.rates {
			if age := now.Sub(r.at); age < 0 || age > time.Second || r.at.Format(time.DateOnly) != date {
				delete(m.rates, k)
				continue
			}
			sum += r.bps
		}
		d.samples++
		d.speedSum += float64(sum)
		d.peak = max(d.peak, sum)
	}
	if d != m.days[date] {
		m.days[date] = d
		m.pending.days[date] = d
	}
}

// A nil counter establishes inventory without reconstructing any history.
func advance(prev cursor, t *task.Task, d *counters) cursor {
	next := cursor{watermark: prev.watermark, revision: t.Revision, trashed: t.Trashed}
	next.high = max(prev.high, t.Downloaded)
	if d != nil {
		d.bytes += next.high - prev.high
	}
	switch {
	case t.Status == task.Completed || t.Status == task.Seeding:
		if d != nil {
			d.successes++
		}
		next.succeeded = true
	case t.Status == task.Failed:
		if d != nil && !prev.failed {
			d.failures++
		}
		next.failed = true
	case t.Status == task.Queued || t.Status == task.Connecting || t.Status == task.Downloading || t.Status == task.Verifying:
		// A new attempt is observable. Editing, trashing or restoring a
		// failed record alone must not arm another failure.
		next.failed = false
	}
	return next
}

// Report returns only observed days. A missing date is not a measured zero.
func (m *Tracker) Report(now time.Time, days int) (Report, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || days < 1 || days > 90 {
		return Report{}, errUnavailable
	}
	out := Report{Started: m.started, Updated: now.Format(time.DateTime), SaveFailed: m.saveFailed,
		From: now.AddDate(0, 0, 1-days).Format(time.DateOnly), To: now.Format(time.DateOnly), Days: []Day{}}
	var total counters
	for i := 0; i < days; i++ {
		date := now.AddDate(0, 0, -i).Format(time.DateOnly)
		c, found := m.days[date]
		if !found {
			continue
		}
		out.Days = append(out.Days, Day{date, c.summary()})
		total.bytes += c.bytes
		total.speedSum += c.speedSum
		total.samples += c.samples
		total.peak = max(total.peak, c.peak)
		total.successes += c.successes
		total.failures += c.failures
	}
	out.Total = total.summary()
	return out, nil
}
