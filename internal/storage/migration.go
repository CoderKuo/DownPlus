package storage

import "downplus/internal/task"

const watchedKey = "watch:sha256:"

func (s *Store) Watched(digest string) (bool, error) {
	var found bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM settings WHERE key=?)`, watchedKey+digest).Scan(&found)
	return found, err
}

// InsertWatched records only a digest, never a source path or URL. The marker
// must survive task removal, and cannot be committed separately from the tasks:
// a crash between two writes would either lose work or enqueue it twice.
func (s *Store) InsertWatched(digest string, tasks []task.Task) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,1) ON CONFLICT(key) DO NOTHING`, watchedKey+digest)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	for _, t := range tasks {
		if err := writeTask(tx, insertTask, t); err != nil {
			return false, err
		}
		if err := appendEvent(tx, t.ID, "已创建任务"); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// InsertMigration is insert-only even on an ID collision. SaveWithEvent uses
// UPSERT for running tasks, so it is not safe for importing a new checkpoint.
func (s *Store) InsertMigration(t task.Task, blocks []task.Block) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeTask(tx, insertTask, t); err != nil {
		return err
	}
	if err := appendEvent(tx, t.ID, "已创建任务"); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO blocks(task_id,idx,size,digest) VALUES(?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, b := range blocks {
		if _, err := stmt.Exec(t.ID, b.Index, b.Length, b.Hash[:]); err != nil {
			return err
		}
	}
	return tx.Commit()
}
