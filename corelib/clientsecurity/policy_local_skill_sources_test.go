package clientsecurity

import "testing"

// TestSkillLocalInstallSourcesNeedNoNetwork pins that a manage_skill install
// carrying a local file source (zip_path / dir_path — the 2026-12-19 local
// install actions) classifies as the "local" channel: skillInstallNeedsNetwork
// must be false so a network-restricted Hub policy does not block a purely
// local install, and the source must resolve to local for source-allowlist
// checks. normalizeSkillSource maps "zip" → "local".
func TestSkillLocalInstallSourcesNeedNoNetwork(t *testing.T) {
	for _, key := range []string{"zip_path", "dir_path"} {
		args := map[string]interface{}{"action": "install", key: `C:\skills\pkg`}
		if !isSkillInstallTool("manage_skill", args) {
			t.Fatalf("manage_skill install with %s should count as an install tool", key)
		}
		if skillInstallNeedsNetwork("manage_skill", args) {
			t.Errorf("%s install classified as networked, want local-only", key)
		}
		if got := normalizeSkillSource(effectiveSkillSource(args)); got != "local" {
			t.Errorf("%s effective source = %q, want local", key, got)
		}
		if !explicitSkillSource(args) {
			t.Errorf("%s should count as an explicit source", key)
		}
	}
}
