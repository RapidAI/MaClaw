package plugin

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrustStore_FirstLoadPromptsConfirm(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "plugin_trust.db")

	confirmed := false
	ts := &TrustStore{
		trusted:  make(map[string]bool),
		filePath: fp,
		confirm: func(name, pluginDir string) bool {
			confirmed = true
			return true
		},
	}

	result := ts.CheckTrust("new-plugin", "/some/dir")
	if !confirmed {
		t.Error("confirm callback was not called")
	}
	if !result {
		t.Error("expected trust to be granted")
	}
	if !ts.IsTrusted("new-plugin") {
		t.Error("plugin should be trusted after confirmation")
	}

	// Verify persisted to SQLite on disk and reloadable.
	if _, err := os.Stat(fp); err != nil {
		t.Fatalf("expected sqlite trust db at %s: %v", fp, err)
	}
	reloaded := OpenTrustStore(fp)
	if !reloaded.IsTrusted("new-plugin") {
		t.Error("plugin not found in reloaded sqlite trust store")
	}
}

func TestTrustStore_AlreadyTrustedSkipsConfirm(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "plugin_trust.db")

	seed := OpenTrustStore(fp)
	seed.confirm = func(string, string) bool { return true }
	if !seed.CheckTrust("existing-plugin", "/dir") {
		t.Fatal("seed CheckTrust failed")
	}

	confirmCalled := false
	ts := OpenTrustStore(fp)
	ts.confirm = func(name, pluginDir string) bool {
		confirmCalled = true
		return true
	}

	result := ts.CheckTrust("existing-plugin", "/dir")
	if confirmCalled {
		t.Error("confirm should not be called for already-trusted plugin")
	}
	if !result {
		t.Error("expected trust to be granted for existing plugin")
	}
}

func TestTrustStore_DeniedNotTrusted(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "plugin_trust.db")

	ts := &TrustStore{
		trusted:  make(map[string]bool),
		filePath: fp,
		confirm: func(name, pluginDir string) bool {
			return false
		},
	}

	result := ts.CheckTrust("untrusted", "/dir")
	if result {
		t.Error("expected trust to be denied")
	}
	if ts.IsTrusted("untrusted") {
		t.Error("plugin should not be trusted after denial")
	}
}

func TestTrustStore_NilConfirmFunc(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "plugin_trust.db")

	ts := &TrustStore{
		trusted:  make(map[string]bool),
		filePath: fp,
		confirm:  nil,
	}

	result := ts.CheckTrust("no-confirm", "/dir")
	if result {
		t.Error("expected false when confirm is nil")
	}
}

func TestTrustStore_LoadFromDisk(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "plugin_trust.db")

	seed := OpenTrustStore(fp)
	seed.confirm = func(string, string) bool { return true }
	for _, name := range []string{"a", "b", "c"} {
		seed.CheckTrust(name, "/dir")
	}
	seed.GrantLocal("user", "mod1", "sha-123", []string{"tool.deny", "turn.steer"})

	ts := OpenTrustStore(fp)
	for _, name := range []string{"a", "b", "c"} {
		if !ts.IsTrusted(name) {
			t.Errorf("%q should be trusted", name)
		}
	}
	if ts.IsTrusted("d") {
		t.Error("d should not be trusted")
	}
	if !ts.GoModuleTrusted("user", "mod1", "sha-123") {
		t.Error("mod1 should be hash-trusted after sqlite reload")
	}
	grants := ts.AdvancedGrants("user", "mod1", "sha-123")
	if len(grants) != 2 || grants[0] != "tool.deny" || grants[1] != "turn.steer" {
		t.Errorf("unexpected grants after reload: %v", grants)
	}
}

func TestTrustStore_LoadMissingFile(t *testing.T) {
	ts := &TrustStore{
		trusted:  make(map[string]bool),
		filePath: "/nonexistent/path/plugin_trust.db",
	}
	ts.load() // should not panic
	if len(ts.trusted) != 0 {
		t.Error("expected empty trusted map for missing file")
	}
}

func TestTrustStore_LoadCorruptDB(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "plugin_trust.db")
	_ = os.WriteFile(fp, []byte("not a sqlite database"), 0o644)

	ts := OpenTrustStore(fp)
	if len(ts.trusted) != 0 {
		t.Error("expected empty trusted map for corrupt db")
	}
}
