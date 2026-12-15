package guiapp

import (
	"strings"
	"testing"
)

// The external ACP agent needs its own environment and its credential
// method, so the config API must accept and persist both.
func TestPatchConfigFieldsStoresTheACPAgentEnvironmentAndCredential(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"acp_agent_env":         "GEMINI_API_KEY=abc",
		"acp_agent_auth_method": "gemini-api-key",
		"acp_agent_auth_token":  "secret",
		"acp_agent_auth_params": `{"methodId":"gemini-api-key"}`,
	})
	if err != nil {
		t.Fatalf("PatchConfigFields() error = %v", err)
	}
	if patched.AcpAgentEnv != "GEMINI_API_KEY=abc" {
		t.Fatalf("AcpAgentEnv = %q, want the agent environment", patched.AcpAgentEnv)
	}
	if patched.AcpAgentAuthMethod != "gemini-api-key" {
		t.Fatalf("AcpAgentAuthMethod = %q, want gemini-api-key", patched.AcpAgentAuthMethod)
	}
	if patched.AcpAgentAuthToken != "secret" {
		t.Fatalf("AcpAgentAuthToken = %q, want the credential", patched.AcpAgentAuthToken)
	}
	if patched.AcpAgentAuthParams == "" {
		t.Fatal("AcpAgentAuthParams must keep the operator supplied params")
	}

	env := patched.AcpAgentEnvMap()
	if env["GEMINI_API_KEY"] != "abc" {
		t.Fatalf("AcpAgentEnvMap() = %#v, want the agent environment parsed", env)
	}
}

// Choosing the local-bridge transport in the settings panel must be accepted
// and persisted (and aliases normalized), while an unknown kind is refused.
func TestPatchConfigFieldsAcceptsLocalRelayACPTransport(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	patched, err := app.PatchConfigFields(map[string]interface{}{
		"acp_agent_transport": "localrelay",
	})
	if err != nil {
		t.Fatalf("PatchConfigFields(localrelay) error = %v", err)
	}
	if patched.AcpAgentTransport != "localrelay" {
		t.Fatalf("AcpAgentTransport = %q, want localrelay", patched.AcpAgentTransport)
	}

	alias, err := app.PatchConfigFields(map[string]interface{}{
		"acp_agent_transport": "local-relay",
	})
	if err != nil {
		t.Fatalf("PatchConfigFields(alias) error = %v", err)
	}
	if alias.AcpAgentTransport != "localrelay" {
		t.Fatalf("alias AcpAgentTransport = %q, want localrelay", alias.AcpAgentTransport)
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{
		"acp_agent_transport": "carrier-pigeon",
	}); err == nil || !strings.Contains(err.Error(), "localrelay") {
		t.Fatalf("unknown transport error = %v, want a stdio/tcp/localrelay validation error", err)
	}
}
