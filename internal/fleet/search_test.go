package fleet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/control/protocol"
)

// Use a different token and origin for every node, including error fixtures.
func testNode(t *testing.T, f *Fleet, name string, handle http.HandlerFunc) Entry {
	t.Helper()
	token := testToken()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.URL.RequestURI() != "/api/tasks" || r.Header.Get("Cookie") != "" {
			t.Error("wrong node credentials, query or endpoint")
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		handle(w, r)
	}))
	t.Cleanup(srv.Close)
	node, err := f.Add(name, "nas", srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	return node
}

func TestSearchAuthorizedSnapshotsAndFileNames(t *testing.T) {
	f := openTest(t, t.TempDir())
	sensitive := testToken()
	var count atomic.Int32
	snapshot := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			if r.Method != "GET" || r.ContentLength != 0 || strings.Contains(strings.ToLower(fmt.Sprint(r.Header)), "report") {
				t.Error("search terms must remain local")
			}
			_ = json.NewEncoder(w).Encode(protocol.State{Snapshot: true, Tasks: []protocol.Task{
				{ID: "same", Name: name + "-REPORT.PDF", Status: "completed", Total: 7, Downloaded: 7, Issue: sensitive, SHA256: sensitive},
				{ID: "part", Name: "Report-part", Status: "downloading", Total: 7, Downloaded: 5},
				{ID: "incomplete", Name: "Report-bad", Status: "completed", Total: 7, Downloaded: 2},
				{ID: "other", Name: "other.pdf", Status: "completed"},
			}})
		}
	}
	a := testNode(t, f, "home", snapshot("home"))
	b := testNode(t, f, "work", snapshot("work"))
	locked := testNode(t, f, "locked", func(http.ResponseWriter, *http.Request) { t.Error("locked node contacted") })
	if _, err := f.SetToken(locked.ID, ""); err != nil {
		t.Fatal(err)
	}
	denied := testNode(t, f, "denied", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, sensitive, 403) })
	ids := []string{a.ID, locked.ID, denied.ID, b.ID, "removed"}
	groups, err := f.Search(t.Context(), ids, "  report ", "files")
	if err != nil || len(groups) != len(ids) || count.Load() != 2 {
		t.Fatal("unexpected search", err)
	}
	for i, id := range ids {
		if groups[i].NodeID != id || groups[i].Matches == nil {
			t.Fatalf("result order or empty slice at %d", i)
		}
	}
	for i, prefix := range map[int]string{0: "home", 3: "work"} {
		g := groups[i]
		if g.Error != "" || g.Count != 1 || len(g.Matches) != 1 || g.Matches[0].ID != "same" || !strings.HasPrefix(g.Matches[0].Name, prefix) {
			t.Fatal("file results mixed with other nodes or unfinished downloads")
		}
	}
	if groups[1].Error != "fleet.locked" || groups[2].Error != "fleet.forbidden" || groups[4].Error != "fleet.missing" {
		t.Fatal("missing partial failure details")
	}
	data, _ := json.Marshal(groups)
	if strings.Contains(string(data), sensitive) || strings.Contains(string(data), "sha256") || strings.Contains(string(data), a.Origin) {
		t.Fatal("search leaked private metadata")
	}
	groups, err = f.Search(t.Context(), []string{b.ID}, "report", "tasks")
	if err != nil || len(groups) != 1 || groups[0].Count != 3 || count.Load() != 3 {
		t.Fatal("task search omitted matches or ignored scope")
	}
}

func TestSearchGuardsAndResultLimit(t *testing.T) {
	f := openTest(t, t.TempDir())
	var count atomic.Int32
	n := testNode(t, f, "node", func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		var tasks []protocol.Task
		for i := range maxMatches + 1 {
			tasks = append(tasks, protocol.Task{ID: fmt.Sprint(i), Name: fmt.Sprintf("空白%d.txt", i), Status: "completed"})
		}
		_ = json.NewEncoder(w).Encode(protocol.State{Snapshot: true, Tasks: tasks})
	})
	for _, query := range []string{"   ", "a\u202eb", strings.Repeat("字", 257)} {
		if _, err := f.Search(t.Context(), []string{n.ID}, query, "files"); err != errSearch {
			t.Fatal("bad query accepted")
		}
	}
	for _, ids := range [][]string{nil, {n.ID, n.ID}, {n.ID, "../a"}, make([]string, maxNodes+1)} {
		if _, err := f.Search(t.Context(), ids, "a", "tasks"); err != errSearch {
			t.Fatal("bad scope accepted")
		}
	}
	if _, err := f.Search(t.Context(), []string{n.ID}, "a", "paths"); err != errSearch || count.Load() != 0 {
		t.Fatal("invalid request reached daemon")
	}
	groups, err := f.Search(t.Context(), []string{n.ID}, "空白", "files")
	if err != nil || len(groups[0].Matches) != maxMatches || groups[0].Count != maxMatches+1 {
		t.Fatal("missing zero-byte files, limit or total count")
	}
}

func TestSearchRejectsRotatedSession(t *testing.T) {
	f := openTest(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered := make(chan struct{})
	n := testNode(t, f, "before", func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-ctx.Done():
		case <-r.Context().Done():
		}
	})
	result := make(chan []SearchGroup, 1)
	go func() {
		groups, _ := f.Search(ctx, []string{n.ID}, "a", "tasks")
		result <- groups
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("search did not start")
	}
	if _, err := f.SetToken(n.ID, testToken()); err != nil {
		t.Fatal(err)
	}
	select {
	case groups := <-result:
		if len(groups) != 1 || groups[0].Error != "fleet.locked" || len(groups[0].Matches) != 0 {
			t.Fatal("stale session retained")
		}
	case <-ctx.Done():
		t.Fatal("token rotation failed to cancel search")
	}
}
