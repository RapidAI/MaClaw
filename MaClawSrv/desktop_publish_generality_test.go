package main

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

func TestDriftCheckAllowsReadingSourcePDFButBlocksUnaskedDeliverables(t *testing.T) {
	scope := agentruntime.Scope{
		TenantID:   "tenant-pdf",
		UserID:     "alice",
		RunID:      "run-pdf-research",
		InstanceID: "inst-pdf-research",
	}
	request := "从 hugging face 找一篇热门论文，做成图文综述后，发到小红书，csdn，知乎"

	// Downloading/reading/rendering a source paper PDF in scratch must be allowed.
	allowedCmds := []string{
		`curl -sSL -o /tmp/paper.pdf https://arxiv.org/pdf/2501.01234.pdf`,
		`python3 -c 'import fitz; doc=fitz.open("/tmp/paper.pdf"); print(len(doc))'`,
		`pdftoppm -png -r 150 $TMPDIR/paper.pdf $TMPDIR/page`,
		`pdfimages -png /tmp/paper.pdf /tmp/fig`,
	}
	for _, cmd := range allowedCmds {
		if err := desktopDriftCheck(scope, "bash", map[string]any{"command": cmd}, request); err != nil {
			t.Fatalf("source PDF research command unexpectedly refused: %q -> %v", cmd, err)
		}
	}

	// Generating an unasked office deliverable or writing a PDF to user Desktop must still be refused.
	refusedCmds := []string{
		`pandoc /tmp/draft.md -o /tmp/summary.pdf`,
		`python3 -c 'import docx; doc.save("/tmp/summary.docx")'`,
		`cp /tmp/paper.pdf ~/Desktop/paper.pdf`,
	}
	for _, cmd := range refusedCmds {
		if err := desktopDriftCheck(scope, "bash", map[string]any{"command": cmd}, request); err == nil {
			t.Fatalf("unasked office deliverable command unexpectedly allowed: %q", cmd)
		}
	}
}

func TestPublishPlanAllowsReadOnlyAppListAndDetectsSPAEditors(t *testing.T) {
	if err := desktopPublishPlanCheck(phaseResearch, "app_list", nil); err != nil {
		t.Fatalf("phaseResearch should allow read-only app_list: %v", err)
	}
	if err := desktopPublishPlanCheck(phaseCompose, "window_list", nil); err != nil {
		t.Fatalf("phaseCompose should allow read-only window_list: %v", err)
	}
	if p := desktopPublishPhaseOf(desktopPublishRecord{}, false, "https://creator.example.com/#/publish?type=image"); p != phaseCompose {
		t.Fatalf("hash-routed SPA editor should be phaseCompose, got %s", p)
	}
}

func TestPublishApprovalSurvivesServiceRestart(t *testing.T) {
	t.Setenv("MACLAW_SRV_DATA_DIR", t.TempDir())
	req1 := contTurn("u_restart_pub", "从 hugging face 找一篇热门论文，做成图文综述后，发到小红书，csdn,知乎", "execute")
	if !desktopTurnPublishApproved(req1) {
		t.Fatal("initial multi-site publish request should be approved")
	}

	// Simulate service restart: wipe in-memory map.
	desktopTurnMemMu.Lock()
	desktopTurnMem = map[string]*desktopTurnMemory{}
	desktopTurnMemMu.Unlock()

	req2 := contTurn("u_restart_pub", "服务刚重启，这项任务接着做。", "execute")
	if !desktopTurnPublishApproved(req2) {
		t.Fatal("publish approval should survive service restart via disk persistence")
	}
}

func TestMultiSiteVerifiedPostsCloseAsDoneWithoutItemIDs(t *testing.T) {
	runID := "run-multisite-verified-done"
	t.Cleanup(func() {
		desktopPostClaimMu.Lock()
		delete(desktopPostClaimsByRun, runID)
		desktopPostClaimMu.Unlock()
	})

	items := []agent.DesktopDeliverable{
		{ID: "p1", Kind: desktopContractPost},
		{ID: "p2", Kind: desktopContractPost},
		{ID: "p3", Kind: desktopContractPost},
	}
	desktopNotePostClaim(runID, desktopPostClaim{Identity: "https://www.xiaohongshu.com/explore/aaa", Complete: true})
	desktopNotePostClaim(runID, desktopPostClaim{Identity: "https://blog.csdn.net/u/article/details/111", Complete: true})
	desktopNotePostClaim(runID, desktopPostClaim{Identity: "https://zhuanlan.zhihu.com/p/222", Complete: true})

	verdict, why := desktopAttributedVerdict(runID, &agentservice.Message{Content: "三平台均已发布"}, items)
	if verdict != agentservice.TaskOutcomeDone {
		t.Fatalf("expected 3-for-3 verified multi-site publish to close as done, got verdict=%q why=%q", verdict, why)
	}
}

func TestBotIntakeRewrittenPublishSpecIsApprovedAndParsed(t *testing.T) {
	rewritten := "在 Hugging Face Daily Papers 上选取一篇当前热门的论文，精读后撰写中文图文综述。将综述按平台特性适配后发布：小红书发精简图文版，CSDN 发完整技术长文，知乎发面向从业者的深度解读版。三平台各给出可用链接或发布结果。"
	if !desktopPublishAskRe.MatchString(rewritten) {
		t.Fatalf("rewritten multi-site publish spec was not recognized as publish request")
	}
	spec := desktopTaskSpecOf(rewritten)
	if len(spec.Sites) != 3 {
		t.Fatalf("expected 3 sites parsed from rewritten spec, got %d", len(spec.Sites))
	}
	req := contTurn("u_mybot_rewrite", rewritten, "execute")
	if !desktopTurnPublishApproved(req) {
		t.Fatalf("expected rewritten multi-site publish spec to be publish-approved")
	}
}

func TestMultiSitePublishRecordDoesNotLeakDraftOrPlannedImages(t *testing.T) {
	runID := "run-multisite-record-isolation"
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", RunID: runID}
	t.Cleanup(func() { desktopPublishRunTake(runID) })

	// Site 1 (csdn) records 6 planned images and a CSDN draft URL.
	desktopPublishUseSite(runID, "csdn")
	desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.PlannedImages = 6
		r.Drafts = []string{"https://editor.csdn.net/md/?articleId=123"}
	})
	if r, ok := desktopPublishRecordOf(runID); !ok || r.PlannedImages != 6 || len(r.Drafts) != 1 {
		t.Fatalf("expected csdn record with 6 images and 1 draft, got ok=%v rec=%+v", ok, r)
	}

	// Switching to Site 2 (zhihu) must isolate PlannedImages and Drafts even
	// when TaskSpec has only one site (e.g., a continuation turn).
	desktopPublishUseSite(runID, "zhihu")
	if r, ok := desktopPublishRecordOf(runID); ok && (r.PlannedImages != 0 || len(r.Drafts) != 0) {
		t.Fatalf("expected clean zhihu record after site switch, got rec=%+v", r)
	}
}

func TestMultiSiteTaskSpecSurvivesContinuationAndRestartWithoutCuttingOffRemainingSites(t *testing.T) {
	t.Setenv("MACLAW_SRV_DATA_DIR", t.TempDir())
	desktopSessionTaskSpecMu.Lock()
	desktopSessionTaskSpecs = map[string]desktopSessionTaskSpecEntry{}
	desktopRunTaskSpecKeys = map[string]string{}
	desktopSessionTaskSpecMu.Unlock()

	makeTurn := func(runID, text string) agentruntime.TurnRequest {
		var req agentservice.ExecuteRequest
		req.Message.Content = text
		req.RawUserContent = text
		req.ResolvedUserContent = text
		req.Message.Metadata = map[string]string{"bot_id": "bot_mybot"}
		return agentruntime.TurnRequest{
			Scope: agentruntime.Scope{TenantID: "t", UserID: "u_cont", SessionID: "sess_cont", RunID: runID},
			Input: req,
		}
	}

	// 1. Original 3-site publish order.
	orig := "去hugging face上找一篇热门的daily paper，做图文综述后发到小红书，csdn及知乎。"
	turn1 := makeTurn("run_cont_1", orig)
	if got := desktopTaskRequestText(turn1); got != orig {
		t.Fatalf("expected original request, got %q", got)
	}
	desktopNoteTaskSpec("run_cont_1", orig)
	t.Cleanup(func() {
		desktopTaskSpecs.Delete("run_cont_1")
		desktopTaskSpecs.Delete("run_cont_2")
		desktopTaskSpecs.Delete("run_cont_3")
		desktopPublishRunTake("run_cont_2")
	})

	// 2. Simulate service restart (clear in-memory cache).
	desktopSessionTaskSpecMu.Lock()
	desktopSessionTaskSpecs = map[string]desktopSessionTaskSpecEntry{}
	desktopSessionTaskSpecMu.Unlock()

	// 3. Follow-up turn ("确认发布") must inherit the 3-site spec from disk.
	turn2 := makeTurn("run_cont_2", "确认发布")
	resolved2 := desktopTaskRequestText(turn2)
	desktopNoteTaskSpec("run_cont_2", resolved2)
	if base := desktopTaskSpecBase("run_cont_2"); len(base.Sites) != 3 {
		t.Fatalf("expected 3 sites inherited on continuation turn, got %d (%q)", len(base.Sites), resolved2)
	}

	// Publishing only Zhihu must NOT terminate the run while CSDN/Xiaohongshu remain.
	scope2 := agentruntime.Scope{TenantID: "t", UserID: "u_cont", RunID: "run_cont_2"}
	desktopPublishUseSite("run_cont_2", "zhihu")
	desktopRecordPublish(scope2, browser.PublishSpec{Title: "t", EditorURL: "https://zhuanlan.zhihu.com/write"}, &browser.PublishReport{State: browser.PublishLive, ResultURL: "https://zhuanlan.zhihu.com/p/1"})
	if _, done := desktopPublishSettled("run_cont_2"); done {
		t.Fatal("publishing only 1 of 3 sites must NOT prematurely settle the run")
	}

	// 4. Retry turn ("重试") also inherits the 3-site spec.
	turn3 := makeTurn("run_cont_3", "重试")
	resolved3 := desktopTaskRequestText(turn3)
	if len(desktopTaskSpecOf(resolved3).Sites) != 3 {
		t.Fatalf("expected 3 sites inherited on retry turn, got %q", resolved3)
	}

	// 5. Unrelated new request ("北京天气") must NOT inherit the old 3-site spec.
	unrelated := makeTurn("run_cont_weather", "北京天气")
	if got := desktopTaskRequestText(unrelated); got != "北京天气" {
		t.Fatalf("unrelated turn must not inherit publish spec, got %q", got)
	}

	// 6. Settling the remaining 2 sites settles the run and clears the session spec.
	desktopPublishUseSite("run_cont_2", "csdn")
	desktopRecordPublish(scope2, browser.PublishSpec{Title: "t", EditorURL: "https://editor.csdn.net/md/"}, &browser.PublishReport{State: browser.PublishLive, ResultURL: "https://blog.csdn.net/u/article/details/2"})
	desktopPublishUseSite("run_cont_2", "xiaohongshu")
	desktopRecordPublish(scope2, browser.PublishSpec{Title: "t", EditorURL: "https://creator.xiaohongshu.com/publish/publish"}, &browser.PublishReport{State: browser.PublishLive, ResultURL: "https://www.xiaohongshu.com/explore/3"})
	if _, done := desktopPublishSettled("run_cont_2"); !done {
		t.Fatal("expected run to settle once all 3 sites are published")
	}
	// After all 3 sites settled, a subsequent "继续" must NOT resurrect the finished 3-site spec.
	if got := desktopTaskRequestText(makeTurn("run_cont_4", "继续")); got != "继续" {
		t.Fatalf("expected cleared session spec after all sites settled, got %q", got)
	}
}

func TestSiteProfileDrivenPublishDetectionMatchesHedgedIntakeRewrite(t *testing.T) {
	hedged := "从 Hugging Face 上选择一篇近期热门的论文，撰写一篇图文综述。然后分别按平台特点适配并准备发布内容：小红书（短平快、分点图文、带话题标签）、CSDN（技术长文、含代码/公式/图表）、知乎（深度问答式或专栏文章风格）。产出一份发布稿，如具备发布渠道则执行发布，否则给出可直接复制发布的完整稿件。"
	if !desktopPublishAskRe.MatchString(hedged) {
		t.Fatal("expected site-profile-driven publish matcher to recognize hedged intake rewrite")
	}
	if spec := desktopTaskSpecOf(hedged); len(spec.Sites) != 3 {
		t.Fatalf("expected 3 sites parsed from hedged rewrite, got %d", len(spec.Sites))
	}
	// Negated publish request naming sites must still be rejected.
	negated := "只写小红书、CSDN和知乎的草稿，不要发布"
	if desktopPublishAskRe.MatchString(negated) {
		t.Fatal("negated publish request must not match")
	}
	// Read-only status check mentioning "已发布" + "不要重新发布" must NOT match.
	statusCheck := "检查小红书笔记是否可见：打开 creator.xiaohongshu.com 的 note-manager 看这条笔记的状态（已发布/审核中/不可见）。不要重新发布。"
	if desktopPublishAskRe.MatchString(statusCheck) {
		t.Fatal("read-only status check mentioning 已发布 and 不要重新发布 must not match as publish task")
	}
}
