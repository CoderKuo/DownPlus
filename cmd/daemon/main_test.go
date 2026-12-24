package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downplus/internal/control/protocol"
)

func TestSafeOptions(t *testing.T) {
	root := t.TempDir()
	base := []string{"-data-dir", filepath.Join(root, "db"), "-downloads", filepath.Join(root, "files")}
	o, err := parse(base, io.Discard)
	if err != nil || o.origin != protocol.DefaultServer || o.remote || o.browser != "" || o.shares {
		t.Fatal("unexpected defaults", err)
	}
	if enabled, err := parse(append(base, "-shares"), io.Discard); err != nil || !enabled.shares {
		t.Fatal("explicit share opt-in failed", err)
	}
	token, browser, err := prepare(&o)
	if err != nil || !protocol.ValidToken(token) || browser != "" {
		t.Fatal("default access not protected", err)
	}
	for _, opts := range [][]string{{"-listen", ":17890"}, {"-listen", "0.0.0.0:17890"}, {"-listen", "127.0.0.1:0"}, {"-origin", "http://example.org"}, {"-remote"}, {"-listen", "127.0.0.1:1111", "-browser-token-file", "key"}, {"-remote", "-origin", "http://127.0.0.1:17890", "-token-file", "key", "-tls-key", "file", "-tls-cert", "file"}} {
		if _, err := parse(append(base, opts...), io.Discard); err == nil {
			t.Fatal("unsafe options accepted", opts)
		}
	}
	o.browser = filepath.Join(o.downloads, "browser.token")
	if _, _, err := prepare(&o); err == nil {
		t.Fatal("secrets allowed in downloads")
	}
	o.browser = filepath.Join(o.data, "browser.token")
	again, browser, err := prepare(&o)
	if err != nil || token != again || token == browser || !protocol.ValidToken(browser) {
		t.Fatal("token isolation", err)
	}
	o.downloads = o.data
	if _, _, err := prepare(&o); err == nil {
		t.Fatal("shared directory accepted")
	}
}

func makeTLS(t *testing.T, root string) (*x509.CertPool, string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := filepath.Join(root, "tls.crt"), filepath.Join(root, "tls.key")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certPath, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: private}), 0600); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		t.Fatal("certificate invalid")
	}
	return pool, certPath, keyPath
}

func TestRemoteTLSAndShutdown(t *testing.T) {
	root := t.TempDir()
	pool, cert, key := makeTLS(t, root)
	file := filepath.Join(root, "access.token")
	token, err := protocol.LoadToken(file, true)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	origin := "https://" + addr
	o, err := parse([]string{"-remote", "-listen", addr, "-origin", origin, "-data-dir", filepath.Join(root, "db"), "-downloads", filepath.Join(root, "files"), "-token-file", file, "-tls-cert", cert, "-tls-key", key}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- serve(ctx, o, out) }()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, ForceAttemptHTTP2: true}, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	r, _ := http.NewRequestWithContext(ctx, "GET", origin+"/api/events", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Origin", origin)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-result:
			t.Fatal("unexpected exit", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-tick.C:
			resp, err := client.Do(r)
			if err != nil {
				continue
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 || resp.TLS == nil {
				t.Fatal(resp.StatusCode)
			}
			cancel()
			if err := <-result; err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), token) || !strings.Contains(out.String(), origin) {
				t.Fatal("startup log")
			}
			return
		}
	}
}
