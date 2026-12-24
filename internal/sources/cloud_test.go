package sources

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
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
)

func TestCloudPresignedTransfers(t *testing.T) {
	const data = "local content"
	const query = "X-Amz-Signature=only-a-test&part=2%20a"
	var gets, puts atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != query || r.URL.EscapedPath() != "/bucket/path%20to/file" || r.Header.Get("Authorization") != "" {
			t.Error("signature request changed")
		}
		switch r.Method {
		case "GET":
			gets.Add(1)
			h := sha256.Sum256([]byte(data))
			w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(h[:]))
			io.WriteString(w, data)
		case "PUT":
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != data || r.ContentLength != int64(len(data)) || r.Header.Get("If-None-Match") != "*" {
				t.Error("PUT constraints not respected")
			}
			if puts.Add(1) > 1 {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			w.WriteHeader(http.StatusOK)
		default:
			t.Error("unexpected method")
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dir"), 0700); err != nil {
		t.Fatal(err)
	}
	m := newManager(t, t.TempDir(), srv.Client(), nil)
	q := CloudRequest{Protocol: "s3", Action: "download", URL: srv.URL + "/bucket/path%20to/file?" + query, Path: "dir/file.bin"}
	if _, err := m.Cloud(t.Context(), root, q); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Cloud(t.Context(), root, q); !errors.Is(err, errTarget) {
		t.Fatalf("overwrite check: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "dir", "file.bin"))
	if err != nil || string(b) != data {
		t.Fatalf("invalid content %q: %v", b, err)
	}
	q.Action = "upload"
	if _, err := m.Cloud(t.Context(), root, q); !errors.Is(err, errConfirm) {
		t.Fatal("unconfirmed upload")
	}
	q.Confirm = true
	if _, err := m.Cloud(t.Context(), root, q); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Cloud(t.Context(), root, q); err == nil || strings.Contains(err.Error(), "only-a-test") {
		t.Fatalf("conditional PUT: %v", err)
	}
	if puts.Load() != 2 || gets.Load() != 1 {
		t.Fatalf("transfers: %d %d", gets.Load(), puts.Load())
	}
	if files, err := os.ReadDir(m.dir); err != nil || len(files) > 0 {
		t.Fatal("persisted cloud request")
	}
}

func TestCloudFailedDownloadNotPublished(t *testing.T) {
	root := t.TempDir()
	var unexpected atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/partial":
			w.WriteHeader(http.StatusPartialContent)
		case "/digest":
			w.Header().Set("X-Amz-Checksum-Sha256", "bad")
		case "/truncated":
			w.Header().Set("Content-Length", "123")
		case "/large":
			w.Header().Set("Content-Length", fmt.Sprint(maxObject+1))
		case "/changed":
			if err := os.WriteFile(filepath.Join(root, "changed"), []byte("existing"), 0600); err != nil {
				t.Error(err)
			}
		case "/redirect":
			http.Redirect(w, r, "/other?sig=hidden", http.StatusTemporaryRedirect)
			return
		case "/encoding":
			w.Header().Set("Content-Encoding", "gzip")
		case "/accepted":
			w.WriteHeader(http.StatusAccepted)
		default:
			unexpected.Add(1)
		}
		io.WriteString(w, "bad-data")
	}))
	defer srv.Close()
	m := newManager(t, t.TempDir(), srv.Client(), nil)
	for _, name := range []string{"partial", "digest", "truncated", "large", "changed", "redirect", "encoding", "accepted"} {
		q := CloudRequest{Protocol: "webdav", Action: "download", URL: srv.URL + "/" + name + "?sig=hidden", Path: name}
		if _, err := m.Cloud(t.Context(), root, q); err == nil || strings.Contains(err.Error(), "hidden") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 1 || files[0].Name() != "changed" || unexpected.Load() != 0 {
		t.Fatalf("unexpected files/requests: %+v %v", files, err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "changed")); err != nil || string(b) != "existing" {
		t.Fatal("concurrent local file overwritten")
	}
}

func TestCloudLocalScope(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer srv.Close()
	m := newManager(t, t.TempDir(), srv.Client(), nil)
	bad := []string{"../file", "..", "sub/../file", "C:/system/file", `..\file`, "nested//path", ".", "nul", "file.txt:stream", "task.ID.downplus", filepath.Join(outside, "file")}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err == nil {
		bad = append(bad, "link/file")
	}
	for _, name := range bad {
		for _, action := range []string{"download", "upload"} {
			q := CloudRequest{Protocol: "webdav", Action: action, URL: srv.URL + "/file", Path: name, Confirm: true}
			if _, err := m.Cloud(t.Context(), root, q); err == nil {
				t.Fatalf("accepted %s %s", action, name)
			}
		}
	}
	for _, q := range []CloudRequest{
		{Protocol: "webdav", Action: "list", URL: "http://example.invalid/"},
		{Protocol: "webdav", Action: "delete", URL: srv.URL + "/", Confirm: true},
		{Protocol: "webdav", Action: "move", URL: srv.URL + "/file", Destination: "https://other.invalid/new", Confirm: true},
		{Protocol: "s3", Action: "download", URL: srv.URL + "/x/%2e%2e/file?Signature=mock", Path: "item"},
		{Protocol: "s3", Action: "download", URL: srv.URL + "/unsigned", Path: "item"},
		{Protocol: "s3", Action: "download", URL: srv.URL + "/x?Signature=", Path: "item"},
		{Protocol: "webdav", Action: "mkdir", URL: srv.URL + "/x", Username: "user", Confirm: true},
		{Protocol: "s3", Action: "list", URL: srv.URL},
		{Protocol: "webdav", Action: "list", URL: "https://user:pass@server.invalid/"},
	} {
		if _, err := m.Cloud(t.Context(), root, q); err == nil {
			t.Fatal("unauthorized action")
		}
	}
	if requests.Load() != 0 {
		t.Fatal("invalid input generated network activity")
	}
}

func TestCloudCancellation(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "chunk")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()
	root := t.TempDir()
	m := newManager(t, t.TempDir(), srv.Client(), nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := m.Cloud(ctx, root, CloudRequest{Protocol: "s3", Action: "download", URL: srv.URL + "/file?Signature=mock", Path: "file"})
		done <- err
	}()
	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(root); err != nil || len(files) != 0 {
		t.Fatalf("published or left an incomplete file: %v", files)
	}
}

func TestSourceConcurrencyLimit(t *testing.T) {
	started := make(chan struct{}, 5)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { started <- struct{}{}; <-r.Context().Done() }))
	defer srv.Close()
	m := newManager(t, t.TempDir(), srv.Client(), nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, cap(m.slots))
	for range cap(m.slots) {
		go func() { _, err := m.Resolve(ctx, srv.URL+"/test.meta4"); done <- err }()
	}
	for range cap(m.slots) {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	short, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	if _, err := m.Resolve(short, srv.URL+"/test.meta4"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slot wait: %v", err)
	}
	if len(started) != 0 {
		t.Fatal("exceeded concurrency bound")
	}
	cancel()
	for range cap(m.slots) {
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}
