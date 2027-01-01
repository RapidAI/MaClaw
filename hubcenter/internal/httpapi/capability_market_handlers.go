package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash/fnv"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/mcp"
	coreskill "github.com/RapidAI/CodeClaw/corelib/skill"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skill"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

const capabilityMarketMCPCatalogKey = "capability_market_mcp_catalog"
const capabilityMarketMCPPurchasesKey = "capability_market_mcp_purchases"
const capabilityMarketCustomerAccountKey = "capability_market_customer_account"
const capabilityMarketPublicBaseURLKey = "server_public_base_url"

type CapabilityMarketCustomerAccount struct {
	Status           string         `json:"status"`
	CustomerID       string         `json:"customer_id,omitempty"`
	HubID            string         `json:"hub_id,omitempty"`
	TenantID         string         `json:"tenant_id,omitempty"`
	AdminEmail       string         `json:"admin_email,omitempty"`
	BillingEmail     string         `json:"billing_email,omitempty"`
	IdentitySource   string         `json:"identity_source,omitempty"`
	LoginURL         string         `json:"login_url,omitempty"`
	BillingPortalURL string         `json:"billing_portal_url,omitempty"`
	RenewalURL       string         `json:"renewal_url,omitempty"`
	Message          string         `json:"message,omitempty"`
	Metadata         map[string]any `json:"metadata,omitempty"`
}

func CapabilityMarketCustomerAccountHandler(settings store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		account := loadCapabilityMarketCustomerAccount(r.Context(), settings)
		queryHubID := strings.TrimSpace(r.URL.Query().Get("hub_id"))
		rawQueryTenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		queryTenantID := capabilityMarketInternalTenantID(rawQueryTenantID)
		queryTenantIDSet := rawQueryTenantID != ""
		queryEmail := strings.TrimSpace(firstCapabilityMarketNonEmpty(r.URL.Query().Get("admin_email"), r.URL.Query().Get("buyer_email"), r.URL.Query().Get("email")))
		if queryHubID != "" {
			account.HubID = queryHubID
		}
		if queryTenantIDSet {
			account.TenantID = queryTenantID
		}
		if queryEmail != "" {
			account.AdminEmail = queryEmail
			if account.BillingEmail == "" {
				account.BillingEmail = queryEmail
			}
		}
		if account.AdminEmail == "" {
			account.AdminEmail = capabilityMarketSettingString(r.Context(), settings, "admin_email")
		}
		if account.BillingEmail == "" {
			account.BillingEmail = account.AdminEmail
		}
		if account.CustomerID == "" {
			customerTenantID := account.TenantID
			if queryTenantIDSet {
				customerTenantID = capabilityMarketExternalTenantID(queryTenantID)
			}
			account.CustomerID = capabilityMarketCustomerID(account.HubID, customerTenantID, account.AdminEmail)
		}
		if account.IdentitySource == "" {
			if queryHubID != "" || queryTenantIDSet || queryEmail != "" {
				account.IdentitySource = "request"
			} else if account.CustomerID != "" || account.AdminEmail != "" {
				account.IdentitySource = "settings"
			}
		}
		baseURL := capabilityMarketSettingString(r.Context(), settings, capabilityMarketPublicBaseURLKey)
		if baseURL != "" {
			baseURL = strings.TrimRight(baseURL, "/")
			if account.LoginURL == "" {
				account.LoginURL = baseURL + "/admin"
			}
			if account.BillingPortalURL == "" {
				account.BillingPortalURL = baseURL + "/marketplace"
			}
			if account.RenewalURL == "" {
				account.RenewalURL = baseURL + "/marketplace"
			}
		}
		if account.Status == "" {
			if account.CustomerID != "" && account.AdminEmail != "" {
				account.Status = "configured"
			} else {
				account.Status = "not_configured"
				account.Message = "Hub customer account uses hub_id plus admin_email. Set admin_email or pass it in the billing request."
			}
		}
		if queryTenantIDSet || strings.TrimSpace(account.TenantID) != "" {
			account.TenantID = capabilityMarketExternalTenantID(account.TenantID)
		}
		writeJSON(w, http.StatusOK, account)
	}
}

type capabilityMarketSkillLicenseProvider interface {
	CapabilityMarketSkillLicenses(ctx context.Context, buyerEmail string) ([]CapabilityMarketLicenseRecord, error)
}

type capabilityMarketTenantSkillLicenseProvider interface {
	CapabilityMarketSkillLicensesForTenant(ctx context.Context, buyerEmail, hubID, tenantID string) ([]CapabilityMarketLicenseRecord, error)
}

type CapabilityMarketLicenseRecord struct {
	CapabilityType string         `json:"capability_type"`
	CapabilityID   string         `json:"capability_id"`
	Source         string         `json:"source"`
	PurchaseID     string         `json:"purchase_id"`
	HubID          string         `json:"hub_id,omitempty"`
	TenantID       string         `json:"tenant_id,omitempty"`
	BuyerEmail     string         `json:"buyer_email,omitempty"`
	AdminEmail     string         `json:"admin_email,omitempty"`
	VersionKey     string         `json:"version_key,omitempty"`
	Status         string         `json:"status"`
	Pricing        map[string]any `json:"pricing,omitempty"`
	License        map[string]any `json:"license,omitempty"`
	CreatedAt      string         `json:"created_at,omitempty"`
}

func CapabilityMarketBillingLicensesHandler(deps ...any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var repo store.SystemSettingsRepository
		var skillLicenses capabilityMarketSkillLicenseProvider
		var hubSecrets hubSecretVerifier
		for _, dep := range deps {
			if v, ok := dep.(store.SystemSettingsRepository); ok {
				repo = v
			}
			if v, ok := dep.(capabilityMarketSkillLicenseProvider); ok {
				skillLicenses = v
			}
			if v, ok := dep.(hubSecretVerifier); ok && v != nil {
				hubSecrets = v
			}
			if sm, ok := dep.(*SkillMarketHandlers); ok && sm != nil && sm.hubSecrets != nil {
				hubSecrets = sm.hubSecrets
			}
		}
		// License records expose the buyer, the hub, the tenant and the license
		// payload, so the caller has to prove it is the Hub that owns them:
		// X-Hub-ID plus the hub secret as a Bearer token. Query parameters alone
		// are not authentication — without this gate any anonymous caller could
		// read (and enumerate) every hub's licenses by guessing a hub_id.
		authenticatedHubID := strings.TrimSpace(r.Header.Get("X-Hub-ID"))
		if authenticatedHubID == "" {
			writeError(w, http.StatusUnauthorized, "HUB_AUTH_REQUIRED", "X-Hub-ID header and hub secret are required")
			return
		}
		if hubSecrets == nil {
			writeError(w, http.StatusServiceUnavailable, "HUB_AUTH_UNAVAILABLE", "hub authentication is not configured")
			return
		}
		hubSecret := extractSessionToken(r)
		if hubSecret == "" {
			writeError(w, http.StatusUnauthorized, "HUB_AUTH_REQUIRED", "hub secret is required")
			return
		}
		if err := hubSecrets.VerifyHubSecret(r.Context(), authenticatedHubID, hubSecret); err != nil {
			writeError(w, http.StatusUnauthorized, "HUB_AUTH_REJECTED", "hub secret was rejected")
			return
		}
		purchases, err := loadCapabilityMarketMCPPurchases(r.Context(), repo)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_PURCHASES_LOAD_FAILED", err.Error())
			return
		}
		if requestedHubID := strings.TrimSpace(r.URL.Query().Get("hub_id")); requestedHubID != "" && requestedHubID != authenticatedHubID {
			writeError(w, http.StatusForbidden, "HUB_SCOPE_FORBIDDEN", "hub_id does not match the authenticated hub")
			return
		}
		// The authenticated hub is the outer scope; tenant_id and admin_email
		// only narrow inside it. The endpoint is documented as "for Hub tenant
		// admins", never as a full-platform export.
		hubID := authenticatedHubID
		rawTenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id"))
		tenantID := capabilityMarketInternalTenantID(rawTenantID)
		tenantFilterSet := rawTenantID != ""
		adminEmail := strings.TrimSpace(firstCapabilityMarketNonEmpty(r.URL.Query().Get("admin_email"), r.URL.Query().Get("buyer_email"), r.URL.Query().Get("email")))
		items := make([]CapabilityMarketLicenseRecord, 0, len(purchases.Items))
		for _, item := range purchases.Items {
			if hubID != "" && item.HubID != hubID {
				continue
			}
			if tenantFilterSet && capabilityMarketInternalTenantID(item.TenantID) != tenantID {
				continue
			}
			if adminEmail != "" && !strings.EqualFold(item.AdminEmail, adminEmail) {
				continue
			}
			items = append(items, CapabilityMarketLicenseRecord{CapabilityType: corelib.CapabilityTypeMCP, CapabilityID: item.CapabilityID, Source: corelib.CapabilitySourceHubCenter, PurchaseID: item.PurchaseID, HubID: item.HubID, TenantID: capabilityMarketExternalTenantID(item.TenantID), AdminEmail: item.AdminEmail, VersionKey: item.VersionKey, Status: item.Status, Pricing: item.Pricing, License: item.License, CreatedAt: item.CreatedAt})
		}
		if skillLicenses != nil {
			var skillItems []CapabilityMarketLicenseRecord
			if tenantProvider, ok := skillLicenses.(capabilityMarketTenantSkillLicenseProvider); ok {
				skillTenantID := tenantID
				if tenantFilterSet {
					skillTenantID = rawTenantID
				}
				skillItems, err = tenantProvider.CapabilityMarketSkillLicensesForTenant(r.Context(), adminEmail, hubID, skillTenantID)
			} else {
				skillItems, err = skillLicenses.CapabilityMarketSkillLicenses(r.Context(), adminEmail)
			}
			if err != nil {
				writeError(w, http.StatusInternalServerError, "SKILL_PURCHASES_LOAD_FAILED", err.Error())
				return
			}
			items = append(items, capabilityMarketExternalLicenseRecords(capabilityMarketFilterLicenseRecords(skillItems, hubID, tenantFilterSet, tenantID, adminEmail))...)
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

type CapabilityMarketMCPEntry struct {
	ID                 string                           `json:"id"`
	CapabilityType     string                           `json:"capability_type"`
	Publisher          string                           `json:"publisher"`
	CapabilityID       string                           `json:"capability_id"`
	DisplayName        string                           `json:"display_name"`
	Description        string                           `json:"description,omitempty"`
	Source             string                           `json:"source"`
	Status             string                           `json:"status"`
	Version            string                           `json:"version,omitempty"`
	VersionKey         string                           `json:"version_key,omitempty"`
	Pricing            map[string]any                   `json:"pricing,omitempty"`
	License            map[string]any                   `json:"license,omitempty"`
	MCP                corelib.MCPServerEntry           `json:"mcp"`
	SecretRequirements []CapabilityMCPSecretRequirement `json:"secret_requirements,omitempty"`
	UpdatedAt          string                           `json:"updated_at,omitempty"`
}

type CapabilityMCPSecretRequirement struct {
	Name          string         `json:"name"`
	Label         string         `json:"label,omitempty"`
	Scope         string         `json:"scope,omitempty"`
	StoragePolicy string         `json:"storage_policy,omitempty"`
	Required      *bool          `json:"required,omitempty"`
	HelpURL       string         `json:"help_url,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

type capabilityMarketMCPCatalog struct {
	Items []CapabilityMarketMCPEntry `json:"items"`
}

type CapabilityMarketMCPPurchaseRecord struct {
	PurchaseID   string         `json:"purchase_id"`
	HubID        string         `json:"hub_id,omitempty"`
	TenantID     string         `json:"tenant_id,omitempty"`
	AdminEmail   string         `json:"admin_email,omitempty"`
	RequestID    string         `json:"request_id,omitempty"`
	CapabilityID string         `json:"capability_id"`
	VersionKey   string         `json:"version_key,omitempty"`
	Pricing      map[string]any `json:"pricing,omitempty"`
	License      map[string]any `json:"license,omitempty"`
	Status       string         `json:"status"`
	CreatedAt    string         `json:"created_at"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

type capabilityMarketMCPPurchases struct {
	Items []CapabilityMarketMCPPurchaseRecord `json:"items"`
}

func CapabilityMarketMCPListHandler(settings store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		catalog, err := loadCapabilityMarketMCPCatalog(r.Context(), settings)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_CATALOG_LOAD_FAILED", err.Error())
			return
		}
		q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
		items := make([]CapabilityMarketMCPEntry, 0, len(catalog.Items))
		for _, item := range catalog.Items {
			if strings.TrimSpace(item.Status) == "" {
				item.Status = "approved"
			}
			if item.Status != "approved" && r.URL.Query().Get("include_drafts") != "1" {
				continue
			}
			if q == "" || strings.Contains(strings.ToLower(item.DisplayName), q) || strings.Contains(strings.ToLower(item.Description), q) || strings.Contains(strings.ToLower(item.CapabilityID), q) {
				items = append(items, item)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func CapabilityMarketMCPDetailHandler(settings store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		catalog, err := loadCapabilityMarketMCPCatalog(r.Context(), settings)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_CATALOG_LOAD_FAILED", err.Error())
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		for _, item := range catalog.Items {
			if item.ID == id || item.CapabilityID == id {
				writeJSON(w, http.StatusOK, item)
				return
			}
		}
		writeError(w, http.StatusNotFound, "MCP_CAPABILITY_NOT_FOUND", "MCP capability not found")
	}
}

type capabilityMarketMCPPurchaseRequest struct {
	HubID        string         `json:"hub_id,omitempty"`
	TenantID     string         `json:"tenant_id,omitempty"`
	AdminEmail   string         `json:"admin_email,omitempty"`
	RequestID    string         `json:"request_id,omitempty"`
	BuyerContext map[string]any `json:"buyer_context,omitempty"`
}

func CapabilityMarketMCPPurchaseHandler(settings store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req capabilityMarketMCPPurchaseRequest
		if err := decodeOptionalLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "invalid request body")
			return
		}
		catalog, err := loadCapabilityMarketMCPCatalog(r.Context(), settings)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_CATALOG_LOAD_FAILED", err.Error())
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		for _, item := range catalog.Items {
			if item.ID != id && item.CapabilityID != id {
				continue
			}
			pricingMode := strings.ToLower(strings.TrimSpace(stringFromCapabilityMarketMap(item.Pricing, "mode")))
			if pricingMode == "" {
				pricingMode = corelib.CapabilityPricingFree
			}
			if pricingMode != corelib.CapabilityPricingFree && strings.TrimSpace(req.AdminEmail) == "" {
				writeError(w, http.StatusBadRequest, "ADMIN_EMAIL_REQUIRED", "admin_email is required for paid MCP purchase")
				return
			}
			now := time.Now().UTC()
			record := CapabilityMarketMCPPurchaseRecord{
				HubID:        strings.TrimSpace(req.HubID),
				TenantID:     capabilityMarketInternalTenantID(req.TenantID),
				AdminEmail:   strings.TrimSpace(req.AdminEmail),
				RequestID:    strings.TrimSpace(req.RequestID),
				CapabilityID: item.CapabilityID,
				VersionKey:   item.VersionKey,
				Pricing:      item.Pricing,
				License:      item.License,
				Status:       "purchased",
				CreatedAt:    now.Format(time.RFC3339),
			}
			record.PurchaseID = capabilityMarketMCPPurchaseID(record)
			if err := appendCapabilityMarketMCPPurchase(r.Context(), settings, record); err != nil {
				writeError(w, http.StatusInternalServerError, "MCP_PURCHASE_SAVE_FAILED", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"purchase_id": record.PurchaseID,
				"status":      "purchased",
				"hub_id":      record.HubID,
				"tenant_id":   capabilityMarketExternalTenantID(record.TenantID),
				"admin_email": record.AdminEmail,
				"request_id":  record.RequestID,
				"pricing":     item.Pricing,
				"license":     item.License,
				"capability":  item,
			})
			return
		}
		writeError(w, http.StatusNotFound, "MCP_CAPABILITY_NOT_FOUND", "MCP capability not found")
	}
}

func AdminCapabilityMarketMCPUpsertHandler(settings store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if settings == nil {
			writeError(w, http.StatusInternalServerError, "SETTINGS_UNAVAILABLE", "system settings repository is unavailable")
			return
		}
		var req CapabilityMarketMCPEntry
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "invalid request body")
			return
		}
		item := normalizeCapabilityMarketMCPEntry(req)
		if item.CapabilityID == "" || item.DisplayName == "" {
			writeError(w, http.StatusBadRequest, "INVALID_MCP_CAPABILITY", "capability_id and display_name are required")
			return
		}
		catalog, err := loadCapabilityMarketMCPCatalog(r.Context(), settings)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_CATALOG_LOAD_FAILED", err.Error())
			return
		}
		replaced := false
		for i := range catalog.Items {
			if catalog.Items[i].ID == item.ID || catalog.Items[i].CapabilityID == item.CapabilityID {
				catalog.Items[i] = item
				replaced = true
				break
			}
		}
		if !replaced {
			catalog.Items = append(catalog.Items, item)
		}
		if err := saveCapabilityMarketMCPCatalog(r.Context(), settings, catalog); err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_CATALOG_SAVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, item)
	}
}

func AdminCapabilityMarketMCPDeleteHandler(settings store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if settings == nil {
			writeError(w, http.StatusInternalServerError, "SETTINGS_UNAVAILABLE", "system settings repository is unavailable")
			return
		}
		catalog, err := loadCapabilityMarketMCPCatalog(r.Context(), settings)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_CATALOG_LOAD_FAILED", err.Error())
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		kept := catalog.Items[:0]
		deleted := false
		for _, item := range catalog.Items {
			if item.ID == id || item.CapabilityID == id {
				deleted = true
				continue
			}
			kept = append(kept, item)
		}
		if !deleted {
			writeError(w, http.StatusNotFound, "MCP_CAPABILITY_NOT_FOUND", "MCP capability not found")
			return
		}
		catalog.Items = kept
		if err := saveCapabilityMarketMCPCatalog(r.Context(), settings, catalog); err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_CATALOG_SAVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func AdminCapabilityMarketExternalSearchHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		source := corelib.NormalizeCapabilitySource(r.URL.Query().Get("source"))
		allowedSources := corelib.AdminMarketplaceSearchSources(corelib.CapabilityMarketplaceHostHubCenter)
		if source != "" && !corelib.AdminMarketplaceCanSearchSource(corelib.CapabilityMarketplaceHostHubCenter, source) {
			writeError(w, http.StatusForbidden, "SOURCE_NOT_ALLOWED", "source is not allowed for HubCenter marketplace admin search")
			return
		}
		capabilityType := corelib.NormalizeCapabilityType(r.URL.Query().Get("type"))
		if capabilityType == "" {
			capabilityType = corelib.CapabilityTypeSkill
		}
		sources := allowedSources
		if source != "" {
			sources = []string{source}
		}
		query := strings.TrimSpace(r.URL.Query().Get("q"))
		if query == "" {
			writeJSON(w, http.StatusOK, map[string]any{"allowed_sources": allowedSources, "items": []any{}})
			return
		}

		switch capabilityType {
		case corelib.CapabilityTypeSkill:
			results := coreskill.DefaultHubClient().SearchAllFiltered(r.Context(), "", query, sources)
			items := make([]map[string]any, 0, len(results))
			for _, result := range results {
				item := map[string]any{
					"id":              result.ID,
					"capability_id":   result.ID,
					"capability_type": corelib.CapabilityTypeSkill,
					"name":            result.Name,
					"display_name":    result.Name,
					"description":     result.Description,
					"version":         result.Version,
					"author":          result.Author,
					"trust_level":     result.TrustLevel,
					"avg_rating":      result.AvgRating,
					"downloads":       result.Downloads,
					"score":           result.Score,
					"source":          result.Source,
					"pricing":         corelib.CapabilityPricingFree,
				}
				if result.RepoURL != "" {
					item["repo_url"] = result.RepoURL
				}
				if result.FilePath != "" {
					item["file_path"] = result.FilePath
				}
				if result.InstallRef != "" {
					item["install_ref"] = result.InstallRef
				}
				items = append(items, item)
			}
			writeJSON(w, http.StatusOK, map[string]any{"allowed_sources": allowedSources, "items": items})

		case corelib.CapabilityTypeMCP:
			results := coreskill.DefaultHubClient().SearchMCPFiltered(r.Context(), query, sources)
			items := make([]map[string]any, 0, len(results))
			for _, result := range results {
				item := map[string]any{
					"id":              result.ID,
					"capability_id":   result.ID,
					"capability_type": corelib.CapabilityTypeMCP,
					"name":            result.Name,
					"display_name":    result.Name,
					"description":     result.Description,
					"version":         result.Version,
					"author":          result.Author,
					"source":          result.Source,
					"pricing":         corelib.CapabilityPricingFree,
				}
				if result.RepoURL != "" {
					item["repo_url"] = result.RepoURL
				}
				if result.InstallRef != "" {
					item["install_ref"] = result.InstallRef
				}
				items = append(items, item)
			}
			writeJSON(w, http.StatusOK, map[string]any{"allowed_sources": allowedSources, "items": items})

		default:
			writeJSON(w, http.StatusOK, map[string]any{"allowed_sources": allowedSources, "items": []any{}})
		}
	}
}

func loadCapabilityMarketMCPCatalog(ctx context.Context, settings store.SystemSettingsRepository) (capabilityMarketMCPCatalog, error) {
	catalog := capabilityMarketMCPCatalog{Items: []CapabilityMarketMCPEntry{}}
	if settings == nil {
		return catalog, nil
	}
	raw, err := settings.Get(ctx, capabilityMarketMCPCatalogKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return catalog, err
	}
	if err := json.Unmarshal([]byte(raw), &catalog); err != nil {
		return catalog, err
	}
	if catalog.Items == nil {
		catalog.Items = []CapabilityMarketMCPEntry{}
	}
	return catalog, nil
}

func loadCapabilityMarketMCPPurchases(ctx context.Context, settings store.SystemSettingsRepository) (capabilityMarketMCPPurchases, error) {
	purchases := capabilityMarketMCPPurchases{Items: []CapabilityMarketMCPPurchaseRecord{}}
	if settings == nil {
		return purchases, nil
	}
	raw, err := settings.Get(ctx, capabilityMarketMCPPurchasesKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return purchases, err
	}
	if err := json.Unmarshal([]byte(raw), &purchases); err != nil {
		return purchases, err
	}
	if purchases.Items == nil {
		purchases.Items = []CapabilityMarketMCPPurchaseRecord{}
	}
	return purchases, nil
}

func saveCapabilityMarketMCPPurchases(ctx context.Context, settings store.SystemSettingsRepository, purchases capabilityMarketMCPPurchases) error {
	if settings == nil {
		return nil
	}
	if purchases.Items == nil {
		purchases.Items = []CapabilityMarketMCPPurchaseRecord{}
	}
	data, err := json.Marshal(purchases)
	if err != nil {
		return err
	}
	return settings.Set(ctx, capabilityMarketMCPPurchasesKey, string(data))
}

func appendCapabilityMarketMCPPurchase(ctx context.Context, settings store.SystemSettingsRepository, record CapabilityMarketMCPPurchaseRecord) error {
	record.TenantID = capabilityMarketInternalTenantID(record.TenantID)
	purchases, err := loadCapabilityMarketMCPPurchases(ctx, settings)
	if err != nil {
		return err
	}
	for i := range purchases.Items {
		if purchases.Items[i].PurchaseID == record.PurchaseID || capabilityMarketSamePurchaseRequest(purchases.Items[i], record) {
			purchases.Items[i] = record
			return saveCapabilityMarketMCPPurchases(ctx, settings, purchases)
		}
	}
	purchases.Items = append(purchases.Items, record)
	return saveCapabilityMarketMCPPurchases(ctx, settings, purchases)
}

func capabilityMarketMCPPurchaseID(record CapabilityMarketMCPPurchaseRecord) string {
	parts := []string{
		strings.TrimSpace(record.HubID),
		capabilityMarketInternalTenantID(record.TenantID),
		strings.TrimSpace(record.AdminEmail),
		strings.TrimSpace(record.RequestID),
		strings.TrimSpace(record.CapabilityID),
	}
	if parts[3] == "" {
		return uniqueID("mcp_pur")
	}
	return "mcp_pur_" + hashCapabilityMarketID(strings.Join(parts, "|"))
}

func hashCapabilityMarketID(value string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(value))
	return strconv.FormatUint(h.Sum64(), 36)
}

func capabilityMarketSamePurchaseRequest(existing, next CapabilityMarketMCPPurchaseRecord) bool {
	if strings.TrimSpace(next.RequestID) == "" || strings.TrimSpace(existing.RequestID) != strings.TrimSpace(next.RequestID) {
		return false
	}
	return strings.TrimSpace(existing.HubID) == strings.TrimSpace(next.HubID) &&
		capabilityMarketInternalTenantID(existing.TenantID) == capabilityMarketInternalTenantID(next.TenantID) &&
		strings.EqualFold(strings.TrimSpace(existing.AdminEmail), strings.TrimSpace(next.AdminEmail))
}

func capabilityMarketInternalTenantID(tenantID string) string {
	return normalizeHubSyncTenantID(tenantID)
}

func capabilityMarketExternalTenantID(tenantID string) string {
	return adminExternalTenantID(tenantID)
}

func capabilityMarketExternalLicenseRecords(items []CapabilityMarketLicenseRecord) []CapabilityMarketLicenseRecord {
	out := make([]CapabilityMarketLicenseRecord, 0, len(items))
	for _, item := range items {
		item.TenantID = capabilityMarketExternalTenantID(item.TenantID)
		out = append(out, item)
	}
	return out
}

func capabilityMarketFilterLicenseRecords(items []CapabilityMarketLicenseRecord, hubID string, tenantFilterSet bool, tenantID string, adminEmail string) []CapabilityMarketLicenseRecord {
	hubID = strings.TrimSpace(hubID)
	adminEmail = strings.TrimSpace(adminEmail)
	out := make([]CapabilityMarketLicenseRecord, 0, len(items))
	for _, item := range items {
		if hubID != "" && strings.TrimSpace(item.HubID) != hubID {
			continue
		}
		if tenantFilterSet && capabilityMarketInternalTenantID(item.TenantID) != tenantID {
			continue
		}
		if adminEmail != "" && !strings.EqualFold(strings.TrimSpace(item.AdminEmail), adminEmail) && !strings.EqualFold(strings.TrimSpace(item.BuyerEmail), adminEmail) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func saveCapabilityMarketMCPCatalog(ctx context.Context, settings store.SystemSettingsRepository, catalog capabilityMarketMCPCatalog) error {
	if catalog.Items == nil {
		catalog.Items = []CapabilityMarketMCPEntry{}
	}
	data, err := json.Marshal(catalog)
	if err != nil {
		return err
	}
	return settings.Set(ctx, capabilityMarketMCPCatalogKey, string(data))
}

func normalizeCapabilityMarketMCPEntry(item CapabilityMarketMCPEntry) CapabilityMarketMCPEntry {
	item.CapabilityType = corelib.CapabilityTypeMCP
	item.Source = corelib.CapabilitySourceHubCenter
	item.CapabilityID = firstCapabilityMarketNonEmpty(item.CapabilityID, item.MCP.ID, item.MCP.Name)
	item.DisplayName = firstCapabilityMarketNonEmpty(item.DisplayName, item.MCP.Name, item.CapabilityID)
	if strings.TrimSpace(item.ID) == "" {
		item.ID = item.CapabilityID
	}
	if strings.TrimSpace(item.Publisher) == "" {
		item.Publisher = "hubcenter"
	}
	if strings.TrimSpace(item.Status) == "" {
		item.Status = "approved"
	}
	if strings.TrimSpace(item.Version) == "" {
		item.Version = "1.0.0"
	}
	if strings.TrimSpace(item.VersionKey) == "" {
		item.VersionKey = item.Source + ":" + item.CapabilityType + ":" + item.Publisher + ":" + item.CapabilityID + "@" + item.Version
	}
	if strings.TrimSpace(item.MCP.ID) == "" {
		item.MCP.ID = item.CapabilityID
	}
	if strings.TrimSpace(item.MCP.Name) == "" {
		item.MCP.Name = item.DisplayName
	}
	if strings.TrimSpace(item.MCP.AuthType) == "" {
		item.MCP.AuthType = "none"
	}
	if item.MCP.Source == "" {
		item.MCP.Source = corelib.MCPSourceMarket
	}
	for i := range item.SecretRequirements {
		if strings.TrimSpace(item.SecretRequirements[i].Scope) == "" {
			item.SecretRequirements[i].Scope = "user"
		}
		if strings.TrimSpace(item.SecretRequirements[i].StoragePolicy) == "" {
			item.SecretRequirements[i].StoragePolicy = "hub_or_local"
		}
		if item.SecretRequirements[i].Required == nil {
			required := true
			item.SecretRequirements[i].Required = &required
		}
	}
	item.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return item
}

func loadCapabilityMarketCustomerAccount(ctx context.Context, settings store.SystemSettingsRepository) CapabilityMarketCustomerAccount {
	account := CapabilityMarketCustomerAccount{}
	raw := capabilityMarketSettingRaw(ctx, settings, capabilityMarketCustomerAccountKey)
	if strings.TrimSpace(raw) == "" {
		return account
	}
	if err := json.Unmarshal([]byte(raw), &account); err == nil {
		return account
	}
	var wrapped struct {
		Value CapabilityMarketCustomerAccount `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &wrapped); err == nil {
		return wrapped.Value
	}
	return account
}

func capabilityMarketSettingString(ctx context.Context, settings store.SystemSettingsRepository, key string) string {
	raw := capabilityMarketSettingRaw(ctx, settings, key)
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var wrapped struct {
		Value string `json:"value"`
	}
	if json.Unmarshal([]byte(raw), &wrapped) == nil && strings.TrimSpace(wrapped.Value) != "" {
		return strings.TrimSpace(wrapped.Value)
	}
	var value string
	if json.Unmarshal([]byte(raw), &value) == nil {
		return strings.TrimSpace(value)
	}
	return strings.TrimSpace(raw)
}

func capabilityMarketSettingRaw(ctx context.Context, settings store.SystemSettingsRepository, key string) string {
	if settings == nil || strings.TrimSpace(key) == "" {
		return ""
	}
	raw, err := settings.Get(ctx, key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(raw)
}
func stringFromCapabilityMarketMap(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if value, ok := m[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func firstCapabilityMarketNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func capabilityMarketCustomerID(hubID, tenantID, adminEmail string) string {
	hubID = strings.TrimSpace(hubID)
	tenantID = strings.TrimSpace(tenantID)
	adminEmail = strings.TrimSpace(adminEmail)
	if hubID != "" && tenantID != "" {
		return hubID + ":" + tenantID
	}
	return firstCapabilityMarketNonEmpty(hubID, adminEmail)
}

// AdminMCPValidateHandler validates an MCP Server's connectivity, tool availability,
// schema correctness, and runtime health. Returns a combined ValidationReport.
func AdminMCPValidateHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			EndpointURL string            `json:"endpoint_url"`
			Transport   string            `json:"transport"`
			Headers     map[string]string `json:"headers,omitempty"`
			APIKey      string            `json:"api_key,omitempty"`
			Checks      []string          `json:"checks"` // ["all"] or subset of ["connectivity","tools","schema","health"]
		}
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "invalid request body")
			return
		}
		if strings.TrimSpace(req.EndpointURL) == "" {
			writeError(w, http.StatusBadRequest, "MISSING_ENDPOINT", "endpoint_url is required")
			return
		}

		config := mcp.MCPServerConfig{
			EndpointURL: strings.TrimSpace(req.EndpointURL),
			Transport:   req.Transport,
			Headers:     req.Headers,
			APIKey:      req.APIKey,
		}

		validator := mcp.NewValidator()
		report, err := validator.Validate(r.Context(), config)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "VALIDATION_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, report)
	}
}

// AdminCapabilityMarketImportHandler imports a capability (Skill or MCP) from an
// external source (ClawHub/GitHub) into HubCenter as a free capability package.
func AdminCapabilityMarketImportHandler(settings store.SystemSettingsRepository, skillStore *skill.SkillStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			CapabilityType string `json:"capability_type"` // "skill" | "mcp"
			Source         string `json:"source"`          // "clawhub" | "github"
			InstallRef     string `json:"install_ref"`     // source-specific install reference
			RunValidation  bool   `json:"run_validation"`  // run MCP validation before import
			DisplayName    string `json:"display_name"`
			Description    string `json:"description"`
			EndpointURL    string `json:"endpoint_url,omitempty"` // for MCP imports
			PackageKind    string `json:"package_kind,omitempty"` // "skill" | "suite"; suite auto-detected for GitHub repos
			SuiteID        string `json:"suite_id,omitempty"`
			PublishMembers *bool  `json:"publish_members,omitempty"`
		}
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "invalid request body")
			return
		}

		capType := corelib.NormalizeCapabilityType(req.CapabilityType)
		source := corelib.NormalizeCapabilitySource(req.Source)
		if capType == corelib.CapabilityTypePlugin {
			writeError(w, http.StatusBadRequest, "USE_PLUGIN_CATALOG", "use plugin-catalog")
			return
		}

		if capType == "" {
			writeError(w, http.StatusBadRequest, "MISSING_TYPE", "capability_type is required (skill or mcp)")
			return
		}
		if source == "" || source == corelib.CapabilitySourceHubCenter {
			writeError(w, http.StatusBadRequest, "INVALID_SOURCE", "source must be clawhub or github (cannot import from self)")
			return
		}
		if strings.TrimSpace(req.InstallRef) == "" && strings.TrimSpace(req.EndpointURL) == "" {
			writeError(w, http.StatusBadRequest, "MISSING_REF", "install_ref or endpoint_url is required")
			return
		}

		result := map[string]any{
			"capability_type": capType,
			"source":          source,
			"pricing":         corelib.CapabilityPricingFree,
			"imported_at":     time.Now().UTC().Format(time.RFC3339),
		}

		switch capType {
		case corelib.CapabilityTypeSkill:
			// A GitHub repository URL may contain multiple Skills. Import it as
			// one Suite for the Capability Catalog while retaining each member as
			// an independently downloadable Skill for legacy clients.
			if source == corelib.CapabilitySourceGitHub && (strings.EqualFold(strings.TrimSpace(req.PackageKind), "suite") || looksLikeGitHubRepositoryURL(req.InstallRef)) {
				importer := skill.NewRemoteImporter()
				imported, importErr := importer.ImportFromURL(req.InstallRef)
				if importErr != nil {
					writeError(w, http.StatusBadGateway, "DOWNLOAD_FAILED", "failed to import GitHub Suite: "+importErr.Error())
					return
				}
				if imported.Suite != nil || (strings.EqualFold(strings.TrimSpace(req.PackageKind), "suite") && len(imported.Skills) > 0) {
					if skillStore == nil {
						writeError(w, http.StatusServiceUnavailable, "PERSIST_UNAVAILABLE", "skill store is not configured")
						return
					}
					var suite skill.SkillSuiteFull
					if imported.Suite != nil {
						suite = *imported.Suite
					} else {
						member := imported.Skills[0]
						suite = skill.SkillSuiteFull{SkillSuiteMeta: skill.SkillSuiteMeta{ID: "github-import-suite", Name: member.Name, Description: member.Description, Version: member.Version, SourceURL: member.SourceURL, Visible: true, Status: "published"}, Skills: append([]skill.HubSkillFull(nil), imported.Skills...), Manifest: skill.SuiteManifest{Format: "skill-suite.v1"}}
						for i, sk := range imported.Skills {
							suite.Members = append(suite.Members, skill.SkillSuiteMember{SkillID: sk.ID, Name: sk.Name, Version: sk.Version, Required: true, Order: i})
						}
					}
					if strings.TrimSpace(req.SuiteID) != "" {
						suite.ID = strings.TrimSpace(req.SuiteID)
					}
					existingSuite := false
					if existing, getErr := skillStore.GetSuite(suite.ID); getErr == nil && existing != nil {
						existingSuite = true
						// Re-imports are idempotent: preserve moderation state and
						// counters instead of silently resetting an approved/hidden Suite.
						suite.Status = existing.Status
						suite.TrustLevel = existing.TrustLevel
						suite.Visible = existing.Visible
						suite.Downloads = existing.Downloads
					}
					if raw, marshalErr := json.Marshal(suite.Skills); marshalErr == nil {
						sum := sha256.Sum256(raw)
						suite.PackageSHA256 = hex.EncodeToString(sum[:])
					}
					if !existingSuite {
						suite.TrustLevel = "trusted"
						suite.Status = "published"
						suite.Visible = true
					}
					if err := skillStore.PublishSuite(suite); err != nil {
						writeError(w, http.StatusInternalServerError, "PERSIST_FAILED", "failed to publish Suite: "+err.Error())
						return
					}
					publishMembers := req.PublishMembers == nil || *req.PublishMembers
					published := make([]string, 0, len(imported.Skills))
					if publishMembers && skillStore != nil {
						for _, member := range imported.Skills {
							if existing, getErr := skillStore.Get(member.ID); getErr == nil && existing != nil {
								member.TrustLevel = existing.TrustLevel
								member.Visible = existing.Visible
								member.Status = existing.Status
							} else {
								member.TrustLevel = "trusted"
								member.Visible = true
								member.Status = "published"
							}
							if err := skillStore.Publish(member); err != nil {
								imported.Errors = append(imported.Errors, "publish "+member.Name+": "+err.Error())
								continue
							}
							published = append(published, member.Name)
						}
					}
					if len(imported.Errors) > 0 {
						suite.Status = "needs_review"
						suite.Visible = false
						_ = skillStore.PublishSuite(suite)
					}
					result["package_kind"] = "suite"
					result["capability_id"] = suite.ID
					result["display_name"] = suite.Name
					result["description"] = suite.Description
					result["version"] = suite.Version
					result["suite"] = suite
					result["published"] = published
					if len(imported.Errors) > 0 {
						result["errors"] = imported.Errors
					}
					result["total"] = len(imported.Skills)
					writeJSON(w, http.StatusOK, result)
					return
				}
			}
			// Download and register skill from external source.
			client := coreskill.DefaultHubClient()
			var entry *corelib.NLSkillEntry
			var err error
			switch source {
			case corelib.CapabilitySourceClawHub:
				entry, err = client.DownloadClawHub(r.Context(), req.InstallRef)
			case corelib.CapabilitySourceGitHub:
				entry, err = client.DownloadGitHub(r.Context(), req.InstallRef)
			default:
				writeError(w, http.StatusBadRequest, "UNSUPPORTED_SOURCE", "unsupported source for skill import: "+source)
				return
			}
			if err != nil {
				writeError(w, http.StatusBadGateway, "DOWNLOAD_FAILED", "failed to download skill: "+err.Error())
				return
			}
			if entry != nil {
				result["capability_id"] = entry.Name
				result["display_name"] = entry.Name
				result["description"] = entry.Description
				result["version"] = entry.HubVersion

				downloadDir := ""
				if source == corelib.CapabilitySourceClawHub {
					downloadDir = strings.TrimSpace(entry.SkillDir)
					if coreskill.EphemeralSkillDownloadDir(downloadDir) {
						defer func() { _ = os.RemoveAll(downloadDir) }()
					}
					// Bash steps name the temp folder. The catalog copy is
					// {baseDir}, the same token a desktop install rewrites.
					coreskill.RetargetInstalledSkillPaths(entry, downloadDir, "{baseDir}")
				}

				// Persist to SkillStore so it appears in the Capability Catalog.
				if skillStore != nil {
					now := time.Now().UTC().Format(time.RFC3339)
					// Ensure SourceProject is always set for dedup.
					sourceURL := entry.SourceProject
					if sourceURL == "" {
						sourceURL = source + ":" + req.InstallRef
					}
					hubSkill := skill.HubSkillFull{
						HubSkillMeta: skill.HubSkillMeta{
							ID:          skill.GenerateImportID(),
							Name:        entry.Name,
							Description: entry.Description,
							Version:     entry.HubVersion,
							TrustLevel:  entry.TrustLevel,
							CreatedAt:   now,
							UpdatedAt:   now,
							Visible:     true,
							Status:      "published",
							SourceURL:   sourceURL,
						},
						Triggers: entry.Triggers,
					}
					if hubSkill.TrustLevel == "" {
						hubSkill.TrustLevel = "community"
					}
					// Convert NLSkillStep to HubSkillStep
					for _, step := range entry.Steps {
						hubSkill.Steps = append(hubSkill.Steps, skill.HubSkillStep{
							Action:  step.Action,
							Params:  step.Params,
							OnError: step.OnError,
						})
					}
					if downloadDir != "" {
						files, filesErr := coreskill.PackageFilesBase64(downloadDir)
						if filesErr != nil {
							writeError(w, http.StatusBadGateway, "PACKAGE_FILES_FAILED", "failed to read skill package: "+filesErr.Error())
							return
						}
						hubSkill.Files = files
					}
					// Check for duplicate by source URL + name
					if existing := skillStore.FindBySourceURL(sourceURL, entry.Name); existing != nil {
						hubSkill.ID = existing.ID
						hubSkill.CreatedAt = existing.CreatedAt
						hubSkill.Downloads = existing.Downloads
						hubSkill.DownloadCount = existing.DownloadCount
						hubSkill.RatingSum = existing.RatingSum
						hubSkill.RatingCount = existing.RatingCount
						hubSkill.AvgRating = existing.AvgRating
					}
					if err := skillStore.Publish(hubSkill); err != nil {
						result["publish_warning"] = "downloaded but failed to publish to catalog: " + err.Error()
					} else {
						result["published"] = true
						result["skill_id"] = hubSkill.ID
					}
				}
			}

		case corelib.CapabilityTypeMCP:
			// Register MCP configuration.
			capID := strings.TrimSpace(req.InstallRef)
			if capID == "" {
				capID = strings.TrimSpace(req.DisplayName)
			}
			result["capability_id"] = capID
			result["display_name"] = req.DisplayName
			result["description"] = req.Description

			// Run MCP validation if requested.
			if req.RunValidation && strings.TrimSpace(req.EndpointURL) != "" {
				config := mcp.MCPServerConfig{
					EndpointURL: strings.TrimSpace(req.EndpointURL),
					Transport:   "streamable-http",
				}
				validator := mcp.NewValidator()
				report, _ := validator.Validate(r.Context(), config)
				if report != nil {
					result["validation_report"] = report
					if report.OverallStatus == "fail" {
						result["validation_status"] = "failed"
					} else {
						result["validation_status"] = "passed"
					}
				}
			}

			// Store in MCP catalog (normalize entry to fill defaults).
			if settings != nil {
				catalog, _ := loadCapabilityMarketMCPCatalog(r.Context(), settings)
				entry := normalizeCapabilityMarketMCPEntry(CapabilityMarketMCPEntry{
					ID:             capID,
					CapabilityID:   capID,
					CapabilityType: corelib.CapabilityTypeMCP,
					DisplayName:    req.DisplayName,
					Description:    req.Description,
					Source:         source,
					Pricing:        map[string]any{"mode": corelib.CapabilityPricingFree},
					MCP: corelib.MCPServerEntry{
						EndpointURL: strings.TrimSpace(req.EndpointURL),
						Name:        req.DisplayName,
					},
				})
				// Override source to preserve the external origin (normalizeCapabilityMarketMCPEntry sets it to hubcenter).
				entry.Source = source
				// Upsert: replace if exists, append if new.
				replaced := false
				for i := range catalog.Items {
					if catalog.Items[i].CapabilityID == capID {
						catalog.Items[i] = entry
						replaced = true
						break
					}
				}
				if !replaced {
					catalog.Items = append(catalog.Items, entry)
				}
				_ = saveCapabilityMarketMCPCatalog(r.Context(), settings, catalog)
			}

		default:
			writeError(w, http.StatusBadRequest, "UNSUPPORTED_TYPE", "unsupported capability_type: "+capType)
			return
		}

		writeJSON(w, http.StatusOK, result)
	}
}

// looksLikeGitHubRepositoryURL distinguishes a human-entered repository URL
// from the JSON install refs used by the mixed Skill search API. Raw file URLs
// and serialized candidates continue through the legacy single-Skill importer.
func looksLikeGitHubRepositoryURL(raw string) bool {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if !strings.HasPrefix(strings.ToLower(u), "https://github.com/") && !strings.HasPrefix(strings.ToLower(u), "http://github.com/") {
		return false
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(u, "https://github.com/"), "http://github.com/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	for _, p := range parts[2:] {
		if strings.EqualFold(p, "blob") || strings.EqualFold(p, "raw") {
			return false
		}
	}
	return true
}
