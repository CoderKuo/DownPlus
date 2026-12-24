package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"downplus/packages/sdk"
)

func TestPackageCommand(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(t.TempDir(), "example.dpp")
	files := map[string][]byte{"manifest.json": []byte(`{"entry":"index.js"}`), "index.js": []byte("export default {}")}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := pack(dir, "", "", ""); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := sdk.Digest(files)
	key := base64.StdEncoding.EncodeToString(pub)
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, sum[:]))
	if err := pack(dir, out, key, ""); err == nil {
		t.Fatal("missing signature accepted")
	}
	if err := pack(dir, out, key, signature); err != nil {
		t.Fatal(err)
	}
	if err := pack(dir, out, key, signature); err == nil {
		t.Fatal("overwrote package")
	}
	if err := os.WriteFile(filepath.Join(dir, "unrelated.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := pack(dir, "", "", ""); err == nil {
		t.Fatal("unrelated file accepted")
	}
}
