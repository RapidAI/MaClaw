package memory

import (
	"context"
	"log"
	"sort"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/rerank"
)

const recallRLockTimeout = 10 * time.Second

// recallSignals is the index-side evidence gathered before the hot-set lock.
type recallSignals struct {
	now            time.Time
	expanded       ExpandResult
	aliasExpanded  []string
	bm25Scores     map[string]float64
	vecScores      map[string]float64
	semanticScores map[string]float64
	semanticHits   map[string]SemanticSearchHit
	derivedFacts   []DerivedFact
	nameAnchors    []string
}

// prepareRecallSignals runs query expansion and the BM25, vector, and graph
// indexes. Those indexes are safe to read without the entry-slice lock.
func (s *Store) prepareRecallSignals(query, projectPath, ownerID string) recallSignals {
	now := time.Now()
	expanded := ExpandQuery(query)
	aliasExpanded := expanded.Entities
	if s.aliasIndex != nil && len(expanded.Entities) > 0 {
		aliases := s.aliasIndex.ExpandForOwner(expanded.Entities, ownerID)
		if len(aliases) > 0 {
			aliasExpanded = append(append([]string(nil), expanded.Entities...), aliases...)
		}
	}

	bm25Scores := s.multiQueryBM25(query, aliasExpanded)
	nameAnchors := strictRecallAnchors(query)
	vecScores := map[string]float64{}
	if len(nameAnchors) == 0 {
		vecScores = s.vecIndex.score(s.queryEmbeddingCached(query))
	}
	semanticScores := map[string]float64{}
	semanticHits := map[string]SemanticSearchHit{}
	if s.semanticGraph != nil && len(nameAnchors) == 0 {
		temporalMode, asOf := semanticTemporalOptionsFromQuery(query)
		for _, hit := range s.semanticGraph.SearchWithOptions(expanded.Entities, SemanticSearchOptions{
			Now:             now,
			AsOf:            asOf,
			OwnerID:         ownerID,
			ProjectPath:     projectPath,
			RelationHints:   semanticRelationHintsFromQuery(query, expanded),
			SeedWeights:     semanticSeedWeightsFromEntities(expanded.Entities),
			MaxHits:         30,
			MaxVisitedFacts: 500,
			TemporalMode:    temporalMode,
		}) {
			semanticScores[hit.EntryID] = hit.Score
			semanticHits[hit.EntryID] = hit
		}
	}
	var derivedFacts []DerivedFact
	if s.inferenceEngine != nil && len(expanded.Entities) > 0 && len(nameAnchors) == 0 {
		derivedFacts = s.inferenceEngine.Infer(expanded.Entities, InferenceOptions{
			Now:             now,
			OwnerID:         ownerID,
			ProjectPath:     projectPath,
			MaxDerived:      10,
			MinConfidence:   0.50,
			MaxVisitedFacts: 200,
		})
		for _, df := range derivedFacts {
			for _, sf := range df.SourceFacts {
				if sf.EntryID != "" {
					semanticScores[sf.EntryID] += df.Confidence * 1.5
				}
			}
		}
	}
	return recallSignals{
		now:            now,
		expanded:       expanded,
		aliasExpanded:  aliasExpanded,
		bm25Scores:     bm25Scores,
		vecScores:      vecScores,
		semanticScores: semanticScores,
		semanticHits:   semanticHits,
		derivedFacts:   derivedFacts,
		nameAnchors:    nameAnchors,
	}
}

// scoreRecallCandidatesLocked ranks the active entries the filter allows.
// Caller must hold s.mu read lock. The relevance model, diversity, and
// temporal demotion run later in finalizeRecallCandidates, outside this lock.
func (s *Store) scoreRecallCandidatesLocked(signals recallSignals, category Category, projectPath, filterOwner string, opts recallFilterOptions) []recallScored {
	projectLower := semanticNormalizeProjectPath(projectPath)
	expanded := signals.expanded
	aliasExpanded := signals.aliasExpanded

	type rawCandidate struct {
		entry Entry
		bm25  float64
		vec   float64
		sem   float64
	}
	var raw []rawCandidate
	for _, e := range s.entries {
		if !e.IsActive() || isEffectivelyDormant(e, signals.now) {
			continue
		}
		if opts.strictProject && projectLower != "" {
			if !recallDynamicEntryAllowedStrict(e, category, projectLower, filterOwner) {
				continue
			}
		} else if !recallDynamicEntryAllowedWithExclusions(e, category, projectLower, filterOwner, opts.excludeWhenNoCategory) {
			continue
		}
		if len(signals.nameAnchors) > 0 && !entryMentionsAnchors(e, signals.nameAnchors) {
			continue
		}
		raw = append(raw, rawCandidate{
			entry: e,
			bm25:  signals.bm25Scores[e.ID],
			vec:   signals.vecScores[e.ID],
			sem:   signals.semanticScores[e.ID],
		})
	}

	bm25Arr := make([]float64, len(raw))
	vecArr := make([]float64, len(raw))
	entryArr := make([]Entry, len(raw))
	for i, c := range raw {
		bm25Arr[i] = c.bm25
		vecArr[i] = c.vec
		entryArr[i] = c.entry
	}
	// Pre-normalize entry tags, entities, and alias terms once per recall pass
	// so rrfFuseScores and tagExactMatchBoost do not allocate O(N*T*Q) strings
	// and []rune slices while holding s.mu.RLock().
	var entryTags [][]normalizedRecallTerm
	normEntities := prepareNormalizedTerms(expanded.Entities, 2)
	var normAliasOnly []normalizedRecallTerm
	if s.aliasIndex != nil && len(aliasExpanded) > len(expanded.Entities) {
		normAliasOnly = prepareNormalizedTerms(aliasExpanded[len(expanded.Entities):], 2)
	}
	if len(expanded.QueryTokens) > 0 || projectLower != "" || len(normEntities) > 0 || len(normAliasOnly) > 0 {
		entryTags = prepareEntryLowerTags(entryArr)
	}
	rrfScores := rrfFuseScoresWithTags(bm25Arr, vecArr, entryArr, entryTags, projectLower, expanded.QueryTokens)

	candidates := make([]recallScored, 0, len(raw))
	for i, c := range raw {
		fusedRelevance := rrfScores[i]
		if c.sem > 0 {
			fusedRelevance += c.sem
		}
		sc := memoryStreamScore(c.entry, fusedRelevance, c.bm25, projectLower, signals.now)
		candidates = append(candidates, recallScored{entry: c.entry, score: sc})
	}
	if len(normEntities) > 0 {
		for i := range candidates {
			candidates[i].score += tagExactMatchBoostPrepared(entryTags[i], normEntities)
		}
	}
	if len(normAliasOnly) > 0 {
		for i := range candidates {
			boost := tagExactMatchBoostPrepared(entryTags[i], normAliasOnly)
			if boost > 0 {
				if boost > AliasMatchBoost {
					boost = AliasMatchBoost
				}
				candidates[i].score += boost
			}
		}
	}
	for i := range candidates {
		candidates[i].score += candidates[i].entry.Stability.StabilityBoost()
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})

	preExpandLen := len(candidates)
	candidates = s.graphExpand(candidates, graphExpandSeeds)
	if len(candidates) > preExpandLen {
		for i := preExpandLen; i < len(candidates); i++ {
			if len(normEntities) > 0 {
				candidates[i].score += tagExactMatchBoostWithPreparedEntities(candidates[i].entry, normEntities)
			}
			if len(normAliasOnly) > 0 {
				aliasBoost := tagExactMatchBoostWithPreparedEntities(candidates[i].entry, normAliasOnly)
				if aliasBoost > AliasMatchBoost {
					aliasBoost = AliasMatchBoost
				}
				candidates[i].score += aliasBoost
			}
			candidates[i].score += candidates[i].entry.Stability.StabilityBoost()
		}
	}
	if opts.strictProject && projectLower != "" {
		candidates = filterRecallDynamicCandidatesStrict(candidates, category, projectLower, filterOwner)
	} else {
		candidates = filterRecallDynamicCandidatesWithExclusions(candidates, category, projectLower, filterOwner, opts.excludeWhenNoCategory)
	}
	candidates = filterRecallByAnchors(candidates, signals.nameAnchors)
	return candidates
}

// finalizeRecallCandidates applies the local relevance bonus, theme diversity,
// and temporal demotion. The model call is intentionally outside the store
// lock. themeRerank false is the pagination path: demote and sort only.
func finalizeRecallCandidates(candidates []recallScored, query string, now time.Time, rr rerank.Reranker, themes []ThemeNode, themeRerank bool) ([]recallScored, recallRerankMeta) {
	var meta recallRerankMeta
	if themeRerank {
		candidates, meta = blendRelevanceRerank(context.Background(), rr, query, candidates)
		if len(themes) > 0 {
			candidates = themeAwareDiversityRerank(candidates, themes, graphExpandSeeds)
		}
	}
	applyTemporalDemotion(candidates, now)
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})
	return candidates, meta
}

func recallLockTimeoutTrace(query string, category Category, projectPath, ownerID string, signals recallSignals) RecallTrace {
	trace := newRecallTrace(query, category, projectPath, signals.expanded, signals.bm25Scores, signals.vecScores, signals.semanticScores, nil, nil)
	trace.LockTimedOut = true
	log.Printf("[memory_store] RecallDynamic: RLock timeout after %s — recall failed for owner %q (pipeline may be holding write lock)", recallRLockTimeout, ownerID)
	return trace
}
