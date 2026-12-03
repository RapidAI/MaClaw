package minimaxcode

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestRequestDeviceAuthorizationReadsBothShapes(t *testing.T) {
	var got url.Values
	expired := time.Now().Add(2 * time.Minute).UnixMilli()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got, _ = url.ParseQuery(string(body))
		if r.URL.Path != "/oauth2/device/code" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{
			"user_code":"ABCD-EFGH",
			"verification_uri":"https://account.minimax.cn/oauth-authorize",
			"expired_in":%d,
			"interval":5000
		}`, expired)
	}))
	defer srv.Close()
	profile := CN()
	profile.Account = srv.URL

	auth, err := RequestDeviceAuthorization(context.Background(), profile)
	if err != nil {
		t.Fatal(err)
	}
	if got.Get("client_id") != ClientID || got.Get("scope") != Scope || got.Get("audience") != Audience ||
		got.Get("code_challenge_method") != "S256" || got.Get("code_challenge") == "" {
		t.Fatalf("form = %v", got)
	}
	if !auth.PollByUserCode || auth.DeviceCode != "" || auth.UserCode != "ABCD-EFGH" {
		t.Fatalf("auth = %#v", auth)
	}
	if auth.Interval != 5 {
		t.Fatalf("interval = %d, want 5s from 5000ms", auth.Interval)
	}
	if auth.ExpiresIn < 90 || auth.ExpiresIn > 130 {
		t.Fatalf("expires = %d, want about 120s", auth.ExpiresIn)
	}
	if auth.Verifier == "" || !IsApprovalURL(auth.VerificationURI) {
		t.Fatalf("verifier/url = %#v", auth)
	}

	standard := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"device_code":"dev-1",
			"user_code":"WXYZ-1234",
			"verification_uri":"https://account.minimax.io/oauth-authorize",
			"verification_uri_complete":"https://account.minimax.io/oauth-authorize?user_code=WXYZ-1234",
			"expires_in":600,
			"interval":5
		}`))
	}))
	defer standard.Close()
	global := Global()
	global.Account = standard.URL
	auth, err = RequestDeviceAuthorization(context.Background(), global)
	if err != nil {
		t.Fatal(err)
	}
	if auth.PollByUserCode || auth.DeviceCode != "dev-1" || auth.Interval != 5 || auth.ExpiresIn != 600 {
		t.Fatalf("standard auth = %#v", auth)
	}
	if auth.VerificationURIComplete != "https://account.minimax.io/oauth-authorize?user_code=WXYZ-1234" {
		t.Fatalf("complete url = %s", auth.VerificationURIComplete)
	}
}

func TestPollThenRefreshRotatesAndStopsOnInvalidGrant(t *testing.T) {
	prevMin := minPollInterval
	prevDelay := refreshRetryDelay
	minPollInterval = 0
	refreshRetryDelay = 0
	t.Cleanup(func() {
		minPollInterval = prevMin
		refreshRetryDelay = prevDelay
	})

	polls := 0
	refreshes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		w.Header().Set("Content-Type", "application/json")
		switch form.Get("grant_type") {
		case deviceGrant:
			if form.Get("user_code") != "ABCD-EFGH" || form.Get("code_verifier") == "" || form.Get("device_code") != "" {
				t.Errorf("poll form = %v", form)
			}
			polls++
			if polls == 1 {
				_, _ = w.Write([]byte(`{"status":"pending"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"mmoat_access","refresh_token":"mmort_first","expires_in":1800}`))
		case "refresh_token":
			refreshes++
			if form.Get("refresh_token") != "mmort_first" || form.Get("client_id") != ClientID || form.Get("audience") != Audience {
				t.Errorf("refresh form = %v", form)
			}
			if refreshes == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"server_error"}`))
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"mmoat_next","expires_in":900}`))
		default:
			t.Errorf("grant = %s", form.Get("grant_type"))
		}
	}))
	defer srv.Close()
	profile := CN()
	profile.Account = srv.URL

	token, err := PollUntilAuthorized(context.Background(), profile, DeviceAuthorization{
		UserCode: "ABCD-EFGH", PollByUserCode: true, Verifier: "verifier", ExpiresIn: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if polls != 2 || token.AccessToken != "mmoat_access" || token.RefreshToken != "mmort_first" || token.ExpiresIn != 1800 {
		t.Fatalf("polls=%d token=%#v", polls, token)
	}

	refreshed, err := Refresh(context.Background(), profile, token.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if refreshes != 2 {
		t.Fatalf("refresh attempts = %d, want the 500 retried once", refreshes)
	}
	if refreshed.AccessToken != "mmoat_next" || refreshed.RefreshToken != "mmort_first" || refreshed.ExpiresIn != 900 {
		t.Fatalf("rotated = %#v", refreshed)
	}

	dead := 0
	deny := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dead++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	defer deny.Close()
	profile.Account = deny.URL
	_, err = Refresh(context.Background(), profile, "mmort_spent")
	if err == nil || !strings.Contains(err.Error(), "请重新登录") {
		t.Fatalf("err = %v", err)
	}
	if dead != 1 {
		t.Fatalf("invalid_grant calls = %d, want 1", dead)
	}

	exhausted := 0
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exhausted++
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer down.Close()
	profile.Account = down.URL
	if _, err = Refresh(context.Background(), profile, "mmort_first"); err == nil {
		t.Fatal("5xx refresh must fail")
	}
	if exhausted != refreshAttempts {
		t.Fatalf("5xx calls = %d, want %d", exhausted, refreshAttempts)
	}
}

func TestTokenTTLDefaultsAndAbsoluteTimestamps(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	if got := tokenTTLSeconds(30, now); got != 30 {
		t.Fatalf("short ttl = %d", got)
	}
	if got := tokenTTLSeconds(now.Add(2*time.Hour).Unix(), now); got != 7200 {
		t.Fatalf("unix ttl = %d", got)
	}
	abs := now.Add(time.Hour).UnixMilli()
	if got := tokenTTLSeconds(abs, now); got < 3590 || got > 3610 {
		t.Fatalf("ms ttl = %d", got)
	}
	if got := tokenTTLSeconds(now.Add(-time.Minute).UnixMilli(), now); got != 60 {
		t.Fatalf("skew ttl = %d, want 60", got)
	}
	token, err := tokenFromPayload(map[string]any{"access_token": "mmoat_only"}, "mmort_keep", now)
	if err != nil {
		t.Fatal(err)
	}
	if token.ExpiresIn != defaultTokenTTL || token.RefreshToken != "mmort_keep" {
		t.Fatalf("defaulted = %#v", token)
	}
}

func TestApprovalURLAndEndpointMatch(t *testing.T) {
	if !IsApprovalURL("https://account.minimax.cn/oauth-authorize?user_code=ABCD") {
		t.Fatal("cn approval page rejected")
	}
	if !IsApprovalURL("https://platform.minimax.io/oauth") {
		t.Fatal("global platform rejected")
	}
	if IsApprovalURL("http://account.minimax.cn/oauth-authorize") || IsApprovalURL("https://evil.example/oauth") {
		t.Fatal("non-minimax or plain-http host accepted")
	}
	if IsApprovalURL("https://user:pass@account.minimax.cn/oauth") {
		t.Fatal("credentialed url accepted")
	}
	if !IsApprovalURL("http://127.0.0.1:9/callback") {
		t.Fatal("loopback http rejected")
	}
	cn := corelib.MaclawLLMConfig{ProviderName: NameCN, URL: APIBaseCN, AuthType: "oauth"}
	if !IsCodingEndpoint(APIBaseCN) || !Matches(cn) {
		t.Fatal("cn coding endpoint not recognized")
	}
	apiKey := corelib.MaclawLLMConfig{ProviderName: "MiniMax", URL: "https://api.minimaxi.com/v1", AuthType: "apikey"}
	if IsCodingEndpoint(apiKey.URL) || Matches(apiKey) {
		t.Fatal("api-key MiniMax host treated as MiniMax Code")
	}
	if _, ok := ProfileFor(NameGlobal, ""); !ok {
		t.Fatal("global name missing")
	}
	profile, ok := ProfileFor("custom", APIBaseGlobal)
	if !ok || profile.StoreID != StoreIDGlobal {
		t.Fatalf("url profile = %#v ok=%v", profile, ok)
	}
}

func TestAccountHostEnvOverridesProfile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"mmoat_env","refresh_token":"mmort_env","expires_in":1200}`))
	}))
	defer srv.Close()
	t.Setenv("MINIMAX_CODE_ACCOUNT_HOST", srv.URL)
	token, err := Refresh(context.Background(), CN(), "mmort_old")
	if err != nil {
		t.Fatal(err)
	}
	if token.AccessToken != "mmoat_env" || token.ExpiresIn != 1200 {
		t.Fatalf("token = %#v", token)
	}
}

func TestPollIntervalCapsAMistakenUnit(t *testing.T) {
	if got := pollIntervalSeconds(5000, true); got != 5 {
		t.Fatalf("user-code ms = %d", got)
	}
	if got := pollIntervalSeconds(5, false); got != 5 {
		t.Fatalf("rfc seconds = %d", got)
	}
	if got := pollIntervalSeconds(5000, false); got != 15 {
		t.Fatalf("mistaken seconds = %d, want the 15s cap", got)
	}
}

func TestRefreshDoesNotRetryARejectedBody(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`<html>denied</html>`))
	}))
	defer srv.Close()
	t.Setenv("MINIMAX_CODE_ACCOUNT_HOST", srv.URL)

	_, err := Refresh(context.Background(), CN(), "mmort_once")
	if err == nil || !strings.Contains(err.Error(), "请重新登录") {
		t.Fatalf("err = %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestRefreshDoesNotRetryATokenlessSuccess(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":"server_error"}`))
	}))
	defer srv.Close()
	t.Setenv("MINIMAX_CODE_ACCOUNT_HOST", srv.URL)

	_, err := Refresh(context.Background(), CN(), "mmort_once")
	if err == nil || !strings.Contains(err.Error(), "请重新登录") {
		t.Fatalf("err = %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}
