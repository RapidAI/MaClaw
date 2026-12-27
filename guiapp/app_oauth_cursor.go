package guiapp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/cursorcode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"

	"github.com/pkg/browser"
)

// CursorAuthInfo is the deep link the frontend shows when the browser did
// not open. There is no user code: approval happens on Cursor's page.
type CursorAuthInfo struct {
	AuthURL       string `json:"auth_url"`
	BrowserOpened bool   `json:"browser_opened"`
}

type cursorLoginFlow struct {
	ctx        context.Context
	login      *cursorcode.Login
	generation uint64
	finish     func()
	claim      func(func() error) error
}

// StartCursorOAuth opens Cursor's PKCE login page. The frontend then calls
// WaitCursorOAuth, which polls until the account approves.
func (a *App) StartCursorOAuth() (CursorAuthInfo, error) {
	if cfg, err := a.LoadConfig(); err == nil {
		oauth.ApplyProxyFromAppConfig(cfg)
	}
	parent, finish, claim := a.beginOAuthFlow(cursorcode.LoginLifetime())
	a.oauthMu.Lock()
	ownedGen := a.oauthGeneration
	a.oauthMu.Unlock()
	login, err := cursorcode.StartLogin()
	if err != nil {
		finish()
		return CursorAuthInfo{}, fmt.Errorf("Cursor 登录初始化失败: %w", err)
	}
	if !cursorcode.IsApprovalURL(login.AuthURL) {
		finish()
		return CursorAuthInfo{}, fmt.Errorf("Cursor 授权地址无效")
	}
	flow := &cursorLoginFlow{
		ctx:        parent,
		login:      login,
		generation: ownedGen,
		finish:     finish,
		claim:      claim,
	}
	a.oauthMu.Lock()
	if parent.Err() != nil {
		a.oauthMu.Unlock()
		finish()
		return CursorAuthInfo{}, fmt.Errorf("Cursor 登录已取消或超时")
	}
	previous := a.cursorLogin
	a.cursorLogin = flow
	a.cursorOwnedGen = ownedGen
	a.oauthMu.Unlock()
	if previous != nil && previous.finish != nil {
		previous.finish()
	}
	info := CursorAuthInfo{AuthURL: login.AuthURL}
	if err := browser.OpenURL(login.AuthURL); err != nil {
		log.Printf("[cursor] browser open failed: %s", browserOpenReason(err))
	} else if parent.Err() == nil {
		info.BrowserOpened = true
	}
	if parent.Err() != nil {
		a.oauthMu.Lock()
		if a.cursorLogin == flow {
			a.cursorLogin = nil
		}
		a.oauthMu.Unlock()
		flow.finish()
		a.clearCursorOwnedGen(ownedGen)
		return CursorAuthInfo{}, fmt.Errorf("Cursor 登录已取消或超时")
	}
	return info, nil
}

// pollCursorLogin waits for the browser approval. Tests replace it so a
// saved login can be checked without talking to Cursor.
var pollCursorLogin = cursorcode.Poll

// WaitCursorOAuth blocks until Cursor releases a token pair or the login is cancelled.
func (a *App) WaitCursorOAuth() (string, error) {
	a.oauthMu.Lock()
	flow := a.cursorLogin
	a.cursorLogin = nil
	a.oauthMu.Unlock()
	if flow == nil || flow.ctx == nil || flow.login == nil || flow.finish == nil || flow.claim == nil {
		return "", fmt.Errorf("没有正在进行的 Cursor 登录")
	}
	defer func() {
		flow.finish()
		a.clearCursorOwnedGen(flow.generation)
	}()
	token, err := pollCursorLogin(flow.ctx, flow.login)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("Cursor 登录已取消或超时")
		}
		return "", fmt.Errorf("Cursor 登录失败: %w", err)
	}
	if err := flow.claim(func() error {
		return a.saveCursorLogin(token)
	}); err != nil {
		return "", err
	}
	// The account token is already stored. The settings Test button still
	// owns the chat probe, which this host cannot run for Cursor.
	return "Cursor 登录成功", nil
}

// CancelCursorOAuth stops an in-progress Cursor login.
func (a *App) CancelCursorOAuth() {
	a.oauthMu.Lock()
	flow := a.cursorLogin
	owns := a.cursorOwnedGen != 0 && a.cursorOwnedGen == a.oauthGeneration
	if flow != nil && flow.generation != a.oauthGeneration {
		flow = nil
	} else if flow != nil {
		a.cursorLogin = nil
	}
	var cancel context.CancelFunc
	if owns && flow == nil && a.oauthCancel != nil {
		a.oauthGeneration++
		cancel = a.oauthCancel
		a.oauthCancel = nil
		a.cursorOwnedGen = 0
	} else if owns {
		a.cursorOwnedGen = 0
	}
	a.oauthMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if flow != nil && flow.finish != nil {
		flow.finish()
	}
}

func (a *App) clearCursorOwnedGen(gen uint64) {
	a.oauthMu.Lock()
	if a.cursorOwnedGen == gen {
		a.cursorOwnedGen = 0
	}
	a.oauthMu.Unlock()
}

func (a *App) saveCursorLogin(token cursorcode.Token) error {
	if strings.TrimSpace(token.AccessToken) == "" {
		return fmt.Errorf("Cursor 登录未返回访问令牌")
	}
	data := a.GetMaclawLLMProviders()
	for i, p := range data.Providers {
		if !corelib.MaclawLLMProviderNameEqual(p.Name, cursorcode.Name) || !normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
			continue
		}
		data.Providers[i].URL = cursorcode.APIBase
		data.Providers[i].Protocol = cursorcode.Protocol
		data.Providers[i].AuthType = "oauth"
		data.Providers[i].WireAPI = ""
		data.Providers[i].AgentType = ""
		if strings.TrimSpace(data.Providers[i].Model) == "" {
			data.Providers[i].Model = cursorcode.DefaultModel
		}
		if len(data.Providers[i].Models) == 0 {
			data.Providers[i].Models = cursorcode.Models()
		}
		if data.Providers[i].ContextLength <= 0 {
			data.Providers[i].ContextLength = cursorcode.ContextLength
		}
		data.Providers[i].Key = token.AccessToken
		data.Providers[i].OAuthAccessToken = token.AccessToken
		data.Providers[i].RefreshToken = token.RefreshToken
		data.Providers[i].TokenExpiresAt = token.ExpiresAt
		data.Providers[i].ConnectionTestPassed = false
		if err := a.SaveMaclawLLMProviders(data.Providers, cursorcode.Name); err != nil {
			return fmt.Errorf("保存 Cursor 登录配置失败: %w", err)
		}
		if a.credentialStore != nil {
			stored := &oauth.StoredCredential{
				Type:           "oauth",
				AccessToken:    token.AccessToken,
				RawAccessToken: token.AccessToken,
				RefreshToken:   token.RefreshToken,
				ExpiresAt:      token.ExpiresAt,
			}
			if err := a.credentialStore.Modify(cursorcode.StoreID, func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
				return stored, nil
			}); err != nil {
				log.Printf("[cursor] credential store save failed: %v", err)
			}
		}
		a.kickDesktopBotOAuthSync()
		return nil
	}
	return fmt.Errorf("未找到 Cursor provider")
}
