package guiapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
)

func (s *desktopEnvService) ctlComputerStep(w http.ResponseWriter, r *http.Request, in desktopEnvCtlRequest, request map[string]any) {
	if !s.desktopEnvCtlHolder(in, r) {
		desktopEnvCtlFail(w, desktopEnvCtlNotHeld)
		return
	}
	if s.desktopEnvCtlSimulator(r) {
		desktopEnvCtlFail(w, "the iOS Simulator is not this computer's screen")
		return
	}
	if display := strings.TrimSpace(in.Display); display != "" && display != ":gui" {
		desktopEnvCtlFail(w, "this computer's screen is display :gui")
		return
	}
	if msg := s.desktopEnvInputOccupantBlocksBot(in, r); msg != "" {
		desktopEnvCtlFail(w, msg)
		return
	}
	input := s.input
	if input == nil {
		desktopEnvCtlFail(w, "input simulation is not available on this computer")
		return
	}
	kind := strings.ToLower(strings.TrimSpace(desktopEnvCtlText(request, "kind")))
	if kind == "cursor_position" {
		x, y, err := desktopEnvCursorPos()
		if err != nil {
			desktopEnvCtlFail(w, err.Error())
			return
		}
		writeDesktopJSON(w, map[string]any{"ok": true, "x": x, "y": y})
		return
	}
	if err := runComputerStep(input, request, kind); err != nil {
		desktopEnvCtlFail(w, err.Error())
		return
	}
	writeDesktopJSON(w, map[string]any{"ok": true})
}

func runComputerStep(input guiautomation.InputSimulator, request map[string]any, kind string) error {
	return skydiveBeforeDesktopInject(func() error {
		return runComputerStepUnlocked(input, request, kind)
	})
}

func runComputerStepUnlocked(input guiautomation.InputSimulator, request map[string]any, kind string) error {
	switch kind {
	case "click":
		if len(modifierStrings(request)) > 0 {
			return fmt.Errorf("click with modifiers is not available on this computer")
		}
		button := int(desktopEnvCtlNumberOr(request, "button", 1))
		clicks := int(desktopEnvCtlNumberOr(request, "clicks", 1))
		x, y, hasXY, err := desktopEnvStepXY(request)
		if err != nil {
			return err
		}
		if button != 1 && button != 3 {
			return fmt.Errorf("click button %d is not available on this computer", button)
		}
		if button == 1 && clicks != 1 && clicks != 2 {
			return fmt.Errorf("click count %d is not available on this computer", clicks)
		}
		if button == 3 && clicks != 1 {
			return fmt.Errorf("right click count %d is not available on this computer", clicks)
		}
		if !hasXY {
			return clickAtCursor(input, button, clicks)
		}
		return clickAt(input, x, y, button, clicks)
	case "type":
		if desktopEnvFocusedPassword() {
			return fmt.Errorf("that control is a password field")
		}
		text, _ := request["text"].(string)
		return desktopEnvTypeText(input, text)
	case "key":
		keys := stringSliceField(request, "keys")
		if len(keys) == 0 {
			return fmt.Errorf("key step requires keys")
		}
		repeat := int(desktopEnvCtlNumberOr(request, "repeat", 1))
		if repeat < 1 {
			repeat = 1
		}
		for r := 0; r < repeat; r++ {
			for _, chord := range keys {
				parts, err := desktopEnvKeyParts(chord)
				if err != nil {
					return err
				}
				if err := input.KeyCombo(parts...); err != nil {
					return err
				}
			}
		}
		return nil
	case "scroll":
		if len(modifierStrings(request)) > 0 {
			return fmt.Errorf("scroll with modifiers is not available on this computer")
		}
		dir := strings.ToLower(desktopEnvCtlText(request, "direction"))
		if dir == "" {
			dir = "down"
		}
		amount := int(desktopEnvCtlNumberOr(request, "amount", 3))
		x, y, hasXY, err := desktopEnvStepXY(request)
		if err != nil {
			return err
		}
		dx, dy, ok := scrollDeltas(dir, amount)
		if !ok {
			return fmt.Errorf("scroll direction must be up, down, left, or right")
		}
		if !hasXY {
			return scrollAtCursor(input, dx, dy)
		}
		return input.Scroll(x, y, dx, dy)
	case "drag":
		path, err := desktopEnvStepPath(request)
		if err != nil {
			return err
		}
		return dragAlongPath(input, path)
	case "move":
		x, y, hasXY, err := desktopEnvStepXY(request)
		if err != nil {
			return err
		}
		if !hasXY {
			return fmt.Errorf("move requires coordinates")
		}
		return input.Move(x, y)
	case "focus":
		name := desktopEnvCtlText(request, "name")
		if name == "" {
			return fmt.Errorf("focus requires a window name")
		}
		return focusHostWindowByName(name)
	case "mouse_down", "mouse_up", "hold_key":
		return fmt.Errorf("step %s is not available on this computer", kind)
	default:
		return fmt.Errorf("step %s is not available on this computer", kind)
	}
}

// desktopEnvClipboardHoldsNonText is the file-or-image clipboard check.
// Tests replace it so a copied picture on this machine does not change them.
var desktopEnvClipboardHoldsNonText = desktopEnvClipboardHoldsNonTextOS

// desktopEnvTerminalPasteSettle is how long the new clipboard text stays
// in place after Ctrl+Shift+V. The terminal reads it when it handles the
// paste, so restoring immediately puts the previous text in the window.
var desktopEnvTerminalPasteSettle = 60 * time.Millisecond

// desktopEnvTypeText types text into the focused control. A terminal does
// not take the Ctrl+V that Type uses for non-ASCII text, so that path
// pastes with Ctrl+Shift+V and then puts the previous clipboard back.
// A file or image clipboard is left alone and the characters go in as
// keystrokes instead.
func desktopEnvTypeText(input guiautomation.InputSimulator, text string) error {
	if text == "" {
		return nil
	}
	if !desktopEnvNeedsTerminalPaste(text) {
		return input.Type(text)
	}
	// The Windows simulator pastes in-process. A test double has no
	// clipboard of its own, so it keeps the seam below.
	err := guiautomation.PasteChord(input, text, "ctrl", "shift", "v")
	if err == nil {
		return nil
	}
	if !errors.Is(err, guiautomation.ErrPasteChordUnavailable) {
		if errors.Is(err, guiautomation.ErrClipboardUnchanged) || strings.Contains(err.Error(), "clipboard busy") {
			return input.Type(text)
		}
		return err
	}
	if desktopEnvClipboardHoldsNonText() {
		return input.Type(text)
	}
	prev, readErr := desktopEnvClipboardRead(nil)
	if err := desktopEnvClipboardWrite(nil, text); err != nil {
		return err
	}
	err = input.KeyCombo("ctrl", "shift", "v")
	time.Sleep(desktopEnvTerminalPasteSettle)
	if readErr == nil {
		_ = desktopEnvClipboardWrite(nil, prev)
	}
	return err
}

func desktopEnvNeedsTerminalPaste(text string) bool {
	nonASCII := false
	for _, r := range text {
		if r > 127 {
			nonASCII = true
			break
		}
	}
	if !nonASCII {
		return false
	}
	for _, win := range desktopEnvHostWindows() {
		if win.Active && computeruse.WindowIsTerminal(win.Class) {
			return true
		}
	}
	return false
}

func desktopEnvCtlNumberOr(request map[string]any, key string, def float64) float64 {
	if n, ok := desktopEnvCtlNumber(request, key); ok {
		return n
	}
	return def
}

func desktopEnvStepXY(request map[string]any) (int, int, bool, error) {
	xv, xok := request["x"]
	yv, yok := request["y"]
	if xok != yok {
		return 0, 0, false, fmt.Errorf("coordinates must be numbers")
	}
	if !xok {
		return 0, 0, false, nil
	}
	x, okX := numberField(xv)
	y, okY := numberField(yv)
	if !okX || !okY {
		return 0, 0, false, fmt.Errorf("coordinates must be numbers")
	}
	return int(math.Round(x)), int(math.Round(y)), true, nil
}

func numberField(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case json.Number:
		n, err := t.Float64()
		return n, err == nil
	default:
		return 0, false
	}
}

func stringSliceField(request map[string]any, key string) []string {
	raw, _ := request[key].([]any)
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

func modifierStrings(request map[string]any) []string {
	return stringSliceField(request, "modifiers")
}

func desktopEnvKeyParts(chord string) ([]string, error) {
	parts := strings.Split(chord, "+")
	out := make([]string, 0, len(parts))
	for _, piece := range parts {
		piece = strings.TrimSpace(piece)
		if piece == "" {
			continue
		}
		switch strings.ToLower(piece) {
		case "page_up":
			out = append(out, "pageup")
		case "page_down":
			out = append(out, "pagedown")
		case "super":
			out = append(out, "win")
		default:
			out = append(out, strings.ToLower(piece))
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("desktop key %q is not allowed", chord)
	}
	return out, nil
}

func scrollDeltas(dir string, amount int) (int, int, bool) {
	switch dir {
	case "up":
		return 0, amount, true
	case "down":
		return 0, -amount, true
	case "left":
		return -amount, 0, true
	case "right":
		return amount, 0, true
	default:
		return 0, 0, false
	}
}

func clickAt(input guiautomation.InputSimulator, x, y, button, clicks int) error {
	if button == 3 {
		return input.RightClick(x, y)
	}
	if clicks == 2 {
		return input.DoubleClick(x, y)
	}
	return input.Click(x, y)
}

// desktopEnvCursorPos reads the pointer in screen pixels. Tests replace it
// because this session denies GetCursorPos.
var desktopEnvCursorPos = guiautomation.CursorPosition

func clickAtCursor(input guiautomation.InputSimulator, button, clicks int) error {
	x, y, err := desktopEnvCursorPos()
	if err != nil {
		return err
	}
	return clickAt(input, x, y, button, clicks)
}

func scrollAtCursor(input guiautomation.InputSimulator, dx, dy int) error {
	x, y, err := desktopEnvCursorPos()
	if err != nil {
		return err
	}
	return input.Scroll(x, y, dx, dy)
}

func desktopEnvStepPath(request map[string]any) ([][2]int, error) {
	raw, ok := request["path"].([]any)
	if !ok || len(raw) < 2 {
		return nil, fmt.Errorf("drag requires a path of at least two points")
	}
	out := make([][2]int, 0, len(raw))
	for _, item := range raw {
		pair, ok := item.([]any)
		if !ok || len(pair) != 2 {
			return nil, fmt.Errorf("drag path points must be [x, y]")
		}
		x, xok := numberField(pair[0])
		y, yok := numberField(pair[1])
		if !xok || !yok {
			return nil, fmt.Errorf("drag path points must be numbers")
		}
		out = append(out, [2]int{int(math.Round(x)), int(math.Round(y))})
	}
	return out, nil
}

func dragAlongPath(input guiautomation.InputSimulator, path [][2]int) error {
	if len(path) < 2 {
		return fmt.Errorf("drag requires a path")
	}
	points := make([][2]int, 0, len(path)+1)
	points = append(points, path[0])
	if len(path) == 2 {
		mx := (path[0][0] + path[1][0]) / 2
		my := (path[0][1] + path[1][1]) / 2
		points = append(points, [2]int{mx, my})
	}
	points = append(points, path[1:]...)
	return input.DragPath(points)
}
