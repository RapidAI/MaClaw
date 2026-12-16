package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type platformRegistryRepo struct {
	db, readDB *sql.DB
}

// NewPlatformRegistryRepository returns the SQLite-backed platform registry
// store (providers, MaClawSrv runtimes and signed-request nonces).
func NewPlatformRegistryRepository(db, readDB *sql.DB) store.PlatformRegistryRepository {
	if readDB == nil {
		readDB = db
	}
	return &platformRegistryRepo{db: db, readDB: readDB}
}

func (r *platformRegistryRepo) LoadPlatformProviders(ctx context.Context) ([]store.PlatformProviderEntry, error) {
	if r == nil || r.readDB == nil {
		return nil, errors.New("platform registry repository is not available")
	}
	// The parent rows and both child tables are read in one snapshot. Separate
	// queries could otherwise pair a provider with features or tenant domains
	// from another concurrent update.
	readTx, err := r.readDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = readTx.Rollback() }()
	rows, err := readTx.QueryContext(ctx,
		"SELECT platform_id, platform_name, callback_base_url, public_key_pem, public_key_fingerprint, virtual_mail_domain, callback_secret, registration_status, registration_request_id, created_at, updated_at FROM platform_providers ORDER BY platform_id ASC")
	if err != nil {
		return nil, err
	}
	providers := []store.PlatformProviderEntry{}
	index := make(map[string]int)
	for rows.Next() {
		var provider store.PlatformProviderEntry
		if err := rows.Scan(
			&provider.PlatformID,
			&provider.PlatformName,
			&provider.CallbackBaseURL,
			&provider.PublicKeyPEM,
			&provider.PublicKeyFingerprint,
			&provider.VirtualMailDomain,
			&provider.CallbackSecret,
			&provider.RegistrationStatus,
			&provider.RegistrationRequestID,
			&provider.CreatedAt,
			&provider.UpdatedAt,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		index[strings.ToLower(strings.TrimSpace(provider.PlatformID))] = len(providers)
		providers = append(providers, provider)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	featureRows, err := readTx.QueryContext(ctx,
		"SELECT platform_id, feature FROM platform_provider_features ORDER BY platform_id ASC, position ASC")
	if err != nil {
		return nil, err
	}
	for featureRows.Next() {
		var platformID, feature string
		if err := featureRows.Scan(&platformID, &feature); err != nil {
			_ = featureRows.Close()
			return nil, err
		}
		if idx, ok := index[strings.ToLower(strings.TrimSpace(platformID))]; ok {
			providers[idx].RequestedFeatures = append(providers[idx].RequestedFeatures, feature)
		}
	}
	if err := featureRows.Err(); err != nil {
		_ = featureRows.Close()
		return nil, err
	}
	if err := featureRows.Close(); err != nil {
		return nil, err
	}
	domainRows, err := readTx.QueryContext(ctx,
		"SELECT platform_id, tenant_id, tenant_code, tenant_name, hub_tenant_id, hub_tenant_code, virtual_mail_domain, status FROM platform_provider_tenant_domains ORDER BY platform_id ASC, position ASC")
	if err != nil {
		return nil, err
	}
	for domainRows.Next() {
		var platformID string
		var domain store.PlatformTenantDomain
		if err := domainRows.Scan(
			&platformID,
			&domain.TenantID,
			&domain.TenantCode,
			&domain.TenantName,
			&domain.HubTenantID,
			&domain.HubTenantCode,
			&domain.VirtualMailDomain,
			&domain.Status,
		); err != nil {
			_ = domainRows.Close()
			return nil, err
		}
		if idx, ok := index[strings.ToLower(strings.TrimSpace(platformID))]; ok {
			providers[idx].TenantDomains = append(providers[idx].TenantDomains, domain)
		}
	}
	if err := domainRows.Err(); err != nil {
		_ = domainRows.Close()
		return nil, err
	}
	if err := domainRows.Close(); err != nil {
		return nil, err
	}
	return providers, nil
}

func (r *platformRegistryRepo) GetPlatformProvider(ctx context.Context, platformID string) (store.PlatformProviderEntry, bool, error) {
	if r == nil || r.readDB == nil {
		return store.PlatformProviderEntry{}, false, errors.New("platform registry repository is not available")
	}
	platformID = strings.TrimSpace(platformID)
	if platformID == "" {
		return store.PlatformProviderEntry{}, false, nil
	}
	readTx, err := r.readDB.BeginTx(ctx, nil)
	if err != nil {
		return store.PlatformProviderEntry{}, false, err
	}
	defer func() { _ = readTx.Rollback() }()
	var provider store.PlatformProviderEntry
	err = readTx.QueryRowContext(ctx,
		"SELECT platform_id, platform_name, callback_base_url, public_key_pem, public_key_fingerprint, virtual_mail_domain, callback_secret, registration_status, registration_request_id, created_at, updated_at FROM platform_providers WHERE platform_id = ?",
		platformID,
	).Scan(
		&provider.PlatformID,
		&provider.PlatformName,
		&provider.CallbackBaseURL,
		&provider.PublicKeyPEM,
		&provider.PublicKeyFingerprint,
		&provider.VirtualMailDomain,
		&provider.CallbackSecret,
		&provider.RegistrationStatus,
		&provider.RegistrationRequestID,
		&provider.CreatedAt,
		&provider.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return store.PlatformProviderEntry{}, false, nil
	}
	if err != nil {
		return store.PlatformProviderEntry{}, false, err
	}
	canonicalID := provider.PlatformID
	featureRows, err := readTx.QueryContext(ctx,
		"SELECT feature FROM platform_provider_features WHERE platform_id = ? ORDER BY position ASC",
		canonicalID,
	)
	if err != nil {
		return store.PlatformProviderEntry{}, false, err
	}
	for featureRows.Next() {
		var feature string
		if err := featureRows.Scan(&feature); err != nil {
			_ = featureRows.Close()
			return store.PlatformProviderEntry{}, false, err
		}
		provider.RequestedFeatures = append(provider.RequestedFeatures, feature)
	}
	if err := featureRows.Err(); err != nil {
		_ = featureRows.Close()
		return store.PlatformProviderEntry{}, false, err
	}
	if err := featureRows.Close(); err != nil {
		return store.PlatformProviderEntry{}, false, err
	}
	domainRows, err := readTx.QueryContext(ctx,
		"SELECT tenant_id, tenant_code, tenant_name, hub_tenant_id, hub_tenant_code, virtual_mail_domain, status FROM platform_provider_tenant_domains WHERE platform_id = ? ORDER BY position ASC",
		canonicalID,
	)
	if err != nil {
		return store.PlatformProviderEntry{}, false, err
	}
	for domainRows.Next() {
		var domain store.PlatformTenantDomain
		if err := domainRows.Scan(
			&domain.TenantID,
			&domain.TenantCode,
			&domain.TenantName,
			&domain.HubTenantID,
			&domain.HubTenantCode,
			&domain.VirtualMailDomain,
			&domain.Status,
		); err != nil {
			_ = domainRows.Close()
			return store.PlatformProviderEntry{}, false, err
		}
		provider.TenantDomains = append(provider.TenantDomains, domain)
	}
	if err := domainRows.Err(); err != nil {
		_ = domainRows.Close()
		return store.PlatformProviderEntry{}, false, err
	}
	if err := domainRows.Close(); err != nil {
		return store.PlatformProviderEntry{}, false, err
	}
	return provider, true, nil
}

func (r *platformRegistryRepo) SavePlatformProviders(ctx context.Context, providers []store.PlatformProviderEntry) error {
	if r == nil || r.db == nil {
		return errors.New("platform registry repository is not available")
	}
	sorted := append([]store.PlatformProviderEntry(nil), providers...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].PlatformID < sorted[j].PlatformID })
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	for _, provider := range sorted {
		if strings.TrimSpace(provider.PlatformID) == "" {
			return errors.New("platform_id is required")
		}
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM platform_provider_features"); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM platform_provider_tenant_domains"); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM platform_providers"); err != nil {
		return err
	}
	for _, provider := range sorted {
		if err := upsertPlatformProviderTx(ctx, conn, provider); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

func (r *platformRegistryRepo) UpdatePlatformProviderTenantDomains(ctx context.Context, platformID string, domains []store.PlatformTenantDomain, updatedAt string) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("platform registry repository is not available")
	}
	platformID = strings.TrimSpace(platformID)
	if platformID == "" {
		return false, nil
	}
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return false, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	var canonicalID string
	if err := conn.QueryRowContext(ctx, "SELECT platform_id FROM platform_providers WHERE platform_id = ?", platformID).Scan(&canonicalID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if _, err := conn.ExecContext(ctx, "UPDATE platform_providers SET updated_at = ? WHERE platform_id = ?", updatedAt, canonicalID); err != nil {
		return false, err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM platform_provider_tenant_domains WHERE platform_id = ?", canonicalID); err != nil {
		return false, err
	}
	for position, domain := range domains {
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO platform_provider_tenant_domains (platform_id, position, tenant_id, tenant_code, tenant_name, hub_tenant_id, hub_tenant_code, virtual_mail_domain, status) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			canonicalID,
			position,
			domain.TenantID,
			domain.TenantCode,
			domain.TenantName,
			domain.HubTenantID,
			domain.HubTenantCode,
			domain.VirtualMailDomain,
			domain.Status,
		); err != nil {
			return false, err
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return false, err
	}
	committed = true
	return true, nil
}

func (r *platformRegistryRepo) CreatePlatformProviderIfAbsent(ctx context.Context, provider store.PlatformProviderEntry) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("platform registry repository is not available")
	}
	platformID := strings.TrimSpace(provider.PlatformID)
	if platformID == "" {
		return false, errors.New("platform_id is required")
	}
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return false, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	created, err := insertPlatformProviderIfAbsentTx(ctx, conn, provider)
	if err != nil {
		return false, err
	}
	if !created {
		return false, nil
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return false, err
	}
	committed = true
	return true, nil
}

func insertPlatformProviderIfAbsentTx(ctx context.Context, conn *sql.Conn, provider store.PlatformProviderEntry) (bool, error) {
	platformID := strings.TrimSpace(provider.PlatformID)
	if platformID == "" {
		return false, errors.New("platform_id is required")
	}
	result, err := conn.ExecContext(ctx,
		"INSERT INTO platform_providers (platform_id, platform_name, callback_base_url, public_key_pem, public_key_fingerprint, virtual_mail_domain, callback_secret, registration_status, registration_request_id, created_at, updated_at) "+
			"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(platform_id) DO NOTHING",
		platformID,
		provider.PlatformName,
		provider.CallbackBaseURL,
		provider.PublicKeyPEM,
		provider.PublicKeyFingerprint,
		provider.VirtualMailDomain,
		provider.CallbackSecret,
		provider.RegistrationStatus,
		provider.RegistrationRequestID,
		provider.CreatedAt,
		provider.UpdatedAt,
	)
	if err != nil {
		return false, err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if inserted == 0 {
		return false, nil
	}
	if err := replacePlatformProviderChildrenTx(ctx, conn, platformID, provider); err != nil {
		return false, err
	}
	return true, nil
}

func (r *platformRegistryRepo) UpsertPlatformProvider(ctx context.Context, provider store.PlatformProviderEntry) error {
	if r == nil || r.db == nil {
		return errors.New("platform registry repository is not available")
	}
	if strings.TrimSpace(provider.PlatformID) == "" {
		return errors.New("platform_id is required")
	}
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	if err := upsertPlatformProviderTx(ctx, conn, provider); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

func (r *platformRegistryRepo) ImportPlatformProviders(ctx context.Context, sourceKey string, providers []store.PlatformProviderEntry) error {
	if r == nil || r.db == nil {
		return errors.New("platform registry repository is not available")
	}
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	for _, provider := range providers {
		if strings.TrimSpace(provider.PlatformID) == "" {
			continue
		}
		// Import is a one-time migration: a live row that already exists is
		// newer than the legacy document and must not be overwritten.
		if _, err := insertPlatformProviderIfAbsentTx(ctx, conn, provider); err != nil {
			return err
		}
	}
	if strings.TrimSpace(sourceKey) != "" {
		if _, err := conn.ExecContext(ctx, "DELETE FROM system_settings WHERE key = ?", sourceKey); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

func upsertPlatformProviderTx(ctx context.Context, conn *sql.Conn, provider store.PlatformProviderEntry) error {
	platformID := strings.TrimSpace(provider.PlatformID)
	// platform_id is COLLATE NOCASE: an update that spells the id with a
	// different case must keep the stored spelling so the child rows match
	// the parent row.
	var existingID string
	if err := conn.QueryRowContext(ctx, "SELECT platform_id FROM platform_providers WHERE platform_id = ?", platformID).Scan(&existingID); err == nil {
		if strings.TrimSpace(existingID) != "" {
			platformID = existingID
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := conn.ExecContext(ctx,
		"INSERT INTO platform_providers (platform_id, platform_name, callback_base_url, public_key_pem, public_key_fingerprint, virtual_mail_domain, callback_secret, registration_status, registration_request_id, created_at, updated_at) "+
			"VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) "+
			"ON CONFLICT(platform_id) DO UPDATE SET platform_name = excluded.platform_name, callback_base_url = excluded.callback_base_url, public_key_pem = excluded.public_key_pem, public_key_fingerprint = excluded.public_key_fingerprint, virtual_mail_domain = excluded.virtual_mail_domain, callback_secret = excluded.callback_secret, registration_status = excluded.registration_status, registration_request_id = excluded.registration_request_id, created_at = excluded.created_at, updated_at = excluded.updated_at",
		platformID,
		provider.PlatformName,
		provider.CallbackBaseURL,
		provider.PublicKeyPEM,
		provider.PublicKeyFingerprint,
		provider.VirtualMailDomain,
		provider.CallbackSecret,
		provider.RegistrationStatus,
		provider.RegistrationRequestID,
		provider.CreatedAt,
		provider.UpdatedAt,
	); err != nil {
		return err
	}
	if err := replacePlatformProviderChildrenTx(ctx, conn, platformID, provider); err != nil {
		return err
	}
	return nil
}

func replacePlatformProviderChildrenTx(ctx context.Context, conn *sql.Conn, platformID string, provider store.PlatformProviderEntry) error {
	if _, err := conn.ExecContext(ctx, "DELETE FROM platform_provider_features WHERE platform_id = ?", platformID); err != nil {
		return err
	}
	for position, feature := range provider.RequestedFeatures {
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO platform_provider_features (platform_id, position, feature) VALUES (?, ?, ?)",
			platformID, position, feature,
		); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM platform_provider_tenant_domains WHERE platform_id = ?", platformID); err != nil {
		return err
	}
	for position, domain := range provider.TenantDomains {
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO platform_provider_tenant_domains (platform_id, position, tenant_id, tenant_code, tenant_name, hub_tenant_id, hub_tenant_code, virtual_mail_domain, status) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			platformID,
			position,
			domain.TenantID,
			domain.TenantCode,
			domain.TenantName,
			domain.HubTenantID,
			domain.HubTenantCode,
			domain.VirtualMailDomain,
			domain.Status,
		); err != nil {
			return err
		}
	}
	return nil
}

func (r *platformRegistryRepo) LoadMacLawSrvRuntimes(ctx context.Context) ([]store.MacLawSrvRuntimeEntry, error) {
	if r == nil || r.readDB == nil {
		return nil, errors.New("platform registry repository is not available")
	}
	readTx, err := r.readDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = readTx.Rollback() }()
	rows, err := readTx.QueryContext(ctx,
		"SELECT runtime_id, base_url, admin_secret, created_at, updated_at FROM maclawsrv_runtimes ORDER BY runtime_id ASC")
	if err != nil {
		return nil, err
	}
	runtimes := []store.MacLawSrvRuntimeEntry{}
	index := make(map[string]int)
	for rows.Next() {
		var runtime store.MacLawSrvRuntimeEntry
		if err := rows.Scan(&runtime.RuntimeID, &runtime.BaseURL, &runtime.AdminSecret, &runtime.CreatedAt, &runtime.UpdatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		// The child rows carry the exact runtime_id written with the parent.
		// Index by the stored spelling so two legacy rows that differ only in
		// case can never merge one row's tenant bindings into the other.
		index[strings.TrimSpace(runtime.RuntimeID)] = len(runtimes)
		runtimes = append(runtimes, runtime)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	tenantRows, err := readTx.QueryContext(ctx,
		"SELECT runtime_id, tenant_id FROM maclawsrv_runtime_tenants ORDER BY runtime_id ASC, position ASC")
	if err != nil {
		return nil, err
	}
	for tenantRows.Next() {
		var runtimeID, tenantID string
		if err := tenantRows.Scan(&runtimeID, &tenantID); err != nil {
			_ = tenantRows.Close()
			return nil, err
		}
		if idx, ok := index[strings.TrimSpace(runtimeID)]; ok {
			runtimes[idx].TenantIDs = append(runtimes[idx].TenantIDs, tenantID)
		}
	}
	if err := tenantRows.Err(); err != nil {
		_ = tenantRows.Close()
		return nil, err
	}
	if err := tenantRows.Close(); err != nil {
		return nil, err
	}
	return runtimes, nil
}

func (r *platformRegistryRepo) SaveMacLawSrvRuntimes(ctx context.Context, runtimes []store.MacLawSrvRuntimeEntry) error {
	if r == nil || r.db == nil {
		return errors.New("platform registry repository is not available")
	}
	sorted := append([]store.MacLawSrvRuntimeEntry(nil), runtimes...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].RuntimeID < sorted[j].RuntimeID })
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	for _, runtime := range sorted {
		if strings.TrimSpace(runtime.RuntimeID) == "" {
			return errors.New("runtime_id is required")
		}
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM maclawsrv_runtime_tenants"); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM maclawsrv_runtimes"); err != nil {
		return err
	}
	for _, runtime := range sorted {
		if err := upsertMacLawSrvRuntimeTx(ctx, conn, runtime); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

func (r *platformRegistryRepo) UpsertMacLawSrvRuntime(ctx context.Context, runtime store.MacLawSrvRuntimeEntry) error {
	if r == nil || r.db == nil {
		return errors.New("platform registry repository is not available")
	}
	if strings.TrimSpace(runtime.RuntimeID) == "" {
		return errors.New("runtime_id is required")
	}
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	if err := upsertMacLawSrvRuntimeTx(ctx, conn, runtime); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

func (r *platformRegistryRepo) ImportMacLawSrvRuntimes(ctx context.Context, sourceKey string, runtimes []store.MacLawSrvRuntimeEntry) error {
	if r == nil || r.db == nil {
		return errors.New("platform registry repository is not available")
	}
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	for _, runtime := range runtimes {
		if strings.TrimSpace(runtime.RuntimeID) == "" {
			continue
		}
		// Same as provider import: never replace an existing live runtime row.
		if _, err := insertMacLawSrvRuntimeIfAbsentTx(ctx, conn, runtime); err != nil {
			return err
		}
	}
	if strings.TrimSpace(sourceKey) != "" {
		if _, err := conn.ExecContext(ctx, "DELETE FROM system_settings WHERE key = ?", sourceKey); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

func insertMacLawSrvRuntimeIfAbsentTx(ctx context.Context, conn *sql.Conn, runtime store.MacLawSrvRuntimeEntry) (bool, error) {
	runtimeID := strings.TrimSpace(runtime.RuntimeID)
	if runtimeID == "" {
		return false, errors.New("runtime_id is required")
	}
	// runtime_id is a case-sensitive primary key, but every registry lookup
	// (findForTenant, saveMacLawSrvRuntimeEntry) treats ids case-insensitively.
	// Check for an existing row under either spelling so an import or a
	// differently-cased write can never create a second row for one runtime.
	var existingID string
	switch err := conn.QueryRowContext(ctx, "SELECT runtime_id FROM maclawsrv_runtimes WHERE runtime_id COLLATE NOCASE = ?", runtimeID).Scan(&existingID); {
	case err == nil:
		return false, nil
	case !errors.Is(err, sql.ErrNoRows):
		return false, err
	}
	result, err := conn.ExecContext(ctx,
		"INSERT INTO maclawsrv_runtimes (runtime_id, base_url, admin_secret, created_at, updated_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT(runtime_id) DO NOTHING",
		runtimeID,
		runtime.BaseURL,
		runtime.AdminSecret,
		runtime.CreatedAt,
		runtime.UpdatedAt,
	)
	if err != nil {
		return false, err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if inserted == 0 {
		return false, nil
	}
	for position, tenantID := range runtime.TenantIDs {
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO maclawsrv_runtime_tenants (runtime_id, position, tenant_id) VALUES (?, ?, ?)",
			runtimeID, position, tenantID,
		); err != nil {
			return false, err
		}
	}
	return true, nil
}

func upsertMacLawSrvRuntimeTx(ctx context.Context, conn *sql.Conn, runtime store.MacLawSrvRuntimeEntry) error {
	runtimeID := strings.TrimSpace(runtime.RuntimeID)
	// Keep the stored spelling of an existing runtime so a write that spells
	// the id with different case updates that row and its tenant bindings
	// instead of creating a case-variant duplicate.
	var existingID string
	switch err := conn.QueryRowContext(ctx, "SELECT runtime_id FROM maclawsrv_runtimes WHERE runtime_id COLLATE NOCASE = ?", runtimeID).Scan(&existingID); {
	case err == nil:
		if strings.TrimSpace(existingID) != "" {
			runtimeID = existingID
		}
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	if _, err := conn.ExecContext(ctx,
		"INSERT INTO maclawsrv_runtimes (runtime_id, base_url, admin_secret, created_at, updated_at) VALUES (?, ?, ?, ?, ?) "+
			"ON CONFLICT(runtime_id) DO UPDATE SET base_url = excluded.base_url, admin_secret = excluded.admin_secret, created_at = excluded.created_at, updated_at = excluded.updated_at",
		runtimeID,
		runtime.BaseURL,
		runtime.AdminSecret,
		runtime.CreatedAt,
		runtime.UpdatedAt,
	); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM maclawsrv_runtime_tenants WHERE runtime_id = ?", runtimeID); err != nil {
		return err
	}
	for position, tenantID := range runtime.TenantIDs {
		if _, err := conn.ExecContext(ctx,
			"INSERT INTO maclawsrv_runtime_tenants (runtime_id, position, tenant_id) VALUES (?, ?, ?)",
			runtimeID, position, tenantID,
		); err != nil {
			return err
		}
	}
	return nil
}

// lastPlatformNonceCleanupNS bounds how often expired nonce rows are swept.
var lastPlatformNonceCleanupNS atomic.Int64

const platformNonceCleanupIntervalNS = int64(5 * time.Minute)

// normalizePlatformNoncePlatformID folds the platform id to one spelling for
// replay tracking. Provider lookups are case-insensitive and the signed
// payload does not cover the X-VE-Platform-ID header, so keying nonces by the
// raw header spelling would let a replay pass with only the id case changed.
func normalizePlatformNoncePlatformID(platformID string) string {
	return strings.ToLower(strings.TrimSpace(platformID))
}

func (r *platformRegistryRepo) RecordPlatformRequestNonce(ctx context.Context, platformID, nonce string, now time.Time, replayWindow time.Duration) (bool, error) {
	if r == nil || r.db == nil {
		return false, errors.New("platform registry repository is not available")
	}
	platformID = normalizePlatformNoncePlatformID(platformID)
	nonce = strings.TrimSpace(nonce)
	if platformID == "" || nonce == "" {
		return false, errors.New("platform_id and nonce are required")
	}
	nowNS := now.UnixNano()
	cutoff := now.Add(-replayWindow).UnixNano()
	// One atomic statement both inserts a new nonce and refreshes a row whose
	// nonce has already expired; a live duplicate matches the conflict target
	// but fails the WHERE clause, so RowsAffected is zero and it is rejected.
	// This replaces a delete-then-insert transaction (and its write lock) on
	// every signed request.
	result, err := execSQLiteWithBusyRetry(ctx, r.db,
		"INSERT INTO platform_request_nonces (platform_id, nonce, created_at_ns) VALUES (?, ?, ?) "+
			"ON CONFLICT(platform_id, nonce) DO UPDATE SET created_at_ns = excluded.created_at_ns "+
			"WHERE platform_request_nonces.created_at_ns < ?",
		platformID, nonce, nowNS, cutoff,
	)
	if err != nil {
		return false, err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	// Expired rows of other keys are swept periodically rather than on every
	// request; the conditional upsert above already handles same-key expiry.
	last := lastPlatformNonceCleanupNS.Load()
	if nowNS-last >= platformNonceCleanupIntervalNS && lastPlatformNonceCleanupNS.CompareAndSwap(last, nowNS) {
		if _, cleanupErr := execSQLiteWithBusyRetry(ctx, r.db, "DELETE FROM platform_request_nonces WHERE created_at_ns < ?", cutoff); cleanupErr != nil {
			log.Printf("[sqlite] platform nonce cleanup failed: %v", cleanupErr)
		}
	}
	return inserted > 0, nil
}

// execSQLiteWithBusyRetry runs one standalone statement with the same
// short busy retry beginImmediate applies to explicit transactions.
func execSQLiteWithBusyRetry(ctx context.Context, db *sql.DB, query string, args ...any) (sql.Result, error) {
	const attempts = 6
	var (
		result sql.Result
		err    error
	)
	for attempt := 0; attempt < attempts; attempt++ {
		result, err = db.ExecContext(ctx, query, args...)
		if err == nil {
			return result, nil
		}
		if !isSQLiteBusyError(err) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	return nil, err
}

func (r *platformRegistryRepo) ImportPlatformRequestNonces(ctx context.Context, sourceKey string, nonces []store.PlatformRequestNonce, cutoff time.Time) error {
	if r == nil || r.db == nil {
		return errors.New("platform registry repository is not available")
	}
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	for _, entry := range nonces {
		platformID := normalizePlatformNoncePlatformID(entry.PlatformID)
		nonce := strings.TrimSpace(entry.Nonce)
		if platformID == "" || nonce == "" || entry.RecordedAt.Before(cutoff) {
			continue
		}
		if _, err := conn.ExecContext(ctx,
			"INSERT OR IGNORE INTO platform_request_nonces (platform_id, nonce, created_at_ns) VALUES (?, ?, ?)",
			platformID, nonce, entry.RecordedAt.UnixNano(),
		); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "DELETE FROM platform_request_nonces WHERE created_at_ns < ?", cutoff.UnixNano()); err != nil {
		return err
	}
	if strings.TrimSpace(sourceKey) != "" {
		if _, err := conn.ExecContext(ctx, "DELETE FROM system_settings WHERE key = ?", sourceKey); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}
