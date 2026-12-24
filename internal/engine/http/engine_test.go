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
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func contents(n int) []byte {
	p := make([]byte, n)
	for i := range p {
		p[i] = byte(i*19 + i/257 + i/4093)
	}
	return p
}

type logRequests struct {
	mu                 sync.Mutex
	ranges, conditions []string
}

func (l *logRequests) record(r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ranges = append(l.ranges, r.Header.Get("Range"))
	l.conditions = append(l.conditions, r.Header.Get("If-Range"))
}
func (l *logRequests) get() ([]string, []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.ranges), slices.Clone(l.conditions)
}

func server(t *testing.T, data []byte, tag string) (string, *logRequests) {
	t.Helper()
	log := &logRequests{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		if tag != "" {
			w.Header().Set("ETag", tag)
		}
		http.ServeContent(w, r, "x.dat", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, log
}

func partial(t *testing.T, address string, data []byte, n int, tag string) engine.PreparedTask {
	t.Helper()
	in, err := task.New(task.Input{URL: address, Name: "x.dat", Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	in.Total = int64(len(data))
	in.Downloaded = int64(n)
	in.Checkpoint.Resource = task.Resource{ETag: tag, Source: fingerprint(address)}
	if err := os.WriteFile(in.Partial(), data[:n], 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(in.Partial())
	if err != nil {
		t.Fatal(err)
	}
	in.Checkpoint.ModTime = st.ModTime().UnixNano()
	p := engine.PreparedTask{Task: in}
	for start := int64(0); start < int64(n); start += task.BlockSize {
		end := min(start+task.BlockSize, int64(n))
		p.Blocks = append(p.Blocks, task.Block{Index: start / task.BlockSize, Length: end - start, Hash: blake3.Sum256(data[start:end])})
	}
	return p
}
func run(p engine.PreparedTask) error {
	return New().Run(context.Background(), p, func(engine.Progress) error { return nil })
}
func issue(t *testing.T, err error, want string) {
	t.Helper()
	var p *engine.Problem
	if !errors.As(err, &p) || p.Issue != want {
		t.Fatalf("want %s, got %v", want, err)
	}
}
func checkFile(t *testing.T, name string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("file mismatch: got %d want %d, err=%v", len(got), len(want), err)
	}
}

func TestSmartResumeWithoutValidatorsAndMirror(t *testing.T) {
	data := contents(6 << 20)
	const n = 5 << 20
	for _, mirror := range []bool{false, true} {
		t.Run(fmt.Sprint(mirror), func(t *testing.T) {
			url, log := server(t, data, "")
			p := partial(t, url, data, n, "")
			if mirror {
				p.Task.URL = url + "/other?refreshed=1"
			}
			if err := run(p); err != nil {
				t.Fatal(err)
			}
			checkFile(t, p.Task.Path(), data)
			ranges, _ := log.get()
			expected := 4
			if mirror {
				expected = 6
			}
			if len(ranges) != expected || ranges[len(ranges)-1] != fmt.Sprintf("bytes=%d-", n) {
				t.Fatalf("unexpected transfer: %v", ranges)
			}
			for _, v := range ranges[:len(ranges)-1] {
				var start, end int64
				if _, err := fmt.Sscanf(v, "bytes=%d-%d", &start, &end); err != nil || end-start+1 > sampleSize || end >= n {
					t.Fatal(v)
				}
			}
		})
	}
}

func TestOnlyBadBlockAndMissingSuffixAreRequested(t *testing.T) {
	const block = int(task.BlockSize)
	data := contents(4*block + 13)
	const n = 3*block + 321
	url, log := server(t, data, `"same"`)
	p := partial(t, url, data, n, `"same"`)
	broken := slices.Clone(data[:n])
	broken[block+10] ^= 1
	if err := os.WriteFile(p.Task.Partial(), broken, 0600); err != nil {
		t.Fatal(err)
	}
	p.FullCheck = true
	if err := run(p); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p.Task.Path(), data)
	ranges, _ := log.get()
	want := []string{"bytes=0-65535", fmt.Sprintf("bytes=%d-%d", block, 2*block-1), fmt.Sprintf("bytes=%d-", n)}
	if !slices.Equal(ranges, want) {
		t.Fatalf("downloaded extra ranges: %v", ranges)
	}
}

func TestSparseCoverageAndUnknownTotal(t *testing.T) {
	const block = int(task.BlockSize)
	data := contents(4*block + 13)
	url, log := server(t, data, `"stable"`)
	p := partial(t, url, data, 3*block, `"stable"`)
	p.Blocks = []task.Block{p.Blocks[0], p.Blocks[2]}
	p.Task.Downloaded = 2 * task.BlockSize
	p.Task.Total = -1
	if err := run(p); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p.Task.Path(), data)
	ranges, conditions := log.get()
	if !slices.Equal(ranges, []string{"bytes=4194304-8388607", "bytes=12582912-"}) || conditions[0] != `"stable"` {
		t.Fatal(ranges, conditions)
	}
}

func TestMismatchNeverOverwritesLocalBytes(t *testing.T) {
	data := contents(1 << 20)
	changed := slices.Clone(data)
	changed[77] ^= 15
	for _, policy := range []task.Policy{task.Strict, task.Smart, task.Relaxed} {
		t.Run(string(policy), func(t *testing.T) {
			url, _ := server(t, changed, `"changed"`)
			p := partial(t, url, data, 500000, `"original"`)
			p.Task.Policy = policy
			p.AllowUncertain = true
			issue(t, run(p), "conflict")
			checkFile(t, p.Task.Partial(), data[:500000])
		})
	}
	t.Run("no validators sample mismatch", func(t *testing.T) {
		url, _ := server(t, changed, "")
		p := partial(t, url, data, 500000, "")
		p.AllowUncertain = true
		issue(t, run(p), "conflict")
		checkFile(t, p.Task.Partial(), data[:500000])
	})
	t.Run("corrupt local and remote", func(t *testing.T) {
		url, _ := server(t, changed, "")
		p := partial(t, url, data, 500000, "")
		bad := slices.Clone(data[:500000])
		bad[13] ^= 1
		if err := os.WriteFile(p.Task.Partial(), bad, 0600); err != nil {
			t.Fatal(err)
		}
		issue(t, run(p), "conflict")
		checkFile(t, p.Task.Partial(), bad)
	})
}

func TestStrictAndRelaxed(t *testing.T) {
	data := contents(1 << 20)
	url, _ := server(t, data, "")
	p := partial(t, url, data, 750000, "")
	p.Task.Policy = task.Strict
	p.AllowUncertain = true
	issue(t, run(p), "uncertain")
	checkFile(t, p.Task.Partial(), data[:750000])
	p.Task.ExpectedSHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	if err := run(p); err != nil {
		t.Fatal(err)
	}
	p = partial(t, url, data, 750000, "")
	p.Task.Policy = task.Relaxed
	p.Task.URL = url + "/refreshed"
	issue(t, run(p), "uncertain")
	p.AllowUncertain = true
	if err := run(p); err != nil {
		t.Fatal(err)
	}
}

func TestRangeFailureMatrix(t *testing.T) {
	data := contents(500000)
	sum := sha256.Sum256(data)
	for _, c := range []struct {
		name      string
		status    int
		cr, issue string
	}{
		{"ignored", 200, "", "range"}, {"wrong-offset", 206, "bytes 1-3/500000", "range"},
		{"missing", 206, "", "range"}, {"wrong-total", 206, "bytes 0-65535/501000", "conflict"},
		{"past-end", 206, "bytes 0-65535/10", "range"}, {"not-finished", 416, "bytes */500000", "range"},
		{"changed", 416, "bytes */12", "conflict"}, {"expired", 403, "", "auth"}, {"gone", 404, "", "auth"},
		{"busy", 429, "", "network"}, {"unavailable", 503, "", "network"}, {"digest", 206, "bytes 0-65535/500000", "conflict"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if c.cr != "" {
					w.Header().Set("Content-Range", c.cr)
				}
				if c.name == "digest" {
					w.Header().Set("Repr-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(sum[:])+":")
				}
				w.Header().Set("Retry-After", "4")
				w.WriteHeader(c.status)
				if c.status == 206 {
					w.Write(data[:65536])
				} else if c.status == 200 {
					w.Write(data)
				}
			}))
			defer srv.Close()
			p := partial(t, srv.URL, data, 250000, "")
			if c.name == "digest" {
				p.Task.ExpectedSHA256 = strings.Repeat("0", 64)
			}
			err := run(p)
			issue(t, err, c.issue)
			checkFile(t, p.Task.Partial(), data[:250000])
			if _, err := os.Stat(p.Task.Path()); !os.IsNotExist(err) {
				t.Fatal("published on failure")
			}
			if c.status == 429 && err.(*engine.Problem).RetryAfter != 4*time.Second {
				t.Fatal("ignored Retry-After")
			}
		})
	}
}

func TestComplete416RequiresCoverageAndChecksums(t *testing.T) {
	data := contents(123456)
	url, _ := server(t, data, `"v1"`)
	p := partial(t, url, data, len(data), `"v1"`)
	p.Task.Total = -1
	p.Task.ExpectedSHA512 = fmt.Sprintf("%x", sha512.Sum512(data))
	if err := run(p); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p.Task.Path(), data)
}

func TestFreshDownloadsAndDigestFailure(t *testing.T) {
	for _, n := range []int{0, 1, 4<<20 + 1} {
		data := contents(n)
		url, _ := server(t, data, "")
		p := partial(t, url, data, 0, "")
		p.Task.Total = -1
		p.Task.ExpectedSHA512 = fmt.Sprintf("%x", sha512.Sum512(data))
		if err := run(p); err != nil {
			t.Fatal(err)
		}
		checkFile(t, p.Task.Path(), data)
	}
	data := contents(9000)
	url, _ := server(t, data, "")
	p := partial(t, url, data, 0, "")
	p.Task.ExpectedSHA256 = strings.Repeat("a", 64)
	issue(t, run(p), "digest")
	checkFile(t, p.Task.Partial(), data)
	if _, err := os.Stat(p.Task.Path()); !os.IsNotExist(err) {
		t.Fatal("published invalid digest")
	}
}

func TestInterruptedTailIsComparedNotOverwritten(t *testing.T) {
	data := contents(2 << 20)
	url, _ := server(t, data, `"v"`)
	for _, n := range []int{0, 1 << 20} {
		for _, damaged := range []bool{false, true} {
			p := partial(t, url, data, n, `"v"`)
			p.Task.Checkpoint.Interrupted = true
			tail := slices.Clone(data[:n+128000])
			if damaged {
				tail[n+5] ^= 1
			}
			if err := os.WriteFile(p.Task.Partial(), tail, 0600); err != nil {
				t.Fatal(err)
			}
			err := run(p)
			if damaged {
				issue(t, err, "conflict")
				checkFile(t, p.Task.Partial(), tail)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				checkFile(t, p.Task.Path(), data)
			}
		}
	}
}

func TestSmartModeRequiresDecisionForUnavailableSample(t *testing.T) {
	data := contents(1 << 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.Header.Get("Range"), "-") {
			w.Write(data)
			return
		}
		http.ServeContent(w, r, "file", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	p := partial(t, srv.URL, data, 330000, "")
	issue(t, run(p), "uncertain")
	checkFile(t, p.Task.Partial(), data[:330000])
	p.AllowUncertain = true
	if err := run(p); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p.Task.Path(), data)
}

func TestPreviouslyConflictingRandomSampleMustBeRechecked(t *testing.T) {
	data := contents(2 << 20)
	changed := slices.Clone(data)
	changed[300001] ^= 1
	url, _ := server(t, changed, `"same"`)
	p := partial(t, url, data, 1<<20, `"same"`)
	p.Task.Checkpoint.Conflict = true
	p.Task.Checkpoint.MismatchStart = 300000
	p.Task.Checkpoint.MismatchLen = 65536
	p.Task.Policy = task.Relaxed
	p.AllowUncertain = true
	issue(t, run(p), "conflict")
	checkFile(t, p.Task.Partial(), data[:1<<20])
}
