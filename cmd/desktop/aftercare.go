package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"downplus/internal/aftercare"
	"downplus/internal/core"
	"downplus/internal/task"
)

// Only the opt-in marker below is durable. A one-shot action and its consent,
// target and countdown never cross the process boundary or enter a task file.
const extractOptIn = "auto-extract-v1\n"
const countdown = 30 * time.Second
const visibilityGrace = 5 * time.Second

type AftercareView struct {
	AutoExtract bool   `json:"autoExtract"`
	SevenZip    bool   `json:"sevenZip"`
	Archive     string `json:"archive"`
	Result      string `json:"result"`
	Action      string `json:"action"`
	Deadline    int64  `json:"deadline"`
	Outcome     string `json:"outcome"`
}

type aftercareQueue interface {
	List() core.Snapshot
	Get(string) (task.Task, error)
}

type aftercareState struct {
	ctx               context.Context
	queue             aftercareQueue
	path, tool        string
	show              func()
	perform           func(context.Context, string, string) error
	extract           func(context.Context, string, string, string) error
	wake              chan struct{}
	enabled, counting atomic.Bool
	activity          atomic.Uint64

	mu                   sync.Mutex
	view                 AftercareView
	workflow             *workflowState // guarded by mu
	autoCtx              context.Context
	stopAuto             context.CancelFunc
	extracted, completed map[string]bool
	generation, guard    uint64
	target               string
	due, visible         time.Time
}

func (s *TaskService) startAftercare(dir string) (func(), error) {
	parent := context.Background()
	if s.shell != nil {
		parent = s.shell.ctx
	}
	ctx, cancel := context.WithCancel(parent)
	a := newAftercare(ctx, s.manager, filepath.Join(dir, "auto-extract"), aftercare.Find7Zip())
	a.show = func() {
		if s.shell != nil {
			s.shell.onUI(s.shell.show)
		}
	}
	a.perform = s.performAftercare
	s.aftercare = a
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.run()
	}()
	return sync.OnceFunc(func() {
		cancel()
		a.mu.Lock()
		a.disarm("")
		a.enabled.Store(false)
		a.mu.Unlock()
		<-done
	}), nil
}

func newAftercare(ctx context.Context, queue aftercareQueue, path, tool string) *aftercareState {
	a := &aftercareState{ctx: ctx, queue: queue, path: path, tool: tool, wake: make(chan struct{}, 1), extract: aftercare.Extract}
	a.view.SevenZip = tool != ""
	if data, err := readLocalFile(path, 64); err == nil && string(data) == extractOptIn {
		a.setExtract(true)
	}
	return a
}

func (s *TaskService) performAftercare(ctx context.Context, action, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch action {
	case "folder":
		return s.OpenFolder(id)
	case "quit":
		// Never wait on the UI thread from a worker joined by OnShutdown.
		s.shell.onUI(func() {
			if ctx.Err() != nil {
				return
			}
			s.shell.resident.Store(false)
			s.app.Quit()
		})
		return nil
	case "hibernate", "shutdown":
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		return aftercarePower(ctx, action)
	}
	return errors.New("无效的完成动作")
}

// Core's event goroutine never waits for a lock, a snapshot, I/O or a WebView.
// Even a transient unfinished task invalidates the current countdown; dropped
// wakeups are safe because the worker always takes an authoritative snapshot.
func (s *TaskService) aftercareProgress(d core.Delta) {
	a := s.aftercare
	if a == nil || !a.enabled.Load() {
		return
	}
	wake := a.counting.Load() && len(d.Removed) != 0
	for _, t := range d.Tasks {
		if !t.Trashed && t.Status != task.Completed {
			a.activity.Add(1)
			wake = wake || a.counting.Load()
		} else {
			wake = true
		}
	}
	if wake {
		select {
		case a.wake <- struct{}{}:
		default:
		}
	}
}

func (s *TaskService) AftercareStatus(visibleDeadline int64) AftercareView {
	a := s.aftercare
	a.mu.Lock()
	defer a.mu.Unlock()
	// Only a mounted, visible countdown sends its current deadline. A frozen,
	// hidden or disconnected WebView must not silently authorize a power action.
	if visibleDeadline != 0 && visibleDeadline == a.view.Deadline && time.Since(a.visible) <= visibilityGrace {
		a.visible = time.Now()
	}
	return a.view
}

func (s *TaskService) SetAutoExtract(enabled bool) (AftercareView, error) {
	a := s.aftercare
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctx.Err() != nil {
		return a.view, a.ctx.Err()
	}
	if enabled == a.view.AutoExtract {
		return a.view, nil
	}
	if enabled {
		file, err := os.OpenFile(a.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return a.view, errors.New("无法保存自动解压设置")
		}
		_, err = file.WriteString(extractOptIn)
		if errors.Join(err, file.Close()) != nil {
			os.Remove(a.path)
			return a.view, errors.New("无法保存自动解压设置")
		}
	} else if err := os.Remove(a.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return a.view, errors.New("无法关闭自动解压")
	}
	a.setExtract(enabled)
	return a.view, nil
}

func (a *aftercareState) setExtract(enabled bool) {
	if enabled {
		a.enabled.Store(true) // do not lose an event between snapshot and unlock
		a.extracted = completedIDs(a.queue.List().Tasks)
		a.autoCtx, a.stopAuto = context.WithCancel(a.ctx)
	} else {
		a.stopAuto()
		a.extracted = nil
		if a.view.Result == "extracting" {
			a.view.Result = "cancelled"
			if a.view.Action != "" {
				a.disarm("interrupted")
			}
		}
	}
	a.view.AutoExtract = enabled
	a.enabled.Store(enabled || a.view.Action != "")
}

func (s *TaskService) ArmAftercare(action string, confirmed bool) (AftercareView, error) {
	a := s.aftercare
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctx.Err() != nil {
		return a.view, a.ctx.Err()
	}
	if a.view.Action != "" || a.view.Outcome == "running" {
		return a.view, errors.New("已有完成动作")
	}
	switch action {
	case "folder":
	case "quit", "hibernate", "shutdown":
		if !confirmed {
			return a.view, errors.New("需要明确授权本次完成动作")
		}
	default:
		return a.view, errors.New("无效的完成动作")
	}
	a.enabled.Store(true)
	a.completed = completedIDs(a.queue.List().Tasks)
	a.view.Action, a.view.Outcome = action, ""
	return a.view, nil
}

func (s *TaskService) CancelAftercare() AftercareView {
	a := s.aftercare
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.view.Action != "" {
		a.disarm("cancelled")
	}
	return a.view
}

func (a *aftercareState) disarm(outcome string) {
	a.generation++
	a.view.Action, a.view.Deadline, a.view.Outcome = "", 0, outcome
	a.target, a.completed = "", nil
	a.counting.Store(false)
	a.enabled.Store(a.view.AutoExtract)
}

func completedIDs(tasks []task.Task) map[string]bool {
	ids := make(map[string]bool)
	for _, t := range tasks {
		// Include trashed records: restoring an old download is not a completion.
		if t.Status == task.Completed {
			ids[t.ID] = true
		}
	}
	return ids
}
