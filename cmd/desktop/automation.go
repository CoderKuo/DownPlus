package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"downplus/internal/automation"
	"downplus/internal/core"
)

const maxAutomationFile = 2 << 20

var (
	errAutomationUnavailable = errors.New("自动化服务尚未就绪")
	errAutomationWrite       = errors.New("无法保存自动化规则，请检查配置目录")
)

type AutomationView struct {
	Config       automation.Config `json:"config"`
	RegularLimit int64             `json:"regularLimit"`
	Active       int               `json:"active"` // -1 outside scheduled hours
}

type automationState struct {
	mu      sync.Mutex
	manager *core.Manager
	path    string
	now     func() time.Time
	config  automation.Config
	active  int
	closed  bool
	sizes   map[[32]byte]resolvedSize
}

func loadAutomation(path string) (automation.Config, error) {
	var config automation.Config
	b, err := readLocalFile(path, maxAutomationFile)
	if errors.Is(err, os.ErrNotExist) {
		return config.Normalize()
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(&config) != nil || dec.Decode(new(any)) != io.EOF || bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		return config, errors.New("无法读取自动化规则配置")
	}
	return config.Normalize()
}

func stageAutomation(path string, config automation.Config) (string, error) {
	b, err := json.Marshal(config)
	if err != nil || len(b) > maxAutomationFile {
		return "", errors.New("自动化规则配置过大")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".automation-*")
	if err != nil {
		return "", errAutomationWrite
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if errors.Join(err, f.Close()) != nil {
		os.Remove(f.Name())
		return "", errAutomationWrite
	}
	return f.Name(), nil
}

// Change only the live bucket; SQLite remains the authority for the user's
// regular limit, including when edited in the middle of an active schedule.
func (a *automationState) installLocked(config automation.Config) error {
	next := config.ActiveSchedule(a.now())
	var rate int64
	if next >= 0 {
		rate = config.Schedules[next].SpeedLimit
	}
	if (a.active >= 0) != (next >= 0) || a.active >= 0 && a.config.Schedules[a.active].SpeedLimit != rate {
		if err := a.manager.SetScheduledLimit(rate, next >= 0); err != nil {
			return err
		}
	}
	a.config, a.active = config, next
	return nil
}

func (s *TaskService) startAutomation(dir string) (func(), error) {
	return s.startAutomationWithClock(dir, time.Now)
}

func (s *TaskService) startAutomationWithClock(dir string, now func() time.Time) (func(), error) {
	if s.manager == nil || !filepath.IsAbs(dir) {
		return nil, errAutomationUnavailable
	}
	a := &automationState{path: filepath.Join(dir, "automation.json"), manager: s.manager, now: now, active: -1, sizes: make(map[[32]byte]resolvedSize)}
	config, err := loadAutomation(a.path)
	if err != nil {
		return nil, err
	}
	if err := a.installLocked(config); err != nil {
		return nil, err
	}
	s.automation = a
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			// Align to wall-clock minute boundaries but resample after sleep,
			// DST changes and clock adjustments without waiting a full minute.
			now := a.now()
			timer := time.NewTimer(min(15*time.Second, now.Truncate(time.Minute).Add(time.Minute).Sub(now)))
			select {
			case <-stop:
				timer.Stop()
				return
			case <-timer.C:
				a.mu.Lock()
				if err := a.installLocked(a.config); err != nil {
					slog.Warn("无法切换分时限速", "error", err)
				}
				a.mu.Unlock()
			}
		}
	}()
	return sync.OnceFunc(func() {
		close(stop)
		<-done
		a.mu.Lock()
		defer a.mu.Unlock()
		a.closed = true
		clear(a.sizes)
		if a.active >= 0 {
			if err := a.manager.SetScheduledLimit(0, false); err != nil {
				slog.Warn("无法恢复常规限速", "error", err)
			}
		}
	}), nil
}

func (a *automationState) viewLocked() AutomationView {
	return AutomationView{Config: a.config.Clone(), Active: a.active, RegularLimit: a.manager.RegularSpeedLimit()}
}

func (s *TaskService) GetAutomation() (AutomationView, error) {
	a := s.automation
	if a == nil {
		return AutomationView{}, errAutomationUnavailable
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return AutomationView{}, errAutomationUnavailable
	}
	if err := a.installLocked(a.config); err != nil {
		return AutomationView{}, err
	}
	return a.viewLocked(), nil
}

func (s *TaskService) SaveAutomation(input automation.Config) (AutomationView, error) {
	a := s.automation
	if a == nil {
		return AutomationView{}, errAutomationUnavailable
	}
	config, err := input.Normalize()
	if err != nil {
		return AutomationView{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return AutomationView{}, errAutomationUnavailable
	}
	tmp, err := stageAutomation(a.path, config)
	if err != nil {
		return AutomationView{}, err
	}
	defer os.Remove(tmp)
	previous := a.config
	if err := a.installLocked(config); err != nil {
		return AutomationView{}, err
	}
	if err := os.Rename(tmp, a.path); err != nil {
		return AutomationView{}, errors.Join(errAutomationWrite, a.installLocked(previous))
	}
	return a.viewLocked(), nil
}
