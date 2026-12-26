package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

func TestPostedNoticeTreatsTheQueryAsTheSameLink(t *testing.T) {
	dir := t.TempDir()
	old := desktopLedgerDir
	desktopLedgerDir = func() string { return dir }
	t.Cleanup(func() { desktopLedgerDir = old })
	run := "run-posted-query"
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", InstanceID: "i", RunID: run}
	raw := "https://zhuanlan.zhihu.com/p/2105161721778278920?just_published=2"
	desktopLedgerAdd(desktopLedgerKey(scope), desktopLedgerEntry{
		Kind: "posted", Host: "zhuanlan.zhihu.com", Title: "综述", URL: raw, Run: run, Detail: "published",
	})
	bare := "知乎：已发布\n链接：https://zhuanlan.zhihu.com/p/2105161721778278920"
	if got := desktopPostedNotice(run, bare); got != "" {
		t.Fatalf("same article listed twice: %q", got)
	}
	got := desktopPostedNotice(run, "还没有链接")
	if !strings.Contains(got, "https://zhuanlan.zhihu.com/p/2105161721778278920") || strings.Contains(got, "just_published") {
		t.Fatalf("missing link not named as the article: %q", got)
	}
	desktopLedgerAdd(desktopLedgerKey(scope), desktopLedgerEntry{
		Kind: "posted", Host: "editor.csdn.net", Title: "综述", URL: "https://editor.csdn.net/md/", Run: run, Detail: "published",
	})
	if strings.Contains(desktopPostedNotice(run, "还没有链接"), "editor.csdn.net") {
		t.Fatal("editor page announced as the article")
	}
	short := "https://zhuanlan.zhihu.com/p/21"
	desktopLedgerAdd(desktopLedgerKey(scope), desktopLedgerEntry{
		Kind: "posted", Host: "zhuanlan.zhihu.com", Title: "另一篇", URL: short, Run: run, Detail: "published",
	})
	longer := "正文里只有 https://zhuanlan.zhihu.com/p/2105161721778278920"
	desktopLedgerAdd(desktopLedgerKey(scope), desktopLedgerEntry{
		Kind: "posted", Host: "editor.csdn.net", Title: "另一篇", URL: "https://zhuanlan.zhihu.com/p/99", Run: run, Detail: "found_in_list",
	})
	notice := desktopPostedNotice(run, longer)
	if !strings.Contains(notice, short) {
		t.Fatalf("a longer id hid the other article: %s", notice)
	}
	if strings.Contains(notice, "/p/99") {
		t.Fatal("another site's link was announced for csdn")
	}
}

func TestRunningNoticeKeepsTheJobOutOfTheSentence(t *testing.T) {
	notice := desktopOutcomeNotice("running", "后台在跑：cd x && ./snake --demo（任务 fae1faef，running）", "")
	if strings.Contains(notice, "依据") || strings.Contains(notice, "fae1faef") || strings.Contains(notice, "snake") {
		t.Fatalf("notice leaked the job: %q", notice)
	}
}

func TestWatchdogLoopWarnThenStop(t *testing.T) {
	scope := agentruntime.Scope{RunID: "run_wd_loop"}
	defer desktopWatchdogEnd(scope.RunID)
	args := map[string]any{"action": "click", "selector": "#x"}
	warned := false
	for i := 1; i <= watchdogLoopStop; i++ {
		w, err := desktopWatchdogBefore(scope, "click", args)
		if w != "" {
			warned = true
		}
		if i < watchdogLoopStop && err != nil {
			t.Fatalf("step %d stopped early", i)
		}
		if i == watchdogLoopStop && err != errWatchdogStop {
			t.Fatalf("not stopped at %d", i)
		}
	}
	if !warned {
		t.Fatal("no warning before stop")
	}
	if r, ok := desktopWatchdogVerdict(scope.RunID); !ok || r == "" {
		t.Fatal("no verdict")
	}
	if r, ok := desktopPublishSettled(scope.RunID); !ok || r == "" {
		t.Fatal("run goal does not end the run")
	}
}

func TestWatchdogErrors(t *testing.T) {
	scope := agentruntime.Scope{RunID: "run_wd_err"}
	defer desktopWatchdogEnd(scope.RunID)
	for i := 0; i < watchdogErrStop; i++ {
		desktopWatchdogBefore(scope, "click", map[string]any{"i": i})
		desktopWatchdogAfter(scope, watchdogError("boom"))
	}
	if _, ok := desktopWatchdogVerdict(scope.RunID); !ok {
		t.Fatal("consecutive errors not stopped")
	}
}

func TestEnsureReceipt(t *testing.T) {
	dir := t.TempDir()
	old := desktopLedgerDir
	desktopLedgerDir = func() string { return dir }
	defer func() { desktopLedgerDir = old }()
	scope := agentruntime.Scope{TenantID: "t", UserID: "u1"}
	run := &agentservice.Run{ID: "run_rc", Status: agentservice.RunStatusFailed}
	m := desktopEnsureReceipt(scope, run, nil, nil, false, false)
	if m == nil || m.Content == "" {
		t.Fatal("failed run got no receipt")
	}
	run2 := &agentservice.Run{ID: "run_rc2", Status: agentservice.RunStatusCancelled}
	if m := desktopEnsureReceipt(scope, run2, nil, nil, false, false); m != nil {
		t.Fatal("cancelled run got a second reply")
	}
	keep := &agentservice.Message{Content: "done"}
	if m := desktopEnsureReceipt(scope, run, keep, nil, false, false); m.Content != "done" {
		t.Fatal("reply overwritten")
	}
}

func TestEnsureReceiptDoesNotClaimSuccessWithoutDelivery(t *testing.T) {
	dir := t.TempDir()
	old := desktopLedgerDir
	desktopLedgerDir = func() string { return dir }
	t.Cleanup(func() { desktopLedgerDir = old })
	scope := agentruntime.Scope{TenantID: "t", UserID: "u1"}
	empty := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_empty", Status: agentservice.RunStatusSucceeded}, nil, nil, false, false)
	if empty == nil || strings.Contains(empty.Content, "做完了") || empty.Metadata["task_outcome"] == agentservice.TaskOutcomeDone {
		t.Fatalf("empty success claimed done: %+v", empty)
	}
	if !strings.Contains(empty.Content, "没做完") {
		t.Fatalf("content=%q", empty.Content)
	}
	blank := &agentservice.Message{Attachments: []agent.MessageAttachment{{Type: "file"}}}
	blankRun := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_blank", Status: agentservice.RunStatusSucceeded}, blank, nil, false, true)
	if blankRun == nil || strings.Contains(blankRun.Content, "做完了") || blankRun.Metadata["task_outcome"] == agentservice.TaskOutcomeDone {
		t.Fatalf("empty attachment claimed done: %+v", blankRun)
	}
	nameOnly := &agentservice.Message{Attachments: []agent.MessageAttachment{{Type: "file", FileName: "report.pdf"}}}
	nameRun := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_name", Status: agentservice.RunStatusSucceeded, Metadata: map[string]string{"task_outcome": agentservice.TaskOutcomeDone}}, nameOnly, nil, false, true)
	if nameRun == nil || nameRun.Metadata["task_outcome"] == agentservice.TaskOutcomeDone || strings.Contains(nameRun.Metadata["send_to_user"], "report.pdf") {
		t.Fatalf("filename without bytes claimed delivered: %+v", nameRun)
	}
	shot := &agentservice.Message{Attachments: []agent.MessageAttachment{{Type: "image", FileName: "desktop.png", MimeType: "image/png", Data: "aGVsbG8="}}}
	shotRun := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_shot", Status: agentservice.RunStatusSucceeded}, shot, nil, false, false)
	if shotRun == nil || shotRun.Metadata["task_outcome"] == agentservice.TaskOutcomeDone {
		t.Fatalf("process screenshot claimed done: %+v", shotRun)
	}
	file := &agentservice.Message{Attachments: []agent.MessageAttachment{{Type: "file", FileName: "report.pdf", Data: "JVBERg==", Size: 12, Delivery: agent.AttachmentDeliveryFile}}}
	got := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_file", Status: agentservice.RunStatusSucceeded}, file, nil, false, true)
	if got == nil || !strings.Contains(got.Content, "report.pdf") || got.Metadata["task_outcome"] != agentservice.TaskOutcomeDone || !strings.Contains(got.Metadata["send_to_user"], "report.pdf") {
		t.Fatalf("delivered file was not acknowledged: %+v", got)
	}
	shotMarked := &agentservice.Message{Attachments: []agent.MessageAttachment{{Type: "image", FileName: "desktop.png", MimeType: "image/png", Data: "aGVsbG8=", Delivery: agent.AttachmentDeliveryShot}}}
	shotMarkedRun := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_shot_mark", Status: agentservice.RunStatusSucceeded}, shotMarked, nil, false, false)
	if shotMarkedRun == nil || shotMarkedRun.Metadata["task_outcome"] == agentservice.TaskOutcomeDone {
		t.Fatalf("a shot mark completed the task: %+v", shotMarkedRun)
	}
	failedScope := agentruntime.Scope{TenantID: "t", UserID: "u1"}
	noteParsedDeliverableContract("run_extract_fail", nil, true, "deliverables extraction was not json")
	failMsg := &agentservice.Message{Content: "报告已经发出去了。"}
	failRun := desktopEnsureReceipt(failedScope, &agentservice.Run{ID: "run_extract_fail", Status: agentservice.RunStatusSucceeded, Metadata: map[string]string{"task_outcome": agentservice.TaskOutcomeDone}}, failMsg, nil, false, true)
	if failRun == nil || failRun.Metadata["task_outcome"] != agentservice.TaskOutcomeUnverified {
		t.Fatalf("failed extraction was not unverified: %+v", failRun)
	}
	// The concrete cause stays off the person-facing sentence — it can carry a
	// local path or a token — and lives in task_outcome_evidence on the stored
	// receipt instead. A generic "deliverable extraction failed" is the `why`
	// the reply carries.
	if strings.Contains(failRun.Content, "not json") {
		t.Fatalf("concrete extraction cause leaked into the reply: %q", failRun.Content)
	}
	if ev := failRun.Metadata["task_outcome_evidence"]; !strings.Contains(ev, "not json") {
		t.Fatalf("concrete extraction cause lost from evidence: %q", ev)
	}
	blankScope := agentruntime.Scope{TenantID: "t", UserID: "u1"}
	noteParsedDeliverableContract("run_extract_blank", nil, true, "")
	blankMsg := &agentservice.Message{Content: "报告已经发出去了。"}
	blankExtraction := desktopEnsureReceipt(blankScope, &agentservice.Run{ID: "run_extract_blank", Status: agentservice.RunStatusSucceeded, Metadata: map[string]string{"task_outcome": agentservice.TaskOutcomeDone}}, blankMsg, nil, false, true)
	if blankExtraction == nil || blankExtraction.Metadata["task_outcome"] != agentservice.TaskOutcomeUnverified {
		t.Fatalf("failed extraction (no cause) was not unverified: %+v", blankExtraction)
	}
	asked := &agentservice.Message{Attachments: []agent.MessageAttachment{{Type: "file", FileName: "screen.png", MimeType: "image/png", Data: "aGVsbG8=", Delivery: agent.AttachmentDeliveryFile}}}
	askedRun := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_asked", Status: agentservice.RunStatusSucceeded}, asked, nil, false, false)
	if askedRun == nil || askedRun.Metadata["task_outcome"] != agentservice.TaskOutcomeDone || !strings.Contains(askedRun.Metadata["send_to_user"], "screen.png") {
		t.Fatalf("a delivered screenshot file was rejected: %+v", askedRun)
	}
	noteDesktopOutputContract("run_claim", []string{"一条已发布的结果"})
	claim := &agentservice.Message{Content: "已经全部发好了", Attachments: []agent.MessageAttachment{{Type: "image", FileName: "desktop.png", MimeType: "image/png", Data: "aGVsbG8="}}}
	claimRun := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_claim", Status: agentservice.RunStatusSucceeded}, claim, nil, false, false)
	if claimRun.Metadata["task_outcome"] != agentservice.TaskOutcomeUnverified || !strings.Contains(claimRun.Content, "已经全部发好了") || !strings.Contains(claimRun.Metadata["send_to_user"], desktopUnverifiedSentence) || strings.Contains(claimRun.Metadata["task_outcome"], agentservice.TaskOutcomeDone) {
		t.Fatalf("unverified claim became done: %+v", claimRun)
	}
	noteDesktopOutputSlots("run_ledger_outcome", []string{"file"})
	ledgerMsg := &agentservice.Message{Content: "完成了"}
	ledgerRun := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_ledger_outcome", Status: agentservice.RunStatusSucceeded, Metadata: map[string]string{"task_outcome": agentservice.TaskOutcomeDone}}, ledgerMsg, nil, false, false)
	if ledgerRun.Metadata["task_outcome"] != agentservice.TaskOutcomeUnverified {
		t.Fatalf("open contract was not reconciled: %+v", ledgerRun)
	}
	ledgerOK := false
	for _, entry := range desktopLedgerEntries(desktopLedgerKey(scope)) {
		if entry.Kind == "run_end" && entry.Run == "run_ledger_outcome" {
			ledgerOK = strings.Contains(entry.Detail, "outcome="+agentservice.TaskOutcomeUnverified) && !strings.Contains(entry.Detail, "outcome="+agentservice.TaskOutcomeDone)
		}
	}
	if !ledgerOK {
		t.Fatalf("run_end ledger kept the stale outcome: %+v", desktopLedgerEntries(desktopLedgerKey(scope)))
	}
	partial := &agentservice.Message{Content: "只做了一部分", Metadata: map[string]string{"task_outcome": agentservice.TaskOutcomePartial, "send_to_user": "只做了一部分"}, Attachments: []agent.MessageAttachment{{Type: "file", FileName: "note.txt", Data: "aGVsbG8=", Delivery: agent.AttachmentDeliveryFile}}}
	partialRun := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_partial", Status: agentservice.RunStatusSucceeded, Metadata: map[string]string{"task_outcome": agentservice.TaskOutcomePartial}}, partial, nil, false, false)
	if partialRun.Metadata["task_outcome"] != agentservice.TaskOutcomePartial || strings.Contains(partialRun.Content, "结果文件已经附") {
		t.Fatalf("a file washed a partial result: %+v", partialRun)
	}
	openScope := agentruntime.Scope{TenantID: "t", UserID: "u1", RunID: "run_open_publish"}
	desktopPublishRecordUpdate(openScope, func(r *desktopPublishRecord) { r.State = browser.PublishNotSubmitted })
	t.Cleanup(func() { desktopPublishRecordTake("run_open_publish") })
	washed := &agentservice.Message{Content: "已经全部发好了", Attachments: []agent.MessageAttachment{{Type: "file", FileName: "note.txt", Data: "aGVsbG8=", Delivery: agent.AttachmentDeliveryFile}}}
	washedRun := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_open_publish", Status: agentservice.RunStatusSucceeded}, washed, nil, false, false)
	if washedRun.Metadata["task_outcome"] != agentservice.TaskOutcomeUnverified {
		t.Fatalf("a file washed an unposted publish: %+v", washedRun)
	}
	liveScope := agentruntime.Scope{TenantID: "t", UserID: "u1", RunID: "run_live_publish"}
	desktopPublishRecordUpdate(liveScope, func(r *desktopPublishRecord) { r.State = browser.PublishLive })
	t.Cleanup(func() { desktopPublishRecordTake("run_live_publish") })
	live := &agentservice.Message{Content: "发出去了"}
	liveRun := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_live_publish", Status: agentservice.RunStatusSucceeded}, live, nil, false, false)
	if liveRun.Metadata["task_outcome"] != agentservice.TaskOutcomeDone || !strings.Contains(liveRun.Content, "发出去了") {
		t.Fatalf("verified publish was not done: %+v", liveRun)
	}
	answer := &agentservice.Message{Content: "巴黎是法国的首都。", Metadata: map[string]string{"task_outcome": agentservice.TaskOutcomeDone, "send_to_user": "巴黎是法国的首都。"}}
	answerRun := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_answer", Status: agentservice.RunStatusSucceeded, Metadata: map[string]string{"task_outcome": agentservice.TaskOutcomeDone}}, answer, nil, false, false)
	if answerRun.Content != "巴黎是法国的首都。" || answerRun.Metadata["task_outcome"] != agentservice.TaskOutcomeDone || answerRun.Metadata["send_to_user"] != "巴黎是法国的首都。" {
		t.Fatalf("text answer replaced: %+v", answerRun)
	}
	again := desktopEnsureReceipt(scope, &agentservice.Run{ID: "run_empty", Status: agentservice.RunStatusSucceeded}, empty, nil, false, false)
	if again.Content != empty.Content || strings.Count(again.Content, "没做完") != 1 {
		t.Fatalf("second receipt changed the sentence: %q", again.Content)
	}
}

func TestStatusLineKeepsRuntimeNoticeOnItsRun(t *testing.T) {
	t.Cleanup(func() {
		agentservice.ClearRunRuntimeStatus("run_notice_a")
		agentservice.ClearRunRuntimeStatus("run_notice_b")
	})
	agentservice.SetRunRuntimeStatus("run_notice_a", "已从「Primary/old」改用「Backup/new」，正在重新请求（第 1 次）。")
	agentservice.SetRunRuntimeStatus("run_notice_b", "重试 1/5：API 暂时不可用，2 秒后重试")
	lineA := desktopRunStatusLine("run_notice_a", "")
	lineB := desktopRunStatusLine("run_notice_b", "")
	if !strings.Contains(lineA, "Backup/new") || strings.Contains(lineA, "重试 1/5") {
		t.Fatalf("A=%q", lineA)
	}
	if !strings.Contains(lineB, "重试 1/5") || strings.Contains(lineB, "改用") {
		t.Fatalf("B=%q", lineB)
	}
	agentservice.ClearRunRuntimeStatus("run_notice_a")
	if strings.Contains(desktopRunStatusLine("run_notice_a", ""), "改用") {
		t.Fatal("cleared notice stayed on A")
	}
	if !strings.Contains(desktopRunStatusLine("run_notice_b", ""), "重试 1/5") {
		t.Fatal("clearing A dropped B")
	}
}

func TestLedgerPendingAndRecent(t *testing.T) {
	now := time.Now()
	es := []desktopLedgerEntry{{Kind: "publish_takeover", Host: "creator.xiaohongshu.com", At: now.Add(-time.Hour)}}
	if _, ok := desktopLedgerPendingCheck(es, "creator.xiaohongshu.com", now); !ok {
		t.Fatal("takeover not pending")
	}
	es = append(es, desktopLedgerEntry{Kind: "posted", Host: "creator.xiaohongshu.com", Title: "春日 穿搭", At: now})
	if _, ok := desktopLedgerPendingCheck(es, "creator.xiaohongshu.com", now); ok {
		t.Fatal("settled still pending")
	}
	if _, ok := desktopLedgerRecentPost(es, "creator.xiaohongshu.com", "春日穿搭", now); !ok {
		t.Fatal("same title not found")
	}
	if _, ok := desktopLedgerRecentPost(es, "creator.xiaohongshu.com", "另一篇", now); ok {
		t.Fatal("other title blocked")
	}
}

func TestDesktopFileClaimCountsOwnMessageAndInfersTheSingleFileItem(t *testing.T) {
	runID := "run-file-claim-infer"
	desktopFileClaimMu.Lock()
	delete(desktopFileClaimsByRun, runID)
	desktopFileClaimMu.Unlock()
	desktopNoteFileClaim(runID, "", []byte("%PDF-1.4 report"))
	if got := desktopDeliveredFileCount(runID, nil); got != 1 {
		t.Fatalf("count=%d", got)
	}
	items := []agent.DesktopDeliverable{{ID: "file-1", Kind: desktopContractFile, Text: "报告"}}
	outcome, why := desktopAttributedVerdict(runID, &agentservice.Message{}, items)
	if outcome != agentservice.TaskOutcomeDone || why != "outputs delivered" {
		t.Fatalf("outcome=%q why=%q", outcome, why)
	}
}

// A single post item needs no item_id on the claim: a publish call that
// carries none still closes the contract when exactly one complete post is
// claimed (bot_a6fdb830497769d3 2026-12-04 — CSDN published and verified,
// outcome stayed unverified because the typed verdict demanded attribution
// a lone item does not need).
func TestDesktopPostClaimInfersTheSinglePostItem(t *testing.T) {
	runID := "run-post-claim-infer"
	desktopPostClaimMu.Lock()
	delete(desktopPostClaimsByRun, runID)
	desktopPostClaimMu.Unlock()
	desktopNotePostClaim(runID, desktopPostClaim{ItemID: "", Identity: "https://blog.csdn.net/znsoft/article/details/171863763", Complete: true})
	items := []agent.DesktopDeliverable{{ID: "d1", Kind: desktopContractPost, Text: "图文综述发布到 CSDN"}}
	outcome, why := desktopAttributedVerdict(runID, &agentservice.Message{}, items)
	if outcome != agentservice.TaskOutcomeDone || why != "outputs delivered" {
		t.Fatalf("outcome=%q why=%q", outcome, why)
	}
}

// Two different posts are ambiguous for a lone post item: inference would
// be a guess, so the contract stays open.
func TestDesktopPostClaimDoesNotInferAcrossTwoPosts(t *testing.T) {
	runID := "run-post-claim-two"
	desktopPostClaimMu.Lock()
	delete(desktopPostClaimsByRun, runID)
	desktopPostClaimMu.Unlock()
	desktopNotePostClaim(runID, desktopPostClaim{ItemID: "", Identity: "https://blog.csdn.net/u/a/1", Complete: true})
	desktopNotePostClaim(runID, desktopPostClaim{ItemID: "", Identity: "https://blog.csdn.net/u/a/2", Complete: true})
	items := []agent.DesktopDeliverable{{ID: "d1", Kind: desktopContractPost, Text: "post one article"}}
	if outcome, why := desktopAttributedVerdict(runID, &agentservice.Message{}, items); outcome == agentservice.TaskOutcomeDone {
		t.Fatalf("two posts guessed into one item: outcome=%q why=%q", outcome, why)
	}
}

// The same post claimed twice (a retried publish) is one piece of evidence,
// not two, and still closes the single post item.
func TestDesktopPostClaimDuplicateIdentityStillInfers(t *testing.T) {
	runID := "run-post-claim-dup"
	desktopPostClaimMu.Lock()
	delete(desktopPostClaimsByRun, runID)
	desktopPostClaimMu.Unlock()
	for i := 0; i < 2; i++ {
		desktopNotePostClaim(runID, desktopPostClaim{ItemID: "", Identity: "https://blog.csdn.net/u/a/1", Complete: true})
	}
	items := []agent.DesktopDeliverable{{ID: "d1", Kind: desktopContractPost, Text: "post one article"}}
	outcome, why := desktopAttributedVerdict(runID, &agentservice.Message{}, items)
	if outcome != agentservice.TaskOutcomeDone || why != "outputs delivered" {
		t.Fatalf("outcome=%q why=%q", outcome, why)
	}
}

// An incomplete publish (a draft, an unconfirmed submit) never closes a
// post item by inference.
func TestDesktopPostClaimIncompleteNeverInfers(t *testing.T) {
	runID := "run-post-claim-incomplete"
	desktopPostClaimMu.Lock()
	delete(desktopPostClaimsByRun, runID)
	desktopPostClaimMu.Unlock()
	desktopNotePostClaim(runID, desktopPostClaim{ItemID: "", Identity: "https://blog.csdn.net/u/a/1", Complete: false})
	items := []agent.DesktopDeliverable{{ID: "d1", Kind: desktopContractPost, Text: "post one article"}}
	if outcome, _ := desktopAttributedVerdict(runID, &agentservice.Message{}, items); outcome == agentservice.TaskOutcomeDone {
		t.Fatalf("incomplete post closed the item: outcome=%q", outcome)
	}
}

func TestDesktopFileRefClaimAttributesAStoreDelivery(t *testing.T) {
	runID := "run-file-ref-claim"
	desktopFileClaimMu.Lock()
	delete(desktopFileClaimsByRun, runID)
	desktopFileClaimMu.Unlock()
	desktopNoteFileRefClaim(runID, "file-1", "bf_00000000000000000000001", "report.pdf")
	if got := desktopDeliveredFileCount(runID, nil); got != 1 {
		t.Fatalf("count=%d", got)
	}
	items := []agent.DesktopDeliverable{{ID: "file-1", Kind: desktopContractFile, Text: "报告"}}
	outcome, why := desktopAttributedVerdict(runID, &agentservice.Message{}, items)
	if outcome != agentservice.TaskOutcomeDone || why != "outputs delivered" {
		t.Fatalf("outcome=%q why=%q", outcome, why)
	}
}

func TestDesktopUnattributedFileClaimsCloseMatchingFileItems(t *testing.T) {
	runID := "run-file-unattr-multi"
	desktopFileClaimMu.Lock()
	delete(desktopFileClaimsByRun, runID)
	desktopFileClaimMu.Unlock()
	desktopNoteFileRefClaim(runID, "", "bf_shot_a000000000000001", "a.png")
	desktopNoteFileRefClaim(runID, "", "bf_shot_b000000000000002", "b.png")
	items := []agent.DesktopDeliverable{
		{ID: "file-a", Kind: desktopContractFile, Text: "截图 A"},
		{ID: "file-b", Kind: desktopContractFile, Text: "截图 B"},
		{ID: "text-1", Kind: desktopContractText, Text: "说明"},
	}
	msg := &agentservice.Message{Content: "两张截图都交了，画面里角色站得住。"}
	outcome, why := desktopAttributedVerdict(runID, msg, items)
	if outcome != agentservice.TaskOutcomeDone || why != "outputs delivered" {
		t.Fatalf("outcome=%q why=%q", outcome, why)
	}
}

func TestDesktopUnattributedFileClaimsSupersetClosesFileItems(t *testing.T) {
	runID := "run-file-unattr-superset"
	desktopFileClaimMu.Lock()
	delete(desktopFileClaimsByRun, runID)
	desktopFileClaimMu.Unlock()
	desktopNoteFileRefClaim(runID, "", "bf_report_00000000000001", "手机实测报告.md")
	for i, name := range []string{"shot_1.png", "shot_2.png", "shot_3.png", "shot_4.png", "shot_5.png"} {
		desktopNoteFileRefClaim(runID, "", "bf_shot_0000000000000"+string(rune('2'+i)), name)
	}
	items := []agent.DesktopDeliverable{
		{ID: "file-report", Kind: desktopContractFile, Text: "实测报告"},
		{ID: "file-shots", Kind: desktopContractFile, Text: "手机截图"},
		{ID: "text-1", Kind: desktopContractText, Text: "实测结论"},
	}
	msg := &agentservice.Message{Content: "实测做完了，报告和 5 张手机截图已交回派活的 MBot。"}
	outcome, why := desktopAttributedVerdict(runID, msg, items)
	if outcome != agentservice.TaskOutcomeDone || why != "outputs delivered" {
		t.Fatalf("superset file delivery must close contract: outcome=%q why=%q", outcome, why)
	}
}

// Stamping the same item_id on every file of a multi-file notify leaves one
// open file item and blocks the N→N unattributed fallback — the false
// partial / 求助 path after PreferStore started attaching several shots.
func TestDesktopSameItemIDOnMultipleFilesDoesNotCloseAll(t *testing.T) {
	runID := "run-file-same-itemid"
	desktopFileClaimMu.Lock()
	delete(desktopFileClaimsByRun, runID)
	desktopFileClaimMu.Unlock()
	desktopNoteFileRefClaim(runID, "file-a", "bf_shot_a000000000000011", "a.png")
	desktopNoteFileRefClaim(runID, "file-a", "bf_shot_b000000000000012", "b.png")
	items := []agent.DesktopDeliverable{
		{ID: "file-a", Kind: desktopContractFile, Text: "截图 A"},
		{ID: "file-b", Kind: desktopContractFile, Text: "截图 B"},
		{ID: "text-1", Kind: desktopContractText, Text: "说明"},
	}
	msg := &agentservice.Message{Content: "两张截图都交了，画面里角色站得住。"}
	if outcome, why := desktopAttributedVerdict(runID, msg, items); outcome == agentservice.TaskOutcomeDone {
		t.Fatalf("same item_id on two files must not close both: outcome=%q why=%q", outcome, why)
	}
}

func TestDesktopFileRefClaimNamesAnOtherwiseEmptyReceipt(t *testing.T) {
	runID := "run-file-ref-receipt-name"
	desktopFileClaimMu.Lock()
	delete(desktopFileClaimsByRun, runID)
	desktopFileClaimMu.Unlock()
	desktopNoteFileRefClaim(runID, "", "bf_receipt", "report.pdf")
	msg := &agentservice.Message{}
	noteDeliveredFiles(runID, msg, 1)
	if !strings.Contains(msg.Content, "report.pdf") {
		t.Fatalf("receipt content %q", msg.Content)
	}
}

func TestDesktopRunEvidenceExpiresByTTL(t *testing.T) {
	oldTTL := desktopRunEvidenceTTL
	defer func() { desktopRunEvidenceTTL = oldTTL }()
	desktopRunEvidenceTTL = time.Hour
	oldRun := "run-evidence-old"
	newRun := "run-evidence-new"
	for _, run := range []string{oldRun, newRun} {
		desktopFileClaimMu.Lock()
		delete(desktopFileClaimsByRun, run)
		desktopFileClaimMu.Unlock()
	}
	desktopNoteFileRefClaim(oldRun, "", "bf_old", "old.pdf")
	if len(desktopFileClaims(oldRun)) != 1 {
		t.Fatal("fresh claim missing")
	}
	// A run with no durable finish may still be a long-running task. Age
	// alone must not delete evidence it will need when it finally settles.
	desktopRunEvidenceTTL = -time.Hour
	desktopNoteFileRefClaim(newRun, "", "bf_new", "new.pdf")
	if got := len(desktopFileClaims(oldRun)); got != 1 {
		t.Fatalf("unfinished long run lost its evidence: %d", got)
	}
	// Once the finish record is durable, the same TTL is only a post-receipt
	// recovery window and the next evidence write may sweep the stale run.
	if !desktopStoreRunFinish(oldRun, "", "", desktopRunFinish{Status: "success", Next: "none"}) {
		t.Fatal("finish record was not stored")
	}
	t.Cleanup(func() { _ = os.Remove(desktopRunFinishRecordPath(oldRun)) })
	desktopNoteFileRefClaim(newRun, "", "bf_newer", "newer.pdf")
	if got := len(desktopFileClaims(oldRun)); got != 0 {
		t.Fatalf("finished stale claims survived: %d", got)
	}
	if got := len(desktopFileClaims(newRun)); got != 2 {
		t.Fatalf("triggering run was swept: %d", got)
	}
}

func TestDesktopTextContractRequiresVisibleContentNotBareCompletion(t *testing.T) {
	items := []agent.DesktopDeliverable{{ID: "text-1", Kind: desktopContractText, Text: "汇报 Mac mini 的磁盘、内存和负载"}}
	runID := "run-text-contract-bare"
	msg := &agentservice.Message{Content: "做成了。"}
	if outcome, why := desktopAttributedVerdict(runID, msg, items); outcome == agentservice.TaskOutcomeDone {
		t.Fatalf("bare completion closed a text contract: outcome=%q why=%q", outcome, why)
	}
	msg.Content = "Mac mini 负载 1.77/1.56/1.53，swap 为 0，磁盘剩余 1.4 TB。"
	if outcome, why := desktopAttributedVerdict(runID, msg, items); outcome != agentservice.TaskOutcomeDone || why != "outputs delivered" {
		t.Fatalf("substantive report did not close text contract: outcome=%q why=%q", outcome, why)
	}
}
