package guiapp

import (
	"strings"
	"testing"
)

func TestParseBotCollabThreadsKeepsAcceptedThreadViews(t *testing.T) {
	body := []byte(`{
		"entries": [
			{
				"invite_id": "inv-pending", "contact": "carol@example.com", "direction": "outgoing",
				"status": "pending", "updated_at": "2026-12-23T09:00:00Z", "bots": [
					{"bot_id": "bot_c", "name": "C", "alias": "C#carol@example.com", "pseudo_id": "collab:inv-pending:bot_c"}
				]
			},
			{
				"invite_id": "inv-out", "contact": "bob@example.com", "direction": "outgoing",
				"status": "accepted", "updated_at": "2026-12-23T09:00:00Z", "bots": [
					{"bot_id": "bot_b", "name": "检索助手", "alias": "检索助手#bob@example.com", "pseudo_id": "collab:inv-out:bot_b", "contact": "bob@example.com"}
				]
			},
			{
				"invite_id": "inv-in", "contact": "alice@example.com", "direction": "incoming",
				"status": "accepted", "updated_at": "2026-12-23T10:00:00Z", "bots": [
					{"bot_id": "bot_a", "name": "我的助手", "alias": "我的助手", "pseudo_id": "collab:inv-in:bot_a"}
				]
			}
		],
		"recent_messages": [
			{"id": "m1", "invite_id": "inv-out", "bot_id": "collab:inv-out:bot_b", "preview": "旧消息", "created_at": "2026-12-23T08:00:00Z"},
			{"id": "m2", "invite_id": "inv-in", "bot_id": "collab-in:inv-in:bot_a", "preview": "新消息", "created_at": "2026-12-23T11:00:00Z"}
		]
	}`)
	threads, err := parseBotCollabThreads(body)
	if err != nil {
		t.Fatalf("parse threads: %v", err)
	}
	if len(threads) != 2 {
		t.Fatalf("threads = %+v, want 2 accepted threads", threads)
	}
	// The thread with the newest message sorts first.
	first := threads[0]
	if first.ID != "collab-in:inv-in:bot_a" || first.Direction != "incoming" {
		t.Fatalf("first thread = %+v", first)
	}
	if first.Title != "我的助手 · 与 alice@example.com 协作" || first.BotID != "bot_a" {
		t.Fatalf("incoming thread = %+v", first)
	}
	if first.LastMessage != "新消息" || first.LastActivityAt != "2026-12-23T11:00:00Z" {
		t.Fatalf("incoming latest = %+v", first)
	}
	second := threads[1]
	if second.ID != "collab:inv-out:bot_b" || second.Title != "检索助手#bob@example.com" {
		t.Fatalf("outgoing thread = %+v", second)
	}
	if second.Contact != "bob@example.com" || second.LastMessage != "旧消息" {
		t.Fatalf("outgoing details = %+v", second)
	}
}

func TestParseBotCollabThreadsRejectsGarbage(t *testing.T) {
	if _, err := parseBotCollabThreads([]byte("not json")); err == nil || !strings.Contains(err.Error(), "协作会话") {
		t.Fatalf("err = %v, want friendly read error", err)
	}
}

func TestParseBotCollabMessagesReadsHandlerEntries(t *testing.T) {
	body := []byte(`{
		"entries": [
			{"id": "c1", "bot_id": "bot_b", "at": "2026-12-23T10:00:00Z", "created_seq": 1, "kind": "message", "data": {"role": "user", "content": "你好"}},
			{"id": "c2", "bot_id": "bot_b", "at": "2026-12-23T10:01:00Z", "created_seq": 2, "kind": "message", "data": {"role": "assistant", "content": "收到"}}
		],
		"next": 2
	}`)
	page, err := parseBotCollabMessages(body)
	if err != nil {
		t.Fatalf("parse messages: %v", err)
	}
	if page.Next != 2 || len(page.Entries) != 2 {
		t.Fatalf("page = %+v", page)
	}
	if page.Entries[0].ID != "c1" || page.Entries[0].Role != "user" || page.Entries[0].Content != "你好" || page.Entries[0].Seq != 1 {
		t.Fatalf("first entry = %+v", page.Entries[0])
	}
	if page.Entries[1].Role != "assistant" || page.Entries[1].Seq != 2 {
		t.Fatalf("second entry = %+v", page.Entries[1])
	}
}

func TestMarkBotCollabThreadReadValidatesIDs(t *testing.T) {
	var a App
	if err := a.MarkBotCollabThreadRead("", "bot_b", ""); err == nil {
		t.Fatal("empty invite accepted")
	}
	if err := a.MarkBotCollabThreadRead("collab_1234", "bad\nbot", ""); err == nil {
		t.Fatal("invalid bot id accepted")
	}
}

func TestBotCollabValidBotIDRejectsControlChars(t *testing.T) {
	if !botCollabValidBotID("bot-1:a") {
		t.Fatal("normal bot id rejected")
	}
	for _, bad := range []string{"", "bot\nnext", strings.Repeat("x", 201)} {
		if botCollabValidBotID(bad) {
			t.Fatalf("bad bot id %q accepted", bad)
		}
	}
}

func TestParseBotCollabFriendsReadsEntriesAndSharedBotIDs(t *testing.T) {
	body := []byte(`{
		"entries": [
			{
				"invite_id": "inv-out-1", "user_id": "u-bob", "contact": "bob@example.com",
				"direction": "outgoing", "status": "accepted",
				"bots": [{"bot_id": "bot_b", "name": "检索助手", "alias": "检索助手#bob@example.com", "pseudo_id": "collab:inv-out-1:bot_b"}]
			},
			{
				"invite_id": "inv-in-1", "user_id": "u-alice", "contact": "alice@example.com",
				"direction": "incoming", "status": "accepted",
				"bots": [{"bot_id": "bot_a", "name": "我的助手"}]
			}
		],
		"invites": [
			{"id": "inv-in-1", "shared_bot_ids": ["bot_a", "bot_a2"]}
		]
	}`)
	entries, err := parseBotCollabFriends(body)
	if err != nil {
		t.Fatalf("parse friends: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %+v, want 2", entries)
	}
	if entries[0].InviteID != "inv-out-1" || entries[0].Direction != "outgoing" || entries[0].Status != "accepted" {
		t.Fatalf("first entry = %+v", entries[0])
	}
	if len(entries[0].Bots) != 1 || entries[0].Bots[0].Alias != "检索助手#bob@example.com" {
		t.Fatalf("first entry bots = %+v", entries[0].Bots)
	}
	if entries[1].InviteID != "inv-in-1" || entries[1].Direction != "incoming" {
		t.Fatalf("second entry = %+v", entries[1])
	}
	if len(entries[1].SharedBotIDs) != 2 || entries[1].SharedBotIDs[1] != "bot_a2" {
		t.Fatalf("second entry shared_bot_ids = %+v", entries[1].SharedBotIDs)
	}
}

func TestInviteAndRemoveBotCollabFriendValidateInput(t *testing.T) {
	var a App
	if err := a.InviteBotCollabFriend("   "); err == nil || !strings.Contains(err.Error(), "邮箱或手机号") {
		t.Fatalf("empty contact err = %v", err)
	}
	if err := a.InviteBotCollabFriend("bad\ncontact"); err == nil || !strings.Contains(err.Error(), "邮箱或手机号") {
		t.Fatalf("control char contact err = %v", err)
	}
	if err := a.RemoveBotCollabFriend(""); err == nil || !strings.Contains(err.Error(), "协作邀请") {
		t.Fatalf("empty inviteID err = %v", err)
	}
	if err := a.RemoveBotCollabFriend("../bad"); err == nil {
		t.Fatal("invalid inviteID accepted")
	}
}
