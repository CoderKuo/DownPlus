package core

import (
	"context"
	"path/filepath"
	"strings"

	"downplus/internal/porting"
	"downplus/internal/task"
)

func (m *Manager) ExportMigration(ctx context.Context, id, path string) (porting.Report, error) {
	return m.exportMigration(ctx, id, path, porting.Export)
}

// ExportLANMigration applies the LAN policy to the same guarded task snapshot.
func (m *Manager) ExportLANMigration(ctx context.Context, id, path string) (porting.Report, error) {
	return m.exportMigration(ctx, id, path, porting.ExportLAN)
}

// Acquire the entry's existing file-operation guard, not the manager lock,
// for the duration of the copy. Unrelated transfers and the UI remain live.
func (m *Manager) exportMigration(ctx context.Context, id, path string, export func(context.Context, string, task.Task, []task.Block) (porting.Report, error)) (porting.Report, error) {
	m.mu.Lock()
	e, err := m.editable(id)
	if err != nil {
		m.mu.Unlock()
		return porting.Report{}, err
	}
	if e.cancel != nil || e.task.Status != task.Paused {
		m.mu.Unlock()
		return porting.Report{}, porting.ErrUnavailable
	}
	path = filepath.Clean(path)
	for _, other := range m.items {
		if strings.EqualFold(path, other.task.Path()) || strings.EqualFold(path, other.task.Partial()) {
			m.mu.Unlock()
			return porting.Report{}, nameTaken
		}
	}
	t := cloneTask(e.task)
	e.fileOp = true
	ctx, release := m.migrationContext(ctx)
	m.mu.Unlock()
	defer release()
	defer func() {
		m.mu.Lock()
		e.fileOp = false
		m.mu.Unlock()
	}()
	blocks, err := m.store.Blocks(t.ID)
	if err != nil {
		return porting.Report{}, databaseError
	}
	return export(ctx, path, t, blocks)
}

// Called with mu held, before Close can begin waiting for file operations.
func (m *Manager) migrationContext(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	m.wg.Add(1)
	go func() {
		select {
		case <-m.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() { cancel(); m.wg.Done() }
}

func (m *Manager) ImportMigration(ctx context.Context, path, dir string) (porting.Report, error) {
	return m.importMigration(ctx, path, dir, nil)
}

// ImportLANMigration binds the verified manifest to the exact name the user
// accepted. Even an empty confirmation must never select manual recovery.
func (m *Manager) ImportLANMigration(ctx context.Context, path, dir, expectedName string) (porting.Report, error) {
	return m.importMigration(ctx, path, dir, &expectedName)
}

func (m *Manager) importMigration(ctx context.Context, path, dir string, expectedName *string) (porting.Report, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return porting.Report{}, closing
	}
	ctx, release := m.migrationContext(ctx)
	m.mu.Unlock()
	defer release()
	if !filepath.IsAbs(dir) {
		return porting.Report{}, porting.ErrOutput
	}
	importBundle := porting.Import
	if expectedName != nil {
		importBundle = porting.ImportLAN
	}
	check := func(t task.Task) error {
		if expectedName != nil && t.Name != *expectedName {
			return porting.ErrInvalid
		}
		if m.closed {
			return closing
		}
		if m.items[t.ID] != nil {
			return nameTaken
		}
		for _, e := range m.items {
			if strings.EqualFold(t.Partial(), e.task.Path()) || strings.EqualFold(t.Partial(), e.task.Partial()) {
				return nameTaken
			}
		}
		return m.checkName(t)
	}
	return importBundle(ctx, path, dir, func(t task.Task) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		return check(t)
	}, func(t task.Task, blocks []task.Block) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		// Another task could have claimed the destination while verifying.
		if err := check(t); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.store.InsertMigration(t, blocks); err != nil {
			return databaseError
		}
		m.items[t.ID] = &entry{task: t}
		m.changed(t.ID, true)
		return nil
	})
}
