package lan

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"downplus/internal/handoff"
)

func loopLink() pairLink {
	ip := netip.MustParseAddr("127.0.0.1")
	return pairLink{"loopback", ip, func(remote string) (netip.AddrPort, error) {
		ap, err := netip.ParseAddrPort(remote)
		if err != nil || ap.Addr() != ip || ap.Port() == 0 {
			return netip.AddrPort{}, errPairing
		}
		return ap, nil
	}}
}

func testPairing(t *testing.T, name string) *Pairing {
	t.Helper()
	p, err := NewPairing(newIdentity(t), testStore(t, t.TempDir()), name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	return p
}

func invite(t *testing.T, server *Pairing) Invitation {
	t.Helper()
	inv, err := server.start(loopLink(), 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func waitState(t *testing.T, p *Pairing, want string) PairStatus {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		st := p.Status()
		if st.State == want {
			return st
		}
		if time.Now().After(deadline) || st.State == "failed" || st.State == "expired" || st.State == "rejected" {
			t.Fatalf("%s: state %q; want %q", p.name, st.State, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func pending(t *testing.T, s, c *Pairing) (Invitation, PairStatus, PairStatus) {
	t.Helper()
	inv := invite(t, s)
	if err := c.pair(loopLink(), inv, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	ss, cs := waitState(t, s, "pending"), waitState(t, c, "pending")
	if len(ss.SAS) != 6 || ss.SAS != cs.SAS || ss.Fingerprint != c.id.Fingerprint() || cs.Fingerprint != s.id.Fingerprint() || ss.Name != c.name || cs.Name != s.name {
		t.Fatal("inconsistent SAS or metadata")
	}
	return inv, ss, cs
}

func emptyStores(t *testing.T, ps ...*Pairing) {
	t.Helper()
	for _, p := range ps {
		if list, err := p.store.List(); err != nil || len(list) != 0 {
			t.Fatalf("%s: unexpected trust %v, %v", p.name, list, err)
		}
	}
}

func closed(t *testing.T, addr string) {
	t.Helper()
	if conn, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
		conn.Close()
		t.Fatal("listener still reachable")
	}
}

func TestPairSuccessAndAuthorization(t *testing.T) {
	s, c := testPairing(t, "桌面"), testPairing(t, "笔记本")
	if s.Status().State != "idle" {
		t.Fatal("listener started by constructor")
	}
	inv, ss, cs := pending(t, s, c)
	for _, st := range []PairStatus{ss, cs} {
		data, _ := json.Marshal(st)
		if strings.Contains(string(data), inv.Token) || strings.Contains(string(data), "privateKey") {
			t.Fatal("secret exposed in status")
		}
	}
	if err := s.Approve("stale", cs.SAS); err == nil {
		t.Fatal("stale approval")
	}
	if err := c.Approve(cs.ID, ss.SAS); err != nil {
		t.Fatal(err)
	}
	emptyStores(t, s, c)
	if err := s.Approve(ss.ID, cs.SAS); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*Pairing{s, c} {
		waitState(t, p, "paired")
	}
	closed(t, inv.Address)
	for local, peer := range map[*Pairing]*Pairing{s: c, c: s} {
		d, err := local.store.Lookup(peer.id.Fingerprint())
		if err != nil || d.Name != peer.name || d.Grants != (Grants{}) {
			t.Fatal("bad persisted trust", d, err)
		}
	}
	cfg, _ := c.id.ClientTLS(s.id.Fingerprint())
	_, csTLS, err := handshake(t, cfg, s.id.ServerTLS())
	if err != nil {
		t.Fatal(err)
	}
	pin := c.id.Fingerprint()
	need := Grants{Text: true}
	if s.store.Authorized(csTLS, need) {
		t.Fatal("pairing granted access")
	}
	if err := s.store.SetGrants(pin, need); err != nil {
		t.Fatal(err)
	}
	if !s.store.Authorized(csTLS, need) || s.store.Authorized(csTLS, Grants{}) || s.store.Authorized(csTLS, Grants{Text: true, Sync: true}) {
		t.Fatal("grant scope")
	}
	other, _ := newIdentity(t).ClientTLS(s.id.Fingerprint())
	_, untrusted, err := handshake(t, other, s.id.ServerTLS())
	if err != nil || s.store.Authorized(untrusted, need) {
		t.Fatal("certificate substitution", err)
	}
	if err := s.store.Revoke(pin); err != nil {
		t.Fatal(err)
	}
	if s.store.Authorized(csTLS, need) || s.store.SetGrants(pin, need) == nil {
		t.Fatal("stale authorization after revoke")
	}
}

func TestPairDenied(t *testing.T) {
	for _, side := range []string{"server", "client"} {
		for _, action := range []string{"reject", "wrong-code", "stop", "revoke"} {
			t.Run(side+"/"+action, func(t *testing.T) {
				s, c := testPairing(t, "a"), testPairing(t, "b")
				inv, ss, cs := pending(t, s, c)
				local, remote, st, other := s, c, ss, cs
				if side == "client" {
					local, remote, st, other = c, s, cs, ss
				}
				if err := remote.Approve(other.ID, st.SAS); err != nil {
					t.Fatal(err)
				}
				switch action {
				case "reject":
					if err := local.Reject(st.ID); err != nil {
						t.Fatal(err)
					}
				case "wrong-code":
					wrong := "000000"
					if wrong == st.SAS {
						wrong = "000001"
					}
					if local.Approve(st.ID, wrong) == nil {
						t.Fatal("accepted wrong code")
					}
				case "stop":
					local.Stop()
				case "revoke":
					if err := local.store.Revoke(st.Fingerprint); err != nil {
						t.Fatal(err)
					}
				}
				waitState(t, remote, "failed")
				if local.Approve(st.ID, other.SAS) == nil {
					t.Fatal("accepted stale decision")
				}
				closed(t, inv.Address)
				emptyStores(t, s, c)
			})
		}
	}
}

func TestPairStoreFailureRollsBack(t *testing.T) {
	for _, side := range []string{"server", "client"} {
		t.Run(side, func(t *testing.T) {
			s, c := testPairing(t, "a"), testPairing(t, "b")
			_, ss, cs := pending(t, s, c)
			broken := s
			if side == "client" {
				broken = c
			}
			if _, err := broken.store.db.Exec(`CREATE TRIGGER deny_trust BEFORE INSERT ON trusted_devices BEGIN SELECT RAISE(ABORT, 'denied'); END`); err != nil {
				t.Fatal(err)
			}
			if err := s.Approve(ss.ID, cs.SAS); err != nil {
				t.Fatal(err)
			}
			if err := c.Approve(cs.ID, ss.SAS); err != nil {
				t.Fatal(err)
			}
			waitState(t, s, "failed")
			waitState(t, c, "failed")
			emptyStores(t, s, c)
		})
	}
}

func TestPairReplayAndIncorrectPin(t *testing.T) {
	s, c := testPairing(t, "a"), testPairing(t, "b")
	inv := invite(t, s)
	for _, kind := range []string{"pin", "token"} {
		bad := inv
		if kind == "pin" {
			bad.Fingerprint = newIdentity(t).Fingerprint()
		} else {
			bad.Token = newIdentity(t).Fingerprint()
		}
		if err := c.pair(loopLink(), bad, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		waitState(t, c, "failed")
		waitState(t, s, "listening")
	}
	if err := c.pair(loopLink(), inv, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	st := waitState(t, s, "pending")
	waitState(t, c, "pending")
	replay := testPairing(t, "replay")
	if err := replay.pair(loopLink(), inv, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	waitState(t, replay, "failed")
	if s.Status() != st {
		t.Fatal("replay changed pending identity")
	}
	s.Stop()
	waitState(t, c, "failed")
	next := invite(t, s)
	if next.Token == inv.Token {
		t.Fatal("token reused")
	}
	inv.Address = next.Address
	if err := c.pair(loopLink(), inv, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	waitState(t, c, "failed")
	waitState(t, s, "listening")
	emptyStores(t, s, c, replay)
}

func TestPairStopAndExpiry(t *testing.T) {
	s, c := testPairing(t, "a"), testPairing(t, "b")
	for _, id := range []string{"", "0.0.0.0", "127.0.0.1", "1:127.0.0.1/8"} {
		if _, err := s.Start(id); err == nil {
			t.Fatal("accepted arbitrary bind")
		}
	}
	inv := invite(t, s)
	slow, err := net.DialTimeout("tcp4", inv.Address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	s.Stop()
	s.Stop()
	closed(t, inv.Address)
	slow.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := slow.Read(make([]byte, 1)); err == nil {
		t.Fatal("handshake not stopped")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("stalled socket still open")
	}
	if s.Status() != (PairStatus{State: "idle"}) {
		t.Fatal("stale state")
	}
	inv, err = s.start(loopLink(), 500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.pair(loopLink(), inv, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	waitState(t, c, "pending")
	st := waitState(t, s, "pending")
	waitState(t, s, "expired")
	waitState(t, c, "failed")
	if s.Approve(st.ID, st.SAS) == nil {
		t.Fatal("expired approval")
	}
	closed(t, inv.Address)
	emptyStores(t, s, c)
}

func TestPairHTTPGuards(t *testing.T) {
	s, c := testPairing(t, "a"), testPairing(t, "b")
	inv := invite(t, s)
	for _, kind := range []string{"anonymous", "host", "origin", "empty-origin", "oversize", "extra", "restricted"} {
		t.Run(kind, func(t *testing.T) {
			cfg, _ := c.id.ClientTLS(inv.Fingerprint)
			if kind == "anonymous" {
				cfg.Certificates = nil
			}
			conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp4", inv.Address, cfg)
			if err != nil {
				if kind == "anonymous" {
					return
				}
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(2 * time.Second))
			body, _ := json.Marshal(hello{inv.Token, c.name})
			host, path, extra := inv.Address, pairPath, ""
			switch kind {
			case "host":
				host = "example.org"
			case "origin":
				extra = "Origin: https://example.org\r\n"
			case "empty-origin":
				extra = "Origin:\r\n"
			case "oversize":
				body = append(body, make([]byte, maxBody)...)
			case "extra":
				body = append(body[:len(body)-1], []byte(`,"grants":{"text":true}}`)...)
			case "restricted":
				path = "/v1/library"
			}
			_, err = fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\n%sContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", path, host, extra, len(body), body)
			if err != nil && kind != "anonymous" {
				t.Fatal(err)
			}
			if _, err := http.ReadResponse(bufio.NewReader(conn), nil); err == nil {
				t.Fatal("accepted denied HTTP request")
			} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("socket not closed")
			}
			waitState(t, s, "listening")
		})
	}
	emptyStores(t, s, c)
}

func TestPairRejectsCrossSubnet(t *testing.T) {
	// Map a real loopback source into a different private /24 for policy
	// validation. Neither host actually sends any packets to that address.
	s, c := testPairing(t, "a"), testPairing(t, "b")
	link := loopLink()
	link.validate = func(remote string) (netip.AddrPort, error) {
		nic := handoff.Network{ID: "7:192.168.1.4/24", Address: "192.168.1.4"}
		return validateTarget([]handoff.Network{nic}, nic.ID, strings.Replace(remote, "127.0.0.1", "192.168.2.1", 1))
	}
	inv, err := s.start(link, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if c.pair(link, inv, 10*time.Second) == nil {
		t.Fatal("outgoing cross-subnet accepted")
	}
	if err := c.pair(loopLink(), inv, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	waitState(t, c, "failed")
	waitState(t, s, "listening")
	emptyStores(t, s, c)
}
