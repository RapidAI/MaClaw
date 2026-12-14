package acpagent

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The fake agent below refuses session/new until the client authenticates,
// the way the Antigravity ACP server does: it advertises the credential
// methods in the initialize result and answers session/new with an
// authentication error.
//
// requireAuth selects the behaviour: an agent that requires the credential,
// or an agent whose authenticate call fails while its sessions still work.

func runFakeAuthACPAgentProcess(mode string) {
	requireAuth := mode == "auth" || mode == "authleak" || mode == "authloop"
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1024*1024), 8*1024*1024)
	writer := bufio.NewWriter(os.Stdout)
	defer writer.Flush()
	authenticated := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var env map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &env) != nil {
			continue
		}
		var method string
		_ = json.Unmarshal(env["method"], &method)
		id, hasID := env["id"]
		switch method {
		case "initialize":
			writeFakeFrame(writer, id, hasID, map[string]any{
				"protocolVersion":   ProtocolVersion,
				"agentCapabilities": DefaultAgentCapabilities(),
				"agentInfo":         map[string]any{"name": "fake-auth-acp-agent", "version": "1"},
				"authMethods": []map[string]any{
					{"id": "gemini-api-key", "name": "Gemini API key"},
					{"id": "oauth-personal", "name": "Google sign-in"},
				},
			})
		case "authenticate":
			if logPath := strings.TrimSpace(os.Getenv("MACLAW_TEST_ACP_AGENT_LOG")); logPath != "" {
				writeFakeAuthLog(logPath, env["params"])
			}
			switch mode {
			case "auth":
				params := string(env["params"])
				if !strings.Contains(params, "apiKey") {
					writeFakeError(writer, id, hasID, -32602, "missing apiKey")
					continue
				}
				if !strings.Contains(params, "gemini-api-key") {
					writeFakeError(writer, id, hasID, -32602, "unsupported auth method")
					continue
				}
				authenticated = true
				writeFakeFrame(writer, id, hasID, map[string]any{})
			case "authfail":
				// This agent refuses the credential but still serves sessions.
				writeFakeError(writer, id, hasID, -32601, "method not found")
			case "authleak":
				// The error echoes the credential it received, the way a
				// careless agent reports a rejected key.
				var decoded struct {
					APIKey string `json:"apiKey"`
				}
				_ = json.Unmarshal(env["params"], &decoded)
				writeFakeError(writer, id, hasID, -32000, "credential rejected: "+decoded.APIKey)
			case "authloop":
				// The agent accepts the authenticate call but never accepts
				// the session: the client must stop retrying.
				writeFakeFrame(writer, id, hasID, map[string]any{})
			}
		case "session/new":
			if (mode == "authloop" || requireAuth) && !authenticated {
				writeFakeError(writer, id, hasID, -32000, "Authentication required")
				continue
			}
			writeFakeFrame(writer, id, hasID, map[string]any{"sessionId": "fake-auth-session"})
		case "session/prompt":
			writeFakeNotification(writer, "session/update", map[string]any{
				"sessionId": "fake-auth-session",
				"update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": "done by auth agent"},
				},
			})
			writeFakeFrame(writer, id, hasID, map[string]any{"stopReason": StopEndTurn})
		default:
			writeFakeFrame(writer, id, hasID, map[string]any{})
		}
	}
}

// writeFakeAuthLog records what the agent received so the test can inspect
// the authenticate params and the environment of the spawned process.
func writeFakeAuthLog(path string, params json.RawMessage) {
	payload := map[string]any{
		"params":        json.RawMessage(params),
		"geminiApiKey":  os.Getenv("GEMINI_API_KEY"),
		"agentAuthMode": os.Getenv("MACLAW_TEST_ACP_AGENT"),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = file.Write(append(raw, '\n'))
}

func writeFakeError(w *bufio.Writer, id json.RawMessage, hasID bool, code int, message string) {
	if !hasID {
		return
	}
	line, _ := encodeLine(map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(id),
		"error":   map[string]any{"code": code, "message": message},
	})
	_, _ = w.Write(line)
	_ = w.Flush()
}

// An agent that requires a credential must be usable once the operator
// configured the method and the credential.
func TestRunTaskAuthenticatesWhenTheAgentRequiresIt(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	workspace := t.TempDir()
	logPath := filepath.Join(workspace, "auth-log.json")

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	result, err := RunTask(ctx, RunnerConfig{
		Command:     exe,
		Cwd:         workspace,
		Env:         map[string]string{"MACLAW_TEST_ACP_AGENT": "auth", "MACLAW_TEST_ACP_AGENT_LOG": logPath},
		AuthMethod:  "gemini-api-key",
		AuthToken:   "secret-key",
		AutoApprove: true,
	}, "please do the thing")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if result.Text != "done by auth agent" {
		t.Fatalf("text = %q, want %q", result.Text, "done by auth agent")
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read auth log: %v", err)
	}
	if !strings.Contains(string(raw), "gemini-api-key") {
		t.Fatalf("the authenticate call did not carry the method id: %s", raw)
	}
	if !strings.Contains(string(raw), "secret-key") {
		t.Fatalf("the authenticate call did not carry the credential: %s", raw)
	}
}

// Without a configured method the failure must name the methods the agent
// advertised, so the operator knows what to choose.
func TestRunTaskReportsTheAdvertisedAuthMethods(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	workspace := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	_, err = RunTask(ctx, RunnerConfig{
		Command:     exe,
		Cwd:         workspace,
		Env:         map[string]string{"MACLAW_TEST_ACP_AGENT": "auth"},
		AutoApprove: true,
	}, "please do the thing")
	if err == nil {
		t.Fatal("expected an error when the agent is not authenticated")
	}
	message := err.Error()
	if !strings.Contains(message, "requires authentication") {
		t.Fatalf("the error must say the agent needs authentication: %v", err)
	}
	if !strings.Contains(message, "gemini-api-key") || !strings.Contains(message, "oauth-personal") {
		t.Fatalf("the error must list the advertised methods: %v", err)
	}
	if !strings.Contains(message, "set acp_agent_auth_method") {
		t.Fatalf("the error must tell the operator what to configure: %v", err)
	}
	if !strings.Contains(message, "-32000") {
		t.Fatalf("the error must carry the JSON-RPC code: %v", err)
	}
}

// A method the agent does not advertise must be reported as such: the
// operator picked a credential the agent will not accept.
func TestRunTaskReportsAMethodTheAgentDoesNotAdvertise(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	workspace := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	_, err = RunTask(ctx, RunnerConfig{
		Command:     exe,
		Cwd:         workspace,
		Env:         map[string]string{"MACLAW_TEST_ACP_AGENT": "auth"},
		AuthMethod:  "agent-platform",
		AuthToken:   "secret-key",
		AutoApprove: true,
	}, "please do the thing")
	if err == nil {
		t.Fatal("expected an error when the agent is not authenticated")
	}
	if !strings.Contains(err.Error(), "is not one of the advertised methods") {
		t.Fatalf("the error must name the mismatch: %v", err)
	}
}

// A credential the agent refuses must be reported as a failed handshake.
func TestRunTaskReportsAFailedAuthentication(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	workspace := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	_, err = RunTask(ctx, RunnerConfig{
		Command:     exe,
		Cwd:         workspace,
		Env:         map[string]string{"MACLAW_TEST_ACP_AGENT": "auth"},
		AuthMethod:  "gemini-api-key",
		AutoApprove: true,
	}, "please do the thing")
	if err == nil {
		t.Fatal("expected an error when the credential is refused")
	}
	if !strings.Contains(err.Error(), "authentication failed") {
		t.Fatalf("the error must report the failed handshake: %v", err)
	}
}

// The authenticate request must not write into the params map the caller
// owns: the same map is reused for the next turn.
func TestAuthenticateDoesNotMutateTheCallerParams(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	workspace := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	params := map[string]any{"custom": "value"}
	_, err = RunTask(ctx, RunnerConfig{
		Command:     exe,
		Cwd:         workspace,
		Env:         map[string]string{"MACLAW_TEST_ACP_AGENT": "auth"},
		AuthMethod:  "gemini-api-key",
		AuthToken:   "secret-key",
		AuthParams:  params,
		AutoApprove: true,
	}, "please do the thing")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if _, ok := params["methodId"]; ok {
		t.Fatalf("the caller params map was modified: %#v", params)
	}
	if _, ok := params["apiKey"]; ok {
		t.Fatalf("the credential leaked into the caller params map: %#v", params)
	}
}

// An agent whose authenticate call fails but whose sessions work must still
// serve the task: the credential is optional for that agent.
func TestRunTaskSurvivesAFailedAuthentication(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	workspace := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	result, err := RunTask(ctx, RunnerConfig{
		Command:     exe,
		Cwd:         workspace,
		Env:         map[string]string{"MACLAW_TEST_ACP_AGENT": "authfail"},
		AuthMethod:  "gemini-api-key",
		AuthToken:   "secret-key",
		AutoApprove: true,
	}, "please do the thing")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if result.Text != "done by auth agent" {
		t.Fatalf("text = %q, want %q", result.Text, "done by auth agent")
	}
}

// The agent process needs the environment it authenticates from. Without it
// the spawned agent cannot read its own credential.
func TestRunTaskPassesTheAgentEnvironment(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	workspace := t.TempDir()
	logPath := filepath.Join(workspace, "auth-log.json")

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	_, err = RunTask(ctx, RunnerConfig{
		Command:     exe,
		Cwd:         workspace,
		Env:         map[string]string{"MACLAW_TEST_ACP_AGENT": "auth", "MACLAW_TEST_ACP_AGENT_LOG": logPath, "GEMINI_API_KEY": "key-from-env"},
		AuthMethod:  "gemini-api-key",
		AuthToken:   "secret-key",
		AutoApprove: true,
	}, "please do the thing")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read auth log: %v", err)
	}
	if !strings.Contains(string(raw), "key-from-env") {
		t.Fatalf("the spawned agent did not receive the configured environment: %s", raw)
	}
}

// One delegated turn must not authenticate more than maxAuthAttempts times:
// an agent that keeps refusing sessions cannot make the client loop.
func TestRunTaskStopsRetryingAuthentication(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	workspace := t.TempDir()
	logPath := filepath.Join(workspace, "auth-log.json")

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	_, err = RunTask(ctx, RunnerConfig{
		Command:     exe,
		Cwd:         workspace,
		Env:         map[string]string{"MACLAW_TEST_ACP_AGENT": "authloop", "MACLAW_TEST_ACP_AGENT_LOG": logPath},
		AuthMethod:  "gemini-api-key",
		AuthToken:   "secret-key",
		AutoApprove: true,
	}, "please do the thing")
	if err == nil {
		t.Fatal("expected an error when the agent keeps refusing sessions")
	}
	raw, readErr := os.ReadFile(logPath)
	if readErr != nil {
		t.Fatalf("read auth log: %v", readErr)
	}
	attempts := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) != "" {
			attempts++
		}
	}
	if attempts != maxAuthAttempts {
		t.Fatalf("authenticate attempts = %d, want %d", attempts, maxAuthAttempts)
	}
}

// A credential echoed back by the agent must never reach the operator-facing
// error.
func TestRunTaskRedactsCredentialFromAuthenticationFailure(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	workspace := t.TempDir()
	const secret = "secret-auth-key-987654"

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	_, err = RunTask(ctx, RunnerConfig{
		Command:     exe,
		Cwd:         workspace,
		Env:         map[string]string{"MACLAW_TEST_ACP_AGENT": "authleak"},
		AuthMethod:  "gemini-api-key",
		AuthToken:   secret,
		AutoApprove: true,
	}, "please do the thing")
	if err == nil {
		t.Fatal("expected an error when the credential is rejected")
	}
	message := err.Error()
	if strings.Contains(message, secret) {
		t.Fatalf("the error leaked the credential: %v", err)
	}
	if !strings.Contains(message, redactedCredentialPlaceholder) {
		t.Fatalf("the error must mark the redacted credential: %v", err)
	}
}

// A credential echoed back in a prompt error must be redacted too.
func TestRunTaskRedactsCredentialFromPromptFailure(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	workspace := t.TempDir()
	const secret = "desk-token-abc123456"

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	_, err = RunTask(ctx, RunnerConfig{
		Command:     exe,
		Cwd:         workspace,
		Env:         map[string]string{"MACLAW_TEST_ACP_AGENT": "1", "MACLAW_TEST_ACP_AGENT_LEAK": secret},
		Token:       secret,
		AutoApprove: true,
	}, "please do the thing")
	if err == nil {
		t.Fatal("expected a session/prompt error")
	}
	message := err.Error()
	if strings.Contains(message, secret) {
		t.Fatalf("the error leaked the credential: %v", err)
	}
	if !strings.Contains(message, redactedCredentialPlaceholder) {
		t.Fatalf("the error must mark the redacted credential: %v", err)
	}
	if !strings.Contains(message, "session/prompt") {
		t.Fatalf("the error must still name the failing step: %v", err)
	}
}
