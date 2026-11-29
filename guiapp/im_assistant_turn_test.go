package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestBuildAgentLoopAssistantTurn_KeepsReasoningWithMidTextRolePrefix(t *testing.T) {
	reasoning := "先分析请求。\nBrowser: 需要打开目标页面\nTool: 再执行 bash 命令"
	h := &IMMessageHandler{}
	turn := h.buildAgentLoopAssistantTurn(&LoopContext{}, llm.Choice{
		Message: llm.Message{
			Role:             "assistant",
			Content:          "done",
			ReasoningContent: reasoning,
		},
		FinishReason: "stop",
	})
	if turn.Reasoning != reasoning {
		t.Fatalf("reasoning was truncated by role-prefix stripping: got %q, want %q", turn.Reasoning, reasoning)
	}
	if got := turn.HistoryEntry.ReasoningContent; got != reasoning {
		t.Fatalf("history reasoning = %q, want %q", got, reasoning)
	}
	if got := turn.Message["reasoning_content"]; got != reasoning {
		t.Fatalf("message reasoning_content = %q, want %q", got, reasoning)
	}
}

func TestBuildAgentLoopAssistantTurn_ToolCallKeepsReasoningOutOfContent(t *testing.T) {
	h := &IMMessageHandler{}
	turn := h.buildAgentLoopAssistantTurn(&LoopContext{}, llm.Choice{
		Message: llm.Message{
			Role:             "assistant",
			Content:          "",
			ReasoningContent: "直接搜索。",
			ToolCalls: []llm.ToolCall{{
				ID:       "call-1",
				Type:     "function",
				Function: llm.ToolCallFunction{Name: "web_search", Arguments: `{"query":"北京天气"}`},
			}},
		},
		FinishReason: "tool_calls",
	})
	if turn.Content != "" {
		t.Fatalf("content = %q, want empty", turn.Content)
	}
	if turn.Reasoning != "直接搜索。" {
		t.Fatalf("reasoning = %q", turn.Reasoning)
	}
	if turn.HistoryEntry.Content != "" {
		t.Fatalf("history content = %q, want empty", turn.HistoryEntry.Content)
	}
}

func TestBuildAgentLoopAssistantTurn_DuplicateReasoningStaysOutOfToolCallContent(t *testing.T) {
	h := &IMMessageHandler{}
	thought := "Shell and webfetch are not allowed."
	turn := h.buildAgentLoopAssistantTurn(&LoopContext{}, llm.Choice{
		Message: llm.Message{
			Role:             "assistant",
			Content:          thought,
			ReasoningContent: thought,
			ToolCalls: []llm.ToolCall{{
				ID:       "call-1",
				Type:     "function",
				Function: llm.ToolCallFunction{Name: "websearch", Arguments: `{"query":"北京天气"}`},
			}},
		},
		FinishReason: "tool_calls",
	})
	if turn.Content != "" || turn.HistoryEntry.Content != "" {
		t.Fatalf("duplicate thought leaked into content %q history %q", turn.Content, turn.HistoryEntry.Content)
	}
	if turn.Reasoning != thought {
		t.Fatalf("reasoning = %q", turn.Reasoning)
	}
}

func TestBuildAgentLoopAssistantTurn_EmptyContentUsesReasoningWhenNoToolCall(t *testing.T) {
	h := &IMMessageHandler{}
	turn := h.buildAgentLoopAssistantTurn(&LoopContext{}, llm.Choice{
		Message: llm.Message{
			Role:             "assistant",
			Content:          "",
			ReasoningContent: "答案在思考里。",
		},
		FinishReason: "stop",
	})
	if turn.Content != "答案在思考里。" {
		t.Fatalf("content = %q", turn.Content)
	}
}

func TestBuildAgentLoopAssistantTurn_ThinkOnlyStaysOutOfContent(t *testing.T) {
	h := &IMMessageHandler{}
	scratch := "The user wants a C++ game."
	turn := h.buildAgentLoopAssistantTurn(&LoopContext{}, llm.Choice{
		Message: llm.Message{
			Role:    "assistant",
			Content: "<think>" + scratch + "</think>",
		},
		FinishReason: "stop",
	})
	if turn.Content != "" || turn.HistoryEntry.Content != "" {
		t.Fatalf("scratchpad leaked into content %q history %q", turn.Content, turn.HistoryEntry.Content)
	}
	if turn.Reasoning != scratch || turn.HistoryEntry.ReasoningContent != scratch {
		t.Fatalf("reasoning = %q", turn.Reasoning)
	}
	if got := turn.Message["content"]; got != "" {
		t.Fatalf("message content = %q", got)
	}
}

func TestBuildAgentLoopAssistantTurn_ParkedScratchStaysOutOfContent(t *testing.T) {
	h := &IMMessageHandler{}
	scratch := "The user wants a C++ game."
	turn := h.buildAgentLoopAssistantTurn(&LoopContext{}, llm.Choice{
		Message: llm.Message{
			Role:             "assistant",
			Content:          "",
			ReasoningContent: scratch,
			ThinkParked:      true,
		},
		FinishReason: "stop",
	})
	if turn.Content != "" || turn.HistoryEntry.Content != "" {
		t.Fatalf("parked scratchpad leaked into content %q history %q", turn.Content, turn.HistoryEntry.Content)
	}
	if turn.Reasoning != scratch {
		t.Fatalf("reasoning = %q", turn.Reasoning)
	}
}

func TestBuildAgentLoopAssistantTurn_ThinkOnlyKeepsChannelAnswer(t *testing.T) {
	h := &IMMessageHandler{}
	scratch := "The user wants a C++ game."
	turn := h.buildAgentLoopAssistantTurn(&LoopContext{}, llm.Choice{
		Message: llm.Message{
			Role:             "assistant",
			Content:          "<think>" + scratch + "</think>",
			ReasoningContent: "已完成。",
		},
		FinishReason: "stop",
	})
	if turn.Content != "已完成。" {
		t.Fatalf("content = %q", turn.Content)
	}
	if !strings.Contains(turn.Reasoning, "已完成。") || !strings.Contains(turn.Reasoning, scratch) {
		t.Fatalf("reasoning = %q", turn.Reasoning)
	}
}

func TestBuildAgentLoopAssistantTurn_StripsLeadingReasoningRolePrefix(t *testing.T) {
	h := &IMMessageHandler{}
	turn := h.buildAgentLoopAssistantTurn(&LoopContext{}, llm.Choice{
		Message: llm.Message{
			Role:             "assistant",
			Content:          "done",
			ReasoningContent: "Tool: 开头的角色前缀应剥离",
		},
		FinishReason: "stop",
	})
	if want := "开头的角色前缀应剥离"; turn.Reasoning != want {
		t.Fatalf("reasoning = %q, want %q", turn.Reasoning, want)
	}
}
