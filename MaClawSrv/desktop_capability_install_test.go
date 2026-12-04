package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/botcapability"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// capabilityInstallCtx builds the turn context the way InvokeTool does: the
// fixed config snapshot, the shared overlay pointer, and the Hub identity
// from the instance metadata.
func capabilityInstallCtx(t *testing.T, doc botcapability.Document, phase string) context.Context {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(context.Background(), desktopAppConfigKey{}, corelib.AppConfig{DesktopBotCapabilities: raw})
	ctx = context.WithValue(ctx, desktopPhaseKey{}, phase)
	ctx = context.WithValue(ctx, desktopCapabilityOverlayKey{}, &desktopCapabilityOverlay{})
	ctx = context.WithValue(ctx, desktopHubIdentityKey{}, desktopHubIdentity{tenantID: "tenant-a", userID: "alice", instanceID: "bot1"})
	return ctx
}

func captureCapabilityHubPost(t *testing.T) *map[string]any {
	t.Helper()
	prev := desktopCapabilityHubPost
	t.Cleanup(func() { desktopCapabilityHubPost = prev })
	var got map[string]any
	desktopCapabilityHubPost = func(_ context.Context, body map[string]any) error {
		got = body
		return nil
	}
	return &got
}

func TestDesktopCapInstallMCPServerWritesHubAndSeesItSameTurn(t *testing.T) {
	got := captureCapabilityHubPost(t)
	ctx := capabilityInstallCtx(t, botcapability.Document{}, "execute")
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	out, err := operateDesktop(ctx, scope, map[string]any{
		"action":   "cap_install",
		"cap_kind": "mcp",
		"spec": map[string]any{
			"name":    "filesystem",
			"command": "npx",
			"args":    []any{"-y", "@modelcontextprotocol/server-filesystem", "/tmp"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "filesystem") {
		t.Fatalf("result: %s", out)
	}
	if got == nil || (*got)["user_id"] != "alice" || (*got)["tenant_id"] != "tenant-a" {
		t.Fatalf("hub body identity: %#v", *got)
	}
	upserts, ok := (*got)["upsert_mcp"].([]any)
	if !ok || len(upserts) != 1 {
		t.Fatalf("hub body upsert: %#v", *got)
	}
	first, _ := upserts[0].(map[string]any)
	if first["name"] != "filesystem" || first["transport"] != "stdio" || first["command"] != "npx" {
		t.Fatalf("upsert server: %#v", first)
	}
	// The same turn already sees the server through the overlay.
	listed, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_list"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(listed, "filesystem") {
		t.Fatalf("cap_list after install: %s", listed)
	}
}

func TestDesktopCapInstallSkillAndRemove(t *testing.T) {
	got := captureCapabilityHubPost(t)
	ctx := capabilityInstallCtx(t, botcapability.Document{}, "execute")
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	_, err := operateDesktop(ctx, scope, map[string]any{
		"action":   "cap_install",
		"cap_kind": "skill",
		"spec":     map[string]any{"name": "draft", "description": "save a draft", "body": "Write the draft."},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("hub never called")
	}
	out, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_remove", "cap_kind": "skill", "name": "draft"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Removed") {
		t.Fatalf("remove result: %s", out)
	}
	removes, _ := (*got)["remove_skills"].([]any)
	if len(removes) != 1 || removes[0] != "draft" {
		t.Fatalf("remove body: %#v", *got)
	}
}

func TestDesktopCapRemoveMCPResolvesNameToID(t *testing.T) {
	got := captureCapabilityHubPost(t)
	doc := botcapability.Document{MCP: []botcapability.Server{{Name: "Filesystem", Transport: "stdio", Command: "npx"}}}
	norm, err := botcapability.Normalize(doc)
	if err != nil {
		t.Fatal(err)
	}
	ctx := capabilityInstallCtx(t, norm, "execute")
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	if _, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_remove", "cap_kind": "mcp", "name": "Filesystem"}); err != nil {
		t.Fatal(err)
	}
	removes, _ := (*got)["remove_mcp"].([]any)
	if len(removes) != 1 || removes[0] != norm.MCP[0].ID {
		t.Fatalf("remove_mcp should carry the id: %#v want %s", *got, norm.MCP[0].ID)
	}
	// The overlay no longer lists it.
	doc2, err := desktopCapabilityDoc(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc2.MCP) != 0 {
		t.Fatalf("overlay still has the server: %#v", doc2.MCP)
	}
}

func TestDesktopCapRemoveRefusesBuiltinHost(t *testing.T) {
	got := captureCapabilityHubPost(t)
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	for _, doc := range []botcapability.Document{{}, {BuiltinDisabled: true}} {
		for _, phase := range []string{"plan", "execute"} {
			ctx := capabilityInstallCtx(t, doc, phase)
			for _, name := range []string{"maclaw", "MaClaw"} {
				_, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_remove", "cap_kind": "mcp", "name": name})
				if err == nil || !strings.Contains(err.Error(), "cannot be removed") || strings.Contains(err.Error(), "local_task") || strings.Contains(err.Error(), "turned off") {
					t.Fatalf("off=%v phase=%s name=%s: %v", doc.BuiltinDisabled, phase, name, err)
				}
			}
		}
	}
	if len(*got) != 0 {
		t.Fatalf("builtin remove was posted: %#v", *got)
	}
	// Display name "MaClaw" is the built-in host. A different id is a user
	// server and still removes by that id.
	norm, err := botcapability.Normalize(botcapability.Document{MCP: []botcapability.Server{{
		ID: "echo", Name: "MaClaw", Transport: "stdio", Command: "echo",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if norm.BuiltinDisabled {
		t.Fatal("a user server named MaClaw turned the built-in host off")
	}
	ctx := capabilityInstallCtx(t, norm, "execute")
	if _, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_remove", "cap_kind": "mcp", "name": "echo"}); err != nil {
		t.Fatal(err)
	}
	removes, _ := (*got)["remove_mcp"].([]any)
	if len(removes) != 1 || removes[0] != "echo" {
		t.Fatalf("user server remove: %#v", *got)
	}
}

func TestDesktopCapInstallWaitsForExecute(t *testing.T) {
	captureCapabilityHubPost(t)
	ctx := capabilityInstallCtx(t, botcapability.Document{}, "plan")
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	_, err := operateDesktop(ctx, scope, map[string]any{
		"action":   "cap_install",
		"cap_kind": "mcp",
		"spec":     map[string]any{"name": "x", "command": "npx"},
	})
	if err == nil || err.Error() != desktopbot.PlanPhaseNextStep {
		t.Fatalf("plan phase install: %v", err)
	}
}

func TestDesktopCapInstallNeedsHubBot(t *testing.T) {
	captureCapabilityHubPost(t)
	ctx := capabilityInstallCtx(t, botcapability.Document{}, "execute")
	// A non-Hub bot has no identity.
	ctx = context.WithValue(ctx, desktopHubIdentityKey{}, desktopHubIdentity{})
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	_, err := operateDesktop(ctx, scope, map[string]any{
		"action":   "cap_install",
		"cap_kind": "mcp",
		"spec":     map[string]any{"name": "x", "command": "npx"},
	})
	if err == nil || !strings.Contains(err.Error(), "not a Hub bot") {
		t.Fatalf("non-hub install: %v", err)
	}
}

func TestDesktopCapInstallValidatesSpec(t *testing.T) {
	captureCapabilityHubPost(t)
	ctx := capabilityInstallCtx(t, botcapability.Document{}, "execute")
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "bot1"}
	if _, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_install", "kind": "mcp"}); err == nil {
		t.Fatal("missing spec accepted")
	}
	if _, err := operateDesktop(ctx, scope, map[string]any{
		"action": "cap_install", "kind": "skill",
		"spec": map[string]any{"name": "x"},
	}); err == nil || !strings.Contains(err.Error(), "body") {
		t.Fatalf("skill without body: %v", err)
	}
	if _, err := operateDesktop(ctx, scope, map[string]any{"action": "cap_install", "spec": map[string]any{}}); err == nil || !strings.Contains(err.Error(), "kind") {
		t.Fatalf("missing kind: %v", err)
	}
}
