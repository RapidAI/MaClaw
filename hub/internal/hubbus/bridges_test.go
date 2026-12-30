package hubbus

import (
	"context"
	"errors"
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

func TestDispatchInboundAllowsRejectAndRevokeAfterScopeRevokedSync(t *testing.T) {
	ctx := context.Background()
	db := openHubDB(t)
	st := NewStore(db, db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	bus := NewLocalBus("hub_a", st, nil)
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)

	_ = st.ReplaceSnapshot(ctx, 1, 1,
		[]cb.PolicyRule{
			{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "agent_share", Enabled: true, RequireMutualTrust: true},
			{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "agent_share", Enabled: true, RequireMutualTrust: true},
		},
		[]cb.ScopeRecord{
			{ScopeID: "share_revoked_1", Topic: cb.TopicAgentShare, OwnerHubID: "hub_a", OwnerUserID: "alice", Status: cb.ScopeStatusRevoked, UpdatedAt: stamp},
		},
		[]cb.ScopeMember{
			{ScopeID: "share_revoked_1", HubID: "hub_a", UserID: "alice", Role: "inviter", Permissions: "read", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "share_revoked_1", HubID: "hub_b", UserID: "bob", Role: "invitee", Permissions: "provide", Status: cb.MemberActive, UpdatedAt: stamp},
		},
		now,
	)
	_ = bus.ReloadSnapshot(ctx)

	var handled []string
	if err := MountStandardExecutors(bus, StandardHandlers{
		AgentShare: func(_ context.Context, _ cb.AuthzContext, env cb.BusEnvelope) (cb.BusResponse, error) {
			handled = append(handled, env.Kind)
			return cb.BusResponse{OK: true}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Inbound reject decision arriving after HubCenter already synced ScopeStatusRevoked must still deliver.
	rejectEnv := cb.BusEnvelope{
		EnvelopeID: "env_reject_race",
		Topic:      cb.TopicAgentShare,
		Kind:       cb.KindAgentShareDecision,
		ScopeID:    "share_revoked_1",
		From:       cb.BusAddress{HubID: "hub_b", UserID: "bob"},
		To:         cb.BusAddress{HubID: "hub_a", UserID: "alice"},
		CreatedAt:  now,
		TTLSec:     300,
		Payload:    cb.AgentShareEventPayload{ShareID: "share_revoked_1", EventType: "reject"},
	}
	if ack := bus.DispatchInbound(ctx, rejectEnv); ack.Status != "delivered" {
		t.Fatalf("expected reject decision to deliver despite synced revoked scope, got %+v", ack)
	}

	// 2. Inbound revoke notification arriving after HubCenter already synced ScopeStatusRevoked must still deliver.
	revokeEnv := cb.BusEnvelope{
		EnvelopeID: "env_revoke_race",
		Topic:      cb.TopicAgentShare,
		Kind:       cb.KindAgentShareTokenRevoke,
		ScopeID:    "share_revoked_1",
		From:       cb.BusAddress{HubID: "hub_b", UserID: "bob"},
		To:         cb.BusAddress{HubID: "hub_a", UserID: "alice"},
		CreatedAt:  now,
		TTLSec:     300,
		Payload:    cb.AgentShareEventPayload{ShareID: "share_revoked_1", Note: "revoke"},
	}
	if ack := bus.DispatchInbound(ctx, revokeEnv); ack.Status != "delivered" {
		t.Fatalf("expected revoke event to deliver despite synced revoked scope, got %+v", ack)
	}

	// 3. Regular data/sync events on a revoked scope MUST still be rejected.
	syncEnv := cb.BusEnvelope{
		EnvelopeID: "env_sync_blocked",
		Topic:      cb.TopicAgentShare,
		Kind:       cb.KindAgentShareModelsSync,
		ScopeID:    "share_revoked_1",
		From:       cb.BusAddress{HubID: "hub_b", UserID: "bob"},
		To:         cb.BusAddress{HubID: "hub_a", UserID: "alice"},
		CreatedAt:  now,
		TTLSec:     300,
		Payload:    cb.AgentShareEventPayload{ShareID: "share_revoked_1"},
	}
	if ack := bus.DispatchInbound(ctx, syncEnv); ack.Status != "rejected" || ack.ErrorCode != cb.ErrCodeScopeRevoked {
		t.Fatalf("expected models_sync on revoked scope to be rejected with BUS_SCOPE_REVOKED, got %+v", ack)
	}
	if len(handled) != 2 {
		t.Fatalf("expected 2 delivered handlers (reject + revoke), got %v", handled)
	}

	// 4. Non-member sender on a revoked scope MUST still be rejected.
	spoofEnv := cb.BusEnvelope{
		EnvelopeID: "env_revoke_spoof",
		Topic:      cb.TopicAgentShare,
		Kind:       cb.KindAgentShareTokenRevoke,
		ScopeID:    "share_revoked_1",
		From:       cb.BusAddress{HubID: "hub_b", UserID: "mallory"},
		To:         cb.BusAddress{HubID: "hub_a", UserID: "alice"},
		CreatedAt:  now,
		TTLSec:     300,
		Payload:    cb.AgentShareEventPayload{ShareID: "share_revoked_1", Note: "revoke"},
	}
	if ack := bus.DispatchInbound(ctx, spoofEnv); ack.Status != "rejected" {
		t.Fatalf("expected non-member revoke on revoked scope to be rejected, got %+v", ack)
	}
}

func TestDispatchInboundRetryableFailureClearsDedup(t *testing.T) {
	ctx := context.Background()
	db := openHubDB(t)
	st := NewStore(db, db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	bus := NewLocalBus("hub_a", st, nil)
	now := time.Now().UTC()
	_ = st.ReplaceSnapshot(ctx, 1, 1,
		[]cb.PolicyRule{
			{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "agent_share", Enabled: true, RequireMutualTrust: true},
			{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "agent_share", Enabled: true, RequireMutualTrust: true},
		}, nil, nil, now,
	)
	_ = bus.ReloadSnapshot(ctx)

	attempts := 0
	if err := MountStandardExecutors(bus, StandardHandlers{
		AgentShare: func(_ context.Context, _ cb.AuthzContext, _ cb.BusEnvelope) (cb.BusResponse, error) {
			attempts++
			if attempts == 1 {
				return cb.BusResponse{OK: false}, errors.New("transient db lock")
			}
			return cb.BusResponse{OK: true}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	env := cb.BusEnvelope{
		EnvelopeID: "env_retry_1",
		Topic:      cb.TopicAgentShare,
		Kind:       cb.KindAgentShareRequest,
		ScopeID:    "share_retry_1",
		From:       cb.BusAddress{HubID: "hub_b", UserID: "bob"},
		To:         cb.BusAddress{HubID: "hub_a", UserID: "alice"},
		CreatedAt:  now,
		TTLSec:     300,
		Payload:    cb.AgentShareEventPayload{ShareID: "share_retry_1", EventType: "request"},
	}
	if ack := bus.DispatchInbound(ctx, env); ack.Status != "retryable" {
		t.Fatalf("expected first attempt to be retryable, got %+v", ack)
	}
	if ack := bus.DispatchInbound(ctx, env); ack.Status != "delivered" || attempts != 2 {
		t.Fatalf("expected second attempt to re-execute and deliver, ack=%+v attempts=%d", ack, attempts)
	}
}
