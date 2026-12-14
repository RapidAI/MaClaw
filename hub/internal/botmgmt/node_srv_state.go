package botmgmt

import (
	"context"
	"sort"
	"strings"
)

// NodeSrvState is what the admin panel shows about one node's srv: whether
// Hub knows how to reach it, whether a usable admin secret is on file, and
// which accounts run their bots on it.
type NodeSrvState struct {
	NodeID string `json:"node_id"`
	// Linked means the srv connection is on record: Hub can dial this
	// node's srv through the node tunnel.
	Linked bool `json:"linked"`
	// AdminReady means the admin secret of that srv is on file. Without
	// it Hub cannot sign in to the srv, so a link alone is not enough.
	AdminReady bool `json:"admin_ready"`
	// PinnedUsers are the accounts whose new bots land on this node's srv.
	PinnedUsers []string `json:"pinned_users"`
}

// UnpinOwnerNode drops every account pin that names this node srv, so no new
// bot of those accounts runs on that srv any more. The cloud-agent pins stay:
// where an account sends its cloud tasks is its own choice, and an admin
// switch must not move it.
func (s *Service) UnpinOwnerNode(ctx context.Context, tenantID, nodeID string) error {
	nodeID = strings.TrimSpace(nodeID)
	if s == nil || nodeID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return err
	}
	changed := false
	for user, id := range rec.OwnerNode {
		if id == nodeID {
			delete(rec.OwnerNode, user)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.save(ctx, tenantID, rec)
}

// NodeSrvStates reports the srv state of every node of this tenant that has
// one: a registered srv connection, or an account pinned to it. A node with
// neither is left out, so an absent entry means "no srv".
func (s *Service) NodeSrvStates(ctx context.Context, tenantID string) (map[string]NodeSrvState, error) {
	out := map[string]NodeSrvState{}
	if s == nil {
		return out, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	for _, link := range rec.NodeLinks {
		nodeID := strings.TrimSpace(link.NodeID)
		if nodeID == "" {
			continue
		}
		state := out[nodeID]
		state.NodeID = nodeID
		state.Linked = strings.TrimSpace(link.BaseURL) != ""
		state.AdminReady = strings.TrimSpace(link.AdminSecret) != ""
		out[nodeID] = state
	}
	for user, nodeID := range rec.OwnerNode {
		nodeID = strings.TrimSpace(nodeID)
		if nodeID == "" {
			continue
		}
		state := out[nodeID]
		state.NodeID = nodeID
		state.PinnedUsers = append(state.PinnedUsers, user)
		out[nodeID] = state
	}
	for nodeID, state := range out {
		sort.Strings(state.PinnedUsers)
		out[nodeID] = state
	}
	return out, nil
}
