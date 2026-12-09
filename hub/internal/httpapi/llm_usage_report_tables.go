package httpapi

import (
	"context"
	"log"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// The usage-report counters live in the store package so the SQLite
// repository can persist them without importing this package. The aliases
// keep every existing call site unchanged.
type (
	llmUsageCounters           = store.LLMUsageCounters
	llmUsageProviderMultiplier = store.LLMUsageProviderMultiplier
	llmUsageProviderPricing    = store.LLMUsageProviderPricing
)

// llmUsageReportRepositoryProvider hands out the usage-report repository.
//
// The settings repository is the only dependency the usage-report handlers
// receive, so the repository travels with it: the application wraps the root
// settings repository once and every tenant scope inherits the accessor.
type llmUsageReportRepositoryProvider interface {
	LLMUsageReportRepository() store.LLMUsageReportRepository
}

// llmUsageReportRepository returns the usage-report repository of a settings
// scope, or nil when the scope still stores the reports as a JSON document.
// llmServiceRegistryRepositoryProvider hands out the service-registry
// repository.
//
// The settings repository is the only dependency the registry code receives,
// so the repository travels with it.
type llmServiceRegistryRepositoryProvider interface {
	LLMServiceRegistryRepository() store.LLMServiceRegistryRepository
}

func llmUsageReportRepository(system store.SystemSettingsRepository) store.LLMUsageReportRepository {
	if system == nil {
		return nil
	}
	provider, ok := system.(llmUsageReportRepositoryProvider)
	if !ok {
		return nil
	}
	return provider.LLMUsageReportRepository()
}

// llmUsageReportScope resolves the tenant scope of a settings repository and
// the legacy settings key the reports used to live under.
//
// The tenant id matches the one the billing ledger uses, so both tables
// describe the same tenants. The default tenant keeps the unscoped settings
// key, exactly like the tenant wrapper does.
func llmUsageReportScope(system store.SystemSettingsRepository) (string, string) {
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
		return store.DefaultTenantID, llmUsageReportsKey
	}
	return tenantID, "tenant:" + tenantID + ":" + llmUsageReportsKey
}

// llmUsageCountersIsZero reports whether one aggregate carries no fact at
// all. The comparison goes through the zero value of the whole struct, so a
// counter field that is added later is never mistaken for an empty bucket.
func llmUsageCountersIsZero(counters llmUsageCounters) bool {
	return reflect.DeepEqual(counters, llmUsageCounters{})
}

// llmUsageReportEntryFor returns the entry of one scope inside a day,
// creating it when it does not exist yet.
func llmUsageReportEntryFor(day *llmUsageReportDay, scope, entityKey string) *llmUsageReportEntry {
	if day == nil {
		return nil
	}
	var entries map[string]*llmUsageReportEntry
	switch scope {
	case store.LLMUsageReportScopeUser:
		entries = day.Users
	case store.LLMUsageReportScopeGroup:
		entries = day.Groups
	case store.LLMUsageReportScopeProvider:
		entries = day.Providers
	case store.LLMUsageReportScopeServiceGroup:
		entries = day.ServiceGroups
	default:
		return nil
	}
	if entries == nil {
		switch scope {
		case store.LLMUsageReportScopeUser:
			day.Users = map[string]*llmUsageReportEntry{}
		case store.LLMUsageReportScopeGroup:
			day.Groups = map[string]*llmUsageReportEntry{}
		case store.LLMUsageReportScopeProvider:
			day.Providers = map[string]*llmUsageReportEntry{}
		case store.LLMUsageReportScopeServiceGroup:
			day.ServiceGroups = map[string]*llmUsageReportEntry{}
		}
		switch scope {
		case store.LLMUsageReportScopeUser:
			entries = day.Users
		case store.LLMUsageReportScopeGroup:
			entries = day.Groups
		case store.LLMUsageReportScopeProvider:
			entries = day.Providers
		case store.LLMUsageReportScopeServiceGroup:
			entries = day.ServiceGroups
		}
	}
	entry := entries[entityKey]
	if entry == nil {
		entry = &llmUsageReportEntry{}
		entries[entityKey] = entry
	}
	ensureHourlyCounters(entry)
	return entry
}

// llmUsageReportDocumentToRows flattens a usage-reports document into the
// rows the repository stores.
func llmUsageReportDocumentToRows(doc *llmUsageReportsStore) []store.LLMUsageReportRow {
	if doc == nil {
		return nil
	}
	rows := make([]store.LLMUsageReportRow, 0, 256)
	for dayKey, day := range doc.Days {
		if day == nil {
			continue
		}
		rows = append(rows, store.LLMUsageReportRow{
			Day:      dayKey,
			Scope:    store.LLMUsageReportScopeTotal,
			EntityKey: "",
			Hour:     store.LLMUsageReportHourTotal,
			Counters: day.Totals,
		})
		for _, scope := range []string{
			store.LLMUsageReportScopeUser,
			store.LLMUsageReportScopeGroup,
			store.LLMUsageReportScopeProvider,
			store.LLMUsageReportScopeServiceGroup,
		} {
			for entityKey, entry := range llmUsageReportDayEntries(day, scope) {
				if entry == nil {
					continue
				}
				rows = append(rows, store.LLMUsageReportRow{
					Day:      dayKey,
					Scope:    scope,
					EntityKey: entityKey,
					Hour:     store.LLMUsageReportHourTotal,
					Counters: entry.Totals,
				})
				for hour := range entry.Hours {
					if hour < 0 || hour > 23 {
						continue
					}
					// The hourly counters are padded to a full day, so most
					// of them are zero. Storing them would multiply the
					// rows of every entity by the number of hours, and the
					// flush rewrites every row of a touched day. A missing
					// hour reads back as zero.
					if llmUsageCountersIsZero(entry.Hours[hour]) {
						continue
					}
					rows = append(rows, store.LLMUsageReportRow{
						Day:      dayKey,
						Scope:    scope,
						EntityKey: entityKey,
						Hour:     hour,
						Counters: entry.Hours[hour],
					})
				}
			}
		}
	}
	return rows
}

// llmUsageReportDayEntries returns the entries of one scope of a day.
func llmUsageReportDayEntries(day *llmUsageReportDay, scope string) map[string]*llmUsageReportEntry {
	if day == nil {
		return nil
	}
	switch scope {
	case store.LLMUsageReportScopeUser:
		return day.Users
	case store.LLMUsageReportScopeGroup:
		return day.Groups
	case store.LLMUsageReportScopeProvider:
		return day.Providers
	case store.LLMUsageReportScopeServiceGroup:
		return day.ServiceGroups
	default:
		return nil
	}
}

// llmUsageReportRowsToDocument rebuilds a usage-reports document from the
// stored rows.
func llmUsageReportRowsToDocument(rows []store.LLMUsageReportRow) *llmUsageReportsStore {
	doc := &llmUsageReportsStore{Version: llmUsageReportsVersion, Days: map[string]*llmUsageReportDay{}}
	for _, row := range rows {
		day, ok := doc.Days[row.Day]
		if !ok {
			day = &llmUsageReportDay{}
			doc.Days[row.Day] = day
		}
		if row.Scope == store.LLMUsageReportScopeTotal {
			day.Totals = row.Counters
			continue
		}
		entry := llmUsageReportEntryFor(day, row.Scope, row.EntityKey)
		if entry == nil {
			continue
		}
		if row.Hour == store.LLMUsageReportHourTotal {
			entry.Totals = row.Counters
			continue
		}
		if row.Hour < 0 || row.Hour >= len(entry.Hours) {
			continue
		}
		entry.Hours[row.Hour] = row.Counters
	}
	return doc
}

// mergeLLMUsageReportDays merges the source document into the destination
// document without pruning: the table path drops expired days with a
// dedicated delete instead of rewriting the whole document.
func mergeLLMUsageReportDays(dst *llmUsageReportsStore, src *llmUsageReportsStore) {
	if dst == nil || src == nil {
		return
	}
	for dayKey, srcDay := range src.Days {
		if srcDay == nil {
			continue
		}
		dstDay := dst.ensureDay(dayKey)
		addUsageCountersFromTotals(&dstDay.Totals, srcDay.Totals)
		for scope, srcEntries := range map[string]map[string]*llmUsageReportEntry{
			store.LLMUsageReportScopeUser:         srcDay.Users,
			store.LLMUsageReportScopeGroup:        srcDay.Groups,
			store.LLMUsageReportScopeProvider:     srcDay.Providers,
			store.LLMUsageReportScopeServiceGroup: srcDay.ServiceGroups,
		} {
			for entityKey, srcEntry := range srcEntries {
				if srcEntry == nil {
					continue
				}
				dstEntry := llmUsageReportEntryFor(dstDay, scope, entityKey)
				if dstEntry == nil {
					continue
				}
				addUsageCountersFromTotals(&dstEntry.Totals, srcEntry.Totals)
				for i := 0; i < len(srcEntry.Hours) && i < 24; i++ {
					addUsageCountersFromTotals(&dstEntry.Hours[i], srcEntry.Hours[i])
				}
			}
		}
	}
}

// globalLLMUsageReportImportMu serializes the import of the legacy
// documents. One import writes the rows of a tenant, so it must not
// overlap with another import or with a flush of the same tenant.
var globalLLMUsageReportImportMu sync.Mutex

// MigrateLLMUsageReportsToTables imports the legacy usage-reports documents
// of every tenant into the usage-report tables.
//
// The import must happen before the first flush, so the legacy history and
// the flushed rows land in the same tables.
func MigrateLLMUsageReportsToTables(ctx context.Context, system store.SystemSettingsRepository, tenants store.TenantRepository, reports store.LLMUsageReportRepository) {
	if system == nil || reports == nil {
		return
	}
	scopes := []store.SystemSettingsRepository{system}
	if tenants != nil {
		items, err := tenants.List(ctx)
		if err != nil {
			log.Printf("[llm-usage] list tenants for the usage report migration failed: %v", err)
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
		tenantID, _ := llmUsageReportScope(scope)
		if err := ensureLLMUsageReportsImported(ctx, scope, reports, tenantID); err != nil {
			log.Printf("[llm-usage] usage report migration failed for tenant %s: %v", tenantID, err)
		}
	}
}

// MigrateLLMServiceRegistriesToTables imports the legacy service-registry
// documents of every tenant into the registry tables.
//
// The import must happen before the first request: it rewrites the document
// without the rows it moved into the tables.
func MigrateLLMServiceRegistriesToTables(ctx context.Context, system store.SystemSettingsRepository, tenants store.TenantRepository) {
	if system == nil {
		return
	}
	scopes := []store.SystemSettingsRepository{system}
	if tenants != nil {
		items, err := tenants.List(ctx)
		if err != nil {
			log.Printf("[llm-registry] list tenants for the registry migration failed: %v", err)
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
		if err := llmservice.EnsureServiceRegistryImported(ctx, scope); err != nil {
			log.Printf("[llm-registry] registry migration failed: %v", err)
		}
	}
}

// llmUsageReportPeriodFilter narrows a report load to the requested
// period: one day or one month.
func llmUsageReportPeriodFilter(period, dayKey, monthKey string) store.LLMUsageReportRowFilter {
	if period == "monthly" {
		return store.LLMUsageReportRowFilter{DayPrefix: monthKey + "-"}
	}
	return store.LLMUsageReportRowFilter{Days: []string{dayKey}}
}

// llmUsageCanonicalUserTotals drops the addresses the document walk could
// never match: a stored key that is not already trimmed and lower-cased was
// never reachable by the lookup.
func llmUsageCanonicalUserTotals(totals map[string]llmUsageCounters) map[string]llmUsageCounters {
	out := make(map[string]llmUsageCounters, len(totals))
	for email, counters := range totals {
		if email == "" || email != strings.ToLower(strings.TrimSpace(email)) {
			continue
		}
		out[email] = counters
	}
	return out
}

// ensureLLMUsageReportsImported imports the legacy JSON document of one
// tenant into the usage-report tables.
//
// The legacy document decides whether an import is needed, not the import
// marker. A tenant without a legacy document has nothing to import: its rows
// must stay untouched and no marker may be written, because a marker would
// make a legacy document that lands later (an older process writing the
// document again, a restore from backup) look like it was already imported.
//
// The import fills the gaps of the stored rows and never clears them, so it
// can neither double count nor destroy. The legacy settings row is removed
// in the same transaction as the import, so a failed import leaves the
// document untouched.
func ensureLLMUsageReportsImported(ctx context.Context, system store.SystemSettingsRepository, repo store.LLMUsageReportRepository, tenantID string) error {
	// The import writes the rows of a tenant, so it must never run while a
	// flush merges new usage into the same tenant.
	globalLLMUsageReportImportMu.Lock()
	defer globalLLMUsageReportImportMu.Unlock()
	raw, err := system.Get(ctx, llmUsageReportsKey)
	if err != nil {
		return err
	}
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	doc, err := parseLLMUsageReportsRaw(raw)
	if err != nil {
		return err
	}
	rows := llmUsageReportDocumentToRows(doc)
	// The legacy document and the stored rows describe the same usage
	// stream, and neither is a superset of the other: the document can carry
	// the usage that was flushed after the rows were written (the flush
	// kept writing the document while the table path was unreachable). The
	// counters add up, so the import merges them instead of picking one.
	days := make([]string, 0, len(doc.Days))
	for dayKey := range doc.Days {
		days = append(days, dayKey)
	}
	sort.Strings(days)
	if len(days) > 0 {
		current, err := repo.LoadLLMUsageReportRows(ctx, tenantID, store.LLMUsageReportRowFilter{Days: days})
		if err != nil {
			return err
		}
		merged := llmUsageReportRowsToDocument(current)
		mergeLLMUsageReportDays(merged, doc)
		rows = llmUsageReportDocumentToRows(merged)
	}
	_, settingsKey := llmUsageReportScope(system)
	log.Printf("[llm-usage] importing %d usage report rows for tenant %s from %s", len(rows), tenantID, settingsKey)
	return repo.ImportLLMUsageReport(ctx, tenantID, settingsKey, len(raw), rows)
}

// loadLLMUsageReportsFromTables loads the usage reports of one tenant from
// the usage-report tables.
func loadLLMUsageReportsFromTables(ctx context.Context, system store.SystemSettingsRepository, repo store.LLMUsageReportRepository, tenantID string, filter store.LLMUsageReportRowFilter) (*llmUsageReportsStore, error) {
	if err := ensureLLMUsageReportsImported(ctx, system, repo, tenantID); err != nil {
		return nil, err
	}
	rows, err := repo.LoadLLMUsageReportRows(ctx, tenantID, filter)
	if err != nil {
		return nil, err
	}
	doc := llmUsageReportRowsToDocument(rows)
	normalizeLLMUsageReportRMCostTotals(doc)
	return doc, nil
}

// flushLLMUsageReportsToTables merges the pending batch into the stored rows.
//
// Only the days the batch carries are read and rewritten, so a flush no
// longer touches the whole retained history.
func flushLLMUsageReportsToTables(ctx context.Context, system store.SystemSettingsRepository, repo store.LLMUsageReportRepository, tenantID string, pending *llmUsageReportsStore) error {
	if err := ensureLLMUsageReportsImported(ctx, system, repo, tenantID); err != nil {
		return err
	}
	days := make([]string, 0, len(pending.Days))
	for dayKey := range pending.Days {
		days = append(days, dayKey)
	}
	sort.Strings(days)
	if len(days) == 0 {
		return nil
	}
	err := repo.MergeLLMUsageReportDays(ctx, tenantID, days, func(current []store.LLMUsageReportRow) ([]store.LLMUsageReportRow, error) {
		doc := llmUsageReportRowsToDocument(current)
		mergeLLMUsageReportDays(doc, pending)
		return llmUsageReportDocumentToRows(doc), nil
	})
	if err != nil {
		return err
	}
	// Drop the days that fell out of the retention window.
	cutoff := time.Now().AddDate(0, 0, -llmUsageReportsKeepDays).Format("2006-01-02")
	if _, pruneErr := repo.DeleteLLMUsageReportDaysBefore(ctx, tenantID, cutoff); pruneErr != nil {
		log.Printf("[llm-usage] prune usage report days failed: %v", pruneErr)
	}
	return nil
}

// llmUsageUserTotalsFromTables reduces the stored rows to the per-user view
// the service-account endpoint serves.
func llmUsageUserTotalsFromTables(ctx context.Context, system store.SystemSettingsRepository, repo store.LLMUsageReportRepository, tenantID string) (map[string]llmUsageCounters, error) {
	if err := ensureLLMUsageReportsImported(ctx, system, repo, tenantID); err != nil {
		return nil, err
	}
	totals, err := repo.AggregateLLMUsageUserTotals(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return llmUsageCanonicalUserTotals(totals), nil
}
