package desktopbot

import (
	"strings"
	"testing"
)

func TestFailReceiptWhyLLMCallFailed(t *testing.T) {
	// The exact shape run_021377e2 died with: llm.UserFacingError wrote the
	// cause for people, the HTTP parenthetical is jargon and must drop.
	got := FailReceiptWhy("LLM call failed: 模型服务 认证失败，API Key 无效或已过期，请重新登录 (HTTP 401)")
	if !strings.Contains(got, "认证失败") || !strings.Contains(got, "API Key") {
		t.Fatalf("cause lost: %q", got)
	}
	if strings.Contains(got, "HTTP") {
		t.Fatalf("jargon kept: %q", got)
	}
}

func TestFailReceiptWhyLLMCallFailedTruncatesAndScrubs(t *testing.T) {
	long := "LLM call failed: " + strings.Repeat("上游服务返回错误", 30) + " sk-abcdefgh12345678"
	got := FailReceiptWhy(long)
	if len([]rune(got)) > 95 {
		t.Fatalf("not truncated: %d runes", len([]rune(got)))
	}
	if strings.Contains(got, "abcdefgh") {
		t.Fatalf("secret survived: %q", got)
	}
}

func TestFailReceiptWhyLLMCallFailedRejectsRawBody(t *testing.T) {
	if got := FailReceiptWhy(`LLM call failed: {"error":{"type":"upstream"}}`); got != "" {
		t.Fatalf("raw body should fall back to generic, got %q", got)
	}
	if got := FailReceiptWhy("LLM call failed:"); got != "" {
		t.Fatalf("empty detail should fall back, got %q", got)
	}
}

func TestFailReceiptWhyExistingMappingsIntact(t *testing.T) {
	if got := FailReceiptWhy("cancelled during LLM retry"); !strings.Contains(got, "打断") {
		t.Fatalf("interrupt mapping broken: %q", got)
	}
	if got := FailReceiptWhy("some random transport error with HTTP 502 inside"); got != "" {
		t.Fatalf("generic HTTP noise should stay generic, got %q", got)
	}
}
