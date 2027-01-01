package httpapi

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/hub/internal/agentshare"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/device"
	"github.com/RapidAI/CodeClaw/hub/internal/eventnotify"
	"github.com/RapidAI/CodeClaw/hub/internal/notification"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type agentShareUsers struct {
	identity *auth.IdentityService
}

func (u agentShareUsers) LookupByContact(ctx context.Context, tenantID, contact string) (*agentshare.UserInfo, error) {
	if u.identity == nil {
		return nil, agentshare.ErrUserNotFound
	}
	userID := companionContactUserID(ctx, u.identity, tenantID, contact)
	if strings.TrimSpace(userID) == "" {
		return nil, agentshare.ErrUserNotFound
	}
	return u.LookupByID(ctx, tenantID, userID)
}

func (u agentShareUsers) LookupByID(ctx context.Context, tenantID, userID string) (*agentshare.UserInfo, error) {
	if u.identity == nil || strings.TrimSpace(userID) == "" {
		return nil, agentshare.ErrUserNotFound
	}
	repo := u.identity.UsersRepo()
	if repo == nil {
		return &agentshare.UserInfo{UserID: userID, Contact: userID}, nil
	}
	user, err := repo.GetByID(auth.WithTenant(ctx, tenantID), userID)
	if err != nil || user == nil {
		return &agentshare.UserInfo{UserID: userID, Contact: userID}, nil
	}
	contact := strings.TrimSpace(user.Email)
	if contact == "" {
		if phone, perr := u.identity.BoundPhoneNumberForUser(ctx, user); perr == nil {
			contact = strings.TrimSpace(phone)
		}
	}
	if contact == "" {
		contact = user.ID
	}
	return &agentshare.UserInfo{
		UserID:  user.ID,
		Contact: contact,
		Name:    contact,
	}, nil
}

type agentShareNotifier struct {
	svc *notification.Service
}

func (n agentShareNotifier) NotifyRequest(ctx context.Context, rel *agentshare.Relation) {
	if n.svc == nil || rel == nil || strings.TrimSpace(rel.ProviderUserID) == "" {
		return
	}
	sourceID := rel.ID + ":" + rel.ProviderUserID
	if existing, err := n.svc.FindBySource(ctx, notification.SourceAgentShareRequest, sourceID); err == nil && existing != nil {
		if existing.Status == notification.StatusPublished {
			return
		}
		_ = n.svc.DeleteNotification(ctx, existing.ID)
	}
	from := agentshare.PeerLabel(rel.ConsumerName, rel.ConsumerContact)
	if from == "" {
		from = "一位用户"
	}
	content := from + " 向你发起 Agent Share 申请，请求共享你的大模型能力。"
	if strings.TrimSpace(rel.Note) != "" {
		content += " 备注：" + strings.TrimSpace(rel.Note)
	}
	created, err := n.svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        "Agent Share 申请",
		Content:      content,
		Category:     notification.CategoryCustom,
		Priority:     notification.PriorityImportant,
		AudienceType: notification.AudienceUser,
		AudienceIDs:  []string{rel.ProviderUserID},
		CreatedBy:    "agent-share",
		Source:       notification.SourceAgentShareRequest,
		SourceID:     sourceID,
	})
	if err != nil {
		log.Printf("[agent-share] create request notification %s: %v", sourceID, err)
		return
	}
	if err := n.svc.PublishNotification(ctx, created.ID); err != nil {
		log.Printf("[agent-share] publish request notification %s: %v", sourceID, err)
	}
}

func (n agentShareNotifier) SettleRequest(ctx context.Context, rel *agentshare.Relation) {
	if n.svc == nil || rel == nil || rel.ID == "" {
		return
	}
	sourceID := rel.ID + ":" + rel.ProviderUserID
	if existing, err := n.svc.FindBySource(ctx, notification.SourceAgentShareRequest, sourceID); err == nil && existing != nil {
		_ = n.svc.RevokeNotification(ctx, existing.ID)
		_ = n.svc.DeleteNotification(ctx, existing.ID)
	}
}

func (n agentShareNotifier) NotifyResult(ctx context.Context, rel *agentshare.Relation, action string) {
	if n.svc == nil || rel == nil || strings.TrimSpace(rel.ConsumerUserID) == "" {
		return
	}
	peer := agentshare.PeerLabel(rel.ProviderName, rel.ProviderContact)
	if peer == "" {
		peer = "对方"
	}
	title := "Agent Share 申请结果"
	content := peer + " 已处理你的 Agent Share 申请。"
	switch action {
	case "accept":
		title = "Agent Share 申请已接受"
		content = peer + " 已接受你的 Agent Share 申请，已自动添加到大模型服务商列表。"
	case "reject":
		title = "Agent Share 申请已拒绝"
		content = peer + " 已拒绝你的 Agent Share 申请。"
	}
	sourceID := rel.ID + ":" + action + ":" + rel.ConsumerUserID
	created, err := n.svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        title,
		Content:      content,
		Category:     notification.CategoryCustom,
		Priority:     notification.PriorityNormal,
		AudienceType: notification.AudienceUser,
		AudienceIDs:  []string{rel.ConsumerUserID},
		CreatedBy:    "agent-share",
		Source:       notification.SourceAgentShareResult,
		SourceID:     sourceID,
	})
	if err == nil && created != nil {
		_ = n.svc.PublishNotification(ctx, created.ID)
	}
}

func (n agentShareNotifier) NotifyRevoked(ctx context.Context, rel *agentshare.Relation) {
	if n.svc == nil || rel == nil || strings.TrimSpace(rel.ConsumerUserID) == "" {
		return
	}
	peer := agentshare.PeerLabel(rel.ProviderName, rel.ProviderContact)
	if peer == "" {
		peer = "对方"
	}
	sourceID := rel.ID + ":revoked:" + rel.ConsumerUserID
	created, err := n.svc.CreateNotification(ctx, notification.CreateRequest{
		Title:        "Agent Share 已停用",
		Content:      peer + " 已停用对你的 Agent Share 分享，对应服务商已自动从列表中移除。",
		Category:     notification.CategoryCustom,
		Priority:     notification.PriorityImportant,
		AudienceType: notification.AudienceUser,
		AudienceIDs:  []string{rel.ConsumerUserID},
		CreatedBy:    "agent-share",
		Source:       notification.SourceAgentShareRevoked,
		SourceID:     sourceID,
	})
	if err == nil && created != nil {
		_ = n.svc.PublishNotification(ctx, created.ID)
	}
}

type agentShareBroadcaster struct {
	devices *device.Service
}

func (b agentShareBroadcaster) BroadcastToUser(ctx context.Context, userID, msgType string, payload any) {
	if b.devices == nil || strings.TrimSpace(userID) == "" {
		return
	}
	machines, err := b.devices.ListMachines(ctx, userID)
	if err != nil {
		return
	}
	env := map[string]any{
		"type":    msgType,
		"ts":      time.Now().Unix(),
		"payload": payload,
	}
	// Dual-emit unified hub.event alongside the legacy envelope for rolling
	// compatibility with older clients that only understand msgType directly.
	unifiedEnv := map[string]any{
		"type": eventnotify.WireType,
		"ts":   time.Now().UTC().Format(time.RFC3339),
		"payload": eventnotify.Event{
			Topic:  strings.TrimSpace(msgType),
			Scope:  eventnotify.ScopeUser,
			UserID: strings.TrimSpace(userID),
		},
	}
	for _, m := range machines {
		if m.MachineID == "" || !b.devices.IsMachineOnline(m.MachineID) {
			continue
		}
		_ = b.devices.SendToOnlineMachine(m.MachineID, env)
		if strings.TrimSpace(msgType) != "" {
			_ = b.devices.SendToOnlineMachine(m.MachineID, unifiedEnv)
		}
	}
}

// registerAgentShare wires the Hub Agent Share control plane and OpenAI data plane.
func registerAgentShare(
	mux *http.ServeMux,
	hubDB *sql.DB,
	identity *auth.IdentityService,
	deviceSvc *device.Service,
	notifSvc *notification.Service,
) *agentshare.Service {
	if mux == nil || hubDB == nil {
		return nil
	}
	secret := strings.TrimSpace(os.Getenv("MACLAW_AGENT_SHARE_SECRET"))
	if secret == "" {
		log.Printf("[agent-share] WARNING: MACLAW_AGENT_SHARE_SECRET not set; using default key (set env var in production)")
		secret = "maclaw-hub-agent-share-default-key"
	}
	st := agentshare.NewStore(hubDB, secret)
	if err := st.InitSchema(context.Background()); err != nil {
		log.Printf("[agent-share] init schema error: %v", err)
		return nil
	}
	svc := agentshare.NewService(
		st,
		agentShareUsers{identity: identity},
		agentShareNotifier{svc: notifSvc},
		agentShareBroadcaster{devices: deviceSvc},
	)
	h := &agentShareHTTPHandler{svc: svc, ident: identity, idSvc: identity}
	registerHubBusAgentShareService(svc, identity, h.cancelShareStreams)

	// Control-plane endpoints (authenticated via botMachine: machine or viewer token).
	mux.HandleFunc("POST /api/v1/agent-share/requests", h.handleCreateRequest)
	mux.HandleFunc("POST /api/v1/agent-share/self", h.handleCreateSelfShare)
	mux.HandleFunc("GET /api/v1/agent-share/consumed", h.handleListConsumed)
	mux.HandleFunc("DELETE /api/v1/agent-share/consumed/{id}", h.handleDeleteConsumed)
	mux.HandleFunc("GET /api/v1/agent-share/requests", h.handleListProvider)
	mux.HandleFunc("POST /api/v1/agent-share/requests/{id}/respond", h.handleRespondRequest)
	mux.HandleFunc("POST /api/v1/agent-share/grants/{id}/pause", h.handlePauseGrant)
	mux.HandleFunc("POST /api/v1/agent-share/grants/{id}/resume", h.handleResumeGrant)
	mux.HandleFunc("DELETE /api/v1/agent-share/grants/{id}", h.handleDeleteGrant)
	mux.HandleFunc("PUT /api/v1/agent-share/grants/{id}/models", h.handleSyncModels)

	// Data-plane OpenAI-compatible endpoints (authenticated via Bearer maclaw_as_xxx).
	mux.HandleFunc("GET /api/v1/agent-share/v1/models", h.handleOpenAIModels)
	mux.HandleFunc("POST /api/v1/agent-share/v1/chat/completions", h.handleOpenAIChatCompletions)

	if notifSvc != nil {
		notifSvc.RegisterActionHandler(notification.SourceAgentShareRequest, func(ctx context.Context, req notification.ActionExecutionRequest) (notification.ActionOutcome, error) {
			shareID := strings.Split(strings.TrimSpace(req.Notification.SourceID), ":")[0]
			if shareID == "" {
				return notification.ActionOutcome{}, fmt.Errorf("agent share id missing")
			}
			action := req.Action.ID
			if action == "decline" {
				action = "reject"
			}
			userID := strings.TrimSpace(req.UserID)
			if userID == "" {
				userID = MachineUserIDFromContext(ctx)
			}
			tenantID := store.NormalizeTenantID(MachineTenantIDFromContext(ctx))
			rel, err := svc.RespondRequest(ctx, tenantID, userID, req.MachineID, shareID, action)
			if err != nil {
				return notification.ActionOutcome{}, err
			}
			if action == "accept" || action == "reject" {
				tok := ""
				if action == "accept" {
					tok = svc.DecryptRelationToken(rel)
				}
				h.relayEventToConsumerHub(ctx, rel, action, tok, rel.Models)
			}
			msg := "已处理"
			switch action {
			case "accept":
				msg = "已接受"
			case "reject":
				msg = "已拒绝"
			case "ignore":
				msg = "已忽略"
			}
			return notification.ActionOutcome{
				Status:        "completed",
				ResultMessage: msg,
			}, nil
		})
	}

	return svc
}

type agentShareHTTPHandler struct {
	svc   *agentshare.Service
	ident botAuthenticator
	idSvc *auth.IdentityService

	streamsMu sync.Mutex
	streams   map[string]map[uint64]context.CancelFunc
	nextSeq   uint64
}

func (h *agentShareHTTPHandler) registerStream(shareID string, cancel context.CancelFunc) func() {
	h.streamsMu.Lock()
	if h.streams == nil {
		h.streams = map[string]map[uint64]context.CancelFunc{}
	}
	h.nextSeq++
	id := h.nextSeq
	if h.streams[shareID] == nil {
		h.streams[shareID] = map[uint64]context.CancelFunc{}
	}
	h.streams[shareID][id] = cancel
	h.streamsMu.Unlock()
	return func() {
		h.streamsMu.Lock()
		if m := h.streams[shareID]; m != nil {
			delete(m, id)
			if len(m) == 0 {
				delete(h.streams, shareID)
			}
		}
		h.streamsMu.Unlock()
	}
}

func (h *agentShareHTTPHandler) cancelShareStreams(shareID string) {
	h.streamsMu.Lock()
	m := h.streams[shareID]
	delete(h.streams, shareID)
	h.streamsMu.Unlock()
	for _, cancel := range m {
		cancel()
	}
}

func writeAgentShareError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, agentshare.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", err.Error())
	case errors.Is(err, agentshare.ErrSelfShare):
		writeError(w, http.StatusBadRequest, "SELF_SHARE", "不能向自己发起 Agent Share 申请")
	case errors.Is(err, agentshare.ErrUserNotFound):
		writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "未找到对应邮箱或手机号的用户")
	case errors.Is(err, agentshare.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Agent Share 记录不存在")
	case errors.Is(err, agentshare.ErrForbidden):
		writeError(w, http.StatusForbidden, "FORBIDDEN", "无权操作该 Agent Share")
	case errors.Is(err, agentshare.ErrRateLimited):
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁，请稍后再试")
	case errors.Is(err, agentshare.ErrAlreadyExists):
		writeError(w, http.StatusConflict, "ALREADY_EXISTS", "已存在与该用户的 Agent Share")
	case errors.Is(err, agentshare.ErrInvalidState):
		writeError(w, http.StatusConflict, "INVALID_STATE", "当前状态不允许该操作")
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
	}
}

func (h *agentShareHTTPHandler) handleCreateRequest(w http.ResponseWriter, r *http.Request) {
	principal, ok := botMachine(w, r, h.ident)
	if !ok {
		return
	}
	var in struct {
		Contact string `json:"contact"`
		Note    string `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
		return
	}
	tenantID := store.NormalizeTenantID(principal.TenantID)
	rel, err := h.svc.CreateRequestFromMachine(r.Context(), tenantID, principal.UserID, principal.MachineID, in.Contact, in.Note)
	if errors.Is(err, agentshare.ErrUserNotFound) {
		// Not found locally: try resolving target user's home Hub via HubCenter federation.
		rel, err = h.createFederatedRequest(r.Context(), tenantID, principal.UserID, in.Contact, in.Note)
	}
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "relation": rel})
}

func (h *agentShareHTTPHandler) handleCreateSelfShare(w http.ResponseWriter, r *http.Request) {
	principal, ok := botMachine(w, r, h.ident)
	if !ok {
		return
	}
	if strings.TrimSpace(principal.MachineID) == "" {
		writeError(w, http.StatusBadRequest, "MISSING_MACHINE_ID", "创建本机 Agent Share 需要实例机器标识，请先连接 Hub 后重试")
		return
	}
	var in struct {
		Note string `json:"note"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
	}
	tenantID := store.NormalizeTenantID(principal.TenantID)
	rel, err := h.svc.CreateSelfShare(r.Context(), tenantID, principal.UserID, principal.MachineID, in.Note)
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "relation": rel})
}

func (h *agentShareHTTPHandler) handleListConsumed(w http.ResponseWriter, r *http.Request) {
	principal, ok := botMachine(w, r, h.ident)
	if !ok {
		return
	}
	items, err := h.svc.ListConsumerRelations(r.Context(), store.NormalizeTenantID(principal.TenantID), principal.UserID)
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": items})
}

func (h *agentShareHTTPHandler) handleDeleteConsumed(w http.ResponseWriter, r *http.Request) {
	principal, ok := botMachine(w, r, h.ident)
	if !ok {
		return
	}
	shareID := strings.TrimSpace(r.PathValue("id"))
	rel, err := h.svc.DeleteConsumed(r.Context(), store.NormalizeTenantID(principal.TenantID), principal.UserID, shareID)
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	h.cancelShareStreams(shareID)
	h.relayEventToProviderHub(r.Context(), rel, "revoke_by_consumer")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "relation": rel})
}

func (h *agentShareHTTPHandler) handleListProvider(w http.ResponseWriter, r *http.Request) {
	principal, ok := botMachine(w, r, h.ident)
	if !ok {
		return
	}
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	items, err := h.svc.ListProviderRelations(r.Context(), store.NormalizeTenantID(principal.TenantID), principal.UserID, statusFilter)
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": items})
}

func (h *agentShareHTTPHandler) handleRespondRequest(w http.ResponseWriter, r *http.Request) {
	principal, ok := botMachine(w, r, h.ident)
	if !ok {
		return
	}
	shareID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
		return
	}
	rel, err := h.svc.RespondRequest(r.Context(), store.NormalizeTenantID(principal.TenantID), principal.UserID, principal.MachineID, shareID, in.Action)
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	if action := strings.ToLower(strings.TrimSpace(in.Action)); action == "accept" || action == "reject" {
		tok := ""
		if action == "accept" {
			tok = h.svc.DecryptRelationToken(rel)
		}
		h.relayEventToConsumerHub(r.Context(), rel, action, tok, rel.Models)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "relation": rel})
}

func (h *agentShareHTTPHandler) handlePauseGrant(w http.ResponseWriter, r *http.Request) {
	principal, ok := botMachine(w, r, h.ident)
	if !ok {
		return
	}
	shareID := strings.TrimSpace(r.PathValue("id"))
	rel, err := h.svc.PauseGrant(r.Context(), store.NormalizeTenantID(principal.TenantID), principal.UserID, shareID)
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	h.cancelShareStreams(shareID)
	h.relayEventToConsumerHub(r.Context(), rel, "pause", "", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "relation": rel})
}

func (h *agentShareHTTPHandler) handleResumeGrant(w http.ResponseWriter, r *http.Request) {
	principal, ok := botMachine(w, r, h.ident)
	if !ok {
		return
	}
	shareID := strings.TrimSpace(r.PathValue("id"))
	rel, err := h.svc.ResumeGrant(r.Context(), store.NormalizeTenantID(principal.TenantID), principal.UserID, principal.MachineID, shareID)
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	h.relayEventToConsumerHub(r.Context(), rel, "resume", "", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "relation": rel})
}

func (h *agentShareHTTPHandler) handleDeleteGrant(w http.ResponseWriter, r *http.Request) {
	principal, ok := botMachine(w, r, h.ident)
	if !ok {
		return
	}
	shareID := strings.TrimSpace(r.PathValue("id"))
	rel, err := h.svc.DeleteGrant(r.Context(), store.NormalizeTenantID(principal.TenantID), principal.UserID, shareID)
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	h.cancelShareStreams(shareID)
	h.relayEventToConsumerHub(r.Context(), rel, "revoke", "", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "relation": rel})
}

func (h *agentShareHTTPHandler) handleSyncModels(w http.ResponseWriter, r *http.Request) {
	principal, ok := botMachine(w, r, h.ident)
	if !ok {
		return
	}
	shareID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Models []agentshare.ExposedModel `json:"models"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
		return
	}
	rel, err := h.svc.SyncExposedModels(r.Context(), store.NormalizeTenantID(principal.TenantID), principal.UserID, principal.MachineID, shareID, in.Models)
	if err != nil {
		writeAgentShareError(w, err)
		return
	}
	h.relayEventToConsumerHub(r.Context(), rel, "models_updated", "", rel.Models)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "relation": rel})
}

func writeOpenAIError(w http.ResponseWriter, status int, errType, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
			"code":    code,
		},
	})
}

func extractAgentShareBearerToken(r *http.Request) string {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return strings.TrimSpace(authz[7:])
	}
	return ""
}

var (
	agentShareBufReaderPool = sync.Pool{
		New: func() any { return bufio.NewReaderSize(nil, 32<<10) },
	}
	agentShareCopyBufPool = sync.Pool{
		New: func() any {
			b := make([]byte, 16<<10)
			return &b
		},
	}
	agentShareGzipWriterPool = sync.Pool{
		New: func() any {
			w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
			return w
		},
	}
)

func compressRelayBodyIfWorthwhile(body []byte) ([]byte, string) {
	if len(body) < 1024 {
		return body, ""
	}
	var buf bytes.Buffer
	buf.Grow(len(body) / 3)
	gz := agentShareGzipWriterPool.Get().(*gzip.Writer)
	gz.Reset(&buf)
	_, werr := gz.Write(body)
	cerr := gz.Close()
	gz.Reset(io.Discard)
	agentShareGzipWriterPool.Put(gz)
	if werr != nil || cerr != nil || buf.Len() >= len(body) {
		return body, ""
	}
	return buf.Bytes(), "gzip"
}

func (h *agentShareHTTPHandler) authenticateOpenAI(w http.ResponseWriter, r *http.Request, includeModels bool) (*agentshare.Relation, bool) {
	raw := extractAgentShareBearerToken(r)
	if raw == "" {
		writeOpenAIError(w, http.StatusUnauthorized, "authentication_error", "missing_api_key", "Missing Agent Share bearer token")
		return nil, false
	}
	var (
		rel *agentshare.Relation
		err error
	)
	if includeModels {
		rel, err = h.svc.AuthenticateShareToken(r.Context(), raw)
	} else {
		rel, err = h.svc.AuthenticateShareTokenLite(r.Context(), raw)
	}
	if err != nil || rel == nil || rel.Status == agentshare.StatusRevoked {
		writeOpenAIError(w, http.StatusUnauthorized, "authentication_error", "agent_share_revoked", "该 Agent Share 已被对方停用")
		return nil, false
	}
	if rel.Status == agentshare.StatusPaused {
		writeOpenAIError(w, http.StatusForbidden, "permission_error", "agent_share_paused", "该 Agent Share 已被对方暂停")
		return nil, false
	}
	if rel.Status != agentshare.StatusActive {
		writeOpenAIError(w, http.StatusForbidden, "permission_error", "agent_share_inactive", "Agent Share 当前不可用")
		return nil, false
	}
	return rel, true
}

func (h *agentShareHTTPHandler) handleOpenAIModels(w http.ResponseWriter, r *http.Request) {
	rel, ok := h.authenticateOpenAI(w, r, true)
	if !ok {
		return
	}
	type modelEntry struct {
		ID              string `json:"id"`
		Object          string `json:"object"`
		Created         int64  `json:"created"`
		OwnedBy         string `json:"owned_by"`
		ContextLength   int    `json:"context_length,omitempty"`
		MaxOutputTokens int    `json:"max_output_tokens,omitempty"`
	}
	data := make([]modelEntry, 0, len(rel.Models))
	for _, m := range rel.Models {
		if !m.Enabled || strings.TrimSpace(m.ExposedModelID) == "" {
			continue
		}
		data = append(data, modelEntry{
			ID:              m.ExposedModelID,
			Object:          "model",
			Created:         m.UpdatedAt / 1000,
			OwnedBy:         "agent-share",
			ContextLength:   m.ContextLength,
			MaxOutputTokens: m.MaxOutputTokens,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data":   data,
	})
}

type agentShareRelayRespHeader struct {
	Status        int    `json:"status"`
	ContentType   string `json:"content_type"`
	ResolvedModel string `json:"resolved_model,omitempty"`
}

func readRelayBodyBounded(r io.Reader, contentLength, maxBytes int64) ([]byte, error) {
	lr := io.LimitReader(r, maxBytes+1)
	if contentLength > 0 {
		capHint := contentLength
		if capHint > maxBytes+1 {
			capHint = maxBytes + 1
		}
		var buf bytes.Buffer
		buf.Grow(int(capHint))
		if _, err := buf.ReadFrom(lr); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	return io.ReadAll(lr)
}

func (h *agentShareHTTPHandler) handleOpenAIChatCompletions(w http.ResponseWriter, r *http.Request) {
	rel, ok := h.authenticateOpenAI(w, r, false)
	if !ok {
		return
	}
	const maxRelayBodyBytes = 16 << 20
	body, err := readRelayBodyBounded(r.Body, r.ContentLength, maxRelayBodyBytes)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "read_body_failed", "Failed to read request body")
		return
	}
	if len(body) == 0 {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "empty_body", "Request body is empty")
		return
	}
	if len(body) > maxRelayBodyBytes {
		writeOpenAIError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", "请求体超过 16MB 限制")
		return
	}
	// If the consumer already sent a gzip-compressed JSON body, pass the compressed bytes
	// straight through to the provider tunnel with zero decompress/recompress CPU on Hub.
	// Otherwise compress bodies >= 1 KiB with gzip.BestSpeed to cut tunnel uplink traffic ~75-85%.
	wireBody := body
	wireEncoding := ""
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		wireEncoding = "gzip"
	} else {
		wireBody, wireEncoding = compressRelayBodyIfWorthwhile(body)
	}

	streamCtx, streamCancel := context.WithCancel(r.Context())
	defer streamCancel()
	unregisterStream := h.registerStream(rel.ID, streamCancel)
	defer unregisterStream()

	key := localRelayKey(rel.TenantID, rel.ProviderUserID)
	// Pipeline wireBody immediately behind the OpAgentShareChat header line (0-RTT),
	// eliminating a full Hub<->Provider WAN round-trip before the provider calls upstream LLM.
	stream, _, err := localRelay.OpenOnWithPayload(streamCtx, key, rel.ProviderMachineID, localrelay.Request{
		Op:       localrelay.OpAgentShareChat,
		ShareID:  rel.ID,
		Size:     int64(len(wireBody)),
		Encoding: wireEncoding,
	}, wireBody)
	if err != nil {
		// Strict routing when ProviderMachineID is pinned (essential for multi-instance same-account sharing:
		// never fall back to a different instance that might be the consumer itself or hold different models).
		writeOpenAIError(w, http.StatusServiceUnavailable, "api_error", "agent_share_provider_offline", "对方指定的 MaClaw 实例当前不在线，无法调用 Agent Share")
		return
	}
	defer stream.Close()

	// Cancel the tunnel stream immediately if the HTTP client disconnects or the grant is paused/revoked.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-streamCtx.Done():
			_ = stream.Close()
		case <-done:
		}
	}()

	br := agentShareBufReaderPool.Get().(*bufio.Reader)
	br.Reset(stream)
	defer func() {
		br.Reset(nil)
		agentShareBufReaderPool.Put(br)
	}()

	hdrLine, isPrefix, err := br.ReadLine()
	if err != nil || isPrefix || len(hdrLine) > 16<<10 {
		writeOpenAIError(w, http.StatusBadGateway, "api_error", "agent_share_relay_read_failed", "读取对方响应头失败")
		return
	}
	var hdr agentShareRelayRespHeader
	if err := json.Unmarshal(hdrLine, &hdr); err != nil {
		writeOpenAIError(w, http.StatusBadGateway, "api_error", "agent_share_relay_invalid_header", "对方返回了无效的响应头")
		return
	}
	if hdr.Status <= 0 {
		hdr.Status = http.StatusOK
	}
	if hdr.ContentType == "" {
		hdr.ContentType = "application/json"
	}
	if hdr.ResolvedModel != "" {
		w.Header().Set("X-AgentShare-Resolved-Model", hdr.ResolvedModel)
	}
	w.Header().Set("Content-Type", hdr.ContentType)
	isSSE := strings.Contains(strings.ToLower(hdr.ContentType), "text/event-stream")
	if isSSE {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
	}
	w.WriteHeader(hdr.Status)

	bufPtr := agentShareCopyBufPool.Get().(*[]byte)
	defer agentShareCopyBufPool.Put(bufPtr)
	buf := *bufPtr

	if !isSSE {
		_, _ = io.CopyBuffer(w, br, buf)
		return
	}
	flusher, canFlush := w.(http.Flusher)
	for {
		n, rerr := br.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}
