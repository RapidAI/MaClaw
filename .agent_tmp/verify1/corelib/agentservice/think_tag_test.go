package agentservice

import "testing"

func TestStripThinkingTagsKeepsTheAnswerAfterAnEscapedClose(t *testing.T) {
	got := stripThinkingTags("<think>plan &lt;/think&gt; Ready")
	if got != "Ready" {
		t.Fatalf("got %q", got)
	}
	got = stripThinkingTags("İ<THINK>secret</think>Ready")
	if got != "İReady" {
		t.Fatalf("got %q", got)
	}
	if got := stripThinkingTags("use <third> in the answer"); got != "use <third> in the answer" {
		t.Fatalf("got %q", got)
	}
}
