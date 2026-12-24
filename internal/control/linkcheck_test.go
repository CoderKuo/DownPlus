package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLinkCheckerHeadOnlyAndSensitiveURL(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodHead {
			t.Fatalf("unexpected method %s", r.Method)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), ContentLength: 123, Body: http.NoBody, Request: r}, nil
	})}
	checks, err := NewLinkChecker(client).Check(context.Background(), []LinkCheckInput{{URL: "https://example.com/file?token=secret"}})
	if err != nil || len(checks) != 1 || checks[0].Status != "available" || checks[0].Size == nil || *checks[0].Size != 123 {
		t.Fatalf("checks=%+v err=%v", checks, err)
	}
	encoded, _ := json.Marshal(checks)
	if strings.Contains(string(encoded), "secret") || strings.Contains(string(encoded), "example.com") {
		t.Fatal("response leaked input URL", string(encoded))
	}
}

func TestLinkCheckerCancellationAndLoopbackInjection(t *testing.T) {
	entered := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := NewLoopbackTestLinkChecker(&http.Client{Timeout: 4 * time.Second}).Check(ctx, []LinkCheckInput{{URL: server.URL + "/file"}})
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("request did not reach the local test server")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancellation")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled check did not return")
	}
	if IsPublicFileURL(server.URL + "/file") {
		t.Fatal("production URL policy admitted loopback")
	}
}

func TestLinkCheckerRejectsInvalidTargetsAndBounds(t *testing.T) {
	c := NewLinkChecker(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid target reached transport")
		return nil, nil
	})})
	results, err := c.Check(context.Background(), []LinkCheckInput{{URL: "http://127.0.0.1/a"}})
	if err != nil || results[0].Status != "unknown" {
		t.Fatalf("results=%+v err=%v", results, err)
	}
	if _, err := c.Check(context.Background(), make([]LinkCheckInput, maxLinkChecks+1)); err == nil {
		t.Fatal("accepted oversized batch")
	}
}
