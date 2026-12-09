package httpapi

import (
	"context"
	"encoding/json"
	"log"
	"sort"
	"strings"
	"sync"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// llmEndpointAccessLogRepositoryProvider hands out the access-log repository.
//
// The settings repository is the only dependency the access-log handlers
// receive, so the repository travels with it: the application registers the
// repository once and every tenant scope inherits the accessor.
type llmEndpointAccessLogRepositoryProvider interface {
	LLMEndpointAccessLogRepository() store.LLMEndpointAccessLogRepository
}

// globalLLMEndpointAccessLogRepository holds the process-wide repository.
//
// The settings repository of the application carries no database handle, so
// the repository is registered once at startup. A scope that brings its own
// repository (a test double) wins over it.
var (
	globalLLMEndpointAccessLogRepositoryMu sync.RWMutex
	globalLLMEndpointAccessLogRepository   store.LLMEndpointAccessLogRepository
)

// RegisterLLMEndpointAccessLogRepository registers the process-wide access-log
// repository.
func RegisterLLMEndpointAccessLogRepository(repo store.LLMEndpointAccessLogRepository) {
	globalLLMEndpointAccessLogRepositoryMu.Lock()
	defer globalLLMEndpointAccessLogRepositoryMu.Unlock()
	globalLLMEndpointAccessLogRepository = repo
}

// llmEndpointAccessLogRepository returns the repository of a settings scope.
//
// A scope that brings its own repository wins over the registered one. A
// scope without any repository still stores the log as a JSON document, and
// the caller falls back to that document.
func llmEndpointAccessLogRepository(system store.SystemSettingsRepository) store.LLMEndpointAccessLogRepository {
	if system == nil {
		return nil
	}
	if provider, ok := system.(llmEndpointAccessLogRepositoryProvider); ok {
		if repo := provider.LLMEndpointAccessLogRepository(); repo != nil {
			return repo
		}
	}
	globalLLMEndpointAccessLogRepositoryMu.RLock()
	defer globalLLMEndpointAccessLogRepositoryMu.RUnlock()
	return globalLLMEndpointAccessLogRepository
}

// llmEndpointAccessLogScope resolves the tenant scope of a settings
// repository and the legacy settings key the access log used to live under.
//
// The default tenant keeps the unscoped settings key, exactly like the tenant
// wrapper does; every other tenant uses its own prefix.
func llmEndpointAccessLogScope(system store.SystemSettingsRepository) (string, string) {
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
		default:
			root = nil
		}
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" || tenantID == store.DefaultTenantID {
		return store.DefaultTenantID, llmEndpointAccessLogsKey
	}
	return tenantID, "tenant:" + tenantID + ":" + llmEndpointAccessLogsKey
}

// llmEndpointAccessLogSnapshot is the access log of one tenant as the admin
// view needs it.
//
// The table path reads every column except the request body: a body is tens
// of kilobytes, and the view shows one page of the log.
type llmEndpointAccessLogSnapshot struct {
	// TotalRequests is the lifetime request counter of the log.
	TotalRequests int64
	// IPCounts counts the requests per client address.
	IPCounts map[string]int64
	// Entries are the entries of the keep window, oldest first.
	Entries []llmEndpointAccessLogEntry
	// inlineBodies holds the ids of the entries whose body is already in
	// memory: the entries that are not written yet.
	inlineBodies map[string]struct{}
	// repo and tenantID read the bodies of the displayed rows.
	repo     store.LLMEndpointAccessLogRepository
	tenantID string
}

// currentLLMEndpointAccessLogSnapshot reads the access log of one tenant.
//
// The entries that are not written yet are merged in, so the admin view shows
// the requests of the last seconds as well.
func currentLLMEndpointAccessLogSnapshot(ctx context.Context, system store.SystemSettingsRepository) (*llmEndpointAccessLogSnapshot, error) {
	repo := llmEndpointAccessLogRepository(system)
	pending := globalLLMEndpointAccessLogAccumulator.snapshot(system)
	if repo == nil {
		logs, err := loadLLMEndpointAccessLogDocument(ctx, system)
		if err != nil {
			return nil, err
		}
		if pending != nil {
			mergeLLMEndpointAccessLogs(logs, pending)
		}
		return &llmEndpointAccessLogSnapshot{
			TotalRequests: logs.TotalRequests,
			IPCounts:      logs.IPCounts,
			Entries:       logs.Entries,
		}, nil
	}
	tenantID, _ := llmEndpointAccessLogScope(system)
	if err := ensureLLMEndpointAccessLogsImported(ctx, system, repo, tenantID); err != nil {
		return nil, err
	}
	state, err := repo.LoadLLMEndpointAccessLogState(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	snapshot := &llmEndpointAccessLogSnapshot{
		TotalRequests: state.TotalRequests,
		IPCounts:      state.IPCounts,
		Entries:       state.Entries,
		inlineBodies:  map[string]struct{}{},
		repo:          repo,
		tenantID:      tenantID,
	}
	if pending == nil {
		return snapshot, nil
	}
	for _, entry := range pending.Entries {
		snapshot.Entries = append(snapshot.Entries, entry)
		snapshot.inlineBodies[entry.ID] = struct{}{}
	}
	snapshot.TotalRequests += pending.TotalRequests
	if snapshot.IPCounts == nil {
		snapshot.IPCounts = map[string]int64{}
	}
	for ip, count := range pending.IPCounts {
		snapshot.IPCounts[ip] += count
	}
	// The window keeps the newest entries, exactly like the merged document
	// did.
	sort.SliceStable(snapshot.Entries, func(i, j int) bool {
		return snapshot.Entries[i].CreatedAt.Before(snapshot.Entries[j].CreatedAt)
	})
	if len(snapshot.Entries) > llmEndpointAccessLogsKeepEntries {
		snapshot.Entries = snapshot.Entries[len(snapshot.Entries)-llmEndpointAccessLogsKeepEntries:]
	}
	store.FoldLLMEndpointAccessLogIPCounts(snapshot.IPCounts)
	return snapshot, nil
}

// fillBodies reads the request bodies of the displayed rows.
//
// Only the rows of the page are read: a body is tens of kilobytes, and the
// whole window holds hundreds of them.
func (s *llmEndpointAccessLogSnapshot) fillBodies(ctx context.Context, entries []llmEndpointAccessLogEntry) error {
	if s == nil || s.repo == nil || len(entries) == 0 {
		return nil
	}
	missing := make([]string, 0, len(entries))
	for _, entry := range entries {
		if _, ok := s.inlineBodies[entry.ID]; ok {
			continue
		}
		missing = append(missing, entry.ID)
	}
	if len(missing) == 0 {
		return nil
	}
	bodies, err := s.repo.LoadLLMEndpointAccessLogBodies(ctx, s.tenantID, missing)
	if err != nil {
		return err
	}
	for i := range entries {
		if body, ok := bodies[entries[i].ID]; ok {
			entries[i].RequestBody = body
		}
	}
	return nil
}

// llmEndpointAccessLogBatch converts a pending log into a repository batch.
func llmEndpointAccessLogBatch(logs *llmEndpointAccessLogStore) store.LLMEndpointAccessLogBatch {
	batch := store.LLMEndpointAccessLogBatch{
		TotalRequests: logs.TotalRequests,
		IPCounts:      map[string]int64{},
	}
	if logs == nil {
		return batch
	}
	for ip, count := range logs.IPCounts {
		batch.IPCounts[ip] = count
	}
	for _, entry := range logs.Entries {
		batch.Entries = append(batch.Entries, entry)
	}
	return batch
}

// parseLLMEndpointAccessLogDocument reads the legacy JSON document of an
// access log.
func parseLLMEndpointAccessLogDocument(raw string) (store.LLMEndpointAccessLogBatch, error) {
	var doc llmEndpointAccessLogStore
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return store.LLMEndpointAccessLogBatch{}, err
	}
	batch := store.LLMEndpointAccessLogBatch{
		TotalRequests: doc.TotalRequests,
		IPCounts:      map[string]int64{},
	}
	for ip, count := range doc.IPCounts {
		batch.IPCounts[ip] = count
	}
	for _, entry := range doc.Entries {
		batch.Entries = append(batch.Entries, entry)
	}
	return batch, nil
}

// ensureLLMEndpointAccessLogsImported imports the legacy JSON document of one
// tenant into the access-log tables.
//
// The legacy document decides whether an import is needed, not the import
// marker: a document that shows up after the first import (an older process
// that still writes it, a restore from backup) must not be dropped.
//
// The import fills the gaps of the stored rows and never clears them, so it
// can neither drop a request nor count one twice. The legacy settings row is
// removed in the same transaction as the import, so a failed import leaves the
// document untouched.
func ensureLLMEndpointAccessLogsImported(ctx context.Context, system store.SystemSettingsRepository, repo store.LLMEndpointAccessLogRepository, tenantID string) error {
	if repo == nil || system == nil {
		return nil
	}
	_, settingsKey := llmEndpointAccessLogScope(system)
	raw, err := system.Get(ctx, llmEndpointAccessLogsKey)
	if err != nil {
		return err
	}
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	batch, err := parseLLMEndpointAccessLogDocument(raw)
	if err != nil {
		return err
	}
	return repo.ImportLLMEndpointAccessLogs(ctx, tenantID, settingsKey, len(raw), batch)
}

// MigrateLLMEndpointAccessLogsToTables imports the legacy access-log
// documents of every tenant into the access-log tables.
//
// The import must happen before the first flush: it fills the gaps of the
// stored rows, but the legacy history must not stay in a multi-megabyte JSON
// document.
func MigrateLLMEndpointAccessLogsToTables(ctx context.Context, system store.SystemSettingsRepository, tenants store.TenantRepository, repo store.LLMEndpointAccessLogRepository) {
	if system == nil || repo == nil {
		return
	}
	scopes := []store.SystemSettingsRepository{system}
	if tenants != nil {
		items, err := tenants.List(ctx)
		if err != nil {
			log.Printf("[llm-access-log] list tenants for the access log migration failed: %v", err)
		} else {
			for _, tenant := range items {
				if tenant == nil {
					continue
				}
				scopes = append(scopes, scopedSystemSettingsForTenant(tenant.ID, system))
			}
		}
	}
	for _, scope := range scopes {
		tenantID, _ := llmEndpointAccessLogScope(scope)
		if err := ensureLLMEndpointAccessLogsImported(ctx, scope, repo, tenantID); err != nil {
			log.Printf("[llm-access-log] access log migration failed for tenant %s: %v", tenantID, err)
		}
	}
}
