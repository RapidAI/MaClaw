package mrdp

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
)

// RedactUINodes masks password input values in place before leaving maclaw-rdpd.
// Uses structured input_type / role enums only (never natural language keywords).
func RedactUINodes(nodes []UINode) []UINode {
	if len(nodes) == 0 {
		return nodes
	}
	out := make([]UINode, len(nodes))
	for i, n := range nodes {
		if isPasswordNode(n) {
			n.Value = ""
			n.Redacted = true
		}
		out[i] = n
	}
	return out
}

func isPasswordNode(n UINode) bool {
	if strings.EqualFold(n.InputType, "password") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(n.Role)) {
	case "password", "password_text", "role_password_text":
		return true
	default:
		return false
	}
}

// ContentSHA256 returns the lowercase hex SHA-256 digest of data.
func ContentSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ShouldSkipClipboardEcho returns true when a clipboard update originated from
// the same session or carries identical content hash as the last applied write.
func ShouldSkipClipboardEcho(sessionID, lastSHA string, msg ClipboardMessage) bool {
	if sessionID != "" && msg.OriginSessionID == sessionID {
		return true
	}
	if lastSHA != "" && msg.ContentSHA256 != "" && msg.ContentSHA256 == lastSHA {
		return true
	}
	return false
}

// ValidateClipboardSize enforces channel payload limits by MIME prefix.
func ValidateClipboardSize(mime string, size int) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/") {
		if size > MaxClipboardImage {
			return ErrPayloadTooLarge
		}
		return ""
	}
	if size > MaxClipboardText {
		return ErrPayloadTooLarge
	}
	return ""
}

// SanitizeDropFilename strips directory components and rejects traversal names.
func SanitizeDropFilename(raw string) (string, string) {
	name := strings.TrimSpace(raw)
	if name == "" || strings.ContainsRune(name, '\x00') || strings.ContainsAny(name, `/\`) {
		return "", ErrFilePathInvalid
	}
	base := filepath.Base(name)
	if base == "." || base == ".." || base == "" {
		return "", ErrFilePathInvalid
	}
	return base, ""
}
