package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/accessibility"
	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

func TestComputerWindowsListsCandidates(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	out := cuHandleWindows(map[string]interface{}{})
	if !strings.HasPrefix(out, "computer_windows:") {
		t.Fatalf("out = %q", out)
	}
	if strings.Contains(out, "could not name any window") {
		t.Skip("this host names no window")
	}
	for _, line := range strings.Split(out, "\n") {
		if line == "" || strings.HasPrefix(line, "computer_windows:") {
			continue
		}
		if !strings.Contains(line, "id=") {
			t.Fatalf("every listed window needs an id: %q", line)
		}
	}
}

func TestComputerWindowsFiltersByTitle(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	if len(accessibility.ListWindows()) == 0 {
		t.Skip("this host names no window")
	}
	out := cuHandleWindows(map[string]interface{}{"window": "zzz-no-such-window-zzz"})
	if !strings.Contains(out, "no window matches") {
		t.Fatalf("out = %q", out)
	}
}

func TestComputerFocusByUnknownWindowIDRefuses(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	out := cuHandleFocus(map[string]interface{}{"id": 4242424242})
	if !strings.Contains(out, "no window with id") {
		t.Fatalf("out = %q", out)
	}
}

func TestComputerFocusStillNeedsATarget(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	out := cuHandleFocus(map[string]interface{}{})
	if !strings.Contains(out, "missing window") {
		t.Fatalf("out = %q", out)
	}
}

func TestWindowConsentStateHonorsBothGates(t *testing.T) {
	sess := computeruse.NewSession(computeruse.DefaultConfig())
	sess.SetApprovedApps(nil, true)
	if got := cuWindowConsentState(sess, "Chrome - Google", []string{"chrome", "google"}); got != "needs approval" {
		t.Fatalf("empty target allowlist must not read as allowed; got %q", got)
	}
	// Matching the target allowlist is not consent.
	sess.SetTargetApps([]string{"Chrome"})
	if got := cuWindowConsentState(sess, "Chrome - Google", []string{"chrome", "google"}); got != "needs approval" {
		t.Fatalf("target allowlist must not stand in for approval; got %q", got)
	}
	sess.SetApprovedApps([]string{"chrome"}, true)
	if got := cuWindowConsentState(sess, "Chrome - Google", []string{"chrome", "google"}); got != "approved" {
		t.Fatalf("approved app = %q", got)
	}
	sess.SetApprovedApps([]string{"chrome"}, false)
	sess.SetTargetApps([]string{"Notepad"})
	if got := cuWindowConsentState(sess, "Chrome - Google", []string{"chrome", "google"}); got != "outside target apps" {
		t.Fatalf("window outside the allowlist = %q", got)
	}

	open := computeruse.NewSession(computeruse.DefaultConfig())
	if got := cuWindowConsentState(open, "Chrome - Google", []string{"chrome"}); got != "not restricted" {
		t.Fatalf("default policy = %q", got)
	}
	open.SetTargetApps([]string{"Chrome"})
	if got := cuWindowConsentState(open, "Chrome - Google", []string{"chrome"}); got != "allowed by target apps" {
		t.Fatalf("allowlist-allowed window = %q", got)
	}
	open.SetApprovedApps([]string{"chrome"}, false)
	if got := cuWindowConsentState(open, "Chrome - Google", []string{"chrome"}); got != "approved" {
		t.Fatalf("approved window = %q", got)
	}
}

func TestComputerUseConsentReachesTheSession(t *testing.T) {
	resetComputerUseRuntimeForTest(t)
	prev := computerUseConsentFn
	computerUseConsentFn = func() ([]string, bool, bool) {
		return []string{"chrome"}, true, true
	}
	t.Cleanup(func() { computerUseConsentFn = prev })
	sess := cuSession()
	if !sess.Policy().AppApproved("chrome") {
		t.Fatal("the session must carry the consent list")
	}
	if sess.Policy().AppApproved("firefox") {
		t.Fatal("an unlisted app must not be approved")
	}
}
