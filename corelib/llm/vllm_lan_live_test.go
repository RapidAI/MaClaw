package llm

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// Live compatibility against the LAN vLLM at 192.168.1.202:8100.
// Skipped unless MACLAW_VLLM_COMPAT=1. Not part of the default suite.
func TestLiveLANVLLMCompat(t *testing.T) {
	if os.Getenv("MACLAW_VLLM_COMPAT") == "" {
		t.Skip("set MACLAW_VLLM_COMPAT=1 to probe the LAN vLLM")
	}
	base := corelib.MaclawLLMConfig{
		URL:          "http://192.168.1.202:8100/v1",
		Key:          "test",
		Model:        "looped-qwen4-35b-uncensored",
		ProviderName: "qwen4",
		Protocol:     "openai",
	}
	// The host is a LAN address, not a fixture. An unreachable one is a
	// skip, not a failure: the suite has to stay green off the LAN, and
	// only a reachable host can say anything about compatibility.
	probe, probeErr := (&http.Client{Timeout: 5 * time.Second}).Get(base.URL + "/models")
	if probeErr != nil {
		t.Skipf("LAN vLLM unreachable at %s: %v", base.URL, probeErr)
	}
	_ = probe.Body.Close()
	client := &http.Client{Timeout: 90 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	say := func(mode string, messages []interface{}, tools []map[string]interface{}, format map[string]interface{}) {
		t.Helper()
		cfg := base
		cfg.ThinkingMode = mode
		cfg.MaxOutputTokens = 180
		opts := OpenAIChatRequestOptions{Tools: tools, ResponseFormat: format}
		_, raw, err := BuildOpenAIChatRequestData(cfg, messages, opts)
		t.Logf("REQ mode=%q err=%v body=%s", mode, err, truncateLiveBody(string(raw), 700))
		resp, err := DoOpenAIRequestWithOptions(ctx, cfg, messages, tools, client, opts)
		if err != nil {
			t.Errorf("mode=%q request: %v", mode, err)
			return
		}
		if resp == nil || len(resp.Choices) == 0 {
			t.Errorf("mode=%q empty choices", mode)
			return
		}
		msg := resp.Choices[0].Message
		t.Logf("RESP mode=%q finish=%s content=%q reasoning=%q tools=%d",
			mode, resp.Choices[0].FinishReason, truncateLiveBody(msg.Content, 400), truncateLiveBody(msg.ReasoningContent, 200), len(msg.ToolCalls))
		for i, call := range msg.ToolCalls {
			t.Logf("  tool[%d] name=%s args=%s", i, call.Function.Name, truncateLiveBody(call.Function.Arguments, 200))
		}
	}

	user := []interface{}{map[string]interface{}{"role": "user", "content": "Say hi in one word."}}
	say("", user, nil, nil)
	say("disabled", user, nil, nil)
	say("enabled", user, nil, nil)

	sys := []interface{}{
		map[string]interface{}{"role": "system", "content": "You answer with exactly one word."},
		map[string]interface{}{"role": "user", "content": "Say hi."},
	}
	say("disabled", sys, nil, nil)

	var streamed, reasoned strings.Builder
	cfg := base
	cfg.ThinkingMode = ""
	cfg.MaxOutputTokens = 180
	sresp, err := DoOpenAIRequestStreamWithReasoning(ctx, cfg, user, nil, client, func(tok string) {
		streamed.WriteString(tok)
	}, func(tok string) {
		reasoned.WriteString(tok)
	})
	if err != nil {
		t.Errorf("stream auto: %v", err)
	} else if sresp != nil && len(sresp.Choices) > 0 {
		msg := sresp.Choices[0].Message
		t.Logf("STREAM auto finish=%s content=%q reasoningField=%q tokens=%q reasonTokens=%q",
			sresp.Choices[0].FinishReason, truncateLiveBody(msg.Content, 400), truncateLiveBody(msg.ReasoningContent, 200),
			truncateLiveBody(streamed.String(), 400), truncateLiveBody(reasoned.String(), 200))
	}

	streamed.Reset()
	reasoned.Reset()
	cfg.ThinkingMode = "disabled"
	sresp, err = DoOpenAIRequestStreamWithReasoning(ctx, cfg, user, nil, client, func(tok string) {
		streamed.WriteString(tok)
	}, func(tok string) {
		reasoned.WriteString(tok)
	})
	if err != nil {
		t.Errorf("stream disabled: %v", err)
	} else if sresp != nil && len(sresp.Choices) > 0 {
		msg := sresp.Choices[0].Message
		t.Logf("STREAM off finish=%s content=%q tokens=%q",
			sresp.Choices[0].FinishReason, truncateLiveBody(msg.Content, 200), truncateLiveBody(streamed.String(), 200))
	}

	tools := []map[string]interface{}{{
		"type": "function",
		"function": map[string]interface{}{
			"name":        "get_weather",
			"description": "Get the weather for a city",
			"parameters": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"city": map[string]interface{}{"type": "string"},
				},
				"required": []string{"city"},
			},
		},
	}}
	toolMsgs := []interface{}{map[string]interface{}{
		"role": "user", "content": "What is the weather in Beijing? You must call get_weather.",
	}}
	say("disabled", toolMsgs, tools, nil)

	// Follow a tool result if the model called.
	cfg.ThinkingMode = "disabled"
	cfg.MaxOutputTokens = 180
	first, err := DoOpenAIRequest(ctx, cfg, toolMsgs, tools, client)
	if err != nil {
		t.Errorf("tool turn1: %v", err)
	} else if first != nil && len(first.Choices) > 0 && len(first.Choices[0].Message.ToolCalls) > 0 {
		call := first.Choices[0].Message.ToolCalls[0]
		follow := append(toolMsgs,
			map[string]interface{}{
				"role":       "assistant",
				"content":    first.Choices[0].Message.Content,
				"tool_calls": first.Choices[0].Message.ToolCalls,
			},
			map[string]interface{}{
				"role":         "tool",
				"tool_call_id": call.ID,
				"content":      `{"city":"Beijing","weather":"sunny","temp_c":12}`,
			},
		)
		second, err := DoOpenAIRequest(ctx, cfg, follow, tools, client)
		if err != nil {
			t.Errorf("tool turn2: %v", err)
		} else if second != nil && len(second.Choices) > 0 {
			t.Logf("TOOL follow content=%q", truncateLiveBody(second.Choices[0].Message.Content, 300))
		}
	} else {
		t.Logf("tool turn1 made no call")
	}

	say("disabled", []interface{}{map[string]interface{}{
		"role": "user", "content": "Return a JSON object {\"ok\": true}.",
	}}, nil, map[string]interface{}{"type": "json_object"})

	// Default output ceiling. Bound the wait so an accepted 65536 cannot run away.
	hugeCtx, hugeCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer hugeCancel()
	huge := base
	hugeResp, hugeErr := DoOpenAIRequest(hugeCtx, huge, user, nil, client)
	t.Logf("DEFAULT max err=%v respNil=%v", hugeErr, hugeResp == nil)
	if hugeResp != nil && len(hugeResp.Choices) > 0 {
		t.Logf("DEFAULT max finish=%s content=%q", hugeResp.Choices[0].FinishReason, truncateLiveBody(hugeResp.Choices[0].Message.Content, 180))
	}
}

func truncateLiveBody(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", "\\n")
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("…(%d)", len(s))
}
