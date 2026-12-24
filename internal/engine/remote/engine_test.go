package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
	"github.com/zalando/go-keyring"
	"github.com/zeebo/blake3"
)

const testPassword = "local-only-fixture-password"

func TestMain(m *testing.M) {
	keyring.MockInit() // no test in this binary ever touches a personal keyring
	os.Exit(m.Run())
}

func localServer(t *testing.T, serve func(net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(10 * time.Second))
				serve(conn)
			})
		}
	})
	t.Cleanup(func() { ln.Close(); wg.Wait() })
	return ln.Addr().String()
}

func payload(n int) []byte {
	p := make([]byte, n)
	for i := range p {
		p[i] = byte(i*37 + i/389 + i/3061)
	}
	return p
}

func prepared(t *testing.T, raw, user, pin string, data []byte, prefix int) engine.PreparedTask {
	t.Helper()
	item, err := task.New(task.Input{URL: raw, Directory: t.TempDir(), Name: "download.bin", Username: user, HostKey: pin})
	if err != nil {
		t.Fatal(err)
	}
	p, err := New().Prepare(t.Context(), item)
	if err != nil {
		t.Fatal(err)
	}
	if prefix > 0 {
		if err := os.WriteFile(item.Partial(), data[:prefix], 0600); err != nil {
			t.Fatal(err)
		}
		p.Task.Downloaded, p.Task.Total = int64(prefix), int64(len(data))
		p.Task.Checkpoint.Resource.Source = fmt.Sprintf("%x", sha256.Sum256([]byte(item.URL)))
		for start := int64(0); start < int64(prefix); start += task.BlockSize {
			end := min(start+task.BlockSize, int64(prefix))
			p.Blocks = append(p.Blocks, task.Block{Index: start / task.BlockSize, Length: end - start, Hash: blake3.Sum256(data[start:end])})
		}
	}
	return p
}

func run(t *testing.T, e *Engine, p engine.PreparedTask) (engine.Progress, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var last engine.Progress
	err := e.Run(ctx, p, func(ev engine.Progress) error {
		if ev.Route != task.Direct {
			t.Fatal("unexpected route", ev.Route)
		}
		if ev.Checkpoint != nil {
			last = ev
		}
		return nil
	})
	return last, err
}

func wantProblem(t *testing.T, err error, issue string) {
	t.Helper()
	var p *engine.Problem
	if !errors.As(err, &p) || p.Issue != issue || strings.Contains(err.Error(), testPassword) {
		t.Fatalf("expected sanitized %s, got %v", issue, err)
	}
}

func checkData(t *testing.T, path string, expected []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, expected) {
		t.Fatalf("data mismatch: want %d, got %d (%v)", len(expected), len(got), err)
	}
}

func notPublished(t *testing.T, item task.Task) {
	t.Helper()
	if _, err := os.Stat(item.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected unpublished file, stat returned %v", err)
	}
}

func TestCredentialIsolation(t *testing.T) {
	keyring.MockInit()
	if err := SetPassword("FTPS://EXAMPLE.org.:0021/a", "Alice", testPassword); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		raw, user string
		ok        bool
	}{
		{"ftps://example.org/b", "Alice", true},
		{"ftp://example.org/b", "Alice", false},
		{"sftp://example.org:21/b", "Alice", false},
		{"ftps://example.org:22/b", "Alice", false},
		{"ftps://example.org/b", "alice", false},
		{"ftps://other.org/b", "Alice", false},
	} {
		ep, err := parseEndpoint(tc.raw, tc.user)
		if err != nil {
			t.Fatal(err)
		}
		pass, err := ep.password()
		if (err == nil) != tc.ok || (pass == testPassword) != tc.ok {
			t.Fatal("wrong credential scope", tc)
		}
	}
	for _, raw := range []string{"ftp://user:pass@host/a", "sftp://host/a?x=secret", "http://host/a", "ftp://host/%0d%0a", "ftp://host:0/a", "ftps://host/a#token"} {
		wantProblem(t, SetPassword(raw, "Alice", testPassword), "auth")
	}
	wantProblem(t, SetPassword("ftp://host/a", "name\n", testPassword), "auth")
	wantProblem(t, SetPassword("ftp://host/a", "name", "pass\rword"), "auth")
	keyring.MockInitWithError(errors.New(testPassword))
	t.Cleanup(keyring.MockInit)
	wantProblem(t, SetPassword("ftp://host/a", "Alice", testPassword), "auth")
	p := prepared(t, "ftp://host/a", "Alice", "", nil, 0)
	_, err := run(t, New(), p)
	wantProblem(t, err, "auth")
	encoded, _ := json.Marshal(p.Task)
	if bytes.Contains(encoded, []byte(testPassword)) {
		t.Fatal("password stored in task")
	}
}

func TestCancelBlockedHandshake(t *testing.T) {
	for _, scheme := range []string{"ftp", "ftps", "sftp"} {
		t.Run(scheme, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			addr := localServer(t, func(conn net.Conn) {
				cancel()
				var b [64]byte
				conn.Read(b[:])
			})
			raw := scheme + "://" + addr + "/file"
			var user, pin string
			if scheme == "sftp" {
				user, pin = "Alice", "SHA256:"+strings.Repeat("A", 43)
				if err := SetPassword(raw, user, testPassword); err != nil {
					t.Fatal(err)
				}
			}
			p := prepared(t, raw, user, pin, nil, 0)
			start := time.Now()
			err := New().Run(ctx, p, func(engine.Progress) error { return nil })
			if !errors.Is(err, context.Canceled) || time.Since(start) > 3*time.Second {
				t.Fatalf("cancellation failed: %v", err)
			}
			notPublished(t, p.Task)
		})
	}
}

func TestInvalidRemoteOptions(t *testing.T) {
	e := New()
	for _, tc := range []struct{ raw, user, pin, issue string }{
		{"sftp://host/file", "", "", "auth"},
		{"ftp://host/file", "", "unexpected", "certificate"},
		{"sftp://host/file", "user", "SHA256:123", "certificate"},
		{"https://host/file", "", "", "auth"},
	} {
		item := task.Task{Input: task.Input{URL: tc.raw, Username: tc.user, HostKey: tc.pin}}
		_, err := e.Prepare(t.Context(), item)
		wantProblem(t, err, tc.issue)
		wantProblem(t, e.Run(t.Context(), engine.PreparedTask{Task: item}, nil), tc.issue)
	}
	for _, span := range []string{"bytes=-1", "bytes=1-0", "bytes=2-9223372036854775807", "bytes=0-4,6-8", "chars=0-4"} {
		_, err := parseSpan(span)
		wantProblem(t, err, "range")
	}
}

func TestSegmentedTransferWithDigest(t *testing.T) {
	data := payload((17 << 20) + 791)
	for _, mode := range []string{"range", "ignore", "no-digest"} {
		t.Run(mode, func(t *testing.T) {
			fixture := &ftpFixture{data: data, mode: mode}
			p := prepared(t, fixture.start(t), "", "", nil, 0)
			p.Task.MaxConnections = 2
			if mode != "no-digest" {
				p.Task.ExpectedSHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
			}
			last, err := run(t, New(), p)
			if err != nil || last.Checkpoint == nil || !last.Checkpoint.Sealed || last.Segmented != (mode == "range") {
				t.Fatalf("unexpected segmented transfer: %+v %v", last, err)
			}
			checkData(t, p.Task.Path(), data)
		})
	}
}

func TestLimitCancelAndResume(t *testing.T) {
	data := payload(256 << 10)
	fixture := &ftpFixture{data: data}
	p := prepared(t, fixture.start(t), "", "", nil, 0)
	p.Task.SpeedLimit = 128 << 10
	p.GlobalLimit = limiter.New(64 << 10)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := time.Now()
	err := New().Run(ctx, p, func(ev engine.Progress) error {
		if ev.Checkpoint != nil {
			p.Task.Checkpoint = *ev.Checkpoint
			p.Task.Downloaded, p.Task.Total = ev.Downloaded, ev.Total
			p.Blocks = ev.Blocks
		} else if ev.Downloaded > 0 {
			cancel()
		}
		return nil
	})
	n := p.Task.Downloaded
	if !errors.Is(err, context.Canceled) || n <= 0 || n >= int64(len(data)) || len(p.Blocks) != 1 || p.Blocks[0].Hash != blake3.Sum256(data[:n]) {
		t.Fatalf("missing interrupted checkpoint: %v, %d", err, n)
	}
	if n > int64(time.Since(start).Seconds()*65536)+1024 {
		t.Fatal("ignored global limit")
	}
	checkData(t, p.Task.Partial(), data[:n])
	notPublished(t, p.Task)
	p.Task.SpeedLimit, p.GlobalLimit = 0, nil
	p.Task.ExpectedSHA512 = fmt.Sprintf("%x", sha512.Sum512(data))
	p.Task.Policy = task.Strict
	last, err := run(t, New(), p)
	if err != nil || last.Checkpoint == nil || !last.Checkpoint.Sealed || last.SHA512 != p.Task.ExpectedSHA512 || last.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || !fixture.sawOffset(n) {
		t.Fatalf("resume or digest failed: %+v %v", last, err)
	}
	checkData(t, p.Task.Path(), data)
}
