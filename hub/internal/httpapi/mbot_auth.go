package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/mail"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const (
	mbotSessionCookie     = "mbot_session"
	mbotSessionMaxAge     = 30 * 24 * 60 * 60
	mbotVerifyCodePrefix  = "mbot:"
	mbotEmailSubject      = "登录验证码"
	mbotSessionCookiePath = "/"
	// mbotLoginCodeTTL is the mbot email login code window. The shared bind
	// default is five minutes; login mail can crawl through a slow SMTP hop,
	// so the code must outlive the delivery, not the other way around.
	mbotLoginCodeTTL = 10 * time.Minute
)

// mbotMailSender is the slice of the hub mailer this login uses. *mail.Service
// already implements it; tests pass a recorder.
type mbotMailSender interface {
	Send(ctx context.Context, to []string, subject, body string) error
}

type mbotLoginRequest struct {
	TenantID    string `json:"tenant_id"`
	Email       string `json:"email"`
	PhoneNumber string `json:"phone_number"`
	VerifyCode  string `json:"verify_code"`
}

// MbotEmailSendCodeHandler emails a code to an existing account. The workspace
// resolves from the request when given, then from the email itself
// (mbotTenantForContactRequest), so the person never answers the workspace
// question. The code key is prefixed so it cannot collide with other logins.
func MbotEmailSendCodeHandler(identity *auth.IdentityService, mailer mbotMailSender) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if identity == nil {
			writeError(w, http.StatusInternalServerError, "IDENTITY_UNAVAILABLE", "Identity service is unavailable")
			return
		}
		req, ok := mbotReadLogin(w, r)
		if !ok {
			return
		}
		email := strings.TrimSpace(strings.ToLower(req.Email))
		if !looksLikeRegistrationContactEmail(email) {
			writeError(w, http.StatusBadRequest, "INVALID_EMAIL", "Valid email is required")
			return
		}
		tenantID, ok := mbotTenantForContactRequest(w, r, identity, req.TenantID, "email", email)
		if !ok {
			return
		}
		if mailer == nil {
			writeError(w, http.StatusServiceUnavailable, "MAIL_NOT_CONFIGURED", "Mail delivery is not configured")
			return
		}
		user, ok := mbotLookupEmail(w, r, identity, tenantID, email)
		if !ok {
			return
		}
		code, err := generateVerifyCode()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CODE_GEN_FAILED", "Failed to generate verification code")
			return
		}
		key := mbotVerifyCodePrefix + email
		previous := snapshotVerifyCode(tenantID, key)
		if !storeVerifyCodeWithTTL(tenantID, key, code, mbotLoginCodeTTL) {
			writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Please wait before requesting a new code")
			return
		}
		body := fmt.Sprintf("您的登录验证码是: %s\r\n\r\n验证码 %d 分钟内有效。如非本人操作，请忽略此消息。", code, int(mbotLoginCodeTTL.Minutes()))
		if err := mailer.Send(r.Context(), []string{email}, mbotEmailSubject, body); err != nil {
			if !rollbackVerifyCode(tenantID, key, code, previous) {
				log.Printf("[mbot-email] send_code_rollback_skipped email=%s", registrationEmailLogIdentity(email))
			}
			writeError(w, http.StatusBadGateway, "MAIL_DELIVERY_FAILED", "The verification code could not be sent")
			return
		}
		_ = user
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                      true,
			"kind":                    "email",
			"tenant_id":               tenantID,
			"expires_min":             int(mbotLoginCodeTTL.Minutes()),
			"code_length":             6,
			"resend_cooldown_seconds": int(verifyCooldown.Seconds()),
		})
	}
}

// MbotEmailVerifyHandler exchanges the emailed code for an HttpOnly session
// cookie. The raw token is not written into the JSON body.
func MbotEmailVerifyHandler(identity *auth.IdentityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if identity == nil {
			writeError(w, http.StatusInternalServerError, "IDENTITY_UNAVAILABLE", "Identity service is unavailable")
			return
		}
		req, ok := mbotReadLogin(w, r)
		if !ok {
			return
		}
		email := strings.TrimSpace(strings.ToLower(req.Email))
		if !looksLikeRegistrationContactEmail(email) {
			writeError(w, http.StatusBadRequest, "INVALID_EMAIL", "Valid email is required")
			return
		}
		// Re-resolve when the body omits the tenant: the code was stored under
		// the tenant send-code resolved, and verifyCodeKey substitutes the
		// default tenant for an empty id.
		tenantID, ok := mbotTenantForContactRequest(w, r, identity, req.TenantID, "email", email)
		if !ok {
			return
		}
		user, ok := mbotLookupEmail(w, r, identity, tenantID, email)
		if !ok {
			return
		}
		key := mbotVerifyCodePrefix + email
		valid, locked := consumeVerifyCode(tenantID, key, strings.TrimSpace(req.VerifyCode))
		if !valid {
			if locked {
				writeError(w, http.StatusTooManyRequests, "VERIFY_LOCKED", "Too many incorrect codes; request a new one")
				return
			}
			writeError(w, http.StatusBadRequest, "INVALID_VERIFY_CODE", "Invalid or expired verification code")
			return
		}
		if !mbotIssueSession(w, r, identity, tenantID, user) {
			return
		}
	}
}

// MbotPhoneSendCodeHandler sends a login SMS through the existing provider.
// The code stays with the provider. An empty tenant is rejected first.
func MbotPhoneSendCodeHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, factory registrationSMSProviderFactory) http.HandlerFunc {
	if factory == nil {
		factory = aliyunDypnsProviderForRegistration
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if identity == nil {
			writeError(w, http.StatusInternalServerError, "IDENTITY_UNAVAILABLE", "Identity service is unavailable")
			return
		}
		req, ok := mbotReadLogin(w, r)
		if !ok {
			return
		}
		phoneNumber := normalizePhoneNumber(req.PhoneNumber)
		if !validRegistrationPhoneNumber(phoneNumber) {
			writeError(w, http.StatusBadRequest, "INVALID_PHONE_NUMBER", "Valid phone number is required")
			return
		}
		// The phone has no email-domain signal, but its identities and the
		// route plane still answer the workspace question.
		tenantID, ok := mbotTenantForContactRequest(w, r, identity, req.TenantID, "phone", phoneNumber)
		if !ok {
			return
		}
		user, ok := mbotLookupPhone(w, r, identity, tenantID, phoneNumber)
		if !ok {
			return
		}
		cfg, err := loadRegistrationAuthConfigForTenant(r, system, tenantID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "REGISTRATION_AUTH_LOAD_FAILED", "Phone sign-in is not available")
			return
		}
		cfg, allowed := registrationSMSEffectiveAuthConfig(cfg, true)
		if !allowed {
			writeError(w, http.StatusBadRequest, "PHONE_REGISTRATION_DISABLED", "Phone sign-in is not enabled")
			return
		}
		smsReq, err := buildAliyunSMSVerifyCodeSendRequest(cfg, registrationSMSBusinessVerifyBoundPhone, phoneNumber)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_SMS_VERIFY_REQUEST", "Phone sign-in is not configured")
			return
		}
		tenantSystem := ScopedSystemSettingsForTenant(tenantID, system)
		usageNow := time.Now()
		remaining, err := reserveRegistrationSMSSend(r.Context(), tenantSystem, phoneNumber, cfg.DailySMSLimit, usageNow)
		if err != nil {
			if limitErr, ok := err.(errRegistrationSMSDailyLimit); ok {
				writeError(w, http.StatusTooManyRequests, "SMS_DAILY_LIMIT_REACHED", limitErr.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "SMS_DAILY_LIMIT_CHECK_FAILED", "Phone sign-in is not available")
			return
		}
		if err := factory(cfg).SendVerifyCode(r.Context(), smsReq); err != nil {
			_ = releaseRegistrationSMSSend(r.Context(), tenantSystem, phoneNumber, usageNow)
			writeError(w, http.StatusBadGateway, "SMS_VERIFY_SEND_FAILED", "The verification code could not be sent")
			return
		}
		_ = user
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                      true,
			"kind":                    "phone",
			"tenant_id":               tenantID,
			"expires_min":             cfg.CodeTTLMinutes,
			"code_length":             cfg.CodeLength,
			"resend_cooldown_seconds": registrationSMSResendCooldownSeconds,
			"daily_sms_remaining":     remaining,
		})
	}
}

// MbotPhoneVerifyHandler checks the provider code and sets the same cookie
// the email path sets.
func MbotPhoneVerifyHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, factory registrationSMSProviderFactory) http.HandlerFunc {
	if factory == nil {
		factory = aliyunDypnsProviderForRegistration
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if identity == nil {
			writeError(w, http.StatusInternalServerError, "IDENTITY_UNAVAILABLE", "Identity service is unavailable")
			return
		}
		req, ok := mbotReadLogin(w, r)
		if !ok {
			return
		}
		phoneNumber := normalizePhoneNumber(req.PhoneNumber)
		if !validRegistrationPhoneNumber(phoneNumber) {
			writeError(w, http.StatusBadRequest, "INVALID_PHONE_NUMBER", "Valid phone number is required")
			return
		}
		// Same resolution as send-code, so the code is consumed under the
		// workspace it was stored in.
		tenantID, ok := mbotTenantForContactRequest(w, r, identity, req.TenantID, "phone", phoneNumber)
		if !ok {
			return
		}
		cfg, err := loadRegistrationAuthConfigForTenant(r, system, tenantID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "REGISTRATION_AUTH_LOAD_FAILED", "Phone sign-in is not available")
			return
		}
		if _, allowed := registrationSMSEffectiveAuthConfig(cfg, true); !allowed {
			writeError(w, http.StatusBadRequest, "PHONE_REGISTRATION_DISABLED", "Phone sign-in is not enabled")
			return
		}
		checkReq, err := buildAliyunSMSVerifyCodeCheckRequest(phoneNumber, strings.TrimSpace(req.VerifyCode))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_VERIFY_CODE", "Invalid or expired verification code")
			return
		}
		passed, err := factory(cfg).CheckVerifyCode(r.Context(), checkReq)
		if err != nil {
			writeError(w, http.StatusBadGateway, "SMS_VERIFY_CHECK_FAILED", "The verification code could not be checked")
			return
		}
		if !passed {
			writeError(w, http.StatusBadRequest, "INVALID_VERIFY_CODE", "Invalid or expired verification code")
			return
		}
		user, ok := mbotLookupPhone(w, r, identity, tenantID, phoneNumber)
		if !ok {
			return
		}
		mbotIssueSession(w, r, identity, tenantID, user)
	}
}

// MbotSessionHandler reports the cookie session. A missing or rejected cookie
// is 401, which sends the browser back to the login screens.
func MbotSessionHandler(identity *auth.IdentityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if identity == nil {
			writeError(w, http.StatusInternalServerError, "IDENTITY_UNAVAILABLE", "Identity service is unavailable")
			return
		}
		principal, ok := botViewerPrincipal(w, r, identity)
		if !ok {
			return
		}
		user, err := identity.UsersRepo().GetByID(r.Context(), principal.UserID)
		if err != nil || user == nil {
			writeError(w, http.StatusUnauthorized, "MACHINE_UNAUTHORIZED", "Session user is unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"tenant_id": principal.TenantID,
			"user_id":   user.ID,
			"email":     user.Email,
		})
	}
}

// MbotLogoutHandler revokes the browser session's viewer token (when identity
// is provided) and clears the browser session cookie. Other clients keep their
// own viewer tokens.
func MbotLogoutHandler(identities ...*auth.IdentityService) http.HandlerFunc {
	var identity *auth.IdentityService
	if len(identities) > 0 {
		identity = identities[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !checkMbotCookieCSRF(r) {
			writeError(w, http.StatusForbidden, "CSRF_REJECTED", "cross-site logout request rejected")
			return
		}
		if identity != nil {
			if cookie, err := r.Cookie(mbotSessionCookie); err == nil && cookie != nil {
				_ = identity.RevokeViewerToken(r.Context(), strings.TrimSpace(cookie.Value))
			}
		}
		clearMbotSessionCookie(w, r)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func mbotReadLogin(w http.ResponseWriter, r *http.Request) (mbotLoginRequest, bool) {
	var req mbotLoginRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
		return req, false
	}
	return req, true
}

// mbotTenantForContactRequest resolves the workspace for a login contact so
// the person never answers the workspace question. Layers, in order:
//  1. an explicit tenant (body / X-Tenant-ID header / tenant_id query hint) —
//     operator intent, e.g. a shared link
//  2. the local identity scan (email: accounts and configured workspace
//     domains; phone: phone identities)
//  3. the HubCenter route plane — the ownership record of where the contact
//     was enrolled; it names a tenant when the local scan could not
//  4. a contact that is still ambiguous with no route-plane answer is refused
//     with a clear message — never put to the person as a choice
//  5. an unknown contact falls to the default tenant, where the later account
//     lookup reports ACCOUNT_NOT_FOUND
//
// Resolution happens BEFORE the verify-code map is touched: verifyCodeKey
// substitutes the default tenant for an empty id, so an unresolved empty
// tenant would silently key the code under tenant_default.
func mbotTenantForContactRequest(w http.ResponseWriter, r *http.Request, identity *auth.IdentityService, explicitTenantID, kind, contact string) (string, bool) {
	if tenantID := strings.TrimSpace(explicitTenantID); tenantID != "" {
		return tenantID, true
	}
	if tenantID := r.Header.Get("X-Tenant-ID"); tenantID != "" {
		return tenantID, true
	}
	if tenantID := r.URL.Query().Get("tenant_id"); tenantID != "" {
		return tenantID, true
	}
	localAmbiguous := false
	if kind == "phone" {
		tenantID, found, ambiguous, err := identity.ResolveTenantByPhone(r.Context(), contact)
		if err != nil && !errors.Is(err, auth.ErrInvalidPhoneNumber) {
			writeError(w, http.StatusInternalServerError, "LOOKUP_FAILED", "The account could not be looked up")
			return "", false
		}
		localAmbiguous = ambiguous
		if !ambiguous && found && strings.TrimSpace(tenantID) != "" {
			return tenantID, true
		}
	} else {
		tenantID, found, ambiguous, err := identity.ResolveTenantByEmail(r.Context(), contact)
		if err != nil && !errors.Is(err, auth.ErrRoutedToAnotherHub) {
			writeError(w, http.StatusInternalServerError, "LOOKUP_FAILED", "The account could not be looked up")
			return "", false
		}
		localAmbiguous = ambiguous
		if !ambiguous && found && strings.TrimSpace(tenantID) != "" {
			return tenantID, true
		}
	}
	// The route plane is the ownership record: where this contact was
	// enrolled, and under which tenant on that hub. It answers what the local
	// scan could not — including phones, which have no local resolver signal
	// beyond their identities. A route naming ANOTHER hub carries no tenant
	// here; the account lookup's route check reports it.
	_, routeTenant, ok, err := identity.ResolveUserRouteTenant(r.Context(), contact)
	if err == nil && ok && strings.TrimSpace(routeTenant) != "" {
		return routeTenant, true
	}
	if err != nil {
		log.Printf("[mbot-login] route_tenant_lookup_failed contact=%s err=%v", kind, err)
	}
	if localAmbiguous {
		writeError(w, http.StatusBadRequest, "TENANT_AMBIGUOUS", "This contact matches more than one workspace")
		return "", false
	}
	return store.DefaultTenantID, true
}

func mbotLookupEmail(w http.ResponseWriter, r *http.Request, identity *auth.IdentityService, tenantID, email string) (*store.User, bool) {
	ctx := auth.WithTenant(r.Context(), tenantID)
	user, err := identity.LookupUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, auth.ErrRoutedToAnotherHub) {
			mbotWriteRouted(w, err)
			return nil, false
		}
		writeError(w, http.StatusInternalServerError, "LOOKUP_FAILED", "The account could not be looked up")
		return nil, false
	}
	if user == nil {
		mbotWriteEmailMiss(w, r, identity, tenantID, email)
		return nil, false
	}
	if user.Status != "active" {
		writeError(w, http.StatusForbidden, "ACCOUNT_INACTIVE", "This account is not active")
		return nil, false
	}
	if err := identity.CanRegisterUserRoute(ctx, email); err != nil {
		if errors.Is(err, auth.ErrRoutedToAnotherHub) {
			mbotWriteRouted(w, err)
			return nil, false
		}
		writeError(w, http.StatusInternalServerError, "LOOKUP_FAILED", "The account could not be looked up")
		return nil, false
	}
	return user, true
}

func mbotLookupPhone(w http.ResponseWriter, r *http.Request, identity *auth.IdentityService, tenantID, phoneNumber string) (*store.User, bool) {
	user, err := identity.LookupUserByPhone(auth.WithTenant(r.Context(), tenantID), phoneNumber)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "LOOKUP_FAILED", "The account could not be looked up")
		return nil, false
	}
	if user == nil {
		writeError(w, http.StatusNotFound, "ACCOUNT_NOT_FOUND", "No account uses this phone number")
		return nil, false
	}
	if user.Status != "active" {
		writeError(w, http.StatusForbidden, "ACCOUNT_INACTIVE", "This account is not active")
		return nil, false
	}
	return user, true
}

// mbotWriteEmailMiss tells the person why this typed workspace did not match.
// It never switches them onto another workspace and never starts signup.
func mbotWriteEmailMiss(w http.ResponseWriter, r *http.Request, identity *auth.IdentityService, tenantID, email string) {
	if identity != nil {
		resolved, found, ambiguous, err := identity.ResolveTenantByEmail(r.Context(), email)
		if err != nil && errors.Is(err, auth.ErrRoutedToAnotherHub) {
			mbotWriteRouted(w, err)
			return
		}
		if ambiguous {
			writeError(w, http.StatusBadRequest, "TENANT_AMBIGUOUS", "This email matches more than one workspace")
			return
		}
		if found && strings.TrimSpace(resolved) != "" && strings.TrimSpace(resolved) != tenantID {
			writeError(w, http.StatusBadRequest, "TENANT_MISMATCH", "This account is not in the workspace you typed")
			return
		}
	}
	writeError(w, http.StatusNotFound, "ACCOUNT_NOT_FOUND", "No account uses this email")
}

func mbotWriteRouted(w http.ResponseWriter, err error) {
	_ = err
	writeError(w, http.StatusConflict, "EMAIL_ROUTED_TO_ANOTHER_HUB", "This account is served by another Hub")
}

func mbotIssueSession(w http.ResponseWriter, r *http.Request, identity *auth.IdentityService, tenantID string, user *store.User) bool {
	raw, err := identity.IssueViewerTokenForUser(auth.WithTenant(r.Context(), tenantID), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOKEN_ISSUE_FAILED", "Failed to issue a session")
		return false
	}
	setMbotSessionCookie(w, r, raw)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"kind":      "session",
		"tenant_id": tenantID,
		"user_id":   user.ID,
		"email":     user.Email,
	})
	return true
}

func mbotSessionSecure(r *http.Request) bool {
	if r != nil && r.TLS != nil {
		return true
	}
	if r == nil {
		return false
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if strings.TrimSpace(proto) == "" {
		return false
	}
	first := strings.TrimSpace(strings.Split(proto, ",")[0])
	return strings.EqualFold(first, "https")
}

func setMbotSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     mbotSessionCookie,
		Value:    token,
		Path:     mbotSessionCookiePath,
		MaxAge:   mbotSessionMaxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   mbotSessionSecure(r),
	})
}

func clearMbotSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     mbotSessionCookie,
		Value:    "",
		Path:     mbotSessionCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   mbotSessionSecure(r),
	})
}

// Compile-time check that the production mailer satisfies the login sender.
var _ mbotMailSender = (*mail.Service)(nil)
