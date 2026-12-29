package edgenode

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/edgelink"
)

// A node enrolled as srv-only (私有云端服务) that later got desktopd
// installed keeps its identity, secrets and srv link when the Hub adopts the
// desktop the tunnel probe verified.
func TestAdoptDesktopdUpgradesASrvOnlyNode(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	settings := &memSettings{}
	reg := NewRegistry(settings)
	ctx := context.Background()
	code, err := reg.IssueCode(ctx, "tenant-a", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	before, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if before.HasDesktopd || !before.HasSrv {
		t.Fatalf("enrolled node desktop=%v srv=%v", before.HasDesktopd, before.HasSrv)
	}
	adopted, err := reg.AdoptDesktopd(ctx, enrolled.NodeID, "desk-key")
	if err != nil {
		t.Fatal(err)
	}
	if !adopted.HasDesktopd || !adopted.HasSrv || adopted.DesktopdKey != "desk-key" || adopted.SrvAdmin != "srv-admin" {
		t.Fatalf("adopted node = %+v", adopted)
	}
	if adopted.SecretHash != before.SecretHash || adopted.HubTokenHash != before.HubTokenHash || adopted.OwnerUserID != before.OwnerUserID {
		t.Fatal("adoption changed the node identity or secrets")
	}
	// A restarted Hub sees the upgraded record, and the node secret still
	// authenticates.
	fresh := NewRegistry(settings)
	stored, err := fresh.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.HasDesktopd || stored.DesktopdKey != "desk-key" {
		t.Fatalf("persisted node = %+v", stored)
	}
	if _, err := fresh.Authenticate(ctx, enrolled.NodeID, enrolled.NodeSecret); err != nil {
		t.Fatal(err)
	}
	// Adopting the same key again is a no-op.
	again, err := fresh.AdoptDesktopd(ctx, enrolled.NodeID, "desk-key")
	if err != nil || !again.HasDesktopd || again.DesktopdKey != "desk-key" {
		t.Fatalf("idempotent adopt = %+v err=%v", again, err)
	}
	// A desktopd key rotated after adoption is taken.
	rekeyed, err := fresh.AdoptDesktopd(ctx, enrolled.NodeID, "desk-key-2")
	if err != nil || !rekeyed.HasDesktopd || rekeyed.DesktopdKey != "desk-key-2" {
		t.Fatalf("rekeyed adopt = %+v err=%v", rekeyed, err)
	}
}

func TestAdoptDesktopdRejectsInvalidInputsAndDesktopOnlyNodes(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	reg := NewRegistry(&memSettings{})
	ctx := context.Background()
	if _, err := reg.AdoptDesktopd(ctx, "missing-node", "desk-key"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown node err = %v", err)
	}
	srvCode, err := reg.IssueCode(ctx, "tenant-a", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	srvNode, err := reg.Enroll(ctx, srvCode.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.AdoptDesktopd(ctx, srvNode.NodeID, "   "); err == nil {
		t.Fatal("an empty desktopd key was accepted")
	}
	if _, err := reg.AdoptDesktopd(ctx, srvNode.NodeID, strings.Repeat("k", 4097)); err == nil {
		t.Fatal("an oversized desktopd key was accepted")
	}
	// A desktop-only node has no srv link to keep; adoption is only for a
	// srv node that gained a desktop.
	deskCode, err := reg.IssueCode(ctx, "tenant-a", "desk-box")
	if err != nil {
		t.Fatal(err)
	}
	deskNode, err := reg.Enroll(ctx, deskCode.Code, "desk-key", "", "v1", true, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.AdoptDesktopd(ctx, deskNode.NodeID, "other-key"); err == nil {
		t.Fatal("a desktop-only node was adopted")
	}
	current, err := reg.Lookup(ctx, deskNode.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if current.DesktopdKey != "desk-key" {
		t.Fatalf("rejected adoption changed the key to %q", current.DesktopdKey)
	}
}

func desktopdProbeServer(t *testing.T, healthStatus int, healthHits, versionHits *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			if healthHits != nil {
				healthHits.Add(1)
			}
			if healthStatus != http.StatusOK {
				http.Error(w, "unhealthy", healthStatus)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"version":"1.2.3"}`))
		case "/version":
			if versionHits != nil {
				versionHits.Add(1)
			}
			_, _ = w.Write([]byte(`{"version":"8.8.0.1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func attachProbeTunnel(t *testing.T, reg *Registry, broker *Broker, node Node, desktopdAddr string) {
	t.Helper()
	left, right := net.Pipe()
	t.Cleanup(func() { _ = left.Close() })
	go func() {
		_ = edgelink.Serve(left, map[string]string{
			edgelink.TargetDesktopd: desktopdAddr,
			edgelink.TargetSrv:      desktopdAddr,
		})
	}()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = broker.Attach(ctx, node, right) }()
}

func waitForProbeVersion(t *testing.T, broker *Broker, node Node, wantSubstr string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		live := node
		broker.ApplyLive(&live)
		if strings.Contains(live.Version, wantSubstr) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("probe did not report %q, live version=%q", wantSubstr, live.Version)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A srv-only node whose tunnel actually reaches a healthy desktopd is the
// proof the Hub waits for: the probe reports it live and asks for adoption.
func TestProbeAdoptsDesktopdBehindASrvOnlyTunnel(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	var healthHits, versionHits atomic.Int32
	desktopd := desktopdProbeServer(t, http.StatusOK, &healthHits, &versionHits)
	reg := NewRegistry(&memSettings{})
	ctx := context.Background()
	code, err := reg.IssueCode(ctx, "tenant-a", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.HasDesktopd {
		t.Fatal("fixture node enrolled with a desktop")
	}
	broker := NewBroker(reg)
	adopted := make(chan string, 1)
	broker.OnDesktopdLive = func(tenantID, nodeID string) {
		adopted <- tenantID + "\x00" + nodeID
	}
	attachProbeTunnel(t, reg, broker, node, desktopd.Listener.Addr().String())
	select {
	case got := <-adopted:
		if got != "tenant-a\x00"+node.ID {
			t.Fatalf("adoption notice %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not report a live desktopd")
	}
	if healthHits.Load() == 0 {
		t.Fatal("desktopd health was never probed")
	}
	waitForProbeVersion(t, broker, node, "desktopd 1.2.3")
}

// Without a stored key there is nothing to authenticate desktopd with, so a
// srv-only node is never probed for desktopd (the srv probe still runs).
func TestProbeSkipsDesktopdWithoutAKey(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	var healthHits, versionHits atomic.Int32
	desktopd := desktopdProbeServer(t, http.StatusOK, &healthHits, &versionHits)
	reg := NewRegistry(&memSettings{})
	ctx := context.Background()
	code, err := reg.IssueCode(ctx, "tenant-a", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	broker := NewBroker(reg)
	adopted := make(chan struct{}, 1)
	broker.OnDesktopdLive = func(_, _ string) { adopted <- struct{}{} }
	attachProbeTunnel(t, reg, broker, node, desktopd.Listener.Addr().String())
	waitForProbeVersion(t, broker, node, "srv 8.8.0.1")
	if healthHits.Load() != 0 {
		t.Fatalf("desktopd was probed %d times without a key", healthHits.Load())
	}
	select {
	case <-adopted:
		t.Fatal("a node without a desktopd key was adopted")
	default:
	}
}

// A srv-only botnode that connects before its desktopd finished starting is
// re-probed on the bounded schedule: the first health answer is unhealthy,
// a later retry finds desktopd healthy and asks for adoption without another
// reconnect.
func TestProbeRetriesDesktopdAdoptionAfterAStartupRace(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	var healthHits atomic.Int32
	desktopd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			if healthHits.Add(1) == 1 {
				http.Error(w, "starting", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"version":"1.2.3"}`))
		case "/version":
			_, _ = w.Write([]byte(`{"version":"8.8.0.1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer desktopd.Close()
	reg := NewRegistry(&memSettings{})
	ctx := context.Background()
	code, err := reg.IssueCode(ctx, "tenant-a", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	broker := NewBroker(reg)
	broker.adoptRetryDelays = []time.Duration{20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond}
	adopted := make(chan string, 1)
	broker.OnDesktopdLive = func(tenantID, nodeID string) {
		adopted <- tenantID + "\x00" + nodeID
	}
	attachProbeTunnel(t, reg, broker, node, desktopd.Listener.Addr().String())
	select {
	case got := <-adopted:
		if got != "tenant-a\x00"+node.ID {
			t.Fatalf("adoption notice %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a desktopd that became healthy after attach was never adopted")
	}
	if healthHits.Load() < 2 {
		t.Fatalf("desktopd health was probed %d times, want a retry", healthHits.Load())
	}
	waitForProbeVersion(t, broker, node, "desktopd 1.2.3")
}

// The retry schedule is bounded: when desktopd stays unhealthy every probe
// fails, no adoption is asked for, and the loop stops after its last delay.
func TestProbeRetriesAreBoundedWhenDesktopdStaysUnhealthy(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	var healthHits, versionHits atomic.Int32
	desktopd := desktopdProbeServer(t, http.StatusUnauthorized, &healthHits, &versionHits)
	reg := NewRegistry(&memSettings{})
	ctx := context.Background()
	code, err := reg.IssueCode(ctx, "tenant-a", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	broker := NewBroker(reg)
	broker.adoptRetryDelays = []time.Duration{15 * time.Millisecond, 15 * time.Millisecond}
	adopted := make(chan struct{}, 1)
	broker.OnDesktopdLive = func(_, _ string) { adopted <- struct{}{} }
	attachProbeTunnel(t, reg, broker, node, desktopd.Listener.Addr().String())
	waitForProbeVersion(t, broker, node, "srv 8.8.0.1")
	deadline := time.Now().Add(2 * time.Second)
	for healthHits.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := healthHits.Load(); got != 3 {
		t.Fatalf("desktopd health was probed %d times, want the first probe plus two retries", got)
	}
	time.Sleep(40 * time.Millisecond)
	if got := healthHits.Load(); got != 3 {
		t.Fatalf("the retry loop kept probing after its schedule: %d hits", got)
	}
	select {
	case <-adopted:
		t.Fatal("an unhealthy desktopd was adopted")
	default:
	}
}

// A stored key is not proof on its own: a srv-only botnode still reports one
// while BOTNODE_DESKTOPD_ADDR=off routes nothing to desktopd. An unhealthy
// health answer keeps the node srv-only.
func TestProbeDoesNotAdoptAnUnhealthyDesktopd(t *testing.T) {
	t.Setenv("HUB_EDGE_NODES", "on")
	var healthHits, versionHits atomic.Int32
	desktopd := desktopdProbeServer(t, http.StatusUnauthorized, &healthHits, &versionHits)
	reg := NewRegistry(&memSettings{})
	ctx := context.Background()
	code, err := reg.IssueCode(ctx, "tenant-a", "srv-box")
	if err != nil {
		t.Fatal(err)
	}
	enrolled, err := reg.Enroll(ctx, code.Code, "desk-key", "srv-admin", "v1", false, true, "")
	if err != nil {
		t.Fatal(err)
	}
	node, err := reg.Lookup(ctx, enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	broker := NewBroker(reg)
	adopted := make(chan struct{}, 1)
	broker.OnDesktopdLive = func(_, _ string) { adopted <- struct{}{} }
	attachProbeTunnel(t, reg, broker, node, desktopd.Listener.Addr().String())
	waitForProbeVersion(t, broker, node, "srv 8.8.0.1")
	if healthHits.Load() == 0 {
		t.Fatal("desktopd health was not probed")
	}
	select {
	case <-adopted:
		t.Fatal("an unhealthy desktopd was adopted")
	default:
	}
}
