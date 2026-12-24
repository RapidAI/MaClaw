package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/botforge"
	"github.com/RapidAI/CodeClaw/corelib/gitforge"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

// desktopRepoRelayDial dials host:port through the owner's online MaClaw GUI
// via Hub's local-relay forward grant. Tests replace this hook.
var desktopRepoRelayDial = desktopRepoRelayDialLive

// desktopRepoSocksOpen opens a SOCKS5 proxy inside the cloud desktop container
// backed by the owner's online MaClaw GUI. Tests replace this hook.
var desktopRepoSocksOpen = desktopRepoSocksOpenLive

var (
	repoSocksCacheMu sync.Mutex
	repoSocksCache   = map[string]int{} // instanceID -> 127.0.0.1:<port>
)

var repoSocksPortRe = regexp.MustCompile(`127\.0\.0\.1:(\d+)`)

func desktopRepoSocksOpenLive(ctx context.Context, scope agentruntime.Scope) (int, error) {
	if !desktopHubConfigured() && !localRelayTestEnabled {
		return 0, fmt.Errorf("local relay is not configured on this server")
	}
	text, err := localRelayTunnel(ctx, scope, localrelay.KindSocks, "", 0, 0)
	if err != nil {
		return 0, err
	}
	m := repoSocksPortRe.FindStringSubmatch(text)
	if len(m) < 2 {
		return 0, fmt.Errorf("local relay socks proxy did not report a listening port")
	}
	port, err := strconv.Atoi(m[1])
	if err != nil || port <= 0 || port > 65535 {
		return 0, fmt.Errorf("invalid local relay socks port %q", m[1])
	}
	return port, nil
}

func desktopRepoEnsureSocksPort(ctx context.Context, scope agentruntime.Scope, forceNew bool) (int, error) {
	key := strings.TrimSpace(scope.InstanceID)
	if key == "" {
		key = strings.TrimSpace(scope.UserID)
	}
	if !forceNew && key != "" {
		repoSocksCacheMu.Lock()
		port := repoSocksCache[key]
		repoSocksCacheMu.Unlock()
		if port > 0 {
			return port, nil
		}
	}
	port, err := desktopRepoSocksOpen(ctx, scope)
	if err != nil {
		return 0, err
	}
	if key != "" {
		repoSocksCacheMu.Lock()
		repoSocksCache[key] = port
		repoSocksCacheMu.Unlock()
	}
	return port, nil
}

func desktopRepoDropSocksPort(scope agentruntime.Scope) {
	key := strings.TrimSpace(scope.InstanceID)
	if key == "" {
		key = strings.TrimSpace(scope.UserID)
	}
	if key == "" {
		return
	}
	repoSocksCacheMu.Lock()
	delete(repoSocksCache, key)
	repoSocksCacheMu.Unlock()
}

func desktopRepoSocksEnvPrefix(port int) string {
	proxy := fmt.Sprintf("socks5h://127.0.0.1:%d", port)
	return fmt.Sprintf("export ALL_PROXY=%s HTTP_PROXY=%s HTTPS_PROXY=%s NO_PROXY=127.0.0.1,localhost\n", proxy, proxy, proxy)
}

func desktopRepoRelayDialLive(ctx context.Context, scope agentruntime.Scope, host string, port int) (net.Conn, error) {
	client := desktopHubClientFromEnv()
	if client == nil {
		return nil, fmt.Errorf("local relay is not configured on this server")
	}
	reply, err := localRelayCall(ctx, scope, "grant_forward", map[string]any{
		"host": host,
		"port": port,
	})
	if err != nil {
		return nil, err
	}
	dialer := &localrelay.ConnDialer{
		HubURL: client.baseURL,
		Token:  reply.Token,
	}
	return dialer.Dial(ctx)
}

func splitDialHostPort(address string) (string, int, error) {
	host, portStr, err := net.SplitHostPort(address)
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, fmt.Errorf("invalid port %q", portStr)
	}
	return host, port, nil
}

func isRepoDialNetworkError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"no such host",
		"connection refused",
		"connection timed out",
		"i/o timeout",
		"network is unreachable",
		"no route to host",
		"could not resolve host",
		"failed to connect",
		"couldn't connect to server",
		"unable to access",
		"dial tcp",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

// desktopRepoHTTPClientFor returns an HTTP client for forge API calls.
// When desktopRepoHTTP has a custom Transport (unit tests), it is returned
// as-is. Otherwise intranet hosts dial directly through local-relay, and
// public hosts fall back to local-relay if a direct dial fails.
func desktopRepoHTTPClientFor(scope agentruntime.Scope, targetURL string) *http.Client {
	if desktopRepoHTTP != nil && desktopRepoHTTP.Transport != nil {
		return desktopRepoHTTP
	}
	if !desktopHubConfigured() && !localRelayTestEnabled {
		return desktopRepoHTTP
	}
	directDialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := splitDialHostPort(addr)
			if err != nil {
				return directDialer.DialContext(ctx, network, addr)
			}
			// Intranet hosts cannot be reached from the cloud directly; go
			// straight through the owner's online GUI via local-relay.
			if gitforge.IsIntranetHost(host) {
				return desktopRepoRelayDial(ctx, scope, host, port)
			}
			conn, directErr := directDialer.DialContext(ctx, network, addr)
			if directErr == nil {
				return conn, nil
			}
			if !isRepoDialNetworkError(directErr) {
				return nil, directErr
			}
			relayConn, relayErr := desktopRepoRelayDial(ctx, scope, host, port)
			if relayErr != nil {
				return nil, directErr
			}
			return relayConn, nil
		},
	}
	_ = targetURL
	return &http.Client{
		Timeout:   35 * time.Second,
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return fmt.Errorf("redirect refused")
		},
	}
}

func desktopRepoClientFor(scope agentruntime.Scope, token, service, targetURL string) *gitforge.Client {
	c := desktopRepoClient(scope, token, service)
	c.HTTP = desktopRepoHTTPClientFor(scope, targetURL)
	return c
}

func repoTargetHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func isSocksProxyFailure(text string, err error) bool {
	combined := strings.ToLower(text)
	if err != nil {
		combined += " " + strings.ToLower(err.Error())
	}
	return strings.Contains(combined, "127.0.0.1") ||
		strings.Contains(combined, "socks") ||
		strings.Contains(combined, "proxy")
}

func runContainerRepoScriptViaSocks(ctx context.Context, scope agentruntime.Scope, script string, secretNames []string) (string, error) {
	port, err := desktopRepoEnsureSocksPort(ctx, scope, false)
	if err != nil {
		return "", err
	}
	text, runErr := desktopContainerBashSecrets(ctx, scope, desktopRepoSocksEnvPrefix(port)+script, secretNames)
	if runErr != nil && isSocksProxyFailure(text, runErr) {
		// Cached SOCKS listener may have expired after idle timeout; reopen once.
		desktopRepoDropSocksPort(scope)
		if port2, err2 := desktopRepoEnsureSocksPort(ctx, scope, true); err2 == nil {
			return desktopContainerBashSecrets(ctx, scope, desktopRepoSocksEnvPrefix(port2)+script, secretNames)
		}
	}
	return text, runErr
}

// desktopRunContainerRepoScript executes a git or curl script inside the cloud
// desktop container, automatically routing intranet hosts (and unreachable
// public hosts on network failure) through the owner's local-relay SOCKS5 proxy.
func desktopRunContainerRepoScript(ctx context.Context, scope agentruntime.Scope, targetURL, script string, secretNames []string) (string, error) {
	host := repoTargetHost(targetURL)
	relayReady := desktopHubConfigured() || localRelayTestEnabled
	if gitforge.IsIntranetHost(host) && relayReady {
		text, err := runContainerRepoScriptViaSocks(ctx, scope, script, secretNames)
		if err != nil && strings.Contains(err.Error(), "local relay") {
			return "", fmt.Errorf("无法通过本机中继连接内网仓库（%s）：%v。请确认 MaClaw 桌面端在线且允许本地网络访问。", host, err)
		}
		return text, err
	}

	text, err := desktopContainerBashSecrets(ctx, scope, script, secretNames)
	if err == nil {
		return text, nil
	}
	if !relayReady || !isRepoDialNetworkError(fmt.Errorf("%s %s", text, err.Error())) {
		return text, err
	}
	proxyText, proxyErr := runContainerRepoScriptViaSocks(ctx, scope, script, secretNames)
	if proxyErr != nil && proxyText == "" {
		return text, err
	}
	return proxyText, proxyErr
}

var (
	forgeRefreshMu    sync.Mutex
	forgeRefreshLocks = map[string]*sync.Mutex{}
)

func forgeRefreshLock(tenant, user string) *sync.Mutex {
	key := tenant + "\x00" + user
	forgeRefreshMu.Lock()
	defer forgeRefreshMu.Unlock()
	m := forgeRefreshLocks[key]
	if m == nil {
		m = &sync.Mutex{}
		forgeRefreshLocks[key] = m
	}
	return m
}

// desktopRefreshGitLabOAuth renews an expiring (or 401-rejected when force=true)
// team-wide GitLab OAuth token and atomically persists the rotated pair.
func desktopRefreshGitLabOAuth(ctx context.Context, scope agentruntime.Scope, force bool) (string, bool) {
	tenant, user := desktopOwnerForgeAccount(scope)
	if tenant == "" || user == "" {
		return "", false
	}
	file, ok := readDesktopForgeSecret(tenant, user, botforge.GitLab)
	if !ok || !file.GitLabBearer || strings.TrimSpace(file.RefreshToken) == "" {
		return "", false
	}
	now := time.Now()
	if !force && (file.ExpiresAt <= 0 || now.Unix() < file.ExpiresAt-120) {
		return file.Token, false
	}
	mu := forgeRefreshLock(tenant, user)
	mu.Lock()
	defer mu.Unlock()

	// Re-read under lock in case another goroutine already rotated this token.
	latest, ok := readDesktopForgeSecret(tenant, user, botforge.GitLab)
	if !ok || !latest.GitLabBearer || strings.TrimSpace(latest.RefreshToken) == "" {
		return "", false
	}
	if !force && latest.ExpiresAt > 0 && time.Now().Unix() < latest.ExpiresAt-120 {
		return latest.Token, true
	}
	if force && latest.Token != file.Token && latest.Token != "" {
		return latest.Token, true
	}
	origin := strings.TrimSpace(latest.Host)
	if origin == "" {
		origin = oauth.GitLabDefaultOrigin
	}
	httpClient := desktopRepoHTTPClientFor(scope, origin)
	tok, err := oauth.RefreshGitLabOAuthToken(ctx, httpClient, origin, latest.RefreshToken, latest.ClientID, latest.ClientSecret, latest.RedirectURI)
	if err != nil {
		return "", false
	}
	nextRefresh := strings.TrimSpace(tok.RefreshToken)
	if nextRefresh == "" {
		nextRefresh = latest.RefreshToken
	}
	nextExp := tok.ExpiresAtUnix(time.Now())
	if nextExp == 0 {
		nextExp = latest.ExpiresAt
	}
	if err := writeDesktopForgeSecret(tenant, user, botforge.GitLab, botforge.SyncRequest{
		Service:      botforge.GitLab,
		Host:         origin,
		Token:        strings.TrimSpace(tok.AccessToken),
		GitLabBearer: true,
		RefreshToken: nextRefresh,
		ExpiresAt:    nextExp,
		ClientID:     latest.ClientID,
		ClientSecret: latest.ClientSecret,
		RedirectURI:  latest.RedirectURI,
	}); err != nil {
		return "", false
	}
	return strings.TrimSpace(tok.AccessToken), true
}

func isRepoUnauthorizedError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{
		"401",
		"unauthorized",
		"invalid_token",
		"token has expired",
		"http basic: access denied",
		"authentication failed",
	} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}
