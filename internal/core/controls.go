package core

import (
	"errors"

	"downplus/internal/engine"
	"downplus/internal/task"
)

func (m *Manager) TransferStats(id string) (engine.TransferStats, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return engine.TransferStats{}, closing
	}
	e := m.items[id]
	if e == nil {
		return engine.TransferStats{}, notFound
	}
	if e.control != nil {
		return e.control.Stats(), nil
	}
	return e.lastTransfer, nil
}

func (m *Manager) SetMaxConnections(id string, n int) error {
	if n < 0 || n > task.MaxHTTPConnections {
		return errors.New("最大连接数必须为 0 到 64")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.editable(id)
	if err != nil {
		return err
	}
	t := e.task
	if task.Protocol(t.URL) != "http" || t.Status == task.Completed || t.Status == task.Pausing {
		return errors.New("仅未完成的 HTTP(S) 文件可调整连接数")
	}
	if t.MaxConnections == n {
		return nil
	}
	t.MaxConnections = n
	// Persist only the last durable checkpoint, never unsynced live progress.
	if err = m.persist(e, t); err != nil {
		return err
	}
	e.control.SetMaximum(n)
	m.wakeEvents()
	return nil
}

func (m *Manager) RegularSpeedLimit() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.globalSpeedLimit
}

func (m *Manager) effectiveLimit() int64 {
	if m.scheduledActive {
		return m.scheduledLimit
	}
	return m.globalSpeedLimit
}

// A schedule overlays (but never persists over) the user's regular global rate.
func (m *Manager) SetScheduledLimit(bps int64, active bool) error {
	if !task.ValidSpeedLimit(bps) {
		return task.ErrInvalidSpeedLimit
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	if m.scheduledActive == active && (!active || m.scheduledLimit == bps) {
		return nil
	}
	m.scheduledLimit, m.scheduledActive = bps, active
	m.globalLimit.Set(m.effectiveLimit())
	m.settingsDirty = true
	m.wakeEvents()
	return nil
}
