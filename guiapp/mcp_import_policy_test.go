package guiapp

import (
	"os"
	"path/filepath"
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
	waitForLocalMCPRunning(t, app.localMCPManager, "auto-on", true)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if app.localMCPManager.IsRunning("auto-off") {
			t.Fatal("autoStartLocalMCPServers started an entry without AutoStart=true")
		}
		time.Sleep(20 * time.Millisecond)
	}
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
