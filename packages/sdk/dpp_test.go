package sdk

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

func TestDigestAndDetachedPackaging(t *testing.T) {
	a := map[string][]byte{"index.ts": []byte("source"), "manifest.json": []byte("{}")}
	b := map[string][]byte{"manifest.json": []byte("{}"), "index.ts": []byte("source")}
	if Digest(a) != Digest(b) {
		t.Fatal("unstable order")
	}
	if Digest(map[string][]byte{"ab": []byte("c")}) == Digest(map[string][]byte{"a": []byte("bc")}) {
		t.Fatal("ambiguous content boundary")
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := Digest(a)
	sig := ed25519.Sign(key, sum[:])
	var out, other bytes.Buffer
	if err = Package(&out, a, pub, sig); err != nil {
		t.Fatal(err)
	}
	if err = Package(&other, b, pub, sig); err != nil || !bytes.Equal(other.Bytes(), out.Bytes()) {
		t.Fatalf("nondeterministic output: %v", err)
	}
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil || len(z.File) != 3 || z.File[2].Name != SignatureFile {
		t.Fatalf("signature entry: %v", err)
	}
	out.Reset()
	b["index.ts"] = []byte("changed")
	if err = Package(&out, b, pub, sig); err == nil || out.Len() != 0 {
		t.Fatal("wrong signature accepted")
	}
	a[SignatureFile] = nil
	if err = Package(&out, a, pub, sig); err == nil || out.Len() != 0 {
		t.Fatal("reserved entry accepted")
	}
}
