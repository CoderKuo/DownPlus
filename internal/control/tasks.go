package control

import (
	"cmp"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"downplus/internal/control/protocol"
	"downplus/internal/task"
)

const maxRecords = 10000

func view(t task.Task) protocol.Task {
	return protocol.Task{
		ID: t.ID, Name: t.Name, Status: string(t.Status), CreatedAt: t.CreatedAt, Revision: t.Revision,
		Downloaded: t.Downloaded, Total: t.Total, Speed: t.Speed, SpeedLimit: t.SpeedLimit,
		Connections: t.Connections, MaxConnections: t.MaxConnections, Policy: string(t.Policy),
		SHA256: t.SHA256, SHA512: t.SHA512, Issue: t.Issue, Priority: t.Priority, StartAt: t.StartAt,
	}
}

func views(tasks []task.Task) []protocol.Task {
	out := make([]protocol.Task, len(tasks))
	for i, t := range tasks {
		out[i] = view(t)
	}
	return out
}

func (a *API) snapshot() protocol.State {
	s := a.manager.List()
	tasks := views(s.Tasks)
	slices.SortFunc(tasks, func(x, y protocol.Task) int {
		return cmp.Or(cmp.Compare(y.CreatedAt, x.CreatedAt), cmp.Compare(x.ID, y.ID))
	})
	return protocol.State{Snapshot: true, Sequence: s.Sequence, GlobalSpeedLimit: s.GlobalSpeedLimit, Tasks: tasks}
}

func safeName(name string) bool {
	return filepath.IsLocal(name) && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, `:/\`) &&
		!strings.HasSuffix(strings.ToLower(name), ".downplus") && strings.IndexFunc(name, func(r rune) bool { return unicode.Is(unicode.Cf, r) || unicode.IsControl(r) }) == -1
}

// Check existing records too: a database from a different user interface or
// download volume must not confer permission to resume into that directory.
func allowedRecord(t task.Task, directory string) bool {
	return t.Directory == directory && safeName(t.Name) && validURL(t.URL) && !t.HTTP3 && !t.Trashed && t.Checkpoint.PartialPath == "" &&
		t.PluginID == "" && t.SourceURL == "" && t.Username == "" && len(t.Mirrors) == 0
}

func (a *API) create(w http.ResponseWriter, batch []protocol.Input) {
	if len(batch) < 1 || len(batch) > protocol.MaxBatch {
		fail(w, http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	before := a.manager.List()
	if before.Directory != a.directory || len(before.Tasks)+len(batch) > maxRecords {
		fail(w, http.StatusConflict)
		return
	}
	inputs := make([]task.Input, len(batch))
	for i, p := range batch {
		if !validURL(p.URL) || p.StartAt != 0 && (p.StartPaused || p.StartAt <= time.Now().UnixMilli()) {
			fail(w, http.StatusUnprocessableEntity)
			return
		}
		in := task.Input{URL: p.URL, Name: p.Name, Policy: task.Policy(p.Policy), SpeedLimit: p.SpeedLimit,
			ExpectedSHA256: p.ExpectedSHA256, ExpectedSHA512: p.ExpectedSHA512, MaxConnections: p.MaxConnections,
			Directory: before.Directory, Priority: p.Priority, StartPaused: p.StartPaused, StartAt: p.StartAt}
		t, err := task.New(in)
		if err != nil || !safeName(t.Name) {
			fail(w, http.StatusUnprocessableEntity)
			return
		}
		inputs[i] = in
	}
	if err := a.manager.CreateBatch(inputs); err != nil {
		fail(w, http.StatusConflict)
		return
	}
	known := make(map[string]bool, len(before.Tasks))
	for _, t := range before.Tasks {
		known[t.ID] = true
	}
	var ids []string
	for _, t := range a.manager.List().Tasks {
		if !known[t.ID] {
			ids = append(ids, t.ID)
		}
	}
	slices.Sort(ids)
	send(w, http.StatusCreated, protocol.Created{IDs: ids})
}

func (a *API) action(w http.ResponseWriter, p protocol.Action) {
	if (p.Action == "limit" || p.Action == "global-limit") != (p.SpeedLimit != nil) ||
		(p.Action == "connections") != (p.MaxConnections != nil) ||
		p.MaxConnections != nil && (*p.MaxConnections < 0 || *p.MaxConnections > task.MaxHTTPConnections) ||
		(p.Action == "priority") != (p.Priority != nil) || (p.Action == "policy") != (p.Policy != "") ||
		(p.Action == "update-url") != (p.URL != "") || (p.Action == "global-limit") != (p.ID == "") ||
		p.ID != "" && !protocol.ValidID(p.ID) || p.SpeedLimit != nil && !task.ValidSpeedLimit(*p.SpeedLimit) ||
		p.Policy != "" && !task.Policy(p.Policy).Valid() || p.URL != "" && !validURL(p.URL) {
		fail(w, http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.manager
	id := p.ID
	if id != "" {
		t, err := m.Get(id)
		if err != nil {
			fail(w, http.StatusNotFound)
			return
		}
		if !allowedRecord(t, a.directory) {
			fail(w, http.StatusForbidden)
			return
		}
	}
	var err error
	switch p.Action {
	case "pause":
		err = m.Pause(id)
	case "resume", "retry":
		err = m.Resume(id)
	case "cancel":
		err = m.Cancel(id)
	case "remove":
		err = m.Remove(id) // Records only. Never remove files via this API.
	case "recheck":
		err = m.Recheck(id)
	case "priority":
		err = m.SetPriority(id, *p.Priority)
	case "connections":
		err = m.SetMaxConnections(id, *p.MaxConnections)
	case "limit":
		err = m.SetSpeedLimit(id, *p.SpeedLimit)
	case "global-limit":
		err = m.SetGlobalSpeedLimit(*p.SpeedLimit)
	case "policy":
		err = m.SetPolicy(id, task.Policy(p.Policy))
	case "update-url":
		err = m.UpdateURL(id, p.URL)
	default:
		fail(w, http.StatusBadRequest)
		return
	}
	if err != nil {
		fail(w, http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
