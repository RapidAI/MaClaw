package main

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func TestDesktopStepTimeoutPublishOutlastsPipeline(t *testing.T) {
	if got := desktopStepTimeout("publish"); got < 240*time.Second {
		t.Fatalf("publish hard timeout %s is shorter than the pipeline's own step budgets", got)
	}
	if got := desktopStepTimeout("navigate"); got != 45*time.Second {
		t.Fatalf("navigate %s", got)
	}
}

func TestDesktopStepTimeoutOpenScreenOutlastsRedroidBudget(t *testing.T) {
	if got := desktopStepTimeout("open_screen"); got <= desktop.RedroidOpenBudget {
		t.Fatalf("open_screen hard timeout %s must outlast RedroidOpenBudget (%s)", got, desktop.RedroidOpenBudget)
	}
}
