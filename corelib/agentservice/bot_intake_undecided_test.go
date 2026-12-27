package agentservice

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A message nobody could classify must not be thrown away.
//
// The decision model timed out twice on hub3 (2026-12-12) and the local
// tables could not tell the order from a chat line, so the request
// disappeared. The words are kept instead: they become the bot's open spec,
// and the person answers with one word.
func TestUndecidedOrderKeepsTheWords(t *testing.T) {
	content := "还能增加参数，提升效果不？"
	svc := &Service{}
	p := Principal{TenantID: "tenant-undecided", UserID: "alice"}
	t.Cleanup(func() { desktopbot.ClearSpec(p.TenantID, p.UserID, "bot_undecided") })

	decision := intakeFallbackDecision(content, "timeout", "", "", nil)
	if !decision.Undecided {
		t.Fatalf("the fallback settled an undecidable message as %q: %+v", decision.Kind, decision)
	}
	kept := svc.keepUndecidedOrder(p, "bot_undecided", content, "timeout", decision)
	if kept.Kind != "ask" {
		t.Fatalf("kind = %q, want ask: the message must not be settled as a chat line", kept.Kind)
	}
	if kept.Instruction != content {
		t.Fatalf("instruction = %q, want the person's own words", kept.Instruction)
	}
	if !kept.Spec {
		t.Fatalf("the kept order is not an open spec: %+v", kept)
	}
	if !kept.Undecided {
		t.Fatalf("the kept order lost its Undecided marker (would trigger background RefineOpenSpec): %+v", kept)
	}
	if strings.TrimSpace(kept.Ack) == "" {
		t.Fatalf("the person gets no question: %+v", kept)
	}
	if got := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_undecided"); got != content {
		t.Fatalf("the words are not held anywhere: %q", got)
	}
}

// A decision that was made is left alone: the keeper only speaks for the
// messages nobody could decide.
func TestKeepUndecidedOrderLeavesDecidedMessagesAlone(t *testing.T) {
	svc := &Service{}
	p := Principal{TenantID: "tenant-decided", UserID: "alice"}
	decided := BotIntake{Kind: "new", Instruction: "把报表整理好", Ack: "我去整理报表。", Pace: "direct", Phase: "execute"}
	got := svc.keepUndecidedOrder(p, "bot_decided", "把报表整理好", "timeout", decided)
	if got.Kind != "new" || got.Instruction != "把报表整理好" {
		t.Fatalf("a decided message was rewritten: %+v", got)
	}
	if spec := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_decided"); spec != "" {
		t.Fatalf("a decided message opened a spec: %q", spec)
	}
}

func TestKeepUndecidedOrderLocalizesNonChineseFallback(t *testing.T) {
	svc := &Service{}
	p := Principal{TenantID: "tenant-undecided-en", UserID: "alice"}
	t.Cleanup(func() { desktopbot.ClearSpec(p.TenantID, p.UserID, "bot_undecided_en") })

	decision := intakeFallbackDecision("please refactor the build script", "timeout", "", "", nil)
	kept := svc.keepUndecidedOrderForLang(p, "bot_undecided_en", "please refactor the build script", "en", "timeout", decision)
	if kept.Kind != "ask" || !kept.Spec {
		t.Fatalf("kept = %+v, want ask/spec", kept)
	}
	if strings.Contains(kept.Ack, "开工") {
		t.Fatalf("non-Chinese undecided fallback leaked Chinese text: %q", kept.Ack)
	}
	if got := answerFallbackForLang("ja"); strings.Contains(got, "收到") {
		t.Fatalf("non-Chinese answer fallback leaked Chinese text: %q", got)
	}
	if got := intakeFallbackDecisionForLang("👍", "en", "timeout", "", "", nil); strings.Contains(got.Ack, "好呀") {
		t.Fatalf("non-Chinese reaction fallback leaked Chinese text: %q", got.Ack)
	}
}

func TestSyncOpenSpecClearsRawUndecidedHoldOnFutureTurns(t *testing.T) {
	const tenant, user, bot = "t-spec-clear", "u1", "bot_1"
	t.Cleanup(func() { desktopbot.ClearSpec(tenant, user, bot) })

	// Simulate an undecided hold left by a brief classifier outage on casual chat.
	desktopbot.NoteSpec(tenant, user, bot, "你好")
	syncOpenSpec(tenant, user, bot, "今天天气不错", BotIntake{Kind: "reply", Ack: "不错呀", Pace: "reply", Phase: "execute"})
	if got := desktopbot.SpecOf(tenant, user, bot); got != "" {
		t.Fatalf("raw undecided hold leaked across future reply turn: %q", got)
	}

	// Structured spec card is cleared on stop.
	card := "目标：写一份周报\n还缺：收件人"
	desktopbot.NoteSpec(tenant, user, bot, card)
	syncOpenSpec(tenant, user, bot, "算了不做了", BotIntake{Kind: "stop", Ack: "好，取消了。", Pace: "direct", Phase: "execute"})
	if got := desktopbot.SpecOf(tenant, user, bot); got != "" {
		t.Fatalf("stop did not clear open spec card: %q", got)
	}
}

func TestEnforceIntakeAskKeepsMultilingualQuestionsAndPromotesPromises(t *testing.T) {
	for _, tc := range []struct {
		content string
		ack     string
	}{
		{"続けて", "2つのタスクが実行中です。どちらを続けますか？"},
		{"계속해줘", "실행 중인 작업이 두 개 있습니다. 어느 작업을 계속할까요?"},
		{"continue", "Two tasks are running right now. Which one should I continue?"},
		{"continuez", "Deux tâches sont en cours. Laquelle voulez-vous continuer ?"},
		{"继续", "A 和 B 都在跑，你想继续哪一个？"},
	} {
		out := enforceIntakeAsk(tc.content, BotIntake{
			Kind:        "ask",
			Instruction: "",
			Ack:         tc.ack,
			Told:        tc.ack,
			Pace:        "ask",
			Phase:       "execute",
		})
		if out.Kind != "ask" || out.Instruction != "" || out.Ack != tc.ack {
			t.Fatalf("enforceIntakeAsk(%q) corrupted question into %+v", tc.content, out)
		}
	}
	// A declarative promise without any question must promote to new task.
	promoted := enforceIntakeAsk("分析英伟达股票", BotIntake{
		Kind:  "ask",
		Ack:   "我先整理近二十年收盘和涨跌幅。",
		Pace:  "ask",
		Phase: "execute",
	})
	if promoted.Kind != "new" || promoted.Instruction != "分析英伟达股票" {
		t.Fatalf("declarative promise ask did not start work: %+v", promoted)
	}
}

func TestIntakeMergesLiveRunsFromStoreForTimerAndRestartRecovery(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()

	sess, err := svc.CreateSession(context.Background(), p, inst.ID, CreateSessionInput{Title: "timer-sess"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.store.SaveRun(Run{
		ID:         "run_timer_live",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		SessionID:  sess.ID,
		Status:     RunStatusRunning,
		StartedAt:  time.Now().UTC(),
		Metadata:   map[string]string{"bot_id": "bot_timer", botTaskMetaKey: "定时汇总日报"},
	}); err != nil {
		t.Fatal(err)
	}

	var sawStoreRun bool
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_timer",
		Content: "停一下那个日报任务",
		Lang:    "zh-Hans",
		Running: nil, // Hub did not have it in local desktopAdmits
	}, func(_ context.Context, _, user string) (string, error) {
		sawStoreRun = strings.Contains(user, "定时汇总日报")
		return `{"kind":"stop","run":1,"instruction":"","ack":"这就停掉定时汇总日报。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawStoreRun {
		t.Fatal("intake prompt did not include live run from MaClawSrv store")
	}
	if got.Kind != "stop" || got.RunID != "run_timer_live" {
		t.Fatalf("got = %+v, want stop run_timer_live", got)
	}
}

func TestParseChatReplyNeverLeaksRawJSON(t *testing.T) {
	if got := parseChatReply(`{"reply":""}`); got != "" {
		t.Fatalf("empty json reply leaked raw json: %q", got)
	}
	if got := parseChatReply(`{"error":"upstream failed"}`); got != "" {
		t.Fatalf("error json object leaked raw json: %q", got)
	}
	if got := parseChatReply("```json\n{\"reply\":\"Bonjour !\"}\n```"); got != "Bonjour !" {
		t.Fatalf("fenced json reply = %q, want Bonjour !", got)
	}
	if got := parseChatReply(`{"broken":`); got != "" {
		t.Fatalf("malformed json object leaked raw json: %q", got)
	}
}

func TestParseBotIntakeToleratesStringifiedRunAndSpec(t *testing.T) {
	parsed, ok := parseBotIntake(`{"kind":"stop","run":"1","spec":"false","ack":"Stopping now."}`)
	if !ok {
		t.Fatal("parseBotIntake rejected stringified run/spec")
	}
	if parsed.Kind != "stop" || parsed.RunID != "1" || parsed.Spec {
		t.Fatalf("parsed = %+v, want kind=stop run=1 spec=false", parsed)
	}
	parsedSpec, ok := parseBotIntake(`{"kind":"ask","run":null,"spec":"true","ack":"Which format?"}`)
	if !ok || !parsedSpec.Spec || parsedSpec.RunID != "0" {
		t.Fatalf("parsedSpec = %+v, ok=%v, want spec=true run=0", parsedSpec, ok)
	}
}

func TestNormalizeBotIntakeClearsHallucinatedRunForNonSteeringKinds(t *testing.T) {
	running := []BotIntakeRun{{RunID: "run_live_1", Task: "生成周报"}}
	for _, kind := range []string{"reply", "new", "ask", "status", "schedule"} {
		in := BotIntake{Kind: kind, RunID: "1", Told: "ok", Ack: "ok", Instruction: "do work"}
		if kind == "schedule" {
			h, m := 9, 0
			in.Schedule = &BotIntakeSchedule{Name: "daily check", Hour: &h, Minute: &m}
		}
		out := normalizeBotIntake(in, "hello", running, nil, nil)
		if out.RunID != "" || out.CommitmentID != "" {
			t.Fatalf("kind=%q leaked runID=%q commitmentID=%q", kind, out.RunID, out.CommitmentID)
		}
	}
	// Empty ask on non-Chinese content must not fall back to Chinese text.
	enAsk := normalizeBotIntake(BotIntake{Kind: "ask"}, "Could you help?", nil, nil, nil)
	if strings.Contains(enAsk.Ack, "你具体想") {
		t.Fatalf("English ask fallback leaked Chinese: %q", enAsk.Ack)
	}
}

func TestPreferOpenSpecCardNeverHijacksStatusOrStopOrSchedule(t *testing.T) {
	const tenant, user, bot = "t-spec-guard", "u1", "bot_guard"
	t.Cleanup(func() { desktopbot.ClearSpec(tenant, user, bot) })
	desktopbot.NoteSpec(tenant, user, bot, "目标：做英伟达股票分析\n还缺：交付形式（PDF 或正文）")

	for _, tc := range []struct {
		kind    string
		content string
	}{
		{"status", "那个 PDF 任务进度怎么样了"},
		{"stop", "取消 PDF 那个任务"},
		{"pause", "先暂停 PDF 任务"},
		{"continue", "继续用 PDF 做"},
		{"supplement", "顺便也导出 PDF"},
		{"change", "改成直接输出 PDF"},
		{"schedule", "每天提醒我看 PDF 报表"},
		{"reply", "我觉得 PDF 挺好看的哈哈"},
	} {
		in := BotIntake{Kind: tc.kind, RunID: "run_live", Ack: "ok", Told: "ok", Pace: tc.kind, Phase: "execute"}
		got := preferOpenSpecCard(tenant, user, bot, tc.content, in)
		if got.Kind != tc.kind {
			t.Fatalf("preferOpenSpecCard hijacked kind=%q (%q) into %+v", tc.kind, tc.content, got)
		}
	}

	if got := specGapQuestion("target date range"); got != "target date range?" {
		t.Fatalf("English specGapQuestion = %q, want ASCII ?", got)
	}
	if got := specGapQuestion("目标日期范围"); got != "目标日期范围？" {
		t.Fatalf("Chinese specGapQuestion = %q, want full-width ？", got)
	}
}

func TestEmptyLangFallbacksFollowContentScript(t *testing.T) {
	// Hub intentionally leaves lang="" for Latin/Cyrillic/Arabic scripts so
	// the LLM matches the user's real language. Host fallbacks must inspect
	// content instead of defaulting to Chinese.
	// Both Chinese variants (Hans and Hant) open with "好的", the English
	// one never does: that is the discriminator for whether the fallback
	// followed the content's script.
	if got := answerFallbackForContent("", "Yes, go ahead"); strings.Contains(got, "好的") {
		t.Fatalf("answerFallbackForContent(empty lang, en) leaked Chinese: %q", got)
	}
	if got := answerFallbackForContent("", "Oui, continuez"); strings.Contains(got, "好的") {
		t.Fatalf("answerFallbackForContent(empty lang, fr) leaked Chinese: %q", got)
	}
	if got := answerFallbackForContent("", "确认，继续"); !strings.Contains(got, "好的") {
		t.Fatalf("answerFallbackForContent(empty lang, zh) = %q, want Chinese", got)
	}

	heldEN := holdOpenSpec("goal: analyze logs", "Also include stderr", "", "timeout")
	if strings.Contains(heldEN.Ack, "没接住") {
		t.Fatalf("holdOpenSpec(empty lang, en) leaked Chinese: %q", heldEN.Ack)
	}
	heldZH := holdOpenSpec("目标：分析日志", "顺便带上错误输出", "", "timeout")
	if !strings.Contains(heldZH.Ack, "没接住") {
		t.Fatalf("holdOpenSpec(empty lang, zh) = %q, want Chinese", heldZH.Ack)
	}

	if got := parseBotIntakeAnswer("```json\n{\"ack\":\"Got it, continuing.\"}\n```"); got != "Got it, continuing." {
		t.Fatalf("fenced json answer = %q", got)
	}
	if got := parseBotIntakeAnswer("```\nGot it, continuing.\n```"); got != "Got it, continuing." {
		t.Fatalf("fenced prose answer = %q", got)
	}
	if got := parseBotIntakeAnswer("{truncated"); got != "" {
		t.Fatalf("truncated json leaked: %q", got)
	}
}

func TestParseBotIntakeToleratesStringifiedAndNullScheduleFields(t *testing.T) {
	raw := `{"kind":"schedule","run":"0","ack":"好，我每天早上 9 点帮你查天气。","pace":"schedule","schedule":{"mode":"create","name":"天气提醒","interval_minutes":null,"hour":"9","minute":"0","day_of_week":null}}`
	got, ok := parseBotIntake(raw)
	if !ok {
		t.Fatalf("parseBotIntake rejected stringified/null schedule fields: %s", raw)
	}
	if got.Kind != "schedule" || got.Schedule == nil {
		t.Fatalf("parsed = %+v, want schedule", got)
	}
	if got.Schedule.IntervalMinutes != 0 || got.Schedule.Hour == nil || *got.Schedule.Hour != 9 || got.Schedule.Minute == nil || *got.Schedule.Minute != 0 || got.Schedule.DayOfWeek != nil {
		t.Fatalf("schedule = %+v, want hour=9 minute=0 interval=0 day=nil", got.Schedule)
	}

	rawInterval := `{"kind":"schedule","run":0,"ack":"好的，每 15 分钟检查一次。","pace":"schedule","schedule":{"mode":"create","name":"巡检","interval_minutes":"15","hour":null,"minute":null,"day_of_week":null}}`
	got2, ok2 := parseBotIntake(rawInterval)
	if !ok2 || got2.Schedule == nil || got2.Schedule.IntervalMinutes != 15 || got2.Schedule.Hour != nil {
		t.Fatalf("stringified interval_minutes failed: ok=%v got=%+v", ok2, got2)
	}
}

func TestRetireOpenSpecSettlesUndecidedHoldOnConfirmationAndPreservesLang(t *testing.T) {
	svc, p, _ := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	bot := "b_undecided_go"
	desktopbot.ClearSpec(p.TenantID, p.UserID, bot)
	t.Cleanup(func() { desktopbot.ClearSpec(p.TenantID, p.UserID, bot) })

	// 1. Chinese raw undecided hold settled by "开工"
	undecidedZH := intakeFallbackDecisionForLang("整理一份产品发布清单", "zh", "timeout", "", "", nil)
	hold := svc.keepUndecidedOrderForLang(p, bot, "整理一份产品发布清单", "zh", "timeout", undecidedZH)
	if hold.Kind != "ask" || !hold.Spec {
		t.Fatalf("hold = %+v, want ask+spec", hold)
	}
	draft := desktopbot.SpecOf(p.TenantID, p.UserID, bot)
	if draft != "整理一份产品发布清单" {
		t.Fatalf("stored draft = %q", draft)
	}
	// Hold-back should NOT start the task.
	if stayed := retireOpenSpec(p.TenantID, p.UserID, bot, draft, "等等先别开始", "zh", "timeout"); stayed.Kind != "ask" {
		t.Fatalf("retireOpenSpec started on hold-back message: %+v", stayed)
	}
	// A fresh concrete message ("第二次安装时，签名冲突") must NOT be trapped
	// by an unwritten raw hold with "这句没接住", and must NOT echo the raw
	// user sentence inside a mechanical "好的，我这就继续处理「...」" template.
	fresh := retireOpenSpec(p.TenantID, p.UserID, bot, draft, "第二次安装时，签名冲突", "zh", "timeout")
	if fresh.Kind != "new" || fresh.Instruction != "第二次安装时，签名冲突" || strings.Contains(fresh.Ack, "没接住") {
		t.Fatalf("fresh concrete message was trapped by raw hold: %+v", fresh)
	}
	if strings.Contains(fresh.Ack, "继续处理「") || strings.Contains(fresh.Ack, "第二次安装时，签名冲突") {
		t.Fatalf("fresh concrete message echoed raw text in template ack: %+v", fresh)
	}
	// Restore raw undecided hold to verify "开工" still settles it.
	desktopbot.NoteUndecidedSpec(p.TenantID, p.UserID, bot, draft)
	// "开工" must clear the raw undecided hold and start the task.
	started := retireOpenSpec(p.TenantID, p.UserID, bot, draft, "开工", "zh", "timeout")
	if started.Kind != "new" || started.Instruction != "整理一份产品发布清单" || !started.Spec {
		t.Fatalf("retireOpenSpec(开工) = %+v, want kind=new with held draft", started)
	}
	if still := desktopbot.SpecOf(p.TenantID, p.UserID, bot); still != "" {
		t.Fatalf("open spec was not cleared after confirmation: %q", still)
	}

	// 2. English raw undecided hold settled by "go ahead" keeps English ack
	undecidedEN := intakeFallbackDecisionForLang("Draft release checklist for 你好 module", "en", "timeout", "", "", nil)
	_ = svc.keepUndecidedOrderForLang(p, bot, "Draft release checklist for 你好 module", "en", "timeout", undecidedEN)
	draftEN := desktopbot.SpecOf(p.TenantID, p.UserID, bot)
	startedEN := retireOpenSpec(p.TenantID, p.UserID, bot, draftEN, "go ahead", "en", "timeout")
	if startedEN.Kind != "new" || startedEN.Instruction != "Draft release checklist for 你好 module" {
		t.Fatalf("retireOpenSpec(go ahead) = %+v", startedEN)
	}
	if strings.Contains(startedEN.Ack, "我按这个做") || strings.Contains(startedEN.Ack, "开工") {
		t.Fatalf("English undecided hold confirmation leaked Chinese ack: %q", startedEN.Ack)
	}

	// 3. Explicit in.Lang="en" overrides Chinese characters in content for fallbacks.
	norm := normalizeBotIntakeForLang(BotIntake{Kind: "new", Ack: ""}, "translate 你好 to English", "en", nil, nil, nil)
	if strings.Contains(norm.Ack, "我按这个做") {
		t.Fatalf("normalizeBotIntakeForLang(en) leaked Chinese fallback: %q", norm.Ack)
	}
	enforced := enforceIntakeAskForLang("translate 你好", "en", BotIntake{Kind: "ask", Instruction: "translate 你好", Ack: "", Told: ""})
	if enforced.Kind != "new" || strings.Contains(enforced.Ack, "我按这个做") {
		t.Fatalf("enforceIntakeAskForLang(en) leaked Chinese fallback: %+v", enforced)
	}
}

func TestValidIntakeScheduleDefaultsNilMinuteToZeroWhenHourGiven(t *testing.T) {
	hour := 9
	sched, ok := validIntakeSchedule(&BotIntakeSchedule{Name: "weather", Mode: "create", Hour: &hour, Minute: nil})
	if !ok || sched == nil || sched.Hour == nil || *sched.Hour != 9 || sched.Minute == nil || *sched.Minute != 0 {
		t.Fatalf("validIntakeSchedule(hour=9, minute=nil) = ok=%v sched=%+v, want 09:00", ok, sched)
	}
	// Minute without hour is still invalid.
	min := 30
	if _, ok := validIntakeSchedule(&BotIntakeSchedule{Name: "weather", Mode: "create", Hour: nil, Minute: &min}); ok {
		t.Fatal("validIntakeSchedule must reject minute without hour")
	}
}

func TestIntakeTriesLatePassBeforeRetiringOpenUndecidedHold(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)

	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()

	bot := "bot_late_over_undecided"
	desktopbot.NoteUndecidedSpec(p.TenantID, p.UserID, bot, "下次可以过一段时间再复查状态")

	calls := 0
	classify := func(_ context.Context, _, _ string) (string, error) {
		calls++
		if calls == 1 {
			// Primary pass returned verbose non-JSON prose.
			return "我来分析一下用户这句话的意思，看起来是关于下次发布后延后检查审核状态的偏好。", nil
		}
		// Compact late pass succeeds with a natural humanized reply.
		return `{"kind":"new","run":0,"instruction":"记住并在下次发布后延后一段时间再检查审核状态","ack":"好，记住啦，下次发完我会先等审核过一会儿再去复查。","pace":"direct","phase":"execute","spec":false}`, nil
	}

	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   bot,
		Content: "下次发完可以过一段时间再检查，避开审核 时间",
		Lang:    "zh",
	}, classify)
	if err != nil {
		t.Fatalf("IntakeBotMessage: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected primary + late pass (2 calls), got %d", calls)
	}
	if got.Ack != "好，记住啦，下次发完我会先等审核过一会儿再去复查。" {
		t.Fatalf("expected humanized late-pass ack, got %+v", got)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, bot) != "" {
		t.Fatalf("stale undecided hold should be cleared after late pass, got %q", desktopbot.SpecOf(p.TenantID, p.UserID, bot))
	}
}

func TestParseBotIntakeRecoversJSONAfterUnbalancedProseBrace(t *testing.T) {
	for _, raw := range []string{
		"Thinking: maybe format as {kind: new without closing brace...\n```json\n{\"kind\":\"new\",\"run\":0,\"instruction\":\"下次发完延后复查\",\"ack\":\"好，下次发完我先等审核过一会儿再查。\",\"pace\":\"direct\",\"phase\":\"execute\",\"spec\":false,\"schedule\":\"\"}\n```",
		"Thinking: {foo \"unclosed quote in prose\n{\"kind\":\"new\",\"run\":0,\"instruction\":\"下次发完延后复查\",\"ack\":\"好，下次发完我先等审核过一会儿再查。\",\"pace\":\"direct\",\"phase\":\"execute\",\"spec\":false}",
	} {
		parsed, ok := parseBotIntake(raw)
		if !ok {
			t.Fatalf("parseBotIntake failed to recover valid JSON from %q", raw)
		}
		if parsed.Kind != "new" || parsed.Ack != "好，下次发完我先等审核过一会儿再查。" {
			t.Fatalf("unexpected parsed decision: %+v", parsed)
		}
	}
}



