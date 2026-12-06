package httpapi

import (
	"context"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

func botmgmtDesktopWakeReason(ctx context.Context) string {
	return botmgmt.DesktopWakeReasonFrom(ctx)
}

func botmgmtDesktopKind(ctx context.Context) string {
	return botmgmt.DesktopKindFrom(ctx)
}

func botmgmtDesktopOrientation(ctx context.Context) string {
	return botmgmt.DesktopOrientationFrom(ctx)
}
