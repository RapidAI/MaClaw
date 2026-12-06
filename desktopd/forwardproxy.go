package desktopd

import (
	"bufio"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// forwardproxy.go implements a small authenticated outbound forward proxy
// inside desktopd (env: DESKTOPD_PROXY=1, DESKTOPD_PROXY_ADDR, see main.go)
// so other MaClaw hosts — typically in mainland China — can egress through
// this desktopd host: docker pull, image builds and ad-hoc tool HTTP. It
// speaks HTTP CONNECT (tunnels; what dockerd, docker build and curl use for
// HTTPS targets) and plain HTTP proxying for absolute-form http:// targets.
// Absolute-form https:// requests are refused: an egress proxy must not
// terminate someone else's TLS, and mainstream clients CONNECT instead.
//
// Every request must present the proxy key
//   Authorization: Bearer <key>        (Go clients, this project's tooling)
//   Proxy-Authorization: Basic user:<key>  (dockerd/curl from proxy URLs)
// A token wrong by even one byte gets 407. The proxy refuses to tunnel to
// loopback, link-local, RFC1918, CGNAT or cloud-metadata destinations: those
// belong to the consumers' own network and must be reached directly, not
// through an overseas relay. Hostnames are resolved here and refused when any
// resolved address is private, so a rebinding or LAN-aliasing name cannot be
// smuggled through.

// ProxyConfig is the proxy server configuration main.go assembles from env.
type ProxyConfig struct {
	Addr string // listen address, e.g. ":18082"
	// Addrs, when non-empty, is the whole listen set. Addr is ignored.
	// One process, one mode table, one http.Server. The legacy docker0
	// gateway and both isolation gateways share that server. An empty
	// Addrs keeps today's single Addr listen, including Addr "".
	Addrs []string
	Token string // required key for every proxied connection
	// Anonymous skips the key check. Only for listeners bound to a private
	// interface (the docker bridge gateway): every container on this Docker
	// host can then use the proxy without holding a key. main.go validates
	// the bind address before starting such a listener.
	Anonymous bool
	// Upstream chains the listener to another forward proxy, e.g. a desktopd
	// abroad (DESKTOPD_UPSTREAM_PROXY). Mainland hosts use this so their
	// containers egress through the overseas proxy without holding its key.
	// Empty means this listener is the terminal egress and dials targets
	// directly.
	Upstream string
	// TLSCert and TLSKey wrap the listener in TLS when set. Mainland consumers
	// then reach the proxy with an https:// proxy URL: the CONNECT request
	// and its key cross the internet inside TLS, which also stops
	// connection resets that plaintext CONNECT lines attract on the
	// mainland side.
	TLSCert string
	TLSKey  string
	// Keys resolves the key per request when set (the admin panel's
	// file-backed key source): replacing the key in the panel takes effect on
	// the next connection without a restart. nil keeps the static Token.
	Keys *ProxyKeySource
	// Upstreams resolves the chained upstream per connection when set (the
	// panel's egress config): pointing the chain at a new proxy takes effect
	// on the next connection. nil keeps the static Upstream.
	Upstreams *EgressSource
	// DirectSuffixes are domain suffixes dialed directly instead of through
	// Upstream. A mainland host lists names the overseas relay times out on
	// (or should not carry). Empty means no bypass. ParseDirectSuffixes
	// supplies the built-in default when DESKTOPD_PROXY_DIRECT is unset.
	DirectSuffixes []string
	// Modes, when set, picks the route per desktop container by the
	// connection's source IP (proxymode.go): proxy, direct or smart. Only the
	// anonymous bridge listener desktops use sets it. nil keeps the
	// host-wide behavior (DirectSuffixes only).
	Modes *ProxyModeStore
}

// DefaultForwardProxyAddr is the default proxy port. 18081 is the admin API;
// 18082 is the next port so an operator can firewall the two independently.
const DefaultForwardProxyAddr = ":18082"

// ProxyRouteKey names the desktop a listener's traffic belongs to. A
// listener with a key routes by that desktop instead of by the address the
// connection comes from: a bot that shares its owner's container needs
// such a listener, because its address is the account's address.
type ProxyRouteKey struct {
	// TenantID is the tenant the desktop belongs to.
	TenantID string
	// UserID is the desktop user: the account's own, or the bot's own
	// desktop user for an isolated bot.
	UserID string
}

// proxyRouteOwnerKey carries the listener's desktop from the accepted
// connection into the request that serves it.
type proxyRouteOwnerKey struct{}

// errProxyAddrInUse is returned when a listen address is already served by
// this proxy. A bot's own entry must not share a port with another bot, so
// the caller takes the next free port instead.
var errProxyAddrInUse = errors.New("forward proxy address is already in use")

// addressInUse reports whether a bind failed because the address is taken.
// Linux reports EADDRINUSE (98); Windows reports WSAEADDRINUSE (10048),
// which Go's syscall package does not name EADDRINUSE, so the number is
// checked as well.
func addressInUse(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return errno == syscall.EADDRINUSE || errno == 10048
}

// routeListener is a listener that knows which desktop the traffic on it
// belongs to. The connections it accepts carry that key.
type routeListener struct {
	net.Listener
	key ProxyRouteKey
}

func (l *routeListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &routeConn{Conn: conn, key: l.key}, nil
}

// routeConn is one connection of a route listener. It carries the desktop
// the traffic belongs to.
type routeConn struct {
	net.Conn
	key ProxyRouteKey
}

// tunnelPeer is the client of one open tunnel: the address it came from
// and the desktop it belongs to.
type tunnelPeer struct {
	IP  string
	Key ProxyRouteKey
}

// ForwardProxy is one desktopd's outbound proxy server.
type ForwardProxy struct {
	cfg       ProxyConfig
	transport *http.Transport
	server    *http.Server
	listener  net.Listener // listeners[0]; tests dial this
	listeners []net.Listener
	// dialHook lets tests inject a permissive dialer: loopback targets hit
	// the public-only guard, which a test tunnel needs to bypass.
	dialHook func(ctx context.Context, address string) (net.Conn, error)
	// retryWait, when set, replaces the backoff sleep between upstream
	// CONNECT attempts. Tests use it so a 502 retry does not wait.
	retryWait func(ctx context.Context, delay time.Duration) error
	direct    []string

	mu sync.Mutex
	// tunnel maps each open CONNECT client to the desktop it belongs to, so
	// a route switch can drop exactly that desktop's tunnels.
	tunnel map[net.Conn]tunnelPeer
}

// NewForwardProxy builds a proxy server. It does not listen yet; call Start.
func NewForwardProxy(cfg ProxyConfig) *ForwardProxy {
	p := &ForwardProxy{cfg: cfg, tunnel: map[net.Conn]tunnelPeer{}, direct: normalizeDirectSuffixes(cfg.DirectSuffixes)}
	cfg.Modes.attach(p)
	p.transport = &http.Transport{
		// Proxy resolves per request: nil unless chained upstream, and the
		// panel can repoint it between requests. dialVerified resolves each
		// target here and only dials public addresses. Names on the direct
		// list skip the upstream the same way CONNECT does.
		DialContext:           p.dialVerified,
		Proxy:                 p.proxyForRequest,
		ResponseHeaderTimeout: 2 * time.Minute,
		IdleConnTimeout:       90 * time.Second,
		DisableKeepAlives:     false,
	}
	return p
}

// Start binds the listener and serves until Stop or ctx cancellation.
func (p *ForwardProxy) Start(ctx context.Context) error {
	if _, ok := p.currentKey(); !ok {
		return fmt.Errorf("forward proxy requires a key")
	}
	// The static upstream must parse before anything depends on this
	// listener. A broken panel file is NOT fatal: the panel itself heals it
	// (the egress source denies loudly until then), so a restart is never
	// required to recover.
	if p.cfg.Upstream != "" {
		if _, err := parseUpstreamURL(p.cfg.Upstream); err != nil {
			return fmt.Errorf("DESKTOPD_UPSTREAM_PROXY: %w", err)
		}
	}
	addrs := p.listenAddrs()
	var opened []net.Listener
	for _, addr := range addrs {
		ln, err := p.listenOne(addr)
		if err != nil {
			for _, prev := range opened {
				_ = prev.Close()
			}
			return err
		}
		opened = append(opened, ln)
	}
	server := &http.Server{
		Handler: p,
		// A listener that belongs to one desktop carries that desktop
		// into the request, so the route is decided by the desktop and
		// not by the address the connection comes from.
		ConnContext: p.connContext,
		// The CONNECT header carries target and auth; a cold-region client
		// still gets a bounded wait, after which the connection is closed.
		ReadHeaderTimeout: 30 * time.Second,
		// Registry layer uploads can take minutes; do not cut idle tunnels.
		IdleTimeout: 30 * time.Minute,
	}
	p.mu.Lock()
	p.server = server
	p.listeners = opened
	if len(opened) > 0 {
		p.listener = opened[0]
	}
	p.mu.Unlock()
	go func() {
		<-ctx.Done()
		_ = p.Stop()
	}()
	for _, ln := range opened {
		ln := ln
		go func() {
			// Serve from the local capture: Stop nils p.server and a late
			// read of the field would dereference nil. Closing one listener
			// (the legacy gateway) must not log as a crash.
			if err := server.Serve(ln); err != nil && !proxyServeExpected(err) {
				log.Printf("[desktopd-proxy] serve error: %v", err)
			}
		}()
	}
	if len(p.direct) > 0 {
		log.Printf("[desktopd-proxy] direct connect suffixes: %s", strings.Join(p.direct, ","))
	}
	log.Printf("[desktopd-proxy] forward proxy listening on %s", strings.Join(addrs, ","))
	return nil
}

// listenAddrs is Addrs when the caller set a list, otherwise the single Addr.
// Order is kept. A repeated concrete host:port is dropped. Port 0 is not a
// duplicate: each listen is a distinct ephemeral socket.
func (p *ForwardProxy) listenAddrs() []string {
	raw := p.cfg.Addrs
	if len(raw) == 0 {
		return []string{p.cfg.Addr}
	}
	seen := map[string]bool{}
	var out []string
	for _, addr := range raw {
		_, port, err := net.SplitHostPort(addr)
		if err == nil && port == "0" {
			out = append(out, addr)
			continue
		}
		if seen[addr] {
			continue
		}
		seen[addr] = true
		out = append(out, addr)
	}
	return out
}

// listenOne binds one address and wraps it in TLS when the config has a pair.
func (p *ForwardProxy) listenOne(addr string) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	if p.cfg.TLSCert == "" && p.cfg.TLSKey == "" {
		return ln, nil
	}
	if p.cfg.TLSCert == "" || p.cfg.TLSKey == "" {
		_ = ln.Close()
		return nil, fmt.Errorf("forward proxy TLS needs both certificate and key")
	}
	cert, err := tls.LoadX509KeyPair(p.cfg.TLSCert, p.cfg.TLSKey)
	if err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("forward proxy TLS certificate: %w", err)
	}
	return tls.NewListener(ln, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}), nil
}

// proxyServeExpected is a closed listener, not a serve failure. DropListener
// closes only the legacy socket; Server.Close closes every socket.
func proxyServeExpected(err error) bool {
	if err == nil || errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return true
	}
	return strings.Contains(err.Error(), "use of closed network connection")
}

// HasListener reports whether addr is one of this proxy's bound sockets.
// The comparison is Listener.Addr().String(), which for 172.17.0.1:18083
// is that same host:port.
func (p *ForwardProxy) HasListener(addr string) bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hasListenerLocked(addr)
}

func (p *ForwardProxy) hasListenerLocked(addr string) bool {
	for _, ln := range p.listeners {
		if ln != nil && ln.Addr() != nil && ln.Addr().String() == addr {
			return true
		}
	}
	return false
}

// DropListener closes only the socket bound to addr. It does not
// Server.Close: the other gateways keep serving. A missing addr is a no-op.
func (p *ForwardProxy) DropListener(addr string) {
	if p == nil || addr == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var kept []net.Listener
	for _, ln := range p.listeners {
		if ln != nil && ln.Addr() != nil && ln.Addr().String() == addr {
			_ = ln.Close()
			if p.listener == ln {
				p.listener = nil
			}
			continue
		}
		kept = append(kept, ln)
	}
	p.listeners = kept
	if p.listener == nil && len(kept) > 0 {
		p.listener = kept[0]
	}
}

// AddListener binds addr on the already-started server and serves it.
// An address that is already bound is left alone. The caller uses this
// to bring the legacy gateway back when a running container is pending again.
func (p *ForwardProxy) AddListener(addr string) error {
	if p == nil || strings.TrimSpace(addr) == "" {
		return fmt.Errorf("forward proxy listen address is empty")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hasListenerLocked(addr) {
		return nil
	}
	if p.server == nil {
		return fmt.Errorf("forward proxy is not started")
	}
	ln, err := p.listenOne(addr)
	if err != nil {
		return err
	}
	p.listeners = append(p.listeners, ln)
	if p.listener == nil {
		p.listener = ln
	}
	server := p.server
	go func() {
		if err := server.Serve(ln); err != nil && !proxyServeExpected(err) {
			log.Printf("[desktopd-proxy] serve error: %v", err)
		}
	}()
	return nil
}

// AddRouteListener binds addr on the already-started server and serves it
// for one desktop: the traffic on that port is routed by that desktop's
// route, not by the address it comes from.
//
// A bot that drives a display inside its owner's container needs such a
// port of its own: its traffic leaves the machine with the account's,
// and only a port of its own tells the proxy which route to use. An
// address this proxy already serves is refused, so two bots can never
// end up sharing one entry.
func (p *ForwardProxy) AddRouteListener(addr string, key ProxyRouteKey) (string, error) {
	if p == nil || strings.TrimSpace(addr) == "" {
		return "", fmt.Errorf("forward proxy listen address is empty")
	}
	if strings.TrimSpace(key.TenantID) == "" || strings.TrimSpace(key.UserID) == "" {
		return "", fmt.Errorf("forward proxy route key is empty")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hasListenerLocked(addr) {
		return "", fmt.Errorf("%w: %s", errProxyAddrInUse, addr)
	}
	if p.server == nil {
		return "", fmt.Errorf("forward proxy is not started")
	}
	ln, err := p.listenOne(addr)
	if err != nil {
		if addressInUse(err) {
			// Something else on this host holds the port. The caller
			// takes the next free one instead of giving the bot up.
			return "", fmt.Errorf("%w: %s", errProxyAddrInUse, addr)
		}
		return "", err
	}
	route := &routeListener{Listener: ln, key: key}
	p.listeners = append(p.listeners, ln)
	if p.listener == nil {
		p.listener = ln
	}
	server := p.server
	go func() {
		if err := server.Serve(route); err != nil && !proxyServeExpected(err) {
			log.Printf("[desktopd-proxy] serve error: %v", err)
		}
	}()
	// The bound address is the one to use: a port of 0 is a free port
	// the kernel picked, and the caller has to tell that to the bot.
	return ln.Addr().String(), nil
}

// Listening reports whether the proxy serves requests.
func (p *ForwardProxy) Listening() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.server != nil
}

// connContext puts the listener's desktop into the request context.
func (p *ForwardProxy) connContext(ctx context.Context, c net.Conn) context.Context {
	conn, ok := c.(*routeConn)
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, proxyRouteOwnerKey{}, conn.key)
}

// Stop closes the listener and every still-open tunnel.
func (p *ForwardProxy) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	var first error
	if p.server != nil {
		first = p.server.Close()
		p.server = nil
	}
	for conn := range p.tunnel {
		_ = conn.Close()
	}
	p.tunnel = map[net.Conn]tunnelPeer{}
	return first
}

func (p *ForwardProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.authOK(r) {
		w.Header().Set("Proxy-Authenticate", `Bearer realm="desktopd forward proxy"`)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	}
	if r.Method == http.MethodConnect {
		p.serveConnect(w, r)
		return
	}
	// Absolute-form request: GET http://example.com/... HTTP/1.1.
	p.serveHTTPProxy(w, r)
}

// currentKey resolves the key for one request: the panel-backed source wins
// when configured, the static cfg.Token otherwise. Anonymous listeners skip
// key checks entirely.
func (p *ForwardProxy) currentKey() (string, bool) {
	if p.cfg.Anonymous {
		return "anonymous", true
	}
	if p.cfg.Keys != nil {
		key, _, err := p.cfg.Keys.Get()
		if err != nil {
			// Unreadable key file denies everything loudly (see proxytoken.go).
			log.Printf("[desktopd-proxy] proxy key unreadable: %v", err)
			return "", false
		}
		return key, key != ""
	}
	return p.cfg.Token, p.cfg.Token != ""
}

func (p *ForwardProxy) authOK(r *http.Request) bool {
	// Anonymous listeners (docker-bridge bound) answer without a key; main.go
	// refuses wildcard binds so they cannot become a public open relay.
	if p.cfg.Anonymous {
		return true
	}
	want, ok := p.currentKey()
	if !ok {
		return false
	}
	if got := strings.TrimSpace(r.Header.Get("Proxy-Authorization")); got != "" {
		scheme, value, hasValue := strings.Cut(got, " ")
		switch {
		case hasValue && strings.EqualFold(scheme, "Bearer"):
			return tokenMatches(want, strings.TrimSpace(value))
		case hasValue && strings.EqualFold(scheme, "Basic"):
			pass, err := basicPassword("Basic " + strings.TrimSpace(value))
			return err == nil && tokenMatches(want, pass)
		}
		return false
	}
	got := strings.TrimSpace(bearerToken(r))
	return got != "" && tokenMatches(want, got)
}

func tokenMatches(want, got string) bool {
	return len(got) == len(want) && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// basicPassword decodes "Basic <base64 user:pass>" into the password part.
func basicPassword(header string) (string, error) {
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(strings.TrimSpace(parts[0]), "Basic") {
		return "", fmt.Errorf("not basic auth")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(parts[1]))
	if err != nil {
		return "", err
	}
	_, pass, ok := strings.Cut(string(raw), ":")
	if !ok {
		return "", fmt.Errorf("basic credential has no password")
	}
	return pass, nil
}

// serveConnect answers CONNECT by dialing the target and splicing the two
// connections. A hijacked connection can no longer use http.ResponseWriter,
// so the 200 line is written by hand before the splice.
func (p *ForwardProxy) serveConnect(w http.ResponseWriter, r *http.Request) {
	target := r.Host
	if target == "" {
		http.Error(w, "CONNECT target is required", http.StatusBadRequest)
		return
	}
	// The gate refuses non-public targets before any dial. Tests install a
	// dial hook and expect to reach loopback backends, so they bypass it.
	if p.dialHook == nil && !proxyTargetAllowed(target) {
		http.Error(w, "CONNECT target is not allowed", http.StatusForbidden)
		return
	}
	// The dial context must not be tied to the request: the tunnel outlives
	// the CONNECT request, and cancelling the request context would close
	// the just-dialed backend socket mid-transfer.
	dialCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The route chain of the desktop this connection belongs to decides
	// how it leaves the host: the route the person chose first, then the
	// routes below it.
	if !p.ownerAllowed(r) {
		// The entry belongs to another bot: only the container that
		// holds that bot's display may use it.
		http.Error(w, "this proxy entry belongs to another desktop", http.StatusForbidden)
		return
	}
	chain, err := p.routeChain(r, target)
	if err != nil {
		// Unreadable egress config and an unusable route deny the chain
		// loudly; a direct target is never affected by either.
		log.Printf("[desktopd-proxy] egress route unusable: %v", err)
		http.Error(w, "egress route unusable: "+err.Error(), http.StatusBadGateway)
		return
	}
	backend, err := p.dialChain(dialCtx, target, chain)
	if err != nil {
		// Failures are logged for ops (successes never are: this proxy must
		// not accumulate a record of what was browsed). Dialers never embed
		// proxy credentials, so the text carries network diagnostics only.
		// Repeated failures for the same target are counted and collapsed.
		noteProxyFailure(target, r.RemoteAddr, err)
		http.Error(w, "upstream dial failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	rw, ok := w.(http.Hijacker)
	if !ok {
		_ = backend.Close()
		http.Error(w, "tunnel setup failed", http.StatusInternalServerError)
		return
	}
	conn, brw, err := rw.Hijack()
	if err != nil {
		_ = backend.Close()
		http.Error(w, "tunnel setup failed", http.StatusInternalServerError)
		return
	}
	// Bytes the client pipelined behind CONNECT (sent before the 200 was
	// seen) reach the backend first, in order. Mainstream clients wait for
	// the 200, so the buffer is normally empty.
	if n := brw.Reader.Buffered(); n > 0 {
		pipelined := make([]byte, n)
		_, _ = io.ReadFull(brw, pipelined)
		if _, err := backend.Write(pipelined); err != nil {
			_ = backend.Close()
			_ = conn.Close()
			return
		}
	}
	_, _ = brw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
	_ = brw.Flush()
	key, _ := r.Context().Value(proxyRouteOwnerKey{}).(ProxyRouteKey)
	p.join(conn, backend, remoteIP(r.RemoteAddr), key)
}

// serveHTTPProxy forwards an absolute-form http:// request. Other targets
// (origin-form requests, https) are rejected: relaying https here would mean
// the TLS session terminates inside this process.
func (p *ForwardProxy) serveHTTPProxy(w http.ResponseWriter, r *http.Request) {
	if r.URL == nil || r.URL.Scheme == "" || r.URL.Host == "" {
		http.Error(w, "proxy requests must use absolute-form", http.StatusBadRequest)
		return
	}
	if r.URL.Scheme != "http" {
		http.Error(w, "issue CONNECT for HTTPS targets", http.StatusBadRequest)
		return
	}
	if p.dialHook == nil && !proxyTargetAllowed(r.URL.Host) {
		http.Error(w, "proxy target is not allowed", http.StatusForbidden)
		return
	}
	// The route chain of the desktop this request belongs to decides how
	// it leaves the host, exactly like the CONNECT path.
	if !p.ownerAllowed(r) {
		http.Error(w, "this proxy entry belongs to another desktop", http.StatusForbidden)
		return
	}
	chain, err := p.routeChain(r, r.URL.Host)
	if err != nil {
		http.Error(w, "egress route unusable: "+err.Error(), http.StatusBadGateway)
		return
	}
	ctx := context.WithValue(r.Context(), proxyClientKey{}, r.RemoteAddr)
	out := r.Clone(ctx)
	out.RequestURI = ""
	// Connection names other hop-by-hop headers; read it before the loop
	// deletes the header itself.
	var connectionTokens []string
	if c := out.Header.Get("Connection"); c != "" {
		for _, name := range strings.Split(c, ",") {
			if name = strings.TrimSpace(name); name != "" {
				connectionTokens = append(connectionTokens, name)
			}
		}
	}
	for _, header := range hopByHopHeaders {
		out.Header.Del(header)
	}
	for _, name := range connectionTokens {
		out.Header.Del(name)
	}
	out.Header.Del("Proxy-Authorization")
	// Authorization normally authenticates to the TARGET site and must
	// travel; it is only consumed when it carries this proxy's own Bearer
	// key. Proxy authentication otherwise rides Proxy-Authorization.
	if auth := out.Header.Get("Authorization"); auth != "" {
		scheme, value, hasValue := strings.Cut(auth, " ")
		proxyKey, keyOK := p.currentKey()
		if hasValue && keyOK && strings.EqualFold(scheme, "Bearer") && tokenMatches(proxyKey, strings.TrimSpace(value)) {
			out.Header.Del("Authorization")
		}
	}
	resp, err := p.roundTripChain(out, chain)
	if err != nil {
		http.Error(w, "upstream request failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for _, header := range hopByHopHeaders {
		resp.Header.Del(header)
	}
	header := w.Header()
	for name, values := range resp.Header {
		for _, value := range values {
			header.Add(name, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	// Chunked copy with flush: streaming responses (SSE, progress bodies)
	// reach the client as they arrive instead of waiting for the buffer.
	buf := make([]byte, 32<<10)
	rc := http.NewResponseController(w)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return
			}
			_ = rc.Flush()
		}
		if readErr != nil {
			return
		}
	}
}

// hopByHopHeaders must not travel across a proxy hop (RFC 9110 §7.6.1).
var hopByHopHeaders = []string{
	"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
	"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

// join pumps both directions until one copy finishes, then tears the tunnel
// down. Verify-first dialing means TLS integrity is the client's business:
// this process only relays bytes.
func (p *ForwardProxy) join(client, backend net.Conn, sourceIP string, key ProxyRouteKey) {
	p.mu.Lock()
	if p.tunnel == nil {
		p.tunnel = map[net.Conn]tunnelPeer{}
	}
	p.tunnel[client] = tunnelPeer{IP: sourceIP, Key: key}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.tunnel, client)
		p.mu.Unlock()
	}()
	done := make(chan struct{}, 2)
	pump := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		done <- struct{}{}
	}
	go pump(backend, client)
	go pump(client, backend)
	<-done
	// Both directions are dead the moment one ends. A registry download has
	// fully transferred before the server side closes, so this loses nothing;
	// it also bounds how long a stalled peer can hold the tunnel open.
	_ = client.Close()
	_ = backend.Close()
}

// dialVerified is the Transport DialContext. http.Transport only dials "tcp";
// dial itself works from the address alone.
func (p *ForwardProxy) dialVerified(ctx context.Context, _ string, address string) (net.Conn, error) {
	return p.dial(ctx, address)
}

// parseUpstreamURL is the single validator for chained-upstream URLs: they
// must parse as http(s) proxy URLs (credentials may ride as userinfo).
func parseUpstreamURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" {
		return nil, fmt.Errorf("upstream %q does not parse as a proxy URL", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("upstream scheme must be http or https, not %q", u.Scheme)
	}
	return u, nil
}

// currentUpstreamURL resolves the chained upstream for one connection: the
// panel's egress config wins when set (its empty value means direct egress),
// the static cfg.Upstream otherwise. nil = this listener dials targets
// directly.
func (p *ForwardProxy) currentUpstreamURL() (*url.URL, error) {
	raw := p.cfg.Upstream
	if p.cfg.Upstreams != nil {
		cfg, fromPanel, err := p.cfg.Upstreams.Get()
		if err != nil {
			return nil, err
		}
		if fromPanel {
			raw = cfg.Upstream
		}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	return parseUpstreamURL(raw)
}

// upstreamAttempts is the CONNECT tries against a chained proxy, including
// the first. upstreamAttemptTimeout keeps one hung dial from using the whole
// 30s budget, so a 502 or an i/o timeout can be retried inside that budget.
const (
	upstreamAttempts       = 3
	upstreamAttemptTimeout = 8 * time.Second
)

func upstreamRetryDelay(attempt int) time.Duration {
	if attempt <= 1 {
		return 200 * time.Millisecond
	}
	return 800 * time.Millisecond
}

// dialUpstreamWithRetry CONNECTs through u, retrying HTTP 502/503/504 and
// transient dial errors with backoff. A 407 (bad key) is returned immediately.
func (p *ForwardProxy) dialUpstreamWithRetry(ctx context.Context, target string, u *url.URL) (net.Conn, error) {
	var last error
	for attempt := 0; attempt < upstreamAttempts; attempt++ {
		if attempt > 0 {
			noteProxyRetry()
			if err := p.waitRetry(ctx, upstreamRetryDelay(attempt)); err != nil {
				if last != nil {
					return nil, last
				}
				return nil, err
			}
		}
		if err := ctx.Err(); err != nil {
			if last != nil {
				return nil, last
			}
			return nil, err
		}
		attemptCtx, cancel := context.WithTimeout(ctx, upstreamAttemptTimeout)
		conn, err := p.dialUpstream(attemptCtx, target, u)
		cancel()
		if err == nil {
			return conn, nil
		}
		last = err
		if !retryableUpstream(err) {
			return nil, err
		}
	}
	if last == nil {
		return nil, fmt.Errorf("upstream proxy %s: no attempt", u.Hostname())
	}
	return nil, fmt.Errorf("%w (after %d attempts)", last, upstreamAttempts)
}

func (p *ForwardProxy) waitRetry(ctx context.Context, delay time.Duration) error {
	if p != nil && p.retryWait != nil {
		return p.retryWait(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// proxyForRequest is the Transport proxy func. The route of the client
// decides the upstream: a direct target skips it (and still skips it when
// the upstream file is unreadable).
func (p *ForwardProxy) proxyForRequest(req *http.Request) (*url.URL, error) {
	if req == nil {
		return nil, nil
	}
	decision, ok := req.Context().Value(proxyRouteKey{}).(egressDecision)
	if !ok {
		host := ""
		if req.URL != nil {
			host = req.URL.Host
		}
		remote, _ := req.Context().Value(proxyClientKey{}).(string)
		key, _ := req.Context().Value(proxyRouteOwnerKey{}).(ProxyRouteKey)
		var err error
		decision, err = p.routeDecisionForKey(key, remote, host)
		if err != nil {
			return nil, err
		}
	}
	if decision.Route == desktop.RouteRelay {
		// The relay route dials through the person's machine; it has its
		// own transport and never chains to a proxy.
		return nil, fmt.Errorf("the relay route needs the relay transport")
	}
	if decision.Direct {
		noteProxyDirect()
		return nil, nil
	}
	return decision.Upstream, nil
}

// roundTripChain sends the request with the first route of the chain that
// can be served. A route that cannot be served moves to the route below it;
// a failure of the target itself stops the walk, exactly like the CONNECT
// path does.
func (p *ForwardProxy) roundTripChain(out *http.Request, chain []egressDecision) (*http.Response, error) {
	var last error
	for i, decision := range chain {
		attempt := out.Clone(context.WithValue(out.Context(), proxyRouteKey{}, decision))
		attempt.RequestURI = ""
		resp, err := p.roundTrip(attempt, decision)
		if err == nil {
			return resp, nil
		}
		last = err
		if !routeUnavailable(decision, err) {
			return nil, err
		}
		if i+1 < len(chain) {
			log.Printf("[desktopd-proxy] egress route %s cannot be served, trying the next one: %v", decision.Route, err)
		} else {
			log.Printf("[desktopd-proxy] egress route %s cannot be served: %v", decision.Route, err)
		}
	}
	if last == nil {
		return nil, fmt.Errorf("%w: no egress route is configured", ErrInvalid)
	}
	return nil, last
}

// roundTrip sends the request with the transport that matches the route.
// The relay route dials through the person's machine, so it needs its own
// transport: the shared one would dial the target from this host.
func (p *ForwardProxy) roundTrip(out *http.Request, decision egressDecision) (*http.Response, error) {
	if decision.Route != desktop.RouteRelay {
		return p.transport.RoundTrip(out)
	}
	return p.relayTransport(decision).RoundTrip(out)
}

// relayTransport is the transport of the relay route: every target is
// dialled through the person's own machine.
func (p *ForwardProxy) relayTransport(decision egressDecision) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return dialRelay(ctx, address, decision.Relay.RelayURL, decision.Relay.RelayToken)
		},
		ResponseHeaderTimeout: 2 * time.Minute,
		IdleConnTimeout:       90 * time.Second,
	}
}

// proxyClientKey carries the proxied client's RemoteAddr from serveHTTPProxy
// to proxyForRequest, which only sees the outgoing request.
type proxyClientKey struct{}

// proxyRouteKey carries the egress decision of a proxied request from
// serveHTTPProxy to proxyForRequest, so both read the same route.
type proxyRouteKey struct{}

// remoteIP strips the port from a RemoteAddr.
func remoteIP(remoteAddr string) string {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	return strings.Trim(host, "[]")
}

// egressDecision is the routing decision for one connection: the route the
// desktop's container uses and the upstream that carries the traffic.
type egressDecision struct {
	// Route is the desktop.Route* value of the container.
	Route string
	// Direct reports that the route wants the traffic dialed from this
	// host instead of an upstream. It is the routing decision, not the
	// outcome: the proxy route without an upstream still prefers the
	// upstream and falls back to a direct dial.
	Direct bool
	// Upstream is the proxy server the traffic is chained to. nil means the
	// traffic is dialed from this host.
	Upstream *url.URL
	// Relay is the stored route of the container, with the connect details
	// of the relay route.
	Relay NetworkRoute
}

// routeDecision decides how one connection leaves this host.
//
//	direct  dial from this host, never through an upstream
//	smart   dial mainland sites and the host's direct list here, everything
//	        else through the host's upstream
//	proxy   chain to the host's upstream; a host without one dials directly
//	custom  chain to the container's own proxy server
//	relay   the person's own MaClaw machine makes the connection
//	default the host's default behaviour (smart)
//
// A name on the host's direct list is dialed here even when the upstream
// file cannot be read: a broken panel must not take domestic sites down
// with it.
func (p *ForwardProxy) routeDecision(remoteAddr, target string) (egressDecision, error) {
	return p.routeDecisionForKey(ProxyRouteKey{}, remoteAddr, target)
}

// routeDecisionForKey decides how one connection leaves this host when the
// listener it arrived on names the desktop it belongs to. A request that
// arrived on an ordinary listener is routed by the address it comes from.
func (p *ForwardProxy) routeDecisionForKey(key ProxyRouteKey, remoteAddr, target string) (egressDecision, error) {
	if p == nil {
		return egressDecision{Route: desktop.RouteDefault}, nil
	}
	stored := NetworkRoute{Route: desktop.RouteDefault}
	if p.cfg.Modes != nil {
		if key.UserID != "" {
			stored = p.cfg.Modes.routeForUser(key.TenantID, key.UserID)
		} else {
			stored = p.cfg.Modes.routeForIP(remoteIP(remoteAddr))
		}
	}
	return p.routeDecisionFor(stored, target)
}

// routeDecisionFor decides how one connection leaves this host when the
// route is already known: one entry of a desktop's route chain. Every entry
// is decided on its own, so the route below the first one may leave through
// another way than the first one.
func (p *ForwardProxy) routeDecisionFor(stored NetworkRoute, target string) (egressDecision, error) {
	if p == nil {
		return egressDecision{Route: desktop.RouteDefault}, nil
	}
	decision := egressDecision{Route: stored.Route, Relay: stored}
	switch stored.Route {
	case desktop.RouteDirect:
		decision.Direct = true
		return decision, nil
	case desktop.RouteCustom:
		// The container's own proxy server. A URL that cannot be used is an
		// error, never a silent fall back to a direct dial.
		upstream, err := parseUpstreamURL(stored.ProxyURL)
		if err != nil {
			return egressDecision{}, fmt.Errorf("%w: the custom route needs a usable proxy server: %v", ErrInvalid, err)
		}
		decision.Upstream = upstream
		return decision, nil
	case desktop.RouteRelay:
		return decision, nil
	case desktop.RouteProxy:
		// The host's direct list still skips the upstream: those names are
		// the ones the overseas relay times out on.
		if p.directTarget(target) {
			decision.Direct = true
			return decision, nil
		}
		upstream, err := p.currentUpstreamURL()
		if err != nil {
			return egressDecision{}, err
		}
		decision.Upstream = upstream
		return decision, nil
	default:
		// smart, and the default route of a host without a mode store.
		if p.directTarget(target) {
			decision.Direct = true
			return decision, nil
		}
		if p.cfg.Modes != nil && cnTarget(target) {
			decision.Direct = true
			return decision, nil
		}
		upstream, err := p.currentUpstreamURL()
		if err != nil {
			return egressDecision{}, err
		}
		decision.Upstream = upstream
		return decision, nil
	}
}

// routeChain is the ordered list of routes one connection may use: the
// route the person chose for this desktop first, then the routes below it
// (the account route, the tenant default, the built-in default). A route
// that cannot be used at all does not end the chain: the entry below it may
// still serve the connection.
func (p *ForwardProxy) routeChain(r *http.Request, target string) ([]egressDecision, error) {
	if p == nil {
		return []egressDecision{{Route: desktop.RouteDefault}}, nil
	}
	key, remoteAddr := routeOwnerOf(r)
	var routes []NetworkRoute
	if p.cfg.Modes != nil {
		if key.UserID != "" {
			routes = p.cfg.Modes.chainForUser(key.TenantID, key.UserID)
		} else {
			routes = p.cfg.Modes.chainForIP(remoteIP(remoteAddr))
		}
	}
	if len(routes) == 0 {
		routes = []NetworkRoute{{Route: desktop.RouteDefault}}
	}
	out := make([]egressDecision, 0, len(routes))
	var lastErr error
	for _, route := range routes {
		decision, err := p.routeDecisionFor(route, target)
		if err != nil {
			log.Printf("[desktopd-proxy] egress route %s is unusable, trying the next one: %v", route.Route, err)
			lastErr = err
			continue
		}
		out = append(out, decision)
	}
	if len(out) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("%w: no egress route is configured", ErrInvalid)
	}
	return out, nil
}

// ownerAllowed reports whether the connection may use the entry of the
// listener it arrived on. A bot's own entry is the bot's: only the
// container that holds the bot's display may reach it.
func (p *ForwardProxy) ownerAllowed(r *http.Request) bool {
	if p == nil || p.cfg.Modes == nil || r == nil {
		return true
	}
	key, _ := r.Context().Value(proxyRouteOwnerKey{}).(ProxyRouteKey)
	if key.UserID == "" {
		return true
	}
	return p.cfg.Modes.OwnerAllows(r.Context(), key.TenantID, key.UserID, remoteIP(r.RemoteAddr))
}

// routeOwnerOf is the desktop a request belongs to and the address it came
// from. A request that arrived on a listener of one desktop carries that
// desktop; every other request is routed by its source address.
func routeOwnerOf(r *http.Request) (ProxyRouteKey, string) {
	if r == nil {
		return ProxyRouteKey{}, ""
	}
	key, _ := r.Context().Value(proxyRouteOwnerKey{}).(ProxyRouteKey)
	return key, r.RemoteAddr
}

// dialChain opens the backend of the first route of the chain that can be
// served. A route that cannot be served (the relay could not be opened, the
// custom route's proxy server could not be reached) moves to the route
// below it. A failure of the target itself stops the walk: the site refused
// the connection, and another route would not change that.
func (p *ForwardProxy) dialChain(ctx context.Context, target string, chain []egressDecision) (net.Conn, error) {
	var last error
	for i, decision := range chain {
		attemptCtx, cancel := chainAttemptContext(ctx, i, len(chain))
		backend, err := p.dialChainEntry(attemptCtx, target, decision)
		cancel()
		if err == nil {
			return backend, nil
		}
		last = err
		if !routeUnavailable(decision, err) {
			return nil, err
		}
		if i+1 < len(chain) {
			log.Printf("[desktopd-proxy] egress route %s cannot be served, trying the next one: %v", decision.Route, err)
		} else {
			log.Printf("[desktopd-proxy] egress route %s cannot be served: %v", decision.Route, err)
		}
	}
	if last == nil {
		return nil, fmt.Errorf("%w: no egress route is configured", ErrInvalid)
	}
	return nil, last
}

// chainAttemptContext bounds one route of the chain: every route gets a
// share of the time left, so a route that hangs does not use up the whole
// budget of the connection and leave the route below it nothing. A chain
// of one route keeps the whole budget.
func chainAttemptContext(ctx context.Context, index, total int) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if total <= 1 {
		return context.WithCancel(ctx)
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return context.WithCancel(ctx)
	}
	remaining := time.Until(deadline)
	share := remaining / time.Duration(total-index)
	if share < 3*time.Second {
		share = 3 * time.Second
	}
	if share > remaining {
		share = remaining
	}
	return context.WithTimeout(ctx, share)
}

// dialChainEntry opens the backend of one route of the chain.
func (p *ForwardProxy) dialChainEntry(ctx context.Context, target string, decision egressDecision) (net.Conn, error) {
	switch {
	case decision.Route == desktop.RouteRelay:
		// The person's own machine makes the connection, so the traffic
		// appears to come from their network.
		return dialRelay(ctx, target, decision.Relay.RelayURL, decision.Relay.RelayToken)
	case decision.Upstream != nil && decision.Direct:
		noteProxyDirect()
		return p.dial(ctx, target)
	case decision.Upstream != nil:
		// Chained egress: CONNECT through the upstream proxy (a desktopd
		// abroad, or the container's own proxy server) so this host does
		// not need its own route to the target. 502s and timeouts are
		// retried inside dialUpstreamWithRetry.
		return p.dialUpstreamWithRetry(ctx, target, decision.Upstream)
	default:
		// No upstream to chain to: the connection is dialed from this host.
		return p.dial(ctx, target)
	}
}

// routeUnavailable reports whether the failure of one route of the chain
// means the route cannot be served, so the route below it may be tried.
//
// The relay route fails that way when the person's machine is not
// connected, the grant expired or Hub refused: the relay itself is not
// there. The custom route fails that way when its proxy server cannot be
// reached. Everything else is about the target: the site refused the
// connection, and another route would not change that.
func routeUnavailable(decision egressDecision, err error) bool {
	var unavailable *relayUnavailableError
	if errors.As(err, &unavailable) {
		return true
	}
	if decision.Route != desktop.RouteCustom {
		return false
	}
	// The custom route chains through the container's own proxy server: a
	// connection failure is the proxy server's, not the target's. A proxy
	// that answered with a status is talking about the target.
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr)
}

// routeDirect reports whether the connection is dialed from this host
// instead of an upstream proxy. The relay route is not: the person's own
// machine makes the connection.
//
// It never relaxes proxyTargetAllowed: callers check that before routing,
// and dial re-verifies public addresses.
func (p *ForwardProxy) routeDirect(remoteAddr, target string) bool {
	decision, err := p.routeDecision(remoteAddr, target)
	if err != nil {
		return false
	}
	return decision.Direct
}

// closeTunnelsFrom closes every open tunnel whose client came from one of
// ips. Clients (Chromium keep-alive, HTTP/2) reconnect and get the new route.
func (p *ForwardProxy) closeTunnelsFrom(ips []string) int {
	if p == nil || len(ips) == 0 {
		return 0
	}
	want := map[string]bool{}
	for _, ip := range ips {
		want[ip] = true
	}
	p.mu.Lock()
	var conns []net.Conn
	for conn, peer := range p.tunnel {
		if want[peer.IP] {
			conns = append(conns, conn)
		}
	}
	p.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
	return len(conns)
}

// closeTunnelsForKey closes every open tunnel of one desktop's own proxy
// entry. Those tunnels belong to that bot alone: the account's own
// tunnels leave the machine by the account's route and must stay open.
func (p *ForwardProxy) closeTunnelsForKey(key ProxyRouteKey) int {
	if p == nil || strings.TrimSpace(key.UserID) == "" {
		return 0
	}
	p.mu.Lock()
	var conns []net.Conn
	for conn, peer := range p.tunnel {
		if peer.Key.TenantID == key.TenantID && peer.Key.UserID == key.UserID {
			conns = append(conns, conn)
		}
	}
	p.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
	return len(conns)
}

// directTarget reports whether authority (host or host:port) is on the
// direct-connect suffix list.
func (p *ForwardProxy) directTarget(authority string) bool {
	if p == nil || len(p.direct) == 0 || authority == "" {
		return false
	}
	host := authority
	if h, _, err := net.SplitHostPort(authority); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	host = strings.Trim(host, ".")
	for _, suffix := range p.direct {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

// defaultDirectSuffixes are names that a mainland host can reach itself and
// that the overseas relay (dockerd.maclaw.top) has been observed to time out
// on. DESKTOPD_PROXY_DIRECT replaces this list; "off" disables it.
var defaultDirectSuffixes = []string{"xiaohongshu.com", "xhscdn.com"}

// ParseDirectSuffixes parses DESKTOPD_PROXY_DIRECT. An empty value returns the
// built-in default. "off" or "-" returns no suffixes. An explicit list
// replaces the default; repeat the defaults to keep them.
func ParseDirectSuffixes(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return append([]string{}, defaultDirectSuffixes...), nil
	}
	if strings.EqualFold(raw, "off") || raw == "-" {
		return nil, nil
	}
	var parts []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.ContainsAny(part, " \t/\\") || strings.Contains(part, "..") {
			return nil, fmt.Errorf("DESKTOPD_PROXY_DIRECT suffix %q is invalid", part)
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("DESKTOPD_PROXY_DIRECT is empty")
	}
	return normalizeDirectSuffixes(parts), nil
}

func normalizeDirectSuffixes(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range in {
		part = strings.TrimSpace(strings.ToLower(part))
		part = strings.TrimPrefix(part, "*.")
		part = strings.Trim(part, ".")
		if part == "" || seen[part] {
			continue
		}
		seen[part] = true
		out = append(out, part)
	}
	return out
}

// dialUpstream dials the chained upstream, sends CONNECT with the key it
// expects, requires a 200, then hands the raw socket back so the splice covers
// client → upstream → target. TLS to the upstream (https:// scheme) keeps the
// CONNECT request and its key off the wire between this host and the overseas
// machine.
func (p *ForwardProxy) dialUpstream(ctx context.Context, target string, u *url.URL) (net.Conn, error) {
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, fmt.Errorf("upstream proxy %s: %w", host, err)
	}
	if u.Scheme == "https" {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: host})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("upstream proxy %s TLS: %w", host, err)
		}
		conn = tlsConn
	}
	request := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n"
	if u.User != nil {
		pass, _ := u.User.Password()
		request += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+pass)) + "\r\n"
	}
	request += "\r\n"
	// Bound the upstream handshake, then clear the deadline: the tunnel
	// itself must not carry it. A per-attempt context (see
	// dialUpstreamWithRetry) shortens this so one hung dial cannot consume
	// the budget of the retries.
	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if _, err := io.WriteString(conn, request); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("upstream proxy %s: %w", host, err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("upstream proxy %s: %w", host, err)
	}
	defer func() {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, &upstreamStatusError{host: host, code: resp.StatusCode}
	}
	if reader.Buffered() > 0 {
		_ = conn.Close()
		return nil, fmt.Errorf("upstream proxy %s sent data before the tunnel", host)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func (p *ForwardProxy) dial(ctx context.Context, address string) (net.Conn, error) {
	if p.dialHook != nil {
		return p.dialHook(ctx, address)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("proxy address %q is invalid", address)
	}
	host = strings.Trim(host, "[]")
	if !proxyTargetAllowed(host) {
		return nil, fmt.Errorf("proxy target %q is not public", host)
	}
	proxyPort, err := parseProxyPort(port)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip != nil {
		if websearch.IsBlockedPublicIP(ip) {
			return nil, fmt.Errorf("proxy target %q is not public", host)
		}
		var dialer net.Dialer
		return dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), proxyPort))
	}
	// A name is resolved here, on the proxy host, and refused when any
	// resolved address is private: a LAN-aliased or rebinding record must
	// not smuggle the tunnel back into somebody's intranet.
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("resolve %s: no addresses", host)
	}
	for _, addr := range ips {
		if websearch.IsBlockedPublicIP(addr.IP) {
			return nil, fmt.Errorf("resolve %s: non-public address %s", host, addr.IP.String())
		}
	}
	var dialer net.Dialer
	var lastErr error
	for _, addr := range ips {
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(addr.IP.String(), proxyPort))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("no address dialed for %s", host)
}

// parseProxyPort validates a decimal TCP port, defaulting empty to 80 for
// absolute-form http:// URLs; CONNECT always carries an explicit port.
func parseProxyPort(port string) (string, error) {
	if port == "" {
		return "80", nil
	}
	if len(port) > 5 {
		return "", fmt.Errorf("proxy port is invalid")
	}
	v, err := strconv.Atoi(port)
	if err != nil || v < 1 || v > 65535 {
		return "", fmt.Errorf("proxy port is invalid")
	}
	return port, nil
}

// proxyTargetAllowed reports whether a target authority ("host:port" or a
// bare host) may be tunneled at all: placeholders (localhost), .local/.lan/
// .internal names and literal private addresses are refused. Name resolution
// gating happens in dial.
func proxyTargetAllowed(authority string) bool {
	host := authority
	if split, _, err := net.SplitHostPort(authority); err == nil {
		host = split
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "" {
		return false
	}
	if websearch.IsBlockedPublicHost(host) {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !websearch.IsBlockedPublicIP(ip)
	}
	return true
}

// DesktopProxyBind validates the container egress proxy URL and returns the
// host:port its unauthenticated listener binds plus the canonical URL the
// containers receive (scheme + IP + port; path, query and any userinfo are
// dropped — the bridge listener is unauthenticated and stray credentials
// must not leak into container env or the maclaw.desktop-proxy label).
// The URL host must be an RFC1918 IP literal (a docker bridge gateway, e.g.
// 172.17.0.1) so the unauthenticated proxy is only reachable from this
// host's containers, and loopback is refused because containers cannot reach
// the host's loopback.
func DesktopProxyBind(raw string) (bind, proxyURL string, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" {
		return "", "", fmt.Errorf("desktop proxy URL does not parse")
	}
	if u.Scheme != "http" {
		return "", "", fmt.Errorf("desktop proxy URL scheme must be http")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsPrivate() {
		return "", "", fmt.Errorf("desktop proxy URL host must be a private IP (docker bridge gateway), not %q", u.Hostname())
	}
	if u.Port() == "" {
		return "", "", fmt.Errorf("desktop proxy URL needs an explicit port")
	}
	bind = net.JoinHostPort(ip.String(), u.Port())
	proxyURL = "http://" + net.JoinHostPort(ip.String(), u.Port())
	return bind, proxyURL, nil
}
