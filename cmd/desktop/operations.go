package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"downplus/internal/core"
	"downplus/internal/desktopapp"
	"downplus/internal/engine/remote"
	"downplus/internal/plugins"
	"downplus/internal/task"
)

func (s *TaskService) Get(id string) (task.Task, error)        { return s.manager.Get(id) }
func (s *TaskService) Details(id string) (core.Details, error) { return s.manager.DetailPage(id, 0) }
func (s *TaskService) BlockPage(id string, first int64) (core.Details, error) {
	return s.manager.DetailPage(id, first)
}
func (s *TaskService) Cancel(id string) error        { return s.manager.Cancel(id) }
func (s *TaskService) FinishSeeding(id string) error { return s.manager.FinishSeeding(id) }
func (s *TaskService) Rename(id, name string) error  { return s.manager.Rename(id, name) }
func (s *TaskService) SetPriority(id string, priority int) error {
	return s.manager.SetPriority(id, priority)
}
func (s *TaskService) Schedule(id string, at int64) error { return s.manager.Schedule(id, at) }
func (s *TaskService) MoveBefore(id, before string) error { return s.manager.MoveBefore(id, before) }
func (s *TaskService) Trash(id string) error              { return s.manager.Trash(id) }
func (s *TaskService) Restore(id string) error            { return s.manager.Restore(id) }
func (s *TaskService) RemoveWithFile(id string) error     { return s.manager.RemoveWithFile(id) }
func (s *TaskService) Resolve(ctx context.Context, raw string) (desktopapp.Resolution, error) {
	result, err := s.runtime.Resolve(ctx, raw)
	s.rememberResolution(raw, result, err)
	return result, err
}
func (s *TaskService) SetPassword(raw, username, password string) error {
	return remote.SetPassword(raw, username, password)
}
func (s *TaskService) importTorrent(name string) (string, error) { return s.runtime.BT.Import(name) }
func (s *TaskService) PickTorrent() (string, error) {
	name, err := s.app.Dialog.OpenFile().AttachToWindow(s.window).CanChooseFiles(true).AddFilter("BitTorrent", "*.torrent").PromptForSingleSelection()
	if err != nil || name == "" {
		return "", err
	}
	return s.importTorrent(name)
}

func category(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".webm", ".mkv", ".avi", ".ts", ".mov", ".m4v", ".flv", ".mpeg", ".wmv":
		return "视频"
	case ".mp3", ".m4a", ".flac", ".ogg", ".wav", ".aac", ".opus":
		return "音频"
	case ".png", ".jpeg", ".jpg", ".webp", ".gif", ".svg", ".avif", ".bmp", ".heic":
		return "图片"
	case ".doc", ".docx", ".pdf", ".txt", ".epub", ".csv", ".md", ".xlsx", ".pptx", ".xls", ".ppt":
		return "文档"
	case ".zip", ".gz", ".rar", ".7z", ".tar", ".xz", ".bz2", ".iso":
		return "压缩包"
	default:
		return "其他"
	}
}

func (s *TaskService) planInputs(inputs []task.Input) ([]task.Input, error) {
	if len(inputs) == 0 || len(inputs) > 100 {
		return nil, errors.New("每批请输入 1 到 100 个链接")
	}
	settings := s.shell.current()
	batch := make([]task.Input, len(inputs))
	for i, in := range inputs {
		var ruleErr error
		in, ruleErr = s.applyRules(in, settings.Directory, -1)
		if ruleErr != nil {
			return nil, ruleErr
		}
		if in.Directory == "" {
			in.Directory = settings.Directory
		}
		if in.PluginID != "" && !s.runtime.Plugins.AllowsDownload(in.PluginID, in.URL) {
			return nil, plugins.ErrDenied
		}
		t, err := task.New(in)
		if err != nil {
			return nil, err
		}
		if task.Protocol(t.URL) == "bt" {
			if in.UploadLimit == 0 {
				in.UploadLimit = settings.UploadLimit
			}
			if in.Seed && in.SeedRatio == 0 {
				in.SeedRatio = settings.SeedRatio
			}
		}
		if settings.AutoCategory && filepath.Clean(settings.Directory) == t.Directory {
			// Categories come from the application, never from a plugin or file path.
			in.Directory = filepath.Join(t.Directory, category(t.Name))
		}
		batch[i] = in
	}
	return batch, nil
}

func (s *TaskService) prepare(inputs []task.Input) ([]task.Input, error) {
	batch, err := s.planInputs(inputs)
	if err != nil {
		return nil, err
	}
	settings := s.shell.current()
	if settings.AutoCategory {
		for i, in := range batch {
			if filepath.Dir(in.Directory) != filepath.Clean(settings.Directory) || inputs[i].Directory != "" && filepath.Clean(inputs[i].Directory) != filepath.Clean(settings.Directory) {
				continue
			}
			if err := os.MkdirAll(in.Directory, 0700); err != nil {
				return nil, errors.New("无法创建分类下载目录")
			}
			if st, err := os.Lstat(in.Directory); err != nil || !st.IsDir() {
				return nil, errors.New("分类目录不可用，请检查下载目录")
			}
		}
	}
	return batch, nil
}

const maxTransferFile = 16 << 20

func (s *TaskService) Export(ids []string) error {
	if len(ids) == 0 || len(ids) > 10000 {
		return errors.New("请选择 1 到 10000 个任务")
	}
	inputs, err := s.manager.Export(ids)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(inputs, "", "  ")
	if err != nil || len(data) > maxTransferFile {
		return errors.New("任务列表过大，请分批导出")
	}
	name, err := s.app.Dialog.SaveFile().AttachToWindow(s.window).SetFilename("DownPlus-tasks.json").AddFilter("DownPlus 任务列表", "*.json").PromptForSingleSelection()
	if err != nil {
		return err
	}
	if name == "" {
		return errors.New("已取消导出")
	}
	// Use create-if-absent even when a platform dialog omitted an overwrite prompt.
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("无法创建列表，请选择未使用的文件名")
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if errors.Join(err, f.Close()) != nil {
		return errors.New("无法完整保存任务列表")
	}
	return nil
}
func (s *TaskService) Import() error {
	name, err := s.app.Dialog.OpenFile().AttachToWindow(s.window).CanChooseFiles(true).AddFilter("DownPlus 任务列表", "*.json").PromptForSingleSelection()
	if err != nil {
		return err
	}
	if name == "" {
		return errors.New("已取消导入")
	}
	inputs, err := readInputs(name)
	if err != nil {
		return err
	}
	return s.manager.Import(inputs)
}
func readInputs(name string) ([]task.Input, error) {
	invalid := errors.New("任务列表无效，请选择不超过 16 MiB 的 DownPlus JSON 文件")
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxTransferFile {
		return nil, invalid
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	dec := json.NewDecoder(io.LimitReader(f, maxTransferFile+1))
	dec.DisallowUnknownFields()
	var items []task.Input
	if dec.Decode(&items) != nil || dec.Decode(new(any)) != io.EOF || len(items) == 0 || len(items) > 10000 {
		return nil, invalid
	}
	// Imported definitions can reference external resources. They never inherit
	// a download grant, local directory, previous launch time or seeding policy.
	for i := range items {
		items[i].StartPaused = true
		items[i].Seed = false
		items[i].StartAt = 0
		items[i].Directory = ""
	}
	return items, nil
}
