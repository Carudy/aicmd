// Package netproxy lets a config file name the HTTP proxy for PAI's own
// outbound calls, instead of relying on HTTPS_PROXY being in the environment the
// process happened to start with. It is a leaf package: every HTTP client in PAI
// (provider, web search, papersearch, custom tools, upgrade) builds its
// transport through it, so one setting reaches all of them.
//
// An unset setting leaves the stdlib behaviour (proxy from environment). A set
// one is used for every host except localhost and loopback addresses: `pai conn`
// and local serve/admin traffic must never be sent to a proxy.
package netproxy

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var current atomic.Pointer[url.URL]

// Set installs the proxy for outbound requests. Empty (or "direct"/"none")
// means no explicit proxy: proxy-from-environment applies as before. Accepted
// schemes: http, https, socks5, socks5h.
func Set(raw string) error {
	raw = strings.TrimSpace(raw)
	switch strings.ToLower(raw) {
	case "", "direct", "none", "off":
		current.Store(nil)
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("http_proxy %q: %w", raw, err)
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return fmt.Errorf("http_proxy %q: scheme must be http, https or socks5", raw)
	}
	if u.Host == "" {
		return fmt.Errorf("http_proxy %q: missing host", raw)
	}
	current.Store(u)
	return nil
}

// Proxy is the current explicit proxy URL, or nil.
func Proxy() *url.URL { return current.Load() }

// ProxyFunc is the http.Transport Proxy hook every client uses. Loopback and
// localhost requests bypass the explicit proxy; everything else takes it, or
// falls back to the environment when none is configured.
func ProxyFunc(req *http.Request) (*url.URL, error) {
	p := current.Load()
	if p == nil {
		return http.ProxyFromEnvironment(req)
	}
	if isLoopback(req.URL.Hostname()) {
		return nil, nil
	}
	return p, nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// Transport returns a transport with the stdlib defaults and the proxy hook
// installed. The result is shared: callers that need other budgets should clone
// it and adjust the clone.
var (
	baseOnce sync.Once
	base     *http.Transport
)

func Transport() *http.Transport {
	baseOnce.Do(func() {
		t, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			base = &http.Transport{Proxy: ProxyFunc}
			return
		}
		base = t.Clone()
		base.Proxy = ProxyFunc
	})
	return base
}

// CloneTransport returns an independent transport with the proxy installed,
// for a client that wants its own timeouts.
func CloneTransport() *http.Transport { return Transport().Clone() }

// Client returns an http.Client with the given timeout that uses the proxy hook.
func Client(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: CloneTransport()}
}
