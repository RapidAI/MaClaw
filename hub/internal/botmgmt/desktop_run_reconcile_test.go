package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// desktopServerRunFake is a MaClawSrv stand-in for the finished runs of one
// instance: the run list and the run view of every run it knows.
type desktopServerRunFake struct {
	listCalls atomic.Int64
	viewCalls atomic.Int64
	list      string
	views     map[string]string
}

func (f *desktopServerRunFake) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/instances/inst_4/runs":
			f.listCalls.Add(1)
			_, _ = w.Write([]byte(f.list))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/inst_4/runs/"):
			f.viewCalls.Add(1)
			body, ok := f.views[strings.TrimPrefix(r.URL.Path, "/api/v1/instances/inst_4/runs/")]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newDesktopServerRunSettings is one user with one desktop bot on instance
// inst_4, wired to the fake MaClawSrv.
func newDesktopServerRunSettings(t *testing.T, srv *httptest.Server) *memSettings {
	t.Helper()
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
			ID: "bot_4", Name: "Bot 4", OwnerUserID: "alice", InstanceID: "inst_4", CreatedAt: "2026-12-04T00:00:00Z",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	return settings
}

// newDesktopServerRunService is the service of that settings record.
func newDesktopServerRunService(t *testing.T, settings *memSettings, srv *httptest.Server, clock *time.Time) *Service {
	t.Helper()
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Now = func() time.Time { return *clock }
	return svc
}

// TestDesktopServerRunClaimDeliversFinishedUnadmittedRun is the incident: a
// finished run the Hub never admitted ended by asking the person to take over
// the desktop. Its reply has to reach the client.
func TestDesktopServerRunClaimDeliversFinishedUnadmittedRun(t *testing.T) {
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	fake := &desktopServerRunFake{
		list: `{"items":[{"id":"run_x","status":"succeeded","session_id":"bot_4","started_at":"2026-12-04T09:55:00Z","metadata":{"bot_id":"bot_4","bot_task":"续跑支付"}}]}`,
		views: map[string]string{
			"run_x": `{"id":"run_x","status":"succeeded","metadata":{"bot_id":"bot_4"},"message":{"content":"这一步需要你接管支付。","metadata":{"send_to_user":"请接管支付这一步。","ask_user_takeover":"1"}}}`,
		},
	}
	srv := fake.server(t)
	settings := newDesktopServerRunSettings(t, srv)
	svc := newDesktopServerRunService(t, settings, srv, &clock)

	items, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("deliveries = %#v", items)
	}
	item := items[0]
	if item.RunID != "run_x" || item.BotID != "bot_4" || item.Status != "succeeded" {
		t.Fatalf("delivery = %#v", item)
	}
	if !item.Reply.AskUserTakeover {
		t.Fatalf("the takeover bit was not carried: %#v", item.Reply)
	}
	if strings.TrimSpace(item.Reply.SendToUser) != "请接管支付这一步。" {
		t.Fatalf("the sentence was not carried: %#v", item.Reply)
	}
	// The body on the wire is the host's sentence, not the prose the run
	// wrote: the person reads what the host said, the same sentence the
	// GUI shows.
	if strings.TrimSpace(item.Reply.Text) != "请接管支付这一步。" {
		t.Fatalf("the reply text was not carried: %#v", item.Reply)
	}
	if strings.TrimSpace(item.Task) != "续跑支付" {
		t.Fatalf("the task was not carried: %#v", item)
	}
	if fake.listCalls.Load() != 1 {
		t.Fatalf("run list calls = %d", fake.listCalls.Load())
	}
}

// TestDesktopServerRunClaimSkipsKnownRun: a run this Hub already knows is
// never claimed again. A delivered run must not come back.
func TestDesktopServerRunClaimSkipsKnownRun(t *testing.T) {
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	fake := &desktopServerRunFake{
		list: `{"items":[{"id":"run_x","status":"succeeded","started_at":"2026-12-04T09:55:00Z","metadata":{"bot_id":"bot_4"}}]}`,
		views: map[string]string{
			"run_x": `{"id":"run_x","status":"succeeded","message":{"content":"已经说过的结果。","metadata":{"send_to_user":"已经说过的结果。"}}}`,
		},
	}
	srv := fake.server(t)
	settings := newDesktopServerRunSettings(t, srv)
	svc := newDesktopServerRunService(t, settings, srv, &clock)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_4", "run_x"): {
			task: "已经说过的结果。", status: "succeeded", done: true, delivered: true,
			userID: "alice", botID: "bot_4", runID: "run_x", finished: clock.Add(-time.Minute),
		},
	}

	items, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("a known run was delivered again: %#v", items)
	}
	if fake.viewCalls.Load() != 0 {
		t.Fatalf("a known run was read again: %d view calls", fake.viewCalls.Load())
	}
}

// TestDesktopServerRunClaimDoesNotDuplicateAdmittedRun: a run that already
// has an admit state is delivered by that state, once. The probe must not
// add a second one.
func TestDesktopServerRunClaimDoesNotDuplicateAdmittedRun(t *testing.T) {
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	fake := &desktopServerRunFake{
		list: `{"items":[{"id":"run_x","status":"succeeded","started_at":"2026-12-04T09:55:00Z","metadata":{"bot_id":"bot_4"}}]}`,
		views: map[string]string{
			"run_x": `{"id":"run_x","status":"succeeded","message":{"content":"结果。","metadata":{"send_to_user":"结果。"}}}`,
		},
	}
	srv := fake.server(t)
	settings := newDesktopServerRunSettings(t, srv)
	svc := newDesktopServerRunService(t, settings, srv, &clock)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_4", "run_x"): {
			task: "结果。", status: "succeeded", done: true,
			userID: "alice", botID: "bot_4", runID: "run_x", finished: clock.Add(-time.Minute),
			reply: Reply{Text: "结果。", SendToUser: "结果。"},
		},
	}

	items, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].RunID != "run_x" {
		t.Fatalf("deliveries = %#v", items)
	}
	if fake.viewCalls.Load() != 0 {
		t.Fatalf("a known run was read again: %d view calls", fake.viewCalls.Load())
	}
}

// TestDesktopServerRunClaimSkipsSilentRun: a finished run that said nothing
// to the person is not a delivery.
func TestDesktopServerRunClaimSkipsSilentRun(t *testing.T) {
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	fake := &desktopServerRunFake{
		list: `{"items":[{"id":"run_x","status":"succeeded","started_at":"2026-12-04T09:55:00Z","metadata":{"bot_id":"bot_4"}}]}`,
		views: map[string]string{
			"run_x": `{"id":"run_x","status":"succeeded","message":{"content":""}}`,
		},
	}
	srv := fake.server(t)
	settings := newDesktopServerRunSettings(t, srv)
	svc := newDesktopServerRunService(t, settings, srv, &clock)

	items, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("a silent run was delivered: %#v", items)
	}
	if len(svc.desktopAdmits) != 0 {
		t.Fatalf("a silent run was claimed: %#v", svc.desktopAdmits)
	}
}

// TestDesktopServerRunClaimSkipsAnotherBot: a run of another bot is never
// claimed, even on an instance this bot reads.
func TestDesktopServerRunClaimSkipsAnotherBot(t *testing.T) {
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	fake := &desktopServerRunFake{
		list: `{"items":[{"id":"run_x","status":"succeeded","started_at":"2026-12-04T09:55:00Z","metadata":{"bot_id":"bot_other"}}]}`,
		views: map[string]string{
			"run_x": `{"id":"run_x","status":"succeeded","metadata":{"bot_id":"bot_other"},"message":{"content":"别人的结果。","metadata":{"send_to_user":"别人的结果。"}}}`,
		},
	}
	srv := fake.server(t)
	settings := newDesktopServerRunSettings(t, srv)
	svc := newDesktopServerRunService(t, settings, srv, &clock)

	items, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("another bot's run was delivered: %#v", items)
	}
}

// TestDesktopServerRunProbeIsThrottled: the delivery poll runs often, so one
// probe per window is all the MaClawSrv traffic there is.
func TestDesktopServerRunProbeIsThrottled(t *testing.T) {
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	fake := &desktopServerRunFake{
		list: `{"items":[{"id":"run_x","status":"succeeded","started_at":"2026-12-04T09:55:00Z","metadata":{"bot_id":"bot_4"}}]}`,
		views: map[string]string{
			"run_x": `{"id":"run_x","status":"succeeded","message":{"content":"结果。","metadata":{"send_to_user":"结果。"}}}`,
		},
	}
	srv := fake.server(t)
	settings := newDesktopServerRunSettings(t, srv)
	svc := newDesktopServerRunService(t, settings, srv, &clock)

	for i := 0; i < 3; i++ {
		if _, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice"); err != nil {
			t.Fatal(err)
		}
	}
	if fake.listCalls.Load() != 1 {
		t.Fatalf("run list calls = %d, want 1", fake.listCalls.Load())
	}
}

// TestDesktopServerRunClaimRetiresAfterAck: a run that was shown and acked is
// not delivered a second time, even on a later probe.
func TestDesktopServerRunClaimRetiresAfterAck(t *testing.T) {
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	fake := &desktopServerRunFake{
		list: `{"items":[{"id":"run_x","status":"succeeded","started_at":"2026-12-04T09:55:00Z","metadata":{"bot_id":"bot_4"}}]}`,
		views: map[string]string{
			"run_x": `{"id":"run_x","status":"succeeded","message":{"content":"结果。","metadata":{"send_to_user":"结果。"}}}`,
		},
	}
	srv := fake.server(t)
	settings := newDesktopServerRunSettings(t, srv)
	svc := newDesktopServerRunService(t, settings, srv, &clock)

	items, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("deliveries = %#v", items)
	}
	if err := svc.AckDesktopTask(context.Background(), "tenant-a", "alice", "bot_4", "run_x"); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(desktopServerRunProbeGap + time.Second)
	items, err = svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("an acked run was delivered again: %#v", items)
	}
	if fake.listCalls.Load() != 2 {
		t.Fatalf("run list calls = %d, want 2", fake.listCalls.Load())
	}
}

// TestDesktopServerRunClaimSurvivesRestart: the claim is persisted, so a run
// that was already shown is not claimed again after the process restarts.
func TestDesktopServerRunClaimSurvivesRestart(t *testing.T) {
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	fake := &desktopServerRunFake{
		list: `{"items":[{"id":"run_x","status":"succeeded","started_at":"2026-12-04T09:55:00Z","metadata":{"bot_id":"bot_4"}}]}`,
		views: map[string]string{
			"run_x": `{"id":"run_x","status":"succeeded","message":{"content":"结果。","metadata":{"send_to_user":"结果。"}}}`,
		},
	}
	srv := fake.server(t)
	settings := newDesktopServerRunSettings(t, srv)
	svc := newDesktopServerRunService(t, settings, srv, &clock)

	items, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("deliveries = %#v", items)
	}
	if err := svc.AckDesktopTask(context.Background(), "tenant-a", "alice", "bot_4", "run_x"); err != nil {
		t.Fatal(err)
	}

	// A second service on the same settings is the process after a restart.
	restarted := newDesktopServerRunService(t, settings, srv, &clock)
	clock = clock.Add(desktopServerRunProbeGap + time.Second)
	items, err = restarted.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("an acked run was delivered again after a restart: %#v", items)
	}
	if fake.listCalls.Load() != 2 {
		t.Fatalf("the restarted process did not probe: %d list calls", fake.listCalls.Load())
	}
}

// TestDesktopServerRunClaimKeepsWorkingWhenSrvIsDown: a broken MaClawSrv must
// not take the known deliveries down with it.
func TestDesktopServerRunClaimKeepsWorkingWhenSrvIsDown(t *testing.T) {
	clock := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	settings := newDesktopServerRunSettings(t, srv)
	svc := newDesktopServerRunService(t, settings, srv, &clock)
	svc.desktopAdmits = map[string]*desktopAdmitState{
		desktopAdmitKey("tenant-a", "alice", "bot_4", "run_known"): {
			task: "已知的结果", status: "succeeded", done: true,
			userID: "alice", botID: "bot_4", runID: "run_known", finished: clock.Add(-time.Minute),
			reply: Reply{Text: "已知的结果", SendToUser: "已知的结果"},
		},
	}

	items, err := svc.PendingDesktopDeliveries(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].RunID != "run_known" {
		t.Fatalf("the known delivery was lost: %#v", items)
	}
}

func TestDesktopServerRunControlInputIsNotAContinuation(t *testing.T) {
	// A machine-injected instruction carries its own mark. It is NOT a
	// continuation: a status answer names a continuation "刚才交还的那件",
	// which nothing machine-driven is — the watch sweep was never handed
	// back by anyone. The two marks must stay independent.
	if desktopServerRunContinuation(map[string]string{"control_input": "true"}) {
		t.Fatal("control_input must not fold into continuation")
	}
	if !desktopServerRunContinuation(map[string]string{"continuation": "1"}) {
		t.Fatal("continuation=1 not recognised")
	}
	if !desktopServerRunControlInput(map[string]string{"control_input": "true"}) {
		t.Fatal("control_input=true not recognised")
	}
	if !desktopServerRunControlInput(map[string]string{"control_input": "yes"}) {
		t.Fatal("control_input=yes not recognised")
	}
	if desktopServerRunControlInput(map[string]string{"control_input": "false"}) {
		t.Fatal("control_input=false must not mark")
	}
	if desktopServerRunControlInput(map[string]string{"bot_task": "看看天气"}) {
		t.Fatal("an ordinary run must not be control input")
	}
	if !desktopServerRunControlInput(nil, map[string]string{"control_input": "1"}) {
		t.Fatal("control_input on the view metadata not recognised")
	}
}

func TestDesktopServerRunControlInputCoversATimerRound(t *testing.T) {
	// A timer's round is not the person's request. Its task is the action the
	// schedule was created with, and nobody typed that into the chat: the
	// model wrote it when the schedule was set up. On a bot that drives its
	// own computer the action carries the ssh line, the key path and the
	// working directory (2026-12-05, 小模型训练: 「登录 macmini（ssh
	// znsoft@home.rapidai.tech 端口 99，密钥 ~/.ssh/id_ed25519）」 stood above
	// every scheduled reply). The delivery must not quote it back.
	// The metadata of a real timer round (hub.mypapers.top, 2026-12-05):
	// the action is the schedule's own, and it carries the ssh line.
	timer := map[string]string{
		"bot_id":        "bot_da41e5e5c944cd52",
		"bot_origin":    "schedule",
		"bot_phase":     "execute",
		"bot_task":      "继续 macmini 上的有害信息分类模型提准确率任务（目标指标：COLD 官方 test split 准确率，当前最好 82.68%）。macmini 连接方式：desktop bash 里 ssh -o StrictHostKeyChecking=no -i ~/.ssh/id_ed25519 -p 99 znsoft@home.rapidai.tech。",
		"schedule_task": "1796421833261273807-0946",
	}
	if !desktopServerRunControlInput(timer) {
		t.Fatal("a timer round must not be quoted as the person's request")
	}
	if !desktopServerRunControlInput(nil, map[string]string{"bot_origin": "Schedule"}) {
		t.Fatal("bot_origin on the view metadata not recognised")
	}
	// A commitment recovery round carries the engine's own brief
	// ("系统正在复核这项中断的任务。…"), so it is the same leak: the quote
	// must not stand above the reply as if the person had asked for it.
	if !desktopServerRunControlInput(map[string]string{"bot_origin": "recovery", "bot_task": "系统正在复核这项中断的任务。先核实已经发生的副作用和当前真实状态。"}) {
		t.Fatal("a commitment recovery round must not be quoted as the person's request")
	}
	// The answer round carries the person's own words, so it still quotes.
	if desktopServerRunControlInput(map[string]string{"bot_origin": "answer", "bot_task": "帮我整理桌面上的文件"}) {
		t.Fatal("a person-authored run must not be control input")
	}
	if desktopServerRunControlInput(map[string]string{"bot_task": "帮我整理桌面上的文件"}) {
		t.Fatal("a person-authored run must not be control input")
	}
}
