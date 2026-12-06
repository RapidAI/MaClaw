package desktopd

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Desktop egress routes. The route is chosen per user desktop container
// and decided inside the bridge forward-proxy listener by the connection's
// source IP, so switching never changes the container's env (no rebuild, no
// browser restart, logins kept). The mode names below are the legacy
// vocabulary; they map onto the desktop.Route* values.
const (
	// ProxyModeProxy: everything goes through the upstream except the host's
	// DirectSuffixes (the behavior before modes existed).
	ProxyModeProxy = desktop.RouteProxy
	// ProxyModeDirect: everything is dialed from this host.
	ProxyModeDirect = desktop.RouteDirect
	// ProxyModeSmart: mainland sites (cnrules.go) and DirectSuffixes are
	// dialed directly, everything else through the upstream.
	ProxyModeSmart = desktop.RouteSmart
	// DefaultProxyMode applies to users without a stored route and to
	// connections whose source IP maps to no known desktop.
	DefaultProxyMode = ProxyModeSmart
)

// NormalizeProxyMode accepts proxy/direct/smart ("always" is an alias of
// proxy). An empty value returns "" (inherit the default).
func NormalizeProxyMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case ProxyModeProxy, "always":
		return ProxyModeProxy, nil
	case ProxyModeDirect:
		return ProxyModeDirect, nil
	case ProxyModeSmart:
		return ProxyModeSmart, nil
	}
	return "", fmt.Errorf("%w: proxy mode must be proxy, direct or smart", ErrInvalid)
}

// NetworkRoute is one desktop's stored egress route: the route itself plus
// the servers that route needs. The custom route names a proxy server; the
// relay route names the Hub connect endpoint and the grant token.
type NetworkRoute struct {
	Route      string `json:"route,omitempty"`
	ProxyURL   string `json:"proxy_url,omitempty"`
	RelayURL   string `json:"relay_url,omitempty"`
	RelayToken string `json:"relay_token,omitempty"`
}

// Setting returns the route as a desktop.NetworkSetting: the route and the
// proxy server of the custom route.
func (r NetworkRoute) Setting() desktop.NetworkSetting {
	return desktop.NetworkSetting{Route: r.Route, ProxyURL: r.ProxyURL}
}

// Normalized checks the route and the servers it needs. A route outside the
// desktop vocabulary, a custom route without a proxy server and a relay
// route without a connect URL or a token are all refused.
func (r NetworkRoute) Normalized() (NetworkRoute, error) {
	setting, err := r.Setting().Normalized()
	if err != nil {
		return NetworkRoute{}, err
	}
	out := NetworkRoute{
		Route:      setting.Route,
		ProxyURL:   setting.ProxyURL,
		RelayURL:   strings.TrimSpace(r.RelayURL),
		RelayToken: strings.TrimSpace(r.RelayToken),
	}
	switch out.Route {
	case desktop.RouteRelay:
		if out.RelayURL == "" {
			return NetworkRoute{}, fmt.Errorf("%w: the relay route needs a relay URL", ErrInvalid)
		}
		if out.RelayToken == "" {
			return NetworkRoute{}, fmt.Errorf("%w: the relay route needs a relay token", ErrInvalid)
		}
		if err := validateRelayURL(out.RelayURL); err != nil {
			return NetworkRoute{}, err
		}
		out.ProxyURL = ""
	case desktop.RouteCustom:
		out.RelayURL = ""
		out.RelayToken = ""
	default:
		out.ProxyURL = ""
		out.RelayURL = ""
		out.RelayToken = ""
	}
	return out, nil
}

// validateRelayURL checks the Hub connect endpoint of the relay route: an
// absolute http(s) URL with a host.
func validateRelayURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" {
		return fmt.Errorf("%w: the relay URL is not a URL", ErrInvalid)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: the relay URL must be http or https", ErrInvalid)
	}
	return nil
}

// UnmarshalJSON accepts the legacy shape (a bare route string) and the
// object shape, so a file written before the route model still loads.
func (r *NetworkRoute) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*r = NetworkRoute{}
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var route string
		if err := json.Unmarshal(data, &route); err != nil {
			return err
		}
		*r = NetworkRoute{Route: route}
		return nil
	}
	type plain NetworkRoute
	var out plain
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	*r = NetworkRoute(out)
	return nil
}

// MarshalJSON writes a bare route string when the route needs no server, so
// the file stays readable by a desktopd that only knows the old modes.
func (r NetworkRoute) MarshalJSON() ([]byte, error) {
	if r.ProxyURL == "" && r.RelayURL == "" && r.RelayToken == "" {
		return json.Marshal(r.Route)
	}
	type plain NetworkRoute
	return json.Marshal(plain(r))
}

// proxyRouteExtra carries what the route alone does not say: the proxy
// server of the custom route and the relay details of the relay route.
type proxyRouteExtra struct {
	ProxyURL   string `json:"proxy_url,omitempty"`
	RelayURL   string `json:"relay_url,omitempty"`
	RelayToken string `json:"relay_token,omitempty"`
}

// routeExtra is the part of a route that is not the route itself.
func routeExtra(route NetworkRoute) proxyRouteExtra {
	return proxyRouteExtra{
		ProxyURL:   route.ProxyURL,
		RelayURL:   route.RelayURL,
		RelayToken: route.RelayToken,
	}
}

// effectiveRoute maps a route to the behaviour it produces on this host:
// the default route follows the host's default mode.
func effectiveRoute(route string) string {
	if route == "" || route == desktop.RouteDefault {
		return DefaultProxyMode
	}
	return route
}

// ContainerIPResolver lists the bridge IPs of running desktop containers,
// keyed by IP with the container name as value.
type ContainerIPResolver func(ctx context.Context) (map[string]string, error)

// proxyModeRefreshGap is how long a successful listing stays trusted, and
// how often an unknown or untrusted address may start another docker
// listing. lastRefresh throttles attempts, including ones that fail; a
// failed listing does not renew trust. A release this process did not see
// (dockerd restart, crash-restart) is picked up on the next lookup once the
// gap has elapsed. The duration is the reconciliation period; do not
// shorten it to chase one connection.
const proxyModeRefreshGap = 5 * time.Second

// proxyModeLookupTimeout bounds one docker listing. A forced reload after a
// move and an unknown-IP lookup share it. It is not the refresh gap.
const proxyModeLookupTimeout = 5 * time.Second

// ProxyModeStore keeps each desktop container's egress route (persisted
// to stateDir/proxy_modes.json) and the source IP → container map the
// listener uses to find it.
type ProxyModeStore struct {
	path     string
	resolver ContainerIPResolver
	now      func() time.Time

	mu sync.Mutex
	// modes is the container name → route map. It stays a plain string map:
	// the route is the one thing every consumer of the store needs.
	modes map[string]string
	// extras carries the servers a route needs: the proxy server of the
	// custom route, the connect endpoint and token of the relay route.
	extras map[string]proxyRouteExtra
	// fallbacks carries the routes below the stored one: the account
	// route, the tenant default, the built-in default. The desktop tries
	// them in order when the stored route cannot be served.
	fallbacks map[string][]NetworkRoute
	ips       map[string]string // source IP → container name (route key)
	holders   map[string]string // source IP → container that held it
	// ipFallbacks is the route key a source IP uses when the container
	// behind it has no route of its own: a phone of a bot without a
	// route of its own leaves the machine with its account.
	ipFallbacks map[string]string // source IP → fallback route key
	// botProxies are the proxy entries of the bots of this host, keyed
	// by the bot's desktop user.
	botProxies  map[string]BotProxyRecord
	lastRefresh time.Time // last attempt start; throttles retries
	// lastOwnerRefresh is the last owner-listing attempt. It throttles the
	// forced listing an unknown source IP may trigger, so a refused
	// connection cannot become one docker listing per request.
	lastOwnerRefresh time.Time
	// ownerRefresh is the owner listing in flight. A caller that finds
	// one waits for it instead of starting a second listing or refusing
	// the connection while the first one is still running.
	ownerRefresh chan struct{}
	appliedAt    time.Time // last time a listing was stored
	refreshGen   uint64    // started attempts
	appliedGen   uint64    // last attempt whose result was stored
	releaseSeq   uint64    // observed releases; stale listings must not undo them
	releasing    int       // open releases; listings must not apply
	proxies      []*ForwardProxy
}

type proxyModeFile struct {
	// Modes maps a container name to its stored route. A bare route string
	// is the legacy shape; an object carries the servers the route needs.
	Modes map[string]NetworkRoute `json:"modes"`
	// Fallbacks maps a container name to the routes below the stored one,
	// in order. A file written before the chain model has none: the stored
	// route is then the whole chain.
	Fallbacks map[string][]NetworkRoute `json:"fallbacks,omitempty"`
	// BotProxies are the proxy entries of the bots of this host, keyed by
	// the bot's desktop user. The file keeps them so a restart opens the
	// same entries again: a bot's browser holds the URL of its entry and
	// would otherwise point at a port nobody listens on any more.
	BotProxies map[string]BotProxyRecord `json:"bot_proxies,omitempty"`
}

// BotProxyRecord is one bot's own proxy entry as it is kept on disk: the
// tenant it belongs to, the port it owns and the kind of its desktop.
type BotProxyRecord struct {
	Tenant string `json:"tenant"`
	Port   string `json:"port"`
	Type   string `json:"type,omitempty"`
}

// NewProxyModeStore loads stateDir/proxy_modes.json. An empty stateDir keeps
// modes in memory only.
func NewProxyModeStore(stateDir string, resolver ContainerIPResolver) *ProxyModeStore {
	s := &ProxyModeStore{
		resolver:    resolver,
		now:         time.Now,
		modes:       map[string]string{},
		extras:      map[string]proxyRouteExtra{},
		fallbacks:   map[string][]NetworkRoute{},
		ips:         map[string]string{},
		ipFallbacks: map[string]string{},
		botProxies:  map[string]BotProxyRecord{},
	}
	if strings.TrimSpace(stateDir) != "" {
		s.path = filepath.Join(stateDir, "proxy_modes.json")
		if raw, err := os.ReadFile(s.path); err == nil {
			var file proxyModeFile
			if err := json.Unmarshal(raw, &file); err != nil {
				log.Printf("[desktopd] proxy_modes.json unreadable, starting empty: %v", err)
			} else {
				// A file written before the route model holds bare mode
				// strings ("smart"); it loads into the same routes.
				for name, record := range file.Modes {
					route, err := record.Normalized()
					if err != nil {
						log.Printf("[desktopd] proxy_modes.json entry %s is unusable, ignored: %v", name, err)
						continue
					}
					if route.Route == desktop.RouteDefault {
						continue
					}
					s.modes[name] = route.Route
					if extra := routeExtra(route); extra != (proxyRouteExtra{}) {
						s.extras[name] = extra
					}
				}
				// The proxy entries of the bots of this host. A file
				// written before the per-bot entries has none.
				for user, record := range file.BotProxies {
					if strings.TrimSpace(record.Tenant) == "" || strings.TrimSpace(record.Port) == "" {
						continue
					}
					s.botProxies[user] = record
				}
				// The routes below the stored one. A file without them
				// is a one-entry chain: the stored route is the whole
				// chain.
				for name, records := range file.Fallbacks {
					var chain []NetworkRoute
					for _, record := range records {
						route, err := record.Normalized()
						if err != nil {
							log.Printf("[desktopd] proxy_modes.json fallback %s is unusable, ignored: %v", name, err)
							continue
						}
						chain = append(chain, route)
					}
					if len(chain) > 0 {
						s.fallbacks[name] = chain
					}
				}
			}
		}
	}
	return s
}

// attach registers a listener whose tunnels are closed when a route changes.
func (s *ProxyModeStore) attach(p *ForwardProxy) {
	if s == nil || p == nil {
		return
	}
	s.mu.Lock()
	s.proxies = append(s.proxies, p)
	s.mu.Unlock()
}

// Mode reports the stored route of one user's desktop, DefaultProxyMode when
// none is stored.
func (s *ProxyModeStore) Mode(tenantID, userID string) string {
	name := proxyModeContainer(tenantID, userID)
	if s == nil || name == "" {
		return DefaultProxyMode
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if route := s.modes[name]; route != "" {
		return route
	}
	return DefaultProxyMode
}

// Route reports the full stored route of one user's desktop: the route plus
// the servers that route needs. A desktop without a stored route reports the
// default route.
func (s *ProxyModeStore) Route(tenantID, userID string) NetworkRoute {
	name := proxyModeContainer(tenantID, userID)
	if s == nil || name == "" {
		return NetworkRoute{Route: desktop.RouteDefault}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	route := s.recordLocked(name)
	if route.Route == "" {
		route.Route = desktop.RouteDefault
	}
	return route
}

// Setting reports the stored network setting of one user's desktop: the
// route and the proxy server of the custom route.
func (s *ProxyModeStore) Setting(tenantID, userID string) desktop.NetworkSetting {
	return s.Route(tenantID, userID).Setting()
}

// Chain reports the stored route chain of one user's desktop: the route the
// person chose first, then the routes below it. A desktop without a stored
// route reports the default route alone.
func (s *ProxyModeStore) Chain(tenantID, userID string) []NetworkRoute {
	name := proxyModeContainer(tenantID, userID)
	if s == nil || name == "" {
		return []NetworkRoute{{Route: desktop.RouteDefault}}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chainLocked(name)
}

// chainLocked is the stored route chain of one container: the stored route
// first, then the routes below it.
func (s *ProxyModeStore) chainLocked(name string) []NetworkRoute {
	first := s.recordLocked(name)
	if first.Route == "" {
		first.Route = desktop.RouteDefault
	}
	out := make([]NetworkRoute, 0, 1+len(s.fallbacks[name]))
	out = append(out, first)
	out = append(out, s.fallbacks[name]...)
	return out
}

// chainForIP resolves the stored route chain of the container behind a
// connection's source IP: the route the person chose first, then the
// routes below it. An address that maps to no known container gets the
// host's default route alone.
func (s *ProxyModeStore) chainForIP(ip string) []NetworkRoute {
	name := s.containerForIP(ip)
	if name == "" {
		return []NetworkRoute{{Route: DefaultProxyMode}}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A phone of a bot is listed under that bot's key, with the account
	// as the key its chain is composed from.
	if account := s.ipFallbacks[ip]; account != "" {
		return s.composeBotChainLocked(name, account)
	}
	return s.chainLocked(name)
}

// chainForUser resolves the stored route chain of one desktop user: the
// route the person chose for that bot first, then the routes below it.
//
// A bot without a route of its own leaves the machine with its account, so
// the account's chain is used for it. A bot with a route of its own uses
// that chain, whose first entry is the bot's own route and whose lower
// entries are the account route, the tenant default and the built-in one.
func (s *ProxyModeStore) chainForUser(tenantID, userID string) []NetworkRoute {
	name := proxyModeContainer(tenantID, userID)
	if name == "" {
		return []NetworkRoute{{Route: DefaultProxyMode}}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	owner, botID := desktop.SplitDesktopUser(userID)
	if botID == "" {
		return s.chainLocked(name)
	}
	ownerName := proxyModeContainer(tenantID, owner)
	if ownerName == "" {
		return s.chainLocked(name)
	}
	return s.composeBotChainLocked(name, ownerName)
}

// composeBotChainLocked is the route chain of one bot: the route the bot
// chose itself first, then the account's chain as it is right now, then
// the built-in default.
//
// The account's chain is read live on purpose: the account's route may
// change while the bot keeps the one it chose, and a bot that follows the
// account must follow it without a push of its own. The routes the Hub
// sent with the bot are not read here: they name the same chain, and the
// account's own copy is the one that is current.
func (s *ProxyModeStore) composeBotChainLocked(botKey, accountKey string) []NetworkRoute {
	out := []NetworkRoute{}
	seen := map[string]bool{}
	add := func(entry NetworkRoute) {
		name := strings.TrimSpace(entry.Route)
		// The default route is not a route of its own: it means the
		// host's default, and the chain below says what to use.
		if name == "" || name == desktop.RouteDefault {
			return
		}
		// The same route with another server is another way out: the
		// bot's own custom proxy and the account's are both kept, the
		// way the Hub keeps them.
		key := name + "\x00" + strings.TrimSpace(entry.ProxyURL)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, entry)
	}
	add(s.botOwnRouteLocked(botKey, accountKey))
	for _, entry := range s.chainLocked(accountKey) {
		add(entry)
	}
	// The built-in default is the last resort: it always works.
	add(NetworkRoute{Route: DefaultProxyMode})
	if len(out) == 0 {
		out = []NetworkRoute{{Route: DefaultProxyMode}}
	}
	return out
}

// botOwnRouteLocked is the route one bot chose itself. A bot that follows
// the account has none: the route stored for it then is the account's, and
// the account's chain is read live for it.
func (s *ProxyModeStore) botOwnRouteLocked(botKey, accountKey string) NetworkRoute {
	own := s.recordLocked(botKey)
	if own.Route == "" || own.Route == desktop.RouteDefault {
		return NetworkRoute{}
	}
	if sameRouteEntry(own, s.recordLocked(accountKey)) {
		// The stored route is the account's: the bot follows it.
		return NetworkRoute{}
	}
	return own
}

// sameRouteEntry reports whether two stored routes are the same route: the
// same name and the same servers. The relay grant is left out: every push
// mints a fresh one.
func sameRouteEntry(a, b NetworkRoute) bool {
	return a.Route == b.Route && a.ProxyURL == b.ProxyURL && a.RelayURL == b.RelayURL
}

// routeForUser reports the full stored route of one desktop user: the route
// plus the servers it needs. A bot without a route of its own reports the
// account's route.
func (s *ProxyModeStore) routeForUser(tenantID, userID string) NetworkRoute {
	name := proxyModeContainer(tenantID, userID)
	if name == "" {
		return NetworkRoute{Route: DefaultProxyMode}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	owner, botID := desktop.SplitDesktopUser(userID)
	if botID == "" {
		route := s.recordLocked(name)
		if route.Route == "" {
			route.Route = DefaultProxyMode
		}
		return route
	}
	ownerName := proxyModeContainer(tenantID, owner)
	if ownerName == "" {
		route := s.recordLocked(name)
		if route.Route == "" {
			route.Route = DefaultProxyMode
		}
		return route
	}
	if own := s.botOwnRouteLocked(name, ownerName); own.Route != "" {
		return own
	}
	if accountRoute := s.recordLocked(ownerName); accountRoute.Route != "" {
		return accountRoute
	}
	return NetworkRoute{Route: DefaultProxyMode}
}

// recordLocked is the stored route of one container: the route plus the
// servers it needs.
func (s *ProxyModeStore) recordLocked(name string) NetworkRoute {
	extra := s.extras[name]
	return NetworkRoute{
		Route:      s.modes[name],
		ProxyURL:   extra.ProxyURL,
		RelayURL:   extra.RelayURL,
		RelayToken: extra.RelayToken,
	}
}

// Set stores one user's route from a legacy mode name ("proxy", "direct",
// "smart"; "always" is an alias of "proxy"). An empty name resets the
// desktop to the default route. It reports whether the route changed.
func (s *ProxyModeStore) Set(ctx context.Context, tenantID, userID, mode string) (bool, error) {
	route, err := desktop.NormalizeNetworkRoute(mode)
	if err != nil {
		return false, err
	}
	return s.SetRoute(ctx, tenantID, userID, NetworkRoute{Route: route})
}

// SetRoute stores one user's first route and keeps the routes below it: a
// push that carries only the route does not drop the fallbacks an earlier
// push installed. It reports whether the route changed.
func (s *ProxyModeStore) SetRoute(ctx context.Context, tenantID, userID string, route NetworkRoute) (bool, error) {
	if s == nil {
		return false, fmt.Errorf("%w: proxy modes are not enabled on this host", ErrInvalid)
	}
	normalized, err := route.Normalized()
	if err != nil {
		return false, err
	}
	name := proxyModeContainer(tenantID, userID)
	if name == "" {
		return false, fmt.Errorf("%w: tenant_id and user_id are required", ErrInvalid)
	}
	s.mu.Lock()
	chain := append([]NetworkRoute{normalized}, s.fallbacks[name]...)
	s.mu.Unlock()
	return s.SetRouteChain(ctx, tenantID, userID, chain)
}

// SetRouteChain stores one user's whole route chain: the route the person
// chose first, then the routes below it (the account route, the tenant
// default, the built-in default). The desktop tries the entries in order
// and falls back to the next one when a route cannot be served. When the
// chain changed, that desktop's open tunnels are closed so keep-alive
// connections re-dial on the new route. It reports whether the chain
// changed.
func (s *ProxyModeStore) SetRouteChain(ctx context.Context, tenantID, userID string, chain []NetworkRoute) (bool, error) {
	if s == nil {
		return false, fmt.Errorf("%w: proxy modes are not enabled on this host", ErrInvalid)
	}
	normalized, err := normalizeRouteChain(chain)
	if err != nil {
		return false, err
	}
	name := proxyModeContainer(tenantID, userID)
	if name == "" {
		return false, fmt.Errorf("%w: tenant_id and user_id are required", ErrInvalid)
	}
	s.mu.Lock()
	stored := s.modes[name]
	storedExtra := s.extras[name]
	storedFallbacks := s.fallbacks[name]
	previous := s.chainLocked(name)
	first := normalized[0]
	newExtra := routeExtra(first)
	if first.Route == desktop.RouteDefault {
		// The default route is not stored: a desktop without a route
		// follows the host's default.
		delete(s.modes, name)
		delete(s.extras, name)
	} else {
		s.modes[name] = first.Route
		if newExtra != (proxyRouteExtra{}) {
			s.extras[name] = newExtra
		} else {
			delete(s.extras, name)
		}
	}
	if len(normalized) > 1 {
		s.fallbacks[name] = normalized[1:]
	} else {
		delete(s.fallbacks, name)
	}
	err = s.persistLocked()
	if err != nil {
		if stored == "" {
			delete(s.modes, name)
		} else {
			s.modes[name] = stored
		}
		if storedExtra == (proxyRouteExtra{}) {
			delete(s.extras, name)
		} else {
			s.extras[name] = storedExtra
		}
		if len(storedFallbacks) == 0 {
			delete(s.fallbacks, name)
		} else {
			s.fallbacks[name] = storedFallbacks
		}
		s.mu.Unlock()
		return false, err
	}
	s.mu.Unlock()
	// A route that behaves like the stored one is not a change: the default
	// route and the host's default mode are the same behaviour, so the
	// tunnels do not have to be dropped.
	if !routeChainChanged(previous, normalized) {
		return false, nil
	}
	// The mode is already stored. The HTTP request that asked for the
	// switch often dies while docker is still listing; a cancelled listing
	// would keep the previous address owners and block the gap recheck, so
	// a recycled address would wear this user's new mode. When the last
	// successful listing is already older than the gap, those addresses may
	// have been handed to someone else, so a failed reload must not close
	// their tunnels.
	s.refreshForced(ctx)
	s.mu.Lock()
	if s.now().Sub(s.appliedAt) >= proxyModeRefreshGap {
		s.mu.Unlock()
		return true, nil
	}
	var ips []string
	for ip, container := range s.ips {
		if container == name {
			ips = append(ips, ip)
		}
	}
	proxies := append([]*ForwardProxy{}, s.proxies...)
	s.mu.Unlock()
	for _, p := range proxies {
		p.closeTunnelsFrom(ips)
	}
	if _, botID := desktop.SplitDesktopUser(userID); botID != "" {
		// A bot of its own leaves through its own proxy entry. Its
		// tunnels belong to that entry, not to the account's container
		// address, which the account's own desktop shares: closing the
		// account's tunnels would cut the account off as well.
		key := ProxyRouteKey{TenantID: tenantID, UserID: userID}
		for _, p := range proxies {
			p.closeTunnelsForKey(key)
		}
	}
	return true, nil
}

// normalizeRouteChain checks every route of a chain. An empty chain is the
// default route: a desktop without a route follows the host's default.
func normalizeRouteChain(chain []NetworkRoute) ([]NetworkRoute, error) {
	if len(chain) == 0 {
		return []NetworkRoute{{Route: desktop.RouteDefault}}, nil
	}
	out := make([]NetworkRoute, 0, len(chain))
	for _, route := range chain {
		normalized, err := route.Normalized()
		if err != nil {
			return nil, err
		}
		out = append(out, normalized)
	}
	return out, nil
}

// routeChainChanged reports whether the stored chain differs from the new
// one in behaviour. The default route and the host's default mode are the
// same behaviour, so they are not a change.
func routeChainChanged(previous, next []NetworkRoute) bool {
	if len(previous) != len(next) {
		return true
	}
	for i := range previous {
		if effectiveRoute(previous[i].Route) != effectiveRoute(next[i].Route) {
			return true
		}
		if routeExtra(previous[i]) != routeExtra(next[i]) {
			return true
		}
	}
	return false
}

func (s *ProxyModeStore) persistLocked() error {
	if s.path == "" {
		return nil
	}
	modes := map[string]NetworkRoute{}
	for name, route := range s.modes {
		record := NetworkRoute{Route: route}
		if extra := s.extras[name]; extra != (proxyRouteExtra{}) {
			record.ProxyURL = extra.ProxyURL
			record.RelayURL = extra.RelayURL
			record.RelayToken = extra.RelayToken
		}
		modes[name] = record
	}
	file := proxyModeFile{Modes: modes, Fallbacks: map[string][]NetworkRoute{}}
	for name, chain := range s.fallbacks {
		if len(chain) == 0 {
			continue
		}
		file.Fallbacks[name] = chain
	}
	if len(s.botProxies) > 0 {
		file.BotProxies = map[string]BotProxyRecord{}
		for user, record := range s.botProxies {
			file.BotProxies[user] = record
		}
	}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// modeForIP resolves the mode for a connection's source IP. A listed
// address is trusted only while the last successful listing is inside
// proxyModeRefreshGap. A failed recheck does not extend that window, so a
// recycled address cannot keep the previous owner's mode for another gap.
// An address that is absent, or whose listing is already older than the
// gap, gets DefaultProxyMode.
func (s *ProxyModeStore) containerForIP(ip string) string {
	if s == nil || ip == "" {
		return ""
	}
	s.mu.Lock()
	name, ok := s.ips[ip]
	trusted := ok && s.now().Sub(s.appliedAt) < proxyModeRefreshGap
	canRefresh := s.now().Sub(s.lastRefresh) >= proxyModeRefreshGap
	s.mu.Unlock()
	if !trusted && canRefresh {
		ctx, cancel := context.WithTimeout(context.Background(), proxyModeLookupTimeout)
		s.refresh(ctx, false)
		cancel()
		s.mu.Lock()
		name, ok = s.ips[ip]
		trusted = ok && s.now().Sub(s.appliedAt) < proxyModeRefreshGap
		s.mu.Unlock()
	}
	if !trusted {
		return ""
	}
	return name
}

// modeForIP resolves the route for a connection's source IP. A listed
// address is trusted only while the last successful listing is inside
// proxyModeRefreshGap. A failed recheck does not extend that window, so a
// recycled address cannot keep the previous owner's route for another gap.
// An address that is absent, or whose listing is already older than the
// gap, gets DefaultProxyMode.
func (s *ProxyModeStore) modeForIP(ip string) string {
	name := s.containerForIP(ip)
	if name == "" {
		return DefaultProxyMode
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if route := s.modes[name]; route != "" {
		return route
	}
	return DefaultProxyMode
}

// routeForIP resolves the full stored route of the container behind a
// connection's source IP: the route plus the servers it needs. An address
// that maps to no known container gets the host's default route.
func (s *ProxyModeStore) routeForIP(ip string) NetworkRoute {
	name := s.containerForIP(ip)
	if name == "" {
		return NetworkRoute{Route: DefaultProxyMode}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	route := s.recordLocked(name)
	if route.Route == "" {
		route.Route = DefaultProxyMode
	}
	return route
}

// refresh reloads the IP map from docker. Unless forced it runs at most once
// per proxyModeRefreshGap. lastRefresh moves when the attempt starts, so a
// failure still throttles the next non-force listing. appliedAt moves only
// when this generation stores the map. A slower lookup that started earlier
// does not write over a newer one. A listing that started before a
// release, or while that release is still open, does not write the address back.
func (s *ProxyModeStore) refresh(ctx context.Context, force bool) {
	if s == nil || s.resolver == nil {
		return
	}
	s.mu.Lock()
	if !force && s.now().Sub(s.lastRefresh) < proxyModeRefreshGap {
		s.mu.Unlock()
		return
	}
	s.lastRefresh = s.now()
	s.refreshGen++
	gen := s.refreshGen
	released := s.releaseSeq
	s.mu.Unlock()
	ips, err := s.resolver(ctx)
	if err != nil {
		log.Printf("[desktopd] desktop IP lookup failed: %v", err)
		return
	}
	owners, holders, fallbacks := decodeProxyIPListing(ips)
	s.mu.Lock()
	if gen >= s.appliedGen && released == s.releaseSeq && s.releasing == 0 {
		s.ips = owners
		s.holders = holders
		s.ipFallbacks = fallbacks
		s.appliedGen = gen
		s.appliedAt = s.now()
	}
	s.mu.Unlock()
}

// forgetHolder drops every address currently attributed to one container.
// The following listing may fail, and a listing already in flight may have
// started before the release; neither may keep this container's old address
// mapped to its owner. Addresses of other containers stay.
func (s *ProxyModeStore) forgetHolder(holder string) {
	if s == nil {
		return
	}
	holder = strings.TrimPrefix(strings.TrimSpace(holder), "/")
	if holder == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	deleted := false
	for ip, name := range s.holders {
		if name != holder {
			continue
		}
		delete(s.holders, ip)
		delete(s.ips, ip)
		delete(s.ipFallbacks, ip)
		deleted = true
	}
	if deleted {
		s.releaseSeq++
	}
}

// beginHolderRelease drops one container's addresses and holds listings
// closed until endHolderRelease. docker restart frees the address in the
// middle of the call, and a disconnect is followed by later steps; either
// way a listing in that window must not put the old address back.
func (s *ProxyModeStore) beginHolderRelease(holder string) {
	if s == nil {
		return
	}
	holder = strings.TrimPrefix(strings.TrimSpace(holder), "/")
	s.mu.Lock()
	defer s.mu.Unlock()
	if holder != "" {
		for ip, name := range s.holders {
			if name != holder {
				continue
			}
			delete(s.holders, ip)
			delete(s.ips, ip)
			delete(s.ipFallbacks, ip)
		}
	}
	s.releasing++
	s.releaseSeq++
}

// endHolderRelease lets a listing that starts after the releasing call
// store the map. Listings that started while it was open stay discarded.
func (s *ProxyModeStore) endHolderRelease() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.releasing == 0 {
		return
	}
	s.releasing--
	s.releaseSeq++
}

// refreshForced reloads the IP map even inside the gap. The listing is
// detached from the caller and capped at proxyModeLookupTimeout. A cancelled
// caller would otherwise fail the listing, leave the previous owners in
// place, and block modeForIP's gap recheck for one period.
func (s *ProxyModeStore) refreshForced(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), proxyModeLookupTimeout)
	defer cancel()
	s.refresh(refreshCtx, true)
}

// refreshIsolationProxyModes forces one IP-map reload after a container
// changes networks or gives its bridge address back. modeForIP trusts a
// mapped address only until proxyModeRefreshGap after the last successful
// listing, so a recycled address would keep the previous owner's mode until
// this runs or that gap passes.
// A nil store is a host with no proxy configured.
func (s *Service) refreshIsolationProxyModes(ctx context.Context) {
	if s == nil || s.ProxyModes == nil {
		return
	}
	s.ProxyModes.refreshForced(ctx)
}

// forgetProxyHolder drops one container's addresses from the proxy map
// before a listing. A nil store is a host with no proxy configured.
func (s *Service) forgetProxyHolder(name string) {
	if s == nil || s.ProxyModes == nil {
		return
	}
	s.ProxyModes.forgetHolder(name)
}

// beginProxyRelease opens a release for one container. It reports whether
// the store is holding listings closed.
func (s *Service) beginProxyRelease(name string) bool {
	if s == nil || s.ProxyModes == nil {
		return false
	}
	s.ProxyModes.beginHolderRelease(name)
	return true
}

// endProxyRelease closes the release opened by beginProxyRelease.
func (s *Service) endProxyRelease() {
	if s == nil || s.ProxyModes == nil {
		return
	}
	s.ProxyModes.endHolderRelease()
}

// removeRuntimeContainer deletes one proxy-mapped container. When the caller
// is already cancelled, the map is reloaded here: docker rm -f can free the
// address before this process observes that cancellation. A successful delete
// and a real docker error return without a reload; the caller reloads only
// after a delete it saw succeed.
func (s *Service) removeRuntimeContainer(ctx context.Context, name string) error {
	_, err := s.docker(ctx, "rm", "-f", name)
	// A missing container is already gone. A cancelled rm can still have
	// freed the address. A live docker error leaves the container in place.
	if err == nil || missingObject(err) || (ctx != nil && ctx.Err() != nil) {
		s.forgetProxyHolder(name)
	}
	if err != nil && ctx != nil && ctx.Err() != nil {
		s.refreshIsolationProxyModes(ctx)
	}
	return err
}

// proxyModeContainer names the container a (tenant, user) route applies to.
// The full desktop user id is kept: an isolated bot runs in its own
// container and must get its own route, so "owner#bot" keys the bot's
// container and "owner" keys the owner's.
func proxyModeContainer(tenantID, userID string) string {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return ""
	}
	return containerName(tenantID, userID)
}

// RouteSeparable reports whether this host can give one desktop user a
// route of its own, and why not when it cannot.
//
// The account's own desktop has a container of its own, so the route
// stored for it is read from that container's address.
//
// A bot of its own has a way out of its own too. A phone or a tablet runs
// in a redroid container of its own, so the host reads the bot's route
// from that container's address. A Linux bot shares its owner's container
// and its address, so the host gives the bot a proxy entry of its own —
// a dedicated port whose listener routes by that bot — and the supervisor
// injects it into the bot display's browser. Whether that entry could be
// opened is reported by the caller, not here.
func (s *ProxyModeStore) RouteSeparable(tenantID, userID string) (bool, string) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false, "unknown_desktop"
	}
	// The account's own desktop has a container of its own, and a bot of
	// its own has a way out of its own: a phone or a tablet runs in a
	// redroid container of its own, so the host reads the bot's route
	// from that container's address, and a Linux bot shares its owner's
	// container, so the host gives the bot a proxy entry of its own.
	return true, ""
}

// SetBotProxyRecord stores the proxy entry of one bot, so a restart opens
// the same entry again.
func (s *ProxyModeStore) SetBotProxyRecord(user string, record BotProxyRecord) {
	if s == nil || strings.TrimSpace(user) == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.botProxies == nil {
		s.botProxies = map[string]BotProxyRecord{}
	}
	s.botProxies[user] = record
	_ = s.persistLocked()
}

// DropBotProxyRecord forgets the proxy entry of one bot.
func (s *ProxyModeStore) DropBotProxyRecord(user string) {
	if s == nil || strings.TrimSpace(user) == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.botProxies[user]; !ok {
		return
	}
	delete(s.botProxies, user)
	_ = s.persistLocked()
}

// BotProxyRecords lists the stored proxy entries of the bots of this host.
func (s *ProxyModeStore) BotProxyRecords() map[string]BotProxyRecord {
	out := map[string]BotProxyRecord{}
	if s == nil {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for user, record := range s.botProxies {
		out[user] = record
	}
	return out
}

// OwnerAllows reports whether one address may use the proxy entry of one
// bot.
//
// The entry belongs to the bot, and only the container that holds the
// bot's display may use it. Another container on the same bridge would
// otherwise leave the machine by the bot's route — and by the relay grant
// that route carries.
func (s *ProxyModeStore) OwnerAllows(ctx context.Context, tenantID, userID, ip string) bool {
	if s == nil {
		return true
	}
	owner, botID := desktop.SplitDesktopUser(userID)
	if botID == "" {
		// The account's own entry is shared with its own screens.
		return true
	}
	name := proxyModeContainer(tenantID, owner)
	if name == "" || ip == "" {
		return false
	}
	if s.containerHasIP(name, ip) {
		return true
	}
	// The address may be newer than the last listing: the container was
	// replaced and took a new address. One listing per gap is enough.
	s.refreshOwner(ctx)
	return s.containerHasIP(name, ip)
}

// containerHasIP reports whether one container holds one address.
func (s *ProxyModeStore) containerHasIP(name, ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for addr, container := range s.ips {
		if container == name && addr == ip {
			return true
		}
	}
	return false
}

// refreshOwner reloads the address map when the last listing is older than
// the refresh gap. A forced listing runs at most once per gap, so a
// refused connection cannot turn into a listing per request.
func (s *ProxyModeStore) refreshOwner(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.ownerRefresh != nil {
		// A listing is already running. The caller waits for it
		// instead of starting a second one: the address it is
		// looking for is in the listing that is running.
		done := s.ownerRefresh
		s.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
		}
		return
	}
	if s.now().Sub(s.lastOwnerRefresh) < proxyModeRefreshGap {
		s.mu.Unlock()
		return
	}
	s.ownerRefresh = make(chan struct{})
	done := s.ownerRefresh
	s.lastOwnerRefresh = s.now()
	s.mu.Unlock()
	s.refreshForced(ctx)
	s.mu.Lock()
	s.ownerRefresh = nil
	s.mu.Unlock()
	close(done)
}

// Snapshot lists stored non-default routes by container name (admin view).
func (s *ProxyModeStore) Snapshot() map[string]string {
	out := map[string]string{}
	if s == nil {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.modes {
		out[k] = v
	}
	return out
}

// DesktopContainerIPs is the ContainerIPResolver backed by docker: every
// running desktop and its headless workspace, with each IP keyed to the
// owner's desktop container. The workspace shares that owner's network mode.
func (s *Service) DesktopContainerIPs(ctx context.Context) (map[string]string, error) {
	var ids []string
	for _, prefix := range []string{"maclaw-desktop-", workspacePrefix, "maclaw-redroid-"} {
		text, err := s.docker(ctx, "ps", "-q", "--filter", "name="+prefix)
		if err != nil {
			return nil, err
		}
		ids = append(ids, strings.Fields(text)...)
	}
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	// Labels let a redroid address map to the owner's desktop. A workspace
	// still maps by its name prefix. Old space-separated lines stay valid.
	// The holder is the container itself, so a later release can drop only
	// that container's addresses.
	args := append([]string{"inspect", "--format", `{{.Name}}|{{index .Config.Labels "maclaw.tenant"}}|{{index .Config.Labels "maclaw.user"}}{{range .NetworkSettings.Networks}} {{.IPAddress}}{{end}}`}, ids...)
	text, err := s.docker(ctx, args...)
	if err != nil {
		return nil, err
	}
	owners, holders, fallbacks := parseContainerIPRecords(text)
	return encodeProxyIPListing(owners, holders, fallbacks), nil
}

// ownerDesktopContainer is the desktop container a mode is stored under.
// A workspace (maclaw-work-<user key>) belongs to the same owner as
// maclaw-desktop-<user key>, so its traffic uses that mode.
func ownerDesktopContainer(name string) string {
	name = strings.TrimPrefix(name, "/")
	switch {
	case strings.HasPrefix(name, "maclaw-desktop-"):
		return name
	case strings.HasPrefix(name, workspacePrefix):
		key := strings.TrimPrefix(name, workspacePrefix)
		if key == "" || key == name {
			return ""
		}
		return "maclaw-desktop-" + key
	default:
		return ""
	}
}

func parseContainerIPs(text string) map[string]string {
	owners, _, _ := parseContainerIPRecords(text)
	return owners
}

// parseContainerIPRecords returns the route key for each address, the
// container that was holding it and the route key to use when that
// container has no route of its own. The holder is this container's own
// name.
func parseContainerIPRecords(text string) (map[string]string, map[string]string, map[string]string) {
	owners := map[string]string{}
	holders := map[string]string{}
	fallbacks := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.Contains(line, "|") {
			parseLabeledContainerIP(line, owners, holders, fallbacks)
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		holder := strings.TrimPrefix(parts[0], "/")
		name := ownerDesktopContainer(holder)
		if name == "" {
			continue
		}
		for _, ip := range parts[1:] {
			rememberContainerIP(owners, holders, fallbacks, ip, name, holder, "")
		}
	}
	return owners, holders, fallbacks
}

func rememberContainerIP(owners, holders, fallbacks map[string]string, ip, owner, holder, fallback string) {
	if owner == "" || net.ParseIP(ip) == nil {
		return
	}
	owners[ip] = owner
	if holder != "" {
		holders[ip] = holder
	}
	if fallback != "" {
		fallbacks[ip] = fallback
	}
}

// encodeProxyIPListing packs the route key, the holding container and
// the fallback key into the resolver map. Listings that only know the
// route key stay unchanged.
func encodeProxyIPListing(owners, holders, fallbacks map[string]string) map[string]string {
	out := map[string]string{}
	for ip, owner := range owners {
		value := owner
		if holder := holders[ip]; holder != "" {
			value += "\x00" + holder
		}
		if fallback := fallbacks[ip]; fallback != "" {
			value += "\x00" + fallback
		}
		out[ip] = value
	}
	return out
}

// decodeProxyIPListing splits a resolver result into the route key, the
// holding container and the fallback key. A value without a holder is a
// route key only.
func decodeProxyIPListing(raw map[string]string) (map[string]string, map[string]string, map[string]string) {
	owners := map[string]string{}
	holders := map[string]string{}
	fallbacks := map[string]string{}
	for ip, value := range raw {
		parts := strings.Split(value, "\x00")
		owner := parts[0]
		if owner == "" {
			continue
		}
		owners[ip] = owner
		if len(parts) > 1 && parts[1] != "" {
			holders[ip] = parts[1]
		}
		if len(parts) > 2 && parts[2] != "" {
			fallbacks[ip] = parts[2]
		}
	}
	return owners, holders, fallbacks
}

// parseLabeledContainerIP reads name|tenant|user ip ip. Redroid rows map
// through the bot that owns the phone, with the account as the key to fall
// back to. Desktop and workspace rows still use the name.
func parseLabeledContainerIP(line string, owners, holders, fallbacks map[string]string) {
	parts := strings.SplitN(line, "|", 3)
	if len(parts) < 3 {
		return
	}
	rawName := strings.TrimPrefix(strings.TrimSpace(parts[0]), "/")
	tenant := labelValue(parts[1])
	// index of a missing label prints nothing, then " <ip>". A workspace has
	// no maclaw.user, so that address must not be read as the user name.
	user, ips := splitLabelUserAndIPs(parts[2])
	var owner, fallback string
	if strings.HasPrefix(rawName, "maclaw-redroid-") {
		owner, fallback = redroidRouteKeys(tenant, user)
	} else {
		owner = ownerDesktopContainer(rawName)
	}
	for _, ip := range ips {
		rememberContainerIP(owners, holders, fallbacks, ip, owner, rawName, fallback)
	}
}

// splitLabelUserAndIPs separates the user label from the addresses the
// inspect template prints after it. A leading space means the label was
// empty. "<no value>" is docker's other spelling of a missing label.
func splitLabelUserAndIPs(tail string) (string, []string) {
	if strings.TrimSpace(tail) == "" {
		return "", nil
	}
	if strings.HasPrefix(tail, " ") {
		return "", strings.Fields(tail)
	}
	user, rest, ok := strings.Cut(tail, " ")
	if !ok {
		return labelValue(user), nil
	}
	return labelValue(user), strings.Fields(rest)
}

// redroidRouteKeys are the route keys of one phone: the key of the bot
// that drives it and the key to fall back to.
//
// A phone runs in a container of its own, so its address is the address of
// that bot: the route stored for the bot is the route the phone uses. A bot
// without a route of its own leaves the machine with its account, so the
// account's chain is used for it.
//
// An empty user, or a user that is not a desktop id, stays unmapped so an
// unknown address keeps the default smart mode.
func redroidRouteKeys(tenant, user string) (string, string) {
	tenant = labelValue(tenant)
	user = labelValue(user)
	if tenant == "" || user == "" {
		return "", ""
	}
	owner, botID := desktop.SplitDesktopUser(user)
	if !desktop.ValidUserID(owner) {
		return "", ""
	}
	account := containerName(tenant, owner)
	if botID == "" {
		return account, ""
	}
	return containerName(tenant, user), account
}
