package agentservice

import "testing"

// The loop asks the host before it keeps a turn open. The host's account
// of why the desktop step stopped has to reach the loop under the run the
// turn belongs to, and nothing else may answer for it.
func TestCoreAgentCallbacksDesktopStopCause(t *testing.T) {
	original := DesktopStopCause
	defer func() { DesktopStopCause = original }()

	DesktopStopCause = func(runID string) (string, bool) {
		if runID != "run-cause" {
			return "", false
		}
		return "person_busy", true
	}

	cb := &coreAgentCallbacks{runID: "run-cause"}
	code, ok := cb.DesktopStopCause()
	if !ok || code != "person_busy" {
		t.Fatalf("cause: got %q ok=%v", code, ok)
	}

	other := &coreAgentCallbacks{runID: "run-other"}
	if code, ok := other.DesktopStopCause(); ok {
		t.Fatalf("another run borrowed the cause: %q", code)
	}

	// A turn without a run cannot name a cause.
	if _, ok := (&coreAgentCallbacks{}).DesktopStopCause(); ok {
		t.Fatal("a runless turn stopped on a cause")
	}

	// A host that tracks no cause leaves the wording in charge.
	DesktopStopCause = nil
	if _, ok := cb.DesktopStopCause(); ok {
		t.Fatal("a host without causes stopped the turn")
	}
}
