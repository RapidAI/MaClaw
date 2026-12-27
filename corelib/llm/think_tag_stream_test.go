package llm

import (
	"encoding/json"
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

func TestSplitInlineThinkTagsPreservesMarkdownCode(t *testing.T) {
	regression := "贪婪解码：CPU 与 Vulkan 输出完全一致，均为 `<think>The user says \"Hello\". We need to respond in a friendly manner.`。\n- 吞吐量基准对比：99.81 tok/s"
	visible, reasoning := SplitInlineThinkTags(regression)
	if visible != regression || reasoning != "" {
		t.Fatalf("regression visible=%q reasoning=%q", visible, reasoning)
	}

	inlineClosed := "Use `<think>reasoning</think>` or `</think>` or `` `<think>` `` in markdown."
	visible, reasoning = SplitInlineThinkTags(inlineClosed)
	if visible != inlineClosed || reasoning != "" {
		t.Fatalf("inlineClosed visible=%q reasoning=%q", visible, reasoning)
	}

	fenced := "Example:\n```xml\n<think>literal\n```\nAfter.\n~~~\n</think>\n~~~\nEnd."
	visible, reasoning = SplitInlineThinkTags(fenced)
	if visible != fenced || reasoning != "" {
		t.Fatalf("fenced visible=%q reasoning=%q", visible, reasoning)
	}

	// Real think blocks outside code still split even when code is nearby.
	visible, reasoning = SplitInlineThinkTags("Note `code` <think>plan with `tick`</think>Done.")
	if visible != "Note `code` Done." || reasoning != "plan with `tick`" {
		t.Fatalf("realAfterCode visible=%q reasoning=%q", visible, reasoning)
	}

	// vLLM orphan close still peels when preceded by closed inline code or unclosed backtick.
	visible, reasoning = SplitInlineThinkTags("Check `foo` first.\n</think>\nFinal answer.")
	if visible != "\nFinal answer." || reasoning != "Check `foo` first." {
		t.Fatalf("vllmWithCode visible=%q reasoning=%q", visible, reasoning)
	}
	visible, reasoning = SplitInlineThinkTags("Check `unclosed\n</think>\nFinal answer.")
	if visible != "\nFinal answer." || reasoning != "Check `unclosed" {
		t.Fatalf("vllmWithUnclosedTick visible=%q reasoning=%q", visible, reasoning)
	}

	// List-indented fenced code block with blank line inside must stay intact.
	indentedFence := "1. Example:\n    ```xml\n    <think>literal\n\n    more\n    ```\nDone."
	visible, reasoning = SplitInlineThinkTags(indentedFence)
	if visible != indentedFence || reasoning != "" {
		t.Fatalf("indentedFence visible=%q reasoning=%q", visible, reasoning)
	}
}

func TestDivertInlineThinkTagsPreservesMarkdownCodeAcrossChunks(t *testing.T) {
	var visible, reasoning strings.Builder
	write, flush := DivertInlineThinkTags(
		func(delta string) { visible.WriteString(delta) },
		func(delta string) { reasoning.WriteString(delta) },
	)
	chunks := []string{
		"贪婪解码：CPU 与 Vulkan 输出完全一致，均为 `",
		"<thi",
		"nk>The user says \"Hello\".",
		"`。\n- 吞吐量基准对比：99.81 tok/s\n",
		"  ",
		"``",
		"`xml\n<think>in fence\n",
		"</think>\n  ```",
		"\nAfter fence.",
	}
	for _, c := range chunks {
		write(c)
	}
	flush()

	want := strings.Join(chunks, "")
	if visible.String() != want {
		t.Fatalf("visible = %q, want %q", visible.String(), want)
	}
	if reasoning.String() != "" {
		t.Fatalf("reasoning = %q, want empty", reasoning.String())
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

// The circled vLLM completion. The chat template already opened <think>, so
// the model emits only the closer.
const vllmOrphanThinkAnswer = "Need web access. Check the catalog for web tools. </think> 我先查一下可用的联网工具，然后获取北京实时天气。"
const vllmOrphanThinkOnly = "I need the latest weather info from the web. Let me search for web tools in the catalog. </think>"
const vllmOrphanThinkScratch = "Need web access. Check the catalog for web tools."
const vllmOrphanThinkVisible = "我先查一下可用的联网工具，然后获取北京实时天气。"
const vllmOrphanThinkOnlyScratch = "I need the latest weather info from the web. Let me search for web tools in the catalog."

func TestVLLMOrphanThinkSplitPeelsThePrefill(t *testing.T) {
	visible, reasoning := SplitInlineThinkTags(vllmOrphanThinkAnswer)
	if strings.TrimSpace(visible) != vllmOrphanThinkVisible || strings.Contains(visible, "</think>") {
		t.Fatalf("visible=%q", visible)
	}
	if reasoning != vllmOrphanThinkScratch {
		t.Fatalf("reasoning=%q", reasoning)
	}
	trimmed, parked := splitOpenAIThinkingTags(vllmOrphanThinkAnswer)
	if trimmed != vllmOrphanThinkVisible || parked != vllmOrphanThinkScratch {
		t.Fatalf("stored visible=%q reasoning=%q", trimmed, parked)
	}

	visible, reasoning = SplitInlineThinkTags(vllmOrphanThinkOnly)
	if visible != "" || reasoning != vllmOrphanThinkOnlyScratch {
		t.Fatalf("think-only visible=%q reasoning=%q", visible, reasoning)
	}
	trimmed, parked = splitOpenAIThinkingTags(vllmOrphanThinkOnly)
	if trimmed != "" || parked != vllmOrphanThinkOnlyScratch {
		t.Fatalf("stored think-only visible=%q reasoning=%q", trimmed, parked)
	}
}

func TestVLLMOrphanThinkSplitKeepsOrdinaryBrackets(t *testing.T) {
	visible, reasoning := SplitInlineThinkTags("see </ note")
	if visible != "see </ note" || reasoning != "" {
		t.Fatalf("visible=%q reasoning=%q", visible, reasoning)
	}
	visible, reasoning = SplitInlineThinkTags("plan &lt;/think&gt; Ready")
	if visible != " Ready" || reasoning != "plan" {
		t.Fatalf("escaped visible=%q reasoning=%q", visible, reasoning)
	}
	visible, reasoning = SplitInlineThinkTags("scratch </think> answer <think>more</think> tail")
	if visible != " answer  tail" || reasoning != "scratch\nmore" {
		t.Fatalf("after open visible=%q reasoning=%q", visible, reasoning)
	}
	visible, reasoning = SplitInlineThinkTags("<think>plan</think> answer </think> stays")
	if visible != " answer </think> stays" || reasoning != "plan" {
		t.Fatalf("stray visible=%q reasoning=%q", visible, reasoning)
	}
	visible, reasoning = SplitInlineThinkTags("scratch </think> mid </think> end")
	if visible != " mid </think> end" || reasoning != "scratch" {
		t.Fatalf("second close visible=%q reasoning=%q", visible, reasoning)
	}
}

func TestVLLMOrphanThinkOneWriteDoesNotRetract(t *testing.T) {
	var visible []string
	var reasoning []string
	write, flush := DivertInlineThinkTags(
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
	)
	write(vllmOrphanThinkAnswer)
	flush()
	for _, delta := range visible {
		if strings.Contains(delta, "\x02") || strings.Contains(delta, "Need web") || strings.Contains(delta, "</think>") {
			t.Fatalf("visible deltas=%#v", visible)
		}
	}
	if strings.TrimSpace(strings.Join(visible, "")) != vllmOrphanThinkVisible {
		t.Fatalf("visible=%q", strings.Join(visible, ""))
	}
	if strings.Join(reasoning, "") != vllmOrphanThinkScratch {
		t.Fatalf("reasoning=%#v", reasoning)
	}
}

func TestVLLMOrphanThinkSplitCloseRetractsThePublishedPrefix(t *testing.T) {
	var visible []string
	var reasoning []string
	write, flush := DivertInlineThinkTags(
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
	)
	write(vllmOrphanThinkScratch + " </thi")
	write("nk> " + vllmOrphanThinkVisible)
	flush()
	if strings.Join(reasoning, "") != vllmOrphanThinkScratch {
		t.Fatalf("reasoning=%#v", reasoning)
	}
	reset := applyRejectedRoundDeltas(t, visible)
	if strings.TrimSpace(reset) != vllmOrphanThinkVisible {
		t.Fatalf("after reset=%q deltas=%#v", reset, visible)
	}
}

func TestVLLMOrphanThinkParseSSEParksThePrefill(t *testing.T) {
	body := strings.Join([]string{
		sseContentDelta(vllmOrphanThinkScratch + " </thi"),
		sseContentDelta("nk> " + vllmOrphanThinkVisible),
		"data: [DONE]",
		"",
	}, "\n")
	var visible []string
	var reasoning []string
	resp, err := parseSSEStreamWithReasoning(strings.NewReader(body),
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Choices) == 0 {
		t.Fatal("expected a choice")
	}
	msg := resp.Choices[0].Message
	if msg.Content != vllmOrphanThinkVisible {
		t.Fatalf("content=%q", msg.Content)
	}
	if msg.ReasoningContent != vllmOrphanThinkScratch || !msg.ThinkParked {
		t.Fatalf("reasoning=%q parked=%v", msg.ReasoningContent, msg.ThinkParked)
	}
	reset := applyRejectedRoundDeltas(t, visible)
	if strings.TrimSpace(reset) != vllmOrphanThinkVisible {
		t.Fatalf("after reset=%q deltas=%#v", reset, visible)
	}
	if strings.Join(reasoning, "") != vllmOrphanThinkScratch {
		t.Fatalf("callback reasoning=%#v", reasoning)
	}

	only, err := parseSSEStreamWithReasoning(strings.NewReader(strings.Join([]string{
		sseContentDelta(vllmOrphanThinkOnly),
		"data: [DONE]",
		"",
	}, "\n")), func(string) {}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	onlyMsg := only.Choices[0].Message
	if onlyMsg.Content != "" || onlyMsg.ReasoningContent != vllmOrphanThinkOnlyScratch || !onlyMsg.ThinkParked {
		t.Fatalf("think-only content=%q reasoning=%q parked=%v", onlyMsg.Content, onlyMsg.ReasoningContent, onlyMsg.ThinkParked)
	}
}

func TestVLLMOrphanThinkChainedFiltersPeelOnce(t *testing.T) {
	var visible []string
	var reasoning []string
	note := func(delta string) { reasoning = append(reasoning, delta) }
	outerWrite, outerFlush := DivertInlineThinkTags(
		func(delta string) { visible = append(visible, delta) },
		note,
	)
	innerWrite, innerFlush := DivertInlineThinkTags(outerWrite, note)
	innerWrite(vllmOrphanThinkScratch + " ")
	innerWrite("</think> " + vllmOrphanThinkVisible)
	innerFlush()
	outerFlush()
	if len(reasoning) != 1 || reasoning[0] != vllmOrphanThinkScratch {
		t.Fatalf("reasoning=%#v", reasoning)
	}
	markers := 0
	for _, delta := range visible {
		if strings.HasPrefix(delta, "\x02") {
			markers++
			if delta != "\x02" || strings.Contains(delta, "Need web") {
				t.Fatalf("retract=%q", delta)
			}
		}
	}
	if markers != 1 {
		t.Fatalf("retracts=%d deltas=%#v", markers, visible)
	}
	if strings.TrimSpace(applyRejectedRoundDeltas(t, visible)) != vllmOrphanThinkVisible {
		t.Fatalf("after reset deltas=%#v", visible)
	}
}

func TestVLLMOrphanThinkRejectMarkerDoesNotGlueOntoAHeldSuffix(t *testing.T) {
	var protocol []string
	reasoning := newReasoningProtocolStreamFilter(func(delta string) { protocol = append(protocol, delta) })
	reasoning.Write("<thinking")
	reasoning.Write("\x02kept")
	assertLeadingRejectMarker(t, protocol, "<thinking")

	var tools []string
	filter := newContentToolCallDeltaFilter(func(delta string) { tools = append(tools, delta) })
	filter.Write("{")
	filter.Write("\x02")
	filter.Flush()
	assertLeadingRejectMarker(t, tools, "{")

	var details []string
	block := &detailsFilter{downstream: func(delta string) { details = append(details, delta) }}
	block.Write("<deta")
	block.Write("\x02")
	assertLeadingRejectMarker(t, details, "<deta")
}

func sseContentDelta(text string) string {
	encoded, err := json.Marshal(text)
	if err != nil {
		panic(err)
	}
	return `data: {"choices":[{"delta":{"content":` + string(encoded) + `}}]}`
}

// applyRejectedRoundDeltas keeps the text after the last leading U+0002.
// The marker has to be its own leading delta; a glued scratchpad would not reset.
func applyRejectedRoundDeltas(t *testing.T, deltas []string) string {
	t.Helper()
	var b strings.Builder
	saw := false
	for _, delta := range deltas {
		if strings.Contains(delta, "\x02") && !strings.HasPrefix(delta, "\x02") {
			t.Fatalf("retract is not leading: %q", delta)
		}
		if strings.HasPrefix(delta, "\x02") {
			if strings.Contains(delta, "Need web") || strings.Contains(delta, "</think>") {
				t.Fatalf("retract carries the scratchpad: %q", delta)
			}
			b.Reset()
			b.WriteString(delta[len("\x02"):])
			saw = true
			continue
		}
		b.WriteString(delta)
	}
	if !saw {
		t.Fatal("expected a leading U+0002")
	}
	return b.String()
}

func assertLeadingRejectMarker(t *testing.T, deltas []string, held string) {
	t.Helper()
	saw := false
	for _, delta := range deltas {
		if strings.Contains(delta, "\x02") {
			if !strings.HasPrefix(delta, "\x02") || strings.Contains(delta, held) {
				t.Fatalf("glued retract %q in %#v", delta, deltas)
			}
			saw = true
		}
		if strings.Contains(delta, held) {
			t.Fatalf("held suffix %q survived in %#v", held, deltas)
		}
	}
	if !saw {
		t.Fatalf("deltas=%#v", deltas)
	}
}

func divertPrefillThink(onVisible, onReasoning TokenCallback) (write func(string), flush func()) {
	filter := newOpenAIThinkTagStreamFilter(onVisible, onReasoning)
	filter.expectPrefillThink()
	return filter.Write, filter.Flush
}

func assertNoPrefillLeak(t *testing.T, deltas []string) {
	t.Helper()
	for _, delta := range deltas {
		if delta == "\x02" {
			continue
		}
		if strings.Contains(delta, "\x02") || strings.Contains(delta, "Need web") || strings.Contains(delta, "latest weather") || strings.Contains(delta, "</think>") {
			t.Fatalf("published unresolved text %q in %#v", delta, deltas)
		}
	}
}

// visibleWithoutWindowSync drops a lone U+0002. That marker closes the next
// splitter's implicit window. It is not answer text. A glued marker is kept
// so the comparison fails.
func visibleWithoutWindowSync(deltas []string) string {
	var b strings.Builder
	for _, delta := range deltas {
		if delta == "\x02" {
			continue
		}
		b.WriteString(delta)
	}
	return b.String()
}

func sawLoneWindowSync(deltas []string) bool {
	n := 0
	for _, delta := range deltas {
		if delta == "\x02" {
			n++
			continue
		}
		if strings.Contains(delta, "\x02") {
			return false
		}
	}
	return n == 1
}

func TestVLLMPrefillHoldDoesNotPublishThePrefix(t *testing.T) {
	var visible []string
	var reasoning []string
	write, flush := divertPrefillThink(
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
	)
	write(vllmOrphanThinkScratch + " </thi")
	if len(visible) != 0 || len(reasoning) != 0 {
		t.Fatalf("published before the closer visible=%#v reasoning=%#v", visible, reasoning)
	}
	write("nk> " + vllmOrphanThinkVisible)
	write("。")
	if strings.Join(reasoning, "") != vllmOrphanThinkScratch {
		t.Fatalf("reasoning=%#v", reasoning)
	}
	assertNoPrefillLeak(t, visible)
	if !sawLoneWindowSync(visible) || strings.TrimSpace(visibleWithoutWindowSync(visible)) != vllmOrphanThinkVisible+"。" {
		t.Fatalf("visible=%#v", visible)
	}
	flush()

	visible = nil
	reasoning = nil
	write, flush = divertPrefillThink(
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
	)
	write(vllmOrphanThinkOnly)
	flush()
	assertNoPrefillLeak(t, visible)
	if visibleWithoutWindowSync(visible) != "" || !sawLoneWindowSync(visible) || strings.Join(reasoning, "") != vllmOrphanThinkOnlyScratch {
		t.Fatalf("think-only visible=%#v reasoning=%#v", visible, reasoning)
	}
}

func TestVLLMPrefillHoldKeepsALaterCloseAndAnExplicitOpen(t *testing.T) {
	var visible []string
	var reasoning []string
	write, flush := divertPrefillThink(
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
	)
	write(vllmOrphanThinkScratch + "</think> answer </think> tail")
	flush()
	if strings.Join(reasoning, "") != vllmOrphanThinkScratch {
		t.Fatalf("reasoning=%#v", reasoning)
	}
	if !sawLoneWindowSync(visible) || strings.Contains(visibleWithoutWindowSync(visible), "Need web") {
		t.Fatalf("visible=%#v", visible)
	}
	if got := visibleWithoutWindowSync(visible); got != " answer </think> tail" {
		t.Fatalf("later close = %q", got)
	}

	visible = nil
	reasoning = nil
	write, flush = divertPrefillThink(
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
	)
	write("preface <thi")
	if len(visible) != 0 {
		t.Fatalf("published before the open %#v", visible)
	}
	write("nk>secret</think>Ready")
	flush()
	if strings.Join(reasoning, "") != "secret" {
		t.Fatalf("reasoning=%#v", reasoning)
	}
	if got := strings.Join(visible, ""); got != "preface Ready" {
		t.Fatalf("visible=%q", got)
	}
	for _, delta := range visible {
		if strings.Contains(delta, "\x02") {
			t.Fatalf("retract %#v", visible)
		}
	}
}

func TestVLLMPrefillHoldFlushWithoutATagIsTheAnswer(t *testing.T) {
	var visible []string
	var reasoning []string
	write, flush := divertPrefillThink(
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
	)
	write("use <third> in the answer")
	if len(visible) != 0 || len(reasoning) != 0 {
		t.Fatalf("published before flush visible=%#v reasoning=%#v", visible, reasoning)
	}
	flush()
	if strings.Join(visible, "") != "use <third> in the answer" || len(reasoning) != 0 {
		t.Fatalf("visible=%#v reasoning=%#v", visible, reasoning)
	}
	for _, delta := range visible {
		if strings.Contains(delta, "\x02") {
			t.Fatalf("retract %#v", visible)
		}
	}
}

func TestVLLMPrefillHoldReasoningChannelReleasesTheAnswer(t *testing.T) {
	var visible []string
	var reasoning []string
	filter := newOpenAIThinkTagStreamFilter(
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
	)
	filter.expectPrefillThink()
	filter.Write("The answer is ")
	if len(visible) != 0 {
		t.Fatalf("published while held %#v", visible)
	}
	filter.releasePrefillHold()
	filter.Write("sunny.")
	filter.Flush()
	if strings.Join(visible, "") != "The answer is sunny." || len(reasoning) != 0 {
		t.Fatalf("visible=%#v reasoning=%#v", visible, reasoning)
	}

	visible = nil
	reasoning = nil
	filter = newOpenAIThinkTagStreamFilter(
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
	)
	filter.expectPrefillThink()
	filter.Write("published ")
	filter.releasePrefillHold()
	filter.Write("</think> answer")
	filter.Flush()
	if strings.Join(reasoning, "") != "published" {
		t.Fatalf("reasoning=%#v", reasoning)
	}
	reset := applyRejectedRoundDeltas(t, visible)
	if strings.TrimSpace(reset) != "answer" {
		t.Fatalf("after reset=%q deltas=%#v", reset, visible)
	}
}

func TestVLLMPrefillHoldParseSSEParksWithoutPublishing(t *testing.T) {
	body := strings.Join([]string{
		sseContentDelta(vllmOrphanThinkScratch + " </thi"),
		sseContentDelta("nk> " + vllmOrphanThinkVisible),
		"data: [DONE]",
		"",
	}, "\n")
	var visible []string
	var reasoning []string
	resp, err := parseSSEStreamWithReasoningHold(strings.NewReader(body),
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
		true,
	)
	if err != nil {
		t.Fatal(err)
	}
	msg := resp.Choices[0].Message
	if msg.Content != vllmOrphanThinkVisible {
		t.Fatalf("content=%q", msg.Content)
	}
	if msg.ReasoningContent != vllmOrphanThinkScratch || !msg.ThinkParked {
		t.Fatalf("reasoning=%q parked=%v", msg.ReasoningContent, msg.ThinkParked)
	}
	assertNoPrefillLeak(t, visible)
	if !sawLoneWindowSync(visible) || strings.TrimSpace(visibleWithoutWindowSync(visible)) != vllmOrphanThinkVisible {
		t.Fatalf("visible=%#v", visible)
	}
	if strings.Join(reasoning, "") != vllmOrphanThinkScratch {
		t.Fatalf("callback reasoning=%#v", reasoning)
	}

	onlyVisible := []string{}
	only, err := parseSSEStreamWithReasoningHold(strings.NewReader(strings.Join([]string{
		sseContentDelta(vllmOrphanThinkOnly),
		"data: [DONE]",
		"",
	}, "\n")), func(delta string) { onlyVisible = append(onlyVisible, delta) }, func(string) {}, true)
	if err != nil {
		t.Fatal(err)
	}
	onlyMsg := only.Choices[0].Message
	if onlyMsg.Content != "" || onlyMsg.ReasoningContent != vllmOrphanThinkOnlyScratch || !onlyMsg.ThinkParked {
		t.Fatalf("think-only content=%q reasoning=%q parked=%v", onlyMsg.Content, onlyMsg.ReasoningContent, onlyMsg.ThinkParked)
	}
	assertNoPrefillLeak(t, onlyVisible)
	if visibleWithoutWindowSync(onlyVisible) != "" || !sawLoneWindowSync(onlyVisible) {
		t.Fatalf("think-only visible=%#v", onlyVisible)
	}
}

func TestVLLMPrefillHoldParseSSEReleasesOnReasoningChannel(t *testing.T) {
	body := strings.Join([]string{
		sseContentDelta("The answer is "),
		`data: {"choices":[{"delta":{"reasoning_content":"secret plan","content":"sunny."}}]}`,
		"data: [DONE]",
		"",
	}, "\n")
	var visible []string
	var reasoning []string
	resp, err := parseSSEStreamWithReasoningHold(strings.NewReader(body),
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
		true,
	)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(visible, "") != "The answer is sunny." {
		t.Fatalf("visible=%#v", visible)
	}
	if strings.Join(reasoning, "") != "secret plan" {
		t.Fatalf("reasoning=%#v", reasoning)
	}
	assertNoPrefillLeak(t, visible)
	msg := resp.Choices[0].Message
	if msg.Content != "The answer is sunny." || !strings.Contains(msg.ReasoningContent, "secret plan") || msg.ThinkParked {
		t.Fatalf("message content=%q reasoning=%q parked=%v", msg.Content, msg.ReasoningContent, msg.ThinkParked)
	}

	part := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":[{"type":"thinking","thinking":"plan"},{"type":"text","text":"Ready."}]}}]}`,
		"data: [DONE]",
		"",
	}, "\n")
	visible = nil
	reasoning = nil
	resp, err = parseSSEStreamWithReasoningHold(strings.NewReader(part),
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
		true,
	)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(visible, "") != "Ready." || strings.Join(reasoning, "") != "plan" {
		t.Fatalf("visible=%#v reasoning=%#v", visible, reasoning)
	}
	if resp.Choices[0].Message.Content != "Ready." {
		t.Fatalf("content=%q", resp.Choices[0].Message.Content)
	}
}

func TestVLLMPrefillHoldChainedFiltersDoNotRetract(t *testing.T) {
	var visible []string
	var reasoning []string
	note := func(delta string) { reasoning = append(reasoning, delta) }
	outerWrite, outerFlush := DivertInlineThinkTags(
		func(delta string) { visible = append(visible, delta) },
		note,
	)
	innerWrite, innerFlush := divertPrefillThink(outerWrite, note)
	innerWrite(vllmOrphanThinkScratch + " ")
	innerWrite("</think> " + vllmOrphanThinkVisible)
	innerFlush()
	outerFlush()
	if len(reasoning) != 1 || reasoning[0] != vllmOrphanThinkScratch {
		t.Fatalf("reasoning=%#v", reasoning)
	}
	assertNoPrefillLeak(t, visible)
	for _, delta := range visible {
		if strings.Contains(delta, "\x02") {
			t.Fatalf("outer saw the window sync %#v", visible)
		}
	}
	if strings.TrimSpace(strings.Join(visible, "")) != vllmOrphanThinkVisible {
		t.Fatalf("visible=%#v", visible)
	}
}

func TestVLLMPrefillHoldChainedFiltersKeepALaterClose(t *testing.T) {
	var visible []string
	var reasoning []string
	note := func(delta string) { reasoning = append(reasoning, delta) }
	outerWrite, outerFlush := DivertInlineThinkTags(
		func(delta string) { visible = append(visible, delta) },
		note,
	)
	innerWrite, innerFlush := divertPrefillThink(outerWrite, note)
	innerWrite(vllmOrphanThinkScratch + " ")
	innerWrite("</think> answer ")
	innerWrite("</think> tail")
	innerFlush()
	outerFlush()
	if len(reasoning) != 1 || reasoning[0] != vllmOrphanThinkScratch {
		t.Fatalf("reasoning=%#v", reasoning)
	}
	for _, delta := range visible {
		if strings.Contains(delta, "\x02") || strings.Contains(delta, "Need web") {
			t.Fatalf("visible=%#v", visible)
		}
	}
	if got := strings.Join(visible, ""); got != " answer </think> tail" {
		t.Fatalf("later close = %q", got)
	}
}

func TestVLLMPrefillHoldScansOnlyTheNewTail(t *testing.T) {
	if thinkMarkerOverlap != len("&lt;/think&gt;")-1 {
		t.Fatalf("overlap=%d", thinkMarkerOverlap)
	}
	var visible []string
	var reasoning []string
	write, flush := divertPrefillThink(
		func(delta string) { visible = append(visible, delta) },
		func(delta string) { reasoning = append(reasoning, delta) },
	)
	var prose strings.Builder
	for i := 0; i < 40; i++ {
		piece := "step looks at the catalog. "
		prose.WriteString(piece)
		write(piece)
		if len(visible) != 0 || len(reasoning) != 0 {
			t.Fatalf("published early visible=%#v reasoning=%#v", visible, reasoning)
		}
	}
	prose.WriteString("use <third> here")
	write("use <third> here")
	marker := "&lt;/think&gt;"
	for i := 0; i < len(marker)-1; i++ {
		write(marker[i : i+1])
		if len(visible) != 0 || len(reasoning) != 0 {
			t.Fatalf("published before the escaped closer visible=%#v reasoning=%#v", visible, reasoning)
		}
	}
	write(marker[len(marker)-1:])
	write(" Ready now")
	flush()
	if strings.Join(reasoning, "") != strings.TrimSpace(prose.String()) {
		t.Fatalf("reasoning=%q want %q", strings.Join(reasoning, ""), strings.TrimSpace(prose.String()))
	}
	assertNoPrefillLeak(t, visible)
	if !sawLoneWindowSync(visible) || visibleWithoutWindowSync(visible) != " Ready now" {
		t.Fatalf("visible=%#v", visible)
	}
}

func TestThinkFilterForwardsRejectMarkerOnlyAfterPublish(t *testing.T) {
	var visible []string
	write, _ := DivertInlineThinkTags(
		func(delta string) { visible = append(visible, delta) },
		func(string) {},
	)
	write("\x02 answer")
	if len(visible) != 1 || visible[0] != " answer" {
		t.Fatalf("unpublished window forwarded the marker %#v", visible)
	}

	visible = nil
	write, _ = DivertInlineThinkTags(
		func(delta string) { visible = append(visible, delta) },
		func(string) {},
	)
	write("published ")
	write("\x02 answer")
	reset := applyRejectedRoundDeltas(t, visible)
	if reset != " answer" {
		t.Fatalf("after reset=%q deltas=%#v", reset, visible)
	}
}
