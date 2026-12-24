package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"unicode"

	"downplus/internal/handoff"
	"downplus/internal/lan"
)

type lanState struct {
	mu            sync.Mutex
	dir           string
	closed        bool
	identity      *lan.Identity
	store         *lan.Store
	pairing       *lan.Pairing
	exchange      *lan.Exchange
	discovery     context.CancelFunc
	discoveryDone chan struct{}
}

var errLANUnavailable = errors.New("lan: unavailable")

// startLAN records the profile path only. Identity creation, database opening,
// and all networking are deferred until the user explicitly opens the feature.
func (s *TaskService) startLAN(dir string) (func(), error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errLANUnavailable
	}
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.dir != "" && l.dir != dir {
		return nil, errLANUnavailable
	}
	l.dir = dir
	return s.closeLAN, nil
}

func (l *lanState) ensureStore() error {
	if l.closed || l.dir == "" {
		return errLANUnavailable
	}
	if l.store != nil {
		return nil
	}
	store, err := lan.OpenStore(l.dir)
	if err != nil {
		return err
	}
	l.store = store
	return nil
}

func (l *lanState) ensurePairing() error {
	if err := l.ensureStore(); err != nil {
		return err
	}
	if l.pairing != nil {
		return nil
	}
	identity, err := lan.LoadOrCreateIdentity(l.dir)
	if err != nil {
		return err
	}
	pairing, err := lan.NewPairing(identity, l.store, localLANName())
	if err != nil {
		return err
	}
	l.identity, l.pairing = identity, pairing
	return nil
}

func localLANName() string {
	name, err := os.Hostname()
	if err != nil {
		name = "DownPlus PC"
	}
	var b strings.Builder
	for _, r := range name {
		if unicode.IsControl(r) || b.Len() >= 256 {
			continue
		}
		b.WriteRune(r)
	}
	name = strings.TrimSpace(b.String())
	if name == "" {
		return "DownPlus PC"
	}
	runes := []rune(name)
	if len(runes) > 128 {
		name = string(runes[:128])
	}
	return name
}

func (s *TaskService) LANNetworks() ([]handoff.Network, error) { return lan.Networks() }

func (s *TaskService) LANStart(networkID string) (lan.Invitation, error) {
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ensurePairing(); err != nil {
		return lan.Invitation{}, err
	}
	return l.pairing.Start(networkID)
}

func (s *TaskService) LANPair(networkID string, invitation lan.Invitation) error {
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ensurePairing(); err != nil {
		return err
	}
	return l.pairing.Pair(networkID, invitation)
}

func (s *TaskService) LANStatus() lan.PairStatus {
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pairing == nil {
		return lan.PairStatus{State: "idle"}
	}
	return l.pairing.Status()
}

func (s *TaskService) LANApprove(id, sas string) error {
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pairing == nil {
		return errLANUnavailable
	}
	return l.pairing.Approve(id, sas)
}

func (s *TaskService) LANReject(id string) error {
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pairing == nil {
		return errLANUnavailable
	}
	return l.pairing.Reject(id)
}

func (s *TaskService) LANStop() {
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopDiscovery()
	if l.pairing != nil {
		l.pairing.Stop()
	}
}

// A discovery operation owns its socket until its caller returns. Completion
// closes done without the desktop lock, so shutdown can cancel and join it.
func (l *lanState) beginDiscovery() (context.Context, func(), error) {
	if l.closed || l.dir == "" {
		return nil, nil, errLANUnavailable
	}
	l.stopDiscovery()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	l.discovery, l.discoveryDone = cancel, done
	return ctx, func() { cancel(); close(done) }, nil
}

func (l *lanState) stopDiscovery() {
	if l.discovery != nil {
		l.discovery()
		<-l.discoveryDone
		l.discovery, l.discoveryDone = nil, nil
	}
}

func (s *TaskService) LANAnnounce() error {
	l := &s.lan
	l.mu.Lock()
	p := l.pairing
	if p == nil || p.Status().State != "listening" {
		l.mu.Unlock()
		return errLANUnavailable
	}
	ctx, done, err := l.beginDiscovery()
	l.mu.Unlock()
	if err != nil {
		return err
	}
	defer done()
	return p.Announce(ctx)
}

func (s *TaskService) LANDiscover(networkID string) ([]lan.Candidate, error) {
	l := &s.lan
	l.mu.Lock()
	ctx, done, err := l.beginDiscovery()
	l.mu.Unlock()
	if err != nil {
		return nil, err
	}
	defer done()
	return lan.Discover(ctx, networkID)
}

func (s *TaskService) LANStopDiscovery() {
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopDiscovery()
}

func (s *TaskService) LANDevices() ([]lan.Device, error) {
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ensureStore(); err != nil {
		return nil, err
	}
	return l.store.List()
}

func (s *TaskService) LANSetGrants(fingerprint string, grants lan.Grants) error {
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ensureStore(); err != nil {
		return err
	}
	return l.store.SetGrants(fingerprint, grants)
}

func (s *TaskService) LANRevoke(fingerprint string) error {
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.ensureStore(); err != nil {
		return err
	}
	return l.store.Revoke(fingerprint)
}

func (s *TaskService) closeLAN() {
	l := &s.lan
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	l.closed = true
	l.stopDiscovery()
	if l.exchange != nil {
		l.exchange.Close()
		l.exchange = nil
	}
	if l.pairing != nil {
		l.pairing.Stop()
		l.pairing = nil
	}
	if l.store != nil {
		l.store.Close()
		l.store = nil
	}
	l.identity = nil
}
