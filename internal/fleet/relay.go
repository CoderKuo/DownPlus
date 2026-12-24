package fleet

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"downplus/internal/control/protocol"
	"downplus/internal/porting"
	"downplus/internal/task"
)

var (
	errSource = errors.New("fleet.source")
	errReview = errors.New("fleet.review")
)

// Only public HTTP file links can cross the boundary. Never strip a grant
// from a URL and then silently ask the node to fetch a different resource.
func transferLink(raw string) (*url.URL, error) {
	if len(raw) > protocol.MaxURL || !safeText(raw) || strings.ContainsAny(raw, `?#\`) {
		return nil, errLink
	}
	u, err := url.Parse(raw)
	if err != nil || tokenPattern.MatchString(u.Host+u.Path) || !porting.PublicTransferURL(u.String()) || len(u.String()) > protocol.MaxURL {
		return nil, errLink
	}
	return u, nil
}

// RelaySource is a local picker row, never a task.Input. In particular the
// original URL, local path, resource validators and errors stay in Go.
type RelaySource struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	Status  string `json:"status"`
}

func sourceLink(t task.Task) (*url.URL, error) {
	_, known := statuses[string(t.Status)]
	if !known || t.Trashed || !protocol.ValidID(t.ID) || tokenPattern.MatchString(t.ID) || !displayName(t.Name) ||
		t.Username != "" || t.HostKey != "" || t.SourceURL != "" || t.PluginID != "" || len(t.Mirrors) != 0 ||
		t.SameOriginOnly || t.BT != nil || t.Checkpoint.Media != "" || len(t.Checkpoint.BTPieces) != 0 ||
		t.Issue == "auth" || t.Issue == "protected" || t.Issue == "expired" {
		return nil, errSource
	}
	u, err := transferLink(t.URL)
	if err != nil {
		return nil, errSource
	}
	return u, nil
}

// Task.Revision changes with every progress checkpoint. Bind the picker to
// the source instead so active downloads remain selectable as bytes arrive.
func sourceVersion(t task.Task) string {
	digest := sha256.Sum256([]byte(t.ID + "\x00" + t.Name + "\x00" + t.URL))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func RelaySources(tasks []task.Task) []RelaySource {
	out := make([]RelaySource, 0, len(tasks))
	for _, t := range tasks {
		if u, err := sourceLink(t); err == nil {
			out = append(out, RelaySource{ID: t.ID, Version: sourceVersion(t), Name: t.Name, Host: u.Host, Status: string(t.Status)})
		}
	}
	slices.SortFunc(out, func(a, b RelaySource) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return out
}

type RelayRequest struct {
	TaskID  string `json:"taskId"`
	Version string `json:"version"`
	URL     string `json:"url"`
	Paused  bool   `json:"paused"`
}

type RelayPreview struct {
	ID     string `json:"id"`
	NodeID string `json:"nodeId"`
	Name   string `json:"name"`
	Host   string `json:"host"`
	Paused bool   `json:"paused"`
}

type relayApproval struct {
	preview RelayPreview
	taskID  string
	link    string
	expires time.Time
}

type taskLookup func(string) (task.Task, error)

func lookupSource(get taskLookup, id string) (task.Task, *url.URL, error) {
	if get == nil || !protocol.ValidID(id) {
		return task.Task{}, nil, errSource
	}
	t, err := get(id)
	if err != nil || t.ID != id {
		return task.Task{}, nil, errSource
	}
	u, err := sourceLink(t)
	return t, u, err
}

// PreviewRelay is local only. One outstanding review per session binds the
// exact source, destination and start mode without putting the URL in JS.
func (f *Fleet) PreviewRelay(id string, in RelayRequest, get taskLookup) (RelayPreview, error) {
	s, err := f.session(id)
	if err != nil {
		return RelayPreview{}, err
	}
	var u *url.URL
	var name string
	if in.TaskID != "" {
		if in.URL != "" {
			return RelayPreview{}, errSource
		}
		t, link, err := lookupSource(get, in.TaskID)
		if err != nil || sourceVersion(t) != in.Version {
			return RelayPreview{}, errSource
		}
		u, name = link, t.Name
	} else {
		if in.Version != "" {
			return RelayPreview{}, errSource
		}
		u, err = transferLink(strings.TrimSpace(in.URL))
		if err != nil {
			return RelayPreview{}, err
		}
		name = path.Base(u.Path)
		if !displayName(name) || strings.HasSuffix(u.Path, "/") {
			name = u.Hostname()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sessions[id] != s {
		return RelayPreview{}, errLocked
	}
	preview := RelayPreview{ID: rand.Text(), NodeID: id, Name: name, Host: u.Host, Paused: in.Paused}
	s.relay = &relayApproval{preview: preview, taskID: in.TaskID, link: u.String(), expires: time.Now().Add(2 * time.Minute)}
	return preview, nil
}

// ResolveRelay consumes the review before any network operation, including
// on cancel or failure. A retry requires another explicit confirmation.
func (f *Fleet) ResolveRelay(ctx context.Context, id, reviewID string, accept bool, get taskLookup) error {
	s, err := f.session(id)
	if err != nil {
		return err
	}
	f.mu.Lock()
	approval := s.relay
	if f.sessions[id] != s || approval == nil || approval.preview.ID != reviewID {
		f.mu.Unlock()
		return errReview
	}
	s.relay = nil
	f.mu.Unlock()
	if !accept {
		return nil
	}
	if !time.Now().Before(approval.expires) {
		return errReview
	}
	if approval.taskID != "" {
		t, link, err := lookupSource(get, approval.taskID)
		if err != nil || link.String() != approval.link || t.Name != approval.preview.Name {
			return errSource
		}
	}
	return s.create(ctx, approval.link, approval.preview.Paused)
}
