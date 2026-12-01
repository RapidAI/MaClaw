package guiapp

import (
	"errors"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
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
	t.Cleanup(func() {
		installedPluginCatalogSource = prevSource
		pluginObserverNotify = prevNotify
	})
	installedPluginCatalogSource = func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller) {
		return nil, nil
	}
	pluginObserverNotify = func(string, string, string) bool { return true }
	(&App{}).startGoModuleSupervisor(&corelib.AppConfig{})
	if installedPluginCatalogSource != nil || pluginObserverNotify != nil {
		t.Fatal("an off switch must clear the catalog source and the observer")
	}
}

func TestGoModuleStartupOnUnderTestLeavesHooks(t *testing.T) {
	prevSource := installedPluginCatalogSource
	t.Cleanup(func() { installedPluginCatalogSource = prevSource })
	called := false
	installedPluginCatalogSource = func() ([]agentservice.PluginToolEntry, agentservice.PluginToolCaller) {
		called = true
		return nil, nil
	}
	on := true
	app := &App{}
	app.startGoModuleSupervisor(&corelib.AppConfig{PluginsEnabled: &on})
	if app.goModule != nil {
		t.Fatal("a test process must not open the user trust store or start a supervisor")
	}
	if installedPluginCatalogSource == nil {
		t.Fatal("an on switch under test must leave the catalog source in place")
	}
	_, _ = installedPluginCatalogSource()
	if !called {
		t.Fatal("catalog source was replaced")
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
	result, ran = dispatchAdmittedJournalTool(nil, "echo", func() tool.SelectionExecutionResult {
		return tool.SelectionExecutionResult{Succeeded: false, Result: "kept"}
	})
	if !ran || result.Result != "kept" || notified != 2 {
		t.Fatalf("ran=%v notified=%d result=%#v", ran, notified, result)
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
