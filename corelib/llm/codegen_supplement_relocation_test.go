package llm

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// A mid-run supplement is appended by corelib/agentservice as a trailing
// system message marked with corelib.SupplementSummaryMarker. On CodeGen's
// conservative OpenAI-compatible path all system messages are first merged
// into the leading system prompt, and an oversized system prompt is then
// relocated through keyword extraction. The marked supplement block must
// survive that relocation, otherwise the user sees the intake ack ("改为 C++
// 开发") while the model only ever receives the original task.
func TestCodeGenRelocatedSystemPromptPreservesSupplementSummary(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{URL: "https://codegen.qianxin-inc.cn/api/v1", Model: "vendor/deepseek-v4-flash", ProviderName: "CodeGen"}
	bigSystem := "## 用户需求\n开发一款推箱子游戏（Python+H5）。\n\n## 规则\n" + strings.Repeat("界面规范说明\n", 1200)
	summary := corelib.SupplementSummaryMarker + "\n[supplementary instructions from the person running this task]\n1. 【改变做法】使用 C++ 开发，采用跨平台 GUI 框架，支持 Windows / Linux / macOS。\nThese are additions to the task already in progress, not a new request."
	messages := []interface{}{
		map[string]interface{}{"role": "system", "content": bigSystem},
		map[string]interface{}{"role": "user", "content": "开发推箱子游戏"},
		map[string]interface{}{"role": "assistant", "content": "working"},
		map[string]interface{}{"role": "system", "content": summary},
	}
	body := buildOpenAIChatRequestBody(cfg, messages, OpenAIChatRequestOptions{})
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	wire := string(raw)
	if !strings.Contains(wire, "【改变做法】") || !strings.Contains(wire, "使用 C++ 开发") {
		t.Fatalf("relocated request dropped the supplement requirement: %s", wire[:min(len(wire), 2000)])
	}
	if !strings.Contains(wire, "开发一款推箱子游戏") {
		t.Fatalf("relocated request dropped the original task context: %s", wire[:min(len(wire), 2000)])
	}
}

// Even when the extracted task block alone exceeds the compatibility runtime
// context budget, the supplement block must be kept: its budget is reserved
// before task/skill truncation runs.
func TestCodeGenRelocatedSystemPromptReservesBudgetForSupplement(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{URL: "https://codegen.qianxin-inc.cn/api/v1", Model: "vendor/deepseek-v4-flash", ProviderName: "CodeGen"}
	bigTask := "## 用户需求\n" + strings.Repeat("原始需求细节说明\n", 1200)
	summary := corelib.SupplementSummaryMarker + "\n[supplementary instructions]\n1. 【改变做法】使用 C++ 开发。"
	messages := []interface{}{
		map[string]interface{}{"role": "system", "content": bigTask + "\n" + summary},
		map[string]interface{}{"role": "user", "content": "开发推箱子游戏"},
	}
	body := buildOpenAIChatRequestBody(cfg, messages, OpenAIChatRequestOptions{})
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	wire := string(raw)
	if !strings.Contains(wire, "【改变做法】") || !strings.Contains(wire, "使用 C++ 开发") {
		t.Fatalf("size-pressured relocation dropped the supplement requirement: %s", wire[:min(len(wire), 2000)])
	}
}

func TestCodeGenToollessRetryPreservesSupplementSummary(t *testing.T) {
	cfg := corelib.MaclawLLMConfig{URL: "https://codegen.qianxin-inc.cn/api/v1", Model: "vendor/deepseek-v4-flash", ProviderName: "CodeGen"}
	summary := corelib.SupplementSummaryMarker + "\n[supplementary instructions]\n1. 【改变做法】使用 C++ 开发。"
	compact := CompactOpenAICompatMessagesForToollessRetry(cfg, []interface{}{
		map[string]interface{}{"role": "system", "content": "## 用户需求\n开发推箱子游戏。\n" + strings.Repeat("规则\n", 1000) + "\n" + summary},
		map[string]interface{}{"role": "user", "content": "开发推箱子游戏"},
	})
	raw, err := json.Marshal(compact)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "使用 C++ 开发") {
		t.Fatalf("toolless retry dropped the supplement requirement: %s", string(raw))
	}
}
