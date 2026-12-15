package im

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type blockingPresenceStore struct {
	mu      sync.Mutex
	values  map[string]string
	blockOn atomic.Bool
	started chan struct{}
	release chan struct{}
	writes  atomic.Int32
}

func (s *blockingPresenceStore) Get(_ context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.values[key], nil
}

func (s *blockingPresenceStore) Set(_ context.Context, key, value string) error {
	if s.blockOn.Load() && key == deviceGatewayCredentialsKey {
		select {
		case s.started <- struct{}{}:
		default:
		}
		<-s.release
	}
	s.mu.Lock()
	if s.values == nil {
		s.values = map[string]string{}
	}
	s.values[key] = value
	s.mu.Unlock()
	s.writes.Add(1)
	return nil
}

func TestDeviceGatewayPrincipalDoesNotBlockOnSlowPresenceFlush(t *testing.T) {
	store := &blockingPresenceStore{
		values:  map[string]string{},
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	gateway := NewPersistentDeviceGateway(nil, store)
	if err := gateway.RegisterPairing("gui-perf", "tenant-perf", "user-perf", "556677"); err != nil {
		t.Fatal(err)
	}
	pair := deviceGatewayRequest(t, gateway, http.MethodPost, "/api/device-gateway/v1/pair", "", map[string]any{
		"clientId": "pet-perf",
		"code":     "556677",
	})
	var pairBody map[string]any
	if err := json.NewDecoder(pair.Body).Decode(&pairBody); err != nil {
		t.Fatal(err)
	}
	token, _ := pairBody["gatewayToken"].(string)
	if token == "" {
		t.Fatalf("missing token in pair response: %s", pair.Body.String())
	}

	// Age lastSeenFlushAt so the next authenticated request triggers a presence flush.
	gateway.mu.Lock()
	state := gateway.clientLocked("pet-perf")
	state.lastSeenFlushAt = time.Now().UTC().Add(-deviceGatewayPresenceFlushInterval - time.Minute)
	gateway.mu.Unlock()

	beforeWrites := store.writes.Load()
	store.blockOn.Store(true)

	start := time.Now()
	poll := deviceGatewayRequest(t, gateway, http.MethodGet, "/api/im-gateway/v1/outgoing?clientId=pet-perf&cursor=0", token, nil)
	elapsed := time.Since(start)
	if poll.Code != http.StatusOK {
		close(store.release)
		t.Fatalf("poll status=%d body=%s", poll.Code, poll.Body.String())
	}
	if elapsed > 250*time.Millisecond {
		close(store.release)
		t.Fatalf("principal/poll took %v while store.Set was blocked; presence flush must be async", elapsed)
	}

	// Confirm the async worker actually started writing, and that concurrent
	// requests still succeed while store.Set is blocked.
	select {
	case <-store.started:
	case <-time.After(2 * time.Second):
		close(store.release)
		t.Fatal("expected async presence flush worker to invoke store.Set")
	}

	poll2 := deviceGatewayRequest(t, gateway, http.MethodGet, "/api/im-gateway/v1/outgoing?clientId=pet-perf&cursor=0", token, nil)
	if poll2.Code != http.StatusOK {
		close(store.release)
		t.Fatalf("second concurrent poll failed while presence flush blocked: %d", poll2.Code)
	}

	close(store.release)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if store.writes.Load() > beforeWrites {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected async presence flush write to complete (before=%d after=%d)", beforeWrites, store.writes.Load())
}
