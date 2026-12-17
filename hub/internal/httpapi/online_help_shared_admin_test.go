package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

type helpTenantList struct {
	items []*store.Tenant
}

func (h helpTenantList) Create(context.Context, *store.Tenant) error { return nil }
func (h helpTenantList) GetByID(context.Context, string) (*store.Tenant, error) {
	return nil, nil
}
func (h helpTenantList) GetBySlug(context.Context, string) (*store.Tenant, error) {
	return nil, nil
}
func (h helpTenantList) List(context.Context) ([]*store.Tenant, error) { return h.items, nil }
func (h helpTenantList) EnsureDefault(context.Context) (*store.Tenant, error) {
	return nil, nil
}
func (h helpTenantList) DeleteByID(context.Context, string) error { return nil }

func TestHelpSharedSourcePushesOncePerServer(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fakeA, srvA := newHelpFake(t, false)
	fakeB, srvB := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srvA.URL, onlineHelpTestAdminSecret)
	seedBotRecord(t, settings, "tenant-b", srvA.URL, onlineHelpTestAdminSecret)
	seedBotRecord(t, settings, "tenant-c", srvB.URL, onlineHelpTestAdminSecret)
	tenants := helpTenantList{items: []*store.Tenant{
		{ID: "tenant-a"},
		{ID: "tenant-b"},
		{ID: "tenant-c"},
	}}
	const remote = "https://example.com/help.git"
	const docsRemote = "https://docs.example.com/maclaw-doc.git"
	saved := doTenantAdminJSON(t, PutHelpSharedSourceHandler(settings, tenants), http.MethodPut, "/api/admin/help-source", "tenant-a", map[string]any{
		"git_url":        remote,
		"git_branch":     "main",
		"doc_git_url":    docsRemote,
		"doc_git_branch": "docs-main",
		"git_token":      onlineHelpTestGitToken,
		"doc_git_token":  onlineHelpTestGitToken,
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	assertNoOnlineHelpSecrets(t, saved.Body.String())
	if strings.Contains(saved.Body.String(), onlineHelpTestGitToken) {
		t.Fatalf("shared save returned the token: %s", saved.Body.String())
	}
	if len(fakeA.schedulePutBodies()) != 1 {
		t.Fatalf("shared server puts = %d, want 1: %v", len(fakeA.schedulePutBodies()), fakeA.schedulePutBodies())
	}
	if len(fakeB.schedulePutBodies()) != 1 {
		t.Fatalf("second server puts = %d, want 1: %v", len(fakeB.schedulePutBodies()), fakeB.schedulePutBodies())
	}
	firstPut := fakeA.schedulePutBodies()[0]
	if !strings.Contains(firstPut, remote) || !strings.Contains(firstPut, docsRemote) || !strings.Contains(firstPut, `"sync":false`) || !strings.Contains(firstPut, `"git_token":"`+onlineHelpTestGitToken+`"`) {
		t.Fatalf("shared put body = %s", firstPut)
	}
	published := `{"armed":true,"ok":true,"git_url":"` + remote + `","git_branch":"main","doc_git_url":"` + docsRemote + `","doc_git_branch":"docs-main","git_token_set":true,"doc_git_token_set":true}`
	fakeA.scheduleGETAnswer = published
	fakeB.scheduleGETAnswer = published
	quiet := doTenantAdminJSON(t, PutHelpSharedSourceHandler(settings, tenants), http.MethodPut, "/api/admin/help-source", "tenant-a", map[string]any{
		"git_url":        remote,
		"git_branch":     "main",
		"doc_git_url":    docsRemote,
		"doc_git_branch": "docs-main",
	})
	if quiet.Code != http.StatusOK {
		t.Fatalf("save without token: %d %s", quiet.Code, quiet.Body.String())
	}
	if len(fakeA.schedulePutBodies()) != 1 {
		t.Fatalf("save rewrote a mirror that already had the token: %v", fakeA.schedulePutBodies())
	}
	fakeA.scheduleGETAnswer = `{"armed":true,"ok":true,"git_url":"` + remote + `","git_branch":"main","doc_git_url":"` + docsRemote + `","doc_git_branch":"docs-main","git_token_set":false,"doc_git_token_set":false}`
	fakeB.scheduleGETAnswer = fakeA.scheduleGETAnswer
	repaired := doTenantAdminJSON(t, PutHelpSharedSourceHandler(settings, tenants), http.MethodPut, "/api/admin/help-source", "tenant-a", map[string]any{
		"git_url":        remote,
		"git_branch":     "main",
		"doc_git_url":    docsRemote,
		"doc_git_branch": "docs-main",
	})
	if repaired.Code != http.StatusOK {
		t.Fatalf("repair save: %d %s", repaired.Code, repaired.Body.String())
	}
	puts := fakeA.schedulePutBodies()
	if len(puts) != 2 || !strings.Contains(puts[1], `"git_token":"`+onlineHelpTestGitToken+`"`) || strings.Contains(puts[1], `"git_token":""`) {
		t.Fatalf("missing server token was not repaired: %v", puts)
	}
	storedToken, err := settings.Get(context.Background(), helpSharedGitTokenKey)
	if err != nil || storedToken != onlineHelpTestGitToken {
		t.Fatalf("global token key = %q err=%v", storedToken, err)
	}
	if _, scoped := settings.values["tenant:tenant-a:"+helpSharedGitTokenKey]; scoped {
		t.Fatal("shared token was stored under a tenant prefix")
	}

	fakeA.scheduleGETAnswer = published
	fakeB.scheduleGETAnswer = published
	fakeA.mu.Lock()
	fakeA.calls = nil
	fakeA.mu.Unlock()
	fakeB.mu.Lock()
	fakeB.calls = nil
	fakeB.mu.Unlock()
	synced := doTenantAdminJSON(t, PostHelpSharedSourceSyncHandler(settings, tenants), http.MethodPost, "/api/admin/help-source/sync", "tenant-a", map[string]any{})
	if synced.Code != http.StatusOK {
		t.Fatalf("sync: %d %s", synced.Code, synced.Body.String())
	}
	if helpFakeCount(fakeA, http.MethodPost, "/api/v1/admin/help-source/shared/sync") != 1 || helpFakeCount(fakeB, http.MethodPost, "/api/v1/admin/help-source/shared/sync") != 1 {
		t.Fatalf("sync fetches A=%d B=%d", helpFakeCount(fakeA, http.MethodPost, "/api/v1/admin/help-source/shared/sync"), helpFakeCount(fakeB, http.MethodPost, "/api/v1/admin/help-source/shared/sync"))
	}
	for _, body := range append(fakeA.schedulePutBodies(), fakeB.schedulePutBodies()...) {
		if strings.Contains(body, "git_token") || strings.Contains(body, "doc_git_token") {
			t.Fatalf("sync rewrote a token: %s", body)
		}
	}
}

func TestAttachOnlineHelpEmployeeDoesNotClone(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	AttachOnlineHelpEmployee(context.Background(), settings, "tenant-missing")
	if len(settings.values) != 0 {
		t.Fatalf("attach without a connection wrote settings: %+v", settings.values)
	}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	AttachOnlineHelpEmployee(context.Background(), settings, "tenant-a")
	got := loadHelpSettings(settings, "tenant-a")
	if !got.Enabled || got.HelpUserID == "" || got.HelpInstanceID == "" {
		t.Fatalf("attach: %+v", got)
	}
	if len(fake.schedulePutBodies()) != 0 || helpFakeCount(fake, http.MethodPost, "/api/v1/admin/help-source/shared/sync") != 0 {
		t.Fatal("attach cloned the shared tree")
	}
	if fake.bodiesContaining(botmgmt.HelpUserEmail("tenant-a")) != 1 {
		t.Fatalf("help user posts = %d", fake.bodiesContaining(botmgmt.HelpUserEmail("tenant-a")))
	}
	AttachOnlineHelpEmployee(context.Background(), settings, "tenant-a")
	if fake.bodiesContaining(botmgmt.HelpUserEmail("tenant-a")) != 1 {
		t.Fatal("a second attach created another help user")
	}

	disabled := doTenantAdminJSON(t, PostOnlineHelpDisableHandler(settings, nil), http.MethodPost, "/api/admin/online-help/disable", "tenant-a", nil)
	if disabled.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", disabled.Code, disabled.Body.String())
	}
	if helpFakeCount(fake, http.MethodDelete, "/api/v1/admin/help-source/shared") != 0 {
		t.Fatal("disabling one tenant disarmed the shared schedule")
	}
	if loadHelpSettings(settings, "tenant-a").Enabled {
		t.Fatal("disable left the tenant help switch on")
	}
}

func helpFakeCount(f *helpFake, method, path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, call := range f.calls {
		if call.Method == method && call.Path == path {
			n++
		}
	}
	return n
}

func TestHelpSharedSourceSyncPersistsDefaults(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	fake, srv := newHelpFake(t, false)
	seedBotRecord(t, settings, "tenant-a", srv.URL, onlineHelpTestAdminSecret)
	tenants := helpTenantList{items: []*store.Tenant{{ID: "tenant-a"}}}
	synced := doTenantAdminJSON(t, PostHelpSharedSourceSyncHandler(settings, tenants), http.MethodPost, "/api/admin/help-source/sync", "tenant-a", map[string]any{})
	if synced.Code != http.StatusOK || !strings.Contains(synced.Body.String(), onlineHelpDefaultGitURL) {
		t.Fatalf("sync: %d %s", synced.Code, synced.Body.String())
	}
	puts := fake.schedulePutBodies()
	if len(puts) != 1 || !strings.Contains(puts[0], onlineHelpDefaultGitURL) || !strings.Contains(puts[0], `"sync":false`) {
		t.Fatalf("default sync put = %v", puts)
	}
	if helpFakeCount(fake, http.MethodPost, "/api/v1/admin/help-source/shared/sync") != 1 {
		t.Fatal("default sync did not fetch")
	}
	got := doTenantAdminJSON(t, GetHelpSharedSourceHandler(settings, tenants), http.MethodGet, "/api/admin/help-source", "tenant-a", nil)
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), onlineHelpDefaultGitURL) || !strings.Contains(got.Body.String(), onlineHelpDefaultDocGitURL) {
		t.Fatalf("stored defaults: %d %s", got.Code, got.Body.String())
	}
}

func TestHelpSharedSourceGetOmitsTokens(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	if err := settings.Set(context.Background(), helpSharedGitTokenKey, onlineHelpTestGitToken); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(helpSharedSourceSettings{GitURL: "https://example.com/help.git", GitBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), helpSharedSourceKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	got := doTenantAdminJSON(t, GetHelpSharedSourceHandler(settings, helpTenantList{}), http.MethodGet, "/api/admin/help-source", "tenant-a", nil)
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"git_token_set":true`) {
		t.Fatalf("get: %d %s", got.Code, got.Body.String())
	}
	assertNoOnlineHelpSecrets(t, got.Body.String())
}
