package agentservice

import (
	"context"
	"fmt"
	"strings"

	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
)

const (
	pluginDispatchMaxText  = 256 * 1024
	pluginDispatchMaxError = 4 * 1024
)

// PluginToolEntry is one tool a running go_module sidecar listed. Contract
// is host-published. An entry without one is quarantined and is not a
// catalog provider. Description text is not copied into the model prompt.
type PluginToolEntry struct {
	PluginID    string
	ToolName    string
	InputSchema map[string]interface{}
	Contract    DynamicCapabilityContract
}

// PluginToolBinding is the immutable target selected from one snapshot.
type PluginToolBinding struct {
	PluginID       string
	ToolName       string
	SchemaDigest   string
	ContractDigest string
}

func (b PluginToolBinding) StableID() string {
	return strings.Join([]string{strings.TrimSpace(b.PluginID), strings.TrimSpace(b.ToolName), strings.TrimSpace(b.ContractDigest)}, ":")
}

// PluginCallResult is the sidecar's parsed call_tool response. OK false is a
// finished tool failure. A transport error is returned separately and stays
// unknown.
type PluginCallResult struct {
	OK    bool
	Text  string
	Error string
}

// PluginToolCaller invokes one already-bound plugin tool. The catalog stores
// the caller on the binding so ExecuteSelectionWithEffects keeps its signature.
type PluginToolCaller interface {
	CallPluginTool(ctx context.Context, pluginID, toolName string, args map[string]interface{}) (PluginCallResult, error)
}

// PluginToolError is a parsed ok:false. It is not a lost process.
type PluginToolError struct {
	Message string
}

func (e *PluginToolError) Error() string {
	if e == nil {
		return "plugin tool failed"
	}
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		return "plugin tool failed"
	}
	return msg
}

type pluginRuntimeTarget struct {
	binding PluginToolBinding
	caller  PluginToolCaller
}

// NewPluginToolContract is the host-published contract for one listed tool.
// The effect class is external_effect. The plugin does not choose the
// capability id.
func NewPluginToolContract(pluginID, toolName string) (DynamicCapabilityContract, error) {
	capID, err := AutoPluginCapabilityID(pluginID, toolName)
	if err != nil {
		return DynamicCapabilityContract{}, err
	}
	return DynamicCapabilityContract{
		Provisions:       []coretool.CapabilityProvision{{Capability: capID, Quality: 1}},
		Effects:          []coretool.EffectClass{coretool.EffectExternalEffect},
		TrustTier:        coretool.TrustTierUnreviewed,
		StableBindingKey: strings.TrimSpace(pluginID) + ":" + string(capID) + ":" + strings.TrimSpace(toolName),
	}, nil
}

// BindPluginTool resolves one contract-backed tool. A missing contract is
// quarantined.
func BindPluginTool(entry PluginToolEntry) (PluginToolBinding, error) {
	pluginID := strings.TrimSpace(entry.PluginID)
	toolName := strings.TrimSpace(entry.ToolName)
	if pluginID == "" || toolName == "" {
		return PluginToolBinding{}, fmt.Errorf("plugin binding requires plugin and tool identity")
	}
	if err := entry.Contract.validate(); err != nil {
		return PluginToolBinding{}, fmt.Errorf("plugin tool %q/%q is quarantined: %w", pluginID, toolName, err)
	}
	return PluginToolBinding{
		PluginID:       pluginID,
		ToolName:       toolName,
		SchemaDigest:   coretool.SchemaDigest(canonicalMCPSchema(entry.InputSchema)),
		ContractDigest: entry.Contract.Digest(),
	}, nil
}

// CallBoundPlugin invokes the stored caller. A parsed ok:false is a typed
// *PluginToolError. A timeout or a dead process is the caller's error and
// stays unknown.
func CallBoundPlugin(ctx context.Context, caller PluginToolCaller, binding PluginToolBinding, args map[string]interface{}) (string, error) {
	if caller == nil {
		return "", fmt.Errorf("plugin_bound_execution_unavailable")
	}
	result, err := caller.CallPluginTool(ctx, binding.PluginID, binding.ToolName, args)
	if err != nil {
		return "", err
	}
	if !result.OK {
		msg := strings.TrimSpace(result.Error)
		if msg == "" {
			msg = "plugin tool failed"
		}
		return "", &PluginToolError{Message: clipPluginDispatchError(msg)}
	}
	return clipPluginDispatchText(result.Text), nil
}

func clipPluginDispatchText(s string) string {
	if len(s) <= pluginDispatchMaxText {
		return s
	}
	return s[:pluginDispatchMaxText] + "\n…[truncated]"
}

func clipPluginDispatchError(s string) string {
	if len(s) <= pluginDispatchMaxError {
		return s
	}
	return s[:pluginDispatchMaxError]
}
