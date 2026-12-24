package fleet

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/control/protocol"
	"downplus/internal/task"
)

func relayTask() task.Task {
	return task.Task{ID: "local", Revision: 7, Status: task.Paused, Input: task.Input{
		Name: "daily.zip", URL: "https://files.example.org/dist/package.zip", Directory: "not-for-transfer",
		Policy: task.Strict, SpeedLimit: 4096, Priority: 1,
	}, Error: "local-error", Downloaded: 1234}
}

func TestRelayReviewAndPayload(t *testing.T) {
	f := openTest(t, t.TempDir())
	local := relayTask()
	local.Checkpoint.Resource.Effective = "https://private.example/hidden?signature=secret"
	get := func(id string) (task.Task, error) {
		if id != local.ID {
			t.Fatal("not the selected local task")
		}
		return local, nil
	}
	var requests atomic.Int32
	n := testNode(t, f, "target", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		var in protocol.Create
		switch requests.Add(1) {
		case 1:
			in.Tasks = []protocol.Input{{URL: local.URL}}
		case 2:
			in.Tasks = []protocol.Input{{URL: "http://archive.example.org/manual.pdf", StartPaused: true}}
		default:
			t.Error("duplicate submission")
		}
		want, _ := json.Marshal(in)
		if r.Method != http.MethodPost || err != nil || string(body) != string(want) {
			t.Error("relay sent more than the URL and start mode, or the wrong source")
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(protocol.Created{IDs: []string{"remote"}})
	})
	other := testNode(t, f, "other", func(http.ResponseWriter, *http.Request) { t.Error("wrong relay target") })
	choices := RelaySources([]task.Task{local})
	if len(choices) != 1 || choices[0].ID != local.ID || choices[0].Host != "files.example.org" {
		t.Fatal("missing local task")
	}
	in := RelayRequest{TaskID: local.ID, Version: choices[0].Version}
	local.Revision++ // A progress checkpoint must not invalidate a selection.
	local.Downloaded++
	preview, err := f.PreviewRelay(n.ID, in, get)
	if err != nil || preview.NodeID != n.ID || preview.Name != local.Name || preview.Paused || preview.ID == "" {
		t.Fatal("unexpected preview", err)
	}
	bridge, _ := json.Marshal([]any{choices, preview})
	for _, secret := range []string{local.URL, local.Directory, local.Error, "package.zip", "private.example", "secret", f.sessions[n.ID].token} {
		if strings.Contains(string(bridge), secret) {
			t.Fatal("private data crossed the bridge")
		}
	}
	if err := f.ResolveRelay(t.Context(), other.ID, preview.ID, true, get); err != errReview {
		t.Fatal("review usable for a different node")
	}
	if requests.Load() != 0 {
		t.Fatal("sent before confirmation")
	}
	if err := f.ResolveRelay(t.Context(), n.ID, preview.ID, true, get); err != nil {
		t.Fatal(err)
	}
	if err := f.ResolveRelay(t.Context(), n.ID, preview.ID, true, get); err != errReview {
		t.Fatal("confirmation replayed")
	}
	manual := RelayRequest{URL: " http://archive.example.org/manual.pdf ", Paused: true}
	preview, err = f.PreviewRelay(n.ID, manual, nil)
	if err != nil || preview.Name != "manual.pdf" || !preview.Paused {
		t.Fatal("manual preview", err)
	}
	if err := f.ResolveRelay(t.Context(), n.ID, preview.ID, true, nil); err != nil || requests.Load() != 2 {
		t.Fatal("manual relay", err)
	}
}

func TestRelayRefusesPrivateAndUnsupportedSources(t *testing.T) {
	f := openTest(t, t.TempDir())
	n := testNode(t, f, "target", func(http.ResponseWriter, *http.Request) { t.Error("unsafe request sent") })
	for i, raw := range []string{
		"https://user:pass@example.org/a", "https://example.org/a?x=1", "https://example.org/a?", "https://example.org/a#key",
		"https://example.org/%74oken/x", "https://example.org/a%3Fsignature", "https://example.org/a%253Fkey", "https://example.org/session/123",
		"https://example.org/" + testToken(), "https://private.example.org/a", "https://example.org/a.m3u8", "ftp://example.org/a",
		"http://10.0.0.1/a", "http://127.0.0.1/a", "http://[::1]/a", "https://printer.local/a", "http://198.18.0.1/data",
	} {
		if _, err := f.PreviewRelay(n.ID, RelayRequest{URL: raw}, nil); err != errLink {
			t.Fatalf("unsafe manual link at %d", i)
		}
		if err := f.Create(t.Context(), n.ID, raw, false); err != errLink {
			t.Fatalf("legacy submission bypassed rules at %d", i)
		}
		local := relayTask()
		local.URL = raw
		if len(RelaySources([]task.Task{local})) != 0 {
			t.Fatalf("unsafe source at %d", i)
		}
	}
	for _, mutate := range []func(*task.Task){
		func(t *task.Task) { t.Trashed = true }, func(t *task.Task) { t.Username = "a" },
		func(t *task.Task) { t.HostKey = "a" }, func(t *task.Task) { t.PluginID = "plugin" },
		func(t *task.Task) { t.SourceURL = "sensitive" }, func(t *task.Task) { t.Name = "../secret" },
		func(t *task.Task) { t.Mirrors = []string{"https://example.org/file?sig=123"} },
		func(t *task.Task) { t.Issue = "auth" }, func(t *task.Task) { t.SameOriginOnly = true },
	} {
		local := relayTask()
		mutate(&local)
		if len(RelaySources([]task.Task{local})) != 0 {
			t.Fatal("private source shown in picker")
		}
		if _, err := f.PreviewRelay(n.ID, RelayRequest{TaskID: local.ID, Version: sourceVersion(local)}, func(string) (task.Task, error) { return local, nil }); err != errSource {
			t.Fatal("private source selectable by ID")
		}
	}
}

func TestRelayRejectsStaleAndCancelledReviews(t *testing.T) {
	f := openTest(t, t.TempDir())
	n := testNode(t, f, "target", func(http.ResponseWriter, *http.Request) { t.Error("stale request sent") })
	local := relayTask()
	get := func(string) (task.Task, error) { return local, nil }
	in := RelayRequest{TaskID: local.ID, Version: sourceVersion(local)}
	start := func() string {
		t.Helper()
		preview, err := f.PreviewRelay(n.ID, in, get)
		if err != nil {
			t.Fatal(err)
		}
		return preview.ID
	}
	confirm := func(id string, want error) {
		t.Helper()
		if err := f.ResolveRelay(t.Context(), n.ID, id, true, get); !errors.Is(err, want) {
			t.Fatalf("expected %v, got %v", want, err)
		}
	}
	if _, err := f.PreviewRelay(n.ID, RelayRequest{TaskID: local.ID, URL: local.URL, Version: sourceVersion(local)}, get); err != errSource {
		t.Fatal("two sources allowed")
	}
	if _, err := f.PreviewRelay(n.ID, RelayRequest{TaskID: local.ID, Version: "stale"}, get); err != errSource {
		t.Fatal("stale selection")
	}
	first, second := start(), start()
	confirm(first, errReview)
	if err := f.ResolveRelay(t.Context(), n.ID, second, false, get); err != nil {
		t.Fatal(err)
	}
	confirm(second, errReview)
	id := start()
	local.URL = "https://files.example.org/new-file.zip"
	confirm(id, errSource)
	if _, err := f.PreviewRelay(n.ID, in, get); err != errSource {
		t.Fatal("source changed since picker opened")
	}
	in.Version = sourceVersion(local)
	id = start()
	local.Trashed = true
	confirm(id, errSource)
	local.Trashed = false
	id = start()
	f.sessions[n.ID].relay.expires = time.Now().Add(-time.Second)
	confirm(id, errReview)
	id = start()
	if _, err := f.SetToken(n.ID, testToken()); err != nil {
		t.Fatal(err)
	}
	confirm(id, errReview)
	if _, err := f.SetToken(n.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PreviewRelay(n.ID, in, get); err != errLocked {
		t.Fatal("disconnected target allowed")
	}
}
