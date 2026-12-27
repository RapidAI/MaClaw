package guiapp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/devecocode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"

	"github.com/pkg/browser"
)

// ─────────────────────────────────────────────────────────────────────────────
// DevEco Code OAuth — Wails Bindings (Huawei browser callback login)
// ─────────────────────────────────────────────────────────────────────────────

// DevEcoCodeAuthInfo is returned to the frontend for the browser login.
type DevEcoCodeAuthInfo struct {
	AuthURL       string `json:"auth_url"`
	BrowserOpened bool   `json:"browser_opened"`
}

// devecoLoginFlow stores one in-flight DevEco browser login. The loopback
// listener binds during StartDevEcoOAuth, so the approval page can redirect
// back before the frontend reaches WaitDevEcoOAuth.
type devecoLoginFlow struct {
	ctx        context.Context
	login      *devecocode.Login
	generation uint64
	finish     func()
	claim      func(func() error) error
}

// Seams so tests can drive the login without talking to Huawei.
var (
	devEcoWaitCallback = func(ctx context.Context, login *devecocode.Login) (devecocode.CallbackData, error) {
		return login.Wait(ctx)
	}
	devEcoExchange     = devecocode.Exchange
	devEcoLoginOutcome = func(a *App) (string, error) {
		return a.oauthLoginSuccessMessage(devecocode.Name, devecocode.Name+" 登录成功")
	}
)

// StartDevEcoOAuth binds the local callback listener and opens Huawei's
// DevEco Code approval page. The frontend then calls WaitDevEcoOAuth.
func (a *App) StartDevEcoOAuth() (DevEcoCodeAuthInfo, error) {
	if cfg, err := a.LoadConfig(); err == nil {
		oauth.ApplyProxyFromAppConfig(cfg)
	}
	parent, finish, claim := a.beginOAuthFlow(devecocode.LoginLifetime() + 45*time.Second)
	a.oauthMu.Lock()
	ownedGen := a.oauthGeneration
	a.oauthMu.Unlock()
	login, err := devecocode.StartLogin()
	if err != nil {
		finish()
		return DevEcoCodeAuthInfo{}, fmt.Errorf("DevEco Code 登录初始化失败: %w", err)
	}
	if !devecocode.IsApprovalURL(login.AuthURL) {
		login.Cancel()
		finish()
		return DevEcoCodeAuthInfo{}, fmt.Errorf("DevEco Code 授权地址无效")
	}
	flow := &devecoLoginFlow{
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
		return DevEcoCodeAuthInfo{}, fmt.Errorf("DevEco Code 登录已取消或超时")
	}
	previous := a.devecoLogin
	a.devecoLogin = flow
	a.devecoOwnedGen = ownedGen
	a.oauthMu.Unlock()
	if previous != nil {
		previous.login.Cancel()
		if previous.finish != nil {
			previous.finish()
		}
	}
	if err := parent.Err(); err != nil {
		a.oauthMu.Lock()
		if a.devecoLogin == flow {
			a.devecoLogin = nil
		}
		a.oauthMu.Unlock()
		login.Cancel()
		finish()
		a.clearDevEcoOwnedGen(ownedGen)
		return DevEcoCodeAuthInfo{}, fmt.Errorf("DevEco Code 登录已取消或超时")
	}
	info := DevEcoCodeAuthInfo{AuthURL: login.AuthURL}
	if err := browser.OpenURL(login.AuthURL); err != nil {
		log.Printf("[deveco-code] browser open failed: %s", strings.TrimSpace(browserOpenReason(err)))
	} else if parent.Err() == nil {
		info.BrowserOpened = true
	}
	if parent.Err() != nil {
		a.oauthMu.Lock()
		if a.devecoLogin == flow {
			a.devecoLogin = nil
		}
		a.oauthMu.Unlock()
		login.Cancel()
		finish()
		a.clearDevEcoOwnedGen(ownedGen)
		return DevEcoCodeAuthInfo{}, fmt.Errorf("DevEco Code 登录已取消或超时")
	}
	return info, nil
}

// WaitDevEcoOAuth blocks until the browser callback lands, the temporary
// token is exchanged for an account token, and the result is saved.
func (a *App) WaitDevEcoOAuth() (string, error) {
	a.oauthMu.Lock()
	flow := a.devecoLogin
	a.devecoLogin = nil
	a.oauthMu.Unlock()
	if flow == nil || flow.ctx == nil || flow.login == nil || flow.finish == nil || flow.claim == nil {
		return "", fmt.Errorf("没有正在进行的 DevEco Code 登录")
	}
	defer func() {
		flow.login.Cancel()
		flow.finish()
		a.clearDevEcoOwnedGen(flow.generation)
	}()
	callback, err := devEcoWaitCallback(flow.ctx, flow.login)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("DevEco Code 登录已取消或超时")
		}
		return "", fmt.Errorf("DevEco Code 登录失败: %w", err)
	}
	token, err := devEcoExchange(flow.ctx, callback.TempToken)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("DevEco Code 登录已取消或超时")
		}
		return "", fmt.Errorf("DevEco Code 登录失败: %w", err)
	}
	if err := flow.claim(func() error {
		return a.saveDevEcoLogin(token)
	}); err != nil {
		return "", err
	}
	return devEcoLoginOutcome(a)
}

// CancelDevEcoOAuth stops an in-progress DevEco Code login.
func (a *App) CancelDevEcoOAuth() {
	a.oauthMu.Lock()
	flow := a.devecoLogin
	owns := a.devecoOwnedGen != 0 && a.devecoOwnedGen == a.oauthGeneration
	if flow != nil && flow.generation != a.oauthGeneration {
		flow = nil
	} else if flow != nil {
		a.devecoLogin = nil
	}
	var cancel context.CancelFunc
	if owns && flow == nil && a.oauthCancel != nil {
		a.oauthGeneration++
		cancel = a.oauthCancel
		a.oauthCancel = nil
		a.devecoOwnedGen = 0
	} else if owns {
		a.devecoOwnedGen = 0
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

// devEcoTokenResult adapts one DevEco grant to the shared OAuth token shape.
// The JWT stays in RefreshToken so the credential store refreshes with it.
func devEcoTokenResult(token devecocode.Token) *oauth.TokenResult {
	expiresIn := 0
	if token.ExpiresAt > 0 {
		if remaining := time.Until(time.Unix(token.ExpiresAt, 0)); remaining > 0 {
			expiresIn = int(remaining.Seconds())
		}
	}
	refresh := strings.TrimSpace(token.JWTToken)
	if refresh == "" {
		refresh = strings.TrimSpace(token.RefreshToken)
	}
	return &oauth.TokenResult{
		AccessToken:    token.AccessToken,
		RawAccessToken: token.AccessToken,
		RefreshToken:   refresh,
		ExpiresIn:      expiresIn,
	}
}

func (a *App) clearDevEcoOwnedGen(gen uint64) {
	a.oauthMu.Lock()
	if a.devecoOwnedGen == gen {
		a.devecoOwnedGen = 0
	}
	a.oauthMu.Unlock()
}

// saveDevEcoLogin persists a completed DevEco Code login into the provider
// snapshot and the credential store. The JWT is the refresh credential for
// this protocol, so it stays in RefreshToken; token fields carry the
// short-lived access token.
func (a *App) saveDevEcoLogin(token devecocode.Token) error {
	if strings.TrimSpace(token.AccessToken) == "" {
		return fmt.Errorf("DevEco Code 登录未返回访问令牌")
	}
	jwtToken := strings.TrimSpace(token.JWTToken)
	if jwtToken == "" {
		jwtToken = strings.TrimSpace(token.RefreshToken)
	}
	refreshCredential := jwtToken
	if refreshCredential == "" {
		refreshCredential = strings.TrimSpace(token.RefreshToken)
	}
	data := a.GetMaclawLLMProviders()
	for i, p := range data.Providers {
		if !devecocode.IsProviderName(p.Name) || !normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
			continue
		}
		data.Providers[i].URL = devecocode.APIBase
		data.Providers[i].Protocol = "openai"
		data.Providers[i].AuthType = "oauth"
		data.Providers[i].WireAPI = ""
		data.Providers[i].AgentType = ""
		if strings.TrimSpace(data.Providers[i].Model) == "" {
			data.Providers[i].Model = devecocode.DefaultModel
		}
		if len(data.Providers[i].Models) == 0 {
			data.Providers[i].Models = devecocode.DefaultModels()
		}
		if data.Providers[i].ContextLength <= 0 {
			data.Providers[i].ContextLength = devecocode.ContextLength
		}
		data.Providers[i].Key = token.AccessToken
		data.Providers[i].OAuthAccessToken = token.AccessToken
		data.Providers[i].RefreshToken = refreshCredential
		data.Providers[i].TokenExpiresAt = token.ExpiresAt
		data.Providers[i].ConnectionTestPassed = false
		if err := a.SaveMaclawLLMProviders(data.Providers, devecocode.Name); err != nil {
			return fmt.Errorf("保存 %s 登录配置失败: %w", devecocode.Name, err)
		}
		if a.credentialStore != nil {
			stored := &oauth.StoredCredential{
				Type:           "oauth",
				AccessToken:    token.AccessToken,
				RawAccessToken: token.AccessToken,
				RefreshToken:   refreshCredential,
				ExpiresAt:      token.ExpiresAt,
				UserID:         token.UserID,
				Email:          token.UserName,
			}
			if err := a.credentialStore.Modify(devecocode.StoreID, func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
				return stored, nil
			}); err != nil {
				// The provider record already has the token; a later request
				// copies it into the store, so a store glitch is not a failed login.
				log.Printf("[deveco-code] credential store save failed: %v", err)
			}
		}
		a.kickDesktopBotOAuthSync()
		return nil
	}
	return fmt.Errorf("未找到 %s provider", devecocode.Name)
}
