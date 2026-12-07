package llmservice

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// The whole registry is one JSON document, so a single timestamp outside the
// range time.Time can encode (year 0 through 9999) makes every registry write
// fail and takes the tenant's grants, cards and billing down with it. The
// clamp keeps such a document writable instead of failing the whole tenant.
func TestRegistrySaveClampsOutOfRangeTimestamps(t *testing.T) {
	ctx := context.Background()
	system := newTestSystemSettings()
	outOfRange := time.Date(10000, time.January, 1, 0, 0, 0, 0, time.UTC)
	if outOfRange.Year() <= 9999 {
		t.Fatalf("test needs a year outside the encodable range, got %d", outOfRange.Year())
	}

	if err := SaveRegistry(ctx, system, &Registry{
		ModelServiceGroups: []ModelServiceGroup{{ID: "system-free", Name: "System Free", AccessPolicy: AccessPolicyFree}},
		Grants: []Grant{{
			ID: "overflow", Email: "owner@example.com", ServiceGroupID: "system-free",
			Source: "card", StartsAt: time.Now().UTC(), ExpiresAt: outOfRange,
			CreatedAt: outOfRange,
			UsageEvents: []CreditUsageEvent{{
				OccurredAt: outOfRange, CreditsUsed: 1,
			}},
		}},
	}); err != nil {
		t.Fatalf("SaveRegistry with an out-of-range timestamp: %v", err)
	}

	saved, err := LoadRegistry(ctx, system)
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	if _, err := json.Marshal(saved); err != nil {
		t.Fatalf("registry does not encode: %v", err)
	}
	if len(saved.Grants) != 1 {
		t.Fatalf("grant missing: %#v", saved.Grants)
	}
	grant := saved.Grants[0]
	if grant.ExpiresAt.Year() > 9999 {
		t.Fatalf("expiry %s was not clamped", grant.ExpiresAt)
	}
	if grant.CreatedAt.Year() > 9999 {
		t.Fatalf("created_at %s was not clamped", grant.CreatedAt)
	}
	if len(grant.UsageEvents) != 1 || grant.UsageEvents[0].OccurredAt.Year() > 9999 {
		t.Fatalf("usage event time %v was not clamped", grant.UsageEvents)
	}
}
