package mrdp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// DataGrantTicket is issued by the HubBus control plane for short-lived direct
// data-plane access to desktopd's MRDP/2 gateway.
type DataGrantTicket struct {
	TicketID  string `json:"tid"`
	TenantID  string `json:"tenant_id"`
	UserID    string `json:"user_id"`
	DisplayID string `json:"display_id"`
	BotKey    string `json:"bot_key,omitempty"`
	Role      string `json:"role"` // human | bot | observer
	ExpUnixMS int64  `json:"exp_ms"`
}

var (
	ErrTicketMalformed = errors.New(ErrUnauthorized)
	ErrTicketBadSig    = errors.New(ErrUnauthorized)
	ErrTicketExpiredErr = errors.New(ErrTicketExpired)
)

// SignTicket signs a DataGrantTicket using HMAC-SHA256.
func SignTicket(secret []byte, t DataGrantTicket) (string, error) {
	if len(secret) == 0 || t.TenantID == "" || t.UserID == "" || t.DisplayID == "" || t.Role == "" {
		return "", ErrTicketMalformed
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

// VerifyTicket validates a signed DataGrantTicket in constant time.
func VerifyTicket(secret []byte, token string, now time.Time) (DataGrantTicket, error) {
	payload, sigStr, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok || payload == "" || sigStr == "" || len(secret) == 0 {
		return DataGrantTicket{}, ErrTicketMalformed
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigStr)
	if err != nil {
		return DataGrantTicket{}, ErrTicketMalformed
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	expected := mac.Sum(nil)
	if !hmac.Equal(sig, expected) {
		return DataGrantTicket{}, ErrTicketBadSig
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return DataGrantTicket{}, ErrTicketMalformed
	}
	var t DataGrantTicket
	if err := json.Unmarshal(raw, &t); err != nil {
		return DataGrantTicket{}, ErrTicketMalformed
	}
	if t.ExpUnixMS > 0 && now.UnixMilli() >= t.ExpUnixMS {
		return DataGrantTicket{}, ErrTicketExpiredErr
	}
	return t, nil
}

// TokenDigest returns the SHA-256 hex digest of a bearer token so maps can be
// keyed by digest rather than raw secret bytes (matches desktopd/mcp.go).
// Empty or whitespace-only tokens return "" so callers fail closed instead of
// treating sha256("") as a valid credential.
func TokenDigest(token string) string {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

// EqualTokenDigest compares a raw token against an expected SHA-256 hex digest
// in constant time. Empty tokens or empty expected digests always return false.
func EqualTokenDigest(token, expectedDigest string) bool {
	trimmed := strings.TrimSpace(token)
	exp := strings.TrimSpace(expectedDigest)
	if trimmed == "" || exp == "" {
		return false
	}
	got := sha256.Sum256([]byte(trimmed))
	want, err := hex.DecodeString(exp)
	if err != nil || len(want) != len(got) {
		return false
	}
	return hmac.Equal(got[:], want)
}
