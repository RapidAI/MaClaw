package hubs

import (
	"reflect"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func TestHubInstanceSyncFingerprintIgnoresHeartbeatTimestamps(t *testing.T) {
	now := time.Now().UTC()
	expires := now.Add(time.Hour)
	hub := &store.HubInstance{
		ID: "hub_fp_timestamps", Name: "Fingerprint Hub", BaseURL: "https://fp.example.com",
		CapabilitiesJSON: `{"user_count":2}`, Status: "online",
		CreatedAt: now, UpdatedAt: now, LastSeenAt: &now,
		DigitalEmployeeAuthorizationExpiresAt: &expires,
	}
	base := hubInstanceSyncFingerprint(hub)
	if base == "" {
		t.Fatal("fingerprint must not be empty")
	}
	if again := hubInstanceSyncFingerprint(hub); again != base {
		t.Fatalf("fingerprint is not deterministic: %q vs %q", base, again)
	}
	if got := hubInstanceSyncFingerprint(nil); got != "" {
		t.Fatalf("nil hub fingerprint = %q, want empty", got)
	}

	shanghai := time.FixedZone("UTC+8", 8*3600)
	same := *hub
	later := now.Add(time.Minute)
	same.LastSeenAt = &later
	same.UpdatedAt = later
	same.CreatedAt = now.In(shanghai)
	otherZoneExpires := expires.In(shanghai)
	same.DigitalEmployeeAuthorizationExpiresAt = &otherZoneExpires
	if got := hubInstanceSyncFingerprint(&same); got != base {
		t.Fatal("heartbeat timestamps and timezone-only differences must not change the fingerprint")
	}

	changed := *hub
	changed.CapabilitiesJSON = `{"user_count":3}`
	if hubInstanceSyncFingerprint(&changed) == base {
		t.Fatal("capabilities change did not change the fingerprint")
	}
	changed = *hub
	changed.BaseURL = "https://changed.example.com"
	if hubInstanceSyncFingerprint(&changed) == base {
		t.Fatal("base URL change did not change the fingerprint")
	}
	changed = *hub
	nextExpires := expires.Add(time.Minute)
	changed.DigitalEmployeeAuthorizationExpiresAt = &nextExpires
	if hubInstanceSyncFingerprint(&changed) == base {
		t.Fatal("authorization expiry change did not change the fingerprint")
	}
}

// Every replicated field must contribute to the fingerprint; a new
// HubInstance field that the manual/reflective writer does not handle would
// otherwise suppress the HA append when that field changes.
func TestHubInstanceSyncFingerprintCoversReplicatedFields(t *testing.T) {
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	expires := now.Add(time.Hour)
	base := &store.HubInstance{
		ID: "hub_fp_fields", Name: "Field Hub", BaseURL: "https://fields.example.com",
		Port: 9399, Visibility: "shared", Status: "online",
		CapabilitiesJSON: `{"user_count":1}`,
		CreatedAt:        now, UpdatedAt: now, LastSeenAt: &now,
		DigitalEmployeeAuthorizationExpiresAt: &expires,
	}
	baseFP := hubInstanceSyncFingerprint(base)
	ignored := map[string]bool{"LastSeenAt": true, "CreatedAt": true, "UpdatedAt": true}
	value := reflect.ValueOf(*base)
	typ := value.Type()
	for i := 0; i < value.NumField(); i++ {
		field := typ.Field(i)
		if ignored[field.Name] {
			continue
		}
		changed := *base
		cv := reflect.ValueOf(&changed).Elem().Field(i)
		switch cv.Kind() {
		case reflect.String:
			cv.SetString(cv.String() + "-changed")
		case reflect.Bool:
			cv.SetBool(!cv.Bool())
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			cv.SetInt(cv.Int() + 1)
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
			cv.SetUint(cv.Uint() + 1)
		case reflect.Pointer:
			next := expires.Add(time.Duration(i+1) * time.Minute)
			cv.Set(reflect.ValueOf(&next))
		default:
			t.Fatalf("unhandled HubInstance field %s kind %s", field.Name, cv.Kind())
		}
		if got := hubInstanceSyncFingerprint(&changed); got == baseFP {
			t.Errorf("field %s does not change the fingerprint", field.Name)
		}
	}
}
