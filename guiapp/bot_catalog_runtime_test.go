package guiapp

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/botcatalog"
)

func TestResolveCatalogBotID(t *testing.T) {
	if got := ResolveCatalogBotID("desktop-user:bot:scout", "", "", nil); got != "scout" {
		t.Fatalf("owner parse got %q", got)
	}
	if got := ResolveCatalogBotID("desktop-user", "alice:bot_9", "", nil); got != "bot_9" {
		t.Fatalf("session got %q", got)
	}
	if got := ResolveCatalogBotID("desktop-user", "", "explicit", []string{"a", "b"}); got != "explicit" {
		t.Fatalf("explicit got %q", got)
	}
	if got := ResolveCatalogBotID("desktop-user", "", "", []string{"only"}); got != "only" {
		t.Fatalf("active got %q", got)
	}
}

func TestEnsureCatalogMCPActivatedStartsOnlyAssignedEntry(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)
	t.Setenv("USERPROFILE", tempHome)
	t.Setenv("AppData", filepath.Join(tempHome, "AppData", "Roaming"))
	oldBase := corelib.MaclawBaseDir()
	corelib.SetMaclawBaseDir(tempHome)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(oldBase) })

	app := &App{testHomeDir: tempHome}
	defer app.closeSemanticInvocationStore()
	app.mcpRegistry = NewMCPRegistry(app)
	assigned := newHelperLocalMCPServerEntry("codegraph", true, false)
	other := newHelperLocalMCPServerEntry("catalog-unrelated", false, false)
	if err := app.SaveConfig(corelib.AppConfig{LocalMCPServers: []corelib.LocalMCPServerEntry{assigned, other}}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	manager := NewLocalMCPManager(app.mcpRegistry)
	app.localMCPManager = manager
	t.Cleanup(manager.StopAll)
	// Activation must work without a chat handler having been constructed.

	if err := app.ensureCatalogMCPActivated("codegraph"); err != nil {
		t.Fatalf("ensureCatalogMCPActivated: %v", err)
	}
	waitForLocalMCPRunningWithin(t, manager, "codegraph", true, 20*time.Second)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if manager.IsRunning("catalog-unrelated") {
			t.Fatal("activating one catalog MCP started an unrelated enabled entry")
		}
		time.Sleep(20 * time.Millisecond)
	}
	var got *corelib.LocalMCPServerEntry
	entries := app.mcpRegistry.ListLocalServers()
	for i := range entries {
		if entries[i].ID == "codegraph" {
			copyEntry := entries[i]
			got = &copyEntry
		}
	}
	if got == nil || !got.AutoStart || got.Disabled {
		t.Fatalf("activated catalog entry = %+v, want enabled AutoStart", got)
	}

	// Re-activating an entry that is already enabled/AutoStart but not running
	// must still reconcile it instead of returning early on changed=false.
	manager.StopServer("codegraph")
	if err := app.ensureCatalogMCPActivated("codegraph"); err != nil {
		t.Fatalf("ensureCatalogMCPActivated after stop: %v", err)
	}
	waitForLocalMCPRunningWithin(t, manager, "codegraph", true, 20*time.Second)
	deadline = time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if manager.IsRunning("catalog-unrelated") {
			t.Fatal("re-activating one catalog MCP started an unrelated enabled entry")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestBotCatalogRuntimeGateAndActivate(t *testing.T) {
	dir := t.TempDir()
	botCatalogMu.Lock()
	botCatalogStore = nil
	botCatalogMu.Unlock()
	app := &App{
		testHomeDir:          dir,
		botCatalogMcpsDir:    filepath.Join(dir, "mcps"),
		botCatalogSkillsLock: filepath.Join(dir, "skills-lock.json"),
	}
	_ = filepath.Join(dir, ".maclaw", "data")
	if err := app.InstallBotCatalogItem("bot_1", string(botcatalog.KindSkill), "alpha"); err != nil {
		t.Fatal(err)
	}
	if err := app.InstallBotCatalogItem("bot_1", string(botcatalog.KindMCP), "codegraph"); err != nil {
		t.Fatal(err)
	}
	rt, err := app.GetBotCatalogRuntime("bot_1")
	if err != nil || len(rt.Skills) != 1 || len(rt.MCPs) != 1 {
		t.Fatalf("rt=%#v err=%v", rt, err)
	}
	rej := app.botCatalogToolRejection("desktop-user:bot:bot_1", "manage_skill", `{"action":"run","name":"beta"}`)
	if rej == "" {
		t.Fatal("expected rejection")
	}
	ok := app.botCatalogToolRejection("desktop-user:bot:bot_1", "manage_skill", `{"action":"run","name":"alpha"}`)
	if ok != "" {
		t.Fatalf("unexpected %q", ok)
	}
	mcpRej := app.botCatalogToolRejection("desktop-user:bot:bot_1", "call_mcp_tool", `{"server_id":"other"}`)
	if mcpRej == "" {
		t.Fatal("expected mcp rejection")
	}
}
