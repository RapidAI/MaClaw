package agentservice

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/acpagent"
)

func acpToolBoolPtr(v bool) *bool { return &v }

func writeACPToolLine(w *bufio.Writer, v any) {
	raw, _ := json.Marshal(v)
	raw = append(raw, '\n')
	_, _ = w.Write(raw)
	_ = w.Flush()
}

func TestExecuteACPAgentLocalRelayUsesBridge(t *testing.T) {
	hosts := make(chan net.Conn, 1)
	cwds := make(chan string, 1)
	go func() {
		host := <-hosts
		defer host.Close()
		scanner := bufio.NewScanner(host)
		scanner.Buffer(make([]byte, 1024*1024), 8*1024*1024)
		writer := bufio.NewWriter(host)
		for scanner.Scan() {
			line := scanner.Bytes()
			var msg map[string]json.RawMessage
			if json.Unmarshal(line, &msg) != nil {
				continue
			}
			var method string
			_ = json.Unmarshal(msg["method"], &method)
			id, hasID := msg["id"]
			if !hasID || method == "" {
				continue
			}
			switch method {
			case "initialize":
				writeACPToolLine(writer, map[string]any{
					"jsonrpc": "2.0", "id": json.RawMessage(id),
					"result": map[string]any{"protocolVersion": acpagent.ProtocolVersion, "agentCapabilities": map[string]any{}},
				})
			case "session/new":
				var params struct {
					Cwd string `json:"cwd"`
				}
				_ = json.Unmarshal(msg["params"], &params)
				cwds <- params.Cwd
				writeACPToolLine(writer, map[string]any{
					"jsonrpc": "2.0", "id": json.RawMessage(id),
					"result": map[string]any{"sessionId": "sess-1"},
				})
			case "session/prompt":
				writeACPToolLine(writer, map[string]any{
					"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{
						"sessionId": "sess-1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "relay result"},
						},
					},
				})
				writeACPToolLine(writer, map[string]any{
					"jsonrpc": "2.0", "id": json.RawMessage(id),
					"result": map[string]any{"stopReason": acpagent.StopEndTurn},
				})
			default:
				writeACPToolLine(writer, map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": map[string]any{}})
			}
		}
	}()

	var gotReq ACPBridgeRequest
	cb := &coreAgentCallbacks{
		ctx:       context.Background(),
		workspace: "/cloud/workspace",
		runID:     "run-1",
		appCfg: corelib.AppConfig{
			AcpClientEnabled:  acpToolBoolPtr(true),
			AcpAgentTransport: "localrelay",
		},
		instance:        Instance{ID: "inst-bot", Metadata: map[string]string{"hub_tenant_id": "t1", "hub_user_id": "u1"}},
		messageMetadata: map[string]string{"bot_sender_machine": "m1"},
		acpBridge: func(ctx context.Context, req ACPBridgeRequest) (net.Conn, error) {
			gotReq = req
			host, agent := net.Pipe()
			hosts <- host
			return agent, nil
		},
	}
	out := cb.executeACPAgent(map[string]interface{}{
		"task":        "do the work",
		"working_dir": "/Users/person/project",
	})
	if !strings.Contains(out, "relay result") {
		t.Fatalf("result = %q, want the relay agent text", out)
	}
	wantReq := ACPBridgeRequest{TenantID: "t1", UserID: "u1", InstanceID: "inst-bot", RunID: "run-1", Machine: "m1"}
	if gotReq != wantReq {
		t.Fatalf("bridge request = %+v, want %+v", gotReq, wantReq)
	}
	if cwd := <-cwds; cwd != "/Users/person/project" {
		t.Fatalf("session/new cwd = %q, want the caller's local directory", cwd)
	}
}

func TestExecuteACPAgentLocalRelayForcesAutoApproveOffAndPassesTarget(t *testing.T) {
	hosts := make(chan net.Conn, 1)
	permResponses := make(chan string, 1)
	go func() {
		host := <-hosts
		defer host.Close()
		scanner := bufio.NewScanner(host)
		scanner.Buffer(make([]byte, 1024*1024), 8*1024*1024)
		writer := bufio.NewWriter(host)
		for scanner.Scan() {
			line := scanner.Bytes()
			var msg map[string]json.RawMessage
			if json.Unmarshal(line, &msg) != nil {
				continue
			}
			var method string
			_ = json.Unmarshal(msg["method"], &method)
			id, hasID := msg["id"]
			if !hasID {
				continue
			}
			if method == "" {
				// Response to a reverse request we sent.
				permResponses <- string(line)
				continue
			}
			switch method {
			case "initialize":
				writeACPToolLine(writer, map[string]any{
					"jsonrpc": "2.0", "id": json.RawMessage(id),
					"result": map[string]any{"protocolVersion": acpagent.ProtocolVersion, "agentCapabilities": map[string]any{}},
				})
			case "session/new":
				writeACPToolLine(writer, map[string]any{
					"jsonrpc": "2.0", "id": json.RawMessage(id),
					"result": map[string]any{"sessionId": "sess-1"},
				})
			case "session/prompt":
				// Ask the client for permission before finishing the turn.
				writeACPToolLine(writer, map[string]any{
					"jsonrpc": "2.0", "id": 100, "method": "session/request_permission",
					"params": map[string]any{
						"sessionId":  "sess-1",
						"toolCallId": "call-1",
						"toolName":   "bash",
						"options": []map[string]any{
							{"optionId": "opt-allow", "name": "Allow", "kind": "allow_once"},
							{"optionId": "opt-reject", "name": "Reject", "kind": "reject_once"},
						},
					},
				})
				// Wait for the client's answer to the reverse request before
				// finishing the prompt: closing the session earlier would race
				// the response write.
				for scanner.Scan() {
					answer := append([]byte(nil), scanner.Bytes()...)
					var m map[string]json.RawMessage
					if json.Unmarshal(answer, &m) != nil {
						continue
					}
					if _, hasMethod := m["method"]; hasMethod {
						continue
					}
					if rawID, ok := m["id"]; ok && strings.TrimSpace(string(rawID)) == "100" {
						permResponses <- string(answer)
						break
					}
				}
				writeACPToolLine(writer, map[string]any{
					"jsonrpc": "2.0", "id": json.RawMessage(id),
					"result": map[string]any{"stopReason": acpagent.StopEndTurn},
				})
			default:
				writeACPToolLine(writer, map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "result": map[string]any{}})
			}
		}
	}()

	var gotReq ACPBridgeRequest
	cb := &coreAgentCallbacks{
		ctx:       context.Background(),
		workspace: "/cloud/workspace",
		runID:     "run-2",
		appCfg: corelib.AppConfig{
			AcpClientEnabled:    acpToolBoolPtr(true),
			AcpAgentTransport:   "localrelay",
			AcpAgentAutoApprove: acpToolBoolPtr(true),
		},
		instance:        Instance{ID: "inst-bot", Metadata: map[string]string{"hub_tenant_id": "t1", "hub_user_id": "u1"}},
		messageMetadata: map[string]string{"bot_sender_machine": "m1"},
		acpBridge: func(ctx context.Context, req ACPBridgeRequest) (net.Conn, error) {
			gotReq = req
			host, agent := net.Pipe()
			hosts <- host
			return agent, nil
		},
	}
	out := cb.executeACPAgent(map[string]interface{}{
		"task":   "do the work",
		"target": "antigravity",
	})
	if strings.Contains(out, "调用失败") {
		t.Fatalf("executeACPAgent failed: %s", out)
	}
	if gotReq.Target != "antigravity" {
		t.Fatalf("bridge request target = %q, want antigravity", gotReq.Target)
	}
	select {
	case resp := <-permResponses:
		// localrelay forces AutoApprove=false: the cloud runner must not
		// answer the permission request with allow, regardless of config.
		if strings.Contains(resp, "opt-allow") || strings.Contains(resp, "\"selected\"") {
			t.Fatalf("cloud runner auto-approved a permission request: %s", resp)
		}
		if !strings.Contains(resp, "cancelled") {
			t.Fatalf("permission response = %s, want cancelled/denied", resp)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the agent's permission request was not answered")
	}
}

func TestExecuteACPAgentLocalRelayWithoutBridgeRefuses(t *testing.T) {
	cb := &coreAgentCallbacks{
		ctx:       context.Background(),
		workspace: "/cloud/workspace",
		appCfg: corelib.AppConfig{
			AcpClientEnabled:  acpToolBoolPtr(true),
			AcpAgentTransport: "localrelay",
		},
		instance: Instance{ID: "inst-bot", Metadata: map[string]string{"hub_tenant_id": "t1", "hub_user_id": "u1"}},
	}
	out := cb.executeACPAgent(map[string]interface{}{"task": "do the work"})
	if !strings.Contains(out, "本地桥不可用") {
		t.Fatalf("result = %q, want the local bridge refusal", out)
	}
}

func TestExecuteACPAgentTargetOnlySupportedOnLocalRelay(t *testing.T) {
	cb := &coreAgentCallbacks{
		ctx:       context.Background(),
		workspace: "/cloud/workspace",
		appCfg: corelib.AppConfig{
			AcpClientEnabled:  acpToolBoolPtr(true),
			AcpAgentTransport: "stdio",
			AcpAgentCommand:   "gemini",
		},
		instance: Instance{ID: "inst-bot"},
	}
	out := cb.executeACPAgent(map[string]interface{}{"task": "do the work", "target": "antigravity"})
	if !strings.Contains(out, "localrelay") || !strings.Contains(out, "antigravity") {
		t.Fatalf("non-localrelay target result = %q, want a clear localrelay-only refusal", out)
	}
}

func TestACPAgentEnabledAndDisabledReason(t *testing.T) {
	disabled := &coreAgentCallbacks{appCfg: corelib.AppConfig{}}
	if disabled.acpAgentEnabled() {
		t.Fatal("ACPAgent must be disabled by default")
	}
	if reason := disabled.acpAgentDisabledReason(); !strings.Contains(reason, "acp_client_enabled") {
		t.Fatalf("disabled reason = %q, want the config switch", reason)
	}

	enabled := &coreAgentCallbacks{appCfg: corelib.AppConfig{
		AcpClientEnabled:  acpToolBoolPtr(true),
		AcpAgentTransport: "localrelay",
	}}
	if !enabled.acpAgentEnabled() {
		t.Fatal("ACPAgent must be enabled with acp_client_enabled + localrelay")
	}
	if note := enabled.acpAgentPromptNote(); !strings.Contains(note, "acp_agent") || !strings.Contains(note, "acp_targets") {
		t.Fatalf("enabled localrelay prompt note = %q", note)
	}
	if note := disabled.acpAgentPromptNote(); !strings.Contains(note, "acp_client_enabled") {
		t.Fatalf("disabled prompt note = %q", note)
	}
}

func TestSetACPClientConfigEnablesLocalRelayThroughUserConfig(t *testing.T) {
	ctx := context.Background()
	dataRoot := t.TempDir()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataRoot: dataRoot, TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatal(err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}

	raw, err := svc.GetRawUserConfig(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if raw.AppConfig.IsAcpClientEnabled() {
		t.Fatal("ACP client must be off before the switch is turned on")
	}
	if _, err := svc.SetACPClientConfig(ctx, p, true, ""); err != nil {
		t.Fatalf("SetACPClientConfig: %v", err)
	}
	updated, err := svc.GetRawUserConfig(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.AppConfig.IsAcpClientEnabled() || updated.AppConfig.AcpAgentTransportKind() != "localrelay" {
		t.Fatalf("saved config = enabled %v transport %q, want true/localrelay", updated.AppConfig.IsAcpClientEnabled(), updated.AppConfig.AcpAgentTransportKind())
	}
	cb := &coreAgentCallbacks{appCfg: updated.AppConfig}
	if !cb.acpAgentEnabled() {
		t.Fatal("acpAgentEnabled() must be true after enabling the user config")
	}

	// The regular save path also writes the per-user config file.
	filePath := svc.userConfigPath(p.TenantID, p.UserID)
	disk, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read user config file %s: %v", filePath, err)
	}
	var onDisk UserConfig
	if err := json.Unmarshal(disk, &onDisk); err != nil {
		t.Fatalf("decode user config file: %v", err)
	}
	if !onDisk.AppConfig.IsAcpClientEnabled() || onDisk.AppConfig.AcpAgentTransportKind() != "localrelay" {
		t.Fatalf("on-disk config = %+v, want acp_client_enabled+localrelay", onDisk.AppConfig)
	}

	// Turning it back off is the rollback switch.
	if _, err := svc.SetACPClientConfig(ctx, p, false, ""); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	rolled, err := svc.GetRawUserConfig(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if rolled.AppConfig.IsAcpClientEnabled() {
		t.Fatal("ACP client still enabled after rollback")
	}
}
