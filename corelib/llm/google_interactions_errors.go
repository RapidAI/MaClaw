package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Google AI Ultra's :createPerUserQuota endpoint answers errors in three
// shapes: a JSON object, a JSON array of google.rpc.Status objects (401 and
// gateway 403s), and an SSE event: error frame. The classifier turns them
// into a user-facing message with an actionable hint and marks the refusals
// that waiting cannot fix (monthly allowance, model outside the plan) so they
// are final instead of retried as a per-minute rate limit.
const (
	googleUltraUpgradeURL = "https://ai.dev/ultra"
	googleUltraGuideURL   = "https://ai.dev/connect"
	// Google sends a short default Retry-After (such as 30 s) when it has no
	// reset time; only longer values are a reset.
	googleUltraMinResetSeconds = 300
)

type googleInteractionsClassification struct {
	// Message is the full composed line used for logs and Error().
	Message string
	// UserFacing is set only when the classifier added guidance beyond what
	// the generic localized HTTP formatter already says; empty lets the
	// generic formatter keep its wording.
	UserFacing string
	Final      bool
}

type googleInteractionsErrorBody struct {
	message   string
	reason    string
	hasQuota  bool
	allowance bool
	limit     float64
	hasLimit  bool
}

var (
	googleUltraAllowanceMessageRe = regexp.MustCompile("(?i)reached (?:your monthly|today's) .*?(?:allowance|limit)")
	googleUltraSanitizedLimitRe   = regexp.MustCompile("(?i)rate limit exceeded(?: for model \\S+)? \\((?:limit: (\\d+) )?(?:tokens|requests|usage|allowance) per (?:month|day)\\)")
	googleUltraAllowanceQuotaRe   = regexp.MustCompile("Month|Per30Days|Week|PerDay")
	googleUltraNotSupportQuotaRe  = regexp.MustCompile("(?i)not supported for per-user quota|(?:isn't|aren't) supported for this request")
	googleUltraScopeDeniedRe      = regexp.MustCompile("(?i)insufficient authentication scopes")
	googleUltraClientBlockedRe    = regexp.MustCompile("(?i)oauth client is not authorized")
)

// classifyGoogleInteractionsError classifies a non-2xx :createPerUserQuota
// response. It is the Go port of pi's classifyGoogleInteractionsError.
func classifyGoogleInteractionsError(status int, retryAfter string, body []byte, modelID string) googleInteractionsClassification {
	errBody := parseGoogleInteractionsErrorBody(body)
	message := func(hint string) string {
		parts := []string{}
		base := strings.TrimSpace(errBody.message)
		if base != "" {
			parts = append(parts, base)
		}
		if strings.TrimSpace(hint) != "" {
			parts = append(parts, hint)
		}
		return fmt.Sprintf("HTTP %d: %s", status, strings.Join(parts, " "))
	}

	if status == http.StatusTooManyRequests {
		switch classifyGoogleUltraRateLimit(errBody, retryAfter) {
		case "not-on-plan":
			msg := message(googleUltraNotOnPlan(modelID))
			return googleInteractionsClassification{Message: msg, UserFacing: msg, Final: true}
		case "allowance":
			wait, hasWait := parseRetryAfterSeconds(retryAfter)
			reset := ""
			if hasWait && wait >= googleUltraMinResetSeconds {
				reset = formatGoogleUltraDuration(wait)
			}
			learnMore := "了解更多：" + googleUltraGuideURL
			var hint string
			if googleUltraAllowanceMessageRe.MatchString(errBody.message) {
				if reset != "" {
					hint = "约 " + reset + " 后重置。" + learnMore
				} else {
					hint = learnMore
				}
			} else {
				reached := "已达每月 Google AI Ultra 额度上限"
				if reset != "" {
					reached += "（约 " + reset + " 后重置）"
				}
				hint = reached + "。在此之前请改用 Gemini API 密钥。" + learnMore
			}
			msg := message(hint)
			return googleInteractionsClassification{Message: msg, UserFacing: msg, Final: true}
		default:
			return googleInteractionsClassification{Message: message("")}
		}
	}
	hint := googleUltraHintFor(status, errBody, modelID)
	msg := message(hint)
	if hint == "" {
		return googleInteractionsClassification{Message: msg}
	}
	return googleInteractionsClassification{Message: msg, UserFacing: msg}
}

// classifyGoogleUltraRateLimit follows Google's partner classification of 429
// responses: per-minute limits are retryable, while an exhausted allowance or
// a model/feature outside the plan is final.
func classifyGoogleUltraRateLimit(errBody googleInteractionsErrorBody, retryAfter string) string {
	wait, hasWait := parseRetryAfterSeconds(retryAfter)
	allowanceMessage := googleUltraAllowanceMessageRe.MatchString(errBody.message)
	sanitized := googleUltraSanitizedLimitRe.FindStringSubmatch(errBody.message)
	upgradeOnly := strings.Contains(errBody.message, "Please upgrade your tier") &&
		!strings.Contains(errBody.message, "Please retry in") && !hasWait
	zeroLimit := sanitized != nil && len(sanitized) > 1 && sanitized[1] == "0"
	if zeroLimit || (!allowanceMessage && ((errBody.hasQuota && errBody.hasLimit && errBody.limit == 0) || upgradeOnly)) {
		return "not-on-plan"
	}
	if allowanceMessage || sanitized != nil || (errBody.hasQuota && errBody.allowance) || (hasWait && wait >= googleUltraMinResetSeconds) {
		return "allowance"
	}
	return "per-minute"
}

func parseRetryAfterSeconds(retryAfter string) (float64, bool) {
	raw := strings.TrimSpace(retryAfter)
	if raw == "" {
		return 0, false
	}
	wait, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(wait) || math.IsInf(wait, 0) || wait < 0 {
		return 0, false
	}
	return wait, true
}

// formatGoogleUltraDuration mirrors pi's formatDuration: "12d 3h", "5h 19m"
// or "7m", rounding up to whole minutes.
func formatGoogleUltraDuration(seconds float64) string {
	totalMinutes := int(math.Ceil(seconds / 60))
	days := totalMinutes / 1440
	hours := (totalMinutes % 1440) / 60
	minutes := totalMinutes % 60
	if days > 0 {
		return fmt.Sprintf("%dd %dh", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, minutes)
	}
	return fmt.Sprintf("%dm", minutes)
}

func googleUltraHintFor(status int, errBody googleInteractionsErrorBody, modelID string) string {
	if status == http.StatusBadRequest && googleUltraNotSupportQuotaRe.MatchString(errBody.message) {
		return googleUltraNotOnPlan(modelID)
	}
	if status == http.StatusUnauthorized {
		return "请重新登录 Google 账号后再试。"
	}
	if status == http.StatusForbidden &&
		(errBody.reason == "ACCESS_TOKEN_SCOPE_INSUFFICIENT" || googleUltraScopeDeniedRe.MatchString(errBody.message)) {
		return "请重新登录 Google 账号后再试。"
	}
	if status == http.StatusForbidden &&
		(errBody.reason == "SERVICE_DISABLED" || googleUltraClientBlockedRe.MatchString(errBody.message)) {
		return "Google AI Ultra 套餐当前不可用。"
	}
	if status == http.StatusPaymentRequired || status == http.StatusForbidden {
		return "当前 Google 账号没有可用的 Google AI Ultra 套餐。请前往 " + googleUltraUpgradeURL + " 升级，或改用 Gemini API 密钥。"
	}
	return ""
}

func googleUltraNotOnPlan(modelID string) string {
	model := strings.TrimSpace(modelID)
	if model == "" {
		return "当前模型不在 Google AI Ultra 套餐的可用范围内，请更换其他模型。"
	}
	return fmt.Sprintf("模型 %s 不在 Google AI Ultra 套餐的可用范围内，请更换其他模型。", model)
}

// parseGoogleInteractionsErrorBody reads the message, ErrorInfo.reason and
// the quota violation from any of the three error body shapes; it falls back
// to the raw text.
func parseGoogleInteractionsErrorBody(body []byte) googleInteractionsErrorBody {
	trimmed := strings.TrimSpace(string(body))
	out := googleInteractionsErrorBody{message: trimmed}
	if trimmed == "" {
		return out
	}
	jsonText := ""
	if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
		jsonText = trimmed
	} else {
		for _, line := range strings.Split(trimmed, "\n") {
			if strings.HasPrefix(line, "data:") {
				jsonText = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				break
			}
		}
	}
	if jsonText == "" {
		return out
	}
	var parsed interface{}
	if err := json.Unmarshal([]byte(jsonText), &parsed); err != nil {
		return out
	}
	first := parsed
	if list, ok := parsed.([]interface{}); ok {
		if len(list) == 0 {
			return out
		}
		first = list[0]
	}
	firstMap, _ := first.(map[string]interface{})
	errObj, _ := firstMap["error"].(map[string]interface{})
	message, ok := errObj["message"].(string)
	if !ok {
		return out
	}
	out.message = message
	details, _ := errObj["details"].([]interface{})
	for _, rawDetail := range details {
		detail, _ := rawDetail.(map[string]interface{})
		if detail == nil {
			continue
		}
		typeName, _ := detail["@type"].(string)
		if strings.HasSuffix(typeName, "google.rpc.ErrorInfo") && out.reason == "" {
			if reason, ok := detail["reason"].(string); ok {
				out.reason = reason
			}
		}
		if strings.HasSuffix(typeName, "google.rpc.QuotaFailure") && !out.hasQuota {
			violations, _ := detail["violations"].([]interface{})
			var chosen map[string]interface{}
			var fallback map[string]interface{}
			for _, rawViolation := range violations {
				violation, _ := rawViolation.(map[string]interface{})
				if violation == nil {
					continue
				}
				if fallback == nil {
					fallback = violation
				}
				if quotaID, _ := violation["quotaId"].(string); quotaID != "" && googleUltraAllowanceQuotaRe.MatchString(quotaID) {
					chosen = violation
					break
				}
			}
			if chosen == nil {
				chosen = fallback
			}
			if chosen != nil {
				out.hasQuota = true
				quotaID, _ := chosen["quotaId"].(string)
				out.allowance = quotaID != "" && googleUltraAllowanceQuotaRe.MatchString(quotaID)
				out.limit, out.hasLimit = googleUltraQuotaValue(chosen["quotaValue"])
			}
		}
	}
	return out
}

func googleUltraQuotaValue(raw interface{}) (float64, bool) {
	var text string
	switch v := raw.(type) {
	case float64:
		return v, true
	case string:
		text = strings.TrimSpace(v)
		if text == "" {
			return 0, false
		}
	default:
		return 0, false
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

// googleInteractionsHTTPError keeps the structured HTTPStatusError (status,
// body, Retry-After) while carrying the classified user-facing message and
// whether retrying cannot fix the refusal.
type googleInteractionsHTTPError struct {
	*HTTPStatusError
	message    string
	userFacing string
	final      bool
}

func (e *googleInteractionsHTTPError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.message) != "" {
		return e.message
	}
	return e.HTTPStatusError.Error()
}

func (e *googleInteractionsHTTPError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.HTTPStatusError
}

// UserFacingMessage returns the classified text for the UI, or "" when the
// generic localized formatter should keep its wording.
func (e *googleInteractionsHTTPError) UserFacingMessage() string {
	if e == nil {
		return ""
	}
	return e.userFacing
}

// NonRetryable reports a refusal waiting cannot fix (monthly allowance or a
// model outside the Google AI Ultra plan).
func (e *googleInteractionsHTTPError) NonRetryable() bool {
	return e != nil && e.final
}

// ProviderErrorMessage returns the provider's own classified user-facing text
// carried on err, or "" when err carries none.
func ProviderErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var carrier interface{ UserFacingMessage() string }
	if errors.As(err, &carrier) {
		return strings.TrimSpace(carrier.UserFacingMessage())
	}
	return ""
}

// IsNonRetryableProviderError reports a classified provider refusal that
// retrying cannot fix, so retry gates must not treat a 429 as transient.
func IsNonRetryableProviderError(err error) bool {
	if err == nil {
		return false
	}
	var carrier interface{ NonRetryable() bool }
	return errors.As(err, &carrier) && carrier.NonRetryable()
}

func googleInteractionsHTTPErrorFor(statusCode int, retryAfter string, body []byte, modelID string) error {
	if statusCode <= 0 || statusCode == http.StatusOK {
		return nil
	}
	statusErr := &HTTPStatusError{
		StatusCode: statusCode,
		Body:       append([]byte(nil), body...),
		RetryAfter: strings.TrimSpace(retryAfter),
	}
	classified := classifyGoogleInteractionsError(statusCode, statusErr.RetryAfter, body, modelID)
	return &googleInteractionsHTTPError{
		HTTPStatusError: statusErr,
		message:         classified.Message,
		userFacing:      classified.UserFacing,
		final:           classified.Final,
	}
}
