package agentshare

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	GrantStatusActive = "active"
	GrantStatusPaused = "paused"
)

// LocalGrant represents an accepted peer share stored on the provider's machine.
type LocalGrant struct {
	ShareID        string `json:"share_id"`
	ConsumerUserID string `json:"consumer_user_id"`
	ConsumerLabel  string `json:"consumer_label"`
	Status         string `json:"status"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
}

// ModelRule maps one local provider + model to an exposed model for a specific peer share.
type ModelRule struct {
	ID                 string `json:"id"`
	ShareID            string `json:"share_id"`
	LocalProviderID    string `json:"local_provider_id"`
	LocalModel         string `json:"local_model"`
	ExposedModelID     string `json:"exposed_model_id"`
	IsDefault          bool   `json:"is_default"`
	Limit5hTokens      int64  `json:"limit_5h_tokens"`
	LimitDailyTokens   int64  `json:"limit_daily_tokens"`
	LimitMonthlyTokens int64  `json:"limit_monthly_tokens"`
	Enabled            bool   `json:"enabled"`
	SortOrder          int    `json:"sort_order"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
}

// UsageSnapshot reports rolling 5h, natural-day, and natural-month token usage for one rule.
type UsageSnapshot struct {
	ModelRuleID        string `json:"model_rule_id"`
	ExposedModelID     string `json:"exposed_model_id"`
	Used5hTokens       int64  `json:"used_5h_tokens"`
	UsedDailyTokens    int64  `json:"used_daily_tokens"`
	UsedMonthlyTokens  int64  `json:"used_monthly_tokens"`
	Limit5hTokens      int64  `json:"limit_5h_tokens"`
	LimitDailyTokens   int64  `json:"limit_daily_tokens"`
	LimitMonthlyTokens int64  `json:"limit_monthly_tokens"`
	QuotaExhausted     bool   `json:"quota_exhausted"`
	ExhaustedWindow    string `json:"exhausted_window,omitempty"`
}

// UsageRecord is one ledger row written after a relayed request completes.
type UsageRecord struct {
	ShareID          string
	ModelRuleID      string
	ExposedModelID   string
	RequestID        string
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
	Estimated        bool
	Status           string
	CreatedAt        int64
}

// UsageLedgerEntry is a persisted request-level usage row exposed to the provider UI.
type UsageLedgerEntry struct {
	ID               int64  `json:"id"`
	ShareID          string `json:"share_id"`
	ModelRuleID      string `json:"model_rule_id"`
	ExposedModelID   string `json:"exposed_model_id"`
	RequestID        string `json:"request_id"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	TotalTokens      int64  `json:"total_tokens"`
	Estimated        bool   `json:"estimated"`
	Status           string `json:"status"`
	CreatedAt        int64  `json:"created_at"`
}

// LocalStore persists provider-side Agent Share grants, model rules, and usage ledger in SQLite.
type LocalStore struct {
	db  *sql.DB
	now func() time.Time

	cacheMu    sync.RWMutex
	cacheGen   uint64
	grantCache map[string]*LocalGrant // nil value means known-absent
	rulesCache map[string][]ModelRule
}

// OpenLocalStore opens (or creates) <path> in WAL mode with foreign keys enabled.
func OpenLocalStore(path string) (*LocalStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("agentshare local store: empty path")
	}
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("agentshare mkdir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("agentshare open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON; PRAGMA temp_store=MEMORY; PRAGMA cache_size=-8000;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("agentshare pragma: %w", err)
	}
	st := &LocalStore{
		db:         db,
		now:        time.Now,
		grantCache: make(map[string]*LocalGrant),
		rulesCache: make(map[string][]ModelRule),
	}
	if err := st.InitSchema(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Prune ledger rows older than 60 days on open to keep the local database compact.
	_ = st.PruneOldUsage(context.Background(), 60*24*time.Hour)
	return st, nil
}

func (s *LocalStore) invalidateGrantCache(shareID string) {
	s.cacheMu.Lock()
	s.cacheGen++
	delete(s.grantCache, shareID)
	s.cacheMu.Unlock()
}

func (s *LocalStore) invalidateShareCaches(shareID string) {
	s.cacheMu.Lock()
	s.cacheGen++
	delete(s.grantCache, shareID)
	delete(s.rulesCache, shareID)
	s.cacheMu.Unlock()
}

func (s *LocalStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *LocalStore) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *LocalStore) InitSchema(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS agent_share_local_grants (
			share_id         TEXT PRIMARY KEY,
			consumer_user_id TEXT NOT NULL,
			consumer_label   TEXT NOT NULL,
			status           TEXT NOT NULL,
			created_at       INTEGER NOT NULL,
			updated_at       INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS agent_share_local_models (
			id                   TEXT PRIMARY KEY,
			share_id             TEXT NOT NULL,
			local_provider_id    TEXT NOT NULL,
			local_model          TEXT NOT NULL,
			exposed_model_id     TEXT NOT NULL,
			is_default           INTEGER NOT NULL DEFAULT 0,
			limit_5h_tokens      INTEGER NOT NULL DEFAULT 0,
			limit_daily_tokens   INTEGER NOT NULL DEFAULT 0,
			limit_monthly_tokens INTEGER NOT NULL DEFAULT 0,
			enabled              INTEGER NOT NULL DEFAULT 1,
			sort_order           INTEGER NOT NULL DEFAULT 0,
			created_at           INTEGER NOT NULL,
			updated_at           INTEGER NOT NULL,
			FOREIGN KEY (share_id) REFERENCES agent_share_local_grants(share_id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_as_local_models_share
			ON agent_share_local_models(share_id, is_default DESC, sort_order ASC)`,
		`CREATE TABLE IF NOT EXISTS agent_share_usage_ledger (
			id                INTEGER PRIMARY KEY AUTOINCREMENT,
			share_id          TEXT NOT NULL,
			model_rule_id     TEXT NOT NULL,
			exposed_model_id  TEXT NOT NULL,
			request_id        TEXT NOT NULL UNIQUE,
			prompt_tokens     INTEGER NOT NULL DEFAULT 0,
			completion_tokens INTEGER NOT NULL DEFAULT 0,
			total_tokens      INTEGER NOT NULL DEFAULT 0,
			estimated         INTEGER NOT NULL DEFAULT 0,
			status            TEXT NOT NULL,
			created_at        INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_as_usage_window
			ON agent_share_usage_ledger(model_rule_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_as_usage_window_cov
			ON agent_share_usage_ledger(model_rule_id, created_at, total_tokens)`,
		`CREATE INDEX IF NOT EXISTS idx_as_usage_share_time
			ON agent_share_usage_ledger(share_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_as_usage_share_cov
			ON agent_share_usage_ledger(share_id, created_at, model_rule_id, total_tokens)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("agentshare local init schema: %w", err)
		}
	}
	return nil
}

func (s *LocalStore) UpsertGrant(ctx context.Context, g LocalGrant) error {
	now := s.currentTime().UnixMilli()
	if g.CreatedAt == 0 {
		g.CreatedAt = now
	}
	g.UpdatedAt = now
	if g.Status == "" {
		g.Status = GrantStatusActive
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO agent_share_local_grants (share_id, consumer_user_id, consumer_label, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(share_id) DO UPDATE SET
			consumer_user_id = excluded.consumer_user_id,
			consumer_label = excluded.consumer_label,
			status = excluded.status,
			updated_at = excluded.updated_at`,
		g.ShareID, g.ConsumerUserID, g.ConsumerLabel, g.Status, g.CreatedAt, g.UpdatedAt,
	)
	if err == nil {
		s.invalidateGrantCache(g.ShareID)
	}
	return err
}

// EnsureGrant upserts g only when the local row does not exist or its fields changed,
// avoiding redundant SQLite write transactions during read-only UI refreshes.
func (s *LocalStore) EnsureGrant(ctx context.Context, g LocalGrant) error {
	if g.Status == "" {
		g.Status = GrantStatusActive
	}
	cur, err := s.GetGrant(ctx, g.ShareID)
	if err != nil {
		return err
	}
	if cur != nil &&
		cur.ConsumerUserID == g.ConsumerUserID &&
		cur.ConsumerLabel == g.ConsumerLabel &&
		cur.Status == g.Status {
		return nil
	}
	return s.UpsertGrant(ctx, g)
}

func (s *LocalStore) SetGrantStatus(ctx context.Context, shareID, status string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE agent_share_local_grants SET status = ?, updated_at = ? WHERE share_id = ?`,
		status, s.currentTime().UnixMilli(), shareID,
	)
	if err == nil {
		s.invalidateGrantCache(shareID)
	}
	return err
}

func (s *LocalStore) DeleteGrant(ctx context.Context, shareID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM agent_share_local_grants WHERE share_id = ?`, shareID)
	if err == nil {
		s.invalidateShareCaches(shareID)
	}
	return err
}

// ListGrantIDs returns all local provider grant IDs stored in SQLite.
func (s *LocalStore) ListGrantIDs(ctx context.Context) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT share_id FROM agent_share_local_grants`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

func (s *LocalStore) GetGrant(ctx context.Context, shareID string) (*LocalGrant, error) {
	s.cacheMu.RLock()
	cached, ok := s.grantCache[shareID]
	gen := s.cacheGen
	s.cacheMu.RUnlock()
	if ok {
		if cached == nil {
			return nil, nil
		}
		cp := *cached
		return &cp, nil
	}
	var g LocalGrant
	err := s.db.QueryRowContext(ctx, `
		SELECT share_id, consumer_user_id, consumer_label, status, created_at, updated_at
		FROM agent_share_local_grants WHERE share_id = ?`, shareID,
	).Scan(&g.ShareID, &g.ConsumerUserID, &g.ConsumerLabel, &g.Status, &g.CreatedAt, &g.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		s.cacheMu.Lock()
		if s.grantCache != nil && s.cacheGen == gen {
			s.grantCache[shareID] = nil
		}
		s.cacheMu.Unlock()
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cp := g
	s.cacheMu.Lock()
	if s.grantCache != nil && s.cacheGen == gen {
		s.grantCache[shareID] = &cp
	}
	s.cacheMu.Unlock()
	return &g, nil
}

func (s *LocalStore) HasActiveGrants(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_share_local_grants WHERE status = ?`, GrantStatusActive).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

func (s *LocalStore) ReplaceGrantModels(ctx context.Context, shareID string, rules []ModelRule) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_share_local_models WHERE share_id = ?`, shareID); err != nil {
		return err
	}
	now := s.currentTime().UnixMilli()
	hasDefault := false
	for _, r := range rules {
		if r.IsDefault && r.Enabled {
			hasDefault = true
			break
		}
	}
	defaultAssigned := false
	for i, r := range rules {
		localProv := strings.TrimSpace(r.LocalProviderID)
		localModel := strings.TrimSpace(r.LocalModel)
		if localProv == "" || localModel == "" {
			continue
		}
		exposed := strings.TrimSpace(r.ExposedModelID)
		if exposed == "" {
			exposed = localModel
		}
		id := strings.TrimSpace(r.ID)
		if id == "" {
			id = fmt.Sprintf("asr_%s_%d_%d", shareID, now, i)
		}
		isDef := 0
		if r.IsDefault && !defaultAssigned {
			isDef = 1
			defaultAssigned = true
		} else if !hasDefault && !defaultAssigned && r.Enabled {
			isDef = 1
			defaultAssigned = true
		}
		en := 0
		if r.Enabled {
			en = 1
		}
		if r.Limit5hTokens < 0 {
			r.Limit5hTokens = 0
		}
		if r.LimitDailyTokens < 0 {
			r.LimitDailyTokens = 0
		}
		if r.LimitMonthlyTokens < 0 {
			r.LimitMonthlyTokens = 0
		}
		createdAt := r.CreatedAt
		if createdAt == 0 {
			createdAt = now
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO agent_share_local_models (
				id, share_id, local_provider_id, local_model, exposed_model_id,
				is_default, limit_5h_tokens, limit_daily_tokens, limit_monthly_tokens,
				enabled, sort_order, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, shareID, localProv, localModel, exposed,
			isDef, r.Limit5hTokens, r.LimitDailyTokens, r.LimitMonthlyTokens,
			en, i, createdAt, now,
		); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.cacheMu.Lock()
	s.cacheGen++
	delete(s.rulesCache, shareID)
	s.cacheMu.Unlock()
	return nil
}

func (s *LocalStore) ListGrantModels(ctx context.Context, shareID string) ([]ModelRule, error) {
	s.cacheMu.RLock()
	if cached, ok := s.rulesCache[shareID]; ok {
		s.cacheMu.RUnlock()
		return append([]ModelRule(nil), cached...), nil
	}
	gen := s.cacheGen
	s.cacheMu.RUnlock()

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, share_id, local_provider_id, local_model, exposed_model_id,
		       is_default, limit_5h_tokens, limit_daily_tokens, limit_monthly_tokens,
		       enabled, sort_order, created_at, updated_at
		FROM agent_share_local_models
		WHERE share_id = ?
		ORDER BY sort_order ASC, created_at ASC`, shareID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ModelRule
	for rows.Next() {
		var r ModelRule
		var isDef, en int
		if err := rows.Scan(
			&r.ID, &r.ShareID, &r.LocalProviderID, &r.LocalModel, &r.ExposedModelID,
			&isDef, &r.Limit5hTokens, &r.LimitDailyTokens, &r.LimitMonthlyTokens,
			&en, &r.SortOrder, &r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		r.IsDefault = isDef != 0
		r.Enabled = en != 0
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.cacheMu.Lock()
	if s.rulesCache != nil && s.cacheGen == gen {
		s.rulesCache[shareID] = append([]ModelRule(nil), out...)
	}
	s.cacheMu.Unlock()
	return out, nil
}

func (s *LocalStore) RecordUsage(ctx context.Context, rec UsageRecord) error {
	if rec.CreatedAt == 0 {
		rec.CreatedAt = s.currentTime().UnixMilli()
	}
	if rec.TotalTokens == 0 && (rec.PromptTokens > 0 || rec.CompletionTokens > 0) {
		rec.TotalTokens = rec.PromptTokens + rec.CompletionTokens
	}
	est := 0
	if rec.Estimated {
		est = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO agent_share_usage_ledger (
			share_id, model_rule_id, exposed_model_id, request_id,
			prompt_tokens, completion_tokens, total_tokens, estimated, status, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ShareID, rec.ModelRuleID, rec.ExposedModelID, rec.RequestID,
		rec.PromptTokens, rec.CompletionTokens, rec.TotalTokens, est, rec.Status, rec.CreatedAt,
	)
	return err
}

// GetRuleUsage returns 5h rolling, natural-day, and natural-month token sums for one ModelRule.
func (s *LocalStore) GetRuleUsage(ctx context.Context, rule ModelRule, reserved int64) (UsageSnapshot, error) {
	now := s.currentTime()
	since5h := now.Add(-5 * time.Hour).UnixMilli()
	loc := now.Location()
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).UnixMilli()
	startOfMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc).UnixMilli()

	var used5h, usedDay, usedMonth int64
	err := s.db.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN created_at >= ? THEN total_tokens ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN created_at >= ? THEN total_tokens ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN created_at >= ? THEN total_tokens ELSE 0 END), 0)
		FROM agent_share_usage_ledger
		WHERE model_rule_id = ? AND created_at >= ?`,
		since5h, startOfDay, startOfMonth, rule.ID, minInt64(since5h, minInt64(startOfDay, startOfMonth)),
	).Scan(&used5h, &usedDay, &usedMonth)
	if err != nil {
		return UsageSnapshot{}, err
	}

	snap := UsageSnapshot{
		ModelRuleID:        rule.ID,
		ExposedModelID:     rule.ExposedModelID,
		Used5hTokens:       used5h,
		UsedDailyTokens:    usedDay,
		UsedMonthlyTokens:  usedMonth,
		Limit5hTokens:      rule.Limit5hTokens,
		LimitDailyTokens:   rule.LimitDailyTokens,
		LimitMonthlyTokens: rule.LimitMonthlyTokens,
	}
	if rule.Limit5hTokens > 0 && used5h+reserved >= rule.Limit5hTokens {
		snap.QuotaExhausted = true
		snap.ExhaustedWindow = "5h"
	} else if rule.LimitDailyTokens > 0 && usedDay+reserved >= rule.LimitDailyTokens {
		snap.QuotaExhausted = true
		snap.ExhaustedWindow = "daily"
	} else if rule.LimitMonthlyTokens > 0 && usedMonth+reserved >= rule.LimitMonthlyTokens {
		snap.QuotaExhausted = true
		snap.ExhaustedWindow = "monthly"
	}
	return snap, nil
}

// GetShareRulesUsage aggregates 5h rolling, natural-day, and natural-month token sums
// for all rules of shareID in a single SQL query (avoiding per-rule N+1 queries).
func (s *LocalStore) GetShareRulesUsage(ctx context.Context, shareID string, rules []ModelRule) ([]UsageSnapshot, error) {
	if len(rules) == 0 {
		return []UsageSnapshot{}, nil
	}
	now := s.currentTime()
	since5h := now.Add(-5 * time.Hour).UnixMilli()
	loc := now.Location()
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).UnixMilli()
	startOfMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc).UnixMilli()
	minSince := minInt64(since5h, minInt64(startOfDay, startOfMonth))

	rows, err := s.db.QueryContext(ctx, `
		SELECT
			model_rule_id,
			COALESCE(SUM(CASE WHEN created_at >= ? THEN total_tokens ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN created_at >= ? THEN total_tokens ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN created_at >= ? THEN total_tokens ELSE 0 END), 0)
		FROM agent_share_usage_ledger
		WHERE share_id = ? AND created_at >= ?
		GROUP BY model_rule_id`,
		since5h, startOfDay, startOfMonth, shareID, minSince,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type agg struct{ u5h, uDay, uMonth int64 }
	byRule := make(map[string]agg, len(rules))
	for rows.Next() {
		var ruleID string
		var a agg
		if err := rows.Scan(&ruleID, &a.u5h, &a.uDay, &a.uMonth); err != nil {
			return nil, err
		}
		byRule[ruleID] = a
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]UsageSnapshot, 0, len(rules))
	for _, rule := range rules {
		a := byRule[rule.ID]
		snap := UsageSnapshot{
			ModelRuleID:        rule.ID,
			ExposedModelID:     rule.ExposedModelID,
			Used5hTokens:       a.u5h,
			UsedDailyTokens:    a.uDay,
			UsedMonthlyTokens:  a.uMonth,
			Limit5hTokens:      rule.Limit5hTokens,
			LimitDailyTokens:   rule.LimitDailyTokens,
			LimitMonthlyTokens: rule.LimitMonthlyTokens,
		}
		if rule.Limit5hTokens > 0 && a.u5h >= rule.Limit5hTokens {
			snap.QuotaExhausted = true
			snap.ExhaustedWindow = "5h"
		} else if rule.LimitDailyTokens > 0 && a.uDay >= rule.LimitDailyTokens {
			snap.QuotaExhausted = true
			snap.ExhaustedWindow = "daily"
		} else if rule.LimitMonthlyTokens > 0 && a.uMonth >= rule.LimitMonthlyTokens {
			snap.QuotaExhausted = true
			snap.ExhaustedWindow = "monthly"
		}
		out = append(out, snap)
	}
	return out, nil
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// PruneOldUsage removes usage ledger records older than retention.
func (s *LocalStore) PruneOldUsage(ctx context.Context, retention time.Duration) error {
	if s == nil || s.db == nil || retention <= 0 {
		return nil
	}
	cutoff := s.currentTime().Add(-retention).UnixMilli()
	_, err := s.db.ExecContext(ctx, `DELETE FROM agent_share_usage_ledger WHERE created_at < ?`, cutoff)
	return err
}

// ListShareUsageLedger returns the most recent request-level usage rows for one share.
func (s *LocalStore) ListShareUsageLedger(ctx context.Context, shareID string, limit int) ([]UsageLedgerEntry, error) {
	items, _, err := s.ListShareUsageLedgerPage(ctx, shareID, 1, limit)
	return items, err
}

// ListShareUsageLedgerPage returns one page of request-level usage rows (newest first)
// together with the total row count for shareID.
func (s *LocalStore) ListShareUsageLedgerPage(ctx context.Context, shareID string, page, pageSize int) ([]UsageLedgerEntry, int, error) {
	if s == nil || s.db == nil {
		return nil, 0, nil
	}
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 50
	} else if pageSize > 500 {
		pageSize = 500
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_share_usage_ledger WHERE share_id = ?`, shareID).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (page - 1) * pageSize
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, share_id, model_rule_id, exposed_model_id, request_id,
		       prompt_tokens, completion_tokens, total_tokens, estimated, status, created_at
		FROM agent_share_usage_ledger
		WHERE share_id = ?
		ORDER BY created_at DESC, id DESC
		LIMIT ? OFFSET ?`, shareID, pageSize, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]UsageLedgerEntry, 0)
	for rows.Next() {
		var e UsageLedgerEntry
		var est int
		if err := rows.Scan(
			&e.ID, &e.ShareID, &e.ModelRuleID, &e.ExposedModelID, &e.RequestID,
			&e.PromptTokens, &e.CompletionTokens, &e.TotalTokens, &est, &e.Status, &e.CreatedAt,
		); err != nil {
			return nil, 0, err
		}
		e.Estimated = est != 0
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// ListAllShareUsageLedger returns all request-level usage rows for one share (newest first) for export.
func (s *LocalStore) ListAllShareUsageLedger(ctx context.Context, shareID string) ([]UsageLedgerEntry, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, share_id, model_rule_id, exposed_model_id, request_id,
		       prompt_tokens, completion_tokens, total_tokens, estimated, status, created_at
		FROM agent_share_usage_ledger
		WHERE share_id = ?
		ORDER BY created_at DESC, id DESC`, shareID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]UsageLedgerEntry, 0)
	for rows.Next() {
		var e UsageLedgerEntry
		var est int
		if err := rows.Scan(
			&e.ID, &e.ShareID, &e.ModelRuleID, &e.ExposedModelID, &e.RequestID,
			&e.PromptTokens, &e.CompletionTokens, &e.TotalTokens, &est, &e.Status, &e.CreatedAt,
		); err != nil {
			return nil, err
		}
		e.Estimated = est != 0
		out = append(out, e)
	}
	return out, rows.Err()
}

// ClearShareUsageLedger removes all usage ledger records for one share.
func (s *LocalStore) ClearShareUsageLedger(ctx context.Context, shareID string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM agent_share_usage_ledger WHERE share_id = ?`, shareID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// UsagePeriodBucket aggregates request-level token usage for one day/week/month/year bucket.
type UsagePeriodBucket struct {
	Bucket           string `json:"bucket"`
	Requests         int64  `json:"requests"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	TotalTokens      int64  `json:"total_tokens"`
}

// GetShareUsageByPeriod aggregates usage ledger rows for shareID by day, week, month, or year.
// Results are returned newest-first, capped to limit buckets (defaults vary by granularity).
func (s *LocalStore) GetShareUsageByPeriod(ctx context.Context, shareID, granularity string, limit int) ([]UsagePeriodBucket, error) {
	if s == nil || s.db == nil {
		return []UsagePeriodBucket{}, nil
	}
	var bucketExpr string
	defaultLimit := 30
	switch strings.ToLower(strings.TrimSpace(granularity)) {
	case "week":
		bucketExpr = `strftime('%Y-W%W', created_at / 1000, 'unixepoch', 'localtime')`
		defaultLimit = 12
	case "month":
		bucketExpr = `strftime('%Y-%m', created_at / 1000, 'unixepoch', 'localtime')`
		defaultLimit = 12
	case "year":
		bucketExpr = `strftime('%Y', created_at / 1000, 'unixepoch', 'localtime')`
		defaultLimit = 5
	default:
		bucketExpr = `strftime('%Y-%m-%d', created_at / 1000, 'unixepoch', 'localtime')`
		defaultLimit = 30
	}
	if limit <= 0 {
		limit = defaultLimit
	} else if limit > 366 {
		limit = 366
	}
	query := `
		SELECT ` + bucketExpr + ` AS bucket,
		       COUNT(*) AS requests,
		       COALESCE(SUM(prompt_tokens), 0),
		       COALESCE(SUM(completion_tokens), 0),
		       COALESCE(SUM(total_tokens), 0)
		FROM agent_share_usage_ledger
		WHERE share_id = ?
		GROUP BY bucket
		ORDER BY bucket DESC
		LIMIT ?`
	rows, err := s.db.QueryContext(ctx, query, shareID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]UsagePeriodBucket, 0)
	for rows.Next() {
		var b UsagePeriodBucket
		if err := rows.Scan(&b.Bucket, &b.Requests, &b.PromptTokens, &b.CompletionTokens, &b.TotalTokens); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
