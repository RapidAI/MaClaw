package desktop

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// Desktop control operations run by desktop_supervisor.py ctl inside the
// container: clipboard, window management, screen info, waiting, the
// person-viewer status, and the accessibility (AT-SPI) element tree.
const (
	CtlClipboardGet = "clipboard_get"
	CtlClipboardSet = "clipboard_set"
	CtlWindows      = "windows"
	CtlWindow       = "window"
	CtlScreen       = "screen"
	CtlWait         = "wait"
	CtlStatus       = "status"
	CtlA11yProbe    = "a11y_probe"
	CtlA11yAct      = "a11y_act"
	// CtlComputerStep runs one semantic desktop step on the GUI host screen.
	CtlComputerStep = "computer_step"

	// CtlAuthRequired is a bot asking the person on the other side of the
	// screen for an authorization it cannot give itself: an administrator
	// password prompt on macOS, a UAC prompt on Windows. The desktop shows
	// the request, the person answers it in their own session, and the bot
	// continues. The secret never passes through the bot, and the desktop
	// never types it.
	CtlAuthRequired = "auth_required"
)

// CtlOps lists every operation; CtlReadOnlyOps the ones that change nothing.
var (
	CtlOps         = []string{CtlClipboardGet, CtlClipboardSet, CtlWindows, CtlWindow, CtlScreen, CtlWait, CtlStatus, CtlA11yProbe, CtlA11yAct, CtlComputerStep, CtlAuthRequired}
	CtlReadOnlyOps = []string{CtlClipboardGet, CtlWindows, CtlScreen, CtlWait, CtlStatus, CtlA11yProbe}
)

// CtlRequestMax bounds one encoded request. It travels as one argv string,
// which Linux caps at 128 KiB.
const CtlRequestMax = 96 << 10

// CtlTimeoutSeconds is the longest wait a ctl request may ask for.
const CtlTimeoutSeconds = 60

// ValidCtlOp reports whether op is a known control operation.
// Bot display control ops. They act on one isolated bot display; the
// Docker service fills in that display's key, a client never names it.
const (
	CtlBotState      = "bot_state"
	CtlTakeoverBegin = "takeover_begin"
	CtlTakeoverEnd   = "takeover_end"
	// CtlViewHold / CtlViewRelease are sent by the Hub while the owner has
	// the Bot desktop view open (MACLAW_DEMO_SKILL human-takeover pause).
	// desktopd answers them itself; bot_state then reports viewer=true.
	CtlViewHold    = "view_hold"
	CtlViewRelease = "view_release"

	// Demonstrate-and-narrate recording (MACLAW_DEMO_SKILL), Hub only.
	// desktopd keeps the session (screenshots, focus, narration) and asks
	// the supervisor for the person's input via CtlDemoInputBegin/End.
	CtlDemoBegin      = "demo_begin"
	CtlDemoNarrate    = "demo_narrate"
	CtlDemoEnd        = "demo_end"
	CtlDemoInputBegin = "demo_input_begin"
	CtlDemoInputEnd   = "demo_input_end"
	CtlDemoShot       = "demo_shot"

	// CtlQRScan is an Android tablet/phone scan request. desktopd answers it
	// itself: the frame goes to the redroid virtual camera, or the bot screen
	// comes back for another device to scan. It never reaches the Linux
	// supervisor.
	CtlQRScan = "qr_scan"

	// CtlAndroidInput is one human touch on a phone or tablet bot's screen,
	// injected over adb (tap, swipe, text, keyevent). desktopd answers it
	// itself for a redroid container; it never reaches the Linux supervisor.
	// The bot's own tablet sends it through the desktop tool (MaClawSrv ->
	// Hub -> desktopd), and the human viewer sends it too. The desktop MCP
	// server does not: that path always drives the owner's shared Linux
	// desktop, which has no device to touch.
	CtlAndroidInput = "android_input"

	// CtlAndroidApp installs, launches, stops, or lists Android packages on
	// a phone or tablet bot's own redroid container over adb. desktopd
	// answers it directly; it never reaches the Linux supervisor.
	CtlAndroidApp = "android_app"
)

// IsCtlHubOnlyOp reports whether op may not be sent through the desktop MCP
// server: the view hold ops, the demo recording ops, and the device ops that
// only make sense on one specific Android device. The MCP path always drives
// the owner's shared Linux desktop, so a device op there has no target.
func IsCtlHubOnlyOp(op string) bool {
	switch op {
	case CtlViewHold, CtlViewRelease, CtlDemoBegin, CtlDemoNarrate, CtlDemoEnd, CtlDemoInputBegin, CtlDemoInputEnd, CtlDemoShot, CtlQRScan, CtlAndroidInput, CtlAndroidApp:
		return true
	}
	return false
}

// IsCtlViewOp reports whether op is a Hub-only view hold op. A bot's own
// desktop tool must not send it.
func IsCtlViewOp(op string) bool { return op == CtlViewHold || op == CtlViewRelease }

// CtlOpNeedsLiveScreen reports whether the op acts on the screen itself.
// The takeover and the view hold live on the bot's key, not on its picture:
// a bot whose screen idle-stopped must still be able to end its takeover and
// to release the view hold. The person hands the desktop back long after the
// screen went to sleep, and a marker that cannot be reached keeps the bot
// yielding 「用户正在接管」 until the takeover ceiling (2026-12-05).
// bot_state stays on the strict side on purpose: it touches the bot's
// activity stamp, and a stamp refreshed every few seconds would keep a
// stopped bot from ever being reclaimed for a free display number.
func CtlOpNeedsLiveScreen(op string) bool {
	switch strings.TrimSpace(op) {
	case CtlTakeoverEnd, CtlViewHold, CtlViewRelease:
		return false
	}
	return true
}

// CtlBotOps are accepted only for a bot desktop (desktop_mode=isolated).
var CtlBotOps = []string{CtlBotState, CtlTakeoverBegin, CtlTakeoverEnd, CtlViewHold, CtlViewRelease, CtlDemoBegin, CtlDemoNarrate, CtlDemoEnd, CtlDemoInputBegin, CtlDemoInputEnd, CtlDemoShot, CtlQRScan, CtlAndroidInput, CtlAndroidApp}

// IsCtlBotOp reports whether op is one of CtlBotOps.
func IsCtlBotOp(op string) bool {
	for _, known := range CtlBotOps {
		if op == known {
			return true
		}
	}
	return false
}

func ValidCtlOp(op string) bool {
	if IsCtlBotOp(op) {
		return true
	}
	for _, known := range CtlOps {
		if op == known {
			return true
		}
	}
	return false
}

// CtlReadOnly reports whether op only reads the desktop.
func CtlReadOnly(op string) bool {
	for _, known := range CtlReadOnlyOps {
		if op == known {
			return true
		}
	}
	return false
}

// CtlArgs builds the docker exec tail (after the container name) that runs
// one control request. The supervisor prints one JSON object; the command
// always exits 0 so the caller gets that object, ok or not.
func CtlArgs(request map[string]any) ([]string, error) {
	op, _ := request["op"].(string)
	op = strings.TrimSpace(op)
	if !ValidCtlOp(op) {
		return nil, fmt.Errorf("%w: desktop control op must be one of %s", ErrInvalid, strings.Join(CtlOps, ", "))
	}
	request["op"] = op
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("%w: desktop control request is not JSON", ErrInvalid)
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	if len(encoded) > CtlRequestMax {
		return nil, fmt.Errorf("%w: desktop control request is larger than %d bytes", ErrInvalid, CtlRequestMax)
	}
	return []string{"sh", "-c", `python3 /desktop_supervisor.py ctl "$1" 2>/dev/null; exit 0`, "maclaw-ctl", encoded}, nil
}

// DecodeCtl reads the supervisor's JSON answer. An empty or non-JSON answer
// means the container's supervisor predates ctl.
func DecodeCtl(out string) (map[string]any, error) {
	text := strings.TrimSpace(out)
	if i := strings.LastIndex(text, "\n{"); i >= 0 {
		text = text[i+1:]
	}
	var result map[string]any
	if text == "" || json.Unmarshal([]byte(text), &result) != nil {
		return nil, fmt.Errorf("desktop control is not available in this desktop; open it again to update the supervisor")
	}
	return result, nil
}
