package botmgmt

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// lifeSrv is a MaClawSrv stand-in whose runs finish when the test says so,
// and whose message posts get distinct run ids.
type lifeSrv struct {
	turnKeySrv
	mu         sync.Mutex
	intake     string
	delay      time.Duration
	readStatus int
	posts      []string
	cancels    []string
	supps      []string
}

func (s *lifeSrv) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake"):
		s.mu.Lock()
		body, delay := s.intake, s.delay
		s.mu.Unlock()
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		if body == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/supplement"):
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.supps = append(s.supps, r.URL.Path+" "+string(raw))
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"accepted":true,"state":"queued"}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
		s.mu.Lock()
		s.cancels = append(s.cancels, r.URL.Path)
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"cancelled"}`))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
		raw, _ := io.ReadAll(r.Body)
		var body struct {
			ClientMessageID string `json:"client_message_id"`
			Content         string `json:"content"`
		}
		_ = json.Unmarshal(raw, &body)
		s.mu.Lock()
		s.posts = append(s.posts, body.Content+"|"+body.ClientMessageID)
		s.mu.Unlock()
		runID := "run_" + body.ClientMessageID
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"async":true,"run":{"id":"` + runID + `","status":"running"}}`))
	case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs/"):
		s.mu.Lock()
		status, content, readStatus := s.status, s.content, s.readStatus
		s.mu.Unlock()
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if readStatus != 0 {
			w.WriteHeader(readStatus)
			_, _ = w.Write([]byte(`{"message":"run read failed"}`))
			return
		}
		if status == "" {
			status = "running"
		}
		if status == "running" {
			_, _ = w.Write([]byte(`{"id":"` + id + `","status":"running"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + id + `","status":"` + status + `","desktop_ready":true,"message":{"content":"` + content + `"}}`))
	default:
		s.handler(w, r)
	}
}

func (s *lifeSrv) posted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.posts...)
}

func waitPosts(t *testing.T, fake *lifeSrv, n int) []string {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		got := fake.posted()
		if len(got) >= n {
			return got
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("posts = %v, want %d", fake.posted(), n)
	return nil
}

func TestParkedMessageStartsWhenASlotFrees(t *testing.T) {
	fake := &lifeSrv{intake: `{"kind":"new","instruction":"","ack":"先记着。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.BotParallelRuns = 1
	svc.queueDrainOff = true
	first, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开报表", "execute", "turn-a")
	if err != nil || first.RunID != "run_turn-a" || first.Queued {
		t.Fatalf("first = %+v %v", first, err)
	}
	parked, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "再开一个", "execute", "turn-b")
	if err != nil || !parked.Queued || parked.Held || parked.Position != 1 {
		t.Fatalf("parked = %+v %v", parked, err)
	}
	if len(fake.posted()) != 1 {
		t.Fatalf("posted while full: %v", fake.posted())
	}
	fake.mu.Lock()
	fake.status = "succeeded"
	fake.content = "报表好了"
	fake.mu.Unlock()
	got := waitPosts(t, fake, 2)
	if !strings.Contains(got[1], "再开一个") {
		t.Fatalf("slot did not start the parked message: %v", got)
	}
	// The post lands before the queue record shows the new run: poll the
	// view instead of catching the start mid-flight.
	deadline := time.Now().Add(2 * time.Second)
	for {
		view := svc.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "turn-b")
		if (view.State == "running" || view.State == "done") && view.RunID != "" {
			break
		}
		if view.State == "missing" {
			t.Fatalf("started message vanished from the queue view")
		}
		if time.Now().After(deadline) {
			t.Fatalf("after start view = %+v", view)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSupplementAppliesToTheRunningRunOnly(t *testing.T) {
	fake := &lifeSrv{intake: `{"kind":"new","instruction":"导出订单","ack":"导出。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.BotParallelRuns = 3
	svc.queueDrainOff = true
	first, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "导出订单", "execute", "turn-a")
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "另写一封信", "execute", "turn-b")
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.intake = `{"kind":"supplement","run_id":"` + first.RunID + `","instruction":"只要前五条","ack":"好，只留前五条。","pace":"direct"}`
	fake.mu.Unlock()
	got, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "只要前五条", "execute", "turn-s")
	if err != nil || got.Kind != "supplement" || got.RunID != first.RunID {
		t.Fatalf("supplement = %+v %v", got, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.supps) != 1 || !strings.Contains(fake.supps[0], first.RunID) || !strings.Contains(fake.supps[0], "只要前五条") || strings.Contains(fake.supps[0], "run_turn-b") {
		t.Fatalf("supps = %v", fake.supps)
	}
	if len(fake.posts) != 2 {
		t.Fatalf("supplement started a run: %v", fake.posts)
	}
}

func TestStopCancelsOnlyTheTargetRun(t *testing.T) {
	fake := &lifeSrv{intake: `{"kind":"new","instruction":"","ack":"开始。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.BotParallelRuns = 3
	svc.queueDrainOff = true
	first, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "导出订单", "execute", "turn-a")
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "另写一封信", "execute", "turn-b")
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.intake = `{"kind":"stop","run_id":"` + first.RunID + `","ack":"停下导出。","pace":"direct"}`
	fake.mu.Unlock()
	stopped, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "停下导出", "execute", "turn-stop")
	if err != nil || stopped.Kind != "stop" || stopped.RunID != first.RunID {
		t.Fatalf("stop = %+v %v", stopped, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.cancels) != 1 || !strings.Contains(fake.cancels[0], first.RunID) || strings.Contains(fake.cancels[0], second.RunID) {
		t.Fatalf("cancels = %v, first=%s second=%s", fake.cancels, first.RunID, second.RunID)
	}
}

// The decision never arrived, so the words are settled locally. A request
// that names work is started: dropping it loses the request outright, and
// on 2026-12-12 that is what happened on hub3 for a person who asked for
// a Flutter game with 3D.
func TestIntakeTimeoutBecomesANewTaskOfTheUsersWords(t *testing.T) {
	prev := desktopIntakeBudget
	desktopIntakeBudget = 40 * time.Millisecond
	t.Cleanup(func() { desktopIntakeBudget = prev })
	fake := &lifeSrv{intake: `{"kind":"stop","run_id":"run_x","ack":"停","pace":"direct"}`, delay: time.Second}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.queueDrainOff = true
	start := time.Now()
	got, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开报表", "", "turn-t")
	if err != nil || got.Kind != "new" || got.RunID == "" || time.Since(start) > time.Second {
		t.Fatalf("timeout = %+v %v after %v", got, err, time.Since(start))
	}
	posts := fake.posted()
	if len(posts) != 1 || !strings.Contains(posts[0], "打开报表") {
		t.Fatalf("the request was dropped instead of started: %v", posts)
	}
}

func TestParkedQueueSurvivesRestartAndStaysBounded(t *testing.T) {
	fake := &lifeSrv{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.queueDrainOff = true
	past := time.Now().Add(-7 * time.Hour)
	svc.Now = func() time.Time { return past }
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "turn-old", Content: "过期的那件", Phase: "execute", Kind: "new", Instruction: "过期的那件", ContinueSession: "bot_alice#thread-old",
	}); err != nil {
		t.Fatal(err)
	}
	svc.Now = func() time.Time { return time.Now() }
	if view := svc.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "turn-old"); view.State != "gave_up" || view.Outcome != desktopQueueExpiredOutcome {
		t.Fatalf("expired view = %+v", view)
	}
	for i := 0; i < desktopQueueMax; i++ {
		if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
			ClientMessageID: "turn-n" + itoaLife(i),
			Content:         "第" + itoaLife(i) + "件",
			Phase:           "execute",
			Kind:            "new",
			Instruction:     "第" + itoaLife(i) + "件",
		}); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "turn-overflow", Content: "装不下", Phase: "execute", Kind: "new", Instruction: "装不下",
	}); err != ErrDesktopQueueFull {
		t.Fatalf("overflow err = %v", err)
	}
	restarted := NewService(svc.System)
	restarted.HTTP = srv.Client()
	restarted.queueDrainOff = true
	restarted.BotParallelRuns = desktopQueueMax
	restarted.Desktop = svc.Desktop
	restarted.admitPollInterval = svc.admitPollInterval
	restarted.admitReadyGrace = svc.admitReadyGrace
	view := restarted.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "turn-n0")
	if view.State != "queued" || view.Position != 1 {
		t.Fatalf("after restart view = %+v", view)
	}
	if got := restarted.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "turn-old"); got.State != "gave_up" || got.Outcome != desktopQueueExpiredOutcome {
		t.Fatalf("expired row did not survive restart as a visible outcome: %+v", got)
	}
	pending, err := restarted.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	foundOutcome := false
	for _, item := range pending {
		if item.RunID == "turn-old" && item.ClientMessageID == "turn-old" && item.Session == "bot_alice#thread-old" && item.Reply.Text == desktopQueueExpiredOutcome {
			foundOutcome = true
		}
	}
	if !foundOutcome {
		t.Fatalf("expired outcome missing from deliveries: %#v", pending)
	}
	if err := restarted.AckDesktopTask(context.Background(), "tenant-a", "alice", "bot_alice", "turn-old"); err != nil {
		t.Fatal(err)
	}
	if got := restarted.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "turn-old"); got.State != "missing" {
		t.Fatalf("acked outcome should be retired: %+v", got)
	}
	restarted.drainDesktopQueue("tenant-a", "alice", "bot_alice")
	posts := fake.posted()
	if len(posts) != desktopQueueMax || !strings.Contains(posts[0], "第0件") {
		t.Fatalf("drained posts = %v", posts)
	}
}

func TestInteractiveQueuedIntentExpiresBeforeHubStartedWork(t *testing.T) {
	fake := &lifeSrv{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	base := time.Now()
	svc.Now = func() time.Time { return base }
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "desktop-bot-user-stale", Content: "用户的即时指令", Phase: "execute", Kind: "new", Instruction: "用户的即时指令",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "xdel-server-work", Content: "服务端续跑", Phase: "execute", Kind: "new", Instruction: "服务端续跑",
	}); err != nil {
		t.Fatal(err)
	}
	base = base.Add(desktopInteractiveQueueTTL + time.Minute)
	if got := svc.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "desktop-bot-user-stale"); got.State != "gave_up" || got.Outcome != desktopQueueExpiredOutcome {
		t.Fatalf("interactive stale view = %+v", got)
	}
	if got := svc.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "xdel-server-work"); got.State != "queued" {
		t.Fatalf("server-started work used the interactive TTL: %+v", got)
	}
}

func TestWatcherPermanentReadFailureSettlesAndFreesCapacity(t *testing.T) {
	fake := &lifeSrv{intake: `{"kind":"new","instruction":"","ack":"开始。","pace":"direct"}`, readStatus: http.StatusNotFound}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.BotParallelRuns = 1
	svc.queueDrainOff = true
	first, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开报表", "execute", "turn-lost")
	if err != nil || first.RunID == "" {
		t.Fatalf("first = %+v %v", first, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	var pending []DesktopTaskDelivery
	for time.Now().Before(deadline) {
		pending, err = svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatalf("lost run pending = %#v", pending)
	}
	got := pending[0]
	if got.RunID != first.RunID || got.ClientMessageID != "turn-lost" || got.Status != "failed" || !strings.Contains(got.Error, "不存在") || !strings.Contains(got.Reply.Text, "不存在") {
		t.Fatalf("lost run delivery = %#v", got)
	}
	second, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "再试一次", "execute", "turn-after-lost")
	if err != nil {
		t.Fatalf("capacity stayed occupied after the terminal read failure: %v", err)
	}
	if second.Queued || second.RunID == "" {
		t.Fatalf("second admission did not get the released slot: %+v", second)
	}
}

func TestWatcherUnseenRunEventuallySettlesInsteadOfHoldingCapacity(t *testing.T) {
	prev := desktopRunUnseenFailAfter
	desktopRunUnseenFailAfter = 35 * time.Millisecond
	t.Cleanup(func() { desktopRunUnseenFailAfter = prev })
	fake := &lifeSrv{intake: `{"kind":"new","instruction":"","ack":"开始。","pace":"direct"}`, readStatus: http.StatusBadGateway}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.BotParallelRuns = 1
	svc.queueDrainOff = true
	first, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "打开报表", "execute", "turn-unseen")
	if err != nil || first.RunID == "" {
		t.Fatalf("first = %+v %v", first, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		pending, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 1 {
			if pending[0].Status != "failed" || !strings.Contains(pending[0].Error, "长时间不可达") {
				t.Fatalf("unseen delivery = %#v", pending[0])
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("unreadable run did not reach a terminal delivery")
}

func TestStartedQueueRecordDoesNotExpireBackIntoGaveUp(t *testing.T) {
	svc := NewService(&memSettings{})
	svc.Now = func() time.Time { return time.Now().Add(-2 * time.Hour) }
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "desktop-bot-started", Content: "已经开始的事", Phase: "execute", Kind: "new", Instruction: "已经开始的事",
	}); err != nil {
		t.Fatal(err)
	}
	key := desktopQueueKey("tenant-a", "alice", "bot_alice")
	svc.mu.Lock()
	item := svc.desktopQueues[key][0]
	item.State = "running"
	item.RunID = "run_started"
	svc.mu.Unlock()
	svc.Now = time.Now
	if got := svc.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "desktop-bot-started"); got.State != "running" || got.RunID != "run_started" {
		t.Fatalf("started row expired into a waiting outcome: %+v", got)
	}
}

func itoaLife(n int) string {
	if n == 0 {
		return "0"
	}
	var d [8]byte
	i := len(d)
	for n > 0 {
		i--
		d[i] = byte('0' + n%10)
		n /= 10
	}
	return string(d[i:])
}

func TestPendingDeliveriesExpiresInteractiveQueueIntent(t *testing.T) {
	fake := &lifeSrv{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.queueDrainOff = true
	base := time.Now()
	svc.Now = func() time.Time { return base }
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "desktop-bot-pending-expiry",
		Content:         "别拖太久",
		Phase:           "execute",
		Kind:            "new",
		Instruction:     "别拖太久",
		ContinueSession: "bot_alice#thread-expiry",
	}); err != nil {
		t.Fatal(err)
	}
	base = base.Add(desktopInteractiveQueueTTL + time.Minute)
	pending, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range pending {
		if item.RunID == "desktop-bot-pending-expiry" && item.ClientMessageID == "desktop-bot-pending-expiry" && item.Session == "bot_alice#thread-expiry" && item.Reply.SendToUser == desktopQueueExpiredOutcome {
			found = true
		}
	}
	if !found {
		t.Fatalf("pending deliveries did not surface the expired intent: %#v", pending)
	}
	if got := svc.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "desktop-bot-pending-expiry"); got.State != "gave_up" {
		t.Fatalf("expired intent state = %+v", got)
	}
}

func TestRestoredQueueRearmsDrainLoop(t *testing.T) {
	prevEvery := desktopQueueDrainEvery
	desktopQueueDrainEvery = 15 * time.Millisecond
	t.Cleanup(func() { desktopQueueDrainEvery = prevEvery })
	fake := &lifeSrv{intake: `{"kind":"new","instruction":"","ack":"开始。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.handle))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.queueDrainOff = true
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "turn-restored-drain",
		Content:         "重启后继续这件",
		Phase:           "execute",
		Kind:            "new",
		Instruction:     "重启后继续这件",
	}); err != nil {
		t.Fatal(err)
	}

	restarted := NewService(svc.System)
	restarted.HTTP = srv.Client()
	restarted.BotParallelRuns = 1
	restarted.Desktop = svc.Desktop
	// Hydration is enough: the restored durable intent must not wait for a
	// human hand-back, another admission, or an unrelated run completion.
	restarted.ensureDesktopHydrated("tenant-a")
	posts := waitPosts(t, fake, 1)
	if !strings.Contains(posts[0], "重启后继续这件|turn-restored-drain") {
		t.Fatalf("restored queue drained the wrong post: %v", posts)
	}
}

func TestQueuedReplaySurvivesTransientAdmissionError(t *testing.T) {
	fake := &turnKeySrv{postBlinks: 1}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.queueDrainOff = true
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "turn-retry",
		Content:         "打开报表",
		Phase:           "execute",
		Kind:            "new",
		Instruction:     "打开报表",
	}); err != nil {
		t.Fatal(err)
	}
	svc.drainDesktopQueue("tenant-a", "alice", "bot_alice")
	if view := svc.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "turn-retry"); view.State != "queued" && view.State != "held" {
		t.Fatalf("after transient admission error view = %+v", view)
	}
	svc.drainDesktopQueue("tenant-a", "alice", "bot_alice")
	fake.mu.Lock()
	messages := len(fake.messages)
	fake.mu.Unlock()
	if messages != 1 {
		t.Fatalf("messages after retry = %d", messages)
	}
	if view := svc.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "turn-retry"); view.State != "running" || view.RunID == "" {
		t.Fatalf("after retry view = %+v", view)
	}
}

func TestRestartDuringQueuedAdmissionRestoresStartingIntent(t *testing.T) {
	fake := &turnKeySrv{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	svc.queueDrainOff = true
	if _, err := svc.enqueueDesktopMessage("tenant-a", "alice", "bot_alice", desktopQueueItem{
		ClientMessageID: "turn-starting-crash",
		Content:         "崩溃前还没发出的那件",
		Phase:           "execute",
		Kind:            "new",
		Instruction:     "崩溃前还没发出的那件",
	}); err != nil {
		t.Fatal(err)
	}
	item := svc.popDesktopQueue("tenant-a", "alice", "bot_alice")
	if item == nil || item.ClientMessageID != "turn-starting-crash" {
		t.Fatalf("pop = %#v", item)
	}
	if view := svc.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "turn-starting-crash"); view.State != "running" {
		t.Fatalf("in-flight view = %+v", view)
	}

	restarted := NewService(svc.System)
	restarted.HTTP = srv.Client()
	restarted.queueDrainOff = true
	restarted.Desktop = svc.Desktop
	if view := restarted.DesktopQueueStatus("tenant-a", "alice", "bot_alice", "turn-starting-crash"); view.State != "queued" || view.Position != 1 {
		t.Fatalf("after restart during admission view = %+v", view)
	}
}
