package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
)

// PostEdgeCapabilitiesHandler POST /api/v1/edge/capabilities
// A desktop service tells the Hub what this machine can do: the device
// kinds a bot can have here, the images it needs, and the host
// prerequisites - adb and binderfs - that are missing.
//
// The node secret opens the route, like the other edge reports. The report
// is kept for every desktop service that runs on that node, so an operator
// sees what the machine said even while the service is unreachable.
func PostEdgeCapabilitiesHandler(reg *edgenode.Registry, pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if reg == nil || pool == nil || !edgenode.Enabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "edge nodes are disabled")
			return
		}
		nodeID := strings.TrimSpace(r.Header.Get("X-Node-Id"))
		secret := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		node, err := reg.Authenticate(r.Context(), nodeID, strings.TrimSpace(secret))
		if err != nil {
			writeError(w, http.StatusUnauthorized, "EDGE_AUTH", "node secret is required")
			return
		}
		var in struct {
			Capabilities desktoppool.ServiceCapabilities `json:"capabilities"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "EDGE_CAPABILITIES", "invalid capability report")
			return
		}
		stored, err := pool.ReportCapabilitiesForNode(r.Context(), node.TenantID, node.ID, in.Capabilities)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "services": stored})
	}
}
