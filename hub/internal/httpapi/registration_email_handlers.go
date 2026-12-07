package httpapi

import (
	"bytes"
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
	"github.com/RapidAI/CodeClaw/hub/internal/invitation"
	"github.com/RapidAI/CodeClaw/hub/internal/mail"
	"github.com/RapidAI/CodeClaw/hub/internal/security"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type RegistrationEmailSendCodeRequest struct {
	Email          string `json:"email"`
	TenantID       string `json:"tenant_id,omitempty"`
	InvitationCode string `json:"invitation_code,omitempty"`
}

type RegistrationEmailVerifyAndStartRequest struct {
	EnrollStartRequest
	VerifyCode string `json:"verify_code"`
}

// RegistrationEmailSendCodeHandler sends the login code before a machine is
// enrolled. The same endpoint deliberately serves new and returning users so
// the client never needs to reveal whether an account already exists.
func RegistrationEmailSendCodeHandler(identity *auth.IdentityService, mailer *mail.Service, systems ...store.SystemSettingsRepository) http.HandlerFunc {
	var system store.SystemSettingsRepository
	if len(systems) > 0 {
		system = systems[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		startedAt := time.Now()
		if identity == nil {
			log.Printf("[onboarding-email] send_code_rejected code=IDENTITY_UNAVAILABLE")
			writeError(w, http.StatusInternalServerError, "IDENTITY_UNAVAILABLE", "Identity service is unavailable")
			return
		}
		var req RegistrationEmailSendCodeRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
			log.Printf("[onboarding-email] send_code_rejected code=INVALID_JSON err=%v", err)
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		email := strings.TrimSpace(strings.ToLower(req.Email))
		emailLog := registrationEmailLogIdentity(email)
		domainLog := registrationEmailDomainLog(email)
		tenantHint := strings.TrimSpace(req.TenantID)
		invitePresent := 0
		if strings.TrimSpace(req.InvitationCode) != "" {
			invitePresent = 1
		}
		log.Printf("[onboarding-email] send_code_begin email=%s domain=%s tenant_hint=%s invite=%d", emailLog, domainLog, tenantHint, invitePresent)
		if !looksLikeRegistrationContactEmail(email) {
			code, message := registrationContactEmailError(email)
			log.Printf("[onboarding-email] send_code_rejected email=%s domain=%s code=%s elapsed=%s", emailLog, domainLog, code, time.Since(startedAt))
			writeError(w, http.StatusBadRequest, code, message)
			return
		}
		tenantID := tenantHint
		tenantSource := "hint"
		if tenantID == "" {
			var err error
			tenantID, err = tenantIDForEmailRequest(r, identity, email)
			if err != nil {
				log.Printf("[onboarding-email] send_code_rejected email=%s domain=%s code=TENANT_AMBIGUOUS err=%v elapsed=%s", emailLog, domainLog, err, time.Since(startedAt))
				writeError(w, http.StatusBadRequest, "TENANT_AMBIGUOUS", err.Error())
				return
			}
			tenantSource = "resolve"
		}
		if aligned, source, alignErr := registrationTenantAlignedToInvitation(auth.WithTenant(r.Context(), tenantID), identity, tenantID, email, req.InvitationCode); alignErr != nil {
			status, code := registrationEmailEnrollmentValidationError(alignErr)
			log.Printf("[onboarding-email] send_code_rejected email=%s domain=%s tenant_id=%s tenant_source=%s code=%s invite=%d err=%v elapsed=%s", emailLog, domainLog, tenantID, tenantSource, code, invitePresent, alignErr, time.Since(startedAt))
			writeError(w, status, code, alignErr.Error())
			return
		} else if source != "" {
			tenantID = aligned
			tenantSource = source
		}
		authMethod := registrationAuthMethodEmail
		if system != nil {
			cfg, configErr := loadRegistrationAuthConfigForTenant(r, system, tenantID)
			if configErr != nil {
				log.Printf("[onboarding-email] send_code_rejected email=%s domain=%s tenant_id=%s tenant_source=%s code=REGISTRATION_AUTH_LOAD_FAILED err=%v elapsed=%s", emailLog, domainLog, tenantID, tenantSource, configErr, time.Since(startedAt))
				writeError(w, http.StatusInternalServerError, "REGISTRATION_AUTH_LOAD_FAILED", configErr.Error())
				return
			}
			authMethod = cfg.Method
			if cfg.Method == registrationAuthMethodPhone {
				log.Printf("[onboarding-email] send_code_rejected email=%s domain=%s tenant_id=%s tenant_source=%s method=%s code=EMAIL_REGISTRATION_DISABLED elapsed=%s", emailLog, domainLog, tenantID, tenantSource, authMethod, time.Since(startedAt))
				writeError(w, http.StatusBadRequest, "EMAIL_REGISTRATION_DISABLED", "Email registration is not enabled")
				return
			}
		}
		ctx := auth.WithTenant(r.Context(), tenantID)
		if err := identity.ValidateEmailEnrollmentWithInvitation(ctx, email, req.InvitationCode); err != nil {
			status, code := registrationEmailEnrollmentValidationError(err)
			log.Printf("[onboarding-email] send_code_rejected email=%s domain=%s tenant_id=%s tenant_source=%s method=%s code=%s invite=%d err=%v elapsed=%s", emailLog, domainLog, tenantID, tenantSource, authMethod, code, invitePresent, err, time.Since(startedAt))
			writeError(w, status, code, err.Error())
			return
		}
		if mailer == nil {
			log.Printf("[onboarding-email] send_code_rejected email=%s domain=%s tenant_id=%s method=%s code=MAIL_NOT_CONFIGURED elapsed=%s", emailLog, domainLog, tenantID, authMethod, time.Since(startedAt))
			writeError(w, http.StatusServiceUnavailable, "MAIL_NOT_CONFIGURED", "Mail delivery is not configured")
			return
		}
		code, err := generateVerifyCode()
		if err != nil {
			log.Printf("[onboarding-email] send_code_rejected email=%s tenant_id=%s code=CODE_GEN_FAILED err=%v elapsed=%s", emailLog, tenantID, err, time.Since(startedAt))
			writeError(w, http.StatusInternalServerError, "CODE_GEN_FAILED", "Failed to generate verification code")
			return
		}
		key := "enroll:" + email
		previousCode := snapshotVerifyCode(tenantID, key)
		if !storeVerifyCode(tenantID, key, code) {
			log.Printf("[onboarding-email] send_code_rejected email=%s tenant_id=%s code=RATE_LIMITED elapsed=%s", emailLog, tenantID, time.Since(startedAt))
			writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "Please wait 60 seconds before requesting a new code")
			return
		}
		body := fmt.Sprintf("您的登录验证码是: %s\r\n\r\n验证码 %d 分钟内有效。如非本人操作，请忽略此消息。", code, int(verifyCodeTTL.Minutes()))
		if err := mailer.Send(ctx, []string{email}, "MaClaw 登录验证码", body); err != nil {
			status, deliveryCode := registrationEmailDeliveryError(err)
			log.Printf("[onboarding-email] send_code_failed email=%s domain=%s tenant_id=%s method=%s elapsed=%s err=%v", emailLog, domainLog, tenantID, authMethod, time.Since(startedAt), err)
			if !rollbackVerifyCode(tenantID, key, code, previousCode) {
				log.Printf("[onboarding-email] send_code_rollback_skipped email=%s tenant_id=%s reason=code_replaced", emailLog, tenantID)
			}
			writeError(w, status, deliveryCode, err.Error())
			return
		}
		log.Printf("[onboarding-email] send_code_succeeded email=%s domain=%s tenant_id=%s tenant_source=%s method=%s elapsed=%s expires_min=%d", emailLog, domainLog, tenantID, tenantSource, authMethod, time.Since(startedAt), int(verifyCodeTTL.Minutes()))
		result := map[string]any{
			"ok": true, "kind": "email", "tenant_id": tenantID,
			"expires_min": int(verifyCodeTTL.Minutes()), "code_length": 6,
			"resend_cooldown_seconds": int(verifyCooldown.Seconds()),
		}
		writeJSON(w, http.StatusOK, result)
	}
}

func RegistrationEmailVerifyAndStartHandler(identity *auth.IdentityService, invSvc *invitation.Service, securitySvc *security.SecurityService, systems ...store.SystemSettingsRepository) http.HandlerFunc {
	var system store.SystemSettingsRepository
	if len(systems) > 0 {
		system = systems[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		startedAt := time.Now()
		var req RegistrationEmailVerifyAndStartRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
			log.Printf("[onboarding-email] verify_rejected code=INVALID_JSON err=%v", err)
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		email := strings.TrimSpace(strings.ToLower(req.Email))
		emailLog := registrationEmailLogIdentity(email)
		domainLog := registrationEmailDomainLog(email)
		tenantHint := strings.TrimSpace(req.TenantID)
		clientID := strings.TrimSpace(req.ClientID)
		invitePresent := 0
		if strings.TrimSpace(req.InvitationCode) != "" {
			invitePresent = 1
		}
		log.Printf("[onboarding-email] verify_begin email=%s domain=%s tenant_hint=%s client_id=%s machine_name=%q invite=%d", emailLog, domainLog, tenantHint, clientID, strings.TrimSpace(req.MachineName), invitePresent)
		if !looksLikeRegistrationContactEmail(email) {
			code, message := registrationContactEmailError(email)
			log.Printf("[onboarding-email] verify_rejected email=%s domain=%s code=%s elapsed=%s", emailLog, domainLog, code, time.Since(startedAt))
			writeError(w, http.StatusBadRequest, code, message)
			return
		}
		tenantID := tenantHint
		tenantSource := "hint"
		if tenantID == "" {
			var err error
			tenantID, err = tenantIDForEmailRequest(r, identity, email)
			if err != nil {
				log.Printf("[onboarding-email] verify_rejected email=%s domain=%s code=TENANT_AMBIGUOUS err=%v elapsed=%s", emailLog, domainLog, err, time.Since(startedAt))
				writeError(w, http.StatusBadRequest, "TENANT_AMBIGUOUS", err.Error())
				return
			}
			tenantSource = "resolve"
		}
		if aligned, source, alignErr := registrationTenantAlignedToInvitation(auth.WithTenant(r.Context(), tenantID), identity, tenantID, email, req.InvitationCode); alignErr != nil {
			status, code := registrationEmailEnrollmentValidationError(alignErr)
			log.Printf("[onboarding-email] verify_rejected email=%s domain=%s tenant_id=%s tenant_source=%s code=%s invite=%d err=%v elapsed=%s", emailLog, domainLog, tenantID, tenantSource, code, invitePresent, alignErr, time.Since(startedAt))
			writeError(w, status, code, alignErr.Error())
			return
		} else if source != "" {
			tenantID = aligned
			tenantSource = source
		}
		authMethod := registrationAuthMethodEmail
		if system != nil {
			cfg, configErr := loadRegistrationAuthConfigForTenant(r, system, tenantID)
			if configErr != nil {
				log.Printf("[onboarding-email] verify_rejected email=%s domain=%s tenant_id=%s tenant_source=%s code=REGISTRATION_AUTH_LOAD_FAILED err=%v elapsed=%s", emailLog, domainLog, tenantID, tenantSource, configErr, time.Since(startedAt))
				writeError(w, http.StatusInternalServerError, "REGISTRATION_AUTH_LOAD_FAILED", configErr.Error())
				return
			}
			authMethod = cfg.Method
			if cfg.Method == registrationAuthMethodPhone {
				log.Printf("[onboarding-email] verify_rejected email=%s domain=%s tenant_id=%s tenant_source=%s method=%s code=EMAIL_REGISTRATION_DISABLED elapsed=%s", emailLog, domainLog, tenantID, tenantSource, authMethod, time.Since(startedAt))
				writeError(w, http.StatusBadRequest, "EMAIL_REGISTRATION_DISABLED", "Email registration is not enabled")
				return
			}
		}
		// Do this before consuming the one-time code. Tenant policy or routing can
		// change after a code is sent; the user must be able to retry with the
		// same valid code once that recoverable server-side issue is corrected.
		if identity != nil {
			ctx := auth.WithTenant(r.Context(), tenantID)
			if err := identity.ValidateEmailEnrollmentWithInvitation(ctx, email, req.InvitationCode); err != nil {
				status, code := registrationEmailEnrollmentValidationError(err)
				log.Printf("[onboarding-email] verify_rejected email=%s domain=%s tenant_id=%s tenant_source=%s method=%s code=%s err=%v elapsed=%s", emailLog, domainLog, tenantID, tenantSource, authMethod, code, err, time.Since(startedAt))
				writeError(w, status, code, err.Error())
				return
			}
		}
		key := "enroll:" + email
		valid, locked := consumeVerifyCode(tenantID, key, strings.TrimSpace(req.VerifyCode))
		if !valid {
			code := "INVALID_VERIFY_CODE"
			if locked {
				code = "VERIFY_LOCKED"
			}
			log.Printf("[onboarding-email] verify_rejected email=%s domain=%s tenant_id=%s method=%s code=%s locked=%t elapsed=%s", emailLog, domainLog, tenantID, authMethod, code, locked, time.Since(startedAt))
			if locked {
				writeError(w, http.StatusTooManyRequests, "VERIFY_LOCKED", "Too many attempts. Please request a new code")
			} else {
				writeError(w, http.StatusBadRequest, "INVALID_VERIFY_CODE", "Invalid or expired verification code")
			}
			return
		}
		log.Printf("[onboarding-email] verify_succeeded email=%s domain=%s tenant_id=%s tenant_source=%s method=%s client_id=%s elapsed=%s", emailLog, domainLog, tenantID, tenantSource, authMethod, clientID, time.Since(startedAt))

		req.Email = email
		req.TenantID = tenantID
		data, err := json.Marshal(req.EnrollStartRequest)
		if err != nil {
			log.Printf("[onboarding-email] verify_rejected email=%s tenant_id=%s code=ENROLL_FAILED err=%v elapsed=%s", emailLog, tenantID, err, time.Since(startedAt))
			writeError(w, http.StatusInternalServerError, "ENROLL_FAILED", err.Error())
			return
		}
		next := r.Clone(withEmailVerifiedEnrollment(r.Context(), tenantID))
		next.Body = io.NopCloser(bytes.NewReader(data))
		next.ContentLength = int64(len(data))
		next.Header = r.Header.Clone()
		next.Header.Set("Content-Type", "application/json")
		EnrollStartHandler(identity, invSvc, securitySvc)(w, next)
	}
}

// RegistrationEmailStartWithInvitationHandler supports the deliberately
// narrow no-email-OTP policy: the tenant must turn the policy on and the
// client must present an invitation code. The invitation is the alternate
// enrollment proof for this narrow flow; it suppresses the registration email
// check without claiming that the email address itself was verified.
func RegistrationEmailStartWithInvitationHandler(identity *auth.IdentityService, invSvc *invitation.Service, securitySvc *security.SecurityService, systems ...store.SystemSettingsRepository) http.HandlerFunc {
	var system store.SystemSettingsRepository
	if len(systems) > 0 {
		system = systems[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if identity == nil || invSvc == nil {
			writeError(w, http.StatusInternalServerError, "IDENTITY_UNAVAILABLE", "Invitation registration is unavailable")
			return
		}
		var req EnrollStartRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		email := strings.TrimSpace(strings.ToLower(req.Email))
		if !looksLikeRegistrationContactEmail(email) || strings.TrimSpace(req.InvitationCode) == "" {
			writeError(w, http.StatusBadRequest, "INVITATION_CODE_REQUIRED", "A valid email and invitation code are required")
			return
		}
		tenantID := strings.TrimSpace(req.TenantID)
		if tenantID == "" {
			var err error
			tenantID, err = tenantIDForEmailRequest(r, identity, email)
			if err != nil {
				writeError(w, http.StatusBadRequest, "TENANT_AMBIGUOUS", err.Error())
				return
			}
		}
		if aligned, _, alignErr := registrationTenantAlignedToInvitation(auth.WithTenant(r.Context(), tenantID), identity, tenantID, email, req.InvitationCode); alignErr != nil {
			status, code := registrationEmailEnrollmentValidationError(alignErr)
			writeError(w, status, code, alignErr.Error())
			return
		} else if aligned != tenantID {
			tenantID = aligned
		}
		cfg, err := loadRegistrationAuthConfigForTenant(r, system, tenantID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "REGISTRATION_AUTH_LOAD_FAILED", err.Error())
			return
		}
		if (cfg.Method != registrationAuthMethodEmail && cfg.Method != registrationAuthMethodMixed) || cfg.EmailVerificationRequired() {
			writeError(w, http.StatusForbidden, "EMAIL_VERIFICATION_REQUIRED", "Email verification is required for this tenant")
			return
		}
		if err := identity.ValidateEmailEnrollmentWithInvitation(auth.WithTenant(r.Context(), tenantID), email, req.InvitationCode); err != nil {
			status, code := registrationEmailEnrollmentValidationError(err)
			writeError(w, status, code, err.Error())
			return
		}
		// StartEnrollment only consumes invitation codes for new users. This
		// endpoint must also validate them for re-enrollment: otherwise anyone
		// knowing an existing email could bypass its email proof and add a device.
		// The second validation inside StartEnrollment is idempotent for the same
		// email, so preserving the normal enrollment flow remains safe.
		if err := invSvc.ValidateAndConsumeForTenant(auth.WithTenant(r.Context(), tenantID), tenantID, req.InvitationCode, email); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INVITATION_CODE", "Invitation code is invalid or already used")
			return
		}
		req.Email = email
		req.TenantID = tenantID
		data, err := json.Marshal(req)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "ENROLL_FAILED", err.Error())
			return
		}
		next := r.Clone(withInvitationAuthorizedEmailEnrollment(r.Context(), tenantID))
		next.Body = io.NopCloser(bytes.NewReader(data))
		next.ContentLength = int64(len(data))
		next.Header = r.Header.Clone()
		next.Header.Set("Content-Type", "application/json")
		EnrollStartHandler(identity, invSvc, securitySvc)(w, next)
	}
}

func registrationEmailDeliveryError(err error) (int, string) {
	if errors.Is(err, mail.ErrDeliveryNotConfigured) {
		return http.StatusServiceUnavailable, "MAIL_NOT_CONFIGURED"
	}
	return http.StatusBadGateway, "MAIL_SEND_FAILED"
}

func registrationEmailEnrollmentValidationError(err error) (int, string) {
	switch {
	case errors.Is(err, auth.ErrEmailBlocked):
		return http.StatusForbidden, "EMAIL_BLOCKED"
	case errors.Is(err, auth.ErrEmailDomainNotAllowed):
		return http.StatusForbidden, "EMAIL_DOMAIN_NOT_ALLOWED"
	case errors.Is(err, auth.ErrTenantNotFound):
		return http.StatusNotFound, "TENANT_NOT_FOUND"
	case errors.Is(err, auth.ErrTenantInactive):
		return http.StatusForbidden, "TENANT_INACTIVE"
	case errors.Is(err, auth.ErrRoutedToAnotherHub):
		return http.StatusConflict, "EMAIL_ROUTED_TO_ANOTHER_HUB"
	case errors.Is(err, auth.ErrInvalidInvitationCode):
		return http.StatusBadRequest, "INVALID_INVITATION_CODE"
	default:
		return http.StatusInternalServerError, "EMAIL_VALIDATION_FAILED"
	}
}

// registrationTenantAlignedToInvitation moves a registration onto the tenant
// that issued the invitation when this hub can honor the code. An unknown
// code leaves the caller's tenant unchanged; validation then reports the code
// instead of the domain allowlist.
func registrationTenantAlignedToInvitation(ctx context.Context, identity *auth.IdentityService, tenantID, email, code string) (string, string, error) {
	if identity == nil || strings.TrimSpace(code) == "" {
		return tenantID, "", nil
	}
	placed, admitted, err := identity.ResolveInvitationPlacement(ctx, tenantID, code, email)
	if err != nil {
		return tenantID, "", err
	}
	placed = strings.TrimSpace(placed)
	if !admitted || placed == "" || placed == tenantID {
		return tenantID, "", nil
	}
	return placed, "invitation", nil
}

func withEmailVerifiedEnrollment(ctx context.Context, tenantID string) context.Context {
	ctx = context.WithValue(ctx, emailVerifiedEnrollmentContextKey{}, true)
	return context.WithValue(ctx, verifiedEnrollmentTenantContextKey{}, strings.TrimSpace(tenantID))
}

func withInvitationAuthorizedEmailEnrollment(ctx context.Context, tenantID string) context.Context {
	ctx = context.WithValue(ctx, emailVerificationSkippedEnrollmentContextKey{}, true)
	return context.WithValue(ctx, verifiedEnrollmentTenantContextKey{}, strings.TrimSpace(tenantID))
}
