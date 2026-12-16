package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func newHubRecordsTestProvider(t *testing.T) *Provider {
	t.Helper()
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(t.TempDir(), "hub-records.db"),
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
	t.Cleanup(func() { _ = provider.Close() })
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("run migrations: %v", err)
	}
	return provider
}

func writeHubLegacySetting(t *testing.T, provider *Provider, key string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal legacy setting: %v", err)
	}
	if _, err := provider.Write.Exec(
		"INSERT INTO system_settings (key, value_json, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at",
		key, string(data), time.Now().UTC().Format(time.RFC3339),
	); err != nil {
		t.Fatalf("write legacy setting: %v", err)
	}
}

func legacyHubSettingExists(t *testing.T, provider *Provider, key string) bool {
	t.Helper()
	var value string
	err := provider.Read.QueryRow("SELECT value_json FROM system_settings WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		t.Fatalf("read legacy setting: %v", err)
	}
	return true
}

func TestCardStoreOrderRepositoryRoundTripAndPrune(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewCardStoreOrderRepository(provider.Write, provider.Read)
	ctx := context.Background()

	created := time.Date(2026, 6, 1, 9, 30, 0, 123456789, time.UTC)
	order := store.CardStoreOrder{
		OrderNo:               "CS-ROUNDTRIP",
		TenantID:              "tenant_a",
		UserID:                "user-1",
		ProductID:             "service_day",
		ProductLabel:          "Day Card",
		Email:                 "buyer@example.com",
		SecondaryEmail:        "backup@example.com",
		Amount:                12.34,
		Status:                "created",
		PaymentMode:           "personal_semimanual",
		PayChannel:            "alipay",
		PayChannelLabel:       "Alipay",
		PayCode:               "CS123456",
		PayQRURL:              "https://pay.example.com/qr.png",
		AdminApproveTokenHash: "approve-hash",
		AdminDeleteTokenHash:  "delete-hash",
		CreatedAt:             created,
		UpdatedAt:             created,
	}
	if err := repo.UpsertCardStoreOrder(ctx, "tenant_a", order); err != nil {
		t.Fatalf("upsert order: %v", err)
	}
	got, ok, err := repo.GetCardStoreOrder(ctx, "tenant_a", "CS-ROUNDTRIP")
	if err != nil || !ok {
		t.Fatalf("get order: ok=%v err=%v", ok, err)
	}
	if got.Email != order.Email || got.SecondaryEmail != order.SecondaryEmail || got.PayCode != order.PayCode || got.TenantID != order.TenantID {
		t.Fatalf("round trip mismatch: %#v", got)
	}
	if !got.CreatedAt.Equal(order.CreatedAt) || !got.UpdatedAt.Equal(order.UpdatedAt) {
		t.Fatalf("time round trip mismatch: created=%v updated=%v", got.CreatedAt, got.UpdatedAt)
	}
	if _, ok, err := repo.GetCardStoreOrder(ctx, store.DefaultTenantID, "CS-ROUNDTRIP"); err != nil || ok {
		t.Fatalf("order leaked into default tenant: ok=%v err=%v", ok, err)
	}

	order.Status = "paid"
	order.PaidAt = created.Add(time.Minute)
	order.UpdatedAt = created.Add(time.Minute)
	if err := repo.UpsertCardStoreOrder(ctx, "tenant_a", order); err != nil {
		t.Fatalf("update order: %v", err)
	}
	got, ok, err = repo.GetCardStoreOrder(ctx, "tenant_a", "CS-ROUNDTRIP")
	if err != nil || !ok || got.Status != "paid" || !got.PaidAt.Equal(order.PaidAt) {
		t.Fatalf("updated order not persisted: ok=%v err=%v order=%#v", ok, err, got)
	}

	if err := repo.DeleteCardStoreOrder(ctx, "tenant_a", "CS-ROUNDTRIP"); err != nil {
		t.Fatalf("delete order: %v", err)
	}
	if _, ok, err := repo.GetCardStoreOrder(ctx, "tenant_a", "CS-ROUNDTRIP"); err != nil || ok {
		t.Fatalf("deleted order still found: ok=%v err=%v", ok, err)
	}

	// The import keeps the newest 500 orders and removes the legacy row.
	legacyKey := "tenant:tenant_a:card_store_orders"
	orders := make([]store.CardStoreOrder, 0, 505)
	for i := 0; i < 505; i++ {
		ts := created.Add(time.Duration(i) * time.Second)
		orders = append(orders, store.CardStoreOrder{
			OrderNo:   fmt.Sprintf("IMPORT-%03d", i),
			TenantID:  "tenant_a",
			ProductID: "service_day",
			Amount:    1,
			Status:    "paid",
			CreatedAt: ts,
			UpdatedAt: ts,
		})
	}
	writeHubLegacySetting(t, provider, legacyKey, map[string]any{"orders": orders})
	if err := repo.ImportCardStoreOrders(ctx, "tenant_a", legacyKey, orders); err != nil {
		t.Fatalf("import orders: %v", err)
	}
	if legacyHubSettingExists(t, provider, legacyKey) {
		t.Fatalf("legacy card order document was not removed")
	}
	list, err := repo.ListCardStoreOrders(ctx, "tenant_a")
	if err != nil {
		t.Fatalf("list orders: %v", err)
	}
	if len(list) != cardStoreOrdersKeepLimit {
		t.Fatalf("expected %d kept orders, got %d", cardStoreOrdersKeepLimit, len(list))
	}
	if list[0].OrderNo != "IMPORT-504" {
		t.Fatalf("expected newest order first, got %s", list[0].OrderNo)
	}
	if _, ok, err := repo.GetCardStoreOrder(ctx, "tenant_a", "IMPORT-000"); err != nil || ok {
		t.Fatalf("oldest order should have been pruned: ok=%v err=%v", ok, err)
	}
}

func TestCardStoreOrderRepositoryPayCodeExists(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewCardStoreOrderRepository(provider.Write, provider.Read)
	ctx := context.Background()
	now := time.Date(2026, 6, 4, 8, 0, 0, 0, time.UTC)
	orders := []store.CardStoreOrder{
		{OrderNo: "O-ACTIVE", PayCode: " CS123456 ", Status: "payment_started", CreatedAt: now, UpdatedAt: now},
		{OrderNo: "O-PAID", PayCode: "CS222222", Status: "paid", CreatedAt: now, UpdatedAt: now},
		{OrderNo: "O-FAILED", PayCode: "CS333333", Status: "issue_failed", CreatedAt: now, UpdatedAt: now},
		{OrderNo: "O-REJECTED", PayCode: "CS444444", Status: "personal_rejected", CreatedAt: now, UpdatedAt: now},
		{OrderNo: "O-CREATED", PayCode: "CS555555", Status: "created", CreatedAt: now, UpdatedAt: now},
	}
	for _, order := range orders {
		if err := repo.UpsertCardStoreOrder(ctx, store.DefaultTenantID, order); err != nil {
			t.Fatalf("upsert order %s: %v", order.OrderNo, err)
		}
	}
	excluded := []string{"paid", "issue_failed", "personal_rejected"}
	cases := []struct {
		tenantID string
		payCode  string
		want     bool
	}{
		{store.DefaultTenantID, "cs123456", true},
		{store.DefaultTenantID, "CS123456", true},
		{store.DefaultTenantID, "CS222222", false},
		{store.DefaultTenantID, "CS333333", false},
		{store.DefaultTenantID, "CS444444", false},
		{store.DefaultTenantID, "CS555555", true},
		{store.DefaultTenantID, "CS999999", false},
		{"tenant_other", "CS123456", false},
	}
	for _, tc := range cases {
		got, err := repo.CardStorePayCodeExists(ctx, tc.tenantID, tc.payCode, excluded)
		if err != nil {
			t.Fatalf("pay code exists %s/%s: %v", tc.tenantID, tc.payCode, err)
		}
		if got != tc.want {
			t.Fatalf("pay code exists %s/%s = %v, want %v", tc.tenantID, tc.payCode, got, tc.want)
		}
	}
}

func TestCardStoreOrderImportDoesNotOverwriteNewerRow(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewCardStoreOrderRepository(provider.Write, provider.Read)
	ctx := context.Background()
	now := time.Date(2026, 6, 2, 10, 0, 0, 0, time.UTC)
	current := store.CardStoreOrder{OrderNo: "CS-1", Status: "paid", UpdatedAt: now, CreatedAt: now.Add(-time.Hour)}
	if err := repo.UpsertCardStoreOrder(ctx, store.DefaultTenantID, current); err != nil {
		t.Fatalf("upsert current order: %v", err)
	}
	stale := current
	stale.Status = "created"
	stale.UpdatedAt = now.Add(-time.Minute)
	writeHubLegacySetting(t, provider, "card_store_orders", map[string]any{"orders": []store.CardStoreOrder{stale}})
	if err := repo.ImportCardStoreOrders(ctx, store.DefaultTenantID, "card_store_orders", []store.CardStoreOrder{stale}); err != nil {
		t.Fatalf("import stale order: %v", err)
	}
	got, ok, err := repo.GetCardStoreOrder(ctx, store.DefaultTenantID, "CS-1")
	if err != nil || !ok || got.Status != "paid" {
		t.Fatalf("newer row was overwritten by stale legacy doc: ok=%v err=%v order=%#v", ok, err, got)
	}
}

func TestPlatformRegistryRepositoryRoundTrip(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewPlatformRegistryRepository(provider.Write, provider.Read)
	ctx := context.Background()

	providers := []store.PlatformProviderEntry{{
		PlatformID:            "platform-1",
		PlatformName:          "Platform One",
		CallbackBaseURL:       "https://platform.example",
		PublicKeyPEM:          "public-key",
		PublicKeyFingerprint:  "fingerprint",
		VirtualMailDomain:     "ve.example.com",
		CallbackSecret:        "secret",
		RegistrationStatus:    "active",
		RegistrationRequestID: "req-1",
		RequestedFeatures:     []string{"chat", "sync"},
		TenantDomains: []store.PlatformTenantDomain{
			{TenantID: "t1", TenantCode: "code-1", TenantName: "Tenant One", HubTenantID: "tenant-a", VirtualMailDomain: "a.example.com", Status: "active"},
			{TenantID: "t2", TenantCode: "code-2", TenantName: "Tenant Two", HubTenantID: "tenant-b", VirtualMailDomain: "b.example.com", Status: "active"},
		},
		CreatedAt: "2026-06-01T00:00:00Z",
		UpdatedAt: "2026-06-01T00:00:00Z",
	}}
	if err := repo.SavePlatformProviders(ctx, providers); err != nil {
		t.Fatalf("save providers: %v", err)
	}
	loaded, err := repo.LoadPlatformProviders(ctx)
	if err != nil {
		t.Fatalf("load providers: %v", err)
	}
	if len(loaded) != 1 || loaded[0].PlatformName != "Platform One" || len(loaded[0].RequestedFeatures) != 2 || loaded[0].RequestedFeatures[0] != "chat" || len(loaded[0].TenantDomains) != 2 || loaded[0].TenantDomains[1].HubTenantID != "tenant-b" {
		t.Fatalf("provider round trip mismatch: %#v", loaded)
	}

	// A save with a different platform id case and fewer child rows must
	// update the same provider and drop the old child rows.
	updated := providers[0]
	updated.PlatformID = "PLATFORM-1"
	updated.PlatformName = "Platform One Updated"
	updated.RequestedFeatures = []string{"chat"}
	updated.TenantDomains = []store.PlatformTenantDomain{{TenantID: "t1", HubTenantID: "tenant-a", Status: "active"}}
	if err := repo.SavePlatformProviders(ctx, []store.PlatformProviderEntry{updated}); err != nil {
		t.Fatalf("save updated provider: %v", err)
	}
	loaded, err = repo.LoadPlatformProviders(ctx)
	if err != nil {
		t.Fatalf("load updated providers: %v", err)
	}
	if len(loaded) != 1 || loaded[0].PlatformName != "Platform One Updated" || len(loaded[0].RequestedFeatures) != 1 || len(loaded[0].TenantDomains) != 1 {
		t.Fatalf("provider update mismatch: %#v", loaded)
	}
	var featureCount, domainCount int
	if err := provider.Read.QueryRow("SELECT COUNT(*) FROM platform_provider_features").Scan(&featureCount); err != nil {
		t.Fatalf("count features: %v", err)
	}
	if err := provider.Read.QueryRow("SELECT COUNT(*) FROM platform_provider_tenant_domains").Scan(&domainCount); err != nil {
		t.Fatalf("count domains: %v", err)
	}
	if featureCount != 1 || domainCount != 1 {
		t.Fatalf("orphan child rows remained: features=%d domains=%d", featureCount, domainCount)
	}

	// Import merges a legacy provider document and removes the legacy row.
	legacyProvider := store.PlatformProviderEntry{PlatformID: "platform-2", PlatformName: "Platform Two", RegistrationStatus: "active", RequestedFeatures: []string{"sync"}}
	legacyKey := "ve_platform_provider_registry"
	writeHubLegacySetting(t, provider, legacyKey, map[string]any{"providers": []store.PlatformProviderEntry{legacyProvider}})
	if err := repo.ImportPlatformProviders(ctx, legacyKey, []store.PlatformProviderEntry{legacyProvider}); err != nil {
		t.Fatalf("import providers: %v", err)
	}
	if legacyHubSettingExists(t, provider, legacyKey) {
		t.Fatalf("legacy provider document was not removed")
	}
	loaded, err = repo.LoadPlatformProviders(ctx)
	if err != nil {
		t.Fatalf("load imported providers: %v", err)
	}
	if len(loaded) != 2 || loaded[1].PlatformID != "platform-2" || len(loaded[1].RequestedFeatures) != 1 {
		t.Fatalf("legacy provider import mismatch: %#v", loaded)
	}

	runtimes := []store.MacLawSrvRuntimeEntry{{
		RuntimeID:   "maclawsrv",
		BaseURL:     "https://runtime.example",
		AdminSecret: "runtime-secret",
		TenantIDs:   []string{"tenant-a", "tenant-b"},
		CreatedAt:   "2026-06-01T00:00:00Z",
		UpdatedAt:   "2026-06-01T00:00:00Z",
	}}
	if err := repo.SaveMacLawSrvRuntimes(ctx, runtimes); err != nil {
		t.Fatalf("save runtimes: %v", err)
	}
	loadedRuntimes, err := repo.LoadMacLawSrvRuntimes(ctx)
	if err != nil {
		t.Fatalf("load runtimes: %v", err)
	}
	if len(loadedRuntimes) != 1 || loadedRuntimes[0].BaseURL != runtimes[0].BaseURL || len(loadedRuntimes[0].TenantIDs) != 2 || loadedRuntimes[0].TenantIDs[1] != "tenant-b" {
		t.Fatalf("runtime round trip mismatch: %#v", loadedRuntimes)
	}
	legacyRuntime := store.MacLawSrvRuntimeEntry{RuntimeID: "maclawsrv_extra", BaseURL: "https://runtime2.example", TenantIDs: []string{"tenant-c"}}
	runtimeKey := "maclawsrv_runtime_registry"
	writeHubLegacySetting(t, provider, runtimeKey, map[string]any{"runtimes": []store.MacLawSrvRuntimeEntry{legacyRuntime}})
	if err := repo.ImportMacLawSrvRuntimes(ctx, runtimeKey, []store.MacLawSrvRuntimeEntry{legacyRuntime}); err != nil {
		t.Fatalf("import runtimes: %v", err)
	}
	if legacyHubSettingExists(t, provider, runtimeKey) {
		t.Fatalf("legacy runtime document was not removed")
	}
	loadedRuntimes, err = repo.LoadMacLawSrvRuntimes(ctx)
	if err != nil || len(loadedRuntimes) != 2 {
		t.Fatalf("runtime import mismatch: len=%d err=%v", len(loadedRuntimes), err)
	}
}

func TestPlatformRegistryRepositoryImportKeepsLiveRows(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewPlatformRegistryRepository(provider.Write, provider.Read)
	ctx := context.Background()

	liveProvider := store.PlatformProviderEntry{
		PlatformID:         "platform-1",
		PlatformName:       "Live Name",
		PublicKeyPEM:       "live-key",
		RegistrationStatus: "active",
		RequestedFeatures:  []string{"live-feature"},
		TenantDomains:      []store.PlatformTenantDomain{{HubTenantID: "tenant-live", Status: "active"}},
	}
	if err := repo.UpsertPlatformProvider(ctx, liveProvider); err != nil {
		t.Fatalf("upsert live provider: %v", err)
	}
	liveRuntime := store.MacLawSrvRuntimeEntry{RuntimeID: "maclawsrv", BaseURL: "https://live.example", AdminSecret: "live-secret", TenantIDs: []string{"tenant-live"}}
	if err := repo.UpsertMacLawSrvRuntime(ctx, liveRuntime); err != nil {
		t.Fatalf("upsert live runtime: %v", err)
	}
	staleProvider := store.PlatformProviderEntry{
		PlatformID:         "platform-1",
		PlatformName:       "Legacy Name",
		PublicKeyPEM:       "legacy-key",
		RegistrationStatus: "active",
		RequestedFeatures:  []string{"legacy-feature"},
		TenantDomains:      []store.PlatformTenantDomain{{HubTenantID: "tenant-legacy", Status: "active"}},
	}
	newProvider := store.PlatformProviderEntry{PlatformID: "platform-2", PlatformName: "Legacy New", RegistrationStatus: "active", RequestedFeatures: []string{"legacy-new"}}
	if err := repo.ImportPlatformProviders(ctx, "ve_platform_provider_registry", []store.PlatformProviderEntry{staleProvider, newProvider}); err != nil {
		t.Fatalf("import providers: %v", err)
	}
	gotProvider, found, err := repo.GetPlatformProvider(ctx, "platform-1")
	if err != nil || !found {
		t.Fatalf("get live provider: found=%v err=%v", found, err)
	}
	if gotProvider.PlatformName != "Live Name" || gotProvider.PublicKeyPEM != "live-key" || len(gotProvider.RequestedFeatures) != 1 || gotProvider.RequestedFeatures[0] != "live-feature" || len(gotProvider.TenantDomains) != 1 || gotProvider.TenantDomains[0].HubTenantID != "tenant-live" {
		t.Fatalf("legacy import overwrote live provider: %#v", gotProvider)
	}
	if newProviderLoaded, found, err := repo.GetPlatformProvider(ctx, "platform-2"); err != nil || !found || newProviderLoaded.PlatformName != "Legacy New" {
		t.Fatalf("legacy provider insert missing: found=%v err=%v provider=%#v", found, err, newProviderLoaded)
	}

	staleRuntime := store.MacLawSrvRuntimeEntry{RuntimeID: "maclawsrv", BaseURL: "https://legacy.example", AdminSecret: "legacy-secret", TenantIDs: []string{"tenant-legacy"}}
	newRuntime := store.MacLawSrvRuntimeEntry{RuntimeID: "maclawsrv_extra", BaseURL: "https://legacy-extra.example", TenantIDs: []string{"tenant-extra"}}
	if err := repo.ImportMacLawSrvRuntimes(ctx, "maclawsrv_runtime_registry", []store.MacLawSrvRuntimeEntry{staleRuntime, newRuntime}); err != nil {
		t.Fatalf("import runtimes: %v", err)
	}
	runtimes, err := repo.LoadMacLawSrvRuntimes(ctx)
	if err != nil || len(runtimes) != 2 {
		t.Fatalf("load runtimes after import: len=%d err=%v", len(runtimes), err)
	}
	if runtimes[0].RuntimeID != "maclawsrv" || runtimes[0].BaseURL != "https://live.example" || runtimes[0].AdminSecret != "live-secret" || len(runtimes[0].TenantIDs) != 1 || runtimes[0].TenantIDs[0] != "tenant-live" {
		t.Fatalf("legacy import overwrote live runtime: %#v", runtimes[0])
	}
	if runtimes[1].RuntimeID != "maclawsrv_extra" || runtimes[1].BaseURL != "https://legacy-extra.example" || len(runtimes[1].TenantIDs) != 1 || runtimes[1].TenantIDs[0] != "tenant-extra" {
		t.Fatalf("legacy runtime insert mismatch: %#v", runtimes[1])
	}
}

func TestPlatformRegistryRepositoryCreateProviderIfAbsent(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewPlatformRegistryRepository(provider.Write, provider.Read)
	ctx := context.Background()

	first := store.PlatformProviderEntry{
		PlatformID:         "platform-race",
		PlatformName:       "Original",
		PublicKeyPEM:       "key-original",
		RegistrationStatus: "active",
		RequestedFeatures:  []string{"chat"},
		TenantDomains:      []store.PlatformTenantDomain{{HubTenantID: "tenant-a", Status: "active"}},
	}
	created, err := repo.CreatePlatformProviderIfAbsent(ctx, first)
	if err != nil || !created {
		t.Fatalf("first create: created=%v err=%v", created, err)
	}
	hijack := store.PlatformProviderEntry{
		PlatformID:         "PLATFORM-RACE",
		PlatformName:       "Hijack",
		PublicKeyPEM:       "key-hijack",
		RegistrationStatus: "active",
		RequestedFeatures:  []string{"sync", "other"},
		TenantDomains:      []store.PlatformTenantDomain{{HubTenantID: "tenant-b", Status: "active"}},
	}
	created, err = repo.CreatePlatformProviderIfAbsent(ctx, hijack)
	if err != nil || created {
		t.Fatalf("conflicting create must not succeed: created=%v err=%v", created, err)
	}
	loaded, found, err := repo.GetPlatformProvider(ctx, "platform-race")
	if err != nil || !found {
		t.Fatalf("get provider after conflict: found=%v err=%v", found, err)
	}
	if loaded.PlatformName != "Original" || loaded.PublicKeyPEM != "key-original" || len(loaded.RequestedFeatures) != 1 || loaded.RequestedFeatures[0] != "chat" || len(loaded.TenantDomains) != 1 || loaded.TenantDomains[0].HubTenantID != "tenant-a" {
		t.Fatalf("conflicting create modified existing provider: %#v", loaded)
	}
	created, err = repo.CreatePlatformProviderIfAbsent(ctx, store.PlatformProviderEntry{PlatformID: "platform-other", PlatformName: "Other", RegistrationStatus: "active"})
	if err != nil || !created {
		t.Fatalf("distinct provider create: created=%v err=%v", created, err)
	}
}

func TestPlatformRegistryRepositoryNonces(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewPlatformRegistryRepository(provider.Write, provider.Read)
	ctx := context.Background()
	now := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)
	window := 10 * time.Minute
	stored, err := repo.RecordPlatformRequestNonce(ctx, "platform-1", "nonce-1", now, window)
	if err != nil || !stored {
		t.Fatalf("first nonce: stored=%v err=%v", stored, err)
	}
	stored, err = repo.RecordPlatformRequestNonce(ctx, "platform-1", "nonce-1", now.Add(time.Second), window)
	if err != nil || stored {
		t.Fatalf("replayed nonce must be rejected: stored=%v err=%v", stored, err)
	}
	stored, err = repo.RecordPlatformRequestNonce(ctx, "platform-2", "nonce-1", now.Add(time.Second), window)
	if err != nil || !stored {
		t.Fatalf("same nonce on another platform must be distinct: stored=%v err=%v", stored, err)
	}
	stored, err = repo.RecordPlatformRequestNonce(ctx, "platform-1", "nonce-1", now.Add(window+time.Second), window)
	if err != nil || !stored {
		t.Fatalf("expired nonce must be accepted again: stored=%v err=%v", stored, err)
	}

	legacyKey := "ve_platform_request_nonce_registry"
	writeHubLegacySetting(t, provider, legacyKey, map[string]any{"nonces": map[string]string{
		"platform-1\x1flegacy-live":    now.Add(-time.Minute).Format(time.RFC3339Nano),
		"platform-1\x1flegacy-expired": now.Add(-time.Hour).Format(time.RFC3339Nano),
	}})
	if err := repo.ImportPlatformRequestNonces(ctx, legacyKey, []store.PlatformRequestNonce{
		{PlatformID: "platform-1", Nonce: "legacy-live", RecordedAt: now.Add(-time.Minute)},
		{PlatformID: "platform-1", Nonce: "legacy-expired", RecordedAt: now.Add(-time.Hour)},
	}, now.Add(-window)); err != nil {
		t.Fatalf("import nonces: %v", err)
	}
	if legacyHubSettingExists(t, provider, legacyKey) {
		t.Fatalf("legacy nonce document was not removed")
	}
	stored, err = repo.RecordPlatformRequestNonce(ctx, "platform-1", "legacy-live", now, window)
	if err != nil || stored {
		t.Fatalf("imported live nonce must still be rejected: stored=%v err=%v", stored, err)
	}
	stored, err = repo.RecordPlatformRequestNonce(ctx, "platform-1", "legacy-expired", now, window)
	if err != nil || !stored {
		t.Fatalf("expired legacy nonce must be accepted: stored=%v err=%v", stored, err)
	}
}

func TestPlatformRegistryRepositoryNonceConcurrentReplay(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewPlatformRegistryRepository(provider.Write, provider.Read)
	ctx := context.Background()
	now := time.Date(2026, 6, 6, 12, 0, 0, 0, time.UTC)
	const workers = 8
	start := make(chan struct{})
	results := make(chan bool, workers)
	errs := make(chan error, workers)
	var wait sync.WaitGroup
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			stored, err := repo.RecordPlatformRequestNonce(ctx, "platform-1", "same-nonce", now, 10*time.Minute)
			if err != nil {
				errs <- err
				return
			}
			results <- stored
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent nonce record failed: %v", err)
	}
	accepted := 0
	for stored := range results {
		if stored {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("same nonce accepted %d times, want exactly 1", accepted)
	}
}

func TestPlatformRegistryRepositoryNonceCleanupSweepsExpiredRows(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewPlatformRegistryRepository(provider.Write, provider.Read)
	ctx := context.Background()
	now := time.Date(2026, 6, 7, 12, 0, 0, 0, time.UTC)
	oldNS := now.Add(-time.Hour).UnixNano()
	if _, err := provider.Write.Exec("INSERT INTO platform_request_nonces (platform_id, nonce, created_at_ns) VALUES (?, ?, ?)", "platform-old", "expired-nonce", oldNS); err != nil {
		t.Fatalf("insert expired nonce: %v", err)
	}
	lastPlatformNonceCleanupNS.Store(0)
	stored, err := repo.RecordPlatformRequestNonce(ctx, "platform-1", "fresh-nonce", now, 10*time.Minute)
	if err != nil || !stored {
		t.Fatalf("record fresh nonce: stored=%v err=%v", stored, err)
	}
	var oldCount int
	if err := provider.Read.QueryRow("SELECT COUNT(*) FROM platform_request_nonces WHERE nonce = 'expired-nonce'").Scan(&oldCount); err != nil {
		t.Fatalf("count expired nonce: %v", err)
	}
	if oldCount != 0 {
		t.Fatalf("expired nonce row was not swept: count=%d", oldCount)
	}
}

func TestPlatformRegistryRepositoryUpsertSingleEntries(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewPlatformRegistryRepository(provider.Write, provider.Read)
	ctx := context.Background()

	provider1 := store.PlatformProviderEntry{
		PlatformID:         "platform-1",
		PlatformName:       "Platform One",
		RegistrationStatus: "active",
		RequestedFeatures:  []string{"chat", "sync"},
		TenantDomains:      []store.PlatformTenantDomain{{HubTenantID: "tenant-a", Status: "active"}},
	}
	provider2 := store.PlatformProviderEntry{PlatformID: "platform-2", PlatformName: "Platform Two", RegistrationStatus: "active"}
	if err := repo.UpsertPlatformProvider(ctx, provider1); err != nil {
		t.Fatalf("upsert provider 1: %v", err)
	}
	if err := repo.UpsertPlatformProvider(ctx, provider2); err != nil {
		t.Fatalf("upsert provider 2: %v", err)
	}
	loaded, err := repo.LoadPlatformProviders(ctx)
	if err != nil || len(loaded) != 2 || loaded[0].PlatformID != "platform-1" || loaded[1].PlatformID != "platform-2" {
		t.Fatalf("providers after single upserts: len=%d err=%v providers=%#v", len(loaded), err, loaded)
	}

	updated := provider1
	updated.PlatformID = "PLATFORM-1"
	updated.PlatformName = "Platform One Updated"
	updated.RequestedFeatures = []string{"chat"}
	updated.TenantDomains = []store.PlatformTenantDomain{{HubTenantID: "tenant-b", Status: "active"}}
	if err := repo.UpsertPlatformProvider(ctx, updated); err != nil {
		t.Fatalf("upsert updated provider 1: %v", err)
	}
	loaded, err = repo.LoadPlatformProviders(ctx)
	if err != nil || len(loaded) != 2 {
		t.Fatalf("providers after update: len=%d err=%v", len(loaded), err)
	}
	if loaded[0].PlatformID != "platform-1" || loaded[0].PlatformName != "Platform One Updated" || len(loaded[0].RequestedFeatures) != 1 || len(loaded[0].TenantDomains) != 1 || loaded[0].TenantDomains[0].HubTenantID != "tenant-b" {
		t.Fatalf("provider 1 update mismatch: %#v", loaded[0])
	}
	if loaded[1].PlatformID != "platform-2" || loaded[1].PlatformName != "Platform Two" {
		t.Fatalf("provider 2 changed during single upsert: %#v", loaded[1])
	}
	gotProvider, found, err := repo.GetPlatformProvider(ctx, "PLATFORM-1")
	if err != nil || !found {
		t.Fatalf("get provider by case-insensitive id: found=%v err=%v", found, err)
	}
	if gotProvider.PlatformID != "platform-1" || gotProvider.PlatformName != "Platform One Updated" || len(gotProvider.RequestedFeatures) != 1 || gotProvider.RequestedFeatures[0] != "chat" || len(gotProvider.TenantDomains) != 1 || gotProvider.TenantDomains[0].HubTenantID != "tenant-b" {
		t.Fatalf("single provider read mismatch: %#v", gotProvider)
	}
	if _, found, err := repo.GetPlatformProvider(ctx, "platform-missing"); err != nil || found {
		t.Fatalf("missing provider returned found=%v err=%v", found, err)
	}
	domainUpdatedAt := "2026-06-05T00:00:00Z"
	updatedDomains, err := repo.UpdatePlatformProviderTenantDomains(ctx, "PLATFORM-1", []store.PlatformTenantDomain{{HubTenantID: "tenant-c", Status: "active"}}, domainUpdatedAt)
	if err != nil || !updatedDomains {
		t.Fatalf("update provider tenant domains: updated=%v err=%v", updatedDomains, err)
	}
	gotProvider, found, err = repo.GetPlatformProvider(ctx, "platform-1")
	if err != nil || !found {
		t.Fatalf("get provider after tenant domain update: found=%v err=%v", found, err)
	}
	if gotProvider.PlatformName != "Platform One Updated" || len(gotProvider.RequestedFeatures) != 1 || len(gotProvider.TenantDomains) != 1 || gotProvider.TenantDomains[0].HubTenantID != "tenant-c" || gotProvider.UpdatedAt != domainUpdatedAt {
		t.Fatalf("tenant domain update touched other provider fields: %#v", gotProvider)
	}
	if updatedDomains, err := repo.UpdatePlatformProviderTenantDomains(ctx, "platform-missing", nil, domainUpdatedAt); err != nil || updatedDomains {
		t.Fatalf("tenant domain update on missing provider returned updated=%v err=%v", updatedDomains, err)
	}

	runtime1 := store.MacLawSrvRuntimeEntry{RuntimeID: "maclawsrv", BaseURL: "https://runtime1.example", TenantIDs: []string{"tenant-a"}}
	runtime2 := store.MacLawSrvRuntimeEntry{RuntimeID: "maclawsrv_extra", BaseURL: "https://runtime2.example", TenantIDs: []string{"tenant-b"}}
	if err := repo.UpsertMacLawSrvRuntime(ctx, runtime1); err != nil {
		t.Fatalf("upsert runtime 1: %v", err)
	}
	if err := repo.UpsertMacLawSrvRuntime(ctx, runtime2); err != nil {
		t.Fatalf("upsert runtime 2: %v", err)
	}
	runtime1.TenantIDs = []string{"tenant-a", "tenant-c"}
	if err := repo.UpsertMacLawSrvRuntime(ctx, runtime1); err != nil {
		t.Fatalf("update runtime 1: %v", err)
	}
	loadedRuntimes, err := repo.LoadMacLawSrvRuntimes(ctx)
	if err != nil || len(loadedRuntimes) != 2 {
		t.Fatalf("runtimes after upserts: len=%d err=%v", len(loadedRuntimes), err)
	}
	if loadedRuntimes[0].RuntimeID != "maclawsrv" || len(loadedRuntimes[0].TenantIDs) != 2 || loadedRuntimes[0].TenantIDs[1] != "tenant-c" {
		t.Fatalf("runtime 1 update mismatch: %#v", loadedRuntimes[0])
	}
	if loadedRuntimes[1].RuntimeID != "maclawsrv_extra" || len(loadedRuntimes[1].TenantIDs) != 1 || loadedRuntimes[1].TenantIDs[0] != "tenant-b" {
		t.Fatalf("runtime 2 changed during single upsert: %#v", loadedRuntimes[1])
	}
}

func TestCardStoreOrderPayCodeLookupUsesTrimExpressionIndex(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	rows, err := provider.Read.Query(
		"EXPLAIN QUERY PLAN SELECT 1 FROM card_store_orders WHERE tenant_id = ? AND TRIM(pay_code) COLLATE NOCASE = ? AND LOWER(TRIM(status)) NOT IN (?, ?) LIMIT 1",
		store.DefaultTenantID, "CS123456", "paid", "issue_failed",
	)
	if err != nil {
		t.Fatalf("explain query plan: %v", err)
	}
	defer rows.Close()
	var details []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan query plan: %v", err)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("query plan rows: %v", err)
	}
	plan := strings.Join(details, "\n")
	if !strings.Contains(plan, "idx_card_store_orders_tenant_pay_code_trim") {
		t.Fatalf("pay code lookup does not use the expression index: %s", plan)
	}
	if strings.Contains(plan, "SCAN card_store_orders") {
		t.Fatalf("pay code lookup scans the table: %s", plan)
	}
	var oldIndexCount int
	if err := provider.Read.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_card_store_orders_tenant_pay_code'").Scan(&oldIndexCount); err != nil {
		t.Fatalf("count superseded pay code index: %v", err)
	}
	if oldIndexCount != 0 {
		t.Fatalf("superseded pay code index still exists: count=%d", oldIndexCount)
	}
}

func TestPlatformRegistryRepositoryRuntimeIDCaseInsensitive(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewPlatformRegistryRepository(provider.Write, provider.Read)
	ctx := context.Background()

	first := store.MacLawSrvRuntimeEntry{RuntimeID: "maclawsrv", BaseURL: "https://runtime.example", AdminSecret: "secret", TenantIDs: []string{"tenant-a"}}
	if err := repo.UpsertMacLawSrvRuntime(ctx, first); err != nil {
		t.Fatalf("upsert runtime: %v", err)
	}
	// A write that spells the runtime id with different case must update the
	// same row instead of creating a duplicate.
	renamed := store.MacLawSrvRuntimeEntry{RuntimeID: "MaClawSrv", BaseURL: "https://runtime2.example", AdminSecret: "secret2", TenantIDs: []string{"tenant-b"}}
	if err := repo.UpsertMacLawSrvRuntime(ctx, renamed); err != nil {
		t.Fatalf("upsert runtime with different case: %v", err)
	}
	runtimes, err := repo.LoadMacLawSrvRuntimes(ctx)
	if err != nil || len(runtimes) != 1 {
		t.Fatalf("runtime case variant created a second row: len=%d err=%v runtimes=%#v", len(runtimes), err, runtimes)
	}
	if runtimes[0].RuntimeID != "maclawsrv" || runtimes[0].BaseURL != "https://runtime2.example" || len(runtimes[0].TenantIDs) != 1 || runtimes[0].TenantIDs[0] != "tenant-b" {
		t.Fatalf("runtime update mismatch: %#v", runtimes[0])
	}
	// Import must keep the live row even when the legacy spelling differs in case.
	if err := repo.ImportMacLawSrvRuntimes(ctx, "", []store.MacLawSrvRuntimeEntry{{RuntimeID: "MACLAWSRV", BaseURL: "https://legacy.example", TenantIDs: []string{"tenant-legacy"}}}); err != nil {
		t.Fatalf("import runtime case variant: %v", err)
	}
	runtimes, err = repo.LoadMacLawSrvRuntimes(ctx)
	if err != nil || len(runtimes) != 1 || runtimes[0].BaseURL != "https://runtime2.example" || len(runtimes[0].TenantIDs) != 1 || runtimes[0].TenantIDs[0] != "tenant-b" {
		t.Fatalf("import overwrote live runtime: len=%d err=%v runtimes=%#v", len(runtimes), err, runtimes)
	}
	var rowCount, tenantRowCount int
	if err := provider.Read.QueryRow("SELECT COUNT(*) FROM maclawsrv_runtimes").Scan(&rowCount); err != nil || rowCount != 1 {
		t.Fatalf("runtime row count=%d err=%v", rowCount, err)
	}
	if err := provider.Read.QueryRow("SELECT COUNT(*) FROM maclawsrv_runtime_tenants").Scan(&tenantRowCount); err != nil || tenantRowCount != 1 {
		t.Fatalf("runtime tenant row count=%d err=%v", tenantRowCount, err)
	}
}

func TestPlatformRegistryRepositoryLoadsCaseVariantRuntimeRowsSeparately(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewPlatformRegistryRepository(provider.Write, provider.Read)
	// Two legacy rows that differ only in case must keep their own tenant
	// bindings instead of merging into one entry.
	for _, row := range []struct{ runtimeID, tenantID string }{{"runtime-legacy", "tenant-lower"}, {"RUNTIME-LEGACY", "tenant-upper"}} {
		if _, err := provider.Write.Exec("INSERT INTO maclawsrv_runtimes (runtime_id, base_url) VALUES (?, ?)", row.runtimeID, "https://"+row.runtimeID+".example"); err != nil {
			t.Fatalf("insert legacy runtime %s: %v", row.runtimeID, err)
		}
		if _, err := provider.Write.Exec("INSERT INTO maclawsrv_runtime_tenants (runtime_id, position, tenant_id) VALUES (?, 0, ?)", row.runtimeID, row.tenantID); err != nil {
			t.Fatalf("insert legacy runtime tenant %s: %v", row.runtimeID, err)
		}
	}
	runtimes, err := repo.LoadMacLawSrvRuntimes(context.Background())
	if err != nil || len(runtimes) != 2 {
		t.Fatalf("load legacy runtimes: len=%d err=%v runtimes=%#v", len(runtimes), err, runtimes)
	}
	byID := map[string][]string{}
	for _, runtime := range runtimes {
		byID[runtime.RuntimeID] = runtime.TenantIDs
	}
	if len(byID["runtime-legacy"]) != 1 || byID["runtime-legacy"][0] != "tenant-lower" {
		t.Fatalf("lower-case legacy runtime tenants mismatch: %#v", byID)
	}
	if len(byID["RUNTIME-LEGACY"]) != 1 || byID["RUNTIME-LEGACY"][0] != "tenant-upper" {
		t.Fatalf("upper-case legacy runtime tenants mismatch: %#v", byID)
	}
}

func TestPlatformRegistryRepositoryNoncePlatformIDCaseInsensitive(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	repo := NewPlatformRegistryRepository(provider.Write, provider.Read)
	ctx := context.Background()
	now := time.Date(2026, 6, 8, 12, 0, 0, 0, time.UTC)
	window := 10 * time.Minute

	stored, err := repo.RecordPlatformRequestNonce(ctx, "platform-1", "nonce-case", now, window)
	if err != nil || !stored {
		t.Fatalf("first nonce: stored=%v err=%v", stored, err)
	}
	for _, variant := range []string{"PLATFORM-1", " Platform-1 "} {
		stored, err = repo.RecordPlatformRequestNonce(ctx, variant, "nonce-case", now.Add(time.Second), window)
		if err != nil || stored {
			t.Fatalf("case variant %q bypassed replay protection: stored=%v err=%v", variant, stored, err)
		}
	}
	var storedPlatformID string
	if err := provider.Read.QueryRow("SELECT platform_id FROM platform_request_nonces WHERE nonce = 'nonce-case'").Scan(&storedPlatformID); err != nil || storedPlatformID != "platform-1" {
		t.Fatalf("nonce platform_id not normalized: platform_id=%q err=%v", storedPlatformID, err)
	}
}

func TestPlatformRequestNonceMigrationNormalizesPlatformIDCase(t *testing.T) {
	provider := newHubRecordsTestProvider(t)
	now := time.Date(2026, 6, 9, 12, 0, 0, 0, time.UTC)
	// A pre-normalization database can hold both spellings for one nonce.
	for _, row := range []struct {
		platformID string
		createdAt  time.Time
	}{{"PLATFORM-LEGACY", now}, {"platform-legacy", now.Add(time.Second)}} {
		if _, err := provider.Write.Exec(
			"INSERT INTO platform_request_nonces (platform_id, nonce, created_at_ns) VALUES (?, ?, ?)",
			row.platformID, "legacy-nonce", row.createdAt.UnixNano(),
		); err != nil {
			t.Fatalf("insert legacy nonce %s: %v", row.platformID, err)
		}
	}
	if err := RunMigrations(provider.Write); err != nil {
		t.Fatalf("rerun migrations: %v", err)
	}
	var rowCount int
	if err := provider.Read.QueryRow("SELECT COUNT(*) FROM platform_request_nonces WHERE nonce = 'legacy-nonce'").Scan(&rowCount); err != nil || rowCount != 1 {
		t.Fatalf("legacy duplicated nonce rows not collapsed: count=%d err=%v", rowCount, err)
	}
	var storedPlatformID string
	if err := provider.Read.QueryRow("SELECT platform_id FROM platform_request_nonces WHERE nonce = 'legacy-nonce'").Scan(&storedPlatformID); err != nil || storedPlatformID != "platform-legacy" {
		t.Fatalf("legacy nonce platform_id not normalized: platform_id=%q err=%v", storedPlatformID, err)
	}
	repo := NewPlatformRegistryRepository(provider.Write, provider.Read)
	stored, err := repo.RecordPlatformRequestNonce(context.Background(), "PLATFORM-LEGACY", "legacy-nonce", now.Add(2*time.Second), 10*time.Minute)
	if err != nil || stored {
		t.Fatalf("legacy uppercase nonce bypassed replay after migration: stored=%v err=%v", stored, err)
	}
}
