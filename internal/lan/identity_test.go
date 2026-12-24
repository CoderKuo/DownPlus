package lan

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func newIdentity(t *testing.T) *Identity {
	t.Helper()
	id, err := GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestIdentityRoundTrip(t *testing.T) {
	dir := t.TempDir()
	account := fmt.Sprintf("%x", sha256.Sum256([]byte(dir)))
	var stored string
	get := func(service, user string) (string, error) {
		if service != identityService || user != account {
			t.Fatal("unexpected keyring location")
		}
		if stored == "" {
			return "", keyring.ErrNotFound
		}
		return stored, nil
	}
	set := func(service, user, value string) error {
		if stored != "" || service != identityService || user != account {
			t.Fatal("unexpected identity write")
		}
		stored = value
		return nil
	}
	first, err := loadIdentity(dir, get, set)
	if err != nil {
		t.Fatal(err)
	}
	var bundle identityBundle
	if json.Unmarshal([]byte(stored), &bundle) != nil || !strings.Contains(bundle.Certificate, "BEGIN CERTIFICATE") ||
		!strings.Contains(bundle.PrivateKey, "BEGIN PRIVATE KEY") || len(stored) > 2560 {
		t.Fatal("expected a single credential-sized JSON/PEM bundle")
	}
	second, err := loadIdentity(dir, get, set)
	if err != nil || first.Fingerprint() != second.Fingerprint() {
		t.Fatal("identity not restored", err)
	}
	cert, err := x509.ParseCertificate(second.cert.Certificate[0])
	if err != nil || cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
		t.Fatal("not self-signed")
	}
	if key, ok := cert.PublicKey.(*ecdsa.PublicKey); !ok || key.Curve != elliptic.P256() ||
		second.Fingerprint() != fmt.Sprintf("%x", sha256.Sum256(cert.Raw)) {
		t.Fatal("wrong curve or fingerprint")
	}
}

func TestIdentityFailsClosed(t *testing.T) {
	locked := errors.New("locked")
	for _, tc := range []struct {
		value string
		err   error
	}{
		{"", locked}, {"", nil}, {"not JSON", nil}, {`{"privateKey":"broken"}`, nil}, {"", keyring.ErrNotFound},
	} {
		get := func(string, string) (string, error) { return tc.value, tc.err }
		set := func(string, string, string) error {
			if tc.err != keyring.ErrNotFound {
				t.Fatal("overwrote unreadable identity")
			}
			return locked
		}
		if id, err := loadIdentity(t.TempDir(), get, set); err == nil || id != nil {
			t.Fatal("used identity despite keyring failure")
		}
	}
}
