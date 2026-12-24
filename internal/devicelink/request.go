package devicelink

import (
	"encoding/json"
	"io"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"downplus/internal/control"
	"downplus/internal/task"
)

// Request belongs to the desktop only. The phone cannot supply a review ID,
// actual task ID, path, name, headers, start mode or arbitrary settings.
type Request struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	ExpiresAt  int64  `json:"expiresAt"`
	TaskID     string `json:"taskId,omitempty"`
	TaskNumber int    `json:"taskNumber,omitempty"`
	Text       string `json:"text,omitempty"`
	URL        string `json:"url,omitempty"`
	Value      int64  `json:"value"`
}

type operation struct {
	Kind   string `json:"kind"`
	Ticket string `json:"ticket,omitempty"`
	Text   string `json:"text,omitempty"`
	URL    string `json:"url,omitempty"`
	Value  *int64 `json:"value,omitempty"`
}

func decodeOperation(body io.Reader, op *operation) bool {
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	return dec.Decode(op) == nil && dec.Decode(new(any)) == io.EOF
}

func (op operation) validate(grants Permissions, aliases map[string]taskTicket) (Request, bool) {
	req := Request{Kind: op.Kind}
	fields := 0
	for _, present := range []bool{op.Ticket != "", op.Text != "", op.URL != "", op.Value != nil} {
		if present {
			fields++
		}
	}
	if fields != 1 {
		return Request{}, false
	}
	switch op.Kind {
	case "pause", "resume":
		ticket := aliases[op.Ticket]
		req.TaskID, req.TaskNumber = ticket.id, ticket.number
		return req, grants.Tasks && grants.Control && ticket.id != "" && ticket.action == op.Kind
	case "clipboard":
		req.Text = op.Text
		return req, grants.Clipboard && validText(op.Text)
	case "handoff":
		req.URL = op.URL
		return req, grants.Handoff && PublicHTTPS(op.URL)
	case "concurrency", "speedLimit":
		if !grants.Config || op.Value == nil {
			return Request{}, false
		}
		req.Value = *op.Value
		if op.Kind == "concurrency" {
			return req, req.Value >= 1 && req.Value <= 16
		}
		return req, task.ValidSpeedLimit(req.Value)
	}
	return Request{}, false
}

func validText(text string) bool {
	return len(text) <= 2048 && utf8.ValidString(text) && strings.TrimSpace(text) != "" && strings.IndexFunc(text, func(c rune) bool {
		return unicode.IsControl(c) && !strings.ContainsRune("\n\r\t", c) || unicode.Is(unicode.Bidi_Control, c)
	}) < 0
}

var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
var publicSuffix = regexp.MustCompile(`^[a-z]{2,63}$`)
var filePath = regexp.MustCompile(`^(/[a-zA-Z0-9_~+-][a-zA-Z0-9_~+.-]*)+$`)

// Admit only simple public HTTPS file links. No DNS lookup, redirect following,
// resource resolution or network probe is performed when receiving a proposal.
func PublicHTTPS(raw string) bool {
	if len(raw) > 2048 || !strings.HasPrefix(raw, "https://") || strings.ContainsAny(raw, "?#%\\") || !control.IsPublicFileURL(raw) || task.Protocol(raw) != "http" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || !filePath.MatchString(u.Path) || strings.HasSuffix(u.Host, ":") || u.Port() != "" && u.Port() != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		return !ip.Is4In6()
	}
	labels := strings.Split(host, ".")
	if len(host) > 253 || len(labels) < 2 || !publicSuffix.MatchString(labels[len(labels)-1]) {
		return false
	}
	for _, label := range labels {
		if !domainLabel.MatchString(label) || strings.HasPrefix(label, "xn--") {
			return false
		}
	}
	return true
}
