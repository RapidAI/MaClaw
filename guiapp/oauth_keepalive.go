package guiapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/devecocode"
	"github.com/RapidAI/CodeClaw/corelib/kimicode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

const (
	// oauthKeepAliveInterval controls how often the background keep-alive
	// daemon checks all logged-in OAuth/SSO providers. Short enough to keep
	// 15–30 min tokens (Kimi Code, GitHub Copilot, DevEco) fresh without
	// generating network traffic when nothing is expiring.
	oauthKeepAliveInterval = 2 * time.Minute

	// oauthKeepAliveInitialDelay gives startup a brief head start before the
	// first keep-alive sweep runs (important after sleep/hibernate or restart).
	oauthKeepAliveInitialDelay = 8 * time.Second

	// oauthKeepAliveRefreshMargin proactively renews standard (1h+) tokens
	// when <= 15 minutes remain (or already expired), surviving brief network
	// hiccups and keeping sliding-window refresh tokens alive while idle.
	oauthKeepAliveRefreshMargin = 15 * time.Minute

	// oauthKeepAliveShortTTLRefreshMargin avoids refreshing ~15-minute tokens
	// (Kimi Code) on every tick while still beating the 5-minute on-demand
	// margin and cloud sync fallback.
	oauthKeepAliveShortTTLRefreshMargin = 6 * time.Minute

	// oauthKeepAliveMediumTTLRefreshMargin fits ~30-minute tokens (GitHub
	// Copilot, DevEco Code) so they renew around the 22-minute mark.
	oauthKeepAliveMediumTTLRefreshMargin = 8 * time.Minute

	// oauthKeepAliveRefreshTimeout bounds each individual provider refresh so
	// one slow upstream never blocks other providers in the same sweep.
	oauthKeepAliveRefreshTimeout = 30 * time.Second
)

func oauthKeepAliveMarginForStore(storeID string) time.Duration {
	switch storeID {
	case kimicode.StoreID:
		return oauthKeepAliveShortTTLRefreshMargin
	case "github-copilot", devecocode.StoreID:
		return oauthKeepAliveMediumTTLRefreshMargin
	default:
		return oauthKeepAliveRefreshMargin
	}
}

var oauthKeepAliveBackoffSteps = []time.Duration{
	2 * time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
}

type oauthKeepAliveFailure struct {
	refreshFingerprint string
	attempts           int
	retryAt            time.Time
	permanent          bool
	lastErr            string
}

var oauthKeepAliveState = struct {
	mu       sync.Mutex
	failures map[string]oauthKeepAliveFailure // storeID -> failure state
}{
	failures: map[string]oauthKeepAliveFailure{},
}

var oauthKeepAliveStarted sync.Once

// oauthKeepAliveRefreshFn is the optional test seam for the per-provider
// refresh call. Nil uses a.ensureOAuthTokenViaStoreWithMargin directly
// (avoiding a package-init cycle across App methods).
var oauthKeepAliveRefreshFn func(a *App, ctx context.Context, provider corelib.MaclawLLMProvider, idx int, margin time.Duration) error

// startOAuthTokenKeepAlive starts the unified desktop background keep-alive
// daemon for all logged-in OAuth/SSO LLM providers.
func (a *App) startOAuthTokenKeepAlive() {
	if a == nil || testing.Testing() {
		return
	}
	setSimpleLLMAuthRefresher(a.refreshLLMConfigAfterAuthErrorCtx)
	oauthKeepAliveStarted.Do(func() {
		go func() {
			var done <-chan struct{}
			if a.ctx != nil {
				done = a.ctx.Done()
			}

			// Initial sweep shortly after startup to recover tokens that
			// expired while the desktop was closed or asleep.
			initialTimer := time.NewTimer(oauthKeepAliveInitialDelay)
			select {
			case <-done:
				initialTimer.Stop()
				return
			case <-initialTimer.C:
			}
			a.refreshExpiringOAuthProvidersOnce(a.ctx)

			ticker := time.NewTicker(oauthKeepAliveInterval)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					a.refreshExpiringOAuthProvidersOnce(a.ctx)
				}
			}
		}()
	})
}

// refreshExpiringOAuthProvidersOnce scans every configured OAuth/SSO provider
// and proactively refreshes those that have a refresh_token and are expiring
// within oauthKeepAliveRefreshMargin.
func (a *App) refreshExpiringOAuthProvidersOnce(parentCtx context.Context) {
	if a == nil || a.credentialStore == nil {
		return
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if parentCtx.Err() != nil {
		return
	}

	providers := a.localMaclawLLMProviders()
	if len(providers) == 0 {
		return
	}

	type refreshTarget struct {
		storeID      string
		idx          int
		provider     corelib.MaclawLLMProvider
		refreshToken string
		margin       time.Duration
	}

	// Deduplicate by storeID: if multiple rows map to the same credential
	// store slot, prefer the row carrying a RefreshToken.
	chosen := make(map[string]refreshTarget)
	var order []string
	for i, p := range providers {
		storeID := credentialStoreProviderID(p)
		if storeID == "" {
			continue
		}
		stored, err := a.credentialStore.Read(storeID)
		if err != nil {
			continue
		}
		cred := completeStoredOAuthCredential(stored, p)
		if cred == nil {
			continue
		}
		refreshToken := strings.TrimSpace(cred.RefreshToken)
		if storeID == "github-copilot" && refreshToken == "" {
			refreshToken = strings.TrimSpace(cred.AccessToken)
		}
		if refreshToken == "" {
			continue
		}
		margin := oauthKeepAliveMarginForStore(storeID)
		// Never proactively refresh credentials with no expiry metadata
		// (ExpiresAt == 0); reactive 401 refresh handles those safely without
		// burning single-use refresh tokens on every tick.
		if !cred.IsExpiringWithin(margin) {
			// Still clear any stale failure state if the user re-logged in with
			// a fresh credential.
			oauthKeepAliveClearIfRotated(storeID, refreshToken)
			continue
		}
		if prev, exists := chosen[storeID]; exists {
			if strings.TrimSpace(prev.provider.RefreshToken) == "" && strings.TrimSpace(p.RefreshToken) != "" {
				chosen[storeID] = refreshTarget{storeID: storeID, idx: i, provider: p, refreshToken: refreshToken, margin: margin}
			}
			continue
		}
		chosen[storeID] = refreshTarget{storeID: storeID, idx: i, provider: p, refreshToken: refreshToken, margin: margin}
		order = append(order, storeID)
	}

	if len(order) == 0 {
		return
	}

	// Ensure proxy settings are up to date before any outbound refresh call.
	if cfg, err := a.LoadConfig(); err == nil {
		oauth.ApplyProxyFromAppConfig(cfg)
	}

	now := time.Now()
	for _, storeID := range order {
		if parentCtx.Err() != nil {
			return
		}
		target := chosen[storeID]
		fp := oauthRefreshTokenFingerprint(target.refreshToken)
		if oauthKeepAliveShouldSkip(storeID, fp, now) {
			continue
		}
		reqCtx, cancel := context.WithTimeout(parentCtx, oauthKeepAliveRefreshTimeout)
		var err error
		if oauthKeepAliveRefreshFn != nil {
			err = oauthKeepAliveRefreshFn(a, reqCtx, target.provider, target.idx, target.margin)
		} else {
			err = a.ensureOAuthTokenViaStoreWithMargin(reqCtx, target.provider, target.idx, target.margin)
		}
		cancel()
		oauthKeepAliveRecordResult(storeID, target.provider.Name, fp, err, time.Now())
	}
}

func oauthRefreshTokenFingerprint(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:8])
}

func oauthKeepAliveClearIfRotated(storeID, refreshToken string) {
	fp := oauthRefreshTokenFingerprint(refreshToken)
	oauthKeepAliveState.mu.Lock()
	defer oauthKeepAliveState.mu.Unlock()
	if prev, ok := oauthKeepAliveState.failures[storeID]; ok && prev.refreshFingerprint != fp {
		delete(oauthKeepAliveState.failures, storeID)
	}
}

func oauthKeepAliveShouldSkip(storeID, fp string, now time.Time) bool {
	oauthKeepAliveState.mu.Lock()
	defer oauthKeepAliveState.mu.Unlock()
	st, ok := oauthKeepAliveState.failures[storeID]
	if !ok {
		return false
	}
	if st.refreshFingerprint != fp {
		// User re-logged in with a new refresh token; resume immediately.
		delete(oauthKeepAliveState.failures, storeID)
		return false
	}
	if st.permanent {
		return true
	}
	return now.Before(st.retryAt)
}

func oauthKeepAliveRecordResult(storeID, providerName, fp string, err error, now time.Time) {
	oauthKeepAliveState.mu.Lock()
	defer oauthKeepAliveState.mu.Unlock()

	if err == nil {
		if _, hadFailure := oauthKeepAliveState.failures[storeID]; hadFailure {
			delete(oauthKeepAliveState.failures, storeID)
			log.Printf("[oauth-keepalive] %s (%s) refresh recovered", providerName, storeID)
		}
		return
	}

	prev := oauthKeepAliveState.failures[storeID]
	attempts := 1
	if prev.refreshFingerprint == fp {
		attempts = prev.attempts + 1
	}
	permanent := isPermanentOAuthRefreshError(err)
	errText := strings.TrimSpace(err.Error())

	next := oauthKeepAliveFailure{
		refreshFingerprint: fp,
		attempts:           attempts,
		permanent:          permanent,
		lastErr:            errText,
	}
	if !permanent {
		idx := attempts - 1
		if idx >= len(oauthKeepAliveBackoffSteps) {
			idx = len(oauthKeepAliveBackoffSteps) - 1
		}
		next.retryAt = now.Add(oauthKeepAliveBackoffSteps[idx])
	}
	oauthKeepAliveState.failures[storeID] = next

	// Log only on first failure, permanent transition, or error message change.
	if prev.refreshFingerprint != fp || prev.lastErr != errText || prev.permanent != permanent {
		if permanent {
			log.Printf("[oauth-keepalive] %s (%s) refresh permanently failed (re-login required): %v", providerName, storeID, err)
		} else {
			log.Printf("[oauth-keepalive] %s (%s) refresh failed (attempt %d, next retry at %s): %v",
				providerName, storeID, attempts, next.retryAt.Format(time.RFC3339), err)
		}
	}
}

// isPermanentOAuthRefreshError distinguishes dead/revoked refresh tokens from
// transient network or upstream 5xx failures.
func isPermanentOAuthRefreshError(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, marker := range []string{
		"invalid_grant",
		"refresh_token is empty",
		"refresh_token 为空",
		"refresh token expired",
		"refresh_token expired",
		"token has been revoked",
		"登录已失效",
		"请重新登录",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func resetOAuthKeepAliveTransientFailures() {
	oauthKeepAliveState.mu.Lock()
	defer oauthKeepAliveState.mu.Unlock()
	for storeID, st := range oauthKeepAliveState.failures {
		if !st.permanent {
			delete(oauthKeepAliveState.failures, storeID)
		}
	}
}

// triggerOAuthKeepAliveOnReconnect clears transient (network/DNS) backoff
// accumulated while offline and schedules an immediate keep-alive sweep so
// OAuth tokens that expired during the offline window renew right away.
func (a *App) triggerOAuthKeepAliveOnReconnect() {
	if a == nil {
		return
	}
	resetOAuthKeepAliveTransientFailures()
	if testing.Testing() {
		return
	}
	go a.refreshExpiringOAuthProvidersOnce(a.ctx)
}

func resetOAuthKeepAliveForTest() {
	oauthKeepAliveState.mu.Lock()
	oauthKeepAliveState.failures = map[string]oauthKeepAliveFailure{}
	oauthKeepAliveState.mu.Unlock()
}
