package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/plugincatalog"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/skillmarket"
)

// PluginCatalogHandlers serves the plugin category. It does not compile a plugin.
type PluginCatalogHandlers struct {
	svc  *plugincatalog.Service
	auth *skillmarket.AuthService
}

// NewPluginCatalogHandlers binds the catalog to the skill-market ledger and session check.
func NewPluginCatalogHandlers(db *sql.DB, credits *skillmarket.CreditsService, auth *skillmarket.AuthService) *PluginCatalogHandlers {
	return &PluginCatalogHandlers{svc: plugincatalog.NewService(db, credits), auth: auth}
}

func (h *PluginCatalogHandlers) list(w http.ResponseWriter, r *http.Request) {
	buyerID := ""
	if token := extractSessionToken(r); token != "" {
		sess, err := h.session(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "PLUGIN_AUTH", err.Error())
			return
		}
		buyerID = sess.UserID
	}
	items, err := h.svc.List(r.Context(), buyerID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "PLUGIN_LIST", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *PluginCatalogHandlers) submit(w http.ResponseWriter, r *http.Request) {
	sess, err := h.session(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "PLUGIN_AUTH", err.Error())
		return
	}
	pkg, _, err := readPluginPackage(w, r)
	if err != nil {
		writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
		return
	}
	pkg.SubmitterUserID = sess.UserID
	sub, err := h.svc.Submit(r.Context(), pkg)
	if err != nil {
		writeError(w, http.StatusBadRequest, "PLUGIN_SUBMIT", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (h *PluginCatalogHandlers) download(w http.ResponseWriter, r *http.Request) {
	sess, err := h.session(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "PLUGIN_AUTH", err.Error())
		return
	}
	pkg, err := h.svc.Download(r.Context(), sess.UserID, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "PLUGIN_DOWNLOAD", "not found")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Maclaw-Package-Sha256", pkg.SHA256)
	w.Header().Set("X-Maclaw-Package-Signature", compactPluginHeader(pkg.Signature))
	w.Header().Set("X-Maclaw-Approved-Permissions", compactPluginHeader(pkg.ApprovedPermissions))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pkg.Zip)
}

func compactPluginHeader(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[") {
		var buf bytes.Buffer
		if err := json.Compact(&buf, []byte(value)); err == nil {
			return buf.String()
		}
	}
	return strings.ReplaceAll(value, "\n", "")
}

func (h *PluginCatalogHandlers) purchase(w http.ResponseWriter, r *http.Request) {
	sess, err := h.session(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "PLUGIN_AUTH", err.Error())
		return
	}
	result, err := h.svc.Purchase(r.Context(), sess.UserID, sess.Email, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, skillmarket.ErrInsufficientCredits) || strings.Contains(err.Error(), "insufficient") {
			writeError(w, http.StatusPaymentRequired, "PLUGIN_PURCHASE", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "PLUGIN_PURCHASE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *PluginCatalogHandlers) adminListSubmissions(w http.ResponseWriter, r *http.Request) {
	items, err := h.svc.ListSubmissions(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "PLUGIN_SUBMISSIONS", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *PluginCatalogHandlers) adminReview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action      string   `json:"action"`
		Reason      string   `json:"reason"`
		Permissions []string `json:"approved_permissions"`
	}
	if err := decodeLimitedJSON(w, r, &in, defaultJSONBodyLimit); err != nil {
		writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
		return
	}
	sub, err := h.svc.Review(r.Context(), r.PathValue("id"), in.Action, in.Reason, in.Permissions)
	if err != nil {
		writeError(w, http.StatusBadRequest, "PLUGIN_REVIEW", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (h *PluginCatalogHandlers) adminSave(w http.ResponseWriter, r *http.Request) {
	pkg, approved, err := readPluginPackage(w, r)
	if err != nil {
		writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
		return
	}
	item, err := h.svc.SaveCatalog(r.Context(), pkg, approved)
	if err != nil {
		writeError(w, http.StatusBadRequest, "PLUGIN_CATALOG", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (h *PluginCatalogHandlers) adminList(w http.ResponseWriter, r *http.Request) {
	items, err := h.svc.AdminList(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "PLUGIN_CATALOG", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *PluginCatalogHandlers) adminSetVisibility(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID      string `json:"id"`
		Visible *bool  `json:"visible"`
	}
	if err := decodeLimitedJSON(w, r, &in, defaultJSONBodyLimit); err != nil {
		writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
		return
	}
	if strings.TrimSpace(in.ID) == "" {
		writeError(w, http.StatusBadRequest, "PLUGIN_VISIBILITY", "id is required")
		return
	}
	if in.Visible == nil {
		writeError(w, http.StatusBadRequest, "PLUGIN_VISIBILITY", "visible is required")
		return
	}
	err := h.svc.SetVisibility(r.Context(), in.ID, *in.Visible)
	if errors.Is(err, plugincatalog.ErrCatalogNotFound) {
		writeError(w, http.StatusNotFound, "PLUGIN_VISIBILITY", "not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "PLUGIN_VISIBILITY", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *PluginCatalogHandlers) session(r *http.Request) (*skillmarket.Session, error) {
	token := extractSessionToken(r)
	if token == "" || h.auth == nil {
		return nil, errors.New("sign in required")
	}
	return h.auth.ValidateSession(r.Context(), token)
}

type pluginPackageBody struct {
	Name                string   `json:"name"`
	DisplayName         string   `json:"display_name"`
	Description         string   `json:"description"`
	Version             string   `json:"version"`
	SDKAPI              string   `json:"sdk_api"`
	Platforms           string   `json:"platforms"`
	Pricing             string   `json:"pricing"`
	Price               int64    `json:"price"`
	SourceURL           string   `json:"source_url"`
	TrustLevel          string   `json:"trust_level"`
	PackageSHA256       string   `json:"package_sha256"`
	PackageSignature    string   `json:"package_signature"`
	PackageZipBase64    string   `json:"package_zip_base64"`
	DeclaredPermissions []string `json:"declared_permissions"`
	ApprovedPermissions []string `json:"approved_permissions"`
	Visible             *bool    `json:"visible"`
}

func readPluginPackage(w http.ResponseWriter, r *http.Request) (plugincatalog.Package, []string, error) {
	var in pluginPackageBody
	if err := decodeLimitedJSON(w, r, &in, 32<<20); err != nil {
		return plugincatalog.Package{}, nil, err
	}
	zip, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.PackageZipBase64))
	if err != nil {
		return plugincatalog.Package{}, nil, err
	}
	return plugincatalog.Package{
		Name: in.Name, DisplayName: in.DisplayName, Description: in.Description,
		Version: in.Version, SDKAPI: in.SDKAPI, Platforms: in.Platforms,
		Pricing: in.Pricing, Price: in.Price, SourceURL: in.SourceURL, TrustLevel: in.TrustLevel,
		SHA256: in.PackageSHA256, Signature: in.PackageSignature, Zip: zip, Permissions: in.DeclaredPermissions,
		Visible: in.Visible,
	}, in.ApprovedPermissions, nil
}
