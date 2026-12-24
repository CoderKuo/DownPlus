package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"downplus/internal/task"
	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

func migrate(db *sql.DB) error {
	if _, err := db.Exec(`PRAGMA busy_timeout=3000; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA foreign_keys=ON;`); err != nil {
		return err
	}
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	if v > 2 {
		return fmt.Errorf("数据库版本 %d 需要更新的 DownPlus", v)
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if v == 1 {
		// Rename before creating foreign keys, so events refer to the v2 table.
		if _, err = tx.Exec(`ALTER TABLE tasks RENAME TO legacy_tasks`); err != nil {
			return err
		}
	}
	// Additive only: older v2 clients can still read tasks and checkpoints.
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value NOT NULL);
	CREATE TABLE IF NOT EXISTS task_events (
		seq INTEGER PRIMARY KEY, task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		at INTEGER NOT NULL, message TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS events_by_task ON task_events(task_id,seq);`); err != nil {
		return err
	}
	if v == 2 {
		if _, err := tx.Exec(queueGroupSchema); err != nil {
			return err
		}
		return tx.Commit()
	}
	_, err = tx.Exec(`CREATE TABLE tasks (
		id TEXT PRIMARY KEY, created_at INTEGER NOT NULL, state TEXT NOT NULL, checkpoint TEXT NOT NULL
	);
	CREATE TABLE blocks (
		task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
		idx INTEGER NOT NULL CHECK(idx>=0), size INTEGER NOT NULL CHECK(size>0 AND size<=4194304),
		digest BLOB NOT NULL CHECK(length(digest)=32), PRIMARY KEY(task_id,idx)
	) WITHOUT ROWID;
	PRAGMA user_version=2;`)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(queueGroupSchema); err != nil {
		return err
	}
	if v == 1 {
		_, err = tx.Exec(`INSERT INTO tasks SELECT id,created_at,
		 json_object('id',id,'createdAt',created_at,'url',url,'name',name,'directory',directory,
		 'policy','smart','expectedSHA256',expected_sha256,'revision',revision,'status',status,
		 'error',error,'downloaded',downloaded,'total',total,'sha256',sha256), '{}' FROM legacy_tasks`)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) GlobalSpeedLimit() (int64, error) {
	var bps int64
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key='globalSpeedLimit'`).Scan(&bps)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !task.ValidSpeedLimit(bps) {
		return 0, task.ErrInvalidSpeedLimit
	}
	return bps, nil
}

func (s *Store) SetGlobalSpeedLimit(bps int64) error {
	if !task.ValidSpeedLimit(bps) {
		return task.ErrInvalidSpeedLimit
	}
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES('globalSpeedLimit',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, bps)
	return err
}

const insertTask = `INSERT INTO tasks(id,created_at,state,checkpoint) VALUES(?,?,?,?)`
const upsertTask = insertTask + ` ON CONFLICT(id) DO UPDATE SET state=excluded.state,checkpoint=excluded.checkpoint`

func writeTask(tx *sql.Tx, query string, t task.Task) error {
	t.Speed = 0
	t.UploadSpeed = 0
	t.Connections = 0
	state, err := json.Marshal(t)
	if err != nil {
		return err
	}
	cp, err := json.Marshal(t.Checkpoint)
	if err != nil {
		return err
	}
	_, err = tx.Exec(query, t.ID, t.CreatedAt, string(state), string(cp))
	return err
}

// InsertBatch never replaces an existing task or its checkpoints on an ID collision.
func (s *Store) InsertBatch(tasks []task.Task) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range tasks {
		if err := writeTask(tx, insertTask, t); err != nil {
			return err
		}
		if err := appendEvent(tx, t.ID, "已创建任务"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Save only upserts blocks confirmed by a file sync. State-only updates never
// rewrite old digests, including when an address or a resume policy changes.
func (s *Store) Save(t task.Task, changed ...task.Block) error {
	return s.SaveWithEvent(t, "", changed...)
}

func (s *Store) SaveWithEvent(t task.Task, message string, changed ...task.Block) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeTask(tx, upsertTask, t); err != nil {
		return err
	}
	if err := appendEvent(tx, t.ID, message); err != nil {
		return err
	}
	if len(changed) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO blocks(task_id,idx,size,digest) VALUES(?,?,?,?) ON CONFLICT(task_id,idx) DO UPDATE SET size=excluded.size,digest=excluded.digest`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, b := range changed {
			if _, err = stmt.Exec(t.ID, b.Index, b.Length, b.Hash[:]); err != nil {
				return err
			}
		}
	}
	// A remuxed output can be shorter than the cached source segments. Drop
	// stale trailing block hashes in the very same transaction as sealing.
	if t.Checkpoint.Media != "" && t.Checkpoint.Sealed && t.Total >= 0 {
		end := t.Total / task.BlockSize
		if t.Total%task.BlockSize != 0 {
			end++
		}
		if _, err := tx.Exec(`DELETE FROM blocks WHERE task_id=? AND idx>=?`, t.ID, end); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// BlockAt uses the composite primary key so that seeking a video never scans
// the entire checkpoint. A hole is sql.ErrNoRows, not a zero-filled block.
func (s *Store) BlockAt(id string, index int64) (task.Block, error) {
	var b task.Block
	var digest []byte
	err := s.db.QueryRow(`SELECT idx,size,digest FROM blocks WHERE task_id=? AND idx=?`, id, index).Scan(&b.Index, &b.Length, &digest)
	if err != nil {
		return task.Block{}, err
	}
	if len(digest) != len(b.Hash) || b.Index < 0 || b.Length <= 0 || b.Length > task.BlockSize {
		return task.Block{}, errors.New("分块记录损坏，已保留临时文件")
	}
	copy(b.Hash[:], digest)
	return b, nil
}

func (s *Store) Blocks(id string) ([]task.Block, error) {
	return s.BlocksFrom(id, 0, -1)
}

// BlocksFrom uses the composite key even on a sparse, multi-terabyte task.
// A negative limit is reserved for full checkpoint verification and recovery.
func (s *Store) BlocksFrom(id string, first int64, limit int) ([]task.Block, error) {
	rows, err := s.db.Query(`SELECT idx,size,digest FROM blocks WHERE task_id=? AND idx>=? ORDER BY idx LIMIT ?`, id, first, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []task.Block
	for rows.Next() {
		var b task.Block
		var hash []byte
		if err := rows.Scan(&b.Index, &b.Length, &hash); err != nil {
			return nil, err
		}
		if len(hash) != len(b.Hash) {
			return nil, errors.New("分块记录损坏，已保留临时文件")
		}
		copy(b.Hash[:], hash)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) Remove(id string) error {
	_, err := s.db.Exec(`DELETE FROM tasks WHERE id=?`, id)
	return err
}

func (s *Store) Load() ([]task.Task, error) {
	rows, err := s.db.Query(`SELECT state,checkpoint FROM tasks ORDER BY created_at DESC,rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []task.Task
	for rows.Next() {
		var t task.Task
		var state, cp []byte
		if err := rows.Scan(&state, &cp); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(state, &t); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(cp, &t.Checkpoint); err != nil {
			return nil, err
		}
		t.Speed = 0
		t.UploadSpeed = 0
		t.Connections = 0
		out = append(out, t)
	}
	return out, rows.Err()
}
