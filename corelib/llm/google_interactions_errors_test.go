package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func googleInteractionsErrorTestJSON(t *testing.T, v interface{}) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal test body: %v", err)
	}
	return raw
}

func googleInteractionsQuotaBody(t *testing.T, quotaID, quotaValue string) []byte {
	t.Helper()
	return googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{
			"message": "Resource exhausted.",
			"details": []interface{}{map[string]interface{}{
				"@type": "type.googleapis.com/google.rpc.QuotaFailure",
				"violations": []interface{}{map[string]interface{}{
					"quotaId":    quotaID,
					"quotaValue": quotaValue,
				}},
			}},
		},
	})
}

func TestClassifyGoogleInteractionsErrorAllowance(t *testing.T) {
	allowanceMessage := "You've reached your monthly Google AI Ultra allowance in third-party apps. Switch to a Gemini API key (https://aistudio.google.com/apikey) or wait for it to reset."
	body := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{"code": "too_many_requests", "message": allowanceMessage},
	})

	got := classifyGoogleInteractionsError(http.StatusTooManyRequests, "1050000", body, "gemini-4-hydrogen")
	want := "HTTP 429: " + allowanceMessage + " 约 12d 3h 后重置。了解更多：https://ai.dev/connect"
	if got.Message != want || got.UserFacing != want || !got.Final {
		t.Fatalf("allowance with reset = %#v, want message %q final", got, want)
	}
	// A short default Retry-After is not a reset time.
	got = classifyGoogleInteractionsError(http.StatusTooManyRequests, "30", body, "gemini-4-hydrogen")
	want = "HTTP 429: " + allowanceMessage + " 了解更多：https://ai.dev/connect"
	if got.Message != want || !got.Final {
		t.Fatalf("allowance with short Retry-After = %#v, want %q", got, want)
	}
}

func TestClassifyGoogleInteractionsErrorAllowanceExplained(t *testing.T) {
	body := googleInteractionsQuotaBody(t, "GenerateTokensPer30DaysPerUser", "1000000")
	got := classifyGoogleInteractionsError(http.StatusTooManyRequests, "", body, "gemini-4-hydrogen")
	want := "HTTP 429: Resource exhausted. 已达每月 Google AI Ultra 额度上限。在此之前请改用 Gemini API 密钥。了解更多：https://ai.dev/connect"
	if got.Message != want || !got.Final {
		t.Fatalf("quota allowance = %#v, want %q", got, want)
	}

	sanitized := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{"message": "Rate limit exceeded (usage per month)"},
	})
	if got := classifyGoogleInteractionsError(http.StatusTooManyRequests, "", sanitized, "gemini-4-hydrogen"); !strings.Contains(got.Message, "已达每月 Google AI Ultra 额度上限") || !got.Final {
		t.Fatalf("sanitized monthly limit = %#v, want allowance", got)
	}

	plain := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{"message": "Too many requests."},
	})
	got = classifyGoogleInteractionsError(http.StatusTooManyRequests, "19104", plain, "gemini-4-hydrogen")
	want = "HTTP 429: Too many requests. 已达每月 Google AI Ultra 额度上限（约 5h 19m 后重置）。在此之前请改用 Gemini API 密钥。了解更多：https://ai.dev/connect"
	if got.Message != want || !got.Final {
		t.Fatalf("long Retry-After = %#v, want %q", got, want)
	}
}

func TestClassifyGoogleInteractionsErrorNotOnPlan(t *testing.T) {
	hint := "模型 gemini-4-hydrogen 不在 Google AI Ultra 套餐的可用范围内，请更换其他模型。"
	got := classifyGoogleInteractionsError(http.StatusTooManyRequests, "", googleInteractionsQuotaBody(t, "GenerateRequestsPerMinutePerUserPerModel", "0"), "gemini-4-hydrogen")
	if got.Message != "HTTP 429: Resource exhausted. "+hint || !got.Final || got.UserFacing == "" {
		t.Fatalf("zero quota = %#v", got)
	}

	zeroLimit := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{"message": "Rate limit exceeded for model gemini-4-argon (limit: 0 tokens per day)"},
	})
	got = classifyGoogleInteractionsError(http.StatusTooManyRequests, "", zeroLimit, "gemini-4-argon")
	if !got.Final || !strings.Contains(got.Message, "模型 gemini-4-argon 不在 Google AI Ultra 套餐的可用范围内") {
		t.Fatalf("zero-limit text = %#v", got)
	}

	upgrade := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{"message": "Quota exceeded. Please upgrade your tier."},
	})
	got = classifyGoogleInteractionsError(http.StatusTooManyRequests, "", upgrade, "gemini-4-hydrogen")
	if !got.Final || !strings.Contains(got.Message, "不在 Google AI Ultra 套餐的可用范围内") {
		t.Fatalf("upgrade-only = %#v", got)
	}
}

func TestClassifyGoogleInteractionsErrorPerMinuteLeavesGenericWording(t *testing.T) {
	body := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{"message": "Too many requests."},
	})
	for _, retryAfter := range []string{"", "30"} {
		got := classifyGoogleInteractionsError(http.StatusTooManyRequests, retryAfter, body, "gemini-4-hydrogen")
		if got.Final || got.UserFacing != "" || got.Message != "HTTP 429: Too many requests." {
			t.Fatalf("per-minute retryAfter=%q = %#v", retryAfter, got)
		}
	}
	// A quota violation without a quotaValue must not read as a zero limit.
	missingValue := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{
			"message": "Resource exhausted.",
			"details": []interface{}{map[string]interface{}{
				"@type": "type.googleapis.com/google.rpc.QuotaFailure",
				"violations": []interface{}{map[string]interface{}{
					"quotaId": "GenerateRequestsPerMinutePerUserPerModel",
				}},
			}},
		},
	})
	if got := classifyGoogleInteractionsError(http.StatusTooManyRequests, "", missingValue, "gemini-4-hydrogen"); got.Final {
		t.Fatalf("missing quotaValue must stay per-minute: %#v", got)
	}
}

func TestClassifyGoogleInteractionsErrorHints(t *testing.T) {
	classify := func(status int, body []byte, model string) googleInteractionsClassification {
		t.Helper()
		return classifyGoogleInteractionsError(status, "", body, model)
	}
	signIn := "请重新登录 Google 账号后再试。"

	notSupport := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{"message": "Model gemini-4-argon is not supported for per-user quota requests.", "code": "invalid_request"},
	})
	got := classify(http.StatusBadRequest, notSupport, "gemini-4-argon")
	if got.Message != "HTTP 400: Model gemini-4-argon is not supported for per-user quota requests. 模型 gemini-4-argon 不在 Google AI Ultra 套餐的可用范围内，请更换其他模型。" || got.Final {
		t.Fatalf("400 not supported = %#v", got)
	}
	notSupportedShort := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{"message": "Model gemini-4-argon isn't supported for this request."},
	})
	if got := classify(http.StatusBadRequest, notSupportedShort, "gemini-4-argon"); !strings.Contains(got.Message, "不在 Google AI Ultra 套餐的可用范围内") {
		t.Fatalf("400 isn't supported = %#v", got)
	}

	unauthArray := googleInteractionsErrorTestJSON(t, []interface{}{
		map[string]interface{}{"error": map[string]interface{}{"code": 401, "message": "Request had invalid authentication credentials.", "status": "UNAUTHENTICATED"}},
	})
	got = classify(http.StatusUnauthorized, unauthArray, "gemini-4-hydrogen")
	if got.Message != "HTTP 401: Request had invalid authentication credentials. "+signIn {
		t.Fatalf("401 array = %#v", got)
	}

	errorInfo := func(status int, reason, message string) []byte {
		return googleInteractionsErrorTestJSON(t, []interface{}{
			map[string]interface{}{"error": map[string]interface{}{
				"code":    status,
				"message": message,
				"details": []interface{}{map[string]interface{}{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": reason}},
			}},
		})
	}
	if got := classify(http.StatusForbidden, errorInfo(403, "ACCESS_TOKEN_SCOPE_INSUFFICIENT", "Permission denied."), "gemini-4-hydrogen"); got.Message != "HTTP 403: Permission denied. "+signIn {
		t.Fatalf("403 scope reason = %#v", got)
	}
	scopes := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{"message": "Request had insufficient authentication scopes."},
	})
	if got := classify(http.StatusForbidden, scopes, "gemini-4-hydrogen"); got.Message != "HTTP 403: Request had insufficient authentication scopes. "+signIn {
		t.Fatalf("403 insufficient scopes = %#v", got)
	}
	if got := classify(http.StatusForbidden, errorInfo(403, "SERVICE_DISABLED", "Permission denied."), "gemini-4-hydrogen"); got.Message != "HTTP 403: Permission denied. Google AI Ultra 套餐当前不可用。" {
		t.Fatalf("403 service disabled = %#v", got)
	}
	plain403 := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error": map[string]interface{}{"message": "Permission denied."},
	})
	if got := classify(http.StatusForbidden, plain403, "gemini-4-hydrogen"); got.Message != "HTTP 403: Permission denied. 当前 Google 账号没有可用的 Google AI Ultra 套餐。请前往 https://ai.dev/ultra 升级，或改用 Gemini API 密钥。" {
		t.Fatalf("403 generic = %#v", got)
	}
}

func TestClassifyGoogleInteractionsErrorReadsSSEErrorFrame(t *testing.T) {
	payload := googleInteractionsErrorTestJSON(t, map[string]interface{}{
		"error":      map[string]interface{}{"message": "Function call is missing a thought_signature.", "code": "invalid_request"},
		"event_type": "error",
	})
	frame := []byte("event: error\ndata: " + string(payload) + "\n\n")
	got := classifyGoogleInteractionsError(http.StatusBadRequest, "", frame, "gemini-4-hydrogen")
	if got.Message != "HTTP 400: Function call is missing a thought_signature." || got.Final || got.UserFacing != "" {
		t.Fatalf("SSE error frame = %#v", got)
	}
}

func TestGoogleInteractionsHTTPErrorClassifiedAndFinal(t *testing.T) {
	allowanceMessage := "You've reached your monthly Google AI Ultra allowance in third-party apps."
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write(googleInteractionsErrorTestJSON(t, map[string]interface{}{
			"error": map[string]interface{}{"message": allowanceMessage},
		}))
	}))
	defer srv.Close()

	cfg := googleInteractionsTestConfig(srv.URL, "access-tok")
	_, err := DoGoogleInteractionsRequest(context.Background(), cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "Hi"},
	}, srv.Client(), OpenAIChatRequestOptions{})
	if err == nil {
		t.Fatal("expected HTTP 429 error")
	}
	var statusErr *HTTPStatusError
	if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("error must keep HTTPStatusError: %v", err)
	}
	if statusErr.RetryAfter != "7200" || len(statusErr.Body) == 0 {
		t.Fatalf("status error lost retry-after/body: %#v", statusErr)
	}
	if !IsNonRetryableProviderError(err) {
		t.Fatal("monthly allowance must be non-retryable")
	}
	want := "HTTP 429: " + allowanceMessage + " 约 2h 0m 后重置。了解更多：https://ai.dev/connect"
	if got := UserFacingError(err); got != want {
		t.Fatalf("UserFacingError = %q, want %q", got, want)
	}
	if got := ProviderErrorMessage(err); got != want {
		t.Fatalf("ProviderErrorMessage = %q", got)
	}
}

func TestGoogleInteractionsStreamErrorPerMinuteStaysRetryable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write(googleInteractionsErrorTestJSON(t, map[string]interface{}{
			"error": map[string]interface{}{"message": "Too many requests."},
		}))
	}))
	defer srv.Close()

	cfg := googleInteractionsTestConfig(srv.URL, "access-tok")
	_, err := DoGoogleInteractionsRequestStream(context.Background(), cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "Hi"},
	}, srv.Client(), nil, nil, OpenAIChatRequestOptions{})
	if err == nil {
		t.Fatal("expected HTTP 429 error")
	}
	if IsNonRetryableProviderError(err) {
		t.Fatal("per-minute 429 must stay retryable")
	}
	if msg := ProviderErrorMessage(err); msg != "" {
		t.Fatalf("per-minute 429 must keep generic wording, got %q", msg)
	}
	if got := UserFacingError(err); !strings.Contains(got, "过于频繁") {
		t.Fatalf("generic 429 wording missing: %q", got)
	}
}
