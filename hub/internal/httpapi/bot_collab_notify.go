package httpapi

import (
	"context"
	"log"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/notification"
)

// Friendly-user collaboration notices ride the Hub notification system for the
// same reason reading-group invitations do: the invitee's GUI bell receives
// them online (pushed over the machine WebSocket) and offline (pulled on the
// next connect). The collaboration list stays the source of truth; settling an
// invitation revokes the notice.

type botCollabNotifier struct {
	identity *auth.IdentityService
	svc      *notification.Service
}

var botCollabNotifierState struct {
	sync.RWMutex
	value *botCollabNotifier
}

func ConfigureBotCollabNotifier(identity *auth.IdentityService, svc *notification.Service) {
	botCollabNotifierState.Lock()
	defer botCollabNotifierState.Unlock()
	if identity == nil || svc == nil {
		botCollabNotifierState.value = nil
		return
	}
	botCollabNotifierState.value = &botCollabNotifier{identity: identity, svc: svc}
}

func botCollabNotifierFor() *botCollabNotifier {
	botCollabNotifierState.RLock()
	defer botCollabNotifierState.RUnlock()
	return botCollabNotifierState.value
}

func (n *botCollabNotifier) notifyInvite(ctx context.Context, inv botmgmt.CollabInvite) string {
	if n == nil || n.svc == nil || inv.ID == "" || inv.ToUserID == "" {
		return ""
	}
	// Creating an invitation that already exists returns the stored row; an
	// accepted collaboration must not raise a pending-looking invite again.
	if inv.Status != botmgmt.CollabPending {
		return ""
	}
	sourceID := inv.ID + ":" + inv.ToUserID
	if existing, err := n.svc.FindBySource(ctx, notification.SourceBotCollabInvite, sourceID); err == nil && existing != nil {
		if existing.Status == notification.StatusPublished {
			return existing.ID
		}
		_ = n.svc.DeleteNotification(ctx, existing.ID)
	}
	from := strings.TrimSpace(inv.FromContact)
	if from == "" {
		from = "一位用户"
	}
	created, err := n.svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        "协作邀请",
		Content:      from + " 邀请你成为协作好友。在 MaClaw 或 MBot 的消息铃铛里选择接受、拒绝或忽略；接受后可选择哪几个 MBot 参与协作。",
		Category:     notification.CategoryCustom,
		Priority:     notification.PriorityImportant,
		AudienceType: notification.AudienceUser,
		AudienceIDs:  []string{inv.ToUserID},
		CreatedBy:    "bot-collab",
		Source:       notification.SourceBotCollabInvite,
		SourceID:     sourceID,
	})
	if err != nil {
		log.Printf("[bot-collab] create invite notification %s: %v", sourceID, err)
		return ""
	}
	if err := n.svc.PublishNotification(ctx, created.ID); err != nil {
		log.Printf("[bot-collab] publish invite notification %s: %v", created.ID, err)
	}
	return created.ID
}

func (n *botCollabNotifier) settleInvite(ctx context.Context, inv botmgmt.CollabInvite) {
	if n == nil || n.svc == nil || inv.ID == "" {
		return
	}
	sourceID := inv.ID + ":" + inv.ToUserID
	if existing, err := n.svc.FindBySource(ctx, notification.SourceBotCollabInvite, sourceID); err == nil && existing != nil {
		_ = n.svc.RevokeNotification(ctx, existing.ID)
		_ = n.svc.DeleteNotification(ctx, existing.ID)
	}
}

// notifyMessage raises one bell notice for a collaboration message that just
// arrived for its recipient. A retried send returns the stored notice (the
// service already deduped the note), so the bell never lists it twice.
func (n *botCollabNotifier) notifyMessage(ctx context.Context, note botmgmt.BotCrossNote) string {
	if n == nil || n.svc == nil || note.ID == "" || note.Owner == "" || note.CollabID == "" {
		return ""
	}
	if strings.TrimSpace(note.FromUser) == strings.TrimSpace(note.Owner) {
		return ""
	}
	sourceID := note.ID + ":" + note.Owner
	if existing, err := n.svc.FindBySource(ctx, notification.SourceBotCollabMessage, sourceID); err == nil && existing != nil {
		if existing.Status == notification.StatusPublished {
			return existing.ID
		}
		// A revoked row is a settled notice: the recipient already read this
		// message in one client, so a retried send must not ring again.
		if existing.Status == notification.StatusRevoked {
			return ""
		}
		_ = n.svc.DeleteNotification(ctx, existing.ID)
	}
	sender := strings.TrimSpace(note.FromName)
	if sender == "" {
		sender = "对方"
	}
	preview := botmgmt.CollabDisplayText(note.Text)
	if r := []rune(preview); len(r) > 140 {
		preview = string(r[:140]) + "…"
	}
	created, err := n.svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        "协作消息",
		Content:      sender + " 在协作中发来消息：" + preview,
		Category:     notification.CategoryCustom,
		Priority:     notification.PriorityNormal,
		AudienceType: notification.AudienceUser,
		AudienceIDs:  []string{note.Owner},
		CreatedBy:    "bot-collab",
		Source:       notification.SourceBotCollabMessage,
		SourceID:     sourceID,
	})
	if err != nil {
		log.Printf("[bot-collab] create message notification %s: %v", sourceID, err)
		return ""
	}
	if err := n.svc.PublishNotification(ctx, created.ID); err != nil {
		log.Printf("[bot-collab] publish message notification %s: %v", created.ID, err)
	}
	return created.ID
}

// settleCollabMessages settles every published collaboration-message bell row
// of a collaboration that is being deleted, grouped by recipient account.
func (n *botCollabNotifier) settleCollabMessages(ctx context.Context, notesByOwner map[string][]string) {
	if n == nil || n.svc == nil || len(notesByOwner) == 0 {
		return
	}
	for owner, ids := range notesByOwner {
		n.settleMessages(ctx, ids, owner)
	}
}

// settleMessage revokes the bell row raised for one collaboration message
// once either the MBot bell or the GUI thread has read it. The row is kept as
// a revoked tombstone so a retried send cannot ring again; the collaboration
// thread stays the source of truth.
func (n *botCollabNotifier) settleMessage(ctx context.Context, noteID, owner string) {
	n.settleMessages(ctx, []string{noteID}, owner)
}

// settleMessages settles many collaboration-message bell rows for one owner
// in one store call, so marking a thread read does not run one query per
// message already covered by the new stamp.
func (n *botCollabNotifier) settleMessages(ctx context.Context, noteIDs []string, owner string) {
	if n == nil || n.svc == nil {
		return
	}
	owner = strings.TrimSpace(owner)
	if owner == "" || len(noteIDs) == 0 {
		return
	}
	sourceIDs := make([]string, 0, len(noteIDs))
	seen := map[string]bool{}
	for _, noteID := range noteIDs {
		noteID = strings.TrimSpace(noteID)
		if noteID == "" {
			continue
		}
		sourceID := noteID + ":" + owner
		if seen[sourceID] {
			continue
		}
		seen[sourceID] = true
		sourceIDs = append(sourceIDs, sourceID)
	}
	if len(sourceIDs) == 0 {
		return
	}
	if err := n.svc.RevokePublishedBySource(ctx, notification.SourceBotCollabMessage, sourceIDs); err != nil {
		log.Printf("[bot-collab] settle message notifications for %s: %v", owner, err)
	}
}

// settleResult removes the invitee's decision notice from the inviter's bell
// once the invitation is deleted or replaced by a fresh invite. The
// collaboration list is the source of truth; a settled decision must not stay
// as a stale result row in the bell.
func (n *botCollabNotifier) settleResult(ctx context.Context, inv botmgmt.CollabInvite) {
	if n == nil || n.svc == nil || inv.ID == "" || inv.FromUserID == "" || inv.Status == "" {
		return
	}
	sourceID := inv.ID + ":" + inv.FromUserID + ":" + inv.Status
	if existing, err := n.svc.FindBySource(ctx, notification.SourceBotCollabResult, sourceID); err == nil && existing != nil {
		_ = n.svc.RevokeNotification(ctx, existing.ID)
		_ = n.svc.DeleteNotification(ctx, existing.ID)
	}
}

// notifyResult raises (or refreshes) the invitee's decision notice for the
// inviter. labels optionally names the shared bots the way the inviter sees
// them (原bot名#被邀请方用户id); without them the raw bot ids are used. A
// re-accept with a different bot selection updates the published notice
// instead of leaving the first selection's copy in the bell.
func (n *botCollabNotifier) notifyResult(ctx context.Context, inv botmgmt.CollabInvite, labels ...string) {
	if n == nil || n.svc == nil || inv.ID == "" || inv.FromUserID == "" {
		return
	}
	who := strings.TrimSpace(inv.ToContact)
	if who == "" {
		who = "对方"
	}
	title := "协作邀请已处理"
	content := who + " 已忽略你的协作邀请。"
	switch inv.Status {
	case botmgmt.CollabAccepted:
		title = "协作邀请已接受"
		names := make([]string, 0, len(inv.SharedBotIDs))
		for _, label := range labels {
			if label = strings.TrimSpace(label); label != "" {
				names = append(names, label)
			}
		}
		if len(names) == 0 {
			for _, id := range inv.SharedBotIDs {
				names = append(names, id)
			}
		}
		content = who + " 已接受你的协作邀请，并开放了 " + strings.Join(names, "、") + " 参与协作。"
	case botmgmt.CollabRejected:
		content = who + " 已拒绝你的协作邀请。"
	case botmgmt.CollabIgnored:
		content = who + " 已忽略你的协作邀请。"
	}
	sourceID := inv.ID + ":" + inv.FromUserID + ":" + inv.Status
	if existing, err := n.svc.FindBySource(ctx, notification.SourceBotCollabResult, sourceID); err == nil && existing != nil {
		if existing.Status == notification.StatusPublished {
			if existing.Title == title && existing.Content == content {
				return
			}
			_ = n.svc.RevokeNotification(ctx, existing.ID)
		}
		_ = n.svc.DeleteNotification(ctx, existing.ID)
	}
	created, err := n.svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        title,
		Content:      content,
		Category:     notification.CategoryCustom,
		Priority:     notification.PriorityNormal,
		AudienceType: notification.AudienceUser,
		AudienceIDs:  []string{inv.FromUserID},
		CreatedBy:    "bot-collab",
		Source:       notification.SourceBotCollabResult,
		SourceID:     sourceID,
	})
	if err != nil {
		log.Printf("[bot-collab] create result notification %s: %v", inv.ID, err)
		return
	}
	if err := n.svc.PublishNotification(ctx, created.ID); err != nil {
		log.Printf("[bot-collab] publish result notification %s: %v", created.ID, err)
	}
}

// notifyDesktopEvent pushes a real-time bell/WebSocket notice when a
// collaborator begins desktop takeover, is preempted by the owner, or is
// disconnected.
func (n *botCollabNotifier) notifyDesktopEvent(ctx context.Context, ev botmgmt.CollabDesktopEvent) {
	if n == nil || n.svc == nil || ev.OwnerUserID == "" || ev.Action == "" {
		return
	}
	viewer := strings.TrimSpace(ev.ViewerContact)
	if viewer == "" {
		viewer = strings.TrimSpace(ev.ViewerUserID)
	}
	if viewer == "" {
		viewer = "协作方"
	}
	botLabel := strings.TrimSpace(ev.BotName)
	if botLabel == "" {
		botLabel = strings.TrimSpace(ev.GuestBotID)
	}
	var targetUser, title, content string
	switch ev.Action {
	case "takeover_begin":
		targetUser = ev.OwnerUserID
		title = "协作方正在接管桌面"
		content = viewer + " 正在接管你的 " + botLabel + " 桌面；你可以随时在电脑页抢回控制权或一键断开。"
	case "owner_preempted":
		targetUser = ev.ViewerUserID
		title = "桌面控制权已被主人收回"
		content = botLabel + " 的主人已收回桌面控制权，你已自动切换为只读观看。"
	case "owner_disconnect":
		targetUser = ev.ViewerUserID
		title = "协作桌面连接已断开"
		content = botLabel + " 的主人已断开你的协作桌面连接。"
	default:
		return
	}
	if targetUser == "" {
		return
	}
	sourceID := ev.CollabID + ":" + ev.GuestBotID + ":" + ev.Action + ":" + targetUser
	if existing, err := n.svc.FindBySource(ctx, "bot_collab_desktop", sourceID); err == nil && existing != nil {
		_ = n.svc.RevokeNotification(ctx, existing.ID)
		_ = n.svc.DeleteNotification(ctx, existing.ID)
	}
	created, err := n.svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        title,
		Content:      content,
		Category:     notification.CategoryCustom,
		Priority:     notification.PriorityImportant,
		AudienceType: notification.AudienceUser,
		AudienceIDs:  []string{targetUser},
		CreatedBy:    "bot-collab",
		Source:       "bot_collab_desktop",
		SourceID:     sourceID,
	})
	if err != nil {
		log.Printf("[bot-collab] create desktop notification %s: %v", sourceID, err)
		return
	}
	if err := n.svc.PublishNotification(ctx, created.ID); err != nil {
		log.Printf("[bot-collab] publish desktop notification %s: %v", sourceID, err)
	}
}
