package update

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVersionPrecedence(t *testing.T) {
	ordered := []string{"1.0.0-1", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.9.0", "1.10.0", "2.0.0-dev.0", "10000000000000000000000.0.0"}
	for i, a := range ordered {
		for j, b := range ordered {
			if newer(parseVersion(a), parseVersion(b)) != (i > j) {
				t.Errorf("unexpected order: %s vs %s", a, b)
			}
		}
	}
	if newer(parseVersion("v1.2.3+build.2"), parseVersion("1.2.3+build.1")) {
		t.Error("build metadata should not affect precedence")
	}
	for _, v := range []string{"", "2.0", "1.2.3/../../tool", "01.2.3", "1.2.3-01", "1.2.3-a..b", " 1.2.3", "1.2.3+", "1.2.3+" + strings.Repeat("a", 80)} {
		if parseVersion(v) != nil {
			t.Errorf("unexpectedly accepted %q", v)
		}
	}
}

const payload = "local test data only"

func fixture(t *testing.T) (manifest, string, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte(payload))
	return manifest{
		Version: "3.0.0", Notes: "测试版本", OS: runtime.GOOS, Arch: runtime.GOARCH,
		SHA256: hex.EncodeToString(h[:]), Size: int64(len(payload)), Expires: time.Now().Add(time.Hour),
	}, base64.StdEncoding.EncodeToString(pub), priv
}

func sign(t *testing.T, m manifest, priv ed25519.PrivateKey) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	e := envelope{Payload: b, Signature: ed25519.Sign(priv, append([]byte(signatureScope), b...))}
	proof, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return proof
}

func TestDisabledWithoutPinnedHTTPSAndKey(t *testing.T) {
	_, key, _ := fixture(t)
	for _, base := range []string{"", "http://example.invalid", "https:///path", "https://foo@example.invalid", "https://example.invalid/a/../b", "https://example.invalid/#site", "https://example.invalid/path?name=value"} {
		if newSource(base, key).key != nil {
			t.Errorf("accepted invalid endpoint %q", base)
		}
	}
	for _, key := range []string{"", "not a key", base64.StdEncoding.EncodeToString(make([]byte, 32))} {
		if newSource("https://example.invalid", key).key != nil {
			t.Error("accepted invalid key")
		}
	}
	if feedBaseURL != "" || publicKeyBase64 != "" {
		t.Skip("do not contact a real update endpoint in a configured build")
	}
	ctx := t.Context()
	if _, err := Check(ctx, nil, Version); Enabled() || !errors.Is(err, ErrDisabled) {
		t.Fatalf("default check: %v", err)
	}
	if _, err := Stage(ctx, nil, Release{}, t.TempDir()); !errors.Is(err, ErrDisabled) {
		t.Fatalf("default stage: %v", err)
	}
	if err := RequestInstall(ctx, Release{}, "", false); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("no permission: %v", err)
	}
}

func TestSignedManifestValidation(t *testing.T) {
	m, key, priv := fixture(t)
	s := newSource("https://example.invalid", key)
	proof := sign(t, m, priv)
	if _, err := s.verify(proof, "2.0.0"); err != nil {
		t.Fatal(err)
	}
	for _, current := range []string{"3.0.0", "4.0.0"} {
		if _, err := s.verify(proof, current); !errors.Is(err, ErrNoUpdate) {
			t.Errorf("current %s: %v", current, err)
		}
	}
	_, _, other := fixture(t)
	if _, err := s.verify(sign(t, m, other), "2.0.0"); !errors.Is(err, errManifest) {
		t.Error("untrusted signer")
	}
	var e envelope
	if err := json.Unmarshal(proof, &e); err != nil {
		t.Fatal(err)
	}
	e.Payload = bytes.Replace(e.Payload, []byte("3.0.0"), []byte("3.1.0"), 1)
	tampered, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.verify(tampered, "2.0.0"); !errors.Is(err, errManifest) {
		t.Error("tampered payload")
	}
	for name, mutate := range map[string]func(*manifest){
		"os":      func(m *manifest) { m.OS = "other" },
		"arch":    func(m *manifest) { m.Arch = "other" },
		"version": func(m *manifest) { m.Version = "3.0.0/other" },
		"digest":  func(m *manifest) { m.SHA256 = "123" },
		"empty":   func(m *manifest) { m.Size = 0 },
		"size":    func(m *manifest) { m.Size = packageLimit + 1 },
		"expired": func(m *manifest) { m.Expires = time.Now().Add(-time.Hour) },
	} {
		copy := m
		mutate(&copy)
		if _, err := s.verify(sign(t, copy, priv), "2.0.0"); err == nil {
			t.Errorf("accepted invalid %s", name)
		}
	}
}

func TestTransportLimits(t *testing.T) {
	_, key, _ := fixture(t)
	var redirects atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch strings.Split(r.URL.Path, "/")[1] {
		case "redirect":
			http.Redirect(w, r, "/unexpected", http.StatusFound)
		case "encoded":
			w.Header().Set("Content-Encoding", "gzip")
		case "partial":
			w.WriteHeader(http.StatusPartialContent)
		case "oversize":
			w.Header().Set("Content-Length", "1048576")
		case "chunked":
			w.(http.Flusher).Flush()
			io.WriteString(w, strings.Repeat("x", manifestLimit+1))
		default:
			redirects.Add(1)
		}
	}))
	defer srv.Close()
	for _, kind := range []string{"redirect", "encoded", "partial", "oversize", "chunked"} {
		s := newSource(srv.URL+"/"+kind, key)
		_, err := s.check(t.Context(), srv.Client(), Version)
		if kind == "chunked" && !errors.Is(err, errManifest) || kind != "chunked" && !errors.Is(err, errTransport) {
			t.Errorf("%s: %v", kind, err)
		}
	}
	if redirects.Load() != 0 {
		t.Error("followed redirect")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := newSource(srv.URL, key).check(ctx, srv.Client(), Version); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled check: %v", err)
	}
}

type cancelAtEOF struct{ cancel context.CancelFunc }

func (r cancelAtEOF) Read(p []byte) (int, error) {
	r.cancel()
	return copy(p, payload[:3]), io.EOF
}

func TestCopyVerifiedCancellationAtEOF(t *testing.T) {
	m, _, _ := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := m.copyVerified(ctx, io.Discard, cancelAtEOF{cancel}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled final read: %v", err)
	}
	if err := m.copyVerified(t.Context(), io.Discard, strings.NewReader(payload[:3])); !errors.Is(err, errIntegrity) {
		t.Fatalf("truncated response without cancellation: %v", err)
	}
}

func TestCancelStageKeepsPriorInstaller(t *testing.T) {
	m, key, priv := fixture(t)
	proof := sign(t, m, priv)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/latest.json") {
			w.Write(proof)
			return
		}
		io.WriteString(w, payload[:3])
		w.(http.Flusher).Flush()
		cancel()
	}))
	defer srv.Close()
	s := newSource(srv.URL, key)
	r, err := s.check(ctx, srv.Client(), Version)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	prior := filepath.Join(dir, "previous-package")
	if err := os.WriteFile(prior, []byte("prior"), 0600); err != nil {
		t.Fatal(err)
	}
	if p, err := s.stage(ctx, srv.Client(), r, dir); p != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled stage: %s %v", p, err)
	}
	if files, err := os.ReadDir(filepath.Join(dir, m.SHA256)); err != nil || len(files) != 0 {
		t.Fatalf("partial data after cancel: %v %v", files, err)
	}
	if b, err := os.ReadFile(prior); err != nil || string(b) != "prior" {
		t.Fatalf("prior installer changed: %x %v", b, err)
	}
}

func TestStageRecoveryAndConsent(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	m, key, priv := fixture(t)
	proof := sign(t, m, priv)
	prefix := "/feed/" + runtime.GOOS + "/" + runtime.GOARCH + "/"
	var attempts atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("unexpected request %s %v", r.Method, r.Header)
		}
		switch r.URL.Path {
		case prefix + "latest.json":
			w.Write(proof)
		case prefix + m.filename():
			w.(http.Flusher).Flush()
			switch attempts.Add(1) {
			case 1:
				io.WriteString(w, payload[1:])
			case 2:
				io.WriteString(w, payload+"x")
			case 3:
				io.WriteString(w, "x"+payload[1:])
			default:
				io.WriteString(w, payload)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := newSource(srv.URL+"/feed/", key)
	r, err := s.check(ctx, srv.Client(), Version)
	if err != nil || r.Version != m.Version || r.Notes != m.Notes {
		t.Fatalf("check: %+v %v", r, err)
	}
	ui, err := json.Marshal(r)
	if err != nil || string(ui) != `{"version":"3.0.0","notes":"测试版本"}` {
		t.Fatalf("unexpected UI data: %s, %v", ui, err)
	}
	forged := r
	forged.Version = "4.0.0"
	for _, invalid := range []Release{forged, {Version: m.Version, Notes: m.Notes}} {
		if _, err := s.stage(ctx, srv.Client(), invalid, dir); !errors.Is(err, errManifest) {
			t.Errorf("accepted edited release: %v", err)
		}
	}
	// Directory substitutions must fail before the installer request.
	conflict := t.TempDir()
	if err := os.WriteFile(filepath.Join(conflict, m.SHA256), []byte("other data"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.stage(ctx, srv.Client(), r, conflict); err == nil || attempts.Load() != 0 {
		t.Fatalf("unsafe cache accepted: %v", err)
	}
	for range 3 {
		if name, err := s.stage(ctx, srv.Client(), r, dir); name != "" || !errors.Is(err, errIntegrity) {
			t.Fatalf("invalid transfer %s: %v", name, err)
		}
		if files, err := os.ReadDir(filepath.Join(dir, m.SHA256)); err != nil || len(files) != 0 {
			t.Fatalf("partial data left over: %v %v", files, err)
		}
	}
	name, err := s.stage(ctx, srv.Client(), r, dir)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	mockFailure := errors.New("installer unavailable")
	open := func(_ context.Context, path string) error {
		calls++
		if path != name {
			t.Fatalf("wrong installer: %s", path)
		}
		if calls == 1 {
			return mockFailure
		}
		return nil
	}
	if err := s.requestInstall(ctx, r, name, false, open); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("missing consent: %v", err)
	}
	if err := s.requestInstall(ctx, r, name+".other", true, open); err == nil {
		t.Error("accepted wrong path")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.requestInstall(canceled, r, name, true, open); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled install: %v", err)
	}
	if err := os.WriteFile(name, []byte("x"+payload[1:]), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.requestInstall(ctx, r, name, true, open); !errors.Is(err, errIntegrity) || calls != 0 {
		t.Fatalf("tampered installer: %v calls=%d", err, calls)
	}
	if p, err := s.stage(ctx, srv.Client(), r, dir); p != name || err != nil {
		t.Fatalf("repair: %s %v", p, err)
	}
	if err := s.requestInstall(ctx, r, name, true, open); !errors.Is(err, mockFailure) {
		t.Fatalf("lost installer failure: %v", err)
	}
	fresh, err := s.check(ctx, srv.Client(), Version)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := s.stage(ctx, srv.Client(), fresh, dir); p != name || err != nil || attempts.Load() != 5 {
		t.Fatalf("cached restart: %s %v attempts=%d", p, err, attempts.Load())
	}
	if err := s.requestInstall(ctx, fresh, name, true, open); err != nil || calls != 2 {
		t.Fatalf("retry: %v calls=%d", err, calls)
	}
}
