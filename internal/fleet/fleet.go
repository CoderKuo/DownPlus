// Package fleet manages explicitly configured DownPlus daemons. There is no
// process-wide "current node": every operation is bound to an immutable ID.
package fleet

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"downplus/internal/control/protocol"
)

const (
	maxNodes  = 64
	maxConfig = 128 << 10
)

// Only fixed codes cross the bridge; never return a path, URL, response body,
// header, or the text of an underlying transport/decoder error.
var (
	ErrClosed    = errors.New("fleet.closed")
	errConfig    = errors.New("fleet.config")
	errNode      = errors.New("fleet.node")
	errOrigin    = errors.New("fleet.origin")
	errToken     = errors.New("fleet.token")
	errMissing   = errors.New("fleet.missing")
	errLocked    = errors.New("fleet.locked")
	tokenPattern = regexp.MustCompile(`(?i)[0-9a-f]{64}`)
)

// Node is the complete on-disk format. A changed origin requires a new ID
// and explicit authorization, never reuse of another endpoint's token.
type Node struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Origin string `json:"origin"`
}

type Entry struct {
	Node
	HasToken bool `json:"hasToken"`
}

type Fleet struct {
	mu       sync.Mutex
	path     string
	nodes    []Node
	sessions map[string]*session // nil after Close
}

func safeText(s string) bool {
	return s != "" && utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}) == -1
}

func (f *Fleet) validate(n *Node) error {
	if !protocol.ValidID(n.ID) || tokenPattern.MatchString(n.ID) || !safeText(n.Name) || utf8.RuneCountInString(n.Name) > 48 ||
		tokenPattern.MatchString(n.Name) || n.Kind != "computer" && n.Kind != "server" && n.Kind != "nas" {
		return errNode
	}
	if len(n.Origin) > 512 || tokenPattern.MatchString(n.Origin) {
		return errOrigin
	}
	u, err := protocol.Origin(n.Origin)
	if err != nil {
		return errOrigin
	}
	n.Origin = u.String()
	for _, other := range f.nodes {
		if other.ID == n.ID || strings.EqualFold(other.Name, n.Name) || strings.EqualFold(other.Origin, n.Origin) {
			return errors.New("fleet.duplicate")
		}
	}
	return nil
}

// Open never contacts a node or reads a daemon's access.token, even on loopback.
func Open(dir string) (*Fleet, error) {
	f := &Fleet{path: filepath.Join(dir, "fleet.json"), sessions: make(map[string]*session)}
	st, err := os.Lstat(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxConfig {
		return nil, errConfig
	}
	file, err := os.Open(f.path)
	if err != nil {
		return nil, errConfig
	}
	defer file.Close()
	if actual, err := file.Stat(); err != nil || !os.SameFile(st, actual) {
		return nil, errConfig
	}
	data, err := io.ReadAll(io.LimitReader(file, maxConfig+1))
	if err != nil || len(data) > maxConfig {
		return nil, errConfig
	}
	var nodes []Node
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&nodes) != nil || nodes == nil || len(nodes) > maxNodes || decoder.Decode(&struct{}{}) != io.EOF {
		return nil, errConfig
	}
	for _, n := range nodes {
		if n.Name != strings.TrimSpace(n.Name) || f.validate(&n) != nil {
			return nil, errConfig
		}
		f.nodes = append(f.nodes, n)
	}
	return f, nil
}

// Publish in memory only after the metadata has been replaced successfully.
func (f *Fleet) save(nodes []Node) error {
	file, err := os.CreateTemp(filepath.Dir(f.path), ".fleet-*")
	if err != nil {
		return errConfig
	}
	defer os.Remove(file.Name())
	if err = json.NewEncoder(file).Encode(nodes); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err != nil || closeErr != nil || os.Rename(file.Name(), f.path) != nil {
		return errConfig
	}
	f.nodes = nodes
	return nil
}

func (f *Fleet) List() ([]Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessions == nil {
		return nil, ErrClosed
	}
	out := make([]Entry, len(f.nodes))
	for i, n := range f.nodes {
		out[i] = Entry{Node: n, HasToken: f.sessions[n.ID] != nil}
	}
	return out, nil
}

func (f *Fleet) Add(name, kind, origin, token string) (Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessions == nil {
		return Entry{}, ErrClosed
	}
	if len(f.nodes) >= maxNodes {
		return Entry{}, errors.New("fleet.limit")
	}
	n := Node{ID: rand.Text(), Name: strings.TrimSpace(name), Kind: kind, Origin: strings.TrimSpace(origin)}
	if err := f.validate(&n); err != nil {
		return Entry{}, err
	}
	if token != "" && !protocol.ValidToken(token) {
		return Entry{}, errToken
	}
	if err := f.save(append(slices.Clone(f.nodes), n)); err != nil {
		return Entry{}, err
	}
	return f.replace(n, token), nil
}

// SetToken with an empty token explicitly disconnects just this node.
func (f *Fleet) SetToken(id, token string) (Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessions == nil {
		return Entry{}, ErrClosed
	}
	if token != "" && !protocol.ValidToken(token) {
		return Entry{}, errToken
	}
	for _, n := range f.nodes {
		if n.ID == id {
			return f.replace(n, token), nil
		}
	}
	return Entry{}, errMissing
}

func (f *Fleet) replace(n Node, token string) Entry {
	if old := f.sessions[n.ID]; old != nil {
		old.close()
		delete(f.sessions, n.ID)
	}
	if token != "" {
		f.sessions[n.ID] = newSession(n.Origin, token)
	}
	return Entry{Node: n, HasToken: token != ""}
}

func (f *Fleet) Remove(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessions == nil {
		return ErrClosed
	}
	for i, n := range f.nodes {
		if n.ID == id {
			if err := f.save(slices.Delete(slices.Clone(f.nodes), i, i+1)); err != nil {
				return err
			}
			f.replace(n, "")
			return nil
		}
	}
	return errMissing
}

func (f *Fleet) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sessions {
		s.close()
	}
	f.sessions = nil
}
