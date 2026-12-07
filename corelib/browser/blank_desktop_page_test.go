package browser

import (
	"strings"
	"testing"
)

// A desktop browser hands back its start tab (chrome://newtab), a tab that
// only carries a saved login (data:,), or a page it reset. Reading one of
// those as "the page" is what makes the model reload the real page again
// and again.
func TestBlankDesktopPageURL(t *testing.T) {
	for _, raw := range []string{"", "about:blank", "chrome://newtab/", "data:,", "chrome-untrusted://x"} {
		if !blankDesktopPageURL(raw) {
			t.Fatalf("%q should count as a blank page", raw)
		}
	}
	for _, raw := range []string{"https://www.jd.com/", "https://m.jd.com/", "https://search.jd.com/Search?keyword=water"} {
		if blankDesktopPageURL(raw) {
			t.Fatalf("%q should not count as a blank page", raw)
		}
	}
}

// The login wall and the QR code are the person's step, and the desktop
// layer turns the flags into one structured question. The browser layer must
// not ask for a takeover on the first typeable sign-in form: a sign-in page
// is not a takeover by itself (corelib/browser/playbook.go).
func TestObserveDisplayLeavesTheLoginWallToTheDesktopLayer(t *testing.T) {
	display := formatObserveDisplay(BrowserSnapshot{URL: "https://www.jd.com/", Title: "京东", Probe: true, PageFlags: BrowserPageFlags{LoginWall: true}})
	if !strings.Contains(display, "page flags: login_wall") {
		t.Fatalf("the flag must stay in the display so the desktop can escalate: %q", display)
	}
	if strings.Contains(display, "request_takeover") {
		t.Fatalf("a typeable sign-in form must not ask for a takeover here: %q", display)
	}
}

// A shopping run moves between www, the bare host and the mobile host: they
// are one site, and the tab that holds it is the one the run has to read.
func TestPickSiteTabMatchesTheSiteRoot(t *testing.T) {
	pages := []TargetInfo{
		{ID: "blank", Type: "page", URL: "about:blank"},
		{ID: "other", Type: "page", URL: "https://example.com/other"},
		{ID: "mobile", Type: "page", URL: "https://m.jd.com/"},
	}
	if got := pickSiteTab(pages, "blank", "jd.com", "run-1"); got != "mobile" {
		t.Fatalf("the mobile page of the site should be picked, got %q", got)
	}
	if got := pickSiteTab(pages, "blank", "example.com", "run-1"); got != "other" {
		t.Fatalf("the page of that site should be picked, got %q", got)
	}
	if got := pickSiteTab(pages, "blank", "jd.com", "run-1"); got == "blank" {
		t.Fatal("the attached tab must not be picked again")
	}
}

// A tab another run opened belongs to that run.
func TestPickSiteTabSkipsAnotherRunsTab(t *testing.T) {
	NoteRunTab("bot-x", "run-other", "tab-other")
	t.Cleanup(func() { EndRunTabs("run-other") })
	pages := []TargetInfo{
		{ID: "tab-other", Type: "page", URL: "https://www.jd.com/"},
		{ID: "tab-mine", Type: "page", URL: "https://www.jd.com/other"},
	}
	if got := pickSiteTab(pages, "blank", "jd.com", "run-mine"); got != "tab-mine" {
		t.Fatalf("another run's tab must be left alone, got %q", got)
	}
	if got := pickSiteTab(pages, "blank", "jd.com", "run-other"); got != "tab-other" {
		t.Fatalf("the run's own tab should be picked, got %q", got)
	}
}

// The note only applies once the run has opened a site: a fresh session on
// the start tab is normal and must stay quiet.
func TestDesktopBlankPageNoteNeedsASite(t *testing.T) {
	if note := desktopBlankPageNoteFor("about:blank", "", blankPageState{}); note != "" {
		t.Fatalf("a session that never navigated must stay quiet: %q", note)
	}
	if note := desktopBlankPageNoteFor("https://www.jd.com/", "jd.com", blankPageState{}); note != "" {
		t.Fatalf("a real page must stay quiet: %q", note)
	}
}

// The advice has to follow what is true: telling the run not to navigate on
// a page whose site is gone strands it, and telling it to navigate on a page
// that holds the site starts the reload loop.
func TestDesktopBlankPageNoteFollowsTheSite(t *testing.T) {
	// The site is open in another tab the run may not move to.
	elsewhere := desktopBlankPageNoteFor("about:blank", "jd.com", blankPageState{SiteTabFound: true})
	if !strings.Contains(elsewhere, "Do not navigate again") {
		t.Fatalf("the site is elsewhere, the run must not reload it: %q", elsewhere)
	}
	// The site is gone: navigating again is the way back.
	gone := desktopBlankPageNoteFor("about:blank", "jd.com", blankPageState{})
	if !strings.Contains(gone, "Navigating again") {
		t.Fatalf("a gone site must be reachable again: %q", gone)
	}
	// The retries ran out: the person has to look.
	tired := desktopBlankPageNoteFor("about:blank", "jd.com", blankPageState{Retries: desktopBlankRetryLimit})
	if !strings.Contains(tired, "Stop navigating") {
		t.Fatalf("the run must stop reloading and ask the person: %q", tired)
	}
	// The run moved to the tab that holds the site and that tab is empty
	// too: the site itself is not serving the run.
	moved := desktopBlankPageNoteFor("about:blank", "jd.com", blankPageState{Moved: true, SiteTabFound: true})
	if !strings.Contains(moved, "the site itself is not serving") {
		t.Fatalf("an empty site page must say so: %q", moved)
	}
	// request_takeover is a desktop action: it must not be named in a
	// session that no desktop run owns.
	if strings.Contains(gone, "request_takeover") {
		t.Fatalf("a session without a desktop run must not name a desktop action: %q", gone)
	}
	desktop := desktopBlankPageNoteFor("about:blank", "jd.com", blankPageState{Desktop: true})
	if !strings.Contains(desktop, "request_takeover") {
		t.Fatalf("a desktop run must be able to hand the window over: %q", desktop)
	}
}

// The recovery's rules are decided without the browser, so they can be
// pinned here: the site may be gone, the move may be the same tab again, and
// the run may have moved as often as it may.
func TestDecideSiteAdoption(t *testing.T) {
	gone := decideSiteAdoption("", "tab-old", 0)
	if gone.SiteFound || gone.Move {
		t.Fatalf("a site in no tab must not be adopted: %+v", gone)
	}
	same := decideSiteAdoption("tab-old", "tab-old", 0)
	if !same.SiteFound || same.Move {
		t.Fatalf("the tab the run moved to last must not be taken again: %+v", same)
	}
	spent := decideSiteAdoption("tab-new", "tab-old", desktopAdoptLimit)
	if !spent.SiteFound || spent.Move {
		t.Fatalf("the run must stop moving after the limit: %+v", spent)
	}
	fresh := decideSiteAdoption("tab-new", "tab-old", desktopAdoptLimit-1)
	if !fresh.SiteFound || !fresh.Move || fresh.Target != "tab-new" {
		t.Fatalf("a fresh candidate must be taken: %+v", fresh)
	}
}

// A stale tab the ledger never saw must not outrank the tab the run owns.
func TestPickSiteTabPrefersTheRunsOwnTab(t *testing.T) {
	NoteRunTab("bot-y", "run-mine", "tab-mine")
	t.Cleanup(func() { EndRunTabs("run-mine") })
	pages := []TargetInfo{
		{ID: "blank", Type: "page", URL: "about:blank"},
		{ID: "tab-stale", Type: "page", URL: "https://www.jd.com/stale"},
		{ID: "tab-mine", Type: "page", URL: "https://www.jd.com/mine"},
	}
	if got := pickSiteTab(pages, "blank", "jd.com", "run-mine"); got != "tab-mine" {
		t.Fatalf("the run's own tab must win over a stale one, got %q", got)
	}
}
