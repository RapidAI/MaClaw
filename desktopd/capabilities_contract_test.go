package desktopd

import (
	"encoding/json"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// The Hub reads the capability document by its field names: the admin
// panel shows the device kinds, the images and the host prerequisites, and
// a stored report is read back the same way. A renamed field would arrive
// empty without any error, so the names are pinned here.
func TestCapabilityDocumentKeepsTheFieldsTheHubReads(t *testing.T) {
	raw, err := json.Marshal(Capabilities{
		Capabilities: desktop.Capabilities{
			Docker:       desktop.DockerCapability{OK: true, Version: "29.1.3", Arch: "amd64"},
			DesktopTypes: []desktop.DesktopTypeCapability{{Type: "android_phone"}},
			Images:       []desktop.ImageCapability{{Name: "maclaw-redroid:12"}},
			ADB:          desktop.ADBCapability{Available: true},
			Binder:       desktop.BinderCapability{Available: true, Path: binderFSPath},
			Isolation:    desktop.IsolationCapability{Enabled: true},
			At:           "2026-12-07T08:00:00Z",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"docker", "desktop_types", "images", "adb", "binder", "isolation", "at"} {
		if _, ok := doc[key]; !ok {
			t.Errorf("the capability document has no %q field", key)
		}
	}
}
