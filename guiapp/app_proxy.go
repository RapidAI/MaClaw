package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/edgelink"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/mcp"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/proxyutil"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	coretool "github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

func proxyConfigFromApp(cfg corelib.AppConfig) proxyutil.Config {
	pc := proxyutil.Config{
		Enabled:  cfg.DefaultProxyEnabled,
		Protocol: cfg.DefaultProxyProtocol,
		Host:     cfg.DefaultProxyHost,
		Port:     cfg.DefaultProxyPort,
		Username: cfg.DefaultProxyUsername,
		Password: cfg.DefaultProxyPassword,
		Bypass:   cfg.DefaultProxyBypass,
	}
	if !pc.Enabled {
		return pc
	}
	return pc.Normalized()
}

func maclawProxyConfig(cfg corelib.AppConfig) proxyutil.Config {
	pc := proxyConfigFromApp(cfg)
	pc.Enabled = pc.Enabled && cfg.DefaultProxyScopeMaclaw
	return proxyutil.EnabledNormalized(pc)
}

func agentProxyConfig(cfg corelib.AppConfig) proxyutil.Config {
	pc := proxyConfigFromApp(cfg)
	pc.Enabled = pc.Enabled && cfg.DefaultProxyScopeAgent
	return proxyutil.EnabledNormalized(pc)
}

func serverProxyConfig(cfg corelib.AppConfig) proxyutil.Config {
	pc := proxyConfigFromApp(cfg)
	pc.Enabled = pc.Enabled && cfg.DefaultProxyScopeServer
	return proxyutil.EnabledNormalized(pc)
}

func proxyConfigChanged(oldCfg, newCfg corelib.AppConfig) bool {
	return oldCfg.DefaultProxyEnabled != newCfg.DefaultProxyEnabled ||
		oldCfg.DefaultProxyProtocol != newCfg.DefaultProxyProtocol ||
		oldCfg.DefaultProxyHost != newCfg.DefaultProxyHost ||
		oldCfg.DefaultProxyPort != newCfg.DefaultProxyPort ||
		oldCfg.DefaultProxyUsername != newCfg.DefaultProxyUsername ||
		oldCfg.DefaultProxyPassword != newCfg.DefaultProxyPassword ||
		oldCfg.DefaultProxyBypass != newCfg.DefaultProxyBypass ||
		oldCfg.DefaultProxyScopeMaclaw != newCfg.DefaultProxyScopeMaclaw ||
		oldCfg.DefaultProxyScopeAgent != newCfg.DefaultProxyScopeAgent ||
		oldCfg.DefaultProxyScopeServer != newCfg.DefaultProxyScopeServer
}

var (
	maclawLLMProxy proxyutil.DynamicProxy
	agentToolProxy proxyutil.DynamicProxy
	serverNetProxy proxyutil.DynamicProxy
)

func setMaclawLLMProxy(pc proxyutil.Config) {
	maclawLLMProxy.Set(pc)
}

func currentMaclawLLMProxy() proxyutil.Config {
	return maclawLLMProxy.Get()
}

func setAgentToolProxy(pc proxyutil.Config) {
	agentToolProxy.Set(pc)
}

func currentAgentToolProxy() proxyutil.Config {
	return agentToolProxy.Get()
}

func setServerNetProxy(pc proxyutil.Config) bool {
	return serverNetProxy.Set(pc)
}

func currentServerNetProxy() proxyutil.Config {
	return serverNetProxy.Get()
}

// maclawWebSocketProxyConfig returns Proxy / SOCKS5 NetDialContext for LLM WebSockets.
func maclawWebSocketProxyConfig() (
	func(*http.Request) (*url.URL, error),
	func(ctx context.Context, network, addr string) (net.Conn, error),
) {
	return maclawLLMProxy.WebSocketProxyConfig()
}

// serverWebSocketProxyConfig returns Proxy / SOCKS5 NetDialContext for Hub/Relay WebSockets.
func serverWebSocketProxyConfig() (
	func(*http.Request) (*url.URL, error),
	func(ctx context.Context, network, addr string) (net.Conn, error),
) {
	return serverNetProxy.WebSocketProxyConfig()
}

// skillProxyUpstreamTransport is the shared outbound pool for skill-local
// OpenAI proxies. It uses the same MaClaw proxy function as the AI assistant
// and keeps idle connections across skill runs instead of dialing DefaultTransport
// (two idle sockets per host) for every run.
var skillProxyUpstreamTransport = &http.Transport{
	Proxy: llmOrEnvProxy,
	DialContext: (&net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext,
	ForceAttemptHTTP2:   true,
	TLSHandshakeTimeout: 15 * time.Second,
	MaxIdleConns:        32,
	MaxIdleConnsPerHost: 8,
	IdleConnTimeout:     90 * time.Second,
}

// maclawLLMSharedTransport is the pooled transport for auxiliary LLM HTTP calls
// (vision probes, OCR, embedding, voice command, model list fetches).
var maclawLLMSharedTransport = &http.Transport{
	Proxy: llmOrEnvProxy,
	DialContext: (&net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext,
	ForceAttemptHTTP2:     true,
	TLSHandshakeTimeout:   10 * time.Second,
	ExpectContinueTimeout: time.Second,
	MaxIdleConns:          64,
	MaxIdleConnsPerHost:   16,
	IdleConnTimeout:       90 * time.Second,
}

// maclawLLMSharedClient returns a pooled HTTP client backed by maclawLLMSharedTransport.
func maclawLLMSharedClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: maclawLLMSharedTransport,
	}
}

// serverSharedTransport is the pooled outbound transport for HubCenter and
// non-Hub-TLS server HTTP requests when the server proxy scope is enabled.
var serverSharedTransport = &http.Transport{
	Proxy: serverOrEnvProxy,
	DialContext: (&net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext,
	ForceAttemptHTTP2:     true,
	TLSHandshakeTimeout:   10 * time.Second,
	ExpectContinueTimeout: time.Second,
	MaxIdleConns:          128,
	MaxIdleConnsPerHost:   32,
	IdleConnTimeout:       90 * time.Second,
}

// llmOrEnvProxy sends MaClaw-scope LLM HTTP through the saved proxy.
// When that scope is off, it falls back to HTTP_PROXY/HTTPS_PROXY.
func llmOrEnvProxy(req *http.Request) (*url.URL, error) {
	return maclawLLMProxy.ProxyFunc(req)
}

// serverOrEnvProxy sends Server-scope (Hub / HubCenter) HTTP through the saved proxy.
// When that scope is off, it falls back to HTTP_PROXY/HTTPS_PROXY.
func serverOrEnvProxy(req *http.Request) (*url.URL, error) {
	return serverNetProxy.ProxyFunc(req)
}

// serverHTTPClient returns a pooled HTTP client backed by serverSharedTransport.
func serverHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: serverSharedTransport,
	}
}

// wrapServerHTTPClient returns a shallow clone of client using serverSharedTransport
// when client is nil or uses the default nil Transport, preserving custom test transports.
func wrapServerHTTPClient(client *http.Client) *http.Client {
	if client == nil {
		return serverHTTPClient(30 * time.Second)
	}
	if client.Transport != nil {
		return client
	}
	cloned := *client
	cloned.Transport = serverSharedTransport
	return &cloned
}

// llmHTTPClientForTest lets hermetic tests intercept MaClaw-scope LLM HTTP
// (provider/assignment probes) without a real network. Package tests install
// it and must restore it via t.Cleanup; production leaves it nil.
var llmHTTPClientForTest func(timeout time.Duration) *http.Client

func (a *App) llmHTTPClient(timeout time.Duration) *http.Client {
	if llmHTTPClientForTest != nil {
		return llmHTTPClientForTest(timeout)
	}
	if timeout <= 0 {
		timeout = corelib.LLMProbeTotalTimeout
	}
	headerTimeout := timeout
	if headerTimeout > corelib.LLMProbeHeaderTimeout {
		headerTimeout = corelib.LLMProbeHeaderTimeout
	}
	dialTimeout := corelib.LLMProbeDialTimeout
	if timeout < dialTimeout {
		dialTimeout = timeout
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: llmOrEnvProxy,
			DialContext: (&net.Dialer{
				Timeout:   dialTimeout,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: headerTimeout,
			// One probe, then the client is discarded. Leaving the connection
			// idle would keep it until the transport is garbage-collected.
			DisableKeepAlives: true,
		},
	}
}

// applyConfiguredProxies applies the given config across all proxy scopes:
// MaClaw LLM / OAuth, Agent tools (web_search / web_fetch / public MCP / shell commands),
// and Server connections (Hub / HubCenter / relays / updater).
func (a *App) applyConfiguredProxies(cfg corelib.AppConfig) {
	agentPC := agentProxyConfig(cfg)
	setAgentToolProxy(agentPC)
	websearch.SetProxy(agentPC)
	mcp.SetPublicProxy(agentPC)
	coretool.SetProxyConfig(agentPC)

	maclawPC := maclawProxyConfig(cfg)
	oauth.ApplyProxyFromAppConfig(cfg)
	setMaclawLLMProxy(maclawPC)
	llm.SetProxy(maclawPC)
	skillProxyUpstreamTransport.CloseIdleConnections()
	maclawLLMSharedTransport.CloseIdleConnections()
	if maclawLLMPingClient != nil {
		maclawLLMPingClient.CloseIdleConnections()
	}
	if computerUseCaptionHTTP != nil {
		computerUseCaptionHTTP.CloseIdleConnections()
	}
	if pptStyleImportHTTPClient != nil {
		pptStyleImportHTTPClient.CloseIdleConnections()
	}

	serverPC := serverProxyConfig(cfg)
	serverChanged := setServerNetProxy(serverPC)
	remote.SetHubProxy(serverPC)
	edgelink.SetProxy(serverPC)
	serverSharedTransport.CloseIdleConnections()
	if hubHTTPClient != nil {
		hubHTTPClient.CloseIdleConnections()
	}
	if botFileHTTP != nil {
		botFileHTTP.CloseIdleConnections()
	}
	if notifHTTPClient != nil {
		notifHTTPClient.CloseIdleConnections()
	}
	if veFileRelayHTTPClient != nil {
		veFileRelayHTTPClient.CloseIdleConnections()
	}
	if mobileDigitalEmployeeHTTPClient != nil {
		mobileDigitalEmployeeHTTPClient.CloseIdleConnections()
	}
	if serverChanged && a != nil && a.remoteSessions != nil && a.remoteSessions.hubClient != nil {
		a.remoteSessions.hubClient.ReconnectForProxyChange()
	}
}

// GetProxyConfig returns the current proxy configuration for the frontend.
func (a *App) GetProxyConfig() map[string]interface{} {
	cfg, err := a.LoadConfig()
	if err != nil {
		return map[string]interface{}{"enabled": false}
	}
	return map[string]interface{}{
		"enabled":            cfg.DefaultProxyEnabled,
		"protocol":           cfg.DefaultProxyProtocol,
		"host":               cfg.DefaultProxyHost,
		"port":               cfg.DefaultProxyPort,
		"username":           cfg.DefaultProxyUsername,
		"password":           cfg.DefaultProxyPassword,
		"bypass":       cfg.DefaultProxyBypass,
		"scope_maclaw": cfg.DefaultProxyScopeMaclaw,
		"scope_agent":  cfg.DefaultProxyScopeAgent,
		"scope_server": cfg.DefaultProxyScopeServer,
	}
}

// SaveProxyConfig saves the proxy configuration from the frontend and applies it.
func (a *App) SaveProxyConfig(data map[string]interface{}) error {
	patch := make(map[string]interface{})
	if v, ok := data["enabled"].(bool); ok {
		patch["default_proxy_enabled"] = v
	}
	if _, ok := data["protocol"]; ok {
		protocol := proxyutil.Config{Protocol: formString(data, "protocol")}.Normalized().Protocol
		patch["default_proxy_protocol"] = protocol
	}
	if _, ok := data["host"]; ok {
		patch["default_proxy_host"] = strings.Trim(formString(data, "host"), "[]")
	}
	if _, ok := data["port"]; ok {
		port := formString(data, "port")
		if err := validateProxyPort(port); err != nil {
			return err
		}
		patch["default_proxy_port"] = port
	}
	if _, ok := data["username"]; ok {
		patch["default_proxy_username"] = formString(data, "username")
	}
	if _, ok := data["password"]; ok {
		patch["default_proxy_password"] = formString(data, "password")
	}
	if _, ok := data["bypass"]; ok {
		patch["default_proxy_bypass"] = formString(data, "bypass")
	}
	if v, ok := data["scope_maclaw"].(bool); ok {
		patch["default_proxy_scope_maclaw"] = v
	}
	if v, ok := data["scope_agent"].(bool); ok {
		patch["default_proxy_scope_agent"] = v
	}
	if v, ok := data["scope_server"].(bool); ok {
		patch["default_proxy_scope_server"] = v
	}
	if _, err := a.PatchConfigFields(patch); err != nil {
		return err
	}
	return nil
}


type detectedProxyInfo struct {
	Protocol string
	Host     string
	Port     string
	Username string
	Password string
	Bypass   string
	Source   string
}

// DetectSystemProxy inspects the OS proxy configuration (Windows Internet
// Settings registry, falling back to environment variables) so the settings
// UI can populate the form with one click.
func (a *App) DetectSystemProxy() map[string]interface{} {
	info, ok := detectPlatformSystemProxy()
	if !ok {
		return map[string]interface{}{"found": false}
	}
	return map[string]interface{}{
		"found":    true,
		"protocol": info.Protocol,
		"host":     info.Host,
		"port":     info.Port,
		"username": info.Username,
		"password": info.Password,
		"bypass":   info.Bypass,
		"source":   info.Source,
	}
}

func detectEnvSystemProxy() (detectedProxyInfo, bool) {
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		info, ok := parseSingleProxySpec(raw, "http")
		if !ok {
			continue
		}
		if noProxy := strings.TrimSpace(os.Getenv("NO_PROXY")); noProxy != "" {
			info.Bypass = strings.ReplaceAll(noProxy, ",", ";")
		} else if noProxy := strings.TrimSpace(os.Getenv("no_proxy")); noProxy != "" {
			info.Bypass = strings.ReplaceAll(noProxy, ",", ";")
		}
		info.Source = "env"
		return info, true
	}
	return detectedProxyInfo{}, false
}

func parseWindowsProxyServer(server, override string) (detectedProxyInfo, bool) {
	server = strings.TrimSpace(server)
	if server == "" {
		return detectedProxyInfo{}, false
	}
	bypass := normalizeWindowsProxyOverride(override)

	// Per-protocol map: e.g. "http=127.0.0.1:7890;https=127.0.0.1:7890;socks=127.0.0.1:7891"
	if strings.Contains(server, "=") {
		entries := make(map[string]string)
		for _, part := range strings.Split(server, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			kv := strings.SplitN(part, "=", 2)
			if len(kv) != 2 {
				continue
			}
			k := strings.ToLower(strings.TrimSpace(kv[0]))
			v := strings.TrimSpace(kv[1])
			if k != "" && v != "" {
				entries[k] = v
			}
		}
		for _, pref := range []struct {
			key      string
			defProto string
		}{
			{"https", "http"},
			{"http", "http"},
			{"socks", "socks5"},
			{"socks5", "socks5"},
		} {
			if raw, ok := entries[pref.key]; ok {
				if info, parsed := parseSingleProxySpec(raw, pref.defProto); parsed {
					info.Bypass = bypass
					return info, true
				}
			}
		}
		return detectedProxyInfo{}, false
	}

	info, ok := parseSingleProxySpec(server, "http")
	if !ok {
		return detectedProxyInfo{}, false
	}
	info.Bypass = bypass
	return info, true
}

func parseSingleProxySpec(raw, defaultProto string) (detectedProxyInfo, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return detectedProxyInfo{}, false
	}
	candidate := raw
	if !strings.Contains(candidate, "://") {
		if defaultProto == "" {
			defaultProto = "http"
		}
		candidate = defaultProto + "://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil || u.Hostname() == "" || u.Port() == "" {
		return detectedProxyInfo{}, false
	}
	proto := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch proto {
	case "https":
	case "socks", "socks5", "socks5h":
		proto = "socks5"
	default:
		proto = "http"
	}
	var user, pass string
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
	}
	return detectedProxyInfo{
		Protocol: proto,
		Host:     u.Hostname(),
		Port:     u.Port(),
		Username: user,
		Password: pass,
	}, true
}

func normalizeWindowsProxyOverride(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, 8)
	add := func(item string) {
		item = strings.TrimSpace(item)
		if item == "" {
			return
		}
		key := strings.ToLower(item)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	for _, token := range strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == ',' }) {
		t := strings.TrimSpace(token)
		if strings.EqualFold(t, "<local>") {
			add("localhost")
			add("127.*")
			add("::1")
			continue
		}
		add(t)
	}
	return strings.Join(out, ";")
}

// proxyProbeURL is Google's connectivity check: small response, typically
// unreachable from mainland networks without a working outbound proxy.
var proxyProbeURL = "https://www.google.com/generate_204"

// proxyTraceURL reports the egress IP through the same proxied client.
var proxyTraceURL = "https://1.1.1.1/cdn-cgi/trace"

// proxyHubCenterProbeURLsFn resolves HubCenter base URLs for TestProxyConfig.
// Tests may override this hook; nil uses the app's configured or default seeds.
var proxyHubCenterProbeURLsFn func(a *App) []string

func (a *App) hubCenterProbeURLsForProxyTest() []string {
	if proxyHubCenterProbeURLsFn != nil {
		return proxyHubCenterProbeURLsFn(a)
	}
	var seeds []string
	if a != nil {
		if cfg, err := a.LoadConfig(); err == nil {
			seeds = hubCenterSeedURLs(cfg)
		}
	}
	if len(seeds) == 0 {
		seeds = remote.DefaultRemoteHubCenterURLs
	}
	return remote.NormalizeHubCenterURLs(seeds)
}

func formString(data map[string]interface{}, key string) string {
	switch v := data[key].(type) {
	case string:
		if key == "password" {
			return v
		}
		return strings.TrimSpace(v)
	case json.Number:
		return v.String()
	case float64:
		if key == "port" {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return ""
	}
}

func proxyConfigFromForm(data map[string]interface{}) proxyutil.Config {
	enabled, _ := data["enabled"].(bool)
	pc := proxyutil.Config{
		Enabled:  enabled,
		Protocol: formString(data, "protocol"),
		Host:     formString(data, "host"),
		Port:     formString(data, "port"),
		Username: formString(data, "username"),
		Password: formString(data, "password"),
		Bypass:   formString(data, "bypass"),
	}
	if !enabled {
		return pc
	}
	return pc.Normalized()
}

func annotateProxyProbeError(msg string) string {
	if strings.Contains(msg, "certificate is valid for") || strings.Contains(msg, "certificate is not valid for") {
		return "TLS 证书与目标域名不匹配（网络劫持或代理异常）: " + msg
	}
	if strings.Contains(msg, "407") || strings.Contains(strings.ToLower(msg), "proxy authentication required") {
		return "代理认证失败（HTTP 407），请检查用户名和密码: " + msg
	}
	return msg
}

func redactProxySecrets(msg string, pc proxyutil.Config) string {
	if pc.Username != "" && pc.Password != "" {
		msg = strings.ReplaceAll(msg, url.UserPassword(pc.Username, pc.Password).String(), "***:***")
	}
	for _, secret := range []string{pc.Password, pc.Username} {
		if secret == "" {
			continue
		}
		msg = strings.ReplaceAll(msg, secret, "***")
		msg = strings.ReplaceAll(msg, url.PathEscape(secret), "***")
		msg = strings.ReplaceAll(msg, url.QueryEscape(secret), "***")
	}
	return msg
}

func validateProxyPort(port string) error {
	if port == "" {
		return nil
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("代理端口无效")
	}
	return nil
}

func fetchProxyEgressIP(ctx context.Context, client *http.Client) string {
	if proxyTraceURL == "" || client == nil {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, proxyTraceURL, nil)
	if err != nil {
		return ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "ip=") {
			continue
		}
		ip := strings.TrimSpace(strings.TrimPrefix(line, "ip="))
		if net.ParseIP(ip) != nil {
			return ip
		}
	}
	return ""
}

func probeHubCenterViaProxy(ctx context.Context, client *http.Client, pc proxyutil.Config, bases []string) map[string]interface{} {
	if len(bases) == 0 {
		return map[string]interface{}{
			"ok":      false,
			"skipped": true,
			"message": "未配置 HubCenter 地址",
		}
	}
	var lastResult map[string]interface{}
	for _, base := range bases {
		base = strings.TrimRight(strings.TrimSpace(base), "/")
		if base == "" {
			continue
		}
		for _, suffix := range []string{"/api/health", "/api/client/quality"} {
			target := base + suffix
			started := time.Now()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			if err != nil {
				lastResult = map[string]interface{}{
					"ok":         false,
					"target":     target,
					"latency_ms": time.Since(started).Milliseconds(),
					"message":    annotateProxyProbeError(redactProxySecrets(err.Error(), pc)),
				}
				break
			}
			req.Header.Set("User-Agent", "MaClaw-Proxy-Test/1.0")
			resp, err := client.Do(req)
			latency := time.Since(started).Milliseconds()
			if err != nil {
				lastResult = map[string]interface{}{
					"ok":         false,
					"target":     target,
					"latency_ms": latency,
					"message":    annotateProxyProbeError(redactProxySecrets(err.Error(), pc)),
				}
				break // network error for this base; try next candidate base
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16*1024))
			resp.Body.Close()

			if resp.StatusCode == http.StatusNotFound && suffix == "/api/health" {
				continue // fallback to /api/client/quality
			}
			if resp.StatusCode >= 200 && resp.StatusCode < 400 {
				return map[string]interface{}{
					"ok":         true,
					"target":     target,
					"status":     resp.StatusCode,
					"latency_ms": latency,
					"message":    "ok",
				}
			}
			lastResult = map[string]interface{}{
				"ok":         false,
				"target":     target,
				"status":     resp.StatusCode,
				"latency_ms": latency,
				"message":    fmt.Sprintf("HTTP %d", resp.StatusCode),
			}
			break
		}
	}
	if lastResult == nil {
		return map[string]interface{}{
			"ok":      false,
			"message": "HubCenter 探测失败",
		}
	}
	return lastResult
}

func probeInternetViaProxy(ctx context.Context, client *http.Client, pc proxyutil.Config) map[string]interface{} {
	traceCtx, cancelTrace := context.WithCancel(ctx)
	defer cancelTrace()

	ipCh := make(chan string, 1)
	go func() { ipCh <- fetchProxyEgressIP(traceCtx, client) }()

	started := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, proxyProbeURL, nil)
	if err != nil {
		return map[string]interface{}{
			"ok":         false,
			"target":     proxyProbeURL,
			"latency_ms": time.Since(started).Milliseconds(),
			"message":    annotateProxyProbeError(redactProxySecrets(err.Error(), pc)),
		}
	}
	req.Header.Set("User-Agent", "MaClaw-Proxy-Test/1.0")
	resp, err := client.Do(req)
	latency := time.Since(started).Milliseconds()
	if err != nil {
		return map[string]interface{}{
			"ok":         false,
			"target":     proxyProbeURL,
			"latency_ms": latency,
			"message":    annotateProxyProbeError(redactProxySecrets(err.Error(), pc)),
		}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32*1024))

	ok := resp.StatusCode >= 200 && resp.StatusCode < 400
	result := map[string]interface{}{
		"ok":         ok,
		"target":     proxyProbeURL,
		"status":     resp.StatusCode,
		"latency_ms": latency,
	}
	if !ok {
		result["message"] = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return result
	}
	select {
	case ip := <-ipCh:
		if ip != "" {
			result["egress_ip"] = ip
		}
	case <-time.After(250 * time.Millisecond):
	}
	result["message"] = "ok"
	return result
}

// TestProxyConfig concurrently probes both HubCenter reachability and an
// overseas HTTPS endpoint through the form's proxy settings (they do not have
// to be saved first). Bypass is cleared during the test so probes always
// exercise the proxy rather than silently succeeding via direct connection.
func (a *App) TestProxyConfig(data map[string]interface{}) (map[string]interface{}, error) {
	pc := proxyConfigFromForm(data)
	if !pc.Enabled {
		return nil, fmt.Errorf("请先启用代理")
	}
	if pc.Host == "" || pc.Port == "" {
		return nil, fmt.Errorf("请填写代理主机和端口")
	}
	if err := validateProxyPort(pc.Port); err != nil {
		return nil, err
	}
	probePC := pc
	probePC.Bypass = ""

	transport := &http.Transport{
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		DisableKeepAlives:     true,
	}
	if err := proxyutil.ApplyToTransport(transport, probePC); err != nil {
		return nil, err
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Timeout:   12 * time.Second,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	hubBases := a.hubCenterProbeURLsForProxyTest()
	var (
		internetRes  map[string]interface{}
		hubCenterRes map[string]interface{}
		wg           sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		internetRes = probeInternetViaProxy(ctx, client, pc)
	}()
	go func() {
		defer wg.Done()
		hubCenterRes = probeHubCenterViaProxy(ctx, client, pc, hubBases)
	}()
	wg.Wait()

	internetOK, _ := internetRes["ok"].(bool)
	hubCenterOK, _ := hubCenterRes["ok"].(bool)
	hubCenterSkipped, _ := hubCenterRes["skipped"].(bool)
	overallOK := internetOK || (!hubCenterSkipped && hubCenterOK)
	partial := !hubCenterSkipped && (internetOK != hubCenterOK)

	result := map[string]interface{}{
		"ok":        overallOK,
		"partial":   partial,
		"internet":  internetRes,
		"hubcenter": hubCenterRes,
	}
	// Preserve top-level fields for backward compatibility (prefer internet probe
	// when reachable, otherwise surface hubcenter probe details).
	primary := internetRes
	if !internetOK && hubCenterOK {
		primary = hubCenterRes
	}
	if target, ok := primary["target"].(string); ok {
		result["target"] = target
	}
	if status, ok := primary["status"]; ok {
		result["status"] = status
	}
	if latency, ok := primary["latency_ms"]; ok {
		result["latency_ms"] = latency
	}
	if ip, ok := internetRes["egress_ip"].(string); ok && ip != "" {
		result["egress_ip"] = ip
	}
	if overallOK {
		result["message"] = "ok"
	} else if msg, ok := primary["message"].(string); ok && msg != "" {
		result["message"] = msg
	} else {
		result["message"] = "代理连通性测试失败"
	}
	return result, nil
}
