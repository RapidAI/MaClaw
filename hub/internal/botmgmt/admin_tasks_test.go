package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestListBotTasksAdminMergesSortsFiltersAndPaginates(t *testing.T) {
	baseTime := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "bearer-alice", "principal": map[string]string{"user_id": "user_alice"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_1/runs":
			items := make([]map[string]any, 0, 23)
			// Active running run
			items = append(items, map[string]any{
				"id":         "run_live",
				"status":     "running",
				"started_at": baseTime.Add(30 * time.Minute),
				"metadata":   map[string]string{"bot_id": "bot_1", "bot_task": "运行中的任务"},
			})
			// Run belonging to another bot must be excluded
			items = append(items, map[string]any{
				"id":         "run_other",
				"status":     "succeeded",
				"started_at": baseTime.Add(25 * time.Minute),
				"metadata":   map[string]string{"bot_id": "bot_2", "bot_task": "别的机器人"},
			})
			// 22 completed/failed runs to verify pagination at 20 per page
			for i := 1; i <= 22; i++ {
				st := "succeeded"
				errText := ""
				if i == 3 {
					st = "failed"
					errText = "network timeout"
				} else if i == 5 {
					st = "cancelled"
				}
				items = append(items, map[string]any{
					"id":           fmt.Sprintf("run_%02d", i),
					"status":       st,
					"error":        errText,
					"duration_ms":  int64(i * 1000),
					"started_at":   baseTime.Add(time.Duration(i) * time.Minute),
					"completed_at": baseTime.Add(time.Duration(i)*time.Minute + 30*time.Second),
					"metadata":     map[string]string{"bot_id": "bot_1", "bot_task": fmt.Sprintf("历史任务 %02d", i)},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"id":               "cmt_wait",
						"bot_id":           "bot_1",
						"title":            "等待确认的方案",
						"status":           "waiting",
						"wait_reason":      "user_input",
						"open_question":    "请确认是否执行",
						"created_at":       baseTime.Add(15 * time.Minute),
						"updated_at":       baseTime.Add(20 * time.Minute),
					},
					{
						"id":            "cmt_done",
						"bot_id":        "bot_1",
						"title":         "已归档承诺",
						"status":        "completed",
						"active_run_id": "run_01",
						"created_at":    baseTime.Add(1 * time.Minute),
						"updated_at":    baseTime.Add(2 * time.Minute),
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mem := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "svc-tok",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_1", Name: "小助手", OwnerUserID: "alice", InstanceID: "inst_1", CreatedAt: baseTime.Format(time.RFC3339)},
			{ID: "bot_2", Name: "别的", OwnerUserID: "alice", InstanceID: "inst_2", CreatedAt: baseTime.Format(time.RFC3339)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := mem.Set(ctx, storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(mem)

	// Missing bot returns ErrNotFound
	if _, err := svc.ListBotTasksAdmin(ctx, "tenant-a", "missing", 1, 20, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing err=%v, want ErrNotFound", err)
	}

	// Page 1 of all tasks: 1 running + 1 waiting + 22 historical = 24 total (cmt_done merged into run_01)
	page1, err := svc.ListBotTasksAdmin(ctx, "tenant-a", "bot_1", 1, 20, "all")
	if err != nil {
		t.Fatalf("ListBotTasksAdmin page1: %v", err)
	}
	if page1.Total != 24 || page1.TotalPages != 2 || len(page1.Items) != 20 {
		t.Fatalf("page1 total=%d pages=%d len=%d", page1.Total, page1.TotalPages, len(page1.Items))
	}
	if page1.Items[0].ID != "run_live" || page1.Items[0].Status != "running" {
		t.Fatalf("first item = %+v, want run_live running", page1.Items[0])
	}
	if page1.Items[1].ID != "cmt_wait" || page1.Items[1].Status != "waiting" {
		t.Fatalf("second item = %+v, want cmt_wait waiting", page1.Items[1])
	}

	// Page 2 holds the remaining 4 items
	page2, err := svc.ListBotTasksAdmin(ctx, "tenant-a", "bot_1", 2, 20, "")
	if err != nil {
		t.Fatalf("ListBotTasksAdmin page2: %v", err)
	}
	if len(page2.Items) != 4 || page2.Page != 2 {
		t.Fatalf("page2 len=%d page=%d", len(page2.Items), page2.Page)
	}

	// Active filter keeps only running + waiting
	active, err := svc.ListBotTasksAdmin(ctx, "tenant-a", "bot_1", 1, 20, "active")
	if err != nil {
		t.Fatalf("ListBotTasksAdmin active: %v", err)
	}
	if active.Total != 2 || len(active.Items) != 2 {
		t.Fatalf("active total=%d len=%d", active.Total, len(active.Items))
	}

	// Failed filter keeps only run_03
	failed, err := svc.ListBotTasksAdmin(ctx, "tenant-a", "bot_1", 1, 20, "failed")
	if err != nil {
		t.Fatalf("ListBotTasksAdmin failed: %v", err)
	}
	if failed.Total != 1 || failed.Items[0].ID != "run_03" || !strings.Contains(failed.Items[0].Error, "timeout") {
		t.Fatalf("failed = %+v", failed)
	}
}

func TestListBotTasksAdminDegradesWhenSrvUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "bearer-alice", "principal": map[string]string{"user_id": "user_alice"}})
		default:
			http.Error(w, "upstream down", http.StatusBadGateway)
		}
	}))
	defer srv.Close()

	mem := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "svc-tok",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_1", Name: "小助手", OwnerUserID: "alice", InstanceID: "inst_1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(mem)
	svc.mu.Lock()
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_1", "run_local"): {
			userID:  "alice",
			botID:   "bot_1",
			runID:   "run_local",
			task:    "本地任务",
			status:  "running",
			started: time.Now(),
		},
	}
	svc.mu.Unlock()

	got, err := svc.ListBotTasksAdmin(context.Background(), "tenant-a", "bot_1", 1, 20, "")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !got.Degraded {
		t.Fatal("expected Degraded=true when MaClawSrv fails")
	}
	if got.Total != 1 || got.Items[0].ID != "run_local" {
		t.Fatalf("got = %+v", got)
	}
}

func TestListBotTasksAdminBackfillsTitleFromSessionMessages(t *testing.T) {
	baseTime := time.Date(2026, 11, 4, 0, 59, 0, 0, time.UTC)
	var msgFetches int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "bearer-alice", "principal": map[string]string{"user_id": "user_alice"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_1/runs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"id":              "run_legacy",
						"session_id":      "sess_1",
						"user_message_id": "msg_1",
						"status":          "succeeded",
						"started_at":      baseTime,
						"completed_at":    baseTime.Add(17 * time.Second),
						"metadata":        map[string]string{"bot_id": "bot_1"},
					},
					{
						"id":              "run_ctrl",
						"session_id":      "sess_1",
						"user_message_id": "msg_ctrl",
						"status":          "succeeded",
						"started_at":      baseTime.Add(-time.Minute),
						"completed_at":    baseTime.Add(-40 * time.Second),
						"metadata":        map[string]string{"bot_id": "bot_1"},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_1/sessions/sess_1/messages":
			msgFetches++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"id":      "msg_1",
						"role":    "user",
						"content": "检查 collab-main 的部署状态并重启异常服务",
					},
					{
						"id":       "msg_ctrl",
						"role":     "user",
						"content":  "系统控制指令：不要展示",
						"metadata": map[string]string{"control_input": "true"},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mem := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "svc-tok",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_1", Name: "collab-main", OwnerUserID: "alice", InstanceID: "inst_1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := mem.Set(ctx, storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(mem)
	got, err := svc.ListBotTasksAdmin(ctx, "tenant-a", "bot_1", 1, 20, "all")
	if err != nil {
		t.Fatalf("ListBotTasksAdmin: %v", err)
	}
	if msgFetches != 1 {
		t.Fatalf("expected 1 session message fetch, got %d", msgFetches)
	}
	if got.Items[0].Title != "检查 collab-main 的部署状态并重启异常服务" {
		t.Fatalf("run_legacy title = %q", got.Items[0].Title)
	}
	if got.Items[1].Title != "run_ctrl" {
		t.Fatalf("control_input leaked into run_ctrl title = %q", got.Items[1].Title)
	}
}

func TestListBotTasksAdminClassifiesTerminalPausedRunsAsIncomplete(t *testing.T) {
	baseTime := time.Date(2026, 12, 27, 7, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "bearer-alice", "principal": map[string]string{"user_id": "user_alice"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_1/runs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"id":         "run_live_paused",
						"status":     "running",
						"paused":     true,
						"started_at": baseTime.Add(2 * time.Hour),
						"metadata":   map[string]string{"bot_id": "bot_1", "bot_task": "手动暂停中的活跃任务"},
					},
					{
						"id":           "run_newer_done",
						"status":       "succeeded",
						"started_at":   baseTime.Add(1 * time.Hour),
						"completed_at": baseTime.Add(1*time.Hour + 20*time.Second),
						"metadata":     map[string]string{"bot_id": "bot_1", "bot_task": "刚完成的任务"},
					},
					{
						"id":              "run_old_unverified",
						"status":          "paused",
						"waiting_for_user": true,
						"started_at":      baseTime,
						"completed_at":    baseTime.Add(5 * time.Minute),
						"metadata": map[string]string{
							"bot_id":       "bot_1",
							"bot_task":     "DLP 市场简报",
							"task_outcome": "unverified",
						},
					},
					{
						"id":              "run_old_blocked",
						"status":          "paused",
						"waiting_for_user": true,
						"started_at":      baseTime.Add(-10 * time.Minute),
						"completed_at":    baseTime.Add(-5 * time.Minute),
						"metadata": map[string]string{
							"bot_id":       "bot_1",
							"bot_task":     "北京天气早报",
							"task_outcome": "blocked",
							"outcome_next": "improve",
						},
					},
					{
						"id":              "run_old_ask",
						"status":          "paused",
						"waiting_for_user": true,
						"response_source": "ask_user",
						"started_at":      baseTime.Add(-20 * time.Minute),
						"completed_at":    baseTime.Add(-15 * time.Minute),
						"metadata": map[string]string{
							"bot_id":          "bot_1",
							"bot_task":        "自动继续上一步",
							"task_outcome":    "awaiting_user",
							"outcome_unblock": "浏览器重新有响应，或你接手这一步",
						},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"id":            "cmt_ask_override",
						"bot_id":        "bot_1",
						"title":         "需要你确认推送方式",
						"status":        "waiting",
						"wait_reason":   "user_input",
						"open_question": "改到聊天里收早报还是继续推微信？",
						"active_run_id": "run_old_ask",
						"created_at":    baseTime.Add(-20 * time.Minute),
						"updated_at":    baseTime.Add(3 * time.Hour),
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mem := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "svc-tok",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots: []Bot{
			{ID: "bot_1", Name: "Bot 1", OwnerUserID: "alice", InstanceID: "inst_1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := mem.Set(ctx, storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(mem)

	all, err := svc.ListBotTasksAdmin(ctx, "tenant-a", "bot_1", 1, 20, "all")
	if err != nil {
		t.Fatalf("ListBotTasksAdmin all: %v", err)
	}
	if all.Total != 5 {
		t.Fatalf("all.Total = %d, want 5", all.Total)
	}
	// Active waiting commitment (merged into run_old_ask) and active paused run stay first;
	// newer completed run sorts ahead of older terminal paused runs.
	wantOrder := []struct {
		id     string
		status string
	}{
		{"run_old_ask", "waiting"},
		{"run_live_paused", "paused"},
		{"run_newer_done", "completed"},
		{"run_old_unverified", "incomplete"},
		{"run_old_blocked", "incomplete"},
	}
	for i, want := range wantOrder {
		if all.Items[i].ID != want.id || all.Items[i].Status != want.status {
			t.Fatalf("item[%d] = (%s, %s), want (%s, %s)", i, all.Items[i].ID, all.Items[i].Status, want.id, want.status)
		}
	}
	if all.Items[0].Summary != "改到聊天里收早报还是继续推微信？" {
		t.Fatalf("commitment open_question should override run summary, got %q", all.Items[0].Summary)
	}
	if all.Items[3].Outcome != "unverified" || all.Items[3].Summary != "" {
		t.Fatalf("unverified item = (%q, %q), want outcome=unverified and empty summary", all.Items[3].Outcome, all.Items[3].Summary)
	}
	if all.Items[4].Outcome != "blocked_retry" || all.Items[4].Summary != "" {
		t.Fatalf("blocked item = (%q, %q), want outcome=blocked_retry and empty summary", all.Items[4].Outcome, all.Items[4].Summary)
	}

	active, err := svc.ListBotTasksAdmin(ctx, "tenant-a", "bot_1", 1, 20, "active")
	if err != nil {
		t.Fatalf("ListBotTasksAdmin active: %v", err)
	}
	if active.Total != 2 || active.Items[0].ID != "run_old_ask" || active.Items[1].ID != "run_live_paused" {
		t.Fatalf("active = %+v, want run_old_ask + run_live_paused", active.Items)
	}

	incomplete, err := svc.ListBotTasksAdmin(ctx, "tenant-a", "bot_1", 1, 20, "incomplete")
	if err != nil {
		t.Fatalf("ListBotTasksAdmin incomplete: %v", err)
	}
	if incomplete.Total != 2 {
		t.Fatalf("incomplete.Total = %d, want 2", incomplete.Total)
	}
}
