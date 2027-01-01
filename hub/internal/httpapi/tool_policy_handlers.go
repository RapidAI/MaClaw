package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/eventnotify"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// ToolPolicyDescriptor describes one MaClaw GUI tool card that a tenant
// administrator can enable or disable. Tools intentionally excluded from this
// catalog (browser-extension, virtual-repository, meeting, github-repo-maint,
// survey) are always enabled and cannot be disabled through the API.
type ToolPolicyDescriptor struct {
	Key string `json:"key"`
}

// ManageableToolCatalog is the canonical ordered list of tenant-manageable
// MaClaw GUI tools (Professional Features -> Tools).
var ManageableToolCatalog = []ToolPolicyDescriptor{
	{Key: "mcp-server"},
	{Key: "desktop-env"},
	{Key: "remote-control"},
	{Key: "hub-deploy"},
	{Key: "vscode"},
	{Key: "vscode-ext"},
	{Key: "bot-node"},
}

var manageableToolKeySet = func() map[string]struct{} {
	set := make(map[string]struct{}, len(ManageableToolCatalog))
	for _, item := range ManageableToolCatalog {
		set[item.Key] = struct{}{}
	}
	return set
}()

// IsManageableToolKey reports whether key can be controlled by a tenant admin.
func IsManageableToolKey(key string) bool {
	_, ok := manageableToolKeySet[strings.TrimSpace(key)]
	return ok
}

type TenantToolPolicyItem struct {
	Key       string `json:"key"`
	Enabled   bool   `json:"enabled"`
	UpdatedBy string `json:"updated_by,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

type tenantToolPolicyUpdateItem struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
}

type tenantToolPolicyUpdateRequest struct {
	Items   []tenantToolPolicyUpdateItem `json:"items"`
	Key     string                       `json:"key"`
	Enabled *bool                        `json:"enabled"`
}

func loadTenantToolPolicies(ctx context.Context, db *sql.DB, tenantID string) ([]TenantToolPolicyItem, []string, error) {
	items := make([]TenantToolPolicyItem, len(ManageableToolCatalog))
	byKey := make(map[string]int, len(ManageableToolCatalog))
	for i, desc := range ManageableToolCatalog {
		items[i] = TenantToolPolicyItem{
			Key:     desc.Key,
			Enabled: true,
		}
		byKey[desc.Key] = i
	}
	if db == nil {
		return items, []string{}, nil
	}
	rows, err := db.QueryContext(ctx, `
		SELECT tool_key, enabled, updated_by, updated_at
		FROM tenant_tool_policies
		WHERE tenant_id = ?
	`, store.NormalizeTenantID(tenantID))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var toolKey, updatedBy, updatedAt string
		var enabledInt int
		if err := rows.Scan(&toolKey, &enabledInt, &updatedBy, &updatedAt); err != nil {
			return nil, nil, err
		}
		idx, ok := byKey[strings.TrimSpace(toolKey)]
		if !ok {
			// Ignore non-manageable keys so exempt tools stay enabled even if stale rows exist.
			continue
		}
		items[idx].Enabled = enabledInt != 0
		items[idx].UpdatedBy = updatedBy
		items[idx].UpdatedAt = updatedAt
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	disabled := make([]string, 0)
	for _, item := range items {
		if !item.Enabled {
			disabled = append(disabled, item.Key)
		}
	}
	return items, disabled, nil
}

// GetTenantToolPoliciesAdminHandler returns the tenant's manageable tool policy list.
func GetTenantToolPoliciesAdminHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db == nil {
			writeError(w, http.StatusServiceUnavailable, "TOOL_POLICY_UNAVAILABLE", "Tool policy store is unavailable")
			return
		}
		tenantID := store.NormalizeTenantID(AdminTenantID(r.Context()))
		items, disabled, err := loadTenantToolPolicies(r.Context(), db, tenantID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "TOOL_POLICY_LOAD_FAILED", err.Error())
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{
			"tenant_id":      tenantID,
			"items":          items,
			"disabled_tools": disabled,
		})
	}
}

const toolPoliciesUpdatedTopic = "tool_policies.updated"

// PutTenantToolPoliciesAdminHandler updates one or more manageable tool policies for the tenant.
func PutTenantToolPoliciesAdminHandler(db *sql.DB, publishers ...*eventnotify.Publisher) http.HandlerFunc {
	var publisher *eventnotify.Publisher
	if len(publishers) > 0 {
		publisher = publishers[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if db == nil {
			writeError(w, http.StatusServiceUnavailable, "TOOL_POLICY_UNAVAILABLE", "Tool policy store is unavailable")
			return
		}
		var req tenantToolPolicyUpdateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "Invalid JSON request body")
			return
		}
		updates := req.Items
		if len(updates) == 0 && strings.TrimSpace(req.Key) != "" && req.Enabled != nil {
			updates = []tenantToolPolicyUpdateItem{{Key: req.Key, Enabled: *req.Enabled}}
		}
		if len(updates) == 0 {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "At least one tool policy item is required")
			return
		}
		for _, upd := range updates {
			key := strings.TrimSpace(upd.Key)
			if !IsManageableToolKey(key) {
				writeError(w, http.StatusBadRequest, "TOOL_NOT_MANAGEABLE", fmt.Sprintf("Tool %q cannot be controlled by tenant policy", key))
				return
			}
		}

		tenantID := store.NormalizeTenantID(AdminTenantID(r.Context()))
		updatedBy := ""
		if admin := AdminFromContext(r.Context()); admin != nil {
			if strings.TrimSpace(admin.Username) != "" {
				updatedBy = strings.TrimSpace(admin.Username)
			} else {
				updatedBy = strings.TrimSpace(admin.ID)
			}
		}
		now := time.Now().UTC().Format(time.RFC3339)

		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "TOOL_POLICY_SAVE_FAILED", err.Error())
			return
		}
		defer func() { _ = tx.Rollback() }()

		for _, upd := range updates {
			key := strings.TrimSpace(upd.Key)
			enabledInt := 0
			if upd.Enabled {
				enabledInt = 1
			}
			if _, err := tx.ExecContext(r.Context(), `
				INSERT INTO tenant_tool_policies (tenant_id, tool_key, enabled, updated_by, updated_at)
				VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(tenant_id, tool_key) DO UPDATE SET
					enabled = excluded.enabled,
					updated_by = excluded.updated_by,
					updated_at = excluded.updated_at
			`, tenantID, key, enabledInt, updatedBy, now); err != nil {
				writeError(w, http.StatusInternalServerError, "TOOL_POLICY_SAVE_FAILED", err.Error())
				return
			}
		}
		if err := tx.Commit(); err != nil {
			writeError(w, http.StatusInternalServerError, "TOOL_POLICY_SAVE_FAILED", err.Error())
			return
		}
		publisher.PublishTenant(tenantID, toolPoliciesUpdatedTopic)

		items, disabled, err := loadTenantToolPolicies(r.Context(), db, tenantID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "TOOL_POLICY_LOAD_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"tenant_id":      tenantID,
			"items":          items,
			"disabled_tools": disabled,
		})
	}
}

// GetMyToolPoliciesHandler returns the disabled tool keys for the authenticated viewer's tenant.
func GetMyToolPoliciesHandler(identity *auth.IdentityService, db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if identity == nil || identity.UsersRepo() == nil {
			writeError(w, http.StatusServiceUnavailable, "TOOL_POLICY_UNAVAILABLE", "Tool policy service is unavailable")
			return
		}
		principal, err := authenticateViewerRequest(r, identity)
		if err != nil || principal == nil {
			writeError(w, http.StatusUnauthorized, "VIEWER_UNAUTHORIZED", "viewer authorization required")
			return
		}
		tenantID := store.NormalizeTenantID(principal.TenantID)
		items, disabled, err := loadTenantToolPolicies(r.Context(), db, tenantID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "TOOL_POLICY_LOAD_FAILED", err.Error())
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{
			"tenant_id":      tenantID,
			"items":          items,
			"disabled_tools": disabled,
		})
	}
}
