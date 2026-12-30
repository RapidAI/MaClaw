package guiapp

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// knownProviderErrorCodes lists fixed machine-readable protocol error codes
// surfaced by Hub and upstream providers. Do not add natural-language phrases.
var knownProviderErrorCodes = []string{
	"llm_endpoint_user_rate_limited",
	"llm_model_forbidden",
	"no active model service entitlement",
	"content_policy",
	"unsupported_country",
	"permission_error",
	"insufficient_quota",
	"quota_exceeded",
	"invalid_api_key",
}

func sanitizeEndpointHost(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u == nil {
		return ""
	}
	return strings.TrimSpace(u.Host)
}

func extractHTTPStatusFromErrorText(text string) int {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return 0
	}
	for _, prefix := range []string{"http ", "status code ", "status="} {
		idx := 0
		for {
			pos := strings.Index(lower[idx:], prefix)
			if pos < 0 {
				break
			}
			start := idx + pos + len(prefix)
			if start+3 <= len(lower) {
				codeStr := lower[start : start+3]
				if code, err := strconv.Atoi(codeStr); err == nil && code >= 400 && code <= 599 {
					return code
				}
			}
			idx = start
		}
	}
	return 0
}

func extractProtocolErrorCodeFromText(text string) string {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return ""
	}
	for _, code := range knownProviderErrorCodes {
		if strings.Contains(lower, code) {
			return code
		}
	}
	return ""
}

func extractEndpointHostFromErrorText(text string) string {
	for _, scheme := range []string{"https://", "http://"} {
		idx := strings.Index(strings.ToLower(text), scheme)
		if idx < 0 {
			continue
		}
		rest := text[idx:]
		end := strings.IndexAny(rest, " \"'\t\r\n)")
		if end > 0 {
			rest = rest[:end]
		}
		if host := sanitizeEndpointHost(rest); host != "" {
			return host
		}
	}
	return ""
}

func resolveSubAgentErrorClass(res *CodingSubAgentResult) llm.LLMErrorClass {
	if res == nil {
		return llm.LLMErrorUnknown
	}
	if res.ErrorClass != "" {
		return res.ErrorClass
	}
	switch {
	case res.HTTPStatus == 401:
		return llm.LLMErrorAuth
	case res.HTTPStatus == 402:
		return llm.LLMErrorQuota
	case res.HTTPStatus == 403:
		return llm.LLMErrorPermission
	case res.HTTPStatus == 429:
		return llm.LLMErrorRateLimit
	case res.HTTPStatus == 408:
		return llm.LLMErrorStreamTimeout
	case res.HTTPStatus >= 500 && res.HTTPStatus <= 599:
		return llm.LLMErrorServerBusy
	}
	return llm.ClassifyLLMErrorText(res.Error)
}

func populateSubAgentProviderErrorMeta(res *CodingSubAgentResult, cfg corelib.MaclawLLMConfig) {
	if res == nil {
		return
	}
	if res.HTTPStatus == 0 {
		res.HTTPStatus = extractHTTPStatusFromErrorText(res.Error)
	}
	if res.ErrorCode == "" {
		res.ErrorCode = extractProtocolErrorCodeFromText(res.Error)
	}
	if res.ErrorClass == "" {
		res.ErrorClass = resolveSubAgentErrorClass(res)
	}
	if strings.TrimSpace(res.EndpointHost) == "" {
		if host := extractEndpointHostFromErrorText(res.Error); host != "" {
			res.EndpointHost = host
		} else {
			res.EndpointHost = sanitizeEndpointHost(cfg.URL)
		}
	}
	if strings.TrimSpace(res.RouteModel) == "" {
		res.RouteModel = strings.TrimSpace(cfg.Model)
	}
}

func formatSubAgentProviderErrorDetail(res *CodingSubAgentResult) string {
	if res == nil {
		return ""
	}
	parts := make([]string, 0, 6)
	status := res.HTTPStatus
	if status == 0 {
		status = extractHTTPStatusFromErrorText(res.Error)
	}
	if status > 0 {
		parts = append(parts, fmt.Sprintf("HTTP %d", status))
	}
	code := strings.TrimSpace(res.ErrorCode)
	if code == "" {
		code = extractProtocolErrorCodeFromText(res.Error)
	}
	if code != "" {
		parts = append(parts, "code="+code)
	}
	cls := resolveSubAgentErrorClass(res)
	if cls != "" && cls != llm.LLMErrorUnknown {
		parts = append(parts, "class="+string(cls))
	}
	host := strings.TrimSpace(res.EndpointHost)
	if host == "" {
		host = extractEndpointHostFromErrorText(res.Error)
	}
	if host != "" {
		parts = append(parts, "endpoint="+host)
	}
	if model := strings.TrimSpace(res.RouteModel); model != "" {
		parts = append(parts, "model="+model)
	}
	if res.RetryAttempts > 0 {
		parts = append(parts, fmt.Sprintf("retries=%d", res.RetryAttempts))
	}
	if res.ElapsedMs > 0 {
		parts = append(parts, fmt.Sprintf("elapsed=%dms", res.ElapsedMs))
	}
	if res.FallbackAttempted {
		if res.FallbackErrorClass != "" {
			parts = append(parts, "fallback="+string(res.FallbackErrorClass))
		} else {
			parts = append(parts, "fallback=attempted")
		}
	}
	return strings.Join(parts, " / ")
}

func formatTransientProviderPauseMessage(res *CodingSubAgentResult) string {
	cls := resolveSubAgentErrorClass(res)
	var base string
	switch cls {
	case llm.LLMErrorRateLimit:
		base = codingExecText(
			"The model service is rate-limited and the retry budget was spent. Send 继续 to resume this step.",
			"模型服务触发限流，重试后仍失败，本步骤已暂停。请稍后发送「继续」从本步骤恢复执行。",
			"模型服務觸發限流，重試後仍失敗，本步驟已暫停。請稍後傳送「繼續」從本步驟恢復執行。",
		)
	case llm.LLMErrorNetwork:
		base = codingExecText(
			"The model endpoint could not be reached over the network after retries. Check network/VPN/proxy, then send 继续 to resume this step.",
			"模型服务网络连接失败（请检查网络/VPN/代理），重试后仍失败，本步骤已暂停。发送「继续」可从本步骤恢复执行。",
			"模型服務網路連線失敗（請檢查網路/VPN/代理），重試後仍失敗，本步驟已暫停。傳送「繼續」可從本步驟恢復執行。",
		)
	case llm.LLMErrorStreamIdle, llm.LLMErrorStreamTimeout:
		base = codingExecText(
			"The model response timed out after retries. Consider narrowing context or splitting the step, then send 继续 to resume.",
			"模型响应超时，重试后仍失败，本步骤已暂停。可考虑缩减上下文或拆分步骤后发送「继续」恢复执行。",
			"模型回應逾時，重試後仍失敗，本步驟已暫停。可考慮縮減上下文或拆分步驟後傳送「繼續」恢復執行。",
		)
	default:
		base = codingExecText(
			"The model service was temporarily unreachable and the retry budget was spent. Send 继续 to resume this step.",
			"模型服务暂时不可达，重试后仍失败，本步骤已暂停。发送「继续」可从本步骤恢复执行。",
			"模型服務暫時不可達，重試後仍失敗，本步驟已暫停。傳送「繼續」可從本步驟恢復執行。",
		)
	}
	if detail := formatSubAgentProviderErrorDetail(res); detail != "" {
		return base + " (" + detail + ")"
	}
	return base
}
