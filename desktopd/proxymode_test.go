package desktopd

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func modeStoreWith(t *testing.T, dir string, ips map[string]string) *ProxyModeStore {
	t.Helper()
	return NewProxyModeStore(dir, func(context.Context) (map[string]string, error) {
		out := map[string]string{}
		for k, v := range ips {
			out[k] = v
		}
		return out, nil
	})
}

func TestIsolationProxyRefreshKeepsNewest(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	store := NewProxyModeStore("", func(context.Context) (map[string]string, error) {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
			return map[string]string{"10.0.0.1": "old"}, nil
		}
		return map[string]string{"10.0.0.1": "new"}, nil
	})
	done := make(chan struct{})
	go func() {
		store.refresh(context.Background(), true)
		close(done)
	}()
	<-started
	store.refresh(context.Background(), true)
	close(release)
	<-done
	store.mu.Lock()
	got := store.ips["10.0.0.1"]
	store.mu.Unlock()
	if got != "new" || calls.Load() != 2 {
		t.Fatalf("map=%q calls=%d", got, calls.Load())
	}
}

func TestNormalizeProxyMode(t *testing.T) {
	for in, want := range map[string]string{"": "", "proxy": "proxy", "ALWAYS": "proxy", " direct ": "direct", "smart": "smart"} {
		got, err := NormalizeProxyMode(in)
		if err != nil || got != want {
			t.Fatalf("NormalizeProxyMode(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := NormalizeProxyMode("vpn"); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

func TestRouteDirectModeMatrix(t *testing.T) {
	ips := map[string]string{
		"172.17.0.2": containerName("t1", "alice"),
		"172.17.0.3": containerName("t1", "bob"),
		"172.17.0.4": containerName("t1", "carol"),
		// Workspace traffic is stored under the owner's desktop name.
		"172.17.0.8": containerName("t1", "alice"),
	}
	store := modeStoreWith(t, "", ips)
	ctx := context.Background()
	if _, err := store.Set(ctx, "t1", "alice", "proxy"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Set(ctx, "t1", "bob", "direct"); err != nil {
		t.Fatal(err)
	}
	// carol keeps the default (smart).
	p := NewForwardProxy(ProxyConfig{DirectSuffixes: []string{"xiaohongshu.com"}, Modes: store})
	cases := []struct {
		remote, target string
		want           bool
	}{
		{"172.17.0.2:5000", "www.jd.com:443", false},
		{"172.17.0.2:5000", "www.google.com:443", false},
		{"172.17.0.2:5000", "www.xiaohongshu.com:443", true},
		{"172.17.0.3:5000", "www.google.com:443", true},
		{"172.17.0.3:5000", "www.jd.com:443", true},
		{"172.17.0.4:5000", "www.jd.com:443", true},
		{"172.17.0.4:5000", "img10.360buyimg.com:443", true},
		{"172.17.0.4:5000", "www.taobao.com:443", true},
		{"172.17.0.4:5000", "www.xiaohongshu.com:443", true},
		{"172.17.0.4:5000", "www.google.com:443", false},
		{"172.17.0.4:5000", "notjd.com:443", false},
		{"172.17.0.4:5000", "example.cn:443", true},
		// The headless workspace uses its owner's mode, not the host default.
		{"172.17.0.8:5000", "www.jd.com:443", false},
		{"172.17.0.8:5000", "www.google.com:443", false},
		// Unknown source IP: host default (smart), never another user's mode.
		{"172.17.0.99:5000", "www.jd.com:443", true},
		{"172.17.0.99:5000", "www.google.com:443", false},
	}
	for _, c := range cases {
		if got := p.routeDirect(c.remote, c.target); got != c.want {
			t.Errorf("routeDirect(%s, %s) = %v, want %v", c.remote, c.target, got, c.want)
		}
	}
}

func TestRouteDirectWithoutModesKeepsHostList(t *testing.T) {
	p := NewForwardProxy(ProxyConfig{DirectSuffixes: []string{"xiaohongshu.com"}})
	if p.routeDirect("172.17.0.2:1", "www.jd.com:443") {
		t.Fatal("listener without modes routed jd.com directly")
	}
	if !p.routeDirect("172.17.0.2:1", "www.xiaohongshu.com:443") {
		t.Fatal("host direct list ignored")
	}
}

func TestProxyModePersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	store := modeStoreWith(t, dir, nil)
	if _, err := store.Set(context.Background(), "t1", "alice", "direct"); err != nil {
		t.Fatal(err)
	}
	again := modeStoreWith(t, dir, nil)
	if got := again.Mode("t1", "alice"); got != ProxyModeDirect {
		t.Fatalf("restored mode = %q", got)
	}
	if got := again.Mode("t1", "bob"); got != DefaultProxyMode {
		t.Fatalf("default mode = %q", got)
	}
	// An explicit route is stored; the default route is not.
	if _, err := again.Set(context.Background(), "t1", "alice", "smart"); err != nil {
		t.Fatal(err)
	}
	if got := len(modeStoreWith(t, dir, nil).Snapshot()); got != 1 {
		t.Fatalf("explicit route stored %d entries", got)
	}
	if _, err := again.SetRoute(context.Background(), "t1", "alice", NetworkRoute{Route: desktop.RouteDefault}); err != nil {
		t.Fatal(err)
	}
	if len(modeStoreWith(t, dir, nil).Snapshot()) != 0 {
		t.Fatal("the default route should not be stored")
	}
}

func TestProxyModeSaveFailureRollsBackMemory(t *testing.T) {
	store := modeStoreWith(t, "", nil)
	if _, err := store.Set(context.Background(), "t1", "alice", ProxyModeProxy); err != nil {
		t.Fatal(err)
	}
	store.path = filepath.Join(t.TempDir(), "proxy_modes.json")
	if err := os.Mkdir(store.path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	changed, err := store.Set(context.Background(), "t1", "alice", ProxyModeDirect)
	if err == nil || changed {
		t.Fatalf("Set = %v, %v", changed, err)
	}
	if got := store.Mode("t1", "alice"); got != ProxyModeProxy {
		t.Fatalf("failed save changed live mode to %q", got)
	}
}

func TestProxyModeSwitchDropsOnlyThatDesktopsTunnels(t *testing.T) {
	store := modeStoreWith(t, "", map[string]string{
		"172.17.0.2": containerName("t1", "alice"),
		"172.17.0.8": containerName("t1", "alice"),
		"172.17.0.3": containerName("t1", "bob"),
	})
	p := NewForwardProxy(ProxyConfig{Modes: store})
	aliceClient, aliceRemote := net.Pipe()
	workClient, workRemote := net.Pipe()
	bobClient, bobRemote := net.Pipe()
	defer aliceRemote.Close()
	defer bobRemote.Close()
	defer workRemote.Close()
	p.mu.Lock()
	p.tunnel[aliceClient] = tunnelPeer{IP: "172.17.0.2"}
	p.tunnel[workClient] = tunnelPeer{IP: "172.17.0.8"}
	p.tunnel[bobClient] = tunnelPeer{IP: "172.17.0.3"}
	p.mu.Unlock()
	changed, err := store.Set(context.Background(), "t1", "alice", "direct")
	if err != nil || !changed {
		t.Fatalf("Set = %v, %v", changed, err)
	}
	if !connClosed(aliceClient) || !connClosed(workClient) {
		t.Fatal("alice's desktop or workspace tunnel survived the switch")
	}
	if connClosed(bobClient) {
		t.Fatal("bob's tunnel was closed by alice's switch")
	}
	// Same mode again: nothing changes, nothing is dropped.
	if changed, _ := store.Set(context.Background(), "t1", "bob", "smart"); changed {
		t.Fatal("re-setting the default reported a change")
	}
	if connClosed(bobClient) {
		t.Fatal("unchanged mode dropped a tunnel")
	}
}

func connClosed(c net.Conn) bool {
	_ = c.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
	_, err := c.Write([]byte{0})
	return err != nil && !strings.Contains(err.Error(), "timeout")
}

func TestDirectModeStillRefusesPrivateTargets(t *testing.T) {
	store := modeStoreWith(t, "", map[string]string{"172.17.0.2": containerName("t1", "alice")})
	if _, err := store.Set(context.Background(), "t1", "alice", "direct"); err != nil {
		t.Fatal(err)
	}
	p := NewForwardProxy(ProxyConfig{Anonymous: true, Token: "k", Modes: store})
	for _, target := range []string{"127.0.0.1:22", "169.254.169.254:80", "10.0.0.5:443", "localhost:80"} {
		req := httptest.NewRequest(http.MethodConnect, "http://"+target, nil)
		req.Host = target
		req.RemoteAddr = "172.17.0.2:40000"
		rec := httptest.NewRecorder()
		p.serveConnect(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("CONNECT %s in direct mode = %d, want 403", target, rec.Code)
		}
	}
}

func TestParseContainerIPs(t *testing.T) {
	got := parseContainerIPs("/maclaw-desktop-abc 172.17.0.2\n/other 172.17.0.9\n/maclaw-desktop-def 172.18.0.3 10.1.0.4\n/maclaw-desktop-x <no value>\n/maclaw-work-abc 172.17.0.8\n/maclaw-work- 172.17.0.7\n")
	if got["172.17.0.2"] != "maclaw-desktop-abc" || got["172.18.0.3"] != "maclaw-desktop-def" || got["10.1.0.4"] != "maclaw-desktop-def" {
		t.Fatalf("parse = %v", got)
	}
	if got["172.17.0.8"] != "maclaw-desktop-abc" {
		t.Fatalf("workspace IP = %q, want the owner's desktop", got["172.17.0.8"])
	}
	if _, ok := got["172.17.0.9"]; ok || len(got) != 4 {
		t.Fatalf("unexpected entries: %v", got)
	}
	if _, ok := got["172.17.0.7"]; ok {
		t.Fatal("a workspace with no owner key was mapped")
	}
}

func TestProxyModeHTTPEndpoint(t *testing.T) {
	svc := &Service{Run: func(context.Context, ...string) (string, error) { return "", nil }}
	svc.ProxyModes = NewProxyModeStore(t.TempDir(), nil)
	h := Handler(svc, "tok", "", nil, nil)
	post := func(body, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/desktops/proxy-mode", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := post(`{"tenant_id":"t1","user_id":"alice","mode":"direct"}`, "bad"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token = %d", rec.Code)
	}
	rec := post(`{"tenant_id":"t1","user_id":"alice","mode":"direct"}`, "tok")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"direct"`) {
		t.Fatalf("set = %d %s", rec.Code, rec.Body.String())
	}
	if svc.ProxyModes.Mode("t1", "alice") != ProxyModeDirect {
		t.Fatal("mode not stored")
	}
	if rec := post(`{"tenant_id":"t1","user_id":"alice","mode":"vpn"}`, "tok"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid mode = %d", rec.Code)
	}
}

// TestProxyModeRouteIsPerDesktopUser checks that an isolated bot gets its
// own route: the bot runs in its own container, so it must not collapse
// onto the owner's container.
func TestProxyModeRouteIsPerDesktopUser(t *testing.T) {
	store := modeStoreWith(t, "", nil)
	ctx := context.Background()
	if _, err := store.SetRoute(ctx, "t1", "owner", NetworkRoute{Route: desktop.RouteDirect}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetRoute(ctx, "t1", "owner#bot", NetworkRoute{Route: desktop.RouteProxy}); err != nil {
		t.Fatal(err)
	}
	ownerKey := containerName("t1", "owner")
	botKey := containerName("t1", "owner#bot")
	if ownerKey == "" || botKey == "" {
		t.Fatalf("container keys are empty: %q %q", ownerKey, botKey)
	}
	if ownerKey == botKey {
		t.Fatalf("the bot collapsed onto the owner's container: %q", botKey)
	}
	if got := store.Mode("t1", "owner"); got != desktop.RouteDirect {
		t.Fatalf("owner route = %q", got)
	}
	if got := store.Mode("t1", "owner#bot"); got != desktop.RouteProxy {
		t.Fatalf("bot route = %q", got)
	}
	store.mu.Lock()
	entries := len(store.modes)
	store.mu.Unlock()
	if entries != 2 {
		t.Fatalf("stored %d routes, want 2", entries)
	}
}

// TestProxyModeRouteDecisionMatrix checks the routing table of the forward
// proxy: which upstream each route picks for which target.
func TestProxyModeRouteDecisionMatrix(t *testing.T) {
	store := modeStoreWith(t, "", map[string]string{
		"172.17.0.2": containerName("t1", "direct-user"),
		"172.17.0.3": containerName("t1", "proxy-user"),
		"172.17.0.4": containerName("t1", "smart-user"),
		"172.17.0.5": containerName("t1", "custom-user"),
	})
	ctx := context.Background()
	set := func(user string, route NetworkRoute) {
		t.Helper()
		if _, err := store.SetRoute(ctx, "t1", user, route); err != nil {
			t.Fatal(err)
		}
	}
	set("direct-user", NetworkRoute{Route: desktop.RouteDirect})
	set("proxy-user", NetworkRoute{Route: desktop.RouteProxy})
	set("smart-user", NetworkRoute{Route: desktop.RouteSmart})
	set("custom-user", NetworkRoute{Route: desktop.RouteCustom, ProxyURL: "http://user:pass@custom.example:8888"})

	p := NewForwardProxy(ProxyConfig{
		Upstream:       "http://host-proxy.example:3128",
		DirectSuffixes: []string{"xiaohongshu.com"},
		Modes:          store,
	})
	decision := func(remote, target string) egressDecision {
		t.Helper()
		got, err := p.routeDecision(remote, target)
		if err != nil {
			t.Fatalf("routeDecision(%s, %s): %v", remote, target, err)
		}
		return got
	}
	// direct: dialed from this host, never through an upstream.
	got := decision("172.17.0.2:5000", "www.google.com:443")
	if !got.Direct || got.Upstream != nil {
		t.Fatalf("direct route = %+v", got)
	}
	// proxy: the host's upstream.
	got = decision("172.17.0.3:5000", "www.google.com:443")
	if got.Upstream == nil || got.Upstream.Host != "host-proxy.example:3128" {
		t.Fatalf("proxy route = %+v", got)
	}
	// smart: a mainland site is dialed here, a foreign one uses the upstream.
	got = decision("172.17.0.4:5000", "www.jd.com:443")
	if !got.Direct || got.Upstream != nil {
		t.Fatalf("smart CN target = %+v", got)
	}
	got = decision("172.17.0.4:5000", "www.google.com:443")
	if got.Direct || got.Upstream == nil || got.Upstream.Host != "host-proxy.example:3128" {
		t.Fatalf("smart foreign target = %+v", got)
	}
	// custom: the container's own proxy server, credentials included.
	got = decision("172.17.0.5:5000", "www.google.com:443")
	if got.Upstream == nil || got.Upstream.Host != "custom.example:8888" {
		t.Fatalf("custom route = %+v", got)
	}
	if got.Upstream.User == nil || got.Upstream.User.Username() != "user" {
		t.Fatalf("custom route lost the credentials: %v", got.Upstream)
	}
}

// TestProxyModeProxyRouteWithoutUpstreamDialsDirect checks the documented
// "no proxy means direct egress": the route still prefers the upstream, but
// a host without one dials the target itself instead of failing.
func TestProxyModeProxyRouteWithoutUpstreamDialsDirect(t *testing.T) {
	store := modeStoreWith(t, "", map[string]string{"172.17.0.2": containerName("t1", "alice")})
	if _, err := store.SetRoute(context.Background(), "t1", "alice", NetworkRoute{Route: desktop.RouteProxy}); err != nil {
		t.Fatal(err)
	}
	p := NewForwardProxy(ProxyConfig{Modes: store})
	got, err := p.routeDecision("172.17.0.2:5000", "www.google.com:443")
	if err != nil {
		t.Fatal(err)
	}
	if got.Upstream != nil {
		t.Fatalf("upstream = %v", got.Upstream)
	}
}

// TestProxyModeCustomRouteNeedsAProxyServer checks that a custom route
// without a usable proxy server is refused instead of falling back to a
// direct dial.
func TestProxyModeCustomRouteNeedsAProxyServer(t *testing.T) {
	store := modeStoreWith(t, "", nil)
	if _, err := store.SetRoute(context.Background(), "t1", "alice", NetworkRoute{Route: desktop.RouteCustom}); err == nil {
		t.Fatal("the custom route without a proxy server was accepted")
	}
	if _, err := store.SetRoute(context.Background(), "t1", "alice", NetworkRoute{Route: desktop.RouteCustom, ProxyURL: "ftp://proxy.example:21"}); err == nil {
		t.Fatal("the custom route with a bad proxy URL was accepted")
	}
}

// TestProxyModeLoadsOldFormatFile checks that a file written before the
// route model still loads: its values are bare mode strings.
func TestProxyModeLoadsOldFormatFile(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"modes":{"maclaw-desktop-abc":"smart","maclaw-desktop-def":"proxy","maclaw-desktop-ghi":"direct","maclaw-desktop-jkl":"always"}}`
	if err := os.WriteFile(filepath.Join(dir, "proxy_modes.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewProxyModeStore(dir, nil)
	store.mu.Lock()
	got := map[string]string{}
	for name, route := range store.modes {
		got[name] = route
	}
	store.mu.Unlock()
	want := map[string]string{
		"maclaw-desktop-abc": desktop.RouteSmart,
		"maclaw-desktop-def": desktop.RouteProxy,
		"maclaw-desktop-ghi": desktop.RouteDirect,
		"maclaw-desktop-jkl": desktop.RouteProxy,
	}
	for name, route := range want {
		if got[name] != route {
			t.Fatalf("%s = %q, want %q", name, got[name], route)
		}
	}
}

// TestProxyModePersistsRouteServers checks that the servers a route needs
// survive a restart.
func TestProxyModePersistsRouteServers(t *testing.T) {
	dir := t.TempDir()
	store := modeStoreWith(t, dir, nil)
	route := NetworkRoute{
		Route:      desktop.RouteRelay,
		RelayURL:   "https://hub.example/api/v1/desktop-services/relay/connect",
		RelayToken: "grant-token",
	}
	if _, err := store.SetRoute(context.Background(), "t1", "alice", route); err != nil {
		t.Fatal(err)
	}
	again := modeStoreWith(t, dir, nil)
	got := again.Route("t1", "alice")
	if got.Route != desktop.RouteRelay || got.RelayURL != route.RelayURL || got.RelayToken != route.RelayToken {
		t.Fatalf("restored route = %+v", got)
	}
}

// TestProxyModeHTTPEndpointAcceptsRoute checks the route fields of the
// proxy-mode endpoint and the legacy mode field.
func TestProxyModeHTTPEndpointAcceptsRoute(t *testing.T) {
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
	rec := post(`{"tenant_id":"t1","user_id":"alice","route":"custom","proxy_url":"http://user:pass@proxy.example:8888"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"custom"`) {
		t.Fatalf("custom route = %d %s", rec.Code, rec.Body.String())
	}
	setting := svc.ProxyModes.Setting("t1", "alice")
	if setting.Route != desktop.RouteCustom || setting.ProxyURL != "http://user:pass@proxy.example:8888" {
		t.Fatalf("stored setting = %+v", setting)
	}
	rec = post(`{"tenant_id":"t1","user_id":"alice","route":"relay","relay_url":"https://hub.example/api/v1/desktop-services/relay/connect","relay_token":"grant"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("relay route = %d %s", rec.Code, rec.Body.String())
	}
	stored := svc.ProxyModes.Route("t1", "alice")
	if stored.Route != desktop.RouteRelay || stored.RelayURL == "" || stored.RelayToken != "grant" {
		t.Fatalf("stored route = %+v", stored)
	}
	if rec := post(`{"tenant_id":"t1","user_id":"alice","route":"vpn"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad route = %d", rec.Code)
	}
	if rec := post(`{"tenant_id":"t1","user_id":"alice","route":"custom"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("custom route without a proxy server = %d", rec.Code)
	}
	if rec := post(`{"tenant_id":"t1","user_id":"alice","route":"relay"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("relay route without a relay URL = %d", rec.Code)
	}
	// The legacy mode field still works and maps onto the same routes.
	if rec := post(`{"tenant_id":"t1","user_id":"bob","mode":"direct"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"direct"`) {
		t.Fatalf("legacy mode = %d %s", rec.Code, rec.Body.String())
	}
}

// The first connection of a bot triggers the listing that finds the owner's
// address. The connections that arrive while it runs wait for it instead of
// being refused: the address they are looking for is in that listing.
func TestOwnerCheckWaitsForTheListingItStarted(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	owner := containerName("t1", "alice")
	store := NewProxyModeStore(t.TempDir(), func(context.Context) (map[string]string, error) {
		once.Do(func() {
			close(started)
			<-release
		})
		return map[string]string{"172.17.0.2": owner}, nil
	})
	botUser := "alice" + desktop.BotUserSep + "bot1"
	first := make(chan bool, 1)
	go func() { first <- store.OwnerAllows(context.Background(), "t1", botUser, "172.17.0.2") }()
	<-started
	// A second check arrives while the listing runs: it waits for it
	// rather than refusing the connection.
	second := make(chan bool, 1)
	go func() { second <- store.OwnerAllows(context.Background(), "t1", botUser, "172.17.0.2") }()
	select {
	case allowed := <-second:
		t.Fatalf("the second check answered %v while the listing was running", allowed)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if !<-first {
		t.Fatal("the first check was refused")
	}
	if !<-second {
		t.Fatal("the second check was refused")
	}
}
