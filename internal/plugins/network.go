package plugins

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"time"
	"unicode/utf8"
)

const maxBody = 512 << 10

var specialNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicIP(ip netip.Addr) bool {
	if ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, p := range specialNetworks {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// DNS is resolved once per connection. Reject mixed private/public answers and
// dial a checked literal IP while TLS still authenticates the original hostname.
func (p Permissions) dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || !slices.Contains(p.Network, host) {
		return nil, ErrDenied
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
	if err != nil || len(ips) == 0 || len(ips) > 32 {
		return nil, ErrDenied
	}
	for _, ip := range ips {
		if !publicIP(ip) {
			return nil, ErrDenied
		}
	}
	d := net.Dialer{Timeout: 1500 * time.Millisecond}
	for _, ip := range ips {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		c, e := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if e == nil {
			return c, nil
		}
	}
	return nil, ErrRuntime
}

// The worker has no direct networking. Only this broker, holding the parent's
// original grant, can issue anonymous GETs. Ignore proxy env and disable jars.
type networkBroker struct {
	grant     Permissions
	transport http.RoundTripper
}

func newNetworkBroker(p Permissions) networkBroker {
	return networkBroker{grant: p, transport: &http.Transport{
		DialContext: p.dial, DisableKeepAlives: true, DisableCompression: true,
		MaxResponseHeaderBytes: 32 << 10, TLSHandshakeTimeout: 2 * time.Second,
	}}
}

func (b networkBroker) get(ctx context.Context, raw string) (string, error) {
	u, ok := secureURL(raw)
	if !ok || !slices.Contains(b.grant.Network, u.Host) || b.transport == nil {
		return "", ErrDenied
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", ErrDenied
	}
	client := &http.Client{Transport: b.transport, Timeout: 4 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || !b.grant.allows(r.URL.String()) {
			return ErrDenied
		}
		r.Header.Del("Referer")
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		return "", ErrRuntime
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 || res.ContentLength > maxBody {
		return "", ErrRuntime
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil || len(body) > maxBody || !utf8.Valid(body) {
		return "", ErrLimit
	}
	return string(body), nil
}
