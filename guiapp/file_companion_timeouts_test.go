package guiapp

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestFileCompanionStreamTimeoutsAreRelaxed(t *testing.T) {
	ctx := withFileCompanionStreamTimeouts(context.Background(), "file-companion:fc_test", desktopLaunchFileCompanion)
	got := llm.StreamTimeoutsForRequest(ctx, 600)
	want := fileCompanionStreamTimeouts()
	if got != want {
		t.Fatalf("companion limits = %+v, want %+v", got, want)
	}
	if got.FirstByte < llm.StreamFirstByteTimeout || got.Idle < llm.StreamIdleTimeoutLimit ||
		got.SoftTotal <= llm.StreamSoftTotalTimeout || got.HardTotal <= llm.StreamHardTotalTimeout {
		t.Fatalf("companion limits are not relaxed: %+v", got)
	}
	other := withFileCompanionStreamTimeouts(context.Background(), "desktop-user:1", "desktop")
	if otherGot := llm.StreamTimeoutsForRequest(other, 600); otherGot != llm.TieredStreamTimeoutsForProvider(600) {
		t.Fatalf("non-companion limits changed: %+v", otherGot)
	}
}

func TestFileCompanionStreamTimeoutsByPlatform(t *testing.T) {
	ctx := withFileCompanionStreamTimeouts(context.Background(), "desktop-user:1", desktopLaunchFileCompanion)
	if got := llm.StreamTimeoutsForRequest(ctx, 600); got != fileCompanionStreamTimeouts() {
		t.Fatalf("platform companion limits = %+v", got)
	}
}
