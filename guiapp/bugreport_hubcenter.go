package guiapp

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/remote"
)

const bugReportHubCenterDiscoverTimeout = 5 * time.Second

// bugReportHubCenterSeedURLs returns the candidate HubCenter seeds for bug
// reporting and report listing.
//
// When the user is configured on an official HubCenter node (any entry in
// remote.DefaultRemoteHubCenterURLs) or has no configured HubCenter yet, all
// official HubCenter HA peers are included so a dead/unreachable node (e.g.
// TLS handshake timeout on hubs.maclaw.top) fails over automatically instead
// of aborting the bug report.
//
// When all configured HubCenters are custom/private/loopback endpoints,
// official defaults are NOT injected so private diagnostics never leave the
// user's configured cluster.
func bugReportHubCenterSeedURLs(cfg corelib.AppConfig, preferredBase string) []string {
	raw := make([]string, 0, 3+len(cfg.RemoteHubCenterURLs))
	if preferredBase != "" {
		raw = append(raw, preferredBase)
	} else if base := skillMarketSessionBase(cfg); base != "" {
		raw = append(raw, base)
	}
	if cfg.RemoteHubCenterURL != "" {
		raw = append(raw, cfg.RemoteHubCenterURL)
	}
	raw = append(raw, cfg.RemoteHubCenterURLs...)

	configured := remote.NormalizeHubCenterURLs(raw)
	if len(configured) == 0 {
		return remote.NormalizeHubCenterURLs(remote.DefaultRemoteHubCenterURLs)
	}
	usesOfficial := false
	for _, u := range configured {
		if remote.ContainsHubCenterURL(remote.DefaultRemoteHubCenterURLs, u) {
			usesOfficial = true
			break
		}
	}
	if usesOfficial {
		return remote.NormalizeHubCenterURLs(append(configured, remote.DefaultRemoteHubCenterURLs...))
	}
	return configured
}

// bugReportHubCenterCandidates discovers and ranks reachable HubCenter URLs
// for bug reporting. When multiple candidates exist, it probes them in parallel
// and merges any live HA peers advertised via /api/client/hubcenters so healthy
// nodes are attempted first.
func (a *App) bugReportHubCenterCandidates(ctx context.Context, cfg corelib.AppConfig, preferredBase string) []string {
	seeds := bugReportHubCenterSeedURLs(cfg, preferredBase)
	if len(seeds) <= 1 {
		return seeds
	}
	preferred := remote.NormalizeHubCenterURL(preferredBase)
	if preferred == "" {
		preferred = skillMarketSessionBase(cfg)
	}
	probeCtx, cancel := context.WithTimeout(ctx, bugReportHubCenterDiscoverTimeout)
	defer cancel()
	probeClient := &http.Client{Timeout: 4 * time.Second}
	discovered := remote.DiscoverHubCenterURLs(probeCtx, probeClient, seeds, preferred)
	merged := remote.NormalizeHubCenterURLs(append(discovered, seeds...))
	return remote.DeprioritizeRecentlyFailedHubCenters(merged)
}

func bugReportPromoteBase(candidates []string, base string) []string {
	base = remote.NormalizeHubCenterURL(base)
	if base == "" {
		return candidates
	}
	return remote.NormalizeHubCenterURLs(append([]string{base}, candidates...))
}

func (a *App) bugReportSessionAndCandidates(ctx context.Context) (skillMarketSession, []string, skillMarketPrincipal, error) {
	if a == nil {
		return skillMarketSession{}, nil, skillMarketPrincipal{}, errHubCenterSignInRequired
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return skillMarketSession{}, nil, skillMarketPrincipal{}, err
	}
	principal := skillMarketPrincipalFromConfig(cfg)
	cached := strings.TrimSpace(cfg.SkillMarketSessionToken)
	cachedUsable := skillMarketCachedTokenUsable(cached, principal, false)
	if !cachedUsable && !principal.canMint() {
		return skillMarketSession{}, nil, principal, errHubCenterSignInRequired
	}
	candidates := a.bugReportHubCenterCandidates(ctx, cfg, skillMarketSessionBase(cfg))
	if len(candidates) == 0 {
		return skillMarketSession{}, nil, principal, errHubCenterSignInRequired
	}
	if cachedUsable {
		return skillMarketSession{Token: cached, Base: candidates[0]}, candidates, principal, nil
	}
	attempts := len(candidates)
	if attempts < 2 {
		attempts = 2
	}
	if attempts > 3 {
		attempts = 3
	}
	mintCtx, cancel := context.WithTimeout(ctx, time.Duration(attempts)*a.skillMarketLoginAttemptTimeout())
	defer cancel()
	token, base, mintErr := a.mintSkillMarketSessionFromCandidates(mintCtx, candidates, principal)
	if mintErr != nil {
		if cached != "" && !skillMarketTokenKnownForeign(cached, principal) {
			return skillMarketSession{Token: cached, Base: candidates[0]}, candidates, principal, nil
		}
		return skillMarketSession{}, nil, principal, mintErr
	}
	candidates = bugReportPromoteBase(candidates, base)
	return skillMarketSession{Token: token, Base: base}, candidates, principal, nil
}

func isRetryableBugReportStatus(status int) bool {
	return status >= http.StatusInternalServerError || status == http.StatusTooManyRequests
}

func (a *App) doBugReportHubCenterRequestWithCandidates(
	session skillMarketSession,
	candidates []string,
	principal skillMarketPrincipal,
	do func(skillMarketSession) (int, []byte, error),
) (int, []byte, error) {
	ordered := bugReportPromoteBase(candidates, session.Base)
	if len(ordered) == 0 {
		return 0, nil, errHubCenterSignInRequired
	}
	currentToken := session.Token
	var (
		lastErr    error
		lastStatus int
		lastData   []byte
	)
	for i, base := range ordered {
		hasMore := i+1 < len(ordered)
		status, data, err := do(skillMarketSession{Token: currentToken, Base: base})
		if err != nil {
			remote.RecordProbeResult(base, false)
			if hasMore {
				log.Printf("[bug-report] hubcenter %s failed (%v), trying next candidate", base, err)
			}
			lastErr = err
			lastStatus = 0
			lastData = nil
			continue
		}
		if status == http.StatusUnauthorized {
			if principal.canMint() {
				mintCtx, cancel := context.WithTimeout(context.Background(), a.skillMarketLoginAttemptTimeout())
				token, _, mintErr := a.mintSkillMarketSessionFromCandidates(mintCtx, []string{base}, principal)
				cancel()
				if mintErr == nil {
					currentToken = token
					status, data, err = do(skillMarketSession{Token: currentToken, Base: base})
					if err != nil {
						remote.RecordProbeResult(base, false)
						if hasMore {
							log.Printf("[bug-report] hubcenter %s retry failed (%v), trying next candidate", base, err)
						}
						lastErr = err
						lastStatus = 0
						lastData = nil
						continue
					}
				} else {
					remote.RecordProbeResult(base, false)
					if hasMore {
						log.Printf("[bug-report] hubcenter %s session refresh failed (%v), trying next candidate", base, mintErr)
					}
					lastErr = mintErr
					lastStatus = 0
					lastData = nil
					continue
				}
			}
			if status == http.StatusUnauthorized {
				lastErr = nil
				lastStatus = status
				lastData = data
				if hasMore {
					log.Printf("[bug-report] hubcenter %s returned 401, trying next candidate", base)
					continue
				}
				return status, data, nil
			}
		}
		if isRetryableBugReportStatus(status) {
			remote.RecordProbeResult(base, false)
			if hasMore {
				log.Printf("[bug-report] hubcenter %s returned HTTP %d, trying next candidate", base, status)
			}
			lastErr = nil
			lastStatus = status
			lastData = data
			continue
		}
		remote.RecordProbeResult(base, true)
		return status, data, nil
	}
	if lastErr != nil {
		if len(ordered) > 1 {
			return 0, nil, fmt.Errorf("all %d HubCenter endpoints failed (%s); last error: %w", len(ordered), strings.Join(ordered, ", "), lastErr)
		}
		return 0, nil, lastErr
	}
	return lastStatus, lastData, nil
}
