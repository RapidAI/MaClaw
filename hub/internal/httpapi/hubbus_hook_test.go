package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/agentshare"
	"github.com/RapidAI/CodeClaw/hub/internal/hubbus"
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
	}
	dualRunAgentShareEvent(ctx, rel, "models_updated", "hub_b", "bob", []agentshare.ExposedModel{
		{ExposedModelID: "gpt-4o", DisplayName: "GPT-4o"},
	})
	dualRunAgentShareEvent(ctx, rel, "revoke", "hub_b", "bob", nil)

	pending, err := st.FetchPendingOutbox(ctx, 10, time.Now().UTC().Add(time.Second))
	if err != nil || len(pending) != 2 {
		t.Fatalf("expected 2 durable dual-run outbox envelopes, got %d err=%v", len(pending), err)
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

func TestLegacyFederationDisabledReturns410(t *testing.T) {
	t.Setenv("MACLAW_HUB_LEGACY_FEDERATION", "")
	ResetLegacyFederationOverride()
	if legacyFederationEnabled() {
		t.Fatalf("expected legacyFederationEnabled() default to be false")
	}
	SetLegacyFederationEnabled(false)
	defer ResetLegacyFederationOverride()

	// Agent share inbound request returns 410 Gone.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent-share/federation/requests", strings.NewReader("{}"))
	(&agentShareHTTPHandler{}).handleFederationRequest(rec, req)
	if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "LEGACY_FEDERATION_DISABLED") {
		t.Fatalf("expected 410 LEGACY_FEDERATION_DISABLED on agent-share request, got %d %s", rec.Code, rec.Body.String())
	}

	// Agent share inbound event returns 410 Gone.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/agent-share/federation/events", strings.NewReader("{}"))
	(&agentShareHTTPHandler{}).handleFederationEvent(rec, req)
	if rec.Code != http.StatusGone {
		t.Fatalf("expected 410 on agent-share event, got %d %s", rec.Code, rec.Body.String())
	}

	// Remote control federation control endpoints return 410 Gone.
	rc := remoteControlHandler{}
	for _, fn := range []http.HandlerFunc{rc.federationInvite, rc.federationProof, rc.federationDecision, rc.federationOp} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/remote-control/federation/test", strings.NewReader("{}"))
		fn(rec, req)
		if rec.Code != http.StatusGone {
			t.Fatalf("expected 410 on remote-control federation endpoint, got %d %s", rec.Code, rec.Body.String())
		}
	}
}
