package guiapp

// Local tools: bash, read_file, write_file, list_directory, send_file, send_to_im, open.
// These operate directly on the host machine without a coding session.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agent/filetool"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/archiveutil"
	"github.com/RapidAI/CodeClaw/corelib/database"
	"github.com/RapidAI/CodeClaw/corelib/imgconv"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

// toolArchive performs embedded, pure-Go archive work. Unsupported formats
// return a structured fallback plan; this handler never starts an external
// program itself.
func (h *IMMessageHandler) toolArchive(args map[string]interface{}) string {
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return archiveToolJSON(archiveutil.Result{OK: false, Action: archiveutil.Action(stringVal(args, "action")), Code: archiveutil.CodeInvalidArgument, Message: "archive runtime owner is missing; isolated runtime will not fall back to desktop working directory"})
	}
	action := archiveutil.Action(stringVal(args, "action"))
	request := archiveutil.Request{
		Action:         action,
		ConflictPolicy: stringVal(args, "conflict_policy"),
		RootMode:       stringVal(args, "root_mode"),
	}
	var err error
	if action == archiveutil.ActionInspect || action == archiveutil.ActionExtract || action == archiveutil.ActionExtractExternal {
		path := stringVal(args, "archive_path")
		if path == "" {
			return archiveToolJSON(archiveutil.Result{OK: false, Action: action, Code: archiveutil.CodeInvalidArgument, Message: "archive_path is required"})
		}
		request.ArchivePath, err = h.resolveFileToolPathForOwner(path, ownerID)
		if err != nil {
			return archiveToolJSON(archiveutil.Result{OK: false, Action: action, Code: archiveutil.CodeInvalidArgument, Message: err.Error()})
		}
		if (action == archiveutil.ActionExtract || action == archiveutil.ActionExtractExternal) && stringVal(args, "destination") != "" {
			request.Destination, err = h.resolveFileToolPathForOwner(stringVal(args, "destination"), ownerID)
			if err != nil {
				return archiveToolJSON(archiveutil.Result{OK: false, Action: action, Code: archiveutil.CodeInvalidArgument, Message: err.Error()})
			}
		}
		if action == archiveutil.ActionExtractExternal {
			// A model-supplied boolean is not authorization.  The execution
			// gateway injects a short-lived token only after the user accepts the
			// exact external-program request; consume it here so it cannot be
			// replayed for another archive or destination.
			request.AllowExternal = consumeArchiveExternalApproval(args)
			if !request.AllowExternal {
				return archiveToolJSON(archiveutil.Result{OK: false, Action: action, Code: archiveutil.CodeExternalApprovalRequired, Message: "external archive execution requires explicit user approval"})
			}
		}
	} else if action == archiveutil.ActionCreateZIP {
		paths := archiveToolStringSlice(args["source_paths"])
		if len(paths) == 0 {
			return archiveToolJSON(archiveutil.Result{OK: false, Action: action, Code: archiveutil.CodeInvalidArgument, Message: "source_paths is required"})
		}
		for _, path := range paths {
			resolved, resolveErr := h.resolveFileToolPathForOwner(path, ownerID)
			if resolveErr != nil {
				return archiveToolJSON(archiveutil.Result{OK: false, Action: action, Code: archiveutil.CodeInvalidArgument, Message: resolveErr.Error()})
			}
			request.SourcePaths = append(request.SourcePaths, resolved)
		}
		if stringVal(args, "output_path") == "" {
			return archiveToolJSON(archiveutil.Result{OK: false, Action: action, Code: archiveutil.CodeInvalidArgument, Message: "output_path is required"})
		}
		request.OutputPath, err = h.resolveFileToolPathForOwner(stringVal(args, "output_path"), ownerID)
		if err != nil {
			return archiveToolJSON(archiveutil.Result{OK: false, Action: action, Code: archiveutil.CodeInvalidArgument, Message: err.Error()})
		}
		request.BasePath, err = h.resolveFileToolPathForOwner("", ownerID)
		if err != nil {
			return archiveToolJSON(archiveutil.Result{OK: false, Action: action, Code: archiveutil.CodeInvalidArgument, Message: err.Error()})
		}
	}
	return archiveToolJSON(archiveutil.Run(request))
}

func archiveToolStringSlice(value interface{}) []string {
	switch values := value.(type) {
	case []string:
		return values
	case []interface{}:
		out := make([]string, 0, len(values))
		for _, value := range values {
			if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func archiveToolJSON(result archiveutil.Result) string {
	data, err := json.Marshal(result)
	if err != nil {
		return `{"ok":false,"code":"IO_ERROR","message":"could not encode archive result"}`
	}
	return string(data)
}

// hostProcedureDirArg is not a model parameter. A value in the tool JSON is
// dropped. The directory of this turn's host procedure travels on the
// execution context, which only the host can set.
const hostProcedureDirArg = "_host_procedure_dir"

type hostProcedureDirContextKey struct{}

func withHostProcedureDir(ctx context.Context, dir string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	dir = filepath.Clean(strings.TrimSpace(dir))
	if dir == "" || !filepath.IsAbs(dir) {
		return ctx
	}
	return context.WithValue(ctx, hostProcedureDirContextKey{}, dir)
}

func hostProcedureDirFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	dir, _ := ctx.Value(hostProcedureDirContextKey{}).(string)
	dir = filepath.Clean(strings.TrimSpace(dir))
	if dir == "" || !filepath.IsAbs(dir) {
		return ""
	}
	return dir
}

// A procedure command writes ${CLAUDE_SKILL_DIR}/scripts/... or {baseDir}.
// The optional suffix is the rest of that one path. Word boundary keeps
// $CLAUDE_SKILL_DIR_EXTRA intact.
var hostProcedureSkillDirPattern = regexp.MustCompile(`(?:\$\{CLAUDE_SKILL_DIR\}|\$CLAUDE_SKILL_DIR\b|\{baseDir\})([\\/][^\s"'|&;<>]+)?`)

// hostShellKind is the shell that will parse the bound command. toolBash on
// Windows is PowerShell. The semantic local shell is cmd.exe. A PowerShell
// assignment is a syntax error in cmd, and cmd treats a single-quoted path as
// literal quote characters.
type hostShellKind int

const (
	hostShellPOSIX hostShellKind = iota
	hostShellPowerShell
	hostShellCmd
)

func hostShellForBashTool() hostShellKind {
	if runtime.GOOS == "windows" {
		return hostShellPowerShell
	}
	return hostShellPOSIX
}

func hostShellForTrustedShell() hostShellKind {
	if runtime.GOOS == "windows" {
		return hostShellCmd
	}
	return hostShellPOSIX
}

// bindHostProcedureShellCommand substitutes the procedure's directory tokens
// and sets CLAUDE_SKILL_DIR in the shell that parses this command.
// ${CLAUDE_SKILL_DIR}/scripts is not an expansion in PowerShell or in cmd.
func bindHostProcedureShellCommand(command, skillDir string, shell hostShellKind) string {
	skillDir = filepath.Clean(strings.TrimSpace(skillDir))
	if command == "" || skillDir == "" || !filepath.IsAbs(skillDir) {
		return command
	}
	command = substituteHostProcedureSkillDir(command, skillDir, shell)
	switch shell {
	case hostShellPowerShell:
		return "$env:CLAUDE_SKILL_DIR = " + quotePowerShellArg(skillDir) + "; " + command
	case hostShellCmd:
		// set takes effect for the child started after &. Percent expansion of
		// the same line happens first, which is why the tokens are already
		// replaced with the path above.
		return `set "CLAUDE_SKILL_DIR=` + cmdSetValue(skillDir) + `" & ` + command
	default:
		return "export CLAUDE_SKILL_DIR=" + quotePOSIXArg(skillDir) + "; " + command
	}
}

func substituteHostProcedureSkillDir(command, skillDir string, shell hostShellKind) string {
	locs := hostProcedureSkillDirPattern.FindAllStringSubmatchIndex(command, -1)
	if len(locs) == 0 {
		return command
	}
	var b strings.Builder
	prev := 0
	for _, m := range locs {
		start, end := m[0], m[1]
		b.WriteString(command[prev:start])
		suffix := ""
		if len(m) >= 4 && m[2] >= 0 && m[3] >= 0 {
			suffix = command[m[2]:m[3]]
		}
		full := skillDir
		if rel := strings.TrimLeft(suffix, `/\`); rel != "" {
			full = filepath.Join(skillDir, filepath.FromSlash(rel))
		}
		// The token is the procedure directory. A suffix that climbs out of
		// that directory stays literal, the same boundary read_file enforces
		// by rejecting the call.
		abs, absErr := filepath.Abs(full)
		if absErr != nil || !hostProcedureTreeContains(skillDir, abs) {
			b.WriteString(command[start:end])
			prev = end
			continue
		}
		full = abs
		alreadyQuoted := start > 0 && (command[start-1] == '"' || command[start-1] == '\'')
		if alreadyQuoted {
			b.WriteString(full)
		} else {
			b.WriteString(quoteHostShellArg(full, shell))
		}
		prev = end
	}
	b.WriteString(command[prev:])
	return b.String()
}

func quoteHostShellArg(s string, shell hostShellKind) string {
	switch shell {
	case hostShellPowerShell:
		return quotePowerShellArg(s)
	case hostShellCmd:
		return quoteCmdArg(s)
	default:
		return quotePOSIXArg(s)
	}
}

func quotePowerShellArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'$`!&|;<>()[]{}") && !strings.Contains(s, "\n") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func quotePOSIXArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'$`!&|;<>()[]{}") && !strings.Contains(s, "\n") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func quoteCmdArg(s string) string {
	s = strings.ReplaceAll(s, "%", "%%")
	if s != "" && !strings.ContainsAny(s, " \t\"&|<>^!") && !strings.Contains(s, "\n") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func cmdSetValue(dir string) string {
	return strings.ReplaceAll(strings.ReplaceAll(dir, "%", "%%"), `"`, `""`)
}

func (h *IMMessageHandler) toolBash(execCtx context.Context, args map[string]interface{}, onProgress coretool.ProgressCallback) string {
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "bash failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	command, _ := args["command"].(string)
	if command == "" {
		return "缺少 command 参数"
	}
	// The JSON field is never the directory. A caller that did not put the
	// host procedure on the context runs the command unchanged.
	delete(args, hostProcedureDirArg)
	skillDir := hostProcedureDirFromContext(execCtx)
	if skillDir != "" {
		command = bindHostProcedureShellCommand(command, skillDir, hostShellForBashTool())
	}
	if err := repoMaintRejectShell(h, ownerID, stringVal(args, "working_dir"), command); err != nil {
		return err.Error()
	}
	background, _ := args["background"].(bool)

	if rejection, rejected := coretool.RejectRawSSHCommand(command); rejected {
		return rejection
	}
	if rejection, rejected := coretool.RejectShellDatabaseCLI(command); rejected {
		return rejection
	}
	if rejection, rejected := coretool.RejectBroadBrowserKillCommand(command); rejected {
		return rejection
	}
	if rejection, rejected := coretool.RejectShellBrowserAutomationCommand(command); rejected {
		return rejection
	}
	if rejection, rejected := coretool.RejectBrowserSideEffectHTTPCommand(command); rejected {
		return rejection
	}

	// --- Auto-spill: if command is oversized, write it to a temp script and
	// execute that file instead. This is transparent to the LLM.
	var autoSpillTempFile string
	if len([]rune(command)) > maxAgentLoopInlineBashCommandRunes {
		workDir := h.resolveToolWorkDirForOwner(stringVal(args, "working_dir"), ownerID)
		var result *autoSpillResult
		var err error
		if bashCommandIsAutoSpillable(command) {
			result, err = autoSpillPythonScript(command, workDir)
		} else {
			result, err = autoSpillShellScript(command, workDir)
		}
		if err == nil {
			log.Printf("[bash-auto-spill] rewrote oversized bash command (%d runes) to temp script: %s", len([]rune(command)), result.Command)
			autoSpillTempFile = result.TempFile
			command = result.Command
			if result.TempFile != "" {
				if background {
					// Background tasks run asynchronously — append shell cleanup so the temp
					// file is removed after python finishes, regardless of exit code.
					cleanupCmd := shellRemoveCommand(result.TempFile)
					command = command + "; " + cleanupCmd
				} else {
					// Synchronous execution — defer cleanup after toolBash returns.
					defer os.Remove(result.TempFile)
				}
			}
		} else {
			log.Printf("[bash-auto-spill] failed to spill oversized command: %v", err)
			return fmt.Sprintf("[error] bash command is too large and could not be written to a temporary script: %v", err)
		}
	}

	// --- Background mode: submit to LocalBackgroundTaskManager ---
	if background {
		return h.toolBashBackgroundForOwner(command, stringVal(args, "working_dir"), stringVal(args, "task_role"), ownerID)
	}

	timeout := resolveBashTimeout(args, command)

	workDir := h.resolveToolWorkDirForOwner(stringVal(args, "working_dir"), ownerID)

	renewing := backgroundTaskRenews(execCtx)
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if renewing {
		ctx = execCtx
		if ctx == nil {
			ctx = context.Background()
		}
		cancel = func() {}
	} else {
		ctx, cancel = context.WithTimeout(execCtx, time.Duration(timeout)*time.Second)
	}
	defer cancel()

	var shellName string
	var shellArgs []string
	if runtime.GOOS == "windows" {
		psPath, err := coretool.ResolveWindowsPowerShell()
		if err != nil {
			return fmt.Sprintf("[错误] 无法找到 PowerShell: %v。请确认系统 PATH 包含 PowerShell 路径，或安装 PowerShell 7 (https://aka.ms/powershell)", err)
		}
		shellName = psPath
		// Prepend UTF-8 OutputEncoding to prevent GBK mojibake on Chinese Windows.
		shellArgs = []string{"-NoProfile", "-NonInteractive", "-Command",
			"[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; " + command}
	} else {
		shellName = "bash"
		shellArgs = []string{"-c", command}
	}

	cmd := exec.Command(shellName, shellArgs...)
	cmd.Dir = workDir
	// Force UTF-8 encoding for subprocess I/O on Windows to prevent
	// GBK/CP936 mojibake when commands output non-ASCII text, and repair the
	// command PATH the way the coding bash does: a machine whose PATH lacks
	// the Go install must not fail `go build` in the general assistant too.
	// The CLAUDE_SKILL_DIR append below stays after the augmentation.
	cmd.Env = coretool.AugmentCommandEnv(coretool.AppendNoWindowEnv(coretool.AppendUTF8Env(os.Environ())))
	if skillDir != "" {
		cmd.Env = append(cmd.Env, "CLAUDE_SKILL_DIR="+skillDir)
	}
	var stdout, stderr bytes.Buffer
	var renewClock *coretool.ProgressClock
	if renewing {
		renewClock = &coretool.ProgressClock{}
		cmd.Stdout = renewClock.Writer(coretool.CaptureLimitWriter(&stdout, 0))
		cmd.Stderr = renewClock.Writer(coretool.CaptureLimitWriter(&stderr, 0))
	} else {
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
	}
	hideCommandWindow(cmd)
	coretool.PrepareCommandForTreeKill(cmd)

	// Early exit if already cancelled — avoid spawning a process just to kill it.
	if execCtx.Err() != nil {
		return "[取消] 命令已被用户取消"
	}

	// Start the command and send periodic heartbeats for long-running ops.
	err := cmd.Start()
	if err != nil {
		return fmt.Sprintf("[错误] 命令启动失败: %v", err)
	}

	if renewing {
		// The "命令仍在执行中" heartbeat is not progress. Renewal follows
		// output and process-tree CPU, and reports that with its own line.
		err = coretool.WaitCommandRenewing(ctx, cmd, backgroundRenewOptions(time.Duration(timeout)*time.Second, renewClock, onProgress))
	} else {
		// Heartbeat goroutine: send progress every 30s while the command runs.
		done := make(chan struct{})
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			elapsed := 0
			for {
				select {
				case <-ticker.C:
					elapsed += 30
					// Truncate command for display.
					displayCmd := command
					if len(displayCmd) > 60 {
						displayCmd = displayCmd[:60] + "…"
					}
					if onProgress != nil {
						onProgress(fmt.Sprintf("命令仍在执行中（已 %ds）: %s", elapsed, displayCmd))
					}
				case <-done:
					return
				}
			}
		}()

		err = coretool.WaitCommandWithContext(ctx, cmd)
		close(done)
	}

	var b strings.Builder
	if stdout.Len() > 0 {
		out := stdout.String()
		if len(out) > 8192 {
			out = out[:8192] + "\n... (输出已截断)"
		}
		b.WriteString(out)
	}
	if stderr.Len() > 0 {
		errOut := stderr.String()
		if len(errOut) > 4096 {
			errOut = errOut[:4096] + "\n... (错误输出已截断)"
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("[stderr] ")
		b.WriteString(errOut)
	}

	if err != nil {
		var stall *coretool.CommandStallError
		if errors.As(err, &stall) {
			log.Printf("[background-task] stall quiet=%s", stall.Quiet.Round(time.Second))
			b.WriteString(fmt.Sprintf("\n[错误] 命令已卡住（连续 %s 没有新的输出或进程活动），已停止", stall.Quiet.Round(time.Second)))
		} else if ctx.Err() == context.DeadlineExceeded {
			if renewing {
				b.WriteString("\n[错误] 调用方时限已到，命令已停止")
			} else {
				b.WriteString(fmt.Sprintf("\n[错误] 命令超时（%d 秒）", timeout))
			}
		} else if execCtx != nil && execCtx.Err() == context.Canceled {
			b.WriteString("\n[取消] 命令已被用户取消并终止")
		} else {
			b.WriteString(fmt.Sprintf("\n[错误] 退出码: %v", err))
		}
	}

	if b.Len() == 0 {
		return "(命令执行完成，无输出)"
	}
	output := b.String()
	// Scrub auto-spill temp file path from output (e.g. Python tracebacks)
	// to prevent LLM from trying to read/edit the already-deleted temp file.
	if autoSpillTempFile != "" {
		output = strings.ReplaceAll(output, autoSpillTempFile, "<inline-script>")
		output = strings.ReplaceAll(output, filepath.ToSlash(autoSpillTempFile), "<inline-script>")
	}
	return output
}

func resolveFileToolPath(path string) (string, error) {
	return resolveFileToolPathWithBase(path, func() string {
		// Use EffectiveWorkspaceDir as fallback, NOT os.Getwd() which is the
		// maclaw installation directory on Windows. CodingSubAgent tools always
		// pass absolute paths (via withProjectRelativePath wrapper), but this
		// fallback protects against regressions if the wrapper is omitted.
		return corelib.EffectiveWorkspaceDir()
	})
}

func resolveFileToolPathWithBase(path string, baseResolver coretool.PathResolver) (string, error) {
	return coretool.ResolveFileToolPath(path, baseResolver)
}

func (h *IMMessageHandler) resolveFileToolPathForOwner(path, ownerID string) (string, error) {
	if binding := assistantBindingForUserID(ownerID); binding != nil {
		resolved, err := resolveFileToolPathWithBase(path, func() string {
			if workDir := strings.TrimSpace(binding.WorkingDirectory); workDir != "" {
				return workDir
			}
			return corelib.EffectiveWorkspaceDir()
		})
		if err != nil {
			return "", err
		}
		if err := validateAssistantBindingFilePath(resolved, binding); err != nil {
			return "", err
		}
		return resolved, nil
	}
	if err := repoMaintRejectOutside(h, ownerID, path); err != nil {
		return "", err
	}
	resolved, err := resolveFileToolPathWithBase(path, func() string {
		if dir := h.projectTabWorkDirForOwner(ownerID); dir != "" {
			return dir
		}
		if dir := trustedPrincipalBoundWorkspace(h, ownerID); dir != "" {
			return dir
		}
		if h == nil || h.app == nil {
			if wd, err := os.Getwd(); err == nil {
				return wd
			}
		}
		// Fall back to EffectiveWorkspaceDir, NOT os.Getwd() which is the
		// maclaw installation directory on Windows.
		return corelib.EffectiveWorkspaceDir()
	})
	if err != nil {
		return "", err
	}
	// An absolute path inside a directory another live session holds stays on
	// that shared tree. A stale full-file write is rejected by the file tool.
	if task := projectPathFromUserID(ownerID); task != "" && h != nil && h.app != nil {
		if _, active, _ := h.app.repoMaintGuardForOwner(ownerID); !active {
			resolved = h.app.exclusiveWorkRoot(task, resolved)
		}
	}
	return resolved, nil
}

// validateAssistantBindingFilePath keeps a bot profile from escaping its
// configured filesystem boundary through an absolute tool argument. Prompt
// instructions are useful context but are not a security control; this check
// is performed after relative paths have been resolved against the profile
// working directory.
func validateAssistantBindingFilePath(path string, binding *agent.AssistantBinding) error {
	if binding == nil || strings.TrimSpace(binding.BotProfileID) == "" || binding.AllowAllDirectories {
		return nil
	}
	allowed := make([]string, 0, 1+len(binding.AllowedDirectories)+len(binding.DocumentDirectories))
	if workDir := strings.TrimSpace(binding.WorkingDirectory); workDir != "" {
		allowed = append(allowed, workDir)
	}
	allowed = append(allowed, binding.AllowedDirectories...)
	allowed = append(allowed, binding.DocumentDirectories...)
	if len(allowed) == 0 {
		return fmt.Errorf("bot profile has no authorized local directories")
	}
	if _, err := IsWithinAllowedDirs(path, allowed); err != nil {
		return fmt.Errorf("bot profile path is outside its authorized directories: %w", err)
	}
	return nil
}

// projectPathFromUserID extracts the projectPath from a synthesized Project Tab
// userID (format: "desktop-user:{projectPath}"). Returns empty string if the
// userID is not a Project Tab userID.
func projectPathFromUserID(userID string) string {
	return projectPathFromSessionOwnerID(userID)
}

// trustedPrincipalBoundWorkspace resolves the workspace every semantic tool
// (write_file, bash, office write, ...) confines itself to. The invariant is
// total: any non-empty principal running in a live app context has a
// workspace, so a tool that is advertised to the model can never fail with
// "workspace unavailable". Resolution order:
//
//  1. a live bot-profile WorkingDirectory, which is an isolation boundary,
//  2. EffectiveWorkingDirForOwner — same directory as the tab chip, header
//     and turn prompt, including an expert tab that shows "默认" and follows
//     the main assistant directory (2026-09-20: 完全控制 still rejected
//     write_file to that advertised path because this function used a hidden
//     session-workspaces sandbox instead),
//  3. the project path carried by a desktop-user:<project> owner id,
//  4. a per-owner session-workspaces directory when the live app has no
//     displayed directory at all.
func trustedPrincipalBoundWorkspace(h *IMMessageHandler, principalID string) string {
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return ""
	}
	if h != nil && h.app != nil {
		if dir, active, blocked := h.app.repoMaintGuardForOwner(principalID); active {
			if blocked {
				return ""
			}
			return dir
		}
	}
	if binding := assistantBindingForUserID(principalID); binding != nil {
		if dir := strings.TrimSpace(binding.WorkingDirectory); dir != "" {
			return normalizeProjectSessionPath(dir)
		}
	}
	if h != nil && h.app != nil {
		if dir := strings.TrimSpace(h.app.EffectiveWorkingDirForOwner(principalID)); dir != "" {
			return dir
		}
	}
	if dir := strings.TrimSpace(projectPathFromUserID(principalID)); dir != "" {
		return dir
	}
	return trustedOwnerSessionWorkspace(h, principalID)
}

// trustedOwnerSessionWorkspace provisions the last-resort workspace when
// EffectiveWorkingDirForOwner is empty (no live App, or no displayed
// directory). 2026-09-15: expert sessions previously resolved nothing and
// every workspace tool failed with trusted_file_write_path_unavailable.
// An empty principal or an unprovisionable directory stays "unavailable"
// rather than silently falling back to a shared location.
func trustedOwnerSessionWorkspace(h *IMMessageHandler, principalID string) string {
	principalID = strings.TrimSpace(principalID)
	if h == nil || h.app == nil || principalID == "" {
		return ""
	}
	dir := filepath.Join(h.app.getMaclawBaseDir(), "session-workspaces", trustedOwnerWorkspaceDirName(principalID))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	return dir
}

// trustedOwnerWorkspaceDirName maps an owner id to a safe, unique directory
// name. Owner ids contain characters that are illegal in Windows file names
// (notably ':'), so every run outside [A-Za-z0-9._-] collapses to '_' and a
// stable FNV-1a suffix keeps distinct ids ("a:b" vs "a_b") from colliding.
func trustedOwnerWorkspaceDirName(principalID string) string {
	var b strings.Builder
	b.Grow(len(principalID) + 9)
	for _, r := range principalID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	sum := fnv.New32a()
	_, _ = sum.Write([]byte(principalID))
	fmt.Fprintf(&b, "_%08x", sum.Sum32())
	return b.String()
}

func (h *IMMessageHandler) executionProjectPathForOwner(ownerID string) string {
	if h != nil && h.app != nil {
		if dir, active, blocked := h.app.repoMaintGuardForOwner(ownerID); active {
			if blocked {
				return ""
			}
			return dir
		}
	}
	// Only project-tab owners have an execution project path. Local sessions
	// return "" here so callers do not confuse desktop workspace with a project.
	if projectPathFromUserID(ownerID) == "" {
		return ""
	}
	if h != nil && h.app != nil {
		return h.app.EffectiveWorkingDirForOwner(ownerID)
	}
	return projectPathFromUserID(ownerID)
}

// projectTabWorkDir returns the execution working directory for the current
// Project Tab session owner (task workspace/ or bound project path).
// Returns empty string if not in a Project Tab context (local desktop tab).
func (h *IMMessageHandler) projectTabWorkDir() string {
	return h.projectTabWorkDirForOwner(h.currentRuntimeOrLegacyPolicyOwnerID())
}

func (h *IMMessageHandler) projectTabWorkDirForOwner(ownerID string) string {
	if h != nil && h.app != nil {
		if dir, active, blocked := h.app.repoMaintGuardForOwner(ownerID); active {
			if blocked {
				return ""
			}
			return dir
		}
	}
	if isACPAssistantSessionUserID(ownerID) {
		if h != nil && h.app != nil {
			if dir := strings.TrimSpace(h.app.EffectiveWorkingDirForOwner(ownerID)); dir != "" {
				return dir
			}
		}
		// ACP owners are isolation boundaries. Do not silently fall back to the
		// desktop workspace if their explicit session/new cwd is unavailable.
		return ""
	}
	rawProjectPath := projectPathFromUserID(ownerID)
	if rawProjectPath == "" {
		return ""
	}
	if h == nil {
		return rawProjectPath
	}

	// Managed tasks (…/data/tasks/<slug>-<id>): ordinary-agent tools run in
	// workspace/ (or a custom working_dir tag), never the metadata root that
	// only holds task.md. A coding workbench is not a sandbox: its work root
	// is the current working directory.
	if h.app != nil && h.app.isManagedRecentTaskWorkspacePath(rawProjectPath) {
		if h.app.projectPathIsLocalCodingWorkbench(rawProjectPath) {
			// Local coding never falls through to taskDir/workspace. A shared
			// root still belongs to the session already executing there.
			exec := strings.TrimSpace(h.app.codingWorkbenchLocalExecDirOrDesktop(rawProjectPath))
			if exec == "" {
				return ""
			}
			return h.app.exclusiveWorkRoot(rawProjectPath, exec)
		}
		if info, err := os.Stat(rawProjectPath); err != nil || !info.IsDir() {
			_ = h.ensureRecentTaskWorkspaceForProjectPath(rawProjectPath)
		}
		// An unbound task owner must use its own execution workspace.  Calling
		// EffectiveWorkingDirForOwner here would otherwise return the desktop
		// default for an owner with no tab-local override, making relative tool
		// paths (including read_document) escape the task workspace.
		exec := h.app.recentTaskExecutionProjectPath(rawProjectPath)
		if value, ok := h.app.assistantSessionWorkingDirs.Load(strings.TrimSpace(ownerID)); ok {
			if override, ok := value.(string); ok && strings.TrimSpace(override) != "" {
				exec = normalizeProjectSessionPath(override)
			}
		}
		if exec == "" {
			exec = filepath.Join(rawProjectPath, "workspace")
		}
		if info, err := os.Stat(exec); err != nil || !info.IsDir() {
			// Create workspace/ (and task.md) then re-check.
			_ = h.ensureRecentTaskWorkspaceForProjectPath(rawProjectPath)
			if info, err := os.Stat(exec); err != nil || !info.IsDir() {
				log.Printf("[projectTabWorkDir] managed task exec path missing owner=%q task=%q exec=%q", ownerID, rawProjectPath, exec)
			}
		}
		return h.app.exclusiveWorkRoot(rawProjectPath, exec)
	}

	// Non-managed project tab: prefer execution path, else raw project path.
	projectPath := h.executionProjectPathForOwner(ownerID)
	if projectPath == "" {
		projectPath = rawProjectPath
	}
	if info, err := os.Stat(projectPath); err == nil && info.IsDir() {
		return projectPath
	}
	// Project-tab owners are isolation boundaries. Never fall back to home or
	// the default workspace when the bound project path is invalid.
	log.Printf("[projectTabWorkDir] invalid project path %q for owner=%q; using missing path so tool fails closed", projectPath, ownerID)
	return projectPath
}

func (h *IMMessageHandler) ensureRecentTaskWorkspaceForProjectPath(projectPath string) bool {
	projectPath = strings.TrimSpace(projectPath)
	if projectPath == "" || !filepath.IsAbs(projectPath) {
		return false
	}
	if h == nil || h.app == nil || !h.app.isManagedRecentTaskWorkspacePath(projectPath) {
		return false
	}
	// If caller passed workspace/ subdir, repair the task root (parent).
	taskRoot := projectPath
	if base := filepath.Base(projectPath); strings.EqualFold(base, "workspace") {
		if parent := filepath.Dir(projectPath); h.app.isManagedRecentTaskWorkspacePath(parent) {
			taskRoot = parent
		}
	}
	if err := os.MkdirAll(taskRoot, 0o755); err != nil {
		log.Printf("[projectTabWorkDir] repair managed task workspace failed path=%q err=%v", taskRoot, err)
		return false
	}
	if err := ensureManagedTaskWorkspaceDir(taskRoot, lastPathComponent(taskRoot), ""); err != nil {
		log.Printf("[projectTabWorkDir] prepare workspace/ failed path=%q err=%v", taskRoot, err)
	}
	taskFile := filepath.Join(taskRoot, "task.md")
	if _, err := os.Stat(taskFile); os.IsNotExist(err) {
		content := fmt.Sprintf("# %s\n\nRecovered task workspace.\nProject path: %s\n", lastPathComponent(taskRoot), taskRoot)
		if writeErr := os.WriteFile(taskFile, []byte(content), 0o644); writeErr != nil {
			log.Printf("[projectTabWorkDir] repair managed task task.md failed path=%q err=%v", taskFile, writeErr)
		}
	}
	log.Printf("[projectTabWorkDir] repaired managed task workspace path=%q", taskRoot)
	return true
}

// resolveToolWorkDir resolves the working directory for tool execution.
// When an explicit working_dir is provided, it is resolved normally.
// When empty, Project Tab owners use the bound project path, then the same
// directory semantic writes confine themselves to.
func (h *IMMessageHandler) resolveToolWorkDir(workingDir string) string {
	return h.resolveToolWorkDirForOwner(workingDir, h.currentRuntimeOrLegacyPolicyOwnerID())
}

func (h *IMMessageHandler) resolveToolWorkDirForOwner(workingDir, ownerID string) string {
	if dir, active := repoMaintToolDir(h, ownerID, workingDir); active {
		return dir
	}
	if binding := assistantBindingForUserID(ownerID); binding != nil && strings.TrimSpace(binding.WorkingDirectory) != "" {
		// A configured bot directory is an isolation boundary. An explicit path
		// is still resolved relative to that directory; the group permission
		// execution gate performs the containment check where applicable.
		if workingDir != "" {
			if filepath.IsAbs(workingDir) {
				return filepath.Clean(workingDir)
			}
			return filepath.Join(strings.TrimSpace(binding.WorkingDirectory), workingDir)
		}
		return filepath.Clean(strings.TrimSpace(binding.WorkingDirectory))
	}
	if workingDir != "" {
		resolved := resolvePath(workingDir)
		if task := projectPathFromUserID(ownerID); h != nil && h.app != nil && task != "" {
			return h.app.exclusiveWorkRoot(task, resolved)
		}
		return resolved
	}
	// Project Tab: use projectPath as default working directory.
	if dir := h.projectTabWorkDirForOwner(ownerID); dir != "" {
		return dir
	}
	// Same directory write_file/bash/office confine themselves to, including
	// an expert tab that follows the main assistant directory or a private
	// override. resolvePath("") is only the last resort when that is empty.
	if dir := trustedPrincipalBoundWorkspace(h, ownerID); dir != "" {
		return dir
	}
	return resolvePath("")
}

func (h *IMMessageHandler) toolReadToolResult(args map[string]interface{}) string {
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "error: read_tool_result runtime owner is missing; isolated runtime will not fall back to desktop session"
	}
	if ownerID != "" {
		// The runtime owner is authoritative. Do not allow model-provided session
		// keys to escape the current conversation's handle namespace.
		args["session_key"] = ownerID
	}
	return agent.ToolReadToolResult(args)
}

// fileToolOutputLang maps the interface language onto filetool's two-language
// contract ("zh" or "en"). Empty and Chinese tags keep the desktop Chinese
// default; other languages use the filetool English copy.
func fileToolOutputLang(lang string) string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if lang == "" || strings.HasPrefix(lang, "zh") {
		return "zh"
	}
	return "en"
}

func (h *IMMessageHandler) toolReadFile(args map[string]interface{}) string {
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "read_file failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	// Shared filetool core. Path resolution stays owner-scoped via the
	// injected closure; the output language follows the interface so the
	// model does not see Chinese framing in an English session.
	text, readErr := filetool.ReadFile(filetool.ReadDeps{
		ResolvePath: func(p string) (string, error) {
			return h.resolveFileToolPathForOwner(p, ownerID)
		},
		Lang:     fileToolOutputLang(h.imUILang()),
		MaxLines: readFileMaxLines,
	}, args)
	if readErr == nil {
		if p, _ := args["path"].(string); strings.TrimSpace(p) != "" {
			if abs, err := h.resolveFileToolPathForOwner(p, ownerID); err == nil {
				noteTaskFileRead(ownerID, abs)
			}
		}
	}
	return text
}

// taskFileReads remembers the bytes each task last read, keyed by owner and
// absolute path. A later write_file that finds different bytes is rejected
// once and shown the current content. The lock is not held across the task.
const taskFileReadsMaxEntries = 2048

type taskFileReadEntry struct {
	sum string
	at  time.Time
}

var (
	taskFileReadsMu sync.Mutex
	taskFileReads   = map[string]taskFileReadEntry{}
)

func storeTaskFileRead(key, sum string, now time.Time) {
	taskFileReadsMu.Lock()
	defer taskFileReadsMu.Unlock()
	if len(taskFileReads) >= taskFileReadsMaxEntries {
		// Drop entries older than a day first, then the oldest quarter, so a
		// long-lived process does not re-scan the whole map on every write.
		for k, ent := range taskFileReads {
			if k != key && now.Sub(ent.at) > 24*time.Hour {
				delete(taskFileReads, k)
			}
		}
		target := taskFileReadsMaxEntries - taskFileReadsMaxEntries/4
		for len(taskFileReads) >= target && len(taskFileReads) > 0 {
			oldestKey := ""
			var oldest time.Time
			for k, ent := range taskFileReads {
				if k == key {
					continue
				}
				if oldestKey == "" || ent.at.Before(oldest) {
					oldestKey, oldest = k, ent.at
				}
			}
			if oldestKey == "" {
				break
			}
			delete(taskFileReads, oldestKey)
		}
	}
	taskFileReads[key] = taskFileReadEntry{sum: sum, at: now}
}

func lookupTaskFileRead(key string) (string, bool) {
	taskFileReadsMu.Lock()
	ent, ok := taskFileReads[key]
	taskFileReadsMu.Unlock()
	return ent.sum, ok
}

func taskFileReadKey(owner, path string) string {
	return owner + "\x00" + filepath.Clean(path)
}

func fileContentSum(path string) (string, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

func noteTaskFileRead(owner, path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	sum, err := fileContentSum(path)
	if err != nil {
		return
	}
	storeTaskFileRead(taskFileReadKey(owner, path), sum, time.Now())
}

// taskFileReadStale reports that path's bytes differ from the content this
// task last read. On a mismatch the snapshot moves to the current bytes, so
// the following write is checked against the content just returned.
func taskFileReadStale(owner, path string) (stale bool, current string) {
	key := taskFileReadKey(owner, path)
	seen, ok := lookupTaskFileRead(key)
	if !ok {
		return false, ""
	}
	sum, err := fileContentSum(path)
	if err != nil || sum == seen {
		return false, ""
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return false, ""
	}
	storeTaskFileRead(key, sum, time.Now())
	const maxReturn = 32 << 10
	text := string(body)
	if len(text) > maxReturn {
		text = text[:maxReturn] + "\n…（其余已截断，请重新读取文件）"
	}
	return true, text
}

func (h *IMMessageHandler) taskFileChangedMessage(owner, path, current string) string {
	task := projectPathFromSessionOwnerID(owner)
	held := false
	if h != nil && h.app != nil && task != "" {
		if holder, _ := h.app.earlierLiveWorkRootHolder(task, filepath.Dir(path)); holder != "" {
			held = true
		}
	}
	if held {
		return path + " 刚被另一个任务写过，本任务按最新内容再改。\n" + current
	}
	return "文件与上次读到的内容不同，请按当前内容再改。\n" + path + "\n" + current
}

func (h *IMMessageHandler) toolWriteFile(args map[string]interface{}) string {
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "write_file failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	p, _ := args["path"].(string)
	content, ok := args["content"].(string)
	if p == "" {
		return "缺少 path 参数"
	}
	if !ok {
		return "缺少 content 参数"
	}
	if len(content) > writeFileMaxSize {
		return fmt.Sprintf("内容过大（%d 字节），最大允许 %d 字节", len(content), writeFileMaxSize)
	}
	mode := stringVal(args, "mode")
	p = workflowDocWritePath(p, args)

	absPath, err := h.resolveFileToolPathForOwner(p, ownerID)
	if err != nil {
		return err.Error()
	}
	if stale, current := taskFileReadStale(ownerID, absPath); stale {
		return h.taskFileChangedMessage(ownerID, absPath, current)
	}
	created := !localToolFileExists(absPath)
	original, hasOriginal := localToolCodePreviewOriginal(absPath)
	size, err := coretool.WriteTextFile(absPath, content, mode)
	if err != nil {
		if classifyLocalFileToolError(err).ReturnRawError() {
			return err.Error()
		}
		return fmt.Sprintf("写入失败: %s", err.Error())
	}
	noteTaskFileRead(ownerID, absPath)
	h.emitLocalToolCodeFilePreview(ownerID, absPath, created, original, hasOriginal)
	// Diagnostic: detect role-prefix hallucination in write_file content.
	// This is the path where Browser: hallucinations in tool call arguments
	// bypass all streaming filters and reach disk (and potentially the
	// workflow doc preview panel). Log for traceability.
	if browserDiagHasBrowserRolePrefix(content) {
		log.Printf("[browser-diag] CP_WriteFile: Browser: prefix detected in write_file content | path=%s content_len=%d", absPath, len(content))
	}
	resolvedMode, _ := coretool.NormalizeWriteModeKind(mode)
	if resolvedMode == coretool.WriteModeAppend {
		return fmt.Sprintf("已追加到 %s（当前 %d 字节）", absPath, size)
	}
	if content == "" {
		return fmt.Sprintf("已清空 %s（%d 字节）", absPath, size)
	}

	// Auto-convert SVG to PNG when an SVG file is written (overwrite mode only;
	// append to SVG mid-content would produce invalid SVG).
	result := fmt.Sprintf("已写入 %s（%d 字节）", absPath, size)
	if strings.HasSuffix(strings.ToLower(absPath), ".svg") && resolvedMode != coretool.WriteModeAppend {
		pngPath := strings.TrimSuffix(absPath, filepath.Ext(absPath)) + ".png"
		if convErr := imgconv.ConvertSVGToPNG(absPath, pngPath, 2000); convErr != nil {
			result += fmt.Sprintf("\nSVG→PNG 自动转换失败: %s", convErr.Error())
		} else {
			pngInfo, _ := os.Stat(pngPath)
			pngSize := int64(0)
			if pngInfo != nil {
				pngSize = pngInfo.Size()
			}
			result += fmt.Sprintf("\n已自动转换为 PNG: %s（%d 字节）", pngPath, pngSize)
		}
	}
	return result
}

func (h *IMMessageHandler) toolEditFile(args map[string]interface{}) string {
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "edit_file failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	p, _ := args["path"].(string)
	oldString, okOld := args["old_string"].(string)
	newString, okNew := args["new_string"].(string)
	if p == "" || !okOld || !okNew {
		return "缺少 path、old_string 或 new_string 参数"
	}
	absPath, err := h.resolveFileToolPathForOwner(p, ownerID)
	if err != nil {
		return err.Error()
	}
	original, hasOriginal := localToolCodePreviewOriginal(absPath)
	replaceAll, _ := args["replace_all"].(bool)
	requireUnique, _ := args["require_unique"].(bool)
	res, err := coretool.EditTextFileMode(absPath, oldString, newString, replaceAll, requireUnique)
	if err != nil {
		// A hunk that no longer matches because the file changed since this
		// task read it is the stale-content reply, not the bare miss. The
		// bare miss stays when the bytes are still the ones last read.
		if stale, current := taskFileReadStale(ownerID, absPath); stale {
			return h.taskFileChangedMessage(ownerID, absPath, current)
		}
		if classifyLocalFileToolError(err).ReturnRawError() {
			return err.Error()
		}
		return fmt.Sprintf("编辑失败: %s", err.Error())
	}
	noteTaskFileRead(ownerID, absPath)
	h.emitLocalToolCodeFilePreview(ownerID, absPath, false, original, hasOriginal)
	return fmt.Sprintf("已编辑 %s（替换 %d 处，当前 %d 字节）", res.Path, res.Count, res.Size)
}

func (h *IMMessageHandler) toolEditLines(args map[string]interface{}) string {
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "edit_lines failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	p, _ := args["path"].(string)
	if p == "" {
		return "缺少 path 参数"
	}
	absPath, err := h.resolveFileToolPathForOwner(p, ownerID)
	if err != nil {
		return err.Error()
	}
	original, hasOriginal := localToolCodePreviewOriginal(absPath)
	opStr, _ := args["operation"].(string)
	if opStr == "" {
		return "缺少 operation 参数（replace/insert/delete）"
	}
	op := coretool.EditLineOperation(opStr)

	startLine := 0
	if v, ok := args["start_line"].(float64); ok {
		startLine = int(v)
	} else if v, ok := args["start_line"].(int); ok {
		startLine = v
	}

	endLine := startLine
	if v, ok := args["end_line"].(float64); ok {
		endLine = int(v)
	} else if v, ok := args["end_line"].(int); ok {
		endLine = v
	}

	content, _ := args["content"].(string)

	res, err := coretool.EditFileByLine(absPath, op, startLine, endLine, content)
	if err != nil {
		return fmt.Sprintf("行编辑失败: %s", err.Error())
	}
	h.emitLocalToolCodeFilePreview(ownerID, absPath, false, original, hasOriginal)

	// Return a few lines around the edit point so the LLM can verify.
	contextPreview := buildEditLineContext(absPath, startLine, res.TotalLines)

	return fmt.Sprintf("已编辑 %s（%s %d 行，当前共 %d 行，%d 字节）\n%s",
		res.Path, opStr, res.LinesChanged, res.TotalLines, res.Size, contextPreview)
}

// localToolCodePreviewProjectPath is the directory a file-write event is routed
// with. Project tabs already have one. An expert tab does not: its owner id
// carries an expert id, so executionProjectPathForOwner returns empty and the
// preview pane drops the event. The expert's bound workspace is the directory
// the frontend accepts as belonging to that task.
func localToolCodePreviewProjectPath(h *IMMessageHandler, ownerID string) string {
	if h == nil {
		return ""
	}
	if projectPath := h.executionProjectPathForOwner(ownerID); projectPath != "" {
		return projectPath
	}
	if expertIDFromUserID(ownerID) == "" || h.app == nil {
		return ""
	}
	return strings.TrimSpace(h.app.EffectiveWorkingDirForOwner(ownerID))
}

func (h *IMMessageHandler) emitLocalToolCodeFilePreview(ownerID, absPath string, created bool, original string, hasOriginal bool) {
	if h == nil || h.app == nil || h.app.codeEventEmitter == nil || strings.TrimSpace(absPath) == "" {
		return
	}
	projectPath := localToolCodePreviewProjectPath(h, ownerID)
	sessionID := localToolCodePreviewSessionID(ownerID)
	// Route with the tab/session project path when owner is a project session.
	routePath := codePreviewRouteProjectPath(ownerID, projectPath)
	// The LaTeX tab is identified by the task directory, while the file lives
	// in the working directory the template was exported into. Routing with
	// the working directory makes the pane drop a rewrite of that export.
	// A session that already names its paper keeps that directory. Asking for
	// the newest paper here would open this write on a different paper.
	newestPaper := ""
	if expertIDFromUserID(ownerID) == builtinLatexExpertID && projectPathFromExpertTaskUserID(ownerID) == "" && h.app != nil {
		newestPaper = h.app.resolveLatexExpertProjectPath(builtinLatexExpertID)
	}
	routePath = routeLatexFilePreview(ownerID, routePath, newestPaper)
	if hasOriginal {
		emitCodeFilePreviewForPath(h.app, sessionID, projectPath, routePath, absPath, created, true, original)
		return
	}
	emitCodeFilePreviewForPath(h.app, sessionID, projectPath, routePath, absPath, created, true)
}

// routeLatexFilePreview keeps a paper on the directory its session names.
// The newest-paper path is only for an expert session that has no task yet.
func routeLatexFilePreview(ownerID, routePath, newestPath string) string {
	if expertIDFromUserID(ownerID) != builtinLatexExpertID {
		return routePath
	}
	if projectPathFromExpertTaskUserID(ownerID) != "" {
		return routePath
	}
	if newest := strings.TrimSpace(newestPath); newest != "" {
		return newest
	}
	return routePath
}

func localToolCodePreviewSessionID(ownerID string) string {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return "local-tools"
	}
	return "local-tools:" + ownerID
}

func localToolFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func localToolCodePreviewOriginal(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxCodeFileSize {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil || !isCodePreviewTextContent(data) {
		return "", false
	}
	return string(data), true
}

// buildEditLineContext reads a few lines around the edit point from the file
// and formats them with line numbers, so the LLM can verify the edit.
func buildEditLineContext(path string, editLine, totalLines int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	// Show 3 lines before and after the edit point.
	start := editLine - 3
	if start < 1 {
		start = 1
	}
	end := editLine + 3
	if end > len(lines) {
		end = len(lines)
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("编辑区域预览（第 %d-%d 行）:\n", start, end))
	for i := start; i <= end && i <= len(lines); i++ {
		prefix := "  "
		if i == editLine {
			prefix = "→ "
		}
		b.WriteString(fmt.Sprintf("%s%4d | %s\n", prefix, i, lines[i-1]))
	}
	return b.String()
}

// buildAdaptiveReadResult 根据文件类型和大小自动决定返回内容。
// 小文件（≤200行）由调用方全量返回，此函数只处理大文件（>200行）。
// 策略：返回结构摘要（标题/函数签名/关键行）+ 预览，LLM 再用 start_line 精准读取。
func buildAdaptiveReadResult(lines []string, totalLines int, absPath string) string {
	return agent.BuildAdaptiveReadResult(lines, totalLines, absPath)
}

func canonicalizeLocalFileSearchToolName(name string) string {
	canonical, _, _ := agentruntime.CanonicalizeLocalFileSearchToolCall(name, nil)
	return canonical
}

func canonicalizeLocalFileSearchToolCall(name string, args map[string]interface{}) (string, map[string]interface{}, bool) {
	return agentruntime.CanonicalizeLocalFileSearchToolCall(name, args)
}

func canonicalizeLocalFileSearchToolCallJSON(name, argsJSON string) (string, string, bool) {
	return agentruntime.CanonicalizeLocalFileSearchToolCallJSON(name, argsJSON)
}

func (h *IMMessageHandler) toolGlobFiles(ctx context.Context, args map[string]interface{}) string {
	if ctx == nil {
		ctx = context.Background()
	}
	cloned := make(map[string]interface{}, len(args)+2)
	for k, v := range args {
		cloned[k] = v
	}
	args = cloned
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "Glob failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	_, rewrittenArgs, rewritten := canonicalizeLocalFileSearchToolCall("Glob", args)
	if rewritten && rewrittenArgs != nil {
		args = rewrittenArgs
	}
	absPath, err := h.resolveFileToolPathForOwner(agent.StringArg(args, "path"), ownerID)
	if err != nil {
		return err.Error()
	}
	args["path"] = absPath
	return agent.ToolGlobDetailedCtx(ctx, args).Text
}

// toolRipgrepFiles mirrors toolGlobFiles: same runtime-owner, canonicalization
// and path-resolution wiring, with the ripgrep search executor. The coding
// workbench surface already serves "ripgrep" through this same executor
// (coding_subagent.go executeToolWithOutcome); registering it here gives the
// name a canonical tool ID and a registry-backed dispatch identity without
// duplicating search logic.
func (h *IMMessageHandler) toolRipgrepFiles(ctx context.Context, args map[string]interface{}) string {
	if ctx == nil {
		ctx = context.Background()
	}
	cloned := make(map[string]interface{}, len(args)+2)
	for k, v := range args {
		cloned[k] = v
	}
	args = cloned
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "ripgrep failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	_, rewrittenArgs, rewritten := canonicalizeLocalFileSearchToolCall("ripgrep", args)
	if rewritten && rewrittenArgs != nil {
		args = rewrittenArgs
	}
	absPath, err := h.resolveFileToolPathForOwner(agent.StringArg(args, "path"), ownerID)
	if err != nil {
		return err.Error()
	}
	args["path"] = absPath
	return agent.ToolRipgrepDetailedCtx(ctx, args).Text
}

func (h *IMMessageHandler) toolListDirectory(args map[string]interface{}) string {
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "list_directory failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	text, _ := filetool.ListDirectory(filetool.ReadDeps{
		ResolvePath: func(p string) (string, error) {
			return h.resolveFileToolPathForOwner(p, ownerID)
		},
		Lang: fileToolOutputLang(h.imUILang()),
	}, args)
	return text
}

const sendFileMaxSize = 200 << 20 // 200 MB — large files are handled by plugin-level fallback (temp URL)

func (h *IMMessageHandler) toolSendFile(args map[string]interface{}) string {
	ownerID, hasRuntimeOwner := consumeRuntimePolicyOwnerIDFromToolArgsWithPresence(args)
	if hasRuntimeOwner && ownerID == "" {
		return "file delivery failed: runtime owner is missing; isolated runtime will not fall back to desktop working directory"
	}
	p, _ := args["path"].(string)
	if p == "" {
		return "缺少 path 参数"
	}
	absPath, err := h.resolveFileToolPathForOwner(p, ownerID)
	if err != nil {
		return err.Error()
	}
	if class, ok := database.ClassifiedExport(absPath); ok && database.BlocksExternalDelivery(class) {
		if applySendFileForwardArgs(args) {
			return "permission: classified database export cannot be uploaded to IM or the public network"
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("文件不存在或无法访问: %s", err.Error())
	}
	if info.IsDir() {
		return fmt.Sprintf("%s 是目录，不能作为文件发送", absPath)
	}
	if info.Size() > sendFileMaxSize {
		return fmt.Sprintf("文件过大（%d 字节），最大允许 %d 字节", info.Size(), sendFileMaxSize)
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return fmt.Sprintf("读取文件失败: %s", err.Error())
	}

	fileName, _ := args["file_name"].(string)
	if fileName == "" {
		fileName = filepath.Base(absPath)
	}
	fileName = workflowDocDeliveryFileNameWithFallbackExt(fileName, args, filepath.Ext(absPath))

	// Prefer display-name extension, then source path, then content sniff.
	// Screenshots often arrive as application/octet-stream without a reliable ext.
	mimeType := mime.TypeByExtension(filepath.Ext(fileName))
	if mimeType == "" {
		mimeType = mime.TypeByExtension(filepath.Ext(absPath))
	}
	if mimeType == "" || mimeType == "application/octet-stream" {
		if sniffed := http.DetectContentType(data); sniffed != "" && sniffed != "application/octet-stream" {
			// DetectContentType may append "; charset=utf-8" — keep the media type only.
			if semi := strings.IndexByte(sniffed, ';'); semi > 0 {
				sniffed = strings.TrimSpace(sniffed[:semi])
			}
			mimeType = sniffed
		}
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	b64 := base64.StdEncoding.EncodeToString(data)

	// Structured control only: forward_to_im and/or destination enum.
	// No free-text keyword guessing on the user message.
	forwardIM := applySendFileForwardArgs(args)
	if forwardIM {
		targetFlag := agent.EncodeIMFileDeliveryTargetFlag(args)
		if msgFlag := workflowDocDeliveryMessagePayloadFlag(args); msgFlag != "" {
			if targetFlag != "" {
				return fmt.Sprintf("[file_base64|%s|%s|im|%s|%s]%s", fileName, mimeType, targetFlag, msgFlag, b64)
			}
			return fmt.Sprintf("[file_base64|%s|%s|im|%s]%s", fileName, mimeType, msgFlag, b64)
		}
		if targetFlag != "" {
			return fmt.Sprintf("[file_base64|%s|%s|im|%s]%s", fileName, mimeType, targetFlag, b64)
		}
		// Use | as delimiter; append |im flag so the interceptor knows to forward.
		return fmt.Sprintf("[file_base64|%s|%s|im]%s", fileName, mimeType, b64)
	}
	// Use | as delimiter to avoid conflicts with : in filenames or MIME types.
	return fmt.Sprintf("[file_base64|%s|%s]%s", fileName, mimeType, b64)
}

// toolSendToIM always delivers via IM (WeChat/Feishu/etc). Prefer this over
// send_file when the user asked to push a file off the desktop.
func (h *IMMessageHandler) toolSendToIM(args map[string]interface{}) string {
	if args == nil {
		args = map[string]interface{}{}
	}
	p, _ := args["path"].(string)
	if class, ok := database.ClassifiedExport(p); ok && database.BlocksExternalDelivery(class) {
		return "permission: classified database export cannot be uploaded to IM or the public network"
	}
	forceSendFileToIMArgs(args)
	return h.toolSendFile(args)
}

func (h *IMMessageHandler) toolOpen(args map[string]interface{}) string {
	target, _ := args["target"].(string)
	if target == "" {
		return "缺少 target 参数"
	}

	// Detect URLs (http, https, file, mailto, etc.)
	isURL := strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:")
	if !isURL {
		target = resolvePath(target)
		// Verify the path exists before attempting to open.
		if _, err := os.Stat(target); err != nil {
			return fmt.Sprintf("路径不存在或无法访问: %s", err.Error())
		}
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		// Use rundll32 url.dll,FileProtocolHandler — opens files/URLs with
		// the default handler without spawning a visible console window.
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	case "darwin":
		cmd = exec.Command("open", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Sprintf("打开失败: %s", err.Error())
	}

	// Don't wait for the process — it's a GUI application.
	go cmd.Wait()

	if isURL {
		return fmt.Sprintf("已用默认浏览器打开: %s", target)
	}
	return fmt.Sprintf("已用默认程序打开: %s", target)
}

// ---------------------------------------------------------------------------
// Memory Tools
// ---------------------------------------------------------------------------
