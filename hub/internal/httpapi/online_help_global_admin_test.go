package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

func doGlobalAdminJSON(t *testing.T, handler http.Handler, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(context.WithValue(req.Context(), adminUserContextKey, &store.AdminUser{ID: "global-admin", Scope: "global"}))
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func TestOnlineHelpGlobalGetShowsDefaultsWithoutServerProbe(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	tenants := helpTenantList{items: []*store.Tenant{{ID: "tenant-a"}}}

	rr := doGlobalAdminJSON(t, GetOnlineHelpGlobalAdminHandler(settings, tenants), http.MethodGet, "/api/admin/online-help", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var view struct {
		Enabled        bool   `json:"enabled"`
		ServiceGroupID string `json:"service_group_id"`
		Description    string `json:"description"`
		AvatarDataURL  string `json:"avatar_data_url"`
		DisplayName    string `json:"display_name"`
		GitURL         string `json:"git_url"`
		GitBranch      string `json:"git_branch"`
		DocGitURL      string `json:"doc_git_url"`
		DocGitBranch   string `json:"doc_git_branch"`
		GitTokenSet    bool   `json:"git_token_set"`
		Servers        any    `json:"servers"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Enabled {
		t.Fatalf("defaults = %+v", view)
	}
	// Identity moved to the tenant page: the global view carries no employee
	// fields at all.
	if view.ServiceGroupID != "" || view.Description != "" || view.AvatarDataURL != "" || view.DisplayName != "" {
		t.Fatalf("global view still carries employee identity: %+v", view)
	}
	if view.GitURL != onlineHelpDefaultGitURL || view.GitBranch != onlineHelpDefaultGitBranch ||
		view.DocGitURL != onlineHelpDefaultDocGitURL || view.DocGitBranch != onlineHelpDefaultDocGitBranch {
		t.Fatalf("default repositories = %+v", view)
	}
	if view.GitTokenSet || view.Servers != nil {
		t.Fatalf("global get leaked token or server list: %s", rr.Body.String())
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.calls) != 0 {
		t.Fatalf("global get probed MaClawSrv: %+v", fake.calls)
	}
}

func TestOnlineHelpGlobalPutSavesSharedConfigAndPropagatesToTenants(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	tenants := helpTenantList{items: []*store.Tenant{{ID: "tenant-a"}}}
	// The tenant already owns its identity. A global save must leave it alone.
	seeded := loadHelpSettings(settings, "tenant-a")
	seeded.DisplayName = "定制助手"
	seeded.Description = "tenant owned"
	seeded.AvatarDataURL = "data:image/png;base64,AAA"
	seeded.ServiceGroupID = "tenant-group"
	seeded.touch(onlineHelpTouchDisplayName | onlineHelpTouchDescription | onlineHelpTouchAvatar | onlineHelpTouchServiceGroup)
	if err := saveOnlineHelpSettings(context.Background(), scopedSystemSettingsForTenant("tenant-a", settings), &seeded); err != nil {
		t.Fatal(err)
	}
	handler := PutOnlineHelpGlobalAdminHandler(settings, tenants)

	first := doGlobalAdminJSON(t, handler, http.MethodPut, "/api/admin/online-help", map[string]any{
		"description":      "shared helper",
		"avatar_data_url":  "",
		"service_group_id": "system-free",
	})
	if first.Code != http.StatusOK {
		t.Fatalf("first save: %d %s", first.Code, first.Body.String())
	}
	if !strings.Contains(first.Body.String(), onlineHelpDefaultGitURL) || !strings.Contains(first.Body.String(), onlineHelpDefaultDocGitURL) {
		t.Fatalf("first save did not expose defaults: %s", first.Body.String())
	}
	storedShared := loadHelpSharedSource(context.Background(), settings)
	if storedShared.GitURL != onlineHelpDefaultGitURL || storedShared.DocGitURL != onlineHelpDefaultDocGitURL {
		t.Fatalf("stored shared defaults = %+v", storedShared)
	}

	const remote = "https://example.com/maclaw-help.git"
	const docsRemote = "https://example.com/maclaw-doc.git"
	const token = "shared-token-secret"
	second := doGlobalAdminJSON(t, handler, http.MethodPut, "/api/admin/online-help", map[string]any{
		"description":      "updated helper",
		"avatar_data_url":  "",
		"service_group_id": "system-free",
		"git_url":          remote,
		"git_branch":       "release",
		"git_token":        token,
		"doc_git_url":      docsRemote,
		"doc_git_branch":   "docs-main",
		"doc_git_token":    token,
	})
	if second.Code != http.StatusOK {
		t.Fatalf("second save: %d %s", second.Code, second.Body.String())
	}
	assertNoOnlineHelpSecrets(t, second.Body.String())
	if strings.Contains(second.Body.String(), token) {
		t.Fatalf("global save returned a token: %s", second.Body.String())
	}
	if _, scoped := settings.values["tenant:tenant-a:"+helpSharedGitTokenKey]; scoped {
		t.Fatal("shared token was stored under a tenant prefix")
	}
	if got := settings.values[helpSharedGitTokenKey]; got != token {
		t.Fatalf("global source token = %q", got)
	}
	// The shared remotes fan out; the identity stays the tenant's own.
	gotTenant := loadHelpSettings(settings, "tenant-a")
	if gotTenant.GitURL != remote || gotTenant.GitBranch != "release" ||
		gotTenant.DocGitURL != docsRemote || gotTenant.DocGitBranch != "docs-main" {
		t.Fatalf("tenant copy not updated: %+v", gotTenant)
	}
	if gotTenant.DisplayName != "定制助手" || gotTenant.Description != "tenant owned" ||
		gotTenant.AvatarDataURL != "data:image/png;base64,AAA" || gotTenant.ServiceGroupID != "tenant-group" {
		t.Fatalf("global save overwrote tenant identity: %+v", gotTenant)
	}
	puts := fake.schedulePutBodies()
	if len(puts) != 2 || !strings.Contains(puts[1], remote) || !strings.Contains(puts[1], docsRemote) || !strings.Contains(puts[1], `"sync":false`) {
		t.Fatalf("shared schedule put = %v", puts)
	}
	// A save that changes no shared value must not push the schedule again.
	quiet := doGlobalAdminJSON(t, handler, http.MethodPut, "/api/admin/online-help", map[string]any{
		"description":    "ignored by the global page",
		"git_url":        remote,
		"git_branch":     "release",
		"doc_git_url":    docsRemote,
		"doc_git_branch": "docs-main",
	})
	if quiet.Code != http.StatusOK {
		t.Fatalf("quiet save: %d %s", quiet.Code, quiet.Body.String())
	}
	if len(fake.schedulePutBodies()) != len(puts) {
		t.Fatalf("quiet save pushed the schedule: %v", fake.schedulePutBodies())
	}
	global, ok := loadOnlineHelpGlobalSettings(context.Background(), settings)
	if !ok || global.Enabled {
		t.Fatalf("global settings = %+v ok=%v", global, ok)
	}
}

func TestOnlineHelpGlobalEnableAndDisableApplyToTenants(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	tenants := helpTenantList{items: []*store.Tenant{{ID: "tenant-a"}}}

	enabled := doGlobalAdminJSON(t, PostOnlineHelpGlobalEnableHandler(settings, tenants, nil, nil), http.MethodPost, "/api/admin/online-help/enable", map[string]any{})
	if enabled.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", enabled.Code, enabled.Body.String())
	}
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	if !onlineHelpEnabled(context.Background(), scoped) || !loadHelpSettings(settings, "tenant-a").Enabled {
		t.Fatalf("enable did not turn on global and tenant: %+v", loadHelpSettings(settings, "tenant-a"))
	}
	if got := loadHelpSettings(settings, "tenant-a"); got.HelpUserID == "" || got.HelpInstanceID == "" {
		t.Fatalf("enable did not provision employee: %+v", got)
	}
	if _, ok := helpRegistryRow(settings, "tenant-a"); !ok {
		t.Fatal("enable did not create the tenant help employee row")
	}
	if fake.bodiesContaining("maclaw-help+tenant-a@help.invalid") == 0 {
		t.Fatal("enable did not create the tenant help user")
	}

	// A stale per-tenant switch must not override a stored global off.
	raw := loadHelpSettings(settings, "tenant-a")
	raw.Enabled = true
	raw.touch(onlineHelpTouchEnabled)
	disabled := doGlobalAdminJSON(t, PostOnlineHelpGlobalDisableHandler(settings, tenants), http.MethodPost, "/api/admin/online-help/disable", map[string]any{})
	if disabled.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", disabled.Code, disabled.Body.String())
	}
	if onlineHelpEnabled(context.Background(), scoped) {
		t.Fatal("global disable was overridden by a tenant switch")
	}
	if loadHelpSettings(settings, "tenant-a").Enabled {
		t.Fatal("global disable left tenant switch on")
	}
}

func TestOnlineHelpStartupSyncFetchesSharedMirror(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	tenants := helpTenantList{items: []*store.Tenant{{ID: "tenant-a"}}}
	if err := saveOnlineHelpGlobalSettings(context.Background(), settings, onlineHelpGlobalSettings{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	prevDelay := onlineHelpStartupSyncDelay
	onlineHelpStartupSyncDelay = time.Millisecond
	t.Cleanup(func() { onlineHelpStartupSyncDelay = prevDelay })

	StartOnlineHelpStartupSync(settings, tenants)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && helpFakeCount(fake, http.MethodPost, "/api/v1/admin/help-source/shared/sync") == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if helpFakeCount(fake, http.MethodPost, "/api/v1/admin/help-source/shared/sync") != 1 {
		t.Fatal("startup sync did not fetch the shared mirror")
	}
	puts := fake.schedulePutBodies()
	if len(puts) != 1 || !strings.Contains(puts[0], onlineHelpDefaultGitURL) || !strings.Contains(puts[0], `"sync":false`) {
		t.Fatalf("startup schedule put = %v", puts)
	}
	if state, _ := loadOnlineHelpGlobalSyncState(context.Background(), settings); !state.Initialized {
		t.Fatal("startup sync did not save the shared sync state")
	}
}

func TestOnlineHelpStartupSyncSkipsWhenDisabled(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	tenants := helpTenantList{items: []*store.Tenant{{ID: "tenant-a"}}}
	prevDelay := onlineHelpStartupSyncDelay
	onlineHelpStartupSyncDelay = time.Millisecond
	t.Cleanup(func() { onlineHelpStartupSyncDelay = prevDelay })

	// No global record and no enabled tenant: the switch is effectively off.
	// Wait a fixed settle window instead of a single sleep so a slow scheduler
	// cannot race the assertion.
	StartOnlineHelpStartupSync(settings, tenants)
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if helpFakeCount(fake, http.MethodPost, "/api/v1/admin/help-source/shared/sync") != 0 {
			t.Fatal("startup sync ran while the feature switch was off")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if helpFakeCount(fake, http.MethodPost, "/api/v1/admin/help-source/shared/sync") != 0 {
		t.Fatal("startup sync ran while the feature switch was off")
	}
}

func TestOnlineHelpGlobalSyncPersistsDefaultsAndFetchesSharedMirror(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	tenants := helpTenantList{items: []*store.Tenant{{ID: "tenant-a"}}}
	rr := doGlobalAdminJSON(t, PostOnlineHelpGlobalSyncHandler(settings, tenants), http.MethodPost, "/api/admin/online-help/sync", map[string]any{})
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"ok":true`) {
		t.Fatalf("sync: %d %s", rr.Code, rr.Body.String())
	}
	puts := fake.schedulePutBodies()
	if len(puts) != 1 || !strings.Contains(puts[0], onlineHelpDefaultGitURL) || !strings.Contains(puts[0], `"sync":false`) {
		t.Fatalf("default sync put = %v", puts)
	}
	if helpFakeCount(fake, http.MethodPost, "/api/v1/admin/help-source/shared/sync") != 1 {
		t.Fatal("global sync did not fetch the shared mirror")
	}
	stored := loadHelpSharedSource(context.Background(), settings)
	if stored.GitURL != onlineHelpDefaultGitURL || stored.DocGitURL != onlineHelpDefaultDocGitURL {
		t.Fatalf("default sync did not persist defaults: %+v", stored)
	}
}

func TestOnlineHelpGlobalSyncPendingSettlesAndNormalGetDoesNotProbe(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	tenants := helpTenantList{items: []*store.Tenant{{ID: "tenant-a"}}}
	fake.pendingSync = true

	synced := doGlobalAdminJSON(t, PostOnlineHelpGlobalSyncHandler(settings, tenants), http.MethodPost, "/api/admin/online-help/sync", map[string]any{})
	if synced.Code != http.StatusOK || !strings.Contains(synced.Body.String(), `"sync_pending":true`) {
		t.Fatalf("pending sync: %d %s", synced.Code, synced.Body.String())
	}
	pending := doGlobalAdminJSON(t, GetOnlineHelpGlobalAdminHandler(settings, tenants), http.MethodGet, "/api/admin/online-help", nil)
	if pending.Code != http.StatusOK || !strings.Contains(pending.Body.String(), `"sync_pending":true`) {
		t.Fatalf("pending view: %d %s", pending.Code, pending.Body.String())
	}

	fake.pendingSync = false
	fake.scheduleGETAnswer = `{"ok":true,"mirror_ready":true,"sync_pending":false,"last_success_revision":"rev-1234567890","doc_ok":true,"doc_mirror_ready":true,"doc_last_success_revision":"docs-1234567890"}`
	settled := doGlobalAdminJSON(t, GetOnlineHelpGlobalAdminHandler(settings, tenants), http.MethodGet, "/api/admin/online-help", nil)
	if settled.Code != http.StatusOK || !strings.Contains(settled.Body.String(), `"sync_pending":false`) ||
		!strings.Contains(settled.Body.String(), `"mirror_ready":true`) ||
		!strings.Contains(settled.Body.String(), `"doc_mirror_ready":true`) ||
		!strings.Contains(settled.Body.String(), `"rev-1234567890"`) {
		t.Fatalf("settled view: %d %s", settled.Code, settled.Body.String())
	}

	fake.mu.Lock()
	fake.calls = nil
	fake.mu.Unlock()
	quiet := doGlobalAdminJSON(t, GetOnlineHelpGlobalAdminHandler(settings, tenants), http.MethodGet, "/api/admin/online-help", nil)
	if quiet.Code != http.StatusOK || !strings.Contains(quiet.Body.String(), `"mirror_ready":true`) {
		t.Fatalf("quiet view: %d %s", quiet.Code, quiet.Body.String())
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.calls) != 0 {
		t.Fatalf("settled global get still probed MaClawSrv: %+v", fake.calls)
	}
}

func TestOnlineHelpGlobalViewKeepsLastSyncAtWithSyncState(t *testing.T) {
	// The global sync state carries no timestamp; the view must keep the
	// tenant-derived last_sync_at instead of blanking it once a sync
	// state is saved.
	settings := &testSystemSettingsRepo{}
	tenants := helpTenantList{items: []*store.Tenant{{ID: "tenant-a"}}}
	scoped := scopedSystemSettingsForTenant("tenant-a", settings)
	tenant := onlineHelpSettings{LastSyncAt: "2026-12-20T08:00:00Z"}
	tenant.touch(onlineHelpTouchLastSyncAt)
	if err := saveOnlineHelpSettings(context.Background(), scoped, &tenant); err != nil {
		t.Fatalf("seed tenant settings: %v", err)
	}
	if err := saveOnlineHelpGlobalSyncState(context.Background(), settings, onlineHelpGlobalSyncState{Initialized: true}); err != nil {
		t.Fatalf("seed sync state: %v", err)
	}
	rr := doGlobalAdminJSON(t, GetOnlineHelpGlobalAdminHandler(settings, tenants), http.MethodGet, "/api/admin/online-help", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"last_sync_at":"2026-12-20T08:00:00Z"`) {
		t.Fatalf("global view lost last_sync_at: %d %s", rr.Code, rr.Body.String())
	}
}

func TestOnlineHelpGlobalSyncFailureKeepsPublishedRevision(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	tenants := helpTenantList{items: []*store.Tenant{{ID: "tenant-a"}}}
	fake.pendingSync = true
	first := doGlobalAdminJSON(t, PostOnlineHelpGlobalSyncHandler(settings, tenants), http.MethodPost, "/api/admin/online-help/sync", map[string]any{})
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"sync_pending":true`) {
		t.Fatalf("first sync: %d %s", first.Code, first.Body.String())
	}
	fake.pendingSync = false
	fake.scheduleGETAnswer = `{"ok":true,"mirror_ready":true,"sync_pending":false,"last_success_revision":"rev-kept-123456","doc_ok":true,"doc_mirror_ready":true,"doc_last_success_revision":"docs-kept-123456"}`
	settled := doGlobalAdminJSON(t, GetOnlineHelpGlobalAdminHandler(settings, tenants), http.MethodGet, "/api/admin/online-help", nil)
	if settled.Code != http.StatusOK || !strings.Contains(settled.Body.String(), `"rev-kept-123456"`) {
		t.Fatalf("settle view: %d %s", settled.Code, settled.Body.String())
	}
	fake.failSkipSync = true
	failed := doGlobalAdminJSON(t, PostOnlineHelpGlobalSyncHandler(settings, tenants), http.MethodPost, "/api/admin/online-help/sync", map[string]any{})
	if failed.Code != http.StatusOK || !strings.Contains(failed.Body.String(), `"ok":false`) {
		t.Fatalf("failed sync: %d %s", failed.Code, failed.Body.String())
	}
	view := doGlobalAdminJSON(t, GetOnlineHelpGlobalAdminHandler(settings, tenants), http.MethodGet, "/api/admin/online-help", nil)
	if view.Code != http.StatusOK || !strings.Contains(view.Body.String(), `"mirror_ready":true`) ||
		!strings.Contains(view.Body.String(), `"rev-kept-123456"`) ||
		!strings.Contains(view.Body.String(), `"doc_mirror_ready":true`) ||
		!strings.Contains(view.Body.String(), `"docs-kept-123456"`) {
		t.Fatalf("failed sync erased published state: %d %s", view.Code, view.Body.String())
	}
}

func TestAttachOnlineHelpEmployeeBindsLLMWhenGlobalEnabled(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	if err := saveOnlineHelpGlobalSettings(context.Background(), settings, onlineHelpGlobalSettings{
		Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	// The tenant's own identity survives the background attach.
	seeded := loadHelpSettings(settings, "tenant-a")
	seeded.DisplayName = "定制助手"
	seeded.Description = "tenant owned"
	seeded.touch(onlineHelpTouchDisplayName | onlineHelpTouchDescription)
	if err := saveOnlineHelpSettings(context.Background(), scopedSystemSettingsForTenant("tenant-a", settings), &seeded); err != nil {
		t.Fatal(err)
	}
	const token = "sk-attach-system-free"
	issuer := func(_ context.Context, _ store.SystemSettingsRepository, tenantID, groupID string) (string, string, string, error) {
		if tenantID != "tenant-a" || groupID != "system-free" {
			t.Fatalf("issuer tenant=%s group=%s", tenantID, groupID)
		}
		return "https://hub.example/api/llm/v1", token, "llmk-attach", nil
	}
	AttachOnlineHelpEmployee(context.Background(), settings, "tenant-a", issuer)
	got := loadHelpSettings(settings, "tenant-a")
	if got.HelpUserID == "" || got.HelpInstanceID == "" || !got.Enabled {
		t.Fatalf("attach did not provision enabled employee: %+v", got)
	}
	if got.DisplayName != "定制助手" || got.Description != "tenant owned" {
		t.Fatalf("attach overwrote tenant identity: %+v", got)
	}
	if !strings.Contains(fake.configPutBody(), token) {
		t.Fatalf("attach did not bind LLM config: %q", fake.configPutBody())
	}
	if row, ok := helpRegistryRow(settings, "tenant-a"); !ok {
		t.Fatal("attach did not create the help employee row")
	} else if row.Name != "定制助手" {
		t.Fatalf("help employee row name = %q", row.Name)
	}
}
