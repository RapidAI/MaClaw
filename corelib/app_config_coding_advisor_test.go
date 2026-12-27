package corelib

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCodingAdvisorDefaultSeedAndOptOutRoundTrip(t *testing.T) {
	defaults := AppConfigDefaults()
	if defaults.CodingAdvisorEnabled == nil || !*defaults.CodingAdvisorEnabled {
		t.Fatal("AppConfigDefaults must seed coding_advisor_enabled=true")
	}
	if !defaults.IsCodingAdvisorEnabled() {
		t.Fatal("the seeded default must read as enabled")
	}
	var optedOut AppConfig
	if err := json.Unmarshal([]byte(`{"coding_advisor_enabled":false}`), &optedOut); err != nil {
		t.Fatal(err)
	}
	if optedOut.IsCodingAdvisorEnabled() {
		t.Fatal("a stored explicit false must survive a load")
	}
	var untouched AppConfig
	if err := json.Unmarshal([]byte(`{}`), &untouched); err != nil {
		t.Fatal(err)
	}
	if !untouched.IsCodingAdvisorEnabled() {
		t.Fatal("an absent key must load as default-on")
	}
	// Final review is default-on (2026-12-27) and supports explicit opt-out.
	if defaults.CodingFinalReviewEnabled == nil || !*defaults.CodingFinalReviewEnabled {
		t.Fatal("AppConfigDefaults must seed coding_final_review_enabled=true")
	}
	if !untouched.IsCodingFinalReviewEnabled() {
		t.Fatal("coding_final_review_enabled must load as default-on")
	}
	var finalReviewOptedOut AppConfig
	if err := json.Unmarshal([]byte(`{"coding_final_review_enabled":false}`), &finalReviewOptedOut); err != nil {
		t.Fatal(err)
	}
	if finalReviewOptedOut.IsCodingFinalReviewEnabled() {
		t.Fatal("a stored explicit coding_final_review_enabled=false must survive a load")
	}
	// Plan coverage check stays opt-in.
	if untouched.IsCodingPlanCoverageCheckEnabled() {
		t.Fatal("coding_plan_coverage_check_enabled must stay default-off")
	}
}

func TestCodingFinalReviewTriggerPolicyConfig(t *testing.T) {
	defaults := AppConfigDefaults()
	if got := strings.Join(defaults.CodingFinalReviewTriggerList(), ","); got != "multi_file,bugfix,requirement_multi" {
		t.Fatalf("default triggers = %q", got)
	}
	if got := defaults.CodingFinalReviewMaxPerTurnValue(); got != 1 {
		t.Fatalf("default max per turn = %d, want 1", got)
	}
	if got, err := NormalizeCodingFinalReviewTriggers(" Bugfix , multi_file,bugfix "); err != nil || got != "multi_file,bugfix" {
		t.Fatalf("normalize = %q, %v", got, err)
	}
	if got, err := NormalizeCodingFinalReviewTriggers("requirement_multi"); err != nil || got != "requirement_multi" {
		t.Fatalf("normalize single = %q, %v", got, err)
	}
	for _, bad := range []string{"", " , ", "nope", "bugfix,unknown"} {
		if _, err := NormalizeCodingFinalReviewTriggers(bad); err == nil {
			t.Fatalf("triggers %q must be rejected", bad)
		}
	}
	var loaded AppConfig
	if err := json.Unmarshal([]byte(`{"coding_final_review_triggers":"bugfix","coding_final_review_max_per_turn":3}`), &loaded); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(loaded.CodingFinalReviewTriggerList(), ","); got != "bugfix" {
		t.Fatalf("loaded triggers = %q", got)
	}
	if got := loaded.CodingFinalReviewMaxPerTurnValue(); got != 3 {
		t.Fatalf("loaded cap = %d, want 3", got)
	}
	// A stored value outside the supported range is clamped, never treated as unlimited.
	var clamped AppConfig
	if err := json.Unmarshal([]byte(`{"coding_final_review_max_per_turn":99}`), &clamped); err != nil {
		t.Fatal(err)
	}
	if got := clamped.CodingFinalReviewMaxPerTurnValue(); got != CodingFinalReviewMaxPerTurnLimit {
		t.Fatalf("clamped cap = %d, want %d", got, CodingFinalReviewMaxPerTurnLimit)
	}
	var broken AppConfig
	if err := json.Unmarshal([]byte(`{"coding_final_review_triggers":"bogus"}`), &broken); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(broken.CodingFinalReviewTriggerList(), ","); got != DefaultCodingFinalReviewTriggers() {
		t.Fatalf("unreadable stored triggers = %q, want defaults", got)
	}
	var roundTrip AppConfig
	roundTrip.SetCodingFinalReviewTriggers("bugfix,multi_file")
	roundTrip.SetCodingFinalReviewMaxPerTurn(4)
	raw, err := json.Marshal(&roundTrip)
	if err != nil {
		t.Fatal(err)
	}
	var decoded AppConfig
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if got := decoded.CodingFinalReviewMaxPerTurnValue(); got != 4 {
		t.Fatalf("round-trip cap = %d, want 4", got)
	}
	if got := strings.Join(decoded.CodingFinalReviewTriggerList(), ","); got != "multi_file,bugfix" {
		t.Fatalf("round-trip triggers = %q", got)
	}
}
