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
	if err := svc.CompleteDesktopCommitment(ctx, "tenant-a", "alice", "bot_4", "cmt_wait"); err != nil {
		t.Fatalf("CompleteDesktopCommitment: %v", err)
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
	for _, action := range []string{"cancel", "complete", "pause", "resume", "reprioritize", "answers"} {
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

func TestActiveDesktopRunsAbsorbsEmptyReserveForLiveServerRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[
				{"id":"run_8f306562","status":"running","waiting_for_user":false,"started_at":"2026-12-13T06:54:08Z","metadata":{"bot_id":"bot_4","bot_task":"在 Mac mini 上另起一轮实验","client_message_id":"ops-resume2"}},
				{"id":"run_legacy","status":"running","waiting_for_user":false,"started_at":"2026-12-13T06:55:00Z","metadata":{"bot_id":"bot_4","bot_task":"旧服务端同步任务"}}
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
	now := time.Now()
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_4", "ops-resume2"): {
			task:            "在 Mac mini 上另起一轮实验",
			status:          "running",
			userID:          "alice",
			botID:           "bot_4",
			clientMessageID: "ops-resume2",
			posting:         1,
			started:         now,
		},
		desktopAdmitKey("tenant-a", "alice", "bot_4", "legacy-sync"): {
			task:            "旧服务端同步任务",
			status:          "running",
			userID:          "alice",
			botID:           "bot_4",
			clientMessageID: "legacy-sync",
			posting:         1,
			started:         now,
		},
	}

	items, err := svc.ActiveDesktopRuns(context.Background(), "tenant-a", "alice", "bot_4")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("expected reserves to merge with live runs (2 rows), got %d: %#v", len(items), items)
	}
	for _, item := range items {
		if item.RunID == "" || item.Status != "running" {
			t.Fatalf("duplicate queued reserve survived merge: %#v", item)
		}
	}
}

func TestDesktopTaskQueryIncludesLiveServerRunsAndOpenCommitments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[{"id":"run_srv","status":"running","waiting_for_user":false,"started_at":"2026-12-13T06:54:08Z","metadata":{"bot_id":"bot_4","bot_task":"训练决策头"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments":
			_, _ = w.Write([]byte(`{"items":[{"id":"cmt_1","bot_id":"bot_4","title":"训练决策头","status":"in_progress","wait_reason":"none","active_run_id":"run_srv","progress_summary":"正在跑硬测评估","next_action":"汇总F1结果"}]}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/bot-schedules"):
			_, _ = w.Write([]byte(`{"items":[{"id":"sch_1","name":"Daily Digest","action":"summarize news","interval_minutes":60,"status":"active"}]}`))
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

	// Empty hint (as emitted by multilingual LLM status routing) lists live
	// MaClawSrv runs and commitment progress even when desktopAdmits is empty.
	reply, items, err := svc.DesktopTaskQuery(context.Background(), "tenant-a", "alice", "bot_4", "", "zh-Hans")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].RunID != "run_srv" {
		t.Fatalf("items = %#v", items)
	}
	if !strings.Contains(reply, "训练决策头") || !strings.Contains(reply, "正在跑硬测评估") {
		t.Fatalf("status reply missed live server run or progress: %q", reply)
	}

	// Language-neutral "__schedules__" token lists active schedules.
	schedReply, _, err := svc.DesktopTaskQuery(context.Background(), "tenant-a", "alice", "bot_4", "__schedules__", "en")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(schedReply, "Daily Digest") {
		t.Fatalf("schedule reply = %q", schedReply)
	}
}

func TestDesktopTaskQueryEmptySchedulesWaitingAndMultilingualLang(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[{"id":"run_timer_bug","status":"running","waiting_for_user":false,"started_at":"2026-12-13T06:54:08Z","metadata":{"bot_id":"bot_5","bot_task":"fix timer memory leak"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments":
			_, _ = w.Write([]byte(`{"items":[{"id":"cmt_wait","bot_id":"bot_5","title":"Deploy staging","status":"waiting","wait_reason":"user_input","open_question":"Which SSH host should I deploy to?"}]}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/bot-schedules"):
			_, _ = w.Write([]byte(`{"items":[]}`))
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
			ID: "bot_5", Name: "Bot 5", OwnerUserID: "alice", InstanceID: "inst_5", CreatedAt: "2026-11-14T00:00:00Z",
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

	// 1. "__schedules__" with 0 active schedules must report empty schedules,
	// NEVER fall through to "I could not match that task."
	emptySched, _, err := svc.DesktopTaskQuery(context.Background(), "tenant-a", "alice", "bot_5", "__schedules__", "en")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(emptySched, "no active scheduled tasks") {
		t.Fatalf("empty __schedules__ reply = %q", emptySched)
	}

	// 2. Real task containing "timer" must NOT be hijacked into schedules.
	timerTask, _, err := svc.DesktopTaskQuery(context.Background(), "tenant-a", "alice", "bot_5", "timer memory leak", "en")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(timerTask, "fix timer memory leak") {
		t.Fatalf("task containing 'timer' was hijacked: %q", timerTask)
	}

	// 3. General query includes BOTH running AND waiting tasks (with open_question).
	allReply, _, err := svc.DesktopTaskQuery(context.Background(), "tenant-a", "alice", "bot_5", "", "ja")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(allReply, "fix timer memory leak") ||
		!strings.Contains(allReply, "Deploy staging") ||
		!strings.Contains(allReply, "Which SSH host should I deploy to?") {
		t.Fatalf("general status reply missed running/waiting/question: %q", allReply)
	}

	// 4. Multilingual language detection does not mislabel Japanese Kanji+Kana as Chinese.
	for text, want := range map[string]string{
		"定期スケジュールの一覧を見せて": "ja",
		"진행 상황 알려줘":       "ko",
		"Какой статус?":   "ru",
		"现在任务进度怎么样":       "zh-Hans",
		"What is running": "en",
	} {
		if got := detectDesktopMessageLang(text); got != want {
			t.Fatalf("detectDesktopMessageLang(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestSteerHonorsLiveServerRunNotInLocalAdmits(t *testing.T) {
	var cancelledRun string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
			_, _ = w.Write([]byte(`{"kind":"stop","run_id":"run_timer_srv","ack":"Stopped the scheduled digest.","pace":"direct"}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[{"id":"run_timer_srv","status":"running","started_at":"2026-12-13T06:54:08Z","metadata":{"bot_id":"bot_6","bot_task":"Scheduled Digest"}}]}`))
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/runs/run_timer_srv/cancel"):
			cancelledRun = "run_timer_srv"
			_, _ = w.Write([]byte(`{"status":"cancelled"}`))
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
			ID: "bot_6", Name: "Bot 6", OwnerUserID: "alice", InstanceID: "inst_6", CreatedAt: "2026-11-14T00:00:00Z",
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

	// Hub's desktopAdmits is completely empty (e.g. timer run or post-restart),
	// yet /bot-intake identifies run_timer_srv from MaClawSrv's store. Hub must
	// verify it against srvRunningRuns and cancel it instead of stripping RunID.
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_6", "stop the scheduled digest", "execute", "turn-stop-srv")
	if err != nil {
		t.Fatal(err)
	}
	if !adm.Settled || adm.Kind != "stop" || cancelledRun != "run_timer_srv" {
		t.Fatalf("adm=%+v cancelledRun=%q, want stop cancelling run_timer_srv", adm, cancelledRun)
	}
}

func TestListDesktopTasksReflectsRunPausesAndOpenCommitmentState(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[{"id":"run_paused","status":"running","metadata":{"bot_id":"bot_7","bot_task":"Paused Export"}},{"id":"run_wait","status":"running","waiting_for_user":true,"metadata":{"bot_id":"bot_7","bot_task":"Interactive Setup"}}]}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/commitments"):
			_, _ = w.Write([]byte(`{"items":[{"id":"cmt_parked","bot_id":"bot_7","instance_id":"inst_7","title":"Deploy DB","status":"waiting","wait_reason":"user_input","open_question":"Use staging or prod?","active_run_id":"run_turn1_done"}]}`))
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
			ID: "bot_7", Name: "Bot 7", OwnerUserID: "alice", InstanceID: "inst_7", CreatedAt: "2026-11-14T00:00:00Z",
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

	now := time.Now()
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_7", "run_paused"): {
			runID: "run_paused", botID: "bot_7", task: "Paused Export", status: "running", started: now,
		},
		desktopAdmitKey("tenant-a", "alice", "bot_7", "run_wait"): {
			runID: "run_wait", botID: "bot_7", task: "Interactive Setup", status: "running", started: now,
		},
		desktopAdmitKey("tenant-a", "alice", "bot_7", "run_turn1_done"): {
			runID: "run_turn1_done", botID: "bot_7", task: "Deploy DB", status: "succeeded", done: true, started: now, finished: now,
		},
	}
	svc.runPauses.Store(runPauseKey("tenant-a", "alice", "bot_7", "run_paused"), RunPauseState{RunID: "run_paused", Paused: true})
	expired := now.Add(-time.Minute)
	svc.desktopAdmits[desktopAdmitKey("tenant-a", "alice", "bot_7", "run_pause_expired")] = &desktopAdmitState{
		runID: "run_pause_expired", botID: "bot_7", task: "Auto Resumed Job", status: "running", started: now,
	}
	svc.runPauses.Store(runPauseKey("tenant-a", "alice", "bot_7", "run_pause_expired"), RunPauseState{RunID: "run_pause_expired", Paused: true, ExpiresAt: &expired})

	items, err := svc.listDesktopTasks(context.Background(), "tenant-a", "alice", "bot_7")
	if err != nil {
		t.Fatal(err)
	}
	byRun := map[string]DesktopTaskStatus{}
	for _, item := range items {
		byRun[item.RunID] = item
	}
	if got := byRun["run_paused"].Status; got != "paused" {
		t.Fatalf("paused run reported status %q, want paused", got)
	}
	if got := byRun["run_pause_expired"].Status; got != "running" {
		t.Fatalf("expired pause reported status %q, want running", got)
	}
	if got := byRun["run_wait"].Status; got != "waiting" {
		t.Fatalf("waiting_for_user run reported status %q, want waiting", got)
	}
	if got := byRun["run_turn1_done"]; got.Status != "waiting" || got.WhereWeAre != "Use staging or prod?" {
		t.Fatalf("open commitment over finished turn-1 run reported %+v, want waiting with open_question", got)
	}
}

func TestListDesktopTasksPreservesPausedAndWaitingOverInProgressCommitment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[{"id":"run_paused","status":"running","metadata":{"bot_id":"bot_7","bot_task":"Paused Job"}},{"id":"run_wait","status":"running","waiting_for_user":true,"metadata":{"bot_id":"bot_7","bot_task":"Waiting Job"}}]}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/commitments"):
			_, _ = w.Write([]byte(`{"items":[{"id":"cmt_1","bot_id":"bot_7","instance_id":"inst_7","title":"Paused Job","status":"in_progress","active_run_id":"run_paused"},{"id":"cmt_2","bot_id":"bot_7","instance_id":"inst_7","title":"Waiting Job","status":"in_progress","active_run_id":"run_wait"}]}`))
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
			ID: "bot_7", Name: "Bot 7", OwnerUserID: "alice", InstanceID: "inst_7", CreatedAt: "2026-11-14T00:00:00Z",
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

	now := time.Now()
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_7", "run_paused"): {
			runID: "run_paused", botID: "bot_7", task: "Paused Job", status: "running", started: now,
		},
		desktopAdmitKey("tenant-a", "alice", "bot_7", "run_wait"): {
			runID: "run_wait", botID: "bot_7", task: "Waiting Job", status: "running", started: now,
		},
	}
	svc.runPauses.Store(runPauseKey("tenant-a", "alice", "bot_7", "run_paused"), RunPauseState{RunID: "run_paused", Paused: true})

	items, err := svc.listDesktopTasks(context.Background(), "tenant-a", "alice", "bot_7")
	if err != nil {
		t.Fatal(err)
	}
	byRun := map[string]DesktopTaskStatus{}
	for _, item := range items {
		byRun[item.RunID] = item
	}
	if got := byRun["run_paused"].Status; got != "paused" {
		t.Fatalf("in_progress commitment clobbered paused run status to %q", got)
	}
	if got := byRun["run_wait"].Status; got != "waiting" {
		t.Fatalf("in_progress commitment clobbered waiting_for_user run status to %q", got)
	}
}

func TestAnswerDesktopCommitmentReleasesKeyboardAndAttentionOnHandoffAsk(t *testing.T) {
	answered := ""
	var svc *Service
	keyboardHeldDuringPost := true
	attentionDuringPost := "unset"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments/cmt_handoff":
			_, _ = w.Write([]byte(`{"id":"cmt_handoff","bot_id":"bot_4","title":"登录网站","status":"waiting","wait_reason":"user_input","pending_ask":{"question":"请在桌面完成登录","input_type":"choice","options":["我已完成这一步，请继续","这一步我过不去，请帮我换个方式"],"handoff_answers":true}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/commitments/cmt_handoff/answers":
			// Takeover / keyboard release must happen BEFORE POST /answers so
			// MaClawSrv's immediate wakeup never races a stale hold.
			keyboardHeldDuringPost = svc.personHasBotKeyboard("tenant-a", "alice", "bot_4")
			attentionDuringPost = svc.DesktopAttention("tenant-a", "alice", "bot_4")
			var body struct {
				Answer    string `json:"answer"`
				MessageID string `json:"message_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			answered = body.Answer + "|" + body.MessageID
			_, _ = w.Write([]byte(`{"ok":true,"commitment_id":"cmt_handoff"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/commitments/cmt_handoff/cancel":
			_, _ = w.Write([]byte(`{"ok":true,"commitment_id":"cmt_handoff"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments/cmt_closed":
			_, _ = w.Write([]byte(`{"id":"cmt_closed","bot_id":"bot_4","title":"已完成","status":"completed"}`))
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
	svc = NewService(settings)
	svc.HTTP = srv.Client()

	svc.noteDesktopHeld("tenant-a", "alice", "bot_4", "turn-1")
	svc.noteDesktopAttention("tenant-a", "alice", "bot_4", "login_wall")
	if !svc.personHasBotKeyboard("tenant-a", "alice", "bot_4") {
		t.Fatal("expected keyboard hold before answering handoff commitment")
	}

	if err := svc.AnswerDesktopCommitment(context.Background(), "tenant-a", "alice", "bot_4", "cmt_handoff", "我已完成这一步，请继续", "task-answer-1"); err != nil {
		t.Fatalf("AnswerDesktopCommitment: %v", err)
	}
	if answered != "我已完成这一步，请继续|task-answer-1" {
		t.Fatalf("forwarded answer = %q", answered)
	}
	if keyboardHeldDuringPost {
		t.Fatal("keyboard hold was still active when POST /answers reached MaClawSrv")
	}
	if attentionDuringPost != "login_wall" {
		t.Fatalf("attention reason during POST /answers = %q, want login_wall until POST succeeds", attentionDuringPost)
	}
	if svc.personHasBotKeyboard("tenant-a", "alice", "bot_4") {
		t.Fatal("keyboard hold remained set after answering handoff commitment")
	}
	if reason := svc.DesktopAttention("tenant-a", "alice", "bot_4"); reason != "" {
		t.Fatalf("attention reason = %q, want cleared", reason)
	}
	if err := svc.AnswerDesktopCommitment(context.Background(), "tenant-a", "alice", "bot_4", "cmt_closed", "继续", "task-answer-2"); !errors.Is(err, ErrCommitmentClosed) {
		t.Fatalf("closed commitment answer err = %v, want ErrCommitmentClosed", err)
	}

	// Cancelling a handoff commitment directly from the task list must also
	// release keyboard hold and attention banner so the next task is never blocked.
	svc.noteDesktopHeld("tenant-a", "alice", "bot_4", "turn-2")
	svc.noteDesktopAttention("tenant-a", "alice", "bot_4", "login_wall")
	if err := svc.CancelDesktopCommitment(context.Background(), "tenant-a", "alice", "bot_4", "cmt_handoff"); err != nil {
		t.Fatalf("CancelDesktopCommitment: %v", err)
	}
	if svc.personHasBotKeyboard("tenant-a", "alice", "bot_4") {
		t.Fatal("keyboard hold remained set after cancelling handoff commitment")
	}
	if reason := svc.DesktopAttention("tenant-a", "alice", "bot_4"); reason != "" {
		t.Fatalf("attention reason after cancel = %q, want cleared", reason)
	}
}

func TestActiveDesktopRunsSortsWaitingForUserFirst(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_4/runs":
			_, _ = w.Write([]byte(`{"items":[{"id":"run_live","status":"running","started_at":"2026-11-14T14:00:00Z","metadata":{"task_request":"后台运行中"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/commitments":
			_, _ = w.Write([]byte(`{"items":[` +
				`{"id":"cmt_ext","bot_id":"bot_4","title":"外部任务","status":"waiting","wait_reason":"external_job","created_at":"2026-11-14T14:05:00Z"},` +
				`{"id":"cmt_ask","bot_id":"bot_4","title":"等你确认","status":"waiting","wait_reason":"user_input","open_question":"选哪一个？","created_at":"2026-11-14T13:00:00Z"}` +
				`]}`))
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
	if len(items) != 3 {
		t.Fatalf("len(items) = %d, want 3: %#v", len(items), items)
	}
	if items[0].CommitmentID != "cmt_ask" || items[1].RunID != "run_live" || items[2].CommitmentID != "cmt_ext" {
		t.Fatalf("unexpected task sort order: [%s, %s, %s]", items[0].CommitmentID+items[0].RunID, items[1].CommitmentID+items[1].RunID, items[2].CommitmentID+items[2].RunID)
	}
}
