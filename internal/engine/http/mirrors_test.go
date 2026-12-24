package httpengine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
)

func mirrorFixture(t *testing.T, data []byte, serve http.HandlerFunc, paths ...string) *session {
	t.Helper()
	srv := httptest.NewServer(serve)
	t.Cleanup(srv.Close)
	in := task.Input{URL: srv.URL + "/primary?token=private", ExpectedSHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Policy: task.Strict}
	for _, path := range paths {
		in.Mirrors = append(in.Mirrors, srv.URL+path)
	}
	s := &session{ctx: t.Context(), client: srv.Client(), t: task.Task{Input: in}, total: -1, report: func(engine.Progress) error { return nil }}
	if _, err := s.readRange(interval{17, 31}); err != nil || s.total != int64(len(data)) {
		t.Fatalf("primary 206: %v, total %d", err, s.total)
	}
	return s
}

func mirrorServe(w http.ResponseWriter, r *http.Request, data []byte, tag string) {
	if tag != "" {
		w.Header().Set("ETag", tag)
	}
	http.ServeContent(w, r, "sample.bin", time.Time{}, bytes.NewReader(data))
}

func mirrorRead(t *testing.T, s *session, r *response, part interval, data []byte) {
	t.Helper()
	defer r.Close()
	if r.limits != s.limits || r.complete || r.end != part.end {
		t.Fatal("range or bandwidth settings lost")
	}
	var buf bytes.Buffer
	err := transfer(s.ctx, r, part, false, func(_ int64, p []byte) error { _, err := buf.Write(p); return err })
	if err != nil || !bytes.Equal(buf.Bytes(), data[part.start:part.end]) {
		t.Fatalf("wrong payload: %v", err)
	}
}

func TestMirrorPoolSelectsAndDistributes(t *testing.T) {
	data := contents(128 << 10)
	digest := sha256.Sum256(data)
	jobs := []interval{{8192, 16384}, {16384, 24576}, {24576, 32768}}
	var used sync.Map
	var delayed sync.Once
	s := mirrorFixture(t, data, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("URL leak or unexpected encoding")
		}
		tag := `"primary"`
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/fast", http.StatusFound)
			return
		case "/fast":
			tag = `"local-to-fast"`
		case "/slow":
			delayed.Do(func() { time.Sleep(80 * time.Millisecond) })
			tag = ""
			w.Header().Set("Repr-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(digest[:])+":")
		}
		cond := r.Header.Get("If-Range")
		if cond != "" && cond != tag {
			t.Error("validator crossed origins")
		}
		for i, part := range jobs {
			if r.Header.Get("Range") == part.header() {
				if cond != tag {
					t.Error("missing scoped validator")
				}
				if _, exists := used.LoadOrStore(i, r.URL.Path); exists {
					t.Error("duplicate payload range")
				}
			}
		}
		mirrorServe(w, r, data, tag)
	}, "/slow", "/start?token=private-mirror", "/slow#duplicate")
	s.t.SameOriginOnly = true
	s.limits = limiter.Pair{Global: limiter.New(0), Task: limiter.New(0)}
	original := s.remote
	m := s.prepareMirrors(s.ctx)
	if m.count() != 2 {
		t.Fatalf("verified mirrors: %d", m.count())
	}
	// Keep the fastest mirror busy; parallel calls must use distinct idle sites.
	first, err := m.request(s.ctx, s, jobs[0])
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if got, _ := used.Load(0); got != "/fast" {
		t.Fatalf("first job sent to %v", got)
	}
	responses := make([]*response, len(jobs))
	responses[0] = first
	var wg sync.WaitGroup
	for i := 1; i < len(jobs); i++ {
		wg.Go(func() {
			child := &session{ctx: s.ctx, client: s.client, t: s.t, remote: original, total: s.total, report: s.report, limits: s.limits}
			r, err := m.request(s.ctx, child, jobs[i])
			if err != nil || child.remote != original || s.validate(child.remote, child.total) != nil {
				t.Errorf("worker contaminated primary metadata: %v", err)
			}
			responses[i] = r
		})
	}
	wg.Wait()
	seen := map[any]bool{}
	for i, r := range responses {
		if r == nil {
			t.Fatal("missing response")
		}
		mirrorRead(t, s, r, jobs[i], data)
		path, _ := used.Load(i)
		seen[path] = true
	}
	if !seen["/primary"] || !seen["/slow"] || !seen["/fast"] || s.remote != original || m.count() != 2 {
		t.Fatal("load or validator isolation failed")
	}
}

func TestMirrorPoolNoTrustNoTraffic(t *testing.T) {
	data := contents(64 << 10)
	var calls atomic.Int32
	s := mirrorFixture(t, data, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/primary" {
			t.Error("untrusted mirror contacted")
		}
		mirrorServe(w, r, data, `"same"`)
	}, "/mirror")
	s.t.Policy, s.allow = task.Relaxed, true
	for _, sum := range []string{"", "abc", strings.Repeat("z", 64)} {
		s.t.ExpectedSHA256 = sum
		if m := s.prepareMirrors(s.ctx); m.count() != 0 {
			t.Fatal("missing or invalid proof admitted")
		}
	}
	s.t.ExpectedSHA256 = strings.Repeat("0", 64)
	s.t.Checkpoint.Resource.SHA256 = strings.Repeat("1", 64)
	if s.prepareMirrors(s.ctx) != nil || calls.Load() != 1 {
		t.Fatal("preflight issued without consistent trusted digests")
	}
	s.t.ExpectedSHA256, s.t.Checkpoint.Resource.SHA256 = "", ""
	var m *mirrorPool
	q := interval{101, 201}
	r, err := m.request(s.ctx, s, q)
	if err != nil {
		t.Fatal(err)
	}
	mirrorRead(t, s, r, q, data)
	if calls.Load() != 2 {
		t.Fatal("nil pool did not fall back exactly once")
	}
}

func TestMirrorPoolRejectsUnsafeCandidates(t *testing.T) {
	data := contents(128 << 10)
	changed := bytes.Clone(data)
	changed[len(changed)/2] ^= 1
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("left allowed origin") }))
	defer external.Close()
	var vetoed atomic.Bool
	s := mirrorFixture(t, data, func(w http.ResponseWriter, r *http.Request) {
		tag := `"same"`
		switch r.URL.Path {
		case "/wrong-size":
			mirrorServe(w, r, data[1:], tag)
			return
		case "/wrong-middle":
			mirrorServe(w, r, changed, tag)
			return
		case "/unknown-total":
			w.Header().Set("Content-Range", "bytes 0-4095/*")
			w.Header().Set("ETag", tag)
			w.WriteHeader(206)
			w.Write(data[:4096])
			return
		case "/wrong-digest":
			w.Header().Set("Repr-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(make([]byte, 32))+":")
		case "/weak":
			tag = `W/"same"`
		case "/partial-digest":
			tag = ""
			digest := sha256.Sum256(data)
			w.Header().Set("Content-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(digest[:])+":")
		case "/ignored":
			w.Write(data)
			return
		case "/leave":
			http.Redirect(w, r, external.URL, 302)
			return
		case "/veto":
			http.Redirect(w, r, "/forbidden", 302)
			return
		case "/forbidden":
			t.Error("bypassed caller redirect policy")
		case "/primary", "/good":
		default:
			t.Error("invalid candidate contacted")
		}
		mirrorServe(w, r, data, tag)
	}, "/wrong-size", "/wrong-middle", "/unknown-total", "/wrong-digest", "/weak", "/partial-digest", "/ignored", "/leave", "/veto", "/good", "/good#alias", "/x.m3u8")
	s.t.SameOriginOnly = true
	s.t.Mirrors = append(s.t.Mirrors, external.URL, s.t.URL, "ftp://127.0.0.1/x", "http://login:password@127.0.0.1/x")
	s.client.CheckRedirect = func(*http.Request, []*http.Request) error {
		vetoed.Store(true)
		return http.ErrUseLastResponse
	}
	if m := s.prepareMirrors(s.ctx); m.count() != 1 || !strings.HasSuffix(m.sites[1].address, "/good") || !vetoed.Load() {
		t.Fatalf("unexpected accepted candidates: %d", m.count())
	}
}

func TestMirrorPoolFallsBackOnChangedResponse(t *testing.T) {
	data := contents(64 << 10)
	q := interval{12000, 18000}
	for _, mode := range []string{"changed-tag", "missing-tag", "missing-digest", "ignored", "busy", "changed-size", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			var payload, primary atomic.Int32
			s := mirrorFixture(t, data, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/primary" {
					if r.Header.Get("Range") == q.header() {
						primary.Add(1)
					}
					mirrorServe(w, r, data, `"original"`)
					return
				}
				tag := `"backup"`
				if r.Header.Get("Range") == q.header() {
					payload.Add(1)
					switch mode {
					case "changed-tag":
						tag = `"changed"`
					case "missing-tag", "missing-digest":
						tag = ""
					case "ignored":
						w.Write(data)
						return
					case "busy":
						w.WriteHeader(429)
						return
					case "changed-size":
						mirrorServe(w, r, data[1:], tag)
						return
					case "redirect":
						if r.URL.Path != "/new" {
							http.Redirect(w, r, "/new", 302)
							return
						}
					}
				} else if mode == "missing-digest" {
					tag = ""
					digest := sha256.Sum256(data)
					w.Header().Set("Repr-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(digest[:])+":")
				}
				mirrorServe(w, r, data, tag)
			}, "/mirror?token=hidden")
			m := s.prepareMirrors(s.ctx)
			if m.count() != 1 {
				t.Fatal("healthy mirror was not verified")
			}
			original := s.remote
			r, err := m.request(s.ctx, s, q)
			if err != nil {
				t.Fatal(err)
			}
			mirrorRead(t, s, r, q, data)
			if m.count() != 0 || primary.Load() != 1 || payload.Load() == 0 || original != s.remote {
				t.Fatal("bad mirror was not isolated before retrying the exact range")
			}
		})
	}
}

func TestMirrorPoolProtectsPublication(t *testing.T) {
	data := contents(128 << 10)
	changed := bytes.Clone(data)
	changed[9300] ^= 1 // outside all samples, unchanged mirror ETag
	digest := sha512.Sum512(data)
	s := mirrorFixture(t, data, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/primary" {
			w.Header().Set("Repr-Digest", "sha-512=:"+base64.StdEncoding.EncodeToString(digest[:])+":")
			mirrorServe(w, r, data, `"main"`)
		} else {
			mirrorServe(w, r, changed, `"mirror"`)
		}
	}, "/mirror")
	s.t.ExpectedSHA256 = "" // the original Repr-Digest alone binds the result
	s.t.Name, s.t.Directory = "result.bin", t.TempDir()
	if err := s.open(); err != nil {
		t.Fatal(err)
	}
	defer s.file.Close()
	m := s.prepareMirrors(s.ctx)
	q := interval{8192, 16384}
	if err := s.appendAt(0, data[:q.start]); err != nil {
		t.Fatal(err)
	}
	r, err := m.request(s.ctx, s, q)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := transfer(s.ctx, r, q, false, s.appendAt); err != nil {
		t.Fatal(err)
	}
	if err := s.appendAt(q.end, data[q.end:]); err != nil {
		t.Fatal(err)
	}
	issue(t, s.finish(), "digest")
	if _, err := os.Stat(s.t.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("published data despite whole file digest mismatch")
	}
	checkFile(t, s.t.Partial(), changed)
}

func TestMirrorPoolRespectsProxyAndCancellation(t *testing.T) {
	data := contents(64 << 10)
	var mirrorHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "127.0.0.1:2" {
			mirrorHits.Add(1)
		}
		mirrorServe(w, r, data, `"stable"`)
	}))
	defer proxy.Close()
	u, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{Proxy: http.ProxyURL(u)}
	defer tr.CloseIdleConnections()
	s := &session{ctx: t.Context(), client: &http.Client{Transport: tr}, total: int64(len(data)), report: func(engine.Progress) error { return nil }}
	s.t.URL, s.t.Mirrors = "http://127.0.0.1:1/file", []string{"http://127.0.0.1:2/file"}
	s.t.Checkpoint.Resource.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	s.limits.Task = limiter.New(1024)
	ctx, cancel := context.WithTimeout(s.ctx, 60*time.Millisecond)
	defer cancel()
	if s.prepareMirrors(ctx) != nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) || mirrorHits.Load() != 0 {
		t.Fatal("probes bypassed task limiter or cancellation")
	}
	s.limits.Task.Set(0)
	m := s.prepareMirrors(s.ctx)
	if m.count() != 1 || mirrorHits.Load() != 3 {
		t.Fatal("mirror discovery bypassed the configured proxy")
	}
	q := interval{10000, 15000}
	r, err := m.request(s.ctx, s, q)
	if err != nil {
		t.Fatal(err)
	}
	mirrorRead(t, s, r, q, data)
	if mirrorHits.Load() != 4 {
		t.Fatal("payload bypassed the configured proxy")
	}
}

func TestMirrorPoolEngineRun(t *testing.T) {
	data := contents(32 << 20)
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	for _, mode := range []string{"healthy", "changed-after-probe", "two-slots"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			served := make(map[string]int)
			var attempts, samples atomic.Int32
			serve := func(backup bool) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					tag := `"main"`
					if backup {
						tag = `"backup"`
					}
					if key := r.Header.Get("Range"); key != "" {
						var start, last int64
						if _, err := fmt.Sscanf(key, "bytes=%d-%d", &start, &last); err != nil {
							t.Error("non-bounded range")
						}
						if last-start+1 <= 4<<10 {
							samples.Add(1)
						} else {
							if backup {
								attempts.Add(1)
								if mode == "changed-after-probe" {
									// Keep ETag and size stable but contradict the pinned digest.
									w.Header().Set("Repr-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(make([]byte, 32))+":")
									mirrorServe(w, r, data, tag)
									return
								}
							}
							mu.Lock()
							served[key]++
							mu.Unlock()
						}
					}
					mirrorServe(w, r, data, tag)
				}
			}
			primary := httptest.NewServer(serve(false))
			defer primary.Close()
			backup := httptest.NewServer(serve(true))
			defer backup.Close()
			job, err := task.New(task.Input{URL: primary.URL + "/file", Mirrors: []string{backup.URL + "/copy?private=secret"}, Directory: t.TempDir(), ExpectedSHA256: sum, Policy: task.Strict, MaxConnections: 4})
			if err != nil {
				t.Fatal(err)
			}
			maxWorkers := 4
			if mode == "two-slots" {
				maxWorkers = 2 // the live setting takes precedence over the original task
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			p := engine.PreparedTask{Task: job, Control: engine.NewTransferControl(maxWorkers)}
			var sealed bool
			err = (&Engine{Client: primary.Client()}).Run(ctx, p, func(ev engine.Progress) error {
				if ev.Connections > maxWorkers {
					t.Error("worker ceiling exceeded")
				}
				if cp := ev.Checkpoint; cp != nil {
					if cp.Resource.ETag != `"main"` || cp.Resource.Source != fingerprint(job.URL) || cp.Resource.Effective != fingerprint(job.URL) {
						t.Error("mirror identity entered checkpoint")
					}
					sealed = cp.Sealed && ev.SHA256 == sum
				}
				return nil
			})
			if err != nil || !sealed {
				t.Fatalf("verified publication failed: %v", err)
			}
			checkFile(t, job.Path(), data)
			if maxWorkers == 2 {
				if samples.Load() != 0 || attempts.Load() != 0 {
					t.Fatal("discovery exceeded occupied seed slots")
				}
				return
			}
			if attempts.Load() == 0 || samples.Load() != 6 {
				t.Fatal("no measured mirror payload")
			}
			// The first block is the original GET. Every other block must have
			// exactly one accepted range, including retries of rejected headers.
			mu.Lock()
			defer mu.Unlock()
			for pos := task.BlockSize; pos < int64(len(data)); pos += task.BlockSize {
				if served[interval{pos, pos + task.BlockSize}.header()] != 1 {
					t.Fatalf("missing or repeated block at %d", pos)
				}
			}
		})
	}
}
