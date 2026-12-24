package control

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

var errShareServiceTarget = errors.New("分享服务仅允许 HTTPS 公网源或数字回环 HTTP 源")

type shareServiceTransport struct{ *http.Transport }

func loopbackHTTP(u *url.URL) bool {
	if u == nil || u.Scheme != "http" {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return err == nil && ip.IsLoopback()
}

func allowedShareServiceTarget(u *url.URL) bool {
	return loopbackHTTP(u) || u != nil && u.Scheme == "https" && allowedTarget(u)
}

func (t shareServiceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !allowedShareServiceTarget(r.URL) || r.URL.User != nil ||
		(r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodDelete) ||
		r.Header.Get("Cookie") != "" || r.Header.Get("Content-Encoding") != "" {
		return nil, errShareServiceTarget
	}
	return t.Transport.RoundTrip(r)
}

// ShareServiceClient pins public DNS answers, disallows proxies and redirects,
// and permits plain HTTP only to a numeric loopback address for local services.
func ShareServiceClient() *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	dialPublic := publicDial(net.DefaultResolver.LookupNetIP, dialer.DialContext)
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return nil, errShareServiceTarget
			}
			if ip, err := netip.ParseAddr(host); err == nil && ip.IsLoopback() {
				return dialer.DialContext(ctx, network, address)
			}
			return dialPublic(ctx, network, address)
		},
		ForceAttemptHTTP2: true, DisableCompression: true,
		MaxConnsPerHost: 4, MaxIdleConns: 8, IdleConnTimeout: 15 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second, TLSHandshakeTimeout: 8 * time.Second,
		MaxResponseHeaderBytes: 16 << 10,
	}
	return &http.Client{
		Transport: shareServiceTransport{tr}, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
