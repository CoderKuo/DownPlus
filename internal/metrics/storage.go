package metrics

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"maps"
	"path/filepath"
	"time"

	"downplus/internal/task"
	_ "modernc.org/sqlite"
)

// A batch contains absolute values, not increments. Retrying a failed write
// cannot double count. An empty watermark deletes the record.
type batch struct {
	days  map[string]counters
	marks map[key]watermark
}

func emptyBatch() batch {
	return batch{make(map[string]counters), make(map[key]watermark)}
}

const schema = `
PRAGMA busy_timeout=1500;
CREATE TABLE IF NOT EXISTS collection (
  id INTEGER PRIMARY KEY CHECK (id=1), started TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS daily (
  day TEXT PRIMARY KEY, bytes INTEGER NOT NULL, samples INTEGER NOT NULL,
  speed_sum REAL NOT NULL, peak INTEGER NOT NULL, successes INTEGER NOT NULL, failures INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS marks (
  digest BLOB PRIMARY KEY CHECK(length(digest)=32), high INTEGER NOT NULL,
  succeeded INTEGER NOT NULL, failed INTEGER NOT NULL
) WITHOUT ROWID;`

// Open starts a fresh stream sequence. Only the high-water mark and outcome
// guards can survive a restart, never live samples, revisions or active time.
func Open(dir string, now time.Time, sequence int64, tasks []task.Task) (*Tracker, error) {
	if !filepath.IsAbs(dir) {
		return nil, errUnavailable
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "metrics.db"))
	if err != nil {
		return nil, errUnavailable
	}
	db.SetMaxOpenConns(1)
	m := &Tracker{db: db, sequence: sequence, baseline: now.UnixMilli(),
		days: make(map[string]counters), tasks: make(map[key]cursor, len(tasks)),
		rates: make(map[key]rate), pending: emptyBatch(), stop: make(chan struct{}), done: make(chan struct{})}
	if err := m.load(now, tasks); err != nil {
		db.Close()
		return nil, errUnavailable
	}
	go m.run()
	return m, nil
}

func (m *Tracker) load(now time.Time, tasks []task.Task) error {
	if _, err := m.db.Exec(schema); err != nil {
		return err
	}
	if _, err := m.db.Exec(`INSERT OR IGNORE INTO collection VALUES(1, ?)`, now.Format(time.DateTime)); err != nil {
		return err
	}
	if err := m.db.QueryRow(`SELECT started FROM collection WHERE id=1`).Scan(&m.started); err != nil {
		return err
	}
	if _, err := time.Parse(time.DateTime, m.started); err != nil {
		return err
	}
	rows, err := m.db.Query(`SELECT day, bytes, samples, speed_sum, peak, successes, failures FROM daily`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var date string
		var d counters
		if err := rows.Scan(&date, &d.bytes, &d.samples, &d.speedSum, &d.peak, &d.successes, &d.failures); err != nil {
			return err
		}
		if _, err := time.Parse(time.DateOnly, date); err != nil {
			return err
		}
		m.days[date] = d
	}
	if err := rows.Err(); err != nil {
		return err
	}
	marks, err := m.db.Query(`SELECT digest, high, succeeded, failed FROM marks`)
	if err != nil {
		return err
	}
	defer marks.Close()
	stored := make(map[key]watermark)
	for marks.Next() {
		var digest []byte
		var w watermark
		if err := marks.Scan(&digest, &w.high, &w.succeeded, &w.failed); err != nil {
			return err
		}
		if len(digest) != sha256.Size {
			return errUnavailable
		}
		stored[key(digest)] = w
	}
	if err := marks.Err(); err != nil {
		return err
	}
	for i := range tasks {
		t := &tasks[i]
		k := sha256.Sum256([]byte(t.ID))
		prev := stored[k]
		next := advance(cursor{watermark: prev}, t, nil)
		m.tasks[k] = next
		delete(stored, k)
		if next.watermark != prev {
			m.pending.marks[k] = next.watermark
		}
	}
	for k := range stored {
		m.pending.marks[k] = watermark{}
	}
	return nil
}

func (m *Tracker) run() {
	defer close(m.done)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.flush()
		case <-m.stop:
			m.closeErr = errors.Join(m.flush(), m.db.Close())
			return
		}
	}
}

func (m *Tracker) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
		close(m.stop)
		<-m.done
	})
	return m.closeErr
}

func (m *Tracker) flush() error {
	m.mu.Lock()
	b := m.pending
	if len(b.days) == 0 && len(b.marks) == 0 {
		m.mu.Unlock()
		return nil
	}
	m.pending = emptyBatch()
	m.mu.Unlock()

	err := m.save(b)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saveFailed = err != nil
	if err != nil {
		// Observations made during the transaction take precedence.
		maps.Copy(b.days, m.pending.days)
		maps.Copy(b.marks, m.pending.marks)
		m.pending = b
		return errors.New("无法保存下载统计")
	}
	return nil
}

func (m *Tracker) save(b batch) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for date, d := range b.days {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO daily VALUES(?,?,?,?,?,?,?)`, date, d.bytes, d.samples, d.speedSum, d.peak, d.successes, d.failures); err != nil {
			return err
		}
	}
	for k, w := range b.marks {
		if w == (watermark{}) {
			_, err = tx.Exec(`DELETE FROM marks WHERE digest=?`, k[:])
		} else {
			_, err = tx.Exec(`INSERT OR REPLACE INTO marks VALUES(?,?,?,?)`, k[:], w.high, w.succeeded, w.failed)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
