package agentservice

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
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

const (
	reviewedHostShellProviderID     = "core-shellexecute"
	reviewedHostShellImplementation = "local"
	reviewedHostShellAdapterName    = "host_shell_execute_local"
	// The reviewed host shell is the managed replacement for the legacy bash
	// tool on this host too. Its omitted-timeout budget matches that tool's
	// command lifetime (corelib.DefaultAgentTimeoutSec); a 30s default killed
	// ordinary commands before they could finish.
	reviewedHostShellDefaultTimeout = time.Duration(corelib.DefaultAgentTimeoutSec) * time.Second
	reviewedHostShellMaxTimeout     = 10 * time.Minute
	// Output capture stays bounded like the GUI trusted shell and legacy bash:
	// raising the default budget to ten minutes makes an unbounded buffer a
	// real memory hazard for a command that keeps printing.
	reviewedHostShellStdoutLimit = 8192
	reviewedHostShellStderrLimit = 4096
	// Partial output carried by a timeout error stays bounded before it is
	// rendered into a model-facing result.
	reviewedHostShellPartialOutputLimit = 8192
)

type reviewedHostShellExecutor interface {
	ExecuteReviewedHostShell(ctx context.Context, principal Principal, command string, timeout time.Duration) (string, error)
}

func reviewedHostShellInvocationSchema() map[string]interface{} {
	defaultSeconds := int(reviewedHostShellDefaultTimeout / time.Second)
	maxSeconds := int(reviewedHostShellMaxTimeout / time.Second)
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"command": map[string]interface{}{
				"type":        "string",
				"description": "Shell command line to run in the bound workspace (cmd.exe on Windows, bash on macOS/Linux).",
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

func reviewedHostShellContractDigest() string {
	return coretool.SchemaDigest([]byte("shell.execute.local:v1:host-shellexecute"))
}

// ProjectReviewedHostShellProvider projects the host-owned workspace command.
// It is not a Skill/MCP discovery entry and must not import GUI bash. The
// closed schema accepts command and optional timeout_seconds. project_path,
// working_dir, channel, and destination are rejected. cwd is the bound
// workspace. The host process waits for exit, so the handler result is the
// local completion receipt.
func ProjectReviewedHostShellProvider(executor reviewedHostShellExecutor) (coretool.ProviderSpec, map[string]interface{}, hostOwnedRuntimeBinding, error) {
	if executor == nil {
		return coretool.ProviderSpec{}, nil, hostOwnedRuntimeBinding{}, fmt.Errorf("host shell executor is unavailable")
	}
	parameters := reviewedHostShellInvocationSchema()
	authorization, err := coretool.NewParameterAuthorization(parameters)
	if err != nil {
		return coretool.ProviderSpec{}, nil, hostOwnedRuntimeBinding{}, fmt.Errorf("authorize host shell schema: %w", err)
	}
	invocationDigest, err := dynamicHostInvocationDigest(parameters)
	if err != nil {
		return coretool.ProviderSpec{}, nil, hostOwnedRuntimeBinding{}, err
	}
	contractDigest := reviewedHostShellContractDigest()
	bindingSchemaDigest := coretool.SchemaDigest([]byte(strings.Join([]string{
		"host-shellexecute-command-timeout-v1", contractDigest, invocationDigest,
	}, "\x00")))
	provider := coretool.ProviderSpec{
		AdapterName: reviewedHostShellAdapterName,
		Binding: coretool.ProviderBinding{
			Kind:             reviewedHostProviderKind,
			ProviderID:       reviewedHostShellProviderID,
			ImplementationID: reviewedHostShellImplementation,
			SchemaDigest:     bindingSchemaDigest,
		},
		ParameterAuthorization: authorization,
		Provides: []coretool.CapabilityProvision{{
			Capability: CapabilityShellExecute,
			Quality:    1,
		}},
		Effects: []coretool.EffectClass{coretool.EffectSensitive},
		Ready:   true,
	}
	definition := map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        "dynamic_provider",
			"description": "",
			"parameters":  parameters,
		},
	}
	return provider, definition, hostOwnedRuntimeBinding{execute: executeReviewedHostShell(executor)}, nil
}

func AttachReviewedHostShellProvider(catalog DynamicSemanticCatalog, executor reviewedHostShellExecutor) (DynamicSemanticCatalog, error) {
	provider, definition, host, err := ProjectReviewedHostShellProvider(executor)
	if err != nil {
		return DynamicSemanticCatalog{}, err
	}
	if err := catalog.add(provider, definition, dynamicSemanticRuntimeBinding{
		provider: provider.Binding,
		host:     &host,
	}); err != nil {
		return DynamicSemanticCatalog{}, err
	}
	return catalog, nil
}

func executeReviewedHostShell(executor reviewedHostShellExecutor) func(context.Context, Principal, map[string]interface{}) (string, error) {
	return func(ctx context.Context, principal Principal, args map[string]interface{}) (string, error) {
		if executor == nil {
			return "", fmt.Errorf("host_shell_unavailable")
		}
		command, timeout, err := reviewedHostShellArgsAllowed(args)
		if err != nil {
			return "", err
		}
		return executor.ExecuteReviewedHostShell(ctx, principal, command, timeout)
	}
}

func reviewedHostShellArgsAllowed(args map[string]interface{}) (string, time.Duration, error) {
	if len(args) > 2 {
		return "", 0, fmt.Errorf("host_shell_arguments_rejected")
	}
	command := ""
	timeout := reviewedHostShellDefaultTimeout
	hasCommand := false
	for key, raw := range args {
		switch key {
		case "command":
			value, ok := raw.(string)
			if !ok {
				return "", 0, fmt.Errorf("host_shell_arguments_rejected")
			}
			command, hasCommand = value, true
		case "timeout_seconds":
			seconds, ok := reviewedHostIntArg(raw)
			if !ok || seconds < 1 {
				return "", 0, fmt.Errorf("host_shell_timeout_rejected")
			}
			maxSeconds := int(reviewedHostShellMaxTimeout / time.Second)
			if seconds > maxSeconds {
				seconds = maxSeconds
			}
			timeout = time.Duration(seconds) * time.Second
		default:
			return "", 0, fmt.Errorf("host_shell_arguments_rejected")
		}
	}
	command = strings.TrimSpace(command)
	if !hasCommand || command == "" {
		return "", 0, fmt.Errorf("host_shell_command_required")
	}
	return command, timeout, nil
}

func reviewedHostIntArg(raw interface{}) (int, bool) {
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
	case json.Number:
		parsed, err := n.Int64()
		if err != nil || parsed < 1 {
			return 0, false
		}
		return int(parsed), true
	default:
		return 0, false
	}
}

// reviewedHostShellOutputBuffer serializes pipe copies with the timeout
// snapshot: WaitCommandWithContext can return while a survivor still holds
// the stdio pipes open and its copy goroutine is writing.
type reviewedHostShellOutputBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *reviewedHostShellOutputBuffer) Write(p []byte) (int, error) {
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

func (b *reviewedHostShellOutputBuffer) snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.buf.String()
	if b.truncated {
		// A byte limit can split a multi-byte rune (common in CJK output).
		out = strings.ToValidUTF8(out, "")
	}
	return out, b.truncated
}

func reviewedHostShellOutput(stdout, stderr *reviewedHostShellOutputBuffer) string {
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

// reviewedHostShellTimeoutError keeps the error text a clean bounded reason
// code (host_shell_timeout) while carrying the partial output to the renderer.
type reviewedHostShellTimeoutError struct {
	Output string
}

func (e *reviewedHostShellTimeoutError) Error() string { return "host_shell_timeout" }

// reviewedHostShellCancelledError distinguishes a turn cancellation from a
// start failure without letting the cause text become the reason code.
type reviewedHostShellCancelledError struct {
	Started bool
	Output  string
	Cause   error
}

func (e *reviewedHostShellCancelledError) Error() string { return "host_shell_cancelled" }
func (e *reviewedHostShellCancelledError) Unwrap() error { return e.Cause }

func reviewedHostShellPartialOutput(output, reason string) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return ""
	}
	if len(output) > reviewedHostShellPartialOutputLimit {
		cut := reviewedHostShellPartialOutputLimit
		for cut > 0 && !utf8.RuneStart(output[cut]) {
			cut--
		}
		output = output[:cut] + "\n... (partial output truncated)"
	}
	return "[partial output before " + reason + "]\n" + output
}

func (c *coreAgentCallbacks) ExecuteReviewedHostShell(ctx context.Context, principal Principal, command string, timeout time.Duration) (string, error) {
	out, exitCode, ran, err := c.ExecuteReviewedHostShellCommand(ctx, principal, command, timeout)
	if err != nil {
		return "", err
	}
	if !ran {
		return "", fmt.Errorf("host_shell_unavailable")
	}
	if exitCode != 0 {
		// The command ran and failed. The old shape of this result is kept:
		// the output with the exit status appended, or the bare error when
		// the command printed nothing.
		status := "exit status " + strconv.Itoa(exitCode)
		if out == "" {
			return "", fmt.Errorf("%s", status)
		}
		return fmt.Sprintf("%s\n%s", out, status), nil
	}
	if out == "" {
		out = "exit 0"
	}
	return out, nil
}

// ExecuteReviewedHostShellCommand runs a command on this host and reports
// what the host measured.
//
// ran tells the caller whether the command actually started. A command that
// never ran is an absence; a command that ran and exited non-zero is a
// measurement. The exit code is the host's own observation, and it must not
// be folded into an error string: the verifying phase grades on it, and a
// failed check is exactly the thing it has to see.
func (c *coreAgentCallbacks) ExecuteReviewedHostShellCommand(ctx context.Context, principal Principal, command string, timeout time.Duration) (string, int, bool, error) {
	if c == nil || strings.TrimSpace(c.workspace) == "" || !c.canUseLocalBash() {
		return "", -1, false, fmt.Errorf("host_shell_unavailable")
	}
	if strings.TrimSpace(principal.TenantID) != strings.TrimSpace(c.principal.TenantID) ||
		strings.TrimSpace(principal.UserID) != strings.TrimSpace(c.principal.UserID) {
		return "", -1, false, fmt.Errorf("host_shell_principal_mismatch")
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return "", -1, false, fmt.Errorf("host_shell_command_required")
	}
	// Same boundary as the GUI trusted shell adapter: a managed local shell
	// grant must not carry remote execution or browser control, both of which
	// have their own trusted adapters on this host.
	if rejection, rejected := coretool.RejectShellCommandOutsideHostCapability(command); rejected {
		return "", -1, false, fmt.Errorf("%s", rejection)
	}
	if timeout <= 0 {
		timeout = reviewedHostShellDefaultTimeout
	}
	if timeout > reviewedHostShellMaxTimeout {
		timeout = reviewedHostShellMaxTimeout
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := runCtx.Err(); err != nil {
		if errors.Is(err, context.Canceled) {
			return "", -1, false, &reviewedHostShellCancelledError{Started: false, Cause: err}
		}
		return "", -1, false, err
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// cmd /c via Go argument escaping eats inner quotes and mangles CJK
		// paths; NewWindowsShellCommand passes the line verbatim. UTF-8 env
		// keeps child (e.g. Python) stdio out of the GBK console codepage.
		// The deadline is enforced by WaitCommandWithContext below, not by
		// exec.CommandContext: the latter kills only the direct child and
		// grandchildren holding the stdio pipes can keep Wait blocked.
		cmd = coretool.NewWindowsShellCommand(context.Background(), command, c.workspace)
	} else {
		cmd = exec.Command("bash", "-lc", command)
		cmd.Dir = c.workspace
	}
	cmd.Env = coretool.AppendUTF8Env(os.Environ())
	stdout := &reviewedHostShellOutputBuffer{limit: reviewedHostShellStdoutLimit}
	stderr := &reviewedHostShellOutputBuffer{limit: reviewedHostShellStderrLimit}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	coretool.PrepareCommandForTreeKill(cmd)
	if err := cmd.Start(); err != nil {
		return "", -1, false, err
	}
	err := coretool.WaitCommandWithContext(runCtx, cmd)
	out := reviewedHostShellOutput(stdout, stderr)
	// WaitCommandWithContext reports the context error only when the budget
	// or cancel ended the command; a command that finished first keeps its
	// own exit result even if the context expires immediately after.
	if errors.Is(err, context.DeadlineExceeded) {
		return out, -1, true, &reviewedHostShellTimeoutError{Output: out}
	}
	if errors.Is(err, context.Canceled) {
		return out, -1, true, &reviewedHostShellCancelledError{Started: true, Output: out, Cause: err}
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			// The command ran and exited non-zero.
			// The exit code IS the measurement, so nothing is folded into
			// the output here: err.Error() would be "exit status N", and
			// the caller that renders the receipt appends the same status
			// again. A silent failure keeps an empty output, exactly as
			// it did before the exit code became observable.
			exitCode := exitErr.ExitCode()
			return out, exitCode, true, nil
		}
		// The command never started.
		return "", -1, false, err
	}
	return out, 0, true, nil
}
