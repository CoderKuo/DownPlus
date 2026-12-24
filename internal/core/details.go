package core

import (
	"errors"

	"downplus/internal/storage"
	"downplus/internal/task"
)

type BlockInfo struct {
	Index  int64 `json:"index"`
	Length int64 `json:"length"`
}

type Details struct {
	Blocks  []BlockInfo     `json:"blocks"`
	Events  []storage.Event `json:"events"`
	HasMore bool            `json:"hasMore,omitempty"`
}

func (m *Manager) Details(id string) (Details, error) {
	return m.details(id, 0, -1)
}

const detailPageSize = 30

// DetailPage looks ahead one row and never materializes a full checkpoint
// for the desktop. The cursor is the next logical block index, not an offset.
func (m *Manager) DetailPage(id string, first int64) (Details, error) {
	if first < 0 {
		return Details{}, errors.New("分块位置无效")
	}
	return m.details(id, first, detailPageSize+1)
}

func (m *Manager) details(id string, first int64, limit int) (Details, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Details{}, closing
	}
	if m.items[id] == nil {
		return Details{}, notFound
	}
	blocks, err := m.store.BlocksFrom(id, first, limit)
	if err != nil {
		return Details{}, errors.New("无法读取分块记录")
	}
	var events []storage.Event
	if first == 0 {
		events, err = m.store.Events(id)
		if err != nil {
			return Details{}, errors.New("无法读取任务日志")
		}
	}
	more := limit > 0 && len(blocks) == limit
	if more {
		blocks = blocks[:len(blocks)-1]
	}
	d := Details{Blocks: make([]BlockInfo, len(blocks)), Events: events, HasMore: more}
	for i, b := range blocks {
		d.Blocks[i] = BlockInfo{Index: b.Index, Length: b.Length}
	}
	return d, nil
}

// Labels are intentionally fixed; engine and plugin errors may contain a URL,
// signed query parameters, usernames, or a local path.
var statusLabels = map[task.Status]string{
	task.Scheduled: "已安排定时下载", task.Queued: "已加入队列", task.Connecting: "正在连接",
	task.Downloading: "正在下载", task.Verifying: "正在校验", task.Pausing: "正在停止",
	task.Paused: "已暂停", task.Cancelled: "已取消", task.Completed: "已完成",
	task.RetryWait: "等待网络重试", task.Failed: "任务失败", task.NeedsAction: "等待用户处理",
	task.Processing: "正在处理", task.Seeding: "正在做种",
}

func eventLabel(old, next task.Task) string {
	switch {
	case old.Trashed != next.Trashed:
		if next.Trashed {
			return "已移入回收站"
		}
		return "已从回收站恢复"
	case old.URL != next.URL:
		return "已更换下载地址，等待资源校验"
	case old.Name != next.Name:
		return "已重命名"
	case old.Status != next.Status:
		return statusLabels[next.Status]
	case old.MaxConnections != next.MaxConnections:
		return "已修改连接数上限"
	case old.SpeedLimit != next.SpeedLimit:
		return "已修改限速"
	case old.Priority != next.Priority:
		return "已修改优先级"
	case old.StartAt != next.StartAt:
		return "已调整计划时间"
	case old.Policy != next.Policy:
		return "已修改续传模式"
	}
	return ""
}
