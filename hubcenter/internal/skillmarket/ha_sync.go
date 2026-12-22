package skillmarket

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

type SyncRecorder interface {
	AppendSkillMarketSnapshot(ctx context.Context, snapshot *Snapshot)
}

const (
	syncEmissionMaxDumpRetries = 3
	syncEmissionRetryDelay     = 100 * time.Millisecond
	// syncEmissionDebounce collapses a burst of writes into one snapshot dump:
	// the worker waits this window before dumping, and writes that land while a
	// dump or append is in flight schedule one more debounced round instead of
	// an immediate back-to-back dump (HA-1).
	syncEmissionDebounce = 300 * time.Millisecond
)

type SnapshotUser struct {
	ID                string `json:"id"`
	Email             string `json:"email"`
	Status            string `json:"status"`
	VerifyMethod      string `json:"verify_method"`
	Credits           int64  `json:"credits"`
	SettledCredits    int64  `json:"settled_credits"`
	PendingSettlement int64  `json:"pending_settlement"`
	Debt              int64  `json:"debt"`
	VoucherCount      int    `json:"voucher_count"`
	VoucherExpiresAt  string `json:"voucher_expires_at"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
	VerifiedAt        string `json:"verified_at"`
	PasswordHash      string `json:"password_hash"`
}

type Snapshot struct {
	Users                 []SnapshotUser           `json:"users"`
	Transactions          []CreditsTransaction     `json:"transactions"`
	RedeemCards           []SnapshotRedeemCard     `json:"redeem_cards"`
	Submissions           []SkillSubmission        `json:"submissions"`
	Purchases             []PurchaseRecord         `json:"purchases"`
	SuitePurchases        []SuitePurchaseRecord    `json:"suite_purchases,omitempty"`
	SuiteAuditEvents      []SuiteAuditEvent        `json:"suite_audit_events,omitempty"`
	Ratings               []Rating                 `json:"ratings"`
	Configs               []AdminConfig            `json:"configs"`
	Tiers                 []UploaderTier           `json:"tiers"`
	AuthTokens            []AuthToken              `json:"auth_tokens"`
	Sessions              []Session                `json:"sessions"`
	SessionRevocations    []SessionRevocation      `json:"session_revocations"`
	APIKeys               []APIKey                 `json:"api_keys"`
	PendingKeyOrders      []PendingKeyOrder        `json:"pending_key_orders"`
	NotificationSequences []NotificationSequence   `json:"notification_sequences"`
	ProblemReports        []ProblemReport          `json:"problem_reports"`
	ProblemReportDeletes  []ProblemReportTombstone `json:"problem_report_deletes"`
	// Deletes lists rows removed since the snapshot baseline (HA-1 delta
	// snapshots). Full snapshots leave it empty.
	Deletes []SnapshotDelete `json:"deletes,omitempty"`
}

// SnapshotDelete identifies one deleted row for a delta snapshot. Table is an
// allow-listed sm_* table and Key is its primary-key encoding (composite keys
// such as sm_ratings join their parts with \x1f).
type SnapshotDelete struct {
	Table string `json:"table"`
	Key   string `json:"key"`
}

// SnapshotRedeemCard keeps redemption-card timestamps in the same wire format
// as the SQLite store. Cards must participate in HA snapshots: otherwise a
// failover node cannot validate cards issued by its peer or show their audit
// history.
type SnapshotRedeemCard struct {
	ID               string `json:"id"`
	Code             string `json:"code"`
	Credits          int64  `json:"credits"`
	Status           string `json:"status"`
	ExportedAt       string `json:"exported_at"`
	ExportedBy       string `json:"exported_by"`
	IssuedBy         string `json:"issued_by"`
	IssuedAt         string `json:"issued_at"`
	RedeemedByUserID string `json:"redeemed_by_user_id"`
	RedeemedByEmail  string `json:"redeemed_by_email"`
	RedeemedAt       string `json:"redeemed_at"`
	RevokedBy        string `json:"revoked_by"`
	RevokedAt        string `json:"revoked_at"`
}

// ProblemReportTombstone makes a deletion durable across full HA snapshots
// without copying any diagnostics attachments.
type ProblemReportTombstone struct {
	ID        string `json:"id"`
	DeletedAt string `json:"deleted_at"`
}

func (s *Store) SetSyncRecorder(rec SyncRecorder) {
	if s == nil {
		return
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	s.sync = rec
}

func (s *Store) emitSync(ctx context.Context) {
	if s == nil || s.currentSyncRecorder() == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	} else {
		ctx = context.WithoutCancel(ctx)
	}
	if !s.beginSyncEmission() {
		return
	}
	go s.runSyncEmission(ctx)
}

func (s *Store) runSyncEmission(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[hubcenter][skillmarket] sync emission recovered: %v", r)
			s.recoverSyncEmission(ctx)
		}
	}()
	for {
		// Debounce window: writes arriving here join the same snapshot dump.
		time.Sleep(syncEmissionDebounce)
		s.syncMu.Lock()
		gen := s.syncGen
		s.syncPending = false
		s.syncMu.Unlock()
		// HA-1: emit only the rows that changed since the previous drain
		// (collected from sm_ha_changes) instead of dumping all 18 tables.
		snapshot, consumeSeq, hasDelta, err := s.collectSnapshotDeltaWithRetry(ctx)
		if err == nil {
			if hasDelta {
				if rec := s.currentSyncRecorder(); rec != nil {
					if errAppender, ok := rec.(interface {
						AppendSkillMarketSnapshotError(context.Context, *Snapshot) error
					}); ok {
						if appendErr := errAppender.AppendSkillMarketSnapshotError(ctx, snapshot); appendErr != nil {
							log.Printf("[hubcenter][skillmarket] append delta snapshot: %v", appendErr)
							consumeSeq = 0
						}
					} else {
						rec.AppendSkillMarketSnapshot(ctx, snapshot)
					}
				} else {
					consumeSeq = 0
				}
			}
			if consumeSeq > 0 {
				if err := s.consumeSnapshotDelta(ctx, consumeSeq); err != nil {
					log.Printf("[hubcenter][skillmarket] consume delta journal: %v", err)
				}
			}
		}
		if !s.finishOrContinueSyncEmission(gen) {
			return
		}
	}
}

func (s *Store) dumpSnapshotWithRetry(ctx context.Context) (*Snapshot, error) {
	var lastErr error
	for attempt := 0; attempt <= syncEmissionMaxDumpRetries; attempt++ {
		snapshot, err := s.DumpSnapshot(ctx)
		if err == nil {
			if attempt > 0 {
				log.Printf("[hubcenter][skillmarket] sync snapshot dump recovered after %d retries", attempt)
			}
			return snapshot, nil
		}
		lastErr = err
		if attempt < syncEmissionMaxDumpRetries {
			time.Sleep(syncEmissionRetryDelay)
		}
	}
	log.Printf("[hubcenter][skillmarket] sync snapshot dump failed after %d retries: %v", syncEmissionMaxDumpRetries, lastErr)
	return nil, lastErr
}

func (s *Store) recoverSyncEmission(ctx context.Context) {
	if s == nil {
		return
	}
	restart := false
	s.syncMu.Lock()
	if s.syncPending && s.sync != nil {
		s.syncPending = false
		s.syncRunning = true
		restart = true
	} else {
		s.syncRunning = false
		s.syncPending = false
	}
	s.syncMu.Unlock()
	if restart {
		go s.runSyncEmission(ctx)
	}
}

func (s *Store) currentSyncRecorder() SyncRecorder {
	if s == nil {
		return nil
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	return s.sync
}

func (s *Store) beginSyncEmission() bool {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	s.syncGen++
	if s.syncRunning {
		s.syncPending = true
		return false
	}
	s.syncRunning = true
	s.syncPending = false
	return true
}

func (s *Store) finishOrContinueSyncEmission(gen uint64) bool {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if s.syncPending || s.syncGen != gen {
		s.syncPending = false
		return true
	}
	s.syncRunning = false
	return false
}

// CountSnapshotRecords returns the same aggregate record count as DumpSnapshot,
// but uses cheap COUNT(*) queries so HA status rendering does not need to load
// the full skillmarket state.
func (s *Store) CountSnapshotRecords(ctx context.Context) (int64, error) {
	if s == nil {
		return 0, nil
	}
	tables := []string{
		"sm_users",
		"sm_credits_transactions",
		"sm_credit_redeem_cards",
		"sm_submissions",
		"sm_purchase_records",
		"sm_suite_purchases",
		"sm_suite_audit_events",
		"sm_ratings",
		"sm_admin_config",
		"sm_uploader_tiers",
		"sm_api_keys",
		"sm_pending_key_orders",
		"sm_notification_sequences",
		"sm_problem_reports",
		"sm_problem_report_tombstones",
	}
	var total int64
	for _, table := range tables {
		var count int64
		if err := s.readDB.QueryRowContext(ctx, "SELECT COUNT(1) FROM "+table).Scan(&count); err != nil {
			if err == sql.ErrNoRows || isMissingTableError(err) {
				continue
			}
			return 0, fmt.Errorf("count %s: %w", table, err)
		}
		total += count
	}
	return total, nil
}

func (s *Store) DumpSnapshot(ctx context.Context) (*Snapshot, error) {
	if s == nil {
		return &Snapshot{}, nil
	}
	snap := &Snapshot{}
	var err error
	if snap.Users, err = s.dumpUsers(ctx); err != nil {
		return nil, err
	}
	if snap.Transactions, err = s.dumpTransactions(ctx); err != nil {
		return nil, err
	}
	if snap.RedeemCards, err = s.dumpRedeemCards(ctx); err != nil {
		return nil, err
	}
	if snap.Submissions, err = s.dumpSubmissions(ctx); err != nil {
		return nil, err
	}
	if snap.Purchases, err = s.dumpPurchases(ctx); err != nil {
		return nil, err
	}
	if snap.SuitePurchases, err = s.dumpSuitePurchases(ctx); err != nil {
		return nil, err
	}
	if snap.SuiteAuditEvents, err = s.dumpSuiteAuditEvents(ctx); err != nil {
		return nil, err
	}
	if snap.Ratings, err = s.dumpRatings(ctx); err != nil {
		return nil, err
	}
	if snap.Configs, err = s.dumpConfigs(ctx); err != nil {
		return nil, err
	}
	if snap.Tiers, err = s.dumpTiers(ctx); err != nil {
		return nil, err
	}
	// HA-1: sessions, auth tokens and session revocations are short-lived
	// high-frequency objects. They are deliberately excluded from snapshots so
	// a login/logout/expiry sweep no longer rewrites the whole catalog payload;
	// LoadSnapshot still applies them when an older peer sends a full snapshot
	// during a rolling upgrade.
	if snap.APIKeys, err = s.dumpAPIKeys(ctx); err != nil {
		return nil, err
	}
	if snap.PendingKeyOrders, err = s.dumpPendingKeyOrders(ctx); err != nil {
		return nil, err
	}
	if snap.NotificationSequences, err = s.dumpNotificationSequences(ctx); err != nil {
		return nil, err
	}
	if snap.ProblemReports, err = s.dumpProblemReportsForSnapshot(ctx); err != nil {
		return nil, err
	}
	if snap.ProblemReportDeletes, err = s.dumpProblemReportTombstones(ctx); err != nil {
		return nil, err
	}
	return snap, nil
}

func (s *Store) LoadSnapshot(ctx context.Context, snap *Snapshot) error {
	if s == nil || snap == nil {
		return nil
	}
	tx, err := s.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// HA-1: writes performed while replaying a remote snapshot must not be
	// recorded back into the local change journal.
	if _, err := tx.ExecContext(ctx, `UPDATE sm_ha_apply_guard SET applying = 1 WHERE id = 1`); err != nil {
		return fmt.Errorf("guard snapshot apply: %w", err)
	}
	var userIndex *snapshotUserIndex
	if len(snap.Users) > 0 {
		userIndex, err = loadSnapshotUserIndex(ctx, tx)
		if err != nil {
			return fmt.Errorf("load sm_users index: %w", err)
		}
	}
	userIDAliases := map[string]string{}
	for _, item := range snap.Users {
		canonicalID, err := upsertSnapshotUser(ctx, tx, item, userIndex)
		if err != nil {
			return fmt.Errorf("insert sm_users: %w", err)
		}
		if canonicalID != "" && canonicalID != item.ID {
			userIDAliases[item.ID] = canonicalID
		}
	}
	for _, item := range snap.Transactions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_credits_transactions (id, user_id, type, amount, balance, skill_id, purchase_id, description, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET user_id = excluded.user_id, type = excluded.type, amount = excluded.amount, balance = excluded.balance, skill_id = excluded.skill_id, purchase_id = excluded.purchase_id, description = excluded.description, created_at = excluded.created_at WHERE sm_credits_transactions.user_id <> excluded.user_id OR sm_credits_transactions.type <> excluded.type OR sm_credits_transactions.amount <> excluded.amount OR sm_credits_transactions.balance <> excluded.balance OR sm_credits_transactions.skill_id <> excluded.skill_id OR sm_credits_transactions.purchase_id <> excluded.purchase_id OR sm_credits_transactions.description <> excluded.description OR sm_credits_transactions.created_at <> excluded.created_at`,
			item.ID, canonicalSnapshotUserID(userIDAliases, item.UserID), item.Type, item.Amount, item.Balance, item.SkillID, item.PurchaseID, item.Description, fmtTime(item.CreatedAt),
		); err != nil {
			return fmt.Errorf("insert sm_credits_transactions: %w", err)
		}
	}
	for _, item := range snap.RedeemCards {
		item.RedeemedByUserID = canonicalSnapshotUserID(userIDAliases, item.RedeemedByUserID)
		if err := upsertSnapshotRedeemCard(ctx, tx, item); err != nil {
			return fmt.Errorf("insert sm_credit_redeem_cards: %w", err)
		}
	}
	for _, item := range snap.Submissions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_submissions (id, email, user_id, skill_id, fingerprint, status, zip_path, error_msg, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				email = excluded.email,
				user_id = excluded.user_id,
				skill_id = excluded.skill_id,
				fingerprint = excluded.fingerprint,
				status = excluded.status,
				zip_path = excluded.zip_path,
				error_msg = excluded.error_msg,
				created_at = excluded.created_at,
				updated_at = excluded.updated_at
			WHERE excluded.updated_at > sm_submissions.updated_at
				OR (excluded.updated_at = sm_submissions.updated_at AND (
					excluded.email <> sm_submissions.email
					OR excluded.user_id <> sm_submissions.user_id
					OR excluded.skill_id <> sm_submissions.skill_id
					OR excluded.fingerprint <> sm_submissions.fingerprint
					OR excluded.status <> sm_submissions.status
					OR excluded.zip_path <> sm_submissions.zip_path
					OR excluded.error_msg <> sm_submissions.error_msg
					OR excluded.created_at <> sm_submissions.created_at
				))`,
			item.ID, item.Email, canonicalSnapshotUserID(userIDAliases, item.UserID), item.SkillID, item.Fingerprint, item.Status, item.ZipPath, item.ErrorMsg, fmtTime(item.CreatedAt), fmtTime(item.UpdatedAt),
		); err != nil {
			return fmt.Errorf("insert sm_submissions: %w", err)
		}
	}
	for _, item := range snap.Purchases {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_purchase_records (id, hub_id, tenant_id, buyer_email, buyer_id, skill_id, purchased_version, purchase_type, amount_paid, platform_fee, seller_earning, seller_id, key_status, api_key_id, status, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				hub_id = excluded.hub_id,
				tenant_id = excluded.tenant_id,
				buyer_email = excluded.buyer_email,
				buyer_id = excluded.buyer_id,
				skill_id = excluded.skill_id,
				purchased_version = excluded.purchased_version,
				purchase_type = excluded.purchase_type,
				amount_paid = excluded.amount_paid,
				platform_fee = excluded.platform_fee,
				seller_earning = excluded.seller_earning,
				seller_id = excluded.seller_id,
				key_status = CASE
					WHEN sm_purchase_records.key_status = 'refunded' AND excluded.key_status != 'refunded' THEN sm_purchase_records.key_status
					WHEN sm_purchase_records.key_status = 'key_delivered' AND excluded.key_status IN ('', 'pending_key') THEN sm_purchase_records.key_status
					WHEN sm_purchase_records.key_status = 'cancelled' AND excluded.key_status = 'pending_key' THEN sm_purchase_records.key_status
					ELSE excluded.key_status
				END,
				api_key_id = CASE
					WHEN sm_purchase_records.key_status = 'key_delivered' AND excluded.api_key_id = '' THEN sm_purchase_records.api_key_id
					ELSE excluded.api_key_id
				END,
				status = CASE
					WHEN sm_purchase_records.status = 'refunded' AND excluded.status != 'refunded' THEN sm_purchase_records.status
					ELSE excluded.status
				END,
				created_at = excluded.created_at
			WHERE excluded.hub_id <> sm_purchase_records.hub_id
				OR excluded.tenant_id <> sm_purchase_records.tenant_id
				OR excluded.buyer_email <> sm_purchase_records.buyer_email
				OR excluded.buyer_id <> sm_purchase_records.buyer_id
				OR excluded.skill_id <> sm_purchase_records.skill_id
				OR excluded.purchased_version <> sm_purchase_records.purchased_version
				OR excluded.purchase_type <> sm_purchase_records.purchase_type
				OR excluded.amount_paid <> sm_purchase_records.amount_paid
				OR excluded.platform_fee <> sm_purchase_records.platform_fee
				OR excluded.seller_earning <> sm_purchase_records.seller_earning
				OR excluded.seller_id <> sm_purchase_records.seller_id
				OR excluded.key_status <> sm_purchase_records.key_status
				OR excluded.api_key_id <> sm_purchase_records.api_key_id
				OR excluded.status <> sm_purchase_records.status
				OR excluded.created_at <> sm_purchase_records.created_at`,
			item.ID, item.HubID, item.TenantID, item.BuyerEmail, canonicalSnapshotUserID(userIDAliases, item.BuyerID), item.SkillID, item.PurchasedVersion, item.PurchaseType, item.AmountPaid, item.PlatformFee, item.SellerEarning, canonicalSnapshotUserID(userIDAliases, item.SellerID), item.KeyStatus, item.APIKeyID, item.Status, fmtTime(item.CreatedAt),
		); err != nil {
			return fmt.Errorf("insert sm_purchase_records: %w", err)
		}
	}
	for _, item := range snap.SuitePurchases {
		members, _ := json.Marshal(item.MemberSkillIDs)
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_suite_purchases (id,suite_id,member_skill_ids,buyer_email,buyer_id,amount_paid,version,status,created_at) VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=CASE WHEN sm_suite_purchases.status='refunded' AND excluded.status<>'refunded' THEN sm_suite_purchases.status ELSE excluded.status END WHERE (CASE WHEN sm_suite_purchases.status='refunded' AND excluded.status<>'refunded' THEN sm_suite_purchases.status ELSE excluded.status END) <> sm_suite_purchases.status`, item.ID, item.SuiteID, string(members), item.BuyerEmail, canonicalSnapshotUserID(userIDAliases, item.BuyerID), item.AmountPaid, item.Version, item.Status, fmtTime(item.CreatedAt)); err != nil {
			return fmt.Errorf("insert sm_suite_purchases: %w", err)
		}
	}
	for _, item := range snap.SuiteAuditEvents {
		members, _ := json.Marshal(item.MemberSkillIDs)
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO sm_suite_audit_events (id,suite_id,member_skill_ids,event_type,actor_id,purchase_id,created_at) VALUES (?,?,?,?,?,?,?)`, item.ID, item.SuiteID, string(members), item.EventType, item.ActorID, item.PurchaseID, fmtTime(item.CreatedAt)); err != nil {
			return fmt.Errorf("insert sm_suite_audit_events: %w", err)
		}
	}
	for _, item := range snap.Ratings {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_ratings (skill_id, email, score, created_at, updated_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(skill_id, email) DO UPDATE SET
				score = excluded.score,
				created_at = excluded.created_at,
				updated_at = excluded.updated_at
			WHERE excluded.updated_at > sm_ratings.updated_at
				OR (excluded.updated_at = sm_ratings.updated_at AND (excluded.score <> sm_ratings.score OR excluded.created_at <> sm_ratings.created_at))`,
			item.SkillID, item.Email, item.Score, fmtTime(item.CreatedAt), fmtTime(item.UpdatedAt),
		); err != nil {
			return fmt.Errorf("insert sm_ratings: %w", err)
		}
	}
	for _, item := range snap.Configs {
		if item.Key == ProblemReportAgentAPIKey || item.Key == ProblemReportAgentAPIKeyAt {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_admin_config (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value WHERE sm_admin_config.value <> excluded.value`, item.Key, item.Value); err != nil {
			return fmt.Errorf("insert sm_admin_config: %w", err)
		}
	}
	if err := applyProblemReportAgentAPIKey(ctx, tx, snap.Configs); err != nil {
		return err
	}
	for _, item := range snap.Tiers {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_uploader_tiers (user_id, tier, published_count, avg_rating, total_downloads, updated_at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(user_id) DO UPDATE SET
				tier = excluded.tier,
				published_count = excluded.published_count,
				avg_rating = excluded.avg_rating,
				total_downloads = excluded.total_downloads,
				updated_at = excluded.updated_at
			WHERE excluded.updated_at > sm_uploader_tiers.updated_at
				OR (excluded.updated_at = sm_uploader_tiers.updated_at AND (
					excluded.tier <> sm_uploader_tiers.tier
					OR excluded.published_count <> sm_uploader_tiers.published_count
					OR excluded.avg_rating <> sm_uploader_tiers.avg_rating
					OR excluded.total_downloads <> sm_uploader_tiers.total_downloads))`,
			canonicalSnapshotUserID(userIDAliases, item.UserID), item.Tier, item.PublishedCount, item.AvgRating, item.TotalDownloads, fmtTime(item.UpdatedAt),
		); err != nil {
			return fmt.Errorf("insert sm_uploader_tiers: %w", err)
		}
	}
	for _, item := range snap.AuthTokens {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_auth_tokens (token, user_id, token_type, expires_at, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT(token) DO UPDATE SET user_id = excluded.user_id, token_type = excluded.token_type, expires_at = excluded.expires_at, created_at = excluded.created_at WHERE sm_auth_tokens.user_id <> excluded.user_id OR sm_auth_tokens.token_type <> excluded.token_type OR sm_auth_tokens.expires_at <> excluded.expires_at OR sm_auth_tokens.created_at <> excluded.created_at`,
			item.Token, canonicalSnapshotUserID(userIDAliases, item.UserID), item.TokenType, fmtTime(item.ExpiresAt), fmtTime(item.CreatedAt),
		); err != nil {
			return fmt.Errorf("insert sm_auth_tokens: %w", err)
		}
	}
	for _, item := range snap.Sessions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_sessions (token, user_id, email, expires_at, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT(token) DO UPDATE SET user_id = excluded.user_id, email = excluded.email, expires_at = excluded.expires_at, created_at = excluded.created_at WHERE sm_sessions.user_id <> excluded.user_id OR sm_sessions.email <> excluded.email OR sm_sessions.expires_at <> excluded.expires_at OR sm_sessions.created_at <> excluded.created_at`,
			item.Token, canonicalSnapshotUserID(userIDAliases, item.UserID), item.Email, fmtTime(item.ExpiresAt), fmtTime(item.CreatedAt),
		); err != nil {
			return fmt.Errorf("insert sm_sessions: %w", err)
		}
	}
	for _, item := range snap.SessionRevocations {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_session_revocations (token, expires_at, revoked_at) VALUES (?, ?, ?) ON CONFLICT(token) DO UPDATE SET expires_at = excluded.expires_at, revoked_at = excluded.revoked_at WHERE sm_session_revocations.expires_at <> excluded.expires_at OR sm_session_revocations.revoked_at <> excluded.revoked_at`,
			item.Token, fmtTime(item.ExpiresAt), fmtTime(item.RevokedAt),
		); err != nil {
			return fmt.Errorf("insert sm_session_revocations: %w", err)
		}
	}
	for _, item := range snap.APIKeys {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_api_keys (id, skill_id, env_name, encrypted_key, status, buyer_email, assigned_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				skill_id = excluded.skill_id,
				env_name = excluded.env_name,
				encrypted_key = excluded.encrypted_key,
				status = CASE
					WHEN sm_api_keys.status = 'refunded' AND excluded.status != 'refunded' THEN sm_api_keys.status
					WHEN sm_api_keys.status = 'assigned' AND excluded.status = 'available' THEN sm_api_keys.status
					ELSE excluded.status
				END,
				buyer_email = CASE
					WHEN sm_api_keys.status IN ('assigned', 'refunded') AND excluded.status = 'available' THEN sm_api_keys.buyer_email
					ELSE excluded.buyer_email
				END,
				assigned_at = CASE
					WHEN sm_api_keys.status IN ('assigned', 'refunded') AND excluded.status = 'available' THEN sm_api_keys.assigned_at
					ELSE excluded.assigned_at
				END,
				created_at = excluded.created_at
			WHERE excluded.skill_id <> sm_api_keys.skill_id
				OR excluded.env_name <> sm_api_keys.env_name
				OR excluded.encrypted_key <> sm_api_keys.encrypted_key
				OR excluded.status <> sm_api_keys.status
				OR excluded.buyer_email <> sm_api_keys.buyer_email
				OR excluded.assigned_at <> sm_api_keys.assigned_at
				OR excluded.created_at <> sm_api_keys.created_at`,
			item.ID, item.SkillID, item.EnvName, item.EncryptedKey, item.Status, item.BuyerEmail, fmtTime(item.AssignedAt), fmtTime(item.CreatedAt),
		); err != nil {
			return fmt.Errorf("insert sm_api_keys: %w", err)
		}
	}
	for _, item := range snap.PendingKeyOrders {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_pending_key_orders (id, purchase_record_id, skill_id, buyer_email, env_name, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				purchase_record_id = excluded.purchase_record_id,
				skill_id = excluded.skill_id,
				buyer_email = excluded.buyer_email,
				env_name = excluded.env_name,
				status = excluded.status,
				created_at = excluded.created_at,
				updated_at = excluded.updated_at
			WHERE excluded.updated_at > sm_pending_key_orders.updated_at
				OR (excluded.updated_at = sm_pending_key_orders.updated_at AND (
					excluded.purchase_record_id <> sm_pending_key_orders.purchase_record_id
					OR excluded.skill_id <> sm_pending_key_orders.skill_id
					OR excluded.buyer_email <> sm_pending_key_orders.buyer_email
					OR excluded.env_name <> sm_pending_key_orders.env_name
					OR excluded.status <> sm_pending_key_orders.status
					OR excluded.created_at <> sm_pending_key_orders.created_at))`,
			item.ID, item.PurchaseRecordID, item.SkillID, item.BuyerEmail, item.EnvName, item.Status, fmtTime(item.CreatedAt), fmtTime(item.UpdatedAt),
		); err != nil {
			return fmt.Errorf("insert sm_pending_key_orders: %w", err)
		}
	}
	for _, item := range snap.NotificationSequences {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sm_notification_sequences (id, notification_type, target_email, trigger_context, subject, body, sent_count, next_send_at, is_active, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				notification_type = excluded.notification_type,
				target_email = excluded.target_email,
				trigger_context = excluded.trigger_context,
				subject = excluded.subject,
				body = excluded.body,
				sent_count = excluded.sent_count,
				next_send_at = excluded.next_send_at,
				is_active = excluded.is_active,
				created_at = excluded.created_at,
				updated_at = excluded.updated_at
			WHERE excluded.updated_at > sm_notification_sequences.updated_at
				OR (excluded.updated_at = sm_notification_sequences.updated_at AND (
					excluded.notification_type <> sm_notification_sequences.notification_type
					OR excluded.target_email <> sm_notification_sequences.target_email
					OR excluded.trigger_context <> sm_notification_sequences.trigger_context
					OR excluded.subject <> sm_notification_sequences.subject
					OR excluded.body <> sm_notification_sequences.body
					OR excluded.sent_count <> sm_notification_sequences.sent_count
					OR excluded.next_send_at <> sm_notification_sequences.next_send_at
					OR excluded.is_active <> sm_notification_sequences.is_active
					OR excluded.created_at <> sm_notification_sequences.created_at))`,
			item.ID, item.NotificationType, item.TargetEmail, item.TriggerContext, item.Subject, item.Body, item.SentCount, fmtTime(item.NextSendAt), boolToInt(item.IsActive), fmtTime(item.CreatedAt), fmtTime(item.UpdatedAt),
		); err != nil {
			return fmt.Errorf("insert sm_notification_sequences: %w", err)
		}
	}
	for _, item := range snap.ProblemReports {
		if item.ID == "" || item.UpdatedAt.IsZero() || item.CreatedAt.IsZero() {
			continue
		}
		var deletedAt string
		err := tx.QueryRowContext(ctx, `SELECT deleted_at FROM sm_problem_report_tombstones WHERE id = ?`, item.ID).Scan(&deletedAt)
		if err != nil && err != sql.ErrNoRows {
			return fmt.Errorf("read sm_problem_report tombstone: %w", err)
		}
		if err == nil && !parseTime(deletedAt).Before(item.UpdatedAt) {
			continue
		}
		paths, err := json.Marshal([]string{})
		if err != nil {
			return err
		}
		var localUpdated, localOrigin string
		readErr := tx.QueryRowContext(ctx, `SELECT updated_at, origin_url FROM sm_problem_reports WHERE id = ?`, item.ID).Scan(&localUpdated, &localOrigin)
		if readErr != nil && !errors.Is(readErr, sql.ErrNoRows) {
			return fmt.Errorf("read problem report revision: %w", readErr)
		}
		// RFC3339Nano drops a zero fraction, and "10Z" sorts after "10.5Z" as
		// text. Compare the instants so a same-second repair is not rolled
		// back by the snapshot of the report it just handled.
		if readErr != nil || problemReportRevisionWins(item.UpdatedAt, item.OriginURL, localUpdated, localOrigin) {
			if _, err := tx.ExecContext(ctx, `INSERT INTO sm_problem_reports (id, reporter_user_id, reporter_contact, os_version, gui_version, description, status, admin_note, diagnostics_path, screenshot_paths, origin_url, archived_at, created_at, updated_at, public_download_token) VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?)
				ON CONFLICT(id) DO UPDATE SET reporter_user_id=excluded.reporter_user_id, reporter_contact=excluded.reporter_contact, os_version=excluded.os_version, gui_version=excluded.gui_version, description=excluded.description, status=excluded.status, admin_note=excluded.admin_note, origin_url=excluded.origin_url, archived_at=excluded.archived_at, created_at=excluded.created_at, updated_at=excluded.updated_at, public_download_token=CASE WHEN excluded.public_download_token != '' THEN excluded.public_download_token ELSE sm_problem_reports.public_download_token END`, item.ID, canonicalSnapshotUserID(userIDAliases, item.ReporterUserID), item.ReporterContact, item.OSVersion, item.GUIVersion, item.Description, item.Status, item.AdminNote, string(paths), item.OriginURL, fmtTime(item.ArchivedAt), fmtTime(item.CreatedAt), fmtTime(item.UpdatedAt), item.PublicDownloadToken); err != nil {
				return fmt.Errorf("insert sm_problem_reports: %w", err)
			}
		}
		// The download token is a capability, not a new revision. Backfill does
		// not move updated_at, so a peer that already stored a newer status
		// still receives the link. Filling only an empty token keeps that
		// status.
		if item.PublicDownloadToken != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE sm_problem_reports SET public_download_token=? WHERE id=? AND public_download_token=''`, item.PublicDownloadToken, item.ID); err != nil {
				return fmt.Errorf("fill problem report download token: %w", err)
			}
		}
	}
	for _, item := range snap.ProblemReportDeletes {
		deletedAt := parseTime(item.DeletedAt)
		if deletedAt.IsZero() || item.ID == "" {
			continue
		}
		var storedDeleted string
		tombErr := tx.QueryRowContext(ctx, `SELECT deleted_at FROM sm_problem_report_tombstones WHERE id = ?`, item.ID).Scan(&storedDeleted)
		if tombErr != nil && !errors.Is(tombErr, sql.ErrNoRows) {
			return fmt.Errorf("read problem report tombstone: %w", tombErr)
		}
		// Same text-order trap as report revisions: keep the later instant.
		if tombErr != nil || !parseTime(storedDeleted).After(deletedAt) {
			if _, err := tx.ExecContext(ctx, `INSERT INTO sm_problem_report_tombstones (id, deleted_at) VALUES (?, ?)
				ON CONFLICT(id) DO UPDATE SET deleted_at=excluded.deleted_at WHERE sm_problem_report_tombstones.deleted_at <> excluded.deleted_at`, item.ID, fmtTime(deletedAt)); err != nil {
				return fmt.Errorf("insert sm_problem_report tombstone: %w", err)
			}
		}
		var localUpdated string
		err := tx.QueryRowContext(ctx, `SELECT updated_at FROM sm_problem_reports WHERE id = ?`, item.ID).Scan(&localUpdated)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && parseTime(localUpdated).After(deletedAt)) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read problem report before tombstone delete: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sm_problem_reports WHERE id = ?`, item.ID); err != nil {
			return fmt.Errorf("delete tombstoned problem report: %w", err)
		}
	}
	for _, del := range snap.Deletes {
		if err := applySnapshotDelete(ctx, tx, del); err != nil {
			return fmt.Errorf("delete snapshot row %s/%s: %w", del.Table, del.Key, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sm_ha_apply_guard SET applying = 0 WHERE id = 1`); err != nil {
		return fmt.Errorf("release snapshot apply guard: %w", err)
	}

	return tx.Commit()
}

func canonicalSnapshotUserID(aliases map[string]string, userID string) string {
	if aliases == nil {
		return userID
	}
	if canonicalID, ok := aliases[userID]; ok {
		return canonicalID
	}
	return userID
}

type snapshotUserRef struct {
	id        string
	email     string
	updatedAt string
}

// snapshotUserIndex is the in-memory view of sm_users used while applying a
// snapshot. LoadSnapshot reads the table once and reconciles same-email
// aliases from this index instead of issuing one `WHERE email = ? COLLATE
// NOCASE LIMIT 1` SELECT per snapshot user.
type snapshotUserIndex struct {
	byID    map[string]snapshotUserRef
	byEmail map[string]string
}

func loadSnapshotUserIndex(ctx context.Context, tx *sql.Tx) (*snapshotUserIndex, error) {
	idx := &snapshotUserIndex{
		byID:    map[string]snapshotUserRef{},
		byEmail: map[string]string{},
	}
	// Same access path as the per-user lookup: the covering index orders by
	// email (NOCASE) then created_at, so the first row per email is the row
	// that `... LIMIT 1` returned.
	rows, err := tx.QueryContext(ctx, "SELECT id, email, updated_at FROM sm_users ORDER BY email COLLATE NOCASE, created_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, email, updatedAt string
		if err := rows.Scan(&id, &email, &updatedAt); err != nil {
			return nil, err
		}
		idx.byID[id] = snapshotUserRef{id: id, email: email, updatedAt: updatedAt}
		key := normalizeEmail(email)
		if _, exists := idx.byEmail[key]; !exists {
			idx.byEmail[key] = id
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return idx, nil
}

func (idx *snapshotUserIndex) lookupByEmail(email string) (snapshotUserRef, bool) {
	if idx == nil {
		return snapshotUserRef{}, false
	}
	id, ok := idx.byEmail[normalizeEmail(email)]
	if !ok {
		return snapshotUserRef{}, false
	}
	ref, ok := idx.byID[id]
	return ref, ok
}

func (idx *snapshotUserIndex) remove(id string) {
	if idx == nil {
		return
	}
	ref, ok := idx.byID[id]
	if !ok {
		return
	}
	delete(idx.byID, id)
	key := normalizeEmail(ref.email)
	if idx.byEmail[key] == id {
		delete(idx.byEmail, key)
	}
}

func (idx *snapshotUserIndex) record(item SnapshotUser) {
	if idx == nil {
		return
	}
	effectiveUpdatedAt := item.UpdatedAt
	key := normalizeEmail(item.Email)
	if prev, ok := idx.byID[item.ID]; ok {
		// The upsert WHERE keeps the local row when the incoming timestamp is
		// older, so the index remembers the timestamp that actually stuck.
		if parseTime(prev.updatedAt).After(parseTime(item.UpdatedAt)) {
			effectiveUpdatedAt = prev.updatedAt
		}
		prevKey := normalizeEmail(prev.email)
		if prevKey != key && idx.byEmail[prevKey] == item.ID {
			delete(idx.byEmail, prevKey)
		}
	}
	idx.byID[item.ID] = snapshotUserRef{id: item.ID, email: item.Email, updatedAt: effectiveUpdatedAt}
	if _, exists := idx.byEmail[key]; !exists {
		idx.byEmail[key] = item.ID
	}
}

func upsertSnapshotUser(ctx context.Context, tx *sql.Tx, item SnapshotUser, index *snapshotUserIndex) (string, error) {
	item.Email = normalizeEmail(item.Email)
	existing, found := index.lookupByEmail(item.Email)
	existingID, existingUpdatedAt := existing.id, existing.updatedAt
	if found && existingID != "" && existingID != item.ID {
		if parseTime(item.UpdatedAt).Before(parseTime(existingUpdatedAt)) {
			return existingID, nil
		}
		if err := migrateSnapshotUserReferences(ctx, tx, existingID, item.ID); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sm_users WHERE id = ?`, existingID); err != nil {
			return "", err
		}
		index.remove(existingID)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO sm_users (id, email, status, verify_method, credits, settled_credits, pending_settlement, debt, voucher_count, voucher_expires_at, created_at, updated_at, verified_at, password_hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			email = excluded.email,
			status = excluded.status,
			verify_method = excluded.verify_method,
			credits = excluded.credits,
			settled_credits = excluded.settled_credits,
			pending_settlement = excluded.pending_settlement,
			debt = excluded.debt,
			voucher_count = excluded.voucher_count,
			voucher_expires_at = excluded.voucher_expires_at,
			created_at = excluded.created_at,
			updated_at = excluded.updated_at,
			verified_at = excluded.verified_at,
			password_hash = excluded.password_hash
		WHERE excluded.updated_at > sm_users.updated_at
			OR (excluded.updated_at = sm_users.updated_at AND (
				excluded.email <> sm_users.email
				OR excluded.status <> sm_users.status
				OR excluded.verify_method <> sm_users.verify_method
				OR excluded.credits <> sm_users.credits
				OR excluded.settled_credits <> sm_users.settled_credits
				OR excluded.pending_settlement <> sm_users.pending_settlement
				OR excluded.debt <> sm_users.debt
				OR excluded.voucher_count <> sm_users.voucher_count
				OR excluded.voucher_expires_at <> sm_users.voucher_expires_at
				OR excluded.created_at <> sm_users.created_at
				OR excluded.verified_at <> sm_users.verified_at
				OR excluded.password_hash <> sm_users.password_hash
			))`,
		item.ID, item.Email, item.Status, item.VerifyMethod, item.Credits, item.SettledCredits, item.PendingSettlement, item.Debt, item.VoucherCount, item.VoucherExpiresAt, item.CreatedAt, item.UpdatedAt, item.VerifiedAt, item.PasswordHash,
	)
	if err == nil {
		index.record(item)
	}
	return item.ID, err
}

func migrateSnapshotUserReferences(ctx context.Context, tx *sql.Tx, fromID, toID string) error {
	if fromID == "" || toID == "" || fromID == toID {
		return nil
	}
	updates := []struct {
		table string
		col   string
	}{
		{"sm_credits_transactions", "user_id"},
		{"sm_credit_redeem_cards", "redeemed_by_user_id"},
		{"sm_submissions", "user_id"},
		{"sm_purchase_records", "buyer_id"},
		{"sm_purchase_records", "seller_id"},
		{"sm_problem_reports", "reporter_user_id"},
		{"sm_auth_tokens", "user_id"},
		{"sm_sessions", "user_id"},
	}
	for _, update := range updates {
		if _, err := tx.ExecContext(ctx, `UPDATE `+update.table+` SET `+update.col+` = ? WHERE `+update.col+` = ?`, toID, fromID); err != nil {
			return err
		}
	}
	// sm_uploader_tiers has user_id as PRIMARY KEY; preserve toID's existing tier row if present.
	if _, err := tx.ExecContext(ctx, `UPDATE OR IGNORE sm_uploader_tiers SET user_id = ? WHERE user_id = ?`, toID, fromID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sm_uploader_tiers WHERE user_id = ?`, fromID); err != nil {
		return err
	}
	// sm_suite_purchases has a partial unique index on (suite_id, buyer_id) WHERE status = 'active'.
	// Migrate non-conflicting rows and drop any duplicate active purchase on fromID.
	if _, err := tx.ExecContext(ctx, `UPDATE sm_suite_purchases SET buyer_id = ?
		WHERE buyer_id = ?
		AND NOT (status = 'active' AND EXISTS (
			SELECT 1 FROM sm_suite_purchases s2
			WHERE s2.suite_id = sm_suite_purchases.suite_id AND s2.buyer_id = ? AND s2.status = 'active'
		))`, toID, fromID, toID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sm_suite_purchases WHERE buyer_id = ?`, fromID); err != nil {
		return err
	}
	return nil
}

func (s *Store) dumpUsers(ctx context.Context) ([]SnapshotUser, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, email, status, verify_method, credits, settled_credits, pending_settlement, debt, voucher_count, voucher_expires_at, created_at, updated_at, verified_at, password_hash FROM sm_users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SnapshotUser
	for rows.Next() {
		var item SnapshotUser
		if err := rows.Scan(&item.ID, &item.Email, &item.Status, &item.VerifyMethod, &item.Credits, &item.SettledCredits, &item.PendingSettlement, &item.Debt, &item.VoucherCount, &item.VoucherExpiresAt, &item.CreatedAt, &item.UpdatedAt, &item.VerifiedAt, &item.PasswordHash); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) dumpTransactions(ctx context.Context) ([]CreditsTransaction, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, user_id, type, amount, balance, skill_id, purchase_id, description, created_at FROM sm_credits_transactions ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CreditsTransaction
	for rows.Next() {
		var item CreditsTransaction
		var createdAt string
		if err := rows.Scan(&item.ID, &item.UserID, &item.Type, &item.Amount, &item.Balance, &item.SkillID, &item.PurchaseID, &item.Description, &createdAt); err != nil {
			return nil, err
		}
		item.CreatedAt = parseTime(createdAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) dumpRedeemCards(ctx context.Context) ([]SnapshotRedeemCard, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT `+creditRedeemCardColumns+` FROM sm_credit_redeem_cards ORDER BY issued_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SnapshotRedeemCard
	for rows.Next() {
		var item SnapshotRedeemCard
		if err := rows.Scan(&item.ID, &item.Code, &item.Credits, &item.Status, &item.ExportedAt, &item.ExportedBy,
			&item.IssuedBy, &item.IssuedAt, &item.RedeemedByUserID, &item.RedeemedByEmail, &item.RedeemedAt,
			&item.RevokedBy, &item.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// upsertSnapshotRedeemCard applies one snapshot card with a single
// INSERT ... ON CONFLICT(id) DO UPDATE statement (HA-1), replacing the former
// per-row SELECT + INSERT/UPDATE. The WHERE clause is equivalent to the old
// read-compare-write logic: a terminal local card is never downgraded to
// active, a terminal incoming card always wins, and otherwise the higher
// version (max of issued/exported/redeemed/revoked timestamps) wins with a
// deterministic tie-break over status and audit fields.
func upsertSnapshotRedeemCard(ctx context.Context, tx *sql.Tx, item SnapshotRedeemCard) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO sm_credit_redeem_cards (id, code, credits, status, exported_at, exported_by, issued_by, issued_at, redeemed_by_user_id, redeemed_by_email, redeemed_at, revoked_by, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			code = excluded.code,
			credits = excluded.credits,
			status = excluded.status,
			exported_at = excluded.exported_at,
			exported_by = excluded.exported_by,
			issued_by = excluded.issued_by,
			issued_at = excluded.issued_at,
			redeemed_by_user_id = excluded.redeemed_by_user_id,
			redeemed_by_email = excluded.redeemed_by_email,
			redeemed_at = excluded.redeemed_at,
			revoked_by = excluded.revoked_by,
			revoked_at = excluded.revoked_at
		WHERE (
			sm_credit_redeem_cards.status NOT IN ('redeemed', 'revoked')
			AND excluded.status IN ('redeemed', 'revoked')
		) OR (
			(sm_credit_redeem_cards.status IN ('redeemed', 'revoked')) = (excluded.status IN ('redeemed', 'revoked'))
			AND (
				MAX(excluded.issued_at, excluded.exported_at, excluded.redeemed_at, excluded.revoked_at) >
					MAX(sm_credit_redeem_cards.issued_at, sm_credit_redeem_cards.exported_at, sm_credit_redeem_cards.redeemed_at, sm_credit_redeem_cards.revoked_at)
				OR (
					MAX(excluded.issued_at, excluded.exported_at, excluded.redeemed_at, excluded.revoked_at) =
						MAX(sm_credit_redeem_cards.issued_at, sm_credit_redeem_cards.exported_at, sm_credit_redeem_cards.redeemed_at, sm_credit_redeem_cards.revoked_at)
					AND (
						excluded.status || char(0) || excluded.exported_at || char(0) || excluded.exported_by || char(0) || excluded.redeemed_at || char(0) || excluded.redeemed_by_user_id || char(0) || excluded.revoked_at || char(0) || excluded.revoked_by
					) > (
						sm_credit_redeem_cards.status || char(0) || sm_credit_redeem_cards.exported_at || char(0) || sm_credit_redeem_cards.exported_by || char(0) || sm_credit_redeem_cards.redeemed_at || char(0) || sm_credit_redeem_cards.redeemed_by_user_id || char(0) || sm_credit_redeem_cards.revoked_at || char(0) || sm_credit_redeem_cards.revoked_by
					)
				)
			)
		)`,
		item.ID, item.Code, item.Credits, item.Status, item.ExportedAt, item.ExportedBy, item.IssuedBy, item.IssuedAt,
		item.RedeemedByUserID, item.RedeemedByEmail, item.RedeemedAt, item.RevokedBy, item.RevokedAt,
	)
	return err
}

func (s *Store) dumpSubmissions(ctx context.Context) ([]SkillSubmission, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, email, user_id, skill_id, fingerprint, status, zip_path, error_msg, created_at, updated_at FROM sm_submissions ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SkillSubmission
	for rows.Next() {
		var item SkillSubmission
		var createdAt, updatedAt string
		if err := rows.Scan(&item.ID, &item.Email, &item.UserID, &item.SkillID, &item.Fingerprint, &item.Status, &item.ZipPath, &item.ErrorMsg, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		item.CreatedAt = parseTime(createdAt)
		item.UpdatedAt = parseTime(updatedAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) dumpPurchases(ctx context.Context) ([]PurchaseRecord, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, hub_id, tenant_id, buyer_email, buyer_id, skill_id, purchased_version, purchase_type, amount_paid, platform_fee, seller_earning, seller_id, key_status, api_key_id, status, created_at FROM sm_purchase_records ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PurchaseRecord
	for rows.Next() {
		item, err := s.scanPurchaseRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

func (s *Store) dumpSuitePurchases(ctx context.Context) ([]SuitePurchaseRecord, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id,suite_id,member_skill_ids,buyer_email,buyer_id,amount_paid,version,status,created_at FROM sm_suite_purchases ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SuitePurchaseRecord
	for rows.Next() {
		var r SuitePurchaseRecord
		var members, created string
		if err := rows.Scan(&r.ID, &r.SuiteID, &members, &r.BuyerEmail, &r.BuyerID, &r.AmountPaid, &r.Version, &r.Status, &created); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(members), &r.MemberSkillIDs)
		r.CreatedAt = parseTime(created)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) dumpSuiteAuditEvents(ctx context.Context) ([]SuiteAuditEvent, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id,suite_id,member_skill_ids,event_type,actor_id,purchase_id,created_at FROM sm_suite_audit_events ORDER BY created_at,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SuiteAuditEvent
	for rows.Next() {
		var e SuiteAuditEvent
		var members, created string
		if err := rows.Scan(&e.ID, &e.SuiteID, &members, &e.EventType, &e.ActorID, &e.PurchaseID, &created); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(members), &e.MemberSkillIDs)
		e.CreatedAt = parseTime(created)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) dumpRatings(ctx context.Context) ([]Rating, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT skill_id, email, score, created_at, updated_at FROM sm_ratings ORDER BY skill_id, email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rating
	for rows.Next() {
		var item Rating
		var createdAt, updatedAt string
		if err := rows.Scan(&item.SkillID, &item.Email, &item.Score, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		item.CreatedAt = parseTime(createdAt)
		item.UpdatedAt = parseTime(updatedAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

// problemReportRevisionWins reports whether the incoming row should replace
// the stored one. An equal instant keeps the row whose origin URL sorts
// higher, matching the previous tie-break.
func problemReportRevisionWins(incomingAt time.Time, incomingOrigin, localUpdated, localOrigin string) bool {
	localAt := parseTime(localUpdated)
	if incomingAt.After(localAt) {
		return true
	}
	return incomingAt.Equal(localAt) && incomingOrigin > localOrigin
}

// applyProblemReportAgentAPIKey copies the repair credential only when the
// incoming revision is at least as new as the local one. A snapshot that
// omits the key leaves the local credential in place. A blank key is a
// revoke when its stamp is newer, so every node stops accepting the old key.
func applyProblemReportAgentAPIKey(ctx context.Context, tx *sql.Tx, configs []AdminConfig) error {
	var incomingKey, incomingAt string
	sawKey := false
	sawAt := false
	for _, item := range configs {
		switch item.Key {
		case ProblemReportAgentAPIKey:
			incomingKey = item.Value
			sawKey = true
		case ProblemReportAgentAPIKeyAt:
			incomingAt = item.Value
			sawAt = true
		}
	}
	if !sawKey {
		return nil
	}
	incomingKey = strings.TrimSpace(incomingKey)
	incomingAt = strings.TrimSpace(incomingAt)
	var localAt string
	err := tx.QueryRowContext(ctx, `SELECT value FROM sm_admin_config WHERE key = ?`, ProblemReportAgentAPIKeyAt).Scan(&localAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read problem report agent api key revision: %w", err)
	}
	localStamp := parseTime(localAt)
	incomingStamp := parseTime(incomingAt)
	if incomingKey == "" {
		// An empty value without a newer stamp is not a revoke. A snapshot
		// that never recorded the key must not wipe one that is in use.
		if !sawAt || incomingAt == "" || incomingStamp.IsZero() {
			return nil
		}
		// The same instant still counts as a revoke. A tie must not leave the
		// old key active when this snapshot already cleared it.
		if !localStamp.IsZero() && incomingStamp.Before(localStamp) {
			return nil
		}
	} else {
		switch {
		case sawAt && !localStamp.IsZero() && incomingStamp.Before(localStamp):
			return nil
		// Compare instants, not the text. 03:04:05Z and 03:04:05.000000000Z
		// are the same revision. Two empty stamps are not a revision and
		// still fall through so the key is copied.
		case !incomingStamp.IsZero() && !localStamp.IsZero() && incomingStamp.Equal(localStamp):
			return nil
		case !sawAt && !localStamp.IsZero():
			return nil
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO sm_admin_config (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, ProblemReportAgentAPIKey, incomingKey); err != nil {
		return fmt.Errorf("insert problem report agent api key: %w", err)
	}
	if sawAt && incomingAt != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO sm_admin_config (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, ProblemReportAgentAPIKeyAt, incomingAt); err != nil {
			return fmt.Errorf("insert problem report agent api key revision: %w", err)
		}
	}
	return nil
}

func (s *Store) dumpConfigs(ctx context.Context) ([]AdminConfig, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT key, value FROM sm_admin_config ORDER BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AdminConfig
	for rows.Next() {
		var item AdminConfig
		if err := rows.Scan(&item.Key, &item.Value); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) dumpTiers(ctx context.Context) ([]UploaderTier, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT user_id, tier, published_count, avg_rating, total_downloads, updated_at FROM sm_uploader_tiers ORDER BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UploaderTier
	for rows.Next() {
		var item UploaderTier
		var updatedAt string
		if err := rows.Scan(&item.UserID, &item.Tier, &item.PublishedCount, &item.AvgRating, &item.TotalDownloads, &updatedAt); err != nil {
			return nil, err
		}
		item.UpdatedAt = parseTime(updatedAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) dumpAuthTokens(ctx context.Context) ([]AuthToken, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT token, user_id, token_type, expires_at, created_at FROM sm_auth_tokens ORDER BY token`)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var out []AuthToken
	for rows.Next() {
		var item AuthToken
		var expiresAt, createdAt string
		if err := rows.Scan(&item.Token, &item.UserID, &item.TokenType, &expiresAt, &createdAt); err != nil {
			return nil, err
		}
		item.ExpiresAt = parseTime(expiresAt)
		item.CreatedAt = parseTime(createdAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) dumpSessions(ctx context.Context) ([]Session, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT token, user_id, email, expires_at, created_at FROM sm_sessions ORDER BY token`)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var item Session
		var expiresAt, createdAt string
		if err := rows.Scan(&item.Token, &item.UserID, &item.Email, &expiresAt, &createdAt); err != nil {
			return nil, err
		}
		item.ExpiresAt = parseTime(expiresAt)
		item.CreatedAt = parseTime(createdAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) dumpSessionRevocations(ctx context.Context) ([]SessionRevocation, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT token, expires_at, revoked_at FROM sm_session_revocations ORDER BY token`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionRevocation
	for rows.Next() {
		var item SessionRevocation
		var expiresAt, revokedAt string
		if err := rows.Scan(&item.Token, &expiresAt, &revokedAt); err != nil {
			return nil, err
		}
		item.ExpiresAt = parseTime(expiresAt)
		item.RevokedAt = parseTime(revokedAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) dumpAPIKeys(ctx context.Context) ([]APIKey, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, skill_id, env_name, encrypted_key, status, buyer_email, assigned_at, created_at FROM sm_api_keys ORDER BY created_at, id`)
	if err != nil {
		if isMissingTableError(err) {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var out []APIKey
	for rows.Next() {
		var item APIKey
		var assignedAt, createdAt string
		if err := rows.Scan(&item.ID, &item.SkillID, &item.EnvName, &item.EncryptedKey, &item.Status, &item.BuyerEmail, &assignedAt, &createdAt); err != nil {
			return nil, err
		}
		item.AssignedAt = parseTime(assignedAt)
		item.CreatedAt = parseTime(createdAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) dumpPendingKeyOrders(ctx context.Context) ([]PendingKeyOrder, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, purchase_record_id, skill_id, buyer_email, env_name, status, created_at, updated_at FROM sm_pending_key_orders ORDER BY created_at, id`)
	if err != nil {
		if isMissingTableError(err) {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var out []PendingKeyOrder
	for rows.Next() {
		var item PendingKeyOrder
		var createdAt, updatedAt string
		if err := rows.Scan(&item.ID, &item.PurchaseRecordID, &item.SkillID, &item.BuyerEmail, &item.EnvName, &item.Status, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		item.CreatedAt = parseTime(createdAt)
		item.UpdatedAt = parseTime(updatedAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) dumpNotificationSequences(ctx context.Context) ([]NotificationSequence, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, notification_type, target_email, trigger_context, subject, body, sent_count, next_send_at, is_active, created_at, updated_at FROM sm_notification_sequences ORDER BY created_at, id`)
	if err != nil {
		if isMissingTableError(err) {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var out []NotificationSequence
	for rows.Next() {
		var item NotificationSequence
		var nextSendAt, createdAt, updatedAt string
		var isActive int
		if err := rows.Scan(&item.ID, &item.NotificationType, &item.TargetEmail, &item.TriggerContext, &item.Subject, &item.Body, &item.SentCount, &nextSendAt, &isActive, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		item.NextSendAt = parseTime(nextSendAt)
		item.IsActive = isActive != 0
		item.CreatedAt = parseTime(createdAt)
		item.UpdatedAt = parseTime(updatedAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

// dumpProblemReportsForSnapshot is the source of the public AI fault list.
// Status, administrator note, reporter, and the public download token
// replicate so every node renders the same unrepaired Markdown page. The
// agent API key rides sm_admin_config in this same snapshot. Local
// attachment paths stay on the origin.
func (s *Store) dumpProblemReportsForSnapshot(ctx context.Context) ([]ProblemReport, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, reporter_user_id, reporter_contact, os_version, gui_version, description, status, admin_note, origin_url, archived_at, created_at, updated_at, public_download_token FROM sm_problem_reports ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProblemReport
	for rows.Next() {
		var item ProblemReport
		var archivedAt, createdAt, updatedAt string
		if err := rows.Scan(&item.ID, &item.ReporterUserID, &item.ReporterContact, &item.OSVersion, &item.GUIVersion, &item.Description, &item.Status, &item.AdminNote, &item.OriginURL, &archivedAt, &createdAt, &updatedAt, &item.PublicDownloadToken); err != nil {
			return nil, err
		}
		item.ArchivedAt, item.CreatedAt, item.UpdatedAt = parseTime(archivedAt), parseTime(createdAt), parseTime(updatedAt)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) dumpProblemReportTombstones(ctx context.Context) ([]ProblemReportTombstone, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, deleted_at FROM sm_problem_report_tombstones ORDER BY deleted_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProblemReportTombstone
	for rows.Next() {
		var item ProblemReportTombstone
		if err := rows.Scan(&item.ID, &item.DeletedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func isMissingTableError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such table")
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
