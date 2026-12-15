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

func TestAcpClientConfigLocalRelayTransport(t *testing.T) {
	for _, raw := range []string{"localrelay", "local-relay", "local_relay", "relay", "bridge", "localbridge", "local_bridge", "LOCALRELAY"} {
		cfg := AppConfig{AcpClientEnabled: boolPtr(true), AcpAgentTransport: raw}
		if got := cfg.AcpAgentTransportKind(); got != "localrelay" {
			t.Fatalf("transport %q = %q, want localrelay", raw, got)
		}
		if !cfg.AcpAgentConfigured() {
			t.Fatalf("transport %q must count as configured without a command or port", raw)
		}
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

// The agent process needs the environment it authenticates from, so the
// operator must be able to write it either way.
func TestAcpAgentEnvMapAcceptsBothShapes(t *testing.T) {
	cfg := AppConfig{AcpAgentEnv: "GEMINI_API_KEY=abc\nAGY_HOME=/opt/agy"}
	env := cfg.AcpAgentEnvMap()
	if env["GEMINI_API_KEY"] != "abc" || env["AGY_HOME"] != "/opt/agy" {
		t.Fatalf("env = %#v, want the KEY=VALUE lines parsed", env)
	}

	object := AppConfig{AcpAgentEnv: `{"GEMINI_API_KEY":"abc","WITH_EQUALS":"a=b"}`}
	env = object.AcpAgentEnvMap()
	if env["GEMINI_API_KEY"] != "abc" || env["WITH_EQUALS"] != "a=b" {
		t.Fatalf("env = %#v, want the JSON object parsed", env)
	}

	blank := AppConfig{AcpAgentEnv: "   "}
	if blank.AcpAgentEnvMap() != nil {
		t.Fatal("a blank environment must stay empty")
	}
}

// The authenticate params override exists for agents whose params carry a
// different shape than the default one.
func TestAcpAgentAuthParamsMap(t *testing.T) {
	cfg := AppConfig{AcpAgentAuthParams: `{"methodId":"gemini-api-key","apiKey":"abc"}`}
	params := cfg.AcpAgentAuthParamsMap()
	if params["methodId"] != "gemini-api-key" || params["apiKey"] != "abc" {
		t.Fatalf("params = %#v, want the JSON object parsed", params)
	}

	broken := AppConfig{AcpAgentAuthParams: "{not json"}
	if broken.AcpAgentAuthParamsMap() != nil {
		t.Fatal("an invalid params object must be ignored")
	}
}
