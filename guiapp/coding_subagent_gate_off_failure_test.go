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

	t.Run("resolves CLI usage error when same binary and subcommand later succeed", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{
				Command:    "cargo test --release && cargo build --release",
				WorkingDir: `F:\maclaw-llm-service`,
				Succeeded:  true,
				Summary:    "36 passed; 0 failed\ncommand exited with code 0",
			},
			{
				Command:    `.\target\release\maclaw-llm-service.exe bench --model LFM3-1.7B-Q4_K_M.gguf --backend cpu --prefill 32 --decode 32 --warmup 2 --runs 3`,
				WorkingDir: `F:\maclaw-llm-service`,
				Succeeded:  false,
				Summary:    "[stderr] 参数错误: 未知参数: --prefill\n\n用法:\n  maclaw-llm-service bench [--model <path.gguf>] [--n-tokens 64]\ncommand exited with code 2",
			},
			{
				Command:    `.\target\release\maclaw-llm-service.exe bench --model LFM3-1.7B-Q4_K_M.gguf --backend cpu --n-tokens 64`,
				WorkingDir: `F:\maclaw-llm-service`,
				Succeeded:  true,
				Summary:    "[maclaw-llm-service] bench (backend=cpu)\nprefill tokens=4 throughput=34.61 tok/s\ncommand exited with code 0",
			},
			{
				Command:    `.\target\release\maclaw-llm-service.exe chat --model LFM3-1.7B-Q4_K_M.gguf --prompt "1+1" --max-tokens 32 --backend cpu`,
				WorkingDir: `F:\maclaw-llm-service`,
				Succeeded:  true,
				Summary:    "2\ncommand exited with code 0",
			},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecPassed || errMsg != "" {
			t.Fatalf("got status=%q errMsg=%q, want passed with empty err", status, errMsg)
		}
		outcome, summary := summarizeSubAgentCommands(cmds)
		if outcome != codingSubAgentQualityPassed {
			t.Fatalf("summarizeSubAgentCommands outcome=%q summary=%q, want passed", outcome, summary)
		}
	})

	t.Run("resolves cross-language CLI flag errors on corrected retry", func(t *testing.T) {
		cases := []struct {
			name string
			cmds []CodingSubAgentCommandResult
		}{
			{
				name: "rust clap unexpected argument",
				cmds: []CodingSubAgentCommandResult{
					{Command: "cargo bench --bad-flag", Succeeded: false, Summary: "error: unexpected argument '--bad-flag' found"},
					{Command: "cargo bench -- --nocapture", Succeeded: true, Summary: "test result: ok"},
				},
			},
			{
				name: "python argparse unrecognized arguments",
				cmds: []CodingSubAgentCommandResult{
					{Command: "python scripts/bench.py --prefill 32", Succeeded: false, Summary: "usage: bench.py [-h] [--n-tokens N]\nbench.py: error: unrecognized arguments: --prefill 32"},
					{Command: "python scripts/bench.py --n-tokens 64", Succeeded: true, Summary: "throughput: 40 tok/s"},
				},
			},
			{
				name: "go flag provided but not defined",
				cmds: []CodingSubAgentCommandResult{
					{Command: "go test -unknownflag ./...", Succeeded: false, Summary: "flag provided but not defined: -unknownflag"},
					{Command: "go test -run TestFoo ./...", Succeeded: true, Summary: "ok pkg 0.1s"},
				},
			},
			{
				name: "no subcommand resolved by later subcommand of same binary",
				cmds: []CodingSubAgentCommandResult{
					{Command: `.\app.exe --bad-flag`, Succeeded: false, Summary: "unknown flag: --bad-flag"},
					{Command: `.\app.exe run --ok`, Succeeded: true, Summary: "done"},
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", tc.cmds)
				if status != TaskExecPassed || errMsg != "" {
					t.Fatalf("got status=%q errMsg=%q, want passed with empty err", status, errMsg)
				}
			})
		}
	})

	t.Run("does not resolve CLI usage error when only a different subcommand succeeds", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{
				Command:    `.\target\release\maclaw-llm-service.exe bench --prefill 32`,
				WorkingDir: `F:\maclaw-llm-service`,
				Succeeded:  false,
				Summary:    "参数错误: 未知参数: --prefill",
			},
			{
				Command:    `.\target\release\maclaw-llm-service.exe chat --prompt "hi"`,
				WorkingDir: `F:\maclaw-llm-service`,
				Succeeded:  true,
				Summary:    "hello",
			},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecFailed || !strings.Contains(errMsg, "bench") {
			t.Fatalf("got status=%q errMsg=%q, want failed for bench", status, errMsg)
		}
	})

	t.Run("does not resolve real runtime failure when same subcommand succeeds with different flags", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{
				Command:    `.\target\release\maclaw-llm-service.exe bench --backend vulkan --n-tokens 64`,
				WorkingDir: `F:\maclaw-llm-service`,
				Succeeded:  false,
				Summary:    "prefill 失败 (pos=0): vulkan device lost",
			},
			{
				Command:    `.\target\release\maclaw-llm-service.exe bench --backend cpu --n-tokens 64`,
				WorkingDir: `F:\maclaw-llm-service`,
				Succeeded:  true,
				Summary:    "prefill tokens=4 throughput=34.61 tok/s",
			},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecFailed || !strings.Contains(errMsg, "vulkan") {
			t.Fatalf("got status=%q errMsg=%q, want failed for vulkan runtime error", status, errMsg)
		}
	})

	t.Run("does not resolve CLI usage error that was never retried", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{
				Command:   `.\target\release\maclaw-llm-service.exe bench --prefill 32`,
				Succeeded: false,
				Summary:   "参数错误: 未知参数: --prefill",
			},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecFailed || !strings.Contains(errMsg, "unresolved failed command") {
			t.Fatalf("got status=%q errMsg=%q, want failed", status, errMsg)
		}
	})

	t.Run("does not resolve CLI usage error via fallback-masked || true command", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{
				Command:   `.\app.exe bench --prefill 32`,
				Succeeded: false,
				Summary:   "unknown flag: --prefill",
			},
			{
				Command:   `.\app.exe bench --n-tokens 64 || echo fallback`,
				Succeeded: true,
				Summary:   "fallback",
			},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecFailed {
			t.Fatalf("got status=%q errMsg=%q, want failed when retry is masked by ||", status, errMsg)
		}
	})

	t.Run("handles PowerShell semicolon prefix vs masked semicolon suffix", func(t *testing.T) {
		resolvedCmds := []CodingSubAgentCommandResult{
			{
				Command:   `.\App.exe bench --prefill 32`,
				Succeeded: false,
				Summary:   "unknown flag: --prefill",
			},
			{
				Command:   `cd F:\repo; .\app.exe bench --n-tokens 64`,
				Succeeded: true,
				Summary:   "throughput=34.61 tok/s",
			},
		}
		if status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", resolvedCmds); status != TaskExecPassed || errMsg != "" {
			t.Fatalf("PowerShell semicolon prefix should resolve: got status=%q errMsg=%q", status, errMsg)
		}

		maskedCmds := []CodingSubAgentCommandResult{
			{
				Command:   `.\app.exe bench --prefill 32`,
				Succeeded: false,
				Summary:   "unknown flag: --prefill",
			},
			{
				Command:   `.\app.exe bench --n-tokens 64; echo done`,
				Succeeded: true,
				Summary:   "done",
			},
		}
		if status, _ := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", maskedCmds); status != TaskExecFailed {
			t.Fatalf("semicolon-masked suffix must not resolve: got status=%q, want failed", status)
		}
	})

	t.Run("does not treat OS EINVAL invalid argument as CLI usage error", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{
				Command:   `.\app.exe bench --backend vulkan`,
				Succeeded: false,
				Summary:   "vkCreateBuffer failed: EINVAL (invalid argument)",
			},
			{
				Command:   `.\app.exe bench --backend cpu`,
				Succeeded: true,
				Summary:   "ok",
			},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecFailed {
			t.Fatalf("got status=%q errMsg=%q, want failed for OS EINVAL runtime error", status, errMsg)
		}
	})

	t.Run("ignores PowerShell read-only rg no-match, unexpanded glob os error 123, and foreach Get-ChildItem syntax failures", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{
				Command:   `cd E:\repo; rg -n "find_package\(qmrt" --glob "!build*" . | Select-Object -First 40`,
				Succeeded: false,
				Summary:   "command exited with code 1 (no stdout/stderr captured)",
			},
			{
				Command:   `cd E:\repo; rg -n "GNUInstallDirs" sdk/CMakeLists.txt | Select-Object -First 20; "---"; rg -n "QMSTAMP_STATIC_DEFINE" sdk cmake | Select-Object -First 20`,
				Succeeded: false,
				Summary:   "sdk/CMakeLists.txt:53:include(GNUInstallDirs)\n---\ncommand exited with code 1",
			},
			{
				Command:   `cd E:\repo; Get-ChildItem cmake | Select-Object Name; "--- configs:"; Get-ChildItem configs | Select-Object Name,Length; "--- grep QMRT_STATIC_DEFINE:"; rg -n "QMRT_STATIC_DEFINE" . | Select-Object -First 20`,
				Succeeded: false,
				Summary:   "--- configs:\ninference.json\n--- grep QMRT_STATIC_DEFINE:\ncommand exited with code 1",
			},
			{
				Command:   `cd E:\repo; "=== root install rules:"; rg -n "^install\(" CMakeLists.txt; "=== static probe CMakeLists:"; Get-Content _t2stat_src/CMakeLists.txt`,
				Succeeded: false,
				Summary:   "=== root install rules:\n=== static probe CMakeLists:\ncmake_minimum_required(VERSION 3.18)\ncommand exited with code 1",
			},
			{
				Command:   `cd E:\repo; rg -n "inference.json" src/*.cpp src/**/*.cpp | Select-Object -First 30`,
				Succeeded: false,
				Summary:   "[stderr] rg: src/*.cpp: 文件名、目录名或卷标语法不正确。 (os error 123)\ncommand exited with code 2",
			},
			{
				Command:   `cd E:\repo; rg -l "qmrt_DATA_DIR" . 2>&1 | Select-Object -First 20; "=== in _t2 dirs:"; rg -l "qmrt_DATA_DIR" _t2* 2>&1 | Select-Object -First 20`,
				Succeeded: false,
				Summary:   "Last error: rg: _t2*: IO error for operation on _t2*: 文件名、目录名或卷标语法不正确。 (os error 123)\ncommand exited with code 2",
			},
			{
				Command:   `cd E:\repo; foreach ($d in @('_t2final','_t2cons3')) { "=== $d:"; Get-ChildItem $d -Recurse -Depth 1 | Select-Object -First 25 FullName | Out-String -Width 160 }`,
				Succeeded: false,
				Summary:   "[stderr] PowerShell exception: 变量引用无效。':' 后面的变量名称字符无效。\ncommand exited with code 1",
			},
			{
				Command:   `cd E:\repo; foreach ($f in @('CMakeLists.txt','sdk/CMakeLists.txt')) { "=== $f:"; Select-String -Path $f -Pattern "install\(" }`,
				Succeeded: false,
				Summary:   "[stderr] PowerShell exception: 变量引用无效。':' 后面的变量名称字符无效。\ncommand exited with code 1",
			},
			{
				Command:   `cd E:\repo; foreach ($d in @('src','sdk')) { "=== $d:"; rg -n "QMSTAMP_EXPORT" $d | Select-Object -First 20 }`,
				Succeeded: false,
				Summary:   "=== src:\n=== sdk:\ncommand exited with code 1",
			},
			{
				Command:   `cd E:\repo; Write-Output "=== root install rules:"; findstr /N /C:"install(" CMakeLists.txt`,
				Succeeded: false,
				Summary:   "=== root install rules:\ncommand exited with code 1",
			},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecPassed || errMsg != "" {
			t.Fatalf("got status=%q errMsg=%q, want passed with empty err", status, errMsg)
		}
	})

	t.Run("keeps mutating or chained PowerShell foreach/inspect failures hard", func(t *testing.T) {
		for _, cmd := range []string{
			`cd E:\repo; foreach ($d in @('a','b')) { Remove-Item -Recurse $d }`,
			`cd E:\repo; foreach ($d in @('a','b')) { rg -n "foo" $d; Remove-Item -Recurse $d }`,
			`Get-ChildItem src && go test ./...`,
			`foreach ($d in $(Remove-Item foo)) { Get-ChildItem $d }`,
			`foreach ($d in $(Remove-Item foo)) { rg -n "foo" $d }`,
			`Write-Output "=== ok" (Remove-Item foo); Get-ChildItem src`,
			`Get-ChildItem src | Select-Object Name > out.txt`,
		} {
			cmds := []CodingSubAgentCommandResult{{
				Command:   cmd,
				Succeeded: false,
				Summary:   "command failed\ncommand exited with code 1",
			}}
			status, _ := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
			if status != TaskExecFailed {
				t.Fatalf("cmd=%q got status=%q, want failed", cmd, status)
			}
		}
		// Regex/IO errors (exit 2) inside foreach rg or Select-String must remain hard.
		for _, tc := range []CodingSubAgentCommandResult{
			{
				Command:   `cd E:\repo; foreach ($d in @('src','sdk')) { "=== $d:"; rg -n "[" $d }`,
				Succeeded: false,
				Summary:   "regex parse error\ncommand exited with code 2",
			},
			{
				Command:   `cd E:\repo; Select-String -Path CMakeLists.txt -Pattern "["`,
				Succeeded: false,
				Summary:   "parsing \"[\" - Unterminated [] set.\ncommand exited with code 2",
			},
		} {
			if status, _ := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", []CodingSubAgentCommandResult{tc}); status != TaskExecFailed {
				t.Fatalf("cmd=%q exit 2 got status=%q, want failed", tc.Command, status)
			}
		}
	})

	t.Run("resolves MSBuild CLI switch error on PowerShell Select-Object + LASTEXITCODE retry", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{
				Command:   `cd E:\repo; cmake --build _t2data_verify/build --config Release --target install -- -v:q 2>&1 | Select-Object -Last 15; "exit=$LASTEXITCODE"`,
				Succeeded: false,
				Summary:   "MSBUILD : error MSB1016: 请指定详细程度。\n开关:-v:\n若要显示开关的语法，请键入“MSBuild -help”\nexit=1\ncommand exited with code 1",
			},
			{
				Command:   `cd E:\repo; cmake --build _t2data_verify/build --config Release --target install 2>&1 | Select-Object -Last 12; "exit=$LASTEXITCODE"`,
				Succeeded: true,
				Summary:   "-- Installing: E:/repo/_t2data_verify/install/lib/cmake/qmrt/qmrtConfigVersion.cmake\nexit=0\ncommand exited with code 0",
			},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecPassed || errMsg != "" {
			t.Fatalf("got status=%q errMsg=%q, want passed with empty err", status, errMsg)
		}
	})

	t.Run("compactCommandResult preserves local exit code and stderr tail on long output", func(t *testing.T) {
		longOut := strings.Repeat("sdk/CMakeLists.txt:10:include(GNUInstallDirs)\n", 40) + "---\ncommand exited with code 1"
		got := compactCommandResult(longOut)
		if !strings.Contains(got, "command exited with code 1") {
			t.Fatalf("compactCommandResult dropped local exit code tail: %q", got)
		}
	})
}

func TestCodingFailedStepSummaryUsesErrorOverSuccessChecklistNote(t *testing.T) {
	errText := `unresolved failed command: .\target\release\maclaw-llm-service.exe bench --prefill 32`
	for _, summary := range []string{
		"已完成 T4：运行测试与端到端性能验证。全量单元测试 (36/36) 已通过。\n\n验证：\n- cargo test --release: 36 passed, 0 failed",
		"已完成 T4：cargo test (36 passed, 0 failed) 全部通过。",
	} {
		got := codingFailedStepSummary(summary, errText)
		if !strings.Contains(got, "unresolved failed command") {
			t.Fatalf("codingFailedStepSummary(%q) = %q, want visible error instead of success checklist note", summary, got)
		}
	}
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
