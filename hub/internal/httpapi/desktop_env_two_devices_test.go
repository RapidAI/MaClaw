package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
	"github.com/RapidAI/CodeClaw/hub/internal/edgenode"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// A Mac that registers itself also registers its iOS Simulator. Each computer
// gets its own enrollment code, its own node and its own name, and a code
// cannot register the other computer.
func TestDesktopEnvClaimEnrollsTwoComputersOfOneMachine(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &edgeMemSettings{}
	reg := edgenode.NewRegistry(settings)
	authn := desktopClaimAuth{
		tenantID: "tenant-a",
		userID:   "u-alice",
		users: desktopClaimUsers{items: []*store.User{
			{ID: "u-alice", TenantID: "tenant-a", Email: "alice@example.com"},
		}},
	}
	rec := claimRequest(t, PostDesktopEnvClaimHandler(authn, reg, &desktopClaimMailer{}, nil, nil),
		"/api/v1/bots/desktop-env/claim", map[string]any{
			"account": "alice@example.com",
			"devices": []string{desktop.BotDeviceKindMacOS, desktop.BotDeviceKindIOSSimulator},
		})
	if rec.Code != http.StatusOK {
		t.Fatalf("claim status=%d body=%s", rec.Code, rec.Body.String())
	}
	var claim struct {
		Account string            `json:"account"`
		Codes   map[string]string `json:"codes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &claim); err != nil {
		t.Fatal(err)
	}
	macCode := claim.Codes[desktop.BotDeviceKindMacOS]
	simCode := claim.Codes[desktop.BotDeviceKindIOSSimulator]
	if macCode == "" || simCode == "" || macCode == simCode {
		t.Fatalf("one code per computer expected, got %+v", claim.Codes)
	}
	pool := desktoppool.New(settings, nil)
	enroll := PostDesktopEnvEnrollHandler(reg, pool, nil)
	enrollOne := func(code, device, name string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]any{
			"code": code, "account": claim.Account, "tenant_id": "tenant-a",
			"desktopd_key": "key-" + device, "name": name, "device": device,
		})
		out := httptest.NewRecorder()
		enroll(out, httptest.NewRequest(http.MethodPost, "/api/v1/edge/desktop-env/enroll", bytes.NewReader(raw)))
		return out
	}
	// The Mac's code cannot register the simulator, and the mismatch does
	// not burn it: the Mac still enrolls with the same code afterwards.
	mixed := enrollOne(macCode, desktop.BotDeviceKindIOSSimulator, "Alice MacBook")
	if mixed.Code != http.StatusBadRequest {
		t.Fatalf("a code for another computer status=%d body=%s", mixed.Code, mixed.Body.String())
	}
	mac := enrollOne(macCode, desktop.BotDeviceKindMacOS, "Alice MacBook")
	if mac.Code != http.StatusCreated && mac.Code != http.StatusOK {
		t.Fatalf("mac enroll status=%d body=%s", mac.Code, mac.Body.String())
	}
	sim := enrollOne(simCode, desktop.BotDeviceKindIOSSimulator, "Alice MacBook · iOS Simulator")
	if sim.Code != http.StatusCreated && sim.Code != http.StatusOK {
		t.Fatalf("simulator enroll status=%d body=%s", sim.Code, sim.Body.String())
	}
	macNode := nodeByID(t, reg, mac)
	simNode := nodeByID(t, reg, sim)
	if macNode.Name != "Alice MacBook" || macNode.DeviceKind != desktop.BotDeviceKindMacOS {
		t.Fatalf("mac node %+v", macNode)
	}
	if simNode.Name != "Alice MacBook · iOS Simulator" || simNode.DeviceKind != desktop.BotDeviceKindIOSSimulator {
		t.Fatalf("simulator node %+v", simNode)
	}
	if macNode.ID == simNode.ID {
		t.Fatal("two computers must be two nodes")
	}
	if macNode.OwnerUserID != "u-alice" || simNode.OwnerUserID != "u-alice" {
		t.Fatalf("owners %q %q", macNode.OwnerUserID, simNode.OwnerUserID)
	}
}

func nodeByID(t *testing.T, reg *edgenode.Registry, rec *httptest.ResponseRecorder) edgenode.Node {
	t.Helper()
	var out struct {
		NodeID string `json:"node_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(context.Background(), out.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	return node
}
