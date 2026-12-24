package devicelink

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type localPhone struct {
	*Session
	client            *http.Client
	origin, key, code string
}

func newPhone(t *testing.T, hooks Hooks, ttl time.Duration) *localPhone {
	t.Helper()
	s, err := listen(netip.MustParsePrefix("127.0.0.1/8"), hooks, ttl)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	origin, key, _ := strings.Cut(s.Status().PairURL, "/#")
	return &localPhone{s, &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{}}, origin, key, ""}
}

func (p *localPhone) post(t *testing.T, route, body string, want int) string {
	t.Helper()
	r, err := http.NewRequest(http.MethodPost, p.origin+route, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Origin", p.origin)
	r.Header.Set("Authorization", "Bearer "+p.key)
	r.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%s status %d, want %d (read: %v)", route, resp.StatusCode, want, err)
	}
	return string(data)
}

func (p *localPhone) pair(t *testing.T) {
	t.Helper()
	var paired struct{ Key, Code string }
	if json.Unmarshal([]byte(p.post(t, "/pair", "", 200)), &paired) != nil || paired.Key == "" || paired.Key == p.key || len(paired.Code) != 6 {
		t.Fatal("missing pairing challenge")
	}
	if st := p.Status(); st.PairURL != "" || st.Approved || st.Code != paired.Code || st.Peer != "127.0.0.1" {
		t.Fatal("invalid desktop challenge")
	}
	p.post(t, "/pair", "", 403)
	p.key, p.code = paired.Key, paired.Code
}

func TestPairAndMinimalPermissions(t *testing.T) {
	p := newPhone(t, Hooks{Tasks: func() []Summary { t.Fatal("unauthorized listing"); return nil }}, time.Minute)
	resp, err := p.client.Get(p.origin + "/")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || strings.Contains(string(data), p.key) || resp.Header.Get("Content-Security-Policy") == "" {
		t.Fatal("unexpected public page")
	}
	if !strings.Contains(string(data), `<svg xmlns=`) || strings.Contains(string(data), "<!-- downplus-logo -->") {
		t.Fatal("missing inline phone logo")
	}
	p.pair(t)
	perms := Permissions{Clipboard: true}
	if p.Approve("wrong", perms) == nil || p.Approve(p.code, Permissions{}) == nil || p.Send("premature") == nil {
		t.Fatal("consent bypassed")
	}
	p.post(t, "/tasks", "", 403)
	p.post(t, "/request", `{"kind":"clipboard","text":"abc"}`, 403)
	if p.Approve(p.code, perms) != nil || p.Approve(p.code, Permissions{Config: true}) == nil {
		t.Fatal("approval replay")
	}
	p.post(t, "/tasks", "", 403)
	p.post(t, "/request", `{"kind":"concurrency","value":5}`, 400)
	if p.Send("hello") != nil || p.Send("overwrite") == nil {
		t.Fatal("invalid mailbox state")
	}
	for _, want := range []string{"hello", ""} {
		var v struct{ Text string }
		if json.Unmarshal([]byte(p.post(t, "/clipboard", "", 200)), &v) != nil || v.Text != want {
			t.Fatal("clipboard was not one-use")
		}
	}
	p.post(t, "/state?key=no", "", 404)
	p.post(t, "/approve", "", 404)
	p.key = "wrong"
	p.post(t, "/state", "", 403)
}

func TestLoopbackViewOnlyAndCreateOnly(t *testing.T) {
	const create = `{"kind":"handoff","url":"https://example.test/archive.zip"}`
	viewer := newPhone(t, Hooks{Tasks: func() []Summary {
		return []Summary{{ID: "desktop-task", Status: "downloading", Speed: 4096, Downloaded: 12, Total: 60}}
	}}, time.Minute)
	viewer.pair(t)
	if viewer.Approve(viewer.code, Permissions{Control: true}) == nil {
		t.Fatal("control requires task access")
	}
	if err := viewer.Approve(viewer.code, Permissions{Tasks: true}); err != nil {
		t.Fatal(err)
	}
	raw := viewer.post(t, "/tasks", "", 200)
	var items []Summary
	if strings.Contains(raw, `"id"`) || strings.Contains(raw, "desktop-task") || json.Unmarshal([]byte(raw), &items) != nil ||
		len(items) != 1 || items[0] != (Summary{Number: 1, Status: "downloading", Speed: 4096, Downloaded: 12, Total: 60}) {
		t.Fatal("unexpected read-only summary")
	}
	viewer.post(t, "/request", `{"kind":"pause","ticket":"1"}`, 400)
	viewer.post(t, "/request", create, 400)
	if viewer.Status().Pending != nil {
		t.Fatal("read-only proposal reached review")
	}

	var applied []Request
	creator := newPhone(t, Hooks{Apply: func(r Request) error { applied = append(applied, r); return nil }}, time.Minute)
	creator.pair(t)
	if err := creator.Approve(creator.code, Permissions{Handoff: true}); err != nil {
		t.Fatal(err)
	}
	creator.post(t, "/tasks", "", 403)
	creator.post(t, "/request", `{"kind":"handoff","url":"https://example.test/archive.zip","startPaused":false}`, 400)
	creator.post(t, "/request", create, 202)
	st := creator.Status()
	if st.Pending == nil || len(applied) != 0 || st.Pending.ExpiresAt != st.ExpiresAt || st.Pending.URL != "https://example.test/archive.zip" {
		t.Fatal("missing time-bounded review")
	}
	if creator.Decide(st.Pending.ID, true) != nil || len(applied) != 1 || applied[0] != *st.Pending {
		t.Fatal("approved task not delivered exactly once")
	}
}

func TestLoopbackTaskRefreshAndControl(t *testing.T) {
	lists := 0
	var applied []Request
	p := newPhone(t, Hooks{
		Tasks: func() []Summary {
			lists++
			first := Summary{ID: "desktop-task", Status: "downloading", Downloaded: int64(lists), Total: 100}
			if lists == 1 {
				return []Summary{first}
			}
			return []Summary{{ID: "new", Status: "pausing"}, first}
		},
		Apply: func(r Request) error { applied = append(applied, r); return nil },
	}, 5*time.Minute)
	p.pair(t)
	if err := p.Approve(p.code, Permissions{Tasks: true, Control: true}); err != nil {
		t.Fatal(err)
	}
	list := func() []Summary {
		t.Helper()
		var items []Summary
		if err := json.Unmarshal([]byte(p.post(t, "/tasks", "", 200)), &items); err != nil {
			t.Fatal(err)
		}
		return items
	}
	prev, next := list(), list()
	if len(prev) != 1 || len(next) != 2 || next[0].Number == prev[0].Number || next[0].ID != "" ||
		next[1].Number != prev[0].Number || next[1].Downloaded != 2 || next[1].ID == prev[0].ID {
		t.Fatal("refresh lost row identity, progress or ticket rotation")
	}
	p.post(t, "/request", `{"kind":"handoff","url":"https://example.test/a.zip"}`, 400)
	p.post(t, "/request", fmt.Sprintf(`{"kind":"pause","ticket":%q}`, prev[0].ID), 400)
	p.post(t, "/request", fmt.Sprintf(`{"kind":"resume","ticket":%q}`, next[1].ID), 400)
	p.post(t, "/request", fmt.Sprintf(`{"kind":"pause","ticket":%q}`, next[1].ID), 202)
	r := p.Status().Pending
	if r == nil || r.TaskID != "desktop-task" || r.TaskNumber != prev[0].Number || r.ExpiresAt >= p.Status().ExpiresAt || len(applied) != 0 {
		t.Fatal("wrong task review")
	}
	list() // A refresh must not change a decision already on the desktop.
	if p.Decide(r.ID, true) != nil || len(applied) != 1 || applied[0] != *r {
		t.Fatal("refresh changed the pending action")
	}
}

func TestLoopbackReviewEachOperation(t *testing.T) {
	var applied []Request
	p := newPhone(t, Hooks{
		Tasks: func() []Summary {
			return []Summary{
				{ID: "desktop-id", Status: "paused", Downloaded: 8, Total: 32},
				{ID: "desktop-id-2", Status: "downloading", Downloaded: 35, Total: 100},
			}
		},
		Apply: func(r Request) error { applied = append(applied, r); return nil },
	}, time.Minute)
	p.pair(t)
	if err := p.Approve(p.code, Permissions{Tasks: true, Control: true, Clipboard: true, Config: true, Handoff: true}); err != nil {
		t.Fatal(err)
	}
	var items []Summary
	raw := p.post(t, "/tasks", "", 200)
	if strings.Contains(raw, "desktop-id") || json.Unmarshal([]byte(raw), &items) != nil || len(items) != 2 || items[0].ID == "" || items[1].ID == "" {
		t.Fatal("task ID not aliased")
	}
	for _, invalid := range []string{
		`{"kind":"pause","ticket":"desktop-id"}`, `{"kind":"delete","ticket":"x"}`, `{"kind":"command","text":"abc"}`,
		`{"kind":"clipboard","text":"abc","path":"somewhere"}`, `{"kind":"clipboard","text":"abc"} {}`,
		`{"kind":"clipboard","text":"` + strings.Repeat("x", 2049) + `"}`, `{"kind":"clipboard","text":"a\u202ehi"}`,
		`{"kind":"handoff","url":"https://example.test/a?token=private"}`, `{"kind":"speedLimit"}`, `{"kind":"speedLimit","value":1}`,
		`{"kind":"concurrency","value":17}`, `{"kind":"concurrency","value":3,"text":"extra"}`, `{"kind":"directory","value":1}`,
	} {
		p.post(t, "/request", invalid, 400)
	}
	msg := `{"kind":"clipboard","text":"manual transfer"}`
	p.post(t, "/request", msg, 202)
	denied := p.Status().Pending.ID
	if p.Decide(denied, false) != nil || len(applied) != 0 {
		t.Fatal("denied request executed")
	}
	for i, body := range []string{
		fmt.Sprintf(`{"kind":"resume","ticket":%q}`, items[0].ID), fmt.Sprintf(`{"kind":"pause","ticket":%q}`, items[1].ID), msg,
		`{"kind":"handoff","url":"https://example.test/file.zip"}`, `{"kind":"concurrency","value":6}`, `{"kind":"speedLimit","value":0}`,
	} {
		p.post(t, "/request", body, 202)
		p.post(t, "/request", msg, 409)
		r := p.Status().Pending
		if r == nil || p.Decide(denied, true) == nil || len(applied) != i {
			t.Fatal("wrong review accepted")
		}
		r.Text = "replaced"
		if p.Decide(r.ID, true) != nil || len(applied) != i+1 || p.Decide(r.ID, true) == nil || applied[i].Text == "replaced" {
			t.Fatal("review not immutable and single use")
		}
	}
	if applied[0].TaskID != "desktop-id" || applied[2].Text != "manual transfer" || applied[4].Value != 6 {
		t.Fatal("wrong operation delivered")
	}
	p.post(t, "/request", msg, 202)
	id := p.Status().Pending.ID
	p.mu.Lock()
	p.pendingUntil = time.Now()
	p.mu.Unlock()
	if p.Decide(id, true) == nil || p.Status().Pending != nil {
		t.Fatal("expired review accepted")
	}
	p.post(t, "/request", msg, 202)
	id = p.Status().Pending.ID
	p.Close()
	if p.Decide(id, true) == nil || p.Status().Active || p.Send("abc") == nil {
		t.Fatal("revocation failed")
	}
}

func TestNetworkExpiryAndFailure(t *testing.T) {
	if _, err := Start("127.0.0.1", Hooks{}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("arbitrary address accepted")
	}
	s := Session{prefix: netip.MustParsePrefix("192.168.4.2/24")}
	if !s.allowed(netip.MustParseAddr("192.168.4.9")) || s.allowed(netip.MustParseAddr("192.168.5.9")) || s.allowed(netip.MustParseAddr("192.168.4.2")) {
		t.Fatal("peer boundary failed")
	}
	p := newPhone(t, Hooks{Apply: func(Request) error { return errors.New("private-diagnostic") }}, time.Minute)
	p.pair(t)
	if err := p.Approve(p.code, Permissions{Config: true}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ peer, origin, host string }{
		{"127.0.0.2:8123", p.origin, p.Status().Address}, {"127.0.0.1:8123", "", p.Status().Address}, {"127.0.0.1:8123", p.origin, "other"},
	} {
		r := httptest.NewRequest("POST", "/state", nil)
		r.Host, r.RemoteAddr = test.host, test.peer
		r.Header.Set("Origin", test.origin)
		r.Header.Set("Authorization", "Bearer "+p.key)
		w := httptest.NewRecorder()
		p.handle(w, r)
		if w.Code != 403 {
			t.Fatal("bad peer, origin or host accepted")
		}
	}
	p.post(t, "/request", `{"kind":"concurrency","value":2}`, 202)
	if p.Decide(p.Status().Pending.ID, true) != ErrUnavailable || strings.Contains(p.post(t, "/state", "", 200), "private-diagnostic") {
		t.Fatal("internal error leaked")
	}
	short := newPhone(t, Hooks{}, 80*time.Millisecond)
	deadline := time.Now().Add(2 * time.Second)
	for short.Status().Active && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if short.Status().Active {
		t.Fatal("expiry missed")
	}
	for {
		resp, err := short.client.Get(short.origin + "/")
		if err != nil {
			break
		}
		resp.Body.Close()
		if time.Now().After(deadline) {
			t.Fatal("listener still running")
		}
	}
}

func TestPublicFileLinks(t *testing.T) {
	for _, raw := range []string{"https://example.test/file.zip", "https://8.8.8.8/test", "https://cdn.example.org/pub/archive-01.dat"} {
		if !PublicHTTPS(raw) {
			t.Errorf("unexpected refusal %q", raw)
		}
	}
	for _, raw := range []string{"http://example.test/a", "https://u:p@example.test/a", "https://example.test/a?q=abc", "https://example.test/a#fragment", "https://example.test/../a", "https://example.test/a%2Fb", "https://example.test:8123/a", "https://127.1/a", "https://10.0.0.1/a", "https://[::1]/a", "https://100.64.0.1/a", "https://localhost/a", "https://host.local/a", "https://home.lan/a", "https://a.internal/a", "file:///tmp/a"} {
		if PublicHTTPS(raw) {
			t.Errorf("accepted %q", raw)
		}
	}
}
