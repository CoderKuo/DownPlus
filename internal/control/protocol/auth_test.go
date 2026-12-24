package protocol

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTokenFile(t *testing.T) {
	name := filepath.Join(t.TempDir(), TokenName)
	if _, err := LoadToken(name, false); err == nil {
		t.Fatal("token silently generated")
	}
	one, err := LoadToken(name, true)
	if err != nil || !ValidToken(one) {
		t.Fatal("expected random token")
	}
	for _, create := range []bool{true, false} {
		again, err := LoadToken(name, create)
		if err != nil || one != again {
			t.Fatal("overwrote token")
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(name, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadToken(name, false); err == nil {
			t.Fatal("public permissions accepted")
		}
		if err := os.Chmod(name, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"", "short", strings.Repeat("g", 64), strings.Repeat("0", 64), strings.Repeat("0123456789abcdef", 4), one + strings.Repeat(" ", 128)} {
		if err := os.WriteFile(name, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadToken(name, true); err == nil {
			t.Fatal("corrupt token accepted")
		}
	}
}

func TestOrigin(t *testing.T) {
	for _, ok := range []string{DefaultServer, "http://[::1]:9000", "https://nas.example.org:8443"} {
		if _, err := Origin(ok); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "http://localhost", "http://192.168.1.2:9000", "http://example.org", "file:///tmp/data", "https://example.org/path", "https://u@example.org", "https://x/#", "https://x?", "https://x:0", "https://x:65536"} {
		if _, err := Origin(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
