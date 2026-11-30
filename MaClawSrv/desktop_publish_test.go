package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

// A missing picture would only fail inside the site's upload POST
// (net::ERR_FILE_NOT_FOUND); the precheck names it before anything fills.
func TestPublishRefusesMissingPictureFiles(t *testing.T) {
	old := desktopPublishFilesProbe
	desktopPublishFilesProbe = func(_ context.Context, _ agentruntime.Scope, cmd string) (string, error) {
		if !strings.Contains(cmd, `[ -f "$f" ]`) {
			t.Fatalf("probe command: %q", cmd)
		}
		return "MISSING:/desktops/.scratch/maclaw-bot_x/run-r/fig2.png\n", nil
	}
	t.Cleanup(func() { desktopPublishFilesProbe = old })
	got := desktopPublishMissingFiles(agentruntime.Scope{UserID: "u+bot_x", RunID: "run_r"}, []string{"/desktops/.scratch/maclaw-bot_x/run-r/fig2.png"})
	if len(got) != 1 || got[0] != "/desktops/.scratch/maclaw-bot_x/run-r/fig2.png" {
		t.Fatalf("missing: %q", got)
	}
	// A probe error without MISSING lines must not block the publish.
	desktopPublishFilesProbe = func(context.Context, agentruntime.Scope, string) (string, error) {
		return "", fmt.Errorf("container down")
	}
	if got := desktopPublishMissingFiles(agentruntime.Scope{UserID: "u+bot_x"}, []string{"/tmp/a.png"}); len(got) != 0 {
		t.Fatalf("probe failure must not block: %q", got)
	}
}
