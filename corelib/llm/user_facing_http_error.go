package llm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const userFacingDetailMaxRunes = 300

// ErrOfficialOwnerUnreachable is returned when official LLM traffic must stay
// on a tenant-bound HubCenter node that Hub cannot reach.
var ErrOfficialOwnerUnreachable = errors.New("official hubcenter owner unreachable")

// ErrOfficialGatewayTimeout is returned when the bound HubCenter node answered
// through its reverse proxy with a non-JSON 502/503/504. The process may still
// be up; the proxy gave up waiting for response headers.
var ErrOfficialGatewayTimeout = errors.New("official hubcenter gateway timeout")

// Redact common secret-like key=value pairs from user-visible error detail.
var secretLikeFieldRe = regexp.MustCompile(`(?i)(api[_-]?key|authorization|bearer|token|secret|password)\s*[:=]\s*\S+`)

// UserFacingError returns a clear, non-sensitive message for UI display.
// HTTPStatusError keeps Error() body-free (logs must not echo raw upstream bodies);
// this helper re-reads structured Hub/provider fields from Body and prefers
// actionable detail over opaque "HTTP N: body_len=M".
func UserFacingError(err error) string {
	return UserFacingErrorWithProvider(err, "")
}

// UserFacingErrorWithProvider is UserFacingError with a named provider in
// generic (non-Hub-code) messages.
func UserFacingErrorWithProvider(err error, providerName string) string {
	if err == nil {
		return ""
	}
	if msg := ProviderErrorMessage(err); msg != "" {
		return msg
	}
	if errors.Is(err, ErrOfficialGatewayTimeout) {
		return officialGatewayTimeoutMessage(err.Error())
	}
	if errors.Is(err, ErrOfficialOwnerUnreachable) {
		return officialOwnerUnreachableMessage
	}
	var httpErr *HTTPStatusError
	_ = errors.As(err, &httpErr)
	if httpErr != nil && len(bytes.TrimSpace(httpErr.Body)) > 0 {
		if msg := UserFacingHTTPStatusWithProvider(httpErr.StatusCode, httpErr.Body, providerName); msg != "" {
			return msg
		}
	}
	if body := extractJSONObjectFromText(err.Error()); len(body) > 0 {
		status := 0
		if httpErr != nil {
			status = httpErr.StatusCode
		}
		if msg := UserFacingHTTPStatusWithProvider(status, body, providerName); msg != "" {
			return msg
		}
	}
	if httpErr != nil {
		if msg := UserFacingHTTPStatusWithProvider(httpErr.StatusCode, httpErr.Body, providerName); msg != "" {
			return msg
		}
		if msg := classifyOfficialGatewayTimeout(httpErr.Error()); msg != "" {
			return msg
		}
		if msg := classifyOfficialOwnerUnreachable(httpErr.Error()); msg != "" {
			return msg
		}
		return httpErr.Error()
	}
	if msg := classifyOfficialGatewayTimeout(err.Error()); msg != "" {
		return msg
	}
	if msg := classifyOfficialOwnerUnreachable(err.Error()); msg != "" {
		return msg
	}
	if msg := classifyDailyBillingQuotaError(err, providerName); msg != "" {
		return msg
	}
	if msg := classifyUnresolvableEndpoint(err); msg != "" {
		return msg
	}
	return err.Error()
}

const officialOwnerUnreachableMessage = "官方模型当前绑定的节点不可达，请稍后重试"

// unresolvableEndpointMessage names the one thing the person can act on:
// the model address does not resolve from this machine. The bare transport
// text ("no such host") leaks a resolver address and reads like a network
// glitch, while the real cause is usually an address that only exists on
// another network — a LAN-only model gateway reached from the cloud.
const unresolvableEndpointMessage = "模型地址无法解析（DNS 查不到该主机）。请确认该地址在当前这台机器上可达：内网地址在云端是连不通的，可改用官方模型或一个公网可达的地址。"

// classifyUnresolvableEndpoint maps a name-resolution failure to the plain
// sentence above. It returns "" for every other error, so the caller keeps
// its own wording.
func classifyUnresolvableEndpoint(err error) string {
	if err == nil {
		return ""
	}
	if !IsUnresolvableEndpoint(err) {
		return ""
	}
	return unresolvableEndpointMessage
}

func officialGatewayTimeoutMessage(msg string) string {
	nodeID := gatewayTimeoutNodeID(msg)
	status := gatewayTimeoutStatus(msg)
	if nodeID == "" {
		if status == http.StatusGatewayTimeout {
			return "官方模型响应超时，请稍后重试"
		}
		return "官方模型暂时没有返回响应，请稍后重试"
	}
	if status == http.StatusGatewayTimeout || status == 0 {
		return fmt.Sprintf("官方模型节点 %s 响应超时，请稍后重试", nodeID)
	}
	return fmt.Sprintf("官方模型节点 %s 暂时没有返回响应，请稍后重试", nodeID)
}

func gatewayTimeoutNodeID(msg string) string {
	const marker = "tenant bound to node "
	lower := strings.ToLower(msg)
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return ""
	}
	rest := strings.TrimSpace(msg[idx+len(marker):])
	end := len(rest)
	for i, r := range rest {
		if r == ' ' || r == ',' || r == ';' {
			end = i
			break
		}
	}
	nodeID := strings.TrimSpace(rest[:end])
	if nodeID == "" || nodeID == "unknown" {
		return ""
	}
	if strings.Contains(nodeID, "://") || strings.Contains(nodeID, ".") {
		return ""
	}
	return nodeID
}

func gatewayTimeoutStatus(msg string) int {
	const marker = "gateway status "
	idx := strings.Index(strings.ToLower(msg), marker)
	if idx < 0 {
		return 0
	}
	rest := strings.TrimSpace(msg[idx+len(marker):])
	n := 0
	for _, r := range rest {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func classifyOfficialGatewayTimeout(msg string) string {
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "gateway timeout") || strings.Contains(lower, "gateway status") {
		return officialGatewayTimeoutMessage(msg)
	}
	return ""
}

func classifyOfficialOwnerUnreachable(msg string) string {
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "tenant bound to node") && strings.Contains(lower, "unreachable") {
		return officialOwnerUnreachableMessage
	}
	if strings.Contains(lower, "tenant bound to another node") && strings.Contains(lower, "unreachable") {
		return officialOwnerUnreachableMessage
	}
	return ""
}

// UserFacingHTTPStatus maps an LLM HTTP status + response body to a user message.
func UserFacingHTTPStatus(statusCode int, body []byte) string {
	return UserFacingHTTPStatusWithProvider(statusCode, body, "")
}

// UserFacingHTTPStatusWithProvider is like UserFacingHTTPStatus but names the
// configured provider in generic (non-Hub-code) messages.
func UserFacingHTTPStatusWithProvider(statusCode int, body []byte, providerName string) string {
	provider := strings.TrimSpace(providerName)
	if provider == "" {
		provider = "模型服务"
	}

	fields := extractLLMErrorFields(body)
	if msg := classifyStructuredCode(fields, statusCode, provider); msg != "" {
		return msg
	}

	code, typ, msg := fields.Code, fields.Type, fields.Message
	bodyLower := strings.ToLower(string(body))
	msgLower := strings.ToLower(msg)

	switch {
	case strings.Contains(msgLower, "no active model service entitlement"):
		return "当前账号没有可用的模型服务权益，请开通模型服务、检查订阅状态，或切换其他模型提供方 (HTTP 403)"
	case code == "insufficient_quota" || typ == "insufficient_quota" ||
		strings.Contains(strings.ToLower(code), "insufficient_quota") ||
		strings.Contains(msgLower, "insufficient_quota"):
		return fmt.Sprintf("%s 账号额度不足，请检查账单、付费计划或切换提供方 (insufficient_quota)", provider)
	case typ == "overloaded_error" || strings.Contains(strings.ToLower(typ), "overloaded") ||
		strings.Contains(bodyLower, "overloaded_error") || strings.Contains(bodyLower, `"overloaded`):
		return fmt.Sprintf("%s 服务器超载，请稍后再试 (overloaded)", provider)
	case typ == "ModelError" || strings.EqualFold(typ, "model_error") ||
		strings.Contains(msgLower, "free promotion has ended"):
		// OpenCode Zen returns HTTP 401 ModelError when a listed model is no
		// longer usable on the current plan. That is not an invalid API key.
		if strings.Contains(msgLower, "free promotion has ended") {
			return fmt.Sprintf("%s 当前模型免费活动已结束，请更换其他模型后再检测保存", provider)
		}
		return withDetail(fmt.Sprintf("%s 当前模型不可用，请更换模型后再试", provider), msg, body)
	}

	switch {
	case statusCode == http.StatusBadRequest:
		return withDetail(fmt.Sprintf("%s 请求无效 (HTTP 400)", provider), msg, body)
	case statusCode == http.StatusUnauthorized:
		return withDetail(fmt.Sprintf("%s 认证失败，API Key 无效或已过期，请重新登录 (HTTP 401)", provider), msg, body)
	case statusCode == http.StatusPaymentRequired:
		return withDetail(fmt.Sprintf("%s 支付或额度问题，请检查账户余额与订阅 (HTTP 402)", provider), msg, body)
	case statusCode == http.StatusForbidden:
		return withDetail(fmt.Sprintf("%s 拒绝访问，账号可能被限制、额度不足或无权使用该模型 (HTTP 403)", provider), msg, body)
	case statusCode == http.StatusNotFound:
		return withDetail(fmt.Sprintf("%s 接口或模型不存在 (HTTP 404)", provider), msg, body)
	case statusCode == http.StatusRequestTimeout:
		return withDetail(fmt.Sprintf("%s 请求超时，请稍后重试 (HTTP 408)", provider), msg, body)
	case statusCode == http.StatusTooManyRequests:
		if strings.Contains(bodyLower, "rate_limit") || strings.Contains(strings.ToLower(code), "rate") {
			return withDetail(fmt.Sprintf("%s API 请求频率超限，请稍后再试 (rate_limit)", provider), msg, body)
		}
		return withDetail(fmt.Sprintf("%s API 请求过于频繁，请稍后再试 (HTTP 429)", provider), msg, body)
	case statusCode == http.StatusBadGateway:
		return withDetail("API 网关错误，上游服务不可用，请稍后再试 (HTTP 502)", msg, body)
	case statusCode == http.StatusServiceUnavailable:
		return withDetail("API 服务暂时不可用，请稍后再试 (HTTP 503)", msg, body)
	case statusCode == http.StatusGatewayTimeout:
		return withDetail("API 网关超时，上游响应过慢，请稍后再试 (HTTP 504)", msg, body)
	case statusCode >= 500:
		return withDetail(fmt.Sprintf("API 服务器错误，请稍后再试 (HTTP %d)", statusCode), msg, body)
	case statusCode > 0:
		return withDetail(fmt.Sprintf("%s API 错误 (HTTP %d)", provider, statusCode), msg, body)
	default:
		if msg != "" {
			return summarizeUserFacingMessage(msg)
		}
		return safeBodySnippet(body)
	}
}

// llmErrorFields are the structured bits we safely surface from error bodies.
type llmErrorFields struct {
	Code              string
	Type              string
	Message           string
	RetryAfterSeconds int64
	RetryAfterAt      string
}

func withDetail(base, msg string, body []byte) string {
	detail := summarizeUserFacingMessage(msg)
	if detail == "" {
		detail = safeBodySnippet(body)
	}
	if detail == "" || strings.Contains(base, detail) {
		return base
	}
	return base + "：" + detail
}

// ClassifyHubErrorBody parses Hub LLM denial JSON and returns a user-facing message.
func ClassifyHubErrorBody(body []byte) string {
	return classifyStructuredCode(extractLLMErrorFields(body), 0, "模型服务")
}

// classifyStructuredCode maps Hub/provider machine codes to UI text.
// Returns empty when code is not a known structured denial.
func classifyStructuredCode(f llmErrorFields, statusCode int, provider string) string {
	code := strings.TrimSpace(f.Code)
	// Hub codes win when both are present. A daily-billing denial often has
	// no Hub code: the machine code is "110", or only the provider sentence
	// survived. That check has to run before the empty-code return, or an
	// HTTP body with just the sentence falls through to a generic status line.
	if code != "" {
		if msg := ClassifyHubServiceError(code, f.Message, f.RetryAfterSeconds, f.RetryAfterAt); msg != "" {
			return msg
		}
	}
	if msg := dailyBillingQuotaMessage(code, f.Message, provider); msg != "" {
		return msg
	}
	if code == "" {
		return ""
	}

	detail := summarizeUserFacingMessage(f.Message)
	switch code {
	case "LLM_MODEL_FORBIDDEN":
		return "当前账号没有可用的模型服务权益，请开通模型服务、检查订阅状态，或切换其他模型提供方 (HTTP 403)"
	case "LLM_MODEL_NOT_FOUND":
		if detail != "" {
			return fmt.Sprintf("模型不可用：%s (HTTP %d)", detail, statusOr(statusCode, http.StatusNotFound))
		}
		return fmt.Sprintf("请求的模型未授权或不存在 (HTTP %d)", statusOr(statusCode, http.StatusNotFound))
	case "LLM_ENDPOINT_USER_RATE_LIMITED":
		// The queue that timed out belongs to the Hub, not to a provider. The
		// route behind it can be any upstream, so no brand may be named here.
		if retry := formatHubRetryText(f.RetryAfterSeconds, f.RetryAfterAt); retry != "" {
			return "Hub 请求过快，排队已超时，请约 " + retry + " 后重试。"
		}
		return "Hub 请求过快，本地排队已超时，请稍后再试。"
	case "LLM_ENDPOINT_USER_RATE_LIMIT_WAIT_CANCELED":
		return "请求在 Hub 限流排队等待时被取消。"
	case "LLM_PROVIDER_QUEUE_FULL":
		return "上游队列已满，请稍后再试。"
	case "LLM_PROVIDER_QUEUE_TIMEOUT":
		return "上游排队等待超时，请稍后再试。"
	case "LLM_ENDPOINT_CONCURRENCY_FULL":
		return "网关并发已满，请稍后再试。"
	case "LLM_UPSTREAM_AUTH_FAILED", "LLM_OFFICIAL_AUTH_FAILED":
		if detail != "" {
			return detail
		}
		return "上游模型认证失败，请检查服务商 API Key 或联系管理员"
	case "LLM_UPSTREAM_RATE_LIMITED", "LLM_OFFICIAL_RATE_LIMITED":
		if detail != "" {
			return detail
		}
		return "上游模型限流，请稍后再试"
	case "LLM_UPSTREAM_FAILED":
		if detail != "" {
			return detail
		}
		return "上游模型服务暂时不可用，请稍后再试"
	case "LLM_OFFICIAL_UNAVAILABLE":
		if detail != "" {
			return detail
		}
		return "MaClaw 官方服务暂时不可用，请稍后再试"
	case "LLM_OFFICIAL_AUTHORIZATION_DENIED":
		if detail != "" {
			return detail
		}
		return "MaClaw 官方拒绝了当前租户授权，请检查 Hub 授权状态"
	case "TENANT_BOUND_TO_NODE":
		return "官方模型正在切换服务节点，请稍后重试"
	}

	// Other LLM_* machine codes: prefer server message, else code+status.
	if strings.HasPrefix(code, "LLM_") {
		if detail != "" {
			return detail
		}
		if statusCode > 0 {
			return fmt.Sprintf("%s 错误 %s (HTTP %d)", provider, code, statusCode)
		}
		return fmt.Sprintf("%s 错误 %s", provider, code)
	}
	return ""
}

// hubServiceSubject names what a Hub service denial is actually about: the
// tenant's own Hub service quota. These codes are decided by the Hub's own
// credit gate, before any upstream is contacted, so the route behind them can
// be any provider. The builtin official route forwards to a HubCenter pool
// that multiplexes third-party upstreams, which is why naming a provider
// brand here used to be wrong as often as it was right.
const hubServiceSubject = "Hub 服务"

// ClassifyHubServiceError maps Hub LLM service denial codes to clear UI text.
// The subject stays brand-neutral on purpose: a service denial is about the
// tenant's Hub quota, not about an upstream provider.
func ClassifyHubServiceError(code, message string, retryAfterSeconds int64, retryAfterAt string) string {
	switch strings.TrimSpace(code) {
	case "LLM_SERVICE_PERIOD_LIMITED":
		if retry := formatHubRetryText(retryAfterSeconds, retryAfterAt); retry != "" {
			return hubServiceSubject + "周期限流：当前周期额度已用尽，约 " + retry + " 后恢复。"
		}
		return hubServiceSubject + "周期限流：当前周期额度已用尽。"
	case "LLM_SERVICE_CREDITS_EXHAUSTED":
		return hubServiceSubject + "额度已用尽：请兑换额度或切换其他模型提供方。"
	case "LLM_SERVICE_GRANT_QUEUED":
		if retry := formatHubRetryText(retryAfterSeconds, retryAfterAt); retry != "" {
			return hubServiceSubject + "授权尚未生效：约 " + retry + " 后生效。"
		}
		return hubServiceSubject + "授权尚未生效，请稍后再试。"
	case "LLM_SERVICE_GRANT_EXPIRED":
		return hubServiceSubject + "授权已过期：请兑换新的授权额度或切换其他模型提供方。"
	case "LLM_SERVICE_CREDITS_REQUIRED":
		return hubServiceSubject + "需要有效额度：请兑换额度或切换其他模型提供方。"
	case "LLM_SERVICE_CREDITS_INSUFFICIENT_FOR_REQUEST":
		// This code answers with HTTP 403, so a reader that only looks at
		// the status hears "forbidden" and blames the key. The credits are
		// what ran out; say so.
		return hubServiceSubject + "本次请求额度不足：请兑换额度或切换其他模型提供方。"
	}
	if strings.HasPrefix(code, "LLM_SERVICE_") && strings.TrimSpace(message) != "" {
		return summarizeUserFacingMessage(message)
	}
	return ""
}

func statusOr(status, fallback int) int {
	if status > 0 {
		return status
	}
	return fallback
}

func extractJSONObjectFromText(text string) []byte {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	i := strings.IndexByte(text, '{')
	if i < 0 {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(text[i:]))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil || len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	return append([]byte(nil), raw...)
}

func extractLLMErrorFields(body []byte) llmErrorFields {
	var out llmErrorFields
	if len(body) == 0 {
		return out
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		// SDK-prefixed body: "... {json}"
		if i := strings.IndexByte(string(body), '{'); i > 0 {
			return extractLLMErrorFields(body[i:])
		}
		return out
	}

	out.Code = mapCode(payload, "code")
	out.Type = mapString(payload, "type")
	out.Message = firstNonEmpty(
		mapString(payload, "message"),
		mapString(payload, "msg"),
		mapString(payload, "detail"),
		mapString(payload, "error_description"),
		mapString(payload, "error_msg"),
	)
	out.RetryAfterAt = mapString(payload, "retry_after_at")
	out.RetryAfterSeconds = anyToInt64(payload["retry_after_seconds"])

	switch errVal := payload["error"].(type) {
	case map[string]any:
		if out.Code == "" {
			out.Code = mapCode(errVal, "code")
		}
		// Anthropic: outer type="error", nested error.type is the real class.
		if nestedType := mapString(errVal, "type"); nestedType != "" && (out.Type == "" || out.Type == "error") {
			out.Type = nestedType
		}
		if out.Message == "" {
			out.Message = mapString(errVal, "message")
		}
	case string:
		if out.Message == "" {
			out.Message = strings.TrimSpace(errVal)
		}
	}
	return out
}

func mapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

func mapCode(m map[string]any, key string) string {
	if text := mapString(m, key); text != "" {
		return text
	}
	if m == nil {
		return ""
	}
	switch n := m[key].(type) {
	case float64:
		if n == float64(int64(n)) {
			return strconv.FormatInt(int64(n), 10)
		}
		return strconv.FormatFloat(n, 'f', -1, 64)
	case json.Number:
		return n.String()
	default:
		return ""
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func anyToInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	case string:
		parsed, _ := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return parsed
	default:
		return 0
	}
}

// HubRetryWait is how long a Hub denial asked the caller to wait.
// A body with no clock returns 0. now is the moment the denial was read.
func HubRetryWait(body []byte, now time.Time) time.Duration {
	fields := extractLLMErrorFields(body)
	if fields.RetryAfterSeconds > 0 {
		return time.Duration(fields.RetryAfterSeconds) * time.Second
	}
	if fields.RetryAfterAt == "" {
		return 0
	}
	retryAt, err := time.Parse(time.RFC3339, fields.RetryAfterAt)
	if err != nil {
		return 0
	}
	wait := retryAt.Sub(now)
	if wait <= 0 {
		return 0
	}
	return wait
}

func formatHubRetryText(seconds int64, retryAfterAt string) string {
	if seconds <= 0 && retryAfterAt != "" {
		if retryAt, err := time.Parse(time.RFC3339, retryAfterAt); err == nil {
			seconds = int64((time.Until(retryAt) + time.Second - 1) / time.Second)
		}
	}
	if seconds <= 0 {
		return ""
	}
	if seconds < 60 {
		return fmt.Sprintf("%d 秒", seconds)
	}
	minutes := (seconds + 59) / 60
	if minutes < 60 {
		return fmt.Sprintf("%d 分钟", minutes)
	}
	hours := (minutes + 59) / 60
	if hours < 24 {
		return fmt.Sprintf("%d 小时", hours)
	}
	days := (hours + 23) / 24
	return fmt.Sprintf("%d 天", days)
}

// classifyDailyBillingQuotaError maps Qoder's daily billing cap (machine code
// 110) to the sentence the assistant already shows for an LLM failure.
// Streams keep the code on UpstreamModelError. Older paths only kept it
// inside a sentence, so those sentences are still recognized.
func classifyDailyBillingQuotaError(err error, providerName string) string {
	if err == nil {
		return ""
	}
	var upstream *UpstreamModelError
	if errors.As(err, &upstream) && upstream != nil {
		if msg := dailyBillingQuotaMessage(upstream.Code, upstream.Message, providerName); msg != "" {
			return msg
		}
	}
	return dailyBillingQuotaMessage("", err.Error(), providerName)
}

func dailyBillingQuotaMessage(code, message, provider string) string {
	if !isDailyBillingQuota(code, message) {
		return ""
	}
	name := strings.TrimSpace(provider)
	if name == "" || name == "模型服务" {
		if strings.Contains(message, "Qoder") {
			name = "Qoder"
		} else {
			name = "模型服务"
		}
	}
	return name + " 日调用额度已用尽，请明日再试或切换其他模型提供方。"
}

func isDailyBillingQuota(code, message string) bool {
	if strings.TrimSpace(code) == "110" {
		return true
	}
	if strings.Contains(strings.ToLower(message), "billing daily count exceeded") {
		return true
	}
	// Stream transport writes "上游错误 (110)"; the connection check writes
	// "聊天被上游拒绝 (110)". Both drop the typed code and keep this token.
	return qoderCodeToken(message, "上游错误 (110)") || qoderCodeToken(message, "聊天被上游拒绝 (110)")
}

func qoderCodeToken(message, marker string) bool {
	rest := message
	for {
		idx := strings.Index(rest, marker)
		if idx < 0 {
			return false
		}
		after := rest[idx+len(marker):]
		if after == "" || after[0] < '0' || after[0] > '9' {
			return true
		}
		rest = after
	}
}

func summarizeUserFacingMessage(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return ""
	}
	msg = secretLikeFieldRe.ReplaceAllString(msg, "[redacted]")
	msg = strings.Join(strings.Fields(msg), " ")
	runes := []rune(msg)
	if len(runes) > userFacingDetailMaxRunes {
		return string(runes[:userFacingDetailMaxRunes]) + "…"
	}
	return msg
}

// safeBodySnippet returns a short, redacted snippet only for JSON-ish error
// payloads when structured field extraction missed a usable message.
func safeBodySnippet(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	s := strings.TrimSpace(string(body))
	lower := strings.ToLower(s)
	if strings.Contains(lower, "<html") || strings.Contains(lower, "<!doctype") ||
		strings.Contains(lower, "<head>") || strings.Contains(lower, "<center>") {
		return ""
	}
	if !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "[") {
		return ""
	}
	if !strings.Contains(lower, "message") && !strings.Contains(lower, "error") && !strings.Contains(lower, "detail") {
		return ""
	}
	s = secretLikeFieldRe.ReplaceAllString(s, "[redacted]")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) > userFacingDetailMaxRunes {
		return string(runes[:userFacingDetailMaxRunes]) + "…"
	}
	return s
}
