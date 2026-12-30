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

	t.Run("strict unresolved tracking does not resolve CLI usage error when only a different subcommand succeeds", func(t *testing.T) {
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
		unresolved := unresolvedFailedSubAgentCommands(cmds)
		if len(unresolved) != 1 || !strings.Contains(unresolved[0].Command, "bench") {
			t.Fatalf("got unresolved=%+v, want bench", unresolved)
		}
	})

	t.Run("strict unresolved tracking does not resolve real runtime failure when same subcommand succeeds with different flags", func(t *testing.T) {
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
		unresolved := unresolvedFailedSubAgentCommands(cmds)
		if len(unresolved) != 1 || !strings.Contains(unresolved[0].Command, "vulkan") {
			t.Fatalf("got unresolved=%+v, want vulkan", unresolved)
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

	t.Run("strict unresolved tracking does not treat OS EINVAL invalid argument as CLI usage error", func(t *testing.T) {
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
		unresolved := unresolvedFailedSubAgentCommands(cmds)
		if len(unresolved) != 1 || !strings.Contains(unresolved[0].Command, "vulkan") {
			t.Fatalf("got unresolved=%+v, want vulkan OS EINVAL error", unresolved)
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

	t.Run("ignores intentional PowerShell negative/guard tests, read-only python -c inspection, and resolved PowerShell parse exceptions", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{
				Command:   `cd E:\repo; & build\Release\qmstamp_e2e_recognize.exe --expect 专业印章设计系统软件公司 --quiet 2>&1 | Select-Object -First 12; "exit=$LASTEXITCODE"`,
				Succeeded: true,
				Summary:   "e2e_recognize: PASSED\nexit=0\ncommand exited with code 0",
			},
			{
				Command:   `cd E:\repo; "=== explicit args still work:"; & build\Release\qmstamp_e2e_recognize.exe --expect 专业印章设计系统软件公司 --quiet 2>&1 | Select-Object -Last 3; "explicit_exit=$LASTEXITCODE"; "=== wrong expect -> non-zero:"; & build\Release\qmstamp_e2e_recognize.exe --expect 不存在的印章文字 --quiet 2>&1 | Select-Object -Last 2; "mismatch_exit=$LASTEXITCODE"`,
				Succeeded: false,
				Summary:   "explicit_exit=0\nmismatch_exit=1\n[stderr] Last error: error: --expect '不存在的印章文字' was not recognised in any of the 1 seal(s)\ncommand exited with code 1",
			},
			{
				Command:   `cd E:\repo; "=== no-default-resource case: copy exe alone to empty dir:"; New-Item -ItemType Directory -Force -Path _t1chk_isolated | Out-Null; Copy-Item build\Release\qmstamp_e2e_recognize.exe _t1chk_isolated -Force; & _t1chk_isolated\qmstamp_e2e_recognize.exe 2>&1 | Select-Object -First 3; "isolated_exit=$LASTEXITCODE"`,
				Succeeded: false,
				Summary:   "isolated_exit=2\n[stderr] qmstamp_e2e_recognize.exe : error: could not resolve a default --image next to the executable\ncommand exited with code 2",
			},
			{
				Command:   `cd E:\repo; python -c "import yaml,sys; d=yaml.safe_load(open('.github/workflows/ci.yml',encoding='utf-8')); steps=d['jobs']['build']['steps']; print('steps:',len(steps))"`,
				Succeeded: false,
				Summary:   "[stderr] Traceback (most recent call last):\n  File \"<string>\", line 1, in <module>\nKeyError: 'build'\ncommand exited with code 1",
			},
			{
				Command:   "cd E:\\repo; python -c \"\nimport yaml\nd=yaml.safe_load(open('.github/workflows/ci.yml',encoding='utf-8'))\ns=d['jobs']['build-and-test']['steps'][12]['run']\ns=s.replace('\\${{ runner.os }}','Windows')\nopen('_t13chk_step12.sh','w',encoding='utf-8').write(s)\n\" ; \"=== syntax check:\"; bash -n _t13chk_step12.sh; \"bash_n_exit=$LASTEXITCODE\"",
				Succeeded: false,
				Summary:   "[stderr] PowerShell exception: 使用“1”个参数调用“Create”时发生异常:“所在位置 行:5 字符: 18\n请在变量名称中使用 `{ 而不是 {。”\ncommand exited with code 1",
			},
			{
				Command:   `cd E:\repo; python _t13chk_dump.py; "=== bash -n:"; bash -n _t13chk_step12.sh; "bash_n_exit=$LASTEXITCODE"`,
				Succeeded: true,
				Summary:   "=== bash -n:\nbash_n_exit=0\ncommand exited with code 0",
			},
			{
				Command:   `cd E:\repo; (Get-Content _t13chk_step12.sh -Raw -Encoding UTF8).Replace('build-ci','_t13chk_nonexistent') | Set-Content _t13chk_step12_missing.sh -Encoding UTF8 -NoNewline; bash _t13chk_step12_missing.sh 2>&1 | Select-Object -Last 3; "missing_guard_exit=$LASTEXITCODE"`,
				Succeeded: false,
				Summary:   "missing _t13chk_nonexistent/Release/qmstamp_e2e_recognize.exe: the examples target did not build\nmissing_guard_exit=1\ncommand exited with code 1",
			},
			{
				Command:   `cd E:\repo; $s=(Get-Content _t13chk_step12.sh -Raw -Encoding UTF8).Replace('build-ci','_t13chk_nonexistent'); [System.IO.File]::WriteAllText("$PWD\_t13chk_step12_missing.sh", $s, (New-Object System.Text.UTF8Encoding $false)); bash _t13chk_step12_missing.sh 2>&1 | Select-Object -Last 3; "missing_guard_exit=$LASTEXITCODE"`,
				Succeeded: false,
				Summary:   "missing _t13chk_nonexistent/Release/qmstamp_e2e_recognize.exe: the examples target did not build\nmissing_guard_exit=1\ncommand exited with code 1",
			},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecPassed || errMsg != "" {
			t.Fatalf("got status=%q errMsg=%q, want passed with empty err", status, errMsg)
		}
	})

	t.Run("terminal convergence passes when a later substantive command succeeds after arbitrary intermediate failure", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{Command: `python -c "import foo; foo.probe()"`, Succeeded: false, Summary: "KeyError: 'x'\ncommand exited with code 1", seq: 1},
			{Command: `ctest --test-dir build -C Release --output-on-failure`, Succeeded: true, Summary: "100% tests passed\ncommand exited with code 0", seq: 2},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecPassed || errMsg != "" {
			t.Fatalf("got status=%q errMsg=%q, want passed after terminal convergence", status, errMsg)
		}
	})

	t.Run("terminal convergence handles PowerShell control-flow blocks with nested pipes and display filters", func(t *testing.T) {
		cmds := []CodingSubAgentCommandResult{
			{
				Command:   `cd E:\repo; $PSVersionTable.PSVersion.ToString(); [void][System.Management.Automation.Language.Parser]::ParseFile("E:\repo\scripts\build_windows.ps1", [ref]$null, [ref]$e); if ($e) { $e | ForEach-Object { $_.Message } } else { "PS1_PARSE_OK" }`,
				Succeeded: false,
				Summary:   "5.1.26100.10248\n[stderr] PowerShell exception: 无法将 [ref] 应用于不存在的变量。\ncommand exited with code 1",
				seq:       10,
			},
			{
				Command:   `cd E:\repo; $e = $null; [void][System.Management.Automation.Language.Parser]::ParseFile("E:\repo\scripts\build_windows.ps1", [ref]$null, [ref]$e); if ($e -and $e.Count -gt 0) { $e | ForEach-Object { $_.Message } } else { "PS1_PARSE_OK" }`,
				Succeeded: true,
				Summary:   "PS1_PARSE_OK\ncommand exited with code 0",
				seq:       11,
			},
			{
				Command:   `cd E:\repo; git status --porcelain -- README.md scripts 2>&1 | Select-Object -First 20; echo "---"; Get-ChildItem dist | Select-Object Name,Length,LastWriteTime`,
				Succeeded: true,
				Summary:   " M README.md\n---\ncommand exited with code 0",
				seq:       12,
			},
		}
		status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
		if status != TaskExecPassed || errMsg != "" {
			t.Fatalf("PowerShell Parser::ParseFile retry with nested pipe in if-block must converge: got status=%q errMsg=%q", status, errMsg)
		}

		// PowerShell top-level Where-Object/Sort-Object display filter pipeline preserves $LASTEXITCODE.
		filterPipe := []CodingSubAgentCommandResult{
			{Command: `ctest --test-dir build`, Succeeded: false, Summary: "failed\ncommand exited with code 1", seq: 1},
			{Command: `ctest --test-dir build 2>&1 | Where-Object { $_ -match "Passed|Failed" } | Sort-Object`, Succeeded: true, Summary: "100% tests passed\ncommand exited with code 0", seq: 2},
		}
		if status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", filterPipe); status != TaskExecPassed || errMsg != "" {
			t.Fatalf("PowerShell Where-Object/Sort-Object display pipe must converge: got status=%q errMsg=%q", status, errMsg)
		}

		// PowerShell hashtable expressions inside Select-Object must not split on inner `;`.
		hashtablePipe := []CodingSubAgentCommandResult{
			{Command: `ctest --test-dir build`, Succeeded: false, Summary: "failed\ncommand exited with code 1", seq: 1},
			{Command: `ctest --test-dir build 2>&1 | Select-Object @{N='line';E={$_}}`, Succeeded: true, Summary: "100% tests passed\ncommand exited with code 0", seq: 2},
		}
		if status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", hashtablePipe); status != TaskExecPassed || errMsg != "" {
			t.Fatalf("PowerShell hashtable expression in Select-Object pipe must converge: got status=%q errMsg=%q", status, errMsg)
		}

		// Quoted unbalanced paren or brace in an argument must not hide a top-level || fallback or non-PS pipe tail.
		for _, maskedCmd := range []string{
			`.\app.exe bench --msg "a(" || echo fallback`,
			`.\app.exe bench --msg "{unclosed" || echo fallback`,
			`.\app.exe bench | Select-String "{unclosed" | head -n 5`,
		} {
			quotedMasked := []CodingSubAgentCommandResult{
				{Command: `.\app.exe bench --prefill 32`, Succeeded: false, Summary: "unknown flag: --prefill", seq: 1},
				{Command: maskedCmd, Succeeded: true, Summary: "fallback", seq: 2},
			}
			if status, _ := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", quotedMasked); status != TaskExecFailed {
				t.Fatalf("quoted unbalanced delimiter (%s) must not mask top-level || or pipe tail: got status=%q, want failed", maskedCmd, status)
			}
		}
	})

	t.Run("housekeeping commands and expect_nonzero probes after terminal failure do not count as convergence", func(t *testing.T) {
		for _, tailCmd := range []string{
			`git status --short`,
			`git -C E:\repo status --short`,
			`git --no-pager diff --stat`,
			`Remove-Item _tmp.sh -Force`,
			`Get-ChildItem docs`,
			`echo done`,
			`"all done"`,
		} {
			cmds := []CodingSubAgentCommandResult{
				{Command: `cargo test`, Succeeded: false, Summary: "test failed\ncommand exited with code 1", seq: 1},
				{Command: tailCmd, Succeeded: true, Summary: "ok\ncommand exited with code 0", seq: 2},
			}
			status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", cmds)
			if status != TaskExecFailed {
				t.Fatalf("tail=%q got status=%q errMsg=%q, want failed", tailCmd, status, errMsg)
			}
		}

		// A passing expect_nonzero negative test after a failed build/test must not converge it.
		negTail := []CodingSubAgentCommandResult{
			{Command: `cargo test`, Succeeded: false, Summary: "test failed\ncommand exited with code 1", seq: 1},
			{Command: `bash guard_missing.sh`, Succeeded: true, ExpectNonZero: true, Summary: "missing binary\ncommand exited with code 1", seq: 2},
		}
		if status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", negTail); status != TaskExecFailed {
			t.Fatalf("expect_nonzero tail must not converge prior failure: got status=%q errMsg=%q", status, errMsg)
		}
	})

	t.Run("applyGateOffTerminalCommandOutcome does not hard-fail completed turns when quality gate is off", func(t *testing.T) {
		preEditOnly := []CodingSubAgentCommandResult{
			{Command: `cargo test`, Succeeded: false, Summary: "compile error", seq: 1},
			{Command: `cargo test`, Succeeded: true, Summary: "10 passed", seq: 5},
		}
		if status, errMsg := applyGateOffTerminalCommandOutcome(TaskExecPassed, "", "cargo test passed", preEditOnly, 3); status != TaskExecPassed || errMsg != "" {
			t.Fatalf("post-edit pass should succeed: got status=%q errMsg=%q", status, errMsg)
		}

		postEditShellFailure := []CodingSubAgentCommandResult{
			{Command: `cd E:\repo; [void][System.Management.Automation.Language.Parser]::ParseFile("scripts\build_windows.ps1", [ref]$null, [ref]$e)`, Succeeded: false, Summary: "[stderr] PowerShell exception: 无法将 [ref] 应用于不存在的变量。\ncommand exited with code 1", seq: 10},
		}
		if status, errMsg := applyGateOffTerminalCommandOutcome(TaskExecPassed, "", "updated README.md and verified build scripts", postEditShellFailure, 5); status != TaskExecPassed || errMsg != "" {
			t.Fatalf("gate-off must not hard-fail completed task on unresolved shell command: got status=%q errMsg=%q", status, errMsg)
		}

		// Even when an earlier command failed and a wrapper script later ran it,
		// gate-off must not fail the task via summary-claim heuristics (which belong
		// strictly to the opt-in quality gate).
		wrapperSummaryCase := []CodingSubAgentCommandResult{
			{Command: `cargo test`, Succeeded: false, Summary: "test failed", seq: 1},
			{Command: `powershell -File scripts/build_windows.ps1`, Succeeded: true, Summary: "all tests passed", seq: 2},
		}
		if status, errMsg := applyGateOffTerminalCommandOutcome(TaskExecPassed, "", "`cargo test` passed", wrapperSummaryCase, 0); status != TaskExecPassed || errMsg != "" {
			t.Fatalf("gate-off must not fail completed task via summary-claim heuristic: got status=%q errMsg=%q", status, errMsg)
		}

		// When the quality gate IS enabled, PowerShell semicolon compounds like
		// `cd repo; ctest ...` still cover claimed verification commands.
		psCompound := []CodingSubAgentCommandResult{
			{Command: `cd E:\repo; ctest --test-dir build`, Succeeded: true, Summary: "100% tests passed\ncommand exited with code 0", seq: 4},
		}
		if covered := subAgentClaimedVerificationCoveredByAuditedCompound("ctest --test-dir build", psCompound); len(covered) != 1 {
			t.Fatalf("PowerShell semicolon compound must cover claimed verifier: got %+v", covered)
		}
	})

	t.Run("keeps terminal failures, crashes, lone negative tests, and build failures hard", func(t *testing.T) {
		cases := []struct {
			name string
			cmds []CodingSubAgentCommandResult
		}{
			{
				name: "terminal python assertion stays hard",
				cmds: []CodingSubAgentCommandResult{
					{Command: `python -c "import json; d=json.load(open('out.json')); assert d['ok']"`, Succeeded: false, Summary: "AssertionError\ncommand exited with code 1"},
				},
			},
			{
				name: "unretried PowerShell parse exception stays hard",
				cmds: []CodingSubAgentCommandResult{
					{Command: `cd E:\repo; python -c "s='\${{ runner.os }}'"`, Succeeded: false, Summary: "[stderr] PowerShell exception: 使用“1”个参数调用“Create”时发生异常\ncommand exited with code 1"},
				},
			},
			{
				name: "lone negative test without any succeeding command stays hard",
				cmds: []CodingSubAgentCommandResult{
					{Command: `cd E:\repo; & build\app.exe --expect nonexistent; "mismatch_exit=$LASTEXITCODE"`, Succeeded: false, Summary: "mismatch_exit=1\ncommand exited with code 1"},
				},
			},
			{
				name: "crash with negative exit label stays hard",
				cmds: []CodingSubAgentCommandResult{
					{Command: `cd E:\repo; & build\app.exe --ok; "exit=$LASTEXITCODE"`, Succeeded: true, Summary: "ok\nexit=0"},
					{Command: `cd E:\repo; & build\app.exe --bad; "error_exit=$LASTEXITCODE"`, Succeeded: false, Summary: "panic: nil pointer dereference\nerror_exit=2"},
				},
			},
			{
				name: "build command with negative exit label stays hard",
				cmds: []CodingSubAgentCommandResult{
					{Command: `cd E:\repo; echo ok`, Succeeded: true, Summary: "ok"},
					{Command: `cd E:\repo; cmake --build build --config Release; "fail_exit=$LASTEXITCODE"`, Succeeded: false, Summary: "fail_exit=1\ncommand exited with code 1"},
				},
			},
			{
				name: "positive command with generic exit label stays hard",
				cmds: []CodingSubAgentCommandResult{
					{Command: `cd E:\repo; echo ok`, Succeeded: true, Summary: "ok"},
					{Command: `cd E:\repo; & build\app.exe --model foo.gguf; "ci_args_exit=$LASTEXITCODE"`, Succeeded: false, Summary: "ci_args_exit=1\nerror: model load failed\ncommand exited with code 1"},
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				status, errMsg := applyUnresolvedCommandFailureWhenGateOff(TaskExecPassed, "", tc.cmds)
				if status != TaskExecFailed {
					t.Fatalf("got status=%q errMsg=%q, want failed", status, errMsg)
				}
			})
		}
	})
}

func TestCodingCommandExpectNonZeroContract(t *testing.T) {
	exitErr := codingCommandExecutionResult{Kind: codingCommandResultExitError, ExitCode: 1, Text: "missing binary\ncommand exited with code 1"}
	if !exitErr.succeededForArgs("bash guard.sh", true) {
		t.Fatalf("expect_nonzero=true should treat non-zero exit as success")
	}
	okRes := codingCommandExecutionResult{Kind: codingCommandResultOK, ExitCode: 0, Text: "ok\ncommand exited with code 0"}
	if okRes.succeededForArgs("bash guard.sh", true) {
		t.Fatalf("expect_nonzero=true should treat exit 0 as failure")
	}
	if tr := okRes.toolResultForArgs("bash guard.sh", true); tr.Outcome != codingToolOutcomeFailed || !strings.Contains(tr.Text, "expect_nonzero=true") {
		t.Fatalf("unexpected toolResult for expect_nonzero=true exit 0: %+v", tr)
	}
	timeoutRes := codingCommandExecutionResult{Kind: codingCommandResultTimeout, ExitCode: -1, Text: "timed out"}
	if timeoutRes.toolOutcomeForArgs("bash guard.sh", true) != codingToolOutcomeTimeout {
		t.Fatalf("expect_nonzero=true must keep timeout as timeout")
	}

	// expect_nonzero commands must never satisfy positive verification gates,
	// resolve prior normal failures, or satisfy claimed verification evidence.
	negVerify := []CodingSubAgentCommandResult{
		{Command: `go test ./...`, Succeeded: true, ExpectNonZero: true, Summary: "FAIL\ncommand exited with code 1", seq: 5},
	}
	if st, _ := summarizeSubAgentVerification([]string{"main.go"}, negVerify, 1); st != codingSubAgentQualityMissing {
		t.Fatalf("expect_nonzero command must not pass verification gate: got %q", st)
	}
	priorFailThenNeg := []CodingSubAgentCommandResult{
		{Command: `go test ./...`, Succeeded: false, Summary: "FAIL\ncommand exited with code 1", seq: 2},
		{Command: `go test ./...`, Succeeded: true, ExpectNonZero: true, Summary: "FAIL\ncommand exited with code 1", seq: 3},
	}
	if unresolved := unresolvedFailedSubAgentCommands(priorFailThenNeg); len(unresolved) != 1 {
		t.Fatalf("expect_nonzero must not resolve prior normal failure: got %d unresolved", len(unresolved))
	}
	if lie := summarizeSubAgentClaimedVerificationFailureEvidence("go test ./... passed", priorFailThenNeg); lie == "" {
		t.Fatalf("expect_nonzero must not hide claimed verification failure")
	}
	compoundNegOnly := []CodingSubAgentCommandResult{
		{Command: `cd repo && go test ./...`, Succeeded: true, ExpectNonZero: true, Summary: "FAIL\ncommand exited with code 1", seq: 4},
	}
	if covered := subAgentClaimedVerificationCoveredByAuditedCompound("go test ./...", compoundNegOnly); len(covered) != 0 {
		t.Fatalf("expect_nonzero compound command must not satisfy claimed verification evidence: %+v", covered)
	}

	cb := &codingSubAgentCallbacks{}
	cb.trackCommandResult(map[string]interface{}{
		"command":        "bash guard.sh",
		"expect_nonzero": "true",
	}, "missing\ncommand exited with code 1", true)
	if len(cb.commandsRun) != 1 || !cb.commandsRun[0].ExpectNonZero {
		t.Fatalf("trackCommandResult must parse stringified expect_nonzero=true: %+v", cb.commandsRun)
	}

	if !keepCodingSubAgentToolPropertyDescription("bash", "expect_nonzero") {
		t.Fatalf("compacted coding subagent bash schema must preserve expect_nonzero description")
	}
	foundBashSchemaDesc := false
	for _, def := range buildCodingToolDefinitionsFallback() {
		fn, _ := def["function"].(map[string]interface{})
		if fn["name"] != "bash" {
			continue
		}
		params, _ := fn["parameters"].(map[string]interface{})
		props, _ := params["properties"].(map[string]interface{})
		prop, _ := props["expect_nonzero"].(map[string]interface{})
		if desc, _ := prop["description"].(string); strings.TrimSpace(desc) != "" {
			foundBashSchemaDesc = true
		}
	}
	if !foundBashSchemaDesc {
		t.Fatalf("fallback coding subagent bash tool definition must expose expect_nonzero with description")
	}
	if _, rejected := rejectInvalidCodingSubAgentToolArgumentTypes("bash", map[string]interface{}{
		"command":        "echo hi",
		"expect_nonzero": []string{"bad"},
	}); !rejected {
		t.Fatalf("non-boolean expect_nonzero argument must be rejected by tool argument validator")
	}
	if _, rejected := rejectInvalidCodingSubAgentToolArgumentTypes("bash", map[string]interface{}{
		"command":        "echo hi",
		"expect_nonzero": true,
	}); rejected {
		t.Fatalf("boolean expect_nonzero=true must be accepted by tool argument validator")
	}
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
