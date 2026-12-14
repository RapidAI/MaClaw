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
