package guiapp

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/minimaxcode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

const (
	// cloudMiniMaxTokenSyncInterval stays well under the 1–4 hour access
	// lifetime, so a refreshed token reaches cloud instances before the
	// previous one lapses. The srv does not rotate this login.
	cloudMiniMaxTokenSyncInterval = 2 * time.Minute
	// cloudMiniMaxRefreshRetryDelay backs off a dead login instead of
	// spending the single-use refresh token on every tick.
	cloudMiniMaxRefreshRetryDelay = 5 * time.Minute
)

// cloudMiniMaxTokenSyncState is process-global: tests build bare App values
// and the delivered-token dedupe must still hold.
var cloudMiniMaxTokenSyncState = struct {
	mu             sync.Mutex
	pushed         map[string]string
	lastErr        string
	refreshRetryAt map[string]time.Time
}{pushed: map[string]string{}, refreshRetryAt: map[string]time.Time{}}

var cloudMiniMaxTokenSyncKick = make(chan struct{}, 1)

var cloudMiniMaxTokenSyncStarted sync.Once

var (
	cloudMiniMaxListAgents = func(a *App) (CloudAgentList, error) { return a.ListCloudAgents() }
	cloudMiniMaxPushToken  = func(a *App, id string, in CloudLLMTokenSet) error {
		return a.SetCloudAgentLLMToken(id, in)
	}
)

// kickCloudMiniMaxTokenSync asks the delivery loop to run soon.
func (a *App) kickCloudMiniMaxTokenSync() {
	select {
	case cloudMiniMaxTokenSyncKick <- struct{}{}:
	default:
	}
}

// startCloudMiniMaxTokenSync refreshes MiniMax Code on this desktop and
// pushes the access token. The refresh token stays here: it is single-use,
// and a second spend on the srv signs the account out.
func (a *App) startCloudMiniMaxTokenSync() {
	if a == nil {
		return
	}
	cloudMiniMaxTokenSyncStarted.Do(func() {
		go func() {
			ticker := time.NewTicker(cloudMiniMaxTokenSyncInterval)
			defer ticker.Stop()
			var done <-chan struct{}
			if a.ctx != nil {
				done = a.ctx.Done()
			}
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
				case <-cloudMiniMaxTokenSyncKick:
				}
				a.syncCloudMiniMaxToken()
			}
		}()
	})
}

// syncCloudMiniMaxToken refreshes a site only when a cloud agent uses that
// login and the stored access token is inside the five-minute margin.
// force stays false: a forced refresh would rotate the single-use refresh
// token on every tick. A site with no cloud target is left alone.
func (a *App) syncCloudMiniMaxToken() {
	if a == nil {
		return
	}
	data := a.GetMaclawLLMProviders()
	logins := findMiniMaxCodeLogins(data.Providers)
	if len(logins) == 0 {
		noteCloudMiniMaxSyncIssue("")
		return
	}
	list, err := cloudMiniMaxListAgents(a)
	if err != nil || len(list.Instances) == 0 {
		return
	}

	var syncErr error
	needsDelivery := false
	for _, login := range logins {
		login = a.applyStoredOAuthCredential(login)
		if len(cloudMiniMaxTokenTargets(list.Instances, login.Name)) == 0 {
			continue
		}
		needsDelivery = true
		key := cloudMiniMaxLoginKey(login)
		if cloudMiniMaxRefreshBackedOff(key) || !oauth.NeedsRefresh(login) {
			continue
		}
		refreshErr := a.ensureOAuthTokenForProviderMaybeForce(context.Background(), maclawLLMProviderIDForRead(login), false)
		noteCloudMiniMaxRefreshResult(key, refreshErr)
		if refreshErr != nil && syncErr == nil {
			syncErr = fmt.Errorf("refresh failed: %w", refreshErr)
		}
	}
	if !needsDelivery {
		noteCloudMiniMaxSyncIssue("")
		return
	}

	data = a.GetMaclawLLMProviders()
	logins = findMiniMaxCodeLogins(data.Providers)
	live := map[string]struct{}{}
	pushedAny := false
	for _, login := range logins {
		login = a.applyStoredOAuthCredential(login)
		targets := cloudMiniMaxTokenTargets(list.Instances, login.Name)
		token := CloudLLMTokenSet{
			Key:            strings.TrimSpace(login.Key),
			TokenExpiresAt: login.TokenExpiresAt,
		}
		if token.Key == "" {
			continue
		}
		for _, row := range targets {
			live[row.ID] = struct{}{}
			pushedAny = true
			if cloudMiniMaxTokenPushed(row.ID, token.Key) {
				continue
			}
			if err := cloudMiniMaxPushToken(a, row.ID, token); err != nil {
				if syncErr == nil {
					syncErr = fmt.Errorf("delivery failed: %s: %w", row.ID, err)
				}
				continue
			}
			noteCloudMiniMaxTokenPushed(row.ID, token.Key)
		}
	}
	pruneCloudMiniMaxPushed(live)
	if !pushedAny && syncErr == nil {
		noteCloudMiniMaxSyncIssue("")
		return
	}
	if syncErr != nil {
		noteCloudMiniMaxSyncIssue(syncErr.Error())
		return
	}
	if cloudMiniMaxAnyRefreshBackedOff() {
		return
	}
	noteCloudMiniMaxSyncIssue("")
}

// cloudMiniMaxLoginKey is the per-site backoff key. CN and Global are
// different accounts, so one dead login must not pause the other.
func cloudMiniMaxLoginKey(provider corelib.MaclawLLMProvider) string {
	if profile, ok := minimaxcode.ProfileFor(provider.Name, provider.URL); ok {
		return profile.StoreID
	}
	if name := strings.TrimSpace(provider.Name); name != "" {
		return name
	}
	return provider.URL
}

// findMiniMaxCodeLogins returns at most one login per site. A row that
// already has a refresh token wins, so an empty preset cannot shadow it
// and a second row cannot spend the same refresh token.
func findMiniMaxCodeLogins(providers []corelib.MaclawLLMProvider) []corelib.MaclawLLMProvider {
	type slot struct {
		chosen     corelib.MaclawLLMProvider
		hasRefresh bool
		found      bool
	}
	slots := map[string]*slot{}
	var order []string
	for _, provider := range providers {
		if !minimaxcode.Matches(corelib.MaclawLLMConfig{
			ProviderName: provider.Name,
			URL:          provider.URL,
			AuthType:     provider.AuthType,
		}) {
			continue
		}
		profile, ok := minimaxcode.ProfileFor(provider.Name, provider.URL)
		if !ok {
			continue
		}
		s := slots[profile.StoreID]
		if s == nil {
			s = &slot{}
			slots[profile.StoreID] = s
			order = append(order, profile.StoreID)
		}
		if strings.TrimSpace(provider.RefreshToken) != "" && !s.hasRefresh {
			s.chosen = provider
			s.hasRefresh = true
			s.found = true
			continue
		}
		if !s.found {
			s.chosen = provider
			s.found = true
		}
	}
	var out []corelib.MaclawLLMProvider
	for _, id := range order {
		if slots[id].found {
			out = append(out, slots[id].chosen)
		}
	}
	return out
}

func cloudMiniMaxTokenTargets(instances []CloudAgentRow, label string) []CloudAgentRow {
	var targets []CloudAgentRow
	for _, row := range instances {
		if !strings.EqualFold(strings.TrimSpace(row.LLMMode), "custom") {
			continue
		}
		if !corelib.MaclawLLMProviderNameEqual(row.LLMLabel, label) {
			continue
		}
		targets = append(targets, row)
	}
	return targets
}

func cloudMiniMaxRefreshBackedOff(id string) bool {
	cloudMiniMaxTokenSyncState.mu.Lock()
	defer cloudMiniMaxTokenSyncState.mu.Unlock()
	return time.Now().Before(cloudMiniMaxTokenSyncState.refreshRetryAt[id])
}

func cloudMiniMaxAnyRefreshBackedOff() bool {
	cloudMiniMaxTokenSyncState.mu.Lock()
	defer cloudMiniMaxTokenSyncState.mu.Unlock()
	now := time.Now()
	for _, until := range cloudMiniMaxTokenSyncState.refreshRetryAt {
		if now.Before(until) {
			return true
		}
	}
	return false
}

func noteCloudMiniMaxRefreshResult(id string, err error) {
	cloudMiniMaxTokenSyncState.mu.Lock()
	defer cloudMiniMaxTokenSyncState.mu.Unlock()
	if cloudMiniMaxTokenSyncState.refreshRetryAt == nil {
		cloudMiniMaxTokenSyncState.refreshRetryAt = map[string]time.Time{}
	}
	if err != nil {
		cloudMiniMaxTokenSyncState.refreshRetryAt[id] = time.Now().Add(cloudMiniMaxRefreshRetryDelay)
		return
	}
	delete(cloudMiniMaxTokenSyncState.refreshRetryAt, id)
}

func cloudMiniMaxTokenPushed(id, token string) bool {
	cloudMiniMaxTokenSyncState.mu.Lock()
	defer cloudMiniMaxTokenSyncState.mu.Unlock()
	return cloudMiniMaxTokenSyncState.pushed[id] == token
}

func noteCloudMiniMaxTokenPushed(id, token string) {
	cloudMiniMaxTokenSyncState.mu.Lock()
	defer cloudMiniMaxTokenSyncState.mu.Unlock()
	if cloudMiniMaxTokenSyncState.pushed == nil {
		cloudMiniMaxTokenSyncState.pushed = map[string]string{}
	}
	cloudMiniMaxTokenSyncState.pushed[id] = token
}

func pruneCloudMiniMaxPushed(live map[string]struct{}) {
	cloudMiniMaxTokenSyncState.mu.Lock()
	defer cloudMiniMaxTokenSyncState.mu.Unlock()
	for id := range cloudMiniMaxTokenSyncState.pushed {
		if _, ok := live[id]; !ok {
			delete(cloudMiniMaxTokenSyncState.pushed, id)
		}
	}
}

func noteCloudMiniMaxSyncIssue(issue string) {
	cloudMiniMaxTokenSyncState.mu.Lock()
	previous := cloudMiniMaxTokenSyncState.lastErr
	changed := previous != issue
	if changed {
		cloudMiniMaxTokenSyncState.lastErr = issue
	}
	cloudMiniMaxTokenSyncState.mu.Unlock()
	if !changed {
		return
	}
	switch {
	case issue != "":
		log.Printf("[cloud-minimax] %s", issue)
	case previous != "":
		log.Printf("[cloud-minimax] delivery recovered")
	}
}

func resetCloudMiniMaxTokenSyncForTest() {
	cloudMiniMaxTokenSyncState.mu.Lock()
	cloudMiniMaxTokenSyncState.pushed = map[string]string{}
	cloudMiniMaxTokenSyncState.lastErr = ""
	cloudMiniMaxTokenSyncState.refreshRetryAt = map[string]time.Time{}
	cloudMiniMaxTokenSyncState.mu.Unlock()
	select {
	case <-cloudMiniMaxTokenSyncKick:
	default:
	}
}
