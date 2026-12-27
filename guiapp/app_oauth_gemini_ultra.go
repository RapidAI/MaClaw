package guiapp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/googleaiultra"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/oauth"

	"github.com/pkg/browser"
)

// ─────────────────────────────────────────────────────────────────────────────
// Gemini Ultra OAuth — Wails Bindings (Google AI Ultra PKCE + DPoP loopback)
// ─────────────────────────────────────────────────────────────────────────────

// GeminiUltraAuthInfo is returned to the frontend when the browser login starts.
type GeminiUltraAuthInfo struct {
	AuthURL       string `json:"auth_url"`
	BrowserOpened bool   `json:"browser_opened"`
}

type geminiUltraLoginFlow struct {
	ctx        context.Context
	login      *googleaiultra.Login
	generation uint64
	finish     func()
	claim      func(func() error) error
}

// Seams so tests can drive the login without opening a browser or hitting Google.
var (
	geminiUltraWaitCallback = func(ctx context.Context, login *googleaiultra.Login) (googleaiultra.CallbackData, error) {
		return login.Wait(ctx)
	}
	geminiUltraExchange     = googleaiultra.Exchange
	geminiUltraOpenBrowser  = browser.OpenURL
	geminiUltraLoginOutcome = func(a *App) (string, error) {
		return a.oauthLoginSuccessMessage(googleaiultra.Name, googleaiultra.Name+" 登录成功")
	}
)

// geminiUltraProvider returns the built-in Gemini Ultra preset row. It ships
// pi's Google AI Ultra desktop OAuth client as the default; a provider-level
// client ID/secret or the MACLAW_GOOGLE_AI_ULTRA_* environment variables can
// override it.
func geminiUltraProvider() corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:            googleaiultra.Name,
		URL:             googleaiultra.APIBase,
		Model:           googleaiultra.DefaultModel,
		Models:          googleaiultra.DefaultModels(),
		Protocol:        googleaiultra.Protocol,
		AuthType:        "oauth",
		SupportsVision:  true,
		VisionModels:    googleaiultra.DefaultModels(),
		ContextLength:   googleaiultra.ContextLength,
		MaxOutputTokens: googleaiultra.MaxOutputTokens,
		TimeoutSec:      corelib.DefaultLLMTimeoutSec,
	}
}

// normalizeGeminiUltraProvider keeps Gemini Ultra on its Interactions OAuth path
// while preserving any user-entered model, context window, and client credentials.
func normalizeGeminiUltraProvider(provider, defaults corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.URL = defaults.URL
	provider.Protocol = defaults.Protocol
	provider.AuthType = defaults.AuthType
	provider.WireAPI = ""
	provider.AgentType = ""
	if strings.TrimSpace(provider.Model) == "" {
		provider.Model = defaults.Model
	}
	if len(provider.Models) == 0 {
		provider.Models = defaults.Models
	}
	if provider.ContextLength <= 0 {
		provider.ContextLength = defaults.ContextLength
	}
	if provider.MaxOutputTokens <= 0 {
		provider.MaxOutputTokens = defaults.MaxOutputTokens
	}
	// Every Gemini Ultra model accepts image input. Only seed the catalog when
	// nothing was recorded yet, so a saved probe result stays authoritative.
	if len(provider.VisionModels) == 0 && len(provider.VisionTestedModels) == 0 {
		provider.VisionModels = append([]string(nil), defaults.VisionModels...)
	}
	return provider
}

// StartGeminiUltraOAuth binds a loopback callback listener and opens Google's
// OAuth approval page. The supplied client ID/secret are authoritative: the
// settings dialog always passes the values currently in its fields, so a blank
// pair means "leave blank for the built-in client" (or the env override) even
// when the provider row still holds an older saved custom client. Empty falls
// through to env, then the built-in pi desktop client; a secret without a
// client ID is ignored.
func (a *App) StartGeminiUltraOAuth(clientID, clientSecret string) (GeminiUltraAuthInfo, error) {
	if cfg, err := a.LoadConfig(); err == nil {
		oauth.ApplyProxyFromAppConfig(cfg)
	}
	effectiveID := strings.TrimSpace(clientID)
	effectiveSecret := strings.TrimSpace(clientSecret)
	if effectiveID == "" {
		// A secret passed without its client ID cannot be paired with
		// whatever client is resolved next (env or built-in).
		effectiveSecret = ""
	}

	parent, finish, claim := a.beginOAuthFlow(googleaiultra.LoginLifetime() + 45*time.Second)
	a.oauthMu.Lock()
	ownedGen := a.oauthGeneration
	a.oauthMu.Unlock()

	login, err := googleaiultra.StartLogin(effectiveID, effectiveSecret)
	if err != nil {
		finish()
		return GeminiUltraAuthInfo{}, fmt.Errorf("Gemini Ultra 登录初始化失败: %w", err)
	}
	if !googleaiultra.IsAuthURL(login.AuthURL) {
		login.Cancel()
		finish()
		return GeminiUltraAuthInfo{}, fmt.Errorf("Gemini Ultra 授权地址无效")
	}

	flow := &geminiUltraLoginFlow{
		ctx:        parent,
		login:      login,
		generation: ownedGen,
		finish:     finish,
		claim:      claim,
	}
	a.oauthMu.Lock()
	if parent.Err() != nil {
		a.oauthMu.Unlock()
		login.Cancel()
		finish()
		return GeminiUltraAuthInfo{}, fmt.Errorf("Gemini Ultra 登录已取消或超时")
	}
	previous := a.geminiUltraLogin
	a.geminiUltraLogin = flow
	a.geminiUltraOwnedGen = ownedGen
	a.oauthMu.Unlock()
	if previous != nil {
		previous.login.Cancel()
		if previous.finish != nil {
			previous.finish()
		}
	}

	info := GeminiUltraAuthInfo{AuthURL: login.AuthURL}
	if err := geminiUltraOpenBrowser(login.AuthURL); err != nil {
		log.Printf("[gemini-ultra] browser open failed: %s", strings.TrimSpace(browserOpenReason(err)))
	} else if parent.Err() == nil {
		info.BrowserOpened = true
	}
	if parent.Err() != nil {
		a.oauthMu.Lock()
		if a.geminiUltraLogin == flow {
			a.geminiUltraLogin = nil
		}
		a.oauthMu.Unlock()
		login.Cancel()
		finish()
		a.clearGeminiUltraOwnedGen(ownedGen)
		return GeminiUltraAuthInfo{}, fmt.Errorf("Gemini Ultra 登录已取消或超时")
	}
	return info, nil
}

// WaitGeminiUltraOAuth waits for the loopback callback, exchanges the code with
// PKCE + DPoP proof, and persists the tokens, client ID, and DPoP keypair.
func (a *App) WaitGeminiUltraOAuth() (string, error) {
	a.oauthMu.Lock()
	flow := a.geminiUltraLogin
	a.geminiUltraLogin = nil
	a.oauthMu.Unlock()
	if flow == nil || flow.ctx == nil || flow.login == nil || flow.finish == nil || flow.claim == nil {
		return "", fmt.Errorf("没有正在进行的 Gemini Ultra 登录")
	}
	defer func() {
		flow.login.Cancel()
		flow.finish()
		a.clearGeminiUltraOwnedGen(flow.generation)
	}()

	cb, err := geminiUltraWaitCallback(flow.ctx, flow.login)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("Gemini Ultra 登录已取消或超时")
		}
		return "", fmt.Errorf("Gemini Ultra 登录失败: %w", err)
	}
	token, err := geminiUltraExchange(flow.ctx, flow.login, cb)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("Gemini Ultra 登录已取消或超时")
		}
		return "", fmt.Errorf("Gemini Ultra 登录失败: %w", err)
	}
	if err := flow.claim(func() error {
		return a.saveGeminiUltraLogin(token)
	}); err != nil {
		return "", err
	}
	return geminiUltraLoginOutcome(a)
}

// CancelGeminiUltraOAuth stops an in-progress Gemini Ultra browser login.
func (a *App) CancelGeminiUltraOAuth() {
	a.oauthMu.Lock()
	flow := a.geminiUltraLogin
	owns := a.geminiUltraOwnedGen != 0 && a.geminiUltraOwnedGen == a.oauthGeneration
	if flow != nil && flow.generation != a.oauthGeneration {
		flow = nil
	} else if flow != nil {
		a.geminiUltraLogin = nil
	}
	var cancel context.CancelFunc
	if owns && flow == nil && a.oauthCancel != nil {
		a.oauthGeneration++
		cancel = a.oauthCancel
		a.oauthCancel = nil
		a.geminiUltraOwnedGen = 0
	} else if owns {
		a.geminiUltraOwnedGen = 0
	}
	a.oauthMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if flow != nil {
		flow.login.Cancel()
		if flow.finish != nil {
			flow.finish()
		}
	}
}

func (a *App) clearGeminiUltraOwnedGen(gen uint64) {
	a.oauthMu.Lock()
	if a.geminiUltraOwnedGen == gen {
		a.geminiUltraOwnedGen = 0
	}
	a.oauthMu.Unlock()
}

func geminiUltraTokenResult(token *googleaiultra.TokenResult) *oauth.TokenResult {
	if token == nil {
		return nil
	}
	return &oauth.TokenResult{
		AccessToken:    token.AccessToken,
		RawAccessToken: token.AccessToken,
		RefreshToken:   token.RefreshToken,
		ExpiresIn:      token.ExpiresIn,
	}
}

func (a *App) saveGeminiUltraLogin(token *googleaiultra.TokenResult) error {
	if token == nil || strings.TrimSpace(token.AccessToken) == "" {
		return fmt.Errorf("Gemini Ultra 登录未返回访问令牌")
	}
	expiresAt := time.Now().Unix() + int64(token.ExpiresIn)
	data := a.GetMaclawLLMProviders()
	for i, p := range data.Providers {
		if !googleaiultra.IsProviderName(p.Name) || !normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
			continue
		}
		data.Providers[i] = normalizeGeminiUltraProvider(data.Providers[i], geminiUltraProvider())
		data.Providers[i].Key = token.AccessToken
		data.Providers[i].OAuthAccessToken = token.AccessToken
		data.Providers[i].RefreshToken = token.RefreshToken
		data.Providers[i].TokenExpiresAt = expiresAt
		resolvedID := strings.TrimSpace(token.ClientID)
		resolvedSecret := strings.TrimSpace(token.ClientSecret)
		if resolvedID != "" {
			if (resolvedID == googleaiultra.DefaultClientID && resolvedSecret == googleaiultra.DefaultClientSecret) ||
				geminiUltraClientFromEnv(resolvedID, resolvedSecret) {
				// Never freeze the built-in desktop client or an env-supplied
				// client into the provider row: blank fields keep the env
				// override working and the settings UI showing "leave blank
				// for built-in". Clearing also drops a stale custom client a
				// previous login persisted, so a blank dialog cannot silently
				// keep using it on the next login.
				data.Providers[i].OAuthClientID = ""
				data.Providers[i].OAuthClientSecret = ""
			} else {
				data.Providers[i].OAuthClientID = resolvedID
				data.Providers[i].OAuthClientSecret = resolvedSecret
			}
		}
		data.Providers[i].ConnectionTestPassed = false
		if err := a.SaveMaclawLLMProviders(data.Providers, googleaiultra.Name); err != nil {
			return fmt.Errorf("保存 %s 登录配置失败: %w", googleaiultra.Name, err)
		}
		if a.credentialStore != nil {
			stored := &oauth.StoredCredential{
				Type:           "oauth",
				AccessToken:    token.AccessToken,
				RawAccessToken: token.AccessToken,
				RefreshToken:   token.RefreshToken,
				ExpiresAt:      expiresAt,
				DPoPPrivateKey: token.DPoPKeyPEM,
				DPoPNonce:      token.DPoPNonce,
				ClientID:       token.ClientID,
				ClientSecret:   token.ClientSecret,
				Scopes:         token.Scope,
			}
			if err := a.credentialStore.Modify(googleaiultra.StoreID, func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
				return stored, nil
			}); err != nil {
				log.Printf("[gemini-ultra] credential store save failed: %v", err)
			}
		}
		a.kickDesktopBotOAuthSync()
		return nil
	}
	return fmt.Errorf("未找到 %s provider", googleaiultra.Name)
}

// geminiUltraRefreshClient returns the OAuth client a refresh must use. The
// refresh token is bound to the client that minted it, so the client saved
// with the login wins over the provider row; the provider fields are only a
// fallback for a legacy store row that predates client persistence.
func geminiUltraRefreshClient(stored *oauth.StoredCredential, provider corelib.MaclawLLMProvider) (string, string) {
	// A stored client ID makes the stored pair authoritative, including an
	// intentionally empty secret (a PKCE public client); never pair a saved ID
	// with some other client's provider secret.
	if stored != nil {
		if clientID := strings.TrimSpace(stored.ClientID); clientID != "" {
			return clientID, strings.TrimSpace(stored.ClientSecret)
		}
	}
	return strings.TrimSpace(provider.OAuthClientID), strings.TrimSpace(provider.OAuthClientSecret)
}

// geminiUltraClientFromEnv reports whether the resolved client pair came from
// the MACLAW_GOOGLE_AI_ULTRA_* environment variables. Both halves must match:
// an env client ID alone must not turn an explicitly entered secret into an
// env-supplied pair, or saving would clear the secret the operator typed.
func geminiUltraClientFromEnv(clientID, clientSecret string) bool {
	id := strings.TrimSpace(os.Getenv(googleaiultra.EnvClientID))
	if id == "" || id != strings.TrimSpace(clientID) {
		return false
	}
	secret := strings.TrimSpace(os.Getenv(googleaiultra.EnvClientSecret))
	return secret == strings.TrimSpace(clientSecret)
}

// pingGeminiUltra sends a minimal Interactions call (Bearer OAuth token) to
// verify the Gemini Ultra login against Google's per-user-quota endpoint.
func (a *App) pingGeminiUltra(cfg corelib.MaclawLLMConfig) MaclawLLMStatus {
	if strings.TrimSpace(cfg.Key) == "" {
		return MaclawLLMStatus{Online: false, Configured: false, Error: "请先完成 Gemini Ultra OAuth 登录"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := llm.DoGoogleInteractionsRequest(
		ctx,
		cfg,
		[]interface{}{map[string]interface{}{"role": "user", "content": "ping"}},
		a.llmHTTPClient(20*time.Second),
		llm.OpenAIChatRequestOptions{Stream: false},
	)
	if err != nil {
		if msg := llm.ProviderErrorMessage(err); msg != "" {
			return MaclawLLMStatus{Online: false, Configured: true, Error: msg}
		}
		msg := strings.TrimSpace(err.Error())
		var httpErr *llm.HTTPStatusError
		if errors.As(err, &httpErr) && httpErr != nil {
			if body := strings.TrimSpace(string(httpErr.Body)); body != "" {
				if len(body) > 512 {
					body = body[:512]
				}
				msg += " " + body
			}
		}
		return MaclawLLMStatus{Online: false, Configured: true, Error: msg}
	}
	return MaclawLLMStatus{Online: true, Configured: true}
}
