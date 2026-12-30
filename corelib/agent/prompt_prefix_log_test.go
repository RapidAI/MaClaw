package agent

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestM6_LogPromptSegment_FormatAndSuppression(t *testing.T) {
	ResetPromptPrefixPins()
	t.Cleanup(ResetPromptPrefixPins)

	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	meta := PromptPrefixMeta{
		ConversationID: "agents:gui-test",
		BotID:          "gui-bot",
		Provider:       "openai",
		Model:          "m",
	}
	in := PromptPrefixInput{
		ProvideSystem: true,
		Segments:      PromptPrefixSegments{System: ""},
	}
	d1 := PrepareConversationPrefix(meta, in)
	d2 := PrepareConversationPrefix(meta, in)

	// PromptPrefixDecision hash fields must keep their existing contract (non-empty sha256 strings).
	if !strings.HasPrefix(d1.SystemHash, "sha256:") || !strings.HasPrefix(d2.PrefixHash, "sha256:") {
		t.Fatalf("PromptPrefixDecision hash contract broken: d1=%+v d2=%+v", d1, d2)
	}

	out := buf.String()
	lines := make([]string, 0)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.Contains(line, "prompt_segment ") {
			lines = append(lines, line)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("expected second unchanged all-empty agents: log to be suppressed (1 line), got %d:\n%s", len(lines), out)
	}
	line := lines[0]
	for _, want := range []string{
		"conversation_id=agents:gui-test",
		"bot_id=gui-bot",
		"tools=-",
		"system=empty",
		"memory_snapshot=-",
		"first_message=-",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("expected log line to contain %q, got:\n%s", want, line)
		}
	}
}
