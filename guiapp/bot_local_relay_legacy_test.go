package guiapp

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// The legacy dialog only knows ask and full, so an MBot bucket set to
// denied is stored with legacy permission "ask". Saving that unchanged field
// (after editing a folder, the size limit or nothing) must not widen the
// caller to ask; a real change of the legacy field still applies.
func TestLegacySaveKeepsTheMBotDeniedBucket(t *testing.T) {
	withLocalRelayDataDir(t)
	localRelaySettingsMu.Lock()
	s := loadLocalRelaySettingsLocked()
	s.Callers = map[string]localrelay.CallerAccess{
		string(localrelay.CallerMBot):       {Files: localrelay.AccessModeDenied, Network: localrelay.AccessModeAsk},
		string(localrelay.CallerCloudAgent): {Files: localrelay.AccessModeAsk, Network: localrelay.AccessModeAsk},
	}
	s.Permission = localrelay.PermissionAsk
	err := saveLocalRelaySettingsLocked(s)
	cur := loadLocalRelaySettingsLocked()
	localRelaySettingsMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	in := loadLocalRelaySettings()
	in.Permission = localrelay.PermissionAsk
	in.MaxTransferMB = 300
	next := foldLegacyPermissionForSave(cur, in)
	if got := next.FileAccess(string(localrelay.CallerMBot)); got != localrelay.AccessModeDenied {
		t.Fatalf("saving unchanged legacy permission widened mbot files to %q", got)
	}
	if got := next.NetworkAccess(string(localrelay.CallerMBot)); got != localrelay.AccessModeAsk {
		t.Fatalf("saving unchanged legacy permission changed mbot network to %q", got)
	}

	// Switching the legacy permission to full is a real change and wins.
	thenFull := next
	thenFull.Permission = localrelay.PermissionFull
	full := foldLegacyPermissionForSave(next, thenFull)
	if got := full.FileAccess(string(localrelay.CallerMBot)); got != localrelay.AccessModeFull {
		t.Fatalf("legacy change to full was dropped: %q", got)
	}

	// And full -> ask still goes back to asking.
	thenAsk := full
	thenAsk.Permission = localrelay.PermissionAsk
	back := foldLegacyPermissionForSave(full, thenAsk)
	if got := back.FileAccess(string(localrelay.CallerMBot)); got != localrelay.AccessModeAsk {
		t.Fatalf("legacy change back to ask was dropped: %q", got)
	}
	localRelaySettingsMu.Lock()
	err = saveLocalRelaySettingsLocked(back)
	got := loadLocalRelaySettingsLocked()
	localRelaySettingsMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got.FileAccess(string(localrelay.CallerMBot)) != localrelay.AccessModeAsk || got.Permission != localrelay.PermissionAsk {
		t.Fatalf("saved ask: files=%q permission=%q", got.FileAccess(string(localrelay.CallerMBot)), got.Permission)
	}
}
