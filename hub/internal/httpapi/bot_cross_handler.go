package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// PostBotPrimaryHandler POST /api/v1/bots/{id}/primary
func PostBotPrimaryHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		if err := svc.SetPrimaryBot(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id")); err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		items, err := svc.ListBotsForUser(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// PostBotCrossHandler POST /api/v1/bots/{id}/cross
func PostBotCrossHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in botmgmt.BotCrossNote
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		note, err := svc.PostBotCrossTalk(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), in)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		// A bot-initiated collaboration message (e.g. a guest bot answering
		// inside its collaboration) reaches the recipient's bell the same way
		// a message typed in the MBot thread does.
		if note.CollabID != "" && !note.Duplicate {
			if n := botCollabNotifierFor(); n != nil {
				n.notifyMessage(r.Context(), note)
			}
		}
		writeJSON(w, http.StatusOK, note)
	}
}

// GetBotCrossNotesHandler GET /api/v1/bots/cross-notes
func GetBotCrossNotesHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		notes, err := svc.ListBotCrossNotes(r.Context(), principal.TenantID, principal.UserID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": notes})
	}
}

// PostBotCrossStartHandler POST /api/v1/bots/{id}/cross-notes/{noteID}/start
func PostBotCrossStartHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		note, claimed, err := svc.ClaimBotCrossStart(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("noteID"))
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":         note.ID,
			"owner":      note.Owner,
			"from":       note.From,
			"target":     note.Target,
			"kind":       note.Kind,
			"text":       note.Text,
			"order":      note.Order,
			"started_by": note.StartedBy,
			"created_at": note.CreatedAt,
			"started_at": note.StartedAt,
			"run_id":     note.RunID,
			"reply_to":   note.ReplyTo,
			"claimed":    claimed,
		})
	}
}

// PostBotCrossApproveHandler POST /api/v1/bots/{id}/cross-notes/{noteID}/approve
// is the person's 允许 on a held delegate; PostBotCrossRejectHandler .../reject
// is the 拒绝. After approving, Hub's own dispatcher runs the order, so the
// work does not depend on the confirming GUI staying open.
func PostBotCrossApproveHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return botCrossDecideHandler(svc, identity, true)
}

// PostBotCrossRejectHandler POST /api/v1/bots/{id}/cross-notes/{noteID}/reject
func PostBotCrossRejectHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return botCrossDecideHandler(svc, identity, false)
}

func botCrossDecideHandler(svc *botmgmt.Service, identity botAuthenticator, approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var note botmgmt.BotCrossNote
		var err error
		if approve {
			note, err = svc.ApproveBotCrossNote(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("noteID"))
		} else {
			note, err = svc.RejectBotCrossNote(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), r.PathValue("noteID"))
		}
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          note.ID,
			"approved_at": note.ApprovedAt,
			"rejected_at": note.RejectedAt,
		})
	}
}

// PostBotCrossRunHandler POST /api/v1/bots/{id}/cross-notes/{noteID}/run
func PostBotCrossRunHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			RunID string `json:"run_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		note, err := svc.NoteBotCrossRun(r.Context(), principal.TenantID, principal.UserID, strings.TrimSpace(r.PathValue("id")), strings.TrimSpace(r.PathValue("noteID")), in.RunID)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, note)
	}
}

// BotMailboxHandler GET|POST /api/v1/bots/{id}/inbox — the bot's durable Hub
// mailbox ({id} may be "main"). POST {"ack":[ids],"all":false} marks ids
// taken and returns what is still unacked; GET only reads.
func BotMailboxHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			Ack []string `json:"ack"`
			All bool     `json:"all"`
		}
		if r.Method == http.MethodPost {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_INPUT", "invalid inbox request")
				return
			}
		} else {
			in.All = r.URL.Query().Get("all") == "1"
		}
		items, err := svc.BotMailbox(r.Context(), principal.TenantID, principal.UserID, r.PathValue("id"), in.Ack, in.All)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// serveBotMailFileRef resolves a BotFiles Ref attachment and writes either
// inline base64 bytes (for cross-user / collaboration downloads up to 24 MiB,
// since /api/v1/bot-files/{id} enforces owner-only auth) or botFileInfo.
func serveBotMailFileRef(w http.ResponseWriter, tenantID, requesterUserID, fileOwner, ref string, forceInline bool) {
	if botFiles == nil {
		writeError(w, http.StatusServiceUnavailable, "BOT_FILES_UNAVAILABLE", "bot file store is unavailable")
		return
	}
	if strings.TrimSpace(fileOwner) == "" {
		fileOwner = requesterUserID
	}
	tenant, owner := botFileOwner(tenantID, fileOwner)
	m, err := botFiles.Get(tenant, owner, ref)
	if err != nil {
		writeBotFileError(w, err, 0)
		return
	}
	if forceInline || strings.TrimSpace(fileOwner) != strings.TrimSpace(requesterUserID) {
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
	}
	writeJSON(w, http.StatusOK, botFileInfo(m))
}

// GetBotMailFileHandler GET /api/v1/bots/{id}/inbox/{noteID}/files/{name}
// returns a file another bot shared with a message, as {name,mime,size,data}
// (base64), so the receiver has the bytes as soon as the message arrives.
func GetBotMailFileHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		botID := strings.TrimSpace(r.PathValue("id"))
		if strings.EqualFold(botID, "main") || strings.EqualFold(botID, "primary") {
			botID = ""
		}
		f, data, fileOwner, err := svc.ReadBotMailFileWithOwner(r.Context(), principal.TenantID, principal.UserID, botID, r.PathValue("noteID"), r.PathValue("name"))
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		if f.Ref != "" {
			serveBotMailFileRef(w, principal.TenantID, principal.UserID, fileOwner, f.Ref, false)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"name": f.Name, "mime": f.MIME, "size": f.Size, "sha256": f.SHA, "data": base64.StdEncoding.EncodeToString(data)})
	}
}

// LocalBotsHandler: GET /api/v1/local-bots lists this user's GUI-hosted
// bots; PUT registers or refreshes one {name, device, capabilities};
// DELETE /api/v1/local-bots/{localID} removes one.
func LocalBotsHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		switch r.Method {
		case http.MethodGet:
			items, err := svc.ListLocalBots(r.Context(), principal.TenantID, principal.UserID)
			if err != nil {
				writeBotUserError(w, r, principal, err, "")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"items": items})
		case http.MethodPut:
			var in botmgmt.LocalBot
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_BOT", "invalid local bot")
				return
			}
			bot, err := svc.RegisterLocalBot(r.Context(), principal.TenantID, principal.UserID, in)
			if err != nil {
				writeBotUserError(w, r, principal, err, "")
				return
			}
			writeJSON(w, http.StatusOK, bot)
		case http.MethodDelete:
			if err := svc.RemoveLocalBot(r.Context(), principal.TenantID, principal.UserID, r.PathValue("localID")); err != nil {
				writeBotUserError(w, r, principal, err, "")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		}
	}
}

// BotFeedHandler GET|POST /api/v1/bots/feed is the person's display feed:
// every message between their bots, delegates and Hub-started runs, kept
// apart from what the bots' agents consume (acks never hide a note here).
// POST {"shown":[ids]} marks notes displayed; ?all=1 / "all" is history.
func BotFeedHandler(svc *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok || svc == nil {
			if ok {
				writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "bot settings store is unavailable")
			}
			return
		}
		var in struct {
			Shown []string `json:"shown"`
			All   bool     `json:"all"`
		}
		if r.Method == http.MethodPost {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_INPUT", "invalid feed request")
				return
			}
		} else {
			in.All = r.URL.Query().Get("all") == "1"
		}
		items, err := svc.BotFeed(r.Context(), principal.TenantID, principal.UserID, in.Shown, in.All)
		if err != nil {
			writeBotUserError(w, r, principal, err, "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}
