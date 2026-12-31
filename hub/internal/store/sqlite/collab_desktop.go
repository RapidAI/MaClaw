package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type collabDesktopRepo struct {
	db     *sql.DB
	readDB *sql.DB
}

// NewCollabDesktopRepository returns the SQLite-backed repository for
// collab_bot_desktop_grants and collab_desktop_audit_logs.
func NewCollabDesktopRepository(db, readDB *sql.DB) store.CollabDesktopRepository {
	if db == nil {
		return nil
	}
	if readDB == nil {
		readDB = db
	}
	return &collabDesktopRepo{db: db, readDB: readDB}
}

func (r *collabDesktopRepo) UpsertGrant(ctx context.Context, row store.CollabDesktopGrantRow) error {
	tenantID := store.NormalizeTenantID(row.TenantID)
	collabID := strings.TrimSpace(row.CollabID)
	botID := strings.TrimSpace(row.GuestBotID)
	ownerID := strings.TrimSpace(row.OwnerUserID)
	level := strings.TrimSpace(row.AccessLevel)
	if collabID == "" || botID == "" {
		return errors.New("collab_id and guest_bot_id are required")
	}
	if level == "" || level == store.CollabDesktopAccessNone {
		return r.DeleteGrant(ctx, tenantID, collabID, botID)
	}
	ts := row.UpdatedAt
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	_, err := ExecImmediate(ctx, r.db, `
INSERT INTO collab_bot_desktop_grants (tenant_id, collab_id, guest_bot_id, owner_user_id, access_level, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(tenant_id, collab_id, guest_bot_id) DO UPDATE SET
    owner_user_id = excluded.owner_user_id,
    access_level  = excluded.access_level,
    updated_at    = excluded.updated_at`,
		tenantID, collabID, botID, ownerID, level, ts,
	)
	return err
}

func (r *collabDesktopRepo) DeleteGrant(ctx context.Context, tenantID, collabID, guestBotID string) error {
	_, err := ExecImmediate(ctx, r.db,
		`DELETE FROM collab_bot_desktop_grants WHERE tenant_id = ? AND collab_id = ? AND guest_bot_id = ?`,
		store.NormalizeTenantID(tenantID), strings.TrimSpace(collabID), strings.TrimSpace(guestBotID),
	)
	return err
}

func (r *collabDesktopRepo) DeleteGrantsByCollab(ctx context.Context, tenantID, collabID string) error {
	_, err := ExecImmediate(ctx, r.db,
		`DELETE FROM collab_bot_desktop_grants WHERE tenant_id = ? AND collab_id = ?`,
		store.NormalizeTenantID(tenantID), strings.TrimSpace(collabID),
	)
	return err
}

func (r *collabDesktopRepo) DeleteGrantsByBot(ctx context.Context, tenantID, guestBotID string) error {
	_, err := ExecImmediate(ctx, r.db,
		`DELETE FROM collab_bot_desktop_grants WHERE tenant_id = ? AND guest_bot_id = ?`,
		store.NormalizeTenantID(tenantID), strings.TrimSpace(guestBotID),
	)
	return err
}

func (r *collabDesktopRepo) GetGrant(ctx context.Context, tenantID, collabID, guestBotID string) (store.CollabDesktopGrantRow, bool, error) {
	var out store.CollabDesktopGrantRow
	err := r.readDB.QueryRowContext(ctx, `
SELECT tenant_id, collab_id, guest_bot_id, owner_user_id, access_level, updated_at
FROM collab_bot_desktop_grants
WHERE tenant_id = ? AND collab_id = ? AND guest_bot_id = ?`,
		store.NormalizeTenantID(tenantID), strings.TrimSpace(collabID), strings.TrimSpace(guestBotID),
	).Scan(&out.TenantID, &out.CollabID, &out.GuestBotID, &out.OwnerUserID, &out.AccessLevel, &out.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return store.CollabDesktopGrantRow{}, false, nil
	}
	if err != nil {
		return store.CollabDesktopGrantRow{}, false, err
	}
	return out, true, nil
}

func (r *collabDesktopRepo) ListGrantsByCollabs(ctx context.Context, tenantID string, collabIDs []string) ([]store.CollabDesktopGrantRow, error) {
	if len(collabIDs) == 0 {
		return nil, nil
	}
	tenant := store.NormalizeTenantID(tenantID)
	placeholders := make([]string, 0, len(collabIDs))
	args := make([]any, 0, len(collabIDs)+1)
	args = append(args, tenant)
	for _, id := range collabIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	if len(placeholders) == 0 {
		return nil, nil
	}
	q := `SELECT tenant_id, collab_id, guest_bot_id, owner_user_id, access_level, updated_at
FROM collab_bot_desktop_grants
WHERE tenant_id = ? AND collab_id IN (` + strings.Join(placeholders, ",") + `)`
	rows, err := r.readDB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.CollabDesktopGrantRow
	for rows.Next() {
		var item store.CollabDesktopGrantRow
		if err := rows.Scan(&item.TenantID, &item.CollabID, &item.GuestBotID, &item.OwnerUserID, &item.AccessLevel, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *collabDesktopRepo) ListGrantsByBot(ctx context.Context, tenantID, guestBotID string) ([]store.CollabDesktopGrantRow, error) {
	rows, err := r.readDB.QueryContext(ctx, `
SELECT tenant_id, collab_id, guest_bot_id, owner_user_id, access_level, updated_at
FROM collab_bot_desktop_grants
WHERE tenant_id = ? AND guest_bot_id = ?`,
		store.NormalizeTenantID(tenantID), strings.TrimSpace(guestBotID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.CollabDesktopGrantRow
	for rows.Next() {
		var item store.CollabDesktopGrantRow
		if err := rows.Scan(&item.TenantID, &item.CollabID, &item.GuestBotID, &item.OwnerUserID, &item.AccessLevel, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *collabDesktopRepo) AppendAudit(ctx context.Context, row store.CollabDesktopAuditRow) error {
	ts := row.CreatedAt
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	_, err := ExecImmediate(ctx, r.db, `
INSERT INTO collab_desktop_audit_logs (
    tenant_id, collab_id, guest_bot_id, owner_user_id, viewer_user_id,
    action, desktop_kind, result, reason, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		store.NormalizeTenantID(row.TenantID),
		strings.TrimSpace(row.CollabID),
		strings.TrimSpace(row.GuestBotID),
		strings.TrimSpace(row.OwnerUserID),
		strings.TrimSpace(row.ViewerUserID),
		strings.TrimSpace(row.Action),
		strings.TrimSpace(row.DesktopKind),
		strings.TrimSpace(row.Result),
		strings.TrimSpace(row.Reason),
		ts,
	)
	return err
}

func (r *collabDesktopRepo) ListAudit(ctx context.Context, tenantID, collabID, guestBotID string, limit int) ([]store.CollabDesktopAuditRow, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	tenant := store.NormalizeTenantID(tenantID)
	collabID = strings.TrimSpace(collabID)
	guestBotID = strings.TrimSpace(guestBotID)
	var (
		rows *sql.Rows
		err  error
	)
	if guestBotID != "" {
		rows, err = r.readDB.QueryContext(ctx, `
SELECT id, tenant_id, collab_id, guest_bot_id, owner_user_id, viewer_user_id,
       action, desktop_kind, result, reason, created_at
FROM collab_desktop_audit_logs
WHERE tenant_id = ? AND collab_id = ? AND guest_bot_id = ?
ORDER BY created_at DESC, id DESC
LIMIT ?`, tenant, collabID, guestBotID, limit)
	} else {
		rows, err = r.readDB.QueryContext(ctx, `
SELECT id, tenant_id, collab_id, guest_bot_id, owner_user_id, viewer_user_id,
       action, desktop_kind, result, reason, created_at
FROM collab_desktop_audit_logs
WHERE tenant_id = ? AND collab_id = ?
ORDER BY created_at DESC, id DESC
LIMIT ?`, tenant, collabID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.CollabDesktopAuditRow
	for rows.Next() {
		var item store.CollabDesktopAuditRow
		if err := rows.Scan(
			&item.ID, &item.TenantID, &item.CollabID, &item.GuestBotID,
			&item.OwnerUserID, &item.ViewerUserID, &item.Action,
			&item.DesktopKind, &item.Result, &item.Reason, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *collabDesktopRepo) PruneAuditBefore(ctx context.Context, cutoffUnix int64, batchLimit int) (int64, error) {
	if batchLimit <= 0 {
		batchLimit = 500
	}
	res, err := ExecImmediate(ctx, r.db, `
DELETE FROM collab_desktop_audit_logs
WHERE id IN (
    SELECT id FROM collab_desktop_audit_logs WHERE created_at < ? LIMIT ?
)`, cutoffUnix, batchLimit)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
