package guiapp

import (
	"log"
	"os"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
)

// M1: UIPI integrity precheck on the skydive commit path only. A
// higher-integrity target would silently drop synthetic input, so the
// commit refuses with a closed reason instead of reporting success.
// The general computer_use tools keep their post-hoc
// ERROR_ACCESS_DENIED behaviour.

// skydiveUIPIPrecheck is the integrity probe seam. Tests replace it.
var skydiveUIPIPrecheck = guiautomation.CheckUIPIAllowed

func skydiveUIPIPrecheckEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_UIPI_PRECHECK")), "off")
}

// skydiveUIPIToolGated lists the verbs that inject input and so need an
// integrity check. focus activates a window through accessibility and
// never injects; none/done/escalate dispatch nothing.
func skydiveUIPIToolGated(tool string) bool {
	switch tool {
	case "computer_click", "computer_scroll", "computer_type", "computer_key",
		"computer_drag", "computer_select", "computer_scroll_into_view":
		return true
	}
	return false
}

// skydiveUIPICheckPoint resolves the physical point a call will inject
// at, mirroring each handler's own resolution order (ref first, then pixel
// mapping, with the handler's pixel-click policy gates). Without a point
// the caller falls back to checking the foreground window.
func skydiveUIPICheckPoint(call skydiveToolCall) (int, int, bool) {
	sess := skydiveActiveSession()
	if sess == nil {
		return 0, 0, false
	}
	switch call.Tool {
	case "computer_click":
		if ref := guiStrArg(call.Args, "ref", ""); ref != "" {
			return skydiveUIPIRefPoint(sess, ref)
		}
		return skydiveUIPIPixelPoint(sess, call.Args, "x", "y")
	case "computer_drag":
		// The injection starts at the from end (cuResolveDragPoint).
		if ref := guiStrArg(call.Args, "from_ref", ""); ref != "" {
			return skydiveUIPIRefPoint(sess, ref)
		}
		if !sess.AllowPixelClick() {
			return 0, 0, false
		}
		if px, py, ok := skydiveUIPIPixelPoint(sess, call.Args, "from_x", "from_y"); ok {
			return px, py, true
		}
		return skydiveUIPIPixelPoint(sess, call.Args, "x1", "y1")
	case "computer_scroll":
		if ref := guiStrArg(call.Args, "ref", ""); ref != "" {
			return skydiveUIPIRefPoint(sess, ref)
		}
		if sess.AllowPixelClick() {
			return skydiveUIPIPixelPoint(sess, call.Args, "x", "y")
		}
		// Handler fallback: the center of the last observe, capture-mapped
		// only.
		if last := sess.LastObserve(); last != nil && last.Meta.Width > 0 {
			x, y := last.Meta.Width/2, last.Meta.Height/2
			x, y = sess.MapCaptureClick(x, y)
			return x, y, true
		}
		return 0, 0, false
	case "computer_select", "computer_scroll_into_view":
		// Ref-only handlers; an unresolvable ref falls back.
		if ref := guiStrArg(call.Args, "ref", ""); ref != "" {
			return skydiveUIPIRefPoint(sess, ref)
		}
		return 0, 0, false
	}
	return 0, 0, false
}

func skydiveUIPIRefPoint(sess *computeruse.Session, ref string) (int, int, bool) {
	x, y, _, err := sess.ResolveClickRef(ref)
	if err != nil {
		return 0, 0, false
	}
	return x, y, true
}

func skydiveUIPIPixelPoint(sess *computeruse.Session, args map[string]interface{}, xKey, yKey string) (int, int, bool) {
	if !cuHasArg(args, xKey) || !cuHasArg(args, yKey) {
		return 0, 0, false
	}
	x := guiIntArg(args, xKey, 0)
	y := guiIntArg(args, yKey, 0)
	x, y = sess.MapVisionClick(x, y)
	x, y = sess.MapCaptureClick(x, y)
	return x, y, true
}

// skydiveUIPICheck runs the integrity probe for one call. The probe's
// human-readable reason is for the operator only (toast); the diagnostic
// ring stays closed-vocabulary and records skydiveReasonUIPIBlocked
// instead.
func skydiveUIPICheck(call skydiveToolCall) (bool, string) {
	if !skydiveUIPIPrecheckEnabled() || !skydiveUIPIToolGated(call.Tool) {
		return true, ""
	}
	px, py, hasPoint := skydiveUIPICheckPoint(call)
	allowed, human := skydiveUIPIPrecheck(px, py, hasPoint)
	if !allowed {
		log.Printf("[skydive] uipi blocked tool=%s has_pt=%t pt=(%d,%d) reason=%q", call.Tool, hasPoint, px, py, human)
	}
	return allowed, human
}

// skydiveUIPINotifyBlocked surfaces a readable refusal to the operator.
// The diagnostic ring never carries the probe's human-readable text; this
// toast is the only place it appears.
func skydiveUIPINotifyBlocked(human string) {
	a := skydiveCurrentApp()
	if a == nil {
		return
	}
	msg := "目标窗口以更高权限运行，Skydive 无法注入输入；请手动接管，或以管理员身份重启该程序。"
	if h := strings.TrimSpace(human); h != "" {
		msg = h + " —— 请手动接管，或以管理员身份重启该程序。"
	}
	a.ShowToast(msg, "warning")
}
