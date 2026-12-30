package hubcluster

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/cluster/coord"
	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

// WitnessService provides a lightweight, split-brain-free 3rd-voter Quorum Lease
// arbiter inside Hub Center so 2-node Hub clusters (1x2) achieve mathematical
// majority protection with zero extra infrastructure.
type WitnessService struct {
	leases *coord.LeaseManager
}

// NewWitnessService initializes the HubCenter Witness backed by cluster_lease_votes.
func NewWitnessService(ctx context.Context, writeDB, readDB *sql.DB, clk wire.Clock) (*WitnessService, error) {
	if err := coord.InitCoordSchema(ctx, writeDB); err != nil {
		return nil, err
	}
	lm := coord.NewLeaseManager(writeDB, readDB, coord.LeaseConfig{
		ClusterID:  "hubcenter-witness",
		SelfNodeID: "hubcenter-witness",
		Clock:      clk,
	})
	return &WitnessService{leases: lm}, nil
}

// Vote namespaces leaseKey by hubID so multiple independent Hub clusters sharing the
// same Hub Center can safely use the Witness concurrently without key collisions.
func (w *WitnessService) Vote(ctx context.Context, hubID string, req coord.LeaseVoteRequest) coord.LeaseVoteResponse {
	hid := strings.TrimSpace(hubID)
	key := strings.TrimSpace(req.LeaseKey)
	if hid == "" || key == "" {
		return coord.LeaseVoteResponse{Granted: false, Reason: "hub_id and lease_key are required"}
	}
	scoped := req
	scoped.LeaseKey = hid + "::" + key
	return w.leases.HandleVote(ctx, scoped)
}

// HandleVoteHTTP serves POST /api/hubs/{id}/cluster/witness/vote after the caller
// authenticates (hubID, hubSecret) via HubService.VerifyHubSecret.
func (w *WitnessService) HandleVoteHTTP(rw http.ResponseWriter, r *http.Request, hubID string) {
	if r.Method != http.MethodPost {
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req coord.LeaseVoteRequest
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(rw, "invalid witness vote request", http.StatusBadRequest)
		return
	}
	resp := w.Vote(r.Context(), hubID, req)
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(rw).Encode(resp)
}
