package desktopapp

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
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

	"downplus/internal/engine"
	"downplus/internal/plugins"
	"downplus/internal/task"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

func TestMain(m *testing.M) {
	if plugins.RunWorker() {
		return
	}
	os.Exit(m.Run())
}

func testDesktop(t *testing.T, db, downloads string) *Desktop {
	t.Helper()
	d, err := Open(db, downloads, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	return d
}

func TestMixedQueuePersistsTorrentSelection(t *testing.T) {
	db, downloads := t.TempDir(), t.TempDir()
	d := testDesktop(t, db, downloads)
	sum := sha1.Sum([]byte("abcde"))
	info := metainfo.Info{Name: "collection", PieceLength: 16384, Pieces: sum[:], Files: []metainfo.FileInfo{{Length: 3, Path: []string{"one.dat"}}, {Length: 2, Path: []string{"dir", "two.dat"}}}}
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: raw}
	var encoded bytes.Buffer
	if err = mi.Write(&encoded); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "demo.torrent")
	if err = os.WriteFile(path, encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	ref, err := d.BT.Import(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	hash := mi.HashInfoBytes().HexString()
	for _, address := range []string{ref, hash, "magnet:?xt=urn:btih:" + hash} {
		r, err := d.Resolve(t.Context(), address)
		if err != nil || r.Kind != "bt" || r.Size != 5 || r.Torrent == nil || len(r.Torrent.Files) != 2 || r.Torrent.Hash != hash {
			t.Fatalf("torrent: %+v, %v", r, err)
		}
	}
	inputs := []task.Input{{URL: ref, Name: "chosen", SelectedFiles: []int{1}, FilePriorities: map[int]int{1: 3}, Seed: true, SeedRatio: 1.5, UploadLimit: 65536},
		{URL: "ftp://example.org/file"}, {URL: "ftps://example.org/file"}, {URL: "sftp://example.org/file", Username: "sample"}, {URL: "https://example.org/video.m3u8"}, {URL: "https://example.org/track.mpd"}, {URL: "https://example.org/manual.pdf"}}
	for i := range inputs {
		inputs[i].StartPaused = true
	}
	if err = d.CreateBatch(inputs); err != nil {
		t.Fatal(err)
	}
	if err = d.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := testDesktop(t, db, downloads)
	records := reopened.List().Tasks
	if len(records) != len(inputs) {
		t.Fatal(len(records))
	}
	var found bool
	for _, v := range records {
		if v.Status != task.Paused {
			t.Fatalf("unexpected start: %s", v.Status)
		}
		if v.URL == ref {
			found = true
			if len(v.SelectedFiles) != 1 || v.SelectedFiles[0] != 1 || v.FilePriorities[1] != 3 || !v.Seed || v.SeedRatio != 1.5 || v.UploadLimit != 65536 {
				t.Fatalf("lost selection %+v", v.Input)
			}
		}
		if strings.HasSuffix(v.URL, ".m3u8") && v.Name != "video.ts" {
			t.Fatal(v.Name)
		}
	}
	if !found {
		t.Fatal("missing torrent")
	}
	if r, err := reopened.Resolve(t.Context(), hash); err != nil || r.Name != "collection" {
		t.Fatal(r, err)
	}
}

func TestWorkerResolveAndRefresh(t *testing.T) {
	d := testDesktop(t, t.TempDir(), t.TempDir())
	const raw = "https://arxiv.org/abs/1706.03762v7"
	const id = "com.downplus.arxiv"
	if err := d.Plugins.Enable(id, true); err != nil {
		t.Fatal(err)
	}
	r, err := d.Resolve(t.Context(), raw)
	if err != nil || r.Kind != "plugin" || r.PluginID != id || len(r.Formats) != 1 || r.Formats[0].URL != "https://arxiv.org/pdf/1706.03762v7" {
		t.Fatal(r, err)
	}
	old := task.Task{Input: task.Input{URL: r.Formats[0].URL + "?expired", PluginID: id, SourceURL: raw}, Total: -1}
	if u, err := d.refresh(t.Context(), old); err != nil || u != r.Formats[0].URL {
		t.Fatal(u, err)
	}
	if err := d.Plugins.Enable(id, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.refresh(t.Context(), old); !errors.Is(err, plugins.ErrDenied) {
		t.Fatal(err)
	}
	if len(d.List().Tasks) != 0 {
		t.Fatal("preview enqueued work")
	}
}

func TestDesktopMetadataAndTransfer(t *testing.T) {
	var requests atomic.Int32
	data := []byte("verified desktop content")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Disposition", `attachment; filename="book.pdf"`)
		http.ServeContent(w, r, "book.pdf", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	d := testDesktop(t, t.TempDir(), t.TempDir())
	x, err := d.Resolve(t.Context(), srv.URL+"/view")
	if err != nil || x.Kind != "http" || x.Size != int64(len(data)) || x.Name != "book.pdf" {
		t.Fatalf("preview %+v %v", x, err)
	}
	if err = d.Create(task.Input{URL: srv.URL + "/view", Name: x.Name}); err != nil {
		t.Fatal(err)
	}
	limit := time.NewTimer(10 * time.Second)
	defer limit.Stop()
	for {
		v := d.List().Tasks[0]
		if v.Status == task.Completed {
			b, err := os.ReadFile(v.Path())
			if err != nil || !bytes.Equal(b, data) || requests.Load() != 2 {
				t.Fatal(err, requests.Load())
			}
			break
		}
		select {
		case <-limit.C:
			t.Fatal(v.Status, v.Error)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func waitCompleted(t *testing.T, d *Desktop, id string) task.Task {
	t.Helper()
	deadline := time.NewTimer(12 * time.Second)
	defer deadline.Stop()
	for {
		v, err := d.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if v.Status == task.Completed && v.Checkpoint.Sealed && v.Total == v.Downloaded {
			return v
		}
		if v.Status == task.NeedsAction || v.Status == task.Failed {
			t.Fatalf("%s: %s", v.Issue, v.Error)
		}
		select {
		case <-deadline.C:
			t.Fatalf("timeout: %s/%s: %s", v.Status, v.Issue, v.Error)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestProcessorProposalRequiresApproval(t *testing.T) {
	const plugin = "com.downplus.organize"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "notes") }))
	defer srv.Close()
	d := testDesktop(t, t.TempDir(), t.TempDir())
	if err := d.Create(task.Input{URL: srv.URL + "/notes", Name: "A   book.PDF", StartPaused: true}); err != nil {
		t.Fatal(err)
	}
	id := d.List().Tasks[0].ID
	if _, err := d.SuggestName(t.Context(), id, plugin); !errors.Is(err, plugins.ErrDenied) {
		t.Fatal(err)
	}
	if err := d.Resume(id); err != nil {
		t.Fatal(err)
	}
	before := waitCompleted(t, d, id)
	name, err := d.SuggestName(t.Context(), id, plugin)
	if err != nil || name != "A book.PDF" {
		t.Fatal(name, err)
	}
	after, err := d.Get(id)
	if err != nil || after.Name != before.Name || before.Revision != after.Revision {
		t.Fatal("proposal changed task", err)
	}
	if _, err := os.Stat(before.Path()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(before.Directory, name)); !os.IsNotExist(err) {
		t.Fatal("renamed without approval")
	}
	if err = d.Plugins.Enable(plugin, false); err != nil {
		t.Fatal(err)
	}
	if _, err = d.SuggestName(t.Context(), id, plugin); !errors.Is(err, plugins.ErrDenied) {
		t.Fatal(err)
	}
	if err = d.Rename(id, name); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(before.Directory, name)); err != nil || string(data) != "notes" {
		t.Fatal(err)
	}
}

func TestDesktopMediaAndMirrors(t *testing.T) {
	const payload = "segment1segment2"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
	var primary, fallback atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/show.m3u8":
			io.WriteString(w, "#EXTM3U\n#EXTINF:2,\n1.ts\n#EXTINF:2,\n2.ts\n#EXT-X-ENDLIST\n")
		case "/1.ts", "/2.ts":
			io.WriteString(w, "segment"+r.URL.Path[1:2])
		case "/mirror.meta4":
			fmt.Fprintf(w, `<metalink xmlns="urn:ietf:params:xml:ns:metalink"><file name="mirror.dat"><hash type="sha-256">%s</hash><url priority="1">/expired.dat</url><url priority="2">/backup.dat</url></file></metalink>`, sum)
		case "/expired.dat":
			primary.Add(1)
			w.WriteHeader(403)
		case "/backup.dat":
			fallback.Add(1)
			io.WriteString(w, payload)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	db, root := t.TempDir(), t.TempDir()
	d := testDesktop(t, db, root)
	playlist := srv.URL + "/show.m3u8"
	media, err := d.Resolve(t.Context(), playlist)
	if err != nil || media.Kind != "media" || media.Name != "show.ts" || len(media.Formats) != 1 {
		t.Fatal(media, err)
	}
	links, err := d.Resolve(t.Context(), srv.URL+"/mirror.meta4")
	if err != nil || links.Kind != "links" || len(links.Inputs) != 1 || !links.Inputs[0].SameOriginOnly || len(links.Inputs[0].Mirrors) != 1 || links.Inputs[0].ExpectedSHA256 != sum {
		t.Fatal(links, err)
	}
	if len(d.List().Tasks) != 0 || primary.Load()+fallback.Load() != 0 {
		t.Fatal("preview started downloading")
	}
	if err = d.CreateBatch([]task.Input{links.Inputs[0], {URL: playlist, Name: media.Name, MediaFormat: media.Formats[0].ID, ExpectedSHA256: sum}}); err != nil {
		t.Fatal(err)
	}
	for _, item := range d.List().Tasks {
		x := waitCompleted(t, d, item.ID)
		b, err := os.ReadFile(x.Path())
		if err != nil || string(b) != payload || x.SHA256 != sum {
			t.Fatal(x.Name, err)
		}
	}
	if primary.Load() != 1 || fallback.Load() != 1 {
		t.Fatalf("requests: primary=%d backup=%d", primary.Load(), fallback.Load())
	}
	if err = d.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := testDesktop(t, db, root)
	items := reopened.List().Tasks
	if len(items) != 2 {
		t.Fatal(len(items))
	}
	for _, v := range items {
		if v.Status != task.Completed || v.SHA256 != sum || !v.Checkpoint.Sealed {
			t.Fatal("missing verified result", v.Name)
		}
		if v.Name == "show.ts" && (v.MediaFormat != media.Formats[0].ID || v.Checkpoint.Media == "") {
			t.Fatal("lost media checkpoint")
		}
		if v.Name == "mirror.dat" && (v.URL != srv.URL+"/backup.dat" || !v.SameOriginOnly) {
			t.Fatal("lost approved mirror or redirect policy")
		}
	}
}

func TestDesktopSubscribeOnceAcrossRestart(t *testing.T) {
	var files atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			io.WriteString(w, `<rss version="2.0"><channel><title>test</title><item><guid>one</guid><enclosure url="/podcast.mp3"/></item></channel></rss>`)
		case "/podcast.mp3":
			files.Add(1)
			io.WriteString(w, "podcast")
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	db, root := t.TempDir(), t.TempDir()
	d := testDesktop(t, db, root)
	if err := d.Sources.Subscribe(srv.URL + "/feed"); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for len(d.List().Tasks) == 0 || d.Sources.List()[0].LastCheck == 0 {
		select {
		case <-deadline.C:
			t.Fatal("feed timeout", d.Sources.List())
		case <-time.After(10 * time.Millisecond):
		}
	}
	x := waitCompleted(t, d, d.List().Tasks[0].ID)
	if x.Name != "podcast.mp3" || !x.SameOriginOnly {
		t.Fatal("lost source policy")
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := testDesktop(t, db, root)
	feeds := reopened.Sources.List()
	if len(feeds) != 1 {
		t.Fatal(feeds)
	}
	if err := reopened.Sources.Poll(t.Context(), feeds[0].ID); err != nil {
		t.Fatal(err)
	}
	if len(reopened.List().Tasks) != 1 || files.Load() != 1 {
		t.Fatal("duplicate delivery")
	}
}

// Hold every response after the headers. A lower transport cap would prevent
// all the workers from opening their bodies, even on a very fast loopback link.
func TestHTTPConnectionPresets(t *testing.T) {
	for _, limit := range []int{16, 32, 64} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			full := os.Getenv("DOWNPLUS_VERIFY_RANGES") == "1"
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			ready := make(chan struct{})
			var requests atomic.Int32
			// One distinct marker per logical block and a short final tail. Stream
			// the rest from a shared buffer instead of allocating a 256 MiB fixture.
			const block = task.BlockSize
			size := int64(limit)*block + 1
			padding := make([]byte, block-1)
			write := func(dst io.Writer, start, end int64) {
				for pos := start; pos < end; pos += block {
					if _, err := dst.Write([]byte{byte(pos / block)}); err != nil {
						return
					}
					if _, err := dst.Write(padding[:min(block, end-pos)-1]); err != nil {
						return
					}
				}
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				start, end, status := int64(0), size, http.StatusOK
				w.Header().Set("ETag", `"stable"`)
				if header := r.Header.Get("Range"); header != "" {
					var last int64
					if _, err := fmt.Sscanf(header, "bytes=%d-%d", &start, &last); err != nil || start <= 0 || start%block != 0 || last >= size || last < start || r.Header.Get("If-Range") != `"stable"` {
						t.Errorf("invalid range: %s", header)
						w.WriteHeader(416)
						return
					}
					if r.URL.Path == "/fallback.bin" {
						w.WriteHeader(http.StatusTooManyRequests)
						return
					}
					end, status = last+1, http.StatusPartialContent
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, last, size))
				}
				w.Header().Set("Content-Length", fmt.Sprint(end-start))
				w.WriteHeader(status)
				w.(http.Flusher).Flush()
				select {
				case <-ready:
					write(w, start, end)
				case <-r.Context().Done():
				case <-ctx.Done():
				}
			}))
			defer srv.Close()
			defer cancel()
			net := newNetwork(nil)
			defer net.close()
			in := task.Input{URL: srv.URL + "/file.bin", Directory: t.TempDir(), MaxConnections: limit}
			if full {
				h := sha256.New()
				write(h, 0, size)
				in.ExpectedSHA256 = fmt.Sprintf("%x", h.Sum(nil))
			}
			job, err := task.New(in)
			if err != nil {
				t.Fatal(err)
			}
			peak, sealed := 0, false
			e := policyEngine{network: net}
			err = e.Run(ctx, engine.PreparedTask{Task: job}, func(ev engine.Progress) error {
				if ev.Connections == limit && peak < limit {
					if full {
						close(ready)
					} else {
						cancel()
					}
				}
				peak = max(peak, ev.Connections)
				if ev.Checkpoint != nil && ev.Checkpoint.Sealed {
					sealed = ev.Segmented && ev.Downloaded == size && ev.SHA256 == in.ExpectedSHA256
				}
				return nil
			})
			if peak != limit || int(requests.Load()) != limit || sealed != full || (full && err != nil) || (!full && !errors.Is(err, context.Canceled)) {
				t.Fatalf("peak=%d requests=%d sealed=%v err=%v", peak, requests.Load(), sealed, err)
			}
			if !full {
				t.Logf("cancelled at peak=%d requests=%d", peak, requests.Load())
				return
			}
			checkPublished := func(job task.Task) {
				t.Helper()
				f, err := os.Open(job.Path())
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				h := sha256.New()
				n, err := io.Copy(h, f)
				if err != nil || n != size || fmt.Sprintf("%x", h.Sum(nil)) != in.ExpectedSHA256 {
					t.Fatalf("published file mismatch: bytes=%d err=%v", n, err)
				}
			}
			checkPublished(job)
			t.Logf("peak=%d requests=%d bytes=%d published SHA256 verified", peak, requests.Load(), size)

			// Same file size, but the server rejects the first Range probe. Keep
			// the original GET, without launching workers or repeating the GET.
			requests.Store(0)
			in.URL = srv.URL + "/fallback.bin"
			fallback, err := task.New(in)
			if err != nil {
				t.Fatal(err)
			}
			peak, sealed = 0, false
			err = e.Run(ctx, engine.PreparedTask{Task: fallback}, func(ev engine.Progress) error {
				peak = max(peak, ev.Connections)
				if ev.Segmented {
					return errors.New("unexpected segmentation after 429")
				}
				if ev.Checkpoint != nil && ev.Checkpoint.Sealed {
					sealed = ev.Downloaded == size && ev.SHA256 == in.ExpectedSHA256
				}
				return nil
			})
			if err != nil || !sealed || peak != 1 || requests.Load() != 2 {
				t.Fatalf("fallback: peak=%d requests=%d sealed=%v err=%v", peak, requests.Load(), sealed, err)
			}
			checkPublished(fallback)
			t.Logf("429 fallback: peak=%d requests=%d published SHA256 verified", peak, requests.Load())
		})
	}
}

func TestRedirectionAndPluginPermissions(t *testing.T) {
	n := newNetwork(func(string, string) bool { return false })
	defer n.close()
	client := n.client(task.Task{Input: task.Input{SameOriginOnly: true}})
	from, _ := http.NewRequest(http.MethodGet, "https://feed.example/a", nil)
	for _, addr := range []string{"https://another.example/b", "http://feed.example/b", "https://feed.example:8000/b"} {
		to, _ := http.NewRequest(http.MethodGet, addr, nil)
		if err := client.CheckRedirect(to, []*http.Request{from}); err == nil {
			t.Fatal(addr)
		}
	}
	if _, err := n.client(task.Task{Input: task.Input{PluginID: "disabled"}}).Do(from); err == nil {
		t.Fatal("plugin grant missing")
	}
}

func TestLogRotation(t *testing.T) {
	l, err := OpenLog(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.limit = 7
	for i := range 3 {
		if _, err = fmt.Fprintf(l, "data %d", i); err != nil {
			t.Fatal(err)
		}
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(l.path + ".1"); err != nil || string(b) != "data 1" {
		t.Fatal(string(b), err)
	}
	if _, err := io.WriteString(l, "closed"); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
}
