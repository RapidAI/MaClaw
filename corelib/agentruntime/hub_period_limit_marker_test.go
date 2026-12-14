package agentruntime

import "testing"

// The Hub service denial wording carries no provider brand any more. The
// period-quota markers are what make such a denial non-retryable and schedule
// the next window, so the rewording must not lose them.
func TestHubPeriodLimitMarkerSurvivesBrandNeutralWording(t *testing.T) {
	periodCases := []string{
		"Hub 服务周期限流：当前周期额度已用尽，约 6 小时 后恢复。",
		"Hub 服务周期限流：当前周期额度已用尽。",
		"LLM call failed: Hub 服务周期限流：当前周期额度已用尽，约 6 小时 后恢复。",
	}
	for _, text := range periodCases {
		if !HasHubPeriodLimitMarker(text) {
			t.Fatalf("HasHubPeriodLimitMarker(%q)=false, want true", text)
		}
		if HasHubGatewayPressureMarker(text) {
			t.Fatalf("HasHubGatewayPressureMarker(%q)=true, want false: a period quota is not gateway pressure", text)
		}
	}
	// An older server still sends the brand-named wording; it must keep the
	// same scheduling decision.
	if !HasHubPeriodLimitMarker("MaClaw 官方周期限流：当前周期额度已用尽") {
		t.Fatal("legacy brand-named period text must stay recognizable")
	}
	// The exhausted-credits wording is a quota signal, not a period window.
	if HasHubPeriodLimitMarker("Hub 服务额度已用尽：请兑换额度或切换其他模型提供方。") {
		t.Fatal("an exhausted credit balance is not a period window")
	}
}
