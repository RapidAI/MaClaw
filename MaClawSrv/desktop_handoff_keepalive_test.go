package main

import (
	"context"
	"testing"
	"time"
)


func isolateKeepaliveConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	old := desktopKeepaliveFile
	desktopKeepaliveFile = func() string { return dir + "/desktop_keepalive.json" }
	desktopKeepaliveMu.Lock()
	desktopKeepaliveCached = nil
	desktopKeepaliveLoaded = false
	desktopKeepaliveMu.Unlock()
	t.Cleanup(func() {
		desktopKeepaliveFile = old
		desktopKeepaliveMu.Lock()
		desktopKeepaliveCached = nil
		desktopKeepaliveLoaded = false
		desktopKeepaliveMu.Unlock()
	})
}

func TestHandoffKeepaliveShotsPendingHandoff(t *testing.T) {
	isolateKeepaliveConfig(t)
	key := desktopHandoffKey("tenant1", "user1", "inst1")
	desktopHandoff.Store(key, true)
	desktopHandoffAt.Store(key, time.Now())
	defer desktopHandoff.Delete(key)
	defer desktopHandoffAt.Delete(key)
	var shots []string
	old := desktopHandoffKeepaliveShot
	desktopHandoffKeepaliveShot = func(ctx context.Context, tenantID, userID, instanceID string) {
		shots = append(shots, tenantID+"/"+userID+"/"+instanceID)
	}
	defer func() { desktopHandoffKeepaliveShot = old }()
	desktopHandoffKeepaliveOnce(context.Background())
	if len(shots) != 1 || shots[0] != "tenant1/user1/inst1" {
		t.Fatalf("pending handoff did not get exactly one keepalive shot: %v", shots)
	}
}

func TestHandoffKeepaliveExpiredSkipsTheShot(t *testing.T) {
	isolateKeepaliveConfig(t)
	key := desktopHandoffKey("tenant1", "user1", "inst2")
	desktopHandoff.Store(key, true)
	desktopHandoffAt.Store(key, time.Now().Add(-desktopKeepaliveTTLFor("")-time.Minute))
	defer desktopHandoff.Delete(key)
	defer desktopHandoffAt.Delete(key)
	var shots int
	old := desktopHandoffKeepaliveShot
	desktopHandoffKeepaliveShot = func(ctx context.Context, tenantID, userID, instanceID string) { shots++ }
	defer func() { desktopHandoffKeepaliveShot = old }()
	desktopHandoffKeepaliveOnce(context.Background())
	if shots != 0 {
		t.Fatalf("expired handoff still kept alive: %d shots", shots)
	}
}

func TestHandoffKeepaliveDedupesPerUser(t *testing.T) {
	isolateKeepaliveConfig(t)
	for _, inst := range []string{"instA", "instB"} {
		key := desktopHandoffKey("tenant1", "user1", inst)
		desktopHandoff.Store(key, true)
		desktopHandoffAt.Store(key, time.Now())
		defer desktopHandoff.Delete(key)
		defer desktopHandoffAt.Delete(key)
	}
	var shots int
	old := desktopHandoffKeepaliveShot
	desktopHandoffKeepaliveShot = func(ctx context.Context, tenantID, userID, instanceID string) { shots++ }
	defer func() { desktopHandoffKeepaliveShot = old }()
	desktopHandoffKeepaliveOnce(context.Background())
	if shots != 1 {
		t.Fatalf("two handoffs of one user should share one shot, got %d", shots)
	}
}

func TestKeepaliveTTLResolution(t *testing.T) {
	isolateKeepaliveConfig(t)
	if got := desktopKeepaliveTTLFor("tenant-x"); got != 120*time.Minute {
		t.Fatalf("absent config should fall back to 120min, got %v", got)
	}
	value := 45
	if err := storeDesktopKeepaliveConfig(desktopKeepaliveConfig{DefaultMinutes: &value}); err != nil {
		t.Fatal(err)
	}
	if got := desktopKeepaliveTTLFor("tenant-x"); got != 45*time.Minute {
		t.Fatalf("stored default not honored: %v", got)
	}
	if err := storeDesktopKeepaliveConfig(desktopKeepaliveConfig{DefaultMinutes: &value, Tenants: map[string]int{"tenant-x": 30}}); err != nil {
		t.Fatal(err)
	}
	if got := desktopKeepaliveTTLFor("tenant-x"); got != 30*time.Minute {
		t.Fatalf("tenant override not honored: %v", got)
	}
	if got := desktopKeepaliveTTLFor("tenant-y"); got != 45*time.Minute {
		t.Fatalf("other tenants must keep the default: %v", got)
	}
	zero := 0
	if err := storeDesktopKeepaliveConfig(desktopKeepaliveConfig{DefaultMinutes: &zero}); err != nil {
		t.Fatal(err)
	}
	if got := desktopKeepaliveTTLFor("tenant-x"); got != 0 {
		t.Fatalf("zero disables the keepalive: %v", got)
	}
}
