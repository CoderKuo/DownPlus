package lan

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestDecodeAnnouncementFiltering(t *testing.T) {
	good := discoveryMessage{Version: 1, Address: "192.168.1.20:4567", Fingerprint: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	data, err := json.Marshal(good)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := decodeAnnouncement(data)
	if !ok || got.Address != good.Address || got.Fingerprint != good.Fingerprint {
		t.Fatalf("valid announcement rejected: %#v, %v", got, ok)
	}
	for name, raw := range map[string][]byte{
		"wrong version":       []byte(`{"version":2,"address":"192.168.1.20:4567","fingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}`),
		"extra secret":        []byte(`{"version":1,"address":"192.168.1.20:4567","fingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","token":"secret"}`),
		"invalid fingerprint": []byte(`{"version":1,"address":"192.168.1.20:4567","fingerprint":"not-a-pin"}`),
		"invalid address":     []byte(`{"version":1,"address":"host.local:4567","fingerprint":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}`),
	} {
		t.Run(name, func(t *testing.T) {
			if _, ok := decodeAnnouncement(raw); ok {
				t.Fatal("invalid announcement accepted")
			}
		})
	}
}

func TestReceiveAnnouncementsInjectAndFilter(t *testing.T) {
	receiver, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	sender, err := net.DialUDP("udp4", nil, receiver.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	valid := discoveryMessage{Version: 1, Address: "127.0.0.1:4567", Fingerprint: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	good, _ := json.Marshal(valid)
	badSource, _ := json.Marshal(discoveryMessage{Version: 1, Address: "127.0.0.2:4567", Fingerprint: valid.Fingerprint})
	badPin, _ := json.Marshal(discoveryMessage{Version: 1, Address: valid.Address, Fingerprint: "bad"})
	for _, payload := range [][]byte{good, good, badSource, badPin, []byte(`{}`)} {
		if _, err := sender.Write(payload); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	validate := func(target string) (netip.AddrPort, error) {
		ap, err := netip.ParseAddrPort(target)
		if err != nil || ap.Addr() != netip.MustParseAddr("127.0.0.1") {
			return netip.AddrPort{}, errPairing
		}
		return ap, nil
	}
	got, err := receiveWithValidator(ctx, receiver, 100*time.Millisecond, time.Now, validate)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Address != valid.Address {
		t.Fatalf("unexpected discovery results: %#v", got)
	}
}

func TestReceiveAnnouncementsWindowAndCancel(t *testing.T) {
	makeReceiver := func() *net.UDPConn {
		t.Helper()
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	validate := func(target string) (netip.AddrPort, error) { return netip.ParseAddrPort(target) }

	t.Run("expires", func(t *testing.T) {
		conn := makeReceiver()
		defer conn.Close()
		start := time.Now()
		got, err := receiveWithValidator(context.Background(), conn, 25*time.Millisecond, time.Now, validate)
		if err != nil || len(got) != 0 || time.Since(start) < 20*time.Millisecond {
			t.Fatalf("window did not expire cleanly: %v, %v", got, err)
		}
	})
	t.Run("cancel closes receiver", func(t *testing.T) {
		conn := makeReceiver()
		defer conn.Close()
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(20*time.Millisecond, cancel)
		start := time.Now()
		_, err := receiveWithValidator(ctx, conn, 5*time.Second, time.Now, validate)
		if err != context.Canceled || time.Since(start) > time.Second {
			t.Fatalf("cancellation was not immediate: err=%v elapsed=%v", err, time.Since(start))
		}
	})
}

func TestAnnounceDoesNothingWhenNotListening(t *testing.T) {
	p := testPairing(t, "local")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := p.Announce(ctx); err != nil {
		t.Fatal(err)
	}
	if p.Status().State != "idle" {
		t.Fatal("announcement changed pairing state")
	}
}
