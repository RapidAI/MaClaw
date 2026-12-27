package goal

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/verify"
)

func TestFormatCompletionReportMarkdownStructure(t *testing.T) {
	g := &Goal{
		Objective:     "提升推理性能",
		Understanding: "优化 CPU AVX-512 与 Vulkan 推理路径",
		Steps: []Step{
			{
				Index: 1,
				Title: "基准复核与瓶颈分析",
				Result: "已完成基准复核：\n" +
					"- CPU: 28.20 tok/s\n" +
					"剩余核心瓶颈：\n" +
					"1. CPU 端受限于 DRAM 带宽\n" +
					"2. Vulkan 端多次提交",
				Status: StepDone,
			},
			{
				Index:  2,
				Title:  "算子深化优化",
				Result: "已引入预取，吞吐提升 3.9%",
				Status: StepDone,
			},
		},
		AcceptanceCriteria: []string{
			"AVX-512 单测全部通过",
			"Vulkan 单测全部通过",
		},
		Verification: &Verification{
			State: VerifyStatePassed,
			Facts: []verify.Fact{{Kind: verify.KindCommandVerified, Summary: "ok"}},
		},
	}

	got := FormatCompletionReportLang(g, "全部目标已达成并完成回归验证。", "zh-Hans")

	for _, want := range []string{
		"### 目标已完成\n\n",
		"**目标**：提升推理性能",
		"**理解**：优化 CPU AVX-512 与 Vulkan 推理路径",
		"#### 步骤结果\n\n",
		"1. **基准复核与瓶颈分析** — 已完成基准复核：",
		"\n   - CPU: 28.20 tok/s",
		"\n\n   剩余核心瓶颈：",
		"\n   1. CPU 端受限于 DRAM 带宽",
		"\n   2. Vulkan 端多次提交",
		"\n\n2. **算子深化优化** — 已引入预取，吞吐提升 3.9%",
		"#### 验收核对\n\n- AVX-512 单测全部通过\n- Vulkan 单测全部通过",
		"#### 总结\n\n全部目标已达成并完成回归验证。",
		"\n\n---\n\n**宿主核验：通过**",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("report missing %q:\n%s", want, got)
		}
	}

	en := FormatCompletionReportLang(g, "All checks passed.", "en")
	for _, want := range []string{
		"### Goal completed\n\n",
		"**Goal:** 提升推理性能",
		"**Understanding:** 优化 CPU AVX-512 与 Vulkan 推理路径",
		"#### Step results\n\n",
		"#### Acceptance check\n\n",
		"#### Summary\n\nAll checks passed.",
		"**Host verification: passed**",
	} {
		if !strings.Contains(en, want) {
			t.Fatalf("English report missing %q:\n%s", want, en)
		}
	}
}

func TestFormatCompletionReportEdgeCases(t *testing.T) {
	g := &Goal{
		Objective: "边界测试",
		Steps: []Step{
			{
				Index: 1,
				Title: "含子项与\n代码块",
				Result: "复核完成：\n" +
					"• CPU: 28.20 tok/s\n" +
					"````markdown\n" +
					"```\n" +
					"• keep literal inside nested fence\n" +
					"```\n" +
					"````\n" +
					"• Vulkan: 12.82 tok/s",
				Status: StepDone,
			},
			{
				Index:  2,
				Title:  "",
				Result: "无标题步骤结果",
				Status: StepDone,
			},
		},
		Verification: &Verification{
			State: VerifyStateGaps,
			Gaps:  []string{"构建通过"},
			Facts: []verify.Fact{{
				Kind:    verify.KindCommandUnverified,
				Summary: "验证命令未能执行：超时",
			}},
		},
	}

	got := FormatCompletionReportLang(g, "已汇总。", "zh-Hans")
	for _, want := range []string{
		"1. **含子项与 代码块** — 复核完成：",
		"\n   - CPU: 28.20 tok/s",
		"\n   • keep literal inside nested fence",
		"\n   - Vulkan: 12.82 tok/s",
		"\n\n2. 无标题步骤结果",
		"**宿主核验：未通过（未通过：构建通过）**\n\n- 宿主未实测：",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("edge-case report missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "****") {
		t.Fatalf("empty title must not render empty bold markers:\n%s", got)
	}
}
