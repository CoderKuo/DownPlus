package lan

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestStore(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	var mode string
	var sync int
	if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode=%s, %v", mode, err)
	}
	if err := s.db.QueryRow(`PRAGMA synchronous`).Scan(&sync); err != nil || sync != 2 {
		t.Fatalf("synchronous=%d, %v", sync, err)
	}
	first := Device{Fingerprint: strings.Repeat("a", 64), Name: "桌面", PairedAt: 1,
		Grants: Grants{SendFiles: true, ReadLibrary: true, TaskHandoff: true}}
	second := Device{Fingerprint: strings.Repeat("b", 64), Name: "桌面", PairedAt: 2,
		Grants: Grants{ReceiveFiles: true, Sync: true, Text: true}}
	third := Device{Fingerprint: strings.Repeat("c", 64), Name: "Laptop", PairedAt: 3}
	for _, d := range []Device{second, third, first} {
		if err := s.Save(d); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "lan.db")); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, dir)
	if got, err := s.List(); err != nil || !slices.Equal(got, []Device{third, first, second}) {
		t.Fatalf("bad list after reopening: %+v %v", got, err)
	}
	first.Grants = Grants{}
	update := first
	update.PairedAt = 4
	if err := s.Save(update); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Lookup(first.Fingerprint); err != nil || got != first {
		t.Fatalf("grants not cleared or pairing time changed: %+v %v", got, err)
	}
	if err := s.Revoke(second.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Lookup(second.Fingerprint); !errors.Is(err, sql.ErrNoRows) || got != (Device{}) {
		t.Fatal("revoked device remains trusted")
	}
	if got, err := s.List(); err != nil || !slices.Equal(got, []Device{third, first}) {
		t.Fatal("unexpected list after revocation", err)
	}
}

func TestStoreValidation(t *testing.T) {
	s := testStore(t, t.TempDir())
	d := Device{Fingerprint: strings.Repeat("d", 64), Name: "phone", PairedAt: 1}
	for _, name := range []string{"", "  ", "a\nb", "zero\x00byte", strings.Repeat("界", 129)} {
		bad := d
		bad.Name = name
		if err := s.Save(bad); err == nil {
			t.Fatal("accepted invalid display name")
		}
	}
	if err := s.Save(d); err != nil {
		t.Fatal(err)
	}
	for _, update := range []string{
		"fingerprint='bad'", "fingerprint='" + strings.Repeat("g", 64) + "'", "name=''", "paired_at=0",
		"send_files=2", "receive_files=-1", "read_library=2", "sync=2", "task_handoff=2", "text=2",
	} {
		if _, err := s.db.Exec(`UPDATE trusted_devices SET ` + update); err == nil {
			t.Errorf("accepted invalid column: %s", update)
		}
	}
}
