package storage

import (
	"database/sql"
	"path/filepath"
	"testing"

	"downplus/internal/task"
)

func TestCheckpointAtomicity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	x := task.Task{ID: "one", Downloaded: 100, Total: 123, Speed: 2048, Connections: 2, Segmented: true, Checkpoint: task.Checkpoint{Resource: task.Resource{ETag: `"old"`}}}
	b := task.Block{Index: 0, Length: 100, Hash: [32]byte{1, 2, 3}}
	if err := s.Save(x, b); err != nil {
		t.Fatal(err)
	}
	x.Downloaded = 123
	x.Checkpoint.Resource.ETag = `"new"`
	if err := s.Save(x, task.Block{Length: 123}, task.Block{Length: 0}); err == nil {
		t.Fatal("invalid checkpoint committed")
	}
	rows, err := s.Load()
	if err != nil || len(rows) != 1 || rows[0].Downloaded != 100 || rows[0].Checkpoint.Resource.ETag != `"old"` {
		t.Fatal(rows, err)
	}
	if rows[0].Speed != 0 || rows[0].Connections != 0 || !rows[0].Segmented {
		t.Fatal("unexpected persisted transfer state", rows[0])
	}
	blocks, err := s.Blocks(x.ID)
	if err != nil || len(blocks) != 1 || blocks[0] != b {
		t.Fatal(blocks, err)
	}
	if got, err := s.BlockAt(x.ID, 0); err != nil || got != b {
		t.Fatal(got, err)
	}
	if _, err := s.BlockAt(x.ID, 1); err != sql.ErrNoRows {
		t.Fatal("hole returned data", err)
	}
	if err := s.Remove(x.ID); err != nil {
		t.Fatal(err)
	}
	blocks, err = s.Blocks(x.ID)
	if err != nil || len(blocks) > 0 {
		t.Fatal(blocks, err)
	}
}

func TestInsertBatchRollsBackAndPreservesExistingRows(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "batch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := task.Task{ID: "old", Downloaded: 10, Checkpoint: task.Checkpoint{Sparse: true}}
	block := task.Block{Length: 10, Hash: [32]byte{1}}
	if err := s.Save(old, block); err != nil {
		t.Fatal(err)
	}
	if err := s.InsertBatch([]task.Task{{ID: "new"}, {ID: old.ID}}); err == nil {
		t.Fatal("replaced existing task")
	}
	rows, err := s.Load()
	if err != nil || len(rows) != 1 || rows[0].ID != old.ID || rows[0].Downloaded != old.Downloaded || !rows[0].Checkpoint.Sparse {
		t.Fatal(rows, err)
	}
	blocks, err := s.Blocks(old.ID)
	if err != nil || len(blocks) != 1 || blocks[0] != block {
		t.Fatal(blocks, err)
	}
}

func TestV2SettingsAndTaskCompatibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v2.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE tasks (id TEXT PRIMARY KEY, created_at INTEGER NOT NULL, state TEXT NOT NULL, checkpoint TEXT NOT NULL);
	CREATE TABLE blocks (task_id TEXT NOT NULL, idx INTEGER NOT NULL, size INTEGER NOT NULL, digest BLOB NOT NULL, PRIMARY KEY(task_id,idx)) WITHOUT ROWID;
	INSERT INTO tasks VALUES ('old',1,'{"id":"old","status":"paused","downloaded":50}','{"Interrupted":true}');
	INSERT INTO blocks VALUES ('old',0,50,zeroblob(32));
	PRAGMA user_version=2;`)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if bps, err := s.GlobalSpeedLimit(); err != nil || bps != 0 {
		t.Fatal(bps, err)
	}
	if err := s.SetGlobalSpeedLimit(10 << 30); err != nil {
		t.Fatal(err)
	}
	if err := s.SetGlobalSpeedLimit(10); err == nil {
		t.Fatal("persisted invalid speed")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != 2 {
		t.Fatal(v, err)
	}
	if bps, err := s.GlobalSpeedLimit(); err != nil || bps != 10<<30 {
		t.Fatal(bps, err)
	}
	rows, err := s.Load()
	if err != nil || len(rows) != 1 || rows[0].Downloaded != 50 || !rows[0].Checkpoint.Interrupted || rows[0].SpeedLimit != 0 || rows[0].MaxConnections != 0 {
		t.Fatal(rows, err)
	}
	blocks, err := s.Blocks("old")
	if err != nil || len(blocks) != 1 || blocks[0].Length != 50 {
		t.Fatal(blocks, err)
	}
}

func TestSealedMediaRemovesObsoleteBlocksAtomically(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "media.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	x := task.Task{ID: "movie", Total: task.BlockSize * 2, Checkpoint: task.Checkpoint{Media: "cached"}}
	if err := s.Save(x, task.Block{Length: task.BlockSize}, task.Block{Index: 1, Length: task.BlockSize}); err != nil {
		t.Fatal(err)
	}
	x.Total, x.Checkpoint.Sealed = task.BlockSize, true
	if err := s.Save(x, task.Block{Length: 0}); err == nil {
		t.Fatal("expected failed sealing")
	}
	if bs, err := s.Blocks(x.ID); err != nil || len(bs) != 2 {
		t.Fatal(bs, err)
	}
	if err := s.Save(x, task.Block{Length: task.BlockSize, Hash: [32]byte{3}}); err != nil {
		t.Fatal(err)
	}
	if bs, err := s.Blocks(x.ID); err != nil || len(bs) != 1 || bs[0].Hash[0] != 3 {
		t.Fatal(bs, err)
	}
	x.Total = 17
	if err := s.Save(x, task.Block{Length: 17}); err != nil {
		t.Fatal(err)
	}
	if bs, err := s.Blocks(x.ID); err != nil || len(bs) != 1 || bs[0].Length != 17 {
		t.Fatal(bs, err)
	}
	x.Total = 0
	if err := s.Save(x); err != nil {
		t.Fatal(err)
	}
	if bs, err := s.Blocks(x.ID); err != nil || len(bs) != 0 {
		t.Fatal(bs, err)
	}
}

func TestEventRetentionAndCascade(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	x := task.Task{ID: "event"}
	if err := s.SaveWithEvent(x, "old"); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if err := s.LogEvent(x.ID, "progress"); err != nil {
			t.Fatal(err)
		}
	}
	events, err := s.Events(x.ID)
	if err != nil || len(events) != 100 || events[0].Message != "progress" || events[0].At <= 0 {
		t.Fatal(events, err)
	}
	if err := s.Remove(x.ID); err != nil {
		t.Fatal(err)
	}
	if events, err = s.Events(x.ID); err != nil || len(events) != 0 {
		t.Fatal(events, err)
	}
}
