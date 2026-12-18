package guiapp

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/guiautomation"
)

type stepRecordingInput struct {
	scrollX  int
	scrollY  int
	scrollDY int
	lastKey  []string
}

func (s *stepRecordingInput) Click(int, int) error          { return nil }
func (s *stepRecordingInput) RightClick(int, int) error     { return nil }
func (s *stepRecordingInput) DoubleClick(int, int) error    { return nil }
func (s *stepRecordingInput) Type(string) error             { return nil }
func (s *stepRecordingInput) KeyCombo(keys ...string) error { s.lastKey = keys; return nil }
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
