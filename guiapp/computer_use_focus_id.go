package guiapp

import (
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/accessibility"
	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

// cuFocusWindowByID raises one window named by id.
//
// The id comes from computer_windows, so the target is the window the
// agent looked at, not a title substring that may match a different one.
// The same policy gate as a title focus applies: a security surface is
// never brought forward.
func cuFocusWindowByID(sess *computeruse.Session, id uint64) string {
	title := cuWindowTitleByID(id)
	if title == "" {
		return fmt.Sprintf("computer_focus: no window with id %d is open. Call computer_windows for the current list.", id)
	}
	detail := fmt.Sprintf("id=%d window=%q", id, title)
	if err := sess.CheckClickPolicy(0, 0, title); err != nil {
		sess.RecordAction("focus", detail, false, err.Error(), false)
		emitComputerUseActionUI("focus", detail, false, err.Error())
		return fmt.Sprintf("computer_focus blocked: %v", err)
	}
	if err := sess.BeginAction("focus", detail); err != nil {
		emitComputerUseActionUI("focus", detail, false, err.Error())
		return fmt.Sprintf("computer_focus: %v", err)
	}
	if err := accessibility.ActivateWindow(id); err != nil {
		sess.RecordAction("focus", detail, false, err.Error(), false)
		emitComputerUseActionUI("focus", detail, false, err.Error())
		return fmt.Sprintf("computer_focus failed: %v", err)
	}
	sess.RecordAction("focus", detail, true, "", true)
	markComputerUseSessionActive()
	computerUseExplicitFocusTitle = strings.TrimSpace(title)
	noteComputerUseNamedWindow(title)
	emitComputerUseActionUI("focus", detail, true, "")
	computerUseTraceFocus()
	cuPostActionSettle()
	return cuFinishAction(fmt.Sprintf("focused window %d (%q)", id, title), title)
}
