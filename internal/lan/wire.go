package lan

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const (
	wireProtocol = "downplus-exchange/1"
	wireMaxJSON  = 4 << 20
	wireMaxBlock = 1 << 20
	wireMaxCalls = 8
	wireTimeout  = 30 * time.Second
	wireIdle     = 30 * time.Minute
)

var errWire = errors.New("lan: exchange unavailable")

type wireRequest struct {
	Op    string          `json:"op"`
	Data  json.RawMessage `json:"data,omitempty"`
	Block []byte          `json:"-"`
}

type wireHandler func(context.Context, wireRequest) (wireRequest, error)

// IDs are sequential per direction. Replies may arrive out of order. Never
// put an error string (which could include a local path) on the wire.
type wireFrame struct {
	ID     uint64 `json:"id"`
	Reply  bool   `json:"reply,omitempty"`
	Failed bool   `json:"failed,omitempty"`
	Size   int    `json:"size,omitempty"`
	wireRequest
}

type wire struct {
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	address  string
	link     pairLink
	store    *Store
	pin      string
	pairedAt int64
	handler  wireHandler

	mu      sync.Mutex
	conn    *tls.Conn // set once, never replaced
	pending map[uint64]chan wireFrame
	writer  chan struct{} // single token; released after the server acknowledgement
	next    uint64        // protected by writer
	in, out chan struct{}
}

func newWire(ctx context.Context, link pairLink, id *Identity, store *Store, pin string, handler wireHandler) (*wire, error) {
	if ctx.Err() != nil || id == nil || len(id.cert.Certificate) != 1 || !validFingerprint(pin) ||
		id.Fingerprint() == pin || store == nil || store.db == nil || handler == nil || link.validate == nil ||
		!link.local.Is4() || !(link.local.IsPrivate() || link.local.IsLoopback()) {
		return nil, errWire
	}
	d, err := store.Lookup(pin)
	if err != nil || ctx.Err() != nil {
		return nil, errWire
	}
	ctx, cancel := context.WithCancel(ctx)
	return &wire{
		ctx: ctx, cancel: cancel, link: link, store: store, pin: pin, pairedAt: d.PairedAt, handler: handler,
		pending: make(map[uint64]chan wireFrame), writer: make(chan struct{}, 1),
		in: make(chan struct{}, wireMaxCalls), out: make(chan struct{}, wireMaxCalls),
	}, nil
}

func (w *wire) Address() string       { return w.address }
func (w *wire) Done() <-chan struct{} { return w.ctx.Done() }

func (w *wire) Peer() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn == nil || w.ctx.Err() != nil {
		return ""
	}
	return w.conn.RemoteAddr().String()
}

func (w *wire) Close() {
	w.cancel()
	w.wg.Wait()
}

// Close TCP directly: a TLS close_notify can itself block behind a writer.
// Unclaimed sockets are interrupted by HandshakeContext instead.
func (w *wire) watch(ln net.Listener) {
	w.wg.Go(func() {
		<-w.Done()
		if ln != nil {
			ln.Close()
		}
		w.mu.Lock()
		c := w.conn
		w.mu.Unlock()
		if c != nil {
			c.NetConn().Close()
		}
	})
}

func (w *wire) claim(c *tls.Conn) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn != nil || w.ctx.Err() != nil {
		return false
	}
	w.conn = c
	return true
}

func listenWire(ctx context.Context, link pairLink, id *Identity, store *Store, pin string, handler wireHandler) (*wire, error) {
	w, err := newWire(ctx, link, id, store, pin, handler)
	if err != nil {
		return nil, err
	}
	ln, err := net.ListenTCP("tcp4", link.bind())
	if err != nil {
		w.cancel()
		return nil, errWire
	}
	w.address = ln.Addr().String()
	cfg := id.ServerTLS()
	cfg.ClientAuth = tls.RequireAnyClientCert
	w.configure(cfg, x509.ExtKeyUsageClientAuth)
	w.watch(ln)
	w.wg.Go(func() { w.accept(ln, cfg) })
	return w, nil
}

func (w *wire) accept(ln net.Listener, cfg *tls.Config) {
	pending, stop := context.WithCancel(w.ctx)
	defer stop()
	slots := make(chan struct{}, maxConnections)
	for {
		raw, err := ln.Accept()
		if err != nil {
			if pending.Err() == nil {
				w.cancel()
			}
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			raw.Close()
			continue
		}
		w.wg.Go(func() {
			defer func() { <-slots }()
			defer raw.Close()
			ctx, cancel := context.WithTimeout(pending, ioTimeout)
			defer cancel()
			c := tls.Server(raw, cfg)
			if _, err := w.link.validate(raw.RemoteAddr().String()); err != nil ||
				c.HandshakeContext(ctx) != nil || !w.trusted(c) || ctx.Err() != nil || !w.claim(c) {
				return
			}
			stop()
			ln.Close()
			defer w.cancel()
			// TLS 1.3 client handshake success alone does not mean the
			// server accepted the client's certificate or selected this socket.
			if c.SetWriteDeadline(time.Now().Add(ioTimeout)) != nil {
				return
			}
			if _, err := c.Write([]byte{1}); err != nil {
				return
			}
			w.readLoop(c)
		})
	}
}

func dialWire(ctx context.Context, link pairLink, id *Identity, store *Store, pin, address string, handler wireHandler) (*wire, error) {
	deadline := time.Now().Add(ioTimeout)
	w, err := newWire(ctx, link, id, store, pin, handler)
	if err != nil {
		return nil, err
	}
	connect, cancel := context.WithDeadline(w.ctx, deadline)
	defer cancel()
	target, err := link.validate(address)
	if err != nil || target.String() != address || !target.Addr().Is4() || target.Port() == 0 {
		w.cancel()
		return nil, errWire
	}
	cfg, err := id.ClientTLS(pin)
	if err != nil {
		w.cancel()
		return nil, errWire
	}
	w.configure(cfg, x509.ExtKeyUsageServerAuth)
	d := net.Dialer{LocalAddr: link.bind()}
	raw, err := d.DialContext(connect, "tcp4", target.String())
	if err != nil {
		w.cancel()
		return nil, errWire
	}
	w.address = raw.LocalAddr().String()
	c := tls.Client(raw, cfg)
	if !w.claim(c) {
		raw.Close()
		return nil, errWire
	}
	w.watch(nil)
	var ack [1]byte
	if c.SetDeadline(deadline) != nil || c.HandshakeContext(connect) != nil ||
		!wireRead(c, ack[:]) || ack[0] != 1 || !w.trusted(c) || connect.Err() != nil {
		w.Close()
		return nil, errWire
	}
	w.wg.Go(func() {
		defer w.cancel()
		w.readLoop(c)
	})
	return w, nil
}

func (w *wire) configure(cfg *tls.Config, usage x509.ExtKeyUsage) {
	cfg.MaxVersion = tls.VersionTLS13
	cfg.NextProtos = []string{wireProtocol}
	verify := cfg.VerifyConnection
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if (verify != nil && verify(cs) != nil) || cs.NegotiatedProtocol != wireProtocol ||
			len(cs.PeerCertificates) != 1 || VerifyPeer(cs, w.pin) != nil {
			return errWire
		}
		cert := cs.PeerCertificates[0]
		if !bytes.Equal(cert.RawSubject, cert.RawIssuer) ||
			cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
			return errWire
		}
		roots := x509.NewCertPool()
		roots.AddCert(cert)
		if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
			return errWire
		}
		return nil
	}
}

// Signature and EKU were checked during this connection's handshake. Recheck
// the live link, pin, validity window and trust generation for every frame.
func (w *wire) trusted(c *tls.Conn) bool {
	if w.ctx.Err() != nil {
		return false
	}
	cs := c.ConnectionState()
	pin, err := PeerFingerprint(cs)
	if err != nil || !cs.HandshakeComplete || pin != w.pin {
		return false
	}
	if _, err := w.link.validate(c.RemoteAddr().String()); err != nil {
		return false
	}
	d, err := w.store.Lookup(pin)
	now, cert := time.Now(), cs.PeerCertificates[0]
	return err == nil && d.PairedAt == w.pairedAt && !now.Before(cert.NotBefore) && !now.After(cert.NotAfter) && w.ctx.Err() == nil
}

func (f wireFrame) encode() []byte {
	if f.ID == 0 || len(f.Op) > 128 || len(f.Data) > wireMaxJSON || len(f.Block) > wireMaxBlock ||
		(!f.Reply && (f.Failed || f.Op == "")) || (f.Failed && (f.Op != "" || len(f.Data) != 0 || f.Size != 0)) {
		return nil
	}
	f.Size = len(f.Block)
	data, err := json.Marshal(f)
	if err != nil || len(data) > wireMaxJSON {
		return nil
	}
	return data
}

func wireRead(r io.Reader, b []byte) bool {
	_, err := io.ReadFull(r, b)
	return err == nil
}

func readWireFrame(c net.Conn) (wireFrame, bool) {
	var header [4]byte
	if c.SetReadDeadline(time.Now().Add(wireIdle)) != nil || !wireRead(c, header[:1]) ||
		c.SetReadDeadline(time.Now().Add(ioTimeout)) != nil || !wireRead(c, header[1:]) {
		return wireFrame{}, false
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > wireMaxJSON {
		return wireFrame{}, false
	}
	data := make([]byte, n)
	var f wireFrame
	if !wireRead(c, data) || json.Unmarshal(data, &f) != nil || f.Size < 0 || f.Size > wireMaxBlock {
		return wireFrame{}, false
	}
	if f.Size > 0 {
		f.Block = make([]byte, f.Size)
	}
	// Reject duplicate/unknown envelope fields and noncanonical lengths.
	if !bytes.Equal(f.encode(), data) || !wireRead(c, f.Block) {
		return wireFrame{}, false
	}
	return f, true
}

func (w *wire) readLoop(c *tls.Conn) {
	w.writer <- struct{}{}
	var last uint64
	for {
		f, ok := readWireFrame(c)
		if !ok || !w.trusted(c) {
			return
		}
		if f.Reply {
			w.mu.Lock()
			ch := w.pending[f.ID]
			delete(w.pending, f.ID)
			w.mu.Unlock()
			if ch == nil {
				return
			}
			ch <- f
			continue
		}
		if f.ID != last+1 {
			return
		}
		last = f.ID
		select {
		case w.in <- struct{}{}:
			w.wg.Go(func() { w.respond(c, f) })
		default:
			return
		}
	}
}

func (w *wire) respond(c *tls.Conn, f wireFrame) {
	defer func() { <-w.in }()
	ctx, cancel := context.WithTimeout(w.ctx, wireTimeout)
	defer cancel()
	answer, err := w.handler(ctx, f.wireRequest)
	if err != nil {
		answer = wireRequest{}
	}
	if !w.send(ctx, c, wireFrame{ID: f.ID, Reply: true, Failed: err != nil, wireRequest: answer}, nil) {
		w.cancel()
	}
}

func (w *wire) send(ctx context.Context, c *tls.Conn, f wireFrame, result chan wireFrame) bool {
	select {
	case <-ctx.Done():
		return false
	case <-w.Done():
		return false
	case <-w.writer:
	}
	defer func() { w.writer <- struct{}{} }()
	if !f.Reply {
		f.ID = w.next + 1
	}
	data := f.encode()
	if data == nil || ctx.Err() != nil {
		return false
	}
	if !w.trusted(c) {
		w.cancel()
		return false
	}
	if !f.Reply {
		w.next = f.ID
		w.mu.Lock()
		w.pending[f.ID] = result
		w.mu.Unlock()
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(data)))
	stop := context.AfterFunc(ctx, w.cancel)
	defer stop()
	if c.SetWriteDeadline(time.Now().Add(ioTimeout)) != nil || !wireWrite(c, header[:]) ||
		!wireWrite(c, data) || (len(f.Block) != 0 && !wireWrite(c, f.Block)) {
		w.cancel()
		return false
	}
	return true
}

func wireWrite(w io.Writer, data []byte) bool {
	n, err := w.Write(data)
	return err == nil && n == len(data)
}

func (w *wire) Call(ctx context.Context, req wireRequest) (wireRequest, error) {
	w.mu.Lock()
	c := w.conn
	if c == nil || w.ctx.Err() != nil || ctx.Err() != nil {
		w.mu.Unlock()
		return wireRequest{}, errWire
	}
	w.wg.Add(1)
	w.mu.Unlock()
	defer w.wg.Done()
	select {
	case w.out <- struct{}{}:
		defer func() { <-w.out }()
	default:
		return wireRequest{}, errWire
	}
	ctx, cancel := context.WithTimeout(ctx, wireTimeout)
	defer cancel()
	result := make(chan wireFrame, 1)
	if !w.send(ctx, c, wireFrame{wireRequest: req}, result) {
		return wireRequest{}, errWire
	}
	select {
	case <-w.Done():
	case <-ctx.Done():
		// No retries or orphaned IDs after a request with unknown outcome.
		w.cancel()
	case f := <-result:
		if !f.Failed && ctx.Err() == nil && w.ctx.Err() == nil {
			return f.wireRequest, nil
		}
	}
	return wireRequest{}, errWire
}
