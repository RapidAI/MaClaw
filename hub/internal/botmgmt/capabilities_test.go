package botmgmt

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/botcapability"
)

func TestOwnerCapabilitiesPushKeepsOtherConfigAndSkipsASecondPush(t *testing.T) {
	svc, rec := newPrincipalLLMFixture(t, nil, record{})
	view, err := svc.UpdateOwnerCapabilities(context.Background(), "tenant-a", "alice", botcapability.Update{
		UpsertMCP: []botcapability.Server{{
			Name: "search", Transport: "http", URL: "https://mcp.example/mcp", AuthSecret: "sekret",
		}},
		UpsertSkills: []botcapability.Skill{{Name: "draft", Description: "save", Body: "Write the draft."}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.Warning != "" || len(view.MCP) != 2 || !view.MCP[0].Builtin || view.MCP[0].ID != botcapability.BuiltinHostID || !view.MCP[1].SecretSet || view.MCP[1].URL != "https://mcp.example/mcp" {
		t.Fatalf("view: %#v", view)
	}
	pushed := rec.last(t)
	if pushed["language"] != "zh" {
		t.Fatalf("push replaced the config: %#v", pushed)
	}
	got, ok := pushed["desktop_bot_capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("capabilities missing: %#v", pushed["desktop_bot_capabilities"])
	}
	raw, _ := got["mcp"].([]any)
	if len(raw) != 1 {
		t.Fatalf("mcp: %#v", got)
	}
	if rec.count() != 1 {
		t.Fatalf("pushes = %d", rec.count())
	}
	if err := svc.ensureBotCapabilities(context.Background(), "tenant-a", "alice"); err != nil {
		t.Fatal(err)
	}
	if rec.count() != 1 {
		t.Fatalf("unchanged document was pushed again: %d", rec.count())
	}
	gotView, err := svc.GetOwnerCapabilities(context.Background(), "tenant-a", "alice")
	if err != nil || len(gotView.Skills) != 1 || gotView.Skills[0].Name != "draft" {
		t.Fatalf("get: %#v %v", gotView, err)
	}
}

func TestOwnerCapabilitiesBuiltinDisableIsStoredAndPushed(t *testing.T) {
	svc, rec := newPrincipalLLMFixture(t, nil, record{})
	view, err := svc.UpdateOwnerCapabilities(context.Background(), "tenant-a", "alice", botcapability.Update{
		SetDisabled: map[string]bool{"maclaw": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.MCP) != 1 || !view.MCP[0].Builtin || view.MCP[0].ID != botcapability.BuiltinHostID || !view.MCP[0].Disabled {
		t.Fatalf("view: %#v", view.MCP)
	}
	pushed := rec.last(t)
	got, ok := pushed["desktop_bot_capabilities"].(map[string]any)
	if !ok || got["builtin_disabled"] != true {
		t.Fatalf("push: %#v", pushed["desktop_bot_capabilities"])
	}
	if raw, ok := got["mcp"].([]any); ok && len(raw) != 0 {
		t.Fatalf("built-in host was stored as a server: %#v", got)
	}
	if _, err := svc.UpdateOwnerCapabilities(context.Background(), "tenant-a", "alice", botcapability.Update{
		RemoveMCP: []string{botcapability.BuiltinHostID},
	}); err == nil || !strings.Contains(err.Error(), "cannot be removed") {
		t.Fatal(err)
	}
}
