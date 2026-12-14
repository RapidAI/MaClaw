// Package llmreason names the reason a model request was refused for a
// limit: a rate limit, an exhausted quota, a grant that is not active yet.
//
// It is a leaf package on purpose. The failure receipts live in
// corelib/desktopbot, which cannot import corelib/llm (that would close a
// cycle through corelib and corelib/scheduler), and the watchdog receipt
// lives in MaClawSrv. Both have to be able to say "the model was refusing",
// so the vocabulary they share lives here, with no dependency of its own.
package llmreason

import (
	"sort"
	"strings"
)

// Foreground reason codes for a model route that is limited, out of credit,
// or waiting on a grant.
//
// A limit is not an outage: the endpoint answers, the person simply cannot
// get an answer right now. The old wording said "服务暂时不可用" and the
// person had no way to tell a broken provider from an empty quota, so a
// denied request looked like a dead service. These codes are the stable
// vocabulary the GUI status row, the chat retry rows and the failure
// receipts all speak, so one denial is named the same way everywhere.
const (
	// ReasonRateLimited is a plain rate limit: too many requests, with no
	// quota behind it.
	ReasonRateLimited = "rate_limited"
	// ReasonQuotaExhausted is a Hub service quota that is used up for the
	// current period.
	ReasonQuotaExhausted = "quota_exhausted"
	// ReasonCreditsInsufficient is a request that does not fit into the
	// credits that are left.
	ReasonCreditsInsufficient = "credits_insufficient"
	// ReasonCreditsRequired is a request that needs a grant with credits.
	ReasonCreditsRequired = "credits_required"
	// ReasonGrantExpired is an authorization that has run out.
	ReasonGrantExpired = "grant_expired"
	// ReasonGrantQueued is an authorization that has not taken effect yet.
	ReasonGrantQueued = "grant_queued"
	// ReasonProviderRateLimited is the upstream provider's own limit.
	ReasonProviderRateLimited = "provider_rate_limited"
	// ReasonQueueFull is a full provider queue or a full gateway.
	ReasonQueueFull = "queue_full"
)

// Reason is a stable machine code plus the sentence a person can act on.
// Detail never carries an endpoint address, a credential or a raw body.
type Reason struct {
	Code   string
	Detail string
}

// codeForMachineCode maps a Hub or provider machine code to the foreground
// code.
var codeForMachineCode = map[string]string{
	"LLM_SERVICE_PERIOD_LIMITED":                  ReasonQuotaExhausted,
	"LLM_SERVICE_CREDITS_EXHAUSTED":               ReasonQuotaExhausted,
	"LLM_SERVICE_CREDITS_INSUFFICIENT_FOR_REQUEST": ReasonCreditsInsufficient,
	"LLM_SERVICE_CREDITS_REQUIRED":                ReasonCreditsRequired,
	"LLM_SERVICE_GRANT_EXPIRED":                   ReasonGrantExpired,
	"LLM_SERVICE_GRANT_QUEUED":                    ReasonGrantQueued,
	"LLM_ENDPOINT_USER_RATE_LIMITED":              ReasonRateLimited,
	"LLM_PROVIDER_QUEUE_FULL":                     ReasonQueueFull,
	"LLM_PROVIDER_QUEUE_TIMEOUT":                  ReasonQueueFull,
	"LLM_ENDPOINT_CONCURRENCY_FULL":               ReasonQueueFull,
	"LLM_UPSTREAM_RATE_LIMITED":                   ReasonProviderRateLimited,
	"LLM_OFFICIAL_RATE_LIMITED":                   ReasonProviderRateLimited,
}

// detailForMachineCode is the cause name for each machine code. The full
// user-facing sentence (with the advice and the recovery time) is built
// elsewhere; this is the short cause that fits a status row and a receipt.
var detailForMachineCode = map[string]string{
	"LLM_SERVICE_PERIOD_LIMITED":                  "Hub 服务周期限流：当前周期额度已用尽",
	"LLM_SERVICE_CREDITS_EXHAUSTED":               "Hub 服务额度已用尽",
	"LLM_SERVICE_CREDITS_INSUFFICIENT_FOR_REQUEST": "Hub 服务本次请求额度不足",
	"LLM_SERVICE_CREDITS_REQUIRED":                "Hub 服务需要有效额度",
	"LLM_SERVICE_GRANT_EXPIRED":                   "Hub 服务授权已过期",
	"LLM_SERVICE_GRANT_QUEUED":                    "Hub 服务授权尚未生效",
	"LLM_ENDPOINT_USER_RATE_LIMITED":              "Hub 请求过快，请稍后再试",
	"LLM_PROVIDER_QUEUE_FULL":                     "上游队列已满，请稍后再试",
	"LLM_PROVIDER_QUEUE_TIMEOUT":                  "上游排队等待超时，请稍后再试",
	"LLM_ENDPOINT_CONCURRENCY_FULL":               "网关并发已满，请稍后再试",
	"LLM_UPSTREAM_RATE_LIMITED":                   "上游模型限流，请稍后再试",
	"LLM_OFFICIAL_RATE_LIMITED":                   "上游模型限流，请稍后再试",
}

// textRules match the rendered Chinese sentence of a denial.
//
// The machine code is gone by then: the user-facing error layer replaces it
// with a sentence for the person, so the failure receipt and the watchdog
// only ever hold text. The order matters — "周期限流" also contains
// "额度已用尽", and the more specific rule has to win.
var textRules = []struct {
	needle string
	code   string
	detail string
}{
	{"周期限流", ReasonQuotaExhausted, "Hub 服务周期限流：当前周期额度已用尽"},
	{"额度已用尽", ReasonQuotaExhausted, "Hub 服务额度已用尽"},
	{"本次请求额度不足", ReasonCreditsInsufficient, "Hub 服务本次请求额度不足"},
	{"需要有效额度", ReasonCreditsRequired, "Hub 服务需要有效额度"},
	{"授权已过期", ReasonGrantExpired, "Hub 服务授权已过期"},
	{"授权尚未生效", ReasonGrantQueued, "Hub 服务授权尚未生效"},
	{"请求过快", ReasonRateLimited, "Hub 请求过快，请稍后再试"},
	{"队列已满", ReasonQueueFull, "上游队列已满，请稍后再试"},
	{"排队等待超时", ReasonQueueFull, "上游排队等待超时，请稍后再试"},
	{"并发已满", ReasonQueueFull, "网关并发已满，请稍后再试"},
	{"上游模型限流", ReasonProviderRateLimited, "上游模型限流，请稍后再试"},
	{"账号额度不足", ReasonCreditsInsufficient, "模型服务账号额度不足，请检查账单或切换模型"},
	{"请求过于频繁", ReasonRateLimited, "模型服务 API 请求过于频繁，请稍后再试"},
	{"频率超限", ReasonRateLimited, "模型服务 API 请求频率超限，请稍后再试"},
}

// machineCodes is the sorted code list, so a line that carries more than one
// code always resolves to the same one.
var machineCodes = func() []string {
	codes := make([]string, 0, len(codeForMachineCode))
	for code := range codeForMachineCode {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes
}()

// BareRateLimitDetail is the cause name for a 429 that named no cause.
const BareRateLimitDetail = "模型服务 API 请求过于频繁，请稍后再试"

// ForMachineCode names the reason behind a Hub or provider machine code.
func ForMachineCode(code string) (Reason, bool) {
	code = strings.TrimSpace(code)
	if code == "" {
		return Reason{}, false
	}
	reasonCode, ok := codeForMachineCode[code]
	if !ok {
		return Reason{}, false
	}
	detail := detailForMachineCode[code]
	if detail == "" {
		detail = "模型服务限流或额度不足，请稍后再试"
	}
	return Reason{Code: reasonCode, Detail: detail}, true
}

// ForCode returns the reason behind a foreground code.
func ForCode(code string) (Reason, bool) {
	switch strings.TrimSpace(code) {
	case ReasonRateLimited:
		return Reason{Code: ReasonRateLimited, Detail: BareRateLimitDetail}, true
	case ReasonQuotaExhausted:
		return Reason{Code: ReasonQuotaExhausted, Detail: "Hub 服务额度已用尽"}, true
	case ReasonCreditsInsufficient:
		return Reason{Code: ReasonCreditsInsufficient, Detail: "Hub 服务本次请求额度不足"}, true
	case ReasonCreditsRequired:
		return Reason{Code: ReasonCreditsRequired, Detail: "Hub 服务需要有效额度"}, true
	case ReasonGrantExpired:
		return Reason{Code: ReasonGrantExpired, Detail: "Hub 服务授权已过期"}, true
	case ReasonGrantQueued:
		return Reason{Code: ReasonGrantQueued, Detail: "Hub 服务授权尚未生效"}, true
	case ReasonProviderRateLimited:
		return Reason{Code: ReasonProviderRateLimited, Detail: "上游模型限流，请稍后再试"}, true
	case ReasonQueueFull:
		return Reason{Code: ReasonQueueFull, Detail: "上游队列已满，请稍后再试"}, true
	}
	return Reason{}, false
}

// ClassifyText names the limit inside an already rendered line.
//
// It is the text-only entry point: the failure receipt and the watchdog see
// the error after it was written for a person, with the machine code gone.
func ClassifyText(text string) (Reason, bool) {
	t := strings.TrimSpace(text)
	if t == "" {
		return Reason{}, false
	}
	if code := findMachineCode(t); code != "" {
		if reason, ok := ForMachineCode(code); ok {
			return reason, true
		}
	}
	for _, rule := range textRules {
		if strings.Contains(t, rule.needle) {
			return Reason{Code: rule.code, Detail: rule.detail}, true
		}
	}
	if strings.Contains(t, "HTTP 429") || strings.Contains(t, "(429)") {
		return Reason{Code: ReasonRateLimited, Detail: BareRateLimitDetail}, true
	}
	return Reason{}, false
}

// IsReasonCode reports whether a code belongs to the limit vocabulary. The
// GUI reads a code from the profile health record and needs to know whether
// it is a limit before it labels the row.
func IsReasonCode(code string) bool {
	_, ok := ForCode(code)
	return ok
}

// findMachineCode returns the limit machine code a line carries.
func findMachineCode(text string) string {
	for _, code := range machineCodes {
		if strings.Contains(text, code) {
			return code
		}
	}
	return ""
}
