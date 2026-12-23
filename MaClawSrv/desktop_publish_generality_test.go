package main

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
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
	t.Cleanup(func() { desktopClearPostClaims(runID) })

	items := []agent.DesktopDeliverable{
		{ID: "p1", Kind: desktopContractPost, Label: "小红书"},
		{ID: "p2", Kind: desktopContractPost, Label: "CSDN"},
		{ID: "p3", Kind: desktopContractPost, Label: "知乎"},
	}
	desktopNotePostClaim(runID, desktopPostClaim{Identity: "https://www.xiaohongshu.com/explore/aaa", Complete: true})
	desktopNotePostClaim(runID, desktopPostClaim{Identity: "https://blog.csdn.net/u/article/details/111", Complete: true})
	desktopNotePostClaim(runID, desktopPostClaim{Identity: "https://zhuanlan.zhihu.com/p/222", Complete: true})

	verdict, why := desktopAttributedVerdict(runID, &agentservice.Message{Content: "三平台均已发布"}, items)
	if verdict != agentservice.TaskOutcomeDone {
		t.Fatalf("expected 3-for-3 verified multi-site publish to close as done, got verdict=%q why=%q", verdict, why)
	}
}
