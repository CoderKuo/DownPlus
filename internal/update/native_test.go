package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The CI matrix runs this after task package. Exercise the actual native
// artifact, its sidecar and the updater's exact filename convention. The
// temporary feed and signature never leave this process; never execute a file.
func TestNativePackageStage(t *testing.T) {
	if os.Getenv("DOWNPLUS_NATIVE_STAGE") != "1" {
		t.Skip("set DOWNPLUS_NATIVE_STAGE=1 after task package")
	}
	m, key, priv := fixture(t)
	m.Version = Version
	file := filepath.Join("..", "..", "build", "bin", "v"+Version, "packages", "native", m.filename())
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 50<<20 {
		t.Fatalf("missing, invalid or oversized native installer %s: %v", m.filename(), err)
	}
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	m.Size, m.SHA256 = int64(len(body)), hex.EncodeToString(sum[:])
	record, err := os.ReadFile(file + ".sha256")
	if err != nil || strings.TrimSpace(string(record)) != m.SHA256+"  "+m.filename() {
		t.Fatal("native installer digest mismatch")
	}
	stageNative(t, m, key, sign(t, m, priv), body)
}

func TestPackageHandoffFixture(t *testing.T) {
	m, key, priv := fixture(t)
	m.Version = Version
	stageNative(t, m, key, sign(t, m, priv), []byte(payload))
}

func stageNative(t *testing.T, m manifest, key string, proof, body []byte) {
	t.Helper()
	ctx := t.Context()
	base := "/" + runtime.GOOS + "/" + runtime.GOARCH + "/"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case base + "latest.json":
			w.Write(proof)
		case base + m.filename():
			w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	src := newSource(srv.URL, key)
	if _, err := src.check(ctx, srv.Client(), Version); !errors.Is(err, ErrNoUpdate) {
		t.Fatalf("same-version update not rejected: %v", err)
	}
	const previous = "0.3.0"
	r, err := src.check(ctx, srv.Client(), previous)
	if err != nil {
		t.Fatal(err)
	}
	name, err := src.stage(ctx, srv.Client(), r, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Use a recorder instead of the OS installer, including on the success path.
	calls := 0
	handoff := func(_ context.Context, path string) error {
		calls++
		if path != name || filepath.Base(path) != m.filename() {
			t.Fatalf("unexpected handoff path: %s", path)
		}
		return nil
	}
	if err := src.requestInstall(ctx, r, name, true, handoff); !errors.Is(err, ErrNoUpdate) || calls != 0 {
		t.Fatalf("same-version handoff: err=%v calls=%d", err, calls)
	}
	// Only this serial test process impersonates the previous version. Do not
	// change the installed application, its data or the signed target version.
	original := Version
	defer func() { Version = original }()
	Version = previous
	if err := src.requestInstall(ctx, r, name, false, handoff); !errors.Is(err, ErrUnauthorized) || calls != 0 {
		t.Fatalf("handoff without consent: err=%v calls=%d", err, calls)
	}
	if err := src.requestInstall(ctx, r, name, true, handoff); err != nil || calls != 1 {
		t.Fatalf("confirmed handoff: err=%v calls=%d", err, calls)
	}
	t.Logf("staged %s (%d bytes); confirmed mock handoff once; no execution", m.filename(), len(body))
}
