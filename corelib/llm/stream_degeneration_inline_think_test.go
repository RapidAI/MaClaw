package llm

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestParseSSEStreamTrimsInlineThinkDegenerationTail(t *testing.T) {
	unit := "思考片段。"
	cases := []struct {
		name string
		body func() string
	}{
		{
			name: "unclosed",
			body: func() string {
				var b strings.Builder
				b.WriteString(openAISSEContentDelta("<think>"))
				for i := 0; i < 160; i++ {
					b.WriteString(openAISSEContentDelta(unit))
				}
				b.WriteString(openAISSEContentDelta("后文"))
				return b.String()
			},
		},
		{
			name: "closed blocks",
			body: func() string {
				var b strings.Builder
				block := "<think>" + unit + "</think>"
				for i := 0; i < 160; i++ {
					b.WriteString(openAISSEContentDelta(block))
				}
				b.WriteString(openAISSEContentDelta("后文"))
				return b.String()
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := tc.body() +
				"data: {\"id\":\"dp-1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: [DONE]\n\n"
			resp, err := parseSSEStreamWithReasoning(bytes.NewReader([]byte(body)), nil, nil)
			if err != nil {
				t.Fatalf("parseSSEStreamWithReasoning: %v", err)
			}
			if resp == nil || len(resp.Choices) != 1 {
				t.Fatalf("unexpected response: %#v", resp)
			}
			msg := resp.Choices[0].Message
			if got := msg.Content; got != "" {
				t.Fatalf("content after halted inline think = %q, want empty", got)
			}
			if got := strings.TrimSpace(msg.ReasoningContent); got != unit {
				t.Fatalf("final reasoning = %q, want one trimmed period %q", msg.ReasoningContent, unit)
			}
		})
	}
}

func TestParseSSEStreamKeepsLegitInlineThinkReasoningWhenContentHalts(t *testing.T) {
	reasoning := "正常思考内容。要点。要点。"
	unit := "循环片段。"
	var body strings.Builder
	body.WriteString(openAISSEContentDelta("<think>" + reasoning + "</think>"))
	for i := 0; i < 160; i++ {
		body.WriteString(openAISSEContentDelta(unit))
	}
	body.WriteString("data: {\"id\":\"dp-1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	body.WriteString("data: [DONE]\n\n")

	resp, err := parseSSEStreamWithReasoning(bytes.NewReader([]byte(body.String())), nil, nil)
	if err != nil {
		t.Fatalf("parseSSEStreamWithReasoning: %v", err)
	}
	msg := resp.Choices[0].Message
	if got := strings.TrimSpace(msg.ReasoningContent); got != reasoning {
		t.Fatalf("legitimate inline reasoning = %q, want untouched %q", msg.ReasoningContent, reasoning)
	}
}

func TestParseSSEStreamTrimsInlineThinkWhenReasoningGuardHaltsFirst(t *testing.T) {
	unit := "反复思考。"
	var body strings.Builder
	// Varying visible counters between inline think blocks keep the raw
	// content stream non-periodic so the inline-think reasoning lane guard
	// halts first, and the final assembled reasoning must still be trimmed.
	for i := 0; i < 160; i++ {
		body.WriteString(openAISSEContentDelta(fmt.Sprintf("%d<think>%s</think>", i, unit)))
	}
	body.WriteString(openAISSEContentDelta("后文"))
	body.WriteString("data: {\"id\":\"dp-1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	body.WriteString("data: [DONE]\n\n")

	resp, err := parseSSEStreamWithReasoning(bytes.NewReader([]byte(body.String())), nil, nil)
	if err != nil {
		t.Fatalf("parseSSEStreamWithReasoning: %v", err)
	}
	msg := resp.Choices[0].Message
	if got := strings.TrimSpace(msg.ReasoningContent); got != unit {
		t.Fatalf("final reasoning = %q, want one trimmed period %q", msg.ReasoningContent, unit)
	}
}
