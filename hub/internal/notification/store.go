package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Store provides SQLite CRUD operations for admin notifications.
type Store struct {
	db *sql.DB
}

// Shared column lists so every read of admin_notifications carries the same
// fields (scanNotificationRow expects exactly this order).
const (
	notificationColumns = `id, title, content, category, priority, audience_type, audience_ids, status, im_push, ` +
		`pinned, pinned_forever, link_url, button_text, display_repeat, display_cycle, display_limit, source_lang, locales_json, ` +
		`source, source_id, created_by, publish_at, expire_at, created_at, updated_at`
	notificationColumnsQualified = `n.id, n.title, n.content, n.category, n.priority, n.audience_type, n.audience_ids, n.status, n.im_push, ` +
		`n.pinned, n.pinned_forever, n.link_url, n.button_text, n.display_repeat, n.display_cycle, n.display_limit, n.source_lang, n.locales_json, ` +
		`n.source, n.source_id, n.created_by, n.publish_at, n.expire_at, n.created_at, n.updated_at`
)

// NewStore creates a new notification Store backed by the given database.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// InitSchema creates the admin_notifications and admin_notification_reads
// tables along with their indexes if they do not already exist.
func (s *Store) InitSchema(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS admin_notifications (
			id              TEXT PRIMARY KEY,
			title           TEXT NOT NULL,
			content         TEXT NOT NULL,
			category        TEXT NOT NULL DEFAULT 'system_announcement',
			priority        TEXT NOT NULL DEFAULT 'normal',
			audience_type   TEXT NOT NULL,
			audience_ids    TEXT NOT NULL DEFAULT '[]',
			status          TEXT NOT NULL DEFAULT 'draft',
			im_push         INTEGER NOT NULL DEFAULT 0,
			pinned          INTEGER NOT NULL DEFAULT 0,
			pinned_forever  INTEGER NOT NULL DEFAULT 0,
			link_url        TEXT NOT NULL DEFAULT '',
			button_text     TEXT NOT NULL DEFAULT '',
			display_repeat  TEXT NOT NULL DEFAULT '',
			display_cycle   TEXT NOT NULL DEFAULT '',
			display_limit   INTEGER NOT NULL DEFAULT 0,
			source_lang     TEXT NOT NULL DEFAULT '',
			locales_json    TEXT NOT NULL DEFAULT '',
			source          TEXT NOT NULL DEFAULT 'hub',
			source_id       TEXT NOT NULL DEFAULT '',
			created_by      TEXT NOT NULL DEFAULT '',
			publish_at      TEXT,
			expire_at       TEXT,
			created_at      TEXT NOT NULL,
			updated_at      TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_notif_status ON admin_notifications(status, publish_at)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_notif_source ON admin_notifications(source, source_id)`,
		`CREATE TABLE IF NOT EXISTS admin_notification_reads (
			notification_id TEXT NOT NULL,
			machine_id      TEXT NOT NULL,
			read_at         TEXT NOT NULL,
			PRIMARY KEY (notification_id, machine_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_notif_reads_machine ON admin_notification_reads(machine_id)`,
		`CREATE TABLE IF NOT EXISTS admin_notification_audiences (
			notification_id TEXT NOT NULL,
			audience_id     TEXT NOT NULL,
			PRIMARY KEY (notification_id, audience_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_admin_notif_audiences_lookup ON admin_notification_audiences(audience_id, notification_id)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("init notification schema: %w", err)
		}
	}
	// Backfill any pre-existing audience_ids JSON arrays into the indexed
	// relational table so unread/pinned queries never evaluate json_each().
	_, _ = s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO admin_notification_audiences(notification_id, audience_id)
		SELECT n.id, a.value
		FROM admin_notifications n, json_each(n.audience_ids) a
		WHERE n.audience_ids IS NOT NULL AND n.audience_ids != '' AND n.audience_ids != '[]' AND n.audience_ids != 'null'
		  AND NOT EXISTS (SELECT 1 FROM admin_notification_audiences x WHERE x.notification_id = n.id)
	`)
	// Additive upgrades keep databases created before pinned messages readable.
	// Duplicate-column errors on already-migrated schemas are ignored; the
	// pinned index rides the same best-effort pass so existing stores get it.
	for _, stmt := range []string{
		`ALTER TABLE admin_notifications ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE admin_notifications ADD COLUMN pinned_forever INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE admin_notifications ADD COLUMN link_url TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE admin_notifications ADD COLUMN button_text TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE admin_notifications ADD COLUMN display_repeat TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE admin_notifications ADD COLUMN display_cycle TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE admin_notifications ADD COLUMN display_limit INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE admin_notifications ADD COLUMN source_lang TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE admin_notifications ADD COLUMN locales_json TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_admin_notif_pinned ON admin_notifications(status, pinned, created_at)`,
	} {
		_, _ = s.db.ExecContext(ctx, stmt)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Notification CRUD
// ---------------------------------------------------------------------------

// Create inserts a new notification into the database.
func (s *Store) Create(ctx context.Context, n *Notification) error {
	audienceJSON, err := json.Marshal(n.AudienceIDs)
	if err != nil {
		return fmt.Errorf("marshal audience_ids: %w", err)
	}

	imPush := 0
	if n.IMPush {
		imPush = 1
	}
	pinned := 0
	if n.Pinned {
		pinned = 1
	}
	pinnedForever := 0
	if n.PinnedForever {
		pinnedForever = 1
	}

	_, err = s.db.ExecContext(ctx,
		`INSERT INTO admin_notifications
			(`+notificationColumns+`)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID,
		n.Title,
		n.Content,
		string(n.Category),
		string(n.Priority),
		string(n.AudienceType),
		string(audienceJSON),
		string(n.Status),
		imPush,
		pinned,
		pinnedForever,
		n.LinkURL,
		n.ButtonText,
		n.DisplayRepeat,
		n.DisplayCycle,
		n.DisplayLimit,
		n.SourceLang,
		marshalLocales(n.Locales),
		n.Source,
		n.SourceID,
		n.CreatedBy,
		formatNullableTime(n.PublishAt),
		formatNullableTime(n.ExpireAt),
		n.CreatedAt.UTC().Format(time.RFC3339),
		n.UpdatedAt.UTC().Format(time.RFC3339),
	)
	if err != nil {
		return err
	}
	return s.replaceAudiences(ctx, n.ID, n.AudienceIDs)
}

func (s *Store) replaceAudiences(ctx context.Context, notificationID string, audienceIDs []string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM admin_notification_audiences WHERE notification_id = ?`, notificationID); err != nil {
		return err
	}
	for _, aid := range audienceIDs {
		aid = strings.TrimSpace(aid)
		if aid == "" {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO admin_notification_audiences(notification_id, audience_id) VALUES (?, ?)`, notificationID, aid); err != nil {
			return err
		}
	}
	return nil
}

// GetByID retrieves a single notification by its ID.
func (s *Store) GetByID(ctx context.Context, id string) (*Notification, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+notificationColumns+` FROM admin_notifications WHERE id = ?`, id)
	return scanNotification(row)
}

// listFilterClause builds the shared WHERE clause for List and Count so both
// always agree on which rows a filter matches.
func listFilterClause(filter ListFilter) (string, []interface{}) {
	var (
		clauses []string
		args    []interface{}
	)
	if filter.Status != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, string(filter.Status))
	}
	if filter.Category != "" {
		clauses = append(clauses, "category = ?")
		args = append(args, string(filter.Category))
	}
	if len(filter.ExcludeSources) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(filter.ExcludeSources)), ",")
		clauses = append(clauses, "source NOT IN ("+placeholders+")")
		for _, source := range filter.ExcludeSources {
			args = append(args, source)
		}
	}
	if len(clauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

// List retrieves notifications with optional status/category filtering and pagination.
func (s *Store) List(ctx context.Context, filter ListFilter) ([]*Notification, error) {
	where, args := listFilterClause(filter)

	query := "SELECT " + notificationColumns + " FROM admin_notifications" + where
	query += " ORDER BY created_at DESC"

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	query += fmt.Sprintf(" LIMIT %d OFFSET %d", limit, filter.Offset)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []*Notification
	for rows.Next() {
		n, err := scanNotificationFromRows(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, n)
	}
	return results, rows.Err()
}

// Count returns how many notifications the filter matches, ignoring
// Offset/Limit so the admin console can page over a stable total.
func (s *Store) Count(ctx context.Context, filter ListFilter) (int, error) {
	where, args := listFilterClause(filter)
	var total int
	err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM admin_notifications"+where, args...).Scan(&total)
	return total, err
}

// ListDueDrafts returns drafts whose publish_at has arrived. A draft with
// no publish_at is not included. publish_at is stored as UTC RFC3339.
func (s *Store) ListDueDrafts(ctx context.Context, now time.Time) ([]*Notification, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+notificationColumns+` FROM admin_notifications
		 WHERE status = ? AND publish_at IS NOT NULL AND publish_at != '' AND publish_at <= ?
		 ORDER BY publish_at ASC LIMIT 50`,
		string(StatusDraft), now.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []*Notification
	for rows.Next() {
		n, err := scanNotificationFromRows(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, n)
	}
	return results, rows.Err()
}

// ClaimDraft moves a draft to next. ok is false when the row is no longer a draft.
func (s *Store) ClaimDraft(ctx context.Context, id string, next Status) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE admin_notifications SET status = ?, updated_at = ? WHERE id = ? AND status = ?`,
		string(next), time.Now().UTC().Format(time.RFC3339), id, string(StatusDraft))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// UpdateStatus updates the status and updated_at of a notification.
func (s *Store) UpdateStatus(ctx context.Context, id string, status Status) error {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx,
		`UPDATE admin_notifications SET status = ?, updated_at = ? WHERE id = ?`,
		string(status), now, id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// RevokePublishedBySource marks the still-published notifications under
// source whose source_id is in sourceIDs revoked, returning the ids that
// changed so the caller can broadcast one revoke per settled notice. The
// source_id list is chunked to stay under SQLite's bound-parameter limit.
func (s *Store) RevokePublishedBySource(ctx context.Context, source string, sourceIDs []string) ([]string, error) {
	source = strings.TrimSpace(source)
	if source == "" || len(sourceIDs) == 0 {
		return nil, nil
	}
	unique := make([]string, 0, len(sourceIDs))
	seen := map[string]bool{}
	for _, id := range sourceIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return nil, nil
	}
	const chunkSize = 400
	now := time.Now().UTC().Format(time.RFC3339)
	changed := make([]string, 0)
	for start := 0; start < len(unique); start += chunkSize {
		end := start + chunkSize
		if end > len(unique) {
			end = len(unique)
		}
		part := unique[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(part)), ",")
		argsFor := func(lead ...interface{}) []interface{} {
			args := make([]interface{}, 0, len(lead)+len(part))
			args = append(args, lead...)
			for _, id := range part {
				args = append(args, id)
			}
			return args
		}
		rows, err := s.db.QueryContext(ctx,
			`SELECT id FROM admin_notifications WHERE source = ? AND status = ? AND source_id IN (`+placeholders+`)`,
			argsFor(source, string(StatusPublished))...)
		if err != nil {
			return changed, err
		}
		ids := make([]string, 0, len(part))
		for rows.Next() {
			var id string
			if scanErr := rows.Scan(&id); scanErr != nil {
				_ = rows.Close()
				return changed, scanErr
			}
			ids = append(ids, id)
		}
		if rowErr := rows.Err(); rowErr != nil {
			_ = rows.Close()
			return changed, rowErr
		}
		_ = rows.Close()
		if len(ids) == 0 {
			continue
		}
		res, err := s.db.ExecContext(ctx,
			`UPDATE admin_notifications SET status = ?, updated_at = ? WHERE source = ? AND status = ? AND source_id IN (`+placeholders+`)`,
			argsFor(string(StatusRevoked), now, source, string(StatusPublished))...)
		if err != nil {
			return changed, err
		}
		if affected, _ := res.RowsAffected(); affected > 0 {
			changed = append(changed, ids...)
		}
	}
	return changed, nil
}

// Delete removes a notification and its read receipts from the database.
func (s *Store) Delete(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM admin_notification_reads WHERE notification_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM admin_notification_audiences WHERE notification_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM admin_notifications WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

// SetAudienceUsers replaces a notification's audience list. Relayed
// companion-share notices arrive one member per request, so the receiving
// hub grows and shrinks the same notification's audience as relays land.
func (s *Store) SetAudienceUsers(ctx context.Context, id string, userIDs []string) error {
	audienceJSON, err := json.Marshal(userIDs)
	if err != nil {
		return fmt.Errorf("marshal audience_ids: %w", err)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE admin_notifications SET audience_ids = ?, updated_at = ? WHERE id = ?`,
		string(audienceJSON), time.Now().UTC().Format(time.RFC3339), id)
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return sql.ErrNoRows
	}
	return s.replaceAudiences(ctx, id, userIDs)
}

// FindBySource queries for a notification with a given source and source_id.
// Returns nil, nil if not found.
func (s *Store) FindBySource(ctx context.Context, source, sourceID string) (*Notification, error) {
	if sourceID == "" {
		return nil, nil
	}
	// A key can briefly hold a settled row plus its replacement while a feature
	// re-raises the same notice. The newest row is the live one.
	row := s.db.QueryRowContext(ctx,
		`SELECT `+notificationColumns+`
		 FROM admin_notifications WHERE source = ? AND source_id = ?
		 ORDER BY updated_at DESC, rowid DESC LIMIT 1`,
		source, sourceID)
	return scanNotification(row)
}

// UpdateFromCascade updates an existing notification with incoming cascade data.
func (s *Store) UpdateFromCascade(ctx context.Context, id string, incoming *Notification, now time.Time) error {
	audienceJSON, err := json.Marshal(incoming.AudienceIDs)
	if err != nil {
		audienceJSON = []byte("[]")
	}
	imPush := 0
	if incoming.IMPush {
		imPush = 1
	}
	pinned := 0
	if incoming.Pinned {
		pinned = 1
	}
	pinnedForever := 0
	if incoming.PinnedForever {
		pinnedForever = 1
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE admin_notifications SET title=?, content=?, category=?, priority=?, audience_type=?, audience_ids=?, im_push=?, pinned=?, pinned_forever=?, link_url=?, button_text=?, display_repeat=?, display_cycle=?, display_limit=?, source_lang=?, locales_json=?, expire_at=?, updated_at=? WHERE id=?`,
		incoming.Title,
		incoming.Content,
		string(incoming.Category),
		string(incoming.Priority),
		string(incoming.AudienceType),
		string(audienceJSON),
		imPush,
		pinned,
		pinnedForever,
		incoming.LinkURL,
		incoming.ButtonText,
		incoming.DisplayRepeat,
		incoming.DisplayCycle,
		incoming.DisplayLimit,
		incoming.SourceLang,
		marshalLocales(incoming.Locales),
		formatNullableTime(incoming.ExpireAt),
		now.Format(time.RFC3339),
		id,
	)
	if err != nil {
		return err
	}
	return s.replaceAudiences(ctx, id, incoming.AudienceIDs)
}

// ExpirePublishedBefore marks all published notifications with expire_at <= t as expired.
func (s *Store) ExpirePublishedBefore(ctx context.Context, t time.Time) error {
	now := t.Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx,
		`UPDATE admin_notifications SET status = ?, updated_at = ?
		 WHERE status = ? AND expire_at IS NOT NULL AND expire_at <= ?`,
		string(StatusExpired), now, string(StatusPublished), now)
	return err
}

// ---------------------------------------------------------------------------
// Read tracking
// ---------------------------------------------------------------------------

// MarkRead records that a machine has read a notification.
func (s *Store) MarkRead(ctx context.Context, machineID, notificationID string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO admin_notification_reads (notification_id, machine_id, read_at) VALUES (?, ?, ?)`,
		notificationID, machineID, now)
	return err
}

// MarkAllRead marks all published, non-expired, unread notifications as read for a machine.
// Only marks notifications that the machine hasn't already read.
func (s *Store) MarkAllRead(ctx context.Context, machineID string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	notifications, err := s.queryUnreadForMachine(ctx, machineID, now, 0)
	if err != nil {
		return err
	}
	if len(notifications) == 0 {
		return nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO admin_notification_reads (notification_id, machine_id, read_at) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, n := range notifications {
		if _, err := stmt.ExecContext(ctx, n.ID, machineID, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetUnreadForMachine returns up to 10 unread notifications targeted to the
// authenticated machine's user/tenant, excluding expired and revoked items.
func (s *Store) GetUnreadForMachine(ctx context.Context, machineID string) ([]*Notification, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	return s.queryUnreadForMachine(ctx, machineID, now, 10)
}

func (s *Store) queryUnreadForMachine(ctx context.Context, machineID, now string, limit int) ([]*Notification, error) {
	notifications, err := s.queryUnreadForMachineWithDepartments(ctx, machineID, now, limit)
	if err == nil {
		return notifications, nil
	}
	lowerErr := strings.ToLower(err.Error())
	// Missing org_members → drop the department branch but keep the
	// tenant/user resolution (which needs machines + users).
	if isMissingTableError(err) && strings.Contains(lowerErr, "org_members") {
		return s.getUnreadForMachineWithoutDepartments(ctx, machineID, now, limit)
	}
	// Missing users (or machines entirely) → no joins are safe; the legacy
	// variant reads published rows without audience resolution.
	if isMissingTableError(err) && (strings.Contains(lowerErr, "users") || strings.Contains(lowerErr, "machines")) {
		return s.getUnreadForMachineLegacy(ctx, machineID, now, limit)
	}
	return nil, err
}

func (s *Store) queryUnreadForMachineWithDepartments(ctx context.Context, machineID, now string, limit int) ([]*Notification, error) {
	limitSQL := unreadLimitSQL(limit)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+notificationColumnsQualified+`
		 FROM admin_notifications n
		 JOIN machines m ON m.id = ?
		 LEFT JOIN users u ON u.id = m.user_id
		 LEFT JOIN admin_notification_reads r ON r.notification_id = n.id AND r.machine_id = ?
		 WHERE n.status = 'published'
		   AND (n.expire_at IS NULL OR n.expire_at > ?)
		   AND r.notification_id IS NULL
		   -- Pinned messages ride the floating banner (GET .../pinned),
		   -- never the unread bell list.
		   AND n.pinned = 0
		   AND (
		     n.audience_type = 'all'
		     OR (n.audience_type = 'tenant' AND EXISTS (
		       SELECT 1 FROM admin_notification_audiences a
		       WHERE a.notification_id = n.id AND a.audience_id = COALESCE(NULLIF(u.tenant_id, ''), m.tenant_id)
		     ))
		     OR (n.audience_type = 'user' AND EXISTS (
		       SELECT 1 FROM admin_notification_audiences a
		       WHERE a.notification_id = n.id AND a.audience_id = m.user_id
		     ))
		     OR (n.audience_type = 'department' AND EXISTS (
		       SELECT 1 FROM org_members om
		       JOIN admin_notification_audiences a ON a.audience_id = om.department_id
		       WHERE a.notification_id = n.id AND om.user_id = m.user_id
		     ))
		   )
		 ORDER BY n.created_at DESC
		 `+limitSQL,
		machineID, machineID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanNotificationRows(rows)
}

func (s *Store) getUnreadForMachineLegacy(ctx context.Context, machineID, now string, limit int) ([]*Notification, error) {
	limitSQL := unreadLimitSQL(limit)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+notificationColumnsQualified+`
		 FROM admin_notifications n
		 LEFT JOIN admin_notification_reads r ON r.notification_id = n.id AND r.machine_id = ?
		 WHERE n.status = 'published'
		   AND (n.expire_at IS NULL OR n.expire_at > ?)
		   AND r.notification_id IS NULL
		   AND n.pinned = 0
		 ORDER BY n.created_at DESC
		 `+limitSQL,
		machineID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanNotificationRows(rows)
}

func (s *Store) getUnreadForMachineWithoutDepartments(ctx context.Context, machineID, now string, limit int) ([]*Notification, error) {
	limitSQL := unreadLimitSQL(limit)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+notificationColumnsQualified+`
		 FROM admin_notifications n
		 JOIN machines m ON m.id = ?
		 LEFT JOIN users u ON u.id = m.user_id
		 LEFT JOIN admin_notification_reads r ON r.notification_id = n.id AND r.machine_id = ?
		 WHERE n.status = 'published'
		   AND (n.expire_at IS NULL OR n.expire_at > ?)
		   AND r.notification_id IS NULL
		   -- Pinned messages ride the floating banner (GET .../pinned),
		   -- never the unread bell list.
		   AND n.pinned = 0
		   AND (
		     n.audience_type = 'all'
		     OR (n.audience_type = 'tenant' AND EXISTS (
		       SELECT 1 FROM admin_notification_audiences a
		       WHERE a.notification_id = n.id AND a.audience_id = COALESCE(NULLIF(u.tenant_id, ''), m.tenant_id)
		     ))
		     OR (n.audience_type = 'user' AND EXISTS (
		       SELECT 1 FROM admin_notification_audiences a
		       WHERE a.notification_id = n.id AND a.audience_id = m.user_id
		     ))
		   )
		 ORDER BY n.created_at DESC
		 `+limitSQL,
		machineID, machineID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanNotificationRows(rows)
}

func unreadLimitSQL(limit int) string {
	if limit <= 0 {
		return ""
	}
	return fmt.Sprintf(" LIMIT %d", limit)
}

// ---------------------------------------------------------------------------
// Pinned (置顶) queries
// ---------------------------------------------------------------------------

// Pinned-permanent and pinned-regular query caps: the GUI banner shows ONE
// permanent pin leftmost plus the latest 3 regular pinned messages.
const (
	pinnedPermanentLimit = 1
	pinnedRegularLimit   = 3
)

// GetPinnedForMachine returns the pinned messages targeted to the machine,
// permanent pin first, then the latest regular pinned messages. Read state is
// irrelevant here: a pinned message keeps showing until it is revoked, expired,
// or dismissed locally for the session.
func (s *Store) GetPinnedForMachine(ctx context.Context, machineID string) ([]*Notification, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	permanent, err := s.queryPinnedForMachine(ctx, machineID, now, "n.pinned = 1 AND n.pinned_forever = 1", pinnedPermanentLimit)
	if err != nil {
		return nil, err
	}
	regular, err := s.queryPinnedForMachine(ctx, machineID, now, "n.pinned = 1 AND n.pinned_forever = 0", pinnedRegularLimit)
	if err != nil {
		return nil, err
	}
	return append(permanent, regular...), nil
}

func (s *Store) queryPinnedForMachine(ctx context.Context, machineID, now string, pinnedFilter string, limit int) ([]*Notification, error) {
	notifications, err := s.queryPinnedForMachineWithDepartments(ctx, machineID, now, pinnedFilter, limit)
	if err == nil {
		return notifications, nil
	}
	lowerErr := strings.ToLower(err.Error())
	// Missing org_members → drop the department branch but keep the
	// tenant/user resolution (which needs machines + users).
	if isMissingTableError(err) && strings.Contains(lowerErr, "org_members") {
		return s.queryPinnedForMachineWithoutDepartments(ctx, machineID, now, pinnedFilter, limit)
	}
	// Missing users (or machines entirely) → no joins are safe; the legacy
	// variant reads published pinned rows without audience resolution.
	if isMissingTableError(err) && (strings.Contains(lowerErr, "users") || strings.Contains(lowerErr, "machines")) {
		return s.queryPinnedForMachineLegacy(ctx, machineID, now, pinnedFilter, limit)
	}
	return nil, err
}

func (s *Store) queryPinnedForMachineWithDepartments(ctx context.Context, machineID, now, pinnedFilter string, limit int) ([]*Notification, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+notificationColumnsQualified+`
		 FROM admin_notifications n
		 JOIN machines m ON m.id = ?
		 LEFT JOIN users u ON u.id = m.user_id
		 WHERE n.status = 'published'
		   AND (n.expire_at IS NULL OR n.expire_at > ?)
		   AND `+pinnedFilter+`
		   AND (
		     n.audience_type = 'all'
		     OR (n.audience_type = 'tenant' AND EXISTS (
		       SELECT 1 FROM admin_notification_audiences a
		       WHERE a.notification_id = n.id AND a.audience_id = COALESCE(NULLIF(u.tenant_id, ''), m.tenant_id)
		     ))
		     OR (n.audience_type = 'user' AND EXISTS (
		       SELECT 1 FROM admin_notification_audiences a
		       WHERE a.notification_id = n.id AND a.audience_id = m.user_id
		     ))
		     OR (n.audience_type = 'department' AND EXISTS (
		       SELECT 1 FROM org_members om
		       JOIN admin_notification_audiences a ON a.audience_id = om.department_id
		       WHERE a.notification_id = n.id AND om.user_id = m.user_id
		     ))
		   )
		 ORDER BY n.created_at DESC
		 `+unreadLimitSQL(limit),
		machineID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanNotificationRows(rows)
}

func (s *Store) queryPinnedForMachineWithoutDepartments(ctx context.Context, machineID, now, pinnedFilter string, limit int) ([]*Notification, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+notificationColumnsQualified+`
		 FROM admin_notifications n
		 JOIN machines m ON m.id = ?
		 LEFT JOIN users u ON u.id = m.user_id
		 WHERE n.status = 'published'
		   AND (n.expire_at IS NULL OR n.expire_at > ?)
		   AND `+pinnedFilter+`
		   AND (
		     n.audience_type = 'all'
		     OR (n.audience_type = 'tenant' AND EXISTS (
		       SELECT 1 FROM admin_notification_audiences a
		       WHERE a.notification_id = n.id AND a.audience_id = COALESCE(NULLIF(u.tenant_id, ''), m.tenant_id)
		     ))
		     OR (n.audience_type = 'user' AND EXISTS (
		       SELECT 1 FROM admin_notification_audiences a
		       WHERE a.notification_id = n.id AND a.audience_id = m.user_id
		     ))
		   )
		 ORDER BY n.created_at DESC
		 `+unreadLimitSQL(limit),
		machineID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanNotificationRows(rows)
}

func (s *Store) queryPinnedForMachineLegacy(ctx context.Context, machineID, now, pinnedFilter string, limit int) ([]*Notification, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+notificationColumnsQualified+`
		 FROM admin_notifications n
		 WHERE n.status = 'published'
		   AND (n.expire_at IS NULL OR n.expire_at > ?)
		   AND `+pinnedFilter+`
		 ORDER BY n.created_at DESC
		 `+unreadLimitSQL(limit),
		now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanNotificationRows(rows)
}

func scanNotificationRows(rows *sql.Rows) ([]*Notification, error) {
	var results []*Notification
	for rows.Next() {
		n, err := scanNotificationFromRows(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, n)
	}
	return results, rows.Err()
}

// GetReadStats returns delivery/read statistics for a notification.
// TotalPush is the count of users in the audience, ReadCount is how many
// machines have marked it read, and ReadRate is ReadCount/TotalPush.
func (s *Store) GetReadStats(ctx context.Context, notificationID string) (*ReadStats, error) {
	// Get the notification to resolve audience
	n, err := s.GetByID(ctx, notificationID)
	if err != nil {
		return nil, err
	}
	if n == nil {
		return nil, sql.ErrNoRows
	}

	totalPush, err := s.CountAudienceUsers(ctx, n)
	if err != nil {
		return nil, err
	}

	// Count reads
	var readCount int
	err = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM admin_notification_reads WHERE notification_id = ?`,
		notificationID).Scan(&readCount)
	if err != nil {
		return nil, err
	}

	var readRate float64
	if totalPush > 0 {
		readRate = float64(readCount) / float64(totalPush)
	}

	return &ReadStats{
		TotalPush: totalPush,
		ReadCount: readCount,
		ReadRate:  readRate,
	}, nil
}

// ---------------------------------------------------------------------------
// Audience resolution helpers
// ---------------------------------------------------------------------------

// AllActiveMachineIDs returns all machine IDs with status 'online' or all
// registered machines (the notification system sends to all, online ones
// receive immediately, offline ones pull on reconnect).
func (s *Store) AllActiveMachineIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id FROM machines WHERE status != 'deleted'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanStringColumn(rows)
}

// CountAudienceUsers returns the number of non-deleted users in a notification's
// audience. Older tests and partial schemas may not have a users table yet; in
// that case it falls back to machine counts so notification behavior remains
// backward-compatible.
func (s *Store) CountAudienceUsers(ctx context.Context, n *Notification) (int, error) {
	if n == nil {
		return 0, nil
	}
	switch n.AudienceType {
	case AudienceAll:
		count, err := s.countUsersWhere(ctx, "", nil)
		if isMissingTableError(err) {
			ids, fallbackErr := s.AllActiveMachineIDs(ctx)
			if fallbackErr != nil {
				return 0, fallbackErr
			}
			return len(ids), nil
		}
		return count, err
	case AudienceTenant:
		if len(n.AudienceIDs) == 0 {
			return 0, nil
		}
		query, args := buildInQuery(`tenant_id IN (%s)`, n.AudienceIDs)
		count, err := s.countUsersWhere(ctx, query, args)
		if isMissingTableError(err) {
			ids, fallbackErr := s.MachineIDsByTenantIDs(ctx, n.AudienceIDs)
			if fallbackErr != nil {
				return 0, fallbackErr
			}
			return len(ids), nil
		}
		return count, err
	case AudienceDepartment:
		if len(n.AudienceIDs) == 0 {
			return 0, nil
		}
		query, args := buildInQuery(`id IN (SELECT user_id FROM org_members WHERE department_id IN (%s))`, n.AudienceIDs)
		count, err := s.countUsersWhere(ctx, query, args)
		if isMissingTableError(err) {
			if strings.Contains(strings.ToLower(err.Error()), "org_members") {
				return 0, nil
			}
			ids, fallbackErr := s.MachineIDsByDepartmentIDs(ctx, n.AudienceIDs)
			if fallbackErr != nil {
				return 0, fallbackErr
			}
			return len(ids), nil
		}
		return count, err
	case AudienceUser:
		if len(n.AudienceIDs) == 0 {
			return 0, nil
		}
		query, args := buildInQuery(`id IN (%s)`, n.AudienceIDs)
		count, err := s.countUsersWhere(ctx, query, args)
		if isMissingTableError(err) {
			ids, fallbackErr := s.MachineIDsByUserIDs(ctx, n.AudienceIDs)
			if fallbackErr != nil {
				return 0, fallbackErr
			}
			return len(ids), nil
		}
		return count, err
	default:
		return 0, fmt.Errorf("unknown audience type: %s", n.AudienceType)
	}
}

func (s *Store) countUsersWhere(ctx context.Context, where string, args []interface{}) (int, error) {
	query := `SELECT COUNT(*) FROM users WHERE status != 'deleted'`
	if strings.TrimSpace(where) != "" {
		query += " AND " + where
	}
	var count int
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// MachineIDsByTenantIDs returns machine IDs belonging to the given tenant IDs.
func (s *Store) MachineIDsByTenantIDs(ctx context.Context, tenantIDs []string) ([]string, error) {
	if len(tenantIDs) == 0 {
		return nil, nil
	}
	query, args := buildInQuery(
		`SELECT m.id FROM machines m
		 JOIN users u ON u.id = m.user_id
		 WHERE u.tenant_id IN (%s) AND m.status != 'deleted'`, tenantIDs)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanStringColumn(rows)
}

// MachineIDsByDepartmentIDs returns machine IDs belonging to users in the
// given department IDs. Departments are resolved through the organization
// structure (org_members table if present, otherwise falls back to empty).
func (s *Store) MachineIDsByDepartmentIDs(ctx context.Context, departmentIDs []string) ([]string, error) {
	if len(departmentIDs) == 0 {
		return nil, nil
	}
	// org_members maps users to departments/groups in the organization tree.
	// If the table doesn't exist (schema not yet migrated), return empty.
	query, args := buildInQuery(
		`SELECT m.id FROM machines m
		 JOIN org_members om ON om.user_id = m.user_id
		 WHERE om.department_id IN (%s) AND m.status != 'deleted'`, departmentIDs)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		// If org_members table doesn't exist, return empty gracefully
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	return scanStringColumn(rows)
}

// MachineIDsByUserIDs returns machine IDs belonging to the given user IDs.
func (s *Store) MachineIDsByUserIDs(ctx context.Context, userIDs []string) ([]string, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}
	query, args := buildInQuery(
		`SELECT id FROM machines WHERE user_id IN (%s) AND status != 'deleted'`, userIDs)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanStringColumn(rows)
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

// rowScanner is satisfied by both *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanNotificationRow scans one admin_notifications row in the
// notificationColumns order and applies the parsed values to a Notification.
func scanNotificationRow(scan rowScanner) (*Notification, error) {
	var (
		n                                Notification
		category, priority, audienceType string
		audienceJSON, status, source     string
		sourceID, createdBy              string
		imPush                           int
		pinned, pinnedForever            int
		linkURL, buttonText              string
		displayRepeat, displayCycle      string
		displayLimit                     int
		sourceLang, localesJSON          string
		publishAt, expireAt              sql.NullString
		createdAt, updatedAt             string
	)
	err := scan.Scan(
		&n.ID, &n.Title, &n.Content,
		&category, &priority, &audienceType, &audienceJSON,
		&status, &imPush, &pinned, &pinnedForever, &linkURL, &buttonText,
		&displayRepeat, &displayCycle, &displayLimit,
		&sourceLang, &localesJSON,
		&source, &sourceID, &createdBy,
		&publishAt, &expireAt, &createdAt, &updatedAt,
	)
	if err != nil {
		return nil, err
	}

	n.Category = Category(category)
	n.Priority = Priority(priority)
	n.AudienceType = AudienceType(audienceType)
	n.Status = Status(status)
	n.IMPush = imPush != 0
	n.Pinned = pinned != 0
	n.PinnedForever = pinnedForever != 0
	n.LinkURL = linkURL
	n.ButtonText = buttonText
	n.DisplayRepeat = displayRepeat
	n.DisplayCycle = displayCycle
	n.DisplayLimit = displayLimit
	n.SourceLang = sourceLang
	n.Locales = unmarshalLocales(localesJSON)
	n.Source = source
	n.SourceID = sourceID
	n.CreatedBy = createdBy
	n.CreatedAt = mustParseTime(createdAt)
	n.UpdatedAt = mustParseTime(updatedAt)

	if publishAt.Valid {
		t := mustParseTime(publishAt.String)
		n.PublishAt = &t
	}
	if expireAt.Valid {
		t := mustParseTime(expireAt.String)
		n.ExpireAt = &t
	}

	if err := json.Unmarshal([]byte(audienceJSON), &n.AudienceIDs); err != nil {
		n.AudienceIDs = nil
	}

	return &n, nil
}

func scanNotification(row *sql.Row) (*Notification, error) {
	n, err := scanNotificationRow(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return n, nil
}

func scanNotificationFromRows(rows *sql.Rows) (*Notification, error) {
	return scanNotificationRow(rows)
}

func mustParseTime(v string) time.Time {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		// Fallback: try ISO8601 without timezone
		t, err = time.Parse("2006-01-02T15:04:05", v)
		if err != nil {
			return time.Time{}
		}
	}
	return t
}

func formatNullableTime(t *time.Time) interface{} {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func scanStringColumn(rows *sql.Rows) ([]string, error) {
	var result []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}

func isMissingTableError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such table")
}

// buildInQuery builds a query with a dynamically sized IN clause.
// The queryTemplate must contain exactly one %s placeholder for the IN list.
func buildInQuery(queryTemplate string, values []string) (string, []interface{}) {
	placeholders := make([]string, len(values))
	args := make([]interface{}, len(values))
	for i, v := range values {
		placeholders[i] = "?"
		args[i] = v
	}
	query := fmt.Sprintf(queryTemplate, strings.Join(placeholders, ","))
	return query, args
}
