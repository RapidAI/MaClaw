package main

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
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
