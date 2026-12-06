package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// relayRouteMinter mints the credentials a desktop host needs to send one
// desktop's traffic out through the person's own MaClaw machine. That
// machine must be online and must have network access for bots turned on
// (MBot管理 → 设置 → 本地访问). The person's own credentials never leave
// Hub: the desktop host only ever holds a grant token.
type relayRouteMinter struct {
	publicBaseURL func(ctx context.Context) string
}

// relayGrantIdle is how long a standing relay grant stays usable without a
// connection. A busy desktop keeps it alive; a quiet one picks a fresh
// grant up on its next run.
const relayGrantIdle = 12 * time.Hour

// RelayAvailable reports whether the person's machine is online and ready to
// relay. It is false while their app is not running, and the desktop then
// falls back to the next route of its chain.
func (m relayRouteMinter) RelayAvailable(ctx context.Context, tenantID, userID string) bool {
	online, _, _ := localRelay.Online(localRelayKey(tenantID, userID))
	return online
}

// MintRelayRoute gives the desktop host a grant token and the Hub address it
// connects to. The grant is minted even while the person's machine is
// offline: the desktop keeps the relay route, tries it, and falls back to
// the next configuration until that machine is back.
func (m relayRouteMinter) MintRelayRoute(ctx context.Context, tenantID, userID, botID, botName string) (desktoppool.RelayRoute, error) {
	base := ""
	if m.publicBaseURL != nil {
		base = strings.TrimRight(strings.TrimSpace(m.publicBaseURL(ctx)), "/")
	}
	if base == "" {
		return desktoppool.RelayRoute{}, errors.New("this hub has no public address yet; set it in the admin panel")
	}
	key := localRelayKey(tenantID, userID)
	_, machine, _ := localRelay.Online(key)
	grant := localRelay.Mint(localrelay.Grant{
		Key:     key,
		BotID:   botID,
		BotName: botName,
		Kind:    localrelay.KindSocks,
		Machine: machine,
		Idle:    relayGrantIdle,
	})
	return desktoppool.RelayRoute{URL: base + localrelay.ConnectPath, Token: grant.Token}, nil
}

// GetBotNetworkHandler GET /api/v1/bots/{id}/network
//
// The bot's own desktop route and what is in effect right now.
func GetBotNetworkHandler(pool *desktoppool.Pool, bots *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if pool == nil || bots == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		view, err := botNetworkView(r.Context(), pool, bots, principal.TenantID, principal.UserID, r.PathValue("id"))
		if err != nil {
			writeBotNetworkError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// PutBotNetworkHandler PUT /api/v1/bots/{id}/network
// {"route":"default|direct|smart|proxy|custom|relay","proxy_url":"http://..."}
//
// "default" follows the account route. The route applies to this bot's
// desktop right away: the desktop host drops that desktop's open tunnels and
// new connections take the new route.
func PutBotNetworkHandler(pool *desktoppool.Pool, bots *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if pool == nil || bots == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		var in struct {
			Route    string `json:"route"`
			Mode     string `json:"mode"`
			ProxyURL string `json:"proxy_url"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid network setting")
			return
		}
		route := strings.TrimSpace(in.Route)
		if route == "" {
			route = strings.TrimSpace(in.Mode)
		}
		normalized, err := desktoppool.NormalizeNetworkSetting(desktop.NetworkSetting{Route: route, ProxyURL: strings.TrimSpace(in.ProxyURL)})
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", err.Error())
			return
		}
		botID := r.PathValue("id")
		account, err := pool.ProxyMode(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotNetworkError(w, err)
			return
		}
		if account.Locked {
			writeError(w, http.StatusForbidden, "DESKTOP_PROXY_MODE_LOCKED", "the tenant administrator fixed the desktop route of this account")
			return
		}
		if _, err := bots.SetBotNetworkOverride(r.Context(), principal.TenantID, principal.UserID, botID, &normalized); err != nil {
			writeBotNetworkError(w, err)
			return
		}
		view, err := botNetworkView(r.Context(), pool, bots, principal.TenantID, principal.UserID, botID)
		if err != nil {
			writeBotNetworkError(w, err)
			return
		}
		// The desktop host is told the bot's own route, not the one in
		// effect: the chain below it carries the account route, the
		// tenant default and the built-in one, so the desktop falls back
		// by itself when the person's machine is not running.
		own, err := bots.BotNetworkOverride(r.Context(), principal.TenantID, principal.UserID, botID)
		if err != nil {
			writeBotNetworkError(w, err)
			return
		}
		report, pushErr := pushBotNetwork(r.Context(), pool, bots, principal.TenantID, principal.UserID, botID, own.Route, own.ProxyURL)
		if pushErr != nil {
			view.Applied = false
			view.Warning = pushErr.Error()
		} else if !report.Applied {
			// The host could not give this bot a route of its own: its
			// traffic leaves the machine with the account.
			view.Applied = false
			view.Reason = report.Reason
			if view.Reason == "" {
				view.Reason = "not_applied"
			}
			view.EffectiveRoute = account.EffectiveRoute
			view.EffectiveProxyURL = account.EffectiveProxyURL
		}
		writeJSON(w, http.StatusOK, view)
	}
}

// botNetworkView is the bot's own route plus what is in effect right now.
func botNetworkView(ctx context.Context, pool *desktoppool.Pool, bots *botmgmt.Service, tenantID, userID, botID string) (botmgmt.BotNetworkView, error) {
	account, err := pool.ProxyMode(ctx, tenantID, userID)
	if err != nil {
		return botmgmt.BotNetworkView{}, err
	}
	override, err := bots.BotNetworkOverride(ctx, tenantID, userID, botID)
	if err != nil {
		return botmgmt.BotNetworkView{}, err
	}
	view := botmgmt.BotNetworkView{
		BotID:         botID,
		Route:         override.Route,
		ProxyURL:      override.ProxyURL,
		AccountRoute:  account.Route,
		TenantDefault: account.TenantDefault,
		Locked:        account.Locked,
		Intranet:      account.Intranet,
		Applied:       true,
	}
	// While the bot follows the account, the account's route is the one
	// in effect.
	view.EffectiveRoute = account.EffectiveRoute
	view.EffectiveProxyURL = account.EffectiveProxyURL
	target, err := bots.BotNetworkTargetForBot(ctx, tenantID, userID, botID)
	if err != nil {
		return botmgmt.BotNetworkView{}, err
	}
	view.SharedDesktop = !target.OwnDesktop
	if override.Route == "" || override.Route == desktop.RouteDefault {
		return view, nil
	}
	// The bot has a route of its own. It is in effect only when the
	// desktop host could give this bot its own way out. A bot that leaves
	// the machine with the account cannot have one, and the host says so
	// instead of keeping a route no container reads.
	report, known := pool.RouteReportOf(tenantID, target.DesktopUser)
	if !known || !report.Applied {
		view.Applied = false
		view.Reason = "not_applied"
		if known && report.Reason != "" {
			view.Reason = report.Reason
		}
		return view, nil
	}
	// The route in effect may be a fallback: a relay route whose person's
	// machine is not running leaves the desktop on the configuration below
	// it. The chain is read without its relay credentials: a read must not
	// mint a grant, or a polling GUI creates one grant per poll.
	chain := pool.RouteChain(ctx, tenantID, target.DesktopUser, override.Route, override.ProxyURL)
	if usable, ok := pool.FirstUsableRoute(ctx, tenantID, userID, chain); ok {
		view.EffectiveRoute = usable.Route
		view.EffectiveProxyURL = usable.ProxyURL
	}
	return view, nil
}

// writeBotNetworkError maps the failures of the per-MBot route. A bot that
// shares the account's desktop gets its own code, so the GUI can say why in
// the person's language instead of showing the Hub's English text.
func writeBotNetworkError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, desktoppool.ErrProxyModeLocked):
		writeError(w, http.StatusForbidden, "DESKTOP_PROXY_MODE_LOCKED", err.Error())
	case errors.Is(err, botmgmt.ErrBotNetworkSharedDesktop):
		writeError(w, http.StatusBadRequest, "DESKTOP_NETWORK_SHARED_DESKTOP", err.Error())
	case errors.Is(err, botmgmt.ErrNotFound):
		writeError(w, http.StatusNotFound, "BOT_NOT_FOUND", "MBot not found")
	case errors.Is(err, botmgmt.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "INVALID_BOT_NETWORK", err.Error())
	case errors.Is(err, botmgmt.ErrSettingsUnavailable):
		writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
	default:
		// A failure nobody mapped is the Hub's own. It is answered with
		// a generic error instead of the caller's text: the text may
		// name internals the person must not see.
		writeError(w, http.StatusInternalServerError, "BOT_NETWORK_FAILED", "the MBot network settings could not be applied")
	}
}

// pushBotNetwork tells the desktop host that serves this bot how its desktop
// leaves the machine. The report says whether the host could apply the
// route: a bot that leaves the machine with the account cannot have a
// route of its own, and the host says so instead of keeping one.
func pushBotNetwork(ctx context.Context, pool *desktoppool.Pool, bots *botmgmt.Service, tenantID, userID, botID, route, proxyURL string) (desktoppool.RouteReport, error) {
	if pool == nil || bots == nil {
		return desktoppool.RouteReport{Applied: true}, nil
	}
	target, err := bots.BotNetworkTargetForBot(ctx, tenantID, userID, botID)
	if err != nil {
		return desktoppool.RouteReport{}, err
	}
	pushCtx := ctx
	if target.ComputerNode != "" {
		pushCtx = desktoppool.WithComputer(ctx, target.ComputerNode)
	}
	// The kind of screen rides along: the host routes an Android bot by
	// its own source IP and gives a Linux bot a proxy entry of its own,
	// so it cannot tell the two apart without being told.
	// The route the bot chose itself. An empty route means the bot
	// follows the account: the host reads the account's chain for it.
	return pool.ApplyBotNetworkRoute(pushCtx, tenantID, target.DesktopUser, route, proxyURL, target.DesktopType)
}

// pushAccountNetwork is not needed: a bot that follows the account leaves
// the machine with the account's own desktop, so the route pushed to that
// desktop is the route the bot uses. Pushing it again per bot only told
// the host the same thing twice.
