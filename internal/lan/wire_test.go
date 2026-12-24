package lan

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/handoff"
)

func wirePeers(t *testing.T) (*Pairing, *Pairing) {
	t.Helper()
	a, b := testPairing(t, "a"), testPairing(t, "b")
	for local, remote := range map[*Pairing]*Pairing{a: b, b: a} {
		if err := local.store.Save(Device{Fingerprint: remote.id.Fingerprint(), Name: remote.name, PairedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	return a, b
}

func wireEcho(_ context.Context, req wireRequest) (wireRequest, error) { return req, nil }

func wireListen(t *testing.T, ctx context.Context, a, b *Pairing, link pairLink, h wireHandler) *wire {
	t.Helper()
	s, err := listenWire(ctx, link, a.id, a.store, b.id.Fingerprint(), h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if s.Peer() != "" || s.Address() == "" {
		t.Fatal("invalid initial state")
	}
	return s
}

func wireDial(t *testing.T, a, b *Pairing, s *wire, h wireHandler) *wire {
	t.Helper()
	c, err := dialWire(t.Context(), loopLink(), b.id, b.store, a.id.Fingerprint(), s.Address(), h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if c.Peer() != s.Address() || c.Address() != s.Peer() || c.Address() == c.Peer() || s.Peer() == "" {
		t.Fatal("missing peer address after handshake")
	}
	return c
}

func wireWait(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for wire event")
	}
}

func TestWireDuplex(t *testing.T) {
	a, b := wirePeers(t)
	var s *wire
	ready := make(chan struct{})
	s = wireListen(t, t.Context(), a, b, loopLink(), func(ctx context.Context, r wireRequest) (wireRequest, error) {
		<-ready
		switch r.Op {
		case "reverse":
			if s.Peer() == "" {
				t.Error("peer missing in handler")
			}
			r.Op = "nested"
			return s.Call(ctx, r)
		case "fail":
			return r, errors.New("local detail")
		}
		return r, nil
	})
	close(ready)
	c := wireDial(t, a, b, s, wireEcho)
	ctx := t.Context()
	if r, err := c.Call(ctx, wireRequest{Op: "fail", Block: []byte{42}}); err != errWire || r.Op != "" || len(r.Block) != 0 {
		t.Fatal("exposed failed handler result", r, err)
	}
	block := bytes.Repeat([]byte{0, 255}, wireMaxBlock/2)
	if r, err := c.Call(ctx, wireRequest{Op: "reverse", Block: block}); err != nil || r.Op != "nested" || !bytes.Equal(r.Block, block) {
		t.Fatal("nested call or binary block failed", err)
	}
	var wg sync.WaitGroup
	for _, w := range []*wire{c, s} {
		for i := range wireMaxCalls {
			wg.Go(func() {
				for j := range 3 {
					payload := fmt.Sprintf(`{"caller":%d,"round":%d}`, i, j)
					r, err := w.Call(ctx, wireRequest{Op: "echo", Data: []byte(payload), Block: []byte{byte(i)}})
					if err != nil || string(r.Data) != payload || !bytes.Equal(r.Block, []byte{byte(i)}) {
						t.Errorf("mismatched response to %s: %v, %v", payload, r, err)
						return
					}
				}
			})
		}
	}
	wg.Wait()
}

func TestWirePinsAndAdmission(t *testing.T) {
	a, b := wirePeers(t)
	ctx := t.Context()
	other := newIdentity(t)
	if w, err := listenWire(ctx, loopLink(), a.id, a.store, other.Fingerprint(), wireEcho); err == nil {
		w.Close()
		t.Fatal("unpaired peer admitted")
	}
	if err := a.store.Save(Device{Fingerprint: a.id.Fingerprint(), Name: "self", PairedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if w, err := listenWire(ctx, loopLink(), a.id, a.store, a.id.Fingerprint(), wireEcho); err == nil {
		w.Close()
		t.Fatal("self pin admitted")
	}
	s := wireListen(t, ctx, a, b, loopLink(), wireEcho)
	if err := b.store.Save(Device{Fingerprint: other.Fingerprint(), Name: "other", PairedAt: 1}); err != nil {
		t.Fatal(err)
	}
	for id, pin := range map[*Identity]string{b.id: other.Fingerprint(), other: a.id.Fingerprint()} {
		if w, err := dialWire(ctx, loopLink(), id, b.store, pin, s.Address(), wireEcho); err == nil {
			w.Close()
			t.Fatal("wrong peer certificate accepted")
		}
	}
	for _, missingALPN := range []bool{true, false} {
		cfg, _ := b.id.ClientTLS(a.id.Fingerprint())
		if !missingALPN {
			cfg.NextProtos, cfg.Certificates = []string{wireProtocol}, nil
		}
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp4", s.Address(), cfg)
		if err == nil {
			conn.SetReadDeadline(time.Now().Add(time.Second))
			var ack [1]byte
			_, err := conn.Read(ack[:])
			conn.NetConn().Close()
			if err == nil {
				t.Fatal("admitted missing ALPN or missing certificate")
			}
		}
	}
	if s.Peer() != "" {
		t.Fatal("invalid handshake claimed listener")
	}
	c := wireDial(t, a, b, s, wireEcho)
	c.Close()
	wireWait(t, s.Done())
	if s.Peer() != "" || c.Peer() != "" {
		t.Fatal("peer remains after close")
	}
	closed(t, s.Address())
}

func TestWireNetwork(t *testing.T) {
	a, b := wirePeers(t)
	link := loopLink()
	nic := handoff.Network{ID: "2:192.168.1.42/24", Address: "192.168.1.42"}
	link.validate = func(addr string) (netip.AddrPort, error) {
		return validateTarget([]handoff.Network{nic}, nic.ID, addr)
	}
	for _, addr := range []string{"192.168.2.1:2222", "example.org:2222", "8.8.8.8:2222"} {
		if c, err := dialWire(t.Context(), link, a.id, a.store, b.id.Fingerprint(), addr, wireEcho); err == nil {
			c.Close()
			t.Fatalf("accepted %q", addr)
		}
	}
	var offline atomic.Bool
	link.validate = func(addr string) (netip.AddrPort, error) {
		if offline.Load() {
			return netip.AddrPort{}, errWire
		}
		return loopLink().validate(addr)
	}
	s := wireListen(t, t.Context(), a, b, link, wireEcho)
	c := wireDial(t, a, b, s, wireEcho)
	offline.Store(true)
	if _, err := s.Call(t.Context(), wireRequest{Op: "echo"}); err == nil {
		t.Fatal("continued using removed network")
	}
	wireWait(t, c.Done())
}

func TestWireRevocation(t *testing.T) {
	for _, phase := range []string{"request", "reply", "repaired"} {
		t.Run(phase, func(t *testing.T) {
			a, b := wirePeers(t)
			pin := b.id.Fingerprint()
			s := wireListen(t, t.Context(), a, b, loopLink(), func(_ context.Context, r wireRequest) (wireRequest, error) {
				if phase != "reply" {
					t.Error("dispatched to revoked handler")
				}
				if err := a.store.Revoke(pin); err != nil {
					t.Error(err)
				}
				return r, nil
			})
			c := wireDial(t, a, b, s, wireEcho)
			if phase != "reply" {
				if err := a.store.Revoke(pin); err != nil {
					t.Fatal(err)
				}
			}
			if phase == "repaired" {
				if err := a.store.Save(Device{Fingerprint: pin, Name: "b", PairedAt: 2}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := c.Call(t.Context(), wireRequest{Op: "echo"}); err == nil {
				t.Fatal("revocation ignored")
			}
			wireWait(t, s.Done())
			wireWait(t, c.Done())
		})
	}
}

func TestWireShutdown(t *testing.T) {
	a, b := wirePeers(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := wireListen(t, ctx, a, b, loopLink(), wireEcho)
	raw, err := net.DialTimeout("tcp4", s.Address(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	cancel()
	wireWait(t, s.Done())
	stopped := make(chan struct{})
	go func() { s.Close(); close(stopped) }()
	wireWait(t, stopped)
	closed(t, s.Address())
}

func TestWireCallLimitAndClose(t *testing.T) {
	a, b := wirePeers(t)
	started := make(chan struct{}, wireMaxCalls)
	var finished atomic.Int32
	s := wireListen(t, t.Context(), a, b, loopLink(), func(ctx context.Context, _ wireRequest) (wireRequest, error) {
		defer finished.Add(1)
		started <- struct{}{}
		<-ctx.Done()
		return wireRequest{}, ctx.Err()
	})
	c := wireDial(t, a, b, s, wireEcho)
	var wg sync.WaitGroup
	for range wireMaxCalls {
		wg.Go(func() {
			if _, err := c.Call(t.Context(), wireRequest{Op: "wait"}); err == nil {
				t.Error("interrupted request succeeded")
			}
		})
	}
	for range wireMaxCalls {
		wireWait(t, started)
	}
	if _, err := c.Call(t.Context(), wireRequest{Op: "extra"}); err == nil {
		t.Fatal("extra request accepted")
	}
	s.Close()
	if finished.Load() != wireMaxCalls {
		t.Fatal("Close returned before handler exit")
	}
	wireWait(t, c.Done())
	wg.Wait()
}

func TestWireCallTimeout(t *testing.T) {
	a, b := wirePeers(t)
	started := make(chan struct{})
	s := wireListen(t, t.Context(), a, b, loopLink(), func(ctx context.Context, _ wireRequest) (wireRequest, error) {
		close(started)
		<-ctx.Done()
		return wireRequest{}, ctx.Err()
	})
	c := wireDial(t, a, b, s, wireEcho)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err := c.Call(ctx, wireRequest{Op: "wait"})
	if err == nil || ctx.Err() != context.DeadlineExceeded {
		t.Fatal("call did not time out", err)
	}
	wireWait(t, started)
	wireWait(t, c.Done())
	wireWait(t, s.Done())
}

func TestWireFrameLimits(t *testing.T) {
	a, b := wirePeers(t)
	s := wireListen(t, t.Context(), a, b, loopLink(), wireEcho)
	c := wireDial(t, a, b, s, wireEcho)
	for _, req := range []wireRequest{
		{Op: "large", Block: make([]byte, wireMaxBlock+1)},
		{Op: "large", Data: bytes.Repeat([]byte{'1'}, wireMaxJSON+1)},
		{Op: "invalid", Data: []byte("{")},
	} {
		if _, err := c.Call(t.Context(), req); err == nil {
			t.Fatal("invalid local frame sent")
		}
	}
	if _, err := c.Call(t.Context(), wireRequest{Op: "ok"}); err != nil {
		t.Fatal("local rejection damaged connection", err)
	}
	for _, frame := range []string{"", `{"id":1,"size":1048577,"op":"get"}`, `{"id":1,"id":2,"op":"get"}`} {
		r, w := net.Pipe()
		data := binary.BigEndian.AppendUint32(nil, uint32(len(frame)))
		if frame == "" {
			binary.BigEndian.PutUint32(data, wireMaxJSON+1)
		}
		go func() {
			defer w.Close()
			w.Write(append(data, frame...))
		}()
		_, ok := readWireFrame(r)
		r.Close()
		if ok {
			t.Fatal("invalid inbound frame accepted")
		}
	}
}
