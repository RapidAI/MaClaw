package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func TestSessionRepositoryHasUserUsageInRange(t *testing.T) {
	st := newTestStore(t)
	ctx := store.WithTenant(context.Background(), "tenant_acme")
	now := time.Date(2026, 6, 24, 10, 0, 0, 0, time.UTC)
	probe, ok := st.Sessions.(interface {
		HasUserUsageInRange(ctx context.Context, tenantID string, start, end time.Time) (bool, error)
	})
	if !ok {
		t.Fatal("session repository does not implement HasUserUsageInRange")
	}

	got, err := probe.HasUserUsageInRange(ctx, "tenant_acme", now.Add(-24*time.Hour), now.Add(24*time.Hour))
	if err != nil || got {
		t.Fatalf("empty tenant = (%v, %v), want (false, nil)", got, err)
	}

	user := &store.User{ID: "u_probe", TenantID: "tenant_acme", Email: "probe@example.com", SN: "SN-PROBE", Status: "active", EnrollmentStatus: "approved", CreatedAt: now, UpdatedAt: now}
	if err := st.Users.Create(ctx, user); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := st.Sessions.RecordHeartbeat(ctx, user.TenantID, "m_probe", user.ID, now); err != nil {
		t.Fatalf("record heartbeat: %v", err)
	}
	got, err = probe.HasUserUsageInRange(ctx, user.TenantID, now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || !got {
		t.Fatalf("heartbeat tenant = (%v, %v), want (true, nil)", got, err)
	}
	got, err = probe.HasUserUsageInRange(ctx, user.TenantID, now.Add(2*time.Hour), now.Add(3*time.Hour))
	if err != nil || got {
		t.Fatalf("outside window = (%v, %v), want (false, nil)", got, err)
	}
	got, err = probe.HasUserUsageInRange(ctx, "tenant_other", now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || got {
		t.Fatalf("other tenant = (%v, %v), want (false, nil)", got, err)
	}

	// Token usage alone (no heartbeat rows) must also mark the tenant active.
	dailyCtx := store.WithTenant(context.Background(), "tenant_daily")
	dailyUser := &store.User{ID: "u_daily", TenantID: "tenant_daily", Email: "daily@example.com", SN: "SN-DAILY", Status: "active", EnrollmentStatus: "approved", CreatedAt: now, UpdatedAt: now}
	if err := st.Users.Create(dailyCtx, dailyUser); err != nil {
		t.Fatalf("create daily user: %v", err)
	}
	// The first observation for a source is a lifetime baseline; the second
	// snapshot produces the positive delta that lands in user_usage_daily.
	if err := st.Sessions.RecordUserTokenUsageSnapshot(dailyCtx, dailyUser.TenantID, "gui:m_daily", dailyUser.ID, store.UserTokenUsage{InputTokens: 10, OutputTokens: 5}, now.Add(-time.Minute)); err != nil {
		t.Fatalf("record baseline usage snapshot: %v", err)
	}
	if err := st.Sessions.RecordUserTokenUsageSnapshot(dailyCtx, dailyUser.TenantID, "gui:m_daily", dailyUser.ID, store.UserTokenUsage{InputTokens: 30, OutputTokens: 5}, now); err != nil {
		t.Fatalf("record usage delta snapshot: %v", err)
	}
	got, err = probe.HasUserUsageInRange(dailyCtx, dailyUser.TenantID, now.Add(-24*time.Hour), now.Add(24*time.Hour))
	if err != nil || !got {
		t.Fatalf("token-usage tenant = (%v, %v), want (true, nil)", got, err)
	}
}
