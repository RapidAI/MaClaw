package httpapi

import (
	"context"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// desktopDeviceContext resolves the device a desktop user drives and puts it
// on the context. A tablet or phone bot owns a redroid container; without
// its kind the pool opens the owner's Linux screen and the bot drives the
// wrong machine (an android_tablet bot woke the owner's Xvfb and ran its
// task on the owner's Chromium instead of its own tablet). The kind comes
// from the bot record, which the Hub owns, so the caller never has to name
// the device it meant.
//
// The returned kind is the stored device class: android_tablet or
// android_phone, and empty for a Linux desktop.
func desktopDeviceContext(ctx context.Context, bots []*botmgmt.Service, tenantID, userID string) (context.Context, string) {
	if ctx == nil {
		ctx = context.Background()
	}
	for _, svc := range bots {
		if svc == nil {
			continue
		}
		kind, orient, ok := svc.DesktopScreenIdentity(tenantID, userID)
		if !ok {
			continue
		}
		if !desktop.BotDesktopTypeIsOwnContainer(kind) {
			// A Linux desktop is stored as the empty kind. It keeps the
			// Linux screen and its browser.
			return ctx, ""
		}
		ctx = desktoppool.WithDesktopKind(ctx, kind)
		if orient != "" {
			ctx = desktoppool.WithDesktopOrientation(ctx, orient)
		}
		return ctx, strings.TrimSpace(kind)
	}
	return ctx, ""
}

// desktopSessionIsAndroid reports a redroid session. Its display is the adb
// serial of the bot's own container, not an X display, and it has no browser
// to hand out.
func desktopSessionIsAndroid(session desktoppool.DesktopSession) bool {
	return desktop.ValidRedroidADBSerial(session.Display)
}

// desktopSessionIsHostScreen is the computer's own screen. The marker is
// the node kind together with display :gui. A simulator UDID on a gui node
// is not this screen, and an empty CDP by itself is not either.
func desktopSessionIsHostScreen(session desktoppool.DesktopSession) bool {
	return session.HostKind == "gui" && session.Display == ":gui"
}

// desktopSessionIsWindows reports a PocketNT Windows container session.
// Its display is the viewer protocol ("vnc" or "rdp"), not an X display,
// and it has no Linux CDP browser to hand out.
func desktopSessionIsWindows(kind string, session desktoppool.DesktopSession) bool {
	if desktop.BotDesktopTypeIsWindows(kind) {
		return true
	}
	disp := strings.ToLower(strings.TrimSpace(session.Display))
	return disp == "vnc" || disp == "rdp"
}

// desktopSessionIsMacOS reports an iDroid container. It has a viewer URL and
// no Linux CDP browser.
func desktopSessionIsMacOS(kind string) bool {
	return desktop.BotDesktopTypeIsMacOS(kind)
}

// desktopSessionBrowserCDP is the CDP URL handed to MaClawSrv. The host
// screen, a phone, and a PocketNT Windows container have none. Skipping
// the relay must not skip the node session call that already happened
// inside OpenDesktop.
func desktopSessionBrowserCDP(ctx context.Context, tenantID, userID string, session desktoppool.DesktopSession) (string, error) {
	kind := desktoppool.DesktopKindOf(ctx)
	if desktopSessionIsHostScreen(session) || desktopSessionIsAndroid(session) || desktopSessionIsWindows(kind, session) || desktopSessionIsMacOS(kind) {
		return "", nil
	}
	return cdpURLForSession(ctx, tenantID, userID, session)
}
