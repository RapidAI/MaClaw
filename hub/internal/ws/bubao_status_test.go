package ws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

// 布宝的板面摘要从桌面端推过来：WebSocket 这层只管把它交给接收端。

type fakeBubaoStatusPublisher struct {
	calls     int
	tenantID  string
	userID    string
	machineID string
	payload   json.RawMessage
	err       error
}

func (f *fakeBubaoStatusPublisher) PublishBubaoStatus(ctx context.Context, tenantID, userID, machineID string, payload json.RawMessage) error {
	f.calls++
	f.tenantID = tenantID
	f.userID = userID
	f.machineID = machineID
	f.payload = payload
	return f.err
}

// bubaoStatusMachineConn 连上一台机器，通到 Hub 的 WebSocket 上。
func bubaoStatusMachineConn(t *testing.T, gateway *Gateway) *websocket.Conn {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(gateway.HandleWS))
	t.Cleanup(server.Close)

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial machine: %v", err)
	}
	t.Cleanup(func() { conn.Close() })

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
	return conn
}

func TestMachineBubaoStatusReachesThePublisher(t *testing.T) {
	gateway := NewGateway(&testIdentityService{}, &testDeviceBinder{}, &testSessionService{})
	publisher := &fakeBubaoStatusPublisher{}
	gateway.SetBubaoStatusPublisher(publisher)
	conn := bubaoStatusMachineConn(t, gateway)

	payload, err := json.Marshal(map[string]any{
		"running": 2,
		"waiting": 1,
		"settled": 0,
		"tasks": []map[string]any{
			{"key": "D:/tasks/a", "name": "写周报", "bucket": "running", "status": "running"},
		},
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if err := conn.WriteJSON(map[string]any{
		"type": "machine.bubao_status", "request_id": "bubao-1", "payload": json.RawMessage(payload),
	}); err != nil {
		t.Fatalf("write machine.bubao_status: %v", err)
	}

	var response map[string]any
	if err := conn.ReadJSON(&response); err != nil {
		t.Fatalf("read ack: %v", err)
	}
	if response["type"] != "ack" || response["request_id"] != "bubao-1" {
		t.Fatalf("response = %#v, want the ack", response)
	}
	if publisher.calls != 1 {
		t.Fatalf("publisher calls = %d, want one", publisher.calls)
	}
	if publisher.machineID != "gui-a" {
		t.Fatalf("machine id = %q, want gui-a", publisher.machineID)
	}
	if publisher.userID != "user-1" {
		t.Fatalf("user id = %q, want the machine owner", publisher.userID)
	}
	var got map[string]any
	if err := json.Unmarshal(publisher.payload, &got); err != nil {
		t.Fatalf("decode published payload: %v", err)
	}
	if got["running"] != float64(2) {
		t.Fatalf("payload = %#v, want the board counts", got)
	}
}

func TestMachineBubaoStatusWithoutPublisherStillAnswers(t *testing.T) {
	gateway := NewGateway(&testIdentityService{}, &testDeviceBinder{}, &testSessionService{})
	conn := bubaoStatusMachineConn(t, gateway)

	if err := conn.WriteJSON(map[string]any{
		"type": "machine.bubao_status", "request_id": "bubao-2",
		"payload": map[string]any{"running": 0},
	}); err != nil {
		t.Fatalf("write machine.bubao_status: %v", err)
	}
	var response map[string]any
	if err := conn.ReadJSON(&response); err != nil {
		t.Fatalf("read ack: %v", err)
	}
	if response["type"] != "ack" {
		t.Fatalf("response = %#v, want the ack even without a publisher", response)
	}
}
