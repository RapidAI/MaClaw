package botmgmt

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A finished MaClawSrv run keeps status "succeeded"; its measured
// task_outcome decides what the person and other bots are told. Live
// settle, the GUI delivery, the status question and a Hub restart (pin
// reload) all carry it; an older MaClawSrv without the field keeps the old
// behaviour; an unknown value is ignored; a cancelled run stays cancelled.
func TestDesktopRunTaskOutcomeReachesEveryReader(t *testing.T) {
	cases := []struct {
		name, status, content string
		msgMeta, runMeta      map[string]string
		want                  string
		notDone               bool
	}{
		{name: "done", status: "succeeded", content: "已发布：https://example.org/1", msgMeta: map[string]string{"task_outcome": "done"}, want: "done"},
		{name: "partial", status: "succeeded", content: "这件还没完全做成。\n发好了", msgMeta: map[string]string{"task_outcome": "partial"}, want: "partial", notDone: true},
		{name: "blocked happy reply", status: "succeeded", content: "已经全部发好了！", msgMeta: map[string]string{"task_outcome": "blocked", "send_to_user": "已经全部发好了！"}, want: "blocked", notDone: true},
		{name: "not_submitted", status: "succeeded", content: "好了", msgMeta: map[string]string{"task_outcome": "not_submitted"}, want: "not_submitted", notDone: true},
		{name: "unconfirmed from run metadata after a restart", status: "succeeded", content: "发好了", runMeta: map[string]string{"task_outcome": "unconfirmed"}, want: "unconfirmed", notDone: true},
		{name: "awaiting_user", status: "succeeded", content: "要发到哪个账号？", msgMeta: map[string]string{"task_outcome": "awaiting_user", "response_source": "ask_user", "ask_user_question": "要发到哪个账号？"}, want: "awaiting_user", notDone: true},
		{name: "running", status: "succeeded", content: "后台任务还在跑，我会定时查看进度并告诉你。\n已经启动训练。", msgMeta: map[string]string{"task_outcome": "running"}, want: "running", notDone: true},
		{name: "ordinary question", status: "succeeded", content: "你想发到哪个网站？", msgMeta: map[string]string{"response_source": "ask_user", "ask_user_question": "你想发到哪个网站？"}, notDone: true},
		{name: "older srv", status: "succeeded", content: "完成了", want: "unverified", notDone: true},
		{name: "unknown value", status: "succeeded", content: "完成了", msgMeta: map[string]string{"task_outcome": "kinda"}, want: "unverified", notDone: true},
		{name: "unverified", status: "succeeded", content: "已经全部发好了", msgMeta: map[string]string{"task_outcome": "unverified"}, want: "unverified", notDone: true},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runID := fmt.Sprintf("run_outcome_%d", i)
			run := map[string]any{"id": runID, "status": tc.status, "desktop_ready": true, "metadata": tc.runMeta, "message": map[string]any{"content": tc.content, "metadata": tc.msgMeta}}
			if tc.runMeta != nil {
				// a reply rebuilt after a srv restart: message without outcome
				run["message"] = map[string]any{"content": tc.content}
			}
			runJSON, _ := json.Marshal(run)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
					_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
				case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs/"):
					_, _ = w.Write(runJSON)
				case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
					writeInstanceSettings(w, r)
				case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
					w.WriteHeader(http.StatusOK)
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
					w.WriteHeader(http.StatusAccepted)
					_, _ = fmt.Fprintf(w, `{"async":true,"run":{"id":%q,"status":"running"}}`, runID)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			settings := &memSettings{}
			raw, _ := json.Marshal(record{
				BaseURL: srv.URL, AccessToken: "t", AdminSecret: "a",
				Principals: []ownerPrincipal{{HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "k", APISecret: "s"}},
				Bots:       []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
				Grants:     []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
			})
			if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
				t.Fatal(err)
			}
			newSvc := func() *Service {
				svc := NewService(settings)
				svc.HTTP = srv.Client()
				svc.admitPollInterval = 10 * time.Millisecond
				svc.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
				return svc
			}
			svc := newSvc()
			ctx := context.Background()
			if _, err := svc.AdmitDesktopMessage(ctx, "tenant-a", "alice", "bot_alice", "把文章发到 CSDN", "execute", "cm-"+runID); err != nil {
				t.Fatal(err)
			}
			var reply Reply
			deadline := time.Now().Add(3 * time.Second)
			for {
				r, done, err := svc.DesktopRunResult(ctx, "tenant-a", "alice", "bot_alice", runID)
				if done {
					if err != nil {
						t.Fatal(err)
					}
					reply = r
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("run did not settle")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if reply.TaskOutcome != tc.want {
				t.Fatalf("live reply outcome %q, want %q", reply.TaskOutcome, tc.want)
			}
			if tc.msgMeta["send_to_user"] != "" {
				line := desktopOutcomeStatusLine(tc.want, false, false)
				if !strings.HasPrefix(reply.SendToUser, line+"\n") || !strings.Contains(reply.SendToUser, tc.msgMeta["send_to_user"]) {
					t.Fatalf("spoken sentence hides the outcome: %q", reply.SendToUser)
				}
			}
			check := func(where string, s *Service) {
				t.Helper()
				text, items, err := s.DesktopTaskQuery(ctx, "tenant-a", "alice", "bot_alice", "", "zh")
				if err != nil || len(items) != 1 {
					t.Fatalf("%s: %v %v", where, items, err)
				}
				if items[0].TaskOutcome != tc.want {
					t.Fatalf("%s: status outcome %q", where, items[0].TaskOutcome)
				}
				saysDone := strings.Contains(text, "已经做完")
				if tc.notDone == saysDone {
					t.Fatalf("%s: status question answered %q (not done=%v)", where, text, tc.notDone)
				}
				dels, err := s.PendingDesktopDeliveries(ctx, "tenant-a", "alice")
				if err != nil {
					t.Fatal(err)
				}
				for _, d := range dels {
					if d.RunID == runID && d.Reply.TaskOutcome != tc.want {
						t.Fatalf("%s: delivery outcome %q", where, d.Reply.TaskOutcome)
					}
				}
			}
			check("live", svc)
			check("after a Hub restart", newSvc())
		})
	}
}

func TestDesktopOutcomeSentenceShowsTheAskedQuestion(t *testing.T) {
	question := "请核对商品、数量、收货地址和应付总额后，回复「确认支付 金额」。"
	got := desktopOutcomeSentence("awaiting_user", "这一步没能做成，条件还不具备。我自己换个做法再试，你不用管。", map[string]string{
		"ask_user_question": question,
		"response_source":   "ask_user",
		"outcome_next":      "improve",
	})
	if got != question {
		t.Fatalf("ask reply = %q", got)
	}
}


// 2026-12-08: the not-done check used to look for the literal 「没能做成」,
// which every failure used to open with. The wording now differs per
// blocker, so the sentence is judged by the receipt's own phrases.
func TestDesktopOutcomeSentenceSkipsTheLeadForAFailureReceipt(t *testing.T) {
	receipts := []string{
		"登录这关卡住了。你在这个桌面完成登录或验证，我就从这一页接着做。",
		"登录这关我过不去：同一个卡点反复出现，需要你接手。请点「人类接管」，在这个桌面的浏览器里完成登录或验证；做完点「交还给 MBot」，我从这一页接着做。",
		"条件还不具备。我自己换个做法再试，你不用管。",
		"我自己试过处理还是没成。要么换个做法，要么你接手这一步。",
		"这台 Bot 的电脑现在不可用。把它换到有桌面服务的节点，或改用云端电脑后再试。",
		"这台 Bot 的电脑没能打开：连接被拒绝。",
		"这台电脑我打不开：同一个卡点反复出现，我换过做法还是不行，需要你接手。",
		"购物失败：页面证据显示支付失败或订单已取消。你可以更换支付方式后让我重新下单。",
		"你确认过支付后，我没能从页面机械核验这次支付结果。",
		"这笔支付已按你的取消停止，没有继续提交订单或付款。",
		"支付这一步还没有完成。请先点「人类接管」，在这个桌面的浏览器里核对订单和金额并完成支付。",
		"就差你确认一下。你确认之后我马上继续。",
		"还差个信息：收货地址。你告诉我，我马上继续。",
		"还差些信息。你补给我，我马上继续。",
		"卡在账号上。你告诉我用哪个账号，我再继续。",
		"卡在登录。",
		"这一步没能推进。",
	}
	for _, receipt := range receipts {
		if got := desktopOutcomeSentence("unverified", receipt, nil); got != receipt {
			t.Fatalf("receipt %q gained a lead: %q", receipt, got)
		}
	}
	// The model's own prose inside a receipt is short and does not carry the
	// blocker and the next step, so the status lead still belongs in front.
	if got := desktopOutcomeSentence("unverified", "首页没打开。", nil); got == "首页没打开。" {
		t.Fatal("the status lead was dropped from a plain model sentence")
	}
}

// The generic blocker lead opens with 「卡在」, so a sentence that starts
// that way already carries the news and gets no second status line. That is
// the trade the shared contract makes: the opening has to be a fixed word,
// because the blocker kind behind it is not fixed.
func TestDesktopOutcomeSentenceReadsTheOpeningNotTheWords(t *testing.T) {
	receipt := "卡在登录。你在这个桌面完成登录或验证，我就从这一页接着做。"
	if got := desktopOutcomeSentence("unverified", receipt, nil); got != receipt {
		t.Fatalf("receipt gained a lead: %q", got)
	}
	// The same word in the middle of a model sentence says nothing about the
	// opening, so the status line still belongs in front.
	prose := "首页没打开，卡在验证码。"
	if got := desktopOutcomeSentence("unverified", prose, nil); got == prose {
		t.Fatal("the status lead was dropped from a plain model sentence")
	}
}

// MaClawSrv already prepends "这件还没完全做成…"; Hub must not stack its
// own "只做完了一部分…" in front of that (hub3 2026-12-13 collaboration feed).
func TestDesktopOutcomeSentenceSkipsMaClawSrvPartialLead(t *testing.T) {
	srv := "这件还没完全做成，只完成了一部分。\n172.17.0.12 上进了一局。"
	if got := desktopOutcomeSentence("partial", srv, nil); got != srv {
		t.Fatalf("stacked lead: %q", got)
	}
	hub := "只做完了一部分，还没有完成。\n172.17.0.12 上进了一局。"
	if got := desktopOutcomeSentence("partial", hub, nil); got != hub {
		t.Fatalf("restacked hub lead: %q", got)
	}
}

// Commitment verification already prepends "这件还不能确认已经完成：系统没有拿到可核验的结果证据…";
// Hub must not stack "这件还不能确认已经完成，请以实际结果为准。" on top of it.
func TestDesktopOutcomeSentenceSkipsCommitmentUnverifiedLead(t *testing.T) {
	srv := "这件还不能确认已经完成：系统没有拿到可核验的结果证据，不能只凭执行自述视为完成。\n已查到结果。"
	if got := desktopOutcomeSentence("unverified", srv, nil); got != srv {
		t.Fatalf("stacked unverified lead: %q", got)
	}
	if got := desktopOutcomePrefix("unverified", srv); got != srv {
		t.Fatalf("prefix stacked unverified lead: %q", got)
	}
	// Language-independent structured marker prevents stacking even when the
	// reply text is in another language or uses different phrasing.
	english := "Verification unavailable: no host evidence was recorded."
	if got := desktopOutcomeSentence("unverified", english, map[string]string{"task_outcome_notice_attached": "1"}); got != english {
		t.Fatalf("stacked lead despite notice_attached marker: %q", got)
	}
	if got := desktopOutcomeSentence("unverified", english, map[string]string{"commitment_verification_downgraded_from": "done"}); got != english {
		t.Fatalf("stacked lead despite downgraded marker: %q", got)
	}
}

func TestDesktopOutcomePrefixDoesNotStack(t *testing.T) {
	already := "只做完了一部分，还没有完成。\n这件还没完全做成，只完成了一部分。"
	if got := desktopOutcomePrefix("partial", already); got != already {
		t.Fatalf("prefix stacked: %q", got)
	}
	bare := "172.17.0.12 上进了一局。"
	got := desktopOutcomePrefix("partial", bare)
	if !strings.HasPrefix(got, "只做完了一部分，还没有完成。 ") || !strings.Contains(got, bare) {
		t.Fatalf("prefix = %q", got)
	}
}

func TestSettleFinishedRunAgreesWithUndeliveredReceipt(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "发布", Order: "发布文章"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_pub", d.ID, "run_receipt"); err != nil {
		t.Fatal(err)
	}
	honest := "这件没做完：结束时没有交回可核对的结果，我没有把它算作完成。"
	reply, err := svc.SettleFinishedRun("tenant-a", "alice", "bot_pub", "inst_pub", honest, map[string]string{
		"task_outcome": "blocked",
		"send_to_user": honest,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reply.TaskOutcome != "blocked" || strings.Contains(reply.SendToUser, "已经全部发好了") || !strings.Contains(reply.SendToUser, "没做完") {
		t.Fatalf("settle = %#v", reply)
	}
	svc.ReportDelegateRunEnd("tenant-a", "alice", "bot_pub", "run_receipt", "succeeded", reply, nil)
	items, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
	if err != nil || len(items) != 1 || items[0].Topic != "blocked" {
		t.Fatalf("delegated summary = %#v %v", items, err)
	}
}

func TestDelegatedRunEndHonoursTaskOutcome(t *testing.T) {
	for _, tc := range []struct {
		outcome, topic string
	}{{"done", "done"}, {"blocked", "blocked"}, {"unconfirmed", "blocked"}, {"unverified", "blocked"}, {"partial", "blocked"}, {"not_submitted", "blocked"}, {"awaiting_user", "blocked"}, {"", "blocked"}, {"kinda", "blocked"}} {
		svc := primaryFixture(t, []Bot{
			{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
			{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
		})
		ctx := context.Background()
		d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "发文章", Order: "把文章发到 CSDN"})
		if err != nil {
			t.Fatal(err)
		}
		if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil || !claimed {
			t.Fatalf("claim %v %v", claimed, err)
		}
		if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_pub", d.ID, "run_7"); err != nil {
			t.Fatal(err)
		}
		svc.reportDelegateRunEnd("tenant-a", "alice", "bot_pub", "run_7", "succeeded", Reply{Text: "已经全部发好了", TaskOutcome: desktopTaskOutcome(tc.outcome)}, nil)
		items, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
		if err != nil || len(items) != 1 || items[0].Topic != tc.topic {
			t.Fatalf("outcome %q: %#v %v", tc.outcome, items, err)
		}
	}
}

func TestDelegatedRunEndLeavesRunningJobOpen(t *testing.T) {
	svc := primaryFixture(t, []Bot{
		{ID: "bot_main", Name: "主", OwnerUserID: "alice", InstanceID: "inst_main", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_pub", Name: "发布员", OwnerUserID: "alice", InstanceID: "inst_pub", CreatedAt: "2026-02-01T00:00:00Z"},
	})
	ctx := context.Background()
	d, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_main", BotCrossNote{Kind: "delegate", Target: "bot_pub", Text: "训练", Order: "训练分类器"})
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed, err := svc.ClaimBotCrossStart(ctx, "tenant-a", "alice", "bot_pub", d.ID); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if _, err := svc.NoteBotCrossRun(ctx, "tenant-a", "alice", "bot_pub", d.ID, "run_7"); err != nil {
		t.Fatal(err)
	}
	svc.reportDelegateRunEnd("tenant-a", "alice", "bot_pub", "run_7", "succeeded", Reply{Text: "已经启动训练。", TaskOutcome: desktopTaskOutcome("running")}, nil)
	items, err := svc.BotMailbox(ctx, "tenant-a", "alice", "main", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Topic == "done" || it.Topic == "blocked" {
			t.Fatalf("running handoff reported as %s: %+v", it.Topic, it)
		}
	}
}
