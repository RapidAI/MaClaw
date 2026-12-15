package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/capability"
)

// pluginPackageBodyLimit bounds the base64-in-JSON upload, matching HubCenter.
const pluginPackageBodyLimit = 32 << 20

// PluginPackageDownloadHandler returns the enterprise plugin zip.
// The caller is a marketplace viewer. A skill-market session token is not accepted.
func PluginPackageDownloadHandler(svc *capability.Service, identity viewerAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := authenticateMarketplaceViewer(r, identity); err != nil {
			writeError(w, http.StatusUnauthorized, "PLUGIN_AUTH", "sign in required")
			return
		}
		pkg, err := svc.ReadPluginPackage(marketplaceRequestContext(r, identity), r.PathValue("id"))
		if err != nil {
			writeError(w, http.StatusNotFound, "PLUGIN_DOWNLOAD", "not found")
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pkg.Zip)
	}
}

// AdminSavePluginPackageHandler stores a plugin zip and the frozen advanced set.
// It does not write permissions_json.
func AdminSavePluginPackageHandler(svc *capability.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PackageZipBase64    string   `json:"package_zip_base64"`
			PackageChecksum     string   `json:"package_checksum"`
			PackageSignature    string   `json:"package_signature"`
			ApprovedPermissions []string `json:"approved_permissions"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, pluginPackageBodyLimit)).Decode(&req); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeError(w, http.StatusRequestEntityTooLarge, "PLUGIN_PACKAGE_TOO_LARGE", "request body is too large")
				return
			}
			writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
			return
		}
		zip, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.PackageZipBase64))
		if err != nil {
			writeError(w, http.StatusBadRequest, "PLUGIN_PACKAGE", "package_zip_base64 is invalid")
			return
		}
		err = svc.SavePluginPackage(capabilityAdminContext(r), r.PathValue("id"), capability.PluginPackageInput{
			Zip:       zip,
			Checksum:  req.PackageChecksum,
			Signature: req.PackageSignature,
			Approved:  req.ApprovedPermissions,
		})
		if errors.Is(err, capability.ErrNotFound) {
			writeError(w, http.StatusNotFound, "PLUGIN_PACKAGE", "not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "PLUGIN_PACKAGE", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}
