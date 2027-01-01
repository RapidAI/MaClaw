package desktopd

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// modeStoreWithFallback is a store whose listing knows the fallback key of
// an address: a phone of a bot without a route of its own leaves the
// machine with its account.
func modeStoreWithFallback(t *testing.T, dir string, ips, fallbacks map[string]string) *ProxyModeStore {
	t.Helper()
	return NewProxyModeStore(dir, func(context.Context) (map[string]string, error) {
		out := map[string]string{}
		for ip, key := range ips {
			value := key + "\x00holder"
			if fallback := fallbacks[ip]; fallback != "" {
				value += "\x00" + fallback
			}
			out[ip] = value
		}
		return out, nil
	})
}

// TestBotProxyEntryIsItsOwnPort checks that every bot gets a proxy entry of
// its own: its own port, and its own URL. Two bots must never share one
// entry, or the second bot would leave the machine by the first bot's
// route.
func TestBotProxyEntryIsItsOwnPort(t *testing.T) {
	store := NewProxyModeStore(t.TempDir(), nil)
	proxy := NewForwardProxy(ProxyConfig{Addr: "127.0.0.1:0", Anonymous: true, Modes: store})
	if err := proxy.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = proxy.Stop() }()

	svc := &Service{ProxyModes: store, DesktopProxyURL: "http://127.0.0.1:18083"}
	svc.SetEgressProxy(proxy)

	first := "alice" + desktop.BotUserSep + "bot1"
	second := "alice" + desktop.BotUserSep + "bot2"
	entry, err := svc.ensureBotProxy("t1", first, desktop.BotDesktopTypeLinux)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(entry.URL, "http://127.0.0.1:") || entry.Port == "" {
		t.Fatalf("entry = %+v", entry)
	}
	other, err := svc.ensureBotProxy("t1", second, desktop.BotDesktopTypeLinux)
	if err != nil {
		t.Fatal(err)
	}
	if other.Addr == entry.Addr {
		t.Fatalf("two bots share the proxy entry %s", entry.Addr)
	}
	// The same bot keeps the same entry.
	again, err := svc.ensureBotProxy("t1", first, desktop.BotDesktopTypeLinux)
	if err != nil {
		t.Fatal(err)
	}
	if again.Addr != entry.Addr {
		t.Fatalf("the bot's entry changed: %s -> %s", entry.Addr, again.Addr)
	}
	// Giving the entry back closes the port.
	svc.dropBotProxy(first)
	if svc.botProxyURL(first) != "" {
		t.Fatal("the dropped entry is still in use")
	}
	if proxy.HasListener(entry.Addr) {
		t.Fatalf("the dropped entry still listens on %s", entry.Addr)
	}
}

// TestBotProxyEntrySurvivesARestart checks that the entry of a bot is
// opened again with the same port after the host restarted: the bot's
// browser holds the URL of its entry.
func TestBotProxyEntrySurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	store := NewProxyModeStore(dir, nil)
	proxy := NewForwardProxy(ProxyConfig{Addr: "127.0.0.1:0", Anonymous: true, Modes: store})
	if err := proxy.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc := &Service{ProxyModes: store, DesktopProxyURL: "http://127.0.0.1:18083"}
	svc.SetEgressProxy(proxy)
	bot := "alice" + desktop.BotUserSep + "bot1"
	entry, err := svc.ensureBotProxy("t1", bot, desktop.BotDesktopTypeLinux)
	if err != nil {
		t.Fatal(err)
	}
	_ = proxy.Stop()

	// The host restarts: the store reads the file again and the proxy
	// opens the same entry.
	store2 := NewProxyModeStore(dir, nil)
	proxy2 := NewForwardProxy(ProxyConfig{Addr: "127.0.0.1:0", Anonymous: true, Modes: store2})
	if err := proxy2.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = proxy2.Stop() }()
	svc2 := &Service{ProxyModes: store2, DesktopProxyURL: "http://127.0.0.1:18083"}
	svc2.SetEgressProxy(proxy2)
	again := svc2.botProxy(bot)
	if again == nil {
		t.Fatal("the entry was not opened again")
	}
	if again.URL != entry.URL {
		t.Fatalf("entry = %s, want %s", again.URL, entry.URL)
	}
}

func TestWindowsBotDoesNotOpenALinuxProxyEntry(t *testing.T) {
	svc := &Service{DesktopProxyURL: "http://127.0.0.1:18083"}
	bot := "alice" + desktop.BotUserSep + "bot1"
	applied, reason, proxyURL := svc.applyBotNetwork(context.Background(), "t1", bot, desktop.BotDesktopTypeWindows)
	if !applied || reason != "" || proxyURL != "" {
		t.Fatalf("windows proxy = %v %q %q", applied, reason, proxyURL)
	}
	if svc.botProxyURL(bot) != "" {
		t.Fatal("a PocketNT bot opened a Linux proxy entry")
	}
}

// TestBotChainFollowsTheAccountRoute checks that a bot that follows the
// account leaves the machine by the account's current route: the account's
// route may change while the bot keeps the one it chose.
func TestBotChainFollowsTheAccountRoute(t *testing.T) {
	store := NewProxyModeStore(t.TempDir(), nil)
	botUser := "alice" + desktop.BotUserSep + "bot1"
	if _, err := store.SetRouteChain(context.Background(), "t1", "alice", []NetworkRoute{{Route: desktop.RouteDirect}}); err != nil {
		t.Fatal(err)
	}
	// The bot follows the account: it has no route of its own.
	if _, err := store.SetRouteChain(context.Background(), "t1", botUser, []NetworkRoute{{Route: desktop.RouteDefault}, {Route: desktop.RouteDirect}}); err != nil {
		t.Fatal(err)
	}
	chain := store.chainForUser("t1", botUser)
	if len(chain) == 0 || chain[0].Route != desktop.RouteDirect {
		t.Fatalf("bot chain = %+v", chain)
	}
	// The account switches: the bot follows it without a push of its own.
	if _, err := store.SetRouteChain(context.Background(), "t1", "alice", []NetworkRoute{{Route: desktop.RouteProxy}}); err != nil {
		t.Fatal(err)
	}
	chain = store.chainForUser("t1", botUser)
	if len(chain) == 0 || chain[0].Route != desktop.RouteProxy {
		t.Fatalf("bot chain = %+v", chain)
	}
	// A bot with a route of its own keeps it, and the account's route
	// comes next.
	if _, err := store.SetRouteChain(context.Background(), "t1", botUser, []NetworkRoute{{Route: desktop.RouteSmart}}); err != nil {
		t.Fatal(err)
	}
	chain = store.chainForUser("t1", botUser)
	if len(chain) != 2 || chain[0].Route != desktop.RouteSmart || chain[1].Route != desktop.RouteProxy {
		t.Fatalf("bot chain = %+v", chain)
	}
}

// TestBotListenerRoutesByTheBot checks that a connection on a bot's own
// port is routed by that bot's route, while the account's address keeps
// the account's route.
func TestBotListenerRoutesByTheBot(t *testing.T) {
	store := modeStoreWith(t, "", map[string]string{"172.17.0.2": containerName("t1", "alice")})
	botUser := "alice" + desktop.BotUserSep + "bot1"
	if _, err := store.SetRouteChain(context.Background(), "t1", botUser, []NetworkRoute{{Route: desktop.RouteDirect}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetRouteChain(context.Background(), "t1", "alice", []NetworkRoute{{Route: desktop.RouteProxy}}); err != nil {
		t.Fatal(err)
	}
	p := NewForwardProxy(ProxyConfig{Modes: store})

	botRequest := httptest.NewRequest(http.MethodConnect, "http://www.google.com:443", nil)
	botRequest = botRequest.WithContext(context.WithValue(botRequest.Context(), proxyRouteOwnerKey{}, ProxyRouteKey{TenantID: "t1", UserID: botUser}))
	chain, err := p.routeChain(botRequest, "www.google.com:443")
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) == 0 || chain[0].Route != desktop.RouteDirect || !chain[0].Direct {
		t.Fatalf("bot chain = %+v", chain)
	}

	accountRequest := httptest.NewRequest(http.MethodConnect, "http://www.google.com:443", nil)
	accountRequest.RemoteAddr = "172.17.0.2:5000"
	chain, err = p.routeChain(accountRequest, "www.google.com:443")
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) == 0 || chain[0].Route != desktop.RouteProxy {
		t.Fatalf("account chain = %+v", chain)
	}
}

// TestBotChainFallsBackToTheAccount checks that a bot without a route of its
// own leaves the machine with its account: the account's chain is the one
// that applies to it.
func TestBotChainFallsBackToTheAccount(t *testing.T) {
	store := NewProxyModeStore(t.TempDir(), nil)
	botUser := "alice" + desktop.BotUserSep + "bot1"
	if _, err := store.SetRouteChain(context.Background(), "t1", "alice", []NetworkRoute{{Route: desktop.RouteProxy}}); err != nil {
		t.Fatal(err)
	}
	chain := store.chainForUser("t1", botUser)
	if len(chain) == 0 || chain[0].Route != desktop.RouteProxy {
		t.Fatalf("bot chain = %+v", chain)
	}
	route := store.routeForUser("t1", botUser)
	if route.Route != desktop.RouteProxy {
		t.Fatalf("bot route = %+v", route)
	}
}

// TestRedroidAddressMapsToTheBotOfItsOwn checks that the address of a
// phone is the address of the bot that drives it: the route stored for that
// bot is the route the phone uses. A bot without a route of its own leaves
// the machine with its account.
func TestRedroidAddressMapsToTheBotOfItsOwn(t *testing.T) {
	tenant := "t1"
	botUser := "alice" + desktop.BotUserSep + "bot1"
	text := "/maclaw-redroid-phone|" + tenant + "|" + botUser + " 172.19.0.8\n" +
		"/maclaw-desktop-abc|" + tenant + "|alice 172.18.0.2\n"
	owners, holders, fallbacks := parseContainerIPRecords(text)
	if owners["172.19.0.8"] != containerName(tenant, botUser) {
		t.Fatalf("phone owner = %q", owners["172.19.0.8"])
	}
	if fallbacks["172.19.0.8"] != containerName(tenant, "alice") {
		t.Fatalf("phone fallback = %q", fallbacks["172.19.0.8"])
	}
	if holders["172.19.0.8"] != "maclaw-redroid-phone" {
		t.Fatalf("phone holder = %q", holders["172.19.0.8"])
	}
	if owners["172.18.0.2"] != "maclaw-desktop-abc" {
		t.Fatalf("desktop owner = %q", owners["172.18.0.2"])
	}

	store := modeStoreWithFallback(t, "", map[string]string{"172.19.0.8": containerName(tenant, botUser)},
		map[string]string{"172.19.0.8": containerName(tenant, "alice")})
	if _, err := store.SetRouteChain(context.Background(), tenant, "alice", []NetworkRoute{{Route: desktop.RouteProxy}}); err != nil {
		t.Fatal(err)
	}
	chain := store.chainForIP("172.19.0.8")
	if len(chain) == 0 || chain[0].Route != desktop.RouteProxy {
		t.Fatalf("phone chain = %+v", chain)
	}
	if _, err := store.SetRouteChain(context.Background(), tenant, botUser, []NetworkRoute{{Route: desktop.RouteDirect}}); err != nil {
		t.Fatal(err)
	}
	chain = store.chainForIP("172.19.0.8")
	if len(chain) == 0 || chain[0].Route != desktop.RouteDirect {
		t.Fatalf("phone chain = %+v", chain)
	}
}

// TestBotProxyReachesTheBotDisplay checks that the proxy of a bot reaches
// the bot's own browser: the screen is opened with the URL of the entry,
// and a screen that is already open is told about it.
func TestBotProxyReachesTheBotDisplay(t *testing.T) {
	var calls []string
	svc := &Service{}
	svc.Run = func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		calls = append(calls, line)
		switch {
		case strings.Contains(line, "desktop_supervisor.py ensure"):
			return `{"display":":23","cdp_port":19020,"token":"` + strings.Repeat("b", 32) + `"}`, nil
		case strings.Contains(line, "desktop_supervisor.py display"):
			return `{"display":":23","running":true}`, nil
		}
		return `{"ok":true}`, nil
	}
	botUser := desktop.BotDesktopUser("alice", "bot1")
	url := "http://172.17.0.1:19201"
	svc.setBotProxy(botUser, &botProxyEntry{Port: "19201", Addr: "172.17.0.1:19201", URL: url, Tenant: "t1", User: botUser, Type: desktop.BotDesktopTypeLinux})
	botKey, err := desktop.BotKey("t1", "alice", "bot1")
	if err != nil {
		t.Fatal(err)
	}
	spec := Spec{TenantID: "t1", UserID: "alice", BotID: "bot1"}
	if err := svc.ensureBotScreen(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(calls, "\n")
	if !strings.Contains(joined, "ensure "+botKey+" "+url) {
		t.Fatalf("the bot's screen was opened without its own proxy:\n%s", joined)
	}
	// A screen that is already open is told about the route.
	calls = nil
	if err := svc.deliverBotProxy(context.Background(), "t1", botUser, url); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(calls, "\n")
	if !strings.Contains(joined, "bot-proxy "+botKey+" "+url) {
		t.Fatalf("the bot's browser was not told about its proxy:\n%s", joined)
	}
}

// TestBotProxyWaitsForItsScreen checks that a bot whose screen is not open
// still gets its route: the entry of its own is opened and remembered, and
// the URL is handed over with the next start of the screen.
func TestBotProxyWaitsForItsScreen(t *testing.T) {
	store := NewProxyModeStore(t.TempDir(), nil)
	proxy := NewForwardProxy(ProxyConfig{Addr: "127.0.0.1:0", Anonymous: true, Modes: store})
	if err := proxy.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = proxy.Stop() }()
	svc := &Service{ProxyModes: store, DesktopProxyURL: "http://127.0.0.1:18083"}
	svc.SetEgressProxy(proxy)
	var calls []string
	svc.Run = func(_ context.Context, args ...string) (string, error) {
		line := strings.Join(args, " ")
		calls = append(calls, line)
		if strings.Contains(line, "desktop_supervisor.py display") {
			return `{"display":":23","running":false}`, nil
		}
		return `{"ok":true}`, nil
	}
	botUser := desktop.BotDesktopUser("alice", "bot1")
	applied, reason, url := svc.applyBotNetwork(context.Background(), "t1", botUser, desktop.BotDesktopTypeLinux)
	if !applied || reason != "" || url == "" {
		t.Fatalf("applied=%v reason=%q url=%q", applied, reason, url)
	}
	if strings.Contains(strings.Join(calls, "\n"), "bot-proxy") {
		t.Fatalf("the proxy was pushed to a screen that is not open:\n%s", strings.Join(calls, "\n"))
	}
	// The entry is remembered, so the screen gets it when it opens.
	if svc.botProxyURL(botUser) != url {
		t.Fatalf("the bot's entry is %q, want %q", svc.botProxyURL(botUser), url)
	}
}

// A port another process on this host holds is skipped: the bot still gets
// an entry of its own on the next free port instead of losing its route.
func TestBotProxySkipsAPortAnotherProcessHolds(t *testing.T) {
	store := NewProxyModeStore(t.TempDir(), nil)
	proxy := NewForwardProxy(ProxyConfig{Addr: "127.0.0.1:0", Anonymous: true, Modes: store})
	if err := proxy.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = proxy.Stop() }()
	svc := &Service{ProxyModes: store, DesktopProxyURL: "http://127.0.0.1:18083"}
	svc.SetEgressProxy(proxy)
	// Another process holds a port of the segment.
	held, err := net.Listen("tcp", "127.0.0.1:19250")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	bot := "alice" + desktop.BotUserSep + "bot1"
	entry, err := svc.ensureBotProxyOn("t1", bot, desktop.BotDesktopTypeLinux, "19250")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Port == "19250" {
		t.Fatalf("the bot took the port another process holds: %+v", entry)
	}
	if entry.Port == "" || entry.URL == "" {
		t.Fatalf("the bot has no entry of its own: %+v", entry)
	}
}

// A bot with a custom proxy of its own and an account with another custom
// proxy keeps both: the account's proxy is the bot's fallback, the way the
// Hub builds the chain.
func TestBotChainKeepsTheAccountCustomProxyBelowTheBotsOwn(t *testing.T) {
	store := NewProxyModeStore(t.TempDir(), nil)
	botUser := "alice" + desktop.BotUserSep + "bot1"
	if _, err := store.SetRouteChain(context.Background(), "t1", "alice", []NetworkRoute{
		{Route: desktop.RouteCustom, ProxyURL: "http://account.example:8080"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetRouteChain(context.Background(), "t1", botUser, []NetworkRoute{
		{Route: desktop.RouteCustom, ProxyURL: "http://bot.example:8080"},
	}); err != nil {
		t.Fatal(err)
	}
	chain := store.chainForUser("t1", botUser)
	if len(chain) != 3 {
		t.Fatalf("bot chain = %+v", chain)
	}
	if chain[0].Route != desktop.RouteCustom || chain[0].ProxyURL != "http://bot.example:8080" {
		t.Fatalf("the bot's own route is not first: %+v", chain)
	}
	if chain[1].Route != desktop.RouteCustom || chain[1].ProxyURL != "http://account.example:8080" {
		t.Fatalf("the account's route is not the bot's fallback: %+v", chain)
	}
	if chain[2].Route != DefaultProxyMode {
		t.Fatalf("the built-in default is not the last resort: %+v", chain)
	}
}
