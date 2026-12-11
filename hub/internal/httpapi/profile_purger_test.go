package httpapi

// 用户画像云同步的边界：删号即清、账号之间互相看不见（§4.5 / D7 / §6 服务端）。

import (
	"os"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

// profileSyncSeedDocument 在云端放一份这个账号的画像。
func profileSyncSeedDocument(t *testing.T, baseDir string, principal *auth.ViewerPrincipal, scope string) string {
	t.Helper()
	raw := []byte(`{"dimensions":{}}`)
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
	if err := saveProfileSyncDocument(baseDir, principal, scope, raw, meta); err != nil {
		t.Fatal(err)
	}
	if _, path := loadProfileSyncMeta(baseDir, principal, scope); path == "" {
		t.Fatal("the profile document was not stored")
	}
	return profileUserDir(baseDir, principal)
}

// 删号即清：画像是私有用户数据，账号删了，云端那份也得没（§4.3 / §6）。
//
// 这一条以前没有钉子 —— 代码里写着「删号即清」，但没人证明删号之后目录真的
// 没了（画像在 Hub 上留着 = 换个账号还能翻出这个人的偏好）。
func TestProfileSyncFilesArePurgedWithTheAccount(t *testing.T) {
	base := t.TempDir()
	purger := &UserDataPurger{ProfileSyncDir: base}
	principal := &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "user-a", Email: "user@example.com"}

	userDir := profileSyncSeedDocument(t, base, principal, "desktop-user")
	if userDir == "" {
		t.Fatal("profile user dir is empty")
	}

	purger.deleteUserFiles("tenant-a", "user-a", []string{"user@example.com"}, func(string, error) {})

	if _, err := os.Stat(userDir); !os.IsNotExist(err) {
		t.Fatalf("the profile directory survived the account purge: %s", userDir)
	}
}

// A 账号读不到 B 账号的画像（§6 服务端）。
func TestProfileSyncIsolatesAccounts(t *testing.T) {
	base := t.TempDir()
	owner := &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "user-a", Email: "user-a@example.com"}
	other := &auth.ViewerPrincipal{TenantID: "tenant-a", UserID: "user-b", Email: "user-b@example.com"}

	profileSyncSeedDocument(t, base, owner, "desktop-user")

	if _, path := loadProfileSyncMeta(base, owner, "desktop-user"); path == "" {
		t.Fatal("the owner cannot see its own profile")
	}
	if _, path := loadProfileSyncMeta(base, other, "desktop-user"); path != "" {
		t.Fatal("another account sees this profile")
	}
}
