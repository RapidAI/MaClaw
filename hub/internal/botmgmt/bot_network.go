package botmgmt

import (
	"context"
	"fmt"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// BotNetworkView is one bot's desktop route as the UI shows it.
type BotNetworkView struct {
	BotID string `json:"bot_id"`
	// Route is the bot's own choice ("" or "default" follows the account).
	Route string `json:"route"`
	// ProxyURL is the proxy server of the "custom" route.
	ProxyURL string `json:"proxy_url,omitempty"`
	// EffectiveRoute is what this bot's desktop uses right now.
	EffectiveRoute string `json:"effective_route"`
	// EffectiveProxyURL is the proxy server of the effective route.
	EffectiveProxyURL string `json:"effective_proxy_url,omitempty"`
	// AccountRoute is the route every bot of this account shares.
	AccountRoute string `json:"account_route"`
	// TenantDefault is the tenant default ("" = smart).
	TenantDefault string `json:"tenant_default"`
	// Locked means the tenant owns the route.
	Locked bool `json:"locked"`
	// Intranet means this bot's desktop is a desktopd the person installed
	// on their own machine.
	Intranet bool `json:"intranet,omitempty"`
	// SharedDesktop means this bot drives the account's one desktop, so
	// its traffic leaves with that desktop's. Such a bot cannot have a
	// route of its own.
	SharedDesktop bool `json:"shared_desktop,omitempty"`
	// Applied is false when the route was stored but the desktop host could
	// not be told yet, or could not give this bot a route of its own.
	Applied bool   `json:"applied"`
	Warning string `json:"warning,omitempty"`
	// Reason names why the route is not in effect, for the GUI to say
	// in the person's language: "shared_container" means the bot leaves
	// the machine with the account.
	Reason string `json:"reason,omitempty"`
}

// withBotNetworkRoute tells the desktop host which route this bot's desktop
// leaves by when the bot has a route of its own. A bot that follows the
// account route leaves the context alone: the pool already knows it.
func withBotNetworkRoute(ctx context.Context, bot Bot) context.Context {
	if bot.Network == nil {
		return ctx
	}
	setting, err := bot.Network.Normalized()
	if err != nil || setting.Route == "" || setting.Route == desktop.RouteDefault {
		return ctx
	}
	return desktoppool.WithNetworkRoute(ctx, setting.Route, setting.ProxyURL)
}

// BotNetworkTarget is where one bot's desktop runs.
type BotNetworkTarget struct {
	// ComputerNode is the node the bot's computer is reached through. Empty
	// means the cloud computer.
	ComputerNode string
	// DesktopUser is the desktop user whose container holds this bot's
	// screen: the owner's own for a shared bot, the bot's own for an
	// isolated one.
	DesktopUser string
	// BotName is the bot's name, shown to the person when the person's
	// machine is asked for a connection.
	BotName string
	// OwnDesktop reports that the bot drives a desktop of its own, so a
	// route of its own can be honored.
	OwnDesktop bool
	// DesktopType is the kind of screen this bot drives: empty for the
	// Linux remote desktop, android_tablet or android_phone for a
	// redroid container. The desktop host routes an Android desktop by
	// its own source IP and gives a Linux desktop a proxy entry of its
	// own, so it has to know which one it is talking about.
	DesktopType string
}

// botDesktopType is the kind of screen this bot drives. A kind the Hub
// does not know is read as the Linux remote desktop, because that is the
// kind every desktop was before the Android ones existed.
func botDesktopType(bot Bot) string {
	if !botDesktopIsAndroid(bot) {
		return ""
	}
	kind, err := desktop.NormalizeDesktopType(bot.DesktopType)
	if err != nil {
		return ""
	}
	return kind
}

// botForUser reads one bot of one owner.
func (s *Service) botForUser(ctx context.Context, tenantID, userID, botID string) (Bot, error) {
	if s == nil {
		return Bot{}, ErrSettingsUnavailable
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return Bot{}, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return Bot{}, ErrNotFound
	}
	return rec.Bots[index], nil
}

// BotNetworkOverride reads the bot's own route. An empty route means the
// account default applies to this bot.
func (s *Service) BotNetworkOverride(ctx context.Context, tenantID, userID, botID string) (desktop.NetworkSetting, error) {
	bot, err := s.botForUser(ctx, tenantID, userID, botID)
	if err != nil {
		return desktop.NetworkSetting{}, err
	}
	if bot.Network == nil {
		return desktop.NetworkSetting{}, nil
	}
	return bot.Network.Normalized()
}

// SetBotNetworkOverride stores the bot's own route. An empty route clears
// it, so the bot follows the account default again.
func (s *Service) SetBotNetworkOverride(ctx context.Context, tenantID, userID, botID string, setting *desktop.NetworkSetting) (desktop.NetworkSetting, error) {
	if s == nil {
		return desktop.NetworkSetting{}, ErrSettingsUnavailable
	}
	var next desktop.NetworkSetting
	if setting != nil {
		normalized, err := setting.Normalized()
		if err != nil {
			return desktop.NetworkSetting{}, err
		}
		next = normalized
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return desktop.NetworkSetting{}, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return desktop.NetworkSetting{}, ErrNotFound
	}
	bot := rec.Bots[index]
	if !botIsolated(bot) {
		// This bot shares the account's desktop, so its traffic leaves
		// with the account's desktops. A route of its own could not be
		// honored, and setting one would silently change every other bot
		// of the account.
		return desktop.NetworkSetting{}, ErrBotNetworkSharedDesktop
	}
	if next.Route == "" || next.Route == desktop.RouteDefault {
		bot.Network = nil
	} else {
		stored := next
		bot.Network = &stored
	}
	if bot == rec.Bots[index] {
		return next, nil
	}
	rec.Bots[index] = bot
	if err := s.save(ctx, tenantID, rec); err != nil {
		return desktop.NetworkSetting{}, err
	}
	return next, nil
}

// BotNetworkTargetForBot resolves where one bot's desktop lives, so its route
// can be pushed to the host that serves it.
func (s *Service) BotNetworkTargetForBot(ctx context.Context, tenantID, userID, botID string) (BotNetworkTarget, error) {
	bot, err := s.botForUser(ctx, tenantID, userID, botID)
	if err != nil {
		return BotNetworkTarget{}, err
	}
	owner, _ := desktop.SplitDesktopUser(userID)
	return BotNetworkTarget{
		ComputerNode: s.desktopComputerFor(ctx, tenantID, owner, bot),
		DesktopUser:  desktopUserForBot(owner, bot),
		BotName:      bot.Name,
		OwnDesktop:   botIsolated(bot),
		DesktopType:  botDesktopType(bot),
	}, nil
}

// BotNetworkEffective is the route one bot's desktop uses: its own choice
// when it has one, the account's route otherwise.
func (s *Service) BotNetworkEffective(ctx context.Context, tenantID, userID, botID string, accountRoute, accountProxyURL string) (string, string, error) {
	override, err := s.BotNetworkOverride(ctx, tenantID, userID, botID)
	if err != nil {
		return "", "", err
	}
	if override.Route != "" && override.Route != desktop.RouteDefault {
		return override.Route, override.ProxyURL, nil
	}
	return accountRoute, accountProxyURL, nil
}

// ErrBotNetworkUnavailable is returned when the network route cannot be
// read because the bot service is not there.
var ErrBotNetworkUnavailable = fmt.Errorf("%w: bot service is unavailable", ErrSettingsUnavailable)

// ErrBotNetworkSharedDesktop is returned when a bot that drives the
// account's one desktop is given a route of its own. Such a route could
// not be honored, and setting one would silently change the traffic of
// every other bot of the account.
var ErrBotNetworkSharedDesktop = fmt.Errorf("%w: this MBot shares the account's desktop, so it cannot have a route of its own", ErrInvalidInput)
