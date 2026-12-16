package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

func TestMBotThreeStateBucketEditAndLegacyFold(t *testing.T) {
	cur := localrelay.Settings{
		FilesEnabled: true,
		Permission:   localrelay.PermissionAsk,
		Callers: map[string]localrelay.CallerAccess{
			string(localrelay.CallerMBot):       {Files: localrelay.AccessModeDenied, Network: localrelay.AccessModeAsk},
			string(localrelay.CallerCloudAgent): {Files: localrelay.AccessModeFull, Network: localrelay.AccessModeDenied},
		},
	}
	// An explicit three-state edit wins even when the legacy field still says ask.
	in := cur
	in.Permission = localrelay.PermissionAsk
	in.Callers = map[string]localrelay.CallerAccess{
		string(localrelay.CallerMBot): {Files: localrelay.AccessModeFull, Network: localrelay.AccessModeDenied},
	}
	out := foldLegacyPermissionForSave(cur, in)
	if got := out.FileAccess(string(localrelay.CallerMBot)); got != localrelay.AccessModeFull {
		t.Fatalf("mbot files = %q, want full", got)
	}
	if got := out.NetworkAccess(string(localrelay.CallerMBot)); got != localrelay.AccessModeDenied {
		t.Fatalf("mbot network = %q, want denied", got)
	}
	if out.Permission != localrelay.PermissionFull {
		t.Fatalf("legacy permission = %q, want full", out.Permission)
	}
	if out.FileAccess(string(localrelay.CallerCloudAgent)) != localrelay.AccessModeFull ||
		out.NetworkAccess(string(localrelay.CallerCloudAgent)) != localrelay.AccessModeDenied {
		t.Fatalf("cloud-agent bucket changed: %+v", out.Callers)
	}

	// An older dialog that sends no callers at all keeps the stored denied bucket
	// and still does not touch the other caller.
	legacyIn := localrelay.Settings{FilesEnabled: true, Permission: localrelay.PermissionAsk}
	kept := foldLegacyPermissionForSave(cur, legacyIn)
	if got := kept.FileAccess(string(localrelay.CallerMBot)); got != localrelay.AccessModeDenied {
		t.Fatalf("legacy save widened mbot files to %q", got)
	}
	if got := kept.FileAccess(string(localrelay.CallerCloudAgent)); got != localrelay.AccessModeFull {
		t.Fatalf("legacy save dropped cloud-agent bucket: %q", got)
	}
}

func TestLocalRelaySettingsCacheSeesSameSizeSameMtimeRewrite(t *testing.T) {
	withLocalRelayDataDir(t)
	path := localRelaySettingsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	first := []byte(`{"approved":["from-disk-1"],"files_enabled":true,"permission":"ask"}`)
	second := []byte(`{"approved":["from-disk-2"],"files_enabled":true,"permission":"ask"}`)
	if len(first) != len(second) {
		t.Fatal("test bodies must have the same length")
	}
	if err := os.WriteFile(path, first, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := loadLocalRelaySettings(); len(got.Approved) != 1 || got.Approved[0] != "from-disk-1" {
		t.Fatalf("first load: %+v", got.Approved)
	}
	if err := os.WriteFile(path, second, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := loadLocalRelaySettings(); len(got.Approved) != 1 || got.Approved[0] != "from-disk-2" {
		t.Fatalf("same-size same-mtime rewrite was not read: %+v", got.Approved)
	}
}

func TestLocalRelayAuditRecordsAndTrims(t *testing.T) {
	withLocalRelayDataDir(t)
	recordLocalRelayAudit(localrelay.AuditEvent{
		At: time.Now().UTC(), Op: localrelay.OpReadText, Caller: "mbot", BotID: "b1", Path: "C:/Docs/a.txt", Result: "ok",
	})
	recordLocalRelayAudit(localrelay.AuditEvent{
		At: time.Now().UTC(), Op: localrelay.OpLanCopy, Caller: "mbot", BotID: "b1", Host: "10.0.0.5", Port: 22, Result: "denied", Error: "declined",
	})
	items := listLocalRelayAudit(50)
	if len(items) != 2 || items[0].Op != localrelay.OpLanCopy || items[1].Op != localrelay.OpReadText {
		t.Fatalf("audit list = %+v", items)
	}
	if items[0].Result != "denied" || items[0].Host != "10.0.0.5" || items[0].Port != 22 {
		t.Fatalf("audit entry = %+v", items[0])
	}
	if got := listLocalRelayAudit(1); len(got) != 1 || got[0].Op != localrelay.OpLanCopy {
		t.Fatalf("limited audit list = %+v", got)
	}
	many := make([]LocalRelayAuditEntry, 505)
	for i := range many {
		many[i] = LocalRelayAuditEntry{Op: "list"}
	}
	if trimmed := trimLocalRelayAudit(many, localRelayAuditKeep); len(trimmed) != localRelayAuditKeep {
		t.Fatalf("trimmed to %d, want %d", len(trimmed), localRelayAuditKeep)
	}
}

func TestLocalRelayAtomicWritesLeaveNoTempFiles(t *testing.T) {
	withLocalRelayDataDir(t)
	if err := saveLocalRelayCredential("lan-login", "tester", "secret-password", "", ""); err != nil {
		t.Fatal(err)
	}
	recordLocalRelayAudit(localrelay.AuditEvent{At: time.Now().UTC(), Op: localrelay.OpList, Result: "ok"})
	localRelaySettingsMu.Lock()
	err := saveLocalRelaySettingsLocked(localrelay.DefaultSettings(t.TempDir()))
	localRelaySettingsMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(localRelayCredentialsPath())
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
	if cred, err := resolveLocalRelayCredential("lan-login"); err != nil || cred.Password != "secret-password" {
		t.Fatalf("credential after atomic write: %+v err=%v", cred, err)
	}
}

func TestLocalRelayCredentialsStayOnComputerAndResolveByName(t *testing.T) {
	withLocalRelayDataDir(t)
	if err := saveLocalRelayCredential("lan-login", "tester", "secret-password", "", ""); err != nil {
		t.Fatal(err)
	}
	cred, err := resolveLocalRelayCredential("LAN-LOGIN")
	if err != nil {
		t.Fatal(err)
	}
	if cred.User != "tester" || cred.Password != "secret-password" {
		t.Fatalf("resolved credential = %+v", cred)
	}
	views := listLocalRelayCredentialViews()
	if len(views) != 1 || views[0].Name != "lan-login" || !views[0].HasPassword || views[0].HasPrivateKey {
		t.Fatalf("credential views = %+v", views)
	}
	// Replacing by the same name keeps one entry; deleting removes it.
	if err := saveLocalRelayCredential("lan-login", "tester", "", "PRIVATE-KEY", "pass"); err != nil {
		t.Fatal(err)
	}
	cred, err = resolveLocalRelayCredential("lan-login")
	if err != nil {
		t.Fatal(err)
	}
	if cred.Password != "" || cred.PrivateKey != "PRIVATE-KEY" || cred.KeyPassphrase != "pass" {
		t.Fatalf("updated credential = %+v", cred)
	}
	if views := listLocalRelayCredentialViews(); len(views) != 1 || !views[0].HasPrivateKey {
		t.Fatalf("updated views = %+v", views)
	}
	var a App
	state, err := a.DeleteBotLocalAccessCredential("lan-login")
	if err != nil || state == nil || len(state.Credentials) != 0 {
		t.Fatalf("delete via app: state=%+v err=%v", state, err)
	}
	if _, err := resolveLocalRelayCredential("lan-login"); localrelay.CodeOf(err) != localrelay.CodeInvalid {
		t.Fatalf("deleted credential still resolves: %v", err)
	}
	// No secret is ever written into the view or the error text.
	if _, err := resolveLocalRelayCredential("missing"); err == nil || err.Error() == "" {
		t.Fatalf("missing credential error = %v", err)
	}
}
