package storage

import (
	"database/sql"
	"time"
)

// Settings absent in v2 databases use the manager's defaults.
func (s *Store) SchedulerSettings() (concurrency int, directory string, err error) {
	err = s.db.QueryRow(`SELECT COALESCE((SELECT value FROM settings WHERE key='concurrency'),0),
		COALESCE((SELECT value FROM settings WHERE key='directory'),'')`).Scan(&concurrency, &directory)
	return
}

func (s *Store) SetConcurrency(n int) error {
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES('concurrency',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, n)
	return err
}

func (s *Store) SetDirectory(path string) error {
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES('directory',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, path)
	return err
}

type Event struct {
	At      int64  `json:"at"`
	Message string `json:"message"`
}

// Only manager-provided labels go in history. Never store raw errors, URLs,
// paths, or user inputs in the event stream.
func appendEvent(tx *sql.Tx, id, message string) error {
	if message == "" {
		return nil
	}
	if _, err := tx.Exec(`INSERT INTO task_events(task_id,at,message) VALUES(?,?,?)`, id, time.Now().UnixMilli(), message); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM task_events WHERE task_id=? AND seq <= (
		SELECT seq FROM task_events WHERE task_id=? ORDER BY seq DESC LIMIT 1 OFFSET 100)`, id, id)
	return err
}

func (s *Store) LogEvent(id, message string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := appendEvent(tx, id, message); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Events(id string) ([]Event, error) {
	rows, err := s.db.Query(`SELECT at,message FROM task_events WHERE task_id=? ORDER BY seq`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var ev Event
		if err := rows.Scan(&ev.At, &ev.Message); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
