package guiapp

import (
	"strings"
	"testing"
)

func TestApplyUnresolvedCommandFailureWhenGateOff(t *testing.T) {
	t.Run("fails on unresolved runtime command failure", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{
				Command:   `.\target\release\maclaw-llm-service.exe chat --model LFM3-1.7B-Q4_K_M.gguf --prompt "你好" --max-tokens 8`,
				Succeeded: false,
				Summary:   "prefill 失败 (pos=0): matvec 权重字节不足: 需要 1179648，实际 589824",
			},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecFailed {
			t.Fatalf("status = %q, want %q", status, TaskExecFailed)
		}
		if !strings.Contains(errMsg, "maclaw-llm-service.exe") || !strings.Contains(errMsg, "prefill") {
			t.Fatalf("unexpected errMsg: %q", errMsg)
		}
	})

	t.Run("stays passed when same command later succeeds", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{Command: "cargo test", Succeeded: false, Summary: "error[E0061]"},
			{Command: "cargo test", Succeeded: true, Summary: "24 passed; 0 failed"},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecPassed || errMsg != "" {
			t.Fatalf("got status=%q errMsg=%q, want passed with empty err", status, errMsg)
		}
	})

	t.Run("does not overwrite interrupted status", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{Command: "cargo test", Succeeded: false, Summary: "failed"},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecInterrupted, "cancelled", cmds)
		if status != TaskExecInterrupted || errMsg != "cancelled" {
			t.Fatalf("got status=%q errMsg=%q, want interrupted/cancelled", status, errMsg)
		}
	})

	t.Run("ignores soft read-only search no-match exit", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{Command: "rg nonexistent_symbol src", Succeeded: false, Summary: "command exited with code 1"},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecPassed || errMsg != "" {
			t.Fatalf("got status=%q errMsg=%q, want passed with empty err", status, errMsg)
		}
	})

	t.Run("ignores inspect-only inventory failure even with hard-looking summary", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{Command: "ls nonexistent_dir", Succeeded: false, Summary: "permission denied"},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecPassed || errMsg != "" {
			t.Fatalf("got status=%q errMsg=%q, want passed with empty err", status, errMsg)
		}
	})

	t.Run("reports count when multiple unresolved failures exist", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{Command: `.\target\release\maclaw-llm-service.exe chat --model LFM3-1.7B-Q4_K_M.gguf`, Succeeded: false, Summary: "prefill 失败"},
			{Command: `.\target\release\maclaw-llm-service.exe bench --model LFM3-1.7B-Q4_K_M.gguf`, Succeeded: false, Summary: "bench prefill 失败"},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecFailed {
			t.Fatalf("status = %q, want %q", status, TaskExecFailed)
		}
		if !strings.Contains(errMsg, "2 unresolved failed commands") || !strings.Contains(errMsg, "bench") {
			t.Fatalf("unexpected errMsg: %q", errMsg)
		}
	})
}

func TestSubAgentSummaryExitCodeLocalFormat(t *testing.T) {
	cases := []struct {
		name    string
		summary string
		want    int
		wantOK  bool
	}{
		{"exit 0", "ok\ncommand exited with code 0", 0, true},
		{"exit 1", "no match\ncommand exited with code 1", 1, true},
		{"exit 127 collapsed to 2", "command exited with code 127", 2, true},
		{"prose in middle ignored", "echo command exited with code 1", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := subAgentSummaryExitCode(tc.summary)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("subAgentSummaryExitCode(%q) = (%d, %v), want (%d, %v)", tc.summary, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestMarkPlanResponseStopped(t *testing.T) {
	ctx := &LoopContext{}
	if got := markPlanResponseStopped(nil, ctx); got != nil {
		t.Fatalf("expected nil response when not cancelled, got %+v", got)
	}
	ctx.MarkUserCancel()
	got := markPlanResponseStopped(nil, ctx)
	if got == nil || !got.userStopped {
		t.Fatalf("expected non-nil response with userStopped=true, got %+v", got)
	}
	existing := &IMAgentResponse{Text: "stopped"}
	got = markPlanResponseStopped(existing, ctx)
	if got != existing || !got.userStopped || got.Text != "stopped" {
		t.Fatalf("expected existing response marked userStopped=true, got %+v", got)
	}
}
