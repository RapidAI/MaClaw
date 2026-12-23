package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type tenantScopedSystemSettings struct {
	tenantID string
	base     store.SystemSettingsRepository
}

// userReferralMetricSystemSettings carries the durable referral repository
// alongside the existing settings dependency. It keeps the metering API
// unchanged while letting its periodic flush record aggregate-only referral
// reward metrics without a database lookup on every request.
type userReferralMetricSystemSettings struct {
	store.SystemSettingsRepository
	repo    store.UserReferralRepository
	usage   store.LLMUsageRepository
	billing store.LLMBillingLedgerRepository
	reports store.LLMUsageReportRepository
}

// WrapSystemSettingsWithLLMRepositories attaches the SQL usage, billing-ledger
// and usage-report repositories to a settings repository. The HTTP router
// wraps request-scoped settings with the same repositories; background workers
// that bypass the router (official billing reconciliation, registry
// maintenance) must reuse this wrapper or the durable settlement mirror,
// usage-record and outbox writes silently degrade to no-ops.
func WrapSystemSettingsWithLLMRepositories(system store.SystemSettingsRepository, referrals store.UserReferralRepository, usage store.LLMUsageRepository, billing store.LLMBillingLedgerRepository, reports store.LLMUsageReportRepository) store.SystemSettingsRepository {
	if system == nil {
		return nil
	}
	return userReferralMetricSystemSettings{
		SystemSettingsRepository: system,
		repo:                     referrals,
		usage:                    usage,
		billing:                  billing,
		reports:                  reports,
	}
}

func (s userReferralMetricSystemSettings) UserReferralMetricRepository() store.UserReferralRepository {
	return s.repo
}

func (s userReferralMetricSystemSettings) LLMUsageRepository() store.LLMUsageRepository {
	return s.usage
}

func (s userReferralMetricSystemSettings) LLMBillingLedgerRepository() store.LLMBillingLedgerRepository {
	return s.billing
}

// MutateSetting forwards the transactional row mutation to the wrapped
// repository so a settings row can be read and written in one transaction.
//
// A wrapped repository that cannot mutate a row in one transaction (a test
// double, an in-memory settings store) degrades to a read-then-write instead
// of failing: the wrapper always satisfies the mutator interface, so a hard
// error here would break every caller that only needs the row to be written.
func (s userReferralMetricSystemSettings) MutateSetting(ctx context.Context, key string, mutate func(current string) (string, error)) (string, error) {
	mutator, ok := s.SystemSettingsRepository.(llmservice.SettingsRowMutator)
	if !ok {
		return mutateSettingWithoutTransaction(ctx, s.SystemSettingsRepository, key, mutate)
	}
	return mutator.MutateSetting(ctx, key, mutate)
}

// mutateSettingWithoutTransaction reads a settings row, hands it to mutate,
// and writes the result back. It is the degraded path of the transactional
// row mutation.
func mutateSettingWithoutTransaction(ctx context.Context, system store.SystemSettingsRepository, key string, mutate func(current string) (string, error)) (string, error) {
	if system == nil {
		return "", errors.New("settings repository is not available")
	}
	if mutate == nil {
		return "", errors.New("settings mutation is not available")
	}
	current, err := system.Get(ctx, key)
	if err != nil {
		return "", err
	}
	next, err := mutate(current)
	if err != nil {
		return "", err
	}
	if err := system.Set(ctx, key, next); err != nil {
		return "", err
	}
	return next, nil
}

// LLMUsageReportRepository forwards the usage-report repository to the
// tenant scope, so a tenant-scoped request reaches the same tables as the
// default tenant.
func (s userReferralMetricSystemSettings) LLMUsageReportRepository() store.LLMUsageReportRepository {
	provider, ok := s.SystemSettingsRepository.(llmUsageReportRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.LLMUsageReportRepository()
}

// LLMServiceRegistryRepository forwards the service-registry repository of the
// wrapped scope, so a tenant-scoped request reaches the same tables as the
// default tenant.
func (s userReferralMetricSystemSettings) LLMServiceRegistryRepository() store.LLMServiceRegistryRepository {
	provider, ok := s.SystemSettingsRepository.(llmServiceRegistryRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.LLMServiceRegistryRepository()
}

// LLMEndpointAccessLogRepository forwards the access-log repository of the
// wrapped scope, so a tenant-scoped request reaches the same tables as the
// default tenant.
func (s userReferralMetricSystemSettings) LLMEndpointAccessLogRepository() store.LLMEndpointAccessLogRepository {
	provider, ok := s.SystemSettingsRepository.(llmEndpointAccessLogRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.LLMEndpointAccessLogRepository()
}

func (s userReferralMetricSystemSettings) CardStoreOrderRepository() store.CardStoreOrderRepository {
	provider, ok := s.SystemSettingsRepository.(cardStoreOrderRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.CardStoreOrderRepository()
}

func (s userReferralMetricSystemSettings) PlatformRegistryRepository() store.PlatformRegistryRepository {
	provider, ok := s.SystemSettingsRepository.(platformRegistryRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.PlatformRegistryRepository()
}

func (s userReferralMetricSystemSettings) BotManagementRepository() store.BotManagementRepository {
	provider, ok := s.SystemSettingsRepository.(store.BotManagementRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.BotManagementRepository()
}

func (s userReferralMetricSystemSettings) TenantID() string {
	if scoped, ok := s.SystemSettingsRepository.(interface{ TenantID() string }); ok {
		return scoped.TenantID()
	}
	return store.DefaultTenantID
}

func scopedSystemSettingsForRequest(r *http.Request, base store.SystemSettingsRepository) store.SystemSettingsRepository {
	if base == nil || r == nil || !isTenantScopedAdminRequest(r) {
		return base
	}
	return scopedSystemSettingsForTenant(RequestTenantID(r), base)
}

func shouldReloadSharedRuntimeForRequest(r *http.Request) bool {
	if r == nil {
		return true
	}
	return !isTenantScopedAdminRequest(r)
}

func scopedSystemSettingsForTenant(tenantID string, base store.SystemSettingsRepository) store.SystemSettingsRepository {
	return ScopedSystemSettingsForTenant(tenantID, base)
}

func ScopedSystemSettingsForTenant(tenantID string, base store.SystemSettingsRepository) store.SystemSettingsRepository {
	tenantID = strings.TrimSpace(tenantID)
	if base == nil || tenantID == "" || tenantID == store.DefaultTenantID {
		return base
	}
	if metrics, ok := base.(userReferralMetricSystemSettings); ok {
		metrics.SystemSettingsRepository = tenantScopedSystemSettings{tenantID: tenantID, base: metrics.SystemSettingsRepository}
		return metrics
	}
	return tenantScopedSystemSettings{tenantID: tenantID, base: base}
}

func globalSystemSettings(base store.SystemSettingsRepository) store.SystemSettingsRepository {
	if metrics, ok := base.(userReferralMetricSystemSettings); ok {
		return globalSystemSettings(metrics.SystemSettingsRepository)
	}
	if scoped, ok := base.(tenantScopedSystemSettings); ok {
		return scoped.base
	}
	return base
}

func (s tenantScopedSystemSettings) GlobalSystemSettings() store.SystemSettingsRepository {
	return globalSystemSettings(s.base)
}

func (s tenantScopedSystemSettings) Set(ctx context.Context, key, valueJSON string) error {
	return s.base.Set(ctx, s.key(key), valueJSON)
}

func (s tenantScopedSystemSettings) Get(ctx context.Context, key string) (string, error) {
	return s.base.Get(ctx, s.key(key))
}

// MutateSetting keeps the tenant scope on the row the mutation touches: the
// read and the write share one transaction on the base repository.
//
// A base repository that cannot mutate a row in one transaction degrades to a
// read-then-write instead of failing, for the same reason as the metric
// wrapper above.
func (s tenantScopedSystemSettings) MutateSetting(ctx context.Context, key string, mutate func(current string) (string, error)) (string, error) {
	mutator, ok := s.base.(llmservice.SettingsRowMutator)
	if !ok {
		return mutateSettingWithoutTransaction(ctx, s.base, s.key(key), mutate)
	}
	return mutator.MutateSetting(ctx, s.key(key), mutate)
}

func (s tenantScopedSystemSettings) TenantID() string {
	return s.tenantID
}

// LLMUsageReportRepository forwards the usage-report repository of the base
// scope. The tenant id itself selects the rows, so the same repository
// serves every tenant.
func (s tenantScopedSystemSettings) LLMUsageReportRepository() store.LLMUsageReportRepository {
	provider, ok := s.base.(llmUsageReportRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.LLMUsageReportRepository()
}

// LLMServiceRegistryRepository forwards the service-registry repository of the
// base scope. The tenant id itself selects the rows, so the same repository
// serves every tenant.
func (s tenantScopedSystemSettings) LLMServiceRegistryRepository() store.LLMServiceRegistryRepository {
	provider, ok := s.base.(llmServiceRegistryRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.LLMServiceRegistryRepository()
}

// LLMEndpointAccessLogRepository forwards the access-log repository of the
// base scope. The tenant id itself selects the rows, so the same repository
// serves every tenant.
func (s tenantScopedSystemSettings) LLMEndpointAccessLogRepository() store.LLMEndpointAccessLogRepository {
	provider, ok := s.base.(llmEndpointAccessLogRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.LLMEndpointAccessLogRepository()
}

func (s tenantScopedSystemSettings) CardStoreOrderRepository() store.CardStoreOrderRepository {
	provider, ok := s.base.(cardStoreOrderRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.CardStoreOrderRepository()
}

func (s tenantScopedSystemSettings) PlatformRegistryRepository() store.PlatformRegistryRepository {
	provider, ok := s.base.(platformRegistryRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.PlatformRegistryRepository()
}

func (s tenantScopedSystemSettings) BotManagementRepository() store.BotManagementRepository {
	provider, ok := s.base.(store.BotManagementRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.BotManagementRepository()
}

func (s tenantScopedSystemSettings) key(key string) string {
	key = strings.TrimSpace(key)
	if key == "" || strings.HasPrefix(key, "tenant:") || isGlobalSystemSettingsKey(key) {
		return key
	}
	return "tenant:" + s.tenantID + ":" + key
}

func isGlobalSystemSettingsKey(key string) bool {
	switch key {
	case "center_base_url",
		"center_registration",
		"admin_email",
		"hub_installation_id",
		"server_public_base_url",
		helpSharedSourceKey,
		helpSharedGitTokenKey,
		helpSharedDocGitTokenKey,
		llmEndpointAPIKeyIndexKey:
		return true
	default:
		return false
	}
}
