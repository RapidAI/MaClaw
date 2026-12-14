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

// A limit that did not arrive under the "LLM call failed:" prefix still
// has to name its cause: the receipt is the only thing the person reads
// after the run stops.
func TestFailReceiptWhyNamesALimit(t *testing.T) {
	got := FailReceiptWhy("HTTP 429: 模型服务 API 请求过于频繁，请稍后再试")
	if !strings.Contains(got, "过于频繁") {
		t.Fatalf("the rate limit was not named: %q", got)
	}
	if strings.Contains(got, "HTTP") {
		t.Fatalf("jargon kept: %q", got)
	}
	period := FailReceiptWhy("LLM call failed: Hub 服务周期限流：当前周期额度已用尽，约 6 小时 后恢复。")
	if !strings.Contains(period, "周期限流") {
		t.Fatalf("the period limit was not named: %q", period)
	}
	credits := FailReceiptWhy("LLM call failed: Hub 服务本次请求额度不足：请兑换额度或切换其他模型提供方。")
	if !strings.Contains(credits, "额度不足") {
		t.Fatalf("the empty quota was not named: %q", credits)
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
