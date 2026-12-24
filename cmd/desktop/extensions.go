package main

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"downplus/internal/plugins"
	"downplus/internal/sources"
	"downplus/internal/update"
)

func (s *TaskService) Plugins() []plugins.Manifest { return s.runtime.Plugins.List() }
func (s *TaskService) SuggestName(ctx context.Context, id, plugin string) (string, error) {
	return s.runtime.SuggestName(ctx, id, plugin)
}
func (s *TaskService) pluginChange(err error) error {
	if err == nil {
		s.app.Event.Emit("plugin:updated", s.Plugins())
	}
	return err
}
func (s *TaskService) InstallPlugin() error {
	name, err := s.app.Dialog.OpenFile().AttachToWindow(s.window).CanChooseFiles(true).AddFilter("DownPlus 签名插件包", "*.dpp").PromptForSingleSelection()
	if err != nil {
		return err
	}
	if name == "" {
		return errors.New("已取消安装")
	}
	return s.pluginChange(s.runtime.Plugins.Install(name))
}
func (s *TaskService) EnablePlugin(id string, enabled bool) error {
	return s.pluginChange(s.runtime.Plugins.Enable(id, enabled))
}
func (s *TaskService) UninstallPlugin(id string) error {
	return s.pluginChange(s.runtime.Plugins.Uninstall(id))
}
func (s *TaskService) Subscriptions() []sources.Subscription { return s.runtime.Sources.List() }
func (s *TaskService) Subscribe(raw string) error            { return s.runtime.Sources.Subscribe(raw) }
func (s *TaskService) Unsubscribe(id string) error           { return s.runtime.Sources.Unsubscribe(id) }
func (s *TaskService) Poll(ctx context.Context, id string) error {
	return s.runtime.Sources.Poll(ctx, id)
}
func (s *TaskService) Cloud(ctx context.Context, req sources.CloudRequest) ([]sources.CloudEntry, error) {
	return s.runtime.Sources.Cloud(ctx, s.shell.current().Directory, req)
}

// The WebView receives only display information. Neither package paths nor
// update URLs, signatures or installer arguments come from JavaScript.
type updateState struct {
	mu      sync.Mutex
	checked *update.Release
	busy    bool
}
type UpdateInfo struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
}

func (s *TaskService) CheckUpdate(ctx context.Context) (UpdateInfo, error) {
	state := &s.updates
	state.mu.Lock()
	if state.busy {
		state.mu.Unlock()
		return UpdateInfo{}, errors.New("正在检查或安装更新")
	}
	state.busy = true
	state.checked = nil
	state.mu.Unlock()
	defer func() { state.mu.Lock(); state.busy = false; state.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	release, err := update.Check(ctx, s.runtime.Client, update.Version)
	if errors.Is(err, update.ErrNoUpdate) {
		return UpdateInfo{}, nil
	}
	if err != nil {
		return UpdateInfo{}, err
	}
	state.mu.Lock()
	state.checked = &release
	state.mu.Unlock()
	return UpdateInfo{Version: release.Version, Notes: release.Notes}, nil
}
func (s *TaskService) InstallUpdate(ctx context.Context, version string) error {
	if s.shell != nil && s.shell.current().Portable {
		return errors.New("便携模式请退出后手动替换程序，保留数据目录")
	}
	state := &s.updates
	state.mu.Lock()
	if state.busy || state.checked == nil || state.checked.Version != version || version == "" {
		state.mu.Unlock()
		return errors.New("请先检查并确认可用版本")
	}
	release := *state.checked
	state.busy = true
	state.checked = nil
	state.mu.Unlock()
	defer func() { state.mu.Lock(); state.busy = false; state.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	name, err := update.Stage(ctx, s.runtime.Client, release, filepath.Join(s.runtime.DataDir, "cache", "updates"))
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return update.RequestInstall(ctx, release, name, true)
}
