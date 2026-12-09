package httpapi

import (
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// The scope the application hands to the usage-report code must reach the
// usage-report tables. The wrapper forwards the accessor to the scope it
// wraps, so a wrapped scope that does not expose it silently turns the whole
// table path off: the flush keeps writing the legacy JSON document and the
// report handlers keep reading it.
func TestUsageReportScopeReachesTheRepositoryThroughTheWrapper(t *testing.T) {
	_, st := newUsageReportTestSystem(t)
	wrapper := userReferralMetricSystemSettings{
		SystemSettingsRepository: st.System,
		reports:                  st.LLMUsageReports,
	}
	if llmUsageReportRepository(wrapper) == nil {
		t.Fatal("the wrapped scope must reach the usage-report repository")
	}
	scoped := scopedSystemSettingsForTenant("bfs", wrapper)
	if llmUsageReportRepository(scoped) == nil {
		t.Fatal("the tenant scope must reach the usage-report repository")
	}
	tenantID, _ := llmUsageReportScope(scoped)
	if tenantID != "bfs" {
		t.Fatalf("tenant scope = %q, want bfs", tenantID)
	}
	if _, ok := interface{}(scoped).(interface {
		LLMUsageReportRepository() store.LLMUsageReportRepository
	}); !ok {
		t.Fatal("the tenant scope must expose the usage-report repository")
	}
}
