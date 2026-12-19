package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/accessibility"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

func installA11ySeams(t *testing.T, tree []accessibility.Element) *a11yCallCount {
	t.Helper()
	oldWindows := desktopEnvHostWindows
	oldActivate := desktopEnvActivateWindow
	oldForeground := desktopEnvForegroundID
	oldRect := desktopEnvWindowRect
	oldEnum := desktopEnvEnumByHandle
	oldClick := desktopEnvClickElement
	oldType := desktopEnvTypeElement
	oldPassword := desktopEnvPasswordAt
	oldFocus := desktopEnvFocusedControl
	calls := &a11yCallCount{}
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{{
			ID: 0x11, Title: "Untitled - Notepad", Class: "notepad.exe",
			X: 0, Y: 0, W: 800, H: 600, Active: true,
		}}
	}
	desktopEnvActivateWindow = func(uint64) error { return nil }
	desktopEnvForegroundID = func() uint64 { return 0x11 }
	desktopEnvWindowRect = func(uint64) (accessibility.WindowBounds, bool) {
		return accessibility.WindowBounds{X: 0, Y: 0, Width: 800, Height: 600}, true
	}
	desktopEnvEnumByHandle = func(id uint64, depth int) ([]accessibility.Element, error) {
		calls.enum++
		calls.lastID = id
		calls.lastDepth = depth
		return tree, nil
	}
	desktopEnvClickElement = func(accessibility.Element) error {
		calls.invoke++
		return errA11yNoPattern
	}
	desktopEnvTypeElement = func(accessibility.Element, string) error {
		calls.setValue++
		return errA11yNoPattern
	}
	desktopEnvPasswordAt = func(int, int) (bool, error) { return false, nil }
	desktopEnvFocusedControl = func() (bool, string, string, error) {
		return false, "hello", "Edit", nil
	}
	t.Cleanup(func() {
		desktopEnvHostWindows = oldWindows
		desktopEnvActivateWindow = oldActivate
		desktopEnvForegroundID = oldForeground
		desktopEnvWindowRect = oldRect
		desktopEnvEnumByHandle = oldEnum
		desktopEnvClickElement = oldClick
		desktopEnvTypeElement = oldType
		desktopEnvPasswordAt = oldPassword
		desktopEnvFocusedControl = oldFocus
	})
	return calls
}

var errA11yNoPattern = errString("no pattern")

type a11yCallCount struct {
	enum, invoke, setValue int
	lastID                 uint64
	lastDepth              int
}

func notepadA11yTree() []accessibility.Element {
	return []accessibility.Element{{
		Role:   "Window",
		Name:   "Notepad",
		Bounds: accessibility.Rect{X: 10, Y: 20, Width: 400, Height: 300},
		Children: []accessibility.Element{
			{
				Role:   "Edit",
				Name:   "Text Editor",
				Bounds: accessibility.Rect{X: 20, Y: 40, Width: 200, Height: 100},
			},
			{
				Role:     "Edit",
				Name:     "Password",
				Password: true,
				Value:    "secret-value",
				Bounds:   accessibility.Rect{X: 20, Y: 160, Width: 80, Height: 24},
			},
		},
	}}
}

func TestA11yProbeNumbersTheEditBoxAndOmitsAPasswordValue(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	calls := installA11ySeams(t, notepadA11yTree())
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe, "window": "Notepad"},
	})
	if out["ok"] != true {
		t.Fatalf("response %#v", out)
	}
	if calls.lastID != 0x11 || calls.lastDepth != 8 {
		t.Fatalf("probed window %x depth %d", calls.lastID, calls.lastDepth)
	}
	if windows, _ := out["windows"].(float64); windows != 1 {
		t.Fatalf("windows %#v", out["windows"])
	}
	elements, _ := out["elements"].([]any)
	if len(elements) != 3 {
		t.Fatalf("elements %#v", elements)
	}
	edit, _ := elements[1].(map[string]any)
	if edit["role"] != "Edit" || edit["id"] != float64(2) {
		t.Fatalf("edit %#v", edit)
	}
	bounds, _ := edit["bounds"].([]any)
	if len(bounds) != 4 || bounds[0] != float64(20) || bounds[1] != float64(40) || bounds[2] != float64(200) || bounds[3] != float64(100) {
		t.Fatalf("bounds %#v", bounds)
	}
	password, _ := elements[2].(map[string]any)
	if _, present := password["value"]; present {
		t.Fatalf("password value leaked: %#v", password)
	}
}

func TestA11yActClickFallsBackToTheMouseAndLocateDoesNotClick(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	installA11ySeams(t, notepadA11yTree())
	rec := &countingClickInput{}
	svc.input = rec
	probe := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	})
	if probe["ok"] != true {
		t.Fatalf("probe %#v", probe)
	}
	located := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "locate", "id": float64(2)},
	})
	if located["ok"] != true || located["method"] != "locate" || rec.clicks != 0 {
		t.Fatalf("locate %#v clicks %d", located, rec.clicks)
	}
	center, _ := located["center"].([]any)
	if len(center) != 2 || center[0] != float64(120) || center[1] != float64(90) {
		t.Fatalf("center %#v", center)
	}
	clicked := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "click", "id": float64(2)},
	})
	if clicked["ok"] != true || clicked["method"] != "mouse" {
		t.Fatalf("click %#v", clicked)
	}
	if clicked["method"] == "xdotool" || clicked["method"] == "locate" {
		t.Fatalf("method %v", clicked["method"])
	}
	if rec.clicks != 1 || rec.x != 120 || rec.y != 90 {
		t.Fatalf("mouse click at %d,%d count %d", rec.x, rec.y, rec.clicks)
	}
}

func TestA11yActRefusesAnUnknownIDAndStillHitsAFloatID(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	calls := installA11ySeams(t, notepadA11yTree())
	rec := &countingClickInput{}
	svc.input = rec
	if out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	}); out["ok"] != true {
		t.Fatal(out)
	}
	unknown := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "click", "id": float64(99)},
	})
	if unknown["ok"] != false || calls.invoke != 0 || rec.clicks != 0 {
		t.Fatalf("unknown %#v invoke %d clicks %d", unknown, calls.invoke, rec.clicks)
	}
	hit := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "locate", "id": float64(2)},
	})
	if hit["ok"] != true || hit["method"] != "locate" || rec.clicks != 0 {
		t.Fatalf("float id %#v clicks %d", hit, rec.clicks)
	}
}

func TestA11ySetTextReplacesTheWholeFieldWhenValuePatternWorks(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	installA11ySeams(t, notepadA11yTree())
	written := ""
	desktopEnvTypeElement = func(_ accessibility.Element, text string) error {
		written = text
		return nil
	}
	rec := &a11yTypeInput{}
	svc.input = rec
	if out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	}); out["ok"] != true {
		t.Fatal(out)
	}
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "set_text", "id": float64(2), "text": "replaced"},
	})
	if out["ok"] != true || out["method"] != "value" || written != "replaced" || rec.typed != "" || len(rec.keys) != 0 {
		t.Fatalf("replace %#v written %q typed %q keys %#v", out, written, rec.typed, rec.keys)
	}
}

func TestA11yActDoesNotUseAnotherBotsElement(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	calls := installA11ySeams(t, notepadA11yTree())
	rec := &countingClickInput{}
	svc.input = rec
	if out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	}); out["ok"] != true {
		t.Fatal(out)
	}
	if _, released := svc.releaseBot("bot-1"); !released {
		t.Fatal("release")
	}
	if _, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-2"); err != nil || !granted {
		t.Fatalf("hold %v granted %v", err, granted)
	}
	t.Cleanup(func() { _, _ = svc.lock.Release("bot-2") })
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": "alice::desk::bot-2",
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "click", "id": float64(2)},
	})
	if out["ok"] != false || calls.invoke != 0 || rec.clicks != 0 {
		t.Fatalf("other bot %#v invoke %d clicks %d", out, calls.invoke, rec.clicks)
	}
}

func TestA11yProbeTruncatesAsABooleanAndDropsTheRest(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	installA11ySeams(t, notepadA11yTree())
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe, "max_nodes": float64(1)},
	})
	elements, _ := out["elements"].([]any)
	truncated, isBool := out["truncated"].(bool)
	if out["ok"] != true || !isBool || !truncated || len(elements) != 1 {
		t.Fatalf("truncated %#v", out)
	}
	only, _ := elements[0].(map[string]any)
	if only["role"] != "Window" || only["id"] != float64(1) {
		t.Fatalf("kept %#v", only)
	}
}

func TestA11yMaxNodesDefaultsTo120AndClamps(t *testing.T) {
	if desktopEnvA11yMaxNodes(nil) != 120 {
		t.Fatalf("default %d", desktopEnvA11yMaxNodes(nil))
	}
	if desktopEnvA11yMaxNodes(map[string]any{"max_nodes": float64(0)}) != 1 {
		t.Fatal("zero")
	}
	if desktopEnvA11yMaxNodes(map[string]any{"max_nodes": float64(900)}) != 400 {
		t.Fatal("cap")
	}
}

func TestA11yProbeStatesAreAStringArray(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	installA11ySeams(t, []accessibility.Element{{
		Role:     "Button",
		Name:     "Save",
		Patterns: []string{"Invoke", "Value"},
		Bounds:   accessibility.Rect{X: 1, Y: 2, Width: 3, Height: 4},
	}})
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	})
	elements, _ := out["elements"].([]any)
	truncated, isBool := out["truncated"].(bool)
	if out["ok"] != true || len(elements) != 1 || !isBool || truncated {
		t.Fatalf("probe %#v", out)
	}
	item, _ := elements[0].(map[string]any)
	states, ok := item["states"].([]any)
	if !ok || len(states) != 2 || states[0] != "Invoke" || states[1] != "Value" {
		t.Fatalf("states %#v", item["states"])
	}
}

func TestA11ySetTextUsesTheKeyboardAndRefusesAPassword(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	calls := installA11ySeams(t, notepadA11yTree())
	rec := &a11yTypeInput{}
	svc.input = rec
	if out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	}); out["ok"] != true {
		t.Fatalf("probe %#v", out)
	}
	typed := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "set_text", "id": float64(2), "text": "hi"},
	})
	if typed["ok"] != true || typed["method"] != "keyboard" {
		t.Fatalf("set_text %#v", typed)
	}
	if typed["method"] == "xdotool" || typed["method"] == "locate" {
		t.Fatalf("method %v", typed["method"])
	}
	if rec.typed != "hi" || len(rec.keys) == 0 || rec.keys[0] != "ctrl" {
		t.Fatalf("keyboard %#v text %q", rec.keys, rec.typed)
	}
	before := calls.setValue
	refused := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "set_text", "id": float64(3), "text": "nope"},
	})
	if refused["ok"] != false || calls.setValue != before || rec.typed != "hi" {
		t.Fatalf("password %#v setValue %d text %q", refused, calls.setValue, rec.typed)
	}
	reason, _ := refused["error"].(string)
	if !strings.Contains(reason, "password") {
		t.Fatalf("reason %q", reason)
	}
	cleared := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "set_text", "id": float64(2), "text": ""},
	})
	if cleared["ok"] != true || cleared["method"] != "keyboard" {
		t.Fatalf("empty text %#v", cleared)
	}
	joined := strings.Join(rec.keys, "+")
	if !strings.HasSuffix(joined, "ctrl+a+backspace") || rec.typed != "hi" {
		t.Fatalf("empty text keys %#v typed %q", rec.keys, rec.typed)
	}
}

func TestA11ySetTextStopsWhenThePasswordReadFails(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	installA11ySeams(t, []accessibility.Element{{
		Role: "Edit", Name: "Text Editor",
		Bounds: accessibility.Rect{X: 20, Y: 40, Width: 200, Height: 100},
	}})
	desktopEnvPasswordAt = func(int, int) (bool, error) { return false, errA11yNoPattern }
	rec := &a11yTypeInput{}
	svc.input = rec
	if out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	}); out["ok"] != true {
		t.Fatal(out)
	}
	refused := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "set_text", "id": float64(1), "text": "secret"},
	})
	if refused["ok"] != false || rec.typed != "" || len(rec.keys) != 0 {
		t.Fatalf("unread password %#v keys %#v typed %q", refused, rec.keys, rec.typed)
	}
}

func TestA11ySetTextDoesNotTypeWhenTheControlIsAPassword(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	installA11ySeams(t, []accessibility.Element{{
		Role: "Edit", Name: "Secret",
		Bounds: accessibility.Rect{X: 20, Y: 40, Width: 80, Height: 24},
	}})
	desktopEnvPasswordAt = func(int, int) (bool, error) { return false, nil }
	desktopEnvTypeElement = func(accessibility.Element, string) error {
		return accessibility.ErrPasswordField
	}
	rec := &a11yTypeInput{}
	svc.input = rec
	if out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	}); out["ok"] != true {
		t.Fatal(out)
	}
	refused := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "set_text", "id": float64(1), "text": "secret"},
	})
	reason, _ := refused["error"].(string)
	if refused["ok"] != false || rec.typed != "" || len(rec.keys) != 0 || !strings.Contains(reason, "password") {
		t.Fatalf("password fallback %#v keys %#v typed %q", refused, rec.keys, rec.typed)
	}
}

func TestA11yProbeRefusesAHandleWithNoElement(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	installA11ySeams(t, nil)
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	})
	if out["ok"] != false {
		t.Fatalf("empty tree %#v", out)
	}
}

func TestA11yProbeRefusesAForegroundWindowThatIsNotListed(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	calls := installA11ySeams(t, notepadA11yTree())
	desktopEnvForegroundID = func() uint64 { return 0x99 }
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	})
	if out["ok"] != false || calls.enum != 0 {
		t.Fatalf("unlisted foreground %#v enum %d", out, calls.enum)
	}
}

func TestA11yProbeUsesTheForegroundHandle(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	calls := installA11ySeams(t, notepadA11yTree())
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{
			{ID: 0x21, Title: "Untitled - Notepad"},
			{ID: 0x11, Title: "Other"},
		}
	}
	desktopEnvForegroundID = func() uint64 { return 0x11 }
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	})
	if out["ok"] != true || calls.lastID != 0x11 {
		t.Fatalf("foreground %#v id %x", out, calls.lastID)
	}
}

func TestA11yProbeOnTheSimulatorDoesNotTouchTheHost(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	if _, granted, err := svc.lock.Acquire("alice", iosSimSessionUser, "sim:1", "bot-sim"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	calls := installA11ySeams(t, notepadA11yTree())
	rec := &countingClickInput{}
	svc.input = rec
	sim := &desktopEnvDevice{kind: iosSimTargetKind}
	out := desktopEnvCtlPostOn(t, svc, sim, map[string]any{
		"user_id": "alice::desk::bot-sim",
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	})
	if out["ok"] != false || calls.enum != 0 || rec.clicks != 0 {
		t.Fatalf("simulator %#v enum %d clicks %d", out, calls.enum, rec.clicks)
	}
}

func TestA11yFocusedTextOmitsAWindowThatIsNotListed(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	installA11ySeams(t, notepadA11yTree())
	desktopEnvForegroundID = func() uint64 { return 0x99 }
	desktopEnvFocusedControl = func() (bool, string, string, error) {
		return false, "composer secret", "Edit", nil
	}
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe, "focused_text": true},
	})
	if out["ok"] != true {
		t.Fatalf("response %#v", out)
	}
	if _, present := out["focused_text"]; present {
		t.Fatalf("unlisted window text %#v", out)
	}
}

func TestA11yFocusedTextDoesNotRenumberAndASecondProbeDropsOldIDs(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	calls := installA11ySeams(t, notepadA11yTree())
	svc.input = &countingClickInput{}
	if out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	}); out["ok"] != true {
		t.Fatalf("probe %#v", out)
	}
	focused := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe, "focused_text": true},
	})
	if focused["ok"] != true || focused["focused_text"] != "hello" {
		t.Fatalf("focused %#v", focused)
	}
	if _, present := focused["elements"]; present {
		t.Fatalf("focused text rebuilt the tree: %#v", focused)
	}
	if calls.enum != 1 {
		t.Fatalf("focused text probed again: %d", calls.enum)
	}
	still := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "locate", "id": float64(2)},
	})
	if still["ok"] != true {
		t.Fatalf("old id after focused text %#v", still)
	}
	desktopEnvEnumByHandle = func(uint64, int) ([]accessibility.Element, error) {
		calls.enum++
		return []accessibility.Element{{
			Role: "Button", Name: "Save",
			Bounds: accessibility.Rect{X: 1, Y: 2, Width: 10, Height: 10},
		}}, nil
	}
	if out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	}); out["ok"] != true {
		t.Fatalf("second probe %#v", out)
	}
	gone := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "locate", "id": float64(2)},
	})
	if gone["ok"] != false {
		t.Fatalf("old id survived a new probe: %#v", gone)
	}
}

func TestA11yProbeRefusesEveryWindowAndATie(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	calls := installA11ySeams(t, notepadA11yTree())
	all := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe, "window": "all"},
	})
	if all["ok"] != false || calls.enum != 0 {
		t.Fatalf("all %#v enum %d", all, calls.enum)
	}
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{
			{ID: 1, Title: "Notepad"},
			{ID: 2, Title: "Notepad"},
		}
	}
	tie := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe, "window": "Notepad"},
	})
	if tie["ok"] != false || calls.enum != 0 {
		t.Fatalf("tie %#v enum %d", tie, calls.enum)
	}
}

func TestA11yProbeAndActRefuseABrowserWindow(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	calls := installA11ySeams(t, notepadA11yTree())
	oldWindows := desktopEnvHostWindows
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{
			{ID: 0x11, Title: "Untitled - Notepad", Class: "notepad.exe", X: 0, Y: 0, W: 800, H: 600},
			{ID: 0x21, Title: "Browser", Class: "chrome", X: 0, Y: 0, W: 800, H: 600, Active: true},
		}
	}
	t.Cleanup(func() { desktopEnvHostWindows = oldWindows })
	desktopEnvA11yByBot.Store("bot-1", &desktopEnvA11ySnap{
		windowID: 0x21,
		elems: map[int]desktopEnvA11yEl{
			2: {ID: 2, Role: "Edit", Name: "Search", WindowID: 0x21, X: 10, Y: 10, W: 100, H: 20},
		},
	})
	t.Cleanup(func() { desktopEnvA11yByBot.Delete("bot-1") })
	probed := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe, "window": "Browser"},
	})
	if reason, _ := probed["error"].(string); probed["ok"] != false || !strings.Contains(reason, "browser") || calls.enum != 0 {
		t.Fatalf("browser probe %#v enum %d", probed, calls.enum)
	}
	clicked := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "click", "id": float64(2)},
	})
	if reason, _ := clicked["error"].(string); clicked["ok"] != false || !strings.Contains(reason, "browser") || calls.invoke != 0 {
		t.Fatalf("browser act %#v invoke %d", clicked, calls.invoke)
	}
}

func TestA11yActDoesNotClickWhenTheCenterIsOutsideOrActivateFails(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	calls := installA11ySeams(t, notepadA11yTree())
	rec := &countingClickInput{}
	svc.input = rec
	if out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	}); out["ok"] != true {
		t.Fatal(out)
	}
	desktopEnvWindowRect = func(uint64) (accessibility.WindowBounds, bool) {
		return accessibility.WindowBounds{X: 0, Y: 0, Width: 10, Height: 10}, true
	}
	outside := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "click", "id": float64(2)},
	})
	if outside["ok"] != false || calls.invoke != 0 || rec.clicks != 0 {
		t.Fatalf("outside %#v invoke %d clicks %d", outside, calls.invoke, rec.clicks)
	}
	desktopEnvWindowRect = func(uint64) (accessibility.WindowBounds, bool) {
		return accessibility.WindowBounds{X: 0, Y: 0, Width: 800, Height: 600}, true
	}
	desktopEnvActivateWindow = func(uint64) error { return errString("window stayed in the background") }
	failed := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "click", "id": float64(2)},
	})
	if failed["ok"] != false || calls.invoke != 0 || rec.clicks != 0 {
		t.Fatalf("activate %#v invoke %d clicks %d", failed, calls.invoke, rec.clicks)
	}
	located := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "locate", "id": float64(2)},
	})
	if located["ok"] != false || rec.clicks != 0 {
		t.Fatalf("locate after a failed activate %#v clicks %d", located, rec.clicks)
	}
}

func TestA11ySetTextBringsNotepadForwardBeforeTheCoveringWindow(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	calls := installA11ySeams(t, notepadA11yTree())
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{
			{ID: 0x11, Title: "Untitled - Notepad", Class: "notepad.exe", X: 0, Y: 0, W: 800, H: 600},
			{ID: 0x21, Title: "Covering", Class: "chrome", X: 0, Y: 0, W: 800, H: 600, Active: true},
		}
	}
	desktopEnvForegroundID = func() uint64 { return 0x21 }
	var activated []uint64
	desktopEnvActivateWindow = func(id uint64) error {
		activated = append(activated, id)
		return nil
	}
	rec := &a11yTypeInput{}
	svc.input = rec
	probed := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe, "window": "Untitled - Notepad"},
	})
	if probed["ok"] != true || calls.lastID != 0x11 {
		t.Fatalf("probe %#v handle %x", probed, calls.lastID)
	}
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "set_text", "id": float64(2), "text": "hello"},
	})
	if out["ok"] != true || len(activated) != 1 || activated[0] != 0x11 || rec.typed != "hello" {
		t.Fatalf("act %#v activated %#v typed %q", out, activated, rec.typed)
	}
}

func TestA11yProbeBoundsStayInPixelsWhenTheDisplayScaleIsTwo(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	installA11ySeams(t, notepadA11yTree())
	oldDisplays := desktopEnvDisplays
	desktopEnvDisplays = func() ([]remote.DisplayInfo, error) {
		return []remote.DisplayInfo{{
			X: 0, Y: 0, Width: 1920, Height: 1080, Scale: 2, Primary: true,
		}}, nil
	}
	t.Cleanup(func() { desktopEnvDisplays = oldDisplays })
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	})
	elements, _ := out["elements"].([]any)
	if out["ok"] != true || len(elements) < 2 {
		t.Fatalf("probe %#v", out)
	}
	edit, _ := elements[1].(map[string]any)
	bounds, _ := edit["bounds"].([]any)
	if len(bounds) != 4 || bounds[0] != float64(20) || bounds[1] != float64(40) || bounds[2] != float64(200) || bounds[3] != float64(100) {
		t.Fatalf("scaled bounds %#v", bounds)
	}
}

func TestA11ySnapshotBelongsToTheBotThatProbed(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	installA11ySeams(t, notepadA11yTree())
	if out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	}); out["ok"] != true {
		t.Fatal(out)
	}
	desktopEnvA11yByBot.Store("other-bot", &desktopEnvA11ySnap{
		windowID: 0x11,
		elems: map[int]desktopEnvA11yEl{
			9: {ID: 9, Role: "Button", Name: "Other", WindowID: 0x11, X: 1, Y: 1, W: 10, H: 10},
		},
	})
	t.Cleanup(func() { desktopEnvA11yByBot.Delete("other-bot") })
	foreign := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "locate", "id": float64(9)},
	})
	if foreign["ok"] != false {
		t.Fatalf("other bot's id was accepted: %#v", foreign)
	}
}

func TestComputerStepTypeRefusesAPasswordAndIgnoresTheChatSwitch(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	rec := &a11yTypeInput{}
	svc.input = rec
	old := desktopEnvFocusedPassword
	desktopEnvFocusedPassword = func() bool { return true }
	t.Cleanup(func() { desktopEnvFocusedPassword = old })
	refused := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlComputerStep, "kind": "type", "text": "secret"},
	})
	if refused["ok"] != false || rec.typed != "" {
		t.Fatalf("password type %#v typed %q", refused, rec.typed)
	}
	desktopEnvFocusedPassword = func() bool { return false }
	oldEnabled := computerUseEnabledFn
	computerUseEnabledFn = func() bool { return false }
	t.Cleanup(func() { computerUseEnabledFn = oldEnabled })
	allowed := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlComputerStep, "kind": "type", "text": "hi"},
	})
	if allowed["ok"] != true || rec.typed != "hi" {
		t.Fatalf("disabled chat switch %#v typed %q", allowed, rec.typed)
	}
}

func TestChatAndMbotNameEachOtherWhenTheScreenIsBusy(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	desktopScreenInputGate.beginChat()
	t.Cleanup(func() { desktopScreenInputGate.endChat() })
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlComputerStep, "kind": "type", "text": "hi"},
	})
	reason, _ := out["error"].(string)
	if out["ok"] != false || !strings.Contains(reason, "chat") {
		t.Fatalf("chat block %#v", out)
	}
	desktopScreenInputGate.endChat()
	if _, ok := desktopScreenInputGate.claimMbot("bot-1"); !ok {
		t.Fatal("claim")
	}
	t.Cleanup(func() { desktopScreenInputGate.clearMbot("bot-1") })
	_, msg := cuLeaseScreenForInput("computer_click")
	if !strings.Contains(msg, "bot-1") {
		t.Fatalf("mbot block %q", msg)
	}
}

func TestA11yActWithoutAnInputSimulatorRefusesInsteadOfPanicking(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	installA11ySeams(t, notepadA11yTree())
	svc.input = nil
	if out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yProbe},
	}); out["ok"] != true {
		t.Fatal(out)
	}
	clicked := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "click", "id": float64(2)},
	})
	if clicked["ok"] != false || !strings.Contains(clicked["error"].(string), "input simulation") {
		t.Fatalf("click %#v", clicked)
	}
	typed := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "set_text", "id": float64(2), "text": "hi"},
	})
	if typed["ok"] != false || !strings.Contains(typed["error"].(string), "input simulation") {
		t.Fatalf("set_text %#v", typed)
	}
	located := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlA11yAct, "do": "locate", "id": float64(2)},
	})
	if located["ok"] != true || located["method"] != "locate" {
		t.Fatalf("locate %#v", located)
	}
}

type a11yTypeInput struct {
	stepRecordingInput
	typed string
	keys  []string
}

func (a *a11yTypeInput) Type(text string) error {
	a.typed = text
	return nil
}

func (a *a11yTypeInput) KeyCombo(keys ...string) error {
	a.keys = append(a.keys, keys...)
	return nil
}

func (a *a11yTypeInput) Click(x, y int) error {
	return nil
}

var _ guiautomation.InputSimulator = (*a11yTypeInput)(nil)
