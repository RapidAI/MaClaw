package desktopd

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	_ "modernc.org/sqlite"
)

// MRDPStore persists authoritative MRDP/2 leases, sessions, audit events, and
// Wayland Portal restore tokens in normalized SQLite tables (zero JSON storage).
type MRDPStore struct {
	db *sql.DB
}

const mrdpSchemaSQL = `
CREATE TABLE IF NOT EXISTS mrdp_leases (
    tenant_id         TEXT NOT NULL,
    user_id           TEXT NOT NULL,
    bot_key           TEXT NOT NULL,
    state             TEXT NOT NULL,
    holder_role       TEXT NOT NULL,
    holder_id         TEXT NOT NULL,
    display_epoch     INTEGER NOT NULL DEFAULT 1,
    updated_at_ms     INTEGER NOT NULL,
    expires_at_ms     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant_id, user_id, bot_key)
);

CREATE TABLE IF NOT EXISTS mrdp_sessions (
    session_id        TEXT PRIMARY KEY,
    tenant_id         TEXT NOT NULL,
    user_id           TEXT NOT NULL,
    display_id        TEXT NOT NULL,
    client_role       TEXT NOT NULL,
    transport_layer   TEXT NOT NULL,
    video_codec       TEXT NOT NULL,
    width             INTEGER NOT NULL,
    height            INTEGER NOT NULL,
    started_at_ms     INTEGER NOT NULL,
    ended_at_ms       INTEGER NOT NULL DEFAULT 0,
    end_reason_code   TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS mrdp_lease_events (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    tenant_id         TEXT NOT NULL,
    user_id           TEXT NOT NULL,
    bot_key           TEXT NOT NULL,
    from_state        TEXT NOT NULL,
    to_state          TEXT NOT NULL,
    actor_role        TEXT NOT NULL,
    actor_id          TEXT NOT NULL,
    reason_code       TEXT NOT NULL,
    occurred_at_ms    INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_mrdp_sessions_user ON mrdp_sessions(tenant_id, user_id, started_at_ms);
CREATE INDEX IF NOT EXISTS idx_mrdp_lease_events_key ON mrdp_lease_events(tenant_id, user_id, bot_key, occurred_at_ms);

CREATE TABLE IF NOT EXISTS mrdp_portal_tokens (
    user_uid          INTEGER NOT NULL,
    desktop_env       TEXT NOT NULL,
    restore_token     TEXT NOT NULL,
    updated_at_ms     INTEGER NOT NULL,
    PRIMARY KEY (user_uid, desktop_env)
);
`

// OpenMRDPStore opens (or initializes) the SQLite database at path.
func OpenMRDPStore(path string) (*MRDPStore, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open mrdp sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(mrdpSchemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init mrdp schema: %w", err)
	}
	return &MRDPStore{db: db}, nil
}

// Close closes the underlying SQLite database handle.
func (s *MRDPStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// UpsertLease writes the authoritative lease record and appends an audit event
// atomically in a single transaction.
func (s *MRDPStore) UpsertLease(ctx context.Context, rec mrdp.LeaseRecord, ev mrdp.LeaseTransitionEvent) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
INSERT INTO mrdp_leases (tenant_id, user_id, bot_key, state, holder_role, holder_id, display_epoch, updated_at_ms, expires_at_ms)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(tenant_id, user_id, bot_key) DO UPDATE SET
    state=excluded.state,
    holder_role=excluded.holder_role,
    holder_id=excluded.holder_id,
    display_epoch=excluded.display_epoch,
    updated_at_ms=excluded.updated_at_ms,
    expires_at_ms=excluded.expires_at_ms`,
		rec.TenantID, rec.UserID, rec.BotKey, rec.State, rec.HolderRole, rec.HolderID, rec.DisplayEpoch, rec.UpdatedAtMS, rec.ExpiresAtMS)
	if err != nil {
		return err
	}

	_, err = tx.ExecContext(ctx, `
INSERT INTO mrdp_lease_events (tenant_id, user_id, bot_key, from_state, to_state, actor_role, actor_id, reason_code, occurred_at_ms)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.TenantID, ev.UserID, ev.BotKey, ev.FromState, ev.ToState, ev.ActorRole, ev.ActorID, ev.ReasonCode, ev.OccurredAtMS)
	if err != nil {
		return err
	}

	return tx.Commit()
}

// GetLease reads the authoritative lease record for one screen.
func (s *MRDPStore) GetLease(ctx context.Context, tenantID, userID, botKey string) (mrdp.LeaseRecord, bool, error) {
	var rec mrdp.LeaseRecord
	err := s.db.QueryRowContext(ctx, `
SELECT tenant_id, user_id, bot_key, state, holder_role, holder_id, display_epoch, updated_at_ms, expires_at_ms
FROM mrdp_leases WHERE tenant_id=? AND user_id=? AND bot_key=?`,
		tenantID, userID, botKey).Scan(
		&rec.TenantID, &rec.UserID, &rec.BotKey, &rec.State, &rec.HolderRole, &rec.HolderID,
		&rec.DisplayEpoch, &rec.UpdatedAtMS, &rec.ExpiresAtMS)
	if err == sql.ErrNoRows {
		return mrdp.LeaseRecord{}, false, nil
	}
	if err != nil {
		return mrdp.LeaseRecord{}, false, err
	}
	return rec, true, nil
}

// PutPortalToken stores or updates a Wayland Desktop Portal restore token.
func (s *MRDPStore) PutPortalToken(ctx context.Context, uid int, desktopEnv, token string) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO mrdp_portal_tokens (user_uid, desktop_env, restore_token, updated_at_ms)
VALUES (?, ?, ?, ?)
ON CONFLICT(user_uid, desktop_env) DO UPDATE SET
    restore_token=excluded.restore_token,
    updated_at_ms=excluded.updated_at_ms`,
		uid, desktopEnv, token, time.Now().UnixMilli())
	return err
}

// GetPortalToken retrieves a stored Wayland Portal restore token.
func (s *MRDPStore) GetPortalToken(ctx context.Context, uid int, desktopEnv string) (string, bool, error) {
	var token string
	err := s.db.QueryRowContext(ctx, `
SELECT restore_token FROM mrdp_portal_tokens WHERE user_uid=? AND desktop_env=?`,
		uid, desktopEnv).Scan(&token)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return token, true, nil
}

// MRDPSessionRecord tracks one human/bot/observer session in SQLite.
type MRDPSessionRecord struct {
	SessionID      string
	TenantID       string
	UserID         string
	DisplayID      string
	ClientRole     string
	TransportLayer string
	VideoCodec     string
	Width          int
	Height         int
	StartedAtMS    int64
	EndedAtMS      int64
	EndReasonCode  string
}

// StartSession inserts a new active MRDP/2 session row.
func (s *MRDPStore) StartSession(ctx context.Context, rec MRDPSessionRecord) error {
	if rec.StartedAtMS == 0 {
		rec.StartedAtMS = time.Now().UnixMilli()
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO mrdp_sessions (
    session_id, tenant_id, user_id, display_id, client_role,
    transport_layer, video_codec, width, height, started_at_ms
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.SessionID, rec.TenantID, rec.UserID, rec.DisplayID, rec.ClientRole,
		rec.TransportLayer, rec.VideoCodec, rec.Width, rec.Height, rec.StartedAtMS)
	return err
}

// EndSession marks a session ended with a structured reason code.
func (s *MRDPStore) EndSession(ctx context.Context, sessionID, reasonCode string) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE mrdp_sessions SET ended_at_ms=?, end_reason_code=? WHERE session_id=?`,
		time.Now().UnixMilli(), reasonCode, sessionID)
	return err
}
