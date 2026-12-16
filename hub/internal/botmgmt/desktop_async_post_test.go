package botmgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// asyncPostSrv is a MaClawSrv stand-in that answers the message post with a
// run id, records the Prefer header the Hub used, and serves the run itself
// as running until the test lets it finish.
type asyncPostSrv struct {
	mu      sync.Mutex
	prefer  []string
	runID   string
	status  string
	content string
	cmid    string
}

func (s *asyncPostSrv) finish() {
	s.mu.Lock()
	s.status = "succeeded"
	s.mu.Unlock()
}

func (s *asyncPostSrv) handler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
		_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
		_, _ = w.Write([]byte(`{"kind":"new","instruction":"把报表整理好","ack":"我去整理报表。","pace":"direct","phase":"execute"}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
		s.mu.Lock()
		s.prefer = append(s.prefer, r.Header.Get("Prefer"))
		s.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"async":true,"run":{"id":"` + s.runID + `","status":"running"}}`))
	case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs/"):
		s.mu.Lock()
		status, content, runID := s.status, s.content, s.runID
		s.mu.Unlock()
		if status == "running" {
			_, _ = w.Write([]byte(`{"id":"` + runID + `","status":"running"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + runID + `","status":"` + status + `","desktop_ready":true,"message":{"content":"` + content + `"}}`))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs"):
		s.mu.Lock()
		status, runID, cmid := s.status, s.runID, s.cmid
		s.mu.Unlock()
		if status != "running" {
			_, _ = w.Write([]byte(`{"items":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"id":"` + runID + `","status":"running","metadata":{"client_message_id":"` + cmid + `"}}]}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
		writeInstanceSettings(w, r)
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
		w.WriteHeader(http.StatusOK)
	default:
		http.NotFound(w, r)
	}
}

// The Hub asks MaClawSrv for the run id first, whatever the client asked for.
//
// A synchronous post kept this turn's empty admission in the ledger for the
// whole run: the task list showed the admission (「排队中」, no run id) next to
// the run MaClawSrv was driving (「进行中」, with a run id) — one piece of
// work, two cards — and the run died with the client's connection.
func TestHubAsksForTheRunIdFirstWhateverTheClientAskedFor(t *testing.T) {
	fake := &asyncPostSrv{runID: "run_async", status: "running", content: "报表整理好了。", cmid: "turn-async"}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)

	go func() {
		time.Sleep(80 * time.Millisecond)
		fake.finish()
	}()

	reply, err := svc.PostMessagePhaseIn(context.Background(), "tenant-a", "alice", "bot_alice", "把报表整理好", "execute", "turn-async", "")
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	fake.mu.Lock()
	prefer := strings.Join(fake.prefer, ",")
	fake.mu.Unlock()
	if !strings.Contains(prefer, "respond-async") {
		t.Fatalf("the Hub posted without asking for the run id first: Prefer=%q", prefer)
	}
	if !strings.Contains(reply.Text, "报表整理好了") {
		t.Fatalf("the caller lost the answer: %+v", reply)
	}
	if svc.desktopResultUnfetched("tenant-a", "alice", "bot_alice", "run_async") {
		t.Fatal("synchronous caller already received the reply, yet admit remained unfetched (would trigger duplicate safeguard say)")
	}
}

// One piece of work, one card.
//
// While the run is live the Hub holds an admission for the turn and
// MaClawSrv holds the run. The two rows are the same work, and the task list
// must show one of them (hub3, 2026-12-13: a 「排队中」 card without a run id
// beside the 「进行中」 card that had one).
func TestTaskListShowsOneRowWhileTheRunIsLive(t *testing.T) {
	fake := &asyncPostSrv{runID: "run_async", status: "running", content: "报表整理好了。", cmid: "turn-async"}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = svc.PostMessagePhaseIn(context.Background(), "tenant-a", "alice", "bot_alice", "把报表整理好", "execute", "turn-async", "")
	}()

	var rows []ActiveDesktopRun
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, err := svc.ActiveDesktopRuns(context.Background(), "tenant-a", "alice", "bot_alice")
		if err != nil {
			t.Fatalf("active runs: %v", err)
		}
		rows = list
		if len(rows) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(rows) != 1 {
		t.Fatalf("one piece of work showed %d rows: %+v", len(rows), rows)
	}
	if strings.TrimSpace(rows[0].RunID) != "run_async" {
		t.Fatalf("the row has no run id: %+v", rows[0])
	}
	fake.finish()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("the caller never got its answer")
	}
}

func TestDetectDesktopIntakeLangHintAvoidsFalseEnglishForOtherLatinLanguages(t *testing.T) {
	// Unambiguous CJK scripts keep their hint.
	if got := detectDesktopIntakeLangHint("你好，今天天气怎么样"); got != "zh-Hans" {
		t.Fatalf("zh hint = %q, want zh-Hans", got)
	}
	if got := detectDesktopIntakeLangHint("こんにちは、進捗はどう？"); got != "ja" {
		t.Fatalf("ja hint = %q, want ja", got)
	}
	if got := detectDesktopIntakeLangHint("안녕하세요, 작업 상태 알려줘"); got != "ko" {
		t.Fatalf("ko hint = %q, want ko", got)
	}
	// Shared scripts (Latin/Cyrillic/Arabic) omit the hint so the LLM matches
	// the user's actual language instead of being forced into English.
	for _, sample := range []string{
		"Bonjour, comment ça va ?",
		"Hallo, wie ist der Stand?",
		"¿Cómo va la tarea?",
		"Hello, how are you?",
		"Привет, как дела?",
	} {
		if got := detectDesktopIntakeLangHint(sample); got != "" {
			t.Fatalf("detectDesktopIntakeLangHint(%q) = %q, want empty so LLM matches message language", sample, got)
		}
	}
}

func TestDesktopSteerFallbackRepliesLocalizedAndNonEmpty(t *testing.T) {
	if got := desktopSupplementReply("", "顺便把昨天的数据也加上"); !strings.Contains(got, "更新") {
		t.Fatalf("zh supplement fallback = %q", got)
	}
	if got := desktopSupplementReply("", "Also include yesterday's data"); !strings.Contains(got, "updated") {
		t.Fatalf("en supplement fallback = %q", got)
	}
	if got := desktopHeldReply("", "打开浏览器看看"); got != desktopHeldAck {
		t.Fatalf("zh held fallback = %q, want %q", got, desktopHeldAck)
	}
	if got := desktopHeldReply("", "Open the browser and check"); strings.Contains(got, "鼠标") || strings.TrimSpace(got) == "" {
		t.Fatalf("en held fallback = %q, want English non-empty notice", got)
	}
	if got := desktopSmallTalkFallbackReply("", "Bonjour"); strings.Contains(got, "在") || strings.TrimSpace(got) == "" {
		t.Fatalf("non-zh smalltalk fallback = %q", got)
	}
	if got := desktopAskFallbackReply("", "What should I do?"); strings.Contains(got, "什么") || strings.TrimSpace(got) == "" {
		t.Fatalf("non-zh ask fallback = %q", got)
	}
}

func TestListDesktopTasksIncludesStartingAndDeduplicatesSeenLiveRuns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[{"id":"run_live_1","status":"running","metadata":{"bot_id":"bot_alice","client_message_id":"cmid-live-1","bot_task":"整理报表"}}]}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/commitments"):
			_, _ = w.Write([]byte(`{"items":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := newTurnKeyService(t, srv)
	now := time.Now()
	svc.mu.Lock()
	if svc.desktopAdmits == nil {
		svc.desktopAdmits = make(map[string]*desktopAdmitState)
	}
	if svc.desktopQueues == nil {
		svc.desktopQueues = make(map[string][]*desktopQueueItem)
	}
	if svc.desktopStarting == nil {
		svc.desktopStarting = make(map[string]*desktopQueueItem)
	}
	// Admitted run exists without clientMessageID (e.g. post-restart hydration)
	// while a stale queue row carries the same client_message_id as MaClawSrv's live run.
	svc.desktopAdmits[desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_live_1")] = &desktopAdmitState{
		botID:   "bot_alice",
		userID:  "alice",
		runID:   "run_live_1",
		task:    "整理报表",
		status:  "running",
		started: now,
	}
	qKey := desktopQueueKey("tenant-a", "alice", "bot_alice")
	svc.desktopQueues[qKey] = []*desktopQueueItem{
		{
			Content:         "整理报表",
			State:           "queued",
			ClientMessageID: "cmid-live-1",
			EnqueuedAt:      now,
		},
	}
	// A distinct task currently transitioning in desktopStarting must also be visible.
	svc.desktopStarting[qKey+"\x01q_start"] = &desktopQueueItem{
		Content:         "导出汇总表",
		State:           "queued",
		ClientMessageID: "cmid-start-2",
		EnqueuedAt:      now,
	}
	svc.mu.Unlock()

	tasks, err := svc.listDesktopTasks(context.Background(), "tenant-a", "alice", "bot_alice")
	if err != nil {
		t.Fatalf("listDesktopTasks: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("expected 2 deduplicated tasks (1 running + 1 starting), got %d: %+v", len(tasks), tasks)
	}
	var sawRunning, sawStarting bool
	for _, row := range tasks {
		if row.RunID == "run_live_1" && row.Status == "running" {
			sawRunning = true
		}
		if row.Task == "导出汇总表" && row.Status == "queued" {
			sawStarting = true
		}
	}
	if !sawRunning || !sawStarting {
		t.Fatalf("unexpected task rows: %+v", tasks)
	}
}

func TestDesktopTaskQueryDistinguishesPausedFromWaitingForReply(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs"):
			_, _ = w.Write([]byte(`{"items":[]}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/commitments"):
			_, _ = w.Write([]byte(`{"items":[
				{"id":"c_paused","bot_id":"bot_alice","title":"整理周报","status":"waiting","wait_reason":"user_pause","progress_summary":"已整理前半部分"},
				{"id":"c_input","bot_id":"bot_alice","title":"发送邮件","status":"waiting","wait_reason":"user_input","open_question":"收件人邮箱是什么？"}
			]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := newTurnKeyService(t, srv)
	textZH, _, err := svc.DesktopTaskQuery(context.Background(), "tenant-a", "alice", "bot_alice", "", "zh-Hans")
	if err != nil {
		t.Fatalf("DesktopTaskQuery(zh): %v", err)
	}
	if !strings.Contains(textZH, "已暂停") || !strings.Contains(textZH, "正在等你的回复") {
		t.Fatalf("zh status should distinguish paused vs waiting for reply: %q", textZH)
	}
	textEN, _, err := svc.DesktopTaskQuery(context.Background(), "tenant-a", "alice", "bot_alice", "", "en")
	if err != nil {
		t.Fatalf("DesktopTaskQuery(en): %v", err)
	}
	if !strings.Contains(textEN, "Paused") || !strings.Contains(textEN, "Waiting for your reply") {
		t.Fatalf("en status should distinguish paused vs waiting for reply: %q", textEN)
	}
}



