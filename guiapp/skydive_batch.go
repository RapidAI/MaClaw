package guiapp

import (
	"context"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

var (
	skydiveBatchSkipMu    sync.Mutex
	skydiveBatchSkipByG   = map[uint64]int{}
)

func skydiveBatchRefreshSuppressed() bool {
	if !skydiveBound() {
		return false
	}
	skydiveBatchSkipMu.Lock()
	n := skydiveBatchSkipByG[computerUseGoroutineID()]
	skydiveBatchSkipMu.Unlock()
	return n > 0
}

func skydiveWithBatchRefreshSuppressed(fn func()) {
	gid := computerUseGoroutineID()
	skydiveBatchSkipMu.Lock()
	skydiveBatchSkipByG[gid]++
	skydiveBatchSkipMu.Unlock()
	defer func() {
		skydiveBatchSkipMu.Lock()
		if skydiveBatchSkipByG[gid] <= 1 {
			delete(skydiveBatchSkipByG, gid)
		} else {
			skydiveBatchSkipByG[gid]--
		}
		skydiveBatchSkipMu.Unlock()
	}()
	fn()
}

// A10: batching. A model reply may carry several actions, but only a run
// of actions that needs no fresh observation may commit as a batch:
// consecutive scrolls, repeated keys and type continuations. Clicks,
// focus and drags are observation boundaries and end the batch. Every
// action still goes through skydiveCommitAction, so the takeover, scope,
// confirm, repeat and effect gates all apply per action. This relaxes the
// one-action-per-beat invariant explicitly, and only for batchable calls
// on a beat the batch seam produced; MACLAW_SKYDIVE_BATCH=off restores
// one action per beat.
func skydiveBatchEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_BATCH")), "off")
}

func skydiveBatchMax() int {
	if raw := strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_BATCH_MAX")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 4
}

// skydiveBatchable reports whether a call needs no fresh observation and
// may follow another action in the same beat.
func skydiveBatchable(call skydiveToolCall) bool {
	switch call.Tool {
	case "computer_scroll", "computer_key", "computer_type":
		return true
	}
	return false
}

// skydiveCanvasWindow reports drawing/whiteboard windows where consecutive
// click (color/tool pick) and drag (stroke) actions form a single drawing
// batch rather than separate navigation boundaries.
func skydiveCanvasWindow(window string) bool {
	if skydiveIsSelfHUDWindow(window) {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(window))
	if lower == "" {
		return false
	}
	if lower == "paint" || strings.HasSuffix(lower, " - paint") {
		return true
	}
	for _, token := range []string{"画图", "mspaint", "白板", "whiteboard"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func skydiveBatchableForBeat(beat *skydiveBeat, call skydiveToolCall) bool {
	if skydiveBatchable(call) {
		return true
	}
	if beat != nil && skydiveCanvasWindow(beat.window) && (call.Tool == "computer_drag" || call.Tool == "computer_click") {
		return true
	}
	return false
}

// skydiveCommitBatch commits a batch in order and stops at the first
// failure or observation boundary. It returns how many actions committed,
// whether the first one committed, and whether the first refusal was a
// UIPI integrity block (so the beat can report it instead of a noop).
func skydiveCommitBatch(beat *skydiveBeat, calls []skydiveToolCall) (committed int, firstOK bool, blocked bool) {
	if len(calls) == 0 {
		return 0, false, false
	}
	if !skydiveBatchEnabled() || len(calls) == 1 {
		_, firstOK, reason := skydiveCommitAction(beat, calls[0])
		if firstOK {
			return 1, true, false
		}
		return 0, false, reason == skydiveReasonUIPIBlocked || reason == skydiveReasonScrollBlocked
	}
	if beat != nil {
		beat.batch = true
	}
	limit := skydiveBatchMax()
	if beat != nil && skydiveCanvasWindow(beat.window) {
		for _, c := range calls {
			if c.Tool == "computer_drag" {
				if limit < 24 {
					limit = 24
				}
				break
			}
		}
	}
	runCount := 0
	for i, call := range calls {
		if i > 0 && !skydiveBatchableForBeat(beat, call) {
			break
		}
		if i >= limit {
			break
		}
		runCount++
	}
	for i := 0; i < runCount; i++ {
		call := calls[i]
		var ok bool
		var reason string
		if i < runCount-1 {
			// Skip expensive post-action foreground refresh on intermediate
			// batch steps (e.g. ctrl+a before backspace); the final step
			// still runs the full refresh contract.
			skydiveWithBatchRefreshSuppressed(func() {
				_, ok, reason = skydiveCommitAction(beat, call)
			})
		} else {
			_, ok, reason = skydiveCommitAction(beat, call)
		}
		if !ok {
			if i == 0 {
				return 0, false, reason == skydiveReasonUIPIBlocked || reason == skydiveReasonScrollBlocked
			}
			break
		}
		// A successful foreground commit bumps the observation
		// generation; re-sync the beat so the next batchable action,
		// decided from the same observation, is not refused as stale.
		// Epoch, actor and pause checks still apply per action.
		if beat != nil {
			beat.observeGen = skydiveCurrentObserveGen()
		}
		if i == 0 {
			firstOK = true
		}
		committed++
	}
	return committed, firstOK, false
}

// skydiveAskModelBatchRequest is the production batch request behind the
// batch seam. It parses with skydiveParseActions, so a JSON array or row
// DSL reply both produce a batch, while a single object yields one call.
func skydiveAskModelBatchRequest(ctx context.Context, a *App, prompt, observeText, image string, visionW, visionH int, reference string) ([]skydiveToolCall, error) {
	resp, err := skydiveRequestModelRaw(ctx, a, prompt, observeText, image, visionW, visionH, reference)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errSkydiveEmptyResponse
	}
	calls, parseFailed := skydiveParseActionsWithStatus(resp.Content)
	if parseFailed {
		skydiveMarkContextParseFailed(ctx)
	}
	return calls, nil
}

var skydiveAskModelBatchProd = func(ctx context.Context, a *App, prompt, observeText, image string, visionW, visionH int, reference string) ([]skydiveToolCall, error) {
	return skydiveAskModelBatchRequest(ctx, a, prompt, observeText, image, visionW, visionH, reference)
}

var skydiveAskModelBatch = skydiveAskModelBatchProd

// skydiveSingleSeamReplaced reports whether a test has replaced the
// single-action seam. Func values are not comparable with !=, so
// compare code pointers. CallModel uses the batch seam in production
// and falls back to the single seam when a test has stubbed it, so the
// existing single-action stubs keep driving the beats.
// skydiveWithReferenceReplaced reports whether a test has replaced the
// reference seam. CallModel prefers it when a fresh reference frame is
// available, unless only the single-action seam was stubbed, whose
// default would otherwise be bypassed by a real model request.
func skydiveWithReferenceReplaced() bool {
	return skydiveAskModelWithReference != nil &&
		reflect.ValueOf(skydiveAskModelWithReference).Pointer() != reflect.ValueOf(skydiveAskModelWithReferenceProd).Pointer()
}

func skydiveSingleSeamReplaced() bool {
	return skydiveAskModel != nil &&
		reflect.ValueOf(skydiveAskModel).Pointer() != reflect.ValueOf(skydiveAskModelProd).Pointer()
}
