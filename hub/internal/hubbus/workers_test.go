package hubbus

import (
	"context"
	"testing"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

func TestCenterControlExecutorUserExists(t *testing.T) {
	exec := NewCenterControlExecutor(func(_ context.Context, tenantID, email string) (bool, error) {
		return tenantID == "default" && email == "alice@example.com", nil
	})
	bus := NewLocalBus("hub_b", nil, nil)
	if err := bus.Mount(exec); err != nil {
		t.Fatal(err)
	}

	// Spoofed non-hubcenter caller must be rejected.
	spoof := cb.BusEnvelope{
		Topic:   cb.TopicCenterControl,
		Kind:    cb.KindCenterUserExists,
		From:    cb.BusAddress{HubID: "hub_a"},
		To:      cb.BusAddress{HubID: "hub_b"},
		Payload: cb.CenterControlPayload{TenantID: "default", Email: "alice@example.com"},
	}
	spoof.Normalize(time.Now().UTC())
	if r := bus.DispatchInboundRequest(context.Background(), spoof); r.OK || r.ErrorCode != cb.ErrCodeAuthzDenied {
		t.Fatalf("expected spoofed center_control rejected, got %+v", r)
	}

	// Authentic hubcenter caller succeeds.
	okEnv := spoof
	okEnv.From = cb.BusAddress{HubID: cb.HubCenterID}
	r := bus.DispatchInboundRequest(context.Background(), okEnv)
	if !r.OK {
		t.Fatalf("expected center.user_exists to succeed, got %+v", r)
	}
	cp, ok := r.Payload.(cb.CenterControlPayload)
	if !ok || !cp.Exists {
		t.Fatalf("expected Exists=true, got %#v", r.Payload)
	}
}

func TestRunWorkersGracefulStop(t *testing.T) {
	db := openHubDB(t)
	st := NewStore(db, db)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	tr := NewHTTPTransport(staticCreds{})
	bus := NewLocalBus("hub_a", st, tr)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		RunWorkers(ctx, bus, tr, WorkerConfig{
			FlushInterval:   10 * time.Millisecond,
			PullWaitSec:     1,
			CleanupInterval: time.Minute,
			RetryBackoffMin: 10 * time.Millisecond,
		})
		close(done)
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunWorkers did not exit cleanly after cancel")
	}
}
