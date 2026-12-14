package llm

import (
	"errors"
	"net/http"

	"github.com/RapidAI/CodeClaw/corelib/llmreason"
)

// LimitReason is a stable machine code plus the sentence a person can act on.
// The vocabulary itself lives in corelib/llmreason: the failure receipts
// cannot import this package, and both have to name one denial the same way.
type LimitReason = llmreason.Reason

// The foreground codes, re-exported so a caller of this package does not
// need a second import.
const (
	ReasonRateLimited         = llmreason.ReasonRateLimited
	ReasonQuotaExhausted      = llmreason.ReasonQuotaExhausted
	ReasonCreditsInsufficient = llmreason.ReasonCreditsInsufficient
	ReasonCreditsRequired     = llmreason.ReasonCreditsRequired
	ReasonGrantExpired        = llmreason.ReasonGrantExpired
	ReasonGrantQueued         = llmreason.ReasonGrantQueued
	ReasonProviderRateLimited = llmreason.ReasonProviderRateLimited
	ReasonQueueFull           = llmreason.ReasonQueueFull
)

// ClassifyLimitReason names the limit behind err.
//
// The typed body wins over the text: a rendered line has already lost the
// machine code, so an error that still carries its body can be classified
// exactly.
func ClassifyLimitReason(err error) (LimitReason, bool) {
	if err == nil {
		return LimitReason{}, false
	}
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) && httpErr != nil {
		if reason, ok := LimitReasonFromResponse(httpErr.StatusCode, httpErr.Body); ok {
			return reason, true
		}
	}
	return llmreason.ClassifyText(err.Error())
}

// LimitReasonFromResponse names the limit behind an HTTP status and body.
//
// The probe path uses it: a gateway that answers 429 has not run out of
// credit, it has refused the request, and the refusal says why.
func LimitReasonFromResponse(statusCode int, body []byte) (LimitReason, bool) {
	// Only a refusal carries a cause. A 200 that happens to name a code in
	// its body is an answered request, not a denied one.
	if statusCode >= 400 && len(body) > 0 {
		fields := extractLLMErrorFields(body)
		if reason, ok := llmreason.ForMachineCode(fields.Code); ok {
			return reason, true
		}
	}
	if statusCode == http.StatusTooManyRequests {
		return LimitReason{Code: llmreason.ReasonRateLimited, Detail: llmreason.BareRateLimitDetail}, true
	}
	return LimitReason{}, false
}

// ClassifyLimitReasonText names the limit inside an already rendered line.
//
// It is the text-only entry point: the failure receipt and the watchdog see
// the error after it was written for a person, with the machine code gone.
func ClassifyLimitReasonText(text string) (LimitReason, bool) {
	return llmreason.ClassifyText(text)
}

// IsLimitReasonCode reports whether a code belongs to the limit vocabulary.
// The GUI reads a code from the profile health record and needs to know
// whether it is a limit before it labels the row.
func IsLimitReasonCode(code string) bool {
	return llmreason.IsReasonCode(code)
}
