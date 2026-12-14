package computeruse

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAppKeyFromTitle(t *testing.T) {
	cases := map[string]string{
		"记事本 - 文本文档":      "记事本",
		"Chrome - Google": "chrome",
		"  Notepad  ":     "notepad",
		"":                "",
	}
	for title, want := range cases {
		if got := AppKeyFromTitle(title); got != want {
			t.Fatalf("AppKeyFromTitle(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestPolicyRefusesAnAppNobodyApproved(t *testing.T) {
	p := NewPolicy(Config{})
	p.SetApprovedApps([]string{"记事本"}, true)
	if err := p.AllowClickAt(1, 1, "记事本 - 文本文档"); err != nil {
		t.Fatalf("an approved app must pass: %v", err)
	}
	err := p.AllowClickAt(1, 1, "Chrome - Google")
	if err == nil {
		t.Fatal("an app nobody approved must be refused")
	}
}

func TestPolicyTargetAppsDoNotStandInForApproval(t *testing.T) {
	// The allowlist and the consent list are two gates. A window has to
	// pass both: an allowlist says which apps may be touched, an approval
	// says the person agreed to this one.
	p := NewPolicy(Config{TargetApps: []string{"Chrome"}})
	p.SetApprovedApps(nil, true)
	if err := p.AllowClickAt(1, 1, "Chrome - Google"); err == nil {
		t.Fatal("the target-app allowlist is not an approval")
	}
	p.SetApprovedApps([]string{"chrome"}, true)
	if err := p.AllowClickAt(1, 1, "Chrome - Google"); err != nil {
		t.Fatalf("an approved app must pass: %v", err)
	}
}

func TestPolicyConsentFailsClosedOnAnUnknownTitle(t *testing.T) {
	p := NewPolicy(Config{})
	p.SetApprovedApps([]string{"chrome"}, true)
	if err := p.AllowClickAt(1, 1, ""); err == nil {
		t.Fatal("a window with no readable title must be refused when consent is required")
	}
}

func TestAppKeysCoverEveryTitleSegment(t *testing.T) {
	keys := AppKeysFromTitle("Inbox - Gmail - Chrome")
	found := false
	for _, key := range keys {
		if key == "chrome" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the app named after the caption must be among the keys: %#v", keys)
	}
}

func TestAppKeyTruncatesOnARuneBoundary(t *testing.T) {
	key := AppKeyFromTitle(strings.Repeat("记", 40) + " - tail")
	if len([]rune(key)) > 64 {
		t.Fatalf("key is %d runes", len([]rune(key)))
	}
	if !utf8.ValidString(key) {
		t.Fatalf("key is not valid UTF-8: %q", key)
	}
}

func TestPolicyConsentIsOffUntilItIsTurnedOn(t *testing.T) {
	p := NewPolicy(Config{})
	if err := p.AllowClickAt(1, 1, "Chrome - Google"); err != nil {
		t.Fatalf("consent must stay off by default: %v", err)
	}
}

func TestPolicyBlockedWindowsStillWinOverConsent(t *testing.T) {
	p := NewPolicy(Config{})
	p.SetApprovedApps([]string{"用户账户控制"}, true)
	if err := p.AllowClickAt(1, 1, "用户账户控制"); err == nil {
		t.Fatal("a security surface must stay refused")
	}
}

func TestSessionCarriesTheConsentList(t *testing.T) {
	s := NewSession(DefaultConfig())
	s.SetApprovedApps([]string{"chrome"}, true)
	if !s.Policy().AppApproved("chrome") {
		t.Fatal("the session must carry the consent list")
	}
	if s.Policy().AppApproved("firefox") {
		t.Fatal("an unlisted app must not be approved")
	}
}
