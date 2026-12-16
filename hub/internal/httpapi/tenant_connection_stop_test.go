package httpapi

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type recordingTenantConnectionStopper struct {
	tenantID string
}

func (s *recordingTenantConnectionStopper) StopTenantConnections(_ context.Context, tenantID string) {
	s.tenantID = tenantID
}

type recordingUserConnectionStopper struct {
	tenantID string
	userID   string
}

func (s *recordingUserConnectionStopper) StopUserConnections(_ context.Context, tenantID, userID string) {
	s.tenantID = tenantID
	s.userID = userID
}

func TestUserPurgerClosesUserConnections(t *testing.T) {
	stopper := &recordingUserConnectionStopper{}
	purger := &UserDataPurger{Connections: stopper}
	_, err := purger.PurgeAll(context.Background(), &store.User{ID: "user-1", TenantID: "tenant-a", Email: "user@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if stopper.tenantID != "tenant-a" || stopper.userID != "user-1" {
		t.Fatalf("stopper received %q/%q, want tenant-a/user-1", stopper.tenantID, stopper.userID)
	}
}

func TestStopTenantConnectionsInvokesStopper(t *testing.T) {
	stopper := &recordingTenantConnectionStopper{}
	stopTenantConnections(context.Background(), "tenant-a", []any{stopper})
	if stopper.tenantID != "tenant-a" {
		t.Fatalf("stopper tenant = %q, want tenant-a", stopper.tenantID)
	}
}

// Relay links and grants are keyed by localRelayKey, which normalizes an
// empty tenant to the default one. Stopping the default tenant must close
// those grants too instead of matching only the empty prefix.
func TestStopTenantConnectionsClosesTheDefaultTenantsRelayGrants(t *testing.T) {
	old := localRelay
	localRelay = &localrelay.Broker{}
	defer func() { localRelay = old }()
	key := localRelayKey("", "u1")
	localRelay.Mint(localrelay.Grant{Key: key, BotID: "bot-a", Kind: localrelay.KindForward, Host: "10.0.0.5", Port: 22})
	if len(localRelay.List(key, "bot-a")) != 1 {
		t.Fatal("grant was not minted")
	}
	(&tenantConnectionStopper{}).StopTenantConnections(context.Background(), "")
	if len(localRelay.List(key, "bot-a")) != 0 {
		t.Fatal("stopping the default tenant did not revoke its relay grant")
	}
}
