package proxyutil

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestNormalizedProtocolAndHost(t *testing.T) {
	got := Config{Enabled: true, Protocol: "SOCKS5H", Host: " 127.0.0.1 ", Port: "1080"}.Normalized()
	if got.Protocol != "socks5" || got.Host != "127.0.0.1" || got.Port != "1080" {
		t.Fatalf("Normalized = %+v", got)
	}
	if u := got.ProxyURL(); u != "socks5://127.0.0.1:1080" {
		t.Fatalf("ProxyURL = %q", u)
	}
	off := EnabledNormalized(Config{Enabled: false, Host: "127.0.0.1", Port: "1080"})
	if off != (Config{}) {
		t.Fatalf("disabled config should zero, got %+v", off)
	}

	userOnly := Config{Protocol: "http", Host: "127.0.0.1", Port: "7890", Username: "alice"}.ProxyURL()
	if userOnly != "http://alice@127.0.0.1:7890" {
		t.Fatalf("username-only ProxyURL = %q", userOnly)
	}
	if err := ApplyToTransport(nil, Config{Enabled: true, Host: "127.0.0.1", Port: "7890"}); err == nil {
		t.Fatal("nil transport should fail")
	}
}

func TestIPv6HostPortAndProxyURL(t *testing.T) {
	cfg := Config{
		Enabled:  true,
		Protocol: "http",
		Host:     "[::1]",
		Port:     "7890",
		Username: "user@corp",
		Password: "p@ss:word/1",
	}.Normalized()
	if cfg.Host != "::1" {
		t.Fatalf("Normalized IPv6 Host = %q, want ::1", cfg.Host)
	}
	if hp := cfg.HostPort(); hp != "[::1]:7890" {
		t.Fatalf("HostPort = %q, want [::1]:7890", hp)
	}
	if u := cfg.ProxyURL(); !strings.Contains(u, "[::1]:7890") || !strings.Contains(u, "p%40ss%3Aword%2F1") {
		t.Fatalf("ProxyURL = %q", u)
	}
}

func TestDynamicProxyAndWebSocketConfig(t *testing.T) {
	var dp DynamicProxy
	req, _ := http.NewRequest(http.MethodGet, "https://example.com/api", nil)
	if u, err := dp.ProxyFunc(req); err != nil || u != nil {
		t.Fatalf("empty DynamicProxy = (%v, %v), want (nil, nil)", u, err)
	}

	httpCfg := Config{Enabled: true, Protocol: "http", Host: "127.0.0.1", Port: "7890", Bypass: "*.internal,10.*"}
	if !dp.Set(httpCfg) {
		t.Fatal("first Set should report changed=true")
	}
	if dp.Set(httpCfg) {
		t.Fatal("identical Set should report changed=false")
	}
	u, err := dp.ProxyFunc(req)
	if err != nil || u == nil || u.Host != "127.0.0.1:7890" {
		t.Fatalf("DynamicProxy ProxyFunc = (%v, %v), want 127.0.0.1:7890", u, err)
	}
	bypassReq, _ := http.NewRequest(http.MethodGet, "https://svc.internal/api", nil)
	if u, err := dp.ProxyFunc(bypassReq); err != nil || u != nil {
		t.Fatalf("bypassed host should return nil proxy, got (%v, %v)", u, err)
	}

	pfn, dialCtx := dp.WebSocketProxyConfig()
	if pfn == nil || dialCtx != nil {
		t.Fatalf("HTTP proxy WS config should return proxyFn and nil dialCtx")
	}

	socksCfg := Config{Enabled: true, Protocol: "socks5", Host: "127.0.0.1", Port: "1080"}
	if !dp.Set(socksCfg) {
		t.Fatal("switching to socks5 should report changed=true")
	}
	pfn, dialCtx = dp.WebSocketProxyConfig()
	if pfn != nil || dialCtx == nil {
		t.Fatalf("SOCKS5 proxy WS config should return nil proxyFn and non-nil dialCtx")
	}
}

func TestEnvVarsAndApplyEnv(t *testing.T) {
	cfg := Config{Enabled: true, Protocol: "http", Host: "127.0.0.1", Port: "7890", Bypass: "corp.local;\n*.internal\r\n10.*"}
	vars := cfg.EnvVars()
	if vars["HTTP_PROXY"] != "http://127.0.0.1:7890" || vars["https_proxy"] != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected proxy vars: %#v", vars)
	}
	noProxy := vars["NO_PROXY"]
	if strings.ContainsAny(noProxy, "\r\n") {
		t.Fatalf("NO_PROXY %q must not contain raw newlines", noProxy)
	}
	for _, want := range []string{"localhost", "127.0.0.1", "::1", "corp.local", "*.internal", "10.*"} {
		if !strings.Contains(noProxy, want) {
			t.Fatalf("NO_PROXY %q missing %q", noProxy, want)
		}
	}

	base := []string{"PATH=/usr/bin", "HTTP_PROXY=http://old:1234"}
	applied := ApplyEnv(base, cfg)
	foundNew := false
	for _, kv := range applied {
		if kv == "HTTP_PROXY=http://old:1234" {
			t.Fatalf("old HTTP_PROXY was not replaced: %v", applied)
		}
		if kv == "HTTP_PROXY=http://127.0.0.1:7890" {
			foundNew = true
		}
	}
	if !foundNew {
		t.Fatalf("new HTTP_PROXY not found in %v", applied)
	}
}

func TestShouldBypassPatterns(t *testing.T) {
	cfg := Config{Bypass: ".corp.local;10.0.0.0/8;fd00::/8;a*a;*.internal"}
	cases := []struct {
		host string
		want bool
	}{
		{"api.corp.local:443", true},
		{"corp.local", true},
		{"notcorp.local", false},
		{"10.23.4.5:8080", true},
		{"11.0.0.1", false},
		{"[fd00::1]:443", true},
		{"[fe80::1]:443", false},
		{"a", false},
		{"aa", true},
		{"abca", true},
		{"svc.internal", true},
	}
	for _, tc := range cases {
		if got := cfg.ShouldBypass(tc.host); got != tc.want {
			t.Fatalf("ShouldBypass(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

func TestApplyEnvStripsMixedCaseProxyKeys(t *testing.T) {
	cfg := Config{Enabled: true, Protocol: "http", Host: "127.0.0.1", Port: "7890"}
	base := []string{"PATH=/usr/bin", "Http_Proxy=http://stale:1111", "No_Proxy=old.local"}
	applied := ApplyEnv(base, cfg)
	for _, kv := range applied {
		if strings.HasPrefix(kv, "Http_Proxy=") || strings.HasPrefix(kv, "No_Proxy=") {
			t.Fatalf("mixed-case stale proxy env was not stripped: %v", applied)
		}
	}
}

func TestApplyToTransportSOCKS5UsesDialContext(t *testing.T) {
	tr := &http.Transport{}
	cfg := Config{Enabled: true, Protocol: "socks5", Host: "127.0.0.1", Port: "1080"}
	if err := ApplyToTransport(tr, cfg); err != nil {
		t.Fatalf("ApplyToTransport: %v", err)
	}
	if tr.DialContext == nil || tr.Dial != nil || tr.Proxy != nil {
		t.Fatalf("expected DialContext!=nil, Dial==nil, Proxy==nil; got DialContext=%v Dial=%v Proxy=%v", tr.DialContext != nil, tr.Dial != nil, tr.Proxy != nil)
	}
}

func TestConfigSummaryRedactsCredentials(t *testing.T) {
	if got := (Config{Enabled: false, Username: "alice", Password: "secret"}).Summary(); got != "enabled=false" {
		t.Fatalf("disabled Summary = %q", got)
	}
	cfg := Config{
		Enabled:  true,
		Protocol: "SOCKS5H",
		Host:     "127.0.0.1",
		Port:     "1080",
		Username: "alice",
		Password: "secret-password",
		Bypass:   "localhost;127.0.0.1",
	}
	summary := cfg.Summary()
	if strings.Contains(summary, "alice") || strings.Contains(summary, "secret-password") {
		t.Fatalf("Summary leaked credentials: %q", summary)
	}
	if !strings.Contains(summary, "auth=true") || !strings.Contains(summary, "protocol=socks5") || !strings.Contains(summary, "addr=127.0.0.1:1080") {
		t.Fatalf("unexpected Summary: %q", summary)
	}
}

func TestRedactedURLStripsUserinfo(t *testing.T) {
	if got := RedactedURL(nil); got != "" {
		t.Fatalf("RedactedURL(nil) = %q, want empty", got)
	}
	u, err := url.Parse("http://user:pass@127.0.0.1:7890")
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if got := RedactedURL(u); got != "http://127.0.0.1:7890" {
		t.Fatalf("RedactedURL = %q, want http://127.0.0.1:7890", got)
	}
	if u.User == nil {
		t.Fatal("RedactedURL mutated original URL")
	}
}

func TestDynamicProxyResolveProxyDecisions(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	var dp DynamicProxy
	req, _ := http.NewRequest(http.MethodGet, "https://example.com/path", nil)
	bypassReq, _ := http.NewRequest(http.MethodGet, "https://localhost:8080/health", nil)

	// Disabled with no env -> direct
	if u, via, err := dp.ResolveProxy(req); err != nil || via != "direct" || u != nil {
		t.Fatalf("expected direct, got u=%v via=%q err=%v", u, via, err)
	}

	// Enabled -> configured / bypass
	dp.Set(Config{Enabled: true, Protocol: "http", Host: "127.0.0.1", Port: "7890", Bypass: "localhost"})
	if u, via, err := dp.ResolveProxy(req); err != nil || via != "configured" || u == nil || u.Host != "127.0.0.1:7890" {
		t.Fatalf("expected configured, got u=%v via=%q err=%v", u, via, err)
	}
	if u, via, err := dp.ResolveProxy(bypassReq); err != nil || via != "bypass" || u != nil {
		t.Fatalf("expected bypass, got u=%v via=%q err=%v", u, via, err)
	}
}
