package corelib

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFormatLLMPromptCacheLogEvent(t *testing.T) {
	line := formatLLMPromptCacheLogEvent(LLMPromptCacheLogEvent{
		Component:      "hub",
		Event:          "hit",
		Hit:            true,
		Protocol:       "openai",
		Provider:       "provider-a",
		Model:          "gpt-5-codex",
		RequestedModel: "auto",
		Group:          "coding-basic",
		Tenant:         "tenant-a",
		RequestID:      "req-1",
		Key:            "llm_resp_0123456789abcdef0123456789abcdef",
		Reason:         "",
		Streaming:      false,
		Bytes:          1234,
	})
	for _, want := range []string{
		"[llm_cache]",
		"component=hub",
		"event=hit",
		"hit=true",
		"protocol=openai",
		"provider=\"provider-a\"",
		"model=\"gpt-5-codex\"",
		"requested_model=\"auto\"",
		"group=\"coding-basic\"",
		"tenant=\"tenant-a\"",
		"request=\"req-1\"",
		"key=llm_resp_0123456789ab",
		"stream=false",
		"bytes=1234",
		"reason=",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("log line missing %q: %s", want, line)
		}
	}
}

func TestFormatLLMPromptCacheLogEventMissAndSanitizes(t *testing.T) {
	line := formatLLMPromptCacheLogEvent(LLMPromptCacheLogEvent{
		Component: "hubcenter",
		Event:     "miss",
		Hit:       false,
		Key:       "llm:group:model:0123456789abcdef",
		Reason:    "cache_get_error\nspoofed=1",
		Bytes:     -5,
	})
	for _, want := range []string{
		"component=hubcenter",
		"event=miss",
		"hit=false",
		"key=llm:grou..0123456789abcdef",
		"bytes=0",
		"reason=cache_get_error_spoofed=1",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("log line missing %q: %s", want, line)
		}
	}
	if strings.Contains(line, "\n") {
		t.Fatalf("log line must stay single-line: %q", line)
	}
}

func TestFormatLLMPromptCacheLogEventKeepsTenantKeyTail(t *testing.T) {
	key := "tenant:tenant_a:llm_resp_" + strings.Repeat("a", 64)
	line := formatLLMPromptCacheLogEvent(LLMPromptCacheLogEvent{
		Component: "hub",
		Event:     "hit",
		Hit:       true,
		Key:       key,
	})
	if !strings.Contains(line, "key=tenant:tenant_a:llm_resp_aaa..aaaaaaaaaaaaaaaa") {
		t.Fatalf("tenant key must keep its tail hash prefix: %s", line)
	}
}

func TestFormatLLMPromptCacheLogEventTruncatesUTF8Safely(t *testing.T) {
	line := formatLLMPromptCacheLogEvent(LLMPromptCacheLogEvent{
		Component: "hub",
		Event:     "stored",
		Provider:  strings.Repeat("提供者", 100),
		Model:     strings.Repeat("模型", 100),
		Key:       "llm:组:模型:0123456789abcdef",
		Reason:    strings.Repeat("原因 ", 100),
	})
	if !utf8.ValidString(line) {
		t.Fatalf("log line is not valid UTF-8: %q", line)
	}
	if strings.ContainsAny(line, "\r\n") {
		t.Fatalf("log line must stay single-line: %q", line)
	}
}
