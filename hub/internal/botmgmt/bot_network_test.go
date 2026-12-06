package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestBotNetworkOverrideIsStoredPerBot(t *testing.T) {
	settings := &memSettings{}
	raw, _ := json.Marshal(record{
		Bots: []Bot{
			// An isolated bot drives its own desktop, so it may leave the
			// account route. A shared bot uses the account's desktop and
			// may not.
			{ID: "bot_a", Name: "a", InstanceID: "i", OwnerUserID: "alice", DesktopMode: "isolated"},
			{ID: "bot_b", Name: "b", InstanceID: "j", OwnerUserID: "alice"},
		},
	})
	_ = settings.Set(context.Background(), storageKey("t"), string(raw))
	svc := NewService(settings)
	ctx := context.Background()

	// No route of its own yet: the account route applies.
	override, err := svc.BotNetworkOverride(ctx, "t", "alice", "bot_a")
	if err != nil || override.Route != "" {
		t.Fatalf("override=%+v err=%v", override, err)
	}
	route, proxyURL, err := svc.BotNetworkEffective(ctx, "t", "alice", "bot_a", "smart", "")
	if err != nil || route != "smart" || proxyURL != "" {
		t.Fatalf("effective=%q %q err=%v", route, proxyURL, err)
	}

	// One bot may leave the group.
	stored, err := svc.SetBotNetworkOverride(ctx, "t", "alice", "bot_a", &desktop.NetworkSetting{Route: desktop.RouteCustom, ProxyURL: "http://p.example:8080"})
	if err != nil || stored.Route != desktop.RouteCustom {
		t.Fatalf("stored=%+v err=%v", stored, err)
	}
	route, proxyURL, err = svc.BotNetworkEffective(ctx, "t", "alice", "bot_a", "smart", "")
	if err != nil || route != desktop.RouteCustom || proxyURL != "http://p.example:8080" {
		t.Fatalf("effective=%q %q err=%v", route, proxyURL, err)
	}
	// The other bot of the same account still follows the account route.
	route, _, err = svc.BotNetworkEffective(ctx, "t", "alice", "bot_b", "smart", "")
	if err != nil || route != "smart" {
		t.Fatalf("other bot=%q err=%v", route, err)
	}
	// A bot that shares the account's desktop cannot have a route of its
	// own: its traffic leaves with the account's desktops.
	if _, err := svc.SetBotNetworkOverride(ctx, "t", "alice", "bot_b", &desktop.NetworkSetting{Route: desktop.RouteDirect}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("shared bot: %v", err)
	}
	// Another owner's bot is not found.
	if _, err := svc.SetBotNetworkOverride(ctx, "t", "bob", "bot_a", &desktop.NetworkSetting{Route: desktop.RouteDirect}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other owner: %v", err)
	}
	// A custom route without a proxy server is refused.
	if _, err := svc.SetBotNetworkOverride(ctx, "t", "alice", "bot_a", &desktop.NetworkSetting{Route: desktop.RouteCustom}); err == nil {
		t.Fatal("a custom route without a proxy server was accepted")
	}
	// Clearing the route sends the bot back to the account route.
	if _, err := svc.SetBotNetworkOverride(ctx, "t", "alice", "bot_a", nil); err != nil {
		t.Fatal(err)
	}
	override, err = svc.BotNetworkOverride(ctx, "t", "alice", "bot_a")
	if err != nil || override.Route != "" {
		t.Fatalf("cleared=%+v err=%v", override, err)
	}
}
