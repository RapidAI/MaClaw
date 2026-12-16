package httpapi

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// cardStoreOrderRepositoryProvider hands out the order repository. The
// settings repository is the only dependency the order code receives, so the
// repository travels with it through every tenant scope.
type cardStoreOrderRepositoryProvider interface {
	CardStoreOrderRepository() store.CardStoreOrderRepository
}

// platformRegistryRepositoryProvider hands out the platform registry
// repository, for the same reason as cardStoreOrderRepositoryProvider.
type platformRegistryRepositoryProvider interface {
	PlatformRegistryRepository() store.PlatformRegistryRepository
}

var (
	globalCardStoreOrderRepositoryMu sync.RWMutex
	globalCardStoreOrderRepository   store.CardStoreOrderRepository

	globalPlatformRegistryRepositoryMu sync.RWMutex
	globalPlatformRegistryRepository   store.PlatformRegistryRepository
)

// RegisterCardStoreOrderRepository registers the process-wide order repository.
// The settings repository of the application carries no database handle, so the
// repository is registered once at startup. A scope that brings its own
// repository wins over it.
func RegisterCardStoreOrderRepository(repo store.CardStoreOrderRepository) {
	globalCardStoreOrderRepositoryMu.Lock()
	defer globalCardStoreOrderRepositoryMu.Unlock()
	globalCardStoreOrderRepository = repo
}

// RegisterPlatformRegistryRepository registers the process-wide platform
// registry repository.
func RegisterPlatformRegistryRepository(repo store.PlatformRegistryRepository) {
	globalPlatformRegistryRepositoryMu.Lock()
	defer globalPlatformRegistryRepositoryMu.Unlock()
	globalPlatformRegistryRepository = repo
}

func cardStoreOrderRepository(system store.SystemSettingsRepository) store.CardStoreOrderRepository {
	if system != nil {
		if provider, ok := system.(cardStoreOrderRepositoryProvider); ok {
			if repo := provider.CardStoreOrderRepository(); repo != nil {
				return repo
			}
		}
	}
	globalCardStoreOrderRepositoryMu.RLock()
	defer globalCardStoreOrderRepositoryMu.RUnlock()
	return globalCardStoreOrderRepository
}

func platformRegistryRepository(system store.SystemSettingsRepository) store.PlatformRegistryRepository {
	if system != nil {
		if provider, ok := system.(platformRegistryRepositoryProvider); ok {
			if repo := provider.PlatformRegistryRepository(); repo != nil {
				return repo
			}
		}
	}
	globalPlatformRegistryRepositoryMu.RLock()
	defer globalPlatformRegistryRepositoryMu.RUnlock()
	return globalPlatformRegistryRepository
}

// systemSettingsTenantID resolves the tenant scope carried by the settings
// wrappers. The default tenant has no tenant prefix.
func systemSettingsTenantID(system store.SystemSettingsRepository) string {
	tenantID := ""
	root := system
	for root != nil {
		switch v := root.(type) {
		case tenantScopedSystemSettings:
			if tenantID == "" {
				tenantID = v.tenantID
			}
			root = v.base
		case *tenantScopedSystemSettings:
			if tenantID == "" {
				tenantID = v.tenantID
			}
			root = v.base
		case userReferralMetricSystemSettings:
			root = v.SystemSettingsRepository
		case *userReferralMetricSystemSettings:
			root = v.SystemSettingsRepository
		case defaultTenantAwareSystemSettings:
			root = v.base
		case *defaultTenantAwareSystemSettings:
			root = v.base
		default:
			root = nil
		}
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return store.DefaultTenantID
	}
	return tenantID
}

// legacySettingsKeyForSystem resolves the system_settings key a settings
// scope reads and writes, mirroring tenantScopedSystemSettings.key.
func legacySettingsKeyForSystem(system store.SystemSettingsRepository, key string) string {
	key = strings.TrimSpace(key)
	if key == "" || strings.HasPrefix(key, "tenant:") {
		return key
	}
	tenantID := systemSettingsTenantID(system)
	if tenantID == store.DefaultTenantID || isGlobalSystemSettingsKey(key) {
		return key
	}
	return "tenant:" + tenantID + ":" + key
}

func ensureCardStoreOrdersImported(ctx context.Context, system store.SystemSettingsRepository, repo store.CardStoreOrderRepository) error {
	if system == nil || repo == nil {
		return nil
	}
	raw, err := system.Get(ctx, cardStoreOrdersKey)
	if err != nil {
		return err
	}
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var doc cardStoreOrders
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return err
	}
	tenantID := systemSettingsTenantID(system)
	sourceKey := legacySettingsKeyForSystem(system, cardStoreOrdersKey)
	return repo.ImportCardStoreOrders(ctx, tenantID, sourceKey, doc.Orders)
}

func ensurePlatformProviderRegistryImported(ctx context.Context, system store.SystemSettingsRepository, repo store.PlatformRegistryRepository) error {
	if system == nil || repo == nil {
		return nil
	}
	raw, err := system.Get(ctx, platformProviderRegistryKey)
	if err != nil {
		return err
	}
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var reg platformProviderRegistry
	if err := json.Unmarshal([]byte(raw), &reg); err != nil {
		return err
	}
	sourceKey := legacySettingsKeyForSystem(system, platformProviderRegistryKey)
	return repo.ImportPlatformProviders(ctx, sourceKey, reg.Providers)
}

func ensureMacLawSrvRuntimeRegistryImported(ctx context.Context, system store.SystemSettingsRepository, repo store.PlatformRegistryRepository) error {
	if system == nil || repo == nil {
		return nil
	}
	raw, err := system.Get(ctx, macLawSrvRuntimeRegistryKey)
	if err != nil {
		return err
	}
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var reg macLawSrvRuntimeRegistry
	if err := json.Unmarshal([]byte(raw), &reg); err != nil {
		return err
	}
	sourceKey := legacySettingsKeyForSystem(system, macLawSrvRuntimeRegistryKey)
	return repo.ImportMacLawSrvRuntimes(ctx, sourceKey, reg.Runtimes)
}

func ensurePlatformRequestNoncesImported(ctx context.Context, system store.SystemSettingsRepository, repo store.PlatformRegistryRepository, now time.Time) error {
	if system == nil || repo == nil {
		return nil
	}
	raw, err := system.Get(ctx, platformRequestNonceRegistryKey)
	if err != nil {
		return err
	}
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var reg platformRequestNonceRegistry
	if err := json.Unmarshal([]byte(raw), &reg); err != nil {
		return err
	}
	cutoff := now.Add(-platformRequestReplayWindow)
	entries := make([]store.PlatformRequestNonce, 0, len(reg.Nonces))
	for key, value := range reg.Nonces {
		parts := strings.SplitN(key, "\x1f", 2)
		if len(parts) != 2 {
			continue
		}
		recordedAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(value))
		if err != nil || recordedAt.Before(cutoff) {
			continue
		}
		entries = append(entries, store.PlatformRequestNonce{PlatformID: parts[0], Nonce: parts[1], RecordedAt: recordedAt.UTC()})
	}
	sourceKey := legacySettingsKeyForSystem(system, platformRequestNonceRegistryKey)
	return repo.ImportPlatformRequestNonces(ctx, sourceKey, entries, cutoff)
}

// MigrateHubJSONRegistriesToTables imports the legacy hub JSON documents
// (card-store orders, platform providers, MaClawSrv runtimes and request
// nonces) into the SQLite tables. The import must run before the first request,
// so the legacy history and new writes land in the same tables.
func MigrateHubJSONRegistriesToTables(ctx context.Context, system store.SystemSettingsRepository, tenants store.TenantRepository, cardOrders store.CardStoreOrderRepository, platformRegistry store.PlatformRegistryRepository) {
	if system == nil {
		return
	}
	if cardOrders != nil {
		scopes := []store.SystemSettingsRepository{system}
		// The base scope already covers its own tenant; skip it (and any
		// duplicate tenant entries) so each tenant document is read once.
		seenTenants := map[string]struct{}{systemSettingsTenantID(system): {}}
		if tenants != nil {
			items, err := tenants.List(ctx)
			if err != nil {
				log.Printf("[hub-store] list tenants for card order migration failed: %v", err)
			} else {
				for _, tenant := range items {
					if tenant == nil {
						continue
					}
					tenantID := strings.TrimSpace(tenant.ID)
					if tenantID == "" {
						continue
					}
					normalized := store.NormalizeTenantID(tenantID)
					if _, seen := seenTenants[normalized]; seen {
						continue
					}
					seenTenants[normalized] = struct{}{}
					scopes = append(scopes, scopedSystemSettingsForTenant(tenant.ID, system))
				}
			}
		}
		for _, scope := range scopes {
			if err := ensureCardStoreOrdersImported(ctx, scope, cardOrders); err != nil {
				log.Printf("[hub-store] card order migration failed for tenant %s: %v", systemSettingsTenantID(scope), err)
			}
		}
	}
	if platformRegistry != nil {
		if err := ensurePlatformProviderRegistryImported(ctx, system, platformRegistry); err != nil {
			log.Printf("[hub-store] platform provider migration failed: %v", err)
		}
		if err := ensureMacLawSrvRuntimeRegistryImported(ctx, system, platformRegistry); err != nil {
			log.Printf("[hub-store] maclawsrv runtime migration failed: %v", err)
		}
		if err := ensurePlatformRequestNoncesImported(ctx, system, platformRegistry, time.Now().UTC()); err != nil {
			log.Printf("[hub-store] platform nonce migration failed: %v", err)
		}
	}
}
