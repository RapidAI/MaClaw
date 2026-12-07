package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// GetDesktopServiceCapabilitiesAdminHandler GET
// /api/admin/desktop-services/{id}/capabilities asks one desktop service what
// it can do: the device kinds a bot can have there, the images it needs, and
// the host prerequisites that are missing.
//
// A service that does not answer still has its last report, so an operator
// sees what it said while it was reachable instead of an empty card.
func GetDesktopServiceCapabilitiesAdminHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		tenantID := desktopTenantID(r)
		caps, err := pool.Capabilities(r.Context(), tenantID, id)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"server_id":    id,
				"live":         true,
				"summary":      desktoppool.CapabilitySummary(caps),
				"capabilities": caps,
			})
			return
		}
		stored, ok := pool.StoredCapabilities(r.Context(), tenantID, id)
		if !ok {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"server_id":    id,
			"live":         false,
			"detail":       err.Error(),
			"summary":      desktoppool.CapabilitySummary(stored),
			"capabilities": stored,
		})
	}
}

// PostDesktopServiceCapabilitiesHandler POST
// /api/v1/desktop-services/{id}/capabilities is how a desktop service sends
// its capability report to the Hub.
//
// The caller proves it is that service with the API token the Hub already
// knows it by; the report is stored so the admin panel keeps it even while
// the service is unreachable.
func PostDesktopServiceCapabilitiesHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
			return
		}
		var in struct {
			TenantID     string                          `json:"tenant_id"`
			Capabilities desktoppool.ServiceCapabilities `json:"capabilities"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid capabilities request")
			return
		}
		tenantID := strings.TrimSpace(in.TenantID)
		if tenantID == "" {
			tenantID = desktopTenantID(r)
		}
		id := strings.TrimSpace(r.PathValue("id"))
		if !pool.ServiceTokenMatches(r.Context(), tenantID, id, bearerToken(r)) {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
			return
		}
		if err := pool.ReportCapabilities(r.Context(), tenantID, id, in.Capabilities); err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}
