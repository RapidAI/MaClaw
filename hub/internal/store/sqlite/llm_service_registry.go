package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// llmServiceRegistryRepo stores the service registry of every tenant in
// relational rows.
//
// The registry document keeps the configuration only (service groups, cards,
// bindings). The grants, the billing reservations and the settlement ledger
// live in their own tables, so a tenant's registry no longer forces one
// multi-megabyte JSON blob through every load and every write.
type llmServiceRegistryRepo struct {
	db     *sql.DB
	readDB *sql.DB
}

// llmServiceRegistryQuerier is the part of a database connection the registry
// repository reads through.
type llmServiceRegistryQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// llmServiceRegistryDB is a connection or a transaction the registry
// repository writes through.
type llmServiceRegistryDB interface {
	llmServiceRegistryQuerier
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
}

// NewLLMServiceRegistryRepository returns the repository that stores the
// service registry as rows.
func NewLLMServiceRegistryRepository(db, readDB *sql.DB) store.LLMServiceRegistryRepository {
	if readDB == nil {
		// A caller that only holds one handle must not fail closed on a whole
		// tenant: the write handle reads the same rows.
		readDB = db
	}
	return &llmServiceRegistryRepo{db: db, readDB: readDB}
}

// LoadLLMServiceRegistry returns the registry document of one tenant together
// with the grants, the reservations and the settlement ledger that live
// beside it.
//
// A document that still carries the rows (the legacy shape) is imported into
// the tables and rewritten without them, so the migration happens once and
// the document stays small.
func (r *llmServiceRegistryRepo) LoadLLMServiceRegistry(ctx context.Context, tenantID, settingsKey string) (*store.LLMServiceRegistryState, error) {
	return r.loadRegistryState(ctx, tenantID, settingsKey, true)
}

// HasQueuedMeteredGrants is the maintenance-loop watermark (P3-1/CPU-1): one
// query answers whether PromoteQueuedMeteredGrants could rewrite anything in
// this tenant, so the 5-minute loop does not load and unmarshal every active
// tenant's registry when nothing can qualify. Any condition that cannot be
// evaluated in SQL is treated as a candidate (over-inclusive), never skipped.
func (r *llmServiceRegistryRepo) HasQueuedMeteredGrants(ctx context.Context, tenantID, settingsKey string, now time.Time) (bool, error) {
	if r == nil || r.readDB == nil {
		return false, errors.New("service registry repository is not available")
	}
	tenantID = store.NormalizeTenantID(tenantID)
	if err := r.ensureImported(ctx, tenantID, settingsKey); err != nil {
		return false, err
	}
	nowText := now.UTC().Format(time.RFC3339Nano)
	var exists int
	err := r.readDB.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM llm_service_grants g
			WHERE g.tenant_id = ?
			  AND g.frozen = 0
			  AND g.credits_total > 0
			  AND (g.credits_total - g.credits_used) > 0
			  AND trim(g.service_group_id) <> ''
			  AND (trim(g.user_id) <> '' OR trim(g.email) <> '')
			  AND (julianday(g.starts_at) IS NULL OR julianday(g.starts_at) > julianday(?))
			  AND EXISTS (
				SELECT 1
				FROM llm_service_grants a
				WHERE a.tenant_id = g.tenant_id
				  AND a.seq <> g.seq
				  AND a.frozen = 0
				  AND lower(trim(a.service_group_id)) = lower(trim(g.service_group_id))
				  AND lower(trim(a.source)) <> 'token_bank'
				  AND (julianday(a.starts_at) IS NULL OR julianday(a.starts_at) <= julianday(?))
				  AND (a.permanent <> 0 OR julianday(a.expires_at) IS NULL OR julianday(a.expires_at) > julianday(?))
				  AND (
					(trim(g.user_id) <> '' AND lower(trim(a.user_id)) = lower(trim(g.user_id)))
					OR (trim(g.email) <> '' AND lower(trim(a.email)) = lower(trim(g.email)))
				  )
			  )
		)
	`, tenantID, nowText, nowText, nowText).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists != 0, nil
}

// HasSentBillingReservations is the official-reconciliation watermark
// (P3-1/CPU-1): one indexed EXISTS answers whether any sent reservation is
// still awaiting settlement, so the per-minute loop does not load and unmarshal
// every active tenant's registry when nothing is pending. The predicate matches
// the partial index idx_llm_service_billing_reservations_sent and the
// SentBillingReservations filter (sent_at non-empty, status empty); a malformed
// row that loads as unsent is only a false positive.
func (r *llmServiceRegistryRepo) HasSentBillingReservations(ctx context.Context, tenantID, settingsKey string) (bool, error) {
	if r == nil || r.readDB == nil {
		return false, errors.New("service registry repository is not available")
	}
	tenantID = store.NormalizeTenantID(tenantID)
	if err := r.ensureImported(ctx, tenantID, settingsKey); err != nil {
		return false, err
	}
	var exists int
	err := r.readDB.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM llm_service_billing_reservations
			WHERE tenant_id = ?
			  AND sent_at <> ''
			  AND status = ''
		)
	`, tenantID).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists != 0, nil
}

// LoadLLMServiceRegistryConfig returns the registry of one tenant without
// the settlement ledger.
func (r *llmServiceRegistryRepo) LoadLLMServiceRegistryConfig(ctx context.Context, tenantID, settingsKey string) (*store.LLMServiceRegistryState, error) {
	return r.loadRegistryState(ctx, tenantID, settingsKey, false)
}

// loadRegistryState reads the registry of one tenant.
func (r *llmServiceRegistryRepo) loadRegistryState(ctx context.Context, tenantID, settingsKey string, withLedger bool) (*store.LLMServiceRegistryState, error) {
	if r == nil || r.readDB == nil {
		return nil, errors.New("service registry repository is not available")
	}
	tenantID = store.NormalizeTenantID(tenantID)
	if err := r.ensureImported(ctx, tenantID, settingsKey); err != nil {
		return nil, err
	}
	// The document, the grants and the reservations are read in one
	// snapshot. Three separate queries could otherwise pair a document from
	// before a concurrent write with grants from after it, and a registry
	// that shows the balances of one moment and the configuration of
	// another decides credits on a state that never existed.
	readTx, err := r.readDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = readTx.Rollback() }()
	document, err := r.readSetting(ctx, readTx, settingsKey)
	if err != nil {
		return nil, err
	}
	grants, err := r.loadGrants(ctx, readTx, tenantID)
	if err != nil {
		return nil, err
	}
	reservations, err := r.loadReservations(ctx, readTx, tenantID)
	if err != nil {
		return nil, err
	}
	state := &store.LLMServiceRegistryState{
		Document:     document,
		Grants:       grants,
		Reservations: reservations,
	}
	if !withLedger {
		return state, nil
	}
	ledger, err := r.loadLedger(ctx, readTx, tenantID)
	if err != nil {
		return nil, err
	}
	state.Ledger = ledger
	return state, nil
}

// LoadLLMBillingLedgerEntry returns one settlement entry of a tenant with
// its frozen price snapshot.
func (r *llmServiceRegistryRepo) LoadLLMBillingLedgerEntry(ctx context.Context, tenantID, requestID string) (store.BillingLedgerEntry, bool, error) {
	if r == nil || r.readDB == nil {
		return store.BillingLedgerEntry{}, false, errors.New("service registry repository is not available")
	}
	tenantID = store.NormalizeTenantID(tenantID)
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return store.BillingLedgerEntry{}, false, nil
	}
	row := r.readDB.QueryRowContext(ctx, "SELECT "+llmServiceLedgerReadColumns+" FROM llm_service_billing_ledger WHERE tenant_id = ? AND lower(request_id) = lower(?)", tenantID, requestID)
	entry, err := scanLedgerEntry(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.BillingLedgerEntry{}, false, nil
		}
		return store.BillingLedgerEntry{}, false, err
	}
	return entry, true, nil
}

// MutateLLMServiceRegistry reads the document, the grants and the
// reservations of one tenant, hands them to mutate, and stores the returned
// state in one transaction.
//
// The debit of a grant and the settlement entry that makes it idempotent are
// written together, so a crash can neither double-charge a user nor lose a
// charge.
func (r *llmServiceRegistryRepo) MutateLLMServiceRegistry(ctx context.Context, tenantID, settingsKey string, mutate func(state *store.LLMServiceRegistryState) (*store.LLMServiceRegistryUpdate, error)) error {
	if r == nil || r.db == nil {
		return errors.New("service registry repository is not available")
	}
	if mutate == nil {
		return errors.New("service registry mutation is not available")
	}
	tenantID = store.NormalizeTenantID(tenantID)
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
	document, err := r.ensureImportedTx(ctx, conn, tenantID, settingsKey)
	if err != nil {
		return err
	}
	prevGrants, prevGrantSeqs, err := r.loadGrantsWithSeqs(ctx, conn, tenantID)
	if err != nil {
		return err
	}
	prevReservations, prevReservationSeqs, err := r.loadReservationsWithSeqs(ctx, conn, tenantID)
	if err != nil {
		return err
	}
	update, err := mutate(&store.LLMServiceRegistryState{
		Document:     document,
		Grants:       cloneStoreGrants(prevGrants),
		Reservations: cloneStoreReservations(prevReservations),
	})
	if err != nil {
		return err
	}
	if update == nil {
		return errors.New("service registry mutation returned no state")
	}
	if document == "" || update.Document != document {
		if err := r.writeSetting(ctx, conn, settingsKey, update.Document); err != nil {
			return err
		}
	}
	if err := r.syncGrants(ctx, conn, tenantID, prevGrants, prevGrantSeqs, update.Grants); err != nil {
		return err
	}
	if err := r.syncReservations(ctx, conn, tenantID, prevReservations, prevReservationSeqs, update.Reservations); err != nil {
		return err
	}
	if err := r.appendLedger(ctx, conn, tenantID, update.Ledger); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

// documentMayCarryLegacyRows avoids unmarshaling the stripped registry config
// JSON on every read/mutation when none of the legacy row keys are present.
func documentMayCarryLegacyRows(document string) bool {
	return strings.Contains(document, `"grants"`) ||
		strings.Contains(document, `"billing_reservations"`) ||
		strings.Contains(document, `"billing_ledger"`)
}

// ensureImported moves a legacy registry document into the tables.
//
// The import runs in its own transaction: the rows and the rewritten document
// land together, so a failed import leaves the legacy document untouched and
// the next load retries it.
//
// The document decides whether an import is needed, not the import marker.
// A legacy document that lands after the marker was written (an older
// process still running against the same file, a restore from backup) must
// still be imported: the next save rewrites the document without its rows,
// so a document that is skipped here is destroyed.
func (r *llmServiceRegistryRepo) ensureImported(ctx context.Context, tenantID, settingsKey string) error {
	document, err := r.readSetting(ctx, r.readDB, settingsKey)
	if err != nil {
		return err
	}
	if !documentMayCarryLegacyRows(document) {
		return nil
	}
	rows, err := store.ParseLLMServiceRegistryDocumentRows(document)
	if err != nil {
		return fmt.Errorf("decode service registry document %s: %w", settingsKey, err)
	}
	if len(rows.Grants) == 0 && len(rows.Reservations) == 0 && len(rows.Ledger) == 0 {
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
	if _, err := r.ensureImportedTx(ctx, conn, tenantID, settingsKey); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

// ensureImportedTx imports the legacy document of one tenant when it still
// carries the rows. It runs inside the caller's transaction and returns the
// post-import settings document so callers do not query system_settings twice.
func (r *llmServiceRegistryRepo) ensureImportedTx(ctx context.Context, conn llmServiceRegistryDB, tenantID, settingsKey string) (string, error) {
	document, err := r.readSetting(ctx, conn, settingsKey)
	if err != nil {
		return "", err
	}
	if !documentMayCarryLegacyRows(document) {
		return document, nil
	}
	rows, err := store.ParseLLMServiceRegistryDocumentRows(document)
	if err != nil {
		return "", fmt.Errorf("decode service registry document %s: %w", settingsKey, err)
	}
	// The marker alone must not decide. A legacy document that lands after
	// the marker was written still carries its rows, and the next save
	// rewrites the document without them, so skipping the import here
	// destroys the balances, the holds and the settlement facts.
	if len(rows.Grants) == 0 && len(rows.Reservations) == 0 && len(rows.Ledger) == 0 {
		return document, nil
	}
	if err := r.insertGrants(ctx, conn, tenantID, rows.Grants); err != nil {
		return "", err
	}
	if err := r.insertReservations(ctx, conn, tenantID, rows.Reservations); err != nil {
		return "", err
	}
	if err := r.appendLedger(ctx, conn, tenantID, rows.Ledger); err != nil {
		return "", err
	}
	stripped, err := store.StripLLMServiceRegistryRows(document)
	if err != nil {
		return "", err
	}
	if err := r.writeSetting(ctx, conn, settingsKey, stripped); err != nil {
		return "", err
	}
	_, err = conn.ExecContext(ctx,
		"INSERT INTO llm_service_registry_imports (tenant_id, settings_key, imported_at, grants, reservations, ledger) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(tenant_id, settings_key) DO UPDATE SET imported_at = excluded.imported_at, grants = excluded.grants, reservations = excluded.reservations, ledger = excluded.ledger",
		tenantID,
		settingsKey,
		time.Now().UTC().Format(time.RFC3339),
		len(rows.Grants),
		len(rows.Reservations),
		len(rows.Ledger),
	)
	return stripped, err
}

// registryImported reports whether the tenant already moved its document into
// the tables.
func (r *llmServiceRegistryRepo) registryImported(ctx context.Context, q llmServiceRegistryQuerier, tenantID, settingsKey string) (bool, error) {
	var count int
	err := q.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM llm_service_registry_imports WHERE tenant_id = ? AND settings_key = ?",
		tenantID,
		settingsKey,
	).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// readSetting reads one settings row. A row that does not exist reads as an
// empty document.
func (r *llmServiceRegistryRepo) readSetting(ctx context.Context, q llmServiceRegistryQuerier, key string) (string, error) {
	var value string
	err := q.QueryRowContext(ctx, "SELECT value_json FROM system_settings WHERE key = ?", key).Scan(&value)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return value, nil
}

// writeSetting stores one settings row.
func (r *llmServiceRegistryRepo) writeSetting(ctx context.Context, conn llmServiceRegistryDB, key, value string) error {
	_, err := conn.ExecContext(ctx,
		"INSERT INTO system_settings (key, value_json, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at",
		key,
		value,
		time.Now().Format(time.RFC3339),
	)
	return err
}

const llmServiceGrantColumns = "tenant_id, grant_id, user_id, email, billing_timezone, service_group_id, source, card_id, starts_at, expires_at, created_at, permanent, rolling_five_hour, anchored_five_hour, credits_total, credits_used, frozen, limit_five_hour, limit_daily, limit_weekly, limit_monthly, usage_five_hour_start, usage_five_hour_used, usage_daily_start, usage_daily_used, usage_weekly_start, usage_weekly_used, usage_monthly_start, usage_monthly_used"

const llmServiceGrantReadColumns = "grant_id, user_id, email, billing_timezone, service_group_id, source, card_id, starts_at, expires_at, created_at, permanent, rolling_five_hour, anchored_five_hour, credits_total, credits_used, frozen, limit_five_hour, limit_daily, limit_weekly, limit_monthly, usage_five_hour_start, usage_five_hour_used, usage_daily_start, usage_daily_used, usage_weekly_start, usage_weekly_used, usage_monthly_start, usage_monthly_used"

const llmServiceReservationColumns = "tenant_id, request_id, user_id, email, service_group_ids, credits, provider_id, provider_multiplier, billing_group_multiplier, sent_at, expires_at, created_at, status"

const llmServiceReservationReadColumns = "request_id, user_id, email, service_group_ids, credits, provider_id, provider_multiplier, billing_group_multiplier, sent_at, expires_at, created_at, status"

const llmServiceLedgerColumns = "tenant_id, request_id, user_id, email, provider_id, service_group_ids, input_tokens, output_tokens, cached_input_tokens, cache_write_tokens, requested_credits, deducted_credits, normal_input_credits, cache_read_credits, cache_write_credits, output_credits, normal_input_cost_rmb, cache_read_cost_rmb, cache_write_cost_rmb, output_cost_rmb, pricing_source, requested_microcredits, deducted_microcredits, provider_multiplier, billing_group_multiplier, pricing_json, created_at"

const llmServiceLedgerReadColumns = "request_id, user_id, email, provider_id, service_group_ids, input_tokens, output_tokens, cached_input_tokens, cache_write_tokens, requested_credits, deducted_credits, normal_input_credits, cache_read_credits, cache_write_credits, output_credits, normal_input_cost_rmb, cache_read_cost_rmb, cache_write_cost_rmb, output_cost_rmb, pricing_source, requested_microcredits, deducted_microcredits, provider_multiplier, billing_group_multiplier, pricing_json, created_at"

// loadGrants reads the grants of one tenant, oldest first, with their usage
// events.
func (r *llmServiceRegistryRepo) loadGrants(ctx context.Context, q llmServiceRegistryQuerier, tenantID string) ([]store.Grant, error) {
	grants, _, err := r.loadGrantsWithSeqs(ctx, q, tenantID)
	return grants, err
}

func (r *llmServiceRegistryRepo) loadGrantsWithSeqs(ctx context.Context, q llmServiceRegistryQuerier, tenantID string) ([]store.Grant, []int64, error) {
	rows, err := q.QueryContext(ctx, "SELECT seq, "+llmServiceGrantReadColumns+" FROM llm_service_grants WHERE tenant_id = ? ORDER BY seq", tenantID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	grants := make([]store.Grant, 0, 64)
	seqs := make([]int64, 0, 64)
	for rows.Next() {
		var seq int64
		var grant store.Grant
		var startsAt, expiresAt, createdAt string
		var fiveStart, dailyStart, weeklyStart, monthlyStart string
		if err := rows.Scan(
			&seq,
			&grant.ID,
			&grant.UserID,
			&grant.Email,
			&grant.BillingTimezone,
			&grant.ServiceGroupID,
			&grant.Source,
			&grant.CardID,
			&startsAt,
			&expiresAt,
			&createdAt,
			&grant.Permanent,
			&grant.RollingFiveHour,
			&grant.AnchoredFiveHour,
			&grant.CreditsTotal,
			&grant.CreditsUsed,
			&grant.Frozen,
			&grant.PeriodLimits.FiveHour,
			&grant.PeriodLimits.Daily,
			&grant.PeriodLimits.Weekly,
			&grant.PeriodLimits.Monthly,
			&fiveStart,
			&grant.PeriodUsage.FiveHour.CreditsUsed,
			&dailyStart,
			&grant.PeriodUsage.Daily.CreditsUsed,
			&weeklyStart,
			&grant.PeriodUsage.Weekly.CreditsUsed,
			&monthlyStart,
			&grant.PeriodUsage.Monthly.CreditsUsed,
		); err != nil {
			return nil, nil, err
		}
		grant.StartsAt = llmRegistryTimeValue(startsAt)
		grant.ExpiresAt = llmRegistryTimeValue(expiresAt)
		grant.CreatedAt = llmRegistryTimeValue(createdAt)
		grant.PeriodUsage.FiveHour.WindowStart = llmRegistryTimeValue(fiveStart)
		grant.PeriodUsage.Daily.WindowStart = llmRegistryTimeValue(dailyStart)
		grant.PeriodUsage.Weekly.WindowStart = llmRegistryTimeValue(weeklyStart)
		grant.PeriodUsage.Monthly.WindowStart = llmRegistryTimeValue(monthlyStart)
		grants = append(grants, grant)
		seqs = append(seqs, seq)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(grants) == 0 {
		return nil, nil, nil
	}
	events, err := r.loadGrantUsageEvents(ctx, q, tenantID)
	if err != nil {
		return nil, nil, err
	}
	for i := range grants {
		if list := events[seqs[i]]; len(list) > 0 {
			grants[i].UsageEvents = list
		}
	}
	return grants, seqs, nil
}

// loadGrantUsageEvents reads the usage events of every grant of one tenant.
func (r *llmServiceRegistryRepo) loadGrantUsageEvents(ctx context.Context, q llmServiceRegistryQuerier, tenantID string) (map[int64][]store.CreditUsageEvent, error) {
	rows, err := q.QueryContext(ctx, "SELECT grant_seq, occurred_at, credits_used FROM llm_service_grant_usage_events WHERE tenant_id = ? ORDER BY grant_seq, seq", tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := map[int64][]store.CreditUsageEvent{}
	for rows.Next() {
		var seq int64
		var occurredAt string
		var credits float64
		if err := rows.Scan(&seq, &occurredAt, &credits); err != nil {
			return nil, err
		}
		events[seq] = append(events[seq], store.CreditUsageEvent{
			OccurredAt:  llmRegistryTimeValue(occurredAt),
			CreditsUsed: credits,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

const llmServiceGrantUpdateSQL = "UPDATE llm_service_grants SET grant_id = ?, user_id = ?, email = ?, billing_timezone = ?, service_group_id = ?, source = ?, card_id = ?, starts_at = ?, expires_at = ?, created_at = ?, permanent = ?, rolling_five_hour = ?, anchored_five_hour = ?, credits_total = ?, credits_used = ?, frozen = ?, limit_five_hour = ?, limit_daily = ?, limit_weekly = ?, limit_monthly = ?, usage_five_hour_start = ?, usage_five_hour_used = ?, usage_daily_start = ?, usage_daily_used = ?, usage_weekly_start = ?, usage_weekly_used = ?, usage_monthly_start = ?, usage_monthly_used = ? WHERE tenant_id = ? AND seq = ?"

const llmServiceReservationUpdateSQL = "UPDATE llm_service_billing_reservations SET request_id = ?, user_id = ?, email = ?, service_group_ids = ?, credits = ?, provider_id = ?, provider_multiplier = ?, billing_group_multiplier = ?, sent_at = ?, expires_at = ?, created_at = ?, status = ? WHERE tenant_id = ? AND seq = ?"

func cloneStoreGrants(src []store.Grant) []store.Grant {
	if len(src) == 0 {
		return nil
	}
	out := make([]store.Grant, len(src))
	for i := range src {
		out[i] = src[i]
		if len(src[i].UsageEvents) > 0 {
			out[i].UsageEvents = append([]store.CreditUsageEvent(nil), src[i].UsageEvents...)
		}
	}
	return out
}

func cloneStoreReservations(src []store.BillingReservation) []store.BillingReservation {
	if len(src) == 0 {
		return nil
	}
	out := make([]store.BillingReservation, len(src))
	for i := range src {
		out[i] = src[i]
		if len(src[i].ServiceGroupIDs) > 0 {
			out[i].ServiceGroupIDs = append([]string(nil), src[i].ServiceGroupIDs...)
		}
	}
	return out
}

func grantsEqualExceptEvents(a, b store.Grant) bool {
	return a.ID == b.ID &&
		a.UserID == b.UserID &&
		a.Email == b.Email &&
		a.BillingTimezone == b.BillingTimezone &&
		a.ServiceGroupID == b.ServiceGroupID &&
		a.Source == b.Source &&
		a.CardID == b.CardID &&
		llmRegistryTimeText(a.StartsAt) == llmRegistryTimeText(b.StartsAt) &&
		llmRegistryTimeText(a.ExpiresAt) == llmRegistryTimeText(b.ExpiresAt) &&
		llmRegistryTimeText(a.CreatedAt) == llmRegistryTimeText(b.CreatedAt) &&
		a.Permanent == b.Permanent &&
		a.RollingFiveHour == b.RollingFiveHour &&
		a.AnchoredFiveHour == b.AnchoredFiveHour &&
		a.CreditsTotal == b.CreditsTotal &&
		a.CreditsUsed == b.CreditsUsed &&
		a.Frozen == b.Frozen &&
		a.PeriodLimits == b.PeriodLimits &&
		llmRegistryTimeText(a.PeriodUsage.FiveHour.WindowStart) == llmRegistryTimeText(b.PeriodUsage.FiveHour.WindowStart) &&
		a.PeriodUsage.FiveHour.CreditsUsed == b.PeriodUsage.FiveHour.CreditsUsed &&
		llmRegistryTimeText(a.PeriodUsage.Daily.WindowStart) == llmRegistryTimeText(b.PeriodUsage.Daily.WindowStart) &&
		a.PeriodUsage.Daily.CreditsUsed == b.PeriodUsage.Daily.CreditsUsed &&
		llmRegistryTimeText(a.PeriodUsage.Weekly.WindowStart) == llmRegistryTimeText(b.PeriodUsage.Weekly.WindowStart) &&
		a.PeriodUsage.Weekly.CreditsUsed == b.PeriodUsage.Weekly.CreditsUsed &&
		llmRegistryTimeText(a.PeriodUsage.Monthly.WindowStart) == llmRegistryTimeText(b.PeriodUsage.Monthly.WindowStart) &&
		a.PeriodUsage.Monthly.CreditsUsed == b.PeriodUsage.Monthly.CreditsUsed
}

func usageEventsEqual(a, b []store.CreditUsageEvent) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].CreditsUsed != b[i].CreditsUsed || llmRegistryTimeText(a[i].OccurredAt) != llmRegistryTimeText(b[i].OccurredAt) {
			return false
		}
	}
	return true
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func reservationsEqual(a, b store.BillingReservation) bool {
	return a.RequestID == b.RequestID &&
		a.UserID == b.UserID &&
		a.Email == b.Email &&
		stringSlicesEqual(a.ServiceGroupIDs, b.ServiceGroupIDs) &&
		a.Credits == b.Credits &&
		a.ProviderID == b.ProviderID &&
		a.ProviderMultiplier == b.ProviderMultiplier &&
		a.BillingGroupMultiplier == b.BillingGroupMultiplier &&
		llmRegistryTimeText(a.SentAt) == llmRegistryTimeText(b.SentAt) &&
		llmRegistryTimeText(a.ExpiresAt) == llmRegistryTimeText(b.ExpiresAt) &&
		llmRegistryTimeText(a.CreatedAt) == llmRegistryTimeText(b.CreatedAt) &&
		a.Status == b.Status
}

// syncGrants applies only the changed/added/removed grants of a tenant when
// grant identities are unique and retained grants keep their relative order
// (true for all normal billing mutations), avoiding O(N_grants + N_events)
// full-tenant DELETE + re-INSERT on every LLM request.
func (r *llmServiceRegistryRepo) syncGrants(ctx context.Context, conn llmServiceRegistryDB, tenantID string, prev []store.Grant, prevSeqs []int64, next []store.Grant) error {
	if len(prev) == 0 {
		return r.insertGrants(ctx, conn, tenantID, next)
	}
	if len(next) == 0 {
		return r.replaceGrants(ctx, conn, tenantID, nil)
	}
	if len(prev) != len(prevSeqs) {
		return r.replaceGrants(ctx, conn, tenantID, next)
	}

	prevByID := make(map[string]int, len(prev))
	for i, g := range prev {
		if g.ID == "" {
			return r.replaceGrants(ctx, conn, tenantID, next)
		}
		if _, dup := prevByID[g.ID]; dup {
			return r.replaceGrants(ctx, conn, tenantID, next)
		}
		prevByID[g.ID] = i
	}

	nextSeen := make(map[string]struct{}, len(next))
	keptPrev := make([]bool, len(prev))
	type grantPair struct {
		prevIdx int
		nextIdx int
	}
	var pairs []grantPair
	var appended []store.Grant
	lastPrevIdx := -1
	sawNew := false

	for ni, g := range next {
		if g.ID == "" {
			return r.replaceGrants(ctx, conn, tenantID, next)
		}
		if _, dup := nextSeen[g.ID]; dup {
			return r.replaceGrants(ctx, conn, tenantID, next)
		}
		nextSeen[g.ID] = struct{}{}
		if pi, ok := prevByID[g.ID]; ok {
			if sawNew || pi <= lastPrevIdx {
				// Reordered or inserted before an existing grant: rewrite cleanly.
				return r.replaceGrants(ctx, conn, tenantID, next)
			}
			lastPrevIdx = pi
			keptPrev[pi] = true
			pairs = append(pairs, grantPair{prevIdx: pi, nextIdx: ni})
		} else {
			sawNew = true
			appended = append(appended, g)
		}
	}

	for pi, kept := range keptPrev {
		if kept {
			continue
		}
		seq := prevSeqs[pi]
		if _, err := conn.ExecContext(ctx, "DELETE FROM llm_service_grant_usage_events WHERE tenant_id = ? AND grant_seq = ?", tenantID, seq); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "DELETE FROM llm_service_grants WHERE tenant_id = ? AND seq = ?", tenantID, seq); err != nil {
			return err
		}
	}

	var updateStmt *sql.Stmt
	defer func() {
		if updateStmt != nil {
			_ = updateStmt.Close()
		}
	}()
	var eventInsertStmt *sql.Stmt
	defer func() {
		if eventInsertStmt != nil {
			_ = eventInsertStmt.Close()
		}
	}()

	for _, pair := range pairs {
		oldG := prev[pair.prevIdx]
		newG := next[pair.nextIdx]
		seq := prevSeqs[pair.prevIdx]

		if !grantsEqualExceptEvents(oldG, newG) {
			if updateStmt == nil {
				var err error
				updateStmt, err = conn.PrepareContext(ctx, llmServiceGrantUpdateSQL)
				if err != nil {
					return err
				}
			}
			if _, err := updateStmt.ExecContext(ctx,
				newG.ID,
				newG.UserID,
				newG.Email,
				newG.BillingTimezone,
				newG.ServiceGroupID,
				newG.Source,
				newG.CardID,
				llmRegistryTimeText(newG.StartsAt),
				llmRegistryTimeText(newG.ExpiresAt),
				llmRegistryTimeText(newG.CreatedAt),
				newG.Permanent,
				newG.RollingFiveHour,
				newG.AnchoredFiveHour,
				newG.CreditsTotal,
				newG.CreditsUsed,
				newG.Frozen,
				newG.PeriodLimits.FiveHour,
				newG.PeriodLimits.Daily,
				newG.PeriodLimits.Weekly,
				newG.PeriodLimits.Monthly,
				llmRegistryTimeText(newG.PeriodUsage.FiveHour.WindowStart),
				newG.PeriodUsage.FiveHour.CreditsUsed,
				llmRegistryTimeText(newG.PeriodUsage.Daily.WindowStart),
				newG.PeriodUsage.Daily.CreditsUsed,
				llmRegistryTimeText(newG.PeriodUsage.Weekly.WindowStart),
				newG.PeriodUsage.Weekly.CreditsUsed,
				llmRegistryTimeText(newG.PeriodUsage.Monthly.WindowStart),
				newG.PeriodUsage.Monthly.CreditsUsed,
				tenantID,
				seq,
			); err != nil {
				return err
			}
		}

		if !usageEventsEqual(oldG.UsageEvents, newG.UsageEvents) {
			startIdx := 0
			if len(newG.UsageEvents) > len(oldG.UsageEvents) && usageEventsEqual(oldG.UsageEvents, newG.UsageEvents[:len(oldG.UsageEvents)]) {
				// Pure append (the standard billing settlement case): insert only new tail events.
				startIdx = len(oldG.UsageEvents)
			} else {
				if _, err := conn.ExecContext(ctx, "DELETE FROM llm_service_grant_usage_events WHERE tenant_id = ? AND grant_seq = ?", tenantID, seq); err != nil {
					return err
				}
			}
			if startIdx < len(newG.UsageEvents) {
				if eventInsertStmt == nil {
					var err error
					eventInsertStmt, err = conn.PrepareContext(ctx, "INSERT INTO llm_service_grant_usage_events (tenant_id, grant_seq, seq, occurred_at, credits_used) VALUES (?, ?, ?, ?, ?)")
					if err != nil {
						return err
					}
				}
				for i := startIdx; i < len(newG.UsageEvents); i++ {
					ev := newG.UsageEvents[i]
					if _, err := eventInsertStmt.ExecContext(ctx, tenantID, seq, i, llmRegistryTimeText(ev.OccurredAt), ev.CreditsUsed); err != nil {
						return err
					}
				}
			}
		}
	}

	if len(appended) > 0 {
		return r.insertGrants(ctx, conn, tenantID, appended)
	}
	return nil
}

// syncReservations applies incremental INSERT/UPDATE/DELETE diffs to a tenant's
// billing reservations when RequestIDs are unique and retained order is kept.
func (r *llmServiceRegistryRepo) syncReservations(ctx context.Context, conn llmServiceRegistryDB, tenantID string, prev []store.BillingReservation, prevSeqs []int64, next []store.BillingReservation) error {
	if len(prev) == 0 {
		return r.insertReservations(ctx, conn, tenantID, next)
	}
	if len(next) == 0 {
		return r.replaceReservations(ctx, conn, tenantID, nil)
	}
	if len(prev) != len(prevSeqs) {
		return r.replaceReservations(ctx, conn, tenantID, next)
	}

	prevByID := make(map[string]int, len(prev))
	for i, res := range prev {
		if res.RequestID == "" {
			return r.replaceReservations(ctx, conn, tenantID, next)
		}
		if _, dup := prevByID[res.RequestID]; dup {
			return r.replaceReservations(ctx, conn, tenantID, next)
		}
		prevByID[res.RequestID] = i
	}

	nextSeen := make(map[string]struct{}, len(next))
	keptPrev := make([]bool, len(prev))
	type resPair struct {
		prevIdx int
		nextIdx int
	}
	var pairs []resPair
	var appended []store.BillingReservation
	lastPrevIdx := -1
	sawNew := false

	for ni, res := range next {
		if res.RequestID == "" {
			return r.replaceReservations(ctx, conn, tenantID, next)
		}
		if _, dup := nextSeen[res.RequestID]; dup {
			return r.replaceReservations(ctx, conn, tenantID, next)
		}
		nextSeen[res.RequestID] = struct{}{}
		if pi, ok := prevByID[res.RequestID]; ok {
			if sawNew || pi <= lastPrevIdx {
				return r.replaceReservations(ctx, conn, tenantID, next)
			}
			lastPrevIdx = pi
			keptPrev[pi] = true
			pairs = append(pairs, resPair{prevIdx: pi, nextIdx: ni})
		} else {
			sawNew = true
			appended = append(appended, res)
		}
	}

	for pi, kept := range keptPrev {
		if kept {
			continue
		}
		if _, err := conn.ExecContext(ctx, "DELETE FROM llm_service_billing_reservations WHERE tenant_id = ? AND seq = ?", tenantID, prevSeqs[pi]); err != nil {
			return err
		}
	}

	var updateStmt *sql.Stmt
	defer func() {
		if updateStmt != nil {
			_ = updateStmt.Close()
		}
	}()
	for _, pair := range pairs {
		oldR := prev[pair.prevIdx]
		newR := next[pair.nextIdx]
		if reservationsEqual(oldR, newR) {
			continue
		}
		if updateStmt == nil {
			var err error
			updateStmt, err = conn.PrepareContext(ctx, llmServiceReservationUpdateSQL)
			if err != nil {
				return err
			}
		}
		groups, err := json.Marshal(newR.ServiceGroupIDs)
		if err != nil {
			return err
		}
		if _, err := updateStmt.ExecContext(ctx,
			newR.RequestID,
			newR.UserID,
			newR.Email,
			string(groups),
			newR.Credits,
			newR.ProviderID,
			newR.ProviderMultiplier,
			newR.BillingGroupMultiplier,
			llmRegistryTimeText(newR.SentAt),
			llmRegistryTimeText(newR.ExpiresAt),
			llmRegistryTimeText(newR.CreatedAt),
			newR.Status,
			tenantID,
			prevSeqs[pair.prevIdx],
		); err != nil {
			return err
		}
	}

	if len(appended) > 0 {
		return r.insertReservations(ctx, conn, tenantID, appended)
	}
	return nil
}

// replaceGrants rewrites the grants of one tenant.
func (r *llmServiceRegistryRepo) replaceGrants(ctx context.Context, conn llmServiceRegistryDB, tenantID string, grants []store.Grant) error {
	if _, err := conn.ExecContext(ctx, "DELETE FROM llm_service_grant_usage_events WHERE tenant_id = ?", tenantID); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM llm_service_grants WHERE tenant_id = ?", tenantID); err != nil {
		return err
	}
	return r.insertGrants(ctx, conn, tenantID, grants)
}

// insertGrants writes the grants of one tenant.
func (r *llmServiceRegistryRepo) insertGrants(ctx context.Context, conn llmServiceRegistryDB, tenantID string, grants []store.Grant) error {
	if len(grants) == 0 {
		return nil
	}
	stmt, err := conn.PrepareContext(ctx, "INSERT INTO llm_service_grants ("+llmServiceGrantColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	eventStmt, err := conn.PrepareContext(ctx, "INSERT INTO llm_service_grant_usage_events (tenant_id, grant_seq, seq, occurred_at, credits_used) VALUES (?, ?, ?, ?, ?)")
	if err != nil {
		return err
	}
	defer eventStmt.Close()
	for _, grant := range grants {
		res, err := stmt.ExecContext(ctx,
			tenantID,
			grant.ID,
			grant.UserID,
			grant.Email,
			grant.BillingTimezone,
			grant.ServiceGroupID,
			grant.Source,
			grant.CardID,
			llmRegistryTimeText(grant.StartsAt),
			llmRegistryTimeText(grant.ExpiresAt),
			llmRegistryTimeText(grant.CreatedAt),
			grant.Permanent,
			grant.RollingFiveHour,
			grant.AnchoredFiveHour,
			grant.CreditsTotal,
			grant.CreditsUsed,
			grant.Frozen,
			grant.PeriodLimits.FiveHour,
			grant.PeriodLimits.Daily,
			grant.PeriodLimits.Weekly,
			grant.PeriodLimits.Monthly,
			llmRegistryTimeText(grant.PeriodUsage.FiveHour.WindowStart),
			grant.PeriodUsage.FiveHour.CreditsUsed,
			llmRegistryTimeText(grant.PeriodUsage.Daily.WindowStart),
			grant.PeriodUsage.Daily.CreditsUsed,
			llmRegistryTimeText(grant.PeriodUsage.Weekly.WindowStart),
			grant.PeriodUsage.Weekly.CreditsUsed,
			llmRegistryTimeText(grant.PeriodUsage.Monthly.WindowStart),
			grant.PeriodUsage.Monthly.CreditsUsed,
		)
		if err != nil {
			return err
		}
		grantSeq, err := res.LastInsertId()
		if err != nil {
			return err
		}
		for i, event := range grant.UsageEvents {
			if _, err := eventStmt.ExecContext(ctx, tenantID, grantSeq, i, llmRegistryTimeText(event.OccurredAt), event.CreditsUsed); err != nil {
				return err
			}
		}
	}
	return nil
}

// replaceReservations rewrites the billing reservations of one tenant.
func (r *llmServiceRegistryRepo) replaceReservations(ctx context.Context, conn llmServiceRegistryDB, tenantID string, reservations []store.BillingReservation) error {
	if _, err := conn.ExecContext(ctx, "DELETE FROM llm_service_billing_reservations WHERE tenant_id = ?", tenantID); err != nil {
		return err
	}
	return r.insertReservations(ctx, conn, tenantID, reservations)
}

// insertReservations writes the billing reservations of one tenant.
func (r *llmServiceRegistryRepo) insertReservations(ctx context.Context, conn llmServiceRegistryDB, tenantID string, reservations []store.BillingReservation) error {
	if len(reservations) == 0 {
		return nil
	}
	stmt, err := conn.PrepareContext(ctx, "INSERT INTO llm_service_billing_reservations ("+llmServiceReservationColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, reservation := range reservations {
		groups, err := json.Marshal(reservation.ServiceGroupIDs)
		if err != nil {
			return err
		}
		if _, err := stmt.ExecContext(ctx,
			tenantID,
			reservation.RequestID,
			reservation.UserID,
			reservation.Email,
			string(groups),
			reservation.Credits,
			reservation.ProviderID,
			reservation.ProviderMultiplier,
			reservation.BillingGroupMultiplier,
			llmRegistryTimeText(reservation.SentAt),
			llmRegistryTimeText(reservation.ExpiresAt),
			llmRegistryTimeText(reservation.CreatedAt),
			reservation.Status,
		); err != nil {
			return err
		}
	}
	return nil
}

// loadReservations reads the billing reservations of one tenant.
func (r *llmServiceRegistryRepo) loadReservations(ctx context.Context, q llmServiceRegistryQuerier, tenantID string) ([]store.BillingReservation, error) {
	reservations, _, err := r.loadReservationsWithSeqs(ctx, q, tenantID)
	return reservations, err
}

func (r *llmServiceRegistryRepo) loadReservationsWithSeqs(ctx context.Context, q llmServiceRegistryQuerier, tenantID string) ([]store.BillingReservation, []int64, error) {
	rows, err := q.QueryContext(ctx, "SELECT seq, "+llmServiceReservationReadColumns+" FROM llm_service_billing_reservations WHERE tenant_id = ? ORDER BY seq", tenantID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	reservations := make([]store.BillingReservation, 0, 32)
	seqs := make([]int64, 0, 32)
	for rows.Next() {
		var seq int64
		var reservation store.BillingReservation
		var groups string
		var sentAt, expiresAt, createdAt string
		if err := rows.Scan(
			&seq,
			&reservation.RequestID,
			&reservation.UserID,
			&reservation.Email,
			&groups,
			&reservation.Credits,
			&reservation.ProviderID,
			&reservation.ProviderMultiplier,
			&reservation.BillingGroupMultiplier,
			&sentAt,
			&expiresAt,
			&createdAt,
			&reservation.Status,
		); err != nil {
			return nil, nil, err
		}
		if err := json.Unmarshal([]byte(groups), &reservation.ServiceGroupIDs); err != nil {
			return nil, nil, err
		}
		reservation.SentAt = llmRegistryTimeValue(sentAt)
		reservation.ExpiresAt = llmRegistryTimeValue(expiresAt)
		reservation.CreatedAt = llmRegistryTimeValue(createdAt)
		reservations = append(reservations, reservation)
		seqs = append(seqs, seq)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return reservations, seqs, nil
}

// appendLedger adds the settlement entries the tenant does not have yet.
//
// The ledger is append-only: an entry that is already stored keeps its facts,
// so a replayed settlement never rewrites history.
func (r *llmServiceRegistryRepo) appendLedger(ctx context.Context, conn llmServiceRegistryDB, tenantID string, entries []store.BillingLedgerEntry) error {
	if len(entries) == 0 {
		return nil
	}
	// For small batches (the normal 1-entry settlement path), check existence
	// via indexed point queries instead of scanning all settled request_ids.
	var stored map[string]struct{}
	if len(entries) > 16 {
		var err error
		stored, err = r.storedLedgerRequestIDs(ctx, conn, tenantID)
		if err != nil {
			return err
		}
	} else {
		stored = make(map[string]struct{}, len(entries))
	}
	stmt, err := conn.PrepareContext(ctx, "INSERT OR IGNORE INTO llm_service_billing_ledger ("+llmServiceLedgerColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	inserted := false
	for _, entry := range entries {
		requestID := strings.TrimSpace(entry.RequestID)
		if requestID == "" {
			continue
		}
		key := strings.ToLower(requestID)
		if _, ok := stored[key]; ok {
			continue
		}
		if len(entries) <= 16 {
			var exists int
			qErr := conn.QueryRowContext(ctx, "SELECT 1 FROM llm_service_billing_ledger WHERE tenant_id = ? AND lower(request_id) = lower(?) LIMIT 1", tenantID, requestID).Scan(&exists)
			if qErr == nil {
				stored[key] = struct{}{}
				continue
			}
			if !errors.Is(qErr, sql.ErrNoRows) {
				return qErr
			}
		}
		stored[key] = struct{}{}
		inserted = true
		groups, err := json.Marshal(entry.ServiceGroupIDs)
		if err != nil {
			return err
		}
		pricing := ""
		if entry.Pricing != nil {
			data, err := json.Marshal(entry.Pricing)
			if err != nil {
				return err
			}
			pricing = string(data)
		}
		if _, err := stmt.ExecContext(ctx,
			tenantID,
			requestID,
			entry.UserID,
			entry.Email,
			entry.ProviderID,
			string(groups),
			entry.InputTokens,
			entry.OutputTokens,
			entry.CachedInputTokens,
			entry.CacheWriteTokens,
			entry.RequestedCredits,
			entry.DeductedCredits,
			entry.NormalInputCredits,
			entry.CacheReadCredits,
			entry.CacheWriteCredits,
			entry.OutputCredits,
			entry.NormalInputCostRMB,
			entry.CacheReadCostRMB,
			entry.CacheWriteCostRMB,
			entry.OutputCostRMB,
			entry.PricingSource,
			entry.RequestedMicrocredits,
			entry.DeductedMicrocredits,
			entry.ProviderMultiplier,
			entry.BillingGroupMultiplier,
			pricing,
			llmRegistryTimeText(entry.CreatedAt),
		); err != nil {
			return err
		}
	}
	if !inserted {
		return nil
	}
	// Only run the pruning DELETE when the tenant ledger actually exceeds the
	// retention window, avoiding a full subquery scan on every settlement.
	var total int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM llm_service_billing_ledger WHERE tenant_id = ?", tenantID).Scan(&total); err != nil {
		return err
	}
	if total <= store.LLMServiceRegistryLedgerKeep {
		return nil
	}
	_, err = conn.ExecContext(ctx,
		"DELETE FROM llm_service_billing_ledger WHERE tenant_id = ? AND seq NOT IN (SELECT seq FROM llm_service_billing_ledger WHERE tenant_id = ? ORDER BY seq DESC LIMIT ?)",
		tenantID,
		tenantID,
		store.LLMServiceRegistryLedgerKeep,
	)
	return err
}

// storedLedgerRequestIDs reads the request ids the tenant already settled.
func (r *llmServiceRegistryRepo) storedLedgerRequestIDs(ctx context.Context, q llmServiceRegistryQuerier, tenantID string) (map[string]struct{}, error) {
	rows, err := q.QueryContext(ctx, "SELECT request_id FROM llm_service_billing_ledger WHERE tenant_id = ?", tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := map[string]struct{}{}
	for rows.Next() {
		var requestID string
		if err := rows.Scan(&requestID); err != nil {
			return nil, err
		}
		stored[strings.ToLower(strings.TrimSpace(requestID))] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return stored, nil
}

// loadLedger reads the settlement ledger of one tenant, oldest first.
func (r *llmServiceRegistryRepo) loadLedger(ctx context.Context, q llmServiceRegistryQuerier, tenantID string) ([]store.BillingLedgerEntry, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+llmServiceLedgerReadColumns+" FROM llm_service_billing_ledger WHERE tenant_id = ? ORDER BY seq", tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := make([]store.BillingLedgerEntry, 0, 64)
	for rows.Next() {
		entry, err := scanLedgerEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

// ensureLLMServiceRegistryImported moves a legacy registry document into the
// tables inside the caller transaction.
//
// The tenant migration runs in its own transaction, so it cannot use the
// repository connection: it imports the documents it touches itself.
func ensureLLMServiceRegistryImported(ctx context.Context, tx *sql.Tx, tenantID, settingsKey string) error {
	tenantID = store.NormalizeTenantID(tenantID)
	repo := &llmServiceRegistryRepo{}
	imported, err := repo.registryImported(ctx, tx, tenantID, settingsKey)
	if err != nil {
		return err
	}
	if imported {
		return nil
	}
	_, err = repo.ensureImportedTx(ctx, tx, tenantID, settingsKey)
	return err
}

// loadLLMServiceGrants reads the grants of one tenant.
func loadLLMServiceGrants(ctx context.Context, q llmServiceRegistryQuerier, tenantID string) ([]store.Grant, error) {
	repo := &llmServiceRegistryRepo{}
	return repo.loadGrants(ctx, q, tenantID)
}

// writeLLMServiceGrants rewrites the grants of one tenant.
func writeLLMServiceGrants(ctx context.Context, tx *sql.Tx, tenantID string, grants []store.Grant) error {
	tenantID = store.NormalizeTenantID(tenantID)
	repo := &llmServiceRegistryRepo{}
	return repo.replaceGrants(ctx, tx, tenantID, grants)
}

// splitLLMServiceGrants splits the grants of one tenant into the grants of
// one user and the grants of everybody else.
func splitLLMServiceGrants(ctx context.Context, tx *sql.Tx, tenantID, email string) ([]store.Grant, []store.Grant, error) {
	tenantID = store.NormalizeTenantID(tenantID)
	grants, err := loadLLMServiceGrants(ctx, tx, tenantID)
	if err != nil {
		return nil, nil, err
	}
	email = strings.ToLower(strings.TrimSpace(email))
	var moved []store.Grant
	var kept []store.Grant
	for _, grant := range grants {
		if strings.EqualFold(strings.TrimSpace(grant.Email), email) {
			grant.Email = email
			moved = append(moved, grant)
			continue
		}
		kept = append(kept, grant)
	}
	return moved, kept, nil
}

// copyLLMServiceRegistryRows copies the rows of one tenant to another.
//
// A new tenant starts with the configuration of the tenant it was split
// from. Its balances, holds and settlement facts move with it.
func copyLLMServiceRegistryRows(ctx context.Context, tx *sql.Tx, fromTenant, toTenant string) error {
	fromTenant = store.NormalizeTenantID(fromTenant)
	toTenant = store.NormalizeTenantID(toTenant)
	repo := &llmServiceRegistryRepo{}
	grants, err := repo.loadGrants(ctx, tx, fromTenant)
	if err != nil {
		return err
	}
	reservations, err := repo.loadReservations(ctx, tx, fromTenant)
	if err != nil {
		return err
	}
	ledger, err := repo.loadLedger(ctx, tx, fromTenant)
	if err != nil {
		return err
	}
	if err := repo.replaceGrants(ctx, tx, toTenant, grants); err != nil {
		return err
	}
	if err := repo.replaceReservations(ctx, tx, toTenant, reservations); err != nil {
		return err
	}
	return repo.appendLedger(ctx, tx, toTenant, ledger)
}

// llmServiceRegistryRowScanner reads one settlement entry.
type llmServiceRegistryRowScanner interface {
	Scan(dest ...any) error
}

// scanLedgerEntry reads one settlement entry of the ledger.
func scanLedgerEntry(row llmServiceRegistryRowScanner) (store.BillingLedgerEntry, error) {
	var entry store.BillingLedgerEntry
	var groups, pricing string
	var createdAt string
	if err := row.Scan(
		&entry.RequestID,
		&entry.UserID,
		&entry.Email,
		&entry.ProviderID,
		&groups,
		&entry.InputTokens,
		&entry.OutputTokens,
		&entry.CachedInputTokens,
		&entry.CacheWriteTokens,
		&entry.RequestedCredits,
		&entry.DeductedCredits,
		&entry.NormalInputCredits,
		&entry.CacheReadCredits,
		&entry.CacheWriteCredits,
		&entry.OutputCredits,
		&entry.NormalInputCostRMB,
		&entry.CacheReadCostRMB,
		&entry.CacheWriteCostRMB,
		&entry.OutputCostRMB,
		&entry.PricingSource,
		&entry.RequestedMicrocredits,
		&entry.DeductedMicrocredits,
		&entry.ProviderMultiplier,
		&entry.BillingGroupMultiplier,
		&pricing,
		&createdAt,
	); err != nil {
		return store.BillingLedgerEntry{}, err
	}
	if err := json.Unmarshal([]byte(groups), &entry.ServiceGroupIDs); err != nil {
		return store.BillingLedgerEntry{}, err
	}
	if strings.TrimSpace(pricing) != "" {
		var snapshot llmpool.ResolvedTokenPricing
		if err := json.Unmarshal([]byte(pricing), &snapshot); err != nil {
			return store.BillingLedgerEntry{}, err
		}
		entry.Pricing = &snapshot
	}
	entry.CreatedAt = llmRegistryTimeValue(createdAt)
	return entry, nil
}

// llmRegistryTimeText renders a timestamp the way the registry document
// rendered it, so a row and a document hold the same instant and the same
// offset.
func llmRegistryTimeText(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.Format(time.RFC3339Nano)
}

// llmRegistryTimeValue reads a timestamp that the registry document wrote.
func llmRegistryTimeValue(text string) time.Time {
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
