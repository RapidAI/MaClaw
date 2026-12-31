package guiapp

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/accessibility"
	"github.com/RapidAI/CodeClaw/corelib/desktop/computeruse"
)

const desktopEnvA11yBrowserRefusal = "this is a browser window; the accessibility tree does not drive web pages"

// desktopEnvA11yEl is one numbered control from the last probe of one bot.
type desktopEnvA11yEl struct {
	ID       int
	Role     string
	Name     string
	Value    string
	Password bool
	X, Y     int
	W, H     int
	States   []string
	Window   bool
	WindowID uint64
}

type desktopEnvA11ySnap struct {
	windowID uint64
	elems    map[int]desktopEnvA11yEl
}

var desktopEnvA11yByBot sync.Map

// The production readers talk to UI Automation. Tests replace them so a
// probe does not start the sidecar.
var desktopEnvForegroundID = accessibility.ForegroundWindowID

var desktopEnvWindowRect = accessibility.FullWindowRect

var desktopEnvEnumByHandle = func(id uint64, depth int) ([]accessibility.Element, error) {
	if testing.Testing() {
		return nil, fmt.Errorf("no accessibility tree")
	}
	return accessibility.EnumByHandle(id, depth)
}

var desktopEnvClickElement = func(el accessibility.Element) error {
	if testing.Testing() {
		return fmt.Errorf("no invoke pattern")
	}
	return accessibility.NewBridge().ClickElement(&el)
}

var desktopEnvTypeElement = func(el accessibility.Element, text string) error {
	if testing.Testing() {
		return fmt.Errorf("no value pattern")
	}
	return accessibility.NewBridge().TypeInElement(&el, text)
}

var desktopEnvFocusElement = func(el accessibility.Element) error {
	if testing.Testing() {
		return fmt.Errorf("no focus")
	}
	return accessibility.NewBridge().FocusElement(&el)
}

var desktopEnvPasswordAt = func(x, y int) (bool, error) {
	if testing.Testing() {
		return false, nil
	}
	return accessibility.PasswordAt(x, y)
}

var desktopEnvFocusedControl = func() (password bool, text, role string, err error) {
	if testing.Testing() {
		return false, "", "", fmt.Errorf("no focused control")
	}
	return accessibility.FocusedControl()
}

var desktopEnvFocusedPassword = func() bool {
	password, _, _, err := desktopEnvFocusedControl()
	return err == nil && password
}

func desktopEnvDropA11y(botID string) {
	desktopEnvA11yByBot.Delete(strings.TrimSpace(botID))
}

func (s *desktopEnvService) ctlA11yProbe(w http.ResponseWriter, r *http.Request, in desktopEnvCtlRequest, request map[string]any) {
	botID, ok := s.desktopEnvA11yGate(w, r, in)
	if !ok {
		return
	}
	if desktopEnvCtlBool(request, "focused_text") {
		body := map[string]any{"ok": true}
		if id := desktopEnvForegroundID(); id != 0 {
			if _, listed := desktopEnvFindHostWindow(id); listed {
				password, text, role, err := desktopEnvFocusedControl()
				if err == nil && !password && strings.TrimSpace(text) != "" {
					body["focused_text"] = text
					if role != "" {
						body["role"] = role
					}
				}
			}
		}
		writeDesktopJSON(w, body)
		return
	}
	windowID, err := desktopEnvProbeWindowID(request)
	if err != nil {
		desktopEnvCtlFail(w, err.Error())
		return
	}
	if win, listed := desktopEnvFindHostWindow(windowID); listed && computeruse.WindowIsBrowser(win.Class) {
		desktopEnvCtlFail(w, desktopEnvA11yBrowserRefusal)
		return
	}
	depth := desktopEnvA11yDepth(request)
	maxNodes := desktopEnvA11yMaxNodes(request)
	nodes, err := desktopEnvEnumByHandle(windowID, depth)
	if err != nil {
		desktopEnvCtlFail(w, err.Error())
		return
	}
	if len(nodes) == 0 {
		desktopEnvCtlFail(w, "window handle has no element")
		return
	}
	elems, truncated := desktopEnvFlattenA11y(nodes, windowID, maxNodes)
	snap := &desktopEnvA11ySnap{windowID: windowID, elems: map[int]desktopEnvA11yEl{}}
	for _, el := range elems {
		snap.elems[el.ID] = el
	}
	desktopEnvA11yByBot.Store(botID, snap)
	windows := 0
	if len(nodes) > 0 {
		windows = 1
	}
	listed := make([]any, 0, len(elems))
	for _, el := range elems {
		listed = append(listed, desktopEnvA11yJSON(el))
	}
	writeDesktopJSON(w, map[string]any{
		"ok":        true,
		"windows":   windows,
		"count":     len(elems),
		"truncated": truncated,
		"elements":  listed,
	})
}

func (s *desktopEnvService) ctlA11yAct(w http.ResponseWriter, r *http.Request, in desktopEnvCtlRequest, request map[string]any) {
	botID, ok := s.desktopEnvA11yGate(w, r, in)
	if !ok {
		return
	}
	do := strings.ToLower(strings.TrimSpace(desktopEnvCtlText(request, "do")))
	if do == "" {
		desktopEnvCtlFail(w, "a11y_act requires do")
		return
	}
	id, okID := desktopEnvA11yElementID(request)
	if !okID {
		desktopEnvCtlFail(w, "a11y_act requires an element id")
		return
	}
	el, okEl := desktopEnvA11yLookup(botID, id)
	if !okEl {
		desktopEnvCtlFail(w, fmt.Sprintf("element %d is not in the last probe; run app_probe again", id))
		return
	}
	cx, cy := el.X+el.W/2, el.Y+el.H/2
	win, listed := desktopEnvFindHostWindow(el.WindowID)
	if !listed {
		desktopEnvCtlFail(w, "that window is not in the current list")
		return
	}
	if computeruse.WindowIsBrowser(win.Class) {
		desktopEnvCtlFail(w, desktopEnvA11yBrowserRefusal)
		return
	}
	method := ""
	err := skydiveBeforeDesktopInject(func() error {
		if err := desktopEnvActivateWindow(el.WindowID); err != nil {
			return err
		}
		rect, have := desktopEnvWindowRect(el.WindowID)
		if !desktopEnvCenterInside(rect, have, cx, cy) {
			return fmt.Errorf("element center is outside the window")
		}
		if do == "locate" {
			return nil
		}
		switch do {
		case "click":
			target := desktopEnvElement(el)
			if err := desktopEnvClickElement(target); err != nil {
				if s.input == nil {
					return fmt.Errorf("input simulation is not available on this computer")
				}
				if err := clickAt(s.input, cx, cy, 1, 1); err != nil {
					return err
				}
				method = "mouse"
				return nil
			}
			method = "invoke"
			return nil
		case "focus":
			if err := desktopEnvFocusElement(desktopEnvElement(el)); err != nil {
				return err
			}
			method = "focus"
			return nil
		case "set_text":
			if el.Password {
				return fmt.Errorf("element %d is a password field; the person types passwords", id)
			}
			password, err := desktopEnvPasswordAt(cx, cy)
			if err != nil {
				return fmt.Errorf("could not read whether element %d is a password field", id)
			}
			if password {
				return fmt.Errorf("element %d is a password field; the person types passwords", id)
			}
			text, _ := request["text"].(string)
			if err := desktopEnvTypeElement(desktopEnvElement(el), text); err != nil {
				if errors.Is(err, accessibility.ErrPasswordField) {
					return fmt.Errorf("element %d is a password field; the person types passwords", id)
				}
				if s.input == nil {
					return fmt.Errorf("input simulation is not available on this computer")
				}
				if err := clickAt(s.input, cx, cy, 1, 1); err != nil {
					return err
				}
				// Select-all first. BackSpace then clears the field; Type
				// replaces it. A bare BackSpace only deletes one character.
				if err := s.input.KeyCombo("ctrl", "a"); err != nil {
					return err
				}
				if text == "" {
					if err := s.input.KeyCombo("backspace"); err != nil {
						return err
					}
				} else if err := desktopEnvTypeText(s.input, text); err != nil {
					return err
				}
				method = "keyboard"
				return nil
			}
			method = "value"
			return nil
		default:
			return fmt.Errorf("a11y action %s is not available on this computer", do)
		}
	})
	if err != nil {
		desktopEnvCtlFail(w, err.Error())
		return
	}
	if do == "locate" {
		writeDesktopJSON(w, desktopEnvA11yActBody(el, cx, cy, "locate"))
		return
	}
	writeDesktopJSON(w, desktopEnvA11yActBody(el, cx, cy, method))
}

func desktopEnvCenterInside(rect accessibility.WindowBounds, have bool, x, y int) bool {
	return have && x >= rect.X && y >= rect.Y && x < rect.X+rect.Width && y < rect.Y+rect.Height
}

func (s *desktopEnvService) desktopEnvA11yGate(w http.ResponseWriter, r *http.Request, in desktopEnvCtlRequest) (string, bool) {
	if !s.desktopEnvCtlHolder(in, r) {
		desktopEnvCtlFail(w, desktopEnvCtlNotHeld)
		return "", false
	}
	if s.desktopEnvCtlSimulator(r) {
		desktopEnvCtlFail(w, "the iOS Simulator is not this computer's screen")
		return "", false
	}
	if display := strings.TrimSpace(in.Display); display != "" && display != ":gui" {
		desktopEnvCtlFail(w, "this computer's screen is display :gui")
		return "", false
	}
	if msg := s.desktopEnvInputOccupantBlocksBot(in, r); msg != "" {
		desktopEnvCtlFail(w, msg)
		return "", false
	}
	account, rawBotID := s.sessionIdentity(in.UserID, in.BotID, r.Header.Get("X-Bot-Id"))
	return scopedBotID(s.deviceOf(r), account, rawBotID), true
}

func desktopEnvProbeWindowID(request map[string]any) (uint64, error) {
	window := strings.TrimSpace(desktopEnvCtlText(request, "window"))
	if window == "" || strings.EqualFold(window, "focused") {
		id := desktopEnvForegroundID()
		if id == 0 {
			return 0, fmt.Errorf("no foreground window")
		}
		if _, listed := desktopEnvFindHostWindow(id); !listed {
			return 0, fmt.Errorf("that window is not in the current list")
		}
		return id, nil
	}
	if strings.EqualFold(window, "all") {
		return 0, fmt.Errorf("probing every window is not available on this computer")
	}
	return desktopEnvMatchHostWindow(window)
}

func desktopEnvA11yDepth(request map[string]any) int {
	depth := int(desktopEnvCtlNumberOr(request, "max_depth", 8))
	if depth < 1 {
		depth = 1
	}
	if depth > 8 {
		depth = 8
	}
	return depth
}

func desktopEnvA11yMaxNodes(request map[string]any) int {
	n := int(desktopEnvCtlNumberOr(request, "max_nodes", 120))
	if n < 1 {
		n = 1
	}
	if n > 400 {
		n = 400
	}
	return n
}

func desktopEnvA11yElementID(request map[string]any) (int, bool) {
	n, ok := desktopEnvCtlNumber(request, "id")
	if !ok || n != math.Trunc(n) || n < 1 || n > 10000 {
		return 0, false
	}
	return int(n), true
}

func desktopEnvA11yLookup(botID string, id int) (desktopEnvA11yEl, bool) {
	raw, ok := desktopEnvA11yByBot.Load(strings.TrimSpace(botID))
	if !ok {
		return desktopEnvA11yEl{}, false
	}
	snap, _ := raw.(*desktopEnvA11ySnap)
	if snap == nil {
		return desktopEnvA11yEl{}, false
	}
	el, ok := snap.elems[id]
	return el, ok
}

func desktopEnvFlattenA11y(nodes []accessibility.Element, windowID uint64, maxNodes int) ([]desktopEnvA11yEl, bool) {
	var elems []desktopEnvA11yEl
	truncated := false
	var walk func(n accessibility.Element, depth int)
	walk = func(n accessibility.Element, depth int) {
		if len(elems) >= maxNodes {
			truncated = true
			return
		}
		el := desktopEnvA11yEl{
			ID:       len(elems) + 1,
			Role:     n.Role,
			Name:     n.Name,
			Value:    n.Value,
			Password: n.Password,
			X:        n.Bounds.X,
			Y:        n.Bounds.Y,
			W:        n.Bounds.Width,
			H:        n.Bounds.Height,
			States:   append([]string(nil), n.Patterns...),
			Window:   depth == 0,
			WindowID: windowID,
		}
		if n.Password {
			el.Value = ""
		}
		elems = append(elems, el)
		for _, child := range n.Children {
			walk(child, depth+1)
			if truncated {
				return
			}
		}
	}
	for _, n := range nodes {
		walk(n, 0)
		if truncated {
			break
		}
	}
	return elems, truncated
}

func desktopEnvA11yJSON(el desktopEnvA11yEl) map[string]any {
	item := map[string]any{
		"id":     el.ID,
		"role":   el.Role,
		"name":   el.Name,
		"bounds": []int{el.X, el.Y, el.W, el.H},
	}
	if el.Password {
		item["password"] = true
	} else if el.Value != "" {
		item["value"] = el.Value
	}
	if el.Window {
		item["window"] = true
	}
	if len(el.States) > 0 {
		item["states"] = el.States
	}
	return item
}

func desktopEnvA11yActBody(el desktopEnvA11yEl, cx, cy int, method string) map[string]any {
	return map[string]any{
		"ok":     true,
		"id":     el.ID,
		"role":   el.Role,
		"name":   el.Name,
		"bounds": []int{el.X, el.Y, el.W, el.H},
		"center": []int{cx, cy},
		"method": method,
	}
}

func desktopEnvElement(el desktopEnvA11yEl) accessibility.Element {
	return accessibility.Element{
		Role:     el.Role,
		Name:     el.Name,
		Value:    el.Value,
		Password: el.Password,
		Bounds: accessibility.Rect{
			X: el.X, Y: el.Y, Width: el.W, Height: el.H,
		},
		Patterns: append([]string(nil), el.States...),
	}
}
