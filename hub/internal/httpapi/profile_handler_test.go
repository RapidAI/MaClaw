package httpapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

func profileTestPrincipal() *auth.ViewerPrincipal {
	return &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "user-a", Email: "user@example.com"}
}

func TestProfileScopeKeyIsStableAndDistinct(t *testing.T) {
	a := profileScopeKey("desktop-user")
	b := profileScopeKey("desktop-user")
	if a != b {
		t.Fatalf("scope key is not stable: %q vs %q", a, b)
	}
	if a == profileScopeKey("desktop-user:D:/projects/a") {
		t.Fatal("different assistant scopes share one directory")
	}
	if profileScopeKey("") == "" {
		t.Fatal("empty scope must fall back to the primary scope")
	}
}

func TestProfileScopeDirIsTwoLevels(t *testing.T) {
	dir := t.TempDir()
	principal := profileTestPrincipal()
	scopeDir := profileScopeDir(dir, principal, "desktop-user")
	if scopeDir == "" {
		t.Fatal("scope dir is empty")
	}
	rel, err := filepath.Rel(dir, scopeDir)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 {
		t.Fatalf("scope dir is not two levels deep: %q", rel)
	}
	if filepath.Base(filepath.Dir(filepath.Dir(scopeDir))) != "_email" {
		t.Fatalf("scope dir is not under _email: %q", scopeDir)
	}
}

func TestProfileDocumentRoundTrip(t *testing.T) {
	dir := t.TempDir()
	principal := profileTestPrincipal()
	scope := "desktop-user"

	raw, err := json.Marshal(map[string]any{
		"owner_id":   "desktop-user",
		"scope":      scope,
		"dimensions": map[string]any{"communication_style": map[string]any{"value": "简洁"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	meta := &profileSyncMeta{
		OwnerUserID:     principal.UserID,
		OwnerUserEmail:  principal.Email,
		TenantID:        principal.TenantID,
		Scope:           scope,
		Revision:        profileSyncRevision(raw),
		StoredSizeBytes: int64(len(raw)),
		DimensionCount:  profileSyncDimensionCount(raw),
		CreatedAt:       "2026-12-11T00:00:00Z",
		UpdatedAt:       "2026-12-11T00:00:00Z",
	}
	if err := saveProfileSyncDocument(dir, principal, scope, raw, meta); err != nil {
		t.Fatal(err)
	}

	loadedMeta, path := loadProfileSyncMeta(dir, principal, scope)
	if loadedMeta == nil || path == "" {
		t.Fatal("profile document was not stored")
	}
	if loadedMeta.Revision != meta.Revision {
		t.Fatalf("revision = %q, want %q", loadedMeta.Revision, meta.Revision)
	}
	if loadedMeta.DimensionCount != 1 {
		t.Fatalf("dimension count = %d", loadedMeta.DimensionCount)
	}

	// 另一个助手身份读不到这份档案。
	if _, otherPath := loadProfileSyncMeta(dir, principal, "desktop-user:other"); otherPath != "" {
		t.Fatal("another assistant scope sees this profile")
	}

	if err := deleteProfileSyncDocument(dir, principal, scope); err != nil {
		t.Fatal(err)
	}
	if _, path := loadProfileSyncMeta(dir, principal, scope); path != "" {
		t.Fatal("profile document survived deletion")
	}
}

func TestClaimProfileModelCallsIsSharedPerAccount(t *testing.T) {
	dir := t.TempDir()
	principal := profileTestPrincipal()

	for i := 0; i < profileModelCallDailyLimit; i++ {
		view, err := claimProfileModelCalls(dir, principal, 1)
		if err != nil {
			t.Fatal(err)
		}
		if view.Granted != 1 {
			t.Fatalf("call %d was not granted", i+1)
		}
	}
	view, err := claimProfileModelCalls(dir, principal, 1)
	if err != nil {
		t.Fatal(err)
	}
	if view.Granted != 0 {
		t.Fatalf("budget granted %d calls past the daily limit", view.Granted)
	}
	if view.Used != profileModelCallDailyLimit {
		t.Fatalf("used = %d, want %d", view.Used, profileModelCallDailyLimit)
	}

	// 计数落在账号目录里 —— 另一台机器读的是同一份。
	budgetPath := profileBudgetPath(dir, principal)
	if budgetPath == "" {
		t.Fatal("budget path is empty")
	}
	if _, err := os.Stat(budgetPath); err != nil {
		t.Fatalf("budget file missing: %v", err)
	}
}
