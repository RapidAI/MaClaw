package devecocode

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/proxyutil"
)

func testJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	encode := func(v any) string {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	return encode(map[string]string{"alg": "HS256", "typ": "JWT"}) + "." + encode(claims) + ".signature"
}

func overrideAuthBase(t *testing.T, base string) {
	t.Helper()
	old := authBase
	authBase = base
	t.Cleanup(func() { authBase = old })
}

func TestStartLoginCallbackAndExchange(t *testing.T) {
	jwt := testJWT(t, map[string]any{"userId": "user-1", "userName": "Tester", "exp": time.Now().Add(time.Hour).Unix()})
	var sawTempCheck, sawRefresh bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case tempTokenCheckPath:
			sawTempCheck = true
			q := r.URL.Query()
			if q.Get("tempToken") != "temp-123" || q.Get("site") != "CN" || q.Get("version") != "1.0.0" || q.Get("appid") != AppID {
				t.Errorf("tempToken query = %v", q)
			}
			_, _ = io.WriteString(w, jwt)
		case jwtCheckPath:
			if r.Header.Get("jwtToken") != jwt {
				t.Errorf("jwtToken header = %q", r.Header.Get("jwtToken"))
			}
			sawRefresh = r.Header.Get("refresh") == "true"
			access := "access-1"
			if sawRefresh {
				access = "access-2"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": true,
				"userInfo": map[string]any{
					"accessToken": access, "refreshToken": "server-refresh",
					"nationalCode": "CN", "realName": "Tester",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	overrideAuthBase(t, srv.URL)
	oldPorts := callbackPorts
	callbackPorts = []int{0}
	t.Cleanup(func() { callbackPorts = oldPorts })

	login, err := StartLogin()
	if err != nil {
		t.Fatal(err)
	}
	defer login.Close()
	parsed, err := url.Parse(login.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	if login.Port == 0 || parsed.Query().Get("port") != itoa(login.Port) || parsed.Query().Get("appid") != AppID || parsed.Query().Get("code") == "" {
		t.Fatalf("auth url = %q", login.AuthURL)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get("http://127.0.0.1:" + itoa(login.Port) + "/callback?code=" + url.QueryEscape(parsed.Query().Get("code")) + "&tempToken=temp-123&siteId=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != srv.URL+successRedirect {
		t.Fatalf("callback status/location = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, err := login.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if data.TempToken != "temp-123" || data.SiteID != "1" {
		t.Fatalf("callback data = %#v", data)
	}
	token, err := Exchange(ctx, data.TempToken)
	if err != nil {
		t.Fatal(err)
	}
	if !sawTempCheck || token.AccessToken != "access-1" || token.JWTToken != jwt {
		t.Fatalf("exchange = %#v sawTempCheck=%v", token, sawTempCheck)
	}
	if token.UserID != "user-1" || token.UserName != "Tester" {
		t.Fatalf("identity = %q/%q", token.UserID, token.UserName)
	}
	if token.ExpiresAt < time.Now().Add(25*time.Minute).Unix() {
		t.Fatalf("expires = %d", token.ExpiresAt)
	}
	refreshed, err := Refresh(ctx, jwt)
	if err != nil {
		t.Fatal(err)
	}
	if !sawRefresh || refreshed.AccessToken != "access-2" || refreshed.RefreshToken != jwt {
		t.Fatalf("refresh = %#v sawRefresh=%v", refreshed, sawRefresh)
	}
}

func TestCheckJWTIgnoresNonStringUserInfoFields(t *testing.T) {
	jwt := testJWT(t, map[string]any{"userId": "user-bool", "exp": time.Now().Add(time.Hour).Unix()})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != jwtCheckPath {
			http.NotFound(w, r)
			return
		}
		// Huawei returns false/null/numbers for unused profile fields on some
		// accounts (reported: userInfo.realName = false). Only the tokens matter.
		_, _ = io.WriteString(w, `{"status":true,"userInfo":{"accessToken":"access-bool","refreshToken":"refresh-bool","nationalCode":156,"realName":false,"email":null,"vipLevel":2}}`)
	}))
	defer srv.Close()
	overrideAuthBase(t, srv.URL)
	token, err := Refresh(context.Background(), jwt)
	if err != nil {
		t.Fatalf("Refresh with non-string userInfo fields: %v", err)
	}
	if token.AccessToken != "access-bool" || token.RefreshToken != jwt || token.UserID != "user-bool" {
		t.Fatalf("token = %#v", token)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestCallbackRejectsInvalidRequests(t *testing.T) {
	oldPorts := callbackPorts
	callbackPorts = []int{0}
	t.Cleanup(func() { callbackPorts = oldPorts })
	login, err := StartLogin()
	if err != nil {
		t.Fatal(err)
	}
	defer login.Close()
	parsed, _ := url.Parse(login.AuthURL)
	secret := parsed.Query().Get("code")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	base := "http://127.0.0.1:" + itoa(login.Port) + "/callback"

	resp, err := client.Get(base + "?code=wrong&tempToken=t&siteId=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong code status = %d", resp.StatusCode)
	}

	// quit=true delivers a login cancellation error.
	resp, err = client.Get(base + "?code=" + secret + "&quit=true")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := login.Wait(ctx); err == nil || !strings.Contains(err.Error(), "登录已取消") {
		t.Fatalf("quit wait err = %v", err)
	}

	// A cancel redirect may arrive without the shared code; it must still
	// unblock Wait instead of leaving the login hanging.
	loginQuitNoCode, err := StartLogin()
	if err != nil {
		t.Fatal(err)
	}
	defer loginQuitNoCode.Close()
	resp, err = client.Get("http://127.0.0.1:" + itoa(loginQuitNoCode.Port) + "/callback?quit=true")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("quit without code status = %d", resp.StatusCode)
	}
	if _, err := loginQuitNoCode.Wait(ctx); err == nil || !strings.Contains(err.Error(), "登录已取消") {
		t.Fatalf("quit without code wait err = %v", err)
	}

	// Cancel unblocks a pending Wait even without a context deadline.
	loginCancel, err := StartLogin()
	if err != nil {
		t.Fatal(err)
	}
	loginCancel.Cancel()
	if _, err := loginCancel.Wait(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel wait err = %v", err)
	}

	// Non-CN site is rejected in the callback.
	login2, err := StartLogin()
	if err != nil {
		t.Fatal(err)
	}
	defer login2.Close()
	parsed2, _ := url.Parse(login2.AuthURL)
	resp, err = client.Get("http://127.0.0.1:" + itoa(login2.Port) + "/callback?code=" + parsed2.Query().Get("code") + "&tempToken=t&siteId=2")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if _, err := login2.Wait(ctx); err == nil || !strings.Contains(err.Error(), "中国区") {
		t.Fatalf("site wait err = %v", err)
	}
}

func TestCheckJWTRejectsExpiredToken(t *testing.T) {
	expired := testJWT(t, map[string]any{"userId": "u", "exp": time.Now().Add(-time.Minute).Unix()})
	if _, err := Refresh(context.Background(), expired); err == nil || !strings.Contains(err.Error(), "过期") {
		t.Fatalf("expired refresh err = %v", err)
	}
	if _, err := Refresh(context.Background(), ""); err == nil {
		t.Fatal("empty jwt accepted")
	}
	if _, err := Refresh(context.Background(), "header.!!!.signature"); err == nil || !strings.Contains(err.Error(), "格式无效") {
		t.Fatalf("malformed jwt refresh err = %v", err)
	}
}

func TestListModelsParsesCatalogAndFiltersBlacklist(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != modelConfigPath {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.URL.Query().Get("pluginVersion") != PluginVersion || r.URL.Query().Get("localVersion") != "0" {
			t.Errorf("query = %v", r.URL.Query())
		}
		if r.Header.Get("Authorization") != "Bearer access-token" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, mapModelConfigJSON)
	}))
	defer srv.Close()
	overrideAuthBase(t, srv.URL)

	models, err := ListModels(context.Background(), "access-token")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("models = %#v", models)
	}
	first := models[0]
	if first.ID != "glm-5" || first.ContextLength != 202752 || first.MaxOutputTokens != 131072 || !first.Reasoning || !first.ToolCall || first.SupportsVision {
		t.Fatalf("first = %#v", first)
	}
	second := models[1]
	if second.ID != "qwen-vl" || !second.SupportsVision || second.MaxOutputTokens != 8192 || second.ContextLength != 32768 {
		t.Fatalf("second = %#v", second)
	}
	if _, err := ListModels(context.Background(), ""); err == nil {
		t.Fatal("empty token accepted")
	}
}

func TestListModelsHonorsOAuthProxy(t *testing.T) {
	t.Cleanup(func() { oauth.SetProxy(proxyutil.Config{Enabled: false}) })
	oauth.SetProxy(proxyutil.Config{Enabled: false})

	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != modelConfigPath {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Via-Test-Proxy") != "1" {
			http.Error(w, "direct access blocked", http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, mapModelConfigJSON)
	}))
	defer catalog.Close()
	overrideAuthBase(t, catalog.URL)

	if _, err := ListModels(context.Background(), "access-token"); err == nil {
		t.Fatal("direct catalog access should be blocked")
	}

	var proxied bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied = true
		out, err := http.NewRequest(r.Method, r.URL.String(), r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		out.Header = r.Header.Clone()
		out.Header.Set("X-Via-Test-Proxy", "1")
		resp, err := http.DefaultClient.Do(out)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxy.Close()
	parsedProxy, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	oauth.SetProxy(proxyutil.Config{Enabled: true, Protocol: "http", Host: parsedProxy.Hostname(), Port: parsedProxy.Port()})

	models, err := ListModels(context.Background(), "access-token")
	if err != nil {
		t.Fatalf("ListModels via proxy: %v", err)
	}
	if !proxied {
		t.Fatal("ListModels did not use the configured proxy")
	}
	if len(models) == 0 {
		t.Fatal("models empty")
	}
}

const mapModelConfigJSON = `{
  "code": 200,
  "body": {
    "inner_models": [
      {
        "task_default_model_map": {"blacklist": "banned-model, other"},
        "model_configs": [
          {"model_id": "glm-5", "thinking_mode": "on", "input_modalities": ["text"], "context_window": 202752, "output": 131072, "tool_call_mode": "tool_calls"},
          {"model_id": "glm-5", "thinking_mode": "on", "input_modalities": ["text"], "context_window": 202752, "output": 131072, "tool_call_mode": "tool_calls"},
          {"model_id": "qwen-vl", "thinking_mode": "off", "input_modalities": ["text", "image"], "context_window": 32768, "output": "8192", "tool_call_mode": "tool_calls"},
          {"model_id": "banned-model", "input_modalities": ["text"], "context_window": 1000}
        ]
      }
    ]
  }
}`

func TestDefaultFallbackAppliesDefaultBlacklist(t *testing.T) {
	models := DefaultModels()
	if len(models) != 1 || models[0] != DefaultModel {
		t.Fatalf("DefaultModels = %#v, want only %s", models, DefaultModel)
	}
	specs := FallbackModelSpecs()
	if len(specs) != 1 || specs[0].ID != DefaultModel || specs[0].ContextLength != ContextLength {
		t.Fatalf("FallbackModelSpecs = %#v", specs)
	}
	foundVision := false
	for _, spec := range ModelSpecs() {
		if spec.ID == "Qwen2.5-VL-72B" && spec.SupportsVision {
			foundVision = true
		}
	}
	if !foundVision {
		t.Fatal("ModelSpecs lost the Qwen vision metadata")
	}
}

func TestTransportRewritesNonStreamAndStampsHeaders(t *testing.T) {
	var paths []string
	var headers []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		headers = append(headers, r.Header.Clone())
		_, _ = io.WriteString(w, "{}")
	}))
	defer srv.Close()
	client := WrapClient(srv.Client())
	chatURL := srv.URL + "/sse/codeGenie/maas/v2/chat/completions"

	post := func(body string) {
		req, err := http.NewRequest(http.MethodPost, chatURL, bytes.NewReader([]byte(body)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	post(`{"model":"glm-5","stream":false}`)
	post(`{"model":"glm-5","stream":true}`)

	if len(paths) != 2 {
		t.Fatalf("paths = %#v", paths)
	}
	if paths[0] != "/sse/codeGenie/maas/v2/no-stream/chat/completions" {
		t.Fatalf("non-stream path = %q", paths[0])
	}
	if paths[1] != "/sse/codeGenie/maas/v2/chat/completions" {
		t.Fatalf("stream path = %q", paths[1])
	}
	for i, h := range headers {
		if h.Get("lang") != "en" {
			t.Fatalf("request %d lang = %q", i, h.Get("lang"))
		}
		if len(h.Get("Chat-Id")) != 32 {
			t.Fatalf("request %d Chat-Id = %q", i, h.Get("Chat-Id"))
		}
	}
	if NonStreamEndpoint(chatURL) != srv.URL+"/sse/codeGenie/maas/v2/no-stream/chat/completions" {
		t.Fatalf("NonStreamEndpoint = %q", NonStreamEndpoint(chatURL))
	}
	if NonStreamEndpoint("https://api.example.com/v1/chat/completions") != "https://api.example.com/v1/chat/completions" {
		t.Fatal("NonStreamEndpoint rewrote foreign host")
	}
	foreign := make(http.Header)
	ApplyHeaders(foreign, corelib.MaclawLLMConfig{ProviderName: "Other", URL: "https://api.example.com/v1"})
	if foreign.Get("lang") != "" {
		t.Fatal("headers applied to a foreign provider")
	}
}

func TestIsApprovalURL(t *testing.T) {
	good := AuthBase + loginPath + "?port=10101&appid=1008&code=abc"
	if !IsApprovalURL(good) {
		t.Fatalf("valid approval URL rejected: %s", good)
	}
	for _, bad := range []string{
		"http://cn.devecostudio.huawei.com/console/DevEcoIDE/apply?port=10101&appid=1008&code=abc",
		"https://evil.example/console/DevEcoIDE/apply?port=10101&appid=1008&code=abc",
		"https://cn.devecostudio.huawei.com/console/DevEcoIDE/apply?port=10101&appid=1008",
		"https://cn.devecostudio.huawei.com/console/DevEcoIDE/apply?port=99999&appid=1008&code=abc",
	} {
		if IsApprovalURL(bad) {
			t.Fatalf("invalid approval URL accepted: %s", bad)
		}
	}
}

func TestParseJWT(t *testing.T) {
	jwt := testJWT(t, map[string]any{"user_id": 42, "preferred_username": "Name", "exp": 123, "iat": 100})
	payload, err := ParseJWT(jwt)
	if err != nil {
		t.Fatal(err)
	}
	if payload.UserID != "42" || payload.UserName != "Name" || payload.Exp != 123 || payload.Iat != 100 {
		t.Fatalf("payload = %#v", payload)
	}
	if _, err := ParseJWT("not-a-jwt"); err == nil {
		t.Fatal("invalid jwt accepted")
	}
}
