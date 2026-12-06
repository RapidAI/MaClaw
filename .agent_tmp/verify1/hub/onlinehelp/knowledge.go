// Package onlinehelp exposes the shipped online-help knowledge handlers to
// callers outside hub/internal. MaClawSrv tests use it to drive those handlers
// against a real MaClawSrv. The handlers are the same functions the admin
// router registers.
package onlinehelp

import (
	"context"
	"net/http"

	"github.com/RapidAI/CodeClaw/hub/internal/httpapi"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// Settings is the tenant settings store the knowledge handlers read and write.
type Settings interface {
	Set(ctx context.Context, key, valueJSON string) error
	Get(ctx context.Context, key string) (string, error)
}

type settingsRepo struct {
	Settings
}

// KnowledgeHandlers returns the GET, POST, and DELETE admin knowledge handlers.
func KnowledgeHandlers(settings Settings) (get, post, del http.Handler) {
	repo := settingsRepo{Settings: settings}
	return httpapi.GetOnlineHelpKnowledgeHandler(repo),
		httpapi.PostOnlineHelpKnowledgeHandler(repo),
		httpapi.DeleteOnlineHelpKnowledgeHandler(repo)
}

// WithTenantAdmin marks ctx as the tenant admin for tenantID.
func WithTenantAdmin(ctx context.Context, tenantID string) context.Context {
	return httpapi.WithTenantAdmin(ctx, tenantID)
}

// Compile-time check: the adapter is the settings repository the handlers take.
var _ store.SystemSettingsRepository = settingsRepo{}
