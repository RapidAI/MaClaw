package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	corellm "github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/im"
	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/security"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

var globalLLMEndpointRequestSeq uint64

type llmProviderRegistryResponse struct {
	Enabled                  bool     `json:"enabled"`
	CurrentProviderID        string   `json:"current_provider_id"`
	SmartRouteSingleDevice   bool     `json:"smart_route_single_device"`
	DownstreamMaxConcurrency int      `json:"downstream_max_concurrency"`
	UpstreamTimeoutSec       int      `json:"upstream_timeout_sec"`
	UserRateLimitPerMinute   int      `json:"user_rate_limit_per_minute"`
	UserRateLimitBurst       int      `json:"user_rate_limit_burst"`
	UserRateLimitMaxWaitMS   int      `json:"user_rate_limit_max_wait_ms"`
	Providers                []any    `json:"providers"`
	ExposeAPIBaseURL         string   `json:"expose_api_base_url"`
	ExposeBaseURL            string   `json:"expose_base_url"`
	ExposeModelsURL          string   `json:"expose_models_url"`
	AvailableModels          []string `json:"available_models"`
	AuthMode                 string   `json:"auth_mode"`
	AuthHint                 string   `json:"auth_hint"`
	Hints                    []string `json:"hints,omitempty"`
	Warnings                 []string `json:"warnings,omitempty"`
	// ServiceAvailable is the single authoritative signal for whether the LLM
	// service has at least one routable path (local providers OR built-in
	// providers via HubCenter). Frontend uses this instead of checking
	// len(providers)==0 to decide whether to show "no provider" warnings.
	ServiceAvailable bool `json:"service_available"`
}

type llmServiceAdminResponse struct {
	ModelServiceGroups          []llmservice.ModelServiceGroup `json:"model_service_groups"`
	GlobalServiceGroupIDs       []string                       `json:"global_service_group_ids,omitempty"`
	GroupBindings               []llmservice.GroupBinding      `json:"group_bindings,omitempty"`
	UserBindings                []llmservice.UserBinding       `json:"user_bindings,omitempty"`
	Cards                       []map[string]any               `json:"cards,omitempty"`
	Grants                      []llmservice.Grant             `json:"grants,omitempty"`
	SystemDefaultServiceGroupID string                         `json:"system_default_service_group_id,omitempty"`
	DefaultNewUserServiceGroups []string                       `json:"default_new_user_service_groups,omitempty"`
	DefaultNewUserDurationDays  int                            `json:"default_new_user_duration_days,omitempty"`
	DefaultNewUserCredits       float64                        `json:"default_new_user_credits,omitempty"`
	DefaultNewUserBenefitMode   string                         `json:"default_new_user_benefit_mode"`
	DefaultNewUserLimitCard     llmservice.NewUserLimitCard    `json:"default_new_user_limit_card,omitempty"`
	DefaultModelRoles           llmservice.ModelRoles          `json:"default_model_roles,omitempty"`
	TokensPerCredit             int                            `json:"tokens_per_credit,omitempty"`
	ExposeAPIBaseURL            string                         `json:"expose_api_base_url,omitempty"`
	ExposeBaseURL               string                         `json:"expose_base_url,omitempty"`
	ExposeModelsURL             string                         `json:"expose_models_url,omitempty"`
	AvailableModels             []string                       `json:"available_models,omitempty"`
	ProviderLinkIssues          []string                       `json:"provider_link_issues,omitempty"`
}

type createLLMServiceCardRequest struct {
	Label           string   `json:"label"`
	ServiceGroupIDs []string `json:"service_group_ids"`
	DurationDays    int      `json:"duration_days"`
	Credits         float64  `json:"credits"`
	FiveHourCredits float64  `json:"five_hour_credits"`
	DailyCredits    float64  `json:"daily_credits"`
	WeeklyCredits   float64  `json:"weekly_credits"`
	MonthlyCredits  float64  `json:"monthly_credits"`
	Count           int      `json:"count"`
}

type redeemLLMServiceCardRequest struct {
	Code string `json:"code"`
}

var llmServiceCardDefaultCreditsByDuration = map[int]float64{
	1:   300,
	7:   1200,
	30:  5000,
	91:  17000,
	365: 70000,
}

type llmServiceAccountResponse struct {
	Email    string                    `json:"email"`
	TenantID string                    `json:"tenant_id,omitempty"`
	Status   *llmservice.ServiceStatus `json:"status,omitempty"`
	Usage    llmUsageCounters          `json:"usage"`
	Checkin  *hubCheckinInfo           `json:"checkin,omitempty"`
}

type llmProviderTestKeyRequest struct {
	Email string `json:"email"`
}

func GetLLMProvidersHandler(system store.SystemSettingsRepository, accessCtrl *llmservice.TenantLLMAccessControl) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		reg, err := im.LoadLLMProviderRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_LOAD_FAILED", err.Error())
			return
		}
		serviceReg, err := loadCachedLLMServiceRegistryReadOnly(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		visibleReg := filterLLMProviderRegistryForRequest(r, currentMaClawAccessControl(accessCtrl), reg)
		writeJSON(w, http.StatusOK, registryResponse(r, visibleReg, serviceReg, collectLLMServiceProviderReferenceIssuesNormalized(serviceReg, visibleReg)))
	}
}

func UpdateLLMProvidersHandler(system store.SystemSettingsRepository, accessCtrl *llmservice.TenantLLMAccessControl) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		var req im.LLMProviderRegistry
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		oldReg, err := im.LoadLLMProviderRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_LOAD_FAILED", err.Error())
			return
		}
		for i := range req.Providers {
			p := &req.Providers[i]
			p.ID = strings.TrimSpace(p.ID)
			p.Name = strings.TrimSpace(p.Name)
			p.APIURL = strings.TrimSpace(p.APIURL)
			p.Model = strings.TrimSpace(p.Model)
			p.Protocol = normalizeProviderProtocol(p.Protocol)
			p.WireAPI = normalizeProviderWireAPI(p.WireAPI)
			p.AgentType = strings.TrimSpace(p.AgentType)
			if p.MaxConcurrency < 0 {
				p.MaxConcurrency = 0
			}
			if p.MaxQueueWaiters < 0 {
				p.MaxQueueWaiters = 0
			}
			if p.QueueTimeoutMS < 0 {
				p.QueueTimeoutMS = 0
			}
			if p.UpstreamTimeoutSec <= 0 {
				p.UpstreamTimeoutSec = im.DefaultLLMProviderUpstreamTimeoutSec
			}
			if p.UpstreamTimeoutSec < 300 {
				p.UpstreamTimeoutSec = 300
			}
			if p.CircuitBreakerThreshold <= 0 {
				p.CircuitBreakerThreshold = im.DefaultLLMProviderCircuitBreakerThreshold
			}
			if p.CircuitBreakerCooldownMS <= 0 {
				p.CircuitBreakerCooldownMS = im.DefaultLLMProviderCircuitBreakerCooldownMS
			}
			if p.FailureBackoffBaseMS <= 0 {
				p.FailureBackoffBaseMS = im.DefaultLLMProviderFailureBackoffBaseMS
			}
			if p.FailureBackoffMaxMS <= 0 {
				p.FailureBackoffMaxMS = im.DefaultLLMProviderFailureBackoffMaxMS
			}
			if p.FailureBackoffMaxMS < p.FailureBackoffBaseMS {
				p.FailureBackoffMaxMS = p.FailureBackoffBaseMS
			}
			// Token pricing is provider-owned configuration. Reject malformed
			// directional or time-of-use prices instead of silently dropping them
			// during registry normalization, so an administrator can correct the
			// exact setting that failed to save.
			if err := llmpool.ValidateRouteBilling(llmpool.BillingModeFree, p.TokenPricing); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_LLM_TOKEN_PRICING", err.Error())
				return
			}
			if p.ID == "" {
				writeError(w, http.StatusBadRequest, "LLM_PROVIDER_ID_REQUIRED", "Provider id is required")
				return
			}
			if p.Name == "" {
				p.Name = p.ID
			}
			if p.APIKey == "" && oldReg != nil {
				if old := oldReg.FindProvider(p.ID); old != nil {
					p.APIKey = old.APIKey
				}
			}
		}
		if llmProviderRegistryAddsProviders(oldReg, &req) {
			tenantID := RequestTenantID(r)
			if tenantID == "" {
				tenantID = store.DefaultTenantID
			}
			currentAccessCtrl := currentMaClawAccessControl(accessCtrl)
			if currentAccessCtrl == nil {
				writeError(w, http.StatusForbidden, "LLM_EXTERNAL_PROVIDER_NOT_GRANTED", "需要获得 MaClaw 官方算力模块授权才能添加自定义 LLM 服务。请联系 MaClaw 官方获取授权。")
				return
			}
			if ok, message := canAddExternalProviderForMutation(r.Context(), currentAccessCtrl, store.NormalizeTenantID(tenantID)); !ok {
				writeError(w, http.StatusForbidden, "LLM_EXTERNAL_PROVIDER_NOT_GRANTED", message)
				return
			}
		}
		if req.TokenUsage == nil && oldReg != nil {
			req.TokenUsage = oldReg.TokenUsage
		}
		req.TokenUsage = filterRemoteCodingToolTokenUsage(req.TokenUsage)
		if req.DownstreamMaxConcurrency <= 0 {
			if oldReg != nil && oldReg.DownstreamMaxConcurrency > 0 {
				req.DownstreamMaxConcurrency = oldReg.DownstreamMaxConcurrency
			} else {
				req.DownstreamMaxConcurrency = im.DefaultLLMProviderDownstreamMaxConcurrency
			}
		}
		if req.UpstreamTimeoutSec <= 0 {
			if oldReg != nil && oldReg.UpstreamTimeoutSec > 0 {
				req.UpstreamTimeoutSec = oldReg.UpstreamTimeoutSec
			} else {
				req.UpstreamTimeoutSec = im.DefaultLLMProviderUpstreamTimeoutSec
			}
		}
		if req.UpstreamTimeoutSec < 300 {
			req.UpstreamTimeoutSec = 300
		}
		if req.UserRateLimitPerMinute <= 0 {
			if oldReg != nil && oldReg.UserRateLimitPerMinute > 0 {
				req.UserRateLimitPerMinute = oldReg.UserRateLimitPerMinute
			} else {
				req.UserRateLimitPerMinute = im.DefaultLLMProviderUserRateLimitPerMinute
			}
		}
		if req.UserRateLimitBurst <= 0 {
			if oldReg != nil && oldReg.UserRateLimitBurst > 0 {
				req.UserRateLimitBurst = oldReg.UserRateLimitBurst
			} else {
				req.UserRateLimitBurst = im.DefaultLLMProviderUserRateLimitBurst
			}
		}
		if req.UserRateLimitMaxWaitMS <= 0 {
			if oldReg != nil && oldReg.UserRateLimitMaxWaitMS > 0 {
				req.UserRateLimitMaxWaitMS = oldReg.UserRateLimitMaxWaitMS
			} else {
				req.UserRateLimitMaxWaitMS = im.DefaultLLMProviderUserRateLimitMaxWaitMS
			}
		}
		serviceReg, err := llmservice.LoadRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		// Providers that disappear from the list are pruned from every model
		// service group of this tenant, so groups never keep routing to a
		// deleted provider. Groups referencing providers that exist in neither
		// the old nor the new registry are still rejected below.
		removedProviderIDs := im.RemovedProviderIDs(oldReg, &req)
		serviceGroupsChanged := false
		if len(removedProviderIDs) > 0 {
			serviceGroupsChanged = serviceReg.PruneProviders(removedProviderIDs)
		}
		if issues := collectLLMServiceProviderReferenceIssues(serviceReg, &req); len(issues) > 0 {
			writeError(w, http.StatusBadRequest, "LLM_PROVIDER_IN_USE", strings.Join(issues, "; "))
			return
		}
		if err := im.SaveLLMProviderRegistry(r.Context(), system, &req); err != nil {
			var overrideErr *llmpool.MemberUpstreamOverrideError
			if errors.As(err, &overrideErr) {
				writeError(w, http.StatusBadRequest, "LLM_PROVIDER_INVALID", err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_SAVE_FAILED", err.Error())
			return
		}
		if serviceGroupsChanged {
			if err := llmservice.SaveRegistry(r.Context(), system, serviceReg); err != nil {
				writeError(w, http.StatusInternalServerError, "LLM_SERVICE_SAVE_FAILED", err.Error())
				return
			}
		}
		invalidateLLMRuntimeCaches(system)
		if shouldReloadSharedRuntimeForRequest(r) {
			applyLLMEndpointDownstreamConfig(&req)
			applyLLMEndpointUserRateLimitConfig(&req)
			applyMaClawUpstreamTimeout(&req)
		}
		_ = syncLegacyHubLLMConfig(r.Context(), system, &req)
		writeJSON(w, http.StatusOK, registryResponse(r, &req, serviceReg, collectLLMServiceProviderReferenceIssues(serviceReg, &req)))
	}
}

func llmProviderRegistryAddsProviders(oldReg *im.LLMProviderRegistry, req *im.LLMProviderRegistry) bool {
	if req == nil {
		return false
	}
	for _, p := range req.Providers {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			continue
		}
		if oldReg == nil || oldReg.FindProvider(id) == nil {
			return true
		}
	}
	return false
}

func canAddExternalProviderForMutation(ctx context.Context, accessCtrl *llmservice.TenantLLMAccessControl, tenantID string) (bool, string) {
	ok, message := accessCtrl.CanAddExternalProvider(ctx, tenantID)
	if ok {
		return true, ""
	}
	if status, err := accessCtrl.RefreshAuthorizationStatus(ctx, tenantID); err == nil && status != nil && status.AllowExternalProviders {
		return true, ""
	}
	return false, message
}

func canViewExternalProvidersForRequest(ctx context.Context, accessCtrl *llmservice.TenantLLMAccessControl, tenantID string) bool {
	ok, _ := accessCtrl.CanAddExternalProvider(ctx, tenantID)
	if ok {
		return true
	}
	status, err := accessCtrl.RefreshAuthorizationStatus(ctx, tenantID)
	return err == nil && status != nil && status.AllowExternalProviders
}

func filterLLMProviderRegistryForRequest(r *http.Request, accessCtrl *llmservice.TenantLLMAccessControl, reg *im.LLMProviderRegistry) *im.LLMProviderRegistry {
	if reg == nil {
		return reg
	}
	tenantID := RequestTenantID(r)
	if tenantID == "" {
		tenantID = store.DefaultTenantID
	}
	if accessCtrl != nil {
		if canViewExternalProvidersForRequest(r.Context(), accessCtrl, store.NormalizeTenantID(tenantID)) {
			return reg
		}
	}
	filtered := *reg
	filtered.CurrentProviderID = ""
	filtered.Providers = nil
	return &filtered
}

func TestLLMProviderHandler(system store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		var req im.LLMProvider
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		if strings.TrimSpace(req.APIKey) == "" && strings.TrimSpace(req.ID) != "" {
			if reg, err := im.LoadLLMProviderRegistry(r.Context(), system); err == nil {
				if old := reg.FindProvider(req.ID); old != nil {
					req.APIKey = old.APIKey
				}
			}
		}
		if strings.TrimSpace(req.APIURL) == "" || strings.TrimSpace(req.APIKey) == "" || strings.TrimSpace(req.Model) == "" {
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "error": "provider missing api_url/api_key/model"})
			return
		}
		// The probe must use the same canonical overrides a save would store.
		// Otherwise a padded key or a protected name looks fine here and fails
		// on the next registry write, or the live request sends a different body.
		extra, priority, drop, normErr := llmpool.NormalizeMemberUpstreamOverrides(req.ExtraBody, req.ExtraBodyPriority, req.DropFields)
		if normErr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "error": normErr.Error()})
			return
		}
		cfg := corelib.MemberUpstreamOverrides(corelib.MaclawLLMConfig{
			URL:       req.APIURL,
			Key:       req.APIKey,
			Model:     req.Model,
			Protocol:  normalizeProviderProtocol(req.Protocol),
			WireAPI:   normalizeProviderWireAPI(req.WireAPI),
			AgentType: strings.TrimSpace(req.AgentType),
		}, extra, priority, drop)
		messages := []interface{}{map[string]string{"role": "user", "content": "Reply with exactly: pong"}}
		start := time.Now()
		resp, err := agent.DoSimpleLLMRequest(cfg, messages, http.DefaultClient, 12*time.Second)
		elapsed := time.Since(start)
		if err != nil {
			// Prefer the structured upstream reason (e.g. Bedrock's 400 message)
			// over the opaque "HTTP 400: body_len=N" error string.
			msg := corellm.UserFacingError(err)
			if strings.TrimSpace(msg) == "" {
				msg = err.Error()
			}
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "error": msg, "latency_ms": elapsed.Milliseconds()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "reply": resp.Content, "latency_ms": elapsed.Milliseconds()})
	}
}

func GenerateLLMProviderTestKeyHandler(identity *auth.IdentityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if identity == nil {
			writeError(w, http.StatusInternalServerError, "IDENTITY_SERVICE_UNAVAILABLE", "identity service unavailable")
			return
		}

		var req llmProviderTestKeyRequest
		if r.Body != nil {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
				return
			}
		}

		email := strings.TrimSpace(req.Email)
		if email == "" {
			admin := AdminFromContext(r.Context())
			if admin != nil {
				email = strings.TrimSpace(admin.Email)
			}
		}
		if email == "" {
			writeError(w, http.StatusBadRequest, "LLM_PROVIDER_TEST_KEY_EMAIL_REQUIRED", "email is required")
			return
		}
		// Keep the response identity aligned with the mailbox requested by the
		// administrator. The resolved user can be phone-first, in which case its
		// primary account value is an internal "phone:<number>" identifier.
		email = strings.ToLower(strings.TrimSpace(email))

		ctx := auth.WithTenant(r.Context(), RequestTenantID(r))
		user, err := identity.AdminConfirmLoginByEmail(ctx, email)
		if err != nil {
			if errors.Is(err, auth.ErrEmailDomainNotAllowed) {
				writeError(w, http.StatusForbidden, "EMAIL_DOMAIN_NOT_ALLOWED", err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_TEST_KEY_USER_FAILED", err.Error())
			return
		}
		token, err := identity.IssueViewerTokenForUser(ctx, user.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_TEST_KEY_ISSUE_FAILED", err.Error())
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"email":           email,
			"access_token":    token,
			"token_type":      "Bearer",
			"auth_header":     "Bearer " + token,
			"expires_in_days": 30,
		})
	}
}
func GetLLMServicesAdminHandler(system store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		reg, err := llmservice.LoadRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		if llmservice.EnsureSystemFreeServiceGroup(reg) {
			if saveErr := llmservice.SaveRegistry(r.Context(), system, reg); saveErr != nil {
				log.Printf("[llm-services] ensure system-free save failed: %v", saveErr)
			} else {
				invalidateLLMRuntimeCaches(system)
			}
		}
		providerReg, err := im.LoadLLMProviderRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_LOAD_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, toLLMServiceAdminResponse(r, reg, collectLLMServiceProviderReferenceIssues(reg, providerReg)))
	}
}

func UpdateLLMServicesAdminHandler(system store.SystemSettingsRepository, securitySvc *security.SecurityService, audits ...store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		audit := firstAdminAuditRepo(audits...)
		body, err := io.ReadAll(io.LimitReader(r.Body, 10<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		var raw map[string]json.RawMessage
		_ = json.Unmarshal(body, &raw)
		_, cardsProvided := raw["cards"]
		_, grantsProvided := raw["grants"]
		_, newUserBenefitModeProvided := raw["default_new_user_benefit_mode"]
		_, defaultModelRolesProvided := raw["default_model_roles"]
		_, billingTimezonesProvided := raw["user_billing_timezones"]

		var req llmservice.Registry
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		oldReg, err := llmservice.LoadRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		if !cardsProvided && oldReg != nil {
			req.Cards = append([]llmservice.RechargeCard(nil), oldReg.Cards...)
		} else {
			for i := range req.Cards {
				req.Cards[i].CodeHash = ""
			}
			preserveCardHashes(&req, oldReg)
		}
		if !grantsProvided && oldReg != nil {
			req.Grants = append([]llmservice.Grant(nil), oldReg.Grants...)
		}
		// Reset vouchers, the billing ledger, and billing reservations are
		// managed exclusively through their dedicated audited endpoints. The
		// admin GET response omits them, so no legitimate save payload carries
		// them: accept-what-was-sent would let a client mint vouchers or erase
		// append-only settlement evidence, and omit-loses would wipe the same
		// fields. Always restore the stored state regardless of the body.
		if oldReg != nil {
			req.ResetVouchers = append([]llmservice.ResetVoucher(nil), oldReg.ResetVouchers...)
			req.BillingLedger = append([]llmservice.BillingLedgerEntry(nil), oldReg.BillingLedger...)
			req.BillingReservations = append([]llmservice.BillingReservation(nil), oldReg.BillingReservations...)
			// Per-account billing timezones are written by the dedicated
			// user-side timezone endpoint; restore them unless the payload
			// explicitly carries the map.
			if !billingTimezonesProvided {
				req.UserBillingTimezones = oldReg.UserBillingTimezones
			}
		}
		// Older admin clients send a complete registry without the new benefit
		// mode field. Preserve the tenant's active programme in that case rather
		// than silently reverting a limit-card tenant to Credits.
		if !newUserBenefitModeProvided && oldReg != nil {
			req.DefaultNewUserBenefitMode = oldReg.NewUserBenefitMode()
		}
		// Older admin clients save the registry without role pins. Keep the
		// tenant defaults and any per-user pins those payloads omit.
		llmservice.PreserveOmittedDefaultModelRoles(&req, oldReg, defaultModelRolesProvided)
		llmservice.PreserveOmittedUserModelRoles(&req, oldReg, userBindingModelRolesProvided(raw))
		// system-free is reserved: cannot delete; access_policy forced free;
		// SystemDefaultServiceGroupID always pinned to system-free.
		llmservice.ProtectSystemFreeOnSave(&req, oldReg)
		req.Normalize()
		// Cascade-clean orphaned references: when a service group definition is removed,
		// automatically purge all bindings/grants/cards that still reference it.
		// This prevents "ghost references" that silently fail at runtime.
		req.PurgeOrphanedServiceGroupReferences()
		// Protect again after purge in case cascade logic touched system-free refs.
		llmservice.ProtectSystemFreeOnSave(&req, oldReg)
		req.Normalize()
		providerReg, err := im.LoadLLMProviderRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_LOAD_FAILED", err.Error())
			return
		}
		if issues := collectLLMServiceProviderReferenceIssues(&req, providerReg); len(issues) > 0 {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_PROVIDER_NOT_FOUND", strings.Join(issues, "; "))
			return
		}
		if issues := validateLLMServiceGroupReferences(&req); len(issues) > 0 {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_GROUP_NOT_FOUND", strings.Join(issues, "; "))
			return
		}
		if issues := validateNewUserLimitCardServiceGroups(&req); len(issues) > 0 {
			writeError(w, http.StatusBadRequest, "LLM_NEW_USER_LIMIT_CARD_GROUP_INVALID", strings.Join(issues, "; "))
			return
		}
		if err := req.ValidateDynamicGroups(); err != nil {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_GROUP_INVALID", err.Error())
			return
		}
		knownSecurityGroups, err := collectSecurityGroupIDs(security.WithTenant(r.Context(), RequestTenantID(r)), securitySvc)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "SECURITY_GROUP_LOAD_FAILED", err.Error())
			return
		}
		if issues := validateLLMServiceSecurityGroupReferences(&req, knownSecurityGroups); len(issues) > 0 {
			writeError(w, http.StatusBadRequest, "LLM_SECURITY_GROUP_NOT_FOUND", strings.Join(issues, "; "))
			return
		}
		if err := llmservice.SaveRegistry(r.Context(), system, &req); err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_SAVE_FAILED", err.Error())
			return
		}
		writeLLMServiceBindingAudit(r.Context(), audit, adminAuditUserID(r), oldReg, &req)
		invalidateLLMRuntimeCaches(system)
		writeJSON(w, http.StatusOK, toLLMServiceAdminResponse(r, &req, nil))
	}
}

// userBindingModelRolesProvided reports, per binding object, whether the
// admin payload included model_roles. A missing user_bindings field returns
// nil so the stored bindings are left to the existing omit behavior.
func userBindingModelRolesProvided(raw map[string]json.RawMessage) []bool {
	if raw == nil {
		return nil
	}
	bindingsRaw, ok := raw["user_bindings"]
	if !ok || len(bindingsRaw) == 0 {
		return nil
	}
	var rawBindings []map[string]json.RawMessage
	if err := json.Unmarshal(bindingsRaw, &rawBindings); err != nil {
		return nil
	}
	flags := make([]bool, len(rawBindings))
	for i, item := range rawBindings {
		if item == nil {
			continue
		}
		_, flags[i] = item["model_roles"]
	}
	return flags
}

// ResetLLMServiceNewUserLimitUsageHandler restores the configured five-hour
// and daily allowance for every user's new-user limit-card grant.
func ResetLLMServiceNewUserLimitUsageHandler(system store.SystemSettingsRepository, audits ...store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		reg, err := llmservice.LoadRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		resetCount := llmservice.ResetNewUserLimitCardUsage(reg, time.Now().UTC())
		if resetCount > 0 {
			if err := llmservice.SaveRegistry(r.Context(), system, reg); err != nil {
				writeError(w, http.StatusInternalServerError, "LLM_SERVICE_RESET_SAVE_FAILED", err.Error())
				return
			}
			invalidateLLMRuntimeCaches(system)
		}
		if resetCount > 0 {
			writeLLMServiceCardAdminAudit(r.Context(), firstAdminAuditRepo(audits...), RequestTenantID(r), "llm.new_user_limit_card.reset", map[string]any{"reset_grants": resetCount})
		}
		writeJSON(w, http.StatusOK, map[string]any{"reset_grants": resetCount})
	}
}

func writeLLMServiceBindingAudit(ctx context.Context, audit store.AdminAuditRepository, adminUserID string, oldReg, nextReg *llmservice.Registry) {
	oldSnapshot := buildLLMServiceBindingAuditSnapshot(oldReg)
	nextSnapshot := buildLLMServiceBindingAuditSnapshot(nextReg)
	if reflect.DeepEqual(oldSnapshot, nextSnapshot) {
		return
	}
	writeAdminAuditLog(ctx, audit, adminUserID, "llm.service_bindings.update", map[string]any{"old": oldSnapshot, "new": nextSnapshot})
}

type llmServiceBindingAuditSnapshot struct {
	GlobalServiceGroupIDs       []string                      `json:"global_service_group_ids"`
	SystemDefaultServiceGroupID string                        `json:"system_default_service_group_id,omitempty"`
	DefaultNewUserServiceGroups []string                      `json:"default_new_user_service_groups"`
	DefaultNewUserBenefitMode   string                        `json:"default_new_user_benefit_mode"`
	DefaultModelRoles           llmservice.ModelRoles         `json:"default_model_roles,omitempty"`
	GroupBindings               []llmServiceBindingAuditGroup `json:"group_bindings"`
	UserBindings                []llmServiceBindingAuditUser  `json:"user_bindings"`
}

type llmServiceBindingAuditGroup struct {
	GroupID         string   `json:"group_id"`
	ServiceGroupIDs []string `json:"service_group_ids"`
}

type llmServiceBindingAuditUser struct {
	Email           string                `json:"email"`
	ServiceGroupIDs []string              `json:"service_group_ids"`
	ModelRoles      llmservice.ModelRoles `json:"model_roles,omitempty"`
}

func cloneLLMServiceRegistryForAudit(reg *llmservice.Registry) llmservice.Registry {
	if reg == nil {
		return llmservice.Registry{}
	}
	data, err := json.Marshal(reg)
	if err != nil {
		return *reg
	}
	var clone llmservice.Registry
	if err := json.Unmarshal(data, &clone); err != nil {
		return *reg
	}
	return clone
}

func buildLLMServiceBindingAuditSnapshot(reg *llmservice.Registry) llmServiceBindingAuditSnapshot {
	clone := cloneLLMServiceRegistryForAudit(reg)
	clone.Normalize()
	snapshot := llmServiceBindingAuditSnapshot{
		GlobalServiceGroupIDs:       append([]string(nil), clone.GlobalServiceGroupIDs...),
		SystemDefaultServiceGroupID: clone.SystemDefaultServiceGroupID,
		DefaultNewUserServiceGroups: append([]string(nil), clone.DefaultNewUserServiceGroups...),
		DefaultNewUserBenefitMode:   clone.NewUserBenefitMode(),
		DefaultModelRoles:           clone.DefaultModelRoles,
		GroupBindings:               make([]llmServiceBindingAuditGroup, 0, len(clone.GroupBindings)),
		UserBindings:                make([]llmServiceBindingAuditUser, 0, len(clone.UserBindings)),
	}
	for _, binding := range clone.GroupBindings {
		if strings.TrimSpace(binding.GroupID) == "" || len(binding.ServiceGroupIDs) == 0 {
			continue
		}
		snapshot.GroupBindings = append(snapshot.GroupBindings, llmServiceBindingAuditGroup{GroupID: binding.GroupID, ServiceGroupIDs: append([]string(nil), binding.ServiceGroupIDs...)})
	}
	for _, binding := range clone.UserBindings {
		if strings.TrimSpace(binding.Email) == "" {
			continue
		}
		if len(binding.ServiceGroupIDs) == 0 && binding.ModelRoles == (llmservice.ModelRoles{}) {
			continue
		}
		snapshot.UserBindings = append(snapshot.UserBindings, llmServiceBindingAuditUser{
			Email:           binding.Email,
			ServiceGroupIDs: append([]string(nil), binding.ServiceGroupIDs...),
			ModelRoles:      binding.ModelRoles,
		})
	}
	sort.Slice(snapshot.GroupBindings, func(i, j int) bool { return snapshot.GroupBindings[i].GroupID < snapshot.GroupBindings[j].GroupID })
	sort.Slice(snapshot.UserBindings, func(i, j int) bool { return snapshot.UserBindings[i].Email < snapshot.UserBindings[j].Email })
	return snapshot
}

func CreateLLMServiceCardHandler(system store.SystemSettingsRepository, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		var req createLLMServiceCardRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		reg, err := llmservice.LoadRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		serviceGroupIDs := normalizeStringSlice(req.ServiceGroupIDs)
		if len(serviceGroupIDs) == 0 {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_GROUP_REQUIRED", "service_group_ids is required")
			return
		}
		count := req.Count
		if count <= 0 {
			count = 1
		}
		if count > 1000 {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_CARD_COUNT_INVALID", "count must be between 1 and 1000")
			return
		}
		for _, id := range serviceGroupIDs {
			if reg.FindModelServiceGroup(id) == nil {
				writeError(w, http.StatusBadRequest, "LLM_SERVICE_GROUP_NOT_FOUND", "unknown service group: "+id)
				return
			}
		}
		days := req.DurationDays
		if days <= 0 {
			days = 30
		}
		if !isAllowedLLMServiceCardDuration(days) {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_CARD_DURATION_INVALID", "duration_days must be one of: "+allowedLLMServiceCardDurationsLabel())
			return
		}
		credits := req.Credits
		if credits <= 0 {
			credits = defaultLLMServiceCardCredits(days)
		}
		periodLimits := llmservice.CreditPeriodLimits{
			FiveHour: req.FiveHourCredits,
			Daily:    req.DailyCredits,
			Weekly:   req.WeeklyCredits,
			Monthly:  req.MonthlyCredits,
		}
		periodLimits = sanitizeLLMServiceCardPeriodLimits(days, periodLimits)
		existingHashes := make(map[string]struct{}, len(reg.Cards)+count)
		for _, card := range reg.Cards {
			if hash := strings.TrimSpace(card.CodeHash); hash != "" {
				existingHashes[hash] = struct{}{}
			}
		}
		cards := make([]llmservice.RechargeCard, 0, count)
		issuedCodes := make([]string, 0, count)
		for len(cards) < count {
			code, err := llmservice.GenerateCardCode()
			if err != nil {
				writeError(w, http.StatusInternalServerError, "LLM_SERVICE_CARD_CREATE_FAILED", err.Error())
				return
			}
			if err := llmservice.ValidateCardCode(code); err != nil {
				writeError(w, http.StatusInternalServerError, "LLM_SERVICE_CARD_CREATE_FAILED", err.Error())
				return
			}
			hash := llmserviceHashCode(code)
			if _, exists := existingHashes[hash]; exists {
				continue
			}
			existingHashes[hash] = struct{}{}
			enc, err := llmservice.EncryptCardCode(code)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "LLM_SERVICE_CARD_CREATE_FAILED", "encrypt card code: "+err.Error())
				return
			}
			cards = append(cards, llmservice.RechargeCard{
				ID:              llmservice.NewID("card"),
				CodeHash:        hash,
				EncryptedCode:   enc,
				Label:           strings.TrimSpace(req.Label),
				ServiceGroupIDs: serviceGroupIDs,
				DurationDays:    days,
				Credits:         credits,
				PeriodLimits:    periodLimits,
				CreatedAt:       time.Now().UTC(),
			})
			issuedCodes = append(issuedCodes, code)
		}
		reg.Cards = append(reg.Cards, cards...)
		if err := llmservice.SaveRegistry(r.Context(), system, reg); err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_CARD_CREATE_FAILED", err.Error())
			return
		}
		invalidateLLMRuntimeCaches(system)
		writeLLMServiceCardAdminAudit(r.Context(), audit, RequestTenantID(r), "llm.service_card.create", map[string]any{
			"label":             strings.TrimSpace(req.Label),
			"service_group_ids": append([]string(nil), serviceGroupIDs...),
			"duration_days":     days,
			"credits":           credits,
			"period_limits":     periodLimits,
			"count":             len(cards),
			"created_ids":       collectRechargeCardIDs(cards),
		})
		cardResponses := make([]map[string]any, 0, len(cards))
		for i, card := range cards {
			cardResponses = append(cardResponses, map[string]any{
				"id":                card.ID,
				"label":             card.Label,
				"service_group_ids": card.ServiceGroupIDs,
				"duration_days":     card.DurationDays,
				"credits":           card.Credits,
				"period_limits":     card.PeriodLimits,
				"created_at":        card.CreatedAt,
				"code":              issuedCodes[i],
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"card":  cardResponses[0],
			"cards": cardResponses,
		})
	}
}

func ListLLMServiceCardsHandler(system store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		reg, err := loadCachedLLMServiceRegistryReadOnly(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		statusFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
		if statusFilter == "" {
			statusFilter = "all"
		}
		search := strings.TrimSpace(r.URL.Query().Get("search"))
		page := parsePositiveInt(r.URL.Query().Get("page"), 1)
		pageSize := parsePositiveInt(r.URL.Query().Get("page_size"), 20)
		if pageSize > 200 {
			pageSize = 200
		}
		cards := filterLLMServiceCards(reg.Cards, statusFilter, search)
		if cards == nil {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_CARD_STATUS_INVALID", "status must be one of: all, unused, redeemed")
			return
		}
		total := len(cards)
		totalPages := 1
		if total > 0 {
			totalPages = (total + pageSize - 1) / pageSize
		}
		if page > totalPages {
			page = totalPages
		}
		start := (page - 1) * pageSize
		if start > total {
			start = total
		}
		end := start + pageSize
		if end > total {
			end = total
		}
		items := make([]map[string]any, 0, end-start)
		for _, card := range cards[start:end] {
			item := map[string]any{
				"id":                card.ID,
				"label":             card.Label,
				"service_group_ids": card.ServiceGroupIDs,
				"duration_days":     card.DurationDays,
				"credits":           card.Credits,
				"period_limits":     card.PeriodLimits,
				"created_at":        card.CreatedAt,
				"redeemed_by_email": card.RedeemedByEmail,
				"redeemed_at":       card.RedeemedAt,
			}
			// Return decrypted code for unused cards so admin can view/copy.
			// Redeemed cards: code is no longer useful, still return for audit.
			if code := card.PlainCode(); code != "" {
				item["code"] = code
			}
			items = append(items, item)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items":     items,
			"total":     total,
			"page":      page,
			"page_size": pageSize,
		})
	}
}

func ExportSelectedLLMServiceCardsHandler(system store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		var req struct {
			IDs    []string `json:"ids"`
			Format string   `json:"format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		ids := normalizeStringSlice(req.IDs)
		if len(ids) == 0 {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_CARD_IDS_REQUIRED", "ids is required")
			return
		}
		format := strings.ToLower(strings.TrimSpace(req.Format))
		if format == "" {
			format = "txt"
		}
		reg, err := loadCachedLLMServiceRegistryReadOnly(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		lookup := map[string]llmservice.RechargeCard{}
		for _, card := range reg.Cards {
			id := strings.TrimSpace(card.ID)
			if id != "" {
				lookup[strings.ToLower(id)] = card
			}
		}
		cards := make([]llmservice.RechargeCard, 0, len(ids))
		for _, id := range ids {
			if card, ok := lookup[strings.ToLower(strings.TrimSpace(id))]; ok {
				cards = append(cards, card)
			}
		}
		if len(cards) == 0 {
			writeError(w, http.StatusNotFound, "LLM_SERVICE_CARD_NOT_FOUND", "no matching service cards found")
			return
		}
		writeLLMServiceCardsExport(w, cards, format, "llm_service_cards_selected")
	}
}

func ExportLLMServiceCardsHandler(system store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		reg, err := loadCachedLLMServiceRegistryReadOnly(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		statusFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
		if statusFilter == "" {
			statusFilter = "all"
		}
		format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
		if format == "" {
			format = "txt"
		}
		search := strings.TrimSpace(r.URL.Query().Get("search"))
		cards := filterLLMServiceCards(reg.Cards, statusFilter, search)
		if cards == nil {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_CARD_STATUS_INVALID", "status must be one of: all, unused, redeemed")
			return
		}
		writeLLMServiceCardsExport(w, cards, format, "llm_service_cards_"+statusFilter)
	}
}

func DeleteLLMServiceCardHandler(system store.SystemSettingsRepository, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_CARD_ID_REQUIRED", "id is required")
			return
		}
		reg, err := llmservice.LoadRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		card, idx := reg.FindCardByID(id)
		if card == nil || idx < 0 {
			writeError(w, http.StatusNotFound, "LLM_SERVICE_CARD_NOT_FOUND", "service card not found")
			return
		}
		reg.Cards = append(reg.Cards[:idx], reg.Cards[idx+1:]...)
		removedGrantIDs := removeLLMServiceGrantsByCardIDs(reg, []string{id})
		if err := llmservice.SaveRegistry(r.Context(), system, reg); err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_CARD_DELETE_FAILED", err.Error())
			return
		}
		invalidateLLMRuntimeCaches(system)
		writeLLMServiceCardAdminAudit(r.Context(), audit, RequestTenantID(r), "llm.service_card.delete", map[string]any{"card_id": id, "deleted_grant_ids": removedGrantIDs})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "deleted_grant_ids": removedGrantIDs})
	}
}

func DeleteLLMServiceCardsBatchHandler(system store.SystemSettingsRepository, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		var req struct {
			IDs []string `json:"ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		ids := normalizeStringSlice(req.IDs)
		if len(ids) == 0 {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_CARD_IDS_REQUIRED", "ids is required")
			return
		}
		reg, err := llmservice.LoadRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		removeSet := map[string]struct{}{}
		deleted := make([]string, 0, len(ids))
		skipped := make([]string, 0)
		for _, id := range ids {
			card, _ := reg.FindCardByID(id)
			if card == nil {
				skipped = append(skipped, id)
				continue
			}
			removeSet[strings.ToLower(strings.TrimSpace(id))] = struct{}{}
			deleted = append(deleted, id)
		}
		filtered := reg.Cards[:0]
		for _, card := range reg.Cards {
			if _, ok := removeSet[strings.ToLower(strings.TrimSpace(card.ID))]; ok {
				continue
			}
			filtered = append(filtered, card)
		}
		reg.Cards = filtered
		deletedGrantIDs := removeLLMServiceGrantsByCardIDs(reg, deleted)
		if err := llmservice.SaveRegistry(r.Context(), system, reg); err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_CARD_DELETE_FAILED", err.Error())
			return
		}
		invalidateLLMRuntimeCaches(system)
		writeLLMServiceCardAdminAudit(r.Context(), audit, RequestTenantID(r), "llm.service_card.delete_batch", map[string]any{
			"requested_ids":     append([]string(nil), ids...),
			"deleted_ids":       append([]string(nil), deleted...),
			"skipped_ids":       append([]string(nil), skipped...),
			"deleted_grant_ids": append([]string(nil), deletedGrantIDs...),
		})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted_ids": deleted, "skipped_ids": skipped})
	}
}

func DeleteLLMServiceGrantHandler(system store.SystemSettingsRepository, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		system := scopedSystemSettingsForRequest(r, system)
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_GRANT_ID_REQUIRED", "id is required")
			return
		}
		reg, err := llmservice.LoadRegistry(r.Context(), system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_LOAD_FAILED", err.Error())
			return
		}
		idx := findLLMServiceGrantIndex(reg, id)
		if idx < 0 {
			writeError(w, http.StatusNotFound, "LLM_SERVICE_GRANT_NOT_FOUND", "service grant not found")
			return
		}
		reg.Grants = append(reg.Grants[:idx], reg.Grants[idx+1:]...)
		if err := llmservice.SaveRegistry(r.Context(), system, reg); err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_GRANT_DELETE_FAILED", err.Error())
			return
		}
		invalidateLLMRuntimeCaches(system)
		writeLLMServiceCardAdminAudit(r.Context(), audit, RequestTenantID(r), "llm.service_grant.delete", map[string]any{"grant_id": id})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
	}
}

func findLLMServiceGrantIndex(reg *llmservice.Registry, id string) int {
	if reg == nil {
		return -1
	}
	needle := strings.ToLower(strings.TrimSpace(id))
	if needle == "" {
		return -1
	}
	for i := range reg.Grants {
		if strings.ToLower(strings.TrimSpace(reg.Grants[i].ID)) == needle {
			return i
		}
	}
	return -1
}

func removeLLMServiceGrantsByCardIDs(reg *llmservice.Registry, cardIDs []string) []string {
	if reg == nil || len(cardIDs) == 0 {
		return nil
	}
	removeSet := map[string]struct{}{}
	for _, id := range cardIDs {
		clean := strings.ToLower(strings.TrimSpace(id))
		if clean != "" {
			removeSet[clean] = struct{}{}
		}
	}
	if len(removeSet) == 0 {
		return nil
	}
	filtered := reg.Grants[:0]
	deleted := make([]string, 0)
	for _, grant := range reg.Grants {
		if _, ok := removeSet[strings.ToLower(strings.TrimSpace(grant.CardID))]; ok {
			if cleanID := strings.TrimSpace(grant.ID); cleanID != "" {
				deleted = append(deleted, cleanID)
			}
			continue
		}
		filtered = append(filtered, grant)
	}
	reg.Grants = filtered
	return deleted
}
func GetLLMServiceStatusHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, securitySvc *security.SecurityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(llmpool.RequestEncodingHeader, "gzip")
		principal, err := authenticateViewerRequest(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		system := scopedSystemSettingsForTenant(principal.TenantID, system)
		ctx := withLLMPromptCacheTenant(store.WithTenant(security.WithTenant(r.Context(), principal.TenantID), principal.TenantID), principal.TenantID)
		r = r.WithContext(ctx)
		// Use cached registry reads to avoid hitting the DB on every poll.
		// The 3s TTL cache is sufficient since registry changes are rare
		// (admin edits, redeem) while status polls are frequent (every few seconds per client).
		serviceReg, err := loadCachedLLMServiceRegistryForViewer(ctx, system, principal.UserID, principal.Email)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_STATUS_FAILED", err.Error())
			return
		}
		status, _, err := llmservice.ResolveStatusFromRegistryForUser(ctx, serviceReg, securitySvc, principal.UserID, principal.Email, externalLLMBaseURL(r))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_STATUS_FAILED", err.Error())
			return
		}
		providerReg, err := loadCachedLLMProviderRegistryReadOnly(ctx, system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_LOAD_FAILED", err.Error())
			return
		}
		status, filtered := filterAuthorizedModelsByProviderRegistry(status, status.AuthorizedModels, providerReg)
		if status != nil {
			status.InactiveReasons = explainFilteredServiceStatusIssues(status, filtered, providerReg)
			llmservice.PublishStatusCapabilityBands(status, serviceReg)
		}
		writeJSON(w, http.StatusOK, struct {
			*llmservice.ServiceStatus
			Checkin *hubCheckinInfo `json:"checkin,omitempty"`
		}{ServiceStatus: status, Checkin: checkinInfoForUser(ctx, system, serviceReg, principal.UserID, principal.Email)})
	}
}

func GetLLMServiceAccountHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, securitySvc *security.SecurityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(llmpool.RequestEncodingHeader, "gzip")
		principal, err := authenticateViewerRequest(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		system := scopedSystemSettingsForTenant(principal.TenantID, system)
		ctx := security.WithTenant(r.Context(), principal.TenantID)
		serviceReg, err := loadCachedLLMServiceRegistryForViewer(ctx, system, principal.UserID, principal.Email)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_STATUS_FAILED", err.Error())
			return
		}
		status, _, err := llmservice.ResolveStatusFromRegistryForUser(ctx, serviceReg, securitySvc, principal.UserID, principal.Email, externalLLMBaseURL(r))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_STATUS_FAILED", err.Error())
			return
		}
		providerReg, err := loadCachedLLMProviderRegistryReadOnly(ctx, system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_LOAD_FAILED", err.Error())
			return
		}
		status, filtered := filterAuthorizedModelsByProviderRegistry(status, status.AuthorizedModels, providerReg)
		if status != nil {
			status.InactiveReasons = explainFilteredServiceStatusIssues(status, filtered, providerReg)
			llmservice.PublishStatusCapabilityBands(status, serviceReg)
		}
		usage, err := llmUsageTotalsForUser(ctx, system, principal.Email)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_USAGE_REPORT_LOAD_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, llmServiceAccountResponse{Email: principal.Email, TenantID: principal.TenantID, Status: status, Usage: usage, Checkin: checkinInfoForUser(ctx, system, serviceReg, principal.UserID, principal.Email)})
	}
}

type setLLMServiceBillingTimezoneRequest struct {
	Timezone string `json:"timezone"`
}

type billingTimezoneUserRepository interface {
	SetBillingTimezoneIfUnset(ctx context.Context, tenantID, userID, timezone string) (string, error)
}

// SetLLMServiceBillingTimezoneHandler accepts the desktop's detected IANA
// timezone once, after viewer authentication. It deliberately never updates
// an already-bound value: timezone changes need a separate, delayed billing
// policy rather than an unaudited client request.
func SetLLMServiceBillingTimezoneHandler(identity *auth.IdentityService, system store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateViewerRequest(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		var req setLLMServiceBillingTimezoneRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		timezone := llmservice.NormalizeBillingTimezone(req.Timezone)
		if timezone == "" {
			writeError(w, http.StatusBadRequest, "INVALID_TIMEZONE", "timezone must be an IANA location, for example Asia/Shanghai")
			return
		}
		if users := identity.UsersRepo(); users != nil {
			if repo, ok := users.(billingTimezoneUserRepository); ok {
				stored, err := repo.SetBillingTimezoneIfUnset(r.Context(), principal.TenantID, principal.UserID, timezone)
				if err != nil {
					writeError(w, http.StatusInternalServerError, "USER_TIMEZONE_SAVE_FAILED", err.Error())
					return
				}
				if stored = llmservice.NormalizeBillingTimezone(stored); stored != "" {
					timezone = stored
				}
			}
		}
		effective, err := llmservice.SetUserBillingTimezone(
			security.WithTenant(r.Context(), principal.TenantID),
			scopedSystemSettingsForTenant(principal.TenantID, system),
			principal.Email,
			timezone,
		)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_TIMEZONE_SAVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"timezone": effective})
	}
}

func GetLLMServiceEntitlementDiagnosticHandler(system store.SystemSettingsRepository, securitySvc *security.SecurityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenantID := RequestTenantID(r)
		system := scopedSystemSettingsForRequest(r, system)
		ctx := security.WithTenant(r.Context(), tenantID)
		email := strings.TrimSpace(r.URL.Query().Get("email"))
		if email == "" {
			writeError(w, http.StatusBadRequest, "EMAIL_REQUIRED", "email is required")
			return
		}
		diagnostic, err := llmservice.ExplainEntitlementDiagnostic(ctx, system, securitySvc, email, externalLLMBaseURL(r))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_DIAGNOSTIC_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, diagnostic)
	}
}

func RedeemLLMServiceCardHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, securitySvc *security.SecurityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateViewerRequest(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		var req redeemLLMServiceCardRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
		system := scopedSystemSettingsForTenant(principal.TenantID, system)
		ctx := security.WithTenant(r.Context(), principal.TenantID)
		status, err := llmservice.RedeemCardForUserID(ctx, system, securitySvc, principal.UserID, principal.Email, req.Code, externalLLMBaseURL(r))
		if err != nil {
			writeError(w, http.StatusBadRequest, "LLM_SERVICE_REDEEM_FAILED", err.Error())
			return
		}
		invalidateLLMRuntimeCaches(system)
		providerReg, err := im.LoadLLMProviderRegistry(ctx, system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_LOAD_FAILED", err.Error())
			return
		}
		status, filtered := filterAuthorizedModelsByProviderRegistry(status, status.AuthorizedModels, providerReg)
		if status != nil {
			status.InactiveReasons = explainFilteredServiceStatusIssues(status, filtered, providerReg)
			if serviceReg, regErr := loadCachedLLMServiceRegistryReadOnly(ctx, system); regErr == nil {
				llmservice.PublishStatusCapabilityBands(status, serviceReg)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "service_status": status})
	}
}

func LLMV1ModelsHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, securitySvc *security.SecurityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateLLMEndpointRequest(r, identity, system)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		system := scopedSystemSettingsForTenant(principal.TenantID, system)
		ctx := withLLMEndpointPrincipalContext(security.WithTenant(r.Context(), principal.TenantID), principal)
		status, models, _, serviceReg, err := resolveAuthorizedModels(ctx, r, system, securitySvc, principal.UserID, principal.Email)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_STATUS_FAILED", err.Error())
			return
		}
		items := make([]map[string]any, 0, len(models))
		for _, m := range llmservice.PublicAuthorizedModels(models, serviceReg) {
			items = append(items, llmV1ModelObject(m))
		}
		llmservice.PublishStatusCapabilityBands(status, serviceReg)
		writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": items, "service_status": status})
	}
}

func LLMV1ModelHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, securitySvc *security.SecurityService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateLLMEndpointRequest(r, identity, system)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		system := scopedSystemSettingsForTenant(principal.TenantID, system)
		ctx := withLLMEndpointPrincipalContext(security.WithTenant(r.Context(), principal.TenantID), principal)
		_, models, _, serviceReg, err := resolveAuthorizedModels(ctx, r, system, securitySvc, principal.UserID, principal.Email)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_STATUS_FAILED", err.Error())
			return
		}
		requested := strings.TrimSpace(r.PathValue("model"))
		if m, ok := llmservice.FindPublicAuthorizedModel(models, serviceReg, requested); ok {
			writeJSON(w, http.StatusOK, llmV1ModelObject(m))
			return
		}
		writeError(w, http.StatusNotFound, "LLM_MODEL_NOT_FOUND", fmt.Sprintf("model %q is not authorized for this account", requested))
	}
}

func llmV1ModelObject(m llmservice.AuthorizedModel) map[string]any {
	return map[string]any{
		"id":                 m.Name,
		"object":             "model",
		"created":            int64(0),
		"owned_by":           "hub",
		"service_mode":       "hub",
		"provider_ids":       m.ProviderIDs,
		"capability_tags":    m.CapabilityTags,
		"priority":           m.Priority,
		"resolution_tier":    m.ResolutionTier,
		"credit_multiplier":  m.CreditMultiplier,
		"billing_multiplier": m.BillingMultiplier,
	}
}

func readLLMEndpointBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	bodyBytes, err := llmpool.ReadHTTPRequestBody(r, 10<<20)
	if err == nil {
		return bodyBytes, true
	}
	switch {
	case errors.Is(err, llmpool.ErrUnsupportedContentEncoding):
		writeError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_CONTENT_ENCODING", err.Error())
	case errors.Is(err, llmpool.ErrRequestBodyTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "REQUEST_BODY_TOO_LARGE", err.Error())
	default:
		writeError(w, http.StatusBadRequest, "INVALID_BODY", err.Error())
	}
	return nil, false
}

func LLMV1ChatCompletionsHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, securitySvc *security.SecurityService, promptCacheSources ...any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		startedAt := time.Now()
		requestID := newLLMEndpointRequestID()
		w.Header().Set("X-MaClaw-Request-ID", requestID)
		w.Header().Set(llmpool.RequestEncodingHeader, "gzip")
		principal, err := authenticateLLMEndpointRequest(r, identity, system)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method not allowed")
			return
		}
		system := scopedSystemSettingsForTenant(principal.TenantID, system)
		ctx := withLLMEndpointPrincipalContext(withClassHeadUser(withLLMBillingState(withLLMPromptCacheTenant(store.WithTenant(security.WithTenant(r.Context(), principal.TenantID), principal.TenantID), principal.TenantID), startedAt, requestID), firstNonEmpty(principal.UserID, principal.Email)), principal)
		ctx = attachSystemFreeBotBilling(ctx, r, principal, promptCacheSources)
		r = r.WithContext(ctx)
		providerReg, err := loadCachedLLMProviderRegistryReadOnly(ctx, system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_LOAD_FAILED", err.Error())
			return
		}
		// Rate-limit wait must happen BEFORE taking a downstream concurrency slot,
		// otherwise queued users pin gateway capacity for up to max_wait (30s).
		if result := globalLLMEndpointUserLimiter.acquireForRegistry(r.Context(), llmEndpointRateLimitBucket(principal), providerReg); !result.Allowed {
			writeLLMEndpointUserRateLimited(w, system, principal.Email, llmEndpointClientIP(r), requestID, startedAt, result, llmEndpointRateLimitLogMeta(principal, nil))
			return
		}
		downstreamSem, acquired := acquireLLMEndpointDownstreamSlot(r.Context(), principal.TenantID, providerReg)
		if !acquired {
			writeError(w, http.StatusServiceUnavailable, "LLM_ENDPOINT_CONCURRENCY_FULL", "llm endpoint is busy, please retry shortly")
			return
		}
		defer downstreamSem.Release()
		bodyBytes, ok := readLLMEndpointBody(w, r)
		if !ok {
			return
		}
		var body map[string]any
		clientIP := llmEndpointClientIP(r)
		requestBody := trimLLMEndpointAccessLogBodyBytes(bodyBytes)
		logStatusCode := http.StatusOK
		logErrorCode := ""
		logRequestedModel := ""
		logAuthorizedModel := ""
		logProviderID := ""
		logUsage := corelib.TokenUsageStat{}
		logFailureStage := ""
		logUpstreamStatus := 0
		logDeniedProviderID := ""
		logDeniedServiceGroupIDs := ""
		logCreditMultiplier := 0.0
		logCredits := 0.0
		logBillingRecorded := false
		defer func() {
			metadata := map[string]any{
				"request_id": requestID,
				"elapsed_ms": time.Since(startedAt).Milliseconds(),
			}
			if logFailureStage != "" {
				metadata["failure_stage"] = logFailureStage
			}
			if logUpstreamStatus > 0 {
				metadata["upstream_status"] = logUpstreamStatus
			}
			if logDeniedProviderID != "" {
				metadata["denied_provider_id"] = logDeniedProviderID
			}
			if logDeniedServiceGroupIDs != "" {
				metadata["denied_service_group_ids"] = logDeniedServiceGroupIDs
			}
			if provider := providerReg.FindProvider(logProviderID); provider != nil {
				metadata["upstream_api_url"] = strings.TrimSpace(provider.APIURL)
				metadata["upstream_host"] = llmEndpointUpstreamHost(provider.APIURL)
			} else if officialURL := maclawOfficialHubCenterURL(logProviderID); officialURL != "" {
				metadata["upstream_api_url"] = strings.TrimSpace(officialURL)
				metadata["upstream_host"] = llmEndpointUpstreamHost(officialURL)
			}
			attachLLMEndpointAPIKeyLogMeta(metadata, principal)
			enqueueLLMEndpointAccessLog(system, llmEndpointAccessLogEntry{
				Email:             principal.Email,
				ClientIP:          clientIP,
				RequestedModel:    logRequestedModel,
				AuthorizedModel:   logAuthorizedModel,
				ProviderID:        logProviderID,
				StatusCode:        logStatusCode,
				ErrorCode:         logErrorCode,
				InputTokens:       logUsage.InputTokens,
				OutputTokens:      logUsage.OutputTokens,
				TotalTokens:       logUsage.TotalTokens,
				CachedInputTokens: logUsage.CachedInputTokens,
				CacheWriteTokens:  logUsage.CacheWriteTokens,
				CacheUsageSource:  logUsage.CacheUsageSource,
				UsageAnomaly:      logUsage.UsageAnomaly,
				PricingSource:     logUsage.PricingSource,
				InputCostRMB:      logUsage.InputCostRMB,
				OutputCostRMB:     logUsage.OutputCostRMB,
				CacheReadCostRMB:  logUsage.CacheReadCostRMB,
				CacheWriteCostRMB: logUsage.CacheWriteCostRMB,
				TotalCostRMB:      logUsage.TotalCostRMB,
				CreditMultiplier:  logCreditMultiplier,
				Credits:           logCredits,
				BillingRecorded:   logBillingRecorded,
				RequestBytes:      len(bodyBytes),
				RequestBody:       requestBody,
				CreatedAt:         time.Now().UTC(),
				Metadata:          metadata,
			})
		}()
		writeLoggedError := func(status int, code, message string) {
			logStatusCode = status
			logErrorCode = code
			writeError(w, status, code, message)
		}
		writeLoggedErrorWithDiag := func(status int, code, message, stage string, upstreamStatus int) {
			logStatusCode = status
			logErrorCode = code
			logFailureStage = strings.TrimSpace(stage)
			if upstreamStatus > 0 {
				logUpstreamStatus = upstreamStatus
			}
			fields := llmEndpointDiagnosticFields(requestID, logFailureStage, logProviderID, logUpstreamStatus, status, startedAt, providerReg)
			if status == http.StatusServiceUnavailable || status == http.StatusBadGateway {
				// Backoff hint for temporary upstream unavailability: covers a
				// HubCenter pool's half-open probe window before the client
				// retries the official service.
				w.Header().Set("Retry-After", "15")
			}
			writeErrorWithFields(w, status, code, message, fields)
		}
		writeLoggedBillingDenied := func(status int, denial llmBillingDenial) {
			logStatusCode = status
			logErrorCode = denial.Code
			logFailureStage = llmBillingDenialFailureStage
			logDeniedProviderID = strings.TrimSpace(denial.ProviderID)
			logDeniedServiceGroupIDs = strings.Join(denial.ServiceGroupIDs, ",")
			fields := llmBillingDenialDiagnosticFields(denial, requestID)
			if denial.RetryAfterSeconds > 0 {
				w.Header().Set("Retry-After", strconv.FormatInt(denial.RetryAfterSeconds, 10))
			}
			writeErrorWithFields(w, status, denial.Code, denial.Message, fields)
		}
		if err := json.Unmarshal(bodyBytes, &body); err != nil {
			writeLoggedError(http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		logRequestedModel = llmEndpointRequestedModel(body)
		// Only an auxiliary call that explicitly opted in (布宝 replies,
		// desktop-bot readings) runs on the owner's own model when every role
		// is configured on one. A request without the opt-in keeps the service
		// route it selected, so "MaClaw 官方" is never rerouted.
		if decision := ownerRouteDecisionFor(ctx, r, principal); decision != nil {
			if decision.Unavailable {
				logProviderID = decision.ProviderID
				writeLoggedError(http.StatusForbidden, "LLM_OWNER_MODEL_UNAVAILABLE", "the model you configured for this role has no readable credential")
				return
			}
			respBody, usage, status, providerID, wroteStream, err := serveOwnerRouteLLMRequest(w, r, decision, body, logRequestedModel)
			if status <= 0 {
				status = http.StatusBadGateway
			}
			logStatusCode = status
			logProviderID = providerID
			logUsage = usage
			if status >= 400 && err == nil {
				if status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests {
					hubStatus, hubCode, detail := providerAuthOrRateError(status, providerID, respBody)
					writeLoggedErrorWithDiag(hubStatus, hubCode, detail, "upstream_provider", status)
					return
				}
				writeLoggedErrorWithDiag(status, "LLM_OWNER_MODEL_FAILED", ownerRouteUpstreamMessage(status, respBody), "upstream_provider", status)
				return
			}
			if err != nil {
				if wroteStream {
					logErrorCode = "LLM_STREAM_INTERRUPTED"
					return
				}
				writeLoggedErrorWithDiag(http.StatusBadGateway, "LLM_UPSTREAM_FAILED", llmUpstreamFailedMessage(err), "hub_to_upstream", status)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-MaClaw-Authorized-Model", decision.Model.Name)
			w.Header().Set("X-MaClaw-Upstream-Provider", providerID)
			w.WriteHeader(status)
			_, _ = w.Write(respBody)
			return
		}
		// Lost-response reconciliation runs in the background loop
		// (runOfficialBillingReconciliationLoop); it must not sit on the
		// admission path of a new request.
		var (
			models     []llmservice.AuthorizedModel
			serviceReg *llmservice.Registry
		)
		_, models, serviceReg, err = resolveAuthorizedModelsWithProviderRegistry(ctx, r, system, securitySvc, principal.UserID, principal.Email, providerReg)
		if err != nil {
			writeLoggedError(http.StatusInternalServerError, "LLM_SERVICE_STATUS_FAILED", err.Error())
			return
		}
		tokenBankPuller := tokenBankPullerFrom(promptCacheSources)
		billableModels, deniedByModel, firstDenial := filterAuthorizedModelsByBillingEligibility(ctx, serviceReg, providerReg, principal.UserID, principal.Email, body, models)
		if len(models) == 0 || (len(billableModels) == 0 && firstDenial.Code != "") {
			if freshProviderReg, freshModels, freshServiceReg, refreshErr := reloadAuthorizedModelsAfterEntitlementDenial(ctx, r, system, securitySvc, principal.UserID, principal.Email); refreshErr == nil {
				providerReg, models, serviceReg = freshProviderReg, freshModels, freshServiceReg
				billableModels, deniedByModel, firstDenial = filterAuthorizedModelsByBillingEligibility(ctx, serviceReg, providerReg, principal.UserID, principal.Email, body, models)
			}
		}
		billableModels, deniedByModel, firstDenial, serviceReg = coverFilteredModelsFromTokenBank(ctx, system, tokenBankPuller, principal.UserID, principal.Email, body, providerReg, models, serviceReg, billableModels, deniedByModel, firstDenial)
		authorizedModel, requestedModel, workloadDecision, err := resolveAuthorizedModel(r, body, billableModels, serviceReg)
		selectedModelDebug := explainModelSelection(body, billableModels, authorizedModel, workloadDecision, requestedModel)
		r = withOfficialRequestID(applyHubWorkloadSelection(w, r, body, authorizedModel, serviceReg, workloadDecision), requestID)
		ctx = r.Context()
		logRequestedModel = strings.TrimSpace(requestedModel)
		if authorizedModel != nil {
			logAuthorizedModel = strings.TrimSpace(authorizedModel.Name)
		}
		if err != nil {
			if denial, ok := billingDenialForRequestedModel(deniedByModel, requestedModel); ok && requestedModel != "" && !strings.EqualFold(requestedModel, "auto") && !strings.EqualFold(requestedModel, "default") {
				writeLoggedBillingDenied(llmBillingDenialHTTPStatus(denial), denial)
				return
			}
			if len(models) > 0 && len(billableModels) == 0 && firstDenial.Code != "" {
				writeLoggedBillingDenied(llmBillingDenialHTTPStatus(firstDenial), firstDenial)
				return
			}
			writeLoggedError(http.StatusForbidden, "LLM_MODEL_FORBIDDEN", err.Error())
			return
		}
		var admitDenial llmBillingDenial
		serviceReg, admitDenial, err = prepareAndReserveLLMPricing(ctx, system, providerReg, serviceReg, authorizedModel, body, principal.UserID, principal.Email, tokenBankPuller)
		if err != nil {
			if admitDenial.Code != "" {
				writeLoggedBillingDenied(llmBillingDenialHTTPStatus(admitDenial), admitDenial)
				return
			}
			writeLoggedError(http.StatusServiceUnavailable, "LLM_PRICING_QUOTE_INVALID", err.Error())
			return
		}
		// A successful upstream path marks settlement before returning. Every
		// other path (including provider failures and client cancellation before
		// a response) releases its conservative admission hold here.
		defer releaseUnsettledLLMBillingReservation(ctx, system)
		if err := markLLMBillingReservationSent(ctx, system); err != nil {
			writeLoggedError(http.StatusServiceUnavailable, "LLM_BILLING_RESERVATION_FAILED", "unable to record request billing dispatch")
			return
		}
		cacheCfg := loadCachedHubLLMPromptCacheConfig(ctx, system)
		applyHubLLMPromptCacheRuntimeConfig(firstPromptCacheSource(promptCacheSources), cacheCfg)
		if llmEndpointStreamRequested(body) {
			tail := &openAIStreamTail{}
			keepalive := newStreamKeepaliveSlot()
			streamReq := r.WithContext(withStreamKeepalive(withOpenAIStreamTail(ctx, tail), keepalive))
			var deducted *float64
			defer func() {
				// Join the comment writer before the held finish chunk. That
				// chunk is the next body write, and it shares the raw writer.
				keepalive.halt()
				flushOpenAIStreamTail(w, tail, deducted)
			}()
			statusCode, usedProviderID, chargedServiceGroupIDs, usageStat, wroteStream, err := streamAuthorizedModelRequest(w, streamReq, providerReg, authorizedModel, body, requestedModel, selectedModelDebug)
			logStatusCode = statusCode
			logProviderID = strings.TrimSpace(usedProviderID)
			logUpstreamStatus = statusCode
			logUsage = usageStat
			if err != nil {
				if wroteStream {
					logErrorCode = "LLM_STREAM_INTERRUPTED"
					// Still charge credits for tokens already streamed to the client.
					// Without this, users could disconnect mid-stream to avoid payment
					// while having received partial (but useful) LLM output.
					if usedProviderID != "" {
						logCredits, logCreditMultiplier = chargeLoggedLLMEndpointUsage(ctx, system, securitySvc, principal.UserID, principal.Email, usedProviderID, authorizedModel, providerReg, serviceReg, usageStat, chargedServiceGroupIDs)
						logUsage = authoritativeLLMUsageForAccessLog(ctx, usedProviderID, logUsage)
						logBillingRecorded = true
						deducted = officialSettledCreditsPtr(ctx, usedProviderID)
					}
					return
				}
				if queueErr, ok := err.(*providerConcurrencyError); ok {
					switch queueErr.Kind {
					case providerConcurrencyQueueFull:
						writeLoggedErrorWithDiag(http.StatusTooManyRequests, "LLM_PROVIDER_QUEUE_FULL", queueErr.Error(), "hub_provider_queue", 0)
					default:
						writeLoggedErrorWithDiag(http.StatusServiceUnavailable, "LLM_PROVIDER_QUEUE_TIMEOUT", queueErr.Error(), "hub_provider_queue", 0)
					}
					return
				}
				if resilienceErr, ok := err.(*providerResilienceError); ok {
					writeLoggedErrorWithDiag(http.StatusServiceUnavailable, "LLM_PROVIDER_CIRCUIT_OPEN", resilienceErr.Error(), "hub_provider_circuit", 0)
					return
				}
				if status, code, message, ok := llmEndpointUpstreamAuthOrRateError(statusCode, usedProviderID, err); ok {
					writeLoggedErrorWithDiag(status, code, message, "upstream_provider", statusCode)
					return
				}
				if statusCode >= 500 {
					status, code, detail := providerUnavailableError(statusCode, usedProviderID, []byte(strings.TrimSpace(fmt.Sprint(err))))
					writeLoggedErrorWithDiag(status, code, detail, "upstream_provider", statusCode)
					return
				}
				writeLoggedErrorWithDiag(http.StatusBadGateway, "LLM_UPSTREAM_FAILED", llmUpstreamFailedMessage(err), "hub_to_upstream", statusCode)
				return
			}
			if statusCode < 400 && usedProviderID != "" {
				logCredits, logCreditMultiplier = chargeLoggedLLMEndpointUsage(ctx, system, securitySvc, principal.UserID, principal.Email, usedProviderID, authorizedModel, providerReg, serviceReg, usageStat, chargedServiceGroupIDs)
				logUsage = authoritativeLLMUsageForAccessLog(ctx, usedProviderID, logUsage)
				logBillingRecorded = true
				deducted = officialSettledCreditsPtr(ctx, usedProviderID)
			}
			return
		}
		respBody, statusCode, usedProviderID, chargedServiceGroupIDs, usageStat, localCacheHit, err := forwardAuthorizedModelRequestWithCache(r, providerReg, authorizedModel, body, requestedModel, firstPromptCacheSource(promptCacheSources), cacheCfg)
		logStatusCode = statusCode
		logProviderID = strings.TrimSpace(usedProviderID)
		logUpstreamStatus = statusCode
		logUsage = usageStat
		if localCacheHit {
			releaseKnownUnbilledLLMBillingReservation(ctx, system)
			logUsage.InputCostRMB = 0
			logUsage.OutputCostRMB = 0
			logUsage.TotalCostRMB = 0
			if usedProviderID != "" {
				logCreditMultiplier = resolveBillableCreditMultiplier(ctx, authorizedModel, usedProviderID, providerReg)
				logCredits = 0
				logBillingRecorded = true
				if IsMaClawProviderRequest(usedProviderID) {
					noteSettledDeductedCredits(ctx, 0)
				}
				if err == nil && statusCode < 400 {
					// A local full-response cache hit is free and has no real
					// upstream token usage, but it still belongs in Usage Stats
					// with a local_cache marker (design §2.2).
					recordLocalCacheHitLLMUsage(ctx, system, securitySvc, principal.UserID, principal.Email, usedProviderID, chargedServiceGroupIDs)
				}
			}
		}
		if err != nil {
			if queueErr, ok := err.(*providerConcurrencyError); ok {
				switch queueErr.Kind {
				case providerConcurrencyQueueFull:
					writeLoggedErrorWithDiag(http.StatusTooManyRequests, "LLM_PROVIDER_QUEUE_FULL", queueErr.Error(), "hub_provider_queue", 0)
				default:
					writeLoggedErrorWithDiag(http.StatusServiceUnavailable, "LLM_PROVIDER_QUEUE_TIMEOUT", queueErr.Error(), "hub_provider_queue", 0)
				}
				return
			}
			if resilienceErr, ok := err.(*providerResilienceError); ok {
				writeLoggedErrorWithDiag(http.StatusServiceUnavailable, "LLM_PROVIDER_CIRCUIT_OPEN", resilienceErr.Error(), "hub_provider_circuit", 0)
				return
			}
			if statusCode >= 400 {
				if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden || statusCode == http.StatusTooManyRequests {
					status, code, message := providerAuthOrRateError(statusCode, usedProviderID, respBody)
					writeLoggedErrorWithDiag(status, code, message, "upstream_provider", statusCode)
					return
				}
				if statusCode >= 500 {
					status, code, message := providerUnavailableError(statusCode, usedProviderID, respBody)
					writeLoggedErrorWithDiag(status, code, message, "upstream_provider", statusCode)
					return
				}
			}
			writeLoggedErrorWithDiag(http.StatusBadGateway, "LLM_UPSTREAM_FAILED", llmUpstreamFailedMessage(err), "hub_to_upstream", statusCode)
			return
		}
		if statusCode < 400 && usedProviderID != "" && !localCacheHit {
			logCredits, logCreditMultiplier = chargeLoggedLLMEndpointUsage(ctx, system, securitySvc, principal.UserID, principal.Email, usedProviderID, authorizedModel, providerReg, serviceReg, usageStat, chargedServiceGroupIDs)
			logUsage = authoritativeLLMUsageForAccessLog(ctx, usedProviderID, logUsage)
			logBillingRecorded = true
		}
		if statusCode < 400 {
			if deducted := officialSettledCreditsPtr(ctx, usedProviderID); deducted != nil {
				respBody = injectCreditsDeductedJSON(respBody, *deducted)
			}
		}
		if statusCode >= 400 {
			bodySnippet := string(respBody)
			if len(bodySnippet) > 500 {
				bodySnippet = bodySnippet[:500] + "..."
			}
			log.Printf("[LLM-V1] upstream error: status=%d provider=%s model=%s requested=%s body=%s", statusCode, usedProviderID, authorizedModel.Name, requestedModel, bodySnippet)
		}
		// Wrap upstream 401/403/429 so the client can distinguish "Hub auth failed"
		// from "upstream provider API key invalid". Without this, the client
		// sees a raw 401 and tells the user their own credentials are wrong.
		if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden || statusCode == http.StatusTooManyRequests {
			hubStatus, hubCode, detail := providerAuthOrRateError(statusCode, usedProviderID, respBody)
			writeLoggedErrorWithDiag(hubStatus, hubCode, detail, "upstream_provider", statusCode)
			return
		}
		if statusCode >= 500 {
			hubStatus, hubCode, detail := providerUnavailableError(statusCode, usedProviderID, respBody)
			writeLoggedErrorWithDiag(hubStatus, hubCode, detail, "upstream_provider", statusCode)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if authorizedModel != nil {
			w.Header().Set("X-MaClaw-Authorized-Model", authorizedModel.Name)
		}
		if usedProviderID != "" {
			attachResolvedProvider(selectedModelDebug, usedProviderID, authorizedModel)
			w.Header().Set("X-MaClaw-Upstream-Provider", usedProviderID)
		}
		if selectedModelDebug != nil {
			if selectedModelDebug.SelectionReason != "" {
				w.Header().Set("X-MaClaw-Model-Selection", selectedModelDebug.SelectionReason)
			}
			if len(selectedModelDebug.CapabilityNeeds) > 0 {
				w.Header().Set("X-MaClaw-Model-Needs", strings.Join(selectedModelDebug.CapabilityNeeds, ","))
			}
		}
		if localCacheHit {
			w.Header().Set("X-MaClaw-Local-Cache", "hit")
		}
		w.WriteHeader(statusCode)
		_, _ = w.Write(respBody)
	}
}

func LLMV1ResponsesHandler(identity *auth.IdentityService, system store.SystemSettingsRepository, securitySvc *security.SecurityService, promptCacheSources ...any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		startedAt := time.Now()
		requestID := newLLMEndpointRequestID()
		w.Header().Set("X-MaClaw-Request-ID", requestID)
		w.Header().Set(llmpool.RequestEncodingHeader, "gzip")
		var principal *auth.ViewerPrincipal
		var err error
		if forced := cloudAgentOwnerPrincipal(r); forced != nil {
			// The loopback cloud-agent route already resolved the owner.
			// Skip the viewer API key so this is the owner's account, not
			// the system LLM user.
			if forced.IsLLMEndpointAPIKey() || strings.TrimSpace(forced.UserID) == "" || strings.TrimSpace(forced.Email) == "" {
				writeError(w, http.StatusForbidden, "FORBIDDEN", "云端实例主人无效")
				return
			}
			principal = forced
		} else {
			principal, err = authenticateLLMEndpointRequest(r, identity, system)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
				return
			}
		}
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method not allowed")
			return
		}
		system := scopedSystemSettingsForTenant(principal.TenantID, system)
		ctx := withLLMEndpointPrincipalContext(withClassHeadUser(withLLMBillingState(withLLMPromptCacheTenant(store.WithTenant(security.WithTenant(r.Context(), principal.TenantID), principal.TenantID), principal.TenantID), startedAt, requestID), firstNonEmpty(principal.UserID, principal.Email)), principal)
		ctx = attachSystemFreeBotBilling(ctx, r, principal, promptCacheSources)
		r = r.WithContext(ctx)
		providerReg, err := loadCachedLLMProviderRegistryReadOnly(ctx, system)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_PROVIDER_LOAD_FAILED", err.Error())
			return
		}
		// Rate-limit wait before downstream slot — see chat/completions handler.
		if result := globalLLMEndpointUserLimiter.acquireForRegistry(r.Context(), llmEndpointRateLimitBucket(principal), providerReg); !result.Allowed {
			writeLLMEndpointUserRateLimited(w, system, principal.Email, llmEndpointClientIP(r), requestID, startedAt, result, llmEndpointRateLimitLogMeta(principal, map[string]any{"wire_api": "responses"}))
			return
		}
		downstreamSem, acquired := acquireLLMEndpointDownstreamSlot(r.Context(), principal.TenantID, providerReg)
		if !acquired {
			writeError(w, http.StatusServiceUnavailable, "LLM_ENDPOINT_CONCURRENCY_FULL", "llm endpoint is busy, please retry shortly")
			return
		}
		defer downstreamSem.Release()
		bodyBytes, ok := readLLMEndpointBody(w, r)
		if !ok {
			return
		}
		clientIP := llmEndpointClientIP(r)
		requestBody := trimLLMEndpointAccessLogBodyBytes(bodyBytes)
		logStatusCode := http.StatusOK
		logErrorCode := ""
		logRequestedModel := ""
		logAuthorizedModel := ""
		logProviderID := ""
		logUsage := corelib.TokenUsageStat{}
		logFailureStage := ""
		logUpstreamStatus := 0
		logDeniedProviderID := ""
		logDeniedServiceGroupIDs := ""
		logCreditMultiplier := 0.0
		logCredits := 0.0
		logBillingRecorded := false
		defer func() {
			metadata := map[string]any{
				"wire_api":   "responses",
				"request_id": requestID,
				"elapsed_ms": time.Since(startedAt).Milliseconds(),
			}
			if logFailureStage != "" {
				metadata["failure_stage"] = logFailureStage
			}
			if logUpstreamStatus > 0 {
				metadata["upstream_status"] = logUpstreamStatus
			}
			if logDeniedProviderID != "" {
				metadata["denied_provider_id"] = logDeniedProviderID
			}
			if logDeniedServiceGroupIDs != "" {
				metadata["denied_service_group_ids"] = logDeniedServiceGroupIDs
			}
			if provider := providerReg.FindProvider(logProviderID); provider != nil {
				metadata["upstream_api_url"] = strings.TrimSpace(provider.APIURL)
				metadata["upstream_host"] = llmEndpointUpstreamHost(provider.APIURL)
			} else if officialURL := maclawOfficialHubCenterURL(logProviderID); officialURL != "" {
				metadata["upstream_api_url"] = strings.TrimSpace(officialURL)
				metadata["upstream_host"] = llmEndpointUpstreamHost(officialURL)
			}
			attachLLMEndpointAPIKeyLogMeta(metadata, principal)
			enqueueLLMEndpointAccessLog(system, llmEndpointAccessLogEntry{
				Email:             principal.Email,
				ClientIP:          clientIP,
				RequestedModel:    logRequestedModel,
				AuthorizedModel:   logAuthorizedModel,
				ProviderID:        logProviderID,
				StatusCode:        logStatusCode,
				ErrorCode:         logErrorCode,
				InputTokens:       logUsage.InputTokens,
				OutputTokens:      logUsage.OutputTokens,
				TotalTokens:       logUsage.TotalTokens,
				CachedInputTokens: logUsage.CachedInputTokens,
				CacheWriteTokens:  logUsage.CacheWriteTokens,
				CacheUsageSource:  logUsage.CacheUsageSource,
				UsageAnomaly:      logUsage.UsageAnomaly,
				PricingSource:     logUsage.PricingSource,
				InputCostRMB:      logUsage.InputCostRMB,
				OutputCostRMB:     logUsage.OutputCostRMB,
				CacheReadCostRMB:  logUsage.CacheReadCostRMB,
				CacheWriteCostRMB: logUsage.CacheWriteCostRMB,
				TotalCostRMB:      logUsage.TotalCostRMB,
				CreditMultiplier:  logCreditMultiplier,
				Credits:           logCredits,
				BillingRecorded:   logBillingRecorded,
				RequestBytes:      len(bodyBytes),
				RequestBody:       requestBody,
				CreatedAt:         time.Now().UTC(),
				Metadata:          metadata,
			})
		}()
		writeLoggedError := func(status int, code, message string) {
			logStatusCode = status
			logErrorCode = code
			writeError(w, status, code, message)
		}
		writeLoggedErrorWithDiag := func(status int, code, message, stage string, upstreamStatus int) {
			logStatusCode = status
			logErrorCode = code
			logFailureStage = strings.TrimSpace(stage)
			if upstreamStatus > 0 {
				logUpstreamStatus = upstreamStatus
			}
			fields := llmEndpointDiagnosticFields(requestID, logFailureStage, logProviderID, logUpstreamStatus, status, startedAt, providerReg)
			fields["wire_api"] = "responses"
			if status == http.StatusServiceUnavailable || status == http.StatusBadGateway {
				w.Header().Set("Retry-After", "15")
			}
			writeErrorWithFields(w, status, code, message, fields)
		}
		writeLoggedBillingDenied := func(denial llmBillingDenial) {
			logStatusCode = llmBillingDenialHTTPStatus(denial)
			logErrorCode = denial.Code
			logFailureStage = llmBillingDenialFailureStage
			logDeniedProviderID = strings.TrimSpace(denial.ProviderID)
			logDeniedServiceGroupIDs = strings.Join(denial.ServiceGroupIDs, ",")
			writeLLMBillingDenied(w, denial, requestID)
		}
		var body map[string]any
		if err := json.Unmarshal(bodyBytes, &body); err != nil {
			writeLoggedError(http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		logRequestedModel = llmEndpointRequestedModel(body)
		// Only an auxiliary call that explicitly opted in (布宝 replies,
		// desktop-bot readings) runs on the owner's own model when every role
		// is configured on one. A request without the opt-in keeps the service
		// route it selected, so "MaClaw 官方" is never rerouted.
		if decision := ownerRouteDecisionFor(ctx, r, principal); decision != nil {
			if decision.Unavailable {
				logProviderID = decision.ProviderID
				writeLoggedError(http.StatusForbidden, "LLM_OWNER_MODEL_UNAVAILABLE", "the model you configured for this role has no readable credential")
				return
			}
			respBody, usage, status, providerID, wroteStream, err := serveOwnerRouteResponsesRequest(w, r, decision, body, logRequestedModel)
			if status <= 0 {
				status = http.StatusBadGateway
			}
			logStatusCode = status
			logProviderID = providerID
			logUsage = usage
			if status >= 400 && err == nil {
				if status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests {
					hubStatus, hubCode, detail := providerAuthOrRateError(status, providerID, respBody)
					writeLoggedErrorWithDiag(hubStatus, hubCode, detail, "upstream_provider", status)
					return
				}
				writeLoggedErrorWithDiag(status, "LLM_OWNER_MODEL_FAILED", ownerRouteUpstreamMessage(status, respBody), "upstream_provider", status)
				return
			}
			if err != nil {
				if wroteStream {
					logErrorCode = "LLM_STREAM_INTERRUPTED"
					return
				}
				writeLoggedErrorWithDiag(http.StatusBadGateway, "LLM_UPSTREAM_FAILED", llmUpstreamFailedMessage(err), "hub_to_upstream", status)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-MaClaw-Authorized-Model", decision.Model.Name)
			w.Header().Set("X-MaClaw-Upstream-Provider", providerID)
			w.WriteHeader(status)
			_, _ = w.Write(respBody)
			return
		}
		chatBody, responseModel, err := corelib.OpenAICompatResponsesRequestToChat(body)
		if err != nil {
			writeLoggedError(http.StatusBadRequest, "INVALID_RESPONSES_REQUEST", err.Error())
			return
		}
		// Lost-response reconciliation runs in the background loop
		// (runOfficialBillingReconciliationLoop); it must not sit on the
		// admission path of a new request.
		var (
			models     []llmservice.AuthorizedModel
			serviceReg *llmservice.Registry
		)
		_, models, serviceReg, err = resolveAuthorizedModelsWithProviderRegistry(ctx, r, system, securitySvc, principal.UserID, principal.Email, providerReg)
		if err != nil {
			writeLoggedError(http.StatusInternalServerError, "LLM_SERVICE_STATUS_FAILED", err.Error())
			return
		}
		tokenBankPuller := tokenBankPullerFrom(promptCacheSources)
		billableModels, deniedByModel, firstDenial := filterAuthorizedModelsByBillingEligibility(ctx, serviceReg, providerReg, principal.UserID, principal.Email, chatBody, models)
		if len(models) == 0 || (len(billableModels) == 0 && firstDenial.Code != "") {
			if freshProviderReg, freshModels, freshServiceReg, refreshErr := reloadAuthorizedModelsAfterEntitlementDenial(ctx, r, system, securitySvc, principal.UserID, principal.Email); refreshErr == nil {
				providerReg, models, serviceReg = freshProviderReg, freshModels, freshServiceReg
				billableModels, deniedByModel, firstDenial = filterAuthorizedModelsByBillingEligibility(ctx, serviceReg, providerReg, principal.UserID, principal.Email, chatBody, models)
			}
		}
		billableModels, deniedByModel, firstDenial, serviceReg = coverFilteredModelsFromTokenBank(ctx, system, tokenBankPuller, principal.UserID, principal.Email, chatBody, providerReg, models, serviceReg, billableModels, deniedByModel, firstDenial)
		authorizedModel, requestedModel, workloadDecision, err := resolveAuthorizedModel(r, chatBody, billableModels, serviceReg)
		selectedModelDebug := explainModelSelection(chatBody, billableModels, authorizedModel, workloadDecision, requestedModel)
		r = withOfficialRequestID(applyHubWorkloadSelection(w, r, chatBody, authorizedModel, serviceReg, workloadDecision), requestID)
		if body != nil && chatBody != nil {
			if model, ok := chatBody["model"].(string); ok && strings.TrimSpace(model) != "" {
				body["model"] = model
			}
		}
		ctx = r.Context()
		logRequestedModel = strings.TrimSpace(requestedModel)
		if authorizedModel != nil {
			logAuthorizedModel = strings.TrimSpace(authorizedModel.Name)
		}
		if err != nil {
			if denial, ok := billingDenialForRequestedModel(deniedByModel, requestedModel); ok && requestedModel != "" && !strings.EqualFold(requestedModel, "auto") && !strings.EqualFold(requestedModel, "default") {
				writeLoggedBillingDenied(denial)
				return
			}
			if len(models) > 0 && len(billableModels) == 0 && firstDenial.Code != "" {
				writeLoggedBillingDenied(firstDenial)
				return
			}
			writeLoggedError(http.StatusForbidden, "LLM_MODEL_FORBIDDEN", err.Error())
			return
		}
		var admitDenial llmBillingDenial
		serviceReg, admitDenial, err = prepareAndReserveLLMPricing(ctx, system, providerReg, serviceReg, authorizedModel, chatBody, principal.UserID, principal.Email, tokenBankPuller)
		if err != nil {
			if admitDenial.Code != "" {
				writeLoggedBillingDenied(admitDenial)
				return
			}
			writeLoggedError(http.StatusServiceUnavailable, "LLM_PRICING_QUOTE_INVALID", err.Error())
			return
		}
		defer releaseUnsettledLLMBillingReservation(ctx, system)
		if err := markLLMBillingReservationSent(ctx, system); err != nil {
			writeLoggedError(http.StatusServiceUnavailable, "LLM_BILLING_RESERVATION_FAILED", "unable to record request billing dispatch")
			return
		}
		if llmEndpointStreamRequested(body) {
			keepalive := newStreamKeepaliveSlot()
			streamReq := r.WithContext(withStreamKeepalive(ctx, keepalive))
			// The copy returns before the ledger write. Comments have to keep
			// flowing until that write finishes and this handler returns,
			// because the client is still blocked in Read waiting for EOF.
			defer keepalive.halt()
			statusCode, usedProviderID, chargedServiceGroupIDs, usageStat, wroteStream, err := streamAuthorizedResponsesRequest(w, streamReq, providerReg, authorizedModel, body, chatBody, requestedModel, responseModel, selectedModelDebug)
			logStatusCode = statusCode
			logProviderID = strings.TrimSpace(usedProviderID)
			logUpstreamStatus = statusCode
			logUsage = usageStat
			chargeStreamUsage := func() {
				if usedProviderID == "" {
					return
				}
				logCredits, logCreditMultiplier = chargeLoggedLLMEndpointUsage(ctx, system, securitySvc, principal.UserID, principal.Email, usedProviderID, authorizedModel, providerReg, serviceReg, usageStat, chargedServiceGroupIDs)
				logUsage = authoritativeLLMUsageForAccessLog(ctx, usedProviderID, logUsage)
				logBillingRecorded = true
			}
			if err != nil {
				if wroteStream {
					logErrorCode = "LLM_STREAM_INTERRUPTED"
					chargeStreamUsage()
					return
				}
				if queueErr, ok := err.(*providerConcurrencyError); ok {
					switch queueErr.Kind {
					case providerConcurrencyQueueFull:
						writeLoggedErrorWithDiag(http.StatusTooManyRequests, "LLM_PROVIDER_QUEUE_FULL", queueErr.Error(), "hub_provider_queue", 0)
					default:
						writeLoggedErrorWithDiag(http.StatusServiceUnavailable, "LLM_PROVIDER_QUEUE_TIMEOUT", queueErr.Error(), "hub_provider_queue", 0)
					}
					return
				}
				if resilienceErr, ok := err.(*providerResilienceError); ok {
					writeLoggedErrorWithDiag(http.StatusServiceUnavailable, "LLM_PROVIDER_CIRCUIT_OPEN", resilienceErr.Error(), "hub_provider_circuit", 0)
					return
				}
				if status, code, message, ok := llmEndpointUpstreamAuthOrRateError(statusCode, usedProviderID, err); ok {
					writeLoggedErrorWithDiag(status, code, message, "upstream_provider", statusCode)
					return
				}
				if statusCode >= 500 {
					status, code, detail := providerUnavailableError(statusCode, usedProviderID, []byte(strings.TrimSpace(fmt.Sprint(err))))
					writeLoggedErrorWithDiag(status, code, detail, "upstream_provider", statusCode)
					return
				}
				writeLoggedErrorWithDiag(http.StatusBadGateway, "LLM_UPSTREAM_FAILED", llmUpstreamFailedMessage(err), "hub_to_upstream", statusCode)
				return
			}
			if statusCode < 400 && usedProviderID != "" {
				chargeStreamUsage()
			}
			return
		}
		cacheCfg := loadCachedHubLLMPromptCacheConfig(ctx, system)
		applyHubLLMPromptCacheRuntimeConfig(firstPromptCacheSource(promptCacheSources), cacheCfg)
		respBody, statusCode, usedProviderID, chargedServiceGroupIDs, usageStat, localCacheHit, rawResponses, err := forwardAuthorizedResponsesRequestWithCache(r, providerReg, authorizedModel, body, chatBody, requestedModel, firstPromptCacheSource(promptCacheSources), cacheCfg)
		logStatusCode = statusCode
		logProviderID = strings.TrimSpace(usedProviderID)
		logUpstreamStatus = statusCode
		logUsage = usageStat
		if localCacheHit {
			releaseKnownUnbilledLLMBillingReservation(ctx, system)
			logUsage.InputCostRMB = 0
			logUsage.OutputCostRMB = 0
			logUsage.TotalCostRMB = 0
			if usedProviderID != "" {
				logCreditMultiplier = resolveBillableCreditMultiplier(ctx, authorizedModel, usedProviderID, providerReg)
				logCredits = 0
				logBillingRecorded = true
				if err == nil && statusCode < 400 {
					// A local full-response cache hit is free and has no real
					// upstream token usage, but it still belongs in Usage Stats
					// with a local_cache marker (design §2.2).
					recordLocalCacheHitLLMUsage(ctx, system, securitySvc, principal.UserID, principal.Email, usedProviderID, chargedServiceGroupIDs)
				}
			}
		}
		if err != nil {
			if queueErr, ok := err.(*providerConcurrencyError); ok {
				switch queueErr.Kind {
				case providerConcurrencyQueueFull:
					writeLoggedErrorWithDiag(http.StatusTooManyRequests, "LLM_PROVIDER_QUEUE_FULL", queueErr.Error(), "hub_provider_queue", 0)
				default:
					writeLoggedErrorWithDiag(http.StatusServiceUnavailable, "LLM_PROVIDER_QUEUE_TIMEOUT", queueErr.Error(), "hub_provider_queue", 0)
				}
				return
			}
			if resilienceErr, ok := err.(*providerResilienceError); ok {
				writeLoggedErrorWithDiag(http.StatusServiceUnavailable, "LLM_PROVIDER_CIRCUIT_OPEN", resilienceErr.Error(), "hub_provider_circuit", 0)
				return
			}
			if statusCode >= 400 {
				if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden || statusCode == http.StatusTooManyRequests {
					status, code, message := providerAuthOrRateError(statusCode, usedProviderID, respBody)
					writeLoggedErrorWithDiag(status, code, message, "upstream_provider", statusCode)
					return
				}
				if statusCode >= 500 {
					status, code, message := providerUnavailableError(statusCode, usedProviderID, respBody)
					writeLoggedErrorWithDiag(status, code, message, "upstream_provider", statusCode)
					return
				}
			}
			writeLoggedErrorWithDiag(http.StatusBadGateway, "LLM_UPSTREAM_FAILED", llmUpstreamFailedMessage(err), "hub_to_upstream", statusCode)
			return
		}
		if statusCode < 400 && usedProviderID != "" && !localCacheHit {
			logCredits, logCreditMultiplier = chargeLoggedLLMEndpointUsage(ctx, system, securitySvc, principal.UserID, principal.Email, usedProviderID, authorizedModel, providerReg, serviceReg, usageStat, chargedServiceGroupIDs)
			logUsage = authoritativeLLMUsageForAccessLog(ctx, usedProviderID, logUsage)
			logBillingRecorded = true
		}
		if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden || statusCode == http.StatusTooManyRequests {
			hubStatus, hubCode, detail := providerAuthOrRateError(statusCode, usedProviderID, respBody)
			writeLoggedErrorWithDiag(hubStatus, hubCode, detail, "upstream_provider", statusCode)
			return
		}
		if statusCode >= 500 {
			hubStatus, hubCode, detail := providerUnavailableError(statusCode, usedProviderID, respBody)
			writeLoggedErrorWithDiag(hubStatus, hubCode, detail, "upstream_provider", statusCode)
			return
		}
		if statusCode < 400 && !rawResponses {
			respBody, err = corelib.OpenAICompatChatResponseToResponses(respBody, responseModel)
			if err != nil {
				writeLoggedError(http.StatusBadGateway, "LLM_RESPONSES_CONVERT_FAILED", err.Error())
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if authorizedModel != nil {
			w.Header().Set("X-MaClaw-Authorized-Model", authorizedModel.Name)
		}
		if usedProviderID != "" {
			attachResolvedProvider(selectedModelDebug, usedProviderID, authorizedModel)
			w.Header().Set("X-MaClaw-Upstream-Provider", usedProviderID)
		}
		if selectedModelDebug != nil {
			if selectedModelDebug.SelectionReason != "" {
				w.Header().Set("X-MaClaw-Model-Selection", selectedModelDebug.SelectionReason)
			}
			if len(selectedModelDebug.CapabilityNeeds) > 0 {
				w.Header().Set("X-MaClaw-Model-Needs", strings.Join(selectedModelDebug.CapabilityNeeds, ","))
			}
		}
		if localCacheHit {
			w.Header().Set("X-MaClaw-Local-Cache", "hit")
		}
		w.WriteHeader(statusCode)
		_, _ = w.Write(respBody)
	}
}

// llmBillingDenialFailureStage names the stage a billing denial stopped at.
// The Hub's quota gate answers before an upstream is contacted, so this is the
// one stage marker that tells an operator the request never left the Hub.
const llmBillingDenialFailureStage = "billing_denial"

// llmBillingDenialDiagnosticFields names the route a billing denial stopped.
// The refusal carries no upstream status, so the denied route and the request
// id are the only attribution a client or an operator can use.
func llmBillingDenialDiagnosticFields(denial llmBillingDenial, requestID string) map[string]any {
	fields := llmBillingDenialFields(denial)
	if requestID != "" {
		fields["request_id"] = requestID
	}
	fields["failure_stage"] = llmBillingDenialFailureStage
	if denial.ProviderID != "" {
		fields["provider_id"] = denial.ProviderID
	}
	if len(denial.ServiceGroupIDs) > 0 {
		fields["service_group_ids"] = denial.ServiceGroupIDs
	}
	return fields
}

func writeLLMBillingDenied(w http.ResponseWriter, denial llmBillingDenial, requestID string) {
	fields := llmBillingDenialDiagnosticFields(denial, requestID)
	if denial.RetryAfterSeconds > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(denial.RetryAfterSeconds, 10))
	}
	writeErrorWithFields(w, llmBillingDenialHTTPStatus(denial), denial.Code, denial.Message, fields)
}

func forwardAuthorizedModelRequest(r *http.Request, reg *im.LLMProviderRegistry, model *llmservice.AuthorizedModel, body map[string]any, externalModel string) ([]byte, int, string, []string, error) {
	respBody, statusCode, providerID, serviceGroupIDs, _, _, err := forwardAuthorizedModelRequestWithCache(r, reg, model, body, externalModel, nil, defaultHubLLMPromptCacheConfig())
	return respBody, statusCode, providerID, serviceGroupIDs, err
}

func forwardAuthorizedResponsesRequestWithCache(r *http.Request, reg *im.LLMProviderRegistry, model *llmservice.AuthorizedModel, responsesBody map[string]any, chatBody map[string]any, externalModel string, promptCacheSource any, cacheCfg HubLLMPromptCacheConfig) ([]byte, int, string, []string, corelib.TokenUsageStat, bool, bool, error) {
	if model == nil {
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, false, fmt.Errorf("authorized model is required")
	}
	if reg == nil {
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, false, fmt.Errorf("provider registry is required")
	}
	// Fallback retries this function with the next tier. Cap that tier to the
	// ceiling admission fitted for it before copying the ceiling onto the
	// responses payload. The selected request is already at its own ceiling.
	applySelectedModelOutputCeiling(r.Context(), chatBody, model)
	capResponsesPayloadToAdmittedCeiling(responsesBody, chatBody)
	var lastErr error
	var lastBody []byte
	var lastStatus int
	var lastProviderID string
	request := r.Clone(r.Context())
	orderedProviders := orderAuthorizedProviders(chatBody, model, reg)
	for i, item := range orderedProviders {
		providerID := item.Route.ProviderID
		if shouldSkipFullAuthorizedProvider(orderedProviders, i, reg) {
			lastErr = fmt.Errorf("provider %q is at concurrency limit", providerID)
			lastProviderID = providerID
			continue
		}
		if IsMaClawProviderRequest(providerID) {
			singleProviderModel := llmservice.CloneAuthorizedModel(model)
			singleProviderModel.ProviderIDs = []string{providerID}
			respBody, statusCode, usedProviderID, serviceGroupIDs, usageStat, localCacheHit, err := forwardAuthorizedModelRequestWithCache(r, reg, singleProviderModel, chatBody, externalModel, promptCacheSource, cacheCfg)
			if err != nil {
				lastErr = err
				lastBody = respBody
				lastStatus = statusCode
				lastProviderID = firstNonEmptyString(usedProviderID, providerID)
				continue
			}
			if shouldTryNextProviderStatusForProvider(usedProviderID, statusCode) {
				lastBody = respBody
				lastStatus = statusCode
				lastProviderID = usedProviderID
				lastErr = fmt.Errorf("provider %q returned http %d", usedProviderID, statusCode)
				continue
			}
			return respBody, statusCode, usedProviderID, serviceGroupIDs, usageStat, localCacheHit, false, nil
		}
		provider := reg.FindProvider(providerID)
		if provider == nil {
			lastErr = fmt.Errorf("provider %q not configured", providerID)
			continue
		}
		if normalizeProviderProtocol(provider.Protocol) != "openai" || normalizeProviderWireAPI(provider.WireAPI) != "responses" {
			singleProviderModel := llmservice.CloneAuthorizedModel(model)
			singleProviderModel.ProviderIDs = []string{providerID}
			respBody, statusCode, usedProviderID, serviceGroupIDs, usageStat, localCacheHit, err := forwardAuthorizedModelRequestWithCache(r, reg, singleProviderModel, chatBody, externalModel, promptCacheSource, cacheCfg)
			if err != nil {
				lastErr = err
				lastBody = respBody
				lastStatus = statusCode
				lastProviderID = firstNonEmptyString(usedProviderID, providerID)
				continue
			}
			if shouldTryNextProviderStatusForProvider(usedProviderID, statusCode) {
				lastBody = respBody
				lastStatus = statusCode
				lastProviderID = usedProviderID
				lastErr = fmt.Errorf("provider %q returned http %d", usedProviderID, statusCode)
				continue
			}
			return respBody, statusCode, usedProviderID, serviceGroupIDs, usageStat, localCacheHit, false, nil
		}
		if gateErr := globalProviderResilience.beforeAttempt(provider); gateErr != nil {
			lastErr = gateErr
			lastProviderID = provider.ID
			continue
		}
		respBody, statusCode, err := forwardRawResponsesRequest(request, provider, responsesBody)
		if shouldCountProviderFailure(statusCode, err) {
			globalProviderResilience.recordFailure(provider)
		} else {
			globalProviderResilience.recordSuccess(provider.ID)
		}
		if err != nil {
			lastErr = err
			lastBody = respBody
			lastStatus = statusCode
			lastProviderID = provider.ID
			continue
		}
		if statusCode >= 500 || statusCode == http.StatusNotFound || statusCode == http.StatusUnprocessableEntity ||
			statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden ||
			statusCode == http.StatusTooManyRequests {
			lastBody = respBody
			lastStatus = statusCode
			lastProviderID = provider.ID
			lastErr = fmt.Errorf("provider %q returned http %d", provider.ID, statusCode)
			log.Printf("[LLM-V1] provider %q returned %d for responses, trying next provider", provider.ID, statusCode)
			continue
		}
		usageStat := applyProviderUsageCost(parseUsageStats(respBody), provider)
		serviceGroupIDs := llmservice.ChargedServiceGroupIDs(model, provider.ID)
		return respBody, statusCode, provider.ID, serviceGroupIDs, usageStat, false, true, nil
	}
	if fb, fallbackChat := availabilityFallbackAttempt(model, chatBody, lastStatus, lastErr); fb != nil {
		fallbackResponses := rewriteAvailabilityFallbackModel(responsesBody, fb.Name)
		_, r = bindAvailabilityFallbackMeta(r.Context(), r, fb.Name)
		return forwardAuthorizedResponsesRequestWithCache(r, reg, fb, fallbackResponses, fallbackChat, fb.Name, promptCacheSource, cacheCfg)
	}
	if lastBody != nil && lastStatus > 0 {
		return lastBody, lastStatus, lastProviderID, nil, corelib.TokenUsageStat{}, false, true, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no authorized providers available for model %q", model.Name)
	}
	return lastBody, lastStatus, lastProviderID, nil, corelib.TokenUsageStat{}, false, false, lastErr
}

func streamAuthorizedResponsesRequest(w http.ResponseWriter, r *http.Request, reg *im.LLMProviderRegistry, model *llmservice.AuthorizedModel, responsesBody map[string]any, chatBody map[string]any, externalModel string, responseModel string, selectedModelDebug *llmservice.ModelSelectionDebug) (int, string, []string, corelib.TokenUsageStat, bool, error) {
	if model == nil {
		return 0, "", nil, corelib.TokenUsageStat{}, false, fmt.Errorf("authorized model is required")
	}
	if reg == nil {
		return 0, "", nil, corelib.TokenUsageStat{}, false, fmt.Errorf("provider registry is required")
	}
	applySelectedModelOutputCeiling(r.Context(), chatBody, model)
	capResponsesPayloadToAdmittedCeiling(responsesBody, chatBody)
	request := r.Clone(r.Context())
	var lastErr error
	var lastProviderID string
	var lastStatus int
	// Same rule as chat streaming: the never-sent proof is recorded once, after
	// every provider and availability fallback has failed locally.
	allProviderDispatchesProvenAbsent := true
	orderedProviders := orderAuthorizedResponsesStreamProviders(chatBody, model, reg)
	for i, item := range orderedProviders {
		providerID := item.Route.ProviderID
		if shouldSkipFullAuthorizedProvider(orderedProviders, i, reg) {
			lastErr = fmt.Errorf("provider %q is at concurrency limit", providerID)
			lastProviderID = providerID
			continue
		}
		if IsMaClawProviderRequest(providerID) {
			serviceGroupIDs := officialForwardServiceGroupIDs(model, providerID)
			chargedIDs := llmservice.ChargedServiceGroupIDs(model, providerID)
			resp, provenAbsent, err := openMaClawOfficialStreamRequest(request, rewriteOfficialForwardBody(chatBody, model, providerID), serviceGroupIDs)
			if err != nil {
				if !provenAbsent {
					noteOfficialDispatchObserved(r.Context())
					allProviderDispatchesProvenAbsent = false
				}
				lastErr = err
				lastProviderID = providerID
				continue
			}
			noteOfficialDispatchObserved(r.Context())
			allProviderDispatchesProvenAbsent = false
			statusCode := resp.StatusCode
			lastStatus = statusCode
			lastProviderID = providerID
			if shouldTryNextProviderStatusForProvider(providerID, statusCode) {
				bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				lastErr = fmt.Errorf("provider %q returned http %d: %s", providerID, statusCode, strings.TrimSpace(string(bodyBytes)))
				log.Printf("[LLM-V1] provider %q returned %d for responses stream, trying next provider", providerID, statusCode)
				continue
			}
			if isTerminalProviderStatus(providerID, statusCode) {
				bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				return statusCode, providerID, nil, corelib.TokenUsageStat{}, false, fmt.Errorf("%s", strings.TrimSpace(string(bodyBytes)))
			}
			provider := maclawOfficialStreamProvider()
			streamModel := strings.TrimSpace(responseModel)
			if streamModel == "" {
				streamModel = externalModel
			}
			usageStat, wroteStream, copyErr := writeOpenAIChatAsResponsesStreamResponse(w, resp, provider, model, streamModel, selectedModelDebug, streamKeepaliveFrom(request.Context()))
			_ = resp.Body.Close()
			if copyErr != nil {
				return statusCode, providerID, chargedIDs, usageStat, wroteStream, copyErr
			}
			return statusCode, providerID, chargedIDs, usageStat, wroteStream, nil
		}
		provider := reg.FindProvider(providerID)
		if provider == nil {
			lastErr = fmt.Errorf("provider %q not configured", providerID)
			continue
		}
		if gateErr := globalProviderResilience.beforeAttempt(provider); gateErr != nil {
			lastErr = gateErr
			lastProviderID = provider.ID
			continue
		}
		var resp *http.Response
		var release func()
		var err error
		protocol := normalizeProviderProtocol(provider.Protocol)
		wire := normalizeProviderWireAPI(provider.WireAPI)
		rawResponses := protocol == "openai" && wire == "responses"
		switch {
		case rawResponses:
			resp, release, err = openLLMRawResponsesStreamRequest(request, provider, responsesBody)
		case wire == "chat" && protocol == "openai":
			resp, release, err = openLLMStreamRequest(request, provider, chatBody)
		case wire == "chat" && protocol == "anthropic":
			// Anthropic upstreams are not streamed passthrough by the hub;
			// forward the non-stream request and synthesize the Responses SSE
			// stream locally (writeOpenAIChatAsResponsesStreamResponse does
			// this when the upstream body is JSON).
			resp, release, err = openLLMNonStreamSynthesizedResponse(request, provider, chatBody, externalModel)
		default:
			lastErr = fmt.Errorf("provider %q does not support responses streaming passthrough", provider.ID)
			lastProviderID = provider.ID
			continue
		}
		if err != nil {
			globalProviderResilience.recordFailure(provider)
			noteOfficialDispatchObserved(r.Context())
			allProviderDispatchesProvenAbsent = false
			lastErr = err
			lastProviderID = provider.ID
			continue
		}
		statusCode := resp.StatusCode
		lastStatus = statusCode
		lastProviderID = provider.ID
		noteOfficialDispatchObserved(r.Context())
		allProviderDispatchesProvenAbsent = false
		if shouldCountProviderFailure(statusCode, nil) {
			globalProviderResilience.recordFailure(provider)
		} else {
			globalProviderResilience.recordSuccess(provider.ID)
		}
		if statusCode >= 500 || statusCode == http.StatusNotFound || statusCode == http.StatusUnprocessableEntity ||
			statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden ||
			statusCode == http.StatusTooManyRequests {
			bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			release()
			lastErr = fmt.Errorf("provider %q returned http %d: %s", provider.ID, statusCode, strings.TrimSpace(string(bodyBytes)))
			log.Printf("[LLM-V1] provider %q returned %d for responses stream, trying next provider", provider.ID, statusCode)
			continue
		}
		var usageStat corelib.TokenUsageStat
		var wroteStream bool
		var copyErr error
		if rawResponses {
			usageStat, wroteStream, copyErr = writeRawResponsesStreamResponse(w, resp, provider, model, selectedModelDebug, streamKeepaliveFrom(request.Context()))
		} else {
			streamModel := strings.TrimSpace(responseModel)
			if streamModel == "" {
				streamModel = externalModel
			}
			usageStat, wroteStream, copyErr = writeOpenAIChatAsResponsesStreamResponse(w, resp, provider, model, streamModel, selectedModelDebug, streamKeepaliveFrom(request.Context()))
		}
		_ = resp.Body.Close()
		release()
		if copyErr != nil {
			return statusCode, provider.ID, llmservice.ChargedServiceGroupIDs(model, provider.ID), usageStat, wroteStream, copyErr
		}
		return statusCode, provider.ID, llmservice.ChargedServiceGroupIDs(model, provider.ID), usageStat, wroteStream, nil
	}
	if fb, fallbackChat := availabilityFallbackAttempt(model, chatBody, lastStatus, lastErr); fb != nil {
		fallbackResponses := rewriteAvailabilityFallbackModel(responsesBody, fb.Name)
		_, r = bindAvailabilityFallbackMeta(r.Context(), r, fb.Name)
		return streamAuthorizedResponsesRequest(w, r, reg, fb, fallbackResponses, fallbackChat, fb.Name, fb.Name, selectedModelDebug)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no authorized providers available for model %q", model.Name)
	}
	if allProviderDispatchesProvenAbsent {
		noteOfficialNoUpstreamDispatch(r.Context(), true)
	}
	return lastStatus, lastProviderID, nil, corelib.TokenUsageStat{}, false, lastErr
}

func openLLMRawResponsesStreamRequest(r *http.Request, p *im.LLMProvider, body map[string]any) (*http.Response, func(), error) {
	if p == nil {
		return nil, func() {}, fmt.Errorf("provider is required")
	}
	release, err := globalProviderConcurrency.acquire(r.Context(), p.ID, p.MaxConcurrency, p.MaxQueueWaiters, p.QueueTimeoutMS)
	if err != nil {
		return nil, func() {}, err
	}
	cfg := toCoreLLMEndpointProvider(p).MaclawLLMConfig()
	fwd := cloneLLMEndpointBody(body)
	if model := strings.TrimSpace(cfg.UpstreamModel()); model != "" {
		fwd["model"] = model
	}
	jsonBody, err := json.Marshal(fwd)
	if err != nil {
		release()
		return nil, func() {}, fmt.Errorf("marshal responses request: %w", err)
	}
	ctx := withHubOpenCodeSession(r, fwd)
	cfg = corelib.BindOpenCodeSessionID(ctx, cfg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hubOpenAIResponsesEndpoint(cfg.URL), bytes.NewReader(jsonBody))
	if err != nil {
		release()
		return nil, func() {}, fmt.Errorf("create responses request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Key != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Key)
	}
	req.Header.Set("User-Agent", cfg.UserAgent())
	corelib.SetCodeGenClientNameHeaderIfNeededWithName(req, cfg.UserAgent())
	corelib.ApplyOpenCodeSessionHeader(req, cfg)
	resp, err := llmProviderUpstreamStreamHTTPClient(cfg).Do(req)
	if err != nil {
		release()
		return nil, func() {}, err
	}
	return resp, release, nil
}

func cloneLLMEndpointBody(body map[string]any) map[string]any {
	out := make(map[string]any, len(body))
	for k, v := range body {
		out[k] = v
	}
	return out
}

func hubOpenAIResponsesEndpoint(baseURL string) string {
	trimmed := strings.TrimRight(baseURL, "/")
	if hubOpenAIEndpointHasVersionSuffix(trimmed) {
		return trimmed + "/responses"
	}
	return trimmed + "/v1/responses"
}

func hubOpenAIEndpointHasVersionSuffix(endpoint string) bool {
	lastSlash := strings.LastIndex(endpoint, "/")
	if lastSlash < 0 || lastSlash == len(endpoint)-1 {
		return false
	}
	segment := strings.ToLower(endpoint[lastSlash+1:])
	if len(segment) < 2 || segment[0] != 'v' {
		return false
	}
	for _, r := range segment[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func llmEndpointStreamRequested(body map[string]any) bool {
	stream, _ := body["stream"].(bool)
	return stream
}

func streamAuthorizedModelRequest(w http.ResponseWriter, r *http.Request, reg *im.LLMProviderRegistry, model *llmservice.AuthorizedModel, body map[string]any, externalModel string, selectedModelDebug *llmservice.ModelSelectionDebug) (int, string, []string, corelib.TokenUsageStat, bool, error) {
	if model == nil {
		return 0, "", nil, corelib.TokenUsageStat{}, false, fmt.Errorf("authorized model is required")
	}
	if reg == nil {
		return 0, "", nil, corelib.TokenUsageStat{}, false, fmt.Errorf("provider registry is required")
	}
	applySelectedModelOutputCeiling(r.Context(), body, model)
	request := r.Clone(r.Context())
	var lastErr error
	var lastProviderID string
	var lastStatus int
	// See the non-streaming path: sent billing reservations are releasable only
	// if every route failed before an HTTP dispatch could begin.
	allProviderDispatchesProvenAbsent := true
	orderedProviders := orderAuthorizedChatStreamProviders(body, model, reg)
	for i, item := range orderedProviders {
		providerID := item.Route.ProviderID
		if shouldSkipFullAuthorizedProvider(orderedProviders, i, reg) {
			lastErr = fmt.Errorf("provider %q is at concurrency limit", providerID)
			lastProviderID = providerID
			continue
		}
		if IsMaClawProviderRequest(providerID) {
			serviceGroupIDs := officialForwardServiceGroupIDs(model, providerID)
			chargedIDs := llmservice.ChargedServiceGroupIDs(model, providerID)
			attemptReq, guard := newStreamFirstTokenGuard(request, i < len(orderedProviders)-1)
			defer guard.cancel()
			resp, provenAbsent, err := openMaClawOfficialStreamRequest(attemptReq, rewriteOfficialForwardBody(body, model, providerID), serviceGroupIDs)
			if err == nil {
				err = guard.awaitFirstData(resp, providerID)
				if err != nil {
					resp = nil
				}
			}
			if err != nil {
				if !provenAbsent {
					noteOfficialDispatchObserved(r.Context())
					allProviderDispatchesProvenAbsent = false
				}
				lastErr = err
				lastProviderID = providerID
				continue
			}
			// Receiving any HTTP response means the request reached HubCenter.
			noteOfficialDispatchObserved(r.Context())
			allProviderDispatchesProvenAbsent = false
			statusCode := resp.StatusCode
			lastStatus = statusCode
			lastProviderID = providerID
			if shouldTryNextProviderStatusForProvider(providerID, statusCode) {
				bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				lastErr = fmt.Errorf("provider %q returned http %d: %s", providerID, statusCode, strings.TrimSpace(string(bodyBytes)))
				log.Printf("[LLM-V1] provider %q returned %d for stream, trying next provider", providerID, statusCode)
				continue
			}
			if isTerminalProviderStatus(providerID, statusCode) {
				bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				return statusCode, providerID, nil, corelib.TokenUsageStat{}, false, fmt.Errorf("%s", strings.TrimSpace(string(bodyBytes)))
			}
			provider := maclawOfficialStreamProvider()
			usageStat, wroteStream, copyErr := writeOpenAIStreamResponse(w, resp, provider, model, externalModel, selectedModelDebug, openAIStreamTailFrom(request.Context()), streamKeepaliveFrom(request.Context()))
			_ = resp.Body.Close()
			if copyErr != nil {
				return statusCode, providerID, chargedIDs, usageStat, wroteStream, copyErr
			}
			return statusCode, providerID, chargedIDs, usageStat, wroteStream, nil
		}
		provider := reg.FindProvider(providerID)
		if provider == nil {
			lastErr = fmt.Errorf("provider %q not configured", providerID)
			continue
		}
		protocol := normalizeProviderProtocol(provider.Protocol)
		wire := normalizeProviderWireAPI(provider.WireAPI)
		nativeStream := wire == "chat" && protocol == "openai"
		synthesizedStream := wire == "chat" && protocol == "anthropic"
		if !nativeStream && !synthesizedStream {
			lastErr = fmt.Errorf("provider %q does not support streaming passthrough", provider.ID)
			lastProviderID = provider.ID
			continue
		}
		if gateErr := globalProviderResilience.beforeAttempt(provider); gateErr != nil {
			lastErr = gateErr
			lastProviderID = provider.ID
			continue
		}
		noteOfficialDispatchObserved(r.Context())
		allProviderDispatchesProvenAbsent = false
		var resp *http.Response
		var release func()
		var err error
		if nativeStream {
			attemptReq, guard := newStreamFirstTokenGuard(request, i < len(orderedProviders)-1)
			defer guard.cancel()
			resp, release, err = openLLMStreamRequest(attemptReq, provider, body)
			if err == nil {
				if waitErr := guard.awaitFirstData(resp, provider.ID); waitErr != nil {
					release()
					resp, err = nil, waitErr
				}
			}
		} else {
			resp, release, err = openLLMNonStreamSynthesizedResponse(request, provider, body, externalModel)
		}
		if err != nil {
			globalProviderResilience.recordFailure(provider)
			lastErr = err
			lastProviderID = provider.ID
			continue
		}
		statusCode := resp.StatusCode
		lastStatus = statusCode
		lastProviderID = provider.ID
		if shouldCountProviderFailure(statusCode, nil) {
			globalProviderResilience.recordFailure(provider)
		} else {
			globalProviderResilience.recordSuccess(provider.ID)
		}
		if statusCode >= 500 || statusCode == http.StatusNotFound || statusCode == http.StatusUnprocessableEntity ||
			statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden ||
			statusCode == http.StatusTooManyRequests {
			bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			release()
			lastErr = fmt.Errorf("provider %q returned http %d: %s", provider.ID, statusCode, strings.TrimSpace(string(bodyBytes)))
			log.Printf("[LLM-V1] provider %q returned %d for stream, trying next provider", provider.ID, statusCode)
			continue
		}
		usageStat, wroteStream, copyErr := writeOpenAIStreamResponse(w, resp, provider, model, externalModel, selectedModelDebug, nil, streamKeepaliveFrom(request.Context()))
		_ = resp.Body.Close()
		release()
		if copyErr != nil {
			return statusCode, provider.ID, llmservice.ChargedServiceGroupIDs(model, provider.ID), usageStat, wroteStream, copyErr
		}
		return statusCode, provider.ID, llmservice.ChargedServiceGroupIDs(model, provider.ID), usageStat, wroteStream, nil
	}
	if fb, fallbackBody := availabilityFallbackAttempt(model, body, lastStatus, lastErr); fb != nil {
		_, r = bindAvailabilityFallbackMeta(r.Context(), r, fb.Name)
		return streamAuthorizedModelRequest(w, r, reg, fb, fallbackBody, fb.Name, selectedModelDebug)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no authorized providers available for model %q", model.Name)
	}
	if allProviderDispatchesProvenAbsent {
		noteOfficialNoUpstreamDispatch(r.Context(), true)
	}
	return lastStatus, lastProviderID, nil, corelib.TokenUsageStat{}, false, lastErr
}

// openMaClawOfficialStreamRequest forwards one official stream attempt.
// The bool is true only when this attempt failed before any HubCenter
// dispatch. The caller records that for the whole fallback chain. This
// function must not store the proof on the request: a later tier, or an
// earlier attempt, can still have left Hub.
func openMaClawOfficialStreamRequest(r *http.Request, body map[string]any, serviceGroupIDs []string) (*http.Response, bool, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, true, fmt.Errorf("marshal maclaw official stream request: %w", err)
	}
	forwardStream := func(candidate []byte, useAdmissionQuote bool) (*http.Response, error) {
		if quote, ok := snapshotOfficialForwardQuote(r.Context()); ok && useAdmissionQuote && officialAdmissionQuoteApplies(r.Context()) {
			return ForwardStreamViaMaClawWithExistingQuote(r.Context(), quote, candidate, store.TenantIDFromContext(r.Context()), serviceGroupIDs...)
		}
		if _, quotedAtAdmission := snapshotOfficialForwardQuote(r.Context()); !quotedAtAdmission {
			return ForwardStreamViaMaClaw(r.Context(), candidate, store.TenantIDFromContext(r.Context()), serviceGroupIDs...)
		}
		return ForwardStreamViaMaClawWithQuote(r.Context(), candidate, store.TenantIDFromContext(r.Context()), serviceGroupIDs...)
	}
	var resp *http.Response
	if _, quotedAtAdmission := snapshotOfficialForwardQuote(r.Context()); quotedAtAdmission && !officialAdmissionQuoteApplies(r.Context()) {
		quote, fitErr := refitOfficialFallbackBodyToHold(r.Context(), body, store.TenantIDFromContext(r.Context()), serviceGroupIDs)
		if fitErr != nil {
			if strings.Contains(fitErr.Error(), "quote HTTP 404") {
				resp, err = ForwardStreamViaMaClaw(r.Context(), payload, store.TenantIDFromContext(r.Context()), serviceGroupIDs...)
			} else {
				return nil, true, fitErr
			}
		} else {
			payload, err = json.Marshal(body)
			if err != nil {
				return nil, true, fmt.Errorf("marshal maclaw official stream request: %w", err)
			}
			rememberOfficialForwardQuoteForResolved(r.Context(), quote)
			resp, err = ForwardStreamViaMaClawWithExistingQuote(r.Context(), quote, payload, store.TenantIDFromContext(r.Context()), serviceGroupIDs...)
		}
	} else {
		resp, err = forwardStream(payload, true)
	}
	if err != nil {
		provenAbsent := false
		if _, ok := snapshotOfficialForwardQuote(r.Context()); ok {
			// ForwardStreamWithQuote only fails before dispatch for local quote or
			// credentials validation. Its transport errors remain ambiguous.
			if strings.Contains(err.Error(), "invalid or expired pricing quote") || strings.Contains(err.Error(), "hub not registered") {
				provenAbsent = true
			}
		}
		return nil, provenAbsent, err
	}
	if resp.Body == nil {
		resp.Body = http.NoBody
	}
	if resp.StatusCode != http.StatusBadRequest {
		return resp, false, nil
	}
	if retryBody, ok := maclawOfficialSanitizedRetryBody(body); ok {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		retryPayload, marshalErr := json.Marshal(retryBody)
		if marshalErr != nil {
			resp.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			return resp, false, nil
		}
		log.Printf("[LLM-V1] maclaw official returned 400 for stream; retrying with sanitized OpenAI-compatible body")
		retryResp, retryErr := forwardStream(retryPayload, false)
		if retryErr != nil {
			return nil, false, retryErr
		}
		if retryResp.Body == nil {
			retryResp.Body = http.NoBody
		}
		if retryResp.StatusCode != http.StatusBadRequest {
			return retryResp, false, nil
		}
		resp = retryResp
	}
	if retryBody, ok := maclawOfficialToollessRetryBody(body); ok {
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		retryPayload, marshalErr := json.Marshal(retryBody)
		if marshalErr != nil {
			resp.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			return resp, false, nil
		}
		log.Printf("[LLM-V1] maclaw official returned 400 for stream; retrying without tool schemas")
		retryResp, retryErr := forwardStream(retryPayload, false)
		if retryErr != nil {
			return nil, false, retryErr
		}
		if retryResp.Body == nil {
			retryResp.Body = http.NoBody
		}
		if retryResp.StatusCode != http.StatusBadRequest {
			return retryResp, false, nil
		}
		resp = retryResp
	}
	return resp, false, nil
}

func maclawOfficialStreamProvider() *im.LLMProvider {
	return &im.LLMProvider{
		ID:       llmservice.MaClawOfficialProviderID,
		Name:     llmservice.MaClawOfficialProviderName,
		Protocol: "openai",
		WireAPI:  "chat",
	}
}

// openLLMNonStreamSynthesizedResponse forwards a non-stream request to a
// provider the hub cannot stream passthrough (for example protocol=anthropic)
// and wraps the completed JSON answer in an *http.Response so the existing
// writeOpenAIStreamResponse / writeOpenAIChatAsResponsesStreamResponse paths
// can synthesize the SSE stream expected by the caller.
func openLLMNonStreamSynthesizedResponse(r *http.Request, p *im.LLMProvider, body map[string]any, externalModel string) (*http.Response, func(), error) {
	if p == nil {
		return nil, func() {}, fmt.Errorf("provider is required")
	}
	respBody, statusCode, err := forwardLLMRequest(r, p, body, externalModel)
	if err != nil {
		return nil, func() {}, err
	}
	return &http.Response{
		StatusCode: statusCode,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(respBody)),
		Request:    r,
	}, func() {}, nil
}

func openLLMStreamRequest(r *http.Request, p *im.LLMProvider, body map[string]any) (*http.Response, func(), error) {
	if p == nil {
		return nil, func() {}, fmt.Errorf("provider is required")
	}
	release, err := globalProviderConcurrency.acquire(r.Context(), p.ID, p.MaxConcurrency, p.MaxQueueWaiters, p.QueueTimeoutMS)
	if err != nil {
		return nil, func() {}, err
	}
	provider := toCoreLLMEndpointProvider(p)
	resp, err := corelib.ForwardOpenAICompatStreamRequest(r.Context(), provider.MaclawLLMConfig(), body, llmProviderUpstreamStreamHTTPClient(provider.MaclawLLMConfig()))
	if err != nil {
		release()
		return nil, func() {}, err
	}
	return resp, release, nil
}

// openAIStreamKeepaliveInterval is how often Hub writes an SSE comment after
// it has committed a 200 text/event-stream response. The desktop client aborts
// a body that delivers no bytes for 4 minutes (corelib/llm SSEIdleTimeout).
// Upstream comment heartbeats are not copied: they are not model data, and a
// non-comment ping dialect must not be forwarded as content. Hub therefore
// owns the client-facing liveness signal from the first committed header
// until the handler has finished the synchronous ledger write. That write
// sits between the copy returning and the held finish chunk (or EOF), and
// the client is still blocked in Read for the whole of it. The interval
// stays well under that idle bound and under a 60s reverse-proxy read timeout.
// Tests shrink this var; they must not call t.Parallel while it is overridden.
var openAIStreamKeepaliveInterval = 15 * time.Second

// A comment line only. The blank line that would terminate an SSE event is
// omitted: openai-go v1.12 ignores the comment, then dispatches that empty
// event and fails json.Unmarshal. The desktop idle timer resets on the bytes
// themselves, so the missing terminator does not delay liveness.
const openAIStreamKeepaliveFrame = ": ping\n"

// streamKeepaliveSlot lets the HTTP handler own the comment goroutine after
// the copy returns. The copy publishes its stop function here. The handler
// joins it only once the synchronous credit flush has finished, and before
// any later write to the raw ResponseWriter (the held finish chunk).
type streamKeepaliveSlot struct {
	mu   sync.Mutex
	stop func()
}

type streamKeepaliveKey struct{}

func newStreamKeepaliveSlot() *streamKeepaliveSlot {
	return &streamKeepaliveSlot{}
}

func withStreamKeepalive(ctx context.Context, slot *streamKeepaliveSlot) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if slot == nil {
		return ctx
	}
	return context.WithValue(ctx, streamKeepaliveKey{}, slot)
}

func streamKeepaliveFrom(ctx context.Context) *streamKeepaliveSlot {
	if ctx == nil {
		return nil
	}
	slot, _ := ctx.Value(streamKeepaliveKey{}).(*streamKeepaliveSlot)
	return slot
}

// arm publishes stop. A second arm on the same request joins the previous
// goroutine first so two comment writers cannot share one ResponseWriter.
func (s *streamKeepaliveSlot) arm(stop func()) {
	if s == nil || stop == nil {
		return
	}
	s.mu.Lock()
	prev := s.stop
	s.stop = stop
	s.mu.Unlock()
	if prev != nil {
		prev()
	}
}

// halt joins the comment goroutine. It is safe to call more than once.
func (s *streamKeepaliveSlot) halt() {
	if s == nil {
		return
	}
	s.mu.Lock()
	stop := s.stop
	s.stop = nil
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// streamBodyWriter serializes body writes with the keepalive goroutine and
// flushes each frame before releasing the lock, so a comment cannot land
// inside another SSE event.
type streamBodyWriter struct {
	mu      sync.Mutex
	w       io.Writer
	flusher http.Flusher
}

func newStreamBodyWriter(w io.Writer, flusher http.Flusher) *streamBodyWriter {
	return &streamBodyWriter{w: w, flusher: flusher}
}

func (s *streamBodyWriter) Write(p []byte) (int, error) {
	if s == nil || len(p) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	written := 0
	for written < len(p) {
		n, err := s.w.Write(p[written:])
		written += n
		if n == 0 && err == nil {
			err = io.ErrShortWrite
		}
		if err != nil {
			if written > 0 && s.flusher != nil {
				s.flusher.Flush()
			}
			return written, err
		}
	}
	if s.flusher != nil {
		s.flusher.Flush()
	}
	return written, nil
}

func (s *streamBodyWriter) writeKeepalive() error {
	_, err := s.Write([]byte(openAIStreamKeepaliveFrame))
	return err
}

// startKeepalive writes a comment on each tick until the returned stop
// function has waited for the goroutine to leave. interval <= 0 disables it.
func (s *streamBodyWriter) startKeepalive(interval time.Duration) func() {
	if s == nil || interval <= 0 {
		return func() {}
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if err := s.writeKeepalive(); err != nil {
					return
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(stop) })
		<-done
	}
}

// releaseKeepalive starts the comment goroutine. A nil slot means the caller
// owns it and must invoke the returned func. A non-nil slot transfers
// ownership to the handler, which joins the goroutine after the ledger write;
// the returned func is then a no-op so the copy's defer does not stop comments early.
func (s *streamBodyWriter) releaseKeepalive(slot *streamKeepaliveSlot) func() {
	stop := s.startKeepalive(openAIStreamKeepaliveInterval)
	if slot == nil {
		return stop
	}
	slot.arm(stop)
	return func() {}
}

func writeOpenAIStreamResponse(w http.ResponseWriter, resp *http.Response, provider *im.LLMProvider, model *llmservice.AuthorizedModel, externalModel string, selectedModelDebug *llmservice.ModelSelectionDebug, tail *openAIStreamTail, keepalive *streamKeepaliveSlot) (corelib.TokenUsageStat, bool, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return corelib.TokenUsageStat{}, false, fmt.Errorf("streaming not supported by response writer")
	}
	reader := bufio.NewReaderSize(resp.Body, 32*1024)
	if !looksLikeOpenAIStream(resp, reader) {
		return writeOpenAINonStreamAsStreamResponse(w, flusher, reader, resp.StatusCode, provider, model, externalModel, selectedModelDebug, tail)
	}
	setOpenAIStreamResponseHeaders(w, provider, model, selectedModelDebug)
	w.WriteHeader(resp.StatusCode)
	flusher.Flush()
	tail.markStarted()
	bodyWriter := newStreamBodyWriter(w, flusher)
	stopKeepalive := bodyWriter.releaseKeepalive(keepalive)
	defer stopKeepalive()
	// The first body byte has to leave before any proxy idle bound, while the
	// scanner is still blocked on the first upstream line.
	if err := bodyWriter.writeKeepalive(); err != nil {
		return corelib.TokenUsageStat{}, true, err
	}

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	usage := corelib.TokenUsageStat{}
	event := make([][]byte, 0, 4)
	var eventBuf bytes.Buffer
	flushEvent := func() error {
		if len(event) == 0 {
			return nil
		}
		if !sseEventHasNonEmptyData(event) {
			event = event[:0]
			return nil
		}
		eventBuf.Reset()
		wrote := false
		for _, line := range event {
			if isSSECommentLine(line) {
				continue
			}
			out := rewriteOpenAIStreamLine(line, externalModel, &usage)
			eventBuf.Write(out)
			eventBuf.WriteByte('\n')
			wrote = true
		}
		if wrote {
			eventBuf.WriteByte('\n')
		}
		if wrote {
			// Stop chunks wait for the settled debit. Visible deltas on that
			// same chunk are written now so the last tokens are not delayed.
			immediate := tail.retain(eventBuf.Bytes())
			if len(immediate) > 0 {
				if _, err := bodyWriter.Write(immediate); err != nil {
					return err
				}
			}
		}
		event = event[:0]
		return nil
	}
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		if len(strings.TrimSpace(string(line))) == 0 {
			if err := flushEvent(); err != nil {
				return applyProviderUsageCost(usage, provider), true, err
			}
			continue
		}
		event = append(event, line)
	}
	if err := flushEvent(); err != nil {
		return applyProviderUsageCost(usage, provider), true, err
	}
	if err := scanner.Err(); err != nil {
		return applyProviderUsageCost(usage, provider), true, err
	}
	return applyProviderUsageCost(usage, provider), true, nil
}

func writeRawResponsesStreamResponse(w http.ResponseWriter, resp *http.Response, provider *im.LLMProvider, model *llmservice.AuthorizedModel, selectedModelDebug *llmservice.ModelSelectionDebug, keepalive *streamKeepaliveSlot) (corelib.TokenUsageStat, bool, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return corelib.TokenUsageStat{}, false, fmt.Errorf("streaming not supported by response writer")
	}
	reader := bufio.NewReaderSize(resp.Body, 32*1024)
	if !looksLikeOpenAIStream(resp, reader) {
		body, err := io.ReadAll(io.LimitReader(reader, 32<<20))
		if err != nil {
			return corelib.TokenUsageStat{}, false, fmt.Errorf("read non-stream responses upstream response: %w", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			return corelib.TokenUsageStat{}, false, fmt.Errorf("upstream returned non-SSE, non-JSON responses body: %w", err)
		}
		usage := parseUsageStats(body)
		setOpenAIStreamResponseHeaders(w, provider, model, selectedModelDebug)
		w.WriteHeader(resp.StatusCode)
		if err := writeHubResponsesPayloadSSE(w, payload); err != nil {
			return applyProviderUsageCost(usage, provider), true, err
		}
		flusher.Flush()
		return applyProviderUsageCost(usage, provider), true, nil
	}
	setOpenAIStreamResponseHeaders(w, provider, model, selectedModelDebug)
	w.WriteHeader(resp.StatusCode)
	flusher.Flush()
	bodyWriter := newStreamBodyWriter(w, flusher)
	stopKeepalive := bodyWriter.releaseKeepalive(keepalive)
	defer stopKeepalive()
	if err := bodyWriter.writeKeepalive(); err != nil {
		return corelib.TokenUsageStat{}, true, err
	}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	usage := corelib.TokenUsageStat{}
	event := make([][]byte, 0, 4)
	var eventBuf bytes.Buffer
	flushEvent := func() error {
		if len(event) == 0 {
			return nil
		}
		if !sseEventHasNonEmptyData(event) {
			event = event[:0]
			return nil
		}
		eventBuf.Reset()
		for _, line := range event {
			if isSSECommentLine(line) {
				continue
			}
			trimmed := strings.TrimSpace(string(line))
			eventBuf.Write(line)
			eventBuf.WriteByte('\n')
			if strings.HasPrefix(trimmed, "data:") {
				if chunkUsage := responsesStreamUsageFromLine(line); chunkUsage.TotalTokens > 0 || chunkUsage.InputTokens > 0 || chunkUsage.OutputTokens > 0 || chunkUsage.CachedInputTokens > 0 || chunkUsage.CacheWriteTokens > 0 {
					usage = chunkUsage
				}
			}
		}
		if eventBuf.Len() == 0 {
			event = event[:0]
			return nil
		}
		eventBuf.WriteByte('\n')
		if _, err := bodyWriter.Write(eventBuf.Bytes()); err != nil {
			return err
		}
		event = event[:0]
		return nil
	}
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			if err := flushEvent(); err != nil {
				return applyProviderUsageCost(usage, provider), true, err
			}
			continue
		}
		event = append(event, line)
	}
	if err := flushEvent(); err != nil {
		return applyProviderUsageCost(usage, provider), true, err
	}
	if err := scanner.Err(); err != nil {
		return applyProviderUsageCost(usage, provider), true, err
	}
	return applyProviderUsageCost(usage, provider), true, nil
}

func writeOpenAIChatAsResponsesStreamResponse(rw http.ResponseWriter, resp *http.Response, provider *im.LLMProvider, model *llmservice.AuthorizedModel, responseModel string, selectedModelDebug *llmservice.ModelSelectionDebug, keepalive *streamKeepaliveSlot) (corelib.TokenUsageStat, bool, error) {
	flusher, ok := rw.(http.Flusher)
	if !ok {
		return corelib.TokenUsageStat{}, false, fmt.Errorf("streaming not supported by response writer")
	}
	reader := bufio.NewReaderSize(resp.Body, 32*1024)
	if !looksLikeOpenAIStream(resp, reader) {
		return writeOpenAIChatNonStreamAsResponsesStreamResponse(rw, flusher, reader, resp.StatusCode, provider, model, responseModel, selectedModelDebug)
	}
	setOpenAIStreamResponseHeaders(rw, provider, model, selectedModelDebug)
	rw.WriteHeader(resp.StatusCode)
	w := newStreamBodyWriter(rw, flusher)
	stopKeepalive := w.releaseKeepalive(keepalive)
	defer stopKeepalive()
	if err := w.writeKeepalive(); err != nil {
		return corelib.TokenUsageStat{}, true, err
	}
	respID := fmt.Sprintf("resp_hub_%d", time.Now().UnixNano())
	msgID := "msg_" + respID
	seq := 1
	nextOutputIndex := 0
	textOutputIndex := -1
	var text strings.Builder
	textStarted := false
	// Official cloud turns speak the Responses API. The official upstream is
	// still a chat completion, and that stream carries the thought in
	// reasoning_content. Dropping it here is why the desktop showed the
	// answer and the tool chip with an empty 思考过程.
	var reasoning strings.Builder
	reasoningStarted := false
	reasoningOutputIndex := -1
	reasoningItemID := "rs_" + respID
	toolCalls := map[int]*hubResponsesStreamToolCallAccum{}
	var toolOrder []int
	usage := corelib.TokenUsageStat{}
	if err := writeHubResponsesSSE(w, "response.created", map[string]any{
		"type":            "response.created",
		"sequence_number": seq,
		"response":        hubResponsesStreamResponseObject(respID, responseModel, "", false, -1, nil, nil, usage, "", -1),
	}); err != nil {
		return applyProviderUsageCost(usage, provider), true, err
	}
	seq++
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var eventLines [][]byte
	writeReasoning := func(chunk string) error {
		if chunk == "" {
			return nil
		}
		if !reasoningStarted {
			reasoningOutputIndex = nextOutputIndex
			nextOutputIndex++
			if err := writeHubResponsesSSE(w, "response.output_item.added", map[string]any{
				"type":            "response.output_item.added",
				"sequence_number": seq,
				"output_index":    reasoningOutputIndex,
				"item": map[string]any{
					"id":      reasoningItemID,
					"type":    "reasoning",
					"status":  "in_progress",
					"summary": []any{},
				},
			}); err != nil {
				return err
			}
			seq++
			reasoningStarted = true
		}
		reasoning.WriteString(chunk)
		if err := writeHubResponsesSSE(w, "response.reasoning_summary_text.delta", map[string]any{
			"type":            "response.reasoning_summary_text.delta",
			"sequence_number": seq,
			"item_id":         reasoningItemID,
			"output_index":    reasoningOutputIndex,
			"summary_index":   0,
			"delta":           chunk,
		}); err != nil {
			return err
		}
		seq++
		return nil
	}
	flushEvent := func() (bool, error) {
		if len(eventLines) == 0 {
			return true, nil
		}
		lines := eventLines
		eventLines = nil
		payload := openAIStreamEventPayload(lines)
		if strings.TrimSpace(payload) == "" {
			return true, nil
		}
		if strings.TrimSpace(payload) == "[DONE]" {
			return false, nil
		}
		if chunkUsage := corelib.OpenAIStreamUsageFromData([]byte(payload)); chunkUsage.TotalTokens > 0 || chunkUsage.InputTokens > 0 || chunkUsage.OutputTokens > 0 || chunkUsage.CachedInputTokens > 0 || chunkUsage.CacheWriteTokens > 0 {
			usage = chunkUsage
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return false, err
		}
		for _, choiceRaw := range anySlice(chunk["choices"]) {
			choice := mapFromProviderHandlerAny(choiceRaw)
			delta := mapFromProviderHandlerAny(choice["delta"])
			reasoningChunk := chatStreamReasoningText(delta)
			if err := writeReasoning(reasoningChunk); err != nil {
				return false, err
			}
			// Deltas are incremental. The final message is a snapshot: append
			// only the part the deltas have not already carried, and ignore a
			// repeat of the same thought.
			message := mapFromProviderHandlerAny(choice["message"])
			if extra := reasoningSnapshotDelta(reasoning.String(), chatStreamReasoningText(message)); extra != "" {
				if err := writeReasoning(extra); err != nil {
					return false, err
				}
			}
			// Content is usually a string. Hosted reasoning models also send a
			// part list whose thinking blocks are the thought and whose text
			// blocks are the answer. Those thinking blocks are incremental
			// deltas, like reasoning_content: the next fragment is not a
			// snapshot of the text already sent. A plain narration string
			// stays the answer.
			answer, thought := corelib.OpenAIChatContent(delta["content"])
			if err := writeReasoning(thought); err != nil {
				return false, err
			}
			if _, messageThought := corelib.OpenAIChatContent(message["content"]); messageThought != "" {
				if extra := reasoningSnapshotDelta(reasoning.String(), messageThought); extra != "" {
					if err := writeReasoning(extra); err != nil {
						return false, err
					}
				}
			}
			if answer != "" {
				if !textStarted {
					textOutputIndex = nextOutputIndex
					nextOutputIndex++
					if err := writeHubResponsesSSE(w, "response.output_item.added", map[string]any{
						"type":            "response.output_item.added",
						"sequence_number": seq,
						"output_index":    textOutputIndex,
						"item": map[string]any{
							"id":      msgID,
							"type":    "message",
							"status":  "in_progress",
							"role":    "assistant",
							"content": []any{},
						},
					}); err != nil {
						return false, err
					}
					seq++
					if err := writeHubResponsesSSE(w, "response.content_part.added", map[string]any{
						"type":            "response.content_part.added",
						"sequence_number": seq,
						"item_id":         msgID,
						"output_index":    textOutputIndex,
						"content_index":   0,
						"part":            map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
					}); err != nil {
						return false, err
					}
					seq++
					textStarted = true
				}
				text.WriteString(answer)
				if err := writeHubResponsesSSE(w, "response.output_text.delta", map[string]any{
					"type":            "response.output_text.delta",
					"sequence_number": seq,
					"item_id":         msgID,
					"output_index":    textOutputIndex,
					"content_index":   0,
					"delta":           answer,
					"logprobs":        []any{},
				}); err != nil {
					return false, err
				}
				seq++
			}
			for _, rawTool := range anySlice(delta["tool_calls"]) {
				tool := mapFromProviderHandlerAny(rawTool)
				idx := numberToInt(firstNonNil(tool["index"], 0))
				acc := toolCalls[idx]
				if acc == nil {
					acc = &hubResponsesStreamToolCallAccum{Index: idx, OutputIndex: -1}
					toolCalls[idx] = acc
					toolOrder = append(toolOrder, idx)
				}
				if id := strings.TrimSpace(fmt.Sprint(tool["id"])); id != "" && id != "<nil>" {
					acc.ID = id
				}
				fn := mapFromProviderHandlerAny(tool["function"])
				if name := strings.TrimSpace(fmt.Sprint(fn["name"])); name != "" && name != "<nil>" {
					acc.Name = name
				}
				if args, ok := fn["arguments"].(string); ok && args != "" {
					acc.Arguments += args
					acc.PendingArguments += args
				}
				if acc.Name != "" && acc.ID != "" && !acc.Added {
					if acc.OutputIndex < 0 {
						acc.OutputIndex = nextOutputIndex
						nextOutputIndex++
					}
					acc.ItemID = "fc_" + acc.ID
					if err := writeHubResponsesSSE(w, "response.output_item.added", map[string]any{
						"type":            "response.output_item.added",
						"sequence_number": seq,
						"output_index":    acc.OutputIndex,
						"item": map[string]any{
							"id":        acc.ItemID,
							"type":      "function_call",
							"status":    "in_progress",
							"call_id":   acc.ID,
							"name":      acc.Name,
							"arguments": "",
						},
					}); err != nil {
						return false, err
					}
					seq++
					acc.Added = true
				}
				if acc.Added && acc.PendingArguments != "" {
					if err := writeHubResponsesSSE(w, "response.function_call_arguments.delta", map[string]any{
						"type":            "response.function_call_arguments.delta",
						"sequence_number": seq,
						"item_id":         acc.ItemID,
						"output_index":    acc.OutputIndex,
						"delta":           acc.PendingArguments,
					}); err != nil {
						return false, err
					}
					seq++
					acc.PendingArguments = ""
				}
			}
			if legacy := mapFromProviderHandlerAny(delta["function_call"]); legacy != nil {
				const idx = 0
				acc := toolCalls[idx]
				if acc == nil {
					acc = &hubResponsesStreamToolCallAccum{Index: idx, OutputIndex: -1, ID: "call_legacy_function"}
					toolCalls[idx] = acc
					toolOrder = append(toolOrder, idx)
				}
				if name := strings.TrimSpace(fmt.Sprint(legacy["name"])); name != "" && name != "<nil>" {
					acc.Name = name
				}
				if args, ok := legacy["arguments"].(string); ok && args != "" {
					acc.Arguments += args
					acc.PendingArguments += args
				}
				if acc.Name != "" && !acc.Added {
					if acc.OutputIndex < 0 {
						acc.OutputIndex = nextOutputIndex
						nextOutputIndex++
					}
					acc.ItemID = "fc_" + acc.ID
					if err := writeHubResponsesSSE(w, "response.output_item.added", map[string]any{
						"type":            "response.output_item.added",
						"sequence_number": seq,
						"output_index":    acc.OutputIndex,
						"item": map[string]any{
							"id":        acc.ItemID,
							"type":      "function_call",
							"status":    "in_progress",
							"call_id":   acc.ID,
							"name":      acc.Name,
							"arguments": "",
						},
					}); err != nil {
						return false, err
					}
					seq++
					acc.Added = true
				}
				if acc.Added && acc.PendingArguments != "" {
					if err := writeHubResponsesSSE(w, "response.function_call_arguments.delta", map[string]any{
						"type":            "response.function_call_arguments.delta",
						"sequence_number": seq,
						"item_id":         acc.ItemID,
						"output_index":    acc.OutputIndex,
						"delta":           acc.PendingArguments,
					}); err != nil {
						return false, err
					}
					seq++
					acc.PendingArguments = ""
				}
			}
		}
		return true, nil
	}
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		if len(strings.TrimSpace(string(line))) == 0 {
			keepGoing, err := flushEvent()
			if err != nil {
				return applyProviderUsageCost(usage, provider), true, err
			}
			if !keepGoing {
				break
			}
			continue
		}
		eventLines = append(eventLines, line)
	}
	if _, err := flushEvent(); err != nil {
		return applyProviderUsageCost(usage, provider), true, err
	}
	if err := scanner.Err(); err != nil {
		return applyProviderUsageCost(usage, provider), true, err
	}
	if reasoningStarted {
		summary := reasoning.String()
		if err := writeHubResponsesSSE(w, "response.reasoning_summary_text.done", map[string]any{
			"type":            "response.reasoning_summary_text.done",
			"sequence_number": seq,
			"item_id":         reasoningItemID,
			"output_index":    reasoningOutputIndex,
			"summary_index":   0,
			"text":            summary,
		}); err != nil {
			return applyProviderUsageCost(usage, provider), true, err
		}
		seq++
		if err := writeHubResponsesSSE(w, "response.output_item.done", map[string]any{
			"type":            "response.output_item.done",
			"sequence_number": seq,
			"output_index":    reasoningOutputIndex,
			"item": map[string]any{
				"id":     reasoningItemID,
				"type":   "reasoning",
				"status": "completed",
				"summary": []any{map[string]any{
					"type": "summary_text",
					"text": summary,
				}},
			},
		}); err != nil {
			return applyProviderUsageCost(usage, provider), true, err
		}
		seq++
	}
	outputText := text.String()
	if textStarted {
		if err := writeHubResponsesSSE(w, "response.output_text.done", map[string]any{
			"type":            "response.output_text.done",
			"sequence_number": seq,
			"item_id":         msgID,
			"output_index":    textOutputIndex,
			"content_index":   0,
			"text":            outputText,
			"logprobs":        []any{},
		}); err != nil {
			return applyProviderUsageCost(usage, provider), true, err
		}
		seq++
		if err := writeHubResponsesSSE(w, "response.content_part.done", map[string]any{
			"type":            "response.content_part.done",
			"sequence_number": seq,
			"item_id":         msgID,
			"output_index":    textOutputIndex,
			"content_index":   0,
			"part":            map[string]any{"type": "output_text", "text": outputText, "annotations": []any{}},
		}); err != nil {
			return applyProviderUsageCost(usage, provider), true, err
		}
		seq++
		if err := writeHubResponsesSSE(w, "response.output_item.done", map[string]any{
			"type":            "response.output_item.done",
			"sequence_number": seq,
			"output_index":    textOutputIndex,
			"item": map[string]any{
				"id":      msgID,
				"type":    "message",
				"status":  "completed",
				"role":    "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": outputText, "annotations": []any{}}},
			},
		}); err != nil {
			return applyProviderUsageCost(usage, provider), true, err
		}
		seq++
	}
	for _, idx := range toolOrder {
		acc := toolCalls[idx]
		if acc == nil || acc.Name == "" {
			continue
		}
		if acc.ID == "" {
			acc.ID = fmt.Sprintf("call_%d", idx)
		}
		if acc.ItemID == "" {
			acc.ItemID = "fc_" + acc.ID
		}
		if acc.OutputIndex < 0 {
			acc.OutputIndex = nextOutputIndex
			nextOutputIndex++
		}
		if !acc.Added {
			if err := writeHubResponsesSSE(w, "response.output_item.added", map[string]any{
				"type":            "response.output_item.added",
				"sequence_number": seq,
				"output_index":    acc.OutputIndex,
				"item": map[string]any{
					"id":        acc.ItemID,
					"type":      "function_call",
					"status":    "in_progress",
					"call_id":   acc.ID,
					"name":      acc.Name,
					"arguments": "",
				},
			}); err != nil {
				return applyProviderUsageCost(usage, provider), true, err
			}
			seq++
		}
		if acc.PendingArguments != "" {
			if err := writeHubResponsesSSE(w, "response.function_call_arguments.delta", map[string]any{
				"type":            "response.function_call_arguments.delta",
				"sequence_number": seq,
				"item_id":         acc.ItemID,
				"output_index":    acc.OutputIndex,
				"delta":           acc.PendingArguments,
			}); err != nil {
				return applyProviderUsageCost(usage, provider), true, err
			}
			seq++
			acc.PendingArguments = ""
		}
		if err := writeHubResponsesSSE(w, "response.function_call_arguments.done", map[string]any{
			"type":            "response.function_call_arguments.done",
			"sequence_number": seq,
			"item_id":         acc.ItemID,
			"output_index":    acc.OutputIndex,
			"arguments":       acc.Arguments,
		}); err != nil {
			return applyProviderUsageCost(usage, provider), true, err
		}
		seq++
		if err := writeHubResponsesSSE(w, "response.output_item.done", map[string]any{
			"type":            "response.output_item.done",
			"sequence_number": seq,
			"output_index":    acc.OutputIndex,
			"item": map[string]any{
				"id":        acc.ItemID,
				"type":      "function_call",
				"status":    "completed",
				"call_id":   acc.ID,
				"name":      acc.Name,
				"arguments": acc.Arguments,
			},
		}); err != nil {
			return applyProviderUsageCost(usage, provider), true, err
		}
		seq++
	}
	if err := writeHubResponsesSSE(w, "response.completed", map[string]any{
		"type":            "response.completed",
		"sequence_number": seq,
		"response":        hubResponsesStreamResponseObject(respID, responseModel, outputText, true, textOutputIndex, toolOrder, toolCalls, usage, reasoning.String(), reasoningOutputIndex),
	}); err != nil {
		return applyProviderUsageCost(usage, provider), true, err
	}
	return applyProviderUsageCost(usage, provider), true, nil
}

func writeOpenAIChatNonStreamAsResponsesStreamResponse(w http.ResponseWriter, flusher http.Flusher, reader io.Reader, statusCode int, provider *im.LLMProvider, model *llmservice.AuthorizedModel, responseModel string, selectedModelDebug *llmservice.ModelSelectionDebug) (corelib.TokenUsageStat, bool, error) {
	body, err := io.ReadAll(io.LimitReader(reader, 32<<20))
	if err != nil {
		return corelib.TokenUsageStat{}, false, fmt.Errorf("read non-stream upstream response: %w", err)
	}
	respBody, err := corelib.OpenAICompatChatResponseToResponses(body, responseModel)
	if err != nil {
		return corelib.TokenUsageStat{}, false, err
	}
	var payload map[string]any
	if err := json.Unmarshal(respBody, &payload); err != nil {
		return corelib.TokenUsageStat{}, false, err
	}
	usage := parseUsageStats(respBody)
	setOpenAIStreamResponseHeaders(w, provider, model, selectedModelDebug)
	w.WriteHeader(statusCode)
	if err := writeHubResponsesPayloadSSE(w, payload); err != nil {
		return applyProviderUsageCost(usage, provider), true, err
	}
	flusher.Flush()
	return applyProviderUsageCost(usage, provider), true, nil
}

func writeHubResponsesPayloadSSE(w io.Writer, payload map[string]any) error {
	seq := 1
	if err := writeHubResponsesSSE(w, "response.created", map[string]any{
		"type":            "response.created",
		"sequence_number": seq,
		"response":        payload,
	}); err != nil {
		return err
	}
	seq++
	for outputIndex, rawItem := range anySlice(payload["output"]) {
		item := mapFromProviderHandlerAny(rawItem)
		switch strings.TrimSpace(fmt.Sprint(item["type"])) {
		case "message":
			itemID := firstNonEmptyProviderHandler(strings.TrimSpace(fmt.Sprint(item["id"])), fmt.Sprintf("msg_%d", outputIndex))
			if err := writeHubResponsesSSE(w, "response.output_item.added", map[string]any{
				"type":            "response.output_item.added",
				"sequence_number": seq,
				"output_index":    outputIndex,
				"item":            map[string]any{"id": itemID, "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}},
			}); err != nil {
				return err
			}
			seq++
			contentIndex := 0
			for _, rawPart := range anySlice(item["content"]) {
				part := mapFromProviderHandlerAny(rawPart)
				if strings.TrimSpace(fmt.Sprint(part["type"])) != "output_text" {
					continue
				}
				text := fmt.Sprint(part["text"])
				if part["text"] == nil || text == "<nil>" {
					text = ""
				}
				if err := writeHubResponsesSSE(w, "response.content_part.added", map[string]any{
					"type":            "response.content_part.added",
					"sequence_number": seq,
					"item_id":         itemID,
					"output_index":    outputIndex,
					"content_index":   contentIndex,
					"part":            map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
				}); err != nil {
					return err
				}
				seq++
				if text != "" {
					if err := writeHubResponsesSSE(w, "response.output_text.delta", map[string]any{
						"type":            "response.output_text.delta",
						"sequence_number": seq,
						"item_id":         itemID,
						"output_index":    outputIndex,
						"content_index":   contentIndex,
						"delta":           text,
						"logprobs":        []any{},
					}); err != nil {
						return err
					}
					seq++
				}
				if err := writeHubResponsesSSE(w, "response.output_text.done", map[string]any{
					"type":            "response.output_text.done",
					"sequence_number": seq,
					"item_id":         itemID,
					"output_index":    outputIndex,
					"content_index":   contentIndex,
					"text":            text,
					"logprobs":        []any{},
				}); err != nil {
					return err
				}
				seq++
				if err := writeHubResponsesSSE(w, "response.content_part.done", map[string]any{
					"type":            "response.content_part.done",
					"sequence_number": seq,
					"item_id":         itemID,
					"output_index":    outputIndex,
					"content_index":   contentIndex,
					"part":            map[string]any{"type": "output_text", "text": text, "annotations": []any{}},
				}); err != nil {
					return err
				}
				seq++
				contentIndex++
			}
			if err := writeHubResponsesSSE(w, "response.output_item.done", map[string]any{
				"type":            "response.output_item.done",
				"sequence_number": seq,
				"output_index":    outputIndex,
				"item":            item,
			}); err != nil {
				return err
			}
			seq++
		case "reasoning", "analysis", "reasoning_summary":
			itemID := firstNonEmptyProviderHandler(strings.TrimSpace(fmt.Sprint(item["id"])), fmt.Sprintf("rs_%d", outputIndex))
			summary := hubResponsesReasoningItemText(item)
			if err := writeHubResponsesSSE(w, "response.output_item.added", map[string]any{
				"type":            "response.output_item.added",
				"sequence_number": seq,
				"output_index":    outputIndex,
				"item":            map[string]any{"id": itemID, "type": "reasoning", "status": "in_progress", "summary": []any{}},
			}); err != nil {
				return err
			}
			seq++
			if summary != "" {
				if err := writeHubResponsesSSE(w, "response.reasoning_summary_text.delta", map[string]any{
					"type":            "response.reasoning_summary_text.delta",
					"sequence_number": seq,
					"item_id":         itemID,
					"output_index":    outputIndex,
					"summary_index":   0,
					"delta":           summary,
				}); err != nil {
					return err
				}
				seq++
				if err := writeHubResponsesSSE(w, "response.reasoning_summary_text.done", map[string]any{
					"type":            "response.reasoning_summary_text.done",
					"sequence_number": seq,
					"item_id":         itemID,
					"output_index":    outputIndex,
					"summary_index":   0,
					"text":            summary,
				}); err != nil {
					return err
				}
				seq++
			}
			if err := writeHubResponsesSSE(w, "response.output_item.done", map[string]any{
				"type":            "response.output_item.done",
				"sequence_number": seq,
				"output_index":    outputIndex,
				"item":            item,
			}); err != nil {
				return err
			}
			seq++
		case "function_call":
			itemID := firstNonEmptyProviderHandler(strings.TrimSpace(fmt.Sprint(item["id"])), fmt.Sprintf("fc_%d", outputIndex))
			callID := firstNonEmptyProviderHandler(strings.TrimSpace(fmt.Sprint(item["call_id"])), itemID)
			name := strings.TrimSpace(fmt.Sprint(item["name"]))
			args := strings.TrimSpace(fmt.Sprint(item["arguments"]))
			if args == "" || args == "<nil>" {
				args = "{}"
			}
			if err := writeHubResponsesSSE(w, "response.output_item.added", map[string]any{
				"type":            "response.output_item.added",
				"sequence_number": seq,
				"output_index":    outputIndex,
				"item":            map[string]any{"id": itemID, "type": "function_call", "status": "in_progress", "call_id": callID, "name": name, "arguments": ""},
			}); err != nil {
				return err
			}
			seq++
			if err := writeHubResponsesSSE(w, "response.function_call_arguments.delta", map[string]any{
				"type":            "response.function_call_arguments.delta",
				"sequence_number": seq,
				"item_id":         itemID,
				"output_index":    outputIndex,
				"delta":           args,
			}); err != nil {
				return err
			}
			seq++
			if err := writeHubResponsesSSE(w, "response.function_call_arguments.done", map[string]any{
				"type":            "response.function_call_arguments.done",
				"sequence_number": seq,
				"item_id":         itemID,
				"output_index":    outputIndex,
				"arguments":       args,
			}); err != nil {
				return err
			}
			seq++
			if err := writeHubResponsesSSE(w, "response.output_item.done", map[string]any{
				"type":            "response.output_item.done",
				"sequence_number": seq,
				"output_index":    outputIndex,
				"item":            item,
			}); err != nil {
				return err
			}
			seq++
		}
	}
	return writeHubResponsesSSE(w, "response.completed", map[string]any{
		"type":            "response.completed",
		"sequence_number": seq,
		"response":        payload,
	})
}

type hubResponsesStreamToolCallAccum struct {
	Index            int
	OutputIndex      int
	ID               string
	ItemID           string
	Name             string
	Arguments        string
	PendingArguments string
	Added            bool
}

func hubResponsesStreamResponseObject(id, model, text string, completed bool, textOutputIndex int, toolOrder []int, toolCalls map[int]*hubResponsesStreamToolCallAccum, usage corelib.TokenUsageStat, reasoning string, reasoningOutputIndex int) map[string]any {
	status := "in_progress"
	output := []any{}
	if completed {
		status = "completed"
		type outputItem struct {
			index int
			item  any
		}
		items := []outputItem{}
		if reasoning != "" {
			if reasoningOutputIndex < 0 {
				reasoningOutputIndex = 0
			}
			items = append(items, outputItem{index: reasoningOutputIndex, item: map[string]any{
				"id":           "rs_" + id,
				"type":         "reasoning",
				"status":       "completed",
				"output_index": reasoningOutputIndex,
				"summary": []any{map[string]any{
					"type": "summary_text",
					"text": reasoning,
				}},
			}})
		}
		hasTools := len(toolOrder) > 0
		// A reasoning-only turn already has an output item. An empty message
		// at the same index would sit on top of that thought.
		if text != "" || (reasoning == "" && !hasTools) {
			if textOutputIndex < 0 {
				textOutputIndex = 0
			}
			items = append(items, outputItem{index: textOutputIndex, item: map[string]any{
				"id":           "msg_" + id,
				"type":         "message",
				"status":       "completed",
				"role":         "assistant",
				"output_index": textOutputIndex,
				"content":      []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}},
			}})
		}
		for _, idx := range toolOrder {
			acc := toolCalls[idx]
			if acc == nil || acc.Name == "" {
				continue
			}
			items = append(items, outputItem{index: acc.OutputIndex, item: map[string]any{
				"id":           firstNonEmptyProviderHandler(acc.ItemID, "fc_"+acc.ID),
				"type":         "function_call",
				"status":       "completed",
				"output_index": acc.OutputIndex,
				"call_id":      acc.ID,
				"name":         acc.Name,
				"arguments":    acc.Arguments,
			}})
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i].index < items[j].index })
		for _, item := range items {
			output = append(output, item.item)
		}
	}
	return map[string]any{
		"id":                  id,
		"object":              "response",
		"created_at":          float64(time.Now().Unix()),
		"status":              status,
		"model":               model,
		"output":              output,
		"parallel_tool_calls": false,
		"tools":               []any{},
		"tool_choice":         "auto",
		"metadata":            map[string]any{},
		"instructions":        nil,
		"incomplete_details":  nil,
		"error":               nil,
		"usage": map[string]any{
			"input_tokens":          usage.InputTokens,
			"output_tokens":         usage.OutputTokens,
			"total_tokens":          usage.TotalTokens,
			"input_tokens_details":  map[string]any{"cached_tokens": 0},
			"output_tokens_details": map[string]any{"reasoning_tokens": 0},
		},
	}
}

func writeHubResponsesSSE(w io.Writer, event string, payload map[string]any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	// One Write keeps a concurrent keepalive from splicing into the frame.
	frame := make([]byte, 0, len(event)+len(data)+16)
	frame = append(frame, "event: "...)
	frame = append(frame, event...)
	frame = append(frame, "\ndata: "...)
	frame = append(frame, data...)
	frame = append(frame, "\n\n"...)
	_, err = w.Write(frame)
	return err
}

func openAIStreamEventPayload(lines [][]byte) string {
	parts := []string{}
	for _, line := range lines {
		trimmed := strings.TrimSpace(string(line))
		if !strings.HasPrefix(trimmed, "data:") {
			continue
		}
		parts = append(parts, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
	}
	return strings.Join(parts, "\n")
}

func responsesStreamUsageFromLine(line []byte) corelib.TokenUsageStat {
	trimmed := strings.TrimSpace(string(line))
	if !strings.HasPrefix(trimmed, "data:") {
		return corelib.TokenUsageStat{}
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	if payload == "" || payload == "[DONE]" {
		return corelib.TokenUsageStat{}
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(payload), &obj); err != nil {
		return corelib.TokenUsageStat{}
	}
	if response := mapFromProviderHandlerAny(obj["response"]); response != nil {
		if usage := mapFromProviderHandlerAny(response["usage"]); usage != nil {
			data, _ := json.Marshal(map[string]any{"usage": usage})
			return parseUsageStats(data)
		}
	}
	if usage := mapFromProviderHandlerAny(obj["usage"]); usage != nil {
		data, _ := json.Marshal(map[string]any{"usage": usage})
		return parseUsageStats(data)
	}
	return corelib.TokenUsageStat{}
}

func mapFromProviderHandlerAny(value any) map[string]any {
	if value == nil {
		return nil
	}
	if m, ok := value.(map[string]any); ok {
		return m
	}
	if m, ok := value.(map[string]interface{}); ok {
		return m
	}
	return nil
}

func firstNonEmptyProviderHandler(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func looksLikeOpenAIStream(resp *http.Response, reader *bufio.Reader) bool {
	if resp != nil && strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return true
	}
	peeked, err := reader.Peek(64)
	if err != nil && len(peeked) == 0 {
		return false
	}
	trimmed := strings.TrimLeft(string(peeked), " \t\r\n")
	return strings.HasPrefix(trimmed, "data:") || strings.HasPrefix(trimmed, "event:") || strings.HasPrefix(trimmed, ":")
}

func isSSECommentLine(line []byte) bool {
	return strings.HasPrefix(strings.TrimSpace(string(line)), ":")
}

func sseEventHasNonEmptyData(event [][]byte) bool {
	for _, line := range event {
		trimmed := strings.TrimSpace(string(line))
		if strings.HasPrefix(trimmed, "data:") && strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")) != "" {
			return true
		}
	}
	return false
}

func writeOpenAINonStreamAsStreamResponse(w http.ResponseWriter, flusher http.Flusher, reader io.Reader, statusCode int, provider *im.LLMProvider, model *llmservice.AuthorizedModel, externalModel string, selectedModelDebug *llmservice.ModelSelectionDebug, tail *openAIStreamTail) (corelib.TokenUsageStat, bool, error) {
	body, err := io.ReadAll(io.LimitReader(reader, 32<<20))
	if err != nil {
		return corelib.TokenUsageStat{}, false, fmt.Errorf("read non-stream upstream response: %w", err)
	}
	chunk, usage, err := synthesizeOpenAIStreamChunk(body, externalModel)
	if err != nil {
		return corelib.TokenUsageStat{}, false, err
	}
	setOpenAIStreamResponseHeaders(w, provider, model, selectedModelDebug)
	w.WriteHeader(statusCode)
	tail.markStarted()
	framed := append(append([]byte("data: "), chunk...), []byte("\n\ndata: [DONE]\n\n")...)
	if tail != nil {
		// Same rule as a live stream: only a stop chunk waits for the debit.
		// Tool-call finishes, and any text on the stop chunk, are written now.
		var now bytes.Buffer
		for _, ev := range splitSSEEvents(framed) {
			if immediate := tail.retain(ev); len(immediate) > 0 {
				now.Write(immediate)
			}
		}
		if now.Len() > 0 {
			if _, err := w.Write(now.Bytes()); err != nil {
				return applyProviderUsageCost(usage, provider), true, err
			}
			flusher.Flush()
		}
		return applyProviderUsageCost(usage, provider), true, nil
	}
	if _, err := w.Write(framed); err != nil {
		return applyProviderUsageCost(usage, provider), true, err
	}
	flusher.Flush()
	return applyProviderUsageCost(usage, provider), true, nil
}

func setOpenAIStreamResponseHeaders(w http.ResponseWriter, provider *im.LLMProvider, model *llmservice.AuthorizedModel, selectedModelDebug *llmservice.ModelSelectionDebug) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	if model != nil {
		w.Header().Set("X-MaClaw-Authorized-Model", model.Name)
	}
	if provider != nil && provider.ID != "" {
		attachResolvedProvider(selectedModelDebug, provider.ID, model)
		w.Header().Set("X-MaClaw-Upstream-Provider", provider.ID)
	}
	if selectedModelDebug != nil {
		if selectedModelDebug.SelectionReason != "" {
			w.Header().Set("X-MaClaw-Model-Selection", selectedModelDebug.SelectionReason)
		}
		if len(selectedModelDebug.CapabilityNeeds) > 0 {
			w.Header().Set("X-MaClaw-Model-Needs", strings.Join(selectedModelDebug.CapabilityNeeds, ","))
		}
	}
}

func synthesizeOpenAIStreamChunk(body []byte, externalModel string) ([]byte, corelib.TokenUsageStat, error) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, corelib.TokenUsageStat{}, fmt.Errorf("upstream returned non-SSE, non-JSON response: %w", err)
	}
	model := strings.TrimSpace(externalModel)
	if model == "" {
		model, _ = payload["model"].(string)
	}
	id, _ := payload["id"].(string)
	if id == "" {
		id = "chatcmpl-proxy"
	}
	choice := firstOpenAIChoice(payload)
	message, _ := choice["message"].(map[string]any)
	delta := map[string]any{"role": "assistant"}
	if reasoning := firstStringField(message, "reasoning_content", "ReasoningContent"); reasoning != "" {
		delta["reasoning_content"] = reasoning
	}
	// DeepSeek's Anthropic thinking block carries a signature that the next
	// tool turn must pass back with the thinking text. The JSON message has
	// it; the synthesized OpenAI delta is what the desktop client stores.
	if sig := firstStringField(message, "thought_signature", "ThoughtSignature"); sig != "" {
		delta["thought_signature"] = sig
	}
	if content, ok := message["content"].(string); ok {
		delta["content"] = content
	}
	if toolCalls, ok := message["tool_calls"]; ok {
		delta["tool_calls"] = synthesizeOpenAIStreamToolCalls(toolCalls)
	}
	finishReason, _ := choice["finish_reason"].(string)
	if finishReason == "" {
		finishReason = "stop"
	}
	chunk := map[string]any{
		"id":     id,
		"object": "chat.completion.chunk",
		"model":  model,
		"choices": []any{map[string]any{
			"index":         0,
			"delta":         delta,
			"finish_reason": finishReason,
		}},
	}
	if usage, ok := payload["usage"].(map[string]any); ok {
		chunk["usage"] = usage
	}
	data, err := json.Marshal(chunk)
	if err != nil {
		return nil, corelib.TokenUsageStat{}, fmt.Errorf("marshal synthesized stream chunk: %w", err)
	}
	return data, parseUsageStats(body), nil
}

// chatStreamReasoningText reads the thought a chat-completions delta carries.
// Providers spell it reasoning_content, reasoning, or thinking. The value
// itself may be a string, a list of parts, or a reasoning item.
func chatStreamReasoningText(delta map[string]any) string {
	if delta == nil {
		return ""
	}
	for _, key := range []string{"reasoning_content", "reasoning", "thinking"} {
		if text := corelib.OpenAIReasoningValue(delta[key]); text != "" {
			return text
		}
	}
	return ""
}

// reasoningSnapshotDelta returns the part of a full thought snapshot that the
// incremental deltas have not already emitted. A repeat, or a snapshot that
// is not an extension of the streamed text, contributes nothing.
//
// A streamed chunk may end in a space or newline that the snapshot omits.
// The comparison ignores that trailing space, and the returned suffix keeps
// its own leading space: that space is the boundary before the rest of the
// thought.
func reasoningSnapshotDelta(have, next string) string {
	if next == "" || strings.Contains(have, next) {
		return ""
	}
	if have == "" {
		return next
	}
	if strings.HasPrefix(next, have) {
		return next[len(have):]
	}
	if trimmed := strings.TrimSpace(have); trimmed != "" && strings.HasPrefix(next, trimmed) {
		return next[len(trimmed):]
	}
	return ""
}

func hubResponsesReasoningItemText(item map[string]any) string {
	if item == nil {
		return ""
	}
	for _, key := range []string{"summary", "content"} {
		if text := corelib.OpenAIReasoningValue(item[key]); text != "" {
			return text
		}
	}
	return firstStringField(item, "text", "reasoning_content", "reasoning")
}

func firstStringField(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := values[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

func synthesizeOpenAIStreamToolCalls(raw any) any {
	calls, ok := raw.([]any)
	if !ok {
		return raw
	}
	out := make([]any, 0, len(calls))
	for i, item := range calls {
		call, ok := item.(map[string]any)
		if !ok {
			out = append(out, item)
			continue
		}
		clone := make(map[string]any, len(call)+1)
		for k, v := range call {
			clone[k] = v
		}
		if _, ok := clone["index"]; !ok {
			clone["index"] = i
		}
		out = append(out, clone)
	}
	return out
}

func firstOpenAIChoice(payload map[string]any) map[string]any {
	choices, _ := payload["choices"].([]any)
	if len(choices) == 0 {
		return map[string]any{}
	}
	choice, _ := choices[0].(map[string]any)
	if choice == nil {
		return map[string]any{}
	}
	return choice
}

func rewriteOpenAIStreamLine(line []byte, externalModel string, usage *corelib.TokenUsageStat) []byte {
	out := append([]byte(nil), line...)
	trimmed := strings.TrimSpace(string(line))
	if !strings.HasPrefix(trimmed, "data:") {
		return out
	}
	payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
	chunkUsage := corelib.OpenAIStreamUsageFromData([]byte(payload))
	if usage != nil && (chunkUsage.TotalTokens > 0 || chunkUsage.InputTokens > 0 || chunkUsage.OutputTokens > 0 || chunkUsage.CachedInputTokens > 0 || chunkUsage.CacheWriteTokens > 0) {
		*usage = chunkUsage
	}
	rewritten := corelib.RewriteOpenAIStreamDataModel([]byte(payload), externalModel)
	out = []byte("data: ")
	out = append(out, rewritten...)
	return out
}

func upstreamGatewayStatus(upstreamStatus int) int {
	switch upstreamStatus {
	case http.StatusGatewayTimeout:
		return http.StatusGatewayTimeout
	case http.StatusServiceUnavailable:
		return http.StatusServiceUnavailable
	default:
		if upstreamStatus >= 500 {
			return http.StatusBadGateway
		}
		return upstreamStatus
	}
}

func newLLMEndpointRequestID() string {
	seq := atomic.AddUint64(&globalLLMEndpointRequestSeq, 1)
	return fmt.Sprintf("llm_%x_%d", time.Now().UnixNano(), seq)
}

func llmEndpointDiagnosticFields(requestID, failureStage, providerID string, upstreamStatus, hubStatus int, startedAt time.Time, reg *im.LLMProviderRegistry) map[string]any {
	fields := map[string]any{
		"request_id": requestID,
		"hub_status": hubStatus,
		"elapsed_ms": time.Since(startedAt).Milliseconds(),
	}
	if failureStage != "" {
		fields["failure_stage"] = failureStage
	}
	if providerID != "" {
		fields["provider_id"] = providerID
	}
	if upstreamStatus > 0 {
		fields["upstream_status"] = upstreamStatus
	}
	if reg != nil {
		if provider := reg.FindProvider(providerID); provider != nil {
			host := llmEndpointUpstreamHost(provider.APIURL)
			if host != "" {
				fields["upstream_host"] = host
			}
			return fields
		}
	}
	if officialURL := maclawOfficialHubCenterURL(providerID); officialURL != "" {
		if host := llmEndpointUpstreamHost(officialURL); host != "" {
			fields["upstream_host"] = host
		}
	}
	return fields
}

func maclawOfficialHubCenterURL(providerID string) string {
	if !IsMaClawProviderRequest(providerID) {
		return ""
	}
	module := GetMaClawModule()
	if module == nil || module.Client == nil {
		return ""
	}
	return strings.TrimSpace(module.Client.CurrentHubCenterURL())
}

func llmEndpointUpstreamFailureMessage(providerID string, statusCode int, err error) string {
	providerName := strings.TrimSpace(providerID)
	if providerName == "" {
		providerName = "unknown"
	}
	msg := fmt.Sprintf("upstream LLM provider %q returned HTTP %d", providerName, statusCode)
	if errText := strings.TrimSpace(fmt.Sprint(err)); errText != "" && errText != "<nil>" {
		msg += ": " + errText
	}
	return msg
}

func providerUnavailableError(statusCode int, providerID string, respBody []byte) (int, string, string) {
	providerName := strings.TrimSpace(providerID)
	if providerName == "" {
		providerName = "unknown"
	}
	upstreamMsg := extractUpstreamErrorMessage(respBody)
	if upstreamMsg == "" {
		upstreamMsg = strings.TrimSpace(string(respBody))
		if upstreamMsg == "<nil>" {
			upstreamMsg = ""
		}
		if len(upstreamMsg) > 200 {
			upstreamMsg = upstreamMsg[:200] + "..."
		}
	}
	appendDetail := func(detail string) string {
		if upstreamMsg != "" {
			return detail + " (" + upstreamMsg + ")"
		}
		return detail
	}
	if IsMaClawProviderRequest(providerName) {
		return upstreamGatewayStatus(statusCode), "LLM_OFFICIAL_UNAVAILABLE", appendDetail("MaClaw official service is temporarily unavailable")
	}
	return upstreamGatewayStatus(statusCode), "LLM_UPSTREAM_FAILED", appendDetail(fmt.Sprintf("upstream LLM provider %q is temporarily unavailable", providerName))
}

func llmEndpointUpstreamAuthOrRateError(upstreamStatus int, providerID string, err error) (int, string, string, bool) {
	switch upstreamStatus {
	case http.StatusUnauthorized:
	case http.StatusForbidden:
	case http.StatusTooManyRequests:
	default:
		return 0, "", "", false
	}
	status, code, detail := providerAuthOrRateError(upstreamStatus, providerID, []byte(strings.TrimSpace(fmt.Sprint(err))))
	return status, code, detail, true
}

type authorizedModelForwardResult struct {
	respBody           []byte
	statusCode         int
	providerID         string
	serviceGroupIDs    []string
	usageStat          corelib.TokenUsageStat
	localCacheHit      bool
	creditMultiplier   float64
	officialProviderID string
	officialPricing    *llmpool.TokenPricingSnapshot
	// officialNoUpstreamDispatch is propagated through singleflight so each
	// waiter can safely release only a reservation for work Hub never sent.
	officialNoUpstreamDispatch bool
}

type authorizedModelRequestFlight struct {
	done    chan struct{}
	waiters atomic.Int32
	result  authorizedModelForwardResult
	err     error
}

type authorizedModelRequestFlightGroup struct {
	mu    sync.Mutex
	calls map[string]*authorizedModelRequestFlight
}

var globalAuthorizedModelRequestFlights authorizedModelRequestFlightGroup

func (g *authorizedModelRequestFlightGroup) do(ctx context.Context, key string, waitTimeout time.Duration, fn func(context.Context) (authorizedModelForwardResult, error)) (result authorizedModelForwardResult, err error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = map[string]*authorizedModelRequestFlight{}
	}
	if call := g.calls[key]; call != nil {
		recordLLMPromptCacheSingleflightShared(ctx)
		call.waiters.Add(1)
		g.mu.Unlock()
		waitCtx := ctx
		var cancel context.CancelFunc
		if waitTimeout > 0 {
			waitCtx, cancel = context.WithTimeout(ctx, waitTimeout)
			defer cancel()
		}
		select {
		case <-waitCtx.Done():
			return authorizedModelForwardResult{}, waitCtx.Err()
		case <-call.done:
			noteOfficialBilling(ctx, call.result.creditMultiplier, call.result.officialProviderID)
			noteOfficialTokenPricing(ctx, call.result.officialPricing)
			noteOfficialNoUpstreamDispatch(ctx, call.result.officialNoUpstreamDispatch)
			return call.result, call.err
		}
	}
	call := &authorizedModelRequestFlight{done: make(chan struct{})}
	g.calls[key] = call
	g.mu.Unlock()

	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("authorized model request panic: %v", rec)
			call.err = err
			call.result = authorizedModelForwardResult{}
		}
		close(call.done)
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
	}()

	result, err = fn(ctx)
	result.creditMultiplier, result.officialProviderID = snapshotOfficialBilling(ctx)
	result.officialPricing = snapshotOfficialTokenPricing(ctx)
	result.officialNoUpstreamDispatch = snapshotOfficialNoUpstreamDispatch(ctx)
	call.result = result
	call.err = err
	return result, err
}

func forwardAuthorizedModelRequestWithCache(r *http.Request, reg *im.LLMProviderRegistry, model *llmservice.AuthorizedModel, body map[string]any, externalModel string, promptCacheSource any, cacheCfg HubLLMPromptCacheConfig) ([]byte, int, string, []string, corelib.TokenUsageStat, bool, error) {
	if model == nil {
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, fmt.Errorf("authorized model is required")
	}
	if reg == nil {
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, fmt.Errorf("provider registry is required")
	}
	promptCache := firstPromptCacheSource([]any{promptCacheSource})
	// The selected model's fitted output ceiling is written onto the request
	// body before forwarding. Apply it before planning here so the outer cache
	// lookup, the logs and the inner store all use the same key; otherwise a
	// capped request would look up an uncapped key and log a false miss.
	applySelectedModelOutputCeiling(r.Context(), body, model)
	plan, planErr := planHubPromptCache(r.Context(), promptCache, model, body, externalModel, cacheCfg, true)
	if planErr != nil {
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, planErr
	}
	if promptCache != nil && cacheCfg.Enabled && !plan.cacheable {
		logHubAuthorizedModelPromptCacheEvent(r.Context(), "skip", false, model, externalModel, "", "", plan.reason, 0)
	}
	if respBody, statusCode, providerID, serviceGroupIDs, usageStat, ok, err := getCachedAuthorizedModelResponseWithPlan(r.Context(), promptCache, plan, externalModel); err != nil {
		return nil, 0, "", nil, corelib.TokenUsageStat{}, false, err
	} else if ok {
		logHubAuthorizedModelPromptCacheEvent(r.Context(), "hit", true, model, externalModel, plan.cacheKey, providerID, "", len(respBody))
		return respBody, statusCode, providerID, serviceGroupIDs, usageStat, true, nil
	}
	cacheKey := plan.cacheKey
	if cacheKey != "" {
		logHubAuthorizedModelPromptCacheEvent(r.Context(), "miss", false, model, externalModel, cacheKey, "", "", 0)
	}
	var result authorizedModelForwardResult
	var err error
	if cacheKey != "" {
		result, err = globalAuthorizedModelRequestFlights.do(r.Context(), cacheKey, time.Duration(cacheCfg.SingleflightWaitTimeoutMS)*time.Millisecond, func(ctx context.Context) (authorizedModelForwardResult, error) {
			return executeAuthorizedModelRequestWithPlan(ctx, r, reg, model, body, externalModel, promptCache, plan, cacheCfg)
		})
	} else {
		result, err = executeAuthorizedModelRequestWithPlan(r.Context(), r, reg, model, body, externalModel, promptCache, plan, cacheCfg)
	}
	if err != nil {
		return result.respBody, result.statusCode, result.providerID, result.serviceGroupIDs, result.usageStat, result.localCacheHit, err
	}
	return result.respBody, result.statusCode, result.providerID, result.serviceGroupIDs, result.usageStat, result.localCacheHit, nil
}

func executeAuthorizedModelRequestWithCache(ctx context.Context, r *http.Request, reg *im.LLMProviderRegistry, model *llmservice.AuthorizedModel, body map[string]any, externalModel string, promptCache llmPromptCacheStore, cacheCfg HubLLMPromptCacheConfig) (authorizedModelForwardResult, error) {
	applySelectedModelOutputCeiling(ctx, body, model)
	plan, planErr := planHubPromptCache(ctx, promptCache, model, body, externalModel, cacheCfg, false)
	if planErr != nil {
		return authorizedModelForwardResult{}, planErr
	}
	return executeAuthorizedModelRequestWithPlan(ctx, r, reg, model, body, externalModel, promptCache, plan, cacheCfg)
}

// executeAuthorizedModelRequestWithPlan runs the provider loop with a cache
// plan already computed by the caller. Reusing the plan avoids re-normalizing
// and re-hashing large request bodies (and re-applying the output ceiling) on
// every cache miss.
func executeAuthorizedModelRequestWithPlan(ctx context.Context, r *http.Request, reg *im.LLMProviderRegistry, model *llmservice.AuthorizedModel, body map[string]any, externalModel string, promptCache llmPromptCacheStore, plan hubPromptCachePlan, cacheCfg HubLLMPromptCacheConfig) (authorizedModelForwardResult, error) {
	if respBody, statusCode, providerID, serviceGroupIDs, usageStat, ok, err := getCachedAuthorizedModelResponseWithPlan(ctx, promptCache, plan, externalModel); err != nil {
		return authorizedModelForwardResult{}, err
	} else if ok {
		logHubAuthorizedModelPromptCacheEvent(ctx, "hit", true, model, externalModel, plan.cacheKey, providerID, "inner_hit", len(respBody))
		return authorizedModelForwardResult{respBody: respBody, statusCode: statusCode, providerID: providerID, serviceGroupIDs: serviceGroupIDs, usageStat: usageStat, localCacheHit: true}, nil
	}
	var lastErr error
	var lastBody []byte
	var lastStatus int
	var lastProviderID string
	// A sent reservation can be released only if every candidate was rejected
	// locally. As soon as any provider request may have been sent, later local
	// failures must not erase that ambiguity.
	allProviderDispatchesProvenAbsent := true
	request := r.Clone(ctx)
	orderedProviders := orderAuthorizedProviders(body, model, reg)
	for i, item := range orderedProviders {
		providerID := item.Route.ProviderID
		if shouldSkipFullAuthorizedProvider(orderedProviders, i, reg) {
			lastErr = fmt.Errorf("provider %q is at concurrency limit", providerID)
			lastProviderID = providerID
			continue
		}
		if IsMaClawProviderRequest(providerID) {
			serviceGroupIDs := officialForwardServiceGroupIDs(model, providerID)
			chargedIDs := llmservice.ChargedServiceGroupIDs(model, providerID)
			fwdBody := rewriteOfficialForwardBody(body, model, providerID)
			respBody, statusCode, noUpstreamDispatch, fwdErr := forwardMaClawOfficialRequestWithCompatRetry(ctx, fwdBody, store.TenantIDFromContext(ctx), serviceGroupIDs)
			if !noUpstreamDispatch {
				noteOfficialDispatchObserved(ctx)
				allProviderDispatchesProvenAbsent = false
			}
			if fwdErr != nil {
				lastErr = fwdErr
				lastBody = respBody
				lastStatus = statusCode
				lastProviderID = providerID
				continue
			}
			if shouldTryNextProviderStatusForProvider(providerID, statusCode) {
				lastBody = respBody
				lastStatus = statusCode
				lastProviderID = providerID
				lastErr = fmt.Errorf("provider %q returned http %d", providerID, statusCode)
				log.Printf("[LLM-V1] provider %q returned %d, trying next provider", providerID, statusCode)
				continue
			}
			usageStat := parseUsageStats(respBody)
			if isTerminalProviderStatus(providerID, statusCode) {
				return authorizedModelForwardResult{
					respBody:        respBody,
					statusCode:      statusCode,
					providerID:      providerID,
					serviceGroupIDs: chargedIDs,
					usageStat:       usageStat,
					localCacheHit:   false,
				}, nil
			}
			_ = putCachedAuthorizedModelResponseWithPlan(ctx, promptCache, plan, model, externalModel, respBody, statusCode, providerID, chargedIDs, usageStat, cacheCfg)
			return authorizedModelForwardResult{
				respBody:        respBody,
				statusCode:      statusCode,
				providerID:      providerID,
				serviceGroupIDs: chargedIDs,
				usageStat:       usageStat,
				localCacheHit:   false,
			}, nil
		}
		provider := reg.FindProvider(providerID)
		if provider == nil {
			lastErr = fmt.Errorf("provider %q not configured", providerID)
			continue
		}
		if gateErr := globalProviderResilience.beforeAttempt(provider); gateErr != nil {
			lastErr = gateErr
			lastProviderID = provider.ID
			continue
		}
		// The generic provider path has no local no-dispatch acknowledgement;
		// once it reaches forwardLLMRequest its network result is ambiguous.
		noteOfficialDispatchObserved(ctx)
		allProviderDispatchesProvenAbsent = false
		respBody, statusCode, err := forwardLLMRequest(request, provider, body, externalModel)
		if shouldCountProviderFailure(statusCode, err) {
			globalProviderResilience.recordFailure(provider)
		} else {
			globalProviderResilience.recordSuccess(provider.ID)
		}
		if err != nil {
			lastErr = err
			lastBody = respBody
			lastStatus = statusCode
			lastProviderID = provider.ID
			continue
		}
		if statusCode >= 500 || statusCode == http.StatusNotFound || statusCode == http.StatusUnprocessableEntity ||
			statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden ||
			statusCode == http.StatusTooManyRequests {
			lastBody = respBody
			lastStatus = statusCode
			lastProviderID = provider.ID
			lastErr = fmt.Errorf("provider %q returned http %d", provider.ID, statusCode)
			log.Printf("[LLM-V1] provider %q returned %d, trying next provider", provider.ID, statusCode)
			continue
		}
		usageStat := applyProviderUsageCost(parseUsageStats(respBody), provider)
		serviceGroupIDs := llmservice.ChargedServiceGroupIDs(model, provider.ID)
		_ = putCachedAuthorizedModelResponseWithPlan(ctx, promptCache, plan, model, externalModel, respBody, statusCode, provider.ID, serviceGroupIDs, usageStat, cacheCfg)
		return authorizedModelForwardResult{
			respBody:        respBody,
			statusCode:      statusCode,
			providerID:      provider.ID,
			serviceGroupIDs: serviceGroupIDs,
			usageStat:       usageStat,
			localCacheHit:   false,
		}, nil
	}
	if fb, fallbackBody := availabilityFallbackAttempt(model, body, lastStatus, lastErr); fb != nil {
		ctx, r = bindAvailabilityFallbackMeta(ctx, r, fb.Name)
		return executeAuthorizedModelRequestWithCache(ctx, r, reg, fb, fallbackBody, fb.Name, promptCache, cacheCfg)
	}
	if lastBody != nil && lastStatus > 0 {
		// An HTTP response (including a 4xx validation error) proves that the
		// request crossed Hub's dispatch boundary. Do not later classify it as a
		// local no-dispatch failure merely because no provider was successful.
		noteOfficialDispatchObserved(ctx)
		if allProviderDispatchesProvenAbsent {
			allProviderDispatchesProvenAbsent = false
		}
		return authorizedModelForwardResult{respBody: lastBody, statusCode: lastStatus, providerID: lastProviderID}, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no authorized providers available for model %q", model.Name)
	}
	if allProviderDispatchesProvenAbsent {
		noteOfficialNoUpstreamDispatch(ctx, true)
	}
	return authorizedModelForwardResult{respBody: lastBody, statusCode: lastStatus, providerID: lastProviderID}, lastErr
}

func forwardMaClawOfficialRequestWithCompatRetry(ctx context.Context, body map[string]any, tenantID string, serviceGroupIDs []string) ([]byte, int, bool, error) {
	// Compatibility retries may make more than one official request. Preserve
	// the strongest safety fact across them: a later local rejection cannot
	// erase an earlier HTTP dispatch that returned 400.
	anyPotentialDispatch := false
	forwardQuoted := func(candidate map[string]any) ([]byte, int, bool, error) {
		payload, err := json.Marshal(candidate)
		if err != nil {
			return nil, 0, true, fmt.Errorf("marshal maclaw official request: %w", err)
		}
		if quote, ok := snapshotOfficialForwardQuote(ctx); ok && reflect.DeepEqual(candidate, body) && officialAdmissionQuoteApplies(ctx) {
			result, err := ForwardViaMaClawDetailedWithQuote(ctx, quote, payload, tenantID, serviceGroupIDs...)
			return result.Body, result.StatusCode, result.NoUpstreamDispatch, err
		}
		if _, quotedAtAdmission := snapshotOfficialForwardQuote(ctx); !quotedAtAdmission {
			respBody, statusCode, err := ForwardViaMaClaw(ctx, payload, tenantID, serviceGroupIDs...)
			return respBody, statusCode, false, err
		}
		// The admission quote belongs to the selected tier. A fallback tier has
		// to be quoted again, and its output ceiling has to fit inside the hold
		// already taken for this request. A same-tier sanitized retry still
		// takes the requote below: its model and ceiling did not change.
		if !officialAdmissionQuoteApplies(ctx) {
			quote, fitErr := refitOfficialFallbackBodyToHold(ctx, candidate, tenantID, serviceGroupIDs)
			if fitErr != nil {
				if strings.Contains(fitErr.Error(), "quote HTTP 404") {
					respBody, statusCode, err := ForwardViaMaClaw(ctx, payload, tenantID, serviceGroupIDs...)
					return respBody, statusCode, false, err
				}
				return nil, 0, true, fitErr
			}
			payload, err = json.Marshal(candidate)
			if err != nil {
				return nil, 0, true, fmt.Errorf("marshal maclaw official request: %w", err)
			}
			rememberOfficialForwardQuoteForResolved(ctx, quote)
			result, err := ForwardViaMaClawDetailedWithQuote(ctx, quote, payload, tenantID, serviceGroupIDs...)
			return result.Body, result.StatusCode, result.NoUpstreamDispatch, err
		}
		quote, err := QuoteViaMaClaw(ctx, payload, tenantID, serviceGroupIDs...)
		if err != nil {
			// Rolling deployment compatibility: a HubCenter without the quote
			// endpoint cannot honor a route lock yet, so retain the historical
			// forward path instead of turning every existing official route into a
			// 502. New HubCenters always take the locked path above.
			if strings.Contains(err.Error(), "quote HTTP 404") {
				respBody, statusCode, err := ForwardViaMaClaw(ctx, payload, tenantID, serviceGroupIDs...)
				return respBody, statusCode, false, err
			}
			return nil, 0, true, err
		}
		rememberOfficialForwardQuoteForResolved(ctx, quote)
		result, err := ForwardViaMaClawDetailedWithQuote(ctx, quote, payload, tenantID, serviceGroupIDs...)
		return result.Body, result.StatusCode, result.NoUpstreamDispatch, err
	}
	forwardAttempt := func(candidate map[string]any) ([]byte, int, bool, error) {
		respBody, statusCode, noUpstreamDispatch, err := forwardQuoted(candidate)
		if !noUpstreamDispatch {
			anyPotentialDispatch = true
		}
		return respBody, statusCode, noUpstreamDispatch, err
	}
	respBody, statusCode, noUpstreamDispatch, err := forwardAttempt(body)
	if err != nil || statusCode != http.StatusBadRequest {
		return respBody, statusCode, noUpstreamDispatch && !anyPotentialDispatch, err
	}
	if retryBody, ok := maclawOfficialSanitizedRetryBody(body); ok {
		log.Printf("[LLM-V1] maclaw official returned 400; retrying with sanitized OpenAI-compatible body")
		retryRespBody, retryStatusCode, retryNoUpstreamDispatch, retryErr := forwardAttempt(retryBody)
		if retryErr == nil && retryStatusCode != http.StatusBadRequest {
			return retryRespBody, retryStatusCode, retryNoUpstreamDispatch && !anyPotentialDispatch, nil
		}
		if retryErr != nil {
			return retryRespBody, retryStatusCode, retryNoUpstreamDispatch && !anyPotentialDispatch, retryErr
		}
		respBody, statusCode, noUpstreamDispatch = retryRespBody, retryStatusCode, retryNoUpstreamDispatch
	}
	if retryBody, ok := maclawOfficialToollessRetryBody(body); ok {
		log.Printf("[LLM-V1] maclaw official returned 400; retrying without tool schemas")
		retryRespBody, retryStatusCode, retryNoUpstreamDispatch, retryErr := forwardAttempt(retryBody)
		if retryErr == nil && retryStatusCode != http.StatusBadRequest {
			return retryRespBody, retryStatusCode, retryNoUpstreamDispatch && !anyPotentialDispatch, nil
		}
		if retryErr != nil {
			return retryRespBody, retryStatusCode, retryNoUpstreamDispatch && !anyPotentialDispatch, retryErr
		}
		respBody, statusCode, noUpstreamDispatch = retryRespBody, retryStatusCode, retryNoUpstreamDispatch
	}
	return respBody, statusCode, noUpstreamDispatch && !anyPotentialDispatch, nil
}

func maclawOfficialSanitizedRetryBody(body map[string]any) (map[string]any, bool) {
	if !maclawOfficialBodyHasCompatRisk(body) || maclawOfficialBodyHasSemanticContract(body) {
		return nil, false
	}
	retry := cloneLLMEndpointBody(body)
	corelib.SanitizeCodeGenOpenAICompatBody(retry)
	return retry, true
}

func maclawOfficialToollessRetryBody(body map[string]any) (map[string]any, bool) {
	if !maclawOfficialBodyHasCompatRisk(body) || maclawOfficialBodyHasSemanticContract(body) || maclawOfficialBodyHasToolHistory(body) {
		return nil, false
	}
	retry := cloneLLMEndpointBody(body)
	for _, key := range []string{
		"tools",
		"tool_choice",
		"functions",
		"function_call",
		"parallel_tool_calls",
		"response_format",
		"stream_options",
	} {
		delete(retry, key)
	}
	return retry, true
}

// maclawOfficialBodyHasSemanticContract reports whether retrying with a
// rewritten payload would change the meaning of the request.  Tool schemas
// and structured output schemas are not optional transport decorations: they
// are the contract between the caller and the model.  In particular, falling
// back to a request without them can turn an authorized tool turn into a
// tool-less turn, or make an intent-classifier result unparseable while still
// returning HTTP 200.
//
// Compatibility retries may only remove ancillary OpenAI extensions.  If the
// selected upstream cannot accept a semantic contract, surface that capability
// error (or allow the normal provider selection to choose another provider)
// instead of silently sending a different request.
func maclawOfficialBodyHasSemanticContract(body map[string]any) bool {
	for _, key := range []string{
		"tools",
		"tool_choice",
		"functions",
		"function_call",
		"parallel_tool_calls",
		"response_format",
	} {
		if _, ok := body[key]; ok {
			return true
		}
	}
	return false
}

func maclawOfficialBodyHasCompatRisk(body map[string]any) bool {
	for _, key := range []string{
		"tools",
		"tool_choice",
		"functions",
		"function_call",
		"parallel_tool_calls",
		"response_format",
		"stream_options",
	} {
		if _, ok := body[key]; ok {
			return true
		}
	}
	return false
}

func maclawOfficialBodyHasToolHistory(body map[string]any) bool {
	messages, ok := body["messages"].([]any)
	if !ok {
		if items, ok := body["messages"].([]interface{}); ok {
			messages = items
		}
	}
	for _, item := range messages {
		msg, ok := item.(map[string]any)
		if !ok {
			if m, ok := item.(map[string]interface{}); ok {
				msg = m
			} else {
				continue
			}
		}
		role := strings.TrimSpace(fmt.Sprint(msg["role"]))
		if role == "tool" || role == "function" {
			return true
		}
		if calls, ok := msg["tool_calls"]; ok && maclawOfficialToolFieldPresent(calls) {
			return true
		}
		if call, ok := msg["function_call"]; ok && maclawOfficialToolFieldPresent(call) {
			return true
		}
	}
	return false
}

func maclawOfficialToolFieldPresent(value any) bool {
	if value == nil {
		return false
	}
	switch v := value.(type) {
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	case string:
		return strings.TrimSpace(v) != ""
	default:
		rv := reflect.ValueOf(value)
		return rv.IsValid() && !rv.IsZero()
	}
}

func shouldTryNextProviderStatus(statusCode int) bool {
	return statusCode >= 500 ||
		statusCode == http.StatusNotFound ||
		statusCode == http.StatusUnprocessableEntity ||
		statusCode == http.StatusUnauthorized ||
		statusCode == http.StatusForbidden ||
		statusCode == http.StatusTooManyRequests
}

func shouldTryNextProviderStatusForProvider(providerID string, statusCode int) bool {
	if isTerminalProviderStatus(providerID, statusCode) {
		return false
	}
	return shouldTryNextProviderStatus(statusCode)
}

func isTerminalProviderStatus(providerID string, statusCode int) bool {
	if !IsMaClawProviderRequest(providerID) {
		return false
	}
	return statusCode == http.StatusUnauthorized ||
		statusCode == http.StatusForbidden ||
		statusCode == http.StatusTooManyRequests
}

func llmUpstreamFailedMessage(err error) string {
	if err == nil {
		return "upstream request failed"
	}
	if msg := corellm.UserFacingError(err); msg != "" {
		return msg
	}
	return err.Error()
}

func providerAuthOrRateError(statusCode int, providerID string, respBody []byte) (int, string, string) {
	providerName := strings.TrimSpace(providerID)
	if providerName == "" {
		providerName = "unknown"
	}
	upstreamMsg := extractUpstreamErrorMessage(respBody)
	if upstreamMsg == "" {
		upstreamMsg = strings.TrimSpace(string(respBody))
		if upstreamMsg == "<nil>" {
			upstreamMsg = ""
		}
		if len(upstreamMsg) > 200 {
			upstreamMsg = upstreamMsg[:200] + "..."
		}
	}
	appendDetail := func(detail string) string {
		if upstreamMsg != "" {
			return detail + " (" + upstreamMsg + ")"
		}
		return detail
	}
	if IsMaClawProviderRequest(providerName) {
		switch statusCode {
		case http.StatusTooManyRequests:
			return http.StatusTooManyRequests, "LLM_OFFICIAL_RATE_LIMITED", appendDetail("MaClaw official service is rate limited")
		case http.StatusUnauthorized:
			return http.StatusBadGateway, "LLM_OFFICIAL_AUTH_FAILED", appendDetail("MaClaw official service rejected Hub credentials")
		default:
			return http.StatusForbidden, "LLM_OFFICIAL_AUTHORIZATION_DENIED", appendDetail("MaClaw official service denied this tenant authorization")
		}
	}
	switch statusCode {
	case http.StatusTooManyRequests:
		return http.StatusTooManyRequests, "LLM_UPSTREAM_RATE_LIMITED", appendDetail(fmt.Sprintf("upstream LLM provider %q is rate limited", providerName))
	case http.StatusUnauthorized:
		return http.StatusBadGateway, "LLM_UPSTREAM_AUTH_FAILED", appendDetail(fmt.Sprintf("upstream LLM provider %q rejected the configured API key", providerName))
	default:
		return http.StatusBadGateway, "LLM_UPSTREAM_AUTH_FAILED", appendDetail(fmt.Sprintf("upstream LLM provider %q denied access for the configured API key or model", providerName))
	}
}

func firstPromptCacheSource(sources []any) llmPromptCacheStore {
	for _, source := range sources {
		if cache, ok := source.(llmPromptCacheStore); ok && cache != nil {
			return cache
		}
	}
	return nil
}

func hubProviderDispatchMetas(reg *im.LLMProviderRegistry) map[string]llmpool.ProviderDispatchMeta {
	if reg == nil {
		return nil
	}
	metas := make(map[string]llmpool.ProviderDispatchMeta, len(reg.Providers))
	for i, provider := range reg.Providers {
		id := strings.TrimSpace(provider.ID)
		if id == "" {
			continue
		}
		metas[strings.ToLower(id)] = llmpool.ProviderDispatchMeta{
			ID:             id,
			Sequence:       i + 1,
			MaxConcurrency: provider.MaxConcurrency,
			Billing:        provider.BillingPolicy(),
			SkipWRR:        hubProviderSkipWRR(&provider),
		}
	}
	return metas
}

func availabilityFallbackAttempt(model *llmservice.AuthorizedModel, body map[string]any, statusCode int, err error) (*llmservice.AuthorizedModel, map[string]any) {
	if !shouldRetryOfficialAvailabilityFallback(statusCode, err) {
		return nil, nil
	}
	fb := nextAvailabilityFallbackModel(model)
	if fb == nil {
		return nil, nil
	}
	log.Printf("[LLM-V1] model %q unavailable (status=%d err=%v), trying availability fallback %q", strings.TrimSpace(model.Name), statusCode, err, fb.Name)
	return fb, rewriteAvailabilityFallbackModel(body, fb.Name)
}

func rewriteAvailabilityFallbackModel(body map[string]any, modelName string) map[string]any {
	fallbackBody := cloneLLMEndpointBody(body)
	if fallbackBody == nil {
		fallbackBody = map[string]any{}
	}
	fallbackBody["model"] = modelName
	return fallbackBody
}

func bindAvailabilityFallbackMeta(ctx context.Context, r *http.Request, modelName string) (context.Context, *http.Request) {
	modelName = strings.TrimSpace(modelName)
	if ctx == nil && r != nil {
		ctx = r.Context()
	}
	if modelName == "" || ctx == nil {
		return ctx, r
	}
	meta := llmservice.OfficialForwardMetaFrom(ctx)
	if r != nil {
		if src := llmservice.OfficialForwardMetaFrom(r.Context()); strings.TrimSpace(meta.RequestID) == "" && strings.TrimSpace(src.RequestID) != "" {
			meta = src
		}
	}
	meta.ResolvedModel = modelName
	ctx = llmservice.WithOfficialForwardMeta(ctx, meta)
	if r != nil {
		r = r.WithContext(ctx)
	}
	return ctx, r
}

func shouldRetryOfficialAvailabilityFallback(statusCode int, err error) bool {
	if err != nil && statusCode == 0 {
		return true
	}
	return statusCode >= 500 ||
		statusCode == http.StatusNotFound ||
		statusCode == http.StatusUnprocessableEntity ||
		statusCode == http.StatusUnauthorized ||
		statusCode == http.StatusForbidden ||
		statusCode == http.StatusTooManyRequests
}

func nextAvailabilityFallbackModel(model *llmservice.AuthorizedModel) *llmservice.AuthorizedModel {
	if model == nil || len(model.AvailabilityFallbacks) == 0 {
		return nil
	}
	fb := llmservice.CloneAuthorizedModel(&model.AvailabilityFallbacks[0])
	if fb == nil {
		return nil
	}
	if len(model.AvailabilityFallbacks) > 1 {
		fb.AvailabilityFallbacks = make([]llmservice.AuthorizedModel, 0, len(model.AvailabilityFallbacks)-1)
		for i := 1; i < len(model.AvailabilityFallbacks); i++ {
			next := llmservice.CloneAuthorizedModel(&model.AvailabilityFallbacks[i])
			if next == nil {
				continue
			}
			next.AvailabilityFallbacks = nil
			fb.AvailabilityFallbacks = append(fb.AvailabilityFallbacks, *next)
		}
	} else {
		fb.AvailabilityFallbacks = nil
	}
	return fb
}

func orderAuthorizedProviders(body map[string]any, model *llmservice.AuthorizedModel, reg *im.LLMProviderRegistry) []llmpool.BalancedRoute {
	return orderAuthorizedProvidersInPool(body, model, hubProviderDispatchMetas(reg), "")
}

func orderAuthorizedChatStreamProviders(body map[string]any, model *llmservice.AuthorizedModel, reg *im.LLMProviderRegistry) []llmpool.BalancedRoute {
	return orderAuthorizedProvidersInPool(body, model, hubStreamDispatchMetas(reg, hubProviderSupportsChatStream), "stream")
}

func orderAuthorizedResponsesStreamProviders(body map[string]any, model *llmservice.AuthorizedModel, reg *im.LLMProviderRegistry) []llmpool.BalancedRoute {
	return orderAuthorizedProvidersInPool(body, model, hubStreamDispatchMetas(reg, hubProviderSupportsResponsesStream), "responses-stream")
}

func orderAuthorizedProvidersInPool(body map[string]any, model *llmservice.AuthorizedModel, metas map[string]llmpool.ProviderDispatchMeta, poolSuffix string) []llmpool.BalancedRoute {
	return llmservice.OrderProvidersForRequestWithMetaInPool(body, model, ensureHubDispatchMetas(model, metas), time.Now(), hubDispatchPool(model, poolSuffix))
}

func ensureHubDispatchMetas(model *llmservice.AuthorizedModel, metas map[string]llmpool.ProviderDispatchMeta) map[string]llmpool.ProviderDispatchMeta {
	if model == nil || len(model.ProviderIDs) == 0 {
		return metas
	}
	if metas == nil {
		metas = make(map[string]llmpool.ProviderDispatchMeta, len(model.ProviderIDs))
	}
	for i, providerID := range model.ProviderIDs {
		id := strings.TrimSpace(providerID)
		if id == "" {
			continue
		}
		key := strings.ToLower(id)
		if _, ok := metas[key]; ok {
			continue
		}
		// Unknown IDs stay in failover order but must not take WRR slots.
		// MaClaw official is virtual and is often absent from the local registry.
		metas[key] = llmpool.ProviderDispatchMeta{
			ID:       id,
			Sequence: i + 1,
			SkipWRR:  !IsMaClawProviderRequest(id),
		}
	}
	return metas
}

func hubDispatchPool(model *llmservice.AuthorizedModel, suffix string) string {
	pool := ""
	if model != nil {
		pool = strings.TrimSpace(model.Name)
	}
	suffix = strings.TrimSpace(suffix)
	if suffix == "" {
		return pool
	}
	if pool == "" {
		return suffix
	}
	return pool + "\x1e" + suffix
}

func hubStreamDispatchMetas(reg *im.LLMProviderRegistry, accept func(*im.LLMProvider) bool) map[string]llmpool.ProviderDispatchMeta {
	metas := hubProviderDispatchMetas(reg)
	if accept == nil {
		return metas
	}
	for key, meta := range metas {
		if IsMaClawProviderRequest(meta.ID) {
			continue
		}
		if !accept(reg.FindProvider(meta.ID)) {
			meta.SkipWRR = true
			metas[key] = meta
		}
	}
	return metas
}

func hubProviderSupportsChatStream(provider *im.LLMProvider) bool {
	if provider == nil || normalizeProviderWireAPI(provider.WireAPI) != "chat" {
		return false
	}
	protocol := normalizeProviderProtocol(provider.Protocol)
	return protocol == "openai" || protocol == "anthropic"
}

func hubProviderSupportsResponsesStream(provider *im.LLMProvider) bool {
	if provider == nil {
		return false
	}
	protocol := normalizeProviderProtocol(provider.Protocol)
	wire := normalizeProviderWireAPI(provider.WireAPI)
	switch protocol {
	case "openai":
		return wire == "chat" || wire == "responses"
	case "anthropic":
		return wire == "chat"
	default:
		return false
	}
}

func hubProviderAtCapacity(provider *im.LLMProvider) bool {
	if provider == nil {
		return false
	}
	return globalProviderConcurrency.atCapacity(provider.ID, provider.MaxConcurrency)
}

func lbAnnotationAt(annotations []llmpool.ProviderLBAnnotation, index int) llmpool.ProviderLBAnnotation {
	if index < 0 || index >= len(annotations) {
		return llmpool.ProviderLBAnnotation{}
	}
	return annotations[index]
}

func hubProviderSkipWRR(provider *im.LLMProvider) bool {
	if provider == nil {
		return false
	}
	return globalProviderResilience.snapshot(provider).CircuitOpen
}

func hubProviderBackingOff(provider *im.LLMProvider) bool {
	if provider == nil {
		return false
	}
	snap := globalProviderResilience.snapshot(provider)
	return !snap.BackoffUntil.IsZero() && time.Now().Before(snap.BackoffUntil)
}

func hubProviderCannotAccept(provider *im.LLMProvider) bool {
	if provider == nil {
		return true
	}
	return hubProviderAtCapacity(provider) || hubProviderSkipWRR(provider) || hubProviderBackingOff(provider)
}

func applyLiveHubSkipWRR(routes []llmpool.BalancedRoute, reg *im.LLMProviderRegistry) {
	if reg == nil {
		return
	}
	for i := range routes {
		if routes[i].SkipWRR {
			continue
		}
		id := strings.TrimSpace(routes[i].Route.ProviderID)
		if id == "" || IsMaClawProviderRequest(id) {
			continue
		}
		if hubProviderSkipWRR(reg.FindProvider(id)) {
			routes[i].SkipWRR = true
		}
	}
}

func shouldSkipFullAuthorizedProvider(routes []llmpool.BalancedRoute, index int, reg *im.LLMProviderRegistry) bool {
	if index < 0 || index >= len(routes) {
		return false
	}
	applyLiveHubSkipWRR(routes, reg)
	id := strings.TrimSpace(routes[index].Route.ProviderID)
	var provider *im.LLMProvider
	if reg != nil && id != "" && !IsMaClawProviderRequest(id) {
		provider = reg.FindProvider(id)
	}
	if llmpool.ShouldSkipFullBandMember(routes, index, func(pid string) bool {
		if IsMaClawProviderRequest(pid) {
			return false
		}
		if reg == nil {
			return false
		}
		return hubProviderCannotAccept(reg.FindProvider(pid))
	}) {
		return true
	}
	// Circuit-open / ineligible members may reach BeforeAttempt, but they
	// must not block on acquire. Only the WRR winner may queue.
	return routes[index].SkipWRR && hubProviderAtCapacity(provider)
}

func applyProviderUsageCost(usage corelib.TokenUsageStat, provider *im.LLMProvider) corelib.TokenUsageStat {
	inputPrice := corelib.DefaultLLMInputPricePerMTokensRMB
	outputPrice := corelib.DefaultLLMOutputPricePerMTokensRMB
	cacheReadPrice := inputPrice / 10
	cacheWritePrice := inputPrice
	if provider != nil {
		inputPrice = corelib.NormalizeLLMTokenPricePerMTokensRMB(provider.InputPricePerMTokensRMB, inputPrice)
		outputPrice = corelib.NormalizeLLMTokenPricePerMTokensRMB(provider.OutputPricePerMTokensRMB, outputPrice)
		cacheReadPrice = inputPrice / 10
		cacheWritePrice = inputPrice
		// Local providers may carry the same per-10K directional pricing as
		// HubCenter. Use it when present; otherwise retain the legacy provider
		// fields and their cache defaults (read=input/10, write=input). An
		// explicitly configured zero cache price is honored as a free direction,
		// so presence must be captured before defaults fill the nil fields.
		cacheReadSet := provider.TokenPricing.CacheReadRMBPer10K != nil
		cacheWriteSet := provider.TokenPricing.CacheWriteRMBPer10K != nil
		pricing := provider.TokenPricing.WithCachePricingDefaults()
		cacheReadRMB := llmpool.OptionalTokenPriceValue(pricing.CacheReadRMBPer10K)
		cacheWriteRMB := llmpool.OptionalTokenPriceValue(pricing.CacheWriteRMBPer10K)
		if pricing.Version != "" || pricing.InputRMBPer10K > 0 || pricing.OutputRMBPer10K > 0 || cacheReadSet || cacheWriteSet {
			// A partial TokenPricing block may only provide cache prices. Do not
			// let absent zero-valued base RMB fields erase the provider's legacy
			// input/output prices.
			if pricing.InputRMBPer10K > 0 {
				inputPrice = corelib.NormalizeLLMTokenPricePerMTokensRMB(pricing.InputRMBPer10K*100, inputPrice)
			}
			if pricing.OutputRMBPer10K > 0 {
				outputPrice = corelib.NormalizeLLMTokenPricePerMTokensRMB(pricing.OutputRMBPer10K*100, outputPrice)
			}
			// Unset cache directions keep the legacy defaults derived from the
			// effective input price; only an explicitly configured value
			// (including zero, a deliberate free direction) replaces them.
			if cacheReadSet || cacheReadRMB > 0 {
				cacheReadPrice = corelib.NormalizeLLMTokenPricePerMTokensRMB(cacheReadRMB*100, inputPrice/10)
			}
			if cacheWriteSet || cacheWriteRMB > 0 {
				cacheWritePrice = corelib.NormalizeLLMTokenPricePerMTokensRMB(cacheWriteRMB*100, inputPrice)
			}
		}
	}
	usage.InputPricePerMTokensRMB = inputPrice
	usage.OutputPricePerMTokensRMB = outputPrice
	usage.CacheReadPricePerMTokensRMB = cacheReadPrice
	usage.CacheWritePricePerMTokensRMB = cacheWritePrice
	usage.InputCostRMB, usage.OutputCostRMB, usage.CacheReadCostRMB, usage.CacheWriteCostRMB = calculateLLMCostRMBWithCache(usage.InputTokens, usage.OutputTokens, usage.CachedInputTokens, usage.CacheWriteTokens, inputPrice, outputPrice, cacheReadPrice, cacheWritePrice)
	usage.TotalCostRMB = usage.InputCostRMB + usage.CacheReadCostRMB + usage.CacheWriteCostRMB + usage.OutputCostRMB
	return usage
}

func registryResponse(r *http.Request, reg *im.LLMProviderRegistry, serviceReg *llmservice.Registry, warnings []string) llmProviderRegistryResponse {
	usageByProvider := filterRemoteCodingToolTokenUsage(reg.TokenUsage)
	lbInputs := make([]llmpool.ProviderLBInput, len(reg.Providers))
	for i, p := range reg.Providers {
		lbInputs[i] = llmpool.ProviderLBInput{ID: p.ID, Billing: p.BillingPolicy()}
	}
	lbAnnotations := llmpool.AnnotateProviderLBGroups(lbInputs, time.Now())
	providers := make([]any, 0, len(reg.Providers))
	availableModels := make([]string, 0, len(reg.Providers))
	seenModels := map[string]struct{}{}
	for i, p := range reg.Providers {
		usage := corelib.TokenUsageStat{}
		if stat := usageByProvider[p.ID]; stat != nil {
			usage = *stat
		}
		wireAPI := normalizeProviderWireAPI(p.WireAPI)
		snapshot := globalProviderConcurrency.snapshot(p.ID, p.MaxConcurrency, p.MaxQueueWaiters, p.QueueTimeoutMS)
		resilience := globalProviderResilience.snapshot(&p)
		ann := lbAnnotationAt(lbAnnotations, i)
		providerItem := map[string]any{
			"id":                            p.ID,
			"name":                          p.Name,
			"api_url":                       p.APIURL,
			"api_key":                       "",
			"has_api_key":                   p.APIKey != "",
			"model":                         p.Model,
			"protocol":                      normalizeProviderProtocol(p.Protocol),
			"wire_api":                      wireAPI,
			"agent_type":                    strings.TrimSpace(p.AgentType),
			"input_price_per_m_tokens_rmb":  p.InputPricePerMTokensRMB,
			"output_price_per_m_tokens_rmb": p.OutputPricePerMTokensRMB,
			"token_pricing":                 p.TokenPricing,
			"timezone":                      p.Timezone,
			"credit_multiplier":             p.CreditMultiplier,
			"credit_multiplier_schedule":    p.CreditMultiplierSchedule,
			"current_multiplier":            ann.CurrentMultiplier,
			"lb_group":                      ann.LBGroup,
			"lb_group_size":                 ann.LBGroupSize,
			"lb_eligible":                   ann.LBEligible,
			"max_concurrency":               p.MaxConcurrency,
			"max_queue_waiters":             p.MaxQueueWaiters,
			"queue_timeout_ms":              p.QueueTimeoutMS,
			"circuit_breaker_threshold":     p.CircuitBreakerThreshold,
			"circuit_breaker_cooldown_ms":   p.CircuitBreakerCooldownMS,
			"failure_backoff_base_ms":       p.FailureBackoffBaseMS,
			"failure_backoff_max_ms":        p.FailureBackoffMaxMS,
			"in_flight":                     snapshot.InFlight,
			"queue_waiters":                 snapshot.QueueWaiters,
			"consecutive_failures":          resilience.ConsecutiveFailures,
			"circuit_open":                  resilience.CircuitOpen,
			"circuit_open_until":            resilience.CircuitOpenUntil,
			"backoff_until":                 resilience.BackoffUntil,
			"usage":                         usage,
		}
		if len(p.ExtraBody) > 0 {
			providerItem["extra_body"] = p.ExtraBody
		}
		if strings.TrimSpace(p.ExtraBodyPriority) != "" {
			providerItem["extra_body_priority"] = p.ExtraBodyPriority
		}
		if len(p.DropFields) > 0 {
			providerItem["drop_fields"] = append([]string(nil), p.DropFields...)
		}
		providers = append(providers, providerItem)
		if _, ok := seenModels[p.ID]; !ok && p.ID != "" {
			availableModels = append(availableModels, p.ID)
			seenModels[p.ID] = struct{}{}
		}
	}
	sort.Strings(availableModels)
	base := externalLLMBaseURL(r)
	mergedHints := []string{
		"Use model=<provider id> to select a configured provider on the unified endpoint.",
		"If model is omitted, the current default provider is used.",
		"Public LLM endpoints require a viewer Bearer token from hub email sign-in; do not distribute upstream provider API keys.",
	}
	for _, warning := range warnings {
		warning = strings.TrimSpace(warning)
		if warning == "" {
			continue
		}
		mergedHints = append(mergedHints, "Warning: "+warning)
	}
	// ServiceAvailable: the LLM service has at least one routable path.
	// True when either local providers are configured, OR the service registry
	// contains a model service group with at least one built-in provider route.
	serviceAvailable := len(reg.Providers) > 0
	if !serviceAvailable {
		serviceAvailable = llmservice.HasBuiltinProviderRoute(serviceReg)
	}
	return llmProviderRegistryResponse{
		Enabled:                  reg.Enabled,
		CurrentProviderID:        reg.CurrentProviderID,
		SmartRouteSingleDevice:   reg.SmartRouteSingleDevice,
		DownstreamMaxConcurrency: reg.DownstreamMaxConcurrency,
		UpstreamTimeoutSec:       reg.UpstreamTimeoutSec,
		UserRateLimitPerMinute:   reg.UserRateLimitPerMinute,
		UserRateLimitBurst:       reg.UserRateLimitBurst,
		UserRateLimitMaxWaitMS:   reg.UserRateLimitMaxWaitMS,
		Providers:                providers,
		ExposeAPIBaseURL:         base,
		ExposeBaseURL:            base + "/chat/completions",
		ExposeModelsURL:          base + "/models",
		AvailableModels:          availableModels,
		AuthMode:                 "viewer_bearer_token",
		AuthHint:                 "Use Authorization: Bearer <token>. Service-group API keys authenticate as sys_user and are limited to the selected service group. Viewer tokens from hub email sign-in still work.",
		Hints:                    mergedHints,
		Warnings:                 append([]string(nil), warnings...),
		ServiceAvailable:         serviceAvailable,
	}
}

func toLLMServiceAdminResponse(r *http.Request, reg *llmservice.Registry, providerLinkIssues []string) llmServiceAdminResponse {
	includeCards := !strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_cards")), "false")
	cards := make([]map[string]any, 0)
	if includeCards {
		cards = make([]map[string]any, 0, len(reg.Cards))
		for _, card := range reg.Cards {
			cards = append(cards, map[string]any{
				"id":                card.ID,
				"label":             card.Label,
				"service_group_ids": card.ServiceGroupIDs,
				"duration_days":     card.DurationDays,
				"credits":           card.Credits,
				"period_limits":     card.PeriodLimits,
				"created_at":        card.CreatedAt,
				"redeemed_by_email": card.RedeemedByEmail,
				"redeemed_at":       card.RedeemedAt,
			})
		}
	}
	availableModels := make([]string, 0)
	seenModels := map[string]struct{}{}
	for _, group := range reg.ModelServiceGroups {
		for _, model := range group.Models {
			name := strings.TrimSpace(model.Name)
			if name == "" {
				continue
			}
			key := strings.ToLower(name)
			if _, ok := seenModels[key]; ok {
				continue
			}
			seenModels[key] = struct{}{}
			availableModels = append(availableModels, name)
		}
	}
	sort.Strings(availableModels)
	baseURL := externalLLMBaseURL(r)
	return llmServiceAdminResponse{
		ModelServiceGroups:          reg.ModelServiceGroups,
		GlobalServiceGroupIDs:       append([]string(nil), reg.GlobalServiceGroupIDs...),
		GroupBindings:               reg.GroupBindings,
		UserBindings:                reg.UserBindings,
		Cards:                       cards,
		Grants:                      reg.Grants,
		SystemDefaultServiceGroupID: reg.SystemDefaultServiceGroupID,
		DefaultNewUserServiceGroups: append([]string(nil), reg.DefaultNewUserServiceGroups...),
		DefaultNewUserDurationDays:  reg.DefaultNewUserDurationDays,
		DefaultNewUserCredits:       reg.DefaultNewUserCredits,
		DefaultNewUserBenefitMode:   reg.NewUserBenefitMode(),
		DefaultNewUserLimitCard:     reg.DefaultNewUserLimitCard,
		DefaultModelRoles:           reg.DefaultModelRoles,
		TokensPerCredit:             reg.TokensPerCredit,
		ExposeAPIBaseURL:            baseURL,
		ExposeBaseURL:               strings.TrimRight(baseURL, "/") + "/chat/completions",
		ExposeModelsURL:             strings.TrimRight(baseURL, "/") + "/models",
		AvailableModels:             availableModels,
		ProviderLinkIssues:          append([]string(nil), providerLinkIssues...),
	}
}

func validateLLMServiceGroupReferences(reg *llmservice.Registry) []string {
	if reg == nil {
		return nil
	}
	issues := []string{}
	seenServiceGroups := map[string]string{}
	for _, group := range reg.ModelServiceGroups {
		id := strings.TrimSpace(group.ID)
		if id == "" {
			issues = append(issues, "model service group id is required")
			continue
		}
		key := strings.ToLower(id)
		if prev, ok := seenServiceGroups[key]; ok {
			issues = append(issues, fmt.Sprintf("duplicate model service group id: %s conflicts with %s", id, prev))
			continue
		}
		seenServiceGroups[key] = id
	}
	check := func(context string, ids []string) {
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if reg.FindModelServiceGroup(id) == nil {
				issues = append(issues, fmt.Sprintf("%s references unknown service group: %s", context, id))
			}
		}
	}
	check("global service groups", reg.GlobalServiceGroupIDs)
	check("system default service group", []string{reg.SystemDefaultServiceGroupID})
	check("new-user default grants", reg.DefaultNewUserServiceGroups)
	check("new-user limit card", reg.DefaultNewUserLimitCard.ServiceGroupIDs)
	for _, binding := range reg.GroupBindings {
		label := strings.TrimSpace(binding.GroupID)
		if label == "" {
			label = "<empty>"
		}
		check(fmt.Sprintf("security group binding %q", label), binding.ServiceGroupIDs)
	}
	for _, binding := range reg.UserBindings {
		label := strings.TrimSpace(binding.Email)
		if label == "" {
			label = "<empty>"
		}
		check(fmt.Sprintf("user binding %q", label), binding.ServiceGroupIDs)
	}
	for _, card := range reg.Cards {
		label := strings.TrimSpace(card.Label)
		if label == "" {
			label = strings.TrimSpace(card.ID)
		}
		if label == "" {
			label = "<empty>"
		}
		check(fmt.Sprintf("service exchange card %q", label), card.ServiceGroupIDs)
	}
	for _, grant := range reg.Grants {
		id := strings.TrimSpace(grant.ServiceGroupID)
		if id == "" {
			continue
		}
		if reg.FindModelServiceGroup(id) == nil {
			label := strings.TrimSpace(grant.ID)
			if label == "" {
				label = strings.TrimSpace(grant.Email)
			}
			if label == "" {
				label = "<empty>"
			}
			issues = append(issues, fmt.Sprintf("grant %q references unknown service group: %s", label, id))
		}
	}
	return issues
}

// validateNewUserLimitCardServiceGroups ensures configured welcome-card
// targets still exist. Welcome cards are explicit per-user entitlements and
// may target both free and grant-required/recharge service groups.
func validateNewUserLimitCardServiceGroups(reg *llmservice.Registry) []string {
	if reg == nil {
		return nil
	}
	issues := make([]string, 0)
	for _, id := range reg.DefaultNewUserLimitCard.ServiceGroupIDs {
		group := reg.FindModelServiceGroup(id)
		if group == nil {
			// The general reference validator reports missing groups with its
			// established error code.
			continue
		}
	}
	return issues
}

func collectSecurityGroupIDs(ctx context.Context, securitySvc *security.SecurityService) (map[string]struct{}, error) {
	if securitySvc == nil {
		return nil, nil
	}
	tree, err := securitySvc.GetGroupTree(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]struct{}{}
	var walk func(node *security.GroupTreeNode)
	walk = func(node *security.GroupTreeNode) {
		if node == nil {
			return
		}
		id := strings.TrimSpace(node.ID)
		if id != "" {
			known[strings.ToLower(id)] = struct{}{}
		}
		for _, child := range node.Children {
			walk(child)
		}
	}
	walk(tree)
	return known, nil
}

func validateLLMServiceSecurityGroupReferences(reg *llmservice.Registry, knownGroupIDs map[string]struct{}) []string {
	if reg == nil || len(knownGroupIDs) == 0 {
		return nil
	}
	issues := []string{}
	for _, binding := range reg.GroupBindings {
		id := strings.TrimSpace(binding.GroupID)
		if id == "" {
			continue
		}
		if _, ok := knownGroupIDs[strings.ToLower(id)]; ok {
			continue
		}
		issues = append(issues, fmt.Sprintf("service group binding references unknown security group: %s", id))
	}
	return issues
}

func preserveCardHashes(next *llmservice.Registry, old *llmservice.Registry) {
	if next == nil || old == nil {
		return
	}
	oldByID := map[string]string{}
	for _, card := range old.Cards {
		oldByID[strings.TrimSpace(card.ID)] = strings.TrimSpace(card.CodeHash)
		if strings.TrimSpace(card.ID) == "" && strings.TrimSpace(card.CodeHash) != "" {
			oldByID[strings.TrimSpace(card.CodeHash)] = strings.TrimSpace(card.CodeHash)
		}
	}
	for i := range next.Cards {
		if strings.TrimSpace(next.Cards[i].CodeHash) != "" {
			continue
		}
		if hash := oldByID[strings.TrimSpace(next.Cards[i].ID)]; hash != "" {
			next.Cards[i].CodeHash = hash
		}
	}
}

func resolveAuthorizedModels(ctx context.Context, r *http.Request, system store.SystemSettingsRepository, securitySvc *security.SecurityService, userID string, email string) (*llmservice.ServiceStatus, []llmservice.AuthorizedModel, *im.LLMProviderRegistry, *llmservice.Registry, error) {
	providerReg, err := loadCachedLLMProviderRegistryReadOnly(ctx, system)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	status, models, serviceReg, err := resolveAuthorizedModelsWithProviderRegistry(ctx, r, system, securitySvc, userID, email, providerReg)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return status, models, providerReg, serviceReg, nil
}

// llmEndpointForcedServiceGroup pins a request to one group.
// An endpoint API key stays on the group that key was issued for.
// A viewer request that names system-free uses that reserved free group.
// The MaClaw official group is not forced. A GUI call and a bot on that
// route both resolve the caller's entitlements, then spend cards in the
// same order. The new-user benefit on system-free applies only to MaClaw
// GUI calls, which do not send the system-free pin.
func llmEndpointForcedServiceGroup(ctx context.Context, r *http.Request) (string, bool) {
	if apiKeyAuth, ok := llmEndpointAPIKeyAuthFromContext(ctx); ok {
		return apiKeyAuth.ServiceGroupID, true
	}
	if r != nil && llmservice.IsSystemFreeServiceGroup(r.Header.Get(llmpool.ServiceGroupIDHeader)) {
		return llmservice.SystemFreeServiceGroupID, true
	}
	return "", false
}

func resolveAuthorizedModelsWithProviderRegistry(ctx context.Context, r *http.Request, system store.SystemSettingsRepository, securitySvc *security.SecurityService, userID string, email string, providerReg *im.LLMProviderRegistry) (*llmservice.ServiceStatus, []llmservice.AuthorizedModel, *llmservice.Registry, error) {
	// Admission and model selection only read the registry. The cache entry is
	// already normalized by LoadServiceRegistry, so use the read-only view and
	// the non-mutating resolvers instead of deep-cloning the tenant's catalog
	// and grant list on every LLM request. Callers below must treat serviceReg
	// as immutable (reservation mutations load their own clone under lock).
	reg, err := loadCachedLLMServiceRegistryReadOnly(ctx, system)
	if err != nil {
		return nil, nil, nil, err
	}
	if providerReg == nil {
		providerReg, err = loadCachedLLMProviderRegistryReadOnly(ctx, system)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	var (
		status *llmservice.ServiceStatus
		models []llmservice.AuthorizedModel
	)
	if groupID, forced := llmEndpointForcedServiceGroup(ctx, r); forced {
		status, models, err = llmservice.ResolveStatusForForcedServiceGroupNormalized(reg, groupID, externalLLMBaseURL(r))
	} else {
		status, models, err = llmservice.ResolveStatusFromNormalizedRegistryForUser(ctx, reg, securitySvc, userID, email, externalLLMBaseURL(r))
	}
	if err != nil {
		return nil, nil, nil, err
	}
	status, models = filterAuthorizedModelsByProviderRegistry(status, models, providerReg)
	return status, models, reg, nil
}

// reloadAuthorizedModelsAfterEntitlementDenial performs one cache-bypassing
// entitlement read after an empty/denied snapshot. Grant redemption and
// account-group updates may race with the normal runtime cache TTL; retrying
// the read once prevents a stale snapshot from becoming a false 403 while
// keeping permanently unentitled requests cheap and bounded.
func reloadAuthorizedModelsAfterEntitlementDenial(ctx context.Context, r *http.Request, system store.SystemSettingsRepository, securitySvc *security.SecurityService, userID, email string) (*im.LLMProviderRegistry, []llmservice.AuthorizedModel, *llmservice.Registry, error) {
	invalidateLLMEntitlementCaches(system)
	providerReg, err := loadCachedLLMProviderRegistryReadOnly(ctx, system)
	if err != nil {
		return nil, nil, nil, err
	}
	_, models, serviceReg, err := resolveAuthorizedModelsWithProviderRegistry(ctx, r, system, securitySvc, userID, email, providerReg)
	if err != nil {
		return nil, nil, nil, err
	}
	return providerReg, models, serviceReg, nil
}

type llmBillingDenial struct {
	Code              string
	Message           string
	RetryAfterSeconds int64
	RetryAfterAt      string
	// HeldCredits is the amount currently occupied by in-flight billing
	// reservations; it explains why available can be far below the visible
	// period window remaining.
	HeldCredits float64
	// NeedCredits is the prompt-plus-one-token floor. A token-bank pull is
	// warranted when credits free right now cannot cover it. Zero means the
	// denial did not price a floor; a card with nothing free still withdraws.
	NeedCredits float64
	// ProviderID is the route whose admission was refused. The request never
	// reached an upstream, so this is the route that was denied, not the
	// provider that served the call.
	ProviderID string
	// ServiceGroupIDs are the charged service groups whose quota was checked.
	ServiceGroupIDs []string
}

func llmBillingDenialFields(denial llmBillingDenial) map[string]any {
	fields := map[string]any{}
	if denial.RetryAfterSeconds > 0 {
		fields["retry_after_seconds"] = denial.RetryAfterSeconds
	}
	if denial.RetryAfterAt != "" {
		fields["retry_after_at"] = denial.RetryAfterAt
	}
	if denial.HeldCredits > 0 {
		fields["held_credits"] = denial.HeldCredits
	}
	return fields
}

func billingDenialForRequestedModel(denied map[string]llmBillingDenial, requested string) (llmBillingDenial, bool) {
	if len(denied) == 0 {
		return llmBillingDenial{}, false
	}
	key := strings.ToLower(strings.TrimSpace(requested))
	if denial, ok := denied[key]; ok {
		return denial, true
	}
	canon := strings.ToLower(strings.TrimSpace(llmpool.CanonicalClientModel(requested)))
	if canon != "" && canon != key {
		if denial, ok := denied[canon]; ok {
			return denial, true
		}
	}
	return llmBillingDenial{}, false
}

func filterAuthorizedModelsByBillingEligibility(ctx context.Context, reg *llmservice.Registry, providerReg *im.LLMProviderRegistry, userID string, email string, body map[string]any, models []llmservice.AuthorizedModel) ([]llmservice.AuthorizedModel, map[string]llmBillingDenial, llmBillingDenial) {
	if _, ok := llmEndpointAPIKeyAuthFromContext(ctx); ok {
		return append([]llmservice.AuthorizedModel(nil), models...), map[string]llmBillingDenial{}, llmBillingDenial{}
	}
	// Each model is fitted from the caller's output fields. Leaving one model's
	// ceiling on the shared body would pin every later model, and apply cannot
	// raise a ceiling it already wrote. The selected model is written back
	// after resolution.
	saved := snapshotOutputLimitFields(body)
	defer restoreOutputLimitFields(body, saved)
	filtered := make([]llmservice.AuthorizedModel, 0, len(models))
	denied := map[string]llmBillingDenial{}
	firstDenial := llmBillingDenial{}
	// Eligibility repeatedly scans grants/reservations for this owner across
	// every candidate model and provider. Build the owner-scoped view once.
	ownerReg := llmservice.RegistryForOwnerView(reg, userID, email)
	for i := range models {
		restoreOutputLimitFields(body, saved)
		eligibleModel, denial, err := filterAuthorizedModelByBillingEligibility(ctx, ownerReg, providerReg, userID, email, body, &models[i])
		if err != nil {
			if denial.Message == "" {
				denial.Message = err.Error()
			}
			denial = enrichLLMBillingDenialRetry(ownerReg, userID, email, body, &models[i], denial)
			denied[strings.ToLower(strings.TrimSpace(models[i].Name))] = denial
			firstDenial = preferLLMBillingDenial(firstDenial, denial)
			continue
		}
		filtered = append(filtered, *eligibleModel)
	}
	return filtered, denied, firstDenial
}

func filterAuthorizedModelByBillingEligibility(ctx context.Context, reg *llmservice.Registry, providerReg *im.LLMProviderRegistry, userID string, email string, body map[string]any, model *llmservice.AuthorizedModel) (*llmservice.AuthorizedModel, llmBillingDenial, error) {
	if model == nil || reg == nil {
		return model, llmBillingDenial{}, nil
	}
	// Direct callers pass the full registry; the eligibility checks below are
	// owner-scoped, so narrow once here as well. Filtering an already-narrowed
	// view only walks this owner's small grant slice.
	reg = llmservice.RegistryForOwnerView(reg, userID, email)
	orderedProviders := llmservice.PeekProvidersForRequest(body, model)
	if len(orderedProviders) == 0 {
		orderedProviders = append([]string(nil), model.ProviderIDs...)
	}
	eligibleProviderIDs := make([]string, 0, len(orderedProviders))
	firstDenial := llmBillingDenial{}
	now := time.Now().UTC()
	for _, providerID := range orderedProviders {
		denial, err := prepareLLMPricingQuote(ctx, reg, providerReg, userID, email, model, providerID, body, now)
		if err == nil {
			eligibleProviderIDs = append(eligibleProviderIDs, providerID)
			continue
		}
		// Keep the refused route on the denial: the request is stopped by the
		// Hub's own quota gate, so without it the log and the error body name
		// no route at all and the denial cannot be traced back to one.
		denial.ProviderID = providerID
		denial.ServiceGroupIDs = llmservice.ChargedServiceGroupIDs(model, providerID)
		firstDenial = preferLLMBillingDenial(firstDenial, denial)
	}
	if len(eligibleProviderIDs) == 0 {
		if firstDenial.Code == "" {
			firstDenial = llmBillingDenial{Code: "LLM_SERVICE_CREDITS_REQUIRED", Message: "selected model requires an active grant with remaining credits"}
		}
		return nil, firstDenial, errors.New(firstDenial.Message)
	}
	alignLLMPricingQuotesToForwardedCeiling(ctx, body, model.Name)
	clone := llmservice.CloneAuthorizedModel(model)
	if clone == nil {
		return nil, llmBillingDenial{}, errors.New("authorized model is required")
	}
	clone.ProviderIDs = eligibleProviderIDs
	return clone, llmBillingDenial{}, nil
}

// preferLLMBillingDenial keeps the denial the caller should see, and the
// larger priced floor. A point card frozen by an in-flight request outranks a
// period window, so the reset time does not hide a balance that is only
// reserved. Held credits stay on the denial they belong to.
func preferLLMBillingDenial(current, next llmBillingDenial) llmBillingDenial {
	currentHeld := denialIsHeldBalance(current)
	nextHeld := denialIsHeldBalance(next)
	if nextHeld && !currentHeld {
		if current.NeedCredits > next.NeedCredits {
			next.NeedCredits = current.NeedCredits
		}
		return next
	}
	if currentHeld && !nextHeld {
		if next.NeedCredits > current.NeedCredits {
			current.NeedCredits = next.NeedCredits
		}
		return current
	}
	if strings.TrimSpace(current.Code) == "" || llmBillingDenialRank(next.Code) < llmBillingDenialRank(current.Code) {
		if current.NeedCredits > next.NeedCredits {
			next.NeedCredits = current.NeedCredits
		}
		return next
	}
	if next.NeedCredits > current.NeedCredits {
		current.NeedCredits = next.NeedCredits
	}
	return current
}

func denialIsHeldBalance(denial llmBillingDenial) bool {
	msg := strings.ToLower(denial.Message)
	if !strings.Contains(msg, "held by in-flight requests") {
		return false
	}
	// A quote that still has a free balance is a shortfall. Only available 0
	// means the card itself is frozen and this call has nothing left to reserve.
	const key = "available "
	i := strings.Index(msg, key)
	if i < 0 {
		return false
	}
	rest := strings.TrimSpace(msg[i+len(key):])
	end := 0
	for end < len(rest) && (rest[end] == '.' || (rest[end] >= '0' && rest[end] <= '9')) {
		end++
	}
	if end == 0 {
		return false
	}
	value, err := strconv.ParseFloat(rest[:end], 64)
	return err == nil && value == 0
}

func llmBillingDenialRank(code string) int {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "LLM_SERVICE_PERIOD_LIMITED":
		return 0
	case "LLM_SERVICE_GRANT_QUEUED":
		return 1
	case "LLM_SERVICE_CREDITS_EXHAUSTED":
		return 2
	case "LLM_SERVICE_GRANT_EXPIRED":
		return 3
	case "LLM_SERVICE_CREDITS_REQUIRED":
		return 4
	default:
		return 5
	}
}

func enrichLLMBillingDenialRetry(reg *llmservice.Registry, userID, email string, body map[string]any, model *llmservice.AuthorizedModel, denial llmBillingDenial) llmBillingDenial {
	if denial.RetryAfterSeconds > 0 || denial.RetryAfterAt != "" || reg == nil || model == nil {
		return denial
	}
	providerIDs := llmservice.PeekProvidersForRequest(body, model)
	if len(providerIDs) == 0 {
		providerIDs = model.ProviderIDs
	}
	now := time.Now().UTC()
	wantPeriod := llmDenialCodeIs(denial.Code, "LLM_SERVICE_PERIOD_LIMITED")
	wantQueued := llmDenialCodeIs(denial.Code, "LLM_SERVICE_GRANT_QUEUED")
	if !wantPeriod && !wantQueued {
		return denial
	}
	for _, providerID := range providerIDs {
		groups := llmservice.ChargedServiceGroupIDs(model, providerID)
		if wantPeriod {
			retryAt := llmservice.PeriodLimitRetryAtForServiceGroupsForUserID(reg, userID, email, groups, now)
			if retryAt != nil && !retryAt.IsZero() {
				denial.RetryAfterAt = retryAt.UTC().Format(time.RFC3339)
				denial.RetryAfterSeconds = int64(math.Ceil(time.Until(*retryAt).Seconds()))
				if denial.RetryAfterSeconds < 1 {
					denial.RetryAfterSeconds = 1
				}
				return denial
			}
		}
		if !wantQueued {
			continue
		}
		if startsAt := llmservice.GrantStartAtForServiceGroupsForUserID(reg, userID, email, groups, now); startsAt != nil && !startsAt.IsZero() {
			denial.RetryAfterAt = startsAt.UTC().Format(time.RFC3339)
			denial.RetryAfterSeconds = int64(math.Ceil(time.Until(*startsAt).Seconds()))
			if denial.RetryAfterSeconds < 1 {
				denial.RetryAfterSeconds = 1
			}
			return denial
		}
	}
	return denial
}

func llmBillingDenialHTTPStatus(denial llmBillingDenial) int {
	if strings.EqualFold(strings.TrimSpace(denial.Code), "LLM_SERVICE_PERIOD_LIMITED") {
		return http.StatusTooManyRequests
	}
	return http.StatusForbidden
}

func billingEligibilityForProvider(reg *llmservice.Registry, userID string, email string, serviceGroupIDs []string, now time.Time) (bool, llmBillingDenial) {
	allowed, _, code, message, _, _, _ := llmservice.BillingEligibilityForServiceGroupsForUserID(reg, userID, email, serviceGroupIDs, now)
	denial := llmBillingDenial{Code: code, Message: message}
	if !allowed && code == "LLM_SERVICE_PERIOD_LIMITED" {
		if retryAt := llmservice.PeriodLimitRetryAtForServiceGroupsForUserID(reg, userID, email, serviceGroupIDs, now); retryAt != nil && retryAt.After(now) {
			denial.RetryAfterAt = retryAt.Format(time.RFC3339)
			denial.RetryAfterSeconds = int64((retryAt.Sub(now) + time.Second - 1) / time.Second)
		}
	} else if !allowed && code == "LLM_SERVICE_GRANT_QUEUED" {
		if startsAt := llmservice.GrantStartAtForServiceGroupsForUserID(reg, userID, email, serviceGroupIDs, now); startsAt != nil && startsAt.After(now) {
			denial.RetryAfterAt = startsAt.Format(time.RFC3339)
			denial.RetryAfterSeconds = int64((startsAt.Sub(now) + time.Second - 1) / time.Second)
		}
	}
	return allowed, denial
}

func resolveAuthorizedModel(r *http.Request, body map[string]any, models []llmservice.AuthorizedModel, serviceReg *llmservice.Registry) (*llmservice.AuthorizedModel, string, *llmpool.WorkloadDecision, error) {
	requestedGroupID := ""
	if r != nil {
		requestedGroupID = strings.TrimSpace(r.Header.Get(llmpool.ServiceGroupIDHeader))
	}
	var header http.Header
	if r != nil {
		header = r.Header
	}
	var runtime *llmpool.HeadRuntime
	if r != nil && classHeadSettingsBase != nil {
		groupID := requestedGroupID
		if serviceReg != nil {
			ids := make([]string, 0)
			for _, model := range models {
				ids = append(ids, model.ServiceGroupIDs...)
			}
			if group := llmservice.SelectDynamicGroup(serviceReg, ids, requestedGroupID); group != nil {
				groupID = group.ID
			}
		}
		runtime = classHeadRuntime(scopedSystemSettingsForTenant(classHeadTenantID(r), classHeadSettingsBase), classHeadUserID(r), groupID)
	}
	return llmservice.ResolveDynamicAuthorizedModelWithHead(header, body, models, serviceReg, requestedGroupID, runtime)
}

func explainModelSelection(body map[string]any, models []llmservice.AuthorizedModel, selected *llmservice.AuthorizedModel, decision *llmpool.WorkloadDecision, requestedModel string) *llmservice.ModelSelectionDebug {
	if selected == nil {
		return nil
	}
	debug := &llmservice.ModelSelectionDebug{
		SelectedModel:    selected.Name,
		MatchedTags:      append([]string(nil), selected.CapabilityTags...),
		Priority:         selected.Priority,
		ResolutionTier:   selected.ResolutionTier,
		CreditMultiplier: selected.CreditMultiplier,
		SelectionReason:  "manual model selection",
	}
	if decision != nil && !decision.Passthrough {
		debug.SelectionReason = "dynamic workload route"
	} else if _, scored := llmservice.SelectBestModelForRequestWithDebug(body, models); scored != nil && strings.EqualFold(strings.TrimSpace(scored.SelectedModel), strings.TrimSpace(selected.Name)) {
		debug = scored
	}
	requested := strings.TrimSpace(requestedModel)
	if requested == "" && body != nil {
		requested, _ = body["model"].(string)
		requested = strings.TrimSpace(requested)
	}
	groupID := ""
	if decision != nil {
		groupID = decision.Attribution.RequestedGroup
		debug.WorkloadClass = decision.Class
		debug.ClassSource = decision.Source
		debug.ResolvedModel = decision.ResolvedModel
		if debug.ResolvedModel == "" {
			debug.ResolvedModel = selected.Name
		}
		if strings.TrimSpace(decision.Attribution.RequestedModel) != "" {
			requested = decision.Attribution.RequestedModel
		}
		debug.ApplyAttribution(llmpool.AttributionFrom(*decision, groupID, requested))
	} else {
		debug.RequestedModel = requested
		debug.ResolvedModel = selected.Name
	}
	return debug
}

func attachResolvedProvider(debug *llmservice.ModelSelectionDebug, providerID string, model *llmservice.AuthorizedModel) {
	if debug == nil {
		return
	}
	upstream := llmservice.OfficialUpstreamModel(model, providerID)
	if upstream == "" && model != nil {
		upstream = model.Name
	}
	pool := ""
	if llmservice.OfficialUpstreamModel(model, providerID) != "" || (model != nil && llmpool.IsOfficialTierName(model.Name)) {
		pool = llmpool.OfficialGroupID
	}
	debug.ApplyResolvedProvider(providerID, upstream, pool)
}

func applyHubWorkloadSelection(w http.ResponseWriter, r *http.Request, body map[string]any, model *llmservice.AuthorizedModel, serviceReg *llmservice.Registry, decision *llmpool.WorkloadDecision) *http.Request {
	clientModel := ""
	if body != nil {
		if raw, ok := body["model"].(string); ok {
			clientModel = strings.TrimSpace(raw)
		}
	}
	if model != nil && body != nil && !llmservice.ShouldPassthroughOfficialAuto(model, serviceReg) && !llmpool.IsAutoModel(model.Name) {
		body["model"] = model.Name
	}
	if r != nil {
		meta := llmservice.OfficialForwardMeta{
			ClientModel:     clientModel,
			Preview:         llmpool.RequestTextPreview(body, 200),
			WorkflowType:    r.Header.Get(llmpool.WorkflowTypeHeader),
			PhaseKind:       r.Header.Get(llmpool.PhaseKindHeader),
			TaskType:        r.Header.Get(llmpool.TaskTypeHeader),
			OpenCodeSession: r.Header.Get(corelib.OpenCodeSessionHeader),
		}
		if decision != nil {
			if class := strings.TrimSpace(decision.Class); class != "" && class != llmpool.WorkloadUnclassified {
				w.Header().Set(llmpool.WorkloadClassHeader, class)
			}
			resolved := strings.TrimSpace(decision.ResolvedModel)
			if resolved == "" && model != nil {
				resolved = model.Name
			}
			if resolved != "" {
				w.Header().Set(llmpool.ResolvedModelHeader, resolved)
			}
			meta.WorkloadClass = decision.Class
			meta.ClassSource = decision.Source
			meta.ResolvedModel = decision.ResolvedModel
			meta.RuleClass = decision.RuleClass
			meta.RuleSource = decision.RuleSource
			if meta.RuleClass == "" {
				meta.RuleClass = decision.Class
			}
			if meta.RuleSource == "" {
				meta.RuleSource = decision.Source
			}
			meta.HeadClass = decision.HeadClass
			meta.HeadMaxP = decision.HeadMaxP
			meta.HeadUsed = decision.HeadUsed
			meta.Passthrough = decision.Passthrough
		}
		r = r.WithContext(llmservice.WithOfficialForwardMeta(r.Context(), meta))
	}
	return r
}

func withOfficialRequestID(r *http.Request, requestID string) *http.Request {
	if r == nil || strings.TrimSpace(requestID) == "" {
		return r
	}
	meta := llmservice.OfficialForwardMetaFrom(r.Context())
	meta.RequestID = strings.TrimSpace(requestID)
	return r.WithContext(llmservice.WithOfficialForwardMeta(r.Context(), meta))
}

func rewriteOfficialForwardBody(body map[string]any, model *llmservice.AuthorizedModel, providerID string) map[string]any {
	fwd := cloneLLMEndpointBody(body)
	if fwd == nil {
		fwd = map[string]any{}
	}
	if tier := llmservice.OfficialUpstreamModel(model, providerID); tier != "" {
		fwd["model"] = tier
		return fwd
	}
	if model != nil && !llmpool.IsAutoModel(model.Name) {
		fwd["model"] = model.Name
	}
	return fwd
}

func officialForwardServiceGroupIDs(model *llmservice.AuthorizedModel, providerID string) []string {
	if llmservice.OfficialUpstreamModel(model, providerID) != "" || (model != nil && llmpool.IsOfficialTierName(model.Name)) {
		return []string{llmpool.OfficialGroupID}
	}
	// Keep Hub's undeletable official entry ID. HubCenter treats it as a Hub
	// entry, not a local catalog group, and bills the tenant compute card.
	return llmservice.ServiceGroupIDsForProvider(model, providerID)
}

func writeLLMServiceCardsExport(w http.ResponseWriter, cards []llmservice.RechargeCard, format, filenamePrefix string) {
	nowName := time.Now().Format("20060102_150405")
	switch format {
	case "txt":
		var sb strings.Builder
		for _, card := range cards {
			sb.WriteString(strings.TrimSpace(card.ID))
			sb.WriteByte(',')
			if card.RedeemedAt != nil {
				sb.WriteString("redeemed")
			} else {
				sb.WriteString("unused")
			}
			sb.WriteByte(',')
			sb.WriteString(strings.TrimSpace(card.Label))
			sb.WriteByte(',')
			sb.WriteString(strings.Join(card.ServiceGroupIDs, "/"))
			sb.WriteByte(',')
			sb.WriteString(fmt.Sprintf("%.3f", card.Credits))
			sb.WriteByte(',')
			sb.WriteString(fmt.Sprintf("%.3f", card.PeriodLimits.FiveHour))
			sb.WriteByte(',')
			sb.WriteString(fmt.Sprintf("%.3f", card.PeriodLimits.Daily))
			sb.WriteByte(',')
			sb.WriteString(fmt.Sprintf("%.3f", card.PeriodLimits.Weekly))
			sb.WriteByte(',')
			sb.WriteString(fmt.Sprintf("%.3f", card.PeriodLimits.Monthly))
			sb.WriteByte(',')
			sb.WriteString(fmt.Sprintf("%d", card.DurationDays))
			sb.WriteByte(',')
			sb.WriteString(card.CreatedAt.Format(time.RFC3339))
			sb.WriteByte(',')
			sb.WriteString(strings.TrimSpace(card.RedeemedByEmail))
			sb.WriteByte(',')
			sb.WriteString(card.PlainCode())
			sb.WriteByte('\n')
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s_%s.txt", filenamePrefix, nowName))
		w.Header().Set("X-Export-Count", fmt.Sprintf("%d", len(cards)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(sb.String()))
	case "csv":
		var buf bytes.Buffer
		writer := csv.NewWriter(&buf)
		_ = writer.Write([]string{"id", "code", "status", "label", "service_group_ids", "credits", "five_hour_credits", "daily_credits", "weekly_credits", "monthly_credits", "duration_days", "created_at", "redeemed_by_email", "redeemed_at"})
		for _, card := range cards {
			status := "unused"
			redeemedAt := ""
			if card.RedeemedAt != nil {
				status = "redeemed"
				redeemedAt = card.RedeemedAt.Format(time.RFC3339)
			}
			_ = writer.Write([]string{
				strings.TrimSpace(card.ID),
				card.PlainCode(),
				status,
				strings.TrimSpace(card.Label),
				strings.Join(card.ServiceGroupIDs, ","),
				fmt.Sprintf("%.3f", card.Credits),
				fmt.Sprintf("%.3f", card.PeriodLimits.FiveHour),
				fmt.Sprintf("%.3f", card.PeriodLimits.Daily),
				fmt.Sprintf("%.3f", card.PeriodLimits.Weekly),
				fmt.Sprintf("%.3f", card.PeriodLimits.Monthly),
				fmt.Sprintf("%d", card.DurationDays),
				card.CreatedAt.Format(time.RFC3339),
				strings.TrimSpace(card.RedeemedByEmail),
				redeemedAt,
			})
		}
		writer.Flush()
		if err := writer.Error(); err != nil {
			writeError(w, http.StatusInternalServerError, "LLM_SERVICE_CARD_EXPORT_FAILED", err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s_%s.csv", filenamePrefix, nowName))
		w.Header().Set("X-Export-Count", fmt.Sprintf("%d", len(cards)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
	default:
		writeError(w, http.StatusBadRequest, "LLM_SERVICE_CARD_FORMAT_INVALID", "format must be one of: txt, csv")
	}
}

func isAllowedLLMServiceCardDuration(days int) bool {
	_, ok := llmServiceCardDefaultCreditsByDuration[days]
	return ok
}

func defaultLLMServiceCardCredits(days int) float64 {
	if credits, ok := llmServiceCardDefaultCreditsByDuration[days]; ok {
		return credits
	}
	return llmServiceCardDefaultCreditsByDuration[30]
}

func allowedLLMServiceCardDurationsLabel() string {
	durations := make([]int, 0, len(llmServiceCardDefaultCreditsByDuration))
	for days := range llmServiceCardDefaultCreditsByDuration {
		durations = append(durations, days)
	}
	sort.Ints(durations)
	parts := make([]string, 0, len(durations))
	for _, days := range durations {
		parts = append(parts, strconv.Itoa(days))
	}
	return strings.Join(parts, ", ")
}

func sanitizeLLMServiceCardPeriodLimits(days int, limits llmservice.CreditPeriodLimits) llmservice.CreditPeriodLimits {
	limits = sanitizeLLMServicePeriodLimits(limits)
	if days < 7 {
		limits.Daily = 0
	}
	if days < 30 {
		limits.Weekly = 0
	}
	if days < 91 {
		limits.Monthly = 0
	}
	return limits
}

func sanitizeLLMServicePeriodLimits(limits llmservice.CreditPeriodLimits) llmservice.CreditPeriodLimits {
	if limits.FiveHour < 0 {
		limits.FiveHour = 0
	}
	if limits.Daily < 0 {
		limits.Daily = 0
	}
	if limits.Weekly < 0 {
		limits.Weekly = 0
	}
	if limits.Monthly < 0 {
		limits.Monthly = 0
	}
	return limits
}

func filterLLMServiceCards(cards []llmservice.RechargeCard, statusFilter, search string) []llmservice.RechargeCard {
	statusFilter = strings.ToLower(strings.TrimSpace(statusFilter))
	if statusFilter == "" {
		statusFilter = "all"
	}
	if statusFilter != "all" && statusFilter != "unused" && statusFilter != "redeemed" {
		return nil
	}
	filtered := make([]llmservice.RechargeCard, 0, len(cards))
	for _, card := range cards {
		isRedeemed := card.RedeemedAt != nil
		switch statusFilter {
		case "unused":
			if isRedeemed {
				continue
			}
		case "redeemed":
			if !isRedeemed {
				continue
			}
		case "all":
		default:
			return nil
		}
		if !llmServiceCardMatchesSearch(card, search) {
			continue
		}
		filtered = append(filtered, card)
	}
	return filtered
}

func llmServiceCardMatchesSearch(card llmservice.RechargeCard, search string) bool {
	search = strings.ToLower(strings.TrimSpace(search))
	if search == "" {
		return true
	}
	fields := []string{card.Label, card.ID, card.RedeemedByEmail}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(strings.TrimSpace(field)), search) {
			return true
		}
	}
	// Decrypt and check card code only if no cheaper field matched.
	if code := card.PlainCode(); code != "" {
		if strings.Contains(strings.ToLower(code), search) {
			return true
		}
	}
	return false
}

func collectRechargeCardIDs(cards []llmservice.RechargeCard) []string {
	ids := make([]string, 0, len(cards))
	for _, card := range cards {
		id := strings.TrimSpace(card.ID)
		if id == "" {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

func writeLLMServiceCardAdminAudit(ctx context.Context, audit store.AdminAuditRepository, tenantID, action string, payload map[string]any) {
	if audit == nil {
		return
	}
	admin := AdminFromContext(ctx)
	if admin == nil || strings.TrimSpace(admin.ID) == "" {
		return
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		payloadJSON = []byte(`{}`)
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = strings.TrimSpace(admin.TenantID)
	}
	if tenantID == "" {
		tenantID = store.DefaultTenantID
	}
	_ = audit.Create(ctx, &store.AdminAuditLog{
		ID:          fmt.Sprintf("aa_%d", time.Now().UnixNano()),
		TenantID:    tenantID,
		AdminUserID: strings.TrimSpace(admin.ID),
		Action:      action,
		PayloadJSON: string(payloadJSON),
		CreatedAt:   time.Now().UTC(),
	})
}

func parsePositiveInt(raw string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func normalizeStringSlice(items []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		key := strings.ToLower(item)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	return out
}
func normalizeProviderProtocol(v string) string {
	return corelib.NormalizeLLMProviderProtocol(v)
}

func normalizeProviderWireAPI(v string) string {
	return corelib.NormalizeLLMProviderWireAPI(v)
}

const legacyHubLLMConfigKey = "hub_llm_config"

func syncLegacyHubLLMConfig(ctx context.Context, system store.SystemSettingsRepository, reg *im.LLMProviderRegistry) error {
	cfg := reg.ToHubLLMConfig()
	if cfg == nil {
		cfg = &im.HubLLMConfig{}
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return system.Set(ctx, legacyHubLLMConfigKey, string(data))
}

func forwardLLMRequest(r *http.Request, p *im.LLMProvider, body map[string]any, externalModel string) ([]byte, int, error) {
	if p == nil {
		return nil, 0, fmt.Errorf("provider is required")
	}
	release, err := globalProviderConcurrency.acquire(r.Context(), p.ID, p.MaxConcurrency, p.MaxQueueWaiters, p.QueueTimeoutMS)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	provider := toCoreLLMEndpointProvider(p)
	return corelib.ForwardLLMEndpointProviderRequest(withHubOpenCodeSession(r, body), provider, body, llmProviderUpstreamHTTPClient(provider.MaclawLLMConfig()), externalModel)
}

func forwardRawResponsesRequest(r *http.Request, p *im.LLMProvider, body map[string]any) ([]byte, int, error) {
	if p == nil {
		return nil, 0, fmt.Errorf("provider is required")
	}
	release, err := globalProviderConcurrency.acquire(r.Context(), p.ID, p.MaxConcurrency, p.MaxQueueWaiters, p.QueueTimeoutMS)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	provider := toCoreLLMEndpointProvider(p)
	cfg := provider.MaclawLLMConfig()
	return corelib.ForwardOpenAIResponsesRawRequest(withHubOpenCodeSession(r, body), cfg, body, llmProviderUpstreamHTTPClient(cfg))
}

func withHubOpenCodeSession(r *http.Request, body map[string]any) context.Context {
	if r == nil {
		return context.Background()
	}
	ctx := r.Context()
	session := strings.TrimSpace(r.Header.Get(corelib.OpenCodeSessionHeader))
	if session == "" {
		session = strings.TrimSpace(llmservice.OfficialForwardMetaFrom(ctx).OpenCodeSession)
	}
	if session == "" {
		session = corelib.StableOpenCodeSessionID(corelib.OpenCodeConversationSeed(body))
	}
	if session == "" {
		return ctx
	}
	return corelib.WithOpenCodeSessionID(ctx, session)
}

var (
	llmProviderUpstreamHTTPClientCache       sync.Map
	llmProviderUpstreamStreamHTTPClientCache sync.Map
)

// llmProviderUpstreamClientCacheKey names one upstream client.
//
// The dialect of the upstream decides how the client has to behave, so the
// key carries it: a WorkBuddy upstream is called through its own transport
// and an ordinary one is not.
func llmProviderUpstreamClientCacheKey(timeoutSec int, cfg corelib.MaclawLLMConfig) string {
	dialect := "plain"
	if workbuddy.Matches(cfg) {
		dialect = "workbuddy"
	}
	return fmt.Sprintf("%d|%s", timeoutSec, dialect)
}

// llmProviderUpstreamHTTPClient returns the client one upstream call uses.
//
// A WorkBuddy upstream does not speak plain OpenAI chat: it takes a
// streaming request only and needs the conversation headers of its
// edition. Its transport rewrites the call and hands a non-streaming
// caller one aggregated answer, so the Hub can serve an owner whose model
// runs there.
func llmProviderUpstreamHTTPClient(cfg corelib.MaclawLLMConfig) *http.Client {
	timeoutSec := corelib.NormalizeAgentTimeoutSec(cfg.EffectiveTimeoutSec())
	cacheKey := llmProviderUpstreamClientCacheKey(timeoutSec, cfg)
	if client, ok := llmProviderUpstreamHTTPClientCache.Load(cacheKey); ok {
		return client.(*http.Client)
	}
	client := corelib.NewLLMEndpointHTTPClientWithTimeout(timeoutSec)
	if workbuddy.Matches(cfg) {
		client = workbuddy.WrapClient(client)
	}
	actual, _ := llmProviderUpstreamHTTPClientCache.LoadOrStore(cacheKey, client)
	return actual.(*http.Client)
}

func llmProviderUpstreamStreamHTTPClient(cfg corelib.MaclawLLMConfig) *http.Client {
	timeoutSec := corelib.NormalizeAgentTimeoutSec(cfg.EffectiveTimeoutSec())
	cacheKey := llmProviderUpstreamClientCacheKey(timeoutSec, cfg)
	if client, ok := llmProviderUpstreamStreamHTTPClientCache.Load(cacheKey); ok {
		return client.(*http.Client)
	}
	client := corelib.NewLLMEndpointHTTPClientWithTimeout(timeoutSec)
	client.Timeout = 0
	if workbuddy.Matches(cfg) {
		client = workbuddy.WrapClient(client)
	}
	actual, _ := llmProviderUpstreamStreamHTTPClientCache.LoadOrStore(cacheKey, client)
	return actual.(*http.Client)
}

func toCoreLLMEndpointProvider(p *im.LLMProvider) corelib.LLMEndpointProvider {
	if p == nil {
		return corelib.LLMEndpointProvider{}
	}
	return corelib.LLMEndpointProvider{
		ID:                       p.ID,
		Name:                     p.Name,
		APIURL:                   p.APIURL,
		APIKey:                   p.APIKey,
		Model:                    p.Model,
		Protocol:                 p.Protocol,
		WireAPI:                  p.WireAPI,
		AgentType:                p.AgentType,
		UpstreamTimeoutSec:       p.UpstreamTimeoutSec,
		MaxConcurrency:           p.MaxConcurrency,
		MaxQueueWaiters:          p.MaxQueueWaiters,
		QueueTimeoutMS:           p.QueueTimeoutMS,
		CircuitBreakerThreshold:  p.CircuitBreakerThreshold,
		CircuitBreakerCooldownMS: p.CircuitBreakerCooldownMS,
		FailureBackoffBaseMS:     p.FailureBackoffBaseMS,
		FailureBackoffMaxMS:      p.FailureBackoffMaxMS,
		ExtraBody:                p.ExtraBody,
		ExtraBodyPriority:        p.ExtraBodyPriority,
		DropFields:               append([]string(nil), p.DropFields...),
	}
}

func parseUsageStats(respBody []byte) corelib.TokenUsageStat {
	return corelib.ParseLLMResponseUsage(respBody)
}

func firstNonNil(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func numberToInt(v any) int {
	switch n := v.(type) {
	case float64:
		if n < 0 || n >= float64(math.MaxInt) || math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return 0
		}
		return int(n)
	case int:
		if n < 0 {
			return 0
		}
		return n
	case int64:
		if n < 0 {
			return 0
		}
		return int(n)
	default:
		return 0
	}
}

func externalLLMBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		scheme = proto
	}
	host := r.Host
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); forwarded != "" {
		host = forwarded
	}
	return scheme + "://" + host + "/api/llm/v1"
}

func llmserviceHashCode(code string) string {
	code = strings.TrimSpace(code)
	if code == "" {
		return ""
	}
	// Keep hashing local to the HTTP layer so admin callers never need to send raw hashes.
	return llmservice.HashCode(code)
}

// extractUpstreamErrorMessage tries to extract a human-readable error message
// from an upstream LLM provider's error response body. Returns empty string
// if the body cannot be parsed. The result is truncated to 200 characters.
func extractUpstreamErrorMessage(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var errBody struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &errBody); err != nil {
		return ""
	}
	msg := strings.TrimSpace(errBody.Error.Message)
	if msg == "" {
		msg = strings.TrimSpace(errBody.Message)
	}
	if len(msg) > 200 {
		msg = msg[:200] + "..."
	}
	return msg
}
