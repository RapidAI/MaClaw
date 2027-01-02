package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

func finishRunSteps(t *testing.T, run string) {
	t.Helper()
	desktopRecStateMu.Lock()
	desktopRecRunSteps[run] = true
	desktopRecStateMu.Unlock()
	t.Cleanup(func() {
		desktopRecStateMu.Lock()
		delete(desktopRecRunSteps, run)
		desktopRecStateMu.Unlock()
		desktopClearFinish(run)
		desktopRunFactMu.Lock()
		delete(desktopRunFacts, run)
		desktopRunFactMu.Unlock()
		desktopContinueTried.Delete(run)
	})
}

func paymentFinishEpisode(t *testing.T, run, evidence string) agentruntime.Scope {
	t.Helper()
	oldLedger := desktopLedgerDir
	dir := t.TempDir()
	desktopLedgerDir = func() string { return dir }
	base := agentruntime.Scope{TenantID: "tenant-payfinish", UserID: "alice", InstanceID: "payfinish-bot"}
	originRun := run + "-origin"
	origin := base
	origin.RunID = originRun
	continuation := base
	continuation.RunID = run
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		for _, id := range []string{originRun, run} {
			desktopLedgerRunKeys.Delete(id)
			browser.ClearRunCheckoutCommit(id)
			desktopOrderSnapshotClear(id)
		}
	})
	desktopBeginPaymentEpisode(origin)
	desktopMarkPaymentHandBack(continuation)
	if evidence != "" {
		var flags browser.BrowserPageFlags
		switch evidence {
		case "order_success":
			flags.OrderSuccess = true
		case "payment_failed":
			flags.PaymentFailed = true
		default:
			t.Fatalf("unknown payment evidence %q", evidence)
		}
		text, err := desktopActionText(continuation, &browser.BrowserActionResult{
			Display: "order page",
			Data:    map[string]interface{}{"page_flags": flags},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := finishDesktopActionPhase(continuation, text, nil, "execute"); err != nil {
			t.Fatal(err)
		}
	}
	return continuation
}

func TestRunFinishAskUsesQuestionAsUserFacingSentence(t *testing.T) {
	run := "run-finish-ask-sentence"
	finishRunSteps(t, run)
	question := "这一步会提交订单或付款（页面脚本）。请核对商品、数量、收货地址和应付总额后，回复「确认支付 金额」。"
	msg := agentservice.Message{
		Content: question,
		Metadata: map[string]string{
			"response_source":   "ask_user",
			"ask_user_question": question,
		},
	}
	out := desktopTaskOutcomeMetadata(run, msg)
	if out[agentservice.TaskOutcomeKey] != agentservice.TaskOutcomeAwaitingUser {
		t.Fatalf("outcome %q", out[agentservice.TaskOutcomeKey])
	}
	if out["send_to_user"] != question || out["send_to_user_kind"] != "ask" {
		t.Fatalf("user-facing ask = %q kind %q", out["send_to_user"], out["send_to_user_kind"])
	}
	if strings.Contains(out["send_to_user"], "这一步没能做成") {
		t.Fatalf("failure report leaked into ask: %q", out["send_to_user"])
	}
}

func TestRunFinishPaymentSuccessReportsMechanicalOrderSummary(t *testing.T) {
	run := "run-finish-payment-success"
	finishRunSteps(t, run)
	paymentFinishEpisode(t, run, "order_success")
	desktopOrderSnapshots.Store(run, browser.ShopReadback{
		OrderIDs:      []string{"ORDER-123"},
		PaymentStatus: "支付成功",
		Address:       "北京市海淀区 1 号 张三 13800000000",
		Lines:         []browser.ShopLine{{Title: "机械键盘", Qty: 1, Price: "¥199.00"}},
		Total:         "¥199.00",
	})
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": "买好了。"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: "买好了。"})
	if md[agentservice.TaskOutcomeKey] != agentservice.TaskOutcomeDone || md["outcome_status"] != "success" {
		t.Fatalf("successful payment was not a successful receipt: %v", md)
	}
	got := md["send_to_user"]
	for _, want := range []string{"购物成功", "支付结果：成功", "ORDER-123", "机械键盘 ×1 ¥199.00", "北京市海淀区", "总额", "¥199.00"} {
		if !strings.Contains(got, want) {
			t.Fatalf("receipt missing %q: %q", want, got)
		}
	}
}

func TestRunFinishPaymentFailureOverridesModelDone(t *testing.T) {
	run := "run-finish-payment-failed"
	finishRunSteps(t, run)
	paymentFinishEpisode(t, run, "payment_failed")
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": "买好了。"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: "买好了。"})
	if md[agentservice.TaskOutcomeKey] != agentservice.TaskOutcomeBlocked {
		t.Fatalf("failed payment stayed done: %v", md)
	}
	if md["outcome_status"] != "failure" || md["outcome_blocker"] != "payment_failed" {
		t.Fatalf("failed payment fields: %v", md)
	}
	if got := md["send_to_user"]; !strings.Contains(got, "购物失败") || !strings.Contains(got, "支付失败") {
		t.Fatalf("failed payment sentence: %q", got)
	}
	var facts []agentservice.VerificationFact
	if err := json.Unmarshal([]byte(md[agentservice.VerificationFactsKey]), &facts); err != nil {
		t.Fatal(err)
	}
	for _, fact := range facts {
		if fact.Kind == "payment_confirmed" {
			t.Fatalf("failed payment was reported as confirmed: %#v", facts)
		}
	}
}

func TestRunFinishPaymentVerificationWithoutEvidenceIsUnverified(t *testing.T) {
	run := "run-finish-payment-unverified"
	finishRunSteps(t, run)
	scope := paymentFinishEpisode(t, run, "")
	if episode, ok := desktopPaymentEpisodeFor(scope); !ok || episode.State != desktopPaymentVerifying {
		t.Fatalf("episode did not start verifying: %#v", episode)
	}
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": "买好了。"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: "买好了。"})
	if md[agentservice.TaskOutcomeKey] != agentservice.TaskOutcomeUnverified {
		t.Fatalf("unverified payment outcome: %v", md)
	}
	if md["outcome_status"] != "failure" || md["outcome_blocker"] != "payment_unverified" {
		t.Fatalf("unverified payment fields: %v", md)
	}
	if got := md["send_to_user"]; !strings.Contains(got, "没能从页面机械核验") || !strings.Contains(got, "我的订单") || !strings.Contains(got, "核验支付结果") {
		t.Fatalf("unverified payment sentence: %q", got)
	}
	if episode, ok := desktopPaymentEpisodeFor(scope); !ok || episode.State != desktopPaymentUnverified {
		t.Fatalf("verification episode was not closed as unverified: %#v", episode)
	}
	var facts []agentservice.VerificationFact
	if err := json.Unmarshal([]byte(md[agentservice.VerificationFactsKey]), &facts); err != nil {
		t.Fatal(err)
	}
	for _, fact := range facts {
		if fact.Kind == "payment_confirmed" {
			t.Fatalf("unverified payment was reported as confirmed: %#v", facts)
		}
	}
}

func TestRunFinishPaymentSuccessStaysVisibleWhenLaterStepFails(t *testing.T) {
	got := desktopRunFinishSentence(desktopRunFinish{
		Status:  "failure",
		Blocker: "resource",
		Results: []string{"支付结果：成功", "订单核对：ORDER-123"},
	})
	for _, want := range []string{"购物成功", "支付结果：成功", "ORDER-123", "整个任务最后没能完成"} {
		if !strings.Contains(got, want) {
			t.Fatalf("failure receipt missing %q: %q", want, got)
		}
	}
}

func TestRunFinishPaymentAwaitingUserDoesNotSettleVerification(t *testing.T) {
	run := "run-finish-payment-awaiting"
	finishRunSteps(t, run)
	scope := paymentFinishEpisode(t, run, "")
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{
		Content:  "需要先登录。",
		Metadata: map[string]string{"response_source": "ask_user"},
	})
	if md[agentservice.TaskOutcomeKey] != agentservice.TaskOutcomeAwaitingUser {
		t.Fatalf("ask-user pause outcome: %v", md)
	}
	if episode, ok := desktopPaymentEpisodeFor(scope); !ok || episode.State != desktopPaymentVerifying {
		t.Fatalf("ask-user pause settled the verification episode: %#v", episode)
	}
}

func TestDesktopRunContinuePromptNamesSuccessImprovement(t *testing.T) {
	got := desktopRunContinuePrompt("success", "", "给少数类加权后再训一轮")
	if !strings.Contains(got, "上一步已经做成") || !strings.Contains(got, "给少数类加权后再训一轮") {
		t.Fatalf("success continuation prompt %q", got)
	}
	if strings.Contains(got, "上一步没有做成") || strings.Contains(got, "卡在。") {
		t.Fatalf("success continuation uses the failure prompt %q", got)
	}
}

func TestDesktopRunContinuePromptKeepsFailureBlocker(t *testing.T) {
	got := desktopRunContinuePrompt("failure", "resource", "我换一种做法再试")
	if !strings.Contains(got, "上一步没有做成") || !strings.Contains(got, "我换一种做法再试") {
		t.Fatalf("failure continuation prompt %q", got)
	}
}

func TestRunFinishContinuationFailureRewritesTheStoredOutcome(t *testing.T) {
	d100Env(t)
	run := "run-finish-continue-fails"
	finishRunSteps(t, run)
	metric := 0.62
	if err := desktopLongJobSave(&desktopLongJob{
		ID: "job_continue_fails", SourceRun: run, Status: "done",
		Decision: "continue", DecisionReason: "再训一轮",
		RoundMetric: &metric, RoundMetricName: "f1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": "这一轮可以用。"}); err != nil {
		t.Fatal(err)
	}
	oldSend := desktopRunContinueSend
	continueStatus := ""
	desktopRunContinueSend = func(ctx context.Context, svc *agentservice.Service, p agentservice.Principal, instanceID, sessionID, runID, status, blocker, plan string) error {
		continueStatus = status
		return errors.New("continuation unavailable")
	}
	t.Cleanup(func() { desktopRunContinueSend = oldSend })
	server := &HTTPServer{}
	out := server.decorateAssistantMessageMetadata(context.Background(), agentservice.Principal{}, agentservice.Instance{ID: "inst-fin"}, agentservice.Session{}, agentservice.Run{ID: run, InstanceID: "inst-fin"}, agentservice.Message{Content: `{"f1":0.62}`}, corelib.AppConfig{})
	if out["outcome_next"] != "ask_user" || out["outcome_remediated"] != "true" {
		t.Fatalf("terminal fields %v", out)
	}
	if continueStatus != "success" {
		t.Fatalf("continuation was not told the original outcome status: %q", continueStatus)
	}
	stored, ok := desktopLoadStoredRunFinish(run)
	if !ok {
		t.Fatal("finish record missing")
	}
	if stored.Next != "ask_user" || !stored.Remediated {
		t.Fatalf("stored finish was not rewritten after continuation failure: %+v", stored)
	}
	if stored.Status != "success" || strings.Join(stored.Results, "\n") == "" {
		t.Fatalf("continuation startup failure rewrote the original success: %+v", stored)
	}
	sentence := desktopRunFinishSentence(stored)
	if strings.Contains(sentence, "接下来我继续改进") || strings.Contains(sentence, "这一步没能做成") {
		t.Fatalf("stored sentence misstates the terminal outcome: %q", sentence)
	}
	if !strings.Contains(sentence, "我没能自己接着改进") {
		t.Fatalf("stored sentence does not explain why the success needs the person: %q", sentence)
	}
}

func TestRunFinishSuccessStatesTheResult(t *testing.T) {
	d100Env(t)
	run := "run-finish-ok"
	finishRunSteps(t, run)
	metric := 0.91
	if err := desktopLongJobSave(&desktopLongJob{
		ID: "job_ok", SourceRun: run, Status: "done", RoundMetric: &metric, RoundMetricName: "f1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": "分类可用。"}); err != nil {
		t.Fatal(err)
	}
	raw := `{"f1":0.91,"auc":0.8}` + "\nBEST_VAL_METRICS"
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: raw})
	if md[agentservice.TaskOutcomeKey] != agentservice.TaskOutcomeDone {
		t.Fatalf("outcome %v", md)
	}
	got := md["send_to_user"]
	if strings.HasPrefix(got, "做成了。") || !strings.Contains(got, "f1 0.91") || !strings.Contains(got, "分类可用。") {
		t.Fatalf("sentence %q", got)
	}
	if strings.Contains(got, "BEST_VAL_METRICS") || strings.Contains(got, "{") {
		t.Fatalf("raw leaked %q", got)
	}
	if md["outcome_status"] != "success" || md["outcome_next"] != "none" {
		t.Fatalf("fields %v", md)
	}
	var facts []agentservice.VerificationFact
	if err := json.Unmarshal([]byte(md[agentservice.VerificationFactsKey]), &facts); err != nil || len(facts) != 1 {
		t.Fatalf("verification facts=%q err=%v", md[agentservice.VerificationFactsKey], err)
	}
	if facts[0].Kind != "longjob_metric" || !strings.Contains(facts[0].Summary, "f1 0.91") || strings.Contains(facts[0].Summary, "分类可用") {
		t.Fatalf("verification facts mixed in model prose: %#v", facts)
	}
	body, err := os.ReadFile(md["outcome_record"])
	if err != nil || !strings.Contains(string(body), "BEST_VAL_METRICS") {
		t.Fatalf("record %s %v", body, err)
	}
}

func TestRunFinishVerificationFactsMarkSuccessfulStepsAsInference(t *testing.T) {
	d100Env(t)
	run := "run-finish-inferred"
	finishRunSteps(t, run)
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": "做好了。"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: "做好了。"})
	if md[agentservice.TaskOutcomeKey] != agentservice.TaskOutcomeDone {
		t.Fatalf("outcome metadata=%v", md)
	}
	var facts []agentservice.VerificationFact
	if err := json.Unmarshal([]byte(md[agentservice.VerificationFactsKey]), &facts); err != nil || len(facts) != 1 {
		t.Fatalf("verification facts=%q err=%v", md[agentservice.VerificationFactsKey], err)
	}
	if facts[0].Kind != "desktop_steps_succeeded" || !strings.Contains(facts[0].Summary, "间接证据") {
		t.Fatalf("inferred verification facts=%#v", facts)
	}
}

func TestRunFinishUndeclaredSuccessKeepsTheFinalAnswer(t *testing.T) {
	run := "run-finish-undeclared-answer"
	finishRunSteps(t, run)
	answer := "搞定。Mac mini 内存占用前 10 的进程已列在上面的表里：第一是 WindowServer（280 MB），整体内存很空闲。"
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: answer})
	if md[agentservice.TaskOutcomeKey] != agentservice.TaskOutcomeDone || md["task_outcome_evidence"] != "undeclared" {
		t.Fatalf("undeclared successful work outcome=%v", md)
	}
	if got := md["send_to_user"]; !strings.Contains(got, "WindowServer") || !strings.Contains(got, "内存很空闲") {
		t.Fatalf("undeclared final answer was replaced by a bare receipt: %q", got)
	}
}

func TestRunFinishCountsDeliveredFileAsHostDeliveryEvidence(t *testing.T) {
	run := "run-finish-delivered-file"
	finishRunSteps(t, run)
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": "成都天气PDF已发送。"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{
		Content: "成都天气PDF已发送。",
		Attachments: []agent.MessageAttachment{{
			Type: "file", FileName: "成都天气.pdf", MimeType: "application/pdf",
			Data: "JVBERi0xLjQ=", Size: 8, Delivery: agent.AttachmentDeliveryFile,
		}},
	})
	var facts []agentservice.VerificationFact
	if err := json.Unmarshal([]byte(md[agentservice.VerificationFactsKey]), &facts); err != nil {
		t.Fatalf("verification facts=%q err=%v", md[agentservice.VerificationFactsKey], err)
	}
	found := false
	for _, fact := range facts {
		if fact.Kind == "message_sent_confirmed" && fact.Source == "desktop_deliver" && strings.Contains(fact.Summary, "成都天气.pdf") {
			found = true
		}
	}
	if !found {
		t.Fatalf("delivered attachment was not host delivery evidence: %#v", facts)
	}
}

func TestRunFinishCountsSeparateFileMessageAsHostDeliveryEvidence(t *testing.T) {
	run := "run-finish-separate-file"
	finishRunSteps(t, run)
	desktopNoteFileClaim(run, "", []byte("%PDF-1.4"), "成都天气.pdf")
	t.Cleanup(func() {
		desktopFileClaimMu.Lock()
		delete(desktopFileClaimsByRun, run)
		desktopFileClaimMu.Unlock()
	})
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": "成都天气PDF已发送。"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: "成都天气PDF已发送。"})
	var facts []agentservice.VerificationFact
	if err := json.Unmarshal([]byte(md[agentservice.VerificationFactsKey]), &facts); err != nil {
		t.Fatalf("verification facts=%q err=%v", md[agentservice.VerificationFactsKey], err)
	}
	found := false
	for _, fact := range facts {
		if fact.Kind == "message_sent_confirmed" && fact.Source == "desktop_deliver" && strings.Contains(fact.Summary, "独立聊天消息") {
			found = true
		}
	}
	if !found {
		t.Fatalf("separate file message was not host delivery evidence: %#v", facts)
	}
}

func TestRunFinishDropsClassifierStateAfterTheRecordIsStored(t *testing.T) {
	run := "run-finish-cleanup"
	finishRunSteps(t, run)
	desktopNoteRunBlocker(run, "infra_timeout")
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "failed", "text": "浏览器没响应"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: "trace"})
	if md["outcome_record"] == "" {
		t.Fatalf("no outcome record: %v", md)
	}
	if _, err := os.Stat(md["outcome_record"]); err != nil {
		t.Fatal(err)
	}
	desktopRunFactMu.Lock()
	_, kept := desktopRunFacts[run]
	desktopRunFactMu.Unlock()
	if kept {
		t.Fatal("terminal run classifier state was kept after the durable finish record")
	}
	if _, kept := desktopContinueTried.Load(run); kept {
		t.Fatal("terminal continuation marker was kept after the durable finish record")
	}
}

func TestRunFinishFailureNamesTheUnblockCondition(t *testing.T) {
	run := "run-finish-login"
	finishRunSteps(t, run)
	desktopNoteRunBlocker(run, "login_wall")
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "failed", "text": `{"err":"timeout"}`}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: `{"err":"cdp timeout","log":"stack"}`})
	if md[agentservice.TaskOutcomeKey] != agentservice.TaskOutcomeBlocked {
		t.Fatalf("outcome %v", md)
	}
	got := md["send_to_user"]
	// 2026-12-08: the lead no longer opens with the stock 「这一步没能做成。」
	// for every failure; a login blocker says so in its own words.
	if strings.HasPrefix(got, "这一步没能做成") {
		t.Fatalf("the stock lead is back: %q", got)
	}
	if !strings.Contains(got, "登录") || !strings.Contains(got, "你在这个桌面完成登录或验证") || !strings.Contains(got, "接着做") {
		t.Fatalf("sentence %q", got)
	}
	if strings.Contains(got, "cdp") || strings.Contains(got, "{") {
		t.Fatalf("raw leaked %q", got)
	}
	if md["outcome_status"] != "failure" || md["outcome_blocker"] != "login" || md["outcome_next"] != "ask_user" {
		t.Fatalf("fields %v", md)
	}
	if strings.Contains(got, "我已经自己试过处理") {
		t.Fatalf("claimed a remedy that did not happen: %q", got)
	}
}

func TestRunFinishFailureCarriesTheModelsDiagnosis(t *testing.T) {
	run := "run-finish-diagnosis"
	finishRunSteps(t, run)
	diagnosis := `Mac mini 的状态检查这次没能完成：我能连上的那台装了 MaClaw 的电脑是一台 Windows 机器，不是 Mac mini，探测它的 22 端口也没有 SSH 服务。

要查 Mac mini，需要你帮一件事（任选其一）：
1. 在 Mac mini 上装好并登录 MaClaw 应用；
2. 或者告诉我 Mac mini 的局域网 IP 并开启远程登录。你选哪种方式，我马上继续。`
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "failed", "text": diagnosis}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: diagnosis})
	got := md["send_to_user"]
	if strings.HasPrefix(got, "这一步没能做成") {
		t.Fatalf("the stock lead is back: %q", got)
	}
	if !strings.Contains(got, "没做成") && !strings.Contains(got, "卡在") && !strings.Contains(got, "没能") {
		t.Fatalf("missing status lead: %q", got)
	}
	if !strings.Contains(got, "Windows 机器") || !strings.Contains(got, "22 端口") || !strings.Contains(got, "局域网 IP") {
		t.Fatalf("model diagnosis dropped: %q", got)
	}
	if strings.Contains(got, "你告诉我卡在哪一步") {
		t.Fatalf("contentless tail survived next to a real diagnosis: %q", got)
	}
	stored, ok := desktopLoadStoredRunFinish(run)
	if !ok || !strings.Contains(stored.Report, "Windows 机器") || !strings.Contains(desktopRunFinishSentence(stored), "局域网 IP") {
		t.Fatalf("stored finish lost the report: %+v ok=%v", stored, ok)
	}
}

func TestRunFinishFailureDropsBareFailureDeclarations(t *testing.T) {
	run := "run-finish-bare-failure"
	finishRunSteps(t, run)
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "failed", "text": "还是不行"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: `{"still":"down"}`})
	got := md["send_to_user"]
	if strings.Contains(got, "还是不行") {
		t.Fatalf("bare failure declaration echoed as a report: %q", got)
	}
	if strings.Contains(got, "still") || strings.Contains(got, "{") {
		t.Fatalf("raw leaked %q", got)
	}
}

func TestRunFinishPaymentNamesThePaymentStep(t *testing.T) {
	run := "run-finish-payment"
	finishRunSteps(t, run)
	desktopNoteRunBlocker(run, "payment_confirm")
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "failed", "text": "等待支付"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: "payment page"})
	got := md["send_to_user"]
	if md["outcome_blocker"] != "payment" || md["outcome_next"] != "ask_user" {
		t.Fatalf("fields %v", md)
	}
	if !strings.Contains(got, "支付这一步还没有完成") || !strings.Contains(got, "完成支付") || !strings.Contains(got, "核对订单和支付结果") {
		t.Fatalf("sentence %q", got)
	}
	if strings.Contains(got, "就差你确认一下") {
		t.Fatalf("payment fell back to the generic permission sentence: %q", got)
	}
}

func TestRunFinishFailureNamesAnUnavailableComputer(t *testing.T) {
	run := "run-finish-computer"
	finishRunSteps(t, run)
	desktopNoteRunBlocker(run, "desktop_unavailable")
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "failed", "text": "没有做成"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: "no docker service is assigned"})
	got := md["send_to_user"]
	if md["outcome_blocker"] != "computer" || md["outcome_next"] != "ask_user" {
		t.Fatalf("fields %v", md)
	}
	if !strings.Contains(got, "这台 Bot 的电脑现在不可用") || !strings.Contains(got, "有桌面服务的节点，或改用云端电脑") {
		t.Fatalf("sentence %q", got)
	}
	if strings.Contains(got, "指出卡在哪一步") {
		t.Fatalf("configuration failure fell back to the generic suggestion: %q", got)
	}
}

func TestRunFinishFailureNamesWhyTheComputerDidNotOpen(t *testing.T) {
	run := "run-finish-computer-detail"
	finishRunSteps(t, run)
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "i", RunID: run}
	wakeErr := errors.New("docker service rejected the desktop request (HTTP 400): invalid desktop request: desktop supervisor returned no endpoint")
	desktopNoteWorkStep(scope, "script", wakeErr)
	desktopNoteRunBlocker(run, "desktop_unavailable")
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "failed", "text": "没有做成"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: "x"})
	got := md["send_to_user"]
	if md["outcome_blocker"] != "computer" || md["outcome_next"] != "ask_user" {
		t.Fatalf("fields %v", md)
	}
	if !strings.Contains(got, "电脑没能打开") || !strings.Contains(got, "桌面服务没能给出屏幕") || strings.Contains(got, "HTTP 400") {
		t.Fatalf("sentence names the cause, not the HTTP body: %q", got)
	}
	stored, ok := desktopLoadStoredRunFinish(run)
	if !ok || stored.Detail == "" || !strings.Contains(desktopRunFinishSentence(stored), "桌面服务没能给出屏幕") {
		t.Fatalf("stored finish lost the cause: %+v ok=%v", stored, ok)
	}
}

func TestRunFinishContinuesWhenTheBotCanFixIt(t *testing.T) {
	run := "run-finish-retry"
	finishRunSteps(t, run)
	desktopNoteRunBlocker(run, "infra_timeout")
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "failed", "text": "浏览器没响应"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: "trace:\n" + strings.Repeat("x", 40)})
	if md["outcome_next"] != "improve" || md["outcome_blocker"] != "resource" || !strings.Contains(md["send_to_user"], "换个做法再试") {
		t.Fatalf("should continue without a terminal sentence: %v", md)
	}
	child := "run-finish-retry-2"
	finishRunSteps(t, child)
	desktopContinueTried.Store(child, "resource")
	desktopNoteRunBlocker(child, "infra_timeout")
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: child}, map[string]any{"outcome": "failed", "text": "还是不行"}); err != nil {
		t.Fatal(err)
	}
	again := desktopTaskOutcomeMetadata(child, agentservice.Message{Content: `{"still":"down"}`})
	got := again["send_to_user"]
	if again["outcome_next"] != "ask_user" || again["outcome_remediated"] != "true" {
		t.Fatalf("second try %v", again)
	}
	if strings.HasPrefix(got, "这一步没能做成") {
		t.Fatalf("the stock lead is back: %q", got)
	}
	if !strings.Contains(got, "我自己试过处理") || !strings.Contains(got, "接手") {
		t.Fatalf("sentence %q", got)
	}
	if strings.Contains(got, "still") || strings.Contains(got, "{") {
		t.Fatalf("raw leaked %q", got)
	}
}


// 2026-12-08: every failure used to open with the same 「这一步没能做成。」,
// so a thread of failures read like a form letter in front of the model's
// own explanation. Each blocker now says so in its own words.
func TestRunFinishFailureLeadWordingDiffersPerBlocker(t *testing.T) {
	leads := map[string]string{}
	for _, blocker := range []string{"login", "permission", "missing_info", "account", "computer", "resource", "payment_failed", "payment_unverified", "payment_canceled"} {
		lead := desktopRunFailureLead(desktopRunFinish{Blocker: blocker})
		if strings.Contains(lead, "这一步没能做成") {
			t.Fatalf("%s still opens with the stock lead: %q", blocker, lead)
		}
		if lead == "" {
			t.Fatalf("%s has no lead", blocker)
		}
		if prev, ok := leads[lead]; ok {
			t.Fatalf("%s and %s share a lead: %q", blocker, prev, lead)
		}
		leads[lead] = blocker
	}
}

// The Hub reads a finished run's sentence back to see whether it already
// carries a receipt (it must not put a second "not done" line in front of
// one). That check and this lead must not drift apart, so every lead this
// package can write has to open with a word the Hub knows
// (corelib/desktopbot).
func TestRunFinishFailureLeadIsRecognizedByTheSharedContract(t *testing.T) {
	for _, f := range []desktopRunFinish{
		{Blocker: "login"},
		{Blocker: "login", Handoff: true, Detail: "同一个卡点反复出现"},
		{Blocker: "permission"},
		{Blocker: "missing_info"},
		{Blocker: "missing_info", Unblock: []string{"收货地址"}},
		{Blocker: "account"},
		{Blocker: "computer"},
		{Blocker: "computer", Detail: "连接被拒绝"},
		{Blocker: "computer", Handoff: true, Detail: "同一个卡点反复出现"},
		{Blocker: "resource"},
		{Blocker: "resource", Remediated: true},
		{Blocker: "payment"},
		{Blocker: "payment_failed"},
		{Blocker: "payment_unverified"},
		{Blocker: "payment_canceled"},
		{},
		{Unblock: []string{"收货地址"}},
		{Remediated: true},
	} {
		lead := desktopRunFailureLead(f)
		if !desktopbot.IsFailureLeadSentence(lead) {
			t.Fatalf("lead the Hub cannot recognize: %q", lead)
		}
	}
}

func TestRunFinishSuccessNamesAndStartsAnImprovement(t *testing.T) {
	d100Env(t)
	run := "run-finish-improve"
	finishRunSteps(t, run)
	metric := 0.62
	if err := desktopLongJobSave(&desktopLongJob{
		ID: "job_improve", SourceRun: run, Status: "done",
		Decision: "continue", DecisionReason: "给少数类加权后再训一轮",
		RoundMetric: &metric, RoundMetricName: "f1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": "这一轮可以用。"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: `{"f1":0.62}`})
	got := md["send_to_user"]
	if md["outcome_status"] != "success" || md["outcome_next"] != "improve" || md["outcome_plan"] != "给少数类加权后再训一轮" {
		t.Fatalf("fields %v", md)
	}
	if strings.HasPrefix(got, "做成了。") || !strings.Contains(got, "接下来我继续改进：给少数类加权后再训一轮") || strings.Contains(got, "{") {
		t.Fatalf("sentence %q", got)
	}
	stored, ok := desktopStoredFinishSentence(run)
	if !ok || !strings.Contains(stored, "给少数类加权后再训一轮") {
		t.Fatalf("stored sentence lost the improvement plan: %q ok=%v", stored, ok)
	}

	ask := "run-finish-ask-improve"
	finishRunSteps(t, ask)
	if err := desktopLongJobSave(&desktopLongJob{
		ID: "job_ask_improve", SourceRun: ask, Status: "done",
		Decision: "ask_user", DecisionReason: "要不要改目标指标",
		RoundMetric: &metric, RoundMetricName: "f1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: ask}, map[string]any{"outcome": "done", "text": "这一轮可以用。"}); err != nil {
		t.Fatal(err)
	}
	asked := desktopTaskOutcomeMetadata(ask, agentservice.Message{Content: "done"})
	if asked["outcome_next"] != "ask_user" || !strings.Contains(asked["send_to_user"], "这一步要你定：要不要改目标指标") {
		t.Fatalf("ask %v", asked)
	}

	blocked := "run-finish-no-improve"
	finishRunSteps(t, blocked)
	if err := desktopLongJobSave(&desktopLongJob{
		ID: "job_no_metric", SourceRun: blocked, Status: "done",
		Decision: "continue", DecisionReason: "再训一轮",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: blocked}, map[string]any{"outcome": "done", "text": "先这样。"}); err != nil {
		t.Fatal(err)
	}
	stopped := desktopTaskOutcomeMetadata(blocked, agentservice.Message{Content: "done"})
	if stopped["outcome_next"] != "none" || strings.Contains(stopped["send_to_user"], "接下来我继续改进") {
		t.Fatalf("preconditions not met but it improved: %v", stopped)
	}
}

func TestRunFinishLongTextReportIsNotDiscarded(t *testing.T) {
	d100Env(t)
	run := "run-finish-long-report"
	finishRunSteps(t, run)
	report := "Mac mini 在线且运行正常（znsoft@192.168.1.155）。\n\n" +
		"**负载**\n- Load average 1.77 / 1.56 / 1.53，CPU 空闲约 88%。\n\n" +
		"**内存**\n- 16 GB 中已用 15 GB，但 swap 为 0。\n\n" +
		"**磁盘**\n- 1.8 TB 已用 407 GB（23%），剩余 1.4 TB。\n\n" +
		"总体：机器状态良好，唯一要留意的是内存偏紧。"
	if len([]rune(report)) <= 160 {
		t.Fatalf("test report must exceed the old receipt cap, len=%d", len([]rune(report)))
	}
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": report}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: report})
	got := md["send_to_user"]
	for _, want := range []string{"Load average 1.77", "swap 为 0", "剩余 1.4 TB", "内存偏紧"} {
		if !strings.Contains(got, want) {
			t.Fatalf("visible report lost %q: %q", want, got)
		}
	}
	if !strings.Contains(md["outcome_results"], "Load average 1.77") {
		t.Fatalf("outcome results lost the report: %q", md["outcome_results"])
	}
}

func TestRunFinishProcessLogIsNotATextReport(t *testing.T) {
	raw := "下面是最后的输出\nBEST_VAL_METRICS {\"f1\": 0.1}\n" + strings.Repeat("epoch log\n", 5)
	if got := desktopUserReportText(raw); got != "" {
		t.Fatalf("process log accepted as a user report: %q", got)
	}
	report := "训练报告：第 3 轮验证 F1 0.91，比基线高 0.04；建议再用测试集复核。\n\n整体判断：结果可用，但仍要留意类别不平衡。"
	if got := desktopUserReportText(report); !strings.Contains(got, "验证 F1 0.91") {
		t.Fatalf("prose training report rejected: %q", got)
	}
}

func TestRunFinishGenericCompletionFallsBackToDetailedAnswer(t *testing.T) {
	d100Env(t)
	run := "run-finish-generic-detailed"
	finishRunSteps(t, run)
	report := "Mac mini 状态良好：CPU 空闲约 88%，swap 为 0，磁盘剩余 1.4 TB；内存偏紧但没有换页压力。"
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": "做成了。"}); err != nil {
		t.Fatal(err)
	}
	md := desktopTaskOutcomeMetadata(run, agentservice.Message{Content: report})
	got := md["send_to_user"]
	if !strings.Contains(got, "CPU 空闲约 88%") || !strings.Contains(got, "磁盘剩余 1.4 TB") {
		t.Fatalf("generic completion hid the detailed answer: %q", got)
	}
}

func TestBareCompletionIsNotATextDeliverable(t *testing.T) {
	d100Env(t)
	run := "run-finish-bare-completion"
	finishRunSteps(t, run)
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "done", "text": "做成了。"}); err != nil {
		t.Fatal(err)
	}
	msg := agentservice.Message{Content: "做成了。"}
	if desktopVisibleTextDeliverable(run, &msg) {
		t.Fatal("a bare completion status must not satisfy a requested text report")
	}
}

func TestScheduleResourceBlockerSkipsAutoContinue(t *testing.T) {
	d100Env(t)
	runID := "run-sched-resource-no-continue"
	finishRunSteps(t, runID)
	desktopNoteRunBlocker(runID, "infra_timeout")
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: runID}, map[string]any{
		"outcome": "failed",
		"text":    "平板桌面离线，下轮定时再查。",
	}); err != nil {
		t.Fatal(err)
	}
	called := false
	oldSend := desktopRunContinueSend
	desktopRunContinueSend = func(ctx context.Context, svc *agentservice.Service, p agentservice.Principal, instanceID, sessionID, runID, status, blocker, plan string) error {
		called = true
		return nil
	}
	t.Cleanup(func() { desktopRunContinueSend = oldSend })

	server := &HTTPServer{}
	run := agentservice.Run{
		ID:         runID,
		InstanceID: "inst-sched",
		Metadata:   map[string]string{"bot_origin": "schedule"},
	}
	out := server.decorateAssistantMessageMetadata(context.Background(), agentservice.Principal{}, agentservice.Instance{ID: "inst-sched"}, agentservice.Session{}, run, agentservice.Message{Content: "平板桌面离线，下轮定时再查。"}, corelib.AppConfig{})
	if called {
		t.Fatal("scheduled run blocked by resource must not spawn immediate auto-continue")
	}
	if out["outcome_next"] != "none" {
		t.Fatalf("expected outcome_next normalized to none when schedule resource-blocked, got %q", out["outcome_next"])
	}
}
