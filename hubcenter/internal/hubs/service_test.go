package hubs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/entry"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/mail"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
	"github.com/RapidAI/CodeClaw/hubcenter/internal/store/sqlite"
)

type testMailer struct {
	mu             sync.Mutex
	lastTo         string
	lastConfirmURL string
	err            error
}

func tokenFromURL(url string) string {
	parts := strings.SplitN(url, "token=", 2)
	if len(parts) != 2 {
		return ""
	}
	return parts[1]
}

func (m *testMailer) Send(ctx context.Context, to []string, subject string, body string) error {
	return nil
}

func (m *testMailer) SendHubRegistrationConfirmation(ctx context.Context, to string, confirmURL string, hubName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastTo = to
	m.lastConfirmURL = confirmURL
	return m.err
}

var _ mail.Mailer = (*testMailer)(nil)

type fakeSyncRecorder struct {
	deletedHubInstances     []string
	deletedHubLinks         []string
	deletedHubRoutes        []string
	appendedHubRoutes       []*store.HubDomainRoute
	appendedInvitationCodes []*store.InvitationCodeRoute
	deletedInvitationCodes  []string
}

type countingHubRepo struct {
	store.HubRepository
	mu                        sync.Mutex
	listAllCalls              int
	getByIDCalls              int
	refreshCandidateListCalls int
}

func (r *countingHubRepo) ListAll(ctx context.Context) ([]*store.HubInstance, error) {
	r.mu.Lock()
	r.listAllCalls++
	r.mu.Unlock()
	return r.HubRepository.ListAll(ctx)
}

func (r *countingHubRepo) GetByID(ctx context.Context, id string) (*store.HubInstance, error) {
	r.mu.Lock()
	r.getByIDCalls++
	r.mu.Unlock()
	return r.HubRepository.GetByID(ctx, id)
}

func (r *countingHubRepo) ListUserInventoryRefreshCandidates(ctx context.Context) ([]*store.HubInstance, error) {
	r.mu.Lock()
	r.refreshCandidateListCalls++
	r.mu.Unlock()
	return r.HubRepository.(hubUserInventoryRefreshCandidateLister).ListUserInventoryRefreshCandidates(ctx)
}

func (r *countingHubRepo) Calls() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listAllCalls, r.getByIDCalls
}

func (r *countingHubRepo) RefreshCandidateListCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.refreshCandidateListCalls
}

type countingHubUserLinkRepo struct {
	store.HubUserLinkRepository
	mu               sync.Mutex
	listAllCalls     int
	listByHubIDCalls int
	countCalls       int
	domainCalls      int
	firstSeenCalls   int
	migrationCalls   int
}

func (r *countingHubUserLinkRepo) ListAll(ctx context.Context) ([]*store.HubUserLink, error) {
	r.mu.Lock()
	r.listAllCalls++
	r.mu.Unlock()
	return r.HubUserLinkRepository.ListAll(ctx)
}

func (r *countingHubUserLinkRepo) ListByHubID(ctx context.Context, hubID string) ([]*store.HubUserLink, error) {
	r.mu.Lock()
	r.listByHubIDCalls++
	r.mu.Unlock()
	return r.HubUserLinkRepository.(hubUserLinkByHubLister).ListByHubID(ctx, hubID)
}

func (r *countingHubUserLinkRepo) ListUserCountsByHubTenant(ctx context.Context) ([]store.HubTenantUserCount, error) {
	r.mu.Lock()
	r.countCalls++
	r.mu.Unlock()
	return r.HubUserLinkRepository.(hubUserCountByTenantLister).ListUserCountsByHubTenant(ctx)
}

func (r *countingHubUserLinkRepo) ListUserDomainsByHubTenant(ctx context.Context) ([]store.HubTenantUserDomain, error) {
	r.mu.Lock()
	r.domainCalls++
	r.mu.Unlock()
	return r.HubUserLinkRepository.(hubUserDomainByTenantLister).ListUserDomainsByHubTenant(ctx)
}

func (r *countingHubUserLinkRepo) ListUserFirstSeen(ctx context.Context) ([]store.HubUserFirstSeen, error) {
	r.mu.Lock()
	r.firstSeenCalls++
	r.mu.Unlock()
	return r.HubUserLinkRepository.(hubUserFirstSeenLister).ListUserFirstSeen(ctx)
}

func (r *countingHubUserLinkRepo) ListMigrationSourceLinks(ctx context.Context, pattern, fromHubID, sourceTenantID, excludeHubID string) ([]*store.HubUserLink, error) {
	r.mu.Lock()
	r.migrationCalls++
	r.mu.Unlock()
	return r.HubUserLinkRepository.(hubUserMigrationSourceLinkLister).ListMigrationSourceLinks(ctx, pattern, fromHubID, sourceTenantID, excludeHubID)
}

func (r *countingHubUserLinkRepo) Calls() (int, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listAllCalls, r.listByHubIDCalls
}

func (r *countingHubUserLinkRepo) CountCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.countCalls
}

func (r *countingHubUserLinkRepo) DomainCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.domainCalls
}

func (r *countingHubUserLinkRepo) FirstSeenCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.firstSeenCalls
}

func (r *countingHubUserLinkRepo) MigrationCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.migrationCalls
}

type countingHubDomainRouteRepo struct {
	store.HubDomainRouteRepository
	mu                     sync.Mutex
	listAllCalls           int
	listByHubIDCalls       int
	listEnabledDomainCalls int
}

func (r *countingHubDomainRouteRepo) ListAll(ctx context.Context) ([]*store.HubDomainRoute, error) {
	r.mu.Lock()
	r.listAllCalls++
	r.mu.Unlock()
	return r.HubDomainRouteRepository.ListAll(ctx)
}

func (r *countingHubDomainRouteRepo) ListByHubID(ctx context.Context, hubID string) ([]*store.HubDomainRoute, error) {
	r.mu.Lock()
	r.listByHubIDCalls++
	r.mu.Unlock()
	return r.HubDomainRouteRepository.(hubDomainRouteByHubLister).ListByHubID(ctx, hubID)
}

func (r *countingHubDomainRouteRepo) ListEnabledByDomain(ctx context.Context, domain string) ([]*store.HubDomainRoute, error) {
	r.mu.Lock()
	r.listEnabledDomainCalls++
	r.mu.Unlock()
	return r.HubDomainRouteRepository.(hubDomainRouteByDomainLister).ListEnabledByDomain(ctx, domain)
}

func (r *countingHubDomainRouteRepo) ListAllCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listAllCalls
}

func (r *countingHubDomainRouteRepo) ListByHubIDCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listByHubIDCalls
}

func (r *countingHubDomainRouteRepo) ListEnabledDomainCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listEnabledDomainCalls
}

func (f *fakeSyncRecorder) SyncHubHeartbeat(context.Context, *store.HubInstance)    {}
func (f *fakeSyncRecorder) AppendBlockedEmail(context.Context, *store.BlockedEmail) {}
func (f *fakeSyncRecorder) DeleteBlockedEmail(context.Context, string)              {}
func (f *fakeSyncRecorder) AppendBlockedIP(context.Context, *store.BlockedIP)       {}
func (f *fakeSyncRecorder) DeleteBlockedIP(context.Context, string)                 {}
func (f *fakeSyncRecorder) AppendHubInstance(context.Context, *store.HubInstance)   {}
func (f *fakeSyncRecorder) DeleteHubInstance(_ context.Context, hubID string) {
	f.deletedHubInstances = append(f.deletedHubInstances, hubID)
}
func (f *fakeSyncRecorder) AppendHubDomainRoute(_ context.Context, route *store.HubDomainRoute) {
	f.appendedHubRoutes = append(f.appendedHubRoutes, route)
}
func (f *fakeSyncRecorder) DeleteHubDomainRoute(_ context.Context, routeID string) {
	f.deletedHubRoutes = append(f.deletedHubRoutes, routeID)
}
func (f *fakeSyncRecorder) AppendHubUserLink(context.Context, *store.HubUserLink) {}
func (f *fakeSyncRecorder) DeleteHubUserLink(_ context.Context, linkID string) {
	f.deletedHubLinks = append(f.deletedHubLinks, linkID)
}
func (f *fakeSyncRecorder) AppendInvitationCodeRoute(_ context.Context, item *store.InvitationCodeRoute) {
	f.appendedInvitationCodes = append(f.appendedInvitationCodes, item)
}
func (f *fakeSyncRecorder) DeleteInvitationCodeRoute(_ context.Context, code string) {
	f.deletedInvitationCodes = append(f.deletedInvitationCodes, code)
}

func newTestStore(t *testing.T) *sqlite.Provider {
	t.Helper()

	dbPath := filepath.Join(t.TempDir(), "hubcenter-test.db")
	provider, err := sqlite.NewProvider(sqlite.Config{
		DSN:               dbPath,
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  4,
		MaxReadIdleConns:  2,
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}
	if err := sqlite.RunMigrations(provider.Write); err != nil {
		t.Fatalf("run migrations: %v", err)
	}

	t.Cleanup(func() {
		_ = provider.Close()
	})

	return provider
}

func TestUpdateHubRegistrationPolicyRejectsSelfHostedPublicFallback(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_policy_self_hosted", OwnerEmail: "owner@example.com", Name: "Enterprise Hub", BaseURL: "https://enterprise.example.com", Visibility: "shared", EnrollmentMode: "open", Status: "online", HubSecretHash: "secret", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	publicFallback := true
	_, err := svc.UpdateHubRegistrationPolicy(ctx, hub.ID, UpdateHubRegistrationPolicyRequest{HubOrigin: "self_hosted", DefaultSignupScope: "domain_restricted", Tenant: UpdateTenantRegistrationPolicyRequest{TenantID: "default", SignupScope: "public", IsPublicFallback: &publicFallback}})
	if err == nil || !errors.Is(err, ErrInvalidRegistrationPolicy) {
		t.Fatalf("expected ErrInvalidRegistrationPolicy, got %v", err)
	}
}

func TestUpdateHubRegistrationPolicyRejectsPublicHubDefault(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_policy_public_default", OwnerEmail: "owner@example.com", Name: "Enterprise Hub", BaseURL: "https://enterprise-public-default.example.com", Status: "online", HubSecretHash: "secret", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	cfg, err := svc.UpdateHubRegistrationPolicy(ctx, hub.ID, UpdateHubRegistrationPolicyRequest{HubOrigin: "self_hosted", DefaultSignupScope: "public"})
	if err == nil || !errors.Is(err, ErrInvalidRegistrationPolicy) {
		t.Fatalf("expected ErrInvalidRegistrationPolicy, got cfg=%+v err=%v", cfg, err)
	}
}

func TestUpdateHubRegistrationPolicyAllowsOfficialDefaultTenantPublicFallback(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_policy_official_default_tenant", OwnerEmail: "owner@example.com", Name: "Official Hub", BaseURL: "https://official-default.example.com", Status: "online", HubSecretHash: "secret", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	publicFallback := true
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	cfg, err := svc.UpdateHubRegistrationPolicy(ctx, hub.ID, UpdateHubRegistrationPolicyRequest{HubOrigin: "official", DefaultSignupScope: "domain_restricted", Tenant: UpdateTenantRegistrationPolicyRequest{SignupScope: "public", IsPublicFallback: &publicFallback}})
	if err != nil {
		t.Fatalf("update policy: %v", err)
	}
	if !cfg.Tenants[""].IsPublicFallback || cfg.Tenants[""].SignupScope != "public" {
		t.Fatalf("expected default tenant public fallback, got %+v", cfg.Tenants[""])
	}
	storedHub, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil {
		t.Fatalf("get stored hub: %v", err)
	}
	if storedHub == nil || storedHub.HubOrigin != "official" || storedHub.DefaultSignupScope != "domain_restricted" {
		t.Fatalf("expected hub registration policy fields to sync, got %+v", storedHub)
	}
	var storedState store.HubRegistrationPolicyState
	if err := json.Unmarshal([]byte(storedHub.RegistrationPolicyJSON), &storedState); err != nil {
		t.Fatalf("decode registration policy json: %v", err)
	}
	if !storedState.Tenants[""].IsPublicFallback {
		t.Fatalf("expected stored default tenant fallback, got %+v", storedState.Tenants[""])
	}
}

func TestUpdateHubRegistrationPolicyRejectsOriginChangeWithExistingPublicFallback(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_policy_origin_change", OwnerEmail: "owner@example.com", Name: "Official Hub", BaseURL: "https://official.example.com", Status: "online", HubSecretHash: "secret", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	publicFallback := true
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	if _, err := svc.UpdateHubRegistrationPolicy(ctx, hub.ID, UpdateHubRegistrationPolicyRequest{HubOrigin: "official", DefaultSignupScope: "domain_restricted", Tenant: UpdateTenantRegistrationPolicyRequest{TenantID: "public", SignupScope: "public", IsPublicFallback: &publicFallback}}); err != nil {
		t.Fatalf("seed public fallback: %v", err)
	}
	cfg, err := svc.UpdateHubRegistrationPolicy(ctx, hub.ID, UpdateHubRegistrationPolicyRequest{HubOrigin: "self_hosted"})
	if err == nil || !errors.Is(err, ErrInvalidRegistrationPolicy) {
		t.Fatalf("changing a public fallback hub to self-hosted must fail, got cfg=%+v err=%v", cfg, err)
	}
}

func TestUpdateHubRegistrationPolicyPersistsInviteDisabled(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_policy_invites", OwnerEmail: "owner@example.com", Name: "Invite Hub", BaseURL: "https://invite.example.com", Status: "online", HubSecretHash: "secret", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	inviteEnabled := false
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	cfg, err := svc.UpdateHubRegistrationPolicy(ctx, hub.ID, UpdateHubRegistrationPolicyRequest{HubOrigin: "self_hosted", DefaultSignupScope: "invite_only", Tenant: UpdateTenantRegistrationPolicyRequest{TenantID: "tenant_a", SignupScope: "invite_only", InviteEnabled: &inviteEnabled}})
	if err != nil {
		t.Fatalf("update policy: %v", err)
	}
	if cfg.Tenants["tenant_a"].InviteEnabled {
		t.Fatalf("invite_enabled should remain false: %+v", cfg.Tenants["tenant_a"])
	}
}

func TestHubRegistrationPoliciesDefaultMissingInviteEnabledToTrue(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	if err := st.System.Set(ctx, systemKeyHubRegistrationPolicies, `{"hubs":{"hub_policy_missing_invite":{"hub_origin":"self_hosted","default_signup_scope":"invite_only","tenants":{"tenant_a":{"tenant_id":"tenant_a","signup_scope":"invite_only","status":"active"}}}}}`); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	policies, err := svc.HubRegistrationPolicies(ctx)
	if err != nil {
		t.Fatalf("load policies: %v", err)
	}
	if !policies["hub_policy_missing_invite"].Tenants["tenant_a"].InviteEnabled {
		t.Fatalf("missing invite_enabled should default to true: %+v", policies["hub_policy_missing_invite"].Tenants["tenant_a"])
	}
}

func TestHubRegistrationPoliciesPreservesTenantMapKeyWhenTenantIDMissing(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	if err := st.System.Set(ctx, systemKeyHubRegistrationPolicies, `{"hubs":{"hub_policy_key_only":{"hub_origin":"self_hosted","default_signup_scope":"invite_only","tenants":{"tenant_key_only":{"signup_scope":"invite_only","status":"active"}}}}}`); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")

	policies, err := svc.HubRegistrationPolicies(ctx)
	if err != nil {
		t.Fatalf("load policies: %v", err)
	}
	policy := policies["hub_policy_key_only"].Tenants["tenant_key_only"]
	if policy.TenantID != "tenant_key_only" || policy.SignupScope != "invite_only" {
		t.Fatalf("tenant map key should be preserved when tenant_id is missing, got %+v", policies["hub_policy_key_only"].Tenants)
	}
	if _, ok := policies["hub_policy_key_only"].Tenants[""]; ok {
		t.Fatalf("key-only tenant should not collapse into default tenant, got %+v", policies["hub_policy_key_only"].Tenants)
	}
}

func TestHubRegistrationPoliciesDefaultTenantSignupScopeToInherit(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	if err := st.System.Set(ctx, systemKeyHubRegistrationPolicies, `{"hubs":{"hub_policy_tenant_inherit":{"hub_origin":"official","default_signup_scope":"public","tenants":{"public":{"tenant_id":"public","is_public_fallback":true,"status":"active"}}}}}`); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")

	policies, err := svc.HubRegistrationPolicies(ctx)
	if err != nil {
		t.Fatalf("load policies: %v", err)
	}
	policy := policies["hub_policy_tenant_inherit"].Tenants["public"]
	if policy.SignupScope != "public" || !policy.IsPublicFallback {
		t.Fatalf("legacy public default should migrate only its explicit fallback tenant, got %+v", policy)
	}
	if err := validateRegistrationPolicyStore(hubRegistrationPolicyStore{Hubs: policies}); err != nil {
		t.Fatalf("migrated public fallback should remain valid: %v", err)
	}
}

func TestHubRegistrationPoliciesRejectHubDefaultInheritAsPublicFallback(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	if err := st.System.Set(ctx, systemKeyHubRegistrationPolicies, `{"hubs":{"hub_policy_default_inherit":{"hub_origin":"official","default_signup_scope":"inherit","tenants":{"public":{"tenant_id":"public","signup_scope":"inherit","is_public_fallback":true,"status":"active"}}}}}`); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")

	policies, err := svc.HubRegistrationPolicies(ctx)
	if err != nil {
		t.Fatalf("load policies: %v", err)
	}
	cfg := policies["hub_policy_default_inherit"]
	if cfg.DefaultSignupScope != "domain_restricted" || cfg.Tenants["public"].SignupScope != "inherit" {
		t.Fatalf("hub default should normalize invalid inherit while tenant remains inherit, got %+v", cfg)
	}
	if err := validateRegistrationPolicyStore(hubRegistrationPolicyStore{Hubs: policies}); err != ErrInvalidRegistrationPolicy {
		t.Fatalf("inherited non-public fallback should remain invalid, got %v", err)
	}
}

func TestUpdateHubRegistrationPolicyIgnoresUnrelatedInvalidStoredPolicy(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_policy_target", OwnerEmail: "owner@example.com", Name: "Target Hub", BaseURL: "https://target.example.com", Status: "online", HubSecretHash: "secret", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	if err := st.System.Set(ctx, systemKeyHubRegistrationPolicies, `{"hubs":{"stale_invalid":{"hub_origin":"self_hosted","default_signup_scope":"public","tenants":{}}}}`); err != nil {
		t.Fatalf("seed stale policy: %v", err)
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")

	cfg, err := svc.UpdateHubRegistrationPolicy(ctx, hub.ID, UpdateHubRegistrationPolicyRequest{HubOrigin: "official", DefaultSignupScope: "domain_restricted"})
	if err != nil {
		t.Fatalf("update policy should ignore unrelated stale invalid policy: %v", err)
	}
	if cfg.HubOrigin != "official" || cfg.DefaultSignupScope != "domain_restricted" {
		t.Fatalf("unexpected updated policy: %+v", cfg)
	}
}

func TestUpdateHubRegistrationPolicyRejectsSecondPublicFallback(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	for _, hub := range []*store.HubInstance{
		{ID: "hub_policy_fallback_a", OwnerEmail: "owner-a@example.com", Name: "Fallback A", BaseURL: "https://fallback-a.example.com", Status: "online", HubSecretHash: "secret-a", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_policy_fallback_b", OwnerEmail: "owner-b@example.com", Name: "Fallback B", BaseURL: "https://fallback-b.example.com", Status: "online", HubSecretHash: "secret-b", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.System.Set(ctx, systemKeyHubRegistrationPolicies, `{"hubs":{"hub_policy_fallback_a":{"hub_origin":"official","default_signup_scope":"public","tenants":{"public":{"tenant_id":"public","signup_scope":"public","is_public_fallback":true,"status":"active"}}}}}`); err != nil {
		t.Fatalf("seed public fallback: %v", err)
	}
	publicFallback := true
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")

	_, err := svc.UpdateHubRegistrationPolicy(ctx, "hub_policy_fallback_b", UpdateHubRegistrationPolicyRequest{HubOrigin: "official", DefaultSignupScope: "public", Tenant: UpdateTenantRegistrationPolicyRequest{TenantID: "public-b", SignupScope: "public", IsPublicFallback: &publicFallback}})
	if err == nil || !errors.Is(err, ErrInvalidRegistrationPolicy) {
		t.Fatalf("expected ErrInvalidRegistrationPolicy for second public fallback, got %v", err)
	}
}

func TestUpdateHubRegistrationPolicyRejectsSecondPublicFallbackInSameHub(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_policy_same_hub_fallback", OwnerEmail: "owner@example.com", Name: "Fallback Hub", BaseURL: "https://fallback.example.com", Status: "online", HubSecretHash: "secret", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	publicFallback := true
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	if _, err := svc.UpdateHubRegistrationPolicy(ctx, hub.ID, UpdateHubRegistrationPolicyRequest{HubOrigin: "official", Tenant: UpdateTenantRegistrationPolicyRequest{TenantID: "fallback_a", SignupScope: "public", IsPublicFallback: &publicFallback}}); err != nil {
		t.Fatalf("create first fallback: %v", err)
	}
	if _, err := svc.UpdateHubRegistrationPolicy(ctx, hub.ID, UpdateHubRegistrationPolicyRequest{Tenant: UpdateTenantRegistrationPolicyRequest{TenantID: "fallback_b", SignupScope: "public", IsPublicFallback: &publicFallback}}); !errors.Is(err, ErrInvalidRegistrationPolicy) {
		t.Fatalf("expected same-hub second fallback to be rejected, got %v", err)
	}
	policies, err := svc.HubRegistrationPolicies(ctx)
	if err != nil {
		t.Fatalf("load policies: %v", err)
	}
	if count := publicFallbackCount(policies[hub.ID]); count != 1 {
		t.Fatalf("failed update must leave exactly one public fallback, got %d (%+v)", count, policies[hub.ID])
	}
}

func TestUpdateHubRegistrationPolicySerializesCompetingFallbackUpdates(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	for _, hub := range []*store.HubInstance{
		{ID: "hub_policy_race_a", OwnerEmail: "owner-a@example.com", Name: "Race A", BaseURL: "https://race-a.example.com", Status: "online", HubSecretHash: "secret-a", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_policy_race_b", OwnerEmail: "owner-b@example.com", Name: "Race B", BaseURL: "https://race-b.example.com", Status: "online", HubSecretHash: "secret-b", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	publicFallback := true
	type result struct{ err error }
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, hubID := range []string{"hub_policy_race_a", "hub_policy_race_b"} {
		go func(id string) {
			<-start
			_, err := svc.UpdateHubRegistrationPolicy(ctx, id, UpdateHubRegistrationPolicyRequest{HubOrigin: "official", Tenant: UpdateTenantRegistrationPolicyRequest{TenantID: "public", SignupScope: "public", IsPublicFallback: &publicFallback}})
			results <- result{err: err}
		}(hubID)
	}
	close(start)
	first, second := <-results, <-results
	successes := 0
	for _, item := range []result{first, second} {
		if item.err == nil {
			successes++
			continue
		}
		if !errors.Is(item.err, ErrInvalidRegistrationPolicy) {
			t.Fatalf("unexpected competing update error: %v", item.err)
		}
	}
	if successes != 1 {
		t.Fatalf("expected exactly one public fallback update to succeed, got %d", successes)
	}
	policies, err := svc.HubRegistrationPolicies(ctx)
	if err != nil {
		t.Fatalf("load policies: %v", err)
	}
	total := 0
	for _, cfg := range policies {
		total += publicFallbackCount(cfg)
	}
	if total != 1 {
		t.Fatalf("expected exactly one persisted public fallback, got %d", total)
	}
}

func TestUpdateHubRegistrationPolicyIgnoresDeletedHubPublicFallback(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_policy_live_fallback", OwnerEmail: "owner-live@example.com", Name: "Live Fallback", BaseURL: "https://live-fallback.example.com", Status: "online", HubSecretHash: "secret-live", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	if err := st.System.Set(ctx, systemKeyHubRegistrationPolicies, `{"hubs":{"deleted_fallback":{"hub_origin":"official","default_signup_scope":"public","tenants":{"public":{"tenant_id":"public","signup_scope":"public","is_public_fallback":true,"status":"active"}}}}}`); err != nil {
		t.Fatalf("seed deleted hub fallback policy: %v", err)
	}
	publicFallback := true
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")

	cfg, err := svc.UpdateHubRegistrationPolicy(ctx, hub.ID, UpdateHubRegistrationPolicyRequest{HubOrigin: "official", DefaultSignupScope: "public", Tenant: UpdateTenantRegistrationPolicyRequest{TenantID: "tenant_default", SignupScope: "inherit", IsPublicFallback: &publicFallback}})
	if err != nil {
		t.Fatalf("deleted hub fallback should not block live fallback: %v", err)
	}
	if !cfg.Tenants[""].IsPublicFallback {
		t.Fatalf("expected default tenant public fallback, cfg=%+v", cfg)
	}
	raw, err := st.System.Get(ctx, systemKeyHubRegistrationPolicies)
	if err != nil {
		t.Fatalf("load policy store: %v", err)
	}
	if strings.Contains(raw, "deleted_fallback") {
		t.Fatalf("deleted hub policy should be pruned, raw=%s", raw)
	}
}

func TestValidateRegistrationPolicyStoreCanonicalizesLegacySelfHostedPublicDefault(t *testing.T) {
	state := hubRegistrationPolicyStore{Hubs: map[string]HubRegistrationPolicyConfig{
		"legacy_public_default": {
			HubOrigin:          "self_hosted",
			DefaultSignupScope: "public",
			Tenants: map[string]store.HubTenantRegistrationPolicy{
				"": {SignupScope: "inherit", IsPublicFallback: true, Status: "active"},
			},
		},
	}}
	if err := validateRegistrationPolicyStore(state); err != nil {
		t.Fatalf("legacy self-hosted public default should canonicalize before validation: %v", err)
	}
}

func TestSyncHubUserLinkReplacesPreviousUserBinding(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	hubA := &store.HubInstance{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now}
	hubB := &store.HubInstance{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{hubA, hubB} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkID(hubA.ID, "user@example.com"), HubID: hubA.ID, Email: "user@example.com", IsDefault: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed user link: %v", err)
	}

	if err := svc.SyncHubUserLink(ctx, hubB.ID, "secret-b", "user@example.com", true, false); err != nil {
		t.Fatalf("SyncHubUserLink: %v", err)
	}
	items, err := st.HubUserLinks.ListByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	if len(items) != 1 || items[0].HubID != hubB.ID {
		t.Fatalf("expected only hub_b binding, got %+v", items)
	}
}

func TestSyncHubUserLinkReplaceAllForPhoneKeepsEmailRoutes(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetRouteSnapshotRefresher(entrySvc)
	ctx := context.Background()
	now := time.Now()

	hubA := &store.HubInstance{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now}
	hubB := &store.HubInstance{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{hubA, hubB} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	for _, link := range []*store.HubUserLink{
		{ID: primaryUserLinkIDForTenant(hubA.ID, "tenant_old", "phone:19900001111"), HubID: hubA.ID, TenantID: "tenant_old", Email: "phone:19900001111", CreatedAt: now, UpdatedAt: now},
		{ID: primaryUserLinkIDForTenant(hubA.ID, "tenant_email", "buyer@example.com"), HubID: hubA.ID, TenantID: "tenant_email", Email: "buyer@example.com", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed link %s: %v", link.ID, err)
		}
	}

	if err := svc.SyncHubUserLink(ctx, hubB.ID, "secret-b", "phone:19900001111", false, true, "tenant_new"); err != nil {
		t.Fatalf("SyncHubUserLink phone replace all: %v", err)
	}
	phoneLinks, err := st.HubUserLinks.ListByEmail(ctx, "phone:19900001111")
	if err != nil {
		t.Fatalf("ListByEmail phone: %v", err)
	}
	if len(phoneLinks) != 1 || phoneLinks[0].HubID != hubB.ID || phoneLinks[0].TenantID != "tenant_new" {
		t.Fatalf("expected phone route to move to hub_b tenant_new only, got %+v", phoneLinks)
	}
	emailLinks, err := st.HubUserLinks.ListByEmail(ctx, "buyer@example.com")
	if err != nil {
		t.Fatalf("ListByEmail email: %v", err)
	}
	if len(emailLinks) != 1 || emailLinks[0].HubID != hubA.ID || emailLinks[0].TenantID != "tenant_email" {
		t.Fatalf("expected unrelated email route to stay on hub_a, got %+v", emailLinks)
	}
	resolved, err := entrySvc.ResolveByEmail(ctx, "phone:19900001111")
	if err != nil {
		t.Fatalf("ResolveByEmail phone: %v", err)
	}
	if resolved.Mode != "single" || len(resolved.Hubs) != 1 || resolved.Hubs[0].HubID != hubB.ID || resolved.Hubs[0].TenantID != "tenant_new" {
		t.Fatalf("phone user link must retain its historical registration target, got %+v", resolved)
	}
}

func TestSyncHubUserLinkIsTenantScoped(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	routes := &countingHubDomainRouteRepo{HubDomainRouteRepository: st.HubDomainRoutes}
	svc := NewService(st.Hubs, st.HubUserLinks, routes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	hubA := &store.HubInstance{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now}
	hubB := &store.HubInstance{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{hubA, hubB} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkIDForTenant(hubA.ID, "tenant_a", "user@example.com"), HubID: hubA.ID, TenantID: "tenant_a", Email: "user@example.com", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed tenant a link: %v", err)
	}

	if err := svc.SyncHubUserLink(ctx, hubB.ID, "secret-b", "user@example.com", true, false, "tenant_b"); err != nil {
		t.Fatalf("SyncHubUserLink tenant b: %v", err)
	}
	items, err := st.HubUserLinks.ListByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected tenant-scoped bindings to coexist, got %+v", items)
	}
	byTenant := map[string]string{}
	for _, item := range items {
		byTenant[item.TenantID] = item.HubID
	}
	if byTenant["tenant_a"] != hubA.ID || byTenant["tenant_b"] != hubB.ID {
		t.Fatalf("unexpected bindings by tenant: %+v", byTenant)
	}
}

func TestDeleteHubUserLinkIsTenantScoped(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	routes := &countingHubDomainRouteRepo{HubDomainRouteRepository: st.HubDomainRoutes}
	svc := NewService(st.Hubs, st.HubUserLinks, routes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	hubA := &store.HubInstance{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now}
	hubB := &store.HubInstance{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{hubA, hubB} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	links := []*store.HubUserLink{
		{ID: primaryUserLinkIDForTenant(hubA.ID, "tenant_a", "user@example.com"), HubID: hubA.ID, TenantID: "tenant_a", Email: "user@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: primaryUserLinkIDForTenant(hubA.ID, "tenant_b", "user@example.com"), HubID: hubA.ID, TenantID: "tenant_b", Email: "user@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: primaryUserLinkIDForTenant(hubB.ID, "tenant_a", "user@example.com"), HubID: hubB.ID, TenantID: "tenant_a", Email: "user@example.com", CreatedAt: now, UpdatedAt: now},
	}
	for _, link := range links {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed link %s: %v", link.ID, err)
		}
	}

	if err := svc.DeleteHubUserLink(ctx, hubA.ID, "secret-a", "USER@example.com", "tenant_a"); err != nil {
		t.Fatalf("DeleteHubUserLink: %v", err)
	}
	items, err := st.HubUserLinks.ListByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected only matching hub+tenant link removed, got %+v", items)
	}
	for _, item := range items {
		if item.HubID == hubA.ID && item.TenantID == "tenant_a" {
			t.Fatalf("deleted link still present: %+v", item)
		}
	}
}

func TestSyncHubUserLinkSkipsDomainOwnedByAnotherHub(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	routes := &countingHubDomainRouteRepo{HubDomainRouteRepository: st.HubDomainRoutes}
	svc := NewService(st.Hubs, st.HubUserLinks, routes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hubA := &store.HubInstance{ID: "hub_mypapers", OwnerEmail: "owner-a@example.com", Name: "Hub Mypapers", BaseURL: "https://hub.mypapers.top", Status: "online", HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now}
	hubB := &store.HubInstance{ID: "hub_maclaw", OwnerEmail: "owner-b@example.com", Name: "Hub Maclaw", BaseURL: "https://hub.maclaw.top", Status: "online", HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{hubA, hubB} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: adminDomainRouteID("qianxin.com"), HubID: hubB.ID, Domain: "qianxin.com", Enabled: true, Priority: 0, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed domain route: %v", err)
	}

	if err := svc.SyncHubUserLink(ctx, hubA.ID, "secret-a", "user@qianxin.com", false, false); err != nil {
		t.Fatalf("SyncHubUserLink: %v", err)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "user@qianxin.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	if len(links) != 0 {
		t.Fatalf("domain-owned user route should not be synced to wrong hub, got %+v", links)
	}
	if routes.ListAllCalls() != 0 || routes.ListEnabledDomainCalls() != 1 {
		t.Fatalf("route lookup calls = ListAll:%d ListEnabledByDomain:%d, want 0/1", routes.ListAllCalls(), routes.ListEnabledDomainCalls())
	}
	if err := svc.SyncHubUserLink(ctx, hubA.ID, "secret-a", "user@other.example", false, false); err != nil {
		t.Fatalf("SyncHubUserLink scattered: %v", err)
	}
	links, err = st.HubUserLinks.ListByEmail(ctx, "user@other.example")
	if err != nil || len(links) != 1 || links[0].HubID != hubA.ID {
		t.Fatalf("scattered user should still sync to current hub, links=%+v err=%v", links, err)
	}
}

func TestSyncHubUserLinkIgnoresDomainRouteToDisabledHub(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	linkRepo := &countingHubUserLinkRepo{HubUserLinkRepository: st.HubUserLinks}
	svc := NewService(st.Hubs, linkRepo, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	current := &store.HubInstance{ID: "hub_current", OwnerEmail: "owner-current@example.com", Name: "Current", BaseURL: "https://current.example.com", Status: "online", HubSecretHash: hashToken("secret-current"), CreatedAt: now, UpdatedAt: now}
	disabled := &store.HubInstance{ID: "hub_disabled", OwnerEmail: "owner-disabled@example.com", Name: "Disabled", BaseURL: "https://disabled.example.com", Status: "disabled", IsDisabled: true, HubSecretHash: hashToken("secret-disabled"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{current, disabled} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: adminDomainRouteID("disabled-domain.example"), HubID: disabled.ID, Domain: "disabled-domain.example", Enabled: true, Priority: 0, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed disabled domain route: %v", err)
	}

	if err := svc.SyncHubUserLink(ctx, current.ID, "secret-current", "user@disabled-domain.example", false, false); err != nil {
		t.Fatalf("SyncHubUserLink: %v", err)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "user@disabled-domain.example")
	if err != nil || len(links) != 1 || links[0].HubID != current.ID {
		t.Fatalf("disabled target route should not block current hub sync, links=%+v err=%v", links, err)
	}
}

func TestSyncHubUserLinkTenantDomainRouteOverridesGlobalDomainRoute(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	globalHub := &store.HubInstance{ID: "hub_global", OwnerEmail: "owner-global@example.com", Name: "A Global", BaseURL: "https://global.example.com", Status: "online", HubSecretHash: hashToken("secret-global"), CreatedAt: now, UpdatedAt: now}
	tenantHub := &store.HubInstance{ID: "hub_tenant", OwnerEmail: "owner-tenant@example.com", Name: "Z Tenant", BaseURL: "https://tenant.example.com", Status: "online", HubSecretHash: hashToken("secret-tenant"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{globalHub, tenantHub} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: "global-qianxin", HubID: globalHub.ID, Domain: "qianxin.com", Enabled: true, Priority: 0, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed global route: %v", err)
	}
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: "tenant-qianxin", HubID: tenantHub.ID, TenantID: "tenant_qianxin", Domain: "qianxin.com", Enabled: true, Priority: 100, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed tenant route: %v", err)
	}

	if err := svc.SyncHubUserLink(ctx, globalHub.ID, "secret-global", "user@qianxin.com", true, false, "tenant_qianxin"); err != nil {
		t.Fatalf("SyncHubUserLink global tenant_qianxin: %v", err)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "user@qianxin.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	if len(links) != 0 {
		t.Fatalf("tenant-owned domain should not sync to global route hub, got %+v", links)
	}

	if err := svc.SyncHubUserLink(ctx, tenantHub.ID, "secret-tenant", "user@qianxin.com", true, false, "tenant_qianxin"); err != nil {
		t.Fatalf("SyncHubUserLink tenant owner: %v", err)
	}
	links, err = st.HubUserLinks.ListByEmail(ctx, "user@qianxin.com")
	if err != nil || len(links) != 1 || links[0].HubID != tenantHub.ID || links[0].TenantID != "tenant_qianxin" {
		t.Fatalf("tenant-owned domain should sync to tenant hub, links=%+v err=%v", links, err)
	}

	if err := svc.SyncHubUserLink(ctx, globalHub.ID, "secret-global", "other@qianxin.com", true, false, "tenant_other"); err != nil {
		t.Fatalf("SyncHubUserLink other tenant: %v", err)
	}
	links, err = st.HubUserLinks.ListByEmail(ctx, "other@qianxin.com")
	if err != nil || len(links) != 1 || links[0].HubID != globalHub.ID || links[0].TenantID != "tenant_other" {
		t.Fatalf("other tenant should use global route, links=%+v err=%v", links, err)
	}
}

func TestHeartbeatInventoryRemovesDomainOwnedRouteFromWrongHub(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	sync := &fakeSyncRecorder{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetSyncRecorder(sync)
	ctx := context.Background()
	now := time.Now()
	hubA := &store.HubInstance{ID: "hub_mypapers", OwnerEmail: "owner-a@example.com", Name: "Hub Mypapers", BaseURL: "https://hub.mypapers.top", Status: "online", HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now}
	hubB := &store.HubInstance{ID: "hub_maclaw", OwnerEmail: "owner-b@example.com", Name: "Hub Maclaw", BaseURL: "https://hub.maclaw.top", Status: "online", HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{hubA, hubB} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	wrongLink := &store.HubUserLink{ID: primaryUserLinkIDForTenant(hubA.ID, "", "user@qianxin.com"), HubID: hubA.ID, Email: "user@qianxin.com", CreatedAt: now, UpdatedAt: now}
	if err := st.HubUserLinks.Upsert(ctx, wrongLink); err != nil {
		t.Fatalf("seed wrong link: %v", err)
	}
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: adminDomainRouteID("qianxin.com"), HubID: hubB.ID, Domain: "qianxin.com", Enabled: true, Priority: 0, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed domain route: %v", err)
	}

	if err := svc.syncHubTenantUserEmailInventory(ctx, hubA.ID, map[string][]string{"": []string{"user@qianxin.com", "scattered@example.com"}}, now); err != nil {
		t.Fatalf("syncHubTenantUserEmailInventory: %v", err)
	}
	qianxinLinks, err := st.HubUserLinks.ListByEmail(ctx, "user@qianxin.com")
	if err != nil || len(qianxinLinks) != 0 {
		t.Fatalf("wrong qianxin route should be removed, links=%+v err=%v", qianxinLinks, err)
	}
	if len(sync.deletedHubLinks) != 1 || sync.deletedHubLinks[0] != wrongLink.ID {
		t.Fatalf("expected HA delete for wrong link, got %+v", sync.deletedHubLinks)
	}
	scatteredLinks, err := st.HubUserLinks.ListByEmail(ctx, "scattered@example.com")
	if err != nil || len(scatteredLinks) != 1 || scatteredLinks[0].HubID != hubA.ID {
		t.Fatalf("scattered route should remain on current hub, links=%+v err=%v", scatteredLinks, err)
	}
}

func TestSyncHubTenantUserEmailInventoryChecksDomainRoutesOnce(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	routes := &countingHubDomainRouteRepo{HubDomainRouteRepository: st.HubDomainRoutes}
	links := &countingHubUserLinkRepo{HubUserLinkRepository: st.HubUserLinks}
	svc := NewService(st.Hubs, links, routes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_cached_routes", OwnerEmail: "owner@example.com", Name: "Cached Routes", BaseURL: "https://hub.example.com", Visibility: "shared", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: adminDomainRouteID("example.com"), HubID: hub.ID, Domain: "example.com", Enabled: true, Priority: 0, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed domain route: %v", err)
	}
	emails := make([]string, 25)
	for i := range emails {
		emails[i] = fmt.Sprintf("user-%02d@example.com", i)
	}

	if err := svc.syncHubTenantUserEmailInventory(ctx, hub.ID, map[string][]string{"": emails}, now); err != nil {
		t.Fatalf("syncHubTenantUserEmailInventory: %v", err)
	}
	if got := routes.ListAllCalls(); got != 1 {
		t.Fatalf("domain route ListAll calls = %d, want 1", got)
	}
	listAll, listByHub := links.Calls()
	if listAll != 0 || listByHub != 1 {
		t.Fatalf("link repo calls = ListAll:%d ListByHubID:%d, want 0/1", listAll, listByHub)
	}
}

func TestHubUserLinkSyncNormalizesDefaultTenant(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_default", OwnerEmail: "owner@example.com", Name: "Hub", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}

	if err := svc.SyncHubUserLink(ctx, hub.ID, "secret", "user@example.com", true, false, "tenant_default"); err != nil {
		t.Fatalf("SyncHubUserLink: %v", err)
	}
	items, err := st.HubUserLinks.ListByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	if len(items) != 1 || items[0].TenantID != "" || !items[0].IsDefault {
		t.Fatalf("default tenant link = %+v, want empty tenant default link", items)
	}

	if err := svc.DeleteHubUserLink(ctx, hub.ID, "secret", "user@example.com", "tenant_default"); err != nil {
		t.Fatalf("DeleteHubUserLink: %v", err)
	}
	items, err = st.HubUserLinks.ListByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ListByEmail after delete: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("default tenant link should be deleted, got %+v", items)
	}
}

func TestSyncHubUserLinkTenantAdminRouteOnlySuppressesSameTenant(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	hubA := &store.HubInstance{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now}
	hubB := &store.HubInstance{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{hubA, hubB} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: adminUserLinkIDForTenant("tenant_a", "same@example.com"), HubID: hubA.ID, TenantID: "tenant_a", Email: "same@example.com", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed tenant admin link: %v", err)
	}

	if err := svc.SyncHubUserLink(ctx, hubB.ID, "secret-b", "same@example.com", true, false, "tenant_b"); err != nil {
		t.Fatalf("SyncHubUserLink tenant_b: %v", err)
	}
	items, err := st.HubUserLinks.ListByEmail(ctx, "same@example.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	byTenant := map[string]string{}
	for _, item := range items {
		byTenant[item.TenantID] = item.HubID
	}
	if byTenant["tenant_a"] != hubA.ID || byTenant["tenant_b"] != hubB.ID {
		t.Fatalf("tenant_a admin link should not suppress tenant_b sync, got %+v", items)
	}

	if err := svc.SyncHubUserLink(ctx, hubB.ID, "secret-b", "same@example.com", true, false, "tenant_a"); err != nil {
		t.Fatalf("SyncHubUserLink tenant_a: %v", err)
	}
	items, err = st.HubUserLinks.ListByEmail(ctx, "same@example.com")
	if err != nil {
		t.Fatalf("ListByEmail after tenant_a sync: %v", err)
	}
	byTenant = map[string]string{}
	for _, item := range items {
		byTenant[item.TenantID] = item.HubID
	}
	if byTenant["tenant_a"] != hubA.ID || byTenant["tenant_b"] != hubB.ID || len(items) != 2 {
		t.Fatalf("same-tenant admin link should suppress tenant_a user sync only, got %+v", items)
	}
}

func TestHeartbeatTenantInventoryAdminRouteOnlySuppressesSameTenant(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_inventory", OwnerEmail: "owner@example.com", Name: "Inventory Hub", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: adminUserLinkIDForTenant("tenant_a", "same@example.com"), HubID: hub.ID, TenantID: "tenant_a", Email: "same@example.com", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed tenant admin link: %v", err)
	}

	caps := map[string]any{
		"tenant_user_emails": map[string]any{
			"tenant_a": []any{"same@example.com"},
			"tenant_b": []any{"same@example.com"},
		},
	}
	if err := svc.syncHubTenantUserEmailInventory(ctx, hub.ID, tenantUserEmailCapabilityMap(caps), now); err != nil {
		t.Fatalf("sync tenant inventory: %v", err)
	}
	items, err := st.HubUserLinks.ListByEmail(ctx, "same@example.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	byTenant := map[string]string{}
	for _, item := range items {
		byTenant[item.TenantID] = item.ID
	}
	if byTenant["tenant_a"] != adminUserLinkIDForTenant("tenant_a", "same@example.com") {
		t.Fatalf("tenant_a admin link should remain authoritative, got %+v", items)
	}
	if byTenant["tenant_b"] != primaryUserLinkIDForTenant(hub.ID, "tenant_b", "same@example.com") {
		t.Fatalf("tenant_a admin link should not suppress tenant_b inventory, got %+v", items)
	}
}

func TestHeartbeatSeparatesTenantAdminInventoryFromNormalUserRoutes(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_tenant_admin_inventory", OwnerEmail: "owner@example.com", Name: "Tenant Admin Inventory", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}

	if err := svc.HeartbeatHubWithSecret(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{
		BaseURL:        hub.BaseURL,
		Visibility:     "private",
		EnrollmentMode: "open",
		Capabilities: map[string]any{
			"tenant_admin_emails": map[string]any{
				"tenant_acme": []any{"Admin@Acme.Example"},
			},
		},
	}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}

	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	ok, err := entrySvc.EmailHasHubTenantLink(ctx, "admin@acme.example", hub.ID, "tenant_acme")
	if err != nil {
		t.Fatalf("EmailHasHubTenantLink: %v", err)
	}
	if ok {
		t.Fatal("tenant admin inventory must not satisfy a normal-user tenant link check")
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "admin@acme.example")
	if err != nil || len(links) != 1 || !isHubTenantAdminLink(links[0]) {
		t.Fatalf("expected dedicated Hub tenant admin link, got %+v err=%v", links, err)
	}
	if err := entrySvc.Rebuild(ctx); err != nil {
		t.Fatalf("rebuild entry snapshot: %v", err)
	}
	resolved, err := entrySvc.ResolveByEmail(ctx, "admin@acme.example")
	if err != nil {
		t.Fatalf("resolve normal user route: %v", err)
	}
	if resolved.Mode != "none" {
		t.Fatalf("Hub tenant admin inventory must not route normal onboarding, got %+v", resolved)
	}
}

func TestSyncHubTenantAdminLinkKeepsAdminDistinctAndReplacesOldEmail(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_direct_admin_sync", OwnerEmail: "owner@example.com", Name: "Direct Admin Sync", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	if err := svc.SyncHubTenantAdminLink(ctx, hub.ID, "secret", "new@example.com", "tenant_acme", "old@example.com"); err != nil {
		t.Fatalf("sync tenant admin: %v", err)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "new@example.com")
	if err != nil || len(links) != 1 || !isHubTenantAdminLink(links[0]) || links[0].TenantID != "tenant_acme" {
		t.Fatalf("new administrator inventory = %+v err=%v", links, err)
	}
	oldLinks, err := st.HubUserLinks.ListByEmail(ctx, "old@example.com")
	if err != nil || len(oldLinks) != 0 {
		t.Fatalf("old administrator inventory should be removed, links=%+v err=%v", oldLinks, err)
	}
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	ok, err := entrySvc.EmailHasHubTenantAdministratorLink(ctx, "new@example.com", hub.ID, "tenant_acme")
	if err != nil || !ok {
		t.Fatalf("administrator lookup = %v, %v", ok, err)
	}
	userRoute, err := entrySvc.EmailHasHubTenantLink(ctx, "new@example.com", hub.ID, "tenant_acme")
	if err != nil || userRoute {
		t.Fatalf("administrator must not create normal-user route, route=%v err=%v", userRoute, err)
	}
}

func TestTenantAdminInventoryRevisionRejectsStaleHeartbeat(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_admin_revision", OwnerEmail: "owner@example.com", Name: "Admin Revision", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	newRevision := now.Add(2 * time.Minute).UTC().Format(time.RFC3339Nano)
	if err := svc.SyncHubTenantAdminLink(ctx, hub.ID, "secret", "new@example.com", "tenant_acme", "old@example.com", newRevision); err != nil {
		t.Fatalf("direct admin sync: %v", err)
	}
	staleRevision := now.Add(time.Minute).UTC().Format(time.RFC3339Nano)
	if err := svc.HeartbeatHubWithSecret(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{Capabilities: map[string]any{
		"tenant_user_emails":              map[string]any{"tenant_acme": []any{}},
		"tenant_admin_emails":             map[string]any{"tenant_acme": []any{"old@example.com"}},
		"tenant_admin_inventory_revision": staleRevision,
	}}); err != nil {
		t.Fatalf("stale heartbeat: %v", err)
	}
	newLinks, err := st.HubUserLinks.ListByEmail(ctx, "new@example.com")
	if err != nil || len(newLinks) != 1 || !isHubTenantAdminLink(newLinks[0]) {
		t.Fatalf("new administrator must survive stale heartbeat, links=%+v err=%v", newLinks, err)
	}
	oldLinks, err := st.HubUserLinks.ListByEmail(ctx, "old@example.com")
	if err != nil || len(oldLinks) != 0 {
		t.Fatalf("stale heartbeat must not restore superseded administrator, links=%+v err=%v", oldLinks, err)
	}
}

func TestHeartbeatUpgradesLegacyAdminUserInventoryRoute(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_upgrade_admin_inventory", OwnerEmail: "owner@example.com", Name: "Upgrade Admin Inventory", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	legacyID := primaryUserLinkIDForTenant(hub.ID, "tenant_acme", "admin@acme.example")
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: legacyID, HubID: hub.ID, TenantID: "tenant_acme", Email: "admin@acme.example", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed legacy user link: %v", err)
	}

	if err := svc.HeartbeatHubWithSecret(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{Capabilities: map[string]any{
		"tenant_user_emails":  map[string]any{"tenant_acme": []any{}},
		"tenant_admin_emails": map[string]any{"tenant_acme": []any{"admin@acme.example"}},
	}}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "admin@acme.example")
	if err != nil || len(links) != 1 || !isHubTenantAdminLink(links[0]) {
		t.Fatalf("legacy ordinary link should be upgraded to dedicated admin link, got %+v err=%v", links, err)
	}
}

func TestLegacyHeartbeatDoesNotClearHubTenantAdminInventory(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_legacy_admin_inventory", OwnerEmail: "owner@example.com", Name: "Legacy Admin Inventory", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	admin := &store.HubUserLink{ID: hubTenantAdminLinkIDForTenant(hub.ID, "tenant_acme", "admin@example.com"), HubID: hub.ID, TenantID: "tenant_acme", Email: "admin@example.com", CreatedAt: now, UpdatedAt: now}
	if err := st.HubUserLinks.Upsert(ctx, admin); err != nil {
		t.Fatalf("seed Hub admin inventory: %v", err)
	}
	// This models a Hub that has not yet been upgraded to publish the new
	// tenant_admin_emails capability.
	if err := svc.HeartbeatHubWithSecret(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{Capabilities: map[string]any{
		"tenant_user_emails": map[string]any{"tenant_acme": []any{}},
	}}); err != nil {
		t.Fatalf("legacy heartbeat: %v", err)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "admin@example.com")
	if err != nil || len(links) != 1 || !isHubTenantAdminLink(links[0]) {
		t.Fatalf("legacy heartbeat must not clear unknown admin inventory, got %+v err=%v", links, err)
	}
}

func TestAdvertisedEmptyTenantAdminInventoryClearsRemovedAdmins(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_empty_admin_inventory", OwnerEmail: "owner@example.com", Name: "Empty Admin Inventory", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	admin := &store.HubUserLink{ID: hubTenantAdminLinkIDForTenant(hub.ID, "tenant_acme", "admin@example.com"), HubID: hub.ID, TenantID: "tenant_acme", Email: "admin@example.com", CreatedAt: now, UpdatedAt: now}
	if err := st.HubUserLinks.Upsert(ctx, admin); err != nil {
		t.Fatalf("seed Hub admin inventory: %v", err)
	}
	if err := svc.HeartbeatHubWithSecret(ctx, hub.ID, "secret", nil, &HeartbeatHubUpdate{Capabilities: map[string]any{
		"tenant_user_emails":  map[string]any{"tenant_acme": []any{}},
		"tenant_admin_emails": map[string]any{},
	}}); err != nil {
		t.Fatalf("authoritative empty heartbeat: %v", err)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "admin@example.com")
	if err != nil || len(links) != 0 {
		t.Fatalf("advertised empty admin inventory must clear removed admins, got %+v err=%v", links, err)
	}
}

func TestSyncHubUserLinkPreservesHubTenantAdminInventory(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_preserve_admin_inventory", OwnerEmail: "owner@example.com", Name: "Preserve Admin Inventory", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	admin := &store.HubUserLink{ID: hubTenantAdminLinkIDForTenant(hub.ID, "tenant_acme", "admin@example.com"), HubID: hub.ID, TenantID: "tenant_acme", Email: "admin@example.com", CreatedAt: now, UpdatedAt: now}
	if err := st.HubUserLinks.Upsert(ctx, admin); err != nil {
		t.Fatalf("seed Hub admin inventory: %v", err)
	}
	if err := svc.SyncHubUserLink(ctx, hub.ID, "secret", "admin@example.com", false, false, "tenant_acme"); err != nil {
		t.Fatalf("normal user sync: %v", err)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "admin@example.com")
	if err != nil {
		t.Fatalf("list links: %v", err)
	}
	if len(links) != 2 {
		t.Fatalf("normal user sync must preserve Hub admin inventory, got %+v", links)
	}
	foundAdmin, foundUser := false, false
	for _, link := range links {
		foundAdmin = foundAdmin || isHubTenantAdminLink(link)
		foundUser = foundUser || link.ID == primaryUserLinkIDForTenant(hub.ID, "tenant_acme", "admin@example.com")
	}
	if !foundAdmin || !foundUser {
		t.Fatalf("expected distinct admin and user identities, got %+v", links)
	}
}

func TestUpdateDigitalEmployeeAuthorizationOnlyIncreasesAndRenews(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	hub := &store.HubInstance{ID: "hub_ve", OwnerEmail: "owner@example.com", Name: "Hub VE", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}

	enabled := true
	if _, err := svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "", Quota: 2, Years: 1, Enabled: &enabled}); err != ErrDigitalEmployeeTenantRequired {
		t.Fatalf("missing tenant error = %v, want ErrDigitalEmployeeTenantRequired", err)
	}
	defaultAuth, err := svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "tenant_default", Quota: 2, Years: 1, Enabled: &enabled})
	if err != nil {
		t.Fatalf("default tenant authorization update: %v", err)
	}
	if defaultAuth == nil || !defaultAuth.Active || defaultAuth.Quota != 2 {
		t.Fatalf("unexpected default tenant authorization: %+v", defaultAuth)
	}
	storedDefaultHub, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil {
		t.Fatalf("reload hub after default auth: %v", err)
	}
	if storedDefaultHub.DigitalEmployeeQuota != 2 || !storedDefaultHub.DigitalEmployeeAuthorizationEnabled || storedDefaultHub.DigitalEmployeeAuthorizationExpiresAt == nil {
		t.Fatalf("default tenant authorization should persist to hub-level columns: %+v", storedDefaultHub)
	}
	if _, err := svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "tenant_a", Quota: 0, Years: 1, Enabled: &enabled}); err != ErrDigitalEmployeeQuotaRequired {
		t.Fatalf("zero enabled quota error = %v, want ErrDigitalEmployeeQuotaRequired", err)
	}
	if _, err := svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "tenant_a", Quota: 3, Enabled: &enabled}); err != ErrDigitalEmployeeYearsRequired {
		t.Fatalf("missing years enabled error = %v, want ErrDigitalEmployeeYearsRequired", err)
	}
	if _, err := svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "tenant_a", Quota: 3}); err != ErrDigitalEmployeeYearsRequired {
		t.Fatalf("missing years implicit enabled error = %v, want ErrDigitalEmployeeYearsRequired", err)
	}

	auth, err := svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "tenant_a", Quota: 3, Years: 1, Enabled: &enabled})
	if err != nil {
		t.Fatalf("initial update: %v", err)
	}
	if auth == nil || !auth.Active || auth.Quota != 3 || auth.ExpiresAt == "" {
		t.Fatalf("unexpected active auth: %+v", auth)
	}
	storedHub, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil {
		t.Fatalf("reload hub after tenant auth: %v", err)
	}
	if storedHub.DigitalEmployeeQuota != 2 || !storedHub.DigitalEmployeeAuthorizationEnabled || storedHub.DigitalEmployeeAuthorizationExpiresAt == nil {
		t.Fatalf("tenant authorization must not mutate default hub-level authorization columns: %+v", storedHub)
	}
	firstExpiry := auth.ExpiresAt

	if _, err := svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "tenant_a", Quota: 2, Years: 1, Enabled: &enabled}); err != ErrDigitalEmployeeQuotaDecrease {
		t.Fatalf("decrease error = %v, want ErrDigitalEmployeeQuotaDecrease", err)
	}

	auth, err = svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "tenant_a", Years: 1, Enabled: &enabled})
	if err != nil {
		t.Fatalf("renew update without quota should preserve current quota: %v", err)
	}
	if auth.Quota != 3 || auth.ExpiresAt <= firstExpiry {
		t.Fatalf("renewal should keep quota and extend expiry: first=%s next=%+v", firstExpiry, auth)
	}
	extendedExpiry := auth.ExpiresAt

	auth, err = svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "tenant_a", Quota: 4, Years: 1, Enabled: &enabled, StartDate: now.Format("2006-01-02")})
	if err != nil {
		t.Fatalf("quota increase with explicit start date should not reduce expiry: %v", err)
	}
	if auth.Quota != 4 || auth.ExpiresAt < extendedExpiry {
		t.Fatalf("explicit start date should preserve later existing expiry: previous=%s next=%+v", extendedExpiry, auth)
	}

	disabled := false
	auth, err = svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "tenant_a", Enabled: &disabled})
	if err != nil {
		t.Fatalf("disable update should preserve existing quota when omitted: %v", err)
	}
	if auth.Active || auth.Enabled || auth.Reason != "disabled" || auth.Quota != 4 {
		t.Fatalf("unexpected disabled auth: %+v", auth)
	}
}

func TestTenantDigitalEmployeeAuthorizationsSanitizeTenantKeys(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	hub := &store.HubInstance{ID: "hub_ve_keys", OwnerEmail: "owner@example.com", Name: "Hub VE Keys", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	seed := map[string]*corelib.DigitalEmployeeAuthorization{
		" tenant_a ":     {Quota: 2, Enabled: true, ExpiresAt: now.AddDate(1, 0, 0).Format(time.RFC3339)},
		" tenant_b ":     {Quota: 1, Enabled: true, ExpiresAt: now.AddDate(1, 0, 0).Format(time.RFC3339)},
		"tenant_b":       {Quota: 5, Enabled: true, ExpiresAt: now.AddDate(1, 0, 0).Format(time.RFC3339)},
		"tenant_default": {Quota: 9, Enabled: true, ExpiresAt: now.AddDate(1, 0, 0).Format(time.RFC3339)},
		"":               {Quota: 8, Enabled: true, ExpiresAt: now.AddDate(1, 0, 0).Format(time.RFC3339)},
		"tenant_nil":     nil,
	}
	data, err := json.Marshal(seed)
	if err != nil {
		t.Fatalf("marshal seed: %v", err)
	}
	if err := st.System.Set(ctx, tenantDigitalEmployeeAuthorizationsKey(hub.ID), string(data)); err != nil {
		t.Fatalf("seed tenant auths: %v", err)
	}

	auths, err := svc.HubDigitalEmployeeAuthorizations(ctx, hub.ID)
	if err != nil {
		t.Fatalf("load authorizations: %v", err)
	}
	if _, ok := auths[" tenant_a "]; ok || auths[""] != nil || auths["tenant_default"] != nil || auths["tenant_nil"] != nil {
		t.Fatalf("authorizations should drop empty/default/nil keys and trim tenant ids: %+v", auths)
	}
	if auth := auths["tenant_a"]; auth == nil || auth.Quota != 2 || !auth.Active {
		t.Fatalf("tenant_a auth = %+v, want active quota 2", auth)
	}
	if auth := auths["tenant_b"]; auth == nil || auth.Quota != 5 || !auth.Active {
		t.Fatalf("tenant_b auth = %+v, want exact key quota 5 to win over trimmed duplicate", auth)
	}
}

func TestUpdateDigitalEmployeeAuthorizationRequiresSettingsStore(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, nil, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	hub := &store.HubInstance{ID: "hub_ve_no_settings", OwnerEmail: "owner@example.com", Name: "Hub VE No Settings", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	enabled := true
	_, err := svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "tenant_a", Quota: 1, Years: 1, Enabled: &enabled})
	if err != ErrDigitalEmployeeAuthorizationStoreUnavailable {
		t.Fatalf("update error = %v, want ErrDigitalEmployeeAuthorizationStoreUnavailable", err)
	}
}

type failingGetSystemSettingsRepo struct {
	inner store.SystemSettingsRepository
	err   error
}

func (r failingGetSystemSettingsRepo) Set(ctx context.Context, key, valueJSON string) error {
	return r.inner.Set(ctx, key, valueJSON)
}

func (r failingGetSystemSettingsRepo) Get(context.Context, string) (string, error) {
	return "", r.err
}

func (r failingGetSystemSettingsRepo) List(ctx context.Context) ([]*store.SystemSettingEntry, error) {
	return r.inner.List(ctx)
}

func TestUpdateDigitalEmployeeAuthorizationPropagatesSettingsReadError(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	readErr := errors.New("settings read failed")
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, failingGetSystemSettingsRepo{inner: st.System, err: readErr}, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	hub := &store.HubInstance{ID: "hub_ve_settings_read", OwnerEmail: "owner@example.com", Name: "Hub VE Settings Read", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	enabled := true
	_, err := svc.UpdateDigitalEmployeeAuthorization(ctx, hub.ID, DigitalEmployeeAuthorizationUpdate{TenantID: "tenant_a", Quota: 1, Years: 1, Enabled: &enabled})
	if !errors.Is(err, readErr) {
		t.Fatalf("update error = %v, want settings read error", err)
	}
}

func TestUserRegistrationReportGroupsByHubWithRecentWindows(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	hubA := &store.HubInstance{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now}
	hubB := &store.HubInstance{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{hubA, hubB} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	seedLink := func(hubID, email string, createdAt time.Time) {
		t.Helper()
		link := &store.HubUserLink{ID: primaryUserLinkID(hubID, email), HubID: hubID, Email: email, CreatedAt: createdAt, UpdatedAt: createdAt}
		if err := st.HubUserLinks.Create(ctx, link); err != nil {
			t.Fatalf("seed link %s: %v", email, err)
		}
	}
	today := startOfDay(now)
	seedLink(hubA.ID, "today@example.com", today.Add(2*time.Hour))
	seedLink(hubA.ID, "yesterday@example.com", today.AddDate(0, 0, -1).Add(3*time.Hour))
	seedLink(hubA.ID, "old@example.com", today.AddDate(0, 0, -8).Add(4*time.Hour))
	seedLink(hubB.ID, "other@example.com", today.AddDate(0, 0, -2).Add(5*time.Hour))

	report, err := svc.UserRegistrationReport(ctx)
	if err != nil {
		t.Fatalf("UserRegistrationReport: %v", err)
	}
	if len(report.Daily) != 7 {
		t.Fatalf("daily buckets=%d, want 7", len(report.Daily))
	}
	if len(report.Monthly) != 6 {
		t.Fatalf("monthly buckets=%d, want 6", len(report.Monthly))
	}
	if len(report.Hubs) != 2 {
		t.Fatalf("hub reports=%d, want 2", len(report.Hubs))
	}
	byHub := map[string]UserRegistrationHubReport{}
	for _, item := range report.Hubs {
		byHub[item.HubID] = item
		if len(item.Daily) != 7 || len(item.Monthly) != 6 {
			t.Fatalf("hub %s windows: daily=%d monthly=%d", item.HubID, len(item.Daily), len(item.Monthly))
		}
	}
	if byHub[hubA.ID].TotalUsers != 3 || byHub[hubB.ID].TotalUsers != 1 {
		t.Fatalf("unexpected hub totals: %+v", byHub)
	}
	if byHub[hubA.ID].Daily[len(byHub[hubA.ID].Daily)-1].Count != 1 {
		t.Fatalf("expected hub A today count 1, got %+v", byHub[hubA.ID].Daily)
	}
	if byHub[hubA.ID].Daily[0].Count != 0 {
		t.Fatalf("expected 8-day-old user outside daily window, got %+v", byHub[hubA.ID].Daily)
	}
}

func TestUserRegistrationReportIncludesTenantVirtualHubRows(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	linkRepo := &countingHubUserLinkRepo{HubUserLinkRepository: st.HubUserLinks}
	svc := NewService(st.Hubs, linkRepo, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_tenant_report", OwnerEmail: "owner@example.com", Name: "Tenant Report Hub", BaseURL: "https://hub.example.com", Status: "online", CapabilitiesJSON: mustJSON(map[string]any{
		"tenant_names": map[string]any{"tenant_a": "Dev", "tenant_b": "Market", "tenant_c": "QA"},
	}), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	today := startOfDay(now)
	seedLinks := []*store.HubUserLink{
		{ID: primaryUserLinkIDForTenant(hub.ID, "tenant_a", "same@example.com"), HubID: hub.ID, TenantID: "tenant_a", Email: "same@example.com", CreatedAt: today.Add(time.Hour), UpdatedAt: today.Add(time.Hour)},
		{ID: primaryUserLinkIDForTenant(hub.ID, "tenant_b", "same@example.com"), HubID: hub.ID, TenantID: "tenant_b", Email: "same@example.com", CreatedAt: today.Add(2 * time.Hour), UpdatedAt: today.Add(2 * time.Hour)},
		{ID: primaryUserLinkIDForTenant(hub.ID, "tenant_a", "alice@example.com"), HubID: hub.ID, TenantID: "tenant_a", Email: "alice@example.com", CreatedAt: today.AddDate(0, 0, -1), UpdatedAt: today.AddDate(0, 0, -1)},
	}
	for _, link := range seedLinks {
		if err := st.HubUserLinks.Create(ctx, link); err != nil {
			t.Fatalf("seed link %s: %v", link.ID, err)
		}
	}

	report, err := svc.UserRegistrationReport(ctx)
	if err != nil {
		t.Fatalf("UserRegistrationReport: %v", err)
	}
	if report.TotalUsers != 3 {
		t.Fatalf("total users should count same email in different tenants separately, got %d", report.TotalUsers)
	}
	byTenant := map[string]UserRegistrationHubReport{}
	for _, item := range report.Hubs {
		byTenant[item.TenantID] = item
	}
	if byTenant[""].TotalUsers != 3 {
		t.Fatalf("physical hub total = %+v", byTenant[""])
	}
	if byTenant["tenant_a"].TotalUsers != 2 || byTenant["tenant_a"].TenantName != "Dev" || byTenant["tenant_b"].TotalUsers != 1 || byTenant["tenant_b"].TenantName != "Market" || byTenant["tenant_c"].TotalUsers != 0 || byTenant["tenant_c"].TenantName != "QA" {
		t.Fatalf("tenant report rows = %+v", byTenant)
	}
	listAll, _ := linkRepo.Calls()
	if listAll != 0 || linkRepo.FirstSeenCalls() != 1 {
		t.Fatalf("registration report link calls = ListAll:%d FirstSeen:%d, want 0/1", listAll, linkRepo.FirstSeenCalls())
	}
}

func TestListUserDashboardIncludesTenantVirtualHubRows(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID:         "hub_tenant_dashboard",
		OwnerEmail: "owner@example.com",
		Name:       "Tenant Hub",
		BaseURL:    "https://hub.example.com",
		Status:     "online",
		CreatedAt:  now,
		UpdatedAt:  now,
		LastSeenAt: &now,
		CapabilitiesJSON: mustJSON(map[string]any{
			"user_count":            3,
			"machine_count":         4,
			"tenant_user_counts":    map[string]any{"tenant_a": 2, "tenant_b": 1},
			"tenant_machine_counts": map[string]any{"tenant_a": 3, "tenant_b": 1},
			"tenant_domains":        map[string]any{"tenant_a": []any{"acme.example"}, "tenant_b": []any{"beta.example"}},
			"tenant_domain_source":  "configured",
			"tenant_names":          map[string]any{"tenant_a": "Dev", "tenant_b": "Market"},
		}),
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("seed hub: %v", err)
	}
	items, err := svc.ListUserDashboard(ctx)
	if err != nil {
		t.Fatalf("ListUserDashboard: %v", err)
	}
	byTenant := map[string]HubUserDashboardItem{}
	for _, item := range items {
		byTenant[item.TenantID] = item
	}
	if byTenant[""].UserCount != 3 || byTenant[""].MachineCount != 4 {
		t.Fatalf("unexpected physical hub dashboard row: %+v", byTenant[""])
	}
	if byTenant["tenant_a"].UserCount != 2 || byTenant["tenant_a"].MachineCount != 3 || byTenant["tenant_a"].CorporateEmailDomain != "acme.example" || byTenant["tenant_a"].TenantName != "Dev" {
		t.Fatalf("unexpected tenant_a dashboard row: %+v", byTenant["tenant_a"])
	}
	if byTenant["tenant_b"].UserCount != 1 || byTenant["tenant_b"].MachineCount != 1 || byTenant["tenant_b"].CorporateEmailDomain != "beta.example" || byTenant["tenant_b"].TenantName != "Market" {
		t.Fatalf("unexpected tenant_b dashboard row: %+v", byTenant["tenant_b"])
	}
}

func TestListUserDashboardUsesAggregatedUserCounts(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	links := &countingHubUserLinkRepo{HubUserLinkRepository: st.HubUserLinks}
	svc := NewService(st.Hubs, links, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{ID: "hub_dashboard_counts", OwnerEmail: "owner@example.com", Name: "Counts Hub", BaseURL: "https://counts.example.com", Status: "online", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("seed hub: %v", err)
	}
	for _, item := range []*store.HubUserLink{
		{ID: "link_a1", HubID: hub.ID, TenantID: "tenant_a", Email: "same@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: "link_a2", HubID: hub.ID, TenantID: "tenant_a", Email: "other@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: "link_b1", HubID: hub.ID, TenantID: "tenant_b", Email: "same@example.com", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.HubUserLinks.Upsert(ctx, item); err != nil {
			t.Fatalf("seed link %s: %v", item.ID, err)
		}
	}

	items, err := svc.ListUserDashboard(ctx)
	if err != nil {
		t.Fatalf("ListUserDashboard: %v", err)
	}
	byTenant := map[string]HubUserDashboardItem{}
	for _, item := range items {
		byTenant[item.TenantID] = item
	}
	if byTenant[""].UserCount != 2 || byTenant["tenant_a"].UserCount != 2 || byTenant["tenant_b"].UserCount != 1 {
		t.Fatalf("dashboard counts = %+v", byTenant)
	}
	listAll, _ := links.Calls()
	if listAll != 0 || links.CountCalls() != 1 || links.DomainCalls() != 1 {
		t.Fatalf("link repo calls = ListAll:%d Count:%d Domains:%d, want 0/1/1", listAll, links.CountCalls(), links.DomainCalls())
	}
}

func TestListUserDashboardDoesNotExposeTenantDomainsOnOpenHubRow(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID:                 "hub_open_signup",
		OwnerEmail:         "owner@example.com",
		Name:               "Open Hub",
		BaseURL:            "https://open.example.com",
		Status:             "online",
		AcceptPublicSignup: true,
		CreatedAt:          now,
		UpdatedAt:          now,
		LastSeenAt:         &now,
		CapabilitiesJSON: mustJSON(map[string]any{
			"corporate_email_domains": []any{"tenant-a.example", "tenant-b.example"},
			"tenant_domains":          map[string]any{"tenant_a": []any{"tenant-a.example"}},
			"tenant_domain_source":    "configured",
		}),
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("seed hub: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: "tenant-guest", HubID: hub.ID, TenantID: "tenant_a", Email: "user@guest.example", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed tenant guest link: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: "tenant-enterprise", HubID: hub.ID, TenantID: "tenant_a", Email: "user@tenant-a.example", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed tenant enterprise link: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: "tenant-wildcard", HubID: hub.ID, TenantID: "tenant_a", Email: "*@wildcard.example", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed tenant wildcard link: %v", err)
	}
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: "tenant-extra-route", HubID: hub.ID, TenantID: "tenant_a", Domain: "tenant-extra.example", Enabled: true, Priority: 10, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed tenant route: %v", err)
	}

	items, err := svc.ListUserDashboard(ctx)
	if err != nil {
		t.Fatalf("ListUserDashboard: %v", err)
	}
	byTenant := map[string]HubUserDashboardItem{}
	for _, item := range items {
		byTenant[item.TenantID] = item
	}
	if got := byTenant[""].CorporateEmailDomains; len(got) != 0 {
		t.Fatalf("physical hub row should not expose tenant domains, got %#v", got)
	}
	if byTenant[""].SignupMode != "public_signup" {
		t.Fatalf("physical hub signup mode = %q", byTenant[""].SignupMode)
	}
	if got := byTenant["tenant_a"].CorporateEmailDomains; !reflect.DeepEqual(got, []string{"tenant-a.example", "tenant-extra.example"}) {
		t.Fatalf("tenant row domains = %#v", got)
	}
	if got := byTenant["tenant_a"].GuestDomains; !reflect.DeepEqual(got, []string{"guest.example"}) {
		t.Fatalf("tenant row guest domains = %#v items=%+v", got, items)
	}
}

func TestListEnterpriseMailDomainsNormalizesDefaultTenant(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID:         "hub_enterprise_default",
		OwnerEmail: "owner@example.com",
		Name:       "Enterprise Default",
		BaseURL:    "https://enterprise-default.example.com",
		Status:     "online",
		CreatedAt:  now,
		UpdatedAt:  now,
		CapabilitiesJSON: mustJSON(map[string]any{
			"tenant_domains":       map[string]any{"tenant_default": []any{"default.example"}, "tenant_a": []any{"tenant-a.example", "tenant-a-extra.example"}},
			"tenant_domain_source": "configured",
		}),
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("seed hub: %v", err)
	}

	items, err := svc.ListEnterpriseMailDomains(ctx)
	if err != nil {
		t.Fatalf("ListEnterpriseMailDomains: %v", err)
	}
	byDomain := map[string]EnterpriseMailDomainItem{}
	for _, item := range items {
		byDomain[item.EnterpriseDomain] = item
	}
	if got := byDomain["default.example"].TenantID; got != "" {
		t.Fatalf("default tenant enterprise domain tenant id = %q, want empty internal id; items=%+v", got, items)
	}
	if got := byDomain["tenant-a.example"].TenantID; got != "tenant_a" {
		t.Fatalf("tenant_a enterprise domain tenant id = %q, items=%+v", got, items)
	}
	if got := byDomain["tenant-a.example"].EnterpriseDomains; !reflect.DeepEqual(got, []string{"tenant-a.example", "tenant-a-extra.example"}) {
		t.Fatalf("tenant_a enterprise domains = %#v, items=%+v", got, items)
	}
}

func TestListEnterpriseMailDomainsIgnoresUserDerivedCapabilityDomains(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID:         "hub_guest_caps",
		OwnerEmail: "owner@example.com",
		Name:       "Guest Caps",
		BaseURL:    "https://guest-caps.example.com",
		Status:     "online",
		CreatedAt:  now,
		UpdatedAt:  now,
		CapabilitiesJSON: mustJSON(map[string]any{
			"corporate_email_domains": []any{"gmail.com", "qq.com", "163.com"},
			"tenant_domains":          map[string]any{"tenant_default": []any{"gmail.com", "qq.com", "163.com"}},
		}),
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("seed hub: %v", err)
	}
	items, err := svc.ListEnterpriseMailDomains(ctx)
	if err != nil {
		t.Fatalf("ListEnterpriseMailDomains: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("user-derived capability domains should not be enterprise domains, got %+v", items)
	}
	ids := dashboardTenantIDs(hubCapabilities(hub), nil)
	if len(ids) != 0 {
		t.Fatalf("user-derived capability domains should not create tenant rows, got %#v", ids)
	}
	dashboard, err := svc.ListUserDashboard(ctx)
	if err != nil {
		t.Fatalf("ListUserDashboard: %v", err)
	}
	if len(dashboard) != 1 || len(dashboard[0].CorporateEmailDomains) != 0 {
		t.Fatalf("dashboard should ignore user-derived capability domains, got %+v", dashboard)
	}
}

func TestListEnterpriseMailDomainsIgnoresStaleUserDerivedTenantRoutes(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now().UTC()
	hub := &store.HubInstance{
		ID:         "hub_stale_guest_routes",
		OwnerEmail: "owner@example.com",
		Name:       "Stale Guest Routes",
		BaseURL:    "https://stale-guest-routes.example.com",
		Status:     "online",
		CreatedAt:  now,
		UpdatedAt:  now,
		CapabilitiesJSON: mustJSON(map[string]any{
			"tenant_domains": map[string]any{"tenant_default": []any{"gmail.com"}, "tenant_a": []any{"qq.com"}},
		}),
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("seed hub: %v", err)
	}
	for _, route := range []*store.HubDomainRoute{
		{ID: tenantDomainRouteID(hub.ID, "tenant_a", 0), HubID: hub.ID, TenantID: "tenant_a", Domain: "qq.com", Enabled: true, Priority: 200, CreatedAt: now, UpdatedAt: now},
		{ID: domainRouteID(hub.ID, 0), HubID: hub.ID, Domain: "gmail.com", Enabled: true, Priority: 100, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.HubDomainRoutes.Upsert(ctx, route); err != nil {
			t.Fatalf("seed stale route: %v", err)
		}
	}
	items, err := svc.ListEnterpriseMailDomains(ctx)
	if err != nil {
		t.Fatalf("ListEnterpriseMailDomains: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("stale user-derived routes should be ignored, got %+v", items)
	}
	dashboard, err := svc.ListUserDashboard(ctx)
	if err != nil {
		t.Fatalf("ListUserDashboard: %v", err)
	}
	if len(dashboard) != 1 || dashboard[0].TenantID != "" || len(dashboard[0].CorporateEmailDomains) != 0 {
		t.Fatalf("stale user-derived routes should not create dashboard domains or tenant rows, got %+v", dashboard)
	}
}

func TestDashboardTenantCapabilitiesAcceptTypedMaps(t *testing.T) {
	caps := map[string]any{
		"tenant_user_emails":    map[string][]any{"tenant_default": []any{"default@example.com"}, "tenant_a": []any{"alice@example.com", "bob@example.com"}},
		"tenant_user_counts":    map[string]int64{"tenant_default": 1, "tenant_b": 3},
		"tenant_machine_counts": map[string]float32{"tenant_c": 2},
		"tenant_domains":        map[string][]any{"tenant_default": []any{"default.example"}, "tenant_d": []any{"dev.example", "qa.example"}},
		"tenant_domain_source":  "configured",
		"tenant_names":          map[string]string{"tenant_default": "Default", "tenant_e": "QA"},
	}

	ids := dashboardTenantIDs(caps, nil)
	wantIDs := []string{"tenant_a", "tenant_b", "tenant_c", "tenant_d", "tenant_e"}
	if !reflect.DeepEqual(ids, wantIDs) {
		t.Fatalf("tenant ids = %#v, want %#v", ids, wantIDs)
	}
	if got := tenantUserCountFromCapabilities(caps, "tenant_a", 0); got != 2 {
		t.Fatalf("tenant_a user count = %d", got)
	}
	if got := tenantUserEmailCapabilityMap(caps)[""]; !reflect.DeepEqual(got, []string{"default@example.com"}) {
		t.Fatalf("default tenant emails should normalize tenant_default key, got %#v", got)
	}
	if got := tenantUserCountFromCapabilities(caps, "", 0); got != 1 {
		t.Fatalf("default tenant user count = %d", got)
	}
	if got := tenantDashboardDomains(caps, ""); !reflect.DeepEqual(got, []string{"default.example"}) {
		t.Fatalf("default tenant domains = %#v", got)
	}
	if got := tenantDashboardName(caps, ""); got != "Default" {
		t.Fatalf("default tenant name = %q", got)
	}
	if got := tenantUserCountFromCapabilities(caps, "tenant_b", 0); got != 3 {
		t.Fatalf("tenant_b user count = %d", got)
	}
	if got := tenantMachineCountFromCapabilities(caps, "tenant_c"); got != 2 {
		t.Fatalf("tenant_c machine count = %d", got)
	}
	if got := tenantDashboardDomains(caps, "tenant_d"); !reflect.DeepEqual(got, []string{"dev.example", "qa.example"}) {
		t.Fatalf("tenant_d domains = %#v", got)
	}
	if got := tenantDashboardName(caps, "tenant_e"); got != "QA" {
		t.Fatalf("tenant_e name = %q", got)
	}
}

func TestResolveHubTenantDisplayNamesUsesHubAndTenantNames(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{
		ID: "hub-1", OwnerEmail: "owner@example.com", Name: "EcoFlow Hub",
		BaseURL: "https://hub.example.com", Status: "online",
		CapabilitiesJSON: mustJSON(map[string]any{"tenant_names": map[string]any{"tenant_a": "研发部"}}),
		CreatedAt:        now, UpdatedAt: now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}

	hubName, tenantName := svc.ResolveHubTenantDisplayNames(ctx, "hub-1", "tenant_a")
	if hubName != "EcoFlow Hub" || tenantName != "研发部" {
		t.Fatalf("names = %q/%q", hubName, tenantName)
	}
	missingHub, missingTenant := svc.ResolveHubTenantDisplayNames(ctx, "missing", "tenant_a")
	if missingHub != "" || missingTenant != "" {
		t.Fatalf("missing hub names = %q/%q", missingHub, missingTenant)
	}
}

func TestMigrateUserMakesTargetHubDefault(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	svc.SetRouteSnapshotRefresher(entrySvc)
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkID("hub_a", "user@example.com"), HubID: "hub_a", Email: "user@example.com", IsDefault: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed user link: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: "target-existing-user-link", HubID: "hub_b", Email: "user@example.com", IsDefault: false, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed target user link: %v", err)
	}

	result, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "USER@example.com", ToHubID: "hub_b"})
	if err != nil {
		t.Fatalf("MigrateUser: %v", err)
	}
	if result.Email != "user@example.com" || result.ToHubID != "hub_b" || len(result.UpsertedIDs) != 1 {
		t.Fatalf("unexpected migration result: %+v", result)
	}
	resolved, err := entrySvc.ResolveByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ResolveByEmail: %v", err)
	}
	if resolved.DefaultHubID != "hub_b" {
		t.Fatalf("expected hub_b default after migration, got %+v", resolved)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	foundExistingTarget := false
	for _, link := range links {
		if link.HubID == "hub_a" {
			t.Fatalf("expected source hub link to be removed, got %+v", links)
		}
		if link.ID == "target-existing-user-link" && link.HubID == "hub_b" {
			foundExistingTarget = true
		}
	}
	if !foundExistingTarget {
		t.Fatalf("expected existing target hub link to be preserved, got %+v", links)
	}
}

func TestMigrateUserCanTargetOneTenantForSameEmail(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	svc.SetRouteSnapshotRefresher(entrySvc)
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	for _, link := range []*store.HubUserLink{
		{ID: primaryUserLinkIDForTenant("hub_a", "tenant_a", "same@example.com"), HubID: "hub_a", TenantID: "tenant_a", Email: "same@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: primaryUserLinkIDForTenant("hub_a", "tenant_b", "same@example.com"), HubID: "hub_a", TenantID: "tenant_b", Email: "same@example.com", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed link %s: %v", link.ID, err)
		}
	}

	if _, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "same@example.com", TenantID: "tenant_a", ToHubID: "hub_b"}); err != nil {
		t.Fatalf("MigrateUser: %v", err)
	}
	resolved, err := entrySvc.ResolveByEmail(ctx, "same@example.com")
	if err != nil {
		t.Fatalf("ResolveByEmail: %v", err)
	}
	if len(resolved.Hubs) != 1 || resolved.Hubs[0].TenantID != "tenant_a" || resolved.Hubs[0].HubID != "hub_b" {
		t.Fatalf("expected identity migration lock to expose only the migrated tenant, got %+v", resolved.Hubs)
	}
}

func TestMigrateUserNormalizesDefaultTenantID(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	svc.SetRouteSnapshotRefresher(entrySvc)
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkIDForTenant("hub_a", "", "default@example.com"), HubID: "hub_a", TenantID: "tenant_default", Email: "default@example.com", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed default link: %v", err)
	}

	if _, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "default@example.com", TenantID: "tenant_default", ToHubID: "hub_b"}); err != nil {
		t.Fatalf("MigrateUser: %v", err)
	}
	resolved, err := entrySvc.ResolveByEmail(ctx, "default@example.com")
	if err != nil {
		t.Fatalf("ResolveByEmail: %v", err)
	}
	if len(resolved.Hubs) != 1 || resolved.Hubs[0].HubID != "hub_b" || resolved.Hubs[0].TenantID != "" {
		t.Fatalf("expected tenant_default migration to write default tenant route, got %+v", resolved.Hubs)
	}
}

func TestMigrateUserExactEmailCanMoveSourceTenantToDifferentTargetTenant(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_source", OwnerEmail: "owner-source@example.com", Name: "Hub Source", BaseURL: "https://source.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_target", OwnerEmail: "owner-target@example.com", Name: "Hub Target", BaseURL: "https://target.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	for _, link := range []*store.HubUserLink{
		{ID: primaryUserLinkIDForTenant("hub_source", "tenant_source", "same@example.com"), HubID: "hub_source", TenantID: "tenant_source", Email: "same@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: primaryUserLinkIDForTenant("hub_source", "tenant_other", "same@example.com"), HubID: "hub_source", TenantID: "tenant_other", Email: "same@example.com", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed link %s: %v", link.ID, err)
		}
	}

	if _, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "same@example.com", SourceTenantID: "tenant_source", TargetTenantID: "tenant_target", FromHubID: "hub_source", ToHubID: "hub_target"}); err != nil {
		t.Fatalf("MigrateUser: %v", err)
	}
	resolved, err := entrySvc.ResolveByEmail(ctx, "same@example.com")
	if err != nil {
		t.Fatalf("ResolveByEmail: %v", err)
	}
	if len(resolved.Hubs) != 1 || resolved.Hubs[0].TenantID != "tenant_target" || resolved.Hubs[0].HubID != "hub_target" {
		t.Fatalf("expected identity migration lock to expose only the target tenant, got %+v", resolved.Hubs)
	}
}

func TestMigrateUserPatternCanTargetTenant(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	ctx := context.Background()
	now := time.Now()
	if err := st.Hubs.Create(ctx, &store.HubInstance{ID: "hub_source", OwnerEmail: "owner-source@example.com", Name: "Hub Source", BaseURL: "https://source.example.com", Status: "online", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("create hub source: %v", err)
	}
	if err := st.Hubs.Create(ctx, &store.HubInstance{ID: "hub_target", OwnerEmail: "owner@example.com", Name: "Hub Target", BaseURL: "https://target.example.com", Status: "online", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("create hub target: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkIDForTenant("hub_source", "tenant_source", "alice@example.com"), HubID: "hub_source", TenantID: "tenant_source", Email: "alice@example.com", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed source link: %v", err)
	}

	if _, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "*@example.com", TargetTenantID: "tenant_target", ToHubID: "hub_target"}); err != nil {
		t.Fatalf("MigrateUser pattern: %v", err)
	}
	resolved, err := entrySvc.ResolveByEmail(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("ResolveByEmail: %v", err)
	}
	if len(resolved.Hubs) != 1 || resolved.Hubs[0].HubID != "hub_target" || resolved.Hubs[0].TenantID != "tenant_target" {
		t.Fatalf("expected pattern migration to route to target tenant, got %+v", resolved.Hubs)
	}
}

func TestMigrateUserPatternWithoutTargetTenantPreservesSourceTenants(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	ctx := context.Background()
	now := time.Now()
	for _, hub := range []*store.HubInstance{
		{ID: "hub_source", OwnerEmail: "owner-source@example.com", Name: "Hub Source", BaseURL: "https://source.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_target", OwnerEmail: "owner@example.com", Name: "Hub Target", BaseURL: "https://target.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	for _, link := range []*store.HubUserLink{
		{ID: primaryUserLinkIDForTenant("hub_source", "tenant_a", "alice@example.com"), HubID: "hub_source", TenantID: "tenant_a", Email: "alice@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: primaryUserLinkIDForTenant("hub_source", "tenant_b", "bob@example.com"), HubID: "hub_source", TenantID: "tenant_b", Email: "bob@example.com", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed source link: %v", err)
		}
	}

	if _, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "*@example.com", ToHubID: "hub_target"}); err != nil {
		t.Fatalf("MigrateUser pattern: %v", err)
	}
	for email, tenantID := range map[string]string{"alice@example.com": "tenant_a", "bob@example.com": "tenant_b"} {
		resolved, err := entrySvc.ResolveByEmail(ctx, email)
		if err != nil {
			t.Fatalf("ResolveByEmail %s: %v", email, err)
		}
		if len(resolved.Hubs) != 1 || resolved.Hubs[0].HubID != "hub_target" || resolved.Hubs[0].TenantID != tenantID {
			t.Fatalf("expected %s to preserve tenant %s on target, got %+v", email, tenantID, resolved.Hubs)
		}
	}
}

func TestMigrateUserSurvivesSourceHubResync(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	svc.SetRouteSnapshotRefresher(entrySvc)
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now},
		{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkID("hub_a", "user@example.com"), HubID: "hub_a", Email: "user@example.com", IsDefault: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed source user link: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: "target-existing-user-link", HubID: "hub_b", Email: "user@example.com", IsDefault: false, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed target user link: %v", err)
	}

	if _, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "user@example.com", ToHubID: "hub_b"}); err != nil {
		t.Fatalf("MigrateUser: %v", err)
	}
	if err := svc.SyncHubUserLink(ctx, "hub_a", "secret-a", "user@example.com", true, false); err != nil {
		t.Fatalf("source SyncHubUserLink: %v", err)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	foundTargetExisting := false
	for _, link := range links {
		if link.HubID == "hub_a" {
			t.Fatalf("expected source resync to be ignored after admin migration, got %+v", links)
		}
		if link.ID == "target-existing-user-link" && link.HubID == "hub_b" {
			foundTargetExisting = true
		}
	}
	if !foundTargetExisting {
		t.Fatalf("expected target hub existing link to be preserved, got %+v", links)
	}
	if err := entrySvc.Rebuild(ctx); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	resolved, err := entrySvc.ResolveByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ResolveByEmail: %v", err)
	}
	if resolved.DefaultHubID != "hub_b" || len(resolved.Hubs) != 1 || resolved.Hubs[0].HubID != "hub_b" {
		t.Fatalf("expected admin migration to keep hub_b after source resync, got %+v", resolved)
	}
}

func TestMigrateUserIdentityLockSurvivesCrossTenantSourceResync(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	svc.SetRouteSnapshotRefresher(entrySvc)
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_legacy", OwnerEmail: "owner-legacy@example.com", Name: "Legacy Hub", BaseURL: "https://legacy.example.com", Status: "online", HubSecretHash: hashToken("legacy-secret"), CreatedAt: now, UpdatedAt: now},
		{ID: "hub_target", OwnerEmail: "owner-target@example.com", Name: "Target Hub", BaseURL: "https://target.example.com", Status: "online", HubSecretHash: hashToken("target-secret"), CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkIDForTenant("hub_legacy", "", "user@example.com"), HubID: "hub_legacy", Email: "user@example.com", IsDefault: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed legacy default route: %v", err)
	}

	if _, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "user@example.com", FromHubID: "hub_legacy", SourceTenantID: "tenant_default", ToHubID: "hub_target", TargetTenantID: "tenant_target"}); err != nil {
		t.Fatalf("MigrateUser: %v", err)
	}
	if err := svc.SyncHubUserLink(ctx, "hub_legacy", "legacy-secret", "user@example.com", true, false, "tenant_default"); err != nil {
		t.Fatalf("legacy cross-tenant resync: %v", err)
	}
	if err := entrySvc.Rebuild(ctx); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	resolved, err := entrySvc.ResolveByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ResolveByEmail: %v", err)
	}
	if resolved.DefaultHubID != "hub_target" || len(resolved.Hubs) != 1 || resolved.Hubs[0].HubID != "hub_target" || resolved.Hubs[0].TenantID != "tenant_target" {
		t.Fatalf("identity migration lock must keep the target tenant after legacy default resync, got %+v", resolved)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	if len(links) != 1 || !isAdminMigrationUserLink(links[0]) || links[0].HubID != "hub_target" || links[0].TenantID != "tenant_target" {
		t.Fatalf("expected only the target migration link, got %+v", links)
	}
}

func TestMigrateUserCreatesDistinctIdentityLockLinksPerTargetTenant(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_source", OwnerEmail: "owner-source@example.com", Name: "Source Hub", BaseURL: "https://source.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_target", OwnerEmail: "owner-target@example.com", Name: "Target Hub", BaseURL: "https://target.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	for _, tenantID := range []string{"tenant_a", "tenant_b"} {
		if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkIDForTenant("hub_source", tenantID, "user@example.com"), HubID: "hub_source", TenantID: tenantID, Email: "user@example.com", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("seed source link for %s: %v", tenantID, err)
		}
	}

	if _, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "user@example.com", FromHubID: "hub_source", ToHubID: "hub_target"}); err != nil {
		t.Fatalf("MigrateUser: %v", err)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	if len(links) != 2 {
		t.Fatalf("expected one migration link per target tenant, got %+v", links)
	}
	seen := map[string]bool{}
	for _, link := range links {
		if !isAdminMigrationUserLink(link) || link.HubID != "hub_target" {
			t.Fatalf("expected target migration links, got %+v", links)
		}
		seen[link.TenantID] = true
	}
	if !seen["tenant_a"] || !seen["tenant_b"] || links[0].ID == links[1].ID {
		t.Fatalf("migration links must preserve both tenants with distinct ids, got %+v", links)
	}
}

func TestMigrateUserPatternCreatesIdentityLocksThatBlockLegacyResync(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	svc.SetRouteSnapshotRefresher(entrySvc)
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_legacy", OwnerEmail: "owner-legacy@example.com", Name: "Legacy Hub", BaseURL: "https://legacy.example.com", Status: "online", HubSecretHash: hashToken("legacy-secret"), CreatedAt: now, UpdatedAt: now},
		{ID: "hub_target", OwnerEmail: "owner-target@example.com", Name: "Target Hub", BaseURL: "https://target.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	for _, email := range []string{"alice@example.com", "bob@example.com"} {
		if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkIDForTenant("hub_legacy", "", email), HubID: "hub_legacy", Email: email, IsDefault: true, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("seed legacy route for %s: %v", email, err)
		}
	}

	result, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "*@example.com", FromHubID: "hub_legacy", SourceTenantID: "tenant_default", ToHubID: "hub_target", TargetTenantID: "tenant_target"})
	if err != nil {
		t.Fatalf("MigrateUser pattern: %v", err)
	}
	if len(result.UpsertedIDs) != 2 {
		t.Fatalf("expected two migration locks, got %+v", result)
	}
	for _, email := range []string{"alice@example.com", "bob@example.com"} {
		if err := svc.SyncHubUserLink(ctx, "hub_legacy", "legacy-secret", email, true, false, "tenant_default"); err != nil {
			t.Fatalf("legacy resync %s: %v", email, err)
		}
	}
	if err := entrySvc.Rebuild(ctx); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	for _, email := range []string{"alice@example.com", "bob@example.com"} {
		resolved, err := entrySvc.ResolveByEmail(ctx, email)
		if err != nil {
			t.Fatalf("ResolveByEmail %s: %v", email, err)
		}
		if len(resolved.Hubs) != 1 || resolved.Hubs[0].HubID != "hub_target" || resolved.Hubs[0].TenantID != "tenant_target" {
			t.Fatalf("pattern migration lock should keep %s on target, got %+v", email, resolved.Hubs)
		}
	}
}

func TestMigrateUserPatternMovesMatchingUsers(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_target", OwnerEmail: "owner-target@example.com", Name: "Hub Target", BaseURL: "https://target.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	for _, item := range []struct{ hubID, email string }{
		{"hub_a", "mark@qianxin.com"},
		{"hub_b", "mary@qianxin.com"},
		{"hub_target", "max@qianxin.com"},
		{"hub_a", "tom@qianxin.com"},
		{"hub_b", "mary@other.com"},
	} {
		isDefault := item.email != "max@qianxin.com"
		if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkID(item.hubID, item.email), HubID: item.hubID, Email: item.email, IsDefault: isDefault, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("seed user link: %v", err)
		}
	}

	result, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "\uff4d\uff41\uff0a\uff20\uff51\uff49\uff41\uff4e\uff58\uff49\uff4e\uff0e\uff43\uff4f\uff4d", ToHubID: "hub_target"})
	if err != nil {
		t.Fatalf("MigrateUser pattern: %v", err)
	}
	if result.Email != "ma*@qianxin.com" || len(result.UpsertedIDs) != 2 || len(result.RemovedIDs) != 2 {
		t.Fatalf("unexpected pattern migration result: %+v", result)
	}
	for _, email := range []string{"mark@qianxin.com", "mary@qianxin.com"} {
		links, err := st.HubUserLinks.ListByEmail(ctx, email)
		if err != nil {
			t.Fatalf("ListByEmail %s: %v", email, err)
		}
		for _, link := range links {
			if link.HubID != "hub_target" {
				t.Fatalf("expected %s only on target hub, got %+v", email, links)
			}
		}
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "tom@qianxin.com")
	if err != nil {
		t.Fatalf("ListByEmail tom: %v", err)
	}
	if len(links) != 1 || links[0].HubID != "hub_a" {
		t.Fatalf("expected non-matching user untouched, got %+v", links)
	}
	links, err = st.HubUserLinks.ListByEmail(ctx, "max@qianxin.com")
	if err != nil {
		t.Fatalf("ListByEmail max: %v", err)
	}
	if len(links) != 1 || links[0].HubID != "hub_target" || links[0].IsDefault {
		t.Fatalf("expected existing target user untouched, got %+v", links)
	}
}

func TestMigrateUserPatternWithSourceHubOnlyMovesThatSource(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_target", OwnerEmail: "owner-target@example.com", Name: "Hub Target", BaseURL: "https://target.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	for _, item := range []struct{ hubID, email string }{
		{"hub_a", "mark@qianxin.com"},
		{"hub_b", "mary@qianxin.com"},
	} {
		if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkID(item.hubID, item.email), HubID: item.hubID, Email: item.email, IsDefault: true, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("seed user link: %v", err)
		}
	}

	result, err := svc.MigrateUser(ctx, MigrateUserRequest{Email: "*@qianxin.com", FromHubID: "hub_a", ToHubID: "hub_target"})
	if err != nil {
		t.Fatalf("MigrateUser pattern with source: %v", err)
	}
	if len(result.UpsertedIDs) != 1 || len(result.RemovedIDs) != 1 {
		t.Fatalf("unexpected source-scoped migration result: %+v", result)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "mary@qianxin.com")
	if err != nil {
		t.Fatalf("ListByEmail mary: %v", err)
	}
	if len(links) != 1 || links[0].HubID != "hub_b" {
		t.Fatalf("expected non-source matched user untouched, got %+v", links)
	}
}

func TestCollectUserMigrationSourcesUsesScopedQueriesWhenSourceHubProvided(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	hubs := &countingHubRepo{HubRepository: st.Hubs}
	links := &countingHubUserLinkRepo{HubUserLinkRepository: st.HubUserLinks}
	svc := NewService(hubs, links, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", CapabilitiesJSON: `{"user_emails":["cap@qianxin.com"]}`, CreatedAt: now, UpdatedAt: now},
		{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", CapabilitiesJSON: `{"user_emails":["other@qianxin.com"]}`, CreatedAt: now, UpdatedAt: now},
		{ID: "hub_target", OwnerEmail: "owner-target@example.com", Name: "Hub Target", BaseURL: "https://target.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	for _, item := range []struct{ hubID, email string }{
		{"hub_a", "mark@qianxin.com"},
		{"hub_b", "mary@qianxin.com"},
	} {
		if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkID(item.hubID, item.email), HubID: item.hubID, Email: item.email, IsDefault: true, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("seed user link: %v", err)
		}
	}

	sources, err := svc.collectUserMigrationSources(ctx, "*@qianxin.com", "hub_a", "hub_target", "")
	if err != nil {
		t.Fatalf("collectUserMigrationSources: %v", err)
	}
	if len(sources) != 1 || sources[0].HubID != "hub_a" || len(sources[0].Emails) != 2 {
		t.Fatalf("sources = %+v, want hub_a with link and capability emails", sources)
	}
	hubListAll, hubGetByID := hubs.Calls()
	linkListAll, linkByHub := links.Calls()
	if hubListAll != 0 || hubGetByID != 1 {
		t.Fatalf("hub repo calls = ListAll:%d GetByID:%d, want 0/1", hubListAll, hubGetByID)
	}
	if linkListAll != 0 || linkByHub != 0 || links.MigrationCalls() != 1 {
		t.Fatalf("link repo calls = ListAll:%d ListByHubID:%d Migration:%d, want 0/0/1", linkListAll, linkByHub, links.MigrationCalls())
	}
}

func TestMigrateDomainMakesTargetHubDefault(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	svc.SetRouteSnapshotRefresher(entrySvc)
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_a", OwnerEmail: "owner-a@example.com", Name: "Hub A", BaseURL: "https://a.example.com", Status: "online", CorporateEmailDomain: "example.com", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_b", OwnerEmail: "owner-b@example.com", Name: "Hub B", BaseURL: "https://b.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: domainRouteID("hub_a", 0), HubID: "hub_a", Domain: "example.com", Enabled: true, Priority: 100, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed domain route: %v", err)
	}
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: "target-existing-domain-route", HubID: "hub_b", Domain: "example.com", Enabled: true, Priority: 50, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed target domain route: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkID("hub_a", "user@example.com"), HubID: "hub_a", Email: "user@example.com", IsDefault: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed source user link: %v", err)
	}

	result, err := svc.MigrateDomain(ctx, MigrateDomainRequest{Domain: "@EXAMPLE.com", ToHubID: "hub_b"})
	if err != nil {
		t.Fatalf("MigrateDomain: %v", err)
	}
	if result.Domain != "example.com" || result.ToHubID != "hub_b" || len(result.UpsertedIDs) < 1 {
		t.Fatalf("unexpected migration result: %+v", result)
	}
	resolved, err := entrySvc.ResolveByEmail(ctx, "new-user@example.com")
	if err != nil {
		t.Fatalf("ResolveByEmail: %v", err)
	}
	if resolved.DefaultHubID != "hub_b" {
		t.Fatalf("expected hub_b default after domain migration, got %+v", resolved)
	}
	if len(resolved.Hubs) != 1 || resolved.Hubs[0].HubID != "hub_b" {
		t.Fatalf("expected domain migration to return only target hub, got %+v", resolved)
	}
	routes, err := st.HubDomainRoutes.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll routes: %v", err)
	}
	foundExistingTarget := false
	for _, route := range routes {
		if route.Domain != "example.com" {
			continue
		}
		if route.HubID == "hub_a" {
			t.Fatalf("expected source hub route to be removed, got %+v", routes)
		}
		if route.ID == "target-existing-domain-route" && route.HubID == "hub_b" {
			foundExistingTarget = true
		}
	}
	if !foundExistingTarget {
		t.Fatalf("expected existing target hub route to be preserved, got %+v", routes)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ListByEmail migrated user: %v", err)
	}
	for _, link := range links {
		if link != nil && link.HubID == "hub_a" {
			t.Fatalf("expected domain migration to remove source user link after target override is written, got %+v", links)
		}
	}
	if len(links) == 0 {
		t.Fatalf("expected migrated user link to remain discoverable on target hub")
	}
}

func TestMigrateDomainCanMoveSourceTenantToDifferentTargetTenant(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	entrySvc := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_source", OwnerEmail: "owner-source@example.com", Name: "Hub Source", BaseURL: "https://source.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_target", OwnerEmail: "owner-target@example.com", Name: "Hub Target", BaseURL: "https://target.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	for _, route := range []*store.HubDomainRoute{
		{ID: adminTenantDomainRouteID("tenant_source", "example.com"), HubID: "hub_source", TenantID: "tenant_source", Domain: "example.com", Enabled: true, Priority: 100, CreatedAt: now, UpdatedAt: now},
		{ID: adminTenantDomainRouteID("tenant_other", "example.com"), HubID: "hub_source", TenantID: "tenant_other", Domain: "example.com", Enabled: true, Priority: 100, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.HubDomainRoutes.Upsert(ctx, route); err != nil {
			t.Fatalf("seed route %s: %v", route.ID, err)
		}
	}
	for _, link := range []*store.HubUserLink{
		{ID: primaryUserLinkIDForTenant("hub_source", "tenant_source", "alice@example.com"), HubID: "hub_source", TenantID: "tenant_source", Email: "alice@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: primaryUserLinkIDForTenant("hub_source", "tenant_other", "alice@example.com"), HubID: "hub_source", TenantID: "tenant_other", Email: "alice@example.com", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed link %s: %v", link.ID, err)
		}
	}

	if _, err := svc.MigrateDomain(ctx, MigrateDomainRequest{Domain: "example.com", SourceTenantID: "tenant_source", TargetTenantID: "tenant_target", FromHubID: "hub_source", ToHubID: "hub_target"}); err != nil {
		t.Fatalf("MigrateDomain: %v", err)
	}
	resolved, err := entrySvc.ResolveByEmail(ctx, "new@example.com")
	if err != nil {
		t.Fatalf("ResolveByEmail new: %v", err)
	}
	seenRoutes := map[string]string{}
	for _, item := range resolved.Hubs {
		seenRoutes[item.TenantID] = item.HubID
	}
	if seenRoutes["tenant_source"] != "" || seenRoutes["tenant_target"] != "hub_target" || seenRoutes["tenant_other"] != "hub_source" {
		t.Fatalf("expected source route moved to target tenant and other tenant preserved, got %+v", resolved.Hubs)
	}
	resolvedUser, err := entrySvc.ResolveByEmail(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("ResolveByEmail alice: %v", err)
	}
	seenUsers := map[string]string{}
	for _, item := range resolvedUser.Hubs {
		seenUsers[item.TenantID] = item.HubID
	}
	if seenUsers["tenant_source"] != "" || seenUsers["tenant_target"] != "hub_target" || seenUsers["tenant_other"] != "hub_source" {
		t.Fatalf("expected source user link moved to target tenant and other tenant preserved, got %+v", resolvedUser.Hubs)
	}
}

func TestRegisterHubKeepsExistingUserLinksOnReRegister(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	hub := &store.HubInstance{ID: "hub_keep_links", InstallationID: "inst_keep_links", OwnerEmail: "owner@example.com", Name: "Hub", BaseURL: "https://hub.example.com", Status: "online", HubSecretHash: hashToken("old-secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkID(hub.ID, "user@example.com"), HubID: hub.ID, Email: "user@example.com", IsDefault: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed user link: %v", err)
	}

	if _, err := svc.RegisterHub(ctx, RegisterHubRequest{InstallationID: hub.InstallationID, OwnerEmail: "owner@example.com", RecoverySecret: "old-secret", Name: "Hub", BaseURL: "https://hub.example.com"}); err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	items, err := st.HubUserLinks.ListByEmail(ctx, "user@example.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	if len(items) != 1 || items[0].HubID != hub.ID {
		t.Fatalf("expected user link preserved, got %+v", items)
	}
	ownerLink, err := st.HubUserLinks.GetDefaultByEmail(ctx, "owner@example.com")
	if err != nil {
		t.Fatalf("GetDefaultByEmail owner: %v", err)
	}
	if ownerLink == nil || ownerLink.HubID != hub.ID {
		t.Fatalf("expected owner link for hub, got %+v", ownerLink)
	}
}

func TestRegisterHubReinstallKeepsConfirmedHubRecoverable(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()

	initial, err := svc.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_esp32_recovery", OwnerEmail: "owner@example.com", Name: "Recovery Hub", BaseURL: "https://hub.example.com",
	})
	if err != nil {
		t.Fatalf("initial RegisterHub: %v", err)
	}
	if err := svc.ConfirmRegistration(ctx, tokenFromURL(mailer.lastConfirmURL)); err != nil {
		t.Fatalf("ConfirmRegistration: %v", err)
	}
	if err := svc.SaveDeviceCredentialBackup(ctx, initial.HubID, initial.HubSecret, `{"tokens":{"device-token":{"ClientID":"esp32","MachineID":"machine"}}}`); err != nil {
		t.Fatalf("SaveDeviceCredentialBackup: %v", err)
	}
	if err := svc.SaveDeviceCredentialBackup(ctx, initial.HubID, initial.HubSecret, strings.Repeat("x", deviceCredentialBackupSnapshotMaxBytes+1)); err == nil || !strings.Contains(err.Error(), "snapshot exceeds") {
		t.Fatalf("oversized SaveDeviceCredentialBackup error=%v, want size limit", err)
	}

	reinstalled, err := svc.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_esp32_recovery", OwnerEmail: "owner@example.com", RecoverySecret: initial.HubSecret, Name: "Recovery Hub", BaseURL: "https://hub.example.com",
	})
	if err != nil {
		t.Fatalf("reinstall RegisterHub: %v", err)
	}
	if reinstalled.HubID != initial.HubID || reinstalled.PendingConfirmation {
		t.Fatalf("reinstall result = %+v, want same confirmed hub", reinstalled)
	}
	snapshot, found, err := svc.LoadDeviceCredentialBackup(ctx, reinstalled.HubID, reinstalled.HubSecret)
	if err != nil || !found || !strings.Contains(snapshot, "device-token") {
		t.Fatalf("LoadDeviceCredentialBackup() = (%q, %v, %v)", snapshot, found, err)
	}
}

func TestRegisterHubReinstallRejectsMissingOrIncorrectRecoverySecret(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()
	initial, err := svc.RegisterHub(ctx, RegisterHubRequest{InstallationID: "inst_secret_guard", OwnerEmail: "owner@example.com", Name: "Recovery Hub", BaseURL: "https://hub.example.com"})
	if err != nil {
		t.Fatalf("initial RegisterHub: %v", err)
	}
	if err := svc.ConfirmRegistration(ctx, tokenFromURL(mailer.lastConfirmURL)); err != nil {
		t.Fatalf("ConfirmRegistration: %v", err)
	}
	if _, err := svc.RegisterHub(ctx, RegisterHubRequest{InstallationID: "inst_secret_guard", OwnerEmail: "owner@example.com", Name: "Impostor Hub", BaseURL: "https://attacker.example.com"}); !errors.Is(err, ErrHubUnauthorized) {
		t.Fatalf("missing recovery secret error = %v, want ErrHubUnauthorized", err)
	}
	if _, err := svc.RegisterHub(ctx, RegisterHubRequest{InstallationID: "inst_secret_guard", OwnerEmail: "owner@example.com", RecoverySecret: "wrong-secret", Name: "Impostor Hub", BaseURL: "https://attacker.example.com"}); !errors.Is(err, ErrHubUnauthorized) {
		t.Fatalf("wrong recovery secret error = %v, want ErrHubUnauthorized", err)
	}
	stored, err := st.Hubs.GetByID(ctx, initial.HubID)
	if err != nil || stored == nil {
		t.Fatalf("GetByID() = (%+v, %v)", stored, err)
	}
	if stored.BaseURL != "https://hub.example.com" || stored.HubSecretHash != hashToken(initial.HubSecret) {
		t.Fatalf("unauthorized re-registration altered hub: %+v", stored)
	}
}
func TestRegisterAndHeartbeatHub(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()

	result, err := svc.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail:     "owner@example.com",
		Name:           "MaClaw Team Hub",
		Description:    "Team remote coding hub",
		BaseURL:        "https://teamhub.example.com",
		Host:           "teamhub.example.com",
		Port:           9399,
		Visibility:     "shared",
		EnrollmentMode: "approval",
		Capabilities: map[string]any{
			"supports_remote_control": true,
		},
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	if result == nil || result.HubID == "" || result.HubSecret == "" {
		t.Fatalf("unexpected register result: %+v", result)
	}

	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub == nil || hub.OwnerEmail != "owner@example.com" || hub.Status != "pending_confirmation" {
		t.Fatalf("unexpected hub row: %+v", hub)
	}
	if hub.Host != "teamhub.example.com" || hub.Port != 9399 {
		t.Fatalf("expected host/port to be stored, got %+v", hub)
	}
	if hub.BaseURL != "https://teamhub.example.com" {
		t.Fatalf("expected base url to be preserved, got %+v", hub)
	}
	if hub.AcceptPublicSignup {
		t.Fatalf("new hub registration should default to enterprise mail-domain signup, got accept_public_signup=true")
	}
	if hub.HubOrigin != "self_hosted" || hub.DefaultSignupScope != "domain_restricted" {
		t.Fatalf("new hub should persist enterprise registration fields, got %+v", hub)
	}
	policies, err := svc.HubRegistrationPolicies(ctx)
	if err != nil {
		t.Fatalf("HubRegistrationPolicies: %v", err)
	}
	policy := policies[result.HubID]
	if policy.HubOrigin != "self_hosted" || policy.DefaultSignupScope != "domain_restricted" {
		t.Fatalf("expected enterprise mail-domain default policy, got %+v", policy)
	}

	link, err := st.HubUserLinks.GetDefaultByEmail(ctx, "owner@example.com")
	if err != nil {
		t.Fatalf("GetDefaultByEmail: %v", err)
	}
	if link == nil || link.HubID != result.HubID {
		t.Fatalf("expected default hub link for owner, got %+v", link)
	}

	token := tokenFromURL(mailer.lastConfirmURL)
	if err := svc.ConfirmRegistration(ctx, token); err != nil {
		t.Fatalf("ConfirmRegistration: %v", err)
	}

	if err := svc.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, nil); err != nil {
		t.Fatalf("HeartbeatHubWithSecret: %v", err)
	}

	if err := svc.HeartbeatHubWithSecret(ctx, result.HubID, "wrong-secret", nil, nil); err != ErrHubUnauthorized {
		t.Fatalf("expected ErrHubUnauthorized, got %v", err)
	}
}

func TestRegisterHubUsesConfiguredPublicBaseURLForConfirmation(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()

	if _, err := svc.SetPublicBaseURL(ctx, "https://center.example.com"); err != nil {
		t.Fatalf("SetPublicBaseURL: %v", err)
	}
	if _, err := svc.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail: "owner@example.com",
		Name:       "MaClaw Team Hub",
		BaseURL:    "https://teamhub.example.com",
	}); err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	if len(mailer.lastConfirmURL) == 0 || mailer.lastConfirmURL[:len("https://center.example.com")] != "https://center.example.com" {
		t.Fatalf("expected confirm url to use configured public base url, got %s", mailer.lastConfirmURL)
	}
}

func TestRegisterHubNormalizesCorporateEmailDomain(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()

	result, err := svc.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail:           "owner@example.com",
		Name:                 "Corporate Hub",
		BaseURL:              "https://corp.example.com",
		CorporateEmailDomain: "@RAPIDAI.TECH",
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}

	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub == nil {
		t.Fatal("expected hub to exist")
	}
	if hub.CorporateEmailDomain != "rapidai.tech" {
		t.Fatalf("expected normalized corporate domain, got %+v", hub)
	}
}

func TestRegisterHubStoresMultipleCorporateEmailDomains(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()

	result, err := svc.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail:            "owner@example.com",
		Name:                  "Corporate Hub",
		BaseURL:               "https://corp.example.com",
		CorporateEmailDomains: []string{"@RAPIDAI.TECH", "subsidiary.example", "rapidai.tech"},
		AcceptPublicSignup:    boolPtr(true),
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}

	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub == nil || hub.CorporateEmailDomain != "rapidai.tech" || !hub.AcceptPublicSignup {
		t.Fatalf("unexpected hub: %+v", hub)
	}
	routes, err := st.HubDomainRoutes.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll routes: %v", err)
	}
	if len(routes) != 2 || routes[0].Domain != "rapidai.tech" || routes[1].Domain != "subsidiary.example" {
		t.Fatalf("unexpected routes: %+v", routes)
	}
}

func TestHeartbeatWithoutPublicSignupPreservesExistingValue(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()

	result, err := svc.RegisterHub(ctx, RegisterHubRequest{OwnerEmail: "owner@example.com", Name: "Public Hub", BaseURL: "https://public.example.com", Visibility: "shared", AcceptPublicSignup: boolPtr(true)})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	if err := svc.ConfirmRegistration(ctx, tokenFromURL(mailer.lastConfirmURL)); err != nil {
		t.Fatalf("ConfirmRegistration: %v", err)
	}
	if err := svc.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, &HeartbeatHubUpdate{BaseURL: "https://public.example.com", Visibility: "shared", EnrollmentMode: "open"}); err != nil {
		t.Fatalf("HeartbeatHubWithSecret: %v", err)
	}
	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub == nil || !hub.AcceptPublicSignup {
		t.Fatalf("heartbeat without accept_public_signup should preserve existing true, got %+v", hub)
	}
}

func TestAdminVisibilityOverrideSurvivesHeartbeatUntilHubConverges(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()

	result, err := svc.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail: "owner@example.com",
		Name:       "Locked Hub",
		BaseURL:    "https://locked.example.com",
		Visibility: "private",
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	if err := svc.ConfirmHubRegistrationByAdmin(ctx, result.HubID); err != nil {
		t.Fatalf("ConfirmHubRegistrationByAdmin: %v", err)
	}

	if err := svc.UpdateVisibility(ctx, result.HubID, "shared", "root"); err != nil {
		t.Fatalf("UpdateVisibility: %v", err)
	}
	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub.Visibility != "shared" || !hub.VisibilityLocked || hub.VisibilityLockedBy != "root" {
		t.Fatalf("admin update should set shared + lock, got visibility=%q locked=%v lockedBy=%q", hub.Visibility, hub.VisibilityLocked, hub.VisibilityLockedBy)
	}
	va, err := svc.HubVisibilityAuthority(ctx, result.HubID)
	if err != nil || va == nil {
		t.Fatalf("HubVisibilityAuthority: %v", err)
	}
	if va.Visibility != "shared" || !va.Locked || va.LockedBy != "root" {
		t.Fatalf("authority should report locked shared by root, got %+v", va)
	}

	// A heartbeat still reporting the hub's old private value must not clobber
	// the admin override.
	if err := svc.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, &HeartbeatHubUpdate{BaseURL: "https://locked.example.com", Visibility: "private", EnrollmentMode: "open"}); err != nil {
		t.Fatalf("HeartbeatHubWithSecret private: %v", err)
	}
	hub, err = st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub.Visibility != "shared" || !hub.VisibilityLocked {
		t.Fatalf("heartbeat must not override admin visibility, got visibility=%q locked=%v", hub.Visibility, hub.VisibilityLocked)
	}

	// Once the hub reports the same value the override converges: the lock
	// clears and hub-reported values own the field again.
	if err := svc.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, &HeartbeatHubUpdate{BaseURL: "https://locked.example.com", Visibility: "shared", EnrollmentMode: "open"}); err != nil {
		t.Fatalf("HeartbeatHubWithSecret shared: %v", err)
	}
	hub, err = st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub.Visibility != "shared" || hub.VisibilityLocked || hub.VisibilityLockedBy != "" {
		t.Fatalf("converged report should clear the lock, got visibility=%q locked=%v lockedBy=%q", hub.Visibility, hub.VisibilityLocked, hub.VisibilityLockedBy)
	}
	va, err = svc.HubVisibilityAuthority(ctx, result.HubID)
	if err != nil || va == nil {
		t.Fatalf("HubVisibilityAuthority: %v", err)
	}
	if va.Locked || va.LockedBy != "" {
		t.Fatalf("authority should be unlocked after convergence, got %+v", va)
	}
	if err := svc.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, &HeartbeatHubUpdate{BaseURL: "https://locked.example.com", Visibility: "private", EnrollmentMode: "open"}); err != nil {
		t.Fatalf("HeartbeatHubWithSecret private: %v", err)
	}
	hub, err = st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub.Visibility != "private" || hub.VisibilityLocked {
		t.Fatalf("unlocked hub report should apply, got visibility=%q locked=%v", hub.Visibility, hub.VisibilityLocked)
	}
}

func TestAdminVisibilityOverrideSurvivesReRegistration(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()

	first, err := svc.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_vislock_rereg",
		OwnerEmail:     "owner@example.com",
		Name:           "Locked Hub",
		BaseURL:        "https://locked.example.com",
		Visibility:     "private",
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	if err := svc.ConfirmHubRegistrationByAdmin(ctx, first.HubID); err != nil {
		t.Fatalf("ConfirmHubRegistrationByAdmin: %v", err)
	}
	if err := svc.UpdateVisibility(ctx, first.HubID, "shared", "root"); err != nil {
		t.Fatalf("UpdateVisibility: %v", err)
	}

	// A re-registration reporting the hub's private value must not clobber
	// the admin override.
	rereg, err := svc.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_vislock_rereg",
		OwnerEmail:     "owner@example.com",
		RecoverySecret: first.HubSecret,
		Name:           "Locked Hub",
		BaseURL:        "https://locked.example.com",
		Visibility:     "private",
	})
	if err != nil {
		t.Fatalf("re-RegisterHub private: %v", err)
	}
	hub, err := st.Hubs.GetByID(ctx, first.HubID)
	if err != nil || hub == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub.Visibility != "shared" || !hub.VisibilityLocked {
		t.Fatalf("re-registration must not override admin visibility, got visibility=%q locked=%v", hub.Visibility, hub.VisibilityLocked)
	}
	if rereg.VisibilityLock == nil || !rereg.VisibilityLock.Locked || rereg.VisibilityLock.LockedBy != "root" || rereg.VisibilityLock.Visibility != "shared" {
		t.Fatalf("re-registration response should report the held lock, got %+v", rereg.VisibilityLock)
	}

	// A re-registration reporting the same value converges the lock away.
	convergedReg, err := svc.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_vislock_rereg",
		OwnerEmail:     "owner@example.com",
		RecoverySecret: rereg.HubSecret,
		Name:           "Locked Hub",
		BaseURL:        "https://locked.example.com",
		Visibility:     "shared",
	})
	if err != nil {
		t.Fatalf("re-RegisterHub shared: %v", err)
	}
	if convergedReg.VisibilityLock == nil || convergedReg.VisibilityLock.Locked || convergedReg.VisibilityLock.LockedBy != "" {
		t.Fatalf("converged re-registration response should report unlocked, got %+v", convergedReg.VisibilityLock)
	}
	hub, err = st.Hubs.GetByID(ctx, first.HubID)
	if err != nil || hub == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub.Visibility != "shared" || hub.VisibilityLocked {
		t.Fatalf("converged re-registration should clear the lock, got visibility=%q locked=%v", hub.Visibility, hub.VisibilityLocked)
	}
}

func TestRegisterHubMailFailureStillReturnsPendingCredentials(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{err: errors.New("mailbox full")}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()

	result, err := svc.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_mail_full",
		OwnerEmail:     "owner@example.com",
		Name:           "Mail Full Hub",
		BaseURL:        "http://hub3.example.com:9399",
		Host:           "hub3.example.com",
		Port:           9399,
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	if result == nil || result.HubID == "" || result.HubSecret == "" || !result.PendingConfirmation {
		t.Fatalf("mail failure must still return pending credentials, got %+v", result)
	}
	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub == nil || hub.Status != "pending_confirmation" {
		t.Fatalf("expected pending hub after mail failure, got %+v", hub)
	}
	if err := svc.ConfirmHubRegistrationByAdmin(ctx, result.HubID); err != nil {
		t.Fatalf("ConfirmHubRegistrationByAdmin: %v", err)
	}
	hub, err = st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID after confirm: %v", err)
	}
	if hub == nil || hub.Status != "online" {
		t.Fatalf("manual confirmation should activate the hub, got %+v", hub)
	}
	if err := svc.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, nil); err != nil {
		t.Fatalf("credentials returned despite mail failure must authenticate, got %v", err)
	}
}

func TestRegisterHubWithoutMailerStillReturnsPendingCredentials(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, nil, "http://127.0.0.1:9388")
	ctx := context.Background()

	req := RegisterHubRequest{
		InstallationID: "inst_no_mailer",
		OwnerEmail:     "owner@example.com",
		Name:           "No Mailer Hub",
		BaseURL:        "http://hub3.example.com:9399",
		Host:           "hub3.example.com",
		Port:           9399,
	}
	result, err := svc.RegisterHub(ctx, req)
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	if result == nil || result.HubID == "" || result.HubSecret == "" || !result.PendingConfirmation {
		t.Fatalf("missing mailer must still return pending credentials, got %+v", result)
	}
	if !strings.Contains(result.Message, "administrator can confirm") {
		t.Fatalf("message = %q, want manual confirmation hint", result.Message)
	}
	retry, err := svc.RegisterHub(ctx, req)
	if err != nil {
		t.Fatalf("retry RegisterHub: %v", err)
	}
	if retry == nil || retry.HubID != result.HubID || retry.HubSecret == "" || !retry.PendingConfirmation {
		t.Fatalf("retry without mailer must keep pending credentials, got %+v", retry)
	}
	if err := svc.ConfirmHubRegistrationByAdmin(ctx, result.HubID); err != nil {
		t.Fatalf("ConfirmHubRegistrationByAdmin: %v", err)
	}
}

func TestConfirmHubRegistrationByAdmin(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()

	result, err := svc.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail: "owner@example.com",
		Name:       "Pending Hub",
		BaseURL:    "https://teamhub.example.com",
		Host:       "teamhub.example.com",
		Port:       9399,
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}

	if err := svc.ConfirmHubRegistrationByAdmin(ctx, result.HubID); err != nil {
		t.Fatalf("ConfirmHubRegistrationByAdmin: %v", err)
	}

	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub == nil || hub.Status != "online" {
		t.Fatalf("expected hub to be online after manual confirm, got %+v", hub)
	}
}

func TestRegisterHubRejectsBlockedEmailAndIP(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()

	now := time.Now()
	if err := st.BlockedEmails.Create(ctx, &store.BlockedEmail{
		ID:        "be_1",
		Email:     "owner@example.com",
		Reason:    "abuse",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create blocked email: %v", err)
	}

	if _, err := svc.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail:     "owner@example.com",
		Name:           "Blocked Hub",
		BaseURL:        "https://blocked.example.com",
		Visibility:     "private",
		EnrollmentMode: "open",
	}); err != ErrEmailBlocked {
		t.Fatalf("expected ErrEmailBlocked, got %v", err)
	}

	if err := st.BlockedEmails.DeleteByEmail(ctx, "owner@example.com"); err != nil {
		t.Fatalf("delete blocked email: %v", err)
	}

	if err := st.BlockedIPs.Create(ctx, &store.BlockedIP{
		ID:        "bi_1",
		IP:        "10.0.0.7",
		Reason:    "scanner",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create blocked ip: %v", err)
	}

	if _, err := svc.RegisterHubFromIP(ctx, RegisterHubRequest{
		OwnerEmail:     "owner@example.com",
		Name:           "Blocked Hub",
		BaseURL:        "https://blocked.example.com",
		Visibility:     "private",
		EnrollmentMode: "open",
	}, "10.0.0.7"); err != ErrIPBlocked {
		t.Fatalf("expected ErrIPBlocked, got %v", err)
	}
}

func TestRebuildHubUserEmailInventoryRemovesStaleOrdinaryLinks(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	links := &countingHubUserLinkRepo{HubUserLinkRepository: st.HubUserLinks}
	svc := NewService(st.Hubs, links, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	for _, link := range []*store.HubUserLink{
		{ID: primaryUserLinkID("hub_a", "stale@example.com"), HubID: "hub_a", Email: "stale@example.com", IsDefault: false, CreatedAt: now, UpdatedAt: now},
		{ID: primaryUserLinkID("hub_a", "keep@example.com"), HubID: "hub_a", Email: "keep@example.com", IsDefault: false, CreatedAt: now, UpdatedAt: now},
		{ID: adminUserLinkID("stale@example.com"), HubID: "hub_target", Email: "stale@example.com", IsDefault: true, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed link %s: %v", link.ID, err)
		}
	}

	if err := svc.rebuildHubUserEmailInventory(ctx, "hub_a", []string{"keep@example.com"}, now); err != nil {
		t.Fatalf("rebuildHubUserEmailInventory: %v", err)
	}
	stale, err := st.HubUserLinks.ListByEmail(ctx, "stale@example.com")
	if err != nil {
		t.Fatalf("ListByEmail stale: %v", err)
	}
	if len(stale) != 1 || stale[0].ID != adminUserLinkID("stale@example.com") {
		t.Fatalf("expected stale ordinary link removed while admin override remains, got %+v", stale)
	}
	keep, err := st.HubUserLinks.ListByEmail(ctx, "keep@example.com")
	if err != nil {
		t.Fatalf("ListByEmail keep: %v", err)
	}
	if len(keep) != 1 || keep[0].HubID != "hub_a" {
		t.Fatalf("expected current inventory link preserved, got %+v", keep)
	}
	listAll, listByHub := links.Calls()
	if listAll != 0 || listByHub == 0 {
		t.Fatalf("link repo calls = ListAll:%d ListByHubID:%d, want scoped ListByHubID only", listAll, listByHub)
	}
}
func TestRefreshUserInventoryAttemptsHubWithoutCapabilityFlag(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/center/user-migration/export" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"users": []any{
				map[string]any{"user": map[string]any{"email": "xx@qianxin.com"}},
				map[string]any{"user": map[string]any{"email": "ma@qianxin.com"}},
			},
		})
	}))
	defer server.Close()

	hub := &store.HubInstance{
		ID:            "hub_mypapers",
		OwnerEmail:    "owner@example.com",
		Name:          "Papers",
		BaseURL:       server.URL,
		Status:        "online",
		HubSecretHash: hashToken("secret"),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}

	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	result, err := svc.RefreshUserInventory(ctx)
	if err != nil {
		t.Fatalf("RefreshUserInventory: %v", err)
	}
	if result.HubsRefreshed != 1 || result.UsersIndexed != 2 || result.HubsFailed != 0 {
		t.Fatalf("unexpected refresh result: %+v", result)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "xx@qianxin.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	if len(links) != 1 || links[0].HubID != hub.ID {
		t.Fatalf("expected refreshed inventory link on source hub, got %+v", links)
	}
	stored, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if !hubSupportsDirectUserMigration(stored) {
		t.Fatalf("expected refresh to mark hub as supporting user data migration, caps=%s", stored.CapabilitiesJSON)
	}
}

func TestListUserInventoryRefreshCandidatesUsesScopedRepo(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	hubs := &countingHubRepo{HubRepository: st.Hubs}
	svc := NewService(hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	for _, hub := range []*store.HubInstance{
		{ID: "hub_refreshable", OwnerEmail: "owner@example.com", Name: "Refreshable", BaseURL: "https://refresh.example.com", Status: "online", HubSecretHash: "secret", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_no_secret", OwnerEmail: "owner@example.com", Name: "No Secret", BaseURL: "https://nosecret.example.com", Status: "online", CreatedAt: now, UpdatedAt: now},
		{ID: "hub_bad_scheme", OwnerEmail: "owner@example.com", Name: "Bad Scheme", BaseURL: "ftp://bad.example.com", Status: "online", HubSecretHash: "secret", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("seed hub %s: %v", hub.ID, err)
		}
	}

	candidates, err := svc.listUserInventoryRefreshCandidates(ctx)
	if err != nil {
		t.Fatalf("listUserInventoryRefreshCandidates: %v", err)
	}
	if len(candidates) != 1 || candidates[0].ID != "hub_refreshable" {
		t.Fatalf("candidates = %+v, want only hub_refreshable", candidates)
	}
	listAll, _ := hubs.Calls()
	if listAll != 0 || hubs.RefreshCandidateListCalls() != 1 {
		t.Fatalf("hub repo calls = ListAll:%d RefreshCandidates:%d, want 0/1", listAll, hubs.RefreshCandidateListCalls())
	}
}

func TestRefreshUserInventoryPreservesTenantScopedInventory(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	requestedTenants := map[string]bool{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/center/user-migration/export" {
			http.NotFound(w, r)
			return
		}
		var req remoteUserMigrationRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		requestedTenants[req.TenantID] = true
		switch req.TenantID {
		case "tenant_a":
			_ = json.NewEncoder(w).Encode(map[string]any{"tenant_id": "tenant_a", "users": []any{map[string]any{"tenant_id": "tenant_a", "user": map[string]any{"tenant_id": "tenant_a", "email": "alice@example.com"}}}})
		case "tenant_b":
			_ = json.NewEncoder(w).Encode(map[string]any{"tenant_id": "tenant_b", "users": []any{map[string]any{"tenant_id": "tenant_b", "user": map[string]any{"tenant_id": "tenant_b", "email": "bob@example.com"}}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"tenant_id": req.TenantID, "users": []any{}})
		}
	}))
	defer server.Close()

	hub := &store.HubInstance{ID: "hub_tenant_inventory", OwnerEmail: "owner@example.com", Name: "Tenant Inventory", BaseURL: server.URL, Status: "online", CapabilitiesJSON: `{"user_emails":["stale-default@example.com"],"user_count":1,"tenant_user_emails":{"tenant_a":["old-a@example.com"],"tenant_b":["old-b@example.com"]},"tenant_user_counts":{"tenant_a":1,"tenant_b":1},"supports_user_data_migration":true}`, HubSecretHash: hashToken("secret"), CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkIDForTenant(hub.ID, "tenant_a", "old-a@example.com"), HubID: hub.ID, TenantID: "tenant_a", Email: "old-a@example.com", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed old link: %v", err)
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkIDForTenant(hub.ID, "", "stale-default@example.com"), HubID: hub.ID, Email: "stale-default@example.com", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed stale default link: %v", err)
	}

	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	result, err := svc.RefreshUserInventory(ctx)
	if err != nil {
		t.Fatalf("RefreshUserInventory: %v", err)
	}
	if result.HubsRefreshed != 1 || result.UsersIndexed != 2 || !requestedTenants["tenant_a"] || !requestedTenants["tenant_b"] {
		t.Fatalf("unexpected refresh result=%+v requestedTenants=%+v", result, requestedTenants)
	}
	for email, tenantID := range map[string]string{"alice@example.com": "tenant_a", "bob@example.com": "tenant_b"} {
		links, err := st.HubUserLinks.ListByEmail(ctx, email)
		if err != nil || len(links) != 1 || links[0].HubID != hub.ID || links[0].TenantID != tenantID {
			t.Fatalf("expected %s in %s, links=%+v err=%v", email, tenantID, links, err)
		}
	}
	oldLinks, err := st.HubUserLinks.ListByEmail(ctx, "old-a@example.com")
	if err != nil || len(oldLinks) != 0 {
		t.Fatalf("old tenant inventory link should be removed, links=%+v err=%v", oldLinks, err)
	}
	staleDefaultLinks, err := st.HubUserLinks.ListByEmail(ctx, "stale-default@example.com")
	if err != nil || len(staleDefaultLinks) != 0 {
		t.Fatalf("stale default inventory link should be removed, links=%+v err=%v", staleDefaultLinks, err)
	}
	stored, err := st.Hubs.GetByID(ctx, hub.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	caps := hubCapabilities(stored)
	byTenant := tenantUserEmailCapabilityMap(caps)
	if !reflect.DeepEqual(byTenant["tenant_a"], []string{"alice@example.com"}) || !reflect.DeepEqual(byTenant["tenant_b"], []string{"bob@example.com"}) {
		t.Fatalf("expected tenant capability inventory refreshed, got %#v caps=%s", byTenant, stored.CapabilitiesJSON)
	}
	if got := capabilityStringList(caps["user_emails"]); !reflect.DeepEqual(got, []string{"alice@example.com", "bob@example.com"}) {
		t.Fatalf("expected flattened user_emails refreshed without stale default, got %+v caps=%s", got, stored.CapabilitiesJSON)
	}
}

func TestLocalUserMigrationCleanupRemovesSourceInventory(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()

	var sourceDeleted []string
	var sourceExportTenant string
	var sourceDeleteTenant string
	var targetImportTenant string
	sourceServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/center/user-migration/export":
			var req remoteUserMigrationRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			sourceExportTenant = req.TenantID
			_ = json.NewEncoder(w).Encode(map[string]any{"users": []any{map[string]any{"user": map[string]any{"email": "xx@qianxin.com"}}}})
		case "/api/center/user-migration/delete":
			var req remoteUserMigrationRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			sourceDeleteTenant = req.TenantID
			sourceDeleted = append(sourceDeleted, req.Emails...)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer sourceServer.Close()
	targetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/center/user-migration/import" {
			http.NotFound(w, r)
			return
		}
		var req remoteUserMigrationRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		targetImportTenant = req.TenantID
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer targetServer.Close()

	sourceHub := &store.HubInstance{ID: "hub_source", OwnerEmail: "owner-a@example.com", Name: "Source", BaseURL: sourceServer.URL, Status: "online", CapabilitiesJSON: `{"user_emails":["xx@qianxin.com","keep@qianxin.com"],"supports_user_data_migration":true}`, HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now}
	targetHub := &store.HubInstance{ID: "hub_target", OwnerEmail: "owner-b@example.com", Name: "Target", BaseURL: targetServer.URL, Status: "online", CapabilitiesJSON: `{"user_emails":[],"supports_user_data_migration":true}`, HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{sourceHub, targetHub} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: primaryUserLinkID(sourceHub.ID, "xx@qianxin.com"), HubID: sourceHub.ID, Email: "xx@qianxin.com", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed source inventory: %v", err)
	}

	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	cleanup, err := svc.prepareLocalUserMigration(ctx, []userMigrationSource{{HubID: sourceHub.ID, TenantID: "tenant_source", Emails: []string{"xx@qianxin.com"}}}, targetHub.ID, "tenant_target")
	if err != nil {
		t.Fatalf("prepareLocalUserMigration: %v", err)
	}
	if err := cleanup(ctx); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if len(sourceDeleted) != 1 || sourceDeleted[0] != "xx@qianxin.com" {
		t.Fatalf("expected source delete call for migrated user, got %+v", sourceDeleted)
	}
	if sourceExportTenant != "tenant_source" || sourceDeleteTenant != "tenant_source" || targetImportTenant != "tenant_target" {
		t.Fatalf("expected source/target tenants propagated, export=%q delete=%q import=%q", sourceExportTenant, sourceDeleteTenant, targetImportTenant)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "xx@qianxin.com")
	if err != nil {
		t.Fatalf("ListByEmail: %v", err)
	}
	for _, link := range links {
		if link.HubID == sourceHub.ID {
			t.Fatalf("expected source inventory removed after cleanup, got %+v", links)
		}
	}
	stored, err := st.Hubs.GetByID(ctx, sourceHub.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if strings.Contains(stored.CapabilitiesJSON, "xx@qianxin.com") || !strings.Contains(stored.CapabilitiesJSON, "keep@qianxin.com") {
		t.Fatalf("expected source capability inventory to remove only migrated user, caps=%s", stored.CapabilitiesJSON)
	}
}
func TestLocalUserMigrationCleanupRemovesOnlySourceTenantInventory(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()

	sourceServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/center/user-migration/export":
			_ = json.NewEncoder(w).Encode(remoteUserMigrationExportResponse{Users: []json.RawMessage{json.RawMessage(`{"tenant_id":"tenant_source","user":{"id":"u1","tenant_id":"tenant_source","email":"same@example.com"}}`)}})
		case "/api/center/user-migration/delete":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer sourceServer.Close()
	targetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/center/user-migration/import" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer targetServer.Close()

	sourceHub := &store.HubInstance{ID: "hub_source", OwnerEmail: "owner-a@example.com", Name: "Source", BaseURL: sourceServer.URL, Status: "online", CapabilitiesJSON: `{"tenant_user_emails":{"tenant_source":["same@example.com","source-keep@example.com"],"tenant_other":["same@example.com"]},"supports_user_data_migration":true}`, HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now}
	targetHub := &store.HubInstance{ID: "hub_target", OwnerEmail: "owner-b@example.com", Name: "Target", BaseURL: targetServer.URL, Status: "online", CapabilitiesJSON: `{"supports_user_data_migration":true}`, HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now}
	for _, hub := range []*store.HubInstance{sourceHub, targetHub} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	for _, link := range []*store.HubUserLink{
		{ID: primaryUserLinkIDForTenant(sourceHub.ID, "tenant_source", "same@example.com"), HubID: sourceHub.ID, TenantID: "tenant_source", Email: "same@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: primaryUserLinkIDForTenant(sourceHub.ID, "tenant_other", "same@example.com"), HubID: sourceHub.ID, TenantID: "tenant_other", Email: "same@example.com", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed source inventory: %v", err)
		}
	}

	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	cleanup, err := svc.prepareLocalUserMigration(ctx, []userMigrationSource{{HubID: sourceHub.ID, TenantID: "tenant_source", Emails: []string{"same@example.com"}}}, targetHub.ID, "tenant_target")
	if err != nil {
		t.Fatalf("prepareLocalUserMigration: %v", err)
	}
	if err := cleanup(ctx); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	stored, err := st.Hubs.GetByID(ctx, sourceHub.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	caps := map[string]any{}
	if err := json.Unmarshal([]byte(stored.CapabilitiesJSON), &caps); err != nil {
		t.Fatalf("decode caps: %v", err)
	}
	byTenant := tenantUserEmailCapabilityMap(caps)
	if !reflect.DeepEqual(byTenant["tenant_source"], []string{"source-keep@example.com"}) || !reflect.DeepEqual(byTenant["tenant_other"], []string{"same@example.com"}) {
		t.Fatalf("expected cleanup to remove only source tenant inventory, got %#v caps=%s", byTenant, stored.CapabilitiesJSON)
	}
}

func TestCollectUserMigrationSourcesFallsBackToHeartbeatInventory(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()

	for _, hub := range []*store.HubInstance{
		{ID: "hub_source", OwnerEmail: "owner-a@example.com", Name: "Source", BaseURL: "https://source.example.com", Status: "online", CapabilitiesJSON: `{"user_emails":["old@qianxin.com"],"supports_user_data_migration":true}`, HubSecretHash: hashToken("secret-a"), CreatedAt: now, UpdatedAt: now},
		{ID: "hub_target", OwnerEmail: "owner-b@example.com", Name: "Target", BaseURL: "https://target.example.com", Status: "online", CapabilitiesJSON: `{"user_emails":[],"supports_user_data_migration":true}`, HubSecretHash: hashToken("secret-b"), CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.Hubs.Create(ctx, hub); err != nil {
			t.Fatalf("create hub %s: %v", hub.ID, err)
		}
	}
	if err := st.HubUserLinks.Upsert(ctx, &store.HubUserLink{ID: adminUserLinkID("old@qianxin.com"), HubID: "hub_target", Email: "old@qianxin.com", IsDefault: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed admin override: %v", err)
	}

	sources, err := svc.collectUserMigrationSources(ctx, "*@qianxin.com", "", "hub_target", "")
	if err != nil {
		t.Fatalf("collectUserMigrationSources: %v", err)
	}
	if len(sources) != 1 || sources[0].HubID != "hub_source" || len(sources[0].Emails) != 1 || sources[0].Emails[0] != "old@qianxin.com" {
		t.Fatalf("expected heartbeat inventory source for historical migration repair, got %+v", sources)
	}
}
func TestHeartbeatUserEmailInventoryMakesScatteredUsersDiscoverable(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	mailer := &testMailer{}
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")

	register := func(owner, name, baseURL string) *RegisterHubResult {
		result, err := hubService.RegisterHub(ctx, RegisterHubRequest{
			OwnerEmail:     owner,
			Name:           name,
			BaseURL:        baseURL,
			Visibility:     "private",
			EnrollmentMode: "open",
		})
		if err != nil {
			t.Fatalf("RegisterHub %s: %v", name, err)
		}
		if err := hubService.ConfirmRegistration(ctx, tokenFromURL(mailer.lastConfirmURL)); err != nil {
			t.Fatalf("ConfirmRegistration %s: %v", name, err)
		}
		return result
	}

	hubA := register("owner-a@example.com", "Papers", "https://hub.mypapers.top")
	hubB := register("owner-b@example.com", "Maclaw", "https://hub.maclaw.top")

	if err := hubService.HeartbeatHubWithSecret(ctx, hubA.HubID, hubA.HubSecret, nil, &HeartbeatHubUpdate{
		BaseURL:        "https://hub.mypapers.top",
		Visibility:     "private",
		EnrollmentMode: "open",
		Capabilities:   map[string]any{"user_emails": []any{"alice@qianxin.com", "bob@qianxin.com"}},
	}); err != nil {
		t.Fatalf("HeartbeatHubWithSecret hubA: %v", err)
	}
	if err := hubService.HeartbeatHubWithSecret(ctx, hubB.HubID, hubB.HubSecret, nil, &HeartbeatHubUpdate{
		BaseURL:        "https://hub.maclaw.top",
		Visibility:     "private",
		EnrollmentMode: "open",
		Capabilities:   map[string]any{"user_emails": []any{"alice@qianxin.com"}},
	}); err != nil {
		t.Fatalf("HeartbeatHubWithSecret hubB: %v", err)
	}

	inventoryLinks, err := st.HubUserLinks.ListByEmail(ctx, "alice@qianxin.com")
	if err != nil {
		t.Fatalf("ListByEmail alice inventory: %v", err)
	}
	for _, link := range inventoryLinks {
		if link != nil && link.IsDefault {
			t.Fatalf("inventory links should not claim default ownership, got %+v", inventoryLinks)
		}
	}

	entryService := entry.NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs)
	result, err := entryService.ResolveAdminByEmailPattern(ctx, "*@qianxin.com")
	if err != nil {
		t.Fatalf("ResolveAdminByEmailPattern: %v", err)
	}
	if result.Mode != "multiple" || !resultHasHub(result, hubA.HubID) || !resultHasHub(result, hubB.HubID) {
		t.Fatalf("expected scattered qianxin users on both hubs, got %+v", result)
	}

	if _, err := hubService.MigrateUser(ctx, MigrateUserRequest{Email: "*@qianxin.com", ToHubID: hubB.HubID}); err != nil {
		t.Fatalf("MigrateUser pattern: %v", err)
	}
	if err := hubService.HeartbeatHubWithSecret(ctx, hubA.HubID, hubA.HubSecret, nil, &HeartbeatHubUpdate{
		BaseURL:        "https://hub.mypapers.top",
		Visibility:     "private",
		EnrollmentMode: "open",
		Capabilities:   map[string]any{"user_emails": []any{"alice@qianxin.com", "bob@qianxin.com"}},
	}); err != nil {
		t.Fatalf("HeartbeatHubWithSecret source after migration: %v", err)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "bob@qianxin.com")
	if err != nil {
		t.Fatalf("ListByEmail bob: %v", err)
	}
	for _, link := range links {
		if link != nil && link.HubID == hubA.HubID && !isOwnerLink(link) {
			t.Fatalf("expected migrated user to leave source hub only after target override is written, got %+v", links)
		}
	}
}

func resultHasHub(result *entry.ResolveResult, hubID string) bool {
	if result == nil {
		return false
	}
	for _, hub := range result.Hubs {
		if hub.HubID == hubID {
			return true
		}
	}
	return false
}

func TestHeartbeatSyncsTenantDomainRoutes(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	sync := &fakeSyncRecorder{}
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	hubService.SetSyncRecorder(sync)
	ctx := context.Background()
	now := time.Now()

	result, err := hubService.RegisterHub(ctx, RegisterHubRequest{OwnerEmail: "owner@example.com", Name: "Tenant Domain Hub", BaseURL: "https://hub.example.com", Visibility: "shared"})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	hub.Status = "online"
	hub.HubSecretHash = hashToken(result.HubSecret)
	if err := st.Hubs.UpdateRegistration(ctx, hub); err != nil {
		t.Fatalf("activate hub: %v", err)
	}
	staleRouteID := tenantDomainRouteID(result.HubID, "tenant_a", 1)
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: staleRouteID, HubID: result.HubID, TenantID: "tenant_a", Domain: "old.example", Enabled: true, Priority: 201, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed stale tenant route: %v", err)
	}

	if err := hubService.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, &HeartbeatHubUpdate{
		BaseURL:    "https://hub.example.com",
		Visibility: "shared",
		Capabilities: map[string]any{
			"tenant_domains": map[string]any{
				"tenant_a": []any{"Acme.Example"},
				"tenant_b": []any{"Beta.Example"},
			},
			"tenant_domain_source": "configured",
		},
	}); err != nil {
		t.Fatalf("HeartbeatHubWithSecret: %v", err)
	}

	routes, err := st.HubDomainRoutes.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll routes: %v", err)
	}
	byTenant := map[string]string{}
	for _, route := range routes {
		if route.HubID != result.HubID || route.TenantID == "" {
			continue
		}
		byTenant[route.TenantID] = route.Domain
		if route.ID == staleRouteID {
			t.Fatalf("expected stale tenant route to be removed, got %+v", routes)
		}
	}
	if byTenant["tenant_a"] != "acme.example" || byTenant["tenant_b"] != "beta.example" {
		t.Fatalf("unexpected tenant routes: %+v", routes)
	}
	deletedStale := false
	for _, routeID := range sync.deletedHubRoutes {
		if routeID == staleRouteID {
			deletedStale = true
		}
	}
	if !deletedStale {
		t.Fatalf("expected HA delete for stale tenant route, got %+v", sync.deletedHubRoutes)
	}
	appendedTenants := map[string]string{}
	for _, route := range sync.appendedHubRoutes {
		if route != nil && route.TenantID != "" {
			appendedTenants[route.TenantID] = route.Domain
		}
	}
	if appendedTenants["tenant_a"] != "acme.example" || appendedTenants["tenant_b"] != "beta.example" {
		t.Fatalf("expected HA append for tenant routes, got %+v", sync.appendedHubRoutes)
	}
}

func TestSyncDomainRoutesUsesScopedRouteLookup(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	routes := &countingHubDomainRouteRepo{HubDomainRouteRepository: st.HubDomainRoutes}
	sync := &fakeSyncRecorder{}
	svc := NewService(st.Hubs, st.HubUserLinks, routes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetSyncRecorder(sync)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_route_scoped", OwnerEmail: "owner@example.com", Name: "Route Scoped", BaseURL: "https://route.example.com", Status: "online", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	staleID := domainRouteID(hub.ID, 7)
	adminID := adminDomainRouteID("admin.example")
	for _, route := range []*store.HubDomainRoute{
		{ID: staleID, HubID: hub.ID, Domain: "old.example", Enabled: true, Priority: 107, CreatedAt: now, UpdatedAt: now},
		{ID: adminID, HubID: hub.ID, Domain: "admin.example", Enabled: true, Priority: 0, CreatedAt: now, UpdatedAt: now},
		{ID: domainRouteID("other_hub", 0), HubID: "other_hub", Domain: "other.example", Enabled: true, Priority: 100, CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.HubDomainRoutes.Upsert(ctx, route); err != nil {
			t.Fatalf("seed route %s: %v", route.ID, err)
		}
	}

	if err := svc.syncDomainRoutes(ctx, hub, []string{"new.example"}, now.Add(time.Minute)); err != nil {
		t.Fatalf("syncDomainRoutes: %v", err)
	}
	if got := routes.ListAllCalls(); got != 0 {
		t.Fatalf("route ListAll calls = %d, want 0", got)
	}
	if got := routes.ListByHubIDCalls(); got != 1 {
		t.Fatalf("route ListByHubID calls = %d, want 1", got)
	}
	if len(sync.deletedHubRoutes) != 1 || sync.deletedHubRoutes[0] != staleID {
		t.Fatalf("deleted routes = %+v, want %s", sync.deletedHubRoutes, staleID)
	}
	// HB-3: an unchanged admin route is preserved untouched — it stays in the
	// table (not deleted) and is not re-appended to HA on every heartbeat.
	allRoutes, err := st.HubDomainRoutes.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll routes: %v", err)
	}
	foundAdmin := false
	for _, route := range allRoutes {
		if route != nil && route.ID == adminID {
			foundAdmin = true
		}
	}
	if !foundAdmin {
		t.Fatalf("admin route was not preserved: %+v", allRoutes)
	}
	for _, route := range sync.appendedHubRoutes {
		if route != nil && route.ID == adminID {
			t.Fatalf("unchanged admin route must not be re-appended to HA: %+v", sync.appendedHubRoutes)
		}
	}
}

func TestDisabledHubStaysDisabledAfterHeartbeat(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()

	result, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail:     "owner@example.com",
		Name:           "Disable Me",
		BaseURL:        "https://disabled.example.com",
		Host:           "disabled.example.com",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	token := tokenFromURL(mailer.lastConfirmURL)
	if err := hubService.ConfirmRegistration(ctx, token); err != nil {
		t.Fatalf("ConfirmRegistration: %v", err)
	}

	if err := hubService.DisableHub(ctx, result.HubID, "maintenance"); err != nil {
		t.Fatalf("DisableHub: %v", err)
	}

	if err := hubService.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, nil); err != ErrHubDisabled {
		t.Fatalf("expected ErrHubDisabled, got %v", err)
	}

	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub == nil {
		t.Fatal("expected hub to exist")
	}
	if !hub.IsDisabled {
		t.Fatalf("expected hub to remain disabled, got %+v", hub)
	}
	if hub.Status != "disabled" {
		t.Fatalf("expected disabled status after heartbeat, got %+v", hub)
	}
}

func TestDisabledHubCannotReregister(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()

	result, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_disabled_again",
		OwnerEmail:     "owner@example.com",
		Name:           "Disable Again",
		BaseURL:        "https://disabled.example.com",
		Host:           "disabled.example.com",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}

	token := tokenFromURL(mailer.lastConfirmURL)
	if err := hubService.ConfirmRegistration(ctx, token); err != nil {
		t.Fatalf("ConfirmRegistration: %v", err)
	}
	if err := hubService.DisableHub(ctx, result.HubID, "maintenance"); err != nil {
		t.Fatalf("DisableHub: %v", err)
	}

	_, err = hubService.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_disabled_again",
		OwnerEmail:     "owner@example.com",
		RecoverySecret: result.HubSecret,
		Name:           "Disable Again",
		BaseURL:        "https://disabled.example.com",
		Host:           "disabled.example.com",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != ErrHubDisabled {
		t.Fatalf("expected ErrHubDisabled, got %v", err)
	}
}

func TestDeleteHubRemovesRegistrationAndLinks(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()

	result, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail:     "owner@example.com",
		Name:           "Delete Me",
		BaseURL:        "https://delete.example.com",
		Host:           "delete.example.com",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}

	if err := hubService.DeleteHub(ctx, result.HubID); err != nil {
		t.Fatalf("DeleteHub: %v", err)
	}

	hub, err := st.Hubs.GetByID(ctx, result.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub != nil {
		t.Fatalf("expected hub to be deleted, got %+v", hub)
	}

	link, err := st.HubUserLinks.GetDefaultByEmail(ctx, "owner@example.com")
	if err != nil {
		t.Fatalf("GetDefaultByEmail: %v", err)
	}
	if link != nil {
		t.Fatalf("expected default link to be removed, got %+v", link)
	}

	if err := hubService.HeartbeatHubWithSecret(ctx, result.HubID, result.HubSecret, nil, nil); err != ErrHubUnauthorized {
		t.Fatalf("expected deleted hub heartbeat to be unauthorized, got %v", err)
	}
}

func TestRegisterHubReusesExistingInstallationID(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()

	first, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_same_machine",
		OwnerEmail:     "owner@example.com",
		Name:           "Original Hub",
		BaseURL:        "https://first.example.com",
		Host:           "first.example.com",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("first RegisterHub: %v", err)
	}

	second, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_same_machine",
		OwnerEmail:     "owner@example.com",
		RecoverySecret: first.HubSecret,
		Name:           "Renamed Hub",
		BaseURL:        "https://second.example.com",
		Host:           "second.example.com",
		Port:           9494,
		Visibility:     "shared",
		EnrollmentMode: "approval",
	})
	if err != nil {
		t.Fatalf("second RegisterHub: %v", err)
	}

	if first.HubID != second.HubID {
		t.Fatalf("expected duplicate registration to reuse hub id, got %q and %q", first.HubID, second.HubID)
	}
	if first.HubSecret == second.HubSecret {
		t.Fatalf("expected registration secret to rotate on re-register")
	}

	hubs, err := st.Hubs.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}
	if len(hubs) != 1 {
		t.Fatalf("expected a single hub row after duplicate registration, got %d", len(hubs))
	}
	hub := hubs[0]
	if hub.Name != "Renamed Hub" || hub.BaseURL != "https://second.example.com" || hub.Host != "second.example.com" || hub.Port != 9494 {
		t.Fatalf("expected latest registration to update hub metadata, got %+v", hub)
	}
	if hub.InstallationID != "inst_same_machine" {
		t.Fatalf("expected installation id to persist, got %+v", hub)
	}
}

func TestRegisterHubReRegisterPreservesPublicSignupWhenOmitted(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()

	first, err := hubService.RegisterHub(ctx, RegisterHubRequest{InstallationID: "inst_public_reregister", OwnerEmail: "owner@example.com", Name: "Public Hub", BaseURL: "https://public.example.com", Visibility: "shared", EnrollmentMode: "open", AcceptPublicSignup: boolPtr(true)})
	if err != nil {
		t.Fatalf("first RegisterHub: %v", err)
	}
	if _, err := hubService.RegisterHub(ctx, RegisterHubRequest{InstallationID: "inst_public_reregister", OwnerEmail: "owner@example.com", RecoverySecret: first.HubSecret, Name: "Public Hub Renamed", BaseURL: "https://public-renamed.example.com", Visibility: "shared", EnrollmentMode: "approval"}); err != nil {
		t.Fatalf("second RegisterHub: %v", err)
	}
	hub, err := st.Hubs.GetByID(ctx, first.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub == nil || !hub.AcceptPublicSignup {
		t.Fatalf("re-register without accept_public_signup should preserve true, got %+v", hub)
	}
}

func TestRegisterHubReusesExistingEndpointWithoutInstallationID(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()

	first, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail:     "owner@example.com",
		Name:           "Original Hub",
		BaseURL:        "http://41.10.1.7:9399/",
		Host:           "41.10.1.7",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("first RegisterHub: %v", err)
	}

	second, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail:     "owner@example.com",
		RecoverySecret: first.HubSecret,
		Name:           "Renamed Hub",
		BaseURL:        "http://41.10.1.7:9399",
		Host:           "41.10.1.7",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("second RegisterHub: %v", err)
	}

	if first.HubID != second.HubID {
		t.Fatalf("expected endpoint re-registration to reuse hub id, got %q and %q", first.HubID, second.HubID)
	}
	hubs, err := st.Hubs.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}
	if len(hubs) != 1 {
		t.Fatalf("expected a single hub row after endpoint duplicate registration, got %d", len(hubs))
	}
	if hubs[0].Name != "Renamed Hub" || hubs[0].BaseURL != "http://41.10.1.7:9399" || hubs[0].Host != "41.10.1.7" || hubs[0].Port != 9399 {
		t.Fatalf("expected endpoint registration to update hub metadata, got %+v", hubs[0])
	}
}

func TestRegisterHubEndpointDedupesCaseVariants(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()

	first, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail:     "owner@example.com",
		Name:           "Original Hub",
		BaseURL:        "HTTP://Hub.Example.COM:9399/",
		Host:           "Hub.Example.COM",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("first RegisterHub: %v", err)
	}
	second, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail:     "owner@example.com",
		RecoverySecret: first.HubSecret,
		Name:           "Renamed Hub",
		BaseURL:        "http://hub.example.com:9399",
		Host:           "hub.example.com",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("second RegisterHub: %v", err)
	}
	if first.HubID != second.HubID {
		t.Fatalf("expected case variant endpoint to reuse hub id, got %q and %q", first.HubID, second.HubID)
	}
	hub, err := st.Hubs.GetByID(ctx, first.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub == nil || hub.Host != "hub.example.com" || hub.BaseURL != "http://hub.example.com:9399" {
		t.Fatalf("expected normalized endpoint fields, got %+v", hub)
	}
}

func TestRegisterHubEndpointDedupesConcurrentRequests(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()

	const attempts = 12
	var wg sync.WaitGroup
	errs := make(chan error, attempts)
	ids := make(chan string, attempts)
	initial, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail: "owner@example.com", Name: "Hub 00", BaseURL: "http://41.10.1.7:9399", Host: "41.10.1.7", Port: 9399, Visibility: "private", EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("initial RegisterHub: %v", err)
	}
	ids <- initial.HubID
	for i := 1; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			result, err := hubService.RegisterHub(ctx, RegisterHubRequest{
				OwnerEmail:     "owner@example.com",
				RecoverySecret: initial.HubSecret,
				Name:           fmt.Sprintf("Hub %02d", i),
				BaseURL:        "http://41.10.1.7:9399",
				Host:           "41.10.1.7",
				Port:           9399,
				Visibility:     "private",
				EnrollmentMode: "open",
			})
			if err != nil {
				errs <- err
				return
			}
			ids <- result.HubID
		}(i)
	}
	wg.Wait()
	close(errs)
	close(ids)
	for err := range errs {
		t.Fatalf("RegisterHub: %v", err)
	}

	seenIDs := map[string]bool{}
	for id := range ids {
		seenIDs[id] = true
	}
	if len(seenIDs) != 1 {
		t.Fatalf("expected all concurrent registrations to reuse one hub id, got %+v", seenIDs)
	}
	hubs, err := st.Hubs.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}
	if len(hubs) != 1 {
		t.Fatalf("expected a single hub row after concurrent registration, got %d", len(hubs))
	}
}

type conflictingCreateHubRepo struct {
	store.HubRepository
	t    *testing.T
	once sync.Once
}

func (r *conflictingCreateHubRepo) Create(ctx context.Context, hub *store.HubInstance) error {
	r.once.Do(func() {
		competing := *hub
		competing.ID = "hub_competing_endpoint"
		competing.Name = "Competing Hub"
		if err := r.HubRepository.Create(ctx, &competing); err != nil {
			r.t.Fatalf("seed competing hub: %v", err)
		}
	})
	return fmt.Errorf("constraint failed: UNIQUE constraint failed: hub_instances.host, hub_instances.port")
}

func TestRegisterHubEndpointConflictRetriesAsReregistration(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	repo := &conflictingCreateHubRepo{HubRepository: st.Hubs, t: t}
	hubService := NewService(repo, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()

	if err := st.Hubs.Create(ctx, &store.HubInstance{ID: "hub_competing_endpoint", OwnerEmail: "owner@example.com", Name: "Competing Hub", BaseURL: "http://41.10.1.7:9399", Host: "41.10.1.7", Port: 9399, Status: "pending_confirmation", HubSecretHash: hashToken("existing-secret"), CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatalf("seed competing hub: %v", err)
	}
	result, err := hubService.RegisterHub(ctx, RegisterHubRequest{OwnerEmail: "owner@example.com", RecoverySecret: "existing-secret", Name: "Recovered Hub", BaseURL: "http://41.10.1.7:9399", Host: "41.10.1.7", Port: 9399, Visibility: "private", EnrollmentMode: "open"})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	if result.HubID != "hub_competing_endpoint" {
		t.Fatalf("expected registration to recover existing competing hub, got %q", result.HubID)
	}
	hubs, err := st.Hubs.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}
	if len(hubs) != 1 || hubs[0].Name != "Recovered Hub" {
		t.Fatalf("expected competing hub to be updated in place, got %+v", hubs)
	}
}

func TestRegisterHubGenericConstraintDoesNotRetryAsReregistration(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("constraint failed: NOT NULL constraint failed: hub_instances.owner_email"),
		fmt.Errorf("constraint failed: CHECK constraint failed: hub_instances"),
	} {
		if isUniqueConstraintError(err) {
			t.Fatalf("generic constraint should not be treated as unique conflict: %v", err)
		}
	}
	if !isUniqueConstraintError(fmt.Errorf("constraint failed: UNIQUE constraint failed: hub_instances.host, hub_instances.port")) {
		t.Fatalf("unique constraint should be detected")
	}
}

func TestRegisterHubKeepsRecentConfirmationLinksValid(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	mailer := &testMailer{}
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, mailer, "http://127.0.0.1:9388")
	ctx := context.Background()

	first, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_retry_confirmation",
		OwnerEmail:     "owner@example.com",
		Name:           "Retry Hub",
		BaseURL:        "https://retry.example.com",
		Host:           "retry.example.com",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("first RegisterHub: %v", err)
	}
	firstToken := tokenFromURL(mailer.lastConfirmURL)

	second, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		InstallationID: "inst_retry_confirmation",
		OwnerEmail:     "owner@example.com",
		RecoverySecret: first.HubSecret,
		Name:           "Retry Hub",
		BaseURL:        "https://retry.example.com",
		Host:           "retry.example.com",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("second RegisterHub: %v", err)
	}
	if first.HubID != second.HubID {
		t.Fatalf("expected same hub id, got %q and %q", first.HubID, second.HubID)
	}

	if err := hubService.ConfirmRegistration(ctx, firstToken); err != nil {
		t.Fatalf("ConfirmRegistration with earlier token: %v", err)
	}

	hub, err := st.Hubs.GetByID(ctx, first.HubID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if hub == nil || hub.Status != "online" {
		t.Fatalf("expected hub to be online after confirming earlier token, got %+v", hub)
	}
}

func boolPtr(v bool) *bool { return &v }

func TestDeleteHubSyncsHubUserLinkDeletes(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	sync := &fakeSyncRecorder{}
	hubService := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	hubService.SetSyncRecorder(sync)
	ctx := context.Background()

	result, err := hubService.RegisterHub(ctx, RegisterHubRequest{
		OwnerEmail:     "owner@example.com",
		Name:           "Delete Sync",
		BaseURL:        "https://delete-sync.example.com",
		Host:           "delete-sync.example.com",
		Port:           9399,
		Visibility:     "private",
		EnrollmentMode: "open",
	})
	if err != nil {
		t.Fatalf("RegisterHub: %v", err)
	}
	now := time.Now()
	routeID := tenantDomainRouteID(result.HubID, "tenant_delete", 37)
	if err := st.HubDomainRoutes.Upsert(ctx, &store.HubDomainRoute{ID: routeID, HubID: result.HubID, TenantID: "tenant_delete", Domain: "delete-sync.example.com", Enabled: true, Priority: 237, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("seed tenant route: %v", err)
	}

	if err := hubService.DeleteHub(ctx, result.HubID); err != nil {
		t.Fatalf("DeleteHub: %v", err)
	}

	if len(sync.deletedHubLinks) != 1 || sync.deletedHubLinks[0] != primaryOwnerLinkID(result.HubID) {
		t.Fatalf("unexpected deleted hub links: %+v", sync.deletedHubLinks)
	}
	if len(sync.deletedHubInstances) != 1 || sync.deletedHubInstances[0] != result.HubID {
		t.Fatalf("unexpected deleted hub instances: %+v", sync.deletedHubInstances)
	}
	if len(sync.deletedHubRoutes) != 1 || sync.deletedHubRoutes[0] != routeID {
		t.Fatalf("unexpected deleted hub routes: %+v", sync.deletedHubRoutes)
	}
}

func TestReadLimitedHubResponseRejectsOversizedBody(t *testing.T) {
	body, err := readLimitedHubResponse(strings.NewReader("abcdef"), 5)
	if err == nil {
		t.Fatalf("expected oversized response error, got body %q", string(body))
	}
	if !strings.Contains(err.Error(), "exceeds 5 bytes") {
		t.Fatalf("unexpected error: %v", err)
	}

	body, err = readLimitedHubResponse(strings.NewReader("abcde"), 5)
	if err != nil {
		t.Fatalf("read within limit: %v", err)
	}
	if string(body) != "abcde" {
		t.Fatalf("body = %q, want abcde", string(body))
	}
}

func TestReconcileStaleUserRoutesRemovesOnlyConfirmedScopedRoutes(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()

	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/center/user-exists" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Email    string `json:"email"`
			TenantID string `json:"tenant_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode probe: %v", err)
		}
		exists := req.Email != "stale@example.com" || req.TenantID != "tenant_a"
		_ = json.NewEncoder(w).Encode(map[string]bool{"exists": exists})
	}))
	t.Cleanup(remote.Close)

	hub := &store.HubInstance{ID: "hub_reconcile", OwnerEmail: "owner@example.com", Name: "Reconcile", BaseURL: remote.URL, Status: "online", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	links := []*store.HubUserLink{
		{ID: primaryUserLinkIDForTenant(hub.ID, "tenant_a", "stale@example.com"), HubID: hub.ID, TenantID: "tenant_a", Email: "stale@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: primaryUserLinkIDForTenant(hub.ID, "tenant_b", "stale@example.com"), HubID: hub.ID, TenantID: "tenant_b", Email: "stale@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: primaryUserLinkIDForTenant(hub.ID, "tenant_a", "keep@example.com"), HubID: hub.ID, TenantID: "tenant_a", Email: "keep@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: adminUserLinkIDForTenant("tenant_a", "admin@example.com"), HubID: hub.ID, TenantID: "tenant_a", Email: "admin@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: primaryOwnerLinkID(hub.ID), HubID: hub.ID, Email: "owner@example.com", CreatedAt: now, UpdatedAt: now},
	}
	for _, link := range links {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed link %s: %v", link.ID, err)
		}
	}

	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	result, err := svc.ReconcileStaleUserRoutes(ctx)
	if err != nil {
		t.Fatalf("ReconcileStaleUserRoutes: %v", err)
	}
	if result.Checked != 3 || result.Cleaned != 1 || result.Skipped != 2 || result.Failed != 0 {
		t.Fatalf("unexpected reconciliation result: %+v", result)
	}
	remaining, err := st.HubUserLinks.ListByEmail(ctx, "stale@example.com")
	if err != nil || len(remaining) != 1 || remaining[0].TenantID != "tenant_b" {
		t.Fatalf("expected only other-tenant route to remain, links=%+v err=%v", remaining, err)
	}
	for _, email := range []string{"keep@example.com", "admin@example.com", "owner@example.com"} {
		items, listErr := st.HubUserLinks.ListByEmail(ctx, email)
		if listErr != nil || len(items) != 1 {
			t.Fatalf("route %s should remain, links=%+v err=%v", email, items, listErr)
		}
	}
}

func TestReconcileStaleUserRoutesSkipsHubTenantAdminInventory(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]bool{"exists": false})
	}))
	t.Cleanup(remote.Close)
	hub := &store.HubInstance{ID: "hub_reconcile_admin", OwnerEmail: "owner@example.com", Name: "Reconcile Admin", BaseURL: remote.URL, Status: "online", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	admin := &store.HubUserLink{ID: hubTenantAdminLinkIDForTenant(hub.ID, "tenant_a", "admin@example.com"), HubID: hub.ID, TenantID: "tenant_a", Email: "admin@example.com", CreatedAt: now, UpdatedAt: now}
	if err := st.HubUserLinks.Upsert(ctx, admin); err != nil {
		t.Fatalf("seed Hub admin inventory: %v", err)
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	result, err := svc.ReconcileStaleUserRoutes(ctx)
	if err != nil {
		t.Fatalf("ReconcileStaleUserRoutes: %v", err)
	}
	if result.Checked != 0 || result.Cleaned != 0 || result.Skipped != 1 || result.Failed != 0 {
		t.Fatalf("Hub admin inventory must be skipped, got %+v", result)
	}
	links, err := st.HubUserLinks.ListByEmail(ctx, "admin@example.com")
	if err != nil || len(links) != 1 || !isHubTenantAdminLink(links[0]) {
		t.Fatalf("Hub admin inventory must remain after reconciliation, got %+v err=%v", links, err)
	}
}

func TestAdminDeleteEmailRoutesPreservesAdministratorIdentityInventory(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_admin_delete_roles", OwnerEmail: "owner@example.com", Name: "Delete Roles", BaseURL: "https://hub.example.com", Status: "online", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	links := []*store.HubUserLink{
		{ID: primaryUserLinkIDForTenant(hub.ID, "tenant_a", "shared@example.com"), HubID: hub.ID, TenantID: "tenant_a", Email: "shared@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: hubTenantAdminLinkIDForTenant(hub.ID, "tenant_a", "shared@example.com"), HubID: hub.ID, TenantID: "tenant_a", Email: "shared@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: adminUserLinkIDForTenant("tenant_b", "shared@example.com"), HubID: hub.ID, TenantID: "tenant_b", Email: "shared@example.com", CreatedAt: now, UpdatedAt: now},
	}
	for _, link := range links {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed link %s: %v", link.ID, err)
		}
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	deleted, err := svc.AdminDeleteEmailRoutes(ctx, "shared@example.com", hub.ID)
	if err != nil || deleted != 1 {
		t.Fatalf("expected only normal user route deleted, deleted=%d err=%v", deleted, err)
	}
	remaining, err := st.HubUserLinks.ListByEmail(ctx, "shared@example.com")
	if err != nil || len(remaining) != 2 {
		t.Fatalf("administrator inventories must remain, links=%+v err=%v", remaining, err)
	}
	for _, link := range remaining {
		if !isHubTenantAdminLink(link) && !isAdminUserLink(link) {
			t.Fatalf("unexpected remaining ordinary link: %+v", link)
		}
	}
}

func TestDashboardUserMetricsExcludeHubAdministratorInventory(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{ID: "hub_dashboard_roles", OwnerEmail: "owner@example.com", Name: "Dashboard Roles", BaseURL: "https://hub.example.com", Status: "online", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	links := []*store.HubUserLink{
		{ID: primaryUserLinkIDForTenant(hub.ID, "tenant_a", "member@example.com"), HubID: hub.ID, TenantID: "tenant_a", Email: "member@example.com", CreatedAt: now, UpdatedAt: now},
		{ID: hubTenantAdminLinkIDForTenant(hub.ID, "tenant_a", "admin@admin-only.example"), HubID: hub.ID, TenantID: "tenant_a", Email: "admin@admin-only.example", CreatedAt: now, UpdatedAt: now},
		{ID: primaryOwnerLinkID(hub.ID), HubID: hub.ID, Email: "owner@owner-only.example", CreatedAt: now, UpdatedAt: now},
	}
	for _, link := range links {
		if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
			t.Fatalf("seed link %s: %v", link.ID, err)
		}
	}
	counts, err := svc.dashboardUserCounts(ctx)
	if err != nil {
		t.Fatalf("dashboardUserCounts: %v", err)
	}
	if counts[hub.ID]["tenant_a"] != 1 || counts[hub.ID][""] != 1 {
		t.Fatalf("dashboard counts must include only normal users, got %+v", counts)
	}
	domains, err := svc.dashboardGuestDomains(ctx, hubOwnerEmails([]*store.HubInstance{hub}))
	if err != nil {
		t.Fatalf("dashboardGuestDomains: %v", err)
	}
	if got := domains[hub.ID]["tenant_a"]; len(got) != 1 || got[0] != "example.com" {
		t.Fatalf("dashboard domains must exclude role-only identities, got %+v", domains)
	}
}

func TestReconcileStaleUserRoutesKeepsRoutesWhenProbeFails(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "temporary failure", http.StatusServiceUnavailable)
	}))
	t.Cleanup(remote.Close)
	hub := &store.HubInstance{ID: "hub_unavailable", OwnerEmail: "owner@example.com", Name: "Unavailable", BaseURL: remote.URL, Status: "online", CreatedAt: now, UpdatedAt: now}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	link := &store.HubUserLink{ID: primaryUserLinkID(hub.ID, "keep@example.com"), HubID: hub.ID, Email: "keep@example.com", CreatedAt: now, UpdatedAt: now}
	if err := st.HubUserLinks.Upsert(ctx, link); err != nil {
		t.Fatalf("seed link: %v", err)
	}

	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	result, err := svc.ReconcileStaleUserRoutes(ctx)
	if err != nil {
		t.Fatalf("ReconcileStaleUserRoutes: %v", err)
	}
	if result.Checked != 1 || result.Cleaned != 0 || result.Failed != 1 {
		t.Fatalf("unexpected reconciliation result: %+v", result)
	}
	items, err := st.HubUserLinks.ListByEmail(ctx, "keep@example.com")
	if err != nil || len(items) != 1 {
		t.Fatalf("failed probe must preserve route, links=%+v err=%v", items, err)
	}
}

func TestSyncInvitationCodesReplicatesTenantRoute(t *testing.T) {
	provider := newTestStore(t)
	st := sqlite.NewStore(provider)
	ctx := context.Background()
	now := time.Now()
	hub := &store.HubInstance{
		ID:            "hub_tenant_invite",
		OwnerEmail:    "owner@example.com",
		Name:          "Tenant Hub",
		BaseURL:       "https://tenant.example.com",
		Status:        "online",
		HubSecretHash: hashToken("secret"),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := st.Hubs.Create(ctx, hub); err != nil {
		t.Fatalf("create hub: %v", err)
	}
	svc := NewService(st.Hubs, st.HubUserLinks, st.HubDomainRoutes, st.BlockedEmails, st.BlockedIPs, st.System, &testMailer{}, "http://127.0.0.1:9388")
	svc.SetInvitationCodeRoutes(st.InvitationCodeRoutes)
	syncer := &fakeSyncRecorder{}
	svc.SetSyncRecorder(syncer)

	if err := svc.SyncInvitationCodes(ctx, hub.ID, "secret", []string{"pnzpes758f"}, "vantagics", true); err != nil {
		t.Fatalf("sync: %v", err)
	}
	got, err := st.InvitationCodeRoutes.GetByCode(ctx, "PNZPES758F")
	if err != nil {
		t.Fatalf("get route: %v", err)
	}
	if got == nil || got.HubID != hub.ID || got.TenantID != "vantagics" {
		t.Fatalf("stored route = %+v", got)
	}
	if len(syncer.appendedInvitationCodes) != 1 || syncer.appendedInvitationCodes[0].TenantID != "vantagics" || syncer.appendedInvitationCodes[0].Code != "PNZPES758F" {
		t.Fatalf("ha append = %+v", syncer.appendedInvitationCodes)
	}

	if err := svc.SyncInvitationCodes(ctx, hub.ID, "secret", []string{"PNZPES758F"}, "vantagics", true); err != nil {
		t.Fatalf("resync: %v", err)
	}
	if len(syncer.appendedInvitationCodes) != 1 {
		t.Fatalf("unchanged route was replicated again: %+v", syncer.appendedInvitationCodes)
	}

	if err := svc.SyncInvitationCodes(ctx, hub.ID, "secret", []string{"PNZPES758F"}, "other_tenant", false); err != nil {
		t.Fatalf("replica sync: %v", err)
	}
	if len(syncer.appendedInvitationCodes) != 1 {
		t.Fatalf("replica write published a route: %+v", syncer.appendedInvitationCodes)
	}
	got, err = st.InvitationCodeRoutes.GetByCode(ctx, "PNZPES758F")
	if err != nil || got == nil || got.TenantID != "other_tenant" {
		t.Fatalf("replica route = %+v err=%v", got, err)
	}

	if err := svc.DeleteInvitationCodes(ctx, hub.ID, "secret", []string{"PNZPES758F"}, true, "User@Example.com"); err != nil {
		t.Fatalf("mark used: %v", err)
	}
	if err := svc.SyncInvitationCodes(ctx, hub.ID, "secret", []string{"PNZPES758F"}, "vantagics", true); err != nil {
		t.Fatalf("sync used code: %v", err)
	}
	got, err = st.InvitationCodeRoutes.GetByCode(ctx, "PNZPES758F")
	if err != nil || got == nil || got.UsedByEmail != "user@example.com" || got.TenantID != "other_tenant" {
		t.Fatalf("used route was reopened: %+v err=%v", got, err)
	}

	if err := svc.DeleteInvitationCodes(ctx, hub.ID, "secret", []string{"MISSINGCODE"}, true); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
	if len(syncer.deletedInvitationCodes) != 0 {
		t.Fatalf("missing route was replicated: %+v", syncer.deletedInvitationCodes)
	}
}
