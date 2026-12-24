// Package handoff runs a short-lived, explicitly bound phone transfer. There is
// no background listener, discovery, persistent state or access to task data.
package handoff

import (
	"crypto/rand"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"golang.org/x/net/netutil"
)

const lifetime = 10 * time.Minute

var errNetwork = errors.New("handoff: private interface unavailable")

type Network struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	prefix  netip.Prefix
}

func eligible(flags net.Flags, p netip.Prefix) bool {
	return flags&net.FlagUp != 0 && flags&net.FlagLoopback == 0 &&
		p.Addr().Is4() && p.Addr().IsPrivate() && p.Bits() > 0 && p.Bits() < 32
}

// Networks reads only OS interface metadata. No probes, DNS or broadcasts.
func Networks() ([]Network, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, errNetwork
	}
	list := []Network{}
	for _, iface := range interfaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			p, err := netip.ParsePrefix(addr.String())
			if err == nil && eligible(iface.Flags, p) {
				list = append(list, Network{
					ID:   strconv.Itoa(iface.Index) + ":" + p.String(),
					Name: iface.Name, Address: p.Addr().String(), prefix: p,
				})
			}
		}
	}
	return list, nil
}

// Status is for the local desktop only. The phone receives neither a folder
// path nor the QR secret in any HTTP response.
type Status struct {
	Active    bool   `json:"active"`
	ExpiresAt int64  `json:"expiresAt"`
	Address   string `json:"address"`
	PairURL   string `json:"pairURL,omitempty"`
	Peer      string `json:"peer,omitempty"`
	File      string `json:"file,omitempty"`
	Size      int64  `json:"size"`
	Directory string `json:"directory,omitempty"`
	Sending   bool   `json:"sending"`
	Receiving bool   `json:"receiving"`
	Sent      bool   `json:"sent"`
	Received  string `json:"received,omitempty"`
}

type Session struct {
	server   *http.Server
	listener net.Listener
	prefix   netip.Prefix
	expires  time.Time
	timer    *time.Timer
	files    handles
	file     *Selection

	once    sync.Once
	mu      sync.Mutex
	status  Status
	key     string
	pending sync.WaitGroup
}

// Start rechecks that the selected interface, address and subnet still exist.
// It never accepts a caller-supplied bind address or port.
func Start(networkID string, file, folder *Selection) (*Session, error) {
	list, err := Networks()
	if err != nil {
		return nil, err
	}
	for _, nic := range list {
		if nic.ID == networkID {
			return listen(nic.prefix, file, folder, lifetime)
		}
	}
	return nil, errNetwork
}

func listen(prefix netip.Prefix, file, folder *Selection, ttl time.Duration) (*Session, error) {
	s := &Session{prefix: prefix, file: file}
	if err := s.files.open(file, folder); err != nil {
		s.files.close()
		return nil, err
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(prefix.Addr().String(), "0"))
	if err != nil {
		s.files.close()
		return nil, errNetwork
	}
	s.listener = netutil.LimitListener(ln, 12)
	s.server = &http.Server{
		Handler: http.HandlerFunc(s.handle), ErrorLog: log.New(io.Discard, "", 0),
		ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 15 * time.Second,
		ReadTimeout: ttl, WriteTimeout: ttl, MaxHeaderBytes: 8 << 10,
	}
	s.expires = time.Now().Add(ttl)
	address := ln.Addr().String()
	s.status = Status{Active: true, ExpiresAt: s.expires.UnixMilli(), Address: address,
		PairURL: "http://" + address + "/#" + rand.Text()}
	if file != nil {
		s.status.File, s.status.Size = file.Label, file.Size
	}
	if folder != nil {
		s.status.Directory = folder.Label
	}
	s.mu.Lock()
	s.timer = time.AfterFunc(ttl, s.Close)
	s.mu.Unlock()
	go func() {
		_ = s.server.Serve(s.listener)
		s.Close()
	}()
	return s, nil
}

// live is checked under mu, including just before a file is published.
func (s *Session) live() bool {
	return s.status.Active && time.Now().Before(s.expires)
}

func (s *Session) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live() {
		return Status{}
	}
	return s.status
}

// Close interrupts open transfers. Wait for partial file cleanup before closing
// the pinned directory handle, even if the user stops during an upload.
func (s *Session) Close() {
	s.once.Do(func() {
		s.mu.Lock()
		s.status, s.key = Status{}, ""
		s.timer.Stop()
		s.mu.Unlock()
		s.server.Close()
		s.listener.Close() // also covers stop before Serve registered the listener
		s.pending.Wait()
		s.files.close()
	})
}
