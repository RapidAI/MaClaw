package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	mcpProgressMethod  = "notifications/progress"
	mcpCancelledMethod = "notifications/cancelled"
	// mcpMaxProgressTokenExponentDigits caps the exponent literal of a numeric
	// progress token. math/big parses long decimal exponents quadratically, so
	// an untrusted token like 1e<millions of digits> would burn CPU even though
	// the value is never expanded.
	mcpMaxProgressTokenExponentDigits = 1024
	// mcpCancelTimeout bounds the best-effort notifications/cancelled request
	// sent after a caller cancels or times out an in-flight request.
	mcpCancelTimeout = 2 * time.Second
)

// ProgressNotification is one notifications/progress payload. ProgressToken
// carries the raw JSON string or number echoed by the server; callers must
// treat it as read-only.
type ProgressNotification struct {
	ProgressToken json.RawMessage
	Progress      float64
	Total         *float64
	Message       string
}

var mcpProgressTokenCounter atomic.Uint64

// nextMCPProgressToken returns a process-unique string token for one request.
// MCP requires a token to be unique among the requests in flight on a
// connection; a process-wide counter also keeps a late notification for an
// earlier timed-out request from matching a later call.
func nextMCPProgressToken() string {
	return "mcp-progress-" + strconv.FormatUint(mcpProgressTokenCounter.Add(1), 10)
}

// progressTokenKey canonicalizes a JSON-RPC progress token for comparison.
// MCP allows a string or a number; strings compare exactly and numbers compare
// by numeric value (so 1 and 1.0 are the same token). Null, booleans, objects
// and arrays are rejected.
func progressTokenKey(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", false
		}
		return "s:" + s, true
	}
	if trimmed[0] == '{' || trimmed[0] == '[' {
		return "", false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return "", false
	}
	number, ok := value.(json.Number)
	if !ok {
		return "", false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return "", false
	}
	text := strings.TrimSpace(number.String())
	key, ok := canonicalJSONNumberKey(text)
	if !ok {
		return "", false
	}
	return key, true
}

// canonicalJSONNumberKey returns a decimal-exact canonical form of a valid
// JSON number literal. Trailing zeros and exponent spellings collapse (1,
// 1.0 and 1e0 share one key) without float64 rounding, so large numeric tokens
// that differ by one never alias each other.
func canonicalJSONNumberKey(text string) (string, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}
	negative := false
	if text[0] == '-' {
		negative = true
		text = text[1:]
	}
	if text == "" {
		return "", false
	}
	mantissa := text
	exp := new(big.Int)
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		mantissa = text[:i]
		expText := text[i+1:]
		if expText == "" {
			return "", false
		}
		expDigits := expText
		if expDigits[0] == '+' || expDigits[0] == '-' {
			expDigits = expDigits[1:]
		}
		if expDigits == "" || len(expDigits) > mcpMaxProgressTokenExponentDigits {
			return "", false
		}
		if _, ok := exp.SetString(expText, 10); !ok {
			return "", false
		}
	}
	fracLen := 0
	if i := strings.IndexByte(mantissa, '.'); i >= 0 {
		fracLen = len(mantissa) - i - 1
		if fracLen == 0 {
			return "", false
		}
		mantissa = mantissa[:i] + mantissa[i+1:]
	}
	if mantissa == "" {
		return "", false
	}
	for i := 0; i < len(mantissa); i++ {
		if mantissa[i] < '0' || mantissa[i] > '9' {
			return "", false
		}
	}
	digits := strings.TrimLeft(mantissa, "0")
	if digits == "" {
		return "n:0", true
	}
	exp.Sub(exp, big.NewInt(int64(fracLen)))
	trimmed := strings.TrimRight(digits, "0")
	exp.Add(exp, big.NewInt(int64(len(digits)-len(trimmed))))
	sign := ""
	if negative {
		sign = "-"
	}
	return "n:" + sign + trimmed + "e" + exp.String(), true
}

// parseProgressNotification decodes notifications/progress params. A missing
// progress field or an invalid token makes the notification malformed.
func parseProgressNotification(params json.RawMessage) (ProgressNotification, bool) {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ProgressNotification{}, false
	}
	var body struct {
		ProgressToken json.RawMessage `json:"progressToken"`
		Progress      *float64        `json:"progress"`
		Total         *float64        `json:"total"`
		Message       string          `json:"message"`
	}
	if err := json.Unmarshal(trimmed, &body); err != nil {
		return ProgressNotification{}, false
	}
	if body.Progress == nil {
		return ProgressNotification{}, false
	}
	if _, ok := progressTokenKey(body.ProgressToken); !ok {
		return ProgressNotification{}, false
	}
	note := ProgressNotification{
		ProgressToken: append(json.RawMessage(nil), bytes.TrimSpace(body.ProgressToken)...),
		Progress:      *body.Progress,
		Message:       body.Message,
	}
	if body.Total != nil {
		total := *body.Total
		note.Total = &total
	}
	return note, true
}

// ProgressFromServerNotification decodes a ServerNotification as a
// notifications/progress notification. It reports false for any other method
// or malformed params, so hosts consuming OpenNotificationStream can reuse the
// same token rules as Client.CallTool.
func ProgressFromServerNotification(note ServerNotification) (ProgressNotification, bool) {
	if strings.TrimSpace(note.Method) != mcpProgressMethod {
		return ProgressNotification{}, false
	}
	return parseProgressNotification(note.Params)
}

func progressNotificationMatches(note ProgressNotification, token json.RawMessage) bool {
	tokenKey, ok := progressTokenKey(token)
	if !ok {
		return false
	}
	noteKey, ok := progressTokenKey(note.ProgressToken)
	return ok && noteKey == tokenKey
}

func mcpCancelParams(requestID int64, reason string) map[string]any {
	params := map[string]any{"requestId": requestID}
	if reason = strings.TrimSpace(reason); reason != "" {
		params["reason"] = reason
	}
	return params
}

// mcpCancelReason describes why an in-flight request was abandoned. When the
// caller's context is still live (a transport-level timeout expired) the
// fallback text is used.
func mcpCancelReason(ctx context.Context, fallback string) string {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err.Error()
		}
	}
	if fallback = strings.TrimSpace(fallback); fallback != "" {
		return fallback
	}
	return "canceled"
}

// mcpAbandonedRequestReason reports whether an HTTP request was abandoned
// because the caller's context ended, the HTTP client hit its own deadline, or
// the underlying transport timed out. Ordinary response, protocol and
// shutdown errors return false so they never trigger a cancellation
// notification.
func mcpAbandonedRequestReason(ctx context.Context, cause error) (string, bool) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err.Error(), true
		}
	}
	if cause != nil {
		if errors.Is(cause, context.DeadlineExceeded) {
			return "timeout", true
		}
		if errors.Is(cause, context.Canceled) {
			return "context canceled", true
		}
		var netErr net.Error
		if errors.As(cause, &netErr) && netErr.Timeout() {
			return "timeout", true
		}
	}
	return "", false
}
