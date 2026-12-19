package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/sqlitex"
)

// withQueryTimeout bounds report/export requests with the shared query
// timeout so a slow aggregation or export cannot hold request resources
// indefinitely. An existing earlier client deadline is preserved.
func withQueryTimeout(h http.HandlerFunc, timeout time.Duration) http.HandlerFunc {
	if timeout <= 0 {
		timeout = sqlitex.DefaultQueryTimeout
	}
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		h(w, r.WithContext(ctx))
	}
}
