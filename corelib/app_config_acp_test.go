package corelib

import "testing"

func TestAcpClientConfigDefaults(t *testing.T) {
	var cfg AppConfig
	if cfg.IsAcpClientEnabled() {
		t.Fatal("ACP client must be off by default")
	}
	if got := cfg.AcpAgentTransportKind(); got != "stdio" {
		t.Fatalf("transport = %q, want stdio", got)
	}
	if cfg.AcpAgentConfigured() {
		t.Fatal("an unconfigured agent must not report as configured")
	}
	if !cfg.IsAcpAgentAutoApprove() {
		t.Fatal("auto approve defaults to on so a delegated turn is not blocked")
	}
}

func TestAcpClientConfigReadsOperatorsChoice(t *testing.T) {
	cfg := AppConfig{
		AcpClientEnabled:  boolPtr(true),
		AcpAgentCommand:   "gemini --experimental-acp",
		AcpAgentTransport: "stdio",
	}
	if !cfg.IsAcpClientEnabled() {
		t.Fatal("ACP client must be enabled")
	}
	if got := cfg.AcpAgentTransportKind(); got != "stdio" {
		t.Fatalf("transport = %q, want stdio", got)
	}
	if !cfg.AcpAgentConfigured() {
		t.Fatal("a configured stdio agent must report as configured")
	}

	// The transport kind is case-insensitive.
	upper := AppConfig{AcpAgentTransport: "TCP"}
	if got := upper.AcpAgentTransportKind(); got != "tcp" {
		t.Fatalf("transport = %q, want tcp", got)
	}
}

func TestAcpClientConfigTCPNeedsPort(t *testing.T) {
	cfg := AppConfig{AcpClientEnabled: boolPtr(true), AcpAgentTransport: "tcp"}
	if cfg.AcpAgentConfigured() {
		t.Fatal("the tcp transport needs a port before it is configured")
	}
	cfg.AcpAgentPort = 18789
	if !cfg.AcpAgentConfigured() {
		t.Fatal("the tcp transport is configured once it has a port")
	}
}

func boolPtr(v bool) *bool { return &v }
