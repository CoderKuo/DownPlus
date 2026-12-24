package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/control"
	"downplus/internal/control/protocol"
	"downplus/internal/runtimeapp"
)

const shareOp = "add24ed2-f07a-4b96-b17a-4656987358cc"
const sampleID = "AAAAAAAAAAAAAAAAAAAAAA"

func TestOnlineShareLoopback(t *testing.T) {
	token, err := protocol.LoadToken(filepath.Join(t.TempDir(), "private"), true)
	if err != nil {
		t.Fatal(err)
	}
	events := &control.Events{}
	app, err := runtimeapp.OpenDaemon(t.TempDir(), t.TempDir(), events.Publish, control.DownloadClient())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	srv := httptest.NewUnstartedServer(nil)
	api, err := control.New(app.Manager, events, "http://"+srv.Listener.Addr().String(), token, "")
	if err != nil {
		t.Fatal(err)
	}
	api.EnableShares()
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Referer() != "" || r.URL.RawQuery != "" || (r.Method == http.MethodGet) != (r.Header.Get("Authorization") == "") {
			t.Error("unexpected authentication scope")
		}
		api.ServeHTTP(w, r)
	})
	srv.Start()
	defer srv.Close()
	s := &TaskService{}
	defer s.closeOnlineShares()
	code := "DP1.p.e30." + strings.Repeat("A", 43)
	publish := func() protocol.PublishedShare {
		out, err := s.PublishShare(t.Context(), shareOp, srv.URL, token, code, 60, 1)
		if err != nil || out.MaxReads != 1 || out.ExpiresAt <= time.Now().UnixMilli() {
			t.Fatal("failed to publish", err)
		}
		return out
	}
	first := publish()
	value, err := s.FetchShare(t.Context(), shareOp, srv.URL, first.ID)
	if err != nil || value.Code != code || value.ExpiresAt != first.ExpiresAt {
		t.Fatal("read", err)
	}
	if out, err := s.FetchShare(t.Context(), shareOp, srv.URL, first.ID); err == nil || out.Code != "" {
		t.Fatal("read limit")
	}
	second := publish()
	if err := s.RevokeShare(t.Context(), shareOp, srv.URL, token, second.ID); err != nil {
		t.Fatal(err)
	}
	if out, err := s.FetchShare(t.Context(), shareOp, srv.URL, second.ID); err == nil || out.Code != "" {
		t.Fatal("read revoked share")
	}
	if len(app.List().Tasks) != 0 {
		t.Fatal("created task during sharing")
	}
}

func TestOnlineShareCancelAndShutdown(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		s := &TaskService{}
		started, stopped := make(chan struct{}), make(chan struct{})
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			select {
			case <-r.Context().Done():
				close(stopped)
			case <-ctx.Done():
			}
		}))
		defer srv.Close()
		defer cancel()
		finished := make(chan error, 1)
		go func() { _, err := s.FetchShare(ctx, shareOp, srv.URL, sampleID); finished <- err }()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if _, err := s.FetchShare(ctx, shareOp, srv.URL, sampleID); err == nil {
			t.Fatal("duplicate operation")
		}
		if shutdown {
			s.closeOnlineShares()
		} else {
			s.CancelShareOperation(shareOp)
		}
		select {
		case err := <-finished:
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		select {
		case <-stopped:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if len(s.onlineShares.ops) != 0 {
			t.Fatal("operation retained")
		}
		cancel()
	}
}

func TestOnlineShareEndpointAndReplyBounds(t *testing.T) {
	s := &TaskService{}
	defer s.closeOnlineShares()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch requests.Add(1) {
		case 1:
			http.Redirect(w, r, "/another", http.StatusTemporaryRedirect)
		case 2:
			fmt.Fprintf(w, `{"code":"DP1.p.e30.%s","expiresAt":1}`, strings.Repeat("A", 43))
		case 3:
			fmt.Fprintf(w, `{"code":"DP1.p.e30.%s","expiresAt":%d}%s`, strings.Repeat("A", 43), time.Now().Add(time.Minute).UnixMilli(), strings.Repeat(" ", protocol.MaxShareCode+2048))
		case 4:
			w.WriteHeader(http.StatusOK)
		default:
			t.Error("unexpected request")
		}
	}))
	defer srv.Close()
	for _, raw := range []string{"", srv.URL + "/a", srv.URL + "?query", srv.URL + "#id", "http://localhost", "http://192.168.1.2", "https://127.0.0.1", "https://name:pass@example.org", "https://device.local"} {
		if _, err := s.FetchShare(t.Context(), shareOp, raw, sampleID); err == nil {
			t.Error("invalid service")
		}
	}
	if _, err := s.FetchShare(t.Context(), shareOp, srv.URL, "../tasks"); err == nil {
		t.Fatal("invalid id")
	}
	for range 3 {
		if out, err := s.FetchShare(t.Context(), shareOp, srv.URL, sampleID); err == nil || out.Code != "" || strings.Contains(err.Error(), sampleID) {
			t.Fatal("invalid response accepted or error exposed id")
		}
	}
	token, err := protocol.LoadToken(filepath.Join(t.TempDir(), "private"), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeShare(t.Context(), shareOp, srv.URL, token, sampleID); err == nil {
		t.Fatal("unexpected success status accepted for delete")
	}
	if requests.Load() != 4 {
		t.Fatal("redirect followed or skipped request")
	}
}
