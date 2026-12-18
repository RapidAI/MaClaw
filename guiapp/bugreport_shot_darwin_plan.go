package guiapp

import "fmt"

// bugReportCaptureFailureMessage builds the error shown when the macOS
// capture ladder (in-process CGWindowListCreateImage, then the
// screencapture helper) came up empty. Without the Screen Recording grant
// the message points at System Settings — the one-time prompt the capture
// already fired walks the user there; with the grant, the helper's own
// detail is the whole story. detail is the screencapture failure text
// (or "timed out"). Untagged on purpose: the guiapp test jobs run on
// Windows and Linux, where the darwin cgo file never compiles.
func bugReportCaptureFailureMessage(hasPermission bool, detail string) string {
	if !hasPermission {
		return fmt.Sprintf("main window screenshot failed (%s): macOS Screen Recording permission is missing; grant this app Screen Recording in System Settings > Privacy & Security > Screen Recording, then open the report again", detail)
	}
	return fmt.Sprintf("main window screenshot failed: %s", detail)
}
