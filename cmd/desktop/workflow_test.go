package main

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"downplus/internal/core"
	httpengine "downplus/internal/engine/http"
	"downplus/internal/storage"
	"downplus/internal/task"
)

func TestWorkflowScopeAndPersistence(t *testing.T) {
	dir := t.TempDir()
	s, _ := automationService(t, dir, time.Now)
	stop, err := s.startWorkflow(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	r := Workflow{Name: "archives", Extensions: []string{"zip"}, Steps: []WorkflowStep{{Kind: "verify"}, {Kind: "extract"}}, Enabled: true}
	for _, bad := range []Workflow{{Name: "bad", Steps: r.Steps}, {Name: "bad", Extensions: []string{"*"}, Steps: r.Steps}, {Name: "bad", Extensions: []string{"pdf"}, Steps: r.Steps},
		{Name: "bad", Extensions: r.Extensions, Steps: []WorkflowStep{{Kind: "move", Value: "../"}}},
		{Name: "bad", Extensions: r.Extensions, Steps: []WorkflowStep{{Kind: "rename", Value: "{name}.exe"}}},
		{Name: "bad", Extensions: r.Extensions, Steps: []WorkflowStep{{Kind: "run"}}},
		{Name: "bad", Extensions: r.Extensions, Steps: []WorkflowStep{{Kind: "verify"}, {Kind: "verify"}}}} {
		if _, err := s.SaveWorkflows([]Workflow{bad}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if _, err := s.SaveWorkflows([]Workflow{r}); err != nil {
		t.Fatal(err)
	}
	stop()
	stop2, err := s.startWorkflow(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop2)
	v, err := s.GetWorkflows()
	if err != nil || !reflect.DeepEqual(v.Rules, []Workflow{r}) || !s.workflow.enabled.Load() {
		t.Fatal(v, err)
	}
	v.Rules[0].Enabled = false
	if _, err := s.SaveWorkflows(v.Rules); err != nil {
		t.Fatal(err)
	}
	rules, err := loadWorkflows(s.workflow.path)
	if err != nil || rules[0].Enabled || s.workflow.enabled.Load() {
		t.Fatal(rules, err)
	}
	if err := os.WriteFile(s.workflow.path, []byte(`[{"unknown":true}]`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadWorkflows(s.workflow.path); err == nil {
		t.Fatal("accepted unknown config")
	}
}

func TestWorkflowCollectOnce(t *testing.T) {
	w := workflowState{ctx: context.Background(), claimed: map[string]bool{}}
	r := Workflow{Name: "first", Enabled: true, Extensions: []string{"tar.gz"}, Steps: []WorkflowStep{{Kind: "verify"}}}
	old := task.Task{ID: "old", Input: task.Input{Name: "archive.tar.gz"}, Status: task.Completed, Trashed: true}
	w.install([]Workflow{r, {Name: "next", Enabled: true, Extensions: []string{"gz"}}}, []task.Task{old})
	old.Trashed = false
	fresh := old
	fresh.ID = "fresh"
	fresh.Name = "new.TAR.GZ"
	bt := fresh
	bt.ID = "bt"
	bt.BT = &task.TorrentInfo{}
	miss := fresh
	miss.ID = "other"
	miss.Name = "note.gzip"
	w.collect([]task.Task{old, fresh, bt, miss})
	fresh.Revision++
	w.collect([]task.Task{fresh})
	if len(w.pending) != 1 || w.pending[0].id != "fresh" || w.pending[0].rule.Name != "first" {
		t.Fatal(w.pending)
	}
	w.install([]Workflow{}, []task.Task{fresh})
	if w.pending[0].ctx.Err() == nil {
		t.Fatal("deleted workflow still active")
	}
}

func TestWorkflowDownload(t *testing.T) {
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	f, err := archive.Create("item.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("result")); err != nil {
		t.Fatal(err)
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "file.zip", time.Time{}, bytes.NewReader(data.Bytes()))
	}))
	defer srv.Close()
	for _, failure := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordered", true: "conflict"}[failure], func(t *testing.T) {
			dir, dest, nas := t.TempDir(), t.TempDir(), t.TempDir()
			db, err := storage.Open(filepath.Join(dir, "tasks.db"))
			if err != nil {
				t.Fatal(err)
			}
			s := &TaskService{shell: &desktopShell{notices: make(chan int, 4), ctx: context.Background()}}
			s.shell.config.Store(&Settings{Notifications: true})
			m, err := core.New(db, httpengine.New(), dir, func(d core.Delta) { s.workflowProgress(d); s.aftercareProgress(d) })
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close()
			s.manager = m
			stopA, err := s.startAftercare(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer stopA()
			if _, err := s.SetAutoExtract(true); err != nil {
				t.Fatal(err)
			}
			stop, err := s.startWorkflow(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			rule := Workflow{Name: "archives", Enabled: true, NotifyFailure: true, Extensions: []string{"zip"}, Steps: []WorkflowStep{{Kind: "verify"}, {Kind: "rename", Value: "new-{name}{ext}"}, {Kind: "extract"}, {Kind: "move", Value: dest}, {Kind: "sync", Value: nas}}}
			if _, err = s.SaveWorkflows([]Workflow{rule}); err != nil {
				t.Fatal(err)
			}
			name := "new-file.zip"
			if failure {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := m.Create(task.Input{URL: srv.URL + "/file.zip"}); err != nil {
				t.Fatal(err)
			}
			deadline := time.After(10 * time.Second)
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			var run WorkflowRun
			for run.Status == "" || run.Status == "running" {
				select {
				case <-deadline:
					t.Fatal("no workflow result", m.List(), run)
				case <-ticker.C:
				}
				v, _ := s.GetWorkflows()
				if len(v.Recent) != 0 {
					run = v.Recent[0]
				}
			}
			if failure {
				if run.Status != "failed" || run.Problem != "conflict" || run.Step != 2 {
					t.Fatal(run)
				}
				if b, _ := os.ReadFile(filepath.Join(dir, name)); string(b) != "keep" {
					t.Fatal("overwrote existing file")
				}
				select {
				case n := <-s.shell.notices:
					if n != workflowFailureNotice {
						t.Fatal(n)
					}
				default:
					t.Fatal("missing failure notification")
				}
				if _, err := os.Stat(filepath.Join(dest, name)); !os.IsNotExist(err) {
					t.Fatal("continued after failure")
				}
			} else {
				if run.Status != "done" || run.Step != 5 {
					t.Fatal(run)
				}
				if b, _ := os.ReadFile(filepath.Join(dir, name+".extracted", "item.txt")); string(b) != "result" {
					t.Fatal("wrong extraction result")
				}
				for _, d := range []string{dest, nas} {
					if b, _ := os.ReadFile(filepath.Join(d, name)); !bytes.Equal(b, data.Bytes()) {
						t.Fatal("missing result", d)
					}
				}
				if m.List().Tasks[0].Path() != filepath.Join(dest, name) {
					t.Fatal("task path not updated")
				}
			}
			stop()
			stopA()
			if _, err := os.Stat(filepath.Join(dir, "file.zip.extracted")); !os.IsNotExist(err) {
				t.Fatal("automatic extraction bypassed workflow")
			}
			if v, _ := s.GetWorkflows(); len(v.Recent) != 1 {
				t.Fatal("duplicate run", v)
			}
		})
	}
}
