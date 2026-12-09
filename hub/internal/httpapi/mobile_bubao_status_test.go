package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

// 布宝的板面摘要：桌面端推过来，Hub 存一份，手机读同一份。
// 别的账号读不到这一份 —— 这是别人的桌面。

func resetMobileBubaoStatuses(t *testing.T) {
	t.Helper()
	mobileBubaoStatuses.Lock()
	previous := mobileBubaoStatuses.items
	mobileBubaoStatuses.items = make(map[string]mobileBubaoStatus)
	mobileBubaoStatuses.Unlock()
	t.Cleanup(func() {
		mobileBubaoStatuses.Lock()
		mobileBubaoStatuses.items = previous
		mobileBubaoStatuses.Unlock()
	})
}

// mobileBubaoCountOf 读一个数字：帧里是 Go 的 int，拉回来的那份是 JSON 的
// float64，两边都要能读。
func mobileBubaoCountOf(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case float64:
		return int(typed)
	default:
		return -1
	}
}

// mobileBubaoReadStatus 读一次手机端那份摘要。
func mobileBubaoReadStatus(t *testing.T, identity *auth.IdentityService, token string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/mobile/bubao/status", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	MobileBubaoStatusHandler(identity).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return body
}

func TestMobileBubaoStatusPublishAndRead(t *testing.T) {
	resetMobileBubaoStatuses(t)
	identity, _, _ := newHTTPAPITestServices(t)
	token, _ := issueViewerToken(t, identity, "bubao-owner@example.com")
	principal, err := identity.AuthenticateViewer(context.Background(), token)
	if err != nil {
		t.Fatalf("AuthenticateViewer: %v", err)
	}
	ownerID := mobilePrincipalOwnerID(principal)

	payload := json.RawMessage(`{
		"running": 3,
		"waiting": 1,
		"settled": 2,
		"updated_at": "2026-12-09T08:30:00Z",
		"tasks": [
			{"key": "D:/tasks/a", "name": "写周报", "bucket": "running", "status": "running", "stage": "写稿"},
			{"key": "cloud-agent/inst-1/task-7", "name": "云端那件", "bucket": "running", "status": "running", "cloud_instance": "inst-1", "cloud_task": "task-7"},
			{"key": "D:/tasks/b", "name": "等人确认", "bucket": "waiting", "status": "needs_confirmation"}
		]
	}`)
	publisher := NewMobileBubaoStatusPublisher()
	if err := publisher.PublishBubaoStatus(context.Background(), principal.TenantID, ownerID, "machine-1", payload); err != nil {
		t.Fatalf("PublishBubaoStatus: %v", err)
	}

	body := mobileBubaoReadStatus(t, identity, token)
	if body["available"] != true {
		t.Fatalf("body = %#v, want the snapshot to be available", body)
	}
	if body["running"] != float64(3) || body["waiting"] != float64(1) || body["settled"] != float64(2) {
		t.Fatalf("body = %#v, want the board counts", body)
	}
	tasks, ok := body["tasks"].([]any)
	if !ok || len(tasks) != 3 {
		t.Fatalf("tasks = %#v, want three rows", body["tasks"])
	}
	first, _ := tasks[0].(map[string]any)
	if first["stage"] != "写稿" || first["name"] != "写周报" {
		t.Fatalf("first task = %#v, want the stage and the name", first)
	}
}

func TestMobileBubaoStatusIsNotSharedWithAnotherOwner(t *testing.T) {
	resetMobileBubaoStatuses(t)
	identity, _, _ := newHTTPAPITestServices(t)
	ownerToken, _ := issueViewerToken(t, identity, "bubao-a@example.com")
	otherToken, _ := issueViewerToken(t, identity, "bubao-b@example.com")
	ownerPrincipal, err := identity.AuthenticateViewer(context.Background(), ownerToken)
	if err != nil {
		t.Fatalf("AuthenticateViewer: %v", err)
	}

	publisher := NewMobileBubaoStatusPublisher()
	payload := json.RawMessage(`{"running": 1, "waiting": 0, "settled": 0, "tasks": []}`)
	if err := publisher.PublishBubaoStatus(context.Background(), ownerPrincipal.TenantID, mobilePrincipalOwnerID(ownerPrincipal), "machine-1", payload); err != nil {
		t.Fatalf("PublishBubaoStatus: %v", err)
	}

	body := mobileBubaoReadStatus(t, identity, otherToken)
	if body["available"] != false {
		t.Fatalf("body = %#v, want another owner's desktop to stay private", body)
	}
	if body["running"] != float64(0) {
		t.Fatalf("body = %#v, want no counts from another owner", body)
	}
}

func TestMobileBubaoStatusBroadcastsToTheOwnerOnly(t *testing.T) {
	resetMobileBubaoStatuses(t)

	mobileRealtimeClients.Lock()
	previous := mobileRealtimeClients.clients
	mobileRealtimeClients.clients = make(map[string]map[*mobileRealtimeClient]struct{})
	mobileRealtimeClients.Unlock()
	t.Cleanup(func() {
		mobileRealtimeClients.Lock()
		mobileRealtimeClients.clients = previous
		mobileRealtimeClients.Unlock()
	})

	ownerSink := &mobileRealtimeFakeWriter{}
	_, ownerCleanup := mobileRealtimeRegister("tenant-1", "owner-1", ownerSink)
	defer ownerCleanup()
	otherSink := &mobileRealtimeFakeWriter{}
	_, otherCleanup := mobileRealtimeRegister("tenant-1", "owner-2", otherSink)
	defer otherCleanup()

	publisher := NewMobileBubaoStatusPublisher()
	payload := json.RawMessage(`{"running": 2, "waiting": 1, "settled": 0, "tasks": [{"key": "D:/a", "name": "一件活", "bucket": "running", "status": "running"}]}`)
	if err := publisher.PublishBubaoStatus(context.Background(), "tenant-1", "owner-1", "machine-1", payload); err != nil {
		t.Fatalf("PublishBubaoStatus: %v", err)
	}

	if len(ownerSink.messages) != 1 {
		t.Fatalf("owner frames = %d, want one", len(ownerSink.messages))
	}
	if len(otherSink.messages) != 0 {
		t.Fatalf("other frames = %d, want none", len(otherSink.messages))
	}
	frame := ownerSink.messages[0]
	if frame["type"] != "bubao_status" {
		t.Fatalf("frame = %#v, want a bubao_status frame", frame)
	}
	task, ok := frame["task"].(map[string]any)
	if !ok {
		t.Fatalf("frame task = %#v, want the snapshot", frame["task"])
	}
	if mobileBubaoCountOf(task["running"]) != 2 || mobileBubaoCountOf(task["waiting"]) != 1 {
		t.Fatalf("frame task = %#v, want the board counts", task)
	}
}

// 键和云端会话键也要收口：它们是存下来的东西，手机上不显示也该有上限。
func TestMobileBubaoStatusClipsTheKeyAndTheCloudRefs(t *testing.T) {
	resetMobileBubaoStatuses(t)
	publisher := NewMobileBubaoStatusPublisher()

	longKey := strings.Repeat("k", mobileBubaoStatusMaxKeyRunes+50)
	longRef := strings.Repeat("i", mobileBubaoStatusMaxRefRunes+50)
	raw, err := json.Marshal(map[string]any{
		"running": 1, "waiting": 0, "settled": 0,
		"tasks": []map[string]any{
			{
				"key": longKey, "name": "一件", "bucket": "running", "status": "running",
				"cloud_instance": longRef, "cloud_task": longRef,
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := publisher.PublishBubaoStatus(context.Background(), "tenant-1", "owner-1", "machine-1", raw); err != nil {
		t.Fatalf("PublishBubaoStatus: %v", err)
	}
	snapshot, ok := mobileBubaoStatusFor("tenant-1", "owner-1")
	if !ok || len(snapshot.Tasks) != 1 {
		t.Fatalf("snapshot = %#v, want one row", snapshot)
	}
	row := snapshot.Tasks[0]
	if len([]rune(row.Key)) != mobileBubaoStatusMaxKeyRunes {
		t.Fatalf("key runes = %d, want %d", len([]rune(row.Key)), mobileBubaoStatusMaxKeyRunes)
	}
	if len([]rune(row.CloudInstance)) != mobileBubaoStatusMaxRefRunes ||
		len([]rune(row.CloudTask)) != mobileBubaoStatusMaxRefRunes {
		t.Fatalf("cloud refs = %d/%d, want %d", len([]rune(row.CloudInstance)), len([]rune(row.CloudTask)), mobileBubaoStatusMaxRefRunes)
	}
}

func TestMobileBubaoStatusRejectsABrokenPayload(t *testing.T) {
	resetMobileBubaoStatuses(t)
	publisher := NewMobileBubaoStatusPublisher()
	if err := publisher.PublishBubaoStatus(context.Background(), "tenant-1", "owner-1", "machine-1", json.RawMessage("not json")); err == nil {
		t.Fatal("a broken payload must be refused")
	}
	if _, ok := mobileBubaoStatusFor("tenant-1", "owner-1"); ok {
		t.Fatal("a broken payload must not be stored")
	}
}

func TestMobileBubaoStatusDropsUnknownBucketsAndCapsTheList(t *testing.T) {
	resetMobileBubaoStatuses(t)
	publisher := NewMobileBubaoStatusPublisher()

	tasks := make([]map[string]any, 0, mobileBubaoStatusMaxTasks+10)
	for i := 0; i < mobileBubaoStatusMaxTasks+10; i++ {
		tasks = append(tasks, map[string]any{"key": "D:/t", "name": "一件", "bucket": "running", "status": "running"})
	}
	tasks = append(tasks, map[string]any{"key": "D:/x", "name": "段名不对", "bucket": "whatever", "status": "running"})
	raw, err := json.Marshal(map[string]any{"running": 1, "waiting": 0, "settled": 0, "tasks": tasks})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := publisher.PublishBubaoStatus(context.Background(), "tenant-1", "owner-1", "machine-1", raw); err != nil {
		t.Fatalf("PublishBubaoStatus: %v", err)
	}
	snapshot, ok := mobileBubaoStatusFor("tenant-1", "owner-1")
	if !ok {
		t.Fatal("the snapshot was not stored")
	}
	if len(snapshot.Tasks) != mobileBubaoStatusMaxTasks {
		t.Fatalf("tasks = %d, want the list capped", len(snapshot.Tasks))
	}
	for _, task := range snapshot.Tasks {
		if task.Bucket != "running" {
			t.Fatalf("task = %#v, want only known buckets", task)
		}
	}
}
