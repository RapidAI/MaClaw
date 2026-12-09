package store

import "context"

// Usage-report scopes. Every stored row belongs to exactly one scope and one
// entity key inside that scope.
const (
	LLMUsageReportScopeTotal        = "total"
	LLMUsageReportScopeUser         = "user"
	LLMUsageReportScopeGroup        = "group"
	LLMUsageReportScopeProvider     = "provider"
	LLMUsageReportScopeServiceGroup = "service_group"
)

// LLMUsageReportHourTotal marks the day-total row of a scope/entity pair.
// Every other hour value is a 0..23 hourly bucket.
const LLMUsageReportHourTotal = -1

// LLMUsageReportSourceKind separates the two counter maps that hang off one
// usage row.
const (
	LLMUsageReportSourceKindCacheUsage = "cache_usage"
	LLMUsageReportSourceKindPricing    = "pricing"
)

// LLMUsageProviderMultiplier is a settled request-pricing fact retained with
// usage statistics. A directional HubCenter route records both the provider
// multiplier and the Hub service-group multiplier. It is never inferred again
// from current settings.
type LLMUsageProviderMultiplier struct {
	ProviderID       string  `json:"provider_id"`
	ProviderName     string  `json:"provider_name,omitempty"`
	Multiplier       float64 `json:"multiplier"`
	MultiplierSource string  `json:"multiplier_source"`
}

// LLMUsageProviderPricing is the frozen HubCenter base price that contributed
// to a settled request. Retaining it lets the tooltip show the provider's
// configured price separately from the final, multiplied rate.
type LLMUsageProviderPricing struct {
	ProviderID              string  `json:"provider_id"`
	ProviderName            string  `json:"provider_name,omitempty"`
	InputCreditsPer10K      float64 `json:"input_credits_per_10k"`
	OutputCreditsPer10K     float64 `json:"output_credits_per_10k"`
	CacheReadCreditsPer10K  float64 `json:"cache_read_credits_per_10k"`
	CacheWriteCreditsPer10K float64 `json:"cache_write_credits_per_10k"`
	InputRMBPer10K          float64 `json:"input_rmb_per_10k"`
	OutputRMBPer10K         float64 `json:"output_rmb_per_10k"`
	CacheReadRMBPer10K      float64 `json:"cache_read_rmb_per_10k"`
	CacheWriteRMBPer10K     float64 `json:"cache_write_rmb_per_10k"`
}

// LLMUsageCounters is one usage aggregate: the day total of a scope/entity
// pair, or one of its hourly buckets.
//
// The scalar fields map one-to-one onto columns of the usage-report entry
// table. The two maps and the two slices are stored in their own child
// tables because their merge semantics differ: the maps add up per source
// key, while the provider facts are sets that are unioned.
type LLMUsageCounters struct {
	InputTokens       int64            `json:"input_tokens"`
	OutputTokens      int64            `json:"output_tokens"`
	TotalTokens       int64            `json:"total_tokens"`
	CachedInputTokens int64            `json:"cached_input_tokens,omitempty"`
	CacheWriteTokens  int64            `json:"cache_write_tokens,omitempty"`
	CacheUsageSources map[string]int64 `json:"cache_usage_sources,omitempty"`
	PricingSources    map[string]int64 `json:"pricing_sources,omitempty"`
	UsageAnomalyCount int64            `json:"usage_anomaly_count,omitempty"`
	InputCostRMB      float64          `json:"input_cost_rmb,omitempty"`
	OutputCostRMB     float64          `json:"output_cost_rmb,omitempty"`
	CacheReadCostRMB  float64          `json:"cache_read_cost_rmb,omitempty"`
	CacheWriteCostRMB float64          `json:"cache_write_cost_rmb,omitempty"`
	TotalCostRMB      float64          `json:"total_cost_rmb,omitempty"`
	// LegacyTotalCostRMB carries aggregate-only RMB totals from report records
	// written before directional RMB components existed. It is kept as a
	// separate component so merging old and new records never erases either
	// side; the persisted/displayed TotalCostRMB is always the four directional
	// components plus this legacy component.
	LegacyTotalCostRMB float64 `json:"legacy_total_cost_rmb,omitempty"`
	// RMBPriced* identifies the settled requests for which Hub retained a
	// directional RMB pricing snapshot.  A report can contain older Credits
	// without one, so these fields keep a small reference-cost total from being
	// misread as the RMB value of every Credit in the same row.
	RMBPricedInputTokens  int64   `json:"rmb_priced_input_tokens,omitempty"`
	RMBPricedOutputTokens int64   `json:"rmb_priced_output_tokens,omitempty"`
	// Priced*Tokens are the directional denominators for credit components that
	// have a frozen provider/local-service price snapshot. They deliberately do
	// not include legacy token-only usage: mixing the two is what previously
	// produced a fictitious "credits per 10K" rate in Usage Stats.
	PricedNormalInputTokens    int64   `json:"priced_normal_input_tokens,omitempty"`
	PricedCacheReadTokens      int64   `json:"priced_cache_read_tokens,omitempty"`
	PricedCacheWriteTokens     int64   `json:"priced_cache_write_tokens,omitempty"`
	PricedOutputTokens         int64   `json:"priced_output_tokens,omitempty"`
	RMBPricedCredits           float64 `json:"rmb_priced_credits,omitempty"`
	RMBPricedRequests          int64   `json:"rmb_priced_requests,omitempty"`
	RMBPricingSnapshotRequests int64   `json:"rmb_pricing_snapshot_requests,omitempty"`
	Requests                   int64   `json:"requests"`
	CachedRequests             int64   `json:"cached_requests,omitempty"`
	Credits                    float64 `json:"credits,omitempty"`
	CreditInputComponent       float64 `json:"credit_input_component,omitempty"`
	CreditNormalInputComponent float64 `json:"credit_normal_input_component,omitempty"`
	CreditCacheReadComponent   float64 `json:"credit_cache_read_component,omitempty"`
	CreditCacheWriteComponent  float64 `json:"credit_cache_write_component,omitempty"`
	CreditOutputComponent      float64 `json:"credit_output_component,omitempty"`
	CreditMinimumAdjustment    float64 `json:"credit_minimum_adjustment,omitempty"`
	CreditRoundingAdjustment   float64 `json:"credit_rounding_adjustment,omitempty"`
	CreditUnitemizedComponent  float64 `json:"credit_unitemized_component,omitempty"`
	// Unitemized* scope the legacy token-count settlements whose Credits land
	// in CreditUnitemizedComponent (no frozen price snapshot). They let the
	// Usage Stats tooltip reconcile the itemized directional legs with the row
	// totals instead of leaving the legacy share unexplainable.
	UnitemizedRequests          int64                        `json:"unitemized_requests,omitempty"`
	UnitemizedInputTokens       int64                        `json:"unitemized_input_tokens,omitempty"`
	UnitemizedCachedInputTokens int64                        `json:"unitemized_cached_input_tokens,omitempty"`
	UnitemizedCacheWriteTokens  int64                        `json:"unitemized_cache_write_tokens,omitempty"`
	UnitemizedOutputTokens      int64                        `json:"unitemized_output_tokens,omitempty"`
	ProviderMultipliers         []LLMUsageProviderMultiplier `json:"provider_multipliers,omitempty"`
	ProviderPricing             []LLMUsageProviderPricing    `json:"provider_pricing,omitempty"`
}

// LLMUsageReportRow is one stored usage aggregate: the counters of one
// (day, scope, entity, hour) tuple.
type LLMUsageReportRow struct {
	Day       string
	Scope     string
	EntityKey string
	Hour      int
	Counters  LLMUsageCounters
}

// LLMUsageReportRowFilter narrows a row load. An empty day filter loads
// every day of the tenant; an empty Scope loads every scope.
type LLMUsageReportRowFilter struct {
	// Days restricts the load to the listed days.
	Days []string
	// DayPrefix restricts the load to the days with that prefix.
	DayPrefix string
	// Scope restricts the load to one scope.
	Scope string
}

// LLMUsageReportRepository stores the usage reports as relational rows.
//
// The reports used to live as one multi-megabyte JSON document inside
// system_settings, which forced every flush to rewrite the whole retained
// history and every read to parse it. Rows make both operations incremental:
// a flush only touches the days it carries, and a read only loads the rows it
// needs.
type LLMUsageReportRepository interface {
	// ReplaceLLMUsageReportRows replaces every stored row of one tenant with
	// the given rows. It runs in one transaction so a half-imported tenant is
	// never visible.
	ReplaceLLMUsageReportRows(ctx context.Context, tenantID string, rows []LLMUsageReportRow) error
	// ImportLLMUsageReport replaces the rows of the days the given rows
	// cover, records the import marker, and removes the legacy settings row
	// in one transaction. The days outside the given rows stay untouched, so
	// a tenant that has rows but no legacy document keeps its history.
	//
	// The caller merges the legacy counters into the stored ones before it
	// calls this, so the rows it passes already describe the merged day. The
	// legacy row is removed in the same transaction, so the document is
	// consumed exactly once and a failed import leaves it untouched.
	ImportLLMUsageReport(ctx context.Context, tenantID, sourceKey string, sourceBytes int, rows []LLMUsageReportRow) error
	// LLMUsageReportImported reports whether the legacy JSON document of one
	// tenant was already imported into the usage-report tables.
	LLMUsageReportImported(ctx context.Context, tenantID string) (bool, error)
	// MergeLLMUsageReportDays applies one atomic read-modify-write over the
	// listed days of one tenant. The stored rows of those days are handed to
	// merge, and the rows it returns replace them. Both the read and the
	// write share one transaction, so a concurrent flush of the same tenant
	// waits instead of losing an update.
	MergeLLMUsageReportDays(ctx context.Context, tenantID string, dayKeys []string, merge func(current []LLMUsageReportRow) ([]LLMUsageReportRow, error)) error
	// LoadLLMUsageReportRows loads the rows of one tenant that match the
	// filter.
	LoadLLMUsageReportRows(ctx context.Context, tenantID string, filter LLMUsageReportRowFilter) ([]LLMUsageReportRow, error)
	// DeleteLLMUsageReportDaysBefore drops whole days older than the cutoff
	// and returns the number of removed entry rows.
	DeleteLLMUsageReportDaysBefore(ctx context.Context, tenantID, cutoffDay string) (int64, error)
	// AggregateLLMUsageUserTotals sums the per-user day totals of one tenant.
	// The result holds the scalar counters only: the source maps and the
	// provider fact sets are not summable.
	AggregateLLMUsageUserTotals(ctx context.Context, tenantID string) (map[string]LLMUsageCounters, error)
}
