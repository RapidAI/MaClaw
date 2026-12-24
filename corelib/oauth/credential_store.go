package oauth

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// CredentialStore — OAuth credential 的持久化接口。
// modify 是唯一的写路径，内部串行化，防止并发 double-refresh。
// ─────────────────────────────────────────────────────────────────────────────

// CredentialStore 定义 OAuth credential 的读写接口。
// 实现必须保证 Modify 的原子性（read-modify-write 在同一把锁内）。
type CredentialStore interface {
	// Read 读取指定 provider 的 credential。不存在时返回 nil, nil。
	Read(providerID string) (*StoredCredential, error)

	// Modify 是唯一的写入路径。fn 接收当前 credential（可能为 nil），
	// 返回更新后的 credential。fn 内部可以做 NeedsRefresh 检查——
	// 如果另一个 goroutine 已刷新，fn 可以直接返回 old。
	// 内部串行化保证不会 double-refresh。
	Modify(providerID string, fn func(old *StoredCredential) (*StoredCredential, error)) error

	// Delete 删除指定 provider 的 credential（logout）。
	Delete(providerID string) error
}

// StoredCredential 统一存储 OAuth 和 SSO 的 credential。
type StoredCredential struct {
	Type           string `json:"type"`                       // "oauth" | "sso"
	AccessToken    string `json:"access_token"`               // 主 token（sk-... 或 raw access_token）
	RawAccessToken string `json:"raw_access_token,omitempty"` // 原始 access_token（Responses API）；组织账单需要 Admin API Key
	RefreshToken   string `json:"refresh_token,omitempty"`
	ExpiresAt      int64  `json:"expires_at,omitempty"` // Unix timestamp
	// IssuedAt is the unix-millisecond time this grant was issued. MiniMax
	// Code compares it with the provider record so a newer login replaces a
	// store row the login itself could not overwrite.
	IssuedAt int64 `json:"issued_at,omitempty"`
	// SSO-specific fields
	BaseURL string `json:"base_url,omitempty"`
	Email   string `json:"email,omitempty"`
	ModelID string `json:"model_id,omitempty"`
	// WorkBuddy / CodeBuddy account context required by the upstream chat API.
	UserID       string `json:"user_id,omitempty"`
	EnterpriseID string `json:"enterprise_id,omitempty"`
	Domain       string `json:"domain,omitempty"`
	// LobsterAI login identity: the desktop install uuid and the first
	// keyfrom timestamp the refresh call has to echo back.
	UUID         string `json:"uuid,omitempty"`
	FirstKeyfrom string `json:"first_keyfrom,omitempty"`
	// Trae device pair: the login-page machine/device ids the refresh token
	// was minted against; the chat headers reuse the same pair.
	MachineID string `json:"machine_id,omitempty"`
	DeviceID  string `json:"device_id,omitempty"`
	// DPoPPrivateKey holds the PKCS#8 PEM-encoded ECDSA P-256 private key used
	// to sign RFC 9449 DPoP proofs for DPoP-bound OAuth grants (Gemini Ultra).
	DPoPPrivateKey string `json:"dpop_private_key,omitempty"`
	// DPoPNonce is the latest DPoP-Nonce the token endpoint issued; reusing it
	// saves a use_dpop_nonce round trip on the next refresh.
	DPoPNonce string `json:"dpop_nonce,omitempty"`
	// ClientID / ClientSecret hold user-supplied OAuth client credentials for
	// providers that do not embed a built-in client identity.
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	// Account identity fields for connections where the credential IS the
	// account (GitHub connection): captured once at login so the settings UI
	// can render status without a network call.
	Login       string `json:"login,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	AvatarURL   string `json:"avatar_url,omitempty"`
	HTMLURL     string `json:"html_url,omitempty"`
	Scopes      string `json:"scopes,omitempty"`
}

// IsExpired 检查 credential 是否已过期或即将过期（含 5 分钟 margin）。
func (c *StoredCredential) IsExpired() bool {
	return c.IsExpiringWithin(TokenRefreshMargin)
}

// IsExpiringWithin 检查 credential 是否已过期或在指定 margin 内即将过期。
// ExpiresAt == 0 表示无过期信息，返回 false。
func (c *StoredCredential) IsExpiringWithin(margin time.Duration) bool {
	if c == nil || c.ExpiresAt == 0 {
		return false // 无过期信息视为不过期
	}
	if margin < 0 {
		margin = 0
	}
	return time.Now().Unix()+int64(margin.Seconds()) >= c.ExpiresAt
}

// ─────────────────────────────────────────────────────────────────────────────
// FileCredentialStore — 文件持久化实现
// 存储到 ~/.maclaw/credentials.json，与 config.json 同级但独立。
// 使用独立的 sync.Mutex，不与 configMu 竞争。
// ─────────────────────────────────────────────────────────────────────────────

// FileCredentialStore 将 credentials 持久化到磁盘。
type FileCredentialStore struct {
	mu   sync.Mutex
	path string
	// The parsed file is cached and refreshed when stat's size/mtime changes.
	// The OAuth key-resolution path reads credentials on every materialize
	// (often 1 Hz), so re-reading and re-parsing credentials.json each time
	// was pure repeated disk I/O.
	cache        map[string]*StoredCredential
	cacheValid   bool
	cacheMissing bool
	cacheModTime time.Time
	cacheSize    int64
}

func cloneStoredCredential(cred *StoredCredential) *StoredCredential {
	if cred == nil {
		return nil
	}
	cp := *cred
	return &cp
}

func cloneCredentialMap(all map[string]*StoredCredential) map[string]*StoredCredential {
	cp := make(map[string]*StoredCredential, len(all)+1)
	for k, v := range all {
		cp[k] = v
	}
	return cp
}

// NewFileCredentialStore 创建一个文件存储。path 是 credentials.json 的完整路径。
func NewFileCredentialStore(path string) *FileCredentialStore {
	return &FileCredentialStore{path: path}
}

// DefaultCredentialStorePath 返回默认的 credentials.json 路径。
// 使用 DefaultBaseDir（~/.maclaw/）确保与 config.json 同目录。
func DefaultCredentialStorePath() string {
	// 延迟导入 maclawpath 避免循环依赖——直接用 home dir 拼接
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".", ".maclaw", "credentials.json")
	}
	return filepath.Join(home, ".maclaw", "credentials.json")
}

func (s *FileCredentialStore) Read(providerID string) (*StoredCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	all, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	cred, ok := all[providerID]
	if !ok {
		return nil, nil
	}
	// Return a private copy: callers treat Read as a snapshot, and a mutation
	// must not poison the cache or another reader's view.
	return cloneStoredCredential(cred), nil
}

func (s *FileCredentialStore) Modify(providerID string, fn func(old *StoredCredential) (*StoredCredential, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	all, err := s.loadLocked()
	if err != nil {
		return err
	}

	old := all[providerID] // 可能为 nil
	updated, err := fn(cloneStoredCredential(old))
	if err != nil {
		return err
	}

	// Callers may mutate the existing *StoredCredential in place and return
	// the same pointer. Pointer equality therefore cannot mean "no change".
	// Work on a map copy so a failed write cannot corrupt the cached snapshot.
	var next map[string]*StoredCredential
	if updated == nil {
		if old == nil {
			return nil
		}
		next = cloneCredentialMap(all)
		delete(next, providerID)
	} else {
		next = cloneCredentialMap(all)
		next[providerID] = cloneStoredCredential(updated)
	}
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.invalidateCacheLocked()
	return nil
}

func (s *FileCredentialStore) Delete(providerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	all, err := s.loadLocked()
	if err != nil {
		return err
	}
	if _, ok := all[providerID]; !ok {
		return nil // 不存在，no-op
	}
	next := cloneCredentialMap(all)
	delete(next, providerID)
	if err := s.saveLocked(next); err != nil {
		return err
	}
	s.invalidateCacheLocked()
	return nil
}

// loadLocked 从磁盘加载。文件不存在时返回空 map。
// 调用方必须持有 s.mu。命中未变化的缓存时不再读取或解析文件；外部进程
// 改写 credentials.json 会改变 size/mtime，下一次 Read 自动刷新。
func (s *FileCredentialStore) loadLocked() (map[string]*StoredCredential, error) {
	info, statErr := os.Stat(s.path)
	if statErr == nil {
		if s.cacheValid && !s.cacheMissing && s.cacheModTime.Equal(info.ModTime()) && s.cacheSize == info.Size() {
			return s.cache, nil
		}
	} else if os.IsNotExist(statErr) {
		if s.cacheValid && s.cacheMissing {
			return s.cache, nil
		}
		empty := make(map[string]*StoredCredential)
		s.cache = empty
		s.cacheValid = true
		s.cacheMissing = true
		s.cacheModTime = time.Time{}
		s.cacheSize = 0
		return empty, nil
	}

	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			empty := make(map[string]*StoredCredential)
			s.cache = empty
			s.cacheValid = true
			s.cacheMissing = true
			s.cacheModTime = time.Time{}
			s.cacheSize = 0
			return empty, nil
		}
		return nil, fmt.Errorf("read credentials file: %w", err)
	}
	var all map[string]*StoredCredential
	if len(data) == 0 {
		all = make(map[string]*StoredCredential)
	} else if err := json.Unmarshal(data, &all); err != nil {
		log.Printf("[credential-store] parse error (resetting): %v", err)
		all = make(map[string]*StoredCredential)
	}
	if all == nil {
		all = make(map[string]*StoredCredential)
	}
	s.cache = all
	if statErr == nil && info != nil {
		s.cacheValid = true
		s.cacheMissing = false
		s.cacheModTime = info.ModTime()
		s.cacheSize = info.Size()
	} else {
		s.cacheValid = false
		s.cacheMissing = false
	}
	return all, nil
}

// invalidateCacheLocked drops the cached snapshot after a write. The next
// read reloads and re-stamps from disk, so an external writer racing the save
// can never be hidden behind a stamp taken before it wrote.
func (s *FileCredentialStore) invalidateCacheLocked() {
	s.cache = nil
	s.cacheValid = false
	s.cacheMissing = false
	s.cacheModTime = time.Time{}
	s.cacheSize = 0
}

// saveLocked 原子写入磁盘（临时文件 + rename）。
// 调用方必须持有 s.mu。
func (s *FileCredentialStore) saveLocked(all map[string]*StoredCredential) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create credentials dir: %w", err)
	}

	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal credentials: %w", err)
	}

	// 原子写入：写临时文件 → rename
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return fmt.Errorf("write credentials tmp: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		os.Remove(tmp) //nolint:errcheck
		return fmt.Errorf("rename credentials: %w", err)
	}
	return nil
}

// ─────────────────────────────────────────────────────────────────────────────
// MigrateFromConfig — 从旧 config.json 迁移 credential 到 credential store
// ─────────────────────────────────────────────────────────────────────────────

// MigrationSource 包含从旧 config 中提取的 credential 信息。
type MigrationSource struct {
	ProviderID     string
	Type           string // "oauth" | "sso"
	AccessToken    string
	RawAccessToken string
	RefreshToken   string
	ExpiresAt      int64
	BaseURL        string
	Email          string
	ModelID        string
}

// MigrateFromConfig 将旧 config.json 中的 credential 迁移到 CredentialStore。
// 仅迁移 store 中尚不存在的 provider（不覆盖已有的）。
// 返回实际迁移的 provider 数量。
func MigrateFromConfig(store CredentialStore, sources []MigrationSource) int {
	migrated := 0
	for _, src := range sources {
		if src.AccessToken == "" {
			continue
		}
		existing, _ := store.Read(src.ProviderID)
		if existing != nil {
			continue // store 中已有，不覆盖
		}
		cred := &StoredCredential{
			Type:           src.Type,
			AccessToken:    src.AccessToken,
			RawAccessToken: src.RawAccessToken,
			RefreshToken:   src.RefreshToken,
			ExpiresAt:      src.ExpiresAt,
			BaseURL:        src.BaseURL,
			Email:          src.Email,
			ModelID:        src.ModelID,
		}
		if err := store.Modify(src.ProviderID, func(_ *StoredCredential) (*StoredCredential, error) {
			return cred, nil
		}); err != nil {
			log.Printf("[credential-store] migration failed for %s: %v", src.ProviderID, err)
			continue
		}
		migrated++
		log.Printf("[credential-store] migrated %s credential from config", src.ProviderID)
	}
	return migrated
}
