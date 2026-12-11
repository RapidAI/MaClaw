package httpapi

// 画像按租户分开存（§4.6「跨租户不可见」/ §12.1「存储键不能只是 email」）。
//
// 这一条以前没有钉子 —— 代码里写着「画像只属于账号」，但存储键只有 email，
// 而同一个 email 可以在两个租户各有一个账号：两个租户的画像落在同一个目录里，
// 互相覆盖、额度互相吃、删号误删对方的。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

func profileTenantPrincipal(tenant, user, email string) *auth.ViewerPrincipal {
	return &auth.ViewerPrincipal{TenantID: tenant, UserID: user, Email: email}
}

// profileTestDocument 造一份最小的画像正文（不写死 JSON 字面量，免去转义）。
func profileTestDocument(t *testing.T, style string) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"dimensions": map[string]any{"communication_style": style},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func profileTestMeta(principal *auth.ViewerPrincipal, scope string, raw []byte) *profileSyncMeta {
	return &profileSyncMeta{
		OwnerUserID:     principal.UserID,
		OwnerUserEmail:  principal.Email,
		TenantID:        principal.TenantID,
		Scope:           scope,
		Revision:        profileSyncRevision(raw),
		StoredSizeBytes: int64(len(raw)),
		DimensionCount:  1,
		CreatedAt:       "2026-12-11T00:00:00Z",
		UpdatedAt:       "2026-12-11T00:00:00Z",
	}
}

// seedProfileScope 在**新键**下放一份画像。
func seedProfileScope(t *testing.T, baseDir string, principal *auth.ViewerPrincipal, scope string, raw []byte) {
	t.Helper()
	if err := saveProfileSyncDocument(baseDir, principal, scope, raw, profileTestMeta(principal, scope, raw)); err != nil {
		t.Fatal(err)
	}
}

// seedLegacyProfileScope 在**旧键**（只有 email）下放一份画像。
func seedLegacyProfileScope(t *testing.T, baseDir string, principal *auth.ViewerPrincipal, scope string, raw []byte) string {
	t.Helper()
	scopeDir := filepath.Join(profileLegacyUserDir(baseDir, principal), profileScopeKey(scope))
	if err := os.MkdirAll(scopeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	metaBytes, err := json.MarshalIndent(profileTestMeta(principal, scope, raw), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scopeDir, "document.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scopeDir, "meta.json"), metaBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	return scopeDir
}

// 同一个 email、两个租户 —— 存储键必须分开。
func TestProfileAccountKeySeparatesTenants(t *testing.T) {
	a := profileTenantPrincipal("tenant-a", "user-a", "same@example.com")
	b := profileTenantPrincipal("tenant-b", "user-b", "same@example.com")

	if profileAccountKey(a) == "" || profileAccountKey(b) == "" {
		t.Fatal("profile storage key is empty")
	}
	if profileAccountKey(a) == profileAccountKey(b) {
		t.Fatalf("two tenants share one profile storage key: %q", profileAccountKey(a))
	}
	// 同一租户同一账号 —— 键必须稳定（两台机器要落在同一份上）。
	if profileAccountKey(a) != profileAccountKey(profileTenantPrincipal("tenant-a", "user-a", "same@example.com")) {
		t.Fatal("profile storage key is not stable")
	}
	// 清洗会把 "a..b" 折成 "a_b" —— 撞名的两个 email 必须分得开。
	if profileAccountKey(profileTenantPrincipal("tenant-a", "u1", "a..b@example.com")) ==
		profileAccountKey(profileTenantPrincipal("tenant-a", "u2", "a_b@example.com")) {
		t.Fatal("two different emails share one profile storage key")
	}
}

// 同一个 email 在两个租户各有一份画像 —— 两份都得在，且互不覆盖。
func TestProfileSyncKeepsSameEmailAcrossTenantsApart(t *testing.T) {
	base := t.TempDir()
	a := profileTenantPrincipal("tenant-a", "user-a", "same@example.com")
	b := profileTenantPrincipal("tenant-b", "user-b", "same@example.com")

	rawA := profileTestDocument(t, "brief")
	rawB := profileTestDocument(t, "detailed")
	seedProfileScope(t, base, a, "desktop-user", rawA)
	seedProfileScope(t, base, b, "desktop-user", rawB)

	_, pathA := loadProfileSyncMeta(base, a, "desktop-user")
	_, pathB := loadProfileSyncMeta(base, b, "desktop-user")
	if pathA == "" || pathB == "" {
		t.Fatal("one tenant lost its profile")
	}
	if pathA == pathB {
		t.Fatalf("two tenants share one profile document: %s", pathA)
	}
	dataA, err := os.ReadFile(pathA)
	if err != nil {
		t.Fatal(err)
	}
	if string(dataA) != string(rawA) {
		t.Fatalf("tenant-a document was overwritten: %s", string(dataA))
	}
	dataB, err := os.ReadFile(pathB)
	if err != nil {
		t.Fatal(err)
	}
	if string(dataB) != string(rawB) {
		t.Fatalf("tenant-b document was overwritten: %s", string(dataB))
	}
}

// 额度也是按账号（租户）算的 —— 一个租户用完不影响另一个。
func TestProfileBudgetIsIsolatedPerTenant(t *testing.T) {
	base := t.TempDir()
	a := profileTenantPrincipal("tenant-a", "user-a", "same@example.com")
	b := profileTenantPrincipal("tenant-b", "user-b", "same@example.com")

	for i := 0; i < profileModelCallDailyLimit; i++ {
		view, err := claimProfileModelCalls(base, a, 1)
		if err != nil {
			t.Fatal(err)
		}
		if view.Granted != 1 {
			t.Fatalf("tenant-a call %d was not granted: %+v", i+1, view)
		}
	}
	view, err := claimProfileModelCalls(base, b, 1)
	if err != nil {
		t.Fatal(err)
	}
	if view.Granted != 1 || view.Used != 1 {
		t.Fatalf("another tenant's daily budget was eaten: %+v", view)
	}
}

// 删号即清：删一个租户的号，另一个租户的画像不能跟着没。
func TestProfilePurgeLeavesOtherTenantProfileAlone(t *testing.T) {
	base := t.TempDir()
	a := profileTenantPrincipal("tenant-a", "user-a", "same@example.com")
	b := profileTenantPrincipal("tenant-b", "user-b", "same@example.com")

	seedProfileScope(t, base, a, "desktop-user", profileTestDocument(t, "brief"))
	seedProfileScope(t, base, b, "desktop-user", profileTestDocument(t, "detailed"))

	purger := &UserDataPurger{ProfileSyncDir: base}
	purger.deleteUserFiles("tenant-a", "user-a", []string{"same@example.com"}, func(string, error) {})

	if _, path := loadProfileSyncMeta(base, b, "desktop-user"); path == "" {
		t.Fatal("purging one tenant deleted another tenant's profile")
	}
	if _, path := loadProfileSyncMeta(base, a, "desktop-user"); path != "" {
		t.Fatal("the purged tenant's profile survived")
	}
}

// 旧目录（键只有 email）里属于本租户的那份要收编；属于别人的那份不碰。
func TestLegacyProfileDirIsAdoptedByItsOwnTenantOnly(t *testing.T) {
	base := t.TempDir()
	a := profileTenantPrincipal("tenant-a", "user-a", "same@example.com")
	b := profileTenantPrincipal("tenant-b", "user-b", "same@example.com")

	raw := profileTestDocument(t, "brief")
	legacyScope := seedLegacyProfileScope(t, base, a, "desktop-user", raw)

	// 另一个租户看不到这份，也不该把它收编走。
	if _, path := loadProfileSyncMeta(base, b, "desktop-user"); path != "" {
		t.Fatal("another tenant adopted a profile that is not its own")
	}
	if _, err := os.Stat(filepath.Join(legacyScope, "document.json")); err != nil {
		t.Fatalf("another tenant moved the legacy profile: %v", err)
	}

	// 本租户收编：读得到，且旧目录里不再留重复的一份（是搬，不是拷）。
	meta, path := loadProfileSyncMeta(base, a, "desktop-user")
	if meta == nil || path == "" {
		t.Fatal("the owning tenant cannot see its own legacy profile")
	}
	if _, err := os.Stat(filepath.Join(legacyScope, "document.json")); !os.IsNotExist(err) {
		t.Fatal("the legacy copy was copied instead of moved")
	}
}

// 一键清空要真清干净：旧目录里那一份也得没。
func TestDeleteProfileClearsLegacyCopyToo(t *testing.T) {
	base := t.TempDir()
	a := profileTenantPrincipal("tenant-a", "user-a", "same@example.com")
	legacyScope := seedLegacyProfileScope(t, base, a, "desktop-user", profileTestDocument(t, "brief"))

	if err := deleteProfileSyncDocument(base, a, "desktop-user"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(legacyScope, "document.json")); !os.IsNotExist(err) {
		t.Fatal("the legacy copy survived the profile deletion")
	}
}

// 旧目录里属于别人的那份，删号时不能被顺手删掉。
func TestProfilePurgeLeavesOtherTenantsLegacyProfileAlone(t *testing.T) {
	base := t.TempDir()
	a := profileTenantPrincipal("tenant-a", "user-a", "same@example.com")
	b := profileTenantPrincipal("tenant-b", "user-b", "same@example.com")

	legacyScope := seedLegacyProfileScope(t, base, b, "desktop-user", profileTestDocument(t, "detailed"))

	purger := &UserDataPurger{ProfileSyncDir: base}
	purger.deleteUserFiles(a.TenantID, a.UserID, []string{a.Email}, func(string, error) {})

	if _, err := os.Stat(filepath.Join(legacyScope, "document.json")); err != nil {
		t.Fatalf("another tenant's legacy profile was deleted: %v", err)
	}
}
