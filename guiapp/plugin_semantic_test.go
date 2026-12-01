package guiapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/plugin"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func TestGoModuleFeatureEnabledIsOptIn(t *testing.T) {
	if pluginsFeatureEnabled(nil) || pluginsFeatureEnabled(&corelib.AppConfig{}) {
		t.Fatal("nil config and a nil switch must stay off")
	}
	off := false
	if pluginsFeatureEnabled(&corelib.AppConfig{PluginsEnabled: &off}) {
		t.Fatal("explicit false must stay off")
	}
	on := true
	if !pluginsFeatureEnabled(&corelib.AppConfig{PluginsEnabled: &on}) {
		t.Fatal("explicit true must enable plugins")
	}
}

func TestGoModuleStartupOffClearsHooks(t *testing.T) {
	prevSource := installedPluginCatalogSource
	prevNotify := pluginObserverNotify
	prevTransport := pluginGrantTransport
	prevAsk := pluginPromptAsk
	prevHolders := pluginPromptHolders
	prevCoding := codingPluginGrants
	t.Cleanup(func() {
		installedPluginCatalogSource = prevSource
		pluginObserverNotify = prevNotify
		pluginGrantTransport = prevTransport
		pluginPromptAsk = prevAsk
		pluginPromptHolders = prevHolders
		codingPluginGrants = prevCoding
	})
	installedPluginCatalogSource = func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller) {
		return nil, nil
	}
	pluginObserverNotify = func(string, string, string) bool { return true }
	pluginGrantTransport = grantSpy{}
	pluginPromptAsk = func(string, string) (string, error) { return "x", nil }
	pluginPromptHolders = func(string) []string { return []string{"hello"} }
	codingPluginGrants = func(string) []string { return []string{"coding.tools"} }
	(&App{}).startGoModuleSupervisor(&corelib.AppConfig{})
	if installedPluginCatalogSource != nil || pluginObserverNotify != nil || pluginGrantTransport != nil || pluginPromptAsk != nil || pluginPromptHolders != nil || codingPluginGrants != nil {
		t.Fatal("an off switch must clear catalog, observer, grant, prompt, and coding hooks")
	}
}

func TestGoModuleStartupOnUnderTestLeavesHooks(t *testing.T) {
	prevSource := installedPluginCatalogSource
	prevTransport := pluginGrantTransport
	prevCoding := codingPluginGrants
	t.Cleanup(func() {
		installedPluginCatalogSource = prevSource
		pluginGrantTransport = prevTransport
		codingPluginGrants = prevCoding
	})
	called := false
	installedPluginCatalogSource = func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller) {
		called = true
		return nil, nil
	}
	pluginGrantTransport = grantSpy{}
	codingPluginGrants = func(string) []string { return []string{"coding.tools"} }
	on := true
	app := &App{}
	app.startGoModuleSupervisor(&corelib.AppConfig{PluginsEnabled: &on})
	if app.goModule != nil {
		t.Fatal("a test process must not open the user trust store or start a supervisor")
	}
	if installedPluginCatalogSource == nil || pluginGrantTransport == nil || codingPluginGrants == nil {
		t.Fatal("an on switch under test must leave the catalog source and grant hooks in place")
	}
	_, _ = installedPluginCatalogSource()
	if !called {
		t.Fatal("catalog source was replaced")
	}
	if grants := codingPluginGrants("hello"); len(grants) != 1 || grants[0] != "coding.tools" {
		t.Fatalf("coding grants were replaced: %+v", grants)
	}
}

func TestGoModuleObserveKeepsOriginalResult(t *testing.T) {
	prev := pluginObserverNotify
	t.Cleanup(func() { pluginObserverNotify = prev })
	var phases []string
	pluginObserverNotify = func(phase, toolName, outcome string) bool {
		phases = append(phases, phase+":"+toolName+":"+outcome)
		return true
	}
	result := observePluginAround("echo", func() tool.SelectionExecutionResult {
		return tool.SelectionExecutionResult{Succeeded: true, Result: "original"}
	})
	if !result.Succeeded || result.Result != "original" {
		t.Fatalf("observer changed the result: %#v", result)
	}
	if len(phases) != 2 || phases[0] != "pre_tool_call:echo:" || phases[1] != "post_tool_call:echo:ok" {
		t.Fatalf("phases=%v", phases)
	}
}

func TestGoModuleJournalCanonicalErrorDoesNotNotify(t *testing.T) {
	prev := pluginObserverNotify
	t.Cleanup(func() { pluginObserverNotify = prev })
	notified := 0
	pluginObserverNotify = func(string, string, string) bool {
		notified++
		return true
	}
	called := false
	result, ran := dispatchAdmittedJournalTool(errors.New("bad"), "echo", func() tool.SelectionExecutionResult {
		called = true
		return tool.SelectionExecutionResult{Succeeded: true, Result: "ran"}
	})
	if ran || called || notified != 0 || result.Result != "" {
		t.Fatalf("ran=%v called=%v notified=%d result=%#v", ran, called, notified, result)
	}
	var outcome string
	pluginObserverNotify = func(phase, toolName, got string) bool {
		notified++
		if phase == "post_tool_call" {
			outcome = got
		}
		return true
	}
	result, ran = dispatchAdmittedJournalTool(nil, "echo", func() tool.SelectionExecutionResult {
		return (&sharedAgentLoopCallbacks{}).runAdmittedHostTool("echo", tool.CanonicalRequest{}, func(tool.CanonicalRequest) tool.SelectionExecutionResult {
			return tool.SelectionExecutionResult{Succeeded: false, Result: "kept"}
		})
	})
	if !ran || result.Result != "kept" || notified != 2 || outcome != "error" {
		t.Fatalf("ran=%v notified=%d outcome=%q result=%#v", ran, notified, outcome, result)
	}
}

func TestGoModuleUnknownSendsNoPost(t *testing.T) {
	prev := pluginObserverNotify
	t.Cleanup(func() { pluginObserverNotify = prev })
	var phases []string
	pluginObserverNotify = func(phase, toolName, outcome string) bool {
		phases = append(phases, phase+":"+toolName+":"+outcome)
		return false
	}
	result := observePluginAround("echo", func() tool.SelectionExecutionResult {
		return tool.SelectionExecutionResult{Unknown: true, Result: "lost"}
	})
	if !result.Unknown || result.Result != "lost" || len(phases) != 1 || phases[0] != "pre_tool_call:echo:" {
		t.Fatalf("phases=%v result=%#v", phases, result)
	}
}

func TestGoModuleCoordinatedDispatchReason(t *testing.T) {
	if !coordinatedDynamicDispatchReason("plugin_tool_error") {
		t.Fatal("a parsed plugin failure is a finished dispatch")
	}
	if coordinatedDynamicDispatchReason("dynamic_effect_execution_unknown") {
		t.Fatal("a lost plugin process must not skip the generic completion path")
	}
	if !coordinatedDynamicDispatchReason("mcp_tool_error") || !coordinatedDynamicDispatchReason("dynamic_binding_stale") {
		t.Fatal("existing dynamic reasons must stay finished")
	}
}

func TestGoModuleNamedEchoNeed(t *testing.T) {
	contract, err := agentservice.NewPluginToolContract("hello", "echo")
	if err != nil {
		t.Fatal(err)
	}
	provider, _, _, err := agentservice.ProjectPluginDynamicProvider(agentservice.PluginToolEntry{
		PluginID: "hello", ToolName: "echo", Contract: contract,
		InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := tool.NewCapabilityRegistry("plugin-pin-v1")
	needs, pins := semanticNamedPluginNeeds("please echo this", registry, []tool.ProviderSpec{provider})
	if len(needs) != 1 || needs[0].Capability != "x:plugin:hello:echo" || needs[0].EvidenceIDs[0] != "named:plugin_tool" || !needs[0].Required {
		t.Fatalf("needs=%#v", needs)
	}
	if len(pins) != 1 || pins[0].Kind != "plugin" || pins[0].ProviderID != "hello" || pins[0].ImplementationID != "echo" {
		t.Fatalf("pins=%#v", pins)
	}
	if again, _ := semanticNamedPluginNeeds("hello there", registry, []tool.ProviderSpec{provider}); len(again) != 0 {
		t.Fatalf("plugin id pinned tools: %#v", again)
	}
	rendered, renderedPins := semanticNamedPluginNeeds("run plugin__hello__echo", registry, []tool.ProviderSpec{provider})
	if len(rendered) != 1 || rendered[0].Capability != needs[0].Capability || len(renderedPins) != 1 {
		t.Fatalf("rendered needs=%#v pins=%#v", rendered, renderedPins)
	}
}

func TestGoModuleAttachDropsContractLessEntry(t *testing.T) {
	prev := installedPluginCatalogSource
	t.Cleanup(func() { installedPluginCatalogSource = prev })
	contract, err := agentservice.NewPluginToolContract("hello", "echo")
	if err != nil {
		t.Fatal(err)
	}
	installedPluginCatalogSource = func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller) {
		return []agentservice.PluginToolEntry{
			{PluginID: "hello", ToolName: "echo", Contract: contract, InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}},
			{PluginID: "hello", ToolName: "bare"},
		}, nil
	}
	catalog, err := agentservice.BuildDynamicSemanticCatalog(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := attachInstalledPluginProviders(&catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Providers) != 1 || catalog.Providers[0].Binding.Kind != "plugin" || catalog.Providers[0].Binding.ImplementationID != "echo" {
		t.Fatalf("providers=%#v", catalog.Providers)
	}
	needs := semanticNeedsWithInstalledPlugins(nil, catalog.Providers)
	if len(needs) != 1 || needs[0].ID != "need:~installed-plugin:x:plugin:hello:echo" || needs[0].Required || needs[0].EvidenceIDs[0] != "installed_plugin" {
		t.Fatalf("needs=%#v", needs)
	}
}

func TestGoModuleSwitchRollsBackSidecars(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.PetEnabled = false
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	prevSource := installedPluginCatalogSource
	prevNotify := pluginObserverNotify
	prevTransport := pluginGrantTransport
	prevAsk := pluginPromptAsk
	prevHolders := pluginPromptHolders
	prevCoding := codingPluginGrants
	prevRoots := goModuleInstallRoots
	t.Cleanup(func() {
		installedPluginCatalogSource = prevSource
		pluginObserverNotify = prevNotify
		pluginGrantTransport = prevTransport
		pluginPromptAsk = prevAsk
		pluginPromptHolders = prevHolders
		codingPluginGrants = prevCoding
		goModuleInstallRoots = prevRoots
	})
	user := t.TempDir()
	project := t.TempDir()
	kept := filepath.Join(user, "hello")
	if err := os.MkdirAll(kept, 0o755); err != nil {
		t.Fatal(err)
	}
	goModuleInstallRoots = func(string) (string, string) { return user, project }
	installedPluginCatalogSource = func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller) {
		return nil, nil
	}
	pluginObserverNotify = func(string, string, string) bool { return true }
	pluginGrantTransport = grantSpy{}
	pluginPromptAsk = func(string, string) (string, error) { return "kept", nil }
	pluginPromptHolders = func(string) []string { return []string{"hello"} }
	codingPluginGrants = func(string) []string { return []string{"coding.tools"} }

	turnedOn, err := app.PatchConfigFields(map[string]interface{}{"plugins_enabled": true})
	if err != nil {
		t.Fatal(err)
	}
	if turnedOn.PluginsEnabled == nil || !*turnedOn.PluginsEnabled {
		t.Fatalf("switch = %#v", turnedOn.PluginsEnabled)
	}
	if app.goModule != nil {
		t.Fatal("turning the switch on under test opened the trust store")
	}
	if installedPluginCatalogSource == nil || pluginObserverNotify == nil || codingPluginGrants == nil {
		t.Fatal("turning the switch on under test cleared hooks that were already installed")
	}

	sup := plugin.NewGoModuleSupervisor(nil)
	app.goModule = &goModuleRuntime{supervisor: sup}
	var events []string
	app.testEmit = func(name string, _ ...interface{}) { events = append(events, name) }

	turnedOff, err := app.PatchConfigFields(map[string]interface{}{"plugins_enabled": false})
	if err != nil {
		t.Fatal(err)
	}
	if turnedOff.PluginsEnabled == nil || *turnedOff.PluginsEnabled {
		t.Fatalf("switch = %#v", turnedOff.PluginsEnabled)
	}
	if installedPluginCatalogSource != nil || pluginObserverNotify != nil || pluginGrantTransport != nil || pluginPromptAsk != nil || pluginPromptHolders != nil || codingPluginGrants != nil {
		t.Fatal("an off switch left plugin catalog, observer, grant, prompt, or coding hooks")
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("off switch removed the install dir: %v", err)
	}
	if len(events) != 1 || events[0] != "go-plugin-state" {
		t.Fatalf("preview refresh events=%v", events)
	}
	if app.goModule == nil || app.goModule.supervisor != sup {
		t.Fatal("off switch dropped the supervisor")
	}

	deleted, err := app.PatchConfigFields(map[string]interface{}{"plugins_enabled": nil})
	if err != nil {
		t.Fatal(err)
	}
	if deleted.PluginsEnabled != nil {
		t.Fatalf("deleted switch = %#v", deleted.PluginsEnabled)
	}
	if len(events) != 1 {
		t.Fatalf("deleting an already-off switch emitted again: %v", events)
	}

	restored, err := app.PatchConfigFields(map[string]interface{}{"plugins_enabled": true})
	if err != nil {
		t.Fatal(err)
	}
	if restored.PluginsEnabled == nil || !*restored.PluginsEnabled {
		t.Fatalf("switch = %#v", restored.PluginsEnabled)
	}
	if app.goModule == nil || app.goModule.supervisor != sup || app.goModule.trust != nil {
		t.Fatal("turning the switch back on replaced the supervisor or opened the trust store")
	}
	if installedPluginCatalogSource == nil || codingPluginGrants == nil || pluginObserverNotify == nil {
		t.Fatal("turning the switch back on left the catalog detached")
	}
	entries, _ := installedPluginCatalogSource()
	if len(entries) != 0 {
		t.Fatalf("empty install published tools: %#v", entries)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("turn on removed the install dir: %v", err)
	}
	if _, err := app.PatchConfigFields(map[string]interface{}{"plugins_enabled": "yes"}); err == nil {
		t.Fatal("a non-boolean switch was accepted")
	}
}

func TestObservedPluginFamilyWhileCompiling(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.PetEnabled = false
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.closeSemanticInvocationStore)
	app.mcpRegistry = NewMCPRegistry(app)

	user := t.TempDir()
	project := t.TempDir()
	prevRoots := goModuleInstallRoots
	prevCfg := pluginHostConfigFn
	prevSource := installedPluginCatalogSource
	t.Cleanup(func() {
		goModuleInstallRoots = prevRoots
		pluginHostConfigFn = prevCfg
		installedPluginCatalogSource = prevSource
	})
	goModuleInstallRoots = func(string) (string, string) { return user, project }
	enabled := false
	pluginHostConfigFn = func(*App) corelib.AppConfig {
		out := corelib.AppConfig{}
		if enabled {
			on := true
			out.PluginsEnabled = &on
		}
		return out
	}
	contract, err := agentservice.NewPluginToolContract("hello", "echo")
	if err != nil {
		t.Fatal(err)
	}
	installedPluginCatalogSource = func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller) {
		return []agentservice.PluginToolEntry{{
			PluginID: "hello", ToolName: "echo", Contract: contract,
			InputSchema: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
		}}, nil
	}
	h := &IMMessageHandler{app: app}
	ctx := context.Background()

	off, err := h.semanticDynamicInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if off.coverage.State != tool.CatalogCoverageComplete || semanticCoverageIncludesKind(off.coverage, "plugin") || len(off.pluginEntries) != 0 {
		t.Fatalf("switch off inventory state=%s families=%d entries=%d", off.coverage.State, len(off.coverage.Families), len(off.pluginEntries))
	}

	enabled = true
	ready, err := h.semanticDynamicInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ready.coverage.State != tool.CatalogCoverageComplete || pluginCoverageReason(t, ready, "") != tool.CatalogCoverageComplete {
		t.Fatalf("empty install plugin coverage=%+v state=%s", ready.coverage.ForProviderKind("plugin"), ready.coverage.State)
	}
	if len(ready.pluginEntries) != 1 || ready.pluginEntries[0].ToolName != "echo" {
		t.Fatalf("ready entries=%#v", ready.pluginEntries)
	}

	writeGoModuleInstall(t, project, "hello", plugin.StatusRunning)
	writeGoModuleInstall(t, user, "hello", plugin.StatusCompiling)
	shadowed, err := h.semanticDynamicInventoryForPrincipal(ctx, semanticDesktopContractPrincipal())
	if err != nil {
		t.Fatal(err)
	}
	if shadowed.coverage.State != tool.CatalogCoverageComplete || pluginCoverageReason(t, shadowed, "") != tool.CatalogCoverageComplete {
		t.Fatalf("shadowed compile marked the family: %+v", shadowed.coverage.ForProviderKind("plugin"))
	}

	writeGoModuleInstall(t, user, "slow", plugin.StatusCompiling)
	inventory, err := h.semanticDynamicInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	principalInventory, err := h.semanticDynamicInventoryForPrincipal(ctx, semanticDesktopContractPrincipal())
	if err != nil {
		t.Fatal(err)
	}
	mcpOnly, err := h.semanticInstalledMCPInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range []semanticDynamicInventory{inventory, principalInventory, mcpOnly} {
		if got.coverage.State != tool.CatalogCoverageComplete {
			t.Fatalf("compiling plugin flipped the catalog: %+v", got.coverage)
		}
		if pluginCoverageReason(t, got, tool.CatalogCoverageReasonNotReady) == tool.CatalogCoverageComplete {
			t.Fatalf("plugin family stayed complete: %+v", got.coverage.ForProviderKind("plugin"))
		}
		if got.coverage.ForProviderKind("mcp").State != tool.CatalogCoverageComplete {
			t.Fatalf("mcp family=%+v", got.coverage.ForProviderKind("mcp"))
		}
		if len(got.pluginEntries) != 1 || got.pluginEntries[0].PluginID != "hello" {
			t.Fatalf("entries=%#v", got.pluginEntries)
		}
	}
	if semanticCoverageIncludesKind(mcpOnly.coverage, "skill") {
		t.Fatal("mcp-only inventory gained a skill family")
	}
	enabled = false
	closed, err := h.semanticDynamicInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if closed.coverage.State != tool.CatalogCoverageComplete || semanticCoverageIncludesKind(closed.coverage, "plugin") || len(closed.pluginEntries) != 0 {
		t.Fatalf("a compiling tree marked the catalog while the switch was off: state=%s plugin=%v entries=%d", closed.coverage.State, semanticCoverageIncludesKind(closed.coverage, "plugin"), len(closed.pluginEntries))
	}
	enabled = true

	live := tool.PlannedSelection{Provider: tool.ProviderBinding{Kind: "plugin", ProviderID: "hello", ImplementationID: "echo"}}
	if rejected, ok := semanticDynamicCatalogRejectionForSelection(inventory, nil, live); ok {
		t.Fatalf("observed plugin waited: %#v", rejected)
	}
	compiling := tool.PlannedSelection{Provider: tool.ProviderBinding{Kind: "plugin", ProviderID: "slow", ImplementationID: "build"}}
	rejected, ok := semanticDynamicCatalogRejectionForSelection(inventory, nil, compiling)
	if !ok || rejected.ReasonCode != tool.CatalogCoverageReasonNotReady {
		t.Fatalf("compiling plugin admitted: %#v ok=%v", rejected, ok)
	}
	mcpCall := tool.PlannedSelection{Provider: tool.ProviderBinding{Kind: "mcp", ProviderID: "none", ImplementationID: "none"}}
	if rejected, ok := semanticDynamicCatalogRejectionForSelection(inventory, nil, mcpCall); ok {
		t.Fatalf("mcp call waited on a plugin compile: %#v", rejected)
	}

	coding, err := h.codingDynamicCatalogForIdentity(ctx, &trustedCodingInvocationIdentity{
		TenantID: "desktop", PrincipalID: "principal", SessionID: "s", RootTaskID: "task", TurnID: "turn",
	})
	if err != nil {
		t.Fatal(err)
	}
	if coding.Coverage.State != tool.CatalogCoverageComplete || coding.Coverage.ForProviderKind("plugin").ReasonCode != tool.CatalogCoverageReasonNotReady {
		t.Fatalf("coding catalog=%+v", coding.Coverage)
	}

	cb := &sharedAgentLoopCallbacks{
		handler:         h,
		semanticSurface: &semanticCallSurface{scope: tool.InvocationScope{PrincipalID: "user-1"}},
	}
	result, handled := cb.executeSemanticDynamicProviderWithContext(ctx, compiling, `{}`)
	if !handled || result.ReasonCode != tool.CatalogCoverageReasonNotReady {
		t.Fatalf("execute admitted a compiling plugin: %#v handled=%v", result, handled)
	}
	result, handled = cb.executeSemanticDynamicProviderWithContext(ctx, live, `{}`)
	if result.ReasonCode == tool.CatalogCoverageReasonNotReady || result.ReasonCode == "dynamic_catalog_incomplete" || result.ReasonCode == "catalog_incomplete" {
		t.Fatalf("execute held an observed plugin: %#v handled=%v", result, handled)
	}
}

func pluginCoverageReason(t *testing.T, inventory semanticDynamicInventory, reason string) tool.CatalogCoverageState {
	t.Helper()
	coverage := inventory.coverage.ForProviderKind("plugin")
	if coverage.ReasonCode != reason {
		t.Fatalf("plugin coverage=%+v want reason %q", coverage, reason)
	}
	return coverage.State
}

func writeGoModuleInstall(t *testing.T, root, name, status string) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "name: " + name + "\nmanifest_version: 1\ntype: go_module\ngo_module:\n  module: example.com/" + name + "\n  entry: .\n"
	if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := plugin.WriteModuleState(dir, plugin.ModuleState{Enabled: true, Status: status}); err != nil {
		t.Fatal(err)
	}
}
