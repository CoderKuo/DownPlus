package main

import (
	"strings"
	"testing"
)

func TestDesktopShellDesktopEntry(t *testing.T) {
	for _, path := range []string{"no/path", "/path/with%u", "/path/with\n", "/path/with\"", "/path/with`", "/path/with$"} {
		if _, err := desktopEntry(path, true); err == nil {
			t.Fatal(path)
		}
	}
	for _, assoc := range []bool{true, false} {
		entry, err := desktopEntry("/opt/test program", assoc)
		s := string(entry)
		if err != nil || !strings.Contains(s, `Exec="/opt/test program"`) || assoc != strings.Contains(s, " %u") || assoc != strings.Contains(s, "MimeType=") {
			t.Fatal(s, err)
		}
	}
}
