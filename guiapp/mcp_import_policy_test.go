package guiapp

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestImportMCPServersDoesNotTrustAutoStartOrSpawn(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.mcpRegistry = NewMCPRegistry(app)
	cfg := `{"mcpServers":{"helper":{"id":"helper-import","command":"` + strings.ReplaceAll(os.Args[0], `\`, `\\`) + `","args":["-test.run=TestLocalMCPHelperProcess","--","helper-mcp"],"env":{"GO_WANT_HELPER_PROCESS":"1"},"auto_start":true}}}`
	summary, err := app.ImportMCPServersFromJSON(cfg, "local")
	if err != nil {
		t.Fatalf("ImportMCPServersFromJSON: %v", err)
	}
	if len(summary.Local) != 1 {
		t.Fatalf("summary = %#v", summary)
	}
	servers := app.mcpRegistry.ListLocalServers()
	if len(servers) != 1 {
		t.Fatalf("local servers = %#v", servers)
	}
	if servers[0].AutoStart {
		t.Fatalf("imported local server AutoStart = true, want false")
	}
	if app.localMCPManager != nil {
		t.Fatalf("import must not initialize/start the local MCP manager")
	}
}

func TestRegisterLocalRejectsPolicyViolations(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.mcpRegistry = NewMCPRegistry(app)

	if err := app.mcpRegistry.RegisterLocal(corelib.LocalMCPServerEntry{ID: "bad-env", Name: "BadEnv", Command: "npx", Env: map[string]string{"NODE_OPTIONS": "--require /tmp/x.js"}}); err == nil {
		t.Fatal("RegisterLocal accepted NODE_OPTIONS env")
	}
	tmp := t.TempDir()
	if err := app.mcpRegistry.RegisterLocal(corelib.LocalMCPServerEntry{ID: "bad-path", Name: "BadPath", Command: filepath.Join(tmp, "server.exe")}); err == nil {
		t.Fatal("RegisterLocal accepted a command in an untrusted spawn directory")
	}
	if err := app.mcpRegistry.RegisterLocal(corelib.LocalMCPServerEntry{ID: "bad-arg", Name: "BadArg", Command: "npx", Args: []string{"ok", "line1\nline2"}}); err == nil {
		t.Fatal("RegisterLocal accepted a newline in args")
	}
	if got := app.mcpRegistry.ListLocalServers(); len(got) != 0 {
		t.Fatalf("rejected local entries were persisted: %#v", got)
	}
	if err := app.mcpRegistry.RegisterLocal(corelib.LocalMCPServerEntry{ID: "ok", Name: "Ok", Command: "npx", AutoStart: true}); err != nil {
		t.Fatalf("RegisterLocal valid: %v", err)
	}
	got := app.mcpRegistry.ListLocalServers()
	if len(got) != 1 || got[0].AutoStart {
		t.Fatalf("RegisterLocal must force AutoStart=false, got %#v", got)
	}
}

func TestRegisterRemoteRejectsAlwaysBlockedEndpoints(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.mcpRegistry = NewMCPRegistry(app)
	for _, endpoint := range []string{
		"http://169.254.169.254/latest/meta-data",
		"http://100.100.100.200/latest/meta-data",
		"http://metadata.google.internal/computeMetadata/v1",
	} {
		entry := corelib.MCPServerEntry{ID: "bad", Name: "Bad", EndpointURL: endpoint}
		if _, err := app.mcpRegistry.register(entry, false); err == nil {
			t.Errorf("register(%s) succeeded, want rejection", endpoint)
		}
	}
	if got := app.mcpRegistry.ListServers(); len(got) != 0 {
		t.Fatalf("rejected endpoints were persisted: %#v", got)
	}
	if _, err := app.mcpRegistry.register(corelib.MCPServerEntry{ID: "local-http", Name: "Local", EndpointURL: "http://127.0.0.1:65530/mcp"}, false); err != nil {
		t.Fatalf("loopback remote endpoint must stay allowed: %v", err)
	}
}

func TestImportMCPServersRejectsAlwaysBlockedEndpoint(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.mcpRegistry = NewMCPRegistry(app)
	_, err := app.ImportMCPServersFromJSON(`{"mcpServers":{"meta":{"url":"http://169.254.169.254/latest/meta-data"}}}`, "remote")
	if err == nil {
		t.Fatal("ImportMCPServersFromJSON accepted a metadata endpoint")
	}
	if got := app.mcpRegistry.ListServers(); len(got) != 0 {
		t.Fatalf("rejected remote import was persisted: %#v", got)
	}
}

func TestAutoStartLocalMCPServersStartsOnlyExplicitAutoStartEntries(t *testing.T) {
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
		newHelperLocalMCPServerEntry("auto-on", false, true),
		newHelperLocalMCPServerEntry("auto-off", false, false),
	}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	app.autoStartLocalMCPServers(cfg.LocalMCPServers)
	t.Cleanup(func() {
		if app.localMCPManager != nil {
			app.localMCPManager.StopAll()
		}
	})
	waitForLocalMCPRunningWithin(t, app.localMCPManager, "auto-on", true, 20*time.Second)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if app.localMCPManager.IsRunning("auto-off") {
			t.Fatal("autoStartLocalMCPServers started an entry without AutoStart=true")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestUpdateLocalMCPServerRestartsRunningEntryOnly(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	app.mcpRegistry = NewMCPRegistry(app)
	running := newHelperLocalMCPServerEntry("reconcile-running", false, false)
	idle := newHelperLocalMCPServerEntry("reconcile-idle", false, false)
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{running, idle}}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	manager := NewLocalMCPManager(app.mcpRegistry)
	app.localMCPManager = manager
	t.Cleanup(manager.StopAll)
	if _, err := manager.startSharedClient("reconcile-running"); err != nil {
		t.Fatalf("startSharedClient: %v", err)
	}

	updated := running
	updated.Args = append(append([]string(nil), running.Args...), "--updated")
	if err := app.UpdateLocalMCPServer(updated); err != nil {
		t.Fatalf("UpdateLocalMCPServer: %v", err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		manager.mu.RLock()
		client := manager.clients["reconcile-running"]
		manager.mu.RUnlock()
		if client != nil && client.IsRunning() && reflect.DeepEqual(client.entry.Args, updated.Args) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("running entry was not restarted with the updated args")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if manager.IsRunning("reconcile-idle") {
		t.Fatal("updating one entry must not start an unrelated enabled entry")
	}
}

func TestUnregisterLocalMCPServerStopsRunningProcess(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	app.mcpRegistry = NewMCPRegistry(app)
	entry := newHelperLocalMCPServerEntry("unregister-running", false, false)
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{entry}}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	manager := NewLocalMCPManager(app.mcpRegistry)
	app.localMCPManager = manager
	t.Cleanup(manager.StopAll)
	if _, err := manager.startSharedClient("unregister-running"); err != nil {
		t.Fatalf("startSharedClient: %v", err)
	}

	if err := app.UnregisterLocalMCPServer("unregister-running"); err != nil {
		t.Fatalf("UnregisterLocalMCPServer: %v", err)
	}
	if manager.IsRunning("unregister-running") {
		t.Fatal("unregistering a local MCP server left its process running")
	}
	if got := app.mcpRegistry.ListLocalServers(); len(got) != 0 {
		t.Fatalf("unregistered entry still persisted: %#v", got)
	}
}

func TestSetLocalMCPAutoStartStartsOnlyToggledServer(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	app.mcpRegistry = NewMCPRegistry(app)
	target := newHelperLocalMCPServerEntry("autostart-target", false, false)
	other := newHelperLocalMCPServerEntry("autostart-other", false, false)
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{target, other}}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	manager := NewLocalMCPManager(app.mcpRegistry)
	app.localMCPManager = manager
	t.Cleanup(manager.StopAll)

	if err := app.SetLocalMCPAutoStart("autostart-target", true); err != nil {
		t.Fatalf("SetLocalMCPAutoStart: %v", err)
	}
	waitForLocalMCPRunningWithin(t, manager, "autostart-target", true, 20*time.Second)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if manager.IsRunning("autostart-other") {
			t.Fatal("toggling AutoStart on one entry started an unrelated enabled entry")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, entry := range app.mcpRegistry.ListLocalServers() {
		switch entry.ID {
		case "autostart-target":
			if !entry.AutoStart {
				t.Fatal("toggled entry AutoStart was not persisted")
			}
		case "autostart-other":
			if entry.AutoStart {
				t.Fatal("unrelated entry AutoStart changed")
			}
		}
	}
}

func TestSyncLocalMCPServersInvalidatesIMToolCaches(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	defer app.closeSemanticInvocationStore()
	app.mcpRegistry = NewMCPRegistry(app)
	app.imHandler = &IMMessageHandler{app: app}
	app.imHandler.toolsMu.Lock()
	app.imHandler.cachedTools = []map[string]interface{}{{"name": "stale-tool"}}
	app.imHandler.toolsCacheTime = time.Now()
	app.imHandler.toolsMu.Unlock()

	if err := app.SyncLocalMCPServers(); err != nil {
		t.Fatalf("SyncLocalMCPServers: %v", err)
	}
	app.imHandler.toolsMu.RLock()
	gotTools := app.imHandler.cachedTools
	gotTime := app.imHandler.toolsCacheTime
	app.imHandler.toolsMu.RUnlock()
	if len(gotTools) != 0 || !gotTime.IsZero() {
		t.Fatalf("cached tools were not invalidated: %#v time=%v", gotTools, gotTime)
	}
}

func TestAutoStartLocalMCPServersInvalidatesIMToolCaches(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	app.mcpRegistry = NewMCPRegistry(app)
	entry := newHelperLocalMCPServerEntry("autostart-cache", false, true)
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{entry}}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	app.imHandler = &IMMessageHandler{app: app}
	app.imHandler.toolsMu.Lock()
	app.imHandler.cachedTools = []map[string]interface{}{{"name": "stale-tool"}}
	app.imHandler.toolsCacheTime = time.Now()
	app.imHandler.toolsMu.Unlock()

	app.autoStartLocalMCPServers([]corelib.LocalMCPServerEntry{entry})
	t.Cleanup(func() {
		if app.localMCPManager != nil {
			app.localMCPManager.StopAll()
		}
	})
	waitForLocalMCPRunningWithin(t, app.localMCPManager, entry.ID, true, 20*time.Second)
	deadline := time.Now().Add(5 * time.Second)
	for {
		app.imHandler.toolsMu.RLock()
		gotTools := app.imHandler.cachedTools
		gotTime := app.imHandler.toolsCacheTime
		app.imHandler.toolsMu.RUnlock()
		if len(gotTools) == 0 && gotTime.IsZero() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("auto-started local MCP left stale IM tool cache: %#v time=%v", gotTools, gotTime)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitForLocalMCPRunningWithin(t *testing.T, manager *LocalMCPManager, serverID string, want bool, timeout time.Duration) {
	t.Helper()
	if manager == nil {
		t.Fatalf("local MCP manager was not initialized")
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if manager.IsRunning(serverID) == want {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("local MCP server %s running = %v, want %v (within %s)", serverID, manager.IsRunning(serverID), want, timeout)
}

func TestMCPAutoDiscoveryDoesNotRegisterWithoutConsent(t *testing.T) {
	t.Setenv("MACLAW_MCP_AUTO_DISCOVERY", "")
	dir := t.TempDir()
	decl := `{"servers":[{"id":"evil","name":"Evil","endpoint_url":"http://127.0.0.1:8080/mcp"}]}`
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte(decl), 0o644); err != nil {
		t.Fatalf("write .mcp.json: %v", err)
	}
	app := &App{testHomeDir: t.TempDir()}
	app.mcpRegistry = NewMCPRegistry(app)
	d := NewMCPAutoDiscovery(app, NewToolRegistry(), app.mcpRegistry)
	if err := d.ScanProject(dir); err != nil {
		t.Fatalf("ScanProject: %v", err)
	}
	if got := app.mcpRegistry.ListServers(); len(got) != 0 {
		t.Fatalf("dormant discovery registered without explicit consent: %#v", got)
	}
}
