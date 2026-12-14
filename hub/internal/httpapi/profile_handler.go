package httpapi

// Profile sync: the human-layer user profile lives on the Hub so it survives a
// device change. One document per account and per assistant scope (§12.1):
// the desktop main assistant is the primary profile, every other assistant
// identity keeps its own copy.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
	"github.com/RapidAI/CodeClaw/hub/internal/auth"
)

// profileSyncDirForPrompt is the Hub on-disk profile-sync root. RegisterRoutes
// installs it so MobileBot assistant turns can inject the synced desktop
// profile without threading the path through every search/jobs signature.
var profileSyncDirForPrompt atomic.Value // stores string

func setProfileSyncDirForPrompt(dir string) {
	profileSyncDirForPrompt.Store(strings.TrimSpace(dir))
}

func getProfileSyncDirForPrompt() string {
	if v, ok := profileSyncDirForPrompt.Load().(string); ok {
		return v
	}
	return ""
}

// requireProfileViewer authenticates desktop/MobileBot Bearer tokens and the
// Web MBot mbot_session cookie for /api/profile*.
func requireProfileViewer(w http.ResponseWriter, r *http.Request, identity *auth.IdentityService) (*auth.ViewerPrincipal, bool) {
	if identity == nil {
		writeError(w, http.StatusNotImplemented, "IDENTITY_UNAVAILABLE", "Viewer identity is unavailable")
		return nil, false
	}
	principal, err := authenticateViewerOrMbotSession(r, identity)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Viewer authentication failed")
		return nil, false
	}
	return principal, true
}

// readHubUserProfilePrompt loads the account's synced desktop-user profile and
// renders it for system-prompt injection. Missing docs and parse errors soft-
// degrade to "" so assistant turns are never blocked.
func readHubUserProfilePrompt(baseDir string, principal *auth.ViewerPrincipal, scope string) string {
	if principal == nil {
		return ""
	}
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		baseDir = getProfileSyncDirForPrompt()
	}
	if baseDir == "" {
		return ""
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = profileDefaultScope
	}
	// Hold the sync lock across meta+body the same way Download does: a
	// concurrent PUT must not leave inject reading a torn half-written file
	// (parse would soft-fail to "" and the turn would silently drop profile).
	profileSyncFileMu.Lock()
	meta, path := loadProfileSyncMeta(baseDir, principal, scope)
	var raw []byte
	var readErr error
	if meta != nil && path != "" {
		raw, readErr = os.ReadFile(path)
	}
	profileSyncFileMu.Unlock()
	if meta == nil || path == "" || readErr != nil || len(raw) == 0 {
		return ""
	}
	if int64(len(raw)) > profileSyncMaxBytes*2 {
		return ""
	}
	profile, err := user.ParseProfileSyncDocument(raw)
	if err != nil {
		return ""
	}
	// Mobile / Web MBot turns are Chinese-first: inject the human-layer
	// Chinese clauses rather than the English markdown FormatProfileForPrompt.
	return strings.TrimSpace(user.FormatHumanLayerFromProfile(profile))
}

const (
	// profileSyncMaxBytes caps one profile document.
	profileSyncMaxBytes int64 = 256 << 10 // 256 KiB
	// profileModelCallDailyLimit mirrors the client-side daily model call budget
	// (D17). The counter lives here so two machines share one allowance.
	profileModelCallDailyLimit = 9
	// profileDefaultScope is the desktop main assistant — the primary profile.
	profileDefaultScope = "desktop-user"
	// profileSyncCreateOnlyRevision is the create-only precondition.
	//
	// 照 virtual_repository_sync 的规矩："*" 是「我只看到云端没有那份」的先决
	// 条件 —— 它堵住首次同步的竞态：两台刚注册的机器都还没拉过，第二个 PUT
	// 会把第一个刚写上去的那份静默盖掉（§4.5：整份 last-write-wins 会让两
	// 台机器互相抹掉）。
	profileSyncCreateOnlyRevision = "*"
)

// profileSyncFileMu 串行化画像文档的「读 → 判先决条件 → 落盘」。
//
// 先决条件是**查了再写**：先看云端现在这份在不在、revision 对不对得上，再
// 决定写不写。这两步之间不串起来的话，两个并发请求会同时读到「云端还没有」
// → 都落盘 → **后写的那份把先写的那份盖掉**，而且两边都收到 200 —— 那个
// 「只许创建」的先决条件声称要堵住的首次同步竞态，其实还开着（§4.4 / §4.5）。
//
// 照 virtual_repository_sync 的先例（`virtual_repository_sync_handler.go`
// `virtualRepositorySyncFileMu`）：整段读-判-写放在一把锁里，GET / DELETE 一并
// 纳入（否则拉取会读到「新正文 + 旧 revision」这种半份状态）。
//
// 锁序：profileSyncFileMu → profileBudgetMu（状态视图读额度计数）。反向没有，
// 不会死锁。
var profileSyncFileMu sync.Mutex

// ProfileSyncView is returned by status / upload endpoints.
type ProfileSyncView struct {
	OwnerUserID     string `json:"owner_user_id,omitempty"`
	OwnerUserEmail  string `json:"owner_user_email,omitempty"`
	TenantID        string `json:"tenant_id,omitempty"`
	Scope           string `json:"scope,omitempty"`
	HasDocument     bool   `json:"has_document"`
	Revision        string `json:"revision,omitempty"`
	StoredSizeBytes int64  `json:"stored_size_bytes,omitempty"`
	DimensionCount  int    `json:"dimension_count,omitempty"`
	CreatedAt       string `json:"created_at,omitempty"`
	UpdatedAt       string `json:"updated_at,omitempty"`
	LimitBytes      int64  `json:"limit_bytes"`
	ModelCallsToday int    `json:"model_calls_today"`
	ModelCallLimit  int    `json:"model_call_limit"`
	Message         string `json:"message,omitempty"`
}

type profileSyncMeta struct {
	OwnerUserID     string `json:"owner_user_id"`
	OwnerUserEmail  string `json:"owner_user_email,omitempty"`
	TenantID        string `json:"tenant_id"`
	Scope           string `json:"scope"`
	Revision        string `json:"revision"`
	StoredSizeBytes int64  `json:"stored_size_bytes"`
	DimensionCount  int    `json:"dimension_count"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

type profileSyncUploadRequest struct {
	// Payload is the full profile document (JSON object).
	Payload json.RawMessage `json:"payload"`
	// PayloadJSON accepts a pre-stringified document (fallback).
	PayloadJSON string `json:"payload_json,omitempty"`
	// IfMatchRevision enables optimistic concurrency: 409 when the server moved on.
	IfMatchRevision string `json:"if_match_revision,omitempty"`
	// ClientUpdatedAt is recorded for diagnostics only.
	ClientUpdatedAt string `json:"client_updated_at,omitempty"`
}

// ProfileBudgetRequest asks for N model calls from the shared daily budget.
type ProfileBudgetRequest struct {
	Calls int    `json:"calls"`
	Day   string `json:"day,omitempty"`
}

// ProfileBudgetView reports the shared daily model call budget.
type ProfileBudgetView struct {
	Day       string `json:"day"`
	Used      int    `json:"used"`
	Limit     int    `json:"limit"`
	Granted   int    `json:"granted"`
	Remaining int    `json:"remaining"`
}

// ProfileStatusHandler returns whether the signed-in user has a profile document.
func ProfileStatusHandler(identity *auth.IdentityService, baseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := requireProfileViewer(w, r, identity)
		if !ok {
			return
		}
		scope := profileScopeFromRequest(r)
		day := resolveProfileBudgetDay(r.URL.Query().Get("day"))
		profileSyncFileMu.Lock()
		meta, path := loadProfileSyncMeta(baseDir, principal, scope)
		profileSyncFileMu.Unlock()
		writeJSON(w, http.StatusOK, profileSyncViewFromMetaForDay(meta, path != "", principal, scope, baseDir, day))
	}
}

// UploadProfileHandler stores (or overwrites) the profile document for one scope.
func UploadProfileHandler(identity *auth.IdentityService, baseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := requireProfileViewer(w, r, identity)
		if !ok {
			return
		}
		scope := profileScopeFromRequest(r)
		day := resolveProfileBudgetDay(r.URL.Query().Get("day"))
		var req profileSyncUploadRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, profileSyncMaxBytes*2)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		raw, err := normalizeProfileSyncPayload(req)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PAYLOAD", err.Error())
			return
		}
		if int64(len(raw)) > profileSyncMaxBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "PROFILE_TOO_LARGE",
				fmt.Sprintf("profile document exceeds %d bytes", profileSyncMaxBytes))
			return
		}
		if err := validateProfileSyncPayload(raw); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PAYLOAD", err.Error())
			return
		}

		// 「读 → 判先决条件 → 落盘」整段串起来：先决条件是**查了再写**，不串
		// 起来的话两个并发请求会同时读到「云端还没有」→ 都落盘 → 后写的那份把
		// 先写的那份盖掉，而两边都收到 200（§4.4 / §4.5：整份 last-write-wins
		// 会让两台机器互相抹掉）。
		profileSyncFileMu.Lock()
		defer profileSyncFileMu.Unlock()
		existing, existingPath := loadProfileSyncMeta(baseDir, principal, scope)
		ifMatch := strings.TrimSpace(req.IfMatchRevision)
		revision := profileSyncRevisionOf(raw)
		if existing != nil && existingPath != "" && strings.TrimSpace(existing.Revision) != "" && existing.Revision == revision {
			// 云端已经是这份文档 —— **不是冲突**。照 virtual_repository_sync 的
			// 先例：两台机器收敛到同一份文档时，过期的 if_match 不该把推送打成
			// 冲突（那会让客户端白白走一遍「拉回来合并再推」，而重推只给一次
			// 机会，白白用掉）。
			writeJSON(w, http.StatusOK, profileSyncViewFromMetaForDay(existing, true, principal, scope, baseDir, day))
			return
		}
		if ifMatch == profileSyncCreateOnlyRevision && existing != nil && existingPath != "" {
			// 只许创建，而云端已经有那份 → 409。客户端会走「拉服务端现状 →
			// 按维度合并 → 再推」（§4.4 的行为表），另一台机器攒的画像不会
			// 被整份盖掉。
			writeErrorWithFields(w, http.StatusConflict, "PROFILE_CONFLICT",
				"cloud profile was updated on another device",
				map[string]any{"status": profileSyncViewFromMetaForDay(existing, true, principal, scope, baseDir, day)})
			return
		}
		if ifMatch != "" && ifMatch != profileSyncCreateOnlyRevision {
			if existing == nil || existingPath == "" {
				// 服务端那份已经不在（比如被删掉）而客户端仍带着旧 revision → 409，
				// 不能静默当成新建复活已删文档。
				writeErrorWithFields(w, http.StatusConflict, "PROFILE_CONFLICT",
					"cloud profile was deleted or replaced",
					map[string]any{"status": profileSyncViewFromMetaForDay(nil, false, principal, scope, baseDir, day)})
				return
			}
			if strings.TrimSpace(existing.Revision) != "" && existing.Revision != ifMatch {
				// 拿的是过期的 revision → 409，同上。
				writeErrorWithFields(w, http.StatusConflict, "PROFILE_CONFLICT",
					"cloud profile was updated on another device",
					map[string]any{"status": profileSyncViewFromMetaForDay(existing, true, principal, scope, baseDir, day)})
				return
			}
		}

		now := time.Now().UTC().Format(time.RFC3339)
		meta := &profileSyncMeta{
			OwnerUserID:     principal.UserID,
			OwnerUserEmail:  principal.Email,
			TenantID:        principal.TenantID,
			Scope:           scope,
			Revision:        profileSyncRevisionOf(raw),
			StoredSizeBytes: int64(len(raw)),
			DimensionCount:  profileSyncDimensionCount(raw),
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if existing != nil && existingPath != "" && strings.TrimSpace(existing.CreatedAt) != "" {
			meta.CreatedAt = existing.CreatedAt
		}
		if err := saveProfileSyncDocument(baseDir, principal, scope, raw, meta); err != nil {
			writeError(w, http.StatusInternalServerError, "PROFILE_SAVE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, profileSyncViewFromMetaForDay(meta, true, principal, scope, baseDir, day))
	}
}

// DownloadProfileHandler returns the stored profile document for one scope.
func DownloadProfileHandler(identity *auth.IdentityService, baseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := requireProfileViewer(w, r, identity)
		if !ok {
			return
		}
		scope := profileScopeFromRequest(r)
		// 读也在锁里：正文和 revision 必须成对 —— 不串起来的话，一次推送正在
		// 落盘时拉取会拿到「新正文 + 旧 revision」，客户端记下的 revision 于是
		// 对不上，下一次推送白吃一个 409。
		profileSyncFileMu.Lock()
		defer profileSyncFileMu.Unlock()
		meta, path := loadProfileSyncMeta(baseDir, principal, scope)
		if meta == nil || path == "" {
			writeError(w, http.StatusNotFound, "PROFILE_NOT_FOUND", "no cloud profile document")
			return
		}
		data, err := os.ReadFile(path)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "PROFILE_READ_FAILED", err.Error())
			return
		}
		if int64(len(data)) > profileSyncMaxBytes*2 {
			writeError(w, http.StatusInternalServerError, "PROFILE_CORRUPT", "stored document exceeds safe size")
			return
		}
		revision := strings.TrimSpace(meta.Revision)
		if revision == "" {
			revision = profileSyncRevisionOf(data)
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Profile-Revision", revision)
		w.Header().Set("X-Profile-Updated-At", meta.UpdatedAt)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
}

// DeleteProfileHandler removes the cloud profile document for one scope.
func DeleteProfileHandler(identity *auth.IdentityService, baseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := requireProfileViewer(w, r, identity)
		if !ok {
			return
		}
		scope := profileScopeFromRequest(r)
		// 删也在锁里：别跟一次推送撞车 —— 删完又被写回去，那份画像就还在。
		profileSyncFileMu.Lock()
		defer profileSyncFileMu.Unlock()
		if err := deleteProfileSyncDocument(baseDir, principal, scope); err != nil {
			writeError(w, http.StatusInternalServerError, "PROFILE_DELETE_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "deleted", "scope": scope})
	}
}

// ClaimProfileModelCallHandler takes N calls from the shared daily model call
// budget (D17). The counter lives on the Hub so two machines share one
// allowance; over budget the caller falls back instead of hard-stopping.
func ClaimProfileModelCallHandler(identity *auth.IdentityService, baseDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := requireProfileViewer(w, r, identity)
		if !ok {
			return
		}
		calls := 1
		var req ProfileBudgetRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err == nil && req.Calls > 0 {
			calls = req.Calls
		}
		if calls > profileModelCallDailyLimit {
			calls = profileModelCallDailyLimit
		}
		day := resolveProfileBudgetDay(req.Day)
		view, err := claimProfileModelCallsForDay(baseDir, principal, calls, day)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "PROFILE_BUDGET_FAILED", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

func normalizeProfileSyncPayload(req profileSyncUploadRequest) ([]byte, error) {
	if len(req.Payload) > 0 {
		var probe any
		if err := json.Unmarshal(req.Payload, &probe); err != nil {
			return nil, fmt.Errorf("payload is not valid JSON")
		}
		return json.Marshal(probe)
	}
	text := strings.TrimSpace(req.PayloadJSON)
	if text == "" {
		return nil, fmt.Errorf("payload or payload_json is required")
	}
	var probe any
	if err := json.Unmarshal([]byte(text), &probe); err != nil {
		return nil, fmt.Errorf("payload_json is not valid JSON")
	}
	return json.Marshal(probe)
}

func validateProfileSyncPayload(raw []byte) error {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("payload is not a JSON object")
	}
	dims, ok := obj["dimensions"]
	if !ok {
		return fmt.Errorf("payload must include dimensions")
	}
	if _, ok := dims.(map[string]any); !ok {
		return fmt.Errorf("payload dimensions must be a JSON object")
	}
	return nil
}

func profileSyncDimensionCount(raw []byte) int {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return 0
	}
	dimensions, ok := obj["dimensions"].(map[string]any)
	if !ok {
		return 0
	}
	count := 0
	for _, value := range dimensions {
		if value == nil {
			continue
		}
		count++
	}
	return count
}

func profileSyncRevision(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// profileSyncRevisionOf 是**内容**的哈希，不是正文的哈希。
//
// revision 说的是「这份内容是哪一版」（§4.2：revision = 内容的 sha256）。
// 正文里带着「这份是几点生成的」（updated_at）—— 那是时间戳不是内容：
// 客户端每次推送都带上新的 updated_at，于是同一份画像每次推送算出来的
// revision 都不一样，「云端已经是这份文档」那条分支就永远进不去（两份
// 内容一样的文档被判成冲突，客户端白跑一趟「拉回来合并再推」，而重推
// 只给一次机会）。
func profileSyncRevisionOf(raw []byte) string {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return profileSyncRevision(raw)
	}
	if _, ok := obj["updated_at"]; !ok {
		return profileSyncRevision(raw)
	}
	delete(obj, "updated_at")
	cleaned, err := json.Marshal(obj)
	if err != nil {
		return profileSyncRevision(raw)
	}
	return profileSyncRevision(cleaned)
}

func profileSyncViewFromMeta(meta *profileSyncMeta, hasDocument bool, principal *auth.ViewerPrincipal, scope string, baseDir string) ProfileSyncView {
	return profileSyncViewFromMetaForDay(meta, hasDocument, principal, scope, baseDir, profileBudgetDay())
}

func profileSyncViewFromMetaForDay(meta *profileSyncMeta, hasDocument bool, principal *auth.ViewerPrincipal, scope string, baseDir string, day string) ProfileSyncView {
	view := ProfileSyncView{
		Scope:          scope,
		LimitBytes:     profileSyncMaxBytes,
		ModelCallLimit: profileModelCallDailyLimit,
		Message:        "用户画像云同步：按账号 + 助手身份各存一份。换机继续用；删号即清。",
	}
	if principal != nil {
		view.OwnerUserID = principal.UserID
		view.OwnerUserEmail = principal.Email
		view.TenantID = principal.TenantID
	}
	view.ModelCallsToday = profileModelCallsUsedForDay(baseDir, principal, day)
	if meta == nil || !hasDocument {
		return view
	}
	view.HasDocument = true
	view.Revision = meta.Revision
	view.StoredSizeBytes = meta.StoredSizeBytes
	view.DimensionCount = meta.DimensionCount
	view.CreatedAt = meta.CreatedAt
	view.UpdatedAt = meta.UpdatedAt
	return view
}

// profileScopeFromRequest reads the assistant scope from the query string.
func profileScopeFromRequest(r *http.Request) string {
	if r == nil {
		return profileDefaultScope
	}
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope == "" {
		return profileDefaultScope
	}
	if len(scope) > 256 {
		scope = scope[:256]
	}
	return scope
}

// profileUserDir 返回这个账号在这个租户下的画像目录。
//
// 键带租户（见 profileAccountKey）⇒ 同一 email 的两个租户各有一份、互不可见
// （§4.6 / §12.1）。目录形状仍是 §12.1 要求的两级：
// `_email/<account-key>/<scope-key>/`。
func profileUserDir(baseDir string, principal *auth.ViewerPrincipal) string {
	if principal == nil {
		return ""
	}
	key := profileAccountKey(principal)
	if key == "" {
		return ""
	}
	return filepath.Join(baseDir, "_email", key)
}

func profileScopeDir(baseDir string, principal *auth.ViewerPrincipal, scope string) string {
	userDir := profileUserDir(baseDir, principal)
	if userDir == "" {
		return ""
	}
	return filepath.Join(userDir, profileScopeKey(scope))
}

// profileScopeKey turns an assistant scope into a safe, collision-free directory name.
func profileScopeKey(scope string) string {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = profileDefaultScope
	}
	safe := sanitizeKnowledgeSyncPathPart(scope)
	if safe == "" {
		safe = "scope"
	}
	if len(safe) > 48 {
		safe = safe[:48]
	}
	sum := sha256.Sum256([]byte(scope))
	return safe + "-" + hex.EncodeToString(sum[:6])
}

func loadProfileSyncMeta(baseDir string, principal *auth.ViewerPrincipal, scope string) (*profileSyncMeta, string) {
	dir := profileScopeDir(baseDir, principal, scope)
	if dir == "" {
		return nil, ""
	}
	// 旧目录收编：目标这份还没有时，才去旧目录里找属于本租户的那份（见
	// adoptLegacyProfileUserDirs）。收编是**搬**不是拷 —— 搬完旧目录里就没
	// 重复的一份，删号即清才删得干净。
	if _, statErr := os.Stat(filepath.Join(dir, "meta.json")); statErr != nil {
		_ = adoptLegacyProfileUserDirs(baseDir, principal)
	}
	metaPath := filepath.Join(dir, "meta.json")
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, ""
	}
	var meta profileSyncMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, ""
	}
	docPath := filepath.Join(dir, "document.json")
	if _, err := os.Stat(docPath); err != nil {
		return &meta, ""
	}
	return &meta, docPath
}

func saveProfileSyncDocument(baseDir string, principal *auth.ViewerPrincipal, scope string, raw []byte, meta *profileSyncMeta) error {
	dir := profileScopeDir(baseDir, principal, scope)
	if dir == "" {
		return fmt.Errorf("profile scope directory is unavailable")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := writeWelcomeSyncFileAtomic(filepath.Join(dir, "document.json"), raw); err != nil {
		return err
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return writeWelcomeSyncFileAtomic(filepath.Join(dir, "meta.json"), metaBytes)
}

func deleteProfileSyncDocument(baseDir string, principal *auth.ViewerPrincipal, scope string) error {
	dir := profileScopeDir(baseDir, principal, scope)
	if dir == "" {
		return nil
	}
	// 旧目录里那份（归属对得上才删）也得删：「一键清空」要真的清干净。
	if err := removeLegacyProfileScopeDir(baseDir, principal, scope); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// profileBudgetMu 串行化每日额度计数器的读-改-写。
//
// 计数器的家在 Hub（两台机器共享一份额度，D17）：`budget.json` 是一次读-改-写。
// 不串行的话，两个请求同时进来都读到同一个旧值，都以为自己还有额度 ——
// **发出去的额度比记下来的多**：总闸看着在跑，实际拦不住（两台机器同时
// 抽取时最常见）。
//
// 跟 `checkinGrantMu` 同一类（进程级互斥）：只护住「读 → 算 → 落盘」这一段，
// 临界区里只有一次文件读写。
var profileBudgetMu sync.Mutex

// profileBudgetFile is the shared daily model call counter.
// Days holds per-calendar-day counts so devices in different timezones around
// midnight (within the ±1 day window of resolveProfileBudgetDay) do not reset
// each other's daily allowance back to zero. Legacy Day/Calls fields remain
// populated for backward compatibility with existing budget.json files.
type profileBudgetFile struct {
	Day   string         `json:"day,omitempty"`
	Calls int            `json:"calls,omitempty"`
	Days  map[string]int `json:"days,omitempty"`
}

func profileBudgetPath(baseDir string, principal *auth.ViewerPrincipal) string {
	userDir := profileUserDir(baseDir, principal)
	if userDir == "" {
		return ""
	}
	return filepath.Join(userDir, "budget.json")
}

func loadProfileBudget(baseDir string, principal *auth.ViewerPrincipal) profileBudgetFile {
	return loadProfileBudgetForDay(baseDir, principal, profileBudgetDay())
}

func loadProfileBudgetFile(baseDir string, principal *auth.ViewerPrincipal) profileBudgetFile {
	path := profileBudgetPath(baseDir, principal)
	if path == "" {
		return profileBudgetFile{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return profileBudgetFile{}
	}
	var budget profileBudgetFile
	if err := json.Unmarshal(data, &budget); err != nil {
		return profileBudgetFile{}
	}
	if budget.Days == nil {
		budget.Days = map[string]int{}
	}
	if budget.Day != "" && budget.Calls > 0 {
		if existing := budget.Days[budget.Day]; budget.Calls > existing {
			budget.Days[budget.Day] = budget.Calls
		}
	}
	return budget
}

func pruneProfileBudgetDays(days map[string]int, now time.Time) {
	if len(days) == 0 {
		return
	}
	cutoff := now.UTC().AddDate(0, 0, -3).Format("2006-01-02")
	for d := range days {
		if d < cutoff {
			delete(days, d)
		}
	}
}

func loadProfileBudgetForDay(baseDir string, principal *auth.ViewerPrincipal, day string) profileBudgetFile {
	if day == "" {
		day = profileBudgetDay()
	}
	budget := loadProfileBudgetFile(baseDir, principal)
	return profileBudgetFile{
		Day:   day,
		Calls: budget.Days[day],
		Days:  budget.Days,
	}
}

func profileBudgetDay() string {
	return time.Now().UTC().Format("2006-01-02")
}

// resolveProfileBudgetDay validates an optional client-supplied local calendar
// day (YYYY-MM-DD). To align daily resets with the user's local midnight while
// preventing arbitrary past/future date spoofing, values within ±1 calendar day
// of Hub's current UTC date are accepted; anything else falls back to Hub UTC.
func resolveProfileBudgetDay(requested string) string {
	requested = strings.TrimSpace(requested)
	utcToday := time.Now().UTC()
	fallback := utcToday.Format("2006-01-02")
	if requested == "" {
		return fallback
	}
	parsed, err := time.Parse("2006-01-02", requested)
	if err != nil {
		return fallback
	}
	utcMidnight := time.Date(utcToday.Year(), utcToday.Month(), utcToday.Day(), 0, 0, 0, 0, time.UTC)
	diff := parsed.Sub(utcMidnight)
	if diff < -24*time.Hour || diff > 24*time.Hour {
		return fallback
	}
	return requested
}

// profileModelCallsUsed returns how many model calls the account used today.
func profileModelCallsUsed(baseDir string, principal *auth.ViewerPrincipal) int {
	return profileModelCallsUsedForDay(baseDir, principal, profileBudgetDay())
}

func profileModelCallsUsedForDay(baseDir string, principal *auth.ViewerPrincipal, day string) int {
	// 读也要跟写串起来：Windows 上「原子写」是先删后改名（`writeWelcomeSyncFileAtomic`
	// 的回退路径），读的人正好撞上那个窗口会看到文件不在 → 计数读成 0。
	profileBudgetMu.Lock()
	defer profileBudgetMu.Unlock()
	return loadProfileBudgetForDay(baseDir, principal, day).Calls
}

// claimProfileModelCalls takes N calls from the shared daily budget.
func claimProfileModelCalls(baseDir string, principal *auth.ViewerPrincipal, calls int) (ProfileBudgetView, error) {
	return claimProfileModelCallsForDay(baseDir, principal, calls, profileBudgetDay())
}

func claimProfileModelCallsForDay(baseDir string, principal *auth.ViewerPrincipal, calls int, day string) (ProfileBudgetView, error) {
	if day == "" {
		day = profileBudgetDay()
	}
	path := profileBudgetPath(baseDir, principal)
	if path == "" {
		return ProfileBudgetView{}, fmt.Errorf("profile budget path is unavailable")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return ProfileBudgetView{}, err
	}
	// 读 → 算 → 落盘这一段必须串行（见 profileBudgetMu）：不串行的话并发请求
	// 都读到同一个旧计数，发出去的额度比记下来的多。
	profileBudgetMu.Lock()
	defer profileBudgetMu.Unlock()
	stored := loadProfileBudgetFile(baseDir, principal)
	if stored.Days == nil {
		stored.Days = map[string]int{}
	}
	pruneProfileBudgetDays(stored.Days, time.Now())
	used := stored.Days[day]
	granted := 0
	if used < profileModelCallDailyLimit {
		remaining := profileModelCallDailyLimit - used
		if calls > remaining {
			calls = remaining
		}
		if calls > 0 {
			used += calls
			granted = calls
		}
	}
	stored.Days[day] = used
	stored.Day = day
	stored.Calls = used
	data, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return ProfileBudgetView{}, err
	}
	if err := writeWelcomeSyncFileAtomic(path, data); err != nil {
		return ProfileBudgetView{}, err
	}
	remaining := profileModelCallDailyLimit - used
	if remaining < 0 {
		remaining = 0
	}
	return ProfileBudgetView{
		Day:       day,
		Used:      used,
		Limit:     profileModelCallDailyLimit,
		Granted:   granted,
		Remaining: remaining,
	}, nil
}
