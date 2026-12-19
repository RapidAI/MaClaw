package guiapp

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestReasoningStutterHaltsDotRun(t *testing.T) {
	var got strings.Builder
	f := newReasoningStutterFilter(func(delta string) { got.WriteString(delta) })
	stopped := 0
	f.stop = func() { stopped++ }
	for i := 0; i < 40; i++ {
		f.Write(".\n")
	}
	f.Flush()
	if !f.Halted() {
		t.Fatal("dot run was forwarded")
	}
	if stopped != 1 {
		t.Fatalf("stop calls = %d, want 1", stopped)
	}
	lines := strings.Count(got.String(), ".")
	if lines >= reasoningStutterHaltCount {
		t.Fatalf("emitted %d dots, halt is %d", lines, reasoningStutterHaltCount)
	}
	if lines < reasoningStutterHaltCount-1 {
		t.Fatalf("emitted %d dots, want the lines before the halt", lines)
	}
	if f.SuppressedRunes() == 0 {
		t.Fatal("suppressed nothing")
	}
}

func TestReasoningDisplayDropsHy3ToolMarkup(t *testing.T) {
	var got strings.Builder
	stream := newReasoningDisplayStream(func(delta string) { got.WriteString(delta) }, nil)
	stream.Write("直接搜索。\n")
	stream.Write("<tool_call:6124c78e>web_search<tool_sep:6124c78e>\n")
	stream.Write("<arg_key:6124c78e>query</arg_key:6124c78e>\n")
	stream.Write("<arg_value:6124c78e>北京 天气 今天 实时</arg_value:6124c78e>\n")
	stream.Write("</tool_call:6124c78e>\n")
	stream.Flush()
	if strings.Contains(got.String(), "tool_call") || strings.Contains(got.String(), "web_search") || strings.Contains(got.String(), "北京") {
		t.Fatalf("thinking panel leaked hy3 tool call: %q", got.String())
	}
	if !strings.Contains(got.String(), "直接搜索。") {
		t.Fatalf("prose dropped: %q", got.String())
	}
}

func TestReasoningDisplayDropsPartialHy3Marker(t *testing.T) {
	var got strings.Builder
	stream := newReasoningDisplayStream(func(delta string) { got.WriteString(delta) }, nil)
	stream.Write("直接搜索。\n<tool_cal")
	stream.Flush()
	if strings.Contains(got.String(), "tool_cal") || strings.Contains(got.String(), "<") {
		t.Fatalf("partial tag shown: %q", got.String())
	}
	if !strings.Contains(got.String(), "直接搜索。") {
		t.Fatalf("prose dropped: %q", got.String())
	}
}

func TestReasoningDisplayThinkCallbackStripsProtocolTokensAndToolBlocks(t *testing.T) {
	var got strings.Builder
	stream := newReasoningDisplayStream(func(delta string) { got.WriteString(delta) }, nil)
	think := stream.ThinkCallback()
	think("思<|place_holder_")
	think("mm_span_0442|>考<|FunctionCall")
	think("Begin|>{\"name\":\"x\"}<|FunctionCallEnd|>完成")
	stream.Flush()
	joined := strings.ReplaceAll(got.String(), "\x01", "")
	if joined != "思考完成" {
		t.Fatalf("inline think stream = %q, want %q", joined, "思考完成")
	}
	if stream.Halted() {
		t.Fatal("ordinary inline think halted")
	}
}

func TestReasoningDisplayThinkCallbackHaltsRepeatedProtocolTokens(t *testing.T) {
	var got strings.Builder
	stopped := 0
	stream := newReasoningDisplayStream(func(delta string) { got.WriteString(delta) }, func() { stopped++ })
	think := stream.ThinkCallback()
	// A partial token prefix buffered before the halt must not be flushed
	// downstream after the guard stops the stream.
	think("<")
	token := "<|place_holder_mm_span_0442|>"
	for i := 0; i < 60; i++ {
		think(token)
	}
	stream.Flush()
	if !stream.Halted() {
		t.Fatal("repeated protocol tokens inside inline think did not halt")
	}
	if stopped != 1 {
		t.Fatalf("stop calls = %d, want 1", stopped)
	}
	if got.Len() != 0 {
		t.Fatalf("hidden protocol tokens leaked into inline think panel: %q", got.String())
	}
}

func TestReasoningStutterKeepsRealThought(t *testing.T) {
	var got strings.Builder
	f := newReasoningStutterFilter(func(delta string) { got.WriteString(delta) })
	text := "The PDF on disk has the photos.\nDeliver that file.\n"
	f.Write(text)
	f.Flush()
	if f.Halted() {
		t.Fatal("ordinary reasoning halted")
	}
	if got.String() != text {
		t.Fatalf("got %q", got.String())
	}
}

func TestRecoverReasoningStutterKeepsParsedToolCall(t *testing.T) {
	resp := &llm.Response{Choices: []llm.Choice{{
		Message: llm.Message{ToolCalls: []llm.ToolCall{{ID: "call-1"}}},
	}}}
	got, ok := recoverReasoningStutter(resp, nil, true)
	if !ok || len(got.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("tool call dropped: ok=%v resp=%v", ok, got)
	}
	if _, ok := recoverReasoningStutter(nil, context.Canceled, true); ok {
		t.Fatal("caller cancel was turned into an empty stop")
	}
	empty, ok := recoverReasoningStutter(nil, nil, true)
	if !ok || empty == nil || len(empty.Choices) != 1 {
		t.Fatal("halted stream without a tool call did not become an empty stop")
	}
}

func TestResponsesReasoningStutterOutcome(t *testing.T) {
	withTool := &llm.Response{Choices: []llm.Choice{{
		Message: llm.Message{
			Content:          ".\n",
			ReasoningContent: ".\n",
			ToolCalls:        []llm.ToolCall{{ID: "call-1"}},
		},
	}}}
	got, ok := responsesReasoningStutterOutcome(withTool, nil, true)
	if !ok || len(got.Choices[0].Message.ToolCalls) != 1 || got.Choices[0].Message.ToolCalls[0].ID != "call-1" {
		t.Fatalf("tool call dropped: ok=%v resp=%v", ok, got)
	}
	chant := &llm.Response{Choices: []llm.Choice{{
		Message:      llm.Message{Content: ".\n.\n", ReasoningContent: ".\n.\n"},
		FinishReason: "stop",
	}}}
	got, ok = responsesReasoningStutterOutcome(chant, nil, true)
	if !ok || got == nil || len(got.Choices) != 1 {
		t.Fatal("halted responses stream without a tool call did not become an empty stop")
	}
	if got.Choices[0].Message.Content != "" || got.Choices[0].Message.ReasoningContent != "" {
		t.Fatalf("chant kept as the answer: %#v", got.Choices[0].Message)
	}
	if _, ok := responsesReasoningStutterOutcome(chant, context.Canceled, true); ok {
		t.Fatal("caller cancel was turned into an empty stop")
	}
	if _, ok := responsesReasoningStutterOutcome(chant, nil, false); ok {
		t.Fatal("a live responses stream was turned into an empty stop")
	}
}

func TestReasoningStutterKeepsRepeatedWords(t *testing.T) {
	var got strings.Builder
	f := newReasoningStutterFilter(func(delta string) { got.WriteString(delta) })
	var text strings.Builder
	for i := 0; i < 20; i++ {
		text.WriteString("OK\n")
	}
	f.Write(text.String())
	f.Flush()
	if f.Halted() {
		t.Fatal("repeated short words halted the reasoning stream")
	}
	if got.String() != text.String() {
		t.Fatalf("got %q", got.String())
	}
}

func TestReasoningStutterHaltsRotatingShortChant(t *testing.T) {
	var got strings.Builder
	f := newReasoningStutterFilter(func(delta string) { got.WriteString(delta) })
	stopped := 0
	f.stop = func() { stopped++ }
	cycle := []string{"Go.", "Final.", "OK.", "Writing.", "Done.", "Output.", "Alright.", "Let me write."}
	for i := 0; i < 80; i++ {
		f.Write(cycle[i%len(cycle)] + "\n\n")
	}
	f.Flush()
	if !f.Halted() || stopped != 1 {
		t.Fatalf("halted=%v stop=%d", f.Halted(), stopped)
	}
	if strings.Count(got.String(), "Let me write.") >= 8 {
		t.Fatalf("chant kept streaming: %d copies", strings.Count(got.String(), "Let me write."))
	}
}

func TestReasoningStutterChantSurvivesInterleavedDots(t *testing.T) {
	var got strings.Builder
	f := newReasoningStutterFilter(func(delta string) { got.WriteString(delta) })
	cycle := []string{"Go.", "Final.", "OK.", "Writing.", "Done.", "Output.", "Alright.", "Let me write."}
	for i := 0; i < 80; i++ {
		f.Write(cycle[i%len(cycle)] + "\n.\n")
	}
	f.Flush()
	if !f.Halted() {
		t.Fatal("dots between chant lines cleared the window")
	}
	if strings.Count(got.String(), "Let me write.") >= 8 {
		t.Fatalf("chant kept streaming: %d copies", strings.Count(got.String(), "Let me write."))
	}
}

func TestReasoningStutterHaltsChantBrokenByLongerLines(t *testing.T) {
	var got strings.Builder
	f := newReasoningStutterFilter(func(delta string) { got.WriteString(delta) })
	cycle := []string{"Go.", "Final.", "OK.", "Writing.", "Done.", "Output.", "Alright.", "Let me write."}
	var text strings.Builder
	for i := 0; i < 80; i++ {
		if i > 0 && i%5 == 0 {
			text.WriteString("Hmm, I'm stuck in a loop. Let me just write the reply.\n")
		}
		text.WriteString(cycle[i%len(cycle)] + "\n")
	}
	f.Write(text.String())
	f.Flush()
	if !f.Halted() {
		t.Fatal("longer lines between the same short words kept the chant going")
	}
	if strings.Count(got.String(), "Let me write.") >= 8 {
		t.Fatalf("chant kept streaming: %d copies", strings.Count(got.String(), "Let me write."))
	}
}

func TestReasoningStutterKeepsDistinctShortThoughts(t *testing.T) {
	var got strings.Builder
	f := newReasoningStutterFilter(func(delta string) { got.WriteString(delta) })
	var text strings.Builder
	for i := 0; i < reasoningChantWindow; i++ {
		text.WriteString(strings.Repeat(string(rune('a'+i%26)), 3) + " step " + strings.Repeat("x", i%9) + "\n")
	}
	f.Write(text.String())
	f.Flush()
	if f.Halted() {
		t.Fatal("different short thoughts halted")
	}
	if got.String() != text.String() {
		t.Fatalf("got %q", got.String())
	}
}

func TestReasoningStutterLongLineResetsChant(t *testing.T) {
	var got strings.Builder
	f := newReasoningStutterFilter(func(delta string) { got.WriteString(delta) })
	var text strings.Builder
	for i := 0; i < 20; i++ {
		text.WriteString("check backup " + strings.Repeat("n", i+1) + "\n")
	}
	text.WriteString("The user asked to delete redundant database backups and keep the newest binary backup.\n")
	for i := 0; i < 20; i++ {
		text.WriteString("read stat " + strings.Repeat("m", i+1) + "\n")
	}
	f.Write(text.String())
	f.Flush()
	if f.Halted() {
		t.Fatal("a real sentence between short lines still halted")
	}
	if got.String() != text.String() {
		t.Fatalf("got %q", got.String())
	}
}

func TestReasoningStutterBlankLinesDoNotResetDotRun(t *testing.T) {
	var got strings.Builder
	f := newReasoningStutterFilter(func(delta string) { got.WriteString(delta) })
	for i := 0; i < 20; i++ {
		f.Write(".\n\n")
	}
	if !f.Halted() {
		t.Fatal("dots separated by blank lines were treated as fresh thoughts")
	}
}
