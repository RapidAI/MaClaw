package sqlite

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func setWatermarkGrants(t *testing.T, repo store.LLMServiceRegistryRepository, grants ...store.Grant) {
	t.Helper()
	err := repo.MutateLLMServiceRegistry(context.Background(), "tenant_default", "llm_service_registry", func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		return &store.LLMServiceRegistryUpdate{
			Document:     `{"model_service_groups":[{"id":"paid","name":"Paid"}]}`,
			Grants:       grants,
			Reservations: nil,
			Ledger:       nil,
		}, nil
	})
	if err != nil {
		t.Fatalf("mutate grants: %v", err)
	}
}

func TestHasQueuedMeteredGrantsWatermark(t *testing.T) {
	repo, _ := newLLMServiceRegistryTestRepo(t)
	probe, ok := repo.(store.LLMServiceRegistryWatermarkRepository)
	if !ok {
		t.Fatal("repository does not implement the watermark probe")
	}
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	active := store.Grant{
		ID: "active", UserID: "u-1", Email: "a@example.com", ServiceGroupID: "paid", Source: "card",
		StartsAt: now.Add(-24 * time.Hour), ExpiresAt: now.Add(24 * time.Hour), CreatedAt: now.Add(-24 * time.Hour),
		CreditsTotal: 100, CreditsUsed: 1,
	}
	queued := store.Grant{
		ID: "queued", UserID: "u-1", Email: "a@example.com", ServiceGroupID: "paid", Source: "card",
		// Store the queued start in a +08:00 offset: the probe must compare instants, not strings.
		StartsAt: now.Add(2 * time.Hour).In(time.FixedZone("CST", 8*3600)), ExpiresAt: now.Add(72 * time.Hour), CreatedAt: now,
		CreditsTotal: 100,
	}

	// Active + queued for the same owner and group: promotion candidate.
	setWatermarkGrants(t, repo, active, queued)
	pending, err := probe.HasQueuedMeteredGrants(ctx, "tenant_default", "llm_service_registry", now)
	if err != nil {
		t.Fatalf("HasQueuedMeteredGrants() error = %v", err)
	}
	if !pending {
		t.Fatal("watermark = false, want true with active window + queued metered grant")
	}

	// Only the queued grant: sole scheduled future grant is intentionally left alone.
	setWatermarkGrants(t, repo, queued)
	if pending, err = probe.HasQueuedMeteredGrants(ctx, "tenant_default", "llm_service_registry", now); err != nil {
		t.Fatalf("HasQueuedMeteredGrants() error = %v", err)
	} else if pending {
		t.Fatal("watermark = true, want false with only a queued grant")
	}

	// An active token-bank grant is not the service window a card was stacked behind.
	tokenBank := active
	tokenBank.ID = "tb"
	tokenBank.Source = "token_bank"
	setWatermarkGrants(t, repo, tokenBank, queued)
	if pending, err = probe.HasQueuedMeteredGrants(ctx, "tenant_default", "llm_service_registry", now); err != nil {
		t.Fatalf("HasQueuedMeteredGrants() error = %v", err)
	} else if pending {
		t.Fatal("watermark = true, want false when only a token_bank grant is active")
	}

	// An expired window does not anchor promotion.
	expired := active
	expired.ID = "old"
	expired.StartsAt = now.Add(-72 * time.Hour)
	expired.ExpiresAt = now.Add(-time.Hour)
	setWatermarkGrants(t, repo, expired, queued)
	if pending, err = probe.HasQueuedMeteredGrants(ctx, "tenant_default", "llm_service_registry", now); err != nil {
		t.Fatalf("HasQueuedMeteredGrants() error = %v", err)
	} else if pending {
		t.Fatal("watermark = true, want false when the only other grant is expired")
	}
}

func setWatermarkReservations(t *testing.T, repo store.LLMServiceRegistryRepository, reservations ...store.BillingReservation) {
	t.Helper()
	err := repo.MutateLLMServiceRegistry(context.Background(), "tenant_default", "llm_service_registry", func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error) {
		return &store.LLMServiceRegistryUpdate{
			Document:     `{"model_service_groups":[{"id":"paid","name":"Paid"}]}`,
			Grants:       nil,
			Reservations: reservations,
			Ledger:       nil,
		}, nil
	})
	if err != nil {
		t.Fatalf("mutate reservations: %v", err)
	}
}

func TestHasSentBillingReservationsWatermark(t *testing.T) {
	repo, _ := newLLMServiceRegistryTestRepo(t)
	probe, ok := repo.(store.BillingReservationWatermarkRepository)
	if !ok {
		t.Fatal("repository does not implement the billing reservation watermark probe")
	}
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	assertPending := func(want bool) {
		t.Helper()
		got, err := probe.HasSentBillingReservations(ctx, "tenant_default", "llm_service_registry")
		if err != nil {
			t.Fatalf("HasSentBillingReservations() error = %v", err)
		}
		if got != want {
			t.Fatalf("HasSentBillingReservations() = %v, want %v", got, want)
		}
	}

	// Empty tenant.
	assertPending(false)

	// A live hold that has not been sent is not awaiting reconciliation.
	unsent := store.BillingReservation{
		RequestID: "req-unsent", UserID: "u-1", Email: "a@example.com",
		ServiceGroupIDs: []string{"paid"}, Credits: 1,
		ProviderID: "maclaw-official", ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}
	setWatermarkReservations(t, repo, unsent)
	assertPending(false)

	// A sent reservation is the reconciliation candidate.
	sent := unsent
	sent.RequestID = "req-sent"
	sent.SentAt = now.Add(-time.Minute)
	setWatermarkReservations(t, repo, sent)
	assertPending(true)

	// Terminal evidence rows (usage_unresolved) are excluded.
	terminal := sent
	terminal.RequestID = "req-terminal"
	terminal.Status = "usage_unresolved"
	setWatermarkReservations(t, repo, terminal)
	assertPending(false)

	// One pending row among terminal evidence still triggers the probe.
	setWatermarkReservations(t, repo, terminal, sent)
	assertPending(true)
}

func TestHasSentBillingReservationsWatermarkUsesPartialIndex(t *testing.T) {
	_, provider := newLLMServiceRegistryTestRepo(t)
	rows, err := provider.Read.Query(`EXPLAIN QUERY PLAN
		SELECT EXISTS (
			SELECT 1
			FROM llm_service_billing_reservations
			WHERE tenant_id = ?
			  AND sent_at <> ''
			  AND status = ''
		)`, "tenant_default")
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, notUsed int
		var detail string
		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("scan explain: %v", err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("explain rows: %v", err)
	}
	joined := strings.Join(plan, "\n")
	if !strings.Contains(joined, "idx_llm_service_billing_reservations_sent") {
		t.Fatalf("query plan does not use idx_llm_service_billing_reservations_sent:\n%s", joined)
	}
}
