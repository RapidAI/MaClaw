package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/botcapability"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// PostDesktopCapabilitiesHandler POST /api/v1/desktop-services/capabilities:
// a bot installs or removes MCP servers and skills in its owner's account
// capability set, the same document the GUI edits in MBot管理. Hub stays the
// source of truth: UpdateOwnerCapabilities validates, stores, and pushes the
// result back into the owner's MaClawSrv config, so a later turn sees the
// same set as the GUI. The answer is the redacted view — secrets do not
// cross back.
func PostDesktopCapabilitiesHandler(bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if bots == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "desktop service store is unavailable")
			return
		}
		if !authorizeDesktopAPI(w, r) {
			return
		}
		var in struct {
			TenantID     string                `json:"tenant_id"`
			UserID       string                `json:"user_id"`
			InstanceID   string                `json:"instance_id"`
			UpsertMCP    []botcapability.Server `json:"upsert_mcp,omitempty"`
			RemoveMCP    []string              `json:"remove_mcp,omitempty"`
			UpsertSkills []botcapability.Skill `json:"upsert_skills,omitempty"`
			RemoveSkills []string              `json:"remove_skills,omitempty"`
		}
		// Skill bodies run to 24000 runes each; a full replace of the set is
		// still far under this cap.
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&in); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "invalid capabilities request")
			return
		}
		if strings.TrimSpace(in.TenantID) == "" || strings.TrimSpace(in.UserID) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_DESKTOP_SERVICE", "tenant_id and user_id are required")
			return
		}
		up := botcapability.Update{
			UpsertMCP:    in.UpsertMCP,
			RemoveMCP:    in.RemoveMCP,
			UpsertSkills: in.UpsertSkills,
			RemoveSkills: in.RemoveSkills,
		}
		view, err := bots.UpdateOwnerCapabilities(r.Context(), in.TenantID, in.UserID, up)
		if err != nil {
			if errors.Is(err, botmgmt.ErrInvalidInput) {
				writeError(w, http.StatusBadRequest, "INVALID_CAPABILITY", err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "CAPABILITY_UPDATE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "view": view})
	}
}
