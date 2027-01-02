package rdprelay

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gorilla/websocket"
)

var relayUpgrader = websocket.Upgrader{
	ReadBufferSize:  64 * 1024,
	WriteBufferSize: 64 * 1024,
	CheckOrigin: func(*http.Request) bool {
		// Relay endpoints authenticate via signed room tickets, never cookies.
		return true
	},
}

// HealthInfo is the public payload returned by GET /healthz.
type HealthInfo struct {
	OK            bool   `json:"ok"`
	RelayNodeID   string `json:"relay_node_id"`
	Version       string `json:"version"`
	Proto         string `json:"proto"`
	KDFSalt       string `json:"kdf_salt,omitempty"`
	TLSCertSHA256 string `json:"tls_cert_sha256,omitempty"`
	ActiveRooms   int    `json:"active_rooms"`
	MaxRooms      int    `json:"max_rooms"`
}

// RegisterDataRoutes mounts the MRDP/3 relay data-plane endpoints on mux
// under prefix (e.g. "/v1/relay" for standalone, "/api/v1/rdp-relay" for Hub).
func (e *Engine) RegisterDataRoutes(mux *http.ServeMux, prefix string) {
	p := strings.TrimRight(prefix, "/")
	mux.HandleFunc("GET "+p+"/host", e.handleWS(true))
	mux.HandleFunc("GET "+p+"/viewer", e.handleWS(false))
}

func (e *Engine) handleWS(expectHost bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rawTicket := strings.TrimSpace(r.URL.Query().Get("ticket"))
		if rawTicket == "" {
			writeRelayJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "code": ErrCodeUnauthorized})
			return
		}
		t, err := e.VerifyTicket(rawTicket)
		if err != nil {
			writeRelayJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "code": err.Error()})
			return
		}
		if expectHost && t.Role != RoleHost {
			writeRelayJSON(w, http.StatusForbidden, map[string]any{"ok": false, "code": ErrCodeUnauthorized})
			return
		}
		if !expectHost && t.Role == RoleHost {
			writeRelayJSON(w, http.StatusForbidden, map[string]any{"ok": false, "code": ErrCodeUnauthorized})
			return
		}
		conn, err := relayUpgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		_ = e.Join(conn, t)
	}
}

// HealthHandler returns an HTTP handler serving GET /healthz with optional metadata.
func (e *Engine) HealthHandler(meta func() (kdfSalt, certSHA256 string)) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		var salt, fp string
		if meta != nil {
			salt, fp = meta()
		}
		s := e.Stats()
		writeRelayJSON(w, http.StatusOK, HealthInfo{
			OK:            true,
			RelayNodeID:   s.NodeID,
			Version:       s.Version,
			Proto:         "mrdp3",
			KDFSalt:       salt,
			TLSCertSHA256: fp,
			ActiveRooms:   s.ActiveRooms,
			MaxRooms:      s.MaxRooms,
		})
	}
}

func writeRelayJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
