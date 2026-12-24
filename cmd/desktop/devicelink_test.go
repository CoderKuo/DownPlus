package main

import (
	"path/filepath"
	"testing"
	"time"

	"downplus/internal/core"
	"downplus/internal/devicelink"
	"downplus/internal/storage"
	"downplus/internal/task"
)

func TestDeviceLinkIsolatedDesktop(t *testing.T) {
	sh := isolatedShell(t)
	initial := sh.current()
	db, err := storage.Open(filepath.Join(initial.Directory, "link.db"))
	if err != nil {
		t.Fatal(err)
	}
	// Real scheduler and temporary SQLite store, no external download.
	m, err := core.New(db, compactTestEngine{}, initial.Directory, nil)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	defer m.Close()
	sh.manager = m
	s := &TaskService{manager: m, shell: sh}
	if s.DeviceLinkStatus().Active || s.DeviceLinkSend("a") == nil || s.DeviceLinkDecide("fake", true) == nil || s.DeviceLinkApprove("fake", devicelink.Permissions{Tasks: true}) == nil {
		t.Fatal("implicit session")
	}
	clipboard := "untouched"
	apply := func(r devicelink.Request) error {
		return s.applyDeviceRequest(r, func(text string) bool { clipboard = text; return true })
	}
	for _, r := range []devicelink.Request{
		{Kind: "handoff", URL: "https://127.0.0.1/file.zip"}, {Kind: "handoff", URL: "https://example.test/a?private=1"},
		{Kind: "directory", Text: "other"}, {Kind: "concurrency", Value: 17}, {Kind: "speedLimit", Value: 1}, {Kind: "delete"},
	} {
		if apply(r) == nil {
			t.Fatalf("accepted %s", r.Kind)
		}
	}
	if err := apply(devicelink.Request{Kind: "handoff", URL: "https://example.test/archive.zip"}); err != nil {
		t.Fatal(err)
	}
	snap := m.List()
	if len(snap.Tasks) != 1 || snap.Tasks[0].Status != task.Paused || snap.Tasks[0].Directory != initial.Directory ||
		snap.Tasks[0].StartAt != 0 || !snap.Tasks[0].SameOriginOnly || snap.Tasks[0].URL != "https://example.test/archive.zip" {
		t.Fatal("handoff did not create one paused local task")
	}
	if got := s.deviceLinkTasks(); len(got) != 1 || got[0].Status != "paused" {
		t.Fatal("missing summary")
	}
	if apply(devicelink.Request{Kind: "pause", TaskID: snap.Tasks[0].ID}) == nil {
		t.Fatal("stale operation")
	}
	if apply(devicelink.Request{Kind: "concurrency", Value: 3}) != nil || apply(devicelink.Request{Kind: "speedLimit", Value: 4096}) != nil {
		t.Fatal("approved settings failed")
	}
	initial.Concurrency = 3
	if sh.current() != initial || m.List().Concurrency != 3 || m.List().GlobalSpeedLimit != 4096 || clipboard != "untouched" {
		t.Fatal("unrelated settings changed")
	}
	if apply(devicelink.Request{Kind: "clipboard", Text: "copy only this"}) != nil || clipboard != "copy only this" {
		t.Fatal("mock clipboard write failed")
	}
	for _, transition := range []struct {
		kind string
		want task.Status
	}{{"resume", task.Downloading}, {"pause", task.Paused}} {
		if err := apply(devicelink.Request{Kind: transition.kind, TaskID: snap.Tasks[0].ID}); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for m.List().Tasks[0].Status != transition.want {
			if time.Now().After(deadline) {
				t.Fatalf("missing scheduler transition to %v", transition.want)
			}
			time.Sleep(5 * time.Millisecond)
		}
		current := m.List().Tasks[0]
		view := s.deviceLinkTasks()
		if len(view) != 1 || view[0] != (devicelink.Summary{
			ID: current.ID, Status: string(transition.want), Downloaded: current.Downloaded, Total: current.Total, Speed: current.Speed,
		}) {
			t.Fatal("summary not updated after reviewed action")
		}
	}
	s.closeDeviceLink()
	if _, err := s.DeviceLinkStart("fake"); err == nil {
		t.Fatal("shutdown guard lost")
	}
}
