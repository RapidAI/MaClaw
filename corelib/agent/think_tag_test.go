package agent

import (
	"strings"
	"testing"
)

func TestPromoteEmptyContentAnswerKeepsParkedScratchOut(t *testing.T) {
	scratch := "The user wants a C++ game."
	if got := promoteEmptyContentAnswer("", scratch, "", 0, true); got != "" {
		t.Fatalf("parked scratch became %q", got)
	}
	if got := promoteEmptyContentAnswer("", "已完成。\n"+scratch, "已完成。", 0, true); got != "已完成。" {
		t.Fatalf("channel answer = %q", got)
	}
	if got := promoteEmptyContentAnswer("", "答案在思考里。", "", 0, false); got != "答案在思考里。" {
		t.Fatalf("reasoning answer = %q", got)
	}
	if got := promoteEmptyContentAnswer("Ready.", scratch, "", 0, true); got != "Ready." {
		t.Fatalf("visible answer = %q", got)
	}
	if got := promoteEmptyContentAnswer("", scratch, "已完成。", 1, true); got != "" {
		t.Fatalf("tool turn copied %q", got)
	}
}

func TestStripThinkingTagsDropsLiteralAndEscapedBlocks(t *testing.T) {
	got := StripThinkingTags("<think>The user wants a plan.</think>\n\nReady.\n&lt;think&gt;check the workspace&lt;/think&gt;")
	if strings.Contains(got, "think") || strings.Contains(got, "The user wants") || strings.Contains(got, "workspace") {
		t.Fatalf("stripped = %q", got)
	}
	if got != "Ready." {
		t.Fatalf("stripped = %q", got)
	}
	if StripThinkingTags("use <third> in the answer") != "use <third> in the answer" {
		t.Fatal("a word that only shares a prefix must stay")
	}
}
