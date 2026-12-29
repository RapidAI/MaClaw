package guiapp

import (
	"encoding/json"
	"log"
)

// handleNotificationPush processes a notification.push envelope received from
// the Hub WebSocket. It updates the local notification cache and emits frontend
// events so the React notification components can react in real time.
func (a *App) handleNotificationPush(payload json.RawMessage) {
	if a == nil || a.notifCache == nil {
		return
	}

	var push NotificationPushPayload
	if err := json.Unmarshal(payload, &push); err != nil {
		log.Printf("[notification] handleNotificationPush: unmarshal error: %v", err)
		return
	}

	// A pinned (置顶) message displays in the sidebar banner only — it
	// never lands in the unread bell cache or fires bell events. The
	// banner list is authoritative; re-pull it and stop here.
	if push.Action == "new" && push.Notification != nil && push.Notification.Pinned {
		log.Printf("[notification] hub push pinned: id=%s title=%q", push.Notification.ID, push.Notification.Title)
		go a.PullPinnedNotifications()
		return
	}

	switch push.Action {
	case "new":
		if push.Notification == nil {
			return
		}
		// Diagnostic breadcrumb: proves the Hub push reached this machine and
		// names the source, so a "notice never arrives" report can be split
		// into (not pushed by the Hub) vs (pushed but not displayed).
		log.Printf("[notification] hub push: id=%s source=%s title=%q", push.Notification.ID, push.Notification.Source, push.Notification.Title)
		// Add to local unread cache (LRU, max 10).
		a.notifCache.Add(push.Notification)
		// Notify frontend of the new notification.
		emitNotificationFrontendEvent(a, "notification:new", push.Notification)
		// An invitation also needs the operating system's notice. Both title
		// bars show the bell; a hidden window still needs the system notice.
		// This re-reads the invite list, so it must not hold up the WebSocket
		// read loop.
		if isCompanionGroupInviteNotification(push.Notification.Source) {
			go a.announceCompanionGroupInviteNotice(push.Notification.ID, push.Notification.SourceID, push.Notification.Content)
		}
		// A shared document uses the same OS channel. The companion title bar
		// shows the same bell; a hidden window still needs the system notice.
		// The group join digest rides it too: it is a share notice in merged
		// form, with the same "open the bell" action.
		if isCompanionShareNotification(push.Notification.Source) || isCompanionHostTransferNotification(push.Notification.Source) || isCompanionGroupDigestNotification(push.Notification.Source) || push.Notification.Source == "agent_share_request" || push.Notification.Source == "agent_share_revoked" {
			go a.announceCompanionShareNotification(push.Notification.ID, push.Notification.Title, push.Notification.Content)
		}
		if push.Notification.Source == "agent_share_result" || push.Notification.Source == "agent_share_revoked" {
			go func() {
				if err := a.syncAgentShareConsumersAfterNotification(); err != nil {
					log.Printf("[agent-share] sync after %s notification failed: %v", push.Notification.Source, err)
				}
			}()
		}
		// Urgent notifications get an additional toast event.
		if push.Notification.Priority == "urgent" {
			emitNotificationFrontendEvent(a, "notification:urgent-toast", push.Notification)
		}

	case "revoke":
		if push.NotifID == "" {
			return
		}
		a.notifCache.Remove(push.NotifID)
		emitNotificationFrontendEvent(a, "notification:revoke", push.NotifID)
		// Only re-pull the pinned banner when the revoked notice was pinned (or
		// is currently in the local pinned cache), avoiding an HTTP thundering
		// herd across clients whenever a non-pinned invite/share is settled.
		if push.Pinned || (a.pinnedNotifs != nil && a.pinnedNotifs.Contains(push.NotifID)) {
			go a.PullPinnedNotifications()
		}

	case "update":
		if push.NotifID == "" {
			return
		}
		if updated, ok := a.notifCache.UpdateActionState(push.NotifID, push.ActionState, push.IsRead); ok {
			emitNotificationFrontendEvent(a, "notification:update", updated)
			a.publishNotificationCache()
		}

	case "read":
		if push.NotifID == "" {
			return
		}
		a.notifCache.MarkRead(push.NotifID)
		a.publishNotificationCache()

	case "read_all":
		a.notifCache.MarkAllRead()
		a.publishNotificationCache()
	}
}
