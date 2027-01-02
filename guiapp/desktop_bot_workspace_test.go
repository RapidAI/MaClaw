package guiapp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestListDesktopBotWorkspaceTree(t *testing.T) {
	prev := desktopBotExchangeOverride
	t.Cleanup(func() { desktopBotExchangeOverride = prev })

	var gotMethod, gotPath string
	desktopBotExchangeOverride = func(ctx context.Context, method, path string, body any, dest any, timeout time.Duration, headers map[string]string) (int, error) {
		gotMethod = method
		gotPath = path
		raw := `{"ok":true,"path":"/home/desktop/work/bot1/abc123","entries":[{"name":"out.pdf","path":"/home/desktop/work/bot1/abc123/out.pdf","is_dir":false,"size":42,"mtime_unix":1700000000}]}`
		return 200, json.Unmarshal([]byte(raw), dest)
	}

	app := &App{}
	tree, err := app.ListDesktopBotWorkspaceTree("bot1", "run_abc123", "")
	if err != nil {
		t.Fatalf("ListDesktopBotWorkspaceTree: %v", err)
	}
	if gotMethod != "GET" || !strings.HasPrefix(gotPath, "/api/v1/bots/bot1/workspace/tree?") || !strings.Contains(gotPath, "run_id=run_abc123") {
		t.Fatalf("unexpected request: %s %s", gotMethod, gotPath)
	}
	if tree.Path != "/home/desktop/work/bot1/abc123" || len(tree.Entries) != 1 || tree.Entries[0].Name != "out.pdf" {
		t.Fatalf("unexpected tree: %+v", tree)
	}
}
