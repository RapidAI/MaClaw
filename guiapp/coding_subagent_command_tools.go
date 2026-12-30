package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

type codingCommandResultKind string

const (
	codingCommandResultOK         codingCommandResultKind = "ok"
	codingCommandResultStartError codingCommandResultKind = "start_error"
	codingCommandResultExitError  codingCommandResultKind = "exit_error"
	codingCommandResultTimeout    codingCommandResultKind = "timeout"
	codingCommandResultCancelled  codingCommandResultKind = "cancelled"
	// codingCommandResultRunning means the process was still alive when both
	// the command budget and the caller wait ended. There is no exit code.
	codingCommandResultRunning codingCommandResultKind = "running"
)

type codingCommandExecutionResult struct {
	Text     string
	Kind     codingCommandResultKind
	ExitCode int
	// Stdout and Stderr are the command's own streams. Text is the joined,
	// truncated presentation the model reads; these two are what the command
	// actually printed, so a tool that has to present a result itself - the
	// git diff - can join them the shared way instead of the shell way.
	Stdout string
	Stderr string
}

// codingCommandStreams materializes the command's own streams on demand.
func codingCommandStreams(result codingCommandExecutionResult, keep bool, stdout, stderr bytes.Buffer) codingCommandExecutionResult {
	if !keep {
		return result
	}
	result.Stdout = stdout.String()
	result.Stderr = stderr.String()
	return result
}

func (r codingCommandExecutionResult) toolResult() codingToolExecutionResult {
	return codingToolExecutionResult{Text: r.Text, Outcome: r.toolOutcome(), Stdout: r.Stdout, Stderr: r.Stderr}
}

func (r codingCommandExecutionResult) toolResultForCommand(command string) codingToolExecutionResult {
	return r.toolResultForArgs(command, false)
}

func (r codingCommandExecutionResult) toolResultForArgs(command string, expectNonZero bool) codingToolExecutionResult {
	outcome := r.toolOutcomeForArgs(command, expectNonZero)
	text := r.Text
	if expectNonZero && r.Kind == codingCommandResultOK {
		text = strings.TrimSpace(text + "\nexpect_nonzero=true was set, but command exited with code 0")
	}
	return codingToolExecutionResult{Text: text, Outcome: outcome, Stdout: r.Stdout, Stderr: r.Stderr}
}

func (r codingCommandExecutionResult) succeeded() bool {
	return r.toolOutcome() == codingToolOutcomeSuccess
}

func (r codingCommandExecutionResult) succeededForCommand(command string) bool {
	return r.toolOutcomeForCommand(command) == codingToolOutcomeSuccess
}

func (r codingCommandExecutionResult) succeededForArgs(command string, expectNonZero bool) bool {
	return r.toolOutcomeForArgs(command, expectNonZero) == codingToolOutcomeSuccess
}

func (r codingCommandExecutionResult) toolOutcomeForCommand(command string) codingToolOutcome {
	return r.toolOutcomeForArgs(command, false)
}

func (r codingCommandExecutionResult) toolOutcomeForArgs(command string, expectNonZero bool) codingToolOutcome {
	if expectNonZero {
		switch r.Kind {
		case codingCommandResultExitError:
			return codingToolOutcomeSuccess
		case codingCommandResultOK:
			return codingToolOutcomeFailed
		default:
			return r.toolOutcome()
		}
	}
	switch r.Kind {
	case codingCommandResultExitError:
		if commandAllowsInformationalExitOne(command) && commandResultExitOneHasNoErrorOutput(r) {
			return codingToolOutcomeSuccess
		}
		return codingToolOutcomeFailed
	default:
		return r.toolOutcome()
	}
}

func (r codingCommandExecutionResult) toolOutcome() codingToolOutcome {
	outcome := codingToolOutcomeSuccess
	switch r.Kind {
	case codingCommandResultOK:
		outcome = codingToolOutcomeSuccess
	case codingCommandResultTimeout, codingCommandResultRunning:
		// A process that never exited did not pass. The result text says it
		// is still running; the outcome stays unfinished so a missing exit
		// is not recorded as a successful build.
		outcome = codingToolOutcomeTimeout
	case codingCommandResultCancelled:
		outcome = codingToolOutcomeFailed
	case codingCommandResultExitError:
		outcome = codingToolOutcomeFailed
	default:
		outcome = codingToolOutcomeFailed
	}
	return outcome
}

func commandResultExitOneHasNoErrorOutput(r codingCommandExecutionResult) bool {
	if r.ExitCode != 1 {
		return false
	}
	cleanText := strings.TrimSpace(stripCodingCommandExitStatus(r.Text))
	return !codingCommandOutputHasStderr(cleanText)
}

func codingCommandOutputHasStderr(text string) bool {
	text = strings.TrimSpace(text)
	return strings.HasPrefix(text, "[stderr]") || strings.Contains(text, "\n[stderr]")
}

func stripCodingCommandExitStatus(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	for _, marker := range []string{"\ncommand exited with code", "\r\ncommand exited with code"} {
		if idx := strings.Index(text, marker); idx >= 0 {
			return strings.TrimSpace(text[:idx])
		}
	}
	if strings.HasPrefix(text, "command exited with code") {
		return ""
	}
	return text
}

func commandAllowsInformationalExitOne(command string) bool {
	sawCommand := false
	for _, segment := range shellCommandSegments(strings.ToLower(strings.Join(strings.Fields(command), " "))) {
		segment = stripVerificationCommandPrefixes(segment)
		if len(segment) == 0 {
			continue
		}
		sawCommand = true
		if !commandSegmentAllowsInformationalExitOne(segment) {
			return false
		}
	}
	return sawCommand
}

func commandSegmentAllowsInformationalExitOne(segment []string) bool {
	if len(segment) == 0 {
		return false
	}
	cmd := commandNameBase(segment[0])
	args := segment[1:]
	switch cmd {
	case "rg", "ripgrep":
		return true
	case "grep", "findstr", "select-string":
		return true
	case "git":
		return gitCommandSubcommand(args) == "grep"
	}
	return false
}

func gitCommandSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := strings.ToLower(strings.TrimSpace(normalizeShellCommandToken(args[i])))
		if arg == "" {
			continue
		}
		switch arg {
		case "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--config-env":
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return arg
	}
	return ""
}

func executeCodingBash(args map[string]interface{}, onProgress coretool.ProgressCallback) codingCommandExecutionResult {
	return executeCodingBashWithContext(context.Background(), args, onProgress)
}

func executeCodingBashWithContext(parent context.Context, args map[string]interface{}, onProgress coretool.ProgressCallback) codingCommandExecutionResult {
	return runCodingBash(parent, args, onProgress, false)
}

// executeCodingBashCaptured runs a command through the audited shell and
// keeps the command's own stdout and stderr.
//
// Only a tool that presents the result itself - the git diff - needs them:
// it has to join them the shared way instead of the shell way. Every other
// command drops its raw output as soon as the joined text is built, so a
// large build log is not held twice.
func executeCodingBashCaptured(parent context.Context, args map[string]interface{}) codingCommandExecutionResult {
	return runCodingBash(parent, args, nil, true)
}

func runCodingBash(parent context.Context, args map[string]interface{}, onProgress coretool.ProgressCallback, keepStreams bool) codingCommandExecutionResult {
	command, _ := args["command"].(string)
	command = strings.TrimSpace(command)
	if command == "" {
		return codingCommandExecutionResult{Text: "missing command parameter", Kind: codingCommandResultStartError, ExitCode: -1}
	}

	timeout := resolveCodingCommandTimeout(args, command)
	workDir := ""
	if rawWorkDir := strings.TrimSpace(stringVal(args, "working_dir")); rawWorkDir != "" {
		workDir = resolvePath(rawWorkDir)
	}
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return codingCommandExecutionResult{Text: fmt.Sprintf("command cancelled before start: %v", err), Kind: codingCommandResultCancelled, ExitCode: -1}
	}

	var shellName string
	var shellArgs []string
	if runtime.GOOS == "windows" {
		shellName, shellArgs = windowsCodingBashInvocation(command)
	} else {
		shellName = "bash"
		shellArgs = []string{"-c", command}
	}

	cmd := newCodingShellCommand(shellName, shellArgs)
	cmd.Dir = workDir
	// codingCommandEnv's first call probes vcvars/MSVC and can take tens of
	// seconds. Resolve it before starting the command timer, otherwise that
	// one-time probe is charged to a short command and the first bash call of
	// a task times out without ever running.
	cmd.Env = mergeCodingExtraEnv(codingCommandEnv(), codingExtraEnvFromContext(parent))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	hideCommandWindow(cmd)
	coretool.PrepareCommandForTreeKill(cmd)
	if err := parent.Err(); err != nil {
		return codingCommandExecutionResult{Text: fmt.Sprintf("command cancelled before start: %v", err), Kind: codingCommandResultCancelled, ExitCode: -1}
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeout)*time.Second)
	defer cancel()

	if err := cmd.Start(); err != nil {
		return codingCommandExecutionResult{
			Text:     fmt.Sprintf("command start failed: %v", err),
			Kind:     codingCommandResultStartError,
			ExitCode: -1,
		}
	}

	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		elapsed := 0
		for {
			select {
			case <-ticker.C:
				elapsed += 30
				displayCmd := command
				if len(displayCmd) > 60 {
					displayCmd = displayCmd[:60] + "..."
				}
				if onProgress != nil {
					onProgress(fmt.Sprintf("command still running (%ds): %s", elapsed, displayCmd))
				}
			case <-done:
				return
			}
		}
	}()

	// ctx is only this command's budget. parent is the coding turn. A budget
	// that does not stop the process is not the command's result: cmake keeps
	// running, and the exit code arrives when the process actually exits.
	err := coretool.WaitCommandThrough(ctx, parent, cmd)
	close(done)

	stderrLimit := codingBashStderrLimit(command, args)
	output := formatCodingCommandOutputLimited(stdout.String(), stderr.String(), 8192, stderrLimit)
	if err == nil {
		output = codingEmptySearchOutput(command, output, 0)
		if output == "" {
			output = "(command completed with no output)"
		}
		// Always surface the exit status, including success. Models habitually
		// append `; echo "exit=$LASTEXITCODE"` display tails to *see* the exit
		// code on success; those tails are classified as failure-suppressing
		// shell syntax by the coding quality audit and caused false failures
		// (2026-09-15 T1). A visible `exit code 0` removes the motivation.
		output = appendCodingCommandExitStatus(output, 0)
		return codingCommandStreams(codingCommandExecutionResult{Text: output, Kind: codingCommandResultOK, ExitCode: 0}, keepStreams, stdout, stderr)
	}
	// The budget context is already expired once a long command is followed
	// past it. Classify the wait error, not that expired context: a process
	// that exited 0 after the budget is a success, and a process that never
	// exited is not a timeout.
	var survived *coretool.CommandSurvivedContext
	if errors.As(err, &survived) {
		// A cancelled turn is a cancellation even when the process outlived
		// the stop request: the operator asked to stop, and the wait reports
		// that. The budget case is the one that says the command is still
		// running.
		if errors.Is(err, context.Canceled) {
			output = appendCodingCommandStatus(output, "command cancelled")
			return codingCommandStreams(codingCommandExecutionResult{Text: output, Kind: codingCommandResultCancelled, ExitCode: -1}, keepStreams, stdout, stderr)
		}
		output = appendCodingCommandStatus(output, "command is still running; its exit was not observed")
		return codingCommandStreams(codingCommandExecutionResult{Text: output, Kind: codingCommandResultRunning, ExitCode: -1}, keepStreams, stdout, stderr)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		output = appendCodingCommandStatus(output, fmt.Sprintf("command timed out after %d seconds", timeout))
		return codingCommandStreams(codingCommandExecutionResult{Text: output, Kind: codingCommandResultTimeout, ExitCode: -1}, keepStreams, stdout, stderr)
	}
	if errors.Is(err, context.Canceled) {
		output = appendCodingCommandStatus(output, "command cancelled")
		return codingCommandStreams(codingCommandExecutionResult{Text: output, Kind: codingCommandResultCancelled, ExitCode: -1}, keepStreams, stdout, stderr)
	}
	exitCode := -1
	if exitErr, ok := err.(*exec.ExitError); ok {
		exitCode = codingObservedExitCode(exitErr.ExitCode())
	}
	output = codingEmptySearchOutput(command, output, exitCode)
	output = appendCodingCommandExitStatus(output, exitCode)
	return codingCommandStreams(codingCommandExecutionResult{Text: output, Kind: codingCommandResultExitError, ExitCode: exitCode}, keepStreams, stdout, stderr)
}

// codingObservedExitCode is the status the shell itself shows.
// A Windows process status is a uint32. Go widens it to a positive int on
// amd64, so the shell's -1 arrives as 4294967295 and an NTSTATUS such as
// STATUS_ACCESS_VIOLATION (0xC0000005) arrives as 3221225477. cmd and
// PowerShell print the signed 32-bit value.
func codingObservedExitCode(code int) int {
	if runtime.GOOS != "windows" || code < 0 || uint64(code) > uint64(^uint32(0)) {
		return code
	}
	return int(int32(uint32(code)))
}

func windowsCodingBashInvocation(command string) (string, []string) {
	if adapted, ok := adaptWindowsUnixInspectCommand(command); ok {
		log.Printf("[coding-bash] adapted unix inspect for Windows: %s", truncateRunesV2(command, 160))
		// Stay on PowerShell. The generated script already has no && / ||,
		// and must not be re-parsed as cmd.exe or an MSVC recipe.
		wrappedPS := wrapCodingPowerShellCommand(adapted)
		return passthroughRuntimeProgram("powershell.exe"), []string{"-NoProfile", "-NonInteractive", "-Command",
			"[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; " + wrappedPS}
	}
	if adapted, ok := adaptWindowsPythonInspectCommand(command); ok {
		log.Printf("[coding-bash] adapted python inspect for Windows: %s", truncateRunesV2(command, 160))
		wrappedPS := wrapCodingPowerShellCommand(adapted)
		return passthroughRuntimeProgram("powershell.exe"), []string{"-NoProfile", "-NonInteractive", "-Command",
			"[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; " + wrappedPS}
	}
	if cmdLine, ok := windowsCodingCmdLine(command); ok {
		return passthroughRuntimeProgram("cmd.exe"), []string{"/d", "/s", "/c", cmdLine}
	}
	command = mapPython3ToWindows(command)
	command = rewriteWindowsCompileThenRunSemicolon(command)
	// PowerShell 5.1 has no &&. Translating it to bare `;` would let a failed
	// compile plus a leftover hello.exe look like success. Keep short-circuit.
	psCommand := convertUnquotedAndAndForPowerShell(command)
	psCommand = ensurePowerShellCallOperator(psCommand)
	// Wrap the command so Go observes the real command result. Native
	// tools often write progress to stderr even when they exit 0, while
	// PowerShell cmdlet errors can be hidden by 2>&1 pipelines. The wrapper
	// keeps stderr visible but classifies success primarily by $LASTEXITCODE.
	wrappedPS := wrapCodingPowerShellCommand(psCommand)
	return passthroughRuntimeProgram("powershell.exe"), []string{"-NoProfile", "-NonInteractive", "-Command",
		"[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; " + wrappedPS}
}

// windowsCodingCmdLine is the command line cmd.exe will parse, when this
// host runs the string with cmd.exe instead of PowerShell. Unix and python
// inspect rewrites stay on PowerShell: their generated scripts quote paths.
// Callers that judge a command with PowerShell quote rules must re-read this
// line, because cmd.exe does not treat single quotes as quotes.
func windowsCodingCmdLine(command string) (string, bool) {
	if _, ok := adaptWindowsUnixInspectCommand(command); ok {
		return "", false
	}
	if _, ok := adaptWindowsPythonInspectCommand(command); ok {
		return "", false
	}
	command = mapPython3ToWindows(command)
	if repaired, ok := normalizeWindowsMSVCCompileCommand(command); ok {
		// vcvars+cl must share a cmd.exe environment. Nested
		// `cmd /c "call \"...\" && cl"` loses quotes in PowerShell.
		// Rewrite after unwrap so `; .\hello.exe` inside cmd /c '...' still
		// short-circuits a failed compile.
		return rewriteWindowsCompileThenRunSemicolon(repaired), true
	}
	command = rewriteWindowsCompileThenRunSemicolon(command)
	if hasUnquotedWindowsCmdSyntax(command) {
		// Commands using cmd.exe-only syntax (control operators such as `||`
		// or `2>nul`, the drive switch in `cd /d`) must not be parsed by
		// Windows PowerShell 5.1.
		return command, true
	}
	return "", false
}

// windowsCmdChangeDirectoryPattern matches cmd.exe's `cd /d` / `chdir /d`
// (and the @cd echo-suppressed spelling) at a command position, including the
// glued `cd/d..\..\Repo` / `cd/d\Windows` spellings cmd also accepts.
// PowerShell's cd is Set-Location: it takes /d as the path, then cannot bind
// the directory as a second positional argument ("找不到接受实际参数…的位置形式参数"),
// so the result is a guaranteed failure. cd /d is cmd.exe syntax exactly like
// || and 2>nul; the line has to run there instead.
var windowsCmdChangeDirectoryPattern = regexp.MustCompile(`(?:^|[\r\n;&|()])\s*@?\s*(?:cd|chdir)\s*/d(?:\s|$|[\\/.])`)

func hasUnquotedWindowsCmdSyntax(command string) bool {
	var b strings.Builder
	var quote rune
	for _, r := range command {
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			b.WriteByte(' ')
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	plain := strings.ToLower(b.String())
	return strings.Contains(plain, "||") || strings.Contains(plain, ">nul") || strings.Contains(plain, "> nul") ||
		windowsCmdChangeDirectoryPattern.MatchString(plain)
}

func codingCommandEnv() []string {
	env := coretool.AppendNoWindowEnv(coretool.AppendUTF8Env(os.Environ()))
	if runtime.GOOS != "windows" {
		return env
	}
	systemRoot := strings.TrimSpace(os.Getenv("SystemRoot"))
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	gitDir := ""
	if gitPath := passthroughRuntimeProgram("git"); filepath.IsAbs(gitPath) {
		gitDir = filepath.Dir(gitPath)
	}
	// Detected build-tool directories go in front of the process PATH so a
	// WindowsApps alias cannot shadow them, and a machine whose PATH lacks
	// the Go install can still run `go build ./...` at the step verify gate.
	// MSVC is merged after that and prepends cl.exe, so link.exe from the
	// toolset stays ahead of MinGW.
	if dirs := probedWindowsCommandDirs(); len(dirs) > 0 {
		env = prependWindowsPathEntries(env, dirs...)
	}
	env = mergeWindowsToolchainEnviron(env, windowsMSVCInjectedEnviron())
	entries := []string{
		filepath.Join(systemRoot, "System32"),
		filepath.Join(systemRoot, "System32", "WindowsPowerShell", "v1.0"),
		gitDir,
	}
	// Machine and user Path from the registry. Tools installed after this
	// process started are not in os.Environ, but a logon shell would see them.
	entries = append(entries, windowsLogonPathDirs()...)
	return appendWindowsPathEntries(env, entries...)
}

func appendWindowsPathEntries(env []string, entries ...string) []string {
	pathIdx := -1
	pathValue := ""
	for i, item := range env {
		if strings.HasPrefix(strings.ToLower(item), "path=") {
			pathIdx = i
			pathValue = item[len("Path="):]
			break
		}
	}
	parts := []string{}
	if pathValue != "" {
		parts = strings.Split(pathValue, string(os.PathListSeparator))
	}
	seen := map[string]struct{}{}
	deduped := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		key := windowsPathListKey(part)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		deduped = append(deduped, part)
	}
	parts = deduped
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		key := windowsPathListKey(entry)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		parts = append(parts, entry)
		seen[key] = struct{}{}
	}
	newPath := "Path=" + strings.Join(parts, string(os.PathListSeparator))
	if pathIdx >= 0 {
		env[pathIdx] = newPath
		return env
	}
	return append(env, newPath)
}

// prependWindowsPathEntries puts entries at the front of PATH and drops a
// later copy of the same directory. The first spelling is kept.
func prependWindowsPathEntries(env []string, entries ...string) []string {
	pathIdx := -1
	pathValue := ""
	for i, item := range env {
		if strings.HasPrefix(strings.ToLower(item), "path=") {
			pathIdx = i
			pathValue = item[len("Path="):]
			break
		}
	}
	merged := joinUniqueWindowsPath(strings.Join(entries, string(os.PathListSeparator)), pathValue)
	newPath := "Path=" + merged
	if pathIdx >= 0 {
		env[pathIdx] = newPath
		return env
	}
	return append(env, newPath)
}

// windowsPowerShellAndAndStop is the PowerShell 5.1 stand-in for &&.
const windowsPowerShellAndAndStop = `; if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE };`

func convertUnquotedAndAndForPowerShell(command string) string {
	if !strings.Contains(command, "&&") {
		return command
	}
	runes := []rune(command)
	var b strings.Builder
	var quote rune
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		if quote != 0 {
			b.WriteRune(ch)
			if ch == '`' && i+1 < len(runes) {
				i++
				b.WriteRune(runes[i])
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			b.WriteRune(ch)
			continue
		}
		if ch == '&' && i+1 < len(runes) && runes[i+1] == '&' {
			b.WriteString(windowsPowerShellAndAndStop)
			i++
			continue
		}
		b.WriteRune(ch)
	}
	return b.String()
}

// ensurePowerShellCallOperator makes a quoted executable run under
// PowerShell 5.1. A leading quoted path is an expression unless '&' calls it.
// A quoted sentence is left alone; '& "hello world"' would try to run a program.
func ensurePowerShellCallOperator(command string) string {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" || strings.HasPrefix(trimmed, "&") || !quotedPowerShellExecutable(trimmed) {
		return command
	}
	return "& " + trimmed
}

func quotedPowerShellExecutable(command string) bool {
	if len(command) < 2 || command[0] != '"' {
		return false
	}
	end := strings.IndexByte(command[1:], '"')
	if end <= 0 {
		return false
	}
	token := command[1 : 1+end]
	lower := strings.ToLower(token)
	if strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".cmd") {
		return true
	}
	return strings.ContainsAny(token, `\/`)
}

func wrapCodingPowerShellCommand(psCommand string) string {
	// `-ErrorAction SilentlyContinue/Ignore` is the model saying "not finding
	// this is not a failure". The wrapper runs with ErrorActionPreference
	// Continue, so those errors still land in $Error; without this flag a
	// probe like Get-Process -ErrorAction SilentlyContinue exits 1 and the
	// turn records a false failure the model then has to chase.
	silenced := codingPowerShellErrorsAreSilenced(psCommand)
	// Embedding the command as source text lets its own quotes/backticks
	// close our strings: a model that wrote bash-style \" inside a PowerShell
	// string turned the wrapper into a ParserError that pointed at wrapper
	// lines, hiding the real problem. Decode and run the command as a script
	// block instead, so its syntax errors stay inside our try/catch.
	encoded := base64.StdEncoding.EncodeToString([]byte(psCommand))
	return fmt.Sprintf(`$Error.Clear()
$ErrorActionPreference='Continue'
$global:LASTEXITCODE = 0
$psSucceeded = $true
$nativeExit = 0
$exitCode = 0
$maclawSilencedErrors = $%t
$global:__maclawCodingPsSucceeded = $true
# -First and -Index stop the upstream process and leave $LASTEXITCODE = -1,
# the same value as a program that exited -1. Killing it there also drops a
# non-zero exit the producer would reach after those lines. -Wait is the
# switch on those parameter sets that lets the producer finish. The select
# alias and a non-literal -First share this binding. -Last is on that same
# set and already reads every object. -SkipLast has no -Wait. An explicit
# -Wait:$false still wins.
if ($null -eq $PSDefaultParameterValues) { $PSDefaultParameterValues = @{} }
$PSDefaultParameterValues['Select-Object:Wait'] = $true
try {
	$maclawCommand = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s'))
	# Ask the block itself for the last statement's status: the invocation
	# reports its own success, which hides a failed cmdlet.
	$maclawScript = $maclawCommand + [char]10 + '$global:__maclawCodingPsSucceeded = $?'
	& ([ScriptBlock]::Create($maclawScript))
	$psSucceeded = $global:__maclawCodingPsSucceeded
	$nativeExit = $LASTEXITCODE
} catch {
	[Console]::Error.WriteLine("PowerShell exception: " + $_.Exception.Message)
	$exitCode = 1
}
if ($exitCode -eq 0 -and $null -ne $nativeExit -and $nativeExit -ne 0) {
	# Only a native error explains this exit status. An older cmdlet error in
	# $Error would otherwise be printed as the cause of an unrelated failure.
	$nativeErrors = @($Error | Where-Object { $_.FullyQualifiedErrorId -like 'NativeCommandError*' })
	if ($nativeErrors.Count -gt 0) {
		[Console]::Error.WriteLine("Last error: " + $nativeErrors[0].ToString())
	}
	$exitCode = $nativeExit
}
if ($exitCode -eq 0 -and -not $maclawSilencedErrors -and -not $psSucceeded -and $Error.Count -gt 0) {
	# PowerShell tags redirected native stderr as NativeCommandError for the
	# first line and NativeCommandErrorMessage for the rest; both are the
	# program's own output, not a cmdlet failure.
	$nonNativeErrors = @($Error | Where-Object { $_.FullyQualifiedErrorId -notlike 'NativeCommandError*' })
	if ($nonNativeErrors.Count -gt 0) {
		[Console]::Error.WriteLine("PowerShell error: " + $nonNativeErrors[0].ToString())
		$exitCode = 1
	}
}
# exit here would drop pending formatting for object output (Select-Object
# results), which is why the wrapper reported empty output for commands that
# printed a table. SetShouldExit carries the status without truncating output.
$host.SetShouldExit($exitCode)`, silenced, encoded)
}

// codingPowerShellErrorsAreSilenced reports whether the command explicitly
// asked PowerShell not to treat missing objects as errors.
func codingPowerShellErrorsAreSilenced(command string) bool {
	if codingPowerShellSilencedFlagPattern.MatchString(command) {
		return true
	}
	return codingPowerShellSilencedPreferencePattern.MatchString(command)
}

var (
	codingPowerShellSilencedFlagPattern       = regexp.MustCompile(`(?i)-e(?:rroraction|a)\s*[:=]?\s*['"]?(?:silentlycontinue|ignore|0)['"]?\b`)
	codingPowerShellSilencedPreferencePattern = regexp.MustCompile(`(?i)\$erroractionpreference\s*=\s*['"]?(?:silentlycontinue|ignore)['"]?`)
)

func resolveCodingCommandTimeout(args map[string]interface{}, command string) int {
	timeout := corelib.DefaultAgentTimeoutSec
	switch v := args["timeout"].(type) {
	case float64:
		if v > 0 {
			timeout = int(v)
		}
	case float32:
		if v > 0 {
			timeout = int(v)
		}
	case int:
		if v > 0 {
			timeout = v
		}
	case int64:
		if v > 0 {
			timeout = int(v)
		}
	case json.Number:
		if i, err := v.Int64(); err == nil && i > 0 {
			timeout = int(i)
		}
	}
	if timeout > corelib.MaxLongRunTimeoutSec {
		return corelib.MaxLongRunTimeoutSec
	}
	return timeout
}

// codingBashStderrLimit keeps a long go build/vet/test log when the caller
// asks for it. Other commands stay on the ordinary 4KB cap so a model cannot
// use the verify budget to dump an unrelated command.
func codingBashStderrLimit(command string, args map[string]interface{}) int {
	const defaultLimit = 4096
	if args == nil {
		return defaultLimit
	}
	if _, ok := args["stderr_limit"]; !ok {
		return defaultLimit
	}
	if !commandKeepsVerifyDiagnostics(command) {
		return defaultLimit
	}
	return boundedIntArg(args, "stderr_limit", defaultLimit, 1, verifyGateStderrBytes)
}

func commandKeepsVerifyDiagnostics(command string) bool {
	fields := strings.Fields(command)
	for i := 0; i < len(fields); i++ {
		if fields[i] != "go" && !strings.HasSuffix(strings.ToLower(fields[i]), "/go") && !strings.HasSuffix(strings.ToLower(fields[i]), `\go`) && !strings.EqualFold(fields[i], "go.exe") {
			continue
		}
		j := i + 1
		if j < len(fields) && fields[j] == "-C" {
			j += 2
		}
		if j < len(fields) && (fields[j] == "build" || fields[j] == "vet" || fields[j] == "test") {
			return true
		}
	}
	return false
}

func formatCodingCommandOutput(stdoutText, stderrText string) string {
	return formatCodingCommandOutputLimited(stdoutText, stderrText, 8192, 4096)
}

func formatCodingCommandOutputLimited(stdoutText, stderrText string, stdoutLimit, stderrLimit int) string {
	var b strings.Builder
	if stdoutText != "" {
		if stdoutLimit > 0 && len(stdoutText) > stdoutLimit {
			stdoutText = truncateCodingCommandOutputText(stdoutText, stdoutLimit, "\n... (output truncated)")
		}
		b.WriteString(stdoutText)
	}
	if stderrText != "" {
		if stderrLimit > 0 && len(stderrText) > stderrLimit {
			stderrText = truncateCodingCommandOutputText(stderrText, stderrLimit, "\n... (stderr truncated)")
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("[stderr] ")
		b.WriteString(stderrText)
	}
	return b.String()
}

func truncateCodingCommandOutputText(text string, maxBytes int, suffix string) string {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.ValidString(text[:cut]) {
		cut--
	}
	if cut <= 0 {
		return suffix
	}
	return text[:cut] + suffix
}

func appendCodingCommandStatus(output, status string) string {
	output = strings.TrimRight(output, "\r\n")
	if output == "" {
		return status
	}
	return output + "\n" + status
}

// codingQuietSearchHitText is rg -q / grep -q with exit 0. Those tools print
// nothing when a match exists. The generic "no output" note reads as a miss.
const codingQuietSearchHitText = "a match was found; quiet mode printed nothing. A search without quiet mode can show the lines."

// codingEmptySearchOutput rewrites an empty text search. Exit 1 is no match.
// Exit 0 is no match only when the tool was not asked to hide hits; quiet mode
// uses exit 0 for a hit.
func codingEmptySearchOutput(command, output string, exitCode int) string {
	if !commandAllowsInformationalExitOne(command) {
		return output
	}
	trimmed := strings.TrimSpace(output)
	quiet := codingSearchCommandIsQuiet(command)
	if quiet && strings.EqualFold(trimmed, "true") {
		return codingQuietSearchHitText
	}
	if quiet && strings.EqualFold(trimmed, "false") {
		return "no matches found"
	}
	if trimmed != "" {
		return output
	}
	if exitCode == 1 {
		return "no matches found"
	}
	if exitCode == 0 && quiet {
		return codingQuietSearchHitText
	}
	return output
}

func codingSearchCommandIsQuiet(command string) bool {
	for _, segment := range shellCommandSegments(strings.ToLower(command)) {
		name, args, ok := codingSearchToolArgs(segment)
		if !ok {
			continue
		}
		for i := 0; i < len(args); i++ {
			arg := args[i]
			if arg == "--" {
				break
			}
			if codingSearchArgIsQuiet(name, arg) {
				return true
			}
			if codingShellFlagTakesValue(arg) && i+1 < len(args) {
				i++
			}
		}
	}
	return false
}

func codingSearchToolArgs(segment []string) (string, []string, bool) {
	segment = stripVerificationCommandPrefixes(segment)
	if len(segment) == 0 {
		return "", nil, false
	}
	name := commandNameBase(segment[0])
	switch name {
	case "rg", "ripgrep", "grep", "egrep", "fgrep", "select-string", "sls":
		return name, segment[1:], true
	case "git":
		rest := segment[1:]
		if gitCommandSubcommand(rest) != "grep" {
			return "", nil, false
		}
		for i, arg := range rest {
			if arg == "grep" {
				return "grep", rest[i+1:], true
			}
		}
	}
	return "", nil, false
}

func codingSearchArgIsQuiet(name, arg string) bool {
	lower := strings.ToLower(arg)
	switch name {
	case "select-string", "sls":
		// PowerShell accepts -q as a prefix of -Quiet.
		return lower == "--quiet" || (strings.HasPrefix(lower, "-q") && strings.HasPrefix("-quiet", lower))
	}
	switch arg {
	case "-q", "--quiet", "--silent":
		return true
	}
	if strings.HasPrefix(arg, "--") || !strings.HasPrefix(arg, "-") || len(arg) < 3 {
		return false
	}
	for _, r := range arg[1:] {
		if r < 'A' || (r > 'Z' && r < 'a') || r > 'z' {
			return false
		}
		if r == 'q' {
			return true
		}
	}
	return false
}

func appendCodingCommandExitStatus(output string, exitCode int) string {
	status := fmt.Sprintf("command exited with code %d", exitCode)
	output = strings.TrimRight(output, "\r\n")
	if output == "" {
		if runtime.GOOS == "windows" {
			return fmt.Sprintf("%s (no stdout/stderr captured)", status)
		}
		return fmt.Sprintf("%s (no stdout/stderr)", status)
	}
	return output + "\n" + status
}
