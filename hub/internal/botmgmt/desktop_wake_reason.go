package botmgmt

import (
	"context"
	"strings"
)

// Desktop wake reasons forwarded to desktopd. Watching must not start the
// GUI; only these two may.
const (
	DesktopWakeBot   = "bot-desktop"
	DesktopWakeHuman = "human-wake"
)

type desktopWakeReasonKey struct{}

// WithDesktopWakeReason labels one Desktop.Open as bot-desktop or human-wake.
func WithDesktopWakeReason(ctx context.Context, reason string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, desktopWakeReasonKey{}, reason)
}

// DesktopWakeReasonFrom reads the reason set by WithDesktopWakeReason.
func DesktopWakeReasonFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	reason, _ := ctx.Value(desktopWakeReasonKey{}).(string)
	return reason
}

type desktopKindKey struct{}

// withDesktopKind labels one Desktop.Open as android_tablet or android_phone.
// Empty is the Linux remote desktop and is not stored.
func withDesktopKind(ctx context.Context, kind string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, desktopKindKey{}, strings.TrimSpace(kind))
}

// DesktopKindFrom reads the kind set by withDesktopKind.
func DesktopKindFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	kind, _ := ctx.Value(desktopKindKey{}).(string)
	return strings.TrimSpace(kind)
}

type desktopOrientationKey struct{}

// withDesktopOrientation labels one Desktop.Open with the last rotation.
// Empty is the device's natural orientation and is not stored.
func withDesktopOrientation(ctx context.Context, orientation string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, desktopOrientationKey{}, strings.TrimSpace(orientation))
}

// DesktopOrientationFrom reads the orientation set by withDesktopOrientation.
func DesktopOrientationFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	orient, _ := ctx.Value(desktopOrientationKey{}).(string)
	return strings.TrimSpace(orient)
}
