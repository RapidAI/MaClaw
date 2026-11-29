package httpapi

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/edgelink"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
)

// localProbeHeader asks Hub only whether this file can stay on the machine.
// The body then carries no file bytes. When it cannot, Hub answers
// LOCAL_UNAVAILABLE and does not run the file call.
const localProbeHeader = "X-Maclaw-Local-Probe"

func localProbe(r *http.Request) bool {
	return r != nil && strings.TrimSpace(r.Header.Get(localProbeHeader)) == "1"
}

// issueLocalDataURL is the direct intranet address for a screenshot or a
// file. Hub has already been asked, so it wakes the desktop and signs a
// short ticket. The caller probes that address and comes back with
// X-Maclaw-Skip-Local when the network cannot reach it, so an empty URL is
// reserved for desktops that cannot possibly be direct: a public desktop, a
// caller that is not a node, or a node with no direct address. A loopback
// direct address is useful only to a caller on the same node.
func issueLocalDataURL(ctx context.Context, pool *desktoppool.Pool, tenantID, userID, action string) (string, error) {
	if pool == nil || edgeRegistry == nil || !edgenode.Enabled() {
		return "", nil
	}
	if skip, _ := ctx.Value(skipLocalKey{}).(bool); skip {
		return "", nil
	}
	caller := strings.TrimSpace(edgeCallerNode(ctx))
	if caller == "" {
		return "", nil
	}
	op := desktoppool.WakeScreenshot
	if action == "file" {
		op = desktoppool.WakeFile
	}
	server, err := pool.AuthorizeLocal(ctx, tenantID, userID, op)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(server.NodeID) == "" {
		return "", nil
	}
	node, err := edgeRegistry.Lookup(ctx, server.NodeID)
	if err != nil || strings.TrimSpace(node.DirectBase) == "" || strings.TrimSpace(node.DesktopdKey) == "" {
		return "", nil
	}
	if server.NodeID != caller && directBaseLoopback(node.DirectBase) {
		return "", nil
	}
	ticket, err := edgelink.SignLocal(node.DesktopdKey, edgelink.LocalClaims{
		NodeID:   node.ID,
		TenantID: strings.TrimSpace(tenantID),
		UserID:   strings.TrimSpace(userID),
		Action:   action,
		Exp:      time.Now().Add(2 * time.Minute).Unix(),
	})
	if err != nil {
		return "", err
	}
	return strings.TrimRight(node.DirectBase, "/") + "/v1/desktops/local/" + ticket, nil
}

func directBaseLoopback(raw string) bool {
	host := ""
	if parsed, err := url.Parse(strings.TrimSpace(raw)); err == nil {
		host = parsed.Hostname()
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
