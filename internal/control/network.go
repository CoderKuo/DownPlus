package control

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"downplus/internal/control/protocol"
	httpengine "downplus/internal/engine/http"
	"downplus/internal/task"
)

var errTarget = errors.New("仅允许公网 HTTP(S) 文件地址")

// IsGlobalUnicast alone includes private, benchmark and shared address space.
// Admit native IPv6 global unicast only, excluding tunnelling/translation ranges.
var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicIP(addr netip.Addr) bool {
	ip := addr.Unmap()
	if addr.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func publicHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		return publicIP(ip)
	}
	if !strings.Contains(host, ".") || strings.ContainsAny(host, "%:@[]/\\") || strings.Trim(host, "0123456789.") == "" {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home.arpa", ".lan", ".localdomain"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return true
}

func validURL(raw string) bool {
	if len(raw) == 0 || len(raw) > protocol.MaxURL {
		return false
	}
	u, err := task.ParseURL(raw)
	return err == nil && task.Protocol(raw) == "http" && allowedTarget(u)
}

func allowedTarget(u *url.URL) bool {
	return (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.Opaque == "" && publicHost(u.Hostname())
}

type resolveFunc func(context.Context, string, string) ([]netip.Addr, error)
type dialFunc func(context.Context, string, string) (net.Conn, error)

// Validate every DNS answer at the point of use. Pass a numeric address to the
// socket layer; the HTTP Host header and TLS server name stay with the URL.
func publicDial(resolve resolveFunc, dial dialFunc) dialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || !publicHost(host) {
			return nil, errTarget
		}
		ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		ips, err := resolve(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, errTarget
		}
		local, err := net.InterfaceAddrs()
		if err != nil {
			return nil, errTarget
		}
		for _, ip := range ips {
			if !publicIP(ip) {
				return nil, errTarget
			}
			for _, a := range local {
				if nic, ok := a.(*net.IPNet); ok && nic.IP.Equal(net.IP(ip.AsSlice())) {
					return nil, errTarget
				}
			}
		}
		for _, ip := range ips {
			var conn net.Conn
			conn, err = dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if err == nil {
				return conn, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		return nil, err
	}
}

type guardedTransport struct {
	*http.Transport
	budget *httpengine.HostBudget
}

func (t guardedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !allowedTarget(r.URL) || (r.Method != http.MethodHead && r.Method != http.MethodGet) || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
		return nil, errTarget
	}
	return t.budget.WithSlot(r, t.Transport.RoundTrip)
}

// DownloadClient restricts downloads to public HTTP(S). A system proxy or a second
// transport (e.g. HTTP/3) would resolve again outside the approved dial path.
func DownloadClient() *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		DialContext:       publicDial(net.DefaultResolver.LookupNetIP, dialer.DialContext),
		ForceAttemptHTTP2: true, DisableCompression: true,
		MaxConnsPerHost: task.MaxHTTPConnections, MaxIdleConns: 32, IdleConnTimeout: 45 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second, TLSHandshakeTimeout: 10 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	}
	return &http.Client{Transport: guardedTransport{tr, &httpengine.HostBudget{}}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 8 || !allowedTarget(r.URL) || len(via) > 0 && via[len(via)-1].URL.Scheme == "https" && r.URL.Scheme != "https" {
			return errTarget
		}
		r.Header.Del("Referer")
		return nil
	}}
}
