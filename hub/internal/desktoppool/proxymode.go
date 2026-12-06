package desktoppool

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// Desktop egress routes. The vocabulary lives in corelib/desktop so Hub,
// desktopd and the GUI name the same route the same way.
const (
	ProxyModeProxy   = desktop.RouteProxy
	ProxyModeDirect  = desktop.RouteDirect
	ProxyModeSmart   = desktop.RouteSmart
	DefaultProxyMode = desktop.RouteSmart
)

// ErrProxyModeLocked is returned when a user changes a route the tenant locked.
var ErrProxyModeLocked = errors.New("desktop proxy mode is locked by the tenant administrator")

// RelayMinter mints the credentials a desktop host needs to send one
// desktop's traffic out through the person's own MaClaw machine, and says
// whether that machine can serve a connection right now.
type RelayMinter interface {
	// RelayAvailable reports whether the person's machine is online and
	// ready to relay. It is false while their app is not running, and the
	// desktop then falls back to the next route of the chain.
	RelayAvailable(ctx context.Context, tenantID, userID string) bool
	// MintRelayRoute mints the credentials for one relay connection. The
	// grant is minted even while the person's machine is offline, so the
	// desktop keeps the relay route and picks it up again as soon as that
	// machine is back.
	MintRelayRoute(ctx context.Context, tenantID, userID, botID, botName string) (RelayRoute, error)
}

// RouteEntry is one route of a desktop's fallback chain: the route itself
// plus the servers it needs.
type RouteEntry struct {
	Route      string `json:"route"`
	ProxyURL   string `json:"proxy_url,omitempty"`
	RelayURL   string `json:"relay_url,omitempty"`
	RelayToken string `json:"relay_token,omitempty"`
}

// networkRouteKey carries the route one desktop leaves by, when the caller
// knows more than the account route (a bot's own choice).
type networkRouteKey struct{}

// relayBotNameKey carries the name of the bot a relay grant belongs to, so
// the person's machine shows the bot's name instead of its id.
type relayBotNameKey struct{}

// WithRelayBotName tells the pool which bot a relay connection is for. The
// grant is minted for the account the bot belongs to, and the name is what
// the person sees on their own machine.
func WithRelayBotName(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, relayBotNameKey{}, strings.TrimSpace(name))
}

// relayBotNameOf reads the bot name the caller pinned for this desktop.
func relayBotNameOf(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	name, _ := ctx.Value(relayBotNameKey{}).(string)
	return strings.TrimSpace(name)
}

type storedNetworkRoute struct {
	route    string
	proxyURL string
}

// WithNetworkRoute tells the create/session calls which route this desktop
// leaves by. Without it the account route applies.
func WithNetworkRoute(ctx context.Context, route, proxyURL string) context.Context {
	return context.WithValue(ctx, networkRouteKey{}, storedNetworkRoute{
		route:    strings.TrimSpace(route),
		proxyURL: strings.TrimSpace(proxyURL),
	})
}

// networkRouteOf reads the route the caller pinned for this desktop.
func networkRouteOf(ctx context.Context) (string, string, bool) {
	if ctx == nil {
		return "", "", false
	}
	stored, ok := ctx.Value(networkRouteKey{}).(storedNetworkRoute)
	if !ok || stored.route == "" {
		return "", "", false
	}
	return stored.route, stored.proxyURL, true
}

// desktopRouteFields are the route fields a create/session call carries, so
// a desktop host that restarts picks the route up again. The relay route
// needs credentials, which only the minter can mint.
func (p *Pool) desktopRouteFields(ctx context.Context, tenantID, userID string, server Server) map[string]any {
	route, proxyURL, ok := networkRouteOf(ctx)
	if !ok {
		route = p.desktopEgressMode(ctx, tenantID, userID, server)
	}
	route = strings.TrimSpace(route)
	if route == "" {
		return nil
	}
	chain := p.NetworkChain(ctx, tenantID, userID, route, proxyURL)
	if len(chain) == 0 {
		return nil
	}
	first, fallbacks := chain[0], chain[1:]
	out := map[string]any{"proxy_mode": first.Route, "route": first.Route}
	if first.ProxyURL != "" {
		out["proxy_url"] = first.ProxyURL
	}
	if first.RelayURL != "" {
		out["relay_url"] = first.RelayURL
	}
	if first.RelayToken != "" {
		out["relay_token"] = first.RelayToken
	}
	if len(fallbacks) > 0 {
		out["fallback_routes"] = fallbacks
	}
	return out
}

// RelayRoute is what a desktop host needs to send one desktop's traffic out
// through the person's own MaClaw machine. Hub mints it and pushes it with
// the route; the desktop host never sees the person's own credentials.
type RelayRoute struct {
	URL   string `json:"relay_url,omitempty"`
	Token string `json:"relay_token,omitempty"`
}

// ProxyModeView is one account's desktop route as the UI shows it.
type ProxyModeView struct {
	// Mode is the legacy name of Route: the route the account chose.
	// The route in effect right now is EffectiveRoute.
	Mode string `json:"mode"`
	// Route is the route this account chose (or the tenant default it
	// follows). It is what the desktops were told to use.
	Route string `json:"route"`
	// EffectiveRoute is the route in effect right now. It differs from
	// Route while the person's machine is not running: the desktop falls
	// back to the configuration below the relay route.
	EffectiveRoute string `json:"effective_route"`
	// UserRoute is the account's own choice ("" = follow the tenant
	// default).
	UserRoute string `json:"user_route"`
	// UserMode is the legacy name of UserRoute.
	UserMode string `json:"user_mode"`
	// TenantDefault is the tenant default ("" = smart).
	TenantDefault string `json:"tenant_default"`
	// ProxyURL is the proxy server of the custom route the account chose.
	// It stays even while another route is in effect, so the person can
	// still see and edit the proxy server they typed.
	ProxyURL string `json:"proxy_url,omitempty"`
	// EffectiveProxyURL is the proxy server in effect right now.
	EffectiveProxyURL string `json:"effective_proxy_url,omitempty"`
	// Locked means the tenant forces TenantDefault and users cannot change it.
	Locked bool `json:"locked"`
	// Intranet means this user's desktop is a desktopd they installed from
	// the GUI. Its traffic leaves from that machine, but the route may be
	// chosen like any other desktop's.
	Intranet bool `json:"intranet,omitempty"`
	// Applied is false when the choice was stored but the desktop host could
	// not be told yet (it picks the route up on the next desktop open).
	Applied bool   `json:"applied"`
	Warning string `json:"warning,omitempty"`
}

// ProxyModePolicy is the tenant-level part of the setting.
type ProxyModePolicy struct {
	Default string `json:"default"`
	Locked  bool   `json:"locked"`
	// Reapplied counts the desktops that were told the new default right
	// away. The accounts the pool cannot name keep the chain they have
	// until their next desktop session rebuilds it.
	Reapplied int `json:"reapplied"`
}

// NormalizeProxyMode accepts the legacy mode names and the new routes.
func NormalizeProxyMode(raw string) (string, error) {
	route, err := desktop.NormalizeNetworkRoute(raw)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	return route, nil
}

// NormalizeNetworkSetting checks a route and the proxy server it needs. A
// route that names no proxy server must not keep one.
func NormalizeNetworkSetting(setting desktop.NetworkSetting) (desktop.NetworkSetting, error) {
	route, err := NormalizeProxyMode(setting.Route)
	if err != nil {
		return desktop.NetworkSetting{}, err
	}
	out := desktop.NetworkSetting{Route: route, ProxyURL: strings.TrimSpace(setting.ProxyURL)}
	if route != desktop.RouteCustom {
		out.ProxyURL = ""
		return out, nil
	}
	if out.ProxyURL == "" {
		return desktop.NetworkSetting{}, fmt.Errorf("%w: the custom route needs a proxy server", ErrInvalidInput)
	}
	if err := desktop.ValidateProxyURL(out.ProxyURL); err != nil {
		return desktop.NetworkSetting{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	return out, nil
}

// proxyModeUser is the account a desktop user belongs to. The owner is the
// part before the bot separator: a malformed bot part must not lose the
// account, or the account route drops out of the chain.
func proxyModeUser(userID string) string {
	userID = strings.TrimSpace(userID)
	if i := strings.Index(userID, desktop.BotUserSep); i > 0 {
		return strings.TrimSpace(userID[:i])
	}
	return userID
}

// accountRoute is the route the account itself chose, without the tenant
// default applied. A locked tenant owns the route, so the account has none.
func accountRoute(rec record, userID string) desktop.NetworkSetting {
	if rec.ProxyModeLocked {
		return desktop.NetworkSetting{}
	}
	return rec.ProxyModes[proxyModeUser(userID)]
}

// resolveProxyMode is the account's effective route: its own choice, then
// the tenant default, then the built-in one.
func resolveProxyMode(rec record, userID string) ProxyModeView {
	view := ProxyModeView{TenantDefault: rec.ProxyModeDefault, Locked: rec.ProxyModeLocked, Applied: true}
	own := accountRoute(rec, userID)
	view.UserRoute = own.Route
	view.UserMode = own.Route
	view.ProxyURL = own.ProxyURL
	tenant := strings.TrimSpace(rec.ProxyModeDefault)
	if tenant == "" || tenant == desktop.RouteDefault {
		tenant = DefaultProxyMode
	}
	if own.Route != "" && own.Route != desktop.RouteDefault {
		view.Route = own.Route
	} else {
		view.Route = tenant
	}
	view.Mode = view.Route
	return view
}

// effectiveProxyMode is what the create/session calls carry so a desktopd
// restart or a fresh host still applies the account's route. "" on any read
// error.
func (p *Pool) effectiveProxyMode(ctx context.Context, tenantID, userID string) string {
	view, err := p.ProxyMode(ctx, tenantID, userID)
	if err != nil {
		return ""
	}
	return view.Route
}

// desktopEgressMode is the route sent to the desktopd we actually resolved.
// An intranet machine uses the same route as any other: its traffic leaves
// from that machine, through whatever proxy the route names.
func (p *Pool) desktopEgressMode(ctx context.Context, tenantID, userID string, server Server) string {
	return p.effectiveProxyMode(ctx, tenantID, userID)
}

// serverIntranet reports a desktopd the user installed from the GUI.
func serverIntranet(server Server) bool {
	return server.Intranet || strings.TrimSpace(server.OwnerUserID) != ""
}

// intranetDesktop reports whether the user's own assignment is a desktopd
// they installed.
func intranetDesktop(rec record, userID string) bool {
	id := matchAssignment(rec.Assignments, ScopeUser, proxyModeUser(userID))
	if id == "" {
		return false
	}
	for _, server := range rec.Servers {
		if server.ID == id && serverIntranet(server) {
			return true
		}
	}
	return false
}

// UserDesktopIntranet reports whether this user's own desktop assignment is
// a desktopd they installed.
func (p *Pool) UserDesktopIntranet(ctx context.Context, tenantID, userID string) bool {
	if p == nil || proxyModeUser(userID) == "" {
		return false
	}
	p.mu.Lock()
	rec, err := p.load(ctx, tenantID)
	p.mu.Unlock()
	if err != nil {
		return false
	}
	return intranetDesktop(rec, userID)
}

// applyIntranetProxy marks an intranet desktop. It no longer forces a
// route: the person may choose one for their own machine too, and the
// desktop still leaves from that machine.
func applyIntranetProxy(rec record, userID string, view ProxyModeView) ProxyModeView {
	if !intranetDesktop(rec, userID) {
		return view
	}
	view.Intranet = true
	return view
}

// ProxyMode reports one account's desktop route and the route in effect
// right now. They differ while the person's machine is not running: the
// account may have chosen the relay route, while the desktop falls back to
// the configuration below it.
func (p *Pool) ProxyMode(ctx context.Context, tenantID, userID string) (ProxyModeView, error) {
	if proxyModeUser(userID) == "" {
		return ProxyModeView{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	view, err := p.accountView(ctx, tenantID, userID)
	if err != nil {
		return ProxyModeView{}, err
	}
	return p.routeView(ctx, tenantID, userID, view), nil
}

// routeView is the account's route plus the route in effect right now. A
// relay route whose person's machine is not running leaves the desktop on
// the configuration below it, so the two differ while that machine is away.
func (p *Pool) routeView(ctx context.Context, tenantID, userID string, view ProxyModeView) ProxyModeView {
	owner := proxyModeUser(userID)
	chain := p.RouteChain(ctx, tenantID, owner, view.Route, view.ProxyURL)
	if effective, ok := p.FirstUsableRoute(ctx, tenantID, owner, chain); ok {
		view.EffectiveRoute = effective.Route
		view.EffectiveProxyURL = effective.ProxyURL
	}
	return view
}

// accountView reads the account's route from the record without touching the
// chain, so the chain builder can use it without recursing.
func (p *Pool) accountView(ctx context.Context, tenantID, userID string) (ProxyModeView, error) {
	p.mu.Lock()
	rec, err := p.load(ctx, tenantID)
	p.mu.Unlock()
	if err != nil {
		return ProxyModeView{}, err
	}
	return applyIntranetProxy(rec, userID, resolveProxyMode(rec, userID)), nil
}

// SetUserNetwork stores the account's route ("" follows the tenant default)
// and pushes the effective route to the account's own desktop. A failed push
// keeps the choice and reports Applied=false with a warning.
func (p *Pool) SetUserNetwork(ctx context.Context, tenantID, userID string, setting desktop.NetworkSetting) (ProxyModeView, error) {
	user := proxyModeUser(userID)
	if user == "" {
		return ProxyModeView{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	setting, err := NormalizeNetworkSetting(setting)
	if err != nil {
		return ProxyModeView{}, err
	}
	// The read, the change and the write happen under one lock: two
	// accounts switching their route at the same time must not lose one
	// of the two choices, and a tenant lock set in between must not be
	// overwritten by a late write.
	p.mu.Lock()
	rec, err := p.load(ctx, tenantID)
	if err != nil {
		p.mu.Unlock()
		return ProxyModeView{}, err
	}
	if rec.ProxyModeLocked {
		p.mu.Unlock()
		return resolveProxyMode(rec, user), ErrProxyModeLocked
	}
	if rec.ProxyModes == nil {
		rec.ProxyModes = map[string]desktop.NetworkSetting{}
	}
	if setting.Route == desktop.RouteDefault {
		delete(rec.ProxyModes, user)
	} else {
		rec.ProxyModes[user] = setting
	}
	err = p.save(ctx, tenantID, rec)
	p.mu.Unlock()
	if err != nil {
		return ProxyModeView{}, err
	}
	view := resolveProxyMode(rec, user)
	// This is the account's own desktop, not a bot: the kind is the
	// Linux remote desktop.
	report, pushErr := p.ApplyNetworkRoute(ctx, tenantID, user, view.Route, view.ProxyURL, "")
	if pushErr != nil {
		view.Applied = false
		view.Warning = "saved; applies the next time the desktop opens"
	} else if !report.Applied {
		view.Applied = false
		view.Warning = "the desktop host cannot give this desktop a route of its own"
	}
	return p.routeView(ctx, tenantID, user, view), nil
}

// SetUserProxyMode is the legacy setter: a mode name without a proxy server.
func (p *Pool) SetUserProxyMode(ctx context.Context, tenantID, userID, mode string) (ProxyModeView, error) {
	return p.SetUserNetwork(ctx, tenantID, userID, desktop.NetworkSetting{Route: mode})
}

// RouteChain is the ordered list of routes one desktop may use: the route
// it was given, then the account route, then the tenant default, then the
// built-in one. A desktop that cannot serve the first route (the person's
// machine is not running) falls back to the next one, so the traffic keeps
// leaving the machine through the configuration Hub keeps.
//
// The relay entry carries no credentials here: a read must not mint a
// grant, or a polling GUI creates one grant per poll.
func (p *Pool) RouteChain(ctx context.Context, tenantID, desktopUser, route, proxyURL string) []RouteEntry {
	chain := []RouteEntry{}
	add := func(r, u string) {
		r = strings.TrimSpace(r)
		if r == "" || r == desktop.RouteDefault {
			return
		}
		for _, entry := range chain {
			if entry.Route == r && entry.ProxyURL == strings.TrimSpace(u) {
				return
			}
		}
		chain = append(chain, RouteEntry{Route: r, ProxyURL: strings.TrimSpace(u)})
	}
	add(route, proxyURL)
	owner := proxyModeUser(desktopUser)
	if view, err := p.accountView(ctx, tenantID, owner); err == nil {
		add(view.Route, view.ProxyURL)
		if tenant := strings.TrimSpace(view.TenantDefault); tenant != "" {
			add(tenant, "")
		}
	}
	// The built-in default is the last resort: it always works.
	add(DefaultProxyMode, "")
	return chain
}

// NetworkChain is the route chain with the relay credentials filled in.
// The desktop host needs them to open the relay connection, so only the
// push path mints them; a read uses RouteChain.
func (p *Pool) NetworkChain(ctx context.Context, tenantID, desktopUser, route, proxyURL string) []RouteEntry {
	return p.withRelay(ctx, tenantID, desktopUser, p.RouteChain(ctx, tenantID, desktopUser, route, proxyURL))
}

// withRelay fills the relay entries of a chain with their credentials. A
// relay route the person cannot serve right now stays in the chain: the
// desktop tries it, sees that their machine is not there, and falls back to
// the next configuration. When that machine is back, the next connection
// takes the relay route again.
func (p *Pool) withRelay(ctx context.Context, tenantID, desktopUser string, chain []RouteEntry) []RouteEntry {
	if p.Relay == nil {
		return chain
	}
	// The grant belongs to the account, not to the bot: the person's own
	// machine serves it. The owner is taken the same way the chain takes
	// it, so a malformed bot part still leaves the account route intact.
	owner := proxyModeUser(desktopUser)
	_, botID := desktop.SplitDesktopUser(desktopUser)
	var relay *RelayRoute
	out := make([]RouteEntry, 0, len(chain))
	for _, entry := range chain {
		if entry.Route != desktop.RouteRelay {
			out = append(out, entry)
			continue
		}
		if relay == nil {
			minted, err := p.Relay.MintRelayRoute(ctx, tenantID, owner, botID, relayBotNameOf(ctx))
			if err != nil {
				// Without credentials the relay route cannot be tried at
				// all, so the chain starts at the next configuration.
				continue
			}
			relay = &minted
		}
		entry.RelayURL = relay.URL
		entry.RelayToken = relay.Token
		out = append(out, entry)
	}
	return out
}

// FirstUsableRoute is the route a desktop uses right now: the first route of
// the chain that can be served. A relay route whose person's machine is not
// running is skipped, so the desktop falls back to the next configuration
// instead of losing its connection.
func (p *Pool) FirstUsableRoute(ctx context.Context, tenantID, userID string, chain []RouteEntry) (RouteEntry, bool) {
	for _, entry := range chain {
		if entry.Route == desktop.RouteRelay {
			if p.Relay == nil || !p.Relay.RelayAvailable(ctx, tenantID, userID) {
				continue
			}
		}
		return entry, true
	}
	return RouteEntry{Route: DefaultProxyMode}, true
}

// RouteReport is what the desktop host answered when it was told a route.
// Applied is false when the host could not give that desktop a route of
// its own: the desktop leaves the machine with another desktop, so the
// route was not stored. Reason names why, for the GUI.
type RouteReport struct {
	Applied bool   `json:"applied"`
	Reason  string `json:"reason,omitempty"`
}

// routeReportKey names one desktop's last answer.
func routeReportKey(tenantID, desktopUser string) string {
	return strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(desktopUser)
}

// RouteReportOf returns the last answer of the desktop host about this
// desktop's route. The second value is false when that host was never
// told a route, so nothing is known about it.
func (p *Pool) RouteReportOf(tenantID, desktopUser string) (RouteReport, bool) {
	if p == nil {
		return RouteReport{}, false
	}
	p.routeMu.Lock()
	defer p.routeMu.Unlock()
	report, ok := p.routeReports[routeReportKey(tenantID, desktopUser)]
	return report, ok
}

// rememberRouteReport keeps the last answer of a desktop host.
func (p *Pool) rememberRouteReport(tenantID, desktopUser string, report RouteReport) {
	if p == nil {
		return
	}
	p.routeMu.Lock()
	defer p.routeMu.Unlock()
	if p.routeReports == nil {
		p.routeReports = map[string]RouteReport{}
	}
	p.routeReports[routeReportKey(tenantID, desktopUser)] = report
}

// ApplyNetworkRoute tells the desktop host that serves this desktop user how
// the desktop leaves the machine, and which routes it may fall back to. The
// route also rides the create/session calls, so a fresh host picks it up.
//
// desktopType is the kind of screen this desktop shows: empty for the Linux
// remote desktop, android_tablet or android_phone for a redroid container.
// The host routes an Android desktop by its own source IP and gives a Linux
// desktop a proxy entry of its own, so it has to know which one it is
// talking about. The field is optional: a desktop host that does not know
// it ignores it, and an empty kind is the Linux remote desktop.
//
// The report says whether the host could apply the route. A desktop host
// that says nothing about it (an older release) is taken at its word: the
// route was applied.
func (p *Pool) ApplyNetworkRoute(ctx context.Context, tenantID, desktopUser, route, proxyURL, desktopType string) (RouteReport, error) {
	return p.applyNetworkRoute(ctx, tenantID, desktopUser, route, proxyURL, desktopType, false)
}

// ApplyBotNetworkRoute tells the desktop host that serves this bot how the
// bot's desktop leaves the machine.
//
// The push carries the route the bot chose itself, and the routes below
// it. A bot that follows the account has no route of its own: the host
// reads the account's chain for it, so the bot keeps following the
// account when the account's route changes, without a push of its own.
//
// desktopType is the kind of screen the bot drives, as for an account.
func (p *Pool) ApplyBotNetworkRoute(ctx context.Context, tenantID, desktopUser, botRoute, proxyURL, desktopType string) (RouteReport, error) {
	return p.applyNetworkRoute(ctx, tenantID, desktopUser, botRoute, proxyURL, desktopType, true)
}

// applyNetworkRoute pushes a route chain to the desktop host. ownRoute
// tells the push apart: the route of a bot is the one the bot chose
// itself, and it may be empty, while the route of an account is the one
// in effect and is never empty.
func (p *Pool) applyNetworkRoute(ctx context.Context, tenantID, desktopUser, route, proxyURL, desktopType string, ownRoute bool) (RouteReport, error) {
	if p == nil {
		return RouteReport{Applied: true}, nil
	}
	route = strings.TrimSpace(route)
	if route == "" && !ownRoute {
		return RouteReport{Applied: true}, nil
	}
	server, err := p.resolve(ctx, tenantID, desktopUser)
	if err != nil {
		if errors.Is(err, ErrNotAssigned) {
			// No desktop host yet: the route rides the first create call.
			return RouteReport{Applied: true}, nil
		}
		return RouteReport{}, err
	}
	chain := p.NetworkChain(ctx, tenantID, desktopUser, route, proxyURL)
	if len(chain) == 0 {
		return RouteReport{Applied: true}, nil
	}
	first, fallbacks := chain[0], chain[1:]
	if ownRoute && route == "" {
		// The bot chose no route of its own: it follows the account.
		// The routes below it are the account's chain, and the host
		// reads the account's own chain for the bot.
		first = RouteEntry{}
		fallbacks = chain
	}
	body := map[string]any{
		"tenant_id": store.NormalizeTenantID(tenantID),
		"user_id":   desktopUser,
		"route":     first.Route,
		// The legacy field keeps an older desktopd working.
		"mode": first.Route,
		// The kind of screen this desktop shows. An older desktop host
		// does not know the field and ignores it, so the push keeps
		// working on it; an empty kind is the Linux remote desktop.
		"desktop_type": strings.TrimSpace(desktopType),
	}
	if first.ProxyURL != "" {
		body["proxy_url"] = first.ProxyURL
	}
	if first.RelayURL != "" {
		body["relay_url"] = first.RelayURL
	}
	if first.RelayToken != "" {
		body["relay_token"] = first.RelayToken
	}
	if len(fallbacks) > 0 {
		body["fallback_routes"] = fallbacks
	}
	var answered struct {
		// Applied is absent on an older desktop host, which always took
		// the route it was given.
		Applied *bool  `json:"applied"`
		Reason  string `json:"reason,omitempty"`
	}
	if err := p.call(ctx, server, http.MethodPost, "/v1/desktops/proxy-mode", body, &answered); err != nil {
		return RouteReport{}, err
	}
	report := RouteReport{Applied: true}
	if answered.Applied != nil && !*answered.Applied {
		report.Applied = false
		report.Reason = strings.TrimSpace(answered.Reason)
		if report.Reason == "" {
			report.Reason = "not_applied"
		}
	}
	p.rememberRouteReport(tenantID, desktopUser, report)
	return report, nil
}

// TenantProxyModePolicy reads the tenant default and lock.
func (p *Pool) TenantProxyModePolicy(ctx context.Context, tenantID string) (ProxyModePolicy, error) {
	p.mu.Lock()
	rec, err := p.load(ctx, tenantID)
	p.mu.Unlock()
	if err != nil {
		return ProxyModePolicy{}, err
	}
	return ProxyModePolicy{Default: rec.ProxyModeDefault, Locked: rec.ProxyModeLocked}, nil
}

// SetTenantProxyModePolicy stores the tenant default and lock. The tenant
// default names no proxy server, so it may only be proxy, direct or smart.
func (p *Pool) SetTenantProxyModePolicy(ctx context.Context, tenantID string, in ProxyModePolicy) (ProxyModePolicy, error) {
	mode, err := NormalizeProxyMode(in.Default)
	if err != nil {
		return ProxyModePolicy{}, err
	}
	switch mode {
	case desktop.RouteDefault, desktop.RouteProxy, desktop.RouteDirect, desktop.RouteSmart:
	default:
		return ProxyModePolicy{}, fmt.Errorf("%w: the tenant default must be proxy, direct or smart", ErrInvalidInput)
	}
	p.mu.Lock()
	rec, err := p.load(ctx, tenantID)
	if err != nil {
		p.mu.Unlock()
		return ProxyModePolicy{}, err
	}
	rec.ProxyModeDefault = mode
	rec.ProxyModeLocked = in.Locked
	if err := p.save(ctx, tenantID, rec); err != nil {
		p.mu.Unlock()
		return ProxyModePolicy{}, err
	}
	p.mu.Unlock()
	// The desktops that can be named are told the new default right away.
	// The lock is part of it: a locked tenant forces its default on every
	// account, so the desktops of an account with a route of its own
	// must be told as well.
	reapplied := p.reapplyTenantRoutes(ctx, tenantID, rec)
	return ProxyModePolicy{Default: rec.ProxyModeDefault, Locked: rec.ProxyModeLocked, Reapplied: reapplied}, nil
}

// tenantRouteRepushLimit caps how many desktops one tenant change tells.
// A tenant with more desktops than this keeps the chain it has until
// the next desktop session rebuilds it.
const tenantRouteRepushLimit = 32

// reapplyTenantRoutes tells the desktops of the accounts the record names
// that the tenant default changed. The pool has no user list, so an
// account covered by a department assignment and without a route of its
// own cannot be named; its desktop keeps the chain it has until its next
// session rebuilds it.
func (p *Pool) reapplyTenantRoutes(ctx context.Context, tenantID string, rec record) int {
	if p == nil {
		return 0
	}
	users := map[string]bool{}
	for user := range rec.ProxyModes {
		users[user] = true
	}
	for _, assignment := range rec.Assignments {
		if assignment.Scope == ScopeUser && strings.TrimSpace(assignment.TargetID) != "" {
			users[assignment.TargetID] = true
		}
	}
	for _, server := range rec.Servers {
		if owner := strings.TrimSpace(server.OwnerUserID); owner != "" {
			users[owner] = true
		}
	}
	if len(users) > tenantRouteRepushLimit {
		trimmed := make([]string, 0, tenantRouteRepushLimit)
		for user := range users {
			trimmed = append(trimmed, user)
			if len(trimmed) == tenantRouteRepushLimit {
				break
			}
		}
		users = map[string]bool{}
		for _, user := range trimmed {
			users[user] = true
		}
	}
	// The desktops are told at the same time: one slow host must not hold
	// the others up.
	var wg sync.WaitGroup
	for user := range users {
		wg.Add(1)
		go func(user string) {
			defer wg.Done()
			view := resolveProxyMode(rec, user)
			// The tenant default reaches the account's own desktops,
			// not a bot: the kind is the Linux remote desktop.
			_, _ = p.ApplyNetworkRoute(ctx, tenantID, user, view.Route, view.ProxyURL, "")
		}(user)
	}
	wg.Wait()
	return len(users)
}
