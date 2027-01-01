package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/mcp"
	coreskill "github.com/RapidAI/CodeClaw/corelib/skill"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/capability"
	"github.com/RapidAI/CodeClaw/hub/internal/center"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
	maclawappcontract "github.com/RapidAI/CodeClaw/internal/maclawappcontract"
)

const capabilityMarketPolicySettingKey = "capability_market_policy"

var errCapabilityRefAmbiguous = errors.New("capability_ref matches multiple capabilities")

const enterpriseSkillUploadMaxBytes = 10 << 20
const enterpriseSkillPackageExportMaxBytes = enterpriseSkillUploadMaxBytes
const enterpriseMaclawAppPackageSubmitMaxBytes = 2 << 20

const enterpriseSkillSuiteUploadMaxBytes = 25 << 20

func MarketplacePageHandler(product string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		_, _ = w.Write([]byte(`<!doctype html><html><head><meta charset="utf-8"><title>Capability Marketplace</title><meta name="viewport" content="width=device-width,initial-scale=1"><style>body{font-family:Segoe UI,Arial,sans-serif;margin:0;background:#f7f8fb;color:#20242c}.wrap{max-width:880px;margin:48px auto;padding:0 24px}.panel{background:#fff;border:1px solid #e3e7ef;border-radius:8px;padding:28px;box-shadow:0 10px 30px rgba(24,35,60,.06)}h1{margin:0 0 12px;font-size:28px}.muted{color:#657084;line-height:1.6}.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(180px,1fr));gap:12px;margin-top:22px}.item{border:1px solid #e6eaf2;border-radius:8px;padding:14px;background:#fbfcff}.item b{display:block;margin-bottom:6px}</style></head><body><main class="wrap"><section class="panel"><h1>Capability Marketplace</h1><p class="muted">This endpoint is reserved for the unified Skill and MCP marketplace. The API is available under <code>/api/capabilities</code>; the full web UI can be mounted here.</p><div class="grid"><div class="item"><b>Skill</b><span class="muted">Packages and executable abilities.</span></div><div class="item"><b>MCP</b><span class="muted">Server configs, tools, and secret bindings.</span></div><div class="item"><b>Enterprise</b><span class="muted">Managed deployments and recommendations.</span></div></div></section></main></body></html>`))
	}
}

func CapabilityListHandler(svc *capability.Service, identityOpt ...viewerAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := marketplaceRequestContext(r, identityOpt...)
		items, err := svc.List(ctx, r.URL.Query().Get("type"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_LIST_FAILED", err.Error())
			return
		}
		normalizeCapabilityDisplayNames(items)
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func AdminCapabilityListHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		items, err := svc.List(ctx, r.URL.Query().Get("type"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_LIST_FAILED", err.Error())
			return
		}
		normalizeCapabilityDisplayNames(items)
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

// AdminCapabilityBackfillDisplayNamesHandler rewrites stored skill display_name
// values from package skill.md/skill.yaml (or humanized slug fallback).
// Query:
//
//	dry_run=1  preview only
//	force=1    rewrite even when current display_name already looks human
func AdminCapabilityBackfillDisplayNamesHandler(svc *capability.Service, dataDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		tenantID := capabilityTenantIDFromRequest(r)
		dryRun := queryBoolFlag(r, "dry_run")
		force := queryBoolFlag(r, "force")
		items, err := svc.List(ctx, corelib.CapabilityTypeSkill)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_LIST_FAILED", err.Error())
			return
		}
		const maxResultItems = 200
		results := make([]map[string]any, 0, minInt(len(items), maxResultItems))
		updated, wouldUpdate, skipped, failed := 0, 0, 0, 0
		appendResult := func(entry map[string]any) {
			if len(results) < maxResultItems {
				results = append(results, entry)
			}
		}
		for _, item := range items {
			if isMaclawAppCapabilitySummary(item) {
				skipped++
				appendResult(map[string]any{
					"id":            item.ID,
					"capability_id": item.CapabilityID,
					"status":        "skipped",
					"reason":        "maclaw_app",
				})
				continue
			}
			from := strings.TrimSpace(item.DisplayName)
			// Always resolve first so a real package title can upgrade a merely
			// humanized slug (e.g. "PPT Master" -> "PPT 演示文稿大师").
			to, source, packageDesc := resolveCapabilityDisplayNameFromPackage(item, dataDir, tenantID)
			if strings.TrimSpace(to) == "" {
				failed++
				appendResult(map[string]any{
					"id":            item.ID,
					"capability_id": item.CapabilityID,
					"status":        "failed",
					"reason":        "empty_resolved_name",
					"from":          from,
				})
				continue
			}
			if to == from {
				skipped++
				appendResult(map[string]any{
					"id":            item.ID,
					"capability_id": item.CapabilityID,
					"status":        "skipped",
					"reason":        "unchanged",
					"display_name":  from,
					"source":        source,
				})
				continue
			}
			packageUpgrade := source == "package" && isPreferableSkillDisplayName(to)
			if !force && !packageUpgrade && !capabilityDisplayNameNeedsBackfill(from) {
				skipped++
				appendResult(map[string]any{
					"id":            item.ID,
					"capability_id": item.CapabilityID,
					"status":        "skipped",
					"reason":        "already_human_name",
					"display_name":  from,
					"source":        source,
				})
				continue
			}
			entry := map[string]any{
				"id":            item.ID,
				"capability_id": item.CapabilityID,
				"from":          from,
				"to":            to,
				"source":        source,
			}
			if dryRun {
				entry["status"] = "would_update"
				appendResult(entry)
				wouldUpdate++
				continue
			}
			metadata := mapFromRawJSON(json.RawMessage(item.MetadataJSON))
			metadata["skill_name"] = to
			metadata["display_name"] = to
			metadata["name"] = to
			descForUpdate := ""
			if packageDesc != "" && strings.TrimSpace(item.Description) == "" {
				descForUpdate = packageDesc
			}
			if err := svc.UpdateDisplayNameAndMetadata(ctx, item.ID, to, descForUpdate, jsonObjectString(metadata)); err != nil {
				failed++
				entry["status"] = "failed"
				entry["error"] = err.Error()
				appendResult(entry)
				continue
			}
			updated++
			entry["status"] = "updated"
			appendResult(entry)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"dry_run":         dryRun,
			"force":           force,
			"total":           len(items),
			"updated":         updated,
			"would_update":    wouldUpdate,
			"skipped":         skipped,
			"failed":          failed,
			"items":           results,
			"items_truncated": len(items) > maxResultItems,
		})
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func queryBoolFlag(r *http.Request, key string) bool {
	if r == nil {
		return false
	}
	v := strings.TrimSpace(r.URL.Query().Get(key))
	return strings.EqualFold(v, "1") || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
}

func isMaclawAppCapabilitySummary(item capability.CapabilitySummary) bool {
	if strings.EqualFold(item.CapabilityType, "maclaw_app") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(item.ManagedBy), "maclaw_app_upload") {
		return true
	}
	metadata := mapFromRawJSON(json.RawMessage(item.MetadataJSON))
	if boolFromAny(metadata["is_maclaw_app"]) || stringFromAny(metadata["product_kind"]) == "maclaw_app_skill" {
		return true
	}
	if stringFromAny(metadata["maclaw_app_id"]) != "" || stringFromAny(metadata["maclaw_app_name"]) != "" {
		return true
	}
	// Match the hub package key shape "…:maclaw-app:…" / "…:maclaw_app:…".
	// Avoid loose substring matches on capability_id (e.g. "my-maclaw-app-helper").
	gk := strings.ToLower(item.GlobalKey)
	return strings.Contains(gk, ":maclaw-app:") || strings.Contains(gk, ":maclaw_app:")
}

func capabilityDisplayNameNeedsBackfill(displayName string) bool {
	displayName = strings.TrimSpace(displayName)
	return displayName == "" || capabilityReferenceName(displayName) || looksLikeTechnicalSkillSlug(displayName)
}

func isPreferableSkillDisplayName(displayName string) bool {
	displayName = strings.TrimSpace(displayName)
	return displayName != "" && !capabilityReferenceName(displayName) && !looksLikeTechnicalSkillSlug(displayName)
}

func resolveCapabilityDisplayNameFromPackage(item capability.CapabilitySummary, dataDir, tenantID string) (name, source, description string) {
	// 1) Prefer package skill.md / skill.yaml human title when zip is available.
	// Use lightweight zip scan (no staging/preflight) for backfill performance.
	if path, err := resolveSkillPackagePath(&item, dataDir, tenantID); err == nil && path != "" {
		if n, d, err := readEnterpriseSkillPackageDisplayFields(path); err == nil {
			n = strings.TrimSpace(n)
			d = strings.TrimSpace(d)
			if n != "" && !capabilityReferenceName(n) {
				if looksLikeTechnicalSkillSlug(n) {
					if human := humanizeCapabilityReference(n); human != "" {
						return human, "package_humanized", d
					}
				}
				return n, "package", d
			}
		}
	}
	// 2) Prefer existing metadata human names.
	metadata := mapFromRawJSON(json.RawMessage(item.MetadataJSON))
	for _, candidate := range []string{
		stringFromAny(metadata["display_name"]),
		stringFromAny(metadata["skill_name"]),
		stringFromAny(metadata["name"]),
		item.DisplayName,
		item.CapabilityID,
	} {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || capabilityReferenceName(candidate) || looksLikeTechnicalSkillSlug(candidate) {
			continue
		}
		return candidate, "metadata", ""
	}
	// 3) Humanize slug / reference id.
	sourceID := firstNonEmpty(
		stringFromAny(metadata["skill_id"]),
		item.CapabilityID,
		item.DisplayName,
		item.GlobalKey,
		item.ID,
	)
	if human := humanizeCapabilityReference(sourceID); human != "" {
		return human, "humanize", ""
	}
	return firstNonEmpty(item.DisplayName, item.CapabilityID), "fallback", ""
}

func boolFromAny(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(strings.TrimSpace(t), "true") || t == "1"
	case float64:
		return t != 0
	case int:
		return t != 0
	default:
		return false
	}
}

func normalizeCapabilityDisplayNames(items []capability.CapabilitySummary) {
	for i := range items {
		normalizeCapabilityDisplayName(&items[i])
	}
}

func normalizeCapabilityDisplayName(item *capability.CapabilitySummary) {
	if item == nil {
		return
	}
	// Keep good human names as-is.
	if strings.TrimSpace(item.DisplayName) != "" && !capabilityReferenceName(item.DisplayName) && !looksLikeTechnicalSkillSlug(item.DisplayName) {
		return
	}
	metadata := mapFromRawJSON(json.RawMessage(item.MetadataJSON))
	manifest, _ := metadata["manifest"].(map[string]any)
	skill, _ := metadata["skill"].(map[string]any)
	for _, name := range []string{
		stringFromAny(metadata["display_name"]),
		stringFromAny(metadata["skill_name"]),
		stringFromAny(metadata["name"]),
		stringFromAny(skill["display_name"]),
		stringFromAny(skill["name"]),
		stringFromAny(manifest["display_name"]),
		stringFromAny(manifest["name"]),
	} {
		name = strings.TrimSpace(name)
		if name == "" || capabilityReferenceName(name) {
			continue
		}
		if looksLikeTechnicalSkillSlug(name) {
			continue
		}
		item.DisplayName = name
		return
	}
	// Fall back to humanized slug/id for reference-style or bare technical names.
	source := firstNonEmpty(item.DisplayName, item.CapabilityID, item.GlobalKey, item.ID)
	if human := humanizeCapabilityReference(source); human != "" {
		item.DisplayName = human
	}
}

// Thin wrappers keep call sites short while name policy lives in capability.
func capabilityReferenceName(value string) bool {
	return capability.LooksLikeCapabilityReference(value)
}

func looksLikeTechnicalSkillSlug(value string) bool {
	return capability.LooksLikeTechnicalSkillSlug(value)
}

func humanizeCapabilityReference(value string) string {
	return capability.HumanizeCapabilityReference(value)
}

func CapabilityDetailHandler(svc *capability.Service, identityOpt ...viewerAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := marketplaceRequestContext(r, identityOpt...)
		id := r.PathValue("id")
		if id == "" {
			writeError(w, http.StatusBadRequest, "INVALID_CAPABILITY_ID", "capability id is required")
			return
		}
		item, err := svc.Get(ctx, id)
		if errors.Is(err, capability.ErrNotFound) {
			writeError(w, http.StatusNotFound, "CAPABILITY_NOT_FOUND", "capability not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_GET_FAILED", err.Error())
			return
		}
		normalizeCapabilityDisplayName(item)
		writeJSON(w, http.StatusOK, item)
	}
}

func CapabilityVersionsHandler(svc *capability.Service, identityOpt ...viewerAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := marketplaceRequestContext(r, identityOpt...)
		id := r.PathValue("id")
		if id == "" {
			writeError(w, http.StatusBadRequest, "INVALID_CAPABILITY_ID", "capability id is required")
			return
		}
		items, err := svc.ListVersions(ctx, id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_VERSIONS_LIST_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

type capabilityInstallIntentRequest struct {
	CapabilityID   string          `json:"capability_id"`
	CapabilityType string          `json:"capability_type"`
	DisplayName    string          `json:"display_name,omitempty"`
	Description    string          `json:"description,omitempty"`
	Version        string          `json:"version,omitempty"`
	Source         string          `json:"source"`
	Pricing        string          `json:"pricing,omitempty"`
	Price          json.RawMessage `json:"price,omitempty"`
	License        json.RawMessage `json:"license,omitempty"`
	Metadata       json.RawMessage `json:"metadata,omitempty"`
	UserReason     string          `json:"user_reason,omitempty"`
}

type capabilityUpsertRequest struct {
	CapabilityType    string          `json:"capability_type"`
	Publisher         string          `json:"publisher"`
	CapabilityID      string          `json:"capability_id"`
	DisplayName       string          `json:"display_name"`
	Description       string          `json:"description,omitempty"`
	Source            string          `json:"source,omitempty"`
	ManagedBy         string          `json:"managed_by,omitempty"`
	Status            string          `json:"status,omitempty"`
	RelationToOrigin  string          `json:"relation_to_origin,omitempty"`
	GlobalKey         string          `json:"global_key,omitempty"`
	OriginKey         string          `json:"origin_key,omitempty"`
	Origin            json.RawMessage `json:"origin,omitempty"`
	Provenance        json.RawMessage `json:"provenance,omitempty"`
	Metadata          json.RawMessage `json:"metadata,omitempty"`
	Version           string          `json:"version,omitempty"`
	VersionKey        string          `json:"version_key,omitempty"`
	PackageURL        string          `json:"package_url,omitempty"`
	PackageChecksum   string          `json:"package_checksum,omitempty"`
	PackageSignature  string          `json:"package_signature,omitempty"`
	Manifest          json.RawMessage `json:"manifest,omitempty"`
	TypeConfig        json.RawMessage `json:"type_config,omitempty"`
	Permissions       json.RawMessage `json:"permissions,omitempty"`
	Pricing           json.RawMessage `json:"pricing,omitempty"`
	License           json.RawMessage `json:"license,omitempty"`
	Compatibility     json.RawMessage `json:"compatibility,omitempty"`
	VersionStatus     string          `json:"version_status,omitempty"`
	SetCurrentVersion bool            `json:"set_current_version"`
}

func AdminCapabilityUpsertHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		var req capabilityUpsertRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		if strings.TrimSpace(req.CapabilityID) == "" || strings.TrimSpace(req.DisplayName) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_CAPABILITY", "capability_id and display_name are required")
			return
		}
		item, err := svc.UpsertCapability(ctx, capability.UpsertCapabilityInput{
			CapabilityType:    req.CapabilityType,
			Publisher:         req.Publisher,
			CapabilityID:      req.CapabilityID,
			DisplayName:       req.DisplayName,
			Description:       req.Description,
			Source:            req.Source,
			ManagedBy:         req.ManagedBy,
			Status:            req.Status,
			RelationToOrigin:  req.RelationToOrigin,
			GlobalKey:         req.GlobalKey,
			OriginKey:         req.OriginKey,
			OriginJSON:        rawJSONOrDefault(req.Origin),
			ProvenanceJSON:    rawJSONOrDefault(req.Provenance),
			MetadataJSON:      rawJSONOrDefault(req.Metadata),
			Version:           req.Version,
			VersionKey:        req.VersionKey,
			PackageURL:        req.PackageURL,
			PackageChecksum:   req.PackageChecksum,
			PackageSignature:  req.PackageSignature,
			ManifestJSON:      rawJSONOrDefault(req.Manifest),
			TypeConfigJSON:    rawJSONOrDefault(req.TypeConfig),
			PermissionsJSON:   rawJSONOrDefault(req.Permissions),
			PricingJSON:       rawJSONOrDefault(req.Pricing),
			LicenseJSON:       rawJSONOrDefault(req.License),
			CompatibilityJSON: rawJSONOrDefault(req.Compatibility),
			VersionStatus:     req.VersionStatus,
			SetCurrentVersion: req.SetCurrentVersion || req.Version != "",
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_SAVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, item)
	}
}

type enterpriseSkillPackageMeta struct {
	SkillID     string
	Name        string
	Description string
	Version     string
	Manifest    string
	Files       map[string]string
	Steps       []corelib.NLSkillStep
	Triggers    []string
}

type enterpriseMaclawAppPackageEntry struct {
	Entry       map[string]any
	App         map[string]any
	Governance  map[string]any
	ID          string
	Name        string
	Description string
	Kind        string
}

type maclawAppReviewIssue struct {
	Path       string `json:"path,omitempty"`
	Severity   string `json:"severity,omitempty"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

func CapabilitySkillSubmitHandler(svc *capability.Service, identity viewerAuthenticator, dataDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, enterpriseSkillUploadMaxBytes+1)
		if err := r.ParseMultipartForm(enterpriseSkillUploadMaxBytes); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_UPLOAD", "invalid multipart skill upload")
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		file, header, err := r.FormFile("zip")
		if err != nil {
			writeError(w, http.StatusBadRequest, "MISSING_ZIP", "zip file is required")
			return
		}
		defer file.Close()
		if header != nil && header.Size > enterpriseSkillUploadMaxBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "UPLOAD_TOO_LARGE", "skill package is too large")
			return
		}
		root := enterpriseSkillPackageRoot(dataDir, principal.TenantID)
		if err := os.MkdirAll(root, 0o755); err != nil {
			writeError(w, http.StatusInternalServerError, "UPLOAD_STORE_FAILED", err.Error())
			return
		}
		tmp, err := os.CreateTemp(root, "upload-*.zip")
		if err != nil {
			writeError(w, http.StatusInternalServerError, "UPLOAD_STORE_FAILED", err.Error())
			return
		}
		h := sha256.New()
		written, copyErr := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(file, enterpriseSkillUploadMaxBytes+1))
		closeErr := tmp.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(tmp.Name())
			writeError(w, http.StatusInternalServerError, "UPLOAD_STORE_FAILED", firstNonEmpty(errorString(copyErr), errorString(closeErr)))
			return
		}
		if written > enterpriseSkillUploadMaxBytes {
			_ = os.Remove(tmp.Name())
			writeError(w, http.StatusRequestEntityTooLarge, "UPLOAD_TOO_LARGE", "skill package is too large")
			return
		}
		// Parse identity/manifest from the original upload first. HubCenter market
		// filtering drops runtime-only files (including skill_package_manifest.json)
		// so a post-filter meta read would lose ManifestJSON for capability versions.
		meta, err := readEnterpriseSkillPackageMeta(tmp.Name())
		if err != nil {
			_ = os.Remove(tmp.Name())
			writeError(w, http.StatusBadRequest, "INVALID_SKILL_PACKAGE", err.Error())
			return
		}
		// Drop runtime artifacts and enforce HubCenter package limits (size-first)
		// so enterprise packages remain market-uploadable.
		storePath, cleanupFiltered, filterErr := prepareSkillZipForHubCenterMarket(tmp.Name())
		if filterErr != nil {
			_ = os.Remove(tmp.Name())
			writeError(w, http.StatusBadRequest, skillMarketPackageErrorCode(filterErr), filterErr.Error())
			return
		}
		if storePath != tmp.Name() {
			_ = os.Remove(tmp.Name())
		}
		// cleanupFiltered removes a temp filtered zip; after a successful move
		// the path is gone — clear cleanup so we do not race Remove on finalPath.
		defer func() { cleanupFiltered() }()

		storeFile, openErr := os.Open(storePath)
		if openErr != nil {
			writeError(w, http.StatusInternalServerError, "UPLOAD_STORE_FAILED", openErr.Error())
			return
		}
		h = sha256.New()
		if _, copyErr := io.Copy(h, storeFile); copyErr != nil {
			_ = storeFile.Close()
			writeError(w, http.StatusInternalServerError, "UPLOAD_STORE_FAILED", copyErr.Error())
			return
		}
		_ = storeFile.Close()
		checksum := hex.EncodeToString(h.Sum(nil))
		finalName := safeEnterpriseSkillPackageName(meta.SkillID, checksum) + ".zip"
		finalPath := filepath.Join(root, finalName)
		if err := moveEnterpriseSkillPackageIntoPlace(storePath, finalPath, checksum); err != nil {
			writeError(w, http.StatusInternalServerError, "UPLOAD_STORE_FAILED", err.Error())
			return
		}
		// Ownership transferred to finalPath.
		cleanupFiltered = func() {}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		versionKey := corelib.CapabilitySourceEnterpriseHub + ":" + corelib.CapabilityTypeSkill + ":" + meta.SkillID + "@" + checksum[:12]
		displayName := firstNonEmpty(meta.Name, humanizeCapabilityReference(meta.SkillID), meta.SkillID)
		metadata := map[string]any{
			"skill_id":        meta.SkillID,
			"hub_skill_id":    meta.SkillID,
			"skill_name":      displayName,
			"display_name":    displayName,
			"name":            displayName,
			"hub_url":         enterpriseHubPublicBaseURL(r),
			"publisher_email": principal.Email,
			"uploaded_by":     principal.UserID,
			"package_file":    finalName,
		}
		item, err := svc.UpsertCapability(ctx, capability.UpsertCapabilityInput{
			CapabilityType:    corelib.CapabilityTypeSkill,
			Publisher:         firstNonEmpty(principal.Email, principal.UserID, "enterprise"),
			CapabilityID:      meta.SkillID,
			GlobalKey:         corelib.CapabilitySourceEnterpriseHub + ":" + corelib.CapabilityTypeSkill + ":" + meta.SkillID,
			DisplayName:       displayName,
			Description:       meta.Description,
			Source:            corelib.CapabilitySourceEnterpriseHub,
			ManagedBy:         "user_upload",
			Status:            "approved",
			MetadataJSON:      jsonObjectString(metadata),
			Version:           firstNonEmpty(meta.Version, checksum[:12]),
			VersionKey:        versionKey,
			PackageURL:        "/api/v1/skills/" + url.PathEscape(meta.SkillID) + "/download",
			PackageChecksum:   checksum,
			ManifestJSON:      firstNonEmpty(meta.Manifest, jsonObjectString(map[string]any{"name": displayName, "description": meta.Description, "type": corelib.CapabilityTypeSkill})),
			TypeConfigJSON:    jsonObjectString(map[string]any{"package_format": "maclaw-skill-market", "skill_id": meta.SkillID, "skill_name": displayName}),
			SetCurrentVersion: true,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_SAVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"submission_id": item.CurrentVersionKey, "capability_id": item.ID, "version_key": item.CurrentVersionKey})
	}
}

// CapabilitySkillSuiteSubmitHandler stores a tenant-scoped Suite envelope in
// the enterprise capability market. A Suite is deliberately one capability
// record: its member definitions travel together and are installed atomically
// by Suite-aware clients.
func CapabilitySkillSuiteSubmitHandler(svc *capability.Service, identity viewerAuthenticator, dataDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, enterpriseSkillSuiteUploadMaxBytes+1)
		var req struct {
			Suite json.RawMessage `json:"suite"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_SUITE", "invalid Suite payload")
			return
		}
		var meta struct {
			ID          string            `json:"id"`
			Name        string            `json:"name"`
			Description string            `json:"description"`
			Version     string            `json:"version"`
			Permissions []string          `json:"permissions"`
			Members     []json.RawMessage `json:"members"`
			Skills      []json.RawMessage `json:"skills"`
		}
		if err := json.Unmarshal(req.Suite, &meta); err != nil || strings.TrimSpace(meta.ID) == "" || strings.TrimSpace(meta.Name) == "" || len(meta.Skills) < 2 || len(meta.Skills) > 32 || len(meta.Members) != len(meta.Skills) {
			writeError(w, http.StatusBadRequest, "INVALID_SUITE", "suite id, name, members, and at least two skills are required")
			return
		}
		if !safeEnterpriseSuiteID(meta.ID) {
			writeError(w, http.StatusBadRequest, "INVALID_SUITE", "invalid suite id")
			return
		}
		seenIDs := map[string]bool{}
		skillIDs := map[string]bool{}
		for _, rawSkill := range meta.Skills {
			var member struct {
				ID      string            `json:"id"`
				SkillID string            `json:"skill_id"`
				Name    string            `json:"name"`
				Files   map[string]string `json:"files"`
			}
			if err := json.Unmarshal(rawSkill, &member); err != nil || strings.TrimSpace(member.Name) == "" {
				writeError(w, http.StatusBadRequest, "INVALID_SUITE", "invalid suite member")
				return
			}
			memberID := strings.TrimSpace(firstNonEmpty(member.ID, member.SkillID, member.Name))
			if !safeEnterpriseSuiteID(memberID) || seenIDs[strings.ToLower(memberID)] {
				writeError(w, http.StatusBadRequest, "INVALID_SUITE", "duplicate or missing suite member id")
				return
			}
			seenIDs[strings.ToLower(memberID)] = true
			skillIDs[strings.ToLower(memberID)] = true
			for filePath, encoded := range member.Files {
				clean, ok := safeEnterpriseSuiteArchivePath(filePath)
				if !ok {
					writeError(w, http.StatusBadRequest, "INVALID_SUITE", "invalid suite member file path")
					return
				}
				decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
				if decodeErr != nil || len(decoded) > 256<<10 {
					writeError(w, http.StatusBadRequest, "INVALID_SUITE", "invalid or oversized suite member file")
					return
				}
				if strings.EqualFold(path.Base(clean), "skill.yaml") {
					if _, parseErr := coreskill.ParseSkillYAMLFile(decoded); parseErr != nil {
						writeError(w, http.StatusBadRequest, "INVALID_SUITE", "invalid suite member skill.yaml")
						return
					}
				}
			}
		}
		for _, rawMember := range meta.Members {
			var member struct {
				ID  string `json:"skill_id"`
				Ref string `json:"skill_ref"`
			}
			if err := json.Unmarshal(rawMember, &member); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_SUITE", "invalid suite member manifest")
				return
			}
			memberID := strings.TrimSpace(firstNonEmpty(member.ID, member.Ref))
			if memberID == "" || !skillIDs[strings.ToLower(memberID)] {
				writeError(w, http.StatusBadRequest, "INVALID_SUITE", "suite member manifest does not match skills")
				return
			}
		}
		checksum, err := canonicalJSONSHA256(json.RawMessage(req.Suite))
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_SUITE", err.Error())
			return
		}
		root := enterpriseSkillSuitePackageRoot(dataDir, principal.TenantID)
		if err := os.MkdirAll(root, 0o755); err != nil {
			writeError(w, http.StatusInternalServerError, "UPLOAD_STORE_FAILED", err.Error())
			return
		}
		filename := safeEnterpriseSkillPackageName(meta.ID, checksum) + ".json"
		path := filepath.Join(root, filename)
		if err := os.WriteFile(path, req.Suite, 0o600); err != nil {
			writeError(w, http.StatusInternalServerError, "UPLOAD_STORE_FAILED", err.Error())
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		item, err := svc.UpsertCapability(ctx, capability.UpsertCapabilityInput{CapabilityType: corelib.CapabilityTypeSkill, Publisher: firstNonEmpty(principal.Email, principal.UserID, "enterprise"), CapabilityID: meta.ID, GlobalKey: corelib.CapabilitySourceEnterpriseHub + ":skill-suite:" + meta.ID, DisplayName: meta.Name, Description: meta.Description, Source: corelib.CapabilitySourceEnterpriseHub, ManagedBy: "suite_upload", Status: "approved", MetadataJSON: jsonObjectString(map[string]any{"package_kind": "suite", "suite_id": meta.ID, "package_file": filename, "member_count": len(meta.Skills), "permissions": meta.Permissions, "uploaded_by": principal.UserID}), Version: firstNonEmpty(meta.Version, checksum[:12]), VersionKey: corelib.CapabilitySourceEnterpriseHub + ":skill-suite:" + meta.ID + "@" + checksum[:12], PackageURL: "/api/capabilities/skill-suites/" + url.PathEscape(meta.ID) + "/download", PackageChecksum: checksum, ManifestJSON: string(req.Suite), TypeConfigJSON: jsonObjectString(map[string]any{"package_format": "skill-suite.v1", "member_count": len(meta.Skills)}), SetCurrentVersion: true})
		if err != nil {
			_ = os.Remove(path)
			writeError(w, http.StatusInternalServerError, "CAPABILITY_SAVE_FAILED", err.Error())
			return
		}
		memberIDs := suiteMemberIDs(req.Suite)
		_ = svc.RecordSuiteAuditEvent(ctx, meta.ID, "publish", principal.UserID, "", memberIDs)
		writeJSON(w, http.StatusOK, map[string]any{"suite_id": meta.ID, "submission_id": item.CurrentVersionKey, "capability_id": item.ID, "member_count": len(meta.Skills)})
	}
}

func CapabilitySkillSuiteDownloadHandler(svc *capability.Service, identity viewerAuthenticator, dataDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		if id == "" {
			writeError(w, http.StatusBadRequest, "INVALID_SUITE", "suite id is required")
			return
		}
		items, err := svc.List(capability.WithTenant(r.Context(), principal.TenantID), corelib.CapabilityTypeSkill)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "SUITE_LOOKUP_FAILED", err.Error())
			return
		}
		for _, item := range items {
			if item.Source != corelib.CapabilitySourceEnterpriseHub || !strings.EqualFold(item.CapabilityID, id) {
				continue
			}
			meta := mapFromRawJSON(json.RawMessage(item.MetadataJSON))
			if stringFromMap(meta, "package_kind") != "suite" {
				continue
			}
			file := stringFromMap(meta, "package_file")
			if filepath.Base(file) != file || filepath.Ext(file) != ".json" {
				continue
			}
			data, err := os.ReadFile(filepath.Join(enterpriseSkillSuitePackageRoot(dataDir, principal.TenantID), file))
			if err != nil {
				continue
			}
			// The capability version stores the canonical upload checksum. Refuse
			// to serve a tampered package instead of relying solely on the GUI's
			// client-side integrity validation.
			expectedChecksum := ""
			if versions, versionErr := svc.ListVersions(capability.WithTenant(r.Context(), principal.TenantID), item.CapabilityID); versionErr == nil {
				for _, version := range versions {
					if version.VersionKey == item.CurrentVersionKey {
						expectedChecksum = strings.TrimSpace(version.PackageChecksum)
						break
					}
				}
			}
			if expectedChecksum != "" && !strings.EqualFold(expectedChecksum, enterpriseSHA256Hex(data)) {
				writeError(w, http.StatusInternalServerError, "SUITE_INTEGRITY_FAILED", "stored Suite package checksum mismatch")
				return
			}
			if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "zip") {
				archive, zipErr := enterpriseSkillSuiteZip(data)
				if zipErr != nil {
					writeError(w, http.StatusInternalServerError, "SUITE_PACKAGE_FAILED", zipErr.Error())
					return
				}
				w.Header().Set("Content-Type", "application/zip")
				w.Header().Set("Content-Disposition", `attachment; filename="`+id+`.zip"`)
				_, _ = w.Write(archive)
				_ = svc.RecordSuiteAuditEvent(capability.WithTenant(r.Context(), principal.TenantID), id, "download", principal.UserID, r.URL.Query().Get("purchase_id"), suiteMemberIDs(data))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(data)
			_ = svc.RecordSuiteAuditEvent(capability.WithTenant(r.Context(), principal.TenantID), id, "download", principal.UserID, r.URL.Query().Get("purchase_id"), suiteMemberIDs(data))
			return
		}
		writeError(w, http.StatusNotFound, "SUITE_NOT_FOUND", "suite package not found")
	}
}

func suiteMemberIDs(raw []byte) []string {
	var v struct {
		Members []struct {
			SkillID  string `json:"skill_id"`
			SkillRef string `json:"skill_ref"`
		} `json:"members"`
	}
	_ = json.Unmarshal(raw, &v)
	out := make([]string, 0, len(v.Members))
	for _, m := range v.Members {
		if id := strings.TrimSpace(firstNonEmpty(m.SkillID, m.SkillRef)); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// CapabilitySkillSuiteRollbackHandler selects a previously published Suite
// version for the authenticated tenant.
func CapabilitySkillSuiteRollbackHandler(svc *capability.Service, identity viewerAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		var req struct {
			VersionKey string `json:"version_key"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil || strings.TrimSpace(req.VersionKey) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_VERSION", "version_key is required")
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		memberIDs := []string(nil)
		if versions, listErr := svc.ListVersions(ctx, strings.TrimSpace(r.PathValue("id"))); listErr == nil {
			for _, version := range versions {
				if version.VersionKey == strings.TrimSpace(req.VersionKey) {
					memberIDs = suiteMemberIDs([]byte(version.ManifestJSON))
					break
				}
			}
		}
		if err := svc.SetCurrentVersion(ctx, strings.TrimSpace(r.PathValue("id")), req.VersionKey); err != nil {
			writeError(w, http.StatusNotFound, "VERSION_NOT_FOUND", err.Error())
			return
		}
		_ = svc.RecordSuiteAuditEvent(ctx, strings.TrimSpace(r.PathValue("id")), "rollback", principal.UserID, "", memberIDs)
		writeJSON(w, http.StatusOK, map[string]any{"status": "rolled_back", "suite_id": strings.TrimSpace(r.PathValue("id")), "version_key": req.VersionKey})
	}
}

func CapabilitySkillSuiteAuditHandler(svc *capability.Service, identity viewerAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		limit := 200
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if parsed, parseErr := strconv.Atoi(raw); parseErr == nil && parsed > 0 && parsed < 1000 {
				limit = parsed
			}
		}
		events, err := svc.ListSuiteAuditEvents(capability.WithTenant(r.Context(), principal.TenantID), strings.TrimSpace(r.PathValue("id")), limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "AUDIT_LOOKUP_FAILED", err.Error())
			return
		}
		eventType := strings.TrimSpace(r.URL.Query().Get("event_type"))
		if eventType != "" {
			filtered := events[:0]
			for _, event := range events {
				if event.EventType == eventType {
					filtered = append(filtered, event)
				}
			}
			events = filtered
		}
		writeJSON(w, http.StatusOK, map[string]any{"events": events, "total": len(events)})
	}
}

// enterpriseSkillSuiteZip converts the stored Suite envelope into the same
// distributable archive shape used by HubCenter (suite.json plus member files).
func enterpriseSkillSuiteZip(raw []byte) ([]byte, error) {
	var suite struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Version string `json:"version"`
		Members []struct {
			SkillID  string `json:"skill_id"`
			Name     string `json:"name"`
			Required bool   `json:"required"`
		} `json:"members"`
		Skills []struct {
			ID           string            `json:"id"`
			Name         string            `json:"name"`
			Files        map[string]string `json:"files"`
			AgentSkillMD string            `json:"agent_skill_md"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(raw, &suite); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	f, err := zw.Create("suite.json")
	if err != nil {
		return nil, err
	}
	if _, err = f.Write(raw); err != nil {
		return nil, err
	}
	integrity := map[string]string{"suite.json": enterpriseSHA256Hex(raw)}
	archiveEntries := map[string]struct{}{strings.ToLower("suite.json"): {}}
	usedRoots := make(map[string]struct{}, len(suite.Skills))
	memberRoots := make(map[string]string, len(suite.Skills))
	for _, member := range suite.Skills {
		root := filepath.Base(strings.Trim(strings.ReplaceAll(firstNonEmpty(member.Name, member.ID), "\\", "/"), "/"))
		if root == "" || root == "." || root == ".." {
			continue
		}
		if _, exists := usedRoots[root]; exists {
			root = root + "-" + enterpriseSHA256Hex([]byte(member.ID))[:8]
		}
		usedRoots[root] = struct{}{}
		memberRoots[strings.ToLower(firstNonEmpty(member.ID, member.Name))] = root
		wroteDefinition := false
		for name, encoded := range member.Files {
			clean, ok := safeEnterpriseSuiteArchivePath(name)
			if !ok {
				continue
			}
			archiveName := "skills/" + root + "/" + clean
			if _, duplicate := archiveEntries[strings.ToLower(archiveName)]; duplicate {
				return nil, fmt.Errorf("duplicate suite archive entry: %s", archiveName)
			}
			archiveEntries[strings.ToLower(archiveName)] = struct{}{}
			decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
			if decodeErr != nil {
				continue
			}
			entry, createErr := zw.Create(archiveName)
			if createErr != nil {
				return nil, createErr
			}
			if _, err = entry.Write(decoded); err != nil {
				return nil, err
			}
			integrity["skills/"+root+"/"+clean] = enterpriseSHA256Hex(decoded)
			if strings.EqualFold(clean, "skill.md") || strings.EqualFold(clean, "skill.yaml") {
				wroteDefinition = true
			}
		}
		if strings.TrimSpace(member.AgentSkillMD) != "" && !wroteDefinition {
			archiveName := "skills/" + root + "/skill.md"
			if _, duplicate := archiveEntries[strings.ToLower(archiveName)]; duplicate {
				return nil, fmt.Errorf("duplicate suite archive entry: %s", archiveName)
			}
			archiveEntries[strings.ToLower(archiveName)] = struct{}{}
			entry, createErr := zw.Create(archiveName)
			if createErr != nil {
				return nil, createErr
			}
			if _, err = entry.Write([]byte(member.AgentSkillMD)); err != nil {
				return nil, err
			}
			integrity["skills/"+root+"/skill.md"] = enterpriseSHA256Hex([]byte(member.AgentSkillMD))
		}
	}
	suiteYAML := fmt.Sprintf("id: %q\nname: %q\nversion: %q\nmembers:\n", suite.ID, suite.Name, suite.Version)
	for _, member := range suite.Members {
		root := memberRoots[strings.ToLower(firstNonEmpty(member.SkillID, member.Name))]
		if root == "" {
			root = filepath.Base(strings.Trim(strings.ReplaceAll(firstNonEmpty(member.Name, member.SkillID), "\\", "/"), "/"))
		}
		suiteYAML += fmt.Sprintf("  - skill_id: %q\n    name: %q\n    path: %q\n    required: %t\n", member.SkillID, member.Name, "skills/"+root, member.Required)
	}
	suiteYAMLBytes := []byte(suiteYAML)
	f, err = zw.Create("suite.yaml")
	if err != nil {
		return nil, err
	}
	if _, err = f.Write(suiteYAMLBytes); err != nil {
		return nil, err
	}
	integrity["suite.yaml"] = enterpriseSHA256Hex(suiteYAMLBytes)
	manifest, _ := json.MarshalIndent(map[string]any{"files": integrity}, "", "  ")
	f, err = zw.Create("suite_integrity_manifest.json")
	if err != nil {
		return nil, err
	}
	if _, err = f.Write(manifest); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func safeEnterpriseSuiteArchivePath(name string) (string, bool) {
	n := strings.TrimRight(strings.ReplaceAll(name, "\\", "/"), "/")
	if n == "" || strings.HasPrefix(n, "/") || strings.HasPrefix(n, "//") {
		return "", false
	}
	clean := path.Clean(n)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") || (len(clean) > 1 && clean[1] == ':') {
		return "", false
	}
	return clean, true
}

func safeEnterpriseSuiteID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	for i, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			if i == 0 && (r == '-' || r == '_' || r == '.') {
				return false
			}
			continue
		}
		return false
	}
	return true
}

func enterpriseSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func CapabilityMaclawAppSubmitHandler(svc *capability.Service, identity viewerAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, enterpriseMaclawAppPackageSubmitMaxBytes+1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_MACLAW_APP_PACKAGE", "read maclaw app package failed")
			return
		}
		if len(body) > enterpriseMaclawAppPackageSubmitMaxBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "MACLAW_APP_PACKAGE_TOO_LARGE", "maclaw app package is too large")
			return
		}
		pkg, sourceSubmissionID, err := decodeMaclawAppSubmitPackage(body)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_MACLAW_APP_PACKAGE", err.Error())
			return
		}
		entries, err := parseEnterpriseMaclawAppPackageEntries(pkg)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_MACLAW_APP_PACKAGE", err.Error())
			return
		}
		checksum, err := canonicalJSONSHA256(pkg)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_MACLAW_APP_PACKAGE", err.Error())
			return
		}
		reviewIssues := enterpriseMaclawAppReadyReviewIssues(entries)
		if issue := firstBlockingEnterpriseMaclawAppReviewIssue(reviewIssues); issue != nil {
			writeErrorWithFields(w, http.StatusBadRequest, "MACLAW_APP_PACKAGE_NOT_READY", fmt.Sprintf("maclaw app package is not ready for Hub submission: %s: %s", issue.Path, issue.Message), map[string]any{
				"review_issues": maclawAppReviewIssuesToMaps(reviewIssues),
			})
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		submissions := make([]map[string]any, 0, len(entries))
		for _, entry := range entries {
			version := firstNonEmpty(stringFromMap(entry.App, "version"), checksum[:12])
			versionKey := corelib.CapabilitySourceEnterpriseHub + ":" + corelib.CapabilityTypeSkill + ":maclaw-app:" + entry.ID + "@" + checksum[:12]
			metadata := enterpriseMaclawAppCapabilityMetadata(pkg, entry, checksum, principal, sourceSubmissionID)
			item, err := svc.UpsertCapability(ctx, capability.UpsertCapabilityInput{
				CapabilityType:    corelib.CapabilityTypeSkill,
				Publisher:         firstNonEmpty(principal.Email, principal.UserID, "enterprise"),
				CapabilityID:      entry.ID,
				GlobalKey:         corelib.CapabilitySourceEnterpriseHub + ":" + corelib.CapabilityTypeSkill + ":maclaw-app:" + entry.ID,
				DisplayName:       entry.Name,
				Description:       entry.Description,
				Source:            corelib.CapabilitySourceEnterpriseHub,
				ManagedBy:         "maclaw_app_upload",
				Status:            "pending_review",
				MetadataJSON:      jsonObjectString(metadata),
				Version:           version,
				VersionKey:        versionKey,
				PackageChecksum:   checksum,
				ManifestJSON:      jsonObjectString(entry.Entry),
				TypeConfigJSON:    jsonObjectString(map[string]any{"package_format": "maclaw.app.pack.v1", "app_id": entry.ID, "app_kind": entry.Kind}),
				CompatibilityJSON: jsonObjectString(map[string]any{"requires_maclaw_app_runtime": true}),
				VersionStatus:     "pending_review",
				SetCurrentVersion: true,
			})
			if err != nil {
				writeError(w, http.StatusInternalServerError, "MACLAW_APP_SUBMIT_FAILED", err.Error())
				return
			}
			submissions = append(submissions, map[string]any{
				"submission_id": item.CurrentVersionKey,
				"capability_id": item.ID,
				"app_id":        entry.ID,
				"app_name":      entry.Name,
				"status":        item.Status,
				"version_key":   item.CurrentVersionKey,
			})
		}
		resp := map[string]any{
			"schema":         "maclaw.app.hub_submission.v1",
			"status":         "pending_review",
			"package_sha256": checksum,
			"app_count":      len(entries),
			"submissions":    submissions,
		}
		// Primary package-level identity fields for GUI clients. submission_id is
		// mandatory for queue rewrites and must never be the package checksum.
		if len(submissions) > 0 {
			resp["submission_id"] = submissions[0]["submission_id"]
			resp["capability_id"] = submissions[0]["capability_id"]
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

func AdminCapabilityMaclawAppReviewHandler(svc *capability.Service, decision string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		capabilityID := strings.TrimSpace(r.PathValue("id"))
		if capabilityID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_CAPABILITY_ID", "capability id is required")
			return
		}
		var req struct {
			Reason         string                 `json:"reason,omitempty"`
			Reviewer       string                 `json:"reviewer,omitempty"`
			RiskLevel      string                 `json:"risk_level,omitempty"`
			ApprovedScopes []string               `json:"approved_scopes,omitempty"`
			ReviewIssues   []maclawAppReviewIssue `json:"review_issues,omitempty"`
		}
		if err := decodeOptionalJSONBody(r.Body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		item, err := svc.Get(ctx, capabilityID)
		if errors.Is(err, capability.ErrNotFound) {
			writeError(w, http.StatusNotFound, "CAPABILITY_NOT_FOUND", "capability not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_GET_FAILED", err.Error())
			return
		}
		metadata := mapFromRawJSON(json.RawMessage(item.MetadataJSON))
		if !isEnterpriseMaclawAppCapability(*item, metadata) {
			writeError(w, http.StatusBadRequest, "NOT_MACLAW_APP_CAPABILITY", "capability is not a MaClaw App submission")
			return
		}
		currentStatus := strings.ToLower(strings.TrimSpace(item.Status))
		if currentStatus == "approved" || currentStatus == "published" || currentStatus == "revoked" {
			writeError(w, http.StatusConflict, "MACLAW_APP_REVIEW_TERMINAL", "reviewed MaClaw App capability cannot be changed here")
			return
		}
		if decision != "approve" && decision != "reject" {
			writeError(w, http.StatusBadRequest, "INVALID_REVIEW_DECISION", "review decision must be approve or reject")
			return
		}
		if currentStatus != "pending_review" && currentStatus != "review_failed" {
			writeError(w, http.StatusConflict, "MACLAW_APP_NOT_REVIEWABLE", "MaClaw App capability is not awaiting review")
			return
		}
		nextStatus := "approved"
		reviewState := "approved"
		var reviewIssues []map[string]any
		if decision == "reject" {
			nextStatus = "review_failed"
			reviewState = "review_failed"
			reason := strings.TrimSpace(req.Reason)
			reviewIssues = maclawAppReviewIssuesToMaps(req.ReviewIssues)
			if reason == "" && len(reviewIssues) == 0 {
				writeError(w, http.StatusBadRequest, "REJECTION_REASON_REQUIRED", "rejection reason or review_issues is required")
				return
			}
			if reason != "" && (len([]rune(reason)) < 10 || len([]rune(reason)) > 2000) {
				writeError(w, http.StatusBadRequest, "INVALID_REJECTION_REASON", "rejection reason must be 10-2000 characters")
				return
			}
		} else if err := ensureEnterpriseMaclawAppCapabilityReadyForApproval(ctx, svc, item.ID, item.CurrentVersionKey); err != nil {
			if readyErr, ok := err.(*enterpriseMaclawAppNotReadyError); ok {
				writeErrorWithFields(w, http.StatusBadRequest, "MACLAW_APP_PACKAGE_NOT_READY", readyErr.Error(), map[string]any{
					"review_issues": maclawAppReviewIssuesToMaps(readyErr.Issues),
				})
				return
			}
			writeError(w, http.StatusInternalServerError, "MACLAW_APP_REVIEW_READY_CHECK_FAILED", err.Error())
			return
		}
		reviewer := firstNonEmpty(strings.TrimSpace(req.Reviewer), "hub-admin")
		reviewedAt := time.Now().UTC().Format(time.RFC3339)
		metadata["review_state"] = reviewState
		metadata["reviewed_at"] = reviewedAt
		metadata["reviewer"] = reviewer
		if strings.TrimSpace(req.RiskLevel) != "" {
			metadata["risk_level"] = strings.TrimSpace(req.RiskLevel)
		}
		if decision == "approve" && len(req.ApprovedScopes) > 0 {
			metadata["approved_scopes"] = compactStringList(req.ApprovedScopes)
		}
		if decision == "reject" {
			if len(reviewIssues) == 0 {
				reviewIssues = maclawAppReviewIssuesToMaps([]maclawAppReviewIssue{{
					Path: "app.governance", Severity: "error", Message: strings.TrimSpace(req.Reason), Suggestion: "revise the MaClaw App package and resubmit",
				}})
			}
			metadata["review_issues"] = reviewIssues
			metadata["review_reason"] = strings.TrimSpace(req.Reason)
			delete(metadata, "approved_at")
			delete(metadata, "approved_scopes")
		} else {
			metadata["approved_at"] = reviewedAt
			delete(metadata, "review_issues")
			delete(metadata, "review_reason")
		}
		updated, err := svc.ReviewCapabilityVersion(ctx, item.ID, nextStatus, jsonObjectString(compactMetadata(metadata)))
		if errors.Is(err, capability.ErrNotFound) {
			writeError(w, http.StatusNotFound, "CAPABILITY_NOT_FOUND", "capability not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MACLAW_APP_REVIEW_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"status":     nextStatus,
			"capability": updated,
			"review": map[string]any{
				"state":       reviewState,
				"reviewer":    reviewer,
				"reviewed_at": reviewedAt,
			},
		})
	}
}

// decodeOptionalJSONBody accepts an empty body for actions whose metadata is
// optional, while rejecting malformed JSON and trailing JSON values. The latter
// prevents a partially decoded request from being applied unexpectedly.
func decodeOptionalJSONBody(body io.Reader, dst any) error {
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("request body must contain a single JSON value")
		}
		return err
	}
	return nil
}

func isEnterpriseMaclawAppCapability(item capability.CapabilitySummary, metadata map[string]any) bool {
	if metadata == nil {
		metadata = map[string]any{}
	}
	return metadata["is_maclaw_app"] == true ||
		strings.EqualFold(stringFromAny(metadata["product_kind"]), "maclaw_app_skill") ||
		strings.TrimSpace(stringFromAny(metadata["maclaw_app_id"])) != "" ||
		strings.EqualFold(strings.TrimSpace(item.ManagedBy), "maclaw_app_upload")
}

func compactStringList(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func AdminCapabilityMaclawAppPublishHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		capabilityID := strings.TrimSpace(r.PathValue("id"))
		if capabilityID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_CAPABILITY_ID", "capability id is required")
			return
		}
		var req struct {
			Publisher      string `json:"publisher,omitempty"`
			ReleaseChannel string `json:"release_channel,omitempty"`
			Notes          string `json:"notes,omitempty"`
		}
		if err := decodeOptionalJSONBody(r.Body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		item, err := svc.Get(ctx, capabilityID)
		if errors.Is(err, capability.ErrNotFound) {
			writeError(w, http.StatusNotFound, "CAPABILITY_NOT_FOUND", "capability not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_GET_FAILED", err.Error())
			return
		}
		metadata := mapFromRawJSON(json.RawMessage(item.MetadataJSON))
		if !isEnterpriseMaclawAppCapability(*item, metadata) {
			writeError(w, http.StatusBadRequest, "NOT_MACLAW_APP_CAPABILITY", "capability is not a MaClaw App submission")
			return
		}
		status := strings.TrimSpace(strings.ToLower(item.Status))
		if status == "published" {
			writeError(w, http.StatusConflict, "MACLAW_APP_ALREADY_PUBLISHED", "MaClaw App capability is already published")
			return
		}
		if status != "approved" {
			writeError(w, http.StatusConflict, "MACLAW_APP_NOT_APPROVED", "MaClaw App capability must be approved before publish")
			return
		}
		if err := ensureEnterpriseMaclawAppCapabilityReadyForApproval(ctx, svc, item.ID, item.CurrentVersionKey); err != nil {
			if readyErr, ok := err.(*enterpriseMaclawAppNotReadyError); ok {
				writeErrorWithFields(w, http.StatusBadRequest, "MACLAW_APP_PACKAGE_NOT_READY", readyErr.Error(), map[string]any{
					"review_issues": maclawAppReviewIssuesToMaps(readyErr.Issues),
				})
				return
			}
			writeError(w, http.StatusInternalServerError, "MACLAW_APP_PUBLISH_READY_CHECK_FAILED", err.Error())
			return
		}
		versions, err := svc.ListVersions(ctx, item.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_VERSIONS_FAILED", err.Error())
			return
		}
		version := currentCapabilityVersion(versions, item.CurrentVersionKey)
		if version == nil {
			writeError(w, http.StatusNotFound, "MACLAW_APP_PACKAGE_NOT_FOUND", "MaClaw App package version not found")
			return
		}
		publisher := firstNonEmpty(strings.TrimSpace(req.Publisher), "hub-admin")
		publishedAt := time.Now().UTC().Format(time.RFC3339)
		packageSHA := firstNonEmpty(version.PackageChecksum, stringFromAny(metadata["package_sha256"]))
		metadata["review_state"] = "published"
		metadata["published_at"] = publishedAt
		metadata["published_by"] = publisher
		metadata["release_channel"] = firstNonEmpty(strings.TrimSpace(req.ReleaseChannel), "stable")
		if notes := strings.TrimSpace(req.Notes); notes != "" {
			metadata["release_notes"] = notes
		}
		metadata["package_signature"] = enterpriseMaclawAppPackageSignature(packageSHA, version.VersionKey, publishedAt, publisher)
		updated, err := svc.ReviewCapabilityVersion(ctx, item.ID, "published", jsonObjectString(compactMetadata(metadata)))
		if errors.Is(err, capability.ErrNotFound) {
			writeError(w, http.StatusNotFound, "CAPABILITY_NOT_FOUND", "capability not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MACLAW_APP_PUBLISH_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"status":     "published",
			"capability": updated,
			"publish": map[string]any{
				"state":           "published",
				"published_by":    publisher,
				"published_at":    publishedAt,
				"release_channel": metadata["release_channel"],
				"package_sha256":  packageSHA,
				"signature":       metadata["package_signature"],
			},
		})
	}
}

func enterpriseMaclawAppPackageSignature(packageSHA, versionKey, publishedAt, publisher string) map[string]any {
	payload := enterpriseMaclawAppPackageSignaturePayload(packageSHA, versionKey, publishedAt, publisher)
	publicKey, privateKey := enterpriseMaclawAppPackageSigningKey()
	signature := ed25519.Sign(privateKey, []byte(payload))
	fingerprint := sha256.Sum256(publicKey)
	return compactMetadata(map[string]any{
		"schema":                 "maclaw.app.package_signature.v1",
		"algorithm":              "ed25519",
		"payload":                payload,
		"public_key_base64":      base64.StdEncoding.EncodeToString(publicKey),
		"public_key_fingerprint": "sha256:" + hex.EncodeToString(fingerprint[:]),
		"signature_base64":       base64.StdEncoding.EncodeToString(signature),
		"package_sha256":         strings.TrimSpace(packageSHA),
		"version_key":            strings.TrimSpace(versionKey),
		"signed_at":              strings.TrimSpace(publishedAt),
		"signed_by":              strings.TrimSpace(publisher),
	})
}

func enterpriseMaclawAppPackageSignaturePayload(packageSHA, versionKey, publishedAt, publisher string) string {
	return strings.Join([]string{"maclaw-app", strings.TrimSpace(packageSHA), strings.TrimSpace(versionKey), strings.TrimSpace(publishedAt), strings.TrimSpace(publisher)}, "\n")
}

func enterpriseMaclawAppPackageSigningKey() (ed25519.PublicKey, ed25519.PrivateKey) {
	seed := sha256.Sum256([]byte("maclaw-enterprise-hub-app-package-signing-key-v1"))
	privateKey := ed25519.NewKeyFromSeed(seed[:])
	publicKey := privateKey.Public().(ed25519.PublicKey)
	return publicKey, privateKey
}

type enterpriseMaclawAppNotReadyError struct {
	Message string
	Issues  []maclawAppReviewIssue
}

func (e *enterpriseMaclawAppNotReadyError) Error() string {
	if e == nil || strings.TrimSpace(e.Message) == "" {
		return "maclaw app package is not ready for Hub approval"
	}
	return e.Message
}

func ensureEnterpriseMaclawAppCapabilityReadyForApproval(ctx context.Context, svc *capability.Service, capabilityID, currentVersionKey string) error {
	versions, err := svc.ListVersions(ctx, capabilityID)
	if err != nil {
		return err
	}
	version := currentCapabilityVersion(versions, currentVersionKey)
	if version == nil || strings.TrimSpace(version.ManifestJSON) == "" {
		return &enterpriseMaclawAppNotReadyError{Message: "maclaw app package is not ready for Hub approval: stored manifest is missing", Issues: []maclawAppReviewIssue{{Path: "capability.version.manifest", Severity: "error", Message: "stored MaClaw App manifest is missing", Suggestion: "resubmit the app package before approval"}}}
	}
	entry := mapFromRawJSON(json.RawMessage(version.ManifestJSON))
	parsed, err := parseEnterpriseMaclawAppEntry(entry, "stored maclaw app")
	if err != nil {
		return &enterpriseMaclawAppNotReadyError{Message: "maclaw app package is not ready for Hub approval: stored manifest is invalid", Issues: []maclawAppReviewIssue{{Path: "capability.version.manifest", Severity: "error", Message: err.Error(), Suggestion: "resubmit a valid MaClaw App package before approval"}}}
	}
	issues := enterpriseMaclawAppReadyReviewIssues([]enterpriseMaclawAppPackageEntry{parsed})
	if issue := firstBlockingEnterpriseMaclawAppReviewIssue(issues); issue != nil {
		return &enterpriseMaclawAppNotReadyError{Message: fmt.Sprintf("maclaw app package is not ready for Hub approval: %s: %s", issue.Path, issue.Message), Issues: issues}
	}
	return nil
}
func enterpriseMaclawAppReadyReviewIssues(entries []enterpriseMaclawAppPackageEntry) []maclawAppReviewIssue {
	issues := []maclawAppReviewIssue{}
	for i, entry := range entries {
		path := fmt.Sprintf("apps[%d]", i)
		appPath := path + ".app"
		governancePath := appPath + ".governance"
		kind := strings.ToLower(strings.TrimSpace(entry.Kind))
		governance := entry.Governance
		if governance == nil {
			issues = append(issues, maclawAppReviewIssue{Path: governancePath, Severity: "warning", Message: "governance metadata is missing", Suggestion: "save the app from App Studio so workspace layout, result contract, dependencies and test evidence are recorded"})
		}

		workspaceLayout := enterpriseMaclawAppWorkspaceLayoutForEntry(entry)
		if workspaceLayout == nil {
			issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".workspaceLayout", Severity: "error", Message: "workspace layout evidence is required", Suggestion: "generate and save the visual MaClaw App workspace layout before submitting to Hub"})
		} else {
			regions := anySliceFromMap(workspaceLayout, "regions")
			if len(regions) == 0 {
				issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".workspaceLayout.regions", Severity: "error", Message: "workspace layout must include visual regions", Suggestion: "save the App Studio layout after arranging input, workbench and output regions"})
			}
			if enterpriseMaclawAppWorkspaceLayoutRegionWithRole(regions, "input") == "" {
				issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".workspaceLayout.regions", Severity: "error", Message: "workspace layout must include an input region", Suggestion: "add or mark one layout region as the data entry/input area"})
			}
			if enterpriseMaclawAppWorkspaceLayoutRegionWithRole(regions, "output") == "" {
				issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".workspaceLayout.regions", Severity: "error", Message: "workspace layout must include an output region", Suggestion: "add or mark one layout region as the result/output area"})
			}
			if issue := enterpriseMaclawAppWorkspaceLayoutReviewIssue(entry, governancePath); issue != nil {
				issues = append(issues, *issue)
			}
		}

		// Readiness requires governance.resultContract explicitly. Binding may
		// still carry a contract for runtime install metadata, but deleting
		// governance.resultContract must fail Hub submission review.
		resultContract := anyMapFromMap(governance, "resultContract", "result_contract")
		if resultContract == nil {
			issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".resultContract", Severity: "error", Message: "result contract is required", Suggestion: "declare whether the app returns approval status, content, business data, documents or artifacts"})
		} else if primary := enterpriseMaclawAppFirstString(resultContract, "primary", "primaryResult", "primary_result"); primary == "" {
			issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".resultContract.primary", Severity: "error", Message: "result contract must declare a primary result", Suggestion: "set resultContract.primary so installers and DataSrv can classify the app output"})
		}

		testEvidence := anyMapFromMap(governance, "testEvidence", "test_evidence")
		if testEvidence == nil {
			issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".testEvidence", Severity: "error", Message: "test evidence is required", Suggestion: "run the App Studio test protocol and submit the package produced after the test passes"})
		} else {
			if enterpriseMaclawAppFirstString(testEvidence, "runId", "run_id") == "" {
				issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".testEvidence.runId", Severity: "error", Message: "test evidence must include a run id", Suggestion: "rerun the app test protocol and keep the generated run evidence"})
			}
			if enterpriseMaclawAppFirstString(testEvidence, "testProtocolFingerprint", "test_protocol_fingerprint", "testProtocolHash", "test_protocol_hash") == "" {
				issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".testEvidence.testProtocolFingerprint", Severity: "error", Message: "test evidence must include the test protocol fingerprint", Suggestion: "save the test protocol and rerun the app test so evidence is tied to the tested protocol"})
			}
			if coverage := anyMapFromMap(testEvidence, "resultCoverage", "result_coverage"); coverage != nil {
				if ok, present := enterpriseMaclawAppFirstBool(coverage, "ok"); present && !ok {
					issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".testEvidence.resultCoverage", Severity: "error", Message: "test evidence does not cover the declared result contract", Suggestion: "rerun the app test and cover every required output type before submitting"})
				}
			}
			if kind == "enterprise_approval_app" {
				approval := anyMapFromMap(testEvidence, "approvalInstance", "approval_instance", "approval")
				if approval == nil {
					issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".testEvidence.approvalInstance", Severity: "error", Message: "approval app test evidence must include approval instance evidence", Suggestion: "run the approval app and verify my applications, my approvals or handled views before submitting"})
				} else {
					if firstNonEmpty(enterpriseMaclawAppFirstString(approval, "instanceId", "instance_id", "approvalInstanceId", "approval_instance_id", "workflowInstanceId", "workflow_instance_id"), enterpriseMaclawAppFirstString(approval, "approvalID", "approvalId", "approval_id")) == "" {
						issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".testEvidence.approvalInstance.instanceId", Severity: "error", Message: "approval instance evidence must include an instance id or approval id", Suggestion: "sync the tested approval instance to DataSrv and keep the returned approval id"})
					}
					if enterpriseMaclawAppFirstString(approval, "status", "approvalStatus", "approval_status", "resultStatus", "result_status") == "" {
						issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".testEvidence.approvalInstance.status", Severity: "error", Message: "approval instance evidence must include the current or final status", Suggestion: "open the approval instance view after running the workflow and save the refreshed evidence"})
					}
					if verified, present := enterpriseMaclawAppFirstBool(approval, "approvalInstanceViewVerified", "approval_instance_view_verified", "approvalViewVerified", "approval_view_verified", "viewVerified", "view_verified"); !present || !verified {
						issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".testEvidence.approvalInstance.approvalInstanceViewVerified", Severity: "error", Message: "approval app test evidence must verify an approval instance view", Suggestion: "verify my applications, my approvals, handled or attention view for the tested approval instance"})
					}
				}
			}
		}

		dependencyVerification := anyMapFromMap(governance, "dependencyVerification", "dependency_verification")
		if dependencyVerification == nil {
			issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".dependencyVerification", Severity: "error", Message: "dependency verification is required", Suggestion: "run dependency planning so every required Skill dependency has a resolvable install reference"})
		} else {
			if ok, present := enterpriseMaclawAppFirstBool(dependencyVerification, "ok", "verified", "dependencyCheckPassed", "dependency_check_passed"); present && !ok {
				issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".dependencyVerification.ok", Severity: "error", Message: "dependency verification failed", Suggestion: "install, publish or fix the missing required Skill dependencies before submitting"})
			}
			if blocked, present := enterpriseMaclawAppFirstBool(dependencyVerification, "blocked", "hasBlockedDependency", "has_blocked_dependency"); present && blocked {
				issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".dependencyVerification.blocked", Severity: "error", Message: "dependency verification contains blocked dependencies", Suggestion: "resolve blocked Skill dependencies before submitting the app package"})
			}
			if enterpriseMaclawAppNumberGreaterThanZero(dependencyVerification, "missingCount", "missing_count") {
				issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".dependencyVerification.missingCount", Severity: "error", Message: "dependency verification contains missing dependencies", Suggestion: "install or publish every required dependency and regenerate dependency verification"})
			}
			if enterpriseMaclawAppNumberGreaterThanZero(dependencyVerification, "blockedCount", "blocked_count") {
				issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".dependencyVerification.blockedCount", Severity: "error", Message: "dependency verification contains blocked dependencies", Suggestion: "fix blocked dependencies and regenerate dependency verification"})
			}
			verifiedSkills := anySliceFromMap(dependencyVerification, "skills")
			if len(verifiedSkills) == 0 {
				verifiedSkills = anySliceFromMap(dependencyVerification, "dependencies")
			}
			if len(verifiedSkills) == 0 {
				issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".dependencyVerification.skills", Severity: "error", Message: "dependency verification must include checked Skill dependencies", Suggestion: "submit the package after PlanMaclawAppInstall records the checked dependency list"})
			}
			for depIndex, raw := range verifiedSkills {
				dep, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if required, present := enterpriseMaclawAppFirstBool(dep, "required"); present && !required {
					continue
				}
				if firstNonEmpty(stringFromAny(dep["install_ref"]), stringFromAny(dep["installRef"])) == "" {
					issues = append(issues, maclawAppReviewIssue{Path: fmt.Sprintf("%s.dependencyVerification.skills[%d].install_ref", governancePath, depIndex), Severity: "error", Message: "verified required dependency must include install_ref", Suggestion: "publish the dependency Skill to Hub or SkillMarket and regenerate dependency verification"})
				}
			}
		}

		if kind == "enterprise_approval_app" {
			workflowMapping := enterpriseMaclawAppWorkflowMappingForEntry(entry)
			if workflowMapping == nil {
				issues = append(issues, maclawAppReviewIssue{Path: appPath + ".binding.workflow", Severity: "error", Message: "approval app requires workflow mapping", Suggestion: "map submit, approval, result and attention nodes before submitting the approval app"})
			} else {
				for _, pair := range []struct{ key, alt, message string }{{"submitNode", "submit_node", "approval app workflow mapping must include submit node"}, {"approvalNode", "approval_node", "approval app workflow mapping must include approval node"}, {"resultNode", "result_node", "approval app workflow mapping must include result node"}} {
					if firstNonEmpty(stringFromMap(workflowMapping, pair.key), stringFromMap(workflowMapping, pair.alt)) == "" {
						issues = append(issues, maclawAppReviewIssue{Path: appPath + ".binding.workflow." + pair.key, Severity: "error", Message: pair.message, Suggestion: "complete the approval workflow node mapping in App Studio"})
					}
				}
			}
			workflowContract := anyMapFromMap(governance, "workflowContract", "workflow_contract")
			if workflowContract == nil {
				workflowContract = anyMapFromMap(enterpriseMaclawAppBindingForEntry(entry), "workflowContract", "workflow_contract")
			}
			if workflowContract == nil {
				issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".workflowContract", Severity: "error", Message: "approval app requires workflow contract", Suggestion: "declare the approval workflow skill, object role and result mapping before submitting"})
			} else {
				if enterpriseMaclawAppFirstString(workflowContract, "workflowSkillId", "workflow_skill_id", "skillId", "skill_id") == "" {
					issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".workflowContract.workflowSkillId", Severity: "error", Message: "workflow contract must include workflow skill id", Suggestion: "bind the approval workflow Skill used by this app"})
				}
				if enterpriseMaclawAppFirstString(workflowContract, "objectRole", "object_role", "approvalObjectRole", "approval_object_role") == "" {
					issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".workflowContract.objectRole", Severity: "error", Message: "workflow contract must include approval object role", Suggestion: "set the business object role that the approval workflow manages"})
				}
				outputs := enterpriseMaclawAppWorkflowContractOutputs(workflowContract)
				for _, required := range []string{"workflow_result", "approval_instance", "outputs", "artifacts"} {
					if _, ok := outputs[required]; !ok {
						issues = append(issues, maclawAppReviewIssue{Path: governancePath + ".workflowContract.requiredOutputs", Severity: "error", Message: "workflow contract must include required output " + required, Suggestion: "declare workflow_result, approval_instance, outputs and artifacts so Hub can verify approval workflow result packages"})
					}
				}
			}
		}
	}
	return issues
}

func enterpriseMaclawAppWorkflowContractOutputs(contract map[string]any) map[string]struct{} {
	outputs := map[string]struct{}{}
	add := func(value string) {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			return
		}
		outputs[value] = struct{}{}
	}
	var collect func(any)
	collect = func(value any) {
		switch typed := value.(type) {
		case []any:
			for _, item := range typed {
				collect(item)
			}
		case []string:
			for _, item := range typed {
				add(item)
			}
		case map[string]any:
			for _, key := range []string{"id", "key", "name", "type", "kind", "field", "fieldName", "field_name", "value"} {
				if text := stringFromAny(typed[key]); text != "" {
					add(text)
				}
			}
		case string:
			for _, part := range strings.FieldsFunc(typed, func(r rune) bool { return r == ',' || r == ';' || r == '|' || r == '\n' || r == '	' || r == ' ' }) {
				add(part)
			}
		default:
			if text := stringFromAny(typed); text != "" {
				add(text)
			}
		}
	}
	for _, key := range []string{"requiredOutputs", "required_outputs", "outputContract", "output_contract", "resultOutputs", "result_outputs"} {
		collect(contract[key])
	}
	return outputs
}
func enterpriseMaclawAppNumberGreaterThanZero(values map[string]any, keys ...string) bool {
	value, ok := enterpriseMaclawAppFirstNumber(values, keys...)
	if !ok {
		return false
	}
	switch typed := value.(type) {
	case float64:
		return typed > 0
	case int:
		return typed > 0
	case int64:
		return typed > 0
	case json.Number:
		if parsed, err := typed.Float64(); err == nil {
			return parsed > 0
		}
	}
	return false
}
func firstBlockingEnterpriseMaclawAppReviewIssue(issues []maclawAppReviewIssue) *maclawAppReviewIssue {
	for i := range issues {
		severity := strings.ToLower(strings.TrimSpace(issues[i].Severity))
		if severity == "error" || severity == "critical" {
			return &issues[i]
		}
	}
	return nil
}

func enterpriseMaclawAppWorkspaceLayoutRegionWithRole(regions []any, role string) string {
	role = strings.ToLower(strings.TrimSpace(role))
	for _, raw := range regions {
		region, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(stringFromAny(region["role"])), role) {
			return stringFromMap(region, "id")
		}
	}
	return ""
}
func maclawAppReviewIssuesToMaps(issues []maclawAppReviewIssue) []map[string]any {
	out := make([]map[string]any, 0, len(issues))
	for _, issue := range issues {
		message := strings.TrimSpace(issue.Message)
		if message == "" {
			continue
		}
		severity := strings.TrimSpace(issue.Severity)
		if severity == "" {
			severity = "error"
		}
		out = append(out, compactMetadata(map[string]any{
			"path":       strings.TrimSpace(issue.Path),
			"severity":   severity,
			"message":    message,
			"suggestion": strings.TrimSpace(issue.Suggestion),
		}))
	}
	return out
}

func decodeMaclawAppSubmitPackage(body []byte) (map[string]any, string, error) {
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, "", fmt.Errorf("decode maclaw app package: %w", err)
	}
	sourceSubmissionID := stringFromMap(doc, "source_submission_id")
	if pkg, ok := doc["package"].(map[string]any); ok {
		return pkg, sourceSubmissionID, nil
	}
	return doc, sourceSubmissionID, nil
}

func parseEnterpriseMaclawAppPackageEntries(pkg map[string]any) ([]enterpriseMaclawAppPackageEntry, error) {
	switch stringFromMap(pkg, "schema") {
	case "maclaw.app.pack.v1":
		if stringFromMap(pkg, "privateMarker") != "x_maclaw_apps" {
			return nil, fmt.Errorf("maclaw app package privateMarker must be x_maclaw_apps")
		}
		rawApps, ok := pkg["apps"].([]any)
		if !ok || len(rawApps) == 0 {
			return nil, fmt.Errorf("maclaw app package apps must be a non-empty array")
		}
		entries := make([]enterpriseMaclawAppPackageEntry, 0, len(rawApps))
		seen := map[string]bool{}
		for i, raw := range rawApps {
			entry, ok := raw.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("maclaw app package apps[%d] must be an object", i)
			}
			parsed, err := parseEnterpriseMaclawAppEntry(entry, fmt.Sprintf("maclaw app package apps[%d]", i))
			if err != nil {
				return nil, err
			}
			if seen[strings.ToLower(parsed.ID)] {
				return nil, fmt.Errorf("duplicate maclaw app id %q", parsed.ID)
			}
			seen[strings.ToLower(parsed.ID)] = true
			entries = append(entries, parsed)
		}
		return entries, nil
	case "maclaw.app.v1":
		parsed, err := parseEnterpriseMaclawAppEntry(pkg, "maclaw app")
		if err != nil {
			return nil, err
		}
		return []enterpriseMaclawAppPackageEntry{parsed}, nil
	default:
		return nil, fmt.Errorf("maclaw app package schema must be maclaw.app.v1 or maclaw.app.pack.v1")
	}
}

func parseEnterpriseMaclawAppEntry(entry map[string]any, path string) (enterpriseMaclawAppPackageEntry, error) {
	if stringFromMap(entry, "schema") != "maclaw.app.v1" {
		return enterpriseMaclawAppPackageEntry{}, fmt.Errorf("%s schema must be maclaw.app.v1", path)
	}
	if stringFromMap(entry, "privateMarker") != "x_maclaw_apps" {
		return enterpriseMaclawAppPackageEntry{}, fmt.Errorf("%s privateMarker must be x_maclaw_apps", path)
	}
	app, ok := entry["app"].(map[string]any)
	if !ok {
		return enterpriseMaclawAppPackageEntry{}, fmt.Errorf("%s app must be an object", path)
	}
	id := stringFromMap(app, "id")
	name := stringFromMap(app, "name")
	if id == "" || name == "" {
		return enterpriseMaclawAppPackageEntry{}, fmt.Errorf("%s app.id and app.name are required", path)
	}
	governance, _ := app["governance"].(map[string]any)
	return enterpriseMaclawAppPackageEntry{
		Entry:       entry,
		App:         app,
		Governance:  governance,
		ID:          id,
		Name:        name,
		Description: stringFromMap(app, "description"),
		Kind:        firstNonEmpty(stringFromMap(app, "kind"), stringFromMap(entry, "entryKind"), "tool_app"),
	}, nil
}

func enterpriseMaclawAppCapabilityMetadata(pkg map[string]any, entry enterpriseMaclawAppPackageEntry, checksum string, principal *marketplaceViewerPrincipal, sourceSubmissionID string) map[string]any {
	binding := enterpriseMaclawAppBindingForEntry(entry)
	metadata := map[string]any{
		"is_maclaw_app":                true,
		"product_kind":                 "maclaw_app_skill",
		"maclaw_app_id":                entry.ID,
		"maclaw_app_name":              entry.Name,
		"maclaw_app_description":       entry.Description,
		"maclaw_app_kind":              entry.Kind,
		"maclaw_app_definition_sha256": checksum,
		"package_schema":               firstNonEmpty(stringFromMap(pkg, "schema"), "maclaw.app.pack.v1"),
		"package_sha256":               checksum,
		"source_submission_id":         sourceSubmissionID,
		"publisher_email":              principal.Email,
		"uploaded_by":                  principal.UserID,
		"review_state":                 "pending_review",
		"x_maclaw_apps_preview":        []map[string]any{{"id": entry.ID, "name": entry.Name, "kind": entry.Kind, "description": entry.Description}},
		"submitted_package_app_count":  len(anySliceFromMap(pkg, "apps")),
	}
	if workspaceLayout := enterpriseMaclawAppWorkspaceLayoutForEntry(entry); workspaceLayout != nil {
		metadata["workspace_layout"] = workspaceLayout
		if primary := firstNonEmpty(stringFromAny(workspaceLayout["primaryRegion"]), stringFromAny(workspaceLayout["primary_region"])); primary != "" {
			metadata["workspace_layout_primary_region"] = primary
		}
		if output := firstNonEmpty(stringFromAny(workspaceLayout["outputRegion"]), stringFromAny(workspaceLayout["output_region"])); output != "" {
			metadata["workspace_layout_output_region"] = output
		}
		if regions := anySliceFromMap(workspaceLayout, "regions"); len(regions) > 0 {
			metadata["workspace_layout_region_count"] = len(regions)
			ids := make([]string, 0, len(regions))
			for _, raw := range regions {
				if region, ok := raw.(map[string]any); ok {
					if id := stringFromMap(region, "id"); id != "" {
						ids = append(ids, id)
					}
				}
			}
			if len(ids) > 0 {
				metadata["workspace_layout_region_ids"] = ids
			}
		}
	}
	if appSkill := anyMapFromMap(binding, "appSkill", "app_skill"); appSkill != nil {
		metadata["app_skill"] = appSkill
		if id := stringFromMap(appSkill, "id"); id != "" {
			metadata["app_skill_id"] = id
		}
		if version := stringFromMap(appSkill, "version"); version != "" {
			metadata["app_skill_version"] = version
		}
		if source := stringFromMap(appSkill, "source"); source != "" {
			metadata["app_skill_source"] = source
		}
	}
	if dependencies := enterpriseMaclawAppSkillDependenciesForEntry(entry); len(dependencies) > 0 {
		metadata["dependencies"] = dependencies
		metadata["skill_dependency_count"] = len(dependencies)
		requiredCount := 0
		workflowIDs := make([]string, 0, len(dependencies))
		for _, dep := range dependencies {
			if required, ok := dep["required"].(bool); !ok || required {
				requiredCount++
			}
			if strings.EqualFold(stringFromAny(dep["kind"]), "workflow_skill") {
				if id := stringFromAny(dep["id"]); id != "" {
					workflowIDs = append(workflowIDs, id)
				}
			}
		}
		metadata["required_skill_dependency_count"] = requiredCount
		if len(workflowIDs) > 0 {
			metadata["workflow_skill_ids"] = compactStringList(workflowIDs)
		}
	}
	if entry.Governance != nil {
		if resultContract := anyMapFromMap(entry.Governance, "resultContract", "result_contract"); resultContract != nil {
			metadata["result_contract"] = resultContract
		}
		if workflowContract := anyMapFromMap(entry.Governance, "workflowContract", "workflow_contract"); workflowContract != nil {
			metadata["workflow_contract"] = workflowContract
		}
		if dependencyVerification := anyMapFromMap(entry.Governance, "dependencyVerification", "dependency_verification"); dependencyVerification != nil {
			metadata["dependency_verification"] = dependencyVerification
			applyEnterpriseMaclawAppDependencyVerificationMetadata(metadata, dependencyVerification)
		}
		if testEvidence := anyMapFromMap(entry.Governance, "testEvidence", "test_evidence"); testEvidence != nil {
			metadata["test_evidence"] = testEvidence
			metadata["maclaw_app_test_evidence"] = testEvidence
			applyEnterpriseMaclawAppTestEvidenceMetadata(metadata, testEvidence)
		}
	}
	if _, ok := metadata["result_contract"]; !ok {
		if resultContract := anyMapFromMap(binding, "resultContract", "result_contract"); resultContract != nil {
			metadata["result_contract"] = resultContract
		}
	}
	if _, ok := metadata["workflow_contract"]; !ok {
		if workflowContract := anyMapFromMap(binding, "workflowContract", "workflow_contract"); workflowContract != nil {
			metadata["workflow_contract"] = workflowContract
		}
	}
	if workflowMapping := enterpriseMaclawAppWorkflowMappingForEntry(entry); workflowMapping != nil {
		metadata["workflow_mapping"] = workflowMapping
		for _, pair := range []struct {
			key  string
			meta string
		}{
			{"submitNode", "workflow_submit_node"},
			{"submit_node", "workflow_submit_node"},
			{"approvalNode", "workflow_approval_node"},
			{"approval_node", "workflow_approval_node"},
			{"resultNode", "workflow_result_node"},
			{"result_node", "workflow_result_node"},
			{"attentionNode", "workflow_attention_node"},
			{"attention_node", "workflow_attention_node"},
		} {
			if _, exists := metadata[pair.meta]; exists {
				continue
			}
			if value := stringFromMap(workflowMapping, pair.key); value != "" {
				metadata[pair.meta] = value
			}
		}
	}
	if reviewEvidence := enterpriseMaclawAppReviewEvidenceForEntry(entry); reviewEvidence != nil {
		metadata["review_evidence"] = map[string]any{entry.ID: reviewEvidence}
		metadata["maclaw_app_review_evidence"] = map[string]any{entry.ID: reviewEvidence}
	}
	return compactMetadata(metadata)
}

func enterpriseMaclawAppReviewEvidenceForEntry(entry enterpriseMaclawAppPackageEntry) map[string]any {
	if entry.Governance == nil {
		return nil
	}
	testEvidence := anyMapFromMap(entry.Governance, "testEvidence", "test_evidence")
	if testEvidence == nil {
		return nil
	}
	record := map[string]any{}
	if runID := enterpriseMaclawAppFirstString(testEvidence, "runId", "run_id"); runID != "" {
		record["run_id"] = runID
	}
	if protocol := enterpriseMaclawAppFirstString(testEvidence, "testProtocolFingerprint", "test_protocol_fingerprint", "testProtocolHash", "test_protocol_hash"); protocol != "" {
		record["test_protocol_fingerprint"] = protocol
		record["has_test_protocol"] = true
	}
	if resultContract := anyMapFromMap(entry.Governance, "resultContract", "result_contract"); resultContract != nil {
		if primary := enterpriseMaclawAppFirstString(resultContract, "primary"); primary != "" {
			record["result_contract_primary"] = primary
			record["has_result_contract"] = true
		}
		if types := enterpriseMaclawAppStringList(firstEnterpriseMaclawAppPresent(resultContract, "types")); len(types) > 0 {
			record["result_contract_type_count"] = len(types)
		}
	}
	if coverage := anyMapFromMap(testEvidence, "resultCoverage", "result_coverage"); coverage != nil {
		if value, ok := enterpriseMaclawAppFirstBool(coverage, "ok"); ok {
			record["result_coverage_ok"] = value
		}
		if primary := enterpriseMaclawAppFirstString(coverage, "primary"); primary != "" {
			record["result_coverage_primary"] = primary
		}
		if covered := enterpriseMaclawAppStringList(firstEnterpriseMaclawAppPresent(coverage, "coveredTypes", "covered_types")); len(covered) > 0 {
			record["result_coverage_covered_count"] = len(covered)
		}
		if missing := enterpriseMaclawAppStringList(firstEnterpriseMaclawAppPresent(coverage, "missingTypes", "missing_types")); len(missing) > 0 {
			record["result_coverage_missing_count"] = len(missing)
		} else {
			record["result_coverage_missing_count"] = 0
		}
	}
	if value, ok := enterpriseMaclawAppFirstNumber(testEvidence, "outputCount", "output_count"); ok {
		record["output_count"] = value
	} else if outputs := anySliceFromMap(testEvidence, "outputs"); len(outputs) > 0 {
		record["output_count"] = len(outputs)
	}
	if value, ok := enterpriseMaclawAppFirstNumber(testEvidence, "artifactCount", "artifact_count"); ok {
		record["artifact_count"] = value
	} else if artifacts := anySliceFromMap(testEvidence, "artifacts"); len(artifacts) > 0 {
		record["artifact_count"] = len(artifacts)
	}
	if approval := anyMapFromMap(testEvidence, "approvalInstance", "approval_instance", "approval"); approval != nil {
		if status := enterpriseMaclawAppFirstString(approval, "status", "approvalStatus", "approval_status", "resultStatus", "result_status"); status != "" {
			record["approval_status"] = status
		}
		if node := enterpriseMaclawAppFirstString(approval, "currentNode", "current_node"); node != "" {
			record["current_node"] = node
		}
	}
	if len(record) == 0 {
		return nil
	}
	return compactMetadata(record)
}

func applyEnterpriseMaclawAppDependencyVerificationMetadata(metadata, verification map[string]any) {
	if metadata == nil || verification == nil {
		return
	}
	for _, pair := range []struct {
		keys []string
		meta string
	}{
		{[]string{"schema"}, "dependency_verification_schema"},
		{[]string{"verifiedAt", "verified_at"}, "dependency_verification_verified_at"},
		{[]string{"runId", "run_id"}, "dependency_verification_run_id"},
	} {
		if value := enterpriseMaclawAppFirstString(verification, pair.keys...); value != "" {
			metadata[pair.meta] = value
		}
	}
	for _, pair := range []struct {
		keys []string
		meta string
	}{
		{[]string{"dependencyCount", "dependency_count"}, "dependency_verification_dependency_count"},
		{[]string{"requiredCount", "required_count"}, "dependency_verification_required_count"},
		{[]string{"installedCount", "installed_count"}, "dependency_verification_installed_count"},
		{[]string{"missingCount", "missing_count"}, "dependency_verification_missing_count"},
		{[]string{"blockedCount", "blocked_count"}, "dependency_verification_blocked_count"},
	} {
		if value, ok := enterpriseMaclawAppFirstNumber(verification, pair.keys...); ok {
			metadata[pair.meta] = value
		}
	}
	if value, ok := enterpriseMaclawAppFirstBool(verification, "ok", "verified", "dependencyCheckPassed", "dependency_check_passed"); ok {
		metadata["dependency_verification_ok"] = value
	}
	if value, ok := enterpriseMaclawAppFirstBool(verification, "blocked", "hasBlockedDependency", "has_blocked_dependency"); ok {
		metadata["dependency_verification_blocked"] = value
	}
	skills := anySliceFromMap(verification, "skills")
	if len(skills) == 0 {
		skills = anySliceFromMap(verification, "dependencies")
	}
	if len(skills) > 0 {
		metadata["dependency_verification_skills"] = skills
		metadata["dependency_verification_skill_count"] = len(skills)
	}
	if installPlan := anyMapFromMap(verification, "installPlan", "install_plan"); installPlan != nil {
		metadata["dependency_verification_install_plan"] = installPlan
	}
}
func applyEnterpriseMaclawAppTestEvidenceMetadata(metadata, testEvidence map[string]any) {
	if metadata == nil || testEvidence == nil {
		return
	}
	for _, pair := range []struct {
		keys []string
		meta string
	}{
		{[]string{"runId", "run_id"}, "test_evidence_run_id"},
		{[]string{"verifiedAt", "verified_at"}, "test_evidence_verified_at"},
		{[]string{"definitionFingerprint", "definition_fingerprint", "definitionHash", "definition_hash"}, "test_evidence_definition_fingerprint"},
		{[]string{"testProtocolFingerprint", "test_protocol_fingerprint", "testProtocolHash", "test_protocol_hash"}, "test_evidence_test_protocol_fingerprint"},
		{[]string{"artifactName", "artifact_name"}, "test_evidence_artifact_name"},
		{[]string{"primaryResult", "primary_result"}, "test_evidence_primary_result"},
	} {
		if value := enterpriseMaclawAppFirstString(testEvidence, pair.keys...); value != "" {
			metadata[pair.meta] = value
		}
	}
	if value, ok := enterpriseMaclawAppFirstBool(testEvidence, "artifactPresent", "artifact_present"); ok {
		metadata["test_evidence_artifact_present"] = value
	}
	if value, ok := enterpriseMaclawAppFirstNumber(testEvidence, "artifactCount", "artifact_count"); ok {
		metadata["test_evidence_artifact_count"] = value
	} else if artifacts := anySliceFromMap(testEvidence, "artifacts"); len(artifacts) > 0 {
		metadata["test_evidence_artifact_count"] = len(artifacts)
	}
	if value, ok := enterpriseMaclawAppFirstNumber(testEvidence, "outputCount", "output_count"); ok {
		metadata["test_evidence_output_count"] = value
	} else {
		outputs := anySliceFromMap(testEvidence, "outputs")
		if len(outputs) == 0 {
			outputs = anySliceFromMap(testEvidence, "output_blocks")
		}
		if len(outputs) > 0 {
			metadata["test_evidence_output_count"] = len(outputs)
		}
	}
	if payload := anyMapFromMap(testEvidence, "resultPayload", "result_payload"); payload != nil {
		metadata["test_evidence_result_payload"] = payload
	}
	if outputs := anySliceFromMap(testEvidence, "outputs"); len(outputs) > 0 {
		metadata["test_evidence_outputs"] = outputs
	} else if outputs := anySliceFromMap(testEvidence, "output_blocks"); len(outputs) > 0 {
		metadata["test_evidence_outputs"] = outputs
	}
	if artifacts := anySliceFromMap(testEvidence, "artifacts"); len(artifacts) > 0 {
		metadata["test_evidence_artifacts"] = artifacts
	}
	if coverage := anyMapFromMap(testEvidence, "resultCoverage", "result_coverage"); coverage != nil {
		metadata["test_evidence_result_coverage"] = coverage
		if value, ok := enterpriseMaclawAppFirstBool(coverage, "ok"); ok {
			metadata["test_evidence_result_coverage_ok"] = value
		}
		if primary := enterpriseMaclawAppFirstString(coverage, "primary"); primary != "" {
			metadata["test_evidence_result_coverage_primary"] = primary
		}
		if covered := enterpriseMaclawAppStringList(firstEnterpriseMaclawAppPresent(coverage, "coveredTypes", "covered_types")); len(covered) > 0 {
			metadata["test_evidence_covered_types"] = covered
		}
		if missing := enterpriseMaclawAppStringList(firstEnterpriseMaclawAppPresent(coverage, "missingTypes", "missing_types")); len(missing) > 0 {
			metadata["test_evidence_missing_types"] = missing
		}
	}
	if approval := anyMapFromMap(testEvidence, "approvalInstance", "approval_instance", "approval"); approval != nil {
		metadata["test_evidence_approval_instance"] = approval
		if instanceID := firstNonEmpty(
			enterpriseMaclawAppFirstString(approval, "instanceId", "instance_id", "approvalInstanceId", "approval_instance_id", "workflowInstanceId", "workflow_instance_id"),
			enterpriseMaclawAppFirstString(approval, "approvalID", "approvalId", "approval_id"),
		); instanceID != "" {
			metadata["test_evidence_approval_instance_id"] = instanceID
		}
		if approvalID := enterpriseMaclawAppFirstString(approval, "approvalID", "approvalId", "approval_id", "recordApprovalID", "record_approval_id"); approvalID != "" {
			metadata["test_evidence_approval_id"] = approvalID
		}
		if recordID := enterpriseMaclawAppFirstString(approval, "recordID", "record_id"); recordID != "" {
			metadata["test_evidence_record_id"] = recordID
		}
		for _, pair := range []struct {
			keys []string
			meta string
		}{
			{[]string{"currentNode", "current_node"}, "test_evidence_approval_current_node"},
			{[]string{"workflowSkillId", "workflow_skill_id"}, "test_evidence_workflow_skill_id"},
			{[]string{"workflowVersion", "workflow_version"}, "test_evidence_workflow_version"},
			{[]string{"businessStatus", "business_status"}, "test_evidence_business_status"},
			{[]string{"resultStatus", "result_status"}, "test_evidence_result_status"},
			{[]string{"datasetID", "datasetId", "dataset_id"}, "test_evidence_dataset_id"},
			{[]string{"blueprintID", "blueprintId", "blueprint_id"}, "test_evidence_blueprint_id"},
			{[]string{"objectRole", "object_role", "approvalObjectRole", "approval_object_role"}, "test_evidence_object_role"},
			{[]string{"approvalEvent", "approval_event"}, "test_evidence_approval_event"},
			{[]string{"approvalWorkflowID", "approvalWorkflowId", "approval_workflow_id"}, "test_evidence_approval_workflow_id"},
			{[]string{"detailURL", "detailUrl", "detail_url"}, "test_evidence_detail_url"},
		} {
			if value := enterpriseMaclawAppFirstString(approval, pair.keys...); value != "" {
				metadata[pair.meta] = value
			}
		}
		if status := enterpriseMaclawAppFirstString(approval, "status", "approvalStatus", "approval_status", "resultStatus", "result_status"); status != "" {
			metadata["test_evidence_approval_status"] = status
		}
		if verified, ok := enterpriseMaclawAppFirstBool(approval, "approvalInstanceViewVerified", "approval_instance_view_verified", "approvalViewVerified", "approval_view_verified", "viewVerified", "view_verified"); ok {
			metadata["test_evidence_approval_view_verified"] = verified
		}
	}
}

func enterpriseMaclawAppWorkspaceLayoutForEntry(entry enterpriseMaclawAppPackageEntry) map[string]any {
	if entry.Governance != nil {
		if workspaceLayout := anyMapFromMap(entry.Governance, "workspaceLayout", "workspace_layout"); workspaceLayout != nil {
			return workspaceLayout
		}
	}
	ui := anyMapFromMap(entry.App, "ui")
	if ui == nil {
		ui = anyMapFromMap(enterpriseMaclawAppBindingForEntry(entry), "ui")
	}
	if ui == nil {
		return nil
	}
	entryName := stringFromMap(ui, "entry")
	layouts := anyMapFromMap(ui, "layouts")
	layout := anyMapFromMap(layouts, entryName)
	if layout == nil {
		return nil
	}
	out := map[string]any{
		"schema": stringFromMap(ui, "schema"),
		"entry":  entryName,
	}
	if generated, ok := ui["generated"].(bool); ok {
		out["generated"] = generated
	}
	for _, key := range []string{"template", "density", "primaryRegion", "primary_region", "outputRegion", "output_region", "navigation", "list", "regions", "fingerprint"} {
		if value, ok := layout[key]; ok {
			out[key] = value
		}
	}
	return compactMetadata(out)
}

func enterpriseMaclawAppWorkspaceLayoutReviewIssue(entry enterpriseMaclawAppPackageEntry, governancePath string) *maclawAppReviewIssue {
	workspaceLayout := enterpriseMaclawAppWorkspaceLayoutForEntry(entry)
	if workspaceLayout == nil {
		return nil
	}
	entryName := strings.TrimSpace(enterpriseMaclawAppFirstString(workspaceLayout, "entry"))
	if entryName == "" {
		entryName = enterpriseMaclawAppWorkspaceLayoutEntryName(entry)
	}
	if entryName == "" {
		return nil
	}
	if issue := enterpriseMaclawAppWorkspaceLayoutFingerprintIssue(workspaceLayout, entryName, governancePath+".workspaceLayout"); issue != nil {
		return issue
	}
	governanceFingerprint := strings.TrimSpace(enterpriseMaclawAppFirstString(workspaceLayout, "fingerprint"))
	appPath := strings.TrimSuffix(governancePath, ".governance")
	for _, source := range enterpriseMaclawAppWorkspaceUILayoutSources(entry, entryName, appPath) {
		if source.layout == nil {
			continue
		}
		if issue := enterpriseMaclawAppWorkspaceLayoutFingerprintIssue(source.layout, entryName, source.path); issue != nil {
			return issue
		}
		layoutFingerprint := strings.TrimSpace(enterpriseMaclawAppFirstString(source.layout, "fingerprint"))
		if governanceFingerprint != "" && layoutFingerprint != "" && governanceFingerprint != layoutFingerprint {
			return &maclawAppReviewIssue{
				Path:       governancePath + ".workspaceLayout.fingerprint",
				Severity:   "error",
				Message:    "workspace layout fingerprint does not match the saved manifest UI layout",
				Suggestion: "save the App Studio layout again so app.ui, binding.ui, and governance.workspaceLayout share the same fingerprint",
			}
		}
	}
	return nil
}

func enterpriseMaclawAppWorkspaceLayoutFingerprintIssue(layout map[string]any, entryName, path string) *maclawAppReviewIssue {
	declared := strings.TrimSpace(enterpriseMaclawAppFirstString(layout, "fingerprint"))
	if declared == "" {
		return nil
	}
	computed := enterpriseMaclawAppWorkspaceLayoutFingerprint(entryName, layout)
	if computed == "" || computed == declared {
		return nil
	}
	return &maclawAppReviewIssue{
		Path:       path + ".fingerprint",
		Severity:   "error",
		Message:    "workspace layout fingerprint does not match the saved layout regions",
		Suggestion: "save the App Studio layout again after moving, hiding, or reordering workspace regions",
	}
}

type enterpriseMaclawAppWorkspaceUILayoutSource struct {
	path   string
	layout map[string]any
}

func enterpriseMaclawAppWorkspaceUILayoutSources(entry enterpriseMaclawAppPackageEntry, entryName, appPath string) []enterpriseMaclawAppWorkspaceUILayoutSource {
	sources := []enterpriseMaclawAppWorkspaceUILayoutSource{}
	if layout := enterpriseMaclawAppUILayoutForEntry(anyMapFromMap(entry.App, "ui"), entryName); layout != nil {
		sources = append(sources, enterpriseMaclawAppWorkspaceUILayoutSource{path: appPath + ".ui.layouts." + entryName, layout: layout})
	}
	if binding := enterpriseMaclawAppBindingForEntry(entry); binding != nil {
		if layout := enterpriseMaclawAppUILayoutForEntry(anyMapFromMap(binding, "ui"), entryName); layout != nil {
			sources = append(sources, enterpriseMaclawAppWorkspaceUILayoutSource{path: appPath + ".binding.ui.layouts." + entryName, layout: layout})
		}
	}
	return sources
}

func enterpriseMaclawAppWorkspaceLayoutEntryName(entry enterpriseMaclawAppPackageEntry) string {
	if entryName := enterpriseMaclawAppFirstString(anyMapFromMap(entry.App, "ui"), "entry"); entryName != "" {
		return entryName
	}
	return enterpriseMaclawAppFirstString(anyMapFromMap(enterpriseMaclawAppBindingForEntry(entry), "ui"), "entry")
}

func enterpriseMaclawAppUILayoutForEntry(ui map[string]any, entryName string) map[string]any {
	if ui == nil || entryName == "" {
		return nil
	}
	return anyMapFromMap(anyMapFromMap(ui, "layouts"), entryName)
}

func enterpriseMaclawAppWorkspaceLayoutFingerprint(entryName string, layout map[string]any) string {
	return maclawappcontract.WorkspaceLayoutFingerprint(entryName, layout)
}

func enterpriseMaclawAppCanonicalWorkspaceLayoutRegions(rawRegions []any) []map[string]any {
	type indexedRegion struct {
		index  int
		order  int
		region map[string]any
	}
	regions := make([]indexedRegion, 0, len(rawRegions))
	for i, raw := range rawRegions {
		region, _ := raw.(map[string]any)
		if region == nil {
			continue
		}
		order := i + 1
		if value, ok := enterpriseMaclawAppFirstNumber(region, "order"); ok {
			order = enterpriseMaclawAppIntFromNumber(value, order)
		}
		regions = append(regions, indexedRegion{index: i, order: order, region: region})
	}
	sort.SliceStable(regions, func(i, j int) bool {
		if regions[i].order == regions[j].order {
			return regions[i].index < regions[j].index
		}
		return regions[i].order < regions[j].order
	})
	out := make([]map[string]any, 0, len(regions))
	for i, item := range regions {
		visible := true
		if value, ok := enterpriseMaclawAppFirstBool(item.region, "visible"); ok {
			visible = value
		}
		order := item.order
		if order <= 0 {
			order = i + 1
		}
		out = append(out, map[string]any{
			"id":        enterpriseMaclawAppFirstString(item.region, "id"),
			"role":      enterpriseMaclawAppFirstString(item.region, "role"),
			"placement": enterpriseMaclawAppFirstString(item.region, "placement"),
			"visible":   visible,
			"order":     order,
		})
	}
	return out
}

func enterpriseMaclawAppIntFromNumber(value any, fallback int) int {
	switch typed := value.(type) {
	case int:
		if typed > 0 {
			return typed
		}
	case int64:
		if typed > 0 {
			return int(typed)
		}
	case float64:
		if typed > 0 {
			return int(typed)
		}
	case json.Number:
		if parsed, err := typed.Int64(); err == nil && parsed > 0 {
			return int(parsed)
		}
		if parsed, err := typed.Float64(); err == nil && parsed > 0 {
			return int(parsed)
		}
	}
	return fallback
}

func enterpriseMaclawAppFNV1aTextHash(value string) string {
	var hash uint32 = 2166136261
	for _, char := range value {
		hash ^= uint32(char)
		hash *= 16777619
	}
	return fmt.Sprintf("%08x", hash)
}

func enterpriseMaclawAppBindingForEntry(entry enterpriseMaclawAppPackageEntry) map[string]any {
	return anyMapFromMap(entry.App, "binding")
}

func enterpriseMaclawAppSkillDependenciesForEntry(entry enterpriseMaclawAppPackageEntry) []map[string]any {
	binding := enterpriseMaclawAppBindingForEntry(entry)
	candidates := []map[string]any{
		anyMapFromMap(binding, "dependencies"),
		anyMapFromMap(entry.Governance, "dependencies"),
	}
	out := []map[string]any{}
	seen := map[string]bool{}
	for _, candidate := range candidates {
		for _, raw := range anySliceFromMap(candidate, "skills") {
			dep, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			id := stringFromAny(dep["id"])
			if id == "" || seen[strings.ToLower(id)] {
				continue
			}
			seen[strings.ToLower(id)] = true
			out = append(out, compactMetadata(map[string]any{
				"id":           id,
				"version":      stringFromAny(dep["version"]),
				"kind":         stringFromAny(dep["kind"]),
				"required":     dep["required"],
				"source":       stringFromAny(dep["source"]),
				"install_ref":  firstNonEmpty(stringFromAny(dep["install_ref"]), stringFromAny(dep["installRef"])),
				"capabilities": dep["capabilities"],
			}))
		}
	}
	return out
}

func enterpriseMaclawAppResolvedDependenciesForEntries(entries []enterpriseMaclawAppPackageEntry) []map[string]any {
	out := []map[string]any{}
	byKey := map[string]int{}
	for _, entry := range entries {
		for _, dep := range enterpriseMaclawAppSkillDependenciesForEntry(entry) {
			id := stringFromAny(dep["id"])
			if id == "" {
				continue
			}
			kind := stringFromAny(dep["kind"])
			key := strings.ToLower(kind + ":" + id)
			if index, ok := byKey[key]; ok {
				appIDs, _ := out[index]["app_ids"].([]string)
				if !enterpriseMaclawAppStringListContains(appIDs, entry.ID) {
					out[index]["app_ids"] = append(appIDs, entry.ID)
				}
				continue
			}
			next := compactMetadata(map[string]any{
				"id":           id,
				"version":      stringFromAny(dep["version"]),
				"kind":         kind,
				"required":     dep["required"],
				"source":       stringFromAny(dep["source"]),
				"install_ref":  firstNonEmpty(stringFromAny(dep["install_ref"]), stringFromAny(dep["installRef"])),
				"capabilities": dep["capabilities"],
				"app_ids":      []string{entry.ID},
			})
			byKey[key] = len(out)
			out = append(out, next)
		}
	}
	return out
}

func enterpriseMaclawAppDownloadPackage(item capability.CapabilitySummary, version capability.VersionSummary, entry map[string]any, parsedEntry enterpriseMaclawAppPackageEntry, metadata map[string]any) map[string]any {
	return map[string]any{
		"schema":            "maclaw.app.pack.v1",
		"privateMarker":     "x_maclaw_apps",
		"source":            "enterprise_hub",
		"package_signature": metadata["package_signature"],
		"capability": map[string]any{
			"id":                  item.ID,
			"capability_id":       item.CapabilityID,
			"display_name":        item.DisplayName,
			"status":              item.Status,
			"current_version_key": item.CurrentVersionKey,
		},
		"package_sha256":             firstNonEmpty(version.PackageChecksum, stringFromAny(metadata["package_sha256"])),
		"review_evidence":            metadata["review_evidence"],
		"maclaw_app_review_evidence": metadata["maclaw_app_review_evidence"],
		"resolved_dependencies":      enterpriseMaclawAppResolvedDependenciesForEntries([]enterpriseMaclawAppPackageEntry{parsedEntry}),
		"apps":                       []any{entry},
	}
}

func enterpriseMaclawAppStringListContains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func enterpriseMaclawAppWorkflowMappingForEntry(entry enterpriseMaclawAppPackageEntry) map[string]any {
	if entry.Governance != nil {
		if workflow := anyMapFromMap(entry.Governance, "workflowMapping", "workflow_mapping"); workflow != nil {
			return workflow
		}
	}
	return anyMapFromMap(enterpriseMaclawAppBindingForEntry(entry), "workflow")
}

func CapabilityMaclawAppPackageHandler(svc *capability.Service, identity viewerAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		capabilityID := strings.TrimSpace(r.PathValue("id"))
		if capabilityID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_CAPABILITY_ID", "capability id is required")
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		item, err := svc.Get(ctx, capabilityID)
		if errors.Is(err, capability.ErrNotFound) {
			writeError(w, http.StatusNotFound, "CAPABILITY_NOT_FOUND", "capability not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_GET_FAILED", err.Error())
			return
		}
		metadata := mapFromRawJSON(json.RawMessage(item.MetadataJSON))
		if !isEnterpriseMaclawAppCapability(*item, metadata) {
			writeError(w, http.StatusBadRequest, "NOT_MACLAW_APP_CAPABILITY", "capability is not a MaClaw App")
			return
		}
		if !isPublishedMaclawAppStatus(item.Status) {
			writeError(w, http.StatusForbidden, "MACLAW_APP_NOT_INSTALLABLE", "MaClaw App capability is not approved for install")
			return
		}
		versions, err := svc.ListVersions(ctx, item.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_VERSIONS_FAILED", err.Error())
			return
		}
		version := currentCapabilityVersion(versions, item.CurrentVersionKey)
		if version == nil || strings.TrimSpace(version.ManifestJSON) == "" {
			writeError(w, http.StatusNotFound, "MACLAW_APP_PACKAGE_NOT_FOUND", "MaClaw App package manifest not found")
			return
		}
		entry := mapFromRawJSON(json.RawMessage(version.ManifestJSON))
		if stringFromMap(entry, "schema") != "maclaw.app.v1" {
			writeError(w, http.StatusInternalServerError, "INVALID_MACLAW_APP_PACKAGE", "stored MaClaw App manifest is invalid")
			return
		}
		applyMaclawAppReviewMetadataToEntry(entry, *item, *version, metadata)
		parsedEntry, err := parseEnterpriseMaclawAppEntry(entry, "stored maclaw app")
		if err != nil {
			writeError(w, http.StatusInternalServerError, "INVALID_MACLAW_APP_PACKAGE", err.Error())
			return
		}
		pkg := enterpriseMaclawAppDownloadPackage(*item, *version, entry, parsedEntry, metadata)
		writeJSON(w, http.StatusOK, pkg)
	}
}

func currentCapabilityVersion(versions []capability.VersionSummary, currentVersionKey string) *capability.VersionSummary {
	currentVersionKey = strings.TrimSpace(currentVersionKey)
	for i := range versions {
		if currentVersionKey != "" && strings.TrimSpace(versions[i].VersionKey) == currentVersionKey {
			return &versions[i]
		}
	}
	if len(versions) == 0 {
		return nil
	}
	return &versions[0]
}

// isPublishedMaclawAppStatus is true only for released package downloads.
func isPublishedMaclawAppStatus(status string) bool {
	return strings.TrimSpace(strings.ToLower(status)) == "published"
}

// isInstallableMaclawAppStatus is true for enterprise capabilities that can be
// reused via install-intent (published releases and approved MCP/skill imports).
func isInstallableMaclawAppStatus(status string) bool {
	status = strings.TrimSpace(strings.ToLower(status))
	return status == "published" || status == "approved"
}

func applyMaclawAppReviewMetadataToEntry(entry map[string]any, item capability.CapabilitySummary, version capability.VersionSummary, metadata map[string]any) {
	app := anyMapFromMap(entry, "app")
	if app == nil {
		return
	}
	governance := anyMapFromMap(app, "governance")
	if governance == nil {
		governance = map[string]any{}
		app["governance"] = governance
	}
	submission := anyMapFromMap(governance, "submission")
	if submission == nil {
		submission = map[string]any{}
		governance["submission"] = submission
	}
	submission["channel"] = "hub"
	submission["capability_id"] = item.ID
	submission["market_capability_id"] = item.CapabilityID
	submission["submission_id"] = firstNonEmpty(item.CurrentVersionKey, version.VersionKey)
	submission["version_key"] = firstNonEmpty(version.VersionKey, item.CurrentVersionKey)
	submission["status"] = firstNonEmpty(stringFromAny(metadata["review_state"]), item.Status)
	for _, key := range []string{"reviewer", "reviewed_at", "approved_at", "published_at", "published_by", "release_channel", "release_notes", "package_signature", "risk_level", "approved_scopes", "review_issues", "review_reason", "review_evidence", "maclaw_app_review_evidence"} {
		if value, ok := metadata[key]; ok {
			submission[key] = value
		}
	}
	if checksum := firstNonEmpty(version.PackageChecksum, stringFromAny(metadata["package_sha256"])); checksum != "" {
		submission["package_sha256"] = checksum
	}
}
func CapabilitySkillDownloadHandler(svc *capability.Service, identity viewerAuthenticator, dataDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		skillID := strings.TrimSpace(r.PathValue("id"))
		if skillID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_SKILL_ID", "skill id is required")
			return
		}
		packageFiles, err := enterpriseSkillPackageCandidatesForDownload(svc, r.Context(), principal.TenantID, skillID)
		if err != nil {
			writeError(w, http.StatusNotFound, "SKILL_NOT_FOUND", "skill package not found")
			return
		}
		var meta *enterpriseSkillPackageMeta
		var readErr error
		for _, packageFile := range packageFiles {
			path, err := enterpriseSkillPackagePath(dataDir, principal.TenantID, packageFile)
			if err != nil {
				continue
			}
			candidate, err := readEnterpriseSkillPackageMeta(path)
			if err != nil {
				readErr = err
				continue
			}
			if strings.EqualFold(strings.TrimSpace(candidate.SkillID), skillID) {
				meta = candidate
				break
			}
		}
		if meta == nil {
			if readErr != nil {
				writeError(w, http.StatusInternalServerError, "SKILL_PACKAGE_READ_FAILED", readErr.Error())
				return
			}
			writeError(w, http.StatusNotFound, "SKILL_NOT_FOUND", "skill package not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": meta.SkillID, "name": meta.Name, "description": meta.Description, "version": meta.Version, "trust_level": "trusted", "triggers": meta.Triggers, "steps": meta.Steps, "files": meta.Files})
	}
}

func enterpriseSkillPackageCandidatesForDownload(svc *capability.Service, ctx context.Context, tenantID, skillID string) ([]string, error) {
	if svc == nil {
		return nil, os.ErrNotExist
	}
	items, err := svc.List(capability.WithTenant(ctx, tenantID), corelib.CapabilityTypeSkill)
	if err != nil {
		return nil, err
	}
	packageFiles := []string{}
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.CapabilityID), strings.TrimSpace(skillID)) && item.Source == corelib.CapabilitySourceEnterpriseHub && item.Status == "approved" {
			metadata := mapFromRawJSON(json.RawMessage(item.MetadataJSON))
			packageFile := strings.TrimSpace(stringFromMap(metadata, "package_file"))
			if packageFile == "" {
				continue
			}
			packageFiles = append(packageFiles, packageFile)
		}
	}
	if len(packageFiles) == 0 {
		return nil, os.ErrNotExist
	}
	return packageFiles, nil
}

func enterpriseSkillPackagePath(dataDir, tenantID, packageFile string) (string, error) {
	packageFile = strings.TrimSpace(packageFile)
	if packageFile == "" || filepath.Base(packageFile) != packageFile || filepath.Ext(packageFile) != ".zip" {
		return "", os.ErrNotExist
	}
	root := enterpriseSkillPackageRoot(dataDir, tenantID)
	path := filepath.Join(root, packageFile)
	if !strings.HasPrefix(filepath.Clean(path), filepath.Clean(root)+string(os.PathSeparator)) {
		return "", os.ErrNotExist
	}
	if _, err := os.Stat(path); err != nil {
		return "", err
	}
	return path, nil
}

type adminMCPMarketplaceUpsertRequest struct {
	Publisher          string                          `json:"publisher"`
	CapabilityID       string                          `json:"capability_id"`
	DisplayName        string                          `json:"display_name"`
	Description        string                          `json:"description,omitempty"`
	Version            string                          `json:"version,omitempty"`
	VersionKey         string                          `json:"version_key,omitempty"`
	Status             string                          `json:"status,omitempty"`
	MCP                corelib.MCPServerEntry          `json:"mcp"`
	Pricing            json.RawMessage                 `json:"pricing,omitempty"`
	License            json.RawMessage                 `json:"license,omitempty"`
	SecretRequirements []adminMCPSecretRequirementSpec `json:"secret_requirements,omitempty"`
}

type adminMCPSecretRequirementSpec struct {
	Name          string          `json:"name"`
	Label         string          `json:"label,omitempty"`
	Scope         string          `json:"scope,omitempty"`
	StoragePolicy string          `json:"storage_policy,omitempty"`
	Required      *bool           `json:"required,omitempty"`
	HelpURL       string          `json:"help_url,omitempty"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
}

func AdminMCPMarketplaceUpsertHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		var req adminMCPMarketplaceUpsertRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		if strings.TrimSpace(req.CapabilityID) == "" {
			req.CapabilityID = firstNonEmpty(req.MCP.ID, req.MCP.Name)
		}
		if strings.TrimSpace(req.DisplayName) == "" {
			req.DisplayName = firstNonEmpty(req.MCP.Name, req.CapabilityID)
		}
		if strings.TrimSpace(req.CapabilityID) == "" || strings.TrimSpace(req.DisplayName) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_MCP_CAPABILITY", "capability_id or mcp.id/name is required")
			return
		}
		if strings.TrimSpace(req.MCP.EndpointURL) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_MCP_CAPABILITY", "mcp.endpoint_url is required for capability market MCP capabilities")
			return
		}
		if strings.TrimSpace(req.Version) == "" {
			req.Version = "1.0.0"
		}
		metadata := map[string]any{
			"server_id":    firstNonEmpty(req.MCP.ID, req.CapabilityID),
			"name":         firstNonEmpty(req.MCP.Name, req.DisplayName),
			"endpoint_url": strings.TrimSpace(req.MCP.EndpointURL),
			"auth_type":    firstNonEmpty(req.MCP.AuthType, "none"),
		}
		if len(req.MCP.Headers) > 0 {
			metadata["headers"] = req.MCP.Headers
		}
		manifest := map[string]any{
			"name":        req.DisplayName,
			"description": req.Description,
			"type":        corelib.CapabilityTypeMCP,
		}
		item, err := svc.UpsertCapability(ctx, capability.UpsertCapabilityInput{
			CapabilityType:    corelib.CapabilityTypeMCP,
			Publisher:         req.Publisher,
			CapabilityID:      req.CapabilityID,
			DisplayName:       req.DisplayName,
			Description:       req.Description,
			Source:            corelib.CapabilitySourceEnterpriseHub,
			ManagedBy:         "admin",
			Status:            firstNonEmpty(req.Status, "approved"),
			MetadataJSON:      jsonObjectString(metadata),
			Version:           req.Version,
			VersionKey:        req.VersionKey,
			ManifestJSON:      jsonObjectString(manifest),
			TypeConfigJSON:    jsonObjectString(req.MCP),
			PricingJSON:       rawJSONOrDefault(req.Pricing),
			LicenseJSON:       rawJSONOrDefault(req.License),
			SetCurrentVersion: true,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_CAPABILITY_SAVE_FAILED", err.Error())
			return
		}
		for _, spec := range req.SecretRequirements {
			if strings.TrimSpace(spec.Name) == "" {
				continue
			}
			required := true
			if spec.Required != nil {
				required = *spec.Required
			}
			if _, err := svc.UpsertMCPSecretRequirement(ctx, capability.MCPSecretRequirementInput{CapabilityRef: item.ID, VersionKey: item.CurrentVersionKey, Name: spec.Name, Label: spec.Label, Scope: spec.Scope, StoragePolicy: spec.StoragePolicy, Required: required, HelpURL: spec.HelpURL, MetadataJSON: rawJSONOrDefault(spec.Metadata)}); err != nil {
				writeError(w, http.StatusInternalServerError, "MCP_SECRET_REQUIREMENT_SAVE_FAILED", err.Error())
				return
			}
		}
		writeJSON(w, http.StatusOK, item)
	}
}

func CapabilityInstallIntentHandler(svc *capability.Service, settings store.SystemSettingsRepository, deps ...any) http.HandlerFunc {
	var identity viewerAuthenticator
	var centerStatuses []capabilityMarketCenterStatusProvider
	for _, dep := range deps {
		switch v := dep.(type) {
		case nil:
		case viewerAuthenticator:
			identity = v
		case capabilityMarketCenterStatusProvider:
			centerStatuses = append(centerStatuses, v)
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := marketplaceRequestContext(r, identity)
		settings = scopedSystemSettingsForTenant(capabilityTenantIDFromRequest(r, identity), settings)
		var req capabilityInstallIntentRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		if req.CapabilityID == "" {
			req.CapabilityID = r.PathValue("id")
		}
		normalizeCapabilityInstallIntentRequest(&req)
		policy := corelib.DefaultCapabilityMarketPolicy()
		if settings != nil {
			if loaded, err := loadCapabilityMarketPolicy(r, settings); err == nil {
				policy = loaded
			}
		}
		var enterpriseItem *capability.CapabilitySummary
		if item, err := findEnterpriseCapabilityForInstallIntent(ctx, svc, req); err == nil {
			enterpriseItem = item
		}
		existsInEnterprise := enterpriseItem != nil && enterpriseItem.ID != ""
		decision := corelib.DecideCapabilityInstall(corelib.CapabilityInstallDecisionInput{
			Policy:             policy,
			ExistsInEnterprise: existsInEnterprise,
			Source:             req.Source,
			Pricing:            req.Pricing,
			ExternalInstallOK:  true,
			ExternalPurchaseOK: true,
		})
		resp := map[string]any{"action": decision.Action, "reason": decision.Reason}
		switch decision.Action {
		case corelib.CapabilityInstallFromEnterpriseHub:
			if enterpriseItem != nil {
				resp["capability"] = enterpriseItem
			}
			writeJSON(w, http.StatusOK, resp)
			return
		case corelib.CapabilityInstallCreateImportRequest, corelib.CapabilityInstallCreatePurchaseRequest:
			kind := "import"
			if decision.Action == corelib.CapabilityInstallCreatePurchaseRequest {
				kind = "purchase"
			}
			if existing := findOpenAcquisitionRequest(ctx, svc, req, kind); existing != nil {
				resp["request_id"] = existing.ID
				writeJSON(w, http.StatusAccepted, resp)
				return
			}
			requestID, err := svc.CreateAcquisitionRequest(ctx, capability.AcquisitionRequestInput{
				CapabilityType:      req.CapabilityType,
				Source:              req.Source,
				SourceCapabilityKey: req.CapabilityID,
				SourceVersionKey:    req.Version,
				RequestKind:         kind,
				Reason:              req.UserReason,
				PriceJSON:           rawJSONOrDefault(req.Price),
				LicenseJSON:         rawJSONOrDefault(req.License),
			})
			if err != nil {
				writeError(w, http.StatusInternalServerError, "ACQUISITION_REQUEST_FAILED", err.Error())
				return
			}
			resp["request_id"] = requestID
			if decision.Action == corelib.CapabilityInstallCreateImportRequest && req.Source == corelib.CapabilitySourceHubCenter {
				var centerStatus capabilityMarketCenterStatusProvider
				if len(centerStatuses) > 0 {
					centerStatus = centerStatuses[0]
				}
				created, err := importFreeHubCenterCapabilityForIntent(ctx, svc, centerStatus, req)
				if err != nil {
					markAcquisitionImportFailed(ctx, svc, requestID, err)
					writeError(w, http.StatusBadGateway, "HUBCENTER_IMPORT_FAILED", err.Error())
					return
				}
				if created != nil {
					if err := svc.CompleteAcquisitionRequest(ctx, requestID, created.ID, jsonObjectString(map[string]any{"mode": "free_import", "source": corelib.CapabilitySourceHubCenter})); err != nil {
						writeError(w, acquisitionStatusCode(err), "ACQUISITION_COMPLETE_FAILED", err.Error())
						return
					}
					resp["capability"] = created
					writeJSON(w, http.StatusOK, resp)
					return
				}
			}
			writeJSON(w, http.StatusAccepted, resp)
			return
		case corelib.CapabilityInstallBlocked:
			writeJSON(w, http.StatusForbidden, resp)
			return
		case corelib.CapabilityInstallExternalDirect:
			if req.Source == corelib.CapabilitySourceHubCenter && len(centerStatuses) > 0 {
				var centerStatus capabilityMarketCenterStatusProvider
				centerStatus = centerStatuses[0]
				created, err := importFreeHubCenterCapabilityForIntent(ctx, svc, centerStatus, req)
				if err != nil {
					writeError(w, http.StatusBadGateway, "HUBCENTER_IMPORT_FAILED", err.Error())
					return
				}
				if created != nil {
					resp["capability"] = created
					writeJSON(w, http.StatusOK, resp)
					return
				}
			}
			writeJSON(w, http.StatusOK, resp)
			return
		default:
			writeJSON(w, http.StatusOK, resp)
			return
		}
	}
}
func normalizeCapabilityInstallIntentRequest(req *capabilityInstallIntentRequest) {
	if req == nil {
		return
	}
	req.CapabilityType = corelib.NormalizeCapabilityType(req.CapabilityType)
	req.Source = corelib.NormalizeCapabilitySource(req.Source)
	req.Pricing = strings.TrimSpace(strings.ToLower(req.Pricing))
	req.CapabilityID = strings.TrimSpace(req.CapabilityID)
	req.Version = strings.TrimSpace(req.Version)
}

func findEnterpriseCapabilityForInstallIntent(ctx context.Context, svc *capability.Service, req capabilityInstallIntentRequest) (*capability.CapabilitySummary, error) {
	if svc == nil {
		return nil, capability.ErrNotFound
	}
	capabilityID := strings.TrimSpace(req.CapabilityID)
	if capabilityID != "" {
		if item, err := svc.Get(ctx, capabilityID); err == nil && strings.TrimSpace(item.ID) != "" && installIntentMatchesEnterpriseCapability(req, *item) {
			return item, nil
		}
	}
	items, err := svc.List(ctx, strings.TrimSpace(req.CapabilityType))
	if err != nil {
		return nil, err
	}
	for i := range items {
		item := items[i]
		if !installIntentMatchesEnterpriseCapability(req, item) {
			continue
		}
		return &item, nil
	}
	return nil, capability.ErrNotFound
}

func installIntentMatchesEnterpriseCapability(req capabilityInstallIntentRequest, item capability.CapabilitySummary) bool {
	capabilityID := strings.TrimSpace(req.CapabilityID)
	if capabilityID == "" {
		return false
	}
	if strings.TrimSpace(item.Status) != "" && !isInstallableMaclawAppStatus(item.Status) {
		return false
	}
	if strings.TrimSpace(req.CapabilityType) != "" && !strings.EqualFold(strings.TrimSpace(item.CapabilityType), strings.TrimSpace(req.CapabilityType)) {
		return false
	}
	metadata := mapFromRawJSON(json.RawMessage(item.MetadataJSON))
	if !capabilityOriginMatchesInstallIntent(req, metadata) {
		return false
	}
	if strings.TrimSpace(item.CapabilityID) == capabilityID {
		return true
	}
	for _, key := range []string{"capability_id", "server_id", "skill_id", "hub_skill_id", "id"} {
		if stringFromAny(metadata[key]) == capabilityID {
			return true
		}
	}
	return false
}

func capabilityOriginMatchesInstallIntent(req capabilityInstallIntentRequest, metadata map[string]any) bool {
	source := strings.TrimSpace(strings.ToLower(req.Source))
	if source == "" || source == corelib.CapabilitySourceEnterpriseHub {
		return true
	}
	originSource := strings.TrimSpace(strings.ToLower(stringFromAny(metadata["origin_source"])))
	return originSource == source
}
func CapabilityManagedDeploymentsHandler(svc *capability.Service, identity viewerAuthenticator, groups ...userCapabilityGroupResolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		items, err := viewerEffectiveCapabilityPolicies(ctx, svc, principal.Email, firstUserCapabilityGroupResolver(groups...))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MANAGED_DEPLOYMENTS_LIST_FAILED", err.Error())
			return
		}
		deployments := make([]capability.Deployment, 0, len(items))
		for _, item := range items {
			if item.Kind != "deployment" || capability.NormalizeManagedDeploymentPolicy(item.Policy) != "required" {
				continue
			}
			deployments = append(deployments, capability.Deployment{ID: item.PolicyID, CapabilityRef: item.CapabilityRef, CapabilityVersionKey: item.CapabilityVersionKey, DeploymentPolicy: "required", ReinstallIfRemoved: item.ReinstallIfRemoved})
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": deployments})
	}
}

func CapabilityRecommendationsHandler(svc *capability.Service, identity viewerAuthenticator, groups ...userCapabilityGroupResolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		items, err := viewerEffectiveCapabilityPolicies(ctx, svc, principal.Email, firstUserCapabilityGroupResolver(groups...))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "RECOMMENDATIONS_LIST_FAILED", err.Error())
			return
		}
		recommendations := make([]capability.Recommendation, 0, len(items))
		for _, item := range items {
			if capability.NormalizeManagedDeploymentPolicy(item.Policy) != "recommended" {
				continue
			}
			recommendations = append(recommendations, capability.Recommendation{ID: item.PolicyID, CapabilityRef: item.CapabilityRef, CapabilityVersionKey: item.CapabilityVersionKey, Reason: item.RecommendationReason, AllowUserDismiss: item.AllowUserDismiss})
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": recommendations})
	}
}

func firstUserCapabilityGroupResolver(groups ...userCapabilityGroupResolver) userCapabilityGroupResolver {
	if len(groups) == 0 {
		return nil
	}
	return groups[0]
}

func viewerEffectiveCapabilityPolicies(ctx context.Context, svc *capability.Service, email string, groups userCapabilityGroupResolver) ([]adminEffectiveCapabilityPolicy, error) {
	groupChain := []string{}
	if groups != nil {
		chain, err := groups.ResolveUserGroupChain(ctx, email)
		if err != nil {
			return nil, err
		}
		groupChain = chain
	}
	return effectiveCapabilityPoliciesFor(ctx, svc, email, groupChain)
}

func UserCapabilityInventoryHandler(identity viewerAuthenticator, svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		items, err := svc.ListUserCapabilityInventory(ctx, principal.Email)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_INVENTORY_LIST_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func UserCapabilityInventoryUpsertHandler(identity viewerAuthenticator, svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		type inventoryItemRequest struct {
			CapabilityRef        string          `json:"capability_ref"`
			CapabilityVersionKey string          `json:"capability_version_key,omitempty"`
			CapabilityType       string          `json:"capability_type,omitempty"`
			InstallStatus        string          `json:"install_status,omitempty"`
			Installed            *bool           `json:"installed,omitempty"`
			Metadata             json.RawMessage `json:"metadata,omitempty"`
			LastSeenAt           string          `json:"last_seen_at,omitempty"`
		}
		var req struct {
			CapabilityRef        string                 `json:"capability_ref"`
			CapabilityVersionKey string                 `json:"capability_version_key,omitempty"`
			CapabilityType       string                 `json:"capability_type,omitempty"`
			InstallStatus        string                 `json:"install_status,omitempty"`
			Installed            *bool                  `json:"installed,omitempty"`
			Metadata             json.RawMessage        `json:"metadata,omitempty"`
			LastSeenAt           string                 `json:"last_seen_at,omitempty"`
			Items                []inventoryItemRequest `json:"items,omitempty"`
			FullSnapshot         bool                   `json:"full_snapshot,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		items := req.Items
		if len(items) == 0 && req.FullSnapshot && strings.TrimSpace(req.CapabilityRef) == "" {
			if err := svc.MarkUserCapabilityInventoryMissingExcept(ctx, principal.Email, nil); err != nil {
				writeError(w, http.StatusInternalServerError, "CAPABILITY_INVENTORY_RECONCILE_FAILED", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
			return
		}
		if len(items) == 0 {
			items = []inventoryItemRequest{{CapabilityRef: req.CapabilityRef, CapabilityVersionKey: req.CapabilityVersionKey, CapabilityType: req.CapabilityType, InstallStatus: req.InstallStatus, Installed: req.Installed, Metadata: req.Metadata, LastSeenAt: req.LastSeenAt}}
		}
		if len(items) > 500 {
			writeError(w, http.StatusBadRequest, "CAPABILITY_INVENTORY_TOO_LARGE", "inventory report supports at most 500 items")
			return
		}
		saved := make([]*capability.UserCapabilityInventoryItem, 0, len(items))
		seenRefs := make([]string, 0, len(items))
		for _, entry := range items {
			installed := capabilityInventoryInstalledFlag(entry.InstallStatus, entry.Installed)
			item, err := svc.UpsertUserCapabilityInventory(ctx, capability.UserCapabilityInventoryInput{UserID: principal.UserID, UserEmail: principal.Email, CapabilityRef: entry.CapabilityRef, CapabilityVersionKey: entry.CapabilityVersionKey, CapabilityType: entry.CapabilityType, InstallStatus: entry.InstallStatus, Installed: installed, MetadataJSON: rawJSONOrDefault(entry.Metadata), LastSeenAt: entry.LastSeenAt})
			if err != nil {
				writeError(w, http.StatusBadRequest, "CAPABILITY_INVENTORY_SAVE_FAILED", err.Error())
				return
			}
			saved = append(saved, item)
			seenRefs = append(seenRefs, entry.CapabilityRef)
		}
		if req.FullSnapshot {
			if err := svc.MarkUserCapabilityInventoryMissingExcept(ctx, principal.Email, seenRefs); err != nil {
				writeError(w, http.StatusInternalServerError, "CAPABILITY_INVENTORY_RECONCILE_FAILED", err.Error())
				return
			}
		}
		if len(req.Items) > 0 {
			writeJSON(w, http.StatusOK, map[string]any{"items": saved})
			return
		}
		writeJSON(w, http.StatusOK, saved[0])
	}
}

func capabilityInventoryInstalledFlag(installStatus string, explicit *bool) bool {
	if explicit != nil {
		return *explicit
	}
	switch strings.ToLower(strings.TrimSpace(installStatus)) {
	case "missing", "needs_config", "disabled", "uninstalled", "failed", "error":
		return false
	default:
		return true
	}
}

func AdminUserCapabilityInventoryHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		items, err := svc.ListUserCapabilityInventory(ctx, r.PathValue("email"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_INVENTORY_LIST_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

type userCapabilityGroupResolver interface {
	ResolveUserGroupChain(ctx context.Context, email string) ([]string, error)
}

type capabilityGroupChainResolver interface {
	ResolveGroupChain(ctx context.Context, groupID string) ([]string, error)
}

type adminEffectiveCapabilityPolicy struct {
	CapabilityRef        string                       `json:"capability_ref"`
	CapabilityVersionKey string                       `json:"capability_version_key,omitempty"`
	Policy               string                       `json:"policy"`
	Kind                 string                       `json:"kind"`
	Source               string                       `json:"source"`
	Specificity          int                          `json:"specificity"`
	Capability           capability.CapabilitySummary `json:"capability,omitempty"`
	PolicyID             string                       `json:"policy_id"`
	ReinstallIfRemoved   bool                         `json:"reinstall_if_removed,omitempty"`
	RecommendationReason string                       `json:"recommendation_reason,omitempty"`
	AllowUserDismiss     bool                         `json:"allow_user_dismiss,omitempty"`
}

type adminCapabilityComplianceItem struct {
	CapabilityRef        string                       `json:"capability_ref"`
	CapabilityVersionKey string                       `json:"capability_version_key,omitempty"`
	Policy               string                       `json:"policy"`
	Source               string                       `json:"source"`
	Status               string                       `json:"status"`
	Installed            bool                         `json:"installed"`
	InstalledVersion     string                       `json:"installed_version,omitempty"`
	InstallStatus        string                       `json:"install_status,omitempty"`
	LastSeenAt           string                       `json:"last_seen_at,omitempty"`
	Capability           capability.CapabilitySummary `json:"capability,omitempty"`
	PolicyID             string                       `json:"policy_id"`
}

type adminCapabilityComplianceSummary struct {
	Total              int `json:"total"`
	Compliant          int `json:"compliant"`
	Missing            int `json:"missing"`
	NeedsConfig        int `json:"needs_config"`
	VersionMismatch    int `json:"version_mismatch"`
	BlockedInstalled   int `json:"blocked_installed"`
	Stale              int `json:"stale"`
	UnmanagedInstalled int `json:"unmanaged_installed"`
}

func AdminUserCapabilityEffectivePoliciesHandler(svc *capability.Service, groups userCapabilityGroupResolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		email := strings.ToLower(strings.TrimSpace(r.PathValue("email")))
		if email == "" {
			writeError(w, http.StatusBadRequest, "INVALID_EMAIL", "email is required")
			return
		}
		groupChain := []string{}
		if groups != nil {
			chain, err := groups.ResolveUserGroupChain(ctx, email)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "GROUP_CHAIN_FAILED", err.Error())
				return
			}
			groupChain = chain
		}
		items, err := effectiveCapabilityPoliciesFor(ctx, svc, email, groupChain)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "EFFECTIVE_CAPABILITY_POLICIES_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "group_chain": groupChain})
	}
}

func AdminUserCapabilityComplianceHandler(svc *capability.Service, groups userCapabilityGroupResolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		email := strings.ToLower(strings.TrimSpace(r.PathValue("email")))
		if email == "" {
			writeError(w, http.StatusBadRequest, "INVALID_EMAIL", "email is required")
			return
		}
		groupChain := []string{}
		if groups != nil {
			chain, err := groups.ResolveUserGroupChain(ctx, email)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "GROUP_CHAIN_FAILED", err.Error())
				return
			}
			groupChain = chain
		}
		policies, err := effectiveCapabilityPoliciesFor(ctx, svc, email, groupChain)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "EFFECTIVE_CAPABILITY_POLICIES_FAILED", err.Error())
			return
		}
		inventory, err := svc.ListUserCapabilityInventory(ctx, email)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_INVENTORY_LIST_FAILED", err.Error())
			return
		}
		staleAfter := complianceStaleAfter(r)
		items, summary, unmanaged := capabilityComplianceFor(policies, inventory, staleAfter)
		statusFilter := normalizeCapabilityComplianceStatusFilter(r.URL.Query().Get("status"))
		includeUnmanaged := r.URL.Query().Get("include_unmanaged")
		filteredItems := filterCapabilityComplianceItems(items, statusFilter)
		filteredUnmanaged := filterUnmanagedCapabilityInventory(unmanaged, includeUnmanaged, statusFilter)
		response := map[string]any{"items": filteredItems, "summary": summary, "unmanaged_items": filteredUnmanaged, "group_chain": groupChain, "generated_at": time.Now().UTC().Format(time.RFC3339), "stale_after_hours": int(staleAfter.Hours())}
		if capabilityComplianceFilterActive(statusFilter, includeUnmanaged) {
			response["filtered_summary"] = capabilityComplianceSummaryFor(filteredItems, filteredUnmanaged)
		}
		writeJSON(w, http.StatusOK, response)
	}
}

func AdminGroupCapabilityEffectivePoliciesHandler(svc *capability.Service, groups capabilityGroupChainResolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		groupID := strings.TrimSpace(r.PathValue("id"))
		if groupID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_GROUP", "group id is required")
			return
		}
		groupChain := []string{groupID}
		if groups != nil {
			chain, err := groups.ResolveGroupChain(ctx, groupID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "GROUP_CHAIN_FAILED", err.Error())
				return
			}
			if len(chain) > 0 {
				groupChain = chain
			}
		}
		items, err := effectiveCapabilityPoliciesFor(ctx, svc, "", groupChain)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "EFFECTIVE_CAPABILITY_POLICIES_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "group_chain": groupChain})
	}
}

func effectiveCapabilityPoliciesFor(ctx context.Context, svc *capability.Service, email string, groupChain []string) ([]adminEffectiveCapabilityPolicy, error) {
	caps, err := svc.List(ctx, "")
	if err != nil {
		return nil, err
	}
	capByID := map[string]capability.CapabilitySummary{}
	for _, cap := range caps {
		capByID[cap.ID] = cap
	}
	deployments, err := svc.ListManagedDeployments(ctx)
	if err != nil {
		return nil, err
	}
	recommendations, err := svc.ListRecommendations(ctx)
	if err != nil {
		return nil, err
	}
	byCapability := map[string]adminEffectiveCapabilityPolicy{}
	for _, item := range deployments {
		specificity, source := capabilityScopeSpecificity(item.ScopeJSON, email, groupChain)
		if specificity < 0 {
			continue
		}
		candidate := adminEffectiveCapabilityPolicy{CapabilityRef: item.CapabilityRef, CapabilityVersionKey: item.CapabilityVersionKey, Policy: capability.NormalizeManagedDeploymentPolicy(item.DeploymentPolicy), Kind: "deployment", Source: source, Specificity: specificity, Capability: capByID[item.CapabilityRef], PolicyID: item.ID, ReinstallIfRemoved: item.ReinstallIfRemoved}
		mergeEffectiveCapabilityPolicy(byCapability, candidate)
	}
	for _, item := range recommendations {
		specificity, source := capabilityScopeSpecificity(item.ScopeJSON, email, groupChain)
		if specificity < 0 {
			continue
		}
		candidate := adminEffectiveCapabilityPolicy{CapabilityRef: item.CapabilityRef, CapabilityVersionKey: item.CapabilityVersionKey, Policy: "recommended", Kind: "recommendation", Source: source, Specificity: specificity, Capability: capByID[item.CapabilityRef], PolicyID: item.ID, RecommendationReason: item.Reason, AllowUserDismiss: item.AllowUserDismiss}
		mergeEffectiveCapabilityPolicy(byCapability, candidate)
	}
	items := make([]adminEffectiveCapabilityPolicy, 0, len(byCapability))
	for _, item := range byCapability {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Specificity != items[j].Specificity {
			return items[i].Specificity > items[j].Specificity
		}
		wi := capabilityPolicyWeight(items[i].Policy)
		wj := capabilityPolicyWeight(items[j].Policy)
		if wi != wj {
			return wi > wj
		}
		return strings.TrimSpace(items[i].CapabilityRef) < strings.TrimSpace(items[j].CapabilityRef)
	})
	return items, nil
}

func capabilityComplianceFor(policies []adminEffectiveCapabilityPolicy, inventory []capability.UserCapabilityInventoryItem, staleAfter time.Duration) ([]adminCapabilityComplianceItem, adminCapabilityComplianceSummary, []capability.UserCapabilityInventoryItem) {
	invByRef := map[string]capability.UserCapabilityInventoryItem{}
	for _, item := range inventory {
		invByRef[item.CapabilityRef] = item
	}
	managedRefs := map[string]bool{}
	items := make([]adminCapabilityComplianceItem, 0, len(policies))
	summary := adminCapabilityComplianceSummary{Total: len(policies)}
	for _, policy := range policies {
		managedRefs[policy.CapabilityRef] = true
		inv, ok := invByRef[policy.CapabilityRef]
		expectedVersion := strings.TrimSpace(policy.CapabilityVersionKey)
		if expectedVersion == "" {
			expectedVersion = strings.TrimSpace(policy.Capability.CurrentVersionKey)
		}
		status := "missing"
		if strings.EqualFold(policy.Policy, "blocked") {
			if ok && inv.Installed {
				status = "blocked_installed"
			} else {
				status = "compliant"
			}
		} else if ok && strings.EqualFold(strings.TrimSpace(inv.InstallStatus), "needs_config") {
			status = "needs_config"
		} else if !ok || !inv.Installed {
			status = "missing"
		} else if inventoryIsStale(inv.LastSeenAt, staleAfter) {
			status = "stale"
		} else if expectedVersion != "" && strings.TrimSpace(inv.CapabilityVersionKey) != "" && expectedVersion != strings.TrimSpace(inv.CapabilityVersionKey) {
			status = "version_mismatch"
		} else {
			status = "compliant"
		}
		switch status {
		case "compliant":
			summary.Compliant++
		case "version_mismatch":
			summary.VersionMismatch++
		case "needs_config":
			summary.NeedsConfig++
		case "blocked_installed":
			summary.BlockedInstalled++
		case "stale":
			summary.Stale++
		default:
			summary.Missing++
		}
		items = append(items, adminCapabilityComplianceItem{CapabilityRef: policy.CapabilityRef, CapabilityVersionKey: expectedVersion, Policy: policy.Policy, Source: policy.Source, Status: status, Installed: ok && inv.Installed, InstalledVersion: inv.CapabilityVersionKey, InstallStatus: inv.InstallStatus, LastSeenAt: inv.LastSeenAt, Capability: policy.Capability, PolicyID: policy.PolicyID})
	}
	unmanaged := []capability.UserCapabilityInventoryItem{}
	for _, item := range inventory {
		if item.Installed && strings.TrimSpace(item.CapabilityRef) != "" && !managedRefs[item.CapabilityRef] {
			unmanaged = append(unmanaged, item)
		}
	}
	sort.Slice(unmanaged, func(i, j int) bool {
		return strings.TrimSpace(unmanaged[i].CapabilityRef) < strings.TrimSpace(unmanaged[j].CapabilityRef)
	})
	summary.UnmanagedInstalled = len(unmanaged)
	return items, summary, unmanaged
}

func normalizeCapabilityComplianceStatusFilter(status string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	switch status {
	case "", "all", "issues", "risks", "compliant", "missing", "needs_config", "version_mismatch", "blocked_installed", "stale", "unmanaged_installed":
		return status
	default:
		return ""
	}
}

func capabilityComplianceIncludeUnmanaged(include string) bool {
	include = strings.ToLower(strings.TrimSpace(include))
	switch include {
	case "false", "0", "no", "off":
		return false
	default:
		return true
	}
}

func capabilityComplianceFilterActive(status string, includeUnmanaged string) bool {
	status = normalizeCapabilityComplianceStatusFilter(status)
	if status != "" && status != "all" {
		return true
	}
	return !capabilityComplianceIncludeUnmanaged(includeUnmanaged)
}

func capabilityComplianceSummaryFor(items []adminCapabilityComplianceItem, unmanaged []capability.UserCapabilityInventoryItem) adminCapabilityComplianceSummary {
	summary := adminCapabilityComplianceSummary{Total: len(items), UnmanagedInstalled: len(unmanaged)}
	for _, item := range items {
		switch strings.ToLower(strings.TrimSpace(item.Status)) {
		case "compliant":
			summary.Compliant++
		case "version_mismatch":
			summary.VersionMismatch++
		case "needs_config":
			summary.NeedsConfig++
		case "blocked_installed":
			summary.BlockedInstalled++
		case "stale":
			summary.Stale++
		default:
			summary.Missing++
		}
	}
	return summary
}

func complianceStaleAfter(r *http.Request) time.Duration {
	hours := strings.TrimSpace(r.URL.Query().Get("stale_after_hours"))
	if hours == "" {
		return 7 * 24 * time.Hour
	}
	value, err := strconv.Atoi(hours)
	if err != nil || value <= 0 {
		return 7 * 24 * time.Hour
	}
	if value > 24*365 {
		value = 24 * 365
	}
	return time.Duration(value) * time.Hour
}

func filterCapabilityComplianceItems(items []adminCapabilityComplianceItem, status string) []adminCapabilityComplianceItem {
	status = normalizeCapabilityComplianceStatusFilter(status)
	if status == "" || status == "all" {
		return items
	}
	out := []adminCapabilityComplianceItem{}
	for _, item := range items {
		if status == "issues" || status == "risks" {
			if !strings.EqualFold(item.Status, "compliant") {
				out = append(out, item)
			}
			continue
		}
		if strings.EqualFold(item.Status, status) {
			out = append(out, item)
		}
	}
	return out
}

func filterUnmanagedCapabilityInventory(items []capability.UserCapabilityInventoryItem, include string, status string) []capability.UserCapabilityInventoryItem {
	if !capabilityComplianceIncludeUnmanaged(include) {
		return []capability.UserCapabilityInventoryItem{}
	}
	status = normalizeCapabilityComplianceStatusFilter(status)
	if status != "" && status != "all" && status != "unmanaged_installed" && status != "issues" && status != "risks" {
		return []capability.UserCapabilityInventoryItem{}
	}
	return items
}

func inventoryIsStale(lastSeenAt string, staleAfter time.Duration) bool {
	lastSeenAt = strings.TrimSpace(lastSeenAt)
	if lastSeenAt == "" {
		return false
	}
	if staleAfter <= 0 {
		staleAfter = 7 * 24 * time.Hour
	}
	ts, err := time.Parse(time.RFC3339, lastSeenAt)
	if err != nil {
		return false
	}
	return time.Since(ts) > staleAfter
}

func capabilityScopeSpecificity(scopeJSON, email string, groupChain []string) (int, string) {
	scope := mapFromRawJSON(json.RawMessage(scopeJSON))
	typeName := strings.ToLower(strings.TrimSpace(firstNonEmpty(stringFromAny(scope["type"]), stringFromAny(scope["scope"]))))
	groupIDs := stringsFromAny(scope["group_ids"])
	userEmails := stringsFromAny(scope["user_emails"])
	if v := strings.TrimSpace(stringFromAny(scope["group_id"])); v != "" {
		groupIDs = append(groupIDs, v)
	}
	if v := strings.TrimSpace(stringFromAny(scope["user_email"])); v != "" {
		userEmails = append(userEmails, v)
	}
	if typeName == "" && len(userEmails) > 0 {
		typeName = "user"
	}
	if typeName == "" && len(groupIDs) > 0 {
		typeName = "group"
	}
	if typeName == "global" || (typeName == "" && len(groupIDs) == 0 && len(userEmails) == 0) {
		return 0, "global"
	}
	if typeName == "user" {
		for _, id := range userEmails {
			if strings.EqualFold(strings.TrimSpace(id), email) {
				return 1000, "user"
			}
		}
		return -1, ""
	}
	if typeName == "group" || typeName == "department" {
		best := -1
		for _, id := range groupIDs {
			for idx, groupID := range groupChain {
				if strings.TrimSpace(id) == strings.TrimSpace(groupID) {
					score := 100 + len(groupChain) - idx
					if score > best {
						best = score
					}
				}
			}
		}
		if best >= 0 {
			return best, "group"
		}
	}
	return -1, ""
}

func mergeEffectiveCapabilityPolicy(items map[string]adminEffectiveCapabilityPolicy, candidate adminEffectiveCapabilityPolicy) {
	if strings.TrimSpace(candidate.CapabilityRef) == "" {
		return
	}
	current, ok := items[candidate.CapabilityRef]
	if !ok || effectiveCapabilityPolicyBeats(candidate, current) {
		items[candidate.CapabilityRef] = candidate
	}
}

func effectiveCapabilityPolicyBeats(candidate, current adminEffectiveCapabilityPolicy) bool {
	candidateDeploymentPolicy := candidate.Kind == "deployment" && capability.NormalizeManagedDeploymentPolicy(candidate.Policy) != "recommended"
	currentDeploymentPolicy := current.Kind == "deployment" && capability.NormalizeManagedDeploymentPolicy(current.Policy) != "recommended"
	if candidateDeploymentPolicy && !currentDeploymentPolicy {
		return true
	}
	if !candidateDeploymentPolicy && currentDeploymentPolicy {
		return false
	}
	if candidate.Specificity != current.Specificity {
		return candidate.Specificity > current.Specificity
	}
	return capabilityPolicyWeight(candidate.Policy) > capabilityPolicyWeight(current.Policy)
}

func capabilityPolicyWeight(policy string) int {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "blocked":
		return 3
	case "required":
		return 2
	default:
		return 1
	}
}

func stringsFromAny(v any) []string {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []string{}
	for _, item := range items {
		if s := strings.TrimSpace(stringFromAny(item)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func findOpenAcquisitionRequest(ctx context.Context, svc *capability.Service, req capabilityInstallIntentRequest, kind string) *capability.AcquisitionRequest {
	kind = strings.TrimSpace(kind)
	if svc == nil || kind == "" {
		return nil
	}
	items, err := svc.ListAcquisitionRequests(ctx, "")
	if err != nil {
		return nil
	}
	capabilityType := strings.TrimSpace(req.CapabilityType)
	capabilityID := strings.TrimSpace(req.CapabilityID)
	source := strings.TrimSpace(req.Source)
	version := strings.TrimSpace(req.Version)
	for i := range items {
		item := items[i]
		status := strings.ToLower(strings.TrimSpace(item.Status))
		if status != "pending_review" && status != "approved" {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(item.RequestKind), kind) || !strings.EqualFold(strings.TrimSpace(item.Source), source) || strings.TrimSpace(item.SourceCapabilityKey) != capabilityID {
			continue
		}
		if capabilityType != "" && !strings.EqualFold(strings.TrimSpace(item.CapabilityType), capabilityType) {
			continue
		}
		if version != "" && strings.TrimSpace(item.SourceVersionKey) != version {
			continue
		}
		return &item
	}
	return nil
}
func markAcquisitionImportFailed(ctx context.Context, svc *capability.Service, requestID string, cause error) {
	if svc == nil || strings.TrimSpace(requestID) == "" || cause == nil {
		return
	}
	_ = svc.RejectAcquisitionRequest(ctx, requestID, "system", jsonObjectString(map[string]any{"mode": "import_failed", "error": cause.Error()}))
}
func AdminCapabilityAcquisitionRequestsHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		items, err := svc.ListAcquisitionRequests(ctx, r.URL.Query().Get("status"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "ACQUISITION_REQUESTS_LIST_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func AdminCapabilityAcquisitionRequestDetailHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		item, err := svc.GetAcquisitionRequest(ctx, r.PathValue("id"))
		if errors.Is(err, capability.ErrNotFound) {
			writeError(w, http.StatusNotFound, "ACQUISITION_REQUEST_NOT_FOUND", "acquisition request not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "ACQUISITION_REQUEST_GET_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, item)
	}
}

func AdminCapabilityApproveAcquisitionHandler(svc *capability.Service, deps ...any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		var req struct {
			Approval json.RawMessage `json:"approval,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		requestID := r.PathValue("id")
		item, getErr := svc.GetAcquisitionRequest(ctx, requestID)
		if getErr != nil && !errors.Is(getErr, capability.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "ACQUISITION_GET_FAILED", getErr.Error())
			return
		}
		if item != nil && acquisitionRequestStatusTerminal(item.Status) {
			writeError(w, http.StatusConflict, "ACQUISITION_ALREADY_TERMINAL", "terminal acquisition requests cannot be approved")
			return
		}
		if err := svc.ApproveAcquisitionRequest(ctx, requestID, "admin", rawJSONOrDefault(req.Approval)); err != nil {
			writeError(w, acquisitionStatusCode(err), "ACQUISITION_APPROVE_FAILED", err.Error())
			return
		}
		settings, centerStatus := capabilityApprovalDeps(deps...)
		settings = scopedSystemSettingsForTenant(RequestTenantID(r), settings)
		if item != nil && item.RequestKind == "purchase" && item.Source == corelib.CapabilitySourceHubCenter && strings.EqualFold(item.CapabilityType, corelib.CapabilityTypeMCP) && centerStatus != nil {
			created, purchaseJSON, err := purchaseAndImportHubCenterMCPMarketplaceEntry(ctx, svc, settings, centerStatus, *item)
			if err != nil {
				writeError(w, http.StatusBadGateway, "HUBCENTER_PURCHASE_FAILED", err.Error())
				return
			}
			if err := svc.CompleteAcquisitionRequest(ctx, requestID, created.ID, purchaseJSON); err != nil {
				writeError(w, acquisitionStatusCode(err), "ACQUISITION_COMPLETE_FAILED", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "purchased": true, "capability": created})
			return
		}
		if item != nil && item.RequestKind == "purchase" && item.Source == corelib.CapabilitySourceHubCenter && strings.EqualFold(item.CapabilityType, corelib.CapabilityTypeSkill) && centerStatus != nil {
			created, purchaseJSON, err := purchaseAndImportHubCenterSkillMarketplaceEntry(ctx, svc, settings, centerStatus, *item)
			if err != nil {
				writeError(w, http.StatusBadGateway, "HUBCENTER_PURCHASE_FAILED", err.Error())
				return
			}
			if err := svc.CompleteAcquisitionRequest(ctx, requestID, created.ID, purchaseJSON); err != nil {
				writeError(w, acquisitionStatusCode(err), "ACQUISITION_COMPLETE_FAILED", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "purchased": true, "capability": created})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func AdminCapabilityRejectAcquisitionHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		var req struct {
			Approval json.RawMessage `json:"approval,omitempty"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		requestID := r.PathValue("id")
		item, getErr := svc.GetAcquisitionRequest(ctx, requestID)
		if getErr != nil && !errors.Is(getErr, capability.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "ACQUISITION_GET_FAILED", getErr.Error())
			return
		}
		if item != nil && acquisitionRequestStatusTerminal(item.Status) {
			writeError(w, http.StatusConflict, "ACQUISITION_ALREADY_TERMINAL", "terminal acquisition requests cannot be rejected")
			return
		}
		if err := svc.RejectAcquisitionRequest(ctx, requestID, "admin", rawJSONOrDefault(req.Approval)); err != nil {
			writeError(w, acquisitionStatusCode(err), "ACQUISITION_REJECT_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func acquisitionStatusCode(err error) int {
	if errors.Is(err, capability.ErrNotFound) {
		return http.StatusNotFound
	}
	if errors.Is(err, capability.ErrInvalidState) {
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}
func acquisitionRequestStatusTerminal(status string) bool {
	status = strings.ToLower(strings.TrimSpace(status))
	return status == "completed" || status == "rejected"
}
func AdminCapabilityCompleteAcquisitionHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		var req struct {
			ResultCapabilityID string          `json:"result_capability_id"`
			Purchase           json.RawMessage `json:"purchase,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		if strings.TrimSpace(req.ResultCapabilityID) == "" {
			writeError(w, http.StatusBadRequest, "RESULT_CAPABILITY_REQUIRED", "result_capability_id is required")
			return
		}
		requestID := r.PathValue("id")
		item, getErr := svc.GetAcquisitionRequest(ctx, requestID)
		if getErr != nil && !errors.Is(getErr, capability.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "ACQUISITION_GET_FAILED", getErr.Error())
			return
		}
		if item != nil && acquisitionRequestStatusTerminal(item.Status) {
			writeError(w, http.StatusConflict, "ACQUISITION_ALREADY_TERMINAL", "terminal acquisition requests cannot be completed")
			return
		}
		if err := svc.CompleteAcquisitionRequest(ctx, requestID, req.ResultCapabilityID, rawJSONOrDefault(req.Purchase)); err != nil {
			writeError(w, acquisitionStatusCode(err), "ACQUISITION_COMPLETE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func AdminCapabilityManagedDeploymentCreateHandler(svc *capability.Service, audits ...store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		audit := firstAdminAuditRepo(audits...)
		var req struct {
			CapabilityRef        string          `json:"capability_ref"`
			CapabilityVersionKey string          `json:"capability_version_key,omitempty"`
			Scope                json.RawMessage `json:"scope,omitempty"`
			DeploymentPolicy     string          `json:"deployment_policy,omitempty"`
			ReinstallIfRemoved   *bool           `json:"reinstall_if_removed,omitempty"`
			RetryIntervalMinutes int             `json:"retry_interval_minutes,omitempty"`
			Enabled              *bool           `json:"enabled,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		if strings.TrimSpace(req.CapabilityRef) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_DEPLOYMENT", "capability_ref is required")
			return
		}
		capabilityRef, err := resolveCapabilityPolicyRef(ctx, svc, req.CapabilityRef)
		if errors.Is(err, capability.ErrNotFound) || errors.Is(err, errCapabilityRefAmbiguous) {
			writeError(w, http.StatusBadRequest, "INVALID_DEPLOYMENT", err.Error())
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_REF_RESOLVE_FAILED", err.Error())
			return
		}
		reinstall := true
		if req.ReinstallIfRemoved != nil {
			reinstall = *req.ReinstallIfRemoved
		}
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		adminUserID := adminAuditUserID(r)
		scopeJSON := rawJSONOrDefault(req.Scope)
		deploymentPolicy := capability.NormalizeManagedDeploymentPolicy(req.DeploymentPolicy)
		id, err := svc.CreateManagedDeployment(ctx, capability.ManagedDeploymentInput{CapabilityRef: capabilityRef, CapabilityVersionKey: req.CapabilityVersionKey, ScopeJSON: scopeJSON, DeploymentPolicy: deploymentPolicy, ReinstallIfRemoved: reinstall, RetryIntervalMinutes: req.RetryIntervalMinutes, CreatedBy: adminUserID, Enabled: enabled})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MANAGED_DEPLOYMENT_CREATE_FAILED", err.Error())
			return
		}
		writeAdminAuditLog(r.Context(), audit, adminUserID, "capability.managed_deployment.create", map[string]any{"id": id, "capability_ref": capabilityRef, "capability_version_key": req.CapabilityVersionKey, "scope": json.RawMessage(scopeJSON), "deployment_policy": deploymentPolicy, "enabled": enabled})
		writeJSON(w, http.StatusCreated, map[string]any{"id": id})
	}
}

func resolveCapabilityPolicyRef(ctx context.Context, svc *capability.Service, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", capability.ErrNotFound
	}
	item, err := svc.Get(ctx, ref)
	if err == nil {
		return item.ID, nil
	}
	if !errors.Is(err, capability.ErrNotFound) {
		return "", err
	}
	items, err := svc.List(ctx, "")
	if err != nil {
		return "", err
	}
	var matched string
	for _, item := range items {
		if strings.EqualFold(strings.TrimSpace(item.CapabilityID), ref) {
			if matched != "" && matched != item.ID {
				return "", errCapabilityRefAmbiguous
			}
			matched = item.ID
		}
	}
	if matched == "" {
		return "", capability.ErrNotFound
	}
	return matched, nil
}

func AdminCapabilityManagedDeploymentListHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		items, err := svc.ListManagedDeployments(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MANAGED_DEPLOYMENTS_LIST_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func AdminCapabilityManagedDeploymentDeleteHandler(svc *capability.Service, audits ...store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		audit := firstAdminAuditRepo(audits...)
		id := strings.TrimSpace(r.PathValue("id"))
		if err := svc.DisableManagedDeployment(ctx, id); err != nil {
			if errors.Is(err, capability.ErrNotFound) {
				writeError(w, http.StatusNotFound, "MANAGED_DEPLOYMENT_NOT_FOUND", "managed deployment not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "MANAGED_DEPLOYMENT_DELETE_FAILED", err.Error())
			return
		}
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "capability.managed_deployment.delete", map[string]any{"id": id})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func AdminCapabilityRecommendationListHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		items, err := svc.ListRecommendations(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "RECOMMENDATIONS_LIST_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func AdminCapabilityRecommendationCreateHandler(svc *capability.Service, audits ...store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		audit := firstAdminAuditRepo(audits...)
		var req struct {
			CapabilityRef        string          `json:"capability_ref"`
			CapabilityVersionKey string          `json:"capability_version_key,omitempty"`
			Scope                json.RawMessage `json:"scope,omitempty"`
			Reason               string          `json:"recommendation_reason,omitempty"`
			AllowUserDismiss     *bool           `json:"allow_user_dismiss,omitempty"`
			Enabled              *bool           `json:"enabled,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		if strings.TrimSpace(req.CapabilityRef) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_RECOMMENDATION", "capability_ref is required")
			return
		}
		capabilityRef, err := resolveCapabilityPolicyRef(ctx, svc, req.CapabilityRef)
		if errors.Is(err, capability.ErrNotFound) || errors.Is(err, errCapabilityRefAmbiguous) {
			writeError(w, http.StatusBadRequest, "INVALID_RECOMMENDATION", err.Error())
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_REF_RESOLVE_FAILED", err.Error())
			return
		}
		allowDismiss := true
		if req.AllowUserDismiss != nil {
			allowDismiss = *req.AllowUserDismiss
		}
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		adminUserID := adminAuditUserID(r)
		scopeJSON := rawJSONOrDefault(req.Scope)
		id, err := svc.CreateRecommendation(ctx, capability.RecommendationInput{CapabilityRef: capabilityRef, CapabilityVersionKey: req.CapabilityVersionKey, ScopeJSON: scopeJSON, Reason: req.Reason, AllowUserDismiss: allowDismiss, CreatedBy: adminUserID, Enabled: enabled})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "RECOMMENDATION_CREATE_FAILED", err.Error())
			return
		}
		writeAdminAuditLog(r.Context(), audit, adminUserID, "capability.recommendation.create", map[string]any{"id": id, "capability_ref": capabilityRef, "capability_version_key": req.CapabilityVersionKey, "scope": json.RawMessage(scopeJSON), "recommendation_reason": req.Reason, "enabled": enabled})
		writeJSON(w, http.StatusCreated, map[string]any{"id": id})
	}
}

func AdminCapabilityRecommendationDeleteHandler(svc *capability.Service, audits ...store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		audit := firstAdminAuditRepo(audits...)
		id := strings.TrimSpace(r.PathValue("id"))
		if err := svc.DisableRecommendation(ctx, id); err != nil {
			if errors.Is(err, capability.ErrNotFound) {
				writeError(w, http.StatusNotFound, "RECOMMENDATION_NOT_FOUND", "recommendation not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "RECOMMENDATION_DELETE_FAILED", err.Error())
			return
		}
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "capability.recommendation.delete", map[string]any{"id": id})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func AdminBillingCustomerAccountHandler(deps ...any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		settings, centerStatus := capabilityApprovalDeps(deps...)
		adminEmail := hubMarketplaceAdminEmail(r.Context(), settings)
		var state *center.RegistrationState
		if centerStatus != nil {
			state, _ = centerStatus.Status(r.Context())
		}
		status := "not_configured"
		if strings.TrimSpace(adminEmail) != "" && state != nil && strings.TrimSpace(state.HubID) != "" {
			status = "configured"
		}
		account := map[string]any{
			"status":      status,
			"admin_email": adminEmail,
			"hub_id":      hubCenterStateHubID(state),
			"hubcenter":   hubCenterStateBaseURL(state),
		}
		if centerAccount, err := fetchHubCenterCustomerAccount(r.Context(), centerStatus, hubCenterStateHubID(state), adminEmail, capabilityBillingTenantIDFromRequest(r)); err == nil {
			for key, value := range centerAccount {
				account[key] = value
			}
			if _, ok := account["hub_id"]; !ok {
				account["hub_id"] = hubCenterStateHubID(state)
			}
			if _, ok := account["admin_email"]; !ok {
				account["admin_email"] = adminEmail
			}
			account["hubcenter"] = hubCenterStateBaseURL(state)
		}
		if tenantID := capabilityBillingTenantIDFromRequest(r); tenantID != "" {
			account["tenant_id"] = tenantID
		}
		writeJSON(w, http.StatusOK, account)
	}
}

func fetchHubCenterCustomerAccount(ctx context.Context, centerStatus capabilityMarketCenterStatusProvider, hubID, adminEmail, tenantID string) (map[string]any, error) {
	baseURL, err := hubCenterMarketplaceBaseURL(ctx, centerStatus)
	if err != nil {
		return nil, err
	}
	if baseURL == "" {
		return nil, errors.New("hubcenter capability market is not configured")
	}
	values := url.Values{}
	if strings.TrimSpace(hubID) != "" {
		values.Set("hub_id", strings.TrimSpace(hubID))
	}
	if strings.TrimSpace(adminEmail) != "" {
		values.Set("admin_email", strings.TrimSpace(adminEmail))
	}
	if strings.TrimSpace(tenantID) != "" {
		values.Set("tenant_id", store.NormalizeTenantID(tenantID))
	}
	endpoint := baseURL + "/api/capability-market/customer-account"
	if encoded := values.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New("hubcenter customer account returned status " + resp.Status)
	}
	var payload map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return payload, nil
}
func capabilityBillingTenantIDFromContext(ctx context.Context) string {
	admin := AdminFromContext(ctx)
	if admin == nil {
		return ""
	}
	if strings.TrimSpace(admin.Scope) == "tenant" && strings.TrimSpace(admin.TenantID) != "" {
		return store.NormalizeTenantID(admin.TenantID)
	}
	return ""
}

func capabilityBillingTenantIDFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if tenantID := strings.TrimSpace(r.URL.Query().Get("tenant_id")); tenantID != "" {
		return store.NormalizeTenantID(tenantID)
	}
	return capabilityBillingTenantIDFromContext(r.Context())
}
func AdminBillingLicensesHandler(settings store.SystemSettingsRepository, centerStatus capabilityMarketCenterStatusProvider) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		baseURL, err := hubCenterMarketplaceBaseURL(r.Context(), centerStatus)
		if err != nil {
			writeError(w, http.StatusBadGateway, "HUBCENTER_STATUS_FAILED", err.Error())
			return
		}
		if baseURL == "" {
			writeError(w, http.StatusBadGateway, "HUBCENTER_NOT_CONFIGURED", "HubCenter capability market is not configured")
			return
		}
		state, _ := centerStatus.Status(r.Context())
		adminEmail := firstNonEmpty(r.URL.Query().Get("admin_email"), r.URL.Query().Get("email"), hubMarketplaceAdminEmail(r.Context(), settings))
		values := url.Values{}
		if state != nil && strings.TrimSpace(state.HubID) != "" {
			values.Set("hub_id", strings.TrimSpace(state.HubID))
		}
		if adminEmail != "" {
			values.Set("admin_email", adminEmail)
		}
		if tenantID := capabilityBillingTenantIDFromRequest(r); tenantID != "" {
			values.Set("tenant_id", tenantID)
		}
		endpoint := baseURL + "/api/capability-market/billing/licenses"
		if encoded := values.Encode(); encoded != "" {
			endpoint += "?" + encoded
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint, nil)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "BILLING_LICENSES_REQUEST_FAILED", err.Error())
			return
		}
		// HubCenter now authenticates the licenses endpoint as the Hub that owns
		// the records, so the Hub has to present its registered hub secret.
		hubID, hubSecret, credErr := hubCenterPurchaseCredentials(r.Context(), centerStatus)
		if credErr != nil {
			writeError(w, http.StatusBadGateway, "HUBCENTER_LICENSES_CREDENTIALS_MISSING", "HubCenter licenses require the registered hub secret")
			return
		}
		req.Header.Set("X-Hub-ID", hubID)
		req.Header.Set("Authorization", "Bearer "+hubSecret)
		client := &http.Client{Timeout: 15 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			writeError(w, http.StatusBadGateway, "HUBCENTER_LICENSES_FAILED", err.Error())
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			writeError(w, http.StatusBadGateway, "HUBCENTER_LICENSES_FAILED", "HubCenter licenses returned status "+resp.Status)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			writeError(w, http.StatusBadGateway, "HUBCENTER_LICENSES_DECODE_FAILED", err.Error())
			return
		}
		payload["hub_id"] = ""
		if state != nil {
			payload["hub_id"] = state.HubID
		}
		payload["admin_email"] = adminEmail
		if tenantID := capabilityBillingTenantIDFromRequest(r); tenantID != "" {
			payload["tenant_id"] = tenantID
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

func hubCenterStateHubID(state *center.RegistrationState) string {
	if state == nil {
		return ""
	}
	return strings.TrimSpace(state.HubID)
}

func hubCenterStateBaseURL(state *center.RegistrationState) string {
	if state == nil {
		return ""
	}
	return firstNonEmpty(state.ActiveBaseURL, state.BaseURL)
}

type capabilityMarketCenterStatusProvider interface {
	Status(ctx context.Context) (*center.RegistrationState, error)
}

func AdminCapabilityExternalSearchHandler(centerStatus capabilityMarketCenterStatusProvider) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		source := corelib.NormalizeCapabilitySource(r.URL.Query().Get("source"))
		allowedSources := corelib.AdminMarketplaceSearchSources(corelib.CapabilityMarketplaceHostHub)
		if source != "" && !corelib.AdminMarketplaceCanSearchSource(corelib.CapabilityMarketplaceHostHub, source) {
			writeError(w, http.StatusForbidden, "SOURCE_NOT_ALLOWED", "source is not allowed for Hub capability market admin search")
			return
		}
		capabilityType := corelib.NormalizeCapabilityType(r.URL.Query().Get("type"))
		if capabilityType == "" {
			capabilityType = corelib.CapabilityTypeSkill
		}
		if source == corelib.CapabilitySourceHubCenter {
			var items []any
			var err error
			switch capabilityType {
			case corelib.CapabilityTypeMCP:
				items, err = searchHubCenterMCPMarketplace(r.Context(), centerStatus, r.URL.Query().Get("q"))
			case corelib.CapabilityTypeSkill:
				items, err = searchHubCenterSkillMarketplace(r.Context(), centerStatus, r.URL.Query().Get("q"))
			}
			if err != nil {
				writeError(w, http.StatusBadGateway, "HUBCENTER_SEARCH_FAILED", err.Error())
				return
			}
			if items != nil {
				writeJSON(w, http.StatusOK, map[string]any{"allowed_sources": allowedSources, "items": items})
				return
			}
		}
		if (source == corelib.CapabilitySourceClawHub || source == corelib.CapabilitySourceGitHub || source == "") && capabilityType == corelib.CapabilityTypeSkill {
			items := searchExternalSkillMarketplace(r.Context(), source, r.URL.Query().Get("q"), allowedSources)
			// When source is empty (all sources), also include HubCenter skill results
			if source == "" && centerStatus != nil {
				hubCenterItems, err := searchHubCenterSkillMarketplace(r.Context(), centerStatus, r.URL.Query().Get("q"))
				if err == nil && len(hubCenterItems) > 0 {
					items = append(hubCenterItems, items...)
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"allowed_sources": allowedSources, "items": items})
			return
		}
		if (source == corelib.CapabilitySourceClawHub || source == corelib.CapabilitySourceGitHub || source == "") && capabilityType == corelib.CapabilityTypeMCP {
			items := searchExternalMCPMarketplace(r.Context(), source, r.URL.Query().Get("q"), allowedSources)
			// When source is empty (all sources), also include HubCenter MCP results
			if source == "" && centerStatus != nil {
				hubCenterItems, err := searchHubCenterMCPMarketplace(r.Context(), centerStatus, r.URL.Query().Get("q"))
				if err == nil && len(hubCenterItems) > 0 {
					items = append(hubCenterItems, items...)
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"allowed_sources": allowedSources, "items": items})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"allowed_sources": allowedSources,
			"items":           []any{},
		})
	}
}

func searchExternalSkillMarketplace(ctx context.Context, source, query string, allowedSources []string) []any {
	sources := make([]string, 0, len(allowedSources))
	if source != "" {
		sources = append(sources, source)
	} else {
		for _, allowed := range allowedSources {
			if allowed == corelib.CapabilitySourceClawHub || allowed == corelib.CapabilitySourceGitHub {
				sources = append(sources, allowed)
			}
		}
	}
	results := coreskill.DefaultHubClient().SearchAllFiltered(ctx, "", query, sources)
	items := make([]any, 0, len(results))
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
	return items
}

// searchExternalMCPMarketplace searches ClawHub and/or GitHub for MCP Server configurations.
// When source is empty, it searches all allowed external sources (excluding hubcenter which is handled separately).
func searchExternalMCPMarketplace(ctx context.Context, source, query string, allowedSources []string) []any {
	sources := make([]string, 0, len(allowedSources))
	if source != "" {
		sources = append(sources, source)
	} else {
		for _, allowed := range allowedSources {
			if allowed == corelib.CapabilitySourceClawHub || allowed == corelib.CapabilitySourceGitHub {
				sources = append(sources, allowed)
			}
		}
	}
	results := coreskill.DefaultHubClient().SearchMCPFiltered(ctx, query, sources)
	items := make([]any, 0, len(results))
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
	return items
}

func hubCenterMarketplaceBaseURL(ctx context.Context, centerStatus capabilityMarketCenterStatusProvider) (string, error) {
	if centerStatus == nil {
		return "", nil
	}
	status, err := centerStatus.Status(ctx)
	if err != nil {
		return "", err
	}
	baseURL := firstNonEmpty(status.ActiveBaseURL, status.BaseURL)
	if baseURL == "" && len(status.BaseURLs) > 0 {
		baseURL = status.BaseURLs[0]
	}
	return strings.TrimRight(strings.TrimSpace(baseURL), "/"), nil
}

func searchHubCenterSkillMarketplace(ctx context.Context, centerStatus capabilityMarketCenterStatusProvider, query string) ([]any, error) {
	baseURL, err := hubCenterMarketplaceBaseURL(ctx, centerStatus)
	if err != nil {
		return nil, err
	}
	if baseURL == "" {
		return []any{}, nil
	}
	// Call the HubCenter capability market API directly so admin search uses the same contract as MCP search.
	endpoint := baseURL + "/api/capability-market/search"
	if strings.TrimSpace(query) != "" {
		endpoint += "?q=" + url.QueryEscape(strings.TrimSpace(query))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New("hubcenter capability market returned status " + resp.Status)
	}
	var payload struct {
		Results []map[string]any `json:"results"`
		Items   []map[string]any `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	results := payload.Results
	if len(results) == 0 {
		results = payload.Items
	}
	items := make([]any, 0, len(results))
	for _, item := range results {
		id := firstNonEmpty(stringFromMap(item, "capability_id"), stringFromMap(item, "id"), stringFromMap(item, "slug"))
		name := firstNonEmpty(stringFromMap(item, "name"), stringFromMap(item, "display_name"), id)
		item["id"] = id
		item["capability_id"] = id
		item["name"] = name
		item["display_name"] = firstNonEmpty(stringFromMap(item, "display_name"), name)
		item["capability_type"] = corelib.CapabilityTypeSkill
		item["source"] = corelib.CapabilitySourceHubCenter
		if stringFromMap(item, "pricing") == "" {
			item["pricing"] = corelib.CapabilityPricingFree
		}
		items = append(items, item)
	}
	return items, nil
}

func stringFromMap(values map[string]any, key string) string {
	if values == nil {
		return ""
	}
	if value, ok := values[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func searchHubCenterMCPMarketplace(ctx context.Context, centerStatus capabilityMarketCenterStatusProvider, query string) ([]any, error) {
	baseURL, err := hubCenterMarketplaceBaseURL(ctx, centerStatus)
	if err != nil {
		return nil, err
	}
	if baseURL == "" {
		return []any{}, nil
	}
	endpoint := baseURL + "/api/capability-market/mcp"
	if strings.TrimSpace(query) != "" {
		endpoint += "?q=" + url.QueryEscape(strings.TrimSpace(query))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New("hubcenter capability market returned status " + resp.Status)
	}
	var payload struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	items := make([]any, 0, len(payload.Items))
	for _, item := range payload.Items {
		item["source"] = corelib.CapabilitySourceHubCenter
		item["capability_type"] = corelib.CapabilityTypeMCP
		items = append(items, item)
	}
	return items, nil
}

type hubCenterSkillMarketplaceEntry struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Version     string         `json:"version"`
	Author      string         `json:"author"`
	TrustLevel  string         `json:"trust_level"`
	Price       int64          `json:"price,omitempty"`
	UploaderID  string         `json:"uploader_id,omitempty"`
	Status      string         `json:"status,omitempty"`
	RequiredEnv []string       `json:"required_env,omitempty"`
	Permissions []string       `json:"permissions,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
	Manifest    map[string]any `json:"manifest,omitempty"`
}

type hubCenterMCPMarketplaceEntry struct {
	ID                 string                          `json:"id"`
	CapabilityType     string                          `json:"capability_type"`
	Publisher          string                          `json:"publisher"`
	CapabilityID       string                          `json:"capability_id"`
	DisplayName        string                          `json:"display_name"`
	Description        string                          `json:"description,omitempty"`
	Version            string                          `json:"version,omitempty"`
	VersionKey         string                          `json:"version_key,omitempty"`
	Pricing            json.RawMessage                 `json:"pricing,omitempty"`
	License            json.RawMessage                 `json:"license,omitempty"`
	MCP                corelib.MCPServerEntry          `json:"mcp"`
	SecretRequirements []adminMCPSecretRequirementSpec `json:"secret_requirements,omitempty"`
}

func fetchHubCenterMCPMarketplaceEntry(ctx context.Context, centerStatus capabilityMarketCenterStatusProvider, capabilityID string) (*hubCenterMCPMarketplaceEntry, error) {
	baseURL, err := hubCenterMarketplaceBaseURL(ctx, centerStatus)
	if err != nil {
		return nil, err
	}
	if baseURL == "" {
		return nil, errors.New("hubcenter capability market is not configured")
	}
	endpoint := baseURL + "/api/capability-market/mcp/" + url.PathEscape(strings.TrimSpace(capabilityID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New("hubcenter capability market returned status " + resp.Status)
	}
	var item hubCenterMCPMarketplaceEntry
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return nil, err
	}
	if strings.TrimSpace(item.CapabilityID) == "" {
		item.CapabilityID = firstNonEmpty(item.ID, item.MCP.ID, item.MCP.Name)
	}
	if strings.TrimSpace(item.DisplayName) == "" {
		item.DisplayName = firstNonEmpty(item.MCP.Name, item.CapabilityID)
	}
	return &item, nil
}

func capabilityApprovalDeps(deps ...any) (store.SystemSettingsRepository, capabilityMarketCenterStatusProvider) {
	var settings store.SystemSettingsRepository
	var centerStatus capabilityMarketCenterStatusProvider
	for _, dep := range deps {
		if dep == nil {
			continue
		}
		if v, ok := dep.(store.SystemSettingsRepository); ok {
			settings = v
		}
		if v, ok := dep.(capabilityMarketCenterStatusProvider); ok {
			centerStatus = v
		}
	}
	return settings, centerStatus
}

func fetchHubCenterSkillMarketplaceEntry(ctx context.Context, centerStatus capabilityMarketCenterStatusProvider, skillID string) (*hubCenterSkillMarketplaceEntry, error) {
	baseURL, err := hubCenterMarketplaceBaseURL(ctx, centerStatus)
	if err != nil {
		return nil, err
	}
	if baseURL == "" {
		return nil, errors.New("hubcenter capability market is not configured")
	}
	endpoint := baseURL + "/api/v1/skills/" + url.PathEscape(strings.TrimSpace(skillID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New("hubcenter skill capability market returned status " + resp.Status)
	}
	var item hubCenterSkillMarketplaceEntry
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return nil, err
	}
	if strings.TrimSpace(item.ID) == "" {
		item.ID = strings.TrimSpace(skillID)
	}
	if strings.TrimSpace(item.Name) == "" {
		item.Name = item.ID
	}
	return &item, nil
}

func importHubCenterSkillMarketplaceEntry(ctx context.Context, svc *capability.Service, centerStatus capabilityMarketCenterStatusProvider, skillID string) (*capability.CapabilitySummary, error) {
	baseURL, err := hubCenterMarketplaceBaseURL(ctx, centerStatus)
	if err != nil {
		return nil, err
	}
	item, err := fetchHubCenterSkillMarketplaceEntry(ctx, centerStatus, skillID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(item.Version) == "" {
		item.Version = "1.0.0"
	}
	publisher := firstNonEmpty(item.Author, item.UploaderID, "hubcenter")
	displayName := resolveEnterpriseSkillDisplayName(item.Name, item.ID)
	if displayName == "" {
		displayName = firstNonEmpty(humanizeCapabilityReference(item.ID), item.ID)
	}
	metadata := map[string]any{
		"skill_id":      item.ID,
		"hub_skill_id":  item.ID,
		"skill_name":    displayName,
		"display_name":  displayName,
		"name":          displayName,
		"hub_url":       baseURL,
		"skill_hub_url": baseURL,
		"origin_source": corelib.CapabilitySourceHubCenter,
		"trust_level":   item.TrustLevel,
	}
	if item.Price > 0 {
		metadata["pricing"] = corelib.CapabilityPricingPaid
	}
	manifest := map[string]any{
		"name":        displayName,
		"description": item.Description,
		"type":        corelib.CapabilityTypeSkill,
		"tags":        item.Tags,
	}
	origin := map[string]any{
		"source":        corelib.CapabilitySourceHubCenter,
		"capability_id": item.ID,
		"version":       item.Version,
	}
	pricing := map[string]any{"mode": corelib.CapabilityPricingFree}
	if item.Price > 0 {
		pricing = map[string]any{"mode": corelib.CapabilityPricingPaid, "credits": item.Price}
	}
	return svc.UpsertCapability(ctx, capability.UpsertCapabilityInput{
		CapabilityType:    corelib.CapabilityTypeSkill,
		Publisher:         publisher,
		CapabilityID:      item.ID,
		DisplayName:       displayName,
		Description:       item.Description,
		Source:            corelib.CapabilitySourceEnterpriseHub,
		ManagedBy:         "admin",
		Status:            "approved",
		RelationToOrigin:  "mirrored",
		OriginKey:         corelib.CapabilitySourceHubCenter + ":" + corelib.CapabilityTypeSkill + ":" + publisher + ":" + item.ID,
		OriginJSON:        jsonObjectString(origin),
		MetadataJSON:      jsonObjectString(metadata),
		Version:           item.Version,
		ManifestJSON:      jsonObjectString(manifest),
		TypeConfigJSON:    jsonObjectString(item),
		PricingJSON:       jsonObjectString(pricing),
		SetCurrentVersion: true,
	})
}

type hubCenterCredentialProvider interface {
	HubCenterCredentials(ctx context.Context) (string, string, error)
}

func hubCenterPurchaseCredentials(ctx context.Context, centerStatus capabilityMarketCenterStatusProvider) (string, string, error) {
	provider, ok := centerStatus.(hubCenterCredentialProvider)
	if !ok || provider == nil {
		return "", "", errors.New("hubcenter purchase requires the registered hub secret")
	}
	hubID, secret, err := provider.HubCenterCredentials(ctx)
	if err != nil {
		return "", "", err
	}
	hubID = strings.TrimSpace(hubID)
	secret = strings.TrimSpace(secret)
	if hubID == "" || secret == "" {
		return "", "", errors.New("hubcenter purchase requires the registered hub secret")
	}
	return hubID, secret, nil
}

func purchaseAndImportHubCenterSkillMarketplaceEntry(ctx context.Context, svc *capability.Service, settings store.SystemSettingsRepository, centerStatus capabilityMarketCenterStatusProvider, req capability.AcquisitionRequest) (*capability.CapabilitySummary, string, error) {
	baseURL, err := hubCenterMarketplaceBaseURL(ctx, centerStatus)
	if err != nil {
		return nil, "", err
	}
	if baseURL == "" {
		return nil, "", errors.New("hubcenter capability market is not configured")
	}
	adminEmail := hubMarketplaceAdminEmail(ctx, settings)
	if adminEmail == "" {
		return nil, "", errors.New("admin email is required for paid Skill purchase")
	}
	endpoint := baseURL + "/api/capability-market/capabilities/" + url.PathEscape(strings.TrimSpace(req.SourceCapabilityKey)) + "/download?email=" + url.QueryEscape(adminEmail)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", err
	}
	hubID, hubSecret, credErr := hubCenterPurchaseCredentials(ctx, centerStatus)
	if credErr != nil {
		return nil, "", credErr
	}
	httpReq.Header.Set("X-Hub-ID", hubID)
	httpReq.Header.Set("Authorization", "Bearer "+hubSecret)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", errors.New("hubcenter Skill purchase returned status " + resp.Status)
	}
	var purchase map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&purchase); err != nil {
		return nil, "", err
	}
	delete(purchase, "encrypted_data")
	purchase["admin_email"] = adminEmail
	purchase["source"] = corelib.CapabilitySourceHubCenter
	created, err := importHubCenterSkillMarketplaceEntry(ctx, svc, centerStatus, req.SourceCapabilityKey)
	if err != nil {
		return nil, "", err
	}
	return created, jsonObjectString(purchase), nil
}

func purchaseAndImportHubCenterMCPMarketplaceEntry(ctx context.Context, svc *capability.Service, settings store.SystemSettingsRepository, centerStatus capabilityMarketCenterStatusProvider, req capability.AcquisitionRequest) (*capability.CapabilitySummary, string, error) {
	baseURL, err := hubCenterMarketplaceBaseURL(ctx, centerStatus)
	if err != nil {
		return nil, "", err
	}
	if baseURL == "" {
		return nil, "", errors.New("hubcenter capability market is not configured")
	}
	status, _ := centerStatus.Status(ctx)
	adminEmail := hubMarketplaceAdminEmail(ctx, settings)
	if adminEmail == "" {
		return nil, "", errors.New("admin email is required for paid MCP purchase")
	}
	payload := map[string]any{
		"hub_id":      "",
		"admin_email": adminEmail,
		"request_id":  req.ID,
	}
	if status != nil {
		payload["hub_id"] = status.HubID
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, "", err
	}
	endpoint := baseURL + "/api/capability-market/mcp/" + url.PathEscape(strings.TrimSpace(req.SourceCapabilityKey)) + "/purchase"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return nil, "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", errors.New("hubcenter MCP purchase returned status " + resp.Status)
	}
	var purchase map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&purchase); err != nil {
		return nil, "", err
	}
	created, err := importHubCenterMCPMarketplaceEntry(ctx, svc, centerStatus, req.SourceCapabilityKey)
	if err != nil {
		return nil, "", err
	}
	return created, jsonObjectString(purchase), nil
}

func hubMarketplaceAdminEmail(ctx context.Context, settings store.SystemSettingsRepository) string {
	if settings == nil {
		return ""
	}
	raw, err := settings.Get(ctx, "admin_email")
	if err != nil {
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

func importHubCenterMCPMarketplaceEntry(ctx context.Context, svc *capability.Service, centerStatus capabilityMarketCenterStatusProvider, capabilityID string) (*capability.CapabilitySummary, error) {
	item, err := fetchHubCenterMCPMarketplaceEntry(ctx, centerStatus, capabilityID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(item.CapabilityID) == "" || strings.TrimSpace(item.DisplayName) == "" {
		return nil, errors.New("hubcenter MCP capability is missing capability_id/display_name")
	}
	if strings.TrimSpace(item.Version) == "" {
		item.Version = "1.0.0"
	}
	if strings.TrimSpace(item.Publisher) == "" {
		item.Publisher = "hubcenter"
	}
	metadata := map[string]any{
		"server_id":     firstNonEmpty(item.MCP.ID, item.CapabilityID),
		"name":          firstNonEmpty(item.MCP.Name, item.DisplayName),
		"endpoint_url":  strings.TrimSpace(item.MCP.EndpointURL),
		"auth_type":     firstNonEmpty(item.MCP.AuthType, "none"),
		"origin_source": corelib.CapabilitySourceHubCenter,
		"pricing":       corelib.CapabilityPricingFree,
	}
	if len(item.Pricing) > 0 {
		metadata["pricing"] = item.Pricing
	}
	if len(item.MCP.Headers) > 0 {
		metadata["headers"] = item.MCP.Headers
	}
	manifest := map[string]any{
		"name":        item.DisplayName,
		"description": item.Description,
		"type":        corelib.CapabilityTypeMCP,
	}
	origin := map[string]any{
		"source":        corelib.CapabilitySourceHubCenter,
		"capability_id": item.CapabilityID,
		"version_key":   item.VersionKey,
	}
	created, err := svc.UpsertCapability(ctx, capability.UpsertCapabilityInput{
		CapabilityType:    corelib.CapabilityTypeMCP,
		Publisher:         item.Publisher,
		CapabilityID:      item.CapabilityID,
		DisplayName:       item.DisplayName,
		Description:       item.Description,
		Source:            corelib.CapabilitySourceEnterpriseHub,
		ManagedBy:         "admin",
		Status:            "approved",
		RelationToOrigin:  "mirrored",
		OriginKey:         firstNonEmpty(item.VersionKey, corelib.CapabilitySourceHubCenter+":"+corelib.CapabilityTypeMCP+":"+item.Publisher+":"+item.CapabilityID),
		OriginJSON:        jsonObjectString(origin),
		MetadataJSON:      jsonObjectString(metadata),
		Version:           item.Version,
		ManifestJSON:      jsonObjectString(manifest),
		TypeConfigJSON:    jsonObjectString(item.MCP),
		PricingJSON:       rawJSONOrDefault(item.Pricing),
		LicenseJSON:       rawJSONOrDefault(item.License),
		SetCurrentVersion: true,
	})
	if err != nil {
		return nil, err
	}
	for _, spec := range item.SecretRequirements {
		if strings.TrimSpace(spec.Name) == "" {
			continue
		}
		required := true
		if spec.Required != nil {
			required = *spec.Required
		}
		if _, err := svc.UpsertMCPSecretRequirement(ctx, capability.MCPSecretRequirementInput{CapabilityRef: created.ID, VersionKey: created.CurrentVersionKey, Name: spec.Name, Label: spec.Label, Scope: spec.Scope, StoragePolicy: spec.StoragePolicy, Required: required, HelpURL: spec.HelpURL, MetadataJSON: rawJSONOrDefault(spec.Metadata)}); err != nil {
			return nil, err
		}
	}
	return created, nil
}

func importFreeExternalSkillCapability(ctx context.Context, svc *capability.Service, req capabilityInstallIntentRequest) (*capability.CapabilitySummary, error) {
	metadata := mapFromRawJSON(req.Metadata)
	metadata["origin_source"] = req.Source
	metadata["pricing"] = firstNonEmpty(req.Pricing, corelib.CapabilityPricingFree)
	metadata["skill_id"] = firstNonEmpty(stringFromAny(metadata["skill_id"]), stringFromAny(metadata["id"]), stringFromAny(metadata["capability_id"]), req.CapabilityID)
	if req.Source == corelib.CapabilitySourceGitHub {
		metadata["install_ref"] = firstNonEmpty(stringFromAny(metadata["install_ref"]), stringFromAny(metadata["InstallRef"]))
		metadata["repo_url"] = firstNonEmpty(stringFromAny(metadata["repo_url"]), stringFromAny(metadata["RepoURL"]))
		metadata["file_path"] = firstNonEmpty(stringFromAny(metadata["file_path"]), stringFromAny(metadata["FilePath"]))
	}
	capabilityID := firstNonEmpty(req.CapabilityID, stringFromAny(metadata["skill_id"]))
	if capabilityID == "" {
		return nil, errors.New("external skill capability_id is required")
	}
	displayName := resolveEnterpriseSkillDisplayName(
		req.DisplayName,
		stringFromAny(metadata["display_name"]),
		stringFromAny(metadata["skill_name"]),
		stringFromAny(metadata["name"]),
		capabilityID,
	)
	if displayName == "" {
		displayName = firstNonEmpty(humanizeCapabilityReference(capabilityID), capabilityID)
	}
	metadata["skill_id"] = firstNonEmpty(stringFromAny(metadata["skill_id"]), capabilityID)
	metadata["skill_name"] = displayName
	metadata["display_name"] = displayName
	metadata["name"] = firstNonEmpty(stringFromAny(metadata["name"]), displayName)
	description := firstNonEmpty(req.Description, stringFromAny(metadata["description"]), stringFromAny(metadata["summary"]))
	version := firstNonEmpty(req.Version, stringFromAny(metadata["version"]), "1.0.0")
	versionKey := req.Source + ":" + corelib.CapabilityTypeSkill + ":" + capabilityID + "@" + version
	origin := map[string]any{"source": req.Source, "capability_id": capabilityID, "version_key": versionKey}
	manifest := map[string]any{"name": displayName, "description": description, "type": corelib.CapabilityTypeSkill}
	return svc.UpsertCapability(ctx, capability.UpsertCapabilityInput{
		CapabilityType:    corelib.CapabilityTypeSkill,
		Publisher:         firstNonEmpty(stringFromAny(metadata["author"]), req.Source),
		CapabilityID:      capabilityID,
		DisplayName:       displayName,
		Description:       description,
		Source:            corelib.CapabilitySourceEnterpriseHub,
		ManagedBy:         "admin",
		Status:            "approved",
		RelationToOrigin:  "mirrored",
		OriginKey:         req.Source + ":" + corelib.CapabilityTypeSkill + ":" + capabilityID,
		OriginJSON:        jsonObjectString(origin),
		MetadataJSON:      jsonObjectString(metadata),
		Version:           version,
		VersionKey:        versionKey,
		ManifestJSON:      jsonObjectString(manifest),
		PricingJSON:       rawJSONOrDefault(req.Price),
		LicenseJSON:       rawJSONOrDefault(req.License),
		SetCurrentVersion: true,
	})
}

func importFreeHubCenterCapabilityForIntent(ctx context.Context, svc *capability.Service, centerStatus capabilityMarketCenterStatusProvider, req capabilityInstallIntentRequest) (*capability.CapabilitySummary, error) {
	if !strings.EqualFold(req.Pricing, corelib.CapabilityPricingFree) && strings.TrimSpace(req.Pricing) != "" {
		return nil, nil
	}
	if strings.EqualFold(req.CapabilityType, corelib.CapabilityTypeMCP) {
		return importHubCenterMCPMarketplaceEntry(ctx, svc, centerStatus, req.CapabilityID)
	}
	if strings.EqualFold(req.CapabilityType, corelib.CapabilityTypeSkill) {
		return importHubCenterSkillMarketplaceEntry(ctx, svc, centerStatus, req.CapabilityID)
	}
	return nil, nil
}
func AdminCapabilityImportIntentHandler(svc *capability.Service, settings store.SystemSettingsRepository, centerStatuses ...capabilityMarketCenterStatusProvider) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		settings = scopedSystemSettingsForTenant(RequestTenantID(r), settings)
		var req capabilityInstallIntentRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		normalizeCapabilityInstallIntentRequest(&req)
		if !corelib.AdminMarketplaceCanSearchSource(corelib.CapabilityMarketplaceHostHub, req.Source) {
			writeError(w, http.StatusForbidden, "SOURCE_NOT_ALLOWED", "source is not allowed for Hub capability market admin import")
			return
		}
		policy := corelib.DefaultCapabilityMarketPolicy()
		if settings != nil {
			if loaded, err := loadCapabilityMarketPolicy(r, settings); err == nil {
				policy = loaded
			}
		}
		adminSearchOnly := false
		policy.EnterpriseOnlySearch = &adminSearchOnly
		var enterpriseItem *capability.CapabilitySummary
		if item, err := findEnterpriseCapabilityForInstallIntent(ctx, svc, req); err == nil {
			enterpriseItem = item
		}
		decision := corelib.DecideCapabilityInstall(corelib.CapabilityInstallDecisionInput{
			Policy:             policy,
			Source:             req.Source,
			Pricing:            req.Pricing,
			ExistsInEnterprise: enterpriseItem != nil && strings.TrimSpace(enterpriseItem.ID) != "",
			ExternalInstallOK:  true,
			ExternalPurchaseOK: true,
		})
		if decision.Action == corelib.CapabilityInstallFromEnterpriseHub {
			writeJSON(w, http.StatusOK, map[string]any{"action": decision.Action, "reason": decision.Reason, "capability": enterpriseItem})
			return
		}
		if decision.Action == corelib.CapabilityInstallBlocked {
			writeJSON(w, http.StatusForbidden, map[string]any{"action": decision.Action, "reason": decision.Reason})
			return
		}
		kind := "import"
		if decision.Action == corelib.CapabilityInstallCreatePurchaseRequest {
			kind = "purchase"
		}
		if existing := findOpenAcquisitionRequest(ctx, svc, req, kind); existing != nil {
			writeJSON(w, http.StatusAccepted, map[string]any{"action": decision.Action, "reason": decision.Reason, "request_id": existing.ID})
			return
		}
		requestID, err := svc.CreateAcquisitionRequest(ctx, capability.AcquisitionRequestInput{
			RequesterUserID:     "admin",
			CapabilityType:      req.CapabilityType,
			Source:              req.Source,
			SourceCapabilityKey: req.CapabilityID,
			SourceVersionKey:    req.Version,
			RequestKind:         kind,
			Reason:              req.UserReason,
			PriceJSON:           rawJSONOrDefault(req.Price),
			LicenseJSON:         rawJSONOrDefault(req.License),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "ACQUISITION_REQUEST_FAILED", err.Error())
			return
		}
		if (decision.Action == corelib.CapabilityInstallCreateImportRequest || decision.Action == corelib.CapabilityInstallExternalDirect) && req.Source == corelib.CapabilitySourceHubCenter && strings.EqualFold(req.CapabilityType, corelib.CapabilityTypeMCP) {
			var centerStatus capabilityMarketCenterStatusProvider
			if len(centerStatuses) > 0 {
				centerStatus = centerStatuses[0]
			}
			created, err := importHubCenterMCPMarketplaceEntry(ctx, svc, centerStatus, req.CapabilityID)
			if err != nil {
				markAcquisitionImportFailed(ctx, svc, requestID, err)
				writeError(w, http.StatusBadGateway, "HUBCENTER_IMPORT_FAILED", err.Error())
				return
			}
			if err := svc.CompleteAcquisitionRequest(ctx, requestID, created.ID, jsonObjectString(map[string]any{"mode": "free_import", "source": corelib.CapabilitySourceHubCenter})); err != nil {
				writeError(w, acquisitionStatusCode(err), "ACQUISITION_COMPLETE_FAILED", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"action": decision.Action, "reason": decision.Reason, "request_id": requestID, "capability": created})
			return
		}
		if (decision.Action == corelib.CapabilityInstallCreateImportRequest || decision.Action == corelib.CapabilityInstallExternalDirect) && req.Source == corelib.CapabilitySourceHubCenter && strings.EqualFold(req.CapabilityType, corelib.CapabilityTypeSkill) {
			var centerStatus capabilityMarketCenterStatusProvider
			if len(centerStatuses) > 0 {
				centerStatus = centerStatuses[0]
			}
			created, err := importHubCenterSkillMarketplaceEntry(ctx, svc, centerStatus, req.CapabilityID)
			if err != nil {
				markAcquisitionImportFailed(ctx, svc, requestID, err)
				writeError(w, http.StatusBadGateway, "HUBCENTER_IMPORT_FAILED", err.Error())
				return
			}
			if err := svc.CompleteAcquisitionRequest(ctx, requestID, created.ID, jsonObjectString(map[string]any{"mode": "free_import", "source": corelib.CapabilitySourceHubCenter})); err != nil {
				writeError(w, acquisitionStatusCode(err), "ACQUISITION_COMPLETE_FAILED", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"action": decision.Action, "reason": decision.Reason, "request_id": requestID, "capability": created})
			return
		}
		if (decision.Action == corelib.CapabilityInstallCreateImportRequest || decision.Action == corelib.CapabilityInstallExternalDirect) && strings.EqualFold(req.CapabilityType, corelib.CapabilityTypeSkill) && (req.Source == corelib.CapabilitySourceClawHub || req.Source == corelib.CapabilitySourceGitHub) {
			created, err := importFreeExternalSkillCapability(ctx, svc, req)
			if err != nil {
				markAcquisitionImportFailed(ctx, svc, requestID, err)
				writeError(w, http.StatusBadGateway, "EXTERNAL_SKILL_IMPORT_FAILED", err.Error())
				return
			}
			if err := svc.CompleteAcquisitionRequest(ctx, requestID, created.ID, jsonObjectString(map[string]any{"mode": "free_import", "source": req.Source})); err != nil {
				writeError(w, acquisitionStatusCode(err), "ACQUISITION_COMPLETE_FAILED", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"action": decision.Action, "reason": decision.Reason, "request_id": requestID, "capability": created})
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"action": decision.Action, "reason": decision.Reason, "request_id": requestID})
	}
}

func enterpriseSkillPackageRoot(dataDir, tenantID string) string {
	tenantID = firstNonEmpty(tenantID, store.DefaultTenantID)
	return filepath.Join(dataDir, "capability-skill-packages", safeEnterpriseSkillFileName(tenantID, shortEnterpriseSkillDigest(tenantID)))
}

func enterpriseSkillSuitePackageRoot(dataDir, tenantID string) string {
	tenantID = firstNonEmpty(tenantID, store.DefaultTenantID)
	return filepath.Join(dataDir, "capability-skill-suites", safeEnterpriseSkillFileName(tenantID, shortEnterpriseSkillDigest(tenantID)))
}

func safeEnterpriseSkillPackageName(skillID, checksum string) string {
	return safeEnterpriseSkillFileName(skillID, shortEnterpriseSkillDigest(skillID), checksum)
}

func moveEnterpriseSkillPackageIntoPlace(tmpPath, finalPath, expectedChecksum string) error {
	if err := os.Rename(tmpPath, finalPath); err == nil {
		return nil
	}
	if _, statErr := os.Stat(finalPath); statErr == nil {
		if checksum, err := fileSHA256Hex(finalPath); err == nil && strings.EqualFold(checksum, strings.TrimSpace(expectedChecksum)) {
			return os.Remove(tmpPath)
		}
		if err := os.Remove(finalPath); err != nil {
			return err
		}
		return os.Rename(tmpPath, finalPath)
	}
	return os.Rename(tmpPath, finalPath)
}

func fileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func safeEnterpriseSkillFileName(parts ...string) string {
	text := strings.ToLower(strings.Join(parts, "-"))
	var b strings.Builder
	for _, r := range text {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else if r == ' ' || r == '/' || r == '\\' || r == ':' {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-._")
	if out == "" {
		return "skill"
	}
	return out
}

func shortEnterpriseSkillDigest(value string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(value)))
	return hex.EncodeToString(sum[:])[:12]
}

// readEnterpriseSkillPackageDisplayFields extracts only display name/description
// from a skill package zip without staging files or running portability preflight.
// Used by admin backfill where full validation would be too expensive / brittle.
func readEnterpriseSkillPackageDisplayFields(zipPath string) (name, description string, err error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", "", err
	}
	defer zr.Close()
	yamlID, yamlName, mdName := "", "", ""
	yamlDesc, mdDesc := "", ""
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.FileInfo().Mode()&os.ModeSymlink != 0 {
			continue
		}
		if !enterpriseSkillZipPathAllowed(f.Name) {
			continue
		}
		base := strings.ToLower(filepath.Base(f.Name))
		switch base {
		case "skill.yaml", "skill.yml", "skill.md":
		default:
			continue
		}
		// Prefer skill.md human titles; stop early once both sources are present.
		if mdName != "" && (yamlName != "" || yamlID != "") && base != "skill.md" {
			continue
		}
		maxBytes := maxSingleEnterpriseSkillFileBytes(base)
		if f.UncompressedSize64 > uint64(maxBytes) {
			continue
		}
		data, readErr := readEnterpriseSkillZipFile(f, maxBytes)
		if readErr != nil {
			continue
		}
		switch base {
		case "skill.yaml", "skill.yml":
			if yamlName != "" || yamlID != "" {
				continue
			}
			sf, parseErr := coreskill.ParseSkillDefinitionFile(data, "yaml")
			if parseErr != nil || sf == nil {
				continue
			}
			yamlID = firstNonEmpty(strings.TrimSpace(sf.ID), strings.TrimSpace(sf.Name))
			yamlName = firstNonEmpty(strings.TrimSpace(sf.Name), strings.TrimSpace(sf.ID))
			yamlDesc = strings.TrimSpace(sf.Description)
		case "skill.md":
			if mdName != "" {
				continue
			}
			entry, parseErr := coreskill.ParseMarkdownSkill(string(data), coreskill.MarkdownSkillOptions{
				NameFallback:        firstNonEmpty(yamlName, yamlID),
				DescriptionFallback: yamlDesc,
				Source:              "enterprise_hub",
			})
			if parseErr != nil || entry == nil {
				continue
			}
			mdName = strings.TrimSpace(entry.Name)
			mdDesc = strings.TrimSpace(entry.Description)
		}
		if mdName != "" && (yamlName != "" || yamlID != "") {
			break
		}
	}
	name = resolveEnterpriseSkillDisplayName(mdName, yamlName, yamlID)
	if name == "" {
		return "", "", errors.New("skill package has no display name fields")
	}
	description = firstNonEmpty(mdDesc, yamlDesc)
	return name, description, nil
}

func readEnterpriseSkillPackageMeta(zipPath string) (*enterpriseSkillPackageMeta, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	stagingDir, err := os.MkdirTemp("", "enterprise-skill-preflight-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stagingDir)
	meta := &enterpriseSkillPackageMeta{Files: map[string]string{}, Version: "1.0.0"}
	exportedBytes := 0
	foundYAML := false
	foundMarkdown := false
	yamlID := ""
	yamlName := ""
	mdName := ""
	mdDescription := ""
	for _, f := range zr.File {
		if f.FileInfo().Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("skill package contains symlink %s", f.Name)
		}
		if !enterpriseSkillZipPathAllowed(f.Name) {
			return nil, fmt.Errorf("skill package contains unsafe path %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			continue
		}
		name := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(f.Name)), "./")
		base := strings.ToLower(filepath.Base(name))
		isManifest := base == "skill_package_manifest.json"
		isYAMLDefinition := base == "skill.yaml" || base == "skill.yml"
		isMarkdownDefinition := base == "skill.md"
		isDefinition := isYAMLDefinition || isMarkdownDefinition
		isExportable := enterpriseSkillFileExportable(name, int(f.UncompressedSize64))
		maxBytes := maxSingleEnterpriseSkillFileBytes(name)
		if f.UncompressedSize64 > uint64(maxBytes) {
			return nil, fmt.Errorf("skill package file %s exceeds %d bytes", name, maxBytes)
		}
		data, err := readEnterpriseSkillZipFile(f, maxBytes)
		if err != nil {
			return nil, fmt.Errorf("read skill package file %s: %w", name, err)
		}
		if err := writeEnterpriseSkillStagingFile(stagingDir, name, data); err != nil {
			return nil, err
		}
		if !isManifest && !isDefinition && !isExportable {
			continue
		}
		switch base {
		case "skill_package_manifest.json":
			meta.Manifest = string(data)
		case "skill.yaml", "skill.yml":
			sf, err := coreskill.ParseSkillDefinitionFile(data, "yaml")
			if err != nil {
				return nil, fmt.Errorf("invalid %s: %w", name, err)
			}
			if sf == nil {
				return nil, fmt.Errorf("invalid %s", name)
			}
			if strings.TrimSpace(sf.Name) == "" && strings.TrimSpace(sf.ID) == "" {
				return nil, fmt.Errorf("%s must declare name or id", name)
			}
			foundYAML = true
			yamlID = firstNonEmpty(strings.TrimSpace(sf.ID), strings.TrimSpace(sf.Name))
			yamlName = firstNonEmpty(strings.TrimSpace(sf.Name), strings.TrimSpace(sf.ID))
			meta.Description = firstNonEmpty(meta.Description, sf.Description)
			if v := strings.TrimSpace(sf.Version); v != "" {
				meta.Version = v
			}
			meta.Triggers = append([]string(nil), sf.Triggers...)
			for _, step := range sf.Steps {
				onError := step.OnError
				if onError == "" && step.ContinueOnErr {
					onError = "continue"
				}
				meta.Steps = append(meta.Steps, corelib.NLSkillStep{Action: step.Action, Params: step.Params, OnError: onError, Name: step.Name, Condition: step.Condition})
			}
		case "skill.md":
			// Prefer human-readable title from SKILL.md frontmatter / first heading.
			entry, err := coreskill.ParseMarkdownSkill(string(data), coreskill.MarkdownSkillOptions{
				NameFallback:        firstNonEmpty(yamlName, yamlID),
				DescriptionFallback: meta.Description,
				Source:              "enterprise_hub",
			})
			if err != nil {
				// Non-fatal when YAML already provides a definition.
				if !foundYAML {
					return nil, fmt.Errorf("invalid %s: %w", name, err)
				}
				break
			}
			foundMarkdown = true
			mdName = strings.TrimSpace(entry.Name)
			mdDescription = strings.TrimSpace(entry.Description)
			meta.Description = firstNonEmpty(meta.Description, mdDescription)
			if len(meta.Triggers) == 0 && len(entry.Triggers) > 0 {
				meta.Triggers = append([]string(nil), entry.Triggers...)
			}
		}
		if !isManifest && enterpriseSkillFileExportable(name, len(data)) {
			exportedBytes += len(data)
			if exportedBytes > enterpriseSkillPackageExportMaxBytes {
				return nil, fmt.Errorf("skill package exportable files exceed %d bytes", enterpriseSkillPackageExportMaxBytes)
			}
			meta.Files[name] = base64.StdEncoding.EncodeToString(data)
		}
	}
	if !foundYAML {
		return nil, errors.New("skill package must contain a valid skill.yaml or skill.yml")
	}
	// Stable machine id prefers yaml id/name; display name prefers human SKILL.md title.
	_ = foundMarkdown
	meta.SkillID = sanitizeEnterpriseSkillID(firstNonEmpty(yamlID, yamlName, mdName))
	meta.Name = resolveEnterpriseSkillDisplayName(mdName, yamlName, meta.SkillID)
	if strings.TrimSpace(meta.Description) == "" {
		meta.Description = firstNonEmpty(mdDescription)
	}
	if strings.TrimSpace(meta.Name) == "" {
		meta.Name = firstNonEmpty(humanizeCapabilityReference(meta.SkillID), meta.SkillID)
	}
	if len(meta.Files) == 0 {
		return nil, errors.New("skill package has no exportable skill files")
	}
	if err := validateEnterpriseSkillPackagePreflight(stagingDir); err != nil {
		return nil, err
	}
	return meta, nil
}

func resolveEnterpriseSkillDisplayName(candidates ...string) string {
	var fallback string
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if fallback == "" {
			fallback = candidate
		}
		if capabilityReferenceName(candidate) || looksLikeTechnicalSkillSlug(candidate) {
			continue
		}
		return candidate
	}
	if fallback == "" {
		return ""
	}
	if human := humanizeCapabilityReference(fallback); human != "" {
		return human
	}
	return fallback
}

func sanitizeEnterpriseSkillID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "skill"
	}
	if capabilityReferenceName(value) {
		if idx := strings.LastIndex(value, ":"); idx >= 0 {
			value = value[idx+1:]
		}
		if idx := strings.Index(value, "@"); idx >= 0 {
			value = value[:idx]
		}
	}
	return safeEnterpriseSkillFileName(value)
}

func writeEnterpriseSkillStagingFile(root, name string, data []byte) error {
	target := filepath.Join(root, filepath.FromSlash(name))
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(rootAbs, targetAbs)
	if err != nil {
		return err
	}
	if rel == "." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || rel == ".." {
		return fmt.Errorf("skill package contains unsafe path %s", name)
	}
	if err := os.MkdirAll(filepath.Dir(targetAbs), 0o755); err != nil {
		return err
	}
	return os.WriteFile(targetAbs, data, 0o644)
}

func validateEnterpriseSkillPackagePreflight(skillDir string) error {
	report, err := coreskill.ValidateSkillPortability(skillDir)
	if err != nil {
		return fmt.Errorf("skill package preflight failed: %w", err)
	}
	entry, err := loadEnterpriseSkillPackageEntryForPreflight(skillDir)
	if err != nil {
		return fmt.Errorf("skill package preflight failed: %w", err)
	}
	preflight := &coreskill.UploadPreflightResult{SkillDir: skillDir, Report: report}
	if report != nil {
		preflight.SkillName = report.SkillName
		for _, issue := range report.Issues {
			switch issue.Category {
			case "hardcoded_path", "missing_basedir":
				preflight.BlockingPaths = append(preflight.BlockingPaths, coreskill.PortabilityPathIssue{
					Path:       issue.Message,
					File:       issue.File,
					Suggestion: issue.Suggestion,
				})
			case "missing_platforms", "incomplete_metadata":
				preflight.Warnings = append(preflight.Warnings, fmt.Sprintf("[%s] %s", issue.Category, issue.Message))
			default:
				if issue.Severity == coreskill.SeverityWarning || issue.Severity == coreskill.SeverityInfo {
					preflight.Warnings = append(preflight.Warnings, fmt.Sprintf("[%s] %s", issue.Category, issue.Message))
				}
			}
		}
	}
	if entry != nil {
		preflight.MissingFiles = coreskill.CollectMissingPackageFileReferences(entry)
	}
	if !preflight.Portable() {
		return fmt.Errorf("%s", coreskill.FormatUploadPreflight(preflight))
	}
	return nil
}

func loadEnterpriseSkillPackageEntryForPreflight(skillDir string) (*corelib.NLSkillEntry, error) {
	for _, name := range []string{"skill.yaml", "skill.yml"} {
		path := filepath.Join(skillDir, name)
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		sf, err := coreskill.ParseSkillDefinitionFile(data, strings.TrimPrefix(filepath.Ext(name), "."))
		if err != nil {
			return nil, err
		}
		entry := &corelib.NLSkillEntry{
			Name:                    strings.TrimSpace(sf.Name),
			Description:             sf.Description,
			Triggers:                append([]string(nil), sf.Triggers...),
			SkillDir:                skillDir,
			Steps:                   enterpriseSkillYAMLStepsForPreflight(sf.Steps),
			Params:                  enterpriseSkillYAMLParamsForPreflight(sf.Params),
			RequiredCredentialFiles: append([]string(nil), sf.RequiredCredentialFiles...),
			Pipeline:                enterpriseSkillYAMLPipelineForPreflight(sf.Pipeline),
		}
		return entry, nil
	}
	return nil, errors.New("skill package must contain skill.yaml or skill.yml")
}

func enterpriseSkillYAMLStepsForPreflight(steps []coreskill.SkillYAMLStep) []corelib.NLSkillStep {
	out := make([]corelib.NLSkillStep, 0, len(steps))
	for _, step := range steps {
		params := step.Params
		if params == nil {
			params = map[string]interface{}{}
		}
		out = append(out, corelib.NLSkillStep{
			Action:    step.Action,
			Params:    params,
			OnError:   firstNonEmpty(step.OnError, "stop"),
			Name:      step.Name,
			Condition: step.Condition,
			When:      step.When,
			Label:     step.Label,
			Capture:   step.Capture,
		})
	}
	return out
}

func enterpriseSkillYAMLParamsForPreflight(params []coreskill.SkillYAMLParam) []corelib.NLSkillParam {
	out := make([]corelib.NLSkillParam, 0, len(params))
	for _, param := range params {
		out = append(out, corelib.NLSkillParam{
			Name:        param.Name,
			Description: param.Description,
			Aliases:     append([]string(nil), param.Aliases...),
			CLIFlag:     param.CLIFlag,
			Default:     param.Default,
			Required:    param.Required,
		})
	}
	return out
}

func enterpriseSkillYAMLPipelineForPreflight(steps []coreskill.SkillYAMLPipelineStep) []corelib.SkillPipelineStep {
	out := make([]corelib.SkillPipelineStep, 0, len(steps))
	for _, step := range steps {
		out = append(out, corelib.SkillPipelineStep{
			Skill:              step.Skill,
			Params:             step.Params,
			Checkpoint:         step.Checkpoint,
			CheckpointMessage:  step.CheckpointMessage,
			ContinueOnFail:     step.ContinueOnFail,
			TimeImpactOnReject: step.TimeImpactOnReject,
		})
	}
	return out
}

func enterpriseSkillZipPathAllowed(name string) bool {
	name = filepath.ToSlash(strings.TrimSpace(name))
	if name == "" || strings.Contains(name, "\x00") {
		return false
	}
	// Absolute / drive-letter / UNC-style paths are never package-relative.
	if strings.HasPrefix(name, "/") || strings.Contains(name, ":") {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(name))
	// filepath.Clean("..") => ".." (no "../" prefix) — must reject explicitly.
	if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return false
	}
	for _, part := range strings.Split(clean, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// normalizeEnterpriseSkillZipEntryName returns a cleaned package-relative path
// (forward slashes, no "." segments) or empty if the name is not allowed.
func normalizeEnterpriseSkillZipEntryName(name string) string {
	name = filepath.ToSlash(strings.TrimSpace(name))
	if !enterpriseSkillZipPathAllowed(name) {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(name))
}

func readEnterpriseSkillZipFile(f *zip.File, max int64) ([]byte, error) {
	if max <= 0 {
		max = 256 << 10
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("file too large")
	}
	return data, nil
}

func maxSingleEnterpriseSkillFileBytes(name string) int64 {
	if strings.EqualFold(filepath.Base(name), "skill_package_manifest.json") {
		return 1 << 20
	}
	return enterpriseSkillUploadMaxBytes
}

func enterpriseSkillFileExportable(name string, size int) bool {
	if size <= 0 || size > enterpriseSkillUploadMaxBytes {
		return false
	}
	if enterpriseSkillPathHasRuntimeArtifact(name) {
		return false
	}
	return true
}

func enterpriseSkillPathHasRuntimeArtifact(name string) bool {
	return coreskill.SkillPackagePathHasRuntimeArtifact(name)
}

func enterpriseHubPublicBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); forwarded != "" {
		scheme = forwarded
	}
	host := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0])
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func AdminCapabilityMarketPolicyGetHandler(settings store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		settings = scopedSystemSettingsForTenant(RequestTenantID(r), settings)
		policy, err := loadCapabilityMarketPolicy(r, settings)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_MARKET_POLICY_GET_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"policy": policy})
	}
}

func AdminCapabilityMarketPolicyUpdateHandler(settings store.SystemSettingsRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		settings = scopedSystemSettingsForTenant(RequestTenantID(r), settings)
		if settings == nil {
			writeError(w, http.StatusInternalServerError, "SETTINGS_UNAVAILABLE", "system settings repository is unavailable")
			return
		}
		var req struct {
			Policy *corelib.CapabilityMarketPolicy `json:"policy"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		if req.Policy == nil {
			writeError(w, http.StatusBadRequest, "INVALID_POLICY", "policy is required")
			return
		}
		policy := req.Policy.WithDefaults()
		data, err := json.Marshal(policy)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_MARKET_POLICY_ENCODE_FAILED", err.Error())
			return
		}
		if err := settings.Set(r.Context(), capabilityMarketPolicySettingKey, string(data)); err != nil {
			writeError(w, http.StatusInternalServerError, "CAPABILITY_MARKET_POLICY_SAVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"policy": policy})
	}
}

func MCPSecretRequirementsHandler(svc *capability.Service, identityOpt ...viewerAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := marketplaceRequestContext(r, identityOpt...)
		items, err := svc.ListMCPSecretRequirements(ctx, r.PathValue("id"), r.URL.Query().Get("version_key"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_SECRET_REQUIREMENTS_LIST_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func MCPHubSecretsHandler(identity viewerAuthenticator, svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		items, err := svc.ListMCPHubSecrets(ctx, principal.UserID, r.URL.Query().Get("mcp_server_id"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_HUB_SECRETS_LIST_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func MCPHubSecretUpsertHandler(identity viewerAuthenticator, svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		var req struct {
			MCPServerID     string          `json:"mcp_server_id"`
			RequirementName string          `json:"requirement_name"`
			SecretValue     string          `json:"secret_value"`
			Metadata        json.RawMessage `json:"metadata,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		item, err := svc.UpsertMCPHubSecret(ctx, capability.MCPHubSecretInput{UserID: principal.UserID, MCPServerID: req.MCPServerID, RequirementName: req.RequirementName, SecretValue: req.SecretValue, MetadataJSON: rawJSONOrDefault(req.Metadata)})
		if err != nil {
			writeError(w, http.StatusBadRequest, "MCP_HUB_SECRET_SAVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, item)
	}
}

func MCPSecretBindingsHandler(identity viewerAuthenticator, svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		items, err := svc.ListMCPSecretBindings(ctx, principal.UserID, r.URL.Query().Get("mcp_server_id"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_SECRET_BINDINGS_LIST_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	}
}

func MCPSecretBindingUpsertHandler(identity viewerAuthenticator, svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, err := authenticateMarketplaceViewer(r, identity)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
			return
		}
		ctx := capability.WithTenant(r.Context(), principal.TenantID)
		var req struct {
			MCPServerID     string `json:"mcp_server_id"`
			RequirementName string `json:"requirement_name"`
			Storage         string `json:"storage"`
			HubSecretRef    string `json:"hub_secret_ref,omitempty"`
			LocalSecretRef  string `json:"local_secret_ref,omitempty"`
			Status          string `json:"status,omitempty"`
			LastVerifiedAt  string `json:"last_verified_at,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		item, err := svc.UpsertMCPSecretBinding(ctx, capability.MCPSecretBindingInput{UserID: principal.UserID, MCPServerID: req.MCPServerID, RequirementName: req.RequirementName, Storage: req.Storage, HubSecretRef: req.HubSecretRef, LocalSecretRef: req.LocalSecretRef, Status: req.Status, LastVerifiedAt: req.LastVerifiedAt})
		if err != nil {
			writeError(w, http.StatusBadRequest, "MCP_SECRET_BINDING_SAVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, item)
	}
}

func AdminMCPSecretRequirementUpsertHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := capabilityAdminContext(r)
		var req struct {
			CapabilityRef string          `json:"capability_ref"`
			VersionKey    string          `json:"version_key"`
			Name          string          `json:"name"`
			Label         string          `json:"label,omitempty"`
			Scope         string          `json:"scope,omitempty"`
			StoragePolicy string          `json:"storage_policy,omitempty"`
			Required      *bool           `json:"required,omitempty"`
			HelpURL       string          `json:"help_url,omitempty"`
			Metadata      json.RawMessage `json:"metadata,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		if strings.TrimSpace(req.CapabilityRef) == "" || strings.TrimSpace(req.Name) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_SECRET_REQUIREMENT", "capability_ref and name are required")
			return
		}
		required := true
		if req.Required != nil {
			required = *req.Required
		}
		id, err := svc.UpsertMCPSecretRequirement(ctx, capability.MCPSecretRequirementInput{CapabilityRef: req.CapabilityRef, VersionKey: req.VersionKey, Name: req.Name, Label: req.Label, Scope: req.Scope, StoragePolicy: req.StoragePolicy, Required: required, HelpURL: req.HelpURL, MetadataJSON: rawJSONOrDefault(req.Metadata)})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "MCP_SECRET_REQUIREMENT_SAVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"id": id})
	}
}

type marketplaceViewerPrincipal struct {
	TenantID string
	UserID   string
	Email    string
}

type viewerAuthenticator interface {
	AuthenticateViewer(ctx context.Context, rawToken string) (*auth.ViewerPrincipal, error)
}

func authenticateMarketplaceViewer(r *http.Request, identity viewerAuthenticator) (*marketplaceViewerPrincipal, error) {
	if identity == nil {
		return nil, auth.ErrInvalidUserCredentials
	}
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return nil, auth.ErrInvalidUserCredentials
	}
	principal, err := identity.AuthenticateViewer(r.Context(), strings.TrimSpace(authz[7:]))
	if err != nil {
		return nil, err
	}
	return &marketplaceViewerPrincipal{TenantID: principal.TenantID, UserID: principal.UserID, Email: principal.Email}, nil
}

func capabilityTenantIDFromRequest(r *http.Request, identityOpt ...viewerAuthenticator) string {
	if r == nil {
		return store.DefaultTenantID
	}
	if len(identityOpt) > 0 && identityOpt[0] != nil {
		if principal, err := authenticateMarketplaceViewer(r, identityOpt[0]); err == nil {
			if tenantID := strings.TrimSpace(principal.TenantID); tenantID != "" {
				return tenantID
			}
		}
	}
	if tenantID := strings.TrimSpace(r.Header.Get("X-Tenant-ID")); tenantID != "" {
		return tenantID
	}
	return RequestTenantID(r)
}

func marketplaceRequestContext(r *http.Request, identityOpt ...viewerAuthenticator) context.Context {
	return capability.WithTenant(r.Context(), capabilityTenantIDFromRequest(r, identityOpt...))
}

func capabilityAdminContext(r *http.Request) context.Context {
	return capability.WithTenant(r.Context(), capabilityTenantIDFromRequest(r))
}

func loadCapabilityMarketPolicy(r *http.Request, settings store.SystemSettingsRepository) (corelib.CapabilityMarketPolicy, error) {
	policy := corelib.DefaultCapabilityMarketPolicy()
	if settings == nil {
		return policy, nil
	}
	raw, err := settings.Get(r.Context(), capabilityMarketPolicySettingKey)
	if err != nil {
		return policy, err
	}
	if strings.TrimSpace(raw) == "" {
		return policy, nil
	}
	if err := json.Unmarshal([]byte(raw), &policy); err != nil {
		return policy, err
	}
	return policy.WithDefaults(), nil
}

func mapFromRawJSON(raw json.RawMessage) map[string]any {
	out := map[string]any{}
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "" || string(raw) == "null" {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]any{}
	}
	return out
}

func stringFromAny(value any) string {
	s, _ := value.(string)
	return strings.TrimSpace(s)
}

func anyMapFromMap(values map[string]any, keys ...string) map[string]any {
	for _, key := range keys {
		if value, ok := values[key].(map[string]any); ok {
			return value
		}
	}
	return nil
}

func anySliceFromMap(values map[string]any, key string) []any {
	if values == nil {
		return nil
	}
	out, _ := values[key].([]any)
	return out
}

func firstEnterpriseMaclawAppPresent(values map[string]any, keys ...string) any {
	for _, key := range keys {
		if values == nil {
			return nil
		}
		if value, ok := values[key]; ok && value != nil {
			return value
		}
	}
	return nil
}

func enterpriseMaclawAppFirstString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := stringFromAny(firstEnterpriseMaclawAppPresent(values, key)); value != "" {
			return value
		}
	}
	return ""
}

func enterpriseMaclawAppFirstBool(values map[string]any, keys ...string) (bool, bool) {
	for _, key := range keys {
		value := firstEnterpriseMaclawAppPresent(values, key)
		switch typed := value.(type) {
		case bool:
			return typed, true
		case string:
			switch strings.ToLower(strings.TrimSpace(typed)) {
			case "true", "1", "yes", "y":
				return true, true
			case "false", "0", "no", "n":
				return false, true
			}
		case float64:
			return typed != 0, true
		case int:
			return typed != 0, true
		}
	}
	return false, false
}

func enterpriseMaclawAppFirstNumber(values map[string]any, keys ...string) (any, bool) {
	for _, key := range keys {
		value := firstEnterpriseMaclawAppPresent(values, key)
		switch typed := value.(type) {
		case float64:
			return typed, true
		case int:
			return typed, true
		case int64:
			return typed, true
		case json.Number:
			if parsed, err := typed.Int64(); err == nil {
				return parsed, true
			}
			if parsed, err := typed.Float64(); err == nil {
				return parsed, true
			}
		}
	}
	return nil, false
}

func enterpriseMaclawAppStringList(value any) []string {
	switch typed := value.(type) {
	case []string:
		return compactStringList(typed)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if value := stringFromAny(item); value != "" {
				out = append(out, value)
			}
		}
		return compactStringList(out)
	default:
		return nil
	}
}

func canonicalJSONSHA256(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode canonical json: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func compactMetadata(values map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range values {
		switch typed := value.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				out[key] = strings.TrimSpace(typed)
			}
		case nil:
		case []map[string]any:
			if len(typed) > 0 {
				out[key] = typed
			}
		case []any:
			if len(typed) > 0 {
				out[key] = typed
			}
		case map[string]any:
			if len(typed) > 0 {
				out[key] = typed
			}
		default:
			out[key] = value
		}
	}
	return out
}

func rawJSONOrDefault(raw json.RawMessage) string {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "" || string(raw) == "null" {
		return "{}"
	}
	return string(raw)
}

func jsonObjectString(v any) string {
	data, err := json.Marshal(v)
	if err != nil || len(data) == 0 || string(data) == "null" {
		return "{}"
	}
	return string(data)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// AdminMCPTestConnectionHandler probes an arbitrary MCP endpoint to verify
// connectivity and list available tools. Used by the capability market MCP
// JSON editor's "Test Connection" button.
func AdminMCPTestConnectionHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			EndpointURL string            `json:"endpoint_url"`
			AuthType    string            `json:"auth_type"`
			AuthSecret  string            `json:"auth_secret"`
			Headers     map[string]string `json:"headers"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "message": "invalid request body"})
			return
		}
		if strings.TrimSpace(req.EndpointURL) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"success": false, "message": "endpoint_url is required"})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		endpoint := strings.TrimRight(strings.TrimSpace(req.EndpointURL), "/")

		// Step 1: Try MCP initialize handshake (non-fatal if unsupported).
		initBody, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "initialize",
			"params": map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{},
				"clientInfo":      map[string]any{"name": "maclaw-hub", "version": "1.0.0"},
			},
		})
		var sessionID string
		if initReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(initBody))); err == nil {
			initReq.Header.Set("Content-Type", "application/json")
			initReq.Header.Set("Accept", "application/json, text/event-stream")
			applyMCPTestAuth(initReq, req.AuthType, req.AuthSecret, req.Headers)
			if resp, err := http.DefaultClient.Do(initReq); err == nil {
				if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
					sessionID = sid
				}
				resp.Body.Close()
			}
		}

		// Step 2: Call tools/list.
		toolsBody, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{},
		})
		toolsReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(toolsBody)))
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "message": "failed to create request"})
			return
		}
		toolsReq.Header.Set("Content-Type", "application/json")
		toolsReq.Header.Set("Accept", "application/json, text/event-stream")
		applyMCPTestAuth(toolsReq, req.AuthType, req.AuthSecret, req.Headers)
		if sessionID != "" {
			toolsReq.Header.Set("Mcp-Session-Id", sessionID)
		}

		start := time.Now()
		resp, err := http.DefaultClient.Do(toolsReq)
		latency := time.Since(start).Milliseconds()

		if err != nil {
			msg := err.Error()
			if ctx.Err() == context.DeadlineExceeded {
				msg = "connection timed out (15s)"
			}
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "message": msg, "latency_ms": latency})
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "message": "HTTP " + resp.Status, "latency_ms": latency})
			return
		}

		var rpcResp struct {
			Result struct {
				Tools []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "connected but could not parse tool list", "latency_ms": latency})
			return
		}

		tools := make([]map[string]string, 0, len(rpcResp.Result.Tools))
		for _, t := range rpcResp.Result.Tools {
			tools = append(tools, map[string]string{"name": t.Name, "description": t.Description})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success":    true,
			"message":    "connected",
			"tools":      tools,
			"latency_ms": latency,
		})
	}
}

func applyMCPTestAuth(req *http.Request, authType, authSecret string, headers map[string]string) {
	for k, v := range headers {
		if k != "" && v != "" && strings.ToLower(k) != "content-type" && strings.ToLower(k) != "accept" {
			req.Header.Set(k, v)
		}
	}
	if authSecret == "" {
		return
	}
	switch authType {
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+authSecret)
	case "api_key":
		req.Header.Set("X-API-Key", authSecret)
	}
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
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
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
