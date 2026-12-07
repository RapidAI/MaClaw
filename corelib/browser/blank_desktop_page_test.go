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

// A page that asks the person to sign in has to say so: the desktop's
// login wall is a hand-off, and the model keeps reloading the page when it
// only sees a flag it was never told what to do about.
func TestObserveDisplayAsksForTakeoverOnLoginWall(t *testing.T) {
	display := formatObserveDisplay(BrowserSnapshot{URL: "https://www.jd.com/", Title: "京东", Probe: true, PageFlags: BrowserPageFlags{LoginWall: true}})
	if !strings.Contains(display, "page flags: login_wall") {
		t.Fatalf("the login wall flag must stay in the display: %q", display)
	}
	if !strings.Contains(display, "request_takeover") {
		t.Fatalf("a login wall must tell the model to hand the window over: %q", display)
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
