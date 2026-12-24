package lan

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validFingerprint(pin string) bool {
	if len(pin) != sha256.Size*2 || pin != strings.ToLower(pin) {
		return false
	}
	_, err := hex.DecodeString(pin)
	return err == nil
}

// Fingerprint is lowercase hex SHA-256 over the DER leaf certificate.
func (id *Identity) Fingerprint() string { return sha256Hex(id.cert.Certificate[0]) }

// ServerTLS requests a certificate but grants no permissions. The application
// must verify the peer and check its current grants before serving trusted data.
func (id *Identity) ServerTLS() *tls.Config {
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{id.cert},
		ClientAuth:             tls.RequestClientCert,
		SessionTicketsDisabled: true,
	}
}

// ClientTLS replaces Web PKI verification with an exact certificate pin.
func (id *Identity) ClientTLS(expected string) (*tls.Config, error) {
	if !validFingerprint(expected) {
		return nil, errors.New("lan: invalid server fingerprint")
	}
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{id.cert},
		InsecureSkipVerify: true, // Self-signed peer; VerifyConnection is mandatory.
		VerifyConnection:   func(cs tls.ConnectionState) error { return VerifyPeer(cs, expected) },
	}, nil
}

// PeerFingerprint identifies the peer, not its trust level. It also works in
// VerifyConnection, before HandshakeComplete is set.
func PeerFingerprint(cs tls.ConnectionState) (string, error) {
	if cs.Version < tls.VersionTLS13 || len(cs.PeerCertificates) == 0 ||
		cs.PeerCertificates[0] == nil || len(cs.PeerCertificates[0].Raw) == 0 {
		return "", errors.New("lan: missing TLS 1.3 peer certificate")
	}
	return sha256Hex(cs.PeerCertificates[0].Raw), nil
}

// VerifyPeer checks the peer's leaf against a previously obtained pin.
func VerifyPeer(cs tls.ConnectionState, expected string) error {
	actual, err := PeerFingerprint(cs)
	if err != nil {
		return err
	}
	if actual != expected {
		return errors.New("lan: peer certificate fingerprint mismatch")
	}
	return nil
}

// SAS derives six digits for manual comparison on a completed, mutually
// certificated TLS connection. The code is not a reusable credential.
func (id *Identity) SAS(cs tls.ConnectionState) (string, error) {
	if !cs.HandshakeComplete {
		return "", errors.New("lan: TLS handshake incomplete")
	}
	peer, err := PeerFingerprint(cs)
	if err != nil {
		return "", err
	}
	local := id.Fingerprint()
	if peer < local {
		peer, local = local, peer
	}
	// Fixed-width hex pins make this exporter context unambiguous in both roles.
	material, err := cs.ExportKeyingMaterial("EXPORTER-DownPlus-LAN-SAS-v1", []byte(local+peer), 8)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", binary.BigEndian.Uint64(material)%1000000), nil
}
