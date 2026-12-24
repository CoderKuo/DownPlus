package fleet

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"downplus/internal/control/protocol"
)

var (
	errResponse = errors.New("fleet.response")
	errNetwork  = errors.New("fleet.network")
	errLink     = errors.New("fleet.link")
	errAction   = errors.New("fleet.action")
	statuses    = map[string]struct{}{
		"queued": {}, "connecting": {}, "downloading": {}, "verifying": {}, "pausing": {}, "paused": {},
		"failed": {}, "needs_action": {}, "retry_wait": {}, "completed": {}, "seeding": {}, "processing": {},
		"scheduled": {}, "cancelled": {},
	}
)

type session struct {
	origin string
	token  string
	ctx    context.Context
	cancel context.CancelFunc
	client *http.Client
	relay  *relayApproval // guarded by Fleet.mu, invalidated by replacing the session
}

func newSession(origin, token string) *session {
	ctx, cancel := context.WithCancel(context.Background())
	return &session{origin: origin, token: token, ctx: ctx, cancel: cancel, client: &http.Client{
		Timeout:       12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		// No environment proxy, cookie jar or connection pool shared with a
		// different node, with the local manager or with a previous session.
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			MaxConnsPerHost: 3, IdleConnTimeout: 30 * time.Second, MaxResponseHeaderBytes: 16 << 10,
		},
	}}
}

func (s *session) close() {
	s.cancel()
	s.client.CloseIdleConnections()
}

func (f *Fleet) session(id string) (*session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessions == nil {
		return nil, ErrClosed
	}
	if s := f.sessions[id]; s != nil {
		return s, nil
	}
	for _, n := range f.nodes {
		if n.ID == id {
			return nil, errLocked
		}
	}
	return nil, errMissing
}

func statusError(code int) error {
	switch code {
	case 401:
		return errors.New("fleet.auth")
	case 403:
		return errors.New("fleet.forbidden")
	case 404:
		return errors.New("fleet.notFound")
	case 409:
		return errors.New("fleet.conflict")
	case 400, 413, 422:
		return errors.New("fleet.rejected")
	case 429:
		return errors.New("fleet.busy")
	}
	if code >= 300 && code < 400 {
		return errors.New("fleet.redirect")
	}
	if code >= 500 {
		return errors.New("fleet.server")
	}
	return errResponse
}

func (s *session) request(parent context.Context, path string, body, out any, want int) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	if s.ctx.Err() != nil {
		return errLocked
	}
	method := http.MethodGet
	var data []byte
	if body != nil {
		method = http.MethodPost
		var err error
		data, err = json.Marshal(body)
		if err != nil || len(data) > protocol.MaxBody || bytes.Contains(bytes.ToLower(data), []byte(strings.ToLower(s.token))) {
			return errors.New("fleet.rejected")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, s.origin+path, bytes.NewReader(data))
	if err != nil {
		return errOrigin
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		var verification *tls.CertificateVerificationError
		switch {
		case s.ctx.Err() != nil:
			return errLocked
		case errors.Is(err, context.DeadlineExceeded):
			return errors.New("fleet.timeout")
		case errors.As(err, &verification):
			return errors.New("fleet.certificate")
		}
		return errNetwork
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		return statusError(resp.StatusCode)
	}
	if out != nil {
		const maxResponse = 16 << 20
		contentType, _, typeErr := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		data, err = io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if typeErr != nil || contentType != "application/json" || err != nil || len(data) > maxResponse || decoder.Decode(out) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			return errResponse
		}
	}
	if ctx.Err() != nil || s.ctx.Err() != nil {
		return errLocked
	}
	return nil
}

// Task is a display projection, never the local manager's task or arbitrary
// server data (e.g. URLs, issue descriptions and digests).
type Task struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Speed      int64  `json:"speed"`
}

func (f *Fleet) Tasks(ctx context.Context, id string) ([]Task, error) {
	s, err := f.session(id)
	if err != nil {
		return nil, err
	}
	return s.tasks(ctx)
}

func (s *session) tasks(ctx context.Context) ([]Task, error) {
	var state protocol.State
	if err := s.request(ctx, "/api/tasks", nil, &state, http.StatusOK); err != nil {
		return nil, err
	}
	if !state.Snapshot || state.Tasks == nil || len(state.Tasks) > 10000 || len(state.Removed) != 0 {
		return nil, errResponse
	}
	out := make([]Task, len(state.Tasks))
	seen := make(map[string]bool, len(out))
	for i, t := range state.Tasks {
		_, knownStatus := statuses[t.Status]
		if seen[t.ID] || !protocol.ValidID(t.ID) || tokenPattern.MatchString(t.ID) || !displayName(t.Name) ||
			!knownStatus || t.Downloaded < 0 || t.Total < -1 || t.Speed < 0 {
			return nil, errResponse
		}
		seen[t.ID] = true
		out[i] = Task{ID: t.ID, Name: t.Name, Status: t.Status, Downloaded: t.Downloaded, Total: t.Total, Speed: t.Speed}
	}
	return out, nil
}

func (f *Fleet) Action(ctx context.Context, id, taskID, action string) error {
	if !protocol.ValidID(taskID) || (action != "pause" && action != "resume" && action != "retry") {
		return errAction
	}
	s, err := f.session(id)
	if err != nil {
		return err
	}
	return s.request(ctx, "/api/actions", protocol.Action{Action: action, ID: taskID}, nil, http.StatusNoContent)
}

func (f *Fleet) Create(ctx context.Context, id, raw string, paused bool) error {
	u, err := transferLink(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	s, err := f.session(id)
	if err != nil {
		return err
	}
	return s.create(ctx, u.String(), paused)
}

func (s *session) create(ctx context.Context, raw string, paused bool) error {
	payload := protocol.Create{Tasks: []protocol.Input{{URL: raw, StartPaused: paused}}}
	var created protocol.Created
	if err := s.request(ctx, "/api/tasks", payload, &created, http.StatusCreated); err != nil {
		return err
	}
	if len(created.IDs) != 1 || !protocol.ValidID(created.IDs[0]) {
		return errResponse
	}
	return nil
}
