package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"downplus/internal/core"
	"downplus/internal/task"
)

const (
	previewPrefix = "/__downplus_preview/"
	previewTTL    = 2 * time.Minute
)

type previewLease struct {
	path    string
	media   *core.VideoPreview
	expires time.Time
	timer   *time.Timer
	done    chan struct{}
}

// Only one explicitly opened preview exists. A stale close, renewal or timer
// cannot affect the next one, including a new preview of the very same task.
type previewState struct {
	mu      sync.Mutex
	current *previewLease
	closed  bool
	reading int
	opening uint64
}

func (s *previewState) revokeLocked() {
	if p := s.current; p != nil {
		p.timer.Stop()
		close(p.done)
		s.current = nil
	}
}

func (s *previewState) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.revokeLocked()
}

func (s *previewState) lease(path string) *previewLease {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.current
	if p == nil || path != p.path {
		return nil
	}
	if !time.Now().Before(p.expires) {
		s.revokeLocked()
		return nil
	}
	return p
}

func (s *TaskService) OpenVideoPreview(id string) (string, error) {
	state := &s.preview
	state.mu.Lock()
	state.revokeLocked()
	if state.closed || s.manager == nil {
		state.mu.Unlock()
		return "", errors.New("视频预览已关闭")
	}
	state.opening++
	sequence := state.opening
	state.mu.Unlock()

	// Verify the head without delaying close or a newer user selection.
	media, err := s.manager.OpenVideoPreview(id)
	state.mu.Lock()
	defer state.mu.Unlock()
	if err != nil || state.closed || sequence != state.opening {
		return "", errors.New("该任务当前没有可预览的视频数据")
	}
	var token [32]byte
	rand.Read(token[:])
	path := previewPrefix + hex.EncodeToString(token[:])
	p := &previewLease{path: path, media: media, expires: time.Now().Add(previewTTL), done: make(chan struct{})}
	state.current = p
	p.timer = time.AfterFunc(previewTTL, func() { state.lease(path) })
	return path, nil
}

func (s *TaskService) RenewVideoPreview(path string) bool {
	state := &s.preview
	p := state.lease(path)
	if p == nil || !p.media.Valid() {
		s.CloseVideoPreview(path)
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.current != p || !time.Now().Before(p.expires) {
		return false
	}
	p.expires = time.Now().Add(previewTTL)
	p.timer.Reset(previewTTL)
	return true
}

func (s *TaskService) CloseVideoPreview(path string) {
	state := &s.preview
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.current != nil && state.current.path == path {
		state.revokeLocked()
	}
}

func (s *TaskService) previewHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, previewPrefix) {
			next.ServeHTTP(w, r)
			return
		}
		s.servePreview(w, r)
	})
}

// Wails removes the URL scheme before calling its asset handler. Windows
// uses http://wails.localhost, macOS and Linux use wails://localhost.
func previewOrigin(r *http.Request) bool {
	origin := "http://wails.localhost"
	switch r.Host {
	case "localhost":
		origin = "wails://localhost"
	case "wails.localhost":
	default:
		return false
	}
	if r.URL.Host != "" && r.URL.Host != r.Host || r.URL.Scheme != "" && r.URL.Scheme+"://"+r.Host != origin {
		return false
	}
	for header, expected := range map[string]string{"Origin": origin, "Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "video"} {
		if values := r.Header.Values(header); len(values) != 0 && (len(values) != 1 || values[0] != expected) {
			return false
		}
	}
	return true
}

func (s *TaskService) servePreview(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Referrer-Policy", "no-referrer")
	if r.Method != http.MethodGet {
		h.Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !previewOrigin(r) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	state := &s.preview
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" || r.URL.Fragment != "" || r.URL.User != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	p := state.lease(r.URL.Path)
	if p == nil || !p.media.Valid() {
		s.CloseVideoPreview(r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	h.Set("Accept-Ranges", "bytes")
	size := p.media.Size()
	ranges := r.Header.Values("Range")
	start, end, ok := parsePreviewRange(r.Header.Get("Range"), size)
	if !ok || len(ranges) > 1 || len(ranges) == 1 && ranges[0] == "" {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	// Prioritize the browser's byte offset, not a time/size estimate. Do it
	// once so a delayed request cannot keep overriding a subsequent seek.
	p.media.Prioritize(start)
	timeout := time.NewTimer(12 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(180 * time.Millisecond)
	defer tick.Stop()
	for {
		body, err := state.read(p, start, end-start+1)
		if err == nil {
			if r.Context().Err() != nil || state.lease(p.path) != p || !p.media.Valid() {
				w.WriteHeader(http.StatusGone)
				return
			}
			h.Set("Content-Type", p.media.MIME())
			h.Set("Content-Length", strconv.Itoa(len(body)))
			if len(ranges) == 0 && int64(len(body)) == size {
				w.WriteHeader(http.StatusOK)
			} else {
				h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+int64(len(body))-1, size))
				w.WriteHeader(http.StatusPartialContent)
			}
			_, _ = w.Write(body)
			return
		}
		if !errors.Is(err, core.ErrPreviewUnavailable) || !p.media.Valid() {
			s.CloseVideoPreview(p.path)
			w.WriteHeader(http.StatusGone)
			return
		}
		select {
		case <-p.done:
			w.WriteHeader(http.StatusGone)
			return
		case <-r.Context().Done():
			return
		case <-timeout.C:
			h.Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case <-tick.C:
		}
	}
}

// Bound simultaneous block verification, not waiting seeks. No lock spans
// disk reads, digest checks, response writes or waits for a future checkpoint.
func (s *previewState) read(p *previewLease, start, length int64) ([]byte, error) {
	s.mu.Lock()
	if s.current != p || !time.Now().Before(p.expires) {
		s.mu.Unlock()
		return nil, core.ErrPreviewRevoked
	}
	if s.reading >= 3 {
		s.mu.Unlock()
		return nil, core.ErrPreviewUnavailable
	}
	s.reading++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.reading--
		s.mu.Unlock()
	}()
	return p.media.ReadRange(start, length)
}

// Single byte range with inclusive bounds. Never add to an untrusted start
// until the remainder has been bounded by the file and the WebView buffer.
func parsePreviewRange(header string, size int64) (int64, int64, bool) {
	if size <= 0 {
		return 0, 0, false
	}
	if header == "" {
		return 0, min(size, task.BlockSize) - 1, true
	}
	value, ok := strings.CutPrefix(header, "bytes=")
	if !ok || len(value) > 48 || strings.Trim(value, "0123456789-") != "" {
		return 0, 0, false
	}
	first, last, ok := strings.Cut(value, "-")
	if !ok || strings.Contains(last, "-") {
		return 0, 0, false
	}
	var start int64
	end := size - 1
	if first == "" {
		suffix, err := strconv.ParseInt(last, 10, 64)
		if err != nil || suffix <= 0 {
			return 0, 0, false
		}
		start = max(int64(0), size-suffix)
	} else {
		var err error
		start, err = strconv.ParseInt(first, 10, 64)
		if err != nil || start >= size {
			return 0, 0, false
		}
		if last != "" {
			requested, err := strconv.ParseInt(last, 10, 64)
			if err != nil || requested < start {
				return 0, 0, false
			}
			end = min(requested, end)
		}
	}
	return start, start + min(end-start, task.BlockSize-1), true
}
