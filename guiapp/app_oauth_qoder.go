package guiapp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/qoder"

	"github.com/pkg/browser"
)

// ─────────────────────────────────────────────────────────────────────────────
// Qoder OAuth — Wails Bindings (国内/国际 device login)
// ─────────────────────────────────────────────────────────────────────────────

// QoderDeviceInfo is returned to the frontend for the browser device login.
type QoderDeviceInfo struct {
	AuthURL       string `json:"auth_url"`
	BrowserOpened bool   `json:"browser_opened"`
}

// Start does not hit the network (the approval URL is computed locally), so
// the flow owns its flight slot here and Wait owns the polling below.
type qoderLoginFlow struct {
	ctx        context.Context
	profile    qoder.Profile
	login      *qoder.DeviceLogin
	generation uint64
	finish     func()
	claim      func(func() error) error
}

// StartQoderOAuth begins the browser device login for 国内版 or 国际版.
// It opens the approval page immediately; the frontend then calls
// WaitQoderOAuth to block until the user completes it.
func (a *App) StartQoderOAuth(edition string) (QoderDeviceInfo, error) {
	profile, ok := qoder.ProfileByEdition(edition)
	if !ok {
		return QoderDeviceInfo{}, fmt.Errorf("未知的 Qoder 版本 %q", edition)
	}
	if cfg, err := a.LoadConfig(); err == nil {
		oauth.ApplyProxyFromAppConfig(cfg)
	}
	// The approval window is 5 minutes; give the flow slot a small buffer on
	// top so a slow browser open cannot eat the whole lifetime.
	parent, finish, claim := a.beginOAuthFlow(qoder.LoginLifetime() + 45*time.Second)
	a.oauthMu.Lock()
	ownedGen := a.oauthGeneration
	a.oauthMu.Unlock()
	login, err := qoder.StartLogin(qoder.MachineID())
	if err != nil {
		finish()
		return QoderDeviceInfo{}, fmt.Errorf("Qoder 登录初始化失败: %w", err)
	}
	approvalURL := login.AuthURL(profile)
	if !qoder.IsApprovalURL(approvalURL) {
		finish()
		return QoderDeviceInfo{}, fmt.Errorf("Qoder 授权地址无效")
	}
	flow := &qoderLoginFlow{
		ctx:        parent,
		profile:    profile,
		login:      login,
		generation: ownedGen,
		finish:     finish,
		claim:      claim,
	}
	// The flow and its generation slot must be published together, and only
	// while the flow context is still alive. A concurrent second login cancels
	// this parent before bumping the global slot; storing a dead flow here
	// would otherwise replace a live one and fail both logins.
	a.oauthMu.Lock()
	if parent.Err() != nil {
		a.oauthMu.Unlock()
		finish()
		return QoderDeviceInfo{}, fmt.Errorf("Qoder 登录已取消或超时")
	}
	previous := a.qoderLogin
	a.qoderLogin = flow
	a.qoderOwnedGen = ownedGen
	a.oauthMu.Unlock()
	if previous != nil && previous.finish != nil {
		// A newer login replaces any older in-flight one.
		previous.finish()
	}
	info := QoderDeviceInfo{AuthURL: approvalURL}
	if err := browser.OpenURL(approvalURL); err != nil {
		// The failure reason may embed the URL; log only the reason.
		log.Printf("[qoder] browser open failed: %s", strings.TrimSpace(err.Error()))
	} else {
		info.BrowserOpened = true
	}
	return info, nil
}

// WaitQoderOAuth blocks until the browser approval finishes or is cancelled.
func (a *App) WaitQoderOAuth() (string, error) {
	a.oauthMu.Lock()
	flow := a.qoderLogin
	a.qoderLogin = nil
	a.oauthMu.Unlock()
	if flow == nil || flow.ctx == nil || flow.login == nil || flow.finish == nil || flow.claim == nil {
		return "", fmt.Errorf("没有正在进行的 Qoder 登录")
	}
	defer func() {
		flow.finish()
		a.clearQoderOwnedGen(flow.generation)
	}()
	token, err := qoder.PollUntilAuthorized(flow.ctx, flow.profile, flow.login)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("Qoder 登录已取消或超时")
		}
		return "", fmt.Errorf("Qoder 登录失败: %w", err)
	}
	// The model catalog lives behind an extra request; run it before the claim
	// so the expensive lookup never extends the global OAuth lock hold. It
	// rides the flow context: if a newer login already replaced this flow, the
	// fetch is cancelled instead of wasting the request.
	defaultModel, labels := a.fetchQoderLoginCatalog(flow.ctx, flow.profile, token)
	if err := flow.claim(func() error {
		return a.saveQoderLogin(flow.profile, token, defaultModel, labels)
	}); err != nil {
		return "", err
	}
	return a.oauthLoginSuccessMessage(flow.profile.Name, flow.profile.Name+" 登录成功")
}

// fetchQoderLoginCatalog reads every enabled model's display name. The
// default is the catalog default's display name, not its short key. ctx is
// the owning flow's context: when the flow itself already ended the fetch
// failure stays silent — that login is gone either way.
func (a *App) fetchQoderLoginCatalog(ctx context.Context, profile qoder.Profile, token qoder.Token) (defaultLabel string, labels []string) {
	catalogCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	models, _, err := qoder.ListModels(catalogCtx, profile, token.UserID, token.AccessToken)
	if err != nil || len(models) == 0 {
		if err != nil && ctx.Err() == nil {
			log.Printf("[qoder] provider=%s model catalog unavailable, keeping the fallback default", profile.Name)
		}
		return qoder.DefaultModelLabel, []string{qoder.DefaultModelLabel}
	}
	labels, defaultLabel = qoder.EnabledCatalog(models)
	if defaultLabel == "" {
		defaultLabel = qoder.DefaultModelLabel
	}
	if len(labels) == 0 {
		labels = []string{defaultLabel}
	}
	return defaultLabel, labels
}

// CancelQoderOAuth stops an in-progress Qoder device login. A login that has
// not reached Wait is dropped here so it cannot poll later.
func (a *App) CancelQoderOAuth() {
	a.oauthMu.Lock()
	flow := a.qoderLogin
	owns := a.qoderOwnedGen != 0 && a.qoderOwnedGen == a.oauthGeneration
	// A stored flow from an older attempt must not hide the slot consumed by
	// the login that is currently starting.
	if flow != nil && flow.generation != a.oauthGeneration {
		flow = nil
	} else if flow != nil {
		a.qoderLogin = nil
	}
	var cancel context.CancelFunc
	if owns && flow == nil && a.oauthCancel != nil {
		// Wait owns the flow: its poll context is the global OAuth context, so
		// cancel it before releasing the lock, or a newer login could be the
		// one that gets cancelled.
		a.oauthGeneration++
		cancel = a.oauthCancel
		a.oauthCancel = nil
		a.qoderOwnedGen = 0
	} else if owns {
		a.qoderOwnedGen = 0
	}
	a.oauthMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if flow != nil && flow.finish != nil {
		// This flow's own finish cancels its context only; a login that
		// already replaced it keeps running.
		flow.finish()
	}
}

func (a *App) clearQoderOwnedGen(gen uint64) {
	a.oauthMu.Lock()
	if a.qoderOwnedGen == gen {
		a.qoderOwnedGen = 0
	}
	a.oauthMu.Unlock()
}

// qoderCatalogProfiles is the edition order for a catalog read. A named
// provider stays on its own edition: both editions share the chat URL, so a
// CN token must not answer a Global model's request.
func qoderCatalogProfiles(preferredName string) []qoder.Profile {
	if preferred, ok := qoder.ProfileByName(preferredName); ok {
		return []qoder.Profile{preferred}
	}
	return []qoder.Profile{qoder.CNProfile(), qoder.GlobalProfile()}
}

// fetchQoderCatalogModels lists enabled display names for an authenticated
// edition. The catalog is on the site inference host behind the signed
// identity contract. A named edition returns that edition's error when its
// own list fails. An unnamed read tries each stored token and, if every one
// fails, returns the CLI default name.
func (a *App) fetchQoderCatalogModels(preferredName string) ([]ProviderModelItem, error) {
	var lastErr error
	for _, profile := range qoderCatalogProfiles(preferredName) {
		token, uid := a.qoderStoredCredential(profile)
		if token == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		models, _, err := qoder.ListModels(ctx, profile, uid, token)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		labels, _ := qoder.EnabledCatalog(models)
		items := make([]ProviderModelItem, 0, len(labels))
		for _, label := range labels {
			// Settings and the agent model menu show the display name.
			// The short key stays inside the alias map for the chat wire.
			items = append(items, ProviderModelItem{ID: label, Name: label})
		}
		if len(items) > 0 {
			return items, nil
		}
		lastErr = fmt.Errorf("%s 模型列表为空", profile.Name)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("请先完成 Qoder 登录再获取模型列表")
		return nil, lastErr
	}
	// A named edition keeps its saved list when its own catalog fails.
	// Substituting one fallback name would replace every model on Test & Save.
	if _, named := qoder.ProfileByName(preferredName); named {
		return nil, lastErr
	}
	log.Printf("[qoder] model catalog unavailable upstream (%s), serving the CLI default model", lastErr)
	return []ProviderModelItem{{ID: qoder.DefaultModelLabel, Name: qoder.DefaultModelLabel}}, nil
}

// testQoderLLM probes a Qoder provider through the /algo signed chat wire.
// The provider name selects the edition: 国内 uses gateway.qoder.com.cn and
// 国际 uses api3.qoder.sh. Both wait on the shared generation budget, not
// the 15s OAuth client.
func (a *App) testQoderLLM(cfg corelib.MaclawLLMConfig) (string, error) {
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		return "", fmt.Errorf("model name is not configured")
	}
	var lastErr error
	if profile, ok := qoder.ProfileByName(cfg.ProviderName); ok {
		token, uid := a.qoderStoredCredential(profile)
		if token != "" {
			text, err := qoder.ChatProbe(context.Background(), profile, uid, token, model, "hello")
			if err == nil {
				return text, nil
			}
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("Qoder 登录凭证缺失；请先完成 OAuth 登录")
	}
	return "", lastErr
}

// qoderStoredCredential resolves the saved device token plus user id for one
// edition through the normal credential-store path.
func (a *App) qoderStoredCredential(profile qoder.Profile) (token, uid string) {
	data := a.GetMaclawLLMProviders()
	for _, provider := range data.Providers {
		if !corelib.MaclawLLMProviderNameEqual(provider.Name, profile.Name) || !normalizeMaclawLLMAuthTypeKind(provider.AuthType).IsOAuth() {
			continue
		}
		if a.credentialStore != nil {
			if cred, err := a.credentialStore.Read(profile.StoreID); err == nil && cred != nil && cred.AccessToken != "" {
				return cred.AccessToken, cred.UserID
			}
		}
		return a.resolveProviderKeyFromStore(provider), ""
	}
	return "", ""
}

// saveQoderLogin persists a completed Qoder login into the provider snapshot
// and the credential store, then lets the normal post-login probe decide
// whether this provider is assignable. defaultModel comes from the catalog
// fetch that Wait completed before claiming.
func (a *App) saveQoderLogin(profile qoder.Profile, token qoder.Token, defaultModel string, labels []string) error {
	if strings.TrimSpace(token.AccessToken) == "" {
		return fmt.Errorf("Qoder 登录未返回访问令牌")
	}
	if strings.TrimSpace(defaultModel) == "" {
		defaultModel = qoder.DefaultModelLabel
	}
	data := a.GetMaclawLLMProviders()
	for i, p := range data.Providers {
		if !corelib.MaclawLLMProviderNameEqual(p.Name, profile.Name) || !normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
			continue
		}
		data.Providers[i].URL = qoder.CanonicalChatURL(profile.ChatURL)
		data.Providers[i].Protocol = "openai"
		data.Providers[i].AuthType = "oauth"
		current := strings.TrimSpace(data.Providers[i].Model)
		if current == "" || strings.EqualFold(current, qoder.DefaultModel) || strings.EqualFold(current, qoder.DefaultModelLabel) {
			data.Providers[i].Model = defaultModel
		} else if label := qoder.CanonicalDisplayName(current); label != "" {
			data.Providers[i].Model = label
		}
		if len(labels) > 0 {
			data.Providers[i].Models = append([]string(nil), labels...)
		}
		if data.Providers[i].ContextLength <= 0 {
			data.Providers[i].ContextLength = qoder.DefaultContextLength
		}
		data.Providers[i].Key = token.AccessToken
		data.Providers[i].OAuthAccessToken = token.AccessToken
		data.Providers[i].RefreshToken = token.RefreshToken
		data.Providers[i].TokenExpiresAt = token.ExpiresAt
		// A fresh login has not passed the post-login model probe yet.
		data.Providers[i].ConnectionTestPassed = false
		if err := a.SaveMaclawLLMProviders(data.Providers, profile.Name); err != nil {
			return fmt.Errorf("保存 %s 登录配置失败: %w", profile.Name, err)
		}
		if a.credentialStore != nil {
			stored := &oauth.StoredCredential{
				Type:           "oauth",
				AccessToken:    token.AccessToken,
				RawAccessToken: token.AccessToken,
				RefreshToken:   token.RefreshToken,
				ExpiresAt:      token.ExpiresAt,
				UserID:         token.UserID,
				Email:          token.UserName,
			}
			if err := a.credentialStore.Modify(profile.StoreID, func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
				return stored, nil
			}); err != nil {
				// The provider record already carries the token; the store
				// copy can catch up on the next refresh.
				log.Printf("[qoder] credential store save failed: %v", err)
			}
		}
		a.kickDesktopBotOAuthSync()
		return nil
	}
	return fmt.Errorf("未找到 %s provider", profile.Name)
}
