package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

// CreditPeriodLimits bounds the credits a grant may spend inside one period.
type CreditPeriodLimits struct {
	FiveHour float64 `json:"five_hour,omitempty"`
	Daily    float64 `json:"daily,omitempty"`
	Weekly   float64 `json:"weekly,omitempty"`
	Monthly  float64 `json:"monthly,omitempty"`
}

// GrantUsageWindow is the consumed amount of one period.
type GrantUsageWindow struct {
	WindowStart time.Time `json:"window_start,omitempty"`
	CreditsUsed float64   `json:"credits_used,omitempty"`
}

// CreditPeriodUsage holds the consumed amount of every period of a grant.
type CreditPeriodUsage struct {
	FiveHour GrantUsageWindow `json:"five_hour,omitempty"`
	Daily    GrantUsageWindow `json:"daily,omitempty"`
	Weekly   GrantUsageWindow `json:"weekly,omitempty"`
	Monthly  GrantUsageWindow `json:"monthly,omitempty"`
}

// CreditUsageEvent is one recorded spend of a grant.
type CreditUsageEvent struct {
	OccurredAt  time.Time `json:"occurred_at"`
	CreditsUsed float64   `json:"credits_used"`
}

// Grant is one entitlement of a user: a service group, a credit budget and
// the period limits that bound it.
type Grant struct {
	ID     string `json:"id"`
	UserID string `json:"user_id,omitempty"`
	Email  string `json:"email"`
	// BillingTimezone is a materialized copy of the account timezone used when
	// this grant was last evaluated. Empty means legacy UTC until the account is
	// backfilled by the authenticated desktop client.
	BillingTimezone string    `json:"billing_timezone,omitempty"`
	ServiceGroupID  string    `json:"service_group_id"`
	Source          string    `json:"source"`
	CardID          string    `json:"card_id,omitempty"`
	StartsAt        time.Time `json:"starts_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	CreatedAt       time.Time `json:"created_at"`
	Permanent       bool      `json:"permanent,omitempty"`
	RollingFiveHour bool      `json:"rolling_five_hour,omitempty"`
	// AnchoredFiveHour uses the first-use timestamp as the start of recurring
	// five-hour windows. It is materialized only in the effective new-user
	// limit-card view and is cleared from the stored qualification snapshot.
	AnchoredFiveHour bool    `json:"anchored_five_hour,omitempty"`
	CreditsTotal     float64 `json:"credits_total,omitempty"`
	CreditsUsed      float64 `json:"credits_used,omitempty"`
	// Frozen grants are retained for audit but never participate in billing.
	// Referral revocation uses this rather than deleting already-issued grants.
	Frozen       bool               `json:"frozen,omitempty"`
	PeriodLimits CreditPeriodLimits `json:"period_limits,omitempty"`
	PeriodUsage  CreditPeriodUsage  `json:"period_usage,omitempty"`
	UsageEvents  []CreditUsageEvent `json:"usage_events,omitempty"`
}

// BillingReservation is a short-lived, request-scoped hold on a balance.
type BillingReservation struct {
	RequestID       string   `json:"request_id"`
	UserID          string   `json:"user_id,omitempty"`
	Email           string   `json:"email,omitempty"`
	ServiceGroupIDs []string `json:"service_group_ids,omitempty"`
	Credits         float64  `json:"credits"`
	ProviderID      string   `json:"provider_id,omitempty"`
	// ProviderMultiplier and BillingGroupMultiplier are frozen at admission so
	// delayed reconciliation never reinterprets usage under later provider or
	// service-group price changes. A zero ProviderMultiplier means an older
	// reservation and is treated as the legacy default of 1.
	ProviderMultiplier     float64 `json:"provider_multiplier,omitempty"`
	BillingGroupMultiplier float64 `json:"billing_group_multiplier,omitempty"`
	// SentAt is recorded immediately before an upstream request is dispatched.
	// It prevents expiry recovery from treating an ambiguous network outcome as
	// a request that was never sent.
	SentAt    time.Time `json:"sent_at,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
	// Status is empty while the hold is live. BillingReservationUsageUnresolved
	// marks a sent local reservation whose response was lost past the recovery
	// window: the hold no longer counts against the balance, but the row is
	// retained as audit evidence instead of being silently deleted.
	Status string `json:"status,omitempty"`
}

// BillingLedgerEntry is the immutable settlement fact for one Hub request.
// Prices are snapshots, never looked up again when reviewing historical usage.
type BillingLedgerEntry struct {
	RequestID        string   `json:"request_id"`
	UserID           string   `json:"user_id,omitempty"`
	Email            string   `json:"email,omitempty"`
	ProviderID       string   `json:"provider_id,omitempty"`
	ServiceGroupIDs  []string `json:"service_group_ids,omitempty"`
	InputTokens      int64    `json:"input_tokens,omitempty"`
	OutputTokens     int64    `json:"output_tokens,omitempty"`
	RequestedCredits float64  `json:"requested_credits"`
	DeductedCredits  float64  `json:"deducted_credits"`
	// CachedInputTokens/CacheWriteTokens freeze the cache-direction usage legs.
	// Without them a replayed request would rebuild its report from input/output
	// only and silently lose the Cache Read/Write provenance of the original
	// debit. Older entries predate the fields and simply decode as zero.
	CachedInputTokens int64 `json:"cached_input_tokens,omitempty"`
	CacheWriteTokens  int64 `json:"cache_write_tokens,omitempty"`
	// The four directional amounts are the already-computed settlement facts
	// (design: history must never be recalculated from a later price). They are
	// expressed on the requested-amount scale: when a balance cap truncates the
	// final debit, their sum matches RequestedCredits, not DeductedMicrocredits.
	// An explicit zero direction is indistinguishable from a legacy entry in
	// JSON because of omitempty; the presence signal for "this entry carries a
	// directional price snapshot" is Pricing != nil. Legacy token-count debits
	// keep all eight fields empty.
	NormalInputCredits float64 `json:"normal_input_credits,omitempty"`
	CacheReadCredits   float64 `json:"cache_read_credits,omitempty"`
	CacheWriteCredits  float64 `json:"cache_write_credits,omitempty"`
	OutputCredits      float64 `json:"output_credits,omitempty"`
	NormalInputCostRMB float64 `json:"normal_input_cost_rmb,omitempty"`
	CacheReadCostRMB   float64 `json:"cache_read_cost_rmb,omitempty"`
	CacheWriteCostRMB  float64 `json:"cache_write_cost_rmb,omitempty"`
	OutputCostRMB      float64 `json:"output_cost_rmb,omitempty"`
	// PricingSource is the audit label of the frozen price's configuration
	// owner ("provider" or "service_group_override"), frozen so a replayed
	// request reports the same source as the original debit.
	PricingSource string `json:"pricing_source,omitempty"`
	// Requested/DeductedMicrocredits are the authoritative fixed-point amounts.
	// Float fields remain for compatibility with existing JSON consumers.
	RequestedMicrocredits int64 `json:"requested_microcredits,omitempty"`
	DeductedMicrocredits  int64 `json:"deducted_microcredits,omitempty"`
	// ProviderMultiplier is HubCenter's request-frozen provider/time-of-use
	// factor; BillingGroupMultiplier belongs to Hub's service group. Keeping
	// both factors makes the immutable ledger explain the exact debit.
	ProviderMultiplier     float64                       `json:"provider_multiplier,omitempty"`
	BillingGroupMultiplier float64                       `json:"billing_group_multiplier"`
	Pricing                *llmpool.ResolvedTokenPricing `json:"pricing,omitempty"`
	CreatedAt              time.Time                     `json:"created_at"`
}

// LLMServiceRegistryRows are the registry parts that are stored as rows
// instead of inside the registry document.
// LLMServiceRegistryState is the stored state of one tenant's service
// registry.
//
// The document holds the configuration (service groups, cards, bindings). The
// grants, the billing reservations and the settlement ledger are rows, so the
// document stays small and every part can be queried on its own.
type LLMServiceRegistryState struct {
	// Document is the registry document without the rows.
	Document string
	// Grants are the entitlements of the users of the tenant.
	Grants []Grant
	// Reservations are the short-lived holds on a balance.
	Reservations []BillingReservation
	// Ledger are the settlement facts of the tenant, oldest first.
	Ledger []BillingLedgerEntry
}

// LLMServiceRegistryUpdate is what one registry mutation produces.
type LLMServiceRegistryUpdate struct {
	// Document is the registry document without the rows.
	Document string
	// Grants replace the stored grants of the tenant.
	Grants []Grant
	// Reservations replace the stored reservations of the tenant.
	Reservations []BillingReservation
	// Ledger is the settlement ledger the tenant should own.
	//
	// The ledger is append-only: the repository writes the entries it does
	// not have yet and keeps the stored facts of the ones it already has, so
	// a replayed settlement never rewrites history.
	Ledger []BillingLedgerEntry
}

// LLMServiceRegistryRepository stores the service registry as rows.
//
// The grants, the billing reservations and the settlement ledger used to live
// inside one JSON document in system_settings. Keeping the debit and its
// idempotency record in one write was the reason: a crash between them would
// either double-charge a user or lose a charge. Storing them as rows lets one
// SQLite transaction carry the document, the grants, the reservations and the
// new ledger entries together.
type LLMServiceRegistryRepository interface {
	// LoadLLMServiceRegistry returns the stored registry document of one tenant
	// together with the rows that live beside it.
	//
	// A document that still carries the rows (the legacy shape) is imported
	// into the tables and rewritten without them, so the migration happens
	// once and the document stays small.
	LoadLLMServiceRegistry(ctx context.Context, tenantID, settingsKey string) (*LLMServiceRegistryState, error)
	// LoadLLMServiceRegistryConfig returns the document, the grants and the
	// reservations of one tenant without the settlement ledger.
	//
	// The ledger is the biggest part of the registry. A caller that only
	// reads the configuration must not pay for loading it, and it resolves
	// the settlement entries through LoadLLMBillingLedgerEntry instead.
	LoadLLMServiceRegistryConfig(ctx context.Context, tenantID, settingsKey string) (*LLMServiceRegistryState, error)
	// LoadLLMBillingLedgerEntry returns one settlement entry of a tenant with
	// its frozen price snapshot.
	LoadLLMBillingLedgerEntry(ctx context.Context, tenantID, requestID string) (BillingLedgerEntry, bool, error)
	// MutateLLMServiceRegistry reads the document, the grants and the
	// reservations of one tenant, hands them to mutate, and stores the
	// returned state.
	//
	// The read and the write share one transaction, so a writer outside this
	// process cannot store a grant between them and have that write drop it.
	// The mutation runs while the transaction is open: it must stay short and
	// must not use the database itself.
	MutateLLMServiceRegistry(ctx context.Context, tenantID, settingsKey string, mutate func(state *LLMServiceRegistryState) (*LLMServiceRegistryUpdate, error)) error
}

// LLMServiceRegistryWatermarkRepository is the optional lightweight probe the
// maintenance loop uses before loading a full registry (P3-1/CPU-1).
// HasQueuedMeteredGrants must return true whenever PromoteQueuedMeteredGrants
// could rewrite a grant; a false positive only costs one full load.
type LLMServiceRegistryWatermarkRepository interface {
	HasQueuedMeteredGrants(ctx context.Context, tenantID, settingsKey string, now time.Time) (bool, error)
}

// BillingReservationWatermarkRepository is the optional lightweight probe the
// official billing reconciliation loop uses before loading a full registry
// (P3-1/CPU-1). HasSentBillingReservations must return true whenever
// SentBillingReservations could return a reservation; a false positive only
// costs one full load.
type BillingReservationWatermarkRepository interface {
	HasSentBillingReservations(ctx context.Context, tenantID, settingsKey string) (bool, error)
}

// LLMServiceRegistryLedgerKeep is the number of settlement entries one tenant
// keeps in its ledger.
//
// The ledger is the idempotency record of the settlement: a request that is
// already settled must not be charged twice. The window is bounded so the
// ledger cannot grow without limit, exactly like the registry document it
// replaced.
const LLMServiceRegistryLedgerKeep = 2000

// LLMServiceRegistryDocumentRows are the parts of a registry document that
// live in their own tables.
type LLMServiceRegistryDocumentRows struct {
	Grants       []Grant              `json:"grants,omitempty"`
	Reservations []BillingReservation `json:"billing_reservations,omitempty"`
	Ledger       []BillingLedgerEntry `json:"billing_ledger,omitempty"`
}

// ParseLLMServiceRegistryDocumentRows reads the grants, the reservations and
// the ledger out of a registry document.
//
// A document that does not carry them (the shape the tables produce) yields
// empty rows instead of an error, so the same helper serves the legacy import
// and the normal load.
func ParseLLMServiceRegistryDocumentRows(document string) (*LLMServiceRegistryDocumentRows, error) {
	rows := &LLMServiceRegistryDocumentRows{}
	document = strings.TrimSpace(document)
	if document == "" {
		return rows, nil
	}
	if err := json.Unmarshal([]byte(document), rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// StripLLMServiceRegistryRows removes the grants, the reservations and the
// ledger from a registry document.
//
// The remaining document keeps every other field exactly as it was, so a
// registry written before the split loses nothing but the rows it now keeps
// in its own tables.
func StripLLMServiceRegistryRows(document string) (string, error) {
	document = strings.TrimSpace(document)
	if document == "" {
		return "", nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(document), &fields); err != nil {
		return "", err
	}
	delete(fields, "grants")
	delete(fields, "billing_reservations")
	delete(fields, "billing_ledger")
	data, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
