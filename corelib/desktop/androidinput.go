package desktop

import (
	"sort"
	"strings"
)

// The touches a phone or tablet bot can perform on its own screen. desktopd
// injects them over adb; MaClawSrv's desktop tool offers them to the model
// as one action whose inner name is one of these.
const (
	AndroidInputTap   = "tap"
	AndroidInputSwipe = "swipe"
	AndroidInputText  = "text"
	AndroidInputKey   = "key"
)

// AndroidInputActions lists the inner action names.
var AndroidInputActions = []string{AndroidInputTap, AndroidInputSwipe, AndroidInputText, AndroidInputKey}

// AndroidKeyEventCodes maps the key names a model writes to the Android
// keyevent codes `adb shell input keyevent` takes. The names are the ones
// the key legends and the docs use, so the model does not have to remember
// numbers. A name that is not here is refused; the model can still send the
// raw code.
var AndroidKeyEventCodes = map[string]int{
	"home":        3,
	"back":        4,
	"call":        5,
	"endcall":     6,
	"up":          19,
	"down":        20,
	"left":        21,
	"right":       22,
	"center":      23,
	"volume_up":   24,
	"volume_down": 25,
	"power":       26,
	"camera":      27,
	"tab":         61,
	"space":       62,
	"enter":       66,
	"del":         67,
	"backspace":   67,
	"menu":        82,
	"search":      84,
	"escape":      111,
	"forward_del": 112,
	"app_switch":  187,
	"sleep":       223,
	"wakeup":      224,
}

// AndroidKeyEventCode resolves one key name to its keyevent code. The
// second answer is false for a name that is not known.
func AndroidKeyEventCode(name string) (int, bool) {
	code, ok := AndroidKeyEventCodes[strings.ToLower(strings.TrimSpace(name))]
	return code, ok
}

// AndroidKeyNames lists every key name a model may write, sorted. The
// desktop tool names them in its schema, so the published list is the
// table itself: a name added here cannot stay invisible to the model.
func AndroidKeyNames() []string {
	names := make([]string, 0, len(AndroidKeyEventCodes))
	for name := range AndroidKeyEventCodes {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
