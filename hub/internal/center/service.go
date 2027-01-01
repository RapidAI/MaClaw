package center

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/RapidAI/CodeClaw/corelib/lograte"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	"github.com/RapidAI/CodeClaw/hub/internal/buildinfo"
	"github.com/RapidAI/CodeClaw/hub/internal/config"
	"github.com/RapidAI/CodeClaw/hub/internal/device"
	"github.com/RapidAI/CodeClaw/hub/internal/diagnostics"
	"github.com/RapidAI/CodeClaw/hub/internal/industryexpert"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// centerLogLimiter throttles diagnostics that repeat on every heartbeat or
// retry while a condition persists (P3-6). Failure records still go to the
// diagnostic store; only the per-tick log lines are sampled.
var centerLogLimiter = lograte.NewLimiter()

const (
	systemKeyCenterBaseURL            = "center_base_url"
	systemKeyCenterRegistration       = "center_registration"
	systemKeyAdminEmail               = "admin_email"
	systemKeyInstallationID           = "hub_installation_id"
	systemKeyHubVisibility            = "hub_visibility"
	systemKeyHubEnrollmentMode        = "hub_enrollment_mode"
	systemKeyHubCorporateEmailDomain  = "hub_corporate_email_domain"
	systemKeyHubCorporateEmailDomains = "hub_corporate_email_domains"
	systemKeyHubAcceptPublicSignup    = "hub_accept_public_signup"
	systemKeyPublicBaseURL            = "server_public_base_url"
	systemKeyInvitationCodeRequired   = "invitation_code_required"
)

const centerUserUsageBackfillSyncs = 2

// deviceCredentialBackupSnapshotMaxBytes must remain aligned with Hub Center's
// request limit. Rejecting before JSON encoding prevents a corrupt local
// snapshot from allocating an even larger request body or entering the retry
// outbox loop.
const deviceCredentialBackupSnapshotMaxBytes = 16 << 20

// A JSON string may require an escape byte for every source byte, so allow a
// bounded two-times envelope when reading an authenticated recovery response.
// This still prevents a faulty or hostile Center from making Hub allocate an
// unbounded response before DeviceGateway validates the raw snapshot.
const deviceCredentialBackupResponseMaxBytes = deviceCredentialBackupSnapshotMaxBytes*2 + 64<<10

var tenantEmailDomainPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

type SystemSettingsRepository interface {
	Set(ctx context.Context, key, valueJSON string) error
	Get(ctx context.Context, key string) (string, error)
}

// VisibilityLockInfo mirrors the authority payload Hub Center returns in the
// heartbeat response: while an admin override is active at Hub Center, the
// hub can show who manages its effective visibility.
type VisibilityLockInfo struct {
	Locked     bool   `json:"locked"`
	LockedBy   string `json:"locked_by,omitempty"`
	Visibility string `json:"visibility,omitempty"`
}

type RegistrationState struct {
	Enabled                       bool                                             `json:"enabled"`
	BaseURL                       string                                           `json:"base_url"`
	BaseURLs                      []string                                         `json:"base_urls"`
	PublicBaseURL                 string                                           `json:"public_base_url"`
	Visibility                    string                                           `json:"visibility"`
	EnrollmentMode                string                                           `json:"enrollment_mode"`
	CorporateEmailDomain          string                                           `json:"corporate_email_domain"`
	CorporateEmailDomains         []string                                         `json:"corporate_email_domains,omitempty"`
	AcceptPublicSignup            bool                                             `json:"accept_public_signup"`
	AdvertisedBaseURL             string                                           `json:"advertised_base_url,omitempty"`
	Host                          string                                           `json:"host,omitempty"`
	Port                          int                                              `json:"port,omitempty"`
	RegisterOnStartup             bool                                             `json:"register_on_startup"`
	AdminEmailPresent             bool                                             `json:"admin_email_present"`
	Registered                    bool                                             `json:"registered"`
	PendingConfirmation           bool                                             `json:"pending_confirmation"`
	Disabled                      bool                                             `json:"disabled"`
	HubID                         string                                           `json:"hub_id,omitempty"`
	DisabledReason                string                                           `json:"disabled_reason,omitempty"`
	LastError                     string                                           `json:"last_error,omitempty"`
	ActiveBaseURL                 string                                           `json:"active_base_url,omitempty"`
	LastRegisteredAt              int64                                            `json:"last_registered_at,omitempty"`
	DigitalEmployeeAuthorization  *corelib.DigitalEmployeeAuthorization            `json:"digital_employee_authorization,omitempty"`
	DigitalEmployeeAuthorizations map[string]*corelib.DigitalEmployeeAuthorization `json:"digital_employee_authorizations,omitempty"`
	AllowExternalProviders        bool                                             `json:"allow_external_providers"`
	Authorizations                map[string]json.RawMessage                       `json:"authorizations,omitempty"`
	VisibilityLock                *VisibilityLockInfo                              `json:"visibility_lock,omitempty"`
}

type registrationRecord struct {
	Registered                      bool                                             `json:"registered"`
	PendingConfirmation             bool                                             `json:"pending_confirmation"`
	Disabled                        bool                                             `json:"disabled"`
	HubID                           string                                           `json:"hub_id,omitempty"`
	HubSecret                       string                                           `json:"hub_secret,omitempty"`
	DisabledReason                  string                                           `json:"disabled_reason,omitempty"`
	LastError                       string                                           `json:"last_error,omitempty"`
	LastBaseURL                     string                                           `json:"last_base_url,omitempty"`
	LastRegisteredAt                int64                                            `json:"last_registered_at,omitempty"`
	InventoryDigestSupportedBaseURL string                                           `json:"inventory_digest_supported_base_url,omitempty"`
	InventoryDigestDeliveredBaseURL string                                           `json:"inventory_digest_delivered_base_url,omitempty"`
	InventoryDigestDelivered        string                                           `json:"inventory_digest_delivered,omitempty"`
	DigitalEmployeeAuthorization    *corelib.DigitalEmployeeAuthorization            `json:"digital_employee_authorization,omitempty"`
	DigitalEmployeeAuthorizations   map[string]*corelib.DigitalEmployeeAuthorization `json:"digital_employee_authorizations,omitempty"`
	AllowExternalProviders          bool                                             `json:"allow_external_providers"`
	Authorizations                  map[string]json.RawMessage                       `json:"authorizations,omitempty"`
	VisibilityLock                  *VisibilityLockInfo                              `json:"visibility_lock,omitempty"`
}

type centerQualityProbe struct {
	Routable      bool   `json:"routable"`
	QualityScore  int    `json:"quality_score"`
	ServiceStatus string `json:"service_status"`
}

type centerErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type registerHubRequest struct {
	InstallationID        string         `json:"installation_id"`
	OwnerEmail            string         `json:"owner_email"`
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
	AcceptPublicSignup    bool           `json:"accept_public_signup"`
	Capabilities          map[string]any `json:"capabilities"`
	ClusterID             string         `json:"cluster_id,omitempty"`
	NodeID                string         `json:"node_id,omitempty"`
	ShardID               string         `json:"shard_id,omitempty"`
	NodeFQDN              string         `json:"node_fqdn,omitempty"`
	NodeRole              string         `json:"node_role,omitempty"`
	NodePriority          int            `json:"node_priority,omitempty"`
	CanonicalPublicURL    string         `json:"canonical_public_url,omitempty"`
	ClusterDomains        []string       `json:"cluster_domains,omitempty"`
}

type registerHubResponse struct {
	HubID               string              `json:"hub_id"`
	HubSecret           string              `json:"hub_secret"`
	PendingConfirmation bool                `json:"pending_confirmation"`
	Message             string              `json:"message"`
	VisibilityLock      *VisibilityLockInfo `json:"visibility_lock"`
}

type deviceCredentialBackupRequest struct {
	HubSecret         string `json:"hub_secret"`
	DeviceCredentials string `json:"device_credentials"`
}

type deviceCredentialBackupResponse struct {
	Found             bool   `json:"found"`
	DeviceCredentials string `json:"device_credentials"`
}

type syncUserLinkRequest struct {
	HubSecret                    string `json:"hub_secret"`
	TenantID                     string `json:"tenant_id,omitempty"`
	Email                        string `json:"email"`
	PreviousEmail                string `json:"previous_email,omitempty"`
	TenantAdminInventoryRevision string `json:"tenant_admin_inventory_revision,omitempty"`
	IsDefault                    bool   `json:"is_default"`
	ReplaceAll                   bool   `json:"replace_all,omitempty"`
}

type syncUserUsageRequest struct {
	HubSecret    string                 `json:"hub_secret"`
	SyncStartDay string                 `json:"sync_start_day,omitempty"`
	SyncEndDay   string                 `json:"sync_end_day,omitempty"`
	TenantIDs    []string               `json:"tenant_ids,omitempty"`
	Items        []syncUserUsagePayload `json:"items"`
}

type syncUserUsagePayload struct {
	TenantID          string `json:"tenant_id,omitempty"`
	UserEmail         string `json:"user_email"`
	Day               string `json:"day"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	CachedInputTokens int64  `json:"cached_input_tokens"`
	CacheWriteTokens  int64  `json:"cache_write_tokens"`
	DurationSeconds   int64  `json:"duration_seconds"`
}

type entryResolveRequest struct {
	Email    string `json:"email,omitempty"`
	Domain   string `json:"domain,omitempty"`
	TenantID string `json:"tenant_id,omitempty"`
}

type entryResolveHub struct {
	HubID     string `json:"hub_id"`
	RouteKind string `json:"route_kind,omitempty"`
}

type entryResolveResponse struct {
	DefaultHubID string            `json:"default_hub_id"`
	Hubs         []entryResolveHub `json:"hubs,omitempty"`
}

// routeKindForHub returns the route kind HubCenter reported for the resolved
// Hub. "public_fallback" means the identity has no explicit route and the Hub
// is only the registration fallback; it is not an ownership claim.
func (r entryResolveResponse) routeKindForHub(hubID string) string {
	hubID = strings.TrimSpace(hubID)
	if hubID == "" {
		return ""
	}
	for _, hub := range r.Hubs {
		if strings.TrimSpace(hub.HubID) == hubID {
			return strings.TrimSpace(hub.RouteKind)
		}
	}
	return ""
}

// EntryHubView is one hub center says an account can sign in to.
type EntryHubView struct {
	HubID    string `json:"hub_id"`
	BaseURL  string `json:"base_url"`
	TenantID string `json:"tenant_id"`
}

type entryHubsResponse struct {
	DefaultHubID string         `json:"default_hub_id"`
	Hubs         []EntryHubView `json:"hubs"`
}

type UserCounter interface {
	ListUsers(ctx context.Context) ([]*store.User, error)
}

type MachineCounter interface {
	ListAllMachines(ctx context.Context) ([]device.MachineRuntimeInfo, error)
}

type TenantLister interface {
	List(ctx context.Context) ([]*store.Tenant, error)
}

// TenantAdminLister contributes tenant administrator identities to the Hub
// capability inventory. HubCenter uses that inventory to reconcile routes, so
// administrators must be advertised even when they do not have a user row.
type TenantAdminLister interface {
	ListAllTenantAdmins(ctx context.Context) ([]*store.AdminUser, error)
}

type UserDurationSummarizer interface {
	SummarizeUserDurations(ctx context.Context, tenantID string, start, end, now time.Time) ([]store.UserDurationSummary, error)
}

type UserTokenSummarizer interface {
	SummarizeUserTokenUsage(ctx context.Context, tenantID string, start, end time.Time) ([]store.UserTokenSummary, error)
}

type UserUsageSummarizer interface {
	UserDurationSummarizer
	UserTokenSummarizer
}

// InvitationCodeReconciler pushes unused invitation codes to HubCenter.
// Tenant-scoped codes are included; registration cannot route a code that
// HubCenter has never stored.
type InvitationCodeReconciler interface {
	ReconcileInvitationCodes(ctx context.Context) error
}

type Service struct {
	cfg      *config.Config
	settings SystemSettingsRepository
	client   *http.Client
	users    UserCounter
	machines MachineCounter
	tenants  TenantLister
	admins   TenantAdminLister
	sessions UserUsageSummarizer

	mu                           sync.Mutex
	heartbeatStarted             bool
	heartbeatCancel              context.CancelFunc
	usageBackfills               int
	recorder                     *diagnostics.FailureEventRecorder
	credentialRecovery           func(context.Context)
	credentialMu                 sync.Mutex
	configPath                   string
	managedIndustryExperts       *industryexpert.SyncService
	authorizationPayloadListener func(map[string]json.RawMessage)
	invitationCodes              InvitationCodeReconciler

	invitationReconcileMu      sync.Mutex
	invitationReconcileRunning bool
	invitationReconcileAt      time.Time

	invitationURLMu  sync.Mutex
	invitationURLKey string
	invitationURLAt  time.Time
	invitationURLs   []string

	invitationAckMu    sync.Mutex
	invitationAcks     map[string]invitationCodeAck
	invitationURLFails map[string]time.Time

	adminRevision adminInventoryRevisionTracker
	tokenBankAuto tokenBankAutoCounters

	heartbeatOKLogMu  sync.Mutex
	heartbeatOKLogSig string
	heartbeatOKLogAt  time.Time

	clusterReporterGuard      func(context.Context) bool
	clusterDomainsProvider    func(context.Context) []string
	clusterNodeStatusProvider func() (qualityScore int, activeConns int, maxConns int, draining bool, status string)
}

type invitationCodeAck struct {
	tenantID string
	urls     map[string]struct{}
}

const invitationReconcileInterval = 2 * time.Minute

// heartbeatOKLogInterval bounds how often an unchanged heartbeat success
// diagnostic is written. Heartbeats run every 30s per Hub; authorization or
// visibility changes still log immediately through the signature comparison.
const heartbeatOKLogInterval = 10 * time.Minute

// heartbeatOKLogDue reports whether logHeartbeatOK should emit a line.
func heartbeatOKLogDue(lastSig, sig string, lastAt, now time.Time) bool {
	if lastAt.IsZero() || sig != lastSig {
		return true
	}
	return now.Sub(lastAt) >= heartbeatOKLogInterval
}

// logHeartbeatOK records a heartbeat success only when the
// authorization-bearing response signature changed or heartbeatOKLogInterval
// elapsed since the previous line (P3-6).
func (s *Service) logHeartbeatOK(baseURL, signature string, body []byte) {
	now := time.Now()
	s.heartbeatOKLogMu.Lock()
	if !heartbeatOKLogDue(s.heartbeatOKLogSig, signature, s.heartbeatOKLogAt, now) {
		s.heartbeatOKLogMu.Unlock()
		return
	}
	s.heartbeatOKLogSig = signature
	s.heartbeatOKLogAt = now
	s.heartbeatOKLogMu.Unlock()
	bodySnippet := string(body)
	if len(bodySnippet) > 800 {
		bodySnippet = bodySnippet[:800] + "..."
	}
	log.Printf("[center] heartbeat OK from %s: %s body_snippet=%s", baseURL, signature, bodySnippet)
}

// SetInvitationCodeReconciler installs the heartbeat retry for invitation-code
// routes. Codes created by a tenant are useless for registration until HubCenter
// can route them, so a failed generate-time push is retried here.
func (s *Service) SetInvitationCodeReconciler(reconciler InvitationCodeReconciler) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.invitationCodes = reconciler
	s.mu.Unlock()
}

// SetManagedIndustryExpertSync installs the optional managed catalogue puller.
// It is called after the Hub database and tenant repository are ready.
func (s *Service) SetManagedIndustryExpertSync(sync *industryexpert.SyncService) {
	s.mu.Lock()
	s.managedIndustryExperts = sync
	s.mu.Unlock()
}

// SetAuthorizationPayloadListener receives HubCenter heartbeat authorization
// maps (including llm_compute.provider_billing) as soon as they arrive.
func (s *Service) SetAuthorizationPayloadListener(fn func(map[string]json.RawMessage)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.authorizationPayloadListener = fn
	s.mu.Unlock()
}

func (s *Service) notifyAuthorizationPayloads(payloads map[string]json.RawMessage) {
	if s == nil || len(payloads) == 0 {
		return
	}
	s.mu.Lock()
	fn := s.authorizationPayloadListener
	s.mu.Unlock()
	if fn != nil {
		fn(payloads)
	}
}

func NewService(cfg *config.Config, settings SystemSettingsRepository) *Service {
	return &Service{
		cfg:      cfg,
		settings: settings,
		client: func() *http.Client {
			client := remote.NewHubHTTPClient()
			client.Timeout = 15 * time.Second
			return client
		}(),
		usageBackfills: centerUserUsageBackfillSyncs,
	}
}

func (s *Service) SetFailureEventRecorder(recorder *diagnostics.FailureEventRecorder) {
	s.recorder = recorder
}

func (s *Service) SetConfigPath(path string) {
	s.mu.Lock()
	s.configPath = strings.TrimSpace(path)
	s.mu.Unlock()
}

func (s *Service) persistRecoveryIdentity(installationID, ownerEmail, recoverySecret string) {
	installationID = strings.TrimSpace(installationID)
	ownerEmail = normalizeEmail(ownerEmail)
	recoverySecret = strings.TrimSpace(recoverySecret)
	if installationID == "" && ownerEmail == "" && recoverySecret == "" {
		return
	}
	s.mu.Lock()
	configPath := s.configPath
	s.mu.Unlock()
	if configPath != "" {
		if err := config.SaveCenterRecoveryIdentity(configPath, installationID, ownerEmail, recoverySecret); err != nil {
			log.Printf("[center] persist Hub recovery identity to config: %v", err)
			return
		}
	}
	if installationID != "" {
		s.cfg.Center.InstallationID = installationID
	}
	if ownerEmail != "" {
		s.cfg.Center.OwnerEmail = ownerEmail
	}
	if recoverySecret != "" {
		s.cfg.Center.RecoverySecret = recoverySecret
	}
}

// SetDeviceCredentialRecovery registers the bootstrap hook that restores
// hardware bindings after this Hub has re-established its Hub Center identity.
func (s *Service) SetDeviceCredentialRecovery(recover func(context.Context)) {
	s.mu.Lock()
	s.credentialRecovery = recover
	s.mu.Unlock()
}

func (s *Service) triggerDeviceCredentialRecovery() {
	s.mu.Lock()
	recover := s.credentialRecovery
	s.mu.Unlock()
	if recover != nil {
		go recover(context.Background())
	}
}

// RecoverDeviceCredentialsNow invokes the registered recovery hook
// synchronously. Startup registration uses the asynchronous variant so Hub
// availability is never delayed; Bootstrap uses this path once all recovery
// dependencies are wired, closing the race where an auto-registration could
// otherwise fire before the hook was installed.
func (s *Service) RecoverDeviceCredentialsNow(ctx context.Context) {
	s.mu.Lock()
	recover := s.credentialRecovery
	s.mu.Unlock()
	if recover != nil {
		recover(ctx)
	}
}

func (s *Service) VerifyHubSecretHash(ctx context.Context, secretHash string) bool {
	secretHash = strings.TrimSpace(secretHash)
	if s == nil || secretHash == "" {
		return false
	}
	record, err := s.loadRegistration(ctx)
	if err != nil || strings.TrimSpace(record.HubSecret) == "" {
		return false
	}
	return hashHubSecret(record.HubSecret) == secretHash
}
func (s *Service) SetStatsProviders(users UserCounter, machines MachineCounter, sessions ...UserUsageSummarizer) {
	s.users = users
	s.machines = machines
	if len(sessions) > 0 {
		s.sessions = sessions[0]
	}
}

func (s *Service) SetTenantRepository(tenants TenantLister) {
	s.tenants = tenants
}

func (s *Service) SetTenantAdminProvider(admins TenantAdminLister) {
	s.admins = admins
}

func (s *Service) recordFailure(ctx context.Context, category, eventCode, message, entityID, email string, details map[string]any) {
	if s == nil || s.recorder == nil {
		return
	}
	s.recorder.Record(ctx, diagnostics.FailureEventInput{
		TenantID:  store.DefaultTenantID,
		Category:  category,
		EventCode: eventCode,
		Message:   message,
		EntityID:  entityID,
		Email:     email,
		Details:   details,
	})
}

func (s *Service) RefreshStatus(ctx context.Context) (*RegistrationState, error) {
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return nil, err
	}
	if (record.Registered || record.PendingConfirmation || record.Disabled) && record.HubID != "" && record.HubSecret != "" {
		_ = s.sendHeartbeat(ctx)
	}
	return s.Status(ctx)
}

// HubCenterCredentials returns the registered Hub id and secret for outbound
// HubCenter calls. The secret is not part of the public Status payload.
func (s *Service) HubCenterCredentials(ctx context.Context) (string, string, error) {
	if s == nil {
		return "", "", errors.New("center service is unavailable")
	}
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return "", "", err
	}
	hubID := strings.TrimSpace(record.HubID)
	secret := strings.TrimSpace(record.HubSecret)
	if hubID == "" || secret == "" {
		return "", "", errors.New("hub is not registered with hubcenter")
	}
	return hubID, secret, nil
}

func (s *Service) Status(ctx context.Context) (*RegistrationState, error) {
	baseURLs, err := s.centerBaseURLs(ctx)
	if err != nil {
		return nil, err
	}
	publicBaseURL, err := s.publicBaseURL(ctx)
	if err != nil {
		return nil, err
	}
	advertisedBaseURL, advertisedHost, advertisedPort, err := s.advertisedEndpoint()
	if err != nil {
		return nil, err
	}

	record, err := s.loadRegistration(ctx)
	if err != nil {
		return nil, err
	}
	visibility, err := s.visibility(ctx)
	if err != nil {
		return nil, err
	}
	enrollmentMode, err := s.enrollmentMode(ctx)
	if err != nil {
		return nil, err
	}
	corporateEmailDomain, err := s.corporateEmailDomain(ctx)
	if err != nil {
		return nil, err
	}
	corporateEmailDomains, err := s.corporateEmailDomains(ctx)
	if err != nil {
		return nil, err
	}
	acceptPublicSignup, err := s.acceptPublicSignup(ctx)
	if err != nil {
		return nil, err
	}
	adminEmail, err := s.adminEmail(ctx)
	if err != nil {
		return nil, err
	}

	baseURL := ""
	if record.LastBaseURL != "" {
		baseURL = record.LastBaseURL
	} else if len(baseURLs) > 0 {
		baseURL = baseURLs[0]
	}

	return &RegistrationState{
		Enabled:                       s.cfg.Center.Enabled,
		BaseURL:                       baseURL,
		BaseURLs:                      baseURLs,
		PublicBaseURL:                 publicBaseURL,
		Visibility:                    visibility,
		EnrollmentMode:                enrollmentMode,
		CorporateEmailDomain:          corporateEmailDomain,
		CorporateEmailDomains:         corporateEmailDomains,
		AcceptPublicSignup:            acceptPublicSignup,
		AdvertisedBaseURL:             advertisedBaseURL,
		Host:                          advertisedHost,
		Port:                          advertisedPort,
		RegisterOnStartup:             s.cfg.Center.RegisterOnStartup,
		AdminEmailPresent:             adminEmail != "",
		Registered:                    record.Registered,
		PendingConfirmation:           record.PendingConfirmation,
		Disabled:                      record.Disabled,
		HubID:                         record.HubID,
		DisabledReason:                record.DisabledReason,
		LastError:                     record.LastError,
		ActiveBaseURL:                 record.LastBaseURL,
		LastRegisteredAt:              record.LastRegisteredAt,
		DigitalEmployeeAuthorization:  registrationDigitalEmployeeAuthorizationForStatus(record),
		DigitalEmployeeAuthorizations: registrationDigitalEmployeeAuthorizationsForStatus(record),
		AllowExternalProviders:        record.AllowExternalProviders,
		Authorizations:                cloneAuthorizationPayloads(record.Authorizations),
		VisibilityLock:                record.VisibilityLock,
	}, nil
}
func (s *Service) SetBaseURL(ctx context.Context, baseURL string) (*RegistrationState, error) {
	baseURL = normalizeBaseURL(baseURL)
	if baseURL == "" {
		return nil, fmt.Errorf("hub center base url is required")
	}

	if err := s.settings.Set(ctx, systemKeyCenterBaseURL, mustJSON(map[string]string{"value": baseURL})); err != nil {
		return nil, err
	}

	record, err := s.loadRegistration(ctx)
	if err != nil {
		return nil, err
	}
	record.LastError = ""
	if err := s.saveRegistration(ctx, record); err != nil {
		return nil, err
	}

	return s.Status(ctx)
}

func (s *Service) SetPublicBaseURL(ctx context.Context, publicBaseURL string) (*RegistrationState, error) {
	publicBaseURL = normalizeBaseURL(publicBaseURL)
	if publicBaseURL == "" {
		return nil, fmt.Errorf("hub public base url is required")
	}
	if err := s.settings.Set(ctx, systemKeyPublicBaseURL, mustJSON(map[string]string{"value": publicBaseURL})); err != nil {
		return nil, err
	}
	return s.Status(ctx)
}

// GetPublicBaseURL returns the effective public base URL, preferring the
// database value over the config file fallback.
func (s *Service) GetPublicBaseURL(ctx context.Context) string {
	url, err := s.publicBaseURL(ctx)
	if err != nil {
		return normalizeBaseURL(s.cfg.Server.PublicBaseURL)
	}
	return url
}

func (s *Service) SetVisibility(ctx context.Context, visibility string) (*RegistrationState, error) {
	normalized := normalizeVisibility(visibility)
	if err := s.settings.Set(ctx, systemKeyHubVisibility, mustJSON(map[string]string{"value": normalized})); err != nil {
		return nil, err
	}
	return s.Status(ctx)
}

func (s *Service) SetEnrollmentMode(ctx context.Context, mode string) (*RegistrationState, error) {
	normalized := normalizeEnrollmentMode(mode)
	if err := s.settings.Set(ctx, systemKeyHubEnrollmentMode, mustJSON(map[string]string{"value": normalized})); err != nil {
		return nil, err
	}
	return s.Status(ctx)
}

func (s *Service) SetCorporateEmailDomain(ctx context.Context, domain string) (*RegistrationState, error) {
	normalized := normalizeCorporateEmailDomain(domain)
	if err := s.settings.Set(ctx, systemKeyHubCorporateEmailDomain, mustJSON(map[string]string{"value": normalized})); err != nil {
		return nil, err
	}
	if _, err := s.SetCorporateEmailDomains(ctx, []string{normalized}); err != nil {
		return nil, err
	}
	return s.Status(ctx)
}

func (s *Service) SetCorporateEmailDomains(ctx context.Context, domains []string) (*RegistrationState, error) {
	normalized := normalizeCorporateEmailDomains(domains)
	if err := s.settings.Set(ctx, systemKeyHubCorporateEmailDomains, mustJSON(map[string][]string{"values": normalized})); err != nil {
		return nil, err
	}
	primary := ""
	if len(normalized) > 0 {
		primary = normalized[0]
	}
	if err := s.settings.Set(ctx, systemKeyHubCorporateEmailDomain, mustJSON(map[string]string{"value": primary})); err != nil {
		return nil, err
	}
	return s.Status(ctx)
}

func (s *Service) SetAcceptPublicSignup(ctx context.Context, enabled bool) (*RegistrationState, error) {
	if err := s.settings.Set(ctx, systemKeyHubAcceptPublicSignup, mustJSON(map[string]bool{"value": enabled})); err != nil {
		return nil, err
	}
	return s.Status(ctx)
}

func (s *Service) Register(ctx context.Context, ownerEmail string) (*RegistrationState, error) {
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return nil, err
	}
	if record.Disabled && record.HubID != "" && record.HubSecret != "" {
		if record.LastError == "" {
			record.LastError = "hub has been disabled by Hub Center"
			_ = s.saveRegistration(ctx, record)
		}
		return nil, fmt.Errorf("hub has been disabled by Hub Center")
	}

	baseURLs, err := s.orderedCenterBaseURLs(ctx, record.LastBaseURL)
	if err != nil {
		return nil, err
	}
	if len(baseURLs) == 0 {
		return nil, fmt.Errorf("hub center base url is required")
	}
	advertisedBaseURL, advertisedHost, advertisedPort, err := s.advertisedEndpoint()
	if err != nil {
		return nil, err
	}
	ownerEmail = normalizeEmail(ownerEmail)
	if ownerEmail == "" {
		storedAdminEmail, err := s.adminEmail(ctx)
		if err != nil {
			return nil, err
		}
		ownerEmail = normalizeEmail(storedAdminEmail)
	}
	if ownerEmail == "" {
		ownerEmail = normalizeEmail(s.cfg.Center.OwnerEmail)
	}
	if ownerEmail == "" {
		return nil, fmt.Errorf("admin email is required for hub registration")
	}
	installationID, err := s.installationID(ctx)
	if err != nil {
		return nil, err
	}
	visibility, err := s.visibility(ctx)
	if err != nil {
		return nil, err
	}
	enrollmentMode, err := s.enrollmentMode(ctx)
	if err != nil {
		return nil, err
	}
	corporateEmailDomain, err := s.corporateEmailDomain(ctx)
	if err != nil {
		return nil, err
	}
	corporateEmailDomains, err := s.corporateEmailDomains(ctx)
	if err != nil {
		return nil, err
	}
	acceptPublicSignup, err := s.acceptPublicSignup(ctx)
	if err != nil {
		return nil, err
	}

	reqBody := registerHubRequest{
		InstallationID:        installationID,
		OwnerEmail:            ownerEmail,
		RecoverySecret:        strings.TrimSpace(s.cfg.Center.RecoverySecret),
		Name:                  s.cfg.Hub.Name,
		Description:           s.cfg.Hub.Description,
		BaseURL:               advertisedBaseURL,
		Host:                  advertisedHost,
		Port:                  advertisedPort,
		Visibility:            visibility,
		EnrollmentMode:        enrollmentMode,
		CorporateEmailDomain:  corporateEmailDomain,
		CorporateEmailDomains: corporateEmailDomains,
		AcceptPublicSignup:    acceptPublicSignup,
		Capabilities:          s.registrationCapabilities(ctx),
	}
	if s.cfg != nil && s.cfg.Cluster.Enabled {
		explicitPub := s.explicitClusterPublicURL()
		cCfg := s.cfg.Cluster
		if explicitPub == "" && strings.TrimSpace(reqBody.BaseURL) != "" {
			cCfg.PublicURL = strings.TrimRight(strings.TrimSpace(reqBody.BaseURL), "/")
		}
		_ = cCfg.Normalize()
		reqBody.ClusterID = cCfg.ClusterID
		reqBody.NodeID = cCfg.NodeID
		reqBody.ShardID = cCfg.ShardID
		reqBody.NodeFQDN = cCfg.SelfFQDN
		reqBody.NodeRole = cCfg.Role
		reqBody.CanonicalPublicURL = cCfg.CanonicalPublicURL
		for _, nc := range cCfg.Nodes {
			if strings.TrimSpace(nc.NodeID) == cCfg.NodeID && nc.Priority > 0 {
				reqBody.NodePriority = nc.Priority
				break
			}
		}
		if reqBody.RecoverySecret == "" && strings.TrimSpace(record.HubSecret) != "" {
			reqBody.RecoverySecret = strings.TrimSpace(record.HubSecret)
		}
		if explicitPub != "" {
			reqBody.BaseURL = explicitPub
		}
		s.mu.Lock()
		domainsFn := s.clusterDomainsProvider
		s.mu.Unlock()
		if domainsFn != nil {
			reqBody.ClusterDomains = domainsFn(ctx)
		} else {
			reqBody.ClusterDomains = cCfg.PublicDomains
		}
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	var lastErr error
	for _, baseURL := range baseURLs {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/hubs/register", bytes.NewReader(payload))
		if err != nil {
			lastErr = err
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")

		resp, err := s.client.Do(httpReq)
		if err != nil {
			lastErr = err
			continue
		}

		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			var apiErr centerErrorPayload
			_ = json.Unmarshal(body, &apiErr)
			message := strings.TrimSpace(apiErr.Message)
			if message == "" {
				message = fmt.Sprintf("hub center register failed with status %d", resp.StatusCode)
			}
			if resp.StatusCode == http.StatusLocked {
				record.Disabled = true
				record.Registered = false
				record.PendingConfirmation = false
				record.DisabledReason = message
				record.LastError = message
				record.LastBaseURL = baseURL
				_ = s.saveRegistration(ctx, record)
				return nil, errors.New(message)
			}
			lastErr = errors.New(message)
			continue
		}

		var registerResp registerHubResponse
		if err := json.Unmarshal(body, &registerResp); err != nil {
			lastErr = err
			continue
		}
		if registerResp.HubID == "" || registerResp.HubSecret == "" {
			lastErr = fmt.Errorf("hub center register returned incomplete credentials")
			s.recordFailure(ctx, "registration", "incomplete_credentials", lastErr.Error(), "", ownerEmail, map[string]any{"base_url": baseURL})
			continue
		}

		if msg := strings.TrimSpace(registerResp.Message); msg != "" {
			log.Printf("[center] hub registration accepted: %s", msg)
		}
		record = registrationRecord{
			Registered:          !registerResp.PendingConfirmation,
			PendingConfirmation: registerResp.PendingConfirmation,
			Disabled:            false,
			HubID:               registerResp.HubID,
			HubSecret:           registerResp.HubSecret,
			DisabledReason:      "",
			LastError:           "",
			LastBaseURL:         baseURL,
			LastRegisteredAt:    time.Now().Unix(),
			VisibilityLock:      registerResp.VisibilityLock,
		}
		if err := s.saveRegistration(ctx, record); err != nil {
			return nil, err
		}
		s.persistRecoveryIdentity(installationID, ownerEmail, registerResp.HubSecret)
		s.triggerDeviceCredentialRecovery()
		s.startHeartbeatLoop()
		return s.Status(ctx)
	}

	if lastErr != nil {
		_ = s.updateRegistrationError(ctx, lastErr.Error())
		return nil, lastErr
	}
	msg := "hub center register failed"
	s.recordFailure(ctx, "registration", "register_failed", msg, record.HubID, ownerEmail, nil)
	return nil, errors.New(msg)
}
func (s *Service) StartBackgroundSync() {
	if !s.cfg.Center.Enabled {
		return
	}

	ctx := context.Background()
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return
	}
	if !record.Registered && !record.PendingConfirmation && !record.Disabled && s.cfg.Center.RegisterOnStartup {
		ownerEmail, ownerErr := s.adminEmail(ctx)
		if ownerErr == nil && ownerEmail == "" {
			ownerEmail = s.cfg.Center.OwnerEmail
		}
		switch {
		case ownerErr != nil:
			log.Printf("[center] register on startup: %v", ownerErr)
		case strings.TrimSpace(ownerEmail) == "":
			err := errors.New("admin email is required for hub registration")
			_ = s.updateRegistrationError(ctx, err.Error())
			log.Printf("[center] register on startup: %v", err)
		default:
			if _, err := s.Register(ctx, ownerEmail); err != nil {
				// Early failures (empty center URL, bad public URL) return
				// before Register stores last_error. The install probe reads
				// that field and must not restart a process that cannot succeed.
				_ = s.updateRegistrationError(ctx, err.Error())
				log.Printf("[center] register on startup: %v", err)
			} else {
				return
			}
		}
	}
	if (record.Registered || record.PendingConfirmation) && record.HubID != "" && record.HubSecret != "" {
		installationID, installationErr := s.installationID(ctx)
		if installationErr != nil {
			log.Printf("[center] persist Hub installation identity for recovery: %v", installationErr)
		}
		if ownerEmail, ownerErr := s.adminEmail(ctx); ownerErr == nil {
			s.persistRecoveryIdentity(installationID, ownerEmail, record.HubSecret)
		}
	}
	// Existing Hubs do not call Register again on startup, so publish their
	// current hardware binding snapshot here as well. This lets deployments
	// upgraded to credential recovery seed Hub Center without requiring a new
	// pairing or hardware configuration change.
	if (record.Registered || record.PendingConfirmation) && record.HubID != "" && record.HubSecret != "" {
		s.triggerDeviceCredentialRecovery()
	}
	if ((record.Registered || record.PendingConfirmation || record.Disabled) && record.HubID != "" && record.HubSecret != "") || s.cfg.Cluster.Enabled {
		s.startHeartbeatLoop()
	}
}

// BackupDeviceCredentials stores an opaque hardware-binding snapshot in Hub
// Center. The snapshot is keyed by the Hub's stable installation identity, so
// it can be restored after the Hub's local database is re-created.
func (s *Service) BackupDeviceCredentials(ctx context.Context, snapshot string) error {
	if s == nil || !s.cfg.Center.Enabled || strings.TrimSpace(snapshot) == "" {
		return nil
	}
	if s.cfg.Cluster.Enabled {
		s.mu.Lock()
		guard := s.clusterReporterGuard
		s.mu.Unlock()
		if guard != nil && !guard(ctx) {
			return nil
		}
	}
	if len(snapshot) > deviceCredentialBackupSnapshotMaxBytes {
		return fmt.Errorf("device credential snapshot exceeds %d bytes", deviceCredentialBackupSnapshotMaxBytes)
	}
	// One snapshot is sufficient: DeviceGateway serializes changes before it
	// calls this sink. Serializing here as well prevents the bootstrap seeding
	// write from racing a normal mutation and making the remote copy stale.
	s.credentialMu.Lock()
	defer s.credentialMu.Unlock()
	record, err := s.loadRegistration(ctx)
	if err != nil || strings.TrimSpace(record.HubID) == "" || strings.TrimSpace(record.HubSecret) == "" {
		return err
	}
	payload, err := json.Marshal(deviceCredentialBackupRequest{DeviceCredentials: snapshot})
	if err != nil {
		return err
	}
	baseURLs := s.credentialCenterBaseURLs(ctx, record)
	if len(baseURLs) == 0 {
		return fmt.Errorf("hub center base url is required")
	}
	for _, baseURL := range baseURLs {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, baseURL+"/api/hubs/"+url.PathEscape(record.HubID)+"/device-credentials", bytes.NewReader(payload))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+record.HubSecret)
		resp, err := s.client.Do(req)
		if err != nil {
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
			s.rememberCredentialCenter(ctx, &record, baseURL)
			return nil
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("hub center rejected device credential backup with status %d", resp.StatusCode)
		}
	}
	return fmt.Errorf("hub center device credential backup failed")
}

// RestoreDeviceCredentials obtains a previously backed-up opaque hardware
// binding snapshot. A missing record is a normal first-install state.
func (s *Service) RestoreDeviceCredentials(ctx context.Context) (string, bool, error) {
	if s == nil || !s.cfg.Center.Enabled {
		return "", false, nil
	}
	record, err := s.loadRegistration(ctx)
	if err != nil || strings.TrimSpace(record.HubID) == "" || strings.TrimSpace(record.HubSecret) == "" {
		return "", false, err
	}
	baseURLs := s.credentialCenterBaseURLs(ctx, record)
	if len(baseURLs) == 0 {
		return "", false, fmt.Errorf("hub center base url is required")
	}
	var lastErr error
	missingEverywhere := true
	for _, baseURL := range baseURLs {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/hubs/"+url.PathEscape(record.HubID)+"/device-credentials", nil)
		if err != nil {
			lastErr = err
			missingEverywhere = false
			continue
		}
		req.Header.Set("Authorization", "Bearer "+record.HubSecret)
		resp, err := s.client.Do(req)
		if err != nil {
			lastErr = err
			missingEverywhere = false
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, deviceCredentialBackupResponseMaxBytes+1))
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			missingEverywhere = false
			continue
		}
		if len(body) > deviceCredentialBackupResponseMaxBytes {
			lastErr = fmt.Errorf("hub center device credential recovery response exceeds %d bytes", deviceCredentialBackupResponseMaxBytes)
			missingEverywhere = false
			continue
		}
		if resp.StatusCode == http.StatusNotFound {
			// A lagging HA node can legitimately not have received the snapshot
			// yet. Try all configured nodes before treating it as a first install.
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return "", false, fmt.Errorf("hub center rejected device credential recovery with status %d", resp.StatusCode)
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("hub center device credential recovery received status %d", resp.StatusCode)
			missingEverywhere = false
			continue
		}
		var result deviceCredentialBackupResponse
		if err := json.Unmarshal(body, &result); err != nil {
			lastErr = fmt.Errorf("decode hub center device credential recovery response: %w", err)
			missingEverywhere = false
			continue
		}
		if !result.Found || strings.TrimSpace(result.DeviceCredentials) == "" {
			continue
		}
		if len(result.DeviceCredentials) > deviceCredentialBackupSnapshotMaxBytes {
			lastErr = fmt.Errorf("hub center device credential recovery returned snapshot exceeding %d bytes", deviceCredentialBackupSnapshotMaxBytes)
			missingEverywhere = false
			continue
		}
		s.rememberCredentialCenter(ctx, &record, baseURL)
		return result.DeviceCredentials, true, nil
	}
	if missingEverywhere {
		return "", false, nil
	}
	if lastErr != nil {
		return "", false, fmt.Errorf("hub center device credential recovery failed: %w", lastErr)
	}
	return "", false, fmt.Errorf("hub center device credential recovery failed without a usable response")
}

func (s *Service) credentialCenterBaseURLs(ctx context.Context, record registrationRecord) []string {
	baseURLs, err := s.orderedCenterBaseURLs(ctx, record.LastBaseURL)
	if err != nil {
		return nil
	}
	return baseURLs
}

// rememberCredentialCenter biases future credential recovery toward the node
// that has just successfully served the snapshot. A failed persistence only
// affects ordering, never the completed backup or restore operation.
func (s *Service) rememberCredentialCenter(ctx context.Context, record *registrationRecord, baseURL string) {
	if record == nil {
		return
	}
	baseURL = normalizeBaseURL(baseURL)
	if baseURL == "" || record.LastBaseURL == baseURL {
		return
	}
	record.LastBaseURL = baseURL
	if err := s.saveRegistration(ctx, *record); err != nil {
		log.Printf("[center] persist device credential center preference: %v", err)
	}
}

func (s *Service) baseURL(ctx context.Context) (string, error) {
	baseURLs, err := s.centerBaseURLs(ctx)
	if err != nil {
		return "", err
	}
	if len(baseURLs) == 0 {
		return "", nil
	}
	record, err := s.loadRegistration(ctx)
	if err == nil && strings.TrimSpace(record.LastBaseURL) != "" {
		return normalizeBaseURL(record.LastBaseURL), nil
	}
	return baseURLs[0], nil
}

func (s *Service) centerBaseURLs(ctx context.Context) ([]string, error) {
	raw, err := s.settings.Get(ctx, systemKeyCenterBaseURL)
	if err != nil {
		return nil, err
	}
	values := make([]string, 0, len(s.cfg.Center.BaseURLs)+1)
	if raw != "" {
		var payload struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return nil, err
		}
		if payload.Value != "" {
			values = append(values, payload.Value)
		}
	}
	values = append(values, s.cfg.Center.BaseURLs...)
	values = append(values, s.cfg.Center.BaseURL)
	return normalizeBaseURLs(values), nil
}

func (s *Service) orderedCenterBaseURLs(ctx context.Context, preferred string) ([]string, error) {
	baseURLs, err := s.centerBaseURLs(ctx)
	if err != nil || len(baseURLs) <= 1 {
		return baseURLs, err
	}
	preferred = normalizeBaseURL(preferred)
	type candidate struct {
		BaseURL   string
		Reachable bool
		Routable  bool
		Score     int
		Preferred bool
	}
	items := make([]candidate, 0, len(baseURLs))
	for _, baseURL := range baseURLs {
		probe := s.probeCenterQuality(ctx, baseURL)
		items = append(items, candidate{BaseURL: baseURL, Reachable: probe.Reachable, Routable: probe.Routable, Score: probe.QualityScore, Preferred: baseURL == preferred})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Reachable != items[j].Reachable {
			return items[i].Reachable
		}
		if items[i].Routable != items[j].Routable {
			return items[i].Routable
		}
		leftScore := items[i].Score
		rightScore := items[j].Score
		if items[i].Preferred {
			leftScore += 5
		}
		if items[j].Preferred {
			rightScore += 5
		}
		if leftScore != rightScore {
			return leftScore > rightScore
		}
		return items[i].BaseURL < items[j].BaseURL
	})
	ordered := make([]string, 0, len(items))
	for _, item := range items {
		ordered = append(ordered, item.BaseURL)
	}
	return ordered, nil
}

const invitationCenterURLCacheTTL = 45 * time.Second

var invitationCenterURLFailTTL = 20 * time.Second

var errInvitationCenterCooling = errors.New("hub center node is cooling down after a failed invitation sync")

// invitationSyncBaseURLs reuses one quality probe for every invitation batch in
// a reconcile. Heartbeat and registration still probe on each call.
func (s *Service) invitationSyncBaseURLs(ctx context.Context, preferred string) ([]string, error) {
	configured, err := s.centerBaseURLs(ctx)
	if err != nil || len(configured) <= 1 {
		return configured, err
	}
	preferred = normalizeBaseURL(preferred)
	key := strings.Join(configured, "\n") + "\n" + preferred
	now := time.Now()
	s.invitationURLMu.Lock()
	if s.invitationURLKey == key && now.Sub(s.invitationURLAt) < invitationCenterURLCacheTTL && len(s.invitationURLs) > 0 {
		urls := append([]string(nil), s.invitationURLs...)
		s.invitationURLMu.Unlock()
		return urls, nil
	}
	s.invitationURLMu.Unlock()

	urls, err := s.orderedCenterBaseURLs(ctx, preferred)
	if err != nil || len(urls) == 0 {
		return urls, err
	}
	s.invitationURLMu.Lock()
	s.invitationURLKey = key
	s.invitationURLAt = now
	s.invitationURLs = append([]string(nil), urls...)
	s.invitationURLMu.Unlock()
	return urls, nil
}

func (s *Service) probeCenterQuality(ctx context.Context, baseURL string) struct {
	Reachable, Routable bool
	QualityScore        int
} {
	result := struct {
		Reachable, Routable bool
		QualityScore        int
	}{}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/client/quality", nil)
	if err != nil {
		return result
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return result
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return result
	}
	var payload centerQualityProbe
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return result
	}
	result.Reachable = true
	result.Routable = payload.Routable
	result.QualityScore = payload.QualityScore
	return result
}
func (s *Service) publicBaseURL(ctx context.Context) (string, error) {
	raw, err := s.settings.Get(ctx, systemKeyPublicBaseURL)
	if err != nil {
		return "", err
	}
	if raw == "" {
		return normalizeBaseURL(s.cfg.Server.PublicBaseURL), nil
	}

	var payload struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", err
	}
	if payload.Value == "" {
		return normalizeBaseURL(s.cfg.Server.PublicBaseURL), nil
	}
	return normalizeBaseURL(payload.Value), nil
}

func (s *Service) adminEmail(ctx context.Context) (string, error) {
	raw, err := s.settings.Get(ctx, systemKeyAdminEmail)
	if err != nil {
		return "", err
	}
	if raw == "" {
		return "", nil
	}

	var payload struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", err
	}
	return normalizeEmail(payload.Value), nil
}

func (s *Service) installationID(ctx context.Context) (string, error) {
	if configured := strings.TrimSpace(s.cfg.Center.InstallationID); configured != "" {
		return configured, nil
	}
	raw, err := s.settings.Get(ctx, systemKeyInstallationID)
	if err != nil {
		return "", err
	}
	if raw != "" {
		var payload struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return "", err
		}
		if strings.TrimSpace(payload.Value) != "" {
			id := strings.TrimSpace(payload.Value)
			// Upgrade existing installations: copy their durable database identity
			// into config.yaml before any later data-directory rebuild can lose it.
			if strings.TrimSpace(s.cfg.Center.InstallationID) == "" {
				s.mu.Lock()
				configPath := s.configPath
				s.mu.Unlock()
				if configPath != "" {
					if err := config.SaveCenterInstallationID(configPath, id); err != nil {
						log.Printf("[center] persist existing hub installation id to config: %v", err)
					} else {
						s.cfg.Center.InstallationID = id
					}
				}
			}
			return id, nil
		}
	}

	id, err := randomInstallationID()
	if err != nil {
		return "", err
	}
	if err := s.settings.Set(ctx, systemKeyInstallationID, mustJSON(map[string]string{"value": id})); err != nil {
		return "", err
	}
	// Persist outside the recreated SQLite database as well. A config write
	// failure is non-fatal for first registration, but is logged so an operator
	// can preserve the stable installation identity manually.
	s.mu.Lock()
	configPath := s.configPath
	s.mu.Unlock()
	if configPath != "" {
		if err := config.SaveCenterInstallationID(configPath, id); err != nil {
			log.Printf("[center] persist hub installation id to config: %v", err)
		} else {
			s.cfg.Center.InstallationID = id
		}
	}
	return id, nil
}

func (s *Service) visibility(ctx context.Context) (string, error) {
	raw, err := s.settings.Get(ctx, systemKeyHubVisibility)
	if err != nil {
		return "", err
	}
	if raw == "" {
		return normalizeVisibility(s.cfg.Hub.Visibility), nil
	}

	var payload struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", err
	}
	return normalizeVisibility(payload.Value), nil
}

func (s *Service) enrollmentMode(ctx context.Context) (string, error) {
	raw, err := s.settings.Get(ctx, systemKeyHubEnrollmentMode)
	if err != nil {
		return "", err
	}
	if raw == "" {
		return normalizeEnrollmentMode(s.cfg.Identity.EnrollmentMode), nil
	}

	var payload struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", err
	}
	return normalizeEnrollmentMode(payload.Value), nil
}

func (s *Service) corporateEmailDomain(ctx context.Context) (string, error) {
	domains, err := s.corporateEmailDomains(ctx)
	if err == nil && len(domains) > 0 {
		return domains[0], nil
	}
	raw, err := s.settings.Get(ctx, systemKeyHubCorporateEmailDomain)
	if err != nil {
		return "", err
	}
	if raw == "" {
		return normalizeCorporateEmailDomain(s.cfg.Hub.CorporateEmailDomain), nil
	}

	var payload struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", err
	}
	return normalizeCorporateEmailDomain(payload.Value), nil
}

func (s *Service) corporateEmailDomains(ctx context.Context) ([]string, error) {
	raw, err := s.settings.Get(ctx, systemKeyHubCorporateEmailDomains)
	if err != nil {
		return nil, err
	}
	if raw != "" {
		var payload struct {
			Values []string `json:"values"`
		}
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return nil, err
		}
		return normalizeCorporateEmailDomains(payload.Values), nil
	}
	configured := normalizeCorporateEmailDomains(s.cfg.Hub.CorporateEmailDomains)
	legacySettingRaw, err := s.settings.Get(ctx, systemKeyHubCorporateEmailDomain)
	if err != nil {
		return nil, err
	}
	legacy := ""
	if legacySettingRaw != "" {
		var payload struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal([]byte(legacySettingRaw), &payload); err != nil {
			return nil, err
		}
		legacy = normalizeCorporateEmailDomain(payload.Value)
	} else {
		legacy = normalizeCorporateEmailDomain(s.cfg.Hub.CorporateEmailDomain)
	}
	if legacy != "" {
		configured = normalizeCorporateEmailDomains(append(configured, legacy))
	}
	return configured, nil
}

func (s *Service) acceptPublicSignup(ctx context.Context) (bool, error) {
	raw, err := s.settings.Get(ctx, systemKeyHubAcceptPublicSignup)
	if err != nil {
		return false, err
	}
	if raw != "" {
		var payload struct {
			Value bool `json:"value"`
		}
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return false, err
		}
		return payload.Value, nil
	}
	domains, err := s.corporateEmailDomains(ctx)
	if err != nil {
		return false, err
	}
	visibility, err := s.visibility(ctx)
	if err != nil {
		return false, err
	}
	return len(domains) == 0 && isPublicSignupVisibility(visibility), nil
}

func (s *Service) invitationCodeRequired(ctx context.Context) (bool, error) {
	raw, err := s.settings.Get(ctx, systemKeyInvitationCodeRequired)
	if err != nil {
		return false, err
	}
	if raw == "" {
		return false, nil
	}

	var payload struct {
		Value bool `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return false, err
	}
	return payload.Value, nil
}

func LoadDigitalEmployeeAuthorization(ctx context.Context, settings SystemSettingsRepository) *corelib.DigitalEmployeeAuthorization {
	tenantID := ""
	if scoped, ok := settings.(interface{ TenantID() string }); ok {
		tenantID = scoped.TenantID()
	}
	return LoadDigitalEmployeeAuthorizationForTenant(ctx, settings, tenantID)
}

func LoadDigitalEmployeeAuthorizationForTenant(ctx context.Context, settings SystemSettingsRepository, tenantID string) *corelib.DigitalEmployeeAuthorization {
	if settings == nil {
		return nil
	}
	raw, err := settings.Get(ctx, systemKeyCenterRegistration)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	var record registrationRecord
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		return nil
	}
	if record.Disabled {
		return disabledDigitalEmployeeAuthorizationFrom(recordDigitalEmployeeAuthorizationForTenant(record, tenantID))
	}
	if !record.Registered || record.PendingConfirmation {
		// Hub is not in a registered state - return an explicit "no authorization"
		// object so the client can distinguish this from "Hub hasn't synced yet" (nil).
		return &corelib.DigitalEmployeeAuthorization{Active: false, Reason: "not_registered"}
	}
	auth := recordDigitalEmployeeAuthorizationForTenant(record, tenantID)
	if auth == nil {
		// Hub is registered but hasn't received authorization from HubCenter yet
		// (first heartbeat hasn't completed). Return nil so the client preserves
		// any previously cached authorization rather than clearing it.
		return nil
	}
	normalized := corelib.NormalizeDigitalEmployeeAuthorization(*auth, time.Now().UTC())
	return &normalized
}

func disabledDigitalEmployeeAuthorization() *corelib.DigitalEmployeeAuthorization {
	return disabledDigitalEmployeeAuthorizationFrom(nil)
}

func disabledDigitalEmployeeAuthorizationFrom(existing *corelib.DigitalEmployeeAuthorization) *corelib.DigitalEmployeeAuthorization {
	auth := corelib.DigitalEmployeeAuthorization{Enabled: false, Reason: "disabled"}
	if existing != nil {
		auth = *existing
		auth.Enabled = false
		auth.Active = false
		auth.Reason = "disabled"
	}
	normalized := corelib.NormalizeDigitalEmployeeAuthorization(auth, time.Now().UTC())
	return &normalized
}

func registrationDigitalEmployeeAuthorizationForStatus(record registrationRecord) *corelib.DigitalEmployeeAuthorization {
	if record.Disabled {
		return disabledDigitalEmployeeAuthorizationFrom(record.DigitalEmployeeAuthorization)
	}
	return normalizeDeAuthForStatus(record.DigitalEmployeeAuthorization)
}

func registrationDigitalEmployeeAuthorizationsForStatus(record registrationRecord) map[string]*corelib.DigitalEmployeeAuthorization {
	if len(record.DigitalEmployeeAuthorizations) == 0 {
		return nil
	}
	out := make(map[string]*corelib.DigitalEmployeeAuthorization, len(record.DigitalEmployeeAuthorizations))
	for tenantID, auth := range record.DigitalEmployeeAuthorizations {
		tenantID = strings.TrimSpace(tenantID)
		if tenantID == "" {
			continue
		}
		if record.Disabled {
			out[tenantID] = disabledDigitalEmployeeAuthorizationFrom(auth)
			continue
		}
		out[tenantID] = normalizeDeAuthForStatus(auth)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func recordDigitalEmployeeAuthorizationForTenant(record registrationRecord, tenantID string) *corelib.DigitalEmployeeAuthorization {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID != "" {
		if record.DigitalEmployeeAuthorizations != nil {
			if auth := record.DigitalEmployeeAuthorizations[tenantID]; auth != nil {
				return auth
			}
		}
		if tenantID != store.DefaultTenantID {
			return nil
		}
	}
	return record.DigitalEmployeeAuthorization
}

func mergeTenantDigitalEmployeeAuthorizations(record *registrationRecord, incoming map[string]*corelib.DigitalEmployeeAuthorization) {
	if record == nil || len(incoming) == 0 {
		return
	}
	if record.DigitalEmployeeAuthorizations == nil {
		record.DigitalEmployeeAuthorizations = map[string]*corelib.DigitalEmployeeAuthorization{}
	}
	for tenantID, incomingAuth := range incoming {
		tenantID = strings.TrimSpace(tenantID)
		if tenantID == "" || incomingAuth == nil {
			continue
		}
		auth := corelib.NormalizeDigitalEmployeeAuthorization(*incomingAuth, time.Now().UTC())
		local := record.DigitalEmployeeAuthorizations[tenantID]
		if shouldAcceptAuthorizationUpdate(local, &auth) {
			record.DigitalEmployeeAuthorizations[tenantID] = &auth
		}
	}
}

func mergeAuthorizationPayloads(record *registrationRecord, incoming map[string]json.RawMessage) {
	if record == nil || len(incoming) == 0 {
		return
	}
	if record.Authorizations == nil {
		record.Authorizations = map[string]json.RawMessage{}
	}
	for key, payload := range incoming {
		key = strings.TrimSpace(key)
		if key == "" || len(payload) == 0 || string(payload) == "null" {
			continue
		}
		if !shouldAcceptAuthorizationPayloadUpdate(key, record.Authorizations[key], payload) {
			continue
		}
		record.Authorizations[key] = append(json.RawMessage(nil), payload...)
	}
}

func shouldAcceptAuthorizationPayloadUpdate(key string, local, incoming json.RawMessage) bool {
	key = strings.TrimSpace(key)
	if !strings.EqualFold(key, "llm_compute") {
		return true
	}
	if jsonPayloadEmptyOrNull(incoming) {
		return false
	}
	if _, ok := parseLLMComputeAuthorizationPayload(incoming); !ok {
		return false
	}
	if !llmComputePayloadHasActiveAuthorization(local) {
		return true
	}
	return llmComputePayloadHasExplicitAuthorizationState(incoming)
}

func jsonPayloadEmptyOrNull(payload json.RawMessage) bool {
	trimmed := bytes.TrimSpace(payload)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func llmComputePayloadHasActiveAuthorization(payload json.RawMessage) bool {
	state, ok := parseLLMComputeAuthorizationPayload(payload)
	if !ok {
		return false
	}
	for _, tenant := range state.Tenants {
		if tenant == nil {
			continue
		}
		if tenant.AllowExternalProviders {
			return true
		}
		for _, auth := range tenant.Authorizations {
			if auth.Active || auth.AllowExternalProviders {
				return true
			}
			if strings.EqualFold(strings.TrimSpace(auth.Status), "active") && auth.CreditsRemaining > 0 {
				return true
			}
		}
	}
	return false
}

func llmComputePayloadHasExplicitAuthorizationState(payload json.RawMessage) bool {
	state, ok := parseLLMComputeAuthorizationPayload(payload)
	if !ok {
		return false
	}
	for _, tenant := range state.Tenants {
		if tenant != nil {
			return true
		}
	}
	return false
}

type llmComputeAuthorizationPayload struct {
	Tenants map[string]*llmComputeTenantAuthorizationStatus `json:"tenants"`
}

type llmComputeTenantAuthorizationStatus struct {
	AllowExternalProviders bool                             `json:"allow_external_providers"`
	Authorizations         []llmComputeAuthorizationSummary `json:"authorizations"`
}

type llmComputeAuthorizationSummary struct {
	Status                 string  `json:"status"`
	Active                 bool    `json:"active"`
	AllowExternalProviders bool    `json:"allow_external_providers"`
	CreditsRemaining       float64 `json:"credits_remaining"`
}

func parseLLMComputeAuthorizationPayload(payload json.RawMessage) (llmComputeAuthorizationPayload, bool) {
	var state llmComputeAuthorizationPayload
	if len(payload) == 0 {
		return state, false
	}
	if err := json.Unmarshal(payload, &state); err != nil {
		return state, false
	}
	return state, true
}

func cloneAuthorizationPayloads(in map[string]json.RawMessage) map[string]json.RawMessage {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]json.RawMessage, len(in))
	for key, payload := range in {
		out[key] = append(json.RawMessage(nil), payload...)
	}
	return out
}

func disabledDigitalEmployeeAuthorizationsFrom(existing map[string]*corelib.DigitalEmployeeAuthorization) map[string]*corelib.DigitalEmployeeAuthorization {
	if len(existing) == 0 {
		return existing
	}
	out := make(map[string]*corelib.DigitalEmployeeAuthorization, len(existing))
	for tenantID, auth := range existing {
		tenantID = strings.TrimSpace(tenantID)
		if tenantID == "" {
			continue
		}
		out[tenantID] = disabledDigitalEmployeeAuthorizationFrom(auth)
	}
	return out
}

// normalizeDeAuthForStatus re-normalizes the stored authorization against the
// current time so that the Active/Reason fields reflect real-time expiry state,
// not the state at the time of the last heartbeat.
func normalizeDeAuthForStatus(auth *corelib.DigitalEmployeeAuthorization) *corelib.DigitalEmployeeAuthorization {
	if auth == nil {
		return nil
	}
	normalized := corelib.NormalizeDigitalEmployeeAuthorization(*auth, time.Now().UTC())
	return &normalized
}

func (s *Service) loadRegistration(ctx context.Context) (registrationRecord, error) {
	raw, err := s.settings.Get(ctx, systemKeyCenterRegistration)
	if err != nil {
		return registrationRecord{}, err
	}
	if raw == "" {
		return registrationRecord{}, nil
	}

	var record registrationRecord
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		return registrationRecord{}, err
	}
	return record, nil
}

func (s *Service) saveRegistration(ctx context.Context, record registrationRecord) error {
	return s.settings.Set(ctx, systemKeyCenterRegistration, mustJSON(record))
}

func (s *Service) updateRegistrationError(ctx context.Context, message string) error {
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return err
	}
	record.LastError = strings.TrimSpace(message)
	return s.saveRegistration(ctx, record)
}

func (s *Service) startHeartbeatLoop() {
	if !s.cfg.Center.Enabled {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.heartbeatStarted {
		return
	}

	interval := time.Duration(s.cfg.Center.HeartbeatIntervalSec) * time.Second
	if interval <= 0 {
		interval = 30 * time.Second
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.heartbeatStarted = true
	s.heartbeatCancel = cancel

	go func() {
		// One pass is a heartbeat plus the token-bank confirm. A pull failure
		// must not stop later heartbeats. Sharing this helper keeps the
		// startup pass and the ticker from drifting apart.
		runPass := func() {
			// One user scan serves both the capability inventory and the
			// token-bank pass; HB-1/HB-2 used to list users twice per tick.
			var users []*store.User
			if s.users != nil {
				if listed, err := s.users.ListUsers(ctx); err == nil {
					users = listed
				}
			}
			_ = s.sendHeartbeatWithUsers(ctx, users)
			// Confirm an automatic grant that is already local, and withdraw
			// one share when spendable credits are under 100. Waiting for the
			// first tick would leave that confirm outstanding for a full interval.
			if err := s.runTokenBankAutoOnce(ctx, users); err != nil {
				log.Printf("[center] token bank auto withdraw: %v", err)
			}
		}

		// Send an immediate heartbeat on startup so that
		// digital_employee_authorization is available as soon as possible,
		// rather than waiting for the first ticker interval (30s).
		runPass()

		// Start the ticker after the immediate pass completes, so the
		// first tick is a full interval after the initial sync attempt.
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		defer func() {
			s.mu.Lock()
			s.heartbeatStarted = false
			s.heartbeatCancel = nil
			s.mu.Unlock()
		}()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// Automatic Token Bank pulls share this loop so a hub that is
				// already registered does not grow a second scheduler.
				runPass()
			}
		}
	}()
}

func (s *Service) SyncUserRoute(ctx context.Context, email string, tenantIDOpt ...string) error {
	return s.syncUserRouteInternal(ctx, email, false, tenantIDOpt...)
}

// SyncTenantAdminRoute registers a tenant-administrator identity separately
// from ordinary user routing. previousEmail is used after an email change to
// remove the superseded administrator inventory entry for the same tenant.
func (s *Service) SyncTenantAdminRoute(ctx context.Context, email, tenantID string, previousEmailOpt ...string) error {
	email = normalizeEmail(email)
	tenantID = strings.TrimSpace(tenantID)
	if email == "" || tenantID == "" {
		return nil
	}
	previousEmail := ""
	if len(previousEmailOpt) > 0 {
		previousEmail = normalizeEmail(previousEmailOpt[0])
	}
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return err
	}
	if (!record.Registered && !record.PendingConfirmation && !record.Disabled) || record.HubID == "" || record.HubSecret == "" {
		return fmt.Errorf("hub center registration is missing or incomplete")
	}
	baseURLs, err := s.orderedCenterBaseURLs(ctx, record.LastBaseURL)
	if err != nil {
		return err
	}
	if len(baseURLs) == 0 {
		return fmt.Errorf("hub center base url is required")
	}
	payload, err := json.Marshal(syncUserLinkRequest{
		HubSecret:                    record.HubSecret,
		TenantID:                     tenantID,
		Email:                        email,
		PreviousEmail:                previousEmail,
		TenantAdminInventoryRevision: s.tenantAdminInventoryRevision(ctx),
	})
	if err != nil {
		return err
	}
	var lastErr error
	for _, baseURL := range baseURLs {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/hubs/"+url.PathEscape(record.HubID)+"/tenant-admin-links/sync", bytes.NewReader(payload))
		if err != nil {
			lastErr = err
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := s.client.Do(httpReq)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode == http.StatusOK {
			if record.LastBaseURL != baseURL {
				record.LastBaseURL = baseURL
				_ = s.saveRegistration(context.Background(), record)
			}
			return nil
		}
		var apiErr centerErrorPayload
		_ = json.Unmarshal(body, &apiErr)
		message := strings.TrimSpace(apiErr.Message)
		if message == "" {
			message = fmt.Sprintf("hub center tenant-admin route sync failed with status %d", resp.StatusCode)
		}
		lastErr = errors.New(message)
	}
	if lastErr != nil {
		s.recordFailure(ctx, "sync", "tenant_admin_route_sync_failed", lastErr.Error(), record.HubID, email, nil)
	}
	return lastErr
}

// SyncUserRouteReplaceAll is like SyncUserRoute but instructs HubCenter to remove
// ALL existing routes for this email (across all hubs/tenants) before creating
// the new one. Used after invitation-code enrollment to ensure the user is fully
// migrated to the new hub.
func (s *Service) SyncUserRouteReplaceAll(ctx context.Context, email string, tenantIDOpt ...string) error {
	return s.syncUserRouteInternal(ctx, email, true, tenantIDOpt...)
}

func (s *Service) syncUserRouteInternal(ctx context.Context, email string, replaceAll bool, tenantIDOpt ...string) error {
	email = normalizeEmail(email)
	if email == "" {
		return nil
	}
	tenantID := store.DefaultTenantID
	if len(tenantIDOpt) > 0 && strings.TrimSpace(tenantIDOpt[0]) != "" {
		tenantID = strings.TrimSpace(tenantIDOpt[0])
	}
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return err
	}
	if (!record.Registered && !record.PendingConfirmation && !record.Disabled) || record.HubID == "" || record.HubSecret == "" {
		return fmt.Errorf("hub center registration is missing or incomplete")
	}
	baseURLs, err := s.orderedCenterBaseURLs(ctx, record.LastBaseURL)
	if err != nil {
		return err
	}
	if len(baseURLs) == 0 {
		return fmt.Errorf("hub center base url is required")
	}
	payload, err := json.Marshal(syncUserLinkRequest{HubSecret: record.HubSecret, TenantID: tenantID, Email: email, IsDefault: tenantID == store.DefaultTenantID, ReplaceAll: replaceAll})
	if err != nil {
		return err
	}

	var lastErr error
	for _, baseURL := range baseURLs {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/hubs/"+url.PathEscape(record.HubID)+"/user-links/sync", bytes.NewReader(payload))
		if err != nil {
			lastErr = err
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := s.client.Do(httpReq)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode == http.StatusOK {
			if record.LastBaseURL != baseURL {
				record.LastBaseURL = baseURL
				_ = s.saveRegistration(context.Background(), record)
			}
			return nil
		}
		var apiErr centerErrorPayload
		_ = json.Unmarshal(body, &apiErr)
		message := strings.TrimSpace(apiErr.Message)
		if message == "" {
			message = fmt.Sprintf("hub center user-route sync failed with status %d", resp.StatusCode)
		}
		lastErr = errors.New(message)
	}
	if lastErr != nil {
		s.recordFailure(ctx, "sync", "user_route_sync_failed", lastErr.Error(), record.HubID, email, nil)
	}
	return lastErr
}

func (s *Service) reconcileInvitationCodes(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	reconciler := s.invitationCodes
	s.mu.Unlock()
	if reconciler == nil {
		return
	}
	s.invitationReconcileMu.Lock()
	if s.invitationReconcileRunning {
		s.invitationReconcileMu.Unlock()
		return
	}
	if !s.invitationReconcileAt.IsZero() && time.Since(s.invitationReconcileAt) < invitationReconcileInterval {
		s.invitationReconcileMu.Unlock()
		return
	}
	s.invitationReconcileRunning = true
	s.invitationReconcileAt = time.Now()
	s.invitationReconcileMu.Unlock()

	// Heartbeat must not wait on a full invitation-code push. A stuck or slow
	// HubCenter would otherwise delay every later heartbeat. The interval is
	// reserved up front; a failed run clears it so the next heartbeat retries.
	go func() {
		reconcileCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		err := reconciler.ReconcileInvitationCodes(reconcileCtx)
		if err != nil && centerLogLimiter.Allow("invitation-reconcile", 5*time.Minute) {
			log.Printf("[center] invitation code reconcile failed: %v", err)
		}
		s.invitationReconcileMu.Lock()
		s.invitationReconcileRunning = false
		if err != nil {
			s.invitationReconcileAt = time.Time{}
		}
		s.invitationReconcileMu.Unlock()
	}()
}

// SyncInvitationCodesToCenter registers newly generated invitation codes with
// HubCenter so that it can route clients providing these codes to this Hub.
// Every configured HubCenter node is updated. Registration can land on any node,
// and a tenant code that exists on only one node cannot be routed.
func (s *Service) InvitationSyncFingerprint(ctx context.Context) (string, error) {
	if s == nil || s.settings == nil || s.cfg == nil {
		return "", nil
	}
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return "", err
	}
	if (!record.Registered && !record.PendingConfirmation && !record.Disabled) || record.HubID == "" || record.HubSecret == "" {
		return "", nil
	}
	baseURLs, err := s.centerBaseURLs(ctx)
	if err != nil || len(baseURLs) == 0 {
		return "", err
	}
	return invitationCenterFingerprint(baseURLs), nil
}

func invitationCenterFingerprint(baseURLs []string) string {
	ordered := append([]string(nil), baseURLs...)
	sort.Strings(ordered)
	return strings.Join(ordered, "\n")
}

func (s *Service) ForgetInvitationCodes(codes []string) {
	if s == nil || len(codes) == 0 {
		return
	}
	s.invitationAckMu.Lock()
	defer s.invitationAckMu.Unlock()
	for _, code := range codes {
		code = strings.ToUpper(strings.TrimSpace(code))
		if code == "" {
			continue
		}
		delete(s.invitationAcks, code)
	}
}

func (s *Service) RetainInvitationCodes(codes []string) {
	if s == nil {
		return
	}
	live := make(map[string]struct{}, len(codes))
	for _, code := range codes {
		code = strings.ToUpper(strings.TrimSpace(code))
		if code != "" {
			live[code] = struct{}{}
		}
	}
	s.invitationAckMu.Lock()
	defer s.invitationAckMu.Unlock()
	for code := range s.invitationAcks {
		if _, ok := live[code]; !ok {
			delete(s.invitationAcks, code)
		}
	}
}

func (s *Service) SyncInvitationCodesToCenter(ctx context.Context, codes []string, tenantID string) (bool, string, error) {
	if s == nil || len(codes) == 0 {
		return true, "", nil
	}
	return s.postInvitationCodeSync(ctx, http.MethodPost, tenantID, "invitation_code_sync_failed", true, codes, func(secret string, batch []string) (map[string]any, error) {
		return map[string]any{
			"hub_secret": secret,
			"codes":      batch,
			"tenant_id":  tenantID,
		}, nil
	})
}

// DeleteInvitationCodesFromCenter removes consumed/deleted invitation codes
// from HubCenter's routing table.
func (s *Service) DeleteInvitationCodesFromCenter(ctx context.Context, codes []string) (bool, error) {
	if s == nil || len(codes) == 0 {
		return true, nil
	}
	accepted, _, err := s.postInvitationCodeSync(ctx, http.MethodDelete, "", "invitation_code_delete_failed", false, codes, func(secret string, batch []string) (map[string]any, error) {
		return map[string]any{
			"hub_secret": secret,
			"codes":      batch,
		}, nil
	})
	return accepted, err
}

// MarkInvitationCodeUsedOnCenter notifies HubCenter that an invitation code has
// been consumed by the given email. The route record is preserved (not deleted)
// so that admin panels can see the binding, and so that the same email can
// re-enroll via the code's route on a different device.
func (s *Service) MarkInvitationCodeUsedOnCenter(ctx context.Context, code string, email string) (bool, error) {
	if s == nil || strings.TrimSpace(code) == "" {
		return true, nil
	}
	email = strings.TrimSpace(strings.ToLower(email))
	accepted, _, err := s.postInvitationCodeSync(ctx, http.MethodDelete, "", "invitation_code_mark_used_failed", false, []string{code}, func(secret string, batch []string) (map[string]any, error) {
		return map[string]any{
			"hub_secret":    secret,
			"codes":         batch,
			"used_by_email": email,
		}, nil
	})
	return accepted, err
}

func (s *Service) postInvitationCodeSync(ctx context.Context, method, tenantID, failureEvent string, trackAck bool, codes []string, payloadFn func(secret string, batch []string) (map[string]any, error)) (bool, string, error) {
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return false, "", err
	}
	if (!record.Registered && !record.PendingConfirmation && !record.Disabled) || record.HubID == "" || record.HubSecret == "" {
		return false, "", nil
	}
	baseURLs, err := s.invitationSyncBaseURLs(ctx, record.LastBaseURL)
	if err != nil {
		return false, "", err
	}
	if len(baseURLs) == 0 {
		return false, "", nil
	}
	fingerprint := invitationCenterFingerprint(baseURLs)
	var lastErr error
	synced := 0
	// The first node that accepts a new write publishes it to the other
	// HubCenter nodes. Later nodes only store a local copy, so a full
	// reconcile cannot create a newer empty route that reopens a used code.
	publish := true
	for _, baseURL := range baseURLs {
		batch := codes
		if trackAck {
			batch = s.invitationCodesMissingURL(baseURL, tenantID, codes)
		}
		if len(batch) == 0 {
			synced++
			continue
		}
		if s.invitationURLCooling(baseURL) {
			lastErr = errInvitationCenterCooling
			continue
		}
		bodyFields, err := payloadFn(record.HubSecret, batch)
		if err != nil {
			return false, fingerprint, err
		}
		bodyFields["replicate"] = publish
		payload, err := json.Marshal(bodyFields)
		if err != nil {
			return false, fingerprint, err
		}
		httpReq, err := http.NewRequestWithContext(ctx, method, baseURL+"/api/hubs/"+url.PathEscape(record.HubID)+"/invitation-codes/sync", bytes.NewReader(payload))
		if err != nil {
			lastErr = err
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := s.client.Do(httpReq)
		if err != nil {
			if ctx.Err() == nil {
				s.markInvitationURLFailed(baseURL)
			}
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode == http.StatusOK {
			if trackAck {
				s.rememberInvitationURL(baseURL, tenantID, batch)
			}
			s.clearInvitationURLFailure(baseURL)
			synced++
			publish = false
			continue
		}
		var apiErr centerErrorPayload
		_ = json.Unmarshal(body, &apiErr)
		message := strings.TrimSpace(apiErr.Message)
		if message == "" {
			message = fmt.Sprintf("hub center invitation-code sync failed with status %d", resp.StatusCode)
		}
		lastErr = errors.New(message)
		if centerLogLimiter.Allow("invitation-sync:"+method+":"+baseURL, 5*time.Minute) {
			log.Printf("[center] invitation-code sync %s %s failed: %s", method, baseURL, message)
		}
	}
	if synced == len(baseURLs) {
		return true, fingerprint, nil
	}
	if lastErr != nil {
		s.recordFailure(ctx, "sync", failureEvent, lastErr.Error(), record.HubID, "", map[string]any{"tenant_id": tenantID})
	}
	if synced > 0 {
		// A node that missed this write must be retried. Remembering the batch
		// now would leave registration unable to route through that node, and
		// an unchanged peer does not publish the route again.
		return false, fingerprint, nil
	}
	return false, fingerprint, lastErr
}

func (s *Service) invitationCodesMissingURL(baseURL, tenantID string, codes []string) []string {
	tenantID = strings.TrimSpace(tenantID)
	s.invitationAckMu.Lock()
	defer s.invitationAckMu.Unlock()
	missing := make([]string, 0, len(codes))
	for _, code := range codes {
		code = strings.ToUpper(strings.TrimSpace(code))
		if code == "" {
			continue
		}
		ack := s.invitationAcks[code]
		if ack.tenantID != tenantID {
			missing = append(missing, code)
			continue
		}
		if _, ok := ack.urls[baseURL]; !ok {
			missing = append(missing, code)
		}
	}
	return missing
}

func (s *Service) rememberInvitationURL(baseURL, tenantID string, codes []string) {
	tenantID = strings.TrimSpace(tenantID)
	s.invitationAckMu.Lock()
	defer s.invitationAckMu.Unlock()
	if s.invitationAcks == nil {
		s.invitationAcks = map[string]invitationCodeAck{}
	}
	for _, code := range codes {
		code = strings.ToUpper(strings.TrimSpace(code))
		if code == "" {
			continue
		}
		ack := s.invitationAcks[code]
		if ack.tenantID != tenantID || ack.urls == nil {
			ack = invitationCodeAck{tenantID: tenantID, urls: map[string]struct{}{}}
		}
		ack.urls[baseURL] = struct{}{}
		s.invitationAcks[code] = ack
	}
}

func (s *Service) invitationURLCooling(baseURL string) bool {
	s.invitationAckMu.Lock()
	defer s.invitationAckMu.Unlock()
	until, ok := s.invitationURLFails[baseURL]
	if !ok {
		return false
	}
	if !time.Now().Before(until) {
		delete(s.invitationURLFails, baseURL)
		return false
	}
	return true
}

func (s *Service) markInvitationURLFailed(baseURL string) {
	s.invitationAckMu.Lock()
	defer s.invitationAckMu.Unlock()
	if s.invitationURLFails == nil {
		s.invitationURLFails = map[string]time.Time{}
	}
	s.invitationURLFails[baseURL] = time.Now().Add(invitationCenterURLFailTTL)
}

func (s *Service) clearInvitationURLFailure(baseURL string) {
	s.invitationAckMu.Lock()
	defer s.invitationAckMu.Unlock()
	delete(s.invitationURLFails, baseURL)
}

func (s *Service) AllowsUserRoute(ctx context.Context, email string, tenantIDOpt ...string) (bool, string, error) {
	if s == nil {
		return true, "", nil
	}
	email = normalizeEmail(email)
	if email == "" {
		return true, "", nil
	}
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return false, "", err
	}
	if (!record.Registered && !record.PendingConfirmation && !record.Disabled) || record.HubID == "" || record.HubSecret == "" {
		return true, "", nil
	}
	baseURLs, err := s.orderedCenterBaseURLs(ctx, record.LastBaseURL)
	if err != nil {
		return false, "", err
	}
	if len(baseURLs) == 0 {
		return false, "", fmt.Errorf("hub center base url is required")
	}
	tenantID := store.DefaultTenantID
	if len(tenantIDOpt) > 0 && strings.TrimSpace(tenantIDOpt[0]) != "" {
		tenantID = store.NormalizeTenantID(tenantIDOpt[0])
	}
	resolvePath := "/api/entry/resolve-domain"
	resolvePayload := entryResolveRequest{Email: email, Domain: extractEmailDomain(email), TenantID: tenantID}
	if isPhoneRouteIdentity(email) {
		resolvePath = "/api/entry/resolve"
		resolvePayload.Domain = ""
	}
	payload, err := json.Marshal(resolvePayload)
	if err != nil {
		return false, "", err
	}

	var lastErr error
	for _, baseURL := range baseURLs {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+resolvePath, bytes.NewReader(payload))
		if err != nil {
			lastErr = err
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := s.client.Do(httpReq)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("hub center entry resolve failed with status %d", resp.StatusCode)
			continue
		}
		var resolved entryResolveResponse
		if err := json.Unmarshal(body, &resolved); err != nil {
			lastErr = err
			continue
		}
		if record.LastBaseURL != baseURL {
			record.LastBaseURL = baseURL
			_ = s.saveRegistration(context.Background(), record)
		}
		targetHubID := strings.TrimSpace(resolved.DefaultHubID)
		if targetHubID == "" || targetHubID == strings.TrimSpace(record.HubID) {
			return true, targetHubID, nil
		}
		// A public fallback is hub discovery, not ownership: a phone identity
		// with no explicit route is only being pointed at the official signup
		// Hub. The Hub the client actually contacted may enroll it — its own
		// self-enroll policy still applies — and the verified phone rewrites
		// the route to that Hub. An explicit route to another Hub stays
		// rejected; an invitation code bypasses this check in the SMS handler.
		if isPhoneRouteIdentity(email) && strings.EqualFold(resolved.routeKindForHub(targetHubID), "public_fallback") {
			return true, targetHubID, nil
		}
		return false, targetHubID, nil
	}
	return false, "", lastErr
}

// ResolveEntryHubs asks center which hubs this email or phone belongs to.
// An unregistered hub returns an empty list. The caller treats that as "this
// person is not known to live somewhere else."
func (s *Service) ResolveEntryHubs(ctx context.Context, contact string) (string, []EntryHubView, error) {
	if s == nil {
		return "", nil, nil
	}
	contact = strings.TrimSpace(contact)
	if contact == "" {
		return "", nil, nil
	}
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return "", nil, err
	}
	if (!record.Registered && !record.PendingConfirmation && !record.Disabled) || record.HubID == "" || record.HubSecret == "" {
		return "", nil, nil
	}
	baseURLs, err := s.orderedCenterBaseURLs(ctx, record.LastBaseURL)
	if err != nil {
		return "", nil, err
	}
	if len(baseURLs) == 0 {
		return "", nil, fmt.Errorf("hub center base url is required")
	}
	body := map[string]string{}
	if isPhoneRouteIdentity(contact) || !strings.Contains(contact, "@") {
		phone := strings.TrimPrefix(strings.ToLower(contact), "phone:")
		body["phone_number"] = strings.TrimSpace(phone)
	} else {
		body["email"] = normalizeEmail(contact)
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", nil, err
	}
	client := s.client
	if client == nil {
		client = http.DefaultClient
	}
	var lastErr error
	for _, baseURL := range baseURLs {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/entry/resolve", bytes.NewReader(payload))
		if err != nil {
			lastErr = err
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(httpReq)
		if err != nil {
			lastErr = err
			continue
		}
		raw, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("hub center entry resolve failed with status %d", resp.StatusCode)
			continue
		}
		var resolved entryHubsResponse
		if err := json.Unmarshal(raw, &resolved); err != nil {
			lastErr = err
			continue
		}
		if record.LastBaseURL != baseURL {
			record.LastBaseURL = baseURL
			_ = s.saveRegistration(context.Background(), record)
		}
		return strings.TrimSpace(resolved.DefaultHubID), resolved.Hubs, nil
	}
	return "", nil, lastErr
}

// ResolveUserRouteTenant answers WHERE this contact lives: the hub the route
// names and the tenant that hub's entry attributes to it. The route plane is
// an ownership record, so it outranks the local scans when they disagree.
// Implements auth.UserRouteTenantResolver; the type assertion in
// IdentityService.SetUserRouteSyncer picks it up from the bootstrap wiring.
// Returns ("", "", nil) when the center has no route answer, and the foreign
// hub id (with an empty tenant) when the contact lives on another hub.
func (s *Service) ResolveUserRouteTenant(ctx context.Context, contact string) (string, string, error) {
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return "", "", err
	}
	ownHubID := strings.TrimSpace(record.HubID)
	hubID, hubs, err := s.ResolveEntryHubs(ctx, contact)
	if err != nil {
		return "", "", err
	}
	hubID = strings.TrimSpace(hubID)
	for _, hub := range hubs {
		if strings.TrimSpace(hub.HubID) == ownHubID {
			if tenantID := strings.TrimSpace(hub.TenantID); tenantID != "" {
				return ownHubID, tenantID, nil
			}
			break
		}
	}
	return hubID, "", nil
}

// OriginTrusted reports whether center knows origin as a live hub. An
// unregistered hub trusts the invite proof alone. A registered hub fails
// closed when center cannot be asked.
func (s *Service) OriginTrusted(ctx context.Context, origin string) (bool, error) {
	if s == nil {
		return true, nil
	}
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return false, nil
	}
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return false, err
	}
	if (!record.Registered && !record.PendingConfirmation && !record.Disabled) || record.HubID == "" || record.HubSecret == "" {
		return true, nil
	}
	baseURLs, err := s.orderedCenterBaseURLs(ctx, record.LastBaseURL)
	if err != nil {
		return false, err
	}
	if len(baseURLs) == 0 {
		return false, fmt.Errorf("hub center base url is required")
	}
	payload, err := json.Marshal(map[string]string{
		"hub_id":     record.HubID,
		"hub_secret": record.HubSecret,
		"origin":     origin,
	})
	if err != nil {
		return false, err
	}
	client := s.client
	if client == nil {
		client = http.DefaultClient
	}
	var lastErr error
	for _, baseURL := range baseURLs {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/hubs/origin-trusted", bytes.NewReader(payload))
		if err != nil {
			lastErr = err
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(httpReq)
		if err != nil {
			lastErr = err
			continue
		}
		raw, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("hub center origin trust failed with status %d", resp.StatusCode)
			continue
		}
		var answer struct {
			Trusted bool `json:"trusted"`
		}
		if err := json.Unmarshal(raw, &answer); err != nil {
			lastErr = err
			continue
		}
		return answer.Trusted, nil
	}
	return false, lastErr
}

func (s *Service) DeleteUserRoute(ctx context.Context, email string, tenantIDOpt ...string) error {
	if s == nil {
		return nil
	}
	email = strings.ToLower(strings.TrimSpace(email))
	tenantID := store.DefaultTenantID
	if len(tenantIDOpt) > 0 && strings.TrimSpace(tenantIDOpt[0]) != "" {
		tenantID = store.NormalizeTenantID(tenantIDOpt[0])
	}
	if email == "" {
		return nil
	}
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return err
	}
	if (!record.Registered && !record.PendingConfirmation && !record.Disabled) || record.HubID == "" || record.HubSecret == "" {
		return nil
	}
	baseURLs, err := s.orderedCenterBaseURLs(ctx, record.LastBaseURL)
	if err != nil {
		return err
	}
	if len(baseURLs) == 0 {
		return fmt.Errorf("hub center base url is required")
	}
	payload, err := json.Marshal(syncUserLinkRequest{HubSecret: record.HubSecret, TenantID: tenantID, Email: email, IsDefault: tenantID == store.DefaultTenantID})
	if err != nil {
		return err
	}

	var lastErr error
	for _, baseURL := range baseURLs {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, baseURL+"/api/hubs/"+url.PathEscape(record.HubID)+"/user-links/sync", bytes.NewReader(payload))
		if err != nil {
			lastErr = err
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := s.client.Do(httpReq)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode == http.StatusOK {
			if record.LastBaseURL != baseURL {
				record.LastBaseURL = baseURL
				_ = s.saveRegistration(context.Background(), record)
			}
			return nil
		}
		var apiErr centerErrorPayload
		_ = json.Unmarshal(body, &apiErr)
		message := strings.TrimSpace(apiErr.Message)
		if message == "" {
			message = fmt.Sprintf("hub center user-route delete failed with status %d", resp.StatusCode)
		}
		lastErr = errors.New(message)
	}
	if lastErr != nil {
		s.recordFailure(ctx, "sync", "user_route_delete_failed", lastErr.Error(), record.HubID, email, nil)
	}
	return lastErr
}

func (s *Service) registrationCapabilities(ctx context.Context) map[string]any {
	return s.registrationCapabilitiesWithUsers(ctx, nil)
}

func (s *Service) registrationCapabilitiesWithUsers(ctx context.Context, preloadedUsers []*store.User) map[string]any {
	caps := map[string]any{
		"supports_remote_control":      true,
		"supports_tools":               brandTools(),
		"supports_user_data_migration": true,
		"brand":                        brand.Current().DisplayName,
	}
	if s != nil && s.users != nil {
		users := preloadedUsers
		if users == nil {
			if loaded, err := s.users.ListUsers(ctx); err == nil {
				users = loaded
			}
		}
		if users != nil {
			seen := map[string]struct{}{}
			tenantSeen := map[string]map[string]struct{}{}
			for _, user := range users {
				if user == nil || strings.TrimSpace(user.Email) == "" {
					continue
				}
				email := strings.ToLower(strings.TrimSpace(user.Email))
				if email == "" {
					continue
				}
				seen[email] = struct{}{}
				tenantID := strings.TrimSpace(user.TenantID)
				if tenantID == "" {
					tenantID = store.DefaultTenantID
				}
				if tenantSeen[tenantID] == nil {
					tenantSeen[tenantID] = map[string]struct{}{}
				}
				tenantSeen[tenantID][email] = struct{}{}
			}
			emails := make([]string, 0, len(seen))
			for email := range seen {
				emails = append(emails, email)
			}
			sort.Strings(emails)
			tenantEmails := map[string][]string{}
			tenantCounts := map[string]int{}
			for tenantID, values := range tenantSeen {
				items := make([]string, 0, len(values))
				for email := range values {
					items = append(items, email)
				}
				sort.Strings(items)
				tenantEmails[tenantID] = items
				tenantCounts[tenantID] = len(items)
			}
			caps["user_count"] = len(seen)
			caps["user_emails"] = emails
			caps["tenant_user_counts"] = tenantCounts
			caps["tenant_user_emails"] = tenantEmails
		}
	}
	if s != nil && s.admins != nil {
		if admins, err := s.admins.ListAllTenantAdmins(ctx); err == nil {
			// Tenant administrators are identities with a different routing
			// purpose from ordinary product users.  Do not put them in the
			// user inventory: HubCenter uses that inventory for normal
			// onboarding/login routing, where an administrator-only address
			// must never preempt a public fallback tenant.
			tenantAdminEmails := map[string][]string{}
			tenantAdminCounts := map[string]int{}
			for _, admin := range admins {
				if admin == nil || !strings.EqualFold(strings.TrimSpace(admin.Scope), "tenant") {
					continue
				}
				if !strings.EqualFold(strings.TrimSpace(admin.Status), "active") {
					continue
				}
				tenantID := strings.TrimSpace(admin.TenantID)
				email := normalizeEmail(admin.Email)
				if tenantID == "" || email == "" {
					continue
				}
				tenantAdminEmails[tenantID] = appendUniqueSortedEmail(tenantAdminEmails[tenantID], email)
				tenantAdminCounts[tenantID] = len(tenantAdminEmails[tenantID])
			}
			caps["tenant_admin_emails"] = tenantAdminEmails
			caps["tenant_admin_counts"] = tenantAdminCounts
			caps["tenant_admin_inventory_revision"] = s.adminRevision.revisionFor(tenantAdminEmails)
		}
	}
	if s != nil && s.tenants != nil {
		if tenants, err := s.tenants.List(ctx); err == nil {
			tenantDomains := tenantDomainsCapability(caps)
			tenantNames := map[string]string{}
			tenantLogos := map[string]string{}
			for _, tenant := range tenants {
				if tenant == nil || tenant.DeletedAt != nil || !strings.EqualFold(strings.TrimSpace(tenant.Status), "active") {
					continue
				}
				tenantID := strings.TrimSpace(tenant.ID)
				if tenantID == "" {
					tenantID = store.DefaultTenantID
				}
				if name := strings.TrimSpace(tenant.Name); name != "" {
					tenantNames[tenantID] = name
				}
				if logo := tenant.LogoURL(); logo != "" {
					tenantLogos[tenantID] = logo
				}
				for _, domain := range configuredTenantDomains(tenant) {
					if domain == "" {
						continue
					}
					tenantDomains[tenantID] = appendUniqueSorted(tenantDomains[tenantID], domain)
				}
			}
			if len(tenantDomains) > 0 {
				caps["tenant_domains"] = tenantDomains
				caps["tenant_domain_source"] = "configured"
			}
			if len(tenantNames) > 0 {
				caps["tenant_names"] = tenantNames
			}
			if len(tenantLogos) > 0 {
				caps["tenant_logos"] = tenantLogos
			}
		}
	}
	if s != nil && s.machines != nil {
		if machines, err := s.machines.ListAllMachines(ctx); err == nil {
			tenantMachineCounts := map[string]int{}
			for _, machine := range machines {
				tenantID := strings.TrimSpace(machine.TenantID)
				if tenantID == "" {
					tenantID = store.DefaultTenantID
				}
				tenantMachineCounts[tenantID]++
			}
			caps["machine_count"] = len(machines)
			caps["tenant_machine_counts"] = tenantMachineCounts
		}
	}
	caps[capabilityInventoryDigestKey] = capabilityInventoryDigest(caps)
	return caps
}

// tenantAdminInventoryRevision timestamps construction of an authoritative
// tenant-administrator inventory message. HubCenter uses it to reject delayed
// sync calls and heartbeats that describe an older administrator set. The
// value only advances when the administrator inventory changes; a revision
// derived from time.Now on every call made unchanged heartbeats look changed.
func (s *Service) tenantAdminInventoryRevision(ctx context.Context) string {
	if s == nil {
		return time.Now().UTC().Format(time.RFC3339Nano)
	}
	if s.admins == nil {
		return s.adminRevision.current()
	}
	adminEmails, ok := s.tenantAdminEmailsByTenant(ctx)
	if !ok {
		// Keep the last issued revision and digest: a transient read failure
		// is not an authoritative inventory change and must not advance the
		// revision (or make unchanged heartbeats look changed).
		return s.adminRevision.current()
	}
	return s.adminRevision.revisionFor(adminEmails)
}

// SetClusterHooks wires cluster-aware multi-domain registration, per-node heartbeat
// telemetry, and the single-writer center_reporter Lease guard.
func (s *Service) SetClusterHooks(
	reporterGuard func(context.Context) bool,
	domainsProvider func(context.Context) []string,
	nodeStatusProvider func() (qualityScore int, activeConns int, maxConns int, draining bool, status string),
) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.clusterReporterGuard = reporterGuard
	s.clusterDomainsProvider = domainsProvider
	s.clusterNodeStatusProvider = nodeStatusProvider
	s.mu.Unlock()
}

func (s *Service) explicitClusterPublicURL() string {
	if s == nil || s.cfg == nil {
		return ""
	}
	if pub := strings.TrimRight(strings.TrimSpace(s.cfg.Cluster.PublicURL), "/"); pub != "" {
		return pub
	}
	selfFQDN := strings.TrimSpace(s.cfg.Cluster.SelfFQDN)
	if selfFQDN != "" {
		for _, nc := range s.cfg.Cluster.Nodes {
			if strings.EqualFold(strings.TrimSpace(nc.FQDN), selfFQDN) {
				if pub := strings.TrimRight(strings.TrimSpace(nc.PublicURL), "/"); pub != "" {
					return pub
				}
				break
			}
		}
	}
	return ""
}

func (s *Service) sendClusterNodeHeartbeat(ctx context.Context, baseURLs []string, record *registrationRecord) {
	if s == nil || s.cfg == nil || !s.cfg.Cluster.Enabled || record == nil || record.HubID == "" || record.HubSecret == "" {
		return
	}
	explicitPub := s.explicitClusterPublicURL()
	cCfg := s.cfg.Cluster
	if explicitPub == "" {
		if pub := strings.TrimRight(strings.TrimSpace(s.GetPublicBaseURL(ctx)), "/"); pub != "" {
			cCfg.PublicURL = pub
		} else if advURL, _, _, advErr := s.advertisedEndpoint(); advErr == nil {
			if pub := strings.TrimRight(strings.TrimSpace(advURL), "/"); pub != "" {
				cCfg.PublicURL = pub
			}
		}
	}
	_ = cCfg.Normalize()
	s.mu.Lock()
	statusFn := s.clusterNodeStatusProvider
	s.mu.Unlock()
	qScore, activeConns, maxConns, draining, status := 100, 0, cCfg.MaxConnections, false, "online"
	if statusFn != nil {
		qScore, activeConns, maxConns, draining, status = statusFn()
	}
	nodeBaseURL := strings.TrimRight(strings.TrimSpace(cCfg.PublicURL), "/")
	nodePriority := 0
	for _, nc := range cCfg.Nodes {
		if strings.TrimSpace(nc.NodeID) == cCfg.NodeID && nc.Priority > 0 {
			nodePriority = nc.Priority
			break
		}
	}
	payload := map[string]any{
		"hub_secret":    record.HubSecret,
		"cluster_id":    cCfg.ClusterID,
		"node_id":       cCfg.NodeID,
		"shard_id":      cCfg.ShardID,
		"fqdn":          cCfg.SelfFQDN,
		"base_url":      nodeBaseURL,
		"role":          cCfg.Role,
		"status":        status,
		"draining":      draining,
		"quality_score": qScore,
		"active_conns":  activeConns,
		"max_conns":     maxConns,
		"app_version":   buildinfo.Current().Version,
	}
	if nodePriority > 0 {
		payload["priority"] = nodePriority
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	for _, baseURL := range baseURLs {
		if ctx.Err() != nil {
			return
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/hubs/"+url.PathEscape(record.HubID)+"/node-heartbeat", bytes.NewReader(body))
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+record.HubSecret)
		resp, err := s.client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				cancel()
				return
			}
		}
		cancel()
	}
}

func (s *Service) sendHeartbeat(ctx context.Context) error {
	return s.sendHeartbeatWithUsers(ctx, nil)
}

func (s *Service) sendHeartbeatWithUsers(ctx context.Context, preloadedUsers []*store.User) error {
	record, err := s.loadRegistration(ctx)
	if err != nil {
		return err
	}
	if (!record.Registered && !record.PendingConfirmation && !record.Disabled) || record.HubID == "" || record.HubSecret == "" {
		return nil
	}
	baseURLs, err := s.orderedCenterBaseURLs(ctx, record.LastBaseURL)
	if err != nil {
		return err
	}
	if len(baseURLs) == 0 {
		return fmt.Errorf("hub center base url is required")
	}

	// Dual-layer Hub->HubCenter reporting:
	// 1) Every cluster node independently reports its own node-heartbeat (liveness & load).
	// 2) Only the single Lease("cluster:center_reporter") holder sends aggregate inventory/usage heartbeats.
	if s.cfg != nil && s.cfg.Cluster.Enabled {
		s.sendClusterNodeHeartbeat(ctx, baseURLs, &record)
		s.mu.Lock()
		reporterGuard := s.clusterReporterGuard
		s.mu.Unlock()
		if reporterGuard != nil && !reporterGuard(ctx) {
			return nil
		}
	}

	invCodeRequired, _ := s.invitationCodeRequired(ctx)
	visibility, _ := s.visibility(ctx)
	enrollmentMode, _ := s.enrollmentMode(ctx)
	corporateEmailDomain, _ := s.corporateEmailDomain(ctx)
	corporateEmailDomains, _ := s.corporateEmailDomains(ctx)
	acceptPublicSignup, _ := s.acceptPublicSignup(ctx)
	advertisedBaseURL, advertisedHost, advertisedPort, advErr := s.advertisedEndpoint()
	if advErr != nil {
		advertisedBaseURL = ""
		advertisedHost = ""
		advertisedPort = 0
	}

	capabilities := s.registrationCapabilitiesWithUsers(ctx, preloadedUsers)
	buildHeartbeatPayload := func(caps map[string]any, digestOnly bool) ([]byte, error) {
		payload := map[string]any{
			"hub_secret":               record.HubSecret,
			"invitation_code_required": invCodeRequired,
			"base_url":                 advertisedBaseURL,
			"host":                     advertisedHost,
			"port":                     advertisedPort,
			"visibility":               visibility,
			"enrollment_mode":          enrollmentMode,
			"corporate_email_domain":   corporateEmailDomain,
			"corporate_email_domains":  corporateEmailDomains,
			"accept_public_signup":     acceptPublicSignup,
			"capabilities":             caps,
		}
		if digestOnly {
			// Top-level marker: older HubCenter nodes ignore this unknown field
			// and still merge the stored lists through the inventory_sharded
			// capability marker, so nothing unknown is persisted in capabilities.
			payload["inventory_digest_only"] = true
		}
		return json.Marshal(payload)
	}
	inventoryDigest, _ := capabilities[capabilityInventoryDigestKey].(string)
	inventoryDigest = strings.TrimSpace(inventoryDigest)
	digestSupportedBaseURL := strings.TrimRight(strings.TrimSpace(record.InventoryDigestSupportedBaseURL), "/")
	digestDeliveredBaseURL := strings.TrimRight(strings.TrimSpace(record.InventoryDigestDeliveredBaseURL), "/")
	digestDelivered := strings.TrimSpace(record.InventoryDigestDelivered)
	// Payloads and the inventory-size decision are built lazily per mode: in
	// digest-only steady state the Hub never marshals the full capabilities
	// envelope or the sharded variant it does not send.
	var (
		slimCapabilities      map[string]any
		legacyPayload         []byte
		shardedSlimPayload    []byte
		digestOnlySlimPayload []byte
		shardedInventory      bool
		inventoryModeResolved bool
	)
	getSlimCapabilities := func() map[string]any {
		if slimCapabilities == nil {
			slimCapabilities = shardedCapabilities(capabilities)
		}
		return slimCapabilities
	}
	buildLegacyPayload := func() ([]byte, error) {
		if legacyPayload == nil {
			built, err := buildHeartbeatPayload(capabilities, false)
			if err != nil {
				return nil, err
			}
			legacyPayload = built
		}
		return legacyPayload, nil
	}
	buildShardedSlimPayload := func() ([]byte, error) {
		if shardedSlimPayload == nil {
			built, err := buildHeartbeatPayload(getSlimCapabilities(), false)
			if err != nil {
				return nil, err
			}
			shardedSlimPayload = built
		}
		return shardedSlimPayload, nil
	}
	buildDigestOnlySlimPayload := func() ([]byte, error) {
		if digestOnlySlimPayload == nil {
			built, err := buildHeartbeatPayload(getSlimCapabilities(), true)
			if err != nil {
				return nil, err
			}
			digestOnlySlimPayload = built
		}
		return digestOnlySlimPayload, nil
	}
	resolveInventoryMode := func() (bool, error) {
		if inventoryModeResolved {
			return shardedInventory, nil
		}
		raw, err := json.Marshal(capabilities)
		if err != nil {
			return false, err
		}
		shardedInventory = len(raw) > hubInventoryInlineMaxBytes
		inventoryModeResolved = true
		return shardedInventory, nil
	}

	var lastErr error
	attempts := 0
	unregisteredCount := 0
	notReadyCount := 0
	for _, baseURL := range baseURLs {
		attempts++
		normalizedBaseURL := strings.TrimRight(strings.TrimSpace(baseURL), "/")
		digestOnlyEligible := inventoryDigest != "" && digestDelivered != "" && digestDelivered == inventoryDigest &&
			digestSupportedBaseURL == normalizedBaseURL && digestDeliveredBaseURL == normalizedBaseURL
		var requestPayload []byte
		var buildErr error
		if digestOnlyEligible {
			// Steady state: this exact HubCenter endpoint acknowledged the
			// current inventory digest, so reference it instead of resending
			// the heavy lists (or re-uploading inventory shards).
			requestPayload, buildErr = buildDigestOnlySlimPayload()
		} else {
			var sharded bool
			if sharded, buildErr = resolveInventoryMode(); buildErr == nil {
				if sharded {
					if uploadErr := s.uploadInventoryShards(ctx, baseURL, record.HubID, record.HubSecret, capabilities); uploadErr == nil {
						requestPayload, buildErr = buildShardedSlimPayload()
					} else {
						requestPayload, buildErr = buildLegacyPayload()
					}
				} else {
					requestPayload, buildErr = buildLegacyPayload()
				}
			}
		}
		if buildErr != nil {
			return buildErr
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/hubs/"+record.HubID+"/heartbeat", bytes.NewReader(requestPayload))
		if err != nil {
			lastErr = err
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")

		resp, err := s.client.Do(httpReq)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}

		if resp.StatusCode == http.StatusOK {
			var okResp struct {
				DigitalEmployeeAuthorization  *corelib.DigitalEmployeeAuthorization            `json:"digital_employee_authorization"`
				DigitalEmployeeAuthorizations map[string]*corelib.DigitalEmployeeAuthorization `json:"digital_employee_authorizations"`
				AllowExternalProviders        *bool                                            `json:"allow_external_providers"`
				Authorizations                map[string]json.RawMessage                       `json:"authorizations"`
				VisibilityLock                *VisibilityLockInfo                              `json:"visibility_lock"`
				InventoryDigestSupported      *bool                                            `json:"inventory_digest_supported"`
				InventoryResendRequired       bool                                             `json:"inventory_resend_required"`
			}
			_ = json.Unmarshal(body, &okResp)
			if okResp.AllowExternalProviders != nil {
				record.AllowExternalProviders = *okResp.AllowExternalProviders
			}
			if okResp.DigitalEmployeeAuthorization != nil {
				auth := corelib.NormalizeDigitalEmployeeAuthorization(*okResp.DigitalEmployeeAuthorization, time.Now().UTC())
				if shouldAcceptAuthorizationUpdate(record.DigitalEmployeeAuthorization, &auth) {
					record.DigitalEmployeeAuthorization = &auth
				} else if centerLogLimiter.Allow("ve-auth-downgrade:"+baseURL, 10*time.Minute) {
					log.Printf("[center] heartbeat: rejected ve authorization downgrade from %s (incoming quota=%d active=%v, local quota=%d active=%v)",
						baseURL, auth.Quota, auth.Active, record.DigitalEmployeeAuthorization.Quota, record.DigitalEmployeeAuthorization.Active)
				}
			}
			mergeTenantDigitalEmployeeAuthorizations(&record, okResp.DigitalEmployeeAuthorizations)
			mergeAuthorizationPayloads(&record, okResp.Authorizations)
			record.VisibilityLock = okResp.VisibilityLock

			// Diagnostic: log what authorizations were received from HubCenter
			// heartbeat, but only when the authorization-bearing response changed
			// or the periodic window elapsed. The heartbeat runs every 30s per
			// Hub; logging every pass with an 800-byte body snippet floods the
			// Hub log (P3-6).
			deAuthRaw := "nil"
			if okResp.DigitalEmployeeAuthorization != nil {
				if raw, marshalErr := json.Marshal(okResp.DigitalEmployeeAuthorization); marshalErr == nil {
					deAuthRaw = string(raw)
				}
			}
			authKeys := make([]string, 0, len(okResp.Authorizations))
			for k := range okResp.Authorizations {
				authKeys = append(authKeys, k)
			}
			sort.Strings(authKeys)
			visibilityRaw := ""
			if okResp.VisibilityLock != nil {
				if raw, marshalErr := json.Marshal(okResp.VisibilityLock); marshalErr == nil {
					visibilityRaw = string(raw)
				}
			}
			sig := fmt.Sprintf("de_auth=%s de_auth_map_tenants=%d authorization_keys=%v visibility=%s",
				deAuthRaw, len(okResp.DigitalEmployeeAuthorizations), authKeys, visibilityRaw)
			s.logHeartbeatOK(baseURL, sig, body)
			record.Registered = true
			record.PendingConfirmation = false
			record.Disabled = false
			record.DisabledReason = ""
			record.LastError = ""
			record.LastBaseURL = baseURL
			record.LastRegisteredAt = time.Now().Unix()
			digestSupported := okResp.InventoryDigestSupported != nil && *okResp.InventoryDigestSupported
			switch {
			case digestSupported && !okResp.InventoryResendRequired && inventoryDigest != "":
				record.InventoryDigestSupportedBaseURL = normalizedBaseURL
				record.InventoryDigestDeliveredBaseURL = normalizedBaseURL
				record.InventoryDigestDelivered = inventoryDigest
			case digestSupported:
				// HubCenter wants the full inventory again (missing or stale
				// stored row): keep the negotiated support, drop the delivered
				// digest so the next heartbeat resends it.
				record.InventoryDigestSupportedBaseURL = normalizedBaseURL
				record.InventoryDigestDeliveredBaseURL = ""
				record.InventoryDigestDelivered = ""
			default:
				record.InventoryDigestSupportedBaseURL = ""
				record.InventoryDigestDeliveredBaseURL = ""
				record.InventoryDigestDelivered = ""
			}

			if err := s.syncUserUsage(ctx, baseURL, record); err != nil && centerLogLimiter.Allow("usage-sync:"+baseURL, 5*time.Minute) {
				log.Printf("[center] user usage sync failed: %v", err)
			}
			s.mu.Lock()
			managedIndustryExperts := s.managedIndustryExperts
			s.mu.Unlock()
			if managedIndustryExperts != nil {
				managedIndustryExperts.SyncAll(ctx)
			}
			if err := s.saveRegistration(context.Background(), record); err != nil {
				return err
			}
			s.notifyAuthorizationPayloads(okResp.Authorizations)
			s.reconcileInvitationCodes(ctx)
			return nil
		}

		var apiErr centerErrorPayload
		_ = json.Unmarshal(body, &apiErr)
		message := strings.TrimSpace(apiErr.Message)
		if message == "" {
			message = fmt.Sprintf("hub center heartbeat failed with status %d", resp.StatusCode)
		}
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusNotFound:
			if strings.EqualFold(strings.TrimSpace(apiErr.Code), "HUB_UNREGISTERED") || apiErr.Code == "" {
				unregisteredCount++
				lastErr = errors.New(message)
				continue
			}
		case http.StatusConflict:
			if strings.EqualFold(strings.TrimSpace(apiErr.Code), "HUB_NOT_READY_ON_NODE") {
				notReadyCount++
				lastErr = errors.New(message)
				continue
			}
			record.Registered = false
			record.PendingConfirmation = true
			record.Disabled = false
			record.DisabledReason = ""
			record.LastError = message
			record.LastBaseURL = baseURL
			record.LastRegisteredAt = time.Now().Unix()
			return s.saveRegistration(context.Background(), record)
		case http.StatusLocked:
			record.Registered = false
			record.PendingConfirmation = false
			record.Disabled = true
			record.DisabledReason = message
			record.DigitalEmployeeAuthorization = disabledDigitalEmployeeAuthorization()
			record.DigitalEmployeeAuthorizations = disabledDigitalEmployeeAuthorizationsFrom(record.DigitalEmployeeAuthorizations)
			record.Authorizations = nil
			record.LastError = message
			record.LastBaseURL = baseURL
			record.LastRegisteredAt = time.Now().Unix()
			return s.saveRegistration(context.Background(), record)
		}
		lastErr = errors.New(message)
	}

	if attempts > 0 && unregisteredCount == attempts {
		record.Registered = false
		record.PendingConfirmation = false
		record.Disabled = false
		record.HubID = ""
		record.HubSecret = ""
		record.DisabledReason = ""
		record.DigitalEmployeeAuthorization = nil
		record.DigitalEmployeeAuthorizations = nil
		record.Authorizations = nil
		msg := "hub registration was removed by Hub Center"
		s.recordFailure(ctx, "heartbeat", "hub_unregistered", msg, record.HubID, "", nil)
		record.LastError = msg
		record.LastBaseURL = ""
		record.LastRegisteredAt = 0
		record.InventoryDigestSupportedBaseURL = ""
		record.InventoryDigestDeliveredBaseURL = ""
		record.InventoryDigestDelivered = ""
		return s.saveRegistration(context.Background(), record)
	}
	if notReadyCount > 0 {
		msg := "hub metadata is not available on this hubcenter node yet"
		s.recordFailure(ctx, "heartbeat", "hub_not_ready_on_node", msg, record.HubID, "", nil)
		return s.updateRegistrationError(context.Background(), msg)
	}
	if lastErr != nil {
		return s.updateRegistrationError(context.Background(), lastErr.Error())
	}
	return nil
}

func (s *Service) syncUserUsage(ctx context.Context, baseURL string, record registrationRecord) error {
	if s == nil || s.sessions == nil || strings.TrimSpace(baseURL) == "" || strings.TrimSpace(record.HubID) == "" || strings.TrimSpace(record.HubSecret) == "" {
		return nil
	}
	tenantIDs := []string{store.DefaultTenantID}
	if s.tenants != nil {
		if tenants, err := s.tenants.List(ctx); err == nil {
			seen := map[string]struct{}{}
			tenantIDs = tenantIDs[:0]
			for _, tenant := range tenants {
				if tenant == nil || strings.TrimSpace(tenant.ID) == "" {
					continue
				}
				tenantID := store.NormalizeTenantID(tenant.ID)
				if _, ok := seen[tenantID]; ok {
					continue
				}
				seen[tenantID] = struct{}{}
				tenantIDs = append(tenantIDs, tenantID)
			}
		}
	}
	if len(tenantIDs) == 0 {
		tenantIDs = []string{store.DefaultTenantID}
	}

	now := time.Now().UTC()
	startDay, usedBackfill := s.reserveUserUsageSyncStartDay(now)
	syncSucceeded := false
	defer func() {
		if usedBackfill && !syncSucceeded {
			s.restoreUserUsageBackfill()
		}
	}()
	items := []syncUserUsagePayload{}
	endDayExclusive := userUsageSyncEndDayExclusive(now)
	syncEndDay := endDayExclusive.AddDate(0, 0, -1).Format("2006-01-02")
	for _, tenantID := range tenantIDs {
		for dayStart := startDay; dayStart.Before(endDayExclusive); dayStart = dayStart.AddDate(0, 0, 1) {
			dayEnd := dayStart.AddDate(0, 0, 1)
			ctxTenant := store.WithTenant(ctx, tenantID)
			tokenRows, err := s.sessions.SummarizeUserTokenUsage(ctxTenant, tenantID, dayStart, dayEnd)
			if err != nil {
				return err
			}
			durationRows, err := s.sessions.SummarizeUserDurations(ctxTenant, tenantID, dayStart, dayEnd, now)
			if err != nil {
				return err
			}
			byAccount := map[string]*syncUserUsagePayload{}
			for _, row := range tokenRows {
				account := strings.ToLower(strings.TrimSpace(row.UserEmail))
				if !isCenterUsageAccount(account) {
					continue
				}
				key := centerUsageSummaryKey(row.UserID, account)
				item := byAccount[key]
				if item == nil {
					item = &syncUserUsagePayload{TenantID: centerSyncTenantID(tenantID), UserEmail: account, Day: dayStart.Format("2006-01-02")}
					byAccount[key] = item
				}
				item.UserEmail = preferredCenterUsageAccount(item.UserEmail, account)
				item.InputTokens += row.Usage.InputTokens
				item.OutputTokens += row.Usage.OutputTokens
				item.CachedInputTokens += row.Usage.CachedInputTokens
				item.CacheWriteTokens += row.Usage.CacheWriteTokens
			}
			for _, row := range durationRows {
				account := strings.ToLower(strings.TrimSpace(row.UserEmail))
				if !isCenterUsageAccount(account) {
					continue
				}
				key := centerUsageSummaryKey(row.UserID, account)
				item := byAccount[key]
				if item == nil {
					item = &syncUserUsagePayload{TenantID: centerSyncTenantID(tenantID), UserEmail: account, Day: dayStart.Format("2006-01-02")}
					byAccount[key] = item
				}
				item.UserEmail = preferredCenterUsageAccount(item.UserEmail, account)
				item.DurationSeconds += row.DurationSeconds
			}
			for _, item := range byAccount {
				if item.InputTokens+item.OutputTokens+item.CachedInputTokens+item.CacheWriteTokens+item.DurationSeconds > 0 {
					items = append(items, *item)
				}
			}
		}
	}
	payload, err := json.Marshal(syncUserUsageRequest{
		HubSecret:    record.HubSecret,
		SyncStartDay: startDay.Format("2006-01-02"),
		SyncEndDay:   syncEndDay,
		TenantIDs:    centerSyncTenantIDs(tenantIDs),
		Items:        items,
	})
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/hubs/"+url.PathEscape(record.HubID)+"/user-usage/sync", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		var apiErr centerErrorPayload
		_ = json.Unmarshal(body, &apiErr)
		message := strings.TrimSpace(apiErr.Message)
		if message == "" {
			message = fmt.Sprintf("hub center user usage sync failed with status %d", resp.StatusCode)
		}
		return errors.New(message)
	}
	syncSucceeded = true
	return nil
}

func (s *Service) reserveUserUsageSyncStartDay(now time.Time) (time.Time, bool) {
	now = now.UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.usageBackfills > 0 {
		s.usageBackfills--
		return time.Date(now.Year(), 1, 1, 0, 0, 0, 0, time.UTC), true
	}
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -6), false
}

func userUsageSyncEndDayExclusive(now time.Time) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
}

func (s *Service) restoreUserUsageBackfill() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.usageBackfills < centerUserUsageBackfillSyncs {
		s.usageBackfills++
	}
}

func centerSyncTenantID(tenantID string) string {
	tenantID = store.NormalizeTenantID(tenantID)
	if tenantID == store.DefaultTenantID {
		return ""
	}
	return tenantID
}

func centerSyncTenantIDs(tenantIDs []string) []string {
	out := make([]string, 0, len(tenantIDs))
	seen := map[string]struct{}{}
	for _, tenantID := range tenantIDs {
		tenantID = centerSyncTenantID(tenantID)
		key := tenantID
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, tenantID)
	}
	return out
}

func normalizeEmail(email string) string {
	return strings.TrimSpace(strings.ToLower(email))
}

func isPhoneRouteIdentity(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(strings.ToLower(value)), "phone:")
}

func isCenterUsageEmail(email string) bool {
	email = normalizeEmail(email)
	return strings.Count(email, "@") == 1 && !strings.ContainsAny(email, " \t\r\n") && !strings.HasPrefix(email, "@") && !strings.HasSuffix(email, "@")
}

func isCenterUsageAccount(account string) bool {
	account = normalizeEmail(account)
	if isCenterUsageEmail(account) {
		return true
	}
	if !strings.HasPrefix(account, "phone:") || strings.ContainsAny(account, " \t\r\n") {
		return false
	}
	digits := strings.TrimPrefix(account, "phone:")
	if len(digits) < 6 || len(digits) > 20 {
		return false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func centerUsageSummaryKey(userID, account string) string {
	userID = strings.TrimSpace(userID)
	if userID != "" {
		return "user:" + userID
	}
	return "account:" + normalizeEmail(account)
}

func preferredCenterUsageAccount(current, candidate string) string {
	current = normalizeEmail(current)
	candidate = normalizeEmail(candidate)
	if candidate == "" {
		return current
	}
	if current == "" {
		return candidate
	}
	if isCenterUsageEmail(candidate) && !isCenterUsageEmail(current) {
		return candidate
	}
	return current
}

// shouldAcceptAuthorizationUpdate decides whether a new authorization from
// HubCenter should replace the locally persisted one.
//
// The guard prevents HA replication lag or HubCenter redeployment from
// overwriting a known-good authorization with a "not configured" default.
func shouldAcceptAuthorizationUpdate(local, incoming *corelib.DigitalEmployeeAuthorization) bool {
	if incoming == nil {
		return false
	}
	if incoming.Active {
		return true
	}
	if local == nil || !local.Active || local.Quota <= 0 {
		return true
	}
	// Local is active with quota>0. Incoming is inactive.
	// Accept only if incoming has a real quota (explicit admin disable/expiry).
	// Reject quota=0 responses that indicate "never configured on this node".
	return incoming.Quota > 0
}

func normalizeBaseURL(baseURL string) string {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return ""
	}
	if !strings.Contains(baseURL, "://") {
		baseURL = "https://" + baseURL
	}
	return strings.TrimRight(baseURL, "/")
}

func normalizeBaseURLs(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		normalized := normalizeBaseURL(value)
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

func normalizeCorporateEmailDomain(v string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	v = strings.TrimPrefix(v, "@")
	v = strings.TrimPrefix(v, ".")
	return strings.TrimSpace(v)
}

func extractEmailDomain(email string) string {
	email = strings.TrimSpace(strings.ToLower(email))
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return ""
	}
	return normalizeCorporateEmailDomain(email[at+1:])
}

func normalizeCorporateEmailDomains(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		normalized := normalizeCorporateEmailDomain(value)
		if normalized == "" || !tenantEmailDomainPattern.MatchString(normalized) {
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

func configuredTenantDomains(tenant *store.Tenant) []string {
	if tenant == nil {
		return nil
	}
	values := []string{tenant.PrimaryDomain}
	settings := map[string]any{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(tenant.SettingsJSON)), &settings); err == nil {
		for _, key := range []string{"email_domains", "domains"} {
			if raw, ok := settings[key].([]any); ok {
				for _, item := range raw {
					if value, ok := item.(string); ok {
						values = append(values, value)
					}
				}
			}
		}
	}
	return normalizeCorporateEmailDomains(values)
}

func tenantDomainsCapability(caps map[string]any) map[string][]string {
	if caps == nil {
		return map[string][]string{}
	}
	if existing, ok := caps["tenant_domains"].(map[string][]string); ok && existing != nil {
		return existing
	}
	return map[string][]string{}
}

func appendUniqueSorted(values []string, value string) []string {
	value = normalizeCorporateEmailDomain(value)
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	values = append(values, value)
	sort.Strings(values)
	return values
}

func appendUniqueSortedEmail(values []string, value string) []string {
	value = normalizeEmail(value)
	if value == "" {
		return values
	}
	for _, existing := range values {
		if normalizeEmail(existing) == value {
			return values
		}
	}
	values = append(values, value)
	sort.Strings(values)
	return values
}

func isPublicSignupVisibility(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "shared", "public":
		return true
	default:
		return false
	}
}

func mustJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return `{}`
	}
	return string(data)
}

func hashHubSecret(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
func randomInstallationID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "inst_" + hex.EncodeToString(buf), nil
}

func (s *Service) advertisedEndpoint() (string, string, int, error) {
	rawBaseURL, err := s.publicBaseURL(context.Background())
	if err != nil {
		return "", "", 0, err
	}
	if rawBaseURL != "" {
		parsed, err := url.Parse(rawBaseURL)
		if err != nil {
			return "", "", 0, fmt.Errorf("invalid public base url: %w", err)
		}

		host := parsed.Hostname()
		if host == "" {
			return "", "", 0, fmt.Errorf("public base url is missing host")
		}

		port := s.cfg.Server.ListenPort
		if parsed.Port() != "" {
			parsedPort, err := strconv.Atoi(parsed.Port())
			if err != nil {
				return "", "", 0, fmt.Errorf("invalid public base url port: %w", err)
			}
			port = parsedPort
		} else if parsed.Scheme == "https" {
			port = 443
		} else if parsed.Scheme == "http" {
			port = 80
		}

		return strings.TrimRight(rawBaseURL, "/"), host, port, nil
	}

	ip, err := detectAdvertisedIPv4()
	if err != nil {
		return "", "", 0, err
	}
	port := s.cfg.Server.ListenPort
	if port == 0 {
		port = 9399
	}

	return fmt.Sprintf("http://%s:%d", ip, port), ip, port, nil
}

func detectAdvertisedIPv4() (string, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", fmt.Errorf("list network interfaces: %w", err)
	}

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			ip = ip.To4()
			if ip == nil || ip.IsLoopback() {
				continue
			}
			return ip.String(), nil
		}
	}

	return "", fmt.Errorf("unable to detect non-loopback IPv4 address")
}

// brandTools returns the list of supported tool names, including any OEM extra tools.
func brandTools() []string {
	tools := []string{"claude"}
	for _, t := range brand.Current().ExtraTools {
		tools = append(tools, t.Name)
	}
	return tools
}
