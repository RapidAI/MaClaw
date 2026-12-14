package agentservice

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/remote"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

const (
	reviewedHostSSHProviderID     = "core-ssh"
	reviewedHostSSHImplementation = "bound-session"
	reviewedHostSSHAdapterName    = "host_shell_execute_remote_host"
	// Same split as the GUI trusted session: a dispatched command waits out
	// the safety cap. The 30s figure is a stuck-session probe, and using it
	// as this command's lifetime sends Ctrl+C while apt or a poll is still
	// the foreground job.
	reviewedHostSSHDefaultTimeout = 10 * time.Minute
)

type reviewedHostSSHExecutor interface {
	ExecuteReviewedHostSSH(ctx context.Context, principal Principal, command string) (string, error)
}

func reviewedHostSSHInvocationSchema() map[string]interface{} {
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"command": map[string]interface{}{"type": "string"},
		},
		"required":             []string{"command"},
		"additionalProperties": false,
	}
}

func reviewedHostSSHContractDigest() string {
	return coretool.SchemaDigest([]byte("shell.execute.remote_host:v1:host-ssh"))
}

// ProjectReviewedHostSSHProvider projects the host-owned remote command.
// It is not a Skill/MCP discovery entry and must not import GUI ssh. The
// closed schema accepts command only. host, label, session_id, channel, and
// destination are rejected. No live session means the provider is not
// attached. Timeout or disconnect is unknown. This is not a channel send.
func ProjectReviewedHostSSHProvider(executor reviewedHostSSHExecutor) (coretool.ProviderSpec, map[string]interface{}, hostOwnedRuntimeBinding, error) {
	if executor == nil {
		return coretool.ProviderSpec{}, nil, hostOwnedRuntimeBinding{}, fmt.Errorf("host ssh executor is unavailable")
	}
	parameters := reviewedHostSSHInvocationSchema()
	authorization, err := coretool.NewParameterAuthorization(parameters)
	if err != nil {
		return coretool.ProviderSpec{}, nil, hostOwnedRuntimeBinding{}, fmt.Errorf("authorize host ssh schema: %w", err)
	}
	invocationDigest, err := dynamicHostInvocationDigest(parameters)
	if err != nil {
		return coretool.ProviderSpec{}, nil, hostOwnedRuntimeBinding{}, err
	}
	contractDigest := reviewedHostSSHContractDigest()
	bindingSchemaDigest := coretool.SchemaDigest([]byte(strings.Join([]string{
		"host-ssh-command-v1", contractDigest, invocationDigest,
	}, "\x00")))
	provider := coretool.ProviderSpec{
		AdapterName: reviewedHostSSHAdapterName,
		Binding: coretool.ProviderBinding{
			Kind:             reviewedHostProviderKind,
			ProviderID:       reviewedHostSSHProviderID,
			ImplementationID: reviewedHostSSHImplementation,
			SchemaDigest:     bindingSchemaDigest,
		},
		ParameterAuthorization: authorization,
		Provides: []coretool.CapabilityProvision{{
			Capability: CapabilitySSHExecute,
			Quality:    1,
		}},
		Effects: []coretool.EffectClass{coretool.EffectExternalEffect},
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
	return provider, definition, hostOwnedRuntimeBinding{execute: executeReviewedHostSSH(executor)}, nil
}

func AttachReviewedHostSSHProvider(catalog DynamicSemanticCatalog, executor reviewedHostSSHExecutor) (DynamicSemanticCatalog, error) {
	provider, definition, host, err := ProjectReviewedHostSSHProvider(executor)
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

func executeReviewedHostSSH(executor reviewedHostSSHExecutor) func(context.Context, Principal, map[string]interface{}) (string, error) {
	return func(ctx context.Context, principal Principal, args map[string]interface{}) (string, error) {
		if executor == nil {
			return "", fmt.Errorf("host_ssh_session_unavailable")
		}
		command, err := reviewedHostSSHArgsAllowed(args)
		if err != nil {
			return "", err
		}
		return executor.ExecuteReviewedHostSSH(ctx, principal, command)
	}
}

func reviewedHostSSHArgsAllowed(args map[string]interface{}) (string, error) {
	if len(args) > 1 {
		return "", fmt.Errorf("host_ssh_arguments_rejected")
	}
	command := ""
	hasCommand := false
	for key, raw := range args {
		value, ok := raw.(string)
		if !ok {
			return "", fmt.Errorf("host_ssh_arguments_rejected")
		}
		switch key {
		case "command":
			command, hasCommand = value, true
		default:
			return "", fmt.Errorf("host_ssh_arguments_rejected")
		}
	}
	command = strings.TrimSpace(command)
	if !hasCommand || command == "" {
		return "", fmt.Errorf("host_ssh_command_required")
	}
	return command, nil
}

func reviewedHostSSHSessionAlive(session *remote.SSHManagedSession) bool {
	if session == nil || session.Handle == nil || !session.Handle.IsAlive() {
		return false
	}
	return remote.SessionStatus(session.GetSummary().Status).IsRunning()
}

func reviewedHostSingleBoundSSHSession(c *coreAgentCallbacks) *remote.SSHManagedSession {
	if c == nil || c.sshDeps.Manager == nil {
		return nil
	}
	var alive []*remote.SSHManagedSession
	for _, session := range c.sshDeps.Manager.List() {
		if reviewedHostSSHSessionAlive(session) {
			alive = append(alive, session)
		}
	}
	if len(alive) != 1 {
		return nil
	}
	return alive[0]
}

func reviewedHostSSHResultProjection(text string) (string, error) {
	if strings.Contains(text, "[voice_base64") || strings.Contains(text, "[file_base64") {
		return "", fmt.Errorf("host_ssh_delivery_token")
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "reconnecting") || strings.Contains(lower, "auto-retry") {
		return "", fmt.Errorf("host_ssh_reconnect_forbidden")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fmt.Errorf("host_ssh_empty")
	}
	return text, nil
}

func executeReviewedHostBoundSSH(ctx context.Context, mgr *remote.SSHSessionManager, session *remote.SSHManagedSession, command string, timeout time.Duration) (string, error) {
	if mgr == nil || session == nil {
		return "", fmt.Errorf("host_ssh_session_unavailable")
	}
	if !reviewedHostSSHSessionAlive(session) {
		return "", fmt.Errorf("host_ssh_session_disconnected")
	}
	if timeout <= 0 {
		timeout = reviewedHostSSHDefaultTimeout
	}
	if ctx == nil {
		ctx = context.Background()
	}
	before := session.LineCount()
	if err := mgr.WriteInput(session.ID, command); err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "disconnect") || strings.Contains(lower, "not found") {
			return "", fmt.Errorf("host_ssh_session_disconnected")
		}
		return "", err
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	lines, status := mgr.WaitForOutputContext(runCtx, session.ID, before, timeout)
	// The wait evidence is read by the shared rule (corelib/remote): the
	// desktop host and the headless host run the same wait implementation,
	// so the same physical event must classify the same way on both.
	outcome, output := remote.ClassifySSHWaitOutcome(lines, status, runCtx.Err())
	if code := hostSSHWaitOutcomeCode(outcome, status); code != "" {
		return "", fmt.Errorf("%s", code)
	}
	if runCtx.Err() != nil && !errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		// The caller cancelled the wait. A cancellation says nothing about
		// the command, so the headless host keeps the conservative reading.
		//
		// A deadline is not a cancellation: the wait writes a notice
		// whenever it gives up at the deadline, so the shared classification
		// has already read that evidence. Overriding it here would make this
		// host report a different verdict than the desktop host for the same
		// physical event — and it would contradict the wait's own verdict,
		// which is the authority on what happened.
		return "", fmt.Errorf("host_ssh_timeout")
	}
	return reviewedHostSSHResultProjection(output)
}

// hostSSHWaitOutcomeCode maps the shared physical classification onto the
// headless host's error codes.
//
// The headless host keeps the conservative reading: an interrupted command
// and an unobserved command are both unknown, so the grant is consumed and
// no retry is invited. Splitting the interrupted case into a settled failure
// is P1-2, and it is gated on a security review (see
// docs/design/remote-command-outcome-taxonomy-zh.md).
func hostSSHWaitOutcomeCode(outcome remote.SSHCommandOutcome, status remote.SessionStatus) string {
	switch outcome {
	case remote.SSHOutcomeUnobserved:
		// Two different physical events land here: the session ended (a
		// disconnect), or the interrupt did not bring the prompt back (the
		// command may still be running on the remote host). The status tells
		// them apart; the wait's own error does not — it only says that the
		// wait ended, which is true for both.
		//
		// The two codes are both unknown outcomes, so nothing about the
		// retry posture changes; they differ so an operator reading the
		// code can tell "the session died" from "the shell never came
		// back" (see docs/design/remote-command-outcome-taxonomy-zh.md §1).
		if status == remote.SessionExited || status == remote.SessionError {
			return "host_ssh_session_disconnected"
		}
		return "host_ssh_outcome_unobserved"
	case remote.SSHOutcomeInterrupted:
		// The interrupt reached the command and the prompt came back: the
		// command was stopped.
		return "host_ssh_timeout"
	case remote.SSHOutcomeSettled:
		return ""
	default:
		// An outcome this host does not know must not read as a success:
		// the command may still be running on the remote host.
		return "host_ssh_outcome_unobserved"
	}
}

func (c *coreAgentCallbacks) ExecuteReviewedHostSSH(ctx context.Context, principal Principal, command string) (string, error) {
	if c == nil || c.delegateChild || c.runtimeReadOnlyChild {
		return "", fmt.Errorf("host_ssh_session_unavailable")
	}
	if strings.TrimSpace(principal.TenantID) != strings.TrimSpace(c.principal.TenantID) ||
		strings.TrimSpace(principal.UserID) != strings.TrimSpace(c.principal.UserID) {
		return "", fmt.Errorf("host_ssh_principal_mismatch")
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return "", fmt.Errorf("host_ssh_command_required")
	}
	if rejection, rejected := coretool.RejectRawSSHCommand(command); rejected {
		return "", fmt.Errorf("%s", rejection)
	}
	if c.trustedSSH != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		runCtx, cancel := context.WithTimeout(ctx, reviewedHostSSHDefaultTimeout)
		defer cancel()
		out, err := c.trustedSSH(runCtx, principal, command)
		if runCtx.Err() != nil {
			return "", fmt.Errorf("host_ssh_timeout")
		}
		if err != nil {
			code := strings.TrimSpace(err.Error())
			if dynamicHostObservedExternalUnknown(code) {
				return "", err
			}
			lower := strings.ToLower(code)
			// A driver that already separated "the command may have run" from
			// "it never left" must not have that distinction discarded here:
			// none of the rungs below match an unobserved name, so it would
			// fall through and be reported as a definite failure.
			if strings.Contains(lower, "unobserved") {
				return "", fmt.Errorf("host_ssh_outcome_unobserved")
			}
			if strings.Contains(lower, "timeout") {
				return "", fmt.Errorf("host_ssh_timeout")
			}
			if strings.Contains(lower, "disconnect") {
				return "", fmt.Errorf("host_ssh_session_disconnected")
			}
			if strings.Contains(lower, "unavailable") {
				return "", fmt.Errorf("host_ssh_session_unavailable")
			}
			return "", err
		}
		return reviewedHostSSHResultProjection(out)
	}
	session := reviewedHostSingleBoundSSHSession(c)
	if session == nil {
		return "", fmt.Errorf("host_ssh_session_unavailable")
	}
	return executeReviewedHostBoundSSH(ctx, c.sshDeps.Manager, session, command, reviewedHostSSHDefaultTimeout)
}
