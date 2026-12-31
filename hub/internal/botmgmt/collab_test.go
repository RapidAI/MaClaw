package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
)

func collabFixture(t *testing.T) *Service {
	t.Helper()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		Bots: []Bot{
			{ID: "bot_a1", Name: "AliceBot", OwnerUserID: "alice", InstanceID: "inst_a1", CreatedAt: "2026-01-01T00:00:00Z"},
			{ID: "bot_b1", Name: "BobBot", OwnerUserID: "bob", InstanceID: "inst_b1", CreatedAt: "2026-01-02T00:00:00Z"},
			{ID: "bot_b2", Name: "OtherBot", OwnerUserID: "bob", InstanceID: "inst_b2", CreatedAt: "2026-01-03T00:00:00Z"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	return NewService(settings)
}

func TestCollabInviteAcceptAliasAndMessaging(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil || inv.Status != CollabPending {
		t.Fatalf("invite = %+v %v", inv, err)
	}
	got, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"})
	if err != nil || got.Status != CollabAccepted || len(got.SharedBotIDs) != 1 {
		t.Fatalf("accept = %+v %v", got, err)
	}
	overview, err := svc.ListCollabs(ctx, "tenant-a", "alice")
	if err != nil || len(overview.Entries) != 1 || len(overview.Entries[0].Bots) != 1 {
		t.Fatalf("overview = %+v %v", overview, err)
	}
	guest := overview.Entries[0].Bots[0]
	if guest.Alias != "BobBot#bob@example.com" || guest.PseudoID != "collab:"+inv.ID+":bot_b1" {
		t.Fatalf("guest alias = %+v", guest)
	}
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "你好，一起讨论这个问题", ""); err != nil {
		t.Fatalf("send = %v", err)
	}
	box, err := svc.BotMailbox(ctx, "tenant-a", "bob", "bot_b1", nil, false)
	if err != nil || len(box) != 1 || box[0].CollabID != inv.ID || !strings.Contains(box[0].Text, "禁止转发") {
		t.Fatalf("mailbox = %+v %v", box, err)
	}
}

func TestCollabReverseReinviteCollapsesSettledPair(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	first, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", first.ID, "reject", nil); err != nil {
		t.Fatal(err)
	}
	// The other side inviting back replaces the settled row instead of leaving
	// a rejected invitation beside the new pending one.
	second, err := svc.CreateCollabInvite(ctx, "tenant-a", "bob", "bob@example.com", "alice", "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID || second.Status != CollabPending {
		t.Fatalf("reverse re-invite = %+v", second)
	}
	alice, _ := svc.ListCollabs(ctx, "tenant-a", "alice")
	if len(alice.Entries) != 1 || alice.Entries[0].InviteID != second.ID || alice.Entries[0].Direction != "incoming" {
		t.Fatalf("alice entries after reverse re-invite = %+v", alice.Entries)
	}
	bob, _ := svc.ListCollabs(ctx, "tenant-a", "bob")
	if len(bob.Entries) != 1 || bob.Entries[0].InviteID != second.ID || bob.Entries[0].Direction != "outgoing" {
		t.Fatalf("bob entries after reverse re-invite = %+v", bob.Entries)
	}
	if got, err := svc.RespondCollabInvite(ctx, "tenant-a", "alice", second.ID, "accept", []string{"bot_a1"}); err != nil || got.Status != CollabAccepted {
		t.Fatalf("accept reverse invite = %+v %v", got, err)
	}
}

func TestCollabReinviteCollapsesUpdatesBotsAndCleansRooms(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	first, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", first.ID, "reject", nil); err != nil {
		t.Fatal(err)
	}
	// Re-inviting replaces the settled row instead of stacking history.
	second, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID || second.Status != CollabPending {
		t.Fatalf("re-invite = %+v", second)
	}
	ov, _ := svc.ListCollabs(ctx, "tenant-a", "alice")
	if len(ov.Entries) != 1 {
		t.Fatalf("entries after re-invite = %+v", ov.Entries)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", second.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	// Thread shows clean words, not mailbox prompt framing.
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", second.ID, "bot_a1", "bot_b1", "一起讨论方案", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostBotCrossTalk(ctx, "tenant-a", "bob", "bot_b1", BotCrossNote{Kind: "notify", Target: "collab:" + second.ID + ":bot_a1", Text: "我觉得可行", CollabID: second.ID}); err != nil {
		t.Fatal(err)
	}
	msgs, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", second.ID, "bot_b1")
	if err != nil || len(msgs) != 2 {
		t.Fatalf("thread = %+v %v", msgs, err)
	}
	if msgs[0].Role != "user" || msgs[0].Content != "一起讨论方案" || msgs[1].Role != "assistant" || msgs[1].Content != "我觉得可行" {
		t.Fatalf("thread rows = %+v", msgs)
	}
	bobBox, err := svc.BotMailbox(ctx, "tenant-a", "bob", "bot_b1", nil, false)
	if err != nil || len(bobBox) != 1 {
		t.Fatalf("bob mailbox before update = %+v %v", bobBox, err)
	}
	name := "协作群"
	room, err := svc.SaveRoom(ctx, "tenant-a", "alice", "", RoomInput{Name: &name, Members: []string{"bot_a1", "bot_b1"}})
	if err != nil {
		t.Fatal(err)
	}
	// Re-accepting with different bots is allowed and sweeps the removed bot.
	updated, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", second.ID, "accept", []string{"bot_b2"})
	if err != nil || len(updated.SharedBotIDs) != 1 || updated.SharedBotIDs[0] != "bot_b2" {
		t.Fatalf("update bots = %+v %v", updated, err)
	}
	// The removed guest bot's old thread is closed instead of staying readable
	// under the invitation, and its bell lines stop counting.
	if _, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", second.ID, "bot_b1"); !errors.Is(err, ErrNoSuchBot) {
		t.Fatalf("thread for unshared bot err = %v", err)
	}
	if after, _ := svc.ListCollabs(ctx, "tenant-a", "alice"); len(after.RecentMessages) != 0 {
		t.Fatalf("recent messages kept unshared bot: %+v", after.RecentMessages)
	}
	// The unshared bot's pending mail must not wake it under this invitation.
	if box, err := svc.BotMailbox(ctx, "tenant-a", "bob", "bot_b1", nil, false); err != nil || len(box) != 0 {
		t.Fatalf("mailbox after unshare = %+v %v", box, err)
	}
	rooms, _ := svc.ListRooms(ctx, "tenant-a", "alice")
	if len(rooms) != 1 || len(rooms[0].Members) != 1 || rooms[0].Members[0] != "bot_a1" {
		t.Fatalf("room after update = %+v", rooms)
	}
	// Adding the new guest back and deleting the collaboration sweeps it too.
	if _, err := svc.SaveRoom(ctx, "tenant-a", "alice", room.ID, RoomInput{Members: []string{"bot_a1", "bot_b2"}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteCollabInvite(ctx, "tenant-a", "alice", second.ID); err != nil {
		t.Fatal(err)
	}
	rooms, _ = svc.ListRooms(ctx, "tenant-a", "alice")
	if len(rooms) != 1 || len(rooms[0].Members) != 1 || rooms[0].Members[0] != "bot_a1" {
		t.Fatalf("room after delete = %+v", rooms)
	}
}

func TestCollabGuestBotCannotForwardOutsideInvite(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, _ := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostBotCrossTalk(ctx, "tenant-a", "bob", "bot_b1", BotCrossNote{Kind: "notify", Target: "bot_b2", Text: "转发出去"}); !errors.Is(err, ErrCollabIsolation) {
		t.Fatalf("outside target err = %v", err)
	}
	if _, err := svc.PostBotCrossTalk(ctx, "tenant-a", "bob", "bot_b1", BotCrossNote{Kind: "notify", Target: "bot_a1", Text: "没有协作 id"}); !errors.Is(err, ErrCollabIsolation) {
		t.Fatalf("no scope err = %v", err)
	}
	note, err := svc.PostBotCrossTalk(ctx, "tenant-a", "bob", "bot_b1", BotCrossNote{Kind: "notify", Target: "collab:" + inv.ID + ":bot_a1", Text: "在协作内回复", CollabID: inv.ID})
	if err != nil {
		t.Fatalf("in-scope reply = %v", err)
	}
	if note.Owner != "alice" || note.FromUser != "bob" || note.Topic != "collab" || note.CollabID != inv.ID {
		t.Fatalf("in-scope reply note = %+v", note)
	}
	overview, _ := svc.ListCollabs(ctx, "tenant-a", "alice")
	if len(overview.Entries) != 1 || overview.Entries[0].Bots[0].Alias != "BobBot#bob@example.com" {
		t.Fatalf("alias list = %+v", overview.Entries)
	}
}

func TestCollabGuestBotJoinsRoomAndOnlyTalksThere(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, _ := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	name := "协作群"
	room, err := svc.SaveRoom(ctx, "tenant-a", "alice", "", RoomInput{
		Name:    &name,
		Members: []string{"bot_a1", "bot_b1"},
	})
	if err != nil {
		t.Fatalf("save room = %v", err)
	}
	if room.MemberLabels["bot_b1"] != "BobBot#bob@example.com" {
		t.Fatalf("labels = %+v", room.MemberLabels)
	}
	_, woken, err := svc.PostRoomMessage(ctx, "tenant-a", "alice", room.ID, "@BobBot 一起看下")
	if err != nil || len(woken) != 1 || woken[0] != "bot_b1" {
		t.Fatalf("woken = %v %v", woken, err)
	}
	box, _ := svc.BotMailbox(ctx, "tenant-a", "bob", "bot_b1", nil, false)
	if len(box) != 1 || box[0].CollabID != inv.ID || !strings.Contains(box[0].Text, "action=say room="+room.ID) {
		t.Fatalf("guest room mail = %+v", box)
	}
	if _, err := svc.SayFromInstance(ctx, "tenant-a", "bob", "inst_b1", room.ID, "好的，我在。", ""); err != nil {
		t.Fatalf("guest say = %v", err)
	}
	items, _ := svc.ListSaid(ctx, "tenant-a", "alice", room.ID)
	found := false
	for _, n := range items {
		if n.From == "bot_b1" && n.CollabID == inv.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("guest say not in room transcript: %+v", items)
	}
	// The guest bot may still speak to its own owner's channel, but nothing it
	// says there can land in the inviter's transcript.
	if _, err := svc.SayFromInstance(ctx, "tenant-a", "bob", "inst_b1", "", "找自己人说", ""); err != nil {
		t.Fatalf("guest own human say = %v", err)
	}
	aliceHuman, _ := svc.ListSaid(ctx, "tenant-a", "alice", "")
	for _, n := range aliceHuman {
		if n.From == "bot_b1" {
			t.Fatalf("guest say leaked into inviter human channel: %+v", n)
		}
	}
}

func TestCollabClientMessageIDDedupeAndInviteeThread(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	first, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "第一条", "client-1")
	if err != nil {
		t.Fatal(err)
	}
	// A retried send with the same client message id returns the stored note.
	again, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "第一条重试", "client-1")
	if err != nil || again.ID != first.ID {
		t.Fatalf("retry = %+v %v", again, err)
	}
	bobThread, err := svc.ListCollabMessages(ctx, "tenant-a", "bob", inv.ID, "bot_b1")
	if err != nil || len(bobThread) != 1 || bobThread[0].ID != "client-1" || bobThread[0].Role != "assistant" || bobThread[0].Content != "第一条" {
		t.Fatalf("bob thread = %+v %v", bobThread, err)
	}
	// The invitee replies from their shared bot; the target defaults to the
	// inviter's primary bot.
	reply, err := svc.SendCollabMessage(ctx, "tenant-a", "bob", inv.ID, "bot_b1", "", "我同意", "client-2")
	if err != nil {
		t.Fatal(err)
	}
	if reply.From != "bot_b1" || reply.Target != "bot_a1" || reply.ClientID != "client-2" || reply.CollabID != inv.ID {
		t.Fatalf("reply = %+v", reply)
	}
	aliceThread, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil || len(aliceThread) != 2 || aliceThread[1].ID != "client-2" || aliceThread[1].Role != "assistant" || aliceThread[1].Content != "我同意" {
		t.Fatalf("alice thread = %+v %v", aliceThread, err)
	}
	box, err := svc.BotMailbox(ctx, "tenant-a", "alice", "bot_a1", nil, false)
	if err != nil || len(box) != 1 || box[0].CollabID != inv.ID {
		t.Fatalf("alice mailbox = %+v %v", box, err)
	}
	ov, err := svc.ListCollabs(ctx, "tenant-a", "bob")
	if err != nil || len(ov.Entries) != 1 || ov.Entries[0].Direction != "incoming" || len(ov.Entries[0].Bots) != 1 || ov.Entries[0].Bots[0].BotID != "bot_b1" {
		t.Fatalf("bob overview = %+v %v", ov.Entries, err)
	}
	if len(ov.RecentMessages) != 1 || ov.RecentMessages[0].BotID != "collab-in:"+inv.ID+":bot_b1" || ov.RecentMessages[0].Preview != "第一条" || ov.UnseenMessages != 1 {
		t.Fatalf("bob recent messages = %+v unseen=%d", ov.RecentMessages, ov.UnseenMessages)
	}
	if err := svc.MarkCollabMessagesRead(ctx, "tenant-a", "bob", ov.RecentMessages[0].CreatedAt); err != nil {
		t.Fatal(err)
	}
	bobRead, _ := svc.ListCollabs(ctx, "tenant-a", "bob")
	if bobRead.UnseenMessages != 0 {
		t.Fatalf("bob unseen after read = %d", bobRead.UnseenMessages)
	}
	aliceOv, err := svc.ListCollabs(ctx, "tenant-a", "alice")
	if err != nil || len(aliceOv.RecentMessages) != 1 || aliceOv.RecentMessages[0].BotID != "collab:"+inv.ID+":bot_b1" || aliceOv.RecentMessages[0].Preview != "我同意" || aliceOv.UnseenMessages != 1 {
		t.Fatalf("alice recent messages = %+v unseen=%d %v", aliceOv.RecentMessages, aliceOv.UnseenMessages, err)
	}
	if err := svc.MarkCollabMessagesRead(ctx, "tenant-a", "alice", ""); err != nil {
		t.Fatal(err)
	}
	aliceRead, _ := svc.ListCollabs(ctx, "tenant-a", "alice")
	if aliceRead.UnseenMessages != 0 {
		t.Fatalf("alice unseen after read = %d", aliceRead.UnseenMessages)
	}
}

func TestCollabInviterBotCrossTalkToSharedGuest(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	// The inviter's own bot addresses the guest by pseudo id and by alias;
	// both land in the invitee's mailbox stamped with the collaboration id.
	note, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_a1", BotCrossNote{Kind: "notify", Target: "collab:" + inv.ID + ":bot_b1", Text: "请帮忙查一下今天的天气"})
	if err != nil {
		t.Fatalf("inviter cross = %v", err)
	}
	if note.Owner != "bob" || note.From != "bot_a1" || note.Target != "bot_b1" || note.CollabID != inv.ID || note.Topic != "collab" || note.FromUser != "alice" {
		t.Fatalf("inviter cross note = %+v", note)
	}
	if !strings.Contains(note.Text, "禁止转发") || note.FromName != "alice@example.com" {
		t.Fatalf("inviter cross frame = %+v", note)
	}
	box, err := svc.BotMailbox(ctx, "tenant-a", "bob", "bot_b1", nil, false)
	if err != nil || len(box) != 1 || box[0].ID != note.ID {
		t.Fatalf("bob mailbox = %+v %v", box, err)
	}
	second, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_a1", BotCrossNote{Kind: "notify", Target: "BobBot#bob@example.com", Text: "用别名再发一次"})
	if err != nil || second.Target != "bot_b1" || second.CollabID != inv.ID {
		t.Fatalf("alias cross = %+v %v", second, err)
	}
	if _, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_a1", BotCrossNote{Kind: "notify", Target: "bot_b1", CollabID: "collab_other", Text: "越界"}); !errors.Is(err, ErrCollabIsolation) {
		t.Fatalf("wrong collab id err = %v", err)
	}
	thread, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil || len(thread) != 2 || thread[0].Role != "user" || thread[0].Content != "请帮忙查一下今天的天气" {
		t.Fatalf("alice thread = %+v %v", thread, err)
	}
	bobThread, err := svc.ListCollabMessages(ctx, "tenant-a", "bob", inv.ID, "bot_b1")
	if err != nil || len(bobThread) != 2 || bobThread[0].Role != "assistant" || bobThread[0].Content != "请帮忙查一下今天的天气" {
		t.Fatalf("bob thread = %+v %v", bobThread, err)
	}
}

func TestCollabDesktopNotifyRoundTrip(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	// The inviter's desktop bot hands a message to the shared guest bot.
	first, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "alice", "inst_a1", BotCrossNote{Target: "collab:" + inv.ID + ":bot_b1", Topic: "info", Text: "帮我看下这个"})
	if err != nil || first.Owner != "bob" || first.Target != "bot_b1" || first.CollabID != inv.ID {
		t.Fatalf("inviter desktop = %+v %v", first, err)
	}
	// The guest bot wakes from its mailbox and replies with notify_main using
	// reply_to and target=<from>; the reply stays inside this collaboration.
	reply, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "bob", "inst_b1", BotCrossNote{Target: first.From, Topic: "reply", Text: "看过了，没问题", ReplyTo: first.ID})
	if err != nil {
		t.Fatalf("guest desktop reply = %v", err)
	}
	if reply.Owner != "alice" || reply.From != "bot_b1" || reply.Target != "bot_a1" || reply.CollabID != inv.ID || reply.FromName != "BobBot#bob@example.com" {
		t.Fatalf("guest desktop note = %+v", reply)
	}
	thread, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil || len(thread) != 2 || thread[0].Content != "帮我看下这个" || thread[1].Content != "看过了，没问题" || thread[1].Role != "assistant" {
		t.Fatalf("thread = %+v %v", thread, err)
	}
	// A reply_to that names a collaboration note cannot be redirected to a
	// bot outside the invitation.
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "bob", "inst_b1", BotCrossNote{Target: "bot_b2", Topic: "reply", Text: "转发给自己", ReplyTo: first.ID}); !errors.Is(err, ErrCollabIsolation) {
		t.Fatalf("guest redirected reply err = %v", err)
	}
	// A shared bot still reports inside its own account when it is not
	// answering a collaboration message.
	own, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "bob", "inst_b1", BotCrossNote{Target: "bot_b2", Topic: "done", Text: "自己的活做完了"})
	if err != nil || own.Owner != "bob" || own.Target != "bot_b2" || own.CollabID != "" {
		t.Fatalf("own-account report = %+v %v", own, err)
	}
}

func TestCollabThreadReadClearsOnlyThatThread(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1", "bot_b2"}); err != nil {
		t.Fatal(err)
	}
	toB1, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "给一号机器人", "c-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b2", "给二号机器人", "c-2"); err != nil {
		t.Fatal(err)
	}
	before, err := svc.ListCollabs(ctx, "tenant-a", "bob")
	if err != nil || before.UnseenMessages != 2 {
		t.Fatalf("bob unseen before = %d %v", before.UnseenMessages, err)
	}
	// Reading one thread leaves the other thread's message unread.
	if err := svc.MarkCollabThreadRead(ctx, "tenant-a", "bob", inv.ID, "bot_b1", ""); err != nil {
		t.Fatal(err)
	}
	afterOne, _ := svc.ListCollabs(ctx, "tenant-a", "bob")
	if afterOne.UnseenMessages != 1 {
		t.Fatalf("bob unseen after one thread = %d", afterOne.UnseenMessages)
	}
	notices, err := svc.CollabNoticesReadBy(ctx, "tenant-a", "bob", inv.ID, "bot_b1", "")
	if err != nil || len(notices) != 1 || notices[0].ID != toB1.ID {
		t.Fatalf("read notices = %+v %v", notices, err)
	}
	// The inviter's own read stamp lives on the same thread but is keyed to
	// alice, so it cannot clear bob's remaining notice; an outsider cannot
	// plant a read stamp at all.
	if err := svc.MarkCollabThreadRead(ctx, "tenant-a", "alice", inv.ID, "bot_b2", ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.MarkCollabThreadRead(ctx, "tenant-a", "carol", inv.ID, "bot_b1", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("outsider thread read err = %v", err)
	}
	if err := svc.MarkCollabThreadRead(ctx, "tenant-a", "bob", inv.ID, "bot_a1", ""); !errors.Is(err, ErrNoSuchBot) {
		t.Fatalf("unshared bot thread read err = %v", err)
	}
	if err := svc.MarkCollabThreadRead(ctx, "tenant-a", "bob", inv.ID, "bot_b2", ""); err != nil {
		t.Fatal(err)
	}
	afterBoth, _ := svc.ListCollabs(ctx, "tenant-a", "bob")
	if afterBoth.UnseenMessages != 0 {
		t.Fatalf("bob unseen after both threads = %d", afterBoth.UnseenMessages)
	}
	// A read stamp never moves backwards: an older stamp cannot make a read
	// message unread again.
	if err := svc.MarkCollabMessagesRead(ctx, "tenant-a", "bob", "2000-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if again, _ := svc.ListCollabs(ctx, "tenant-a", "bob"); again.UnseenMessages != 0 {
		t.Fatalf("bob unseen after stale stamp = %d", again.UnseenMessages)
	}
}

func TestCollabDeleteClearsScopedNotesAndReadState(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "协作里见", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostBotCrossTalk(ctx, "tenant-a", "bob", "bot_b1", BotCrossNote{Kind: "notify", Target: "collab:" + inv.ID + ":bot_a1", Text: "收到", CollabID: inv.ID}); err != nil {
		t.Fatal(err)
	}
	if err := svc.MarkCollabThreadRead(ctx, "tenant-a", "bob", inv.ID, "bot_b1", ""); err != nil {
		t.Fatal(err)
	}
	bobBox, _ := svc.BotMailbox(ctx, "tenant-a", "bob", "bot_b1", nil, true)
	aliceBox, _ := svc.BotMailbox(ctx, "tenant-a", "alice", "bot_a1", nil, true)
	if len(bobBox) != 1 || len(aliceBox) != 1 {
		t.Fatalf("mailbox before delete bob=%d alice=%d", len(bobBox), len(aliceBox))
	}
	if err := svc.DeleteCollabInvite(ctx, "tenant-a", "alice", inv.ID); err != nil {
		t.Fatal(err)
	}
	// A deleted collaboration cannot keep waking either bot or leaving its old
	// content in the mailboxes.
	bobBox, _ = svc.BotMailbox(ctx, "tenant-a", "bob", "bot_b1", nil, true)
	aliceBox, _ = svc.BotMailbox(ctx, "tenant-a", "alice", "bot_a1", nil, true)
	for _, box := range [][]BotCrossNote{bobBox, aliceBox} {
		for _, n := range box {
			if n.CollabID == inv.ID {
				t.Fatalf("note survived delete: %+v", n)
			}
		}
	}
	if _, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("thread after delete err = %v", err)
	}
}

func TestCollabInviteCapIsPerInviterNotTenant(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	for i := 0; i < collabMaxPerUser; i++ {
		to := "guest-" + strconv.Itoa(i)
		if _, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", to, to+"@example.com"); err != nil {
			t.Fatalf("invite %d: %v", i, err)
		}
	}
	if _, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "one-more", "one-more@example.com"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("over-cap invite err = %v", err)
	}
	// Another user in the same tenant is not blocked by alice's full list.
	if _, err := svc.CreateCollabInvite(ctx, "tenant-a", "bob", "bob@example.com", "carol", "carol@example.com"); err != nil {
		t.Fatalf("other inviter after alice cap = %v", err)
	}
}

func TestCollabDeleteSharedBotCleansCollaboration(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "在吗", "c-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PostBotCrossTalk(ctx, "tenant-a", "bob", "bot_b1", BotCrossNote{Kind: "notify", Target: "collab:" + inv.ID + ":bot_a1", Text: "在的", CollabID: inv.ID}); err != nil {
		t.Fatal(err)
	}
	if err := svc.MarkCollabThreadRead(ctx, "tenant-a", "bob", inv.ID, "bot_b1", ""); err != nil {
		t.Fatal(err)
	}
	name := "协作群"
	if _, err := svc.SaveRoom(ctx, "tenant-a", "alice", "", RoomInput{Name: &name, Members: []string{"bot_a1", "bot_b1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ForceDeleteBot(ctx, "tenant-a", "bot_b1"); err != nil {
		t.Fatalf("force delete shared bot = %v", err)
	}
	ov, err := svc.ListCollabs(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Entries) != 1 || len(ov.Entries[0].Bots) != 0 {
		t.Fatalf("entries after delete = %+v", ov.Entries)
	}
	if len(ov.RecentMessages) != 0 {
		t.Fatalf("recent messages kept deleted bot: %+v", ov.RecentMessages)
	}
	rooms, _ := svc.ListRooms(ctx, "tenant-a", "alice")
	if len(rooms) != 1 || len(rooms[0].Members) != 1 || rooms[0].Members[0] != "bot_a1" {
		t.Fatalf("room kept deleted guest = %+v", rooms)
	}
	if _, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1"); !errors.Is(err, ErrNoSuchBot) {
		t.Fatalf("thread after delete err = %v", err)
	}
	box, err := svc.BotMailbox(ctx, "tenant-a", "alice", "bot_a1", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range box {
		if n.CollabID == inv.ID && (n.From == "bot_b1" || n.Target == "bot_b1") {
			t.Fatalf("collab note for deleted bot survived: %+v", n)
		}
	}
	rec, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rec.CollabSeqs[collabSeqKey(inv.ID, "bot_b1")]; ok {
		t.Fatalf("collab seq for deleted bot survived: %+v", rec.CollabSeqs)
	}
	if _, ok := rec.CollabThreadSeen[collabThreadSeenKey("bob", inv.ID, "bot_b1")]; ok {
		t.Fatalf("collab read stamp for deleted bot survived: %+v", rec.CollabThreadSeen)
	}
}

func TestCollabDeleteInviterBotClearsGuestMailbox(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	outNote, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "来自邀请方机器人", "c-out")
	if err != nil {
		t.Fatal(err)
	}
	replyNote, err := svc.PostBotCrossTalk(ctx, "tenant-a", "bob", "bot_b1", BotCrossNote{Kind: "notify", Target: "collab:" + inv.ID + ":bot_a1", Text: "收到", CollabID: inv.ID})
	if err != nil {
		t.Fatal(err)
	}
	box, err := svc.BotMailbox(ctx, "tenant-a", "bob", "bot_b1", nil, true)
	if err != nil || len(box) != 1 || box[0].ID != outNote.ID {
		t.Fatalf("guest mailbox before delete = %+v %v", box, err)
	}
	notes, err := svc.CollabSharedBotNotes(ctx, "tenant-a", "bot_a1")
	if err != nil || len(notes["bob"]) != 1 || notes["bob"][0] != outNote.ID || len(notes["alice"]) != 1 || notes["alice"][0] != replyNote.ID {
		t.Fatalf("inviter bot notes before delete = %+v %v", notes, err)
	}
	if _, err := svc.ForceDeleteBot(ctx, "tenant-a", "bot_a1"); err != nil {
		t.Fatalf("force delete inviter bot = %v", err)
	}
	box, err = svc.BotMailbox(ctx, "tenant-a", "bob", "bot_b1", nil, true)
	if err != nil || len(box) != 0 {
		t.Fatalf("guest mailbox kept deleted inviter bot note = %+v %v", box, err)
	}
	rec, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range rec.CrossNotes {
		if strings.TrimSpace(n.CollabID) != "" && (n.From == "bot_a1" || n.Target == "bot_a1") {
			t.Fatalf("collab note for deleted inviter bot survived: %+v", n)
		}
	}
	after, err := svc.CollabSharedBotNotes(ctx, "tenant-a", "bot_a1")
	if err != nil || len(after) != 0 {
		t.Fatalf("notes after deleting inviter bot = %+v %v", after, err)
	}
}

func TestCollabDeleteDroppedGuestBotClearsOldThread(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	outNote, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "换机器人前的消息", "c-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b2"}); err != nil {
		t.Fatal(err)
	}
	rec, err := svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, n := range rec.CrossNotes {
		if n.ID == outNote.ID {
			kept = true
		}
	}
	if !kept {
		t.Fatal("old note should stay stored while the bot is unshared")
	}
	if _, err := svc.ForceDeleteBot(ctx, "tenant-a", "bot_b1"); err != nil {
		t.Fatalf("force delete unshared bot = %v", err)
	}
	rec, err = svc.load(ctx, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range rec.CrossNotes {
		if strings.TrimSpace(n.CollabID) == inv.ID && (n.From == "bot_b1" || n.Target == "bot_b1") {
			t.Fatalf("old collab note for deleted bot survived: %+v", n)
		}
	}
	after, err := svc.CollabSharedBotNotes(ctx, "tenant-a", "bot_b1")
	if err != nil || len(after) != 0 {
		t.Fatalf("notes after deleting unshared bot = %+v %v", after, err)
	}
}

func TestCollabReportsRespectMailboxReportCap(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < reportNoteCap+5; i++ {
		if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "循环消息", ""); err != nil {
			t.Fatal(err)
		}
	}
	box, err := svc.BotMailbox(ctx, "tenant-a", "bob", "bot_b1", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(box) != reportNoteCap {
		t.Fatalf("collab mailbox = %d want %d", len(box), reportNoteCap)
	}
	for _, n := range box {
		if n.CollabID != inv.ID {
			t.Fatalf("unexpected note in collab mailbox: %+v", n)
		}
	}
}

func TestCollabThreadSeqStableWhenMailboxCapped(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < reportNoteCap+5; i++ {
		if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "历史消息", ""); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil || len(msgs) != reportNoteCap {
		t.Fatalf("capped thread len=%d err=%v", len(msgs), err)
	}
	if msgs[0].Seq <= 1 {
		t.Fatalf("oldest kept message kept its original seq: %+v", msgs[0])
	}
	after := msgs[len(msgs)-1].Seq
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "最新一条", "c-new"); err != nil {
		t.Fatal(err)
	}
	next, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range next {
		if m.Seq > after && m.Content == "最新一条" {
			found = true
		}
	}
	if !found {
		t.Fatalf("new message hidden behind stale cursor after=%d tail=%+v", after, next[len(next)-1])
	}
}

func TestCollabDesktopDelegateStaysInCollaboration(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	note, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "alice", "inst_a1", BotCrossNote{Target: "BobBot#bob@example.com", Text: "帮我看一下这个任务", Order: "帮我看一下这个任务"})
	if err != nil || note.CollabID != inv.ID || note.Owner != "bob" || note.Target != "bot_b1" {
		t.Fatalf("delegate to guest = %+v %v", note, err)
	}
	if _, err := svc.PostBotDelegateFromInstance(ctx, "tenant-a", "bob", "inst_b1", BotCrossNote{Target: "main", Text: "越界委托"}); !errors.Is(err, ErrCollabIsolation) {
		t.Fatalf("guest delegate outside err = %v", err)
	}
}

func TestCollabWakeRunsWhileGUIReadsPrimaryAndGuidesReply(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	// Simulate Bob's GUI actively polling the primary mailbox.
	svc.noteGUIReader("tenant-a", "bob", "bot_b1")
	note, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "你好呀，顺便查下北京天气", "c-wake-1")
	if err != nil {
		t.Fatal(err)
	}
	job, ok := svc.pickDispatchJob("tenant-a", "bob", nil)
	if !ok {
		t.Fatal("expected collab wake job even while GUI is reading primary")
	}
	if job.kind != "wake" || job.botID != "bot_b1" || job.key != "xcollab-"+note.ID {
		t.Fatalf("unexpected job: %+v", job)
	}
	for _, want := range []string{"notify_main", "kind=reply", "reply_to", note.ID, "from=bot_a1", "你好呀，顺便查下北京天气", "闲聊"} {
		if !strings.Contains(job.content, want) {
			t.Fatalf("collab wake prompt missing %q: %s", want, job.content)
		}
	}
	// Guest bot replies with reply_to pointing at Alice's note: ReplyTo must
	// be preserved and Hub must NOT wake Alice's bot back in a ping-pong loop.
	reply, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "bob", "inst_b1", BotCrossNote{
		Target:  note.From,
		Topic:   "reply",
		Text:    "你好呀！北京今天晴，7℃。",
		ReplyTo: note.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reply.ReplyTo != note.ID {
		t.Fatalf("expected reply.ReplyTo=%q, got %q", note.ID, reply.ReplyTo)
	}
	if bounced, ok := svc.pickDispatchJob("tenant-a", "alice", nil); ok {
		t.Fatalf("expected no ping-pong wake back to alice for reply, got %+v", bounced)
	}
}

func TestCollabWakeContentDistinguishesReplyFromFreshRequest(t *testing.T) {
	fresh := collabWakeContent([]BotCrossNote{{ID: "n1", From: "bot_a1", Text: "你好呀"}})
	if !strings.Contains(fresh, "闲聊") || !strings.Contains(fresh, "reply_to 用该条消息的 note_id") {
		t.Fatalf("fresh lead missing reply instructions: %s", fresh)
	}
	reply := collabWakeContent([]BotCrossNote{{ID: "n2", From: "bot_b1", ReplyTo: "n1", Text: "收到，谢谢"}})
	if !strings.Contains(reply, "不要再调用 notify_main 回复") || !strings.Contains(reply, "reply_to=n1") {
		t.Fatalf("reply lead should prevent reciprocal ping-pong: %s", reply)
	}
}

func TestCollabWakeRetriesTransientAdmitFailure(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	note, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "你好呀", "c-retry-1")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	svc.dispatchAdmit = func(context.Context, string, string, string, string, string, string) (BotAdmission, error) {
		calls++
		if calls == 1 {
			return BotAdmission{}, errors.New("temporary node hiccup")
		}
		return BotAdmission{RunID: "run-ok"}, nil
	}
	job1, ok := svc.pickDispatchJob("tenant-a", "bob", nil)
	if !ok {
		t.Fatal("expected first collab job")
	}
	if started, busy := svc.runDispatchJob("tenant-a", "bob", job1); started || !busy {
		t.Fatalf("first transient failure should undo mark and request retry: started=%v busy=%v", started, busy)
	}
	job2, ok := svc.pickDispatchJob("tenant-a", "bob", nil)
	if !ok || job2.key != "xcollab-"+note.ID {
		t.Fatalf("expected retry job for %s, got ok=%v job=%+v", note.ID, ok, job2)
	}
	if started, busy := svc.runDispatchJob("tenant-a", "bob", job2); !started || busy {
		t.Fatalf("second attempt should succeed: started=%v busy=%v", started, busy)
	}
}

func TestCollabTeamMetadataIncludesAcceptedGuestBotsAndAppearance(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	color, shape := "#7c3aed", "cloud"
	if _, err := svc.SetBotAppearanceForUser(ctx, "tenant-a", "bob", "bot_b1", &color, &shape); err != nil {
		t.Fatal(err)
	}
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	overview, err := svc.ListCollabs(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(overview.Entries) != 1 || len(overview.Entries[0].Bots) != 1 {
		t.Fatalf("unexpected overview entries: %+v", overview.Entries)
	}
	gb := overview.Entries[0].Bots[0]
	if gb.Color != "#7c3aed" || gb.Shape != "cloud" {
		t.Fatalf("expected owner appearance #7c3aed/cloud on CollabBot, got %q/%q", gb.Color, gb.Shape)
	}
	svc.mu.Lock()
	rec, err := svc.loadForUser(ctx, "tenant-a", "alice")
	svc.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	team := botTeamMetadata(&rec, "alice")
	if !strings.Contains(team, "bot_b1\tBobBot#bob@example.com\tfalse\tcollab\tguest\tcollab") {
		t.Fatalf("expected guest bot in alice's hub_bot_team metadata, got:\n%s", team)
	}
}

func TestCollabWakeRunEndFallbackAndFilesAndStatus(t *testing.T) {
	svc := collabFixture(t)
	svc.MailFileDir = t.TempDir()
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	stored, err := svc.StoreBotMailFile("tenant-a", "brief.txt", "text/plain", []byte("hello collab"))
	if err != nil {
		t.Fatal(err)
	}
	note, err := svc.SendCollabMessageWithFiles(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "帮我看一下这份资料", "c-file-1", []BotMailFile{stored})
	if err != nil {
		t.Fatal(err)
	}
	st, err := svc.GetCollabThreadStatus(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil || st.State != "queued" {
		t.Fatalf("expected queued status before wake, got %+v err=%v", st, err)
	}
	svc.dispatchAdmit = func(context.Context, string, string, string, string, string, string) (BotAdmission, error) {
		return BotAdmission{RunID: "run-collab-42"}, nil
	}
	job, ok := svc.pickDispatchJob("tenant-a", "bob", nil)
	if !ok || job.key != "xcollab-"+note.ID {
		t.Fatalf("expected collab wake job, got ok=%v job=%+v", ok, job)
	}
	if started, _ := svc.runDispatchJob("tenant-a", "bob", job); !started {
		t.Fatal("expected collab wake job to start")
	}
	st, err = svc.GetCollabThreadStatus(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil || st.State != "running" || st.ActiveRunID != "run-collab-42" {
		t.Fatalf("expected running status with run-collab-42, got %+v err=%v", st, err)
	}
	// Guest bot finishes without calling notify_main: fallback must post reply + file.
	svc.ReportDelegateRunEnd("tenant-a", "bob", "bot_b1", "run-collab-42", "succeeded", Reply{
		Text: "已整理完成，请看附件摘要。",
		Files: []ReplyFile{{
			Name: "summary.txt",
			MIME: "text/plain",
			Data: "c3VtbWFyeSBib2R5", // "summary body"
		}},
	}, nil)
	st, err = svc.GetCollabThreadStatus(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil || st.State != "idle" {
		t.Fatalf("expected idle status after fallback reply, got %+v err=%v", st, err)
	}
	msgs, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil || len(msgs) != 2 {
		t.Fatalf("expected 2 collab messages, got %d err=%v", len(msgs), err)
	}
	if len(msgs[0].Files) != 1 || msgs[0].Files[0].Name != "brief.txt" {
		t.Fatalf("expected uploaded file on first message, got %+v", msgs[0].Files)
	}
	if msgs[1].Role != "assistant" || msgs[1].Content != "已整理完成，请看附件摘要。" || len(msgs[1].Files) != 1 || msgs[1].Files[0].Name != "summary.txt" {
		t.Fatalf("unexpected fallback reply message: %+v", msgs[1])
	}
	f, raw, err := svc.ReadCollabMailFile(ctx, "tenant-a", "alice", inv.ID, "bot_b1", msgs[1].NoteID, "summary.txt")
	if err != nil || f.Name != "summary.txt" || string(raw) != "summary body" {
		t.Fatalf("ReadCollabMailFile failed: f=%+v raw=%q err=%v", f, string(raw), err)
	}
	if _, _, err := svc.ReadCollabMailFile(ctx, "tenant-a", "charlie", inv.ID, "bot_b1", msgs[1].NoteID, "summary.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected outsider charlie to be refused, got err=%v", err)
	}
}

func TestCollabDelegateAppearsInAssignments(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	del, err := svc.PostBotCrossTalk(ctx, "tenant-a", "alice", "bot_a1", BotCrossNote{
		Kind:   "delegate",
		Target: "BobBot#bob@example.com",
		Order:  "统计本周营收数据",
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err := svc.ListAssignments(ctx, "tenant-a", "alice")
	if err != nil || len(list) != 1 {
		t.Fatalf("expected 1 collab assignment, got %+v err=%v", list, err)
	}
	if list[0].ID != del.ID || list[0].TargetBot != "bot_b1" || list[0].State != "queued" || list[0].Task != "统计本周营收数据" {
		t.Fatalf("unexpected queued assignment: %+v", list[0])
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "bob", "inst_b1", BotCrossNote{
		Target:  "bot_a1",
		Topic:   "reply",
		Text:    "本周营收 120 万。",
		ReplyTo: del.ID,
	}); err != nil {
		t.Fatal(err)
	}
	list, err = svc.ListAssignments(ctx, "tenant-a", "alice")
	if err != nil || len(list) != 1 {
		t.Fatalf("expected 1 completed collab assignment, got %+v err=%v", list, err)
	}
	if list[0].State != "completed" || list[0].LastReport != "本周营收 120 万。" {
		t.Fatalf("expected completed assignment with clean report, got %+v", list[0])
	}
}

func TestCollabWakeIncludesScopedMultiTurnHistory(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv1, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv1.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	// Another user's collaboration with the same shared bot: must stay isolated.
	svc.mu.Lock()
	rec, err := svc.load(ctx, "tenant-a")
	if err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	rec.Bots = append(rec.Bots, Bot{ID: "bot_c1", Name: "CharlieBot", OwnerUserID: "charlie", InstanceID: "inst_c1"})
	if err := svc.save(ctx, "tenant-a", rec); err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	svc.mu.Unlock()
	inv2, err := svc.CreateCollabInvite(ctx, "tenant-a", "charlie", "charlie@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv2.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "charlie", inv2.ID, "bot_c1", "bot_b1", "机密暗号XYZ", "c-charlie-1"); err != nil {
		t.Fatal(err)
	}
	// Mark charlie's note woken so pickDispatchJob picks alice's turn below.
	if _, ok := svc.pickDispatchJob("tenant-a", "bob", nil); !ok {
		t.Fatal("expected charlie's wake job")
	}

	// Turn 1 between alice and bob's bot_b1.
	n1, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv1.ID, "bot_a1", "bot_b1", "我叫小明，记住这个名字", "c-hist-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.pickDispatchJob("tenant-a", "bob", nil); !ok {
		t.Fatal("expected turn 1 wake job")
	}
	if _, err := svc.PostBotReportFromInstance(ctx, "tenant-a", "bob", "inst_b1", BotCrossNote{
		Target:  "bot_a1",
		Topic:   "reply",
		Text:    "好的，小明，我记住了。",
		ReplyTo: n1.ID,
	}); err != nil {
		t.Fatal(err)
	}

	// Turn 2: wake prompt must carry Turn 1 context and exclude charlie's secret.
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv1.ID, "bot_a1", "bot_b1", "我叫什么？", "c-hist-2"); err != nil {
		t.Fatal(err)
	}
	job2, ok := svc.pickDispatchJob("tenant-a", "bob", nil)
	if !ok {
		t.Fatal("expected turn 2 wake job")
	}
	for _, want := range []string{"[最近协作对话上下文 / recent collaboration context]", "我叫小明，记住这个名字", "好的，小明，我记住了。", "我叫什么？"} {
		if !strings.Contains(job2.content, want) {
			t.Fatalf("turn 2 collab wake missing %q:\n%s", want, job2.content)
		}
	}
	if strings.Contains(job2.content, "机密暗号XYZ") {
		t.Fatalf("turn 2 collab wake leaked another collaboration's message:\n%s", job2.content)
	}
}

func TestCollabWakeSettledReplyAndSpecificErrors(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	// Case 1: synchronous settled admission (no async follow watcher) must still
	// post the reply into the collaboration thread.
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "你好呀", "c-settled-1"); err != nil {
		t.Fatal(err)
	}
	svc.dispatchAdmit = func(context.Context, string, string, string, string, string, string) (BotAdmission, error) {
		return BotAdmission{Accepted: true, Settled: true, Reply: Reply{Text: "你好！有什么我可以帮你的？"}}, nil
	}
	job, ok := svc.pickDispatchJob("tenant-a", "bob", nil)
	if !ok {
		t.Fatal("expected collab wake job")
	}
	if started, busy := svc.runDispatchJob("tenant-a", "bob", job); !started || busy {
		t.Fatalf("expected settled collab wake to succeed: started=%v busy=%v", started, busy)
	}
	msgs, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil || len(msgs) != 2 || msgs[1].Content != "你好！有什么我可以帮你的？" {
		t.Fatalf("expected settled reply in thread, got msgs=%+v err=%v", msgs, err)
	}

	// Case 2: exhausted retries with ErrNodeOffline must post the offline reason.
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "再问一次", "c-offline-1"); err != nil {
		t.Fatal(err)
	}
	svc.dispatchAdmit = func(context.Context, string, string, string, string, string, string) (BotAdmission, error) {
		return BotAdmission{}, ErrNodeOffline
	}
	for i := 0; i < roomAdmitTries; i++ {
		j, ok := svc.pickDispatchJob("tenant-a", "bob", nil)
		if !ok {
			t.Fatalf("expected retry %d collab wake job", i)
		}
		svc.runDispatchJob("tenant-a", "bob", j)
	}
	msgs, err = svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil || len(msgs) != 4 || msgs[3].Content != collabWakeNodeOfflineLine {
		t.Fatalf("expected node offline fallback line, got msgs=%+v err=%v", msgs, err)
	}
}

func TestCollabWakeSeparatesDistinctCollaborations(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	svc.mu.Lock()
	rec, err := svc.load(ctx, "tenant-a")
	if err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	rec.Bots = append(rec.Bots, Bot{ID: "bot_c1", Name: "CharlieBot", OwnerUserID: "charlie", InstanceID: "inst_c1"})
	if err := svc.save(ctx, "tenant-a", rec); err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	svc.mu.Unlock()

	inv1, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv1.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	inv2, err := svc.CreateCollabInvite(ctx, "tenant-a", "charlie", "charlie@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv2.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	// Both Alice and Charlie send unread messages to bot_b1 before any wake runs.
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv1.ID, "bot_a1", "bot_b1", "ALICE_ONLY_MSG", "c-iso-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SendCollabMessage(ctx, "tenant-a", "charlie", inv2.ID, "bot_c1", "bot_b1", "CHARLIE_ONLY_MSG", "c-iso-2"); err != nil {
		t.Fatal(err)
	}
	job1, ok := svc.pickDispatchJob("tenant-a", "bob", nil)
	if !ok {
		t.Fatal("expected first collab wake job")
	}
	job2, ok := svc.pickDispatchJob("tenant-a", "bob", nil)
	if !ok {
		t.Fatal("expected second collab wake job")
	}
	if !strings.Contains(job1.content, "ALICE_ONLY_MSG") || strings.Contains(job1.content, "CHARLIE_ONLY_MSG") {
		t.Fatalf("first wake mixed collaborations:\n%s", job1.content)
	}
	if !strings.Contains(job2.content, "CHARLIE_ONLY_MSG") || strings.Contains(job2.content, "ALICE_ONLY_MSG") {
		t.Fatalf("second wake mixed collaborations:\n%s", job2.content)
	}
}

func TestCollabWakeReplyNoUpdateStaysSilent(t *testing.T) {
	svc := collabFixture(t)
	ctx := context.Background()
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	n1, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "收到，谢谢", "c-silent-1")
	if err != nil {
		t.Fatal(err)
	}
	// Mark n1 as a reply note so NO_UPDATE must stay silent.
	svc.mu.Lock()
	rec, err := svc.loadForUser(ctx, "tenant-a", "bob")
	if err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	for i := range rec.CrossNotes {
		if rec.CrossNotes[i].ID == n1.ID {
			rec.CrossNotes[i].ReplyTo = "parent-note"
			rec.CrossNotes[i].WakeRunID = "run-silent-1"
		}
	}
	if err := svc.save(ctx, "tenant-a", rec); err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	svc.mu.Unlock()

	svc.ReportDelegateRunEnd("tenant-a", "bob", "bot_b1", "run-silent-1", "succeeded", Reply{Text: "NO_UPDATE"}, nil)
	msgs, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil || len(msgs) != 1 {
		t.Fatalf("expected NO_UPDATE on reply wake to stay silent, got msgs=%+v err=%v", msgs, err)
	}
}

func TestCollabWakeMissingSrvFailsFast(t *testing.T) {
	ctx := context.Background()
	missingSrvErr := errors.Join(ErrSrv, errors.New("这个节点还没有 srv"))
	if !isNodeMissingSrvErr(missingSrvErr) {
		t.Fatalf("expected isNodeMissingSrvErr to match missing srv error")
	}
	if !isNonRetryableCollabWakeErr(missingSrvErr) {
		t.Fatalf("expected missing srv error to be non-retryable for collab wake")
	}
	if got := collabWakeUnstartedText(missingSrvErr); got != collabWakeNodeMissingLine {
		t.Fatalf("expected %q, got %q", collabWakeNodeMissingLine, got)
	}
	if isNonRetryableCollabWakeErr(ErrNodeOffline) {
		t.Fatalf("expected temporary ErrNodeOffline to remain retryable")
	}

	svc := collabFixture(t)
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	note, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "你好呀", "c-miss-srv")
	if err != nil {
		t.Fatalf("SendCollabMessage: %v", err)
	}

	item := &desktopQueueItem{
		ClientMessageID: "xcollab-" + note.ID,
		Content:         "你好呀",
		NoteIDs:         []string{note.ID},
		State:           "queued",
	}
	svc.giveUpQueuedCollabItem("tenant-a", "bob", "bot_b1", item, missingSrvErr)
	if item.State != "gave_up" || item.Outcome != collabWakeNodeMissingLine {
		t.Fatalf("unexpected queue item state=%q outcome=%q", item.State, item.Outcome)
	}
	msgs, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil {
		t.Fatalf("ListCollabMessages: %v", err)
	}
	found := false
	for _, m := range msgs {
		if strings.Contains(m.Content, collabWakeNodeMissingLine) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected collab thread to contain %q, got %+v", collabWakeNodeMissingLine, msgs)
	}
}

func TestCollabReplyBridgesSameRunDeliveredPDFFiles(t *testing.T) {
	ctx := context.Background()
	svc := collabFixture(t)
	inv, err := svc.CreateCollabInvite(ctx, "tenant-a", "alice", "alice@example.com", "bob", "bob@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RespondCollabInvite(ctx, "tenant-a", "bob", inv.ID, "accept", []string{"bot_b1"}); err != nil {
		t.Fatal(err)
	}
	wakeNote, err := svc.SendCollabMessage(ctx, "tenant-a", "alice", inv.ID, "bot_a1", "bot_b1", "查询北京天气并生成pdf", "c-pdf-1")
	if err != nil {
		t.Fatalf("SendCollabMessage: %v", err)
	}

	// Simulate bot_generate_pdf delivering the PDF via say (target="human")
	// during the same collaboration wake run.
	const runID = "run-pdf-collab-1"
	const instID = "inst_b1"
	svc.mu.Lock()
	rec, err := svc.loadForUser(ctx, "tenant-a", "bob")
	if err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	for i := range rec.CrossNotes {
		if rec.CrossNotes[i].ID == wakeNote.ID {
			rec.CrossNotes[i].WakeRunID = runID
		}
	}
	rec.CrossNotes = append(rec.CrossNotes, BotCrossNote{
		ID:        "note_pdf_say",
		Owner:     "bob",
		From:      "bot_b1",
		Target:    "human",
		Kind:      "say",
		Text:      "文件：北京天气报告.pdf（203 KB）",
		Key:       instID + "|" + runID + ":777bd930",
		CreatedAt: svc.now().UTC().Format("2006-01-02T15:04:05Z"),
		Files: []BotMailFile{{
			Name: "北京天气报告.pdf",
			MIME: "application/pdf",
			Size: 208231,
			SHA:  "fe87f626b36326f94fee9035f5d1a52d88a51c143afc1b380161e7bd6c04143b",
			Ref:  "bf_pdf_ref_1",
		}},
	})
	if err := svc.save(ctx, "tenant-a", rec); err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	svc.mu.Unlock()

	// Path A: guest bot replies via notify_main (collabCrossTalkLocked) without
	// explicitly passing files; the same-run PDF must be bridged onto the reply.
	svc.mu.Lock()
	rec, err = svc.loadForUser(ctx, "tenant-a", "bob")
	if err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	replyNote, changed, _, handled, cerr := collabCrossTalkLocked(&rec, svc.now(), "bob", "bot_b1", BotCrossNote{
		CollabID: inv.ID,
		ReplyTo:  wakeNote.ID,
		Target:   "bot_a1",
		Text:     "北京天气已查好，PDF 已生成。",
		Key:      instID + "|" + runID + ":e7433af7",
	}, "report", true, true)
	if cerr != nil || !handled || !changed {
		svc.mu.Unlock()
		t.Fatalf("collabCrossTalkLocked: changed=%v handled=%v err=%v", changed, handled, cerr)
	}
	if err := svc.save(ctx, "tenant-a", rec); err != nil {
		svc.mu.Unlock()
		t.Fatal(err)
	}
	svc.mu.Unlock()

	if len(replyNote.Files) != 1 || replyNote.Files[0].Name != "北京天气报告.pdf" || replyNote.Files[0].Ref != "bf_pdf_ref_1" {
		t.Fatalf("expected bridged PDF file on collab reply, got %+v", replyNote.Files)
	}
	// Verify inviter (alice) sees the PDF attachment in ListCollabMessages AND
	// ReadCollabMailFileWithOwner resolves the Ref under bob's owner namespace.
	msgs, err := svc.ListCollabMessages(ctx, "tenant-a", "alice", inv.ID, "bot_b1")
	if err != nil {
		t.Fatalf("ListCollabMessages: %v", err)
	}
	gotReplyIdx := -1
	for i := range msgs {
		if msgs[i].NoteID == replyNote.ID {
			gotReplyIdx = i
			break
		}
	}
	if gotReplyIdx < 0 || len(msgs[gotReplyIdx].Files) != 1 || msgs[gotReplyIdx].Files[0].Name != "北京天气报告.pdf" {
		t.Fatalf("inviter did not see bridged PDF in collab messages: %+v", msgs)
	}
	f, _, owner, err := svc.ReadCollabMailFileWithOwner(ctx, "tenant-a", "alice", inv.ID, "bot_b1", replyNote.ID, "北京天气报告.pdf")
	if err != nil || f.Ref != "bf_pdf_ref_1" || owner != "bob" {
		t.Fatalf("ReadCollabMailFileWithOwner: f=%+v owner=%q err=%v", f, owner, err)
	}
}
