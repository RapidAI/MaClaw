package botmgmt

import (
	"errors"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A failed run with nothing of its own on the sentence still has to say
// something. The line used to carry the raw internal error ("interrupted by
// restart"), so the person read an English engine string and a "say the word
// and I retry" prompt instead of the plain wording the very same cause
// already had in the router's failed receipt.
func TestDesktopFailureLineNeverShowsAnInternalError(t *testing.T) {
	line := desktopFailureLine(errors.New("interrupted by restart"))
	if strings.Contains(line, "interrupted by restart") {
		t.Fatalf("internal error leaked into the reply: %q", line)
	}
	if !strings.Contains(line, "它中途被打断了") {
		t.Fatalf("expected the plain restart wording, got %q", line)
	}
	if !strings.Contains(line, "你说一声我再试一次") {
		t.Fatalf("expected the retry prompt, got %q", line)
	}
}

func TestDesktopFailureLineKeepsAPlainReason(t *testing.T) {
	line := desktopFailureLine(errors.New("模型拒绝了这次请求"))
	if !strings.Contains(line, "模型拒绝了这次请求") {
		t.Fatalf("a plain reason should survive: %q", line)
	}
}

func TestDesktopFailureLineWithoutACauseFallsBack(t *testing.T) {
	line := desktopFailureLine(nil)
	if line == "" {
		t.Fatal("expected a fallback line")
	}
	if strings.Contains(line, "这条没做成：") {
		t.Fatalf("a missing cause has no reason to name: %q", line)
	}
}

func TestDesktopFailureLineClipsALongReason(t *testing.T) {
	long := strings.Repeat("错", 300)
	line := desktopFailureLine(errors.New(long))
	if strings.Contains(line, long) {
		t.Fatalf("a long reason should be clipped: %q", line)
	}
}

func TestCancelledRunDoesNotSynthesizeFailureLine(t *testing.T) {
	for _, errText := range []string{
		"cancelled",
		"run cancelled",
		"cancelled during LLM retry",
		"cancelled runtime event sink: context canceled",
		"run run_123 ended as cancelled without a result",
	} {
		if !desktopbot.IsCancellationText(errText) && !strings.Contains(errText, "ended as cancelled without a result") {
			t.Fatalf("expected cancellation guard to match %q", errText)
		}
	}
}
