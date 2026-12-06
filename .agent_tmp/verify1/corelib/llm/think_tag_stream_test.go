package llm

import (
	"strings"
	"testing"
)

func TestDivertInlineThinkTagsKeepsTheScratchpadOffTheAnswer(t *testing.T) {
	var visible, reasoning strings.Builder
	write, flush := DivertInlineThinkTags(
		func(delta string) { visible.WriteString(delta) },
		func(delta string) { reasoning.WriteString(delta) },
	)
	write("<thi")
	write("nk>The user wants a C++ game.</think>")
	write("Ready.")
	write("&lt;think&gt;Let me check the workspace.&lt;/think&gt;")
	flush()

	if strings.Contains(visible.String(), "think>") || strings.Contains(visible.String(), "The user wants") || strings.Contains(visible.String(), "Let me check") {
		t.Fatalf("visible = %q", visible.String())
	}
	if visible.String() != "Ready." {
		t.Fatalf("visible = %q", visible.String())
	}
	if got, want := reasoning.String(), "The user wants a C++ game.\nLet me check the workspace."; got != want {
		t.Fatalf("reasoning = %q, want %q", got, want)
	}
}

func TestDivertInlineThinkTagsSeparatesBlocksButNotChunks(t *testing.T) {
	var reasoning strings.Builder
	write, flush := DivertInlineThinkTags(
		func(string) {},
		func(delta string) { reasoning.WriteString(delta) },
	)
	write("<think>se")
	write("cret</think><think>next</think>")
	write("<think>a\n</think><think>b</think>")
	flush()
	if got, want := reasoning.String(), "secret\nnext\na\nb"; got != want {
		t.Fatalf("reasoning = %q, want %q", got, want)
	}
}

func TestParseSSEDivertsEscapedThinkTagsFromContent(t *testing.T) {
	body := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"&lt;think&gt;The user wants a plan.&lt;/think&gt;Ready."}}]}`,
		"data: [DONE]",
		"",
	}, "\n")
	var visible, reasoning strings.Builder
	resp, err := parseSSEStreamWithReasoning(strings.NewReader(body),
		func(delta string) { visible.WriteString(delta) },
		func(delta string) { reasoning.WriteString(delta) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if visible.String() != "Ready." {
		t.Fatalf("callback visible = %q", visible.String())
	}
	if !strings.Contains(reasoning.String(), "The user wants a plan.") {
		t.Fatalf("callback reasoning = %q", reasoning.String())
	}
	if len(resp.Choices) == 0 || resp.Choices[0].Message.Content != "Ready." {
		t.Fatalf("message = %+v", resp.Choices)
	}
	if !strings.Contains(resp.Choices[0].Message.ReasoningContent, "The user wants a plan.") {
		t.Fatalf("reasoning content = %q", resp.Choices[0].Message.ReasoningContent)
	}
}

func TestSplitInlineThinkTagsDoesNotSwallowTheAnswer(t *testing.T) {
	visible, reasoning := SplitInlineThinkTags("<think>plan &lt;/think&gt; Ready")
	if strings.TrimSpace(visible) != "Ready" || reasoning != "plan" {
		t.Fatalf("visible=%q reasoning=%q", visible, reasoning)
	}
	visible, reasoning = SplitInlineThinkTags("İ<THINK>secret</think>Ready")
	if visible != "İReady" || reasoning != "secret" {
		t.Fatalf("visible=%q reasoning=%q", visible, reasoning)
	}
	visible, _ = SplitInlineThinkTags("use <third> in the answer")
	if visible != "use <third> in the answer" {
		t.Fatalf("visible=%q", visible)
	}
	// A "<" too close to the end to be a tag must stay. The scan used to
	// slice past the string when it jumped to that byte.
	visible, reasoning = SplitInlineThinkTags("see <x> then <think>plan</think>Ready")
	if visible != "see <x> then Ready" || reasoning != "plan" {
		t.Fatalf("visible=%q reasoning=%q", visible, reasoning)
	}
	visible, _ = SplitInlineThinkTags("code <x")
	if visible != "code <x" {
		t.Fatalf("visible=%q", visible)
	}
}

func TestParseSSEEscapedThinkKeepsALeadingBackslash(t *testing.T) {
	body := []byte(strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"&lt;think&gt;plan&lt;/think&gt;\\Ready"}}]}`,
		"data: [DONE]",
		"",
	}, "\n"))
	resp, err := ParseSSEToResponse(body)
	if err != nil {
		t.Fatalf("ParseSSEToResponse: %v", err)
	}
	if len(resp.Choices) == 0 {
		t.Fatal("expected a choice")
	}
	if got := resp.Choices[0].Message.Content; got != `\Ready` {
		t.Fatalf("content = %q", got)
	}
	if strings.Contains(resp.Choices[0].Message.ReasoningContent, "plan") == false {
		t.Fatalf("reasoning = %q", resp.Choices[0].Message.ReasoningContent)
	}
}

func TestDivertInlineThinkTagsHoldsAnEscapedTagSplitAfterAmpersand(t *testing.T) {
	var visible, reasoning strings.Builder
	write, flush := DivertInlineThinkTags(
		func(delta string) { visible.WriteString(delta) },
		func(delta string) { reasoning.WriteString(delta) },
	)
	write("hello &")
	write("lt;think&gt;secret&lt;/think&gt;Ready")
	write("<THI")
	write("NK>more</THINK>")
	flush()
	if visible.String() != "hello Ready" {
		t.Fatalf("visible=%q", visible.String())
	}
	if !strings.Contains(reasoning.String(), "secret") || !strings.Contains(reasoning.String(), "more") {
		t.Fatalf("reasoning=%q", reasoning.String())
	}
}
