package rdprelay

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/hkdf"
)

// Structured machine-readable error codes shared by Hub, rdprelay, and guiapp.
const (
	ErrCodeUnauthorized     = "ERR_RELAY_AUTH_FAILED"
	ErrCodeTicketExpired    = "ERR_TICKET_EXPIRED"
	ErrCodeWeakPassword     = "ERR_WEAK_PASSWORD"
	ErrCodeCapacityFull     = "ERR_RELAY_CAPACITY_FULL"
	ErrCodeRoomSlotTaken    = "ERR_ROOM_SLOT_TAKEN"
	ErrCodePairTimeout      = "ERR_RELAY_PAIR_TIMEOUT"
	ErrCodeUnreachable      = "ERR_RELAY_UNREACHABLE"
	ErrCodeAlreadyPublic    = "ERR_RELAY_ALREADY_PUBLIC"
	ErrCodeVersionConflict  = "ERR_PASSWORD_VERSION_CONFLICT"
	ErrCodeUnsupportedProto = "ERR_UNSUPPORTED_PROTOCOL"
)

// Ticket roles.
const (
	RoleHost     = "host"
	RoleViewer   = "viewer"
	RoleObserver = "observer" // view-only viewer; input frames dropped in relay
)

// Permissions carried inside tickets.
const (
	PermView    = "view"
	PermOperate = "operate"
)

// MinPasswordLength enforces minimum entropy for user-chosen relay passwords.
const MinPasswordLength = 12

// Argon2id parameters (memory-hard KDF against offline brute force).
const (
	argonTime    uint32 = 1
	argonMemory  uint32 = 64 * 1024 // 64 MiB
	argonThreads uint8  = 1
	argonKeyLen  uint32 = 32
)

const (
	hkdfInfoAdmin  = "maclaw-rdprelay-admin-v1"
	hkdfInfoTicket = "maclaw-rdprelay-ticket-v1"
	hkdfInfoRotate = "maclaw-rdprelay-rotate-v1"
)

// HTTP headers for admin control-plane HMAC authentication.
const (
	HeaderRelayAuth      = "X-Relay-Auth"
	HeaderRelayTimestamp = "X-Relay-Timestamp"
	HeaderRelayNonce     = "X-Relay-Nonce"
)

// DefaultTicketTTL bounds initial WebSocket handshake validity.
// Established connections remain alive beyond TTL.
const DefaultTicketTTL = 5 * time.Minute

// DerivedKeys holds domain-separated subkeys derived from a relay's master key.
type DerivedKeys struct {
	Master []byte
	Admin  []byte
	Ticket []byte
	Rotate []byte
}

// ValidatePassword checks minimum length rules for a relay register password.
func ValidatePassword(password string) error {
	if len(strings.TrimSpace(password)) < MinPasswordLength {
		return fmt.Errorf("%s: password must be at least %d characters", ErrCodeWeakPassword, MinPasswordLength)
	}
	return nil
}

// GeneratePassword returns a high-entropy random register password (24 chars
// formatted as rdpr_xxxx-xxxx-xxxx-xxxx-xxxx).
func GeneratePassword() (string, error) {
	const alphabet = "23456789abcdefghjkmnpqrstuvwxyz"
	raw := make([]byte, 20)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", err
	}
	var b strings.Builder
	b.Grow(32)
	b.WriteString("rdpr_")
	for i, v := range raw {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(alphabet[int(v)%len(alphabet)])
	}
	return b.String(), nil
}

// GenerateSalt returns a 16-byte random salt encoded as lowercase hex.
func GenerateSalt() (string, error) {
	b := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// DeriveMasterKey stretches registerPassword using Argon2id and saltHex.
func DeriveMasterKey(registerPassword, saltHex string) ([]byte, error) {
	salt, err := hex.DecodeString(strings.TrimSpace(saltHex))
	if err != nil || len(salt) < 8 {
		return nil, errors.New("rdprelay: invalid kdf_salt")
	}
	mk := argon2.IDKey([]byte(registerPassword), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return mk, nil
}

// DeriveSubkeys derives domain-separated Admin, Ticket, and Rotate subkeys via HKDF-SHA256.
func DeriveSubkeys(masterKey []byte, saltHex string) (DerivedKeys, error) {
	if len(masterKey) < 16 {
		return DerivedKeys{}, errors.New("rdprelay: invalid master key")
	}
	salt, err := hex.DecodeString(strings.TrimSpace(saltHex))
	if err != nil || len(salt) < 8 {
		return DerivedKeys{}, errors.New("rdprelay: invalid kdf_salt")
	}
	expand := func(info string) ([]byte, error) {
		r := hkdf.New(sha256.New, masterKey, salt, []byte(info))
		out := make([]byte, 32)
		if _, err := io.ReadFull(r, out); err != nil {
			return nil, err
		}
		return out, nil
	}
	admin, err := expand(hkdfInfoAdmin)
	if err != nil {
		return DerivedKeys{}, err
	}
	ticket, err := expand(hkdfInfoTicket)
	if err != nil {
		return DerivedKeys{}, err
	}
	rotate, err := expand(hkdfInfoRotate)
	if err != nil {
		return DerivedKeys{}, err
	}
	return DerivedKeys{Master: masterKey, Admin: admin, Ticket: ticket, Rotate: rotate}, nil
}

// DeriveAllKeys runs Argon2id + HKDF-SHA256 from registerPassword and saltHex.
func DeriveAllKeys(registerPassword, saltHex string) (DerivedKeys, error) {
	mk, err := DeriveMasterKey(registerPassword, saltHex)
	if err != nil {
		return DerivedKeys{}, err
	}
	return DeriveSubkeys(mk, saltHex)
}

// KeyCache caches DerivedKeys per password_version so Argon2id runs only once
// per password change rather than on every request.
type KeyCache struct {
	mu      sync.RWMutex
	version int
	keys    DerivedKeys
}

// Get returns cached keys if version matches.
func (c *KeyCache) Get(version int) (DerivedKeys, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.version == version && len(c.keys.Admin) == 32 {
		return c.keys, true
	}
	return DerivedKeys{}, false
}

// Set stores derived keys for version.
func (c *KeyCache) Set(version int, keys DerivedKeys) {
	c.mu.Lock()
	c.version = version
	c.keys = keys
	c.mu.Unlock()
}

// HashPassword produces a salted SHA-256 hex digest for fast equality checks.
func HashPassword(password, saltHex string) string {
	h := sha256.New()
	h.Write([]byte(saltHex))
	h.Write([]byte{0})
	h.Write([]byte(password))
	return hex.EncodeToString(h.Sum(nil))
}

// RelayTicket is signed by Hub using K_ticket and verified statelessly by rdprelay.
type RelayTicket struct {
	RoomID     string `json:"room_id"`
	GrantID    string `json:"grant_id"`
	Role       string `json:"role"`       // host | viewer | observer
	Permission string `json:"permission"` // view | operate
	PwdVer     int    `json:"pwd_ver"`
	ExpUnixMS  int64  `json:"exp_ms"`
}

// SignTicket signs t using ticketKey (HMAC-SHA256).
func SignTicket(ticketKey []byte, t RelayTicket) (string, error) {
	if len(ticketKey) < 16 || strings.TrimSpace(t.RoomID) == "" || strings.TrimSpace(t.Role) == "" {
		return "", errors.New(ErrCodeUnauthorized)
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, ticketKey)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

// VerifyTicket validates token against ticketKey, expiration, and minimum password version.
func VerifyTicket(ticketKey []byte, token string, currentPwdVer int, now time.Time) (RelayTicket, error) {
	payload, sigStr, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok || payload == "" || sigStr == "" || len(ticketKey) < 16 {
		return RelayTicket{}, errors.New(ErrCodeUnauthorized)
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigStr)
	if err != nil {
		return RelayTicket{}, errors.New(ErrCodeUnauthorized)
	}
	mac := hmac.New(sha256.New, ticketKey)
	mac.Write([]byte(payload))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return RelayTicket{}, errors.New(ErrCodeUnauthorized)
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return RelayTicket{}, errors.New(ErrCodeUnauthorized)
	}
	var t RelayTicket
	if err := json.Unmarshal(raw, &t); err != nil {
		return RelayTicket{}, errors.New(ErrCodeUnauthorized)
	}
	if t.ExpUnixMS > 0 && now.UnixMilli() >= t.ExpUnixMS {
		return RelayTicket{}, errors.New(ErrCodeTicketExpired)
	}
	if currentPwdVer > 0 && t.PwdVer < currentPwdVer {
		return RelayTicket{}, errors.New(ErrCodeUnauthorized)
	}
	return t, nil
}

// AdminMAC computes the HMAC-SHA256 hex signature for admin control-plane requests.
func AdminMAC(adminKey []byte, method, path, timestamp, nonce string, body []byte) string {
	bodySum := sha256.Sum256(body)
	mac := hmac.New(sha256.New, adminKey)
	mac.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	mac.Write([]byte("\n"))
	mac.Write([]byte(strings.TrimSpace(path)))
	mac.Write([]byte("\n"))
	mac.Write([]byte(strings.TrimSpace(timestamp)))
	mac.Write([]byte("\n"))
	mac.Write([]byte(strings.TrimSpace(nonce)))
	mac.Write([]byte("\n"))
	mac.Write([]byte(hex.EncodeToString(bodySum[:])))
	return hex.EncodeToString(mac.Sum(nil))
}

// EqualMAC compares two hex HMAC signatures in constant time.
func EqualMAC(a, b string) bool {
	if a == "" || b == "" || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.ToLower(a)), []byte(strings.ToLower(b))) == 1
}

// EncryptWithKey seals plaintext using AES-256-GCM. Returns (ciphertext, nonce).
func EncryptWithKey(key, plaintext []byte) ([]byte, []byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	ct := gcm.Seal(nil, nonce, plaintext, nil)
	return ct, nonce, nil
}

// DecryptWithKey opens ciphertext sealed with EncryptWithKey.
func DecryptWithKey(key, ciphertext, nonce []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nonce, ciphertext, nil)
}

// NonceGuard prevents replay attacks on admin API requests within a +/-60s window.
type NonceGuard struct {
	mu     sync.Mutex
	seen   map[string]int64 // nonce -> unix seconds
	window time.Duration
}

// NewNonceGuard creates a replay guard with the given validity window.
func NewNonceGuard(window time.Duration) *NonceGuard {
	if window <= 0 {
		window = 60 * time.Second
	}
	return &NonceGuard{
		seen:   make(map[string]int64),
		window: window,
	}
}

// Accept validates timestampStr and nonce, rejecting stale or replayed requests.
func (g *NonceGuard) Accept(timestampStr, nonce string, now time.Time) bool {
	ts, err := strconv.ParseInt(strings.TrimSpace(timestampStr), 10, 64)
	if err != nil {
		return false
	}
	nonce = strings.TrimSpace(nonce)
	if len(nonce) < 8 || len(nonce) > 128 {
		return false
	}
	nowSec := now.Unix()
	winSec := int64(g.window.Seconds())
	if ts < nowSec-winSec || ts > nowSec+winSec {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	// Lazy purge of expired nonces.
	if len(g.seen) > 1024 {
		cutoff := nowSec - winSec
		for k, v := range g.seen {
			if v < cutoff {
				delete(g.seen, k)
			}
		}
	}
	if _, exists := g.seen[nonce]; exists {
		return false
	}
	g.seen[nonce] = ts
	return true
}
