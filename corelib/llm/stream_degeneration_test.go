package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func openAISSEContentDelta(content string) string {
	payload, _ := json.Marshal(map[string]any{
		"id": "dp-1",
		"choices": []map[string]any{{
			"delta": map[string]any{"content": content},
		}},
	})
	return "data: " + string(payload) + "\n\n"
}

func TestStreamDegenerationGuardSingleDeltaFencedBlock(t *testing.T) {
	guard := newStreamDegenerationGuard()
	block := "```go\n" + strings.Repeat("    return nil\n", 100) + "```"
	if guard.Observe(block) {
		t.Fatal("a complete fenced code block in one delta must not halt")
	}
	if guard.Observe("done") {
		t.Fatal("prose after the fenced block must not halt")
	}
}

func TestStreamDegenerationGuardDetectsAfterClosingFenceInSameDelta(t *testing.T) {
	token := "<|place_holder_mm_span_0442|>"
	guard := newStreamDegenerationGuard()
	if guard.Observe("```go\n") {
		t.Fatal("opening fence halted")
	}
	if guard.Observe("code line\n") {
		t.Fatal("code line halted")
	}
	if !guard.Observe("```" + strings.Repeat(token, 30)) {
		t.Fatal("periodic token after a closing fence in the same delta was not halted")
	}
	if guard.PeriodRunes() != len([]rune(token)) {
		t.Fatalf("period = %d, want %d", guard.PeriodRunes(), len([]rune(token)))
	}
}

func TestStreamDegenerationGuardHaltsPeriodicToken(t *testing.T) {
	token := "<|place_holder_mm_span_0442|>"
	period := len([]rune(token))
	guard := newStreamDegenerationGuard()
	haltedAt := -1
	for i := 0; i < 200; i++ {
		if guard.Observe(token) {
			haltedAt = i
			break
		}
	}
	if haltedAt < 0 {
		t.Fatal("periodic protocol token repetition was not halted")
	}
	if guard.PeriodRunes() != period {
		t.Fatalf("period = %d, want %d", guard.PeriodRunes(), period)
	}
	var b strings.Builder
	b.WriteString("前文" + strings.Repeat(token, haltedAt+1))
	if trim := trimStreamDegenerationSuffix(&b, guard.PeriodRunes()); trim != haltedAt*period {
		t.Fatalf("trim = %d, want %d", trim, haltedAt*period)
	}
	if got, want := b.String(), "前文"+token; got != want {
		t.Fatalf("trimmed buffer = %q, want %q", got, want)
	}
}

func TestTrimStreamDegenerationSuffixHandlesLargeBuffer(t *testing.T) {
	var b strings.Builder
	b.WriteString("x" + strings.Repeat("ab", 5000))
	if trim := trimStreamDegenerationSuffix(&b, 2); trim != 9998 {
		t.Fatalf("trim = %d, want 9998", trim)
	}
	if got := b.String(); got != "xab" {
		t.Fatalf("trimmed buffer = %q, want xab", got)
	}
}

func TestStreamDegenerationGuardDetectsAfterTailCompaction(t *testing.T) {
	guard := newStreamDegenerationGuard()
	for i := 0; i < 1500; i++ {
		if guard.Observe(fmt.Sprintf("L%04d 内容%d\n", i, i)) {
			t.Fatalf("varied prose halted at line %d", i)
		}
	}
	token := "<|place_holder_mm_span_0442|>"
	halted := false
	for i := 0; i < 100; i++ {
		if guard.Observe(token) {
			halted = true
			break
		}
	}
	if !halted {
		t.Fatal("periodic token after tail compaction was not halted")
	}
	if guard.PeriodRunes() != len([]rune(token)) {
		t.Fatalf("period = %d, want %d", guard.PeriodRunes(), len([]rune(token)))
	}
}

func TestParseSSEStreamTrimsHugeSingleDeltaDegeneration(t *testing.T) {
	var body strings.Builder
	body.WriteString(openAISSEContentDelta(strings.Repeat("ab", 1200)))
	body.WriteString("data: {\"id\":\"dp-1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	body.WriteString("data: [DONE]\n\n")
	resp, err := parseSSEStreamWithReasoning(bytes.NewReader([]byte(body.String())), nil, nil)
	if err != nil {
		t.Fatalf("parseSSEStreamWithReasoning: %v", err)
	}
	if got := resp.Choices[0].Message.Content; got != "ab" {
		t.Fatalf("final content = %q, want ab", got)
	}
}

func TestStreamDegenerationGuardKeepsProseAndCodeBlocks(t *testing.T) {
	guard := newStreamDegenerationGuard()
	for i := 0; i < 80; i++ {
		if guard.Observe(fmt.Sprintf("%d 这是一个正常的段落，内容各不相同。介绍文件、目录和测试结果。\n", i)) {
			t.Fatalf("ordinary prose halted at chunk %d", i)
		}
	}
	code := newStreamDegenerationGuard()
	if code.Observe("```go\n") {
		t.Fatal("opening fence halted")
	}
	for i := 0; i < 200; i++ {
		if code.Observe("    return nil\n") {
			t.Fatalf("repeated code block line halted at %d", i)
		}
	}
	if code.Observe("```\n") {
		t.Fatal("closing fence halted")
	}
}

func TestStreamDegenerationGuardIgnoresHomogeneousRuns(t *testing.T) {
	guard := newStreamDegenerationGuard()
	for i := 0; i < 20; i++ {
		if guard.Observe(strings.Repeat("c", 4096)) {
			t.Fatalf("homogeneous run of one character halted at chunk %d", i)
		}
	}
}

func TestStreamDegenerationGuardDetectsShortPeriodUnit(t *testing.T) {
	guard := newStreamDegenerationGuard()
	halted := false
	for i := 0; i < 600 && !halted; i++ {
		halted = guard.Observe("ab")
	}
	if !halted {
		t.Fatal("repeated two-rune unit was not halted")
	}
	if guard.PeriodRunes() != 2 {
		t.Fatalf("period = %d, want 2", guard.PeriodRunes())
	}
}

func TestStreamDegenerationGuardTracksFenceSplitAcrossDeltas(t *testing.T) {
	guard := newStreamDegenerationGuard()
	parts := []string{"``", "`go\n"}
	for i := 0; i < 80; i++ {
		parts = append(parts, "    return nil\n")
	}
	parts = append(parts, "`", "``\n")
	for i, part := range parts {
		if guard.Observe(part) {
			t.Fatalf("split code fence mis-tracked; halted at part %d", i)
		}
	}
}

func TestParseSSEStreamHaltsDegenerateReasoning(t *testing.T) {
	unit := "思考片段。"
	var body strings.Builder
	for i := 0; i < 150; i++ {
		body.WriteString("data: {\"id\":\"dp-1\",\"choices\":[{\"delta\":{\"reasoning_content\":\"" + unit + "\"}}]}\n\n")
	}
	body.WriteString(openAISSEContentDelta("后文"))
	body.WriteString("data: {\"id\":\"dp-1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	body.WriteString("data: [DONE]\n\n")
	var streamed, reasoning strings.Builder
	resp, err := parseSSEStreamWithReasoning(bytes.NewReader([]byte(body.String())), func(delta string) {
		streamed.WriteString(delta)
	}, func(delta string) {
		reasoning.WriteString(delta)
	})
	if err != nil {
		t.Fatalf("parseSSEStreamWithReasoning: %v", err)
	}
	if got := resp.Choices[0].Message.ReasoningContent; got != unit {
		t.Fatalf("final reasoning = %q, want %q", got, unit)
	}
	if got := resp.Choices[0].Message.Content; got != "" {
		t.Fatalf("content after halted reasoning = %q, want empty", got)
	}
	if got := streamed.String(); got != "" {
		t.Fatalf("visible stream = %q, want empty", got)
	}
	if got := resp.Choices[0].FinishReason; got != "stop" {
		t.Fatalf("finish reason = %q, want stop", got)
	}
	if reasoningRunes := len([]rune(reasoning.String())); reasoningRunes == 0 || reasoningRunes >= 150*len([]rune(unit)) {
		t.Fatalf("reasoning stream runes = %d, want a bounded prefix", reasoningRunes)
	}
}

func TestParseSSEStreamStripsProtocolTokensAndHaltsDegeneration(t *testing.T) {
	token := "<|place_holder_mm_span_0442|>"
	var body strings.Builder
	body.WriteString(openAISSEContentDelta("前文"))
	for i := 0; i < 160; i++ {
		body.WriteString(openAISSEContentDelta(token))
	}
	body.WriteString(openAISSEContentDelta("后文"))
	body.WriteString("data: {\"id\":\"dp-1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	body.WriteString("data: [DONE]\n\n")
	var streamed strings.Builder
	resp, err := parseSSEStreamWithReasoning(bytes.NewReader([]byte(body.String())), func(delta string) {
		streamed.WriteString(delta)
	}, nil)
	if err != nil {
		t.Fatalf("parseSSEStreamWithReasoning: %v", err)
	}
	if strings.Contains(streamed.String(), "<|") || strings.Contains(streamed.String(), "place_holder") {
		t.Fatalf("protocol token leaked to visible stream: %q", streamed.String())
	}
	if got := resp.Choices[0].Message.Content; got != "前文" {
		t.Fatalf("final content = %q, want 前文", got)
	}
	if got := resp.Choices[0].FinishReason; got != "stop" {
		t.Fatalf("finish reason = %q, want stop", got)
	}
}

func TestParseSSEStreamStripsSplitProtocolTokenFromProse(t *testing.T) {
	var body strings.Builder
	body.WriteString(openAISSEContentDelta("答复：<｜begin"))
	body.WriteString(openAISSEContentDelta("▁of▁sentence｜>正文<|place_holder_"))
	body.WriteString(openAISSEContentDelta("mm_span_0442|>结束"))
	body.WriteString("data: {\"id\":\"dp-1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	body.WriteString("data: [DONE]\n\n")
	var streamed strings.Builder
	resp, err := parseSSEStreamWithReasoning(bytes.NewReader([]byte(body.String())), func(delta string) {
		streamed.WriteString(delta)
	}, nil)
	if err != nil {
		t.Fatalf("parseSSEStreamWithReasoning: %v", err)
	}
	want := "答复：正文结束"
	if got := streamed.String(); got != want {
		t.Fatalf("visible stream = %q, want %q", got, want)
	}
	if got := resp.Choices[0].Message.Content; got != want {
		t.Fatalf("final content = %q, want %q", got, want)
	}
}

func TestParseAnthropicSSEStreamStripsProtocolTokensAndHaltsDegeneration(t *testing.T) {
	token := "<|place_holder_mm_span_0442|>"
	var body strings.Builder
	body.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"思考<|place_holder_mm_span_0442|>结束\"}}\n\n")
	body.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"前文\"}}\n\n")
	for i := 0; i < 160; i++ {
		body.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"" + token + "\"}}\n\n")
	}
	body.WriteString("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"后文\"}}\n\n")
	body.WriteString("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":10}}\n\n")
	body.WriteString("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	var streamed, reasoning strings.Builder
	resp, err := parseAnthropicSSEStreamWithReasoning(bytes.NewReader([]byte(body.String())), func(delta string) {
		streamed.WriteString(delta)
	}, func(delta string) {
		reasoning.WriteString(delta)
	})
	if err != nil {
		t.Fatalf("parseAnthropicSSEStreamWithReasoning: %v", err)
	}
	if strings.Contains(streamed.String(), "<|") || strings.Contains(streamed.String(), "place_holder") {
		t.Fatalf("protocol token leaked to visible stream: %q", streamed.String())
	}
	if strings.Contains(reasoning.String(), "<|") || strings.Contains(reasoning.String(), "place_holder") {
		t.Fatalf("protocol token leaked to reasoning stream: %q", reasoning.String())
	}
	if got := reasoning.String(); got != "思考结束" {
		t.Fatalf("reasoning stream = %q, want 思考结束", got)
	}
	if got := resp.Choices[0].Message.Content; got != "前文" {
		t.Fatalf("final content = %q, want 前文", got)
	}
	if got := resp.Choices[0].Message.ReasoningContent; got != "思考结束" {
		t.Fatalf("final reasoning = %q, want 思考结束", got)
	}
	if got := resp.Choices[0].FinishReason; got != "stop" {
		t.Fatalf("finish reason = %q, want stop", got)
	}
}
