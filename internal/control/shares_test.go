package control

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/control/protocol"
)

var testEnvelope = "DP1.p.e30." + strings.Repeat("A", 43)

func shareRequest(f fixture, method, target, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Host = protocol.DefaultListen
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	return w
}

func TestShareAPIFlowAndAuthorization(t *testing.T) {
	f := setup(t, nil)
	body := `{"code":"` + testEnvelope + `","ttlSeconds":60,"maxReads":1}`
	check := func(method, target, payload, key string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := shareRequest(f, method, target, payload, key)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), f.token) {
			t.Fatalf("unexpected %s result %d, want %d", method, w.Code, status)
		}
		return w
	}
	check("POST", "/api/shares", body, f.token, 404)
	check("GET", "/api/shares/"+strings.Repeat("A", 22), "", "", 401)
	f.EnableShares()
	now := time.Unix(1000, 0)
	f.shares.now = func() time.Time { return now }
	check("POST", "/api/shares", body, "", 401)
	check("POST", "/api/shares", body, f.browser, 401)
	check("POST", "/api/shares", strings.TrimSuffix(body, "}")+`,"other":true}`, f.token, 400)
	check("POST", "/api/shares", body+"{}", f.token, 400)
	create := func() string {
		t.Helper()
		w := check("POST", "/api/shares", body, f.token, 201)
		var result protocol.PublishedShare
		if json.Unmarshal(w.Body.Bytes(), &result) != nil || !protocol.ValidShareID(result.ID) || result.MaxReads != 1 || result.ExpiresAt != now.Add(time.Minute).UnixMilli() || strings.Contains(w.Body.String(), testEnvelope) {
			t.Fatal("invalid publish response")
		}
		return "/api/shares/" + result.ID
	}
	path := create()
	for _, target := range []string{path + "?x=1", path + "?", "/api/shares/%2e%2e", "/api/shares/a%2Fb"} {
		check("GET", target, "", "", 400)
	}
	for _, test := range []struct{ host, origin string }{{protocol.DefaultListen, "https://other.example.org"}, {"other.example.org", ""}} {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = test.host
		r.Header.Set("Origin", test.origin)
		w := httptest.NewRecorder()
		f.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatal("foreign origin or host accepted")
		}
	}
	check("GET", path, "body", "", 400)
	check("DELETE", path, "", "", 401)
	check("DELETE", path, "", f.browser, 401)
	check("DELETE", path, "body", f.token, 400)
	check("GET", path+"/extra", "", "", 404)
	check("GET", "/api/tasks", "", "", 401)
	w := check("GET", path, "", "", 200)
	var value protocol.ReceivedShare
	if json.Unmarshal(w.Body.Bytes(), &value) != nil || value.Code != testEnvelope || value.ExpiresAt != now.Add(time.Minute).UnixMilli() {
		t.Fatal("anonymous read failed")
	}
	check("GET", path, "", "", 410)
	path = create()
	check("DELETE", path, "", f.token, 204)
	check("DELETE", path, "", f.token, 404)
	check("GET", path, "", "", 404)
	path = create()
	now = now.Add(time.Minute)
	check("GET", path, "", "", 410)
	check("DELETE", path, "", f.token, 404)
}

func TestShareConcurrentReadLimitAndCancellation(t *testing.T) {
	store := newShareStore()
	in := protocol.PublishShare{Code: testEnvelope, TTLSeconds: 60, MaxReads: 3}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := store.create(ctx, in); err != context.Canceled || len(store.items) != 0 {
		t.Fatal("canceled create")
	}
	out, err := store.create(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.read(ctx, out.ID); err != context.Canceled {
		t.Fatal("canceled read")
	}
	if err := store.revoke(ctx, out.ID); err != context.Canceled {
		t.Fatal("canceled revoke")
	}
	var success atomic.Int32
	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() {
			if _, err := store.read(t.Context(), out.ID); err == nil {
				success.Add(1)
			} else if err != errShareGone {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if success.Load() != 3 || len(store.items) != 0 || store.bytes != 0 {
		t.Fatal("read limit or cleanup")
	}
}

func TestShareCapacityDoesNotEvict(t *testing.T) {
	store := newShareStore()
	now := time.Unix(1000, 0)
	store.now = func() time.Time { return now }
	in := protocol.PublishShare{Code: testEnvelope, TTLSeconds: 60, MaxReads: 1}
	var first string
	for i := range shareMaxItems {
		out, err := store.create(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = out.ID
		}
	}
	if _, err := store.create(t.Context(), in); err != errShareFull {
		t.Fatal("full store accepted share")
	}
	if result, err := store.read(t.Context(), first); err != nil || result.Code != in.Code {
		t.Fatal("evicted active share")
	}
	if _, err := store.create(t.Context(), in); err != nil {
		t.Fatal("exhausted code still occupying slot")
	}
	now = now.Add(time.Minute)
	if _, err := store.create(t.Context(), in); err != nil || len(store.items) != 1 || store.bytes != len(in.Code) {
		t.Fatal("expired content retained")
	}
}

func TestShareValidation(t *testing.T) {
	for _, tc := range []struct {
		ttl   int64
		reads int
		valid bool
	}{
		{59, 1, false}, {60, 1, true}, {604800, 100, true}, {604801, 1, false}, {60, 0, false}, {60, 101, false},
	} {
		in := protocol.PublishShare{Code: testEnvelope, TTLSeconds: tc.ttl, MaxReads: tc.reads}
		if in.Valid() != tc.valid {
			t.Error(tc)
		}
	}
	enc := base64.RawURLEncoding.EncodeToString
	if !protocol.ValidShareCode("DP1.e." + enc(make([]byte, 16)) + "." + enc(make([]byte, 12)) + "." + enc(make([]byte, 128))) {
		t.Fatal("encrypted envelope")
	}
	for _, v := range []string{"", "DP1.", "DP1.x", "DP1.p.e30.bad", testEnvelope + "\r\n", testEnvelope + ".", strings.Replace(testEnvelope, "e30", "中文", 1), "DP1.p." + strings.Repeat("A", protocol.MaxShareCode) + "." + enc(make([]byte, 32))} {
		if protocol.ValidShareCode(v) {
			t.Fatal("invalid envelope accepted")
		}
	}
}
