package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktop/computeruse"
	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
)

type stepRecordingInput struct {
	scrollX  int
	scrollY  int
	scrollDY int
	lastKey  []string
	chords   [][]string
}

func (s *stepRecordingInput) Click(int, int) error       { return nil }
func (s *stepRecordingInput) RightClick(int, int) error  { return nil }
func (s *stepRecordingInput) DoubleClick(int, int) error { return nil }
func (s *stepRecordingInput) Type(string) error          { return nil }
func (s *stepRecordingInput) KeyCombo(keys ...string) error {
	s.lastKey = append([]string(nil), keys...)
	s.chords = append(s.chords, append([]string(nil), keys...))
	return nil
}
func (s *stepRecordingInput) Scroll(x, y, deltaX, deltaY int) error {
	s.scrollX, s.scrollY, s.scrollDY = x, y, deltaY
	return nil
}
func (s *stepRecordingInput) DragDrop(int, int, int, int) error { return nil }
func (s *stepRecordingInput) Move(int, int) error               { return nil }
func (s *stepRecordingInput) DragPath([][2]int) error           { return nil }

func TestRunComputerStepScrollDownUsesNegativeDeltaY(t *testing.T) {
	desktopEnvCursorPos = func() (int, int, error) { return 40, 50, nil }
	t.Cleanup(func() { desktopEnvCursorPos = guiautomation.CursorPosition })
	in := &stepRecordingInput{}
	req := map[string]any{"direction": "down", "amount": float64(3)}
	if err := runComputerStep(in, req, "scroll"); err != nil {
		t.Fatal(err)
	}
	if in.scrollX != 40 || in.scrollY != 50 {
		t.Fatalf("scroll landed at %d,%d, want the current cursor", in.scrollX, in.scrollY)
	}
	if in.scrollDY >= 0 {
		t.Fatalf("scroll down deltaY = %d, want negative", in.scrollDY)
	}
}

func TestDesktopEnvCtlComputerStepPageUpKey(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	rec := &stepRecordingInput{}
	svc.input = rec
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{
			"op":   desktop.CtlComputerStep,
			"kind": "key",
			"keys": []any{"Page_Up"},
		},
	})
	if out["ok"] != true {
		t.Fatalf("response %#v", out)
	}
	if len(rec.lastKey) != 1 || rec.lastKey[0] != "pageup" {
		t.Fatalf("keys %#v", rec.lastKey)
	}
}

func TestComputerStepKeepsChordsAndDoesNotParseArgv(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	rec := &chordInput{}
	svc.input = rec
	page := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{
			"op": desktop.CtlComputerStep, "kind": "key",
			"keys": []any{"Page_Up", "Page_Down"},
		},
	})
	if page["ok"] != true || len(rec.chords) != 2 || strings.Join(rec.chords[0], "+") != "pageup" || strings.Join(rec.chords[1], "+") != "pagedown" {
		t.Fatalf("page keys %#v response %#v", rec.chords, page)
	}
	rec.chords = nil
	again := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{
			"op": desktop.CtlComputerStep, "kind": "key",
			"keys": []any{"ctrl+s", "Return"}, "repeat": float64(2),
		},
	})
	want := []string{"ctrl+s", "return", "ctrl+s", "return"}
	if again["ok"] != true || len(rec.chords) != len(want) {
		t.Fatalf("repeat %#v response %#v", rec.chords, again)
	}
	for i, chord := range want {
		if strings.Join(rec.chords[i], "+") != chord {
			t.Fatalf("chord %d %#v", i, rec.chords)
		}
	}
	modified := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{
			"op": desktop.CtlComputerStep, "kind": "click",
			"x": float64(3), "y": float64(4), "modifiers": []any{"ctrl"},
		},
	})
	if modified["ok"] != false || rec.clicks != 0 || rec.typed != "" {
		t.Fatalf("modified click %#v clicks %d typed %q", modified, rec.clicks, rec.typed)
	}
	typed := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{
			"op": desktop.CtlComputerStep, "kind": "type", "text": "--delay 20 hello",
		},
	})
	if typed["ok"] != true || rec.typed != "--delay 20 hello" || rec.clicks != 0 {
		t.Fatalf("type %#v typed %q clicks %d", typed, rec.typed, rec.clicks)
	}
	unknown := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{
			"op": desktop.CtlComputerStep, "kind": "key", "keys": []any{"notakey"},
		},
	})
	if unknown["ok"] != false || rec.typed != "--delay 20 hello" {
		t.Fatalf("unknown key %#v typed %q", unknown, rec.typed)
	}
}

type chordInput struct {
	countingClickInput
	typed string
}

func (c *chordInput) Type(text string) error {
	c.typed = text
	return nil
}

func (c *chordInput) KeyCombo(keys ...string) error {
	if err := c.stepRecordingInput.KeyCombo(keys...); err != nil {
		return err
	}
	if strings.Join(keys, "+") == "notakey" {
		return fmt.Errorf("unknown key: %q", keys[0])
	}
	return nil
}

func TestComputerStepPastesNonASCIIIntoATerminal(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	oldWindows := desktopEnvHostWindows
	oldRead, oldWrite := desktopEnvClipboardRead, desktopEnvClipboardWrite
	oldNonText := desktopEnvClipboardHoldsNonText
	oldSettle := desktopEnvTerminalPasteSettle
	desktopEnvTerminalPasteSettle = 0
	desktopEnvClipboardHoldsNonText = func() bool { return false }
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{{
			ID: 1, Title: "PowerShell", Class: "WindowsTerminal.exe", Active: true,
		}}
	}
	var wrote []string
	desktopEnvClipboardRead = func(*desktopEnvService) (string, error) { return "old", nil }
	desktopEnvClipboardWrite = func(_ *desktopEnvService, text string) error {
		wrote = append(wrote, text)
		return nil
	}
	t.Cleanup(func() {
		desktopEnvHostWindows = oldWindows
		desktopEnvClipboardRead, desktopEnvClipboardWrite = oldRead, oldWrite
		desktopEnvClipboardHoldsNonText = oldNonText
		desktopEnvTerminalPasteSettle = oldSettle
	})
	rec := &a11yTypeInput{}
	svc.input = rec
	pasted := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlComputerStep, "kind": "type", "text": "你好"},
	})
	if pasted["ok"] != true || rec.typed != "" || strings.Join(rec.keys, "+") != "ctrl+shift+v" {
		t.Fatalf("terminal paste %#v keys %#v typed %q", pasted, rec.keys, rec.typed)
	}
	if len(wrote) != 2 || wrote[0] != "你好" || wrote[1] != "old" {
		t.Fatalf("clipboard %#v", wrote)
	}
	rec.typed, rec.keys, wrote = "", nil, nil
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{{ID: 1, Title: "Command Prompt", Class: "cmd.exe", Active: true}}
	}
	typed := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlComputerStep, "kind": "type", "text": "你好"},
	})
	if typed["ok"] != true || rec.typed != "你好" || len(rec.keys) != 0 {
		t.Fatalf("cmd type %#v keys %#v typed %q", typed, rec.keys, rec.typed)
	}
	rec.typed, rec.keys, wrote = "", nil, nil
	desktopEnvHostWindows = func() []desktopEnvHostWindow {
		return []desktopEnvHostWindow{{ID: 1, Title: "PowerShell", Class: "WindowsTerminal.exe", Active: true}}
	}
	desktopEnvClipboardHoldsNonText = func() bool { return true }
	kept := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{"op": desktop.CtlComputerStep, "kind": "type", "text": "你好"},
	})
	if kept["ok"] != true || rec.typed != "你好" || len(rec.keys) != 0 || len(wrote) != 0 {
		t.Fatalf("file clipboard %#v keys %#v typed %q wrote %#v", kept, rec.keys, rec.typed, wrote)
	}
}

func TestDesktopEnvCtlComputerStepRejectsChatOccupant(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	desktopScreenInputGate.beginChat()
	t.Cleanup(func() { desktopScreenInputGate.endChat() })
	out := desktopEnvCtlPost(t, svc, map[string]any{
		"user_id": desktopEnvCtlHeld,
		"request": map[string]any{
			"op":   desktop.CtlComputerStep,
			"kind": "type",
			"text": "hi",
		},
	})
	if out["ok"] != false {
		t.Fatalf("response %#v", out)
	}
}

func TestComputerStepDragWalksTheIntegerMidpoint(t *testing.T) {
	rec := &pathInput{}
	err := runComputerStep(rec, map[string]any{
		"path": []any{
			[]any{float64(1), float64(2)},
			[]any{float64(4), float64(8)},
		},
	}, "drag")
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]int{{1, 2}, {2, 5}, {4, 8}}
	if len(rec.path) != len(want) {
		t.Fatalf("path %#v", rec.path)
	}
	for i, point := range want {
		if rec.path[i] != point {
			t.Fatalf("path %#v", rec.path)
		}
	}
	rec.path = nil
	err = runComputerStep(rec, map[string]any{
		"path": []any{
			[]any{float64(0), float64(0)},
			[]any{float64(10), float64(0)},
			[]any{float64(10), float64(10)},
		},
	}, "drag")
	if err != nil || len(rec.path) != 3 || rec.path[1] != [2]int{10, 0} {
		t.Fatalf("three points %#v err %v", rec.path, err)
	}
}

type pathInput struct {
	stepRecordingInput
	path [][2]int
}

func (p *pathInput) DragPath(points [][2]int) error {
	p.path = append([][2]int(nil), points...)
	return nil
}

func TestComputerStepOnTheSimulatorDoesNotClick(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	if _, granted, err := svc.lock.Acquire("alice", iosSimSessionUser, "sim:1", "bot-sim"); err != nil || !granted {
		t.Fatal(err, granted)
	}
	rec := &countingClickInput{}
	svc.input = rec
	out := desktopEnvCtlPostOn(t, svc, &desktopEnvDevice{kind: iosSimTargetKind}, map[string]any{
		"user_id": "alice::desk::bot-sim",
		"request": map[string]any{
			"op": desktop.CtlComputerStep, "kind": "click",
			"x": float64(10), "y": float64(20),
		},
	})
	if out["ok"] != false || rec.clicks != 0 {
		t.Fatalf("simulator %#v clicks %d", out, rec.clicks)
	}
}

func TestHostAppRefusesXdotoolArgv(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	desktopEnvCtlHold(t, svc)
	rec := &countingClickInput{}
	svc.input = rec
	body := `{"user_id":"alice::desk::bot-1","args":["mousemove","--sync","10","20","click","1"]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/desktops/app", strings.NewReader(body))
	rr := httptest.NewRecorder()
	svc.handleApp(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("status %d body %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "xdotool") {
		t.Fatalf("body %s", rr.Body.String())
	}
	if rec.clicks != 0 {
		t.Fatalf("argv became %d click(s)", rec.clicks)
	}
}

type countingClickInput struct {
	stepRecordingInput
	clicks int
	x, y   int
}

func (c *countingClickInput) Click(x, y int) error {
	c.clicks++
	c.x, c.y = x, y
	return nil
}

func TestDisableClearsTheMbotOccupant(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	if _, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-1"); err != nil || !granted {
		t.Fatalf("hold %v granted %v", err, granted)
	}
	if _, ok := desktopScreenInputGate.claimMbot("bot-1"); !ok {
		t.Fatal("claim")
	}
	t.Cleanup(func() { desktopScreenInputGate.clearMbot("bot-1") })
	_ = svc.disable(context.Background())
	if msg := desktopScreenInputGate.blocksMbot("bot-2"); msg != "" {
		t.Fatalf("occupant still blocks the next bot: %s", msg)
	}
}

func TestComputerStepRejectsValuesPastTheExistingLimits(t *testing.T) {
	rec := &countingClickInput{}
	err := runComputerStep(rec, map[string]any{"keys": []any{"a"}, "repeat": float64(51)}, "key")
	if err == nil || !strings.Contains(err.Error(), "repeat must be 0 to 50") || len(rec.chords) != 0 {
		t.Fatalf("repeat %v chords %#v", err, rec.chords)
	}
	err = runComputerStep(rec, map[string]any{"keys": []any{"a"}, "repeat": math.NaN()}, "key")
	if err == nil || len(rec.chords) != 0 {
		t.Fatalf("nan repeat %v chords %#v", err, rec.chords)
	}
	err = runComputerStep(rec, map[string]any{"direction": "down", "amount": float64(computeruse.ScrollMax + 1)}, "scroll")
	if err == nil || !strings.Contains(err.Error(), "scroll amount must be 1 to") || rec.scrollDY != 0 {
		t.Fatalf("scroll %v dy %d", err, rec.scrollDY)
	}
	err = runComputerStep(rec, map[string]any{"x": float64(computeruse.ClickMax + 1), "y": float64(1)}, "click")
	if err == nil || rec.clicks != 0 || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("click %v clicks %d", err, rec.clicks)
	}
	err = runComputerStep(rec, map[string]any{"text": strings.Repeat("a", computeruse.TypeMaxBytes+1)}, "type")
	if err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatal(err)
	}
	path := make([]any, computeruse.DragMaxPoints+1)
	for i := range path {
		path[i] = []any{float64(1), float64(1)}
	}
	err = runComputerStep(rec, map[string]any{"path": path}, "drag")
	if err == nil || !strings.Contains(err.Error(), "path of") {
		t.Fatal(err)
	}
}

func TestClickRejectsACoordinateThatIsNotANumber(t *testing.T) {
	rec := &countingClickInput{}
	err := runComputerStep(rec, map[string]any{"x": "10", "y": "20"}, "click")
	if err == nil {
		t.Fatal("text coordinates were accepted")
	}
	if rec.clicks != 0 {
		t.Fatalf("text coordinates became %d click(s)", rec.clicks)
	}
	err = runComputerStep(rec, map[string]any{"x": json.Number("10.6"), "y": json.Number("20.2")}, "click")
	if err != nil {
		t.Fatal(err)
	}
	if rec.clicks != 1 || rec.x != 11 || rec.y != 20 {
		t.Fatalf("click %+v", rec)
	}
}

func TestReleaseAllClearsTheMbotOccupant(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	if _, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-1"); err != nil || !granted {
		t.Fatalf("hold %v granted %v", err, granted)
	}
	if _, ok := desktopScreenInputGate.claimMbot("bot-1"); !ok {
		t.Fatal("claim")
	}
	t.Cleanup(func() { desktopScreenInputGate.clearMbot("bot-1") })
	svc.releaseAll()
	if msg := desktopScreenInputGate.blocksMbot("bot-2"); msg != "" {
		t.Fatalf("occupant still blocks the next bot: %s", msg)
	}
}

func TestPrepareRefusesAcquireWhileChatUsesScreen(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	svc.sessions.setHost(&fakeSessionHost{
		can:   true,
		seats: []osSession{{ID: "7", User: "alice", State: "active", Graphical: true, Current: true}},
	})
	release, busy := desktopScreenInputGate.beginChat()
	if busy != "" {
		t.Fatal(busy)
	}
	defer release()
	_, _, granted, err := svc.prepare(context.Background(), "acct", "alice", "bot-9")
	if err != nil {
		t.Fatal(err)
	}
	if granted {
		t.Fatal("expected session grant to be refused while chat holds the screen")
	}
}

func TestClaimAfterAGrantGivesTheSeatBackToChat(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	if _, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-1"); err != nil || !granted {
		t.Fatalf("hold %v granted %v", err, granted)
	}
	release, busy := desktopScreenInputGate.beginChat()
	if busy != "" {
		t.Fatal(busy)
	}
	t.Cleanup(release)
	if got := claimHostScreen(svc, "bot-1"); got.BotID == "" {
		t.Fatal("chat was not reported after the grant")
	}
	if _, held := svc.lock.BotHold("bot-1"); held {
		t.Fatal("the seat stayed with the bot")
	}
}

func TestReleaseSimulatorLeavesTheHostOccupant(t *testing.T) {
	svc := desktopEnvCtlTestService(t)
	if _, granted, err := svc.lock.Acquire("alice", "console", "seat", "bot-1"); err != nil || !granted {
		t.Fatalf("hold %v granted %v", err, granted)
	}
	if _, ok := desktopScreenInputGate.claimMbot("bot-1"); !ok {
		t.Fatal("claim")
	}
	t.Cleanup(func() {
		desktopScreenInputGate.clearMbot("bot-1")
		_, _ = svc.lock.Release("bot-1")
	})
	if _, ok := svc.releaseSimulator("bot-1"); ok {
		t.Fatal("a host seat was released as a simulator")
	}
	if _, held := svc.lock.BotHold("bot-1"); !held {
		t.Fatal("the host seat was dropped")
	}
	if msg := desktopScreenInputGate.blocksMbot("bot-2"); !strings.Contains(msg, "bot-1") {
		t.Fatalf("occupant %q", msg)
	}
}
