package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// BotCollabHandler serves 友好用户 (friendly-user) collaboration:
//
//	GET    /api/v1/bot-collab
//	POST   /api/v1/bot-collab/invites                       {contact}
//	POST   /api/v1/bot-collab/invites/{id}/respond          {action, bot_ids}
//	DELETE /api/v1/bot-collab/invites/{id}
//	GET    /api/v1/bot-collab/invites/{id}/messages         ?bot_id=&after=
//	POST   /api/v1/bot-collab/invites/{id}/messages         {bot_id, from_bot_id, text, client_message_id}
//	GET    /api/v1/bot-collab/notifications
//	POST   /api/v1/bot-collab/notifications/read            {seen_at, invite_id?, bot_id?}
func BotCollabHandler(svc *botmgmt.Service, ident botAuthenticator, idSvc *auth.IdentityService) http.HandlerFunc {
	if svc != nil {
		registerHubBusCollabService(svc, idSvc)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, ident)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		tenantID, userID := principal.TenantID, principal.UserID
		path := r.URL.Path

		if r.Method == http.MethodPost && strings.HasSuffix(path, "/notifications/read") {
			var in struct {
				SeenAt   string `json:"seen_at"`
				InviteID string `json:"invite_id"`
				BotID    string `json:"bot_id"`
			}
			if r.Body != nil {
				_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in)
			}
			inviteID := strings.TrimSpace(in.InviteID)
			botID := strings.TrimSpace(in.BotID)
			if inviteID != "" || botID != "" {
				if inviteID == "" || botID == "" {
					writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "invalid collaboration read request")
					return
				}
				if err := svc.MarkCollabThreadRead(r.Context(), tenantID, userID, inviteID, botID, in.SeenAt); err != nil {
					writeBotCollabError(w, r, principal, err)
					return
				}
			} else if err := svc.MarkCollabMessagesRead(r.Context(), tenantID, userID, in.SeenAt); err != nil {
				writeBotUserError(w, r, principal, err, "")
				return
			}
			// Settle the Hub bell rows for the messages this read covers, so
			// reading on one client clears the unread notice on the other.
			if n := botCollabNotifierFor(); n != nil {
				if notices, err := svc.CollabNoticesReadBy(r.Context(), tenantID, userID, inviteID, botID, in.SeenAt); err == nil {
					ids := make([]string, 0, len(notices))
					for _, notice := range notices {
						ids = append(ids, notice.ID)
					}
					n.settleMessages(r.Context(), ids, userID)
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}

		if strings.HasSuffix(path, "/notifications") {
			overview, err := svc.ListCollabs(r.Context(), tenantID, userID)
			if err != nil {
				writeBotUserError(w, r, principal, err, "")
				return
			}
			items := make([]map[string]any, 0)
			unread := 0
			for _, inv := range overview.Invites {
				if inv.ToUserID == userID && inv.Status == botmgmt.CollabPending {
					unread++
					items = append(items, map[string]any{
						"id":         inv.ID,
						"kind":       "invite",
						"title":      "协作邀请",
						"content":    inv.FromContact + " 邀请你成为协作好友，请选择接受、拒绝或忽略。",
						"created_at": inv.CreatedAt,
						"invite":     inv,
					})
				} else if inv.FromUserID == userID && inv.Status != botmgmt.CollabPending && inv.Status != "" {
					statusText := map[string]string{
						botmgmt.CollabAccepted: "已接受",
						botmgmt.CollabRejected: "已拒绝",
						botmgmt.CollabIgnored:  "已忽略",
					}[inv.Status]
					if statusText == "" {
						continue
					}
					items = append(items, map[string]any{
						"id":         inv.ID + ":result",
						"kind":       "result",
						"title":      "协作邀请" + statusText,
						"content":    inv.ToContact + " " + statusText + "你的协作邀请。",
						"created_at": inv.UpdatedAt,
						"invite":     inv,
					})
				}
			}
			for _, notice := range overview.RecentMessages {
				if notice.ID == "" || notice.BotID == "" {
					continue
				}
				content := notice.FromName
				if content == "" {
					content = "对方"
				}
				if notice.Preview != "" {
					content += "：" + notice.Preview
				}
				items = append(items, map[string]any{
					"id":         "msg:" + notice.ID,
					"kind":       "message",
					"title":      "协作消息",
					"content":    content,
					"created_at": notice.CreatedAt,
					"bot_id":     notice.BotID,
					"invite_id":  notice.InviteID,
				})
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"items":          items,
				"unread":         unread + overview.UnseenMessages,
				"invite_unread":  unread,
				"message_unread": overview.UnseenMessages,
			})
			return
		}

		if r.Method == http.MethodGet && strings.HasSuffix(path, "/bot-collab") {
			overview, err := svc.ListCollabs(r.Context(), tenantID, userID)
			if err != nil {
				writeBotUserError(w, r, principal, err, "")
				return
			}
			writeJSON(w, http.StatusOK, overview)
			return
		}

		if r.Method == http.MethodPost && strings.HasSuffix(path, "/invites") {
			var in struct {
				Contact     string   `json:"contact"`
				Permissions []string `json:"permissions"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "invalid collaboration invitation")
				return
			}
			normPerms, permsOK := botmgmt.NormalizeCollabPermissionsSlice(in.Permissions)
			if !permsOK {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "协作权限必须包含会话（send），且仅支持 send / delegate")
				return
			}
			contact := strings.TrimSpace(in.Contact)
			if strings.Contains(contact, "@") {
				contact = strings.ToLower(contact)
			}
			if contact == "" {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "请输入对方的邮箱或手机号")
				return
			}
			if idSvc == nil {
				writeError(w, http.StatusServiceUnavailable, "IDENTITY_UNAVAILABLE", "Identity service is unavailable")
				return
			}
			toUserID := companionContactUserID(r.Context(), idSvc, tenantID, contact)
			if toUserID == "" {
				fromContact := botCollabContact(r.Context(), idSvc, userID)
				if crossInv, found, cerr := trySendCrossHubCollabInvite(r.Context(), tenantID, userID, fromContact, contact, strings.Join(normPerms, ",")); found {
					if cerr != nil {
						writeBotCollabError(w, r, principal, cerr)
						return
					}
					writeJSON(w, http.StatusOK, map[string]any{"invite": crossInv, "cross_hub": true})
					return
				}
				writeError(w, http.StatusNotFound, "COLLAB_USER_NOT_FOUND", "没有找到这个用户，请确认对方已在 MaClaw 注册")
				return
			}
			if toUserID == userID {
				writeError(w, http.StatusBadRequest, "COLLAB_SELF", "不能邀请自己")
				return
			}
			fromContact := botCollabContact(r.Context(), idSvc, userID)
			notifier := botCollabNotifierFor()
			var replaced []botmgmt.CollabInvite
			if notifier != nil {
				if overview, lerr := svc.ListCollabs(r.Context(), tenantID, userID); lerr == nil {
					for _, prev := range overview.Invites {
						samePair := (prev.FromUserID == userID && prev.ToUserID == toUserID) || (prev.FromUserID == toUserID && prev.ToUserID == userID)
						if !samePair {
							continue
						}
						if prev.Status == botmgmt.CollabRejected || prev.Status == botmgmt.CollabIgnored {
							replaced = append(replaced, prev)
						}
					}
				}
			}
			inv, err := svc.CreateCollabInvite(r.Context(), tenantID, userID, fromContact, toUserID, contact)
			if err != nil {
				writeBotCollabError(w, r, principal, err)
				return
			}
			if notifier != nil {
				for _, prev := range replaced {
					if prev.ID == inv.ID {
						continue
					}
					if _, gerr := svc.GetCollabInvite(r.Context(), tenantID, prev.ID); errors.Is(gerr, botmgmt.ErrNotFound) {
						notifier.settleResult(r.Context(), prev)
					}
				}
				notifier.notifyInvite(r.Context(), inv)
			}
			writeJSON(w, http.StatusOK, map[string]any{"invite": inv})
			return
		}

		rest := strings.TrimPrefix(path, "/api/v1/bot-collab/invites/")
		inviteID, tail, _ := strings.Cut(rest, "/")
		if inviteID == "" {
			writeError(w, http.StatusNotFound, "COLLAB_INVITE_NOT_FOUND", "collaboration invitation not found")
			return
		}

		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(tail, "messages/"):
			// GET /api/v1/bot-collab/invites/{id}/messages/{noteID}/files/{name}?bot_id=
			sub := strings.TrimPrefix(tail, "messages/")
			noteID, restFile, hasFiles := strings.Cut(sub, "/files/")
			if !hasFiles || strings.TrimSpace(noteID) == "" || strings.TrimSpace(restFile) == "" {
				writeError(w, http.StatusNotFound, "COLLAB_ROUTE_NOT_FOUND", "unknown collaboration file route")
				return
			}
			fileName, uerr := url.PathUnescape(restFile)
			if uerr != nil || strings.TrimSpace(fileName) == "" {
				fileName = restFile
			}
			botID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
			f, data, fileOwner, err := svc.ReadCollabMailFileWithOwner(r.Context(), tenantID, userID, inviteID, botID, noteID, fileName)
			if err != nil {
				writeBotCollabError(w, r, principal, err)
				return
			}
			if f.Ref != "" {
				if fileOwner == "" {
					fileOwner = userID
				}
				tenant, owner := botFileOwner(tenantID, fileOwner)
				m, ferr := botFiles.Get(tenant, owner, f.Ref)
				if ferr != nil {
					writeBotFileError(w, ferr, 0)
					return
				}
				// Serve the collaboration-authorized file bytes inline (up to
				// 24 MiB) because /api/v1/bot-files/{id} enforces owner-only
				// machine auth and refuses cross-user collaboration downloads.
				const maxInlineCollabFile = 24 << 20
				if m.Size > 0 && m.Size <= maxInlineCollabFile {
					if fh, oerr := botFiles.Open(m); oerr == nil {
						raw, rerr := io.ReadAll(io.LimitReader(fh, maxInlineCollabFile+1))
						_ = fh.Close()
						if rerr == nil && int64(len(raw)) <= maxInlineCollabFile {
							writeJSON(w, http.StatusOK, map[string]any{
								"ok":     true,
								"ref":    m.ID,
								"name":   m.Name,
								"mime":   m.MIME,
								"size":   len(raw),
								"sha256": m.SHA256,
								"data":   base64.StdEncoding.EncodeToString(raw),
							})
							return
						}
					}
				}
				writeJSON(w, http.StatusOK, botFileInfo(m))
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"name":   f.Name,
				"mime":   f.MIME,
				"size":   f.Size,
				"sha256": f.SHA,
				"data":   base64.StdEncoding.EncodeToString(data),
			})
		case r.Method == http.MethodGet && tail == "messages":
			botID := strings.TrimSpace(r.URL.Query().Get("bot_id"))
			msgs, err := svc.ListCollabMessages(r.Context(), tenantID, userID, inviteID, botID)
			if err != nil {
				writeBotCollabError(w, r, principal, err)
				return
			}
			status, _ := svc.GetCollabThreadStatus(r.Context(), tenantID, userID, inviteID, botID)
			after, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("after")))
			entries := make([]map[string]any, 0, len(msgs))
			next := after
			for _, m := range msgs {
				if m.Seq <= after {
					continue
				}
				next = m.Seq
				msgData := map[string]any{"role": m.Role, "content": m.Content}
				if len(m.Files) > 0 {
					msgData["files"] = m.Files
				}
				if len(m.Artifacts) > 0 {
					msgData["artifacts"] = m.Artifacts
				}
				entry := map[string]any{
					"id":          m.ID,
					"note_id":     m.NoteID,
					"bot_id":      botID,
					"at":          m.At,
					"created_seq": m.Seq,
					"kind":        "message",
					"data":        msgData,
				}
				if len(m.Files) > 0 {
					entry["files"] = m.Files
				}
				entries = append(entries, entry)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"entries": entries,
				"next":    next,
				"status":  status,
			})
		case r.Method == http.MethodPost && tail == "respond":
			var in struct {
				Action        string                            `json:"action"`
				BotIDs        []string                          `json:"bot_ids"`
				Permissions   []string                          `json:"permissions"`
				DesktopGrants []botmgmt.CollabDesktopGrantInput `json:"desktop_grants"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "invalid collaboration response")
				return
			}
			normPerms, permsOK := botmgmt.NormalizeCollabPermissionsSlice(in.Permissions)
			if !permsOK {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "协作权限必须包含会话（send），且仅支持 send / delegate")
				return
			}
			previous, _ := svc.GetCollabInvite(r.Context(), tenantID, inviteID)
			wasAccepted := previous.Status == botmgmt.CollabAccepted
			inv, err := svc.RespondCollabInvite(r.Context(), tenantID, userID, inviteID, in.Action, in.BotIDs)
			if err != nil {
				writeBotCollabError(w, r, principal, err)
				return
			}
			// Atomic per-bot desktop grants supplied during accept/update.
			if inv.Status == botmgmt.CollabAccepted && len(in.DesktopGrants) > 0 {
				for _, g := range in.DesktopGrants {
					if gerr := svc.SetCollabBotDesktopGrant(r.Context(), tenantID, userID, inv.ID, g.BotID, g.AccessLevel, g.ConfirmHostRisk); gerr != nil {
						writeBotCollabError(w, r, principal, gerr)
						return
					}
					if inv.IsCrossHub() {
						_ = emitCrossHubCollabDesktopGrantSync(r.Context(), tenantID, inv, g.BotID, g.AccessLevel)
					}
				}
			}
			if inv.IsCrossHub() {
				if strings.EqualFold(in.Action, "accept") || strings.EqualFold(in.Action, "update") || strings.EqualFold(in.Action, botmgmt.CollabAccepted) {
					if updated, uerr := svc.UpdateCollabPermissions(r.Context(), tenantID, userID, inviteID, normPerms); uerr == nil {
						inv = updated
					}
				}
				var metas []cb.CollabBotMeta
				if owned, lerr := svc.ListBotsForUser(r.Context(), tenantID, userID); lerr == nil {
					byID := make(map[string]botmgmt.BotListItem, len(owned))
					for _, b := range owned {
						byID[b.ID] = b
					}
					for _, bid := range inv.SharedBotIDs {
						b := byID[bid]
						metas = append(metas, cb.CollabBotMeta{
							BotID:  bid,
							Name:   b.Name,
							Color:  b.Color,
							Shape:  b.Shape,
							Status: "online",
						})
					}
				}
				if cerr := emitCrossHubCollabRespond(r.Context(), tenantID, inv, in.Action, normPerms, metas, wasAccepted); cerr != nil {
					writeBotCollabError(w, r, principal, cerr)
					return
				}
			}
			if n := botCollabNotifierFor(); n != nil {
				n.settleInvite(r.Context(), inv)
				n.notifyResult(r.Context(), inv, botCollabResultLabels(r.Context(), svc, tenantID, inv)...)
				// A re-accept that stops sharing a bot closes its thread:
				// settle the bell rows of messages that side can no longer open.
				if dropped := collabDroppedBots(previous, inv); len(dropped) > 0 {
					if notes, err := svc.CollabNotesByOwner(r.Context(), tenantID, inv.ID, dropped...); err == nil {
						n.settleCollabMessages(r.Context(), notes)
					}
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"invite": inv})
		case r.Method == http.MethodPost && tail == "messages":
			var in struct {
				BotID           string `json:"bot_id"`
				FromBotID       string `json:"from_bot_id"`
				Text            string `json:"text"`
				Content         string `json:"content"`
				ClientMessageID string `json:"client_message_id"`
				Files           []struct {
					Name string `json:"name"`
					MIME string `json:"mime"`
					Data string `json:"data"`
				} `json:"files"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 34<<20)).Decode(&in); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "invalid collaboration message")
				return
			}
			text := in.Text
			if strings.TrimSpace(text) == "" {
				text = in.Content
			}
			// Collaboration is one-way from the inviter (or the inviter's bots)
			// to the invitee's shared bot. The invitee human only views the
			// thread for audit; the shared bot itself replies via internal
			// wake/notify paths. Reject invitee sends before persisting files.
			curInv, gerr := svc.GetCollabInvite(r.Context(), tenantID, inviteID)
			if gerr == nil && curInv.Status == botmgmt.CollabAccepted && curInv.ToUserID == userID {
				writeError(w, http.StatusForbidden, "COLLAB_READ_ONLY", "invited collaborator view is read-only; only the inviter can send commands")
				return
			}
			// Authorize the caller and bots BEFORE persisting any uploaded
			// attachment bytes to disk, so unauthorized callers cannot leave
			// orphan files behind.
			if len(in.Files) > 0 {
				if err := svc.CanSendCollabMessage(r.Context(), tenantID, userID, inviteID, in.FromBotID, in.BotID); err != nil {
					writeBotCollabError(w, r, principal, err)
					return
				}
			}
			var mailFiles []botmgmt.BotMailFile
			for _, f := range in.Files {
				if len(mailFiles) >= 3 {
					break
				}
				name := strings.TrimSpace(f.Name)
				if name == "" || strings.TrimSpace(f.Data) == "" {
					continue
				}
				raw, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(f.Data))
				if derr != nil || len(raw) == 0 {
					writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "invalid collaboration file attachment")
					return
				}
				stored, serr := svc.StoreBotMailFile(tenantID, name, f.MIME, raw)
				if serr != nil {
					writeBotCollabError(w, r, principal, serr)
					return
				}
				mailFiles = append(mailFiles, stored)
			}
			if gerr == nil && curInv.IsCrossHub() {
				note, cerr := emitCrossHubCollabMessage(r.Context(), svc, tenantID, curInv, userID, in.FromBotID, in.BotID, text, in.ClientMessageID, mailFiles...)
				if cerr != nil {
					writeBotCollabError(w, r, principal, cerr)
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": note, "cross_hub": true})
				return
			}
			note, err := svc.SendCollabMessageWithFiles(r.Context(), tenantID, userID, inviteID, in.FromBotID, in.BotID, text, in.ClientMessageID, mailFiles)
			if err != nil {
				writeBotCollabError(w, r, principal, err)
				return
			}
			if n := botCollabNotifierFor(); n != nil {
				n.notifyMessage(r.Context(), note)
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": note})
		case r.Method == http.MethodPost && tail == "permissions":
			var in struct {
				Permissions []string `json:"permissions"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "invalid collaboration permissions request")
				return
			}
			normPerms, ok := botmgmt.NormalizeCollabPermissionsSlice(in.Permissions)
			if !ok {
				writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "协作权限必须包含会话（send），且仅支持 send / delegate")
				return
			}
			inv, err := svc.UpdateCollabPermissions(r.Context(), tenantID, userID, inviteID, normPerms)
			if err != nil {
				writeBotCollabError(w, r, principal, err)
				return
			}
			if inv.IsCrossHub() {
				if cerr := emitCrossHubCollabPermissionsUpdated(r.Context(), tenantID, inv, userID, normPerms); cerr != nil {
					writeBotCollabError(w, r, principal, cerr)
					return
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "invite": inv})
		case r.Method == http.MethodDelete && tail == "":
			victim, gerr := svc.GetCollabInvite(r.Context(), tenantID, inviteID)
			var notesByOwner map[string][]string
			if n := botCollabNotifierFor(); n != nil {
				notesByOwner, _ = svc.CollabNotesByOwner(r.Context(), tenantID, inviteID)
			}
			if err := svc.DeleteCollabInvite(r.Context(), tenantID, userID, inviteID); err != nil {
				writeBotCollabError(w, r, principal, err)
				return
			}
			if gerr == nil && victim.IsCrossHub() {
				_ = emitCrossHubCollabRevoke(r.Context(), tenantID, victim, userID)
			}
			if n := botCollabNotifierFor(); n != nil {
				if gerr == nil {
					n.settleInvite(r.Context(), victim)
					n.settleResult(r.Context(), victim)
				}
				n.settleCollabMessages(r.Context(), notesByOwner)
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		default:
			writeError(w, http.StatusNotFound, "COLLAB_ROUTE_NOT_FOUND", "unknown collaboration route")
		}
	}
}

// botCollabResultLabels names the bots an accepted invitation shares the way
// the inviter sees them (原bot名#被邀请方用户id) so the result notice never
// shows internal bot ids. Nil (falling back to ids) when the overview cannot
// be read.
func botCollabResultLabels(ctx context.Context, svc *botmgmt.Service, tenantID string, inv botmgmt.CollabInvite) []string {
	if svc == nil || inv.Status != botmgmt.CollabAccepted || len(inv.SharedBotIDs) == 0 || inv.FromUserID == "" {
		return nil
	}
	overview, err := svc.ListCollabs(ctx, tenantID, inv.FromUserID)
	if err != nil {
		return nil
	}
	for _, entry := range overview.Entries {
		if entry.InviteID != inv.ID || entry.Direction != "outgoing" {
			continue
		}
		out := make([]string, 0, len(entry.Bots))
		for _, b := range entry.Bots {
			label := strings.TrimSpace(b.Alias)
			if label == "" {
				label = strings.TrimSpace(b.Name)
			}
			if label != "" {
				out = append(out, label)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// collabDroppedBots lists the guest bots a re-accepted invitation no longer
// shares, comparing the previous stored selection with the new one.
func collabDroppedBots(prev, next botmgmt.CollabInvite) []string {
	if prev.ID == "" || prev.ID != next.ID || len(prev.SharedBotIDs) == 0 {
		return nil
	}
	keep := make(map[string]bool, len(next.SharedBotIDs))
	for _, id := range next.SharedBotIDs {
		keep[strings.TrimSpace(id)] = true
	}
	var dropped []string
	for _, id := range prev.SharedBotIDs {
		id = strings.TrimSpace(id)
		if id != "" && !keep[id] {
			dropped = append(dropped, id)
		}
	}
	return dropped
}

func botCollabContact(ctx context.Context, identity *auth.IdentityService, userID string) string {
	if identity == nil {
		return strings.TrimSpace(userID)
	}
	repo := identity.UsersRepo()
	if repo == nil {
		return strings.TrimSpace(userID)
	}
	user, err := repo.GetByID(ctx, strings.TrimSpace(userID))
	if err != nil || user == nil {
		return strings.TrimSpace(userID)
	}
	email := strings.TrimSpace(user.Email)
	if strings.Contains(email, "@") {
		return email
	}
	if digits := companionDigits(email); len(digits) >= 6 {
		return digits
	}
	return strings.TrimSpace(userID)
}

func writeBotCollabError(w http.ResponseWriter, r *http.Request, principal *auth.MachinePrincipal, err error) {
	switch {
	case errors.Is(err, botmgmt.ErrCollabIsolation):
		writeError(w, http.StatusForbidden, "COLLAB_ISOLATION", "被邀请的 MBot 只能在本协作内通信，不能转发给未被邀请的 MBot")
	case errors.Is(err, botmgmt.ErrCollabDesktopForbidden):
		writeError(w, http.StatusForbidden, "COLLAB_DESKTOP_FORBIDDEN", botmgmt.ErrCollabDesktopForbidden.Error())
	case errors.Is(err, botmgmt.ErrCollabSharedDesktopForbidden):
		writeError(w, http.StatusForbidden, "COLLAB_SHARED_DESKTOP_FORBIDDEN", botmgmt.ErrCollabSharedDesktopForbidden.Error())
	case errors.Is(err, botmgmt.ErrCollabNoDesktop):
		writeError(w, http.StatusBadRequest, "COLLAB_NO_DESKTOP", botmgmt.ErrCollabNoDesktop.Error())
	case errors.Is(err, botmgmt.ErrCollabHostTakeoverConfirmRequired):
		writeError(w, http.StatusBadRequest, "HOST_TAKEOVER_CONFIRM_REQUIRED", botmgmt.ErrCollabHostTakeoverConfirmRequired.Error())
	case errors.Is(err, botmgmt.ErrCollabTakeoverBusy):
		writeError(w, http.StatusConflict, "DESKTOP_TAKEOVER_BUSY", err.Error())
	case errors.Is(err, botmgmt.ErrNotFound):
		writeError(w, http.StatusNotFound, "COLLAB_INVITE_NOT_FOUND", "collaboration invitation not found")
	case errors.Is(err, botmgmt.ErrNoSuchBot):
		writeError(w, http.StatusBadRequest, "BOT_NOT_FOUND", botmgmt.ErrNoSuchBot.Error())
	case errors.Is(err, botmgmt.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "INVALID_BOT_COLLAB", "invalid collaboration request")
	default:
		writeBotUserError(w, r, principal, err, "")
	}
}
