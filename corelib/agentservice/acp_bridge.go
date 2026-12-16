package agentservice

import (
	"context"
	"net"
)

// ACPBridgeRequest describes one cloud turn that asks the local relay bridge
// to open a stream to the person's local ACP host.
//
// TenantID, UserID and InstanceID come from the Hub-bound instance; RunID is
// the admitted run; Machine pins the computer the person's turn came from.
type ACPBridgeRequest struct {
	TenantID   string
	UserID     string
	InstanceID string
	RunID      string
	Machine    string
	// Target names the local ACP target on the person's computer (empty =
	// the built-in default target, maclaw).
	Target string
}

// ACPBridge dials the local ACP host of the person's computer through the
// local bridge. The deployment host wires it (MaClawSrv), so corelib does not
// need to know Hub or the relay grant protocol.
type ACPBridge func(ctx context.Context, req ACPBridgeRequest) (net.Conn, error)
