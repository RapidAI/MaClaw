package skillmarket

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestLoadSnapshotNoopReloadSkipsWrites proves that reloading an unchanged
// full snapshot performs zero row writes across every table LoadSnapshot
// touches. A trigger on each table bumps a counter so an UPDATE that changes
// nothing still counts as a write if the SQL did not guard it.
func TestLoadSnapshotNoopReloadSkipsWrites(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	if _, err := NewAPIKeyPoolService(st, []byte("test-secret")); err != nil {
		t.Fatalf("NewAPIKeyPoolService() error = %v", err)
	}
	if _, err := NewNotificationService(st, nil); err != nil {
		t.Fatalf("NewNotificationService() error = %v", err)
	}
	probedTables := []string{
		"sm_users", "sm_credits_transactions", "sm_credit_redeem_cards",
		"sm_submissions", "sm_purchase_records", "sm_suite_purchases",
		"sm_ratings", "sm_uploader_tiers", "sm_auth_tokens", "sm_sessions",
		"sm_session_revocations", "sm_api_keys", "sm_pending_key_orders",
		"sm_notification_sequences", "sm_problem_reports", "sm_problem_report_tombstones",
	}
	if _, err := st.DB().ExecContext(ctx, `CREATE TABLE snapshot_write_probe (n INTEGER NOT NULL)`); err != nil {
		t.Fatalf("setup probe table: %v", err)
	}
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO snapshot_write_probe (n) VALUES (0)`); err != nil {
		t.Fatalf("seed probe: %v", err)
	}
	for _, table := range probedTables {
		for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
			stmt := fmt.Sprintf("CREATE TRIGGER probe_%s_%s AFTER %s ON %s BEGIN UPDATE snapshot_write_probe SET n = n + 1; END", table, strings.ToLower(event), event, table)
			if _, err := st.DB().ExecContext(ctx, stmt); err != nil {
				t.Fatalf("setup trigger %s/%s: %v", table, event, err)
			}
		}
	}
	now := time.Date(2026, 12, 19, 1, 0, 0, 0, time.UTC)
	later := now.Add(time.Hour)
	snap := &Snapshot{
		Users:                 []SnapshotUser{{ID: "u1", Email: "u1@example.com", Status: "verified", VerifyMethod: "email", Credits: 10, SettledCredits: 10, CreatedAt: "2026-12-19T01:00:00Z", UpdatedAt: "2026-12-19T01:00:00Z"}},
		Transactions:          []CreditsTransaction{{ID: "tx1", UserID: "u1", Type: "grant", Amount: 10, Balance: 10, Description: "welcome", CreatedAt: now}},
		Configs:               []AdminConfig{{Key: "site_name", Value: "MaClaw"}},
		RedeemCards:           []SnapshotRedeemCard{{ID: "card-1", Code: "CRD-1", Credits: 100, Status: "active", IssuedBy: "admin", IssuedAt: "2026-12-19T01:00:00Z"}},
		Submissions:           []SkillSubmission{{ID: "sub-1", Email: "u1@example.com", UserID: "u1", SkillID: "s1", Fingerprint: "fp", Status: "success", ZipPath: "s1.zip", ErrorMsg: "", CreatedAt: now, UpdatedAt: now}},
		Purchases:             []PurchaseRecord{{ID: "pur-1", HubID: "hub-1", TenantID: "t1", BuyerEmail: "u1@example.com", BuyerID: "u1", SkillID: "s1", PurchasedVersion: 1, PurchaseType: "purchase", AmountPaid: 10, PlatformFee: 1, SellerEarning: 9, SellerID: "u2", KeyStatus: "key_delivered", APIKeyID: "key-1", Status: "active", CreatedAt: now}},
		SuitePurchases:        []SuitePurchaseRecord{{ID: "sp-1", SuiteID: "suite-1", MemberSkillIDs: []string{"s1"}, BuyerEmail: "u1@example.com", BuyerID: "u1", AmountPaid: 20, Version: "v1", Status: "active", CreatedAt: now}},
		SuiteAuditEvents:      []SuiteAuditEvent{{ID: "sae-1", SuiteID: "suite-1", MemberSkillIDs: []string{"s1"}, EventType: "purchased", ActorID: "u1", PurchaseID: "sp-1", CreatedAt: now}},
		Ratings:               []Rating{{SkillID: "s1", Email: "u1@example.com", Score: 2, CreatedAt: now, UpdatedAt: now}},
		Tiers:                 []UploaderTier{{UserID: "u1", Tier: 2, PublishedCount: 3, AvgRating: 4.5, TotalDownloads: 10, UpdatedAt: now}},
		AuthTokens:            []AuthToken{{Token: "tok-1", UserID: "u1", TokenType: "activation", ExpiresAt: later, CreatedAt: now}},
		Sessions:              []Session{{Token: "sess-1", UserID: "u1", Email: "u1@example.com", ExpiresAt: later, CreatedAt: now}},
		SessionRevocations:    []SessionRevocation{{Token: "rev-1", ExpiresAt: later, RevokedAt: now}},
		APIKeys:               []APIKey{{ID: "key-1", SkillID: "s1", EnvName: "default", EncryptedKey: "enc", Status: "assigned", BuyerEmail: "u1@example.com", AssignedAt: now, CreatedAt: now}},
		PendingKeyOrders:      []PendingKeyOrder{{ID: "pko-1", PurchaseRecordID: "pur-1", SkillID: "s1", BuyerEmail: "u1@example.com", EnvName: "default", Status: "pending_key", CreatedAt: now, UpdatedAt: now}},
		NotificationSequences: []NotificationSequence{{ID: "ns-1", NotificationType: "welcome", TargetEmail: "u1@example.com", TriggerContext: "signup", Subject: "hi", Body: "body", SentCount: 1, NextSendAt: later, IsActive: true, CreatedAt: now, UpdatedAt: now}},
		ProblemReports:        []ProblemReport{{ID: "pr-1", ReporterUserID: "u1", ReporterContact: "c@example.com", OSVersion: "Windows", GUIVersion: "1.0", Description: "desc", Status: "pending", AdminNote: "note", OriginURL: "https://hc.example.com", PublicDownloadToken: "dl-token", CreatedAt: now, UpdatedAt: now}},
		ProblemReportDeletes:  []ProblemReportTombstone{{ID: "del-1", DeletedAt: now.Format(timeFmt)}},
	}
	if err := st.LoadSnapshot(ctx, snap); err != nil {
		t.Fatalf("first LoadSnapshot error = %v", err)
	}
	var wrote int
	if err := st.DB().QueryRowContext(ctx, `SELECT n FROM snapshot_write_probe`).Scan(&wrote); err != nil {
		t.Fatalf("read probe: %v", err)
	}
	if wrote == 0 {
		t.Fatal("first LoadSnapshot did not exercise the write probe triggers")
	}
	if _, err := st.DB().ExecContext(ctx, `UPDATE snapshot_write_probe SET n = 0`); err != nil {
		t.Fatalf("reset probe: %v", err)
	}
	if err := st.LoadSnapshot(ctx, snap); err != nil {
		t.Fatalf("second LoadSnapshot error = %v", err)
	}
	if err := st.DB().QueryRowContext(ctx, `SELECT n FROM snapshot_write_probe`).Scan(&wrote); err != nil {
		t.Fatalf("read probe: %v", err)
	}
	if wrote != 0 {
		t.Fatalf("no-op snapshot reload performed %d row writes, want 0", wrote)
	}
}

// TestLoadSnapshotUserEmailAliasIndex keeps the historical same-email
// reconciliation semantics after the per-user SELECT was replaced with the
// preloaded snapshotUserIndex.
func TestLoadSnapshotUserEmailAliasIndex(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	now := time.Date(2026, 12, 19, 2, 0, 0, 0, time.UTC)
	older := now.Add(-time.Hour)
	stamp := func(tm time.Time) string { return tm.Format(timeFmt) }

	// First load: existing row owns the email.
	first := &Snapshot{
		Users: []SnapshotUser{{ID: "old-id", Email: "Alias@Example.com", Status: "verified", Credits: 5, CreatedAt: stamp(older), UpdatedAt: stamp(older)}},
	}
	if err := st.LoadSnapshot(ctx, first); err != nil {
		t.Fatalf("seed LoadSnapshot error = %v", err)
	}
	// Second load: a newer snapshot user with the same email (different case)
	// and a different id takes over the row and rewrites references.
	second := &Snapshot{
		Users: []SnapshotUser{
			{ID: "new-id", Email: "alias@example.com", Status: "verified", Credits: 9, CreatedAt: stamp(now), UpdatedAt: stamp(now)},
			{ID: "stale-id", Email: "ALIAS@example.com", Status: "verified", Credits: 1, CreatedAt: stamp(older), UpdatedAt: stamp(older)},
		},
		Transactions: []CreditsTransaction{{ID: "tx-1", UserID: "stale-id", Type: "grant", Amount: 1, Balance: 1, CreatedAt: now}},
	}
	if err := st.LoadSnapshot(ctx, second); err != nil {
		t.Fatalf("alias LoadSnapshot error = %v", err)
	}
	var count int
	if err := st.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM sm_users`).Scan(&count); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if count != 1 {
		t.Fatalf("sm_users rows = %d, want 1 after alias takeover", count)
	}
	var id, credits string
	if err := st.DB().QueryRowContext(ctx, `SELECT id, CAST(credits AS TEXT) FROM sm_users`).Scan(&id, &credits); err != nil {
		t.Fatalf("read user: %v", err)
	}
	if id != "new-id" || credits != "9" {
		t.Fatalf("user row = (%s, %s), want (new-id, 9)", id, credits)
	}
	// The stale row resolves to the canonical id for later references.
	var txUserID string
	if err := st.DB().QueryRowContext(ctx, `SELECT user_id FROM sm_credits_transactions WHERE id = 'tx-1'`).Scan(&txUserID); err != nil {
		t.Fatalf("read tx: %v", err)
	}
	if txUserID != "new-id" {
		t.Fatalf("tx user_id = %q, want canonical new-id", txUserID)
	}
}
