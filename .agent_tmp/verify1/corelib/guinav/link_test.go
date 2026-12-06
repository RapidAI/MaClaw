package guinav

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseAndCanonical(t *testing.T) {
	got, ok := Canonical("  MACLAW://NAV/Knowledge/  ")
	if !ok || got != "maclaw://nav/knowledge" {
		t.Fatalf("canonical feature = %q %v", got, ok)
	}
	if id, ok := Parse(got); !ok || id != "knowledge" {
		t.Fatalf("parse canonical = %q %v", id, ok)
	}
	https, ok := Canonical(" HTTPS://Example.com/a ")
	if !ok || https != "HTTPS://Example.com/a" {
		t.Fatalf("https = %q %v", https, ok)
	}
	empty, ok := Canonical("  ")
	if !ok || empty != "" {
		t.Fatalf("empty = %q %v", empty, ok)
	}
	for _, raw := range []string{
		"javascript:alert(1)",
		"maclaw://nav/not-a-page",
		"maclaw://nav/knowledge/extra",
		"maclaw://nav/knowledge/../bots",
		"maclaw://nav/../bots",
		"maclaw://nav/knowledge?x=1",
		"maclaw://credit/ABCDEF2345",
		"maclaw:nav/knowledge",
		"data:text/html,hi",
		"https://",
		"http://",
		"https://example.com/a b",
	} {
		if _, ok := Canonical(raw); ok {
			t.Errorf("accepted %q", raw)
		}
	}
	if URL("nope") != "" || URL("knowledge") != "maclaw://nav/knowledge" {
		t.Fatalf("URL map = %q %q", URL("nope"), URL("knowledge"))
	}
	for _, id := range []string{"settings-general", "settings-llm-providers", "settings-pet-store", "companion", "online-update", "checkin"} {
		got, ok := Canonical("maclaw://nav/" + id)
		if !ok || got != "maclaw://nav/"+id {
			t.Fatalf("canonical %s = %q %v", id, got, ok)
		}
	}
}

func TestFeatureIDsMatchClients(t *testing.T) {
	root := repoRoot(t)
	checks := []struct {
		rel   string
		quote string
	}{
		{rel: "guiapp/frontend/src/utils/guiNavLink.ts", quote: `"`},
		{rel: "hub/web/admin/notification-tab.js", quote: `'`},
		{rel: "hubcenter/web/admin/assets/js/notification-admin.js", quote: `'`},
	}
	ids := IDs()
	for _, check := range checks {
		body, err := os.ReadFile(filepath.Join(root, check.rel))
		if err != nil {
			t.Fatalf("read %s: %v", check.rel, err)
		}
		text := string(body)
		for _, id := range ids {
			token := check.quote + id + check.quote
			if !strings.Contains(text, token) {
				t.Errorf("%s missing %s", check.rel, token)
			}
		}
		if strings.HasSuffix(check.rel, ".js") {
			if got := strings.Count(text, "{ id: '"); got != len(ids) {
				t.Errorf("%s feature rows = %d, want %d", check.rel, got, len(ids))
			}
		}
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}
