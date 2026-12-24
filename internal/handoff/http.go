package handoff

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"downplus/internal/brand"
)

//go:embed phone.html
var phonePage string

var phone = brand.Inline(phonePage)

// Require the actual socket peer, not a forwarding header. Loopback is only
// reachable from the unexported test listener, never through Networks/Start.
func (s *Session) allowed(peer netip.Addr) bool {
	if !s.prefix.Contains(peer) {
		return false
	}
	if s.prefix.Addr().IsLoopback() {
		return peer.IsLoopback()
	}
	return peer.IsPrivate() && peer != s.prefix.Addr()
}

func (s *Session) handle(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; connect-src 'self'; form-action 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'")
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !s.allowed(peer.Addr()) || r.Host != s.listener.Addr().String() {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	// Only the inert, self-contained landing page is public. No path cleaning,
	// query parameters, listings, redirects or filesystem-backed static routes.
	if r.Method == http.MethodGet && r.RequestURI == "/" {
		h.Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, phone)
		return
	}
	if r.Method != http.MethodPost || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "http://"+r.Host ||
		len(r.Header.Values("Authorization")) > 1 || r.Context().Err() != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ip := peer.Addr().String()
	switch r.RequestURI {
	case "/pair":
		s.pair(w, r, ip)
	case "/download", "/upload":
		s.transfer(w, r, ip)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func matches(got, expected string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

func (s *Session) pair(w http.ResponseWriter, r *http.Request, ip string) {
	s.mu.Lock()
	_, token, ok := strings.Cut(s.status.PairURL, "#")
	if !s.live() || !ok || !matches(r.Header.Get("Authorization"), "Bearer "+token) {
		s.mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
		return
	}
	// Burn the QR capability atomically. Only this tab now knows the new key;
	// no cookies, persistent storage or secrets in URLs sent to the server.
	s.status.PairURL, s.status.Peer, s.key = "", ip, rand.Text()
	result := struct {
		Key     string `json:"key"`
		Seconds int64  `json:"seconds"`
		Name    string `json:"name"`
		Size    int64  `json:"size"`
		Receive bool   `json:"receive"`
		Max     int64  `json:"max"`
	}{s.key, int64(time.Until(s.expires).Seconds()), s.status.File, s.status.Size, s.files.dir != nil, MaxBytes}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func (s *Session) transfer(w http.ResponseWriter, r *http.Request, ip string) {
	upload := r.RequestURI == "/upload"
	auth := r.Header.Get("Authorization")
	if !upload {
		// An ordinary POST form streams directly to the mobile download manager,
		// without buffering a large file in JS or putting a key in a link.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128))
		if err != nil || !strings.HasPrefix(string(body), "key=") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		auth = "Bearer " + string(body[4:])
	}
	s.mu.Lock()
	if !s.live() || s.key == "" || s.status.Peer != ip || !matches(auth, "Bearer "+s.key) ||
		(upload && s.files.dir == nil) || (!upload && s.files.file == nil) {
		s.mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if (upload && (s.status.Receiving || s.status.Received != "")) || (!upload && (s.status.Sending || s.status.Sent)) {
		s.mu.Unlock()
		w.WriteHeader(http.StatusConflict)
		return
	}
	if upload {
		s.status.Receiving = true
	} else {
		s.status.Sending = true
	}
	s.pending.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if upload {
			s.status.Receiving = false
		} else {
			s.status.Sending = false
		}
		s.mu.Unlock()
		s.pending.Done()
	}()
	if upload {
		w.WriteHeader(s.receive(w, r))
		return
	}
	if st, err := s.files.file.Stat(); err != nil || !s.file.matches(st, false) {
		http.Error(w, "文件已更改 / File changed", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": s.file.Label}))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(s.file.Size, 10))
	n, err := io.Copy(w, io.NewSectionReader(s.files.file, 0, s.file.Size))
	if err == nil && n == s.file.Size {
		s.mu.Lock()
		s.status.Sent = true
		s.mu.Unlock()
	}
}
