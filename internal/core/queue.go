package core

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"downplus/internal/task"
)

const maxConcurrency = 32

var inTrash = errors.New("请先从回收站恢复任务")

func (m *Manager) SetConcurrency(n int) error {
	if n < 1 || n > maxConcurrency {
		return errors.New("同时下载任务数应为 1 到 32")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	if err := m.store.SetConcurrency(n); err != nil {
		return errors.New("无法保存并发设置")
	}
	m.concurrency = n
	m.settingsDirty = true
	m.wakeEvents()
	// A lower cap throttles new starts without interrupting existing writers.
	m.schedule()
	return nil
}

func (m *Manager) SetDirectory(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("请选择有效的下载目录")
	}
	path = filepath.Clean(path)
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		return errors.New("请选择有效的下载目录")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	if err := m.store.SetDirectory(path); err != nil {
		return errors.New("无法保存默认目录")
	}
	m.directory = path
	m.settingsDirty = true
	m.wakeEvents()
	return nil
}

// The queue contains only waiting tasks, sorted high to low, FIFO within a
// priority class. Workers, wall-clock timers, and backoff timers own no slot here.
func (m *Manager) queueTask(t task.Task) {
	idx := m.queueEnd(t.Priority)
	m.queue = slices.Insert(m.queue, idx, t.ID)
}

func (m *Manager) queueEnd(priority int) int {
	return sort.Search(len(m.queue), func(i int) bool {
		return m.items[m.queue[i]].task.Priority < priority
	})
}

func (m *Manager) unqueue(id string) {
	if i := slices.Index(m.queue, id); i >= 0 {
		m.queue = slices.Delete(m.queue, i, i+1)
	}
}

func (m *Manager) SetPriority(id string, priority int) error {
	if priority < -1 || priority > 1 {
		return errors.New("无效的任务优先级")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.editable(id)
	if err != nil {
		return err
	}
	t := e.task
	if t.Priority == priority {
		return nil
	}
	t.Priority = priority
	if err := m.persist(e, t); err != nil {
		return err
	}
	if t.Status == task.Queued {
		m.unqueue(id)
		m.queueTask(t)
	}
	m.wakeEvents()
	return nil
}

// MoveBefore moves within a priority class. An empty target puts the task last.
func (m *Manager) MoveBefore(id, before string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.editable(id)
	if err != nil {
		return err
	}
	if e.task.Status != task.Queued {
		return errors.New("只能移动等待中的任务")
	}
	if before == id {
		return nil
	}
	if before != "" {
		other := m.items[before]
		if other == nil || other.task.Status != task.Queued || other.task.Priority != e.task.Priority {
			return errors.New("请在相同优先级的等待任务之间排序")
		}
	}
	m.unqueue(id)
	idx := m.queueEnd(e.task.Priority)
	if before != "" {
		idx = slices.Index(m.queue, before)
	}
	m.queue = slices.Insert(m.queue, idx, id)
	m.changed(id, true)
	return nil
}

// Called with mu held; never change a trashed task through a scheduling API.
func (m *Manager) editable(id string) (*entry, error) {
	if m.closed {
		return nil, closing
	}
	e := m.items[id]
	if e == nil {
		return nil, notFound
	}
	if e.task.Trashed {
		return nil, inTrash
	}
	if e.fileOp {
		return nil, running
	}
	return e, nil
}

func (m *Manager) Schedule(id string, unixMillis int64) error {
	if unixMillis < 0 || unixMillis > 253402300799999 {
		return errors.New("无效的计划时间")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.editable(id)
	if err != nil {
		return err
	}
	t := e.task
	if e.cancel != nil || t.Status == task.Completed {
		return running
	}
	t.StartAt = unixMillis
	t.StartPaused = false
	t.Status = task.Scheduled
	if unixMillis <= time.Now().UnixMilli() {
		t.StartAt = 0
		t.Status = task.Queued
	}
	t.Retry = nil
	t.Error, t.Issue, t.Route = "", "", ""
	if err := m.persist(e, t); err != nil {
		return err
	}
	m.unqueue(id)
	e.resetAttempt()
	m.arm(e)
	m.wakeEvents()
	m.schedule()
	return nil
}

func (e *entry) resetAttempt() {
	e.stopTimer()
	e.retries, e.mirror = 0, 0
	e.full, e.allow, e.refreshed, e.cancelled = false, false, false, false
}

func (e *entry) stopTimer() {
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
}

func (m *Manager) arm(e *entry) {
	switch e.task.Status {
	case task.Queued:
		m.queueTask(e.task)
	case task.Scheduled:
		at := time.UnixMilli(e.task.StartAt)
		var timer *time.Timer
		timer = time.AfterFunc(time.Until(at), func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.closed || e.timer != timer || e.task.Status != task.Scheduled || e.task.Trashed {
				return
			}
			e.timer = nil
			if time.Now().Before(at) {
				m.arm(e)
				return
			}
			t := e.task
			t.Status, t.StartAt = task.Queued, 0
			if m.persist(e, t) != nil {
				m.failedSave(e)
				return
			}
			m.queueTask(t)
			m.schedule()
		})
		e.timer = timer
	}
}
