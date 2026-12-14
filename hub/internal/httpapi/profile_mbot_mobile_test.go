package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProfileStatusAcceptsMbotSessionCookie(t *testing.T) {
	st, identity, baseDir := newKnowledgeShareHandlerTestDeps(t)
	principal, _ := newProfileSyncTestPrincipal(t, st, "mbot-profile@example.com")
	profileSyncSeedCloudDocument(t, baseDir, principal)

	raw, err := identity.IssueViewerTokenForUser(context.Background(), principal.UserID)
	if err != nil {
		t.Fatalf("IssueViewerTokenForUser: %v", err)
	}

	handler := ProfileStatusHandler(identity, baseDir)
	req := httptest.NewRequest(http.MethodGet, "/api/profile/status?scope=desktop-user", nil)
	req.AddCookie(&http.Cookie{Name: mbotSessionCookie, Value: raw})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie auth status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"has_document":true`) && !strings.Contains(rec.Body.String(), `"has_document": true`) {
		t.Fatalf("expected has_document true, body=%s", rec.Body.String())
	}

	noAuth := httptest.NewRecorder()
	handler.ServeHTTP(noAuth, httptest.NewRequest(http.MethodGet, "/api/profile/status?scope=desktop-user", nil))
	if noAuth.Code != http.StatusUnauthorized {
		t.Fatalf("no auth status=%d, want 401", noAuth.Code)
	}
}

func TestProfileDownloadAndDeleteAcceptMbotSessionCookie(t *testing.T) {
	st, identity, baseDir := newKnowledgeShareHandlerTestDeps(t)
	principal, _ := newProfileSyncTestPrincipal(t, st, "mbot-profile-rw@example.com")
	profileSyncSeedCloudDocument(t, baseDir, principal)

	token, err := identity.IssueViewerTokenForUser(context.Background(), principal.UserID)
	if err != nil {
		t.Fatalf("IssueViewerTokenForUser: %v", err)
	}
	cookie := &http.Cookie{Name: mbotSessionCookie, Value: token}

	get := DownloadProfileHandler(identity, baseDir)
	getReq := httptest.NewRequest(http.MethodGet, "/api/profile?scope=desktop-user", nil)
	getReq.AddCookie(cookie)
	getRec := httptest.NewRecorder()
	get.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("cookie GET status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	if !strings.Contains(getRec.Body.String(), "dimensions") {
		t.Fatalf("cookie GET missing dimensions: %s", getRec.Body.String())
	}

	del := DeleteProfileHandler(identity, baseDir)
	delReq := httptest.NewRequest(http.MethodDelete, "/api/profile?scope=desktop-user", nil)
	delReq.AddCookie(cookie)
	delRec := httptest.NewRecorder()
	del.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("cookie DELETE status=%d body=%s", delRec.Code, delRec.Body.String())
	}

	status := ProfileStatusHandler(identity, baseDir)
	statusReq := httptest.NewRequest(http.MethodGet, "/api/profile/status?scope=desktop-user", nil)
	statusReq.AddCookie(cookie)
	statusRec := httptest.NewRecorder()
	status.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("post-delete status=%d body=%s", statusRec.Code, statusRec.Body.String())
	}
	if strings.Contains(statusRec.Body.String(), `"has_document":true`) || strings.Contains(statusRec.Body.String(), `"has_document": true`) {
		t.Fatalf("expected has_document false after cookie DELETE, body=%s", statusRec.Body.String())
	}
}

func TestReadHubUserProfilePromptAndMobileInject(t *testing.T) {
	st, _, baseDir := newKnowledgeShareHandlerTestDeps(t)
	principal, _ := newProfileSyncTestPrincipal(t, st, "inject-profile@example.com")
	setProfileSyncDirForPrompt(baseDir)
	t.Cleanup(func() { setProfileSyncDirForPrompt("") })

	if got := readHubUserProfilePrompt(baseDir, principal, "desktop-user"); got != "" {
		t.Fatalf("empty cloud doc should soft-degrade, got %q", got)
	}

	raw := []byte(`{"dimensions":{"communication_style":{"value":"简短","confidence":0.9},"taboos":{"values":["竞品分析"],"value":"竞品分析","confidence":0.9}}}`)
	meta := &profileSyncMeta{
		OwnerUserID:     principal.UserID,
		OwnerUserEmail:  principal.Email,
		TenantID:        principal.TenantID,
		Scope:           "desktop-user",
		Revision:        profileSyncRevision(raw),
		StoredSizeBytes: int64(len(raw)),
		DimensionCount:  2,
		CreatedAt:       "2026-12-13T00:00:00Z",
		UpdatedAt:       "2026-12-13T00:00:00Z",
	}
	if err := saveProfileSyncDocument(baseDir, principal, "desktop-user", raw, meta); err != nil {
		t.Fatal(err)
	}

	prompt := readHubUserProfilePrompt(baseDir, principal, "desktop-user")
	if !strings.Contains(prompt, "沟通方式") || !strings.Contains(prompt, "简短") {
		t.Fatalf("prompt missing Chinese human-layer content: %q", prompt)
	}
	if !strings.Contains(prompt, "雷区") || !strings.Contains(prompt, "竞品分析") {
		t.Fatalf("prompt missing taboo: %q", prompt)
	}

	messages := mobileBuildLLMMessages("北京天气", nil, nil, nil)
	injected := mobileMaybeInjectUserProfile(messages, principal)
	if len(injected) == 0 || injected[0]["role"] != "system" {
		t.Fatalf("expected leading system turn, got %#v", injected)
	}
	if !strings.Contains(injected[0]["content"], "用户画像：") || !strings.Contains(injected[0]["content"], "简短") {
		t.Fatalf("system turn missing labeled profile: %q", injected[0]["content"])
	}
}
