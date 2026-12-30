package store

import (
	"context"
	"errors"
)

// ErrBotManagementVersionConflict is returned when a CAS write sees that the
// tenant's bot_management state (or desktop_state) was updated concurrently by
// another writer.
var ErrBotManagementVersionConflict = errors.New("bot management version conflict")

// BotManagementMeta holds the tenant-level non-secret configuration and CAS
// version for bot_management.
type BotManagementMeta struct {
	TenantID                string
	Version                 int64
	BaseURL                 string
	MaClawTenantID          string
	DefaultDesktopBotLimit  *int
	DesktopKeepaliveMinutes *int
	// ExtraJSON stores remaining non-secret, low-frequency tenant settings
	// (LocalBots, Styles, Rooms, OwnerCapabilities, PrimaryBot, CrossNotes, etc.)
	// after Bots, Grants, DesktopState, and Secrets are split into their own tables.
	ExtraJSON string
	UpdatedAt string
}

// BotManagementBotRow is one row in bot_management_bots.
type BotManagementBotRow struct {
	TenantID       string
	BotID          string
	Position       int
	Name           string
	Description    string
	InstanceID     string
	OwnerUserID    string
	DesktopMode    string
	NodeID         string
	ComputerNodeID string
	DesktopType    string
	Orientation    string
	Color          string
	Shape          string
	NetworkJSON    string
	CreatedAt      string
	UpdatedAt      string
}

// BotManagementGrantRow is one row in bot_management_grants.
type BotManagementGrantRow struct {
	TenantID        string
	GrantID         string
	Position        int
	Scope           string
	TargetID        string
	DesktopBotLimit *int
	UpdatedAt       string
}

// BotManagementDesktopStateRow is one row in bot_management_desktop_state.
// It carries its own CAS version so high-frequency desktop pin/view/queue/task
// writes never rewrite bots, grants, secrets, or tenant metadata.
type BotManagementDesktopStateRow struct {
	TenantID            string
	Version             int64
	PinsJSON            string
	ViewsJSON           string
	ViewedJSON          string
	UserviewedJSON      string
	TasksJSON           string
	QueuesJSON          string
	AskJSON             string
	ServerRunClaimsJSON string
	UpdatedAt           string
}

// BotManagementSecretRow is one secret entry stored encrypted (AES-256-GCM)
// in bot_management_secrets. Plaintext is encrypted on write and decrypted on
// read by the repository; plaintext is never written to SQLite.
type BotManagementSecretRow struct {
	SecretKind string
	SecretKey  string
	Plaintext  string
}

// Secret kind constants shared between botmgmt and the SQLite repository so
// narrow secret queries cannot drift from the writer.
const (
	BotSecretKindAdminSecret    = "admin_secret"
	BotSecretKindNodeLinkSecret = "node_link_secret"
	BotSecretKindSrvLinkSecret  = "srv_link_secret"
)

// BotManagementState is the full domain-split representation of a tenant's
// bot_management state.
type BotManagementState struct {
	Version             int64
	Meta                BotManagementMeta
	Bots                []BotManagementBotRow
	Grants              []BotManagementGrantRow
	DesktopState        *BotManagementDesktopStateRow
	IncludeDesktopState bool
	Secrets             []BotManagementSecretRow
}

// BotManagementRepository persists bot_management across domain-specific
// relational tables (meta, bots, grants, desktop_state, encrypted secrets)
// with optimistic version CAS.
type BotManagementRepository interface {
	Load(ctx context.Context, tenantID string) (*BotManagementState, bool, error)
	SaveCAS(ctx context.Context, tenantID string, expectedVersion int64, state *BotManagementState) (int64, error)
	LoadDesktopState(ctx context.Context, tenantID string) (*BotManagementDesktopStateRow, bool, error)
	SaveDesktopStateCAS(ctx context.Context, tenantID string, expectedVersion int64, row *BotManagementDesktopStateRow) (int64, error)
	ImportFromLegacy(ctx context.Context, tenantID, legacyKey string, state *BotManagementState) (int64, error)
}

// BotManagementRepositoryProvider is implemented by SystemSettingsRepository
// implementations backed by SQLite so botmgmt.Service can automatically use
// the domain-split tables without breaking existing constructor signatures.
type BotManagementRepositoryProvider interface {
	BotManagementRepository() BotManagementRepository
}

// BotManagementSrvState is the minimal subset of a tenant's bot_management
// domain state needed to resolve maclawsrv connections (meta + srv secrets
// only, omitting bots, grants, desktop_state, and unrelated secrets).
type BotManagementSrvState struct {
	Version   int64
	BaseURL   string
	ExtraJSON string
	Secrets   []BotManagementSecretRow
}

// BotManagementSrvLoader is an optional fast-path interface implemented by
// BotManagementRepository backends to avoid loading bots, grants,
// desktop_state, and unrelated secrets on every cloud-agent call.
type BotManagementSrvLoader interface {
	LoadSrvVersion(ctx context.Context, tenantID string) (version int64, found bool, err error)
	LoadSrvState(ctx context.Context, tenantID string) (*BotManagementSrvState, bool, error)
}
