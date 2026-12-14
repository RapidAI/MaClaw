package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// PostBotMoveAdminHandler POST /api/admin/bots/{id}/move
// {"node_id": "node_xxx"} moves the bot to that node's srv. An empty
// node_id puts it back on the tenant's public srv.
//
// The bot's agent is an instance on the srv it was created on, so the move
// creates that instance again on the target srv and points the bot record
// at it. The instance settings travel with the bot; the conversation
// history stays on the old srv, because the srv cannot seed a session's
// messages without running the agent.
func PostBotMoveAdminHandler(svc *botmgmt.Service, audit store.AdminAuditRepository) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeError(w, http.StatusServiceUnavailable, "SETTINGS_UNAVAILABLE", "MBot settings store is unavailable")
			return
		}
		var in struct {
			NodeID string `json:"node_id"`
		}
		// An empty body means the public srv: the admin moves the bot back
		// there. A broken body is still a bad request.
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "invalid bot settings")
			return
		}
		botID := strings.TrimSpace(r.PathValue("id"))
		if botID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_BOT_SETTINGS", "bot id is required")
			return
		}
		result, err := svc.MoveBotToSrv(r.Context(), botTenantID(r), botID, in.NodeID)
		if err != nil {
			writeBotMoveError(w, err)
			return
		}
		writeAdminAuditLog(r.Context(), audit, adminAuditUserID(r), "bot.move", map[string]any{
			"bot_id":         botID,
			"from_node_id":   result.FromNodeID,
			"to_node_id":     result.ToNodeID,
			"to_instance_id": result.ToInstanceID,
		})
		writeJSON(w, http.StatusOK, result)
	}
}

// writeBotMoveError answers a move that could not run. The target srv is
// the admin's choice, so a refusal is a bad request, not an upstream
// failure.
func writeBotMoveError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, botmgmt.ErrMoveTarget) {
		writeError(w, http.StatusBadRequest, "BOT_MOVE_TARGET", err.Error())
		return
	}
	if errors.Is(err, botmgmt.ErrBotMoved) {
		// Somebody else moved this bot first. The admin can look at the
		// list again instead of guessing where the bot ended up.
		writeError(w, http.StatusConflict, "BOT_MOVED", err.Error())
		return
	}
	writeBotError(w, err)
}

// GetBotServersAdminHandler GET /api/admin/bots/servers
// Every MaClawSrv a bot can run on: the tenant's public one and each node
// srv. "ready" says the Hub can reach it with what it has on file, so the
// panel does not offer a srv that cannot be used.
func GetBotServersAdminHandler(reg *edgenode.Registry, broker *edgenode.Broker, bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tenantID := botTenantID(r)
		items := []botmgmt.SrvTarget{}
		if bots != nil {
			if view, err := bots.View(r.Context(), tenantID); err == nil {
				// The public srv needs an address and the admin secret: without
				// them the Hub cannot sign in to it, so it is not offered.
				ready := view.AdminSecretSet && strings.TrimSpace(view.BaseURL) != ""
				items = append(items, botmgmt.SrvTarget{Kind: "public", Ready: ready})
			}
			states, _ := bots.NodeSrvStates(r.Context(), tenantID)
			if reg != nil {
				if nodes, err := reg.List(r.Context(), tenantID); err == nil {
					for _, node := range nodes {
						state := states[node.ID]
						if !state.Linked {
							// The Hub knows no srv connection for this node, so
							// there is nothing to move a bot onto.
							continue
						}
						// The Hub reaches a node srv through the node link, so an
						// offline node cannot take a bot either.
						ready := state.AdminReady && (broker == nil || broker.Online(node.ID))
						items = append(items, botmgmt.SrvTarget{
							ID: node.ID, Kind: "node", Name: node.Name, Ready: ready,
						})
					}
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"servers": items})
	}
}
