package guiapp

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

const (
	// desktopBotOAuthSyncInterval trades freshness against hub push cost: a
	// rewrite clears capability contracts on the target machine, so the loop
	// only runs when a grant actually rotated. Five minutes keeps a rotation
	// gap well below the hours an access token lives; the remote refreshes
	// from its own copy in the meantime.
	desktopBotOAuthSyncInterval = 5 * time.Minute
)

// desktopBotOAuthSyncState is process-global: tests build bare App values and
// the pushed-grant dedupe must still hold.
var desktopBotOAuthSyncState = struct {
	mu      sync.Mutex
	pushed  map[string]string // owner\0provider -> key|refresh|expires signature
	lastErr string
}{pushed: map[string]string{}}

// desktopBotOAuthSyncKick wakes the loop after a local OAuth refresh.
var desktopBotOAuthSyncKick = make(chan struct{}, 1)

// desktopBotOAuthSyncStarted makes startDesktopBotOAuthTokenSync idempotent; a
// second startup path (or a promoted companion) must not run two loops.
var desktopBotOAuthSyncStarted sync.Once

// kickDesktopBotOAuthSync asks the delivery loop to run soon. Non-blocking; a
// pending kick already covers this request.
func (a *App) kickDesktopBotOAuthSync() {
	select {
	case desktopBotOAuthSyncKick <- struct{}{}:
	default:
	}
}

// startDesktopBotOAuthTokenSync watches the OAuth managed logins this desktop
// is the refresher of record for and re-saves the MBot model settings when one
// rotates. The remote bot refreshes its own copy near expiry; this loop only
// has to deliver a rotated grant (new refresh token) before the old one dies.
func (a *App) startDesktopBotOAuthTokenSync() {
	if a == nil {
		return
	}
	desktopBotOAuthSyncStarted.Do(func() {
		go func() {
			ticker := time.NewTicker(desktopBotOAuthSyncInterval)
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
				case <-desktopBotOAuthSyncKick:
				}
				a.syncDesktopBotOAuthTokens()
			}
		}()
	})
}

// syncDesktopBotOAuthTokens re-saves the bot model settings when an OAuth
// provider named by a custom role no longer matches what was last pushed.
func (a *App) syncDesktopBotOAuthTokens() {
	if a == nil {
		return
	}
	// Local gate first: a computer without an OAuth managed login has nothing
	// that can rotate, so the hub is not asked on this tick at all.
	providers := a.GetMaclawLLMProviders().Providers
	managed := false
	for _, provider := range providers {
		if normalizeMaclawLLMAuthTypeKind(provider.AuthType).IsOAuth() && strings.TrimSpace(provider.RefreshToken) != "" {
			managed = true
			break
		}
	}
	if !managed {
		noteDesktopBotOAuthIssue("")
		return
	}
	view, err := a.GetDesktopBotLLM()
	if err != nil {
		// Signed out or hub offline: nothing to compare against this tick.
		return
	}
	if view == nil || view.Mode != "custom" || view.Roles == nil {
		noteDesktopBotOAuthIssue("")
		return
	}
	owner := a.configuredRemoteUserID()
	roles := view.Roles
	roleNames := map[string]struct{}{}
	for _, role := range []DesktopBotLLMRole{roles.Foreground, roles.Background, roles.ComputerUse, roles.Grounder, roles.Decision} {
		if name := strings.TrimSpace(role.Name); name != "" {
			roleNames[name] = struct{}{}
		}
	}
	if len(roleNames) == 0 {
		noteDesktopBotOAuthIssue("")
		return
	}
	// The grant signature of every OAuth provider a custom role names decides
	// whether a push is due.
	type grant struct {
		name string
		sig  string
	}
	grants := []grant{}
	for _, provider := range providers {
		referenced := false
		for name := range roleNames {
			if corelib.MaclawLLMProviderNameEqual(name, provider.Name) {
				referenced = true
				break
			}
		}
		if !referenced {
			continue
		}
		if !normalizeMaclawLLMAuthTypeKind(provider.AuthType).IsOAuth() {
			continue
		}
		provider = a.applyStoredOAuthCredential(provider)
		grants = append(grants, grant{
			name: provider.Name,
			sig:  desktopBotOAuthGrantSig(provider.Key, provider.RefreshToken, provider.TokenExpiresAt),
		})
	}
	dirty := false
	for _, item := range grants {
		if !desktopBotOAuthPushed(owner, item.name, item.sig) {
			dirty = true
			break
		}
	}
	if !dirty {
		noteDesktopBotOAuthIssue("")
		return
	}

	input := desktopBotLLMInputFromView(*view)
	if _, err := a.putDesktopBotLLM(input); err != nil {
		noteDesktopBotOAuthIssue(fmt.Sprintf("re-push failed: %s", err.Error()))
		return
	}
	for _, item := range grants {
		noteDesktopBotOAuthPushed(owner, item.name, item.sig)
	}
	noteDesktopBotOAuthIssue("")
}

// desktopBotLLMInputFromView rebuilds a custom save from the read view. Keys
// stay blank: the hub keeps the stored key for an unchanged provider name, and
// hydrateDesktopBotLLMOAuth fills the OAuth grant fields (including the
// current access token) from the credential store before the save goes out.
func desktopBotLLMInputFromView(view DesktopBotLLM) DesktopBotLLMInput {
	role := func(in DesktopBotLLMRole) DesktopBotLLMRoleInput {
		return DesktopBotLLMRoleInput{
			Unused:   in.Unused,
			Official: in.Official,
			Inherit:  in.Inherit,
			Name:     in.Name,
			URL:      in.URL,
			Model:    in.Model,
			Protocol: in.Protocol,
			WireAPI:  in.WireAPI,
		}
	}
	return DesktopBotLLMInput{
		Mode: "custom",
		Roles: &DesktopBotLLMRolesInput{
			Foreground:  role(view.Roles.Foreground),
			Background:  role(view.Roles.Background),
			ComputerUse: role(view.Roles.ComputerUse),
			Grounder:    role(view.Roles.Grounder),
			// The decision role is pushed with the rest. Leaving it out
			// sends an empty row, and the Hub reads that as "no decision
			// model" — the owner's choice is silently cleared.
			Decision: role(view.Roles.Decision),
		},
	}
}

func desktopBotOAuthGrantSig(key, refreshToken string, expiresAt int64) string {
	return fmt.Sprintf("%s|%s|%d", key, refreshToken, expiresAt)
}

func desktopBotOAuthPushed(owner, provider, sig string) bool {
	desktopBotOAuthSyncState.mu.Lock()
	defer desktopBotOAuthSyncState.mu.Unlock()
	return desktopBotOAuthSyncState.pushed[owner+"\x00"+provider] == sig
}

func noteDesktopBotOAuthPushed(owner, provider, sig string) {
	desktopBotOAuthSyncState.mu.Lock()
	defer desktopBotOAuthSyncState.mu.Unlock()
	desktopBotOAuthSyncState.pushed[owner+"\x00"+provider] = sig
}

// noteDesktopBotOAuthIssue logs a change in delivery health only, so a hub
// outage does not write one line every five minutes.
func noteDesktopBotOAuthIssue(issue string) {
	desktopBotOAuthSyncState.mu.Lock()
	previous := desktopBotOAuthSyncState.lastErr
	changed := previous != issue
	if changed {
		desktopBotOAuthSyncState.lastErr = issue
	}
	desktopBotOAuthSyncState.mu.Unlock()
	if !changed {
		return
	}
	if issue != "" {
		log.Printf("[bot-oauth] %s", issue)
		return
	}
	if previous != "" {
		log.Printf("[bot-oauth] delivery recovered")
	}
}

// resetDesktopBotOAuthSyncForTest clears the pushed-grant ledger.
func resetDesktopBotOAuthSyncForTest() {
	desktopBotOAuthSyncState.mu.Lock()
	defer desktopBotOAuthSyncState.mu.Unlock()
	desktopBotOAuthSyncState.pushed = map[string]string{}
	desktopBotOAuthSyncState.lastErr = ""
}
