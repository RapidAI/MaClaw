package guiapp

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/proxyutil"
)

func TestApplyAgentProxyRoutesOAuthThroughMaclawScope(t *testing.T) {
	t.Cleanup(func() {
		oauth.SetProxy(proxyutil.Config{Enabled: false})
		setMaclawLLMProxy(proxyutil.Config{})
	})

	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	oidc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Via-Test-Proxy") != "1" {
			http.Error(w, "direct access blocked", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"authorization_endpoint":"http://auth.example/oauth2/authorize","token_endpoint":"http://auth.example/oauth2/token"}`))
	}))
	t.Cleanup(oidc.Close)

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	t.Cleanup(proxy.Close)

	u, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatalf("parse proxy URL: %v", err)
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatalf("proxy host/port: %v", err)
	}

	app := &App{testHomeDir: tmpHome}
	if _, err := app.PatchConfigFields(map[string]interface{}{
		"default_proxy_enabled":      true,
		"default_proxy_protocol":     "http",
		"default_proxy_host":         host,
		"default_proxy_port":         port,
		"default_proxy_scope_maclaw": true,
		"default_proxy_scope_agent":  false,
	}); err != nil {
		t.Fatalf("PatchConfigFields: %v", err)
	}

	if _, err := oauth.DiscoverOIDCEndpoints(context.Background(), oidc.URL); err != nil {
		t.Fatalf("OIDC discovery after applying MaClaw proxy: %v", err)
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{
		"default_proxy_scope_maclaw": false,
	}); err != nil {
		t.Fatalf("disable MaClaw proxy scope: %v", err)
	}
	if _, err := oauth.DiscoverOIDCEndpoints(context.Background(), oidc.URL); err == nil {
		t.Fatal("OIDC discovery should fail when MaClaw proxy scope is off")
	}
}

func TestProxyConfigProbesThroughFormProxy(t *testing.T) {
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Via-Test-Proxy") != "1" {
			http.Error(w, "direct access blocked", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(probe.Close)

	trace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fl=1\nip=203.0.113.9\n"))
	}))
	t.Cleanup(trace.Close)

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	t.Cleanup(proxy.Close)

	u, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatalf("parse proxy URL: %v", err)
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatalf("proxy host/port: %v", err)
	}

	prevProbe, prevTrace := proxyProbeURL, proxyTraceURL
	proxyProbeURL, proxyTraceURL = probe.URL, trace.URL
	t.Cleanup(func() {
		proxyProbeURL, proxyTraceURL = prevProbe, prevTrace
	})

	app := &App{}
	result, err := app.TestProxyConfig(map[string]interface{}{
		"enabled":  true,
		"protocol": "http",
		"host":     host,
		"port":     port,
		"username": "alice",
		"password": "s3cret",
	})
	if err != nil {
		t.Fatalf("TestProxyConfig: %v", err)
	}
	if ok, _ := result["ok"].(bool); !ok {
		t.Fatalf("result = %#v, want ok", result)
	}
	if ip, _ := result["egress_ip"].(string); ip != "203.0.113.9" {
		t.Fatalf("egress_ip = %v, want 203.0.113.9", result["egress_ip"])
	}

	disabledRes, err := app.TestProxyConfig(map[string]interface{}{"enabled": false, "protocol": "http", "host": host, "port": port})
	if err != nil {
		t.Fatalf("disabled proxy with valid host/port should still probe: %v", err)
	}
	if ok, _ := disabledRes["ok"].(bool); !ok {
		t.Fatalf("disabledRes = %#v, want ok", disabledRes)
	}
	if _, err := app.TestProxyConfig(map[string]interface{}{"enabled": true, "host": "", "port": port}); err == nil {
		t.Fatal("missing host should fail validation")
	}
	if _, err := app.TestProxyConfig(map[string]interface{}{"enabled": true, "host": host, "port": "99999"}); err == nil {
		t.Fatal("out-of-range port should fail validation")
	}

	numeric, err := app.TestProxyConfig(map[string]interface{}{
		"enabled":  true,
		"protocol": "http",
		"host":     host,
		"port":     float64(mustAtoi(port)),
	})
	if err != nil {
		t.Fatalf("numeric port TestProxyConfig: %v", err)
	}
	if ok, _ := numeric["ok"].(bool); !ok {
		t.Fatalf("numeric port result = %#v, want ok", numeric)
	}
}

func mustAtoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		panic(err)
	}
	return n
}

func TestSaveProxyConfigNormalizesFormValues(t *testing.T) {
	t.Cleanup(func() { setMaclawLLMProxy(proxyutil.Config{}) })
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.SaveProxyConfig(map[string]interface{}{
		"enabled":      true,
		"protocol":     "SOCKS5",
		"host":         " 127.0.0.1 ",
		"port":         float64(1080),
		"scope_maclaw": true,
	}); err != nil {
		t.Fatalf("SaveProxyConfig: %v", err)
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !cfg.DefaultProxyEnabled || cfg.DefaultProxyProtocol != "socks5" || cfg.DefaultProxyHost != "127.0.0.1" || cfg.DefaultProxyPort != "1080" || !cfg.DefaultProxyScopeMaclaw {
		t.Fatalf("saved proxy = enabled=%v proto=%q host=%q port=%q scope=%v", cfg.DefaultProxyEnabled, cfg.DefaultProxyProtocol, cfg.DefaultProxyHost, cfg.DefaultProxyPort, cfg.DefaultProxyScopeMaclaw)
	}
	if err := app.SaveProxyConfig(map[string]interface{}{"port": "99999"}); err == nil {
		t.Fatal("invalid port should fail")
	}
}

func TestRedactProxySecrets(t *testing.T) {
	pc := proxyutil.Config{Username: "alice", Password: "p@ss word"}
	got := redactProxySecrets(
		"proxy auth failed user=alice pass=p@ss word q="+url.QueryEscape("p@ss word")+" p="+url.PathEscape("p@ss word")+" u="+url.UserPassword("alice", "p@ss word").String(),
		pc,
	)
	if strings.Contains(got, "alice") || strings.Contains(got, "p@ss") || strings.Contains(got, "%20word") {
		t.Fatalf("secrets leaked: %q", got)
	}

	hijack := annotateProxyProbeError("tls: failed to verify certificate: x509: certificate is valid for *.facebook.com, not www.google.com")
	if !strings.Contains(hijack, "劫持") {
		t.Fatalf("hijack hint missing: %q", hijack)
	}
}

func TestMaclawLLMProxyUsedByChatTransport(t *testing.T) {
	t.Cleanup(func() {
		oauth.SetProxy(proxyutil.Config{Enabled: false})
		setMaclawLLMProxy(proxyutil.Config{})
	})
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	if err := app.SaveProxyConfig(map[string]interface{}{
		"enabled":      true,
		"protocol":     "HTTP",
		"host":         "127.0.0.1",
		"port":         "10808",
		"scope_maclaw": true,
	}); err != nil {
		t.Fatalf("SaveProxyConfig: %v", err)
	}
	h := NewIMMessageHandler(app, nil)
	tr, ok := h.client.Transport.(*http.Transport)
	if !ok || tr.Proxy == nil {
		t.Fatalf("chat transport = %T", h.client.Transport)
	}
	req, err := http.NewRequest(http.MethodGet, "https://api.x.ai/v1/models", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	u, err := tr.Proxy(req)
	if err != nil || u == nil || u.Host != "127.0.0.1:10808" {
		t.Fatalf("chat proxy = %v (%v), want 127.0.0.1:10808", u, err)
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{"default_proxy_scope_maclaw": false}); err != nil {
		t.Fatalf("disable MaClaw scope: %v", err)
	}
	u, err = tr.Proxy(req)
	if err != nil {
		t.Fatalf("chat proxy after disable: %v", err)
	}
	if u != nil && u.Host == "127.0.0.1:10808" {
		t.Fatal("MaClaw proxy still applied after scope off")
	}
}

func TestProviderProbeClientWaitsForSlowHeaders(t *testing.T) {
	client := (&App{}).llmHTTPClient(corelib.LLMProbeTotalTimeout)
	if client.Timeout != corelib.LLMProbeTotalTimeout {
		t.Fatalf("client timeout = %s, want %s", client.Timeout, corelib.LLMProbeTotalTimeout)
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T", client.Transport)
	}
	if transport.ResponseHeaderTimeout != corelib.LLMProbeHeaderTimeout {
		t.Fatalf("header timeout = %s, want %s", transport.ResponseHeaderTimeout, corelib.LLMProbeHeaderTimeout)
	}
	if transport.DialContext == nil {
		t.Fatal("provider probe has no dial timeout")
	}
	if !transport.ForceAttemptHTTP2 {
		t.Fatal("dial timeout disabled HTTP/2; live chats still use it")
	}
	if !transport.DisableKeepAlives {
		t.Fatal("one-shot probe client should not keep the connection idle")
	}
}

func TestConnectionProbeOutputCapLeavesVisionBudget(t *testing.T) {
	short := capConnectionProbeOutput(corelib.MaclawLLMConfig{MaxOutputTokens: 16})
	if short.MaxOutputTokens != 16 {
		t.Fatalf("explicit short cap = %d", short.MaxOutputTokens)
	}
	capped := capConnectionProbeOutput(corelib.MaclawLLMConfig{})
	if capped.MaxOutputTokens != corelib.LLMProbeMaxOutputTokens {
		t.Fatalf("default probe cap = %d", capped.MaxOutputTokens)
	}
	original := corelib.MaclawLLMConfig{MaxOutputTokens: 65536}
	_ = capConnectionProbeOutput(original)
	if original.MaxOutputTokens != 65536 {
		t.Fatal("capping the probe must not rewrite the caller's config")
	}
	for _, cfg := range []corelib.MaclawLLMConfig{
		{URL: "https://api.x.ai/v1", Model: "grok-4.5"},
		{URL: "https://api.kimi.com/coding/v1", Model: "kimi-k3"},
		{URL: "https://api.kimi.com/coding/v1", Model: "kimi-k2.7-code"},
		{URL: "https://open.bigmodel.cn/api/anthropic", Model: "glm-5.3-flash"},
		{URL: "https://api.minimaxi.com/v1", Model: "MiniMax-M2.7"},
	} {
		got := capConnectionProbeOutput(cfg)
		if got.MaxOutputTokens != corelib.LLMProbeAlwaysOnMaxOutputTokens {
			t.Fatalf("%s probe cap = %d", cfg.Model, got.MaxOutputTokens)
		}
	}
	free := capConnectionProbeOutput(corelib.MaclawLLMConfig{
		URL: "https://opencode.ai/zen/go/v1", Model: "glm-5.3-flash-free",
	})
	if free.MaxOutputTokens != corelib.LLMProbeMaxOutputTokens {
		t.Fatalf("zen free probe cap = %d", free.MaxOutputTokens)
	}
	m3 := capConnectionProbeOutput(corelib.MaclawLLMConfig{
		URL: "https://api.minimaxi.com/v1", Model: "MiniMax-M3",
	})
	if m3.MaxOutputTokens != corelib.LLMProbeMaxOutputTokens {
		t.Fatalf("minimax m3 probe cap = %d", m3.MaxOutputTokens)
	}
	shortXAI := capConnectionProbeOutput(corelib.MaclawLLMConfig{
		URL: "https://api.x.ai/v1", Model: "grok-4.5", MaxOutputTokens: 16,
	})
	if shortXAI.MaxOutputTokens != 16 {
		t.Fatalf("explicit short xAI cap = %d", shortXAI.MaxOutputTokens)
	}
}

func TestParseWindowsProxyServerAndOverride(t *testing.T) {
	cases := []struct {
		raw      string
		wantOK   bool
		wantProt string
		wantHost string
		wantPort string
	}{
		{"127.0.0.1:7890", true, "http", "127.0.0.1", "7890"},
		{"http=127.0.0.1:7890;https=127.0.0.1:7891;socks=127.0.0.1:7892", true, "http", "127.0.0.1", "7891"},
		{"socks=127.0.0.1:1080", true, "socks5", "127.0.0.1", "1080"},
		{"[::1]:7890", true, "http", "::1", "7890"},
		{"", false, "", "", ""},
	}
	for _, tc := range cases {
		info, ok := parseWindowsProxyServer(tc.raw, "")
		if ok != tc.wantOK || info.Protocol != tc.wantProt || info.Host != tc.wantHost || info.Port != tc.wantPort {
			t.Errorf("parseWindowsProxyServer(%q) = (%+v, %v), want (%q, %q, %q, %v)",
				tc.raw, info, ok, tc.wantProt, tc.wantHost, tc.wantPort, tc.wantOK)
		}
	}

	gotBypass := normalizeWindowsProxyOverride("<local>;*.corp.internal;10.*")
	if !strings.Contains(gotBypass, "localhost") || !strings.Contains(gotBypass, "127.*") || !strings.Contains(gotBypass, "::1") || !strings.Contains(gotBypass, "*.corp.internal") {
		t.Fatalf("normalizeWindowsProxyOverride = %q", gotBypass)
	}
}

func TestSaveConfigHotReloadsServerAndAllScopes(t *testing.T) {
	t.Cleanup(func() {
		setMaclawLLMProxy(proxyutil.Config{})
		setAgentToolProxy(proxyutil.Config{})
		setServerNetProxy(proxyutil.Config{})
	})
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.DefaultProxyEnabled = true
	cfg.DefaultProxyProtocol = "http"
	cfg.DefaultProxyHost = "127.0.0.1"
	cfg.DefaultProxyPort = "7899"
	cfg.DefaultProxyScopeMaclaw = true
	cfg.DefaultProxyScopeAgent = true
	cfg.DefaultProxyScopeServer = true
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	req := &http.Request{URL: &url.URL{Scheme: "https", Host: "hub.example.com", Path: "/api/health"}}
	u, err := serverOrEnvProxy(req)
	if err != nil || u == nil || u.Host != "127.0.0.1:7899" {
		t.Fatalf("serverOrEnvProxy = (%v, %v), want 127.0.0.1:7899", u, err)
	}
	u2, err := llmOrEnvProxy(req)
	if err != nil || u2 == nil || u2.Host != "127.0.0.1:7899" {
		t.Fatalf("llmOrEnvProxy = (%v, %v), want 127.0.0.1:7899", u2, err)
	}

	if _, err := app.PatchConfigFields(map[string]interface{}{"default_proxy_scope_server": false}); err != nil {
		t.Fatalf("PatchConfigFields disable server scope: %v", err)
	}
	u3, err := serverOrEnvProxy(req)
	if err != nil {
		t.Fatalf("serverOrEnvProxy after disable: %v", err)
	}
	if u3 != nil && u3.Host == "127.0.0.1:7899" {
		t.Fatal("server proxy still active after disabling default_proxy_scope_server")
	}
}

func TestProxyConfigDualTargetHubCenterAndFallback(t *testing.T) {
	healthOK := true
	hubCenter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Via-Test-Proxy") != "1" {
			http.Error(w, "direct access blocked", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/health" {
			if healthOK {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true}`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Path == "/api/client/quality" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(hubCenter.Close)

	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Via-Test-Proxy") != "1" {
			http.Error(w, "direct access blocked", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(probe.Close)

	trace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ip=198.51.100.7\n"))
	}))
	t.Cleanup(trace.Close)

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	t.Cleanup(proxy.Close)

	u, _ := url.Parse(proxy.URL)
	host, port, _ := net.SplitHostPort(u.Host)

	prevProbe, prevTrace := proxyProbeURL, proxyTraceURL
	proxyProbeURL, proxyTraceURL = probe.URL, trace.URL
	t.Cleanup(func() {
		proxyProbeURL, proxyTraceURL = prevProbe, prevTrace
	})

	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)

	app := &App{testHomeDir: tmpHome}
	cfg, _ := app.LoadConfig()
	cfg.RemoteHubCenterURL = hubCenter.URL
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig hubcenter: %v", err)
	}

	res, err := app.TestProxyConfig(map[string]interface{}{
		"enabled":  true,
		"protocol": "http",
		"host":     host,
		"port":     port,
	})
	if err != nil {
		t.Fatalf("TestProxyConfig (health 200): %v", err)
	}
	if ok, _ := res["ok"].(bool); !ok {
		t.Fatalf("expected ok=true, got %#v", res)
	}
	hc, _ := res["hubcenter"].(map[string]interface{})
	if hcOK, _ := hc["ok"].(bool); !hcOK {
		t.Fatalf("expected hubcenter.ok=true, got %#v", hc)
	}
	inet, _ := res["internet"].(map[string]interface{})
	if inetOK, _ := inet["ok"].(bool); !inetOK {
		t.Fatalf("expected internet.ok=true, got %#v", inet)
	}

	// Now test 404 fallback from /api/health -> /api/client/quality.
	healthOK = false
	res2, err := app.TestProxyConfig(map[string]interface{}{
		"enabled":  true,
		"protocol": "http",
		"host":     host,
		"port":     port,
	})
	if err != nil {
		t.Fatalf("TestProxyConfig (health 404 fallback): %v", err)
	}
	hc2, _ := res2["hubcenter"].(map[string]interface{})
	if hcOK, _ := hc2["ok"].(bool); !hcOK {
		t.Fatalf("expected hubcenter fallback ok=true, got %#v", hc2)
	}
}

func TestIsImportantLogLineAllowsProxyDiagnostics(t *testing.T) {
	if !isImportantLogLine("2026/12/31 10:00:00 [proxy] route scope=maclaw host=api.example.com via=configured proxy=http://127.0.0.1:7890") {
		t.Fatal("expected [proxy] log line to bypass log_detail=off filter")
	}
}

func TestFormatProxyPatchSummaryRedactsSecrets(t *testing.T) {
	patch := map[string]interface{}{
		"default_proxy_enabled":  true,
		"default_proxy_host":     "127.0.0.1",
		"default_proxy_port":     "7890",
		"default_proxy_username": "alice",
		"default_proxy_password": "secret-password",
	}
	got := formatProxyPatchSummary(patch)
	if strings.Contains(got, "alice") || strings.Contains(got, "secret-password") {
		t.Fatalf("formatProxyPatchSummary leaked secrets: %q", got)
	}
	if !strings.Contains(got, "enabled=true") || !strings.Contains(got, "username=***") || !strings.Contains(got, "password=***") {
		t.Fatalf("unexpected formatProxyPatchSummary: %q", got)
	}
	if strings.Contains(got, "scope_maclaw") {
		t.Fatalf("partial patch summary should omit untouched fields: %q", got)
	}
}

func TestSummarizeProxyEnvVarsRedactsCredentials(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("HTTPS_PROXY", "http://alice:secret-pass@127.0.0.1:7890")
	t.Setenv("NO_PROXY", "localhost,127.0.0.1")

	got := summarizeProxyEnvVars()
	if strings.Contains(got, "alice") || strings.Contains(got, "secret-pass") {
		t.Fatalf("summarizeProxyEnvVars leaked credentials: %q", got)
	}
	if !strings.Contains(got, "HTTPS_PROXY=http://127.0.0.1:7890") {
		t.Fatalf("unexpected summarizeProxyEnvVars output: %q", got)
	}
	if strings.Count(got, "127.0.0.1:7890") != 1 {
		t.Fatalf("expected case-insensitive duplicate env var to be collapsed: %q", got)
	}
}
