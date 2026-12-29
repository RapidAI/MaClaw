package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// llmEndpointAccessLogRepo stores the LLM endpoint access log of every tenant
// in relational rows.
//
// The log used to live as one multi-megabyte JSON document inside
// system_settings, which forced every flush to parse the whole document and
// write it back. Rows make the flush incremental: only the new entries are
// written, and only the rows that fell out of the keep window are deleted.
type llmEndpointAccessLogRepo struct {
	db, readDB *sql.DB
}

// llmEndpointAccessLogQueryer is the subset of database/sql that both a pool
// and a single connection satisfy.
type llmEndpointAccessLogQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
}

// llmEndpointAccessLogRowScanner reads one access log entry row.
type llmEndpointAccessLogRowScanner interface {
	Scan(dest ...any) error
}

// llmEndpointAccessLogTimeFormat renders a timestamp in a fixed width, so the
// stored text sorts the same way the instants do.
const llmEndpointAccessLogTimeFormat = "2006-01-02T15:04:05.000000000Z07:00"

// llmEndpointAccessLogEntryColumns are the columns of one access log entry.
const llmEndpointAccessLogEntryColumns = "id, email, client_ip, requested_model, authorized_model, provider_id, status_code, error_code, input_tokens, output_tokens, total_tokens, cached_input_tokens, cache_write_tokens, cache_usage_source, usage_anomaly, pricing_source, input_cost_rmb, output_cost_rmb, cache_read_cost_rmb, cache_write_cost_rmb, total_cost_rmb, credit_multiplier, credits, billing_recorded, request_bytes, request_body, created_at, metadata"

// llmEndpointAccessLogEntryReadColumns are the columns a state read loads.
//
// The request body is left out on purpose: it is the largest part of an entry
// and a caller usually shows one page of the log.
const llmEndpointAccessLogEntryReadColumns = "id, email, client_ip, requested_model, authorized_model, provider_id, status_code, error_code, input_tokens, output_tokens, total_tokens, cached_input_tokens, cache_write_tokens, cache_usage_source, usage_anomaly, pricing_source, input_cost_rmb, output_cost_rmb, cache_read_cost_rmb, cache_write_cost_rmb, total_cost_rmb, credit_multiplier, credits, billing_recorded, request_bytes, created_at, metadata"

// NewLLMEndpointAccessLogRepository returns the SQLite-backed access-log store.
func NewLLMEndpointAccessLogRepository(db, readDB *sql.DB) store.LLMEndpointAccessLogRepository {
	if readDB == nil {
		readDB = db
	}
	return &llmEndpointAccessLogRepo{db: db, readDB: readDB}
}

// AppendLLMEndpointAccessLogs stores one batch of access log facts of one
// tenant.
//
// The entries, the per-address counters and the lifetime counter are written
// in one transaction, and the keep window is applied inside it, so a flush
// never rewrites the whole retained history.
func (r *llmEndpointAccessLogRepo) AppendLLMEndpointAccessLogs(ctx context.Context, tenantID string, batch store.LLMEndpointAccessLogBatch) error {
	if r == nil || r.db == nil {
		return errors.New("access log repository is not available")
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
	if err := insertLLMEndpointAccessLogEntries(ctx, conn, tenantID, batch.Entries, true); err != nil {
		return err
	}
	if err := addLLMEndpointAccessLogIPCounts(ctx, conn, tenantID, batch.IPCounts); err != nil {
		return err
	}
	if err := addLLMEndpointAccessLogTotalRequests(ctx, conn, tenantID, batch.TotalRequests); err != nil {
		return err
	}
	if err := pruneLLMEndpointAccessLogEntries(ctx, conn, tenantID); err != nil {
		return err
	}
	if err := foldLLMEndpointAccessLogIPCounts(ctx, conn, tenantID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

// ReplaceLLMEndpointAccessLogs replaces the whole stored state of one tenant.
//
// The whole replacement runs in one transaction: a tenant is never observed
// with half of its rows written.
func (r *llmEndpointAccessLogRepo) ReplaceLLMEndpointAccessLogs(ctx context.Context, tenantID string, batch store.LLMEndpointAccessLogBatch) error {
	if r == nil || r.db == nil {
		return errors.New("access log repository is not available")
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
	if err := deleteLLMEndpointAccessLogRows(ctx, conn, tenantID); err != nil {
		return err
	}
	if err := insertLLMEndpointAccessLogEntries(ctx, conn, tenantID, batch.Entries, true); err != nil {
		return err
	}
	if err := writeLLMEndpointAccessLogIPCounts(ctx, conn, tenantID, batch.IPCounts); err != nil {
		return err
	}
	if err := writeLLMEndpointAccessLogTotalRequests(ctx, conn, tenantID, batch.TotalRequests); err != nil {
		return err
	}
	if err := pruneLLMEndpointAccessLogEntries(ctx, conn, tenantID); err != nil {
		return err
	}
	if err := foldLLMEndpointAccessLogIPCounts(ctx, conn, tenantID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

// ImportLLMEndpointAccessLogs imports the legacy JSON document of one tenant
// into the tables and removes the legacy settings row, in one transaction.
//
// The import never clears the tenant: an entry that is already stored keeps
// its facts, and the counters keep the larger of the two values. A document
// that shows up after the first import (an older process that still writes
// it, a restore from backup) is therefore neither dropped nor counted twice.
//
// A failed import rolls the whole transaction back, so the legacy row stays
// untouched and the next load retries it.
func (r *llmEndpointAccessLogRepo) ImportLLMEndpointAccessLogs(ctx context.Context, tenantID, sourceKey string, sourceBytes int, batch store.LLMEndpointAccessLogBatch) error {
	if r == nil || r.db == nil {
		return errors.New("access log repository is not available")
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
	if err := insertLLMEndpointAccessLogEntries(ctx, conn, tenantID, batch.Entries, true); err != nil {
		return err
	}
	if err := mergeLLMEndpointAccessLogIPCounts(ctx, conn, tenantID, batch.IPCounts); err != nil {
		return err
	}
	if err := mergeLLMEndpointAccessLogTotalRequests(ctx, conn, tenantID, batch.TotalRequests); err != nil {
		return err
	}
	if err := pruneLLMEndpointAccessLogEntries(ctx, conn, tenantID); err != nil {
		return err
	}
	if err := foldLLMEndpointAccessLogIPCounts(ctx, conn, tenantID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx,
		"INSERT INTO llm_endpoint_access_log_imports (tenant_id, source_key, source_bytes, imported_at) VALUES (?, ?, ?, ?) ON CONFLICT(tenant_id) DO UPDATE SET source_key = excluded.source_key, source_bytes = excluded.source_bytes, imported_at = excluded.imported_at",
		tenantID,
		sourceKey,
		sourceBytes,
		time.Now().UTC().Format(time.RFC3339),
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

// LoadLLMEndpointAccessLogState reads the stored state of one tenant.
//
// The request bodies are not read: they are large, and a caller usually shows
// one page of the log.
func (r *llmEndpointAccessLogRepo) LoadLLMEndpointAccessLogState(ctx context.Context, tenantID string) (*store.LLMEndpointAccessLogState, error) {
	if r == nil || r.readDB == nil {
		return nil, errors.New("access log repository is not available")
	}
	tenantID = normalizeTenantID(tenantID)
	state := &store.LLMEndpointAccessLogState{IPCounts: map[string]int64{}}
	var total int64
	err := r.readDB.QueryRowContext(ctx,
		"SELECT total_requests FROM llm_endpoint_access_log_counters WHERE tenant_id = ?",
		tenantID,
	).Scan(&total)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	state.TotalRequests = total
	countRows, err := r.readDB.QueryContext(ctx,
		"SELECT client_ip, count FROM llm_endpoint_access_log_ip_counts WHERE tenant_id = ?",
		tenantID,
	)
	if err != nil {
		return nil, err
	}
	for countRows.Next() {
		var ip string
		var count int64
		if err := countRows.Scan(&ip, &count); err != nil {
			_ = countRows.Close()
			return nil, err
		}
		state.IPCounts[ip] = count
	}
	if err := countRows.Err(); err != nil {
		_ = countRows.Close()
		return nil, err
	}
	_ = countRows.Close()
	entryRows, err := r.readDB.QueryContext(ctx,
		"SELECT "+llmEndpointAccessLogEntryReadColumns+" FROM llm_endpoint_access_log_entries WHERE tenant_id = ? ORDER BY created_at ASC, seq ASC",
		tenantID,
	)
	if err != nil {
		return nil, err
	}
	defer entryRows.Close()
	for entryRows.Next() {
		entry, err := scanLLMEndpointAccessLogEntry(entryRows)
		if err != nil {
			return nil, err
		}
		state.Entries = append(state.Entries, entry)
	}
	if err := entryRows.Err(); err != nil {
		return nil, err
	}
	return state, nil
}

// LoadLLMEndpointAccessLogBodies reads the request bodies of the listed
// entries of one tenant.
func (r *llmEndpointAccessLogRepo) LoadLLMEndpointAccessLogBodies(ctx context.Context, tenantID string, ids []string) (map[string]string, error) {
	if r == nil || r.readDB == nil {
		return nil, errors.New("access log repository is not available")
	}
	out := map[string]string{}
	tenantID = normalizeTenantID(tenantID)
	ids = normalizeLLMEndpointAccessLogIDs(ids)
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids)+1)
	args = append(args, tenantID)
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := r.readDB.QueryContext(ctx,
		"SELECT id, request_body FROM llm_endpoint_access_log_entries WHERE tenant_id = ? AND id IN ("+placeholders+")",
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, body string
		if err := rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		out[id] = body
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// insertLLMEndpointAccessLogEntries writes the entries of one batch.
//
// An entry that is already stored keeps its facts: the id of an entry is
// unique per tenant, so a replayed batch cannot duplicate a row.
func insertLLMEndpointAccessLogEntries(ctx context.Context, q llmEndpointAccessLogQueryer, tenantID string, entries []store.LLMEndpointAccessLogEntry, ignoreExisting bool) error {
	if len(entries) == 0 {
		return nil
	}
	stmt, err := q.PrepareContext(ctx, llmEndpointAccessLogEntryInsertSQL(ignoreExisting))
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, entry := range entries {
		args, err := llmEndpointAccessLogEntryArgs(tenantID, entry)
		if err != nil {
			return err
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

// llmEndpointAccessLogEntryInsertSQL builds the insert statement of one entry.
func llmEndpointAccessLogEntryInsertSQL(ignoreExisting bool) string {
	columns := strings.Split(llmEndpointAccessLogEntryColumns, ", ")
	all := append([]string{"tenant_id"}, columns...)
	placeholders := make([]string, len(all))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	prefix := "INSERT INTO"
	if ignoreExisting {
		prefix = "INSERT OR IGNORE INTO"
	}
	return fmt.Sprintf(
		"%s llm_endpoint_access_log_entries (%s) VALUES (%s)",
		prefix,
		strings.Join(all, ", "),
		strings.Join(placeholders, ", "),
	)
}

// llmEndpointAccessLogEntryArgs flattens one entry into the insert arguments.
func llmEndpointAccessLogEntryArgs(tenantID string, entry store.LLMEndpointAccessLogEntry) ([]any, error) {
	metadata := "{}"
	if len(entry.Metadata) > 0 {
		data, err := json.Marshal(entry.Metadata)
		if err != nil {
			return nil, err
		}
		metadata = string(data)
	}
	createdAt := ""
	if !entry.CreatedAt.IsZero() {
		createdAt = entry.CreatedAt.UTC().Format(llmEndpointAccessLogTimeFormat)
	}
	return []any{
		tenantID,
		entry.ID,
		entry.Email,
		entry.ClientIP,
		entry.RequestedModel,
		entry.AuthorizedModel,
		entry.ProviderID,
		entry.StatusCode,
		entry.ErrorCode,
		entry.InputTokens,
		entry.OutputTokens,
		entry.TotalTokens,
		entry.CachedInputTokens,
		entry.CacheWriteTokens,
		entry.CacheUsageSource,
		entry.UsageAnomaly,
		entry.PricingSource,
		entry.InputCostRMB,
		entry.OutputCostRMB,
		entry.CacheReadCostRMB,
		entry.CacheWriteCostRMB,
		entry.TotalCostRMB,
		entry.CreditMultiplier,
		entry.Credits,
		boolToInt(entry.BillingRecorded),
		entry.RequestBytes,
		entry.RequestBody,
		createdAt,
		metadata,
	}, nil
}

// scanLLMEndpointAccessLogEntry reads one entry row without its request body.
func scanLLMEndpointAccessLogEntry(row llmEndpointAccessLogRowScanner) (store.LLMEndpointAccessLogEntry, error) {
	var entry store.LLMEndpointAccessLogEntry
	var billingRecorded int
	var createdAt, metadata string
	if err := row.Scan(
		&entry.ID,
		&entry.Email,
		&entry.ClientIP,
		&entry.RequestedModel,
		&entry.AuthorizedModel,
		&entry.ProviderID,
		&entry.StatusCode,
		&entry.ErrorCode,
		&entry.InputTokens,
		&entry.OutputTokens,
		&entry.TotalTokens,
		&entry.CachedInputTokens,
		&entry.CacheWriteTokens,
		&entry.CacheUsageSource,
		&entry.UsageAnomaly,
		&entry.PricingSource,
		&entry.InputCostRMB,
		&entry.OutputCostRMB,
		&entry.CacheReadCostRMB,
		&entry.CacheWriteCostRMB,
		&entry.TotalCostRMB,
		&entry.CreditMultiplier,
		&entry.Credits,
		&billingRecorded,
		&entry.RequestBytes,
		&createdAt,
		&metadata,
	); err != nil {
		return store.LLMEndpointAccessLogEntry{}, err
	}
	entry.BillingRecorded = billingRecorded != 0
	entry.CreatedAt = llmEndpointAccessLogTimeValue(createdAt)
	if err := decodeLLMEndpointAccessLogMetadata(metadata, &entry); err != nil {
		return store.LLMEndpointAccessLogEntry{}, err
	}
	return entry, nil
}

// decodeLLMEndpointAccessLogMetadata reads the metadata object of one entry.
func decodeLLMEndpointAccessLogMetadata(text string, entry *store.LLMEndpointAccessLogEntry) error {
	text = strings.TrimSpace(text)
	if text == "" || text == "{}" || text == "null" {
		return nil
	}
	if err := json.Unmarshal([]byte(text), &entry.Metadata); err != nil {
		return err
	}
	return nil
}

// addLLMEndpointAccessLogIPCounts adds the requests of one batch to the
// stored per-address counters.
func addLLMEndpointAccessLogIPCounts(ctx context.Context, q llmEndpointAccessLogQueryer, tenantID string, counts map[string]int64) error {
	if len(counts) == 0 {
		return nil
	}
	stmt, err := q.PrepareContext(ctx,
		"INSERT INTO llm_endpoint_access_log_ip_counts (tenant_id, client_ip, count) VALUES (?, ?, ?) ON CONFLICT(tenant_id, client_ip) DO UPDATE SET count = count + excluded.count")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for ip, count := range counts {
		if _, err := stmt.ExecContext(ctx, tenantID, ip, count); err != nil {
			return err
		}
	}
	return nil
}

// mergeLLMEndpointAccessLogIPCounts merges the per-address counters of a
// legacy document into the stored ones.
//
// The counters keep the larger of the two values: the legacy document and the
// stored rows describe the same requests, so adding them would count every
// request twice.
func mergeLLMEndpointAccessLogIPCounts(ctx context.Context, q llmEndpointAccessLogQueryer, tenantID string, counts map[string]int64) error {
	if len(counts) == 0 {
		return nil
	}
	stmt, err := q.PrepareContext(ctx,
		"INSERT INTO llm_endpoint_access_log_ip_counts (tenant_id, client_ip, count) VALUES (?, ?, ?) ON CONFLICT(tenant_id, client_ip) DO UPDATE SET count = MAX(count, excluded.count)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for ip, count := range counts {
		if _, err := stmt.ExecContext(ctx, tenantID, ip, count); err != nil {
			return err
		}
	}
	return nil
}

// writeLLMEndpointAccessLogIPCounts replaces the stored per-address counters
// of one tenant.
func writeLLMEndpointAccessLogIPCounts(ctx context.Context, q llmEndpointAccessLogQueryer, tenantID string, counts map[string]int64) error {
	if len(counts) == 0 {
		return nil
	}
	stmt, err := q.PrepareContext(ctx,
		"INSERT INTO llm_endpoint_access_log_ip_counts (tenant_id, client_ip, count) VALUES (?, ?, ?) ON CONFLICT(tenant_id, client_ip) DO UPDATE SET count = excluded.count")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for ip, count := range counts {
		if _, err := stmt.ExecContext(ctx, tenantID, ip, count); err != nil {
			return err
		}
	}
	return nil
}

// addLLMEndpointAccessLogTotalRequests adds the requests of one batch to the
// lifetime counter of one tenant.
//
// The counter is monotonic: pruning the entries never resets it.
func addLLMEndpointAccessLogTotalRequests(ctx context.Context, q llmEndpointAccessLogQueryer, tenantID string, total int64) error {
	if total == 0 {
		return nil
	}
	_, err := q.ExecContext(ctx,
		"INSERT INTO llm_endpoint_access_log_counters (tenant_id, total_requests, updated_at) VALUES (?, ?, ?) ON CONFLICT(tenant_id) DO UPDATE SET total_requests = total_requests + excluded.total_requests, updated_at = excluded.updated_at",
		tenantID,
		total,
		time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

// writeLLMEndpointAccessLogTotalRequests replaces the lifetime counter of one
// tenant.
func writeLLMEndpointAccessLogTotalRequests(ctx context.Context, q llmEndpointAccessLogQueryer, tenantID string, total int64) error {
	_, err := q.ExecContext(ctx,
		"INSERT INTO llm_endpoint_access_log_counters (tenant_id, total_requests, updated_at) VALUES (?, ?, ?) ON CONFLICT(tenant_id) DO UPDATE SET total_requests = excluded.total_requests, updated_at = excluded.updated_at",
		tenantID,
		total,
		time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

// mergeLLMEndpointAccessLogTotalRequests merges the lifetime counter of a
// legacy document into the stored one.
//
// The counter keeps the larger of the two values: both describe the same
// requests, so adding them would count every request twice.
func mergeLLMEndpointAccessLogTotalRequests(ctx context.Context, q llmEndpointAccessLogQueryer, tenantID string, total int64) error {
	if total == 0 {
		return nil
	}
	_, err := q.ExecContext(ctx,
		"INSERT INTO llm_endpoint_access_log_counters (tenant_id, total_requests, updated_at) VALUES (?, ?, ?) ON CONFLICT(tenant_id) DO UPDATE SET total_requests = MAX(total_requests, excluded.total_requests), updated_at = excluded.updated_at",
		tenantID,
		total,
		time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

// pruneLLMEndpointAccessLogEntries drops the entries that fell out of the
// keep window of one tenant.
//
// The newest entries win: the window is ordered by the creation time, and the
// insertion order breaks a tie.
func pruneLLMEndpointAccessLogEntries(ctx context.Context, q llmEndpointAccessLogQueryer, tenantID string) error {
	var cutoffCreatedAt string
	var cutoffSeq int64
	err := q.QueryRowContext(ctx,
		"SELECT created_at, seq FROM llm_endpoint_access_log_entries WHERE tenant_id = ? ORDER BY created_at DESC, seq DESC LIMIT 1 OFFSET ?",
		tenantID,
		store.LLMEndpointAccessLogsKeepEntries,
	).Scan(&cutoffCreatedAt, &cutoffSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx,
		"DELETE FROM llm_endpoint_access_log_entries WHERE tenant_id = ? AND (created_at < ? OR (created_at = ? AND seq <= ?))",
		tenantID,
		cutoffCreatedAt,
		cutoffCreatedAt,
		cutoffSeq,
	)
	return err
}

// foldLLMEndpointAccessLogIPCounts sums the requests of the addresses that do
// not fit into the window into the synthetic bucket.
//
// The fold rule lives in the store package, so the stored counters and the
// counters of a merged document always agree.
func foldLLMEndpointAccessLogIPCounts(ctx context.Context, q llmEndpointAccessLogQueryer, tenantID string) error {
	rows, err := q.QueryContext(ctx,
		"SELECT client_ip, count FROM llm_endpoint_access_log_ip_counts WHERE tenant_id = ?",
		tenantID,
	)
	if err != nil {
		return err
	}
	counts := map[string]int64{}
	for rows.Next() {
		var ip string
		var count int64
		if err := rows.Scan(&ip, &count); err != nil {
			_ = rows.Close()
			return err
		}
		counts[ip] = count
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	before := make(map[string]int64, len(counts))
	for ip, count := range counts {
		before[ip] = count
	}
	store.FoldLLMEndpointAccessLogIPCounts(counts)
	for ip, count := range counts {
		if previous, ok := before[ip]; ok && previous == count {
			continue
		}
		if _, err := q.ExecContext(ctx,
			"INSERT INTO llm_endpoint_access_log_ip_counts (tenant_id, client_ip, count) VALUES (?, ?, ?) ON CONFLICT(tenant_id, client_ip) DO UPDATE SET count = excluded.count",
			tenantID,
			ip,
			count,
		); err != nil {
			return err
		}
	}
	for ip := range before {
		if _, ok := counts[ip]; ok {
			continue
		}
		// The address was folded into the synthetic bucket.
		if _, err := q.ExecContext(ctx, "DELETE FROM llm_endpoint_access_log_ip_counts WHERE tenant_id = ? AND client_ip = ?", tenantID, ip); err != nil {
			return err
		}
	}
	return nil
}

// deleteLLMEndpointAccessLogRows removes every stored row of one tenant.
func deleteLLMEndpointAccessLogRows(ctx context.Context, q llmEndpointAccessLogQueryer, tenantID string) error {
	for _, table := range []string{
		"llm_endpoint_access_log_entries",
		"llm_endpoint_access_log_ip_counts",
		"llm_endpoint_access_log_counters",
	} {
		if _, err := q.ExecContext(ctx, "DELETE FROM "+table+" WHERE tenant_id = ?", tenantID); err != nil {
			return err
		}
	}
	return nil
}

// normalizeLLMEndpointAccessLogIDs drops empty ids and duplicates.
func normalizeLLMEndpointAccessLogIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// llmEndpointAccessLogTimeValue reads a timestamp the access log wrote.
func llmEndpointAccessLogTimeValue(text string) time.Time {
	text = strings.TrimSpace(text)
	if text == "" {
		return time.Time{}
	}
	value, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}
	}
	return value
}
