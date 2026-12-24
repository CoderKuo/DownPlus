package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
)

// RebasePortable runs before the task scheduler is opened. Only paths within
// the previous portable data tree travel with it. Leave unrelated user-chosen
// paths, block hashes, credentials and other serialized fields untouched.
func (s *Store) RebasePortable(root string) error {
	invalid := errors.New("便携数据目录记录无效")
	if !filepath.IsAbs(root) || root != filepath.Clean(root) || filepath.Dir(root) == root {
		return invalid
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var old string
	err = tx.QueryRow(`SELECT value FROM settings WHERE key='portableRoot'`).Scan(&old)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err = tx.Exec(`INSERT INTO settings(key,value) VALUES('portableRoot',?)`, root); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	if old == root {
		return nil
	}
	if !filepath.IsAbs(old) || filepath.Clean(old) != old || filepath.Base(old) != filepath.Base(root) || filepath.Dir(old) == old {
		return invalid
	}
	rebase := func(path string) string {
		rel, err := filepath.Rel(old, path)
		if err != nil || !filepath.IsLocal(rel) {
			return path
		}
		return filepath.Join(root, rel)
	}
	var directory string
	err = tx.QueryRow(`SELECT value FROM settings WHERE key='directory'`).Scan(&directory)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if moved := rebase(directory); moved != directory {
		if _, err := tx.Exec(`UPDATE settings SET value=? WHERE key='directory'`, moved); err != nil {
			return err
		}
	}
	type change struct{ id, dir, part string }
	var changes []change
	rows, err := tx.Query(`SELECT id,state,checkpoint FROM tasks`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var state, checkpoint []byte
		if err := rows.Scan(&id, &state, &checkpoint); err != nil {
			return err
		}
		var t struct{ Directory string }
		var cp struct{ PartialPath string }
		if json.Unmarshal(state, &t) != nil || json.Unmarshal(checkpoint, &cp) != nil {
			return invalid
		}
		dir, part := rebase(t.Directory), rebase(cp.PartialPath)
		if dir != t.Directory || part != cp.PartialPath {
			changes = append(changes, change{id, dir, part})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, v := range changes {
		if _, err := tx.Exec(`UPDATE tasks SET state=json_set(state,'$.directory',?),checkpoint=json_set(checkpoint,'$.PartialPath',?) WHERE id=?`, v.dir, v.part, v.id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE settings SET value=? WHERE key='portableRoot'`, root); err != nil {
		return err
	}
	return tx.Commit()
}
