package skillmarket

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
)

// haSnapshotExcludedTables are high-frequency small objects that are no longer
// replicated as part of snapshots (HA-1): sessions, auth tokens and token
// revocations. Every login/logout/expiry sweep used to rewrite the whole
// snapshot payload for these rows. Peers still accept them when an older peer
// sends a full snapshot during a rolling upgrade, but new snapshots omit them
// and deletions for these tables are not propagated.
var haSnapshotExcludedTables = map[string]struct{}{
	"sm_sessions":            {},
	"sm_auth_tokens":         {},
	"sm_session_revocations": {},
}

const haRatingKeySeparator = "\x1f"

type haTableChangeSpec struct {
	table   string
	keyExpr string
}

// haTrackedTables lists every table represented in Snapshot together with the
// primary-key SQL expression used by the change-journal triggers. The primary
// keys are immutable in the SkillMarket write paths, so UPDATE triggers record
// only the new key.
var haTrackedTables = []haTableChangeSpec{
	{table: "sm_users", keyExpr: "NEW.id"},
	{table: "sm_credits_transactions", keyExpr: "NEW.id"},
	{table: "sm_credit_redeem_cards", keyExpr: "NEW.id"},
	{table: "sm_submissions", keyExpr: "NEW.id"},
	{table: "sm_purchase_records", keyExpr: "NEW.id"},
	{table: "sm_suite_purchases", keyExpr: "NEW.id"},
	{table: "sm_suite_audit_events", keyExpr: "NEW.id"},
	{table: "sm_ratings", keyExpr: "NEW.skill_id || char(31) || NEW.email"},
	{table: "sm_admin_config", keyExpr: "NEW.key"},
	{table: "sm_uploader_tiers", keyExpr: "NEW.user_id"},
	{table: "sm_auth_tokens", keyExpr: "NEW.token"},
	{table: "sm_sessions", keyExpr: "NEW.token"},
	{table: "sm_session_revocations", keyExpr: "NEW.token"},
	{table: "sm_api_keys", keyExpr: "NEW.id"},
	{table: "sm_pending_key_orders", keyExpr: "NEW.id"},
	{table: "sm_notification_sequences", keyExpr: "NEW.id"},
	{table: "sm_problem_reports", keyExpr: "NEW.id"},
	{table: "sm_problem_report_tombstones", keyExpr: "NEW.id"},
}

// ensureHAChangeJournal creates the change journal, the LoadSnapshot apply
// guard and the per-table triggers. Triggers on tables owned by other service
// migrations (API keys, notifications) are skipped until those tables exist;
// their migrate() calls ensureHAChangeJournal again.
func (s *Store) ensureHAChangeJournal() error {
	if s == nil || s.db == nil {
		return nil
	}
	stmts := []string{
		"CREATE TABLE IF NOT EXISTS sm_ha_changes (" +
			"seq INTEGER PRIMARY KEY AUTOINCREMENT, " +
			"table_name TEXT NOT NULL, " +
			"row_key TEXT NOT NULL, " +
			"deleted INTEGER NOT NULL DEFAULT 0)",
		"CREATE INDEX IF NOT EXISTS idx_sm_ha_changes_table_key ON sm_ha_changes(table_name, row_key)",
		"CREATE TABLE IF NOT EXISTS sm_ha_apply_guard (" +
			"id INTEGER PRIMARY KEY CHECK (id = 1), " +
			"applying INTEGER NOT NULL DEFAULT 0)",
		"INSERT OR IGNORE INTO sm_ha_apply_guard (id, applying) VALUES (1, 0)",
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("ensure ha change journal: %w", err)
		}
	}
	for _, spec := range haTrackedTables {
		// Excluded tables (sessions/auth tokens/revocations) are never
		// replicated: do not install triggers on them, so high-frequency login
		// writes do not pay for journal rows that would only be discarded.
		if _, excluded := haSnapshotExcludedTables[spec.table]; excluded {
			continue
		}
		// Tables created by APIKeyPoolService / NotificationService are absent
		// when Store.migrate runs; skip them until their own migrate installs
		// the triggers.
		var probe int
		if err := s.db.QueryRow("SELECT 1 FROM " + spec.table + " LIMIT 1").Scan(&probe); err != nil && err != sql.ErrNoRows {
			continue
		}
		insKey := spec.keyExpr
		updKey := strings.ReplaceAll(spec.keyExpr, "OLD.", "NEW.")
		delKey := strings.ReplaceAll(spec.keyExpr, "NEW.", "OLD.")
		triggers := []struct {
			name  string
			event string
			key   string
			new   string
		}{
			{"trg_ha_" + spec.table + "_insert", "AFTER INSERT", insKey, "0"},
			{"trg_ha_" + spec.table + "_update", "AFTER UPDATE", updKey, "0"},
			{"trg_ha_" + spec.table + "_delete", "AFTER DELETE", delKey, "1"},
		}
		for _, trg := range triggers {
			body := "INSERT INTO sm_ha_changes (table_name, row_key, deleted) SELECT '" +
				spec.table + "', " + trg.key + ", " + trg.new +
				" WHERE (SELECT applying FROM sm_ha_apply_guard WHERE id = 1) = 0;"
			stmt := "CREATE TRIGGER IF NOT EXISTS " + trg.name + " " + trg.event + " ON " + spec.table +
				" FOR EACH ROW BEGIN " + body + " END"
			if _, err := s.db.Exec(stmt); err != nil {
				return fmt.Errorf("create trigger %s: %w", trg.name, err)
			}
		}
	}
	return nil
}

// collectSnapshotDelta drains the pending change journal and loads only the
// rows whose primary keys changed. It returns the partial snapshot, the
// highest consumed journal sequence (<= 0 when the journal is empty) and
// whether any replicated table changed. Changes to excluded tables still
// advance upToSeq so the caller can discard them without emitting an op.
func (s *Store) collectSnapshotDelta(ctx context.Context) (*Snapshot, int64, bool, error) {
	if s == nil {
		return nil, 0, false, nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT seq, table_name, row_key FROM sm_ha_changes ORDER BY seq")
	if err != nil {
		return nil, 0, false, err
	}
	changes := map[string]map[string]struct{}{}
	var maxSeq int64
	for rows.Next() {
		var seq int64
		var table, key string
		if err := rows.Scan(&seq, &table, &key); err != nil {
			rows.Close()
			return nil, 0, false, err
		}
		if seq > maxSeq {
			maxSeq = seq
		}
		if _, excluded := haSnapshotExcludedTables[table]; excluded {
			continue
		}
		keys := changes[table]
		if keys == nil {
			keys = map[string]struct{}{}
			changes[table] = keys
		}
		keys[key] = struct{}{}
	}
	rowsErr := rows.Err()
	rows.Close()
	if rowsErr != nil {
		return nil, 0, false, rowsErr
	}
	if maxSeq == 0 {
		return nil, 0, false, nil
	}
	snap := &Snapshot{}
	tables := make([]string, 0, len(changes))
	for table := range changes {
		tables = append(tables, table)
	}
	sort.Strings(tables)
	for _, table := range tables {
		if err := s.fillSnapshotDeltaTable(ctx, snap, table, changes[table]); err != nil {
			return nil, 0, false, err
		}
	}
	hasDelta := len(changes) > 0
	if !hasDelta {
		snap = nil
	}
	return snap, maxSeq, hasDelta, nil
}

func (s *Store) collectSnapshotDeltaWithRetry(ctx context.Context) (*Snapshot, int64, bool, error) {
	var lastErr error
	for attempt := 0; attempt <= syncEmissionMaxDumpRetries; attempt++ {
		snap, seq, hasDelta, err := s.collectSnapshotDelta(ctx)
		if err == nil {
			if attempt > 0 {
				log.Printf("[hubcenter][skillmarket] sync delta collect recovered after %d retries", attempt)
			}
			return snap, seq, hasDelta, nil
		}
		lastErr = err
		if attempt < syncEmissionMaxDumpRetries {
			time.Sleep(syncEmissionRetryDelay)
		}
	}
	log.Printf("[hubcenter][skillmarket] sync delta collect failed after %d retries: %v", syncEmissionMaxDumpRetries, lastErr)
	return nil, 0, false, lastErr
}

func (s *Store) consumeSnapshotDelta(ctx context.Context, upToSeq int64) error {
	if s == nil || upToSeq <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM sm_ha_changes WHERE seq <= ?", upToSeq)
	return err
}

func filterSnapshotDeltaRows[T any](rows []T, keys map[string]struct{}, keyOf func(T) string, table string, deletes *[]SnapshotDelete) []T {
	var kept []T
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		key := keyOf(row)
		if _, ok := keys[key]; !ok {
			continue
		}
		seen[key] = struct{}{}
		kept = append(kept, row)
	}
	var missing []string
	for key := range keys {
		if _, ok := seen[key]; !ok {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	for _, key := range missing {
		*deletes = append(*deletes, SnapshotDelete{Table: table, Key: key})
	}
	return kept
}

func (s *Store) fillSnapshotDeltaTable(ctx context.Context, snap *Snapshot, table string, keys map[string]struct{}) error {
	switch table {
	case "sm_users":
		rows, err := s.dumpUsers(ctx)
		if err != nil {
			return err
		}
		snap.Users = filterSnapshotDeltaRows(rows, keys, func(r SnapshotUser) string { return r.ID }, table, &snap.Deletes)
	case "sm_credits_transactions":
		rows, err := s.dumpTransactions(ctx)
		if err != nil {
			return err
		}
		snap.Transactions = filterSnapshotDeltaRows(rows, keys, func(r CreditsTransaction) string { return r.ID }, table, &snap.Deletes)
	case "sm_credit_redeem_cards":
		rows, err := s.dumpRedeemCards(ctx)
		if err != nil {
			return err
		}
		snap.RedeemCards = filterSnapshotDeltaRows(rows, keys, func(r SnapshotRedeemCard) string { return r.ID }, table, &snap.Deletes)
	case "sm_submissions":
		rows, err := s.dumpSubmissions(ctx)
		if err != nil {
			return err
		}
		snap.Submissions = filterSnapshotDeltaRows(rows, keys, func(r SkillSubmission) string { return r.ID }, table, &snap.Deletes)
	case "sm_purchase_records":
		rows, err := s.dumpPurchases(ctx)
		if err != nil {
			return err
		}
		snap.Purchases = filterSnapshotDeltaRows(rows, keys, func(r PurchaseRecord) string { return r.ID }, table, &snap.Deletes)
	case "sm_suite_purchases":
		rows, err := s.dumpSuitePurchases(ctx)
		if err != nil {
			return err
		}
		snap.SuitePurchases = filterSnapshotDeltaRows(rows, keys, func(r SuitePurchaseRecord) string { return r.ID }, table, &snap.Deletes)
	case "sm_suite_audit_events":
		rows, err := s.dumpSuiteAuditEvents(ctx)
		if err != nil {
			return err
		}
		snap.SuiteAuditEvents = filterSnapshotDeltaRows(rows, keys, func(r SuiteAuditEvent) string { return r.ID }, table, &snap.Deletes)
	case "sm_ratings":
		rows, err := s.dumpRatings(ctx)
		if err != nil {
			return err
		}
		snap.Ratings = filterSnapshotDeltaRows(rows, keys, func(r Rating) string {
			return r.SkillID + haRatingKeySeparator + r.Email
		}, table, &snap.Deletes)
	case "sm_admin_config":
		rows, err := s.dumpConfigs(ctx)
		if err != nil {
			return err
		}
		snap.Configs = filterSnapshotDeltaRows(rows, keys, func(r AdminConfig) string { return r.Key }, table, &snap.Deletes)
	case "sm_uploader_tiers":
		rows, err := s.dumpTiers(ctx)
		if err != nil {
			return err
		}
		snap.Tiers = filterSnapshotDeltaRows(rows, keys, func(r UploaderTier) string { return r.UserID }, table, &snap.Deletes)
	case "sm_api_keys":
		rows, err := s.dumpAPIKeys(ctx)
		if err != nil {
			return err
		}
		snap.APIKeys = filterSnapshotDeltaRows(rows, keys, func(r APIKey) string { return r.ID }, table, &snap.Deletes)
	case "sm_pending_key_orders":
		rows, err := s.dumpPendingKeyOrders(ctx)
		if err != nil {
			return err
		}
		snap.PendingKeyOrders = filterSnapshotDeltaRows(rows, keys, func(r PendingKeyOrder) string { return r.ID }, table, &snap.Deletes)
	case "sm_notification_sequences":
		rows, err := s.dumpNotificationSequences(ctx)
		if err != nil {
			return err
		}
		snap.NotificationSequences = filterSnapshotDeltaRows(rows, keys, func(r NotificationSequence) string { return r.ID }, table, &snap.Deletes)
	case "sm_problem_reports":
		rows, err := s.dumpProblemReportsForSnapshot(ctx)
		if err != nil {
			return err
		}
		snap.ProblemReports = filterSnapshotDeltaRows(rows, keys, func(r ProblemReport) string { return r.ID }, table, &snap.Deletes)
	case "sm_problem_report_tombstones":
		rows, err := s.dumpProblemReportTombstones(ctx)
		if err != nil {
			return err
		}
		snap.ProblemReportDeletes = filterSnapshotDeltaRows(rows, keys, func(r ProblemReportTombstone) string { return r.ID }, table, &snap.Deletes)
	default:
		return nil
	}
	return nil
}

var haSnapshotDeleteSQL = map[string]string{
	"sm_users":                     "DELETE FROM sm_users WHERE id = ?",
	"sm_credits_transactions":      "DELETE FROM sm_credits_transactions WHERE id = ?",
	"sm_credit_redeem_cards":       "DELETE FROM sm_credit_redeem_cards WHERE id = ?",
	"sm_submissions":               "DELETE FROM sm_submissions WHERE id = ?",
	"sm_purchase_records":          "DELETE FROM sm_purchase_records WHERE id = ?",
	"sm_suite_purchases":           "DELETE FROM sm_suite_purchases WHERE id = ?",
	"sm_suite_audit_events":        "DELETE FROM sm_suite_audit_events WHERE id = ?",
	"sm_admin_config":              "DELETE FROM sm_admin_config WHERE key = ?",
	"sm_uploader_tiers":            "DELETE FROM sm_uploader_tiers WHERE user_id = ?",
	"sm_api_keys":                  "DELETE FROM sm_api_keys WHERE id = ?",
	"sm_pending_key_orders":        "DELETE FROM sm_pending_key_orders WHERE id = ?",
	"sm_notification_sequences":    "DELETE FROM sm_notification_sequences WHERE id = ?",
	"sm_problem_reports":           "DELETE FROM sm_problem_reports WHERE id = ?",
	"sm_problem_report_tombstones": "DELETE FROM sm_problem_report_tombstones WHERE id = ?",
}

func applySnapshotDelete(ctx context.Context, tx *sql.Tx, del SnapshotDelete) error {
	table := strings.TrimSpace(del.Table)
	if table == "sm_ratings" {
		parts := strings.SplitN(del.Key, haRatingKeySeparator, 2)
		if len(parts) != 2 {
			return nil
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM sm_ratings WHERE skill_id = ? AND email = ?", parts[0], parts[1])
		return err
	}
	stmt, ok := haSnapshotDeleteSQL[table]
	if !ok {
		return nil
	}
	_, err := tx.ExecContext(ctx, stmt, del.Key)
	return err
}
