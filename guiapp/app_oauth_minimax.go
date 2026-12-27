package guiapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync"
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

const (
	// miniMaxCatalogOKTTL is the longest a delivered catalog snapshot is
	// kept. The snapshot declares its own lifetime (ttlSeconds=300 today)
	// and the client honours that value. A longer cache would serve a roster
	// the service has already replaced; a shorter one would ask the gateway
	// for the same snapshot twice.
	miniMaxCatalogOKTTL = 5 * time.Minute
	// miniMaxCatalogMinTTL keeps a snapshot that declares a very short
	// lifetime from turning the catalog into one request per click.
	miniMaxCatalogMinTTL   = 30 * time.Second
	miniMaxCatalogMissTTL  = 30 * time.Second
	miniMaxCatalogCacheCap = 8
)

// miniMaxCatalogTTL is how long a delivered snapshot may be kept. The
// snapshot declares its own lifetime, so the client keeps it no longer than
// the service promised and no longer than the ceiling. A snapshot that
// declares none falls back to the ceiling. A declaration below the floor is
// raised to it: the roster would still be current, and a shorter cache
// would turn the catalog into one request per click.
func miniMaxCatalogTTL(declared time.Duration) time.Duration {
	switch {
	case declared <= 0:
		return miniMaxCatalogOKTTL
	case declared < miniMaxCatalogMinTTL:
		return miniMaxCatalogMinTTL
	case declared > miniMaxCatalogOKTTL:
		return miniMaxCatalogOKTTL
	default:
		return declared
	}
}

type miniMaxCatalogHit struct {
	at    time.Time
	ttl   time.Duration
	items []ProviderModelItem
}

var miniMaxCatalogCache = struct {
	sync.Mutex
	items map[string]miniMaxCatalogHit
}{items: map[string]miniMaxCatalogHit{}}

func resetMiniMaxCatalogCacheForTest() {
	clearMiniMaxCatalogCache()
}

func clearMiniMaxCatalogCache() {
	miniMaxCatalogCache.Lock()
	miniMaxCatalogCache.items = map[string]miniMaxCatalogHit{}
	miniMaxCatalogCache.Unlock()
}

func miniMaxCatalogCacheKey(baseURL, token string) string {
	host := ""
	if parsed, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		host = strings.ToLower(parsed.Hostname())
	}
	sum := sha256.Sum256([]byte(token))
	return host + "\n" + hex.EncodeToString(sum[:])
}

func loadMiniMaxCatalogCache(baseURL, token string) ([]ProviderModelItem, bool) {
	key := miniMaxCatalogCacheKey(baseURL, token)
	miniMaxCatalogCache.Lock()
	defer miniMaxCatalogCache.Unlock()
	hit, ok := miniMaxCatalogCache.items[key]
	if !ok || time.Since(hit.at) >= hit.ttl {
		return nil, false
	}
	return cloneProviderModelItems(hit.items), true
}

func storeMiniMaxCatalogCache(baseURL, token string, items []ProviderModelItem, ttl time.Duration) {
	key := miniMaxCatalogCacheKey(baseURL, token)
	now := time.Now()
	miniMaxCatalogCache.Lock()
	defer miniMaxCatalogCache.Unlock()
	if miniMaxCatalogCache.items == nil {
		miniMaxCatalogCache.items = map[string]miniMaxCatalogHit{}
	}
	for cached, old := range miniMaxCatalogCache.items {
		if now.Sub(old.at) >= old.ttl {
			delete(miniMaxCatalogCache.items, cached)
		}
	}
	if _, exists := miniMaxCatalogCache.items[key]; !exists && len(miniMaxCatalogCache.items) >= miniMaxCatalogCacheCap {
		var oldest string
		var oldestAt time.Time
		for cached, old := range miniMaxCatalogCache.items {
			if oldest == "" || old.at.Before(oldestAt) {
				oldest = cached
				oldestAt = old.at
			}
		}
		delete(miniMaxCatalogCache.items, oldest)
	}
	miniMaxCatalogCache.items[key] = miniMaxCatalogHit{at: now, ttl: ttl, items: cloneProviderModelItems(items)}
}

func cloneProviderModelItems(items []ProviderModelItem) []ProviderModelItem {
	out := make([]ProviderModelItem, len(items))
	copy(out, items)
	return out
}

// fetchMiniMaxCodeModels lists the coding roster. The messages host does not
// serve /v1/models, so this never uses the Anthropic SDK against that base.
// A named row's grant is that site's credential, even when the saved URL
// was edited onto the other region. Otherwise the grant lives on the
// messages root and wins over the dialog copy. The read does not refresh:
// MiniMax rotates a single-use refresh token, and a lost refresh response
// signs the account out. Chat and the token sync refresh; this list only
// sends the access token it already has. A missing token or any catalog
// failure keeps the preset. This route is not a login check; a 401 here is
// the same miss as a 503. Outages and live rosters are cached briefly. A
// URL that never reaches the catalog is not cached, so it cannot hide a
// later list for the official host. A new device login clears the cache.
func (a *App) fetchMiniMaxCodeModels(baseURL, apiKey, providerName string) ([]ProviderModelItem, error) {
	if _, err := minimaxcode.ModelsEndpoint(baseURL); err != nil {
		log.Printf("[FetchProviderModels] minimax catalog skipped: %v", err)
		return miniMaxCodeStaticModelItems(), nil
	}
	apiKey = a.minimaxCatalogAccessToken(baseURL, providerName, apiKey)
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		log.Printf("[FetchProviderModels] minimax catalog: no token, using preset")
		return miniMaxCodeStaticModelItems(), nil
	}
	if items, ok := loadMiniMaxCatalogCache(baseURL, apiKey); ok {
		return items, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	models, declared, err := minimaxcode.ListModelsWithTTL(ctx, baseURL, apiKey, fetchProviderModelsHTTPClient())
	if err != nil {
		log.Printf("[FetchProviderModels] minimax catalog fallback: %v", err)
		items := miniMaxCodeStaticModelItems()
		storeMiniMaxCatalogCache(baseURL, apiKey, items, miniMaxCatalogMissTTL)
		return items, nil
	}
	items := mergeMiniMaxCodeModelItems(models)
	storeMiniMaxCatalogCache(baseURL, apiKey, items, miniMaxCatalogTTL(declared))
	return items, nil
}

// minimaxModelListSkipsRefresh reports that filling this provider's model
// menu is the MiniMax Code catalog read. That read must not rotate the
// single-use refresh token. Chat and the token sync refresh on their own.
func minimaxModelListSkipsRefresh(provider corelib.MaclawLLMProvider) bool {
	if minimaxcode.IsProviderName(provider.Name) {
		return true
	}
	if _, err := minimaxcode.ModelsEndpoint(provider.URL); err == nil {
		return true
	}
	return minimaxcode.IsCodingEndpoint(provider.URL)
}

// minimaxCatalogAccessToken prefers the named site's stored grant. URL
// matching alone misses that grant once the row's saved URL no longer
// equals the messages root, and would then send the dialog copy instead.
// Neither lookup refreshes. An expired access token is sent as-is; the
// catalog answer is the preset, and the refresh token stays for chat.
func (a *App) minimaxCatalogAccessToken(baseURL, providerName, dialogKey string) string {
	if profile, ok := minimaxcode.ProfileByName(providerName); ok {
		if token := strings.TrimSpace(a.minimaxNamedGrantToken(profile)); token != "" {
			return token
		}
	}
	lookupURL := baseURL
	if profile, ok := minimaxcode.ProfileFor("", baseURL); ok {
		lookupURL = profile.APIBase
	}
	if stored := strings.TrimSpace(a.lookupAPIKeyForModelFetch(lookupURL, false)); stored != "" {
		return stored
	}
	return strings.TrimSpace(dialogKey)
}

// minimaxNamedGrantToken reads one MiniMax Code site's access token from
// the provider row of that name. The credential store is authoritative
// unless a newer config grant replaced it. It does not refresh.
func (a *App) minimaxNamedGrantToken(profile minimaxcode.Profile) string {
	if a == nil {
		return ""
	}
	data := a.GetMaclawLLMProviders()
	for _, provider := range data.Providers {
		provider = normalizeMaclawLLMProvider(provider)
		if provider.Name != profile.Name || !normalizeMaclawLLMAuthTypeKind(provider.AuthType).IsOAuth() {
			continue
		}
		if key := strings.TrimSpace(a.resolveProviderKeyFromStore(provider)); key != "" {
			return key
		}
		return strings.TrimSpace(provider.Key)
	}
	return ""
}

func miniMaxCodeStaticModelItems() []ProviderModelItem {
	return mergeMiniMaxCodeModelItems(nil)
}

func mergeMiniMaxCodeModelItems(live []minimaxcode.CatalogModel) []ProviderModelItem {
	items := make([]ProviderModelItem, 0, len(live)+len(minimaxcode.Models()))
	seen := make(map[string]struct{}, cap(items))
	add := func(id, name string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		key := strings.ToLower(id)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		name = strings.TrimSpace(name)
		if name == "" {
			name = id
		}
		items = append(items, ProviderModelItem{ID: id, Name: name})
	}
	for _, model := range live {
		add(model.ID, model.Name)
	}
	for _, id := range minimaxcode.Models() {
		add(id, id)
	}
	return items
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
		// A login is the moment the row is known to be current: the preset
		// mirrors the delivered catalog, so the row's saved list gains every
		// model the service now offers. The row's own order stays in front —
		// the model the row runs leads the picker — and ids the catalog no
		// longer lists stay selectable.
		updated.Models = appendMissingModelIDs(updated.Models, minimaxcode.Models())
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
		clearMiniMaxCatalogCache()
		a.kickCloudMiniMaxTokenSync()
		a.kickDesktopBotOAuthSync()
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
