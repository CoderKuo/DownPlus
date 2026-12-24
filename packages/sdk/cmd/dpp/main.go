// Command dpp prints a signing digest or combines an already signed module with
// its detached signature. Usage: dpp -dir module; dpp -dir module -out module.dpp
// -public-key BASE64 -signature BASE64. Never supply a private key.
package main

import (
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"downplus/packages/sdk"
)

func main() {
	dir := flag.String("dir", "", "plugin directory (manifest, entry file and optional locales)")
	out := flag.String("out", "", "new .dpp path; omit to print the hex digest for offline signing")
	key := flag.String("public-key", "", "Base64 Ed25519 public key")
	sig := flag.String("signature", "", "Base64 Ed25519 signature of the raw SHA-256 digest")
	flag.Parse()
	if *dir == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := pack(*dir, *out, *key, *sig); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func pack(dir, out, key, sig string) error {
	files := make(map[string][]byte)
	left := int64(2<<20) - 512
	err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		name = filepath.ToSlash(name)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || len(files) >= 31 || info.Size() > left || name == sdk.SignatureFile ||
			!(name == "manifest.json" || name == "README.md" || name == "LICENSE" || name == "icon.png" || strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".js") || strings.HasPrefix(name, "locales/") && strings.HasSuffix(name, ".json")) {
			return fmt.Errorf("unexpected or oversized module file: %s", name)
		}
		left -= info.Size()
		files[name], err = os.ReadFile(file)
		return err
	})
	if err != nil {
		return err
	}
	var manifest struct {
		Entry string `json:"entry"`
	}
	if json.Unmarshal(files["manifest.json"], &manifest) != nil || len(files[manifest.Entry]) == 0 || strings.Contains(manifest.Entry, "/") || !(strings.HasSuffix(manifest.Entry, ".ts") || strings.HasSuffix(manifest.Entry, ".js")) {
		return fmt.Errorf("missing manifest or entry module")
	}
	for name := range files {
		if (strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".js")) && name != manifest.Entry {
			return fmt.Errorf("bundle the plugin as a single module first: %s", name)
		}
	}
	if out == "" {
		fmt.Printf("%x\n", sdk.Digest(files))
		return nil
	}
	if !strings.EqualFold(filepath.Ext(out), ".dpp") {
		return fmt.Errorf("expected a .dpp output path")
	}
	pub, err := base64.StdEncoding.Strict().DecodeString(key)
	if err != nil {
		return err
	}
	signature, err := base64.StdEncoding.Strict().DecodeString(sig)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = sdk.Package(f, files, pub, signature)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(out)
	}
	return err
}
