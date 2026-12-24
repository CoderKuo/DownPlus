package main

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"downplus/internal/task"
)

type Settings struct {
	Portable      bool    `json:"portable,omitempty"`
	Directory     string  `json:"directory"`
	Concurrency   int     `json:"concurrency"`
	Tray          bool    `json:"tray"`
	Notifications bool    `json:"notifications"`
	Clipboard     bool    `json:"clipboard"`
	AutoStart     bool    `json:"autoStart"`
	Associations  bool    `json:"associations"`
	AutoCategory  bool    `json:"autoCategory"`
	Locale        string  `json:"locale"`
	UploadLimit   int64   `json:"uploadLimit"`
	SeedRatio     float64 `json:"seedRatio"`
}

func (v Settings) validate() error {
	switch {
	case len(v.Directory) > 4096 || !filepath.IsAbs(v.Directory) || strings.IndexFunc(v.Directory, unicode.IsControl) >= 0:
		return errors.New("请选择有效的下载目录")
	case v.Concurrency < 1 || v.Concurrency > 16:
		return errors.New("同时下载任务数应为 1 到 16")
	case !supportedLocale(v.Locale):
		return errors.New("不支持该语言")
	case !task.ValidSpeedLimit(v.UploadLimit):
		return task.ErrInvalidSpeedLimit
	case math.IsNaN(v.SeedRatio) || v.SeedRatio < 0 || v.SeedRatio > 10000:
		return errors.New("分享率应为 0 到 10000")
	}
	return nil
}

func loadShellSettings(path string, defaults Settings) (Settings, error) {
	b, err := readLocalFile(path, 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return defaults, nil
	}
	v := defaults
	if err != nil || json.Unmarshal(b, &v) != nil {
		return defaults, errors.New("无法读取桌面配置")
	}
	// The scheduler also serves non-desktop clients. Never replace its SQLite
	// settings with an old JSON snapshot when reopening the desktop.
	v.Directory, v.Concurrency = defaults.Directory, defaults.Concurrency
	if err := v.validate(); err != nil {
		return defaults, err
	}
	return v, nil
}

// Stage in the same directory so the live file is never truncated in place.
func stageShellSettings(path string, v Settings) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return "", err
	}
	err = json.NewEncoder(f).Encode(v)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

type shellScheduler interface {
	SetDirectory(string) error
	SetConcurrency(int) error
}

// Only an explicit settings change may write OS integrations. Each change
// supplies an undo for what it actually changed, not a blanket uninstall.
type undoChanges []func() error

func (u undoChanges) rollback() error {
	var err error
	for i := len(u) - 1; i >= 0; i-- {
		err = errors.Join(err, u[i]())
	}
	return err
}

type switchSetting func(bool) (undoChanges, error)

func (sh *desktopShell) current() Settings { return *sh.config.Load() }

func (sh *desktopShell) save(v Settings) (err error) {
	if err = v.validate(); err != nil {
		return err
	}
	v.Directory = filepath.Clean(v.Directory)
	old := sh.current()
	v.Portable = old.Portable
	if v.Portable && (v.AutoStart || v.Associations) {
		return errors.New("便携模式不支持开机启动和文件关联")
	}
	if v == old {
		return nil
	}
	if v.Tray && !old.Tray && !trayAvailable(sh.ctx) {
		return errors.New("未检测到系统托盘，无法启用后台驻留")
	}
	tmp, err := stageShellSettings(sh.path, v)
	if err != nil {
		return errors.New("无法写入桌面配置")
	}
	defer os.Remove(tmp)
	var undo undoChanges
	defer func() {
		if err != nil && undo.rollback() != nil {
			err = errors.Join(err, errors.New("部分更改未能撤回，请检查系统设置"))
		}
	}()
	for _, setting := range []struct {
		from, to bool
		apply    switchSetting
	}{
		{old.AutoStart, v.AutoStart, sh.autoStart},
		{old.Associations, v.Associations, sh.associations},
	} {
		if setting.from != setting.to {
			rollback, e := setting.apply(setting.to)
			undo = append(undo, rollback...)
			if e != nil {
				return e
			}
		}
	}
	if old.Directory != v.Directory {
		if err = sh.manager.SetDirectory(v.Directory); err != nil {
			return err
		}
		undo = append(undo, func() error { return sh.manager.SetDirectory(old.Directory) })
	}
	// Raising the concurrency cap can start new jobs. Apply it only after
	// validating and accepting all other external changes.
	if old.Concurrency != v.Concurrency {
		if err = sh.manager.SetConcurrency(v.Concurrency); err != nil {
			return err
		}
		undo = append(undo, func() error { return sh.manager.SetConcurrency(old.Concurrency) })
	}
	if sh.ctx.Err() != nil || os.Rename(tmp, sh.path) != nil {
		return errors.New("无法保存桌面配置")
	}
	sh.config.Store(&v)
	return nil
}

func (s *TaskService) Settings() (Settings, error) {
	sh := s.shell
	if sh == nil || sh.ctx.Err() != nil {
		return Settings{}, errors.New("桌面服务尚未就绪")
	}
	// Frontend subscribes to desktop:input before fetching its settings.
	sh.onceReady.Do(func() { close(sh.ready) })
	return sh.current(), nil
}

func (s *TaskService) SaveSettings(v Settings) error {
	sh := s.shell
	if sh == nil {
		return errors.New("桌面服务尚未就绪")
	}
	sh.saveMu.Lock()
	defer sh.saveMu.Unlock()
	if err := sh.ctx.Err(); err != nil {
		return err
	}
	if err := sh.save(v); err != nil {
		return err
	}
	v = sh.current()
	if s.runtime != nil && s.runtime.Plugins != nil {
		if err := s.runtime.Plugins.SetLocale(v.Locale); err != nil {
			return err
		}
	}
	select {
	case sh.changed <- struct{}{}:
	default:
	}
	sh.app.Event.Emit("settings:changed", v)
	return nil
}
