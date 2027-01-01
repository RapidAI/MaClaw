package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/httpgzip"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/auth"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/entry"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/ha"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubcluster"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubs"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/mail"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/notification"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skill"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

type EntryResolveRequest struct {
	Email          string `json:"email"`
	PhoneNumber    string `json:"phone_number,omitempty"`
	Domain         string `json:"domain,omitempty"`
	TenantID       string `json:"tenant_id,omitempty"`
	InvitationCode string `json:"invitation_code,omitempty"`
}

// LLMRouteHook is called during router setup to register LLM service routes.
// Set by the application layer after constructing LLM dependencies. It receives
// the SkillMarket handler set so the LLM admin surface can host the Token Bank
// automation endpoints (§6.3): those live under /api/admin/llm/* (and therefore
// want the LLM module's hck_ key scopes) but their implementation sits on
// SkillMarketHandlers, which owns the Token Bank repository.
var llmRouteHook func(mux *http.ServeMux, adminService *auth.AdminService, hubService *hubs.Service, smHandlers *SkillMarketHandlers)
var llmAuthorizationSyncMu sync.RWMutex
var llmAuthorizationSyncChecker *llmservice.AuthorizationChecker

const heartbeatAuthorizationKeyLLMCompute = "llm_compute"

// SetLLMRouteHook sets the hook for registering LLM routes.
func SetLLMRouteHook(hook func(mux *http.ServeMux, adminService *auth.AdminService, hubService *hubs.Service, smHandlers *SkillMarketHandlers)) {
	llmRouteHook = hook
}

// SetLLMAuthorizationSyncChecker sets the checker used to publish LLM
// authorization state through the generic Hub heartbeat authorization payload.
func SetLLMAuthorizationSyncChecker(checker *llmservice.AuthorizationChecker) {
	llmAuthorizationSyncMu.Lock()
	defer llmAuthorizationSyncMu.Unlock()
	llmAuthorizationSyncChecker = checker
}

func currentLLMAuthorizationSyncChecker() *llmservice.AuthorizationChecker {
	llmAuthorizationSyncMu.RLock()
	defer llmAuthorizationSyncMu.RUnlock()
	return llmAuthorizationSyncChecker
}

type AdminRouteQueryRequest struct {
	Query       string `json:"query"`
	QueryType   string `json:"query_type,omitempty"`
	PhoneNumber string `json:"phone_number,omitempty"`
}

type HubHeartbeatRequest struct {
	HubSecret              string         `json:"hub_secret"`
	InvitationCodeRequired *bool          `json:"invitation_code_required,omitempty"`
	BaseURL                string         `json:"base_url,omitempty"`
	Host                   string         `json:"host,omitempty"`
	Port                   int            `json:"port,omitempty"`
	Visibility             string         `json:"visibility,omitempty"`
	EnrollmentMode         string         `json:"enrollment_mode,omitempty"`
	CorporateEmailDomain   string         `json:"corporate_email_domain,omitempty"`
	CorporateEmailDomains  []string       `json:"corporate_email_domains,omitempty"`
	AcceptPublicSignup     *bool          `json:"accept_public_signup,omitempty"`
	Capabilities           map[string]any `json:"capabilities,omitempty"`
	// InventoryDigestOnly marks a steady-state slim heartbeat that omits the
	// heavy inventory lists; HubCenter applies it only when its stored row
	// confirms the reported digest, otherwise it asks the Hub to resend.
	InventoryDigestOnly bool `json:"inventory_digest_only,omitempty"`
}

type HubUserLinkSyncRequest struct {
	HubSecret                    string `json:"hub_secret"`
	TenantID                     string `json:"tenant_id,omitempty"`
	Email                        string `json:"email"`
	PreviousEmail                string `json:"previous_email,omitempty"`
	TenantAdminInventoryRevision string `json:"tenant_admin_inventory_revision,omitempty"`
	IsDefault                    bool   `json:"is_default"`
	ReplaceAll                   bool   `json:"replace_all,omitempty"`
}

type deviceCredentialBackupRequest struct {
	HubSecret         string `json:"hub_secret"`
	DeviceCredentials string `json:"device_credentials"`
}

const (
	// A single GUI can bind five ESP32 devices. When each device uses the
	// allowed eight-frame pet asset, the durable recovery snapshot is about
	// 11 MiB before JSON overhead. A JSON string can require an escape byte for
	// every source byte, so the transport envelope must be larger than the raw
	// 16 MiB snapshot limit enforced by the service layer.
	deviceCredentialBackupSnapshotMaxBytes = 16 << 20
	deviceCredentialBackupBodyLimit        = deviceCredentialBackupSnapshotMaxBytes*2 + 64<<10
)

func hubCredentialSecret(r *http.Request) string {
	if r == nil {
		return ""
	}
	authorization := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authorization) > len("Bearer ") && strings.EqualFold(authorization[:len("Bearer ")], "Bearer ") {
		return strings.TrimSpace(authorization[len("Bearer "):])
	}
	return ""
}

func HubDeviceCredentialBackupHandler(service *hubs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if service == nil {
			writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "Hub device credential backup is unavailable")
			return
		}
		hubID := strings.TrimSpace(r.PathValue("id"))
		if hubID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_HUB_ID", "Hub id is required")
			return
		}
		switch r.Method {
		case http.MethodPut:
			var req deviceCredentialBackupRequest
			if err := decodeLimitedJSON(w, r, &req, deviceCredentialBackupBodyLimit); err != nil {
				writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
				return
			}
			secret := hubCredentialSecret(r)
			// Accept the body field temporarily for compatibility with older Hubs,
			// but new Hubs send the credential only in Authorization.
			if secret == "" {
				secret = req.HubSecret
			}
			if err := service.SaveDeviceCredentialBackup(r.Context(), hubID, secret, req.DeviceCredentials); err != nil {
				if errors.Is(err, hubs.ErrHubUnauthorized) {
					writeError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub is not registered")
					return
				}
				writeError(w, http.StatusBadRequest, "DEVICE_CREDENTIAL_BACKUP_FAILED", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		case http.MethodGet:
			snapshot, found, err := service.LoadDeviceCredentialBackup(r.Context(), hubID, hubCredentialSecret(r))
			if err != nil {
				if errors.Is(err, hubs.ErrHubUnauthorized) {
					writeError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub is not registered")
					return
				}
				writeError(w, http.StatusInternalServerError, "DEVICE_CREDENTIAL_RECOVERY_FAILED", err.Error())
				return
			}
			if !found {
				writeError(w, http.StatusNotFound, "DEVICE_CREDENTIALS_NOT_FOUND", "No device credentials are backed up for this Hub")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"found": true, "device_credentials": snapshot})
		default:
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET or PUT required")
		}
	}
}

func RegisterHubHandler(service *hubs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req hubs.RegisterHubRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		resp, err := service.RegisterHubFromIP(r.Context(), req, clientIPFromRequest(r))
		if err != nil {
			if errors.Is(err, hubs.ErrHubDisabled) {
				writeError(w, http.StatusLocked, "HUB_DISABLED", "Hub has been disabled by Hub Center")
				return
			}
			if errors.Is(err, hubs.ErrEmailBlocked) {
				writeError(w, http.StatusForbidden, "EMAIL_BLOCKED", err.Error())
				return
			}
			if errors.Is(err, hubs.ErrIPBlocked) {
				writeError(w, http.StatusForbidden, "IP_BLOCKED", err.Error())
				return
			}
			if err.Error() == "mail delivery is not configured" {
				writeError(w, http.StatusBadRequest, "MAIL_NOT_CONFIGURED", err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "REGISTER_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

func HubHeartbeatHandler(service *hubs.Service, haSvcs ...*ha.Service) http.HandlerFunc {
	var haSvc *ha.Service
	if len(haSvcs) > 0 {
		haSvc = haSvcs[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		hubID := r.PathValue("id")
		if hubID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_HUB_ID", "Hub id is required")
			return
		}

		var req HubHeartbeatRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}

		var update *hubs.HeartbeatHubUpdate
		if heartbeatHasRegistrationUpdate(req) {
			update = &hubs.HeartbeatHubUpdate{
				BaseURL:               req.BaseURL,
				Host:                  req.Host,
				Port:                  req.Port,
				Visibility:            req.Visibility,
				EnrollmentMode:        req.EnrollmentMode,
				CorporateEmailDomain:  req.CorporateEmailDomain,
				CorporateEmailDomains: req.CorporateEmailDomains,
				AcceptPublicSignup:    req.AcceptPublicSignup,
				Capabilities:          req.Capabilities,
				InventoryDigestOnly:   req.InventoryDigestOnly,
			}
		}
		heartbeatResult, hbErr := service.HeartbeatHubWithSecretResult(r.Context(), hubID, req.HubSecret, req.InvitationCodeRequired, update)
		if hbErr != nil {
			if errors.Is(hbErr, hubs.ErrHubNotReadyOnNode) {
				writeClientAwareError(w, http.StatusConflict, "HUB_NOT_READY_ON_NODE", "Hub metadata is not available on this node yet.", true, true)
				return
			}
			if errors.Is(hbErr, hubs.ErrHubUnauthorized) {
				if haSvc != nil {
					writeClientAwareError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub is not registered on this node.", true, true)
					return
				}
				writeError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub is not registered")
				return
			}
			if errors.Is(hbErr, hubs.ErrHubDisabled) {
				writeError(w, http.StatusLocked, "HUB_DISABLED", "Hub has been disabled by Hub Center")
				return
			}
			if errors.Is(hbErr, hubs.ErrHubPendingConfirmation) {
				writeError(w, http.StatusConflict, "HUB_PENDING_CONFIRMATION", "Hub registration is waiting for email confirmation")
				return
			}
			writeError(w, http.StatusInternalServerError, "HEARTBEAT_FAILED", hbErr.Error())
			return
		}
		var heartbeatHub *store.HubInstance
		if heartbeatResult != nil {
			heartbeatHub = heartbeatResult.Hub
		}
		auths := map[string]*corelib.DigitalEmployeeAuthorization{}
		if heartbeatHub != nil {
			if loaded, authErr := service.HubDigitalEmployeeAuthorizationsForHub(r.Context(), heartbeatHub); authErr == nil && loaded != nil {
				auths = loaded
			}
		} else if loaded, authErr := service.HubDigitalEmployeeAuthorizations(r.Context(), hubID); authErr == nil && loaded != nil {
			auths = loaded
		}
		resp := map[string]any{
			"ok":     true,
			"status": "online",
			hubs.HeartbeatResponseInventoryDigestSupportedKey: true,
		}
		if heartbeatResult != nil && heartbeatResult.InventoryResendRequired {
			resp[hubs.HeartbeatResponseInventoryResendRequiredKey] = true
		}
		if heartbeatHub != nil {
			if va := service.HubVisibilityAuthorityForHub(heartbeatHub); va != nil {
				resp["visibility_lock"] = va
			}
		} else if va, vaErr := service.HubVisibilityAuthority(r.Context(), hubID); vaErr == nil && va != nil {
			resp["visibility_lock"] = va
		}
		authPayloads := map[string]any{}
		if auth := auths[""]; auth != nil {
			resp["digital_employee_authorization"] = auth
		}
		allowExternalProviders := false
		if heartbeatHub != nil {
			allowExternalProviders = heartbeatHub.AllowExternalProviders
		} else {
			allowExternalProviders = service.HubAllowExternalProviders(r.Context(), hubID)
		}
		if len(auths) > 0 {
			tenantAuths := map[string]*corelib.DigitalEmployeeAuthorization{}
			for tenantID, auth := range auths {
				if strings.TrimSpace(tenantID) != "" && auth != nil {
					tenantAuths[tenantID] = auth
				}
			}
			if len(tenantAuths) > 0 {
				resp["digital_employee_authorizations"] = tenantAuths
			}
			authPayloads["digital_employee"] = map[string]any{
				"default": auths[""],
				"tenants": tenantAuths,
			}
		}
		if checker := currentLLMAuthorizationSyncChecker(); checker != nil {
			llmComputeTenants := buildHeartbeatLLMComputeAuthorizationPayload(r.Context(), checker, hubID)
			allowExternalProviders = heartbeatLLMComputeAllowsExternal(llmComputeTenants)
			llmComputePayload := map[string]any{
				"tenants": llmComputeTenants,
			}
			if policies := llmservice.CurrentProviderBillingCatalog(r.Context()); len(policies) > 0 {
				llmComputePayload["provider_billing"] = policies
			}
			authPayloads[heartbeatAuthorizationKeyLLMCompute] = llmComputePayload
		}
		// Backward-compatible top-level field for older Hub/UI code. Newer
		// clients also read authorizations.llm_compute per tenant.
		resp["allow_external_providers"] = allowExternalProviders
		if len(authPayloads) > 0 {
			resp["authorizations"] = authPayloads
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

func heartbeatLLMComputeAllowsExternal(tenants map[string]*llmservice.TenantAuthorizationStatus) bool {
	for _, status := range tenants {
		if status != nil && status.AllowExternalProviders {
			return true
		}
	}
	return false
}

func buildHeartbeatLLMComputeAuthorizationPayload(ctx context.Context, checker *llmservice.AuthorizationChecker, hubID string) map[string]*llmservice.TenantAuthorizationStatus {
	if checker == nil || strings.TrimSpace(hubID) == "" {
		return map[string]*llmservice.TenantAuthorizationStatus{}
	}
	all, err := checker.ListByHub(ctx, hubID)
	if err != nil {
		return map[string]*llmservice.TenantAuthorizationStatus{}
	}
	tenantIDs := map[string]struct{}{}
	for _, auth := range all {
		if auth == nil {
			continue
		}
		for _, tenantID := range heartbeatLLMComputeTenantKeys(auth.TenantID) {
			tenantIDs[tenantID] = struct{}{}
		}
		if auth.TenantID == "" || auth.TenantID == "default" || auth.TenantID == "tenant_default" {
			tenantIDs["tenant_default"] = struct{}{}
		}
	}
	if len(tenantIDs) == 0 {
		return map[string]*llmservice.TenantAuthorizationStatus{}
	}
	out := map[string]*llmservice.TenantAuthorizationStatus{}
	for tenantID := range tenantIDs {
		responseTenantID := adminExternalTenantID(tenantID)
		status, err := llmservice.BuildTenantAuthorizationStatus(ctx, checker, hubID, responseTenantID)
		if err != nil || status == nil {
			continue
		}
		if !status.AllowExternalProviders && len(status.Authorizations) == 0 {
			continue
		}
		out[responseTenantID] = status
	}
	return out
}

func heartbeatLLMComputeTenantKeys(tenantID string) []string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" || tenantID == "default" || tenantID == "tenant_default" {
		return []string{"tenant_default"}
	}
	out := []string{tenantID}
	if strings.HasPrefix(tenantID, "tenant_") {
		out = append(out, strings.TrimPrefix(tenantID, "tenant_"))
	} else {
		out = append(out, "tenant_"+tenantID)
	}
	return out
}

func heartbeatHasRegistrationUpdate(req HubHeartbeatRequest) bool {
	return strings.TrimSpace(req.BaseURL) != "" ||
		strings.TrimSpace(req.Host) != "" ||
		req.Port != 0 ||
		strings.TrimSpace(req.Visibility) != "" ||
		strings.TrimSpace(req.EnrollmentMode) != "" ||
		strings.TrimSpace(req.CorporateEmailDomain) != "" ||
		len(req.CorporateEmailDomains) > 0 ||
		req.AcceptPublicSignup != nil ||
		req.Capabilities != nil
}

func HubUserLinkSyncHandler(service *hubs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hubID := r.PathValue("id")
		if hubID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_HUB_ID", "Hub id is required")
			return
		}
		var req HubUserLinkSyncRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		if err := service.SyncHubUserLink(r.Context(), hubID, req.HubSecret, req.Email, req.IsDefault, req.ReplaceAll, req.TenantID); err != nil {
			if errors.Is(err, hubs.ErrHubUnauthorized) {
				writeError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub is not registered")
				return
			}
			if errors.Is(err, hubs.ErrHubPendingConfirmation) {
				writeError(w, http.StatusConflict, "HUB_PENDING_CONFIRMATION", "Hub registration is waiting for email confirmation")
				return
			}
			if errors.Is(err, hubs.ErrHubDisabled) {
				writeError(w, http.StatusLocked, "HUB_DISABLED", "Hub has been disabled by Hub Center")
				return
			}
			writeError(w, http.StatusInternalServerError, "HUB_USER_LINK_SYNC_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func HubTenantAdminLinkSyncHandler(service *hubs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hubID := r.PathValue("id")
		if hubID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_HUB_ID", "Hub id is required")
			return
		}
		var req HubUserLinkSyncRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		if err := service.SyncHubTenantAdminLink(r.Context(), hubID, req.HubSecret, req.Email, req.TenantID, req.PreviousEmail, req.TenantAdminInventoryRevision); err != nil {
			if errors.Is(err, hubs.ErrHubUnauthorized) {
				writeError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub is not registered")
				return
			}
			if errors.Is(err, hubs.ErrHubPendingConfirmation) {
				writeError(w, http.StatusConflict, "HUB_PENDING_CONFIRMATION", "Hub registration is waiting for email confirmation")
				return
			}
			if errors.Is(err, hubs.ErrHubDisabled) {
				writeError(w, http.StatusLocked, "HUB_DISABLED", "Hub has been disabled by Hub Center")
				return
			}
			writeError(w, http.StatusInternalServerError, "HUB_TENANT_ADMIN_LINK_SYNC_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func HubUserLinkDeleteHandler(service *hubs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hubID := r.PathValue("id")
		if hubID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_HUB_ID", "Hub id is required")
			return
		}
		var req HubUserLinkSyncRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		if err := service.DeleteHubUserLink(r.Context(), hubID, req.HubSecret, req.Email, req.TenantID); err != nil {
			if errors.Is(err, hubs.ErrHubUnauthorized) {
				writeError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub is not registered")
				return
			}
			if errors.Is(err, hubs.ErrHubPendingConfirmation) {
				writeError(w, http.StatusConflict, "HUB_PENDING_CONFIRMATION", "Hub registration is waiting for email confirmation")
				return
			}
			if errors.Is(err, hubs.ErrHubDisabled) {
				writeError(w, http.StatusForbidden, "HUB_DISABLED", "Hub is disabled")
				return
			}
			writeError(w, http.StatusBadRequest, "HUB_USER_LINK_DELETE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

type HubInvitationCodeSyncRequest struct {
	HubSecret   string   `json:"hub_secret"`
	Codes       []string `json:"codes"`
	TenantID    string   `json:"tenant_id"`
	UsedByEmail string   `json:"used_by_email,omitempty"`
	// Replicate is omitted by older hubs and then defaults to publishing the
	// route. Current hubs set it on the first successful node only.
	Replicate *bool `json:"replicate,omitempty"`
}

func invitationSyncReplicates(flag *bool) bool {
	return flag == nil || *flag
}

func HubInvitationCodeSyncHandler(service *hubs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hubID := r.PathValue("id")
		if hubID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_HUB_ID", "Hub id is required")
			return
		}
		var req HubInvitationCodeSyncRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		if err := service.SyncInvitationCodes(r.Context(), hubID, req.HubSecret, req.Codes, req.TenantID, invitationSyncReplicates(req.Replicate)); err != nil {
			if errors.Is(err, hubs.ErrHubUnauthorized) {
				writeError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub is not registered")
				return
			}
			writeError(w, http.StatusInternalServerError, "INVITATION_CODE_SYNC_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "synced": len(req.Codes)})
	}
}

func HubInvitationCodeDeleteHandler(service *hubs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hubID := r.PathValue("id")
		if hubID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_HUB_ID", "Hub id is required")
			return
		}
		var req HubInvitationCodeSyncRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		if err := service.DeleteInvitationCodes(r.Context(), hubID, req.HubSecret, req.Codes, invitationSyncReplicates(req.Replicate), req.UsedByEmail); err != nil {
			if errors.Is(err, hubs.ErrHubUnauthorized) {
				writeError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub is not registered")
				return
			}
			writeError(w, http.StatusInternalServerError, "INVITATION_CODE_DELETE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func ConfirmHubRegistrationHandler(service *hubs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := r.URL.Query().Get("token")
		if err := service.ConfirmRegistration(r.Context(), token); err != nil {
			status := http.StatusBadRequest
			message := "Hub registration confirmation is invalid or expired."
			if !errors.Is(err, hubs.ErrInvalidConfirmationToken) {
				status = http.StatusInternalServerError
				message = fmt.Sprintf("Hub registration confirmation failed: %v", err)
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("<!doctype html><html><head><meta charset=\"utf-8\"><title>Hub Registration</title></head><body style=\"font-family:Segoe UI,sans-serif;padding:32px;background:#f5f9ff;color:#18314f\"><div style=\"max-width:640px;margin:0 auto;background:#fff;border:1px solid rgba(24,49,79,.08);border-radius:18px;padding:28px;box-shadow:0 12px 30px rgba(24,49,79,.08)\"><h1 style=\"margin:0 0 12px\">Hub registration confirmation failed</h1><p style=\"line-height:1.7\">" + message + "</p></div></body></html>"))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html><head><meta charset=\"utf-8\"><title>Hub Registration Confirmed</title></head><body style=\"font-family:Segoe UI,sans-serif;padding:32px;background:#f5f9ff;color:#18314f\"><div style=\"max-width:640px;margin:0 auto;background:#fff;border:1px solid rgba(24,49,79,.08);border-radius:18px;padding:28px;box-shadow:0 12px 30px rgba(24,49,79,.08)\"><h1 style=\"margin:0 0 12px\">Hub registration confirmed</h1><p style=\"line-height:1.7\">The Hub is now activated in Hub Center. You can return to the admin console and refresh the status.</p></div></body></html>"))
	}
}

// HubOriginTrustedHandler tells a registered hub whether an origin base URL
// belongs to another live hub. The caller authenticates with its own secret.
func HubOriginTrustedHandler(service *hubs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if service == nil {
			writeError(w, http.StatusUnauthorized, "HUB_UNAUTHORIZED", "Hub is not authorized")
			return
		}
		var req struct {
			HubID     string `json:"hub_id"`
			HubSecret string `json:"hub_secret"`
			Origin    string `json:"origin"`
		}
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		if err := service.VerifyHubSecret(r.Context(), strings.TrimSpace(req.HubID), req.HubSecret); err != nil {
			writeError(w, http.StatusUnauthorized, "HUB_UNAUTHORIZED", "Hub is not authorized")
			return
		}
		trusted, err := service.OriginIsRegisteredHub(r.Context(), req.Origin)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "ORIGIN_TRUST_FAILED", "Could not check the origin hub")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"trusted": trusted})
	}
}

func EntryResolveHandler(service *entry.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req EntryResolveRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		if strings.TrimSpace(req.PhoneNumber) != "" && strings.TrimSpace(req.Email) == "" && normalizeEntryResolvePhoneIdentity(req.PhoneNumber) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_PHONE_NUMBER", "Invalid phone number")
			return
		}
		identity := entryResolveIdentity(req)
		resp, err := service.ResolveByEmailFromIP(r.Context(), identity, clientIPFromRequest(r), req.InvitationCode)
		if err != nil {
			if errors.Is(err, entry.ErrIPBlocked) {
				writeError(w, http.StatusForbidden, "IP_BLOCKED", err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "ENTRY_RESOLVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

func entryResolveIdentity(req EntryResolveRequest) string {
	if phone := normalizeEntryResolvePhoneIdentity(req.PhoneNumber); phone != "" {
		return phone
	}
	if phone := normalizeEntryResolvePhoneIdentity(req.Email); phone != "" {
		return phone
	}
	return strings.TrimSpace(req.Email)
}

func normalizeEntryResolvePhoneIdentity(phoneNumber string) string {
	phoneNumber = strings.TrimSpace(phoneNumber)
	phoneNumber = strings.TrimPrefix(strings.ToLower(phoneNumber), "phone:")
	if phoneNumber == "" || strings.Contains(phoneNumber, "@") {
		return ""
	}
	var b strings.Builder
	for _, r := range phoneNumber {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' || r == '-' || r == '.' || r == '(' || r == ')' || r == ' ' || r == '\t':
			continue
		default:
			return ""
		}
	}
	if b.Len() < 6 {
		return ""
	}
	return "phone:" + b.String()
}

func EntryResolveDomainHandler(service *entry.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req EntryResolveRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		domain := strings.TrimSpace(req.Domain)
		if domain == "" && strings.Contains(req.Email, "@") {
			_, domain, _ = strings.Cut(strings.TrimSpace(req.Email), "@")
		}
		resp, err := service.ResolveByDomain(r.Context(), domain)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "ENTRY_DOMAIN_RESOLVE_FAILED", err.Error())
			return
		}
		filterResolveResultByTenant(resp, req.TenantID)
		writeJSON(w, http.StatusOK, resp)
	}
}

func filterResolveResultByTenant(resp *entry.ResolveResult, tenantID string) {
	if resp == nil || len(resp.Hubs) == 0 {
		return
	}
	tenantID = normalizeHubSyncTenantID(tenantID)
	exact := make([]entry.HubAccessView, 0, len(resp.Hubs))
	global := make([]entry.HubAccessView, 0, len(resp.Hubs))
	for _, item := range resp.Hubs {
		itemTenantID := normalizeHubSyncTenantID(item.TenantID)
		if itemTenantID != "" && itemTenantID == tenantID {
			exact = append(exact, item)
			continue
		}
		if itemTenantID == "" {
			global = append(global, item)
		}
	}
	filtered := global
	if len(exact) > 0 {
		filtered = exact
	}
	if len(filtered) == 0 {
		resp.Mode = "none"
		resp.DefaultHubID = ""
		resp.Hubs = nil
		resp.Message = "No domain route found"
		return
	}
	resp.Hubs = filtered
	resp.DefaultHubID = filtered[0].HubID
	resp.Message = ""
	if len(filtered) == 1 {
		resp.Mode = "single"
	} else {
		resp.Mode = "multiple"
	}
}

func normalizeHubSyncTenantID(tenantID string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "tenant_default" {
		return ""
	}
	return tenantID
}

func AdminRouteQueryHandler(service *entry.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req AdminRouteQueryRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		query := normalizeAdminRouteQuery(req.Query)
		queryType := strings.TrimSpace(strings.ToLower(req.QueryType))
		if strings.TrimSpace(req.PhoneNumber) != "" {
			queryType = "phone"
			query = strings.TrimSpace(req.PhoneNumber)
		}
		var (
			resp *entry.ResolveResult
			err  error
		)
		switch queryType {
		case "domain":
			resp, err = service.ResolveAdminByDomain(r.Context(), query)
		case "phone":
			phone := normalizeEntryResolvePhoneIdentity(query)
			if phone == "" {
				writeError(w, http.StatusBadRequest, "INVALID_PHONE_NUMBER", "Invalid phone number")
				return
			}
			query = phone
			resp, err = service.ResolveAdminByEmail(r.Context(), query)
		default:
			query = normalizeAdminRouteIdentity(query)
			resp, err = service.ResolveAdminByEmail(r.Context(), query)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "ADMIN_ROUTE_QUERY_FAILED", err.Error())
			return
		}
		externalizeAdminResolveResult(resp)
		writeJSON(w, http.StatusOK, resp)
	}
}

func normalizeAdminRouteQuery(query string) string {
	return strings.TrimSpace(strings.ToLower(query))
}

func normalizeAdminRouteIdentity(query string) string {
	return normalizeAdminRoutePhoneQuery(normalizeAdminRouteQuery(query))
}

func normalizeAdminRoutePhoneQuery(query string) string {
	if !isAdminRoutePhoneQueryCandidate(query) {
		return query
	}
	if phone := normalizeEntryResolvePhoneIdentity(query); phone != "" {
		return phone
	}
	return query
}

func isAdminRoutePhoneQueryCandidate(query string) bool {
	query = strings.TrimSpace(strings.ToLower(query))
	if strings.HasPrefix(query, "phone:") {
		return true
	}
	if strings.ContainsAny(query, "@.") {
		return false
	}
	hasDigit := false
	for _, r := range query {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r == '+' || r == '-' || r == ' ' || r == '\t' || r == '(' || r == ')':
		default:
			return false
		}
	}
	return hasDigit
}

func AdminInvitationCodeQueryHandler(service *entry.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Code string `json:"code"`
		}
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		code := strings.TrimSpace(strings.ToUpper(req.Code))
		if code == "" {
			writeError(w, http.StatusBadRequest, "INVALID_INPUT", "Invitation code is required")
			return
		}
		result, err := service.LookupInvitationCodeRoute(r.Context(), code)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "INVITATION_CODE_QUERY_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

func sameURLOrigin(a, b string) bool {
	left, err := url.Parse(strings.TrimSpace(a))
	if err != nil || left.Scheme == "" || left.Host == "" {
		return false
	}
	right, err := url.Parse(strings.TrimSpace(b))
	if err != nil || right.Scheme == "" || right.Host == "" {
		return false
	}
	return strings.EqualFold(left.Scheme, right.Scheme) &&
		strings.EqualFold(left.Hostname(), right.Hostname()) &&
		effectiveURLPort(left) == effectiveURLPort(right)
}

func isHTTPSURLOrigin(raw string) bool {
	uri, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && strings.EqualFold(uri.Scheme, "https") && uri.Host != ""
}

func effectiveURLPort(uri *url.URL) string {
	if port := uri.Port(); port != "" {
		return port
	}
	switch strings.ToLower(uri.Scheme) {
	case "http", "ws":
		return "80"
	case "https", "wss":
		return "443"
	default:
		return ""
	}
}

func externalizeAdminResolveResult(resp *entry.ResolveResult) {
	if resp == nil {
		return
	}
	for i := range resp.Hubs {
		resp.Hubs[i].TenantID = adminExternalTenantID(resp.Hubs[i].TenantID)
	}
}

func NewRouter(adminService *auth.AdminService, hubService *hubs.Service, entryService *entry.Service, mailer *mail.Service, skillStore *skill.SkillStore, failureLogs store.FailureEventLogRepository, gossipRepo store.GossipRepository, gossipCache *GossipCache, smHandlers *SkillMarketHandlers, systemSettings store.SystemSettingsRepository, newsRepo store.NewsRepository, haConfigSvc *ha.ConfigService, optionalSvcs ...any) http.Handler {
	var haSvc *ha.Service
	var userUsageRepo store.HubUserUsageRepository
	var notifService *notification.Service
	var llmSvc *llmservice.Service
	var hubClusterStore *hubcluster.Store
	var hubClusterWitness *hubcluster.WitnessService
	for _, svc := range optionalSvcs {
		switch v := svc.(type) {
		case *ha.Service:
			if haSvc == nil {
				haSvc = v
			}
		case store.HubUserUsageRepository:
			userUsageRepo = v
		case *notification.Service:
			notifService = v
		case *llmservice.Service:
			if llmSvc == nil {
				llmSvc = v
			}
		case *hubcluster.Store:
			hubClusterStore = v
		case *hubcluster.WitnessService:
			hubClusterWitness = v
		}
	}
	if notifService != nil && llmSvc != nil {
		notifService.SetTranslator(newServiceGroupTranslator(systemSettings, llmSvc))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", HealthHandler("MaClaw-hubcenter"))
	mux.HandleFunc("GET /api/admin/status", AdminStatusHandler(adminService))
	// Brute-force protection for the unauthenticated admin bootstrap/login pair.
	adminAuthRL := newGossipRateLimiter(20, time.Minute) // 20 attempts per minute per IP
	mux.HandleFunc("POST /api/admin/setup", gossipRateLimitMiddleware(adminAuthRL, SetupAdminHandler(adminService)))
	mux.HandleFunc("POST /api/admin/login", gossipRateLimitMiddleware(adminAuthRL, AdminLoginHandler(adminService)))
	mux.HandleFunc("POST /api/admin/password", RequireAdmin(adminService, AdminChangePasswordHandler(adminService)))
	mux.HandleFunc("POST /api/admin/profile", RequireAdmin(adminService, AdminUpdateProfileHandler(adminService)))
	mux.HandleFunc("GET /api/admin/failure-logs", RequireAdmin(adminService, ListFailureLogsHandler(failureLogs)))
	mux.HandleFunc("GET /api/admin/routing/diagnostics", RequireAdmin(adminService, AdminRoutingDiagnosticsHandler(entryService)))
	mux.HandleFunc("POST /api/admin/routing/query", RequireAdmin(adminService, AdminRouteQueryHandler(entryService)))
	mux.HandleFunc("POST /api/admin/routing/invitation-code-query", RequireAdmin(adminService, AdminInvitationCodeQueryHandler(entryService)))
	mux.HandleFunc("POST /api/admin/routing/delete-email-route", RequireAdmin(adminService, AdminDeleteEmailRouteHandler(hubService)))
	mux.HandleFunc("POST /api/admin/routing/restore-email-route", RequireAdmin(adminService, AdminRestoreEmailRouteHandler(hubService)))
	mux.HandleFunc("POST /api/admin/routing/verify-email-route", RequireAdmin(adminService, AdminVerifyEmailRouteHandler(hubService)))
	mux.HandleFunc("POST /api/admin/routing/reconcile-stale-routes", RequireAdmin(adminService, AdminReconcileStaleRoutesHandler(hubService)))
	mux.HandleFunc("GET /api/admin/server/config", RequireAdmin(adminService, GetAdminServerConfigHandler(hubService)))
	mux.HandleFunc("POST /api/admin/server/config", RequireAdmin(adminService, UpdateAdminServerConfigHandler(hubService)))
	mux.HandleFunc("GET /api/admin/ha/status", RequireAdmin(adminService, AdminHAStatusHandler(haSvc)))
	mux.HandleFunc("GET /api/admin/ha/config", RequireAdmin(adminService, GetHAConfigHandler(haConfigSvc, haSvc)))
	mux.HandleFunc("POST /api/admin/ha/config", RequireAdmin(adminService, UpdateHAConfigHandler(haConfigSvc, haSvc)))
	mux.HandleFunc("POST /api/admin/ha/skillhub/broadcast", RequireAdmin(adminService, AdminHABroadcastSkillHubHandler(haSvc)))
	mux.HandleFunc("POST /api/admin/ha/skillmarket/broadcast", RequireAdmin(adminService, AdminHABroadcastSkillMarketHandler(haSvc)))
	mux.HandleFunc("POST /api/admin/ha/latex-templates/broadcast", RequireAdmin(adminService, AdminHABroadcastLatexTemplateHandler(haSvc)))
	mux.HandleFunc("GET /api/admin/ha/public-key", RequireAdmin(adminService, HAKeyMaterialHandler(haConfigSvc, haSvc)))
	mux.HandleFunc("GET /api/admin/ha/public-keys", RequireAdmin(adminService, HACollectedPublicKeysHandler(haConfigSvc, haSvc, haSvc)))
	mux.HandleFunc("GET /api/admin/mail/config", RequireAdmin(adminService, GetMailConfigHandler(mailer)))
	mux.HandleFunc("POST /api/admin/mail/config", RequireAdmin(adminService, UpdateMailConfigHandler(mailer)))
	mux.HandleFunc("GET /api/admin/hubs", RequireAdmin(adminService, ListHubsHandler(hubService)))
	mux.HandleFunc("GET /api/admin/routing/enterprise-mail-domains", RequireAdmin(adminService, ListEnterpriseMailDomainsHandler(hubService)))
	mux.HandleFunc("GET /api/admin/hubs/runtime", RequireAdmin(adminService, ListHubRuntimeStatusesHandler(hubService)))
	mux.HandleFunc("GET /api/admin/users/dashboard", RequireAdmin(adminService, ListUserDashboardHandler(hubService)))
	mux.HandleFunc("GET /api/admin/user-rankings", RequireAdmin(adminService, CenterUserRankingsHandler(userUsageRepo)))
	mux.HandleFunc("POST /api/admin/hubs/name", RequireAdmin(adminService, UpdateHubNameHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/{id}/name", RequireAdmin(adminService, UpdateHubNameHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/visibility", RequireAdmin(adminService, UpdateHubVisibilityHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/{id}/visibility", RequireAdmin(adminService, UpdateHubVisibilityHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/registration-policy", RequireAdmin(adminService, UpdateHubRegistrationPolicyHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/{id}/registration-policy", RequireAdmin(adminService, UpdateHubRegistrationPolicyHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/digital-employee-authorization", RequireAdmin(adminService, UpdateDigitalEmployeeAuthorizationHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/{id}/digital-employee-authorization", RequireAdmin(adminService, UpdateDigitalEmployeeAuthorizationHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/disable", RequireAdmin(adminService, DisableHubHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/{id}/disable", RequireAdmin(adminService, DisableHubHandler(hubService)))
	if hubClusterStore != nil {
		mux.HandleFunc("GET /api/admin/hubs/{id}/cluster/endpoints", RequireAdmin(adminService, HubClusterEndpointsHandler(hubClusterStore)))
		mux.HandleFunc("POST /api/admin/hubs/{id}/cluster/nodes/{nodeId}/drain", RequireAdmin(adminService, AdminHubClusterNodeDrainHandler(hubClusterStore)))
	}
	mux.HandleFunc("POST /api/admin/hubs/enable", RequireAdmin(adminService, EnableHubHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/{id}/enable", RequireAdmin(adminService, EnableHubHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/confirm", RequireAdmin(adminService, ConfirmHubHandler(hubService)))
	mux.HandleFunc("POST /api/admin/hubs/{id}/confirm", RequireAdmin(adminService, ConfirmHubHandler(hubService)))
	mux.HandleFunc("DELETE /api/admin/hubs", RequireAdmin(adminService, DeleteHubHandler(hubService)))
	mux.HandleFunc("DELETE /api/admin/hubs/{id}", RequireAdmin(adminService, DeleteHubHandler(hubService)))
	mux.HandleFunc("POST /api/admin/users/refresh-inventory", RequireAdmin(adminService, RefreshHubUserInventoryHandler(hubService)))
	mux.HandleFunc("POST /api/admin/users/migrate", RequireAdmin(adminService, MigrateHubUserHandler(hubService)))
	mux.HandleFunc("GET /api/admin/blocked-emails", RequireAdmin(adminService, ListBlockedEmailsHandler(hubService)))
	mux.HandleFunc("POST /api/admin/blocked-emails", RequireAdmin(adminService, AddBlockedEmailHandler(hubService)))
	mux.HandleFunc("DELETE /api/admin/blocked-emails/{email}", RequireAdmin(adminService, RemoveBlockedEmailHandler(hubService)))
	mux.HandleFunc("GET /api/admin/blocked-ips", RequireAdmin(adminService, ListBlockedIPsHandler(hubService)))
	mux.HandleFunc("POST /api/admin/blocked-ips", RequireAdmin(adminService, AddBlockedIPHandler(hubService)))
	mux.HandleFunc("DELETE /api/admin/blocked-ips/{ip}", RequireAdmin(adminService, RemoveBlockedIPHandler(hubService)))
	mux.HandleFunc("POST /api/admin/mail/test", RequireAdmin(adminService, AdminSendTestMailHandler(mailer)))
	mux.HandleFunc("POST /api/hubs/register", RegisterHubHandler(hubService))
	mux.HandleFunc("GET /api/v1/branding", PublicBrandingHandler(hubService))
	mux.HandleFunc("POST /api/hubs/origin-trusted", HubOriginTrustedHandler(hubService))
	mux.HandleFunc("GET /api/hubs/{id}/device-credentials", HubDeviceCredentialBackupHandler(hubService))
	mux.HandleFunc("PUT /api/hubs/{id}/device-credentials", HubDeviceCredentialBackupHandler(hubService))
	mux.HandleFunc("POST /api/hubs/{id}/heartbeat", HubHeartbeatHandler(hubService, haSvc))
	if hubClusterStore != nil {
		mux.HandleFunc("POST /api/hubs/{id}/node-heartbeat", HubNodeHeartbeatHandler(hubService, hubClusterStore))
		mux.HandleFunc("GET /api/hubs/{id}/cluster/endpoints", HubClusterEndpointsHandler(hubClusterStore))
	}
	if hubClusterWitness != nil {
		mux.HandleFunc("POST /api/hubs/{id}/cluster/witness/vote", HubClusterWitnessVoteHandler(hubService, hubClusterWitness))
	}
	mux.HandleFunc("POST /api/hubs/{id}/inventory", HubInventoryHandler(hubService))
	mux.HandleFunc("POST /api/hubs/{id}/user-links/sync", HubUserLinkSyncHandler(hubService))
	mux.HandleFunc("POST /api/hubs/{id}/tenant-admin-links/sync", HubTenantAdminLinkSyncHandler(hubService))
	mux.HandleFunc("POST /api/hubs/{id}/user-usage/sync", HubUserUsageSyncHandler(hubService, userUsageRepo))
	mux.HandleFunc("DELETE /api/hubs/{id}/user-links/sync", HubUserLinkDeleteHandler(hubService))
	mux.HandleFunc("POST /api/hubs/{id}/invitation-codes/sync", HubInvitationCodeSyncHandler(hubService))
	mux.HandleFunc("DELETE /api/hubs/{id}/invitation-codes/sync", HubInvitationCodeDeleteHandler(hubService))
	if smHandlers != nil {
		var hubAuth hubSecretVerifier
		if hubService != nil {
			hubAuth = hubService
		}
		mux.HandleFunc("POST /api/hubs/{id}/token-bank/withdraw", smHandlers.TokenBankHubWithdraw(hubAuth))
		mux.HandleFunc("POST /api/hubs/{id}/token-bank/grants", smHandlers.TokenBankHubBindGrant(hubAuth))
		mux.HandleFunc("POST /api/hubs/{id}/token-bank/reconcile", smHandlers.TokenBankHubReconcile(hubAuth))
	}
	mux.HandleFunc("GET /hub-registration/confirm", ConfirmHubRegistrationHandler(hubService))
	mux.HandleFunc("POST /api/entry/resolve", EntryResolveHandler(entryService))
	mux.HandleFunc("POST /api/entry/resolve-domain", EntryResolveDomainHandler(entryService))
	mux.HandleFunc("POST /api/third-party/sessions", ThirdPartyRelaySessionHandler())
	mux.HandleFunc("POST /api/third-party/sessions/deliver", ThirdPartyRelayDeliverHandler())
	mux.HandleFunc("POST /api/third-party/sessions/token", ThirdPartyRelayTokenHandler())
	mux.HandleFunc("GET /api/client/quality", ClientQualityHandler(haSvc))
	mux.HandleFunc("GET /api/client/endpoints", ClientEndpointsHandler(haSvc))
	mux.HandleFunc("GET /api/client/hubcenters", ClientHubCentersHandler(haConfigSvc))
	if haSvc != nil {
		mux.HandleFunc("GET /api/internal/ha/ops", HAOpsPullHandler(haSvc))
		mux.HandleFunc("POST /api/internal/ha/ops/fetch", HAOpsFetchHandler(haSvc))
		mux.HandleFunc("GET /api/internal/ha/snapshot", HASnapshotPullHandler(haSvc))
		mux.HandleFunc("POST /api/internal/ha/ops/apply", HAOpsApplyHandler(haSvc))
		mux.HandleFunc("GET /api/internal/ha/public-key", HAInternalKeyMaterialHandler(haConfigSvc, haSvc, haSvc))
	}
	// Skill Catalog API
	var searchRemover skillSearchRemover
	var skillAuthSvc *skillmarket.AuthService
	var problemReports *ProblemReportHandlers
	if smHandlers != nil {
		problemReports = NewProblemReportHandlers(smHandlers.store, smHandlers.authSvc, smHandlers.dataDir)
		problemReports.SetOriginURLProvider(hubService.PublicBaseURL)
		if haSvc != nil {
			problemReports.SetHASigner(haSvc.SignPeerRequest)
			problemReports.SetHAClusterSecretProvider(haSvc.ClusterSecret)
			problemReports.SetHAInternalURLResolver(haSvc.InternalURLForPublicOrigin)
			problemReports.SetHAOriginOwnershipResolver(haSvc.OwnsPublicOrigin)
			problemReports.SetHAPublicOriginProvider(haSvc.PublicURL)
		}
		searchRemover = smHandlers.SearchService()
		skillAuthSvc = smHandlers.authSvc
	}
	var marketStore *skillmarket.Store
	if smHandlers != nil {
		marketStore = smHandlers.store
	}
	skillHandlers := NewSkillHandlers(skillStore, searchRemover, skillAuthSvc, marketStore)
	mux.HandleFunc("GET /api/v1/skills/search", skillHandlers.SearchSkills)
	mux.HandleFunc("GET /api/v1/skills/{id}", skillHandlers.GetSkill)
	mux.HandleFunc("GET /api/v1/skills/{id}/download", skillHandlers.DownloadSkill)
	mux.HandleFunc("GET /api/v1/skills/by-skill-id/{skill_id}/download", skillHandlers.DownloadBySkillID)
	mux.HandleFunc("GET /api/v1/skill-suites", skillHandlers.ListSuites)
	mux.HandleFunc("GET /api/v1/skillmarket/suites/search", skillHandlers.SearchSuites)
	mux.HandleFunc("GET /api/v1/skill-suites/{id}", skillHandlers.GetSuite)
	mux.HandleFunc("GET /api/v1/skill-suites/{id}/download", skillHandlers.DownloadSuite)
	mux.HandleFunc("GET /api/v1/skillmarket/suites/{id}/download", skillHandlers.DownloadSuite)
	mux.HandleFunc("GET /api/v1/skill-suites/{id}/versions", skillHandlers.ListSuiteVersions)
	mux.HandleFunc("GET /api/v1/skillmarket/suites/{id}/versions", skillHandlers.ListSuiteVersions)
	mux.HandleFunc("POST /api/v1/skill-suites/{id}/versions", RequireAdmin(adminService, skillHandlers.PublishSuiteVersion))
	mux.HandleFunc("POST /api/v1/skill-suites/{id}/rollback", RequireAdmin(adminService, skillHandlers.RollbackSuite))
	mux.HandleFunc("POST /api/v1/skillmarket/suites/{id}/versions", RequireAdmin(adminService, skillHandlers.PublishSuiteVersion))
	mux.HandleFunc("POST /api/v1/skillmarket/suites/{id}/rollback", RequireAdmin(adminService, skillHandlers.RollbackSuite))
	mux.HandleFunc("POST /api/v1/admin/skill-suites/{id}/visibility", RequireAdmin(adminService, skillHandlers.SetSuiteVisibility))
	if smHandlers != nil {
		mux.HandleFunc("GET /api/v1/skillmarket/suites/{id}/purchases", smHandlers.ListSuitePurchases)
		mux.HandleFunc("GET /api/v1/skillmarket/suites/{id}/purchase", smHandlers.ListSuitePurchases)
		mux.HandleFunc("GET /api/v1/skillmarket/suite-purchases/{purchase_id}", smHandlers.GetSuitePurchase)
		mux.HandleFunc("GET /api/v1/admin/skillmarket/suite-purchases/{purchase_id}", RequireAdmin(adminService, smHandlers.GetSuitePurchase))
		mux.HandleFunc("GET /api/v1/admin/skillmarket/suites/{id}/audit", RequireAdmin(adminService, smHandlers.ListSuiteAuditEvents))
		mux.HandleFunc("GET /api/v1/admin/skillmarket/suites/{id}/purchases", RequireAdmin(adminService, smHandlers.ListSuitePurchases))
		mux.HandleFunc("POST /api/v1/admin/skillmarket/suites/{id}/refund", RequireAdmin(adminService, smHandlers.RefundSuite))
	}
	mux.HandleFunc("GET /api/v1/skills/popular", skillHandlers.PopularSkills)
	mux.HandleFunc("POST /api/v1/skills", skillHandlers.PublishSkill)
	mux.HandleFunc("POST /api/v1/skills/{id}/rate", skillHandlers.RateSkill)
	// SkillHub admin management
	mux.HandleFunc("GET /api/admin/skillhub/list", RequireAdmin(adminService, skillHandlers.AdminListSkills))
	mux.HandleFunc("GET /api/admin/skillhub/{id}", RequireAdmin(adminService, skillHandlers.AdminGetSkill))
	mux.HandleFunc("GET /api/admin/capability-market/external-search", RequireAdmin(adminService, AdminCapabilityMarketExternalSearchHandler()))
	mux.HandleFunc("POST /api/admin/skillhub/visibility", RequireAdmin(adminService, skillHandlers.AdminSetVisibility))
	mux.HandleFunc("POST /api/admin/skillhub/trust-level", RequireAdmin(adminService, skillHandlers.AdminSetTrustLevel))
	mux.HandleFunc("DELETE /api/admin/skillhub/{id}", RequireAdmin(adminService, skillHandlers.AdminDeleteSkill))
	mux.HandleFunc("POST /api/admin/skillhub/import-url", RequireAdmin(adminService, skillHandlers.AdminImportFromURL))
	// Gossip - anonymous gossip board
	gossipWriteRL := newGossipRateLimiter(10, 10*time.Minute) // 10 writes per 10 min per key
	mux.HandleFunc("POST /api/gossip/publish", gossipRateLimitMiddleware(gossipWriteRL, GossipPublishHandler(gossipRepo, gossipCache, systemSettings, llmSvc)))
	mux.HandleFunc("GET /api/gossip/browse", GossipBrowseHandler(gossipRepo))
	mux.HandleFunc("POST /api/gossip/comment", gossipRateLimitMiddleware(gossipWriteRL, GossipCommentHandler(gossipRepo, gossipCache)))
	mux.HandleFunc("POST /api/gossip/rate", gossipRateLimitMiddleware(gossipWriteRL, GossipRateHandler(gossipRepo, gossipCache)))
	mux.HandleFunc("GET /api/gossip/comments", GossipCommentsListHandler(gossipRepo))
	mux.HandleFunc("GET /api/gossip/snapshot", GossipSnapshotHandler(gossipCache))
	mux.HandleFunc("OPTIONS /api/gossip/snapshot", GossipSnapshotHandler(gossipCache))
	// Gossip admin management
	mux.HandleFunc("GET /api/admin/gossip", RequireAdmin(adminService, AdminListGossipHandler(gossipRepo)))
	mux.HandleFunc("DELETE /api/admin/gossip", RequireAdmin(adminService, AdminDeleteGossipHandler(gossipRepo, gossipCache)))
	mux.HandleFunc("DELETE /api/admin/gossip/flagged", RequireAdmin(adminService, AdminDeleteFlaggedGossipHandler(gossipRepo, gossipCache)))
	mux.HandleFunc("POST /api/admin/gossip/lock", RequireAdmin(adminService, AdminLockGossipHandler(gossipRepo, gossipCache)))
	mux.HandleFunc("GET /api/admin/gossip/comments", RequireAdmin(adminService, AdminListGossipCommentsHandler(gossipRepo)))
	mux.HandleFunc("DELETE /api/admin/gossip/comments", RequireAdmin(adminService, AdminDeleteGossipCommentHandler(gossipRepo, gossipCache)))
	// Gossip moderation (LLM)
	mux.HandleFunc("POST /api/admin/gossip/flag", RequireAdmin(adminService, AdminFlagGossipHandler(gossipRepo, gossipCache)))
	mux.HandleFunc("GET /api/admin/moderation/config", RequireAdmin(adminService, GetModerationConfigHandler(systemSettings)))
	mux.HandleFunc("POST /api/admin/moderation/config", RequireAdmin(adminService, UpdateModerationConfigHandler(systemSettings, llmSvc)))
	mux.HandleFunc("POST /api/admin/moderation/test", RequireAdmin(adminService, TestModerationHandler(systemSettings, llmSvc)))
	registerSharedStaticAssets(mux, "./web")
	registerHomeStaticRoutes(mux, "./web/home", "/")
	registerAdminStaticRoutes(mux, "./web/admin", "/admin")
	registerStaticRoutes(mux, "./web/skillhub", "/skillhub")
	registerStaticRoutes(mux, "./web/skillmarket", "/skillmarket")
	registerStaticRoutes(mux, "./web/skillmarket", "/marketplace")
	registerStaticRoutes(mux, "./web/skillmarket", "/capabilitymarket")
	registerStaticRoutes(mux, "./web/developer", "/developer")
	registerStaticRoutes(mux, "./web/expertmarket", "/expert-market")
	// Pet packs are a distinct, buy-once product surface. It deliberately
	// shares the Skill Market account and Credits wallet, but not its skill
	// discovery page or package format.
	registerStaticRoutes(mux, "./web/petstore", "/pet-store")
	mux.HandleFunc("GET /api/capability-market/customer-account", CapabilityMarketCustomerAccountHandler(systemSettings))
	mux.HandleFunc("GET /api/capability-market/billing/licenses", CapabilityMarketBillingLicensesHandler(systemSettings, smHandlers))
	mux.HandleFunc("GET /api/capability-market/mcp", CapabilityMarketMCPListHandler(systemSettings))
	mux.HandleFunc("GET /api/capability-market/mcp/{id}", CapabilityMarketMCPDetailHandler(systemSettings))
	mux.HandleFunc("POST /api/capability-market/mcp/{id}/purchase", CapabilityMarketMCPPurchaseHandler(systemSettings))
	mux.HandleFunc("POST /api/admin/capability-market/mcp", RequireAdmin(adminService, AdminCapabilityMarketMCPUpsertHandler(systemSettings)))
	mux.HandleFunc("PUT /api/admin/capability-market/mcp/{id}", RequireAdmin(adminService, AdminCapabilityMarketMCPUpsertHandler(systemSettings)))
	mux.HandleFunc("DELETE /api/admin/capability-market/mcp/{id}", RequireAdmin(adminService, AdminCapabilityMarketMCPDeleteHandler(systemSettings)))
	mux.HandleFunc("GET /api/admin/capabilities/external-search", RequireAdmin(adminService, AdminCapabilityMarketExternalSearchHandler()))
	mux.HandleFunc("POST /api/admin/capability-market/mcp/validate", RequireAdmin(adminService, AdminMCPValidateHandler()))
	mux.HandleFunc("POST /api/admin/capability-market/import", RequireAdmin(adminService, AdminCapabilityMarketImportHandler(systemSettings, skillStore)))
	registerStaticRoutes(mux, "./web/gossip", "/gossip")
	// News - public API for latest announcements
	mux.HandleFunc("GET /api/news", NewsLatestHandler(newsRepo))
	mux.HandleFunc("OPTIONS /api/news", NewsLatestHandler(newsRepo))
	// News - admin management
	mux.HandleFunc("GET /api/admin/news", RequireAdmin(adminService, AdminListNewsHandler(newsRepo)))
	mux.HandleFunc("POST /api/admin/news", RequireAdmin(adminService, AdminCreateNewsHandler(newsRepo, haSvc)))
	mux.HandleFunc("PUT /api/admin/news", RequireAdmin(adminService, AdminUpdateNewsHandler(newsRepo, haSvc)))
	mux.HandleFunc("DELETE /api/admin/news", RequireAdmin(adminService, AdminDeleteNewsHandler(newsRepo, haSvc)))
	// Notification - admin management (HubCenter cross-Hub notifications)
	if notifService != nil {
		notifHandlers := NewNotificationHandlers(notifService)
		mux.HandleFunc("POST /api/v1/admin/notifications", RequireAdmin(adminService, notifHandlers.CreateNotification))
		mux.HandleFunc("GET /api/v1/admin/notifications", RequireAdmin(adminService, notifHandlers.ListNotifications))
		mux.HandleFunc("GET /api/v1/admin/notifications/{id}", RequireAdmin(adminService, notifHandlers.GetNotification))
		mux.HandleFunc("POST /api/v1/admin/notifications/{id}/revoke", RequireAdmin(adminService, notifHandlers.RevokeNotification))
		mux.HandleFunc("DELETE /api/v1/admin/notifications/{id}", RequireAdmin(adminService, notifHandlers.DeleteNotification))
	}
	// SkillMarket API
	if smHandlers != nil {
		mux.HandleFunc("POST /api/v1/skillmarket/suites/{id}/purchase", smHandlers.PurchaseSkillSuite)
		// Auth rate limiters
		authLoginRL := newGossipRateLimiter(10, 5*time.Minute)    // 10 login attempts per 5 min per IP
		authRegisterRL := newGossipRateLimiter(5, 10*time.Minute) // 5 registrations per 10 min per IP
		authLookupRL := newGossipRateLimiter(5, 10*time.Minute)   // 5 lookup emails per 10 min per IP
		// Auth endpoints (no session required)
		mux.HandleFunc("POST /api/v1/auth/register", gossipRateLimitMiddleware(authRegisterRL, smHandlers.Register))
		mux.HandleFunc("GET /api/v1/auth/activate", smHandlers.Activate)
		mux.HandleFunc("POST /api/v1/auth/login", gossipRateLimitMiddleware(authLoginRL, smHandlers.Login))
		mux.HandleFunc("POST /api/v1/auth/logout", smHandlers.Logout)
		mux.HandleFunc("POST /api/v1/auth/machine-login", gossipRateLimitMiddleware(authLoginRL, smHandlers.MachineLogin))
		mux.HandleFunc("POST /api/v1/auth/lookup", gossipRateLimitMiddleware(authLookupRL, smHandlers.SendLookupVerification))
		mux.HandleFunc("GET /api/v1/auth/verify-identity", smHandlers.VerifyIdentity)
		mux.HandleFunc("GET /api/v1/auth/session", smHandlers.ValidateSession)
		mux.HandleFunc("GET /api/v1/auth/me", smHandlers.CurrentUser)
		mux.HandleFunc("POST /api/v1/problem-reports", problemReports.Create)
		mux.HandleFunc("GET /api/v1/problem-reports/mine", problemReports.ListMine)
		mux.HandleFunc("GET /api/v1/problem-reports/d/{token}/diagnostics.zip", problemReports.PublicDiagnosticsDownload)
		mux.HandleFunc("GET /api/v1/problem-reports/open.md", problemReports.OpenMarkdown)
		mux.HandleFunc("POST /api/v1/problem-reports/repair", problemReports.Repair)
		mux.HandleFunc("GET /api/v1/admin/problem-reports/agent-access", RequireAdmin(adminService, problemReports.AdminGetAgentAccess))
		mux.HandleFunc("PUT /api/v1/admin/problem-reports/agent-access", RequireAdmin(adminService, problemReports.AdminPutAgentAccess))
		mux.HandleFunc("GET /api/v1/admin/problem-reports", RequireAdmin(adminService, problemReports.AdminList))
		mux.HandleFunc("POST /api/v1/admin/problem-reports/batch-archive", RequireAdmin(adminService, problemReports.AdminBatchArchive))
		mux.HandleFunc("POST /api/v1/admin/problem-reports/batch-delete", RequireAdmin(adminService, problemReports.AdminBatchDelete))
		mux.HandleFunc("PUT /api/v1/admin/problem-reports/{id}", RequireAdmin(adminService, problemReports.AdminUpdate))
		mux.HandleFunc("DELETE /api/v1/admin/problem-reports/{id}", RequireAdmin(adminService, problemReports.AdminDelete))
		mux.HandleFunc("GET /api/v1/admin/problem-reports/{id}/attachments", RequireAdmin(adminService, problemReports.AdminAttachmentManifest))
		mux.HandleFunc("GET /api/v1/admin/problem-reports/{id}/attachments/{file}/link", RequireAdmin(adminService, problemReports.AdminAttachmentLink))
		mux.HandleFunc("GET /api/v1/admin/problem-reports/{id}/attachments/{file}", RequireAdmin(adminService, problemReports.AdminDownload))
		if haSvc != nil {
			mux.HandleFunc("DELETE /api/v1/internal/ha/problem-reports/{id}", func(w http.ResponseWriter, r *http.Request) {
				if err := haSvc.AuthenticatePeerRequest(r); err != nil {
					writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
					return
				}
				problemReports.HADelete(w, r)
			})
			mux.HandleFunc("GET /api/v1/internal/ha/problem-reports/{id}/attachments/{file}", problemReports.HAOriginDownload)
			mux.HandleFunc("GET /api/v1/internal/ha/problem-reports/{id}/attachments", func(w http.ResponseWriter, r *http.Request) {
				if err := haSvc.AuthenticatePeerRequest(r); err != nil {
					writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
					return
				}
				problemReports.HAAttachmentManifest(w, r)
			})
		}
		mux.HandleFunc("POST /api/v1/auth/change-password", smHandlers.ChangePassword)
		mux.HandleFunc("POST /api/v1/auth/resend-activation", gossipRateLimitMiddleware(authLookupRL, smHandlers.ResendActivation))
		mux.HandleFunc("POST /api/v1/auth/forgot-password", gossipRateLimitMiddleware(authLookupRL, smHandlers.SendPasswordReset))
		mux.HandleFunc("POST /api/v1/auth/reset-password", smHandlers.ResetPassword)
		// Existing endpoints
		mux.HandleFunc("POST /api/v1/skills/submit", smHandlers.SubmitSkill)
		mux.HandleFunc("POST /api/v1/skill-suites/submit", smHandlers.SubmitSkillSuite)
		mux.HandleFunc("GET /api/v1/skill-submissions/{id}", smHandlers.GetSubmissionStatus)
		// Account reads require the signed-in SkillMarket session. The IP limit
		// still bounds a stolen or guessed token from enumerating the endpoint.
		accountPublicRL := newGossipRateLimiter(60, time.Minute) // 60 requests per minute per IP
		mux.HandleFunc("POST /api/v1/account/ensure", gossipRateLimitMiddleware(accountPublicRL, smHandlers.EnsureAccount))
		mux.HandleFunc("GET /api/v1/account/{email}", gossipRateLimitMiddleware(accountPublicRL, smHandlers.GetAccount))
		// Account verification upgrades a market account to "verified" and must
		// never be self-service from an unauthenticated caller: only a platform
		// administrator may mark an account verified.
		mux.HandleFunc("POST /api/v1/account/verify", RequireAdmin(adminService, smHandlers.VerifyAccount))
		// Legacy user_id-based Credits operations remain available only to platform
		// administrators. End-user wallet access must use the session-bound account
		// endpoints below, so a caller cannot read or mutate another user's balance.
		mux.HandleFunc("GET /api/v1/credits/balance", RequireAdmin(adminService, smHandlers.GetCreditsBalance))
		mux.HandleFunc("GET /api/v1/credits/transactions", RequireAdmin(adminService, smHandlers.GetCreditsTransactions))
		mux.HandleFunc("POST /api/v1/credits/topup", RequireAdmin(adminService, smHandlers.TopUpCredits))
		mux.HandleFunc("POST /api/v1/credits/withdraw", RequireAdmin(adminService, smHandlers.WithdrawCredits))
		mux.HandleFunc("GET /api/v1/credits/account", smHandlers.CreditAccount)
		mux.HandleFunc("GET /api/v1/credits/account/transactions", smHandlers.CreditTransactions)
		mux.HandleFunc("POST /api/v1/credits/account/withdraw", smHandlers.CreditWithdraw)
		mux.HandleFunc("POST /api/v1/credits/redeem", smHandlers.RedeemCreditCard)
		mux.HandleFunc("GET /api/v1/crypto/pubkey", smHandlers.GetPublicKey)
		// Token Bank client API (§6.1). Identity always comes from the session;
		// see token_bank_handlers.go. The read-only endpoints are open to any
		// signed-in account so an unverified user can still see their balance;
		// the two that move money (withdraw, claim) do their own account checks.
		mux.HandleFunc("GET /api/v1/token-bank/summary", smHandlers.TokenBankSummary)
		mux.HandleFunc("GET /api/v1/token-bank/audiences", smHandlers.TokenBankListShareAudiences)
		mux.HandleFunc("POST /api/v1/token-bank/shares", smHandlers.TokenBankCreateShare)
		mux.HandleFunc("GET /api/v1/token-bank/shares", smHandlers.TokenBankListShares)
		mux.HandleFunc("GET /api/v1/token-bank/shares/{id}/models", smHandlers.TokenBankListShareModels)
		mux.HandleFunc("PUT /api/v1/token-bank/shares/{id}/models", smHandlers.TokenBankSyncShareModels)
		mux.HandleFunc("PUT /api/v1/token-bank/shares/{id}/paused", smHandlers.TokenBankSetSharePaused)
		mux.HandleFunc("PUT /api/v1/token-bank/shares/{id}/key", smHandlers.TokenBankRotateShareKey)
		mux.HandleFunc("PUT /api/v1/token-bank/shares/{id}/visibility", smHandlers.TokenBankSetShareVisibility)
		mux.HandleFunc("POST /api/v1/token-bank/shares/{id}/keys", smHandlers.TokenBankAddShareKey)
		mux.HandleFunc("DELETE /api/v1/token-bank/shares/{id}/keys/{fingerprint}", smHandlers.TokenBankRemoveShareKey)
		mux.HandleFunc("DELETE /api/v1/token-bank/shares/{id}", smHandlers.TokenBankTakeOutShare)
		mux.HandleFunc("POST /api/v1/token-bank/credits/withdraw", smHandlers.TokenBankWithdrawCredits)
		mux.HandleFunc("GET /api/v1/token-bank/credits/withdrawals", smHandlers.TokenBankListWithdrawals)
		mux.HandleFunc("GET /api/v1/token-bank/usage/daily", smHandlers.TokenBankUsageDaily)
		mux.HandleFunc("GET /api/v1/token-bank/usage.csv", smHandlers.TokenBankUsageCSV)
		mux.HandleFunc("POST /api/v1/credits/share-links", smHandlers.TokenBankCreateGiftLink)
		mux.HandleFunc("GET /api/v1/credits/share-links", smHandlers.TokenBankListGiftLinks)
		mux.HandleFunc("POST /api/v1/credits/share-links/{id}/revoke", smHandlers.TokenBankRevokeGiftLink)
		mux.HandleFunc("GET /c/{code}", gossipRateLimitMiddleware(tokenBankGiftPublicRL, smHandlers.TokenBankGiftLanding))
		mux.HandleFunc("GET /api/v1/credits/share-links/{code}/preview", gossipRateLimitMiddleware(tokenBankGiftPublicRL, smHandlers.TokenBankPreviewGiftLink))
		mux.HandleFunc("POST /api/v1/credits/share-links/{code}/claim", smHandlers.TokenBankClaimGiftLink)
		// Token Bank admin API (§6.2). RequireAdmin only: the store methods they
		// call take an optional owner scope, and these pass "" to mean "every
		// owner". Nothing here derives identity from the body — an admin acts on
		// the platform, not as a user.
		mux.HandleFunc("GET /api/admin/token-bank/settings", RequireAdmin(adminService, smHandlers.TokenBankGetSettings))
		mux.HandleFunc("PUT /api/admin/token-bank/settings", RequireAdmin(adminService, smHandlers.TokenBankPutSettings))
		mux.HandleFunc("GET /api/admin/token-bank/overview", RequireAdmin(adminService, smHandlers.TokenBankAdminOverview))
		mux.HandleFunc("GET /api/admin/token-bank/margins", RequireAdmin(adminService, smHandlers.TokenBankAdminMargins))
		mux.HandleFunc("GET /api/admin/token-bank/leaderboard", RequireAdmin(adminService, smHandlers.TokenBankAdminLeaderboard))
		mux.HandleFunc("GET /api/admin/token-bank/users", RequireAdmin(adminService, smHandlers.TokenBankAdminUsers))
		mux.HandleFunc("GET /api/admin/token-bank/shares", RequireAdmin(adminService, smHandlers.TokenBankAdminShares))
		mux.HandleFunc("PUT /api/admin/token-bank/shares/{id}/paused", RequireAdmin(adminService, smHandlers.TokenBankAdminSetSharePaused))
		mux.HandleFunc("DELETE /api/admin/token-bank/shares/{id}", RequireAdmin(adminService, smHandlers.TokenBankAdminTakeOutShare))
		mux.HandleFunc("PUT /api/admin/token-bank/shares/{id}/models/{model}/tier", RequireAdmin(adminService, smHandlers.TokenBankAdminSetModelTier))
		mux.HandleFunc("GET /api/admin/token-bank/price-book", RequireAdmin(adminService, smHandlers.TokenBankAdminListPriceBook))
		mux.HandleFunc("POST /api/admin/token-bank/price-book", RequireAdmin(adminService, smHandlers.TokenBankAdminUpsertPriceRule))
		mux.HandleFunc("PUT /api/admin/token-bank/price-book", RequireAdmin(adminService, smHandlers.TokenBankAdminUpsertPriceRule))
		mux.HandleFunc("DELETE /api/admin/token-bank/price-book/{id}", RequireAdmin(adminService, smHandlers.TokenBankAdminDeletePriceRule))
		mux.HandleFunc("GET /api/admin/token-bank/credit-shares", RequireAdmin(adminService, smHandlers.TokenBankAdminListCreditShares))
		mux.HandleFunc("POST /api/admin/token-bank/credit-shares/{id}/revoke", RequireAdmin(adminService, smHandlers.TokenBankAdminRevokeCreditShare))
		// The legacy single-Skill download URL is /skillmarket/{id}/download.
		// Register it through the subtree fallback instead of a wildcard pattern:
		// the latter conflicts with the more specific Suite purchase route
		// /skillmarket/suite-purchases/{purchase_id} under Go's ServeMux rules.
		mux.HandleFunc("/api/v1/skillmarket/", func(w http.ResponseWriter, r *http.Request) {
			const prefix = "/api/v1/skillmarket/"
			rel := strings.TrimPrefix(r.URL.Path, prefix)
			parts := strings.Split(strings.Trim(rel, "/"), "/")
			if len(parts) == 2 && parts[0] != "" {
				r.SetPathValue("id", parts[0])
				switch {
				case (r.Method == http.MethodGet || r.Method == http.MethodHead) && parts[1] == "download":
					smHandlers.DownloadSkillMarket(w, r)
					return
				case r.Method == http.MethodPost && parts[1] == "rate":
					smHandlers.RateSkill(w, r)
					return
				case (r.Method == http.MethodGet || r.Method == http.MethodHead) && parts[1] == "ratings":
					smHandlers.GetRatingStats(w, r)
					return
				}
			}
			http.NotFound(w, r)
		})
		mux.HandleFunc("GET /api/capability-market/capabilities/{id}/download", smHandlers.DownloadSkillMarket)
		// Rating & Trial API
		mux.HandleFunc("GET /api/v1/skillmarket/search", smHandlers.SearchSkillMarket)
		mux.HandleFunc("GET /api/capability-market/search", smHandlers.SearchSkillMarket)
		mux.HandleFunc("GET /api/v1/skillmarket/my-skills", smHandlers.ListMySkills)
		mux.HandleFunc("GET /api/v1/skillmarket/top", smHandlers.GetLeaderboard)
		// Admin review & config
		mux.HandleFunc("GET /api/v1/admin/skillmarket/review", RequireAdmin(adminService, smHandlers.AdminReviewQueue))
		mux.HandleFunc("POST /api/v1/admin/credits/redeem-cards", RequireAdmin(adminService, smHandlers.AdminIssueCreditRedeemCards))
		mux.HandleFunc("GET /api/v1/admin/credits/redeem-cards", RequireAdmin(adminService, smHandlers.AdminListCreditRedeemCards))
		mux.HandleFunc("POST /api/v1/admin/credits/redeem-cards/export", RequireAdmin(adminService, smHandlers.AdminExportCreditRedeemCards))
		mux.HandleFunc("POST /api/v1/admin/credits/redeem-cards/{id}/revoke", RequireAdmin(adminService, smHandlers.AdminRevokeCreditRedeemCard))
		mux.HandleFunc("POST /api/v1/admin/skillmarket/{id}/approve", RequireAdmin(adminService, smHandlers.AdminApproveSkill))
		mux.HandleFunc("POST /api/v1/admin/skillmarket/{id}/reject", RequireAdmin(adminService, smHandlers.AdminRejectSkill))
		mux.HandleFunc("GET /api/v1/admin/config/trial", RequireAdmin(adminService, smHandlers.GetTrialConfig))
		mux.HandleFunc("PUT /api/v1/admin/config/trial", RequireAdmin(adminService, smHandlers.UpdateTrialConfig))
		mux.HandleFunc("GET /api/v1/admin/config/upload-auth", RequireAdmin(adminService, smHandlers.GetUploadAuthConfig))
		mux.HandleFunc("PUT /api/v1/admin/config/upload-auth", RequireAdmin(adminService, smHandlers.UpdateUploadAuthConfig))
		// API Key management
		mux.HandleFunc("POST /api/v1/skillmarket/{id}/apikeys/upload", smHandlers.UploadAPIKeys)
		mux.HandleFunc("GET /api/v1/skillmarket/{id}/apikeys/status", smHandlers.GetAPIKeyStatus)
		mux.HandleFunc("POST /api/v1/skillmarket/{id}/withdraw", smHandlers.WithdrawSkill)
		// Pet Store — an immutable entitlement is created on acquire; there is no
		// subscription or time-based access state for pet packs.
		mux.HandleFunc("GET /api/v1/pet-store/packs", smHandlers.ListPetStorePacks)
		mux.HandleFunc("GET /api/v1/pet-store/rankings", smHandlers.GetPetStoreRankings)
		mux.HandleFunc("GET /api/v1/pet-store/account", smHandlers.GetPetStoreAccount)
		mux.HandleFunc("GET /api/v1/pet-store/creator-report", smHandlers.GetPetStoreCreatorReport)
		mux.HandleFunc("GET /api/v1/pet-store/packs/mine", smHandlers.ListMyPetStorePacks)
		mux.HandleFunc("GET /api/v1/pet-store/packs/source/{sourcePackID}/publishability", smHandlers.CanPublishPetStorePack)
		mux.HandleFunc("POST /api/v1/pet-store/packs", smHandlers.SubmitPetStorePack)
		mux.HandleFunc("GET /api/v1/pet-store/packs/{id}", smHandlers.GetPetStorePack)
		mux.HandleFunc("POST /api/v1/pet-store/packs/{id}/purchase", smHandlers.PurchasePetStorePack)
		mux.HandleFunc("GET /api/v1/pet-store/packs/{id}/download", smHandlers.DownloadPetStorePack)
		mux.HandleFunc("POST /api/v1/pet-store/packs/{id}/withdraw", smHandlers.WithdrawPetStorePack)
		// Pet Store moderation is intentionally independent from the skill review
		// queue: pet packs publish immediately, while administrators can inspect,
		// pause, resume, or delete an already listed package afterwards.
		mux.HandleFunc("GET /api/v1/admin/pet-store/packs", RequireAdmin(adminService, smHandlers.AdminListPetStorePacks))
		mux.HandleFunc("GET /api/v1/admin/pet-store/packs/{id}/preview", RequireAdmin(adminService, smHandlers.AdminPreviewPetStorePack))
		mux.HandleFunc("POST /api/v1/admin/pet-store/packs/{id}/pause", RequireAdmin(adminService, smHandlers.AdminPausePetStorePack))
		mux.HandleFunc("POST /api/v1/admin/pet-store/packs/{id}/resume", RequireAdmin(adminService, smHandlers.AdminResumePetStorePack))
		mux.HandleFunc("DELETE /api/v1/admin/pet-store/packs/{id}", RequireAdmin(adminService, smHandlers.AdminDeletePetStorePack))
		mux.HandleFunc("DELETE /api/v1/admin/pet-store/packs/{id}/purge", RequireAdmin(adminService, smHandlers.AdminPurgePetStorePack))
		// AI Expert Market. MaClaw GUI owns the consumer dialog; HubCenter owns
		// review, listing lifecycle, Credits settlement, and moderation.
		mux.HandleFunc("GET /api/v1/expert-market/experts", smHandlers.ListExpertMarketListings)
		mux.HandleFunc("GET /api/v1/expert-market/account", smHandlers.GetExpertMarketAccount)
		mux.HandleFunc("POST /api/v1/expert-market/experts", smHandlers.SubmitExpertMarketListing)
		mux.HandleFunc("GET /api/v1/expert-market/experts/{id}", smHandlers.GetExpertMarketListing)
		mux.HandleFunc("POST /api/v1/expert-market/experts/{id}/purchase", smHandlers.PurchaseExpertMarketListing)
		mux.HandleFunc("GET /api/v1/expert-market/experts/{id}/download", smHandlers.DownloadExpertMarketListing)
		mux.HandleFunc("POST /api/v1/expert-market/experts/{id}/installations", smHandlers.ReportExpertMarketInstallation)
		mux.HandleFunc("POST /api/v1/expert-market/experts/{id}/withdraw", smHandlers.WithdrawExpertMarketListing)
		mux.HandleFunc("DELETE /api/v1/expert-market/experts/{id}/private", smHandlers.DeletePrivateExpertMarketListing)
		mux.HandleFunc("POST /api/v1/expert-market/experts/{id}/make-private", smHandlers.MakeExpertMarketListingPrivate)
		mux.HandleFunc("POST /api/v1/expert-market/experts/{id}/publish", smHandlers.PublishExpertMarketListing)
		// The finite category taxonomy behind the desktop AI expert library's
		// top-level filter chips. Public list feeds the share picker; the admin
		// CRUD is the only writer.
		mux.HandleFunc("GET /api/v1/expert-market/categories", smHandlers.ListExpertMarketCategories)
		mux.HandleFunc("GET /api/v1/admin/expert-market/categories", RequireAdmin(adminService, smHandlers.AdminListExpertMarketCategories))
		mux.HandleFunc("POST /api/v1/admin/expert-market/categories", RequireAdmin(adminService, smHandlers.AdminCreateExpertMarketCategory))
		mux.HandleFunc("POST /api/v1/admin/expert-market/categories/reorder", RequireAdmin(adminService, smHandlers.AdminReorderExpertMarketCategories))
		mux.HandleFunc("PUT /api/v1/admin/expert-market/categories/{id}", RequireAdmin(adminService, smHandlers.AdminUpdateExpertMarketCategory))
		mux.HandleFunc("DELETE /api/v1/admin/expert-market/categories/{id}", RequireAdmin(adminService, smHandlers.AdminDeleteExpertMarketCategory))
		mux.HandleFunc("POST /api/v1/admin/expert-market/experts/{id}/category", RequireAdmin(adminService, smHandlers.AdminSetExpertMarketListingCategory))
		mux.HandleFunc("GET /api/v1/admin/expert-market/experts", RequireAdmin(adminService, smHandlers.AdminListExpertMarketListings))
		mux.HandleFunc("GET /api/v1/admin/expert-market/users", RequireAdmin(adminService, smHandlers.AdminListExpertMarketUsers))
		mux.HandleFunc("GET /api/v1/admin/expert-market/experts/{id}/events", RequireAdmin(adminService, smHandlers.AdminListExpertMarketEvents))
		mux.HandleFunc("POST /api/v1/admin/expert-market/experts/{id}/transfer-owner", RequireAdmin(adminService, smHandlers.AdminTransferExpertMarketOwner))
		mux.HandleFunc("POST /api/v1/admin/expert-market/experts/{id}/submit-publication", RequireAdmin(adminService, smHandlers.AdminSubmitExpertMarketPublication))
		mux.HandleFunc("DELETE /api/v1/admin/expert-market/experts/{id}/private", RequireAdmin(adminService, smHandlers.AdminDeletePrivateExpertMarketListing))
		mux.HandleFunc("DELETE /api/v1/admin/expert-market/experts/{id}/private/purge", RequireAdmin(adminService, smHandlers.AdminPurgePrivateExpertMarketListing))
		mux.HandleFunc("POST /api/v1/admin/expert-market/experts/{id}/approve", RequireAdmin(adminService, smHandlers.AdminApproveExpertMarketListing))
		mux.HandleFunc("POST /api/v1/admin/expert-market/experts/{id}/reject", RequireAdmin(adminService, smHandlers.AdminRejectExpertMarketListing))
		mux.HandleFunc("POST /api/v1/admin/expert-market/experts/{id}/unlist", RequireAdmin(adminService, smHandlers.AdminUnlistExpertMarketListing))
		mux.HandleFunc("DELETE /api/v1/admin/expert-market/experts/{id}", RequireAdmin(adminService, smHandlers.AdminDeleteExpertMarketListing))
		mux.HandleFunc("DELETE /api/v1/admin/expert-market/experts/{id}/purge", RequireAdmin(adminService, smHandlers.AdminPurgeExpertMarketListing))
		// Industry management shares the Capability Market administration
		// boundary, but owns a separate immutable-asset and tenant-distribution
		// control plane. It never changes individual market entitlements.
		industryHandlers := NewIndustryManagementHandlers(smHandlers, hubService)
		mux.HandleFunc("GET /api/admin/industry-management/industries", RequireAdmin(adminService, industryHandlers.listIndustries))
		mux.HandleFunc("GET /api/admin/industry-management/audit-events", RequireAdmin(adminService, industryHandlers.listAuditEvents))
		mux.HandleFunc("POST /api/admin/industry-management/industries", RequireAdmin(adminService, industryHandlers.createIndustry))
		mux.HandleFunc("PATCH /api/admin/industry-management/industries/{id}", RequireAdmin(adminService, industryHandlers.patchIndustry))
		mux.HandleFunc("GET /api/admin/industry-management/assets", RequireAdmin(adminService, industryHandlers.listEligibleAssets))
		mux.HandleFunc("POST /api/admin/industry-management/assets/acquire", RequireAdmin(adminService, industryHandlers.acquireAsset))
		mux.HandleFunc("POST /api/admin/industry-management/assets/{id}/revoke", RequireAdmin(adminService, industryHandlers.revokeAsset))
		mux.HandleFunc("PUT /api/admin/industry-management/industries/{id}/bindings", RequireAdmin(adminService, industryHandlers.replaceBindings))
		mux.HandleFunc("GET /api/admin/industry-management/industries/{id}/bindings", RequireAdmin(adminService, industryHandlers.listBindings))
		mux.HandleFunc("GET /api/admin/hubs/{hubId}/tenants/{tenantId}/industries", RequireAdmin(adminService, industryHandlers.listTenantIndustries))
		mux.HandleFunc("PUT /api/admin/hubs/{hubId}/tenants/{tenantId}/industries", RequireAdmin(adminService, industryHandlers.replaceTenantIndustries))
		mux.HandleFunc("GET /api/admin/hubs/{hubId}/tenants/{tenantId}/industry-expert-status", RequireAdmin(adminService, industryHandlers.tenantIndustryStatus))
		mux.HandleFunc("GET /api/hubs/{hubId}/tenants/{tenantId}/industry-expert-catalog", industryHandlers.getHubCatalogue)
		// LaTeX paper templates live next to the Capability Market but are not
		// a purchasable product: users share a packaged template, an
		// administrator reviews it, and only approved packages reach the
		// catalogue the desktop app browses.
		latexTemplateHandlers := NewLatexTemplateHandlers(smHandlers)
		if haSvc != nil {
			latexTemplateHandlers.SetSyncRecorder(haSvc)
			haSvc.SetLatexTemplateSnapshotApplier(latexTemplateHandlers.ApplySnapshot)
			haSvc.SetLatexTemplateSnapshotDumper(latexTemplateHandlers.DumpHASnapshot)
			haSvc.SetLatexTemplateRecordCounter(latexTemplateHandlers.CountSnapshotRecords)
			go latexTemplateHandlers.seedHASnapshot(context.Background(), haSvc)
		}
		mux.HandleFunc("GET /api/v1/latex-templates", latexTemplateHandlers.listApprovedTemplates)
		mux.HandleFunc("POST /api/v1/latex-templates", latexTemplateHandlers.shareTemplate)
		mux.HandleFunc("GET /api/v1/latex-templates/categories", latexTemplateHandlers.listCategories)
		mux.HandleFunc("GET /api/v1/latex-templates/submissions", latexTemplateHandlers.listMySubmissions)
		mux.HandleFunc("GET /api/v1/latex-templates/{id}/download", latexTemplateHandlers.downloadTemplate)
		mux.HandleFunc("GET /api/admin/latex-templates", RequireAdmin(adminService, latexTemplateHandlers.adminListTemplates))
		mux.HandleFunc("POST /api/admin/latex-templates", RequireAdmin(adminService, latexTemplateHandlers.adminUploadTemplate))
		mux.HandleFunc("PATCH /api/admin/latex-templates/{id}", RequireAdmin(adminService, latexTemplateHandlers.adminPatchTemplate))
		mux.HandleFunc("DELETE /api/admin/latex-templates/{id}", RequireAdmin(adminService, latexTemplateHandlers.adminDeleteTemplate))
		mux.HandleFunc("POST /api/admin/latex-templates/{id}/review", RequireAdmin(adminService, latexTemplateHandlers.adminReviewTemplate))
		// Plugin category. HubCenter stores and sells the source zip. It does not compile it.
		if smHandlers.store != nil {
			pluginCatalogHandlers := NewPluginCatalogHandlers(smHandlers.store.DB(), smHandlers.creditsSvc, smHandlers.authSvc)
			mux.HandleFunc("GET /api/v1/plugins", pluginCatalogHandlers.list)
			mux.HandleFunc("POST /api/v1/plugins/submissions", pluginCatalogHandlers.submit)
			mux.HandleFunc("POST /api/v1/plugins/{id}/purchase", pluginCatalogHandlers.purchase)
			mux.HandleFunc("GET /api/v1/plugins/{id}/download", pluginCatalogHandlers.download)
			mux.HandleFunc("GET /api/admin/plugin-catalog", RequireAdmin(adminService, pluginCatalogHandlers.adminList))
			mux.HandleFunc("POST /api/admin/plugin-catalog", RequireAdmin(adminService, pluginCatalogHandlers.adminSave))
			mux.HandleFunc("POST /api/admin/plugin-catalog/visibility", RequireAdmin(adminService, pluginCatalogHandlers.adminSetVisibility))
			mux.HandleFunc("GET /api/admin/plugin-submissions", RequireAdmin(adminService, pluginCatalogHandlers.adminListSubmissions))
			mux.HandleFunc("POST /api/admin/plugin-submissions/{id}/review", RequireAdmin(adminService, pluginCatalogHandlers.adminReview))
		}
		mux.HandleFunc("GET /api/admin/latex-template-events", RequireAdmin(adminService, latexTemplateHandlers.adminListEvents))
		mux.HandleFunc("POST /api/admin/latex-template-categories", RequireAdmin(adminService, latexTemplateHandlers.createCategory))
		mux.HandleFunc("PATCH /api/admin/latex-template-categories/{id}", RequireAdmin(adminService, latexTemplateHandlers.patchCategory))
		mux.HandleFunc("DELETE /api/admin/latex-template-categories/{id}", RequireAdmin(adminService, latexTemplateHandlers.deleteCategory))
		mux.HandleFunc("GET /api/v1/account/{email}/tier", smHandlers.GetAccountTier)
		// Admin refund & purchases
		mux.HandleFunc("POST /api/v1/admin/refund", RequireAdmin(adminService, smHandlers.AdminRefund))
		mux.HandleFunc("GET /api/v1/admin/purchases", RequireAdmin(adminService, smHandlers.AdminListPurchases))
		// Skill ID ownership management
		mux.HandleFunc("GET /api/v1/admin/skill-ownership/{skill_id}", RequireAdmin(adminService, smHandlers.GetSkillIDOwnership))
		mux.HandleFunc("POST /api/v1/admin/skill-ownership/transfer", RequireAdmin(adminService, smHandlers.TransferSkillIDOwnership))
		mux.HandleFunc("GET /api/v1/account/skill-ids", smHandlers.ListMySkillIDs)
	}

	// LLM Service routes (providers, proxy, card store) — registered via external call.
	// Caller (app init) should call RegisterLLMRoutes(mux, ...) before this point
	// if the LLM service module is initialized. We expose the mux via a hook here
	// so the application layer can register LLM routes after constructing dependencies.
	if llmRouteHook != nil {
		llmRouteHook(mux, adminService, hubService, smHandlers)
	}

	return httpgzip.Middleware(withInboundTraceParent(adminOpaqueHubIDCompat(mux, adminService, hubService)))
}

func adminOpaqueHubIDCompat(next http.Handler, adminService *auth.AdminService, hubService *hubs.Service) http.Handler {
	routes := []struct {
		method  string
		suffix  string
		handler http.HandlerFunc
	}{
		{http.MethodPost, "/name", RequireAdmin(adminService, UpdateHubNameHandler(hubService))},
		{http.MethodPost, "/registration-policy", RequireAdmin(adminService, UpdateHubRegistrationPolicyHandler(hubService))},
		{http.MethodPost, "/visibility", RequireAdmin(adminService, UpdateHubVisibilityHandler(hubService))},
		{http.MethodPost, "/digital-employee-authorization", RequireAdmin(adminService, UpdateDigitalEmployeeAuthorizationHandler(hubService))},
		{http.MethodPost, "/disable", RequireAdmin(adminService, DisableHubHandler(hubService))},
		{http.MethodPost, "/enable", RequireAdmin(adminService, EnableHubHandler(hubService))},
		{http.MethodPost, "/confirm", RequireAdmin(adminService, ConfirmHubHandler(hubService))},
	}
	deleteHandler := RequireAdmin(adminService, DeleteHubHandler(hubService))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "/api/admin/hubs/"
		escapedPath := r.URL.EscapedPath()
		if r.Method == http.MethodDelete && escapedPath == strings.TrimSuffix(prefix, "/") {
			deleteHandler.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(escapedPath, prefix) {
			afterPrefix := strings.TrimPrefix(escapedPath, prefix)
			for _, route := range routes {
				if r.Method == route.method && afterPrefix == strings.TrimPrefix(route.suffix, "/") {
					route.handler.ServeHTTP(w, r)
					return
				}
				if r.Method != route.method || !strings.HasSuffix(afterPrefix, route.suffix) {
					continue
				}
				escapedID := strings.TrimSuffix(afterPrefix, route.suffix)
				if escapedID == "" {
					continue
				}
				if id, err := url.PathUnescape(escapedID); err == nil && strings.TrimSpace(id) != "" {
					r.SetPathValue("id", id)
					route.handler.ServeHTTP(w, r)
					return
				}
			}
			if r.Method == http.MethodDelete {
				escapedID := afterPrefix
				if escapedID != "" {
					if id, err := url.PathUnescape(escapedID); err == nil && strings.TrimSpace(id) != "" {
						r.SetPathValue("id", id)
						deleteHandler.ServeHTTP(w, r)
						return
					}
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
