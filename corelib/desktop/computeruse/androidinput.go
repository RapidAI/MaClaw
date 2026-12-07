package computeruse

import (
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// androidInputRequest builds the control request for one touch on a phone
// or tablet bot's own screen. The inner action names the touch; the
// coordinates are the pixels of the last screenshot, so they are scaled to
// screen pixels the same way a click is.
//
// The request never leaves the bot's own device: desktopd answers it only
// for the redroid container of that bot, and the Linux supervisor never
// sees it.
func androidInputRequest(args map[string]any, frame desktop.Shot) (map[string]any, error) {
	action := androidInputAction(args)
	if action == "" {
		return nil, fmt.Errorf("android_input needs input=tap, swipe, text or key")
	}
	req := map[string]any{"op": desktop.CtlAndroidInput, "action": action}
	switch action {
	case desktop.AndroidInputTap:
		x, ok := Number(args["x"])
		if !ok {
			return nil, fmt.Errorf("android_input tap needs x and y in screenshot pixels")
		}
		y, ok := Number(args["y"])
		if !ok {
			return nil, fmt.Errorf("android_input tap needs x and y in screenshot pixels")
		}
		sx, sy := frame.ToScreen(x, y)
		req["x"], req["y"] = sx, sy
	case desktop.AndroidInputSwipe:
		x1, ok1 := Number(args["x1"])
		y1, ok2 := Number(args["y1"])
		x2, ok3 := Number(args["x2"])
		y2, ok4 := Number(args["y2"])
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return nil, fmt.Errorf("android_input swipe needs x1 y1 x2 y2 in screenshot pixels")
		}
		sx1, sy1 := frame.ToScreen(x1, y1)
		sx2, sy2 := frame.ToScreen(x2, y2)
		req["x1"], req["y1"], req["x2"], req["y2"] = sx1, sy1, sx2, sy2
		if d, ok := Number(args["duration_ms"]); ok && d >= 0 {
			req["duration_ms"] = int(d)
		}
	case desktop.AndroidInputText:
		text, _ := args["text"].(string)
		if strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("android_input text needs text")
		}
		req["text"] = text
	case desktop.AndroidInputKey:
		code, ok := androidInputKeyCode(args)
		if !ok {
			return nil, fmt.Errorf("android_input key needs key=back|home|enter|... or code=<keyevent number>")
		}
		req["code"] = code
	default:
		return nil, fmt.Errorf("android_input needs input=tap, swipe, text or key")
	}
	return req, nil
}

// androidInputAction reads the inner action name. The model writes it in
// input=; op= and do= are accepted because those are the names the other
// desktop actions use. action= is read too, but only when it names a
// touch: the outer action of this call is android_input itself.
func androidInputAction(args map[string]any) string {
	for _, key := range []string{"input", "op", "do", "kind"} {
		if name := strings.ToLower(strings.TrimSpace(StringArg(args, key))); name != "" {
			return name
		}
	}
	if name := strings.ToLower(strings.TrimSpace(StringArg(args, "action"))); name != "" && name != desktop.CtlAndroidInput {
		return name
	}
	return ""
}

// androidInputKeyCode resolves the key: a raw keyevent code, or a key name
// the model writes. The name wins over a number that is also given, because
// the name is what the model is sure of.
func androidInputKeyCode(args map[string]any) (int, bool) {
	if name := StringArg(args, "key"); strings.TrimSpace(name) != "" {
		if code, ok := desktop.AndroidKeyEventCode(name); ok {
			return code, true
		}
		return 0, false
	}
	if code, ok := Number(args["code"]); ok && code >= 0 {
		return int(code), true
	}
	return 0, false
}
