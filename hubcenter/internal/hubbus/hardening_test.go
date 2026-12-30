package hubbus

import (
	"context"
	"fmt"
	"testing"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

func TestScopeCreateAntiSpamAndMetricsAndRelayLimit(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestCenterService(t)
	_ = svc.UpsertPolicy(ctx, cb.PolicyRule{SrcHubID: "*", DstHubID: "*", Topic: "collab", Enabled: true, RequireMutualTrust: false, RateLimitPerMin: 1000})

	// 30 unsolicited invites allowed, 31st blocked by anti-spam.
	now := time.Now().UTC()
	for i := 0; i < 31; i++ {
		res, err := svc.SendBatch(ctx, "hub_a", []cb.BusEnvelope{{
			EnvelopeID: fmt.Sprintf("spam_%d", i),
			Topic:      cb.TopicCollab,
			Kind:       cb.KindCollabInvite,
			ScopeID:    fmt.Sprintf("sc_spam_%d", i),
			From:       cb.BusAddress{HubID: "hub_a", UserID: "spammer"},
			To:         cb.BusAddress{HubID: "hub_b", UserID: fmt.Sprintf("victim_%d", i)},
			CreatedAt:  now,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if i < 30 && res[0].Status != "accepted" {
			t.Fatalf("invite %d unexpectedly denied: %+v", i, res[0])
		}
		if i == 30 && (res[0].Status != "denied" || res[0].ErrorCode != cb.ErrCodeRateLimited) {
			t.Fatalf("31st invite must be blocked by anti-spam, got %+v", res[0])
		}
	}

	m := svc.Metrics()
	if m.SentAccepted != 30 || m.SpamBlocked != 1 {
		t.Fatalf("unexpected metrics: %+v", m)
	}

	// Verify relay concurrency cap is enforced cleanly.
	var opened []*dataStreamSession
	for i := 0; i < cap(svc.relaySem); i++ {
		s, err := svc.OpenRelayStream(ctx, "hub_b", fmt.Sprintf("g_%d", i), "hub_a", "", "/upload")
		if err != nil {
			t.Fatalf("relay %d failed: %v", i, err)
		}
		opened = append(opened, s)
	}
	if _, err := svc.OpenRelayStream(ctx, "hub_b", "g_overflow", "hub_a", "", "/upload"); cb.ErrorCodeOf(err) != cb.ErrCodeRateLimited {
		t.Fatalf("expected relay overflow rejected with BUS_RATE_LIMITED, got %v", err)
	}
	for _, s := range opened {
		svc.closeRelayStream(s)
	}
	// After release, opening succeeds again.
	s, err := svc.OpenRelayStream(ctx, "hub_b", "g_after", "hub_a", "", "/upload")
	if err != nil {
		t.Fatalf("expected relay open to succeed after release: %v", err)
	}
	svc.closeRelayStream(s)
}

func TestSendBatchUpdatesScopeWithinSameBatchAndPauseKeepsScope(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestCenterService(t)
	_ = svc.UpsertPolicy(ctx, cb.PolicyRule{SrcHubID: "hub_a", DstHubID: "hub_b", Topic: "*", Enabled: true, RequireMutualTrust: true, RateLimitPerMin: 1000})
	_ = svc.UpsertPolicy(ctx, cb.PolicyRule{SrcHubID: "hub_b", DstHubID: "hub_a", Topic: "*", Enabled: true, RequireMutualTrust: true, RateLimitPerMin: 1000})

	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	_ = svc.UpsertScope(ctx,
		cb.ScopeRecord{ScopeID: "share_batch_1", Topic: cb.TopicAgentShare, OwnerHubID: "hub_a", OwnerUserID: "alice", Status: cb.ScopeStatusPending, UpdatedAt: stamp},
		[]cb.ScopeMember{
			{ScopeID: "share_batch_1", HubID: "hub_a", UserID: "alice", Role: "inviter", Permissions: "read", Status: cb.MemberActive, UpdatedAt: stamp},
			{ScopeID: "share_batch_1", HubID: "hub_b", UserID: "bob", Role: "invitee", Permissions: "provide", Status: cb.MemberActive, UpdatedAt: stamp},
		},
	)

	// 1. Same-batch [accept, models_sync]: accept must advance Scope to accepted
	// before models_sync is checked in the same SendBatch call.
	res, err := svc.SendBatch(ctx, "hub_b", []cb.BusEnvelope{
		{
			EnvelopeID: "env_batch_accept",
			Topic:      cb.TopicAgentShare,
			Kind:       cb.KindAgentShareDecision,
			ScopeID:    "share_batch_1",
			From:       cb.BusAddress{HubID: "hub_b", UserID: "bob"},
			To:         cb.BusAddress{HubID: "hub_a", UserID: "alice"},
			CreatedAt:  now,
			Payload:    cb.AgentShareEventPayload{ShareID: "share_batch_1", EventType: "accept"},
		},
		{
			EnvelopeID: "env_batch_models",
			Topic:      cb.TopicAgentShare,
			Kind:       cb.KindAgentShareModelsSync,
			ScopeID:    "share_batch_1",
			From:       cb.BusAddress{HubID: "hub_b", UserID: "bob"},
			To:         cb.BusAddress{HubID: "hub_a", UserID: "alice"},
			CreatedAt:  now,
			Payload:    cb.AgentShareEventPayload{ShareID: "share_batch_1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != "accepted" || res[1].Status != "accepted" {
		t.Fatalf("expected same-batch [accept, models_sync] both accepted, got %+v", res)
	}

	// 2. Same-batch [pause, resume]: pause must NOT revoke the Scope so resume succeeds.
	res2, err := svc.SendBatch(ctx, "hub_b", []cb.BusEnvelope{
		{
			EnvelopeID: "env_batch_pause",
			Topic:      cb.TopicAgentShare,
			Kind:       cb.KindAgentShareTokenRevoke,
			ScopeID:    "share_batch_1",
			From:       cb.BusAddress{HubID: "hub_b", UserID: "bob"},
			To:         cb.BusAddress{HubID: "hub_a", UserID: "alice"},
			CreatedAt:  now,
			Payload:    cb.AgentShareEventPayload{ShareID: "share_batch_1", Note: "pause"},
		},
		{
			EnvelopeID: "env_batch_resume",
			Topic:      cb.TopicAgentShare,
			Kind:       cb.KindAgentShareTokenIssue,
			ScopeID:    "share_batch_1",
			From:       cb.BusAddress{HubID: "hub_b", UserID: "bob"},
			To:         cb.BusAddress{HubID: "hub_a", UserID: "alice"},
			CreatedAt:  now,
			Payload:    cb.AgentShareEventPayload{ShareID: "share_batch_1", Note: "resume"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2[0].Status != "accepted" || res2[1].Status != "accepted" {
		t.Fatalf("expected same-batch [pause, resume] both accepted, got %+v", res2)
	}
}
