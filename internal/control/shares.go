package control

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"sync"
	"time"

	"downplus/internal/control/protocol"
)

const (
	shareMaxItems = 256
	shareMaxBytes = 16 << 20
)

var (
	errShareMissing = errors.New("share missing")
	errShareGone    = errors.New("share gone")
	errShareFull    = errors.New("share capacity")
)

type share struct {
	code      string
	expiresAt time.Time
	remaining int
}

type shareStore struct {
	mu    sync.Mutex
	items map[string]share
	bytes int
	now   func() time.Time
	// Return Gone for recently expired/exhausted codes without holding onto
	// their contents or using up any of the active slots.
	gone [shareMaxItems]string
	next int
}

// EnableShares is an opt-in at startup, before the server accepts requests.
func (a *API) EnableShares() {
	if a.shares == nil {
		a.shares = newShareStore()
	}
}

func newShareStore() *shareStore {
	return &shareStore{items: make(map[string]share), now: time.Now}
}

func (s *shareStore) expire(id string) {
	s.bytes -= len(s.items[id].code)
	delete(s.items, id)
	s.gone[s.next] = id
	s.next = (s.next + 1) % len(s.gone)
}

func (s *shareStore) cleanup(now time.Time) {
	for id, item := range s.items {
		if !now.Before(item.expiresAt) {
			s.expire(id)
		}
	}
}

func (s *shareStore) create(ctx context.Context, in protocol.PublishShare) (protocol.PublishedShare, error) {
	var out protocol.PublishedShare
	if !in.Valid() {
		return out, errors.New("invalid share")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return out, err
	}
	now := s.now()
	s.cleanup(now)
	if len(s.items) >= shareMaxItems || len(in.Code) > shareMaxBytes-s.bytes {
		return out, errShareFull
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return out, err
	}
	id := base64.RawURLEncoding.EncodeToString(random[:])
	if _, exists := s.items[id]; exists {
		return out, errShareFull
	}
	expires := now.Add(time.Duration(in.TTLSeconds) * time.Second)
	s.items[id] = share{in.Code, expires, in.MaxReads}
	s.bytes += len(in.Code)
	return protocol.PublishedShare{ID: id, ExpiresAt: expires.UnixMilli(), MaxReads: in.MaxReads}, nil
}

func (s *shareStore) read(ctx context.Context, id string) (protocol.ReceivedShare, error) {
	var out protocol.ReceivedShare
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return out, err
	}
	s.cleanup(s.now())
	item, ok := s.items[id]
	if !ok {
		for _, old := range s.gone {
			if id == old && old != "" {
				return out, errShareGone
			}
		}
		return out, errShareMissing
	}
	item.remaining--
	if item.remaining == 0 {
		s.expire(id)
	} else {
		s.items[id] = item
	}
	return protocol.ReceivedShare{Code: item.code, ExpiresAt: item.expiresAt.UnixMilli()}, nil
}

func (s *shareStore) revoke(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.cleanup(s.now())
	item, ok := s.items[id]
	if !ok {
		return errShareMissing
	}
	delete(s.items, id)
	s.bytes -= len(item.code)
	return nil
}

func shareFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errShareFull):
		fail(w, http.StatusTooManyRequests)
	case errors.Is(err, errShareGone):
		fail(w, http.StatusGone)
	case errors.Is(err, errShareMissing):
		fail(w, http.StatusNotFound)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		fail(w, http.StatusRequestTimeout)
	default:
		fail(w, http.StatusUnprocessableEntity)
	}
}

func (a *API) createShare(w http.ResponseWriter, r *http.Request) {
	var in protocol.PublishShare
	if !decode(w, r, &in) {
		return
	}
	out, err := a.shares.create(r.Context(), in)
	if err != nil {
		shareFailure(w, err)
		return
	}
	send(w, http.StatusCreated, out)
}

func (a *API) readShare(w http.ResponseWriter, r *http.Request, id string) {
	if !protocol.ValidShareID(id) {
		fail(w, http.StatusNotFound)
		return
	}
	out, err := a.shares.read(r.Context(), id)
	if err != nil {
		shareFailure(w, err)
		return
	}
	send(w, http.StatusOK, out)
}

func (a *API) deleteShare(w http.ResponseWriter, r *http.Request, id string) {
	if !protocol.ValidShareID(id) {
		fail(w, http.StatusNotFound)
		return
	}
	if err := a.shares.revoke(r.Context(), id); err != nil {
		shareFailure(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
