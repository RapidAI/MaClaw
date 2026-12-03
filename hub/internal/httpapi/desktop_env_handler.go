package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/desktopenv"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
)

// desktopEnvBooks is the account-bound code book for GUI desktop environments.
// It is process-local, like edge enrollment codes: a restart invalidates
// unused codes, which is the safe side of the one-time rule.
var (
	desktopEnvBookMu sync.Mutex
	desktopEnvBooks  = map[string]*desktopenv.CodeBook{}
)

func desktopEnvBook(tenantID string) *desktopenv.CodeBook {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		tenantID = "default"
	}
	desktopEnvBookMu.Lock()
	defer desktopEnvBookMu.Unlock()
	if desktopEnvBooks[tenantID] == nil {
		desktopEnvBooks[tenantID] = desktopenv.NewCodeBook()
	}
	return desktopEnvBooks[tenantID]
}

// PostDesktopEnvCodeHandler POST /api/v1/bots/desktop-env/code
// issues a one-time code bound to the calling machine's user.
func PostDesktopEnvCodeHandler(identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		code, err := desktopEnvBook(principal.TenantID).Issue(principal.UserID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_CODE", err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"code":    code.Code,
			"account": principal.UserID,
			"until":   code.Until,
		})
	}
}

type desktopEnvEnrollBody struct {
	Code         string `json:"code"`
	Account      string `json:"account"`
	TenantID     string `json:"tenant_id"`
	DesktopdKey  string `json:"desktopd_key"`
	Version      string `json:"version"`
	AdvertiseURL string `json:"advertise_url"`
	DirectBase   string `json:"direct_base"`
	HostRAMBytes uint64 `json:"host_ram_bytes"`
	HostCPUs     int    `json:"host_cpus"`
}

// PostDesktopEnvEnrollHandler POST /api/v1/edge/desktop-env/enroll
// spends an account-bound code, then enrolls through the existing edge path
// so Hub treats the GUI node like any other desktopd. The code is spent
// before the edge write; a failed write does not restore it.
func PostDesktopEnvEnrollHandler(reg *edgenode.Registry, pool *desktoppool.Pool, bots *botmgmt.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if reg == nil || !edgenode.Enabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "edge nodes are disabled")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "invalid enrollment")
			return
		}
		var in desktopEnvEnrollBody
		if json.Unmarshal(raw, &in) != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "invalid enrollment")
			return
		}
		account := strings.TrimSpace(in.Account)
		if account == "" {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", "account is required")
			return
		}
		if _, err := desktopEnvBook(in.TenantID).Spend(in.Code, account); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, desktopenv.ErrCodeUsed) || errors.Is(err, desktopenv.ErrCodeExpired) || errors.Is(err, desktopenv.ErrCodeAccount) {
				status = http.StatusConflict
			}
			writeError(w, status, "DESKTOP_ENV_ENROLL", err.Error())
			return
		}
		issued, err := reg.IssueDesktopEnvCode(r.Context(), in.TenantID, account, "Desktop environment")
		if err != nil {
			writeError(w, http.StatusBadRequest, "DESKTOP_ENV_ENROLL", err.Error())
			return
		}
		forward := map[string]any{
			"code":           issued.Code,
			"account":        account,
			"tenant_id":      strings.TrimSpace(in.TenantID),
			"desktopd_key":   in.DesktopdKey,
			"version":        in.Version,
			"has_desktopd":   true,
			"has_srv":        false,
			"advertise_url":  in.AdvertiseURL,
			"direct_base":    in.DirectBase,
			"host_ram_bytes": in.HostRAMBytes,
			"host_cpus":      in.HostCPUs,
		}
		body, err := json.Marshal(forward)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "DESKTOP_ENV_ENROLL", "enrollment could not be forwarded")
			return
		}
		req := r.Clone(r.Context())
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		PostEdgeEnrollHandler(reg, pool, bots).ServeHTTP(w, req)
	}
}

// desktopEnvOwnedBy is true only when this user bound or registered the node.
// An empty user matches nothing, including a node with blank ownership fields.
func desktopEnvOwnedBy(node edgenode.Node, userID string) bool {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(node.BoundAccount), userID) {
		return true
	}
	return strings.TrimSpace(node.OwnerUserID) == userID
}

// DeleteDesktopEnvHandler DELETE /api/v1/self-desktop-env/{node_id}
// drops the GUI node and releases its occupancy. The caller must own it.
func DeleteDesktopEnvHandler(reg *edgenode.Registry, broker *edgenode.Broker, pool *desktoppool.Pool, bots *botmgmt.Service, identity botAuthenticator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := botMachine(w, r, identity)
		if !ok {
			return
		}
		if reg == nil || !edgenode.Enabled() {
			writeError(w, http.StatusNotFound, "EDGE_DISABLED", "edge nodes are disabled")
			return
		}
		nodeID := strings.TrimSpace(r.PathValue("node_id"))
		node, err := reg.Lookup(r.Context(), nodeID)
		if err != nil || !desktopEnvOwnedBy(node, principal.UserID) {
			writeError(w, http.StatusNotFound, "DESKTOP_ENV_GONE", "desktop environment is not registered")
			return
		}
		if pool != nil {
			view, viewErr := pool.View(r.Context(), principal.TenantID)
			if viewErr == nil {
				for _, server := range view.Servers {
					if server.NodeID == nodeID {
						_, _ = pool.DetachOwnedServer(r.Context(), principal.TenantID, principal.UserID, server.ID)
					}
				}
			}
		}
		retireEdgeNodes(r.Context(), reg, broker, bots, principal.TenantID, []string{nodeID})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "node_id": nodeID, "released": true})
	}
}
