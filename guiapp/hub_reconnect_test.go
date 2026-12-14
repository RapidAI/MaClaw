package guiapp

import (
	"errors"
	"testing"
	"time"
)

func TestHubReconnectPaceLeavesTheFastCapWhenHubIsNotConfigured(t *testing.T) {
	backoff, ceiling := hubReconnectPace(errRemoteHubURLEmpty, hubReconnectMinBackoff, hubReconnectMinBackoff)
	if backoff != hubReconnectMaxBackoff || ceiling != hubReconnectMaxBackoff {
		t.Fatalf("empty url wait=%s ceiling=%s", backoff, ceiling)
	}
	backoff, ceiling = hubReconnectPace(errRemoteMachineIdentityIncomplete, time.Second, hubReconnectMinBackoff)
	if backoff != hubReconnectMaxBackoff || ceiling != hubReconnectMaxBackoff {
		t.Fatalf("missing identity wait=%s ceiling=%s", backoff, ceiling)
	}
	// A Hub that announced a restart still uses the short cap.
	handshake := errors.New("websocket: bad handshake")
	backoff, ceiling = hubReconnectPace(handshake, hubReconnectMinBackoff, hubReconnectMinBackoff)
	if backoff != hubReconnectMinBackoff || ceiling != hubReconnectMinBackoff {
		t.Fatalf("handshake wait=%s ceiling=%s", backoff, ceiling)
	}
}
