// Package proxyutil provides shared proxy URL construction and http.Transport helpers.
package proxyutil

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
)

// Config holds the proxy configuration fields needed to build a proxy URL or Transport.
type Config struct {
	Enabled  bool
	Protocol string // "http", "https", "socks5"; empty defaults to "http"
	Host     string
	Port     string
	Username string
	Password string
	Bypass   string // semicolon-separated bypass list
}

// Normalized lowercases the scheme, trims host/port (stripping outer IPv6
// brackets), and maps socks5h → socks5.
// Disabled configs keep their fields so callers can persist a draft.
func (c Config) Normalized() Config {
	c.Protocol = strings.ToLower(strings.TrimSpace(c.Protocol))
	switch c.Protocol {
	case "https":
	case "socks5", "socks5h":
		c.Protocol = "socks5"
	default:
		c.Protocol = "http"
	}
	c.Host = strings.Trim(strings.TrimSpace(c.Host), "[]")
	c.Port = strings.TrimSpace(c.Port)
	c.Username = strings.TrimSpace(c.Username)
	c.Bypass = strings.TrimSpace(c.Bypass)
	return c
}

// EnabledNormalized returns a zero Config when disabled so identical
// "off" settings compare equal.
func EnabledNormalized(c Config) Config {
	if !c.Enabled {
		return Config{}
	}
	return c.Normalized()
}

// HostPort returns the canonical host:port (with IPv6 brackets when needed).
// Returns "" if Host or Port is empty.
func (c Config) HostPort() string {
	c = c.Normalized()
	if c.Host == "" || c.Port == "" {
		return ""
	}
	return net.JoinHostPort(c.Host, c.Port)
}

// Summary returns a redacted single-line description of c safe for logs.
// Credentials (username/password) are never included.
func (c Config) Summary() string {
	if !c.Enabled {
		return "enabled=false"
	}
	n := c.Normalized()
	hp := n.HostPort()
	if hp == "" {
		hp = "<empty>"
	}
	hasAuth := n.Username != "" || n.Password != ""
	bypass := n.Bypass
	if bypass == "" {
		bypass = "<none>"
	}
	return fmt.Sprintf("enabled=true protocol=%s addr=%s auth=%t bypass=%q", n.Protocol, hp, hasAuth, bypass)
}

// RedactedURL returns u without credentials so it is safe to log.
func RedactedURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	cloned := *u
	cloned.User = nil
	return cloned.String()
}

// ProxyURL builds the full proxy URL string, e.g. "socks5://user:pass@host:port".
// Returns "" if Host or Port is empty.
func (c Config) ProxyURL() string {
	c = c.Normalized()
	hostPort := c.HostPort()
	if hostPort == "" {
		return ""
	}
	scheme := c.Protocol
	if scheme == "" {
		scheme = "http"
	}
	if c.Username != "" || c.Password != "" {
		var user *url.Userinfo
		if c.Password != "" {
			user = url.UserPassword(c.Username, c.Password)
		} else {
			user = url.User(c.Username)
		}
		return fmt.Sprintf("%s://%s@%s", scheme, user.String(), hostPort)
	}
	return fmt.Sprintf("%s://%s", scheme, hostPort)
}

// ShouldBypass returns true if the given host matches the bypass list.
func (c Config) ShouldBypass(host string) bool {
	if c.Bypass == "" {
		return false
	}
	h := strings.TrimSpace(strings.ToLower(host))
	// strip port
	if hp, _, err := net.SplitHostPort(h); err == nil {
		h = hp
	}
	h = strings.Trim(h, "[]")
	for _, pattern := range strings.FieldsFunc(c.Bypass, func(r rune) bool {
		return r == ';' || r == ',' || r == '\n' || r == '\r'
	}) {
		pattern = strings.TrimSpace(strings.ToLower(pattern))
		if pattern == "" {
			continue
		}
		if matchBypass(h, pattern) {
			return true
		}
	}
	return false
}

// matchBypass checks if host matches a bypass pattern (supports * wildcards,
// leading-dot domain suffixes like ".corp.local", and CIDR ranges like "10.0.0.0/8").
func matchBypass(host, pattern string) bool {
	if pattern == "*" {
		return true
	}
	if strings.Contains(pattern, "/") {
		if _, network, err := net.ParseCIDR(pattern); err == nil {
			if ip := net.ParseIP(host); ip != nil {
				return network.Contains(ip)
			}
		}
	}
	if strings.HasPrefix(pattern, ".") {
		return strings.HasSuffix(host, pattern) || host == strings.TrimPrefix(pattern, ".")
	}
	// Simple wildcard: "*.example.com" or "10.*"
	if strings.Contains(pattern, "*") {
		parts := strings.SplitN(pattern, "*", 2)
		if len(parts) == 2 {
			return len(host) >= len(parts[0])+len(parts[1]) &&
				strings.HasPrefix(host, parts[0]) &&
				strings.HasSuffix(host, parts[1])
		}
	}
	return host == pattern
}

// ProxyFunc returns an http.Transport-compatible proxy function.
// For HTTP/HTTPS proxies it returns a standard URL-based proxy.
// For SOCKS5 it also returns a URL-based proxy (Go 1.16+ supports socks5:// in http.Transport.Proxy).
func (c Config) ProxyFunc() func(*http.Request) (*url.URL, error) {
	rawURL := c.ProxyURL()
	if rawURL == "" {
		return nil
	}
	proxyURL, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		if c.ShouldBypass(req.URL.Host) {
			return nil, nil
		}
		return proxyURL, nil
	}
}

// SOCKS5DialContext returns a context-aware Dial function for SOCKS5 proxies,
// respecting ShouldBypass. Returns nil if the config is disabled, not SOCKS5,
// or missing host/port.
func (c Config) SOCKS5DialContext() (func(ctx context.Context, network, addr string) (net.Conn, error), error) {
	if !c.Enabled {
		return nil, nil
	}
	c = c.Normalized()
	hostPort := c.HostPort()
	if c.Protocol != "socks5" || hostPort == "" {
		return nil, nil
	}
	var auth *proxy.Auth
	if c.Username != "" || c.Password != "" {
		auth = &proxy.Auth{User: c.Username, Password: c.Password}
	}
	baseDialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	dialer, err := proxy.SOCKS5("tcp", hostPort, auth, baseDialer)
	if err != nil {
		return nil, err
	}
	ctxDialer, hasCtx := dialer.(proxy.ContextDialer)
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if c.ShouldBypass(addr) {
			return baseDialer.DialContext(ctx, network, addr)
		}
		if hasCtx {
			return ctxDialer.DialContext(ctx, network, addr)
		}
		return dialer.Dial(network, addr)
	}, nil
}

// EnvVars returns standard proxy environment variables for subprocess execution
// when the proxy is enabled and has a valid host/port. Always merges local
// loopback entries into NO_PROXY so subprocesses accessing local services do
// not loop through the proxy. Returns nil when disabled or incomplete.
func (c Config) EnvVars() map[string]string {
	if !c.Enabled {
		return nil
	}
	rawURL := c.ProxyURL()
	if rawURL == "" {
		return nil
	}
	noProxy := BuildNoProxy(c.Bypass)
	return map[string]string{
		"HTTP_PROXY":  rawURL,
		"HTTPS_PROXY": rawURL,
		"ALL_PROXY":   rawURL,
		"http_proxy":  rawURL,
		"https_proxy": rawURL,
		"all_proxy":   rawURL,
		"NO_PROXY":    noProxy,
		"no_proxy":    noProxy,
	}
}

// BuildNoProxy normalizes a bypass string (semicolon-, comma-, or newline-separated)
// into a deduplicated comma-separated NO_PROXY value, always merging local loopback
// addresses so child processes accessing local services do not loop through the proxy.
func BuildNoProxy(bypass string) string {
	defaults := []string{"localhost", "127.0.0.1", "::1"}
	seen := make(map[string]struct{}, len(defaults)+8)
	out := make([]string, 0, len(defaults)+8)
	add := func(item string) {
		item = strings.TrimSpace(item)
		if item == "" {
			return
		}
		key := strings.ToLower(item)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	for _, raw := range strings.FieldsFunc(bypass, func(r rune) bool {
		return r == ';' || r == ',' || r == '\n' || r == '\r'
	}) {
		add(raw)
	}
	for _, def := range defaults {
		add(def)
	}
	return strings.Join(out, ",")
}

var proxyEnvOrder = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY",
	"http_proxy", "https_proxy", "all_proxy",
	"NO_PROXY", "no_proxy",
}

var proxyEnvKeysUpper = map[string]struct{}{
	"HTTP_PROXY":  {},
	"HTTPS_PROXY": {},
	"ALL_PROXY":   {},
	"NO_PROXY":    {},
}

// ApplyEnv returns a copy of base with proxy environment variables set (or
// replaced, matching case-insensitively for Windows compatibility) when c is
// enabled. If c is disabled or incomplete, base is returned unchanged.
func ApplyEnv(base []string, c Config) []string {
	vars := c.EnvVars()
	if len(vars) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(vars))
	for _, entry := range base {
		if idx := strings.IndexByte(entry, '='); idx > 0 {
			if _, override := proxyEnvKeysUpper[strings.ToUpper(entry[:idx])]; override {
				continue
			}
		}
		out = append(out, entry)
	}
	for _, k := range proxyEnvOrder {
		if v, ok := vars[k]; ok {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// DynamicProxy holds a mutable Config for long-lived HTTP/WebSocket transports.
type DynamicProxy struct {
	mu        sync.RWMutex
	cfg       Config
	parsedURL *url.URL
}

// Set replaces the active proxy configuration (normalized; disabled configs zero out).
// Returns true if the effective configuration changed.
func (d *DynamicProxy) Set(c Config) bool {
	c = EnabledNormalized(c)
	var parsed *url.URL
	if c.Enabled {
		if rawURL := c.ProxyURL(); rawURL != "" {
			if u, err := url.Parse(rawURL); err == nil {
				parsed = u
			}
		}
	}
	d.mu.Lock()
	changed := d.cfg != c
	d.cfg = c
	d.parsedURL = parsed
	d.mu.Unlock()
	return changed
}

// Get returns a snapshot of the active proxy configuration.
func (d *DynamicProxy) Get() Config {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.cfg
}

// ProxyFunc resolves the proxy URL for req using the active config, falling back
// to http.ProxyFromEnvironment when disabled.
func (d *DynamicProxy) ProxyFunc(req *http.Request) (*url.URL, error) {
	u, _, err := d.ResolveProxy(req)
	return u, err
}

// ResolveProxy resolves the proxy URL for req using a single atomic snapshot
// of the active config and reports the decision source:
// "configured", "bypass", "env", or "direct" (or "" for a nil request/URL).
func (d *DynamicProxy) ResolveProxy(req *http.Request) (*url.URL, string, error) {
	if req == nil || req.URL == nil {
		return nil, "", nil
	}
	d.mu.RLock()
	pc := d.cfg
	parsed := d.parsedURL
	d.mu.RUnlock()
	if pc.Enabled && parsed != nil {
		if pc.ShouldBypass(req.URL.Host) {
			return nil, "bypass", nil
		}
		return parsed, "configured", nil
	}
	u, err := http.ProxyFromEnvironment(req)
	if err != nil {
		return nil, "env", err
	}
	if u != nil {
		return u, "env", nil
	}
	return nil, "direct", nil
}

// WebSocketProxyConfig returns the Proxy function and optional SOCKS5 NetDialContext
// for a gorilla/websocket Dialer. gorilla/websocket does not natively support
// socks5:// URLs in Dialer.Proxy, so SOCKS5 is wired via NetDialContext instead.
func (d *DynamicProxy) WebSocketProxyConfig() (
	proxyFn func(*http.Request) (*url.URL, error),
	netDialContext func(ctx context.Context, network, addr string) (net.Conn, error),
) {
	pc := d.Get()
	if !pc.Enabled || pc.ProxyURL() == "" {
		return http.ProxyFromEnvironment, nil
	}
	if pc.Protocol == "socks5" {
		if dialFn, err := pc.SOCKS5DialContext(); err == nil && dialFn != nil {
			return nil, dialFn
		}
	}
	return pc.ProxyFunc(), nil
}

// WrapTransport sets the Proxy field on an existing *http.Transport.
// For SOCKS5, it configures DialContext via golang.org/x/net/proxy so context
// timeouts and cancellations are honored.
func WrapTransport(t *http.Transport, c Config) {
	_ = ApplyToTransport(t, c)
}

// ApplyToTransport is WrapTransport with a setup error (empty host/port or SOCKS5 dialer).
func ApplyToTransport(t *http.Transport, c Config) error {
	if t == nil {
		return fmt.Errorf("nil transport")
	}
	if !c.Enabled {
		return nil
	}
	c = c.Normalized()
	if c.HostPort() == "" {
		return fmt.Errorf("proxy host and port are required")
	}

	if c.Protocol == "socks5" {
		dialFn, err := c.SOCKS5DialContext()
		if err != nil {
			return err
		}
		t.DialContext = dialFn
		t.Dial = nil
		t.Proxy = nil
		return nil
	}

	t.Proxy = c.ProxyFunc()
	return nil
}
