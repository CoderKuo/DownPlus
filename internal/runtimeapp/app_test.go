package runtimeapp

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	httpengine "downplus/internal/engine/http"
	"downplus/internal/storage"
	"downplus/internal/task"
)

func TestDaemonRootAndTransport(t *testing.T) {
	dbDir, root := t.TempDir(), t.TempDir()
	if _, err := OpenDaemon(dbDir, root, nil, http.DefaultClient); err == nil {
		t.Fatal("missing network guard")
	}
	client := &http.Client{Transport: http.DefaultTransport}
	db, err := storage.Open(filepath.Join(dbDir, "downplus.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetDirectory(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if a, err := OpenDaemon(dbDir, root, nil, client); err == nil {
		a.Close()
		t.Fatal("mixed databases")
	}
	e := daemonEngine{Engine: &httpengine.Engine{Client: client}, root: root}
	valid, err := task.New(task.Input{Directory: root, URL: "https://example.org/a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Prepare(context.Background(), valid); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*task.Task){
		func(x *task.Task) { x.Directory = dbDir }, func(x *task.Task) { x.ID = "../file" }, func(x *task.Task) { x.Name = "../file" }, func(x *task.Task) { x.HTTP3 = true }, func(x *task.Task) { x.Checkpoint.PartialPath = "elsewhere" }, func(x *task.Task) { x.URL = "sftp://remote/a" },
	} {
		x := valid
		change(&x)
		if _, err := e.Prepare(context.Background(), x); err == nil {
			t.Fatal("not rejected", x)
		}
	}
}
