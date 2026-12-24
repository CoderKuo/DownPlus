package desktopapp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"downplus/internal/control"
	"downplus/internal/engine"
	httpengine "downplus/internal/engine/http"
	"downplus/internal/engine/media"
	"downplus/internal/task"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

type network struct {
	tcp     *http.Transport
	quic    *http3.Transport
	public  *http.Client
	budget  httpengine.HostBudget
	allowed func(string, string) bool
}

func newNetwork(allowed func(string, string) bool) *network {
	base := httpengine.New().Client.Transport.(*http.Transport)
	base.MaxIdleConnsPerHost = 8
	return &network{tcp: base, quic: &http3.Transport{DisableCompression: true, QUICConfig: &quic.Config{HandshakeIdleTimeout: 8 * time.Second, MaxIdleTimeout: 60 * time.Second}}, public: control.DownloadClient(), allowed: allowed}
}
func (n *network) close() error {
	n.tcp.CloseIdleConnections()
	n.public.CloseIdleConnections()
	return n.quic.Close()
}

type taskTransport struct {
	n      *network
	h3     bool
	plugin string
}

func (t taskTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.User != nil || r.URL.Scheme != "http" && r.URL.Scheme != "https" {
		return nil, errors.New("下载地址无效")
	}
	if t.plugin != "" && !t.n.allowed(t.plugin, r.URL.String()) {
		return nil, errors.New("插件未获目标域名授权")
	}
	return t.n.budget.WithSlot(r, t.send)
}
func (t taskTransport) send(r *http.Request) (*http.Response, error) {
	// The standard transport handles system proxy exclusions, CONNECT, and
	// proxy credentials. QUIC cannot silently bypass an HTTP or SOCKS proxy.
	if t.h3 || t.plugin != "" {
		proxy, err := t.n.tcp.Proxy(r)
		if err != nil {
			return nil, err
		}
		if proxy == nil {
			if t.plugin != "" {
				return t.n.public.Transport.RoundTrip(r)
			}
			if r.URL.Scheme == "https" && r.Method == http.MethodGet && r.Body == nil {
				resp, err := t.n.quic.RoundTrip(r)
				if err == nil || r.Context().Err() != nil {
					return resp, err
				}
				// A GET with no response bytes can safely use ordinary verified TLS.
			}
		}
	}
	return t.n.tcp.RoundTrip(r)
}
func (n *network) client(t task.Task) *http.Client {
	return &http.Client{Transport: taskTransport{n, t.HTTP3, t.PluginID}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if t.SameOriginOnly && len(via) > 0 && (via[0].URL.Scheme != r.URL.Scheme || !strings.EqualFold(via[0].URL.Host, r.URL.Host)) {
			return errors.New("订阅下载不允许跨站点重定向")
		}
		if len(via) >= 10 || r.URL.User != nil || len(via) > 0 && via[len(via)-1].URL.Scheme == "https" && r.URL.Scheme != "https" {
			return errors.New("不安全或过多的重定向")
		}
		r.Header.Del("Referer")
		return nil
	}}
}

// Reuse shared transports but bind the download policy to this task, including
// when media playlists introduce additional segment hosts.
type policyEngine struct {
	engine.Engine
	network *network
	media   bool
}

func (p policyEngine) Run(ctx context.Context, job engine.PreparedTask, report engine.Reporter) error {
	if job.Task.PluginID != "" && !p.network.allowed(job.Task.PluginID, job.Task.URL) {
		return engine.ProblemFor("auth", "插件已停用或资源不在授权域名内")
	}
	client := p.network.client(job.Task)
	if p.media {
		return media.New(client).Run(ctx, job, report)
	}
	return (&httpengine.Engine{Client: client}).Run(ctx, job, report)
}
