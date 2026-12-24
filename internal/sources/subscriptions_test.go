package sources

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/task"
)

func newManager(t *testing.T, dir string, cl *http.Client, create func(task.Input) error) *Manager {
	t.Helper()
	m, err := New(dir, cl, create)
	if err != nil {
		t.Fatal(err)
	}
	// Tests must never access the host keyring.
	m.lookup = func(string, string) (string, error) { return "", errKey }
	return m
}

func TestRSSPersistenceAndRetry(t *testing.T) {
	const rss = `<?xml version="1.0"?><rss version="2.0"><channel><title>图书</title>
	<item><guid>opaque-guid</guid><link>/page</link><enclosure url="a.txt"/></item>
	<item><guid>opaque-guid</guid><link>/changed</link></item>
	<item><guid>different</guid><link>/rss/a.txt#fragment</link></item>
	<item><link>/b.txt</link></item></channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rss/feed" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		io.WriteString(w, rss)
	}))
	defer srv.Close()
	dir := t.TempDir()
	var delivered []string
	create := func(in task.Input) error {
		if !in.SameOriginOnly {
			t.Error("feed task allowed cross-origin redirects")
		}
		delivered = append(delivered, in.URL)
		if len(delivered) == 2 {
			return errors.New("internal failure with confidential details")
		}
		return nil
	}
	m := newManager(t, dir, srv.Client(), create)
	raw := srv.URL + "/rss/feed"
	if err := m.Subscribe(raw); err != nil {
		t.Fatal(err)
	}
	if m.Subscribe(raw) == nil {
		t.Fatal("duplicate accepted")
	}
	id := m.List()[0].ID
	if err := m.Poll(t.Context(), id); !errors.Is(err, errDelivery) {
		t.Fatalf("delivery error = %v", err)
	}
	s := m.List()[0]
	if s.Title != "图书" || s.Error != errDelivery.Error() || s.LastCheck <= 0 {
		t.Fatalf("%+v", s)
	}
	b, err := os.ReadFile(filepath.Join(m.dir, id+".json"))
	if err != nil || strings.Contains(string(b), "confidential") || strings.Contains(string(b), "opaque-guid") || strings.Contains(string(b), "a.txt") {
		t.Fatalf("invalid checkpoint: %v", err)
	}
	for range 2 {
		m = newManager(t, dir, srv.Client(), create)
		if err := m.Poll(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	if len(delivered) != 3 || delivered[0] != srv.URL+"/rss/a.txt" || delivered[1] != srv.URL+"/b.txt" || delivered[2] != delivered[1] || m.List()[0].Error != "" {
		t.Fatalf("unexpected deliveries: %v", delivered)
	}
	if err := m.Unsubscribe(id); err != nil {
		t.Fatal(err)
	}
	if got := newManager(t, dir, srv.Client(), create).List(); len(got) != 0 {
		t.Fatalf("still subscribed: %+v", got)
	}
	if !errors.Is(m.Unsubscribe("../../x"), errMissing) || !errors.Is(m.Poll(t.Context(), id), errMissing) {
		t.Fatal("invalid id accepted")
	}
}

func TestAtomRunRepeatsAndStops(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		fmt.Fprintf(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>Audio</title>
		<entry><id>a</id><link href="/post"/><link rel="enclosure" href="a.mp3"/></entry>
		<entry><id>b%d</id><link rel="alternate" href="/b%d"/></entry></feed>`, n, n)
	}))
	defer srv.Close()
	delivered := make(chan string, 10)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var m *Manager
	m = newManager(t, t.TempDir(), srv.Client(), func(in task.Input) error {
		_ = m.List() // must not hold manager lock while delivering
		select {
		case delivered <- in.URL:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	m.interval = 15 * time.Millisecond
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx) }()
	if err := m.Subscribe(srv.URL + "/feed.xml"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/a.mp3", "/b1", "/b2"} {
		select {
		case link := <-delivered:
			if link != srv.URL+path {
				t.Fatalf("got %q, expected %q", link, path)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("schedule stalled")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run workers did not stop")
	}
	if m.List()[0].Title != "Audio" {
		t.Fatal(m.List())
	}
}

func TestConcurrentPollAndUnsubscribe(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m := newManager(t, t.TempDir(), srv.Client(), nil)
	if err := m.Subscribe(srv.URL); err != nil {
		t.Fatal(err)
	}
	id := m.List()[0].ID
	done := make(chan error, 1)
	go func() { done <- m.Poll(ctx, id) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := m.Poll(ctx, id); !errors.Is(err, errBusy) {
		t.Fatalf("second poll: %v", err)
	}
	if err := m.Unsubscribe(id); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: %v", err)
	}
	if len(m.List()) != 0 {
		t.Fatal("poll resurrected subscription")
	}
}

func TestFeedAuthorizationAndErrors(t *testing.T) {
	const atom = `<feed><entry><link href="https://elsewhere.invalid/private"/></entry>
		<entry><link href="/private?token=do-not-persist"/></entry>
		<entry><link href="/valid"/></entry></feed>`
	var other atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/atom":
			io.WriteString(w, atom)
		case "/redirect":
			http.Redirect(w, r, "/private?token=do-not-persist", http.StatusFound)
		case "/broken":
			io.WriteString(w, `<rss><channel><item><link>/early</link></item>`)
		default:
			other.Add(1)
		}
	}))
	defer srv.Close()
	count := 0
	m := newManager(t, t.TempDir(), srv.Client(), func(in task.Input) error {
		if in.URL != srv.URL+"/valid" {
			t.Errorf("link outside permitted scope: %v", in)
		}
		count++
		return nil
	})
	for _, raw := range []string{srv.URL + "?token=do-not-persist", srv.URL + "?X-Amz-Signature=do-not-persist", "https://user:pass@example.invalid", "file:///x", "http://:80"} {
		if err := m.Subscribe(raw); err == nil || strings.Contains(err.Error(), "do-not-persist") {
			t.Fatal("accepted or exposed a sensitive URL")
		}
	}
	for _, p := range []string{"/atom", "/redirect", "/broken"} {
		if err := m.Subscribe(srv.URL + p); err != nil {
			t.Fatal(err)
		}
		id := fingerprint(srv.URL + p)
		if err := m.Poll(t.Context(), id); err == nil || strings.Contains(err.Error(), "do-not-persist") {
			t.Fatalf("%s: %v", p, err)
		}
		b, err := os.ReadFile(filepath.Join(m.dir, id+".json"))
		if err != nil || strings.Contains(string(b), "do-not-persist") {
			t.Fatal("query saved to disk")
		}
	}
	if count != 1 || other.Load() != 0 {
		t.Fatalf("deliveries=%d unauthorized requests=%d", count, other.Load())
	}
}

func TestInterruptedHandoffDoesNotDuplicate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<rss><channel><item><link>/book</link></item></channel></rss>`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	m := newManager(t, dir, srv.Client(), nil)
	if err := m.Subscribe(srv.URL + "/feed"); err != nil {
		t.Fatal(err)
	}
	id := m.List()[0].ID
	var recovered *Manager
	m.create = func(task.Input) error {
		// Snapshot the persisted state exactly at the task creation boundary.
		recovered = newManager(t, dir, srv.Client(), func(task.Input) error {
			t.Error("uncertain handoff delivered twice")
			return nil
		})
		return nil
	}
	if err := m.Poll(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if recovered == nil || recovered.List()[0].Error != errInterrupted.Error() {
		t.Fatal("interrupted handoff not surfaced")
	}
	if err := recovered.Poll(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidPersistenceDoesNotRecreate(t *testing.T) {
	dir := t.TempDir()
	m := newManager(t, dir, nil, nil)
	file := filepath.Join(m.dir, "invalid.json")
	if err := os.WriteFile(file, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(dir, nil, nil); !errors.Is(err, errStorage) {
		t.Fatalf("corruption ignored: %v", err)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "broken" {
		t.Fatal("damaged state overwritten")
	}
}

func TestBoundedXML(t *testing.T) {
	for _, xml := range []string{`<feed/><feed/>`, `<!DOCTYPE feed><feed/>`, `<feed/>suffix`, strings.Repeat("<feed>", 49) + strings.Repeat("</feed>", 49), strings.Repeat(" ", maxXML+1)} {
		if err := decodeXML(t.Context(), strings.NewReader(xml), &feedDocument{}); err == nil {
			t.Fatal("malformed XML accepted")
		}
	}
}
