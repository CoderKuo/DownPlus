package lan

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"
)

const pairLifetime = 2 * time.Minute

var errPairing = errors.New("lan: invalid or inactive pairing attempt")

// Invitation is returned once by Start, for manual transfer to the other PC.
// Token is never part of Status, a URL query, or a persistent credential.
type Invitation struct {
	Address     string `json:"address"`
	Fingerprint string `json:"fingerprint"`
	Token       string `json:"token"`
}

// PairStatus is a local UI snapshot. ID guards against stale UI clicks; it
// authorizes nothing on the wire. Name is an untrusted display label.
type PairStatus struct {
	State       string `json:"state"` // idle, listening, connecting, pending, approved, paired, rejected, expired, failed
	ID          string `json:"id,omitempty"`
	NetworkID   string `json:"networkID,omitempty"`
	Address     string `json:"address,omitempty"`   // listener (Start) or target (Pair)
	ExpiresAt   int64  `json:"expiresAt,omitempty"` // Unix milliseconds
	Peer        string `json:"peer,omitempty"`
	Name        string `json:"name,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	SAS         string `json:"sas,omitempty"`
}

// Pairing runs at most one incoming or outgoing attempt at a time. Constructing
// it performs no network IO. The caller owns the Store and must Stop before Close.
type Pairing struct {
	id    *Identity
	store *Store
	name  string

	mu     sync.Mutex
	active *attempt
	status PairStatus
}

type attempt struct {
	ctx      context.Context
	cancel   context.CancelFunc
	timer    *time.Timer
	expires  time.Time
	link     pairLink
	approved chan struct{}
	listener net.Listener
	conns    map[net.Conn]struct{} // underlying TCP sockets, including handshakes
	secret   [sha256.Size]byte
}

func NewPairing(id *Identity, store *Store, name string) (*Pairing, error) {
	if id == nil || len(id.cert.Certificate) != 1 || store == nil || store.db == nil || !validName(name) {
		return nil, errPairing
	}
	return &Pairing{id: id, store: store, name: name, status: PairStatus{State: "idle"}}, nil
}

// Only the unexported transport takes a link, so tests can use loopback without
// relaxing the production subnet policy or accepting caller-supplied binds.
type pairLink struct {
	id       string
	local    netip.Addr
	validate func(string) (netip.AddrPort, error)
}

func selectedLink(id string) (pairLink, error) {
	list, err := Networks()
	if err != nil {
		return pairLink{}, err
	}
	for _, nic := range list {
		if nic.ID == id {
			ip, err := netip.ParseAddr(nic.Address)
			if err == nil && ip.Is4() && ip.IsPrivate() {
				return pairLink{id, ip, func(target string) (netip.AddrPort, error) {
					return ValidateTarget(id, target)
				}}, nil
			}
		}
	}
	return pairLink{}, errors.New("lan: select a current private IPv4 interface")
}

func (l pairLink) bind() *net.TCPAddr { return net.TCPAddrFromAddrPort(netip.AddrPortFrom(l.local, 0)) }

// Start listens only on a freshly enumerated NIC, on an OS-selected port.
func (p *Pairing) Start(networkID string) (Invitation, error) {
	link, err := selectedLink(networkID)
	if err != nil {
		return Invitation{}, err
	}
	return p.start(link, pairLifetime)
}

func (p *Pairing) start(link pairLink, ttl time.Duration) (Invitation, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active != nil {
		return Invitation{}, errPairing
	}
	ln, err := net.ListenTCP("tcp4", link.bind())
	if err != nil {
		return Invitation{}, err
	}
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		ln.Close()
		return Invitation{}, err
	}
	inv := Invitation{ln.Addr().String(), p.id.Fingerprint(), hex.EncodeToString(secret[:])}
	a := p.begin(link, ttl, "listening", inv.Address)
	a.listener, a.secret = ln, sha256.Sum256([]byte(inv.Token))
	go p.serve(a, ln)
	return inv, nil
}

// Pair starts one asynchronous, pinned connection. No unpinned fallback,
// redirect, proxy, DNS lookup, or automatic retries. Poll Status on both PCs.
func (p *Pairing) Pair(networkID string, inv Invitation) error {
	link, err := selectedLink(networkID)
	if err != nil {
		return err
	}
	return p.pair(link, inv, pairLifetime)
}

func (p *Pairing) pair(link pairLink, inv Invitation, ttl time.Duration) error {
	if !validFingerprint(inv.Fingerprint) || inv.Fingerprint == p.id.Fingerprint() || !validFingerprint(inv.Token) {
		return errPairing
	}
	if _, err := link.validate(inv.Address); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active != nil {
		return errPairing
	}
	a := p.begin(link, ttl, "connecting", inv.Address)
	go p.connect(a, inv)
	return nil
}

func (p *Pairing) begin(link pairLink, ttl time.Duration, state, address string) *attempt {
	expires := time.Now().Add(ttl)
	ctx, cancel := context.WithDeadline(context.Background(), expires)
	a := &attempt{ctx: ctx, cancel: cancel, expires: expires, link: link, approved: make(chan struct{}), conns: make(map[net.Conn]struct{})}
	p.active = a
	p.status = PairStatus{State: state, ID: rand.Text(), NetworkID: link.id, Address: address, ExpiresAt: expires.UnixMilli()}
	p.store.track(a, func() { p.fail(a) })
	a.timer = time.AfterFunc(ttl, func() { p.fail(a) })
	return a
}

func (p *Pairing) live(a *attempt) bool {
	return a != nil && p.active == a && a.ctx.Err() == nil && time.Now().Before(a.expires)
}

func (p *Pairing) Status() PairStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active != nil && !p.live(p.active) {
		p.finish("expired")
	}
	return p.status
}

// Approve requires the six digits seen on the OTHER device. A mismatch
// consumes the attempt. Neither this decision nor a pin grants capabilities.
func (p *Pairing) Approve(id, sas string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.live(p.active) || p.status.State != "pending" || id != p.status.ID {
		return errPairing
	}
	if subtle.ConstantTimeCompare([]byte(sas), []byte(p.status.SAS)) != 1 {
		p.finish("rejected")
		return errors.New("lan: pairing codes do not match")
	}
	p.status.State = "approved"
	close(p.active.approved)
	return nil
}

func (p *Pairing) Reject(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.live(p.active) || p.status.State != "pending" || id != p.status.ID {
		return errPairing
	}
	p.finish("rejected")
	return nil
}

// Stop synchronously invalidates all decisions, closes the listener and
// interrupts TCP (including stalled handshakes). It is safe to repeat.
func (p *Pairing) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.finish("idle")
}

func (p *Pairing) fail(a *attempt) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active == a {
		if p.live(a) {
			p.finish("failed")
		} else {
			p.finish("expired")
		}
	}
}

// finish and all state transitions run under mu. Old goroutines cannot affect
// a subsequent attempt, even when Stop and Start happen back-to-back.
func (p *Pairing) finish(state string) {
	if a := p.active; a != nil {
		a.cancel()
		a.timer.Stop()
		a.secret = [sha256.Size]byte{}
		if a.listener != nil {
			a.listener.Close()
		}
		for c := range a.conns {
			c.Close()
		}
		p.store.track(a, nil)
		p.active = nil
	}
	p.status = PairStatus{State: state}
}

// claim burns the invite under the same lock as selecting its sole TLS socket.
// No other connection (even with the same certificate) can finish this pairing.
func (p *Pairing) claim(a *attempt, c net.Conn, token, name, pin, sas string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.live(a) || !validName(name) || pin == p.id.Fingerprint() {
		return false
	}
	if a.listener != nil {
		h := sha256.Sum256([]byte(token))
		if p.status.State != "listening" || subtle.ConstantTimeCompare(h[:], a.secret[:]) != 1 {
			return false
		}
		a.secret = [sha256.Size]byte{}
		a.listener.Close()
		for other := range a.conns {
			if other != c {
				other.Close()
			}
		}
	} else if p.status.State != "connecting" {
		return false
	}
	p.status.State = "pending"
	p.status.Peer, p.status.Name, p.status.Fingerprint, p.status.SAS = c.RemoteAddr().String(), name, pin, sas
	return true
}

// Stage only after both approvals, never upsert over an existing trust record.
// A timeout/disconnect before commit rolls this back. No grants on the wire.
func (p *Pairing) prepare(a *attempt) (*sql.Tx, error) {
	p.mu.Lock()
	st := p.status
	ok := p.live(a) && st.State == "approved"
	p.mu.Unlock()
	if !ok {
		return nil, errPairing
	}
	if _, err := a.link.validate(st.Peer); err != nil {
		return nil, err
	}
	tx, err := p.store.db.BeginTx(a.ctx, nil)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(a.ctx, `INSERT INTO trusted_devices (`+columns+`) VALUES (?,?,?,0,0,0,0,0,0)`, st.Fingerprint, st.Name, time.Now().UnixMilli())
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	return tx, nil
}

// The final acknowledgement follows the server commit. Network loss at this
// exact boundary can leave one side paired; even then all grants remain zero.
func (p *Pairing) commit(a *attempt, tx *sql.Tx, ack func() bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.live(a) || p.status.State != "approved" {
		return
	}
	if _, err := a.link.validate(p.status.Peer); err != nil || tx.Commit() != nil {
		return
	}
	if ack != nil && !ack() {
		// Undo this new row on a detected failure. Never overwrite a prior
		// record: prepare uses INSERT, not Save's UPSERT.
		p.store.db.Exec(`DELETE FROM trusted_devices WHERE fingerprint=?`, p.status.Fingerprint)
		return
	}
	p.finish("paired")
}
