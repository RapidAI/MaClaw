package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// PostDesktopServiceRepairAdminHandler POST /api/admin/desktop-services/{id}/repair
// asks one desktop service to fix one thing: rebuild a desktop image that
// is missing, or mount the host binderfs the Android containers need.
//
// The repair runs on the service itself, through the same way the picture
// travels, so a service behind a node tunnel is repaired through that
// tunnel. The service answers as soon as the work is under way: pulling a
// desktop image takes minutes, and the admin refreshes the capability
// report to see it arrive.
func PostDesktopServiceRepairAdminHandler(pool *desktoppool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if pool == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		var in struct {
			Target string `json:"target"`
			Image  string `json:"image"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid repair request")
			return
		}
		id := strings.TrimSpace(r.PathValue("id"))
		out, err := pool.Repair(r.Context(), desktopTenantID(r), id, in.Target, in.Image)
		if err != nil {
			writeDesktopError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}
