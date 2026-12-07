package llmservice

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A tenant whose welcome benefit is a permanent limit card stores the
// year-9999 sentinel as that card's expiry. nextGrantStart must not use that
// sentinel as the queue anchor: adding the granted duration to it lands in
// year 10000, which time.Time.MarshalJSON rejects, so the whole registry
// document fails to encode and registration dies with ENROLL_FAILED.
func TestPermanentWelcomeLimitCardDoesNotOverflowInvitationGrantExpiry(t *testing.T) {
	ctx := context.Background()
	system := newTestSystemSettings()
	now := time.Now().UTC()

	if err := SaveRegistry(ctx, system, &Registry{
		ModelServiceGroups: []ModelServiceGroup{{ID: "system-free", Name: "System Free", AccessPolicy: AccessPolicyFree}},
		DefaultNewUserLimitCard: NewUserLimitCard{
			ServiceGroupIDs: []string{"system-free"},
		},
	}); err != nil {
		t.Fatalf("SaveRegistry: %v", err)
	}

	// The welcome limit card the new user receives at registration.
	card := Grant{
		ID: "welcome", Email: "owner@example.com", ServiceGroupID: "system-free",
		Source: "new_user_limit_card", StartsAt: now.Add(-time.Hour),
	}
	if err := SaveRegistry(ctx, system, &Registry{
		ModelServiceGroups: []ModelServiceGroup{{ID: "system-free", Name: "System Free", AccessPolicy: AccessPolicyFree}},
		DefaultNewUserLimitCard: NewUserLimitCard{
			ServiceGroupIDs: []string{"system-free"},
		},
		Grants: []Grant{card},
	}); err != nil {
		t.Fatalf("SaveRegistry welcome card: %v", err)
	}

	// The invitation-code grant must encode and must land on a real expiry.
	if err := GrantInvitationCodeBenefitForUserID(ctx, system, "", "owner@example.com", "ic_invite_1", "system-free", 30, 2000); err != nil {
		t.Fatalf("GrantInvitationCodeBenefitForUserID: %v", err)
	}

	saved, err := LoadRegistry(ctx, system)
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	var invite *Grant
	for i := range saved.Grants {
		if saved.Grants[i].Source == "invitation_code" {
			invite = &saved.Grants[i]
		}
	}
	if invite == nil {
		t.Fatalf("invitation_code grant missing: %#v", saved.Grants)
	}
	if invite.ExpiresAt.Year() > 9999 {
		t.Fatalf("invitation grant expiry %s is not JSON-encodable", invite.ExpiresAt)
	}
	if got := invite.ExpiresAt.Sub(invite.StartsAt); got != 30*24*time.Hour {
		t.Fatalf("invitation grant duration = %v, want 30 days", got)
	}
	// The stored document must round-trip: this is the exact failure the
	// registration path hit (json.Marshal on the whole registry).
	if _, err := json.Marshal(saved); err != nil {
		t.Fatalf("registry does not encode: %v", err)
	}
}

// A duration-only recharge card queues behind the active grants of its group,
// so it hits the same permanent-welcome-card anchor as the invitation path.
// Metered cards (credits > 0) always start immediately and never queue.
func TestPermanentWelcomeLimitCardDoesNotOverflowRedeemCardExpiry(t *testing.T) {
	ctx := context.Background()
	system := newTestSystemSettings()
	now := time.Now().UTC()
	code := strings.Repeat("C", CardCodeLength)

	if err := SaveRegistry(ctx, system, &Registry{
		ModelServiceGroups: []ModelServiceGroup{{ID: "system-free", Name: "System Free", AccessPolicy: AccessPolicyFree}},
		DefaultNewUserLimitCard: NewUserLimitCard{
			ServiceGroupIDs: []string{"system-free"},
		},
		Grants: []Grant{{
			ID: "welcome", Email: "owner@example.com", ServiceGroupID: "system-free",
			Source: "new_user_limit_card", StartsAt: now.Add(-time.Hour),
		}},
		Cards: []RechargeCard{{
			ID: "card-duration-only", CodeHash: HashCode(code),
			ServiceGroupIDs: []string{"system-free"},
			DurationDays:    30,
			CreatedAt:       now,
		}},
	}); err != nil {
		t.Fatalf("SaveRegistry: %v", err)
	}

	if _, err := RedeemCardForUserID(ctx, system, nil, "", "owner@example.com", code, "http://hub.test/api/llm/v1"); err != nil {
		t.Fatalf("RedeemCardForUserID: %v", err)
	}

	saved, err := LoadRegistry(ctx, system)
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	var redeemed *Grant
	for i := range saved.Grants {
		if saved.Grants[i].Source == "card" {
			redeemed = &saved.Grants[i]
		}
	}
	if redeemed == nil {
		t.Fatalf("card grant missing: %#v", saved.Grants)
	}
	if redeemed.ExpiresAt.Year() > 9999 {
		t.Fatalf("card grant expiry %s is not JSON-encodable", redeemed.ExpiresAt)
	}
	if got := redeemed.ExpiresAt.Sub(redeemed.StartsAt); got != 30*24*time.Hour {
		t.Fatalf("card grant duration = %v, want 30 days", got)
	}
	if _, err := json.Marshal(saved); err != nil {
		t.Fatalf("registry does not encode: %v", err)
	}
}
