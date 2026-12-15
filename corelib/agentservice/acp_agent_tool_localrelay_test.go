package agentservice

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"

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
