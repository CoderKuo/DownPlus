package fleet

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/control/protocol"
)

func TestNodeIsolationAndWireFormat(t *testing.T) {
	f := openTest(t, t.TempDir())
	newNode := func(name string, useTLS bool) (Entry, *atomic.Int32) {
		token := testToken()
		requests := new(atomic.Int32)
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+token || r.URL.RawQuery != "" {
				t.Error("wrong session or query")
				w.WriteHeader(401)
				return
			}
			if r.Method == http.MethodPost && r.Header.Get("Content-Type") != "application/json" {
				t.Error("missing JSON content type")
			}
			decode := json.NewDecoder(r.Body)
			decode.DisallowUnknownFields()
			w.Header().Set("Content-Type", "application/json")
			switch r.Method + " " + r.URL.Path {
			case "GET /api/tasks":
				_ = json.NewEncoder(w).Encode(protocol.State{Snapshot: true, Tasks: []protocol.Task{{ID: "same-id", Name: name, Status: "downloading", Total: -1, Downloaded: 123, Speed: 4096, Issue: token, SHA256: token}}})
			case "POST /api/actions":
				var action protocol.Action
				if decode.Decode(&action) != nil || action != (protocol.Action{Action: name, ID: "same-id"}) {
					t.Error("action reached the wrong node or had unexpected fields")
				}
				w.WriteHeader(204)
			case "POST /api/tasks":
				var in protocol.Create
				if decode.Decode(&in) != nil || len(in.Tasks) != 1 || in.Tasks[0] != (protocol.Input{URL: "https://files.example.org/" + name, StartPaused: true}) {
					t.Error("wrong input or destination")
				}
				w.WriteHeader(201)
				_ = json.NewEncoder(w).Encode(protocol.Created{IDs: []string{"new"}})
			default:
				t.Error("unexpected request")
				w.WriteHeader(400)
			}
		})
		srv := httptest.NewUnstartedServer(h)
		if useTLS {
			srv.StartTLS()
		} else {
			srv.Start()
		}
		t.Cleanup(srv.Close)
		n, err := f.Add(name, "server", srv.URL, token)
		if err != nil {
			t.Fatal(err)
		}
		if useTLS {
			pool := x509.NewCertPool()
			pool.AddCert(srv.Certificate())
			f.sessions[n.ID].client.Transport.(*http.Transport).TLSClientConfig.RootCAs = pool
		}
		return n, requests
	}
	a, countA := newNode("pause", false)
	b, countB := newNode("resume", true)
	c, countC := newNode("retry", false)
	_, _ = f.List()
	if countA.Load()+countB.Load()+countC.Load() != 0 {
		t.Fatal("contacted a node during registration/listing")
	}
	for _, n := range []Entry{a, b, c} {
		tasks, err := f.Tasks(t.Context(), n.ID)
		if err != nil || len(tasks) != 1 || tasks[0] != (Task{ID: "same-id", Name: n.Name, Status: "downloading", Downloaded: 123, Total: -1, Speed: 4096}) {
			t.Fatal("wrong snapshot", err)
		}
		if err := f.Action(t.Context(), n.ID, "same-id", n.Name); err != nil {
			t.Fatal(err)
		}
		if err := f.Create(t.Context(), n.ID, "https://files.example.org/"+n.Name, true); err != nil {
			t.Fatal(err)
		}
	}
	if f.Action(t.Context(), b.ID, "same-id", "remove") == nil || f.Action(t.Context(), b.ID, "../x", "pause") == nil || f.Action(t.Context(), "absent", "same-id", "pause") == nil {
		t.Fatal("invalid action allowed")
	}
	for _, link := range []string{"", "file:///a", "http://localhost/a", "http://192.168.1.1", "https://user@example.org/a", "https://example.org/\nother", "https://example.org/" + strings.Repeat("x", protocol.MaxURL)} {
		if err := f.Create(t.Context(), b.ID, link, false); !errors.Is(err, errLink) {
			t.Fatal("invalid input allowed")
		}
	}
	if countA.Load() != 3 || countB.Load() != 3 || countC.Load() != 3 {
		t.Fatal("unexpected number of requests")
	}
}

func TestRefuseRedirectAndUntrustedCertificate(t *testing.T) {
	f := openTest(t, t.TempDir())
	var followed atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Store(true) }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	n, err := f.Add("Redirect", "computer", redirect.URL, testToken())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Action(t.Context(), n.ID, "same-id", "pause"); err == nil || err.Error() != "fleet.redirect" || followed.Load() {
		t.Fatal("unsafe redirect")
	}
	tlsServer := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("untrusted endpoint reached") }))
	tlsServer.Config.ErrorLog = log.New(io.Discard, "", 0)
	tlsServer.StartTLS()
	defer tlsServer.Close()
	n, err = f.Add("Untrusted", "server", tlsServer.URL, testToken())
	if err != nil {
		t.Fatal(err)
	}
	f.sessions[n.ID].client.Transport.(*http.Transport).TLSClientConfig.RootCAs = x509.NewCertPool()
	if _, err := f.Tasks(t.Context(), n.ID); err == nil || err.Error() != "fleet.certificate" {
		t.Fatal("certificate not verified")
	}
}

func TestInvalidSnapshotsAndErrorsNeverEchoSecrets(t *testing.T) {
	f := openTest(t, t.TempDir())
	token := testToken()
	for i, body := range []string{
		token, `{"snapshot":true,"tasks":[]}`, `{"snapshot":false,"tasks":[]}`, `{"snapshot":true}`, `{"snapshot":true,"tasks":[]} {}`,
		`{"snapshot":true,"tasks":[{"id":"a","name":"file","status":"paused","speed":-1}]}`,
		`{"snapshot":true,"tasks":[{"id":"a","name":"file","status":"constructor"}]}`,
		`{"snapshot":true,"tasks":[],"secret":"x"}`,
		`{"snapshot":true,"tasks":[{"id":"a","name":"file","status":"paused"},{"id":"a","name":"file","status":"paused"}]}`,
		`{"snapshot":true,"tasks":[{"id":"a","name":"File-` + strings.ToUpper(token) + `","status":"paused"}]}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if i == 0 {
				w.WriteHeader(401)
			}
			_, _ = io.WriteString(w, body)
		}))
		n, err := f.Add("Node", "computer", srv.URL, token)
		if err != nil {
			t.Fatal(err)
		}
		tasks, err := f.Tasks(t.Context(), n.ID)
		srv.Close()
		if i == 1 {
			if err != nil || tasks == nil || len(tasks) != 0 {
				t.Fatal("empty snapshot")
			}
		} else if tasks != nil || err == nil || i == 0 && err.Error() != "fleet.auth" || i != 0 && !errors.Is(err, errResponse) {
			t.Fatalf("unsafe response for case %d", i)
		}
		if err := f.Remove(n.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDisconnectCancelsOnlySelectedNode(t *testing.T) {
	f := openTest(t, t.TempDir())
	entered := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))
	defer srv.Close()
	a, err := f.Add("A", "computer", srv.URL, testToken())
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.Add("B", "server", "https://nas.example.org", testToken())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := f.Tasks(ctx, a.ID); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("request did not start")
	}
	if _, err := f.SetToken(a.ID, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, errLocked) {
			t.Fatal("stale result", err)
		}
	case <-ctx.Done():
		t.Fatal("in-flight request not canceled")
	}
	nodes, err := f.List()
	if err != nil || len(nodes) != 2 || nodes[0].HasToken || nodes[1] != b {
		t.Fatal("wrong node disconnected")
	}
}
