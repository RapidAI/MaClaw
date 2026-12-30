package httpapi

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubcluster"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubs"
)

type hubNodeHeartbeatRequest struct {
	HubSecret string `json:"hub_secret,omitempty"`
	hubcluster.NodeHeartbeatInput
}

type adminNodeDrainRequest struct {
	Draining bool `json:"draining"`
}

// HubNodeHeartbeatHandler handles per-node dual-layer heartbeats (POST /api/hubs/{id}/node-heartbeat)
// without conflicting with the single cluster_reporter aggregate heartbeat.
func HubNodeHeartbeatHandler(hubService *hubs.Service, clusterStore *hubcluster.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hubService == nil || clusterStore == nil {
			writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "Hub cluster registry is unavailable")
			return
		}
		hubID := strings.TrimSpace(r.PathValue("id"))
		if hubID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_HUB_ID", "Hub id is required")
			return
		}
		var req hubNodeHeartbeatRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		secret := hubCredentialSecret(r)
		if secret == "" {
			secret = req.HubSecret
		}
		if err := hubService.VerifyHubSecret(r.Context(), hubID, secret); err != nil {
			writeError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub authentication failed")
			return
		}
		if err := clusterStore.RecordNodeHeartbeat(r.Context(), hubID, req.NodeHeartbeatInput); err != nil {
			writeError(w, http.StatusBadRequest, "NODE_HEARTBEAT_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// HubClusterEndpointsHandler returns all bound physical endpoints and domains for a logical Hub cluster.
func HubClusterEndpointsHandler(clusterStore *hubcluster.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if clusterStore == nil {
			writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "Hub cluster registry is unavailable")
			return
		}
		hubID := strings.TrimSpace(r.PathValue("id"))
		if hubID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_HUB_ID", "Hub id is required")
			return
		}
		endpoints, err := clusterStore.ListEndpoints(r.Context(), hubID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LIST_ENDPOINTS_FAILED", err.Error())
			return
		}
		domains, err := clusterStore.ListDomains(r.Context(), hubID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "LIST_DOMAINS_FAILED", err.Error())
			return
		}
		if endpoints == nil {
			endpoints = []hubcluster.EndpointRecord{}
		}
		if domains == nil {
			domains = []hubcluster.DomainRecord{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"hub_id":    hubID,
			"endpoints": endpoints,
			"domains":   domains,
		})
	}
}

// HubClusterWitnessVoteHandler serves the lightweight 2-node Hub Witness tie-breaker vote
// (POST /api/hubs/{id}/cluster/witness/vote), authenticated by the Hub's existing credential.
func HubClusterWitnessVoteHandler(hubService *hubs.Service, witness *hubcluster.WitnessService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hubService == nil || witness == nil {
			writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "Hub cluster witness is unavailable")
			return
		}
		hubID := strings.TrimSpace(r.PathValue("id"))
		if hubID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_HUB_ID", "Hub id is required")
			return
		}
		secret := hubCredentialSecret(r)
		if err := hubService.VerifyHubSecret(r.Context(), hubID, secret); err != nil {
			writeError(w, http.StatusUnauthorized, "HUB_UNREGISTERED", "Hub authentication failed")
			return
		}
		witness.HandleVoteHTTP(w, r, hubID)
	}
}

// AdminHubClusterNodeDrainHandler lets a Hub Center administrator drain or undrain a single
// physical node inside a logical Hub cluster without affecting sibling nodes.
func AdminHubClusterNodeDrainHandler(clusterStore *hubcluster.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if clusterStore == nil {
			writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "Hub cluster registry is unavailable")
			return
		}
		hubID := strings.TrimSpace(r.PathValue("id"))
		nodeID := strings.TrimSpace(r.PathValue("nodeId"))
		if hubID == "" || nodeID == "" {
			writeError(w, http.StatusBadRequest, "INVALID_ARGS", "hub id and node id are required")
			return
		}
		var req adminNodeDrainRequest
		if err := decodeLimitedJSON(w, r, &req, defaultJSONBodyLimit); err != nil {
			writeJSONDecodeError(w, err, "INVALID_JSON", "Invalid request body")
			return
		}
		if err := clusterStore.SetNodeDraining(r.Context(), hubID, nodeID, req.Draining); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeError(w, http.StatusNotFound, "NODE_NOT_FOUND", "Cluster node endpoint not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "DRAIN_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hub_id": hubID, "node_id": nodeID, "draining": req.Draining})
	}
}
