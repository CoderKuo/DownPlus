package media

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

// recording emulates the scheduler's transaction, including tail removal
// when the muxed output is shorter than its original tracks.
type recording struct {
	p        engine.PreparedTask
	statuses []task.Status
	hook     func(engine.Progress) error
}

func newRecording(t *testing.T, e *Engine, raw, name string) *recording {
	t.Helper()
	job, err := task.New(task.Input{URL: raw, Name: name, Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.Prepare(t.Context(), job)
	if err != nil {
		t.Fatal(err)
	}
	return &recording{p: p}
}

func (r *recording) report(p engine.Progress) error {
	if r.hook != nil {
		if err := r.hook(p); err != nil {
			return err
		}
	}
	if p.Checkpoint == nil {
		r.statuses = append(r.statuses, p.Status)
		return nil
	}
	t := &r.p.Task
	t.Checkpoint = *p.Checkpoint
	t.Total, t.Downloaded = p.Total, p.Downloaded
	t.SHA256, t.SHA512 = p.SHA256, p.SHA512
	for _, b := range p.Blocks {
		if int(b.Index) == len(r.p.Blocks) {
			r.p.Blocks = append(r.p.Blocks, b)
		} else {
			r.p.Blocks[b.Index] = b
		}
	}
	if t.Checkpoint.Sealed {
		r.p.Blocks = r.p.Blocks[:(p.Total-1)/task.BlockSize+1]
	}
	return nil
}

func (r *recording) run(ctx context.Context, e *Engine) error { return e.Run(ctx, r.p, r.report) }
func (r *recording) success(t *testing.T, e *Engine, want string) {
	t.Helper()
	if err := r.run(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	job := r.p.Task
	got, err := os.ReadFile(job.Path())
	if err != nil || string(got) != want {
		t.Fatalf("got %d bytes, want %d: %v", len(got), len(want), err)
	}
	if !job.Checkpoint.Sealed || job.Total != int64(len(want)) || job.Downloaded != job.Total || job.SHA256 != digest(want) {
		t.Fatal("missing sealed progress")
	}
	h := sha512.Sum512(got)
	if job.SHA512 != hex.EncodeToString(h[:]) {
		t.Fatal("SHA-512 mismatch")
	}
	if len(r.p.Blocks) != int((job.Total-1)/task.BlockSize+1) {
		t.Fatal("wrong block count")
	}
	for _, b := range r.p.Blocks {
		if blake3.Sum256(got[b.Start():b.End()]) != b.Hash {
			t.Fatal("bad block hash")
		}
	}
}

func problem(t *testing.T, err error, issue string) *engine.Problem {
	t.Helper()
	var p *engine.Problem
	if !errors.As(err, &p) || p.Issue != issue {
		t.Fatalf("want %s, got %v", issue, err)
	}
	return p
}

func missing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected file: %v", err)
	}
}

func server(t *testing.T, f http.HandlerFunc) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(f)
	t.Cleanup(s.Close)
	return s
}
func noTool(ctx context.Context, args ...string) (*exec.Cmd, error) {
	return nil, errors.New("unexpected external tool")
}

func TestHLSInspectSelectAndNativeDefault(t *testing.T) {
	var segments atomic.Int32
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("response encoding not pinned")
		}
		switch r.URL.Path {
		case "/show.m3u8":
			http.Redirect(w, r, "/cdn/master.m3u8", 302)
		case "/cdn/master.m3u8":
			io.WriteString(w, "\ufeff#EXTM3U\r\n#EXT-X-STREAM-INF:BANDWIDTH=550000,RESOLUTION=640x360\nsmall.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=2400000,RESOLUTION=1920x1080,CODECS=\"avc1,mp4a\"\nhigh.m3u8?x=private\n")
		case "/cdn/small.m3u8":
			io.WriteString(w, "#EXTM3U\n#EXT-X-KEY:METHOD=NONE\n#EXTINF:2,\na.ts\n#EXTINF:2,\na.ts\n#EXT-X-ENDLIST\n")
		case "/cdn/a.ts":
			segments.Add(1)
			io.WriteString(w, "payload")
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	e := New(s.Client())
	e.command = noTool
	raw := s.URL + "/show.m3u8?key=private"
	formats, err := e.Inspect(t.Context(), raw)
	if err != nil || len(formats) != 2 || !strings.Contains(formats[0].Quality, "1080") || formats[1].Extension != "ts" {
		t.Fatalf("%+v %v", formats, err)
	}
	b, _ := json.Marshal(formats[1])
	for _, key := range []string{"id", "quality", "extension", "audio", "subtitle"} {
		if !strings.Contains(string(b), `"`+key+`"`) {
			t.Fatal(string(b))
		}
	}
	if strings.Contains(string(b), "private") || formats[0].ID == formats[1].ID {
		t.Fatal("unsafe or duplicated format IDs")
	}
	r := newRecording(t, e, raw, "")
	if r.p.Task.Name != "show.ts" {
		t.Fatal("unselected HLS should default to .ts")
	}
	r.p.Task.MediaFormat = formats[1].ID
	r.success(t, e, "payloadpayload")
	if segments.Load() != 1 {
		t.Fatal("duplicate segment fetched multiple times")
	}
	if strings.Contains(r.p.Task.Checkpoint.Media, "private") {
		t.Fatal("checkpoint leaked signed URL")
	}
	// After a crash between publication and completion persistence, no network
	// or duplicate output is needed to acknowledge the already-sealed file.
	s.Close()
	r.success(t, e, "payloadpayload")
}

func TestByterangesAndInitialization(t *testing.T) {
	const hls = `#EXTM3U
#EXT-X-MAP:URI="obj.mp4",BYTERANGE="2@0"
#EXT-X-BYTERANGE:3@2
obj.mp4
#EXT-X-MAP:URI="obj.mp4",BYTERANGE="2@0"
#EXT-X-BYTERANGE:2
obj.mp4
#EXT-X-ENDLIST`
	const dash = `<MPD xmlns="urn:mpeg:dash:schema:mpd:2011"><Period><AdaptationSet mimeType="video/mp4"><Representation id="v"><BaseURL>obj.mp4</BaseURL><SegmentList><Initialization range="0-1"/><SegmentURL mediaRange="2-4"/><SegmentURL mediaRange="5-6"/></SegmentList></Representation></AdaptationSet></Period></MPD>`
	for file, doc := range map[string]string{"hls.m3u8": hls, "dash.mpd": dash} {
		t.Run(file, func(t *testing.T) {
			var gets atomic.Int32
			s := server(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/"+file {
					io.WriteString(w, doc)
					return
				}
				if r.URL.Path != "/obj.mp4" || r.Header.Get("Range") == "" {
					t.Error("invalid byte range request")
				}
				if gets.Add(1) > 1 && r.Header.Get("If-Range") != `"v1"` {
					t.Error("shared object version not pinned")
				}
				w.Header().Set("ETag", `"v1"`)
				http.ServeContent(w, r, "obj.mp4", time.Time{}, strings.NewReader("IN12345rest"))
			})
			e := New(s.Client())
			e.command = noTool
			r := newRecording(t, e, s.URL+"/"+file, "movie.mp4")
			f, err := e.Inspect(t.Context(), r.p.Task.URL)
			if err != nil || len(f) != 1 || f[0].Extension != "mp4" {
				t.Fatalf("%+v %v", f, err)
			}
			r.success(t, e, "IN12345")
			if gets.Load() != 3 {
				t.Fatal("unexpected initialization repeats")
			}
		})
	}
}

func TestDASHTimelineAndTemplateInheritance(t *testing.T) {
	const doc = `<MPD type="static" mediaPresentationDuration="PT6.5S"><BaseURL>cdn/</BaseURL><Period><BaseURL>archive/</BaseURL><AdaptationSet contentType="video" mimeType="video/mp4"><SegmentTemplate timescale="2" startNumber="0" initialization="init-$RepresentationID$.mp4" media="$Bandwidth$-$Number%03d$-$Time$.m4s"><SegmentTimeline><S t="0" d="4" r="1"/><S d="4" r="-1"/></SegmentTimeline></SegmentTemplate><Representation id="abc" bandwidth="512" width="640" height="480"><SegmentTemplate presentationTimeOffset="0"/></Representation></AdaptationSet></Period></MPD>`
	var requests atomic.Int32
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.mpd" {
			io.WriteString(w, doc)
			return
		}
		paths := []string{"init-abc.mp4", "512-000-0.m4s", "512-001-4.m4s", "512-002-8.m4s", "512-003-12.m4s"}
		i := int(requests.Add(1)) - 1
		if i >= len(paths) || r.URL.Path != "/cdn/archive/"+paths[i] {
			t.Errorf("unexpected %q", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		fmt.Fprint(w, i)
	})
	e := New(s.Client())
	e.command = noTool
	r := newRecording(t, e, s.URL+"/index.mpd", "")
	if r.p.Task.Name != "index.mp4" {
		t.Fatal("DASH default should be MP4")
	}
	r.success(t, e, "01234")
}

func TestProtectedLiveAndUnsafeManifests(t *testing.T) {
	cases := []struct{ issue, doc string }{
		{"protected", `#EXTM3U
#EXT-X-KEY:METHOD=AES-128,URI="key.bin"
a.ts
#EXT-X-ENDLIST`},
		{"protected", `#EXTM3U
#EXT-X-SESSION-KEY:METHOD=SAMPLE-AES,URI="key"
#EXT-X-STREAM-INF:BANDWIDTH=123
child.m3u8`},
		{"protected", `<MPD><Period><AdaptationSet><Representation><ContentProtection schemeIdUri="urn:mpeg:dash:mp4protection:2011"/><BaseURL>a.mp4</BaseURL></Representation></AdaptationSet></Period></MPD>`},
		{"protected", `<MPD xmlns:cenc="urn:mpeg:cenc:2013"><Period><cenc:pssh>abc</cenc:pssh></Period></MPD>`},
		{"media", `<MPD type="dynamic"><Period/></MPD>`},
		{"media", "#EXTM3U\na.ts"},
		{"media", "#EXTM3U\nfile:///not-local.ts\n#EXT-X-ENDLIST"},
		{"media", "#EXTM3U\nhttps://user:password@invalid/a.ts\n#EXT-X-ENDLIST"},
		{"media", "#EXTM3U\n#EXT-X-BYTERANGE:2@9223372036854775807\na.ts\n#EXT-X-ENDLIST"},
		{"media", "#EXTM3U\n#EXT-X-BYTERANGE:4\na.ts\n#EXT-X-ENDLIST"},
		{"media", `<MPD><Period><AdaptationSet><Representation><SegmentTemplate media="a-$Time$.m4s"><SegmentTimeline><S d="10" r="5000000000"/></SegmentTimeline></SegmentTemplate></Representation></AdaptationSet></Period></MPD>`},
		{"media", `<MPD><Period><AdaptationSet><Representation><BaseURL>file:///not-local.mp4</BaseURL></Representation></AdaptationSet></Period></MPD>`},
	}
	for i, c := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			s := server(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/index.m3u8" {
					t.Error("requested a resource from rejected manifest")
				}
				io.WriteString(w, c.doc)
			})
			e := New(s.Client())
			e.command = noTool
			r := newRecording(t, e, s.URL+"/index.m3u8?token=private", "")
			p := problem(t, r.run(t.Context(), e), c.issue)
			if strings.Contains(p.Message, "private") {
				t.Fatal("leaked query")
			}
			missing(t, r.p.Task.Path())
			missing(t, r.p.Task.Partial())
		})
	}
}

func TestGlobalAndTaskLimitAndDuplicateRun(t *testing.T) {
	for _, global := range []bool{false, true} {
		t.Run(fmt.Sprint(global), func(t *testing.T) {
			started := make(chan struct{}, 2)
			s := server(t, func(w http.ResponseWriter, r *http.Request) {
				started <- struct{}{}
				io.WriteString(w, "#EXTM3U\nx.ts\n#EXT-X-ENDLIST")
			})
			e := New(s.Client())
			r := newRecording(t, e, s.URL+"/limited.m3u8", "")
			b := limiter.New(1)
			if global {
				r.p.GlobalLimit = b
			} else {
				r.p.TaskLimit = b
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- r.run(ctx, e) }()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("no request")
			}
			problem(t, r.run(t.Context(), e), "media")
			select {
			case err := <-result:
				t.Fatalf("not throttled: %v", err)
			case <-time.After(30 * time.Millisecond):
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("cancellation blocked")
			}
			missing(t, r.p.Task.Path())
		})
	}
}
