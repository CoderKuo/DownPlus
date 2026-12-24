package main

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downplus/internal/core"
	"downplus/internal/task"
)

type fakeShellScheduler struct {
	dir  string
	n    int
	fail bool
}

func (m *fakeShellScheduler) SetDirectory(dir string) error {
	if m.fail {
		return errors.New("directory unavailable")
	}
	m.dir = dir
	return nil
}
func (m *fakeShellScheduler) SetConcurrency(n int) error { m.n = n; return nil }

func isolatedShell(t *testing.T) *desktopShell {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	forbid := func(bool) (undoChanges, error) { t.Fatal("unexpected OS change"); return nil, nil }
	sh := &desktopShell{
		ctx: ctx, cancel: cancel, manager: &fakeShellScheduler{dir: dir, n: 5},
		path: filepath.Join(dir, "settings.json"), autoStart: forbid, associations: forbid,
		ready: make(chan struct{}), input: make(chan desktopInput, 2), notices: make(chan int, 1),
		completed: map[string]bool{},
	}
	sh.config.Store(&Settings{Directory: dir, Concurrency: 5, Locale: "zh-CN"})
	t.Cleanup(sh.Close)
	return sh
}

func TestDesktopShellSettings(t *testing.T) {
	sh := isolatedShell(t)
	base := sh.current()
	got, err := loadShellSettings(sh.path, base)
	if err != nil || got != base || got.Tray || got.Notifications || got.AutoStart || got.Associations || got.Clipboard {
		t.Fatal("unexpected defaults", got, err)
	}
	if _, err := os.Stat(sh.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("startup modified settings")
	}
	for _, invalid := range []func(*Settings){
		func(v *Settings) { v.Directory = ".." }, func(v *Settings) { v.Concurrency = 0 }, func(v *Settings) { v.Concurrency = 17 },
		func(v *Settings) { v.Locale = "unknown" }, func(v *Settings) { v.UploadLimit = 1023 }, func(v *Settings) { v.UploadLimit = 10<<30 + 1 },
		func(v *Settings) { v.SeedRatio = -1 }, func(v *Settings) { v.SeedRatio = 10001 }, func(v *Settings) { v.SeedRatio = math.NaN() },
	} {
		v := base
		invalid(&v)
		if sh.save(v) == nil || sh.current() != base {
			t.Fatalf("bad setting accepted: %+v", v)
		}
	}
	v := base
	v.Concurrency, v.Directory, v.UploadLimit, v.SeedRatio, v.Locale = 16, t.TempDir(), 10<<30, 10000, "en-US"
	v.Clipboard, v.Notifications, v.AutoCategory = true, true, true
	if err := sh.save(v); err != nil {
		t.Fatal(err)
	}
	m := sh.manager.(*fakeShellScheduler)
	if sh.current() != v || m.dir != v.Directory || m.n != 16 {
		t.Fatal("settings not applied")
	}
	got, err = loadShellSettings(sh.path, base)
	v.Directory, v.Concurrency = base.Directory, base.Concurrency
	if err != nil || got != v {
		t.Fatal("desktop roundtrip / scheduler priority", got, err)
	}
	if err := os.WriteFile(sh.path, []byte(`{"clipboard":true,"autoStart":true,"locale":"invalid"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err = loadShellSettings(sh.path, base); err == nil || got != base {
		t.Fatal("unsafe partial settings applied")
	}
}

func TestDesktopShellRollback(t *testing.T) {
	sh := isolatedShell(t)
	m := sh.manager.(*fakeShellScheduler)
	var changes []string
	mock := func(name string) switchSetting {
		return func(enable bool) (undoChanges, error) {
			if !enable {
				t.Fatal("unexpected removal")
			}
			changes = append(changes, name)
			return undoChanges{func() error { changes = append(changes, "-"+name); return nil }}, nil
		}
	}
	sh.autoStart, sh.associations = mock("login"), mock("types")
	old := sh.current()
	old.Locale = "en-US"
	if err := sh.save(old); err != nil {
		t.Fatal(err)
	}
	v := old
	v.AutoStart, v.Associations, v.Clipboard = true, true, true
	v.Concurrency, v.Directory = 12, t.TempDir()
	m.fail = true
	if err := sh.save(v); err == nil {
		t.Fatal("failed scheduler committed")
	}
	if sh.current() != old || m.n != old.Concurrency || strings.Join(changes, ",") != "login,types,-types,-login" {
		t.Fatal("partial change", sh.current(), m, changes)
	}
	if got, err := loadShellSettings(sh.path, old); err != nil || got != old {
		t.Fatal("last good file was altered", got, err)
	}
	if files, err := os.ReadDir(old.Directory); err != nil || len(files) != 1 {
		t.Fatal("staged file left behind", files, err)
	}
}

func TestDesktopShellLaunch(t *testing.T) {
	hash := strings.Repeat("ab", 20)
	for _, link := range []string{"https://example.invalid/file?x=1&y=f%20g", "http://example.invalid/", "ftp://example.invalid/a", "ftps://example.invalid/b", "sftp://example.invalid/c", "magnet:?xt=urn:btih:" + hash} {
		if got := launchLink("downplus://add?url=" + url.QueryEscape(link)); got != link {
			t.Errorf("invalid deep link roundtrip: %q", got)
		}
	}
	if got := launchLink(hash); got != "magnet:?xt=urn:btih:"+hash {
		t.Fatal(got)
	}
	for _, arg := range []string{
		"--run", "file:///not-a-download.txt", "javascript:alert(1)", "https://user:p@example.invalid/", "https://example.invalid/\nfile", "https://example.invalid/\u202efile",
		"http://example.invalid:99999/f", "magnet:?dn=not-a-hash", "torrent://" + hash, "downplus://open?url=https://example.invalid/", "downplus://add?url=file:///a.torrent",
		"downplus://add?url=https://example.invalid/&name=x", "downplus://add?url=https://example.invalid/&url=other", "downplus://add?url=downplus://add?url=https://example.invalid/",
		"downplus://add?url=https://example.invalid/%0ahttps://example.invalid/", "https://example.invalid/" + strings.Repeat("x", maxLink),
	} {
		if got := launchLink(arg); got != "" {
			t.Errorf("unexpected candidate %q", got)
		}
	}
}

func TestDesktopShellColdStartAndSecondInstance(t *testing.T) {
	sh := isolatedShell(t)
	url := "https://example.invalid/resource"
	sh.launch([]string{url}, false)
	sh.Activate([]string{"app", "downplus://add?url=" + url})
	select {
	case <-sh.ready:
		t.Fatal("input released before UI ready")
	default:
	}
	svc := &TaskService{shell: sh}
	for range 2 {
		if _, err := svc.Settings(); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-sh.ready:
	default:
		t.Fatal("UI did not become ready")
	}
	if in := <-sh.input; in.text != url || in.show {
		t.Fatal("wrong first input", in)
	}
	if in := <-sh.input; in.text != url || !in.show {
		t.Fatal("wrong second input", in)
	}
	p := filepath.Join(sh.current().Directory, "sample.torrent")
	sh.Activate([]string{"app", p})
	if in := <-sh.input; len(in.files) > 0 || !in.show {
		t.Fatal("association not enabled", in)
	}
	v := sh.current()
	v.Associations = true
	sh.config.Store(&v)
	sh.Activate([]string{"app", p})
	if in := <-sh.input; in.confirmed || len(in.files) != 1 || in.files[0] != p {
		t.Fatal("premature file read", in)
	}
	for _, args := range [][]string{{"app", p + ".txt"}, {"app", p, "--extra"}, {"app", "file://example.invalid/sample.torrent"}, {"app", "../sample.torrent"}, {"app", `\\server\share\x.torrent`}, {"app", "downplus://add?url=" + p}} {
		sh.Activate(args)
		if in := <-sh.input; in.text != "" || len(in.files) != 0 || !in.show {
			t.Fatal("unsafe launch", in)
		}
	}
	sh.Close()
	sh.Activate([]string{"app", url})
	if len(sh.input) != 0 {
		t.Fatal("accepted input after shutdown")
	}
}

func TestDesktopShellDrop(t *testing.T) {
	sh := isolatedShell(t)
	dir := sh.current().Directory
	text := filepath.Join(dir, "batch.TXT")
	tor := filepath.Join(dir, "test.torrent")
	id := "torrent://" + strings.Repeat("a", 40)
	link := "https://example.invalid/abc"
	called := 0
	sh.importTorrent = func(path string) (string, error) {
		called++
		if path != tor {
			t.Fatal(path)
		}
		return id, nil
	}
	sh.drop([]string{text, tor})
	if len(sh.input) != 1 || called != 0 {
		t.Fatal("read files before confirmation")
	}
	in := <-sh.input
	if in.confirmed || len(in.files) != 2 {
		t.Fatal(in)
	}
	if err := os.WriteFile(text, []byte("\ufeff"+link+"\r\n\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tor, []byte("mock data"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := sh.importFiles(in.files); err != nil || got != link+"\n"+id || called != 1 {
		t.Fatal(got, err, called)
	}
	for _, bad := range []string{"note\n" + link, link + "\n" + id, link + "\nfile:///data", link + "\x00", link + "\xff", strings.Repeat(link+"\n", 101), strings.Repeat(" ", maxInput) + link} {
		if err := os.WriteFile(text, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := sh.importFiles([]string{text}); err == nil || got != "" {
			t.Fatal("invalid TXT forwarded", got)
		}
	}
	for _, bad := range []string{"relative.txt", tor + ".html", tor + ":other.txt", tor + "\n.txt", tor + "\u202e.txt"} {
		sh.drop([]string{bad})
		if len(sh.input) != 0 {
			t.Fatal("bad file queued", bad)
		}
	}
	sh.importTorrent = func(string) (string, error) { return link, nil }
	if _, err := sh.importFiles([]string{tor}); err == nil {
		t.Fatal("accepted non-torrent callback result")
	}
}

func TestDesktopShellClipboard(t *testing.T) {
	var c clipboardState
	text := "https://example.invalid/old"
	read := func() (string, bool) { return text, true }
	c.poll(false, func() (string, bool) { t.Fatal("read clipboard without permission"); return "", false })
	if c.poll(true, read) != "" || c.poll(true, read) != "" {
		t.Fatal("included existing clipboard")
	}
	for _, s := range []string{"plain text", strings.Repeat("a", 40), "downplus://add?url=https://example.invalid/", "torrent://" + strings.Repeat("a", 40), "https://example.invalid/\nprivate text"} {
		text = s
		if c.poll(true, read) != "" {
			t.Fatal("invalid clipboard forwarded")
		}
	}
	text = "https://example.invalid/new"
	if c.poll(true, read) != text || c.poll(true, read) != "" {
		t.Fatal("new link not deduplicated")
	}
}

func TestDesktopShellCompletion(t *testing.T) {
	sh := isolatedShell(t)
	sh.Progress(core.Delta{Tasks: []task.Task{{ID: "old", Status: task.Completed}}})
	if len(sh.notices) != 0 {
		t.Fatal("notified with opt-in disabled")
	}
	v := sh.current()
	v.Notifications = true
	sh.config.Store(&v)
	d := core.Delta{Tasks: []task.Task{{ID: "old", Status: task.Completed}, {ID: "a", Status: task.Seeding}, {ID: "b", Status: task.Completed}, {ID: "x", Status: task.Completed, Trashed: true}}}
	sh.Progress(d)
	if len(sh.notices) != 1 || <-sh.notices != 2 {
		t.Fatal("expected one completion group")
	}
	d.Tasks[1].Status = task.Completed
	sh.Progress(d)
	if len(sh.notices) != 0 {
		t.Fatal("duplicate notification")
	}
	sh.Progress(core.Delta{Removed: []string{"b"}})
	if sh.completed["b"] {
		t.Fatal("stale completion state")
	}
}

func TestDesktopIcons(t *testing.T) {
	for _, icon := range []struct {
		name string
		data []byte
		size int
	}{{"app", appIcon, 512}, {"tray", trayPNG, 32}, {"template", trayTemplate, 32}} {
		img, err := png.Decode(bytes.NewReader(icon.data))
		if err != nil || img.Bounds().Dx() != icon.size || img.Bounds().Dy() != icon.size {
			t.Fatalf("invalid %s icon: %v", icon.name, err)
		}
		if _, _, _, alpha := img.At(0, 0).RGBA(); alpha != 0 {
			t.Fatalf("%s: opaque corners", icon.name)
		}
		if _, _, _, alpha := img.At(icon.size/3, icon.size/2).RGBA(); alpha < 0xf000 {
			t.Fatalf("%s: missing arrow", icon.name)
		}
	}
	mask, _ := png.Decode(bytes.NewReader(trayTemplate))
	for y := range 32 {
		for x := range 32 {
			if r, g, b, _ := mask.At(x, y).RGBA(); r|g|b != 0 {
				t.Fatal("macOS template must be monochrome")
			}
		}
	}
}

func TestDesktopShellOpenResult(t *testing.T) {
	dir := t.TempDir()
	v := task.Task{Input: task.Input{Name: "image.png", Directory: dir}, Status: task.Completed, Total: 4}
	if err := os.WriteFile(v.Path(), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := openableResult(v); err != nil || got != v.Path() {
		t.Fatal(got, err)
	}
	for _, alter := range []func(*task.Task){
		func(v *task.Task) { v.Status = task.Paused }, func(v *task.Task) { v.Trashed = true }, func(v *task.Task) { v.Total = 5 }, func(v *task.Task) { v.Name = "../image.png" },
	} {
		bad := v
		alter(&bad)
		if _, err := openableResult(bad); err == nil {
			t.Fatal("accepted unsafe result")
		}
	}
	for _, name := range []string{"test.exe", "file.pdf.lnk", "file.URL", "script.desktop", "run.sh", "web.html", "image.svg"} {
		v.Name = name
		if err := os.WriteFile(v.Path(), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := openableResult(v); err == nil {
			t.Fatal("unexpected handler for", name)
		}
	}
}
