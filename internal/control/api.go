// Package control adapts the manager to an authenticated, same-origin HTTP API.
package control

import (
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"downplus/internal/brand"
	"downplus/internal/control/protocol"
	"downplus/internal/core"
	"golang.org/x/time/rate"
)

//go:embed web/*.html web/*.css web/*.js
var assets embed.FS

var extensionOrigin = regexp.MustCompile(`^chrome-extension://[a-p]{32}$`)

type API struct {
	manager        *core.Manager
	directory      string
	events         *Events
	origin         *url.URL
	token, browser [sha256.Size]byte
	allowBrowser   bool
	inFlight       chan struct{}
	requests       *rate.Limiter
	writes         *rate.Limiter
	shares         *shareStore
	mu             sync.Mutex // Serialize mutations, including the before/after IDs for a batch.
}

func New(m *core.Manager, events *Events, origin, token, browserToken string) (*API, error) {
	u, err := protocol.Origin(origin)
	if err != nil {
		return nil, err
	}
	if m == nil || events == nil || !protocol.ValidToken(token) || browserToken != "" && (origin != protocol.DefaultServer || !protocol.ValidToken(browserToken) || strings.EqualFold(token, browserToken)) {
		return nil, errors.New("管理服务配置无效；浏览器接管需要单独的令牌及默认回环地址")
	}
	return &API{manager: m, directory: m.List().Directory, events: events, origin: u,
		token: sha256.Sum256([]byte(token)), browser: sha256.Sum256([]byte(browserToken)), allowBrowser: browserToken != "",
		inFlight: make(chan struct{}, 24), requests: rate.NewLimiter(80, 160), writes: rate.NewLimiter(20, 40),
	}, nil
}

func fail(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": http.StatusText(status)})
}

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.Header.Get("Content-Encoding") != "" {
		fail(w, http.StatusUnsupportedMediaType)
		return false
	}
	reader := http.MaxBytesReader(w, r.Body, protocol.MaxBody)
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	err = decoder.Decode(v)
	if err == nil {
		err = decoder.Decode(&struct{}{})
		if err == io.EOF {
			return true
		}
	}
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		fail(w, http.StatusRequestEntityTooLarge)
	} else {
		fail(w, http.StatusBadRequest)
	}
	return false
}

func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), clipboard-read=()")
	path := r.URL.Path
	browser := path == "/api/browser" && a.allowBrowser
	origin := r.Header.Get("Origin")
	if !strings.EqualFold(r.Host, a.origin.Host) || (r.TLS != nil) != (a.origin.Scheme == "https") || len(r.Header.Values("Origin")) > 1 ||
		origin != "" && !strings.EqualFold(origin, a.origin.String()) && !(browser && extensionOrigin.MatchString(origin)) {
		fail(w, http.StatusForbidden)
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" || r.URL.IsAbs() || r.URL.Opaque != "" {
		fail(w, http.StatusBadRequest)
		return
	}
	if !a.requests.Allow() {
		fail(w, http.StatusTooManyRequests)
		return
	}
	select {
	case a.inFlight <- struct{}{}:
		defer func() { <-a.inFlight }()
	default:
		fail(w, http.StatusTooManyRequests)
		return
	}
	if a.shares != nil && r.Method == http.MethodGet && strings.HasPrefix(path, "/api/shares/") {
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			fail(w, http.StatusBadRequest)
			return
		}
		a.readShare(w, r, strings.TrimPrefix(path, "/api/shares/"))
		return
	}
	if !strings.HasPrefix(path, "/api/") {
		if r.Method != http.MethodGet {
			fail(w, http.StatusMethodNotAllowed)
			return
		}
		switch path {
		case "/":
			path = "/index.html"
			h.Set("Content-Type", "text/html; charset=utf-8")
		case "/downplus.svg":
			h.Set("Content-Type", "image/svg+xml")
			_, _ = io.WriteString(w, brand.SVG)
			return
		case "/app.css":
			h.Set("Content-Type", "text/css; charset=utf-8")
		case "/app.js", "/client.js":
			h.Set("Content-Type", "text/javascript; charset=utf-8")
		default:
			fail(w, http.StatusNotFound)
			return
		}
		data, err := assets.ReadFile("web" + path)
		if err != nil {
			fail(w, http.StatusNotFound)
			return
		}
		_, _ = w.Write(data)
		return
	}
	expected := a.token
	if browser {
		expected = a.browser
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	digest := sha256.Sum256([]byte(token))
	if !ok || len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare(expected[:], digest[:]) != 1 {
		h.Set("WWW-Authenticate", `Bearer realm="DownPlus"`)
		fail(w, http.StatusUnauthorized)
		return
	}
	if r.ContentLength > protocol.MaxBody {
		fail(w, http.StatusRequestEntityTooLarge)
		return
	}
	if r.Method == http.MethodGet {
		switch {
		case path == "/api/tasks":
			send(w, http.StatusOK, a.snapshot())
		case strings.HasPrefix(path, "/api/tasks/"):
			id := strings.TrimPrefix(path, "/api/tasks/")
			if t, err := a.manager.Get(id); err == nil && protocol.ValidID(id) {
				send(w, http.StatusOK, view(t))
			} else {
				fail(w, http.StatusNotFound)
			}
		case path == "/api/events":
			a.stream(w, r.Context())
		default:
			fail(w, http.StatusNotFound)
		}
		return
	}
	revoke := a.shares != nil && r.Method == http.MethodDelete && strings.HasPrefix(path, "/api/shares/")
	if r.Method != http.MethodPost && !revoke {
		fail(w, http.StatusMethodNotAllowed)
		return
	}
	if !a.writes.Allow() {
		fail(w, http.StatusTooManyRequests)
		return
	}
	if revoke {
		if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			fail(w, http.StatusBadRequest)
			return
		}
		a.deleteShare(w, r, strings.TrimPrefix(path, "/api/shares/"))
		return
	}
	switch {
	case browser:
		var in struct {
			URL string `json:"url"`
		}
		if decode(w, r, &in) {
			a.create(w, []protocol.Input{{URL: in.URL}})
		}
	case path == "/api/tasks":
		var in protocol.Create
		if decode(w, r, &in) {
			a.create(w, in.Tasks)
		}
	case a.shares != nil && path == "/api/shares":
		a.createShare(w, r)
	case path == "/api/actions":
		var action protocol.Action
		if decode(w, r, &action) {
			a.action(w, action)
		}
	default:
		fail(w, http.StatusNotFound)
	}
}
