package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"

	"downplus/internal/core"
	"downplus/internal/desktopapp"
	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// Only these explicit desktop operations are exposed to the WebView.
type TaskService struct {
	manager      *core.Manager
	app          *application.App
	runtime      *desktopapp.Desktop
	shell        *desktopShell
	updates      updateState
	window       *application.WebviewWindow
	compact      compactState
	automation   *automationState
	aftercare    *aftercareState
	workflow     *workflowState
	porting      *portingState
	handoff      handoffState
	onlineShares onlineShareState
	deviceLink   deviceLinkState
	lan          lanState
	fileCare     fileCareState
	maker        torrentMakerState
	fleet        fleetState
	preview      previewState
	metrics      *metricsState
}

func (s *TaskService) List() core.Snapshot { return s.manager.List() }
func (s *TaskService) Create(in task.Input) error {
	inputs, err := s.prepare([]task.Input{in})
	if err != nil {
		return err
	}
	return s.manager.Create(inputs[0])
}
func (s *TaskService) CreateBatch(inputs []task.Input) error {
	batch, err := s.prepare(inputs)
	if err != nil {
		return err
	}
	return s.manager.CreateBatch(batch)
}
func (s *TaskService) SetGlobalSpeedLimit(bps int64) error { return s.manager.SetGlobalSpeedLimit(bps) }
func (s *TaskService) SetMaxConnections(id string, n int) error {
	return s.manager.SetMaxConnections(id, n)
}
func (s *TaskService) TransferStats(id string) (engine.TransferStats, error) {
	return s.manager.TransferStats(id)
}
func (s *TaskService) SetSpeedLimit(id string, bps int64) error {
	return s.manager.SetSpeedLimit(id, bps)
}
func (s *TaskService) Pause(id string) error                    { return s.manager.Pause(id) }
func (s *TaskService) Resume(id string) error                   { return s.manager.Resume(id) }
func (s *TaskService) Retry(id string) error                    { return s.manager.Resume(id) }
func (s *TaskService) TryResume(id string) error                { return s.manager.TryResume(id) }
func (s *TaskService) Restart(id string) error                  { return s.manager.Restart(id) }
func (s *TaskService) Recheck(id string) error                  { return s.manager.Recheck(id) }
func (s *TaskService) SetPolicy(id string, p task.Policy) error { return s.manager.SetPolicy(id, p) }
func (s *TaskService) UpdateURL(id, raw string) error           { return s.manager.UpdateURL(id, raw) }
func (s *TaskService) Remove(id string) error                   { return s.manager.Remove(id) }
func (s *TaskService) PickDirectory() (string, error) {
	return s.app.Dialog.OpenFile().AttachToWindow(s.window).CanChooseDirectories(true).CanChooseFiles(false).PromptForSingleSelection()
}
func (s *TaskService) Relocate(id string) error {
	name, err := s.app.Dialog.OpenFile().AttachToWindow(s.window).CanChooseFiles(true).AddFilter("DownPlus 临时文件", "*.downplus").PromptForSingleSelection()
	if err != nil || name == "" {
		return err
	}
	return s.manager.Relocate(id, name)
}
func (s *TaskService) OpenFolder(id string) error {
	t, err := s.manager.Get(id)
	if err != nil {
		return err
	}
	return openTaskDirectory(t.Directory)
}

func openTaskDirectory(directory string) error {
	if st, err := os.Stat(directory); err != nil || !st.IsDir() {
		return errors.New("下载目录不存在")
	}
	program := "xdg-open"
	switch runtime.GOOS {
	case "windows":
		program = "explorer.exe"
	case "darwin":
		program = "open"
	}
	cmd := exec.Command(program, directory)
	if err := cmd.Start(); err != nil {
		return errors.New("无法打开下载目录")
	}
	return cmd.Process.Release()
}
