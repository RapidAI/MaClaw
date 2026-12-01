package guiapp

import (
	"context"
	"log"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/plugin"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// goModuleRuntime is the desktop sidecar supervisor. app.go keeps this
// wrapper so the startup file does not import the plugin package.
type goModuleRuntime struct {
	supervisor *plugin.GoModuleSupervisor
	trust      *plugin.TrustStore
}

// pluginsFeatureEnabled reports the go_module switch. Nil and false are off.
func pluginsFeatureEnabled(cfg *corelib.AppConfig) bool {
	return cfg != nil && cfg.PluginsEnabled != nil && *cfg.PluginsEnabled
}

// installedPluginCatalogSource is the live tool list the semantic catalog
// attaches. Tests set it. Startup clears it while the switch is off.
var installedPluginCatalogSource func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller)

// pluginObserverNotify fires after a host call is admitted. A nil notify is
// a no-op. The bool reports a discarded mutation and never changes the result.
var pluginObserverNotify func(phase, toolName, outcome string) bool

func (a *App) startGoModuleSupervisor(cfg *corelib.AppConfig) {
	if !pluginsFeatureEnabled(cfg) {
		installedPluginCatalogSource = nil
		pluginObserverNotify = nil
		return
	}
	// Tests install the catalog source themselves. Opening the user trust
	// file here would write the real desktop store.
	if testing.Testing() {
		return
	}
	trust := plugin.NewTrustStore(nil)
	supervisor := plugin.NewGoModuleSupervisor(trust)
	if a != nil {
		a.goModule = &goModuleRuntime{supervisor: supervisor, trust: trust}
	}
	installedPluginCatalogSource = func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller) {
		return pluginCatalogFromSupervisor(supervisor)
	}
	pluginObserverNotify = func(phase, toolName, outcome string) bool {
		return notifyGoModuleObservers(supervisor, phase, toolName, outcome)
	}
}

func pluginCatalogFromSupervisor(supervisor *plugin.GoModuleSupervisor) ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller) {
	if supervisor == nil {
		return nil, nil
	}
	live := supervisor.LiveTools()
	entries := make([]agentservice.PluginToolEntry, 0, len(live))
	for _, item := range live {
		contract, err := agentservice.NewPluginToolContract(item.PluginID, item.Tool.Name)
		if err != nil {
			continue
		}
		entries = append(entries, agentservice.PluginToolEntry{
			PluginID:    item.PluginID,
			ToolName:    item.Tool.Name,
			InputSchema: item.Tool.InputSchema,
			Contract:    contract,
		})
	}
	if len(entries) == 0 {
		return nil, nil
	}
	return entries, goModuleCaller{supervisor: supervisor}
}

type goModuleCaller struct {
	supervisor *plugin.GoModuleSupervisor
}

func (c goModuleCaller) CallPluginTool(ctx context.Context, pluginID, toolName string, args map[string]interface{}) (agentservice.PluginCallResult, error) {
	if c.supervisor == nil {
		return agentservice.PluginCallResult{}, errPluginCallerUnavailable
	}
	msg, err := c.supervisor.CallTool(ctx, pluginID, toolName, args)
	if err != nil {
		return agentservice.PluginCallResult{}, err
	}
	return agentservice.PluginCallResult{OK: msg.OK, Text: msg.Text, Error: msg.Error}, nil
}

var errPluginCallerUnavailable = pluginCallerError("plugin_bound_execution_unavailable")

type pluginCallerError string

func (e pluginCallerError) Error() string { return string(e) }

func notifyGoModuleObservers(supervisor *plugin.GoModuleSupervisor, phase, toolName, outcome string) bool {
	if supervisor == nil {
		return false
	}
	seen := map[string]bool{}
	mutated := false
	for _, item := range supervisor.LiveTools() {
		if item.PluginID == "" || seen[item.PluginID] {
			continue
		}
		seen[item.PluginID] = true
		changed, err := supervisor.HookEvent(context.Background(), item.PluginID, plugin.HookEvent{
			Name: phase, Phase: phase, Tool: toolName, Outcome: outcome,
		})
		if err != nil {
			log.Printf("[plugin] hook_event plugin=%s phase=%s: %v", item.PluginID, phase, err)
		}
		if changed {
			log.Printf("[plugin] hook_mutation_ignored plugin=%s phase=%s tool=%s", item.PluginID, phase, toolName)
			mutated = true
		}
	}
	return mutated
}

// attachInstalledPluginProviders projects the live go_module tools onto a
// catalog that was built for MCP and skill. A nil source adds nothing. A
// contract-less entry is skipped by the catalog.
func attachInstalledPluginProviders(catalog *agentservice.DynamicSemanticCatalog) error {
	if catalog == nil || installedPluginCatalogSource == nil {
		return nil
	}
	entries, caller := installedPluginCatalogSource()
	if len(entries) == 0 {
		return nil
	}
	return catalog.AttachPluginDynamicProviders(entries, caller)
}

// observePluginAround notifies installed plugins around one admitted call.
// The returned result is the host result. A mutation report is discarded.
func observePluginAround(toolName string, run func() tool.SelectionExecutionResult) tool.SelectionExecutionResult {
	if run == nil {
		return tool.SelectionExecutionResult{}
	}
	notify := pluginObserverNotify
	if notify == nil {
		return run()
	}
	notify("pre_tool_call", toolName, "")
	result := run()
	outcome := "failed"
	if result.Succeeded && !result.Unknown && !result.AwaitingReceipt {
		outcome = "ok"
	}
	notify("post_tool_call", toolName, outcome)
	return result
}

// dispatchAdmittedJournalTool runs an admitted journal call. A canonical
// validation error has not executed anything, so it does not notify.
func dispatchAdmittedJournalTool(canonicalErr error, toolName string, run func() tool.SelectionExecutionResult) (tool.SelectionExecutionResult, bool) {
	if canonicalErr != nil || run == nil {
		return tool.SelectionExecutionResult{}, false
	}
	return observePluginAround(toolName, run), true
}

// coordinatedDynamicDispatchReason reports a finished dynamic dispatch the
// unified coordinator already recorded. A lost process stays on the generic
// completion path.
func coordinatedDynamicDispatchReason(reason string) bool {
	reason = strings.TrimSpace(reason)
	switch reason {
	case "dynamic_binding_stale", "mcp_tool_error", "plugin_tool_error":
		return true
	default:
		return strings.HasSuffix(reason, "_binding_stale") || strings.HasSuffix(reason, "_bound_execution_unavailable")
	}
}

// semanticNeedsWithInstalledPlugins adds one optional need for each live
// go_module tool. The tool is listed on the desktop assistant. A missing
// provider omits the need instead of failing the turn.
func semanticNeedsWithInstalledPlugins(needs []tool.CapabilityNeed, providers []tool.ProviderSpec) []tool.CapabilityNeed {
	seen := make(map[string]bool, len(needs))
	for _, need := range needs {
		seen[need.ID] = true
	}
	for _, provider := range providers {
		if strings.ToLower(strings.TrimSpace(provider.Binding.Kind)) != "plugin" {
			continue
		}
		capID := agentservice.AutoPluginCapabilityIDForBinding(provider.Binding.ProviderID, provider.Binding.ImplementationID)
		if capID == "" {
			continue
		}
		id := "need:~installed-plugin:" + string(capID)
		if seen[id] {
			continue
		}
		seen[id] = true
		needs = append(needs, tool.CapabilityNeed{
			ID:          id,
			Capability:  capID,
			Polarity:    tool.NeedRequire,
			Required:    false,
			Confidence:  1,
			EvidenceIDs: []string{"installed_plugin"},
		})
	}
	return needs
}
