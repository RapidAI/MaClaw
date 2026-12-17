package llmservice

import (
	"testing"
	"time"
)

func TestRegistryForOwnerViewFiltersGrantsAndReservationsWithoutMutatingSource(t *testing.T) {
	now := time.Now().UTC()
	reg := &Registry{
		ModelServiceGroups: []ModelServiceGroup{{ID: "paid", AccessPolicy: AccessPolicyGrantRequired}},
		Grants: []Grant{
			{ID: "u1-grant", UserID: "u1", Email: "u1@example.com", ServiceGroupID: "paid", CreditsTotal: 5, StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(24 * time.Hour)},
			{ID: "u2-grant", UserID: "u2", Email: "u2@example.com", ServiceGroupID: "paid", CreditsTotal: 7, StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(24 * time.Hour)},
		},
		BillingReservations: []BillingReservation{
			{RequestID: "r-u1", UserID: "u1", Email: "u1@example.com", ServiceGroupIDs: []string{"paid"}, Credits: 1, ExpiresAt: now.Add(time.Minute), CreatedAt: now},
			{RequestID: "r-u2", UserID: "u2", Email: "u2@example.com", ServiceGroupIDs: []string{"paid"}, Credits: 2, ExpiresAt: now.Add(time.Minute), CreatedAt: now},
		},
	}
	fullAllowed, fullPolicy, fullCode, fullMsg, fullAvailable, fullActive, fullAny := BillingEligibilityForServiceGroupsForUserID(reg, "u1", "u1@example.com", []string{"paid"}, now)
	view := RegistryForOwnerView(reg, "u1", "u1@example.com")
	if view == nil {
		t.Fatal("RegistryForOwnerView returned nil")
	}
	if len(view.Grants) != 1 || view.Grants[0].ID != "u1-grant" {
		t.Fatalf("owner grants = %+v, want only u1-grant", view.Grants)
	}
	if len(view.BillingReservations) != 1 || view.BillingReservations[0].RequestID != "r-u1" {
		t.Fatalf("owner reservations = %+v, want only r-u1", view.BillingReservations)
	}
	if len(reg.Grants) != 2 || len(reg.BillingReservations) != 2 {
		t.Fatalf("source registry was mutated: grants=%d reservations=%d", len(reg.Grants), len(reg.BillingReservations))
	}
	allowed, policy, code, msg, available, active, any := billingEligibilityForServiceGroups(view, newUserAccountRef("u1", "u1@example.com"), []string{"paid"}, now)
	if allowed != fullAllowed || policy != fullPolicy || code != fullCode || msg != fullMsg || available != fullAvailable || active != fullActive || any != fullAny {
		t.Fatalf("view eligibility = (%v,%q,%q,%q,%v,%v,%v), full = (%v,%q,%q,%q,%v,%v,%v)",
			allowed, policy, code, msg, available, active, any,
			fullAllowed, fullPolicy, fullCode, fullMsg, fullAvailable, fullActive, fullAny)
	}
	empty := RegistryForOwnerView(reg, "", "nobody@example.com")
	if len(empty.Grants) != 0 || len(empty.BillingReservations) != 0 {
		t.Fatalf("unknown owner view leaked rows: grants=%+v reservations=%+v", empty.Grants, empty.BillingReservations)
	}
}
