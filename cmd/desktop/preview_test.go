package main

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"downplus/internal/core"
	"downplus/internal/engine"
	"downplus/internal/storage"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

const previewHead = "\x00\x00\x00\x10ftypisom\x00\x00\x00\x00local head"
const previewTail = "confirmed tail"
const previewSize = 2*task.BlockSize + int64(len(previewTail))

// A local worker, not an HTTP server. Write the middle bytes up front but
// deliberately withhold their checkpoint until the test releases it.
type previewWorker struct {
	engine.Engine
	ready   chan error
	record  task.Task
	control *engine.TransferControl
	commit  func() error
}

func (w *previewWorker) Prepare(_ context.Context, t task.Task) (engine.PreparedTask, error) {
	return engine.PreparedTask{Task: t}, nil
}

func (w *previewWorker) Run(ctx context.Context, p engine.PreparedTask, report engine.Reporter) error {
	err := w.prepare(p, report)
	w.ready <- err
	if err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func (w *previewWorker) prepare(p engine.PreparedTask, report engine.Reporter) error {
	w.record, w.control = p.Task, p.Control
	f, err := os.OpenFile(p.Task.Partial(), os.O_CREATE|os.O_RDWR|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	var blocks []task.Block
	for i, part := range []string{previewHead, "seek-data", previewTail} {
		b := task.Block{Index: int64(i), Length: int64(len(part)), Hash: blake3.Sum256([]byte(part))}
		if _, err := f.WriteAt([]byte(part), b.Start()); err != nil {
			return err
		}
		blocks = append(blocks, b)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	cp := task.Checkpoint{Sparse: true, ModTime: info.ModTime().UnixNano(), Resource: task.Resource{Source: "source"}}
	count := blocks[0].Length + blocks[2].Length
	if err := report(engine.Progress{Checkpoint: &cp, Total: previewSize, Downloaded: count, Blocks: []task.Block{blocks[0], blocks[2]}}); err != nil {
		return err
	}
	w.commit = func() error {
		return report(engine.Progress{Checkpoint: &cp, Total: previewSize, Downloaded: count + blocks[1].Length, Blocks: []task.Block{blocks[1]}})
	}
	return report(engine.Progress{Status: task.Downloading, Total: previewSize, Downloaded: previewSize})
}

func previewDesktop(t *testing.T) (*TaskService, *previewWorker, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "preview.db"))
	if err != nil {
		t.Fatal(err)
	}
	worker := &previewWorker{ready: make(chan error, 1)}
	m, err := core.New(db, worker, dir, nil)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	s := &TaskService{manager: m}
	t.Cleanup(func() {
		s.preview.close()
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := m.Create(task.Input{URL: "https://example.invalid/movie.mp4", Directory: dir}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-worker.ready:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worker not ready")
	}
	path, err := s.OpenVideoPreview(worker.record.ID)
	if err != nil || !strings.HasPrefix(path, previewPrefix) || len(path) != len(previewPrefix)+64 || strings.Contains(path, worker.record.ID) {
		t.Fatalf("invalid preview URL: %v", err)
	}
	worker.priority(t, 0)
	return s, worker, path
}

func (w *previewWorker) priority(t *testing.T, expected int64) {
	t.Helper()
	select {
	case <-w.control.Changed():
		if got := w.control.TakePriority(); got != expected {
			t.Fatalf("priority = %d; want %d", got, expected)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("missing priority %d", expected)
	}
}

func previewRequest(path, r string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "wails.localhost"
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Sec-Fetch-Dest", "video")
	if r != "" {
		req.Header.Set("Range", r)
	}
	return req
}

func previewResponse(s *TaskService, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.previewHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(w, r)
	return w
}

func TestVideoPreviewHandlerRangeAndSeek(t *testing.T) {
	s, worker, path := previewDesktop(t)
	for _, tc := range []struct {
		r     string
		start int64
		want  string
	}{
		{"bytes=0-1", 0, previewHead[:2]},
		{"bytes=0-4095", 0, previewHead},
		{"bytes=8-", 8, previewHead[8:]},
		{"bytes=8388608-8388616", 2 * task.BlockSize, previewTail[:9]},
		{"bytes=-4", previewSize - 4, "tail"},
		{"", 0, previewHead},
	} {
		w := previewResponse(s, previewRequest(path, tc.r))
		worker.priority(t, tc.start)
		wantRange := fmt.Sprintf("bytes %d-%d/%d", tc.start, tc.start+int64(len(tc.want))-1, previewSize)
		if w.Code != 206 || w.Body.String() != tc.want || w.Header().Get("Content-Range") != wantRange || w.Header().Get("Content-Length") != strconv.Itoa(len(tc.want)) {
			t.Fatalf("range %q: %d %q %v", tc.r, w.Code, w.Body.String(), w.Header())
		}
		for k, v := range map[string]string{"Accept-Ranges": "bytes", "Content-Type": "video/mp4", "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Cross-Origin-Resource-Policy": "same-origin"} {
			if w.Header().Get(k) != v {
				t.Fatalf("header %s: %q", k, w.Header().Get(k))
			}
		}
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- previewResponse(s, previewRequest(path, "bytes=4194309-4194312")) }()
	worker.priority(t, task.BlockSize+5)
	select {
	case <-result:
		t.Fatal("returned before the seek checkpoint")
	default:
	}
	if err := worker.commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case w := <-result:
		if w.Code != 206 || w.Body.String() != "data" {
			t.Fatalf("seek: %d %q", w.Code, w.Body.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not retry after a checkpoint")
	}
}

func TestVideoPreviewRemovedFileCancelsPendingRange(t *testing.T) {
	s, worker, path := previewDesktop(t)
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- previewResponse(s, previewRequest(path, "bytes=5000000-")) }()
	worker.priority(t, 5000000)
	if err := os.Remove(worker.record.Partial()); err != nil {
		t.Fatal(err)
	}
	select {
	case w := <-result:
		if w.Code != http.StatusGone || w.Body.Len() != 0 || s.RenewVideoPreview(path) {
			t.Fatalf("missing file kept the URL alive: %d", w.Code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing file did not stop the request")
	}
}

func TestVideoPreviewRejectsMalformedRanges(t *testing.T) {
	s, worker, path := previewDesktop(t)
	for _, r := range []string{"", "bytes=1-0", "bytes=00-+3", "bytes=+3-4", "items=0-3", "bytes=0-1,3-4", "bytes=-0", "bytes=-", "bytes=--3", "bytes=3--4", "bytes=9223372036854775808-", "bytes=0-9223372036854775808", fmt.Sprintf("bytes=%d-", previewSize), "bytes= 3-"} {
		req := previewRequest(path, "")
		req.Header.Set("Range", r)
		w := previewResponse(s, req)
		if w.Code != 416 || w.Body.Len() != 0 || w.Header().Get("Content-Range") != fmt.Sprintf("bytes */%d", previewSize) {
			t.Fatalf("invalid range %q: %d", r, w.Code)
		}
	}
	req := previewRequest(path, "bytes=0-3")
	req.Header.Add("Range", "bytes=4-5")
	if previewResponse(s, req).Code != 416 || worker.control.TakePriority() != -1 {
		t.Fatal("invalid range caused a seek")
	}
	start, end, ok := parsePreviewRange("bytes=9223372036854775805-", math.MaxInt64)
	if !ok || start != math.MaxInt64-2 || end != math.MaxInt64-1 {
		t.Fatalf("overflow at valid last range: %d %d", start, end)
	}
	if _, end, ok := parsePreviewRange("bytes=0-", math.MaxInt64); !ok || end != task.BlockSize-1 {
		t.Fatal("open-ended response was not bounded")
	}
}

func TestVideoPreviewLocalRoutesAndRevocation(t *testing.T) {
	s, worker, path := previewDesktop(t)
	if previewResponse(s, previewRequest("/assets/index.js", "")).Code != http.StatusNoContent {
		t.Fatal("non-preview asset intercepted")
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Method = http.MethodHead },
		func(r *http.Request) { r.Method = http.MethodPost },
		func(r *http.Request) { r.Host = "outside.invalid" },
		func(r *http.Request) { r.Header.Set("Origin", "https://outside.invalid") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Dest", "document") },
		func(r *http.Request) { r.URL.RawQuery = "path=other.mp4" },
		func(r *http.Request) { r.URL.RawPath = "/%5f" + path[2:] },
		func(r *http.Request) { r.URL.Path += "/other.mp4" },
		func(r *http.Request) { r.URL.Path = previewPrefix + worker.record.ID },
	} {
		r := previewRequest(path, "bytes=0-3")
		change(r)
		if w := previewResponse(s, r); w.Code < 400 || w.Body.Len() != 0 {
			t.Fatalf("unexpected response %d", w.Code)
		}
	}
	if !s.RenewVideoPreview(path) || worker.control.TakePriority() != -1 {
		t.Fatal("rejected requests affected the current lease")
	}
	next, err := s.OpenVideoPreview(worker.record.ID)
	if err != nil || next == path || s.RenewVideoPreview(path) || previewResponse(s, previewRequest(path, "bytes=0-1")).Code != 404 {
		t.Fatal("prior URL was not revoked")
	}
	worker.priority(t, 0)
	s.CloseVideoPreview(path)
	if !s.RenewVideoPreview(next) {
		t.Fatal("stale close affected the new lease")
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- previewResponse(s, previewRequest(next, "bytes=4194304-")) }()
	worker.priority(t, task.BlockSize)
	s.CloseVideoPreview(next)
	select {
	case w := <-result:
		if w.Code != http.StatusGone || w.Body.Len() != 0 {
			t.Fatalf("closed preview leaked bytes: %d", w.Code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("waiting request not cancelled")
	}
	path, err = s.OpenVideoPreview(worker.record.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.preview.mu.Lock()
	s.preview.current.expires = time.Now().Add(-time.Second)
	s.preview.mu.Unlock()
	if s.RenewVideoPreview(path) || previewResponse(s, previewRequest(path, "bytes=0-1")).Code != 404 {
		t.Fatal("expired preview revived")
	}
	s.preview.close()
	if _, err := s.OpenVideoPreview(worker.record.ID); err == nil {
		t.Fatal("reopened during shutdown")
	}
}
