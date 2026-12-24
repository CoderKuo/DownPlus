package plugins

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// A grant lives only until explicit revocation. Updates that retain exactly the
// same scope reuse the grant; running invocations keep their immutable module.
type binding struct {
	*module
	grant  context.Context
	revoke context.CancelFunc
}

type Manager struct {
	mu        sync.Mutex
	db        *sql.DB
	archives  *os.Root
	trust     map[string]ed25519.PublicKey
	installed map[string]binding
	locale    string
	ctx       context.Context
	cancel    context.CancelFunc
	active    sync.WaitGroup
	slots     chan struct{}
	writing   map[string]bool
	closeOnce sync.Once
	closeErr  error
}

// New accepts only operator-pinned public keys, never keys distributed in DPP
// archives. DOWNPLUS_PLUGIN_PUBLIC_KEYS is a JSON object mapping exact plugin
// IDs to Base64 Ed25519 public keys. With no pins only built-ins are available.
func New(dataDir string) (*Manager, error) {
	raw := os.Getenv("DOWNPLUS_PLUGIN_PUBLIC_KEYS")
	var entries map[string]string
	if raw != "" && (len(raw) > 16<<10 || metadataJSON([]byte(raw), &entries) != nil) {
		return nil, ErrSignature
	}
	pins := make(map[string]ed25519.PublicKey)
	for id, value := range entries {
		b, err := base64.StdEncoding.Strict().DecodeString(value)
		if err != nil {
			return nil, ErrSignature
		}
		pins[id] = b
	}
	return NewWithTrust(dataDir, pins)
}

func NewWithTrust(dataDir string, pins map[string]ed25519.PublicKey) (*Manager, error) {
	if dataDir == "" {
		return nil, ErrPackage
	}
	trust := make(map[string]ed25519.PublicKey)
	for id, key := range pins {
		if len(id) > 120 || !idPattern.MatchString(id) || len(key) != ed25519.PublicKeySize || strings.HasPrefix(id, "com.downplus.") {
			return nil, ErrSignature
		}
		trust[id] = slices.Clone(key)
	}
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"plugins", "plugin-data"} {
		subdir := filepath.Join(dir, name)
		if err = os.MkdirAll(subdir, 0700); err != nil {
			return nil, err
		}
		if s, e := os.Lstat(subdir); e != nil || !s.IsDir() || s.Mode()&fs.ModeSymlink != 0 {
			return nil, ErrPackage
		}
	}
	root, err := os.OpenRoot(filepath.Join(dir, "plugins"))
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "plugin-data", "plugins.db")
	if s, e := os.Lstat(path); !errors.Is(e, fs.ErrNotExist) && (e != nil || !s.Mode().IsRegular()) {
		root.Close()
		return nil, ErrPackage
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		root.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{db: db, archives: root, trust: trust, installed: make(map[string]binding), ctx: ctx, cancel: cancel, locale: "zh-CN", slots: make(chan struct{}, 4), writing: make(map[string]bool)}
	if err = m.load(); err != nil {
		m.Close()
		return nil, err
	}
	return m, nil
}

func (m *Manager) load() error {
	if _, err := m.db.Exec(`PRAGMA busy_timeout=3000; PRAGMA synchronous=FULL;
	CREATE TABLE IF NOT EXISTS plugins (
		id TEXT PRIMARY KEY, version TEXT NOT NULL, digest TEXT NOT NULL,
		enabled INTEGER NOT NULL, settings TEXT NOT NULL DEFAULT '{}', storage TEXT NOT NULL DEFAULT '{}'
	);`); err != nil {
		return err
	}
	builtins, err := embedded()
	if err != nil {
		return err
	}
	for _, p := range builtins {
		if _, err = m.db.Exec(`INSERT INTO plugins(id, version, digest, enabled) VALUES (?,?,'',1)
			ON CONFLICT(id) DO UPDATE SET version=excluded.version,digest=''`, p.ID, p.Version); err != nil {
			return err
		}
	}
	rows, err := m.db.Query(`SELECT id,version,digest,enabled FROM plugins ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, version, digest string
		var enabled bool
		if err := rows.Scan(&id, &version, &digest, &enabled); err != nil {
			return err
		}
		p := builtins[id]
		if p == nil {
			p, err = m.reopen(digest)
			if err != nil || p.ID != id || p.Version != version || p.digest != digest {
				// A corrupt package or a revoked trust anchor must not prevent startup.
				slog.Warn("已忽略未通过完整性或信任验证的插件包")
				continue
			}
		}
		p.Enabled = enabled
		m.installed[id] = m.bind(p)
	}
	return rows.Err()
}

func (m *Manager) reopen(digest string) (*module, error) {
	if !validDigest(digest) {
		return nil, ErrPackage
	}
	stat, err := m.archives.Lstat(digest + ".dpp")
	if err != nil || !stat.Mode().IsRegular() {
		return nil, ErrPackage
	}
	file, err := m.archives.Open(digest + ".dpp")
	if err != nil {
		return nil, err
	}
	data, err := readArchive(file)
	if err != nil {
		return nil, err
	}
	return verify(data, m.trust)
}

func validDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (m *Manager) bind(p *module) binding {
	ctx, cancel := context.WithCancel(m.ctx)
	return binding{p, ctx, cancel}
}

func (m *Manager) Close() error {
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.cancel()
		m.mu.Unlock()
		m.active.Wait()
		m.closeErr = errors.Join(m.db.Close(), m.archives.Close())
	})
	return m.closeErr
}

func (m *Manager) List() []Manifest {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Manifest, 0, len(m.installed))
	for _, id := range slices.Sorted(maps.Keys(m.installed)) {
		p := m.installed[id].Manifest
		p.Matches = slices.Clone(p.Matches)
		p.Permissions.Network = slices.Clone(p.Permissions.Network)
		out = append(out, p)
	}
	return out
}

func (m *Manager) AllowsDownload(id, raw string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.installed[id]
	return ok && p.Enabled && p.grant.Err() == nil && (p.Type == "resolver" || p.Permissions.Task) && p.Permissions.allows(raw)
}

func (m *Manager) Install(path string) error { return m.InstallContext(context.Background(), path) }

// InstallContext checks signatures and syntax *before* replacing an existing
// module. Syntax checking runs in a worker and does not evaluate plugin code.
func (m *Manager) InstallContext(ctx context.Context, path string) error {
	if err := m.acquire(ctx, ""); err != nil {
		return err
	}
	defer m.release("")
	data, err := loadArchive(path)
	if err != nil {
		return err
	}
	p, err := verify(data, m.trust)
	if err != nil {
		return err
	}
	if _, err = runChild(ctx, m.ctx, request{Operation: "check", Source: p.source, Entry: p.Entry}, networkBroker{}); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	prev, ok := m.installed[p.ID]
	if ok && prev.Builtin {
		return ErrDenied
	}
	if !ok && len(m.installed) >= maxPlugins {
		return ErrLimit
	}
	var oldDigest, oldVersion string
	err = m.db.QueryRowContext(ctx, `SELECT digest,version FROM plugins WHERE id=?`, p.ID).Scan(&oldDigest, &oldVersion)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil && !newer(p.Version, oldVersion) {
		return ErrVersion
	}
	keep := ok && prev.Enabled && sameScope(prev.Manifest, p.Manifest)
	p.Enabled = keep
	if err = m.storeArchive(p.digest, data); err != nil {
		return err
	}
	// An unavailable or no-longer-trusted previous package must not pass its
	// private namespace to a different publisher reusing the same ID.
	_, err = m.db.ExecContext(ctx, `INSERT INTO plugins(id,version,digest,enabled) VALUES(?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET version=excluded.version, digest=excluded.digest,enabled=excluded.enabled,
		settings=CASE WHEN ? THEN settings ELSE '{}' END,
		storage=CASE WHEN ? THEN storage ELSE '{}' END`, p.ID, p.Version, p.digest, p.Enabled,
		ok && p.Permissions.Settings, ok && p.Permissions.Storage)
	if err != nil {
		m.discard(p.digest)
		return err
	}
	if keep {
		prev.module = p
		m.installed[p.ID] = prev
	} else {
		if ok {
			prev.revoke()
		}
		m.installed[p.ID] = m.bind(p)
	}
	m.discard(oldDigest)
	return nil
}

// Commit a complete, content-addressed file first. A crash cannot leave the
// SQLite registry pointing at a partially overwritten previous version.
func (m *Manager) storeArchive(digest string, data []byte) error {
	file, err := m.archives.OpenFile(digest+".dpp", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, fs.ErrExist) {
		if p, e := m.reopen(digest); e == nil && p.digest == digest {
			return nil
		}
	}
	if err != nil {
		return err
	}
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		m.discard(digest)
	}
	return err
}
func (m *Manager) discard(digest string) {
	if !validDigest(digest) {
		return
	}
	if err := m.archives.Remove(digest + ".dpp"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("无法清理不再使用的插件包")
	}
}

func (m *Manager) Enable(id string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return ErrClosed
	}
	b, ok := m.installed[id]
	if !ok {
		return ErrNoMatch
	}
	if b.Enabled == enabled {
		return nil
	}
	if _, err := m.db.Exec(`UPDATE plugins SET enabled=? WHERE id=?`, enabled, id); err != nil {
		return err
	}
	b.revoke()
	p := *b.module
	p.Enabled = enabled
	m.installed[id] = m.bind(&p)
	return nil
}

func (m *Manager) Uninstall(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return ErrClosed
	}
	if b, ok := m.installed[id]; ok && b.Builtin {
		return ErrDenied
	}
	var digest string
	err := m.db.QueryRow(`DELETE FROM plugins WHERE id=? AND digest<>'' RETURNING digest`, id).Scan(&digest)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoMatch
	}
	if err != nil {
		return err
	}
	if b, ok := m.installed[id]; ok {
		b.revoke()
		delete(m.installed, id)
	}
	m.discard(digest)
	return nil
}

// SetSettings accepts non-secret preferences only. The worker receives the
// selected plugin's own read-only snapshot, never the application's settings.
func (m *Manager) SetSettings(id string, settings map[string]string) error {
	if !validKV(settings) {
		return ErrLimit
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return ErrClosed
	}
	if p, ok := m.installed[id]; !ok || !p.Permissions.Settings {
		return ErrDenied
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = m.db.Exec(`UPDATE plugins SET settings=? WHERE id=?`, string(data), id)
	return err
}
func (m *Manager) SetLocale(locale string) error {
	if !localePattern.MatchString("locales/" + locale + ".json") {
		return ErrDenied
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		return ErrClosed
	}
	m.locale = locale
	return nil
}
