package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"downplus/internal/control"
	"downplus/internal/control/protocol"
	"downplus/internal/runtimeapp"
)

func TestCLIThroughDaemon(t *testing.T) {
	file := filepath.Join(t.TempDir(), "secret")
	token, err := protocol.LoadToken(file, true)
	if err != nil {
		t.Fatal(err)
	}
	events := &control.Events{}
	app, err := runtimeapp.OpenDaemon(t.TempDir(), t.TempDir(), events.Publish, control.DownloadClient())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	srv := httptest.NewUnstartedServer(nil)
	api, err := control.New(app.Manager, events, "http://"+srv.Listener.Addr().String(), token, "")
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = api
	srv.Start()
	defer srv.Close()
	call := func(input string, args ...string) string {
		t.Helper()
		out := &bytes.Buffer{}
		flags := []string{"-server", srv.URL, "-token-file", file}
		if err := run(t.Context(), append(flags, args...), strings.NewReader(input), out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "secret") || strings.Contains(out.String(), token) || strings.Contains(out.String(), "example.org") {
			t.Fatal("output leaked input")
		}
		return strings.TrimSpace(out.String())
	}
	id := call("https://example.org/alpha?key=secret\n", "add", "-paused", "-name", "alpha.bin", "-connections", "64")
	planned := call("https://example.org/future", "add", "-at", "2099-01-01T12:00:00Z")
	if !strings.Contains(call("", "get", planned), "scheduled") {
		t.Fatal("future task not scheduled")
	}
	call("", "pause", planned)
	call("", "remove", planned)
	if !protocol.ValidID(id) {
		t.Fatal("missing ID")
	}
	batch := call("https://example.org/b?secret\n\nhttps://example.org/c", "batch", "-paused", "-connections", "32")
	if len(strings.Fields(batch)) != 2 {
		t.Fatal("missing batch IDs")
	}
	call("", "connections", id, "0")
	var reset protocol.Task
	if err := json.Unmarshal([]byte(call("", "get", id)), &reset); err != nil || reset.MaxConnections != 0 {
		t.Fatal("cannot restore auto", err)
	}
	call("", "connections", id, "64")
	call("", "limit", id, "2048")
	call("", "global-limit", "4096")
	call("", "priority", id, "1")
	call("", "policy", id, "strict")
	call("", "cancel", id)
	var task protocol.Task
	if err := json.Unmarshal([]byte(call("", "get", id)), &task); err != nil || task.MaxConnections != 64 || task.Priority != 1 || task.Policy != "strict" || task.Status != "cancelled" || task.SpeedLimit != 2048 {
		t.Fatal("changes missing", err)
	}
	if !strings.Contains(call("", "list"), "alpha.bin") {
		t.Fatal("task not listed")
	}
	call("", "remove", id)
	var result protocol.State
	if err := json.Unmarshal([]byte(call("", "-json", "list")), &result); err != nil || len(result.Tasks) != 2 || result.GlobalSpeedLimit != 4096 {
		t.Fatal("bad list", err)
	}
	for _, item := range result.Tasks {
		if item.MaxConnections != 32 {
			t.Fatalf("wrong batch connection cap: %d", item.MaxConnections)
		}
	}
}

func TestCLIBoundaries(t *testing.T) {
	for _, cap := range []string{"-1", "65"} {
		if _, err := parse([]string{"connections", "id", cap}, strings.NewReader("")); err == nil {
			t.Fatal("accepted invalid edit", cap)
		}
		if _, err := parse([]string{"add", "-connections", cap}, strings.NewReader("https://example.org/file")); err == nil {
			t.Fatalf("accepted invalid connection cap %s", cap)
		}
	}
	for _, args := range [][]string{{"remove", "../x"}, {"limit", "id", "-1"}, {"add", "https://example.org?secret"}, {"get", "id", "file"}, {"batch", "-name", "x"}, {"exec", "file"}, {"global-limit"}} {
		if _, err := parse(args, strings.NewReader("")); err == nil {
			t.Fatal("invalid args accepted")
		}
	}
	for _, input := range []string{"", "https://example.org/1\nhttps://example.org/2", strings.Repeat("x", protocol.MaxURL+1)} {
		if _, err := links(strings.NewReader(input), false); err == nil {
			t.Fatal("invalid stdin accepted")
		}
	}
	if _, err := links(strings.NewReader(strings.Repeat("x\n", 101)), true); err == nil {
		t.Fatal("unbounded batch")
	}
	var redirected atomic.Bool
	dest := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Store(true) }))
	defer dest.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL, http.StatusTemporaryRedirect)
	}))
	defer src.Close()
	file := filepath.Join(t.TempDir(), "access")
	if _, err := protocol.LoadToken(file, true); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-server", src.URL, "-token-file", file, "list"}, {"-server", src.URL, "list"}, {"-server", "http://example.org", "-token-file", file, "list"}} {
		if err := run(t.Context(), args, strings.NewReader(""), &bytes.Buffer{}); err == nil {
			t.Fatal("invalid target accepted")
		}
	}
	if redirected.Load() {
		t.Fatal("forwarded credentials on redirect")
	}
	for _, action := range []string{"pause", "resume", "retry", "cancel", "remove", "recheck", "update-url"} {
		cmd, err := parse([]string{action, "ID"}, strings.NewReader("https://example.org/new"))
		if err != nil || cmd.body.(protocol.Action).Action != action {
			t.Errorf("missing %s", action)
		}
	}
}
