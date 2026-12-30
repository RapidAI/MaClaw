package hubbus

import (
	"context"
	"testing"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

func TestAgentShareAndCollabBridgesDurableOutbox(t *testing.T) {
	ctx := context.Background()
	db := openHubDB(t)
	st := NewStore(db, db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	bus := NewLocalBus("hub_a", st, nil)
	now := time.Now().UTC()

	// Seed mutual trust policies and an accepted agent_share scope.
	_ = st.ReplaceSnapshot(ctx, 1, 1,
		[]cb.PolicyRule{
			{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "agent_share", Enabled: true, RequireMutualTrust: true},
			{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "agent_share", Enabled: true, RequireMutualTrust: true},
			{ID: "p3", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "collab", Enabled: true, RequireMutualTrust: true},
			{ID: "p4", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "collab", Enabled: true, RequireMutualTrust: true},
		},
		[]cb.ScopeRecord{
			{ScopeID: "share_1", Topic: cb.TopicAgentShare, OwnerHubID: "hub_a", OwnerUserID: "alice", Status: cb.ScopeStatusAccepted, UpdatedAt: now.Format(time.RFC3339Nano)},
		},
		[]cb.ScopeMember{
			{ScopeID: "share_1", HubID: "hub_a", UserID: "alice", Role: "provider", Permissions: "provide", Status: cb.MemberActive, UpdatedAt: now.Format(time.RFC3339Nano)},
			{ScopeID: "share_1", HubID: "hub_b", UserID: "bob", Role: "consumer", Permissions: "read", Status: cb.MemberActive, UpdatedAt: now.Format(time.RFC3339Nano)},
		},
		now,
	)
	_ = bus.ReloadSnapshot(ctx)

	asb := NewAgentShareBridge(bus)
	ack, err := asb.EmitTokenIssue(ctx, "share_1",
		cb.BusAddress{HubID: "hub_a", UserID: "alice"},
		cb.BusAddress{HubID: "hub_b", UserID: "bob"},
		"OpenAI", "ref_tk1", "initial",
		[]cb.AgentShareModel{{ModelID: "gpt-4o", DisplayName: "GPT-4o"}},
	)
	if err != nil || ack.Status != "accepted" {
		t.Fatalf("EmitTokenIssue failed: ack=%+v err=%v", ack, err)
	}

	// Revoke MUST persist in outbox with PriorityControl and immediately revoke local scope.
	revAck, err := asb.EmitTokenRevoke(ctx, "share_1",
		cb.BusAddress{HubID: "hub_a", UserID: "alice"},
		cb.BusAddress{HubID: "hub_b", UserID: "bob"},
		"owner revoked",
	)
	if err != nil || revAck.Status != "accepted" {
		t.Fatalf("EmitTokenRevoke failed: ack=%+v err=%v", revAck, err)
	}

	// Subsequent models_sync on the revoked scope MUST be blocked before entering outbox.
	if _, err := asb.EmitModelsSync(ctx, "share_1",
		cb.BusAddress{HubID: "hub_a", UserID: "alice"},
		cb.BusAddress{HubID: "hub_b", UserID: "bob"},
		"OpenAI", nil,
	); cb.ErrorCodeOf(err) != cb.ErrCodeScopeRevoked {
		t.Fatalf("expected BUS_SCOPE_REVOKED after revoke, got %v", err)
	}

	// Verify both envelopes are durably stored with normalized payloads in SQLite outbox.
	pending, err := st.FetchPendingOutbox(ctx, 10, time.Now().UTC().Add(time.Second))
	if err != nil || len(pending) != 2 {
		t.Fatalf("expected 2 durable outbox envelopes, got %d err=%v", len(pending), err)
	}
	if pending[0].Priority != cb.PriorityControl {
		t.Fatalf("expected PriorityControl on token events, got %d", pending[0].Priority)
	}

	// Verify CollabBridge invite persists cleanly.
	clb := NewCollabBridge(bus)
	cAck, err := clb.Invite(ctx, "collab_99",
		cb.BusAddress{HubID: "hub_a", UserID: "alice", BotID: "bot_a"},
		cb.BusAddress{HubID: "hub_b", UserID: "bob", BotID: "bot_b"},
		"alice@a",
	)
	if err != nil || cAck.Status != "accepted" {
		t.Fatalf("CollabBridge.Invite failed: ack=%+v err=%v", cAck, err)
	}
}
