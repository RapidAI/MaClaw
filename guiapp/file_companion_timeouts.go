package guiapp

import (
	"context"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// Companion turns stream long-form teaching output (a full-document handout or
// exam for a textbook) whose reasoning and answer tokens legitimately run well
// past the coding defaults (300s soft / 600s hard total). The first-byte and
// idle tiers still abort a genuinely stalled upstream, and the reader can stop
// the turn at any time, so the total window is widened instead of disabled.
const (
	fileCompanionStreamFirstByteTimeout = 2 * time.Minute
	fileCompanionStreamIdleTimeout      = 2 * time.Minute
	fileCompanionStreamSoftTotalTimeout = 30 * time.Minute
	fileCompanionStreamHardTotalTimeout = 60 * time.Minute
)

func fileCompanionStreamTimeouts() llm.TieredStreamTimeouts {
	return llm.TieredStreamTimeouts{
		FirstByte: fileCompanionStreamFirstByteTimeout,
		Idle:      fileCompanionStreamIdleTimeout,
		SoftTotal: fileCompanionStreamSoftTotalTimeout,
		HardTotal: fileCompanionStreamHardTotalTimeout,
	}
}

// withFileCompanionStreamTimeouts gives a companion turn the relaxed stream
// watchdog limits. Every other owner keeps the shared tiered defaults.
func withFileCompanionStreamTimeouts(ctx context.Context, userID, platform string) context.Context {
	if !fileCompanionTurnWithoutTools(userID, platform) {
		return ctx
	}
	return llm.WithStreamTimeouts(ctx, fileCompanionStreamTimeouts())
}
