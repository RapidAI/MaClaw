package guiapp

import (
	"strings"
	"testing"
)

func TestBugReportCaptureFailureMessageGuidesWhenPermissionMissing(t *testing.T) {
	msg := bugReportCaptureFailureMessage(false, "exit status 1 (could not create image from window)")
	if !strings.Contains(msg, "could not create image from window") {
		t.Fatalf("helper detail lost: %s", msg)
	}
	if !strings.Contains(msg, "System Settings > Privacy & Security > Screen Recording") {
		t.Fatalf("guidance path missing: %s", msg)
	}
	if strings.Contains(msg, "MaClaw") {
		t.Fatalf("brand name leaked into the message: %s", msg)
	}
}

func TestBugReportCaptureFailureMessageKeepsDetailWhenGranted(t *testing.T) {
	msg := bugReportCaptureFailureMessage(true, "timed out")
	if msg != "main window screenshot failed: timed out" {
		t.Fatalf("granted branch = %q", msg)
	}
}
