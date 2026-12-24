package core

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"downplus/internal/task"
)

func cloneTask(t task.Task) task.Task {
	t.Input = cloneInput(t.Input)
	t.Checkpoint.BTPieces = slices.Clone(t.Checkpoint.BTPieces)
	if t.Retry != nil {
		retry := *t.Retry
		t.Retry = &retry
	}
	return t
}

// LinkSources returns only this task's configured mirrors and revision; it never
// resolves plugins, subscriptions, or any external source catalog.
func (m *Manager) LinkSources(id string) (task.Task, error) {
	return m.Get(id)
}

// ValidateMirrorAtRevision ensures an offered address remains a configured mirror
// for the exact task version. It deliberately does not mutate or resume the task.
func (m *Manager) ValidateMirrorAtRevision(id, raw string, revision int64) error {
	t, err := m.Get(id)
	if err != nil {
		return err
	}
	if t.Revision != revision {
		return errors.New("任务已更新，请重新检查镜像")
	}
	found := false
	for _, mirror := range t.Mirrors {
		if mirror == raw {
			found = true
			break
		}
	}
	if !found {
		return errors.New("镜像已不在任务配置中，请重新检查")
	}
	address, err := newAddress(t, raw)
	if err != nil {
		return err
	}
	if address == t.URL {
		return errors.New("镜像与当前地址相同")
	}
	return nil
}

func cloneInput(in task.Input) task.Input {
	in.Mirrors = slices.Clone(in.Mirrors)
	in.SelectedFiles = slices.Clone(in.SelectedFiles)
	in.FilePriorities = maps.Clone(in.FilePriorities)
	return in
}

// SetRefresh installs a resolver that checks the user's current grant for the
// specified plugin. No resolver means no authorization and no URL refresh.
func (m *Manager) SetRefresh(fn func(context.Context, task.Task) (string, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refresh = fn
}

var unsupportedUpdate = errors.New("仅支持更换 HTTP 或 HTTPS 文件的下载地址")

func newAddress(t task.Task, raw string) (string, error) {
	u, err := task.ParseURL(raw)
	if err != nil || task.Protocol(t.URL) != "http" || task.Protocol(u.String()) != "http" || (t.HTTP3 && u.Scheme != "https") || t.Checkpoint.Media != "" || len(t.Checkpoint.BTPieces) != 0 {
		return "", unsupportedUpdate
	}
	return u.String(), nil
}

// Called under mu, excluding the external resolver invocation. The entry keeps
// its worker and cancellation context until resolution has returned. A fresh
// engine attempt will compare the new address to the OLD resource checkpoint.
func (m *Manager) alternate(ctx context.Context, e *entry, auth bool) string {
	t := e.task
	if task.Protocol(t.URL) != "http" || t.Checkpoint.Conflict {
		return ""
	}
	if auth && !e.refreshed && m.refresh != nil && t.PluginID != "" && t.SourceURL != "" {
		e.refreshed = true
		fn := m.refresh
		t = cloneTask(t)
		m.mu.Unlock()
		raw, err := fn(ctx, t)
		m.mu.Lock()
		if ctx.Err() != nil || m.closed {
			return ""
		}
		if address, parseErr := newAddress(t, raw); err == nil && parseErr == nil && address != t.URL {
			return address
		}
	}
	for e.mirror < len(t.Mirrors) {
		raw := t.Mirrors[e.mirror]
		e.mirror++
		if address, err := newAddress(t, raw); err == nil && address != t.URL {
			return address
		}
	}
	return ""
}

// Portable task definitions are an allowlist. They do not include directories,
// plugin grants, credentials, trackers, pending post-processing, or checkpoints.
func portable(in task.Input) (task.Input, error) {
	u, err := task.ParseSource(in.URL)
	if err != nil {
		return task.Input{}, err
	}
	if u.Scheme == "magnet" {
		// An extra xt can itself carry an arbitrary URL. Retain only the first
		// validated BitTorrent hash, never other tags or tracker credentials.
		for _, xt := range u.Query()["xt"] {
			if len(xt) <= 9 || !strings.EqualFold(xt[:9], "urn:btih:") {
				continue
			}
			if hash, err := task.ParseSource(xt[9:]); err == nil && hash.Scheme == "magnet" && !strings.Contains(xt[9:], ":") {
				u = hash
				break
			}
		}
	} else if u.RawQuery != "" || in.PluginID != "" || in.SourceURL != "" {
		return task.Input{}, errors.New("无法导入或导出可能带有授权参数的链接")
	}
	return task.Input{
		URL: u.String(), Name: strings.TrimSpace(in.Name), ExpectedSHA256: in.ExpectedSHA256, ExpectedSHA512: in.ExpectedSHA512,
		Policy: in.Policy, SpeedLimit: in.SpeedLimit, MaxConnections: in.MaxConnections, Priority: in.Priority,
		StartPaused: in.StartPaused, UploadLimit: in.UploadLimit, SelectedFiles: slices.Clone(in.SelectedFiles), FilePriorities: maps.Clone(in.FilePriorities),
	}, nil
}

func (m *Manager) Export(ids []string) ([]task.Input, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, closing
	}
	out := make([]task.Input, 0, len(ids))
	for _, id := range ids {
		e, err := m.editable(id)
		if err != nil {
			return nil, err
		}
		in, err := portable(e.task.Input)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, nil
}

func (m *Manager) Import(inputs []task.Input) error {
	if len(inputs) == 0 || len(inputs) > 10000 {
		return errors.New("每次可导入 1 到 10000 项任务")
	}
	clean := make([]task.Input, len(inputs))
	for i, in := range inputs {
		var err error
		clean[i], err = portable(in)
		if err != nil {
			return err
		}
	}
	// File imports can exceed the interactive 100-item limit, but still form
	// one transaction: a malformed last item must not publish earlier tasks.
	return m.create(clean, true)
}
