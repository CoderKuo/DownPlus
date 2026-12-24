package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
)

const playlist = "#EXTM3U\n#EXTINF:1,\na.ts\n#EXTINF:1,\nb.ts\n#EXT-X-ENDLIST"

func pauseAfterFirst(t *testing.T, r *recording, e *Engine) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.hook = func(p engine.Progress) error {
		if p.Checkpoint != nil && p.Downloaded > 0 {
			cancel()
		}
		return nil
	}
	err := r.run(ctx, e)
	if !errors.Is(err, context.Canceled) || r.p.Task.Downloaded <= 0 || r.p.Task.Checkpoint.Sealed {
		t.Fatalf("pause not saved: %v %d", err, r.p.Task.Downloaded)
	}
	r.hook = nil
	missing(t, r.p.Task.Path())
}

func TestPauseResumeAcrossBlocks(t *testing.T) {
	first := strings.Repeat("L", int(task.BlockSize)+7)
	var calls atomic.Int32
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.m3u8":
			io.WriteString(w, playlist)
		case "/a.ts":
			calls.Add(1)
			io.WriteString(w, first)
		case "/b.ts":
			io.WriteString(w, "suffix")
		}
	})
	e := New(s.Client())
	e.command = noTool
	r := newRecording(t, e, s.URL+"/index.m3u8", "")
	pauseAfterFirst(t, r, e)
	if len(r.p.Blocks) != 2 || r.p.Blocks[0].Length != task.BlockSize || r.p.Blocks[1].Length != 7 {
		t.Fatalf("%+v", r.p.Blocks)
	}
	r.success(t, New(s.Client()), first+"suffix")
	if calls.Load() != 1 {
		t.Fatal("redownloaded committed segment")
	}
}

func TestRecoverPartialHTTPObject(t *testing.T) {
	for _, mode := range []string{"strong", "sample", "ignored", "conflict", "incorrect", "weakStrict", "lostStrong"} {
		t.Run(mode, func(t *testing.T) {
			var gets atomic.Int32
			s := server(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/one.m3u8" {
					io.WriteString(w, "#EXTM3U\nmedia.ts\n#EXT-X-ENDLIST")
					return
				}
				if mode != "sample" && mode != "weakStrict" {
					w.Header().Set("ETag", `"v1"`)
				}
				if gets.Add(1) == 1 {
					w.Header().Set("Content-Length", "10")
					io.WriteString(w, "abcd") // simulated connection loss inside the first segment
					return
				}
				if mode == "sample" && r.Header.Get("Range") == "bytes=0-3" {
					http.ServeContent(w, r, "media.ts", time.Time{}, strings.NewReader("abcdefghij"))
					return
				}
				if r.Header.Get("Range") != "bytes=4-" {
					t.Errorf("wrong offset: %s", r.Header.Get("Range"))
				}
				if mode != "sample" && r.Header.Get("If-Range") != `"v1"` {
					t.Error("strong validator missing")
				}
				switch mode {
				case "lostStrong":
					w.Header().Del("ETag")
					w.Header().Set("Content-Range", "bytes 4-9/10")
					w.WriteHeader(206)
					io.WriteString(w, "efghij")
				case "ignored":
					io.WriteString(w, "abcdefghij")
				case "conflict":
					w.Header().Set("ETag", `"v2"`)
					io.WriteString(w, "abcdefghij")
				case "incorrect":
					w.Header().Set("Content-Range", "bytes 2-7/10")
					w.WriteHeader(206)
					io.WriteString(w, "cdefgh")
				default:
					http.ServeContent(w, r, "media.ts", time.Time{}, strings.NewReader("abcdefghij"))
				}
			})
			e := New(s.Client())
			e.command = noTool
			r := newRecording(t, e, s.URL+"/one.m3u8", "")
			problem(t, r.run(t.Context(), e), "network")
			if r.p.Task.Downloaded != 4 {
				t.Fatalf("got %d confirmed bytes", r.p.Task.Downloaded)
			}
			switch mode {
			case "strong", "sample":
				r.success(t, e, "abcdefghij")
				if mode == "sample" && gets.Load() != 3 || mode == "strong" && gets.Load() != 2 {
					t.Fatalf("unexpected GET count: %d", gets.Load())
				}
				return
			case "ignored", "incorrect":
				problem(t, r.run(t.Context(), e), "range")
			case "conflict":
				problem(t, r.run(t.Context(), e), "conflict")
			case "weakStrict", "lostStrong":
				r.p.Task.Policy = task.Strict
				problem(t, r.run(t.Context(), e), "uncertain")
			}
			missing(t, r.p.Task.Path())
			if got, err := os.ReadFile(r.p.Task.Partial()); err != nil || string(got) != "abcd" {
				t.Fatal("lost prefix")
			}
		})
	}
}

func TestRepairAndValidateBeforeWriting(t *testing.T) {
	for _, mode := range []string{"repair", "changed", "unconfirmed", "differentTail", "missing", "badCheckpoint", "moved", "differentTimeline"} {
		t.Run(mode, func(t *testing.T) {
			var changed atomic.Bool
			s := server(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/index.m3u8":
					doc := playlist
					if mode == "differentTimeline" && changed.Load() {
						doc = strings.Replace(doc, "EXTINF:1", "EXTINF:3", 1)
					}
					io.WriteString(w, doc)
				case "/a.ts":
					data := "first"
					if mode == "changed" && changed.Load() {
						data = "other"
					}
					http.ServeContent(w, r, "a.ts", time.Time{}, strings.NewReader(data))
				case "/b.ts":
					io.WriteString(w, "second")
				}
			})
			e := New(s.Client())
			e.command = noTool
			r := newRecording(t, e, s.URL+"/index.m3u8", "")
			pauseAfterFirst(t, r, e)
			changed.Store(true)
			partial := r.p.Task.Partial()
			modify := func(v string) {
				if err := os.WriteFile(partial, []byte(v), 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "repair", "changed":
				modify("wrong")
				r.p.FullCheck = true
				if mode == "repair" {
					r.success(t, e, "firstsecond")
					return
				}
			case "unconfirmed":
				modify("firstsec")
				r.p.Task.Checkpoint.Interrupted = true
				r.success(t, e, "firstsecond")
				return
			case "differentTail":
				modify("firstbad")
			case "missing":
				if err := os.Remove(partial); err != nil {
					t.Fatal(err)
				}
				problem(t, r.run(t.Context(), e), "missing")
				missing(t, partial)
				return
			case "badCheckpoint":
				r.p.Blocks[0].Length--
			case "moved":
				newPath := partial + ".relocated"
				if err := os.Rename(partial, newPath); err != nil {
					t.Fatal(err)
				}
				r.p.Task.Checkpoint.PartialPath = newPath
				r.p.FullCheck = true
				r.success(t, e, "firstsecond")
				return
			}
			before, _ := os.ReadFile(partial)
			problem(t, r.run(t.Context(), e), "conflict")
			after, err := os.ReadFile(partial)
			if err != nil || string(before) != string(after) {
				t.Fatal("overwrote conflicting data")
			}
			missing(t, r.p.Task.Path())
		})
	}
}

func TestNoOverwriteAndFailedCheckpoint(t *testing.T) {
	var gets atomic.Int32
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		gets.Add(1)
		if r.URL.Path == "/index.m3u8" {
			io.WriteString(w, playlist)
		} else {
			io.WriteString(w, "abc")
		}
	})
	e := New(s.Client())
	e.command = noTool
	for _, mode := range []string{"preexisting", "racing", "temporary", "database", "digest"} {
		t.Run(mode, func(t *testing.T) {
			r := newRecording(t, e, s.URL+"/index.m3u8", "")
			target, partial := r.p.Task.Path(), r.p.Task.Partial()
			priorGets := gets.Load()
			sentinel := func(name string) {
				if err := os.WriteFile(name, []byte("existing"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "preexisting":
				sentinel(target)
			case "temporary":
				target = partial
				sentinel(target)
			case "racing":
				r.hook = func(p engine.Progress) error {
					if p.Checkpoint != nil && p.Checkpoint.Sealed {
						sentinel(target)
					}
					return nil
				}
			case "database":
				saveErr := errors.New("mock transaction failure")
				r.hook = func(p engine.Progress) error {
					if p.Checkpoint != nil && p.Downloaded > 0 {
						return saveErr
					}
					return nil
				}
				if err := r.run(t.Context(), e); !errors.Is(err, saveErr) {
					t.Fatal(err)
				}
				missing(t, target)
				if r.p.Task.Downloaded != 0 {
					t.Fatal("saved non-durable progress")
				}
				r.hook = nil
				r.success(t, e, "abcabc")
				return
			case "digest":
				r.p.Task.ExpectedSHA256 = digest("not expected")
				problem(t, r.run(t.Context(), e), "digest")
				missing(t, target)
				if got, err := os.ReadFile(partial); err != nil || string(got) != "abcabc" {
					t.Fatal("digest failure discarded source")
				}
				return
			}
			problem(t, r.run(t.Context(), e), "io")
			if mode != "racing" && gets.Load() != priorGets {
				t.Fatal("made requests before checking file ownership")
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "existing" {
				t.Fatal("overwrote local file")
			}
			if mode == "racing" {
				if !r.p.Task.Checkpoint.Sealed {
					t.Fatal("did not retain sealed file")
				}
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
				priorGets = gets.Load()
				r.hook = nil
				r.success(t, e, "abcabc")
				if gets.Load() != priorGets {
					t.Fatal("sealed output caused a redownload")
				}
			}
		})
	}
}

func TestRecheckRepairsCompleteSpool(t *testing.T) {
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.m3u8" {
			io.WriteString(w, playlist)
			return
		}
		http.ServeContent(w, r, "segment.ts", time.Time{}, strings.NewReader("sample"))
	})
	e := New(s.Client())
	e.command = noTool
	r := newRecording(t, e, s.URL+"/index.m3u8", "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.hook = func(p engine.Progress) error {
		if p.Checkpoint != nil && p.Total > 0 && !p.Checkpoint.Sealed {
			cancel()
		}
		return nil
	}
	if err := r.run(ctx, e); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := os.Truncate(r.p.Task.Partial(), 5); err != nil {
		t.Fatal(err)
	}
	r.p.FullCheck = true
	r.hook = nil
	r.success(t, e, "samplesample")
}

func TestBadResponseDoesNotPublish(t *testing.T) {
	for _, mode := range []string{"range", "extra", "multipart", "compressed", "retry", "expired"} {
		t.Run(mode, func(t *testing.T) {
			s := server(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/index.m3u8" {
					io.WriteString(w, "#EXTM3U\n#EXT-X-BYTERANGE:2@3\na.ts\n#EXT-X-ENDLIST")
					return
				}
				w.Header().Set("Content-Range", "bytes 3-4/5")
				switch mode {
				case "range":
					w.Header().Set("Content-Range", "bytes 2-3/5")
				case "multipart":
					w.Header().Set("Content-Type", "multipart/byteranges")
				case "compressed":
					w.Header().Set("Content-Encoding", "gzip")
				case "retry":
					w.Header().Set("Retry-After", "8")
					w.WriteHeader(429)
					return
				case "expired":
					w.WriteHeader(403)
					return
				}
				w.WriteHeader(206)
				if mode == "extra" {
					w.(http.Flusher).Flush()
					fmt.Fprint(w, "bad")
					return
				}
				io.WriteString(w, "ab")
			})
			e := New(s.Client())
			e.command = noTool
			r := newRecording(t, e, s.URL+"/index.m3u8", "")
			err := r.run(t.Context(), e)
			switch mode {
			case "retry":
				if p := problem(t, err, "network"); p.RetryAfter != 8*time.Second {
					t.Fatal("Retry-After lost")
				}
			case "expired":
				problem(t, err, "expired")
			default:
				problem(t, err, "range")
			}
			missing(t, r.p.Task.Path())
		})
	}
}
