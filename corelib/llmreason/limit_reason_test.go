package llmreason

import (
	"strings"
	"testing"
)

// A limit is not an outage. Every rendered denial has to come back as the
// cause the person can act on, not as a generic "temporarily unavailable".
func TestClassifyTextNamesTheRenderedDenial(t *testing.T) {
	cases := []struct {
		text string
		code string
		want string
	}{
		{"LLM call failed: 模型服务 API 请求过于频繁，请稍后再试 (HTTP 429)", ReasonRateLimited, "请求过于频繁"},
		{"LLM call failed: Hub 服务周期限流：当前周期额度已用尽，约 6 小时 后恢复。", ReasonQuotaExhausted, "周期限流"},
		{"LLM call failed: Hub 服务额度已用尽：请兑换额度或切换其他模型提供方。", ReasonQuotaExhausted, "额度已用尽"},
		{"LLM call failed: Hub 服务本次请求额度不足：请兑换额度或切换其他模型提供方。", ReasonCreditsInsufficient, "本次请求额度不足"},
		{"LLM call failed: Hub 服务需要有效额度：请兑换额度或切换其他模型提供方。", ReasonCreditsRequired, "需要有效额度"},
		{"LLM call failed: Hub 服务授权已过期：请兑换新的授权额度或切换其他模型提供方。", ReasonGrantExpired, "授权已过期"},
		{"LLM call failed: Hub 服务授权尚未生效，请稍后再试。", ReasonGrantQueued, "授权尚未生效"},
		{"LLM call failed: 上游模型限流，请稍后再试", ReasonProviderRateLimited, "上游模型限流"},
		{"LLM call failed: 上游队列已满，请稍后再试。", ReasonQueueFull, "队列已满"},
		{"HTTP 429", ReasonRateLimited, "请求过于频繁"},
	}
	for _, tc := range cases {
		got, ok := ClassifyText(tc.text)
		if !ok {
			t.Fatalf("%s: not classified", tc.text)
		}
		if got.Code != tc.code {
			t.Fatalf("%s: code=%q want %q", tc.text, got.Code, tc.code)
		}
		if !strings.Contains(got.Detail, tc.want) {
			t.Fatalf("%s: detail=%q want %q", tc.text, got.Detail, tc.want)
		}
	}
}

// The machine code is the precise form. A line that still carries it must
// resolve to the same reason as its rendered sentence.
func TestClassifyTextReadsTheMachineCode(t *testing.T) {
	got, ok := ClassifyText(`{"code":"LLM_SERVICE_CREDITS_INSUFFICIENT_FOR_REQUEST"}`)
	if !ok || got.Code != ReasonCreditsInsufficient {
		t.Fatalf("got=%+v ok=%v", got, ok)
	}
}

// An authentication failure is not a limit: the key has to be fixed, not
// the quota.
func TestClassifyTextLeavesOtherFailuresAlone(t *testing.T) {
	for _, text := range []string{
		"LLM call failed: 模型服务 认证失败，API Key 无效或已过期，请重新登录 (HTTP 401)",
		"LLM call failed: 模型服务 拒绝访问，账号可能被限制、额度不足或无权使用该模型 (HTTP 403)",
		"LLM call failed: API 服务器错误，请稍后再试 (HTTP 500)",
		"request failed: dial tcp 10.0.0.1:443: i/o timeout",
		"",
	} {
		if got, ok := ClassifyText(text); ok {
			t.Fatalf("%s: classified as %+v", text, got)
		}
	}
}

func TestForMachineCodeAndIsReasonCode(t *testing.T) {
	got, ok := ForMachineCode("LLM_SERVICE_PERIOD_LIMITED")
	if !ok || got.Code != ReasonQuotaExhausted {
		t.Fatalf("got=%+v ok=%v", got, ok)
	}
	if _, ok := ForMachineCode("LLM_SOMETHING_ELSE"); ok {
		t.Fatal("an unknown code was classified")
	}
	if !IsReasonCode(ReasonQuotaExhausted) {
		t.Fatal("a limit code was rejected")
	}
	if IsReasonCode("probe_retryable") {
		t.Fatal("a probe reason was taken for a limit")
	}
}
