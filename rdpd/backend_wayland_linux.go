//go:build linux

package rdpd

import "context"

// PortalTokenStore persists XDG Desktop Portal restore_token values in SQLite
// (mrdp_portal_tokens table) so Ubuntu 24.04/26.04 Wayland users are not
// re-prompted for ScreenCast/RemoteDesktop approval after every restart.
type PortalTokenStore interface {
	GetPortalToken(ctx context.Context, uid int, desktopEnv string) (string, bool, error)
	PutPortalToken(ctx context.Context, uid int, desktopEnv, token string) error
}

// WaylandPortalConfig configures the XDG Desktop Portal + PipeWire backend.
type WaylandPortalConfig struct {
	UserUID    int
	DesktopEnv string
	Tokens     PortalTokenStore
}
