package plugins

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downplus/packages/sdk"
)

func testZip(t *testing.T, files map[string][]byte, duplicate string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, contents := range files {
		entry, err := z.Create(name)
		requireErr(t, err, nil)
		_, err = entry.Write(contents)
		requireErr(t, err, nil)
	}
	if duplicate != "" {
		_, err := z.Create(duplicate)
		requireErr(t, err, nil)
	}
	requireErr(t, z.Close(), nil)
	return buf.Bytes()
}
func TestSignatureCoversModuleAndMetadata(t *testing.T) {
	f := publisher(t)
	f.files["LICENSE"] = []byte("Example")
	raw, err := os.ReadFile(f.pack(basicJS))
	requireErr(t, err, nil)
	pins := map[string]ed25519.PublicKey{id: f.pub}
	_, err = verify(raw, nil)
	requireErr(t, err, ErrSignature)
	other, _, err := ed25519.GenerateKey(rand.Reader)
	requireErr(t, err, nil)
	_, err = verify(raw, map[string]ed25519.PublicKey{id: other})
	requireErr(t, err, ErrSignature)
	_, err = verify(raw, pins)
	requireErr(t, err, nil)
	sum := sdk.Digest(f.files)
	sig := sdk.Signature{SHA256: hex.EncodeToString(sum[:]), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, sum[:]))}
	f.files[sdk.SignatureFile], err = json.Marshal(sig)
	requireErr(t, err, nil)
	for _, name := range []string{"manifest.json", "index.js", "LICENSE"} {
		prev := f.files[name]
		f.files[name] = append(prev, ' ')
		_, err = verify(testZip(t, f.files, ""), pins)
		requireErr(t, err, ErrSignature)
		f.files[name] = prev
	}
	_, err = verify(testZip(t, f.files, "manifest.json"), pins)
	requireErr(t, err, ErrPackage)
	for _, bad := range []string{"../outside", "/outside", `dir\file`, "a/b/../c", "bad:meta"} {
		f.files[bad] = []byte("item")
		_, err = verify(testZip(t, f.files, ""), pins)
		requireErr(t, err, ErrPackage)
		delete(f.files, bad)
	}
	f.files["LICENSE"] = bytes.Repeat([]byte("0"), maxPackage+1)
	_, err = verify(testZip(t, f.files, ""), pins)
	requireErr(t, err, ErrPackage)
}
func TestTrustAndStartupReverification(t *testing.T) {
	f := publisher(t)
	m := openTest(t, f.dir)
	f.enable(m, basicJS)
	requireErr(t, m.Close(), nil)
	t.Setenv("DOWNPLUS_PLUGIN_PUBLIC_KEYS", "")
	m = openTest(t, f.dir)
	_, err := m.Resolve(t.Context(), sample)
	requireErr(t, err, ErrNoMatch)
	requireErr(t, m.Install(f.pack(basicJS)), ErrSignature)
	requireErr(t, m.Close(), nil)
	f.pin(id)
	files, err := os.ReadDir(filepath.Join(f.dir, "plugins"))
	requireErr(t, err, nil)
	if len(files) != 1 {
		t.Fatalf("archives: %v", files)
	}
	requireErr(t, os.WriteFile(filepath.Join(f.dir, "plugins", files[0].Name()), []byte("bad"), 0600), nil)
	m = openTest(t, f.dir)
	_, err = m.Resolve(t.Context(), sample)
	requireErr(t, err, ErrNoMatch)
	requireErr(t, m.Enable(id, true), ErrNoMatch)
	requireErr(t, m.Uninstall(id), nil)
	if _, err = m.Resolve(t.Context(), source); err != nil {
		t.Fatal(err)
	}
}
func TestMetadataRejectsAmbiguousKeys(t *testing.T) {
	for _, raw := range []string{`{"id":"one","id":"two"}`, `{"permissions":{"storage":false,"Storage":true}}`, `null`, `{} {}`} {
		var data map[string]any
		if metadataJSON([]byte(raw), &data) == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestManifestValidation(t *testing.T) {
	f := publisher(t)
	m := openTest(t, f.dir)
	valid := f.manifest
	for i, invalid := range []func(*Manifest){
		func(p *Manifest) { p.Enabled = true }, func(p *Manifest) { p.Builtin = true },
		func(p *Manifest) { p.ID = ".." }, func(p *Manifest) { p.APIVersion = 2 },
		func(p *Manifest) { p.Type = "other" }, func(p *Manifest) { p.Version = "1.0.0-local" },
		func(p *Manifest) { p.Matches = []string{"https://*.example.org/*"} },
		func(p *Manifest) { p.Matches = []string{"https://www.example.org/test/../*"} },
		func(p *Manifest) { p.Permissions.Network = []string{"*"} },
		func(p *Manifest) { p.Permissions.Network = []string{"127.0.0.1"} },
		func(p *Manifest) { p.Permissions.Network = []string{"a.localhost"} },
	} {
		f.manifest = valid
		invalid(&f.manifest)
		if err := m.Install(f.pack(basicJS)); err != ErrPackage {
			t.Fatalf("invalid manifest %d: %v", i, err)
		}
	}
	f.manifest = valid
	requireErr(t, m.Install(f.pack(strings.Repeat(" ", maxSource+1))), ErrPackage)
	if len(m.List()) != 2 {
		t.Fatal("invalid install changed registry")
	}
	if _, err := NewWithTrust(f.dir, map[string]ed25519.PublicKey{arxiv: f.pub}); err == nil {
		t.Fatal("reserved publisher accepted")
	}
	if _, err := NewWithTrust(f.dir, map[string]ed25519.PublicKey{id: {1, 2}}); err == nil {
		t.Fatal("short public key accepted")
	}
}
