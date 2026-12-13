package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestActiveDesktopRunsListsRunningAndQueued(t *testing.T) {
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}, {ID: "bot_bob", Name: "x", InstanceID: "inst_bob", OwnerUserID: "bob"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	started := time.Date(2026, 10, 22, 7, 0, 0, 0, time.UTC)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_a"): {task: "打开百度", status: "running", userID: "alice", botID: "bot_alice", runID: "run_a", started: started, activity: "正在打开网页"},
		desktopAdmitKey("tenant-a", "alice", "bot_alice", ""):      {task: "下一件", userID: "alice", botID: "bot_alice", started: started.Add(time.Minute), posting: 1},
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_d"): {task: "done", status: "succeeded", done: true, userID: "alice", botID: "bot_alice", runID: "run_d"},
	}
	items, err := svc.ActiveDesktopRuns(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %#v", items)
	}
	if items[0].RunID != "run_a" || items[0].Status != "running" || items[0].Step != "正在打开网页" || items[0].StartedAt == nil || !items[0].StartedAt.Equal(started) {
		t.Fatalf("running row = %#v", items[0])
	}
	if items[1].RunID != "" || items[1].Status != "queued" || items[1].Task != "下一件" {
		t.Fatalf("queued row = %#v", items[1])
	}
	if _, err := svc.ActiveDesktopRuns(context.Background(), "tenant-a", "alice", "bot_bob"); err == nil {
		t.Fatal("another owner's bot must not be listed")
	}
}

func TestActiveDesktopRunsListsParkedQueueMessages(t *testing.T) {
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	enqueued := time.Date(2026, 11, 30, 6, 45, 0, 0, time.UTC)
	queueKey := desktopQueueKey("tenant-a", "alice", "bot_alice")
	svc.desktopQueues = map[string][]*desktopQueueItem{queueKey: {
		{ClientMessageID: "msg_chengdu", Content: "成都天气，生成pdf", State: "queued", EnqueuedAt: enqueued},
		{ClientMessageID: "msg_changzhou", Content: "常州天气，生成pdf", State: "held", EnqueuedAt: enqueued.Add(time.Minute)},
	}}
	items, err := svc.ActiveDesktopRuns(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("queued messages are missing from the task list: %#v", items)
	}
	byMessage := map[string]ActiveDesktopRun{}
	for _, item := range items {
		byMessage[item.ClientMessageID] = item
	}
	if row := byMessage["msg_chengdu"]; row.Source != "queue" || row.Status != "queued" || row.Task != "成都天气，生成pdf" || row.StartedAt == nil || !row.StartedAt.Equal(enqueued) {
		t.Fatalf("parked queue row = %#v", row)
	}
	if row := byMessage["msg_changzhou"]; row.Source != "queue" || row.Status != "queued" || row.Task != "常州天气，生成pdf" {
		t.Fatalf("held queue row = %#v", row)
	}
}

func TestActiveDesktopRunsDoesNotDoubleListStartingAdmission(t *testing.T) {
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	// A fresh stamp: an empty-run reserve older than desktopAdmitAbandonAfter
	// (30s) is swept as abandoned before the task list reads it.
	started := time.Now()
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "msg_start"): {task: "重庆天气，生成pdf", userID: "alice", botID: "bot_alice", clientMessageID: "msg_start", started: started},
	}
	svc.desktopStarting = map[string]*desktopQueueItem{
		desktopStartingKey("tenant-a", "alice", "bot_alice", "msg_start"): {ClientMessageID: "msg_start", Content: "重庆天气，生成pdf", State: "queued", EnqueuedAt: started},
	}
	items, err := svc.ActiveDesktopRuns(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ClientMessageID != "msg_start" || items[0].Source != "desktop" {
		t.Fatalf("starting admission was listed twice: %#v", items)
	}
}

func TestCancelDesktopQueueItem(t *testing.T) {
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	key := desktopQueueKey("tenant-a", "alice", "bot_alice")
	svc.desktopQueues = map[string][]*desktopQueueItem{key: {
		{ClientMessageID: "msg_wait", Content: "排队的事", State: "queued", EnqueuedAt: time.Now()},
	}}
	if err := svc.CancelDesktopQueueItem("tenant-a", "alice", "bot_alice", "msg_wait"); err != nil {
		t.Fatal(err)
	}
	if len(svc.desktopQueues[key]) != 0 {
		t.Fatalf("queued item survived cancel: %#v", svc.desktopQueues[key])
	}
	if err := svc.CancelDesktopQueueItem("tenant-a", "alice", "bot_alice", "msg_wait"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second cancel err=%v", err)
	}
	item := &desktopQueueItem{ClientMessageID: "msg_starting", Content: "正在接单", State: "queued", EnqueuedAt: time.Now()}
	svc.desktopStarting = map[string]*desktopQueueItem{desktopStartingKey("tenant-a", "alice", "bot_alice", "msg_starting"): item}
	if err := svc.CancelDesktopQueueItem("tenant-a", "alice", "bot_alice", "msg_starting"); !errors.Is(err, ErrDesktopBusy) {
		t.Fatalf("starting cancel err=%v", err)
	}
}

func TestActiveDesktopRunsShowsALiveServerTurn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[
				{"id":"run_gui","status":"running","waiting_for_user":false,"started_at":"2026-11-14T13:36:00Z","metadata":{"bot_id":"bot_4","bot_task":"打开论文"}},
				{"id":"run_weather","status":"running","waiting_for_user":false,"started_at":"2026-11-14T13:40:00Z","metadata":{"bot_id":"bot_4","bot_phase":"execute","bot_task":"北京天气PDF"}},
				{"id":"run_other","status":"running","waiting_for_user":false,"metadata":{"bot_id":"bot_other","bot_task":"别人的任务"}},
				{"id":"run_done","status":"succeeded","metadata":{"bot_task":"已经结束"}}
			]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		Bots: []Bot{{
			ID: "bot_4", Name: "Bot 4", OwnerUserID: "alice", InstanceID: "inst_4", CreatedAt: "2026-11-14T00:00:00Z",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_4", "run_gui"): {task: "", status: "running", userID: "alice", botID: "bot_4", runID: "run_gui", started: time.Date(2026, 11, 14, 13, 36, 0, 0, time.UTC)},
	}
	items, err := svc.ActiveDesktopRuns(context.Background(), "tenant-a", "alice", "bot_4")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %#v", items)
	}
	byID := map[string]ActiveDesktopRun{}
	for _, item := range items {
		byID[item.RunID] = item
		if item.Stale {
			t.Fatalf("live turn flagged stale: %#v", item)
		}
	}
	gui := byID["run_gui"]
	if gui.Source != "desktop" || gui.Status != "running" || gui.Task != "打开论文" {
		t.Fatalf("gui row = %#v", gui)
	}
	weather := byID["run_weather"]
	if weather.Source != "server" || weather.Status != "running" || weather.Task != "北京天气PDF" || weather.Phase != "execute" || weather.WaitingForUser {
		t.Fatalf("weather row = %#v", weather)
	}
}

func TestActiveDesktopRunsMergesCommitmentProjection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[{"id":"run_gui","status":"running","waiting_for_user":false,"started_at":"2026-11-14T13:36:00Z","metadata":{"bot_id":"bot_4","bot_task":"打开论文"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments":
			_, _ = w.Write([]byte(`{"items":[
				{"id":"cmt_run","bot_id":"bot_4","title":"打开论文","status":"in_progress","wait_reason":"none","execution_health":"healthy","priority":10,"progress_summary":"已经打开论文页面","next_action":"继续提取摘要","active_run_id":"run_gui","created_at":"2026-11-14T13:36:00Z","updated_at":"2026-11-14T13:40:00Z"},
				{"id":"cmt_wait","bot_id":"bot_4","title":"发布知乎文章","status":"waiting","wait_reason":"user_input","execution_health":"healthy","priority":50,"progress_summary":"正文已经写好","next_action":"等待用户选择发布时间","open_question":"现在发布，还是先保存草稿？","created_at":"2026-11-14T13:30:00Z","updated_at":"2026-11-14T13:41:00Z"},
				{"id":"cmt_timer","bot_id":"bot_4","title":"明早生成早报","status":"waiting","wait_reason":"timer","execution_health":"healthy","next_action":"等待定时唤醒后继续","next_wake_at":"2026-11-15T01:00:00Z","wake_reason":"schedule_timer","created_at":"2026-11-14T13:32:00Z","updated_at":"2026-11-14T13:42:00Z"},
				{"id":"cmt_other","bot_id":"bot_other","title":"别人的任务","status":"waiting","wait_reason":"user_input","created_at":"2026-11-14T13:30:00Z","updated_at":"2026-11-14T13:41:00Z"},
				{"id":"cmt_done","bot_id":"bot_4","title":"已经完成","status":"completed","created_at":"2026-11-14T13:30:00Z","updated_at":"2026-11-14T13:41:00Z"}
			]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		Bots: []Bot{{
			ID: "bot_4", Name: "Bot 4", OwnerUserID: "alice", InstanceID: "inst_4", CreatedAt: "2026-11-14T00:00:00Z",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()

	items, err := svc.ActiveDesktopRuns(context.Background(), "tenant-a", "alice", "bot_4")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %#v", items)
	}
	byCommitment := map[string]ActiveDesktopRun{}
	for _, item := range items {
		byCommitment[item.CommitmentID] = item
	}
	run := byCommitment["cmt_run"]
	if run.RunID != "run_gui" || run.CommitmentStatus != "in_progress" || run.CommitmentPriority != 10 || run.CommitmentProgressSummary != "已经打开论文页面" || run.NextStep != "继续提取摘要" {
		t.Fatalf("run projection row = %#v", run)
	}
	waiting := byCommitment["cmt_wait"]
	if waiting.Source != "commitment" || waiting.Status != "waiting" || !waiting.WaitingForUser || waiting.Step != "现在发布，还是先保存草稿？" || waiting.NextStep != "等待用户选择发布时间" {
		t.Fatalf("waiting projection row = %#v", waiting)
	}
	if waiting.StartedAt == nil || waiting.StartedAt.Format(time.RFC3339) != "2026-11-14T13:30:00Z" {
		t.Fatalf("waiting started = %#v", waiting.StartedAt)
	}
	// A commitment that only waits for its next timer tick is a scheduled
	// future, not a task: it must not become a row of its own.
	if _, ok := byCommitment["cmt_timer"]; ok {
		t.Fatalf("timer commitment became a task row: %#v", items)
	}
	if _, ok := byCommitment["cmt_other"]; ok {
		t.Fatalf("other bot commitment leaked: %#v", items)
	}
	if _, ok := byCommitment["cmt_done"]; ok {
		t.Fatalf("terminal commitment leaked: %#v", items)
	}
}

// The task list has to carry the question a duty is parked on, with the
// choices the bot offered. Without them the row says only 「等待回复」 and
// the person has to find the question in the chat to answer it.
func TestActiveDesktopRunsCarriesThePendingAsk(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments":
			_, _ = w.Write([]byte(`{"items":[
				{"id":"cmt_ask","bot_id":"bot_4","title":"训练意图分类头","status":"waiting","wait_reason":"user_input","execution_health":"healthy","next_action":"waiting for your answer","pending_ask":{"question":"Mac mini 现在够不到。你方便怎么给？","input_type":"choice","options":["A: 告诉我 mini 的 IP","B: 我去把 mini 唤醒"]},"created_at":"2026-11-14T13:30:00Z","updated_at":"2026-11-14T13:41:00Z"},
				{"id":"cmt_external","bot_id":"bot_4","title":"等待下载完成","status":"waiting","wait_reason":"external_job","execution_health":"healthy","next_action":"waiting for the external job","pending_ask":{"question":"不是给你的问题","options":["A"]},"created_at":"2026-11-14T13:30:00Z","updated_at":"2026-11-14T13:41:00Z"}
			]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		Bots: []Bot{{
			ID: "bot_4", Name: "Bot 4", OwnerUserID: "alice", InstanceID: "inst_4", CreatedAt: "2026-11-14T00:00:00Z",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()

	items, err := svc.ActiveDesktopRuns(context.Background(), "tenant-a", "alice", "bot_4")
	if err != nil {
		t.Fatal(err)
	}
	byCommitment := map[string]ActiveDesktopRun{}
	for _, item := range items {
		byCommitment[item.CommitmentID] = item
	}
	ask := byCommitment["cmt_ask"]
	if ask.CommitmentPendingAsk == nil {
		t.Fatalf("the waiting duty carries no question: %#v", ask)
	}
	if ask.CommitmentPendingAsk.Question != "Mac mini 现在够不到。你方便怎么给？" {
		t.Fatalf("question = %q", ask.CommitmentPendingAsk.Question)
	}
	if len(ask.CommitmentPendingAsk.Options) != 2 || ask.CommitmentPendingAsk.Options[1] != "B: 我去把 mini 唤醒" {
		t.Fatalf("options = %#v", ask.CommitmentPendingAsk.Options)
	}
	// A duty that waits on a job is not waiting on the person: it gets no
	// question, even when the session still carries one.
	external := byCommitment["cmt_external"]
	if external.CommitmentPendingAsk != nil {
		t.Fatalf("a duty that waits on a job carries a question: %#v", external.CommitmentPendingAsk)
	}
}

func TestCancelDesktopCommitmentValidatesBotAndForwards(t *testing.T) {
	posts := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments/cmt_wait":
			_, _ = w.Write([]byte(`{"id":"cmt_wait","bot_id":"bot_4","title":"发布知乎文章","status":"waiting","wait_reason":"user_input"}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/commitments/cmt_wait/"):
			posts[strings.TrimPrefix(r.URL.Path, "/api/v1/commitments/cmt_wait/")]++
			_, _ = w.Write([]byte(`{"ok":true,"commitment_id":"cmt_wait"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		Bots: []Bot{
			{ID: "bot_4", Name: "Bot 4", OwnerUserID: "alice", InstanceID: "inst_4", CreatedAt: "2026-11-14T00:00:00Z"},
			{ID: "bot_5", Name: "Bot 5", OwnerUserID: "alice", InstanceID: "inst_5", CreatedAt: "2026-11-14T00:00:00Z"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()

	ctx := context.Background()
	if err := svc.CancelDesktopCommitment(ctx, "tenant-a", "alice", "bot_4", "cmt_wait"); err != nil {
		t.Fatalf("CancelDesktopCommitment: %v", err)
	}
	if err := svc.PauseDesktopCommitment(ctx, "tenant-a", "alice", "bot_4", "cmt_wait"); err != nil {
		t.Fatalf("PauseDesktopCommitment: %v", err)
	}
	if err := svc.ResumeDesktopCommitment(ctx, "tenant-a", "alice", "bot_4", "cmt_wait"); err != nil {
		t.Fatalf("ResumeDesktopCommitment: %v", err)
	}
	if err := svc.ReprioritizeDesktopCommitment(ctx, "tenant-a", "alice", "bot_4", "cmt_wait", 10); err != nil {
		t.Fatalf("ReprioritizeDesktopCommitment: %v", err)
	}
	if err := svc.AnswerDesktopCommitment(ctx, "tenant-a", "alice", "bot_4", "cmt_wait", "用第二个标题", "cmid-1"); err != nil {
		t.Fatalf("AnswerDesktopCommitment: %v", err)
	}
	for _, action := range []string{"cancel", "pause", "resume", "reprioritize", "answers"} {
		if posts[action] != 1 {
			t.Fatalf("%s posts = %d, all posts=%v", action, posts[action], posts)
		}
	}
	if err := svc.CancelDesktopCommitment(ctx, "tenant-a", "alice", "bot_5", "cmt_wait"); err == nil {
		t.Fatal("a commitment owned by another bot must not cancel through this bot route")
	}
	if posts["cancel"] != 1 {
		t.Fatalf("wrong-bot cancel forwarded %d times", posts["cancel"])
	}
}

func TestActiveDesktopRunsKeepsALiveRunWhenItsCommitmentWaitsOnTimer(t *testing.T) {
	// MaClawSrv still records a running turn while the commitment that owns
	// it has already fallen back into its timer wait. The turn is real work
	// and stays in the list; the scheduled future does not paint it.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[{"id":"run_gui","status":"running","waiting_for_user":false,"started_at":"2026-11-14T13:36:00Z","metadata":{"bot_id":"bot_4","bot_task":"打开论文"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments":
			_, _ = w.Write([]byte(`{"items":[
				{"id":"cmt_timer","bot_id":"bot_4","title":"明早生成早报","status":"waiting","wait_reason":"timer","execution_health":"healthy","active_run_id":"run_gui","next_action":"等待定时唤醒后继续","next_wake_at":"2026-11-15T01:00:00Z","wake_reason":"schedule_timer","created_at":"2026-11-14T13:32:00Z","updated_at":"2026-11-14T13:42:00Z"}
			]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		Bots: []Bot{{
			ID: "bot_4", Name: "Bot 4", OwnerUserID: "alice", InstanceID: "inst_4", CreatedAt: "2026-11-14T00:00:00Z",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()

	items, err := svc.ActiveDesktopRuns(context.Background(), "tenant-a", "alice", "bot_4")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %#v", items)
	}
	row := items[0]
	if row.RunID != "run_gui" || row.Status != "running" || row.Task != "打开论文" {
		t.Fatalf("live run row = %#v", row)
	}
	if row.CommitmentID != "" || row.CommitmentWaitReason != "" {
		t.Fatalf("a timer wait painted a live run row: %#v", row)
	}
}

func TestActiveDesktopRunsKeepsADutyThatIsExecutingWhileItsWaitReasonSaysTimer(t *testing.T) {
	// An inconsistent projection must not hide live work: a duty that is
	// still executing stays in the list whatever wait reason it carries.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[{"id":"run_gui","status":"running","waiting_for_user":false,"started_at":"2026-11-14T13:36:00Z","metadata":{"bot_id":"bot_4","bot_task":"打开论文"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments":
			_, _ = w.Write([]byte(`{"items":[
				{"id":"cmt_live","bot_id":"bot_4","title":"正在跑","status":"in_progress","wait_reason":"timer","execution_health":"healthy","active_run_id":"run_gui","progress_summary":"已经打开论文页面","next_action":"继续提取摘要","created_at":"2026-11-14T13:36:00Z","updated_at":"2026-11-14T13:40:00Z"}
			]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
		Bots: []Bot{{
			ID: "bot_4", Name: "Bot 4", OwnerUserID: "alice", InstanceID: "inst_4", CreatedAt: "2026-11-14T00:00:00Z",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()

	items, err := svc.ActiveDesktopRuns(context.Background(), "tenant-a", "alice", "bot_4")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %#v", items)
	}
	row := items[0]
	if row.RunID != "run_gui" || row.CommitmentID != "cmt_live" || row.CommitmentStatus != "in_progress" {
		t.Fatalf("a running duty was hidden: %#v", row)
	}
}
