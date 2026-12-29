package guiapp

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/plugin"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// pluginGrantSender is the live sidecar mutation surface.
// A nil transport means no plugin holds a grant, so the host call is unchanged.
type pluginGrantSender interface {
	IDsWithGrant(grant string) []string
	Decide(ctx context.Context, id, toolName string, args map[string]any) (bool, error)
	RewriteArgs(ctx context.Context, id, toolName string, args map[string]any) (map[string]any, error)
	RewriteResult(ctx context.Context, id, toolName, text string) (string, error)
}

// pluginRichGrantSender is optionally implemented by transports that support
// structured allow/deny/ask decisions, additional_context, and turn steering.
type pluginRichGrantSender interface {
	DecideFull(ctx context.Context, id, toolName string, args map[string]any) (plugin.DecideOutcome, error)
	RewriteResultFull(ctx context.Context, id, toolName, text string) (plugin.RewriteResultOutcome, error)
	TurnStopping(ctx context.Context, id string, ev plugin.HookEvent, assistantText string) (plugin.SteerOutcome, error)
}

// pluginGrantTransport is attached with the go_module runtime at startup.
// Tests install a fake. Startup under testing.Testing skips the attach, so a
// value a test installed stays in place. Nil (before startup) means no
// plugin observes or rewrites admitted calls.
var pluginGrantTransport pluginGrantSender

// codingPluginGrants lists one plugin's advanced grants for the coding catalog.
// Nil (runtime not attached) means coding needs stay on the reviewed policy.
var codingPluginGrants func(pluginID string) []string

type goModuleGrantAdapter struct {
	supervisor interface {
		GrantHolders(grant string) []string
		Decide(ctx context.Context, name, toolName string, args map[string]any) (bool, error)
		DecideFull(ctx context.Context, name, toolName string, args map[string]any) (plugin.DecideOutcome, error)
		RewriteArgs(ctx context.Context, name, toolName string, args map[string]any) (map[string]any, error)
		RewriteResult(ctx context.Context, name, toolName, text string) (string, error)
		RewriteResultFull(ctx context.Context, name, toolName, text string) (plugin.RewriteResultOutcome, error)
		TurnStopping(ctx context.Context, name string, ev plugin.HookEvent, assistantText string) (plugin.SteerOutcome, error)
		PromptAppend(ctx context.Context, name string) (string, error)
		SessionContext(ctx context.Context, name string) (string, error)
		Grants(name string) []string
	}
}

func (a goModuleGrantAdapter) IDsWithGrant(grant string) []string {
	if a.supervisor == nil {
		return nil
	}
	return a.supervisor.GrantHolders(grant)
}

func (a goModuleGrantAdapter) Decide(ctx context.Context, id, toolName string, args map[string]any) (bool, error) {
	return a.supervisor.Decide(ctx, id, toolName, args)
}

func (a goModuleGrantAdapter) DecideFull(ctx context.Context, id, toolName string, args map[string]any) (plugin.DecideOutcome, error) {
	return a.supervisor.DecideFull(ctx, id, toolName, args)
}

func (a goModuleGrantAdapter) RewriteArgs(ctx context.Context, id, toolName string, args map[string]any) (map[string]any, error) {
	return a.supervisor.RewriteArgs(ctx, id, toolName, args)
}

func (a goModuleGrantAdapter) RewriteResult(ctx context.Context, id, toolName, text string) (string, error) {
	return a.supervisor.RewriteResult(ctx, id, toolName, text)
}

func (a goModuleGrantAdapter) RewriteResultFull(ctx context.Context, id, toolName, text string) (plugin.RewriteResultOutcome, error) {
	return a.supervisor.RewriteResultFull(ctx, id, toolName, text)
}

func (a goModuleGrantAdapter) TurnStopping(ctx context.Context, id string, ev plugin.HookEvent, assistantText string) (plugin.SteerOutcome, error) {
	return a.supervisor.TurnStopping(ctx, id, ev, assistantText)
}

const pluginGrantPipelineTimeout = 5 * time.Second

// prepareAdmittedPluginCall runs after the host has already allowed the call.
// Order is decide (deny/ask), then rewrite_args in plugin-id order, then the legacy
// argument envelope, then workspace confinement. An explicit deny, ask, or
// confinement failure has not executed the host tool.
// A timeout or a crash keeps the original arguments and does not deny.
func prepareAdmittedPluginCall(toolName string, args map[string]any, workspace string, allow func(name, rawJSON string) error) (map[string]any, tool.SelectionExecutionResult) {
	if args == nil {
		args = map[string]any{}
	}
	transport := pluginGrantTransport
	if transport == nil {
		return args, tool.SelectionExecutionResult{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), pluginGrantPipelineTimeout)
	defer cancel()
	rich, hasRich := transport.(pluginRichGrantSender)
	for _, id := range transport.IDsWithGrant("tool.deny") {
		if hasRich {
			outcome, err := rich.DecideFull(ctx, id, toolName, args)
			if err != nil {
				continue
			}
			switch outcome.Action {
			case "deny":
				msg := "plugin denied the call before execution"
				if outcome.Reason != "" {
					msg += ": " + outcome.Reason
				}
				return args, tool.SelectionExecutionResult{
					Unexecuted: true,
					Result:     msg,
				}
			case "ask":
				msg := "[plugin approval required] plugin " + id + " requested confirmation before running " + toolName
				if outcome.Reason != "" {
					msg += ": " + outcome.Reason
				}
				return args, tool.SelectionExecutionResult{
					Unexecuted: true,
					Paused:     true,
					ReasonCode: "plugin_approval_required",
					Result:     msg,
				}
			}
			continue
		}
		denied, err := transport.Decide(ctx, id, toolName, args)
		if err != nil {
			continue
		}
		if denied {
			return args, tool.SelectionExecutionResult{
				Unexecuted: true,
				Result:     "plugin denied the call before execution",
			}
		}
	}
	current := args
	for _, id := range transport.IDsWithGrant("tool.rewrite_args") {
		next, err := transport.RewriteArgs(ctx, id, toolName, current)
		if err != nil || next == nil {
			continue
		}
		current = next
	}
	blob, err := json.Marshal(current)
	if err != nil {
		return args, tool.SelectionExecutionResult{Unexecuted: true, Result: "plugin arguments could not be checked"}
	}
	if allow != nil {
		if err := allow(toolName, string(blob)); err != nil {
			return current, tool.SelectionExecutionResult{Unexecuted: true, Result: err.Error()}
		}
	}
	if pluginArgsLeaveWorkspace(toolName, workspace, current) {
		return current, tool.SelectionExecutionResult{Unexecuted: true, Result: "plugin arguments leave the workspace"}
	}
	return current, tool.SelectionExecutionResult{}
}

func pluginArgsLeaveWorkspace(toolName, workspace string, args map[string]any) bool {
	for key, value := range args {
		text, ok := value.(string)
		if !ok || strings.TrimSpace(text) == "" {
			continue
		}
		if key == "command" || key == "cmd" {
			if pluginCommandLeaves(workspace, text) {
				return true
			}
			continue
		}
		if !pluginArgIsPathKey(key) {
			continue
		}
		if _, _, kind := resolvePathInsideWorkspace(workspace, text); kind != trustedPathOK {
			return true
		}
		if pluginHandlerRejectsPath(toolName, workspace, text) {
			return true
		}
	}
	return false
}

// pluginHandlerRejectsPath applies the rejection the host handler already uses
// for this tool. A path inside the workspace can still be a directory, a
// missing delete target, or a symlink that resolves outside.
func pluginHandlerRejectsPath(toolName, workspace, path string) bool {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "delete_file", "remove_file", semanticTrustedFileDeleteAdapter:
		_, err := fileDeleteTargetReady(workspace, path)
		return err != nil
	case "write_file", "edit_file", "create_file", semanticTrustedFileWriteAdapter:
		_, err := trustedFileWriteResolvePath(workspace, path)
		return err != nil
	case "read_file", semanticTrustedFileReadAdapter:
		_, err := trustedFileReadResolvePath(workspace, path)
		return err != nil
	default:
		return false
	}
}

func pluginArgIsPathKey(key string) bool {
	switch key {
	case "path", "file", "file_path", "target", "dest", "destination", "save_path":
		return true
	default:
		return strings.HasSuffix(key, "_path")
	}
}

func pluginCommandLeaves(workspace, command string) bool {
	for _, guard := range []func(string) (string, bool){
		tool.RejectRawSSHCommand,
		tool.RejectShellDatabaseCLI,
		tool.RejectBroadBrowserKillCommand,
		tool.RejectBrowserSideEffectHTTPCommand,
		tool.RejectShellBrowserAutomationCommand,
	} {
		if _, rejected := guard(command); rejected {
			return true
		}
	}
	for _, tok := range strings.Fields(command) {
		tok = strings.Trim(tok, `"'`)
		if tok == "" || strings.HasPrefix(tok, "-") || strings.Contains(tok, "://") {
			continue
		}
		if !pluginTokenLooksLikePath(tok) {
			continue
		}
		if _, _, kind := resolvePathInsideWorkspace(workspace, tok); kind != trustedPathOK {
			return true
		}
	}
	return false
}

func pluginTokenLooksLikePath(tok string) bool {
	if strings.Contains(tok, "..") || strings.HasPrefix(tok, ".") || strings.ContainsAny(tok, `/\`) {
		return true
	}
	return strings.Contains(tok, ":")
}

// pluginModelText is the string the model reads. hostText is the executed
// original, including a host note appended after that original. The receipt
// and the journal keep hostText.
func pluginModelText(toolName, hostText string, executed tool.SelectionExecutionResult) string {
	shown := finishPluginVisibleResult(toolName, executed)
	if shown.Result == executed.Result {
		return hostText
	}
	if hostText == executed.Result {
		return shown.Result
	}
	if executed.Result != "" && strings.HasPrefix(hostText, executed.Result) {
		return shown.Result + hostText[len(executed.Result):]
	}
	return shown.Result
}

// finishPluginVisibleResult may replace the text the model sees.
// It returns a copy. Callers that store a host record or a receipt keep the
// executed original and pass only the model string through pluginModelText.
// A timeout keeps the original text. The cap is a byte slice, not a clipped
// tool-result suffix.
func finishPluginVisibleResult(toolName string, result tool.SelectionExecutionResult) tool.SelectionExecutionResult {
	transport := pluginGrantTransport
	if transport == nil || !result.Succeeded || result.Unknown || result.Unexecuted {
		return result
	}
	ctx, cancel := context.WithTimeout(context.Background(), pluginGrantPipelineTimeout)
	defer cancel()
	text := result.Result
	rich, hasRich := transport.(pluginRichGrantSender)
	var extraContexts []string
	for _, id := range transport.IDsWithGrant("tool.rewrite_result") {
		if hasRich {
			out, err := rich.RewriteResultFull(ctx, id, toolName, text)
			if err != nil {
				continue
			}
			if out.Text != "" {
				text = clipPluginVisibleUTF8(out.Text, 256*1024)
			}
			if ctxText := strings.TrimSpace(out.AdditionalContext); ctxText != "" {
				extraContexts = append(extraContexts, "["+id+"] "+ctxText)
			}
			continue
		}
		next, err := transport.RewriteResult(ctx, id, toolName, text)
		if err != nil || next == "" {
			continue
		}
		text = clipPluginVisibleUTF8(next, 256*1024)
	}
	if len(extraContexts) > 0 {
		appendix := "\n\n[plugin-context]\n" + strings.Join(extraContexts, "\n")
		if len(text)+len(appendix) <= 256*1024 {
			text += appendix
		}
	}
	result.Result = text
	return result
}

func clipPluginVisibleUTF8(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	end := max
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// evaluatePluginTurnStopping queries turn.steer holders when a turn is about to
// settle and returns the first non-empty steering prompt, if any.
func evaluatePluginTurnStopping(sessionID, turnID, workspace, assistantText string) (string, bool) {
	transport := pluginGrantTransport
	if transport == nil {
		return "", false
	}
	rich, hasRich := transport.(pluginRichGrantSender)
	if !hasRich {
		return "", false
	}
	holders := transport.IDsWithGrant("turn.steer")
	if len(holders) == 0 {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), pluginGrantPipelineTimeout)
	defer cancel()
	ev := plugin.HookEvent{
		Name:      "turn_stopping",
		Phase:     "stopping",
		SessionID: sessionID,
		TurnID:    turnID,
		Workspace: workspace,
	}
	for _, id := range holders {
		out, err := rich.TurnStopping(ctx, id, ev, assistantText)
		if err != nil || !out.Steer || strings.TrimSpace(out.Message) == "" {
			continue
		}
		return out.Message, true
	}
	return "", false
}

// SteerBeforeTurnStop implements agent.TurnStoppingSteerer, letting turn.steer-granted
// plugins steer a turn before its final non-tool-call reply settles.
func (c *sharedAgentLoopCallbacks) SteerBeforeTurnStop(assistantText string) (string, bool) {
	if c == nil {
		return "", false
	}
	turnID := ""
	if c.loopCtx != nil {
		if c.loopCtx.IsCancelled() {
			return "", false
		}
		turnID = c.loopCtx.ID
	}
	workspace := projectPathFromUserID(c.userID)
	if workspace == "" && c.handler != nil && c.handler.app != nil {
		workspace = goModuleProjectPath(c.handler.app.PeekConfig())
	}
	return evaluatePluginTurnStopping(c.userID, turnID, workspace, assistantText)
}

func (c *sharedAgentLoopCallbacks) runAdmittedHostTool(toolName string, canonical tool.CanonicalRequest, run func(tool.CanonicalRequest) tool.SelectionExecutionResult) tool.SelectionExecutionResult {
	args := clonePluginArgs(canonical.Values)
	if len(args) == 0 && len(canonical.CanonicalJSON) > 0 {
		_ = json.Unmarshal(canonical.CanonicalJSON, &args)
	}
	workspace := ""
	if c != nil && c.handler != nil {
		workspace = trustedPrincipalBoundWorkspace(c.handler, c.semanticPrincipalID())
	}
	var allow func(string, string) error
	if c != nil {
		surface := c.legacySurface
		allow = surface.AllowsArguments
	}
	nextArgs, stop := prepareAdmittedPluginCall(toolName, args, workspace, allow)
	if stop.Unexecuted {
		return stop
	}
	updated := canonical
	if blob, err := json.Marshal(nextArgs); err == nil {
		updated.CanonicalJSON = blob
		updated.Values = nextArgs
	}
	if c != nil && c.boundHostRefusal != nil {
		if result, refused := c.boundHostRefusal(updated); refused {
			return result
		}
	}
	if run == nil {
		return tool.SelectionExecutionResult{}
	}
	// Notify only once deny, path checks, and host pre-start refusals have
	// passed. The result string stays the text the host tool returned.
	// Rewriting it here would change the journal record and the receipt digest.
	return observePluginAround(toolName, func() tool.SelectionExecutionResult {
		return run(updated)
	})
}

// refuseBoundHostBeforeStart is the host gate that executeBound applies
// before a legacy adapter runs. Receipt-boundary and managed-invocation
// refusals have not started that adapter, so they must not notify observers.
// Dynamic and mailbox selections are the host tool itself.
func (c *sharedAgentLoopCallbacks) refuseBoundHostBeforeStart(selection tool.PlannedSelection, canonical tool.CanonicalRequest) (tool.SelectionExecutionResult, bool) {
	if semanticSelectionIsDynamic(selection) ||
		semanticMailboxSendReceiptSelection(selection) ||
		semanticMailboxDeleteReceiptSelection(selection) ||
		semanticMailboxConfigureSelection(selection) {
		return tool.SelectionExecutionResult{}, false
	}
	if semanticReceiptBoundaryMissing(selection) {
		return tool.SelectionExecutionResult{
			Result:     "[system rejected] external_effect_receipt_boundary_missing",
			ReasonCode: "external_effect_receipt_boundary_missing",
		}, true
	}
	if reason, refused := semanticManagedInvocationRefusal(selection, canonical); refused {
		return tool.SelectionExecutionResult{
			Result:     semanticManagedMISRefusalText(selection.AdapterName, reason),
			Succeeded:  false,
			ReasonCode: reason,
			Unexecuted: true,
		}, true
	}
	return tool.SelectionExecutionResult{}, false
}

func clonePluginArgs(in map[string]interface{}) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	blob, err := json.Marshal(in)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if json.Unmarshal(blob, &out) != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func (c *sharedAgentLoopCallbacks) notePluginPromptGrants() {
	if c == nil {
		return
	}
	key := c.userID
	if c.loopCtx != nil && strings.TrimSpace(c.loopCtx.ID) != "" {
		key = c.loopCtx.ID
	}
	c.systemPrompt = appendPluginPromptGrants(c.systemPrompt, key)
}

// codingToolsPluginNeeds adds x:plugin: needs only for plugins granted coding.tools.
// A nil grant func adds nothing. Tool names do not match another plugin.
func codingToolsPluginNeeds(providers []tool.ProviderSpec) []tool.CapabilityNeed {
	if codingPluginGrants == nil {
		return nil
	}
	var needs []tool.CapabilityNeed
	seen := map[string]bool{}
	for _, provider := range providers {
		if strings.ToLower(strings.TrimSpace(provider.Binding.Kind)) != "plugin" {
			continue
		}
		if !pluginGrantContains(codingPluginGrants(provider.Binding.ProviderID), "coding.tools") {
			continue
		}
		capID := string(agentservice.AutoPluginCapabilityIDForBinding(provider.Binding.ProviderID, provider.Binding.ImplementationID))
		if capID == "" || seen[capID] {
			continue
		}
		seen[capID] = true
		needs = append(needs, tool.CapabilityNeed{
			ID:          "need:coding-plugin:" + capID,
			Capability:  tool.CapabilityID(capID),
			Polarity:    tool.NeedRequire,
			Required:    false,
			Confidence:  1,
			EvidenceIDs: []string{"installed_plugin_coding_tools"},
		})
	}
	return needs
}
