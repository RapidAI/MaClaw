package store

import "context"

// CollabDesktopAccessLevel is the per-(collab_id, guest_bot_id) desktop grant.
const (
	CollabDesktopAccessNone     = "none"
	CollabDesktopAccessView     = "view"
	CollabDesktopAccessTakeover = "takeover"
)

// CollabDesktopGrantRow is one row in collab_bot_desktop_grants.
type CollabDesktopGrantRow struct {
	TenantID    string
	CollabID    string
	GuestBotID  string
	OwnerUserID string
	AccessLevel string // 'none' | 'view' | 'takeover'
	UpdatedAt   int64  // Unix seconds
}

// CollabDesktopAuditRow is one append-only row in collab_desktop_audit_logs.
type CollabDesktopAuditRow struct {
	ID           int64  `json:"id"`
	TenantID     string `json:"tenant_id"`
	CollabID     string `json:"collab_id"`
	GuestBotID   string `json:"guest_bot_id"`
	OwnerUserID  string `json:"owner_user_id"`
	ViewerUserID string `json:"viewer_user_id"`
	Action       string `json:"action"`
	DesktopKind  string `json:"desktop_kind"`
	Result       string `json:"result"`
	Reason       string `json:"reason,omitempty"`
	CreatedAt    int64  `json:"created_at"`
}

// CollabDesktopRepository persists per-bot collaboration desktop grants and
// append-only audit logs in strongly-typed SQLite relational tables.
type CollabDesktopRepository interface {
	UpsertGrant(ctx context.Context, row CollabDesktopGrantRow) error
	DeleteGrant(ctx context.Context, tenantID, collabID, guestBotID string) error
	DeleteGrantsByCollab(ctx context.Context, tenantID, collabID string) error
	DeleteGrantsByBot(ctx context.Context, tenantID, guestBotID string) error
	GetGrant(ctx context.Context, tenantID, collabID, guestBotID string) (CollabDesktopGrantRow, bool, error)
	ListGrantsByCollabs(ctx context.Context, tenantID string, collabIDs []string) ([]CollabDesktopGrantRow, error)
	ListGrantsByBot(ctx context.Context, tenantID, guestBotID string) ([]CollabDesktopGrantRow, error)

	AppendAudit(ctx context.Context, row CollabDesktopAuditRow) error
	ListAudit(ctx context.Context, tenantID, collabID, guestBotID string, limit int) ([]CollabDesktopAuditRow, error)
	PruneAuditBefore(ctx context.Context, cutoffUnix int64, batchLimit int) (int64, error)
}

// CollabDesktopRepositoryProvider is implemented by SystemSettingsRepository
// backends backed by SQLite so botmgmt can resolve CollabDesktopRepository
// without changing constructor signatures.
type CollabDesktopRepositoryProvider interface {
	CollabDesktopRepository() CollabDesktopRepository
}
