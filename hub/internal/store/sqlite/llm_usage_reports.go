package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// llmUsageReportEntryColumns are the scalar columns of one usage-report
// entry row. They map one-to-one onto the scalar fields of
// store.LLMUsageCounters; the two counter maps and the two provider fact
// sets live in their own child tables.
var llmUsageReportEntryColumns = []string{
	"input_tokens",
	"output_tokens",
	"total_tokens",
	"cached_input_tokens",
	"cache_write_tokens",
	"usage_anomaly_count",
	"input_cost_rmb",
	"output_cost_rmb",
	"cache_read_cost_rmb",
	"cache_write_cost_rmb",
	"total_cost_rmb",
	"legacy_total_cost_rmb",
	"rmb_priced_input_tokens",
	"rmb_priced_output_tokens",
	"priced_normal_input_tokens",
	"priced_cache_read_tokens",
	"priced_cache_write_tokens",
	"priced_output_tokens",
	"rmb_priced_credits",
	"rmb_priced_requests",
	"rmb_pricing_snapshot_requests",
	"requests",
	"cached_requests",
	"credits",
	"credit_input_component",
	"credit_normal_input_component",
	"credit_cache_read_component",
	"credit_cache_write_component",
	"credit_output_component",
	"credit_minimum_adjustment",
	"credit_rounding_adjustment",
	"credit_unitemized_component",
	"unitemized_requests",
	"unitemized_input_tokens",
	"unitemized_cached_input_tokens",
	"unitemized_cache_write_tokens",
	"unitemized_output_tokens",
}

type llmUsageReportRepo struct {
	db, readDB *sql.DB
}

// NewLLMUsageReportRepository returns the SQLite-backed usage-report store.
func NewLLMUsageReportRepository(db, readDB *sql.DB) store.LLMUsageReportRepository {
	if readDB == nil {
		readDB = db
	}
	return &llmUsageReportRepo{db: db, readDB: readDB}
}

// llmUsageReportEntryInsertIgnoreSQL builds the insert statement for one
// entry row that must not overwrite a stored row.
func llmUsageReportEntryInsertIgnoreSQL() string {
	columns := make([]string, 0, len(llmUsageReportEntryColumns)+5)
	columns = append(columns, "tenant_id", "day", "scope", "entity_key", "hour")
	columns = append(columns, llmUsageReportEntryColumns...)
	placeholders := make([]string, len(columns))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	return fmt.Sprintf(
		"INSERT OR IGNORE INTO llm_usage_report_entries (%s) VALUES (%s)",
		strings.Join(columns, ", "),
		strings.Join(placeholders, ", "),
	)
}

// llmUsageReportEntryInsertSQL builds the insert statement for one entry row.
func llmUsageReportEntryInsertSQL() string {
	columns := make([]string, 0, len(llmUsageReportEntryColumns)+5)
	columns = append(columns, "tenant_id", "day", "scope", "entity_key", "hour")
	columns = append(columns, llmUsageReportEntryColumns...)
	placeholders := make([]string, len(columns))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	return fmt.Sprintf(
		"INSERT INTO llm_usage_report_entries (%s) VALUES (%s)",
		strings.Join(columns, ", "),
		strings.Join(placeholders, ", "),
	)
}

// llmUsageReportEntryArgs flattens one row into the insert arguments.
func llmUsageReportEntryArgs(tenantID string, row store.LLMUsageReportRow) []any {
	c := row.Counters
	args := make([]any, 0, 5+len(llmUsageReportEntryColumns))
	args = append(args, tenantID, row.Day, row.Scope, row.EntityKey, row.Hour)
	args = append(args,
		c.InputTokens,
		c.OutputTokens,
		c.TotalTokens,
		c.CachedInputTokens,
		c.CacheWriteTokens,
		c.UsageAnomalyCount,
		c.InputCostRMB,
		c.OutputCostRMB,
		c.CacheReadCostRMB,
		c.CacheWriteCostRMB,
		c.TotalCostRMB,
		c.LegacyTotalCostRMB,
		c.RMBPricedInputTokens,
		c.RMBPricedOutputTokens,
		c.PricedNormalInputTokens,
		c.PricedCacheReadTokens,
		c.PricedCacheWriteTokens,
		c.PricedOutputTokens,
		c.RMBPricedCredits,
		c.RMBPricedRequests,
		c.RMBPricingSnapshotRequests,
		c.Requests,
		c.CachedRequests,
		c.Credits,
		c.CreditInputComponent,
		c.CreditNormalInputComponent,
		c.CreditCacheReadComponent,
		c.CreditCacheWriteComponent,
		c.CreditOutputComponent,
		c.CreditMinimumAdjustment,
		c.CreditRoundingAdjustment,
		c.CreditUnitemizedComponent,
		c.UnitemizedRequests,
		c.UnitemizedInputTokens,
		c.UnitemizedCachedInputTokens,
		c.UnitemizedCacheWriteTokens,
		c.UnitemizedOutputTokens,
	)
	return args
}

// llmUsageReportScanDest returns the scan destinations of the scalar columns.
func llmUsageReportScanDest(c *store.LLMUsageCounters) []any {
	return []any{
		&c.InputTokens,
		&c.OutputTokens,
		&c.TotalTokens,
		&c.CachedInputTokens,
		&c.CacheWriteTokens,
		&c.UsageAnomalyCount,
		&c.InputCostRMB,
		&c.OutputCostRMB,
		&c.CacheReadCostRMB,
		&c.CacheWriteCostRMB,
		&c.TotalCostRMB,
		&c.LegacyTotalCostRMB,
		&c.RMBPricedInputTokens,
		&c.RMBPricedOutputTokens,
		&c.PricedNormalInputTokens,
		&c.PricedCacheReadTokens,
		&c.PricedCacheWriteTokens,
		&c.PricedOutputTokens,
		&c.RMBPricedCredits,
		&c.RMBPricedRequests,
		&c.RMBPricingSnapshotRequests,
		&c.Requests,
		&c.CachedRequests,
		&c.Credits,
		&c.CreditInputComponent,
		&c.CreditNormalInputComponent,
		&c.CreditCacheReadComponent,
		&c.CreditCacheWriteComponent,
		&c.CreditOutputComponent,
		&c.CreditMinimumAdjustment,
		&c.CreditRoundingAdjustment,
		&c.CreditUnitemizedComponent,
		&c.UnitemizedRequests,
		&c.UnitemizedInputTokens,
		&c.UnitemizedCachedInputTokens,
		&c.UnitemizedCacheWriteTokens,
		&c.UnitemizedOutputTokens,
	}
}

// llmUsageReportQueryer is the subset of database/sql that both a pool and a
// single connection satisfy.
type llmUsageReportQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
}

// llmUsageReportRowKey identifies one entry row inside its child tables.
type llmUsageReportRowKey struct {
	day       string
	scope     string
	entityKey string
	hour      int
}

// llmUsageReportFilter narrows a row load.
type llmUsageReportFilter struct {
	days      []string
	dayPrefix string
	beforeDay string
	scope     string
}

// llmUsageReportFilterClause builds the WHERE clause and its arguments.
func llmUsageReportFilterClause(tenantID string, filter llmUsageReportFilter) (string, []any) {
	where := []string{"tenant_id = ?"}
	args := []any{tenantID}
	if len(filter.days) > 0 {
		where = append(where, "day IN ("+strings.TrimSuffix(strings.Repeat("?,", len(filter.days)), ",")+")")
		for _, day := range filter.days {
			args = append(args, day)
		}
	} else if filter.beforeDay != "" {
		where = append(where, "day < ?")
		args = append(args, filter.beforeDay)
	} else if filter.dayPrefix != "" {
		where = append(where, "day LIKE ?")
		args = append(args, filter.dayPrefix+"%")
	}
	if filter.scope != "" {
		where = append(where, "scope = ?")
		args = append(args, filter.scope)
	}
	return strings.Join(where, " AND "), args
}

// ReplaceLLMUsageReportRows replaces every stored row of one tenant.
//
// The whole import runs in one transaction: a tenant is never observed with
// half of its rows imported.
//
// This clears the tenant. It has no production caller: a path that wires it
// to an administrative action would wipe everything the incremental flush
// wrote. Use ImportLLMUsageReport to bring rows in instead.
func (r *llmUsageReportRepo) ReplaceLLMUsageReportRows(ctx context.Context, tenantID string, rows []store.LLMUsageReportRow) error {
	if r == nil || r.db == nil {
		return errors.New("usage report repository is not available")
	}
	tenantID = normalizeTenantID(tenantID)
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	if _, err := deleteLLMUsageReportRows(ctx, conn, tenantID, llmUsageReportFilter{}); err != nil {
		return err
	}
	if err := insertLLMUsageReportRows(ctx, conn, tenantID, rows); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

// ImportLLMUsageReport fills the rows of one tenant that the legacy
// document carries, records the import marker, and removes the legacy
// settings row in one transaction.
//
// The import never clears the tenant: a stored row keeps its value, so a
// tenant whose rows were written by the incremental flush keeps them and a
// second import neither duplicates nor destroys anything.
func (r *llmUsageReportRepo) ImportLLMUsageReport(ctx context.Context, tenantID, sourceKey string, sourceBytes int, rows []store.LLMUsageReportRow) error {
	if r == nil || r.db == nil {
		return errors.New("usage report repository is not available")
	}
	tenantID = normalizeTenantID(tenantID)
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	// The import fills the gaps; it never clears the tenant. A tenant whose
	// legacy document is gone but whose rows are not (a restored backup, an
	// older process that writes the document again) must keep its history.
	if err := insertLLMUsageReportRowsIgnore(ctx, conn, tenantID, rows); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx,
		"INSERT INTO llm_usage_report_imports (tenant_id, source_key, source_bytes, imported_at) VALUES (?, ?, ?, ?) ON CONFLICT(tenant_id) DO UPDATE SET source_key = excluded.source_key, source_bytes = excluded.source_bytes, imported_at = excluded.imported_at",
		tenantID, sourceKey, sourceBytes, time.Now().UTC().Format(time.RFC3339),
	); err != nil {
		return err
	}
	if strings.TrimSpace(sourceKey) != "" {
		if _, err := conn.ExecContext(ctx, "DELETE FROM system_settings WHERE key = ?", sourceKey); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

// LLMUsageReportImported reports whether the legacy JSON document of one
// tenant was already imported into the usage-report tables.
func (r *llmUsageReportRepo) LLMUsageReportImported(ctx context.Context, tenantID string) (bool, error) {
	if r == nil || r.readDB == nil {
		return false, errors.New("usage report repository is not available")
	}
	var sourceKey string
	err := r.readDB.QueryRowContext(ctx,
		"SELECT source_key FROM llm_usage_report_imports WHERE tenant_id = ?",
		normalizeTenantID(tenantID),
	).Scan(&sourceKey)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// MergeLLMUsageReportDays applies one atomic read-modify-write over the
// listed days of one tenant.
//
// The stored rows of those days are handed to merge, and the rows it returns
// replace them. The read and the write share one write transaction, so a
// concurrent flush of the same tenant waits instead of losing an update.
func (r *llmUsageReportRepo) MergeLLMUsageReportDays(ctx context.Context, tenantID string, dayKeys []string, merge func(current []store.LLMUsageReportRow) ([]store.LLMUsageReportRow, error)) error {
	if r == nil || r.db == nil {
		return errors.New("usage report repository is not available")
	}
	if merge == nil {
		return errors.New("usage report merge is not available")
	}
	tenantID = normalizeTenantID(tenantID)
	days := normalizeLLMUsageReportDayKeys(dayKeys)
	if len(days) == 0 {
		return nil
	}
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	current, err := loadLLMUsageReportRowsOn(ctx, conn, tenantID, llmUsageReportFilter{days: days})
	if err != nil {
		return err
	}
	next, err := merge(current)
	if err != nil {
		return err
	}
	if _, err := deleteLLMUsageReportRows(ctx, conn, tenantID, llmUsageReportFilter{days: days}); err != nil {
		return err
	}
	if err := insertLLMUsageReportRows(ctx, conn, tenantID, next); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

// LoadLLMUsageReportRows loads the rows of one tenant that match the filter.
func (r *llmUsageReportRepo) LoadLLMUsageReportRows(ctx context.Context, tenantID string, filter store.LLMUsageReportRowFilter) ([]store.LLMUsageReportRow, error) {
	if r == nil || r.readDB == nil {
		return nil, errors.New("usage report repository is not available")
	}
	return loadLLMUsageReportRowsOn(ctx, r.readDB, normalizeTenantID(tenantID), llmUsageReportFilter{
		days:      normalizeLLMUsageReportDayKeys(filter.Days),
		dayPrefix: filter.DayPrefix,
		scope:     filter.Scope,
	})
}

// DeleteLLMUsageReportDaysBefore drops whole days older than the cutoff.
func (r *llmUsageReportRepo) DeleteLLMUsageReportDaysBefore(ctx context.Context, tenantID, cutoffDay string) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("usage report repository is not available")
	}
	tenantID = normalizeTenantID(tenantID)
	cutoffDay = strings.TrimSpace(cutoffDay)
	if cutoffDay == "" {
		return 0, nil
	}
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	removed, err := deleteLLMUsageReportRows(ctx, conn, tenantID, llmUsageReportFilter{beforeDay: cutoffDay})
	if err != nil {
		return 0, err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return 0, err
	}
	committed = true
	return removed, nil
}

// AggregateLLMUsageUserTotals sums the per-user day totals of one tenant.
//
// This reproduces the reduction the document walk performed: the day totals of
// every day are summed, the two counter maps add up per source key, and the
// provider facts are unioned. Only the day-total rows take part, so the
// aggregate never walks the hourly buckets.
//
// Only keys that are already trimmed and lower-cased are counted: the
// document walk this replaces could never match any other spelling.
func (r *llmUsageReportRepo) AggregateLLMUsageUserTotals(ctx context.Context, tenantID string) (map[string]store.LLMUsageCounters, error) {
	if r == nil || r.readDB == nil {
		return nil, errors.New("usage report repository is not available")
	}
	tenantID = normalizeTenantID(tenantID)
	out := map[string]store.LLMUsageCounters{}
	sums := make([]string, 0, len(llmUsageReportEntryColumns))
	for _, column := range llmUsageReportEntryColumns {
		sums = append(sums, "SUM("+column+")")
	}
	query := fmt.Sprintf(
		"SELECT entity_key, %s FROM llm_usage_report_entries WHERE tenant_id = ? AND scope = ? AND hour = ? AND entity_key = lower(trim(entity_key)) GROUP BY entity_key",
		strings.Join(sums, ", "),
	)
	rows, err := r.readDB.QueryContext(ctx, query, tenantID, store.LLMUsageReportScopeUser, store.LLMUsageReportHourTotal)
	if err != nil {
		return nil, err
	}
	out, err = scanLLMUsageReportUserTotals(rows, out)
	if err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	// The counter maps add up per source key.
	sourceRows, err := r.readDB.QueryContext(ctx,
		"SELECT entity_key, kind, source_key, SUM(value) FROM llm_usage_report_sources WHERE tenant_id = ? AND scope = ? AND hour = ? GROUP BY entity_key, kind, source_key",
		tenantID, store.LLMUsageReportScopeUser, store.LLMUsageReportHourTotal)
	if err != nil {
		return nil, err
	}
	for sourceRows.Next() {
		var entityKey, kind, sourceKey string
		var value int64
		if err := sourceRows.Scan(&entityKey, &kind, &sourceKey, &value); err != nil {
			_ = sourceRows.Close()
			return nil, err
		}
		counters, ok := out[entityKey]
		if !ok {
			continue
		}
		switch kind {
		case store.LLMUsageReportSourceKindCacheUsage:
			if counters.CacheUsageSources == nil {
				counters.CacheUsageSources = map[string]int64{}
			}
			counters.CacheUsageSources[sourceKey] = value
		case store.LLMUsageReportSourceKindPricing:
			if counters.PricingSources == nil {
				counters.PricingSources = map[string]int64{}
			}
			counters.PricingSources[sourceKey] = value
		}
		out[entityKey] = counters
	}
	if err := sourceRows.Err(); err != nil {
		_ = sourceRows.Close()
		return nil, err
	}
	_ = sourceRows.Close()
	// The provider facts are sets: the same tuple is counted once.
	multiplierRows, err := r.readDB.QueryContext(ctx,
		"SELECT DISTINCT entity_key, provider_id, provider_name, multiplier, multiplier_source FROM llm_usage_report_provider_multipliers WHERE tenant_id = ? AND scope = ? AND hour = ?",
		tenantID, store.LLMUsageReportScopeUser, store.LLMUsageReportHourTotal)
	if err != nil {
		return nil, err
	}
	for multiplierRows.Next() {
		var entityKey, providerID, providerName, multiplierSource string
		var multiplier float64
		if err := multiplierRows.Scan(&entityKey, &providerID, &providerName, &multiplier, &multiplierSource); err != nil {
			_ = multiplierRows.Close()
			return nil, err
		}
		counters, ok := out[entityKey]
		if !ok {
			continue
		}
		counters.ProviderMultipliers = append(counters.ProviderMultipliers, store.LLMUsageProviderMultiplier{
			ProviderID:       providerID,
			ProviderName:     providerName,
			Multiplier:       multiplier,
			MultiplierSource: multiplierSource,
		})
		out[entityKey] = counters
	}
	if err := multiplierRows.Err(); err != nil {
		_ = multiplierRows.Close()
		return nil, err
	}
	_ = multiplierRows.Close()
	pricingRows, err := r.readDB.QueryContext(ctx,
		"SELECT DISTINCT entity_key, provider_id, provider_name, input_credits_per_10k, output_credits_per_10k, cache_read_credits_per_10k, cache_write_credits_per_10k, input_rmb_per_10k, output_rmb_per_10k, cache_read_rmb_per_10k, cache_write_rmb_per_10k FROM llm_usage_report_provider_pricing WHERE tenant_id = ? AND scope = ? AND hour = ?",
		tenantID, store.LLMUsageReportScopeUser, store.LLMUsageReportHourTotal)
	if err != nil {
		return nil, err
	}
	for pricingRows.Next() {
		var entityKey, providerID, providerName string
		var input, output, read, write, inputRMB, outputRMB, readRMB, writeRMB float64
		if err := pricingRows.Scan(&entityKey, &providerID, &providerName, &input, &output, &read, &write, &inputRMB, &outputRMB, &readRMB, &writeRMB); err != nil {
			_ = pricingRows.Close()
			return nil, err
		}
		counters, ok := out[entityKey]
		if !ok {
			continue
		}
		counters.ProviderPricing = append(counters.ProviderPricing, store.LLMUsageProviderPricing{
			ProviderID:              providerID,
			ProviderName:            providerName,
			InputCreditsPer10K:      input,
			OutputCreditsPer10K:     output,
			CacheReadCreditsPer10K:  read,
			CacheWriteCreditsPer10K: write,
			InputRMBPer10K:          inputRMB,
			OutputRMBPer10K:         outputRMB,
			CacheReadRMBPer10K:      readRMB,
			CacheWriteRMBPer10K:     writeRMB,
		})
		out[entityKey] = counters
	}
	if err := pricingRows.Err(); err != nil {
		_ = pricingRows.Close()
		return nil, err
	}
	_ = pricingRows.Close()
	return out, nil
}

// scanLLMUsageReportUserTotals reads the grouped per-user counters.
func scanLLMUsageReportUserTotals(rows *sql.Rows, out map[string]store.LLMUsageCounters) (map[string]store.LLMUsageCounters, error) {
	for rows.Next() {
		var entityKey string
		counters := store.LLMUsageCounters{}
		dest := append([]any{&entityKey}, llmUsageReportScanDest(&counters)...)
		if err := rows.Scan(dest...); err != nil {
			return out, err
		}
		out[entityKey] = counters
	}
	return out, nil
}

// normalizeLLMUsageReportDayKeys drops empty keys and duplicates.
func normalizeLLMUsageReportDayKeys(dayKeys []string) []string {
	if len(dayKeys) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(dayKeys))
	out := make([]string, 0, len(dayKeys))
	for _, key := range dayKeys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	return out
}

// loadLLMUsageReportRowsOn reads the entry rows and their child rows.
func loadLLMUsageReportRowsOn(ctx context.Context, q llmUsageReportQueryer, tenantID string, filter llmUsageReportFilter) ([]store.LLMUsageReportRow, error) {
	where, args := llmUsageReportFilterClause(tenantID, filter)
	columns := make([]string, 0, len(llmUsageReportEntryColumns)+4)
	columns = append(columns, "day", "scope", "entity_key", "hour")
	columns = append(columns, llmUsageReportEntryColumns...)
	query := fmt.Sprintf(
		"SELECT %s FROM llm_usage_report_entries WHERE %s ORDER BY day, scope, entity_key, hour",
		strings.Join(columns, ", "),
		where,
	)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.LLMUsageReportRow, 0, 256)
	for rows.Next() {
		var row store.LLMUsageReportRow
		counters := store.LLMUsageCounters{}
		dest := append([]any{&row.Day, &row.Scope, &row.EntityKey, &row.Hour}, llmUsageReportScanDest(&counters)...)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		row.Counters = counters
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := loadLLMUsageReportChildren(ctx, q, tenantID, filter, out); err != nil {
		return nil, err
	}
	return out, nil
}

// loadLLMUsageReportChildren attaches the counter maps and the provider fact
// sets to the loaded entry rows.
func loadLLMUsageReportChildren(ctx context.Context, q llmUsageReportQueryer, tenantID string, filter llmUsageReportFilter, rows []store.LLMUsageReportRow) error {
	if len(rows) == 0 {
		return nil
	}
	index := make(map[llmUsageReportRowKey]*store.LLMUsageCounters, len(rows))
	for i := range rows {
		key := llmUsageReportRowKey{rows[i].Day, rows[i].Scope, rows[i].EntityKey, rows[i].Hour}
		index[key] = &rows[i].Counters
	}
	where, args := llmUsageReportFilterClause(tenantID, filter)
	// The counter maps add up per source key.
	sourceRows, err := q.QueryContext(ctx,
		"SELECT day, scope, entity_key, hour, kind, source_key, value FROM llm_usage_report_sources WHERE "+where,
		args...)
	if err != nil {
		return err
	}
	for sourceRows.Next() {
		var day, scope, entityKey, kind, sourceKey string
		var hour int
		var value int64
		if err := sourceRows.Scan(&day, &scope, &entityKey, &hour, &kind, &sourceKey, &value); err != nil {
			_ = sourceRows.Close()
			return err
		}
		counters, ok := index[llmUsageReportRowKey{day, scope, entityKey, hour}]
		if !ok {
			continue
		}
		switch kind {
		case store.LLMUsageReportSourceKindCacheUsage:
			if counters.CacheUsageSources == nil {
				counters.CacheUsageSources = map[string]int64{}
			}
			counters.CacheUsageSources[sourceKey] = value
		case store.LLMUsageReportSourceKindPricing:
			if counters.PricingSources == nil {
				counters.PricingSources = map[string]int64{}
			}
			counters.PricingSources[sourceKey] = value
		}
	}
	if err := sourceRows.Err(); err != nil {
		_ = sourceRows.Close()
		return err
	}
	_ = sourceRows.Close()
	// The provider facts are sets: the same tuple is stored once.
	multiplierRows, err := q.QueryContext(ctx,
		"SELECT day, scope, entity_key, hour, provider_id, provider_name, multiplier, multiplier_source FROM llm_usage_report_provider_multipliers WHERE "+where,
		args...)
	if err != nil {
		return err
	}
	for multiplierRows.Next() {
		var day, scope, entityKey, providerID, providerName, multiplierSource string
		var hour int
		var multiplier float64
		if err := multiplierRows.Scan(&day, &scope, &entityKey, &hour, &providerID, &providerName, &multiplier, &multiplierSource); err != nil {
			_ = multiplierRows.Close()
			return err
		}
		counters, ok := index[llmUsageReportRowKey{day, scope, entityKey, hour}]
		if !ok {
			continue
		}
		counters.ProviderMultipliers = append(counters.ProviderMultipliers, store.LLMUsageProviderMultiplier{
			ProviderID:       providerID,
			ProviderName:     providerName,
			Multiplier:       multiplier,
			MultiplierSource: multiplierSource,
		})
	}
	if err := multiplierRows.Err(); err != nil {
		_ = multiplierRows.Close()
		return err
	}
	_ = multiplierRows.Close()
	pricingRows, err := q.QueryContext(ctx,
		"SELECT day, scope, entity_key, hour, provider_id, provider_name, input_credits_per_10k, output_credits_per_10k, cache_read_credits_per_10k, cache_write_credits_per_10k, input_rmb_per_10k, output_rmb_per_10k, cache_read_rmb_per_10k, cache_write_rmb_per_10k FROM llm_usage_report_provider_pricing WHERE "+where,
		args...)
	if err != nil {
		return err
	}
	for pricingRows.Next() {
		var day, scope, entityKey, providerID, providerName string
		var hour int
		var input, output, read, write, inputRMB, outputRMB, readRMB, writeRMB float64
		if err := pricingRows.Scan(&day, &scope, &entityKey, &hour, &providerID, &providerName, &input, &output, &read, &write, &inputRMB, &outputRMB, &readRMB, &writeRMB); err != nil {
			_ = pricingRows.Close()
			return err
		}
		counters, ok := index[llmUsageReportRowKey{day, scope, entityKey, hour}]
		if !ok {
			continue
		}
		counters.ProviderPricing = append(counters.ProviderPricing, store.LLMUsageProviderPricing{
			ProviderID:              providerID,
			ProviderName:            providerName,
			InputCreditsPer10K:      input,
			OutputCreditsPer10K:     output,
			CacheReadCreditsPer10K:  read,
			CacheWriteCreditsPer10K: write,
			InputRMBPer10K:          inputRMB,
			OutputRMBPer10K:         outputRMB,
			CacheReadRMBPer10K:      readRMB,
			CacheWriteRMBPer10K:     writeRMB,
		})
	}
	if err := pricingRows.Err(); err != nil {
		_ = pricingRows.Close()
		return err
	}
	_ = pricingRows.Close()
	return nil
}

// deleteLLMUsageReportRows removes the rows of one tenant.
//
// A non-empty days list removes exactly those days; a cutoff removes every
// day older than it; an empty filter removes every row of the tenant.
func deleteLLMUsageReportRows(ctx context.Context, q llmUsageReportQueryer, tenantID string, filter llmUsageReportFilter) (int64, error) {
	where, args := llmUsageReportFilterClause(tenantID, filter)
	var removed int64
	for _, table := range []string{
		"llm_usage_report_sources",
		"llm_usage_report_provider_multipliers",
		"llm_usage_report_provider_pricing",
		"llm_usage_report_entries",
	} {
		result, err := q.ExecContext(ctx, "DELETE FROM "+table+" WHERE "+where, args...)
		if err != nil {
			return 0, err
		}
		if table == "llm_usage_report_entries" {
			if affected, err := result.RowsAffected(); err == nil {
				removed = affected
			}
		}
	}
	return removed, nil
}

// insertLLMUsageReportRows writes the entry rows and their child rows.
//
// The statements are prepared once: the import of a production document
// writes hundreds of thousands of rows, and an unprepared ExecContext would
// re-prepare every single one of them.
func insertLLMUsageReportRows(ctx context.Context, q llmUsageReportQueryer, tenantID string, rows []store.LLMUsageReportRow) error {
	return insertLLMUsageReportRowsWith(ctx, q, tenantID, rows, false)
}

// insertLLMUsageReportRowsIgnore fills the gaps of the stored rows instead
// of replacing them.
//
// The import of a legacy document must never clear the tenant: a tenant
// that has rows but no legacy document (a restored backup, an older process
// that writes the document again) would lose its whole history. A stored
// row keeps its value, so the import can neither double count nor destroy.
func insertLLMUsageReportRowsIgnore(ctx context.Context, q llmUsageReportQueryer, tenantID string, rows []store.LLMUsageReportRow) error {
	return insertLLMUsageReportRowsWith(ctx, q, tenantID, rows, true)
}

func insertLLMUsageReportRowsWith(ctx context.Context, q llmUsageReportQueryer, tenantID string, rows []store.LLMUsageReportRow, ignoreExisting bool) error {
	if len(rows) == 0 {
		return nil
	}
	entrySQL := llmUsageReportEntryInsertSQL()
	sourceSQL := "INSERT INTO llm_usage_report_sources (tenant_id, day, scope, entity_key, hour, kind, source_key, value) VALUES (?, ?, ?, ?, ?, ?, ?, ?)"
	if ignoreExisting {
		entrySQL = llmUsageReportEntryInsertIgnoreSQL()
		sourceSQL = "INSERT OR IGNORE INTO llm_usage_report_sources (tenant_id, day, scope, entity_key, hour, kind, source_key, value) VALUES (?, ?, ?, ?, ?, ?, ?, ?)"
	}
	entryStmt, err := q.PrepareContext(ctx, entrySQL)
	if err != nil {
		return err
	}
	defer func() { _ = entryStmt.Close() }()
	sourceStmt, err := q.PrepareContext(ctx, sourceSQL)
	if err != nil {
		return err
	}
	defer func() { _ = sourceStmt.Close() }()
	multiplierStmt, err := q.PrepareContext(ctx,
		"INSERT OR IGNORE INTO llm_usage_report_provider_multipliers (tenant_id, day, scope, entity_key, hour, provider_id, provider_name, multiplier, multiplier_source) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)")
	if err != nil {
		return err
	}
	defer func() { _ = multiplierStmt.Close() }()
	pricingStmt, err := q.PrepareContext(ctx,
		"INSERT OR IGNORE INTO llm_usage_report_provider_pricing (tenant_id, day, scope, entity_key, hour, provider_id, provider_name, input_credits_per_10k, output_credits_per_10k, cache_read_credits_per_10k, cache_write_credits_per_10k, input_rmb_per_10k, output_rmb_per_10k, cache_read_rmb_per_10k, cache_write_rmb_per_10k) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
	if err != nil {
		return err
	}
	defer func() { _ = pricingStmt.Close() }()
	for _, row := range rows {
		if _, err := entryStmt.ExecContext(ctx, llmUsageReportEntryArgs(tenantID, row)...); err != nil {
			return err
		}
		for kind, sources := range map[string]map[string]int64{
			store.LLMUsageReportSourceKindCacheUsage: row.Counters.CacheUsageSources,
			store.LLMUsageReportSourceKindPricing:    row.Counters.PricingSources,
		} {
			for sourceKey, value := range sources {
				if _, err := sourceStmt.ExecContext(ctx, tenantID, row.Day, row.Scope, row.EntityKey, row.Hour, kind, sourceKey, value); err != nil {
					return err
				}
			}
		}
		for _, item := range row.Counters.ProviderMultipliers {
			if _, err := multiplierStmt.ExecContext(ctx, tenantID, row.Day, row.Scope, row.EntityKey, row.Hour, item.ProviderID, item.ProviderName, item.Multiplier, item.MultiplierSource); err != nil {
				return err
			}
		}
		for _, item := range row.Counters.ProviderPricing {
			if _, err := pricingStmt.ExecContext(ctx, tenantID, row.Day, row.Scope, row.EntityKey, row.Hour, item.ProviderID, item.ProviderName,
				item.InputCreditsPer10K, item.OutputCreditsPer10K, item.CacheReadCreditsPer10K, item.CacheWriteCreditsPer10K,
				item.InputRMBPer10K, item.OutputRMBPer10K, item.CacheReadRMBPer10K, item.CacheWriteRMBPer10K); err != nil {
				return err
			}
		}
	}
	return nil
}

