package core

import (
	"encoding/hex"
	"errors"
	"os"
	"strings"

	"downplus/internal/task"
)

func (m *Manager) Watched(digest string) (bool, error) {
	return m.store.Watched(digest)
}

// CommitWatched is a non-scheduling import. An empty list deliberately records
// an ignored file. Neither case grants plugin access or starts a transfer.
func (m *Manager) CommitWatched(digest string, inputs []task.Input) (int, error) {
	if b, err := hex.DecodeString(digest); err != nil || len(b) != 32 || len(inputs) > 100 {
		return 0, errors.New("文件夹导入清单无效")
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return 0, closing
	}
	directory := m.directory
	m.mu.Unlock()

	tasks := make([]task.Task, 0, len(inputs))
	checked := make(map[string]bool)
	for _, input := range inputs {
		in := task.Input{URL: input.URL, Directory: input.Directory, UploadLimit: input.UploadLimit, StartPaused: true,
			Priority: input.Priority, MaxConnections: input.MaxConnections, SpeedLimit: input.SpeedLimit}
		if in.Directory == "" {
			in.Directory = directory
		}
		t, err := task.New(in)
		if err != nil {
			return 0, err
		}
		if !checked[t.Directory] {
			if t.Directory == directory && os.MkdirAll(t.Directory, 0700) != nil {
				return 0, errors.New("无法创建默认下载目录")
			}
			if st, err := os.Stat(t.Directory); err != nil || !st.IsDir() {
				return 0, errors.New("请选择有效的下载目录")
			}
			checked[t.Directory] = true
		}
		t.Status = task.Paused
		tasks = append(tasks, t)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return 0, closing
	}
	reserved, seen := map[string]bool{}, map[string]bool{}
	for _, item := range m.items {
		reserved[strings.ToLower(item.task.Path())] = true
		reserved[strings.ToLower(item.task.Partial())] = true
		seen[batchURLKey(item.task.URL)] = true
	}
	unique := tasks[:0]
	suffix := make(map[string]int)
	for _, t := range tasks {
		key := batchURLKey(t.URL)
		if seen[key] {
			continue
		}
		seen[key] = true
		if err := reserveName(&t, reserved, suffix); err != nil {
			return 0, err
		}
		unique = append(unique, t)
	}
	inserted, err := m.store.InsertWatched(strings.ToLower(digest), unique)
	if err != nil {
		return 0, databaseError
	}
	if !inserted {
		return 0, nil
	}
	for _, t := range unique {
		m.items[t.ID] = &entry{task: t}
		m.changed(t.ID, true)
	}
	return len(unique), nil
}
