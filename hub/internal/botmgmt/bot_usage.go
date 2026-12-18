package botmgmt

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// botUsageCacheTTL bounds how often one bot's usage figures are re-fetched
// for the admin list. Both sources are cumulative counters, so a stale value
// only lags the last minutes of an open desktop or a running turn.
const botUsageCacheTTL = 5 * time.Minute

// botUsageFetchBudget bounds the whole first-view fan-out: a page of bots
// shares one budget, so a flapping source cannot hold the settings response
// for N sequential timeouts.
const botUsageFetchBudget = 8 * time.Second

// botUsageSnapshot is one bot's last fetched usage pair.
type botUsageSnapshot struct {
	desktopSeconds int64
	botSeconds     int64
	checkedAt      time.Time
}

// MarkBotUsage fills the admin-list usage marks: DesktopActiveSeconds is the
// bot's cumulative desktop-open time (电脑使用时长, from desktopd) and
// BotActiveSeconds the agent's busy time (bot 使用时长, the sum of run
// durations on MaClawSrv). Bots fetch in parallel under one shared budget and
// degrade per source: a source that fails keeps the bot's last known figure
// for that source, and a fetch where both sources fail touches neither the
// marks nor the cache, so the next view retries instead of serving frozen
// zeros. The marks are view-only, exactly like DesktopOver.
func (s *Service) MarkBotUsage(ctx context.Context, tenantID string, bots []Bot) []Bot {
	if s == nil || len(bots) == 0 {
		return bots
	}
	out := make([]Bot, len(bots))
	copy(out, bots)
	type fetch struct {
		index int
		bot   Bot
		prev  botUsageSnapshot
	}
	var work []fetch
	now := time.Now()
	s.usageMu.Lock()
	if s.usageCache == nil {
		s.usageCache = map[string]botUsageSnapshot{}
	}
	for i := range out {
		key := tenantID + "\x00" + out[i].ID
		if entry, ok := s.usageCache[key]; ok && now.Sub(entry.checkedAt) < botUsageCacheTTL {
			out[i].DesktopActiveSeconds = entry.desktopSeconds
			out[i].BotActiveSeconds = entry.botSeconds
			continue
		}
		work = append(work, fetch{index: i, bot: out[i], prev: s.usageCache[key]})
	}
	s.usageMu.Unlock()
	if len(work) == 0 {
		return out
	}
	fanCtx, cancelFan := context.WithTimeout(ctx, botUsageFetchBudget)
	defer cancelFan()
	// A bounded worker pool keeps the fan-out at four concurrent sources.
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range work {
		wg.Add(1)
		go func(item fetch) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			merged := item.prev
			if seconds, ok := s.botDesktopUsageSeconds(fanCtx, tenantID, item.bot); ok {
				merged.desktopSeconds = seconds
				merged.checkedAt = time.Now()
			}
			if seconds, ok := s.botAgentUsageSeconds(fanCtx, tenantID, item.bot); ok {
				merged.botSeconds = seconds
				merged.checkedAt = time.Now()
			}
			if merged != item.prev {
				// At least one source answered: store the merge so the next
				// view inside the TTL serves it without re-fetching the
				// healthy source.
				s.usageMu.Lock()
				s.usageCache[tenantID+"\x00"+item.bot.ID] = merged
				s.usageMu.Unlock()
			}
			// Both sources failing leaves merged at the previous figure: the
			// card keeps the last known marks and the next view retries both.
			out[item.index].DesktopActiveSeconds = merged.desktopSeconds
			out[item.index].BotActiveSeconds = merged.botSeconds
		}(work[i])
	}
	wg.Wait()
	return out
}

// botDesktopUsageSeconds reads the desktopd meter for this bot's desktop. ok
// is false for a bot without a desktop, a desktopd that cannot be reached,
// or a hub wiring without the usage look-up.
func (s *Service) botDesktopUsageSeconds(ctx context.Context, tenantID string, bot Bot) (int64, bool) {
	if s == nil || s.Desktop == nil || bot.DesktopMode == "none" {
		return 0, false
	}
	impl, ok := s.Desktop.(DesktopBotUsage)
	if !ok || impl == nil {
		return 0, false
	}
	userID := strings.TrimSpace(bot.OwnerUserID)
	if userID == "" {
		return 0, false
	}
	seconds, err := impl.DesktopBotUsageSeconds(ctx, tenantID, desktopUserForBot(userID, bot), bot.DesktopType)
	if err != nil {
		return 0, false
	}
	return seconds, true
}

// botAgentUsageSeconds reads the bot's cumulative agent busy time from its
// MaClawSrv instance summary. ok is false for a bot without an instance or
// owner, or when the srv cannot be reached.
func (s *Service) botAgentUsageSeconds(ctx context.Context, tenantID string, bot Bot) (int64, bool) {
	instanceID := strings.TrimSpace(bot.InstanceID)
	if instanceID == "" {
		return 0, false
	}
	userID := strings.TrimSpace(bot.OwnerUserID)
	if userID == "" {
		return 0, false
	}
	if s.srvSummarySecondsFn != nil {
		seconds, err := s.srvSummarySecondsFn(ctx, tenantID, userID, instanceID, bot.NodeID)
		if err != nil {
			return 0, false
		}
		return seconds, true
	}
	seconds, ok := s.srvInstanceSummarySeconds(ctx, tenantID, userID, instanceID, bot.NodeID)
	return seconds, ok
}

// srvInstanceSummarySeconds asks the bot's srv for the instance summary's
// cumulative run duration, in seconds. Same owner-token path as
// srvRunningRuns; a failure is the caller's silent miss.
func (s *Service) srvInstanceSummarySeconds(ctx context.Context, tenantID, userID, instanceID, nodeID string) (int64, bool) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, nodeID)
	if err != nil {
		return 0, false
	}
	var out struct {
		TotalDurationMs int64 `json:"total_duration_ms"`
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID) + "/summary"
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, path, nil, &out); err != nil {
		return 0, false
	}
	return out.TotalDurationMs / 1000, true
}
