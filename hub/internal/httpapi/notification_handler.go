package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/notification"
)

// NotificationHandler provides HTTP handlers for admin notification endpoints.
type NotificationHandler struct {
	svc *notification.Service
}

// NewNotificationHandler creates a new NotificationHandler.
func NewNotificationHandler(svc *notification.Service) *NotificationHandler {
	return &NotificationHandler{svc: svc}
}

// ---------------------------------------------------------------------------
// POST /api/v1/admin/notifications — Create notification (requireAdmin)
// ---------------------------------------------------------------------------

type createNotificationRequest struct {
	Title         string   `json:"title"`
	Content       string   `json:"content"`
	Category      string   `json:"category"`
	Priority      string   `json:"priority"`
	AudienceType  string   `json:"audience_type"`
	AudienceIDs   []string `json:"audience_ids"`
	Status        string   `json:"status"`
	IMPush        bool     `json:"im_push"`
	Pinned        bool     `json:"pinned"`
	PinnedForever bool     `json:"pinned_forever"`
	LinkURL       string   `json:"link_url"`
	ButtonText    string   `json:"button_text"`
	// DisplayRepeat / DisplayCycle are the floating-banner schedule. They
	// must be decoded here: this DTO is separate from notification.CreateRequest,
	// and encoding/json drops fields it does not know. An omitted repeat still
	// means once, which the service applies.
	DisplayRepeat string                            `json:"display_repeat"`
	DisplayCycle  string                            `json:"display_cycle"`
	DisplayLimit  int                               `json:"display_limit"`
	SourceLang    string                            `json:"source_lang"`
	TargetLangs   []string                          `json:"target_langs"`
	Actions       []notification.NotificationAction `json:"actions,omitempty"`
	PublishAt     *string                           `json:"publish_at,omitempty"`
	ExpireAt      *string                           `json:"expire_at,omitempty"`
}

// HandleCreateNotification handles POST /api/v1/admin/notifications.
func (h *NotificationHandler) HandleCreateNotification(w http.ResponseWriter, r *http.Request) {
	// Limit request body to 1MB to prevent OOM from oversized payloads.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req createNotificationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body: "+err.Error())
		return
	}

	// Resolve admin identity for created_by field.
	createdBy := "admin"
	if admin := AdminFromContext(r.Context()); admin != nil && strings.TrimSpace(admin.ID) != "" {
		createdBy = admin.ID
	}

	// Parse optional time fields.
	var publishAt *time.Time
	if req.PublishAt != nil && strings.TrimSpace(*req.PublishAt) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.PublishAt))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PUBLISH_AT", "publish_at must be RFC3339 format")
			return
		}
		publishAt = &t
	}

	var expireAt *time.Time
	if req.ExpireAt != nil && strings.TrimSpace(*req.ExpireAt) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.ExpireAt))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_EXPIRE_AT", "expire_at must be RFC3339 format")
			return
		}
		expireAt = &t
	}

	createReq := notification.CreateRequest{
		Title:         req.Title,
		Content:       req.Content,
		Category:      notification.Category(req.Category),
		Priority:      notification.Priority(req.Priority),
		AudienceType:  notification.AudienceType(req.AudienceType),
		AudienceIDs:   req.AudienceIDs,
		IMPush:        req.IMPush,
		Pinned:        req.Pinned,
		PinnedForever: req.PinnedForever,
		LinkURL:       req.LinkURL,
		ButtonText:    req.ButtonText,
		DisplayRepeat: req.DisplayRepeat,
		DisplayCycle:  req.DisplayCycle,
		DisplayLimit:  req.DisplayLimit,
		SourceLang:    req.SourceLang,
		TargetLangs:   req.TargetLangs,
		Actions:       req.Actions,
		CreatedBy:     createdBy,
		PublishAt:     publishAt,
		ExpireAt:      expireAt,
	}

	requestedStatus := notification.Status(strings.TrimSpace(req.Status))
	if requestedStatus != "" && requestedStatus != notification.StatusDraft && requestedStatus != notification.StatusPublished {
		writeError(w, http.StatusBadRequest, "INVALID_STATUS", "status must be draft or published")
		return
	}

	n, err := h.svc.CreateNotification(r.Context(), createReq)
	if err != nil {
		if isNotificationValidationError(err) {
			writeError(w, http.StatusBadRequest, "NOTIFICATION_VALIDATION_FAILED", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "NOTIFICATION_CREATE_FAILED", err.Error())
		return
	}

	shouldPublish := requestedStatus != notification.StatusDraft && (publishAt == nil || !publishAt.After(time.Now().UTC()))
	if shouldPublish {
		if err := h.svc.PublishNotification(r.Context(), n.ID); err != nil {
			writeError(w, http.StatusInternalServerError, "NOTIFICATION_PUBLISH_FAILED", err.Error())
			return
		}
		if refreshed, err := h.svc.GetByID(r.Context(), n.ID); err == nil && refreshed != nil {
			n = refreshed
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":           true,
		"notification": n,
	})
}

// ---------------------------------------------------------------------------
// GET /api/v1/admin/notifications — List notifications with stats (requireAdmin)
// ---------------------------------------------------------------------------

// HandleListNotifications handles GET /api/v1/admin/notifications.
func (h *NotificationHandler) HandleListNotifications(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	status := notification.Status(strings.TrimSpace(q.Get("status")))
	category := notification.Category(strings.TrimSpace(q.Get("category")))

	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}

	filter := notification.ListFilter{
		Status:   status,
		Category: category,
		Offset:   offset,
		Limit:    limit,
		// The admin console manages admin-created notices only.
		ExcludeSources: notification.SubsystemSources,
	}

	notifications, err := h.svc.ListNotifications(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "NOTIFICATION_LIST_FAILED", err.Error())
		return
	}

	// Real total so the admin console can paginate. len(items) is only the
	// current page once limit/offset are applied.
	total, err := h.svc.CountNotifications(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "NOTIFICATION_LIST_FAILED", err.Error())
		return
	}

	// Batch read stats for all published notifications on this page (eliminates N+1 queries).
	type notificationWithStats struct {
		*notification.Notification
		Stats *notification.ReadStats `json:"stats,omitempty"`
	}

	published := make([]*notification.Notification, 0, len(notifications))
	for _, n := range notifications {
		if n != nil && n.Status == notification.StatusPublished {
			published = append(published, n)
		}
	}
	statsByID, _ := h.svc.GetReadStatsBatch(r.Context(), published)

	items := make([]notificationWithStats, 0, len(notifications))
	for _, n := range notifications {
		item := notificationWithStats{Notification: n}
		if n.Status == notification.StatusPublished && statsByID != nil {
			item.Stats = statsByID[n.ID]
		}
		items = append(items, item)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"items": items,
		"total": total,
	})
}

// ---------------------------------------------------------------------------
// GET /api/v1/admin/notifications/{id} — Get notification detail + stats (requireAdmin)
// ---------------------------------------------------------------------------

// HandleGetNotification handles GET /api/v1/admin/notifications/{id}.
func (h *NotificationHandler) HandleGetNotification(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "NOTIFICATION_ID_REQUIRED", "notification id is required")
		return
	}

	n, err := h.svc.GetByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "NOTIFICATION_GET_FAILED", err.Error())
		return
	}
	if n == nil {
		writeError(w, http.StatusNotFound, "NOTIFICATION_NOT_FOUND", "notification not found")
		return
	}

	stats, _ := h.svc.GetReadStats(r.Context(), id)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"notification": n,
		"stats":        stats,
	})
}

// ---------------------------------------------------------------------------
// POST /api/v1/admin/notifications/{id}/revoke — Revoke notification (requireAdmin)
// ---------------------------------------------------------------------------

// HandleRevokeNotification handles POST /api/v1/admin/notifications/{id}/revoke.
func (h *NotificationHandler) HandleRevokeNotification(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "NOTIFICATION_ID_REQUIRED", "notification id is required")
		return
	}

	if err := h.svc.RevokeNotification(r.Context(), id); err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeError(w, http.StatusNotFound, "NOTIFICATION_NOT_FOUND", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "NOTIFICATION_REVOKE_FAILED", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "notification revoked",
	})
}

// ---------------------------------------------------------------------------
// DELETE /api/v1/admin/notifications/{id} — Delete inactive notification (requireAdmin)
// ---------------------------------------------------------------------------

// HandleDeleteNotification handles DELETE /api/v1/admin/notifications/{id}.
func (h *NotificationHandler) HandleDeleteNotification(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "NOTIFICATION_ID_REQUIRED", "notification id is required")
		return
	}

	if err := h.svc.DeleteNotification(r.Context(), id); err != nil {
		switch {
		case strings.Contains(err.Error(), "not found"):
			writeError(w, http.StatusNotFound, "NOTIFICATION_NOT_FOUND", err.Error())
		case strings.Contains(err.Error(), "must be revoked"):
			writeError(w, http.StatusBadRequest, "NOTIFICATION_DELETE_NOT_ALLOWED", err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "NOTIFICATION_DELETE_FAILED", err.Error())
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "notification deleted",
	})
}

// ---------------------------------------------------------------------------
// GET /api/v1/notifications/unread — Client pull unread (machine auth)
// ---------------------------------------------------------------------------

// HandleUnread handles GET /api/v1/notifications/unread.
// Supports weak ETag / If-None-Match (HTTP 304 Not Modified) to minimize
// bandwidth and client JSON decoding on periodic fallback syncs.
func (h *NotificationHandler) HandleUnread(w http.ResponseWriter, r *http.Request) {
	machineID := MachineIDFromContext(r.Context())
	if machineID == "" {
		writeError(w, http.StatusUnauthorized, "MACHINE_UNAUTHORIZED", "machine auth required")
		return
	}

	limit := 10
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil && v > 0 && v <= 30 {
			limit = v
		}
	}

	notifications, err := h.svc.GetUnreadForMachine(r.Context(), machineID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "NOTIFICATION_UNREAD_FAILED", err.Error())
		return
	}
	if notifications == nil {
		notifications = []notification.ClientNotification{}
	}

	writeJSONWithETag(w, r, http.StatusOK, notifications)
}

// ---------------------------------------------------------------------------
// GET /api/v1/notifications/pinned — Client pull pinned messages (machine auth)
// ---------------------------------------------------------------------------

// HandlePinned handles GET /api/v1/notifications/pinned. It returns the
// permanent pin first, then the latest regular pinned messages, so the GUI
// banner can play them left to right. Supports ETag / If-None-Match (304).
func (h *NotificationHandler) HandlePinned(w http.ResponseWriter, r *http.Request) {
	machineID := MachineIDFromContext(r.Context())
	if machineID == "" {
		writeError(w, http.StatusUnauthorized, "MACHINE_UNAUTHORIZED", "machine auth required")
		return
	}

	notifications, err := h.svc.GetPinnedForMachine(r.Context(), machineID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "NOTIFICATION_PINNED_FAILED", err.Error())
		return
	}

	if notifications == nil {
		notifications = []notification.ClientNotification{}
	}

	writeJSONWithETag(w, r, http.StatusOK, map[string]any{
		"ok":    true,
		"items": notifications,
	})
}

// ---------------------------------------------------------------------------
// POST /api/v1/notifications/{id}/actions/{action_id} — Execute action (machine auth)
// ---------------------------------------------------------------------------

type executeNotificationActionRequest struct {
	Params map[string]any `json:"params,omitempty"`
}

// HandleExecuteAction handles POST /api/v1/notifications/{id}/actions/{action_id}.
// This provides a single, uniform cross-client endpoint for executing any
// declarative notification action and broadcasting its settled state to all
// connected clients of the user.
func (h *NotificationHandler) HandleExecuteAction(w http.ResponseWriter, r *http.Request) {
	machineID := MachineIDFromContext(r.Context())
	if machineID == "" {
		writeError(w, http.StatusUnauthorized, "MACHINE_UNAUTHORIZED", "machine auth required")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	actionID := strings.TrimSpace(r.PathValue("action_id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "NOTIFICATION_ID_REQUIRED", "notification id is required")
		return
	}
	if actionID == "" {
		writeError(w, http.StatusBadRequest, "ACTION_ID_REQUIRED", "action id is required")
		return
	}

	var req executeNotificationActionRequest
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body: "+err.Error())
			return
		}
	}

	result, err := h.svc.ExecuteAction(r.Context(), machineID, id, actionID, req.Params)
	if err != nil {
		msg := err.Error()
		switch {
		case errors.Is(err, notification.ErrNotificationForbidden):
			writeError(w, http.StatusForbidden, "NOTIFICATION_FORBIDDEN", msg)
		case strings.Contains(msg, "not found"):
			writeError(w, http.StatusNotFound, "NOTIFICATION_NOT_FOUND", msg)
		case strings.Contains(msg, "unknown action") || strings.Contains(msg, "is required"):
			writeError(w, http.StatusBadRequest, "NOTIFICATION_ACTION_INVALID", msg)
		case strings.Contains(msg, "no longer active") || strings.Contains(msg, "expired"):
			writeError(w, http.StatusConflict, "NOTIFICATION_INACTIVE", msg)
		default:
			writeError(w, http.StatusInternalServerError, "NOTIFICATION_ACTION_FAILED", msg)
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"notification_id": result.NotificationID,
		"action_state":    result.ActionState,
		"revoked":         result.Revoked,
		"followup_target": result.FollowupTarget,
	})
}

// ---------------------------------------------------------------------------
// POST /api/v1/notifications/{id}/read — Client mark single as read (machine auth)
// ---------------------------------------------------------------------------

// HandleMarkRead handles POST /api/v1/notifications/{id}/read.
func (h *NotificationHandler) HandleMarkRead(w http.ResponseWriter, r *http.Request) {
	machineID := MachineIDFromContext(r.Context())
	if machineID == "" {
		writeError(w, http.StatusUnauthorized, "MACHINE_UNAUTHORIZED", "machine auth required")
		return
	}

	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "NOTIFICATION_ID_REQUIRED", "notification id is required")
		return
	}

	if err := h.svc.MarkRead(r.Context(), machineID, id); err != nil {
		writeError(w, http.StatusInternalServerError, "NOTIFICATION_READ_FAILED", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------------------
// POST /api/v1/notifications/read-all — Client mark all as read (machine auth)
// ---------------------------------------------------------------------------

// HandleMarkAllRead handles POST /api/v1/notifications/read-all.
func (h *NotificationHandler) HandleMarkAllRead(w http.ResponseWriter, r *http.Request) {
	machineID := MachineIDFromContext(r.Context())
	if machineID == "" {
		writeError(w, http.StatusUnauthorized, "MACHINE_UNAUTHORIZED", "machine auth required")
		return
	}

	if err := h.svc.MarkAllRead(r.Context(), machineID); err != nil {
		writeError(w, http.StatusInternalServerError, "NOTIFICATION_READ_ALL_FAILED", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------------------
// POST /api/v1/notifications/cascade — HubCenter cascade push (requireGlobalAdmin)
// ---------------------------------------------------------------------------

// HandleCascade handles POST /api/v1/notifications/cascade.
// This is the HubCenter cascade push entry point. HubCenter uses a global admin
// token to push notifications to individual Hub instances. The handler delegates
// to Service.CreateFromCascade which handles idempotency internally: if a
// notification with the same source+source_id already exists, it is updated
// rather than duplicated.
func (h *NotificationHandler) HandleCascade(w http.ResponseWriter, r *http.Request) {
	// Limit request body to 1MB to prevent OOM from oversized cascade payloads.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req notification.CascadeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body: "+err.Error())
		return
	}

	switch strings.TrimSpace(req.Action) {
	case "revoke":
		if strings.TrimSpace(req.NotificationID) == "" {
			writeError(w, http.StatusBadRequest, "NOTIFICATION_ID_REQUIRED", "notification_id is required")
			return
		}
		if err := h.svc.RevokeFromCascade(r.Context(), req.NotificationID); err != nil {
			writeError(w, http.StatusInternalServerError, "CASCADE_REVOKE_FAILED", "cascade revoke failed: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	case "", "new":
	default:
		writeError(w, http.StatusBadRequest, "INVALID_CASCADE_ACTION", "unsupported cascade action")
		return
	}

	if req.Notification == nil {
		writeError(w, http.StatusBadRequest, "NOTIFICATION_REQUIRED", "notification field is required")
		return
	}

	if err := h.svc.CreateFromCascade(r.Context(), req); err != nil {
		writeError(w, http.StatusInternalServerError, "CASCADE_FAILED", "cascade push failed: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// writeJSONWithETag serializes v once, attaches a weak ETag header, and answers
// HTTP 304 Not Modified when the client's If-None-Match matches.
func writeJSONWithETag(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "ENCODE_FAILED", err.Error())
		return
	}
	sum := sha256.Sum256(raw)
	etag := `W/"` + hex.EncodeToString(sum[:12]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && (inm == etag || strings.TrimPrefix(inm, "W/") == strings.TrimPrefix(etag, "W/")) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// isNotificationValidationError checks whether the error is a service-layer
// validation error (title/content/category/audience/priority constraints,
// plus the pinned-card link/button and declarative action constraints).
func isNotificationValidationError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "is required") ||
		strings.Contains(msg, "exceeds") ||
		strings.Contains(msg, "invalid category") ||
		strings.Contains(msg, "invalid audience_type") ||
		strings.Contains(msg, "invalid priority") ||
		strings.Contains(msg, "link_url") ||
		strings.Contains(msg, "button_text") ||
		strings.Contains(msg, "display_repeat") ||
		strings.Contains(msg, "display_cycle") ||
		strings.Contains(msg, "display_limit") ||
		strings.Contains(msg, "action ") ||
		strings.Contains(msg, "action[") ||
		strings.Contains(msg, "actions exceeds") ||
		strings.Contains(msg, "duplicate action")
}
