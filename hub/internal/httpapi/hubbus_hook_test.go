package httpapi

import (
	"context"
	"database/sql"
	"testing"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/agentshare"
	"github.com/RapidAI/CodeClaw/hub/internal/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/remotecontrol"
	_ "modernc.org/sqlite"
)

func TestDualRunAgentShareEventPersistsRevokeAndModels(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	st := hubbus.NewStore(db, db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	bus := hubbus.NewLocalBus("hub_a", st, nil)
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	_ = st.ReplaceSnapshot(ctx, 1, 1,
		[]cb.PolicyRule{
			{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "agent_share", Enabled: true, RequireMutualTrust: true},
			{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "agent_share", Enabled: true, RequireMutualTrust: true},
		},
		[]cb.ScopeRecord{
			{ScopeID: "share_dual_1", Topic: cb.TopicAgentShare, OwnerHubID: "hub_a", OwnerUserID: "alice", Status: cb.ScopeStatusAccepted, UpdatedAt: stamp},
		},
		[]cb.ScopeMember{
			{ScopeID: "share_dual_1", HubID: "hub_a", UserID: "alice", Role: "provider", Permissions: "provide", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "share_dual_1", HubID: "hub_b", UserID: "bob", Role: "consumer", Permissions: "read", Status: cb.MemberActive, UpdatedAt: stamp},
		},
		now,
	)
	_ = bus.ReloadSnapshot(ctx)

	ConfigureHubBus(bus)
	defer ConfigureHubBus(nil)

	rel := &agentshare.Relation{
		ID:             "share_dual_1",
		ProviderUserID: "alice",
		ProviderName:   "AliceAI",
		ConsumerUserID: "bob",
	}
	dualRunAgentShareEvent(ctx, rel, "models_updated", "hub_b", "bob", "", "", []agentshare.ExposedModel{
		{ExposedModelID: "gpt-4o", DisplayName: "GPT-4o", Enabled: true},
		{ExposedModelID: "disabled-model", DisplayName: "Disabled", Enabled: false},
	})
	dualRunAgentShareEvent(ctx, rel, "pause", "hub_b", "bob", "", "", nil)
	dualRunAgentShareEvent(ctx, rel, "resume", "hub_b", "bob", "", "", nil)
	dualRunAgentShareEvent(ctx, rel, "revoke", "hub_b", "bob", "", "", nil)

	pending, err := st.FetchPendingOutbox(ctx, 10, time.Now().UTC().Add(time.Second))
	if err != nil || len(pending) != 4 {
		t.Fatalf("expected 4 durable dual-run outbox envelopes, got %d err=%v", len(pending), err)
	}
	wantKinds := []string{
		cb.KindAgentShareModelsSync,
		cb.KindAgentShareTokenRevoke,
		cb.KindAgentShareTokenIssue,
		cb.KindAgentShareTokenRevoke,
	}
	for i, want := range wantKinds {
		if pending[i].Kind != want {
			t.Fatalf("envelope[%d] kind=%s want=%s", i, pending[i].Kind, want)
		}
	}
	if ap, ok := pending[0].Payload.(cb.AgentShareEventPayload); !ok || len(ap.Models) != 1 || ap.Models[0].ModelID != "gpt-4o" {
		t.Fatalf("expected only enabled model gpt-4o in models_updated payload, got %+v", pending[0].Payload)
	}
}

func TestDualRunAgentShareDecisionAndConsumerRevoke(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	st := hubbus.NewStore(db, db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	bus := hubbus.NewLocalBus("hub_a", st, nil)
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	_ = st.ReplaceSnapshot(ctx, 1, 1,
		[]cb.PolicyRule{
			{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "agent_share", Enabled: true, RequireMutualTrust: true},
			{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "agent_share", Enabled: true, RequireMutualTrust: true},
		},
		[]cb.ScopeRecord{
			{ScopeID: "share_pend_accept", Topic: cb.TopicAgentShare, OwnerHubID: "hub_b", OwnerUserID: "bob", Status: cb.ScopeStatusPending, UpdatedAt: stamp},
			{ScopeID: "share_pend_reject", Topic: cb.TopicAgentShare, OwnerHubID: "hub_b", OwnerUserID: "bob", Status: cb.ScopeStatusPending, UpdatedAt: stamp},
			{ScopeID: "share_cons_revoke", Topic: cb.TopicAgentShare, OwnerHubID: "hub_a", OwnerUserID: "alice", Status: cb.ScopeStatusAccepted, UpdatedAt: stamp},
		},
		[]cb.ScopeMember{
			{ScopeID: "share_pend_accept", HubID: "hub_a", UserID: "alice", Role: "invitee", Permissions: "provide", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "share_pend_accept", HubID: "hub_b", UserID: "bob", Role: "inviter", Permissions: "read", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "share_pend_reject", HubID: "hub_a", UserID: "alice", Role: "invitee", Permissions: "provide", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "share_pend_reject", HubID: "hub_b", UserID: "bob", Role: "inviter", Permissions: "read", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "share_cons_revoke", HubID: "hub_a", UserID: "alice", Role: "inviter", Permissions: "read", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "share_cons_revoke", HubID: "hub_b", UserID: "bob", Role: "invitee", Permissions: "provide", Status: cb.MemberActive, UpdatedAt: stamp},
		},
		now,
	)
	_ = bus.ReloadSnapshot(ctx)

	ConfigureHubBus(bus)
	defer ConfigureHubBus(nil)

	// Provider accepts pending share with plain token (ProviderContact matches Scope invitee).
	dualRunAgentShareEvent(ctx, &agentshare.Relation{
		ID:              "share_pend_accept",
		ProviderUserID:  "usr_alice_internal",
		ProviderContact: "alice",
		ProviderName:    "AliceAI",
		ConsumerUserID:  "bob",
	}, "accept", "hub_b", "bob", "", "maclaw_as_test_token_123456", []agentshare.ExposedModel{
		{ExposedModelID: "deepseek-flash", DisplayName: "DeepSeek Flash", Enabled: true},
	})

	// Provider rejects pending share.
	dualRunAgentShareEvent(ctx, &agentshare.Relation{
		ID:              "share_pend_reject",
		ProviderUserID:  "usr_alice_internal",
		ProviderContact: "alice",
		ProviderName:    "AliceAI",
		ConsumerUserID:  "bob",
	}, "reject", "hub_b", "bob", "", "", nil)

	// Consumer revokes accepted share (From.UserID must be ConsumerUserID).
	dualRunAgentShareEvent(ctx, &agentshare.Relation{
		ID:             "share_cons_revoke",
		ProviderUserID: "bob",
		ConsumerUserID: "alice",
	}, "revoke_by_consumer", "hub_b", "bob", "", "", nil)

	pending, err := st.FetchPendingOutbox(ctx, 10, time.Now().UTC().Add(time.Second))
	if err != nil || len(pending) != 3 {
		t.Fatalf("expected 3 durable outbox envelopes (accept, reject, revoke_by_consumer), got %d err=%v", len(pending), err)
	}
	if pending[0].Kind != cb.KindAgentShareDecision {
		t.Fatalf("accept envelope kind=%s want=%s", pending[0].Kind, cb.KindAgentShareDecision)
	}
	if ap, ok := pending[0].Payload.(cb.AgentShareEventPayload); !ok || ap.TokenRef != "maclaw_as_test_token_123456" || ap.EventType != "accept" {
		t.Fatalf("unexpected accept payload: %+v", pending[0].Payload)
	}
	if pending[1].Kind != cb.KindAgentShareDecision {
		t.Fatalf("reject envelope kind=%s want=%s", pending[1].Kind, cb.KindAgentShareDecision)
	}
	if ap, ok := pending[1].Payload.(cb.AgentShareEventPayload); !ok || ap.EventType != "reject" {
		t.Fatalf("unexpected reject payload: %+v", pending[1].Payload)
	}
	if pending[2].Kind != cb.KindAgentShareTokenRevoke || pending[2].From.UserID != "alice" {
		t.Fatalf("unexpected revoke_by_consumer envelope: kind=%s from=%+v", pending[2].Kind, pending[2].From)
	}
	if ap, ok := pending[2].Payload.(cb.AgentShareEventPayload); !ok || ap.Note != "revoke_by_consumer" {
		t.Fatalf("unexpected revoke_by_consumer payload: %+v", pending[2].Payload)
	}
}

type mockDirTransport struct {
	cands []cb.DirectoryCandidate
}

func (m mockDirTransport) SendBatch(context.Context, []cb.BusEnvelope) ([]cb.EnvelopeResult, error) {
	return nil, nil
}

func (m mockDirTransport) Request(_ context.Context, env cb.BusEnvelope, _ time.Duration) (cb.BusResponse, error) {
	if env.Topic == cb.TopicDirectory && env.Kind == cb.KindDirectoryResolve {
		return cb.BusResponse{OK: true, Payload: cb.DirectoryResolvePayload{Candidates: m.cands}}, nil
	}
	return cb.BusResponse{OK: false}, nil
}

func TestTrySendCrossHubCollabInviteSingleAndAmbiguous(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	st := hubbus.NewStore(db, db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	_ = st.ReplaceSnapshot(ctx, 1, 1,
		[]cb.PolicyRule{
			{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "collab", Enabled: true, RequireMutualTrust: true},
			{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "collab", Enabled: true, RequireMutualTrust: true},
		}, nil, nil, now,
	)

	// Single remote match -> persists collab.invite into outbox.
	bus := hubbus.NewLocalBus("hub_a", st, mockDirTransport{
		cands: []cb.DirectoryCandidate{{Address: cb.BusAddress{HubID: "hub_b", TenantID: "t2", UserID: "bob@b"}}},
	})
	_ = bus.ReloadSnapshot(ctx)
	ConfigureHubBus(bus)
	defer ConfigureHubBus(nil)

	res, found, err := trySendCrossHubCollabInvite(ctx, "t1", "alice", "alice@a", "bob@b")
	if err != nil || !found || res["cross_hub"] != true || res["to_hub_id"] != "hub_b" {
		t.Fatalf("expected single cross-hub invite, res=%+v found=%v err=%v", res, found, err)
	}

	// Multiple matches -> returns ambiguous=true without silently picking first hub.
	busAmb := hubbus.NewLocalBus("hub_a", st, mockDirTransport{
		cands: []cb.DirectoryCandidate{
			{Address: cb.BusAddress{HubID: "hub_b", UserID: "bob@b"}},
			{Address: cb.BusAddress{HubID: "hub_c", UserID: "bob@b"}},
		},
	})
	_ = busAmb.ReloadSnapshot(ctx)
	ConfigureHubBus(busAmb)

	amb, found, err := trySendCrossHubCollabInvite(ctx, "t1", "alice", "alice@a", "bob@b")
	if err != nil || !found || amb["ambiguous"] != true {
		t.Fatalf("expected ambiguous candidates response, res=%+v found=%v err=%v", amb, found, err)
	}
}

func TestEmitRemoteControlDecisionUsesTargetAccountAsInvitee(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	st := hubbus.NewStore(db, db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	bus := hubbus.NewLocalBus("hub_b", st, nil)
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	_ = st.ReplaceSnapshot(ctx, 1, 1,
		[]cb.PolicyRule{
			{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: string(cb.TopicRemoteControl), Enabled: true, RequireMutualTrust: true},
			{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: string(cb.TopicRemoteControl), Enabled: true, RequireMutualTrust: true},
		},
		[]cb.ScopeRecord{
			{ScopeID: "grant_rc_1", Topic: cb.TopicRemoteControl, OwnerHubID: "hub_a", OwnerUserID: "usr_ctrl", Status: cb.ScopeStatusPending, UpdatedAt: stamp},
		},
		[]cb.ScopeMember{
			{ScopeID: "grant_rc_1", HubID: "hub_a", UserID: "usr_ctrl", Role: "inviter", Permissions: "control", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "grant_rc_1", HubID: "hub_b", UserID: "bob@example.com", Role: "invitee", Permissions: "control", Status: cb.MemberActive, UpdatedAt: stamp},
		},
		now,
	)
	_ = bus.ReloadSnapshot(ctx)
	ConfigureHubBus(bus)
	defer ConfigureHubBus(nil)

	grant := remotecontrol.Grant{
		ID:               "grant_rc_1",
		ControllerUserID: "usr_ctrl",
		TargetUserID:     "usr_bob_internal",
		TargetAccount:    "bob@example.com",
		TargetMachineID:  "m_target",
		FederationSecret: "fedcba9876543210fedcba9876543210",
		Permission:       "view",
	}
	// Pass an HTTP URL as dstHubOrURL; it must resolve to "hub_a" via the Scope ledger
	// without needing HubCenter contact discovery.
	if err := emitRemoteControlDecisionViaHubBus(ctx, grant, "https://hub-a.example.com", "accept", false); err != nil {
		t.Fatalf("expected target accept to resolve peer hub_a from Scope and pass invitee policy, got err=%v", err)
	}
	pending, err := st.FetchPendingOutbox(ctx, 5, time.Now().UTC().Add(time.Second))
	if err != nil || len(pending) != 1 || pending[0].From.UserID != "bob@example.com" || pending[0].To.HubID != "hub_a" {
		t.Fatalf("expected 1 outbox envelope from bob@example.com to hub_a, got len=%d err=%v", len(pending), err)
	}
	if dp, ok := pending[0].Payload.(cb.RemoteControlEventPayload); !ok || dp.StreamTicket != grant.FederationSecret {
		t.Fatalf("expected rc.decision payload to carry FederationSecret in StreamTicket, got %+v", pending[0].Payload)
	}

	// Verify dualRunRemoteControlInvite carries FederationSecret (StreamTicket) and ControllerHub (RelayURL).
	invGrant := remotecontrol.Grant{
		ID:                    "grant_rc_2",
		ControllerUserID:      "usr_bob_internal",
		ControllerMachineID:   "m_target",
		ControllerMachineName: "Bob-PC",
		ControllerHub:         "https://hub-b.example.com",
		FederationSecret:      "0123456789abcdef0123456789abcdef",
		Permission:            "control",
		ExpiresAt:             now.Add(24 * time.Hour),
	}
	if err := dualRunRemoteControlInvite(ctx, invGrant, "hub_a", "alice@example.com"); err != nil {
		t.Fatalf("expected rc.invite to enqueue, got err=%v", err)
	}
	pending, err = st.FetchPendingOutbox(ctx, 5, time.Now().UTC().Add(time.Second))
	if err != nil || len(pending) != 2 {
		t.Fatalf("expected 2 outbox envelopes, got %d err=%v", len(pending), err)
	}
	rp, ok := pending[1].Payload.(cb.RemoteControlEventPayload)
	if !ok || rp.StreamTicket != invGrant.FederationSecret || rp.RelayURL != invGrant.ControllerHub {
		t.Fatalf("expected rc.invite payload to carry StreamTicket and RelayURL, got %+v", pending[1].Payload)
	}
}

func TestDualRunDocGroupRevokeRecoversOwnerAndPeerHub(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	st := hubbus.NewStore(db, db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	bus := hubbus.NewLocalBus("hub_a", st, nil)
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	_ = st.ReplaceSnapshot(ctx, 1, 1,
		[]cb.PolicyRule{
			{ID: "p1", SrcHubID: "hub_a", DstHubID: "hub_b", Topic: string(cb.TopicDocGroup), Enabled: true, RequireMutualTrust: true},
			{ID: "p2", SrcHubID: "hub_b", DstHubID: "hub_a", Topic: string(cb.TopicDocGroup), Enabled: true, RequireMutualTrust: true},
		},
		[]cb.ScopeRecord{
			{ScopeID: "grp_doc_1", Topic: cb.TopicDocGroup, OwnerHubID: "hub_a", OwnerUserID: "usr_owner", Status: cb.ScopeStatusPending, UpdatedAt: stamp},
		},
		[]cb.ScopeMember{
			{ScopeID: "grp_doc_1", HubID: "hub_a", UserID: "usr_owner", Role: "inviter", Permissions: "publish", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "grp_doc_1", HubID: "hub_b", UserID: "bob@example.com", Role: "invitee", Permissions: "read", Status: cb.MemberActive, UpdatedAt: stamp},
		},
		now,
	)
	_ = bus.ReloadSnapshot(ctx)
	ConfigureHubBus(bus)
	defer ConfigureHubBus(nil)

	// Passing empty ownerUserID and an HTTP URL (like companionRelayGroupRevoke does)
	// must recover OwnerUserID and peer hub_b from the local Scope ledger.
	dualRunDocGroupEvent(ctx, "revoke", "grp_doc_1", "", "", "", "https://hub-b.example.com", "bob@example.com", "https://hub-a.example.com", "")

	pending, err := st.FetchPendingOutbox(ctx, 5, time.Now().UTC().Add(time.Second))
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected 1 doc_group.revoke outbox envelope, got %d err=%v", len(pending), err)
	}
	if pending[0].Kind != cb.KindDocGroupRevoke || pending[0].From.UserID != "usr_owner" || pending[0].To.HubID != "hub_b" {
		t.Fatalf("unexpected doc_group.revoke envelope: kind=%s from=%+v to=%+v", pending[0].Kind, pending[0].From, pending[0].To)
	}
	if dp, ok := pending[0].Payload.(cb.DocGroupEventPayload); !ok || dp.OriginURL != "https://hub-a.example.com" {
		t.Fatalf("expected doc_group.revoke payload to carry OriginURL, got %+v", pending[0].Payload)
	}
}
