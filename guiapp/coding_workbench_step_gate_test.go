package guiapp

import (
	"strings"
	"testing"

	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

func TestStepNeedsVerifyGateForTaskHonorsKindContract(t *testing.T) {
	cases := []struct {
		name      string
		task      *v2.TaskItem
		stepTotal int
		want      bool
	}{
		{
			name:      "nil task",
			task:      nil,
			stepTotal: 3,
			want:      false,
		},
		{
			name: "explore step mentioning 只读检查 and build.rs skips gate",
			task: &v2.TaskItem{
				Index:       1,
				Kind:        v2.TaskKindExplore,
				Title:       "剖析 Vulkan 推理链路剩余瓶颈",
				Description: "只读检查 src/backend/vulkan.rs、build.rs 及模型前向推理代码，盘点同步点与热点。",
			},
			stepTotal: 5,
			want:      false,
		},
		{
			name: "explore step even when last skips gate",
			task: &v2.TaskItem{
				Index:       2,
				Kind:        v2.TaskKindExplore,
				Title:       "最终只读核对",
				Description: "检查 build.rs 和 test 结果",
			},
			stepTotal: 2,
			want:      false,
		},
		{
			name: "review step skips gate even when mentioning verify keywords",
			task: &v2.TaskItem{
				Index:       3,
				Kind:        v2.TaskKindReview,
				Title:       "审查改动与测试覆盖",
				Description: "Review build.rs changes and check regression risks",
			},
			stepTotal: 3,
			want:      false,
		},
		{
			name: "implement step always runs gate",
			task: &v2.TaskItem{
				Index:       3,
				Kind:        v2.TaskKindImplement,
				Title:       "合并 CommandBuffer 并消除层间同步",
				Description: "重构 Vulkan 推理执行流，将多算子录制到单个 CommandBuffer 中批量提交。",
			},
			stepTotal: 5,
			want:      true,
		},
		{
			name: "verify step always runs gate",
			task: &v2.TaskItem{
				Index:       5,
				Kind:        v2.TaskKindVerify,
				Title:       "构建测试与 Vulkan 性能基准回归",
				Description: "运行回归测试",
			},
			stepTotal: 5,
			want:      true,
		},
		{
			name: "legacy untyped read-only step skips gate even with build.rs and 检查",
			task: &v2.TaskItem{
				Index:       1,
				Title:       "剖析 Vulkan 推理链路剩余瓶颈",
				Description: "只读检查 src/backend/vulkan.rs、build.rs 及模型前向推理代码。",
			},
			stepTotal: 5,
			want:      false,
		},
		{
			name: "legacy untyped English read-only step skips gate",
			task: &v2.TaskItem{
				Index:       1,
				Title:       "Audit build pipeline",
				Description: "Read-only inspection of build.rs and Cargo.toml.",
			},
			stepTotal: 3,
			want:      false,
		},
		{
			name: "legacy untyped implement step runs gate",
			task: &v2.TaskItem{
				Index:       2,
				Title:       "实现新调度器",
				Description: "修改核心调度逻辑",
			},
			stepTotal: 4,
			want:      true,
		},
		{
			name: "legacy untyped last step runs gate",
			task: &v2.TaskItem{
				Index:       3,
				Title:       "收尾整理",
				Description: "完成最终交付",
			},
			stepTotal: 3,
			want:      true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := stepNeedsVerifyGateForTask(tc.task, tc.stepTotal)
			if got != tc.want {
				t.Fatalf("stepNeedsVerifyGateForTask(%+v, %d) = %v, want %v", tc.task, tc.stepTotal, got, tc.want)
			}
		})
	}
}

func TestFormatStepVerifyFailureErrorPreservesDiagnostic(t *testing.T) {
	if got := formatStepVerifyFailureError("cargo check", ""); got != "step verification failed: cargo check" {
		t.Fatalf("empty output = %q, want bare failure line", got)
	}

	diag := "error: linking with `link.exe` failed: exit code: 1104\n  = note: LINK : fatal error LNK1104: cannot open file 'build-script-build.exe'"
	got := formatStepVerifyFailureError("cargo check", diag)
	if !strings.HasPrefix(got, "step verification failed: cargo check\n") {
		t.Fatalf("missing header prefix: %q", got)
	}
	if !strings.Contains(got, "LNK1104") {
		t.Fatalf("missing diagnostic detail: %q", got)
	}

	// Ensure the user-facing failed-step paragraph surfaces the diagnostic.
	para := formatCodingAgentResultParagraph(v2.TaskRunResult{
		TaskIndex: 2,
		Title:     "合并 CommandBuffer",
		Status:    v2.TaskFailed,
		Error:     got,
	})
	if !strings.Contains(para, "LNK1104") {
		t.Fatalf("user-facing failure paragraph dropped verify diagnostic: %q", para)
	}

	// Tail-preserving excerpt: long compiler preamble must not push the actual
	// error at the bottom out of the diagnostic window.
	longLog := strings.Repeat("   Compiling dependency-crate v0.1.0\n", 40) +
		"error[E0308]: mismatched types\n  --> src/backend/vulkan.rs:42:5\nexit code 101"
	tailErr := formatStepVerifyFailureError("cargo check", longLog)
	if !strings.Contains(tailErr, "error[E0308]: mismatched types") || !strings.Contains(tailErr, "exit code 101") {
		t.Fatalf("tail diagnostic was truncated away: %q", tailErr)
	}

	// Deduplication: when Summary already embeds `step verify FAIL:` with the
	// same diagnostic, formatCodingAgentResultParagraph must not print it twice.
	gateSum := codingWorkbenchStepGateSummary(false, "cargo check", diag, false)
	dedupPara := formatCodingAgentResultParagraph(v2.TaskRunResult{
		TaskIndex: 3,
		Title:     "重构 Vulkan 执行流",
		Status:    v2.TaskFailed,
		Summary:   "尝试修改 vulkan.rs\n\n" + gateSum,
		Error:     got,
	})
	if strings.Count(dedupPara, "LNK1104") != 1 {
		t.Fatalf("expected diagnostic exactly once, got %d occurrences in: %q", strings.Count(dedupPara, "LNK1104"), dedupPara)
	}
}
