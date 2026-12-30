package hubbus

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

func TestDocGroupFanOutAndRemoteControlViewOnlyGuard(t *testing.T) {
	ctx := context.Background()
	db := openHubDB(t)
	st := NewStore(db, db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	bus := NewLocalBus("hub_a", st, nil)
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)

	var localDelivered int64
	if err := MountStandardExecutors(bus, StandardHandlers{
		DocGroup: func(_ context.Context, _ cb.AuthzContext, _ cb.BusEnvelope) (cb.BusResponse, error) {
			atomic.AddInt64(&localDelivered, 1)
			return cb.BusResponse{OK: true}, nil
		},
		RemoteControl: func(_ context.Context, _ cb.AuthzContext, _ cb.BusEnvelope) (cb.BusResponse, error) {
			return cb.BusResponse{OK: true}, nil
		},
		ValidateRemoteControl: ValidateRemoteControlOutbound,
	}); err != nil {
		t.Fatal(err)
	}

	_ = st.ReplaceSnapshot(ctx, 1, 1,
		[]cb.PolicyRule{
			{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "doc_group", Enabled: true, RequireMutualTrust: true},
			{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "doc_group", Enabled: true, RequireMutualTrust: true},
			{ID: "p3", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "remote_control", Enabled: true, RequireMutualTrust: true},
			{ID: "p4", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "remote_control", Enabled: true, RequireMutualTrust: true},
		},
		[]cb.ScopeRecord{
			{ScopeID: "grp_1", Topic: cb.TopicDocGroup, OwnerHubID: "hub_a", OwnerUserID: "alice", Status: cb.ScopeStatusAccepted, UpdatedAt: stamp},
			{ScopeID: "rc_1", Topic: cb.TopicRemoteControl, OwnerHubID: "hub_b", OwnerUserID: "bob", Status: cb.ScopeStatusAccepted, UpdatedAt: stamp},
		},
		[]cb.ScopeMember{
			{ScopeID: "grp_1", HubID: "hub_a", UserID: "alice", Role: "inviter", Permissions: "publish,send,read", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "grp_1", HubID: "hub_a", UserID: "a_peer", Role: "member", Permissions: "read", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "grp_1", HubID: "hub_b", UserID: "bob", Role: "member", Permissions: "read", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "grp_1", HubID: "hub_b", UserID: "removed_user", Role: "member", Permissions: "read", Status: cb.MemberRevoked, UpdatedAt: stamp},
			// View-only remote control grant.
			{ScopeID: "rc_1", HubID: "hub_a", UserID: "alice", Role: "controller", Permissions: "view", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "rc_1", HubID: "hub_b", UserID: "bob", Role: "target", Permissions: "view,control", Status: cb.MemberActive, UpdatedAt: stamp},
		},
		now,
	)
	_ = bus.ReloadSnapshot(ctx)

	// DocGroup EmitToScope: delivers locally to a_peer, queues cross-Hub to bob, skips removed_user and sender alice.
	dg := NewDocGroupBridge(bus)
	acks, err := dg.PublishShare(ctx, "grp_1", "doc_tok_1", cb.BusAddress{HubID: "hub_a", UserID: "alice"}, "alice@a")
	if err != nil {
		t.Fatal(err)
	}
	if len(acks) != 2 {
		t.Fatalf("expected 2 fan-out recipients (a_peer + bob), got %+v", acks)
	}
	if atomic.LoadInt64(&localDelivered) != 1 {
		t.Fatalf("expected 1 local fast-path delivery to a_peer, got %d", localDelivered)
	}
	pending, err := st.FetchPendingOutbox(ctx, 10, time.Now().UTC().Add(time.Second))
	if err != nil || len(pending) != 1 || pending[0].To.UserID != "bob" {
		t.Fatalf("expected 1 cross-Hub outbox envelope for bob, got %+v err=%v", pending, err)
	}

	// RemoteControl: view-only grant MUST be blocked when requesting control permission.
	rc := NewRemoteControlBridge(bus)
	if _, err := rc.RequestStreamTicket(ctx, "rc_1",
		cb.BusAddress{HubID: "hub_a", UserID: "alice"},
		cb.BusAddress{HubID: "hub_b", UserID: "bob"},
		"control", 2*time.Second,
	); cb.ErrorCodeOf(err) != cb.ErrCodeAuthzDenied {
		t.Fatalf("expected view-only grant control request denied with BUS_AUTHZ_DENIED, got %v", err)
	}
}
