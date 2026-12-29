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

// pluginLifecycleNotify fans out non-tool lifecycle events (turn_start, turn_end,
// session_start, session_end, tool_result) to subscribed healthy sidecars.
var pluginLifecycleNotify func(ev plugin.HookEvent)

// pluginObserverFanout is the shared cap for one observer event.
// Each sidecar still has its own request timeout; this bound stops the
// fan-out from waiting for them one after another.
const pluginObserverFanout = 2 * time.Second

func (a *App) attachGoModuleRuntime(supervisor *plugin.GoModuleSupervisor) {
	if supervisor == nil {
		return
	}
	supervisor.SetHostServices(plugin.HostServiceCallbacks{
		Notify: func(pluginName, level, title, text string) {
			if a == nil {
				return
			}
			a.emitEvent("plugin-notification", map[string]string{
				"plugin": pluginName,
				"level":  level,
				"title":  title,
				"text":   text,
			})
		},
		SessionInfo: func(sessionID string) plugin.HostSessionInfo {
			proj := ""
			if a != nil {
				proj = goModuleProjectPath(a.PeekConfig())
			}
			ws := projectPathFromUserID(sessionID)
			if ws == "" {
				ws = proj
			}
			return plugin.HostSessionInfo{
				SessionID:  sessionID,
				Workspace:  ws,
				ProjectDir: proj,
			}
		},
		InjectContext: queuePluginInjectedContext,
		OnLifecycle: func(_ string) {
			invalidatePluginPromptGrants()
		},
	})
	installedPluginCatalogSource = func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller) {
		return pluginCatalogFromSupervisor(supervisor)
	}
	pluginObserverNotify = func(phase, toolName, outcome string) bool {
		return notifyGoModuleObservers(supervisor, phase, toolName, outcome)
	}
	pluginLifecycleNotify = func(ev plugin.HookEvent) {
		notifyGoModuleLifecycle(supervisor, ev)
	}
	pluginCommandRunner = supervisor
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
		installedPluginCatalogSource = nil
		pluginObserverNotify = nil
		pluginLifecycleNotify = nil
		pluginCommandRunner = nil
		pluginGrantTransport = nil
		pluginPromptHolders = nil
		pluginPromptAsk = nil
		codingPluginGrants = nil
		invalidatePluginPromptGrants()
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
		schema := mergePluginToolRequired(item.Tool.InputSchema, item.Tool.Required)
		entries = append(entries, agentservice.PluginToolEntry{
			PluginID:    item.PluginID,
			ToolName:    item.Tool.Name,
			InputSchema: schema,
			Contract:    contract,
		})
	}
	if len(entries) == 0 {
		return nil, nil
	}
	return entries, goModuleCaller{supervisor: supervisor}
}

// mergePluginToolRequired ensures Tool.Required from the sidecar SDK is projected
// into the JSON schema's "required" property so the model sees required parameters.
func mergePluginToolRequired(schema map[string]any, required []string) map[string]any {
	if len(required) == 0 {
		return schema
	}
	out := make(map[string]any, len(schema)+2)
	for k, v := range schema {
		out[k] = v
	}
	if _, hasType := out["type"]; !hasType {
		out["type"] = "object"
	}
	if _, hasReq := out["required"]; !hasReq {
		req := make([]any, 0, len(required))
		for _, r := range required {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				req = append(req, trimmed)
			}
		}
		if len(req) > 0 {
			out["required"] = req
		}
	}
	return out
}

type pluginCallMetaContextKey struct{}

type pluginCallMeta struct {
	SessionID  string
	Workspace  string
	OnProgress func(text string, percent int)
}

func withPluginCallMeta(ctx context.Context, meta pluginCallMeta) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, pluginCallMetaContextKey{}, meta)
}

func pluginCallMetaFromContext(ctx context.Context) pluginCallMeta {
	if ctx == nil {
		return pluginCallMeta{}
	}
	meta, _ := ctx.Value(pluginCallMetaContextKey{}).(pluginCallMeta)
	return meta
}

type goModuleCaller struct {
	supervisor *plugin.GoModuleSupervisor
}

func (c goModuleCaller) CallPluginTool(ctx context.Context, pluginID, toolName string, args map[string]interface{}) (agentservice.PluginCallResult, error) {
	if c.supervisor == nil {
		return agentservice.PluginCallResult{}, errPluginCallerUnavailable
	}
	meta := pluginCallMetaFromContext(ctx)
	msg, err := c.supervisor.CallToolWithOptions(ctx, pluginID, toolName, args, plugin.CallToolOptions{
		SessionID:  meta.SessionID,
		Workspace:  meta.Workspace,
		OnProgress: meta.OnProgress,
	})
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

func notifyGoModuleLifecycle(supervisor *plugin.GoModuleSupervisor, ev plugin.HookEvent) {
	if supervisor == nil || strings.TrimSpace(ev.Name) == "" {
		return
	}
	ids := supervisor.HealthyObservers(ev.Name)
	if len(ids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pluginObserverFanout)
	defer cancel()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if _, err := supervisor.HookEvent(ctx, id, ev); err != nil {
				log.Printf("[plugin] lifecycle_event plugin=%s event=%s: %v", id, ev.Name, err)
			}
		}(id)
	}
	wg.Wait()
}

func emitPluginLifecycleEvent(eventName, phase, sessionID, turnID, workspace, outcome string) {
	notify := pluginLifecycleNotify
	if notify == nil {
		return
	}
	go notify(plugin.HookEvent{
		Name:      eventName,
		Phase:     phase,
		SessionID: sessionID,
		TurnID:    turnID,
		Workspace: workspace,
		Outcome:   outcome,
	})
}

func observerWirePhase(event string) string {
	switch event {
	case "pre_tool_call":
		return "pre"
	case "post_tool_call":
		return "post"
	case "tool_result":
		return "result"
	case "turn_start", "session_start":
		return "start"
	case "turn_end", "session_end":
		return "end"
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
	notify("tool_result", toolName, outcome)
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
