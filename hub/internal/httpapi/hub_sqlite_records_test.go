package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
	storesqlite "github.com/RapidAI/CodeClaw/hub/internal/store/sqlite"
)

func newHubRecordTableTestStore(t *testing.T) (*storesqlite.Provider, *store.Store) {
	t.Helper()
	provider, err := storesqlite.NewProvider(storesqlite.Config{
		DSN:               filepath.Join(t.TempDir(), "hub-records-http.db"),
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
	if err := storesqlite.RunMigrations(provider.Write); err != nil {
		t.Fatalf("run migrations: %v", err)
	}
	return provider, storesqlite.NewStore(provider)
}

func TestHubJSONRegistriesMigrateToTablesAndServeRequests(t *testing.T) {
	provider, hubStore := newHubRecordTableTestStore(t)
	system := hubStore.System
	ctx := context.Background()
	now := time.Now().UTC()

	tenant := &store.Tenant{ID: "tenant-a", Slug: "tenant-a", Name: "Tenant A", Status: "active", CreatedAt: now, UpdatedAt: now}
	if err := hubStore.Tenants.Create(ctx, tenant); err != nil {
		t.Fatalf("create tenant: %v", err)
	}

	defaultOrder := store.CardStoreOrder{OrderNo: "CS-LEGACY", TenantID: store.DefaultTenantID, ProductID: "service_day", ProductLabel: "Day Card", Email: "buyer@example.com", Amount: 12.34, Status: "created", CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-2 * time.Hour)}
	tenantOrder := store.CardStoreOrder{OrderNo: "CS-TENANT", TenantID: "tenant-a", ProductID: "service_day", ProductLabel: "Day Card", Email: "tenant@example.com", Amount: 9.99, Status: "created", PaymentMode: cardStorePaymentModeManual, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour)}
	writeSettingsJSON(t, system, cardStoreOrdersKey, cardStoreOrders{Orders: []cardStoreOrder{defaultOrder}})
	writeSettingsJSON(t, system, "tenant:tenant-a:"+cardStoreOrdersKey, cardStoreOrders{Orders: []cardStoreOrder{tenantOrder}})

	providerEntry := store.PlatformProviderEntry{
		PlatformID:         "platform-1",
		PlatformName:       "Platform One",
		PublicKeyPEM:       "public-key",
		RegistrationStatus: "active",
		RequestedFeatures:  []string{"chat"},
		TenantDomains:      []store.PlatformTenantDomain{{HubTenantID: "tenant-a", Status: "active"}},
		CreatedAt:          now.Format(time.RFC3339),
		UpdatedAt:          now.Format(time.RFC3339),
	}
	writeSettingsJSON(t, system, platformProviderRegistryKey, platformProviderRegistry{Providers: []platformProviderEntry{providerEntry}})
	writeSettingsJSON(t, system, macLawSrvRuntimeRegistryKey, macLawSrvRuntimeRegistry{Runtimes: []macLawSrvRuntimeEntry{{RuntimeID: maclawSrvRuntimePlatformID, BaseURL: "https://runtime.example", AdminSecret: "secret", TenantIDs: []string{"tenant-a"}}}})
	liveNonce := now.Add(-time.Minute).Format(time.RFC3339Nano)
	writeSettingsJSON(t, system, platformRequestNonceRegistryKey, platformRequestNonceRegistry{Nonces: map[string]string{
		"platform-1\x1flegacy-nonce": liveNonce,
	}})

	cardRepo := storesqlite.NewCardStoreOrderRepository(provider.Write, provider.Read)
	platformRepo := storesqlite.NewPlatformRegistryRepository(provider.Write, provider.Read)
	MigrateHubJSONRegistriesToTables(ctx, system, hubStore.Tenants, cardRepo, platformRepo)

	for _, key := range []string{cardStoreOrdersKey, "tenant:tenant-a:" + cardStoreOrdersKey, platformProviderRegistryKey, macLawSrvRuntimeRegistryKey, platformRequestNonceRegistryKey} {
		if raw, err := system.Get(ctx, key); err != nil || raw != "" {
			t.Fatalf("legacy settings key %q not removed: value=%q err=%v", key, raw, err)
		}
	}

	orders := loadCardStoreOrders(ctx, system)
	if len(orders.Orders) != 1 || orders.Orders[0].OrderNo != "CS-LEGACY" {
		t.Fatalf("default tenant orders not migrated: %#v", orders.Orders)
	}
	tenantSystem := scopedSystemSettingsForTenant("tenant-a", system)
	tenantOrders := loadCardStoreOrders(ctx, tenantSystem)
	if len(tenantOrders.Orders) != 1 || tenantOrders.Orders[0].OrderNo != "CS-TENANT" {
		t.Fatalf("tenant-a orders not migrated: %#v", tenantOrders.Orders)
	}

	// Updating one order must only touch that row and must not recreate the
	// legacy JSON document.
	tenantOrders.Orders[0].Status = "paid"
	tenantOrders.Orders[0].PaidAt = now
	tenantOrders.Orders[0].UpdatedAt = now
	if err := saveCardStoreOrder(ctx, tenantSystem, tenantOrders.Orders[0]); err != nil {
		t.Fatalf("save tenant order: %v", err)
	}
	updated, ok := findCardStoreOrder(ctx, tenantSystem, "CS-TENANT")
	if !ok || updated.Status != "paid" || !updated.PaidAt.Equal(now) {
		t.Fatalf("tenant order update not stored: ok=%v order=%#v", ok, updated)
	}
	if raw, err := system.Get(ctx, "tenant:tenant-a:"+cardStoreOrdersKey); err != nil || raw != "" {
		t.Fatalf("order update recreated legacy JSON: value=%q err=%v", raw, err)
	}
	if defaultOrders := loadCardStoreOrders(ctx, system); len(defaultOrders.Orders) != 1 || defaultOrders.Orders[0].Status != "created" {
		t.Fatalf("tenant update leaked into default orders: %#v", defaultOrders.Orders)
	}
	var rowCount int
	if err := provider.Read.QueryRow("SELECT COUNT(*) FROM card_store_orders WHERE tenant_id = 'tenant-a' AND order_no = 'CS-TENANT' AND status = 'paid'").Scan(&rowCount); err != nil || rowCount != 1 {
		t.Fatalf("tenant order row not in table: count=%d err=%v", rowCount, err)
	}

	if err := appendCardStoreOrder(ctx, system, store.CardStoreOrder{OrderNo: "CS-NEW", TenantID: store.DefaultTenantID, ProductID: "service_day", Amount: 1, Status: "created", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("append order: %v", err)
	}
	if _, ok := findCardStoreOrder(ctx, system, "CS-NEW"); !ok {
		t.Fatalf("new order missing after append")
	}
	if _, err := deleteCardStoreOrder(ctx, system, "CS-NEW"); err != nil {
		t.Fatalf("delete order: %v", err)
	}
	if _, ok := findCardStoreOrder(ctx, system, "CS-NEW"); ok {
		t.Fatalf("deleted order still found")
	}

	providers := loadPlatformProviderRegistry(ctx, system)
	if providers.find("platform-1") < 0 || len(providers.Providers) != 1 || len(providers.Providers[0].TenantDomains) != 1 {
		t.Fatalf("providers not migrated: %#v", providers.Providers)
	}
	providers.Providers[0].PlatformName = "Platform One Updated"
	if err := savePlatformProviderRegistry(ctx, system, providers); err != nil {
		t.Fatalf("save providers: %v", err)
	}
	if raw, err := system.Get(ctx, platformProviderRegistryKey); err != nil || raw != "" {
		t.Fatalf("provider save recreated legacy JSON: value=%q err=%v", raw, err)
	}
	if reloaded := loadPlatformProviderRegistry(ctx, system); reloaded.find("platform-1") < 0 || reloaded.Providers[0].PlatformName != "Platform One Updated" {
		t.Fatalf("provider update not persisted: %#v", reloaded.Providers)
	}

	runtimes := loadMacLawSrvRuntimeRegistry(ctx, system)
	if len(runtimes.Runtimes) != 1 || runtimes.Runtimes[0].BaseURL != "https://runtime.example" {
		t.Fatalf("runtimes not migrated: %#v", runtimes.Runtimes)
	}
	runtimes.Runtimes[0].BaseURL = "https://runtime2.example"
	if err := saveMacLawSrvRuntimeRegistry(ctx, system, runtimes); err != nil {
		t.Fatalf("save runtimes: %v", err)
	}
	if reloaded := loadMacLawSrvRuntimeRegistry(ctx, system); len(reloaded.Runtimes) != 1 || reloaded.Runtimes[0].BaseURL != "https://runtime2.example" {
		t.Fatalf("runtime update not persisted: %#v", reloaded.Runtimes)
	}

	stored, err := recordPlatformRequestNonce(ctx, system, "platform-1", "legacy-nonce", now)
	if err != nil || stored {
		t.Fatalf("migrated live nonce must be rejected: stored=%v err=%v", stored, err)
	}
	stored, err = recordPlatformRequestNonce(ctx, system, "platform-1", "fresh-nonce", now)
	if err != nil || !stored {
		t.Fatalf("fresh nonce must be accepted: stored=%v err=%v", stored, err)
	}
	stored, err = recordPlatformRequestNonce(ctx, system, "platform-1", "fresh-nonce", now.Add(time.Second))
	if err != nil || stored {
		t.Fatalf("replayed nonce must be rejected: stored=%v err=%v", stored, err)
	}
	if raw, err := system.Get(ctx, platformRequestNonceRegistryKey); err != nil || raw != "" {
		t.Fatalf("nonce record recreated legacy JSON: value=%q err=%v", raw, err)
	}
}

func TestCardStoreOrderTableLookupAndPayCodeExists(t *testing.T) {
	_, hubStore := newHubRecordTableTestStore(t)
	system := hubStore.System
	ctx := context.Background()
	now := time.Now().UTC()

	if err := appendCardStoreOrder(ctx, system, store.CardStoreOrder{
		OrderNo: "CS-LOOKUP", TenantID: store.DefaultTenantID, ProductID: "service_day", ProductLabel: "Day Card",
		Email: "buyer@example.com", Amount: 12.34, Status: "created", PayCode: "CS123456",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("append default order: %v", err)
	}
	if !cardStorePayCodeExists(ctx, system, "cs123456") {
		t.Fatalf("live order pay code must be reported as existing")
	}
	order, ok := findCardStoreOrder(ctx, system, "CS-LOOKUP")
	if !ok {
		t.Fatalf("order missing after append")
	}
	order.Status = "paid"
	order.UpdatedAt = now
	if err := saveCardStoreOrder(ctx, system, order); err != nil {
		t.Fatalf("mark order paid: %v", err)
	}
	if cardStorePayCodeExists(ctx, system, "CS123456") {
		t.Fatalf("paid order pay code must not block reuse")
	}

	tenantSystem := scopedSystemSettingsForTenant("tenant-a", system)
	if cardStorePayCodeExists(ctx, tenantSystem, "CS123456") {
		t.Fatalf("pay code lookup leaked across tenants")
	}
	if err := appendCardStoreOrder(ctx, tenantSystem, store.CardStoreOrder{
		OrderNo: "CS-TENANT-LOOKUP", TenantID: "tenant-a", ProductID: "service_day", ProductLabel: "Day Card",
		Email: "tenant@example.com", Amount: 9.99, Status: "created", PayCode: "CS777777",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("append tenant order: %v", err)
	}
	if !cardStorePayCodeExists(ctx, tenantSystem, "cs777777") {
		t.Fatalf("tenant order pay code must be visible in its tenant")
	}
	if cardStorePayCodeExists(ctx, system, "CS777777") {
		t.Fatalf("tenant order pay code leaked into default tenant")
	}

	handler := GetCardStoreOrderHandler(system)
	lookup := func(rawURL, orderNo string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, rawURL, nil)
		request.SetPathValue("orderNo", orderNo)
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	recorder := lookup("/api/card-store/orders/CS-LOOKUP?email=buyer@example.com", "CS-LOOKUP")
	if recorder.Code != http.StatusOK {
		t.Fatalf("order lookup status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil || payload["order_no"] != "CS-LOOKUP" {
		t.Fatalf("order lookup payload mismatch: payload=%#v err=%v", payload, err)
	}
	if code := lookup("/api/card-store/orders/CS-LOOKUP?email=other@example.com", "CS-LOOKUP").Code; code != http.StatusNotFound {
		t.Fatalf("order lookup with wrong email status = %d", code)
	}
	recorder = lookup("/api/card-store/orders/CS-TENANT-LOOKUP?tenant_id=tenant-a&email=tenant@example.com", "CS-TENANT-LOOKUP")
	if recorder.Code != http.StatusOK {
		t.Fatalf("tenant order lookup status = %d body=%s", recorder.Code, recorder.Body.String())
	}
	if code := lookup("/api/card-store/orders/CS-TENANT-LOOKUP?email=tenant@example.com", "CS-TENANT-LOOKUP").Code; code != http.StatusNotFound {
		t.Fatalf("tenant order lookup in default tenant status = %d", code)
	}
}

func TestPlatformRegistrySingleEntryHelpersUseTableRows(t *testing.T) {
	_, hubStore := newHubRecordTableTestStore(t)
	system := hubStore.System
	ctx := context.Background()

	provider1 := platformProviderEntry{PlatformID: "platform-1", PlatformName: "One", PublicKeyPEM: "key-1", RegistrationStatus: "active", RequestedFeatures: []string{"chat"}, TenantDomains: []platformTenantDomain{{HubTenantID: "tenant-a", Status: "active"}}}
	provider2 := platformProviderEntry{PlatformID: "platform-2", PlatformName: "Two", PublicKeyPEM: "key-2", RegistrationStatus: "active"}
	if err := savePlatformProviderEntry(ctx, system, provider1); err != nil {
		t.Fatalf("save provider 1: %v", err)
	}
	if err := savePlatformProviderEntry(ctx, system, provider2); err != nil {
		t.Fatalf("save provider 2: %v", err)
	}
	if raw, err := system.Get(ctx, platformProviderRegistryKey); err != nil || raw != "" {
		t.Fatalf("single provider save wrote legacy JSON: value=%q err=%v", raw, err)
	}
	provider1.PlatformName = "One Updated"
	provider1.TenantDomains = []platformTenantDomain{{HubTenantID: "tenant-b", Status: "active"}}
	if err := savePlatformProviderEntry(ctx, system, provider1); err != nil {
		t.Fatalf("update provider 1: %v", err)
	}
	providers := loadPlatformProviderRegistry(ctx, system)
	if len(providers.Providers) != 2 || providers.find("platform-1") < 0 || providers.find("platform-2") < 0 {
		t.Fatalf("providers after single saves: %#v", providers.Providers)
	}
	p1 := providers.Providers[providers.find("platform-1")]
	if p1.PlatformName != "One Updated" || len(p1.RequestedFeatures) != 1 || len(p1.TenantDomains) != 1 || p1.TenantDomains[0].HubTenantID != "tenant-b" {
		t.Fatalf("provider 1 update mismatch: %#v", p1)
	}
	if p2 := providers.Providers[providers.find("platform-2")]; p2.PlatformName != "Two" || p2.PublicKeyPEM != "key-2" {
		t.Fatalf("provider 2 changed: %#v", p2)
	}

	if err := upsertMacLawSrvRuntimeRegistry(ctx, system, "tenant-a", "https://runtime.example", "secret"); err != nil {
		t.Fatalf("upsert runtime for tenant-a: %v", err)
	}
	if err := upsertMacLawSrvRuntimeRegistry(ctx, system, "tenant-b", "https://runtime.example", ""); err != nil {
		t.Fatalf("upsert runtime for tenant-b: %v", err)
	}
	if raw, err := system.Get(ctx, macLawSrvRuntimeRegistryKey); err != nil || raw != "" {
		t.Fatalf("single runtime save wrote legacy JSON: value=%q err=%v", raw, err)
	}
	runtimes := loadMacLawSrvRuntimeRegistry(ctx, system)
	if len(runtimes.Runtimes) != 1 {
		t.Fatalf("expected one runtime, got %#v", runtimes.Runtimes)
	}
	runtime := runtimes.Runtimes[0]
	if runtime.AdminSecret != "secret" || len(runtime.TenantIDs) != 2 || runtime.TenantIDs[0] != "tenant-a" || runtime.TenantIDs[1] != "tenant-b" {
		t.Fatalf("runtime merge mismatch: %#v", runtime)
	}
}

func TestPlatformProviderTableRegistrationAuthAndDomains(t *testing.T) {
	provider, hubStore := newHubRecordTableTestStore(t)
	system := hubStore.System
	ctx := context.Background()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	publicKey := strings.TrimSpace(testPlatformPublicKeyPEM(t, privateKey))
	registerPayload := map[string]any{
		"platform_id":             "platform-1",
		"platform_name":           "Table Provider",
		"callback_base_url":       "https://ve.example.com/",
		"public_key":              publicKey,
		"public_key_fingerprint":  "SHA256:table",
		"virtual_mail_domain":     "VE.EXAMPLE.COM",
		"requested_features":      []string{"employees", "tenants"},
		"registration_request_id": "req-table",
	}
	registerReq := newSignedPlatformJSONRequest(t, http.MethodPost, "/api/platform/providers/register", "platform-1", privateKey, registerPayload)
	registerRec := httptest.NewRecorder()
	PlatformProviderRegisterHandler(system)(registerRec, registerReq)
	if registerRec.Code != http.StatusOK {
		t.Fatalf("register status=%d body=%s", registerRec.Code, registerRec.Body.String())
	}
	if raw, err := system.Get(ctx, platformProviderRegistryKey); err != nil || raw != "" {
		t.Fatalf("provider registration wrote legacy JSON: value=%q err=%v", raw, err)
	}
	var providerCount, featureCount int
	if err := provider.Read.QueryRow("SELECT COUNT(*) FROM platform_providers WHERE platform_id = 'platform-1'").Scan(&providerCount); err != nil || providerCount != 1 {
		t.Fatalf("provider row count=%d err=%v", providerCount, err)
	}
	if err := provider.Read.QueryRow("SELECT COUNT(*) FROM platform_provider_features WHERE platform_id = 'platform-1'").Scan(&featureCount); err != nil || featureCount != 2 {
		t.Fatalf("provider feature count=%d err=%v", featureCount, err)
	}

	diagnoseReq := newSignedPlatformRawRequest(t, http.MethodGet, "/api/platform/providers/diagnose", "PLATFORM-1", privateKey, nil)
	diagnoseRec := httptest.NewRecorder()
	PlatformProviderDiagnoseHandler(system)(diagnoseRec, diagnoseReq)
	if diagnoseRec.Code != http.StatusOK {
		t.Fatalf("diagnose status=%d body=%s", diagnoseRec.Code, diagnoseRec.Body.String())
	}
	var diagnose map[string]any
	if err := json.Unmarshal(diagnoseRec.Body.Bytes(), &diagnose); err != nil || diagnose["platform_id"] != "platform-1" {
		t.Fatalf("diagnose payload mismatch: %#v err=%v", diagnose, err)
	}

	domainsReq := newSignedPlatformJSONRequest(t, http.MethodPost, "/api/platform/providers/tenant-domains", "platform-1", privateKey, map[string]any{
		"tenant_domains": []map[string]any{{"hub_tenant_id": "tenant-x", "status": "active"}},
	})
	domainsRec := httptest.NewRecorder()
	PlatformTenantDomainsHandler(system)(domainsRec, domainsReq)
	if domainsRec.Code != http.StatusOK {
		t.Fatalf("tenant domains status=%d body=%s", domainsRec.Code, domainsRec.Body.String())
	}
	loaded, found, err := loadPlatformProviderEntry(ctx, system, "Platform-1")
	if err != nil || !found {
		t.Fatalf("load provider after domains update: found=%v err=%v", found, err)
	}
	if loaded.PlatformName != "Table Provider" || len(loaded.RequestedFeatures) != 2 || len(loaded.TenantDomains) != 1 || loaded.TenantDomains[0].HubTenantID != "tenant-x" {
		t.Fatalf("provider after domains update mismatch: %#v", loaded)
	}

	hijackKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate hijack key: %v", err)
	}
	hijackReq := newSignedPlatformJSONRequest(t, http.MethodPost, "/api/platform/providers/register", "platform-1", hijackKey, map[string]any{
		"platform_id": "platform-1",
		"public_key":  testPlatformPublicKeyPEM(t, hijackKey),
	})
	hijackRec := httptest.NewRecorder()
	PlatformProviderRegisterHandler(system)(hijackRec, hijackReq)
	if hijackRec.Code != http.StatusForbidden {
		t.Fatalf("hijack register status=%d body=%s", hijackRec.Code, hijackRec.Body.String())
	}
	loaded, found, err = loadPlatformProviderEntry(ctx, system, "platform-1")
	if err != nil || !found || loaded.PublicKeyPEM != publicKey {
		t.Fatalf("provider key changed after hijack attempt: found=%v err=%v provider=%#v", found, err, loaded)
	}
}

func TestUpsertMacLawSrvRuntimeRegistrySerializesConcurrentTenants(t *testing.T) {
	_, hubStore := newHubRecordTableTestStore(t)
	system := hubStore.System
	ctx := context.Background()
	const tenantCount = 8
	var wait sync.WaitGroup
	errs := make(chan error, tenantCount)
	for i := 0; i < tenantCount; i++ {
		tenantID := fmt.Sprintf("tenant-%02d", i)
		wait.Add(1)
		go func() {
			defer wait.Done()
			errs <- upsertMacLawSrvRuntimeRegistry(ctx, system, tenantID, "https://runtime.example", "secret")
		}()
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent runtime upsert failed: %v", err)
		}
	}
	runtime, found := loadMacLawSrvRuntimeRegistry(ctx, system).findForTenant("tenant-00")
	if !found {
		t.Fatalf("runtime missing after concurrent upserts")
	}
	seen := make(map[string]bool, len(runtime.TenantIDs))
	for _, id := range runtime.TenantIDs {
		seen[id] = true
	}
	if len(seen) != tenantCount {
		t.Fatalf("tenant bindings lost under concurrency: got %d (%v)", len(seen), runtime.TenantIDs)
	}
	for i := 0; i < tenantCount; i++ {
		tenantID := fmt.Sprintf("tenant-%02d", i)
		if !seen[tenantID] {
			t.Fatalf("tenant binding %s missing: %v", tenantID, runtime.TenantIDs)
		}
	}
}

func TestMacLawSrvRuntimeTableWriteNormalizesRuntimeIDCase(t *testing.T) {
	_, hubStore := newHubRecordTableTestStore(t)
	system := hubStore.System
	ctx := context.Background()

	if err := saveMacLawSrvRuntimeEntry(ctx, system, macLawSrvRuntimeEntry{RuntimeID: "maclawsrv", BaseURL: "https://runtime.example", AdminSecret: "secret", TenantIDs: []string{"tenant-a"}}); err != nil {
		t.Fatalf("save runtime: %v", err)
	}
	if err := saveMacLawSrvRuntimeEntry(ctx, system, macLawSrvRuntimeEntry{RuntimeID: "MaClawSrv", BaseURL: "https://runtime2.example", AdminSecret: "secret2", TenantIDs: []string{"tenant-b"}}); err != nil {
		t.Fatalf("save runtime with different id case: %v", err)
	}
	runtimes := loadMacLawSrvRuntimeRegistry(ctx, system).Runtimes
	if len(runtimes) != 1 || runtimes[0].RuntimeID != "maclawsrv" || runtimes[0].BaseURL != "https://runtime2.example" || len(runtimes[0].TenantIDs) != 1 || runtimes[0].TenantIDs[0] != "tenant-b" {
		t.Fatalf("case variant runtime was not merged into one row: %#v", runtimes)
	}
}

func writeSettingsJSON(t *testing.T, system store.SystemSettingsRepository, key string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal settings value: %v", err)
	}
	if err := system.Set(context.Background(), key, string(data)); err != nil {
		t.Fatalf("write settings key %s: %v", key, err)
	}
}
