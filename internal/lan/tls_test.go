package lan

import (
	"crypto/tls"
	"net"
	"strings"
	"testing"
	"time"
)

// Loopback TCP buffers simultaneous TLS alerts, unlike a synchronous net.Pipe.
func handshake(t *testing.T, client, server *tls.Config) (tls.ConnectionState, tls.ConnectionState, error) {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	deadline := time.Now().Add(5 * time.Second)
	listener.SetDeadline(deadline)
	a, err := net.DialTimeout("tcp4", listener.Addr().String(), time.Until(deadline))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	a.SetDeadline(deadline)
	b.SetDeadline(deadline)
	c, s := tls.Client(a, client), tls.Server(b, server)
	done := make(chan error, 1)
	go func() { done <- s.Handshake() }()
	if err := c.Handshake(); err != nil {
		a.Close()
		<-done
		return tls.ConnectionState{}, tls.ConnectionState{}, err
	}
	err = <-done
	return c.ConnectionState(), s.ConnectionState(), err
}

func TestTLSFingerprintAndSAS(t *testing.T) {
	client, server := newIdentity(t), newIdentity(t)
	cfg, err := client.ClientTLS(server.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	c, s, err := handshake(t, cfg, server.ServerTLS())
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != tls.VersionTLS13 || s.Version != tls.VersionTLS13 ||
		VerifyPeer(s, client.Fingerprint()) != nil || VerifyPeer(c, server.Fingerprint()) != nil ||
		VerifyPeer(s, server.Fingerprint()) == nil {
		t.Fatal("wrong version or peer verification")
	}
	code, err := client.SAS(c)
	if err != nil || len(code) != 6 || strings.Trim(code, "0123456789") != "" {
		t.Fatal("expected six decimal digits", err)
	}
	if other, err := server.SAS(s); err != nil || other != code {
		t.Fatal("SAS mismatch", err)
	}
}

func TestTLSRejectsSubstitutionAndDowngrade(t *testing.T) {
	client, server := newIdentity(t), newIdentity(t)
	for _, pin := range []string{"", "bad", strings.Repeat("z", 64)} {
		if cfg, err := client.ClientTLS(pin); err == nil || cfg != nil {
			t.Fatal("invalid pin accepted")
		}
	}
	cfg, err := client.ClientTLS(server.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := handshake(t, cfg, newIdentity(t).ServerTLS()); err == nil || !strings.Contains(err.Error(), "fingerprint mismatch") {
		t.Fatal("certificate substitution not rejected by pin", err)
	}
	if cfg.MinVersion != tls.VersionTLS13 || server.ServerTLS().MinVersion != tls.VersionTLS13 {
		t.Fatal("TLS downgrade possible")
	}
	older := cfg.Clone()
	older.MinVersion, older.MaxVersion = tls.VersionTLS12, tls.VersionTLS12
	if _, _, err := handshake(t, older, server.ServerTLS()); err == nil {
		t.Fatal("accepted TLS 1.2")
	}
}

func TestAnonymousTLSHasNoPeerOrSAS(t *testing.T) {
	client, server := newIdentity(t), newIdentity(t)
	cfg, err := client.ClientTLS(server.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	cfg.Certificates = nil
	_, s, err := handshake(t, cfg, server.ServerTLS())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PeerFingerprint(s); err == nil {
		t.Fatal("anonymous client had a fingerprint")
	}
	if _, err := server.SAS(s); err == nil {
		t.Fatal("anonymous peer received SAS")
	}
	if _, err := client.SAS(tls.ConnectionState{}); err == nil {
		t.Fatal("incomplete handshake received SAS")
	}
}
