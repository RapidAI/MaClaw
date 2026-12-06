package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// Bot 5's publish run (2026-12-06): Zhihu, CSDN and Xiaohongshu were all
// published, and the run still could not finish. The reply that ended the
// turn took the run's publish records away, so the continued run found no
// record at all: the phase fell back to compose/research, action=finish was
// refused, and the bot kept re-reading the same page until the drift guard
// ended the turn with "相同参数已经执行成功，停止重复。"
func TestPublishRecordsSurviveTheReply(t *testing.T) {
	run := "run_publish_state_after_reply"
	scope := agentruntime.Scope{TenantID: "t", UserID: "u-state", RunID: run}
	desktopNoteTaskSpec(run, multiSiteReq)
	defer desktopTaskSpecs.Delete(run)
	defer desktopPublishRunTake(run)

	desktopPublishUseSite(run, "zhihu")
	r := desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.Site, r.State, r.URL, r.Title = "zhihu", browser.PublishLive, "https://zhuanlan.zhihu.com/p/2112951329756812032", "综述"
	})
	// Zhihu is settled and two sites are still to do, so the record is
	// parked and the run goes on to the next site.
	_ = desktopPublishStepText(scope, r)

	reply := desktopReplyWithLink(run, "知乎发出去了。")
	if !strings.Contains(reply, "知乎：已发布") {
		t.Fatalf("reply: %s", reply)
	}
	recs := desktopPublishRunRecords(run)
	if len(recs) != 1 || recs[0].Site != "zhihu" || recs[0].State != browser.PublishLive {
		t.Fatalf("the reply took the publish state away: %+v", recs)
	}
	if pend := desktopPublishPendingIDs(run); len(pend) != 2 || pend[0] != "csdn" || pend[1] != "xiaohongshu" {
		t.Fatalf("pending after the reply: %v", pend)
	}
}

// The phase follows the whole run. A multi-site run parks every settled
// site, so the current record is gone exactly when the task is finished —
// and then action=finish has to be allowed, or the bot cannot report.
func TestPublishPhaseIsLiveWhenEverySiteIsPublished(t *testing.T) {
	run := "run_publish_phase_live"
	scope := agentruntime.Scope{TenantID: "t", UserID: "u-phase", RunID: run}
	desktopNoteTaskSpec(run, multiSiteReq)
	defer desktopTaskSpecs.Delete(run)
	defer desktopPublishRunTake(run)

	publish := func(site, url string) {
		desktopPublishUseSite(run, site)
		r := desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
			r.Site, r.State, r.URL, r.Title = site, browser.PublishLive, url, "综述"
		})
		_ = desktopPublishStepText(scope, r)
	}
	publish("zhihu", "https://zhuanlan.zhihu.com/p/2112951329756812032")
	publish("csdn", "https://blog.csdn.net/znsoft/article/details/171942661")
	publish("xiaohongshu", "https://www.xiaohongshu.com/explore/6b1524f5000000000e003965")

	if pend := desktopPublishPendingIDs(run); len(pend) != 0 {
		t.Fatalf("pending after the last site: %v", pend)
	}
	// The run may have no current record at all: a multi-site run parks
	// every settled site, and switching to a site it does not know drops
	// the current record. The phase still follows the whole run.
	desktopPublishParkCurrent(run)
	if _, ok := desktopPublishRecordOf(run); ok {
		t.Fatal("the current record must be gone")
	}
	phase := desktopPublishRunPhase(run, "https://blog.csdn.net/znsoft/article/details/171942661")
	if phase != phaseLive {
		t.Fatalf("phase after the last site: %s", phase)
	}
	if err := desktopPublishPlanCheck(phase, "finish", nil); err != nil {
		t.Fatalf("finish must be allowed once everything is published: %v", err)
	}
}

// A site that is still to do keeps the run in the phase of the site being
// worked on: an earlier site's live record must not make the run look
// finished while another site still owes its post.
func TestPublishPhaseWaitsForTheRemainingSite(t *testing.T) {
	run := "run_publish_phase_pending"
	scope := agentruntime.Scope{TenantID: "t", UserID: "u-pending", RunID: run}
	desktopNoteTaskSpec(run, multiSiteReq)
	defer desktopTaskSpecs.Delete(run)
	defer desktopPublishRunTake(run)

	desktopPublishUseSite(run, "zhihu")
	r := desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.Site, r.State, r.URL, r.Title = "zhihu", browser.PublishLive, "https://zhuanlan.zhihu.com/p/2112951329756812032", "综述"
	})
	_ = desktopPublishStepText(scope, r)

	phase := desktopPublishRunPhase(run, "https://creator.xiaohongshu.com/publish/publish")
	if phase == phaseLive || phase == phaseIncomplete {
		t.Fatalf("a pending site must not read as finished: %s", phase)
	}
	if err := desktopPublishPlanCheck(phase, "finish", nil); err == nil {
		t.Fatal("finish must stay refused while a site is still to do")
	}
}

// The ledger already holds the article: the site counts as published, so
// the run reports the link instead of posting it a second time.
func TestAlreadyPostedLedgerEntryMarksTheSitePublished(t *testing.T) {
	run := "run_already_posted_ledger"
	scope := agentruntime.Scope{TenantID: "t", UserID: "u-ledger", RunID: run}
	desktopNoteTaskSpec(run, multiSiteReq)
	defer desktopTaskSpecs.Delete(run)
	defer desktopPublishRunTake(run)

	desktopRecordAlreadyPosted(scope, desktopLedgerEntry{
		Kind:  "posted",
		Host:  "creator.xiaohongshu.com",
		Title: "别再给AI智能体加脚手架了",
		URL:   "https://www.xiaohongshu.com/explore/6b1524f5000000000e003965",
		Run:   run,
	})
	rec, ok := desktopPublishRecordOf(run)
	if !ok || rec.State != browser.PublishLive || !strings.Contains(rec.URL, "xiaohongshu.com/explore/") {
		t.Fatalf("the ledger post did not become the site's record: %+v ok=%v", rec, ok)
	}
	if pend := desktopPublishPendingIDs(run); len(pend) != 2 {
		t.Fatalf("the posted site is still pending: %v", pend)
	}
}

// The receipt of a failed run names every site the task published, and it
// does not call a finished task unfinished.
func TestFailedRunReceiptNamesEveryPublishedSite(t *testing.T) {
	dir := t.TempDir()
	old := desktopLedgerDir
	desktopLedgerDir = func() string { return dir }
	t.Cleanup(func() { desktopLedgerDir = old })

	run := "run_receipt_multi_site"
	scope := agentruntime.Scope{TenantID: "t", UserID: "u-receipt", InstanceID: "i", RunID: run}
	desktopNoteTaskSpec(run, multiSiteReq)
	defer desktopTaskSpecs.Delete(run)
	defer desktopPublishRunTake(run)

	key := desktopLedgerKey(scope)
	desktopLedgerAdd(key, desktopLedgerEntry{Kind: "posted", Host: "zhuanlan.zhihu.com", Title: "综述", URL: "https://zhuanlan.zhihu.com/p/2112951329756812032", Run: run, Detail: "published"})
	desktopLedgerAdd(key, desktopLedgerEntry{Kind: "posted", Host: "editor.csdn.net", Title: "综述", URL: "https://blog.csdn.net/znsoft/article/details/171942661", Run: run, Detail: "published"})
	desktopLedgerAdd(key, desktopLedgerEntry{Kind: "posted", Host: "creator.xiaohongshu.com", Title: "综述", URL: "https://www.xiaohongshu.com/explore/6b1524f5000000000e003965", Run: run, Detail: "published"})

	r := &agentservice.Run{ID: run, TenantID: scope.TenantID, UserID: scope.UserID, InstanceID: scope.InstanceID, Status: agentservice.RunStatusFailed}
	confirmed := desktopFailedRunConfirmed(r, key)
	for _, want := range []string{"知乎：已发布", "CSDN：已发布", "小红书：已发布"} {
		if !strings.Contains(confirmed, want) {
			t.Fatalf("the receipt does not name %s: %s", want, confirmed)
		}
	}
	out := desktopFailedRunReceipt(r, "", errors.New("boom"), confirmed, key)
	if strings.Contains(out, "还没完成") || strings.Contains(out, "没能继续做完") {
		t.Fatalf("a finished task is called unfinished: %s", out)
	}
}

// A new publish action has to be reported to the person again: the reply
// line is used once per post, not once per run.
func TestANewPublishIsReportedAgain(t *testing.T) {
	run := "run_reported_again"
	scope := agentruntime.Scope{TenantID: "t", UserID: "u-reported", RunID: run}
	desktopNoteTaskSpec(run, "写一篇综述发到知乎")
	defer desktopTaskSpecs.Delete(run)
	defer desktopPublishRunTake(run)

	desktopRecordPublish(scope,
		browser.PublishSpec{Title: "综述", EditorURL: "https://zhuanlan.zhihu.com/write"},
		&browser.PublishReport{State: browser.PublishLive, ResultURL: "https://zhuanlan.zhihu.com/p/1", PostID: "1"})
	first := desktopReplyWithLink(run, "发好了")
	if !strings.Contains(first, "已发布") || !strings.Contains(first, "综述") {
		t.Fatalf("first reply: %s", first)
	}
	// The next turn answers in the model's own words: the person already
	// has the publish line.
	if again := desktopReplyWithLink(run, "还要再发一篇吗？"); again != "还要再发一篇吗？" {
		t.Fatalf("the publish line was repeated: %s", again)
	}
	// A new publish action is a new post: it is reported again.
	desktopRecordPublish(scope,
		browser.PublishSpec{Title: "第二篇", EditorURL: "https://zhuanlan.zhihu.com/write"},
		&browser.PublishReport{State: browser.PublishLive, ResultURL: "https://zhuanlan.zhihu.com/p/2", PostID: "2"})
	third := desktopReplyWithLink(run, "第二篇也发了")
	if !strings.Contains(third, "第二篇") {
		t.Fatalf("the new post was not reported: %s", third)
	}
}

// desktopPublishPendingIDs: the requested sites that still owe a post.
func desktopPublishPendingIDs(runID string) []string {
	var out []string
	for _, p := range desktopTaskSitesPending(runID) {
		out = append(out, p.ID)
	}
	return out
}
