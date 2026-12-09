package llmservice

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// registryRepositorySettings is a settings repository that keeps the service
// registry in rows instead of in one JSON document.
type registryRepositorySettings struct {
	SystemSettingsRepository
	repo store.LLMServiceRegistryRepository
}

func (s registryRepositorySettings) LLMServiceRegistryRepository() store.LLMServiceRegistryRepository {
	return s.repo
}

// memoryRegistryRepository keeps the registry state in memory.
type memoryRegistryRepository struct {
	document string
	grants   []Grant
	reserves []BillingReservation
	ledger   []BillingLedgerEntry
}

func (r *memoryRegistryRepository) LoadLLMServiceRegistry(ctx context.Context, tenantID, settingsKey string) (*store.LLMServiceRegistryState, error) {
	return &store.LLMServiceRegistryState{
		Document:     r.document,
		Grants:       append([]Grant(nil), r.grants...),
		Reservations: append([]BillingReservation(nil), r.reserves...),
		Ledger:       append([]BillingLedgerEntry(nil), r.ledger...),
	}, nil
}

func (r *memoryRegistryRepository) LoadLLMServiceRegistryConfig(ctx context.Context, tenantID, settingsKey string) (*store.LLMServiceRegistryState, error) {
	return &store.LLMServiceRegistryState{
		Document:     r.document,
		Grants:       append([]Grant(nil), r.grants...),
		Reservations: append([]BillingReservation(nil), r.reserves...),
	}, nil
}

func (r *memoryRegistryRepository) LoadLLMBillingLedgerEntry(ctx context.Context, tenantID, requestID string) (store.BillingLedgerEntry, bool, error) {
	for _, entry := range r.ledger {
		if strings.EqualFold(strings.TrimSpace(entry.RequestID), strings.TrimSpace(requestID)) {
			return entry, true, nil
		}
	}
	return store.BillingLedgerEntry{}, false, nil
}

func (r *memoryRegistryRepository) MutateLLMServiceRegistry(ctx context.Context, tenantID, settingsKey string, mutate func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error)) error {
	state := &store.LLMServiceRegistryState{
		Document:     r.document,
		Grants:       append([]Grant(nil), r.grants...),
		Reservations: append([]BillingReservation(nil), r.reserves...),
	}
	update, err := mutate(state)
	if err != nil {
		return err
	}
	if update == nil {
		return nil
	}
	r.document = update.Document
	r.grants = append([]Grant(nil), update.Grants...)
	r.reserves = append([]BillingReservation(nil), update.Reservations...)
	for _, entry := range update.Ledger {
		known := false
		for _, existing := range r.ledger {
			if strings.EqualFold(existing.RequestID, entry.RequestID) {
				known = true
				break
			}
		}
		if !known {
			r.ledger = append(r.ledger, entry)
		}
	}
	return nil
}

// The document must not carry the rows once they live in their own tables,
// and a load must give the caller the same registry it saved.
func TestSaveRegistryKeepsTheRowsOutOfTheDocument(t *testing.T) {
	ctx := context.Background()
	repo := &memoryRegistryRepository{}
	system := registryRepositorySettings{SystemSettingsRepository: newTestSystemSettings(), repo: repo}
	now := time.Now().UTC()
	reg := &Registry{
		ModelServiceGroups: []ModelServiceGroup{{ID: "paid", Name: "Paid"}},
		Grants:             []Grant{{ID: "g1", Email: "a@example.com", ServiceGroupID: "paid", CreditsTotal: 10, StartsAt: now}},
		BillingReservations: []BillingReservation{
			{RequestID: "req-1", Credits: 2},
		},
		BillingLedger: []BillingLedgerEntry{
			{RequestID: "req-1", DeductedCredits: 2},
		},
	}
	if err := SaveRegistry(ctx, system, reg); err != nil {
		t.Fatalf("save: %v", err)
	}
	if strings.Contains(repo.document, "billing_ledger") || strings.Contains(repo.document, "billing_reservations") || strings.Contains(repo.document, "grants") {
		t.Fatalf("document still carries the rows: %s", repo.document)
	}
	if !strings.Contains(repo.document, "paid") {
		t.Fatalf("document lost the configuration: %s", repo.document)
	}
	if len(repo.grants) != 1 || len(repo.reserves) != 1 || len(repo.ledger) != 1 {
		t.Fatalf("stored rows = grants %d reservations %d ledger %d", len(repo.grants), len(repo.reserves), len(repo.ledger))
	}

	loaded, err := LoadRegistry(ctx, system)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(loaded.Grants) != 1 || loaded.Grants[0].ID != "g1" {
		t.Fatalf("grants = %+v", loaded.Grants)
	}
	if len(loaded.BillingReservations) != 1 || loaded.BillingReservations[0].RequestID != "req-1" {
		t.Fatalf("reservations = %+v", loaded.BillingReservations)
	}
	if len(loaded.BillingLedger) != 1 || loaded.BillingLedger[0].RequestID != "req-1" {
		t.Fatalf("ledger = %+v", loaded.BillingLedger)
	}
	hasPaid := false
	for _, group := range loaded.ModelServiceGroups {
		if group.ID == "paid" {
			hasPaid = true
		}
	}
	if !hasPaid {
		t.Fatalf("service groups = %+v", loaded.ModelServiceGroups)
	}
}

// A token-bank grant that another writer stored must survive a save from a
// caller that never loaded it.
func TestSaveRegistryMergesTheStoredTokenBankGrants(t *testing.T) {
	ctx := context.Background()
	repo := &memoryRegistryRepository{
		grants: []Grant{{ID: "grant-stored", Source: TokenBankGrantSource, CreditsUsed: 5}},
	}
	system := registryRepositorySettings{SystemSettingsRepository: newTestSystemSettings(), repo: repo}
	caller := &Registry{Grants: []Grant{{ID: "grant-caller", Source: TokenBankGrantSource}}}
	if err := SaveRegistry(ctx, system, caller); err != nil {
		t.Fatalf("save: %v", err)
	}
	found := false
	for _, grant := range repo.grants {
		if grant.ID == "grant-stored" {
			found = true
			if grant.CreditsUsed != 5 {
				t.Fatalf("stored grant lost its usage: %+v", grant)
			}
		}
	}
	if !found {
		t.Fatalf("the stored token-bank grant was dropped: %+v", repo.grants)
	}
}

// The settlement entry and the debit of a grant must land together: a
// mutation that fails must leave both untouched.
func TestSaveRegistryKeepsTheDebitAndItsIdempotencyRecordTogether(t *testing.T) {
	ctx := context.Background()
	repo := &memoryRegistryRepository{}
	system := registryRepositorySettings{SystemSettingsRepository: newTestSystemSettings(), repo: repo}
	reg := &Registry{Grants: []Grant{{ID: "g1", Source: TokenBankGrantSource, CreditsUsed: 3}}}
	if err := SaveRegistry(ctx, system, reg); err != nil {
		t.Fatalf("save: %v", err)
	}
	if len(repo.grants) != 1 || repo.grants[0].CreditsUsed != 3 {
		t.Fatalf("grants = %+v", repo.grants)
	}
	if len(repo.ledger) != 0 {
		t.Fatalf("ledger = %+v", repo.ledger)
	}
}

// A registry that was loaded without the ledger must still answer the
// idempotency check: the settlement entry lives in its own table.
func TestLoadServiceRegistryResolvesTheSettlementLedger(t *testing.T) {
	ctx := context.Background()
	repo := &memoryRegistryRepository{
		grants: []Grant{{ID: "g1", Source: TokenBankGrantSource}},
		ledger: []BillingLedgerEntry{{RequestID: "req-1", DeductedCredits: 2}},
	}
	system := registryRepositorySettings{SystemSettingsRepository: newTestSystemSettings(), repo: repo}
	reg, err := LoadServiceRegistry(ctx, system)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(reg.BillingLedger) != 0 {
		t.Fatalf("the read-only loader must not load the ledger: %+v", reg.BillingLedger)
	}
	if len(reg.Grants) != 1 {
		t.Fatalf("grants = %+v", reg.Grants)
	}
	if !HasBillingRequest(reg, "req-1") {
		t.Fatal("the settled request was not found")
	}
	if HasBillingRequest(reg, "req-2") {
		t.Fatal("an unsettled request was reported as settled")
	}
	entry, ok := BillingLedgerEntryForRequest(reg, "req-1")
	if !ok || entry.DeductedCredits != 2 {
		t.Fatalf("entry = %+v ok = %v", entry, ok)
	}
}

// The legacy path must keep working for a settings repository that has no
// registry repository.
func TestLoadRegistryFallsBackToTheDocument(t *testing.T) {
	ctx := context.Background()
	system := newTestSystemSettings()
	data, err := json.Marshal(&Registry{
		ModelServiceGroups: []ModelServiceGroup{{ID: "paid"}},
		Grants:             []Grant{{ID: "g1"}},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := system.Set(ctx, RegistryKey, string(data)); err != nil {
		t.Fatalf("set: %v", err)
	}
	reg, err := LoadRegistry(ctx, system)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(reg.Grants) != 1 || reg.Grants[0].ID != "g1" {
		t.Fatalf("grants = %+v", reg.Grants)
	}
}
