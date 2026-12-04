package agentservice

import (
	"strings"
	"testing"
)

// A plain chat turn has no runtime attempt, so runtimeRequest is empty;
// the instance still marks a Hub bot and keeps the container web tools.
func TestHubBotInstanceFallsBackToInstance(t *testing.T) {
	c := &coreAgentCallbacks{instance: Instance{Metadata: map[string]string{"hub_bot": "1"}}}
	if !c.hubBotInstance() || !c.botUsesContainer() {
		t.Fatal("hub bot chat turn not recognised")
	}
	if (&coreAgentCallbacks{}).hubBotInstance() {
		t.Fatal("empty callbacks marked as hub bot")
	}
}

func TestPromptPrefixMetaFollowsTheDesktopMode(t *testing.T) {
	none := &coreAgentCallbacks{
		botID:           "bot_none",
		messageMetadata: map[string]string{"bot_desktop": "none"},
		runtimeRequest:  ExecuteRequest{Instance: Instance{Metadata: map[string]string{"hub_bot": "1", "hub_bot_desktop": "none"}}},
	}
	if none.promptPrefixMeta().DesktopMode != "none" {
		t.Fatalf("none mode = %q", none.promptPrefixMeta().DesktopMode)
	}
	desk := &coreAgentCallbacks{instance: Instance{Metadata: map[string]string{"hub_bot": "1"}}}
	if desk.promptPrefixMeta().DesktopMode != "desktop" {
		t.Fatalf("desktop mode = %q", desk.promptPrefixMeta().DesktopMode)
	}
	if (&coreAgentCallbacks{}).promptPrefixMeta().DesktopMode != "" {
		t.Fatal("a digital employee was given a desktop mode")
	}
}

func TestWakeTurnSkipsDesktopOutcomeCheck(t *testing.T) {
	c := &coreAgentCallbacks{messageMetadata: map[string]string{"bot_phase": "execute", "bot_wake": "1"}}
	d := c.ReviewDesktopOutcome("mailbox", "一句话", nil, nil)
	if d.Continue || d.Replace != "" {
		t.Fatalf("wake turn was checked: %+v", d)
	}
}

func TestRoomTurnNudgesUntilSay(t *testing.T) {
	prev := DesktopRoomSayMissing
	t.Cleanup(func() { DesktopRoomSayMissing = prev })
	missing := true
	DesktopRoomSayMissing = func(runID string) bool { return missing && runID == "run-room" }
	c := &coreAgentCallbacks{
		runID:           "run-room",
		messageMetadata: map[string]string{"bot_phase": "execute", "bot_wake": "1", "bot_room": "1"},
	}
	for i := 0; i < desktopOutcomeContinueMax; i++ {
		d := c.ReviewDesktopOutcome("你好呀", "你好", nil, nil)
		if !d.Continue || !strings.Contains(d.Message, "action=say") || d.Replace != "" {
			t.Fatalf("nudge %d = %+v", i, d)
		}
		armed, tool := c.DesktopRoomSayArmed()
		if !armed || tool != "desktop" {
			t.Fatalf("nudge %d did not arm say-only: armed=%v tool=%q", i, armed, tool)
		}
	}
	d := c.ReviewDesktopOutcome("你好呀", "你好", nil, nil)
	if d.Continue || d.Replace != "" {
		t.Fatalf("after budget = %+v", d)
	}
	if armed, _ := c.DesktopRoomSayArmed(); armed {
		t.Fatal("say-only stayed armed after the budget")
	}
	missing = false
	said := &coreAgentCallbacks{
		runID:           "run-room",
		messageMetadata: map[string]string{"bot_phase": "execute", "bot_wake": "1", "bot_room": "1"},
	}
	d = said.ReviewDesktopOutcome("你好呀", "你好", nil, nil)
	if d.Continue || d.Replace != "" {
		t.Fatalf("said = %+v", d)
	}
	if armed, _ := said.DesktopRoomSayArmed(); armed {
		t.Fatal("a room that already has a say armed another say-only step")
	}
}

func TestRoomSayMissingStaysOnTheRoomTurn(t *testing.T) {
	prev := DesktopRoomSayMissing
	t.Cleanup(func() { DesktopRoomSayMissing = prev })
	DesktopRoomSayMissing = func(runID string) bool { return runID == "run-room" }
	room := &coreAgentCallbacks{runID: "run-room", messageMetadata: map[string]string{"bot_room": "1"}}
	if !room.DesktopRoomSayStillMissing() {
		t.Fatal("room turn did not report the missing say")
	}
	wake := &coreAgentCallbacks{runID: "run-room", messageMetadata: map[string]string{"bot_wake": "1"}}
	if wake.DesktopRoomSayStillMissing() {
		t.Fatal("a teammate wake looked like an unsaid room")
	}
	wake.ArmDesktopRoomSayStep()
	if armed, _ := wake.DesktopRoomSayArmed(); armed {
		t.Fatal("a teammate wake armed say-only")
	}
	room.ArmDesktopRoomSayStep()
	if armed, name := room.DesktopRoomSayArmed(); !armed || name != "desktop" {
		t.Fatalf("room arm = %v %q", armed, name)
	}
}

func TestHubBotSurfaceDropsInProcessDelegate(t *testing.T) {
	c := &coreAgentCallbacks{instance: Instance{Metadata: map[string]string{"hub_bot": "1"}}}
	out := c.finishToolSurface([]map[string]interface{}{{"name": "delegate_task"}, {"name": "read_file"}})
	for _, tool := range out {
		if tool["name"] == "delegate_task" {
			t.Fatal("hub bot still offers delegate_task")
		}
	}
}
