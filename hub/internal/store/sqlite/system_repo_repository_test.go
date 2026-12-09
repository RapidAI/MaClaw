package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// The settings repository is the only dependency the usage-report code
// receives, so it must hand out the repository. Without it every scope that
// wraps it forwards a nil repository, the table path is dead, and the flush
// keeps writing the legacy JSON document.
func TestSystemRepoExposesTheUsageReportRepository(t *testing.T) {
	provider, err := NewProvider(Config{
		DSN:               filepath.Join(t.TempDir(), "hub-system-repo.db"),
		WAL:               true,
		BusyTimeoutMS:     5000,
		MaxReadOpenConns:  2,
		MaxReadIdleConns:  1,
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
	st := NewStore(provider)
	provider2, ok := st.System.(interface {
		LLMUsageReportRepository() store.LLMUsageReportRepository
	})
	if !ok {
		t.Fatal("the settings repository must expose the usage-report repository")
	}
	if provider2.LLMUsageReportRepository() == nil {
		t.Fatal("the usage-report repository must not be nil")
	}
	// The registry repository travels the same way.
	registry, ok := st.System.(interface {
		LLMServiceRegistryRepository() store.LLMServiceRegistryRepository
	})
	if !ok {
		t.Fatal("the settings repository must expose the service-registry repository")
	}
	if registry.LLMServiceRegistryRepository() == nil {
		t.Fatal("the service-registry repository must not be nil")
	}
	// The repository must be usable right away: the import runs on it.
	if err := provider2.LLMUsageReportRepository().ImportLLMUsageReport(context.Background(), store.DefaultTenantID, "", 0, nil); err != nil {
		t.Fatalf("import through the exposed repository: %v", err)
	}
}
