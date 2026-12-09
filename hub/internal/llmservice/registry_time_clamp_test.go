package llmservice

import (
	"context"
	"encoding/json"
	"sync"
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

// The runtime cache hands every caller a registry clone, and the clone shares
// the cached slice elements. Two requests can therefore normalize the same
// entry at the same time, so a timestamp must be written back only when the
// clamp actually changed it. A replaced pointer is the observable form of
// that write.
func TestRegistryNormalizeKeepsUnchangedSharedTimestamps(t *testing.T) {
	redeemed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	created := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	reg := &Registry{
		ResetVouchers:       []ResetVoucher{{ID: "v1", IssuedAt: created, ExpiresAt: created, RedeemedAt: &redeemed}},
		BillingReservations: []BillingReservation{{RequestID: "r1", SentAt: created, ExpiresAt: created, CreatedAt: created}},
		BillingLedger:       []BillingLedgerEntry{{RequestID: "l1", CreatedAt: created}},
	}
	beforePointer := reg.ResetVouchers[0].RedeemedAt

	reg.Normalize()

	if reg.ResetVouchers[0].RedeemedAt != beforePointer {
		t.Fatal("Normalize replaced an unchanged voucher timestamp pointer")
	}
	if !reg.ResetVouchers[0].IssuedAt.Equal(created) {
		t.Fatalf("voucher issued_at = %v, want %v", reg.ResetVouchers[0].IssuedAt, created)
	}
	if !reg.BillingReservations[0].CreatedAt.Equal(created) {
		t.Fatalf("reservation created_at = %v, want %v", reg.BillingReservations[0].CreatedAt, created)
	}
	if !reg.BillingLedger[0].CreatedAt.Equal(created) {
		t.Fatalf("ledger created_at = %v, want %v", reg.BillingLedger[0].CreatedAt, created)
	}
}

// The same shared slice is normalized by concurrent requests. Run with -race,
// this fails when Normalize writes the timestamp back unconditionally.
func TestRegistryNormalizeOnSharedLedgerIsRaceFree(t *testing.T) {
	created := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	base := &Registry{BillingLedger: []BillingLedgerEntry{{RequestID: "l1", CreatedAt: created}}}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			clone := *base
			clone.Normalize()
		}()
	}
	wg.Wait()

	if !base.BillingLedger[0].CreatedAt.Equal(created) {
		t.Fatalf("shared ledger entry changed to %v", base.BillingLedger[0].CreatedAt)
	}
}
