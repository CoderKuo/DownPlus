package lan

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"time"
)

const (
	ioTimeout      = 5 * time.Second
	maxConnections = 6
	maxBody        = 1024
	pairPath       = "/v1/pair"
	confirmPath    = "/v1/confirm"
	commitPath     = "/v1/commit"
)

// One TLS connection, three ordered POSTs. A new connection can never inherit
// an approval. Neither SAS nor the invitation is accepted as an API credential.
type hello struct {
	Token string `json:"token,omitempty"`
	Name  string `json:"name"`
}

type confirmation struct {
	SAS string `json:"sas"`
}

func (p *Pairing) register(a *attempt, c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.live(a) || len(a.conns) >= maxConnections || (p.status.State != "listening" && p.status.State != "connecting") {
		c.Close()
		return false
	}
	a.conns[c] = struct{}{}
	return true
}

func (p *Pairing) remove(a *attempt, c net.Conn) {
	c.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(a.conns, c)
}

func (p *Pairing) serve(a *attempt, ln net.Listener) {
	cfg := p.id.ServerTLS()
	cfg.ClientAuth = tls.RequireAnyClientCert
	for {
		c, err := ln.Accept()
		if err != nil {
			p.mu.Lock()
			if p.active == a && p.status.State == "listening" {
				p.finish("failed")
			}
			p.mu.Unlock()
			return
		}
		if p.register(a, c) {
			go func() {
				defer p.remove(a, c)
				if _, err := a.link.validate(c.RemoteAddr().String()); err != nil {
					return
				}
				w := p.handshake(a, tls.Server(c, cfg), ln.Addr().String(), x509.ExtKeyUsageClientAuth)
				if w == nil {
					return
				}
				var req hello
				if !w.request(pairPath, &req) || !p.claim(a, c, req.Token, req.Name, w.pin, w.sas) {
					return
				}
				defer p.fail(a)
				p.respond(a, w)
			}()
		}
	}
}

func (p *Pairing) respond(a *attempt, w *pairWire) {
	if !w.reply(hello{Name: p.name}) {
		return
	}
	w.SetDeadline(a.expires)
	var code confirmation
	if !w.request(confirmPath, &code) || code.SAS != w.sas || !w.waitApproval(a) {
		return
	}
	w.SetDeadline(minDeadline(a))
	tx, err := p.prepare(a)
	if err != nil {
		return
	}
	defer tx.Rollback()
	if !w.reply(code) || !w.request(commitPath, &struct{}{}) {
		return
	}
	p.commit(a, tx, func() bool { return w.reply(struct{}{}) })
}

func (p *Pairing) connect(a *attempt, inv Invitation) {
	defer p.fail(a)
	cfg, err := p.id.ClientTLS(inv.Fingerprint)
	if err != nil {
		return
	}
	target, err := a.link.validate(inv.Address)
	if err != nil {
		return
	}
	d := net.Dialer{LocalAddr: a.link.bind(), Timeout: ioTimeout}
	c, err := d.DialContext(a.ctx, "tcp4", target.String())
	if err != nil || !p.register(a, c) {
		return
	}
	defer p.remove(a, c)
	w := p.handshake(a, tls.Client(c, cfg), target.String(), x509.ExtKeyUsageServerAuth)
	if w == nil || !w.post(pairPath, hello{inv.Token, p.name}) {
		return
	}
	inv.Token = ""
	var peer hello
	if !w.response(&peer) || peer.Token != "" || !p.claim(a, c, "", peer.Name, w.pin, w.sas) {
		return
	}
	w.SetDeadline(a.expires)
	if !w.waitApproval(a) || !w.post(confirmPath, confirmation{w.sas}) {
		return
	}
	var code confirmation
	if !w.response(&code) || code.SAS != w.sas {
		return
	}
	w.SetDeadline(minDeadline(a))
	tx, err := p.prepare(a)
	if err != nil {
		return
	}
	defer tx.Rollback()
	if !w.post(commitPath, struct{}{}) || !w.response(&struct{}{}) {
		return
	}
	p.commit(a, tx, nil)
}

func minDeadline(a *attempt) time.Time {
	d := time.Now().Add(ioTimeout)
	if a.expires.Before(d) {
		return a.expires
	}
	return d
}

type pairWire struct {
	*tls.Conn
	reader         *bufio.Reader
	link           pairLink
	host, pin, sas string
}

func (p *Pairing) handshake(a *attempt, conn *tls.Conn, host string, usage x509.ExtKeyUsage) *pairWire {
	conn.SetDeadline(minDeadline(a))
	if conn.HandshakeContext(a.ctx) != nil {
		return nil
	}
	cs := conn.ConnectionState()
	pin, err := PeerFingerprint(cs)
	if err != nil || len(cs.PeerCertificates) != 1 || pin == p.id.Fingerprint() {
		return nil
	}
	cert := cs.PeerCertificates[0]
	if cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
		return nil
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
		return nil
	}
	sas, err := p.id.SAS(cs)
	if err != nil {
		return nil
	}
	// Bound all HTTP bytes, including headers and malformed framing, across
	// the entire exchange. There is no keep-alive pool or generic router.
	return &pairWire{conn, bufio.NewReader(io.LimitReader(conn, 16<<10)), a.link, host, pin, sas}
}

// While waiting for a local click, immediately notice peer rejection/EOF.
// The next legal message depends on our reply, so early data is also fatal.
func (w *pairWire) waitApproval(a *attempt) bool {
	result := make(chan error, 1)
	go func() { _, err := w.reader.Peek(1); result <- err }()
	select {
	case <-a.ctx.Done():
		return false
	case <-result:
		return false
	case <-a.approved:
		// Interrupt only the pending read, not the TLS write side. Wait for
		// the reader before reusing the buffer.
		w.SetReadDeadline(time.Now())
		err, ok := (<-result).(net.Error)
		w.SetReadDeadline(a.expires)
		return ok && err.Timeout() && a.ctx.Err() == nil
	}
}

func (w *pairWire) validPeer() bool {
	_, err := w.link.validate(w.RemoteAddr().String())
	return err == nil
}

func (w *pairWire) request(path string, dst any) bool {
	r, err := http.ReadRequest(w.reader)
	if err != nil || r.Method != http.MethodPost || r.RequestURI != path || r.Proto != "HTTP/1.1" ||
		r.Host != w.host || len(r.Header.Values("Origin")) != 0 || len(r.TransferEncoding) != 0 || !w.validPeer() {
		return false
	}
	return decodeBody(r.Header, r.ContentLength, r.Body, dst)
}

func (w *pairWire) response(dst any) bool {
	r, err := http.ReadResponse(w.reader, nil)
	if err != nil || r.StatusCode != http.StatusOK || len(r.TransferEncoding) != 0 || !w.validPeer() {
		return false
	}
	return decodeBody(r.Header, r.ContentLength, r.Body, dst)
}

func decodeBody(header http.Header, n int64, body io.Reader, dst any) bool {
	if n <= 0 || n > maxBody || len(header.Values("Content-Type")) != 1 || header.Get("Content-Type") != "application/json" {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(body, maxBody+1))
	if err != nil || int64(len(data)) != n || json.Unmarshal(data, dst) != nil {
		return false
	}
	// Only the canonical protocol encoding, including exact keys. Reject
	// duplicate fields, extra metadata (e.g. paths/grants), and trailing JSON.
	canonical, err := json.Marshal(dst)
	return err == nil && bytes.Equal(data, canonical)
}

func (w *pairWire) post(path string, payload any) bool {
	data, err := json.Marshal(payload)
	if err != nil || !w.validPeer() {
		return false
	}
	r, err := http.NewRequest(http.MethodPost, "https://"+w.host+path, bytes.NewReader(data))
	if err != nil {
		return false
	}
	r.Header.Set("Content-Type", "application/json")
	return r.Write(w.Conn) == nil
}

func (w *pairWire) reply(payload any) bool {
	data, err := json.Marshal(payload)
	if err != nil || !w.validPeer() {
		return false
	}
	r := http.Response{StatusCode: http.StatusOK, ProtoMajor: 1, ProtoMinor: 1,
		Header:        http.Header{"Content-Type": {"application/json"}, "Cache-Control": {"no-store"}},
		ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}
	return r.Write(w.Conn) == nil
}
