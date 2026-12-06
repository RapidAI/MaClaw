package botmgmt

import (
	"encoding/json"
	"testing"
)

func TestMergeHelpInstanceServiceGroup(t *testing.T) {
	if _, ok := mergeHelpInstanceServiceGroup(nil, "ops-pro"); ok {
		t.Fatal("nil metadata must not be replaced")
	}
	if _, ok := mergeHelpInstanceServiceGroup(json.RawMessage("null"), "system-free"); ok {
		t.Fatal("null metadata must not be replaced")
	}
	merged, ok := mergeHelpInstanceServiceGroup(json.RawMessage(`{"ve_employee_id":"maclaw-help","llm_service_group_id":"old"}`), "")
	if !ok || merged["llm_service_group_id"] != OnlineHelpDefaultServiceGroupID || merged["ve_employee_id"] != OnlineHelpEmployeeID {
		t.Fatalf("merged=%v ok=%v", merged, ok)
	}
	if _, ok := mergeHelpInstanceServiceGroup(json.RawMessage(`{"ve_employee_id":"maclaw-help","llm_service_group_id":"system-free"}`), "ve-service"); ok {
		t.Fatal("an already matching group must not be patched")
	}
	if got := NormalizeOnlineHelpServiceGroup("  Ve-Service "); got != OnlineHelpDefaultServiceGroupID {
		t.Fatalf("normalize legacy = %q", got)
	}
	if got := NormalizeOnlineHelpServiceGroup(" SYSTEM-FREE "); got != OnlineHelpDefaultServiceGroupID {
		t.Fatalf("normalize free case = %q", got)
	}
	if got := NormalizeOnlineHelpServiceGroup(" ops-pro "); got != "ops-pro" {
		t.Fatalf("normalize explicit = %q", got)
	}
}
