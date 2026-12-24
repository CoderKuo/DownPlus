package lan

import (
	"testing"

	"downplus/internal/handoff"
)

func TestValidateTarget(t *testing.T) {
	const id = "7:192.168.1.4/25"
	nics := []handoff.Network{
		{ID: id, Address: "192.168.1.4"},
		{ID: "8:192.168.1.5/25", Address: "192.168.1.5"},
		{ID: "9:10.0.0.0/31", Address: "10.0.0.0"},
	}
	for _, target := range []string{"192.168.1.1:1", "192.168.1.126:65535"} {
		if got, err := validateTarget(nics, id, target); err != nil || got.String() != target {
			t.Errorf("%q: %v %v", target, got, err)
		}
	}
	if _, err := validateTarget(nics, nics[2].ID, "10.0.0.1:42"); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{
		"", "host.local:443", "127.0.0.1:80", "169.254.2.2:80", "8.8.8.8:53", "[::ffff:192.168.1.8]:80",
		"192.168.1.8", "192.168.1.8:0", "192.168.1.8:65536", "192.168.1.8:https", "192.168.1.8:80 ",
		"192.168.1.4:80", "192.168.1.5:80", "192.168.1.0:80", "192.168.1.127:80", "192.168.1.128:80", "10.0.0.1:42",
	} {
		if got, err := validateTarget(nics, id, target); err == nil || got.IsValid() {
			t.Errorf("accepted %q", target)
		}
	}
	if _, err := validateTarget(nics, "7:192.168.1.4/24", "192.168.1.7:80"); err == nil {
		t.Fatal("accepted stale interface ID")
	}
}
