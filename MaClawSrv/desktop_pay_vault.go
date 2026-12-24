package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// desktopPayVaultDir is the 0700 directory storing AES-256-GCM encrypted
// payment passwords per owner. main.go initializes it from dataRoot.
var desktopPayVaultDir string

const (
	payRetentionPending = "pending"
	payRetentionOnce    = "once"
	payRetentionDay     = "day"
	payRetentionWeek    = "week"
	payRetentionMonth   = "month"
)

var (
	payVaultMu  sync.Mutex
	payVaultNow = time.Now
	// payVaultMem caches records when desktopPayVaultDir is empty (e.g. unit tests).
	payVaultMem = map[string]payVaultRecord{}
	// payVaultFallbackKey is an in-process key used only when both
	// MACLAW_TOKEN_SECRET and desktopPayVaultDir are unset (tests).
	payVaultFallbackKeyOnce sync.Once
	payVaultFallbackKey     []byte
)

type payVaultRecord struct {
	Ciphertext string    `json:"ciphertext"`
	Retention  string    `json:"retention"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	UsedCount  int       `json:"used_count,omitempty"`
}

// payVaultStatus is the safe, secret-free metadata view exposed to tools/LLM.
type payVaultStatus struct {
	HasPassword bool      `json:"has_password"`
	Retention   string    `json:"retention,omitempty"`
	NeedsTTL    bool      `json:"needs_retention,omitempty"`
	ExpiresAt   time.Time `json:"expires_at,omitempty"`
	Expired     bool      `json:"expired,omitempty"`
}

func normalizePayRetention(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "once", "1", "一次", "一次（本次用完即删）", "单次", "仅一次", "用完即删":
		return payRetentionOnce, true
	case "day", "1d", "24h", "一天", "1天", "一日":
		return payRetentionDay, true
	case "week", "7d", "1w", "一周", "1周", "一星期", "7天":
		return payRetentionWeek, true
	case "month", "30d", "1m", "一月", "1月", "一个月", "1个月", "30天":
		return payRetentionMonth, true
	default:
		if strings.Contains(s, "一次") || strings.Contains(s, "单次") {
			return payRetentionOnce, true
		}
		if strings.Contains(s, "一天") || strings.Contains(s, "1天") {
			return payRetentionDay, true
		}
		if strings.Contains(s, "一周") || strings.Contains(s, "1周") || strings.Contains(s, "7天") {
			return payRetentionWeek, true
		}
		if strings.Contains(s, "一月") || strings.Contains(s, "一个月") || strings.Contains(s, "30天") {
			return payRetentionMonth, true
		}
		return "", false
	}
}

func payRetentionLabel(retention string) string {
	switch retention {
	case payRetentionOnce:
		return "一次（用完即删）"
	case payRetentionDay:
		return "一天"
	case payRetentionWeek:
		return "一周"
	case payRetentionMonth:
		return "一月"
	case payRetentionPending:
		return "待确认保留期限"
	default:
		return retention
	}
}

func payRetentionDuration(retention string) time.Duration {
	switch retention {
	case payRetentionPending:
		return 1 * time.Hour
	case payRetentionOnce:
		// Safety upper bound if the one-time password is never actually used.
		return 24 * time.Hour
	case payRetentionDay:
		return 24 * time.Hour
	case payRetentionWeek:
		return 7 * 24 * time.Hour
	case payRetentionMonth:
		return 30 * 24 * time.Hour
	default:
		return 1 * time.Hour
	}
}

func payVaultKeyLocked() ([]byte, error) {
	if secret := strings.TrimSpace(os.Getenv("MACLAW_TOKEN_SECRET")); secret != "" {
		sum := sha256.Sum256([]byte(secret + "|maclaw-pay-vault-v1"))
		return sum[:], nil
	}
	dir := strings.TrimSpace(desktopPayVaultDir)
	if dir != "" {
		keyPath := filepath.Join(dir, "vault.key")
		if raw, err := os.ReadFile(keyPath); err == nil && len(raw) == 32 {
			return raw, nil
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		key := make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, key); err != nil {
			return nil, err
		}
		tmp := keyPath + ".tmp"
		if err := os.WriteFile(tmp, key, 0o600); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp, keyPath); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
		return key, nil
	}
	payVaultFallbackKeyOnce.Do(func() {
		key := make([]byte, 32)
		_, _ = io.ReadFull(rand.Reader, key)
		payVaultFallbackKey = key
	})
	return payVaultFallbackKey, nil
}

func payVaultEncrypt(plaintext string, key []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func payVaultDecrypt(encoded string, key []byte) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("invalid vault ciphertext")
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func payVaultFilePath(owner string) string {
	dir := strings.TrimSpace(desktopPayVaultDir)
	if dir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(owner)))
	return filepath.Join(dir, hex.EncodeToString(sum[:16])+".vault.json")
}

func payVaultLoadLocked(owner string) (payVaultRecord, bool) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return payVaultRecord{}, false
	}
	if path := payVaultFilePath(owner); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return payVaultRecord{}, false
		}
		var rec payVaultRecord
		if json.Unmarshal(raw, &rec) != nil || strings.TrimSpace(rec.Ciphertext) == "" {
			return payVaultRecord{}, false
		}
		return rec, true
	}
	rec, ok := payVaultMem[owner]
	return rec, ok
}

func payVaultSaveLocked(owner string, rec payVaultRecord) error {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return errors.New("missing owner")
	}
	if path := payVaultFilePath(owner); path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		body, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, body, 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		return nil
	}
	payVaultMem[owner] = rec
	return nil
}

func payVaultDeleteLocked(owner string) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return
	}
	if path := payVaultFilePath(owner); path != "" {
		_ = os.Remove(path)
	}
	delete(payVaultMem, owner)
}

// normalizePayVaultSite canonicalizes a shopping site name or URL to a stable
// site key (e.g. "jd.com", "taobao.com", "pinduoduo.com") so each shopping
// platform stores its own payment password independently.
func normalizePayVaultSite(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	switch {
	case strings.Contains(s, "jd.com") || strings.Contains(s, "京东"):
		return "jd.com"
	case strings.Contains(s, "taobao.com") || strings.Contains(s, "tmall.com") || strings.Contains(s, "alipay.com") || strings.Contains(s, "淘宝") || strings.Contains(s, "天猫"):
		return "taobao.com"
	case strings.Contains(s, "pinduoduo.com") || strings.Contains(s, "yangkeduo.com") || strings.Contains(s, "拼多多"):
		return "pinduoduo.com"
	case strings.Contains(s, "meituan.com") || strings.Contains(s, "美团"):
		return "meituan.com"
	case strings.Contains(s, "ele.me") || strings.Contains(s, "饿了么"):
		return "ele.me"
	case strings.Contains(s, "suning.com") || strings.Contains(s, "苏宁"):
		return "suning.com"
	case strings.Contains(s, "vip.com") || strings.Contains(s, "唯品会"):
		return "vip.com"
	case strings.Contains(s, "amazon.") || strings.Contains(s, "亚马逊"):
		return "amazon.com"
	}
	// Extract host from URL if present.
	if idx := strings.Index(s, "://"); idx >= 0 {
		s = s[idx+3:]
	}
	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}
	if idx := strings.IndexByte(s, ':'); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimPrefix(s, "www.")
	if strings.Contains(s, ".") && !strings.ContainsAny(s, " \t\r\n") {
		return s
	}
	return ""
}

func payVaultSiteLabel(site string) string {
	switch normalizePayVaultSite(site) {
	case "jd.com":
		return "京东"
	case "taobao.com":
		return "淘宝/天猫"
	case "pinduoduo.com":
		return "拼多多"
	case "meituan.com":
		return "美团"
	case "ele.me":
		return "饿了么"
	case "suning.com":
		return "苏宁易购"
	case "vip.com":
		return "唯品会"
	case "amazon.com":
		return "亚马逊"
	case "":
		return ""
	default:
		return normalizePayVaultSite(site)
	}
}

// desktopPayVaultScopeKey scopes a vault entry to (owner, site) when site is
// known, so different shopping sites keep separate payment passwords.
func desktopPayVaultScopeKey(owner, site string) string {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return ""
	}
	if s := normalizePayVaultSite(site); s != "" {
		return owner + "::site::" + s
	}
	return owner
}

// desktopPayVaultStore encrypts and stores a user's payment password.
// When retention is empty, it defaults to "pending" until the user chooses
// 一次/一天/一周/一月. The plaintext is never logged or returned.
func desktopPayVaultStore(owner, password, retention string) error {
	owner = strings.TrimSpace(owner)
	password = strings.TrimSpace(password)
	if owner == "" {
		return errors.New("missing payment vault owner")
	}
	if password == "" || strings.ContainsAny(password, "\r\n\x00") || len([]rune(password)) > 128 {
		return errors.New("invalid payment password")
	}
	if retention == "" {
		retention = payRetentionPending
	} else if norm, ok := normalizePayRetention(retention); ok {
		retention = norm
	} else if retention != payRetentionPending {
		return fmt.Errorf("invalid retention: %s", retention)
	}
	payVaultMu.Lock()
	defer payVaultMu.Unlock()
	key, err := payVaultKeyLocked()
	if err != nil {
		return err
	}
	ciphertext, err := payVaultEncrypt(password, key)
	if err != nil {
		return err
	}
	now := payVaultNow()
	rec := payVaultRecord{
		Ciphertext: ciphertext,
		Retention:  retention,
		CreatedAt:  now,
		UpdatedAt:  now,
		ExpiresAt:  now.Add(payRetentionDuration(retention)),
		UsedCount:  0,
	}
	return payVaultSaveLocked(owner, rec)
}

// desktopPayVaultSetRetention updates the retention period of a stored payment
// password (once / day / week / month).
func desktopPayVaultSetRetention(owner, rawRetention string) (payVaultStatus, error) {
	retention, ok := normalizePayRetention(rawRetention)
	if !ok {
		return payVaultStatus{}, errors.New("retention must be one of: once(一次), day(一天), week(一周), month(一月)")
	}
	payVaultMu.Lock()
	defer payVaultMu.Unlock()
	rec, found := payVaultLoadLocked(owner)
	if !found {
		return payVaultStatus{}, errors.New("no payment password stored")
	}
	now := payVaultNow()
	if !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
		payVaultDeleteLocked(owner)
		return payVaultStatus{Expired: true}, errors.New("stored payment password already expired")
	}
	rec.Retention = retention
	rec.UpdatedAt = now
	rec.ExpiresAt = now.Add(payRetentionDuration(retention))
	if err := payVaultSaveLocked(owner, rec); err != nil {
		return payVaultStatus{}, err
	}
	return payVaultStatus{
		HasPassword: true,
		Retention:   rec.Retention,
		NeedsTTL:    false,
		ExpiresAt:   rec.ExpiresAt,
	}, nil
}

// desktopPayVaultStatus returns the non-sensitive status of the owner's vault.
func desktopPayVaultStatus(owner string) payVaultStatus {
	payVaultMu.Lock()
	defer payVaultMu.Unlock()
	rec, found := payVaultLoadLocked(owner)
	if !found {
		return payVaultStatus{}
	}
	now := payVaultNow()
	if !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
		payVaultDeleteLocked(owner)
		return payVaultStatus{Expired: true}
	}
	return payVaultStatus{
		HasPassword: true,
		Retention:   rec.Retention,
		NeedsTTL:    rec.Retention == payRetentionPending,
		ExpiresAt:   rec.ExpiresAt,
	}
}

// desktopPayVaultClear removes any stored payment password for owner.
func desktopPayVaultClear(owner string) {
	payVaultMu.Lock()
	defer payVaultMu.Unlock()
	payVaultDeleteLocked(owner)
}

// desktopPayVaultCheckout retrieves the decrypted payment password for immediate
// CDP insertion. It returns (password, retention, error). If retention is "once",
// the caller MUST call desktopPayVaultMarkUsed after filling so it is burned.
func desktopPayVaultCheckout(owner string) (string, string, error) {
	payVaultMu.Lock()
	defer payVaultMu.Unlock()
	rec, found := payVaultLoadLocked(owner)
	if !found {
		return "", "", errors.New("payment password not stored")
	}
	now := payVaultNow()
	if !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
		payVaultDeleteLocked(owner)
		return "", "", errors.New("payment password expired")
	}
	key, err := payVaultKeyLocked()
	if err != nil {
		return "", "", err
	}
	plain, err := payVaultDecrypt(rec.Ciphertext, key)
	if err != nil || strings.TrimSpace(plain) == "" {
		return "", "", errors.New("failed to decrypt payment password")
	}
	return plain, rec.Retention, nil
}

// desktopPayVaultMarkUsed records one payment fill. If the password was stored
// with retention="once", it is immediately deleted from disk and memory.
func desktopPayVaultMarkUsed(owner string) (burned bool) {
	payVaultMu.Lock()
	defer payVaultMu.Unlock()
	rec, found := payVaultLoadLocked(owner)
	if !found {
		return false
	}
	if rec.Retention == payRetentionOnce {
		payVaultDeleteLocked(owner)
		return true
	}
	rec.UsedCount++
	rec.UpdatedAt = payVaultNow()
	_ = payVaultSaveLocked(owner, rec)
	return false
}
