package hubbus

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// RemoteCollabBot mirrors a guest bot shared from another Hub in collab_remote_bots.
type RemoteCollabBot struct {
	CollabID     string
	HubID        string
	BotID        string
	Name         string
	Alias        string
	Color        string
	Shape        string
	OwnerUserID  string
	OwnerContact string
	Status       string
	UpdatedAt    string
}

// Store manages the Hub-local SQLite tables shared with the corelib/hubbus schema.
type Store struct {
	writeDB *sql.DB
	readDB  *sql.DB

	dedupMu  sync.Mutex
	dedupLRU map[string]time.Time
	dedupMax int
}

// NewStore constructs a Hub-local bus SQLite store.
func NewStore(writeDB, readDB *sql.DB) *Store {
	if readDB == nil {
		readDB = writeDB
	}
	return &Store{
		writeDB:  writeDB,
		readDB:   readDB,
		dedupLRU: map[string]time.Time{},
		dedupMax: 8192,
	}
}

// Migrate creates all Hub-local bus tables and normalized payload subtables.
func (s *Store) Migrate(ctx context.Context) error {
	return cb.RunMigrations(ctx, s.writeDB, cb.HubLocalSchemaStatements())
}

// WriteOutboxTx inserts an outbound envelope and its normalized payload columns inside tx.
func (s *Store) WriteOutboxTx(ctx context.Context, tx *sql.Tx, env cb.BusEnvelope, now time.Time) (bool, error) {
	stamp := now.UTC().Format(time.RFC3339Nano)
	res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO hub_bus_outbox (
		envelope_id, correlation_id, topic, kind, scope_id, ordering_key,
		src_hub_id, src_tenant_id, src_user_id, src_bot_id, src_machine_id,
		dst_hub_id, dst_tenant_id, dst_user_id, dst_bot_id, dst_machine_id,
		reply_to, seq, priority, schema_version, state, attempts,
		next_retry_at, lease_owner, lease_until, expires_at,
		last_error_code, last_error_msg, created_at, updated_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		env.EnvelopeID, env.CorrelationID, string(env.Topic), env.Kind, env.ScopeID, env.OrderingKey,
		env.From.HubID, env.From.TenantID, env.From.UserID, env.From.BotID, env.From.MachineID,
		env.To.HubID, env.To.TenantID, env.To.UserID, env.To.BotID, env.To.MachineID,
		env.ReplyTo, env.Seq, env.Priority, env.SchemaVersion, cb.StatePending, 0,
		stamp, "", "", env.ExpiresAt().Format(time.RFC3339Nano),
		"", "", env.CreatedAt.UTC().Format(time.RFC3339Nano), stamp,
	)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return false, nil
	}
	if err := cb.WriteEnvelopePayloadTx(ctx, tx, env); err != nil {
		return false, err
	}
	return true, nil
}

// EnqueueOutbox writes one envelope to hub_bus_outbox in its own transaction.
func (s *Store) EnqueueOutbox(ctx context.Context, env cb.BusEnvelope, now time.Time) (bool, error) {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	inserted, err := s.WriteOutboxTx(ctx, tx, env, now)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return inserted, nil
}

// FetchPendingOutbox returns up to limit pending outbox envelopes ordered by priority DESC, created_at ASC.
func (s *Store) FetchPendingOutbox(ctx context.Context, limit int, now time.Time) ([]cb.BusEnvelope, error) {
	if limit <= 0 || limit > cb.MaxBatchSize {
		limit = cb.DefaultBatchSize
	}
	nowStamp := now.UTC().Format(time.RFC3339Nano)
	rows, err := s.readDB.QueryContext(ctx, `SELECT
		envelope_id, correlation_id, topic, kind, scope_id, ordering_key,
		src_hub_id, src_tenant_id, src_user_id, src_bot_id, src_machine_id,
		dst_hub_id, dst_tenant_id, dst_user_id, dst_bot_id, dst_machine_id,
		reply_to, seq, priority, schema_version, expires_at, created_at
		FROM hub_bus_outbox
		WHERE state=? AND next_retry_at <= ?
		ORDER BY priority DESC, created_at ASC
		LIMIT ?`, cb.StatePending, nowStamp, limit)
	if err != nil {
		return nil, err
	}
	var out []cb.BusEnvelope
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
		out = append(out, env)
	}
	rows.Close()
	for i := range out {
		p, err := cb.ReadEnvelopePayload(ctx, s.readDB, out[i].EnvelopeID, out[i].Topic, out[i].Kind)
		if err != nil {
			return nil, err
		}
		out[i].Payload = p
	}
	return out, nil
}

// MarkOutboxResults updates outbox rows based on HubCenter's per-envelope /send results.
func (s *Store) MarkOutboxResults(ctx context.Context, results []cb.EnvelopeResult, now time.Time) error {
	if len(results) == 0 {
		return nil
	}
	nowStamp := now.UTC().Format(time.RFC3339Nano)
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, r := range results {
		switch r.Status {
		case "accepted", "duplicate":
			_, err = tx.ExecContext(ctx, `UPDATE hub_bus_outbox SET state=?, updated_at=? WHERE envelope_id=?`,
				cb.StateDelivered, nowStamp, r.EnvelopeID)
		case "denied":
			_, err = tx.ExecContext(ctx, `UPDATE hub_bus_outbox SET state=?, last_error_code=?, last_error_msg=?, updated_at=? WHERE envelope_id=?`,
				cb.StateFailed, r.ErrorCode, r.ErrorMsg, nowStamp, r.EnvelopeID)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MarkOutboxRetry schedules retry backoff for transient HubCenter send failures.
func (s *Store) MarkOutboxRetry(ctx context.Context, ids []string, errMsg string, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	nowStamp := now.UTC().Format(time.RFC3339Nano)
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		var attempts int
		if qerr := tx.QueryRowContext(ctx, `SELECT attempts FROM hub_bus_outbox WHERE envelope_id=?`, id).Scan(&attempts); qerr != nil {
			continue
		}
		attempts++
		if attempts >= cb.DefaultMaxAttempts {
			_, _ = tx.ExecContext(ctx, `UPDATE hub_bus_outbox SET state=?, attempts=?, last_error_msg=?, updated_at=? WHERE envelope_id=?`,
				cb.StateDeadLetter, attempts, errMsg, nowStamp, id)
		} else {
			nextAt := now.UTC().Add(cb.RetryBackoff(attempts)).Format(time.RFC3339Nano)
			_, _ = tx.ExecContext(ctx, `UPDATE hub_bus_outbox SET attempts=?, next_retry_at=?, last_error_msg=?, updated_at=? WHERE envelope_id=?`,
				attempts, nextAt, errMsg, nowStamp, id)
		}
	}
	return tx.Commit()
}

// CheckAndMarkDedup checks the in-memory LRU front cache then SQLite hub_bus_inbox_dedup.
// Returns true if the envelope was already processed (duplicate).
func (s *Store) CheckAndMarkDedup(ctx context.Context, envelopeID string, topic cb.Topic, resultCode string, now time.Time) (bool, error) {
	envelopeID = strings.TrimSpace(envelopeID)
	if envelopeID == "" {
		return false, nil
	}
	s.dedupMu.Lock()
	if _, seen := s.dedupLRU[envelopeID]; seen {
		s.dedupMu.Unlock()
		return true, nil
	}
	s.dedupMu.Unlock()

	stamp := now.UTC().Format(time.RFC3339Nano)
	exp := now.UTC().Add(cb.DeliveredRetention).Format(time.RFC3339Nano)
	res, err := s.writeDB.ExecContext(ctx, `INSERT OR IGNORE INTO hub_bus_inbox_dedup
		(envelope_id, topic, processed_at, result_code, expires_at) VALUES (?,?,?,?,?)`,
		envelopeID, string(topic), stamp, resultCode, exp)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	s.dedupMu.Lock()
	if len(s.dedupLRU) >= s.dedupMax {
		for k := range s.dedupLRU {
			delete(s.dedupLRU, k)
			if len(s.dedupLRU) < s.dedupMax/2 {
				break
			}
		}
	}
	s.dedupLRU[envelopeID] = now
	s.dedupMu.Unlock()
	return affected == 0, nil
}

// DeleteDedup removes an envelope_id from the dedup cache and table so a
// retryable failure can be re-executed when HubCenter redelivers it.
func (s *Store) DeleteDedup(ctx context.Context, envelopeID string) error {
	envelopeID = strings.TrimSpace(envelopeID)
	if envelopeID == "" {
		return nil
	}
	s.dedupMu.Lock()
	delete(s.dedupLRU, envelopeID)
	s.dedupMu.Unlock()
	_, err := s.writeDB.ExecContext(ctx, `DELETE FROM hub_bus_inbox_dedup WHERE envelope_id = ?`, envelopeID)
	return err
}

// ReplaceSnapshot replaces local policy, scope, and member replicas from HubCenter sync-state.
func (s *Store) ReplaceSnapshot(ctx context.Context, policyVer, scopeVer int64, rules []cb.PolicyRule, scopes []cb.ScopeRecord, members []cb.ScopeMember, now time.Time) error {
	stamp := now.UTC().Format(time.RFC3339Nano)
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, _ = tx.ExecContext(ctx, `DELETE FROM hub_bus_policies`)
	for _, r := range rules {
		en, mut := 0, 0
		if r.Enabled {
			en = 1
		}
		if r.RequireMutualTrust {
			mut = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_policies
			(id, src_hub_id, dst_hub_id, topic, enabled, require_mutual_trust, rate_limit_per_min, max_ttl_sec, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?)`,
			r.ID, r.SrcHubID, r.DstHubID, r.Topic, en, mut, r.RateLimitPerMin, r.MaxTTLSec, r.UpdatedAt); err != nil {
			return err
		}
	}
	_, _ = tx.ExecContext(ctx, `DELETE FROM hub_bus_scopes`)
	for _, sc := range scopes {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_scopes
			(scope_id, topic, owner_hub_id, owner_user_id, status, expires_at, updated_at)
			VALUES (?,?,?,?,?,?,?)`,
			sc.ScopeID, string(sc.Topic), sc.OwnerHubID, sc.OwnerUserID, sc.Status, sc.ExpiresAt, sc.UpdatedAt); err != nil {
			return err
		}
	}
	_, _ = tx.ExecContext(ctx, `DELETE FROM hub_bus_scope_members`)
	for _, m := range members {
		if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_scope_members
			(scope_id, hub_id, user_id, bot_id, role, permissions, status, updated_at)
			VALUES (?,?,?,?,?,?,?,?)`,
			m.ScopeID, m.HubID, m.UserID, m.BotID, m.Role, m.Permissions, m.Status, m.UpdatedAt); err != nil {
			return err
		}
	}
	_, _ = tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_meta (key, version, updated_at) VALUES ('policy_version', ?, ?)`, policyVer, stamp)
	_, _ = tx.ExecContext(ctx, `INSERT OR REPLACE INTO hub_bus_meta (key, version, updated_at) VALUES ('scope_version', ?, ?)`, scopeVer, stamp)
	return tx.Commit()
}

// LoadSnapshot reads the local policy/scope/member replica into an immutable RCU snapshot.
func (s *Store) LoadSnapshot(ctx context.Context) (*cb.PolicySnapshot, error) {
	var pVer, sVer int64
	_ = s.readDB.QueryRowContext(ctx, `SELECT version FROM hub_bus_meta WHERE key='policy_version'`).Scan(&pVer)
	_ = s.readDB.QueryRowContext(ctx, `SELECT version FROM hub_bus_meta WHERE key='scope_version'`).Scan(&sVer)

	pRows, err := s.readDB.QueryContext(ctx, `SELECT id, src_hub_id, dst_hub_id, topic, enabled, require_mutual_trust, rate_limit_per_min, max_ttl_sec, updated_at FROM hub_bus_policies`)
	if err != nil {
		return nil, err
	}
	var rules []cb.PolicyRule
	for pRows.Next() {
		var r cb.PolicyRule
		var en, mut int
		if err := pRows.Scan(&r.ID, &r.SrcHubID, &r.DstHubID, &r.Topic, &en, &mut, &r.RateLimitPerMin, &r.MaxTTLSec, &r.UpdatedAt); err == nil {
			r.Enabled = en != 0
			r.RequireMutualTrust = mut != 0
			rules = append(rules, r)
		}
	}
	pRows.Close()

	sRows, err := s.readDB.QueryContext(ctx, `SELECT scope_id, topic, owner_hub_id, owner_user_id, status, expires_at, updated_at FROM hub_bus_scopes`)
	if err != nil {
		return nil, err
	}
	var scopes []cb.ScopeRecord
	for sRows.Next() {
		var sc cb.ScopeRecord
		var topic string
		if err := sRows.Scan(&sc.ScopeID, &topic, &sc.OwnerHubID, &sc.OwnerUserID, &sc.Status, &sc.ExpiresAt, &sc.UpdatedAt); err == nil {
			sc.Topic = cb.Topic(topic)
			scopes = append(scopes, sc)
		}
	}
	sRows.Close()

	mRows, err := s.readDB.QueryContext(ctx, `SELECT scope_id, hub_id, user_id, bot_id, role, permissions, status, updated_at FROM hub_bus_scope_members`)
	if err != nil {
		return nil, err
	}
	var members []cb.ScopeMember
	for mRows.Next() {
		var m cb.ScopeMember
		if err := mRows.Scan(&m.ScopeID, &m.HubID, &m.UserID, &m.BotID, &m.Role, &m.Permissions, &m.Status, &m.UpdatedAt); err == nil {
			members = append(members, m)
		}
	}
	mRows.Close()

	return cb.BuildPolicySnapshot(pVer, sVer, rules, scopes, members), nil
}

// UpsertScope writes a scope and members locally.
func (s *Store) UpsertScope(ctx context.Context, sc cb.ScopeRecord, members []cb.ScopeMember, now time.Time) error {
	stamp := now.UTC().Format(time.RFC3339Nano)
	if sc.UpdatedAt == "" {
		sc.UpdatedAt = stamp
	}
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO hub_bus_scopes
		(scope_id, topic, owner_hub_id, owner_user_id, status, expires_at, updated_at)
		VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(scope_id) DO UPDATE SET status=excluded.status, expires_at=excluded.expires_at, updated_at=excluded.updated_at`,
		sc.ScopeID, string(sc.Topic), sc.OwnerHubID, sc.OwnerUserID, sc.Status, sc.ExpiresAt, sc.UpdatedAt); err != nil {
		return err
	}
	for _, m := range members {
		ms := m.UpdatedAt
		if ms == "" {
			ms = stamp
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO hub_bus_scope_members
			(scope_id, hub_id, user_id, bot_id, role, permissions, status, updated_at)
			VALUES (?,?,?,?,?,?,?,?)
			ON CONFLICT(scope_id, hub_id, user_id, bot_id) DO UPDATE SET role=excluded.role, permissions=excluded.permissions, status=excluded.status, updated_at=excluded.updated_at`,
			sc.ScopeID, m.HubID, m.UserID, m.BotID, m.Role, m.Permissions, m.Status, ms); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertRemoteBot stores a read-only shadow record of a guest bot hosted on another Hub.
func (s *Store) UpsertRemoteBot(ctx context.Context, b RemoteCollabBot, now time.Time) error {
	if b.UpdatedAt == "" {
		b.UpdatedAt = now.UTC().Format(time.RFC3339Nano)
	}
	if b.Status == "" {
		b.Status = "online"
	}
	_, err := s.writeDB.ExecContext(ctx, `INSERT INTO collab_remote_bots
		(collab_id, hub_id, bot_id, name, alias, color, shape, owner_user_id, owner_contact, status, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(collab_id, hub_id, bot_id) DO UPDATE SET
			name=excluded.name, alias=excluded.alias, color=excluded.color, shape=excluded.shape,
			owner_user_id=excluded.owner_user_id, owner_contact=excluded.owner_contact, status=excluded.status, updated_at=excluded.updated_at`,
		b.CollabID, b.HubID, b.BotID, b.Name, b.Alias, b.Color, b.Shape, b.OwnerUserID, b.OwnerContact, b.Status, b.UpdatedAt)
	return err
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

// ListRemoteBots returns mirrored remote collab bots (filtered by collabID if non-empty).
func (s *Store) ListRemoteBots(ctx context.Context, collabID string) ([]RemoteCollabBot, error) {
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(collabID) != "" {
		rows, err = s.readDB.QueryContext(ctx, `SELECT collab_id, hub_id, bot_id, name, alias, color, shape, owner_user_id, owner_contact, status, updated_at FROM collab_remote_bots WHERE collab_id=?`, strings.TrimSpace(collabID))
	} else {
		rows, err = s.readDB.QueryContext(ctx, `SELECT collab_id, hub_id, bot_id, name, alias, color, shape, owner_user_id, owner_contact, status, updated_at FROM collab_remote_bots`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RemoteCollabBot
	for rows.Next() {
		var b RemoteCollabBot
		if err := rows.Scan(&b.CollabID, &b.HubID, &b.BotID, &b.Name, &b.Alias, &b.Color, &b.Shape, &b.OwnerUserID, &b.OwnerContact, &b.Status, &b.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// SyncRemoteBots replaces the mirrored shared bot set for (collabID, hubID),
// removing any bot no longer present in bots when prune is true.
func (s *Store) SyncRemoteBots(ctx context.Context, collabID, hubID string, bots []RemoteCollabBot, prune bool, now time.Time) error {
	collabID = strings.TrimSpace(collabID)
	hubID = strings.TrimSpace(hubID)
	if collabID == "" || hubID == "" {
		return nil
	}
	stamp := now.UTC().Format(time.RFC3339Nano)
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	keep := make(map[string]bool, len(bots))
	for _, b := range bots {
		if strings.TrimSpace(b.BotID) == "" {
			continue
		}
		if b.UpdatedAt == "" {
			b.UpdatedAt = stamp
		}
		if b.Status == "" {
			b.Status = "online"
		}
		keep[strings.TrimSpace(b.BotID)] = true
		if _, err := tx.ExecContext(ctx, `INSERT INTO collab_remote_bots
			(collab_id, hub_id, bot_id, name, alias, color, shape, owner_user_id, owner_contact, status, updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(collab_id, hub_id, bot_id) DO UPDATE SET
				name=excluded.name, alias=excluded.alias, color=excluded.color, shape=excluded.shape,
				owner_user_id=excluded.owner_user_id, owner_contact=excluded.owner_contact, status=excluded.status, updated_at=excluded.updated_at`,
			collabID, hubID, strings.TrimSpace(b.BotID), b.Name, b.Alias, b.Color, b.Shape, b.OwnerUserID, b.OwnerContact, b.Status, b.UpdatedAt); err != nil {
			return err
		}
	}
	if prune {
		rows, err := tx.QueryContext(ctx, `SELECT bot_id FROM collab_remote_bots WHERE collab_id=? AND hub_id=?`, collabID, hubID)
		if err != nil {
			return err
		}
		var stale []string
		for rows.Next() {
			var bid string
			if serr := rows.Scan(&bid); serr == nil && !keep[strings.TrimSpace(bid)] {
				stale = append(stale, bid)
			}
		}
		_ = rows.Close()
		for _, bid := range stale {
			if _, err := tx.ExecContext(ctx, `DELETE FROM collab_remote_bots WHERE collab_id=? AND hub_id=? AND bot_id=?`, collabID, hubID, bid); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// GetRemoteBot retrieves a remote collab bot shadow record.
func (s *Store) GetRemoteBot(ctx context.Context, collabID, hubID, botID string) (RemoteCollabBot, bool, error) {
	var b RemoteCollabBot
	err := s.readDB.QueryRowContext(ctx, `SELECT collab_id, hub_id, bot_id, name, alias, color, shape, owner_user_id, owner_contact, status, updated_at
		FROM collab_remote_bots WHERE collab_id=? AND hub_id=? AND bot_id=?`, collabID, hubID, botID).
		Scan(&b.CollabID, &b.HubID, &b.BotID, &b.Name, &b.Alias, &b.Color, &b.Shape, &b.OwnerUserID, &b.OwnerContact, &b.Status, &b.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return RemoteCollabBot{}, false, nil
	}
	if err != nil {
		return RemoteCollabBot{}, false, err
	}
	return b, true, nil
}

// CleanupExpiredBatch removes up to MaxCleanupBatchRows terminal outbox and expired dedup rows.
func (s *Store) CleanupExpiredBatch(ctx context.Context, now time.Time) (int64, error) {
	delCutoff := now.UTC().Add(-cb.DeliveredRetention).Format(time.RFC3339Nano)
	termCutoff := now.UTC().Add(-cb.TerminalRetention).Format(time.RFC3339Nano)
	nowStamp := now.UTC().Format(time.RFC3339Nano)

	res1, err := s.writeDB.ExecContext(ctx, `DELETE FROM hub_bus_outbox WHERE envelope_id IN (
		SELECT envelope_id FROM hub_bus_outbox
		WHERE (state=? AND updated_at < ?) OR (state IN (?,?,?) AND updated_at < ?)
		LIMIT ?
	)`, cb.StateDelivered, delCutoff, cb.StateFailed, cb.StateExpired, cb.StateDeadLetter, termCutoff, cb.MaxCleanupBatchRows)
	if err != nil {
		return 0, err
	}
	n1, _ := res1.RowsAffected()

	res2, err := s.writeDB.ExecContext(ctx, `DELETE FROM hub_bus_inbox_dedup WHERE envelope_id IN (
		SELECT envelope_id FROM hub_bus_inbox_dedup WHERE expires_at < ? LIMIT ?
	)`, nowStamp, cb.MaxCleanupBatchRows)
	if err != nil {
		return n1, err
	}
	n2, _ := res2.RowsAffected()
	return n1 + n2, nil
}
