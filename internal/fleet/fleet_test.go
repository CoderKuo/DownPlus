package fleet

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downplus/internal/control/protocol"
)

func openTest(t *testing.T, dir string) *Fleet {
	t.Helper()
	f, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

func testToken() string {
	var buf [32]byte
	for {
		rand.Read(buf[:])
		if token := hex.EncodeToString(buf[:]); protocol.ValidToken(token) {
			return token
		}
	}
}

func TestSessionOnly(t *testing.T) {
	dir := t.TempDir()
	f := openTest(t, dir)
	one, two := testToken(), testToken()
	n, err := f.Add("  Workstation  ", "computer", protocol.DefaultServer, one)
	if err != nil || n.Name != "Workstation" || !n.HasToken || !protocol.ValidID(n.ID) {
		t.Fatal("invalid new node")
	}
	if _, err := f.Add("Archive", "nas", "https://nas.example.org:443", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SetToken(n.ID, two); err != nil {
		t.Fatal(err)
	}
	nodes, err := f.List()
	if err != nil || len(nodes) != 2 || !nodes[0].HasToken || nodes[1].HasToken || nodes[1].Origin != "https://nas.example.org" {
		t.Fatal("wrong session metadata")
	}
	payload, err := json.Marshal(nodes)
	if err != nil || strings.Contains(string(payload), one) || strings.Contains(string(payload), two) {
		t.Fatal("bridge exposed session data")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "fleet.json" {
		t.Fatal("unexpected files")
	}
	data, err := os.ReadFile(f.path)
	if err != nil || strings.Contains(strings.ToLower(string(data)), "token") || strings.Contains(string(data), one) || strings.Contains(string(data), two) {
		t.Fatal("persistent credentials")
	}
	f.Close()
	if _, err := f.SetToken(n.ID, one); !errors.Is(err, ErrClosed) {
		t.Fatal("reopened closed fleet")
	}
	reopened := openTest(t, dir)
	nodes, err = reopened.List()
	if err != nil || len(nodes) != 2 || nodes[0].Node != n.Node || nodes[0].HasToken || nodes[1].HasToken {
		t.Fatal("should reopen locked")
	}
	if _, err := reopened.Tasks(t.Context(), n.ID); !errors.Is(err, errLocked) {
		t.Fatal("locked node contacted")
	}
	if err := reopened.Remove(n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.SetToken(n.ID, one); !errors.Is(err, errMissing) {
		t.Fatal("removed node reauthorized")
	}
	if err := reopened.Remove(nodes[1].ID); err != nil {
		t.Fatal(err)
	}
	if nodes, err := openTest(t, dir).List(); err != nil || nodes == nil || len(nodes) != 0 {
		t.Fatal("empty list did not survive restart")
	}
}

func TestExplicitConfiguration(t *testing.T) {
	dir := t.TempDir()
	f := openTest(t, dir)
	token := testToken()
	for _, origin := range []string{"", "http://localhost:17890", "http://10.0.0.2", "http://nas.example.org", "https://user@nas.example.org", "https://nas.example.org/api/tasks", "https://nas.example.org?token=" + token, "https://" + token + ".example.org", "https://nas.example.org#x", "file:///tmp/test"} {
		if _, err := f.Add("Test", "server", origin, token); !errors.Is(err, errOrigin) {
			t.Fatal("unsafe origin or unexpected error")
		}
	}
	for _, name := range []string{"", "   ", "device\u202e", token, "line\nbreak"} {
		if _, err := f.Add(name, "server", protocol.DefaultServer, token); !errors.Is(err, errNode) {
			t.Fatal("unsafe name")
		}
	}
	if _, err := f.Add("Test", "server", protocol.DefaultServer, strings.Repeat("0", 64)); !errors.Is(err, errToken) {
		t.Fatal("placeholder accepted")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("validation failure changed files")
	}
	n, err := f.Add("Test", "computer", "http://[::1]:17890", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Add("test", "nas", "https://nas.example.org", ""); err == nil {
		t.Fatal("duplicate node name")
	}
	if _, err := f.Add("Other", "computer", n.Origin, token); err == nil {
		t.Fatal("duplicate origin")
	}
	// Invalid existing configuration must not enable a node or be overwritten.
	for _, source := range []string{`null`, `[] {}`, `[{"id":"a","name":"A","kind":"server","origin":"http://example.org"}]`, `[{"id":"a","name":"A","kind":"nas","origin":"https://example.org","token":"x"}]`} {
		if os.WriteFile(f.path, []byte(source), 0600) != nil {
			t.Fatal("could not prepare temporary config")
		}
		if _, err := Open(dir); !errors.Is(err, errConfig) {
			t.Fatal("accepted invalid config")
		}
	}
}

func TestSaveFailureKeepsNodeAndSession(t *testing.T) {
	dir := t.TempDir()
	f := openTest(t, dir)
	n, err := f.Add("Test", "computer", protocol.DefaultServer, testToken())
	if err != nil {
		t.Fatal(err)
	}
	f.path = filepath.Join(dir, "missing", "fleet.json")
	if err := f.Remove(n.ID); !errors.Is(err, errConfig) {
		t.Fatal("reported successful remove after failed save")
	}
	if nodes, err := f.List(); err != nil || len(nodes) != 1 || nodes[0] != n {
		t.Fatal("failed remove lost in-memory state")
	}
}
