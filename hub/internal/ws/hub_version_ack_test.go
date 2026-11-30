package ws

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/versioncheck"
	"github.com/RapidAI/CodeClaw/hub/internal/buildinfo"
)

func TestInjectHubVersionAddsCurrentBuildInfo(t *testing.T) {
	buildinfo.Set("12758", "abc123", "2026-01-02T03:04:05Z")
	t.Cleanup(func() { buildinfo.Set("", "", "") })

	payload := map[string]any{"ok": true}
	injectHubVersion(payload)

	raw, ok := payload["hub_version"]
	if !ok {
		t.Fatal("ack payload missing hub_version")
	}
	info, ok := raw.(versioncheck.Info)
	if !ok {
		t.Fatalf("hub_version type %T, want versioncheck.Info", raw)
	}
	if info.Component != versioncheck.ComponentHub {
		t.Fatalf("component = %q, want %q", info.Component, versioncheck.ComponentHub)
	}
	if info.Version != "12758" {
		t.Fatalf("version = %q, want 12758", info.Version)
	}
	if info.ProtocolVersion != versioncheck.ProtocolVersion {
		t.Fatalf("protocol = %d, want %d", info.ProtocolVersion, versioncheck.ProtocolVersion)
	}
	if info.Commit != "abc123" || info.BuiltAt != "2026-01-02T03:04:05Z" {
		t.Fatalf("commit/builtAt not propagated: %+v", info)
	}
}
