package guiapp

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/kimicode"
)

const (
	// cloudKimiTokenSyncInterval must stay well below the ~15-minute Kimi
	// Code access-token lifetime so a delivered pair is always ahead of the
	// srv's last-resort rotation.
	cloudKimiTokenSyncInterval = 2 * time.Minute
	// cloudKimiRefreshSkew is wider than the generic 5-minute OAuth margin:
	// the desktop must refresh before the srv's 2-minute fallback window even
	// when a delivery retry slips one tick.
	cloudKimiRefreshSkew = 6 * time.Minute
	// cloudKimiRefreshRetryDelay backs off a dead login instead of hitting the
	// auth endpoint every tick. Deliveries continue with the current pair.
	cloudKimiRefreshRetryDelay = 5 * time.Minute
)

// cloudKimiTokenSyncState is process-global: the App is a singleton, but
// tests build bare App values and the delivered-token dedupe must still hold.
var cloudKimiTokenSyncState = struct {
	mu             sync.Mutex
	pushed         map[string]string // cloud instance id -> access token delivered
	lastErr        string
	refreshRetryAt time.Time
}{pushed: map[string]string{}}

// cloudKimiTokenSyncKick wakes the loop after a login or a local refresh.
var cloudKimiTokenSyncKick = make(chan struct{}, 1)

// cloudKimiTokenSyncStarted makes startCloudKimiTokenSync idempotent; a
// second startup path (or a promoted companion) must not run two loops.
var cloudKimiTokenSyncStarted sync.Once

// Injection points for tests.
var (
	cloudKimiListAgents = func(a *App) (CloudAgentList, error) { return a.ListCloudAgents() }
	cloudKimiPushToken  = func(a *App, id string, in CloudLLMTokenSet) error {
		return a.SetCloudAgentLLMToken(id, in)
	}
)

// kickCloudKimiTokenSync asks the delivery loop to run soon. Non-blocking; a
// pending kick already covers this request.
func (a *App) kickCloudKimiTokenSync() {
	select {
	case cloudKimiTokenSyncKick <- struct{}{}:
	default:
	}
}

// startCloudKimiTokenSync runs the desktop-side refresh-and-deliver loop. The
// desktop owns the rotating Kimi Code login: it refreshes near expiry and
// pushes the fresh pair to every cloud instance using that provider, so the
// srv never has to rotate (and invalidate) the shared refresh token.
func (a *App) startCloudKimiTokenSync() {
	if a == nil {
		return
	}
	cloudKimiTokenSyncStarted.Do(func() {
		go func() {
			ticker := time.NewTicker(cloudKimiTokenSyncInterval)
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
				case <-cloudKimiTokenSyncKick:
				}
				a.syncCloudKimiToken()
			}
		}()
	})
}

// syncCloudKimiToken refreshes the local Kimi Code login when it enters the
// refresh margin and delivers the current pair to matching instances. The
// first error of a failing streak is logged once; a recovery clears it.
func (a *App) syncCloudKimiToken() {
	if a == nil {
		return
	}
	data := a.GetMaclawLLMProviders()
	provider, ok := findKimiCodeProvider(data.Providers)
	if !ok || strings.TrimSpace(provider.RefreshToken) == "" {
		// No managed login (or it was removed): any earlier delivery issue is
		// moot, and nothing should be pushed.
		noteCloudKimiSyncIssue("")
		return
	}
	list, err := cloudKimiListAgents(a)
	if err != nil || len(list.Instances) == 0 {
		// Signed out, Hub offline, or no cloud place: nothing to deliver to.
		return
	}
	targets := cloudKimiTokenTargets(list.Instances, provider.Name)
	if len(targets) == 0 {
		// Nothing to deliver: a previous delivery failure is moot.
		noteCloudKimiSyncIssue("")
		return
	}

	// Trust the credential store's expiry for the force decision: a config row
	// left behind by a failed sync must not force a rotation every tick.
	provider = a.applyStoredOAuthCredential(provider)
	forceRefresh := provider.TokenExpiresAt > 0 &&
		time.Now().Add(cloudKimiRefreshSkew).Unix() >= provider.TokenExpiresAt
	var syncErr error
	if cloudKimiRefreshBackedOff() {
		// A recent refresh failed (dead login): deliver the current pair and
		// let the srv fallback cover the gap instead of hammering the auth
		// endpoint every tick.
	} else {
		refreshErr := a.ensureOAuthTokenForProviderMaybeForce(context.Background(), maclawLLMProviderIDForRead(provider), forceRefresh)
		noteCloudKimiRefreshResult(refreshErr)
		if refreshErr != nil {
			// A failed refresh falls through with the current token so a
			// still-valid login keeps working.
			syncErr = fmt.Errorf("refresh failed: %w", refreshErr)
		}
	}
	// Re-read: the refresh may have rotated and persisted a new pair.
	data = a.GetMaclawLLMProviders()
	provider, ok = findKimiCodeProvider(data.Providers)
	if !ok {
		noteCloudKimiSyncIssue("Kimi Code provider disappeared")
		return
	}
	provider = a.applyStoredOAuthCredential(provider)
	token := CloudLLMTokenSet{
		Key:            strings.TrimSpace(provider.Key),
		RefreshToken:   strings.TrimSpace(provider.RefreshToken),
		TokenExpiresAt: provider.TokenExpiresAt,
	}
	if token.Key == "" {
		noteCloudKimiSyncIssue("Kimi Code login has no access token")
		return
	}

	live := make(map[string]struct{}, len(targets))
	for _, row := range targets {
		live[row.ID] = struct{}{}
		if cloudKimiTokenPushed(row.ID, token.Key) {
			continue
		}
		if err := cloudKimiPushToken(a, row.ID, token); err != nil {
			if syncErr == nil {
				syncErr = fmt.Errorf("delivery failed: %s: %w", row.ID, err)
			}
			continue
		}
		noteCloudKimiTokenPushed(row.ID, token.Key)
	}
	pruneCloudKimiPushed(live)
	if syncErr != nil {
		noteCloudKimiSyncIssue(syncErr.Error())
		return
	}
	if cloudKimiRefreshBackedOff() {
		// Keep the refresh-failure issue visible while the login is known
		// bad; a successful delivery must not report "recovered".
		return
	}
	noteCloudKimiSyncIssue("")
}

// findKimiCodeProvider returns the usable managed Kimi Code login row.
// Endpoint match (not just the preset name) covers a custom row pointing at
// the coding API, which the srv also treats as a managed Kimi login. A row
// with a refresh token wins over an empty preset row of the same kind, so a
// leftover preset cannot shadow the real login.
func findKimiCodeProvider(providers []corelib.MaclawLLMProvider) (corelib.MaclawLLMProvider, bool) {
	var fallback corelib.MaclawLLMProvider
	found := false
	for _, provider := range providers {
		if !kimicode.Matches(corelib.MaclawLLMConfig{
			ProviderName: provider.Name,
			URL:          provider.URL,
			AuthType:     provider.AuthType,
		}) {
			continue
		}
		if strings.TrimSpace(provider.RefreshToken) != "" {
			return provider, true
		}
		if !found {
			fallback, found = provider, true
		}
	}
	return fallback, found
}

// cloudKimiTokenTargets keeps the cloud instances pinned to this provider.
// The Hub stores only the pushed label and mode, so the label match is the
// available identity.
func cloudKimiTokenTargets(instances []CloudAgentRow, label string) []CloudAgentRow {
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

// cloudKimiRefreshBackedOff reports an active post-failure backoff.
func cloudKimiRefreshBackedOff() bool {
	cloudKimiTokenSyncState.mu.Lock()
	defer cloudKimiTokenSyncState.mu.Unlock()
	return time.Now().Before(cloudKimiTokenSyncState.refreshRetryAt)
}

// noteCloudKimiRefreshResult starts the retry backoff on failure and clears
// it on success.
func noteCloudKimiRefreshResult(err error) {
	cloudKimiTokenSyncState.mu.Lock()
	defer cloudKimiTokenSyncState.mu.Unlock()
	if err != nil {
		cloudKimiTokenSyncState.refreshRetryAt = time.Now().Add(cloudKimiRefreshRetryDelay)
		return
	}
	cloudKimiTokenSyncState.refreshRetryAt = time.Time{}
}

func cloudKimiTokenPushed(id, token string) bool {
	cloudKimiTokenSyncState.mu.Lock()
	defer cloudKimiTokenSyncState.mu.Unlock()
	return cloudKimiTokenSyncState.pushed[id] == token
}

func noteCloudKimiTokenPushed(id, token string) {
	cloudKimiTokenSyncState.mu.Lock()
	defer cloudKimiTokenSyncState.mu.Unlock()
	if cloudKimiTokenSyncState.pushed == nil {
		cloudKimiTokenSyncState.pushed = map[string]string{}
	}
	cloudKimiTokenSyncState.pushed[id] = token
}

func pruneCloudKimiPushed(live map[string]struct{}) {
	cloudKimiTokenSyncState.mu.Lock()
	defer cloudKimiTokenSyncState.mu.Unlock()
	for id := range cloudKimiTokenSyncState.pushed {
		if _, ok := live[id]; !ok {
			delete(cloudKimiTokenSyncState.pushed, id)
		}
	}
}

// noteCloudKimiSyncIssue logs a change in delivery health only, so a Hub
// outage does not write one line every two minutes.
func noteCloudKimiSyncIssue(issue string) {
	cloudKimiTokenSyncState.mu.Lock()
	previous := cloudKimiTokenSyncState.lastErr
	changed := previous != issue
	if changed {
		cloudKimiTokenSyncState.lastErr = issue
	}
	cloudKimiTokenSyncState.mu.Unlock()
	if !changed {
		return
	}
	switch {
	case issue != "":
		log.Printf("[cloud-kimi] %s", issue)
	case previous != "":
		log.Printf("[cloud-kimi] delivery recovered")
	}
}

// resetCloudKimiTokenSyncForTest clears the delivery ledger.
func resetCloudKimiTokenSyncForTest() {
	cloudKimiTokenSyncState.mu.Lock()
	defer cloudKimiTokenSyncState.mu.Unlock()
	cloudKimiTokenSyncState.pushed = map[string]string{}
	cloudKimiTokenSyncState.lastErr = ""
	cloudKimiTokenSyncState.refreshRetryAt = time.Time{}
}
