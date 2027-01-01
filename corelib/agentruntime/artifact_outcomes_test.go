package agentruntime

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

func TestResponseHasPDF(t *testing.T) {
	for _, tc := range []struct {
		name, path, mime string
	}{
		{"report.pdf", "", ""},
		{"", "/tmp/report.pdf", ""},
		{"", "", "application/pdf; charset=utf-8"},
	} {
		if !ResponseHasPDF(tc.name, tc.path, tc.mime) {
			t.Errorf("ResponseHasPDF(%q,%q,%q)=false", tc.name, tc.path, tc.mime)
		}
	}
	if ResponseHasPDF("report.txt", "/tmp/report.txt", "text/plain") {
		t.Fatal("non-PDF response was classified as PDF")
	}
}

func TestHostOwnedGeneratePDFSucceeded(t *testing.T) {
	if strings.Contains(HostPublishedCurrentChannelFileNote, "send_file") || strings.Contains(HostPublishedCurrentChannelFileNote, "deliver it through") {
		t.Fatalf("publish note asks the model to send: %q", HostPublishedCurrentChannelFileNote)
	}
	if !strings.Contains(HostPublishedCurrentChannelFileNote, "This is not a send.") || !strings.Contains(HostPublishedCurrentChannelFileNote, "already has a PDF") || !strings.Contains(HostPublishedCurrentChannelFileNote, "only the content of this call") {
		t.Fatalf("publish note = %q", HostPublishedCurrentChannelFileNote)
	}
	if !strings.Contains(HostPublishedCurrentChannelFileNote, "held in memory") || !strings.Contains(HostPublishedCurrentChannelFileNote, "not on disk yet") || !strings.Contains(HostPublishedCurrentChannelFileNote, "do not search the filesystem") {
		t.Fatalf("publish note must explain in-memory lifecycle: %q", HostPublishedCurrentChannelFileNote)
	}
	if !HostOwnedGeneratePDFSucceeded(HostPublishedCurrentChannelFileNote) {
		t.Fatal("host attach note was not recognized")
	}
	const pdfPath = `C:\task\workspace\天气.pdf`
	slashPath := filepath.ToSlash(pdfPath)
	mailed := HostPublishedMailboxAttachmentNote(pdfPath)
	if !HostOwnedGeneratePDFSucceeded(mailed) || !strings.HasSuffix(mailed, "\n"+slashPath) || !strings.Contains(mailed, "mailbox_send") || !strings.Contains(mailed, "This is not a send.") {
		t.Fatalf("mailbox note = %q", mailed)
	}
	if strings.Contains(mailed, "not on disk yet") {
		t.Fatalf("mailbox note contradicts the saved attachment path: %q", mailed)
	}
	if slashPath != pdfPath && strings.Contains(mailed, pdfPath) {
		t.Fatalf("backslash path is not a JSON string: %q", mailed)
	}
	if strings.Contains(mailed, "send_file") || strings.Contains(mailed, "deliver it through") {
		t.Fatalf("mailbox note names the chat send tool: %q", mailed)
	}
	if HostPublishedMailboxAttachmentNote("  ") != HostPublishedCurrentChannelFileNote {
		t.Fatal("blank mailbox path changed the chat note")
	}
	if !HostOwnedGeneratePDFSucceeded("PDF artifact published; deliver it through the current-channel file adapter.") {
		t.Fatal("success marker was not recognized")
	}
	for _, result := range []string{
		"failed: PDF artifact published was not created",
		"[system rejected] parameter_schema_invalid",
		"[system unknown] provider timeout",
	} {
		if HostOwnedGeneratePDFSucceeded(result) {
			t.Errorf("failure marker was accepted: %q", result)
		}
	}
}

func TestArtifactAttachErrorProjection(t *testing.T) {
	if !ShouldClearStaleErrorAfterArtifactAttach("LLM call failed: timeout") {
		t.Fatal("ordinary stale error should be cleared")
	}
	for _, err := range []string{"cancelled", "semantic_capability_unmet", "[system rejected] x", "daily_llm_budget_exceeded", "recovery_checkpoint_failed", "panicked", agent.ErrNoProgress} {
		if ShouldClearStaleErrorAfterArtifactAttach(err) || !KeepVisibleErrorAfterArtifactAttach(err) {
			t.Errorf("protected error projection incorrect for %q", err)
		}
	}
}
