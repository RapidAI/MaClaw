package httpapi

import (
	"net/http"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubs"
)

// PublicBrandingHandler serves GET /api/v1/branding: the tenant brand logo the
// preferred registered Hub reported through its heartbeat capabilities. The
// home landing and admin console use it to replace their placeholder marks.
// Anonymous is fine — the payload is a public logo URL, no credentials.
func PublicBrandingHandler(service *hubs.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		branding := service.PublicBranding(r.Context())
		w.Header().Set("Cache-Control", "no-cache")
		writeJSON(w, http.StatusOK, map[string]any{
			"branding": branding,
			// Client-side cache floor so the tiny endpoint is not hammered on
			// every landing-page visit, but short enough that a logo change
			// (heartbeat cadence is 30s) shows up quickly.
			"refresh_after_seconds": int((2 * time.Minute).Seconds()),
		})
	}
}
