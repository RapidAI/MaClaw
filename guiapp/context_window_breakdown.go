package guiapp

import (
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// contextWindowBreakdownSample is the latest known per-session input split
// plus the running mean prompt-cache hit rate. It backs the composer's
// context-capacity card: both halves are estimates and either may be absent.
type contextWindowBreakdownSample struct {
	Breakdown agent.LoopInputBreakdown
	// cacheRateSum/cacheRateRounds accumulate the provider rounds that
	// reported a cached leg; CacheHitRate reads their mean, matching the
	// card's 平均缓存命中率 label.
	cacheRateSum   float64
	cacheRateCount int
	UpdatedAt      time.Time
}

// cacheHitRate returns the running mean of the recorded rounds, or 0 when no
// provider round reported a cached leg yet.
func (s contextWindowBreakdownSample) cacheHitRate() float64 {
	if s.cacheRateCount <= 0 {
		return 0
	}
	return s.cacheRateSum / float64(s.cacheRateCount)
}

// contextWindowBreakdownMaxSessions bounds the per-session store. Sessions are
// keyed by user/session id, so a long-lived GUI accrues one entry per task
// tab; oldest-update eviction keeps the map flat without a sweep goroutine.
const contextWindowBreakdownMaxSessions = 256

type contextWindowBreakdownStore struct {
	mu     sync.Mutex
	byUser map[string]contextWindowBreakdownSample
}

// noteContextWindowBreakdown records one outbound request's estimated input
// split for the session. It does not publish anything; the next
// ai-assistant-context-usage event picks it up.
func (s *contextWindowBreakdownStore) noteContextWindowBreakdown(userID string, breakdown agent.LoopInputBreakdown) {
	if s == nil || userID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byUser == nil {
		s.byUser = make(map[string]contextWindowBreakdownSample, 8)
	}
	prev := s.byUser[userID]
	s.byUser[userID] = contextWindowBreakdownSample{
		Breakdown:      breakdown,
		cacheRateSum:   prev.cacheRateSum,
		cacheRateCount: prev.cacheRateCount,
		UpdatedAt:      time.Now(),
	}
	s.evictLocked(userID)
}

// noteContextWindowCacheRate adds one provider round's hit rate to the
// session's running mean.
func (s *contextWindowBreakdownStore) noteContextWindowCacheRate(userID string, rate float64) {
	if s == nil || userID == "" || rate < 0 {
		return
	}
	if rate > 1 {
		rate = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byUser == nil {
		s.byUser = make(map[string]contextWindowBreakdownSample, 8)
	}
	prev := s.byUser[userID]
	s.byUser[userID] = contextWindowBreakdownSample{
		Breakdown:      prev.Breakdown,
		cacheRateSum:   prev.cacheRateSum + rate,
		cacheRateCount: prev.cacheRateCount + 1,
		UpdatedAt:      time.Now(),
	}
	s.evictLocked(userID)
}

// latest returns the session's sample, or nil when nothing was recorded.
func (s *contextWindowBreakdownStore) latest(userID string) *contextWindowBreakdownSample {
	if s == nil || userID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sample, ok := s.byUser[userID]
	if !ok {
		return nil
	}
	return &sample
}

// evictLocked caps the map, dropping the oldest-Updated entry. onInsert the
// new entry is already present and never the eviction target when the cap is
// exactly reached by growth.
func (s *contextWindowBreakdownStore) evictLocked(insertedUserID string) {
	if len(s.byUser) <= contextWindowBreakdownMaxSessions {
		return
	}
	oldestID := ""
	var oldestAt time.Time
	for id, sample := range s.byUser {
		if id == insertedUserID {
			continue
		}
		if oldestID == "" || sample.UpdatedAt.Before(oldestAt) {
			oldestID = id
			oldestAt = sample.UpdatedAt
		}
	}
	if oldestID != "" {
		delete(s.byUser, oldestID)
	}
}

// contextCacheHitRateOf derives the prompt-cache hit rate of one provider
// round. The denominator is that round's prompt; a provider that omitted the
// prompt leg still reports the plain input sum. ok is false when the round
// carries no prompt leg at all — nothing to average.
func contextCacheHitRateOf(round agent.TurnUsage) (rate float64, ok bool) {
	denominator := round.LastPromptTokens
	if denominator <= 0 {
		denominator = round.InputTokens
	}
	if denominator <= 0 {
		return 0, false
	}
	rate = float64(round.CachedTokens) / float64(denominator)
	if rate < 0 {
		rate = 0
	}
	if rate > 1 {
		rate = 1
	}
	return rate, true
}

// noteContextWindowBreakdown (handler form) is the recording entry for loop
// callbacks. The handler is the only long-lived owner, so the store lives on it.
func (h *IMMessageHandler) noteContextWindowBreakdown(userID string, breakdown agent.LoopInputBreakdown) {
	if h == nil || userID == "" {
		return
	}
	h.contextWindowBreakdown.noteContextWindowBreakdown(userID, breakdown)
}

func (h *IMMessageHandler) noteContextWindowCacheRate(userID string, round agent.TurnUsage) {
	if h == nil || userID == "" {
		return
	}
	// A round whose provider omitted the cached field must not count as a
	// 0% hit — omission is not evidence of a cache miss, and folding it in
	// would drag the mean toward 0 for providers that never report it.
	if round.CachedTokens <= 0 {
		return
	}
	rate, ok := contextCacheHitRateOf(round)
	if !ok {
		return
	}
	h.contextWindowBreakdown.noteContextWindowCacheRate(userID, rate)
}

// contextBreakdownForEvent maps the loop estimate into the wire shape. The
// messages bucket folds history plus tool-result payloads: to the operator
// both are "the conversation", and the reference card has no tool-result row.
func contextBreakdownForEvent(b agent.LoopInputBreakdown) *AIAssistantContextBreakdown {
	return &AIAssistantContextBreakdown{
		SystemPromptTokens: b.SystemPromptTokens,
		MessagesTokens:     b.HistoryTokens + b.ToolResultTokens,
		BuiltinToolTokens:  b.BuiltinToolTokens,
		MCPToolTokens:      b.MCPToolTokens,
		SkillToolTokens:    b.SkillToolTokens,
	}
}
