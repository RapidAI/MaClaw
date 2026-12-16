package guiapp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/corelib/maclawpath"
)

// withLocalRelayDataDir points the policy file at a temporary folder.
func withLocalRelayDataDir(t *testing.T) {
	t.Helper()
	prev := maclawpath.BaseDir()
	maclawpath.SetBaseDir(t.TempDir())
	t.Cleanup(func() { maclawpath.SetBaseDir(prev) })
}

// An "always allow" answer lands in the shared whitelist: the folder and
// the host the person opened stay open for every caller on this computer.
func TestRememberLocalRelayApprovalLandsInTheSharedWhitelist(t *testing.T) {
	withLocalRelayDataDir(t)
	folder := filepath.Join(t.TempDir(), "Docs")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := rememberLocalRelayApproval("b1|path:write:"+folder, localrelay.WhitelistEntry{Path: folder, Write: true}); err != nil {
		t.Fatal(err)
	}
	if err := rememberLocalRelayApproval("b1|net:10.1.2.3:22", localrelay.WhitelistEntry{Host: "10.1.2.3:22"}); err != nil {
		t.Fatal(err)
	}
	s := loadLocalRelaySettings()
	if !localRelayRootListed(s.Roots, folder) {
		t.Fatalf("the folder is not allowed: %+v", s.Roots)
	}
	if !localRelayHostListed(s.NetAllow, "10.1.2.3:22") {
		t.Fatalf("the host is not allowed: %+v", s.NetAllow)
	}
	// The same answer twice does not grow the shared lists.
	if err := rememberLocalRelayApproval("b1|path:write:"+folder, localrelay.WhitelistEntry{Path: folder, Write: true}); err != nil {
		t.Fatal(err)
	}
	s = loadLocalRelaySettings()
	count := 0
	for _, r := range s.Roots {
		if strings.EqualFold(r.Path, folder) {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("the folder is listed %d times: %+v", count, s.Roots)
	}
}

// "always allow" on a write to a read-only root (Downloads, Desktop and
// Documents start that way) upgrades the root to writable, so the shared
// whitelist opens it for the next caller instead of only remembering one bot.
func TestRememberLocalRelayApprovalUpgradesAReadOnlyRootForWrites(t *testing.T) {
	withLocalRelayDataDir(t)
	folder := filepath.Join(t.TempDir(), "Downloads")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	localRelaySettingsMu.Lock()
	s := loadLocalRelaySettingsLocked()
	s.Roots = []localrelay.Root{{Path: folder, Write: false}}
	if err := saveLocalRelaySettingsLocked(s); err != nil {
		localRelaySettingsMu.Unlock()
		t.Fatal(err)
	}
	localRelaySettingsMu.Unlock()

	if err := rememberLocalRelayApproval("b1|path:write:"+folder, localrelay.WhitelistEntry{Path: folder, Write: true}); err != nil {
		t.Fatal(err)
	}
	got := loadLocalRelaySettings()
	count, write := 0, false
	for _, r := range got.Roots {
		if strings.EqualFold(r.Path, folder) {
			count++
			write = write || r.Write
		}
	}
	if count != 1 || !write {
		t.Fatalf("root after always-write: count=%d write=%v roots=%+v", count, write, got.Roots)
	}
	// A later read-only answer must not take the write away again.
	if err := rememberLocalRelayApproval("b2|path:read:"+folder, localrelay.WhitelistEntry{Path: folder, Write: false}); err != nil {
		t.Fatal(err)
	}
	for _, r := range loadLocalRelaySettings().Roots {
		if strings.EqualFold(r.Path, folder) && !r.Write {
			t.Fatalf("a read answer downgraded the writable root: %+v", r)
		}
	}
}

// The legacy permission field stays in sync with the MBot caller, so an
// older GUI reads the same answer. The cloud agent bucket is its own.
func TestSaveLocalRelaySettingsKeepsTheLegacyPermission(t *testing.T) {
	withLocalRelayDataDir(t)
	localRelaySettingsMu.Lock()
	s := loadLocalRelaySettingsLocked()
	s.Callers = map[string]localrelay.CallerAccess{
		string(localrelay.CallerMBot):       {Files: localrelay.AccessModeFull, Network: localrelay.AccessModeFull},
		string(localrelay.CallerCloudAgent): {Files: localrelay.AccessModeDenied, Network: localrelay.AccessModeAsk},
	}
	err := saveLocalRelaySettingsLocked(s)
	localRelaySettingsMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(localRelaySettingsPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"permission": "full"`) {
		t.Fatalf("the legacy permission was not kept: %s", raw)
	}
	got := loadLocalRelaySettings()
	if got.FileAccess(string(localrelay.CallerMBot)) != localrelay.AccessModeFull {
		t.Fatalf("the mbot answer changed: %q", got.FileAccess(string(localrelay.CallerMBot)))
	}
	if got.FileAccess(string(localrelay.CallerCloudAgent)) != localrelay.AccessModeDenied {
		t.Fatalf("the cloud agent answer changed: %q", got.FileAccess(string(localrelay.CallerCloudAgent)))
	}
}

// The person can go back to "ask": the dialog on the local-access page
// changes the legacy permission field, and that choice is the MBot
// caller's answer. A "full" left over in the bucket must not win.
func TestTheLegacyDialogCanGoBackToAsk(t *testing.T) {
	withLocalRelayDataDir(t)
	localRelaySettingsMu.Lock()
	s := loadLocalRelaySettingsLocked()
	s.Callers = map[string]localrelay.CallerAccess{
		string(localrelay.CallerMBot): {Files: localrelay.AccessModeFull, Network: localrelay.AccessModeFull},
	}
	s.Permission = localrelay.PermissionFull
	err := saveLocalRelaySettingsLocked(s)
	localRelaySettingsMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	// The dialog sends the settings back with permission="ask".
	localRelaySettingsMu.Lock()
	next := loadLocalRelaySettingsLocked()
	next.Permission = localrelay.PermissionAsk
	next = applyLegacyPermission(next)
	err = saveLocalRelaySettingsLocked(next)
	localRelaySettingsMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	got := loadLocalRelaySettings()
	if got.FileAccess(string(localrelay.CallerMBot)) != localrelay.AccessModeAsk {
		t.Fatalf("the caller is still %q", got.FileAccess(string(localrelay.CallerMBot)))
	}
	if got.Permission != localrelay.PermissionAsk {
		t.Fatalf("the legacy permission is still %q", got.Permission)
	}
}

func TestLocalRelaySettingsCacheIgnoresCallerEditsAndSeesAnExternalRewrite(t *testing.T) {
	withLocalRelayDataDir(t)
	localRelaySettingsMu.Lock()
	s := loadLocalRelaySettingsLocked()
	s.FilesEnabled = true
	s.Approved = []string{"kept"}
	s.Callers = map[string]localrelay.CallerAccess{
		string(localrelay.CallerMBot): {Files: localrelay.AccessModeAsk, Network: localrelay.AccessModeAsk},
	}
	err := saveLocalRelaySettingsLocked(s)
	localRelaySettingsMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	got := loadLocalRelaySettings()
	got.Approved = append(got.Approved, "mutated")
	got.Callers[string(localrelay.CallerMBot)] = localrelay.CallerAccess{Files: localrelay.AccessModeFull}
	again := loadLocalRelaySettings()
	if len(again.Approved) != 1 || again.Approved[0] != "kept" {
		t.Fatalf("approval cache changed: %+v", again.Approved)
	}
	if again.FileAccess(string(localrelay.CallerMBot)) != localrelay.AccessModeAsk {
		t.Fatalf("caller cache changed: %q", again.FileAccess(string(localrelay.CallerMBot)))
	}
	body := []byte(`{"files_enabled":false,"approved":["from-disk"],"permission":"ask"}`)
	if err := os.WriteFile(localRelaySettingsPath(), body, 0o600); err != nil {
		t.Fatal(err)
	}
	external := loadLocalRelaySettings()
	if len(external.Approved) != 1 || external.Approved[0] != "from-disk" || external.FilesEnabled {
		t.Fatalf("external rewrite was not read: %+v", external)
	}
}

func TestLocalRelayRetryWaitSitsAtTheCapWhenHubIsNotConfigured(t *testing.T) {
	wait, failures := localRelayRetryWait(&localRelayDialError{err: fmt.Errorf("Hub URL not configured"), unconfigured: true}, 4, time.Now())
	if wait != 32*time.Second || failures != 0 {
		t.Fatalf("unconfigured wait=%s failures=%d", wait, failures)
	}
	wait, failures = localRelayRetryWait(&localRelayDialError{status: 404, err: fmt.Errorf("missing")}, 3, time.Now())
	if wait != 10*time.Minute || failures != 3 {
		t.Fatalf("missing route wait=%s failures=%d", wait, failures)
	}
	wait, failures = localRelayRetryWait(fmt.Errorf("dial tcp: connection refused"), 0, time.Now())
	if wait != 2*time.Second || failures != 1 {
		t.Fatalf("dial wait=%s failures=%d", wait, failures)
	}
}

// "Always allow" on a third-party MCP server lands in the shared MCP list,
// so the next caller that uses the same server is not asked again.
func TestRememberLocalRelayApprovalSharesAnAllowedMCPServer(t *testing.T) {
	withLocalRelayDataDir(t)
	if err := rememberLocalRelayApproval("mbot|b1|mcp:files", localrelay.WhitelistEntry{MCP: "files"}); err != nil {
		t.Fatal(err)
	}
	if err := rememberLocalRelayApproval("mbot|b2|mcp:Files", localrelay.WhitelistEntry{MCP: "Files"}); err != nil {
		t.Fatal(err)
	}
	s := loadLocalRelaySettings()
	if !s.MCPAllowed("files") {
		t.Fatalf("the MCP server is not on the shared list: %+v", s)
	}
	if len(s.MCPAllow) != 1 {
		t.Fatalf("MCPAllow = %v, want one entry", s.MCPAllow)
	}
}

// A save from an older dialog does not carry mcp_allow and must keep the
// list; "Forget them" clears the remembered answers and the MCP list with
// them; an explicit mcp_allow from the payload wins.
func TestSaveKeepsTheSharedMCPListUnlessThePersonForgetsIt(t *testing.T) {
	cur := localrelay.Settings{FilesEnabled: true, MCPAllow: []string{"files"}, Approved: []string{"mbot|b1|mcp:files"}}
	kept := foldMCPAllowForSave(cur, localrelay.Settings{FilesEnabled: true, Approved: []string{"mbot|b1|mcp:files"}})
	if len(kept.MCPAllow) != 1 || kept.MCPAllow[0] != "files" {
		t.Fatalf("an unrelated save dropped the MCP list: %+v", kept)
	}
	cleared := foldMCPAllowForSave(cur, localrelay.Settings{FilesEnabled: true, Approved: []string{}})
	if len(cleared.MCPAllow) != 0 {
		t.Fatalf("forgetting approvals kept the MCP list: %+v", cleared)
	}
	explicit := foldMCPAllowForSave(cur, localrelay.Settings{FilesEnabled: true, Approved: []string{"kept"}, MCPAllow: []string{"other"}})
	if len(explicit.MCPAllow) != 1 || explicit.MCPAllow[0] != "other" {
		t.Fatalf("explicit mcp_allow was overwritten: %+v", explicit)
	}
}
