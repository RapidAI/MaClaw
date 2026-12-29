package hubs

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"log"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/diagnostics"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/hubcluster"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/mail"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
	"golang.org/x/text/width"
)

var ErrHubUnauthorized = errors.New("hub unauthorized")
var ErrHubNotReadyOnNode = errors.New("hub not ready on node")
var ErrHubPendingConfirmation = errors.New("hub pending confirmation")
var ErrHubDisabled = errors.New("hub disabled")
var ErrEmailBlocked = errors.New("email blocked")
var ErrIPBlocked = errors.New("ip blocked")
var ErrInvalidConfirmationToken = errors.New("invalid confirmation token")
var ErrHubNotFound = errors.New("hub not found")
var ErrViewerMachineUnauthorized = errors.New("viewer machine unauthorized")
var ErrDigitalEmployeeQuotaDecrease = errors.New("digital employee quota cannot decrease")
var ErrDigitalEmployeeQuotaRequired = errors.New("digital employee quota must be greater than zero when enabled")
var ErrDigitalEmployeeYearsRequired = errors.New("digital employee authorization years must be at least one when enabled")
var ErrDigitalEmployeeTenantRequired = errors.New("tenant id is required for digital employee authorization")
var ErrDigitalEmployeeAuthorizationStoreUnavailable = errors.New("digital employee authorization store is unavailable")

func newHubsHTTPClient(timeout time.Duration) *http.Client {
	client := remote.NewHubHTTPClient()
	client.Timeout = timeout
	return client
}

var skillMarketAuthHTTPClient = newHubsHTTPClient(10 * time.Second)

const hubConfirmationPrefix = "hub_registration_confirm:"
const (
	systemKeyPublicBaseURL                       = "server_public_base_url"
	systemKeyTenantDigitalEmployeeAuthorizations = "tenant_digital_employee_authorizations"
	systemKeyHubAdminDisplayNames                = "hub_admin_display_names"
)
const adminDomainRoutePrefix = "hdr_admin_"
const adminUserLinkPrefix = "hul_admin_"

// hubTenantAdminLinkPrefix identifies administrator identities reported by a
// Hub itself.  They are deliberately distinct from ordinary user inventory
// links and from HubCenter administrator-maintained routing overrides.
const hubTenantAdminLinkPrefix = "hul_hub_admin_"

// adminMigrationUserLinkPrefix marks an administrator-approved ownership
// decision. Unlike a tenant-scoped maintenance link, it is exclusive for the
// identity and prevents an old Hub from reclaiming that email by resyncing a
// different tenant after a migration.
const adminMigrationUserLinkPrefix = "hul_admin_migration_"
const hubUserMigrationResponseBodyLimit = 128 << 20

type confirmationTokenRecord struct {
	TokenHash string `json:"token_hash"`
	ExpiresAt int64  `json:"expires_at"`
}

type confirmationTokenState struct {
	Tokens []confirmationTokenRecord `json:"tokens"`
}

type syncRecorder interface {
	SyncHubHeartbeat(ctx context.Context, hub *store.HubInstance)
	AppendBlockedEmail(ctx context.Context, item *store.BlockedEmail)
	DeleteBlockedEmail(ctx context.Context, email string)
	AppendBlockedIP(ctx context.Context, item *store.BlockedIP)
	DeleteBlockedIP(ctx context.Context, ip string)
	AppendHubInstance(ctx context.Context, item *store.HubInstance)
	DeleteHubInstance(ctx context.Context, hubID string)
	AppendHubDomainRoute(ctx context.Context, item *store.HubDomainRoute)
	DeleteHubDomainRoute(ctx context.Context, routeID string)
	AppendHubUserLink(ctx context.Context, item *store.HubUserLink)
	DeleteHubUserLink(ctx context.Context, linkID string)
	AppendInvitationCodeRoute(ctx context.Context, item *store.InvitationCodeRoute)
	DeleteInvitationCodeRoute(ctx context.Context, code string)
}

type hubUserLinkScopedDeleter interface {
	DeleteByHubTenantEmail(ctx context.Context, hubID, tenantID, email string) ([]*store.HubUserLink, error)
}

// RouteReconciliationResult summarizes a conservative stale-route sweep. A
// route is deleted only after its target Hub explicitly confirms that the user
// does not exist in that exact tenant; unavailable Hubs and administrator-owned
// routes are always retained.
type RouteReconciliationResult struct {
	Checked int `json:"checked"`
	Skipped int `json:"skipped"`
	Cleaned int `json:"cleaned"`
	Failed  int `json:"failed"`
}

type routeSnapshotRefresher interface {
	Rebuild(ctx context.Context) error
}

type transactionalUserMigrator interface {
	MigrateEmailToHub(ctx context.Context, email, fromHubID, sourceTenantID string, link *store.HubUserLink) ([]*store.HubUserLink, *store.HubUserLink, error)
}

type transactionalDomainMigrator interface {
	MigrateDomainToHub(ctx context.Context, domain, fromHubID, sourceTenantID string, route *store.HubDomainRoute) ([]*store.HubDomainRoute, error)
}

type transactionalDomainUserMigrator interface {
	MigrateDomainAndEmailPatternToHub(ctx context.Context, domain, pattern, fromHubID, sourceTenantID, toHubID, targetTenantID string, route *store.HubDomainRoute, now time.Time) ([]*store.HubDomainRoute, []*store.HubUserLink, []*store.HubUserLink, error)
}

type hubUserLinkByHubLister interface {
	ListByHubID(ctx context.Context, hubID string) ([]*store.HubUserLink, error)
}

// hubUserLinkBatchApplier applies a user-link diff in one transaction (P2-7):
// an inventory sync that adds or removes several links must not open one
// write transaction per link while holding the inventory lock.
type hubUserLinkBatchApplier interface {
	ApplyHubUserLinkChanges(ctx context.Context, deleteIDs []string, upserts []*store.HubUserLink) error
}

// hubUserLinkBatchEmailLister loads every link of many emails in one query so
// the per-email administrator-managed check does not scale with inventory
// size.
type hubUserLinkBatchEmailLister interface {
	ListByEmails(ctx context.Context, emails []string) ([]*store.HubUserLink, error)
}

type hubDomainRouteByHubLister interface {
	ListByHubID(ctx context.Context, hubID string) ([]*store.HubDomainRoute, error)
}

type hubDomainRouteByDomainLister interface {
	ListEnabledByDomain(ctx context.Context, domain string) ([]*store.HubDomainRoute, error)
}

type hubUserInventoryRefreshCandidateLister interface {
	ListUserInventoryRefreshCandidates(ctx context.Context) ([]*store.HubInstance, error)
}

type hubUserCountByTenantLister interface {
	ListUserCountsByHubTenant(ctx context.Context) ([]store.HubTenantUserCount, error)
}

type hubUserDomainByTenantLister interface {
	ListUserDomainsByHubTenant(ctx context.Context) ([]store.HubTenantUserDomain, error)
}

type hubUserFirstSeenLister interface {
	ListUserFirstSeen(ctx context.Context) ([]store.HubUserFirstSeen, error)
}

type EnterpriseMailDomainItem struct {
	HubID             string   `json:"hub_id"`
	HubName           string   `json:"hub_name"`
	BaseURL           string   `json:"base_url"`
	TenantID          string   `json:"tenant_id,omitempty"`
	TenantName        string   `json:"tenant_name,omitempty"`
	EnterpriseDomain  string   `json:"enterprise_domain"`
	EnterpriseDomains []string `json:"enterprise_domains,omitempty"`
	GuestDomains      []string `json:"guest_domains,omitempty"`
}

type hubUserMigrationSourceLinkLister interface {
	ListMigrationSourceLinks(ctx context.Context, pattern, fromHubID, sourceTenantID, excludeHubID string) ([]*store.HubUserLink, error)
}

type BlockedEmailRepository interface {
	GetByEmail(ctx context.Context, email string) (*store.BlockedEmail, error)
	Create(ctx context.Context, item *store.BlockedEmail) error
	DeleteByEmail(ctx context.Context, email string) error
	List(ctx context.Context) ([]*store.BlockedEmail, error)
}

type BlockedIPRepository interface {
	GetByIP(ctx context.Context, ip string) (*store.BlockedIP, error)
	Create(ctx context.Context, item *store.BlockedIP) error
	DeleteByIP(ctx context.Context, ip string) error
	List(ctx context.Context) ([]*store.BlockedIP, error)
}

type RegisterHubRequest struct {
	InstallationID string `json:"installation_id"`
	OwnerEmail     string `json:"owner_email"`
	// RecoverySecret proves possession of the existing Hub registration when a
	// local Hub database has been rebuilt. Installation IDs and emails are
	// identifiers, never credentials.
	RecoverySecret        string         `json:"recovery_secret,omitempty"`
	Name                  string         `json:"name"`
	Description           string         `json:"description"`
	BaseURL               string         `json:"base_url"`
	Host                  string         `json:"host"`
	Port                  int            `json:"port"`
	Visibility            string         `json:"visibility"`
	EnrollmentMode        string         `json:"enrollment_mode"`
	CorporateEmailDomain  string         `json:"corporate_email_domain,omitempty"`
	CorporateEmailDomains []string       `json:"corporate_email_domains,omitempty"`
	AcceptPublicSignup    *bool          `json:"accept_public_signup,omitempty"`
	Capabilities          map[string]any `json:"capabilities"`
	// Multi-domain Hub cluster registration fields (optional; backward-compatible).
	ClusterID          string   `json:"cluster_id,omitempty"`
	NodeID             string   `json:"node_id,omitempty"`
	ShardID            string   `json:"shard_id,omitempty"`
	NodeFQDN           string   `json:"node_fqdn,omitempty"`
	NodeRole           string   `json:"node_role,omitempty"`
	NodeRegion         string   `json:"node_region,omitempty"`
	NodePriority       int      `json:"node_priority,omitempty"`
	CanonicalPublicURL string   `json:"canonical_public_url,omitempty"`
	ClusterDomains     []string `json:"cluster_domains,omitempty"`
}

type RegisterHubResult struct {
	HubID               string                  `json:"hub_id"`
	HubSecret           string                  `json:"hub_secret"`
	PendingConfirmation bool                    `json:"pending_confirmation"`
	Message             string                  `json:"message,omitempty"`
	VisibilityLock      *HubVisibilityAuthority `json:"visibility_lock,omitempty"`
}

type HeartbeatHubUpdate struct {
	BaseURL               string
	Host                  string
	Port                  int
	Visibility            string
	EnrollmentMode        string
	CorporateEmailDomain  string
	CorporateEmailDomains []string
	AcceptPublicSignup    *bool
	Capabilities          map[string]any
	// InventoryDigestOnly marks a steady-state slim heartbeat that omits the
	// heavy inventory lists because the Hub's digest is unchanged since the
	// last full inventory this endpoint acknowledged.
	InventoryDigestOnly bool
}

// ViewerMachinePrincipal is the Hub-authenticated identity used when
// HubCenter creates a SkillMarket session for an enrolled desktop client.
type ViewerMachinePrincipal struct {
	TenantID  string `json:"tenant_id"`
	UserID    string `json:"user_id"`
	Email     string `json:"email"`
	MachineID string `json:"machine_id"`
}

type MigrateUserRequest struct {
	Email          string `json:"email"`
	TenantID       string `json:"tenant_id,omitempty"`
	SourceTenantID string `json:"source_tenant_id,omitempty"`
	TargetTenantID string `json:"target_tenant_id,omitempty"`
	FromHubID      string `json:"from_hub_id,omitempty"`
	ToHubID        string `json:"to_hub_id"`
}

type MigrateDomainRequest struct {
	Domain         string `json:"domain"`
	TenantID       string `json:"tenant_id,omitempty"`
	SourceTenantID string `json:"source_tenant_id,omitempty"`
	TargetTenantID string `json:"target_tenant_id,omitempty"`
	FromHubID      string `json:"from_hub_id,omitempty"`
	ToHubID        string `json:"to_hub_id"`
}

type MigrationResult struct {
	Mode           string   `json:"mode"`
	Email          string   `json:"email,omitempty"`
	Domain         string   `json:"domain,omitempty"`
	ToHubID        string   `json:"to_hub_id"`
	SourceTenantID string   `json:"source_tenant_id,omitempty"`
	TargetTenantID string   `json:"target_tenant_id,omitempty"`
	RemovedIDs     []string `json:"removed_ids,omitempty"`
	UpsertedIDs    []string `json:"upserted_ids,omitempty"`
}

type userMigrationSource struct {
	HubID    string
	TenantID string
	Emails   []string
}

type migrationTenantPair struct {
	SourceTenantID string
	TargetTenantID string
}

type remoteUserMigrationRequest struct {
	HubSecretHash string            `json:"hub_secret_hash"`
	TenantID      string            `json:"tenant_id,omitempty"`
	Emails        []string          `json:"emails,omitempty"`
	Users         []json.RawMessage `json:"users,omitempty"`
}

type remoteUserMigrationExportResponse struct {
	TenantID string            `json:"tenant_id,omitempty"`
	Users    []json.RawMessage `json:"users"`
}

type remoteUserDataPackage struct {
	TenantID string `json:"tenant_id,omitempty"`
	User     *struct {
		TenantID string `json:"tenant_id,omitempty"`
		Email    string `json:"email"`
	} `json:"user,omitempty"`
}

type RefreshUserInventoryResult struct {
	HubsRefreshed int      `json:"hubs_refreshed"`
	UsersIndexed  int      `json:"users_indexed"`
	HubsFailed    int      `json:"hubs_failed"`
	Errors        []string `json:"errors,omitempty"`
}
type HubUserDashboardItem struct {
	HubID                 string     `json:"hub_id"`
	TenantID              string     `json:"tenant_id,omitempty"`
	TenantName            string     `json:"tenant_name,omitempty"`
	HubName               string     `json:"hub_name"`
	BaseURL               string     `json:"base_url"`
	Status                string     `json:"status"`
	IsDisabled            bool       `json:"is_disabled"`
	UserCount             int        `json:"user_count"`
	MachineCount          int        `json:"machine_count"`
	CorporateEmailDomain  string     `json:"corporate_email_domain"`
	CorporateEmailDomains []string   `json:"corporate_email_domains,omitempty"`
	GuestDomains          []string   `json:"guest_domains,omitempty"`
	AcceptPublicSignup    bool       `json:"accept_public_signup"`
	SignupMode            string     `json:"signup_mode"`
	LastSeenAt            *time.Time `json:"last_seen_at,omitempty"`
}

type UserRegistrationBucket struct {
	Period string `json:"period"`
	Count  int    `json:"count"`
}

type UserRegistrationHubReport struct {
	HubID        string                   `json:"hub_id"`
	TenantID     string                   `json:"tenant_id,omitempty"`
	TenantName   string                   `json:"tenant_name,omitempty"`
	HubName      string                   `json:"hub_name"`
	BaseURL      string                   `json:"base_url"`
	TotalUsers   int                      `json:"total_users"`
	DailyTotal   int                      `json:"daily_total"`
	MonthlyTotal int                      `json:"monthly_total"`
	Daily        []UserRegistrationBucket `json:"daily"`
	Monthly      []UserRegistrationBucket `json:"monthly"`
}

type UserRegistrationReport struct {
	TotalUsers   int                         `json:"total_users"`
	DailyTotal   int                         `json:"daily_total"`
	MonthlyTotal int                         `json:"monthly_total"`
	Daily        []UserRegistrationBucket    `json:"daily"`
	Monthly      []UserRegistrationBucket    `json:"monthly"`
	Hubs         []UserRegistrationHubReport `json:"hubs"`
}

type Service struct {
	registrationMu sync.Mutex
	// tenantAdminInventoryMu serializes direct administrator updates with
	// heartbeat inventory reconciliation. This makes the revision comparison
	// below a real ordering barrier rather than a best-effort observation.
	tenantAdminInventoryMu sync.Mutex

	hubs                 store.HubRepository
	links                store.HubUserLinkRepository
	routes               store.HubDomainRouteRepository
	blockedEmails        BlockedEmailRepository
	blockedIPs           BlockedIPRepository
	invitationCodeRoutes store.InvitationCodeRouteRepository
	settings             store.SystemSettingsRepository
	mailer               mail.Mailer
	publicBaseURL        string
	client               *http.Client
	sync                 syncRecorder
	refresher            routeSnapshotRefresher
	recorder             *diagnostics.FailureEventRecorder

	// heartbeatWriteThrottle tracks the last time UpdateHeartbeat was actually
	// written to SQLite for each hub. Heartbeats arriving within
	// heartbeatWriteInterval of the last write are skipped to reduce disk IO.
	heartbeatWriteThrottle sync.Map // map[hubID string]time.Time
	heartbeatWriteInterval time.Duration

	// knownPolicyHubs caches hub IDs whose registration policy already exists
	// in the database, eliminating repeated SELECT queries on every heartbeat.
	knownPolicyHubs sync.Map // map[hubID string]struct{}

	// routesDirty signals that hub routing data has changed and the in-memory
	// route table should be rebuilt. When false, refreshRoutes is a no-op.
	routesDirty atomic.Bool

	// hubInstanceFingerprints caches the last non-timestamp fingerprint sent
	// to HA for each hub, so a heartbeat that only refreshes last_seen_at does
	// not append an empty BEGIN IMMEDIATE op on every tick.
	hubInstanceFingerprints sync.Map // map[hubID string]string

	// authCache caches hub secret digests and disabled flags for VerifyHubSecret.
	// Writes and HA-applied hub changes invalidate entries via InvalidateHubAuth.
	authCache hubAuthCache

	// clusterStore optionally tracks multi-domain physical endpoints bound to one logical hub_id.
	clusterStore *hubcluster.Store
}

func (s *Service) SetClusterStore(cs *hubcluster.Store) {
	s.clusterStore = cs
}

func (s *Service) bindClusterRegistration(ctx context.Context, hubID string, req RegisterHubRequest) {
	if s == nil || s.clusterStore == nil {
		return
	}
	if strings.TrimSpace(req.ClusterID) == "" && len(req.ClusterDomains) == 0 && strings.TrimSpace(req.NodeID) == "" && strings.TrimSpace(req.CanonicalPublicURL) == "" {
		return
	}
	_ = s.clusterStore.BindClusterRegistration(ctx, hubcluster.ClusterRegistrationBinding{
		HubID:              hubID,
		ClusterID:          req.ClusterID,
		NodeID:             req.NodeID,
		ShardID:            req.ShardID,
		FQDN:               req.NodeFQDN,
		BaseURL:            normalizeHubBaseURL(req.BaseURL),
		CanonicalPublicURL: normalizeHubBaseURL(req.CanonicalPublicURL),
		ClusterDomains:     req.ClusterDomains,
		Role:               req.NodeRole,
		Region:             req.NodeRegion,
		Priority:           req.NodePriority,
	})
}

func NewService(hubs store.HubRepository, links store.HubUserLinkRepository, routes store.HubDomainRouteRepository, blockedEmails BlockedEmailRepository, blockedIPs BlockedIPRepository, settings store.SystemSettingsRepository, mailer mail.Mailer, publicBaseURL string) *Service {
	return &Service{
		hubs:                   hubs,
		links:                  links,
		routes:                 routes,
		blockedEmails:          blockedEmails,
		blockedIPs:             blockedIPs,
		settings:               settings,
		mailer:                 mailer,
		publicBaseURL:          strings.TrimRight(strings.TrimSpace(publicBaseURL), "/"),
		client:                 newHubsHTTPClient(30 * time.Second),
		heartbeatWriteInterval: 5 * time.Minute,
	}
}

func (s *Service) SetSyncRecorder(recorder syncRecorder) {
	s.sync = recorder
}

func (s *Service) SetRouteSnapshotRefresher(refresher routeSnapshotRefresher) {
	s.refresher = refresher
	// Mark dirty so the next refreshRoutes call triggers an initial Rebuild.
	// This covers the startup path where routing data exists in the DB but
	// the in-memory route table hasn't been populated yet.
	s.markRoutesDirty()
}

func (s *Service) SetFailureEventRecorder(recorder *diagnostics.FailureEventRecorder) {
	s.recorder = recorder
}

func (s *Service) SetInvitationCodeRoutes(repo store.InvitationCodeRouteRepository) {
	s.invitationCodeRoutes = repo
}

// updateHubRegistration persists a hub row and invalidates the cached
// credential. Any UpdateRegistration can rotate HubSecretHash or alter
// status/disabled, so the auth cache must not outlive it.
func (s *Service) updateHubRegistration(ctx context.Context, hub *store.HubInstance) error {
	if err := s.hubs.UpdateRegistration(ctx, hub); err != nil {
		return err
	}
	if hub != nil {
		s.InvalidateHubAuth(hub.ID)
	}
	return nil
}

// verifyHubSecret validates that the hub exists, is active, and the secret matches.
// The credential lookup goes through authCache (TTL 30s, invalidated on hub
// writes and HA-applied changes) so the per-request Hub-facing LLM calls do
// not each pay a SQLite GetByID.
func (s *Service) verifyHubSecret(ctx context.Context, hubID, rawSecret string) error {
	hubID = strings.TrimSpace(hubID)
	if hubID == "" || rawSecret == "" {
		return ErrHubUnauthorized
	}
	entry, err := s.verifyHubSecretCached(ctx, hubID)
	if err != nil {
		return err
	}
	// P0 (2026-09-09 review): an empty secret must never satisfy the check.
	// The previous `hub.HubSecretHash != hashToken(rawSecret)` alone also
	// rejects empty, but only because no hub is registered with an empty
	// hash; making the empty case explicit keeps the guard correct even if a
	// record is ever created without a secret. Compare the digests in
	// constant time so a mismatched prefix cannot be timed from the response.
	storedHash := entry.secretHash
	providedHash := hashToken(rawSecret)
	if rawSecret == "" || len(storedHash) != len(providedHash) || subtle.ConstantTimeCompare([]byte(storedHash), []byte(providedHash)) != 1 {
		return ErrHubUnauthorized
	}
	if entry.disabled {
		return ErrHubUnauthorized
	}
	return nil
}

// VerifyHubSecret validates a Hub machine secret for Hub-facing APIs.
func (s *Service) VerifyHubSecret(ctx context.Context, hubID, rawSecret string) error {
	return s.verifyHubSecret(ctx, hubID, rawSecret)
}

// OriginIsRegisteredHub reports whether origin is the base URL of a hub that
// center still allows to serve. A disabled hub is not trusted.
func (s *Service) OriginIsRegisteredHub(ctx context.Context, origin string) (bool, error) {
	if s == nil || s.hubs == nil {
		return false, nil
	}
	parsed, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || parsed.Hostname() == "" {
		return false, nil
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false, nil
	}
	host := strings.ToLower(parsed.Hostname())
	port := 0
	if raw := parsed.Port(); raw != "" {
		port, _ = strconv.Atoi(raw)
	} else if parsed.Scheme == "https" {
		port = 443
	} else {
		port = 80
	}
	hub, err := s.hubs.GetByEndpoint(ctx, host, port, strings.TrimRight(parsed.String(), "/"))
	if err != nil {
		return false, err
	}
	if hub == nil && s.clusterStore != nil {
		hubID, err := s.clusterStore.ResolveHubIDByOrigin(ctx, origin)
		if err != nil {
			return false, err
		}
		if hubID != "" {
			hub, err = s.hubs.GetByID(ctx, hubID)
			if err != nil {
				return false, err
			}
		}
	}
	if hub == nil || hub.IsDisabled || hub.Status == "disabled" {
		return false, nil
	}
	return true, nil
}

// ValidateHubID confirms that a Hub still exists and is enabled without
// requiring its machine secret. It is intended for administrator-scoped
// control-plane writes; Hub-facing APIs must continue to use VerifyHubSecret.
func (s *Service) ValidateHubID(ctx context.Context, hubID string) error {
	if s == nil || s.hubs == nil {
		return ErrHubUnauthorized
	}
	hubID = strings.TrimSpace(hubID)
	if hubID == "" {
		return ErrHubUnauthorized
	}
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return err
	}
	if hub == nil || hub.IsDisabled || hub.Status == "disabled" {
		return ErrHubUnauthorized
	}
	return nil
}

const deviceCredentialBackupSettingPrefix = "hub_device_credentials:"

// deviceCredentialBackupSnapshotMaxBytes bounds direct service callers too;
// HTTP requests are separately limited because JSON escaping adds envelope
// overhead. Keeping both limits protects stores used outside the router.
const deviceCredentialBackupSnapshotMaxBytes = 16 << 20

// SaveDeviceCredentialBackup stores an opaque encrypted-in-transit snapshot of
// hardware bearer bindings. Hub Center associates it with the stable Hub ID;
// it never interprets or exposes individual device tokens.
func (s *Service) SaveDeviceCredentialBackup(ctx context.Context, hubID, rawSecret, snapshot string) error {
	if err := s.verifyHubSecret(ctx, hubID, rawSecret); err != nil {
		return err
	}
	if strings.TrimSpace(snapshot) == "" {
		return errors.New("device credential snapshot is required")
	}
	if len(snapshot) > deviceCredentialBackupSnapshotMaxBytes {
		return fmt.Errorf("device credential snapshot exceeds %d bytes", deviceCredentialBackupSnapshotMaxBytes)
	}
	if s.settings == nil {
		return errors.New("device credential backup is unavailable")
	}
	return s.settings.Set(ctx, deviceCredentialBackupSettingPrefix+strings.TrimSpace(hubID), snapshot)
}

// LoadDeviceCredentialBackup returns a Hub's opaque hardware-binding snapshot.
// It requires the current Hub secret, so Hub Center cannot leak it to a party
// that only knows the installation or Hub ID.
func (s *Service) LoadDeviceCredentialBackup(ctx context.Context, hubID, rawSecret string) (string, bool, error) {
	if err := s.verifyHubSecret(ctx, hubID, rawSecret); err != nil {
		return "", false, err
	}
	if s.settings == nil {
		return "", false, errors.New("device credential backup is unavailable")
	}
	snapshot, err := s.settings.Get(ctx, deviceCredentialBackupSettingPrefix+strings.TrimSpace(hubID))
	if err != nil {
		return "", false, err
	}
	return snapshot, strings.TrimSpace(snapshot) != "", nil
}

// SyncInvitationCodes registers invitation codes for routing to this hub.
// Called by Hub when new codes are generated. replicate publishes the change
// to peer HubCenter nodes; replica writes only update this node.
func (s *Service) SyncInvitationCodes(ctx context.Context, hubID, hubSecret string, codes []string, tenantID string, replicate bool) error {
	if err := s.verifyHubSecret(ctx, hubID, hubSecret); err != nil {
		return err
	}
	if s.invitationCodeRoutes == nil {
		return nil
	}
	tenantID = normalizeHubSyncTenantID(tenantID)
	hubID = strings.TrimSpace(hubID)
	changed := false
	for _, code := range codes {
		code = strings.TrimSpace(strings.ToUpper(code))
		if code == "" {
			continue
		}
		existing, err := s.invitationCodeRoutes.GetByCode(ctx, code)
		if err != nil {
			return fmt.Errorf("load invitation code route: %w", err)
		}
		// A consumed route must stay consumed. Heartbeat reconciliation resends
		// every unused hub code, and reopening a used code would let a second
		// identity register with it.
		if existing != nil && strings.TrimSpace(existing.UsedByEmail) != "" {
			continue
		}
		routeChanged := existing == nil ||
			strings.TrimSpace(existing.HubID) != hubID ||
			normalizeHubSyncTenantID(existing.TenantID) != tenantID
		if !routeChanged {
			continue
		}
		if err := s.invitationCodeRoutes.Upsert(ctx, code, hubID, tenantID); err != nil {
			return fmt.Errorf("upsert invitation code route: %w", err)
		}
		changed = true
		if replicate && s.sync != nil {
			createdAt := time.Now().UTC()
			if existing != nil && !existing.CreatedAt.IsZero() {
				createdAt = existing.CreatedAt
			}
			s.sync.AppendInvitationCodeRoute(ctx, &store.InvitationCodeRoute{
				Code:      code,
				HubID:     hubID,
				TenantID:  tenantID,
				CreatedAt: createdAt,
			})
		}
	}
	if changed && s.refresher != nil {
		s.refresher.Rebuild(ctx)
	}
	return nil
}

// DeleteInvitationCodes removes invitation code routes for this hub.
// Called by Hub when codes are consumed/deleted. replicate publishes the
// change to peer HubCenter nodes; replica writes only update this node.
func (s *Service) DeleteInvitationCodes(ctx context.Context, hubID, hubSecret string, codes []string, replicate bool, usedByEmailOpt ...string) error {
	if err := s.verifyHubSecret(ctx, hubID, hubSecret); err != nil {
		return err
	}
	if s.invitationCodeRoutes == nil {
		return nil
	}
	hubID = strings.TrimSpace(hubID)
	usedByEmail := ""
	if len(usedByEmailOpt) > 0 {
		usedByEmail = strings.TrimSpace(strings.ToLower(usedByEmailOpt[0]))
	}
	changed := false
	for _, code := range codes {
		code = strings.TrimSpace(strings.ToUpper(code))
		if code == "" {
			continue
		}
		if usedByEmail != "" {
			// Mark as used instead of deleting — preserves the route for
			// subsequent lookups and shows the bound email in admin panel.
			existing, err := s.invitationCodeRoutes.GetByCode(ctx, code)
			if err != nil {
				return fmt.Errorf("load invitation code route: %w", err)
			}
			if existing != nil && strings.EqualFold(strings.TrimSpace(existing.UsedByEmail), usedByEmail) {
				continue
			}
			item := &store.InvitationCodeRoute{Code: code, HubID: hubID, UsedByEmail: usedByEmail, CreatedAt: time.Now().UTC()}
			if existing != nil {
				if strings.TrimSpace(existing.HubID) != "" {
					item.HubID = strings.TrimSpace(existing.HubID)
				}
				item.TenantID = normalizeHubSyncTenantID(existing.TenantID)
				if !existing.CreatedAt.IsZero() {
					item.CreatedAt = existing.CreatedAt
				}
			}
			if err := s.invitationCodeRoutes.Save(ctx, item); err != nil {
				return fmt.Errorf("mark invitation code used: %w", err)
			}
			changed = true
			if replicate && s.sync != nil {
				s.sync.AppendInvitationCodeRoute(ctx, item)
			}
			continue
		}
		existing, err := s.invitationCodeRoutes.GetByCode(ctx, code)
		if err != nil {
			return fmt.Errorf("load invitation code route: %w", err)
		}
		if existing == nil {
			continue
		}
		if err := s.invitationCodeRoutes.DeleteByCode(ctx, code); err != nil {
			return fmt.Errorf("delete invitation code route: %w", err)
		}
		changed = true
		if replicate && s.sync != nil {
			s.sync.DeleteInvitationCodeRoute(ctx, code)
		}
	}
	if changed && s.refresher != nil {
		s.refresher.Rebuild(ctx)
	}
	return nil
}

func (s *Service) recordFailure(ctx context.Context, category, eventCode, message, entityID, email, clientIP string, details map[string]any) {
	if s == nil || s.recorder == nil {
		return
	}
	tenantID := ""
	if raw, ok := details["tenant_id"]; ok {
		tenantID = strings.TrimSpace(fmt.Sprint(raw))
	}
	s.recorder.Record(ctx, diagnostics.FailureEventInput{
		TenantID:  tenantID,
		Category:  category,
		EventCode: eventCode,
		Message:   message,
		EntityID:  entityID,
		Email:     email,
		ClientIP:  clientIP,
		Details:   details,
	})
}

func (s *Service) RegisterHub(ctx context.Context, req RegisterHubRequest) (*RegisterHubResult, error) {
	return s.RegisterHubFromIP(ctx, req, "")
}

func (s *Service) RegisterHubFromIP(ctx context.Context, req RegisterHubRequest, clientIP string) (*RegisterHubResult, error) {
	ownerEmail := normalizeEmail(req.OwnerEmail)
	if err := s.checkEmailAllowed(ctx, ownerEmail); err != nil {
		return nil, err
	}
	if err := s.checkIPAllowed(ctx, clientIP); err != nil {
		return nil, err
	}
	locked := false
	unlockRegistration := func() {
		if locked {
			locked = false
			s.registrationMu.Unlock()
		}
	}
	s.registrationMu.Lock()
	locked = true
	defer unlockRegistration()

	now := time.Now()
	rawSecret, err := randomToken()
	if err != nil {
		return nil, err
	}
	installationID := strings.TrimSpace(req.InstallationID)
	corporateEmailDomains := normalizeCorporateEmailDomains(req.CorporateEmailDomains)
	corporateEmailDomain := normalizeCorporateEmailDomain(req.CorporateEmailDomain)
	if len(corporateEmailDomains) == 0 && corporateEmailDomain != "" {
		corporateEmailDomains = []string{corporateEmailDomain}
	}
	if len(corporateEmailDomains) > 0 {
		corporateEmailDomain = corporateEmailDomains[0]
	}
	capabilities := capabilitiesWithCorporateEmailDomains(req.Capabilities, corporateEmailDomains, corporateEmailDomain)
	capJSON, err := json.Marshal(capabilities)
	if err != nil {
		return nil, err
	}
	visibility := normalizeVisibility(req.Visibility)
	acceptPublicSignup := explicitPublicSignupOrDefault(req.AcceptPublicSignup)

	completeExistingRegistration := func(existing *store.HubInstance) (*RegisterHubResult, error) {
		if existing.IsDisabled {
			return nil, ErrHubDisabled
		}
		// A still-pending initial registration has no active recovery data and
		// remains retryable. Once confirmed, changing its endpoint or rotating its
		// secret requires proof of the existing Hub credential.
		if existing.Status != "pending_confirmation" && (strings.TrimSpace(req.RecoverySecret) == "" || existing.HubSecretHash != hashToken(strings.TrimSpace(req.RecoverySecret))) {
			return nil, ErrHubUnauthorized
		}
		result, err := s.updateRegisteredHub(ctx, existing, req, ownerEmail, rawSecret, string(capJSON), capabilities, corporateEmailDomains, corporateEmailDomain, visibility, acceptPublicSignup, now)
		if err != nil {
			return nil, err
		}
		s.bindClusterRegistration(ctx, existing.ID, req)
		if !result.PendingConfirmation {
			unlockRegistration()
			return result, nil
		}
		confirmURL, ready := s.preparePendingConfirmation(ctx, existing.ID)
		unlockRegistration()
		result.Message = s.sendPendingConfirmation(ctx, existing.ID, existing.OwnerEmail, existing.Name, confirmURL, ready)
		return result, nil
	}

	if s.clusterStore != nil && strings.TrimSpace(req.ClusterID) != "" {
		if boundHubID, err := s.clusterStore.ResolveHubIDByClusterID(ctx, req.ClusterID); err == nil && boundHubID != "" {
			if existing, err := s.hubs.GetByID(ctx, boundHubID); err == nil && existing != nil {
				if !strings.EqualFold(strings.TrimSpace(existing.OwnerEmail), ownerEmail) {
					return nil, ErrHubUnauthorized
				}
				// Sibling node joining an already-confirmed cluster Hub: verify the shared
				// cluster RecoverySecret and bind this node's endpoint/domains WITHOUT rotating
				// HubSecretHash or overwriting the cluster's canonical BaseURL/InstallationID.
				if existing.Status != "pending_confirmation" && strings.TrimSpace(req.NodeID) != "" {
					if existing.IsDisabled {
						return nil, ErrHubDisabled
					}
					recSecret := strings.TrimSpace(req.RecoverySecret)
					if recSecret == "" || existing.HubSecretHash != hashToken(recSecret) {
						return nil, ErrHubUnauthorized
					}
					s.bindClusterRegistration(ctx, existing.ID, req)
					s.refreshRoutesForce(ctx)
					visibilityLock, _ := s.HubVisibilityAuthority(ctx, existing.ID)
					unlockRegistration()
					return &RegisterHubResult{
						HubID:               existing.ID,
						HubSecret:           recSecret,
						PendingConfirmation: false,
						Message:             "Cluster node registered under existing Hub",
						VisibilityLock:      visibilityLock,
					}, nil
				}
				return completeExistingRegistration(existing)
			}
		}
	}
	if installationID != "" {
		existing, err := s.hubs.GetByInstallationID(ctx, installationID)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return completeExistingRegistration(existing)
		}
	}
	if existing, err := s.findHubByRegistrationEndpoint(ctx, req); err != nil {
		return nil, err
	} else if existing != nil {
		return completeExistingRegistration(existing)
	}

	hub := &store.HubInstance{
		ID:                     newID("hub"),
		InstallationID:         installationID,
		HubOrigin:              "self_hosted",
		DefaultSignupScope:     "domain_restricted",
		OwnerEmail:             ownerEmail,
		Name:                   strings.TrimSpace(req.Name),
		Description:            strings.TrimSpace(req.Description),
		BaseURL:                normalizeHubBaseURL(req.BaseURL),
		Host:                   normalizeHubHost(req.Host),
		Port:                   req.Port,
		Visibility:             visibility,
		EnrollmentMode:         normalizeEnrollmentMode(req.EnrollmentMode),
		CorporateEmailDomain:   corporateEmailDomain,
		AcceptPublicSignup:     acceptPublicSignup,
		Status:                 "pending_confirmation",
		IsDisabled:             false,
		DisabledReason:         "",
		CapabilitiesJSON:       string(capJSON),
		RegistrationPolicyJSON: "{}",
		HubSecretHash:          hashToken(rawSecret),
		LastSeenAt:             &now,
		CreatedAt:              now,
		UpdatedAt:              now,
	}

	if err := s.hubs.Create(ctx, hub); err != nil {
		if isUniqueConstraintError(err) {
			if existing, lookupErr := s.findHubByRegistrationIdentity(ctx, installationID, req); lookupErr != nil {
				return nil, lookupErr
			} else if existing != nil {
				return completeExistingRegistration(existing)
			}
		}
		return nil, err
	}
	s.bindClusterRegistration(ctx, hub.ID, req)
	s.recordHubInstance(ctx, hub)
	if err := s.syncOwnerLink(ctx, hub.ID, hub.OwnerEmail, now); err != nil {
		return nil, err
	}
	if err := s.syncDomainRoutes(ctx, hub, corporateEmailDomains, now); err != nil {
		return nil, err
	}
	if err := s.syncHubUserInventoriesFromCapabilities(ctx, hub.ID, capabilities, now); err != nil {
		return nil, err
	}
	if err := s.ensureDefaultHubRegistrationPolicy(ctx, hub.ID); err != nil {
		return nil, err
	}
	s.refreshRoutesForce(ctx)
	confirmURL, ready := s.preparePendingConfirmation(ctx, hub.ID)
	unlockRegistration()
	message := s.sendPendingConfirmation(ctx, hub.ID, hub.OwnerEmail, hub.Name, confirmURL, ready)
	return &RegisterHubResult{HubID: hub.ID, HubSecret: rawSecret, PendingConfirmation: true, Message: message}, nil
}

func (s *Service) findHubByRegistrationIdentity(ctx context.Context, installationID string, req RegisterHubRequest) (*store.HubInstance, error) {

	if installationID != "" {
		existing, err := s.hubs.GetByInstallationID(ctx, installationID)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			return existing, nil
		}
	}
	return s.findHubByRegistrationEndpoint(ctx, req)
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint failed")
}

func (s *Service) updateRegisteredHub(ctx context.Context, existing *store.HubInstance, req RegisterHubRequest, ownerEmail, rawSecret, capabilitiesJSON string, capabilities map[string]any, corporateEmailDomains []string, corporateEmailDomain, visibility string, acceptPublicSignup bool, now time.Time) (*RegisterHubResult, error) {
	if existing.IsDisabled {
		return nil, ErrHubDisabled
	}

	// Possession of the pre-rebuild Hub credential was verified by RegisterHub.
	// Do not make an already-confirmed Hub wait for another email confirmation.
	alreadyConfirmed := existing.Status != "pending_confirmation"
	installationID := strings.TrimSpace(req.InstallationID)

	if installationID != "" {
		existing.InstallationID = installationID
	}
	existing.OwnerEmail = ownerEmail
	if displayName, ok, err := s.hubAdminDisplayName(ctx, existing.ID); err != nil {
		return nil, err
	} else if ok {
		existing.Name = displayName
	} else {
		existing.Name = strings.TrimSpace(req.Name)
	}
	existing.Description = strings.TrimSpace(req.Description)
	existing.BaseURL = normalizeHubBaseURL(req.BaseURL)
	existing.Host = normalizeHubHost(req.Host)
	existing.Port = req.Port
	applyReportedVisibility(existing, visibility)
	existing.EnrollmentMode = normalizeEnrollmentMode(req.EnrollmentMode)
	existing.CorporateEmailDomain = corporateEmailDomain
	if req.AcceptPublicSignup != nil {
		existing.AcceptPublicSignup = acceptPublicSignup
	}
	existing.CapabilitiesJSON = capabilitiesJSON
	existing.HubSecretHash = hashToken(rawSecret)
	existing.LastSeenAt = &now
	existing.UpdatedAt = now
	if !alreadyConfirmed {
		existing.Status = "pending_confirmation"
	}

	if err := s.updateHubRegistration(ctx, existing); err != nil {
		return nil, err
	}
	s.recordHubInstance(ctx, existing)
	if err := s.syncOwnerLink(ctx, existing.ID, existing.OwnerEmail, now); err != nil {
		return nil, err
	}
	if err := s.syncDomainRoutes(ctx, existing, corporateEmailDomains, now); err != nil {
		return nil, err
	}
	if err := s.syncHubUserInventoriesFromCapabilities(ctx, existing.ID, capabilities, now); err != nil {
		return nil, err
	}
	if err := s.ensureDefaultHubRegistrationPolicy(ctx, existing.ID); err != nil {
		return nil, err
	}
	s.refreshRoutesForce(ctx)

	visibilityLock, _ := s.HubVisibilityAuthority(ctx, existing.ID)
	if alreadyConfirmed {
		return &RegisterHubResult{HubID: existing.ID, HubSecret: rawSecret, PendingConfirmation: false, Message: "Hub re-registered successfully, already confirmed", VisibilityLock: visibilityLock}, nil
	}
	return &RegisterHubResult{HubID: existing.ID, HubSecret: rawSecret, PendingConfirmation: true, Message: "Hub registration confirmation sent", VisibilityLock: visibilityLock}, nil
}

func capabilitiesWithCorporateEmailDomains(capabilities map[string]any, domains []string, single string) map[string]any {
	domains = normalizeCorporateEmailDomains(domains)
	single = normalizeCorporateEmailDomain(single)
	if len(domains) == 0 && single != "" {
		domains = []string{single}
	}
	if len(domains) == 0 {
		return capabilities
	}
	out := make(map[string]any, len(capabilities)+2)
	for key, value := range capabilities {
		out[key] = value
	}
	out["corporate_email_domain"] = domains[0]
	out["corporate_email_domains"] = domains
	out["corporate_email_domain_source"] = "configured"
	return out
}

func (s *Service) findHubByRegistrationEndpoint(ctx context.Context, req RegisterHubRequest) (*store.HubInstance, error) {
	host := normalizeHubHost(req.Host)
	baseURL := normalizeHubBaseURL(req.BaseURL)
	if host == "" && baseURL == "" {
		return nil, nil
	}
	return s.hubs.GetByEndpoint(ctx, host, req.Port, baseURL)
}

func normalizeHubBaseURL(baseURL string) string {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return ""
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return baseURL
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	return parsed.String()
}

func normalizeHubHost(host string) string {
	return strings.ToLower(strings.TrimSpace(host))
}

func (s *Service) HeartbeatHub(ctx context.Context, hubID string) error {
	return s.HeartbeatHubWithSecret(ctx, hubID, "", nil, nil)
}

// AuthenticateViewerMachine asks the registered Hub to validate the viewer
// token and confirm that machineID belongs to the resulting user. HubCenter
// authenticates itself to the Hub with the registered hub-secret hash.
func (s *Service) AuthenticateViewerMachine(ctx context.Context, hubID, viewerToken, machineID string) (*ViewerMachinePrincipal, error) {
	hubID = strings.TrimSpace(hubID)
	viewerToken = strings.TrimSpace(viewerToken)
	machineID = strings.TrimSpace(machineID)
	if hubID == "" || viewerToken == "" || machineID == "" {
		return nil, ErrViewerMachineUnauthorized
	}
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return nil, err
	}
	if hub == nil || hub.IsDisabled || strings.TrimSpace(hub.BaseURL) == "" || strings.TrimSpace(hub.HubSecretHash) == "" {
		return nil, ErrViewerMachineUnauthorized
	}
	payload, err := json.Marshal(map[string]string{"machine_id": machineID})
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimRight(strings.TrimSpace(hub.BaseURL), "/") + "/api/center/skillmarket-authenticate"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+viewerToken)
	req.Header.Set("X-HubCenter-Verify", hub.HubSecretHash)
	resp, err := skillMarketAuthHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, ErrViewerMachineUnauthorized
	}
	var principal ViewerMachinePrincipal
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&principal); err != nil {
		return nil, err
	}
	if strings.TrimSpace(principal.UserID) == "" || strings.TrimSpace(principal.MachineID) != machineID {
		return nil, ErrViewerMachineUnauthorized
	}
	return &principal, nil
}

// HeartbeatResult carries per-heartbeat instructions HubCenter sends back to
// the Hub alongside the normal response fields.
type HeartbeatResult struct {
	InventoryResendRequired bool
	// Hub is the row read/updated by this heartbeat. The HTTP handler reuses
	// it for the response blocks (digital employee authorization, visibility
	// lock, allow_external_providers) instead of re-reading the same row (and
	// its potentially large CapabilitiesJSON) three more times. Treat as
	// read-only.
	Hub *store.HubInstance
}

func (s *Service) HeartbeatHubWithSecret(ctx context.Context, hubID, rawSecret string, invitationCodeRequired *bool, update *HeartbeatHubUpdate) error {
	_, err := s.HeartbeatHubWithSecretResult(ctx, hubID, rawSecret, invitationCodeRequired, update)
	return err
}

// HeartbeatHubWithSecretResult is HeartbeatHubWithSecret plus the response
// instructions derived from the heartbeat update.
func (s *Service) HeartbeatHubWithSecretResult(ctx context.Context, hubID, rawSecret string, invitationCodeRequired *bool, update *HeartbeatHubUpdate) (*HeartbeatResult, error) {
	hub, resendInventory, err := s.registerHeartbeatHub(ctx, hubID, rawSecret, invitationCodeRequired, update)
	if err != nil {
		return nil, err
	}
	if hub.IsDisabled || hub.Status == "disabled" {
		return nil, ErrHubDisabled
	}
	if s.sync != nil {
		s.sync.SyncHubHeartbeat(ctx, hub)
	}
	s.refreshRoutes(ctx)
	return &HeartbeatResult{InventoryResendRequired: resendInventory, Hub: hub}, nil
}

// registerHeartbeatHub authenticates the hub and folds the heartbeat update
// into storage. tenantAdminInventoryMu serializes the capabilities
// read-modify-write and the inventory reconciliation with direct administrator
// updates (see SyncHubTenantAdminLink); HA replication and route refresh run
// outside the lock in HeartbeatHubWithSecret. The second result asks the Hub
// to resend its full inventory on the next heartbeat.
func (s *Service) registerHeartbeatHub(ctx context.Context, hubID, rawSecret string, invitationCodeRequired *bool, update *HeartbeatHubUpdate) (*store.HubInstance, bool, error) {
	// Read and authenticate outside the inventory lock. The steady-state fast
	// path (registration fields and capabilities unchanged) never touches
	// tenant inventory, so it must not serialize on the process-wide lock.
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return nil, false, err
	}
	if hub == nil {
		if s.sync != nil {
			return nil, false, ErrHubNotReadyOnNode
		}
		return nil, false, ErrHubUnauthorized
	}
	// P0 (2026-09-09 review): the previous guard short-circuited on an empty
	// secret, so a heartbeat that simply omitted hub_secret was treated as
	// authenticated. That let an unauthenticated caller rewrite the hub
	// registration (base_url/host/port/visibility) and have the real hub's
	// viewer tokens POSTed to an attacker-controlled URL. Align with the
	// other call sites: an empty secret is always unauthorized.
	if rawSecret == "" || hub.HubSecretHash != hashToken(rawSecret) {
		return nil, false, ErrHubUnauthorized
	}
	if hub.Status == "pending_confirmation" {
		return nil, false, ErrHubPendingConfirmation
	}

	now := time.Now()
	if update != nil {
		candidate := *hub
		plan, err := applyHeartbeatUpdateToHub(&candidate, update, now)
		if err != nil {
			return nil, false, err
		}
		if sameHubRegistration(hub, &candidate) {
			// The unlocked read above may already be stale: a concurrent
			// administrator update or registration write holds the inventory
			// lock and can change the row before the route/HA side effects
			// run. Re-read once; only if the row is still identical may the
			// fast path act on it, otherwise fall through to the locked slow
			// path, which re-applies the update on the current row.
			latest, err := s.hubs.GetByID(ctx, hubID)
			if err != nil {
				return nil, false, err
			}
			if latest == nil {
				if s.sync != nil {
					return nil, false, ErrHubNotReadyOnNode
				}
				return nil, false, ErrHubUnauthorized
			}
			if rawSecret == "" || latest.HubSecretHash != hashToken(rawSecret) {
				return nil, false, ErrHubUnauthorized
			}
			if latest.Status == "pending_confirmation" {
				return nil, false, ErrHubPendingConfirmation
			}
			if sameHubRegistration(latest, hub) {
				finished, err := s.finishUnchangedHeartbeat(ctx, latest, plan, invitationCodeRequired, now)
				if err != nil {
					return nil, false, err
				}
				return finished, plan != nil && plan.inventoryResendRequired, nil
			}
		}
	}

	// Registration or capability state changed: serialize the read-modify-
	// write and the inventory reconciliation with direct administrator updates
	// (see SyncHubTenantAdminLink).
	s.tenantAdminInventoryMu.Lock()
	defer s.tenantAdminInventoryMu.Unlock()
	hub, err = s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return nil, false, err
	}
	if hub == nil {
		if s.sync != nil {
			return nil, false, ErrHubNotReadyOnNode
		}
		return nil, false, ErrHubUnauthorized
	}
	if rawSecret == "" || hub.HubSecretHash != hashToken(rawSecret) {
		return nil, false, ErrHubUnauthorized
	}
	if hub.Status == "pending_confirmation" {
		return nil, false, ErrHubPendingConfirmation
	}

	now = time.Now()
	resendInventory := false
	if update != nil {
		originalCapabilitiesJSON := hub.CapabilitiesJSON
		plan, err := applyHeartbeatUpdateToHub(hub, update, now)
		if err != nil {
			return nil, false, err
		}
		resendInventory = plan.inventoryResendRequired
		if err := s.updateHubRegistration(ctx, hub); err != nil {
			return nil, false, err
		}
		s.recordHubInstance(ctx, hub)
		if err := s.syncDomainRoutesWithCapabilities(ctx, hub, plan.corporateEmailDomains, now, plan.capabilitiesForDomains); err != nil {
			return nil, false, err
		}
		// Identical capability JSON means the reported inventories did not
		// change; skip the per-email reconciliation (the expensive path).
		if update.Capabilities != nil && hub.CapabilitiesJSON != originalCapabilitiesJSON && !plan.skipInventorySync {
			if plan.applyTenantAdminInventory {
				if err := s.syncHubUserInventoriesFromCapabilities(ctx, hub.ID, plan.capabilities, now); err != nil {
					return nil, false, err
				}
			} else if err := s.syncHubTenantUserEmailInventory(ctx, hub.ID, tenantUserEmailCapabilityMap(plan.capabilities), now); err != nil {
				return nil, false, err
			}
		}
	}
	// Skip UpdateHeartbeat when update != nil: UpdateRegistration above already
	// wrote last_seen_at and updated_at in the same hub row. Avoid a redundant
	// second write for the same timestamp. Still update the throttle timestamp
	// so the next update==nil heartbeat won't write again immediately.
	if update == nil && s.shouldWriteHeartbeat(hubID) {
		if err := s.hubs.UpdateHeartbeat(ctx, hubID, now); err != nil {
			return nil, false, err
		}
		hub.LastSeenAt = &now
	} else if update != nil {
		// UpdateRegistration already wrote last_seen_at. Record the write time
		// in the throttle so subsequent simple heartbeats are suppressed.
		s.heartbeatWriteThrottle.Store(hubID, now)
	}
	if invitationCodeRequired != nil {
		if err := s.hubs.UpdateInvitationCodeRequired(ctx, hubID, *invitationCodeRequired, now); err != nil {
			return nil, false, err
		}
	}
	if err := s.ensureDefaultHubRegistrationPolicy(ctx, hubID); err != nil {
		return nil, false, err
	}
	return hub, resendInventory, nil
}

// heartbeatUpdatePlan carries the derived fields of a heartbeat update so the
// local write, route sync and inventory reconciliation agree on them.
type heartbeatUpdatePlan struct {
	corporateEmailDomains []string
	// capabilities is populated only when the stored CapabilitiesJSON is
	// actually rewritten (or needs reconciliation). It stays nil when the
	// stored row is unchanged (the slim digest path leaves heavy lists
	// undecoded) and when a resend is requested; the unchanged-row branch
	// never reads it.
	capabilities              map[string]any
	applyTenantAdminInventory bool
	skipInventorySync         bool
	inventoryResendRequired   bool
	// capabilitiesForDomains is the capabilities view route maintenance
	// needs (tenant_domains/tenant_domain_source). Digest-only heartbeats
	// already parsed the non-inventory keys and changed capabilities reuse
	// the freshly applied map, so syncDomainRoutes does not parse the stored
	// JSON again (and never expands the heavy email lists on a steady-state
	// heartbeat). Nil means the route sync parses the stored row itself.
	capabilitiesForDomains map[string]any
}

// applyHeartbeatUpdateToHub folds a heartbeat update into hub without any
// I/O. The fast path runs it on a copy to detect an unchanged heartbeat; the
// slow path runs it on the locked row.
func applyHeartbeatUpdateToHub(hub *store.HubInstance, update *HeartbeatHubUpdate, now time.Time) (*heartbeatUpdatePlan, error) {
	plan := &heartbeatUpdatePlan{}
	if update == nil || hub == nil {
		return plan, nil
	}
	corporateEmailDomains := normalizeCorporateEmailDomains(update.CorporateEmailDomains)
	corporateEmailDomain := normalizeCorporateEmailDomain(update.CorporateEmailDomain)
	if len(corporateEmailDomains) == 0 && corporateEmailDomain != "" {
		corporateEmailDomains = []string{corporateEmailDomain}
	}
	if len(corporateEmailDomains) > 0 {
		corporateEmailDomain = corporateEmailDomains[0]
	}
	plan.corporateEmailDomains = corporateEmailDomains
	acceptPublicSignup := hub.AcceptPublicSignup
	if update.AcceptPublicSignup != nil {
		acceptPublicSignup = *update.AcceptPublicSignup
	}
	hub.BaseURL = strings.TrimRight(strings.TrimSpace(update.BaseURL), "/")
	hub.Host = strings.TrimSpace(update.Host)
	hub.Port = update.Port
	applyReportedVisibility(hub, update.Visibility)
	hub.EnrollmentMode = normalizeEnrollmentMode(update.EnrollmentMode)
	hub.CorporateEmailDomain = corporateEmailDomain
	hub.AcceptPublicSignup = acceptPublicSignup
	if update.Capabilities != nil {
		incomingCapabilities := update.Capabilities
		digestOnly := update.InventoryDigestOnly
		handledSlim := false
		if digestOnly {
			// Steady-state digest-only heartbeats carry no heavy lists. Match
			// them against the stored row without decoding the stored lists;
			// only a non-heavy difference falls through to the full path.
			switch tryApplyDigestOnlyCapabilities(hub.CapabilitiesJSON, incomingCapabilities, corporateEmailDomains, corporateEmailDomain, plan) {
			case digestOnlyUnchanged, digestOnlyResend:
				handledSlim = true
			}
		}
		if !handledSlim {
			existingCapabilities := hubCapabilities(hub)
			sharded, _ := incomingCapabilities[InventoryShardedCapabilityKey].(bool)
			applyCapabilities := true
			if digestOnly && !digestOnlyInventoryMatches(existingCapabilities, incomingCapabilities) {
				// The Hub referenced a digest this node cannot confirm against its
				// stored row (mixed-version failover, lost inventory upload, ...).
				// Leave the stored capabilities untouched and ask the Hub to resend
				// the full inventory on its next heartbeat rather than applying a
				// slim payload whose lists are absent.
				applyCapabilities = false
				plan.skipInventorySync = true
				plan.inventoryResendRequired = true
			} else if digestOnly || sharded {
				merged, hasInventory := mergeShardedHeartbeatCapabilities(incomingCapabilities, existingCapabilities)
				incomingCapabilities = merged
				if !hasInventory {
					// The chunked inventory upload has not landed yet. Never treat
					// the omitted lists as an empty authoritative inventory.
					plan.skipInventorySync = true
					plan.inventoryResendRequired = true
				}
			}
			if applyCapabilities {
				capabilities := capabilitiesWithCorporateEmailDomains(incomingCapabilities, corporateEmailDomains, corporateEmailDomain)
				applyTenantAdminInventory := shouldApplyTenantAdminInventory(existingCapabilities, capabilities)
				if !applyTenantAdminInventory {
					preserveTenantAdminInventoryCapabilities(capabilities, existingCapabilities)
				}
				// The steady-state heartbeat usually reports capabilities that are
				// semantically identical to the stored row (digest-only slim
				// heartbeats always do). Keep the stored JSON string in that case
				// instead of re-encoding the full inventory on every heartbeat.
				if strings.TrimSpace(hub.CapabilitiesJSON) == "" || !capabilitiesJSONEqual(existingCapabilities, capabilities) {
					capJSON, err := json.Marshal(capabilities)
					if err != nil {
						return nil, err
					}
					hub.CapabilitiesJSON = string(capJSON)
				}
				plan.capabilities = capabilities
				plan.applyTenantAdminInventory = applyTenantAdminInventory
				plan.capabilitiesForDomains = capabilities
			}
		}
	}
	hub.LastSeenAt = &now
	hub.UpdatedAt = now
	if hub.IsDisabled || hub.Status == "disabled" {
		hub.Status = "disabled"
	} else {
		hub.Status = "online"
	}
	return plan, nil
}

// sameHubRegistration compares the fields a heartbeat update can change,
// ignoring the timestamps every heartbeat refreshes.
func sameHubRegistration(a, b *store.HubInstance) bool {
	if a == nil || b == nil {
		return a == b
	}
	left, right := *a, *b
	left.LastSeenAt, right.LastSeenAt = nil, nil
	left.UpdatedAt, right.UpdatedAt = time.Time{}, time.Time{}
	// Two independent reads of the same stored row can yield distinct
	// *time.Location values for the same instant, so compare the remaining
	// timestamps by instant and clear them before the structural compare.
	if !left.CreatedAt.Equal(right.CreatedAt) {
		return false
	}
	left.CreatedAt, right.CreatedAt = time.Time{}, time.Time{}
	if !sameOptionalTime(left.DigitalEmployeeAuthorizationExpiresAt, right.DigitalEmployeeAuthorizationExpiresAt) {
		return false
	}
	left.DigitalEmployeeAuthorizationExpiresAt, right.DigitalEmployeeAuthorizationExpiresAt = nil, nil
	// Comparing the structs directly avoids encoding (and escaping) the whole
	// registration row, including a potentially large CapabilitiesJSON string,
	// on every steady-state heartbeat.
	return reflect.DeepEqual(&left, &right)
}

func sameOptionalTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// finishUnchangedHeartbeat handles a heartbeat that does not alter any
// registration field: it only refreshes last_seen_at (throttled, coalesced),
// applies a changed invitation-code flag, and runs the zero-write fast paths
// for the hub instance op and domain routes.
func (s *Service) finishUnchangedHeartbeat(ctx context.Context, hub *store.HubInstance, plan *heartbeatUpdatePlan, invitationCodeRequired *bool, now time.Time) (*store.HubInstance, error) {
	if hub == nil {
		return nil, ErrHubUnauthorized
	}
	if s.shouldWriteHeartbeat(hub.ID) {
		if err := s.hubs.UpdateHeartbeat(ctx, hub.ID, now); err != nil {
			return nil, err
		}
		hub.LastSeenAt = &now
	}
	if invitationCodeRequired != nil && hub.InvitationCodeRequired != *invitationCodeRequired {
		if err := s.hubs.UpdateInvitationCodeRequired(ctx, hub.ID, *invitationCodeRequired, now); err != nil {
			return nil, err
		}
		hub.InvitationCodeRequired = *invitationCodeRequired
	}
	s.recordHubInstance(ctx, hub)
	var domains []string
	var domainCapabilities map[string]any
	if plan != nil {
		domains = plan.corporateEmailDomains
		domainCapabilities = plan.capabilitiesForDomains
	}
	if err := s.syncDomainRoutesWithCapabilities(ctx, hub, domains, now, domainCapabilities); err != nil {
		return nil, err
	}
	if err := s.ensureDefaultHubRegistrationPolicy(ctx, hub.ID); err != nil {
		return nil, err
	}
	return hub, nil
}

func (s *Service) ConfirmRegistration(ctx context.Context, token string) error {
	hubID, secret, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok || strings.TrimSpace(hubID) == "" || strings.TrimSpace(secret) == "" {
		return ErrInvalidConfirmationToken
	}

	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return err
	}
	if hub == nil {
		return ErrInvalidConfirmationToken
	}

	raw, err := s.settings.Get(ctx, hubConfirmationPrefix+hubID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(raw) == "" {
		return ErrInvalidConfirmationToken
	}

	var payload confirmationTokenState
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return err
	}
	if len(payload.Tokens) == 0 {
		return ErrInvalidConfirmationToken
	}

	nowUnix := time.Now().Unix()
	matched := false
	secretHash := hashToken(secret)
	for _, candidate := range payload.Tokens {
		if candidate.TokenHash == "" || candidate.ExpiresAt <= nowUnix {
			continue
		}
		if candidate.TokenHash == secretHash {
			matched = true
		}
	}
	if !matched {
		return ErrInvalidConfirmationToken
	}

	return s.confirmHubRegistration(ctx, hub, hubID)
}

func (s *Service) ConfirmHubRegistrationByAdmin(ctx context.Context, hubID string) error {
	hubID = strings.TrimSpace(hubID)
	if hubID == "" {
		return errors.New("hub id is required")
	}
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return err
	}
	if hub == nil {
		return ErrInvalidConfirmationToken
	}
	return s.confirmHubRegistration(ctx, hub, hubID)
}

func (s *Service) confirmHubRegistration(ctx context.Context, hub *store.HubInstance, hubID string) error {
	if hub.IsDisabled {
		hub.Status = "disabled"
	} else {
		hub.Status = "online"
	}
	hub.UpdatedAt = time.Now()
	if err := s.updateHubRegistration(ctx, hub); err != nil {
		return err
	}
	s.recordHubInstance(ctx, hub)
	s.refreshRoutesForce(ctx)
	if s.settings != nil {
		if err := s.settings.Set(ctx, hubConfirmationPrefix+hubID, mustJSON(confirmationTokenState{Tokens: []confirmationTokenRecord{}})); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ListHubs(ctx context.Context) ([]*store.HubInstance, error) {
	return s.hubs.ListAll(ctx)
}

// ResolveHubTenantDisplayNames returns the admin-facing hub server name and
// tenant name for a sold compute card. Missing hubs return empty names.
func (s *Service) ResolveHubTenantDisplayNames(ctx context.Context, hubID, tenantID string) (hubName, tenantName string) {
	hubID = strings.TrimSpace(hubID)
	if s == nil || s.hubs == nil || hubID == "" {
		return "", ""
	}
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil || hub == nil {
		return "", ""
	}
	hubName = strings.TrimSpace(hub.Name)
	if display, ok, err := s.hubAdminDisplayName(ctx, hub.ID); err == nil && ok {
		hubName = display
	}
	if hubName == "" {
		hubName = strings.TrimSpace(hub.ID)
	}
	return hubName, tenantDashboardName(hubCapabilitiesSlimOrFull(hub), tenantID)
}

func (s *Service) ListEnterpriseMailDomains(ctx context.Context) ([]EnterpriseMailDomainItem, error) {
	hubItems, err := s.hubs.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	routeDomainsByScope, err := s.dashboardRouteDomains(ctx, hubItems)
	if err != nil {
		return nil, err
	}
	guestDomainsByScope := map[string]map[string][]string{}
	if s.links != nil {
		guestDomainsByScope, err = s.dashboardGuestDomains(ctx, hubOwnerEmails(hubItems))
		if err != nil {
			return nil, err
		}
	}
	out := make([]EnterpriseMailDomainItem, 0)
	for _, hub := range hubItems {
		if hub == nil || strings.TrimSpace(hub.ID) == "" {
			continue
		}
		caps := hubCapabilities(hub)
		globalDomains := append(hubCorporateDomains(hub), tenantDashboardDomains(caps, "")...)
		globalDomains = append(globalDomains, routeDomainsByScope[hubTenantScopeKey(hub.ID, "")]...)
		out = appendEnterpriseMailDomainItems(out, hub, "", "", globalDomains, guestDomainsByScope)
		for _, tenantID := range dashboardTenantIDsWithRoutes(caps, nil, routeDomainsByScope, hub.ID) {
			domains := append(tenantDashboardDomains(caps, tenantID), routeDomainsByScope[hubTenantScopeKey(hub.ID, tenantID)]...)
			out = appendEnterpriseMailDomainItems(out, hub, tenantID, tenantDashboardName(caps, tenantID), domains, guestDomainsByScope)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].HubName != out[j].HubName {
			return out[i].HubName < out[j].HubName
		}
		if out[i].HubID != out[j].HubID {
			return out[i].HubID < out[j].HubID
		}
		if out[i].TenantName != out[j].TenantName {
			return out[i].TenantName < out[j].TenantName
		}
		if out[i].TenantID != out[j].TenantID {
			return out[i].TenantID < out[j].TenantID
		}
		return out[i].EnterpriseDomain < out[j].EnterpriseDomain
	})
	return out, nil
}

func appendEnterpriseMailDomainItems(out []EnterpriseMailDomainItem, hub *store.HubInstance, tenantID, tenantName string, enterpriseDomains []string, guestDomainsByScope map[string]map[string][]string) []EnterpriseMailDomainItem {
	enterpriseDomains = normalizeCorporateEmailDomains(enterpriseDomains)
	if len(enterpriseDomains) == 0 {
		return out
	}
	guestDomains := domainsExcluding(guestDomainsForScope(guestDomainsByScope, hub.ID, tenantID), enterpriseDomains)
	out = append(out, EnterpriseMailDomainItem{HubID: hub.ID, HubName: hub.Name, BaseURL: hub.BaseURL, TenantID: tenantID, TenantName: tenantName, EnterpriseDomain: enterpriseDomains[0], EnterpriseDomains: enterpriseDomains, GuestDomains: guestDomains})
	return out
}

func (s *Service) dashboardRouteDomains(ctx context.Context, hubs []*store.HubInstance) (map[string][]string, error) {
	if s == nil || s.routes == nil {
		return map[string][]string{}, nil
	}
	capsByHub := map[string]map[string]any{}
	hubByID := map[string]*store.HubInstance{}
	for _, hub := range hubs {
		if hub == nil || strings.TrimSpace(hub.ID) == "" {
			continue
		}
		hubID := strings.TrimSpace(hub.ID)
		capsByHub[hubID] = hubCapabilitiesSlimOrFull(hub)
		hubByID[hubID] = hub
	}
	routes, err := s.routes.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]map[string]struct{}{}
	for _, route := range routes {
		if route == nil || !route.Enabled {
			continue
		}
		domain := normalizeCorporateEmailDomain(route.Domain)
		if domain == "" {
			continue
		}
		hubID := strings.TrimSpace(route.HubID)
		tenantID := normalizeHubSyncTenantID(route.TenantID)
		configuredDomains := append(hubCorporateDomains(hubByID[hubID]), tenantDashboardDomains(capsByHub[hubID], tenantID)...)
		if tenantID == "" && isManagedHubDomainRouteID(route.ID, hubID) && !domainListContains(configuredDomains, domain) {
			continue
		}
		if tenantID != "" && strings.HasPrefix(strings.TrimSpace(route.ID), "hdr_tenant_") && !domainListContains(tenantDomainCapabilityMap(capsByHub[hubID])[tenantID], domain) {
			continue
		}
		key := hubTenantScopeKey(hubID, tenantID)
		if seen[key] == nil {
			seen[key] = map[string]struct{}{}
		}
		seen[key][domain] = struct{}{}
	}
	out := map[string][]string{}
	for key, domains := range seen {
		list := make([]string, 0, len(domains))
		for domain := range domains {
			list = append(list, domain)
		}
		sort.Strings(list)
		out[key] = list
	}
	return out, nil
}

func dashboardTenantIDsWithRoutes(caps map[string]any, counts map[string]int, routeDomainsByScope map[string][]string, hubID string) []string {
	seen := map[string]struct{}{}
	for _, tenantID := range dashboardTenantIDs(caps, counts) {
		tenantID = normalizeHubSyncTenantID(tenantID)
		if tenantID != "" {
			seen[tenantID] = struct{}{}
		}
	}
	prefix := strings.TrimSpace(hubID) + "|"
	for key, domains := range routeDomainsByScope {
		if len(domains) == 0 || !strings.HasPrefix(key, prefix) {
			continue
		}
		tenantID := normalizeHubSyncTenantID(strings.TrimPrefix(key, prefix))
		if tenantID != "" {
			seen[tenantID] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for tenantID := range seen {
		out = append(out, tenantID)
	}
	sort.Strings(out)
	return out
}

func hubTenantScopeKey(hubID, tenantID string) string {
	return strings.TrimSpace(hubID) + "|" + normalizeHubSyncTenantID(tenantID)
}

func emailDomain(email string) string {
	email = normalizeEmail(email)
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return ""
	}
	return normalizeCorporateEmailDomain(email[at+1:])
}

func (s *Service) ListUserDashboard(ctx context.Context) ([]HubUserDashboardItem, error) {
	hubItems, err := s.hubs.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	userCounts := map[string]map[string]int{}
	if s.links != nil {
		userCounts, err = s.dashboardUserCounts(ctx)
		if err != nil {
			return nil, err
		}
	}
	guestDomains := map[string]map[string][]string{}
	if s.links != nil {
		guestDomains, err = s.dashboardGuestDomains(ctx, hubOwnerEmails(hubItems))
		if err != nil {
			return nil, err
		}
	}
	routeDomainsByScope, err := s.dashboardRouteDomains(ctx, hubItems)
	if err != nil {
		return nil, err
	}
	out := make([]HubUserDashboardItem, 0, len(hubItems))
	for _, hub := range hubItems {
		if hub == nil {
			continue
		}
		caps := hubCapabilities(hub)
		domains := append(hubCorporateDomains(hub), tenantDashboardDomains(caps, "")...)
		domains = normalizeCorporateEmailDomains(append(domains, routeDomainsByScope[hubTenantScopeKey(hub.ID, "")]...))
		signupMode := "restricted"
		if len(domains) > 0 {
			signupMode = "corporate_domain"
		} else if hub.AcceptPublicSignup {
			signupMode = "public_signup"
		}
		userCount := hubUserCountFromCapabilities(caps, hubUserCountFallback(userCounts, hub.ID, ""))
		machineCount := hubMachineCountFromCapabilities(caps)
		out = append(out, HubUserDashboardItem{
			HubID:                 hub.ID,
			HubName:               hub.Name,
			BaseURL:               hub.BaseURL,
			Status:                hub.Status,
			IsDisabled:            hub.IsDisabled,
			UserCount:             userCount,
			MachineCount:          machineCount,
			CorporateEmailDomain:  hub.CorporateEmailDomain,
			CorporateEmailDomains: domains,
			AcceptPublicSignup:    hub.AcceptPublicSignup,
			SignupMode:            signupMode,
			LastSeenAt:            hub.LastSeenAt,
		})
		for _, tenantID := range dashboardTenantIDsWithRoutes(caps, userCounts[hub.ID], routeDomainsByScope, hub.ID) {
			if tenantID == "" {
				continue
			}
			tenantName := tenantDashboardName(caps, tenantID)
			tenantDomains := normalizeCorporateEmailDomains(append(tenantDashboardDomains(caps, tenantID), routeDomainsByScope[hubTenantScopeKey(hub.ID, tenantID)]...))
			tenantSignupMode := "restricted"
			if len(tenantDomains) > 0 {
				tenantSignupMode = "corporate_domain"
			} else if hub.AcceptPublicSignup {
				tenantSignupMode = "public_signup"
			}
			out = append(out, HubUserDashboardItem{
				HubID:                 hub.ID,
				TenantID:              tenantID,
				TenantName:            tenantName,
				HubName:               hub.Name,
				BaseURL:               hub.BaseURL,
				Status:                hub.Status,
				IsDisabled:            hub.IsDisabled,
				UserCount:             tenantUserCountFromCapabilities(caps, tenantID, hubUserCountFallback(userCounts, hub.ID, tenantID)),
				MachineCount:          tenantMachineCountFromCapabilities(caps, tenantID),
				CorporateEmailDomain:  firstString(tenantDomains),
				CorporateEmailDomains: tenantDomains,
				AcceptPublicSignup:    hub.AcceptPublicSignup,
				SignupMode:            tenantSignupMode,
				LastSeenAt:            hub.LastSeenAt,
			})
		}
	}
	for i := range out {
		out[i].GuestDomains = domainsExcluding(guestDomainsForScope(guestDomains, out[i].HubID, out[i].TenantID), out[i].CorporateEmailDomains)
	}
	return out, nil
}

func (s *Service) dashboardGuestDomains(ctx context.Context, ownerEmailsByHub map[string]string) (map[string]map[string][]string, error) {
	if s == nil || s.links == nil {
		return map[string]map[string][]string{}, nil
	}
	if lister, ok := s.links.(hubUserDomainByTenantLister); ok {
		rows, err := lister.ListUserDomainsByHubTenant(ctx)
		if err != nil {
			return nil, err
		}
		seen := map[string]map[string]map[string]struct{}{}
		for _, row := range rows {
			hubID := strings.TrimSpace(row.HubID)
			domain := normalizeCorporateEmailDomain(row.Domain)
			if hubID == "" || domain == "" || strings.Contains(domain, "*") {
				continue
			}
			tenantID := normalizeHubSyncTenantID(row.TenantID)
			if seen[hubID] == nil {
				seen[hubID] = map[string]map[string]struct{}{}
			}
			if seen[hubID][tenantID] == nil {
				seen[hubID][tenantID] = map[string]struct{}{}
			}
			seen[hubID][tenantID][domain] = struct{}{}
		}
		return sortedDomainScopes(seen), nil
	}
	links, err := s.links.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]map[string]map[string]struct{}{}
	for _, link := range links {
		if link == nil || isOwnerLink(link) || isHubTenantAdminLink(link) || strings.TrimSpace(link.HubID) == "" || strings.TrimSpace(link.Email) == "" || strings.Contains(link.Email, "*") {
			continue
		}
		hubID := strings.TrimSpace(link.HubID)
		if ownerEmailsByHub != nil && normalizeEmail(link.Email) == ownerEmailsByHub[hubID] {
			continue
		}
		domain := emailDomain(link.Email)
		if domain == "" || strings.Contains(domain, "*") {
			continue
		}
		tenantID := normalizeHubSyncTenantID(link.TenantID)
		if seen[hubID] == nil {
			seen[hubID] = map[string]map[string]struct{}{}
		}
		if seen[hubID][tenantID] == nil {
			seen[hubID][tenantID] = map[string]struct{}{}
		}
		seen[hubID][tenantID][domain] = struct{}{}
	}
	return sortedDomainScopes(seen), nil
}

func hubOwnerEmails(hubs []*store.HubInstance) map[string]string {
	out := map[string]string{}
	for _, hub := range hubs {
		if hub == nil || strings.TrimSpace(hub.ID) == "" {
			continue
		}
		if email := normalizeEmail(hub.OwnerEmail); email != "" {
			out[strings.TrimSpace(hub.ID)] = email
		}
	}
	return out
}

func sortedDomainScopes(seen map[string]map[string]map[string]struct{}) map[string]map[string][]string {
	out := map[string]map[string][]string{}
	for hubID, byTenant := range seen {
		out[hubID] = map[string][]string{}
		for tenantID, domains := range byTenant {
			list := make([]string, 0, len(domains))
			for domain := range domains {
				list = append(list, domain)
			}
			sort.Strings(list)
			out[hubID][tenantID] = list
		}
	}
	return out
}

func guestDomainsForScope(items map[string]map[string][]string, hubID, tenantID string) []string {
	if items == nil {
		return nil
	}
	return append([]string(nil), items[strings.TrimSpace(hubID)][normalizeHubSyncTenantID(tenantID)]...)
}

func domainsExcluding(domains, excluded []string) []string {
	if len(domains) == 0 {
		return nil
	}
	excludeSet := map[string]struct{}{}
	for _, domain := range normalizeCorporateEmailDomains(excluded) {
		excludeSet[domain] = struct{}{}
	}
	out := make([]string, 0, len(domains))
	seen := map[string]struct{}{}
	for _, domain := range normalizeCorporateEmailDomains(domains) {
		if _, ok := excludeSet[domain]; ok {
			continue
		}
		if _, ok := seen[domain]; ok {
			continue
		}
		seen[domain] = struct{}{}
		out = append(out, domain)
	}
	sort.Strings(out)
	return out
}

func domainListContains(domains []string, domain string) bool {
	domain = normalizeCorporateEmailDomain(domain)
	if domain == "" {
		return false
	}
	for _, item := range normalizeCorporateEmailDomains(domains) {
		if item == domain {
			return true
		}
	}
	return false
}

func isManagedHubDomainRouteID(routeID, hubID string) bool {
	routeID = strings.TrimSpace(routeID)
	hubID = strings.TrimSpace(hubID)
	if routeID == "" || hubID == "" {
		return false
	}
	return strings.HasPrefix(routeID, fmt.Sprintf("hdr_%s_", hubID))
}

func (s *Service) dashboardUserCounts(ctx context.Context) (map[string]map[string]int, error) {
	if s == nil || s.links == nil {
		return map[string]map[string]int{}, nil
	}
	if lister, ok := s.links.(hubUserCountByTenantLister); ok {
		rows, err := lister.ListUserCountsByHubTenant(ctx)
		if err != nil {
			return nil, err
		}
		counts := map[string]map[string]int{}
		for _, row := range rows {
			hubID := strings.TrimSpace(row.HubID)
			if hubID == "" || row.Count <= 0 {
				continue
			}
			tenantID := normalizeHubSyncTenantID(row.TenantID)
			if row.AllTenants {
				tenantID = ""
			}
			if counts[hubID] == nil {
				counts[hubID] = map[string]int{}
			}
			counts[hubID][tenantID] = row.Count
		}
		return counts, nil
	}
	links, err := s.links.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]map[string]struct{}{}
	for _, link := range links {
		if link == nil || isOwnerLink(link) || isHubTenantAdminLink(link) || strings.TrimSpace(link.HubID) == "" || strings.TrimSpace(link.Email) == "" {
			continue
		}
		hubID := strings.TrimSpace(link.HubID)
		tenantID := normalizeHubSyncTenantID(link.TenantID)
		if seen[hubID] == nil {
			seen[hubID] = map[string]struct{}{}
		}
		seen[hubID][tenantEmailCountKey(tenantID, normalizeEmail(link.Email))] = struct{}{}
	}
	counts := map[string]map[string]int{}
	for hubID, items := range seen {
		counts[hubID] = map[string]int{}
		uniqueAll := map[string]struct{}{}
		for key := range items {
			tenantID, email := splitTenantEmailCountKey(key)
			if email == "" {
				continue
			}
			uniqueAll[email] = struct{}{}
			counts[hubID][tenantID]++
		}
		counts[hubID][""] = len(uniqueAll)
	}
	return counts, nil
}

func (s *Service) UserRegistrationReport(ctx context.Context) (UserRegistrationReport, error) {
	var report UserRegistrationReport
	hubItems, err := s.hubs.ListAll(ctx)
	if err != nil {
		return report, err
	}
	hubsByID := make(map[string]*store.HubInstance, len(hubItems))
	for _, hub := range hubItems {
		if hub == nil || strings.TrimSpace(hub.ID) == "" {
			continue
		}
		hubsByID[hub.ID] = hub
	}
	if s.links == nil {
		report.Hubs = buildUserRegistrationHubReports(hubItems, nil, nil, time.Now())
		return report, nil
	}
	firstSeen, hubFirstSeen, hubTenantFirstSeen, err := s.userRegistrationFirstSeen(ctx)
	if err != nil {
		return report, err
	}
	report.TotalUsers = len(firstSeen)
	now := time.Now()
	today := startOfDay(now)
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	dailyCounts := map[string]int{}
	monthlyCounts := map[string]int{}
	for _, createdAt := range firstSeen {
		local := createdAt.Local()
		dayKey := local.Format("2006-01-02")
		monthKey := local.Format("2006-01")
		dailyCounts[dayKey]++
		monthlyCounts[monthKey]++
		if !local.Before(today) {
			report.DailyTotal++
		}
		if !local.Before(monthStart) {
			report.MonthlyTotal++
		}
	}
	for i := 6; i >= 0; i-- {
		day := today.AddDate(0, 0, -i).Format("2006-01-02")
		report.Daily = append(report.Daily, UserRegistrationBucket{Period: day, Count: dailyCounts[day]})
	}
	for i := 5; i >= 0; i-- {
		month := monthStart.AddDate(0, -i, 0).Format("2006-01")
		report.Monthly = append(report.Monthly, UserRegistrationBucket{Period: month, Count: monthlyCounts[month]})
	}
	report.Hubs = buildUserRegistrationHubReports(hubItems, hubFirstSeen, hubTenantFirstSeen, now)
	for hubID := range hubFirstSeen {
		if _, ok := hubsByID[hubID]; ok {
			continue
		}
		hub := &store.HubInstance{ID: hubID}
		report.Hubs = append(report.Hubs, buildUserRegistrationHubReport(hub, "", hubFirstSeen[hubID], now))
		report.Hubs = append(report.Hubs, buildTenantUserRegistrationHubReports(hub, hubTenantFirstSeen[hubID], now)...)
	}
	return report, nil
}

func (s *Service) userRegistrationFirstSeen(ctx context.Context) (map[string]time.Time, map[string]map[string]time.Time, map[string]map[string]map[string]time.Time, error) {
	firstSeen := map[string]time.Time{}
	hubFirstSeen := map[string]map[string]time.Time{}
	hubTenantFirstSeen := map[string]map[string]map[string]time.Time{}
	if lister, ok := s.links.(hubUserFirstSeenLister); ok {
		rows, err := lister.ListUserFirstSeen(ctx)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, row := range rows {
			addUserRegistrationFirstSeen(firstSeen, hubFirstSeen, hubTenantFirstSeen, row.HubID, row.TenantID, row.Email, row.FirstSeen)
		}
		return firstSeen, hubFirstSeen, hubTenantFirstSeen, nil
	}
	links, err := s.links.ListAll(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, link := range links {
		if link == nil {
			continue
		}
		createdAt := link.CreatedAt
		if createdAt.IsZero() {
			createdAt = link.UpdatedAt
		}
		addUserRegistrationFirstSeen(firstSeen, hubFirstSeen, hubTenantFirstSeen, link.HubID, link.TenantID, link.Email, createdAt)
	}
	return firstSeen, hubFirstSeen, hubTenantFirstSeen, nil
}

func addUserRegistrationFirstSeen(firstSeen map[string]time.Time, hubFirstSeen map[string]map[string]time.Time, hubTenantFirstSeen map[string]map[string]map[string]time.Time, hubID, tenantID, email string, createdAt time.Time) {
	hubID = strings.TrimSpace(hubID)
	tenantID = normalizeHubSyncTenantID(tenantID)
	email = normalizeEmail(email)
	if hubID == "" || email == "" || strings.Contains(email, "*") || createdAt.IsZero() {
		return
	}
	userKey := tenantEmailCountKey(tenantID, email)
	if existing, ok := firstSeen[userKey]; !ok || createdAt.Before(existing) {
		firstSeen[userKey] = createdAt
	}
	if hubFirstSeen[hubID] == nil {
		hubFirstSeen[hubID] = map[string]time.Time{}
	}
	if existing, ok := hubFirstSeen[hubID][userKey]; !ok || createdAt.Before(existing) {
		hubFirstSeen[hubID][userKey] = createdAt
	}
	if tenantID == "" {
		return
	}
	if hubTenantFirstSeen[hubID] == nil {
		hubTenantFirstSeen[hubID] = map[string]map[string]time.Time{}
	}
	if hubTenantFirstSeen[hubID][tenantID] == nil {
		hubTenantFirstSeen[hubID][tenantID] = map[string]time.Time{}
	}
	if existing, ok := hubTenantFirstSeen[hubID][tenantID][email]; !ok || createdAt.Before(existing) {
		hubTenantFirstSeen[hubID][tenantID][email] = createdAt
	}
}

func buildUserRegistrationHubReports(hubs []*store.HubInstance, hubFirstSeen map[string]map[string]time.Time, hubTenantFirstSeen map[string]map[string]map[string]time.Time, now time.Time) []UserRegistrationHubReport {
	out := make([]UserRegistrationHubReport, 0, len(hubs))
	for _, hub := range hubs {
		if hub == nil || strings.TrimSpace(hub.ID) == "" {
			continue
		}
		out = append(out, buildUserRegistrationHubReport(hub, "", hubFirstSeen[hub.ID], now))
		out = append(out, buildTenantUserRegistrationHubReports(hub, hubTenantFirstSeen[hub.ID], now)...)
	}
	return out
}

func buildTenantUserRegistrationHubReports(hub *store.HubInstance, tenants map[string]map[string]time.Time, now time.Time) []UserRegistrationHubReport {
	seen := map[string]struct{}{}
	for tenantID := range tenants {
		if tenantID = strings.TrimSpace(tenantID); tenantID != "" {
			seen[tenantID] = struct{}{}
		}
	}
	for _, tenantID := range dashboardTenantIDs(hubCapabilities(hub), nil) {
		if tenantID = strings.TrimSpace(tenantID); tenantID != "" {
			seen[tenantID] = struct{}{}
		}
	}
	tenantIDs := make([]string, 0, len(seen))
	for tenantID := range seen {
		tenantIDs = append(tenantIDs, tenantID)
	}
	sort.Strings(tenantIDs)
	out := make([]UserRegistrationHubReport, 0, len(tenantIDs))
	for _, tenantID := range tenantIDs {
		out = append(out, buildUserRegistrationHubReport(hub, tenantID, tenants[tenantID], now))
	}
	return out
}

func buildUserRegistrationHubReport(hub *store.HubInstance, tenantID string, firstSeen map[string]time.Time, now time.Time) UserRegistrationHubReport {
	report := UserRegistrationHubReport{}
	if hub != nil {
		report.HubID = hub.ID
		report.TenantID = strings.TrimSpace(tenantID)
		report.TenantName = tenantDashboardName(hubCapabilities(hub), report.TenantID)
		report.HubName = hub.Name
		report.BaseURL = hub.BaseURL
	}
	today := startOfDay(now)
	monthStart := time.Date(now.Local().Year(), now.Local().Month(), 1, 0, 0, 0, 0, time.Local)
	dailyCounts := map[string]int{}
	monthlyCounts := map[string]int{}
	for _, createdAt := range firstSeen {
		local := createdAt.Local()
		dailyCounts[local.Format("2006-01-02")]++
		monthlyCounts[local.Format("2006-01")]++
		if !local.Before(today) {
			report.DailyTotal++
		}
		if !local.Before(monthStart) {
			report.MonthlyTotal++
		}
	}
	report.TotalUsers = len(firstSeen)
	for i := 6; i >= 0; i-- {
		day := today.AddDate(0, 0, -i).Format("2006-01-02")
		report.Daily = append(report.Daily, UserRegistrationBucket{Period: day, Count: dailyCounts[day]})
	}
	for i := 5; i >= 0; i-- {
		month := monthStart.AddDate(0, -i, 0).Format("2006-01")
		report.Monthly = append(report.Monthly, UserRegistrationBucket{Period: month, Count: monthlyCounts[month]})
	}
	return report
}

func (s *Service) MigrateUser(ctx context.Context, req MigrateUserRequest) (*MigrationResult, error) {
	email := normalizeEmailPattern(req.Email)
	sourceTenantID, tenantID := resolveMigrationTenants(req.TenantID, req.SourceTenantID, req.TargetTenantID)
	toHubID := strings.TrimSpace(req.ToHubID)
	fromHubID := strings.TrimSpace(req.FromHubID)
	if email == "" || toHubID == "" {
		return nil, errors.New("email and target hub id are required")
	}
	if !isValidEmailMigrationPattern(email) {
		return nil, errors.New("email must be an address, @domain, or wildcard pattern like ma*@qianxin.com")
	}
	if err := s.ensureTargetHub(ctx, toHubID); err != nil {
		return nil, err
	}

	if s.links == nil {
		return &MigrationResult{Mode: "email", Email: email, ToHubID: toHubID}, nil
	}
	if isEmailMigrationPattern(email) {
		return s.migrateUserPattern(ctx, email, fromHubID, toHubID, sourceTenantID, tenantID)
	}
	sources, err := s.collectUserMigrationSources(ctx, email, fromHubID, toHubID, sourceTenantID)
	if err != nil {
		return nil, err
	}
	cleanupLocalUsers, err := s.prepareLocalUserMigration(ctx, sources, toHubID, tenantID)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	var removedLinks []*store.HubUserLink
	var upsertedLinks []*store.HubUserLink
	if migrator, ok := s.links.(transactionalUserMigrator); ok {
		for _, pair := range migrationTenantPairs(sources, sourceTenantID, tenantID) {
			targetTenantID := pair.TargetTenantID
			link := &store.HubUserLink{ID: adminMigrationUserLinkIDForTenant(targetTenantID, email), HubID: toHubID, TenantID: targetTenantID, Email: email, IsDefault: targetTenantID == "", CreatedAt: now, UpdatedAt: now}
			removed, upserted, err := migrator.MigrateEmailToHub(ctx, email, fromHubID, pair.SourceTenantID, link)
			if err != nil {
				return nil, err
			}
			removedLinks = append(removedLinks, removed...)
			if upserted != nil {
				upsertedLinks = append(upsertedLinks, upserted)
			}
		}
	} else {
		return nil, errors.New("transactional user migration is not supported by this store")
	}
	removed := make([]string, 0, len(removedLinks))
	for _, item := range removedLinks {
		if item != nil {
			removed = append(removed, item.ID)
		}
	}
	if s.sync != nil {
		for _, item := range removedLinks {
			if item != nil {
				s.sync.DeleteHubUserLink(ctx, item.ID)
			}
		}
		for _, item := range upsertedLinks {
			if item != nil {
				s.sync.AppendHubUserLink(ctx, item)
			}
		}
	}
	upserted := []string{}
	for _, item := range upsertedLinks {
		if item != nil {
			upserted = append(upserted, item.ID)
		}
	}
	s.refreshRoutesForce(ctx)
	if err := cleanupLocalUsers(ctx); err != nil {
		return nil, err
	}
	return &MigrationResult{Mode: "email", Email: email, ToHubID: toHubID, SourceTenantID: sourceTenantID, TargetTenantID: tenantID, RemovedIDs: removed, UpsertedIDs: upserted}, nil
}

func (s *Service) migrateUserPattern(ctx context.Context, pattern, fromHubID, toHubID, sourceTenantID, targetTenantID string) (*MigrationResult, error) {
	sources, err := s.collectUserMigrationSources(ctx, pattern, fromHubID, toHubID, sourceTenantID)
	if err != nil {
		return nil, err
	}
	matchedEmails := map[string]struct{}{}
	for _, source := range sources {
		for _, email := range source.Emails {
			matchedEmails[normalizeEmail(email)] = struct{}{}
		}
	}
	result := &MigrationResult{Mode: "email", Email: pattern, ToHubID: toHubID, SourceTenantID: sourceTenantID, TargetTenantID: targetTenantID}
	for _, email := range sortedMigrationEmails(matchedEmails) {
		migrated, err := s.MigrateUser(ctx, MigrateUserRequest{
			Email:          email,
			SourceTenantID: sourceTenantID,
			TargetTenantID: targetTenantID,
			FromHubID:      fromHubID,
			ToHubID:        toHubID,
		})
		if err != nil {
			return nil, err
		}
		result.RemovedIDs = append(result.RemovedIDs, migrated.RemovedIDs...)
		result.UpsertedIDs = append(result.UpsertedIDs, migrated.UpsertedIDs...)
	}
	return result, nil
}

func sortedMigrationEmails(emails map[string]struct{}) []string {
	out := make([]string, 0, len(emails))
	for email := range emails {
		if email = normalizeEmail(email); email != "" {
			out = append(out, email)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Service) MigrateDomain(ctx context.Context, req MigrateDomainRequest) (*MigrationResult, error) {
	domain := normalizeCorporateEmailDomain(req.Domain)
	sourceTenantID, tenantID := resolveMigrationTenants(req.TenantID, req.SourceTenantID, req.TargetTenantID)
	if tenantID == "" && sourceTenantID != "" {
		tenantID = sourceTenantID
	}
	toHubID := strings.TrimSpace(req.ToHubID)
	fromHubID := strings.TrimSpace(req.FromHubID)
	if domain == "" || toHubID == "" {
		return nil, errors.New("domain and target hub id are required")
	}
	if err := s.ensureTargetHub(ctx, toHubID); err != nil {
		return nil, err
	}
	if s.routes == nil {
		return &MigrationResult{Mode: "domain", Domain: domain, ToHubID: toHubID}, nil
	}
	if tenantID != "" {
		sources, err := s.collectUserMigrationSources(ctx, "*@"+domain, fromHubID, toHubID, sourceTenantID)
		if err != nil {
			return nil, err
		}
		cleanupLocalUsers, err := s.prepareLocalUserMigration(ctx, sources, toHubID, tenantID)
		if err != nil {
			return nil, err
		}
		result, err := s.migrateTenantDomain(ctx, domain, sourceTenantID, tenantID, fromHubID, toHubID)
		if err != nil {
			return nil, err
		}
		if err := cleanupLocalUsers(ctx); err != nil {
			return nil, err
		}
		result.SourceTenantID = sourceTenantID
		result.TargetTenantID = tenantID
		return result, nil
	}
	sources, err := s.collectUserMigrationSources(ctx, "*@"+domain, fromHubID, toHubID, sourceTenantID)
	if err != nil {
		return nil, err
	}
	cleanupLocalUsers, err := s.prepareLocalUserMigration(ctx, sources, toHubID, "")
	if err != nil {
		return nil, err
	}

	adminRouteID := adminDomainRouteID(domain)
	now := time.Now()
	route := &store.HubDomainRoute{ID: adminRouteID, HubID: toHubID, Domain: domain, Enabled: true, Priority: 0, CreatedAt: now, UpdatedAt: now}

	var removedRoutes []*store.HubDomainRoute
	var removedLinks []*store.HubUserLink
	var upsertedLinks []*store.HubUserLink
	if migrator, ok := s.routes.(transactionalDomainUserMigrator); ok {
		var err error
		removedRoutes, removedLinks, upsertedLinks, err = migrator.MigrateDomainAndEmailPatternToHub(ctx, domain, "*@"+domain, fromHubID, sourceTenantID, toHubID, "", route, now)
		if err != nil {
			return nil, err
		}
	} else {
		return nil, errors.New("transactional domain user migration is not supported by this store")
	}

	removed := make([]string, 0, len(removedRoutes)+len(removedLinks))
	for _, item := range removedRoutes {
		if item != nil {
			removed = append(removed, item.ID)
		}
	}
	for _, item := range removedLinks {
		if item != nil {
			removed = append(removed, item.ID)
		}
	}
	upserted := []string{route.ID}
	for _, item := range upsertedLinks {
		if item != nil {
			upserted = append(upserted, item.ID)
		}
	}
	if s.sync != nil {
		for _, item := range removedRoutes {
			if item != nil {
				s.sync.DeleteHubDomainRoute(ctx, item.ID)
			}
		}
		s.sync.AppendHubDomainRoute(ctx, route)
		for _, item := range removedLinks {
			if item != nil {
				s.sync.DeleteHubUserLink(ctx, item.ID)
			}
		}
		for _, item := range upsertedLinks {
			if item != nil {
				s.sync.AppendHubUserLink(ctx, item)
			}
		}
	}
	s.refreshRoutesForce(ctx)
	if err := cleanupLocalUsers(ctx); err != nil {
		return nil, err
	}
	return &MigrationResult{Mode: "domain", Domain: domain, ToHubID: toHubID, RemovedIDs: removed, UpsertedIDs: upserted}, nil
}

func (s *Service) migrateTenantDomain(ctx context.Context, domain, sourceTenantID, tenantID, fromHubID, toHubID string) (*MigrationResult, error) {
	now := time.Now()
	route := &store.HubDomainRoute{ID: adminTenantDomainRouteID(tenantID, domain), HubID: toHubID, TenantID: tenantID, Domain: domain, Enabled: true, Priority: 0, CreatedAt: now, UpdatedAt: now}
	removedRoutes := []*store.HubDomainRoute{}
	removedLinks := []*store.HubUserLink{}
	upsertedLinks := []*store.HubUserLink{}
	if migrator, ok := s.routes.(transactionalDomainUserMigrator); ok {
		var err error
		removedRoutes, removedLinks, upsertedLinks, err = migrator.MigrateDomainAndEmailPatternToHub(ctx, domain, "*@"+domain, fromHubID, sourceTenantID, toHubID, tenantID, route, now)
		if err != nil {
			return nil, err
		}
	} else if migrator, ok := s.routes.(transactionalDomainMigrator); ok {
		var err error
		removedRoutes, err = migrator.MigrateDomainToHub(ctx, domain, fromHubID, sourceTenantID, route)
		if err != nil {
			return nil, err
		}
	} else {
		return nil, errors.New("transactional domain migration is not supported by this store")
	}
	removed := make([]string, 0, len(removedRoutes)+len(removedLinks))
	for _, item := range removedRoutes {
		if item != nil {
			removed = append(removed, item.ID)
		}
	}
	for _, item := range removedLinks {
		if item != nil {
			removed = append(removed, item.ID)
		}
	}
	upserted := []string{route.ID}
	for _, item := range upsertedLinks {
		if item != nil {
			upserted = append(upserted, item.ID)
		}
	}
	if s.sync != nil {
		for _, item := range removedRoutes {
			if item != nil {
				s.sync.DeleteHubDomainRoute(ctx, item.ID)
			}
		}
		s.sync.AppendHubDomainRoute(ctx, route)
		for _, item := range removedLinks {
			if item != nil {
				s.sync.DeleteHubUserLink(ctx, item.ID)
			}
		}
		for _, item := range upsertedLinks {
			if item != nil {
				s.sync.AppendHubUserLink(ctx, item)
			}
		}
	}
	s.refreshRoutesForce(ctx)
	return &MigrationResult{Mode: "domain", Domain: domain, ToHubID: toHubID, RemovedIDs: removed, UpsertedIDs: upserted}, nil
}

func (s *Service) RefreshUserInventory(ctx context.Context) (RefreshUserInventoryResult, error) {
	var result RefreshUserInventoryResult
	if s.hubs == nil {
		return result, nil
	}
	hubItems, err := s.listUserInventoryRefreshCandidates(ctx)
	if err != nil {
		return result, err
	}
	now := time.Now()
	for _, hub := range hubItems {
		if !hubCanAttemptDirectUserMigration(hub) {
			continue
		}
		tenantEmails, err := s.exportHubUserInventoryByTenant(ctx, hub)
		if err != nil {
			result.HubsFailed++
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", hub.ID, err))
			continue
		}
		if err := s.syncHubTenantUserEmailInventory(ctx, hub.ID, tenantEmails, now); err != nil {
			result.HubsFailed++
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", hub.ID, err))
			continue
		}
		if err := s.updateHubUserEmailCapabilities(ctx, hub, tenantEmails, now); err != nil {
			result.HubsFailed++
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", hub.ID, err))
			continue
		}
		result.HubsRefreshed++
		for _, emails := range tenantEmails {
			result.UsersIndexed += len(emails)
		}
	}
	s.refreshRoutesForce(ctx)
	return result, nil
}

func (s *Service) listUserInventoryRefreshCandidates(ctx context.Context) ([]*store.HubInstance, error) {
	if s == nil || s.hubs == nil {
		return nil, nil
	}
	if lister, ok := s.hubs.(hubUserInventoryRefreshCandidateLister); ok {
		return lister.ListUserInventoryRefreshCandidates(ctx)
	}
	hubItems, err := s.hubs.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*store.HubInstance, 0, len(hubItems))
	for _, hub := range hubItems {
		if hubCanAttemptDirectUserMigration(hub) {
			out = append(out, hub)
		}
	}
	return out, nil
}

func (s *Service) exportHubUserInventoryByTenant(ctx context.Context, hub *store.HubInstance) (map[string][]string, error) {
	tenantIDs := refreshInventoryTenantIDs(hubCapabilities(hub))
	out := map[string][]string{}
	for _, tenantID := range tenantIDs {
		var exported remoteUserMigrationExportResponse
		if err := s.callHubUserMigration(ctx, hub, "/api/center/user-migration/export", remoteUserMigrationRequest{HubSecretHash: hub.HubSecretHash, TenantID: tenantID}, &exported); err != nil {
			return nil, err
		}
		responseTenantID := normalizeHubSyncTenantID(exported.TenantID)
		if responseTenantID == "" {
			responseTenantID = tenantID
		}
		for _, raw := range exported.Users {
			var pkg remoteUserDataPackage
			if err := json.Unmarshal(raw, &pkg); err != nil || pkg.User == nil {
				continue
			}
			email := normalizeEmail(pkg.User.Email)
			if email == "" {
				continue
			}
			pkgTenantID := normalizeHubSyncTenantID(pkg.TenantID)
			if pkgTenantID == "" {
				pkgTenantID = normalizeHubSyncTenantID(pkg.User.TenantID)
			}
			if pkgTenantID == "" {
				pkgTenantID = responseTenantID
			}
			out[pkgTenantID] = append(out[pkgTenantID], email)
		}
		if _, ok := out[responseTenantID]; !ok {
			out[responseTenantID] = nil
		}
	}
	for tenantID, emails := range out {
		out[tenantID] = uniqueSortedEmails(emails)
	}
	return out, nil
}

func refreshInventoryTenantIDs(caps map[string]any) []string {
	seen := map[string]struct{}{}
	if len(tenantStringListCapabilityMap(caps["tenant_user_emails"], nil, true)) > 0 {
		for tenantID := range tenantUserEmailCapabilityMap(caps) {
			seen[normalizeHubSyncTenantID(tenantID)] = struct{}{}
		}
	}
	if len(capabilityStringList(caps["user_emails"])) > 0 {
		seen[""] = struct{}{}
	}
	for _, tenantID := range dashboardTenantIDs(caps, nil) {
		seen[normalizeHubSyncTenantID(tenantID)] = struct{}{}
	}
	if len(seen) == 0 {
		return []string{""}
	}
	out := make([]string, 0, len(seen))
	for tenantID := range seen {
		out = append(out, tenantID)
	}
	sort.Strings(out)
	return out
}

func uniqueSortedEmails(emails []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(emails))
	for _, rawEmail := range emails {
		email := normalizeEmail(rawEmail)
		if email == "" {
			continue
		}
		if _, ok := seen[email]; ok {
			continue
		}
		seen[email] = struct{}{}
		out = append(out, email)
	}
	sort.Strings(out)
	return out
}

func (s *Service) updateHubUserEmailCapabilities(ctx context.Context, hub *store.HubInstance, tenantEmails map[string][]string, now time.Time) error {
	if hub == nil {
		return nil
	}
	caps := map[string]any{}
	if strings.TrimSpace(hub.CapabilitiesJSON) != "" {
		_ = json.Unmarshal([]byte(hub.CapabilitiesJSON), &caps)
	}
	if len(tenantEmails) == 1 {
		if emails, ok := tenantEmails[""]; ok && len(tenantStringListCapabilityMap(caps["tenant_user_emails"], nil, true)) == 0 {
			return s.updateHubUserEmailCapability(ctx, hub, emails, now)
		}
	}
	byTenant := tenantUserEmailCapabilityMap(caps)
	for tenantID, emails := range tenantEmails {
		byTenant[strings.TrimSpace(tenantID)] = uniqueSortedEmails(emails)
	}
	counts := map[string]int{}
	flatEmails := make([]string, 0)
	for tenantID, values := range byTenant {
		emails := uniqueSortedEmails(values)
		byTenant[tenantID] = emails
		counts[tenantID] = len(emails)
		flatEmails = append(flatEmails, emails...)
	}
	caps["tenant_user_emails"] = byTenant
	caps["tenant_user_counts"] = counts
	caps["user_emails"] = uniqueSortedEmails(flatEmails)
	caps["user_count"] = len(caps["user_emails"].([]string))
	caps["supports_user_data_migration"] = true
	data, err := json.Marshal(caps)
	if err != nil {
		return err
	}
	copy := *hub
	copy.CapabilitiesJSON = string(data)
	copy.UpdatedAt = now
	if err := s.updateHubRegistration(ctx, &copy); err != nil {
		return err
	}
	s.recordHubInstance(ctx, &copy)
	return nil
}

func (s *Service) updateHubUserEmailCapability(ctx context.Context, hub *store.HubInstance, emails []string, now time.Time) error {
	return s.updateHubTenantUserEmailCapability(ctx, hub, "", emails, now)
}

func (s *Service) updateHubTenantUserEmailCapability(ctx context.Context, hub *store.HubInstance, tenantID string, emails []string, now time.Time) error {
	if hub == nil {
		return nil
	}
	tenantID = strings.TrimSpace(tenantID)
	caps := map[string]any{}
	if strings.TrimSpace(hub.CapabilitiesJSON) != "" {
		_ = json.Unmarshal([]byte(hub.CapabilitiesJSON), &caps)
	}
	normalized := make([]string, 0, len(emails))
	seen := map[string]struct{}{}
	for _, rawEmail := range emails {
		email := normalizeEmail(rawEmail)
		if email == "" {
			continue
		}
		if _, ok := seen[email]; ok {
			continue
		}
		seen[email] = struct{}{}
		normalized = append(normalized, email)
	}
	if len(tenantStringListCapabilityMap(caps["tenant_user_emails"], nil, true)) > 0 {
		byTenant := tenantUserEmailCapabilityMap(caps)
		byTenant[tenantID] = normalized
		caps["tenant_user_emails"] = byTenant
		counts := map[string]int{}
		for key, values := range byTenant {
			counts[key] = len(values)
		}
		caps["tenant_user_counts"] = counts
	} else {
		caps["user_emails"] = normalized
		caps["user_count"] = len(normalized)
	}
	caps["supports_user_data_migration"] = true
	data, err := json.Marshal(caps)
	if err != nil {
		return err
	}
	copy := *hub
	copy.CapabilitiesJSON = string(data)
	copy.UpdatedAt = now
	if err := s.updateHubRegistration(ctx, &copy); err != nil {
		return err
	}
	s.recordHubInstance(ctx, &copy)
	return nil
}

func (s *Service) removeHubUserEmailInventory(ctx context.Context, hub *store.HubInstance, tenantID string, removedEmails []string, now time.Time) error {
	if hub == nil || len(removedEmails) == 0 {
		return nil
	}
	tenantID = strings.TrimSpace(tenantID)
	removed := map[string]struct{}{}
	for _, rawEmail := range removedEmails {
		if email := normalizeEmail(rawEmail); email != "" {
			removed[email] = struct{}{}
		}
	}
	if len(removed) == 0 {
		return nil
	}
	caps := map[string]any{}
	if strings.TrimSpace(hub.CapabilitiesJSON) != "" {
		_ = json.Unmarshal([]byte(hub.CapabilitiesJSON), &caps)
	}
	if len(tenantStringListCapabilityMap(caps["tenant_user_emails"], nil, true)) > 0 {
		byTenant := tenantUserEmailCapabilityMap(caps)
		remaining := make([]string, 0)
		for _, rawEmail := range byTenant[tenantID] {
			email := normalizeEmail(rawEmail)
			if email == "" {
				continue
			}
			if _, ok := removed[email]; ok {
				continue
			}
			remaining = append(remaining, email)
		}
		if err := s.updateHubTenantUserEmailCapability(ctx, hub, tenantID, remaining, now); err != nil {
			return err
		}
		return s.syncHubTenantUserEmailInventory(ctx, hub.ID, map[string][]string{tenantID: remaining}, now)
	}
	remaining := make([]string, 0)
	for _, rawEmail := range capabilityStringList(caps["user_emails"]) {
		email := normalizeEmail(rawEmail)
		if email == "" {
			continue
		}
		if _, ok := removed[email]; ok {
			continue
		}
		remaining = append(remaining, email)
	}
	if err := s.updateHubUserEmailCapability(ctx, hub, remaining, now); err != nil {
		return err
	}
	return s.rebuildHubUserEmailInventory(ctx, hub.ID, remaining, now)
}

func (s *Service) prepareLocalUserMigration(ctx context.Context, sources []userMigrationSource, toHubID, targetTenantID string) (func(context.Context) error, error) {
	if len(sources) == 0 {
		return func(context.Context) error { return nil }, nil
	}
	toHub, err := s.hubs.GetByID(ctx, toHubID)
	if err != nil {
		return nil, err
	}
	if toHub == nil {
		return nil, ErrHubNotFound
	}
	packages := make([]json.RawMessage, 0)
	for _, source := range sources {
		sourceHub, err := s.hubs.GetByID(ctx, source.HubID)
		if err != nil {
			return nil, err
		}
		if sourceHub == nil || !hubSupportsDirectUserMigration(sourceHub) {
			continue
		}
		var resp remoteUserMigrationExportResponse
		if err := s.callHubUserMigration(ctx, sourceHub, "/api/center/user-migration/export", remoteUserMigrationRequest{HubSecretHash: sourceHub.HubSecretHash, TenantID: source.TenantID, Emails: source.Emails}, &resp); err != nil {
			return nil, err
		}
		packages = append(packages, resp.Users...)
	}
	if len(packages) == 0 {
		return func(context.Context) error { return nil }, nil
	}
	if !hubSupportsDirectUserMigration(toHub) {
		return nil, errors.New("target hub does not have migration endpoint credentials")
	}
	if err := s.callHubUserMigration(ctx, toHub, "/api/center/user-migration/import", remoteUserMigrationRequest{HubSecretHash: toHub.HubSecretHash, TenantID: targetTenantID, Users: packages}, nil); err != nil {
		return nil, err
	}
	cleanup := func(cleanupCtx context.Context) error {
		for _, source := range sources {
			sourceHub, err := s.hubs.GetByID(cleanupCtx, source.HubID)
			if err != nil {
				return err
			}
			if sourceHub == nil || !hubSupportsDirectUserMigration(sourceHub) {
				continue
			}
			if err := s.callHubUserMigration(cleanupCtx, sourceHub, "/api/center/user-migration/delete", remoteUserMigrationRequest{HubSecretHash: sourceHub.HubSecretHash, TenantID: source.TenantID, Emails: source.Emails}, nil); err != nil {
				return err
			}
			if err := s.removeHubUserEmailInventory(cleanupCtx, sourceHub, source.TenantID, source.Emails, time.Now()); err != nil {
				return err
			}
		}
		return nil
	}
	return cleanup, nil
}

func hubCanAttemptDirectUserMigration(hub *store.HubInstance) bool {
	if hub == nil || strings.TrimSpace(hub.BaseURL) == "" || strings.TrimSpace(hub.HubSecretHash) == "" {
		return false
	}
	baseURL := strings.ToLower(strings.TrimSpace(hub.BaseURL))
	return strings.HasPrefix(baseURL, "http://") || strings.HasPrefix(baseURL, "https://")
}

func hubSupportsDirectUserMigration(hub *store.HubInstance) bool {
	if !hubCanAttemptDirectUserMigration(hub) {
		return false
	}
	var caps map[string]any
	if strings.TrimSpace(hub.CapabilitiesJSON) == "" || json.Unmarshal([]byte(hub.CapabilitiesJSON), &caps) != nil {
		return false
	}
	for _, key := range []string{"supports_user_data_migration", "supportsUserDataMigration"} {
		if value, ok := caps[key].(bool); ok && value {
			return true
		}
	}
	return false
}

func (s *Service) callHubUserMigration(ctx context.Context, hub *store.HubInstance, path string, payload remoteUserMigrationRequest, out any) error {
	if s.client == nil {
		s.client = newHubsHTTPClient(30 * time.Second)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	url := strings.TrimRight(strings.TrimSpace(hub.BaseURL), "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := readLimitedHubResponse(resp.Body, hubUserMigrationResponseBodyLimit)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("hub user migration call %s failed with status %d: %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return err
		}
	}
	return nil
}

func readLimitedHubResponse(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = hubUserMigrationResponseBodyLimit
	}
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("hub response body exceeds %d bytes", limit)
	}
	return body, nil
}

func (s *Service) collectUserMigrationSources(ctx context.Context, pattern, fromHubID, toHubID, sourceTenantID string) ([]userMigrationSource, error) {
	out := map[string]*userMigrationSource{}
	order := []string{}
	seen := map[string]struct{}{}
	add := func(hubID, tenantID, email string) {
		hubID = strings.TrimSpace(hubID)
		tenantID = normalizeHubSyncTenantID(tenantID)
		email = normalizeEmail(email)
		if hubID == "" || email == "" || strings.TrimSpace(hubID) == strings.TrimSpace(toHubID) {
			return
		}
		if strings.TrimSpace(fromHubID) != "" && strings.TrimSpace(hubID) != strings.TrimSpace(fromHubID) {
			return
		}
		if normalizeHubSyncTenantID(sourceTenantID) != "" && tenantID != normalizeHubSyncTenantID(sourceTenantID) {
			return
		}
		if !wildcardEmailMatch(pattern, email) {
			return
		}
		key := hubID + "|" + tenantID + "|" + email
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		groupKey := hubID + "|" + tenantID
		group := out[groupKey]
		if group == nil {
			group = &userMigrationSource{HubID: hubID, TenantID: tenantID}
			out[groupKey] = group
			order = append(order, groupKey)
		}
		group.Emails = append(group.Emails, email)
	}

	if s.links != nil {
		links, err := listUserMigrationSourceLinksForPattern(ctx, s.links, pattern, fromHubID, sourceTenantID, toHubID)
		if err != nil {
			return nil, err
		}
		for _, link := range links {
			if link == nil || isOwnerLink(link) || isAdminUserLink(link) || isHubTenantAdminLink(link) {
				continue
			}
			add(link.HubID, link.TenantID, link.Email)
		}
	}

	if s.hubs != nil {
		hubs, err := listUserMigrationSourceHubs(ctx, s.hubs, fromHubID)
		if err != nil {
			return nil, err
		}
		for _, hub := range hubs {
			if hub == nil || strings.TrimSpace(hub.CapabilitiesJSON) == "" {
				continue
			}
			var caps map[string]any
			if err := json.Unmarshal([]byte(hub.CapabilitiesJSON), &caps); err != nil {
				continue
			}
			for tenantID, emails := range tenantUserEmailCapabilityMap(caps) {
				for _, email := range emails {
					add(hub.ID, tenantID, email)
				}
			}
		}
	}
	items := make([]userMigrationSource, 0, len(order))
	for _, key := range order {
		if source := out[key]; source != nil && len(source.Emails) > 0 {
			items = append(items, *source)
		}
	}
	return items, nil
}

func listUserMigrationSourceLinks(ctx context.Context, repo store.HubUserLinkRepository, fromHubID string) ([]*store.HubUserLink, error) {
	return listUserMigrationSourceLinksForPattern(ctx, repo, "*", fromHubID, "", "")
}

func listUserMigrationSourceLinksForPattern(ctx context.Context, repo store.HubUserLinkRepository, pattern, fromHubID, sourceTenantID, excludeHubID string) ([]*store.HubUserLink, error) {
	if lister, ok := repo.(hubUserMigrationSourceLinkLister); ok {
		return lister.ListMigrationSourceLinks(ctx, pattern, fromHubID, sourceTenantID, excludeHubID)
	}
	fromHubID = strings.TrimSpace(fromHubID)
	if fromHubID != "" {
		return listHubUserLinksByHub(ctx, repo, fromHubID)
	}
	return repo.ListAll(ctx)
}

func listUserMigrationSourceHubs(ctx context.Context, repo store.HubRepository, fromHubID string) ([]*store.HubInstance, error) {
	fromHubID = strings.TrimSpace(fromHubID)
	if fromHubID != "" {
		hub, err := repo.GetByID(ctx, fromHubID)
		if err != nil || hub == nil {
			return nil, err
		}
		return []*store.HubInstance{hub}, nil
	}
	return repo.ListAll(ctx)
}

func resolveMigrationTenants(legacyTenantID, sourceTenantID, targetTenantID string) (string, string) {
	legacyTenantID = normalizeHubSyncTenantID(legacyTenantID)
	sourceTenantID = normalizeHubSyncTenantID(sourceTenantID)
	targetTenantID = normalizeHubSyncTenantID(targetTenantID)
	if targetTenantID == "" {
		targetTenantID = legacyTenantID
	}
	if sourceTenantID == "" && legacyTenantID != "" {
		sourceTenantID = legacyTenantID
	}
	return sourceTenantID, targetTenantID
}

func migrationTenantPairs(sources []userMigrationSource, requestedSourceTenantID, requestedTargetTenantID string) []migrationTenantPair {
	requestedSourceTenantID = normalizeHubSyncTenantID(requestedSourceTenantID)
	requestedTargetTenantID = normalizeHubSyncTenantID(requestedTargetTenantID)
	if requestedTargetTenantID != "" {
		sourceTenantIDs := migrationSourceTenantIDs(sources)
		if len(sourceTenantIDs) == 0 {
			sourceTenantIDs = []string{requestedSourceTenantID}
		}
		out := make([]migrationTenantPair, 0, len(sourceTenantIDs))
		for _, sourceTenantID := range sourceTenantIDs {
			out = append(out, migrationTenantPair{SourceTenantID: sourceTenantID, TargetTenantID: requestedTargetTenantID})
		}
		return out
	}
	sourceTenantIDs := migrationSourceTenantIDs(sources)
	if len(sourceTenantIDs) == 0 {
		sourceTenantIDs = []string{requestedSourceTenantID}
	}
	out := make([]migrationTenantPair, 0, len(sourceTenantIDs))
	for _, sourceTenantID := range sourceTenantIDs {
		out = append(out, migrationTenantPair{SourceTenantID: sourceTenantID, TargetTenantID: sourceTenantID})
	}
	return out
}

func migrationSourceTenantIDs(sources []userMigrationSource) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0)
	for _, source := range sources {
		tenantID := normalizeHubSyncTenantID(source.TenantID)
		if _, ok := seen[tenantID]; ok {
			continue
		}
		seen[tenantID] = struct{}{}
		out = append(out, tenantID)
	}
	return out
}

func (s *Service) ensureTargetHub(ctx context.Context, hubID string) error {
	hub, err := s.hubs.GetByID(ctx, strings.TrimSpace(hubID))
	if err != nil {
		return err
	}
	if hub == nil {
		return ErrHubNotFound
	}
	if hub.IsDisabled || hub.Status == "disabled" {
		return ErrHubDisabled
	}
	return nil
}

type DigitalEmployeeAuthorizationUpdate struct {
	TenantID  string
	Quota     int
	Years     int
	Enabled   *bool
	StartDate string // optional ISO date (YYYY-MM-DD); if set, overrides the default base date for expiry calculation
}

func (s *Service) HubDigitalEmployeeAuthorizations(ctx context.Context, hubID string) (map[string]*corelib.DigitalEmployeeAuthorization, error) {
	hub, err := s.hubs.GetByID(ctx, strings.TrimSpace(hubID))
	if err != nil {
		return nil, err
	}
	if hub == nil {
		return nil, ErrHubNotFound
	}
	return s.hubDigitalEmployeeAuthorizations(ctx, hubID, hub)
}

// HubDigitalEmployeeAuthorizationsForHub builds the heartbeat authorization
// block from an already loaded hub row (see HeartbeatResult.Hub), avoiding a
// second row read and capabilities JSON parse on every heartbeat.
func (s *Service) HubDigitalEmployeeAuthorizationsForHub(ctx context.Context, hub *store.HubInstance) (map[string]*corelib.DigitalEmployeeAuthorization, error) {
	if hub == nil {
		return nil, ErrHubNotFound
	}
	return s.hubDigitalEmployeeAuthorizations(ctx, hub.ID, hub)
}

func (s *Service) hubDigitalEmployeeAuthorizations(ctx context.Context, hubID string, hub *store.HubInstance) (map[string]*corelib.DigitalEmployeeAuthorization, error) {
	out := map[string]*corelib.DigitalEmployeeAuthorization{}
	now := time.Now().UTC()
	// If authorization was never configured on this node (all fields at default),
	// return nil so the Hub preserves any previously received valid authorization.
	// This prevents HA replication lag from overwriting a correct quota with zero.
	if hub.DigitalEmployeeQuota != 0 || hub.DigitalEmployeeAuthorizationEnabled || hub.DigitalEmployeeAuthorizationExpiresAt != nil {
		auth := corelib.DigitalEmployeeAuthorization{
			Quota:   hub.DigitalEmployeeQuota,
			Enabled: hub.DigitalEmployeeAuthorizationEnabled,
		}
		if hub.DigitalEmployeeAuthorizationExpiresAt != nil {
			auth.ExpiresAt = hub.DigitalEmployeeAuthorizationExpiresAt.UTC().Format(time.RFC3339)
		}
		normalized := corelib.NormalizeDigitalEmployeeAuthorization(auth, now)
		out[""] = &normalized
	}
	tenantAuths, err := s.loadTenantDigitalEmployeeAuthorizations(ctx, hubID)
	if err != nil {
		return nil, err
	}
	for tenantID, auth := range tenantAuths {
		if strings.TrimSpace(tenantID) == "" || auth == nil {
			continue
		}
		normalized := corelib.NormalizeDigitalEmployeeAuthorization(*auth, now)
		out[strings.TrimSpace(tenantID)] = &normalized
	}
	return out, nil
}

// HubAllowExternalProviders returns whether the hub has been granted permission
// to add third-party LLM providers. This is stored directly on the hub record
// (same mechanism as digital employee authorization) and does not depend on the
// LLM module being initialized.
func (s *Service) HubAllowExternalProviders(ctx context.Context, hubID string) bool {
	hub, err := s.hubs.GetByID(ctx, strings.TrimSpace(hubID))
	if err != nil || hub == nil {
		return false
	}
	return hub.AllowExternalProviders
}

func (s *Service) UpdateDigitalEmployeeAuthorization(ctx context.Context, hubID string, req DigitalEmployeeAuthorizationUpdate) (*corelib.DigitalEmployeeAuthorization, error) {
	hubID = strings.TrimSpace(hubID)
	if strings.TrimSpace(req.TenantID) == "" {
		return nil, ErrDigitalEmployeeTenantRequired
	}
	tenantID := normalizeHubSyncTenantID(req.TenantID)
	if hubID == "" {
		return nil, errors.New("hub id is required")
	}
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return nil, err
	}
	if hub == nil {
		return nil, ErrHubNotFound
	}
	if tenantID == "" {
		return s.updateDefaultDigitalEmployeeAuthorization(ctx, hub, req)
	}
	return s.updateTenantDigitalEmployeeAuthorization(ctx, hubID, tenantID, req)
}

func (s *Service) updateDefaultDigitalEmployeeAuthorization(ctx context.Context, hub *store.HubInstance, req DigitalEmployeeAuthorizationUpdate) (*corelib.DigitalEmployeeAuthorization, error) {
	if hub == nil {
		return nil, ErrHubNotFound
	}
	updatedAt := time.Now()
	normalized, expiresAt, err := resolveDigitalEmployeeAuthorizationUpdate(req, hub.DigitalEmployeeQuota, hub.DigitalEmployeeAuthorizationExpiresAt, updatedAt.UTC())
	if err != nil {
		return nil, err
	}
	if err := s.hubs.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, normalized.Quota, normalized.Enabled, expiresAt, updatedAt); err != nil {
		return nil, err
	}
	if err := s.recordHubByID(ctx, hub.ID); err != nil {
		return nil, err
	}
	return &normalized, nil
}

func (s *Service) updateTenantDigitalEmployeeAuthorization(ctx context.Context, hubID, tenantID string, req DigitalEmployeeAuthorizationUpdate) (*corelib.DigitalEmployeeAuthorization, error) {
	items, err := s.loadTenantDigitalEmployeeAuthorizations(ctx, hubID)
	if err != nil {
		return nil, err
	}
	current := items[tenantID]
	currentQuota := 0
	var currentExpiresAt *time.Time
	if current != nil {
		currentQuota = current.Quota
		if strings.TrimSpace(current.ExpiresAt) != "" {
			if parsed, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(current.ExpiresAt)); parseErr == nil {
				currentExpiresAt = &parsed
			}
		}
	}
	normalized, _, err := resolveDigitalEmployeeAuthorizationUpdate(req, currentQuota, currentExpiresAt, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	items[tenantID] = &normalized
	if err := s.saveTenantDigitalEmployeeAuthorizations(ctx, hubID, items); err != nil {
		return nil, err
	}
	if err := s.recordHubByID(ctx, hubID); err != nil {
		return nil, err
	}
	return &normalized, nil
}

func resolveDigitalEmployeeAuthorizationUpdate(req DigitalEmployeeAuthorizationUpdate, currentQuota int, currentExpiresAt *time.Time, now time.Time) (corelib.DigitalEmployeeAuthorization, *time.Time, error) {
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	requestedQuota := req.Quota
	if requestedQuota == 0 && currentQuota > 0 {
		requestedQuota = currentQuota
	}
	if requestedQuota < currentQuota {
		return corelib.DigitalEmployeeAuthorization{}, nil, ErrDigitalEmployeeQuotaDecrease
	}
	if enabled && requestedQuota <= 0 {
		return corelib.DigitalEmployeeAuthorization{}, nil, ErrDigitalEmployeeQuotaRequired
	}
	if enabled && req.Years < 1 {
		return corelib.DigitalEmployeeAuthorization{}, nil, ErrDigitalEmployeeYearsRequired
	}
	var expiresAt *time.Time
	if enabled {
		base := now.UTC()
		if req.StartDate != "" {
			parsed, parseErr := time.Parse("2006-01-02", req.StartDate)
			if parseErr != nil {
				return corelib.DigitalEmployeeAuthorization{}, nil, fmt.Errorf("invalid start_date format (expected YYYY-MM-DD): %w", parseErr)
			}
			base = parsed.UTC()
		} else if currentExpiresAt != nil && currentExpiresAt.After(base) {
			base = currentExpiresAt.UTC()
		}
		next := base.AddDate(req.Years, 0, 0)
		if currentExpiresAt != nil && currentExpiresAt.After(next) {
			next = currentExpiresAt.UTC()
		}
		expiresAt = &next
	} else {
		expiresAt = currentExpiresAt
	}
	auth := corelib.DigitalEmployeeAuthorization{Quota: requestedQuota, Enabled: enabled}
	if expiresAt != nil {
		auth.ExpiresAt = expiresAt.UTC().Format(time.RFC3339)
	}
	return corelib.NormalizeDigitalEmployeeAuthorization(auth, now.UTC()), expiresAt, nil
}

func (s *Service) loadTenantDigitalEmployeeAuthorizations(ctx context.Context, hubID string) (map[string]*corelib.DigitalEmployeeAuthorization, error) {
	items := map[string]*corelib.DigitalEmployeeAuthorization{}
	if s.settings == nil {
		return items, nil
	}
	raw, err := s.settings.Get(ctx, tenantDigitalEmployeeAuthorizationsKey(hubID))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw) == "" {
		return items, nil
	}
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil, err
	}
	return sanitizeTenantDigitalEmployeeAuthorizations(items), nil
}

func (s *Service) saveTenantDigitalEmployeeAuthorizations(ctx context.Context, hubID string, items map[string]*corelib.DigitalEmployeeAuthorization) error {
	if s.settings == nil {
		return ErrDigitalEmployeeAuthorizationStoreUnavailable
	}
	items = sanitizeTenantDigitalEmployeeAuthorizations(items)
	data, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return s.settings.Set(ctx, tenantDigitalEmployeeAuthorizationsKey(hubID), string(data))
}

func sanitizeTenantDigitalEmployeeAuthorizations(items map[string]*corelib.DigitalEmployeeAuthorization) map[string]*corelib.DigitalEmployeeAuthorization {
	clean := map[string]*corelib.DigitalEmployeeAuthorization{}
	exactKeys := map[string]bool{}
	for rawTenantID, auth := range items {
		tenantID := normalizeHubSyncTenantID(rawTenantID)
		if tenantID == "" || auth == nil {
			continue
		}
		isExactKey := rawTenantID == tenantID
		if _, exists := clean[tenantID]; exists && exactKeys[tenantID] && !isExactKey {
			continue
		}
		clean[tenantID] = auth
		exactKeys[tenantID] = isExactKey
	}
	return clean
}

func tenantDigitalEmployeeAuthorizationsKey(hubID string) string {
	return systemKeyTenantDigitalEmployeeAuthorizations + ":" + strings.TrimSpace(hubID)
}

// HubVisibilityAuthority is the effective visibility plus, while an admin
// override is active, who set it. It is sent to hubs in the heartbeat
// response so a hub can show that Hub Center manages its visibility.
type HubVisibilityAuthority struct {
	Visibility string `json:"visibility"`
	Locked     bool   `json:"locked"`
	LockedBy   string `json:"locked_by,omitempty"`
}

func (s *Service) HubVisibilityAuthority(ctx context.Context, hubID string) (*HubVisibilityAuthority, error) {
	hub, err := s.hubs.GetByID(ctx, strings.TrimSpace(hubID))
	if err != nil || hub == nil {
		return nil, err
	}
	return s.HubVisibilityAuthorityForHub(hub), nil
}

// HubVisibilityAuthorityForHub builds the heartbeat visibility block from an
// already loaded hub row.
func (s *Service) HubVisibilityAuthorityForHub(hub *store.HubInstance) *HubVisibilityAuthority {
	if hub == nil {
		return nil
	}
	out := &HubVisibilityAuthority{Visibility: hub.Visibility, Locked: hub.VisibilityLocked}
	if hub.VisibilityLocked {
		out.LockedBy = hub.VisibilityLockedBy
	}
	return out
}

func (s *Service) UpdateVisibility(ctx context.Context, hubID, visibility, lockedBy string) error {
	if strings.TrimSpace(hubID) == "" {
		return errors.New("hub id is required")
	}
	lockedBy = strings.TrimSpace(lockedBy)
	if lockedBy == "" {
		lockedBy = "admin"
	}
	if err := s.hubs.UpdateVisibility(ctx, strings.TrimSpace(hubID), normalizeVisibility(visibility), lockedBy, time.Now()); err != nil {
		return err
	}
	if err := s.recordHubByID(ctx, hubID); err != nil {
		return err
	}
	s.refreshRoutesForce(ctx)
	return nil
}

func (s *Service) UpdateName(ctx context.Context, hubID, name string) (*store.HubInstance, error) {
	hubID = strings.TrimSpace(hubID)
	name = strings.TrimSpace(name)
	if hubID == "" {
		return nil, errors.New("hub id is required")
	}
	if name == "" {
		return nil, errors.New("hub name is required")
	}
	if len([]rune(name)) > 80 {
		return nil, errors.New("hub name must be at most 80 characters")
	}
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return nil, err
	}
	if hub == nil {
		return nil, ErrHubNotFound
	}
	now := time.Now()
	if err := s.hubs.UpdateName(ctx, hubID, name, now); err != nil {
		return nil, err
	}
	if err := s.saveHubAdminDisplayName(ctx, hubID, name); err != nil {
		return nil, err
	}
	hub.Name = name
	hub.UpdatedAt = now
	s.recordHubInstance(ctx, hub)
	return hub, nil
}

func (s *Service) hubAdminDisplayName(ctx context.Context, hubID string) (string, bool, error) {
	items, err := s.loadHubAdminDisplayNames(ctx)
	if err != nil {
		return "", false, err
	}
	name, ok := items[strings.TrimSpace(hubID)]
	name = strings.TrimSpace(name)
	return name, ok && name != "", nil
}

func (s *Service) loadHubAdminDisplayNames(ctx context.Context) (map[string]string, error) {
	items := map[string]string{}
	if s == nil || s.settings == nil {
		return items, nil
	}
	raw, err := s.settings.Get(ctx, systemKeyHubAdminDisplayNames)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw) == "" {
		return items, nil
	}
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil, err
	}
	clean := map[string]string{}
	for hubID, name := range items {
		hubID = strings.TrimSpace(hubID)
		name = strings.TrimSpace(name)
		if hubID == "" || name == "" {
			continue
		}
		clean[hubID] = name
	}
	return clean, nil
}

func (s *Service) saveHubAdminDisplayName(ctx context.Context, hubID, name string) error {
	if s == nil || s.settings == nil {
		return nil
	}
	items, err := s.loadHubAdminDisplayNames(ctx)
	if err != nil {
		return err
	}
	hubID = strings.TrimSpace(hubID)
	name = strings.TrimSpace(name)
	if hubID == "" || name == "" {
		return nil
	}
	items[hubID] = name
	data, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return s.settings.Set(ctx, systemKeyHubAdminDisplayNames, string(data))
}

func (s *Service) deleteHubAdminDisplayName(ctx context.Context, hubID string) error {
	if s == nil || s.settings == nil {
		return nil
	}
	items, err := s.loadHubAdminDisplayNames(ctx)
	if err != nil {
		return err
	}
	hubID = strings.TrimSpace(hubID)
	if hubID == "" {
		return nil
	}
	if _, ok := items[hubID]; !ok {
		return nil
	}
	delete(items, hubID)
	data, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return s.settings.Set(ctx, systemKeyHubAdminDisplayNames, string(data))
}

func (s *Service) DisableHub(ctx context.Context, hubID, reason string) error {
	if err := s.hubs.SetDisabled(ctx, hubID, true, strings.TrimSpace(reason), time.Now()); err != nil {
		return err
	}
	s.InvalidateHubAuth(hubID)
	if err := s.recordHubByID(ctx, hubID); err != nil {
		return err
	}
	s.refreshRoutesForce(ctx)
	return nil
}

func (s *Service) EnableHub(ctx context.Context, hubID string) error {
	if err := s.hubs.SetDisabled(ctx, hubID, false, "", time.Now()); err != nil {
		return err
	}
	s.InvalidateHubAuth(hubID)
	if err := s.recordHubByID(ctx, hubID); err != nil {
		return err
	}
	s.refreshRoutesForce(ctx)
	return nil
}

func (s *Service) DeleteHub(ctx context.Context, hubID string) error {
	hubID = strings.TrimSpace(hubID)
	if s.links != nil {
		items, err := listHubUserLinksByHub(ctx, s.links, hubID)
		if err != nil {
			return err
		}
		if err := s.links.DeleteByHubID(ctx, hubID); err != nil {
			return err
		}
		if s.sync != nil {
			for _, item := range items {
				if item == nil || strings.TrimSpace(item.HubID) != hubID {
					continue
				}
				s.sync.DeleteHubUserLink(ctx, item.ID)
			}
		}
	}
	var routes []*store.HubDomainRoute
	var routeListErr error
	if s.routes != nil {
		routes, routeListErr = listHubDomainRoutesByHub(ctx, s.routes, hubID)
		if routeListErr != nil {
			return routeListErr
		}
		if err := s.routes.DeleteByHubID(ctx, hubID); err != nil {
			return err
		}
	}
	if err := s.hubs.DeleteByID(ctx, hubID); err != nil {
		return err
	}
	s.InvalidateHubAuth(hubID)
	// Clean up invitation code routes associated with this hub.
	var invitationRoutes []*store.InvitationCodeRoute
	if s.invitationCodeRoutes != nil {
		if items, err := s.invitationCodeRoutes.ListByHubID(ctx, hubID); err == nil {
			invitationRoutes = items
		}
		_ = s.invitationCodeRoutes.DeleteByHubID(ctx, hubID)
	}
	if err := s.deleteHubRegistrationPolicy(ctx, hubID); err != nil {
		return err
	}
	if err := s.deleteHubAdminDisplayName(ctx, hubID); err != nil {
		return err
	}
	// Clean up per-hub in-memory caches.
	s.heartbeatWriteThrottle.Delete(hubID)
	s.knownPolicyHubs.Delete(hubID)
	if s.settings != nil {
		if err := s.settings.Set(ctx, tenantDigitalEmployeeAuthorizationsKey(hubID), "{}"); err != nil {
			return err
		}
	}
	if s.sync != nil {
		for _, route := range routes {
			if route == nil || strings.TrimSpace(route.HubID) != hubID {
				continue
			}
			s.sync.DeleteHubDomainRoute(ctx, route.ID)
		}
		s.sync.DeleteHubInstance(ctx, hubID)
		for _, item := range invitationRoutes {
			if item == nil {
				continue
			}
			s.sync.DeleteInvitationCodeRoute(ctx, item.Code)
		}
	}
	s.refreshRoutesForce(ctx)
	return nil
}

func listHubUserLinksByHub(ctx context.Context, repo store.HubUserLinkRepository, hubID string) ([]*store.HubUserLink, error) {
	if lister, ok := repo.(hubUserLinkByHubLister); ok {
		return lister.ListByHubID(ctx, hubID)
	}
	items, err := repo.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*store.HubUserLink, 0)
	for _, item := range items {
		if item != nil && strings.TrimSpace(item.HubID) == strings.TrimSpace(hubID) {
			out = append(out, item)
		}
	}
	return out, nil
}

// hubDomainRouteBatchApplier is implemented by route repositories that can
// apply a set of deletes and upserts in one transaction (P2-9). Callers fall
// back to per-row writes when the repository does not implement it.
type hubDomainRouteBatchApplier interface {
	ApplyHubDomainRouteChanges(ctx context.Context, deleteIDs []string, upserts []*store.HubDomainRoute) error
}

func listHubDomainRoutesByHub(ctx context.Context, repo store.HubDomainRouteRepository, hubID string) ([]*store.HubDomainRoute, error) {
	if lister, ok := repo.(hubDomainRouteByHubLister); ok {
		return lister.ListByHubID(ctx, hubID)
	}
	items, err := repo.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*store.HubDomainRoute, 0)
	for _, item := range items {
		if item != nil && strings.TrimSpace(item.HubID) == strings.TrimSpace(hubID) {
			out = append(out, item)
		}
	}
	return out, nil
}

func (s *Service) AddBlockedEmail(ctx context.Context, email, reason string) error {
	if s.blockedEmails == nil {
		return nil
	}
	now := time.Now()
	item := &store.BlockedEmail{ID: newID("be"), Email: normalizeEmail(email), Reason: strings.TrimSpace(reason), CreatedAt: now, UpdatedAt: now}
	if err := s.blockedEmails.Create(ctx, item); err != nil {
		return err
	}
	if s.sync != nil {
		s.sync.AppendBlockedEmail(ctx, item)
	}
	s.refreshRoutesForce(ctx)
	return nil
}

func (s *Service) ListBlockedEmails(ctx context.Context) ([]*store.BlockedEmail, error) {
	if s.blockedEmails == nil {
		return nil, nil
	}
	return s.blockedEmails.List(ctx)
}

func (s *Service) RemoveBlockedEmail(ctx context.Context, email string) error {
	if s.blockedEmails == nil {
		return nil
	}
	normalized := normalizeEmail(email)
	if err := s.blockedEmails.DeleteByEmail(ctx, normalized); err != nil {
		return err
	}
	if s.sync != nil {
		s.sync.DeleteBlockedEmail(ctx, normalized)
	}
	s.refreshRoutesForce(ctx)
	return nil
}

func (s *Service) AddBlockedIP(ctx context.Context, ip, reason string) error {
	if s.blockedIPs == nil {
		return nil
	}
	now := time.Now()
	item := &store.BlockedIP{ID: newID("bi"), IP: strings.TrimSpace(ip), Reason: strings.TrimSpace(reason), CreatedAt: now, UpdatedAt: now}
	if err := s.blockedIPs.Create(ctx, item); err != nil {
		return err
	}
	if s.sync != nil {
		s.sync.AppendBlockedIP(ctx, item)
	}
	s.refreshRoutesForce(ctx)
	return nil
}

func (s *Service) ListBlockedIPs(ctx context.Context) ([]*store.BlockedIP, error) {
	if s.blockedIPs == nil {
		return nil, nil
	}
	return s.blockedIPs.List(ctx)
}

func (s *Service) RemoveBlockedIP(ctx context.Context, ip string) error {
	if s.blockedIPs == nil {
		return nil
	}
	normalized := strings.TrimSpace(ip)
	if err := s.blockedIPs.DeleteByIP(ctx, normalized); err != nil {
		return err
	}
	if s.sync != nil {
		s.sync.DeleteBlockedIP(ctx, normalized)
	}
	s.refreshRoutesForce(ctx)
	return nil
}

func (s *Service) sendConfirmation(ctx context.Context, hubID, ownerEmail, hubName string) error {
	confirmURL, err := s.prepareConfirmation(ctx, hubID)
	if err != nil {
		return err
	}
	return s.mailer.SendHubRegistrationConfirmation(ctx, ownerEmail, confirmURL, hubName)
}

func (s *Service) preparePendingConfirmation(ctx context.Context, hubID string) (string, bool) {
	if s == nil || s.settings == nil || s.mailer == nil {
		log.Printf("[hubs] registration confirmation email skipped for hub %s: mail delivery is not configured", hubID)
		return "", false
	}
	confirmURL, err := s.prepareConfirmation(ctx, hubID)
	if err != nil {
		log.Printf("[hubs] registration confirmation token failed for hub %s: %v", hubID, err)
		return "", false
	}
	return confirmURL, true
}

func (s *Service) sendPendingConfirmation(ctx context.Context, hubID, ownerEmail, hubName, confirmURL string, ready bool) string {
	if !ready {
		return "Hub registration is pending confirmation; email was not sent, an administrator can confirm it manually"
	}
	if err := s.mailer.SendHubRegistrationConfirmation(ctx, ownerEmail, confirmURL, hubName); err != nil {
		log.Printf("[hubs] registration confirmation email failed for hub %s: %v", hubID, err)
		return "Hub registration is pending confirmation; email was not sent, an administrator can confirm it manually"
	}
	return "Hub registration confirmation sent"
}

func (s *Service) prepareConfirmation(ctx context.Context, hubID string) (string, error) {
	if s == nil || s.settings == nil {
		return "", fmt.Errorf("mail delivery is not configured")
	}
	tokenSecret, err := randomToken()
	if err != nil {
		return "", err
	}
	expiresAt := time.Now().Add(24 * time.Hour).Unix()
	state := confirmationTokenState{Tokens: []confirmationTokenRecord{{TokenHash: hashToken(tokenSecret), ExpiresAt: expiresAt}}}

	if s.settings != nil {
		raw, err := s.settings.Get(ctx, hubConfirmationPrefix+hubID)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(raw) != "" {
			var existing confirmationTokenState
			if err := json.Unmarshal([]byte(raw), &existing); err == nil {
				nowUnix := time.Now().Unix()
				for _, token := range existing.Tokens {
					if token.TokenHash == "" || token.ExpiresAt <= nowUnix {
						continue
					}
					state.Tokens = append(state.Tokens, token)
				}
			}
		}
	}

	if len(state.Tokens) > 5 {
		state.Tokens = state.Tokens[:5]
	}
	if err := s.settings.Set(ctx, hubConfirmationPrefix+hubID, mustJSON(state)); err != nil {
		return "", err
	}
	baseURL, err := s.PublicBaseURL(ctx)
	if err != nil {
		return "", err
	}
	if baseURL == "" {
		baseURL = strings.TrimRight(strings.TrimSpace(s.publicBaseURL), "/")
	}
	if baseURL == "" {
		baseURL = "http://127.0.0.1:9388"
	}
	return baseURL + "/hub-registration/confirm?token=" + hubID + "." + tokenSecret, nil
}

func (s *Service) PublicBaseURL(ctx context.Context) (string, error) {
	if s.settings == nil {
		return strings.TrimRight(strings.TrimSpace(s.publicBaseURL), "/"), nil
	}
	raw, err := s.settings.Get(ctx, systemKeyPublicBaseURL)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(raw) == "" {
		return strings.TrimRight(strings.TrimSpace(s.publicBaseURL), "/"), nil
	}
	var payload struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", err
	}
	if strings.TrimSpace(payload.Value) == "" {
		return strings.TrimRight(strings.TrimSpace(s.publicBaseURL), "/"), nil
	}
	return strings.TrimRight(strings.TrimSpace(payload.Value), "/"), nil
}

func (s *Service) SetPublicBaseURL(ctx context.Context, publicBaseURL string) (string, error) {
	publicBaseURL = strings.TrimRight(strings.TrimSpace(publicBaseURL), "/")
	if publicBaseURL == "" {
		return "", fmt.Errorf("hub center public base url is required")
	}
	if s.settings == nil {
		s.publicBaseURL = publicBaseURL
		return publicBaseURL, nil
	}
	if err := s.settings.Set(ctx, systemKeyPublicBaseURL, mustJSON(map[string]string{"value": publicBaseURL})); err != nil {
		return "", err
	}
	return publicBaseURL, nil
}

func (s *Service) syncOwnerLink(ctx context.Context, hubID, ownerEmail string, now time.Time) error {
	if s.links == nil || ownerEmail == "" {
		return nil
	}
	link := &store.HubUserLink{ID: primaryOwnerLinkID(hubID), HubID: hubID, Email: ownerEmail, IsDefault: true, CreatedAt: now, UpdatedAt: now}
	if err := s.links.Upsert(ctx, link); err != nil {
		return err
	}
	if s.sync != nil {
		s.sync.AppendHubUserLink(ctx, link)
	}
	return nil
}

func (s *Service) SyncHubUserLink(ctx context.Context, hubID, rawSecret, email string, isDefault bool, replaceAll bool, tenantIDOpt ...string) error {
	hubID = strings.TrimSpace(hubID)
	email = normalizeEmail(email)
	tenantID := ""
	if len(tenantIDOpt) > 0 {
		tenantID = normalizeHubSyncTenantID(tenantIDOpt[0])
	}
	if hubID == "" || email == "" {
		return errors.New("hub id and email are required")
	}
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return err
	}
	if hub == nil {
		return ErrHubUnauthorized
	}
	if rawSecret == "" || hub.HubSecretHash != hashToken(rawSecret) {
		return ErrHubUnauthorized
	}
	if hub.Status == "pending_confirmation" {
		return ErrHubPendingConfirmation
	}
	if hub.IsDisabled || hub.Status == "disabled" {
		return ErrHubDisabled
	}
	if s.links == nil {
		return nil
	}
	allowed, err := s.userRouteAllowedByDomain(ctx, hubID, tenantID, email)
	if err != nil {
		return err
	}
	if !allowed {
		return nil
	}
	items, err := s.links.ListByEmail(ctx, email)
	if err != nil {
		return err
	}
	// A migration route records an explicit, identity-wide ownership decision.
	// It must win even when a restored/old Hub reports the same address in a
	// different tenant, otherwise that Hub can recreate a default link and win
	// route selection by accident.
	for _, item := range items {
		if isAdminMigrationUserLink(item) {
			return nil
		}
	}
	if !replaceAll {
		// Normal sync: only replace links for the same tenantID.
		// HubCenter administrator-managed links for the same tenant are
		// preserved (skip sync). Hub-reported administrator inventory is not
		// a routing override and must survive separately from this user sync.
		for _, item := range items {
			if item != nil && isAdminUserLink(item) && normalizeHubSyncTenantID(item.TenantID) == tenantID {
				return nil
			}
		}
		for _, item := range items {
			if item == nil || isOwnerLink(item) || isAdminUserLink(item) || isHubTenantAdminLink(item) {
				continue
			}
			if normalizeHubSyncTenantID(item.TenantID) != tenantID {
				continue
			}
			if err := s.links.DeleteByID(ctx, item.ID); err != nil {
				return err
			}
			if s.sync != nil {
				s.sync.DeleteHubUserLink(ctx, item.ID)
			}
		}
	} else {
		// ReplaceAll: invitation-code enrollment — remove ALL existing links
		// for this email (across all hubs and tenants) to fully migrate the user.
		// Owner links and every administrator inventory/override link are
		// preserved. Invitation onboarding must never erase a Hub admin record.
		for _, item := range items {
			if item == nil || isOwnerLink(item) || isHubTenantAdminLink(item) {
				continue
			}
			// Preserve admin links that point to the NEW hub (admin set up the invite).
			if isAdminUserLink(item) && item.HubID == hubID {
				continue
			}
			if err := s.links.DeleteByID(ctx, item.ID); err != nil {
				return err
			}
			if s.sync != nil {
				s.sync.DeleteHubUserLink(ctx, item.ID)
			}
		}
		log.Printf("[hub-user-link] replace_all: removed existing routes for email=%s before creating route to hub=%s", email, hubID)
	}
	now := time.Now()
	link := &store.HubUserLink{ID: primaryUserLinkIDForTenant(hubID, tenantID, email), HubID: hubID, TenantID: tenantID, Email: email, IsDefault: isDefault && tenantID == "", CreatedAt: now, UpdatedAt: now}
	if err := s.links.Upsert(ctx, link); err != nil {
		return err
	}
	if s.sync != nil {
		s.sync.AppendHubUserLink(ctx, link)
	}
	s.refreshRoutesForce(ctx)
	return nil
}

// SyncHubTenantAdminLink records a Hub-reported tenant administrator without
// creating an ordinary user route. An identity may hold both roles, but each
// role is represented by its own link type.
func (s *Service) SyncHubTenantAdminLink(ctx context.Context, hubID, rawSecret, email, tenantID, previousEmail string, inventoryRevisionOpt ...string) error {
	s.tenantAdminInventoryMu.Lock()
	defer s.tenantAdminInventoryMu.Unlock()
	hubID = strings.TrimSpace(hubID)
	email = normalizeEmail(email)
	rawTenantID := strings.TrimSpace(tenantID)
	tenantID = normalizeHubSyncTenantID(rawTenantID)
	previousEmail = normalizeEmail(previousEmail)
	inventoryRevision := ""
	if len(inventoryRevisionOpt) > 0 {
		inventoryRevision = normalizeTenantAdminInventoryRevision(inventoryRevisionOpt[0])
	}
	if hubID == "" || email == "" || rawTenantID == "" {
		return errors.New("hub id, tenant id, and administrator email are required")
	}
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return err
	}
	if hub == nil || rawSecret == "" || hub.HubSecretHash != hashToken(rawSecret) {
		return ErrHubUnauthorized
	}
	if hub.Status == "pending_confirmation" {
		return ErrHubPendingConfirmation
	}
	if hub.IsDisabled || hub.Status == "disabled" {
		return ErrHubDisabled
	}
	if s.links == nil {
		return nil
	}
	if inventoryRevision != "" {
		caps := hubCapabilities(hub)
		if !shouldApplyTenantAdminInventoryRevision(caps, inventoryRevision) {
			return nil
		}
		caps["tenant_admin_inventory_revision"] = inventoryRevision
		data, err := json.Marshal(caps)
		if err != nil {
			return err
		}
		updatedHub := *hub
		updatedHub.CapabilitiesJSON = string(data)
		updatedHub.UpdatedAt = time.Now()
		if err := s.updateHubRegistration(ctx, &updatedHub); err != nil {
			return err
		}
		hub = &updatedHub
		s.recordHubInstance(ctx, hub)
	}
	// Remove a superseded identity before publishing the replacement. Otherwise
	// a failed delete would leave two addresses authorized as tenant admins.
	if previousEmail != "" && previousEmail != email {
		previousID := hubTenantAdminLinkIDForTenant(hubID, tenantID, previousEmail)
		if err := s.links.DeleteByID(ctx, previousID); err != nil {
			return err
		}
		if s.sync != nil {
			s.sync.DeleteHubUserLink(ctx, previousID)
		}
	}
	now := time.Now()
	link := &store.HubUserLink{ID: hubTenantAdminLinkIDForTenant(hubID, tenantID, email), HubID: hubID, TenantID: tenantID, Email: email, IsDefault: false, CreatedAt: now, UpdatedAt: now}
	if err := s.links.Upsert(ctx, link); err != nil {
		return err
	}
	if s.sync != nil {
		s.sync.AppendHubUserLink(ctx, link)
	}
	s.refreshRoutesForce(ctx)
	return nil
}

func (s *Service) DeleteHubUserLink(ctx context.Context, hubID, rawSecret, email string, tenantIDOpt ...string) error {
	hubID = strings.TrimSpace(hubID)
	email = normalizeEmail(email)
	tenantID := ""
	if len(tenantIDOpt) > 0 {
		tenantID = normalizeHubSyncTenantID(tenantIDOpt[0])
	}
	if hubID == "" || email == "" {
		return errors.New("hub id and email are required")
	}
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return err
	}
	if hub == nil {
		return ErrHubUnauthorized
	}
	if rawSecret == "" || hub.HubSecretHash != hashToken(rawSecret) {
		return ErrHubUnauthorized
	}
	if hub.Status == "pending_confirmation" {
		return ErrHubPendingConfirmation
	}
	if hub.IsDisabled || hub.Status == "disabled" {
		return ErrHubDisabled
	}
	if s.links == nil {
		return nil
	}
	removed, err := s.deleteHubUserLinksByScope(ctx, hubID, tenantID, email)
	if err != nil {
		return err
	}
	if s.sync != nil {
		for _, item := range removed {
			if item != nil {
				s.sync.DeleteHubUserLink(ctx, item.ID)
			}
		}
	}
	s.refreshRoutesForce(ctx)
	return nil
}

func (s *Service) deleteHubUserLinksByScope(ctx context.Context, hubID, tenantID, email string) ([]*store.HubUserLink, error) {
	if deleter, ok := s.links.(hubUserLinkScopedDeleter); ok {
		return deleter.DeleteByHubTenantEmail(ctx, hubID, tenantID, email)
	}
	items, err := s.links.ListByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	removed := make([]*store.HubUserLink, 0)
	for _, item := range items {
		if item == nil || isOwnerLink(item) || isAdminUserLink(item) || isHubTenantAdminLink(item) {
			continue
		}
		if strings.TrimSpace(item.HubID) != strings.TrimSpace(hubID) || normalizeHubSyncTenantID(item.TenantID) != normalizeHubSyncTenantID(tenantID) {
			continue
		}
		if err := s.links.DeleteByID(ctx, item.ID); err != nil {
			return nil, err
		}
		removed = append(removed, item)
	}
	return removed, nil
}

// ReconcileStaleUserRoutes removes only provably stale, Hub-synced routes.
// It is intentionally centralised in HubCenter: individual Hubs must never
// replay their complete user database as an ownership repair mechanism, since
// that turns a transient outage or restored backup into a last-writer-wins
// route conflict.
func (s *Service) ReconcileStaleUserRoutes(ctx context.Context) (RouteReconciliationResult, error) {
	var result RouteReconciliationResult
	if s == nil || s.links == nil || s.hubs == nil {
		return result, nil
	}
	links, err := s.links.ListAll(ctx)
	if err != nil {
		return result, err
	}
	hubsByID := make(map[string]*store.HubInstance)
	seen := make(map[string]struct{})
	for _, link := range links {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if link == nil || isOwnerLink(link) || isAdminUserLink(link) || isHubTenantAdminLink(link) {
			result.Skipped++
			continue
		}
		email := normalizeEmail(link.Email)
		tenantID := normalizeHubSyncTenantID(link.TenantID)
		if email == "" || strings.TrimSpace(link.HubID) == "" {
			result.Skipped++
			continue
		}
		key := strings.TrimSpace(link.HubID) + "\x00" + tenantID + "\x00" + email
		if _, ok := seen[key]; ok {
			result.Skipped++
			continue
		}
		seen[key] = struct{}{}
		hub, ok := hubsByID[link.HubID]
		if !ok {
			hub, err = s.hubs.GetByID(ctx, link.HubID)
			if err != nil {
				return result, err
			}
			hubsByID[link.HubID] = hub
		}
		if hub == nil || hub.IsDisabled || strings.EqualFold(strings.TrimSpace(hub.Status), "disabled") || strings.TrimSpace(hub.BaseURL) == "" {
			result.Skipped++
			continue
		}

		result.Checked++
		probeCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		exists, probeErr := s.probeHubUserExists(probeCtx, hub, email, tenantID)
		cancel()
		if probeErr != nil {
			result.Failed++
			continue
		}
		if exists {
			continue
		}
		removed, deleteErr := s.deleteHubUserLinksByScope(ctx, link.HubID, tenantID, email)
		if deleteErr != nil {
			result.Failed++
			continue
		}
		for _, item := range removed {
			if item != nil && s.sync != nil {
				s.sync.DeleteHubUserLink(ctx, item.ID)
			}
		}
		result.Cleaned += len(removed)
	}
	if result.Cleaned > 0 {
		s.refreshRoutesForce(ctx)
		log.Printf("[routing] reconciled stale routes checked=%d cleaned=%d skipped=%d failed=%d", result.Checked, result.Cleaned, result.Skipped, result.Failed)
	}
	return result, nil
}

func normalizeHubSyncTenantID(tenantID string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "tenant_default" {
		return ""
	}
	return tenantID
}

func (s *Service) rebuildHubUserEmailInventory(ctx context.Context, hubID string, emails []string, now time.Time) error {
	if s.links == nil || strings.TrimSpace(hubID) == "" {
		return nil
	}
	current := map[string]struct{}{}
	for _, rawEmail := range emails {
		email := normalizeEmail(rawEmail)
		if email != "" {
			current[email] = struct{}{}
		}
	}
	items, err := listHubUserLinksByHub(ctx, s.links, hubID)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item == nil || strings.TrimSpace(item.HubID) != strings.TrimSpace(hubID) || isOwnerLink(item) || isAdminUserLink(item) {
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(item.ID), "hul_user_"+strings.TrimSpace(hubID)+"_") {
			continue
		}
		email := normalizeEmail(item.Email)
		if _, ok := current[email]; ok {
			continue
		}
		if err := s.links.DeleteByID(ctx, item.ID); err != nil {
			return err
		}
		if s.sync != nil {
			s.sync.DeleteHubUserLink(ctx, item.ID)
		}
	}
	return s.syncHubUserEmailInventory(ctx, hubID, emails, now)
}

func (s *Service) syncHubUserEmailInventory(ctx context.Context, hubID string, emails []string, now time.Time) error {
	return s.syncHubTenantUserEmailInventory(ctx, hubID, map[string][]string{"": emails}, now)
}

func (s *Service) syncHubUserInventoriesFromCapabilities(ctx context.Context, hubID string, caps map[string]any, now time.Time) error {
	users := tenantUserEmailCapabilityMap(caps)
	if err := s.syncHubTenantUserEmailInventory(ctx, hubID, users, now); err != nil {
		return err
	}
	// Older Hubs do not advertise tenant_admin_emails. Treat an absent key as
	// "role inventory unknown", not as an empty authoritative inventory: a
	// rolling upgrade must never erase administrator records just because an
	// older Hub sent its regular heartbeat. Once the key is present, including
	// an explicitly empty map, it is authoritative and reconciles removals.
	if _, advertised := caps["tenant_admin_emails"]; !advertised {
		return nil
	}
	return s.syncHubTenantAdminEmailInventory(ctx, hubID, tenantAdminEmailCapabilityMap(caps), users, now)
}

func normalizeTenantAdminInventoryRevision(value any) string {
	revision := strings.TrimSpace(fmt.Sprint(value))
	if revision == "" || revision == "<nil>" {
		return ""
	}
	if _, err := time.Parse(time.RFC3339Nano, revision); err != nil {
		return ""
	}
	return revision
}

func shouldApplyTenantAdminInventoryRevision(currentCaps map[string]any, incomingRevision string) bool {
	incomingRevision = normalizeTenantAdminInventoryRevision(incomingRevision)
	if incomingRevision == "" {
		return true
	}
	currentRevision := normalizeTenantAdminInventoryRevision(currentCaps["tenant_admin_inventory_revision"])
	if currentRevision == "" {
		return true
	}
	incomingAt, _ := time.Parse(time.RFC3339Nano, incomingRevision)
	currentAt, _ := time.Parse(time.RFC3339Nano, currentRevision)
	return !incomingAt.Before(currentAt)
}

func shouldApplyTenantAdminInventory(currentCaps, incomingCaps map[string]any) bool {
	if _, advertised := incomingCaps["tenant_admin_emails"]; !advertised {
		return true
	}
	return shouldApplyTenantAdminInventoryRevision(currentCaps, normalizeTenantAdminInventoryRevision(incomingCaps["tenant_admin_inventory_revision"]))
}

// preserveTenantAdminInventoryCapabilities prevents an older heartbeat from
// overwriting the authoritative inventory already held by HubCenter.
func preserveTenantAdminInventoryCapabilities(incomingCaps, currentCaps map[string]any) {
	for _, key := range []string{"tenant_admin_emails", "tenant_admin_counts", "tenant_admin_inventory_revision"} {
		if value, ok := currentCaps[key]; ok {
			incomingCaps[key] = value
		} else {
			delete(incomingCaps, key)
		}
	}
}

func (s *Service) syncHubTenantUserEmailInventory(ctx context.Context, hubID string, tenantEmails map[string][]string, now time.Time) error {
	if s.links == nil || strings.TrimSpace(hubID) == "" {
		return nil
	}
	routeChecker, err := s.newUserRouteDomainChecker(ctx)
	if err != nil {
		return err
	}
	// P2-7: load the hub's links once and diff against the desired inventory
	// instead of ListByEmail + Upsert + HA append for every email on every
	// capability change.
	existingLinks, err := listHubUserLinksByHub(ctx, s.links, hubID)
	if err != nil {
		return err
	}
	existingByID := make(map[string]*store.HubUserLink, len(existingLinks))
	for _, item := range existingLinks {
		if item != nil {
			existingByID[item.ID] = item
		}
	}
	seen := map[string]struct{}{}
	seenByTenant := map[string]map[string]struct{}{}
	desiredIDs := map[string]struct{}{}
	candidates := make([]*store.HubUserLink, 0)
	removedIDs := map[string]struct{}{}
	for tenantID, emails := range tenantEmails {
		tenantID = normalizeHubSyncTenantID(tenantID)
		if seenByTenant[tenantID] == nil {
			seenByTenant[tenantID] = map[string]struct{}{}
		}
		for _, rawEmail := range emails {
			email := normalizeEmail(rawEmail)
			if email == "" {
				continue
			}
			allowed := routeChecker.allowed(hubID, tenantID, email)
			if !allowed {
				removed, err := s.deleteHubUserLinksByScope(ctx, hubID, tenantID, email)
				if err != nil {
					return err
				}
				for _, item := range removed {
					if item == nil {
						continue
					}
					removedIDs[item.ID] = struct{}{}
					if s.sync != nil {
						s.sync.DeleteHubUserLink(ctx, item.ID)
					}
				}
				continue
			}
			seenKey := tenantID + "\x00" + email
			if _, ok := seen[seenKey]; ok {
				continue
			}
			seen[seenKey] = struct{}{}
			seenByTenant[tenantID][email] = struct{}{}

			linkID := primaryUserLinkIDForTenant(hubID, tenantID, email)
			desiredIDs[linkID] = struct{}{}
			want := &store.HubUserLink{ID: linkID, HubID: hubID, TenantID: tenantID, Email: email, IsDefault: false, CreatedAt: now, UpdatedAt: now}
			if current := existingByID[linkID]; current != nil {
				if hubUserLinkMatchesInventory(current, want) {
					continue
				}
				want.CreatedAt = current.CreatedAt
			}
			candidates = append(candidates, want)
		}
	}

	upserts := candidates
	if len(candidates) > 0 {
		migrationEmails, adminTenantEmails, err := s.adminManagedUserLinkEmails(ctx, candidates)
		if err != nil {
			return err
		}
		if len(migrationEmails) > 0 || len(adminTenantEmails) > 0 {
			upserts = make([]*store.HubUserLink, 0, len(candidates))
			for _, want := range candidates {
				email := normalizeEmail(want.Email)
				if _, blocked := migrationEmails[email]; blocked {
					continue
				}
				if _, blocked := adminTenantEmails[normalizeHubSyncTenantID(want.TenantID)+"\x00"+email]; blocked {
					continue
				}
				upserts = append(upserts, want)
			}
		}
	}

	deleteIDs := make([]string, 0)
	for _, item := range existingLinks {
		if item == nil || strings.TrimSpace(item.HubID) != strings.TrimSpace(hubID) || isOwnerLink(item) || isAdminUserLink(item) {
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(item.ID), "hul_user_"+strings.TrimSpace(hubID)+"_") {
			continue
		}
		if _, ok := removedIDs[item.ID]; ok {
			continue
		}
		if _, ok := desiredIDs[item.ID]; ok {
			continue
		}
		tenantID := normalizeHubSyncTenantID(item.TenantID)
		seenEmails, ok := seenByTenant[tenantID]
		if !ok {
			continue
		}
		if _, ok := seenEmails[normalizeEmail(item.Email)]; ok {
			continue
		}
		deleteIDs = append(deleteIDs, item.ID)
	}
	return s.applyHubUserLinkChanges(ctx, deleteIDs, upserts)
}

// syncHubTenantAdminEmailInventory records Hub-reported tenant administrators
// separately.  A Hub administrator is useful in administrative route
// diagnostics, but is not evidence that this identity is an ordinary user of
// the tenant and must not participate in public onboarding routing.
//
// The ordinary inventory is supplied to safely remove old hul_user_ records
// left by versions that incorrectly reported administrators as users.  An
// email which is genuinely both a user and an administrator keeps its user
// route.
func (s *Service) syncHubTenantAdminEmailInventory(ctx context.Context, hubID string, tenantAdmins, tenantUsers map[string][]string, now time.Time) error {
	if s.links == nil || strings.TrimSpace(hubID) == "" {
		return nil
	}
	existingLinks, err := listHubUserLinksByHub(ctx, s.links, hubID)
	if err != nil {
		return err
	}
	existingByID := make(map[string]*store.HubUserLink, len(existingLinks))
	for _, item := range existingLinks {
		if item != nil {
			existingByID[item.ID] = item
		}
	}
	seenByTenant := map[string]map[string]struct{}{}
	upserts := make([]*store.HubUserLink, 0)
	legacyDeletes := map[string]struct{}{}
	deleteIDs := make([]string, 0)
	for tenantID, emails := range tenantAdmins {
		tenantID = normalizeHubSyncTenantID(tenantID)
		if seenByTenant[tenantID] == nil {
			seenByTenant[tenantID] = map[string]struct{}{}
		}
		for _, rawEmail := range emails {
			email := normalizeEmail(rawEmail)
			if email == "" {
				continue
			}
			if _, duplicate := seenByTenant[tenantID][email]; duplicate {
				continue
			}
			seenByTenant[tenantID][email] = struct{}{}
			want := &store.HubUserLink{ID: hubTenantAdminLinkIDForTenant(hubID, tenantID, email), HubID: hubID, TenantID: tenantID, Email: email, IsDefault: false, CreatedAt: now, UpdatedAt: now}
			if current := existingByID[want.ID]; current != nil {
				if !hubUserLinkMatchesInventory(current, want) {
					want.CreatedAt = current.CreatedAt
					upserts = append(upserts, want)
				}
			} else {
				upserts = append(upserts, want)
			}
			if containsNormalizedEmail(tenantUsers[tenantID], email) {
				continue
			}
			legacyID := primaryUserLinkIDForTenant(hubID, tenantID, email)
			if _, exists := existingByID[legacyID]; !exists {
				continue
			}
			if _, queued := legacyDeletes[legacyID]; queued {
				continue
			}
			legacyDeletes[legacyID] = struct{}{}
			deleteIDs = append(deleteIDs, legacyID)
		}
	}
	for _, item := range existingLinks {
		if item == nil || strings.TrimSpace(item.HubID) != strings.TrimSpace(hubID) || !isHubTenantAdminLink(item) {
			continue
		}
		tenantID := normalizeHubSyncTenantID(item.TenantID)
		if _, ok := seenByTenant[tenantID][normalizeEmail(item.Email)]; ok {
			continue
		}
		if _, queued := legacyDeletes[item.ID]; queued {
			continue
		}
		deleteIDs = append(deleteIDs, item.ID)
	}
	return s.applyHubUserLinkChanges(ctx, deleteIDs, upserts)
}
func hubUserLinkMatchesInventory(current, want *store.HubUserLink) bool {
	if current == nil || want == nil {
		return current == want
	}
	return strings.TrimSpace(current.HubID) == strings.TrimSpace(want.HubID) &&
		normalizeHubSyncTenantID(current.TenantID) == normalizeHubSyncTenantID(want.TenantID) &&
		normalizeEmail(current.Email) == normalizeEmail(want.Email) &&
		current.IsDefault == want.IsDefault
}

// adminManagedUserLinkEmails resolves the administrator-managed links of the
// candidate emails with one batch query when the repository supports it, and
// falls back to ListByEmail otherwise. The result mirrors the previous
// per-email checks: an admin migration link blocks every tenant, an admin user
// link blocks only its own tenant.
func (s *Service) adminManagedUserLinkEmails(ctx context.Context, candidates []*store.HubUserLink) (map[string]struct{}, map[string]struct{}, error) {
	migrationEmails := map[string]struct{}{}
	adminTenantEmails := map[string]struct{}{}
	if len(candidates) == 0 {
		return migrationEmails, adminTenantEmails, nil
	}
	seenEmails := map[string]struct{}{}
	emails := make([]string, 0, len(candidates))
	for _, want := range candidates {
		if want == nil {
			continue
		}
		email := normalizeEmail(want.Email)
		if email == "" {
			continue
		}
		if _, ok := seenEmails[email]; ok {
			continue
		}
		seenEmails[email] = struct{}{}
		emails = append(emails, email)
	}
	var items []*store.HubUserLink
	if lister, ok := s.links.(hubUserLinkBatchEmailLister); ok {
		batch, err := lister.ListByEmails(ctx, emails)
		if err != nil {
			return nil, nil, err
		}
		items = batch
	} else {
		for _, email := range emails {
			batch, err := s.links.ListByEmail(ctx, email)
			if err != nil {
				return nil, nil, err
			}
			items = append(items, batch...)
		}
	}
	for _, item := range items {
		if item == nil {
			continue
		}
		email := normalizeEmail(item.Email)
		if email == "" {
			continue
		}
		if isAdminMigrationUserLink(item) {
			migrationEmails[email] = struct{}{}
			continue
		}
		if isAdminUserLink(item) {
			adminTenantEmails[normalizeHubSyncTenantID(item.TenantID)+"\x00"+email] = struct{}{}
		}
	}
	return migrationEmails, adminTenantEmails, nil
}

// applyHubUserLinkChanges commits the link diff in one transaction when the
// repository supports it and emits HA ops only after the rows committed.
func (s *Service) applyHubUserLinkChanges(ctx context.Context, deleteIDs []string, upserts []*store.HubUserLink) error {
	if len(deleteIDs) == 0 && len(upserts) == 0 {
		return nil
	}
	if batch, ok := s.links.(hubUserLinkBatchApplier); ok {
		if err := batch.ApplyHubUserLinkChanges(ctx, deleteIDs, upserts); err != nil {
			return err
		}
	} else {
		for _, link := range upserts {
			if err := s.links.Upsert(ctx, link); err != nil {
				return err
			}
		}
		for _, id := range deleteIDs {
			if err := s.links.DeleteByID(ctx, id); err != nil {
				return err
			}
		}
	}
	if s.sync != nil {
		for _, link := range upserts {
			s.sync.AppendHubUserLink(ctx, link)
		}
		for _, id := range deleteIDs {
			s.sync.DeleteHubUserLink(ctx, id)
		}
	}
	return nil
}

type userRouteDomainChecker struct {
	byDomain map[string][]userRouteDomainCandidate
}

type userRouteDomainCandidate struct {
	route *store.HubDomainRoute
	hub   *store.HubInstance
}

func (s *Service) newUserRouteDomainChecker(ctx context.Context) (*userRouteDomainChecker, error) {
	checker := &userRouteDomainChecker{byDomain: map[string][]userRouteDomainCandidate{}}
	if s == nil || s.routes == nil {
		return checker, nil
	}
	routes, err := s.routes.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	hubsByID := map[string]*store.HubInstance{}
	for _, route := range routes {
		if route == nil || !route.Enabled {
			continue
		}
		domain := normalizeCorporateEmailDomain(route.Domain)
		if domain == "" {
			continue
		}
		hubID := strings.TrimSpace(route.HubID)
		hub, ok := hubsByID[hubID]
		if !ok && s.hubs != nil {
			hub, err = s.hubs.GetByID(ctx, hubID)
			if err != nil {
				return nil, err
			}
			hubsByID[hubID] = hub
		}
		if !hubDomainRouteActive(hub) {
			continue
		}
		checker.byDomain[domain] = append(checker.byDomain[domain], userRouteDomainCandidate{route: route, hub: hub})
	}
	return checker, nil
}

func (c *userRouteDomainChecker) allowed(hubID, tenantID, email string) bool {
	if c == nil || len(c.byDomain) == 0 {
		return true
	}
	domain := normalizeCorporateEmailDomain(extractEmailDomain(email))
	if domain == "" {
		return true
	}
	tenantID = normalizeHubSyncTenantID(tenantID)
	hubID = strings.TrimSpace(hubID)
	var bestRoute *store.HubDomainRoute
	var bestHub *store.HubInstance
	preferExactTenant := false
	for _, candidate := range c.byDomain[domain] {
		route := candidate.route
		if route == nil {
			continue
		}
		routeTenantID := normalizeHubSyncTenantID(route.TenantID)
		if routeTenantID != "" && routeTenantID != tenantID {
			continue
		}
		if preferExactTenant && routeTenantID == "" {
			continue
		}
		if routeTenantID != "" && !preferExactTenant {
			preferExactTenant = true
			bestRoute = nil
			bestHub = nil
		}
		if bestRoute == nil || routePriorityLess(route, candidate.hub, bestRoute, bestHub) {
			bestRoute = route
			bestHub = candidate.hub
		}
	}
	if bestRoute == nil {
		return true
	}
	return strings.TrimSpace(bestRoute.HubID) == hubID
}

func (s *Service) userRouteAllowedByDomain(ctx context.Context, hubID, tenantID, email string) (bool, error) {
	if s == nil || s.routes == nil {
		return true, nil
	}
	domain := normalizeCorporateEmailDomain(extractEmailDomain(email))
	if domain == "" {
		return true, nil
	}
	tenantID = normalizeHubSyncTenantID(tenantID)
	hubID = strings.TrimSpace(hubID)
	routes, err := listEnabledDomainRoutesForDomain(ctx, s.routes, domain)
	if err != nil {
		return false, err
	}
	var bestRoute *store.HubDomainRoute
	var bestHub *store.HubInstance
	preferExactTenant := false
	for _, route := range routes {
		if route == nil || !route.Enabled || normalizeCorporateEmailDomain(route.Domain) != domain {
			continue
		}
		routeTenantID := normalizeHubSyncTenantID(route.TenantID)
		if routeTenantID != "" && routeTenantID != tenantID {
			continue
		}
		if preferExactTenant && routeTenantID == "" {
			continue
		}
		hub, err := s.hubs.GetByID(ctx, strings.TrimSpace(route.HubID))
		if err != nil {
			return false, err
		}
		if !hubDomainRouteActive(hub) {
			continue
		}
		if routeTenantID != "" && !preferExactTenant {
			preferExactTenant = true
			bestRoute = nil
			bestHub = nil
		}
		if bestRoute == nil || routePriorityLess(route, hub, bestRoute, bestHub) {
			bestRoute = route
			bestHub = hub
		}
	}
	if bestRoute == nil {
		return true, nil
	}
	return strings.TrimSpace(bestRoute.HubID) == hubID, nil
}

func listEnabledDomainRoutesForDomain(ctx context.Context, repo store.HubDomainRouteRepository, domain string) ([]*store.HubDomainRoute, error) {
	domain = normalizeCorporateEmailDomain(domain)
	if lister, ok := repo.(hubDomainRouteByDomainLister); ok {
		return lister.ListEnabledByDomain(ctx, domain)
	}
	items, err := repo.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*store.HubDomainRoute, 0)
	for _, item := range items {
		if item != nil && item.Enabled && normalizeCorporateEmailDomain(item.Domain) == domain {
			out = append(out, item)
		}
	}
	return out, nil
}

func hubDomainRouteActive(hub *store.HubInstance) bool {
	return hub != nil && !hub.IsDisabled && strings.EqualFold(strings.TrimSpace(hub.Status), "online")
}

func routePriorityLess(a *store.HubDomainRoute, aHub *store.HubInstance, b *store.HubDomainRoute, bHub *store.HubInstance) bool {
	if b == nil {
		return true
	}
	if a.Priority != b.Priority {
		return a.Priority < b.Priority
	}
	av := hubRouteVisibilityPriority(aHub)
	bv := hubRouteVisibilityPriority(bHub)
	if av != bv {
		return av < bv
	}
	aName := hubRouteName(aHub)
	bName := hubRouteName(bHub)
	if aName != bName {
		return aName < bName
	}
	if normalizeHubSyncTenantID(a.TenantID) != normalizeHubSyncTenantID(b.TenantID) {
		return normalizeHubSyncTenantID(a.TenantID) > normalizeHubSyncTenantID(b.TenantID)
	}
	if strings.TrimSpace(a.HubID) != strings.TrimSpace(b.HubID) {
		return strings.TrimSpace(a.HubID) < strings.TrimSpace(b.HubID)
	}
	return strings.TrimSpace(a.ID) < strings.TrimSpace(b.ID)
}

func hubRouteName(hub *store.HubInstance) string {
	if hub == nil {
		return ""
	}
	return strings.TrimSpace(hub.Name)
}

func hubRouteVisibilityPriority(hub *store.HubInstance) int {
	if hub == nil {
		return 3
	}
	switch strings.ToLower(strings.TrimSpace(hub.Visibility)) {
	case "shared":
		return 0
	case "public":
		return 1
	default:
		return 2
	}
}

func tenantUserEmailCapabilityMap(caps map[string]any) map[string][]string {
	if caps != nil {
		byTenant := tenantStringListCapabilityMap(caps["tenant_user_emails"], nil, true)
		if len(byTenant) > 0 {
			return byTenant
		}
	}
	byTenant := map[string][]string{}
	if caps != nil {
		byTenant[""] = capabilityStringList(caps["user_emails"])
	}
	return byTenant
}

func tenantAdminEmailCapabilityMap(caps map[string]any) map[string][]string {
	if caps == nil {
		return map[string][]string{}
	}
	return tenantStringListCapabilityMap(caps["tenant_admin_emails"], nil, true)
}

func containsNormalizedEmail(values []string, want string) bool {
	want = normalizeEmail(want)
	for _, value := range values {
		if normalizeEmail(value) == want {
			return true
		}
	}
	return false
}

func tenantDomainCapabilityMap(caps map[string]any) map[string][]string {
	if caps == nil {
		return map[string][]string{}
	}
	if !tenantDomainCapabilitiesAreConfigured(caps) {
		return map[string][]string{}
	}
	return tenantStringListCapabilityMap(caps["tenant_domains"], normalizeCorporateEmailDomains, true)
}

func tenantDomainCapabilitiesAreConfigured(caps map[string]any) bool {
	if caps == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(fmt.Sprint(caps["tenant_domain_source"])), "configured")
}

func corporateDomainCapabilitiesAreConfigured(caps map[string]any) bool {
	if caps == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(fmt.Sprint(caps["corporate_email_domain_source"])), "configured")
}

func tenantStringListCapabilityMap(value any, normalize func([]string) []string, includeEmptyTenant bool) map[string][]string {
	byTenant := map[string][]string{}
	rv := reflect.ValueOf(value)
	if !rv.IsValid() || rv.Kind() != reflect.Map || rv.Type().Key().Kind() != reflect.String {
		return byTenant
	}
	for _, key := range rv.MapKeys() {
		tenantID := normalizeHubSyncTenantID(key.String())
		if tenantID == "" && !includeEmptyTenant {
			continue
		}
		items := capabilityStringList(rv.MapIndex(key).Interface())
		if normalize != nil {
			items = normalize(items)
		}
		if len(items) > 0 {
			byTenant[tenantID] = items
		}
	}
	return byTenant
}

func hubCapabilities(hub *store.HubInstance) map[string]any {
	caps := map[string]any{}
	if hub == nil || strings.TrimSpace(hub.CapabilitiesJSON) == "" {
		return caps
	}
	_ = json.Unmarshal([]byte(hub.CapabilitiesJSON), &caps)
	return caps
}

// hubCapabilitiesSlim decodes only the non-inventory capability keys of the
// stored row (see parseStoredCapabilitiesSlim). ok is false for empty or
// malformed documents so the caller can fall back to the full decoder and
// keep its exact behavior.
func hubCapabilitiesSlim(hub *store.HubInstance) (map[string]any, bool) {
	if hub == nil || strings.TrimSpace(hub.CapabilitiesJSON) == "" {
		return nil, false
	}
	stored, ok := parseStoredCapabilitiesSlim(hub.CapabilitiesJSON)
	if !ok {
		return nil, false
	}
	return stored.values, true
}

// hubCapabilitiesSlimOrFull prefers the selective parser so read-only callers
// that only need non-inventory keys (branding, domain routes, tenant names,
// counts) do not expand the heavy email lists of a healthy stored row. Empty
// or malformed JSON falls back to hubCapabilities, preserving its behavior.
func hubCapabilitiesSlimOrFull(hub *store.HubInstance) map[string]any {
	if slim, ok := hubCapabilitiesSlim(hub); ok {
		return slim
	}
	return hubCapabilities(hub)
}

func dashboardTenantIDs(caps map[string]any, fallback map[string]int) []string {
	seen := map[string]struct{}{}
	for tenantID := range tenantUserEmailCapabilityMap(caps) {
		if tenantID = strings.TrimSpace(tenantID); tenantID != "" {
			seen[tenantID] = struct{}{}
		}
	}
	collectTenantIDsFromNumericMap(seen, caps["tenant_user_counts"])
	collectTenantIDsFromNumericMap(seen, caps["tenant_machine_counts"])
	if tenantDomainCapabilitiesAreConfigured(caps) {
		collectTenantIDsFromMapKeys(seen, caps["tenant_domains"])
	}
	collectTenantIDsFromMapKeys(seen, caps["tenant_names"])
	for tenantID := range fallback {
		if tenantID = strings.TrimSpace(tenantID); tenantID != "" {
			seen[tenantID] = struct{}{}
		}
	}
	items := make([]string, 0, len(seen))
	for tenantID := range seen {
		items = append(items, tenantID)
	}
	sort.Strings(items)
	return items
}

func collectTenantIDsFromNumericMap(seen map[string]struct{}, value any) {
	collectTenantIDsFromMapKeys(seen, value)
}

func collectTenantIDsFromMapKeys(seen map[string]struct{}, value any) {
	rv := reflect.ValueOf(value)
	if !rv.IsValid() || rv.Kind() != reflect.Map || rv.Type().Key().Kind() != reflect.String {
		return
	}
	for _, key := range rv.MapKeys() {
		tenantID := normalizeHubSyncTenantID(key.String())
		if tenantID != "" {
			seen[tenantID] = struct{}{}
		}
	}
}

func tenantDashboardDomains(caps map[string]any, tenantID string) []string {
	items := tenantDomainCapabilityMap(caps)[normalizeHubSyncTenantID(tenantID)]
	return normalizeCorporateEmailDomains(items)
}

func tenantDashboardName(caps map[string]any, tenantID string) string {
	tenantID = normalizeHubSyncTenantID(tenantID)
	switch raw := caps["tenant_names"].(type) {
	case map[string]any:
		name, _ := raw[tenantID].(string)
		if name == "" && tenantID == "" {
			name, _ = raw["tenant_default"].(string)
		}
		return strings.TrimSpace(name)
	case map[string]string:
		name := raw[tenantID]
		if name == "" && tenantID == "" {
			name = raw["tenant_default"]
		}
		return strings.TrimSpace(name)
	default:
		return ""
	}
}

func tenantUserCountFromCapabilities(caps map[string]any, tenantID string, fallback int) int {
	if n, ok := tenantCountFromCapability(caps["tenant_user_counts"], tenantID); ok {
		return n
	}
	if emails := tenantUserEmailCapabilityMap(caps)[normalizeHubSyncTenantID(tenantID)]; len(emails) > 0 {
		return len(emails)
	}
	return fallback
}

func tenantMachineCountFromCapabilities(caps map[string]any, tenantID string) int {
	if n, ok := tenantCountFromCapability(caps["tenant_machine_counts"], tenantID); ok {
		return n
	}
	return 0
}

func tenantCountFromCapability(value any, tenantID string) (int, bool) {
	tenantID = normalizeHubSyncTenantID(tenantID)
	rv := reflect.ValueOf(value)
	if !rv.IsValid() || rv.Kind() != reflect.Map || rv.Type().Key().Kind() != reflect.String {
		return 0, false
	}
	item := rv.MapIndex(reflect.ValueOf(tenantID))
	if !item.IsValid() && tenantID == "" {
		item = rv.MapIndex(reflect.ValueOf("tenant_default"))
	}
	if !item.IsValid() {
		return 0, false
	}
	return numericCapability(item.Interface())
}

func hubUserCountFallback(counts map[string]map[string]int, hubID, tenantID string) int {
	items := counts[strings.TrimSpace(hubID)]
	if len(items) == 0 {
		return 0
	}
	tenantID = strings.TrimSpace(tenantID)
	return items[tenantID]
}

func tenantEmailCountKey(tenantID, email string) string {
	tenantID = strings.TrimSpace(tenantID)
	email = normalizeEmail(email)
	if email == "" {
		return ""
	}
	return tenantID + "\x00" + email
}

func splitTenantEmailCountKey(key string) (string, string) {
	parts := strings.SplitN(key, "\x00", 2)
	if len(parts) != 2 {
		return "", normalizeEmail(key)
	}
	return strings.TrimSpace(parts[0]), normalizeEmail(parts[1])
}

func firstString(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return items[0]
}

func (s *Service) syncDomainRoutes(ctx context.Context, hub *store.HubInstance, domains []string, now time.Time) error {
	return s.syncDomainRoutesWithCapabilities(ctx, hub, domains, now, nil)
}

// syncDomainRoutesWithCapabilities is syncDomainRoutes with an optional
// already decoded capabilities view (see heartbeatUpdatePlan). When caps is
// nil the stored row is parsed without expanding the heavy inventory lists so
// route maintenance stays cheap on steady-state heartbeats; malformed JSON
// falls back to the full decoder to preserve the previous behavior.
func (s *Service) syncDomainRoutesWithCapabilities(ctx context.Context, hub *store.HubInstance, domains []string, now time.Time, caps map[string]any) error {
	if s.routes == nil || hub == nil {
		return nil
	}
	if caps == nil {
		caps = hubCapabilitiesSlimOrFull(hub)
	}
	tenantDomains := tenantDomainCapabilityMap(caps)
	domains = normalizeCorporateEmailDomains(domains)
	if len(domains) == 0 {
		legacy := normalizeCorporateEmailDomain(hub.CorporateEmailDomain)
		if legacy != "" {
			domains = []string{legacy}
		}
	}

	// Desired non-admin routes keyed by route ID. The same IDs as before mean
	// an unchanged heartbeat maps 1:1 onto the existing rows and produces zero
	// writes and zero HA ops.
	desired := make(map[string]*store.HubDomainRoute, len(domains)+4)
	order := make([]string, 0, len(domains)+4)
	addDesired := func(route *store.HubDomainRoute) {
		if _, exists := desired[route.ID]; !exists {
			order = append(order, route.ID)
		}
		desired[route.ID] = route
	}
	for idx, domain := range domains {
		addDesired(&store.HubDomainRoute{ID: domainRouteID(hub.ID, idx), HubID: hub.ID, Domain: domain, Enabled: true, Priority: 100 + idx})
	}
	tenantIDs := make([]string, 0, len(tenantDomains))
	for tenantID := range tenantDomains {
		tenantIDs = append(tenantIDs, tenantID)
	}
	sort.Strings(tenantIDs)
	for _, tenantID := range tenantIDs {
		values := tenantDomains[tenantID]
		tenantID = strings.TrimSpace(tenantID)
		if tenantID == "" || len(values) == 0 {
			continue
		}
		for idx, domain := range values {
			addDesired(&store.HubDomainRoute{ID: tenantDomainRouteID(hub.ID, tenantID, idx), HubID: hub.ID, TenantID: tenantID, Domain: domain, Enabled: true, Priority: 200 + idx})
		}
	}

	existing, err := listHubDomainRoutesByHub(ctx, s.routes, hub.ID)
	if err != nil {
		// Listing failed: fall back to the old conservative full replace so a
		// transient read error cannot silently skip route maintenance.
		return s.replaceDomainRoutesFallback(ctx, hub, domains, tenantDomains, now)
	}
	existingByID := make(map[string]*store.HubDomainRoute, len(existing))
	existingOrder := make([]string, 0, len(existing))
	for _, route := range existing {
		if route == nil || strings.TrimSpace(route.HubID) != strings.TrimSpace(hub.ID) {
			continue
		}
		// Administrator-owned routes are preserved untouched: no rewrite, no
		// updated_at bump and no HA op for an unchanged heartbeat.
		if strings.HasPrefix(strings.TrimSpace(route.ID), adminDomainRoutePrefix) {
			continue
		}
		existingByID[route.ID] = route
		existingOrder = append(existingOrder, route.ID)
	}

	deleteIDs := make([]string, 0)
	for _, id := range existingOrder {
		if _, ok := desired[id]; ok {
			continue
		}
		deleteIDs = append(deleteIDs, id)
	}
	upserts := make([]*store.HubDomainRoute, 0)
	for _, id := range order {
		want := desired[id]
		if want == nil {
			continue
		}
		current := existingByID[id]
		if current != nil && sameDomainRouteDefinition(current, want) {
			continue
		}
		route := *want
		if current != nil {
			// Keep created_at stable across updates.
			route.CreatedAt = current.CreatedAt
		} else {
			route.CreatedAt = now
		}
		route.UpdatedAt = now
		upserts = append(upserts, &route)
	}
	if len(deleteIDs) > 0 || len(upserts) > 0 {
		// P2-9: apply the whole diff in one write transaction when the route
		// repository supports it, so a heartbeat that changes several routes
		// no longer opens one write transaction per row under
		// tenantAdminInventoryMu. HA ops are appended only after the rows
		// committed.
		if batch, ok := s.routes.(hubDomainRouteBatchApplier); ok {
			if err := batch.ApplyHubDomainRouteChanges(ctx, deleteIDs, upserts); err != nil {
				return err
			}
		} else {
			for _, id := range deleteIDs {
				if err := s.routes.DeleteByID(ctx, id); err != nil {
					return err
				}
			}
			for _, route := range upserts {
				if err := s.routes.Upsert(ctx, route); err != nil {
					return err
				}
			}
		}
		if s.sync != nil {
			for _, id := range deleteIDs {
				s.sync.DeleteHubDomainRoute(ctx, id)
			}
			for _, route := range upserts {
				s.sync.AppendHubDomainRoute(ctx, route)
			}
		}
		s.markRoutesDirty()
	}
	return nil
}

func sameDomainRouteDefinition(current, want *store.HubDomainRoute) bool {
	if current == nil || want == nil {
		return current == want
	}
	return strings.TrimSpace(current.HubID) == strings.TrimSpace(want.HubID) &&
		normalizeHubSyncTenantID(current.TenantID) == normalizeHubSyncTenantID(want.TenantID) &&
		normalizeCorporateEmailDomain(current.Domain) == normalizeCorporateEmailDomain(want.Domain) &&
		current.Enabled == want.Enabled &&
		current.Priority == want.Priority
}

// replaceDomainRoutesFallback is the pre-diff behavior used only when the
// existing routes cannot be listed: delete everything for the hub and rebuild.
func (s *Service) replaceDomainRoutesFallback(ctx context.Context, hub *store.HubInstance, domains []string, tenantDomains map[string][]string, now time.Time) error {
	if err := s.routes.DeleteByHubID(ctx, hub.ID); err != nil {
		return err
	}
	if s.sync != nil {
		for idx := 0; idx < 16; idx++ {
			s.sync.DeleteHubDomainRoute(ctx, domainRouteID(hub.ID, idx))
		}
	}
	changed := false
	for idx, domain := range domains {
		route := &store.HubDomainRoute{ID: domainRouteID(hub.ID, idx), HubID: hub.ID, Domain: domain, Enabled: true, Priority: 100 + idx, CreatedAt: now, UpdatedAt: now}
		if err := s.routes.Upsert(ctx, route); err != nil {
			return err
		}
		if s.sync != nil {
			s.sync.AppendHubDomainRoute(ctx, route)
		}
		changed = true
	}
	for tenantID, values := range tenantDomains {
		tenantID = strings.TrimSpace(tenantID)
		if tenantID == "" || len(values) == 0 {
			continue
		}
		for idx, domain := range values {
			route := &store.HubDomainRoute{ID: tenantDomainRouteID(hub.ID, tenantID, idx), HubID: hub.ID, TenantID: tenantID, Domain: domain, Enabled: true, Priority: 200 + idx, CreatedAt: now, UpdatedAt: now}
			if err := s.routes.Upsert(ctx, route); err != nil {
				return err
			}
			if s.sync != nil {
				s.sync.AppendHubDomainRoute(ctx, route)
			}
			changed = true
		}
	}
	if changed {
		s.markRoutesDirty()
	}
	return nil
}

func (s *Service) recordHubByID(ctx context.Context, hubID string) error {
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return err
	}
	s.recordHubInstance(ctx, hub)
	return nil
}

func (s *Service) recordHubInstance(ctx context.Context, hub *store.HubInstance) {
	if s.sync == nil || hub == nil {
		return
	}
	fp := hubInstanceSyncFingerprint(hub)
	if fp != "" {
		if cached, ok := s.hubInstanceFingerprints.Load(hub.ID); ok && cached.(string) == fp {
			return
		}
	}
	if appender, ok := s.sync.(hubInstanceErrorAppender); ok {
		if err := appender.AppendHubInstanceError(ctx, hub); err != nil {
			// Leave the fingerprint unset so the next heartbeat retries
			// instead of suppressing the op until the hub changes again.
			return
		}
	} else {
		s.sync.AppendHubInstance(ctx, hub)
	}
	if fp != "" {
		s.hubInstanceFingerprints.Store(hub.ID, fp)
	}
}

// hubInstanceErrorAppender is implemented by sync recorders that report
// whether the HA append was persisted.
type hubInstanceErrorAppender interface {
	AppendHubInstanceError(ctx context.Context, item *store.HubInstance) error
}

var (
	hubFingerprintSeedA = maphash.MakeSeed()
	hubFingerprintSeedB = maphash.MakeSeed()
)

// dualHashWriter feeds two independently seeded keyed hashes at once so the
// fingerprint keeps a 128-bit collision margin while hashing strings (notably
// the potentially large CapabilitiesJSON) without allocating or JSON-escaping
// them.
type dualHashWriter struct {
	first  maphash.Hash
	second maphash.Hash
}

func (w *dualHashWriter) write(p []byte) {
	_, _ = w.first.Write(p)
	_, _ = w.second.Write(p)
}

func (w *dualHashWriter) writeString(s string) {
	_, _ = w.first.WriteString(s)
	_, _ = w.second.WriteString(s)
}

func (w *dualHashWriter) writeByte(b byte) {
	_ = w.first.WriteByte(b)
	_ = w.second.WriteByte(b)
}

func (w *dualHashWriter) writeLength(n int) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(n))
	w.write(buf[:])
}

// hubInstanceSyncFingerprint hashes the hub fields HA replicates, ignoring
// the timestamps that change on every heartbeat (HA deduplicates the same
// three fields in normalizedNoisyHAPayload). Fields are hashed directly in
// struct order with length prefixes instead of json.Marshal on every
// heartbeat; an unknown field type falls back to JSON so a new HubInstance
// field can never be silently omitted from the fingerprint.
func hubInstanceSyncFingerprint(hub *store.HubInstance) string {
	if hub == nil {
		return ""
	}
	copyHub := *hub
	copyHub.LastSeenAt = nil
	copyHub.CreatedAt = time.Time{}
	copyHub.UpdatedAt = time.Time{}
	var w dualHashWriter
	w.first.SetSeed(hubFingerprintSeedA)
	w.second.SetSeed(hubFingerprintSeedB)
	writeHubFingerprintFields(&w, &copyHub)
	var sum [16]byte
	binary.BigEndian.PutUint64(sum[0:8], w.first.Sum64())
	binary.BigEndian.PutUint64(sum[8:16], w.second.Sum64())
	return hex.EncodeToString(sum[:])
}

func writeHubFingerprintFields(w *dualHashWriter, hub *store.HubInstance) {
	value := reflect.ValueOf(hub).Elem()
	typ := value.Type()
	for i := 0; i < value.NumField(); i++ {
		field := typ.Field(i)
		if field.PkgPath != "" { // unexported fields are not replicated
			continue
		}
		w.writeString(field.Name)
		w.writeByte(0)
		writeHubFingerprintValue(w, value.Field(i))
	}
}

func writeHubFingerprintValue(w *dualHashWriter, value reflect.Value) {
	switch value.Kind() {
	case reflect.String:
		s := value.String()
		w.writeLength(len(s))
		w.writeString(s)
	case reflect.Bool:
		if value.Bool() {
			w.writeByte(1)
		} else {
			w.writeByte(0)
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], uint64(value.Int()))
		w.write(buf[:])
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], value.Uint())
		w.write(buf[:])
	case reflect.Pointer:
		if value.IsNil() {
			w.writeByte(0)
			return
		}
		w.writeByte(1)
		elem := value.Elem()
		if t, ok := elem.Interface().(time.Time); ok {
			writeHubFingerprintTime(w, t)
			return
		}
		writeHubFingerprintFallback(w, value.Interface())
	case reflect.Struct:
		if t, ok := value.Interface().(time.Time); ok {
			writeHubFingerprintTime(w, t)
			return
		}
		writeHubFingerprintFallback(w, value.Interface())
	default:
		writeHubFingerprintFallback(w, value.Interface())
	}
}

func writeHubFingerprintTime(w *dualHashWriter, t time.Time) {
	var buf [12]byte
	binary.BigEndian.PutUint64(buf[0:8], uint64(t.Unix()))
	binary.BigEndian.PutUint32(buf[8:12], uint32(t.Nanosecond()))
	w.write(buf[:])
}

func writeHubFingerprintFallback(w *dualHashWriter, value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		encoded = []byte(fmt.Sprintf("%T:%v", value, value))
	}
	w.writeLength(len(encoded))
	w.write(encoded)
}

func (s *Service) checkEmailAllowed(ctx context.Context, email string) error {
	if s.blockedEmails == nil || email == "" {
		return nil
	}
	blocked, err := s.blockedEmails.GetByEmail(ctx, email)
	if err != nil {
		return err
	}
	if blocked != nil {
		return ErrEmailBlocked
	}
	return nil
}

func (s *Service) checkIPAllowed(ctx context.Context, ip string) error {
	if s.blockedIPs == nil {
		return nil
	}
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return nil
	}
	blocked, err := s.blockedIPs.GetByIP(ctx, ip)
	if err != nil {
		return err
	}
	if blocked != nil {
		return ErrIPBlocked
	}
	return nil
}

func newID(prefix string) string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err == nil {
		return fmt.Sprintf("%s_%d_%s", prefix, time.Now().UnixNano(), hex.EncodeToString(buf))
	}
	return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
}

func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func mustJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return `{}`
	}
	return string(data)
}

func normalizeEmail(email string) string {
	return strings.TrimSpace(strings.ToLower(width.Narrow.String(email)))
}

func normalizeEmailPattern(pattern string) string {
	pattern = normalizeEmail(pattern)
	pattern = strings.ReplaceAll(pattern, "\uff0a", "*")
	if strings.HasPrefix(pattern, "@") {
		pattern = "*" + pattern
	}
	return pattern
}

func wildcardEmailMatch(pattern, email string) bool {
	pattern = normalizeEmailPattern(pattern)
	email = normalizeEmail(email)
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == email
	}
	if parts[0] != "" && !strings.HasPrefix(email, parts[0]) {
		return false
	}
	pos := len(parts[0])
	for _, part := range parts[1 : len(parts)-1] {
		if part == "" {
			continue
		}
		idx := strings.Index(email[pos:], part)
		if idx < 0 {
			return false
		}
		pos += idx + len(part)
	}
	last := parts[len(parts)-1]
	return last == "" || strings.HasSuffix(email[pos:], last)
}
func isEmailMigrationPattern(email string) bool {
	return strings.Contains(email, "*")
}

func isValidEmailMigrationPattern(pattern string) bool {
	local, domain, ok := strings.Cut(normalizeEmailPattern(pattern), "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "*") || !strings.Contains(domain, ".") {
		return false
	}
	return !strings.ContainsAny(local, " \t\r\n@") && !strings.ContainsAny(domain, " \t\r\n@")
}

func defaultIfEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func normalizeEnrollmentMode(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "approval":
		return "approval"
	case "manual":
		return "manual"
	default:
		return "open"
	}
}

func normalizeVisibility(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "shared":
		return "shared"
	case "public":
		return "public"
	default:
		return "private"
	}
}

// applyReportedVisibility folds a hub-reported visibility (heartbeat or
// re-registration) into the stored row. An admin-set visibility stays
// authoritative while VisibilityLocked is set; once the hub reports the same
// value the override has converged, so the lock clears and the hub owns the
// field again.
func applyReportedVisibility(hub *store.HubInstance, reported string) {
	if hub == nil || strings.TrimSpace(reported) == "" {
		return
	}
	reported = normalizeVisibility(reported)
	if hub.VisibilityLocked {
		if normalizeVisibility(hub.Visibility) == reported {
			hub.VisibilityLocked = false
			hub.VisibilityLockedBy = ""
		}
		return
	}
	hub.Visibility = reported
}

func normalizeCorporateEmailDomain(v string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	v = strings.TrimPrefix(v, "@")
	v = strings.TrimPrefix(v, ".")
	return strings.TrimSpace(v)
}

func extractEmailDomain(email string) string {
	_, domain, ok := strings.Cut(normalizeEmail(email), "@")
	if !ok {
		return ""
	}
	return normalizeCorporateEmailDomain(domain)
}

func normalizeCorporateEmailDomains(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		normalized := normalizeCorporateEmailDomain(value)
		if normalized == "" {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out
}

func primaryOwnerLinkID(hubID string) string {
	return "hul_owner_" + strings.TrimSpace(hubID)
}

func isOwnerLink(link *store.HubUserLink) bool {
	if link == nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(link.ID), "hul_owner_")
}

func hubCorporateDomains(hub *store.HubInstance) []string {
	if hub == nil {
		return nil
	}
	values := []string{hub.CorporateEmailDomain}
	caps := hubCapabilitiesSlimOrFull(hub)
	if corporateDomainCapabilitiesAreConfigured(caps) {
		values = append(values, capabilityStringList(caps["corporate_email_domains"])...)
		if single := strings.TrimSpace(fmt.Sprint(caps["corporate_email_domain"])); single != "" {
			values = append(values, single)
		}
	}
	return normalizeCorporateEmailDomains(values)
}

func hubMachineCount(hub *store.HubInstance) int {
	if hub == nil || strings.TrimSpace(hub.CapabilitiesJSON) == "" {
		return 0
	}
	if slim, ok := hubCapabilitiesSlim(hub); ok {
		return hubMachineCountFromCapabilities(slim)
	}
	var caps map[string]any
	if err := json.Unmarshal([]byte(hub.CapabilitiesJSON), &caps); err != nil {
		return 0
	}
	return hubMachineCountFromCapabilities(caps)
}

func hubMachineCountFromCapabilities(caps map[string]any) int {
	for _, key := range []string{"machine_count", "machines_count", "machineCount", "machinesCount", "machine_total", "machines"} {
		if n, ok := numericCapability(caps[key]); ok {
			return n
		}
	}
	return 0
}

func hubUserCount(hub *store.HubInstance, fallback int) int {
	if hub == nil || strings.TrimSpace(hub.CapabilitiesJSON) == "" {
		return fallback
	}
	if slim, ok := hubCapabilitiesSlim(hub); ok {
		return hubUserCountFromCapabilities(slim, fallback)
	}
	var caps map[string]any
	if err := json.Unmarshal([]byte(hub.CapabilitiesJSON), &caps); err != nil {
		return fallback
	}
	return hubUserCountFromCapabilities(caps, fallback)
}

func hubUserCountFromCapabilities(caps map[string]any, fallback int) int {
	for _, key := range []string{"user_count", "users_count", "userCount", "usersCount", "user_total", "users"} {
		if n, ok := numericCapability(caps[key]); ok {
			return n
		}
	}
	return fallback
}

func capabilityStringList(value any) []string {
	switch v := value.(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if item == nil {
				continue
			}
			out = append(out, fmt.Sprint(item))
		}
		return out
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		parts := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' ' })
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			if strings.TrimSpace(part) != "" {
				out = append(out, part)
			}
		}
		return out
	default:
		return nil
	}
}

func numericCapability(value any) (int, bool) {
	switch v := value.(type) {
	case float64:
		if v >= 0 {
			return int(v), true
		}
	case int:
		if v >= 0 {
			return v, true
		}
	case []any:
		return len(v), true
	case string:
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(v), "%d", &n); err == nil && n >= 0 {
			return n, true
		}
	}
	rv := reflect.ValueOf(value)
	if rv.IsValid() {
		switch rv.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			if n := rv.Int(); n >= 0 {
				return int(n), true
			}
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
			return int(rv.Uint()), true
		case reflect.Float32:
			if n := rv.Float(); n >= 0 {
				return int(n), true
			}
		}
	}
	return 0, false
}

func isAdminUserLink(link *store.HubUserLink) bool {
	if link == nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(link.ID), adminUserLinkPrefix)
}

func isHubTenantAdminLink(link *store.HubUserLink) bool {
	if link == nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(link.ID), hubTenantAdminLinkPrefix)
}

func isAdminMigrationUserLink(link *store.HubUserLink) bool {
	if link == nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(link.ID), adminMigrationUserLinkPrefix)
}

func primaryUserLinkID(hubID, email string) string {
	return primaryUserLinkIDForTenant(hubID, "", email)
}

func primaryUserLinkIDForTenant(hubID, tenantID, email string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return fmt.Sprintf("hul_user_%s_%s", strings.TrimSpace(hubID), hashToken(normalizeEmail(email))[:16])
	}
	return fmt.Sprintf("hul_user_%s_%s_%s", strings.TrimSpace(hubID), hashToken(tenantID)[:8], hashToken(normalizeEmail(email))[:16])
}

func hubTenantAdminLinkIDForTenant(hubID, tenantID, email string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return fmt.Sprintf("%s%s_%s", hubTenantAdminLinkPrefix, strings.TrimSpace(hubID), hashToken(normalizeEmail(email))[:16])
	}
	return fmt.Sprintf("%s%s_%s_%s", hubTenantAdminLinkPrefix, strings.TrimSpace(hubID), hashToken(tenantID)[:8], hashToken(normalizeEmail(email))[:16])
}

func adminUserLinkID(email string) string {
	return adminUserLinkIDForTenant("", email)
}

func adminUserLinkIDForTenant(tenantID, email string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return adminUserLinkPrefix + hashToken(normalizeEmail(email))[:20]
	}
	return adminUserLinkPrefix + hashToken(tenantID)[:8] + "_" + hashToken(normalizeEmail(email))[:16]
}

func adminMigrationUserLinkIDForTenant(tenantID, email string) string {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return adminMigrationUserLinkPrefix + hashToken(normalizeEmail(email))[:20]
	}
	return adminMigrationUserLinkPrefix + hashToken(tenantID)[:8] + "_" + hashToken(normalizeEmail(email))[:16]
}

func startOfDay(t time.Time) time.Time {
	local := t.Local()
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.Local)
}

func domainRouteID(hubID string, index int) string {
	return fmt.Sprintf("hdr_%s_%d", strings.TrimSpace(hubID), index)
}

func tenantDomainRouteID(hubID, tenantID string, index int) string {
	return fmt.Sprintf("hdr_tenant_%s_%s_%d", strings.TrimSpace(hubID), hashToken(strings.TrimSpace(tenantID))[:8], index)
}

func adminDomainRouteID(domain string) string {
	return adminDomainRoutePrefix + hashToken(normalizeCorporateEmailDomain(domain))[:20]
}

func adminTenantDomainRouteID(tenantID, domain string) string {
	return adminDomainRoutePrefix + hashToken(strings.TrimSpace(tenantID))[:8] + "_" + hashToken(normalizeCorporateEmailDomain(domain))[:20]
}

func explicitPublicSignupOrDefault(value *bool) bool {
	if value == nil {
		return false
	}
	return *value
}

func (s *Service) refreshRoutes(ctx context.Context) {
	if s.refresher == nil {
		return
	}
	if !s.routesDirty.Swap(false) {
		return
	}
	_ = s.refresher.Rebuild(ctx)
}

// refreshRoutesForce marks routes dirty and immediately rebuilds.
// Use this in mutation paths that change routing state (registrations,
// domain changes, user link updates, etc.).
func (s *Service) refreshRoutesForce(ctx context.Context) {
	s.markRoutesDirty()
	s.refreshRoutes(ctx)
}

// markRoutesDirty signals that routing data has changed and the in-memory
// route table should be rebuilt on the next refreshRoutes call.
func (s *Service) markRoutesDirty() {
	s.routesDirty.Store(true)
}

// shouldWriteHeartbeat returns true if enough time has elapsed since the last
// UpdateHeartbeat SQLite write for this hub. This throttles the high-frequency
// heartbeat writes (every 30-60s from each Hub client) down to one write per
// heartbeatWriteInterval (default 5 minutes).
func (s *Service) shouldWriteHeartbeat(hubID string) bool {
	now := time.Now()
	if v, ok := s.heartbeatWriteThrottle.Load(hubID); ok {
		if now.Sub(v.(time.Time)) < s.heartbeatWriteInterval {
			return false
		}
	}
	s.heartbeatWriteThrottle.Store(hubID, now)
	return true
}

// SetHeartbeatWriteInterval configures the minimum interval between SQLite
// heartbeat writes for the same hub. Zero or negative values are ignored.
func (s *Service) SetHeartbeatWriteInterval(d time.Duration) {
	if d > 0 {
		s.heartbeatWriteInterval = d
	}
}

// ─── Admin route maintenance ────────────────────────────────────────────────

// AdminDeleteEmailRoutes removes all user-link route entries for the given email.
// If hubID is non-empty, only routes to that specific Hub are removed.
// Returns the number of deleted entries.
func (s *Service) AdminDeleteEmailRoutes(ctx context.Context, email, hubID string) (int64, error) {
	email = normalizeEmail(email)
	if email == "" {
		return 0, fmt.Errorf("email is required")
	}
	links, err := s.links.ListByEmail(ctx, email)
	if err != nil {
		return 0, err
	}
	var deleted int64
	for _, link := range links {
		if link == nil || (hubID != "" && strings.TrimSpace(link.HubID) != strings.TrimSpace(hubID)) {
			continue
		}
		// This maintenance operation deletes normal user routes only. Role
		// inventory has a different lifecycle and must not disappear because
		// an operator repairs a user's onboarding route.
		if isOwnerLink(link) || isAdminUserLink(link) || isHubTenantAdminLink(link) {
			continue
		}
		if err := s.links.DeleteByID(ctx, link.ID); err != nil {
			return deleted, err
		}
		deleted++
		if s.sync != nil {
			s.sync.DeleteHubUserLink(ctx, link.ID)
		}
	}
	if deleted > 0 {
		log.Printf("[admin-route] deleted %d route(s) for email=%s hub_id=%s", deleted, email, hubID)
		s.refreshRoutes(ctx)
	}
	return deleted, nil
}

// AdminRestoreEmailRoute creates a user-link route entry for the given email
// pointing to the specified Hub and Tenant. This is used to restore a route
// that was accidentally deleted or never created (e.g. after DB restore).
func (s *Service) AdminRestoreEmailRoute(ctx context.Context, email, hubID, tenantID string, isDefault bool) (*store.HubUserLink, error) {
	email = normalizeEmail(email)
	if email == "" {
		return nil, fmt.Errorf("email is required")
	}
	// Verify hub exists.
	hub, err := s.hubs.GetByID(ctx, hubID)
	if err != nil {
		return nil, fmt.Errorf("hub lookup: %w", err)
	}
	if hub == nil {
		return nil, fmt.Errorf("hub %s not found", hubID)
	}

	now := time.Now().UTC()
	link := &store.HubUserLink{
		ID:        primaryUserLinkIDForTenant(hubID, tenantID, email),
		HubID:     hubID,
		TenantID:  tenantID,
		Email:     email,
		IsDefault: isDefault,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.links.Upsert(ctx, link); err != nil {
		return nil, fmt.Errorf("create route: %w", err)
	}
	log.Printf("[admin-route] restored route email=%s hub_id=%s tenant_id=%s is_default=%v link_id=%s", email, hubID, tenantID, isDefault, link.ID)
	s.refreshRoutes(ctx)
	return link, nil
}

// AdminVerifyEmailRoute checks all route entries for the given email by querying
// each target Hub to verify the user still exists there. Stale routes (user does
// not exist on the Hub) are automatically removed.
//
// This calls the Hub's /api/center/user-exists endpoint. If the Hub does not
// support this endpoint or is unreachable, the route is left as-is (conservative).
func (s *Service) AdminVerifyEmailRoute(ctx context.Context, email string) (*AdminRouteVerificationResult, error) {
	email = normalizeEmail(email)
	if email == "" {
		return nil, fmt.Errorf("email is required")
	}

	links, err := s.links.ListByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if len(links) == 0 {
		return &AdminRouteVerificationResult{
			Email:   email,
			Routes:  nil,
			Message: "No route entries found for this email.",
		}, nil
	}

	result := &AdminRouteVerificationResult{
		Email:  email,
		Routes: make([]AdminRouteVerificationEntry, 0, len(links)),
	}

	var cleaned []AdminRouteVerificationEntry
	for _, link := range links {
		hub, _ := s.hubs.GetByID(ctx, link.HubID)
		entry := AdminRouteVerificationEntry{
			LinkID:    link.ID,
			HubID:     link.HubID,
			TenantID:  link.TenantID,
			CreatedAt: link.CreatedAt,
		}
		if hub != nil {
			entry.HubName = hub.Name
			entry.HubBaseURL = hub.BaseURL
			entry.HubOnline = hub.Status == "online" || hub.Status == ""
		}

		// Skip admin-managed links — they are intentionally set by administrators
		// (e.g. pre-provisioning a route before the user registers) and should not
		// be auto-cleaned even if the user doesn't exist yet.
		if isAdminUserLink(link) || isOwnerLink(link) || isHubTenantAdminLink(link) {
			entry.Error = "administrator identity link — skipped automatic cleanup"
			result.Routes = append(result.Routes, entry)
			continue
		}

		// Try to verify user existence on the Hub.
		if hub != nil && strings.TrimSpace(hub.BaseURL) != "" {
			exists, verifyErr := s.probeHubUserExists(ctx, hub, email, link.TenantID)
			if verifyErr != nil {
				entry.Error = verifyErr.Error()
				// Could not verify — leave route as-is (conservative).
			} else {
				entry.UserExists = &exists
				if !exists {
					// User confirmed NOT on this Hub — clean up stale route.
					removed, delErr := s.deleteHubUserLinksByScope(ctx, link.HubID, link.TenantID, email)
					if delErr != nil {
						entry.Error = "cleanup failed: " + delErr.Error()
					} else {
						for _, item := range removed {
							if item != nil && s.sync != nil {
								s.sync.DeleteHubUserLink(ctx, item.ID)
							}
						}
						entry.Cleaned = len(removed) > 0
						if entry.Cleaned {
							cleaned = append(cleaned, entry)
						}
					}
				}
			}
		} else {
			entry.Error = "hub has no base_url configured — cannot verify"
		}

		result.Routes = append(result.Routes, entry)
	}

	result.CleanedRoutes = cleaned
	if len(cleaned) > 0 {
		s.refreshRoutes(ctx)
		result.Message = fmt.Sprintf("Verified %d route(s); cleaned %d stale route(s).", len(links), len(cleaned))
	} else {
		result.Message = fmt.Sprintf("Verified %d route(s); all routes are valid.", len(links))
	}
	return result, nil
}

// probeHubUserExists calls the target Hub's /api/center/user-exists endpoint
// to check if a user with the given email exists in the specified tenant.
// Returns (true, nil) if user exists, (false, nil) if confirmed not exists,
// or (false, err) if the Hub is unreachable or doesn't support this endpoint.
func (s *Service) probeHubUserExists(ctx context.Context, hub *store.HubInstance, email, tenantID string) (bool, error) {
	if s.client == nil {
		s.client = newHubsHTTPClient(10 * time.Second)
	}
	baseURL := strings.TrimRight(strings.TrimSpace(hub.BaseURL), "/")
	payload := map[string]string{"email": email}
	if tenantID != "" {
		payload["tenant_id"] = tenantID
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return false, err
	}

	url := baseURL + "/api/center/user-exists"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	// Include hub_secret_hash for authentication so Hub can verify the request
	// comes from a legitimate HubCenter.
	if hub.HubSecretHash != "" {
		req.Header.Set("X-HubCenter-Verify", hub.HubSecretHash)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("hub unreachable: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented || resp.StatusCode == http.StatusMethodNotAllowed {
		return false, fmt.Errorf("hub does not support user-exists endpoint (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusForbidden {
		return false, fmt.Errorf("hub rejected verification token (HTTP 403) — hub_secret may be out of sync")
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("hub returned HTTP %d", resp.StatusCode)
	}

	var result struct {
		Exists bool `json:"exists"`
	}
	body, err := readLimitedHubResponse(resp.Body, 4096)
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return false, fmt.Errorf("invalid response from hub: %w", err)
	}
	return result.Exists, nil
}

// AdminRouteVerificationResult is the response from AdminVerifyEmailRoute.
type AdminRouteVerificationResult struct {
	Email         string                        `json:"email"`
	Routes        []AdminRouteVerificationEntry `json:"routes"`
	CleanedRoutes []AdminRouteVerificationEntry `json:"cleaned_routes,omitempty"`
	Message       string                        `json:"message"`
}

// AdminRouteVerificationEntry describes one route and its verification result.
type AdminRouteVerificationEntry struct {
	LinkID     string    `json:"link_id"`
	HubID      string    `json:"hub_id"`
	HubName    string    `json:"hub_name,omitempty"`
	HubBaseURL string    `json:"hub_base_url,omitempty"`
	TenantID   string    `json:"tenant_id,omitempty"`
	UserExists *bool     `json:"user_exists,omitempty"`
	HubOnline  bool      `json:"hub_online"`
	Cleaned    bool      `json:"cleaned"`
	Error      string    `json:"error,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}
