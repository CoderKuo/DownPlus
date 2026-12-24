package core

import (
	"errors"

	"downplus/internal/storage"
)

func (m *Manager) QueueGroups() ([]storage.QueueGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, closing
	}
	return m.store.QueueGroups()
}

func (m *Manager) CreateQueueGroup(name string) (storage.QueueGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return storage.QueueGroup{}, closing
	}
	return m.store.CreateQueueGroup(name)
}

func (m *Manager) RenameQueueGroup(id, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	return m.store.RenameQueueGroup(id, name)
}

func (m *Manager) DeleteQueueGroup(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	return m.store.DeleteQueueGroup(id)
}

func (m *Manager) SetQueueGroupMembers(groupID string, add, remove []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	for _, id := range append(append([]string{}, add...), remove...) {
		if _, ok := m.items[id]; !ok {
			return errors.New("分组包含不存在的任务")
		}
	}
	return m.store.SetQueueGroupMembers(groupID, add, remove)
}

func (m *Manager) MoveQueueGroupMember(groupID, id, before string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	if _, ok := m.items[id]; !ok {
		return notFound
	}
	if before != "" {
		if _, ok := m.items[before]; !ok {
			return notFound
		}
	}
	return m.store.MoveQueueGroupMember(groupID, id, before)
}
