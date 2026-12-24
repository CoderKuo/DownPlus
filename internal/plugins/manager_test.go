package plugins

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downplus/packages/sdk"
)

func TestMain(m *testing.M) {
	if RunWorker() {
		return
	}
	os.Exit(m.Run())
}

const (
	arxiv    = "com.downplus.arxiv"
	organize = "com.downplus.organize"
	source   = "https://arxiv.org/abs/1706.03762v2"
	article  = "https://arxiv.org/pdf/1706.03762v2"
	id       = "org.example.test"
	sample   = "https://www.example.org/test?id=123"
	basicJS  = `export default {resolve(ctx,u){return {title:"ok",formats:[{url:"https://cdn.example.org/book.pdf",extension:"pdf",quality:"original",size:24}]}}}`
)

func openTest(t *testing.T, dir string) *Manager {
	t.Helper()
	m, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m
}
func requireErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}
func TestBuiltinResolver(t *testing.T) {
	t.Setenv("DOWNPLUS_PLUGIN_PUBLIC_KEYS", "")
	dir := t.TempDir()
	m := openTest(t, dir)
	list := m.List()
	if len(list) != 2 || !list[0].Builtin || !list[0].Enabled || list[0].ID != arxiv {
		t.Fatal(list)
	}
	list[0].Matches[0] = "https://other.example.org/*"
	list[0].Permissions.Network[0] = "other.example.org"
	r, err := m.Resolve(t.Context(), source+"?tracking=ignore")
	if err != nil || r.PluginID != arxiv || len(r.Formats) != 1 || r.Formats[0].URL != article {
		t.Fatalf("%+v: %v", r, err)
	}
	if !m.AllowsDownload(arxiv, article) || m.AllowsDownload(arxiv, "https://other.example.org/file") {
		t.Fatal("network grant mismatch")
	}
	r, err = m.Refresh(t.Context(), arxiv, source)
	if err != nil || r.Formats[0].URL != article {
		t.Fatalf("%+v: %v", r, err)
	}
	_, err = m.Refresh(t.Context(), arxiv, "https://other.example.org/path")
	requireErr(t, err, ErrDenied)
	_, err = m.Resolve(t.Context(), "https://other.example.org/path")
	requireErr(t, err, ErrNoMatch)
	_, err = m.Resolve(t.Context(), "https://arxiv.org/abs/invalid")
	requireErr(t, err, ErrRuntime)
	requireErr(t, m.Enable(arxiv, false), nil)
	if m.AllowsDownload(arxiv, article) {
		t.Fatal("grant not revoked")
	}
	requireErr(t, m.Close(), nil)
	m = openTest(t, dir)
	_, err = m.Resolve(t.Context(), source)
	requireErr(t, err, ErrNoMatch)
	requireErr(t, m.Enable(arxiv, true), nil)
	requireErr(t, m.Uninstall(arxiv), ErrDenied)
}
func TestBuiltinProcessor(t *testing.T) {
	m := openTest(t, t.TempDir())
	a, err := m.Process(t.Context(), organize, File{Name: "A   book.PDF", Size: 42})
	if err != nil || a.Name != "A book.PDF" || a.Category != "Documents" {
		t.Fatalf("%+v: %v", a, err)
	}
	_, err = m.Process(t.Context(), organize, File{Name: "../private"})
	requireErr(t, err, ErrDenied)
	_, err = m.Process(t.Context(), arxiv, File{Name: "other"})
	requireErr(t, err, ErrDenied)
}

type fixture struct {
	t        *testing.T
	dir      string
	pins     map[string]string
	pub      ed25519.PublicKey
	priv     ed25519.PrivateKey
	manifest Manifest
	files    map[string][]byte
}

func publisher(t *testing.T) *fixture {
	t.Helper()
	// Generate an ephemeral in-memory signer. No key is imported or persisted.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, dir: t.TempDir(), pub: pub, priv: priv, pins: make(map[string]string), files: make(map[string][]byte)}
	f.manifest = Manifest{ID: id, Name: "Test", Version: "1.0.0", Type: "resolver", APIVersion: 1, Entry: "index.js", Matches: []string{"https://www.example.org/test*"}, Permissions: Permissions{Network: []string{"cdn.example.org"}}}
	f.pin(id)
	return f
}
func (f *fixture) pin(plugin string) {
	f.pins[plugin] = base64.StdEncoding.EncodeToString(f.pub)
	data, err := json.Marshal(f.pins)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Setenv("DOWNPLUS_PLUGIN_PUBLIC_KEYS", string(data))
}
func (f *fixture) pack(script string) string {
	f.t.Helper()
	manifest, err := json.Marshal(f.manifest)
	if err != nil {
		f.t.Fatal(err)
	}
	f.files["manifest.json"] = manifest
	f.files[f.manifest.Entry] = []byte(script)
	sum := sdk.Digest(f.files)
	p := filepath.Join(f.dir, rand.Text()+".dpp")
	o, err := os.Create(p)
	if err != nil {
		f.t.Fatal(err)
	}
	err = sdk.Package(o, f.files, f.pub, ed25519.Sign(f.priv, sum[:]))
	requireErr(f.t, o.Close(), nil)
	requireErr(f.t, err, nil)
	return p
}
func (f *fixture) enable(m *Manager, script string) {
	f.t.Helper()
	requireErr(f.t, m.Install(f.pack(script)), nil)
	requireErr(f.t, m.Enable(f.manifest.ID, true), nil)
}
func TestSignedInstallAndUpdates(t *testing.T) {
	f := publisher(t)
	m := openTest(t, f.dir)
	file := f.pack(basicJS)
	requireErr(t, m.Install(file), nil)
	if m.AllowsDownload(id, "https://cdn.example.org/test") {
		t.Fatal("initial install auto-enabled")
	}
	_, err := m.Resolve(t.Context(), sample)
	requireErr(t, err, ErrNoMatch)
	requireErr(t, m.Enable(id, true), nil)
	requireErr(t, m.Install(file), ErrVersion)
	_, err = m.Refresh(t.Context(), id, sample)
	requireErr(t, err, ErrDenied)
	f.manifest.Version = "1.1.0"
	if err = m.Install(f.pack("export default {")); err == nil {
		t.Fatal("syntax error replaced old package")
	}
	r, err := m.Resolve(t.Context(), sample)
	if err != nil || r.Title != "ok" || r.PluginID != id {
		t.Fatalf("%+v: %v", r, err)
	}
	requireErr(t, m.Install(f.pack(strings.ReplaceAll(basicJS, "ok", "updated"))), nil)
	requireErr(t, m.Install(file), ErrVersion)
	requireErr(t, m.Close(), nil)
	m = openTest(t, f.dir)
	r, err = m.Resolve(t.Context(), sample)
	if err != nil || r.Title != "updated" {
		t.Fatalf("%+v: %v", r, err)
	}
	f.manifest.Version = "1.2.0"
	f.manifest.Permissions.Network = append(f.manifest.Permissions.Network, "another.example.org")
	requireErr(t, m.Install(f.pack(basicJS)), nil)
	_, err = m.Resolve(t.Context(), sample)
	requireErr(t, err, ErrNoMatch)
	requireErr(t, m.Enable(id, true), nil)
	requireErr(t, m.Uninstall(id), nil)
	requireErr(t, m.Close(), nil)
	m = openTest(t, f.dir)
	requireErr(t, m.Enable(id, true), ErrNoMatch)
	if entries, err := os.ReadDir(filepath.Join(f.dir, "plugins")); err != nil || len(entries) != 0 {
		t.Fatalf("archives: %v %v", entries, err)
	}
}
func TestReplacementPublisherDoesNotInheritSettings(t *testing.T) {
	first := publisher(t)
	first.manifest.Permissions.Settings = true
	m := openTest(t, first.dir)
	first.enable(m, basicJS)
	requireErr(t, m.SetSettings(id, map[string]string{"label": "previous"}), nil)
	requireErr(t, m.Close(), nil)
	second := publisher(t)
	second.manifest.Permissions.Settings = true
	second.manifest.Version = "2.0.0"
	m = openTest(t, first.dir)
	requireErr(t, m.Enable(id, true), ErrNoMatch)
	second.enable(m, strings.Replace(basicJS, `"ok"`, `ctx.settings.get("label") || "empty"`, 1))
	r, err := m.Resolve(t.Context(), sample)
	if err != nil || r.Title != "empty" {
		t.Fatalf("unexpected settings: %+v %v", r, err)
	}
}

func TestCancellationAndClose(t *testing.T) {
	m := openTest(t, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := m.Resolve(ctx, source)
	requireErr(t, err, context.Canceled)
	requireErr(t, m.Close(), nil)
	_, err = m.Resolve(t.Context(), source)
	requireErr(t, err, ErrClosed)
}
