package main

import (
	"os"
	"path/filepath"
	"testing"

	"downplus/internal/desktopapp"
	"downplus/internal/task"
)

func TestPortableProfileMovesWithExecutable(t *testing.T) {
	const version = "2.0.0-dev.2"
	root := t.TempDir()
	old, newDir := filepath.Join(root, "drive-A"), filepath.Join(root, "drive-B")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(old, 0700))
	exe := filepath.Join(old, "DownPlus.exe")
	must(os.WriteFile(exe, nil, 0600))
	p, err := portablePaths(version, exe)
	must(err)
	ordinary, err := chooseProfile(version, []string{"https://example.test/--portable"})
	must(err)
	wantParent, err := filepath.EvalSymlinks(old)
	must(err)
	if !p.portable || ordinary.portable || ordinary.dir == p.dir || ordinary.instance == p.instance || filepath.Dir(p.dir) != wantParent {
		t.Fatalf("unexpected profiles: ordinary=%+v portable=%+v; want portable parent %q", ordinary, p, wantParent)
	}
	if args := launchArguments([]string{"--portable", "https://example.test/"}, true); len(args) != 1 || args[0] != "https://example.test/" {
		t.Fatal(args)
	}
	must(p.prepare())
	d, err := desktopapp.Open(p.dir, p.downloads, nil)
	must(err)
	defer d.Close()
	must(d.Create(task.Input{URL: "https://example.test/file", StartPaused: true}))
	job := d.List().Tasks[0]
	must(os.WriteFile(job.Partial(), []byte("kept"), 0600))
	must(d.SetDirectory(p.downloads))
	must(d.SetGlobalSpeedLimit(4096))
	must(os.WriteFile(filepath.Join(p.dir, "settings.json"), []byte(`{"locale":"en-US"}`), 0600))
	must(d.Close())
	must(os.Rename(old, newDir))
	next, err := portablePaths(version, filepath.Join(newDir, "DownPlus.exe"))
	must(err)
	if p.instance == next.instance {
		t.Fatal("portable copies share a singleton")
	}
	must(next.prepare())
	must(next.prepare())
	restored, err := desktopapp.Open(next.dir, next.downloads, nil)
	must(err)
	defer restored.Close()
	v, err := restored.Get(job.ID)
	must(err)
	if v.Directory != next.downloads || restored.List().Directory != next.downloads || restored.List().GlobalSpeedLimit != 4096 || v.Status != task.Paused {
		t.Fatal(v)
	}
	body, err := os.ReadFile(v.Partial())
	must(err)
	if string(body) != "kept" {
		t.Fatal("lost partial")
	}
	cfg, err := loadShellSettings(filepath.Join(next.dir, "settings.json"), Settings{Directory: next.downloads, Concurrency: 3})
	must(err)
	if cfg.Locale != "en-US" {
		t.Fatal(cfg)
	}
	for _, part := range []string{"plugins", "plugin-data/plugins.db", "downplus.db"} {
		_, err := os.Stat(filepath.Join(next.dir, part))
		must(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old profile reopened")
	}
}

func TestPortableNeverFallsBackOrWritesIntegrations(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(bad, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := (profilePaths{dir: bad, portable: true}).prepare(); err == nil {
		t.Fatal("accepted occupied profile path")
	}
	sh := &desktopShell{}
	v := Settings{Directory: dir, Concurrency: 3, Locale: "zh-CN", Portable: true}
	sh.config.Store(&v)
	changed := v
	changed.Portable = false
	changed.Associations = true
	if err := sh.save(changed); err == nil {
		t.Fatal("portable mode escaped via settings")
	}
}
