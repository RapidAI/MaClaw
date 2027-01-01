package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	coreskill "github.com/RapidAI/CodeClaw/corelib/skill"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubs"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/mail"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skill"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

// SkillMarketHandlers 处理 SkillMarket 相关的 HTTP 请求。
type SkillMarketHandlers struct {
	store            *skillmarket.Store
	skillStore       *skill.SkillStore
	userSvc          *skillmarket.UserService
	creditsSvc       *skillmarket.CreditsService
	processor        *skillmarket.Processor
	ratingSvc        *skillmarket.RatingService
	trialMgr         *skillmarket.TrialManager
	searchSvc        *skillmarket.SearchService
	leaderboardSvc   *skillmarket.LeaderboardService
	apiKeySvc        *skillmarket.APIKeyPoolService
	refundSvc        *skillmarket.RefundService
	rateLimiter      *skillmarket.RateLimiter
	authSvc          *skillmarket.AuthService
	settings         store.SystemSettingsRepository
	rsaPrivKey       *rsa.PrivateKey
	pendingDir       string
	dataDir          string
	petStoreSync     petStoreSyncRecorder
	expertMarketSync expertMarketSyncRecorder
	petStoreMailer   mail.Mailer
	hubVerifier      hubViewerMachineVerifier
	hubSecrets       hubSecretVerifier
	suitePurchaseMu  sync.Mutex

	// tokenBank is the Token Bank ledger/withdrawal/gift repository (§6.1).
	// It is held as the narrow view interface the handlers actually use, so a
	// deployment without the LLM module can leave it nil and get a clean 503
	// instead of a panic.
	tokenBank tokenBankRepoView
	// nodeID pins gift links and replication to this HubCenter node. A claim is
	// a conditional UPDATE against the origin node's database, so a link minted
	// here has to record which node decides it.
	nodeID string
	// tokenBankLLM is the registry half of Token Bank: publishing a share's
	// models, pausing them, rotating their key and withdrawing them (§3.2).
	// Held as the narrow publish view so a node without the LLM module leaves
	// it nil and gets a clear 503 instead of a panic.
	tokenBankLLM tokenBankPublishView
	// tokenBankGroups validates that a pull targets a service group which
	// actually routes Token Bank traffic. It is filled from the publisher when
	// that publisher can answer, and may be set on its own in tests.
	tokenBankGroups tokenBankGroupChecker
	// tokenBankOrigin routes a gift claim to the node that created the link.
	// Nil on a single node: links created here carry this node's id and are
	// claimed locally. A foreign origin with no directory is refused.
	tokenBankOrigin tokenBankOriginDirectory
}

type hubViewerMachineVerifier interface {
	AuthenticateViewerMachine(ctx context.Context, hubID, viewerToken, machineID string) (*hubs.ViewerMachinePrincipal, error)
}

// SkillMarket upload auth mode constants.
// Configurable via system setting key "skillmarket_upload_auth_mode".
const (
	// UploadAuthModeBoth allows both token and email-only upload (default, transition period).
	UploadAuthModeBoth = "both"
	// UploadAuthModeToken requires a valid session token for upload.
	UploadAuthModeToken = "token"
	// UploadAuthModeEmail allows email-only upload (no token required).
	UploadAuthModeEmail = "email"

	skillmarketUploadAuthModeKey = "skillmarket_upload_auth_mode"
)

// SkillMarketConfig 是创建 SkillMarketHandlers 所需的配置。
type SkillMarketConfig struct {
	Store            *skillmarket.Store
	SkillStore       *skill.SkillStore
	UserSvc          *skillmarket.UserService
	CreditsSvc       *skillmarket.CreditsService
	Processor        *skillmarket.Processor
	RatingSvc        *skillmarket.RatingService
	TrialMgr         *skillmarket.TrialManager
	SearchSvc        *skillmarket.SearchService
	LeaderboardSvc   *skillmarket.LeaderboardService
	APIKeySvc        *skillmarket.APIKeyPoolService
	RefundSvc        *skillmarket.RefundService
	RateLimiter      *skillmarket.RateLimiter
	AuthSvc          *skillmarket.AuthService
	Settings         store.SystemSettingsRepository
	RSAPrivKey       *rsa.PrivateKey
	PendingDir       string
	DataDir          string
	PetStoreSync     petStoreSyncRecorder
	ExpertMarketSync expertMarketSyncRecorder
	PetStoreMailer   mail.Mailer
	HubVerifier      hubViewerMachineVerifier
	// HubSecrets authenticates a registered Hub that purchases on behalf of
	// its marketplace admin. A bare email is never enough.
	HubSecrets hubSecretVerifier
	// TokenBank and NodeID wire the Token Bank client API (§6.1). TokenBank is
	// the concrete SQLite repository presented through the narrow view the
	// handlers need; leave it nil when the LLM module is not initialised.
	TokenBank tokenBankRepoView
	NodeID    string
}

// NewSkillMarketHandlers 创建 SkillMarket HTTP handlers。
func NewSkillMarketHandlers(cfg SkillMarketConfig) *SkillMarketHandlers {
	return &SkillMarketHandlers{
		store:            cfg.Store,
		skillStore:       cfg.SkillStore,
		userSvc:          cfg.UserSvc,
		creditsSvc:       cfg.CreditsSvc,
		processor:        cfg.Processor,
		ratingSvc:        cfg.RatingSvc,
		trialMgr:         cfg.TrialMgr,
		searchSvc:        cfg.SearchSvc,
		leaderboardSvc:   cfg.LeaderboardSvc,
		apiKeySvc:        cfg.APIKeySvc,
		refundSvc:        cfg.RefundSvc,
		rateLimiter:      cfg.RateLimiter,
		authSvc:          cfg.AuthSvc,
		settings:         cfg.Settings,
		rsaPrivKey:       cfg.RSAPrivKey,
		pendingDir:       cfg.PendingDir,
		dataDir:          cfg.DataDir,
		petStoreSync:     cfg.PetStoreSync,
		expertMarketSync: cfg.ExpertMarketSync,
		petStoreMailer:   cfg.PetStoreMailer,
		hubVerifier:      cfg.HubVerifier,
		hubSecrets:       cfg.HubSecrets,
		tokenBank:        cfg.TokenBank,
		nodeID:           strings.TrimSpace(cfg.NodeID),
	}
}

// PurchaseSkillSuite charges once for a Suite and records the member
// entitlement atomically. Free Suites are recorded with amount_paid=0.
func (h *SkillMarketHandlers) PurchaseSkillSuite(w http.ResponseWriter, r *http.Request) {
	h.suitePurchaseMu.Lock()
	defer h.suitePurchaseMu.Unlock()
	id := strings.TrimSpace(r.PathValue("id"))
	email := strings.TrimSpace(r.URL.Query().Get("email"))
	if id == "" {
		smError(w, http.StatusBadRequest, "suite id is required")
		return
	}
	suite, err := h.skillStore.GetSuite(id)
	if err != nil || !suite.Visible {
		smError(w, http.StatusNotFound, "suite not found")
		return
	}
	if h.userSvc == nil {
		smError(w, http.StatusServiceUnavailable, "skill market unavailable")
		return
	}
	buyer, _, ok := h.skillMarketBuyer(w, r, email)
	if !ok {
		return
	}
	email = buyer.Email
	if existing, err := h.store.GetActiveSuitePurchase(r.Context(), id, buyer.ID); err == nil && existing != nil {
		writeJSON(w, http.StatusOK, map[string]any{"purchase_id": existing.ID, "suite_id": id, "amount_paid": existing.AmountPaid, "suite": suite, "already_owned": true})
		return
	}
	amount := int64(suite.Price)
	purchaseID := uniqueID("suite-pur")
	if amount > 0 {
		if h.creditsSvc == nil {
			smError(w, http.StatusServiceUnavailable, "credits service unavailable")
			return
		}
		if err := h.creditsSvc.Debit(r.Context(), buyer.ID, amount, id, purchaseID, "purchase skill suite"); err != nil {
			smError(w, http.StatusPaymentRequired, err.Error())
			return
		}
	}
	members := make([]string, 0, len(suite.Members))
	for _, member := range suite.Members {
		if id := firstNonEmpty(member.SkillID, member.SkillRef); id != "" {
			members = append(members, id)
		}
	}
	rec := &skillmarket.SuitePurchaseRecord{ID: purchaseID, SuiteID: id, MemberSkillIDs: members, BuyerEmail: email, BuyerID: buyer.ID, AmountPaid: amount, Version: suite.Version, Status: "active"}
	if err := h.store.CreateSuitePurchase(r.Context(), rec); err != nil {
		if amount > 0 && h.creditsSvc != nil {
			_ = h.creditsSvc.Credit(r.Context(), buyer.ID, amount, true, id, purchaseID, "rollback failed suite purchase")
		}
		// Another Hub/API replica may have won the idempotency race after our
		// initial lookup. Return that entitlement instead of surfacing a 500.
		if existing, lookupErr := h.store.GetActiveSuitePurchase(r.Context(), id, buyer.ID); lookupErr == nil && existing != nil {
			writeJSON(w, http.StatusOK, map[string]any{"purchase_id": existing.ID, "suite_id": id, "amount_paid": existing.AmountPaid, "version": existing.Version, "suite": suite, "already_owned": true})
			return
		}
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = h.store.RecordSuiteAuditEvent(r.Context(), id, "purchase", buyer.ID, purchaseID, members)
	writeJSON(w, http.StatusOK, map[string]any{"purchase_id": purchaseID, "suite_id": id, "amount_paid": amount, "version": suite.Version, "download_url": "/api/v1/skillmarket/suites/" + url.PathEscape(id) + "/download?purchase_id=" + url.QueryEscape(purchaseID), "suite": suite})
}

// SearchService returns the underlying SearchService for use by other handlers
// that need to keep the search index in sync (e.g. SkillHandlers admin operations).
func (h *SkillMarketHandlers) SearchService() *skillmarket.SearchService {
	return h.searchSvc
}

// ── Upload Submit ───────────────────────────────────────────────────────

// SubmitSkill handles POST /api/v1/skills/submit (multipart/form-data).
func (h *SkillMarketHandlers) SubmitSkill(w http.ResponseWriter, r *http.Request) {
	// 限制上传大小 100MB
	r.Body = http.MaxBytesReader(w, r.Body, 100<<20)
	if err := r.ParseMultipartForm(100 << 20); err != nil {
		smError(w, http.StatusBadRequest, "invalid multipart form: "+err.Error())
		return
	}
	email := ""
	var user *skillmarket.SkillMarketUser
	authMode := h.getUploadAuthMode(r.Context())
	if h.authSvc != nil && authMode != UploadAuthModeEmail {
		token := extractSessionToken(r)
		if token != "" {
			// 有 token 时必须验证有效性（防止伪造）
			sess, err := h.authSvc.ValidateSession(r.Context(), token)
			if err != nil {
				smError(w, http.StatusUnauthorized, "session expired or invalid")
				return
			}
			email = strings.TrimSpace(sess.Email)
			user, err = h.userSvc.EnsureAccountWithVerifiedContact(r.Context(), sess.UserID, email)
			if err != nil {
				if errors.Is(err, skillmarket.ErrEmailBoundToAnotherUser) {
					smError(w, http.StatusConflict, "ensure account: "+err.Error())
					return
				}
				smError(w, http.StatusInternalServerError, "ensure account: "+err.Error())
				return
			}
		} else if authMode == UploadAuthModeToken {
			// token 模式下无 token 直接拒绝
			smError(w, http.StatusUnauthorized, "session token required (upload auth mode: token)")
			return
		} else {
			// both 模式：无 token 时回退到 email 字段识别身份
			email = strings.TrimSpace(r.FormValue("email"))
		}
	} else {
		// authSvc 为 nil 或 email 模式：直接用 form email
		email = strings.TrimSpace(r.FormValue("email"))
	}
	if email == "" {
		smError(w, http.StatusBadRequest, "email is required")
		return
	}

	file, header, err := r.FormFile("zip")
	if err != nil {
		smError(w, http.StatusBadRequest, "zip file is required")
		return
	}
	defer file.Close()

	if !strings.HasSuffix(strings.ToLower(header.Filename), ".zip") {
		smError(w, http.StatusBadRequest, "file must be a .zip")
		return
	}

	// 确保用户账户存在
	if user == nil {
		user, err = h.userSvc.EnsureAccount(r.Context(), email)
		if err != nil {
			smError(w, http.StatusInternalServerError, "ensure account: "+err.Error())
			return
		}
	}

	// 频率限制检查
	if h.rateLimiter != nil {
		if err := h.rateLimiter.CheckRateLimit(r.Context(), email, user.ID); err != nil {
			smError(w, http.StatusTooManyRequests, err.Error())
			return
		}
		// 大小限制检查
		if err := h.rateLimiter.CheckSizeLimit(r.Context(), user.ID, header.Size); err != nil {
			smError(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
	}

	// 保存 zip 到 pending 目录
	subID := uniqueID("sub")
	_ = os.MkdirAll(h.pendingDir, 0o755)
	zipPath := filepath.Join(h.pendingDir, subID+".zip")
	out, err := os.Create(zipPath)
	if err != nil {
		smError(w, http.StatusInternalServerError, "save zip: "+err.Error())
		return
	}
	if _, err := io.Copy(out, file); err != nil {
		_ = out.Close()
		_ = os.Remove(zipPath)
		smError(w, http.StatusInternalServerError, "save zip: "+err.Error())
		return
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(zipPath)
		smError(w, http.StatusInternalServerError, "save zip: "+err.Error())
		return
	}

	// 创建 submission 记录
	sub := &skillmarket.SkillSubmission{
		ID:      subID,
		Email:   email,
		UserID:  user.ID,
		Status:  "pending",
		ZipPath: zipPath,
	}
	now := time.Now()
	sub.CreatedAt = now
	sub.UpdatedAt = now
	if err := h.store.CreateSubmission(r.Context(), sub); err != nil {
		os.Remove(zipPath) // 清理已保存的 zip 文件
		smError(w, http.StatusInternalServerError, "create submission: "+err.Error())
		return
	}

	// 入队异步处理
	if h.processor != nil {
		h.processor.Enqueue(subID)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"submission_id": subID,
		"status":        "pending",
	})
}

// SubmitSkillSuite handles JSON Suite uploads from Maclaw GUI. Each member is
// published as an ordinary Skill for backward compatibility, then the Suite
// envelope is persisted as the distribution unit.
func (h *SkillMarketHandlers) SubmitSkillSuite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Suite skill.SkillSuiteFull `json:"suite"`
		Email string               `json:"email"`
	}
	if !decodeSkillMarketJSON(w, r, &req, 100<<20) {
		return
	}
	if strings.TrimSpace(req.Suite.Name) == "" || len(req.Suite.Skills) < 2 || len(req.Suite.Skills) > 32 {
		smError(w, http.StatusBadRequest, "suite name and at least two skills are required")
		return
	}
	if len(req.Suite.Members) != 0 && len(req.Suite.Members) != len(req.Suite.Skills) {
		smError(w, http.StatusBadRequest, "suite members must match submitted skills")
		return
	}
	if req.Suite.ID == "" {
		req.Suite.ID = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(req.Suite.Name), " ", "-"))
	}
	if !validSuiteSlug(req.Suite.ID) {
		smError(w, http.StatusBadRequest, "invalid suite id")
		return
	}
	email := strings.TrimSpace(req.Email)
	if h.authSvc != nil {
		if token := extractSessionToken(r); token != "" {
			sess, err := h.authSvc.ValidateSession(r.Context(), token)
			if err != nil {
				smError(w, http.StatusUnauthorized, "session expired or invalid")
				return
			}
			email = strings.TrimSpace(sess.Email)
		} else if h.getUploadAuthMode(r.Context()) == UploadAuthModeToken {
			smError(w, http.StatusUnauthorized, "session token required (upload auth mode: token)")
			return
		}
	}
	if email == "" {
		smError(w, http.StatusBadRequest, "email is required")
		return
	}
	if h.userSvc == nil || h.skillStore == nil {
		smError(w, http.StatusInternalServerError, "skill market unavailable")
		return
	}
	user, err := h.userSvc.EnsureAccount(r.Context(), email)
	if err != nil {
		smError(w, http.StatusInternalServerError, "ensure account: "+err.Error())
		return
	}
	seenMemberIDs := map[string]bool{}
	submittedMemberIDs := map[string]bool{}
	permissionSet := map[string]bool{}
	const maxSuiteMemberBytes = 10 << 20
	previous := map[string]*skill.HubSkillFull{}
	published := []string{}
	totalSuiteBytes := 0
	rollbackMembers := func() {
		for _, id := range published {
			if old := previous[id]; old != nil {
				_ = h.skillStore.Publish(*old)
			} else {
				_ = h.skillStore.DeleteSkill(id)
			}
		}
	}
	for i := range req.Suite.Skills {
		sk := req.Suite.Skills[i]
		if strings.TrimSpace(sk.ID) == "" {
			sk.ID = fmt.Sprintf("%s-%d", req.Suite.ID, i+1)
		}
		if !validSuiteSlug(sk.ID) {
			rollbackMembers()
			smError(w, http.StatusBadRequest, "invalid suite member id")
			return
		}
		if seenMemberIDs[strings.ToLower(sk.ID)] {
			rollbackMembers()
			smError(w, http.StatusBadRequest, "duplicate suite member id")
			return
		}
		seenMemberIDs[strings.ToLower(sk.ID)] = true
		if strings.TrimSpace(sk.Name) == "" {
			rollbackMembers()
			smError(w, http.StatusBadRequest, "suite member name is required")
			return
		}
		totalBytes := 0
		for filePath, encoded := range sk.Files {
			_, ok := safeSuiteArchivePath(filePath)
			if !ok {
				rollbackMembers()
				smError(w, http.StatusBadRequest, "invalid suite member file path")
				return
			}
			decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
			if decodeErr != nil || len(decoded) > 256<<10 {
				rollbackMembers()
				smError(w, http.StatusBadRequest, "invalid or oversized suite member file")
				return
			}
			totalBytes += len(decoded)
			totalSuiteBytes += len(decoded)
			if totalBytes > maxSuiteMemberBytes {
				rollbackMembers()
				smError(w, http.StatusRequestEntityTooLarge, "suite member files are too large")
				return
			}
			if totalSuiteBytes > 64<<20 {
				rollbackMembers()
				smError(w, http.StatusRequestEntityTooLarge, "suite files are too large")
				return
			}
			if strings.EqualFold(path.Base(strings.ReplaceAll(filePath, "\\", "/")), "skill.yaml") {
				if _, parseErr := coreskill.ParseSkillYAMLFile(decoded); parseErr != nil {
					rollbackMembers()
					smError(w, http.StatusBadRequest, "invalid suite member skill.yaml")
					return
				}
			}
		}
		if old, getErr := h.skillStore.Get(sk.ID); getErr == nil && old != nil {
			cp := *old
			previous[sk.ID] = &cp
		}
		sk.UploaderEmail = email
		sk.Visible = true
		if sk.Status == "" {
			sk.Status = "published"
		}
		if sk.TrustLevel == "" {
			sk.TrustLevel = "trusted"
		}
		for _, permission := range sk.Manifest.Permissions {
			if p := strings.TrimSpace(permission); p != "" {
				permissionSet[p] = true
			}
		}
		if err := h.skillStore.Publish(sk); err != nil {
			rollbackMembers()
			smError(w, http.StatusInternalServerError, "publish suite member: "+err.Error())
			return
		}
		published = append(published, sk.ID)
		submittedMemberIDs[strings.ToLower(sk.ID)] = true
		req.Suite.Skills[i] = sk
	}
	for permission := range permissionSet {
		req.Suite.Permissions = append(req.Suite.Permissions, permission)
	}
	sort.Strings(req.Suite.Permissions)
	if req.Suite.ID == "" {
		req.Suite.ID = strings.ToLower(strings.ReplaceAll(req.Suite.Name, " ", "-"))
	}
	if len(req.Suite.Members) == 0 {
		req.Suite.Members = make([]skill.SkillSuiteMember, 0, len(req.Suite.Skills))
		for i, member := range req.Suite.Skills {
			req.Suite.Members = append(req.Suite.Members, skill.SkillSuiteMember{SkillID: member.ID, SkillRef: member.SkillID, Name: member.Name, Version: member.Version, Required: true, Order: i})
		}
	}
	for i := range req.Suite.Members {
		if req.Suite.Members[i].SkillID == "" && i < len(req.Suite.Skills) {
			req.Suite.Members[i].SkillID = req.Suite.Skills[i].ID
		}
		if !submittedMemberIDs[strings.ToLower(strings.TrimSpace(req.Suite.Members[i].SkillID))] {
			rollbackMembers()
			smError(w, http.StatusBadRequest, "suite member does not match submitted skill")
			return
		}
	}
	req.Suite.Author = firstNonEmpty(req.Suite.Author, email)
	if raw, marshalErr := json.Marshal(req.Suite.Skills); marshalErr == nil {
		sum := sha256.Sum256(raw)
		req.Suite.PackageSHA256 = hex.EncodeToString(sum[:])
	}
	req.Suite.Status = "published"
	req.Suite.Visible = true
	if err := h.skillStore.PublishSuite(req.Suite); err != nil {
		rollbackMembers()
		smError(w, http.StatusInternalServerError, "publish suite: "+err.Error())
		return
	}
	memberIDs := make([]string, 0, len(req.Suite.Members))
	for _, m := range req.Suite.Members {
		if id := firstNonEmpty(m.SkillID, m.SkillRef); id != "" {
			memberIDs = append(memberIDs, id)
		}
	}
	_ = h.store.RecordSuiteAuditEvent(r.Context(), req.Suite.ID, "publish", email, "", memberIDs)
	_ = user
	writeJSON(w, http.StatusOK, map[string]any{"suite_id": req.Suite.ID, "submission_id": req.Suite.ID, "status": "published", "member_count": len(req.Suite.Skills)})
}

// getUploadAuthMode reads the upload auth mode from system settings.
// Returns "both" (default), "token", or "email".
func (h *SkillMarketHandlers) getUploadAuthMode(ctx context.Context) string {
	if h.settings == nil {
		return UploadAuthModeBoth
	}
	raw, err := h.settings.Get(ctx, skillmarketUploadAuthModeKey)
	if err != nil || raw == "" {
		return UploadAuthModeBoth
	}
	// Parse JSON string value (stored as JSON in system_settings)
	var mode string
	if json.Unmarshal([]byte(raw), &mode) != nil {
		// Not valid JSON — use raw value directly, trimming whitespace and quotes
		mode = strings.Trim(strings.TrimSpace(raw), `"'`)
	}
	switch strings.ToLower(mode) {
	case UploadAuthModeToken:
		return UploadAuthModeToken
	case UploadAuthModeEmail:
		return UploadAuthModeEmail
	default:
		return UploadAuthModeBoth
	}
}

// GetSubmissionStatus handles GET /api/v1/skill-submissions/{id}.
func (h *SkillMarketHandlers) GetSubmissionStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		smError(w, http.StatusBadRequest, "submission id is required")
		return
	}
	sub, err := h.store.GetSubmissionByID(r.Context(), id)
	if err != nil {
		smError(w, http.StatusNotFound, "submission not found")
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

// ── Account ─────────────────────────────────────────────────────────────

// EnsureAccount handles POST /api/v1/account/ensure.
// The caller must already hold a SkillMarket session. The account returned is
// the session principal; a body email may only name that same account.
func (h *SkillMarketHandlers) EnsureAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
			return
		}
	}
	user, ok := h.skillMarketSessionUser(w, r)
	if !ok {
		return
	}
	if !skillMarketEmailMatches(user, req.Email) {
		smError(w, http.StatusForbidden, "email does not match the signed-in account")
		return
	}
	writeJSON(w, http.StatusOK, user)
}

// GetAccount handles GET /api/v1/account/{email}.
// Financial fields are returned only to the signed-in owner of that account.
func (h *SkillMarketHandlers) GetAccount(w http.ResponseWriter, r *http.Request) {
	email := r.PathValue("email")
	if email == "" {
		smError(w, http.StatusBadRequest, "email is required")
		return
	}
	user, ok := h.skillMarketSessionUser(w, r)
	if !ok {
		return
	}
	if !skillMarketEmailMatches(user, email) {
		smError(w, http.StatusForbidden, "email does not match the signed-in account")
		return
	}
	writeJSON(w, http.StatusOK, user)
}

// VerifyAccount handles POST /api/v1/account/verify.
func (h *SkillMarketHandlers) VerifyAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email  string `json:"email"`
		Method string `json:"method"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	if req.Email == "" {
		smError(w, http.StatusBadRequest, "email is required")
		return
	}
	user, err := h.userSvc.VerifyAccount(r.Context(), req.Email, req.Method)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, user)
}

// ── Credits ─────────────────────────────────────────────────────────────

// GetCreditsBalance handles GET /api/v1/credits/balance.
func (h *SkillMarketHandlers) GetCreditsBalance(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")
	if userID == "" {
		smError(w, http.StatusBadRequest, "user_id is required")
		return
	}
	balance, err := h.creditsSvc.GetBalance(r.Context(), userID)
	if err != nil {
		smError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"balance": balance})
}

// GetCreditsTransactions handles GET /api/v1/credits/transactions.
func (h *SkillMarketHandlers) GetCreditsTransactions(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")
	if userID == "" {
		smError(w, http.StatusBadRequest, "user_id is required")
		return
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	txs, total, err := h.store.ListTransactionsByUser(r.Context(), userID, offset, limit)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"transactions": txs, "total": total})
}

// TopUpCredits handles POST /api/v1/credits/topup.
func (h *SkillMarketHandlers) TopUpCredits(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID string `json:"user_id"`
		Amount int64  `json:"amount"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	if err := h.creditsSvc.TopUp(r.Context(), req.UserID, req.Amount); err != nil {
		status := http.StatusInternalServerError
		if err == skillmarket.ErrUnverifiedAccount {
			status = http.StatusForbidden
		}
		smError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// WithdrawCredits handles POST /api/v1/credits/withdraw.
func (h *SkillMarketHandlers) WithdrawCredits(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID string `json:"user_id"`
		Amount int64  `json:"amount"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	if err := h.creditsSvc.Withdraw(r.Context(), req.UserID, req.Amount); err != nil {
		status := http.StatusInternalServerError
		if err == skillmarket.ErrUnverifiedAccount {
			status = http.StatusForbidden
		} else if err == skillmarket.ErrInsufficientCredits {
			status = http.StatusPaymentRequired
		}
		smError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// CreditAccount handles GET /api/v1/credits/account for the authenticated
// SkillMarket session. This endpoint deliberately does not accept a user ID.
func (h *SkillMarketHandlers) CreditAccount(w http.ResponseWriter, r *http.Request) {
	if !h.creditDataAvailable(w) {
		return
	}
	user, ok := h.creditSessionUser(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"credits": user.Credits, "user_id": user.ID, "email": user.Email})
}

// CreditTransactions handles GET /api/v1/credits/account/transactions for the
// authenticated user, keeping wallet history private to that user.
func (h *SkillMarketHandlers) CreditTransactions(w http.ResponseWriter, r *http.Request) {
	if !h.creditDataAvailable(w) {
		return
	}
	user, ok := h.creditSessionUser(w, r)
	if !ok {
		return
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	txs, total, err := h.store.ListTransactionsByUser(r.Context(), user.ID, offset, limit)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"transactions": txs, "total": total})
}

// CreditWithdraw handles POST /api/v1/credits/account/withdraw for the
// authenticated user. The account is derived from the session so the request
// cannot withdraw another user's settled earnings.
func (h *SkillMarketHandlers) CreditWithdraw(w http.ResponseWriter, r *http.Request) {
	if !h.creditDataAvailable(w) {
		return
	}
	user, ok := h.creditSessionUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Amount int64 `json:"amount"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	if err := h.creditsSvc.Withdraw(r.Context(), user.ID, req.Amount); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, skillmarket.ErrUnverifiedAccount) {
			status = http.StatusForbidden
		} else if errors.Is(err, skillmarket.ErrInsufficientCredits) {
			status = http.StatusPaymentRequired
		} else if req.Amount <= 0 {
			status = http.StatusBadRequest
		}
		smError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// RedeemCreditCard handles POST /api/v1/credits/redeem for the authenticated
// user. User identity is always sourced from the session, never the body.
func (h *SkillMarketHandlers) RedeemCreditCard(w http.ResponseWriter, r *http.Request) {
	if !h.creditDataAvailable(w) {
		return
	}
	user, ok := h.creditSessionUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	if strings.TrimSpace(req.Code) == "" {
		smError(w, http.StatusBadRequest, "redeem code is required")
		return
	}
	balance, err := h.creditsSvc.RedeemCard(r.Context(), user.ID, user.Email, req.Code)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, skillmarket.ErrUnverifiedAccount) {
			status = http.StatusForbidden
		} else if errors.Is(err, skillmarket.ErrRedeemCardUnavailable) {
			status = http.StatusBadRequest
		} else if errors.Is(err, skillmarket.ErrRedeemCardNotActive) {
			status = http.StatusConflict
		}
		smError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "redeemed", "balance": balance})
}

func (h *SkillMarketHandlers) creditSessionUser(w http.ResponseWriter, r *http.Request) (*skillmarket.SkillMarketUser, bool) {
	if h == nil || h.authSvc == nil {
		smError(w, http.StatusServiceUnavailable, "credits authentication unavailable")
		return nil, false
	}
	user, err := h.authSvc.CurrentUser(r.Context(), extractSessionToken(r))
	if err != nil {
		smError(w, http.StatusUnauthorized, "session expired or invalid")
		return nil, false
	}
	return user, true
}

func (h *SkillMarketHandlers) creditDataAvailable(w http.ResponseWriter) bool {
	if h == nil || h.store == nil || h.creditsSvc == nil {
		smError(w, http.StatusServiceUnavailable, "credits service unavailable")
		return false
	}
	return true
}

// AdminIssueCreditRedeemCards handles POST /api/v1/admin/credits/redeem-cards.
func (h *SkillMarketHandlers) AdminIssueCreditRedeemCards(w http.ResponseWriter, r *http.Request) {
	if !h.creditDataAvailable(w) {
		return
	}
	var req struct {
		Credits int64 `json:"credits"`
		Count   int   `json:"count"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	if req.Credits == 0 {
		req.Credits = 100
	}
	if req.Count == 0 {
		req.Count = 1
	}
	cards, err := h.creditsSvc.IssueRedeemCards(r.Context(), req.Credits, req.Count, adminUsername(r))
	if err != nil {
		smError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"cards": cards})
}

// AdminListCreditRedeemCards handles GET /api/v1/admin/credits/redeem-cards.
func (h *SkillMarketHandlers) AdminListCreditRedeemCards(w http.ResponseWriter, r *http.Request) {
	if !h.creditDataAvailable(w) {
		return
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status != "" && status != "active" && status != "redeemed" && status != "revoked" {
		smError(w, http.StatusBadRequest, "invalid card status")
		return
	}
	cards, total, err := h.store.ListCreditRedeemCards(r.Context(), status, offset, limit)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cards": cards, "total": total})
}

// AdminRevokeCreditRedeemCard handles POST /api/v1/admin/credits/redeem-cards/{id}/revoke.
func (h *SkillMarketHandlers) AdminRevokeCreditRedeemCard(w http.ResponseWriter, r *http.Request) {
	if !h.creditDataAvailable(w) {
		return
	}
	if err := h.creditsSvc.RevokeRedeemCard(r.Context(), r.PathValue("id"), adminUsername(r)); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, skillmarket.ErrRedeemCardNotActive) || errors.Is(err, skillmarket.ErrRedeemCardUnavailable) {
			status = http.StatusConflict
		}
		smError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

// AdminExportCreditRedeemCards marks the selected unused cards as exported and
// returns their code values. Export remains an audit event, not a file write.
func (h *SkillMarketHandlers) AdminExportCreditRedeemCards(w http.ResponseWriter, r *http.Request) {
	if !h.creditDataAvailable(w) {
		return
	}
	var req struct {
		Mode string `json:"mode"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "only_unexported_unused"
	}
	if mode != "only_unexported_unused" && mode != "all_unused" {
		smError(w, http.StatusBadRequest, "invalid export mode")
		return
	}
	cards, err := h.creditsSvc.ExportUnusedRedeemCards(r.Context(), mode == "only_unexported_unused", adminUsername(r))
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cards": cards, "total": len(cards)})
}

func adminUsername(r *http.Request) string {
	if r == nil {
		return ""
	}
	if admin := AdminFromContext(r.Context()); admin != nil {
		return strings.TrimSpace(admin.Username)
	}
	return ""
}

// ── Crypto ──────────────────────────────────────────────────────────────

// GetPublicKey handles GET /api/v1/crypto/pubkey.
func (h *SkillMarketHandlers) GetPublicKey(w http.ResponseWriter, r *http.Request) {
	pemData, err := skillmarket.LoadPublicKeyPEM(h.dataDir)
	if err != nil {
		smError(w, http.StatusInternalServerError, "public key not available")
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.WriteHeader(http.StatusOK)
	w.Write(pemData)
}

// ── Download (经济系统集成) ───────────────────────────────────────────────

// DownloadSkillMarket handles GET /api/v1/skillmarket/{id}/download.
// 集成：trial 免费、体验券、版本升级折扣、平台抽成 30%、API Key 分配。
func (h *SkillMarketHandlers) DownloadSkillMarket(w http.ResponseWriter, r *http.Request) {
	skillID := r.PathValue("id")
	if skillID == "" {
		smError(w, http.StatusBadRequest, "skill id is required")
		return
	}
	buyerEmail := r.URL.Query().Get("email")
	hubID := strings.TrimSpace(r.URL.Query().Get("hub_id"))
	rawTenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
	tenantID := normalizeHubSyncTenantID(rawTenantID)

	ctx := r.Context()

	// 获取 Skill
	sk, err := h.skillStore.Get(skillID)
	if err != nil {
		smError(w, http.StatusNotFound, "skill not found")
		return
	}
	if !sk.Visible {
		smError(w, http.StatusForbidden, "skill not available")
		return
	}

	// Buyer identity comes from the session, or from a registered Hub secret.
	buyer, hubPurchase, ok := h.skillMarketBuyer(w, r, buyerEmail)
	if !ok {
		return
	}

	// 获取 Skill 价格（从 sm_skill_index 或默认 0）
	price := h.getSkillPrice(ctx, skillID)

	var purchaseID string
	var amountPaid int64

	// trial 状态免费（Req 27）
	isTrial := false // TODO: 当 HubSkillMeta 有 Status 字段后检查
	_ = isTrial

	if !skillMarketWantsAgentSkillDownload(r) && h.rsaPrivKey == nil {
		smError(w, http.StatusServiceUnavailable, "encryption key not configured")
		return
	}

	if price > 0 {
		// 检查体验券
		voucherUsed := false
		// Trial vouchers belong to a verified account. A Hub purchase pays
		// with credits; an unverified row cannot spend a voucher.
		if !hubPurchase && strings.EqualFold(buyer.Status, "verified") && buyer.VoucherCount > 0 && time.Now().Before(buyer.VoucherExpiresAt) {
			// 体验券不适用于声明了 required_env 的 Skill
			hasRequiredEnv := h.skillHasRequiredEnv(ctx, skillID)
			if !hasRequiredEnv {
				if err := h.useVoucher(ctx, buyer.ID); err == nil {
					voucherUsed = true
				}
			}
		}

		if !voucherUsed {
			// 检查版本升级折扣
			isUpgrade, _ := h.checkUpgradePurchase(ctx, buyer.ID, skillID, hubID, rawTenantID)
			actualPrice := price
			if isUpgrade {
				actualPrice = price / 2 // 50% 折扣
			}

			// 扣款
			purchaseID = uniqueID("pur")
			if err := h.creditsSvc.Debit(ctx, buyer.ID, actualPrice, skillID, purchaseID, "purchase skill"); err != nil {
				if err == skillmarket.ErrInsufficientCredits {
					smError(w, http.StatusPaymentRequired, fmt.Sprintf("insufficient credits: need %d", actualPrice))
					return
				}
				smError(w, http.StatusInternalServerError, err.Error())
				return
			}
			amountPaid = actualPrice

			// 平台抽成 30%
			platformFee := actualPrice * 30 / 100
			sellerEarning := actualPrice - platformFee

			// 给上传者入账（默认 settled，有 required_env 则 pending）
			settled := !h.skillHasRequiredEnv(ctx, skillID)
			uploaderID := h.getSkillUploaderID(ctx, skillID)
			if uploaderID != "" {
				purchaseType := "purchase"
				if isUpgrade {
					purchaseType = "upgrade"
				}
				if err := h.creditsSvc.Credit(ctx, uploaderID, sellerEarning, settled, skillID, purchaseID, "skill sold"); err != nil {
					log.Printf("[skillmarket] WARN: debit ok but credit seller %s failed: %v (purchaseID=%s)", uploaderID, err, purchaseID)
				}
				if err := h.creditsSvc.RecordPlatformFee(ctx, platformFee, skillID, purchaseID, "platform fee 30%"); err != nil {
					log.Printf("[skillmarket] WARN: record platform fee failed: %v (purchaseID=%s)", err, purchaseID)
				}

				// 创建 Purchase Record
				if err := h.createPurchaseRecord(ctx, purchaseID, buyer, skillID, purchaseType, amountPaid, platformFee, sellerEarning, uploaderID, hubID, tenantID); err != nil {
					log.Printf("[skillmarket] WARN: create purchase record failed: %v (purchaseID=%s)", err, purchaseID)
				}
			}
		}
	}

	// 加密下载
	if skillMarketWantsAgentSkillDownload(r) {
		_ = h.skillStore.IncrementDownloadCount(skillID)
		writeJSON(w, http.StatusOK, sk)
		return
	}

	encPkg, err := skillmarket.EncryptForDownload([]byte(sk.AgentSkillMD), buyer.ID, h.rsaPrivKey)
	if err != nil {
		smError(w, http.StatusInternalServerError, "encrypt failed: "+err.Error())
		return
	}

	// 下载成功后原子递增 download_count
	_ = h.skillStore.IncrementDownloadCount(skillID)

	writeJSON(w, http.StatusOK, map[string]any{
		"encrypted_data": encPkg,
		"skill_id":       skillID,
		"amount_paid":    amountPaid,
	})
}

func skillMarketWantsAgentSkillDownload(r *http.Request) bool {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "agent_skill" || format == "agent-skill" {
		return true
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "application/vnd.codeclaw.agent-skill+json")
}

func (h *SkillMarketHandlers) getSkillPrice(ctx context.Context, skillID string) int64 {
	var price int64
	_ = h.store.ReadDB().QueryRowContext(ctx, `SELECT price FROM sm_skill_index WHERE skill_id = ?`, skillID).Scan(&price)
	return price
}

func (h *SkillMarketHandlers) getSkillUploaderID(_ context.Context, skillID string) string {
	sk, err := h.skillStore.Get(skillID)
	if err != nil {
		return ""
	}
	return sk.UploaderID
}

func (h *SkillMarketHandlers) skillHasRequiredEnv(_ context.Context, skillID string) bool {
	sk, err := h.skillStore.Get(skillID)
	if err != nil {
		return false
	}
	return len(sk.RequiredEnv) > 0
}

func (h *SkillMarketHandlers) useVoucher(ctx context.Context, userID string) error {
	res, err := h.store.DB().ExecContext(ctx,
		`UPDATE sm_users SET voucher_count = voucher_count - 1, updated_at = ? WHERE id = ? AND voucher_count > 0`,
		time.Now().Format(time.RFC3339), userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("no voucher available")
	}
	return nil
}

func (h *SkillMarketHandlers) checkUpgradePurchase(ctx context.Context, buyerID, skillID, hubID, tenantID string) (bool, error) {
	var count int
	where := `buyer_id = ? AND skill_id = ? AND status = 'active'`
	args := []any{buyerID, skillID}
	rawTenantID := strings.TrimSpace(tenantID)
	if strings.TrimSpace(hubID) != "" || rawTenantID != "" {
		where += ` AND hub_id = ?`
		args = append(args, strings.TrimSpace(hubID))
		if rawTenantID != "" && normalizeHubSyncTenantID(rawTenantID) == "" {
			where += ` AND (tenant_id = '' OR tenant_id = 'tenant_default')`
		} else {
			where += ` AND tenant_id = ?`
			args = append(args, normalizeHubSyncTenantID(rawTenantID))
		}
	}
	err := h.store.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sm_purchase_records WHERE `+where, args...).Scan(&count)
	return count > 0, err
}

func (h *SkillMarketHandlers) createPurchaseRecord(ctx context.Context, id string, buyer *skillmarket.SkillMarketUser, skillID, purchaseType string, amountPaid, platformFee, sellerEarning int64, sellerID, hubID, tenantID string) error {
	return h.store.CreatePurchase(ctx, &skillmarket.PurchaseRecord{
		ID:               id,
		HubID:            strings.TrimSpace(hubID),
		TenantID:         normalizeHubSyncTenantID(tenantID),
		BuyerEmail:       buyer.Email,
		BuyerID:          buyer.ID,
		SkillID:          skillID,
		PurchasedVersion: 1,
		PurchaseType:     purchaseType,
		AmountPaid:       amountPaid,
		PlatformFee:      platformFee,
		SellerEarning:    sellerEarning,
		SellerID:         sellerID,
		Status:           "active",
		CreatedAt:        time.Now(),
	})
}

// ── Leaderboard ──────────────────────────────────────────────────────────

// GetLeaderboard handles GET /api/v1/skillmarket/top.
func (h *SkillMarketHandlers) GetLeaderboard(w http.ResponseWriter, r *http.Request) {
	sortBy := r.URL.Query().Get("sort")
	if sortBy == "" {
		sortBy = "rating"
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 10
	}
	entries := h.leaderboardSvc.GetTop(sortBy, limit)
	if entries == nil {
		entries = []skillmarket.LeaderboardEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "total": len(entries)})
}

// ── My Skills ────────────────────────────────────────────────────────────

// ListMySkills handles GET /api/v1/skillmarket/my-skills.
// Returns all skills uploaded by the authenticated user (session required).
func (h *SkillMarketHandlers) ListMySkills(w http.ResponseWriter, r *http.Request) {
	token := extractSessionToken(r)
	if token == "" {
		smError(w, http.StatusUnauthorized, "session token required")
		return
	}
	sess, err := h.authSvc.ValidateSession(r.Context(), token)
	if err != nil {
		smError(w, http.StatusUnauthorized, "session expired or invalid")
		return
	}
	skills := h.skillStore.ListByUploader(sess.Email)
	if skills == nil {
		skills = []skill.HubSkillMeta{}
	}
	writeJSON(w, http.StatusOK, skills)
}

// ── Search ───────────────────────────────────────────────────────────────

// SearchSkillMarket handles GET /api/v1/skillmarket/search.
func (h *SkillMarketHandlers) SearchSkillMarket(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	tagsParam := r.URL.Query().Get("tags")
	topN, _ := strconv.Atoi(r.URL.Query().Get("top_n"))
	if topN <= 0 {
		topN = 20
	}
	var tags []string
	if tagsParam != "" {
		for _, t := range strings.Split(tagsParam, ",") {
			t = strings.TrimSpace(t)
			if t != "" {
				tags = append(tags, t)
			}
		}
	}
	results, err := h.searchSvc.Search(r.Context(), query, tags, topN)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if results == nil {
		results = []skillmarket.SearchResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "total": len(results)})
}

// AdminReviewQueue handles GET /api/v1/admin/skillmarket/review.
func (h *SkillMarketHandlers) AdminReviewQueue(w http.ResponseWriter, r *http.Request) {
	topN, _ := strconv.Atoi(r.URL.Query().Get("top_n"))
	if topN <= 0 {
		topN = 100
	}
	results, err := h.searchSvc.ReviewQueue(r.Context(), topN)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if results == nil {
		results = []skillmarket.SearchResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "total": len(results)})
}

// ── Rating ───────────────────────────────────────────────────────────────

// RateSkill handles POST /api/v1/skillmarket/{id}/rate.
func (h *SkillMarketHandlers) RateSkill(w http.ResponseWriter, r *http.Request) {
	skillID := r.PathValue("id")
	if skillID == "" {
		smError(w, http.StatusBadRequest, "skill id is required")
		return
	}
	var req struct {
		Email         string `json:"email"`
		Score         int    `json:"score"`
		UploaderEmail string `json:"uploader_email"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	user, ok := h.skillMarketSessionUser(w, r)
	if !ok {
		return
	}
	if !skillMarketEmailMatches(user, req.Email) {
		smError(w, http.StatusForbidden, "email does not match the signed-in account")
		return
	}
	rater := strings.TrimSpace(user.Email)
	if rater == "" {
		rater = user.ID
	}
	takedown, err := h.ratingSvc.SubmitRating(r.Context(), skillID, rater, req.Score, req.UploaderEmail)
	if err != nil {
		smError(w, http.StatusBadRequest, err.Error())
		return
	}
	// -2 评分触发紧急下架
	if takedown {
		_ = h.trialMgr.EmergencyTakedown(r.Context(), skillID)
		// 从搜索索引中移除，防止已下架的 Skill 仍出现在搜索结果中
		if h.searchSvc != nil {
			_ = h.searchSvc.RemoveSkill(r.Context(), skillID)
		}
	}
	// 检查是否满足自动上架条件（紧急下架时跳过，避免刚下架又被立即重新上架）
	var autoPublish bool
	if !takedown {
		autoPublish, _ = h.trialMgr.CheckAutoPublish(r.Context(), skillID)
		if autoPublish {
			_ = h.trialMgr.AdminApprove(r.Context(), skillID)
			// 自动上架后重新索引，确保搜索可见
			if h.searchSvc != nil {
				_ = h.searchSvc.ReIndexSkill(r.Context(), skillID)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"emergency_takedown": takedown,
		"auto_published":     autoPublish,
	})
}

// GetRatingStats handles GET /api/v1/skillmarket/{id}/ratings.
func (h *SkillMarketHandlers) GetRatingStats(w http.ResponseWriter, r *http.Request) {
	skillID := r.PathValue("id")
	if skillID == "" {
		smError(w, http.StatusBadRequest, "skill id is required")
		return
	}
	stats, err := h.ratingSvc.GetStats(r.Context(), skillID)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ratings, err := h.ratingSvc.GetRatings(r.Context(), skillID)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"stats":   stats,
		"ratings": ratings,
	})
}

// ── Admin Review ────────────────────────────────────────────────────────

// AdminApproveSkill handles POST /api/v1/admin/skillmarket/{id}/approve.
func (h *SkillMarketHandlers) AdminApproveSkill(w http.ResponseWriter, r *http.Request) {
	skillID := r.PathValue("id")
	if skillID == "" {
		smError(w, http.StatusBadRequest, "skill id is required")
		return
	}
	if err := h.trialMgr.AdminApprove(r.Context(), skillID); err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 批准后重新索引，确保搜索可见
	if h.searchSvc != nil {
		_ = h.searchSvc.ReIndexSkill(r.Context(), skillID)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "approved"})
}

// AdminRejectSkill handles POST /api/v1/admin/skillmarket/{id}/reject.
func (h *SkillMarketHandlers) AdminRejectSkill(w http.ResponseWriter, r *http.Request) {
	skillID := r.PathValue("id")
	if skillID == "" {
		smError(w, http.StatusBadRequest, "skill id is required")
		return
	}
	if err := h.trialMgr.AdminReject(r.Context(), skillID); err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 从搜索索引中移除，防止已拒绝的 Skill 仍出现在搜索结果中
	if h.searchSvc != nil {
		_ = h.searchSvc.RemoveSkill(r.Context(), skillID)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "rejected"})
}

// GetTrialConfig handles GET /api/v1/admin/config/trial.
func (h *SkillMarketHandlers) GetTrialConfig(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	parseConfigInt := func(key string, defaultValue int) int {
		val := h.store.GetConfigWithDefault(ctx, key, strconv.Itoa(defaultValue))
		n, err := strconv.Atoi(val)
		if err != nil || n < 0 {
			return defaultValue
		}
		return n
	}
	writeJSON(w, http.StatusOK, map[string]int{
		"trial_duration_days":    parseConfigInt("trial_duration_days", 7),
		"auto_publish_threshold": parseConfigInt("auto_publish_threshold", 5),
		"max_uploads_per_hour":   parseConfigInt("max_skill_uploads_per_hour", 0),
	})
}

// UpdateTrialConfig handles PUT /api/v1/admin/config/trial.
func (h *SkillMarketHandlers) UpdateTrialConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TrialDuration        *int `json:"trial_duration_days,omitempty"`
		AutoPublishThreshold *int `json:"auto_publish_threshold,omitempty"`
		MaxUploadsPerHour    *int `json:"max_uploads_per_hour,omitempty"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	ctx := r.Context()
	if req.TrialDuration != nil {
		if *req.TrialDuration <= 0 {
			smError(w, http.StatusBadRequest, "trial_duration_days must be greater than 0")
			return
		}
		if err := h.store.SetConfig(ctx, "trial_duration_days", strconv.Itoa(*req.TrialDuration)); err != nil {
			smError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if req.AutoPublishThreshold != nil {
		if *req.AutoPublishThreshold <= 0 {
			smError(w, http.StatusBadRequest, "auto_publish_threshold must be greater than 0")
			return
		}
		if err := h.store.SetConfig(ctx, "auto_publish_threshold", strconv.Itoa(*req.AutoPublishThreshold)); err != nil {
			smError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if req.MaxUploadsPerHour != nil {
		if *req.MaxUploadsPerHour < 0 {
			smError(w, http.StatusBadRequest, "max_uploads_per_hour must be greater than or equal to 0")
			return
		}
		if err := h.store.SetConfig(ctx, "max_skill_uploads_per_hour", strconv.Itoa(*req.MaxUploadsPerHour)); err != nil {
			smError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GetUploadAuthConfig handles GET /api/v1/admin/config/upload-auth.
func (h *SkillMarketHandlers) GetUploadAuthConfig(w http.ResponseWriter, r *http.Request) {
	mode := h.getUploadAuthMode(r.Context())
	writeJSON(w, http.StatusOK, map[string]string{
		"mode":        mode,
		"description": uploadAuthModeDescription(mode),
	})
}

// UpdateUploadAuthConfig handles PUT /api/v1/admin/config/upload-auth.
func (h *SkillMarketHandlers) UpdateUploadAuthConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode string `json:"mode"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case UploadAuthModeBoth, UploadAuthModeToken, UploadAuthModeEmail:
		// valid
	default:
		smError(w, http.StatusBadRequest, fmt.Sprintf("invalid mode %q, must be one of: both, token, email", req.Mode))
		return
	}
	if h.settings == nil {
		smError(w, http.StatusInternalServerError, "system settings not available")
		return
	}
	valueJSON, _ := json.Marshal(mode)
	if err := h.settings.Set(r.Context(), skillmarketUploadAuthModeKey, string(valueJSON)); err != nil {
		smError(w, http.StatusInternalServerError, "save setting: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":      "ok",
		"mode":        mode,
		"description": uploadAuthModeDescription(mode),
	})
}

func uploadAuthModeDescription(mode string) string {
	switch mode {
	case UploadAuthModeToken:
		return "Requires valid session token for upload (strict)"
	case UploadAuthModeEmail:
		return "Email-only identification, no token required (legacy)"
	default:
		return "Token preferred, falls back to email if no token (transition)"
	}
}

// ── Withdraw (上传者主动下架) ─────────────────────────────────────────────

// WithdrawSkill handles POST /api/v1/skillmarket/{id}/withdraw.
func (h *SkillMarketHandlers) WithdrawSkill(w http.ResponseWriter, r *http.Request) {
	skillID := r.PathValue("id")
	if skillID == "" {
		smError(w, http.StatusBadRequest, "skill id is required")
		return
	}
	var req struct {
		Email string `json:"email"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
			return
		}
	}
	user, ok := h.skillMarketSessionUser(w, r)
	if !ok {
		return
	}
	if !skillMarketEmailMatches(user, req.Email) {
		smError(w, http.StatusForbidden, "email does not match the signed-in account")
		return
	}

	// 权限检查：登录身份必须匹配 Skill 的 author
	sk, err := h.skillStore.Get(skillID)
	if err != nil {
		smError(w, http.StatusNotFound, "skill not found")
		return
	}
	if !strings.EqualFold(sk.Author, user.Email) && sk.UploaderID != user.ID && !strings.EqualFold(sk.UploaderEmail, user.Email) {
		smError(w, http.StatusForbidden, "only the uploader can withdraw this skill")
		return
	}

	// 下架（设为不可见）
	if err := h.skillStore.SetVisibility(skillID, false); err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 从搜索索引中移除，防止已下架的 Skill 仍出现在搜索结果中
	if h.searchSvc != nil {
		_ = h.searchSvc.RemoveSkill(r.Context(), skillID)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "withdrawn"})
}

// ── Tier ─────────────────────────────────────────────────────────────────

// GetAccountTier handles GET /api/v1/account/{email}/tier.
func (h *SkillMarketHandlers) GetAccountTier(w http.ResponseWriter, r *http.Request) {
	email := r.PathValue("email")
	if email == "" {
		smError(w, http.StatusBadRequest, "email is required")
		return
	}
	user, ok := h.skillMarketSessionUser(w, r)
	if !ok {
		return
	}
	if !skillMarketEmailMatches(user, email) {
		smError(w, http.StatusForbidden, "email does not match the signed-in account")
		return
	}
	tier, err := h.rateLimiter.TierSvc().GetTier(r.Context(), user.ID)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	limits := h.rateLimiter.TierSvc().GetLimits(tier.Tier)
	writeJSON(w, http.StatusOK, map[string]any{
		"tier":   tier,
		"limits": limits,
	})
}

// ── API Key Pool ─────────────────────────────────────────────────────────

// UploadAPIKeys handles POST /api/v1/skillmarket/{id}/apikeys/upload.
func (h *SkillMarketHandlers) UploadAPIKeys(w http.ResponseWriter, r *http.Request) {
	skillID := r.PathValue("id")
	if skillID == "" {
		smError(w, http.StatusBadRequest, "skill id is required")
		return
	}
	var req struct {
		EnvName string   `json:"env_name"`
		Keys    []string `json:"keys"`
	}
	if !decodeSkillMarketJSON(w, r, &req, largeJSONBodyLimit) {
		return
	}
	if len(req.Keys) == 0 {
		smError(w, http.StatusBadRequest, "keys is required")
		return
	}
	user, ok := h.skillMarketSessionUser(w, r)
	if !ok {
		return
	}
	if h.skillStore == nil {
		smError(w, http.StatusServiceUnavailable, "skill market unavailable")
		return
	}
	sk, err := h.skillStore.Get(skillID)
	if err != nil {
		smError(w, http.StatusNotFound, "skill not found")
		return
	}
	if !strings.EqualFold(sk.Author, user.Email) && sk.UploaderID != user.ID && !strings.EqualFold(sk.UploaderEmail, user.Email) {
		smError(w, http.StatusForbidden, "only the uploader can upload API keys")
		return
	}
	count, err := h.apiKeySvc.UploadKeys(r.Context(), skillID, req.EnvName, req.Keys)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 补货后自动分配 pending 订单
	fulfilled, _ := h.apiKeySvc.FulfillPendingOrders(r.Context(), skillID)
	writeJSON(w, http.StatusOK, map[string]any{"uploaded": count, "fulfilled_pending": fulfilled})
}

// GetAPIKeyStatus handles GET /api/v1/skillmarket/{id}/apikeys/status.
func (h *SkillMarketHandlers) GetAPIKeyStatus(w http.ResponseWriter, r *http.Request) {
	skillID := r.PathValue("id")
	if skillID == "" {
		smError(w, http.StatusBadRequest, "skill id is required")
		return
	}
	stock := h.apiKeySvc.GetStockStatus(r.Context(), skillID)
	pending := h.apiKeySvc.GetPendingOrderCount(r.Context(), skillID)
	writeJSON(w, http.StatusOK, map[string]any{"stock_status": stock, "pending_orders": pending})
}

// ── Refund ───────────────────────────────────────────────────────────────

// AdminRefund handles POST /api/v1/admin/refund.
func (h *SkillMarketHandlers) AdminRefund(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PurchaseRecordID string `json:"purchase_record_id"`
		AdminEmail       string `json:"admin_email"`
		Reason           string `json:"reason"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	if req.PurchaseRecordID == "" {
		smError(w, http.StatusBadRequest, "purchase_record_id is required")
		return
	}
	if err := h.refundSvc.ProcessRefund(r.Context(), req.PurchaseRecordID, req.AdminEmail, req.Reason); err != nil {
		status := http.StatusInternalServerError
		if err == skillmarket.ErrAlreadyRefunded {
			status = http.StatusConflict
		}
		smError(w, status, err.Error())
		return
	}
	// Credits already travel in the skill-market snapshot. A pet entitlement
	// lives in the pet-store snapshot, so the revoked purchase has to be
	// emitted there too or peers keep serving the pack.
	var petPackID string
	if err := h.store.ReadDB().QueryRowContext(r.Context(), `SELECT pack_id FROM sm_pet_store_purchases WHERE id=?`, req.PurchaseRecordID).Scan(&petPackID); err == nil {
		h.emitPetStoreSync(r.Context(), petPackID)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "refunded"})
}

// RefundSuite is a Suite-specific alias for the generic administrator refund
// endpoint, useful for clients that only know a Suite route.
func (h *SkillMarketHandlers) RefundSuite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PurchaseID string `json:"purchase_id"`
		Reason     string `json:"reason"`
		AdminEmail string `json:"admin_email"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	if strings.TrimSpace(req.PurchaseID) == "" {
		req.PurchaseID = strings.TrimSpace(r.URL.Query().Get("purchase_id"))
	}
	if req.PurchaseID == "" {
		smError(w, http.StatusBadRequest, "purchase_id is required")
		return
	}
	if h.refundSvc == nil {
		smError(w, http.StatusServiceUnavailable, "refund service unavailable")
		return
	}
	if h.store != nil {
		if rec, err := h.store.GetSuitePurchaseByID(r.Context(), req.PurchaseID); err != nil || rec.SuiteID != strings.TrimSpace(r.PathValue("id")) {
			smError(w, http.StatusBadRequest, "purchase does not belong to suite")
			return
		}
	}
	if err := h.refundSvc.ProcessRefund(r.Context(), req.PurchaseID, req.AdminEmail, req.Reason); err != nil {
		status := http.StatusInternalServerError
		if err == skillmarket.ErrAlreadyRefunded {
			status = http.StatusConflict
		}
		smError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "refunded", "suite_id": strings.TrimSpace(r.PathValue("id"))})
}

func (h *SkillMarketHandlers) CapabilityMarketSkillLicenses(ctx context.Context, buyerEmail string) ([]CapabilityMarketLicenseRecord, error) {
	if h == nil || h.refundSvc == nil {
		return []CapabilityMarketLicenseRecord{}, nil
	}
	records, _, err := h.refundSvc.ListPurchases(ctx, strings.TrimSpace(buyerEmail), "", 0, 200)
	if err != nil {
		return nil, err
	}
	items := make([]CapabilityMarketLicenseRecord, 0, len(records))
	for _, rec := range records {
		if rec.Status != "active" {
			continue
		}
		items = append(items, CapabilityMarketLicenseRecord{
			CapabilityType: corelib.CapabilityTypeSkill,
			CapabilityID:   rec.SkillID,
			Source:         corelib.CapabilitySourceHubCenter,
			PurchaseID:     rec.ID,
			BuyerEmail:     rec.BuyerEmail,
			AdminEmail:     rec.BuyerEmail,
			Status:         rec.Status,
			Pricing:        map[string]any{"mode": corelib.CapabilityPricingPaid, "credits": rec.AmountPaid},
			License:        map[string]any{"purchase_type": rec.PurchaseType, "purchased_version": rec.PurchasedVersion, "key_status": rec.KeyStatus},
			CreatedAt:      rec.CreatedAt.Format(time.RFC3339),
		})
	}
	return items, nil
}

func (h *SkillMarketHandlers) CapabilityMarketSkillLicensesForTenant(ctx context.Context, buyerEmail, hubID, tenantID string) ([]CapabilityMarketLicenseRecord, error) {
	if h == nil || h.store == nil {
		return []CapabilityMarketLicenseRecord{}, nil
	}
	hubID = strings.TrimSpace(hubID)
	rawTenantID := strings.TrimSpace(tenantID)
	records, _, err := h.store.ListPurchasesByTenant(ctx, hubID, rawTenantID, strings.TrimSpace(buyerEmail), "", 0, 200)
	if err != nil {
		return nil, err
	}
	items := make([]CapabilityMarketLicenseRecord, 0, len(records))
	for _, rec := range records {
		if rec.Status != "active" {
			continue
		}
		items = append(items, CapabilityMarketLicenseRecord{
			CapabilityType: corelib.CapabilityTypeSkill,
			CapabilityID:   rec.SkillID,
			Source:         corelib.CapabilitySourceHubCenter,
			PurchaseID:     rec.ID,
			HubID:          rec.HubID,
			TenantID:       adminExternalTenantID(rec.TenantID),
			BuyerEmail:     rec.BuyerEmail,
			AdminEmail:     rec.BuyerEmail,
			Status:         rec.Status,
			Pricing:        map[string]any{"mode": corelib.CapabilityPricingPaid, "credits": rec.AmountPaid},
			License:        map[string]any{"purchase_type": rec.PurchaseType, "purchased_version": rec.PurchasedVersion, "key_status": rec.KeyStatus},
			CreatedAt:      rec.CreatedAt.Format(time.RFC3339),
		})
	}
	return items, nil
}

// AdminListPurchases handles GET /api/v1/admin/purchases.
func (h *SkillMarketHandlers) AdminListPurchases(w http.ResponseWriter, r *http.Request) {
	buyerEmail := strings.TrimSpace(r.URL.Query().Get("buyer_email"))
	skillID := strings.TrimSpace(r.URL.Query().Get("skill_id"))
	filter := strings.TrimSpace(r.URL.Query().Get("filter"))
	if filter != "" {
		if buyerEmail == "" && skillID == "" {
			if strings.Contains(filter, "@") {
				buyerEmail = filter
			} else {
				skillID = filter
			}
		}
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	records, total, err := h.refundSvc.ListPurchases(r.Context(), buyerEmail, skillID, offset, limit)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"records": records, "total": total})
}

// ListSuitePurchases exposes Suite entitlements for a buyer or administrator.
func (h *SkillMarketHandlers) ListSuitePurchases(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		smError(w, http.StatusServiceUnavailable, "skill market unavailable")
		return
	}
	suiteID := strings.TrimSpace(r.PathValue("id"))
	buyerID := strings.TrimSpace(r.URL.Query().Get("buyer_id"))
	emailFilter := strings.TrimSpace(r.URL.Query().Get("email"))
	// The public endpoint must always be scoped to a buyer. The admin route is
	// wrapped by RequireAdmin and may intentionally omit a filter.
	if !strings.Contains(r.URL.Path, "/admin/") && buyerID == "" && emailFilter == "" {
		smError(w, http.StatusBadRequest, "buyer_id or email is required")
		return
	}
	if !strings.Contains(r.URL.Path, "/admin/") && h.authSvc != nil {
		token := extractSessionToken(r)
		if token == "" {
			smError(w, http.StatusUnauthorized, "session token required")
			return
		}
		sess, authErr := h.authSvc.ValidateSession(r.Context(), token)
		if authErr != nil {
			smError(w, http.StatusUnauthorized, "session expired or invalid")
			return
		}
		if buyerID != "" && buyerID != sess.UserID {
			smError(w, http.StatusForbidden, "purchase ownership required")
			return
		}
		if emailFilter != "" && !strings.EqualFold(emailFilter, sess.Email) {
			smError(w, http.StatusForbidden, "purchase ownership required")
			return
		}
		buyerID = sess.UserID
		emailFilter = sess.Email
	}
	var items []skillmarket.SuitePurchaseRecord
	var err error
	if buyerID != "" {
		items, err = h.store.ListSuitePurchases(r.Context(), suiteID, buyerID, 200)
	} else if emailFilter != "" {
		items, err = h.store.ListSuitePurchasesByEmail(r.Context(), suiteID, emailFilter, 200)
	} else {
		items, err = h.store.ListSuitePurchases(r.Context(), suiteID, "", 200)
	}
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"purchases": items, "total": len(items)})
}

// GetSuitePurchase returns one Suite entitlement and its current status.
func (h *SkillMarketHandlers) GetSuitePurchase(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		smError(w, http.StatusServiceUnavailable, "skill market unavailable")
		return
	}
	id := strings.TrimSpace(r.PathValue("purchase_id"))
	if id == "" {
		id = strings.TrimSpace(r.PathValue("id"))
	}
	rec, err := h.store.GetSuitePurchaseByID(r.Context(), id)
	if err != nil {
		smError(w, http.StatusNotFound, "suite purchase not found")
		return
	}
	if suiteID := strings.TrimSpace(r.URL.Query().Get("suite_id")); suiteID != "" && suiteID != rec.SuiteID {
		smError(w, http.StatusNotFound, "suite purchase not found")
		return
	}
	if !strings.Contains(r.URL.Path, "/admin/") {
		email := strings.TrimSpace(r.URL.Query().Get("email"))
		if h.authSvc != nil {
			token := extractSessionToken(r)
			if token == "" {
				smError(w, http.StatusUnauthorized, "session token required")
				return
			}
			sess, authErr := h.authSvc.ValidateSession(r.Context(), token)
			if authErr != nil || !strings.EqualFold(sess.Email, rec.BuyerEmail) {
				smError(w, http.StatusForbidden, "purchase ownership required")
				return
			}
		} else if email == "" || !strings.EqualFold(email, rec.BuyerEmail) {
			smError(w, http.StatusForbidden, "purchase ownership required")
			return
		}
	}
	writeJSON(w, http.StatusOK, rec)
}

// ListSuiteAuditEvents returns download, purchase and refund events.
func (h *SkillMarketHandlers) ListSuiteAuditEvents(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		smError(w, http.StatusServiceUnavailable, "skill market unavailable")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := h.store.ListSuiteAuditEventsFiltered(r.Context(), strings.TrimSpace(r.PathValue("id")), strings.TrimSpace(r.URL.Query().Get("event_type")), limit)
	if err != nil {
		smError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": items, "total": len(items)})
}

// ── helpers ─────────────────────────────────────────────────────────────

func smError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func uniqueID(prefix string) string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return fmt.Sprintf("%s-%d-%s", prefix, time.Now().UnixMilli(), hex.EncodeToString(buf[:]))
}

// ────────────────────────────────────────────────────────────────────────────
// Skill ID Ownership Handlers
// ────────────────────────────────────────────────────────────────────────────

// GetSkillIDOwnership handles GET /api/v1/admin/skill-ownership/{skill_id}.
func (h *SkillMarketHandlers) GetSkillIDOwnership(w http.ResponseWriter, r *http.Request) {
	skillID := r.PathValue("skill_id")
	if skillID == "" {
		smError(w, http.StatusBadRequest, "skill_id is required")
		return
	}
	owner, err := h.store.GetSkillIDOwner(r.Context(), skillID)
	if err != nil {
		smError(w, http.StatusInternalServerError, "query failed: "+err.Error())
		return
	}
	if owner == nil {
		smError(w, http.StatusNotFound, "skill_id not registered: "+skillID)
		return
	}
	writeJSON(w, http.StatusOK, owner)
}

// TransferSkillIDOwnership handles POST /api/v1/admin/skill-ownership/transfer.
func (h *SkillMarketHandlers) TransferSkillIDOwnership(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SkillID    string `json:"skill_id"`
		FromUserID string `json:"from_user_id"`
		ToUserID   string `json:"to_user_id"`
		ToEmail    string `json:"to_email"`
	}
	if !decodeSkillMarketJSON(w, r, &req, skillMarketAuthJSONBodyLimit) {
		return
	}
	if req.SkillID == "" || req.FromUserID == "" || req.ToUserID == "" || req.ToEmail == "" {
		smError(w, http.StatusBadRequest, "skill_id, from_user_id, to_user_id, and to_email are required")
		return
	}
	if err := h.store.TransferSkillIDOwnership(r.Context(), req.SkillID, req.FromUserID, req.ToUserID, req.ToEmail); err != nil {
		smError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "transferred", "skill_id": req.SkillID, "new_owner": req.ToUserID})
}

// ListMySkillIDs handles GET /api/v1/account/skill-ids.
// Returns all skill_ids owned by the authenticated user.
func (h *SkillMarketHandlers) ListMySkillIDs(w http.ResponseWriter, r *http.Request) {
	token := extractSessionToken(r)
	if token == "" {
		smError(w, http.StatusUnauthorized, "session token required")
		return
	}
	if h.authSvc == nil {
		smError(w, http.StatusInternalServerError, "auth service not configured")
		return
	}
	sess, err := h.authSvc.ValidateSession(r.Context(), token)
	if err != nil {
		smError(w, http.StatusUnauthorized, "session expired or invalid")
		return
	}
	ids, err := h.store.ListSkillIDsByUser(r.Context(), sess.UserID)
	if err != nil {
		smError(w, http.StatusInternalServerError, "query failed: "+err.Error())
		return
	}
	if ids == nil {
		ids = []skillmarket.SkillIDOwnership{}
	}
	writeJSON(w, http.StatusOK, ids)
}
