package guiapp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/minimaxcode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"

	"github.com/pkg/browser"
)

// MiniMaxCodeDeviceInfo is returned to the frontend for the device login.
// The approval URL carries the user code, so callers log the open failure
// only, never the URL.
type MiniMaxCodeDeviceInfo struct {
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	BrowserOpened           bool   `json:"browser_opened"`
}

// minimaxCodeLogin is one in-flight device approval. CN and Global share
// the slot: starting the other edition cancels this one.
type minimaxCodeLogin struct {
	ctx        context.Context
	profile    minimaxcode.Profile
	auth       minimaxcode.DeviceAuthorization
	generation uint64
	finish     func()
	claim      func(func() error) error
}

// StartMiniMaxCodeOAuth begins the browser device login for MiniMax Code
// or MiniMax Code 国际版. An empty name is the mainland site. The frontend
// shows the user code, then calls WaitMiniMaxCodeOAuth.
func (a *App) StartMiniMaxCodeOAuth(providerName string) (MiniMaxCodeDeviceInfo, error) {
	profile, err := minimaxCodeProfileForStart(providerName)
	if err != nil {
		return MiniMaxCodeDeviceInfo{}, err
	}
	if cfg, err := a.LoadConfig(); err == nil {
		oauth.ApplyProxyFromAppConfig(cfg)
	}
	parent, finish, claim := a.beginOAuthFlow(minimaxcode.MaxLoginLifetime())
	a.oauthMu.Lock()
	ownedGen := a.oauthGeneration
	a.oauthMu.Unlock()
	device, err := minimaxcode.RequestDeviceAuthorization(parent, profile)
	if err != nil {
		finish()
		a.clearMiniMaxOwnedGen(ownedGen)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return MiniMaxCodeDeviceInfo{}, fmt.Errorf("MiniMax Code 登录已取消或超时")
		}
		return MiniMaxCodeDeviceInfo{}, fmt.Errorf("MiniMax Code 设备码请求失败: %w", err)
	}
	approvalURL := device.VerificationURIComplete
	if approvalURL == "" {
		approvalURL = device.VerificationURI
	}
	if !minimaxcode.IsApprovalURL(approvalURL) {
		finish()
		a.clearMiniMaxOwnedGen(ownedGen)
		return MiniMaxCodeDeviceInfo{}, fmt.Errorf("MiniMax Code 授权地址无效")
	}
	if err := parent.Err(); err != nil {
		finish()
		a.clearMiniMaxOwnedGen(ownedGen)
		return MiniMaxCodeDeviceInfo{}, fmt.Errorf("MiniMax Code 登录已取消或超时")
	}
	waitCtx, waitCancel := context.WithTimeout(parent, minimaxcode.LoginLifetime(device.ExpiresIn))
	flow := &minimaxCodeLogin{
		ctx:        waitCtx,
		profile:    profile,
		auth:       device,
		generation: ownedGen,
		finish: func() {
			waitCancel()
			finish()
		},
		claim: claim,
	}
	a.oauthMu.Lock()
	if parent.Err() != nil {
		a.oauthMu.Unlock()
		flow.finish()
		a.clearMiniMaxOwnedGen(ownedGen)
		return MiniMaxCodeDeviceInfo{}, fmt.Errorf("MiniMax Code 登录已取消或超时")
	}
	previous := a.minimaxLogin
	a.minimaxLogin = flow
	a.minimaxOwnedGen = ownedGen
	a.oauthMu.Unlock()
	if previous != nil && previous.finish != nil {
		previous.finish()
	}

	info := MiniMaxCodeDeviceInfo{
		UserCode:                device.UserCode,
		VerificationURI:         device.VerificationURI,
		VerificationURIComplete: device.VerificationURIComplete,
	}
	if err := browser.OpenURL(approvalURL); err != nil {
		log.Printf("[minimax-code] browser open failed: %s", browserOpenReason(err))
	} else if parent.Err() == nil {
		info.BrowserOpened = true
	}
	if parent.Err() != nil {
		a.oauthMu.Lock()
		if a.minimaxLogin == flow {
			a.minimaxLogin = nil
		}
		a.oauthMu.Unlock()
		flow.finish()
		a.clearMiniMaxOwnedGen(ownedGen)
		return MiniMaxCodeDeviceInfo{}, fmt.Errorf("MiniMax Code 登录已取消或超时")
	}
	return info, nil
}

func minimaxCodeProfileForStart(name string) (minimaxcode.Profile, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return minimaxcode.CN(), nil
	}
	profile, ok := minimaxcode.ProfileByName(name)
	if !ok {
		return minimaxcode.Profile{}, fmt.Errorf("未知的 MiniMax Code 服务商 %q", name)
	}
	return profile, nil
}

func (a *App) clearMiniMaxOwnedGen(gen uint64) {
	a.oauthMu.Lock()
	if a.minimaxOwnedGen == gen {
		a.minimaxOwnedGen = 0
	}
	a.oauthMu.Unlock()
}

// WaitMiniMaxCodeOAuth blocks until the browser approval finishes or is cancelled.
func (a *App) WaitMiniMaxCodeOAuth() (string, error) {
	a.oauthMu.Lock()
	flow := a.minimaxLogin
	a.minimaxLogin = nil
	a.oauthMu.Unlock()
	if flow == nil || flow.ctx == nil || flow.finish == nil || flow.claim == nil || flow.auth.UserCode == "" {
		return "", fmt.Errorf("没有正在进行的 MiniMax Code 登录")
	}
	defer func() {
		flow.finish()
		a.clearMiniMaxOwnedGen(flow.generation)
	}()

	token, err := minimaxcode.PollUntilAuthorized(flow.ctx, flow.profile, flow.auth)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("MiniMax Code 登录已取消或超时")
		}
		return "", fmt.Errorf("MiniMax Code 登录失败: %w", err)
	}
	if err := flow.claim(func() error {
		return a.saveMiniMaxCodeLogin(flow.profile, token)
	}); err != nil {
		return "", err
	}
	return a.oauthLoginSuccessMessage(flow.profile.Name, flow.profile.Name+" 登录成功")
}

// CancelMiniMaxCodeOAuth cancels an in-progress MiniMax Code device login.
// A login that has not reached Wait is dropped here so it cannot be polled later.
func (a *App) CancelMiniMaxCodeOAuth() {
	a.oauthMu.Lock()
	flow := a.minimaxLogin
	owns := a.minimaxOwnedGen != 0 && a.minimaxOwnedGen == a.oauthGeneration
	if flow != nil && flow.generation != a.oauthGeneration {
		flow = nil
	} else if flow != nil {
		a.minimaxLogin = nil
	}
	var cancel context.CancelFunc
	if owns && flow == nil && a.oauthCancel != nil {
		a.oauthGeneration++
		cancel = a.oauthCancel
		a.oauthCancel = nil
		a.minimaxOwnedGen = 0
	} else if owns {
		a.minimaxOwnedGen = 0
	}
	a.oauthMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if flow != nil && flow.finish != nil {
		flow.finish()
	}
}

func (a *App) saveMiniMaxCodeLogin(profile minimaxcode.Profile, token minimaxcode.Token) error {
	if strings.TrimSpace(token.AccessToken) == "" {
		return fmt.Errorf("MiniMax Code 登录未返回访问令牌")
	}
	data := a.GetMaclawLLMProviders()
	for i, p := range data.Providers {
		if p.Name != profile.Name || !normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
			continue
		}
		// A new device login replaces the previous grant. ApplyTokenResult
		// would keep an omitted refresh token, and the next request would
		// spend that already-replaced single-use token.
		updated := oauth.ReplaceLoginCredential(p, minimaxCodeTokenResult(token))
		updated.OAuthIssuedAt = nextMiniMaxGrantIssuedAt()
		updated.URL = profile.APIBase
		updated.Protocol = "anthropic"
		updated.AuthType = "oauth"
		updated.WireAPI = ""
		updated.AgentType = ""
		updated.ConnectionTestPassed = false
		if strings.TrimSpace(updated.Model) == "" {
			updated.Model = minimaxcode.DefaultModel
		}
		if len(updated.Models) == 0 {
			updated.Models = minimaxcode.Models()
		}
		data.Providers[i] = updated
		if err := a.SaveMaclawLLMProviders(data.Providers, profile.Name); err != nil {
			return fmt.Errorf("保存 MiniMax Code 登录配置失败: %w", err)
		}
		if a.credentialStore != nil {
			stored := &oauth.StoredCredential{
				Type:           "oauth",
				AccessToken:    updated.Key,
				RawAccessToken: updated.OAuthAccessToken,
				RefreshToken:   updated.RefreshToken,
				ExpiresAt:      updated.TokenExpiresAt,
				IssuedAt:       updated.OAuthIssuedAt,
			}
			if err := a.credentialStore.Modify(profile.StoreID, func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
				return stored, nil
			}); err != nil {
				// Config already holds this grant, stamped newer than the
				// store row. The next read keeps that grant, and the next
				// ensure copies it over the previous refresh token. Spending
				// the old token here would sign the account out.
				log.Printf("[minimax-code] credential store save failed: %v", err)
			}
		}
		a.kickCloudMiniMaxTokenSync()
		return nil
	}
	return fmt.Errorf("未找到 %s provider", profile.Name)
}

// minimaxGrantIssuedAt keeps two grants issued in the same millisecond
// ordered. The value itself stays a unix millisecond so it still increases
// across process restarts.
var minimaxGrantIssuedAt atomic.Int64

func nextMiniMaxGrantIssuedAt() int64 {
	now := time.Now().UnixMilli()
	for {
		prev := minimaxGrantIssuedAt.Load()
		next := now
		if next <= prev {
			next = prev + 1
		}
		if minimaxGrantIssuedAt.CompareAndSwap(prev, next) {
			return next
		}
	}
}

// minimaxConfigGrantWins reports that the provider record is a later MiniMax
// Code login than the credential-store row. The access tokens differ, so the
// stored refresh token belongs to the grant this login replaced.
func minimaxConfigGrantWins(provider corelib.MaclawLLMProvider, cred *oauth.StoredCredential) bool {
	if cred == nil || provider.OAuthIssuedAt == 0 || provider.OAuthIssuedAt <= cred.IssuedAt {
		return false
	}
	if !minimaxcode.IsProviderName(provider.Name) {
		return false
	}
	configAccess := strings.TrimSpace(provider.Key)
	return configAccess != "" && configAccess != strings.TrimSpace(cred.AccessToken)
}

func minimaxCodeTokenResult(token minimaxcode.Token) *oauth.TokenResult {
	return &oauth.TokenResult{
		AccessToken:    token.AccessToken,
		RawAccessToken: token.AccessToken,
		RefreshToken:   token.RefreshToken,
		ExpiresIn:      token.ExpiresIn,
	}
}
