package guiapp

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// detectRemoteProjectVerifyCommand probes the remote project via SSH for a
// suitable verify command (go.mod / package.json / Cargo.toml / …).
func detectRemoteProjectVerifyCommand(h *IMMessageHandler, sessionID, projectDir string) string {
	if h == nil {
		return ""
	}
	sessionID = strings.TrimSpace(sessionID)
	projectDir = strings.TrimSpace(projectDir)
	if sessionID == "" || projectDir == "" {
		return ""
	}
	// Single remote probe: print the first matching marker.
	// shell: portable enough for Linux remote coding hosts.
	probe := fmt.Sprintf(
		`cd %s 2>/dev/null || exit 0; `+
			`if [ -f go.mod ]; then echo GO; `+
			`elif [ -f Cargo.toml ]; then echo CARGO; `+
			`elif [ -f package.json ]; then echo NODE; `+
			`elif [ -f pyproject.toml ] || [ -f setup.py ] || [ -f setup.cfg ] || [ -f requirements.txt ]; then echo PY; `+
			`elif [ -f Makefile ]; then echo MAKE; `+
			`elif [ -f CMakeLists.txt ]; then echo CMAKE; `+
			`else echo NONE; fi`,
		remoteShellQuote(projectDir),
	)
	out := h.sshExec(map[string]interface{}{
		"session_id":   sessionID,
		"command":      probe,
		"wait_seconds": float64(20),
	})
	marker := strings.ToUpper(extractRemoteProbeMarker(out))
	switch marker {
	case "GO":
		return "go build ./... && go vet ./..."
	case "CARGO":
		return "cargo check"
	case "NODE":
		// Prefer typecheck/build/lint if scripts exist — best-effort npm run.
		return detectRemoteNodeVerifyCommand(h, sessionID, projectDir)
	case "PY":
		return pythonRemoteVerifyCommand()
	case "MAKE":
		return "make -n check 2>/dev/null || make -n test 2>/dev/null || make -n build 2>/dev/null || true"
	case "CMAKE":
		return "cmake --build build 2>/dev/null || true"
	default:
		return ""
	}
}

func detectRemoteNodeVerifyCommand(h *IMMessageHandler, sessionID, projectDir string) string {
	probe := fmt.Sprintf(
		`cd %s 2>/dev/null || exit 0; `+
			`node -e "try{const s=require('./package.json').scripts||{}; if(s.typecheck)console.log('typecheck'); else if(s.build)console.log('build'); else if(s.lint)console.log('lint'); else if(s.test)console.log('test'); else console.log('none')}catch(e){console.log('none')}"`,
		remoteShellQuote(projectDir),
	)
	out := h.sshExec(map[string]interface{}{
		"session_id":   sessionID,
		"command":      probe,
		"wait_seconds": float64(20),
	})
	script := strings.ToLower(extractRemoteProbeMarker(out))
	switch script {
	case "typecheck", "build", "lint", "test":
		return "npm run " + script
	default:
		return ""
	}
}

func extractRemoteProbeMarker(sshOutput string) string {
	// Prefer last non-empty non-maclaw line.
	lines := strings.Split(sshOutput, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "[maclaw]") || strings.HasPrefix(line, "错误") {
			continue
		}
		// Take first token (GO, CARGO, typecheck, …).
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		// Keep original case for npm script names; callers upper/lower as needed.
		return fields[0]
	}
	return ""
}

// runCodingWorkbenchRemoteStepVerify runs project verification over SSH.
// An explicit /bg test has no task file boundary and verifies the whole project.
func runCodingWorkbenchRemoteStepVerify(
	h *IMMessageHandler,
	sessionID, projectDir string,
) (ok bool, cmd, output string, skipped bool) {
	return runCodingWorkbenchRemoteStepVerifyScoped(h, sessionID, projectDir, nil, false)
}

// runCodingWorkbenchRemoteStepVerifyForTask verifies only packages this task
// changed. Historical findings in other packages do not fail the step.
func runCodingWorkbenchRemoteStepVerifyForTask(
	h *IMMessageHandler,
	sessionID, projectDir string,
	taskFiles []string,
) (ok bool, cmd, output string, skipped bool) {
	return runCodingWorkbenchRemoteStepVerifyScoped(h, sessionID, projectDir, taskFiles, true)
}

func runCodingWorkbenchRemoteStepVerifyScoped(
	h *IMMessageHandler,
	sessionID, projectDir string,
	taskFiles []string,
	taskScoped bool,
) (ok bool, cmd, output string, skipped bool) {
	if h == nil {
		return true, "", "", true
	}
	sessionID = strings.TrimSpace(sessionID)
	projectDir = strings.TrimSpace(projectDir)
	if sessionID == "" || projectDir == "" {
		return true, "", "", true
	}
	cmd = detectRemoteProjectVerifyCommand(h, sessionID, projectDir)
	if strings.TrimSpace(cmd) == "" {
		return true, "", "", true
	}
	return runCodingWorkbenchRemoteStepVerifyScopedJudge(h, sessionID, projectDir, cmd, taskFiles, taskFiles, taskScoped)
}

// runCodingWorkbenchRemoteStepVerifyForRepair matches the local repair
// verify. The project command is scoped to the original task files, and a
// package the repair opened is typechecked with go build. Analyzer findings
// are judged against the original task files only.
func runCodingWorkbenchRemoteStepVerifyForRepair(h *IMMessageHandler, sessionID, projectDir string, commandFiles, judgeFiles []string) (ok bool, cmd, output string, skipped bool) {
	sessionID = strings.TrimSpace(sessionID)
	projectDir = strings.TrimSpace(projectDir)
	if h == nil || sessionID == "" || projectDir == "" {
		return true, "", "", true
	}
	cmd = detectRemoteProjectVerifyCommand(h, sessionID, projectDir)
	if strings.TrimSpace(cmd) == "" {
		return true, "", "", true
	}
	scoped, scopeSkip, scopeReason := repairGoVerifyCommand(cmd, projectDir, commandFiles, judgeFiles, remoteVerifyBuildOutDir)
	if scopeSkip {
		return true, "", scopeReason, true
	}
	return executeRemoteStepVerify(h, sessionID, projectDir, scoped, judgeFiles, true)
}

func runCodingWorkbenchRemoteStepVerifyScopedJudge(h *IMMessageHandler, sessionID, projectDir, cmd string, commandFiles, judgeFiles []string, taskScoped bool) (ok bool, outCmd, output string, skipped bool) {
	if taskScoped {
		// projectDir is on the remote host. Package paths still come from the
		// task's relative files; a missing local tree keeps the root module.
		scoped, scopeSkip, scopeReason := scopeGoVerifyToTaskAt(cmd, projectDir, commandFiles, remoteVerifyBuildOutDir)
		if scopeSkip {
			return true, "", scopeReason, true
		}
		cmd = scoped
	}
	return executeRemoteStepVerify(h, sessionID, projectDir, cmd, judgeFiles, taskScoped)
}

func executeRemoteStepVerify(h *IMMessageHandler, sessionID, projectDir, cmd string, taskFiles []string, taskScoped bool) (ok bool, outCmd, output string, skipped bool) {
	// Capture exit code in output so we can parse success without relying on
	// sshExec's soft success heuristics alone.
	wrapped := fmt.Sprintf(
		`cd %s && { %s ; }; echo "__MACLAW_VERIFY_EXIT:$?__"`,
		remoteShellQuote(projectDir),
		prepareRemoteStepVerifyCommand(cmd),
	)
	if extraEnv := h.resolveRemoteSessionVirtualRepositoryEnvVars(sessionID); len(extraEnv) > 0 {
		wrapped = wrapRemoteCommandWithExtraEnv(wrapped, extraEnv)
	}
	out := h.sshExec(map[string]interface{}{
		"session_id":   sessionID,
		"command":      wrapped,
		"wait_seconds": float64(180),
	})
	out = strings.TrimSpace(out)
	// The exit marker is at the end. Truncating first deletes it and a long
	// failing log then looks like success.
	if remoteCodingToolOutcome(out) != "success" && !strings.Contains(out, "__MACLAW_VERIFY_EXIT:") {
		return false, cmd, truncateVerifyOutput(out), false
	}
	exitCode := parseRemoteVerifyExitCode(out)
	clean := strings.TrimSpace(stripRemoteVerifyExitMarker(out))
	if clean == "" {
		clean = "(remote verify completed with no output)"
	}
	if exitCode != 0 {
		ok, cmd, clean, skipped = acceptTaskVerifyResult(false, cmd, clean, projectDir, taskFiles, taskScoped)
		if taskScoped && !ok {
			clean = promoteRelatedGoDiagnostics(clean, projectDir, taskFiles)
		}
		return ok, cmd, truncateVerifyOutput(clean), skipped
	}
	return true, cmd, truncateVerifyOutput(clean), false
}

func truncateVerifyOutput(out string) string {
	if utf8.RuneCountInString(out) > 2000 {
		return truncateRunesForSubAgent(out, 2000)
	}
	return out
}

func parseRemoteVerifyExitCode(out string) int {
	const marker = "__MACLAW_VERIFY_EXIT:"
	idx := strings.LastIndex(out, marker)
	if idx < 0 {
		// No marker: treat tool success as pass, else fail.
		if remoteCodingToolOutcome(out) == "success" {
			return 0
		}
		return 1
	}
	rest := out[idx+len(marker):]
	end := strings.IndexAny(rest, "_\n\r ")
	if end > 0 {
		rest = rest[:end]
	}
	rest = strings.Trim(rest, "_ \t")
	code := 1
	fmt.Sscanf(rest, "%d", &code)
	return code
}

func stripRemoteVerifyExitMarker(out string) string {
	const marker = "__MACLAW_VERIFY_EXIT:"
	idx := strings.LastIndex(out, marker)
	if idx < 0 {
		return out
	}
	// Drop the marker line.
	before := out[:idx]
	after := out[idx:]
	if nl := strings.IndexByte(after, '\n'); nl >= 0 {
		after = after[nl+1:]
	} else {
		after = ""
	}
	return strings.TrimSpace(before + after)
}
