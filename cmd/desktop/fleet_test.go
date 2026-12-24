package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"downplus/internal/control"
	"downplus/internal/control/protocol"
	"downplus/internal/core"
	"downplus/internal/fleet"
	"downplus/internal/storage"
	"downplus/internal/task"
)

func TestFleetDesktopRelayAndSearch(t *testing.T) {
	manager := func() *core.Manager {
		t.Helper()
		db, err := storage.Open(filepath.Join(t.TempDir(), "tasks.db"))
		if err != nil {
			t.Fatal(err)
		}
		m, err := core.New(db, nil, t.TempDir(), nil)
		if err != nil {
			db.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Close() })
		return m
	}
	local, remote := manager(), manager()
	s := &TaskService{manager: local, shell: &desktopShell{path: filepath.Join(t.TempDir(), "settings.json")}}
	defer s.closeFleet()
	const link = "https://files.example.org/releases/archive.zip"
	if err := local.Create(task.Input{URL: link, StartPaused: true, Name: "local.zip", SpeedLimit: 1024}); err != nil {
		t.Fatal(err)
	}
	if err := local.Create(task.Input{URL: link + "?signature=local-only", StartPaused: true, Name: "signed.zip"}); err != nil {
		t.Fatal(err)
	}
	if choices, err := s.FleetRelaySources(); err != nil || len(choices) != 0 {
		t.Fatal("offered local tasks without any target", err)
	}
	// The destination uses the real authenticated Daemon API. Only paused
	// downloads are created; no engine or external network is used.
	server := httptest.NewUnstartedServer(nil)
	origin := "http://" + server.Listener.Addr().String()
	token, err := protocol.LoadToken(filepath.Join(t.TempDir(), "test-access"), true)
	if err != nil {
		t.Fatal(err)
	}
	api, err := control.New(remote, &control.Events{}, origin, token, "")
	if err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = api
	server.Start()
	defer server.Close()
	n, err := s.FleetAdd("Test", "server", origin, token)
	if err != nil {
		t.Fatal(err)
	}
	choices, err := s.FleetRelaySources()
	if err != nil || len(choices) != 1 || choices[0].Name != "local.zip" {
		t.Fatal("unexpected local source list", err)
	}
	choice := choices[0]
	before, err := local.Get(choice.ID)
	if err != nil {
		t.Fatal(err)
	}
	review, err := s.FleetRelayPreview(n.ID, fleet.RelayRequest{TaskID: choice.ID, Version: choice.Version, Paused: true})
	if err != nil || len(remote.List().Tasks) != 0 {
		t.Fatal("preview changed destination", err)
	}
	if err := s.FleetRelayResolve(t.Context(), n.ID, review.ID, true); err != nil {
		t.Fatal(err)
	}
	tasks := remote.List().Tasks
	if len(tasks) != 1 || tasks[0].Name != "archive.zip" || tasks[0].URL != link || tasks[0].SpeedLimit != 0 || tasks[0].Status != task.Paused || tasks[0].ID == choice.ID {
		t.Fatal("relay did not create an independent download on destination")
	}
	original, err := local.Get(choice.ID)
	if err != nil || original.Revision != before.Revision || original.Status != task.Paused || len(local.List().Tasks) != 2 {
		t.Fatal("local task was changed", err)
	}
	found, err := s.FleetSearch(t.Context(), []string{n.ID}, "ZIP", "tasks")
	if err != nil || len(found) != 1 || len(found[0].Matches) != 1 || found[0].Matches[0].ID != tasks[0].ID {
		t.Fatal("could not find the remote download", err)
	}
	data, _ := json.Marshal([]any{choices, review, found})
	for _, private := range []string{link, token, "local-only", "signed.zip", "releases/", "directory"} {
		if strings.Contains(string(data), private) {
			t.Fatal("private data disclosed")
		}
	}
	files, err := s.FleetSearch(t.Context(), []string{n.ID}, "zip", "files")
	if err != nil || files[0].Count != 0 {
		t.Fatal("paused task presented as a downloaded file", err)
	}
	s.closeFleet()
	if _, err = s.FleetSearch(t.Context(), []string{n.ID}, "zip", "tasks"); err != fleet.ErrClosed {
		t.Fatal("session reopened after shutdown")
	}
}
