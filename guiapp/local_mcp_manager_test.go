package guiapp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestLocalMCPManagerSyncFromConfigStartsEnabledServersWithoutAutoStart(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{
		{
			ID:        "enabled-no-autostart",
			Name:      "Enabled server",
			Command:   os.Args[0],
			Args:      []string{"-test.run=TestLocalMCPHelperProcess", "--", "helper-mcp"},
			Env:       map[string]string{"GO_WANT_HELPER_PROCESS": "1"},
			Disabled:  false,
			AutoStart: false,
		},
		{
			ID:        "disabled-server",
			Name:      "Disabled server",
			Command:   os.Args[0],
			Args:      []string{"-test.run=TestLocalMCPHelperProcess", "--", "helper-mcp"},
			Env:       map[string]string{"GO_WANT_HELPER_PROCESS": "1"},
			Disabled:  true,
			AutoStart: true,
		},
	}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	registry := NewMCPRegistry(app)
	manager := NewLocalMCPManager(registry)
	defer manager.StopAll()

	manager.SyncFromConfig()

	if !manager.IsRunning("enabled-no-autostart") {
		t.Fatalf("enabled local MCP server was not started")
	}
	if manager.IsRunning("disabled-server") {
		t.Fatalf("disabled local MCP server should not be running")
	}

	toolSets := manager.GetAllTools()
	if len(toolSets) != 1 {
		t.Fatalf("GetAllTools() returned %d tool sets, want 1", len(toolSets))
	}
	if toolSets[0].ServerID != "enabled-no-autostart" {
		t.Fatalf("GetAllTools()[0].ServerID = %q, want %q", toolSets[0].ServerID, "enabled-no-autostart")
	}
	if len(toolSets[0].Tools) != 1 || toolSets[0].Tools[0].Name != "ping" {
		t.Fatalf("unexpected tools discovered: %#v", toolSets[0].Tools)
	}
}

func TestLocalMCPManagerSyncFromConfigKeepsStartedProcessAlive(t *testing.T) {
	_, manager := newOnDemandManager(t, []corelib.LocalMCPServerEntry{
		newHelperLocalMCPServerEntry("sync-survives", false, false),
	})

	manager.SyncFromConfig()
	if !manager.IsRunning("sync-survives") {
		t.Fatal("enabled local MCP server was not started by sync")
	}
	// The per-sync context is canceled when SyncFromConfig returns. Give the
	// process watcher time to observe a kill if lifetime were still tied to it.
	time.Sleep(500 * time.Millisecond)
	if !manager.IsRunning("sync-survives") {
		t.Fatal("local MCP process exited after its starting sync returned")
	}
	if _, err := manager.CallTool("sync-survives", "ping", nil); err != nil {
		t.Fatalf("CallTool() after sync returned error = %v", err)
	}
}

func TestLocalMCPManagerSyncFromConfigCheckedSelectionOnlyStartsSelected(t *testing.T) {
	_, manager := newOnDemandManager(t, []corelib.LocalMCPServerEntry{
		newHelperLocalMCPServerEntry("selection-target", false, false),
		newHelperLocalMCPServerEntry("selection-unrelated-enabled", false, false),
	})

	if err := manager.SyncFromConfigCheckedSelectionContext(context.Background(), []string{"selection-target"}); err != nil {
		t.Fatalf("SyncFromConfigCheckedSelectionContext() error = %v", err)
	}
	if !manager.IsRunning("selection-target") {
		t.Fatal("selected local MCP server was not started")
	}
	if manager.IsRunning("selection-unrelated-enabled") {
		t.Fatal("unrelated enabled local MCP server must not be started by a selection sync")
	}
	if manager.configSyncFinished() {
		t.Fatal("selection sync must not mark the complete config launch set as observed")
	}
	time.Sleep(500 * time.Millisecond)
	if !manager.IsRunning("selection-target") {
		t.Fatal("selected local MCP process exited after selection sync returned")
	}
}

func TestLocalMCPManagerSyncFromConfigCheckedReportsStartupFailure(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{{
		ID:      "broken-local",
		Name:    "Broken local",
		Command: filepath.Join(tempHome, "does-not-exist-mcp.exe"),
	}}}); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	manager := NewLocalMCPManager(NewMCPRegistry(app))
	defer manager.StopAll()

	if err := manager.SyncFromConfigChecked(); err == nil || !strings.Contains(err.Error(), "start local MCP broken-local") {
		t.Fatalf("SyncFromConfigChecked() error = %v, want startup failure", err)
	}
	if manager.IsRunning("broken-local") {
		t.Fatal("failed local MCP server must not be reported as running")
	}
	if manager.configSyncInProgress() || !manager.configSyncFinished() {
		t.Fatal("a finished startup failure must close the sync attempt")
	}
}

func TestLocalMCPManagerManagedFailurePersistsRuntimeBlocker(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))
	oldBase := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(tempHome)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(oldBase) })

	app := &App{testHomeDir: tempHome}
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{{
		ID:      "managed-broken-local",
		Name:    "Managed broken local",
		Command: filepath.Join(tempHome, "does-not-exist-mcp.exe"),
		Source:  corelib.MCPSourceMarket,
		Capability: &corelib.MCPServerCapabilityRef{
			CapabilityID: "managed-capability",
		},
	}}}); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	manager := NewLocalMCPManager(NewMCPRegistry(app))
	defer manager.StopAll()
	if err := manager.SyncFromConfigChecked(); err == nil {
		t.Fatal("managed startup failure should be returned")
	}
	state, ok := loadMCPRuntimeSyncState("managed-broken-local")
	if !ok || state.Status != "pending" || state.Attempts != 1 {
		t.Fatalf("managed runtime state = %+v, ok=%v", state, ok)
	}
	if !app.mcpRuntimeSyncPending("managed-broken-local") {
		t.Fatal("managed startup failure must block runtime calls")
	}
}

func TestLocalMCPManagerReadinessPersistenceFailureIsReturned(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))
	oldBase := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(tempHome)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(oldBase) })

	entry := newHelperLocalMCPServerEntry("managed-readiness-persist-failure", false, false)
	entry.Source = corelib.MCPSourceMarket
	entry.Capability = &corelib.MCPServerCapabilityRef{CapabilityID: "managed-capability"}
	app := &App{testHomeDir: tempHome}
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{entry}}); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	statePath := mcpRuntimeSyncStatePath()
	if err := os.MkdirAll(statePath, 0o755); err != nil {
		t.Fatalf("MkdirAll(state path): %v", err)
	}
	manager := NewLocalMCPManager(NewMCPRegistry(app))
	defer manager.StopAll()
	if err := manager.recordRuntimeSyncReady(entry.ID); err == nil {
		t.Fatal("recordRuntimeSyncReady() returned nil for unreadable readiness state")
	}
}

func TestLocalMCPManagerSyncFromConfigCheckedContextHonorsCancellation(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{{
		ID:      "cancelled-local",
		Name:    "Cancelled local",
		Command: filepath.Join(tempHome, "does-not-exist-mcp.exe"),
	}}}); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	manager := NewLocalMCPManager(NewMCPRegistry(app))
	defer manager.StopAll()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := manager.SyncFromConfigCheckedContext(ctx); err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("SyncFromConfigCheckedContext() error = %v, want cancellation", err)
	}
	if manager.IsRunning("cancelled-local") {
		t.Fatal("cancelled local MCP sync must not start a process")
	}
	if manager.configSyncInProgress() || manager.configSyncFinished() {
		t.Fatal("a canceled sync was recorded as a finished attempt")
	}
}

func TestLocalMCPManagerResolveServerIDByName(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{newHelperLocalMCPServerEntry("enabled-no-autostart", false, false)}
	cfg.LocalMCPServers[0].Name = "brave-search"
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	registry := NewMCPRegistry(app)
	manager := NewLocalMCPManager(registry)
	defer manager.StopAll()
	manager.SyncFromConfig()

	resolved, err := manager.ResolveServerID("brave-search")
	if err != nil {
		t.Fatalf("ResolveServerID() error = %v", err)
	}
	if resolved != "enabled-no-autostart" {
		t.Fatalf("ResolveServerID() = %q, want %q", resolved, "enabled-no-autostart")
	}
}

func TestLocalMCPManagerResolveServerIDAmbiguousName(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{
		newHelperLocalMCPServerEntry("server-a", false, false),
		newHelperLocalMCPServerEntry("server-b", false, false),
	}
	cfg.LocalMCPServers[0].Name = "brave-search"
	cfg.LocalMCPServers[1].Name = "brave-search"
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	registry := NewMCPRegistry(app)
	manager := NewLocalMCPManager(registry)
	defer manager.StopAll()
	manager.SyncFromConfig()

	_, err = manager.ResolveServerID("brave-search")
	if err == nil || err.Error() != "local MCP server name \"brave-search\" is ambiguous; please use server id" {
		t.Fatalf("ResolveServerID() error = %v", err)
	}
}

func TestLocalMCPManagerResolveServerIDFindsConfiguredServerBeforeStart(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{newHelperLocalMCPServerEntry("configured-only", false, false)}
	cfg.LocalMCPServers[0].Name = "configured-name"
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	manager := NewLocalMCPManager(NewMCPRegistry(app))
	defer manager.StopAll()

	if got, err := manager.ResolveServerID("configured-only"); err != nil || got != "configured-only" {
		t.Fatalf("ResolveServerID(id) = %q, %v", got, err)
	}
	if got, err := manager.ResolveServerID("configured-name"); err != nil || got != "configured-only" {
		t.Fatalf("ResolveServerID(name) = %q, %v", got, err)
	}
}

func TestAppResolveMCPServerRefInitializesLocalManagerForConfiguredServer(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{newHelperLocalMCPServerEntry("configured-local", false, false)}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	resolved, isLocal, err := app.resolveMCPServerRef("configured-local")
	if err != nil || !isLocal || resolved != "configured-local" {
		t.Fatalf("resolveMCPServerRef() = (%q, %v, %v), want configured local", resolved, isLocal, err)
	}
	if app.localMCPManager == nil {
		t.Fatalf("resolveMCPServerRef should initialize local MCP manager")
	}
	app.localMCPManager.StopAll()
}

func TestLocalMCPManagerCallToolForOwnerUsesDedicatedClients(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{newHelperLocalMCPServerEntry("owner-scoped", false, false)}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	manager := NewLocalMCPManager(NewMCPRegistry(app))
	defer manager.StopAll()

	if _, err := manager.CallToolForOwner("agent-a", "owner-scoped", "ping", nil); err != nil {
		t.Fatalf("CallToolForOwner(agent-a) error = %v", err)
	}
	if _, err := manager.CallToolForOwner("agent-b", "owner-scoped", "ping", nil); err != nil {
		t.Fatalf("CallToolForOwner(agent-b) error = %v", err)
	}

	manager.mu.RLock()
	defer manager.mu.RUnlock()
	byOwner := manager.ownerClients["owner-scoped"]
	if len(byOwner) != 2 || byOwner["agent-a"] == nil || byOwner["agent-b"] == nil || byOwner["agent-a"] == byOwner["agent-b"] {
		t.Fatalf("owner clients not isolated: %#v", byOwner)
	}
}

func TestLocalMCPManagerOwnerStartupFailurePersistsManagedRuntimeBlocker(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))
	oldBase := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(tempHome)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(oldBase) })

	app := &App{testHomeDir: tempHome}
	entry := corelib.LocalMCPServerEntry{ID: "owner-managed-broken", Name: "Owner managed broken", Command: filepath.Join(tempHome, "missing-mcp.exe"), Source: corelib.MCPSourceMarket, Capability: &corelib.MCPServerCapabilityRef{CapabilityID: "owner-cap"}}
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	// Simulate a previously checked runtime. This allows the owner-scoped path
	// to reach process startup, where its failure must become durable too.
	if err := app.markMCPRuntimeSyncReady(entry.ID); err != nil {
		t.Fatal(err)
	}
	manager := NewLocalMCPManager(NewMCPRegistry(app))
	defer manager.StopAll()
	if _, err := manager.CallToolForOwner("agent-a", entry.ID, "ping", nil); err == nil {
		t.Fatal("owner startup failure should be returned")
	}
	state, ok := loadMCPRuntimeSyncState(entry.ID)
	if !ok || state.Status != "pending" || state.Attempts != 1 {
		t.Fatalf("owner startup runtime state = %+v, ok=%v", state, ok)
	}
}

func TestLocalMCPManagerSyncStopsOwnerClientsWhenServerDisabled(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{newHelperLocalMCPServerEntry("disable-owner", false, false)}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	manager := NewLocalMCPManager(NewMCPRegistry(app))
	defer manager.StopAll()
	if _, err := manager.CallToolForOwner("agent-a", "disable-owner", "ping", nil); err != nil {
		t.Fatalf("CallToolForOwner() error = %v", err)
	}

	cfg.LocalMCPServers[0].Disabled = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig(disabled) error = %v", err)
	}
	manager.SyncFromConfig()

	manager.mu.RLock()
	_, stillPresent := manager.ownerClients["disable-owner"]["agent-a"]
	manager.mu.RUnlock()
	if stillPresent {
		t.Fatalf("disabled server owner client still present")
	}
	if _, err := manager.CallToolForOwner("agent-a", "disable-owner", "ping", nil); err == nil {
		t.Fatalf("CallToolForOwner should reject disabled server")
	}
}

func TestLocalMCPManagerStopOwnerOnlyStopsThatOwnersClients(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{newHelperLocalMCPServerEntry("stop-owner", false, false)}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	manager := NewLocalMCPManager(NewMCPRegistry(app))
	defer manager.StopAll()
	if _, err := manager.CallToolForOwner("agent-a", "stop-owner", "ping", nil); err != nil {
		t.Fatalf("CallToolForOwner(agent-a) error = %v", err)
	}
	if _, err := manager.CallToolForOwner("agent-b", "stop-owner", "ping", nil); err != nil {
		t.Fatalf("CallToolForOwner(agent-b) error = %v", err)
	}

	manager.StopOwner("agent-a")

	manager.mu.RLock()
	_, agentA := manager.ownerClients["stop-owner"]["agent-a"]
	agentBClient := manager.ownerClients["stop-owner"]["agent-b"]
	manager.mu.RUnlock()
	if agentA || agentBClient == nil || !agentBClient.IsRunning() {
		t.Fatalf("StopOwner removed wrong clients: agentA=%v agentB=%#v", agentA, agentBClient)
	}
}

func TestAutoStartLocalMCPServersStartsServersMarkedAutoStart(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{newHelperLocalMCPServerEntry("autostart-server", false, true)}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	app.autoStartLocalMCPServers(cfg.LocalMCPServers)
	t.Cleanup(func() {
		if app.localMCPManager != nil {
			app.localMCPManager.StopAll()
		}
	})

	waitForLocalMCPRunning(t, app.localMCPManager, "autostart-server", true)
}

func TestAutoStartLocalMCPServersDoesNotStartWithoutAutoStartFlag(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{newHelperLocalMCPServerEntry("manual-only-server", false, false)}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	app.autoStartLocalMCPServers(cfg.LocalMCPServers)
	t.Cleanup(func() {
		if app.localMCPManager != nil {
			app.localMCPManager.StopAll()
		}
	})

	if app.localMCPManager == nil {
		return
	}
	waitForLocalMCPRunning(t, app.localMCPManager, "manual-only-server", false)
}

func TestAutoStartLocalMCPServersDoesNotStartDisabledServer(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = []corelib.LocalMCPServerEntry{newHelperLocalMCPServerEntry("disabled-autostart-server", true, true)}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	app.autoStartLocalMCPServers(cfg.LocalMCPServers)
	t.Cleanup(func() {
		if app.localMCPManager != nil {
			app.localMCPManager.StopAll()
		}
	})

	if app.localMCPManager == nil {
		return
	}
	waitForLocalMCPRunning(t, app.localMCPManager, "disabled-autostart-server", false)
}

func newHelperLocalMCPServerEntry(id string, disabled bool, autoStart bool) corelib.LocalMCPServerEntry {
	return corelib.LocalMCPServerEntry{
		ID:        id,
		Name:      id,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestLocalMCPHelperProcess", "--", "helper-mcp"},
		Env:       map[string]string{"GO_WANT_HELPER_PROCESS": "1"},
		Disabled:  disabled,
		AutoStart: autoStart,
	}
}

func waitForLocalMCPRunning(t *testing.T, manager *LocalMCPManager, serverID string, want bool) {
	t.Helper()
	if manager == nil {
		t.Fatalf("local MCP manager was not initialized")
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if manager.IsRunning(serverID) == want {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}

	got := manager.IsRunning(serverID)
	t.Fatalf("local MCP server %s running = %v, want %v", serverID, got, want)
}

func TestLocalMCPHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      int64           `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}

		var resp any
		switch req.Method {
		case "initialize":
			resp = map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2024-11-05",
					"capabilities":    map[string]any{},
					"serverInfo": map[string]any{
						"name":    "helper-mcp",
						"version": "1.0.0",
					},
				},
			}
		case "tools/list":
			resp = map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{{
						"name":        "ping",
						"description": "Ping test tool",
						// Semantic dynamic providers require a closed invocation
						// contract. The helper represents a no-argument tool, so it
						// must still declare an explicit empty properties object.
						"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
					}},
				},
			}
		default:
			if req.ID == 0 {
				continue
			}
			resp = map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{},
			}
		}

		_ = json.NewEncoder(os.Stdout).Encode(resp)
	}

	os.Exit(0)
}

func TestLocalMCPClientStaleGenerationDoesNotClobberReplacementProcess(t *testing.T) {
	client := &LocalMCPClient{entry: corelib.LocalMCPServerEntry{ID: "gen", Name: "gen"}}
	pendingCh := make(chan localMCPPendingResponse, 1)
	client.stateMu.Lock()
	client.generation = 2
	client.running = true
	client.processExited = false
	client.pending = map[int64]chan localMCPPendingResponse{7: pendingCh}
	client.stateMu.Unlock()

	// A late exit from the previous failed start attempt must not touch the
	// replacement generation's state or fail its in-flight request.
	client.finishProcess(1, errors.New("old attempt exited"))
	client.stateMu.RLock()
	running := client.running
	exited := client.processExited
	client.stateMu.RUnlock()
	if !running || exited {
		t.Fatalf("stale generation exit clobbered replacement process: running=%v processExited=%v", running, exited)
	}
	select {
	case resp := <-pendingCh:
		t.Fatalf("stale generation failed current pending request: %#v", resp)
	default:
	}

	// The current generation's exit still updates state and fails pending work.
	client.finishProcess(2, errors.New("current exited"))
	client.stateMu.RLock()
	running = client.running
	exited = client.processExited
	client.stateMu.RUnlock()
	if running || !exited {
		t.Fatalf("current generation exit not applied: running=%v processExited=%v", running, exited)
	}
	select {
	case resp := <-pendingCh:
		if resp.err == nil {
			t.Fatal("expected pending request failure for current generation exit")
		}
	default:
		t.Fatal("current generation exit did not fail pending request")
	}
}

func TestLocalMCPManagerCallToolForOwnerReplacesStaleConfigClient(t *testing.T) {
	entry := newHelperLocalMCPServerEntry("owner-stale-config", false, false)
	app, manager := newOnDemandManager(t, []corelib.LocalMCPServerEntry{entry})
	if _, err := manager.CallToolForOwner("owner-a", entry.ID, "ping", nil); err != nil {
		t.Fatalf("first CallToolForOwner: %v", err)
	}
	manager.mu.RLock()
	first := manager.ownerClients[entry.ID]["owner-a"]
	manager.mu.RUnlock()
	if first == nil {
		t.Fatal("owner client was not registered")
	}

	updated := entry
	updated.Args = append(append([]string(nil), entry.Args...), "--updated")
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{updated}}); err != nil {
		t.Fatalf("SaveConfig updated entry: %v", err)
	}
	if _, err := manager.CallToolForOwner("owner-a", entry.ID, "ping", nil); err != nil {
		t.Fatalf("second CallToolForOwner: %v", err)
	}
	manager.mu.RLock()
	second := manager.ownerClients[entry.ID]["owner-a"]
	manager.mu.RUnlock()
	if second == nil || second == first {
		t.Fatal("CallToolForOwner reused an owner process launched with stale configuration")
	}
	if strings.Join(second.entry.Args, " ") == strings.Join(first.entry.Args, " ") {
		t.Fatalf("replacement owner process kept stale args: %#v", second.entry.Args)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		first.stateMu.RLock()
		exited := first.processExited
		first.stateMu.RUnlock()
		if exited {
			break
		}
		if time.Now().After(deadline) {
			first.stateMu.Lock()
			cancel := first.cancel
			first.stateMu.Unlock()
			if cancel != nil {
				cancel()
			}
			t.Fatal("stale owner process was not terminated after replacement")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestLocalMCPManagerReplacesStaleConfigProcess(t *testing.T) {
	entry := newHelperLocalMCPServerEntry("stale-config", false, false)
	app, manager := newOnDemandManager(t, []corelib.LocalMCPServerEntry{entry})
	if _, err := manager.startSharedClient(entry.ID); err != nil {
		t.Fatalf("startSharedClient: %v", err)
	}
	manager.mu.RLock()
	first := manager.clients[entry.ID]
	manager.mu.RUnlock()
	if first == nil {
		t.Fatal("shared client was not registered")
	}

	updated := entry
	updated.Args = append(append([]string(nil), entry.Args...), "--updated")
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{updated}}); err != nil {
		t.Fatalf("SaveConfig updated entry: %v", err)
	}
	if _, err := manager.startSharedClient(entry.ID); err != nil {
		t.Fatalf("startSharedClient after config update: %v", err)
	}
	manager.mu.RLock()
	second := manager.clients[entry.ID]
	manager.mu.RUnlock()
	if second == nil || second == first {
		t.Fatal("startSharedClient reused a process launched with stale configuration")
	}
	if strings.Join(second.entry.Args, " ") == strings.Join(first.entry.Args, " ") {
		t.Fatalf("replacement process kept stale args: %#v", second.entry.Args)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		first.stateMu.RLock()
		exited := first.processExited
		first.stateMu.RUnlock()
		if exited {
			break
		}
		if time.Now().After(deadline) {
			first.stateMu.Lock()
			cancel := first.cancel
			first.stateMu.Unlock()
			if cancel != nil {
				cancel()
			}
			t.Fatal("stale-config process was not terminated after replacement")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestLocalMCPClientStopTerminatesLiveProcessAfterStdoutEOF(t *testing.T) {
	entry := newHelperLocalMCPServerEntry("stop-eof", false, false)
	client := NewLocalMCPClient(entry)
	if err := client.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Emulate readLoop's stdout-EOF transition: running is cleared while the
	// child process is still alive. Stop must still terminate it.
	client.stateMu.Lock()
	client.running = false
	client.stateMu.Unlock()
	client.Stop()
	deadline := time.Now().Add(10 * time.Second)
	for {
		client.stateMu.RLock()
		exited := client.processExited
		client.stateMu.RUnlock()
		if exited {
			return
		}
		if time.Now().After(deadline) {
			client.stateMu.Lock()
			cancel := client.cancel
			client.stateMu.Unlock()
			if cancel != nil {
				cancel()
			}
			t.Fatal("Stop leaked the live child process after stdout EOF cleared running")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// newOnDemandManager wires an App + manager against an isolated home dir so
// the on-demand start tests cannot observe another instance's config or state.
func newOnDemandManager(t *testing.T, entries []corelib.LocalMCPServerEntry) (*App, *LocalMCPManager) {
	t.Helper()
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))
	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	cfg.LocalMCPServers = entries
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}
	registry := NewMCPRegistry(app)
	// markMCPRuntimeSyncReady consults mcpRuntimeSyncRequired, which returns
	// false when the App has no registry attached. Production wiring always
	// sets it, so the fixture must too or readiness never gets recorded.
	app.mcpRegistry = registry
	manager := NewLocalMCPManager(registry)
	t.Cleanup(manager.StopAll)
	return app, manager
}

// TestLocalMCPManagerCallToolStartsSharedServerOnDemand covers the core of
// "installed is runnable": no sync has run, no shared process exists, yet a
// call must start one instead of answering "not running".
func TestLocalMCPManagerCallToolStartsSharedServerOnDemand(t *testing.T) {
	_, manager := newOnDemandManager(t, []corelib.LocalMCPServerEntry{newHelperLocalMCPServerEntry("on-demand", false, false)})

	if _, err := manager.CallTool("on-demand", "ping", map[string]interface{}{}); err != nil {
		t.Fatalf("CallTool() on a never-synced server error = %v", err)
	}
	if !manager.IsRunning("on-demand") {
		t.Fatalf("shared client was not registered after the on-demand start")
	}
	// A second call must reuse the live process rather than fork another one.
	if _, err := manager.CallTool("on-demand", "ping", nil); err != nil {
		t.Fatalf("second CallTool() error = %v", err)
	}
}

// TestLocalMCPManagerCallToolRestartsCrashedServer covers the second way an
// installed server becomes uncallable: watchProcess only clears the running
// flag, so a crashed process stays registered in the shared map and would
// answer "client not running" forever. A call must replace the dead handle.
func TestLocalMCPManagerCallToolRestartsCrashedServer(t *testing.T) {
	_, manager := newOnDemandManager(t, []corelib.LocalMCPServerEntry{newHelperLocalMCPServerEntry("crashed", false, false)})

	// First call starts the shared process.
	if _, err := manager.CallTool("crashed", "ping", nil); err != nil {
		t.Fatalf("first CallTool() error = %v", err)
	}
	manager.mu.RLock()
	first := manager.clients["crashed"]
	manager.mu.RUnlock()
	if first == nil {
		t.Fatalf("shared client was not registered")
	}

	// Simulate a crash the way the runtime reports it: the process is gone and
	// the running flag is cleared, but the handle is still in the map.
	first.stateMu.Lock()
	first.running = false
	first.stateMu.Unlock()

	if _, err := manager.CallTool("crashed", "ping", nil); err != nil {
		t.Fatalf("CallTool() after crash error = %v; the dead handle must be replaced", err)
	}
	manager.mu.RLock()
	second := manager.clients["crashed"]
	manager.mu.RUnlock()
	if second == first {
		t.Fatalf("the dead client handle was reused instead of replaced")
	}
	if !second.IsRunning() {
		t.Fatalf("replacement client is not running")
	}
}

// TestLocalMCPManagerCallToolRefusesDisabledServerOnDemand keeps the disabled
// flag authoritative even on the new on-demand path.
func TestLocalMCPManagerCallToolRefusesDisabledServerOnDemand(t *testing.T) {
	entry := newHelperLocalMCPServerEntry("disabled-on-demand", false, false)
	entry.Disabled = true
	_, manager := newOnDemandManager(t, []corelib.LocalMCPServerEntry{entry})

	if _, err := manager.CallTool("disabled-on-demand", "ping", nil); err == nil {
		t.Fatalf("CallTool() on a disabled server succeeded; want refusal")
	}
	if manager.IsRunning("disabled-on-demand") {
		t.Fatalf("disabled server was started on demand")
	}
}

// TestLocalMCPManagerCallToolAdmitsManagedPendingServer is the behavioral half
// of the relaxed gate: a marketplace-managed server with a pending state and
// remaining budget is callable, and its successful start records ready.
func TestLocalMCPManagerCallToolAdmitsManagedPendingServer(t *testing.T) {
	base := t.TempDir()
	oldBase := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(base)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(oldBase) })
	entry := newHelperLocalMCPServerEntry("managed-pending", false, false)
	entry.Source = corelib.MCPSourceMarket
	entry.Capability = &corelib.MCPServerCapabilityRef{CapabilityID: "cap"}
	_, manager := newOnDemandManager(t, []corelib.LocalMCPServerEntry{entry})
	if err := writeMCPRuntimeSyncStates(map[string]MCPRuntimeSyncState{
		"managed-pending": {
			ServerID: "managed-pending", Status: "pending", Attempts: 1,
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := manager.CallTool("managed-pending", "ping", nil); err != nil {
		t.Fatalf("CallTool() on a pending managed server error = %v; the first call is the probe", err)
	}
	state, ok := loadMCPRuntimeSyncState("managed-pending")
	if !ok || state.Status != "ready" {
		t.Fatalf("successful on-demand start did not record readiness: %+v ok=%v", state, ok)
	}
}

// TestLocalMCPManagerCallToolRefusesManagedNeedsReview guards the terminal
// state against the same relaxation.
func TestLocalMCPManagerCallToolRefusesManagedNeedsReview(t *testing.T) {
	base := t.TempDir()
	oldBase := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(base)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(oldBase) })
	entry := newHelperLocalMCPServerEntry("managed-terminal", false, false)
	entry.Source = corelib.MCPSourceMarket
	entry.Capability = &corelib.MCPServerCapabilityRef{CapabilityID: "cap"}
	_, manager := newOnDemandManager(t, []corelib.LocalMCPServerEntry{entry})
	if err := writeMCPRuntimeSyncStates(map[string]MCPRuntimeSyncState{
		"managed-terminal": {
			ServerID: "managed-terminal", Status: "needs_review", Attempts: 3,
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		},
	}); err != nil {
		t.Fatal(err)
	}

	_, err := manager.CallTool("managed-terminal", "ping", nil)
	if err == nil {
		t.Fatalf("CallTool() on a needs_review server succeeded; terminal state must stay blocked")
	}
	if !strings.Contains(err.Error(), "review") {
		t.Fatalf("error = %v, want it to name the review state", err)
	}
	if manager.IsRunning("managed-terminal") {
		t.Fatalf("needs_review server was started on demand")
	}
}
