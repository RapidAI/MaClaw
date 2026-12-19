package guiapp

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/memory"
)

func (h *IMMessageHandler) loadSessionFacts(userID string) *agent.SessionFactOverlay {
	if h == nil {
		return nil
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil
	}
	raw, ok := h.sessionFacts.Load(userID)
	if !ok {
		return nil
	}
	overlay, _ := raw.(*agent.SessionFactOverlay)
	return agent.CloneSessionFactOverlay(overlay)
}

func (h *IMMessageHandler) storeSessionFacts(userID string, overlay *agent.SessionFactOverlay) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	if overlay != nil && overlay.Len() > 0 {
		if needles := agent.MemoryRetractionNeedles(h.LoadMemoryRetractionsForUser(userID)); len(needles) > 0 {
			agent.DropSessionFactsMatching(overlay, needles)
		}
	}
	if overlay == nil || overlay.Len() == 0 {
		h.sessionFacts.Delete(userID)
		return
	}
	h.sessionFacts.Store(userID, agent.CloneSessionFactOverlay(overlay))
}

func (h *IMMessageHandler) clearSessionFacts(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	h.sessionFacts.Delete(userID)
}

func (h *IMMessageHandler) sessionFactsFor(userID string, loopCtx *LoopContext) *agent.SessionFactOverlay {
	if loopCtx != nil && loopCtx.SessionFacts != nil && loopCtx.SessionFacts.Len() > 0 {
		return loopCtx.SessionFacts
	}
	return h.loadSessionFacts(userID)
}

func (h *IMMessageHandler) admitSessionFactFromMemorySave(userID, content string) {
	loopCtx := h.runtimeLoopContextForOwner(userID)
	facts := agent.ClaimsFromText(content, "memory save")
	if len(facts) == 0 {
		if fact, ok := agent.ExtractSessionFactFromMemoryContent(content); ok {
			facts = []agent.SessionFact{fact}
		}
	}
	for _, fact := range facts {
		h.admitSessionFact(userID, loopCtx, fact)
		h.syncVerifiedFactKnowledge(userID, fact)
	}
}

func (h *IMMessageHandler) syncVerifiedFactToStores(userID string, fact agent.SessionFact) {
	h.syncVerifiedFactMemory(userID, fact)
	h.syncVerifiedFactKnowledge(userID, fact)
}

func (h *IMMessageHandler) syncVerifiedFactMemory(userID string, fact agent.SessionFact) {
	if h == nil || h.currentMemoryStore() == nil || strings.TrimSpace(fact.Claim) == "" {
		return
	}
	ownerID := strings.TrimSpace(userID)
	// The prompt snapshot stays pinned until the conversation ends. The store
	// still records the fact for a later recall.
	h.currentMemoryStore().ApplyVerifiedFact(memory.VerifiedFact{
		Entity:      fact.Entity,
		Predicate:   fact.Predicate,
		Claim:       fact.Claim,
		Evidence:    fact.Evidence,
		Aliases:     append([]string(nil), fact.Aliases...),
		StrictOwner: isIsolatedAssistantSessionUserID(ownerID),
	}, ownerID)
}

func (a *App) syncMemoryFromVerifiedKnowledgeText(text string) {
	if a == nil {
		return
	}
	facts := agent.ClaimsFromText(text, "knowledge save")
	if len(facts) == 0 {
		if fact, ok := agent.ExtractSessionFactFromMemoryContent(text); ok {
			facts = []agent.SessionFact{fact}
		}
	}
	if len(facts) == 0 {
		return
	}
	ownerID := projectSessionOwnerID(a.GetCurrentProjectPath())
	for _, fact := range facts {
		if a.imHandler != nil {
			a.imHandler.syncVerifiedFactMemory(ownerID, fact)
			continue
		}
		if a.memoryStore != nil {
			_ = a.memoryStore.ApplyVerifiedFact(memory.VerifiedFact{
				Entity:      fact.Entity,
				Predicate:   fact.Predicate,
				Claim:       fact.Claim,
				Evidence:    fact.Evidence,
				Aliases:     append([]string(nil), fact.Aliases...),
				StrictOwner: isIsolatedAssistantSessionUserID(ownerID),
			}, ownerID)
		}
	}
}

func (h *IMMessageHandler) syncVerifiedFactKnowledge(userID string, fact agent.SessionFact) {
	if h == nil || h.app == nil || strings.TrimSpace(fact.Claim) == "" {
		return
	}
	store := getAutoRecallStoreForApp(h.app, false)
	if store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if _, err := store.ApplyVerifiedFact(ctx, knowledge.VerifiedFactRequest{
		Entity:      fact.Entity,
		Predicate:   fact.Predicate,
		Claim:       fact.Claim,
		Evidence:    fact.Evidence,
		Aliases:     append([]string(nil), fact.Aliases...),
		OwnerID:     strings.TrimSpace(userID),
		StrictOwner: isIsolatedAssistantSessionUserID(userID),
	}); err != nil {
		log.Printf("[session-facts] knowledge verified-fact sync failed: %v", err)
	}
}

func (h *IMMessageHandler) admitSessionFact(userID string, loopCtx *LoopContext, fact agent.SessionFact) {
	if h == nil {
		return
	}
	overlay := agent.EnsureSessionFactOverlay(h.sessionFactsFor(userID, loopCtx))
	if !agent.AdmitSessionFact(overlay, fact) {
		return
	}
	if loopCtx != nil {
		loopCtx.SessionFacts = overlay
	}
	h.storeSessionFacts(userID, overlay)
}

type memoryWarehouseChange struct {
	OwnerID string
	Needles []string
	Items   []agent.MemoryRetractionItem
}

func (h *IMMessageHandler) applyMemoryWarehouseChange(change memoryWarehouseChange) {
	if h == nil {
		return
	}
	h.admitMemoryRetractionsForOwner(change.OwnerID, change.Items)
	if change.OwnerID == "" {
		h.dropSessionFactsMatching(change.Needles)
		h.redactLiveConversations(change.Needles)
		return
	}
	h.dropSessionFactsMatchingForOwner(change.OwnerID, change.Needles)
	h.redactLiveConversationsForOwner(change.OwnerID, change.Needles)
}

func (h *IMMessageHandler) admitMemoryRetractions(items []agent.MemoryRetractionItem) {
	h.admitMemoryRetractionsForOwner("", items)
}

func (h *IMMessageHandler) admitMemoryRetractionsForOwner(ownerID string, items []agent.MemoryRetractionItem) {
	if h == nil || len(items) == 0 {
		return
	}
	ownerID = strings.TrimSpace(ownerID)
	h.memoryRetractionMu.Lock()
	defer h.memoryRetractionMu.Unlock()
	for _, item := range items {
		if ownerID == "" {
			h.memoryRetractions = agent.AdmitMemoryRetraction(h.memoryRetractions, item)
			continue
		}
		current, _ := h.memoryRetractionsByOwner.Load(ownerID)
		retraction, _ := current.(*agent.MemoryRetraction)
		h.memoryRetractionsByOwner.Store(ownerID, agent.AdmitMemoryRetraction(retraction, item))
	}
	h.memoryRetractions = agent.CompactMemoryRetraction(h.memoryRetractions)
	if ownerID != "" {
		if current, ok := h.memoryRetractionsByOwner.Load(ownerID); ok {
			retraction, _ := current.(*agent.MemoryRetraction)
			if compacted := agent.CompactMemoryRetraction(retraction); compacted != nil {
				h.memoryRetractionsByOwner.Store(ownerID, compacted)
			} else {
				h.memoryRetractionsByOwner.CompareAndDelete(ownerID, current)
			}
		}
	}
	h.pruneMemoryRetractionsByOwnerLocked()
}

// pruneMemoryRetractionsByOwnerLocked removes per-owner entries whose edits
// have all expired. The caller holds memoryRetractionMu. Without this sweep a
// handler that served many IM users would keep one map entry per user forever
// after the 30-minute retraction TTL elapsed: CompactMemoryRetraction returns
// nil for an expired entry, and storing that typed nil (or leaving it in place
// until the owner is loaded again) never frees the key.
func (h *IMMessageHandler) pruneMemoryRetractionsByOwnerLocked() {
	h.memoryRetractionsByOwner.Range(func(key, value any) bool {
		retraction, _ := value.(*agent.MemoryRetraction)
		if agent.CompactMemoryRetraction(retraction) == nil {
			h.memoryRetractionsByOwner.CompareAndDelete(key, value)
		}
		return true
	})
}

func (h *IMMessageHandler) LoadMemoryRetractions() *agent.MemoryRetraction {
	return h.LoadMemoryRetractionsForUser("")
}

func (h *IMMessageHandler) LoadMemoryRetractionsForUser(userID string) *agent.MemoryRetraction {
	if h == nil {
		return nil
	}
	userID = strings.TrimSpace(userID)
	h.memoryRetractionMu.Lock()
	defer h.memoryRetractionMu.Unlock()
	h.memoryRetractions = agent.CompactMemoryRetraction(h.memoryRetractions)
	combined := agent.CloneMemoryRetraction(h.memoryRetractions)
	h.pruneMemoryRetractionsByOwnerLocked()
	if userID == "" {
		return combined
	}
	if raw, ok := h.memoryRetractionsByOwner.Load(userID); ok {
		current, _ := raw.(*agent.MemoryRetraction)
		current = agent.CompactMemoryRetraction(current)
		if current == nil {
			h.memoryRetractionsByOwner.CompareAndDelete(userID, raw)
		} else {
			h.memoryRetractionsByOwner.Store(userID, current)
			for _, item := range current.Items {
				combined = agent.AdmitMemoryRetraction(combined, item)
			}
		}
	}
	return agent.CompactMemoryRetraction(combined)
}

func (h *IMMessageHandler) dropSessionFactsMatching(needles []string) {
	h.dropSessionFactsMatchingForOwner("", needles)
}

func (h *IMMessageHandler) dropSessionFactsMatchingForOwner(ownerID string, needles []string) {
	if h == nil || len(needles) == 0 {
		return
	}
	ownerID = strings.TrimSpace(ownerID)
	h.sessionFacts.Range(func(key, value any) bool {
		keyOwner, _ := key.(string)
		if ownerID != "" && keyOwner != ownerID {
			return true
		}
		overlay, _ := value.(*agent.SessionFactOverlay)
		agent.DropSessionFactsMatching(overlay, needles)
		if overlay == nil || overlay.Len() == 0 {
			h.sessionFacts.Delete(key)
		}
		return true
	})
	h.sessionLoops.Range(func(_, value any) bool {
		state, _ := value.(*sessionLoopState)
		if state == nil {
			return true
		}
		state.stateMu.Lock()
		if state.loopCtx != nil && (ownerID == "" || state.loopCtx.UserID == ownerID) {
			agent.DropSessionFactsMatching(state.loopCtx.SessionFacts, needles)
		}
		state.stateMu.Unlock()
		return true
	})
}

func (h *IMMessageHandler) redactLiveConversations(needles []string) {
	h.redactLiveConversationsForOwner("", needles)
}

func (h *IMMessageHandler) redactLiveConversationsForOwner(ownerID string, needles []string) {
	if h == nil || len(needles) == 0 {
		return
	}
	ownerID = strings.TrimSpace(ownerID)
	if h.memory != nil {
		h.memory.RewriteAllSessions(func(sessionOwner string, entries []agent.ConversationEntry) []agent.ConversationEntry {
			if ownerID != "" && sessionOwner != ownerID {
				return nil
			}
			next, changed := agent.RedactConversationEntries(entries, needles)
			if !changed {
				return nil
			}
			return next
		})
	}
	redactLoop := func(ctx *LoopContext) {
		if ctx == nil || (ownerID != "" && ctx.UserID != ownerID) {
			return
		}
		if next, changed := agent.RedactConversationEntries(ctx.History, needles); changed {
			ctx.History = next
		}
		ctx.Conversation = redactConversationMaps(ctx.Conversation, needles)
	}
	h.sessionLoops.Range(func(_, value any) bool {
		state, _ := value.(*sessionLoopState)
		if state == nil {
			return true
		}
		state.stateMu.Lock()
		redactLoop(state.loopCtx)
		state.stateMu.Unlock()
		return true
	})
	h.inFlightTurns.Range(func(_, value any) bool {
		turn, _ := value.(*inFlightTurn)
		if turn != nil {
			redactLoop(turn.ctx)
		}
		return true
	})
}

func redactConversationMaps(conversation []interface{}, needles []string) []interface{} {
	return agent.RedactConversationMessages(conversation, needles)
}

func (h *IMMessageHandler) appendMemoryRetractionSection(b *strings.Builder, userIDs ...string) {
	if h == nil || b == nil {
		return
	}
	userID := ""
	if len(userIDs) > 0 {
		userID = userIDs[0]
	}
	section := agent.RenderMemoryRetraction(h.LoadMemoryRetractionsForUser(userID))
	if section == "" {
		return
	}
	b.WriteByte('\n')
	b.WriteString(section)
	if !strings.HasSuffix(section, "\n") {
		b.WriteByte('\n')
	}
}

func (h *IMMessageHandler) appendSessionFactsSection(b *strings.Builder, userID string, loopCtx *LoopContext) {
	if h == nil || b == nil {
		return
	}
	section := agent.RenderSessionFacts(h.sessionFactsFor(userID, loopCtx))
	if section == "" {
		return
	}
	b.WriteByte('\n')
	b.WriteString(section)
	if !strings.HasSuffix(section, "\n") {
		b.WriteByte('\n')
	}
}
