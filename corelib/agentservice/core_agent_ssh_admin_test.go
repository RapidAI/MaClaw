package agentservice

import (
	"testing"
	"time"
)

func TestSanitizeSSHOutputLineStripsANSIAndTruncates(t *testing.T) {
	line := "[32mok[0m done"
	if got := sanitizeSSHOutputLine(line); got != "ok done" {
		t.Fatalf("ansi strip=%q", got)
	}
	long := make([]rune, 500)
	for i := range long {
		long[i] = 'x'
	}
	if got := []rune(sanitizeSSHOutputLine(string(long))); len(got) != 400 {
		t.Fatalf("truncated len=%d", len(got))
	}
	if got := sanitizeSSHOutputLine("  ]0;titleplain  "); got != "plain" {
		t.Fatalf("osc/control strip=%q", got)
	}
}

func TestFormatSSHTimeOrdersLexicographicallyLikeTime(t *testing.T) {
	base := time.Date(2026, 10, 22, 7, 5, 0, 0, time.UTC)
	half := base.Add(500 * time.Millisecond)
	quarter := base.Add(120 * time.Millisecond)
	if !(formatSSHTime(quarter) < formatSSHTime(half)) {
		t.Fatalf("120ms must sort before 500ms: %q vs %q", formatSSHTime(quarter), formatSSHTime(half))
	}
	if formatSSHTime(time.Time{}) != "" {
		t.Fatal("zero time must be empty")
	}
}
