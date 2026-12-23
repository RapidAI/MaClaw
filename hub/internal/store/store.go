package store

import (
	"context"
	"sort"
	"strings"
	"time"
)

const DefaultTenantID = "tenant_default"

type tenantContextKey struct{}

func WithTenant(ctx context.Context, tenantID string) context.Context {
	return context.WithValue(ctx, tenantContextKey{}, NormalizeTenantID(tenantID))
}

func TenantIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return DefaultTenantID
	}
	if tenantID, ok := ctx.Value(tenantContextKey{}).(string); ok {
		return NormalizeTenantID(tenantID)
	}
	return DefaultTenantID
}

func TenantIDFromContextIfPresent(ctx context.Context) (string, bool) {
	if ctx == nil {
		return DefaultTenantID, false
	}
	tenantID, ok := ctx.Value(tenantContextKey{}).(string)
	if !ok {
		return DefaultTenantID, false
	}
	return NormalizeTenantID(tenantID), true
}

func NormalizeTenantID(tenantID string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return DefaultTenantID
	}
	return tenantID
}

type Tenant struct {
	ID               string
	Slug             string
	Name             string
	Status           string
	PrimaryDomain    string
	SettingsJSON     string
	CreatedByAdminID string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	DeletedAt        *time.Time
}

type AdminUser struct {
	ID           string
	Username     string
	PasswordHash string
	Email        string
	Scope        string
	Role         string
	TenantID     string
	DisplayName  string
	Status       string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type AdminAuditLog struct {
	ID          string
	TenantID    string
	AdminUserID string
	Action      string
	PayloadJSON string
	CreatedAt   time.Time
}

type AdminAuditLogFilter struct {
	TenantID     string
	TenantScoped bool
	Limit        int
	Action       string
	Query        string
	CreatedFrom  time.Time
	CreatedTo    time.Time
}

type FailureEventLog struct {
	ID          string
	TenantID    string
	Category    string
	EventCode   string
	Message     string
	EntityID    string
	Email       string
	ClientIP    string
	DetailsJSON string
	CreatedAt   time.Time
}

type FailureEventLogFilter struct {
	TenantID     string
	TenantScoped bool
	Keyword      string
	Category     string
	Offset       int
	Limit        int
}

type KnowledgeShare struct {
	KnowledgeID         string
	TenantID            string
	OwnerUserID         string
	OwnerUserEmail      string
	Title               string
	Description         string
	VisibilityScope     string
	VisibilityUsersJSON string
	SourceSummaryJSON   string
	ShareURL            string
	HubID               string
	StorageRef          string
	Status              string
	ViewCount           int64
	ImportCount         int64
	CreatedAt           time.Time
	UpdatedAt           time.Time
	PublishedAt         time.Time
	ExpiresAt           *time.Time
	ForcedDeletedBy     string
	ForcedDeletedReason string
	ForcedDeletedAt     *time.Time
}

type KnowledgeShareFilter struct {
	TenantID       string
	TenantScoped   bool
	OwnerUserID    string
	OwnerUserEmail string
	User           string
	Keyword        string
	Sort           string
	Offset         int
	Limit          int
	IncludeDeleted bool
}

type KnowledgeShareForceDeleteRequest struct {
	KnowledgeID string
	AdminUserID string
	Reason      string
	DeletedAt   time.Time
}

// Digital asset library statuses.
const (
	DigitalAssetStatusActive   = "active"
	DigitalAssetStatusArchived = "archived"
	DigitalAssetStatusDeleted  = "deleted"
)

// Digital asset ACL modes.
const (
	DigitalAssetACLAllMembers = "all_members"
	DigitalAssetACLRestricted = "restricted"
)

// DigitalAssetLibrary is a tenant-owned enterprise knowledge library.
type DigitalAssetLibrary struct {
	ID                 string
	TenantID           string
	Name               string
	Description        string
	Status             string
	SyncEnabled        bool
	ACLMode            string
	ACLDepartmentsJSON string
	ACLUsersJSON       string
	ContentRev         int64
	ContentHash        string
	StorePath          string
	SourceCount        int64
	CardCount          int64
	ByteSize           int64
	LibraryKind        string
	AcceptsSubmissions bool
	CreatedBy          string
	UpdatedBy          string
	CreatedAt          time.Time
	UpdatedAt          time.Time
	DeletedAt          *time.Time
}

const (
	DigitalAssetLibraryKindBusiness  = "business"
	DigitalAssetLibraryKindTechnical = "technical"

	DigitalAssetSubmissionKindBusiness = "business_knowledge"
	DigitalAssetSubmissionKindCoding   = "coding_experience"

	DigitalAssetSubmissionSubmitted    = "submitted"
	DigitalAssetSubmissionApproved     = "approved"
	DigitalAssetSubmissionRejected     = "rejected"
	DigitalAssetSubmissionWithdrawn    = "withdrawn"
	DigitalAssetSubmissionImportFailed = "import_failed"
)

// DigitalAssetLibraryFilter lists libraries within a tenant.
type DigitalAssetLibraryFilter struct {
	TenantID       string
	Status         string // empty = all non-deleted unless IncludeDeleted
	IncludeDeleted bool
	Keyword        string
	Kind           string
	Offset         int
	Limit          int
}

// DigitalAssetSubmission is a user contribution waiting for admin review.
type DigitalAssetSubmission struct {
	ID              string
	TenantID        string
	LibraryID       string
	SubmitterUserID string
	SubmitterEmail  string
	Kind            string
	Status          string
	Title           string
	Summary         string
	PackageRef      string
	PackageSHA256   string
	PackageBytes    int64
	ItemCount       int
	SourceShareID   string
	ReviewerUserID  string
	ReviewNote      string
	ReviewedAt      *time.Time
	ImportJobID     string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// DigitalAssetSubmissionFilter lists submissions within a tenant.
type DigitalAssetSubmissionFilter struct {
	TenantID        string
	LibraryID       string
	SubmitterUserID string
	Status          string
	Kind            string
	Offset          int
	Limit           int
}

// DigitalAssetChangelog is one content revision of a library.
type DigitalAssetChangelog struct {
	TenantID      string
	LibraryID     string
	Rev           int64
	Op            string
	PackageStatus string
	PackageRef    string
	PackageSHA256 string
	PackageBytes  int64
	PayloadJSON   string
	ContentHash   string
	ErrorMessage  string
	CreatedAt     time.Time
	ReadyAt       *time.Time
}

// DigitalAssetImportJob tracks admin import/export/merge work.
type DigitalAssetImportJob struct {
	ID           string
	TenantID     string
	LibraryID    string
	Kind         string
	Status       string
	ProgressJSON string
	ErrorMessage string
	CreatedBy    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// DigitalAssetSyncCursor records last successful client pull.
type DigitalAssetSyncCursor struct {
	TenantID   string
	LibraryID  string
	UserID     string
	DeviceID   string
	LastRev    int64
	LastSyncAt time.Time
	LastStatus string
}

// DigitalAssetRepository persists digital asset libraries and related rows.
type DigitalAssetRepository interface {
	CreateLibrary(ctx context.Context, lib *DigitalAssetLibrary) error
	GetLibrary(ctx context.Context, tenantID, libraryID string) (*DigitalAssetLibrary, error)
	ListLibraries(ctx context.Context, filter DigitalAssetLibraryFilter) ([]*DigitalAssetLibrary, int, error)
	UpdateLibrary(ctx context.Context, lib *DigitalAssetLibrary) error
	SoftDeleteLibrary(ctx context.Context, tenantID, libraryID string, deletedAt time.Time, updatedBy string) error
	ArchiveLibrary(ctx context.Context, tenantID, libraryID string, updatedAt time.Time, updatedBy string) error

	InsertChangelog(ctx context.Context, row *DigitalAssetChangelog) error
	UpdateChangelogPackage(ctx context.Context, tenantID, libraryID string, rev int64, status, ref, sha256 string, bytes int64, contentHash, errMsg string, readyAt *time.Time) error
	UpdateChangelogPayloadJSON(ctx context.Context, tenantID, libraryID string, rev int64, payloadJSON string) error
	ListChangelogSince(ctx context.Context, tenantID, libraryID string, sinceRev int64, readyOnly bool, limit int) ([]*DigitalAssetChangelog, error)
	GetChangelog(ctx context.Context, tenantID, libraryID string, rev int64) (*DigitalAssetChangelog, error)
	LatestReadyRev(ctx context.Context, tenantID, libraryID string) (int64, error)

	CreateJob(ctx context.Context, job *DigitalAssetImportJob) error
	GetJob(ctx context.Context, tenantID, jobID string) (*DigitalAssetImportJob, error)
	UpdateJob(ctx context.Context, job *DigitalAssetImportJob) error
	CountRunningJobs(ctx context.Context, tenantID string) (int, error)
	// FailStaleRunningJobs marks queued/running jobs whose updated_at is older than before
	// as failed (crash recovery so a tenant is not permanently blocked by ≤1 running job).
	FailStaleRunningJobs(ctx context.Context, tenantID string, before time.Time, errMsg string) (int, error)
	// ListJobs returns recent import/export jobs for a library (newest first).
	ListJobs(ctx context.Context, tenantID, libraryID string, limit int) ([]*DigitalAssetImportJob, error)

	UpsertSyncCursor(ctx context.Context, cur *DigitalAssetSyncCursor) error
	GetSyncCursor(ctx context.Context, tenantID, libraryID, userID, deviceID string) (*DigitalAssetSyncCursor, error)

	CreateSubmission(ctx context.Context, row *DigitalAssetSubmission) error
	GetSubmission(ctx context.Context, tenantID, submissionID string) (*DigitalAssetSubmission, error)
	ListSubmissions(ctx context.Context, filter DigitalAssetSubmissionFilter) ([]*DigitalAssetSubmission, int, error)
	UpdateSubmission(ctx context.Context, row *DigitalAssetSubmission) error
}

type User struct {
	ID                       string
	TenantID                 string
	Email                    string
	SN                       string
	Status                   string
	EnrollmentStatus         string
	SmartRoute               bool
	EmailVerified            bool
	EmailVerifiedAt          *time.Time
	BillingTimezone          string
	BillingTimezoneUpdatedAt *time.Time
	CreatedAt                time.Time
	// CreatedAtText is the users.created_at column. It stays set when
	// CreatedAt cannot be parsed, so a stored registration clock is not
	// dropped on the way to the admin card.
	CreatedAtText string `json:"-"`
	UpdatedAt     time.Time
}

type UserIdentity struct {
	ID         string
	TenantID   string
	UserID     string
	Type       string
	Value      string
	Verified   bool
	VerifiedAt *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

type UserEnrollment struct {
	ID        string
	TenantID  string
	Email     string
	Mobile    string
	Status    string
	Note      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type EmailBlockItem struct {
	ID        string
	TenantID  string
	Email     string
	Reason    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type InvitationCode struct {
	ID                   string
	TenantID             string
	Code                 string
	Status               string // "unused" | "used"
	UsedByEmail          string
	UsedAt               *time.Time
	ValidityDays         int // 0 = no expiry; >0 = validity days
	Exported             bool
	VIP                  bool
	LLMServiceGroupID    string
	LLMGrantDurationDays int
	LLMGrantCredits      float64
	CreatedAt            time.Time
}

type EmailInvite struct {
	ID        string
	TenantID  string
	Email     string
	Role      string
	Status    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// UserReferralCode is a durable, tenant-scoped personal invitation link. The
// plaintext code is never persisted: CodeHash is used for lookup and
// EncryptedCode only exists so the owner can retrieve their own link again.
type UserReferralCode struct {
	ID            string
	TenantID      string
	InviterUserID string
	CodeHash      string
	EncryptedCode string
	Status        string
	CreatedAt     time.Time
	RotatedAt     *time.Time
}

// UserReferral is the immutable attribution snapshot created after an invitee
// has completed registration. Credits and duration are copied from the rule at
// this point so later rule changes never alter historical rewards.
type UserReferral struct {
	ID             string
	TenantID       string
	ReferralCodeID string
	InviterUserID  string
	InviteeUserID  string
	Status         string
	RegisteredAt   time.Time
	ServiceGroupID string
	InviterCredits float64
	InviteeCredits float64
	DurationDays   int
	InviterGrantID string
	InviteeGrantID string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// UserReferralRegistrationIdempotency retains the completed public
// registration response long enough for network retries to be safe across Hub
// restarts and multiple Hub processes. KeyHash is deliberately opaque: raw
// Idempotency-Key header values are never stored.
type UserReferralRegistrationIdempotency struct {
	TenantID    string
	KeyHash     string
	Fingerprint string
	Status      int
	Payload     []byte
	ExpiresAt   time.Time
	CreatedAt   time.Time
}

// UserReferralRegistrationSession is a short-lived, browser-bound admission
// token for public referral registration. TokenHash, rather than the browser
// cookie value, is persisted so a database leak cannot replay a session.
type UserReferralRegistrationSession struct {
	TenantID      string
	TokenHash     string
	CodeHash      string
	ConfigEpoch   string
	UserAgentHash string
	// InviteeUserID and ReferralID are written only after the session has
	// completed a new-user registration. They make a short browser/desktop
	// retry recoverable without retaining a raw email or phone number.
	InviteeUserID string
	ReferralID    string
	CompletedAt   *time.Time
	ExpiresAt     time.Time
	CreatedAt     time.Time
}

// UserReferralRegistrationCleanupResult reports only short-lived public
// registration artifacts removed after their expiry. Referral attributions,
// their status history, and reward grants are deliberately never removed by
// this cleanup path because they are part of the tenant audit ledger.
type UserReferralRegistrationCleanupResult struct {
	IdempotencyRecords   int
	Sessions             int
	IdentityReservations int
	Handoffs             int
}

// UserReferralIdentityReservation pins an in-progress new-user identity to
// one referral code. It prevents two invitation flows from racing to attribute
// the same verified email or phone to different inviters.
type UserReferralIdentityReservation struct {
	TenantID     string
	IdentityHash string
	CodeHash     string
	SessionHash  string
	ReservedAt   time.Time
	ExpiresAt    time.Time
}

// UserReferralHandoff is an opaque, short-lived bridge from the browser
// invitation landing page to an installed desktop client. TokenHash is the
// only representation of the bearer token kept by Hub. The referral rule is
// snapshotted here so a later settings edit cannot change a registration that
// has already been handed off to the desktop application.
type UserReferralHandoff struct {
	TokenHash      string
	TenantID       string
	CodeHash       string
	ReferralCodeID string
	InviterUserID  string
	InviteeUserID  string
	ConfigEpoch    string
	ServiceGroupID string
	InviterCredits float64
	InviteeCredits float64
	DurationDays   int
	ExpiresAt      time.Time
	UsedAt         *time.Time
	CreatedAt      time.Time
}

// UserReferralStatusHistory is an append-only audit trail for attribution,
// reward delivery and administrator moderation. Reasons are captured only for
// actions which need an operator explanation.
type UserReferralStatusHistory struct {
	ID          string
	TenantID    string
	ReferralID  string
	FromStatus  string
	ToStatus    string
	Reason      string
	ActorUserID string
	CreatedAt   time.Time
}

type UserReferralInviterSummary struct {
	InviterUserID    string
	InviterEmail     string
	InviteeCount     int
	CreditsGranted   float64
	CreditsConsumed  float64
	LastRegisteredAt *time.Time
	InviterGrantIDs  []string
}

type UserReferralInvitee struct {
	ReferralID     string
	InviteeUserID  string
	InviteeEmail   string
	RegisteredAt   time.Time
	Status         string
	InviterCredits float64
	InviteeCredits float64
	InviterGrantID string
	InviteeGrantID string
}

type UserReferralFilter struct {
	TenantID      string
	InviterUserID string
	Search        string
	Offset        int
	Limit         int
}

// UserReferralDailyMetric is an aggregate operational counter. It deliberately
// contains no referral code, user, contact, IP, browser or device identifiers.
// The day is always stored as a UTC ISO-8601 date.
type UserReferralDailyMetric struct {
	TenantID string
	Date     string
	Event    string
	Count    int64
}

type Machine struct {
	ID               string
	TenantID         string
	UserID           string
	ClientID         string
	Name             string
	Alias            string
	Platform         string
	Hostname         string
	Arch             string
	AppVersion       string
	HeartbeatSec     int
	MachineTokenHash string
	Status           string
	LastSeenAt       *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type MachineMetadata struct {
	Name                 string
	Platform             string
	Hostname             string
	Arch                 string
	AppVersion           string
	HeartbeatIntervalSec int
}

// MachineLoginClient is the lightweight projection used by admin user cards
// to show the last client platform/version. It deliberately excludes
// credentials and machine identity so listing a tenant stays cheap.
type MachineLoginClient struct {
	UserID     string
	Platform   string
	AppVersion string
	LastSeenAt *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

type ViewerToken struct {
	ID        string
	TenantID  string
	UserID    string
	TokenHash string
	ExpiresAt time.Time
	CreatedAt time.Time
	RevokedAt *time.Time
}

type LoginToken struct {
	ID            string
	TenantID      string
	Email         string
	TokenHash     string
	PollTokenHash string
	Purpose       string
	ExpiresAt     time.Time
	ConsumedAt    *time.Time
	CreatedAt     time.Time
}

type Session struct {
	ID          string
	TenantID    string
	MachineID   string
	UserID      string
	Tool        string
	Title       string
	ProjectPath string
	Status      string
	SummaryJSON string
	PreviewText string
	OutputSeq   int64
	HostOnline  bool
	StartedAt   time.Time
	UpdatedAt   time.Time
	EndedAt     *time.Time
	ExitCode    *int
}

type UserDurationSummary struct {
	UserID          string
	UserEmail       string
	DurationSeconds int64
	OnlineSeconds   int64 // connection uptime from sessions (tie-breaker for ranking)
}

// UserDurationRange is one [Start, End) interval passed to a multi-range
// duration summary so one heartbeat scan can serve several ranking periods.
type UserDurationRange struct {
	Start time.Time
	End   time.Time
}

type UserTokenUsage struct {
	InputTokens       int64
	OutputTokens      int64
	CachedInputTokens int64
	CacheWriteTokens  int64
}

func (u UserTokenUsage) TotalTokens() int64 {
	return u.InputTokens + u.OutputTokens
}

type UserTokenSummary struct {
	UserID    string
	UserEmail string
	Usage     UserTokenUsage
}

type TenantRepository interface {
	Create(ctx context.Context, tenant *Tenant) error
	GetByID(ctx context.Context, id string) (*Tenant, error)
	GetBySlug(ctx context.Context, slug string) (*Tenant, error)
	List(ctx context.Context) ([]*Tenant, error)
	EnsureDefault(ctx context.Context) (*Tenant, error)
	DeleteByID(ctx context.Context, id string) error
}
type AdminUserRepository interface {
	Create(ctx context.Context, admin *AdminUser) error
	GetByUsername(ctx context.Context, username string) (*AdminUser, error)
	GetByUsernameScoped(ctx context.Context, username, scope, tenantID string) (*AdminUser, error)
	Count(ctx context.Context) (int, error)
	UpdatePassword(ctx context.Context, username, passwordHash string, updatedAt time.Time) error
	UpdatePasswordScoped(ctx context.Context, username, scope, tenantID, passwordHash string, updatedAt time.Time) error
	UpdateEmail(ctx context.Context, username, email string, updatedAt time.Time) error
	UpdateEmailScoped(ctx context.Context, username, scope, tenantID, email string, updatedAt time.Time) error
	DeleteAll(ctx context.Context) error
}

type SystemSettingsRepository interface {
	Set(ctx context.Context, key, valueJSON string) error
	Get(ctx context.Context, key string) (string, error)
}

type AdminAuditRepository interface {
	Create(ctx context.Context, log *AdminAuditLog) error
	List(ctx context.Context, filter AdminAuditLogFilter) ([]*AdminAuditLog, error)
}

type FailureEventLogRepository interface {
	Create(ctx context.Context, log *FailureEventLog) error
	List(ctx context.Context, filter FailureEventLogFilter) ([]*FailureEventLog, int, error)
}

type KnowledgeShareRepository interface {
	Create(ctx context.Context, share *KnowledgeShare) error
	List(ctx context.Context, filter KnowledgeShareFilter) ([]*KnowledgeShare, int, error)
	Get(ctx context.Context, knowledgeID string) (*KnowledgeShare, error)
	UpdateOwner(ctx context.Context, share *KnowledgeShare) error
	DeleteOwner(ctx context.Context, knowledgeID, tenantID, ownerUserID string, deletedAt time.Time) error
	ForceDelete(ctx context.Context, req KnowledgeShareForceDeleteRequest) error
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
	IncrementCounters(ctx context.Context, knowledgeID string, viewDelta, importDelta int64, at time.Time) error
}

type UserRepository interface {
	Create(ctx context.Context, user *User) error
	GetByID(ctx context.Context, id string) (*User, error)
	GetByEmail(ctx context.Context, email string) (*User, error)
	GetByTenantEmail(ctx context.Context, tenantID, email string) (*User, error)
	GetByTenantIdentity(ctx context.Context, tenantID, identityType, value string) (*User, error)
	ListIdentitiesByUser(ctx context.Context, tenantID, userID string) ([]*UserIdentity, error)
	UpsertIdentity(ctx context.Context, identity *UserIdentity) error
	List(ctx context.Context) ([]*User, error)
	ListByTenant(ctx context.Context, tenantID string) ([]*User, error)
	DeleteByEmail(ctx context.Context, email string) error
	DeleteByTenantEmail(ctx context.Context, tenantID, email string) error
	UpdateSmartRoute(ctx context.Context, userID string, enabled bool) error
	MarkEmailVerified(ctx context.Context, tenantID, email string) error
}

type EnrollmentRepository interface {
	Create(ctx context.Context, item *UserEnrollment) error
	GetPendingByEmail(ctx context.Context, email string) (*UserEnrollment, error)
	GetPendingByTenantEmail(ctx context.Context, tenantID string, email string) (*UserEnrollment, error)
	ListPending(ctx context.Context) ([]*UserEnrollment, error)
	ListPendingByTenant(ctx context.Context, tenantID string) ([]*UserEnrollment, error)
	ListAll(ctx context.Context) ([]*UserEnrollment, error)
	ListAllByTenant(ctx context.Context, tenantID string) ([]*UserEnrollment, error)
	Approve(ctx context.Context, id string, updatedAt time.Time) error
	Reject(ctx context.Context, id string, updatedAt time.Time) error
	UpdateMobile(ctx context.Context, id string, mobile string) error
	GetByMobile(ctx context.Context, mobile string) (*UserEnrollment, error)
	DeleteByTenantEmail(ctx context.Context, tenantID, email string) (int64, error)
}

type EmailBlocklistRepository interface {
	Create(ctx context.Context, item *EmailBlockItem) error
	DeleteByEmail(ctx context.Context, email string) error
	DeleteByTenantEmail(ctx context.Context, tenantID string, email string) error
	GetByEmail(ctx context.Context, email string) (*EmailBlockItem, error)
	GetByTenantEmail(ctx context.Context, tenantID string, email string) (*EmailBlockItem, error)
	List(ctx context.Context) ([]*EmailBlockItem, error)
	ListByTenant(ctx context.Context, tenantID string) ([]*EmailBlockItem, error)
}

type InvitationCodeRepository interface {
	Create(ctx context.Context, item *InvitationCode) error
	GetByID(ctx context.Context, id string) (*InvitationCode, error)
	GetByCode(ctx context.Context, code string) (*InvitationCode, error)
	GetByTenantCode(ctx context.Context, tenantID, code string) (*InvitationCode, error)
	GetByEmail(ctx context.Context, email string) (*InvitationCode, error)
	GetByTenantEmail(ctx context.Context, tenantID, email string) (*InvitationCode, error)
	List(ctx context.Context, status string, search string) ([]*InvitationCode, error)
	ListPaged(ctx context.Context, status string, search string, offset, limit int) ([]*InvitationCode, int, error)
	ListPagedByTenant(ctx context.Context, tenantID string, status string, search string, offset, limit int) ([]*InvitationCode, int, error)
	MarkUsed(ctx context.Context, id string, email string, usedAt time.Time) error
	Unbind(ctx context.Context, id string) error
	DeleteByID(ctx context.Context, id string) error
	DeleteByEmail(ctx context.Context, email string) (int64, error)
	DeleteByTenantEmail(ctx context.Context, tenantID, email string) (int64, error)
	ListUnused(ctx context.Context, exportedFilter string, vipOnly ...bool) ([]*InvitationCode, error)
	ListUnusedByTenant(ctx context.Context, tenantID, exportedFilter string, vipOnly ...bool) ([]*InvitationCode, error)
	MarkExported(ctx context.Context, ids []string) error
}

type EmailInviteRepository interface {
	Create(ctx context.Context, item *EmailInvite) error
	List(ctx context.Context) ([]*EmailInvite, error)
	ListByTenant(ctx context.Context, tenantID string) ([]*EmailInvite, error)
	GetByID(ctx context.Context, id string) (*EmailInvite, error)
	DeleteByID(ctx context.Context, id string) error
}

type UserReferralRepository interface {
	GetActiveCodeForInviter(ctx context.Context, tenantID, inviterUserID string) (*UserReferralCode, error)
	GetCodeByHash(ctx context.Context, tenantID, codeHash string) (*UserReferralCode, error)
	GetCodeByID(ctx context.Context, tenantID, codeID string) (*UserReferralCode, error)
	// ListActiveCodes returns encrypted source values only for the bounded
	// legacy case-folded lookup fallback. Callers must never expose them.
	ListActiveCodes(ctx context.Context, tenantID string) ([]*UserReferralCode, error)
	CreateCode(ctx context.Context, code *UserReferralCode) error
	RotateCode(ctx context.Context, tenantID, codeID string, rotatedAt time.Time) error
	// ReplaceActiveCode atomically retires the current active link and stores
	// replacement. It prevents a failed create from leaving an inviter without
	// a shareable link after they choose to rotate it.
	ReplaceActiveCode(ctx context.Context, tenantID, inviterUserID string, code *UserReferralCode, rotatedAt time.Time) error
	CreateReferral(ctx context.Context, referral *UserReferral) error
	GetReferralForInvitee(ctx context.Context, tenantID, inviteeUserID string) (*UserReferral, error)
	GetReferralByID(ctx context.Context, tenantID, referralID string) (*UserReferral, error)
	// ListReferralsForInvitees returns referral attributions for the supplied
	// users in one tenant. It is used by user-management lists to avoid one
	// database query per rendered user.
	ListReferralsForInvitees(ctx context.Context, tenantID string, inviteeUserIDs []string) (map[string]*UserReferral, error)
	UpdateRewardGrants(ctx context.Context, tenantID, referralID, status, inviterGrantID, inviteeGrantID string, updatedAt time.Time) error
	TransitionReferralStatus(ctx context.Context, tenantID string, referralID string, fromStatuses []string, toStatus string, updatedAt time.Time) (bool, error)
	GetRegistrationIdempotency(ctx context.Context, tenantID, keyHash string, now time.Time) (*UserReferralRegistrationIdempotency, error)
	SaveRegistrationIdempotency(ctx context.Context, item *UserReferralRegistrationIdempotency) error
	GetRegistrationSession(ctx context.Context, tenantID, tokenHash string, now time.Time) (*UserReferralRegistrationSession, error)
	SaveRegistrationSession(ctx context.Context, item *UserReferralRegistrationSession) error
	MarkRegistrationSessionCompleted(ctx context.Context, tenantID, tokenHash, inviteeUserID, referralID string, completedAt time.Time) error
	// ExpireReservedReferrals atomically transitions overdue review records to
	// expired and appends their reserved -> expired audit history. It returns
	// the affected IDs so callers can emit operational metrics without reading
	// a second time. Terminal and reward-pipeline statuses are never touched.
	ExpireReservedReferrals(ctx context.Context, tenantID string, before, updatedAt time.Time) ([]string, error)
	// CleanupExpiredRegistrationArtifacts removes only expired, hash-only,
	// short-lived public-registration state. It never removes referrals,
	// status history, referral codes, or reward grants.
	CleanupExpiredRegistrationArtifacts(ctx context.Context, before time.Time) (UserReferralRegistrationCleanupResult, error)
	ReserveIdentity(ctx context.Context, item *UserReferralIdentityReservation, now time.Time) (bool, error)
	GetIdentityReservation(ctx context.Context, tenantID, identityHash string, now time.Time) (*UserReferralIdentityReservation, error)
	ReleaseIdentityReservation(ctx context.Context, tenantID, identityHash, sessionHash string) error
	CreateHandoff(ctx context.Context, item *UserReferralHandoff) error
	GetHandoff(ctx context.Context, tokenHash string, now time.Time) (*UserReferralHandoff, error)
	ConsumeHandoff(ctx context.Context, tokenHash string, usedAt time.Time) (bool, error)
	CreateStatusHistory(ctx context.Context, item *UserReferralStatusHistory) error
	ListStatusHistory(ctx context.Context, tenantID, referralID string) ([]*UserReferralStatusHistory, error)
	CountInviterRewardedOnOrAfter(ctx context.Context, tenantID, inviterUserID string, start time.Time) (int, error)
	// ListRewardRecoveryCandidates returns durable referral attributions whose
	// reward grants can be safely replayed after a transient registry failure.
	// An empty limit requests the complete tenant-scoped recovery set.
	ListRewardRecoveryCandidates(ctx context.Context, tenantID string, limit int) ([]*UserReferral, error)
	IncrementDailyMetric(ctx context.Context, tenantID, event string, occurredAt time.Time) error
	// RecordRewardMetricEvent records a grant lifecycle observation exactly once
	// for the supplied event key. It also increments the matching daily metric
	// in the same durable operation, so retries and process restarts cannot
	// inflate referral-reward usage or expiry reporting.
	RecordRewardMetricEvent(ctx context.Context, tenantID, eventKey, event string, occurredAt time.Time) (bool, error)
	ListDailyMetrics(ctx context.Context, tenantID string, from, to time.Time) ([]*UserReferralDailyMetric, error)
	// ListReservedReferrals returns risk-reviewed referrals for the tenant in a
	// stable order. It powers the tenant administrator's approval work queue.
	ListReservedReferrals(ctx context.Context, tenantID string, offset, limit int) ([]*UserReferralInvitee, int, error)
	// ListReferralInviteesForReview returns all registrations associated with an
	// inviter, including referrals awaiting risk review and terminal audit
	// records. It is deliberately separate from ListInvitees, whose narrower
	// contract powers the user-facing successful-invitation history.
	ListReferralInviteesForReview(ctx context.Context, filter UserReferralFilter) ([]*UserReferralInvitee, int, error)
	ListInviterSummaries(ctx context.Context, filter UserReferralFilter) ([]*UserReferralInviterSummary, int, error)
	ListInvitees(ctx context.Context, filter UserReferralFilter) ([]*UserReferralInvitee, int, error)
}

type MachineRepository interface {
	Create(ctx context.Context, machine *Machine) error
	GetByID(ctx context.Context, id string) (*Machine, error)
	GetByUserAndClientID(ctx context.Context, userID, clientID string) (*Machine, error)
	ListByUserID(ctx context.Context, userID string) ([]*Machine, error)
	ListByTenant(ctx context.Context, tenantID string) ([]*Machine, error)
	ListAll(ctx context.Context) ([]*Machine, error)
	// ListLoginClientsByTenant returns only the client metadata needed by
	// admin user cards. Callers that need full machine records should use
	// ListByTenant instead.
	ListLoginClientsByTenant(ctx context.Context, tenantID string) ([]*MachineLoginClient, error)
	Delete(ctx context.Context, machineID string) error
	DeleteByUserID(ctx context.Context, userID string) (int64, error)
	DeleteByTenantUserID(ctx context.Context, tenantID, userID string) (int64, error)
	ForceDeleteByUserID(ctx context.Context, userID string) (int64, error)
	ForceDeleteByTenantUserID(ctx context.Context, tenantID, userID string) (int64, error)
	DeleteOffline(ctx context.Context) (int64, error)
	DeleteOfflineByTenant(ctx context.Context, tenantID string) (int64, error)
	DeleteOfflineByUserID(ctx context.Context, userID string) (int64, error)
	DeleteOfflineByTenantUserID(ctx context.Context, tenantID, userID string) (int64, error)
	UpdateMetadata(ctx context.Context, machineID string, metadata MachineMetadata) error
	UpdateStatus(ctx context.Context, machineID string, status string) error
	UpdateHeartbeat(ctx context.Context, machineID string, at time.Time) error
	UpdateTokenHash(ctx context.Context, machineID string, tokenHash string) error
	UpdateAlias(ctx context.Context, machineID string, alias string) error
	// ResetAllOnline sets status='offline' for every machine currently
	// marked 'online'. Called at Hub startup to clear stale state from
	// a previous unclean shutdown.
	ResetAllOnline(ctx context.Context) (int64, error)
}

type ViewerTokenRepository interface {
	Create(ctx context.Context, token *ViewerToken) error
	GetByTokenHash(ctx context.Context, tokenHash string) (*ViewerToken, error)
	ExtendExpiry(ctx context.Context, tokenID string, expiresAt time.Time) error
	RevokeByTokenHash(ctx context.Context, tokenHash string, revokedAt time.Time) error
	DeleteByUserID(ctx context.Context, userID string) (int64, error)
}

type LoginTokenRepository interface {
	Create(ctx context.Context, token *LoginToken) error
	GetByTokenHash(ctx context.Context, tokenHash string) (*LoginToken, error)
	GetByPollTokenHash(ctx context.Context, pollTokenHash string) (*LoginToken, error)
	GetPendingByEmail(ctx context.Context, email string) (*LoginToken, error)
	GetPendingByTenantEmail(ctx context.Context, tenantID string, email string) (*LoginToken, error)
	ListPending(ctx context.Context) ([]*LoginToken, error)
	ListPendingByTenant(ctx context.Context, tenantID string) ([]*LoginToken, error)
	RefreshToken(ctx context.Context, tokenID string, tokenHash string, pollTokenHash string) error
	Consume(ctx context.Context, tokenID string, consumedAt time.Time) error
}

type SessionRepository interface {
	Create(ctx context.Context, session *Session) error
	UpdateSummary(ctx context.Context, sessionID string, summaryJSON string, status string, updatedAt time.Time) error
	UpdatePreview(ctx context.Context, sessionID string, previewText string, outputSeq int64, updatedAt time.Time) error
	UpdateHostOnline(ctx context.Context, sessionID string, hostOnline bool, updatedAt time.Time) error
	Close(ctx context.Context, sessionID string, exitCode *int, endedAt time.Time, status string) error
	RecordUserTokenUsageSnapshot(ctx context.Context, tenantID, sourceID, userID string, usage UserTokenUsage, observedAt time.Time) error
	RecordHeartbeat(ctx context.Context, tenantID, machineID, userID string, at time.Time) error
	SummarizeUserTokenUsage(ctx context.Context, tenantID string, start, end time.Time) ([]UserTokenSummary, error)
	SummarizeUserDurations(ctx context.Context, tenantID string, start, end, now time.Time) ([]UserDurationSummary, error)
}

// WorkflowRepository persists intent-understanding sessions and workflow
// states for the workflow engine.
type WorkflowRepository interface {
	SaveUnderstandingSession(ctx context.Context, s *UnderstandingSessionRow) error
	GetActiveUnderstandingSession(ctx context.Context, userID string) (*UnderstandingSessionRow, error)
	DeleteUnderstandingSession(ctx context.Context, id string) error

	SaveWorkflowState(ctx context.Context, ws *WorkflowStateRow) error
	GetActiveWorkflowState(ctx context.Context, userID string) (*WorkflowStateRow, error)
	DeleteWorkflowState(ctx context.Context, id string) error

	CleanupExpired(ctx context.Context, olderThan time.Duration) error
}

// UnderstandingSessionRow is the persistence-level representation of an
// understanding session. JSON fields are stored as opaque strings to avoid
// import cycles with the im package.
type UnderstandingSessionRow struct {
	ID         string
	TenantID   string
	UserID     string
	IntentJSON string
	RoundsJSON string
	State      string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// WorkflowStateRow is the persistence-level representation of a workflow
// state. JSON fields are stored as opaque strings.
type WorkflowStateRow struct {
	ID               string
	TenantID         string
	UserID           string
	Type             string
	TemplateType     string
	IntentJSON       string
	CurrentPhase     string
	PhaseOutputsJSON string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type LLMPromptCacheEntry struct {
	CacheKey          string
	ProviderID        string
	Model             string
	Kind              string
	InputHash         string
	Payload           []byte
	PayloadBytes      int64
	CachedInputTokens int64
	CacheWriteTokens  int64
	HitCount          int64
	CreatedAt         time.Time
	AccessedAt        time.Time
	ExpiresAt         *time.Time
}

type LLMPromptCacheStats struct {
	Entries        int64
	TotalBytes     int64
	ExpiredEntries int64
	ExpiredBytes   int64
	TotalHits      int64
}

type LLMPromptCacheRepository interface {
	Get(ctx context.Context, cacheKey string) (*LLMPromptCacheEntry, error)
	Put(ctx context.Context, entry *LLMPromptCacheEntry) error
	Delete(ctx context.Context, cacheKey string) error
	Purge(ctx context.Context) (int64, error)
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
	TrimToBytes(ctx context.Context, maxBytes int64) (int64, error)
	// ListRecent returns entry metadata only; Payload is left nil so list
	// endpoints do not read response bodies. Callers that need the payload use Get.
	ListRecent(ctx context.Context, limit int) ([]*LLMPromptCacheEntry, error)
	Stats(ctx context.Context, now time.Time) (*LLMPromptCacheStats, error)
}

type LLMUsageRecord struct {
	ID             int64
	TenantID       string
	UserID         string
	Email          string
	ProviderID     string
	Model          string
	ServiceGroupID string
	WorkloadClass  string
	ClassSource    string
	Preview        string
	InputTokens    int64
	OutputTokens   int64
	TotalTokens    int64
	Credits        float64
	CreatedAt      time.Time
}

type LLMUsageRepository interface {
	Insert(ctx context.Context, rec *LLMUsageRecord) error
	ListByGroupClass(ctx context.Context, tenantID, groupID, class string) ([]LLMUsageRecord, error)
}

// LLMBillingSettlement is the immutable financial evidence for one finalized
// Hub request. Requested/DeductedMicrocredits are the authoritative fixed-point
// amounts. The eight directional float fields below are the frozen audit facts
// computed at settlement time — they document how the debit was composed and
// are never used to re-derive a charge.
type LLMBillingSettlement struct {
	TenantID               string
	RequestID              string
	UserID                 string
	Email                  string
	ProviderID             string
	ServiceGroupIDsJSON    string
	InputTokens            int64
	OutputTokens           int64
	RequestedMicrocredits  int64
	DeductedMicrocredits   int64
	ProviderMultiplier     float64
	BillingGroupMultiplier float64
	PricingJSON            string
	// The cache-direction usage legs and the four directional Credits/RMB
	// amounts are nullable columns appended after the table's initial shape.
	// Rows settled before the columns existed keep NULL; a NULL amount marks a
	// legacy debit without directional pricing and must never be backfilled
	// with recalculated values.
	CachedInputTokens  *int64
	CacheWriteTokens   *int64
	NormalInputCredits *float64
	CacheReadCredits   *float64
	CacheWriteCredits  *float64
	OutputCredits      *float64
	NormalInputCostRMB *float64
	CacheReadCostRMB   *float64
	CacheWriteCostRMB  *float64
	OutputCostRMB      *float64
	CreatedAt          time.Time
}

// Billing outbox event types (design §6.5). They are written in the same
// transaction as the state transition they describe; consumers de-duplicate
// on (tenant_id, request_id, event_type).
const (
	LLMBillingEventFinalized           = "BillingFinalized"
	LLMBillingEventDebtRaised          = "BillingDebtRaised"
	LLMBillingEventReservationReleased = "ReservationReleased"
)

// LLMBillingOutboxEvent is one durable billing state-transition fact. Payload
// is a small JSON document with non-sensitive settlement facts only (no
// prompt, completion, API key or quote token).
type LLMBillingOutboxEvent struct {
	TenantID  string
	RequestID string
	EventType string
	Payload   string
	CreatedAt time.Time
}

// LLMBillingLedgerRepository stores request-idempotent settlement facts in
// SQLite. It is an audit mirror while balances/grants remain in the legacy
// registry document; callers must not treat an audit insert as a balance
// mutation.
type LLMBillingLedgerRepository interface {
	// RecordSettlement persists the immutable settlement row and, in the same
	// transaction, any outbox events describing the transition. Both inserts
	// are idempotent: a replayed request leaves the stored facts unchanged.
	RecordSettlement(ctx context.Context, settlement *LLMBillingSettlement, events ...LLMBillingOutboxEvent) (inserted bool, err error)
	// RecordBillingEvents appends outbox events that have no settlement row of
	// their own (currently reservation releases). Inserts are idempotent on
	// (tenant_id, request_id, event_type).
	RecordBillingEvents(ctx context.Context, events ...LLMBillingOutboxEvent) error
	// PruneOutbox deletes outbox events older than the cutoff and returns the
	// number of rows removed. Retention bounds the queue while no consumer is
	// attached; a future consumer reconciles from the ledger, not from months
	// of stale events.
	PruneOutbox(ctx context.Context, before time.Time) (int64, error)
}

type Store struct {
	Tenants          TenantRepository
	Admins           AdminUserRepository
	System           SystemSettingsRepository
	AdminAudit       AdminAuditRepository
	FailureLogs      FailureEventLogRepository
	Users            UserRepository
	Enrollments      EnrollmentRepository
	EmailBlocks      EmailBlocklistRepository
	InvitationCodes  InvitationCodeRepository
	EmailInvites     EmailInviteRepository
	UserReferrals    UserReferralRepository
	Machines         MachineRepository
	ViewerTokens     ViewerTokenRepository
	LoginTokens      LoginTokenRepository
	Sessions         SessionRepository
	WorkflowRepo     WorkflowRepository
	LLMPromptCache   LLMPromptCacheRepository
	LLMUsage         LLMUsageRepository
	LLMUsageReports  LLMUsageReportRepository
	LLMBillingLedger LLMBillingLedgerRepository
	KnowledgeShares  KnowledgeShareRepository
	DigitalAssets    DigitalAssetRepository
}

// ---------------------------------------------------------------------------
// LLM endpoint access log
// ---------------------------------------------------------------------------

// The access log keeps a bounded window of the most recent requests, the
// number of requests every client address made and a lifetime counter of all
// requests the log ever saw.
const (
	// LLMEndpointAccessLogsKeepEntries is the number of access log entries
	// one tenant keeps. The oldest entries fall out of the window.
	LLMEndpointAccessLogsKeepEntries = 200
	// LLMEndpointAccessLogMaxIPCounts is the number of real client addresses
	// one tenant keeps. The requests of the addresses that do not fit are
	// summed into the synthetic bucket.
	LLMEndpointAccessLogMaxIPCounts = 1000
	// LLMEndpointAccessLogOtherIPBucket is the synthetic bucket that holds
	// the requests of the addresses that did not fit into the window. It is
	// not a unique address and must not inflate the unique address count.
	LLMEndpointAccessLogOtherIPBucket = "_other"
)

// LLMEndpointAccessLogEntry is one stored access log entry.
//
// The request body is by far the largest part of an entry (tens of kilobytes),
// so it lives in its own column and is read back only for the rows a caller
// actually displays.
type LLMEndpointAccessLogEntry struct {
	ID                string         `json:"id"`
	Email             string         `json:"email,omitempty"`
	ClientIP          string         `json:"client_ip,omitempty"`
	RequestedModel    string         `json:"requested_model,omitempty"`
	AuthorizedModel   string         `json:"authorized_model,omitempty"`
	ProviderID        string         `json:"provider_id,omitempty"`
	StatusCode        int            `json:"status_code"`
	ErrorCode         string         `json:"error_code,omitempty"`
	InputTokens       int64          `json:"input_tokens,omitempty"`
	OutputTokens      int64          `json:"output_tokens,omitempty"`
	TotalTokens       int64          `json:"total_tokens,omitempty"`
	CachedInputTokens int64          `json:"cached_input_tokens,omitempty"`
	CacheWriteTokens  int64          `json:"cache_write_tokens,omitempty"`
	CacheUsageSource  string         `json:"cache_usage_source,omitempty"`
	UsageAnomaly      string         `json:"usage_anomaly,omitempty"`
	PricingSource     string         `json:"pricing_source,omitempty"`
	InputCostRMB      float64        `json:"input_cost_rmb,omitempty"`
	OutputCostRMB     float64        `json:"output_cost_rmb,omitempty"`
	CacheReadCostRMB  float64        `json:"cache_read_cost_rmb,omitempty"`
	CacheWriteCostRMB float64        `json:"cache_write_cost_rmb,omitempty"`
	TotalCostRMB      float64        `json:"total_cost_rmb,omitempty"`
	CreditMultiplier  float64        `json:"credit_multiplier,omitempty"`
	Credits           float64        `json:"credits,omitempty"`
	BillingRecorded   bool           `json:"billing_recorded,omitempty"`
	RequestBytes      int            `json:"request_bytes,omitempty"`
	RequestBody       string         `json:"request_body,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
	Metadata          map[string]any `json:"metadata,omitempty"`
}

// LLMEndpointAccessLogBatch is one batch of access log facts.
//
// It carries three things that must move together: the entries, the number of
// requests per client address and the number of requests in total.
type LLMEndpointAccessLogBatch struct {
	// Entries are the log entries of the batch.
	Entries []LLMEndpointAccessLogEntry
	// IPCounts counts the requests per client address.
	IPCounts map[string]int64
	// TotalRequests is the number of requests the batch carries.
	TotalRequests int64
}

// LLMEndpointAccessLogState is the stored state of one tenant's access log.
type LLMEndpointAccessLogState struct {
	// TotalRequests is the lifetime request counter of the log. Pruning the
	// entries never resets it.
	TotalRequests int64
	// IPCounts counts the requests per client address.
	IPCounts map[string]int64
	// Entries are the entries of the keep window, oldest first. The request
	// body is not part of a state read: it is read back per displayed row.
	Entries []LLMEndpointAccessLogEntry
}

// FoldLLMEndpointAccessLogIPCounts sums the requests of the addresses that
// do not fit into the window into the synthetic bucket.
//
// The busiest addresses stay, the rest is summed up. The synthetic bucket is
// not a unique address: it must never inflate the unique address count.
func FoldLLMEndpointAccessLogIPCounts(counts map[string]int64) {
	if counts == nil {
		return
	}
	realIPs := len(counts)
	if _, ok := counts[LLMEndpointAccessLogOtherIPBucket]; ok {
		realIPs--
	}
	if realIPs <= LLMEndpointAccessLogMaxIPCounts {
		return
	}
	ips := make([]string, 0, realIPs)
	for ip := range counts {
		if ip == LLMEndpointAccessLogOtherIPBucket {
			continue
		}
		ips = append(ips, ip)
	}
	sort.Slice(ips, func(i, j int) bool {
		if counts[ips[i]] != counts[ips[j]] {
			return counts[ips[i]] > counts[ips[j]]
		}
		return ips[i] < ips[j]
	})
	var other int64
	for _, ip := range ips[LLMEndpointAccessLogMaxIPCounts:] {
		other += counts[ip]
		delete(counts, ip)
	}
	counts[LLMEndpointAccessLogOtherIPBucket] += other
}

// LLMEndpointAccessLogRepository stores the LLM endpoint access log as
// relational rows.
//
// The log used to live as one multi-megabyte JSON document inside
// system_settings, which forced every flush to parse the whole document and
// write it back. Rows make the flush incremental: only the new entries are
// written, and only the rows that fell out of the keep window are deleted.
type LLMEndpointAccessLogRepository interface {
	// AppendLLMEndpointAccessLogs stores one batch of access log facts of
	// one tenant.
	//
	// The entries, the per-address counters and the lifetime counter are
	// written in one transaction, and the keep window is applied inside it,
	// so a flush never rewrites the whole retained history.
	AppendLLMEndpointAccessLogs(ctx context.Context, tenantID string, batch LLMEndpointAccessLogBatch) error
	// ReplaceLLMEndpointAccessLogs replaces the whole stored state of one
	// tenant with the given batch.
	//
	// It runs in one transaction, so a half-written tenant is never visible.
	ReplaceLLMEndpointAccessLogs(ctx context.Context, tenantID string, batch LLMEndpointAccessLogBatch) error
	// LoadLLMEndpointAccessLogState reads the stored state of one tenant.
	//
	// The request bodies are not read: they are large, and a caller usually
	// shows one page of the log.
	LoadLLMEndpointAccessLogState(ctx context.Context, tenantID string) (*LLMEndpointAccessLogState, error)
	// LoadLLMEndpointAccessLogBodies reads the request bodies of the listed
	// entries of one tenant. An entry that does not exist has no body.
	LoadLLMEndpointAccessLogBodies(ctx context.Context, tenantID string, ids []string) (map[string]string, error)
	// ImportLLMEndpointAccessLogs imports the legacy JSON document of one
	// tenant into the tables and removes the legacy settings row, in one
	// transaction.
	//
	// The import never clears the tenant: an entry that is already stored
	// keeps its facts, and the counters keep the larger of the two values, so
	// a document that shows up after the first import is neither dropped nor
	// counted twice. A failed import leaves the legacy row untouched.
	ImportLLMEndpointAccessLogs(ctx context.Context, tenantID, sourceKey string, sourceBytes int, batch LLMEndpointAccessLogBatch) error
}
