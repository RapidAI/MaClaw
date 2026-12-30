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
