package ws

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/versioncheck"
	"github.com/RapidAI/CodeClaw/hub/internal/buildinfo"
	"github.com/gorilla/websocket"
)

// TestMachineHelloAckCarriesHubVersion exercises the exact wire path the GUI's
// legacy-hub detection depends on: auth.machine, then machine.hello with a
// request id, and the ack must echo that id AND embed hub_version. If this
// ever regressess, release GUIs can no longer distinguish pre-versioning hubs
// from new ones.
func TestMachineHelloAckCarriesHubVersion(t *testing.T) {
	buildinfo.Set("12758", "abc123", "2026-01-02T03:04:05Z")
	t.Cleanup(func() { buildinfo.Set("", "", "") })

	gateway := NewGateway(&testIdentityService{}, &testDeviceBinder{}, &testSessionService{})
	server := httptest.NewServer(http.HandlerFunc(gateway.HandleWS))
	defer server.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial machine: %v", err)
	}
	defer conn.Close()

	write := func(msg map[string]any) {
		t.Helper()
		if err := conn.WriteJSON(msg); err != nil {
			t.Fatalf("write %v: %v", msg["type"], err)
		}
	}
	read := func() map[string]any {
		t.Helper()
		var response map[string]any
		if err := conn.ReadJSON(&response); err != nil {
			t.Fatalf("read response: %v", err)
		}
		return response
	}

	write(map[string]any{
		"type": "auth.machine", "payload": map[string]any{"machine_id": "gui-a", "machine_token": "token"},
	})
	if resp := read(); resp["type"] == "error" {
		t.Fatalf("auth rejected: %#v", resp)
	}

	write(map[string]any{
		"type": "machine.hello", "request_id": "hello-wire-1",
		"payload": map[string]any{"name": "GUI", "platform": "windows", "app_version": "8.5.1.12800"},
	})
	ack := read()
	if ack["type"] != "ack" {
		t.Fatalf("hello response type = %v, want ack: %#v", ack["type"], ack)
	}
	if ack["request_id"] != "hello-wire-1" {
		t.Fatalf("ack did not echo request id: %#v", ack)
	}
	payload, _ := ack["payload"].(map[string]any)
	rawVersion, ok := payload["hub_version"].(map[string]any)
	if !ok {
		t.Fatalf("hello ack missing hub_version: %#v", payload)
	}
	if rawVersion["component"] != versioncheck.ComponentHub {
		t.Fatalf("hub_version component = %v", rawVersion["component"])
	}
	if rawVersion["version"] != "12758" {
		t.Fatalf("hub_version version = %v, want 12758", rawVersion["version"])
	}
	if pv, _ := rawVersion["protocol_version"].(float64); int(pv) != versioncheck.ProtocolVersion {
		t.Fatalf("hub_version protocol = %v, want %d", rawVersion["protocol_version"], versioncheck.ProtocolVersion)
	}

	// The heartbeat ack follows the same contract, so a client that missed the
	// hello ack still learns the server version within one interval.
	heartbeatPayload, _ := json.Marshal(map[string]any{"active_sessions": 0})
	write(map[string]any{"type": "machine.heartbeat", "request_id": "hb-wire-1", "payload": json.RawMessage(heartbeatPayload)})
	hbAck := read()
	if hbAck["type"] != "ack" || hbAck["request_id"] != "hb-wire-1" {
		t.Fatalf("heartbeat ack malformed: %#v", hbAck)
	}
	hbPayload, _ := hbAck["payload"].(map[string]any)
	if _, ok := hbPayload["hub_version"].(map[string]any); !ok {
		t.Fatalf("heartbeat ack missing hub_version: %#v", hbPayload)
	}
}
