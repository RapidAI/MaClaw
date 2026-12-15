package guiapp

import (
	"context"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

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

// installedPluginCatalogSource is the live tool list the semantic catalog
// attaches. Tests set it.
var installedPluginCatalogSource func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller)

// pluginObserverNotify fires when an admitted host call is about to run.
// A denial or a path refusal returns before this is called. A nil notify is
// a no-op. The bool reports a discarded mutation and never changes the result.
var pluginObserverNotify func(phase, toolName, outcome string) bool

// pluginObserverFanout is the shared cap for one observer event.
// Each sidecar still has its own request timeout; this bound stops the
// fan-out from waiting for them one after another.
const pluginObserverFanout = 2 * time.Second

func (a *App) attachGoModuleRuntime(supervisor *plugin.GoModuleSupervisor) {
	if supervisor == nil {
		return
	}
	installedPluginCatalogSource = func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller) {
		return pluginCatalogFromSupervisor(supervisor)
	}
	pluginObserverNotify = func(phase, toolName, outcome string) bool {
		return notifyGoModuleObservers(supervisor, phase, toolName, outcome)
	}
	adapter := goModuleGrantAdapter{supervisor: supervisor}
	pluginGrantTransport = adapter
	pluginPromptHolders = supervisor.GrantHolders
	pluginPromptAsk = func(id, kind string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		switch kind {
		case "session.context":
			return supervisor.SessionContext(ctx, id)
		default:
			return supervisor.PromptAppend(ctx, id)
		}
	}
	codingPluginGrants = supervisor.Grants
}

// syncGoModuleEnabled applies a live plugins_enabled change. Disabling stops
// every sidecar, detaches the runtime so no compile can start, and leaves the
// install directories on disk. Enabling starts the supervisor again.
func (a *App) syncGoModuleEnabled(cfg *corelib.AppConfig) {
	if a == nil {
		return
	}
	enabled := cfg != nil && cfg.IsPluginsEnabled()
	if !enabled {
		if a.goModule != nil {
			if sup := a.goModule.supervisor; sup != nil {
				sup.ReleaseInstalled()
			}
			a.goModule = nil
		}
		return
	}
	if a.goModule == nil {
		a.startGoModuleSupervisor(cfg)
	}
}

// startGoModuleSupervisor boots the go_module sidecar supervisor and attaches
// the catalog, observer, grant, and prompt hooks. plugins_enabled defaults
// off: when disabled nothing compiles or starts and no catalog is attached.
// A project change re-syncs through syncInstalledGoModules.
func (a *App) startGoModuleSupervisor(cfg *corelib.AppConfig) {
	if cfg == nil || !cfg.IsPluginsEnabled() {
		return
	}
	// Tests install the catalog source themselves. Opening the user trust
	// file here would write the real desktop store.
	if testing.Testing() {
		return
	}
	trust := plugin.NewTrustStore(nil)
	supervisor := plugin.NewGoModuleSupervisor(trust)
	supervisor.SetUIPortNotify(func(name, scope string, port int) {
		if a == nil {
			return
		}
		status := plugin.StatusRunning
		if port < 1 {
			status = plugin.StatusUnhealthy
		}
		a.emitGoPluginState(name, scope, status)
	})
	if a != nil {
		a.goModule = &goModuleRuntime{supervisor: supervisor, trust: trust}
	}
	a.attachGoModuleRuntime(supervisor)
	if a != nil {
		a.syncInstalledGoModules(goModuleProjectPath(cfg))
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
	ids := supervisor.HealthyObservers(phase)
	if len(ids) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), pluginObserverFanout)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	mutated := false
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			// The event names the tool and the outcome only. Argument text
			// and the result body stay on the host.
			changed, err := supervisor.HookEvent(ctx, id, plugin.HookEvent{
				Name: phase, Phase: observerWirePhase(phase), Tool: toolName, Outcome: outcome,
			})
			if err != nil {
				log.Printf("[plugin] hook_event plugin=%s phase=%s: %v", id, phase, err)
				return
			}
			if changed {
				log.Printf("[plugin] hook_mutation_ignored plugin=%s phase=%s tool=%s", id, phase, toolName)
				mu.Lock()
				mutated = true
				mu.Unlock()
			}
		}(id)
	}
	wg.Wait()
	return mutated
}

func observerWirePhase(event string) string {
	switch event {
	case "pre_tool_call":
		return "pre"
	case "post_tool_call":
		return "post"
	default:
		return ""
	}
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

// observePluginAround notifies subscribed plugins around one host call that
// has already passed deny and path checks. The returned result is the host
// result. A call that stays unexecuted or unknown sends no post_tool_call.
// A finished failure uses outcome error. A mutation report is discarded.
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
	if result.Unexecuted || result.Unknown {
		return result
	}
	outcome := "error"
	if result.Succeeded && !result.AwaitingReceipt {
		outcome = "ok"
	}
	notify("post_tool_call", toolName, outcome)
	return result
}

// dispatchAdmittedJournalTool runs an admitted journal call. A canonical
// validation error has not executed anything, so it does not notify.
// Observation happens inside the host run, after deny and path checks.
func dispatchAdmittedJournalTool(canonicalErr error, _ string, run func() tool.SelectionExecutionResult) (tool.SelectionExecutionResult, bool) {
	if canonicalErr != nil || run == nil {
		return tool.SelectionExecutionResult{}, false
	}
	return run(), true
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
