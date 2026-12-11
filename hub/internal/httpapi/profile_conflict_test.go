package httpapi

// 跨端同步的乐观并发：客户端**没看见现在这份**就不许覆盖它（§4.4 / §4.5）。
//
// 乐观并发的规矩是「你得先看见现在这份，才能改它」。客户端第一次推送（还没
// 拉过）、或者开机时拉取失败之后才推上来，都属于「没看见」—— 以前这种推送
// 直接落盘：另一台机器攒的画像当场没了，而两边都不知道发生过什么（§4.5：
// 整份 last-write-wins 会让两台机器互相抹掉）。
//
// 规矩照 virtual_repository_sync 的先例来：**"*" 是「只许创建」的先决条件**
// —— 云端已经有那份就回 409，客户端走「拉回来合并再推」。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

// newProfileSyncTestPrincipal 造一个账号和它的 viewer token。
func newProfileSyncTestPrincipal(t *testing.T, st *store.Store, email string) (*auth.ViewerPrincipal, string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	user := &store.User{
		ID:               "user_profile_" + email,
		TenantID:         "tenant-a",
		Email:            email,
		SN:               "SN-profile-" + email,
		Status:           "active",
		EnrollmentStatus: "approved",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := st.Users.Create(ctx, user); err != nil {
		t.Fatalf("create user: %v", err)
	}
	raw := "viewer-token-profile-" + email
	sum := sha256.Sum256([]byte(raw))
	if err := st.ViewerTokens.Create(ctx, &store.ViewerToken{
		ID:        "vt_profile_" + email,
		TenantID:  user.TenantID,
		UserID:    user.ID,
		TokenHash: hex.EncodeToString(sum[:]),
		ExpiresAt: now.Add(time.Hour),
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("create viewer token: %v", err)
	}
	return &auth.ViewerPrincipal{TenantID: user.TenantID, UserID: user.ID, Email: user.Email}, raw
}

// profileSyncSeedCloudDocument 在云端放一份这个账号的画像。
func profileSyncSeedCloudDocument(t *testing.T, baseDir string, principal *auth.ViewerPrincipal) *profileSyncMeta {
	t.Helper()
	raw := []byte(`{"dimensions":{"communication_style":{"value":"简洁"}}}`)
	meta := &profileSyncMeta{
		OwnerUserID:     principal.UserID,
		OwnerUserEmail:  principal.Email,
		TenantID:        principal.TenantID,
		Scope:           "desktop-user",
		Revision:        profileSyncRevision(raw),
		StoredSizeBytes: int64(len(raw)),
		DimensionCount:  profileSyncDimensionCount(raw),
		CreatedAt:       "2026-12-11T00:00:00Z",
		UpdatedAt:       "2026-12-11T00:00:00Z",
	}
	if err := saveProfileSyncDocument(baseDir, principal, "desktop-user", raw, meta); err != nil {
		t.Fatal(err)
	}
	return meta
}

// 「只许创建」的推送遇到云端已有的那份 → 409，云端那份不动。
func TestProfileUploadWithCreateOnlyRevisionDoesNotOverwriteTheCloudCopy(t *testing.T) {
	st, identity, baseDir := newKnowledgeShareHandlerTestDeps(t)
	principal, token := newProfileSyncTestPrincipal(t, st, "profile@example.com")
	meta := profileSyncSeedCloudDocument(t, baseDir, principal)

	handler := UploadProfileHandler(identity, baseDir)
	body := map[string]any{
		"payload":           json.RawMessage(`{"dimensions":{"preferred_languages":{"value":"Go"}}}`),
		"if_match_revision": profileSyncCreateOnlyRevision,
	}
	rec := doKnowledgeShareJSON(t, handler, http.MethodPut, "/api/profile?scope=desktop-user", token, body)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: a create-only push must not overwrite the cloud copy", rec.Code)
	}

	stored, path := loadProfileSyncMeta(baseDir, principal, "desktop-user")
	if path == "" {
		t.Fatal("the cloud document disappeared")
	}
	if stored.Revision != meta.Revision {
		t.Fatalf("the cloud revision changed: %q -> %q", meta.Revision, stored.Revision)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "简洁") {
		t.Fatalf("the cloud document was overwritten: %s", data)
	}
}

// 带对 revision 的推送照旧落盘（乐观并发不是把路堵死）。
func TestProfileUploadWithMatchingRevisionStillWrites(t *testing.T) {
	st, identity, baseDir := newKnowledgeShareHandlerTestDeps(t)
	principal, token := newProfileSyncTestPrincipal(t, st, "profile-match@example.com")
	meta := profileSyncSeedCloudDocument(t, baseDir, principal)

	handler := UploadProfileHandler(identity, baseDir)
	body := map[string]any{
		"payload":           json.RawMessage(`{"dimensions":{"communication_style":{"value":"简短"}}}`),
		"if_match_revision": meta.Revision,
	}
	rec := doKnowledgeShareJSON(t, handler, http.MethodPut, "/api/profile?scope=desktop-user", token, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: a matching revision must still be able to write", rec.Code)
	}
	_, path := loadProfileSyncMeta(baseDir, principal, "desktop-user")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "简短") {
		t.Fatalf("the cloud document was not written: %s", data)
	}
}

// 云端还没有那份时，「只许创建」的推送要落得下去（第一次推送）。
func TestProfileUploadWithCreateOnlyRevisionWritesWhenNoDocumentExists(t *testing.T) {
	st, identity, baseDir := newKnowledgeShareHandlerTestDeps(t)
	_, token := newProfileSyncTestPrincipal(t, st, "profile-first@example.com")

	handler := UploadProfileHandler(identity, baseDir)
	body := map[string]any{
		"payload":           json.RawMessage(`{"dimensions":{"communication_style":{"value":"简短"}}}`),
		"if_match_revision": profileSyncCreateOnlyRevision,
	}
	rec := doKnowledgeShareJSON(t, handler, http.MethodPut, "/api/profile?scope=desktop-user", token, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: the first push must create the cloud copy", rec.Code)
	}
}

// 老客户端（不带这个字段）照旧能用 —— 版本不对称：新服务要对老客户端降级，
// 不是把它挡在门外（AGENTS.md 的组件版本协议）。
//
// 这一档是宽松的：老客户端会整份覆盖云端（它不会按维度合并）。新客户端走
// 「*」那条路，不受这个宽松影响。
func TestProfileUploadWithoutRevisionFieldStaysPermissive(t *testing.T) {
	st, identity, baseDir := newKnowledgeShareHandlerTestDeps(t)
	principal, token := newProfileSyncTestPrincipal(t, st, "profile-old@example.com")
	profileSyncSeedCloudDocument(t, baseDir, principal)

	handler := UploadProfileHandler(identity, baseDir)
	body := map[string]any{
		"payload": json.RawMessage(`{"dimensions":{"communication_style":{"value":"简短"}}}`),
	}
	rec := doKnowledgeShareJSON(t, handler, http.MethodPut, "/api/profile?scope=desktop-user", token, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: an older client without the revision field must still work", rec.Code)
	}
}
