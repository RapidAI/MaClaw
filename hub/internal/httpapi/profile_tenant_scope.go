package httpapi

// 画像的账号存储键必须带租户（§4.6 / §12.1）。
//
// 旧键只有 email（`_email/<email>/`），而 email **不是账号标识**：同一个 email
// 可以在两个租户各有一个账号（`migrations.go` 的 `UNIQUE(tenant_id, email)`；
// enroll 的 `tenantIDForEmailRequest` 还有 ambiguous 分支）。只用 email 做键，
// 两个租户的画像落在同一个目录里 —— 互相覆盖、额度互相吃、删号误删对方的。
//
// 这份文件把两件事收在一起：
//   - 新键：email + (tenant, email) 的哈希 ⇒ 跨租户各一份、互不可见；
//   - 旧目录收编：只搬**归属对得上**的那一份，对不上的留在原处。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

// profileAccountKey 返回账号在 `_email/` 下的存储键。
//
// 键 = 清洗后的小写 email（无 email 则 userID）+ `(tenant, email)` 的 sha256
// 前 6 字节：
//   - 哈希段把租户分进来 ⇒ 同一 email 的两个租户各有一份、互不可见；
//   - 顺带修掉「清洗把 `a..b` 折成 `a_b`」那个撞名。
//
// 目录形状保持 §12.1 要求的两级：`_email/<account-key>/<scope-key>/`。
func profileAccountKey(principal *auth.ViewerPrincipal) string {
	if principal == nil {
		return ""
	}
	base := strings.ToLower(strings.TrimSpace(principal.Email))
	if base == "" {
		base = strings.TrimSpace(principal.UserID)
	}
	if base == "" {
		return ""
	}
	safe := sanitizeKnowledgeSyncPathPart(base)
	if safe == "" || safe == "unknown" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(principal.TenantID) + "\x00" + base))
	return safe + "-" + hex.EncodeToString(sum[:6])
}

// profileLegacyUserDir 返回加租户之前的那份画像目录。
//
// 旧键取小写 email（无 email 则 userID），跟 `knowledgeSyncUserStorageKey` 一个
// 口径 —— 收编要能找回当初落下的那份。
func profileLegacyUserDir(baseDir string, principal *auth.ViewerPrincipal) string {
	if principal == nil {
		return ""
	}
	user := sanitizeKnowledgeSyncPathPart(knowledgeSyncUserStorageKey(principal))
	if user == "" || user == "unknown" {
		return ""
	}
	return filepath.Join(baseDir, "_email", user)
}

// readProfileSyncMetaFile 读一份 meta.json。
//
// 读不出来 = **认不出归属**：目录可能崩在「正文写完、meta 还没写」那一步，
// 也可能根本不是画像目录。这种目录一律不碰（不搬、不删）。
func readProfileSyncMetaFile(path string) (*profileSyncMeta, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var meta profileSyncMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, false
	}
	return &meta, true
}

// profileMetaBelongsToTenant 判断一份 meta 是不是这个租户写的。
//
// meta 里记着写它时那个租户的 tenant_id（上传时一直在写）。对不上就是别人的
// 数据 —— 旧设计让它落错目录了，但错落的那份不该被这一边顺手搬走或删掉。
func profileMetaBelongsToTenant(meta *profileSyncMeta, principal *auth.ViewerPrincipal) bool {
	if meta == nil || principal == nil {
		return false
	}
	return strings.TrimSpace(meta.TenantID) == strings.TrimSpace(principal.TenantID)
}

// adoptLegacyProfileUserDirs 把本租户在旧目录里的画像搬到新键上。
//
// 逐个 scope 搬，不是整目录搬：同一个旧目录里可能同时躺着两个租户写的 scope
// （键撞了），整目录搬等于把别人的搬进自己名下。
//
// 只搬「归属对得上」的那几份；目标已经有了新的就跳过（新的优先）；认不出归属
// 的不碰。
//
// 旧目录里的 `budget.json` **不收编**：它没有租户信息，可能是另一个租户用掉
// 的额度。日计数器重置一次无害（额度本来就按天算）。
func adoptLegacyProfileUserDirs(baseDir string, principal *auth.ViewerPrincipal) error {
	legacy := profileLegacyUserDir(baseDir, principal)
	canonical := profileUserDir(baseDir, principal)
	if legacy == "" || canonical == "" || legacy == canonical {
		return nil
	}
	entries, err := os.ReadDir(legacy)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
			continue
		}
		legacyScope := filepath.Join(legacy, name)
		if filepath.Base(legacyScope) != name || filepath.Dir(legacyScope) != legacy {
			continue
		}
		meta, ok := readProfileSyncMetaFile(filepath.Join(legacyScope, "meta.json"))
		if !ok || !profileMetaBelongsToTenant(meta, principal) {
			continue
		}
		target := filepath.Join(canonical, name)
		if _, err := os.Lstat(target); err == nil {
			continue
		}
		if err := os.MkdirAll(canonical, 0o755); err != nil {
			return err
		}
		if err := os.Rename(legacyScope, target); err != nil {
			continue
		}
	}
	return nil
}

// removeLegacyProfileScopeDir 删掉旧目录里某个 scope 的那份（归属对得上才删）。
//
// 「一键清空」要真的清干净：旧目录里还躺着一份时，只删新目录等于没删。
func removeLegacyProfileScopeDir(baseDir string, principal *auth.ViewerPrincipal, scope string) error {
	legacy := profileLegacyUserDir(baseDir, principal)
	if legacy == "" {
		return nil
	}
	scopeDir := filepath.Join(legacy, profileScopeKey(scope))
	meta, ok := readProfileSyncMetaFile(filepath.Join(scopeDir, "meta.json"))
	if !ok || !profileMetaBelongsToTenant(meta, principal) {
		return nil
	}
	return os.RemoveAll(scopeDir)
}

// removeProfileUserDirs 删掉这个账号在这个租户下的全部画像文件。
//
// 删本租户目录（键里带租户哈希）⇒ 不会误删同 email 的另一个租户。旧目录里
// **只删归属对得上本租户的那几个 scope** —— 别人的留着。
func removeProfileUserDirs(baseDir string, principal *auth.ViewerPrincipal) error {
	if principal == nil {
		return nil
	}
	// 与读写接口保持同一锁序（profileSyncFileMu → profileBudgetMu），防止删号期间
	// 并发推送或扣额度把刚删的目录又写回来。
	profileSyncFileMu.Lock()
	defer profileSyncFileMu.Unlock()
	profileBudgetMu.Lock()
	defer profileBudgetMu.Unlock()
	var firstErr error
	if dir := profileUserDir(baseDir, principal); dir != "" {
		if err := os.RemoveAll(dir); err != nil {
			firstErr = err
		}
	}
	if err := removeLegacyProfileUserDirs(baseDir, principal); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// removeLegacyProfileUserDirs 只删旧目录里归属对得上本租户的那几个 scope。
func removeLegacyProfileUserDirs(baseDir string, principal *auth.ViewerPrincipal) error {
	legacy := profileLegacyUserDir(baseDir, principal)
	if legacy == "" {
		return nil
	}
	entries, err := os.ReadDir(legacy)
	if err != nil {
		return nil
	}
	var firstErr error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		scopeDir := filepath.Join(legacy, entry.Name())
		meta, ok := readProfileSyncMetaFile(filepath.Join(scopeDir, "meta.json"))
		if !ok || !profileMetaBelongsToTenant(meta, principal) {
			continue
		}
		if err := os.RemoveAll(scopeDir); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
