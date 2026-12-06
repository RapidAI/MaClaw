package desktopd

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// chainStore is a mode store whose only container is the loopback address:
// the test client connects from there. It stores the whole route chain.
func chainStore(t *testing.T, chain []NetworkRoute) *ProxyModeStore {
	t.Helper()
	store := modeStoreWith(t, "", map[string]string{"127.0.0.1": containerName("t1", "alice")})
	if _, err := store.SetRouteChain(context.Background(), "t1", "alice", chain); err != nil {
		t.Fatal(err)
	}
	return store
}

// taggedEchoBackend answers every byte with the tag in front of it, so a
// test can tell which path carried the bytes. It counts the connections.
func taggedEchoBackend(t *testing.T, tag string, hits *atomic.Int32) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 4096)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						_, _ = c.Write(append([]byte(tag), buf[:n]...))
					}
					if err != nil {
						return
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String()
}

// taggedHTTPBackend answers every request with the tag in front of the
// path, so a test can tell which path carried the request.
func taggedHTTPBackend(t *testing.T, tag string, hits *atomic.Int32) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(tag + r.URL.Path))
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// chainProxy starts a proxy whose desktop leaves by the given chain. The
// direct route dials the target from this host: the hook sends it to the
// local backend, because the public-target guard refuses a loopback one.
func chainProxy(t *testing.T, chain []NetworkRoute, backend string) string {
	t.Helper()
	p := NewForwardProxy(ProxyConfig{Anonymous: true, Token: "k", Modes: chainStore(t, chain)})
	p.dialHook = func(ctx context.Context, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "tcp", backend)
	}
	return startForwardProxy(t, p)
}

// proxyClient is a client that sends its requests through the proxy at
// addr, in absolute form.
func proxyClient(addr string) *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: func(*http.Request) (*url.URL, error) {
		return url.Parse("http://" + addr)
	}}}
}

// TestProxyModeChainPersistsAcrossRestart checks that the routes below the
// stored one survive a restart of the host: the relay route and the routes
// it falls back to are stored as one chain.
func TestProxyModeChainPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	store := modeStoreWith(t, dir, nil)
	chain := []NetworkRoute{
		{Route: desktop.RouteRelay, RelayURL: "https://hub.example/api/v1/desktop-services/relay/connect", RelayToken: "lr_grant"},
		{Route: desktop.RouteSmart},
		{Route: desktop.RouteDirect},
	}
	if _, err := store.SetRouteChain(context.Background(), "t1", "alice", chain); err != nil {
		t.Fatal(err)
	}
	again := modeStoreWith(t, dir, nil)
	got := again.Chain("t1", "alice")
	if len(got) != len(chain) {
		t.Fatalf("restored chain = %+v, want %d entries", got, len(chain))
	}
	for i, want := range chain {
		if got[i] != want {
			t.Fatalf("restored chain[%d] = %+v, want %+v", i, got[i], want)
		}
	}
	// The first route of the chain is still the stored route.
	if again.Mode("t1", "alice") != desktop.RouteRelay {
		t.Fatalf("restored mode = %q", again.Mode("t1", "alice"))
	}
	if again.Route("t1", "alice").RelayToken != "lr_grant" {
		t.Fatalf("restored route = %+v", again.Route("t1", "alice"))
	}
	// The fallbacks are on disk, not only in memory.
	raw, err := os.ReadFile(filepath.Join(dir, "proxy_modes.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "fallbacks") || !strings.Contains(string(raw), "lr_grant") {
		t.Fatalf("stored file = %s", raw)
	}
}

// TestProxyModeLoadsOldFormatFileAsOneEntryChain checks that a file written
// before the chain model still loads: its values are bare mode strings, and
// the stored route is then the whole chain.
func TestProxyModeLoadsOldFormatFileAsOneEntryChain(t *testing.T) {
	dir := t.TempDir()
	name := containerName("t1", "alice")
	legacy := `{"modes":{"` + name + `":"smart"}}`
	if err := os.WriteFile(filepath.Join(dir, "proxy_modes.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewProxyModeStore(dir, nil)
	got := store.Chain("t1", "alice")
	if len(got) != 1 || got[0].Route != desktop.RouteSmart {
		t.Fatalf("chain = %+v, want one smart entry", got)
	}
	// The chain of a desktop without a stored route is the default alone.
	if chain := store.Chain("t1", "bob"); len(chain) != 1 || chain[0].Route != desktop.RouteDefault {
		t.Fatalf("chain of an unknown desktop = %+v", chain)
	}
}

// TestProxyModeHTTPEndpointAcceptsFallbackRoutes checks that the endpoint
// takes the fallback routes the Hub pushes and stores them under the route
// they belong to.
func TestProxyModeHTTPEndpointAcceptsFallbackRoutes(t *testing.T) {
	svc := &Service{Run: func(context.Context, ...string) (string, error) { return "", nil }}
	svc.ProxyModes = NewProxyModeStore(t.TempDir(), nil)
	h := Handler(svc, "tok", "", nil, nil)
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/desktops/proxy-mode", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := post(`{"tenant_id":"t1","user_id":"alice","route":"relay","relay_url":"https://hub.example/connect","relay_token":"lr_1","fallback_routes":[{"route":"smart"},{"route":"direct"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("chain push = %d %s", rec.Code, rec.Body.String())
	}
	chain := svc.ProxyModes.Chain("t1", "alice")
	if len(chain) != 3 {
		t.Fatalf("stored chain = %+v, want 3 entries", chain)
	}
	if chain[0].Route != desktop.RouteRelay || chain[0].RelayToken != "lr_1" {
		t.Fatalf("first entry = %+v", chain[0])
	}
	if chain[1].Route != desktop.RouteSmart || chain[2].Route != desktop.RouteDirect {
		t.Fatalf("fallbacks = %+v %+v", chain[1], chain[2])
	}
	// A fallback that cannot be used is refused, like the first route.
	if rec := post(`{"tenant_id":"t1","user_id":"alice","route":"relay","relay_url":"https://hub.example/connect","relay_token":"lr_1","fallback_routes":[{"route":"custom"}]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("a fallback without a proxy server = %d", rec.Code)
	}
}

// TestConnectFallsBackToTheNextRouteWhenTheRelayIsOffline checks the
// fallback chain of the CONNECT path: the relay route cannot be served (the
// person is not running the app), so the connection leaves through the
// route below it.
func TestConnectChainFallsBackToTheNextRouteWhenTheRelayIsOffline(t *testing.T) {
	relay := fakeRelay(t, http.StatusServiceUnavailable, `{"code":"offline","error":"the MaClaw app is not connected to the server right now"}`)
	var hits atomic.Int32
	backend := taggedEchoBackend(t, "direct:", &hits)
	addr := chainProxy(t, []NetworkRoute{
		{Route: desktop.RouteRelay, RelayURL: relay.URL, RelayToken: "relay-token"},
		{Route: desktop.RouteDirect},
	}, backend)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.WriteString(conn, "CONNECT 93.184.216.34:443 HTTP/1.1\r\nHost: 93.184.216.34:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(line, "200") {
		t.Fatalf("CONNECT answer = %q", line)
	}
	for {
		head, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(head) == "" {
			break
		}
	}
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("direct:ping"))
	if _, err := io.ReadFull(reader, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "direct:ping" {
		t.Fatalf("bytes came from %q, want the route below the relay", buf)
	}
	if hits.Load() == 0 {
		t.Fatal("the route below the relay carried no connection")
	}
}

// TestConnectDoesNotFallBackWhenTheTargetFails checks that a failure of the
// target itself does not move the connection to another route: the site
// refused the connection, and the route below would not reach it either.
func TestConnectChainDoesNotFallBackWhenTheTargetFails(t *testing.T) {
	relay := fakeRelay(t, http.StatusBadGateway, `{"code":"failed","error":"this computer could not connect to 93.184.216.34:443: connection refused"}`)
	var hits atomic.Int32
	backend := taggedEchoBackend(t, "direct:", &hits)
	addr := chainProxy(t, []NetworkRoute{
		{Route: desktop.RouteRelay, RelayURL: relay.URL, RelayToken: "relay-token"},
		{Route: desktop.RouteDirect},
	}, backend)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.WriteString(conn, "CONNECT 93.184.216.34:443 HTTP/1.1\r\nHost: 93.184.216.34:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "502") || !strings.Contains(string(body), "could not connect") {
		t.Fatalf("body = %q", body)
	}
	if hits.Load() != 0 {
		t.Fatal("the connection moved to the route below the relay")
	}
}

// TestPlainHTTPFallsBackToTheNextRouteWhenTheRelayIsOffline checks that the
// plain HTTP path uses the same chain as the CONNECT path.
func TestPlainHTTPChainFallsBackToTheNextRouteWhenTheRelayIsOffline(t *testing.T) {
	relay := fakeRelay(t, http.StatusServiceUnavailable, `{"code":"offline","error":"the MaClaw app is not connected to the server right now"}`)
	var hits atomic.Int32
	backend := taggedHTTPBackend(t, "direct:", &hits)
	addr := chainProxy(t, []NetworkRoute{
		{Route: desktop.RouteRelay, RelayURL: relay.URL, RelayToken: "relay-token"},
		{Route: desktop.RouteDirect},
	}, backend)
	resp, err := proxyClient(addr).Get("http://93.184.216.34:443/hello")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "direct:/hello" {
		t.Fatalf("body = %q, want the route below the relay", body)
	}
	if hits.Load() == 0 {
		t.Fatal("the route below the relay carried no request")
	}
}

// TestPlainHTTPDoesNotFallBackWhenTheTargetFails checks that the plain HTTP
// path keeps the error of a target failure too.
func TestPlainHTTPChainDoesNotFallBackWhenTheTargetFails(t *testing.T) {
	relay := fakeRelay(t, http.StatusBadGateway, `{"code":"failed","error":"this computer could not connect to 93.184.216.34:443: connection refused"}`)
	var hits atomic.Int32
	backend := taggedHTTPBackend(t, "direct:", &hits)
	addr := chainProxy(t, []NetworkRoute{
		{Route: desktop.RouteRelay, RelayURL: relay.URL, RelayToken: "relay-token"},
		{Route: desktop.RouteDirect},
	}, backend)
	resp, err := proxyClient(addr).Get("http://93.184.216.34:443/hello")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want the relay failure", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "502") {
		t.Fatalf("body = %q", body)
	}
	if hits.Load() != 0 {
		t.Fatal("the request moved to the route below the relay")
	}
}

// TestRouteChainOfOneEntryKeepsTheStoredRoute checks that a desktop without
// fallbacks walks one route only, exactly as before the chain model.
func TestRouteChainOfOneEntryKeepsTheStoredRoute(t *testing.T) {
	store := modeStoreWith(t, "", map[string]string{"172.17.0.2": containerName("t1", "alice")})
	if _, err := store.SetRoute(context.Background(), "t1", "alice", NetworkRoute{Route: desktop.RouteDirect}); err != nil {
		t.Fatal(err)
	}
	p := NewForwardProxy(ProxyConfig{Modes: store})
	req, err := http.NewRequest(http.MethodConnect, "http://www.google.com:443", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.RemoteAddr = "172.17.0.2:5000"
	chain, err := p.routeChain(req, "www.google.com:443")
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) != 1 || chain[0].Route != desktop.RouteDirect || !chain[0].Direct {
		t.Fatalf("chain = %+v", chain)
	}
}
