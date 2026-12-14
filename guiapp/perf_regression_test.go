package guiapp

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/security"
)

func TestRepetitionFilter_LongUnpunctuatedRepetitionDetected(t *testing.T) {
	var out strings.Builder
	f := newRepetitionFilter(func(s string) { out.WriteString(s) })
	// Build a 600-rune phrase without sentence boundaries or double newlines,
	// repeated twice so pending exceeds repWindowMaxRunes/2.
	phrase := strings.Repeat("alpha beta gamma delta epsilon ", 20)
	full := phrase + phrase + phrase
	for i := 0; i < len(full); i += 8 {
		end := i + 8
		if end > len(full) {
			end = len(full)
		}
		f.Write(full[i:end])
		if f.Halted() {
			break
		}
	}
	f.Flush()
	if !f.Halted() {
		t.Fatal("expected long unpunctuated repetition to halt")
	}
	if f.SuppressedRunes() == 0 {
		t.Fatal("expected suppressed runes > 0")
	}
}

func TestRepetitionFilter_LongFencedCodeBlockPassesThrough(t *testing.T) {
	var out strings.Builder
	f := newRepetitionFilter(func(s string) { out.WriteString(s) })
	var sb strings.Builder
	sb.WriteString("```go\n")
	for i := 0; i < 80; i++ {
		sb.WriteString(fmt.Sprintf("\tfmt.Println(\"line %d with values x < y and a == b\")\n", i))
	}
	sb.WriteString("```")
	code := sb.String()
	for i := 0; i < len(code); i += 12 {
		end := i + 12
		if end > len(code) {
			end = len(code)
		}
		f.Write(code[i:end])
	}
	f.Flush()
	if f.Halted() {
		t.Fatal("expected fenced code block not to halt")
	}
	if out.String() != code {
		t.Fatalf("output length = %d, want %d", out.Len(), len(code))
	}
}

func BenchmarkRepetitionFilter_LongUnpunctuatedProse(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 120; i++ {
		sb.WriteString(fmt.Sprintf("item %03d processes record alpha beta gamma delta ", i))
	}
	text := sb.String()
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		f := newRepetitionFilter(func(string) {})
		for i := 0; i < len(text); i += 6 {
			end := i + 6
			if end > len(text) {
				end = len(text)
			}
			f.Write(text[i:end])
		}
		f.Flush()
	}
}

func BenchmarkTokenViewerEvents_ReasoningStream(b *testing.B) {
	b.ReportAllocs()
	for n := 0; n < b.N; n++ {
		session := fmt.Sprintf("bench-think-%d", n)
		for i := 0; i < 500; i++ {
			_ = tokenViewerEvents(AIAssistantStreamEvent{
				SessionKey: session,
				RequestID:  "req-1",
				Sequence:   uint64(i + 1),
				Text:       "\x01thinking token piece ",
			}, "")
		}
		_ = closeThinkingEvents(session, "req-1", 501, "")
	}
}

func BenchmarkClipPendingPieces(b *testing.B) {
	b.ReportAllocs()
	for n := 0; n < b.N; n++ {
		var pieces []string
		nbytes := 0
		clipped := false
		for i := 0; i < 2000; i++ {
			tok := "token-piece-01234567"
			pieces = append(pieces, tok)
			nbytes += len(tok)
			pieces = clipPendingPieces(pieces, &nbytes, &clipped, 4096)
		}
	}
}

func BenchmarkPolicyEngineEvaluateParallel(b *testing.B) {
	engine := &PolicyEngine{
		mode: "standard",
		rules: []security.PolicyRule{
			{Name: "deny-rm", ToolPattern: "bash", ArgsPattern: `rm\s+-rf\s+/`, Action: security.PolicyDeny, Priority: 1},
			{Name: "invalid-re", ToolPattern: "bash", ArgsPattern: `[invalid(`, Action: security.PolicyDeny, Priority: 2},
			{Name: "allow-read", ToolPattern: "read_file", Action: security.PolicyAllow, Priority: 3},
		},
	}
	args := map[string]interface{}{"command": "go test ./..."}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_ = engine.Evaluate("bash", args, security.RiskMedium)
		}
	})
}

func TestPostConversationScheduler_IdleWorkersExit(t *testing.T) {
	done := make(chan string, 10)
	s := newPostConversationScheduler(&IMMessageHandler{})
	s.idleTimeout = 25 * time.Millisecond
	s.runTask = func(_ context.Context, task postConversationTask) {
		done <- task.UserID
	}

	for i := 0; i < 8; i++ {
		s.Enqueue(postConversationTask{UserID: fmt.Sprintf("owner-%d", i), RequestID: "r1"})
	}
	for i := 0; i < 8; i++ {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for scheduled tasks")
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		n := len(s.owners)
		s.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	s.mu.Lock()
	remaining := len(s.owners)
	s.mu.Unlock()
	t.Fatalf("expected all idle owner workers to exit and be evicted, still have %d", remaining)
}
