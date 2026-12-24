package storage

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const queueGroupSchema = `CREATE TABLE IF NOT EXISTS queue_groups (
	id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE CHECK(length(name)>0), created_at INTEGER NOT NULL DEFAULT(unixepoch())
);
CREATE TABLE IF NOT EXISTS queue_group_members (
	task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
	group_id TEXT NOT NULL REFERENCES queue_groups(id) ON DELETE CASCADE,
	position INTEGER NOT NULL CHECK(position>=0)
);
CREATE INDEX IF NOT EXISTS queue_group_order ON queue_group_members(group_id,position);`

type QueueGroup struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

func validQueueGroupName(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && utf8.RuneCountInString(name) <= 80
}

func (s *Store) QueueGroups() ([]QueueGroup, error) {
	rows, err := s.db.Query(`SELECT id,name FROM queue_groups ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []QueueGroup{}
	byID := map[string]int{}
	for rows.Next() {
		var g QueueGroup
		if err := rows.Scan(&g.ID, &g.Name); err != nil {
			return nil, err
		}
		g.Members = []string{}
		byID[g.ID] = len(groups)
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	members, err := s.db.Query(`SELECT group_id,task_id FROM queue_group_members ORDER BY group_id,position,task_id`)
	if err != nil {
		return nil, err
	}
	defer members.Close()
	for members.Next() {
		var groupID, taskID string
		if err := members.Scan(&groupID, &taskID); err != nil {
			return nil, err
		}
		if i, ok := byID[groupID]; ok {
			groups[i].Members = append(groups[i].Members, taskID)
		}
	}
	return groups, members.Err()
}

func (s *Store) CreateQueueGroup(name string) (QueueGroup, error) {
	name = strings.TrimSpace(name)
	if !validQueueGroupName(name) {
		return QueueGroup{}, errors.New("分组名称须为 1 到 80 个字符")
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return QueueGroup{}, err
	}
	g := QueueGroup{ID: hex.EncodeToString(raw[:]), Name: name, Members: []string{}}
	_, err := s.db.Exec(`INSERT INTO queue_groups(id,name) VALUES(?,?)`, g.ID, g.Name)
	if err != nil {
		return QueueGroup{}, fmt.Errorf("无法创建分组：%w", err)
	}
	return g, nil
}

func (s *Store) RenameQueueGroup(id, name string) error {
	name = strings.TrimSpace(name)
	if !validQueueGroupName(name) {
		return errors.New("分组名称须为 1 到 80 个字符")
	}
	result, err := s.db.Exec(`UPDATE queue_groups SET name=? WHERE id=?`, name, id)
	if err != nil {
		return fmt.Errorf("无法重命名分组：%w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("找不到该分组")
	}
	return nil
}

func (s *Store) DeleteQueueGroup(id string) error {
	result, err := s.db.Exec(`DELETE FROM queue_groups WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return errors.New("找不到该分组")
	}
	return err
}

// SetQueueGroupMembers moves add IDs into the group, then removes requested IDs.
// All IDs are validated before any write, so a bad batch is rolled back intact.
func (s *Store) SetQueueGroupMembers(groupID string, add, remove []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err = tx.QueryRow(`SELECT 1 FROM queue_groups WHERE id=?`, groupID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("找不到该分组")
		}
		return err
	}
	seen := map[string]bool{}
	for _, ids := range [][]string{add, remove} {
		for _, id := range ids {
			if id == "" || seen[id] {
				return errors.New("无效或重复的任务")
			}
			seen[id] = true
			if err = tx.QueryRow(`SELECT 1 FROM tasks WHERE id=?`, id).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
				return errors.New("分组包含不存在的任务")
			} else if err != nil {
				return err
			}
		}
	}
	var position int
	if err = tx.QueryRow(`SELECT COALESCE(MAX(position)+1,0) FROM queue_group_members WHERE group_id=?`, groupID).Scan(&position); err != nil {
		return err
	}
	for _, id := range add {
		if _, err = tx.Exec(`DELETE FROM queue_group_members WHERE task_id=?`, id); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO queue_group_members(task_id,group_id,position) VALUES(?,?,?)`, id, groupID, position); err != nil {
			return err
		}
		position++
	}
	for _, id := range remove {
		if _, err = tx.Exec(`DELETE FROM queue_group_members WHERE task_id=? AND group_id=?`, id, groupID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) MoveQueueGroupMember(groupID, taskID, before string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT task_id FROM queue_group_members WHERE group_id=? ORDER BY position,task_id`, groupID)
	if err != nil {
		return err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	from, to := -1, len(ids)
	for i, id := range ids {
		if id == taskID {
			from = i
		}
		if before == id {
			to = i
		}
	}
	if from < 0 || (before != "" && to == len(ids)) {
		return errors.New("找不到分组成员")
	}
	if before == taskID {
		return tx.Commit()
	}
	ids = append(ids[:from], ids[from+1:]...)
	to = len(ids)
	if before != "" {
		for i, id := range ids {
			if id == before {
				to = i
				break
			}
		}
	}
	ids = append(ids, "")
	copy(ids[to+1:], ids[to:])
	ids[to] = taskID
	for i, id := range ids {
		if _, err := tx.Exec(`UPDATE queue_group_members SET position=? WHERE group_id=? AND task_id=?`, i, groupID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
