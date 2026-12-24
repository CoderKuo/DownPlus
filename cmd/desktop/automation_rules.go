package main

import (
	"crypto/sha256"
	"path/filepath"
	"time"

	"downplus/internal/automation"
	"downplus/internal/desktopapp"
	"downplus/internal/task"
)

const resolutionLifetime = 5 * time.Minute

type resolvedSize struct {
	bytes int64
	at    time.Time
}

// Only a user-requested HTTP resolution can prime a size rule. Hash the full
// address (including the query) in memory; never persist signed URLs or probe
// a URL during preview, batch preparation or automatic enqueueing.
func (s *TaskService) rememberResolution(raw string, result desktopapp.Resolution, resolveErr error) {
	a := s.automation
	if a == nil {
		return
	}
	u, err := task.ParseSource(raw)
	if err != nil || task.Protocol(u.String()) != "http" {
		return
	}
	key := sha256.Sum256([]byte(u.String()))
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sizes, key)
	if a.closed || resolveErr != nil || result.Kind != "http" || result.Size < 0 {
		return
	}
	now := a.now()
	if len(a.sizes) >= 128 {
		var oldest [32]byte
		var at time.Time
		for k, entry := range a.sizes {
			if at.IsZero() || entry.at.Before(at) {
				oldest, at = k, entry.at
			}
		}
		delete(a.sizes, oldest)
	}
	a.sizes[key] = resolvedSize{bytes: result.Size, at: now}
}

func (a *automationState) rules(in task.Input, size int64) (automation.Config, int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return automation.Config{}, -1, errAutomationUnavailable
	}
	if size == -1 && in.PluginID == "" && len(a.sizes) > 0 {
		if u, err := task.ParseSource(in.URL); err == nil {
			key := sha256.Sum256([]byte(u.String()))
			if entry, ok := a.sizes[key]; ok {
				if age := a.now().Sub(entry.at); age >= 0 && age < resolutionLifetime {
					size = entry.bytes
				} else {
					delete(a.sizes, key)
				}
			}
		}
	}
	return a.config, size, nil
}

func (s *TaskService) applyRules(in task.Input, defaultDirectory string, size int64) (task.Input, error) {
	if s.automation == nil {
		return in, nil
	}
	config, size, err := s.automation.rules(in, size)
	if err != nil || len(config.Rules)+len(config.Sites) == 0 {
		return in, err
	}
	preview, err := config.Evaluate(in, defaultDirectory, size)
	if err != nil {
		return in, err
	}
	in.Directory, in.Priority = preview.Action.Directory, preview.Action.Priority
	in.MaxConnections, in.SpeedLimit = preview.Action.MaxConnections, preview.Action.SpeedLimit
	return in, nil
}

func (s *TaskService) PreviewAutomation(in task.Input, size int64) (automation.Preview, error) {
	if s.automation == nil || s.shell == nil {
		return automation.Preview{}, errAutomationUnavailable
	}
	config, size, err := s.automation.rules(in, size)
	if err != nil {
		return automation.Preview{}, err
	}
	settings := s.shell.current()
	preview, err := config.Evaluate(in, settings.Directory, size)
	if err != nil || !settings.AutoCategory || preview.Action.Directory != filepath.Clean(settings.Directory) {
		return preview, err
	}
	// Mirror planInputs' final category step without creating the subdirectory.
	in.Directory = settings.Directory
	t, err := task.New(in)
	if err != nil {
		return automation.Preview{}, err
	}
	preview.Action.Directory = filepath.Join(t.Directory, category(t.Name))
	return preview, nil
}
