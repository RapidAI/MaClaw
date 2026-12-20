package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/llmservice"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// The admin user list resolves the service status of every bound user. The
// service registry is one multi-MB JSON row, so loading it once per user
// turned a single page load into hundreds of megabytes of reads and parsing.
// The registry must be loaded once per tenant and shared by that tenant's
// users.
func TestListUsersHandlerLoadsServiceRegistryOncePerTenant(t *testing.T) {
	identity, _, _ := newHTTPAPITestServices(t)
	ctx := context.Background()
	now := time.Now().UTC()

	const userCount = 5
	for i := 0; i < userCount; i++ {
		user := &store.User{
			ID:               fmt.Sprintf("registry-load-user-%d", i),
			TenantID:         store.DefaultTenantID,
			Email:            fmt.Sprintf("registry-load-%d@example.com", i),
			SN:               fmt.Sprintf("SN-registry-load-%d", i),
			Status:           "active",
			EnrollmentStatus: "approved",
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if err := identity.UsersRepo().Create(ctx, user); err != nil {
			t.Fatalf("create user %d: %v", i, err)
		}
	}

	system := newTestLLMServiceSystemSettings()
	if err := llmservice.SaveRegistry(ctx, system, &llmservice.Registry{
		ModelServiceGroups: []llmservice.ModelServiceGroup{{ID: "coding-basic", Name: "Coding Basic"}},
	}); err != nil {
		t.Fatalf("save registry: %v", err)
	}
	// The runtime cache is process-global and keyed by repository identity,
	// so an earlier test may have left an entry for this repository.
	invalidateLLMRuntimeCaches(ScopedSystemSettingsForTenant(store.DefaultTenantID, system))
	system.ResetGetCounts()

	req := httptest.NewRequest(http.MethodGet, "/api/admin/users", nil)
	rec := httptest.NewRecorder()
	ListUsersHandler(identity, system, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !containsAll(body, "registry-load-0@example.com", "registry-load-4@example.com") {
		t.Fatalf("expected every seeded user in the list, body=%s", body)
	}
	if got := system.GetCount(llmservice.RegistryKey); got != 1 {
		t.Fatalf("service registry loaded %d times for %d users, want 1", got, userCount)
	}
}

// unparsableRegistrySettings serves a registry document that cannot be
// parsed, and counts how often the row is read.
type unparsableRegistrySettings struct {
	store.SystemSettingsRepository
	reads atomic.Int32
}

func (s *unparsableRegistrySettings) Get(ctx context.Context, key string) (string, error) {
	if key != llmservice.RegistryKey {
		return s.SystemSettingsRepository.Get(ctx, key)
	}
	s.reads.Add(1)
	return "{", nil
}

// A registry that cannot be parsed must not break the user list. A failed
// load is not cached anywhere: the runtime cache only pins successful loads
// (a storage recovery takes effect immediately), and ListUsersHandler does
// not memoize the failure for the tenant either, so the next user retries
// instead of losing service status for the rest of the page.
func TestListUsersHandlerRetriesFailedRegistryLoadPerUser(t *testing.T) {
	identity, _, _ := newHTTPAPITestServices(t)
	ctx := context.Background()
	now := time.Now().UTC()

	const userCount = 3
	for i := 0; i < userCount; i++ {
		user := &store.User{
			ID:               fmt.Sprintf("registry-retry-user-%d", i),
			TenantID:         store.DefaultTenantID,
			Email:            fmt.Sprintf("registry-retry-%d@example.com", i),
			SN:               fmt.Sprintf("SN-registry-retry-%d", i),
			Status:           "active",
			EnrollmentStatus: "approved",
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if err := identity.UsersRepo().Create(ctx, user); err != nil {
			t.Fatalf("create user %d: %v", i, err)
		}
	}

	base := newTestLLMServiceSystemSettings()
	system := &unparsableRegistrySettings{SystemSettingsRepository: base}
	invalidateLLMRuntimeCaches(ScopedSystemSettingsForTenant(store.DefaultTenantID, system))

	req := httptest.NewRequest(http.MethodGet, "/api/admin/users", nil)
	rec := httptest.NewRecorder()
	ListUsersHandler(identity, system, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !containsAll(body, "registry-retry-0@example.com", "registry-retry-2@example.com") {
		t.Fatalf("expected every seeded user in the list, body=%s", body)
	}
	if got := system.reads.Load(); got != userCount {
		t.Fatalf("service registry read %d times for %d users, want %d (a failed load is not cached, every user retries)", got, userCount, userCount)
	}
}
