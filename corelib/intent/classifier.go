package intent

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/embedding"
)

// DefaultFusionTreeDeadline is how long ClassifyContext waits for L3 after an
// ambiguous L2 result, and how long dual-channel fusion waits on the tree
// channel. The call already blocks the turn's start (the user is watching the
// thinking spinner), and remote hubs routinely answer in ~9s — a 5s cap made
// every slow-hub turn collapse to unknown and stripped the artifact tools
// ("PDF/PPT 工具不可用" in production on 2026-08-25). 12s covers the observed
// hub latency band while still bounding the pre-loop wait well under the
// tree-only 30s budget.
const DefaultFusionTreeDeadline = 12 * time.Second

// DefaultLLMTimeout is the outer budget for tree-only classification (no L2).
// Kept longer than fusion wait so pure-LLM mode can still complete on remote
// chat models when embedding is unavailable.
const DefaultLLMTimeout = 30 * time.Second

// treeEndpointFailureSkipWindow bounds how long after a Layer 3 tree call
// failed because the endpoint is unhealthy — its own deadline fired, or it
// answered 5xx — subsequent L2-ambiguous escalations fail fast into
// the L2 fallback instead of paying another round trip the endpoint is likely
// to fail anyway. Such a failure says the endpoint is struggling RIGHT NOW,
// not that it is permanently down (network-classified failures are the
// endpoint gate's job, with its own TTL), so the window stays short and the
// next probe outside it resumes normal tree authority.
const treeEndpointFailureSkipWindow = 10 * time.Second

// l2EmbedTimeout caps how long Layer 2 embedding may block a live turn when
// Layer 3 (tree) is available. On CPU-only hosts where the shared model
// service is busy with background knowledge backfill, an unbounded L2 embed
// queued behind 20+ CPU sequences stalled turns for 3+ minutes before even
// reaching RunLoop (observed 2026-12-23 on hub.mypapers.top). Var for tests.
var l2EmbedTimeout = 5 * time.Second

type l2EmbedOutcome struct {
	result       ClassificationResult
	confident    bool
	queryVec     []float32
	anchorMaxCos map[string]float64
}

func runL2EmbeddingWithTimeout(ctx context.Context, emb embedding.Embedder, anchors []intentAnchor, text string, timeout time.Duration) (l2EmbedOutcome, bool) {
	if timeout <= 0 {
		res, conf, qv, am := classifyByEmbeddingVecScores(emb, anchors, text)
		return l2EmbedOutcome{result: res, confident: conf, queryVec: qv, anchorMaxCos: am}, true
	}
	ch := make(chan l2EmbedOutcome, 1)
	go func() {
		res, conf, qv, am := classifyByEmbeddingVecScores(emb, anchors, text)
		ch <- l2EmbedOutcome{result: res, confident: conf, queryVec: qv, anchorMaxCos: am}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case out := <-ch:
		return out, true
	case <-timer.C:
		return l2EmbedOutcome{}, false
	case <-ctx.Done():
		return l2EmbedOutcome{}, false
	}
}

// Config holds initialization parameters for the UnifiedIntentClassifier.
type Config struct {
	Embedder       embedding.Embedder
	LLMFunc        LLMClassifyFunc // optional compatibility callback
	LLMContextFunc LLMClassifyContextFunc
	LLMTimeout     time.Duration // tree-only path; 0 -> DefaultLLMTimeout (30s)
	// FusionTreeDeadline caps how long classifyWithFusion waits on the tree
	// channel when embedding is also available. 0 -> DefaultFusionTreeDeadline.
	// Never exceeds LLMTimeout when both are set.
	FusionTreeDeadline time.Duration
	// Shadow enables intent shadow mode (shadow.go). nil → read the
	// MACLAW_INTENT_SHADOW* environment once; disabled by default.
	Shadow *ShadowConfig
	// LocalHeadProbe exposes the local intent head's top-1 for the head/L2
	// composite override (head_hint_fix.go). Optional.
	LocalHeadProbe LocalHeadProbeFunc
}

// UnifiedIntentClassifier is the single entry point for all user-intent
// classification. It implements a dual-channel fusion pipeline inspired by
// intent-fusion (https://github.com/Liyuan1992/intent-fusion):
//
//	Layer 2: embedding cosine similarity (~5ms) — parallel with Layer 3
//	Layer 3: LLM intent tree reasoning (~2-8s) — parallel with Layer 2
//	Fusion:  α·emb + (1-α)·tree → three-state verdict (CLEAR/AMBIGUOUS/LOW)
//
// When both L2 and L3 are available, they run in parallel and their results
// are fused using a weighted formula. When only one channel is available,
// the system degrades gracefully (α forced to 0 or 1).
type UnifiedIntentClassifier struct {
	affinity           *ToolAffinityRegistry
	embedder           embedding.Embedder
	anchors            []intentAnchor
	llmFunc            LLMClassifyFunc
	llmContextFunc     LLMClassifyContextFunc
	llmTimeout         time.Duration
	fusionTreeDeadline time.Duration
	localHeadProbe     LocalHeadProbeFunc

	// Intent Tree text for Layer 3 tree reasoning (pre-built from definitions).
	treeText string
	// Flat LLM prompt for Layer 3 single-channel fallback (pre-built from definitions).
	llmPrompt string
	fusionCfg FusionConfig

	// Per-message cache: cleared after each message processing cycle.
	cache       sync.Map // map[string]*ClassificationResult
	cacheEpoch  atomic.Uint64
	fusionCache sync.Map // map[string]FusionResult — stores fusion details for diagnostics
	// cacheSource records the provenance of each stored cache entry
	// (CacheSourceTree / CacheSourceL2) so consumers can tell an adopted L3
	// verdict apart from a local-only result without re-deriving it from Layer.
	cacheSource sync.Map // map[string]string, keyed like cache
	// cacheTombstones suppresses cache stores for one specific
	// (UserID, Text, history) scope — key WITHOUT the epoch prefix — so a
	// degraded-turn recovery can invalidate exactly one message instead of
	// orphaning every user's cache via a global epoch bump. Values are expiry
	// times; a hit drops the store (and the current entry for that key).
	cacheTombstones sync.Map // map[string]time.Time

	// Separate cache for ClassifyEmbeddingOnly results. Kept apart from the
	// main cache so lower-quality L2-only results never satisfy full Classify
	// calls. Bounded because per-message InvalidateCache is not guaranteed.
	embOnlyCache sync.Map // map[string]*ClassificationResult
	embOnlyCount atomic.Int64

	// lateTree is the single-flight set for background tree verdicts scheduled
	// after a fusion-deadline timeout. Keys are epoch-agnostic classification
	// scopes (UserID + Text + RecentHistory, i.e. cacheKeyScope(cacheKey)):
	// detached slow-response reads, late-verdict re-runs, and P0-1
	// reclassifications all guard on the same functional key so the first
	// channel to claim a scope wins and never double-sends the same tree call
	// across an epoch bump (P0-3).
	lateTree sync.Map

	// treeEndpointFailAt is the unix-nano timestamp of the most recent Layer 3
	// tree call that failed because the endpoint is unhealthy — its own
	// deadline fired, or it answered 5xx (as opposed to the enclosing
	// turn being cancelled) — and treeEndpointFailScope is the epoch-agnostic
	// scope (UserID + Text + RecentHistory, i.e. cacheKeyScope) that paid for
	// it. While the sample is inside treeEndpointFailureSkipWindow, escalations
	// for OTHER scopes skip the tree call and land in the same L2 fallback the
	// failure would have produced — a slow or erroring hub used to make every
	// ambiguous turn in a burst pay a full round trip per classification
	// (serial pre-loop calls stacked 12s+12s). A repeat of the SAME scope
	// still escalates: it adopts the in-flight detached read of the identical
	// payload instead of double-sending, so the resend-recovery path keeps
	// working and costs ~0 while the read is alive.
	treeEndpointFailAt    atomic.Int64
	treeEndpointFailScope atomic.Value // string, written only with treeEndpointFailAt

	// workflowCandidates is the set of IntentLabels that may trigger a
	// multi-phase workflow, derived from IntentDefinition.MayTriggerWorkflow.
	// Pre-computed at construction time. Labels NOT in this set are
	// definitively non-workflow and can be fast-rejected by consumers.
	workflowCandidates map[IntentLabel]bool

	// embeddingGeneration advances whenever anchors are replaced. A warmup
	// goroutine may finish after a newer embedder is installed; its generation
	// check prevents stale vectors from re-enabling Layer 2 for the wrong model.
	embeddingGeneration uint64
	ready               bool         // set to true when the current anchor warmup completes
	mu                  sync.RWMutex // protects ready, embeddingGeneration, and LLM callbacks

	// shadow is the intent shadow-mode logger (nil = off, the default).
	shadow atomic.Pointer[shadowLogger]
}

// New creates a UnifiedIntentClassifier. Starts background anchor warmup
// if the embedder is not a NoopEmbedder.
func New(cfg Config) *UnifiedIntentClassifier {
	timeout := cfg.LLMTimeout
	if timeout == 0 {
		timeout = DefaultLLMTimeout
	}
	fusionTreeDeadline := cfg.FusionTreeDeadline
	if fusionTreeDeadline <= 0 {
		fusionTreeDeadline = DefaultFusionTreeDeadline
	}
	// Fusion wait never exceeds the outer LLM budget.
	if timeout > 0 && fusionTreeDeadline > timeout {
		fusionTreeDeadline = timeout
	}

	// Build intent tree text from unified definitions for Layer 3 tree reasoning.
	defs := DefaultDefinitions()
	treeText := BuildIntentTreeText(defs)

	u := &UnifiedIntentClassifier{
		affinity:           NewToolAffinityRegistryFromDefinitions(defs),
		embedder:           cfg.Embedder,
		anchors:            BuildAnchorsFromDefinitions(defs),
		llmFunc:            cfg.LLMFunc,
		llmContextFunc:     cfg.LLMContextFunc,
		localHeadProbe:     cfg.LocalHeadProbe,
		llmTimeout:         timeout,
		fusionTreeDeadline: fusionTreeDeadline,
		treeText:           treeText,
		llmPrompt:          buildLLMSystemPrompt(defs),
		fusionCfg:          DefaultFusionConfigWithWorkflowTypes(defs),
		workflowCandidates: WorkflowCandidateLabels(defs),
	}

	// Determine available layers and log.
	isNoop := embedding.IsNoop(cfg.Embedder)
	var layers []string
	if !isNoop {
		layers = append(layers, "Layer 2 (embedding)")
	}
	if cfg.LLMFunc != nil || cfg.LLMContextFunc != nil {
		layers = append(layers, "Layer 3 (LLM)")
	}
	if len(layers) == 0 {
		layers = append(layers, "none (semantic classifiers unavailable)")
	}
	log.Printf("[UnifiedIntentClassifier] available layers: %v", layers)

	// Shadow mode is observation only; failing to open it never fails New.
	shadowCfg, shadowOn := ShadowConfig{}, false
	if cfg.Shadow != nil {
		shadowCfg, shadowOn = *cfg.Shadow, cfg.Shadow.Enabled
	} else {
		shadowCfg, shadowOn = ShadowConfigFromEnv()
	}
	if shadowOn {
		if err := u.EnableShadow(shadowCfg); err != nil {
			log.Printf("[UnifiedIntentClassifier] intent shadow mode not enabled: %v", err)
		}
	}

	// Start background anchor warmup if embedder is real.
	if !isNoop {
		anchors := u.anchors     // immutable cold snapshot for goroutine
		embedder := cfg.Embedder // snapshot for goroutine
		u.embeddingGeneration++
		generation := u.embeddingGeneration
		go func() {
			warmed, err := warmAnchorsRecovering(embedder, anchors, func() bool {
				u.mu.RLock()
				defer u.mu.RUnlock()
				return u.embeddingGeneration == generation && sameAnchorSnapshot(u.anchors, anchors)
			})
			if err != nil {
				log.Printf("[UnifiedIntentClassifier] Layer 2 remains unavailable: %v", err)
				return
			}
			u.mu.Lock()
			if u.embeddingGeneration != generation || !sameAnchorSnapshot(u.anchors, anchors) {
				u.mu.Unlock()
				log.Printf("[UnifiedIntentClassifier] discarded stale Layer 2 anchor warmup generation=%d", generation)
				return
			}
			u.anchors = warmed
			u.ready = true
			u.mu.Unlock()
		}()
	} else {
		// NoopEmbedder: mark ready immediately (Layer 2 won't be used).
		u.mu.Lock()
		u.ready = true
		u.mu.Unlock()
	}

	return u
}

// warmAnchorsRecovering retries one transient model-open failure. Opening the
// weights can fail while a download is still publishing the file; a single
// retry is enough for that, and a second SetEmbedder makes stillCurrent false
// so the old attempt does not load the model again.
func warmAnchorsRecovering(embedder embedding.Embedder, anchors []intentAnchor, stillCurrent func() bool) ([]intentAnchor, error) {
	warmed, err := warmupAnchors(embedder, anchors)
	if err == nil || stillCurrent == nil || !stillCurrent() {
		return warmed, err
	}
	log.Printf("[UnifiedIntentClassifier] anchor warmup failed, retrying once: %v", err)
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	<-timer.C
	if !stillCurrent() {
		return nil, err
	}
	return warmupAnchors(embedder, anchors)
}

// sameAnchorSnapshot reports whether two anchor slices still refer to the same
// backing snapshot. Besides SetEmbedder, package-level integration tests and
// specialized hosts can replace anchors directly before the initial warmup
// completes; the initial goroutine must never publish over that replacement.
func sameAnchorSnapshot(current, snapshot []intentAnchor) bool {
	if len(current) != len(snapshot) {
		return false
	}
	if len(current) == 0 {
		return true
	}
	return &current[0] == &snapshot[0]
}

// noteTreeEndpointFailure records that a Layer 3 tree call could not deliver a
// verdict because the endpoint is unhealthy right now: either its own deadline
// fired, or the endpoint answered 5xx. Turn cancellation, protocol
// violations, and 4xx errors say nothing about endpoint health and do not
// count.
func (u *UnifiedIntentClassifier) noteTreeEndpointFailure(scope string) {
	u.treeEndpointFailScope.Store(scope)
	u.treeEndpointFailAt.Store(time.Now().UnixNano())
}

// httpStatusCoder is implemented by errors that carry an HTTP status code
// (e.g. *llm.HTTPStatusError). Matching the method structurally keeps this
// package free of a corelib/llm import: corelib/tool already imports intent,
// and llm transitively imports corelib/tool, so a direct import cycles.
type httpStatusCoder interface{ HTTPStatusCode() int }

// isTreeEndpointFailure reports whether err means the tree endpoint failed to
// answer: the call's own deadline fired, or the endpoint returned a 5xx
// upstream error. Either way, another wait for a different scope would land in
// the same L2 fallback, so the sample feeds the fast-degrade memory.
func isTreeEndpointFailure(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var coder httpStatusCoder
	if errors.As(err, &coder) {
		code := coder.HTTPStatusCode()
		return code >= 500 && code < 600
	}
	return false
}

// clearTreeEndpointFailure lifts the fast-degrade memory: a tree verdict inside
// the budget (foreground or late-verdict background) is positive endpoint
// health evidence, so later escalations must not stay suppressed for the rest
// of the window.
func (u *UnifiedIntentClassifier) clearTreeEndpointFailure() {
	u.treeEndpointFailAt.Store(0)
}

// skipTreeForRecentEndpointFailure reports whether an escalation for scope
// should fail fast into the L2 fallback: a recent tree endpoint failure
// (deadline fired or 5xx) is still fresh AND belongs to a different scope. A
// repeat of the failed scope itself is never skipped — it would adopt the
// still-in-flight detached read of the identical payload, keeping the
// resend-recovery path cheap and correct.
func (u *UnifiedIntentClassifier) skipTreeForRecentEndpointFailure(scope string) bool {
	at := u.treeEndpointFailAt.Load()
	if at <= 0 {
		return false
	}
	if time.Since(time.Unix(0, at)) >= treeEndpointFailureSkipWindow {
		return false
	}
	failed, _ := u.treeEndpointFailScope.Load().(string)
	return failed != scope
}

// Classify returns the ClassificationResult for the given message.
//
// New request-processing code should use ClassifyContext so tree reasoning
// inherits the lifetime of the inbound turn. This compatibility entry point is
// retained for callers that genuinely have no request context.
// Results are cached per message text plus recent-history context; subsequent
// calls with the same semantic input return the cached result without recomputation.
//
// Execution model:
//  1. Run L2 embedding first. A high-confidence, well-separated result, or
//     a reviewed declared composite whose two semantic halves independently
//     meet their thresholds, is returned immediately without any LLM request.
//  2. Escalate only ambiguous L2 results to L3 tree reasoning, bounded by
//     FusionTreeDeadline when L2 already ran (tree-only still uses LLMTimeout).
//     A short, sub-floor search/live_data guess does not pay that latency:
//     「北京天所」 is not a confirmed lookup, and lexical markers still recover
//     short lookup requests.
//  3. If L3 fails after that escalation, return conservative unknown. Do not
//     promote the unconfirmed L2 capability label: downstream treats Primary
//     as a governed identity.
//  4. If only one channel is available, use it; if neither is available,
//     return conservative unknown.
//
// Local keyword rules are not used as a degraded decision path. Callers that
// gate workflow transitions should fail closed or ask for clarification when
// semantic classifiers are unavailable.
func (u *UnifiedIntentClassifier) Classify(msg MessageContext) ClassificationResult {
	return u.ClassifyContext(context.Background(), msg)
}

// ClassifyContext returns the ClassificationResult for a message while
// respecting the caller's cancellation boundary. A cancelled turn must not
// keep a tree-classification request alive and later make its result appear to
// belong to a replacement turn. The configured LLM timeout remains an upper
// bound; the supplied context may only make that bound stricter.
func (u *UnifiedIntentClassifier) ClassifyContext(ctx context.Context, msg MessageContext) ClassificationResult {
	sh := u.shadow.Load()
	if sh == nil {
		return u.classifyContext(ctx, msg, nil)
	}
	// Shadow mode: observe the turn, then hand the final result to the
	// shadow logger without blocking. The returned result is untouched.
	st := &shadowTurn{}
	result := u.classifyContext(ctx, msg, st)
	func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[IntentShadow] recovered panic in finish: %v", r)
			}
		}()
		sh.finish(st, msg.Text, result)
	}()
	return result
}

// classifyContext is ClassifyContext; st is non-nil only in shadow mode and
// only records what the turn already computed.
func (u *UnifiedIntentClassifier) classifyContext(ctx context.Context, msg MessageContext, st *shadowTurn) ClassificationResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return cancelledClassificationResult(err)
	}
	epoch := u.cacheEpoch.Load()
	cacheKey := classificationCacheKey(epoch, msg)

	// Check cache first.
	if cached, ok := u.cache.Load(cacheKey); ok {
		result := *cached.(*ClassificationResult)
		ReleaseNamedSkillFromWorkflowIntercept(msg.Text, &result)
		return result
	}

	// Snapshot mutable fields under lock to avoid racing with SetEmbedder/SetLLMFunc.
	u.mu.RLock()
	emb := u.embedder
	anchors := u.anchors
	hasLLM := u.llmFunc != nil || u.llmContextFunc != nil
	isReady := u.ready
	headProbe := u.localHeadProbe
	u.mu.RUnlock()
	hintFix := headHintFixEnabled(emb)
	// headTop* hold the local head's sub-threshold top-1 when Layer 3 was the
	// local head and it abstained (head_hint_fix.go weak-hint veto).
	var headTopLabel string
	var headTopProb float64

	// Determine which layers are available.
	isNoop := embedding.IsNoop(emb)
	canEmb := !isNoop && isReady
	canTree := hasLLM

	if !isNoop && !isReady {
		log.Printf("[UnifiedIntentClassifier] Layer 2 skipped: anchors not ready")
	}

	// Fast path: embedding is deterministic and local. Confident lookup
	// (search/live_data at EmbeddingLookupMinScore with EmbeddingLookupMinGap)
	// or the strict rule (EmbeddingConfidentMinScore / EmbeddingConfidentMinGap)
	// skip the remote LLM; only an unresolved result pays that latency.
	// A locally verified declared composite stays local so its dependency graph
	// cannot be collapsed or overwritten by an unavailable tree response.
	var l2Result ClassificationResult
	l2Ran := false
	skipTree := false
	// treeCtx carries the Layer 2 query vector to the Layer 3 callback so a
	// local L3 on the same embedder need not embed the message again
	// (IntentQueryEmbedding). Remote callbacks ignore it.
	treeCtx := ctx
	if canEmb {
		var confident bool
		var queryVec []float32
		var anchorMaxCos map[string]float64
		l2TimedOut := false
		if canTree && strings.TrimSpace(msg.Text) != "" && l2EmbedTimeout > 0 {
			if out, ok := runL2EmbeddingWithTimeout(ctx, emb, anchors, msg.Text, l2EmbedTimeout); ok {
				l2Result, confident, queryVec, anchorMaxCos = out.result, out.confident, out.queryVec, out.anchorMaxCos
				l2Ran = true
			} else {
				l2TimedOut = true
				log.Printf("[UnifiedIntentClassifier] Layer 2 timed out after %s; escalating to tree: text_len=%d", l2EmbedTimeout, utf8.RuneCountInString(msg.Text))
			}
		} else {
			l2Result, confident, queryVec, anchorMaxCos = classifyByEmbeddingVecScores(emb, anchors, msg.Text)
			l2Ran = true
		}
		if l2TimedOut {
			goto layer3
		}
		if len(queryVec) > 0 {
			l2Result.QueryVec = append([]float32(nil), queryVec...)
		}
		if st != nil {
			st.modelID = embedderModelID(emb)
			st.compute = embedding.EmbedderComputeMode(emb)
			st.noteL2(emb, anchors, l2Result, confident, queryVec)
		}
		if len(queryVec) > 0 {
			qe := newQueryEmbedding(emb, msg.Text, queryVec)
			qe.AnchorMaxCos = anchorMaxCos
			treeCtx = WithQueryEmbedding(ctx, qe)
		}
		if strings.TrimSpace(msg.Text) == "" {
			// A picker path is stripped before classification, so this turn has
			// no sentence. An empty string can still sit near a short anchor
			// such as continuation; that cosine is not an intent, and the
			// remote tree cannot name one either. Waiting on it is the pause
			// before "已选择完整执行路径" (production 2026-10-20: text_len=0,
			// 1.7s, verdict contradicted).
			log.Printf("[UnifiedIntentClassifier] empty classification text skipped tree: primary=%s conf=%.2f", l2Result.Primary, l2Result.Confidence)
			result := lookupHintOrUnknownFromL2(l2Result, false)
			result.Reason = fmt.Sprintf("empty classification text skipped tree (l2=%s conf=%.2f)", l2Result.Primary, l2Result.Confidence)
			if st != nil {
				st.outcome = "skipped_empty_text"
			}
			// An empty string can sit near a short anchor. That cosine is not
			// a tool-head query.
			dropLayer2QueryEvidence(&result)
			ReleaseNamedSkillFromWorkflowIntercept(msg.Text, &result)
			u.storeClassification(cacheKey, &result, CacheSourceL2)
			u.cacheAndLog(cacheKey, msg.Text, &result)
			return result
		}
		if confident {
			NormalizeDeclaredComposite(&l2Result)
			if hintFix && headProbe != nil && isDeclaredCompositeResult(l2Result) {
				if hl, hp, strong, ok := headProbe(treeCtx, msg.Text); ok {
					if ov, changed := overrideCompositeByHead(l2Result, hl, hp, strong); changed {
						log.Printf("[UnifiedIntentClassifier] %s", ov.Reason)
						l2Result = ov
					}
				}
			}
			applyExecutionAffordances(msg.Text, &l2Result)
			l2Result.ToolNames = u.affinity.Resolve(l2Result.Primary, l2Result.Secondary)
			u.cacheAndLog(cacheKey, msg.Text, &l2Result)
			return l2Result
		}
		if skipTreeForShortAmbiguousLookup(msg.Text, l2Result) {
			// Policy skip is stable whether or not an LLM is configured.
			skipTree = true
			canTree = false
			if st != nil {
				st.outcome = "skipped_short_lookup"
			}
			log.Printf("[UnifiedIntentClassifier] Layer 2 short lookup skipped tree: text_len=%d primary=%s conf=%.2f", utf8.RuneCountInString(msg.Text), l2Result.Primary, l2Result.Confidence)
		} else if !canTree {
			if st != nil {
				st.noteRemoteSkipped("not_configured")
			}
			// Embedding-only and unconfirmed: keep a lookup (or ≥lookup-floor
			// office) guess as an explicit hint. Affordances and affinity would
			// attach generate/tools and make downstream treat the guess as a
			// governed capability.
			result := lookupHintOrUnknownFromL2(l2Result, false)
			u.cacheAndLog(cacheKey, msg.Text, &result)
			return result
		} else {
			// Do not start an L3 call speculatively. An ambiguous embedding result is
			// useful evidence for logs, but the tree's semantic verdict is the route
			// authority after escalation.
			log.Printf("[UnifiedIntentClassifier] Layer 2 ambiguous; escalating to tree: text_len=%d primary=%s conf=%.2f", utf8.RuneCountInString(msg.Text), l2Result.Primary, l2Result.Confidence)
		}
	}

layer3:
	// L3 is reached only when embedding is unavailable or cannot separate the
	// candidate intents with enough confidence. Empty text has nothing for
	// the tree to read; the L2 branch above already returned when it ran.
	if strings.TrimSpace(msg.Text) == "" {
		canTree = false
	}
	// treeSkippedSlowEndpoint records that this turn's escalation went straight
	// to the L2 fallback because a recent tree endpoint failure is still fresh;
	// the fallback section below reads it to skip the speculative late-verdict
	// send.
	treeSkippedSlowEndpoint := false
	if canTree {
		u.mu.RLock()
		llmFn := u.llmFunc
		llmContextFn := u.llmContextFunc
		llmTimeout := u.llmTimeout
		treeDeadline := u.fusionTreeDeadline
		u.mu.RUnlock()
		// Ambiguous L2 already produced a guess. Waiting the tree-only 30s
		// budget (flash/reasoning models often stall) turns a four-character
		// typo into a hung turn. Fusion's deadline is the designed cap.
		if l2Ran {
			if treeDeadline <= 0 {
				treeDeadline = DefaultFusionTreeDeadline
			}
			llmTimeout = treeDeadline
		}

		// A recent tree endpoint failure (deadline fired or 5xx) is fresh
		// evidence that the endpoint is struggling right now. Another full
		// wait for a DIFFERENT scope would land in the exact L2 fallback
		// below anyway, so escalate straight to it. The skip is transient
		// (never cached) and never schedules a speculative background
		// re-send — the whole point is to stop adding tree traffic while
		// the endpoint is demonstrably unhealthy. The failed scope itself
		// still escalates: its detached read may be adoptable, which is
		// the resend-recovery path.
		if l2Ran && u.skipTreeForRecentEndpointFailure(cacheKeyScope(cacheKey)) {
			treeSkippedSlowEndpoint = true
			if st != nil {
				st.noteRemoteSkipped("skipped_endpoint_window")
			}
			log.Printf("[UnifiedIntentClassifier] L3 skipped: recent tree endpoint failure within %s; using L2 fallback", treeEndpointFailureSkipWindow)
		} else {
			var shadowT0 time.Time
			if st != nil {
				shadowT0 = time.Now()
			}
			candidates, err := classifyByTreeWithTimeout(treeCtx, llmContextFn, llmFn, u.treeText, msg.Text, llmTimeout)
			if st != nil {
				st.noteRemote(ctx, candidates, err, time.Since(shadowT0))
			}
			if err == nil && len(candidates) > 0 {
				// A tree verdict inside the budget is positive endpoint health
				// evidence: lift the fast-degrade memory immediately instead of
				// letting a stale sample suppress the next escalations for the
				// rest of the window.
				u.clearTreeEndpointFailure()
				top := candidates[0]
				secondary, offered := splitTreeCompanionLabels(candidates)
				bestResult := ClassificationResult{
					Primary:      top.Label,
					Confidence:   top.Score,
					Secondary:    secondary,
					Offered:      offered,
					Layer:        3,
					Reason:       fmt.Sprintf("tree-after-embedding: %s (%.3f)", top.Label, top.Score),
					WorkflowType: top.WorkflowType,
				}
				if top.Label == LabelCoding && top.WorkflowType == "coding" {
					bestResult.CreationOriented = true
				}
				// A weak tree verdict must not override a stronger usable L2 leader.
				// The tree's own score guide bands 0.40-0.64 as "uncertain"; below
				// 0.50 the model is guessing. Requiring EmbeddingConfidentMinScore
				// (0.78) here is vacuous for the 0.70–0.78 band that actually
				// escalates. Production 2026-08-29: a book-writing turn
				// L2=workflow_task 0.74 was replaced by tree=task_track 0.38.
				// task_track is a managed family, so the turn locked onto a
				// task-tracking surface.
				// The 0.50 tree floor still preserves mid-band synthesis (0.59).
				if l2Ran && retainEmbeddingOverWeakTree(l2Result, top.Score) {
					// The visual secondary is why a lookup escalated. A tree
					// score under 0.50 did not confirm the chart, so returning
					// that half would still deliver the weather card.
					dropChartEscalationEvidence(&l2Result)
					l2Result.Reason = fmt.Sprintf("embedding retained over weak tree verdict: l2=%s (%.3f), tree=%s (%.3f)", l2Result.Primary, l2Result.Confidence, top.Label, top.Score)
					NormalizeDeclaredComposite(&l2Result)
					applyExecutionAffordances(msg.Text, &l2Result)
					l2Result.ToolNames = u.affinity.Resolve(l2Result.Primary, l2Result.Secondary)
					u.cacheAndLog(cacheKey, msg.Text, &l2Result)
					return l2Result
				}
				// The weak-verdict guard above catches an explicitly uncertain
				// tree; this one catches a confidently wrong one. A single LLM
				// sample whose label grossly contradicts a locally confident,
				// unrelated leader must not route the turn: the 2026-08-26
				// production turn classified a PPT request as browser 0.90 and
				// died at plan rejection (browser.control.web has no feasible
				// provider on this host), refusing the whole request. Fall back
				// to the L2 hint exactly like a tree timeout; the degraded office
				// hint keeps the turn alive and the governed surface can still
				// expand (petition) from there.
				if l2Ran {
					contradicted, leader, leaderScore, verdictScore := u.verdictContradictedByLocal(treeCtx, msg.Text, top.Label)
					// non_coding against a local tool leader is a catalog gap.
					// Minting that leader is how a picture request became an
					// office deck. Continuation and unknown stay on their own
					// path: they are not a missing file type.
					if stamped, ok := stampCatalogGap(bestResult, leader, leaderScore, verdictScore); ok {
						log.Printf("[UnifiedIntentClassifier] catalog gap: text_len=%d tree=%s(%.3f) local_leader=%s(%.3f)",
							utf8.RuneCountInString(msg.Text), top.Label, top.Score, leader, leaderScore)
						u.cacheAndLog(cacheKey, msg.Text, &stamped)
						return stamped
					}
					if contradicted {
						log.Printf("[UnifiedIntentClassifier] tree verdict contradicted by local cross-check: text_len=%d verdict=%s(tree %.3f, local %.3f) local_leader=%s(%.3f)",
							utf8.RuneCountInString(msg.Text), top.Label, top.Score, verdictScore, leader, leaderScore)
						result := lookupHintOrUnknownFromL2(l2Result, false)
						result.Reason = fmt.Sprintf("tree verdict %s(%.3f) contradicted by local leader %s(%.3f); keeping L2 hint", top.Label, top.Score, leader, leaderScore)
						u.scheduleLateTreeVerdictWith(treeCtx, cacheKey, msg.Text)
						u.cacheAndLog(cacheKey, msg.Text, &result)
						return result
					}
				}
				// Escalation path discards L2, but L2 may hold the complementary half
				// of a declared composite (e.g. L2=document_generate 0.79, tree=live_data/web_fetch 0.59).
				// Synthesize the composite without keyword heuristics so any
				// lookup+generate phrasing is recovered even when the tree returns a single label.
				// The complementary half may be L2's runner-up rather than its leader:
				// a lookup request whose document half scored a close second
				// (e.g. search 0.690 / document_generate 0.683, tree says web_fetch)
				// used to lose the composite here and ship without the artifact
				// capability. RunnerUp is escalation evidence only; promotion still
				// requires a declared pair with the tree's verdict.
				// Synthesis is skipped only when the tree's own candidate list
				// already forms the declared composite; extra non-composite
				// candidates (e.g. web_fetch 0.95 + search 0.60) must not suppress
				// it, which previously cost the artifact capability on the
				// "全网搜索…生成pdf清单" turn.
				// A chart verdict below the companion floor is not that grant.
				// The tree's uncertain band runs through 0.64; 0.50 used to
				// replace a lookup and still deliver the weather card.
				if l2Ran && bestResult.Primary == LabelLiveDataVisual && bestResult.Confidence < EmbeddingCompositeSecondaryMinScore && isLookupIntentLabel(l2Result.Primary) {
					kept := l2Result
					dropChartEscalationEvidence(&kept)
					kept.Layer = 3
					kept.Reason = fmt.Sprintf("tree visual %.3f below companion floor; keeping %s (%.3f)", bestResult.Confidence, l2Result.Primary, l2Result.Confidence)
					bestResult = kept
				}
				treeAlreadyComposite := false
				for _, sec := range bestResult.Secondary {
					if declaredCompositeIntentPair(sec, bestResult.Primary) {
						treeAlreadyComposite = true
						break
					}
				}
				if l2Ran && !treeAlreadyComposite && l2Result.Primary != LabelUnknown && l2Result.Primary != LabelAmbiguous {
					type l2Half struct {
						label IntentLabel
						score float64
					}
					halves := []l2Half{{l2Result.Primary, l2Result.Confidence}}
					// The declared-composite evidence attached by the L2 guards is
					// the strongest synthesis candidate: it already paired with the
					// L2 leader under the taxonomy, and the runner-up slot may be
					// held by an unrelated label (e.g. live_data_visual outranking
					// document_generate on "杭州天气，生成pdf报告").
					for _, sec := range l2Result.Secondary {
						if sec == "" || sec == l2Result.Primary {
							continue
						}
						secScore := EmbeddingLookupCompositeFloor
						if sec == l2Result.RunnerUp {
							secScore = l2Result.RunnerUpScore
						}
						halves = append(halves, l2Half{sec, secScore})
					}
					if l2Result.RunnerUp != "" && l2Result.RunnerUp != l2Result.Primary && l2Result.RunnerUpScore > 0 {
						halves = append(halves, l2Half{l2Result.RunnerUp, l2Result.RunnerUpScore})
					}
					var half l2Half
					for _, candidate := range halves {
						if candidate.label == bestResult.Primary || !declaredCompositeIntentPair(candidate.label, bestResult.Primary) {
							continue
						}
						// A chart grant has to come from the tree. Promoting an
						// L2 live_data_visual half onto a lookup verdict is how
						// 「北京天气」 sent a placeholder image after the text.
						if candidate.label == LabelLiveDataVisual && isLookupIntentLabel(bestResult.Primary) {
							continue
						}
						half = candidate
						break
					}
					if half.label != "" {
						// The composite's confidence is the STRONGER half's evidence:
						// either authority (tree verdict or local L2 half) strongly
						// backing the declared pair suffices to keep the turn managed.
						// min() dragged under the resolver/tree floors (0.78/0.70) —
						// 2026-08-25: tree web_fetch 0.950 + document_generate 0.683 →
						// composite 0.68 → unmanaged ("PDF 生成工具不可用"). Taking
						// only the tree score drags the mirror case —
						// 2026-08-26: tree web_fetch 0.599 + local office 0.855 →
						// composite 0.60 → 24-tool legacy dump, search "missing"
						// again on the identical PPT request.
						compConf := bestResult.Confidence
						if half.score > compConf {
							compConf = half.score
						}
						// Split the pair into its artifact half and lookup half
						// instead of assuming the artifact is always
						// document_generate: an office or live_data_visual half
						// mislabeled as document_generate would route the turn to
						// the PDF chain and drop the deck/visual capability.
						artifactHalf, lookupHalf := bestResult.Primary, half.label
						if isLookupIntentLabel(artifactHalf) {
							artifactHalf, lookupHalf = lookupHalf, artifactHalf
						}
						synth := ClassificationResult{
							Confidence: compConf,
							Layer:      3,
							Reason:     fmt.Sprintf("tree-after-embedding+synthesized composite: %s(%.3f)+%s(%.3f)", bestResult.Primary, bestResult.Confidence, half.label, half.score),
						}
						// The tree was asked because a local floor cannot
						// separate "做个演示ppt" from "网上找照片做成PPT".
						// A lookup the tree named, or that Layer 2 already
						// led with, stays the required half: "画个天气图"
						// is live_data locally and a chart from the tree,
						// and dropping the lookup would ship the chart
						// with no facts. A lookup that was only a companion
						// under an artifact leader, and that the tree did
						// not repeat, is not an obligation. Putting it back
						// into Secondary made information.search.web
						// required, so a delivered deck still hard-exited
						// required_effect_unsettled (2026-11-05, office
						// 0.999 beside unconfirmed live_data 0.600). That
						// half stays on the surface as an offer.
						lookupLedLocally := isLookupIntentLabel(l2Result.Primary) && l2Result.Primary == lookupHalf
						offerLookup := !treeVerdictNamesLookup(bestResult) && !lookupLedLocally
						offeredReason := fmt.Sprintf("tree-after-embedding+offered companion: %s(%.3f)+%s(%.3f)", bestResult.Primary, bestResult.Confidence, half.label, half.score)
						switch artifactHalf {
						case LabelDocumentGenerate:
							if offerLookup {
								synth.Primary = artifactHalf
								synth.Offered = []IntentLabel{lookupHalf}
								synth.Reason = offeredReason
								break
							}
							// Build a synthetic composite and let canonical direction
							// (lookup Primary) be enforced by NormalizeDeclaredComposite.
							synth.Primary = LabelDocumentGenerate
							synth.Secondary = []IntentLabel{lookupHalf}
							NormalizeDeclaredComposite(&synth)
							if len(synth.Secondary) == 0 || synth.Primary == LabelDocumentGenerate {
								synth = ClassificationResult{}
							}
						case LabelOffice, LabelLiveDataVisual:
							// The artifact stays Primary. A tree-confirmed or
							// locally led lookup is a required secondary. An
							// unconfirmed companion is only an offer.
							synth.Primary = artifactHalf
							if offerLookup {
								synth.Offered = []IntentLabel{lookupHalf}
								synth.Reason = offeredReason
								break
							}
							synth.Secondary = []IntentLabel{lookupHalf}
						default:
							synth = ClassificationResult{}
						}
						if synth.Primary != "" {
							bestResult = synth
							bestResult.WorkflowType = top.WorkflowType
						}
					}
				}
				// A narrow gap escalates so the tree can accept or reject a
				// lookup companion. An office score that already cleared the
				// confident floor must survive a read the staged-image path
				// would answer by looking: that demotion sends an empty tool
				// list (2026-10-14: office 0.849 beside document_read 0.810,
				// "总结成可填写的表格").
				if l2Ran {
					if retained, ok := retainSettledOfficeLeader(l2Result, bestResult); ok {
						bestResult = retained
					}
				}
				NormalizeDeclaredComposite(&bestResult)
				applyExecutionAffordances(msg.Text, &bestResult)
				bestResult.ToolNames = u.affinity.Resolve(bestResult.Primary, bestResult.Secondary)
				carryLayer2QueryEvidence(&bestResult, l2Result)
				u.cacheAndLog(cacheKey, msg.Text, &bestResult)
				return bestResult
			}
			log.Printf("[UnifiedIntentClassifier] Layer 3 failed: %v; keeping L2 lookup as hint or collapsing non-lookup", err)
			if hl, hp, ok := LocalHeadUncertainTop(err); ok {
				headTopLabel, headTopProb = hl, hp
			}
			if err := ctx.Err(); err != nil {
				return cancelledClassificationResult(err)
			}
			var protocolErr *TreeResponseProtocolError
			if errors.As(err, &protocolErr) {
				// A 200 response with prose instead of the classifier's contract is
				// not an unknown intent.  Preserve that distinction so the shared
				// loop can stop before its legacy router creates a tools=0 request.
				return ClassificationResult{
					Primary:             LabelUnknown,
					Confidence:          0.30,
					Layer:               3,
					Reason:              "intent classification structured-output protocol violation",
					Degraded:            true,
					ControlPlaneFailure: true,
				}
			}
			if isTreeEndpointFailure(err) {
				// The endpoint is unhealthy right now (own deadline fired, or
				// 5xx): remember it (and the scope that paid) so
				// further escalations for other scopes inside the window fail
				// fast into the L2 fallback instead of each paying another
				// full round trip the endpoint is likely to fail anyway.
				u.noteTreeEndpointFailure(cacheKeyScope(cacheKey))
			}
			// A budget timeout only degraded THIS turn. The tree verdict remains
			// durable knowledge for the same classification input — including the
			// tree-only path (no embedding), whose 30s budget is the design's slow-
			// endpoint tier. Schedule the background verdict (single-flight: a
			// detached read of the same payload is adopted instead of re-sent,
			// P0-3); the fusion path below schedules the same scope again, which
			// the claim deduplicates.
			u.scheduleLateTreeVerdictWith(treeCtx, cacheKey, msg.Text)
		}
	}

	// L3 is the route authority after an ambiguous L2 escalation. A search or
	// live_data guess stays a read-only hint: routing may chat (sub-floor) or
	// plan lookup (≥ 0.70) without HostReject. An office guess at or above the
	// lookup floor also stays a hint: it plans through the governed office
	// surface, which is how a slow-hub tree timeout stopped stripping document
	// tools from 「生成PPT」 turns (2026-08-25). Other families still collapse
	// to unknown. Do not keep generate/coding secondaries or resolve tools.
	if l2Ran {
		result := lookupHintOrUnknownFromL2(l2Result, skipTree)
		if hintFix && headTopLabel != "" {
			if vetoed, changed := vetoL2HintByHead(result, headTopLabel, headTopProb); changed {
				log.Printf("[UnifiedIntentClassifier] L2 hint vetoed by local head: hint=%s head=%s(%.2f)", result.Primary, headTopLabel, headTopProb)
				result = vetoed
			}
		}
		if skipTree {
			// Policy skip is stable for this text, unlike an L3 timeout.
			// cacheAndLog refuses degraded results, so the hint is stored
			// here. Release the named-skill intercept first: the snapshot
			// must match the result this call returns.
			ReleaseNamedSkillFromWorkflowIntercept(msg.Text, &result)
			u.storeClassification(cacheKey, &result, CacheSourceL2)
		} else if !treeSkippedSlowEndpoint {
			// A timeout only degraded THIS turn. The tree verdict remains
			// durable knowledge for the same classification input: the user's
			// natural recovery move is to resend the request, and a warm cache
			// turns that repeat from a second degraded turn into a correctly
			// routed one. Single-flight; a cache epoch change orphans the key.
			// A slow-endpoint skip deliberately does NOT schedule one: no tree
			// request is in flight to adopt, and a speculative background
			// re-send would add load exactly when the endpoint is struggling.
			u.scheduleLateTreeVerdictWith(treeCtx, cacheKey, msg.Text)
		}
		u.cacheAndLog(cacheKey, msg.Text, &result)
		return result
	}

	// Degraded mode: neither L2 nor L3 is available (or L3 failed). Primary
	// intent remains unknown; only narrow execution affordances may add secondary
	// tool needs such as browser delivery to a named web platform.
	result := ClassificationResult{
		Primary:    LabelUnknown,
		Confidence: 0.30,
		Layer:      0,
		Reason:     "semantic classifiers unavailable",
		Degraded:   true,
	}
	applyExecutionAffordances(msg.Text, &result)
	result.ToolNames = u.affinity.Resolve(result.Primary, result.Secondary)
	u.cacheAndLog(cacheKey, msg.Text, &result)
	return result
}

// shortAmbiguousLookupMaxRunes is the longest utterance that may skip L3 when
// L2 only produced a sub-floor search/live_data guess. Longer weather/PDF
// requests still escalate; 「北京天所」 does not wait on a flash model.
const shortAmbiguousLookupMaxRunes = 6

func skipTreeForShortAmbiguousLookup(text string, result ClassificationResult) bool {
	if utf8.RuneCountInString(strings.TrimSpace(text)) > shortAmbiguousLookupMaxRunes {
		return false
	}
	switch result.Primary {
	case LabelSearch, LabelLiveData:
	default:
		return false
	}
	for _, label := range result.Labels() {
		if label.IsNonCapabilityLabel() {
			continue
		}
		if label != LabelSearch && label != LabelLiveData {
			return false
		}
	}
	return result.Confidence < EmbeddingLookupMinScore
}

// retainSettledOfficeLeader keeps an office primary that already cleared the
// confident score floor when the tree answers with a read the staged-image
// path would answer by looking. That demotion sends the model an empty tool
// list, so the file is never written. The result stays a degraded office
// hint: the tree did not confirm the artifact, and the office hint gate is
// what plans the write.
//
// Lookup composites belong to synthesis, which runs first and keeps office
// plus the lookup half. A screenshot that still plans capture is not a
// demotion, and neither is a verdict that carries a workflow type. A
// non-capability state, and any read that rides with another real
// capability, keeps the tree ruling: the image path does not empty those
// turns.
func retainSettledOfficeLeader(l2, tree ClassificationResult) (ClassificationResult, bool) {
	if l2.Primary != LabelOffice || l2.Confidence < EmbeddingConfidentMinScore {
		return ClassificationResult{}, false
	}
	if tree.HasLabel(LabelOffice) || !treeVerdictDropsOfficeWrite(tree) {
		return ClassificationResult{}, false
	}
	kept := l2
	kept.Secondary = nil
	kept.Degraded = true
	kept.Layer = 2
	kept.WorkflowType = ""
	kept.ToolNames = nil
	kept.CreationOriented = false
	kept.ControlPlaneFailure = false
	kept.RunnerUp = tree.Primary
	kept.RunnerUpScore = tree.Confidence
	kept.Reason = fmt.Sprintf("office leader %.3f retained over read verdict %s(%.3f)", l2.Confidence, tree.Primary, tree.Confidence)
	return kept, true
}

// treeVerdictDropsOfficeWrite reports a tree verdict the staged-image path
// answers by looking, so it never authors the office file. A workflow type
// keeps the governed plan. A screenshot primary that still plans capture
// does too. Anything else is a document_read the turn cannot satisfy, a
// file_read of the staged bytes, a bare knowledge_read, or a screenshot too
// weak to plan capture. A second capability — including another read —
// keeps the tree ruling.
func treeVerdictDropsOfficeWrite(tree ClassificationResult) bool {
	if tree.Primary == "" || strings.TrimSpace(tree.WorkflowType) != "" {
		return false
	}
	if tree.Primary == LabelScreenshot && screenshotPlansCapture(tree) {
		return false
	}
	caps := capabilityLabels(tree)
	if len(caps) == 0 {
		return false
	}
	return stagedImageDocumentRead(caps) || stagedImageFileRead(caps) || stagedImageKnowledgeRead(caps) || stagedImageWeakScreenshot(caps)
}

// screenshotPlansCapture is the staged-image exception for a screenshot
// primary: not degraded, and either at the resolver floor or a tree-confirmed
// score. Below that the same label is a weak image-understand verdict and
// the host demotes it.
func screenshotPlansCapture(tree ClassificationResult) bool {
	if tree.Degraded {
		return false
	}
	if tree.Confidence >= EmbeddingConfidentMinScore {
		return true
	}
	return (tree.Layer == 3 || tree.Layer == 23) && tree.Confidence >= EmbeddingLookupMinScore
}

func capabilityLabels(tree ClassificationResult) []IntentLabel {
	caps := make([]IntentLabel, 0, 1+len(tree.Secondary))
	for _, label := range tree.Labels() {
		if label.IsNonCapabilityLabel() {
			continue
		}
		caps = append(caps, label)
	}
	return caps
}

func stagedImageDocumentRead(caps []IntentLabel) bool {
	return labelsOnly(caps, LabelDocumentRead, LabelScreenshot) && containsLabel(caps, LabelDocumentRead)
}

func stagedImageFileRead(caps []IntentLabel) bool {
	return labelsOnly(caps, LabelFileRead, LabelScreenshot) && containsLabel(caps, LabelFileRead)
}

func stagedImageKnowledgeRead(caps []IntentLabel) bool {
	return labelsOnly(caps, LabelKnowledgeRead)
}

func stagedImageWeakScreenshot(caps []IntentLabel) bool {
	return labelsOnly(caps, LabelScreenshot)
}

func labelsOnly(caps []IntentLabel, allowed ...IntentLabel) bool {
	if len(caps) == 0 {
		return false
	}
	for _, label := range caps {
		if !containsLabel(allowed, label) {
			return false
		}
	}
	return true
}

func containsLabel(labels []IntentLabel, want IntentLabel) bool {
	for _, label := range labels {
		if label == want {
			return true
		}
	}
	return false
}

// CarryLayer2QueryEvidence copies Layer 2 query evidence onto a replacement
// result. The classification cache omits QueryVec. An in-flight turn that
// already embedded the query still has it, and the tool head reads that copy.
func CarryLayer2QueryEvidence(dst *ClassificationResult, src ClassificationResult) {
	carryLayer2QueryEvidence(dst, src)
}

// carryLayer2QueryEvidence copies the live query vector onto a result that
// replaced the Layer 2 struct. Tool routing scores the tool head on that
// vector and does not embed again. An empty destination is left alone when
// Layer 2 itself had no vector.
func carryLayer2QueryEvidence(dst *ClassificationResult, src ClassificationResult) {
	if dst == nil {
		return
	}
	if len(dst.QueryVec) == 0 && len(src.QueryVec) > 0 {
		dst.QueryVec = append([]float32(nil), src.QueryVec...)
	}
	if len(dst.AnchorMaxCos) == 0 && len(src.AnchorMaxCos) > 0 {
		copied := make(map[string]float64, len(src.AnchorMaxCos))
		for label, score := range src.AnchorMaxCos {
			copied[label] = score
		}
		dst.AnchorMaxCos = copied
	}
}

// classificationWithoutQueryVec is the form written to a long-lived cache.
// The live result keeps QueryVec for this turn's tool head.
func classificationWithoutQueryVec(result ClassificationResult) ClassificationResult {
	result.QueryVec = nil
	return result
}

// storeClassification writes a cache copy that does not retain the query
// vector. A suppressed scope is left untouched. The caller's result is not
// modified, so a degraded hint can stay cached and still return its vector.
func (u *UnifiedIntentClassifier) storeClassification(cacheKey string, result *ClassificationResult, source string) {
	if result == nil || u.cacheStoreSuppressed(cacheKey) {
		return
	}
	stored := classificationWithoutQueryVec(*result)
	u.cache.Store(cacheKey, &stored)
	if source != "" {
		u.cacheSource.Store(cacheKey, source)
	}
}

// dropLayer2QueryEvidence removes query evidence that must not be scored.
// An empty classification string still embeds near a short anchor.
func dropLayer2QueryEvidence(result *ClassificationResult) {
	if result == nil {
		return
	}
	result.QueryVec = nil
	result.AnchorMaxCos = nil
}

// lookupHintOrUnknownFromL2 keeps an unconfirmed search/live_data primary as a
// degraded hint, and an office primary at or above the lookup floor as a
// governed hint; every other family collapses to unknown. Secondary labels,
// workflow type, and tool names are cleared: a leftover document_generate or
// affinity pin would HostReject the turn.
//
// The collapsed result preserves the L2 primary as RunnerUp escalation
// evidence (2026-09-18): a tree-timeout collapse used to destroy non-lookup
// signals entirely (e.g. ssh at 0.83), leaving later layers no
// machine-readable way to keep the capability reachable on degraded turns.
// RunnerUp is never an authorized intent — surfaces that honor it apply their
// own reviewed policy (for ssh: the resolver-floor exemption).
func lookupHintOrUnknownFromL2(l2 ClassificationResult, skipTree bool) ClassificationResult {
	reason := fmt.Sprintf("embedding ambiguous; tree classification unavailable (l2=%s conf=%.2f)", l2.Primary, l2.Confidence)
	if skipTree {
		reason = fmt.Sprintf("embedding ambiguous; short lookup skipped tree (l2=%s conf=%.2f)", l2.Primary, l2.Confidence)
	}
	collapse := func() ClassificationResult {
		return ClassificationResult{
			Primary:    LabelUnknown,
			Confidence: 0.30,
			Layer:      2,
			Reason:     reason,
			Degraded:   true,
			RunnerUp:   l2.Primary,
			// RunnerUpScore rides along even when Primary is a non-capability
			// label; consumers gate on the label they recognize.
			RunnerUpScore: l2.Confidence,
		}
	}
	keepHint := l2.Primary == LabelSearch || l2.Primary == LabelLiveData ||
		(l2.Primary == LabelOffice && l2.Confidence >= EmbeddingLookupMinScore)
	finish := func(result ClassificationResult) ClassificationResult {
		carryLayer2QueryEvidence(&result, l2)
		return result
	}
	if !keepHint {
		return finish(collapse())
	}
	// The lookup or office half stays the plan. An unconfirmed generate,
	// office, or chart neighbor used to collapse the whole turn to unknown,
	// so web_search disappeared with the PDF. The neighbor is offered for
	// the directory and is not a secondary, so a degraded turn still does
	// not mint that write.
	return finish(ClassificationResult{
		Primary:    l2.Primary,
		Confidence: l2.Confidence,
		Layer:      2,
		Reason:     reason,
		Degraded:   true,
		Offered:    unconfirmedArtifactLabels(l2.Secondary),
	})
}

// unconfirmedArtifactLabels is the generate, office, or chart half that rode
// along with a lookup or office leader. It is directory evidence, not a grant.
func unconfirmedArtifactLabels(secondary []IntentLabel) []IntentLabel {
	var offered []IntentLabel
	for _, label := range secondary {
		switch label {
		case LabelDocumentGenerate, LabelOffice, LabelLiveDataVisual:
			offered = append(offered, label)
		}
	}
	return offered
}

func classifyByTreeWithTimeout(parent context.Context, llmContextFn LLMClassifyContextFunc, llmFn LLMClassifyFunc, treeText, text string, timeout time.Duration) ([]TreeCandidate, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return nil, fmt.Errorf("tree reasoning cancelled before start: %w", err)
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	type result struct {
		candidates []TreeCandidate
		err        error
	}
	ch := make(chan result, 1)
	go func() {
		candidates, err := ClassifyByTreeContext(ctx, parent, llmContextFn, llmFn, treeText, text)
		ch <- result{candidates: candidates, err: err}
	}()
	select {
	case r := <-ch:
		// If a non-cooperative callback completes at the same instant as the
		// inbound turn is cancelled, cancellation still wins. Otherwise an old
		// turn can cache a successful verdict after its host has already replaced
		// or abandoned that turn. A late tree has no user turn to protect: the
		// result may be the detached body its own deadline would otherwise drop.
		if err := ctx.Err(); err != nil && !LateTree(parent) {
			return nil, fmt.Errorf("tree reasoning cancelled: %w", err)
		}
		return r.candidates, r.err
	case <-ctx.Done():
		if !LateTree(parent) {
			return nil, fmt.Errorf("tree reasoning LLM call timed out after %s: %w", timeout, ctx.Err())
		}
		// The desktop helper may still be waiting on the sync call's detached
		// read. Returning here deletes the single-flight claim, so that body
		// is never cached. The extra wait is the detached grace ceiling; a
		// stuck callback cannot hold the scope longer than that.
		timer := time.NewTimer(lateTreeInFlightAdoptWait)
		defer timer.Stop()
		select {
		case r := <-ch:
			return r.candidates, r.err
		case <-timer.C:
			return nil, fmt.Errorf("tree reasoning LLM call timed out after %s: %w", timeout, ctx.Err())
		}
	}
}

func cancelledClassificationResult(err error) ClassificationResult {
	return ClassificationResult{
		Primary: LabelUnknown, Confidence: 0.30, Layer: 0,
		Reason: "semantic classification cancelled: " + err.Error(), Degraded: true,
	}
}

func dropIntentLabel(labels []IntentLabel, drop IntentLabel) []IntentLabel {
	if len(labels) == 0 {
		return labels
	}
	filtered := make([]IntentLabel, 0, len(labels))
	for _, label := range labels {
		if label == drop {
			continue
		}
		filtered = append(filtered, label)
	}
	return filtered
}

// dropChartEscalationEvidence removes a chart half that was attached so the
// tree could confirm it. On a lookup leader that half is not a grant.
func dropChartEscalationEvidence(result *ClassificationResult) {
	if result == nil || !isLookupIntentLabel(result.Primary) {
		return
	}
	result.Secondary = dropIntentLabel(result.Secondary, LabelLiveDataVisual)
	if result.RunnerUp == LabelLiveDataVisual {
		result.RunnerUp = ""
		result.RunnerUpScore = 0
	}
}

func secondaryTreeLabels(candidates []TreeCandidate) []IntentLabel {
	secondary, _ := splitTreeCompanionLabels(candidates)
	return secondary
}

// splitTreeCompanionLabels keeps a companion that clears 0.70 and the 0.20
// gap as a secondary label. A declared composite that only cleared the old
// 0.50 exemption is offered, not required: that exemption is how office at
// 0.51 became a write grant beside a search leader.
func splitTreeCompanionLabels(candidates []TreeCandidate) (secondary, offered []IntentLabel) {
	if len(candidates) < 2 {
		return nil, nil
	}
	topScore := candidates[0].Score
	seen := map[IntentLabel]bool{candidates[0].Label: true}
	for _, candidate := range candidates[1:] {
		if candidate.Label == LabelUnknown || candidate.Label == LabelAmbiguous || seen[candidate.Label] {
			continue
		}
		isComposite := declaredCompositeIntentPair(candidates[0].Label, candidate.Label)
		strict := 0.70
		if candidate.Label == LabelLiveDataVisual {
			strict = EmbeddingCompositeSecondaryMinScore
		}
		gapOK := topScore-candidate.Score <= 0.20
		if candidate.Score >= strict && gapOK {
			seen[candidate.Label] = true
			secondary = append(secondary, candidate.Label)
			continue
		}
		if isComposite && candidate.Score >= 0.50 {
			seen[candidate.Label] = true
			offered = append(offered, candidate.Label)
		}
	}
	return secondary, offered
}

// InvalidateCache clears the per-message cache. Called once per message
// processing cycle by the consumer (e.g., after IMMessageHandler finishes).
func (u *UnifiedIntentClassifier) InvalidateCache() {
	u.cache.Range(func(key, _ any) bool {
		u.cache.Delete(key)
		return true
	})
	u.fusionCache.Range(func(key, _ any) bool {
		u.fusionCache.Delete(key)
		return true
	})
	u.embOnlyCache.Range(func(key, _ any) bool {
		u.embOnlyCache.Delete(key)
		return true
	})
	u.embOnlyCount.Store(0)
	u.cacheSource.Range(func(key, _ any) bool {
		u.cacheSource.Delete(key)
		return true
	})
}

// ClassifyEmbeddingOnly performs L2 embedding-only classification without
// triggering the L3 tree reasoning LLM call. This is significantly faster
// (~50-100ms vs LLM latency) and suitable for auxiliary checks where a rough
// intent signal is sufficient (e.g., checking if conversation history
// contains coding context).
//
// Results are cached in a dedicated bounded cache (separate from the main
// Classify cache, so L2-only results never satisfy full fusion calls). The
// same text within one message cycle is embedded only once across all
// consumers. Degraded results (embedding unavailable) are never cached.
func (u *UnifiedIntentClassifier) ClassifyEmbeddingOnly(msg MessageContext) ClassificationResult {
	cacheKey := classificationCacheKey(u.cacheEpoch.Load(), msg)
	if cached, ok := u.embOnlyCache.Load(cacheKey); ok {
		result := *cached.(*ClassificationResult)
		ReleaseNamedSkillFromWorkflowIntercept(msg.Text, &result)
		return result
	}

	u.mu.RLock()
	emb := u.embedder
	anchors := u.anchors
	isReady := u.ready
	u.mu.RUnlock()

	isNoop := embedding.IsNoop(emb)
	if isNoop || !isReady {
		return ClassificationResult{
			Primary:    LabelUnknown,
			Confidence: 0.30,
			Layer:      0,
			Reason:     "embedding unavailable for fast classification",
			Degraded:   true,
		}
	}

	result, confident, queryVec, anchorMaxCos := classifyByEmbeddingVecScores(emb, anchors, msg.Text)
	if len(queryVec) > 0 {
		result.QueryVec = append([]float32(nil), queryVec...)
	}
	if len(anchorMaxCos) > 0 {
		copied := make(map[string]float64, len(anchorMaxCos))
		for label, score := range anchorMaxCos {
			copied[label] = score
		}
		result.AnchorMaxCos = copied
	}
	// Keep the abstention bit. Callers that treat this result as a route
	// must not read a high cosine on an unresolved composite as a grant.
	result.EmbeddingEarlyExit = confident
	NormalizeDeclaredComposite(&result)
	applyExecutionAffordances(msg.Text, &result)
	result.ToolNames = u.affinity.Resolve(result.Primary, result.Secondary)
	ReleaseNamedSkillFromWorkflowIntercept(msg.Text, &result)
	if !result.Degraded {
		u.storeEmbOnly(cacheKey, &result)
	}
	return result
}

// WithEmbeddingQuery attaches this embedding-only pass so a local head can
// reuse it. A live pass includes the query vector, so the head does not embed
// again. A cache hit kept only the anchor cosines; the head embeds once and
// still receives those scores.
func (u *UnifiedIntentClassifier) WithEmbeddingQuery(ctx context.Context, text string, result ClassificationResult) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if u == nil || strings.TrimSpace(text) == "" || (len(result.QueryVec) == 0 && len(result.AnchorMaxCos) == 0) {
		return ctx
	}
	u.mu.RLock()
	emb := u.embedder
	u.mu.RUnlock()
	if emb == nil || embedding.IsNoop(emb) {
		return ctx
	}
	qe := newQueryEmbedding(emb, text, result.QueryVec)
	qe.AnchorMaxCos = result.AnchorMaxCos
	return WithQueryEmbedding(ctx, qe)
}

// ClassifyCached returns the full-fusion classification previously computed
// for msg in the current message cycle, if one exists. It is a pure cache
// read: it never starts a new embedding or LLM classification. Latency-bound
// consumers (e.g. tool routing) can reuse the main loop's earlier result
// instead of paying for their own tree/LLM call or failing closed when the
// embedding-only channel is degraded.
func (u *UnifiedIntentClassifier) ClassifyCached(msg MessageContext) (ClassificationResult, bool) {
	cacheKey := classificationCacheKey(u.cacheEpoch.Load(), msg)
	if cached, ok := u.cache.Load(cacheKey); ok {
		result := *cached.(*ClassificationResult)
		ReleaseNamedSkillFromWorkflowIntercept(msg.Text, &result)
		return result, true
	}
	return ClassificationResult{}, false
}

// embOnlyCacheMaxEntries bounds the embedding-only cache; when exceeded the
// whole map is dropped (cheap, and entries are per-message in practice).
const embOnlyCacheMaxEntries = 256

func (u *UnifiedIntentClassifier) storeEmbOnly(key string, res *ClassificationResult) {
	if u.embOnlyCount.Add(1) > embOnlyCacheMaxEntries {
		u.embOnlyCache.Range(func(k, _ any) bool {
			u.embOnlyCache.Delete(k)
			return true
		})
		u.embOnlyCount.Store(1)
	}
	stored := classificationWithoutQueryVec(*res)
	u.embOnlyCache.Store(key, &stored)
}

// Ready returns true when Layer 2 anchor embeddings are warmed up.
func (u *UnifiedIntentClassifier) Ready() bool {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.ready
}

// FusionTreeDeadline returns the dual-channel wait budget for the tree channel.
func (u *UnifiedIntentClassifier) FusionTreeDeadline() time.Duration {
	u.mu.RLock()
	defer u.mu.RUnlock()
	if u.fusionTreeDeadline <= 0 {
		return DefaultFusionTreeDeadline
	}
	return u.fusionTreeDeadline
}

// SetFusionTreeDeadline updates how long dual-channel fusion waits for L3.
// Values <= 0 reset to DefaultFusionTreeDeadline. Capped by llmTimeout when set.
func (u *UnifiedIntentClassifier) SetFusionTreeDeadline(d time.Duration) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if d <= 0 {
		d = DefaultFusionTreeDeadline
	}
	if u.llmTimeout > 0 && d > u.llmTimeout {
		d = u.llmTimeout
	}
	u.fusionTreeDeadline = d
}

// SetLLMFunc sets or replaces the Layer 3 LLM callback.
func (u *UnifiedIntentClassifier) SetLLMFunc(fn LLMClassifyFunc) {
	u.mu.Lock()
	u.llmFunc = fn
	u.cacheEpoch.Add(1)
	u.mu.Unlock()
	u.InvalidateCache()
}

// SetLocalHeadProbe sets (or clears with nil) the local head probe used by
// the head/L2 composite override (head_hint_fix.go).
func (u *UnifiedIntentClassifier) SetLocalHeadProbe(fn LocalHeadProbeFunc) {
	u.mu.Lock()
	u.localHeadProbe = fn
	u.cacheEpoch.Add(1)
	u.mu.Unlock()
	u.InvalidateCache()
}

// SetLLMContextFunc sets the cancellable Layer 3 callback.
func (u *UnifiedIntentClassifier) SetLLMContextFunc(fn LLMClassifyContextFunc) {
	u.mu.Lock()
	u.llmContextFunc = fn
	u.cacheEpoch.Add(1)
	u.mu.Unlock()
	u.InvalidateCache()
}

// SetEmbedder sets or replaces the Layer 2 embedder and triggers background
// anchor warmup. This enables late wiring: the UIC can be created with a
// noop embedder at startup (L1-only), then upgraded with a real embedder
// when the embedding model finishes loading.
func (u *UnifiedIntentClassifier) SetEmbedder(emb embedding.Embedder) {
	if emb == nil || embedding.IsNoop(emb) {
		return
	}

	// Rebuild anchors from definitions with the new embedder.
	defs := DefaultDefinitions()
	newAnchors := BuildAnchorsFromDefinitions(defs)

	u.mu.Lock()
	u.embedder = emb
	u.anchors = newAnchors
	u.ready = false // reset until new anchors are warmed up
	u.embeddingGeneration++
	generation := u.embeddingGeneration
	u.cacheEpoch.Add(1)
	u.mu.Unlock()
	u.InvalidateCache()

	go func() {
		warmed, err := warmAnchorsRecovering(emb, newAnchors, func() bool {
			u.mu.RLock()
			defer u.mu.RUnlock()
			return u.embeddingGeneration == generation
		})
		if err != nil {
			log.Printf("[UnifiedIntentClassifier] SetEmbedder: Layer 2 remains unavailable: %v", err)
			return
		}
		u.mu.Lock()
		if u.embeddingGeneration != generation {
			u.mu.Unlock()
			log.Printf("[UnifiedIntentClassifier] SetEmbedder: discarded stale anchor warmup generation=%d", generation)
			return
		}
		u.anchors = warmed
		u.ready = true
		u.cacheEpoch.Add(1)
		u.mu.Unlock()
		u.InvalidateCache()
		log.Println("[UnifiedIntentClassifier] SetEmbedder: anchor warmup complete, Layer 2 now available")
	}()
}

// DiagnoseScores returns all Layer 2 scores for debugging.
// No side effects, no caching.
func (u *UnifiedIntentClassifier) DiagnoseScores(text string) map[IntentLabel]float64 {
	return u.diagnoseScoresCtx(context.Background(), text)
}

// diagnoseScoresCtx is DiagnoseScores reusing the turn's Layer 2 query vector
// when ctx carries a matching one (see query_embedding.go).
func (u *UnifiedIntentClassifier) diagnoseScoresCtx(ctx context.Context, text string) map[IntentLabel]float64 {
	scores := make(map[IntentLabel]float64)

	u.mu.RLock()
	emb := u.embedder
	anchors := u.anchors
	isReady := u.ready
	u.mu.RUnlock()

	if embedding.IsNoop(emb) || !isReady {
		return scores
	}

	queryVec, _, err := IntentQueryEmbedding(ctx, emb, text)
	if err != nil || queryVec == nil {
		return scores
	}

	cal := intentScoreCalibrationFor(emb)
	for _, anchor := range anchors {
		if maxSim, ok := maxAnchorScore(queryVec, anchor, cal); ok {
			scores[anchor.Label] = maxSim
		}
	}

	return scores
}

func classificationCacheKey(epoch uint64, msg MessageContext) string {
	// A classification result may eventually use conversation- or
	// principal-scoped semantic evidence. Keep cache scope aligned with that
	// boundary now, and length-prefix fields so user-controlled NUL bytes cannot
	// make distinct inputs collide.
	parts := append([]string{msg.UserID, msg.Text}, msg.RecentHistory...)
	var b strings.Builder
	fmt.Fprintf(&b, "%d", epoch)
	for _, part := range parts {
		fmt.Fprintf(&b, "\x00%d:", len(part))
		b.WriteString(part)
	}
	return b.String()
}

// Cache provenance markers stored alongside cached classification entries.
const (
	// CacheSourceTree marks an entry whose Layer 3 (or fusion) verdict was
	// adopted — durable routing knowledge that consumers may trust.
	CacheSourceTree = "tree"
	// CacheSourceL2 marks a local-only entry that never escalated to Layer 3.
	CacheSourceL2 = "l2"
)

// CacheTombstoneTTL is how long a per-key tombstone suppresses cache stores
// for one classification scope. Sized to the actual protection need: a late
// verdict (≤30s) plus scheduling grace, well under one recovery
// reclassification window (60s). A successful recovery lifts its tombstone
// immediately, so the TTL only covers abandoned/failed recoveries.
const CacheTombstoneTTL = 3 * time.Minute

// cacheTombstoneSeq makes every armed tombstone unique even when two
// AddCacheTombstone calls land in the same clock tick — the expiry alone is
// not a safe disarm token (equal values would let one recovery disarm
// another's guard via CompareAndDelete).
var cacheTombstoneSeq atomic.Uint64

// CacheTombstoneToken is the disarm token returned by AddCacheTombstone. It
// identifies exactly one armed tombstone; pass it back to
// RemoveCacheTombstone to lift only that tombstone.
type CacheTombstoneToken struct {
	expiry time.Time
	seq    uint64
}

// cacheKeyScope strips the leading epoch segment from a cache key. Tombstones
// deliberately exclude the epoch: epoch bumps already orphan cache entries
// globally, while a tombstone must follow one message across epoch changes
// until it expires.
func cacheKeyScope(cacheKey string) string {
	if i := strings.IndexByte(cacheKey, 0); i >= 0 {
		return cacheKey[i+1:]
	}
	return cacheKey
}

// AddCacheTombstone invalidates exactly one classification scope: stores bound
// to (UserID, Text, RecentHistory) stop being written (and the current entry
// for the scope is dropped) until the tombstone expires. Late tree verdicts
// scheduled before the tombstone are dropped by the same guard when they land.
//
// It returns a disarm token. Two degraded turns with the same text arm the
// same scope concurrently; RemoveCacheTombstone only accepts the token it
// returned, so each recovery disarms exactly its own tombstone and can never
// drop a newer one armed by the other recovery.
func (u *UnifiedIntentClassifier) AddCacheTombstone(msg MessageContext) CacheTombstoneToken {
	cacheKey := classificationCacheKey(u.cacheEpoch.Load(), msg)
	scope := cacheKeyScope(cacheKey)
	token := CacheTombstoneToken{expiry: time.Now().Add(CacheTombstoneTTL), seq: cacheTombstoneSeq.Add(1)}
	u.cacheTombstones.Store(scope, token)
	u.cache.Delete(cacheKey)
	u.cacheSource.Delete(cacheKey)
	return token
}

// RemoveCacheTombstone lifts a scope's tombstone before its TTL, so stores
// become cacheable again immediately. A successful P0-1 recovery calls this
// once its fresh authoritative verdict is in hand — otherwise the scope
// could not be cached (and every resend would re-pay the L3 call) for the
// whole TTL. The token must be the value AddCacheTombstone returned for this
// scope; a mismatched token (another recovery re-armed the scope in the
// meantime) leaves the current tombstone untouched — CompareAndDelete, never
// a bare Delete: a stale in-flight late verdict must not become cacheable
// because an unrelated recovery disarmed someone else's guard.
func (u *UnifiedIntentClassifier) RemoveCacheTombstone(msg MessageContext, token CacheTombstoneToken) {
	cacheKey := classificationCacheKey(u.cacheEpoch.Load(), msg)
	u.cacheTombstones.CompareAndDelete(cacheKeyScope(cacheKey), token)
}

// StoreRecoveredClassification stores an authoritative classification result
// for msg as durable cache knowledge. The P0-1 recovery uses it after lifting
// its tombstone: the fresh verdict's own store was suppressed during the
// tombstone window, and re-sending the LLM just to warm the cache would burn
// a call. A still-tombstoned scope (e.g. a newer recovery pass re-raised one)
// is left alone rather than fought.
func (u *UnifiedIntentClassifier) StoreRecoveredClassification(msg MessageContext, result ClassificationResult) {
	if result.Degraded {
		return
	}
	cacheKey := classificationCacheKey(u.cacheEpoch.Load(), msg)
	u.storeClassification(cacheKey, &result, classificationProvenance(&result))
}

// cacheStoreSuppressed reports whether a store for cacheKey is currently
// tombstoned, clearing the tombstone lazily once it has expired.
func (u *UnifiedIntentClassifier) cacheStoreSuppressed(cacheKey string) bool {
	scope := cacheKeyScope(cacheKey)
	token, ok := u.cacheTombstones.Load(scope)
	if !ok {
		return false
	}
	if time.Now().After(token.(CacheTombstoneToken).expiry) {
		// CompareAndDelete, not Delete: a concurrent AddCacheTombstone may
		// have re-armed this scope with a fresh token between our Load and
		// here; a bare Delete would silently drop the fresh tombstone.
		u.cacheTombstones.CompareAndDelete(scope, token)
		return false
	}
	return true
}

// CachedClassificationProvenance returns the provenance marker of the cached
// classification for msg: CacheSourceTree when the entry adopted an L3
// verdict, CacheSourceL2 for a local-only result. ok is false when nothing is
// cached for the scope.
func (u *UnifiedIntentClassifier) CachedClassificationProvenance(msg MessageContext) (source string, ok bool) {
	cacheKey := classificationCacheKey(u.cacheEpoch.Load(), msg)
	stored, found := u.cacheSource.Load(cacheKey)
	if !found {
		return "", false
	}
	return stored.(string), true
}

func classificationProvenance(result *ClassificationResult) string {
	if result.Layer >= 3 {
		return CacheSourceTree
	}
	return CacheSourceL2
}

func fusionCacheKey(epoch uint64, text string) string {
	return fmt.Sprintf("%d\x00%s", epoch, text)
}

// cacheAndLog stores the result in cache and logs the decision.
func (u *UnifiedIntentClassifier) cacheAndLog(cacheKey, text string, result *ClassificationResult) {
	// Degraded results commonly represent cancellation, timeout, or a transient
	// provider outage. Caching them would let one aborted turn suppress a later
	// authoritative route for the same request scope.
	ReleaseNamedSkillFromWorkflowIntercept(text, result)
	if !result.Degraded {
		if u.cacheStoreSuppressed(cacheKey) {
			// A degraded-turn recovery tombstoned this exact scope: the store is
			// dropped so a background late verdict cannot poison the re-run.
			log.Printf("[UnifiedIntentClassifier] cache store dropped by tombstone: text_len=%d primary=%s layer=%d",
				len([]rune(text)), result.Primary, result.Layer)
		} else {
			// Do not retain the Layer 2 vector in the long-lived classification
			// cache (≈4 KB per turn). Live PreResolved still carries QueryVec
			// for same-turn tool routing.
			u.storeClassification(cacheKey, result, classificationProvenance(result))
		}
	}
	log.Printf("[UnifiedIntentClassifier] result: text_len=%d primary=%s conf=%.2f layer=%d reason=%s",
		len([]rune(text)), result.Primary, result.Confidence, result.Layer, result.Reason)
}

// scheduleLateTreeVerdict re-runs the tree in the background after the fusion
// deadline degraded the current turn. Tool routing on THIS turn must still
// ClassifyCached: leftover SkipUnifiedClassifier forbids live fusion, not a
// cache read, and the tree often lands before leftover tool assembly. The
// same cache also turns a user resend into a correctly routed turn. The
// result mirrors the synchronous tree-success path (workflow type, composite
// normalization, affordances, tool affinity). Single-flight per epoch-agnostic
// scope (cacheKeyScope), shared with detached slow-response reads and P0-1
// reclassifications; the first channel to claim a scope wins, so a concurrent
// retry never double-sends. The verdict itself still stores under the
// captured epoch-bound cacheKey, so a stale verdict can never satisfy a newer
// configuration's classification even though the in-flight claim survives an
// epoch bump.
func (u *UnifiedIntentClassifier) scheduleLateTreeVerdict(cacheKey, text string) {
	u.scheduleLateTreeVerdictWith(nil, cacheKey, text)
}

// scheduleLateTreeVerdictWith is scheduleLateTreeVerdict that forwards the
// turn's Layer 2 query vector (if turnCtx carries one) to the detached tree
// call, without inheriting turnCtx's cancellation.
func (u *UnifiedIntentClassifier) scheduleLateTreeVerdictWith(turnCtx context.Context, cacheKey, text string) {
	u.mu.RLock()
	llmFn := u.llmFunc
	llmContextFn := u.llmContextFunc
	treeText := u.treeText
	timeout := u.llmTimeout
	u.mu.RUnlock()
	if llmFn == nil && llmContextFn == nil {
		return
	}
	if timeout <= 0 {
		timeout = DefaultLLMTimeout
	}
	scope := cacheKeyScope(cacheKey)
	if _, loaded := u.lateTree.LoadOrStore(scope, struct{}{}); loaded {
		return
	}
	go func() {
		defer u.lateTree.Delete(scope)
		// Desktop installs a gate that waits until the user-visible turn has
		// taken and then released the foreground lane. The wait is outside
		// the HTTP budget. A late tree that acquires a slot before the chat
		// POST is cancelled by foreground preemption and never caches a
		// verdict. A nil gate (tests, non-desktop) starts immediately.
		waitLateTreeForeground()
		base := WithLateTree(context.Background())
		if qe, ok := QueryEmbeddingFromContext(turnCtx); ok {
			base = WithQueryEmbedding(base, qe)
		}
		candidates, err := classifyByTreeWithTimeout(base, llmContextFn, llmFn, treeText, text, timeout)
		if err != nil || len(candidates) == 0 {
			return
		}
		top := candidates[0]
		secondary, offered := splitTreeCompanionLabels(candidates)
		result := ClassificationResult{
			Primary:      top.Label,
			Confidence:   top.Score,
			Secondary:    secondary,
			Offered:      offered,
			Layer:        3,
			Reason:       fmt.Sprintf("late tree verdict after fusion timeout: %s (%.3f)", top.Label, top.Score),
			WorkflowType: top.WorkflowType,
		}
		if top.Label == LabelCoding && top.WorkflowType == "coding" {
			result.CreationOriented = true
		}
		NormalizeDeclaredComposite(&result)
		applyExecutionAffordances(text, &result)
		result.ToolNames = u.affinity.Resolve(result.Primary, result.Secondary)
		discarded, leader, leaderScore, verdictScore := u.verdictContradictedByLocal(context.Background(), text, result.Primary)
		if stamped, ok := stampCatalogGap(result, leader, leaderScore, verdictScore); ok {
			// A late non_coding verdict must keep the gap mark. Caching a
			// plain non_coding answer would make the resend an ordinary
			// question, and the next plan would miss craft_tool.
			log.Printf("[UnifiedIntentClassifier] late catalog gap: text_len=%d tree=%s(%.3f) local_leader=%s(%.3f)",
				utf8.RuneCountInString(text), result.Primary, result.Confidence, leader, leaderScore)
			result = stamped
			discarded = false
		}
		if discarded {
			// A single background LLM sample must not become durable routing
			// knowledge when the local channel both strongly supports a
			// different label and shows no support for the verdict. Caching it
			// would poison the exact resend this mechanism exists to rescue
			// (2026-08-25: "生成…ppt…网上找…照片" cached coding 0.95 over a
			// local office 0.855 leader).
			log.Printf("[UnifiedIntentClassifier] late tree verdict discarded by local cross-check: text_len=%d verdict=%s(%.3f local) local_leader=%s(%.3f)",
				utf8.RuneCountInString(text), result.Primary, verdictScore, leader, leaderScore)
			return
		}
		// A successful background verdict is positive endpoint health evidence:
		// lift the fast-degrade memory so the remaining window does not keep
		// suppressing escalations after the endpoint has recovered.
		u.clearTreeEndpointFailure()
		u.cacheAndLog(cacheKey, text, &result)
	}()
}

// verdictContradictedByLocal reports whether a tree verdict is grossly
// contradicted by the local embedding channel. Embedding space on the
// installed model is dense (unrelated labels still score ~0.6), so an absolute
// floor cannot discriminate; the check uses the margin between the local
// leader and the verdict label instead. A verdict that names the other half of
// a taxonomy-declared composite pair with the leader is plausible routing, not
// a misroll, and stays valid. Both observed misrolls cleared this bar by a
// wide margin (2026-08-25: coding 0.95 cached over a local office 0.855
// leader, gap 0.198; 2026-08-26: browser 0.90 served live over the same
// leader, gap 0.180, HostRejected as no_feasible_provider).
func (u *UnifiedIntentClassifier) verdictContradictedByLocal(ctx context.Context, text string, verdict IntentLabel) (discarded bool, leader IntentLabel, leaderScore, verdictScore float64) {
	scores := u.diagnoseScoresCtx(ctx, text)
	if len(scores) == 0 {
		return false, "", 0, 0
	}
	for label, score := range scores {
		if score > leaderScore {
			leader, leaderScore = label, score
		}
	}
	verdictScore = scores[verdict]
	if leader == "" || leader == verdict {
		return false, leader, leaderScore, verdictScore
	}
	// A non-capability verdict is the tree saying this sentence is not a
	// tool family. non_coding at 0.90 against a local office leader is a
	// picture request; discarding it minted document.write.office, and
	// tools_search then told the model to call office and not to say a
	// tool was missing (2026-11-05 「生成…图片」). The contradiction guard
	// only rejects a managed family the local channel does not support.
	if verdict.IsNonCapabilityLabel() {
		return false, leader, leaderScore, verdictScore
	}
	if declaredCompositeIntentPair(leader, verdict) {
		return false, leader, leaderScore, verdictScore
	}
	if leaderScore >= verdictLocalLeaderFloor && leaderScore-verdictScore >= verdictLocalMargin {
		return true, leader, leaderScore, verdictScore
	}
	return false, leader, leaderScore, verdictScore
}

// lateTreeInFlightAdoptWait is how long a background tree keeps waiting after
// its own deadline when the desktop helper is blocked on a detached read of
// the same payload. That read's grace ceiling is 60s (guiapp detachedReadMaxGrace).
// The deadline can fire while most of that grace remains. A stuck callback
// cannot hold the single-flight claim longer than this.
const lateTreeInFlightAdoptWait = 60 * time.Second

// lateTreeForegroundGate, when set, blocks a background late-tree goroutine
// until the desktop user turn has released the foreground LLM lane. The HTTP
// budget starts only after it returns. atomic.Value stores a func(); the
// zero value and an empty func both mean "start immediately".
var lateTreeForegroundGate atomic.Value

// SetLateTreeForegroundGate installs the desktop wait described above.
// A nil fn clears the gate. Corelib tests leave it unset so they stay fast.
func SetLateTreeForegroundGate(fn func()) {
	if fn == nil {
		lateTreeForegroundGate.Store(func() {})
		return
	}
	lateTreeForegroundGate.Store(fn)
}

func waitLateTreeForeground() {
	fn, _ := lateTreeForegroundGate.Load().(func())
	if fn != nil {
		fn()
	}
}

type lateTreeContextKey struct{}

// WithLateTree marks a tree call that is not on the user-visible path.
// The desktop LLM callback uses it to schedule the request as background work.
func WithLateTree(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, lateTreeContextKey{}, true)
}

// LateTree reports whether ctx was marked by WithLateTree.
func LateTree(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	late, _ := ctx.Value(lateTreeContextKey{}).(bool)
	return late
}

// ModelDiscoveryReasonMark is a turn whose tool list is not chosen by the
// intent classifier. The chat model petitions a directory name. The clock
// label exists only so a surface can be published; it is not a tool decision.
const ModelDiscoveryReasonMark = "model discovery:"

// ModelDiscoveryClassification is the host stand-in for a classifier verdict.
// Primary is the local clock so the planner can open a surface. The reason
// mark is what the directory and the allowlist consult.
func ModelDiscoveryClassification() ClassificationResult {
	return ClassificationResult{
		Primary:    LabelCurrentTime,
		Confidence: 1,
		Layer:      0,
		Reason:     ModelDiscoveryReasonMark + " the chat model chooses the tool",
	}
}

// ClassificationIsModelDiscovery reports a turn that must not mint a tool
// family from an intent model.
func ClassificationIsModelDiscovery(result ClassificationResult) bool {
	return strings.Contains(result.Reason, ModelDiscoveryReasonMark)
}

// CatalogGapReasonMark is a non_coding tree verdict that refused the local
// tool leader. The host must not mint that leader. It opens skill search,
// then craft_tool. Continuation, unknown, and ambiguous are not this mark.
const CatalogGapReasonMark = "catalog gap:"

// ClassificationHasCatalogGap reports a non_coding verdict that refused the
// local tool leader. RunnerUp is that leader and is not a grant.
func ClassificationHasCatalogGap(result ClassificationResult) bool {
	return result.Primary == LabelNonCoding && strings.Contains(result.Reason, CatalogGapReasonMark)
}

// stampCatalogGap records that non_coding refused a confident local tool.
// Companions and tool names are cleared so the refused family cannot be
// petitioned or replayed as this turn's plan.
func stampCatalogGap(result ClassificationResult, leader IntentLabel, leaderScore, verdictScore float64) (ClassificationResult, bool) {
	if result.Primary != LabelNonCoding || leader == "" || leader.IsNonCapabilityLabel() {
		return result, false
	}
	if leaderScore < verdictLocalLeaderFloor || leaderScore-verdictScore < verdictLocalMargin {
		return result, false
	}
	result.Secondary = nil
	result.Offered = nil
	result.ToolNames = nil
	result.Degraded = false
	result.RunnerUp = leader
	result.RunnerUpScore = leaderScore
	result.Reason = fmt.Sprintf("%s tree %s(%.3f) refused local leader %s(%.3f)", CatalogGapReasonMark, result.Primary, result.Confidence, leader, leaderScore)
	return result, true
}

// verdictLocalLeaderFloor is the local confidence required before the
// cross-check may overrule a background tree verdict. Below it the local
// channel is itself ambiguous, which is exactly when the tree's correction is
// most valuable and must stay cacheable.
const verdictLocalLeaderFloor = 0.80

// verdictLocalMargin is the leader-minus-verdict embedding gap that marks
// a verdict as locally unsupported. Sized from production measurements on the
// earlier 768-dim Gemma model: a gross misroll (coding on a PPT request)
// scored 0.198 below the office leader, while legitimate corrections stay
// within ~0.15 of the leader. Re-measure the margin distribution if the
// embedding model changes.
const verdictLocalMargin = 0.15

// truncateText truncates text to maxRunes for logging.
func truncateText(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	return fmt.Sprintf("%s...", string(runes[:maxRunes]))
}

// ---------------------------------------------------------------------------
// Dual-channel parallel fusion
// ---------------------------------------------------------------------------

// embeddingTopK returns the top-k embedding cosine similarity scores as
// labelScore pairs for the fusion pipeline. This is the raw signal from
// the embedding channel, without any confidence thresholding.
func (u *UnifiedIntentClassifier) embeddingTopK(text string, topK int) []labelScore {
	// Snapshot embedder and anchors under lock to avoid racing with SetEmbedder.
	u.mu.RLock()
	emb := u.embedder
	anchors := u.anchors
	u.mu.RUnlock()

	queryVec, err := embedIntentQuery(emb, text)
	if err != nil || queryVec == nil {
		return nil
	}
	cal := intentScoreCalibrationFor(emb)

	type scored struct {
		label IntentLabel
		score float64
	}
	var scores []scored

	for _, anchor := range anchors {
		if maxSim, ok := maxAnchorScore(queryVec, anchor, cal); ok {
			scores = append(scores, scored{anchor.Label, maxSim})
		}
	}

	// Sort descending by score.
	sort.Slice(scores, func(i, j int) bool {
		return scores[i].score > scores[j].score
	})

	// Take top-k.
	if topK > 0 && len(scores) > topK {
		scores = scores[:topK]
	}

	result := make([]labelScore, len(scores))
	for i, s := range scores {
		result[i] = LabelScore(s.label, s.score)
	}
	return result
}

// classifyWithFusion runs L2 (embedding) and L3 (tree reasoning) in parallel,
// then fuses their results using the weighted formula from intent-fusion.
//
// This is the core dual-channel fusion pipeline:
//
//	L2 embedding (5ms)  ──┐
//	                      ├── MergeAndScore → Decide → FusionResult
//	L3 tree LLM (2-8s) ──┘
func (u *UnifiedIntentClassifier) classifyWithFusion(text string) FusionResult {
	t0 := time.Now()

	// Snapshot fusion config under lock (SetFusionConfig may be called concurrently).
	u.mu.RLock()
	fusionCfg := u.fusionCfg
	llmFn := u.llmFunc
	llmContextFn := u.llmContextFunc
	treeDeadline := u.fusionTreeDeadline
	u.mu.RUnlock()

	type embResult struct {
		scores []labelScore
		ms     float64
	}
	type treeResult struct {
		candidates []TreeCandidate
		ms         float64
		err        error
	}

	embCh := make(chan embResult, 1)
	treeCh := make(chan treeResult, 1)

	// L2: embedding channel (runs in goroutine).
	go func() {
		t := time.Now()
		scores := u.embeddingTopK(text, 5)
		embCh <- embResult{scores: scores, ms: float64(time.Since(t).Milliseconds())}
	}()

	// L3: tree reasoning channel (runs in goroutine). Cancelling this context
	// on the fusion deadline releases the HTTP request instead of leaving a
	// slow classifier occupying an LLM scheduler slot in the background.
	treeCtx, cancelTree := context.WithCancel(context.Background())
	defer cancelTree()
	go func() {
		t := time.Now()
		// parentCtx is context.Background() because classifyWithFusion currently
		// has NO production callers (tests only) and therefore no turn context
		// to propagate. When this path is wired into the live turn, the caller
		// MUST pass the turn ctx here — a detached Background would sever user
		// cancellation from the tree channel (and break detached-read adoption).
		candidates, err := ClassifyByTreeContext(treeCtx, context.Background(), llmContextFn, llmFn, u.treeText, text)
		treeCh <- treeResult{candidates: candidates, ms: float64(time.Since(t).Milliseconds()), err: err}
	}()

	// Wait for embedding (fast, <100ms typically).
	emb := <-embCh

	// Wait for tree channel with the configurable fusion-only deadline (default 5s), NOT the
	// full 30s LLM timeout. Dual-channel fusion already has embedding; waiting for a
	// slow reasoning model only delays the control path. On timeout we degrade to
	// embedding-only (designed path) and cancel the context-aware transport.
	if treeDeadline <= 0 {
		treeDeadline = DefaultFusionTreeDeadline
	}
	var tree treeResult
	treeTimer := time.NewTimer(treeDeadline)
	select {
	case tree = <-treeCh:
		// Tree responded within deadline.
		if !treeTimer.Stop() {
			select {
			case <-treeTimer.C:
			default:
			}
		}
	case <-treeTimer.C:
		cancelTree()
		// Tree too slow — proceed with embedding only.
		tree = treeResult{err: fmt.Errorf("tree channel deadline exceeded (%s)", treeDeadline)}
	}

	embOK := len(emb.scores) > 0
	treeOK := tree.err == nil && len(tree.candidates) > 0

	if !embOK && !treeOK {
		log.Printf("[UnifiedIntentClassifier] fusion: both channels failed")
		return FusionResult{
			Verdict:        VerdictLow,
			TotalMs:        float64(time.Since(t0).Milliseconds()),
			Degraded:       true,
			ActiveChannels: []string{},
		}
	}

	// Determine effective alpha based on channel availability.
	alpha := fusionCfg.Alpha
	var activeChannels []string
	degraded := false

	if embOK && treeOK {
		activeChannels = []string{"embedding", "tree"}
	} else if embOK {
		alpha = 1.0
		activeChannels = []string{"embedding"}
		degraded = true
		log.Printf("[UnifiedIntentClassifier] fusion degraded: tree channel failed: %v", tree.err)
	} else {
		alpha = 0.0
		activeChannels = []string{"tree"}
		degraded = true
		log.Printf("[UnifiedIntentClassifier] fusion degraded: embedding channel returned no scores")
	}

	// Convert tree candidates to labelScore pairs and extract workflow types.
	var treeScores []labelScore
	var treeWorkflowTypes map[IntentLabel]string
	for _, c := range tree.candidates {
		treeScores = append(treeScores, LabelScore(c.Label, c.Score))
		if c.WorkflowType != "" {
			if treeWorkflowTypes == nil {
				treeWorkflowTypes = make(map[IntentLabel]string)
			}
			treeWorkflowTypes[c.Label] = c.WorkflowType
		}
	}

	// Merge and score.
	candidates := MergeAndScore(emb.scores, treeScores, alpha, treeWorkflowTypes)
	result := Decide(candidates, fusionCfg)
	result.EmbMs = emb.ms
	result.TreeMs = tree.ms
	result.TotalMs = float64(time.Since(t0).Milliseconds())
	result.Degraded = degraded
	result.ActiveChannels = activeChannels

	if len(candidates) > 0 {
		runnerName := "-"
		runnerScore := 0.0
		if result.RunnerUp != nil {
			runnerName = string(result.RunnerUp.Label)
			runnerScore = result.RunnerUp.FinalScore
		}
		log.Printf("[UnifiedIntentClassifier] fusion: verdict=%s top=%s(%.3f) runner=%s(%.3f) "+
			"channels=%v emb=%.0fms tree=%.0fms total=%.0fms",
			result.Verdict, result.Top.Label, result.Top.FinalScore,
			runnerName, runnerScore,
			activeChannels, emb.ms, tree.ms, result.TotalMs)
	}

	return result
}

// fusionToClassification converts a FusionResult to a ClassificationResult,
// maintaining backward compatibility with all existing consumers.
//
// WorkflowType is extracted from the winning candidate's tree channel data.
// This eliminates the need for a separate IUM LLM call to determine workflow type.
//
// Local lexical results are not used as fallback. When fusion produces a low
// confidence result, we return Ambiguous rather than guessing from wording.
func (u *UnifiedIntentClassifier) fusionToClassification(fr FusionResult) ClassificationResult {
	// Both channels failed; return ambiguous.
	if fr.Verdict == VerdictLow && len(fr.ActiveChannels) == 0 {
		return ClassificationResult{
			Primary:    LabelAmbiguous,
			Confidence: 0,
			Layer:      0,
			Reason:     "fusion: both channels failed, no confident classification",
		}
	}

	result := ClassificationResult{
		Primary:      fr.Top.Label,
		Confidence:   fr.Top.FinalScore,
		Layer:        23, // indicates fusion of L2+L3
		WorkflowType: fr.Top.WorkflowType,
		Degraded:     fr.Degraded,
	}

	// --- Degraded-mode WorkflowType inference ---
	// When the L3 tree channel fails, WorkflowType is empty because only the
	// tree fills it. BuildWorkflowTypeMap supplies a default for labels that
	// have one type, or a primary/fallback pair (coding, then maintenance).
	// A catalog of many projects, such as workflow_task, is not given a
	// default: the first listed type would be the wrong project.
	//
	// This keeps embedding-only mode able to produce WorkflowType="coding"
	// for a confident LabelCoding classification.
	//
	// Only applied when:
	//   1. WorkflowType is empty (tree didn't provide it)
	//   2. The tree channel was NOT active — i.e., it failed or was unavailable.
	//      When the tree channel IS active and returned empty WorkflowType,
	//      that's a deliberate decision (e.g., "修改函数返回值" is coding but
	//      not creation-oriented). We must not override the tree's judgment.
	//   3. Verdict is not LOW (we trust the label enough)
	//   4. The label has a degraded default in WorkflowTypeMap
	if result.WorkflowType == "" && fr.Verdict != VerdictLow && !fr.Top.InTree {
		if wfType, ok := u.fusionCfg.WorkflowTypeMap[result.Primary]; ok {
			result.WorkflowType = wfType
			log.Printf("[UnifiedIntentClassifier] WorkflowType inferred from definition: "+
				"label=%s → workflow_type=%q (tree channel %s)",
				result.Primary, wfType, degradedReason(fr))
		}
	}

	// CreationOriented is determined by the fusion result itself.
	// When the tree channel classifies as coding with workflow_type="coding",
	// that's a creation-oriented task. Bug-fix and maintenance intents from
	// the tree channel don't set CreationOriented.
	//
	// Also set when WorkflowType was inferred from definition (degraded mode).
	if result.Primary == LabelCoding && result.WorkflowType == "coding" {
		result.CreationOriented = true
	}

	switch fr.Verdict {
	case VerdictClear:
		result.Reason = fmt.Sprintf("fusion-clear: %s (%.3f)", fr.Top.Label, fr.Top.FinalScore)
	case VerdictAmbiguous:
		if fr.RunnerUp != nil {
			result.Reason = fmt.Sprintf("fusion-ambiguous: %s (%.3f) vs %s (%.3f)",
				fr.Top.Label, fr.Top.FinalScore,
				fr.RunnerUp.Label, fr.RunnerUp.FinalScore)
			result.Secondary = []IntentLabel{fr.RunnerUp.Label}
		} else {
			result.Reason = fmt.Sprintf("fusion-ambiguous: %s (%.3f)", fr.Top.Label, fr.Top.FinalScore)
		}
	case VerdictLow:
		// Low confidence — return ambiguous. Do not fall back to local rules.
		result.Primary = LabelAmbiguous
		result.WorkflowType = "" // low confidence → don't trust workflow type
		result.Reason = fmt.Sprintf("fusion-low: top=%s (%.3f) below threshold", fr.Top.Label, fr.Top.FinalScore)
	}

	return result
}

// SetFusionConfig updates the fusion parameters (alpha, delta, lowThreshold).
// Useful for runtime calibration or A/B testing. Thread-safe.
func (u *UnifiedIntentClassifier) SetFusionConfig(cfg FusionConfig) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.fusionCfg = cfg
}

// degradedReason returns a human-readable description of why the fusion was degraded.
func degradedReason(fr FusionResult) string {
	if !fr.Degraded {
		return "not degraded"
	}
	for _, ch := range []string{"embedding", "tree"} {
		found := false
		for _, active := range fr.ActiveChannels {
			if active == ch {
				found = true
				break
			}
		}
		if !found {
			return ch + " failed"
		}
	}
	return "degraded"
}

// GetFusionConfig returns the current fusion parameters. Thread-safe.
func (u *UnifiedIntentClassifier) GetFusionConfig() FusionConfig {
	u.mu.RLock()
	defer u.mu.RUnlock()
	return u.fusionCfg
}

// LastFusionResult returns the FusionResult for the given text if it was
// classified via the fusion path. Returns nil if the text was classified
// via L1 fast path or is not in cache. Used for diagnostics.
func (u *UnifiedIntentClassifier) LastFusionResult(text string) *FusionResult {
	if cached, ok := u.fusionCache.Load(fusionCacheKey(u.cacheEpoch.Load(), text)); ok {
		fr := cached.(FusionResult)
		return &fr
	}
	return nil
}

// IsWorkflowCandidate returns true if the given label could potentially
// trigger a multi-phase workflow. Derived from IntentDefinition.MayTriggerWorkflow
// at construction time. Labels NOT in this set are definitively non-workflow.
//
// Used by the workflow interception chain to fast-reject non-workflow intents
// before calling IntentUnderstandingManager (which makes an expensive LLM call).
func (u *UnifiedIntentClassifier) IsWorkflowCandidate(label IntentLabel) bool {
	return u.workflowCandidates[label]
}

// GetWorkflowRejectThreshold returns the minimum UIC confidence required to
// fast-reject a non-workflow intent before calling IntentUnderstandingManager.
// Sourced from FusionConfig, tunable via SetFusionConfig or offline calibration.
func (u *UnifiedIntentClassifier) GetWorkflowRejectThreshold() float64 {
	u.mu.RLock()
	defer u.mu.RUnlock()
	t := u.fusionCfg.WorkflowRejectThreshold
	if t <= 0 {
		return DefaultWorkflowRejectThreshold
	}
	return t
}
