package llmservice

import "testing"

// time.LoadLocation re-reads the zoneinfo file on every call and never
// caches its own result, and normalizeBillingTimezone runs once per grant on
// every service-status resolve. The accepted zones must therefore be
// remembered, and only accepted ones: rejected input arrives from a client
// endpoint and must not grow the map.
func TestNormalizeBillingTimezoneRemembersAcceptedZonesOnly(t *testing.T) {
	const zone = "Asia/Shanghai"

	// Forget whatever an earlier test left behind.
	billingTimezoneCache.Delete(zone)

	if got := normalizeBillingTimezone(zone); got != zone {
		t.Fatalf("normalizeBillingTimezone(%q) = %q, want %q", zone, got, zone)
	}
	if _, ok := billingTimezoneCache.Load(zone); !ok {
		t.Fatal("an accepted zone must be remembered")
	}
	// The second call must be served from the remembered result.
	if got := normalizeBillingTimezone(zone); got != zone {
		t.Fatalf("normalizeBillingTimezone(%q) = %q on the cached path, want %q", zone, got, zone)
	}

	const rejected = "Not/AZone"
	billingTimezoneCache.Delete(rejected)
	if got := normalizeBillingTimezone(rejected); got != "" {
		t.Fatalf("normalizeBillingTimezone(%q) = %q, want an empty result", rejected, got)
	}
	if _, ok := billingTimezoneCache.Load(rejected); ok {
		t.Fatal("a rejected zone must not be remembered")
	}
}

// The trimmed form of an accepted zone is the same zone and must stay
// accepted on both the cold and the remembered path.
func TestNormalizeBillingTimezoneTrimsBeforeRemembering(t *testing.T) {
	const zone = "Europe/Berlin"
	billingTimezoneCache.Delete(zone)

	if got := normalizeBillingTimezone("  " + zone + "  "); got != zone {
		t.Fatalf("normalizeBillingTimezone with padding = %q, want %q", got, zone)
	}
	if _, ok := billingTimezoneCache.Load(zone); !ok {
		t.Fatal("the trimmed zone must be remembered under its canonical name")
	}
}
