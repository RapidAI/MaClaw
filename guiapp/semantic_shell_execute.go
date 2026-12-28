package guiapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"golang.org/x/text/encoding/simplifiedchinese"
)

const (
	semanticTrustedShellAdapter        = "semantic_execute_trusted_shell"
	semanticTrustedShellImplementation = "trusted-shell-execute-v1"
	// The managed shell replaces the legacy bash tool on managed turns. Its
	// omitted-timeout budget has to be the command lifetime the model already
	// knows from that tool (corelib.DefaultAgentTimeoutSec); the 30s default
	// it used to carry killed ordinary recursive listings and network scans
	// before they could finish, and the model then misread the timeout as an
	// argument cap and retried with an even shorter budget.
	semanticTrustedShellDefaultTimeout = time.Duration(corelib.DefaultAgentTimeoutSec) * time.Second
	semanticTrustedShellMaxTimeout     = 10 * time.Minute
	// Output capture stays bounded like the legacy bash tool: a command that
	// keeps printing under the 10-minute budget must not grow the buffer
	// without bound, and a timeout now returns the partial output to the model.
	semanticTrustedShellStdoutLimit = 8192
	semanticTrustedShellStderrLimit = 4096
)

func semanticUnpublishedLegacyShellProvider(registered RegisteredTool) bool {
	for _, provision := range registered.CapabilityProvisions {
		if provision.Capability == tool.CapabilityShellExecuteLocal {
			return true
		}
	}
	return false
}

func semanticTrustedShellDefinition() map[string]interface{} {
	return map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        semanticTrustedShellAdapter,
			"description": "Run one local command in the bound workspace. Working directory is host-fixed.",
			"parameters":  semanticTrustedShellInvocationSchema(),
		},
	}
}

func semanticTrustedShellInvocationSchema() map[string]interface{} {
	defaultSeconds := int(semanticTrustedShellDefaultTimeout / time.Second)
	maxSeconds := int(semanticTrustedShellMaxTimeout / time.Second)
	commandDesc := "Shell command line to run in the bound workspace via bash."
	if runtime.GOOS == "windows" {
		commandDesc = "Shell command line to run in the bound workspace via Windows cmd.exe (use dir instead of ls, and && or & instead of ; to chain commands)."
	}
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"command": map[string]interface{}{
				"type":        "string",
				"description": commandDesc,
			},
			"timeout_seconds": map[string]interface{}{
				"type": "integer",
				"description": fmt.Sprintf(
					"Seconds the command may run before the host stops it and its child processes. Defaults to %d; maximum %d. This is an execution budget, not a permission. A command stopped by it keeps its partial output; retry it with a larger timeout_seconds when the budget that fired was below the maximum, or narrow the command.",
					defaultSeconds, maxSeconds,
				),
			},
		},
		"required":             []string{"command"},
		"additionalProperties": false,
	}
}

// semanticShellInvocationArgs washes model-supplied shell arguments before
// canonical schema validation, the same boundary role as
// semanticOfficeWriteInvocationArgs. Two correctable shapes show up in
// production: timeout as a decimal string ("60") and the alias key
// "timeout" for timeout_seconds. Canonicalization would reject both as
// parameter_schema_invalid and burn the one-shot grant on a typo. Unknown
// keys with real values (workdir, shell) pass through untouched: the working
// directory and interpreter are host-fixed, and dropping such a key would
// silently change what the model asked for.
func semanticShellInvocationArgs(argsJSON string) string {
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &parsed) != nil || parsed == nil {
		return argsJSON
	}
	changed := false
	for key, raw := range parsed {
		if raw == nil {
			delete(parsed, key)
			changed = true
		}
	}
	if _, ok := parsed["timeout_seconds"]; !ok {
		if alias, ok := parsed["timeout"]; ok {
			delete(parsed, "timeout")
			parsed["timeout_seconds"] = alias
			changed = true
		}
	}
	if raw, ok := parsed["timeout_seconds"]; ok {
		if text, isString := raw.(string); isString {
			if seconds, err := strconv.Atoi(strings.TrimSpace(text)); err == nil {
				parsed["timeout_seconds"] = seconds
				changed = true
			}
		}
	}
	if !changed {
		return argsJSON
	}
	body, err := json.Marshal(parsed)
	if err != nil {
		return argsJSON
	}
	return string(body)
}

func semanticTrustedShellArgsAllowed(args map[string]interface{}) (command string, timeout time.Duration, err error) {
	if len(args) > 2 {
		return "", 0, fmt.Errorf("trusted_shell_arguments_rejected")
	}
	timeout = semanticTrustedShellDefaultTimeout
	hasCommand := false
	for key, raw := range args {
		switch key {
		case "command":
			value, ok := raw.(string)
			if !ok {
				return "", 0, fmt.Errorf("trusted_shell_arguments_rejected")
			}
			command, hasCommand = value, true
		case "timeout_seconds":
			seconds, ok := semanticIntArg(raw)
			if !ok || seconds < 1 {
				return "", 0, fmt.Errorf("trusted_shell_timeout_rejected")
			}
			// Clamp before multiplying: a huge model value would overflow
			// time.Duration and wrap negative, expiring the context at once.
			maxSeconds := int(semanticTrustedShellMaxTimeout / time.Second)
			if seconds > maxSeconds {
				seconds = maxSeconds
			}
			timeout = time.Duration(seconds) * time.Second
		default:
			return "", 0, fmt.Errorf("trusted_shell_arguments_rejected")
		}
	}
	command = strings.TrimSpace(command)
	if !hasCommand || command == "" {
		return "", 0, fmt.Errorf("trusted_shell_command_required")
	}
	return command, timeout, nil
}

func semanticIntArg(raw interface{}) (int, bool) {
	switch n := raw.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float64:
		if n != float64(int(n)) {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

func (h *IMMessageHandler) executeTrustedShell(principalID, command string, timeout time.Duration) (string, error) {
	return h.executeTrustedShellContext(context.Background(), principalID, command, timeout)
}

// executeTrustedShellContext resolves the bound workspace and runs the
// command under the parent turn's cancellation as well as timeout_seconds.
// A user stop therefore reaches the process tree instead of leaving a child
// command running until its budget ends.
func (h *IMMessageHandler) executeTrustedShellContext(parent context.Context, principalID, command string, timeout time.Duration) (string, error) {
	if h == nil {
		return "", effectNotStarted(fmt.Errorf("trusted_shell_unavailable"))
	}
	principalID = strings.TrimSpace(principalID)
	if principalID == "" {
		return "", effectNotStarted(fmt.Errorf("trusted_shell_principal_required"))
	}
	// These guards keep one capability from carrying another: a local shell
	// grant must not reach a remote host, the user's whole browser process
	// tree, a logged-in browser session replayed as a non-idempotent HTTP
	// call, or a second browser control plane. API Authorization headers are
	// not that replay. Managed turns have distinct trusted adapters for remote
	// execution and browser control, so a shell selection that could do those
	// things would hand the model more than the plan granted.
	//
	// They run ahead of the executor seam on purpose. A boundary a test double
	// can step around is not a boundary, and every other local shell path in
	// the tree applies this set before running anything.
	for _, guard := range []func(string) (string, bool){
		tool.RejectRawSSHCommand,
		tool.RejectShellDatabaseCLI,
		tool.RejectBroadBrowserKillCommand,
		tool.RejectBrowserSideEffectHTTPCommand,
		tool.RejectShellBrowserAutomationCommand,
	} {
		if rejection, rejected := guard(command); rejected {
			return "", fmt.Errorf("%s", rejection)
		}
	}
	if h.semanticTrustedShell != nil {
		return h.semanticTrustedShell(principalID, command, timeout)
	}
	if err := repoMaintRejectShell(h, principalID, "", command); err != nil {
		return "", err
	}
	workspace := trustedPrincipalBoundWorkspace(h, principalID)
	if strings.TrimSpace(workspace) == "" {
		return "", effectNotStarted(fmt.Errorf("trusted_shell_workspace_unavailable"))
	}
	return runTrustedShellCommand(parent, workspace, command, timeout)
}

// semanticTrustedShellOutputBuffer serializes pipe copies with the timeout
// snapshot: WaitCommandWithContext can return while a survivor still holds
// the stdio pipes open and its copy goroutine is writing.
type semanticTrustedShellOutputBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *semanticTrustedShellOutputBuffer) Write(p []byte) (int, error) {
	total := len(p)
	if total == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit > 0 {
		if remaining := b.limit - b.buf.Len(); remaining < total {
			if remaining > 0 {
				_, _ = b.buf.Write(p[:remaining])
			}
			b.truncated = true
			return total, nil
		}
	}
	_, _ = b.buf.Write(p)
	return total, nil
}

func (b *semanticTrustedShellOutputBuffer) snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw := b.buf.Bytes()
	out := decodeTrustedShellOutputBytes(raw, b.truncated, runtime.GOOS == "windows")
	return out, b.truncated
}

// decodeTrustedShellOutputBytes preserves valid UTF-8 output (e.g. Python with
// PYTHONUTF8=1) and falls back to GB18030/GBK decoding on Windows when cmd.exe
// or native console tools emit codepage-936 bytes instead of UTF-8.
func decodeTrustedShellOutputBytes(raw []byte, truncated bool, windowsConsole bool) string {
	if len(raw) == 0 {
		return ""
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	// A byte limit can split a trailing multi-byte UTF-8 rune; trim at most 3
	// trailing incomplete bytes before deciding whether the stream is UTF-8 or
	// a Windows legacy codepage.
	if truncated {
		if trimmed, ok := trimIncompleteTrailingUTF8(raw); ok {
			return string(trimmed)
		}
	}
	if windowsConsole {
		if decoded, ok := decodeGB18030Bytes(raw, truncated); ok {
			return decoded
		}
	}
	return strings.ToValidUTF8(string(raw), "")
}

func trimIncompleteTrailingUTF8(raw []byte) ([]byte, bool) {
	n := len(raw)
	for drop := 1; drop <= 3 && drop < n; drop++ {
		if utf8.Valid(raw[:n-drop]) {
			return raw[:n-drop], true
		}
	}
	return nil, false
}

func decodeGB18030Bytes(raw []byte, truncated bool) (string, bool) {
	if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil && utf8.Valid(decoded) {
		s := string(decoded)
		if !truncated || !strings.HasSuffix(s, "\uFFFD") {
			return s, true
		}
		// GB18030.NewDecoder replaces an incomplete trailing multi-byte
		// sequence with U+FFFD instead of returning an error.
		for drop := 1; drop <= 3 && drop < len(raw); drop++ {
			trimmed, tErr := simplifiedchinese.GB18030.NewDecoder().Bytes(raw[:len(raw)-drop])
			if tErr == nil && utf8.Valid(trimmed) && !strings.HasSuffix(string(trimmed), "\uFFFD") {
				return string(trimmed), true
			}
		}
		return s, true
	}
	return "", false
}

func semanticTrustedShellOutput(stdout, stderr *semanticTrustedShellOutputBuffer) string {
	var b strings.Builder
	if out, truncated := stdout.snapshot(); out != "" {
		b.WriteString(out)
		if truncated {
			b.WriteString("\n... (stdout truncated)")
		}
	}
	if errOut, truncated := stderr.snapshot(); errOut != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(errOut)
		if truncated {
			b.WriteString("\n... (stderr truncated)")
		}
	}
	return strings.TrimSpace(b.String())
}

// semanticTrustedShellTimeoutError reports a command that started and was
// stopped because its budget ended. It is a settled execution outcome rather
// than a refusal before execution, and it keeps the partial output the
// command already produced.
type semanticTrustedShellTimeoutError struct {
	Waited time.Duration
	Output string
}

func (e semanticTrustedShellTimeoutError) Error() string { return "trusted_shell_timeout" }

// semanticTrustedShellCancelledError reports a command stopped because the
// turn was cancelled. Started separates a command that ran (and may have
// partial output) from one that never spawned.
type semanticTrustedShellCancelledError struct {
	Started bool
	Output  string
}

func (e semanticTrustedShellCancelledError) Error() string { return "trusted_shell_cancelled" }
func (e semanticTrustedShellCancelledError) Unwrap() error { return context.Canceled }

// runTrustedShellCommand is the one bounded local command runner for the
// managed shell adapter. It shares the legacy bash tool's process-tree
// mechanism (PrepareCommandForTreeKill + WaitCommandWithContext): killing
// only the direct cmd.exe leaves grandchildren holding the stdio pipes open,
// so cmd.Run() can stay blocked long past the deadline and outlive the turn.
func runTrustedShellCommand(parent context.Context, workspace, command string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = semanticTrustedShellDefaultTimeout
	}
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		// Do not spawn a process for an already-finished turn.
		if errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("trusted_shell_deadline_exceeded_before_start: %w", err)
		}
		return "", semanticTrustedShellCancelledError{}
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// cmd /c via Go argument escaping eats inner quotes and mangles CJK
		// paths; NewWindowsShellCommand passes the line verbatim. UTF-8 env
		// keeps child (e.g. Python) stdio out of the GBK console codepage.
		// The deadline is enforced by WaitCommandWithContext below, not by
		// exec.CommandContext: the latter kills only this direct child.
		cmd = tool.NewWindowsShellCommand(context.Background(), command, workspace)
	} else {
		cmd = exec.Command("bash", "-lc", command)
		cmd.Dir = workspace
	}
	cmd.Env = tool.AppendUTF8Env(os.Environ())
	stdout := &semanticTrustedShellOutputBuffer{limit: semanticTrustedShellStdoutLimit}
	stderr := &semanticTrustedShellOutputBuffer{limit: semanticTrustedShellStderrLimit}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	tool.PrepareCommandForTreeKill(cmd)
	if err := cmd.Start(); err != nil {
		return "", err
	}
	err := tool.WaitCommandWithContext(ctx, cmd)
	out := semanticTrustedShellOutput(stdout, stderr)
	// WaitCommandWithContext returns the context error when the budget or
	// cancel actually ended the command; a command that finished first
	// returns its own exit result even if the context expires right after.
	if errors.Is(err, context.DeadlineExceeded) {
		return "", semanticTrustedShellTimeoutError{Waited: timeout, Output: out}
	}
	if errors.Is(err, context.Canceled) {
		return "", semanticTrustedShellCancelledError{Started: true, Output: out}
	}
	if err != nil {
		if out == "" {
			return "", err
		}
		return fmt.Sprintf("%s\n%s", out, err.Error()), nil
	}
	if out == "" {
		out = "exit 0"
	}
	return out, nil
}

// semanticTrustedShellTimeoutHint explains an execution timeout the way the
// remote SSH adapter explains its own: how long the host waited, that the
// command did start, and how the model can give it a larger budget. Without
// it the model read the opaque trusted_shell_timeout code as a rejected
// timeout argument and retried with a smaller value.
func semanticTrustedShellTimeoutHint(waited time.Duration) string {
	if waited <= 0 {
		waited = semanticTrustedShellDefaultTimeout
	}
	waitedSeconds := int(waited / time.Second)
	maxSeconds := int(semanticTrustedShellMaxTimeout / time.Second)
	if waited >= semanticTrustedShellMaxTimeout {
		return fmt.Sprintf("\n[system] The command started and the host stopped its process tree after %d seconds, the maximum timeout_seconds. It did not finish: do not retry it unchanged. Narrow the command or use the partial output.", waitedSeconds)
	}
	return fmt.Sprintf("\n[system] The command started and the host stopped its process tree after %d seconds because it exceeded timeout_seconds. This is an execution timeout, not a rejected timeout argument or a policy denial. If it needs longer, raise timeout_seconds (maximum %d); otherwise narrow the command.", waitedSeconds, maxSeconds)
}

// semanticTrustedShellPartialOutput keeps partial output only after the same
// projection every normal shell result passes. Delivery tokens are withheld
// here too: a timeout must not become a path around that boundary.
func semanticTrustedShellPartialOutput(output, reason string) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return ""
	}
	out, err := semanticTrustedShellResultProjection(output)
	if err != nil {
		return "\n[system] The partial output before " + reason + " was withheld (" + err.Error() + ")."
	}
	return "\n[partial output before " + reason + "]\n" + out
}

// semanticTrustedShellFailure renders a handler error for the model. A
// timeout or cancellation is settled before the selection completes and keeps
// the partial output through the projection; every other error keeps the
// shared rejection mapping.
func semanticTrustedShellFailure(err error, requested time.Duration) string {
	var timedOut semanticTrustedShellTimeoutError
	if errors.As(err, &timedOut) {
		waited := timedOut.Waited
		if waited <= 0 {
			waited = requested
		}
		result := withSystemRejectedPrefix("trusted_shell_timeout") + semanticTrustedShellTimeoutHint(waited)
		result += semanticTrustedShellPartialOutput(timedOut.Output, "timeout")
		return result
	}
	var cancelled semanticTrustedShellCancelledError
	if errors.As(err, &cancelled) {
		result := withSystemRejectedPrefix("trusted_shell_cancelled")
		if cancelled.Started {
			result += "\n[system] The command started and the host stopped its process tree because the turn was cancelled. This is not a command failure or a rejected argument."
			result += semanticTrustedShellPartialOutput(cancelled.Output, "cancellation")
		} else {
			result += "\n[system] The command was not started because the turn was already cancelled."
		}
		return result
	}
	return semanticHandlerRejection(err)
}

func semanticTrustedShellResultProjection(text string) (string, error) {
	if strings.Contains(text, "[voice_base64") || strings.Contains(text, "[file_base64") {
		return "", fmt.Errorf("trusted_shell_delivery_token")
	}
	// No tool-name token scan here. Command output is data: the semantic
	// router renders the tool list and gates every call, while a literal scan
	// rejected legitimate output (e.g. reading a config JSON containing
	// "project_path" returned [system rejected] trusted_shell_legacy_name and
	// hid the content, making the model retry the read). The same false
	// rejection was removed from web fetch for the same reason.
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("trusted_shell_empty")
	}
	return text, nil
}
