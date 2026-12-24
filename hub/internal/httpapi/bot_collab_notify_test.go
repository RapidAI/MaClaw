package httpapi

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/notification"
)

func TestBotCollabMessageNotifiesRecipientOnce(t *testing.T) {
	svc := newCompanionGroupNotificationService(t)
	n := &botCollabNotifier{svc: svc}
	note := botmgmt.BotCrossNote{
		ID: "note-1", Owner: "bob", From: "bot_a1", Target: "bot_b1",
		Topic: "collab", CollabID: "inv-1", FromUser: "alice", FromName: "alice@example.com",
		Text: "[协作消息 / collaboration] 来自 alice@example.com：你好 bob\n（安全规则：只允许在本协作内回复）",
	}
	ctx := context.Background()
	first := n.notifyMessage(ctx, note)
	if first == "" {
		t.Fatal("no notification id")
	}
	if again := n.notifyMessage(ctx, note); again != first {
		t.Fatalf("retry id = %q want %q", again, first)
	}
	found, err := svc.FindBySource(ctx, notification.SourceBotCollabMessage, "note-1:bob")
	if err != nil || found == nil {
		t.Fatalf("find = %+v %v", found, err)
	}
	if found.Title != "协作消息" {
		t.Fatalf("title = %q", found.Title)
	}
	if !strings.Contains(found.Content, "alice@example.com 在协作中发来消息：你好 bob") || strings.Contains(found.Content, "安全规则") {
		t.Fatalf("content = %q", found.Content)
	}
	if len(found.AudienceIDs) != 1 || found.AudienceIDs[0] != "bob" {
		t.Fatalf("audience = %+v", found.AudienceIDs)
	}
	if n.notifyMessage(ctx, botmgmt.BotCrossNote{ID: "x", Owner: "bob", CollabID: "inv-1", FromUser: "bob"}) != "" {
		t.Fatal("self message notified")
	}
}

func TestBotCollabSettleMessagesRevokesOnlyPublished(t *testing.T) {
	svc := newCompanionGroupNotificationService(t)
	n := &botCollabNotifier{svc: svc}
	ctx := context.Background()
	mk := func(id string) botmgmt.BotCrossNote {
		return botmgmt.BotCrossNote{
			ID: id, Owner: "bob", From: "bot_a1", Target: "bot_b1",
			Topic: "collab", CollabID: "inv-1", FromUser: "alice", FromName: "alice@example.com",
			Text: "[协作消息 / collaboration] 来自 alice@example.com：你好\n（安全规则：只允许在本协作内回复）",
		}
	}
	for _, id := range []string{"note-a", "note-b", "note-c"} {
		if nid := n.notifyMessage(ctx, mk(id)); nid == "" {
			t.Fatalf("no notification for %s", id)
		}
	}
	n.settleMessages(ctx, []string{"note-a", "note-b"}, "bob")
	for _, tc := range []struct {
		id   string
		want notification.Status
	}{
		{"note-a", notification.StatusRevoked},
		{"note-b", notification.StatusRevoked},
		{"note-c", notification.StatusPublished},
	} {
		got, err := svc.FindBySource(ctx, notification.SourceBotCollabMessage, tc.id+":bob")
		if err != nil || got == nil || got.Status != tc.want {
			t.Fatalf("%s = %+v %v want %s", tc.id, got, err, tc.want)
		}
	}
	// Settling an already settled batch is a no-op.
	if err := svc.RevokePublishedBySource(ctx, notification.SourceBotCollabMessage, []string{"note-a:bob"}); err != nil {
		t.Fatalf("repeat settle err = %v", err)
	}
}

func TestBotCollabInviteAndResultNotificationsAreIdempotent(t *testing.T) {
	svc := newCompanionGroupNotificationService(t)
	n := &botCollabNotifier{svc: svc}
	ctx := context.Background()
	accepted := botmgmt.CollabInvite{
		ID: "inv-acc", FromUserID: "alice", FromContact: "alice@example.com",
		ToUserID: "bob", ToContact: "bob@example.com",
		Status: botmgmt.CollabAccepted, SharedBotIDs: []string{"bot_b1"},
	}
	if id := n.notifyInvite(ctx, accepted); id != "" {
		t.Fatalf("accepted invite raised an invite notice: %q", id)
	}
	if got, err := svc.FindBySource(ctx, notification.SourceBotCollabInvite, "inv-acc:bob"); err != nil || got != nil {
		t.Fatalf("stored accepted invite notice = %+v %v", got, err)
	}
	pending := accepted
	pending.ID = "inv-pending"
	pending.Status = botmgmt.CollabPending
	first := n.notifyInvite(ctx, pending)
	if first == "" {
		t.Fatal("pending invite did not notify")
	}
	if second := n.notifyInvite(ctx, pending); second != first {
		t.Fatalf("pending invite re-notified: %q vs %q", second, first)
	}
	n.notifyResult(ctx, accepted)
	before, err := svc.FindBySource(ctx, notification.SourceBotCollabResult, "inv-acc:alice:accepted")
	if err != nil || before == nil {
		t.Fatalf("result notice missing: %+v %v", before, err)
	}
	// A stale repeated "reject"/"ignore" on an already accepted invite returns
	// the accepted row; it must not raise a second accepted result notice.
	n.notifyResult(ctx, accepted)
	after, err := svc.FindBySource(ctx, notification.SourceBotCollabResult, "inv-acc:alice:accepted")
	if err != nil || after == nil || after.ID != before.ID {
		t.Fatalf("result notice duplicated: before=%+v after=%+v err=%v", before, after, err)
	}
	// Deleting or replacing the invitation settles its decision notice so the
	// inviter's bell does not keep a stale result row.
	n.settleResult(ctx, accepted)
	if gone, err := svc.FindBySource(ctx, notification.SourceBotCollabResult, "inv-acc:alice:accepted"); err != nil || gone != nil {
		t.Fatalf("settled result notice = %+v %v", gone, err)
	}
}

func TestBotCollabResultNoticeUsesAliasesAndRefreshesOnChange(t *testing.T) {
	svc := newCompanionGroupNotificationService(t)
	n := &botCollabNotifier{svc: svc}
	ctx := context.Background()
	inv := botmgmt.CollabInvite{
		ID: "inv-lbl", FromUserID: "alice", FromContact: "alice@example.com",
		ToUserID: "bob", ToContact: "bob@example.com",
		Status: botmgmt.CollabAccepted, SharedBotIDs: []string{"bot_b1"},
	}
	n.notifyResult(ctx, inv, "BobBot#bob@example.com")
	first, err := svc.FindBySource(ctx, notification.SourceBotCollabResult, "inv-lbl:alice:accepted")
	if err != nil || first == nil {
		t.Fatalf("result notice missing: %+v %v", first, err)
	}
	if !strings.Contains(first.Content, "BobBot#bob@example.com") || strings.Contains(first.Content, "bot_b1") {
		t.Fatalf("result content = %q", first.Content)
	}
	// Repeating the same decision with the same selection stays idempotent.
	n.notifyResult(ctx, inv, "BobBot#bob@example.com")
	again, err := svc.FindBySource(ctx, notification.SourceBotCollabResult, "inv-lbl:alice:accepted")
	if err != nil || again == nil || again.ID != first.ID {
		t.Fatalf("same result re-notified: before=%+v after=%+v err=%v", first, again, err)
	}
	// Re-accepting with a different bot list refreshes the published notice
	// instead of leaving the first selection's copy in the bell.
	changed := inv
	changed.SharedBotIDs = []string{"bot_b2"}
	n.notifyResult(ctx, changed, "OtherBot#bob@example.com")
	updated, err := svc.FindBySource(ctx, notification.SourceBotCollabResult, "inv-lbl:alice:accepted")
	if err != nil || updated == nil || updated.Status != notification.StatusPublished {
		t.Fatalf("updated result notice = %+v %v", updated, err)
	}
	if updated.ID == first.ID || !strings.Contains(updated.Content, "OtherBot#bob@example.com") || strings.Contains(updated.Content, "BobBot") {
		t.Fatalf("stale result content: %+v (old id %s)", updated, first.ID)
	}
}

func TestBotCollabSettledMessageIsNotReNotified(t *testing.T) {
	svc := newCompanionGroupNotificationService(t)
	n := &botCollabNotifier{svc: svc}
	note := botmgmt.BotCrossNote{
		ID: "note-2", Owner: "bob", From: "bot_a1", Target: "bot_b1",
		Topic: "collab", CollabID: "inv-1", FromUser: "alice", FromName: "alice@example.com",
		Text: "[协作消息 / collaboration] 来自 alice@example.com：你好\n（安全规则：只允许在本协作内回复）",
	}
	ctx := context.Background()
	if id := n.notifyMessage(ctx, note); id == "" {
		t.Fatal("no notification id")
	}
	n.settleMessage(ctx, note.ID, "bob")
	settled, err := svc.FindBySource(ctx, notification.SourceBotCollabMessage, "note-2:bob")
	if err != nil || settled == nil || settled.Status != notification.StatusRevoked {
		t.Fatalf("settled = %+v %v", settled, err)
	}
	// A retried send for a message the recipient already read must not ring
	// the bell again.
	if again := n.notifyMessage(ctx, note); again != "" {
		t.Fatalf("settled message re-notified: %q", again)
	}
}
