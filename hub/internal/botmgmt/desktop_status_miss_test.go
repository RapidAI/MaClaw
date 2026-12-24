package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// When /bot-intake returns kind="status" for a specific non-schedule topic and
// the task table is completely empty, steerDesktopMessage must NOT short-circuit
// with "现在没有在做的事。". It hands the user's original message to the worker
// so conversation history and workspace can answer it. General status queries
// (empty hint) and schedule queries still settle directly from the task table.
func TestSteerStatusMissForSpecificTopicHandsOffToWorker(t *testing.T) {
	fake := &intakeSrv{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()

	svc := newTurnKeyService(t, srv)
	ctx := context.Background()

	// 1. Specific non-schedule topic with empty task table -> fall through to worker with original text.
	orig := "你在自己的桌面运行过吗？有没有打磨下操作体验，改进画质？"
	respBytes, _ := json.Marshal(map[string]any{
		"kind":        "status",
		"run_id":      "",
		"instruction": "angrybird 桌面运行",
		"ack":         "",
		"pace":        "status",
		"phase":       "execute",
	})
	fake.mu.Lock()
	fake.intake = string(respBytes)
	fake.mu.Unlock()
	next, adm, settled, err := svc.steerDesktopMessage(ctx, desktopSteerRequest{
		TenantID:   "tenant-a",
		UserID:     "alice",
		BotID:      "bot_alice",
		InstanceID: "inst_alice",
		Content:    orig,
		Lang:       "zh-Hans",
	})
	if err != nil {
		t.Fatalf("specific topic err = %v", err)
	}
	if settled {
		t.Fatalf("specific topic status miss settled prematurely with %q", adm.Reply.Text)
	}
	if adm.Kind != "new" || next != orig {
		t.Fatalf("specific topic got kind=%q next=%q, want kind=new next=%q", adm.Kind, next, orig)
	}

	// 2. General status query (empty hint) -> still settles with idle sentence.
	fake.mu.Lock()
	fake.intake = `{"kind":"status","run_id":"","instruction":"","ack":"","pace":"status","phase":"execute"}`
	fake.mu.Unlock()
	_, adm, settled, err = svc.steerDesktopMessage(ctx, desktopSteerRequest{
		TenantID:   "tenant-a",
		UserID:     "alice",
		BotID:      "bot_alice",
		InstanceID: "inst_alice",
		Content:    "现在在做什么？",
		Lang:       "zh-Hans",
	})
	if err != nil {
		t.Fatalf("general status err = %v", err)
	}
	if !settled || adm.Reply.Text != "现在没有在做的事。" {
		t.Fatalf("general status got settled=%v reply=%q", settled, adm.Reply.Text)
	}

	// 3. Generic non-empty status phrasing -> still settles with idle sentence (does NOT start a task).
	fake.mu.Lock()
	fake.intake = `{"kind":"status","run_id":"","instruction":"后台在运行吗","ack":"","pace":"status","phase":"execute"}`
	fake.mu.Unlock()
	_, adm, settled, err = svc.steerDesktopMessage(ctx, desktopSteerRequest{
		TenantID:   "tenant-a",
		UserID:     "alice",
		BotID:      "bot_alice",
		InstanceID: "inst_alice",
		Content:    "后台在运行吗",
		Lang:       "zh-Hans",
	})
	if err != nil {
		t.Fatalf("generic status err = %v", err)
	}
	if !settled || adm.Reply.Text != "现在没有在做的事。" {
		t.Fatalf("generic status got settled=%v reply=%q", settled, adm.Reply.Text)
	}

	// 4. Schedule query -> still settles directly with empty-schedule line.
	fake.mu.Lock()
	fake.intake = `{"kind":"status","run_id":"","instruction":"__schedules__","ack":"","pace":"status","phase":"execute"}`
	fake.mu.Unlock()
	_, adm, settled, err = svc.steerDesktopMessage(ctx, desktopSteerRequest{
		TenantID:   "tenant-a",
		UserID:     "alice",
		BotID:      "bot_alice",
		InstanceID: "inst_alice",
		Content:    "有哪些定时任务？",
		Lang:       "zh-Hans",
	})
	if err != nil {
		t.Fatalf("schedule status err = %v", err)
	}
	if !settled || adm.Reply.Text != "当前没有生效中的定时任务。" {
		t.Fatalf("schedule status got settled=%v reply=%q", settled, adm.Reply.Text)
	}
}
