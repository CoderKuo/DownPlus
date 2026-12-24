package lan

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
)

const identityService = "DownPlus:LAN:identity:v1"

var identityMu sync.Mutex

// Identity holds the device key pair. It is not a serializable public profile.
type Identity struct {
	cert tls.Certificate
}

type identityBundle struct {
	Certificate string `json:"certificate"`
	PrivateKey  string `json:"privateKey"`
}

// GenerateIdentity creates an in-memory identity without touching the OS keyring.
func GenerateIdentity() (*Identity, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	template := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "DownPlus LAN"},
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(10, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	return &Identity{cert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}}, nil
}

// LoadOrCreateIdentity uses only the OS keyring. Only a missing account permits
// creation; a locked keyring or corrupt bundle must not rotate an existing pin.
func LoadOrCreateIdentity(profilePath string) (*Identity, error) {
	identityMu.Lock()
	defer identityMu.Unlock()
	return loadIdentity(profilePath, keyring.Get, keyring.Set)
}

func loadIdentity(profilePath string, get func(string, string) (string, error), set func(string, string, string) error) (*Identity, error) {
	path, err := filepath.Abs(profilePath)
	if profilePath == "" || err != nil {
		return nil, errors.New("lan: invalid profile path")
	}
	account := sha256Hex([]byte(path))
	raw, err := get(identityService, account)
	if err == nil {
		return parseIdentity(raw)
	}
	if !errors.Is(err, keyring.ErrNotFound) {
		return nil, errors.New("lan: cannot read identity from OS keyring")
	}
	id, err := GenerateIdentity()
	if err != nil {
		return nil, err
	}
	key, err := x509.MarshalPKCS8PrivateKey(id.cert.PrivateKey)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(identityBundle{
		Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: id.cert.Certificate[0]})),
		PrivateKey:  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})),
	})
	if err != nil || set(identityService, account, string(data)) != nil {
		return nil, errors.New("lan: cannot store identity in OS keyring")
	}
	return id, nil
}

func parseIdentity(raw string) (*Identity, error) {
	invalid := errors.New("lan: invalid identity in OS keyring")
	var bundle identityBundle
	if json.Unmarshal([]byte(raw), &bundle) != nil {
		return nil, invalid
	}
	pair, err := tls.X509KeyPair([]byte(bundle.Certificate), []byte(bundle.PrivateKey))
	if err != nil || len(pair.Certificate) != 1 {
		return nil, invalid
	}
	key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, invalid
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) != nil ||
		time.Now().Before(leaf.NotBefore) || time.Now().After(leaf.NotAfter) {
		return nil, invalid
	}
	return &Identity{cert: pair}, nil
}
