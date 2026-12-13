package httpapi

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/device"
	"github.com/RapidAI/CodeClaw/hub/internal/feishu"
	"github.com/RapidAI/CodeClaw/hub/internal/invitation"
	"github.com/RapidAI/CodeClaw/hub/internal/mail"
)

// IMBindingCleaner can remove IM bindings for a given email.
// Implemented by qqbot.Plugin and any other IM plugin with email bindings.
type IMBindingCleaner interface {
	RemoveBindingByEmail(email string)
}

type IMTenantBindingCleaner interface {
	RemoveBindingByTenantEmail(tenantID, email string)
}

func removeIMBindingsForTenant(cleaners []IMBindingCleaner, tenantID, email string) {
	for _, cleaner := range cleaners {
		if cleaner == nil {
			continue
		}
		if tenantCleaner, ok := cleaner.(IMTenantBindingCleaner); ok {
			tenantCleaner.RemoveBindingByTenantEmail(tenantID, email)
			continue
		}
		if tenantID == DefaultTenantID {
			cleaner.RemoveBindingByEmail(email)
		}
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// In-memory verification code store with rate limiting and auto-cleanup.
// ──────────────────────────────────────────────────────────────────────────────

const (
	verifyCodeTTL      = 5 * time.Minute
	verifyCooldown     = 60 * time.Second // min interval between send-code requests per email
	verifyMaxAttempts  = 5                // max wrong code attempts before lockout
	verifyCleanupEvery = 10 * time.Minute
)

type verifyEntry struct {
	Code      string
	ExpiresAt time.Time
	SentAt    time.Time
	Attempts  int
}

var (
	verifyCodes     = map[string]*verifyEntry{}
	verifyMu        sync.Mutex
	verifyLastClean = time.Now()
)

func generateVerifyCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", fmt.Errorf("generating verify code: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func verifyCodeKey(tenantID, email string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	return tenantID + "\x00" + strings.TrimSpace(strings.ToLower(email))
}

// storeVerifyCode stores a code and returns false if cooldown hasn't elapsed.
func storeVerifyCode(tenantID, email, code string) bool {
	return storeVerifyCodeWithTTL(tenantID, email, code, verifyCodeTTL)
}

// storeVerifyCodeWithTTL stores a code with an explicit validity window and
// returns false if cooldown hasn't elapsed. The bind page keeps the shared
// five-minute default; the mbot login asks for a longer window so a slowly
// delivered mail still leaves time to read and type the code.
func storeVerifyCodeWithTTL(tenantID, email, code string, ttl time.Duration) bool {
	verifyMu.Lock()
	defer verifyMu.Unlock()
	cleanupExpiredLocked()
	key := verifyCodeKey(tenantID, email)
	if entry, ok := verifyCodes[key]; ok {
		if time.Since(entry.SentAt) < verifyCooldown {
			return false // rate limited
		}
	}
	now := time.Now()
	verifyCodes[key] = &verifyEntry{
		Code:      code,
		ExpiresAt: now.Add(ttl),
		SentAt:    now,
	}
	return true
}

func deleteVerifyCode(tenantID, email string) {
	verifyMu.Lock()
	defer verifyMu.Unlock()
	delete(verifyCodes, verifyCodeKey(tenantID, email))
}

// snapshotVerifyCode returns a detached copy so a failed delivery can restore
// the previously delivered code without sharing mutable attempt state.
func snapshotVerifyCode(tenantID, email string) *verifyEntry {
	verifyMu.Lock()
	defer verifyMu.Unlock()
	entry := verifyCodes[verifyCodeKey(tenantID, email)]
	if entry == nil || time.Now().After(entry.ExpiresAt) {
		return nil
	}
	copy := *entry
	return &copy
}

// rollbackVerifyCode restores the previous entry only when the failed send's
// code is still current. This prevents a late failure from deleting or
// replacing a newer code created by another request.
func rollbackVerifyCode(tenantID, email, failedCode string, previous *verifyEntry) bool {
	verifyMu.Lock()
	defer verifyMu.Unlock()
	key := verifyCodeKey(tenantID, email)
	current := verifyCodes[key]
	if current == nil || subtle.ConstantTimeCompare([]byte(current.Code), []byte(failedCode)) != 1 {
		return false
	}
	if previous != nil && time.Now().Before(previous.ExpiresAt) {
		copy := *previous
		verifyCodes[key] = &copy
	} else {
		delete(verifyCodes, key)
	}
	return true
}

func consumeVerifyCode(tenantID, email, code string) (ok bool, locked bool) {
	verifyMu.Lock()
	defer verifyMu.Unlock()
	key := verifyCodeKey(tenantID, email)
	entry, exists := verifyCodes[key]
	if !exists || time.Now().After(entry.ExpiresAt) {
		delete(verifyCodes, key)
		return false, false
	}
	if entry.Attempts >= verifyMaxAttempts {
		delete(verifyCodes, key) // force re-send
		return false, true
	}
	if subtle.ConstantTimeCompare([]byte(entry.Code), []byte(code)) != 1 {
		entry.Attempts++
		return false, entry.Attempts >= verifyMaxAttempts
	}
	delete(verifyCodes, key)
	return true, false
}

// cleanupExpiredLocked removes stale entries. Must be called with verifyMu held.
func cleanupExpiredLocked() {
	if time.Since(verifyLastClean) < verifyCleanupEvery {
		return
	}
	now := time.Now()
	for k, v := range verifyCodes {
		if now.After(v.ExpiresAt) {
			delete(verifyCodes, k)
		}
	}
	verifyLastClean = now
}

// ──────────────────────────────────────────────────────────────────────────────
// Public (no-auth) binding page API handlers
// ──────────────────────────────────────────────────────────────────────────────

// BindQueryHandler returns binding info for an email.
// POST /api/bind/query  { "email": "..." }
func BindQueryHandler(identity *auth.IdentityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Email string `json:"email"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		email := strings.TrimSpace(strings.ToLower(req.Email))
		if email == "" {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Email is required")
			return
		}
		tenantID, err := tenantIDForEmailRequest(r, identity, email)
		if err != nil {
			writeError(w, http.StatusBadRequest, "TENANT_AMBIGUOUS", err.Error())
			return
		}
		ctx := auth.WithTenant(r.Context(), tenantID)
		user, err := identity.LookupUserByEmail(ctx, email)
		if err != nil {
			writeError(w, http.StatusBadRequest, "LOOKUP_FAILED", err.Error())
			return
		}
		if user == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"bound": false,
				"email": email,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"bound":             true,
			"tenant_id":         user.TenantID,
			"email":             user.Email,
			"sn":                user.SN,
			"status":            user.Status,
			"enrollment_status": user.EnrollmentStatus,
			"created_at":        user.CreatedAt.Format(time.RFC3339),
		})
	}
}

// BindSendCodeHandler sends a 6-digit verification code via email and/or feishu.
// POST /api/bind/send-code  { "email": "...", "channel": "email"|"feishu"|"both" }
func BindSendCodeHandler(identity *auth.IdentityService, mailer *mail.Service, feishuNotifier *feishu.Notifier) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Email   string `json:"email"`
			Channel string `json:"channel"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		email := strings.TrimSpace(strings.ToLower(req.Email))
		if email == "" {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Email is required")
			return
		}
		channel := strings.TrimSpace(strings.ToLower(req.Channel))
		if channel != "email" && channel != "feishu" && channel != "both" {
			channel = "email"
		}

		// Must be a bound user
		tenantID, err := tenantIDForEmailRequest(r, identity, email)
		if err != nil {
			writeError(w, http.StatusBadRequest, "TENANT_AMBIGUOUS", err.Error())
			return
		}
		ctx := auth.WithTenant(r.Context(), tenantID)
		user, err := identity.LookupUserByEmail(ctx, email)
		if err != nil || user == nil {
			writeError(w, http.StatusBadRequest, "NOT_BOUND", "This email is not bound")
			return
		}

		code, err := generateVerifyCode()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CODE_GEN_FAILED", "Failed to generate verification code")
			return
		}

		key := email
		previousCode := snapshotVerifyCode(tenantID, key)
		if !storeVerifyCode(tenantID, key, code) {
			writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Please wait 60 seconds before requesting a new code")
			return
		}

		sentVia := []string{}
		codeMsg := fmt.Sprintf("您的解绑验证码是: %s\r\n\r\n验证码 %d 分钟内有效。如非本人操作，请忽略此消息。", code, int(verifyCodeTTL.Minutes()))

		if channel == "email" || channel == "both" {
			if mailer != nil {
				if sendErr := mailer.Send(r.Context(), []string{email}, "MaClaw 解绑验证码", codeMsg); sendErr != nil {
					log.Printf("[bind] send email verify code failed for %s: %v", email, sendErr)
				} else {
					sentVia = append(sentVia, "email")
				}
			}
		}

		if channel == "feishu" || channel == "both" {
			if feishuNotifier != nil {
				openID := feishuNotifier.ResolveOpenIDByTenantEmail(tenantID, email)
				if openID != "" {
					feishuNotifier.SendTextToOpenID(openID, fmt.Sprintf("MaClaw 解绑验证码: %s（%d分钟内有效）", code, int(verifyCodeTTL.Minutes())))
					sentVia = append(sentVia, "feishu")
				}
			}
		}

		if len(sentVia) == 0 {
			// Never reserve a code that was not delivered. If this was a resend,
			// restore the prior delivered code so the user can still finish the
			// operation instead of being locked out by a mail outage.
			if !rollbackVerifyCode(tenantID, key, code, previousCode) {
				log.Printf("[bind] send code rollback skipped tenant_id=%s email=%s reason=code_replaced", tenantID, registrationEmailLogIdentity(email))
			}
			writeError(w, http.StatusInternalServerError, "SEND_FAILED", "Failed to send verification code via any channel")
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"sent_via": sentVia,
		})
	}
}

// BindUnbindHandler verifies code, deletes all machines, invalidates the
// invitation code, and removes IM bindings (Feishu, QQ Bot, etc.) for the email.
// POST /api/bind/unbind  { "email": "...", "code": "..." }
func BindUnbindHandler(identity *auth.IdentityService, deviceSvc *device.Service, invitationSvc *invitation.Service, feishuNotifier *feishu.Notifier, imCleaners []IMBindingCleaner, purger ...*UserDataPurger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Email string `json:"email"`
			Code  string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		email := strings.TrimSpace(strings.ToLower(req.Email))
		code := strings.TrimSpace(req.Code)
		if email == "" || code == "" {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Email and code are required")
			return
		}

		tenantID, err := tenantIDForEmailRequest(r, identity, email)
		if err != nil {
			writeError(w, http.StatusBadRequest, "TENANT_AMBIGUOUS", err.Error())
			return
		}
		ok, locked := consumeVerifyCode(tenantID, email, code)
		if locked {
			writeError(w, http.StatusTooManyRequests, "TOO_MANY_ATTEMPTS", "Too many wrong attempts, please request a new code")
			return
		}
		if !ok {
			writeError(w, http.StatusBadRequest, "INVALID_CODE", "Verification code is invalid or expired")
			return
		}

		ctx := auth.WithTenant(r.Context(), tenantID)
		user, err := identity.LookupUserByEmail(ctx, email)
		if err != nil || user == nil {
			writeError(w, http.StatusBadRequest, "NOT_BOUND", "This email is not bound")
			return
		}

		// Use unified purger if available.
		if len(purger) > 0 && purger[0] != nil {
			result, purgeErr := purger[0].PurgeAll(r.Context(), user)
			if purgeErr != nil {
				writeError(w, http.StatusInternalServerError, "UNBIND_FAILED", purgeErr.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":               true,
				"tenant_id":        tenantID,
				"deleted_machines": result.DeletedMachines,
				"codes_deleted":    result.DeletedInvitationCodes,
				"email":            email,
			})
			return
		}

		// Legacy fallback: no purger available.
		deleted, err := deviceSvc.ForceDeleteMachinesByTenantUser(r.Context(), tenantID, user.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "UNBIND_FAILED", err.Error())
			return
		}

		var codesDeleted int64
		if invitationSvc != nil {
			codesDeleted, err = invitationSvc.DeleteCodeByTenantEmail(ctx, tenantID, email)
			if err != nil {
				log.Printf("[bind] delete invitation code for %s failed: %v", email, err)
			}
		}

		if feishuNotifier != nil {
			feishuNotifier.RemoveOpenIDForTenant(tenantID, email)
		}
		removeIMBindingsForTenant(imCleaners, tenantID, email)

		if repo := identity.UsersRepo(); repo != nil {
			if err := repo.DeleteByTenantEmail(ctx, tenantID, email); err != nil {
				log.Printf("[bind] delete user record for %s failed: %v", email, err)
			}
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"tenant_id":        tenantID,
			"deleted_machines": deleted,
			"codes_deleted":    codesDeleted,
			"email":            email,
		})
	}
}

// BindConfigHandler returns public binding configuration (no auth required).
// GET /api/bind/config
func BindConfigHandler(invitationSvc *invitation.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		invRequired := false
		if invitationSvc != nil {
			if req, err := invitationSvc.IsRequired(r.Context()); err == nil {
				invRequired = req
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"invitation_code_required": invRequired,
		})
	}
}
