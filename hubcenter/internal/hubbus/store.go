package hubbus

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

const (
	metaPolicyVersion = "policy_version"
	metaScopeVersion  = "scope_version"
)

// AuditEntry is one row of hub_bus_audit_log.
type AuditEntry struct {
	ID         string `json:"id"`
	EnvelopeID string `json:"envelope_id"`
	Topic      string `json:"topic"`
	Kind       string `json:"kind"`
	ScopeID    string `json:"scope_id,omitempty"`
	SrcHubID   string `json:"src_hub_id"`
	SrcUserID  string `json:"src_user_id,omitempty"`
	DstHubID   string `json:"dst_hub_id"`
	DstUserID  string `json:"dst_user_id,omitempty"`
	Decision   string `json:"decision"`
	ErrorCode  string `json:"error_code,omitempty"`
	CreatedAt  string `json:"created_at"`
}

// Store persists HubCenter's message bus state in normalized SQLite tables.
type Store struct {
	writeDB *sql.DB
	readDB  *sql.DB
}

// NewStore creates a Store backed by writeDB and readDB (readDB defaults to writeDB).
func NewStore(writeDB, readDB *sql.DB) *Store {
	if readDB == nil {
		readDB = writeDB
	}
	return &Store{writeDB: writeDB, readDB: readDB}
}

// Migrate creates all HubCenter bus tables and indexes.
func (s *Store) Migrate(ctx context.Context) error {
	return cb.RunMigrations(ctx, s.writeDB, cb.CommonSchemaStatements("hub_bus_queue"))
}

// LoadSnapshotData loads all policies, scopes, members, and versions in one pass
// and returns both the immutable RCU snapshot and the raw row slices.
func (s *Store) LoadSnapshotData(ctx context.Context) (*cb.PolicySnapshot, []cb.PolicyRule, []cb.ScopeRecord, []cb.ScopeMember, error) {
	var pVer, sVer int64
	_ = s.readDB.QueryRowContext(ctx, `SELECT version FROM hub_bus_meta WHERE key=?`, metaPolicyVersion).Scan(&pVer)
	_ = s.readDB.QueryRowContext(ctx, `SELECT version FROM hub_bus_meta WHERE key=?`, metaScopeVersion).Scan(&sVer)

	rules, err := s.ListPolicies(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	scopes, err := s.ListScopes(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	members, err := s.ListScopeMembers(ctx, "")
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return cb.BuildPolicySnapshot(pVer, sVer, rules, scopes, members), rules, scopes, members, nil
}

// LoadSnapshot loads all policies, scopes, members, and versions into an immutable RCU snapshot.
func (s *Store) LoadSnapshot(ctx context.Context) (*cb.PolicySnapshot, error) {
	snap, _, _, _, err := s.LoadSnapshotData(ctx)
	return snap, err
}

// DefaultWildcardTopics lists the standard business topics enabled by default
// via wildcard (* -> *) hub_bus_policies when no explicit rule exists.
// Unknown or future topics remain fail-closed.
var DefaultWildcardTopics = []cb.Topic{
	cb.TopicCollab,
	cb.TopicDocGroup,
	cb.TopicRemoteControl,
	cb.TopicAgentShare,
	cb.TopicAssetShare,
	cb.TopicAuthz,
	cb.TopicNotify,
	cb.TopicFile,
}

// SeedDefaultPolicies idempotently inserts missing (*, *, topic) allow rules
// for standard business topics without overwriting existing operator rules.
// It bumps policy_version only if at least one rule was inserted.
func (s *Store) SeedDefaultPolicies(ctx context.Context, now time.Time) (int, error) {
	stamp := now.UTC().Format(time.RFC3339Nano)
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	inserted := 0
	for _, topic := range DefaultWildcardTopics {
		id := "pol_default_" + string(topic)
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO hub_bus_policies
			(id, src_hub_id, dst_hub_id, topic, enabled, require_mutual_trust, rate_limit_per_min, max_ttl_sec, updated_at)
			VALUES (?, '*', '*', ?, 1, 0, 120, 86400, ?)`,
			id, string(topic), stamp)
		if err != nil {
			return 0, err
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			inserted++
		}
	}
	if inserted > 0 {
		if _, err := cb.BumpMetaVersionTx(ctx, tx, metaPolicyVersion, now); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

// UpsertPolicy inserts or updates a policy rule and bumps policy_version.
func (s *Store) UpsertPolicy(ctx context.Context, rule cb.PolicyRule, now time.Time) (int64, error) {
	if strings.TrimSpace(rule.ID) == "" {
		rule.ID = cb.NewID("pol_")
	}
	rule.SrcHubID = strings.TrimSpace(rule.SrcHubID)
	rule.DstHubID = strings.TrimSpace(rule.DstHubID)
	rule.Topic = strings.TrimSpace(rule.Topic)
	if rule.SrcHubID == "" || rule.DstHubID == "" || rule.Topic == "" {
		return 0, cb.NewBusError(cb.ErrCodeInvalidInput, "src_hub_id, dst_hub_id and topic are required")
	}
	if rule.RateLimitPerMin <= 0 {
		rule.RateLimitPerMin = 120
	}
	if rule.MaxTTLSec <= 0 {
		rule.MaxTTLSec = 86400
	}
	stamp := now.UTC().Format(time.RFC3339Nano)
	enabled := 0
	if rule.Enabled {
		enabled = 1
	}
	mutual := 0
	if rule.RequireMutualTrust {
		mutual = 1
	}
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO hub_bus_policies
		(id, src_hub_id, dst_hub_id, topic, enabled, require_mutual_trust, rate_limit_per_min, max_ttl_sec, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(src_hub_id, dst_hub_id, topic) DO UPDATE SET
			enabled=excluded.enabled,
			require_mutual_trust=excluded.require_mutual_trust,
			rate_limit_per_min=excluded.rate_limit_per_min,
			max_ttl_sec=excluded.max_ttl_sec,
			updated_at=excluded.updated_at`,
		rule.ID, rule.SrcHubID, rule.DstHubID, rule.Topic, enabled, mutual, rule.RateLimitPerMin, rule.MaxTTLSec, stamp); err != nil {
		return 0, err
	}
	ver, err := cb.BumpMetaVersionTx(ctx, tx, metaPolicyVersion, now)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return ver, nil
}

// ListPolicies returns all policy rules.
func (s *Store) ListPolicies(ctx context.Context) ([]cb.PolicyRule, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, src_hub_id, dst_hub_id, topic, enabled, require_mutual_trust, rate_limit_per_min, max_ttl_sec, updated_at FROM hub_bus_policies`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cb.PolicyRule
	for rows.Next() {
		var r cb.PolicyRule
		var enabled, mutual int
		if err := rows.Scan(&r.ID, &r.SrcHubID, &r.DstHubID, &r.Topic, &enabled, &mutual, &r.RateLimitPerMin, &r.MaxTTLSec, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Enabled = enabled != 0
		r.RequireMutualTrust = mutual != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpsertScope writes a scope record and optional members, bumping scope_version.
func (s *Store) UpsertScope(ctx context.Context, sc cb.ScopeRecord, members []cb.ScopeMember, now time.Time) (int64, error) {
	stamp := now.UTC().Format(time.RFC3339Nano)
	if sc.UpdatedAt == "" {
		sc.UpdatedAt = stamp
	}
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO hub_bus_scopes
		(scope_id, topic, owner_hub_id, owner_user_id, status, expires_at, updated_at)
		VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(scope_id) DO UPDATE SET
			status=excluded.status,
			expires_at=excluded.expires_at,
			updated_at=excluded.updated_at`,
		sc.ScopeID, string(sc.Topic), sc.OwnerHubID, sc.OwnerUserID, sc.Status, sc.ExpiresAt, sc.UpdatedAt); err != nil {
		return 0, err
	}
	for _, m := range members {
		mStamp := m.UpdatedAt
		if mStamp == "" {
			mStamp = stamp
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO hub_bus_scope_members
			(scope_id, hub_id, user_id, bot_id, role, permissions, status, updated_at)
			VALUES (?,?,?,?,?,?,?,?)
			ON CONFLICT(scope_id, hub_id, user_id, bot_id) DO UPDATE SET
				role=excluded.role,
				permissions=excluded.permissions,
				status=excluded.status,
				updated_at=excluded.updated_at`,
			sc.ScopeID, m.HubID, m.UserID, m.BotID, m.Role, m.Permissions, m.Status, mStamp); err != nil {
			return 0, err
		}
	}
	ver, err := cb.BumpMetaVersionTx(ctx, tx, metaScopeVersion, now)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return ver, nil
}

// ListScopes returns all scope records.
func (s *Store) ListScopes(ctx context.Context) ([]cb.ScopeRecord, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT scope_id, topic, owner_hub_id, owner_user_id, status, expires_at, updated_at FROM hub_bus_scopes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cb.ScopeRecord
	for rows.Next() {
		var sc cb.ScopeRecord
		var topic string
		if err := rows.Scan(&sc.ScopeID, &topic, &sc.OwnerHubID, &sc.OwnerUserID, &sc.Status, &sc.ExpiresAt, &sc.UpdatedAt); err != nil {
			return nil, err
		}
		sc.Topic = cb.Topic(topic)
		out = append(out, sc)
	}
	return out, rows.Err()
}

// ListScopeMembers returns scope members (filtered by scopeID if non-empty).
func (s *Store) ListScopeMembers(ctx context.Context, scopeID string) ([]cb.ScopeMember, error) {
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(scopeID) != "" {
		rows, err = s.readDB.QueryContext(ctx, `SELECT scope_id, hub_id, user_id, bot_id, role, permissions, status, updated_at FROM hub_bus_scope_members WHERE scope_id=?`, strings.TrimSpace(scopeID))
	} else {
		rows, err = s.readDB.QueryContext(ctx, `SELECT scope_id, hub_id, user_id, bot_id, role, permissions, status, updated_at FROM hub_bus_scope_members`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cb.ScopeMember
	for rows.Next() {
		var m cb.ScopeMember
		if err := rows.Scan(&m.ScopeID, &m.HubID, &m.UserID, &m.BotID, &m.Role, &m.Permissions, &m.Status, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// EnqueueBatch inserts accepted envelopes and their normalized payload rows in a single transaction.
// Returns per-envelope accepted/duplicate status (idempotent on envelope_id).
func (s *Store) EnqueueBatch(ctx context.Context, envs []cb.BusEnvelope, now time.Time) (map[string]string, error) {
	results := make(map[string]string, len(envs))
	if len(envs) == 0 {
		return results, nil
	}
	stamp := now.UTC().Format(time.RFC3339Nano)
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO hub_bus_queue (
		envelope_id, correlation_id, topic, kind, scope_id, ordering_key,
		src_hub_id, src_tenant_id, src_user_id, src_bot_id, src_machine_id,
		dst_hub_id, dst_tenant_id, dst_user_id, dst_bot_id, dst_machine_id,
		reply_to, seq, priority, schema_version, state, attempts,
		next_retry_at, lease_owner, lease_until, expires_at,
		last_error_code, last_error_msg, created_at, updated_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()

	for _, env := range envs {
		res, err := stmt.ExecContext(ctx,
			env.EnvelopeID, env.CorrelationID, string(env.Topic), env.Kind, env.ScopeID, env.OrderingKey,
			env.From.HubID, env.From.TenantID, env.From.UserID, env.From.BotID, env.From.MachineID,
			env.To.HubID, env.To.TenantID, env.To.UserID, env.To.BotID, env.To.MachineID,
			env.ReplyTo, env.Seq, env.Priority, env.SchemaVersion, cb.StatePending, 0,
			stamp, "", "", env.ExpiresAt().Format(time.RFC3339Nano),
			"", "", env.CreatedAt.UTC().Format(time.RFC3339Nano), stamp,
		)
		if err != nil {
			return nil, err
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			results[env.EnvelopeID] = "duplicate"
			continue
		}
		if err := cb.WriteEnvelopePayloadTx(ctx, tx, env); err != nil {
			return nil, err
		}
		results[env.EnvelopeID] = "accepted"
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return results, nil
}

// PullBatch atomically leases up to limit deliverable envelopes for dstHubID,
// enforcing strict per-(dst_hub_id, ordering_key) head-of-line ordering.
func (s *Store) PullBatch(ctx context.Context, dstHubID, leaseOwner string, limit int, leaseDur time.Duration, now time.Time) ([]cb.BusEnvelope, error) {
	if limit <= 0 || limit > cb.MaxBatchSize {
		limit = cb.DefaultBatchSize
	}
	nowStamp := now.UTC().Format(time.RFC3339Nano)
	leaseUntil := now.UTC().Add(leaseDur).Format(time.RFC3339Nano)

	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Reclaim expired leases first for this hub.
	_, _ = tx.ExecContext(ctx, `UPDATE hub_bus_queue
		SET state=?, lease_owner='', lease_until='', updated_at=?
		WHERE dst_hub_id=? AND state=? AND lease_until <> '' AND lease_until < ?`,
		cb.StatePending, nowStamp, dstHubID, cb.StateInflight, nowStamp)

	// Find ordering keys currently inflight for this destination hub.
	blockedKeys := map[string]bool{}
	bRows, err := tx.QueryContext(ctx, `SELECT DISTINCT ordering_key FROM hub_bus_queue WHERE dst_hub_id=? AND state=? AND ordering_key <> ''`, dstHubID, cb.StateInflight)
	if err != nil {
		return nil, err
	}
	for bRows.Next() {
		var k string
		if serr := bRows.Scan(&k); serr == nil && k != "" {
			blockedKeys[k] = true
		}
	}
	bRows.Close()

	// Select candidate pending envelopes ordered by priority DESC, created_at ASC.
	rows, err := tx.QueryContext(ctx, `SELECT
		envelope_id, correlation_id, topic, kind, scope_id, ordering_key,
		src_hub_id, src_tenant_id, src_user_id, src_bot_id, src_machine_id,
		dst_hub_id, dst_tenant_id, dst_user_id, dst_bot_id, dst_machine_id,
		reply_to, seq, priority, schema_version, expires_at, created_at
		FROM hub_bus_queue
		WHERE dst_hub_id=? AND state=? AND next_retry_at <= ?
		ORDER BY priority DESC, created_at ASC
		LIMIT ?`, dstHubID, cb.StatePending, nowStamp, limit*4)
	if err != nil {
		return nil, err
	}
	var picked []cb.BusEnvelope
	var expiredIDs []string
	pickedKeys := map[string]bool{}
	for rows.Next() {
		var env cb.BusEnvelope
		var topic, expRaw, crRaw string
		if err := rows.Scan(
			&env.EnvelopeID, &env.CorrelationID, &topic, &env.Kind, &env.ScopeID, &env.OrderingKey,
			&env.From.HubID, &env.From.TenantID, &env.From.UserID, &env.From.BotID, &env.From.MachineID,
			&env.To.HubID, &env.To.TenantID, &env.To.UserID, &env.To.BotID, &env.To.MachineID,
			&env.ReplyTo, &env.Seq, &env.Priority, &env.SchemaVersion, &expRaw, &crRaw,
		); err != nil {
			rows.Close()
			return nil, err
		}
		env.Topic = cb.Topic(topic)
		if t, perr := time.Parse(time.RFC3339Nano, crRaw); perr == nil {
			env.CreatedAt = t.UTC()
		}
		if expRaw != "" && expRaw <= nowStamp {
			expiredIDs = append(expiredIDs, env.EnvelopeID)
			continue
		}
		if env.OrderingKey != "" {
			if blockedKeys[env.OrderingKey] || pickedKeys[env.OrderingKey] {
				continue
			}
			pickedKeys[env.OrderingKey] = true
		}
		picked = append(picked, env)
		if len(picked) >= limit {
			break
		}
	}
	rows.Close()

	for _, id := range expiredIDs {
		_, _ = tx.ExecContext(ctx, `UPDATE hub_bus_queue SET state=?, updated_at=?, last_error_code=? WHERE envelope_id=? AND state=?`,
			cb.StateExpired, nowStamp, cb.ErrCodeTTLExpired, id, cb.StatePending)
	}

	var leased []cb.BusEnvelope
	for _, env := range picked {
		res, err := tx.ExecContext(ctx, `UPDATE hub_bus_queue
			SET state=?, lease_owner=?, lease_until=?, attempts=attempts+1, updated_at=?
			WHERE envelope_id=? AND state=?`,
			cb.StateInflight, leaseOwner, leaseUntil, nowStamp, env.EnvelopeID, cb.StatePending)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			leased = append(leased, env)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	for i := range leased {
		p, err := cb.ReadEnvelopePayload(ctx, s.readDB, leased[i].EnvelopeID, leased[i].Topic, leased[i].Kind)
		if err != nil {
			return nil, err
		}
		leased[i].Payload = p
	}
	return leased, nil
}

// FailedMeta describes a queue item that transitioned to a terminal failure state.
type FailedMeta struct {
	EnvelopeID string
	Topic      cb.Topic
	Kind       string
	ScopeID    string
	SrcHubID   string
	SrcUserID  string
	State      string
	ErrorCode  string
	ErrorMsg   string
}

// AckBatch processes consumer acknowledgements and returns any terminal failures
// so the caller can emit bus.delivery_failed back to the source Hub.
func (s *Store) AckBatch(ctx context.Context, dstHubID string, acks []cb.AckItem, now time.Time) ([]FailedMeta, error) {
	if len(acks) == 0 {
		return nil, nil
	}
	nowStamp := now.UTC().Format(time.RFC3339Nano)
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var terminal []FailedMeta
	for _, ack := range acks {
		var topic, kind, scopeID, srcHub, srcUser string
		var attempts int
		err := tx.QueryRowContext(ctx, `SELECT topic, kind, scope_id, src_hub_id, src_user_id, attempts
			FROM hub_bus_queue WHERE envelope_id=? AND dst_hub_id=?`, ack.EnvelopeID, dstHubID).
			Scan(&topic, &kind, &scopeID, &srcHub, &srcUser, &attempts)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		switch ack.Status {
		case "delivered":
			_, err = tx.ExecContext(ctx, `UPDATE hub_bus_queue SET state=?, lease_owner='', lease_until='', updated_at=? WHERE envelope_id=?`,
				cb.StateDelivered, nowStamp, ack.EnvelopeID)
		case "retryable":
			if attempts >= cb.DefaultMaxAttempts {
				_, err = tx.ExecContext(ctx, `UPDATE hub_bus_queue SET state=?, lease_owner='', lease_until='', last_error_code=?, last_error_msg=?, updated_at=? WHERE envelope_id=?`,
					cb.StateDeadLetter, ack.ErrorCode, ack.ErrorMsg, nowStamp, ack.EnvelopeID)
				if err == nil && srcHub != "" && srcHub != cb.HubCenterID && cb.Topic(topic) != cb.TopicBusSystem {
					terminal = append(terminal, FailedMeta{
						EnvelopeID: ack.EnvelopeID, Topic: cb.Topic(topic), Kind: kind, ScopeID: scopeID,
						SrcHubID: srcHub, SrcUserID: srcUser, State: cb.StateDeadLetter,
						ErrorCode: ack.ErrorCode, ErrorMsg: ack.ErrorMsg,
					})
				}
			} else {
				nextAt := now.UTC().Add(cb.RetryBackoff(attempts)).Format(time.RFC3339Nano)
				_, err = tx.ExecContext(ctx, `UPDATE hub_bus_queue SET state=?, lease_owner='', lease_until='', next_retry_at=?, last_error_code=?, last_error_msg=?, updated_at=? WHERE envelope_id=?`,
					cb.StatePending, nextAt, ack.ErrorCode, ack.ErrorMsg, nowStamp, ack.EnvelopeID)
			}
		case "rejected":
			_, err = tx.ExecContext(ctx, `UPDATE hub_bus_queue SET state=?, lease_owner='', lease_until='', last_error_code=?, last_error_msg=?, updated_at=? WHERE envelope_id=?`,
				cb.StateFailed, ack.ErrorCode, ack.ErrorMsg, nowStamp, ack.EnvelopeID)
			if err == nil && srcHub != "" && srcHub != cb.HubCenterID && cb.Topic(topic) != cb.TopicBusSystem {
				terminal = append(terminal, FailedMeta{
					EnvelopeID: ack.EnvelopeID, Topic: cb.Topic(topic), Kind: kind, ScopeID: scopeID,
					SrcHubID: srcHub, SrcUserID: srcUser, State: cb.StateFailed,
					ErrorCode: ack.ErrorCode, ErrorMsg: ack.ErrorMsg,
				})
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return terminal, nil
}

// RecordAudit writes one row to hub_bus_audit_log.
func (s *Store) RecordAudit(ctx context.Context, env cb.BusEnvelope, decision, errCode string, now time.Time) {
	id := cb.NewID("aud_")
	stamp := now.UTC().Format(time.RFC3339Nano)
	_, _ = s.writeDB.ExecContext(ctx, `INSERT INTO hub_bus_audit_log
		(id, envelope_id, topic, kind, scope_id, src_hub_id, src_user_id, dst_hub_id, dst_user_id, decision, error_code, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, env.EnvelopeID, string(env.Topic), env.Kind, env.ScopeID,
		env.From.HubID, env.From.UserID, env.To.HubID, env.To.UserID,
		decision, errCode, stamp)
}

// ListAudit returns the most recent audit entries up to limit.
func (s *Store) ListAudit(ctx context.Context, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.readDB.QueryContext(ctx, `SELECT id, envelope_id, topic, kind, scope_id, src_hub_id, src_user_id, dst_hub_id, dst_user_id, decision, error_code, created_at
		FROM hub_bus_audit_log ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var a AuditEntry
		if err := rows.Scan(&a.ID, &a.EnvelopeID, &a.Topic, &a.Kind, &a.ScopeID, &a.SrcHubID, &a.SrcUserID, &a.DstHubID, &a.DstUserID, &a.Decision, &a.ErrorCode, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ResolveDirectory queries the existing hub_user_links table (no duplicate directory table).
func (s *Store) ResolveDirectory(ctx context.Context, contact string) ([]cb.DirectoryCandidate, error) {
	contact = strings.TrimSpace(strings.ToLower(contact))
	if contact == "" {
		return nil, nil
	}
	rows, err := s.readDB.QueryContext(ctx, `SELECT hub_id, COALESCE(tenant_id, ''), email FROM hub_user_links WHERE LOWER(email) = ? ORDER BY is_default DESC, hub_id ASC`, contact)
	if err != nil {
		return nil, fmt.Errorf("resolve directory: %w", err)
	}
	defer rows.Close()
	var out []cb.DirectoryCandidate
	for rows.Next() {
		var hubID, tenantID, email string
		if err := rows.Scan(&hubID, &tenantID, &email); err != nil {
			return nil, err
		}
		out = append(out, cb.DirectoryCandidate{
			Address: cb.BusAddress{
				HubID:    hubID,
				TenantID: tenantID,
				UserID:   email,
			},
			DisplayName: email,
		})
	}
	return out, rows.Err()
}

// CleanupExpiredBatch removes up to MaxCleanupBatchRows terminal rows older than retention.
func (s *Store) CleanupExpiredBatch(ctx context.Context, now time.Time) (int64, error) {
	delCutoff := now.UTC().Add(-cb.DeliveredRetention).Format(time.RFC3339Nano)
	termCutoff := now.UTC().Add(-cb.TerminalRetention).Format(time.RFC3339Nano)
	res, err := s.writeDB.ExecContext(ctx, `DELETE FROM hub_bus_queue WHERE envelope_id IN (
		SELECT envelope_id FROM hub_bus_queue
		WHERE (state=? AND updated_at < ?) OR (state IN (?,?,?) AND updated_at < ?)
		LIMIT ?
	)`, cb.StateDelivered, delCutoff, cb.StateFailed, cb.StateExpired, cb.StateDeadLetter, termCutoff, cb.MaxCleanupBatchRows)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
