package control

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"testing"
)

func TestPublicDestinations(t *testing.T) {
	for _, raw := range []string{"https://example.org/a?key=not-logged", "http://8.8.8.8/x", "https://[2606:4700:4700::1111]/file"} {
		if !validURL(raw) {
			t.Errorf("expected public host: %s", raw)
		}
	}
	for _, raw := range []string{"file:///tmp/a", "ftp://example.org/test", "ipfs://example.org", "https://example.org/a.m3u8", "http://example.org/test.mpd", "https://user:password@example.org", "http://localhost:8080", "http://foo.local.", "http://host.localhost", "http://127.1", "http://127.0.0.2", "http://[::1]", "http://[::ffff:7f00:1]", "http://[64:ff9b::1]", "http://[2002:7f00:1::]", "http://192.168.1.2", "http://10.2.3.4", "http://172.31.1.3", "http://100.64.2.2", "http://169.254.169.254", "http://0.0.0.0", "http://[fe80::1%25foo]", "http://224.0.0.1"} {
		if validURL(raw) {
			t.Errorf("invalid destination accepted: %s", raw)
		}
	}
}

func TestResolvedDestinationPinnedAndRechecked(t *testing.T) {
	public := netip.MustParseAddr("8.8.8.8")
	answers := []netip.Addr{public}
	resolver := func(context.Context, string, string) ([]netip.Addr, error) { return answers, nil }
	var calls int
	dial := publicDial(resolver, func(_ context.Context, _, addr string) (net.Conn, error) {
		calls++
		if addr != "8.8.8.8:443" {
			t.Fatalf("unexpected second resolution: %s", addr)
		}
		return nil, context.Canceled
	})
	if _, err := dial(t.Context(), "tcp", "example.org:443"); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(err, calls)
	}
	local := netip.MustParseAddr("127.0.0.1")
	for _, answer := range [][]netip.Addr{{public, local}, {local}, nil} {
		answers = answer
		if _, err := dial(t.Context(), "tcp", "example.org:443"); !errors.Is(err, errTarget) || calls != 1 {
			t.Fatal(err, calls)
		}
	}
}

func TestRestrictedTransport(t *testing.T) {
	client := DownloadClient()
	if client.Transport.(guardedTransport).MaxConnsPerHost != 64 {
		t.Fatal("daemon transport does not support the highest HTTP connection preset")
	}
	if client.Transport.(guardedTransport).Proxy != nil {
		t.Fatal("system proxy enabled")
	}
	original, _ := http.NewRequest("GET", "https://example.org/file?secret", nil)
	for _, bad := range []string{"http://example.org/file", "https://localhost/file", "https://[::1]/", "https://auth@example.org/file", "ftp://example.org/"} {
		r, _ := http.NewRequest("GET", bad, nil)
		if client.CheckRedirect(r, []*http.Request{original}) == nil {
			t.Fatalf("redirect accepted: %s", bad)
		}
	}
	next, _ := http.NewRequest("GET", "https://cdn.example.org/file", nil)
	next.Header.Set("Referer", original.URL.String())
	if client.CheckRedirect(next, []*http.Request{original}) != nil || next.Header.Get("Referer") != "" {
		t.Fatal("referrer forwarded")
	}
	if client.CheckRedirect(next, make([]*http.Request, 8)) == nil {
		t.Fatal("unexpected redirect depth")
	}
	for _, header := range []string{"Cookie", "Authorization"} {
		r := original.Clone(t.Context())
		r.Header.Set(header, "private")
		if _, err := client.Transport.RoundTrip(r); !errors.Is(err, errTarget) {
			t.Fatal(err)
		}
	}
}
