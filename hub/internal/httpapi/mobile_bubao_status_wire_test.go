package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/session"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	"github.com/RapidAI/CodeClaw/hub/internal/ws"
)

// 布宝的板面摘要：桌面端 → Hub → 手机端，整条链路。
//
// 别的用例各钉一段：WebSocket 那层把帧交给接收端（用假的接收端），
// 接收端存一份并广播（直接调），手机端点读那份（直接调）。
// 这里钉的是它们**接在一起**：一台机器按桌面端的格式推一帧过来，
// 手机端点读出来的那份，必须就是推过来的那份。
//
// 接在一起才有意义的那个缺口是「格式」：桌面端写的字段名和 Hub 解析的
// 字段名要一样。分开测的时候，两边各自都能过，格式对不上也能过。

// bubaoWireIdentity 让 WebSocket 那层认得这台机器；观众那一半交给真的
// 身份服务 —— 手机端点要按真的令牌认人。
type bubaoWireIdentity struct {
	tenantID string
	userID   string
	real     *auth.IdentityService
}

func (s *bubaoWireIdentity) AuthenticateMachine(ctx context.Context, machineID, rawToken string) (*auth.MachinePrincipal, error) {
	return &auth.MachinePrincipal{TenantID: s.tenantID, UserID: s.userID, MachineID: machineID}, nil
}

func (s *bubaoWireIdentity) AuthenticateViewer(ctx context.Context, rawToken string) (*auth.ViewerPrincipal, error) {
	return s.real.AuthenticateViewer(ctx, rawToken)
}

func (s *bubaoWireIdentity) IssueViewerTokenForUser(ctx context.Context, userID string) (string, error) {
	return s.real.IssueViewerTokenForUser(ctx, userID)
}

// bubaoWireDevices 是机器绑定那侧的占位：这一条链路不碰机器表。
type bubaoWireDevices struct{}

func (d *bubaoWireDevices) BindDesktop(machineID string, ctx *ws.ConnContext) {}

func (d *bubaoWireDevices) UnbindDesktop(ctx context.Context, machineID string, conn *ws.ConnContext) error {
	return nil
}

func (d *bubaoWireDevices) MarkOnline(ctx context.Context, machineID string, hello ws.MachineHelloPayload) error {
	return nil
}

func (d *bubaoWireDevices) Heartbeat(ctx context.Context, machineID string, heartbeat ws.MachineHeartbeatPayload) error {
	return nil
}

func (d *bubaoWireDevices) GetMachineOwner(ctx context.Context, machineID string) (string, string, error) {
	return "", "", nil
}

func (d *bubaoWireDevices) SendToMachine(machineID string, msg any) error { return nil }

func (d *bubaoWireDevices) SetAlias(ctx context.Context, machineID string, alias string) {}

func (d *bubaoWireDevices) CheckAliasConflict(machineID, userID, alias string) bool { return false }

// bubaoWireSessions 是会话那侧的占位：这一条链路不产生会话。
type bubaoWireSessions struct{}

func (s *bubaoWireSessions) OnSessionCreated(ctx context.Context, machineID, userID, sessionID string, payload map[string]any) error {
	return nil
}

func (s *bubaoWireSessions) OnSessionSummary(ctx context.Context, machineID, userID, sessionID string, summary session.SessionSummary) error {
	return nil
}

func (s *bubaoWireSessions) OnSessionPreviewDelta(ctx context.Context, machineID, userID, sessionID string, delta session.SessionPreviewDelta) error {
	return nil
}

func (s *bubaoWireSessions) OnSessionImportantEvent(ctx context.Context, machineID, userID, sessionID string, event session.ImportantEvent) error {
	return nil
}

func (s *bubaoWireSessions) OnSessionClosed(ctx context.Context, machineID, userID, sessionID string, payload map[string]any) error {
	return nil
}

func (s *bubaoWireSessions) OnSessionImage(ctx context.Context, machineID, userID, sessionID string, img session.SessionImage) {
}

func (s *bubaoWireSessions) RecordUserTokenUsageSnapshot(ctx context.Context, tenantID, sourceID, userID string, usage store.UserTokenUsage, observedAt time.Time) error {
	return nil
}

func (s *bubaoWireSessions) RecordHeartbeat(ctx context.Context, tenantID, machineID, userID string, at time.Time) error {
	return nil
}

func (s *bubaoWireSessions) MarkMachineOffline(ctx context.Context, machineID string) error { return nil }

func (s *bubaoWireSessions) GetSnapshot(userID, machineID, sessionID string) (*session.SessionCacheEntry, bool) {
	return nil, false
}

func (s *bubaoWireSessions) GetSnapshotForTenant(tenantID, userID, machineID, sessionID string) (*session.SessionCacheEntry, bool) {
	return nil, false
}

func (s *bubaoWireSessions) ListByMachine(ctx context.Context, userID, machineID string) ([]*session.SessionCacheEntry, error) {
	return nil, nil
}

// bubaoWireMachineConn 连上一台机器，通到 Hub 的 WebSocket 上。
func bubaoWireMachineConn(t *testing.T, gateway *ws.Gateway) *websocket.Conn {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(gateway.HandleWS))
	t.Cleanup(server.Close)

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial machine: %v", err)
	}
	t.Cleanup(func() { conn.Close() })

	if err := conn.WriteJSON(map[string]any{
		"type": "auth.machine", "payload": map[string]any{"machine_id": "gui-wire", "machine_token": "token"},
	}); err != nil {
		t.Fatalf("write auth.machine: %v", err)
	}
	var response map[string]any
	if err := conn.ReadJSON(&response); err != nil {
		t.Fatalf("read auth response: %v", err)
	}
	if response["type"] == "error" {
		t.Fatalf("auth rejected: %#v", response)
	}
	return conn
}

// 桌面端推一帧过来，手机端点读出来的那份必须就是推过来的那份：
// 件数、每件的名字与阶段、云端那对会话键，都得原样到达。
func TestMachineBubaoStatusFrameReachesThePhoneEndpoint(t *testing.T) {
	resetMobileBubaoStatuses(t)

	identity, _, _ := newHTTPAPITestServices(t)
	token, _ := issueViewerToken(t, identity, "bubao-wire@example.com")
	principal, err := identity.AuthenticateViewer(context.Background(), token)
	if err != nil {
		t.Fatalf("AuthenticateViewer: %v", err)
	}

	// 手机的实时通道：推的那一份也要到。
	mobileRealtimeClients.Lock()
	previous := mobileRealtimeClients.clients
	mobileRealtimeClients.clients = make(map[string]map[*mobileRealtimeClient]struct{})
	mobileRealtimeClients.Unlock()
	t.Cleanup(func() {
		mobileRealtimeClients.Lock()
		mobileRealtimeClients.clients = previous
		mobileRealtimeClients.Unlock()
	})
	sink := &mobileRealtimeFakeWriter{}
	_, cleanup := mobileRealtimeRegister(principal.TenantID, principal.UserID, sink)
	defer cleanup()

	gateway := ws.NewGateway(
		&bubaoWireIdentity{tenantID: principal.TenantID, userID: principal.UserID, real: identity},
		&bubaoWireDevices{},
		&bubaoWireSessions{},
	)
	gateway.SetBubaoStatusPublisher(NewMobileBubaoStatusPublisher())
	conn := bubaoWireMachineConn(t, gateway)

	// 桌面端推的那份就是这个格式（guiapp/bubao_mobile_status.go 的
	// BubaoMobileStatus / BubaoMobileTask）：字段名必须一模一样。
	payload := json.RawMessage(`{
		"running": 2,
		"waiting": 1,
		"settled": 3,
		"updated_at": "2026-12-09T08:30:00Z",
		"tasks": [
			{"key": "D:/tasks/a", "name": "写周报", "bucket": "running", "status": "running", "stage": "写稿", "location": "local", "updated_at": "2026-12-09T08:29:00Z"},
			{"key": "cloud-agent/inst-1/task-7", "name": "云端那件", "bucket": "running", "status": "running", "location": "cloud", "cloud_instance": "inst-1", "cloud_task": "task-7"},
			{"key": "D:/tasks/b", "name": "等人确认", "bucket": "waiting", "status": "needs_confirmation"}
		]
	}`)
	if err := conn.WriteJSON(map[string]any{
		"type": "machine.bubao_status", "request_id": "bubao-wire-1", "payload": payload,
	}); err != nil {
		t.Fatalf("write machine.bubao_status: %v", err)
	}
	var ack map[string]any
	if err := conn.ReadJSON(&ack); err != nil {
		t.Fatalf("read ack: %v", err)
	}
	if ack["type"] != "ack" || ack["request_id"] != "bubao-wire-1" {
		t.Fatalf("ack = %#v, want the ack for the pushed board", ack)
	}

	// 手机端点读回来的那份。
	body := mobileBubaoReadStatus(t, identity, token)
	if body["available"] != true {
		t.Fatalf("body = %#v, want the pushed board to be available", body)
	}
	if body["running"] != float64(2) || body["waiting"] != float64(1) || body["settled"] != float64(3) {
		t.Fatalf("body = %#v, want the pushed counts", body)
	}
	tasks, ok := body["tasks"].([]any)
	if !ok || len(tasks) != 3 {
		t.Fatalf("tasks = %#v, want the three pushed rows", body["tasks"])
	}
	first, _ := tasks[0].(map[string]any)
	if first["stage"] != "写稿" || first["name"] != "写周报" || first["location"] != "local" {
		t.Fatalf("first row = %#v, want the pushed stage, name and location", first)
	}
	second, _ := tasks[1].(map[string]any)
	if second["cloud_instance"] != "inst-1" || second["cloud_task"] != "task-7" {
		t.Fatalf("second row = %#v, want the pushed cloud session keys", second)
	}

	// 推的那一份也要到手机：帧和拉的那一份是同一份。
	if len(sink.messages) != 1 {
		t.Fatalf("realtime frames = %d, want one", len(sink.messages))
	}
	frame := sink.messages[0]
	if frame["type"] != "bubao_status" {
		t.Fatalf("frame = %#v, want a bubao_status frame", frame)
	}
	pushed, ok := frame["task"].(map[string]any)
	if !ok {
		t.Fatalf("frame task = %#v, want the snapshot", frame["task"])
	}
	if mobileBubaoCountOf(pushed["running"]) != 2 || mobileBubaoCountOf(pushed["waiting"]) != 1 {
		t.Fatalf("frame task = %#v, want the pushed counts", pushed)
	}
}
