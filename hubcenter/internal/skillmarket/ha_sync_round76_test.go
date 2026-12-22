package skillmarket

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestMigrateSnapshotUserReferencesAllTablesAndConflicts(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	now := fmtTime(time.Now().UTC())

	db := st.DB()
	stmts := []string{
		`INSERT INTO sm_credit_redeem_cards (id, code, credits, status, issued_at, redeemed_by_user_id) VALUES ('c1', 'CODE-1', 100, 'redeemed', '` + now + `', 'u-old')`,
		`INSERT INTO sm_problem_reports (id, reporter_user_id, reporter_contact, os_version, description, status, created_at, updated_at) VALUES ('pr1', 'u-old', 'u@example.com', 'win', 'desc', 'pending', '` + now + `', '` + now + `')`,
		`INSERT INTO sm_uploader_tiers (user_id, tier, updated_at) VALUES ('u-old', 1, '` + now + `')`,
		`INSERT INTO sm_uploader_tiers (user_id, tier, updated_at) VALUES ('u-new', 3, '` + now + `')`,
		// Conflicting active suite purchase on same suite_id.
		`INSERT INTO sm_suite_purchases (id, suite_id, buyer_email, buyer_id, amount_paid, status, created_at) VALUES ('sp-old-dup', 'suite-1', 'u@example.com', 'u-old', 50, 'active', '` + now + `')`,
		`INSERT INTO sm_suite_purchases (id, suite_id, buyer_email, buyer_id, amount_paid, status, created_at) VALUES ('sp-new-dup', 'suite-1', 'u@example.com', 'u-new', 50, 'active', '` + now + `')`,
		// Non-conflicting active suite purchase on another suite_id.
		`INSERT INTO sm_suite_purchases (id, suite_id, buyer_email, buyer_id, amount_paid, status, created_at) VALUES ('sp-old-uniq', 'suite-2', 'u@example.com', 'u-old', 30, 'active', '` + now + `')`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed failed (%s): %v", stmt, err)
		}
	}

	tx, err := st.BeginImmediate(ctx)
	if err != nil {
		t.Fatalf("BeginImmediate: %v", err)
	}
	if err := migrateSnapshotUserReferences(ctx, tx, "u-old", "u-new"); err != nil {
		_ = tx.Rollback()
		t.Fatalf("migrateSnapshotUserReferences: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	var redeemUser, reportUser string
	if err := db.QueryRowContext(ctx, `SELECT redeemed_by_user_id FROM sm_credit_redeem_cards WHERE id = 'c1'`).Scan(&redeemUser); err != nil {
		t.Fatalf("query redeem card: %v", err)
	}
	if redeemUser != "u-new" {
		t.Fatalf("redeem card user = %q, want u-new", redeemUser)
	}
	if err := db.QueryRowContext(ctx, `SELECT reporter_user_id FROM sm_problem_reports WHERE id = 'pr1'`).Scan(&reportUser); err != nil {
		t.Fatalf("query problem report: %v", err)
	}
	if reportUser != "u-new" {
		t.Fatalf("problem report user = %q, want u-new", reportUser)
	}

	var tier int
	if err := db.QueryRowContext(ctx, `SELECT tier FROM sm_uploader_tiers WHERE user_id = 'u-new'`).Scan(&tier); err != nil {
		t.Fatalf("query tier: %v", err)
	}
	if tier != 3 {
		t.Fatalf("tier for u-new = %d, want 3 (preserved)", tier)
	}
	var oldTierCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(1) FROM sm_uploader_tiers WHERE user_id = 'u-old'`).Scan(&oldTierCount); err != nil {
		t.Fatalf("query old tier count: %v", err)
	}
	if oldTierCount != 0 {
		t.Fatalf("expected 0 stale tier rows for u-old, got %d", oldTierCount)
	}

	var uniqSuiteBuyer string
	if err := db.QueryRowContext(ctx, `SELECT buyer_id FROM sm_suite_purchases WHERE id = 'sp-old-uniq'`).Scan(&uniqSuiteBuyer); err != nil {
		t.Fatalf("query uniq suite purchase: %v", err)
	}
	if uniqSuiteBuyer != "u-new" {
		t.Fatalf("sp-old-uniq buyer_id = %q, want u-new", uniqSuiteBuyer)
	}
	var oldSuiteCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(1) FROM sm_suite_purchases WHERE buyer_id = 'u-old'`).Scan(&oldSuiteCount); err != nil {
		t.Fatalf("query old suite count: %v", err)
	}
	if oldSuiteCount != 0 {
		t.Fatalf("expected 0 stale suite purchases for u-old, got %d", oldSuiteCount)
	}
}

func TestDumpOptionalTablesPropagateNonMissingTableErrors(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	// Missing optional tables should return nil, nil and CountSnapshotRecords should skip them.
	if rows, err := st.dumpAPIKeys(ctx); err != nil || rows != nil {
		t.Fatalf("dumpAPIKeys on missing table = (%v, %v), want (nil, nil)", rows, err)
	}
	if rows, err := st.dumpPendingKeyOrders(ctx); err != nil || rows != nil {
		t.Fatalf("dumpPendingKeyOrders on missing table = (%v, %v), want (nil, nil)", rows, err)
	}
	if rows, err := st.dumpNotificationSequences(ctx); err != nil || rows != nil {
		t.Fatalf("dumpNotificationSequences on missing table = (%v, %v), want (nil, nil)", rows, err)
	}
	if _, err := st.CountSnapshotRecords(ctx); err != nil {
		t.Fatalf("CountSnapshotRecords should skip missing optional tables, got: %v", err)
	}

	// Real DB error (closed DB) must propagate instead of returning nil, nil.
	closedDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	_ = closedDB.Close()
	closedStore := &Store{db: closedDB, readDB: closedDB}
	if _, err := closedStore.dumpAPIKeys(ctx); err == nil {
		t.Fatal("expected error from dumpAPIKeys on closed DB")
	}
	if _, err := closedStore.dumpPendingKeyOrders(ctx); err == nil {
		t.Fatal("expected error from dumpPendingKeyOrders on closed DB")
	}
	if _, err := closedStore.dumpNotificationSequences(ctx); err == nil {
		t.Fatal("expected error from dumpNotificationSequences on closed DB")
	}
}
