package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// intakeSrv is a MaClawSrv stand-in that answers bot-intake and records
// message posts and supplements.
type intakeSrv struct {
	turnKeySrv
	mu                sync.Mutex
	intake            string
	intakes           []string
	posts             []string
	supps             []string
	cancels           int
	pauses            int
	resumes           int
	commitmentCancels int
	commitmentPauses  int
	commitmentResumes int
	commitmentAnswers []string
	commitmentStatus  string
	commitmentWait    string
	commitmentRunID   string
}

func (s *intakeSrv) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		body := s.intake
		s.intakes = append(s.intakes, string(raw))
		s.mu.Unlock()
		if body == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/supplement"):
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.supps = append(s.supps, string(raw))
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"accepted":true,"state":"queued"}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/commitments/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/commitments/")
		if i := strings.Index(id, "/"); i >= 0 {
			id = id[:i]
		}
		s.mu.Lock()
		status, wait, runID := s.commitmentStatus, s.commitmentWait, s.commitmentRunID
		s.mu.Unlock()
		if status == "" {
			status = "waiting"
		}
		if wait == "" {
			wait = "timer"
		}
		body := `{"id":"` + id + `","bot_id":"bot_alice","status":"` + status + `","wait_reason":"` + wait + `"`
		if runID != "" {
			body += `,"active_run_id":"` + runID + `"`
		}
		body += `}`
		_, _ = w.Write([]byte(body))
	case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/api/v1/commitments/") && strings.HasSuffix(r.URL.Path, "/answers"):
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.commitmentAnswers = append(s.commitmentAnswers, string(raw))
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/api/v1/commitments/") && strings.HasSuffix(r.URL.Path, "/cancel"):
		s.mu.Lock()
		s.commitmentCancels++
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/api/v1/commitments/") && strings.HasSuffix(r.URL.Path, "/pause"):
		s.mu.Lock()
		s.commitmentPauses++
		s.commitmentStatus = "waiting"
		s.commitmentWait = "user_pause"
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/api/v1/commitments/") && strings.HasSuffix(r.URL.Path, "/resume"):
		s.mu.Lock()
		s.commitmentResumes++
		s.commitmentStatus = "waiting"
		s.commitmentWait = "timer"
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
		s.mu.Lock()
		s.cancels++
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"cancelled"}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pause"):
		s.mu.Lock()
		s.pauses++
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"run_id":"run_turn","paused":true}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/resume"):
		s.mu.Lock()
		s.resumes++
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"run_id":"run_turn","paused":false}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.posts = append(s.posts, string(raw))
		s.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"async":true,"run":{"id":"run_turn","status":"running"}}`))
	default:
		s.handler(w, r)
	}
}

func TestHubIntakeSupplementDoesNotStartARun(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"new","instruction":"打开报表","ack":"我去打开报表。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	first, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开报表", "execute", "turn-a")
	if err != nil || first.RunID == "" || first.Ack != "我去打开报表。" {
		t.Fatalf("first = %+v %v", first, err)
	}
	fake.mu.Lock()
	fake.intake = `{"kind":"supplement","run_id":"` + first.RunID + `","instruction":"只要前五条","ack":"好，只留前五条。","pace":"direct"}`
	fake.mu.Unlock()
	second, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "只要前五条", "execute", "turn-b")
	if err != nil || second.Kind != "supplement" || second.RunID != first.RunID || second.Ack != "好，只留前五条。" {
		t.Fatalf("second = %+v %v", second, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 1 || len(fake.supps) != 1 || !strings.Contains(fake.supps[0], "只要前五条") {
		t.Fatalf("posts=%d supps=%v", len(fake.posts), fake.supps)
	}
}

func TestHubIntakeTimeoutFailsSafeWithoutStartingATask(t *testing.T) {
	prev := desktopIntakeBudget
	desktopIntakeBudget = 40 * time.Millisecond
	t.Cleanup(func() { desktopIntakeBudget = prev })
	fake := &intakeSrv{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake") {
			time.Sleep(time.Second)
			return
		}
		fake.handle(w, r)
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	start := time.Now()
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开报表", "execute", "turn-t")
	if err != nil || !adm.Settled || adm.RunID != "" || time.Since(start) > time.Second {
		t.Fatalf("expected timeout fail-safe non-task settlement, got adm=%+v err=%v after %v", adm, err, time.Since(start))
	}
	if adm.Kind != "discuss" || strings.TrimSpace(adm.Reply.Text) == "" {
		t.Fatalf("expected discuss fail-safe reply, got adm=%+v", adm)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 0 {
		t.Fatalf("intake timeout must not launch unverified tasks via keyword or phase fallback, posts=%v", fake.posts)
	}
}

func TestHubExplicitNewMatterSkipsIntake(t *testing.T) {
	var intakes int
	fake := &intakeSrv{intake: `{"kind":"supplement","run_id":"run_x","instruction":"nope","ack":"no","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/bot-intake") {
			intakes++
		}
		fake.handle(w, r)
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	adm, err := svc.AdmitDesktopMessageIn(context.Background(), "tenant-a", "alice", "bot_alice", "另外一件事", "execute", "turn-new", "bot_alice")
	if err != nil || adm.Kind == "supplement" {
		t.Fatalf("adm=%+v %v", adm, err)
	}
	if intakes != 0 {
		t.Fatalf("intake calls = %d", intakes)
	}
}

func TestHubStopAndPause(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"new","instruction":"导出","ack":"导出。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	first, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "导出", "execute", "turn-a")
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.intake = `{"kind":"pause","run_id":"` + first.RunID + `","ack":"先停一下。","pace":"direct"}`
	fake.mu.Unlock()
	paused, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "先停一下", "execute", "turn-p")
	if err != nil || paused.Kind != "pause" || fake.cancels != 0 {
		fake.mu.Lock()
		t.Fatalf("pause=%+v err=%v cancels=%d pauses=%d", paused, err, fake.cancels, fake.pauses)
	}
	fake.mu.Lock()
	fake.intake = `{"kind":"stop","run_id":"` + first.RunID + `","ack":"停下了。","pace":"direct"}`
	fake.mu.Unlock()
	stopped, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "停下", "execute", "turn-s")
	if err != nil || stopped.Kind != "stop" {
		t.Fatalf("stop=%+v %v", stopped, err)
	}
	fake.mu.Lock()
	if fake.cancels != 1 || fake.pauses != 1 {
		t.Fatalf("cancels=%d pauses=%d", fake.cancels, fake.pauses)
	}
	fake.mu.Unlock()
}

func TestHubStopViaCommitmentClearsStaleRunPause(t *testing.T) {
	// Pause was recorded locally via PauseDesktopRun; stop arrives as a
	// commitment cancel (intake named the commitment, not the run cancel
	// route). Hub must still drop runPauses and note the stop reason —
	// CancelDesktopCommitment alone never did either.
	fake := &intakeSrv{
		intake:           `{"kind":"stop","commitment_id":"cmt_paused","run_id":"run_paused","ack":"已取消。","pace":"direct"}`,
		commitmentStatus: "waiting",
		commitmentWait:   "user_pause",
		commitmentRunID:  "run_paused",
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_paused"): {
			task: "export", status: "running", userID: "alice", botID: "bot_alice", runID: "run_paused", started: time.Now(),
		},
	}
	svc.runPauses.Store(runPauseKey("tenant-a", "alice", "bot_alice", "run_paused"), RunPauseState{RunID: "run_paused", Paused: true})
	if !svc.desktopRunPaused("tenant-a", "alice", "bot_alice", "run_paused", time.Now()) {
		t.Fatal("expected local pause before stop")
	}
	stopped, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "取消", "execute", "turn-stop-cmt")
	if err != nil || stopped.Kind != "stop" || !stopped.Settled {
		t.Fatalf("stop=%+v err=%v", stopped, err)
	}
	fake.mu.Lock()
	cancels := fake.commitmentCancels
	fake.mu.Unlock()
	if cancels != 1 {
		t.Fatalf("commitmentCancels=%d", cancels)
	}
	if svc.desktopRunPaused("tenant-a", "alice", "bot_alice", "run_paused", time.Now()) {
		t.Fatal("stale pause survived stop-via-commitment")
	}
	if got := svc.desktopRunRecordedReason("tenant-a", "alice", "bot_alice", "run_paused"); got != DesktopRunStopReason {
		t.Fatalf("recorded reason = %q, want %q", got, DesktopRunStopReason)
	}
}

func TestHubStopViaCommitmentResolvesActiveRunWhenIntakeOmitsRunID(t *testing.T) {
	fake := &intakeSrv{
		intake:           `{"kind":"stop","commitment_id":"cmt_paused","ack":"已取消。","pace":"direct"}`,
		commitmentStatus: "waiting",
		commitmentWait:   "user_pause",
		commitmentRunID:  "run_from_proj",
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_from_proj"): {
			task: "export", status: "running", userID: "alice", botID: "bot_alice", runID: "run_from_proj", started: time.Now(),
		},
	}
	svc.runPauses.Store(runPauseKey("tenant-a", "alice", "bot_alice", "run_from_proj"), RunPauseState{RunID: "run_from_proj", Paused: true})
	stopped, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "取消", "execute", "turn-stop-proj")
	if err != nil || stopped.Kind != "stop" || !stopped.Settled {
		t.Fatalf("stop=%+v err=%v", stopped, err)
	}
	if svc.desktopRunPaused("tenant-a", "alice", "bot_alice", "run_from_proj", time.Now()) {
		t.Fatal("stale pause survived stop that only named the commitment")
	}
}

func TestQueuedStopReleasesHeldKeyboard(t *testing.T) {
	// A stop that waited behind a busy desktop must still end the person's
	// takeover when it finally runs — otherwise the idle timer hands the
	// screen back to the bot and the just-stopped work resumes itself.
	fake := &intakeSrv{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	dUser := desktopUserForBot("alice", Bot{ID: "bot_alice", OwnerUserID: "alice"})
	svc.noteDesktopHeld("tenant-a", dUser, "bot_alice", "turn-hold")
	if !svc.personHasBotKeyboard("tenant-a", "alice", "bot_alice") {
		t.Fatal("expected keyboard held before stop")
	}
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "q-stop-hold",
		Content:         "停下",
		Kind:            "stop",
		RunID:           "run_hold",
	}); err != nil {
		t.Fatal(err)
	}
	key := desktopQueueKey("tenant-a", "alice", "bot_alice")
	svc.mu.Lock()
	items := append([]*desktopQueueItem(nil), svc.desktopQueues[key]...)
	svc.mu.Unlock()
	if err := svc.dispatchQueuedItem("tenant-a", "alice", "bot_alice", items[0]); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if svc.personHasBotKeyboard("tenant-a", "alice", "bot_alice") {
		t.Fatal("queued stop left the keyboard with the person")
	}
}

func TestQueuedStopViaCommitmentClearsStaleRunPause(t *testing.T) {
	fake := &intakeSrv{commitmentStatus: "waiting", commitmentWait: "user_pause", commitmentRunID: "run_q"}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_q"): {
			task: "export", status: "running", userID: "alice", botID: "bot_alice", runID: "run_q", started: time.Now(),
		},
	}
	svc.runPauses.Store(runPauseKey("tenant-a", "alice", "bot_alice", "run_q"), RunPauseState{RunID: "run_q", Paused: true})
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "q-stop-cmt",
		Content:         "取消",
		Kind:            "stop",
		CommitmentID:    "cmt_q",
		RunID:           "run_q",
	}); err != nil {
		t.Fatal(err)
	}
	key := desktopQueueKey("tenant-a", "alice", "bot_alice")
	svc.mu.Lock()
	items := append([]*desktopQueueItem(nil), svc.desktopQueues[key]...)
	svc.mu.Unlock()
	if len(items) != 1 {
		t.Fatalf("queued items=%d", len(items))
	}
	if err := svc.dispatchQueuedItem("tenant-a", "alice", "bot_alice", items[0]); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if svc.desktopRunPaused("tenant-a", "alice", "bot_alice", "run_q", time.Now()) {
		t.Fatal("stale pause survived queued stop-via-commitment")
	}
	if got := svc.desktopRunRecordedReason("tenant-a", "alice", "bot_alice", "run_q"); got != DesktopRunStopReason {
		t.Fatalf("recorded reason = %q, want %q", got, DesktopRunStopReason)
	}
}

func TestHubCommitmentControlWorksWithoutActiveRun(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"pause","commitment_id":"cmt_timer","ack":"已暂停定时任务。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	paused, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "暂停那个定时任务", "execute", "turn-cp")
	if err != nil || paused.Kind != "pause" || !paused.Settled {
		t.Fatalf("pause=%+v err=%v", paused, err)
	}
	fake.mu.Lock()
	if fake.commitmentPauses != 1 || fake.pauses != 0 || len(fake.posts) != 0 {
		t.Fatalf("commitmentPauses=%d runPauses=%d posts=%d", fake.commitmentPauses, fake.pauses, len(fake.posts))
	}
	fake.intake = `{"kind":"continue","commitment_id":"cmt_timer","ack":"已恢复定时任务。","pace":"direct"}`
	fake.mu.Unlock()
	resumed, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "恢复那个定时任务", "execute", "turn-cr")
	if err != nil || resumed.Kind != "continue" || !resumed.Settled {
		t.Fatalf("resume=%+v err=%v", resumed, err)
	}
	fake.mu.Lock()
	if fake.commitmentResumes != 1 || fake.resumes != 0 || len(fake.posts) != 0 {
		t.Fatalf("commitmentResumes=%d runResumes=%d posts=%d", fake.commitmentResumes, fake.resumes, len(fake.posts))
	}
	fake.intake = `{"kind":"stop","commitment_id":"cmt_timer","ack":"已取消定时任务。","pace":"direct"}`
	fake.mu.Unlock()
	stopped, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "取消那个定时任务", "execute", "turn-cc")
	if err != nil || stopped.Kind != "stop" || !stopped.Settled {
		t.Fatalf("stop=%+v err=%v", stopped, err)
	}
	fake.mu.Lock()
	if fake.commitmentCancels != 1 || fake.cancels != 0 || len(fake.posts) != 0 {
		t.Fatalf("commitmentCancels=%d runCancels=%d posts=%d", fake.commitmentCancels, fake.cancels, len(fake.posts))
	}
	fake.mu.Unlock()
}

func TestHubCommitmentControlFailureDoesNotBecomeNewTask(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"pause","commitment_id":"cmt_timer","ack":"已暂停。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/api/v1/commitments/") && strings.HasSuffix(r.URL.Path, "/pause") {
			http.Error(w, "pause broken", http.StatusInternalServerError)
			return
		}
		fake.handle(w, r)
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "暂停那个定时任务", "execute", "turn-cf")
	if err == nil {
		t.Fatalf("failed commitment control unexpectedly succeeded: %+v", adm)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 0 {
		t.Fatalf("failed control became a new task: posts=%v", fake.posts)
	}
}

func TestHubCommitmentSupplementWithoutRunDoesNotStartNewTask(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"supplement","commitment_id":"cmt_timer","instruction":"改成只统计本月","ack":"已记下，只统计本月。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "改成只统计本月", "execute", "turn-cs")
	if err != nil || adm.Kind != "supplement" || !adm.Settled || adm.RunID != "" {
		t.Fatalf("supplement=%+v err=%v", adm, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 0 || len(fake.supps) != 0 || len(fake.commitmentAnswers) != 0 {
		t.Fatalf("posts=%v supps=%v answers=%v", fake.posts, fake.supps, fake.commitmentAnswers)
	}
}

func TestHubCommitmentUserInputAnswerWithoutRunDoesNotStartNewTask(t *testing.T) {
	fake := &intakeSrv{
		intake:         `{"kind":"reply","commitment_id":"cmt_question","ack":"收到，我继续。","told":"收到，我继续。","pace":"direct"}`,
		commitmentWait: "user_input",
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "发给老王", "execute", "turn-ca")
	if err != nil || adm.Kind != "reply" || !adm.Settled || adm.RunID != "" {
		t.Fatalf("answer=%+v err=%v", adm, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 0 || len(fake.commitmentAnswers) != 1 || !strings.Contains(fake.commitmentAnswers[0], "发给老王") {
		t.Fatalf("posts=%v answers=%v", fake.posts, fake.commitmentAnswers)
	}
}

func TestHubCommitmentContinueAnswersUserInputWaitBeforeResume(t *testing.T) {
	fake := &intakeSrv{
		intake:         `{"kind":"continue","commitment_id":"cmt_question","ack":"继续处理。","pace":"direct"}`,
		commitmentWait: "user_input",
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "就选第一个方案", "execute", "turn-cc")
	if err != nil || adm.Kind != "continue" || !adm.Settled || adm.RunID != "" {
		t.Fatalf("continue=%+v err=%v", adm, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.commitmentAnswers) != 1 || !strings.Contains(fake.commitmentAnswers[0], "就选第一个方案") || fake.commitmentResumes != 0 || len(fake.posts) != 0 {
		t.Fatalf("answers=%v resumes=%d posts=%v", fake.commitmentAnswers, fake.commitmentResumes, fake.posts)
	}
}

func TestHubPauseUnsupportedDoesNotCancel(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"new","instruction":"导出","ack":"导出。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pause") {
			http.NotFound(w, r)
			return
		}
		fake.handle(w, r)
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	first, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "导出", "execute", "turn-a")
	if err != nil {
		t.Fatal(err)
	}
	// The run read that distinguishes "no pause route" from "no such run"
	// is the same /runs/ handler, which answers running.
	fake.mu.Lock()
	fake.intake = `{"kind":"pause","run_id":"` + first.RunID + `","ack":"先按住。","pace":"direct"}`
	fake.mu.Unlock()
	paused, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "先按住", "execute", "turn-p")
	if err != nil || paused.Kind != "pause" {
		t.Fatalf("pause=%+v %v", paused, err)
	}
	fake.mu.Lock()
	if fake.cancels != 0 {
		t.Fatalf("unsupported pause cancelled the run")
	}
	fake.mu.Unlock()
}

func TestHubHoldsWhileThePersonHasTheKeyboard(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"new","instruction":"下一件","ack":"等你交还。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	held, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "下一件", "execute", "turn-h")
	if err != nil || !held.Queued || !held.Held {
		t.Fatalf("held=%+v %v", held, err)
	}
	if !strings.HasPrefix(held.Ack, desktopHeldAck) || !strings.Contains(held.Ack, "等你交还。") {
		t.Fatalf("held ack must say the desktop is waiting for the person, got %q", held.Ack)
	}
	fake.mu.Lock()
	if len(fake.posts) != 0 {
		t.Fatalf("posted while the person has the keyboard: %d", len(fake.posts))
	}
	fake.mu.Unlock()
	view := svc.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "turn-h")
	if view.State != "held" || !view.Held || view.Position != 1 {
		t.Fatalf("view=%+v", view)
	}
	back, err := svc.AdmitDesktopMessageAct(context.Background(), "tenant-a", "alice", "bot_alice", "交还后继续", "execute", "turn-r", "", "return")
	if err != nil || back.RunID == "" {
		t.Fatalf("return=%+v %v", back, err)
	}
	if svc.personHasBotKeyboard("tenant-a", "alice", "bot_alice") {
		t.Fatal("return left the keyboard with the person")
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	joined := strings.Join(fake.posts, "\n")
	if !strings.Contains(joined, "交还后继续") {
		t.Fatalf("交还 did not start the continuation: %v", fake.posts)
	}
	// The held message does not become a second execution beside the
	// continuation. It folds into the continuation's run as a supplement:
	// one handoff, one piece of work, everything the person typed while they
	// waited is input to it.
	if strings.Contains(joined, "下一件") {
		t.Fatalf("held message started a parallel execution: %v", fake.posts)
	}
	supps := strings.Join(fake.supps, "\n")
	if !strings.Contains(supps, "下一件") {
		t.Fatalf("held message did not fold into the continuation: supps=%v", fake.supps)
	}
}

func TestHubHoldKeepsTheDecidedOrder(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"new","instruction":"目标：一份周报\n完成标准：老王收到文件","ack":"等你交还。","pace":"direct","phase":"execute"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	held, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "发给老王", "execute", "turn-spec")
	if err != nil || !held.Queued || !held.Held {
		t.Fatalf("held=%+v %v", held, err)
	}
	if _, err := svc.AdmitDesktopMessageAct(context.Background(), "tenant-a", "alice", "bot_alice", "交还", "execute", "turn-back", "", "return"); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	// The held message folds into the continuation's run as a supplement,
	// and the fold must carry the decided instruction — not just the raw
	// words — or the merge would lose what the intake had already decided.
	supps := strings.Join(fake.supps, "\n")
	if !strings.Contains(supps, "完成标准：老王收到文件") {
		t.Fatalf("held fold lost the decided order: supps=%v posts=%v", fake.supps, fake.posts)
	}
}

// A handoff left unanswered past the abandonment ceiling is a dead pause,
// not a live one: the next independent task is the person's real intent, so
// it starts instead of queueing behind a prompt nobody is answering.
func TestHubStaleKeyboardHoldDoesNotBlockANewTask(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"new","instruction":"下一件","ack":"这就去。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	now := time.Now()
	svc.Now = func() time.Time { return now }
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	// Twenty-one minutes later the person never handed the desktop back:
	// the login/payment prompt belongs to a task they walked away from.
	now = now.Add(desktopKeyboardHandoffMax + time.Minute)
	admission, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "下一件", "execute", "turn-stale")
	if err != nil {
		t.Fatal(err)
	}
	if admission.Held || admission.Queued {
		t.Fatalf("stale handoff still held the message: %+v", admission)
	}
	if svc.personHasBotKeyboard("tenant-a", "alice", "bot_alice") {
		t.Fatal("stale hold was not voided")
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) == 0 {
		t.Fatal("new task did not start once the stale hold was voided")
	}
}

// The production deadlock: a message held behind a fresh handoff must start
// on its own once that handoff ages out — the person never pressed 交还 and
// the queue patrol is the only thing still looking at it.
func TestHubHeldMessageStartsAfterTheHoldAgesOut(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"new","instruction":"下一件","ack":"这就去。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	now := time.Now()
	svc.Now = func() time.Time { return now }
	if err := svc.HoldDesktop(context.Background(), "tenant-a", "alice", "inst_alice"); err != nil {
		t.Fatal(err)
	}
	held, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "下一件", "execute", "turn-aged")
	if err != nil || !held.Held {
		t.Fatalf("held=%+v %v", held, err)
	}
	fake.mu.Lock()
	if len(fake.posts) != 0 {
		t.Fatalf("posted while the handoff was fresh: %d", len(fake.posts))
	}
	fake.mu.Unlock()
	now = now.Add(desktopKeyboardHandoffMax + time.Minute)
	svc.drainDesktopQueue("tenant-a", "alice", "bot_alice")
	deadline := time.Now().Add(2 * time.Second)
	for {
		fake.mu.Lock()
		posted := len(fake.posts)
		fake.mu.Unlock()
		if posted > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("held message never started after the hold aged out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestHubQueueDrainsWhenASlotFrees(t *testing.T) {
	fake := &intakeSrv{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.BotParallelRuns = 1
	svc.queueDrainOff = true
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "turn-q",
		Content:         "排队的那件",
		Phase:           "execute",
		Kind:            "new",
		Instruction:     "排队的那件",
	}); err != nil {
		t.Fatal(err)
	}
	svc.drainDesktopQueue("tenant-a", "alice", "bot_alice")
	fake.mu.Lock()
	if len(fake.posts) != 1 || !strings.Contains(fake.posts[0], "排队的那件") {
		t.Fatalf("posts=%v", fake.posts)
	}
	fake.mu.Unlock()
	view := svc.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "turn-q")
	if view.State != "running" || view.RunID == "" {
		t.Fatalf("view=%+v", view)
	}
	raw, _ := json.Marshal(view)
	if !strings.Contains(string(raw), `"state":"running"`) {
		t.Fatalf("json=%s", raw)
	}
}

// A bot created with desktop_mode=none tells the intake its real surface
// (no_desktop), and the posted turn keeps the same marker. Without the
// first, a rewritten instruction can order a desktop the bot does not
// have; without the second, MaClawSrv still gates and prompts for one.
func TestHubNoDesktopBotMarksTheIntakeAndTheMessage(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"new","instruction":"查北京天气","ack":"我去查。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv,
		Bot{ID: "bot_none", Name: "no-pc", InstanceID: "inst_alice", OwnerUserID: "alice", DesktopMode: desktop.BotDesktopModeNone})
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_none", "北京天气", "execute", "turn-none")
	if err != nil || adm.RunID == "" {
		t.Fatalf("adm=%+v %v", adm, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.intakes) != 1 || !strings.Contains(fake.intakes[0], `"no_desktop":true`) {
		t.Fatalf("intake bodies=%v", fake.intakes)
	}
	if len(fake.posts) != 1 {
		t.Fatalf("posts=%v", fake.posts)
	}
	post := fake.posts[0]
	if !strings.Contains(post, `"bot_desktop":"none"`) || strings.Contains(post, "computer_helper") {
		t.Fatalf("post body=%s", post)
	}
}

func TestHubContinueOnlyWhileARunIsLive(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"continue","run_id":"run_missing","ack":"接着。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	// A bare "继续" naming a run that is no longer live must settle honestly
	// instead of opening a bogus task named "继续".
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "继续", "execute", "turn-c")
	if err != nil || !adm.Settled || adm.RunID != "" || adm.Reply.Text != desktopbot.NothingRunningReply() || adm.Reply.SendToUser != desktopbot.NothingRunningReply() {
		t.Fatalf("bare continue with no run = %+v %v", adm, err)
	}
	fake.mu.Lock()
	if len(fake.posts) != 0 {
		t.Fatalf("bare continue should not start a task, posts=%v", fake.posts)
	}
	fake.mu.Unlock()
}

func TestHubSpecQuestionDoesNotStartARun(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"ask","instruction":"周报，收件人未定","ack":"发给谁？","told":"发给谁？","pace":"ask","phase":"plan","spec":true}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	asked, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "做一份周报", "", "turn-spec")
	if err != nil || asked.Kind != "ask" || asked.RunID != "" || asked.Reply.Text != "发给谁？" || !asked.Settled {
		t.Fatalf("ask = %+v %v", asked, err)
	}
	fake.mu.Lock()
	if len(fake.posts) != 0 {
		t.Fatalf("a specifying question started a run: %v", fake.posts)
	}
	fake.intake = `{"kind":"new","instruction":"把表格做成周报发给老王","ack":"我做成周报发给老王。","pace":"direct","phase":"execute","spec":true}`
	fake.mu.Unlock()
	ran, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "发给老王", "", "turn-go")
	if err != nil || ran.RunID == "" || ran.Kind == "ask" {
		t.Fatalf("settled = %+v %v", ran, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.posts) != 1 || !strings.Contains(fake.posts[0], "把表格做成周报发给老王") || strings.Contains(fake.posts[0], `"bot_phase":"plan"`) {
		t.Fatalf("posts=%v", fake.posts)
	}
}

func TestSteerPauseFailureSurfacesErrorInsteadOfClaimingPaused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
			_, _ = w.Write([]byte(`{"kind":"pause","run_id":"run_live","ack":"Paused.","pace":"direct"}`))
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/runs/run_live/pause"):
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"upstream failed"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_live"): {
			runID: "run_live", botID: "bot_alice", task: "long job", status: "running", started: time.Now(),
		},
	}

	_, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "pause it", "execute", "turn-pause-err")
	if err == nil {
		t.Fatal("expected pause failure to surface error instead of claiming task was paused")
	}
}

func TestSupplementDesktopRunForwardsUnadmittedLiveRunAndRejectsForeignOrTerminal(t *testing.T) {
	var supplemented []string
	runStatus := "running"
	runBotID := "bot_alice"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs/run_timer"):
			_, _ = w.Write([]byte(`{"id":"run_timer","status":"` + runStatus + `","metadata":{"bot_id":"` + runBotID + `"}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/runs/run_timer/supplement"):
			body, _ := io.ReadAll(r.Body)
			supplemented = append(supplemented, string(body))
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	// Note: svc.desktopAdmits does NOT contain run_timer (simulating a timer run or post-Hub-restart run).

	if _, err := svc.SupplementDesktopRun(context.Background(), "tenant-a", "alice", "bot_alice", "run_timer", "also attach CSV"); err != nil {
		t.Fatalf("SupplementDesktopRun unadmitted live run failed: %v", err)
	}
	if len(supplemented) != 1 || !strings.Contains(supplemented[0], "also attach CSV") {
		t.Fatalf("supplemented = %v, want 1 payload with also attach CSV", supplemented)
	}

	// Foreign bot_id must be rejected with ErrNotFound.
	runBotID = "bot_other"
	if _, err := svc.SupplementDesktopRun(context.Background(), "tenant-a", "alice", "bot_alice", "run_timer", "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign bot err = %v, want ErrNotFound", err)
	}

	// Terminal run must be rejected with ErrNotFound.
	runBotID = "bot_alice"
	runStatus = "succeeded"
	if _, err := svc.SupplementDesktopRun(context.Background(), "tenant-a", "alice", "bot_alice", "run_timer", "too late"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("terminal run err = %v, want ErrNotFound", err)
	}
}

func TestSteerSupplementFallsThroughToWaitingCommitmentWhenRunSupplementFails(t *testing.T) {
	var answeredBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
			_, _ = w.Write([]byte(`{"kind":"supplement","run_id":"run_ended","commitment_id":"cmt_wait","instruction":"Use staging","ack":"Got it, using staging.","pace":"direct"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/runs/run_ended/supplement"):
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"run already ended"}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs/run_ended"):
			_, _ = w.Write([]byte(`{"id":"run_ended","status":"succeeded","metadata":{"bot_id":"bot_alice"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/commitments/cmt_wait"):
			_, _ = w.Write([]byte(`{"id":"cmt_wait","bot_id":"bot_alice","instance_id":"inst_alice","title":"Deploy","status":"waiting","wait_reason":"user_input","active_run_id":"run_ended"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/commitments/cmt_wait/answers"):
			body, _ := io.ReadAll(r.Body)
			answeredBody = string(body)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)

	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "Use staging", "execute", "turn-supp-cmt")
	if err != nil {
		t.Fatalf("AdmitDesktopMessage failed: %v", err)
	}
	if !adm.Settled || adm.CommitmentID != "cmt_wait" {
		t.Fatalf("admit = %+v, want settled with commitment cmt_wait", adm)
	}
	if !strings.Contains(answeredBody, "Use staging") {
		t.Fatalf("waiting commitment was not answered on supplement fallthrough, body=%q", answeredBody)
	}
}

func TestSteerContinueAnswerTransientSupplementDoesNotSettleAsContinued(t *testing.T) {
	var supplemented int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
			_, _ = w.Write([]byte(`{"kind":"continue","run_id":"run_ask","instruction":"","ack":"好。","pace":"direct","reason":"answer to a question"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/runs/run_ask/supplement"):
			supplemented++
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"upstream"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/runs/run_ask/resume"):
			t.Fatal("resume must not run after a failed answer supplement")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_ask"): {
			runID: "run_ask", botID: "bot_alice", task: "ask", status: "running", started: time.Now(),
		},
	}
	adm, err := svc.AdmitDesktopMessageAct(context.Background(), "tenant-a", "alice", "bot_alice", "确认", "execute", "turn-ans-502", "", "")
	if err == nil {
		t.Fatal("expected transient answer-supplement failure to surface")
	}
	if adm.Settled {
		t.Fatalf("settled as continued while the answer never reached the run: %+v", adm)
	}
	if supplemented != 1 {
		t.Fatalf("supplement calls = %d, want 1", supplemented)
	}
}

func TestSteerSupplementTransientFailureDoesNotOpenNewTask(t *testing.T) {
	var posts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
			_, _ = w.Write([]byte(`{"kind":"supplement","run_id":"run_live","instruction":"只要前五条","ack":"好。","pace":"direct"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/runs/run_live/supplement"):
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"upstream"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			posts++
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"async":true,"run":{"id":"run_dup"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_live"): {
			runID: "run_live", botID: "bot_alice", task: "long", status: "running", started: time.Now(),
		},
	}
	_, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "只要前五条", "execute", "turn-supp-502")
	if err == nil {
		t.Fatal("expected transient supplement failure to surface")
	}
	if posts != 0 {
		t.Fatalf("transient supplement failure opened %d new task(s)", posts)
	}
}

func TestSteerContinueResumesPausedRunOnInProgressCommitment(t *testing.T) {
	var resumed bool
	var supplemented bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
			_, _ = w.Write([]byte(`{"kind":"continue","run_id":"run_paused","commitment_id":"cmt_live","instruction":"focus on page 2","ack":"Resuming now.","pace":"direct"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/commitments/cmt_live"):
			_, _ = w.Write([]byte(`{"id":"cmt_live","bot_id":"bot_alice","instance_id":"inst_alice","title":"Report","status":"in_progress","active_run_id":"run_paused"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/runs/run_paused/supplement"):
			supplemented = true
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/runs/run_paused/resume"):
			resumed = true
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_paused"): {
			runID: "run_paused", botID: "bot_alice", task: "Report", status: "running", started: time.Now(),
		},
	}
	svc.runPauses.Store(runPauseKey("tenant-a", "alice", "bot_alice", "run_paused"), RunPauseState{RunID: "run_paused", Paused: true})

	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "continue, focus on page 2", "execute", "turn-cont-cmt")
	if err != nil {
		t.Fatalf("AdmitDesktopMessage failed: %v", err)
	}
	if !adm.Settled || !resumed || !supplemented {
		t.Fatalf("admit=%+v resumed=%v supplemented=%v, want settled+resumed+supplemented", adm, resumed, supplemented)
	}
}

func TestPendingDesktopAnswerMatchesInstanceShadowCommitment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/commitments"):
			// Shadow commitment stamped with instance_id as bot_id.
			_, _ = w.Write([]byte(`{"items":[{"id":"cmt_shadow","bot_id":"inst_alice","instance_id":"inst_alice","title":"Deploy","status":"waiting","wait_reason":"user_input","open_question":"Staging or prod?"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)

	got := svc.pendingDesktopAnswer(context.Background(), desktopSteerRequest{
		TenantID:   "tenant-a",
		UserID:     "alice",
		BotID:      "bot_alice",
		InstanceID: "inst_alice",
	})
	if got == nil || got.ID != "cmt_shadow" || got.OpenQuestion != "Staging or prod?" {
		t.Fatalf("pendingDesktopAnswer(shadow commitment) = %+v, want cmt_shadow", got)
	}
}

func TestSteerContinueOnPausedCommitmentDeliversExtraAndClearsRunPause(t *testing.T) {
	var resumedCommitment bool
	var supplementedRun bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
			_, _ = w.Write([]byte(`{"kind":"continue","run_id":"run_paused","commitment_id":"cmt_paused","instruction":"also export CSV","ack":"Resuming and exporting CSV.","pace":"direct"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/commitments/cmt_paused"):
			_, _ = w.Write([]byte(`{"id":"cmt_paused","bot_id":"bot_alice","instance_id":"inst_alice","title":"Report","status":"waiting","wait_reason":"user_pause","active_run_id":"run_paused"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/runs/run_paused/supplement"):
			supplementedRun = true
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/commitments/cmt_paused/resume"):
			resumedCommitment = true
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_paused"): {
			runID: "run_paused", botID: "bot_alice", task: "Report", status: "running", started: time.Now(),
		},
	}
	svc.runPauses.Store(runPauseKey("tenant-a", "alice", "bot_alice", "run_paused"), RunPauseState{RunID: "run_paused", Paused: true})

	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "continue, also export CSV", "execute", "turn-cont-paused-cmt")
	if err != nil {
		t.Fatalf("AdmitDesktopMessage failed: %v", err)
	}
	if !adm.Settled || !resumedCommitment || !supplementedRun {
		t.Fatalf("admit=%+v resumed=%v supplemented=%v, want settled+resumed+supplemented", adm, resumedCommitment, supplementedRun)
	}
	if svc.desktopRunPaused("tenant-a", "alice", "bot_alice", "run_paused", time.Now()) {
		t.Fatal("stale runPauses entry was not cleared after resuming paused commitment")
	}
}

func TestHubIntakeChangeTargetingScheduledRunCancelsAndStartsFresh(t *testing.T) {
	fake := &intakeSrv{
		intake: `{"kind":"change","run_id":"run_sched_old","run_origin":"schedule","commitment_id":"commitment_schedule_task_1","instruction":"【改变做法】改用 C++ 开发贪吃蛇","ack":"好的，我改用 C++ 来开发这个贪吃蛇游戏。","pace":"direct"}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_sched_old"): {
			runID: "run_sched_old", botID: "bot_alice", task: "跟进本机 MCP 上的贪吃蛇开发任务", status: "running", started: time.Now(),
		},
	}

	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "使用c++开发", "execute", "turn-change-sched")
	if err != nil {
		t.Fatalf("AdmitDesktopMessage failed: %v", err)
	}
	fake.mu.Lock()
	supps := len(fake.supps)
	cancels := fake.cancels
	posts := append([]string(nil), fake.posts...)
	fake.mu.Unlock()
	if supps != 0 {
		t.Fatalf("change targeting scheduled run must not supplement the old scheduled run, got supps=%d", supps)
	}
	if cancels != 1 {
		t.Fatalf("expected obsolete scheduled run to be cancelled once, got cancels=%d", cancels)
	}
	if len(posts) != 1 {
		t.Fatalf("expected one fresh interactive run post, got %d (%v)", len(posts), posts)
	}
	if !strings.Contains(posts[0], "改用 C++ 开发贪吃蛇") || strings.Contains(posts[0], "【改变做法】") {
		t.Fatalf("fresh interactive run content unexpected: %s", posts[0])
	}
	if adm.RunID != "run_turn" || adm.Kind != "new" {
		t.Fatalf("expected fresh run admission, got %+v", adm)
	}
}
