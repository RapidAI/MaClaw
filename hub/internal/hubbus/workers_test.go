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

func TestCenterControlExecutorAllCallbacks(t *testing.T) {
	var deletedEmail, importedDetail string
	exec := NewCenterControlExecutorAll(CenterControlCallbacks{
		SkillMarketAuth: func(_ context.Context, tenantID, machineID, token string) (bool, string, error) {
			return tenantID == "t1" && machineID == "m1" && token == "tok", "verified", nil
		},
		UserExport: func(_ context.Context, tenantID, email string) (string, error) {
			return tenantID + ":" + email, nil
		},
		UserImport: func(_ context.Context, _, detail string) error {
			importedDetail = detail
			return nil
		},
		UserDelete: func(_ context.Context, _, email string) error {
			deletedEmail = email
			return nil
		},
	})
	bus := NewLocalBus("hub_b", nil, nil)
	if err := bus.Mount(exec); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	send := func(kind string, p cb.CenterControlPayload) cb.BusResponse {
		env := cb.BusEnvelope{
			Topic: cb.TopicCenterControl, Kind: kind,
			From: cb.BusAddress{HubID: cb.HubCenterID}, To: cb.BusAddress{HubID: "hub_b"},
			Payload: p,
		}
		env.Normalize(now)
		return bus.DispatchInboundRequest(context.Background(), env)
	}

	if r := send(cb.KindCenterSkillMarketAuth, cb.CenterControlPayload{TenantID: "t1", MachineID: "m1", Token: "tok"}); !r.OK {
		t.Fatalf("skillmarket_auth failed: %+v", r)
	}
	if r := send(cb.KindCenterUserExport, cb.CenterControlPayload{TenantID: "t1", Email: "Alice@Example.com"}); !r.OK || r.Payload.(cb.CenterControlPayload).Detail != "t1:alice@example.com" {
		t.Fatalf("user_export unexpected: %+v", r)
	}
	if r := send(cb.KindCenterUserImport, cb.CenterControlPayload{TenantID: "t1", Detail: "blob-1"}); !r.OK || importedDetail != "blob-1" {
		t.Fatalf("user_import unexpected: %+v detail=%q", r, importedDetail)
	}
	if r := send(cb.KindCenterUserDelete, cb.CenterControlPayload{TenantID: "t1", Email: "Bob@Example.com"}); !r.OK || deletedEmail != "bob@example.com" {
		t.Fatalf("user_delete unexpected: %+v email=%q", r, deletedEmail)
	}
	if r := send("center.unknown", cb.CenterControlPayload{}); r.OK || r.ErrorCode != cb.ErrCodeScopeDenied {
		t.Fatalf("expected unknown kind fail-closed BUS_SCOPE_DENIED, got %+v", r)
	}
}
