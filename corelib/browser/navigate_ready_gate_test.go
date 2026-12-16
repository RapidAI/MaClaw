package browser

import (
	"strings"
	"testing"
	"time"
)

// jdRiskGateURL is the page JD puts up instead of the content when it
// refuses this browser: bot_d3130be30e9cbfac, run_b1974ca2, 2026-12-08.
// The page read as ready, held no interactive element and showed no sign-in
// form, so only the URL named what it was.
const jdRiskGateURL = "https://cfe.m.jd.com/privatedomain/risk_handler/03101900/?returnurl=https%3A%2F%2Fsearch.jd.com%2FSearch"

func TestRiskGateURL(t *testing.T) {
	if riskGateURL(jdRiskGateURL) == "" {
		t.Fatalf("%s should be a gate", jdRiskGateURL)
	}
	for _, u := range []string{
		"https://search.jd.com/Search?keyword=water",
		"https://m.jd.com/",
		"https://passport.jd.com/login",
		"https://item.jd.com/100012043978.html",
	} {
		if riskGateURL(u) != "" {
			t.Fatalf("%s is not a gate", u)
		}
	}
}

func TestWaitPageReadyClassifiesRiskGate(t *testing.T) {
	useShortChallengeTimers(t, 4*time.Millisecond, time.Second)
	session, fake := newChallengeCDP(t, PageReadyState{ReadyState: "complete", URL: jdRiskGateURL, TextLen: 120})
	report, ok := session.waitPageReady()
	if !ok || report.Wall != RiskGateWall {
		t.Fatalf("report=%#v ok=%t", report, ok)
	}
	if report.Ready {
		t.Fatal("a gate page is not a ready page")
	}
	if reloads, navigations := fake.counts(); reloads != 0 || navigations != 0 {
		t.Fatalf("the gate check sent requests: reloads=%d navigations=%d", reloads, navigations)
	}
}

// JD's gate carries the page it bounced from in returnurl. That URL names a
// sign-in host, but the page the browser is actually on is the gate; reading
// the query as the page opened a six-hour login takeover (run_0632,
// 2026-12-15).
func TestRiskGateWithLoginReturnURLStaysAGate(t *testing.T) {
	gate := "https://cfe.m.jd.com/privatedomain/risk_handler/03101900/?returnurl=https%3A%2F%2Fpassport.jd.com%2Fnew%2Flogin.aspx"
	if got := loginWallURL(gate); got != "" {
		t.Fatalf("%s read as a sign-in page (%q)", gate, got)
	}
	if riskGateURL(gate) == "" {
		t.Fatalf("%s not a gate", gate)
	}
	useShortChallengeTimers(t, 4*time.Millisecond, time.Second)
	session, _ := newChallengeCDP(t, PageReadyState{ReadyState: "complete", URL: gate, TextLen: 120})
	report, ok := session.waitPageReady()
	if !ok || report.Wall != RiskGateWall {
		t.Fatalf("report=%#v ok=%t", report, ok)
	}
	if strings.Contains(report.Note(), LoginWallMarker) || strings.Contains(report.Note(), "submit_secret") {
		t.Fatalf("gate note asks for a sign-in: %q", report.Note())
	}
}

func TestRiskGateNoteStopsTheStepWithoutAskingToSignIn(t *testing.T) {
	report := NavReadyReport{State: PageReadyState{URL: jdRiskGateURL, ReadyState: "complete", Interactive: 0}, Wall: RiskGateWall}
	note := report.Note()
	if !strings.Contains(note, "把这一步停下来告诉用户") {
		t.Fatalf("gate note = %q", note)
	}
	// The agent must not come back with "please sign in": MaClawSrv reads
	// that as a login wall and hands the desktop over, which is what froze
	// the bot desktop for hours.
	for _, unwanted := range []string{LoginWallMarker, "submit_secret", "登录", "验证码", "take over", "request_takeover"} {
		if strings.Contains(note, unwanted) {
			t.Fatalf("the gate note asks for a login (%q): %q", unwanted, note)
		}
	}
	if reason, take := wallHandsPageOver(RiskGateWall); take {
		t.Fatalf("the gate handed the desktop over: %q", reason)
	}
}

func TestRiskGateDoesNotHoldTheSite(t *testing.T) {
	if !wallStampsTheSite("rate_limit") {
		t.Fatal("a frequency refusal holds the site")
	}
	if wallStampsTheSite(RiskGateWall) {
		t.Fatal("a gate held the site: m.jd.com served the mobile page while search.jd.com was gated")
	}
}
