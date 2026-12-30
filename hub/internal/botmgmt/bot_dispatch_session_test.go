package botmgmt

import "testing"

func TestHubStartedTurnsRunInTheirOwnSession(t *testing.T) {
	if got := desktopSessionKey("bot_a", "bot-turn-1"); got != "bot_a" {
		t.Fatalf("person's turn left the bot conversation: %q", got)
	}
	del, wake := desktopSessionKey("bot_a", "xdel-note_1"), desktopSessionKey("bot_a", "xwake-bot_a-3")
	room := desktopSessionKey("bot_a", "xroom-note_9")
	collab := desktopSessionKey("bot_a", "xcollab-note_10")
	if del == "bot_a" || wake == "bot_a" || room == "bot_a" || collab == "bot_a" || del == wake || room == wake || collab == room || collab == wake {
		t.Fatalf("Hub turns share a session: %q %q %q %q", del, wake, room, collab)
	}
	if !hubWakeKey("xcollab-note_10") || !hubStartedTurn("xcollab-note_10") {
		t.Fatalf("xcollab- must be recognized as a Hub wake / Hub-started turn")
	}
	if ids := queueNoteIDs(&desktopQueueItem{ClientMessageID: "xcollab-note_10"}); len(ids) != 1 || ids[0] != "note_10" {
		t.Fatalf("queueNoteIDs(xcollab) = %+v", ids)
	}
}
