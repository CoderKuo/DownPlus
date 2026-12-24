package httpengine

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"downplus/internal/engine"
	"downplus/internal/task"
	"golang.org/x/net/http/httpproxy"
)

type manualProxy struct{ server, except string }
type proxyReader func() (manualProxy, error)
type routeKey struct{}
type routeObserver func(task.Route) error

var errProxyConfig = errors.New("代理设置不可用，请检查代理地址和端口")
var errProxyAuth = errors.New("代理需要身份验证（HTTP 407），请检查代理设置")

// Environment overrides are per protocol. Apply NO_PROXY even if the address
// itself came from Windows. A failed proxy is never retried as a direct request.
func proxySelector(env httpproxy.Config, read proxyReader) func(*http.Request) (*url.URL, error) {
	exclusions := httpproxy.Config{HTTPProxy: "http://proxy.invalid", HTTPSProxy: "http://proxy.invalid", NoProxy: env.NoProxy}
	useProxy := exclusions.ProxyFunc()
	return func(req *http.Request) (*url.URL, error) {
		choose := func(raw string, via task.Route) (*url.URL, error) {
			var proxy *url.URL
			if raw != "" {
				var err error
				proxy, err = parseProxy(raw)
				if err != nil {
					return nil, err
				}
			}
			if notify, ok := req.Context().Value(routeKey{}).(routeObserver); ok {
				if err := notify(via); err != nil {
					return nil, err
				}
			}
			return proxy, nil
		}
		if allowed, err := useProxy(req.URL); err != nil {
			return nil, errProxyConfig
		} else if allowed == nil {
			return choose("", task.Direct)
		}
		address := env.HTTPSProxy
		if req.URL.Scheme == "http" {
			address = env.HTTPProxy
			if address != "" && env.CGI {
				return nil, errProxyConfig
			}
		}
		if address != "" {
			return choose(address, task.EnvProxy)
		}
		cfg, err := read()
		if err != nil {
			return nil, errProxyConfig
		}
		if cfg.server != "" && !cfg.bypass(req.URL) {
			addr, err := cfg.address(req.URL.Scheme)
			if err != nil {
				return nil, err
			}
			if addr != "" {
				return choose(addr, task.SystemProxy)
			}
		}
		return choose("", task.Direct)
	}
}

func parseProxy(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errProxyConfig
	}
	if u.Port() != "" {
		if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
			return nil, errProxyConfig
		}
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		return u, nil
	}
	return nil, errProxyConfig
}

func (cfg manualProxy) address(scheme string) (string, error) {
	server := strings.TrimSpace(cfg.server)
	if !strings.Contains(server, "=") {
		return server, nil
	}
	for _, part := range strings.Split(server, ";") {
		key, addr, ok := strings.Cut(part, "=")
		if ok && strings.EqualFold(strings.TrimSpace(key), scheme) {
			if strings.TrimSpace(addr) == "" {
				return "", errProxyConfig
			}
			// https=host:port means HTTP CONNECT to that endpoint, not TLS to the proxy.
			return strings.TrimSpace(addr), nil
		}
	}
	return "", nil
}

func (cfg manualProxy) bypass(u *url.URL) bool {
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	ip := net.ParseIP(host)
	for _, entry := range strings.Split(cfg.except, ";") {
		pattern := strings.ToLower(strings.TrimSpace(entry))
		if pattern == "" {
			continue
		}
		if pattern == "<local>" {
			if ip == nil && !strings.Contains(host, ".") {
				return true
			}
			continue
		}
		if scheme, name, ok := strings.Cut(pattern, "://"); ok {
			if scheme != u.Scheme {
				continue
			}
			pattern = name
		}
		if ip != nil && strings.Contains(pattern, "/") {
			if _, block, err := net.ParseCIDR(pattern); err == nil && block.Contains(ip) {
				return true
			}
			continue
		}
		if name, p, err := net.SplitHostPort(pattern); err == nil {
			if p != port && p != "*" {
				continue
			}
			pattern = name
		}
		pattern = strings.Trim(pattern, "[]")
		if match, _ := path.Match(pattern, host); match {
			return true
		}
	}
	return false
}

func transportProxy(req *http.Request) (*url.URL, error) {
	return proxySelector(*httpproxy.FromEnvironment(), systemProxy)(req)
}

func checkTunnel(_ context.Context, _ *url.URL, _ *http.Request, r *http.Response) error {
	if r.StatusCode == http.StatusProxyAuthRequired {
		return errProxyAuth
	}
	return nil
}

// Report the decision made by Transport for each hop, not the proxy address,
// which may contain a user name or password. Redirects inherit the context.
func (s *session) connection(ctx context.Context) context.Context {
	return context.WithValue(ctx, routeKey{}, routeObserver(func(route task.Route) error {
		return s.report(engine.Progress{Status: task.Connecting, Route: route, Downloaded: s.count, Total: s.total})
	}))
}
