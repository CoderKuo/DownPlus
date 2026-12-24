package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/automation"
	"downplus/internal/core"
	"downplus/internal/desktopapp"
	"downplus/internal/plugins"
	"downplus/internal/runtimeapp"
	"downplus/internal/storage"
	"downplus/internal/task"
)

// The manager has no network engine. Only paused downloads are ever created.
func automationService(t *testing.T, dir string, now func() time.Time) (*TaskService, func()) {
	t.Helper()
	store, err := storage.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := core.New(store, nil, dir, nil)
	if err != nil {
		store.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	s := &TaskService{manager: m, shell: &desktopShell{}}
	s.shell.config.Store(&Settings{Directory: dir})
	closeAutomation, err := s.startAutomationWithClock(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeAutomation)
	return s, closeAutomation
}

func TestAutomationDesktopRestart(t *testing.T) {
	dir := t.TempDir()
	monday := time.Date(2025, 1, 6, 23, 0, 0, 0, time.UTC)
	var minutes atomic.Int64
	now := func() time.Time { return monday.Add(time.Duration(minutes.Load()) * time.Minute) }
	s, stop := automationService(t, dir, now)
	if _, err := os.Stat(s.automation.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("startup wrote defaults", err)
	}
	if err := s.SetGlobalSpeedLimit(8192); err != nil {
		t.Fatal(err)
	}
	config := automation.Config{Schedules: []automation.Schedule{{Weekdays: []int{1}, Start: "22:00", End: "02:00", SpeedLimit: 1024, Enabled: true}}}
	if v, err := s.SaveAutomation(config); err != nil || v.Active != 0 || v.RegularLimit != 8192 || s.List().GlobalSpeedLimit != 1024 {
		t.Fatal("no schedule override", v, err)
	}
	if err := s.SetGlobalSpeedLimit(16384); err != nil || s.List().GlobalSpeedLimit != 1024 {
		t.Fatal("manual edit disturbed active limit", err)
	}
	stop()
	stop()
	if s.List().GlobalSpeedLimit != 16384 {
		t.Fatal("shutdown didn't restore new base")
	}
	if _, err := s.SaveAutomation(automation.Config{}); err == nil {
		t.Fatal("closed service allowed a write")
	}
	if err := s.manager.Close(); err != nil {
		t.Fatal(err)
	}
	minutes.Store(120)
	s, stop = automationService(t, dir, now)
	if s.List().GlobalSpeedLimit != 1024 || s.manager.RegularSpeedLimit() != 16384 {
		t.Fatal("wrong speed after reboot inside window")
	}
	minutes.Store(180)
	if v, err := s.GetAutomation(); err != nil || v.Active != -1 || s.List().GlobalSpeedLimit != 16384 {
		t.Fatal("didn't restore at exclusive end", v, err)
	}
	minutes.Store(0)
	config.Schedules[0].SpeedLimit = 0
	if v, err := s.SaveAutomation(config); err != nil || v.Active != 0 || s.List().GlobalSpeedLimit != 0 {
		t.Fatal("temporary unlimited", v, err)
	}
	config.Schedules[0].Enabled = false
	if _, err := s.SaveAutomation(config); err != nil || s.List().GlobalSpeedLimit != 16384 {
		t.Fatal("disabled window kept override", err)
	}
	config.Schedules[0].Enabled = true
	if _, err := s.SaveAutomation(config); err != nil {
		t.Fatal(err)
	}
	stop()
	if err := s.manager.Close(); err != nil {
		t.Fatal(err)
	}
	minutes.Store(181)
	s, _ = automationService(t, dir, now)
	if s.List().GlobalSpeedLimit != 16384 {
		t.Fatal("lost base outside schedule on reboot")
	}
}

func TestAutomationDesktopPreviewAndCreate(t *testing.T) {
	dir, dest := t.TempDir(), t.TempDir()
	var offset atomic.Int64
	now := func() time.Time { return time.Unix(offset.Load(), 0) }
	s, stop := automationService(t, dir, now)
	config := automation.Config{
		Sites: []automation.Rule{{Domain: "example.test", Enabled: true, Action: automation.Action{SpeedLimit: 4096, Directory: dest}}},
		Rules: []automation.Rule{{Name: "large", Enabled: true, Extensions: []string{"ZIP"}, MinBytes: 1024, Action: automation.Action{MaxConnections: 16, SpeedLimit: 1024, Priority: -1}}},
	}
	if _, err := s.SaveAutomation(config); err != nil {
		t.Fatal(err)
	}
	in := task.Input{URL: "https://example.test/a.zip?token=secret", Directory: dir, StartPaused: true}
	check := func(input task.Input, size int64, matched bool) {
		t.Helper()
		preview, err := s.PreviewAutomation(input, size)
		if err != nil || len(preview.Steps) != 2 || (preview.Steps[0].State == "matched") != matched {
			t.Fatal("preview", preview, err)
		}
		got, err := s.applyRules(input, dir, size)
		if err != nil || got.Directory != dest || got.SpeedLimit != preview.Action.SpeedLimit || got.MaxConnections != preview.Action.MaxConnections || got.Priority != preview.Action.Priority || got.StartPaused != input.StartPaused || got.URL != input.URL {
			t.Fatal("preview drift", got, preview, err)
		}
	}
	check(in, -1, false)
	check(in, 1024, true)
	check(in, -1, false) // Sample sizes never prime the cache.
	res := desktopapp.Resolution{Kind: "http", Size: 4096}
	s.rememberResolution(in.URL, res, nil)
	check(in, -1, true)
	other := in
	other.URL += "2"
	check(other, -1, false)
	s.rememberResolution(in.URL, res, errors.New("HEAD unavailable"))
	check(in, -1, false)
	s.rememberResolution(in.URL, res, nil)
	offset.Store(int64(resolutionLifetime / time.Second))
	check(in, -1, false)
	s.rememberResolution(in.URL, res, nil)
	if len(s.List().Tasks) != 0 {
		t.Fatal("preview created a task")
	}
	if err := s.CreateBatch([]task.Input{in, other}); err != nil {
		t.Fatal(err)
	}
	if len(s.List().Tasks) != 2 {
		t.Fatal("batch did not enqueue both items")
	}
	for _, record := range s.List().Tasks {
		if record.Status != task.Paused || record.Directory != dest || record.URL == in.URL && (record.MaxConnections != 16 || record.Priority != -1 || record.SpeedLimit != 1024) || record.URL == other.URL && (record.MaxConnections != 0 || record.SpeedLimit != 4096) {
			t.Fatal("unexpected prepared task", record)
		}
	}
	b, err := os.ReadFile(s.automation.path)
	if err != nil || strings.Contains(string(b), "secret") {
		t.Fatal("config leaked URL", err)
	}
	stop()
	if err := s.manager.Close(); err != nil {
		t.Fatal(err)
	}
	s, _ = automationService(t, dir, now)
	check(in, -1, false)
}

type automationTransport struct{ requests int }

func (tr *automationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.requests++
	if req.Method != http.MethodHead || req.URL.Host != "files.test" {
		return nil, errors.New("unexpected request")
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody, ContentLength: 4096}, nil
}

func TestAutomationExplicitResolve(t *testing.T) {
	dir := t.TempDir()
	s, _ := automationService(t, dir, time.Now)
	s.shell.config.Store(&Settings{Directory: dir, AutoCategory: true})
	pl, err := plugins.NewWithTrust(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer pl.Close()
	transport := &automationTransport{}
	s.runtime = &desktopapp.Desktop{Plugins: pl, App: &runtimeapp.App{DataDir: dir, Client: &http.Client{Transport: transport}}}
	cfg := automation.Config{Rules: []automation.Rule{{Enabled: true, Name: "small", MaxBytes: 4096, Action: automation.Action{Priority: 1}}}}
	if _, err := s.SaveAutomation(cfg); err != nil {
		t.Fatal(err)
	}
	in := task.Input{URL: "https://files.test/report.pdf", StartPaused: true}
	preview, err := s.PreviewAutomation(in, -1)
	if err != nil || preview.Steps[0].State != "unknown" || preview.Action.Directory != filepath.Join(dir, category("report.pdf")) || transport.requests != 0 {
		t.Fatal("preview must remain local", preview, err)
	}
	if _, err := os.Stat(preview.Action.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview created a directory", err)
	}
	if result, err := s.Resolve(t.Context(), in.URL); err != nil || result.Size != 4096 || transport.requests != 1 {
		t.Fatal("explicit resolution failed", result, err)
	}
	if err := s.Create(in); err != nil {
		t.Fatal(err)
	}
	got := s.List().Tasks
	if len(got) != 1 || got[0].Priority != 1 || got[0].Directory != preview.Action.Directory || transport.requests != 1 {
		t.Fatal("resolution not reused by task creation", got, transport.requests)
	}
}

func TestAutomationDesktopInvalidOrUnwritable(t *testing.T) {
	dir := t.TempDir()
	s, _ := automationService(t, dir, func() time.Time { return time.Date(2025, 1, 6, 11, 0, 0, 0, time.UTC) })
	cfg := automation.Config{Schedules: []automation.Schedule{{Weekdays: []int{1}, Start: "10:00", End: "13:00", SpeedLimit: 2048, Enabled: true}}}
	if _, err := s.SaveAutomation(cfg); err != nil {
		t.Fatal(err)
	}
	view, err := s.GetAutomation()
	if err != nil {
		t.Fatal(err)
	}
	view.Config.Schedules[0].Weekdays[0] = 0
	view.Config.Schedules[0].SpeedLimit = 0
	if live, err := s.GetAutomation(); err != nil || live.Active != 0 || live.Config.Schedules[0].SpeedLimit != 2048 {
		t.Fatal("unsaved edits affected scheduler", live, err)
	}
	cfg.Schedules[0].End = "10:00"
	if _, err := s.SaveAutomation(cfg); err == nil {
		t.Fatal("invalid schedule saved")
	}
	if saved, err := loadAutomation(s.automation.path); err != nil || saved.Schedules[0].End != "13:00" {
		t.Fatal("previous config was lost", saved, err)
	}
	if err := os.Remove(s.automation.path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(s.automation.path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveAutomation(automation.Config{}); err == nil || s.List().GlobalSpeedLimit != 2048 {
		t.Fatal("failed save changed active limit", err)
	}
	if v, err := s.GetAutomation(); err != nil || len(v.Config.Schedules) != 1 {
		t.Fatal("failed save changed config", v, err)
	}
	if _, err := loadAutomation(s.automation.path); err == nil {
		t.Fatal("directory read as config")
	}
	invalid := filepath.Join(dir, "invalid.json")
	for _, text := range []string{"null", `{"rules":[],"unknown":true}`, "{} {}", "{"} {
		if err := os.WriteFile(invalid, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadAutomation(invalid); err == nil {
			t.Errorf("accepted %s", text)
		}
	}
}
