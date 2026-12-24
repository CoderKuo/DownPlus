// Package devicelink provides a short-lived, desktop-authorized phone link.
// No discovery, saved credentials, clipboard reads or background listener.
package devicelink

import (
	"crypto/rand"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"downplus/internal/handoff"
	"golang.org/x/net/netutil"
)

const lifetime = 5 * time.Minute

var ErrUnavailable = errors.New("device link unavailable")

// The desktop chooses an interface ID from the existing private IPv4 picker.
// Re-read current OS metadata; never bind to caller-supplied addresses or ports.
func Start(id string, hooks Hooks) (*Session, error) {
	networks, err := handoff.Networks()
	if err != nil {
		return nil, ErrUnavailable
	}
	for _, nic := range networks {
		if nic.ID != id {
			continue
		}
		_, cidr, _ := strings.Cut(nic.ID, ":")
		p, err := netip.ParsePrefix(cidr)
		if err == nil && p.Addr().Is4() && p.Addr().IsPrivate() && p.Addr().String() == nic.Address && p.Bits() > 0 && p.Bits() < 32 {
			return listen(p, hooks, lifetime)
		}
	}
	return nil, ErrUnavailable
}

// Permissions are chosen locally, once, after comparing the two screens.
// Tasks is read-only. Control adds pause/resume proposals; Handoff separately
// permits proposing new paused tasks. Neither bypasses local review.
type Permissions struct {
	Tasks     bool `json:"tasks"`
	Control   bool `json:"control"`
	Clipboard bool `json:"clipboard"`
	Handoff   bool `json:"handoff"`
	Config    bool `json:"config"`
}

type Status struct {
	Active      bool        `json:"active"`
	ExpiresAt   int64       `json:"expiresAt"`
	Address     string      `json:"address,omitempty"`
	PairURL     string      `json:"pairURL,omitempty"`
	Peer        string      `json:"peer,omitempty"`
	Code        string      `json:"code,omitempty"`
	Approved    bool        `json:"approved"`
	Permissions Permissions `json:"permissions"`
	Pending     *Request    `json:"pending,omitempty"`
	HasText     bool        `json:"hasText"`
}

// Neither task names (possibly secret) nor actual task IDs go over the wire.
// ID is cleared for viewers and replaced with a fresh ticket for controllers.
type Summary struct {
	ID         string `json:"id,omitempty"`
	Number     int    `json:"number"`
	Status     string `json:"status"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Speed      int64  `json:"speed"`
}

type taskTicket struct {
	id     string
	number int
	action string
}

type Hooks struct {
	Tasks func() []Summary
	Apply func(Request) error
}

type Session struct {
	mu            sync.Mutex
	once          sync.Once
	prefix        netip.Prefix
	listener      net.Listener
	server        *http.Server
	expiry        time.Time
	timer         *time.Timer
	status        Status
	key, outbound string
	hooks         Hooks
	aliases       map[string]taskTicket
	numbers       map[string]int // visible local task ID -> session-only row number
	nextNumber    int
	result        string
	pendingUntil  time.Time
}

func listen(prefix netip.Prefix, hooks Hooks, ttl time.Duration) (*Session, error) {
	ln, err := net.Listen("tcp4", net.JoinHostPort(prefix.Addr().String(), "0"))
	if err != nil {
		return nil, ErrUnavailable
	}
	s := &Session{prefix: prefix, listener: netutil.LimitListener(ln, 8), expiry: time.Now().Add(ttl), hooks: hooks}
	address := ln.Addr().String()
	s.status = Status{Active: true, ExpiresAt: s.expiry.UnixMilli(), Address: address, PairURL: "http://" + address + "/#" + rand.Text()}
	s.server = &http.Server{
		Handler: http.HandlerFunc(s.handle), ErrorLog: log.New(io.Discard, "", 0),
		ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 8 * time.Second, WriteTimeout: 8 * time.Second,
		IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8 << 10,
	}
	s.mu.Lock()
	s.timer = time.AfterFunc(ttl, s.Close)
	s.mu.Unlock()
	go func() { _ = s.server.Serve(s.listener); s.Close() }()
	return s, nil
}

// Called under mu. Expire a waiting request independently of polling cadence.
func (s *Session) live() bool {
	now := time.Now()
	if s.status.Pending != nil && !now.Before(s.pendingUntil) {
		s.status.Pending, s.result = nil, "expired"
	}
	return s.status.Active && now.Before(s.expiry)
}

func (s *Session) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live() {
		return Status{}
	}
	st := s.status
	if st.Pending != nil {
		req := *st.Pending
		st.Pending = &req
	}
	st.HasText = s.outbound != ""
	return st
}

func (s *Session) Approve(code string, permissions Permissions) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live() || s.status.Approved || code == "" || code != s.status.Code ||
		permissions == (Permissions{}) || permissions.Control && !permissions.Tasks {
		return ErrUnavailable
	}
	s.status.Approved, s.status.Code, s.status.Permissions = true, "", permissions
	return nil
}

// Only explicitly typed/pasted text can be offered, one message at a time.
func (s *Session) Send(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live() || !s.status.Permissions.Clipboard || !validText(text) || s.outbound != "" {
		return ErrUnavailable
	}
	s.outbound = text
	return nil
}

// Claim the precise immutable request the user reviewed before calling desktop
// code. No waiting HTTP handler or reusable approval remains after a decision.
func (s *Session) Decide(id string, approve bool) error {
	s.mu.Lock()
	if !s.live() || !s.status.Approved || s.status.Pending == nil || s.status.Pending.ID != id {
		s.mu.Unlock()
		return ErrUnavailable
	}
	req := *s.status.Pending
	s.status.Pending, s.result = nil, "denied"
	if !approve {
		s.mu.Unlock()
		return nil
	}
	s.result = "applying"
	s.mu.Unlock()

	err := ErrUnavailable
	if s.hooks.Apply != nil {
		err = s.hooks.Apply(req)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.result = "failed"
		return ErrUnavailable
	}
	s.result = "done"
	return nil
}

func (s *Session) Close() {
	s.once.Do(func() {
		s.mu.Lock()
		s.timer.Stop()
		s.status, s.key, s.outbound = Status{}, "", ""
		s.aliases, s.numbers, s.nextNumber = nil, nil, 0
		s.mu.Unlock()
		_ = s.server.Close()
		_ = s.listener.Close()
	})
}
