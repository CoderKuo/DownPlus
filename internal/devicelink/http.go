package devicelink

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"downplus/internal/brand"
)

//go:embed phone.html
var phonePage string

var phone = brand.Inline(phonePage)

func (s *Session) allowed(peer netip.Addr) bool {
	if !s.prefix.Contains(peer) {
		return false
	}
	if s.prefix.Addr().IsLoopback() {
		return peer.IsLoopback()
	} // unexported test listener only
	return peer.IsPrivate() && peer != s.prefix.Addr()
}

func matches(auth, key string) bool {
	return key != "" && subtle.ConstantTimeCompare([]byte(auth), []byte("Bearer "+key)) == 1
}

func (s *Session) handle(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	// Same-origin POST needs Origin. Never send a referrer off origin.
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !s.allowed(peer.Addr()) || r.Host != s.listener.Addr().String() {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet && r.RequestURI == "/" {
		h.Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, phone)
		return
	}
	if r.Method != http.MethodPost || r.Header.Get("Origin") != "http://"+r.Host {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	// Bound and finish reading before locking, then recheck expiry and grants.
	var input operation
	if r.RequestURI == "/request" {
		if r.Header.Get("Content-Type") != "application/json" || !decodeOperation(http.MaxBytesReader(w, r.Body, 16<<10), &input) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	} else if r.ContentLength != 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	payload, status := s.respond(peer.Addr().String(), r.RequestURI, r.Header.Get("Authorization"), input)
	h.Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if payload != nil {
		_ = json.NewEncoder(w).Encode(payload)
	}
}

// Keep the same anonymous number while a task remains visible, even when
// a new download changes the sort order. Only the latest snapshot's action
// tickets are valid; the number itself never grants control. Called under mu.
func (s *Session) taskList(control bool) []Summary {
	items := s.hooks.Tasks()
	out := make([]Summary, 0, len(items))
	numbers := make(map[string]int, len(items))
	aliases := make(map[string]taskTicket)
	for _, item := range items {
		id := item.ID
		item.ID, item.Number = "", s.numbers[id]
		if item.Number == 0 {
			s.nextNumber++
			item.Number = s.nextNumber
		}
		numbers[id] = item.Number
		if control {
			var action string
			switch item.Status {
			case "queued", "connecting", "downloading":
				action = "pause"
			case "paused":
				action = "resume"
			}
			if action != "" {
				item.ID = rand.Text()
				aliases[item.ID] = taskTicket{id: id, number: item.Number, action: action}
			}
		}
		out = append(out, item)
	}
	s.numbers, s.aliases = numbers, aliases
	return out
}

func (s *Session) respond(ip, route, auth string, op operation) (any, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live() {
		return nil, http.StatusGone
	}
	st := &s.status
	if route == "/pair" {
		_, secret, _ := strings.Cut(st.PairURL, "#")
		if !matches(auth, secret) {
			return nil, http.StatusForbidden
		}
		// Burn QR atomically. Until desktop approval this tab can only poll state.
		st.PairURL, st.Peer, st.Code, s.key = "", ip, rand.Text()[:6], rand.Text()
		return map[string]any{"key": s.key, "code": st.Code, "seconds": int(time.Until(s.expiry).Seconds())}, http.StatusOK
	}
	if st.Peer != ip || !matches(auth, s.key) {
		return nil, http.StatusForbidden
	}
	if route == "/state" {
		return map[string]any{"approved": st.Approved, "permissions": st.Permissions, "hasText": s.outbound != "", "result": s.result}, http.StatusOK
	}
	if !st.Approved {
		return nil, http.StatusForbidden
	}
	switch route {
	case "/clipboard":
		if !st.Permissions.Clipboard {
			return nil, http.StatusForbidden
		}
		text := s.outbound
		s.outbound = ""
		return map[string]string{"text": text}, http.StatusOK
	case "/tasks":
		if !st.Permissions.Tasks || s.hooks.Tasks == nil {
			return nil, http.StatusForbidden
		}
		return s.taskList(st.Permissions.Control), http.StatusOK
	case "/request":
		if st.Pending != nil || s.result == "applying" {
			return nil, http.StatusConflict
		}
		req, ok := op.validate(st.Permissions, s.aliases)
		if !ok {
			return nil, http.StatusBadRequest
		}
		req.ID = rand.Text()
		s.pendingUntil = time.Now().Add(time.Minute)
		if s.pendingUntil.After(s.expiry) {
			s.pendingUntil = s.expiry
		}
		req.ExpiresAt = s.pendingUntil.UnixMilli()
		st.Pending, s.result = &req, "pending"
		return map[string]bool{"pending": true}, http.StatusAccepted
	default:
		return nil, http.StatusNotFound
	}
}
