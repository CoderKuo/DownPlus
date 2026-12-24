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
)

func davItem(href, kind, etag string) string {
	return fmt.Sprintf(`<response><href>%s</href><propstat><prop>
		<resourcetype>%s</resourcetype><getetag>%s</getetag><getcontentlength>4</getcontentlength>
		</prop><status>HTTP/1.1 200 OK</status></propstat></response>`, href, kind, etag)
}

func TestWebDAVOperations(t *testing.T) {
	var mutations atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pw, ok := r.BasicAuth()
		if !ok || user != "test" || pw != "mock" {
			t.Error("wrong mock credentials")
		}
		switch r.Method {
		case "PROPFIND":
			body, err := io.ReadAll(r.Body)
			if err != nil || !strings.Contains(string(body), "resourcetype") {
				t.Error("missing requested properties")
			}
			w.WriteHeader(http.StatusMultiStatus)
			io.WriteString(w, `<multistatus xmlns="DAV:">`)
			if r.URL.Path == "/dir/" {
				if r.Header.Get("Depth") != "1" {
					t.Error("list requested wrong depth")
				}
				io.WriteString(w, davItem("/dir/", "<collection/>", `"tag"`))
				io.WriteString(w, davItem("/dir/a%20b.txt", "", `"tag"`))
				io.WriteString(w, davItem("sub/", "<collection/>", `"tag"`))
				for _, bad := range []string{"/elsewhere/file", "https://other.invalid/dir/x", "/dir/secret?token=do-not-expose", "/dir/sub/nested", "/dir/%2e%2e/x", "/dir/f%5Cx"} {
					io.WriteString(w, davItem(bad, "", `"tag"`))
				}
			} else {
				if r.Header.Get("Depth") != "0" {
					t.Error("operation without scoped metadata request")
				}
				kind, tag := "", `"tag"`
				if r.URL.Path == "/dir/folder" {
					kind = "<collection/>"
				}
				if r.URL.Path == "/dir/weak" {
					tag = `W/"tag"`
				}
				io.WriteString(w, davItem(r.URL.EscapedPath(), kind, tag))
			}
			io.WriteString(w, `</multistatus>`)
		case "MOVE", "COPY", "DELETE":
			if r.URL.Path != "/dir/a b.txt" || r.Header.Get("If-Match") != `"tag"` {
				t.Errorf("unsafe %s", r.Method)
			}
			mutations.Add(1)
			if r.Method == "DELETE" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if r.Header.Get("Overwrite") != "F" || r.Header.Get("Destination") != "https://"+r.Host+"/dir/dest" {
				t.Error("wrong destination or missing overwrite guard")
			}
			w.WriteHeader(http.StatusCreated)
		case "MKCOL", "PUT":
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("missing create guard")
			}
			if r.Method == "PUT" {
				if b, err := io.ReadAll(r.Body); err != nil || string(b) != "mock" {
					t.Error("bad upload")
				}
			}
			mutations.Add(1)
			w.WriteHeader(http.StatusCreated)
		case "GET":
			io.WriteString(w, "mock")
		default:
			t.Errorf("unexpected request %s", r.Method)
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	m := newManager(t, t.TempDir(), srv.Client(), nil)
	m.lookup = func(service, username string) (string, error) {
		if service != "DownPlus WebDAV "+srv.URL || username != "test" {
			return "", errors.New("wrong scope")
		}
		return "mock", nil
	}
	q := CloudRequest{Protocol: "webdav", Action: "list", URL: srv.URL + "/dir/", Username: "test"}
	entries, err := m.Cloud(t.Context(), root, q)
	if err != nil || len(entries) != 2 || entries[0].Name != "a b.txt" || entries[0].URL != q.URL+"a%20b.txt" || entries[0].Size != 4 || !entries[1].Directory {
		t.Fatalf("entries: %+v %v", entries, err)
	}
	q.Path = "file.bin"
	q.Destination = q.URL + "dest"
	q.URL = entries[0].URL
	for _, action := range []string{"download", "upload", "mkdir", "copy", "move", "delete"} {
		q.Action = action
		q.Confirm = false
		if action != "download" {
			if _, err := m.Cloud(t.Context(), root, q); !errors.Is(err, errConfirm) {
				t.Fatalf("%s without confirmation: %v", action, err)
			}
			q.Confirm = true
		}
		if _, err := m.Cloud(t.Context(), root, q); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	for _, bad := range []string{"weak", "folder"} {
		q.URL = srv.URL + "/dir/" + bad
		if _, err := m.Cloud(t.Context(), root, q); err == nil {
			t.Fatal("unsafe delete")
		}
	}
	if mutations.Load() != 5 {
		t.Fatalf("mutations: %d", mutations.Load())
	}
	if got, err := os.ReadFile(filepath.Join(root, "file.bin")); err != nil || string(got) != "mock" {
		t.Fatalf("unexpected local file: %q %v", got, err)
	}
}

func TestWebDAVAuthScopeAndCancellation(t *testing.T) {
	var contacts atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contacts.Add(1)
		http.Redirect(w, r, "/never", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	root := t.TempDir()
	m := newManager(t, t.TempDir(), srv.Client(), nil)
	q := CloudRequest{Protocol: "webdav", Action: "download", Username: "test", URL: srv.URL + "/file", Path: "local"}
	m.lookup = func(string, string) (string, error) { return "", errors.New("mock confidential details") }
	if _, err := m.Cloud(t.Context(), root, q); !errors.Is(err, errKey) || strings.Contains(err.Error(), "confidential") {
		t.Fatal(err)
	}
	m.lookup = func(string, string) (string, error) { return "mock", nil }
	if _, err := m.Cloud(t.Context(), root, q); err == nil || contacts.Load() != 1 {
		t.Fatal("followed WebDAV redirect")
	}
	start, release := make(chan struct{}), make(chan struct{})
	m.lookup = func(string, string) (string, error) { close(start); <-release; return "mock", nil }
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	defer close(release)
	done := make(chan error, 1)
	go func() { _, err := m.Cloud(ctx, root, q); done <- err }()
	select {
	case <-start:
		cancel()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation waited for OS keyring")
	}
	if contacts.Load() != 1 {
		t.Fatal("request sent with cancelled authorization")
	}
}
