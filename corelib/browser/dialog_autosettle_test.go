package browser

import (
	"fmt"
	"strings"
	"testing"
)

// The drive attribution trusts explicit navigation commands only: input
// events never count, because editing means constant clicking and typing
// and a coincidental redirect must never auto-accept the beforeunload that
// protects the content.
func TestDriveCommandAttribution(t *testing.T) {
	for method, want := range map[string]bool{
		"Page.navigate":            true,
		"Page.reload":              true,
		"Input.insertText":         false,
		"Runtime.evaluate":         false,
		"Page.captureScreenshot":   false,
		"Input.dispatchMouseEvent": false,
	} {
		if got := driveCommand(method, nil); got != want {
			t.Fatalf("%s -> %v, want %v", method, got, want)
		}
	}
	// Input is never driving evidence, however much it looks like intent:
	// editing means constant clicking and typing, and counting either would
	// auto-accept a coincidental redirect's beforeunload and lose the
	// content. The grace-then-cancel fallback plus the surfaced dialog lets
	// the model accept deliberately when leaving is really wanted.
	if driveCommand("Input.dispatchMouseEvent", map[string]interface{}{"type": "mousePressed"}) {
		t.Fatal("a mouse press is not driving")
	}
	if driveCommand("Input.dispatchKeyEvent", map[string]interface{}{"type": "keyDown", "key": "Enter"}) {
		t.Fatal("Enter is not driving")
	}
}

func TestConfirmAndPromptAreNeverAutoSettled(t *testing.T) {
	s := &BrowserAgentSession{}
	for _, typ := range []string{"confirm", "prompt"} {
		// No session attached: the function must return without touching
		// anything rather than guessing at the site's question.
		s.autoSettleDialog(typ, "really delete?")
	}
}

func TestDialogSurfaceInActionResult(t *testing.T) {
	sess := &Session{}
	sess.noteDialog("really delete this post?", "confirm", "https://example.com/edit")
	s := &BrowserAgentSession{session: sess}
	res := s.completeAction("click", "clicked", "", nil, nil, false)
	if res == nil || res.Display == "" {
		t.Fatal("no result")
	}
	if !dialogHasAll(res.Display, []string{"page_dialog:", "confirm", "really delete this post?", "action=dialog"}) {
		t.Fatalf("dialog not surfaced: %q", res.Display)
	}
	d, ok := res.Data["page_dialog"].(map[string]interface{})
	if !ok || d["type"] != "confirm" {
		t.Fatalf("data missing page_dialog: %+v", res.Data)
	}
	// Once answered, nothing is surfaced.
	sess.clearDialog()
	res = s.completeAction("click", "clicked", "", nil, nil, false)
	if dialogHasAll(res.Display, []string{"page_dialog:"}) {
		t.Fatalf("answered dialog still surfaced: %q", res.Display)
	}
}

func dialogHasAll(s string, parts []string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}

func TestFrozenActionFailureSurfacesTheDialog(t *testing.T) {
	sess := &Session{}
	sess.noteDialog("really delete this post?", "confirm", "https://example.com/edit")
	s := &BrowserAgentSession{session: sess}
	out := marshalActionResult(s, nil, fmt.Errorf("command timed out"), ExpectSpec{})
	if !dialogHasAll(out, []string{"page_dialog:", "confirm", "action=dialog"}) {
		t.Fatalf("frozen failure does not name the dialog: %q", out)
	}
	sess.clearDialog()
	out = marshalActionResult(s, nil, fmt.Errorf("command timed out"), ExpectSpec{})
	if strings.Contains(out, "page_dialog:") {
		t.Fatalf("answered dialog still surfaced on failure: %q", out)
	}
}
