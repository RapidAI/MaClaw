package versioncheck

import (
	"strings"
	"testing"
)

func TestCompareVersionsNumericAndLegacyBareBuild(t *testing.T) {
	tests := []struct {
		a, b string
		want int
		ok   bool
	}{
		{"8.5.1.12758", "8.5.1.12758", 0, true},
		{"8.5.1.12757", "8.5.1.12758", -1, true},
		{"v8.5.1.12759", "8.5.1.12758", 1, true},
		{"8.5.1", "8.5.1.1", -1, true},
		{"12758", "8.5.1.12758", 0, true},
		{"12758", "8.5.1.12757", 1, true},
		{"8.5.1.12757", "12758", -1, true},
		{"dev+abc", "dev+abc", 0, true},
		{"dev", "8.5.1.1", 0, false},
	}
	for _, tc := range tests {
		got, ok := CompareVersions(tc.a, tc.b)
		if got != tc.want || ok != tc.ok {
			t.Errorf("CompareVersions(%q,%q) = %d,%v; want %d,%v", tc.a, tc.b, got, ok, tc.want, tc.ok)
		}
	}
}

func TestAssessUsesAsymmetricCompatibilityRules(t *testing.T) {
	client := Info{Component: ComponentMaclawGUI, Version: "8.5.1.12758", ProtocolVersion: ProtocolVersion}
	server := Info{Component: ComponentHub, Version: "8.5.1.12759", ProtocolVersion: ProtocolVersion}
	got := Assess(client, server)
	if got.Relation != RelationClientBehind || !got.Degraded || got.UpgradeServerRecommended {
		t.Fatalf("older client assessment: %+v", got)
	}

	got = Assess(server, client)
	if got.Relation != RelationServerBehind || !got.UpgradeServerRecommended || got.Degraded {
		t.Fatalf("newer client assessment: %+v", got)
	}

	matched := Assess(client, client)
	if matched.Relation != RelationMatched || matched.Degraded || matched.UpgradeServerRecommended {
		t.Fatalf("matched assessment: %+v", matched)
	}
}

func TestAssessProtocolVersionDominatesReleaseVersion(t *testing.T) {
	newClient := Info{Version: "8.5.1.12758", ProtocolVersion: 2}
	legacyServer := Info{Version: "9.9.9.99999", ProtocolVersion: 1}
	got := Assess(newClient, legacyServer)
	if got.Relation != RelationServerBehind || !got.UpgradeServerRecommended {
		t.Fatalf("protocol-newer client must require server upgrade: %+v", got)
	}

	got = Assess(legacyServer, newClient)
	if got.Relation != RelationClientBehind || !got.Degraded {
		t.Fatalf("protocol-older client must degrade rather than fail: %+v", got)
	}
}

func TestNewInfoNormalizesAndFallsBack(t *testing.T) {
	// A release build keeps its ldflags-injected metadata verbatim.
	release := NewInfo(ComponentHub, "12758", "abc123", "2026-01-02T03:04:05Z", ProtocolVersion)
	if release.Version != "12758" || release.Commit != "abc123" || release.BuiltAt != "2026-01-02T03:04:05Z" {
		t.Fatalf("release info mutated: %+v", release)
	}
	if release.Component != ComponentHub || release.ProtocolVersion != ProtocolVersion {
		t.Fatalf("release info identity: %+v", release)
	}

	// A dev build must never report an empty version: it either carries the
	// dev+VCS fallback or the plain dev marker, so every binary is inspectable.
	dev := NewInfo(ComponentDesktopd, "dev", "", "", ProtocolVersion)
	if dev.Version == "" {
		t.Fatal("dev build reported an empty version")
	}
	if dev.Version != "dev" && !strings.HasPrefix(dev.Version, "dev+") {
		t.Fatalf("unexpected dev fallback version %q", dev.Version)
	}

	// Whitespace and NUL padding from sloppy ldflags must not break parsing.
	padded := NewInfo(ComponentMaclawSrv, " 12758\x00", "", "", ProtocolVersion)
	if padded.Version != "12758" {
		t.Fatalf("padded version %q", padded.Version)
	}

	// Negative protocol versions are clamped to the pre-protocol zero value.
	clamped := NewInfo(ComponentMaclawGUI, "1.0", "", "", -3)
	if clamped.ProtocolVersion != 0 {
		t.Fatalf("protocol = %d, want 0", clamped.ProtocolVersion)
	}
}

func TestHolderKeepsComponentIdentityAcrossSet(t *testing.T) {
	h := NewHolder(ComponentHub, "dev", "", "", ProtocolVersion)
	initial := h.Current()
	if initial.Component != ComponentHub || initial.ProtocolVersion != ProtocolVersion {
		t.Fatalf("initial holder info: %+v", initial)
	}

	h.Set("12758", "abc123", "2026-01-02T03:04:05Z")
	updated := h.Current()
	if updated.Version != "12758" || updated.Commit != "abc123" || updated.BuiltAt != "2026-01-02T03:04:05Z" {
		t.Fatalf("set did not install release metadata: %+v", updated)
	}
	if updated.Component != ComponentHub || updated.ProtocolVersion != ProtocolVersion {
		t.Fatalf("set must not mutate identity: %+v", updated)
	}

	// Snapshots are copies: mutating the returned struct must not leak back.
	updated.Version = "corrupted"
	if h.Current().Version != "12758" {
		t.Fatal("holder state mutated through a snapshot")
	}
}
