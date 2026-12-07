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
	if note := desktopBlankPageNoteFor("about:blank", ""); note != "" {
		t.Fatalf("a session that never navigated must stay quiet: %q", note)
	}
	if note := desktopBlankPageNoteFor("https://www.jd.com/", "jd.com"); note != "" {
		t.Fatalf("a real page must stay quiet: %q", note)
	}
	note := desktopBlankPageNoteFor("about:blank", "jd.com")
	if !strings.Contains(note, "request_takeover") {
		t.Fatalf("the blank page note must hand the window to the person: %q", note)
	}
	if !strings.Contains(note, "Do not navigate again") {
		t.Fatalf("the blank page note must stop the reload loop: %q", note)
	}
}
