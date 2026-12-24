package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
)

// Run only the current Go test executable as a stand-in for FFmpeg. It checks
// the child workspace and input bytes, not just the parent command builder.
func TestMockMuxer(t *testing.T) {
	if os.Getenv("DOWNPLUS_MEDIA_TEST_HELPER") != "local" {
		return
	}
	i := slices.Index(os.Args, "--")
	if i < 0 {
		t.Fatal("missing child arguments")
	}
	args := os.Args[i+1:]
	count := 0
	for i, arg := range args {
		if strings.ContainsAny(arg, "/:\\") && !strings.HasSuffix(arg, ":0") && !strings.HasSuffix(arg, ":0?") && arg != "-c:s" {
			t.Fatalf("unexpected argument %s", arg)
		}
		if arg != "-i" {
			continue
		}
		name := args[i+1]
		if filepath.Base(name) != name || !strings.HasPrefix(name, "track-") {
			t.Fatal("input not local")
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != []string{"VIDEO", "AUDIO", "WEBVTT\n\n"}[count] {
			t.Fatalf("track %d was not selected correctly", count)
		}
		count++
	}
	if count != 3 || args[len(args)-1] != "result.dat" {
		t.Fatal("wrong output")
	}
	if err := os.WriteFile("result.dat", []byte("mux"), 0600); err != nil {
		t.Fatal(err)
	}
}

func mockMuxer(t *testing.T) func(context.Context, ...string) (*exec.Cmd, error) {
	t.Helper()
	return func(ctx context.Context, args ...string) (*exec.Cmd, error) {
		joined := strings.Join(args, " ")
		for _, required := range []string{"-nostdin", "-n ", "-map 0:v:0", "-map 1:a:0", "-map 2:s:0", "-c:s mov_text", "-f mp4 result.dat"} {
			if !strings.Contains(joined, required) {
				t.Errorf("missing %q in %s", required, joined)
			}
		}
		if strings.Count(joined, "-protocol_whitelist file") != 3 || strings.Contains(joined, "private") || strings.Contains(joined, "https") || strings.Contains(joined, ";") {
			t.Errorf("unsafe command %q", joined)
		}
		if strings.Contains(joined, "-f mov") && !strings.Contains(joined, "-enable_drefs 0 -use_absolute_path 0") {
			t.Error("external MOV references not disabled")
		}
		self, err := os.Executable()
		if err != nil {
			return nil, err
		}
		cmd := exec.CommandContext(ctx, self, append([]string{"-test.run=^TestMockMuxer$", "--"}, args...)...)
		cmd.Env = append(os.Environ(), "DOWNPLUS_MEDIA_TEST_HELPER=local")
		cmd.Stderr = os.Stderr
		return cmd, nil
	}
}

func TestSelectTracksFFmpegAndOfflineRetry(t *testing.T) {
	const hls = `#EXTM3U
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="a",NAME="Main",LANGUAGE="en",URI="main.m3u8",DEFAULT=YES
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="a",NAME="中文",LANGUAGE="zh",URI="zh.m3u8"
#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="s",NAME="Captions",LANGUAGE="en",URI="sub.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=1280x720,AUDIO="a",SUBTITLES="s"
video.m3u8?sig=private`
	const dash = `<MPD mediaPresentationDuration="PT3S"><Period>
<AdaptationSet mimeType="video/mp4"><Representation id="video" height="720"><SegmentTemplate timescale="1" duration="3" media="$RepresentationID$-$Number$.m4s?sig=private"/></Representation></AdaptationSet>
<AdaptationSet mimeType="audio/mp4" lang="en"><Representation id="main"><BaseURL>main.m4a</BaseURL></Representation></AdaptationSet>
<AdaptationSet mimeType="audio/mp4" lang="zh"><Label>中文</Label><Representation id="a"><BaseURL>zh.m4a</BaseURL></Representation></AdaptationSet>
<AdaptationSet mimeType="text/vtt" lang="en"><Label>Captions</Label><Representation id="s"><BaseURL>sub.vtt</BaseURL></Representation></AdaptationSet>
</Period></MPD>`
	for name, doc := range map[string]string{"master.m3u8": hls, "master.mpd": dash} {
		t.Run(name, func(t *testing.T) {
			var count atomic.Int32
			s := server(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/" + name:
					io.WriteString(w, doc)
				case "/video.m3u8":
					io.WriteString(w, "#EXTM3U\nvideo.ts\n#EXT-X-ENDLIST")
				case "/zh.m3u8":
					io.WriteString(w, "#EXTM3U\nzh.m4a\n#EXT-X-ENDLIST")
				case "/sub.m3u8":
					io.WriteString(w, "#EXTM3U\nsub.vtt\n#EXT-X-ENDLIST")
				case "/video.ts", "/video-1.m4s":
					count.Add(1)
					io.WriteString(w, "VIDEO")
				case "/zh.m4a":
					count.Add(1)
					io.WriteString(w, "AUDIO")
				case "/sub.vtt":
					count.Add(1)
					io.WriteString(w, "WEBVTT\n\n")
				default:
					t.Errorf("unselected resource fetched: %s", r.URL.Path)
					w.WriteHeader(404)
				}
			})
			e := New(s.Client())
			// Process-local test override only; no system configuration changes.
			t.Setenv("PATH", t.TempDir())
			r := newRecording(t, e, s.URL+"/"+name, "output ; sample.mp4")
			formats, err := e.Inspect(t.Context(), r.p.Task.URL)
			if err != nil || len(formats) != 4 {
				t.Fatalf("%+v %v", formats, err)
			}
			seen := map[string]bool{}
			for _, f := range formats {
				if f.ID == "" || seen[f.ID] || f.Extension != "mp4" {
					t.Fatalf("invalid selection: %+v", f)
				}
				seen[f.ID] = true
				if f.Audio == "中文" && f.Subtitle == "Captions" {
					r.p.Task.MediaFormat = f.ID
					r.p.Task.MediaAudio = f.Audio
					r.p.Task.MediaSubtitle = f.Subtitle
				}
			}
			if r.p.Task.MediaFormat == "" {
				t.Fatal("missing audio/subtitle combination")
			}
			p := problem(t, r.run(t.Context(), e), "ffmpeg")
			if !strings.Contains(p.Message, "FFmpeg") || !strings.Contains(p.Message, "保留") {
				t.Fatal("missing tool message not actionable")
			}
			missing(t, r.p.Task.Path())
			spool := r.p.Task.Partial()
			if got, err := os.ReadFile(spool); err != nil || string(got) != "VIDEOAUDIOWEBVTT\n\n" {
				t.Fatal("input not retained")
			}
			if count.Load() != 3 || !slices.Contains(r.statuses, task.Processing) || r.p.Task.Downloaded != r.p.Task.Total || r.p.Task.Checkpoint.Sealed {
				t.Fatal("unexpected processing checkpoint")
			}
			s.Close()
			e = New(s.Client())
			e.command = mockMuxer(t)
			saveFailure := errors.New("mock commit failed")
			r.hook = func(p engine.Progress) error {
				if p.Checkpoint != nil && p.Checkpoint.Sealed {
					return saveFailure
				}
				return nil
			}
			if err := r.run(t.Context(), e); !errors.Is(err, saveFailure) {
				t.Fatal(err)
			}
			missing(t, r.p.Task.Path())
			if entries, err := os.ReadDir(r.p.Task.Directory); err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(spool) {
				t.Fatal("orphaned output or lost input")
			}
			r.hook = nil
			r.success(t, e, "mux")
			missing(t, spool)
			if r.p.Task.Partial() == spool {
				t.Fatal("reused source checkpoint")
			}
		})
	}
}

func TestOutputMuxer(t *testing.T) {
	s := session{transfer: transfer{ctx: t.Context()}, meta: cursor{Tracks: []stream{{Kind: "video", Demux: "mov"}}}}
	stop := errors.New("command inspected")
	for ext, format := range map[string]string{"ts": "mpegts", "webm": "webm", "mkv": "matroska", "mp4": "mp4", "invalid": ""} {
		e := New(nil)
		e.command = func(ctx context.Context, args ...string) (*exec.Cmd, error) {
			if format == "" || !slices.Equal(args[len(args)-3:], []string{"-f", format, "result.dat"}) {
				t.Errorf("wrong %s muxing command %v", ext, args)
			}
			return nil, stop
		}
		_, err := s.merge(e, t.TempDir(), ext)
		if format == "" {
			problem(t, err, "media")
		} else if !errors.Is(err, stop) {
			t.Fatal(err)
		}
	}
}

func TestProcessingCancellationRetainsSource(t *testing.T) {
	s := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.m3u8" {
			io.WriteString(w, playlist)
		} else {
			io.WriteString(w, "video")
		}
	})
	e := New(s.Client())
	r := newRecording(t, e, s.URL+"/index.m3u8", "convert.mp4")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r.hook = func(p engine.Progress) error {
		if p.Status == task.Processing {
			cancel()
		}
		return nil
	}
	e.command = func(ctx context.Context, args ...string) (*exec.Cmd, error) { return nil, ctx.Err() }
	if err := r.run(ctx, e); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if r.p.Task.Downloaded != 10 || r.p.Task.Checkpoint.Sealed {
		t.Fatal("cancel lost source")
	}
	missing(t, r.p.Task.Path())
}

// Opt in with the absolute path to a trusted FFmpeg build with libvpx. Use
// generated local tracks only; no media files, network services or PATH edits.
func TestRealDASHMux(t *testing.T) {
	tool := os.Getenv("DOWNPLUS_TEST_FFMPEG")
	if tool == "" {
		t.Skip("set DOWNPLUS_TEST_FFMPEG to exercise a real WebM muxer")
	}
	if !filepath.IsAbs(tool) {
		t.Fatal("expected an absolute FFmpeg path")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	// Three Opus packets of digital silence generated by a zero-valued Web
	// Audio ConstantSourceNode, a MediaStreamDestination and MediaRecorder.
	const silence = "GkXfo59ChoEBQveBAULygQRC84EIQoKEd2VibUKHgQRChYECGFOAZwEAAAAAAAEiEU2bdLlNu4tTq4QVSalmU6yBbk27i1OrhBZUrmtTrIGTTbuLU6uEH0O2dVOsgddNu4xTq4QcU7trU6yCARDsrgAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAVSalmoCrXsYMPQkBEiYRC8DKwTYCGQ2hyb21lV0GGQ2hyb21lFlSua7+uvdeBAXPFhzvBitu9ASyDgQKGhkFfT1BVU2Oik09wdXNIZWFkAQIAAIC7AAAAAADhjbWERzuAAJ+BAmJkgSAfQ7Z1AQAAAAAAAC3ngQCjjIEAAID/A//+//7//qOMgQA9gP8D//7//v/+o4yBAHiA/wP//v/+//4cU7trjbuLs4EAt4b3gQHxgdc="
	audio, err := base64.StdEncoding.DecodeString(silence)
	if err != nil {
		t.Fatal(err)
	}
	var frame bytes.Buffer
	if err := jpeg.Encode(&frame, image.NewGray(image.Rect(0, 0, 64, 48)), nil); err != nil {
		t.Fatal(err)
	}
	gen := exec.CommandContext(ctx, tool, "-loglevel", "error", "-f", "image2pipe", "-c:v", "mjpeg", "-i", "pipe:0", "-c:v", "libvpx", "-f", "webm", "pipe:1")
	gen.Stdin = bytes.NewReader(bytes.Repeat(frame.Bytes(), 5))
	gen.Stderr = os.Stderr
	video, err := gen.Output()
	if err != nil {
		t.Fatal(err)
	}
	const mpd = `<MPD type="static"><Period>
<AdaptationSet mimeType="video/webm"><Representation id="v"><BaseURL>v.webm</BaseURL></Representation></AdaptationSet>
<AdaptationSet mimeType="audio/webm" lang="en"><Representation id="a"><BaseURL>a.webm</BaseURL></Representation></AdaptationSet>
</Period></MPD>`
	s := server(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/demo.mpd":
			io.WriteString(w, mpd)
		case "/v.webm":
			w.Write(video)
		case "/a.webm":
			w.Write(audio)
		default:
			t.Error("unexpected media resource")
			w.WriteHeader(404)
		}
	})
	e := New(s.Client())
	e.command = func(ctx context.Context, args ...string) (*exec.Cmd, error) {
		cmd := exec.CommandContext(ctx, tool, args...)
		cmd.Stderr = os.Stderr
		return cmd, nil
	}
	r := newRecording(t, e, s.URL+"/demo.mpd", "merged.webm")
	if err = r.run(ctx, e); err != nil {
		t.Fatal(err)
	}
	job := r.p.Task
	body, err := os.ReadFile(job.Path())
	if err != nil || !job.Checkpoint.Sealed || !slices.Contains(r.statuses, task.Processing) || job.SHA256 != digest(string(body)) {
		t.Fatal("missing verified FFmpeg output", err)
	}
	// Require both streams to be independently recognized by the demuxer.
	probe := exec.CommandContext(ctx, tool, "-nostdin", "-loglevel", "error", "-protocol_whitelist", "file", "-f", "matroska", "-i", job.Path(), "-map", "0:v:0", "-map", "0:a:0", "-c", "copy", "-f", "webm", "pipe:1")
	probe.Stderr = os.Stderr
	out, err := probe.Output()
	if err != nil || !bytes.Contains(out, []byte("V_VP8")) || !bytes.Contains(out, []byte("A_OPUS")) {
		t.Fatal("cannot read both tracks from merged output", err)
	}
	t.Logf("VP8 %d bytes + Opus %d bytes, verified WebM %d bytes", len(video), len(audio), len(body))
}
