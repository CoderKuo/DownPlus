package lan

import (
	"crypto/tls"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

// Grants are explicit local permissions for a peer. SendFiles permits sending
// to this device; ReceiveFiles permits receiving from it. Zero denies everything.
type Grants struct {
	SendFiles    bool `json:"sendFiles"`
	ReceiveFiles bool `json:"receiveFiles"`
	ReadLibrary  bool `json:"readLibrary"`
	Sync         bool `json:"sync"`
	TaskHandoff  bool `json:"taskHandoff"`
	Text         bool `json:"text"`
}

// Device is identified by certificate fingerprint, never by display name or IP.
type Device struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	PairedAt    int64  `json:"pairedAt"` // Unix milliseconds
	Grants      Grants `json:"grants"`
}

// Store owns the profile's device grants and LAN transfer journal.
type Store struct {
	db       *sql.DB
	mu       sync.Mutex
	attempts map[*attempt]func()
	exchange *Exchange
}

func (s *Store) currentExchange() *Exchange {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exchange
}

func (s *Store) track(a *attempt, stop func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if stop == nil {
		delete(s.attempts, a)
		return
	}
	if s.attempts == nil {
		s.attempts = make(map[*attempt]func())
	}
	s.attempts[a] = stop
}

// Invalidate all outstanding invitations as well as claimed connections: an
// unclaimed token may already be in the possession of the revoked device.
func (s *Store) cancelAttempts() {
	s.mu.Lock()
	pending := make([]func(), 0, len(s.attempts))
	for _, stop := range s.attempts {
		pending = append(pending, stop)
	}
	s.mu.Unlock()
	for _, stop := range pending {
		stop()
	}
}

const schema = `CREATE TABLE IF NOT EXISTS trusted_devices (
	fingerprint TEXT PRIMARY KEY NOT NULL CHECK (length(fingerprint)=64 AND fingerprint NOT GLOB '*[^0-9a-f]*' AND instr(fingerprint,char(0))=0),
	name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 128 AND length(trim(name))>0 AND instr(name,char(0))=0),
	paired_at INTEGER NOT NULL CHECK (paired_at>0),
	send_files INTEGER NOT NULL CHECK (send_files IN (0,1)),
	receive_files INTEGER NOT NULL CHECK (receive_files IN (0,1)),
	read_library INTEGER NOT NULL CHECK (read_library IN (0,1)),
	sync INTEGER NOT NULL CHECK (sync IN (0,1)),
	task_handoff INTEGER NOT NULL CHECK (task_handoff IN (0,1)),
	text INTEGER NOT NULL CHECK (text IN (0,1))
) STRICT, WITHOUT ROWID`

// OpenStore opens the dedicated lan.db in an existing profile directory.
func OpenStore(profileDir string) (*Store, error) {
	path, err := filepath.Abs(filepath.Join(profileDir, "lan.db"))
	if profileDir == "" || err != nil || strings.ContainsAny(path, "?\x00") {
		return nil, errors.New("lan: invalid store directory")
	}
	// Apply connection-local pragmas even if database/sql replaces a connection.
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(3000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		db.Close()
		return nil, errors.New("lan: WAL storage unavailable")
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	s.cancelAttempts()
	if e := s.currentExchange(); e != nil {
		e.Close()
	}
	return s.db.Close()
}

const columns = `fingerprint,name,paired_at,send_files,receive_files,read_library,sync,task_handoff,text`

func (d Device) valid() bool {
	return validFingerprint(d.Fingerprint) && d.PairedAt > 0 && validName(d.Name)
}

func validName(name string) bool {
	return utf8.ValidString(name) && strings.TrimSpace(name) != "" &&
		utf8.RuneCountInString(name) <= 128 && strings.IndexFunc(name, unicode.IsControl) < 0
}

// Save replaces all grants atomically, preserving the original pairing time.
func (s *Store) Save(d Device) error {
	if !d.valid() {
		return errors.New("lan: invalid trusted device")
	}
	g := d.Grants
	_, err := s.db.Exec(`INSERT INTO trusted_devices (`+columns+`) VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(fingerprint) DO UPDATE SET name=excluded.name,
		send_files=excluded.send_files,receive_files=excluded.receive_files,
		read_library=excluded.read_library,sync=excluded.sync,task_handoff=excluded.task_handoff,text=excluded.text`,
		d.Fingerprint, d.Name, d.PairedAt, g.SendFiles, g.ReceiveFiles, g.ReadLibrary, g.Sync, g.TaskHandoff, g.Text)
	return err
}

func scanDevice(row interface{ Scan(...any) error }) (Device, error) {
	var d Device
	g := &d.Grants
	if err := row.Scan(&d.Fingerprint, &d.Name, &d.PairedAt, &g.SendFiles, &g.ReceiveFiles,
		&g.ReadLibrary, &g.Sync, &g.TaskHandoff, &g.Text); err != nil {
		return Device{}, err
	}
	if !d.valid() {
		return Device{}, errors.New("lan: invalid stored device")
	}
	return d, nil
}

// Lookup returns sql.ErrNoRows for an unknown or revoked peer. Deny on any error.
func (s *Store) Lookup(fingerprint string) (Device, error) {
	return scanDevice(s.db.QueryRow(`SELECT `+columns+` FROM trusted_devices WHERE fingerprint=?`, fingerprint))
}

// List orders devices by display name and breaks ties by fingerprint.
func (s *Store) List() ([]Device, error) {
	rows, err := s.db.Query(`SELECT ` + columns + ` FROM trusted_devices ORDER BY name, fingerprint`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	devices := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		devices = append(devices, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return devices, nil
}

// SetGrants is a local-only update. A stale UI cannot recreate a revoked peer.
func (s *Store) SetGrants(pin string, g Grants) error {
	if e := s.currentExchange(); e != nil {
		return e.changeTrust(pin, func() error { return s.setGrants(pin, g) })
	}
	return s.setGrants(pin, g)
}

func (s *Store) setGrants(pin string, g Grants) error {
	if !validFingerprint(pin) {
		return errors.New("lan: invalid device fingerprint")
	}
	result, err := s.db.Exec(`UPDATE trusted_devices SET send_files=?, receive_files=?, read_library=?, sync=?, task_handoff=?, text=? WHERE fingerprint=?`,
		g.SendFiles, g.ReceiveFiles, g.ReadLibrary, g.Sync, g.TaskHandoff, g.Text, pin)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("lan: unknown device")
	}
	return nil
}

// Authorized must be checked for every restricted operation on a live TLS
// connection. The handler, not the peer, chooses the required capabilities.
func (s *Store) Authorized(cs tls.ConnectionState, need Grants) bool {
	if !cs.HandshakeComplete || need == (Grants{}) {
		return false
	}
	pin, err := PeerFingerprint(cs)
	if err != nil {
		return false
	}
	d, err := s.Lookup(pin)
	g := d.Grants
	return err == nil && (!need.SendFiles || g.SendFiles) && (!need.ReceiveFiles || g.ReceiveFiles) &&
		(!need.ReadLibrary || g.ReadLibrary) && (!need.Sync || g.Sync) &&
		(!need.TaskHandoff || g.TaskHandoff) && (!need.Text || g.Text)
}

// Revoke deletes a device and all its grants. Repeated revocation is safe.
func (s *Store) Revoke(fingerprint string) error {
	if !validFingerprint(fingerprint) {
		return errors.New("lan: invalid device fingerprint")
	}
	s.cancelAttempts()
	remove := func() error {
		_, err := s.db.Exec(`DELETE FROM trusted_devices WHERE fingerprint=?`, fingerprint)
		return err
	}
	if e := s.currentExchange(); e != nil {
		return e.changeTrust(fingerprint, remove)
	}
	return remove()
}
