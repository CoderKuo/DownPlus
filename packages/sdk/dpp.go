// Package sdk implements the public, deterministic DownPlus Plugin Package v1
// signing protocol. All signing happens outside the client. The detached
// Ed25519 signature covers the raw 32 bytes returned by Digest, not its hex.
package sdk

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
)

const SignatureFile = "signature.json"

type Signature struct {
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
}

// Digest binds every path, every content byte and their boundaries, independent
// of ZIP order, compression method, file attributes and timestamps. Input files
// must not contain signature.json.
func Digest(files map[string][]byte) [sha256.Size]byte {
	h := sha256.New()
	h.Write([]byte("DownPlus DPP v1\x00"))
	for _, name := range slices.Sorted(maps.Keys(files)) {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(name))))
		h.Write([]byte(name))
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(files[name]))))
		h.Write(files[name])
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum
}

// Package writes a signed archive, checking the detached signature against the
// caller's expected publisher before writing any bytes. It never embeds a key.
func Package(w io.Writer, files map[string][]byte, key ed25519.PublicKey, signature []byte) error {
	if _, ok := files[SignatureFile]; ok {
		return errors.New("signature.json is reserved")
	}
	sum := Digest(files)
	if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, sum[:], signature) {
		return errors.New("invalid detached signature")
	}
	sig, err := json.Marshal(Signature{hex.EncodeToString(sum[:]), base64.StdEncoding.EncodeToString(signature)})
	if err != nil {
		return err
	}
	z := zip.NewWriter(w)
	write := func(name string, data []byte) error {
		f, err := z.Create(name)
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := write(name, files[name]); err != nil {
			return err
		}
	}
	if err := write(SignatureFile, sig); err != nil {
		return err
	}
	return z.Close()
}
