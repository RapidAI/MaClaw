package guiapp

import (
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/accessibility"
	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

// cuWindowsDescription is shown to the model in the tool catalog.
//
// Guessing a window title is how an agent clicks the wrong window. The
// list gives every candidate a stable id, so the next action can name the
// window instead of hoping a substring matches.
const cuWindowsDescription = "List the desktop windows that can be targeted, each with a stable id. " +
	"Pass id=... to computer_focus to raise exactly that window, or quote its title in computer_focus window=... . " +
	"The foreground window is marked with *. Titles are what the agent should use for computer_observe window=... ."

// cuWindowsMaxListed bounds how many windows one call prints.
const cuWindowsMaxListed = 30

// cuHandleWindows serves computer_windows.
func cuHandleWindows(args map[string]interface{}) string {
	if msg := cuGuardDisabled("computer_windows"); msg != "" {
		return msg
	}
	filter := strings.ToLower(strings.TrimSpace(guiStrArg(args, "window", "")))
	if filter == "" {
		filter = strings.ToLower(strings.TrimSpace(guiStrArg(args, "title", "")))
	}
	wins := accessibility.ListWindows()
	if len(wins) == 0 {
		return "computer_windows: this platform could not name any window. Use computer_observe and act on what it shows."
	}
	sess := cuSession()
	var b strings.Builder
	shown := 0
	for _, w := range wins {
		if filter != "" && !strings.Contains(strings.ToLower(w.Title), filter) {
			continue
		}
		// An OS security surface is never automated, so it is not worth
		// listing: the model would only try to drive it.
		if computeruse.TitleBlocked(w.Title) {
			continue
		}
		if shown >= cuWindowsMaxListed {
			break
		}
		shown++
		marker := " "
		if w.Foreground {
			marker = "*"
		}
		fmt.Fprintf(&b, "%s id=%d pid=%d %q", marker, w.ID, w.PID, w.Title)
		if w.Bounds.Width > 0 && w.Bounds.Height > 0 {
			fmt.Fprintf(&b, " [%d,%d %dx%d]", w.Bounds.X, w.Bounds.Y, w.Bounds.Width, w.Bounds.Height)
		}
		if keys := computeruse.AppKeysFromTitle(w.Title); len(keys) > 0 {
			fmt.Fprintf(&b, " app=%s (%s)", strings.Join(keys, "/"), cuWindowConsentState(sess, w.Title, keys))
		}
		b.WriteByte('\n')
	}
	if shown == 0 {
		if filter == "" {
			return "computer_windows: no targetable window is open."
		}
		return fmt.Sprintf("computer_windows: no window matches %q.", filter)
	}
	head := fmt.Sprintf("computer_windows: %d window(s)", shown)
	if filter != "" {
		head += fmt.Sprintf(" matching %q", filter)
	}
	return head + "\n" + b.String()
}

// cuWindowConsentState reports whether the agent may act inside a window.
//
// The target-app allowlist and the per-app consent list are two gates and
// both have to pass. An empty allowlist is the absence of that gate, not an
// approval: with consent required, an unapproved app must still read
// "needs approval".
func cuWindowConsentState(sess *computeruse.Session, title string, keys []string) string {
	if sess == nil || sess.Policy() == nil {
		return "consent unknown"
	}
	policy := sess.Policy()
	hasAllowlist := len(policy.TargetApps) > 0
	if hasAllowlist && !policy.TitleAllowed(title) {
		return "outside target apps"
	}
	approved := false
	for _, key := range keys {
		if policy.AppApproved(key) {
			approved = true
			break
		}
	}
	if policy.RequireAppApproval && !approved {
		return "needs approval"
	}
	if approved {
		return "approved"
	}
	if hasAllowlist {
		return "allowed by target apps"
	}
	return "not restricted"
}

// cuWindowTitleByID finds the title of a window id from computer_windows.
func cuWindowTitleByID(id uint64) string {
	if id == 0 {
		return ""
	}
	for _, w := range accessibility.ListWindows() {
		if w.ID == id {
			return w.Title
		}
	}
	return ""
}
