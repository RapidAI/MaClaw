package guiapp

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/devecocode"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/lobsterai"
	"github.com/RapidAI/CodeClaw/corelib/qoder"
	"github.com/RapidAI/CodeClaw/corelib/trae"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
)

// llmSimpleHTTPError carries the HTTP status of a failed simple (non-stream)
// LLM request so control-plane callers — e.g. the unified intent classifier —
// can classify 5xx endpoint health through the structural HTTPStatusCode()
// interface without parsing message text. dumpLLMContext's plain-error
// formats predate that interface, and the Responses wire builds its message
// via classifyResponsesAPIHTTPError; both wrap into this type at their
// non-OK exits.
type llmSimpleHTTPError struct {
	status int
	msg    string
}

func (e *llmSimpleHTTPError) Error() string { return e.msg }
func (e *llmSimpleHTTPError) HTTPStatusCode() int {
	return e.status
}

// dumpLLMContext reports LLM HTTP failures without persisting prompt/request
// bodies. Those bodies may contain browser observations, screenshots OCR, or
// user secrets, so writing them under ~/.maclaw would leak private context.
func dumpLLMContext(statusCode int, respMsg string, requestBody []byte, tempDir string) error {
	_ = tempDir
	ctxLen := len(requestBody)
	if statusCode != http.StatusInternalServerError {
		return fmt.Errorf("HTTP %d: %s (context %d bytes)", statusCode, respMsg, ctxLen)
	}
	return &llmSimpleHTTPError{
		status: statusCode,
		msg:    fmt.Sprintf("HTTP %d (context %d bytes, request body not dumped): %s", statusCode, ctxLen, respMsg),
	}
}

// llmSimpleResponse is a minimal response from a simple (non-tool-calling) LLM request.
// Content is the display text. RawContent and ReasoningContent keep the provider
// fields before that display filter, so a caller whose contract is a block inside
// the message can still see it when the filter removes the only copy.
type llmSimpleResponse struct {
	Content          string
	RawContent       string
	ReasoningContent string
	FinishReason     string
	// Usage is the provider-reported usage for this request. Nil means the
	// provider did not report any; callers must not invent a value.
	Usage *llm.Usage
}

func newSimpleLLMResponse(text, finishReason string) *llmSimpleResponse {
	return &llmSimpleResponse{Content: stripThinkingTags(text), FinishReason: finishReason}
}

// finishSimpleLLMText keeps the provider's content and reasoning fields apart.
// Content stays the stripped display text other callers already use.
func finishSimpleLLMText(content, reasoning, finishReason string) *llmSimpleResponse {
	return finishSimpleLLMTextUsage(content, reasoning, finishReason, nil)
}

// finishSimpleLLMTextUsage keeps the provider usage on the simple response so
// review/ledger callers can record what the provider actually billed.
func finishSimpleLLMTextUsage(content, reasoning, finishReason string, usage *llm.Usage) *llmSimpleResponse {
	text := content
	if text == "" {
		text = reasoning
	}
	resp := newSimpleLLMResponse(text, finishReason)
	resp.RawContent = content
	resp.ReasoningContent = reasoning
	resp.Usage = usage
	return resp
}

// simpleLLMRequestOptions describes a control-plane request whose output must
// follow a machine-readable contract.  Ordinary simple requests intentionally
// retain their existing provider behaviour.
type simpleLLMRequestOptions struct {
	ResponseFormat         interface{}
	PreserveResponseFormat bool
	// DetachParentCtx, when set, is the caller's user/turn context for the
	// detached read: the background continuation derives from it instead of
	// the request ctx, so the read survives the scheduling deadline but still
	// aborts on user cancellation (P0-3).
	DetachParentCtx context.Context
	// OnDetachedComplete, when set, delivers the detached read's resolution
	// (nil on success). It fires from the detacher's background goroutine when
	// the read resolves, and from each successful adopter when the result is
	// adopted — so it may run more than once per logical request and receivers
	// must be idempotent (the endpoint-gate success signal is).
	OnDetachedComplete func(err error)
	// AwaitResponse means this caller is the consumer of the body. The
	// scheduling budget may release the foreground slot, but it must not
	// return a budget error: that error makes the caller cancel its context
	// and abort the read that was supposed to continue. Detach-and-return is
	// for callers that will retry and adopt the same read.
	AwaitResponse bool
	// YieldSlotOnPreempt keeps an in-flight body when a foreground request
	// takes the lane. The lease cancel hook releases the scheduler slot and
	// leaves the read up. Callers that are not the consumer must leave this
	// false: preemption still aborts a request nobody is waiting on.
	YieldSlotOnPreempt bool
	// RouteDeadlineIsHeaderOnly means an owned route deadline on ctx bounds
	// time-to-headers only. Once that deadline has fired, the body is still
	// this caller's result. A cancel of the pre-timeout parent still aborts
	// it. A context that did not record a route deadline is unchanged, so a
	// shorter host deadline still aborts the whole call.
	RouteDeadlineIsHeaderOnly bool
	// AdoptInFlightPastCancel keeps waiting for an already-detached body after
	// this caller's context ends. The late tree sets it: that goroutine is off
	// the user-visible path, and returning at its own deadline drops a response
	// the sync call already paid for. A synchronous caller must leave it false.
	// Blocking that caller past its budget delays the turn.
	AdoptInFlightPastCancel bool
}

const (
	// detachedReadMaxGrace caps how long a detached read may keep its
	// connection alive past the scheduling deadline while waiting for
	// adoption (min(2×budget, 60s, keepalive cap)).
	detachedReadMaxGrace = 60 * time.Second
	// detachedReadKeepaliveCap bounds the orphan connection lifetime so a
	// detached read can never linger past this ceiling even for huge budgets.
	detachedReadKeepaliveCap = 90 * time.Second
)

// detachedReadCompletedRetention keeps a FINISHED successful detached read
// until the late-tree retry can adopt it. That retry waits until the
// user-visible agent loop releases the foreground lane, which is capped at
// lateTreeForegroundWaitCap. A few seconds of retention expired while the
// loop was still running, and the retry then sent a second tree request for
// a body that had already arrived.
var detachedReadCompletedRetention = lateTreeForegroundWaitCap + time.Minute

// detachedReadErrorRetention keeps a failed detached read only briefly. A
// long-lived error entry makes a later fresh send fall through and chain
// another request for the same payload.
const detachedReadErrorRetention = 5 * time.Second

func detachedReadGrace(budget time.Duration) time.Duration {
	grace := 2 * budget
	if grace > detachedReadMaxGrace {
		grace = detachedReadMaxGrace
	}
	if grace > detachedReadKeepaliveCap {
		grace = detachedReadKeepaliveCap
	}
	return grace
}

// llmBudgetFiredError marks a failure produced by the caller-side scheduling
// budget (the request reached its deadline and was detached, or the caller's
// own deadline fired). It is not endpoint evidence: the endpoint failure gate
// must never treat it as a network failure (P0-2 budgetFired semantics), and
// corelib late-verdict re-runs rely on it to distinguish "slow" from "broken".
type llmBudgetFiredError struct{ err error }

func (e *llmBudgetFiredError) Error() string { return e.err.Error() }
func (e *llmBudgetFiredError) Unwrap() error { return e.err }

func isLLMBudgetFiredError(err error) bool {
	var bf *llmBudgetFiredError
	return errors.As(err, &bf)
}

// detachedSimpleLLMRead is the adoption promise for a request that hit its
// scheduling budget and kept reading in the background. Waiters (late-verdict
// re-runs, P0-1 reclassifications) block on done; resp/err are published
// before done closes.
type detachedSimpleLLMRead struct {
	done chan struct{}
	resp *llmSimpleResponse
	err  error
}

// detachedSimpleLLMReads is the functional single-flight registry: a retry
// with identical endpoint + payload adopts the in-flight detached read
// instead of double-sending (and double-billing) the same upstream request.
var detachedSimpleLLMReads sync.Map // key string -> *detachedSimpleLLMRead

// detachedSimpleLLMReadKey builds the functional single-flight key. It relies
// on fmt %#v serialization, which is stable ONLY while every message is a
// map[string]string (fmt sorts map keys deterministically). Callers must NOT
// pass message structs containing pointer fields here: pointer addresses make
// the key unstable between the original request and its retry, and adoption
// would then silently never match (degrading to the legacy double-send).
func detachedSimpleLLMReadKey(cfg corelib.MaclawLLMConfig, messages []interface{}, structured bool) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(llmEndpointPrefix(cfg)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(cfg.WireAPI))))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strings.ToLower(strings.TrimSpace(cfg.Model))))
	if structured {
		_, _ = h.Write([]byte("|structured"))
	}
	// Request-level route selectors change which provider answers, so two
	// otherwise identical payloads must never adopt each other's in-flight
	// read across a route boundary.
	if cfg.OwnerModelRoute {
		_, _ = h.Write([]byte("|owner-route"))
	}
	if group := strings.TrimSpace(cfg.ServiceGroupID); group != "" {
		_, _ = h.Write([]byte("|group=" + group))
	}
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(fmt.Sprintf("%#v", messages)))
	return fmt.Sprintf("%x", h.Sum64())
}

// attachLightweightHubHint marks classify/summary/intent helper calls so Hub
// L1 attributes them as P2 instead of falling through to body heuristics.
func attachLightweightHubHint(cfg corelib.MaclawLLMConfig, task llm.TaskType) corelib.MaclawLLMConfig {
	if !corelib.IsHubManagedLLMEndpoint(cfg.URL, cfg.Model) && !cfg.HubManaged {
		return cfg
	}
	return cfg.WithHubWorkloadHints(string(task), "", "")
}

// doSimpleLLMRequest sends a simple chat completion request (no tool calling)
// to the configured LLM, supporting both OpenAI and Anthropic protocols.
// It returns the text content of the assistant's reply.
func doSimpleLLMRequest(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration) (*llmSimpleResponse, error) {
	return doSimpleLLMRequestWithOptions(ctx, cfg, messages, client, timeout, simpleLLMRequestOptions{})
}

var (
	simpleLLMAuthRefresherMu sync.RWMutex
	simpleLLMAuthRefresher   func(ctx context.Context, cfg corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool)
)

func setSimpleLLMAuthRefresher(fn func(ctx context.Context, cfg corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool)) {
	simpleLLMAuthRefresherMu.Lock()
	simpleLLMAuthRefresher = fn
	simpleLLMAuthRefresherMu.Unlock()
}

func refreshSimpleLLMAuth(ctx context.Context, cfg corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
	simpleLLMAuthRefresherMu.RLock()
	fn := simpleLLMAuthRefresher
	simpleLLMAuthRefresherMu.RUnlock()
	if fn == nil {
		return cfg, false
	}
	return fn(ctx, cfg)
}

func doSimpleLLMRequestOnce(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration, opts simpleLLMRequestOptions) (*llmSimpleResponse, error) {
	if cfg.IsResponsesWebSocket() {
		// WS is a long-lived message stream: there is no "finish reading the
		// body" point, so detached continuation does not apply. The legacy
		// path still tears a normal call down at the scheduling budget.
		// AwaitResponse is the exception: that caller is waiting on the body,
		// so the budget only releases the slot. The late-verdict re-send
		// remains the fallback for slow WS endpoints (P0-3 exception).
		return doSimpleLLMRequestWithOptionsLegacy(ctx, cfg, messages, client, timeout, opts)
	}
	return doSimpleLLMRequestDetachable(ctx, cfg, messages, client, timeout, opts)
}

func doSimpleLLMRequestWithOptions(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration, opts simpleLLMRequestOptions) (*llmSimpleResponse, error) {
	ctx = llm.WithRequestTraceIfMissing(ctx, "simple_llm")
	resp, err := doSimpleLLMRequestOnce(ctx, cfg, messages, client, timeout, opts)
	if err == nil || ctx.Err() != nil {
		return resp, err
	}
	if llm.IsTransientTokenValidationError(err) || (isOAuthOrSSOLlmConfig(cfg) && llm.IsOAuthAuthRetryError(err)) {
		refreshCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		refreshed, rotated := refreshSimpleLLMAuth(refreshCtx, cfg)
		cancel()
		if rotated {
			return doSimpleLLMRequestOnce(ctx, refreshed, messages, client, timeout, opts)
		}
	}
	return resp, err
}

// doSimpleLLMRequestWithOptionsLegacy keeps the pre-P0-3 to-point-of-budget
// behaviour for wire variants that cannot detach (Responses-WebSocket): the
// read is torn down at the scheduling budget and the late-verdict re-send
// remains the fallback. The budget is enforced HERE, not inside the variant:
// the variant's internal timer used to surface a bare deadline-exceeded while
// the caller's ctx was still live, which observe call sites could not
// distinguish from a transport timeout — and the endpoint gate recorded it as
// a network failure and banned the endpoint (2026-08-25 incident pattern). A
// budget fire returns llmBudgetFiredError (budgetFired semantics, never
// endpoint evidence), without detached continuation. AwaitResponse does not
// detach either: it releases the slot and waits on the same read until the
// body arrives or the caller context ends.
func doSimpleLLMRequestWithOptionsLegacy(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration, opts simpleLLMRequestOptions) (*llmSimpleResponse, error) {
	lease, trace, acquireErr := acquireLLMSchedulerLease(ctx)
	if acquireErr != nil {
		return nil, acquireErr
	}
	scheduledCtx, scheduledCancel := context.WithCancel(ctx)
	armLLMLeaseCancel(lease, scheduledCancel, opts.YieldSlotOnPreempt)

	ch := make(chan simpleLLMVariantResult, 1)
	go func() {
		var r simpleLLMVariantResult
		// timeout=0: no internal variant deadline — the outer budget timer
		// below is the single authority on the scheduling budget.
		if cfg.IsResponsesAPI() || cfg.IsResponsesWebSocket() {
			r.resp, r.err = doSimpleResponsesRequest(scheduledCtx, cfg, messages, client, 0, opts)
		} else if cfg.Protocol == "anthropic" {
			r.resp, r.err = doSimpleAnthropicRequest(scheduledCtx, cfg, messages, client, 0, opts)
		} else {
			r.resp, r.err = doSimpleOpenAIRequest(scheduledCtx, cfg, messages, client, 0, opts)
		}
		ch <- r
	}()

	var budgetC <-chan time.Time
	var budgetTimer *time.Timer
	if timeout > 0 {
		budgetTimer = time.NewTimer(timeout)
		budgetC = budgetTimer.C
		defer budgetTimer.Stop()
	}

	select {
	case r := <-ch:
		scheduledCancel()
		lease.Release()
		globalLLMScheduler.ObserveResult(trace, r.err)
		return r.resp, r.err
	case <-ctx.Done():
		if opts.AwaitResponse {
			// This caller is the consumer. Cancel the read and return the
			// caller's error. A budget error would make it cancel again.
			return finishAwaitedSimpleLLMRead(ctx, ch, lease, trace, scheduledCancel, scheduledCancel, ctx.Err(), opts)
		}
		return finishLegacyBudgetFired(lease, scheduledCancel, timeout, ctx.Err())
	case <-budgetC:
		if opts.AwaitResponse {
			// Drop the foreground slot without invoking its cancel hook, so
			// the read stays up. scheduledCancel is idempotent and is the
			// only context this variant owns.
			lease.Release()
			return finishAwaitedSimpleLLMRead(ctx, ch, nil, trace, scheduledCancel, scheduledCancel, nil, opts)
		}
		return finishLegacyBudgetFired(lease, scheduledCancel, timeout, context.DeadlineExceeded)
	}
}

// armLLMLeaseCancel installs the scheduler preemption hook. A consumer that
// yields its slot keeps the body: the hook only releases the lease, and it
// does so off the scheduler lock because Release takes that lock. Every other
// caller still aborts the read so an unconsumed request cannot outlive the lane.
func armLLMLeaseCancel(lease *llmSchedulerLease, abort context.CancelFunc, yieldSlot bool) {
	if lease == nil {
		return
	}
	if !yieldSlot {
		lease.SetCancel(abort)
		return
	}
	lease.SetCancel(func() {
		go lease.Release()
	})
}

// finishLegacyBudgetFired tears the in-flight read down (this variant has no
// detached continuation) and reports the budget-fired error semantics.
func finishLegacyBudgetFired(lease *llmSchedulerLease, scheduledCancel context.CancelFunc, budget time.Duration, cause error) (*llmSimpleResponse, error) {
	if cause == nil {
		cause = context.DeadlineExceeded
	}
	scheduledCancel()
	lease.Release()
	return nil, &llmBudgetFiredError{err: fmt.Errorf("simple LLM request reached its scheduling budget after %s: %w", budget, cause)}
}

type simpleLLMVariantResult struct {
	resp *llmSimpleResponse
	err  error
}

// doSimpleLLMRequestDetachable implements the P0-3 detached read: when the
// scheduling budget fires, the connection is NOT torn down. The scheduler
// lease is released (freeing the foreground slot and dropping the scheduler
// cancel handle) and the in-flight request keeps reading in the background
// for the grace window. A retry carrying the identical endpoint + payload
// (late-verdict re-run, P0-1 reclassification) adopts the detached result
// instead of double-sending; a user cancellation still aborts the read via
// the parent context.
func doSimpleLLMRequestDetachable(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration, opts simpleLLMRequestOptions) (*llmSimpleResponse, error) {
	key := detachedSimpleLLMReadKey(cfg, messages, opts.ResponseFormat != nil)
	if existing, ok := detachedSimpleLLMReads.Load(key); ok {
		entry := existing.(*detachedSimpleLLMRead)
		log.Printf("[LLM] detached read adoption wait key=%s", key)
		if resp, err, proceed := takeDetachedSimpleLLMRead(ctx, entry, opts, key); !proceed {
			return resp, err
		}
	}
	return doSimpleLLMRequestForeground(ctx, cfg, messages, client, timeout, opts, key)
}

// takeDetachedSimpleLLMRead waits for a detached entry. proceed is false when
// this caller must return resp/err as-is: the body was adopted, the caller
// context ended, or the context is already dead so a fresh send cannot start.
// proceed is true only when the entry failed and ctx is still live, which is
// the fresh-request rescue.
func takeDetachedSimpleLLMRead(ctx context.Context, entry *detachedSimpleLLMRead, opts simpleLLMRequestOptions, key string) (resp *llmSimpleResponse, err error, proceed bool) {
	resp, err, ready := waitDetachedSimpleLLMRead(ctx, entry, opts.AdoptInFlightPastCancel)
	if !ready {
		return nil, err, false
	}
	if err == nil && resp != nil {
		log.Printf("[LLM] detached read adopted key=%s", key)
		// Adoption is a success observe of the same endpoint and payload:
		// deliver the positive health signal for this category too, not just
		// the detacher's own resolution.
		if opts.OnDetachedComplete != nil {
			opts.OnDetachedComplete(nil)
		}
		return resp, nil, false
	}
	if ctx.Err() != nil {
		// The caller budget already ended while this entry was in flight.
		// Falling through would run doSimpleLLMRequestForeground on a dead
		// context: acquire fails, or a race detaches a second unread body.
		log.Printf("[LLM] detached read resolved with error after caller budget; not re-sending key=%s err=%v", key, err)
		if err != nil {
			return nil, err, false
		}
		return nil, ctx.Err(), false
	}
	log.Printf("[LLM] detached read resolved with error; falling through to a fresh request key=%s err=%v", key, err)
	return nil, nil, true
}

// waitDetachedSimpleLLMRead blocks until entry resolves. ready is false when
// ctx ended first and this caller must not outlive it. A late-tree adopter
// passes pastCancel so the wait continues until the detached grace window
// closes entry.done. That wait does not hold a scheduler lease.
func waitDetachedSimpleLLMRead(ctx context.Context, entry *detachedSimpleLLMRead, pastCancel bool) (resp *llmSimpleResponse, err error, ready bool) {
	select {
	case <-entry.done:
		return entry.resp, entry.err, true
	case <-ctx.Done():
		if !pastCancel {
			return nil, ctx.Err(), false
		}
		<-entry.done
		return entry.resp, entry.err, true
	}
}

// doSimpleLLMRequestForeground is the shared send tail: acquire the scheduler
// lease, run the protocol variant, enforce the budget, and detach at the
// deadline. Both the first attempt and fresh-request fall-throughs (after a
// failed adoption wait) run through here, so the lease/context lifecycle has
// exactly one owner.
func doSimpleLLMRequestForeground(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration, opts simpleLLMRequestOptions, key string) (*llmSimpleResponse, error) {
	lease, trace, acquireErr := acquireLLMSchedulerLease(ctx)
	if acquireErr != nil {
		return nil, acquireErr
	}
	// detachedCtx derives from the caller's user/turn context (or the request
	// ctx when none was supplied), NEVER from an internal budget ctx: it must
	// outlive the scheduling deadline yet still die on user cancellation.
	detachParent := opts.DetachParentCtx
	if detachParent == nil {
		detachParent = ctx
	}
	detachedCtx, detachCancel := context.WithCancel(detachParent)
	scheduledCtx, scheduledCancel := context.WithCancel(detachedCtx)
	armLLMLeaseCancel(lease, scheduledCancel, opts.YieldSlotOnPreempt)

	ch := make(chan simpleLLMVariantResult, 1)
	go func() {
		var r simpleLLMVariantResult
		switch {
		case cfg.IsResponsesAPI():
			// timeout=0: the variant must not install its own deadline — the
			// transport context has to stay alive past the budget for the
			// detached read. The helper enforces the budget below.
			r.resp, r.err = doSimpleResponsesRequest(scheduledCtx, cfg, messages, client, 0, opts)
		case cfg.Protocol == "anthropic":
			r.resp, r.err = doSimpleAnthropicRequest(scheduledCtx, cfg, messages, client, 0, opts)
		default:
			r.resp, r.err = doSimpleOpenAIRequest(scheduledCtx, cfg, messages, client, 0, opts)
		}
		ch <- r
	}()

	var budgetC <-chan time.Time
	var budgetTimer *time.Timer
	if timeout > 0 {
		budgetTimer = time.NewTimer(timeout)
		budgetC = budgetTimer.C
		defer budgetTimer.Stop()
	}

	select {
	case r := <-ch:
		// Completed within the budget: ordinary success/error path.
		scheduledCancel()
		detachCancel()
		lease.Release()
		globalLLMScheduler.ObserveResult(trace, r.err)
		return r.resp, r.err
	case <-ctx.Done():
		if opts.AwaitResponse {
			return finishAwaitedSimpleLLMRead(ctx, ch, lease, trace, scheduledCancel, detachCancel, ctx.Err(), opts)
		}
		if opts.DetachParentCtx == nil && errors.Is(ctx.Err(), context.Canceled) {
			// The caller cancelled the request directly with no separate
			// detach parent to keep reading under: tear down instead of
			// logging a bogus scheduling-budget detach.
			scheduledCancel()
			detachCancel()
			lease.Release()
			return nil, ctx.Err()
		}
		return beginDetachedSimpleLLMRead(ctx, cfg, messages, client, key, ch, lease, trace, scheduledCancel, detachCancel, timeout, ctx.Err(), opts)
	case <-budgetC:
		if opts.AwaitResponse {
			lease.Release()
			return finishAwaitedSimpleLLMRead(ctx, ch, nil, trace, scheduledCancel, detachCancel, nil, opts)
		}
		return beginDetachedSimpleLLMRead(ctx, cfg, messages, client, key, ch, lease, trace, scheduledCancel, detachCancel, timeout, context.DeadlineExceeded, opts)
	}
}

// finishAwaitedSimpleLLMRead waits for the in-flight body. A nil cause means
// the scheduling budget already released the slot and the read must continue.
// A non-nil cause is the caller's context ending: cancel the read and return
// that error instead of detaching it. An owned route deadline is not that
// cause when the caller said the deadline is only time-to-headers.
func finishAwaitedSimpleLLMRead(ctx context.Context, ch <-chan simpleLLMVariantResult, lease *llmSchedulerLease, trace llm.RequestTrace, scheduledCancel, detachCancel context.CancelFunc, cause error, opts simpleLLMRequestOptions) (*llmSimpleResponse, error) {
	if cause != nil {
		if keepBodyPastOwnedRouteDeadline(opts, ctx) {
			if lease != nil {
				lease.Release()
			}
			return waitSimpleLLMBodyPastRouteDeadline(ctx, ch, trace, scheduledCancel, detachCancel)
		}
		scheduledCancel()
		detachCancel()
		if lease != nil {
			lease.Release()
		}
		return nil, cause
	}
	select {
	case r := <-ch:
		scheduledCancel()
		detachCancel()
		if lease != nil {
			lease.Release()
		}
		globalLLMScheduler.ObserveResult(trace, r.err)
		return r.resp, r.err
	case <-ctx.Done():
		if keepBodyPastOwnedRouteDeadline(opts, ctx) {
			return waitSimpleLLMBodyPastRouteDeadline(ctx, ch, trace, scheduledCancel, detachCancel)
		}
		scheduledCancel()
		detachCancel()
		return nil, ctx.Err()
	}
}

func keepBodyPastOwnedRouteDeadline(opts simpleLLMRequestOptions, ctx context.Context) bool {
	return opts.AwaitResponse && opts.RouteDeadlineIsHeaderOnly && llm.OwnedRouteDeadlineReleased(ctx)
}

// waitSimpleLLMBodyPastRouteDeadline keeps reading after the route timer.
// The pre-timeout parent still aborts the body. The route context itself is
// already done, so it is not a stop signal.
func waitSimpleLLMBodyPastRouteDeadline(ctx context.Context, ch <-chan simpleLLMVariantResult, trace llm.RequestTrace, scheduledCancel, detachCancel context.CancelFunc) (*llmSimpleResponse, error) {
	var stopC <-chan struct{}
	var stopErr error
	if stop := routeStreamStop(ctx); stop != nil {
		stopC = stop.Done()
		stopErr = stop.Err()
	}
	select {
	case r := <-ch:
		scheduledCancel()
		detachCancel()
		globalLLMScheduler.ObserveResult(trace, r.err)
		return r.resp, r.err
	case <-stopC:
		scheduledCancel()
		detachCancel()
		if stopErr == nil {
			stop := routeStreamStop(ctx)
			if stop != nil {
				stopErr = stop.Err()
			}
		}
		if stopErr == nil {
			stopErr = context.Canceled
		}
		return nil, stopErr
	}
}

// routeStreamStop is the cancel parent when it can still report a stop.
// The route context is already DeadlineExceeded here, and a parent that is
// that same deadline cannot report a later stop.
func routeStreamStop(ctx context.Context) context.Context {
	parent := llm.RouteStreamCancelParent(ctx)
	if parent == nil || parent == ctx {
		return nil
	}
	if parent.Err() == nil {
		return parent
	}
	if llm.OwnedRouteDeadlineReleased(parent) {
		return nil
	}
	return parent
}

// beginDetachedSimpleLLMRead switches an in-flight request to background
// continuation: the caller is handed a budget-fired error while the request
// keeps reading. The scheduler lease is released first — the detached read
// must not occupy a foreground slot or stay killable by scheduler preemption.
// The read resolves into the shared registry so a duplicate retry adopts it
// (upstream request count stays 1); the grace window bounds how long the
// orphan connection may live.
func beginDetachedSimpleLLMRead(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, key string, ch chan simpleLLMVariantResult, lease *llmSchedulerLease, trace llm.RequestTrace, scheduledCancel, detachCancel context.CancelFunc, budget time.Duration, cause error, opts simpleLLMRequestOptions) (*llmSimpleResponse, error) {
	if cause == nil {
		cause = context.DeadlineExceeded
	}
	grace := detachedReadGrace(budget)
	entry := &detachedSimpleLLMRead{done: make(chan struct{})}
	actual, loaded := detachedSimpleLLMReads.LoadOrStore(key, entry)
	if loaded {
		// A concurrent identical request detached first and owns the registry
		// slot. We lost the race: our duplicate read will never be consumed,
		// so tear it down immediately and free the scheduler slot instead of
		// holding a foreground slot for the whole wait. Then wait on the
		// existing promise with OUR OWN ctx as the bound — its grace window
		// started at the other request's detach time and may far outlive our
		// budget, so a synchronous caller must never block past its own
		// cancellation. AdoptInFlightPastCancel is the late-tree exception.
		existing := actual.(*detachedSimpleLLMRead)
		scheduledCancel()
		detachCancel()
		lease.Release()
		log.Printf("[LLM] detached read: concurrent duplicate detached first; waiting on existing entry key=%s", key)
		if resp, err, proceed := takeDetachedSimpleLLMRead(ctx, existing, opts, key); !proceed {
			return resp, err
		}
		return doSimpleLLMRequestForeground(ctx, cfg, messages, client, budget, opts, key)
	}
	lease.Release()
	log.Printf("[LLM] detached read: scheduling budget fired; continuing in background key=%s grace=%s", key, grace)

	go func() {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		var r simpleLLMVariantResult
		select {
		case r = <-ch:
		case <-timer.C:
			// Grace expired with no adoption window left: abort the orphan
			// read and resolve waiters with an error so they fall through
			// to a fresh request (the legacy late-verdict re-send path).
			detachCancel()
			r = simpleLLMVariantResult{err: &llmBudgetFiredError{err: fmt.Errorf("detached read grace window %s expired: %w", grace, context.DeadlineExceeded)}}
		}
		entry.resp, entry.err = r.resp, r.err
		globalLLMScheduler.ObserveResult(trace, r.err)
		if opts.OnDetachedComplete != nil {
			opts.OnDetachedComplete(r.err)
		}
		// Publish the result before removing the registry entry so a lookup
		// that raced the removal still adopts instead of double-sending.
		// CompareAndDelete guards against deleting a NEWER live entry that a
		// concurrent same-key request registered after us. A success stays
		// for the late-tree gate. A failure is dropped on the short timer.
		close(entry.done)
		scheduledCancel()
		detachCancel()
		retain := detachedReadCompletedRetention
		if r.err != nil || r.resp == nil {
			retain = detachedReadErrorRetention
		}
		time.AfterFunc(retain, func() {
			detachedSimpleLLMReads.CompareAndDelete(key, entry)
		})
	}()

	return nil, &llmBudgetFiredError{err: fmt.Errorf("simple LLM request reached its scheduling budget after %s and was detached: %w", budget, cause)}
}

func doSimpleOpenAIRequest(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration, requestOpts ...simpleLLMRequestOptions) (*llmSimpleResponse, error) {
	if workbuddy.Matches(cfg) {
		client = workbuddy.WrapClient(client)
	}
	if trae.Matches(cfg.ProviderName, cfg.URL) {
		client = trae.WrapClient(client)
	}
	if devecocode.Matches(cfg.ProviderName, cfg.URL) {
		client = devecocode.WrapClient(client)
	}
	if lobsterai.Matches(cfg.ProviderName, cfg.URL) {
		client = lobsterai.WrapClient(client)
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	opts := simpleLLMRequestOptions{}
	if len(requestOpts) > 0 {
		opts = requestOpts[0]
	}
	if cfg.IsGoogleInteractionsProtocol() {
		parsed, err := llm.DoGoogleInteractionsRequest(ctx, cfg, messages, client, llm.OpenAIChatRequestOptions{Stream: false})
		if err != nil {
			var httpErr *llm.HTTPStatusError
			if errors.As(err, &httpErr) && httpErr != nil && len(httpErr.Body) > 0 {
				body := strings.TrimSpace(string(httpErr.Body))
				if len(body) > 512 {
					body = body[:512]
				}
				return nil, fmt.Errorf("%w %s", err, body)
			}
			return nil, err
		}
		if parsed == nil || len(parsed.Choices) == 0 {
			return nil, fmt.Errorf("no response from model")
		}
		msg := parsed.Choices[0].Message
		return finishSimpleLLMTextUsage(msg.Content, msg.ReasoningContent, parsed.Choices[0].FinishReason, parsed.Usage), nil
	}
	if cfg.IsGoogleProtocol() {
		parsed, err := llm.DoGoogleRequestWithOptions(ctx, cfg, messages, client, llm.GoogleGenerateRequestOptions{
			ResponseFormat: opts.ResponseFormat,
		})
		if err != nil {
			var httpErr *llm.HTTPStatusError
			if errors.As(err, &httpErr) && httpErr != nil && len(httpErr.Body) > 0 {
				body := strings.TrimSpace(string(httpErr.Body))
				if len(body) > 512 {
					body = body[:512]
				}
				return nil, fmt.Errorf("%w %s", err, body)
			}
			return nil, err
		}
		if parsed == nil || len(parsed.Choices) == 0 {
			return nil, fmt.Errorf("no response from model")
		}
		msg := parsed.Choices[0].Message
		return finishSimpleLLMTextUsage(msg.Content, msg.ReasoningContent, parsed.Choices[0].FinishReason, parsed.Usage), nil
	}
	// Preserve the mature simple-request path for ordinary callers.  Only the
	// control-plane caller below opts into a response contract, so this change
	// cannot silently alter compatibility retries for summaries, OCR, etc.
	if opts.ResponseFormat == nil {
		parsed, err := llm.DoOpenAIRequest(ctx, cfg, messages, nil, client)
		if err != nil {
			var httpErr *llm.HTTPStatusError
			if errors.As(err, &httpErr) && httpErr != nil && len(httpErr.Body) > 0 {
				body := strings.TrimSpace(string(httpErr.Body))
				if len(body) > 512 {
					body = body[:512]
				}
				return nil, fmt.Errorf("%w %s", err, body)
			}
			msg := err.Error()
			if strings.HasPrefix(msg, "HTTP 500:") {
				endpoint, data, buildErr := llm.BuildOpenAIChatRequestData(cfg, messages, llm.OpenAIChatRequestOptions{Stream: false})
				if buildErr != nil {
					return nil, err
				}
				_ = endpoint
				return nil, dumpLLMContext(http.StatusInternalServerError, "llm request failed", data, "")
			}
			return nil, err
		}
		if len(parsed.Choices) == 0 {
			return nil, fmt.Errorf("no response from model")
		}
		msg := parsed.Choices[0].Message
		return finishSimpleLLMTextUsage(msg.Content, msg.ReasoningContent, parsed.Choices[0].FinishReason, parsed.Usage), nil
	}

	req, data, endpoint, err := llm.NewOpenAIChatRequest(ctx, cfg, messages, llm.OpenAIChatRequestOptions{
		Stream:                 false,
		ResponseFormat:         opts.ResponseFormat,
		PreserveResponseFormat: opts.PreserveResponseFormat,
	})
	if err != nil {
		return nil, err
	}
	if parsed, _, _, ferr, handled := llm.TryOpenCodeFreeClient(ctx, cfg, data, client, nil); handled {
		if ferr != nil {
			return nil, ferr
		}
		if parsed == nil || len(parsed.Choices) == 0 {
			return nil, fmt.Errorf("no response from model")
		}
		msg := parsed.Choices[0].Message
		return finishSimpleLLMTextUsage(msg.Content, msg.ReasoningContent, parsed.Choices[0].FinishReason, parsed.Usage), nil
	}
	traceFields := llm.RequestTraceLogFields(req.Context())
	upstreamModel := cfg.UpstreamModel()
	log.Printf("[LLM] POST %s model=%s configured_model=%s protocol=%s simple=true structured=%t %s", endpoint, upstreamModel, cfg.Model, cfg.Protocol, opts.ResponseFormat != nil, traceFields)
	startedAt := time.Now()
	if client == nil {
		client = llm.SharedHTTPClient
	}
	if qoder.Matches(cfg) {
		// This branch posts the JSON body itself, so it never reaches the SDK
		// wrap. An unsigned POST to the OpenAI front is a 401, and the
		// classifier then never runs.
		client = qoder.WrapClientForConfig(client, cfg)
	}
	httpResp, err := llm.DoWithGzipFallback(client, req, data)
	if err != nil {
		log.Printf("[LLM] done %s model=%s configured_model=%s protocol=%s simple=true structured=%t status=error elapsed=%s err=%v %s", endpoint, upstreamModel, cfg.Model, cfg.Protocol, opts.ResponseFormat != nil, time.Since(startedAt).Round(time.Millisecond), err, traceFields)
		return nil, fmt.Errorf("[%s] %w", endpoint, err)
	}
	defer httpResp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(httpResp.Body, 256*1024))
	if readErr != nil {
		return nil, readErr
	}
	log.Printf("[LLM] done %s model=%s configured_model=%s protocol=%s simple=true structured=%t status=%d elapsed=%s body_len=%d %s", endpoint, upstreamModel, cfg.Model, cfg.Protocol, opts.ResponseFormat != nil, httpResp.StatusCode, time.Since(startedAt).Round(time.Millisecond), len(body), traceFields)
	if httpResp.StatusCode != http.StatusOK {
		if httpResp.StatusCode == http.StatusInternalServerError {
			return nil, dumpLLMContext(httpResp.StatusCode, "llm request failed", data, "")
		}
		httpErr := &llm.HTTPStatusError{StatusCode: httpResp.StatusCode, Body: append([]byte(nil), body...)}
		if next, ok := llm.ConfigAfterThinkingRejection(cfg, httpErr); ok {
			return doSimpleOpenAIRequest(ctx, next, messages, client, timeout, requestOpts...)
		}
		return nil, httpErr
	}
	parsed, err := llm.ParseNonStreamOpenAIResponseBody(body)
	if err != nil {
		return nil, err
	}
	if len(parsed.Choices) == 0 {
		return nil, fmt.Errorf("no response from model")
	}
	msg := parsed.Choices[0].Message
	return finishSimpleLLMTextUsage(msg.Content, msg.ReasoningContent, parsed.Choices[0].FinishReason, parsed.Usage), nil
}

func doSimpleResponsesRequest(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration, requestOpts ...simpleLLMRequestOptions) (*llmSimpleResponse, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	opts := simpleLLMRequestOptions{}
	if len(requestOpts) > 0 {
		opts = requestOpts[0]
	}
	if client == nil {
		client = llm.SharedHTTPClient
	}

	if corelib.OpenCodeUsesResponsesAPI(cfg.URL, cfg.Model) {
		streamed, streamErr := llm.DoResponsesAPIRequestStream(ctx, cfg, messages, nil, client, nil, nil)
		if next, ok := llm.ConfigAfterThinkingRejection(cfg, streamErr); ok {
			streamed, streamErr = llm.DoResponsesAPIRequestStream(ctx, next, messages, nil, client, nil, nil)
		}
		if streamErr != nil {
			return nil, streamErr
		}
		if streamed == nil || len(streamed.Choices) == 0 {
			return nil, fmt.Errorf("no response from model")
		}
		msg := streamed.Choices[0].Message
		return finishSimpleLLMTextUsage(msg.Content, msg.ReasoningContent, streamed.Choices[0].FinishReason, streamed.Usage), nil
	}
	// The chat client's ResponseHeaderTimeout is time-to-first-byte, not the
	// length of a reasoning completion. A non-streaming body holds those
	// headers until the model finishes, so a script that takes longer than
	// that timeout is canceled with zero bytes. Streaming lets headers and
	// tokens arrive first; after SSE headers the body is bounded by the idle
	// timeout. A provider that answers stream=true with application/json is
	// still parsed as one response.
	requestBody := map[string]interface{}(nil)
	if opts.ResponseFormat != nil {
		requestBody = map[string]interface{}{"response_format": opts.ResponseFormat}
	}
	streamOpts := llm.ResponsesAPIRequestOptions{
		Stream:                 true,
		ExtraBody:              requestBody,
		PreserveResponseFormat: opts.PreserveResponseFormat,
	}
	endpoint := llm.BuildResponsesEndpoint(cfg.URL)
	traceFields := llm.RequestTraceLogFields(ctx)
	upstreamModel := cfg.UpstreamModel()
	log.Printf("[LLM] POST %s model=%s configured_model=%s wire_api=responses simple=true %s", endpoint, upstreamModel, cfg.Model, traceFields)

	startedAt := time.Now()
	parsed, streamErr := llm.DoResponsesAPIRequestStreamWithOptions(ctx, cfg, messages, nil, client, nil, nil, streamOpts)
	if streamErr != nil {
		var httpErr *llm.HTTPStatusError
		if errors.As(streamErr, &httpErr) && httpErr != nil {
			log.Printf("[LLM] done %s model=%s configured_model=%s wire_api=responses simple=true status=%d elapsed=%s body_len=%d %s", endpoint, upstreamModel, cfg.Model, httpErr.StatusCode, time.Since(startedAt).Round(time.Millisecond), len(httpErr.Body), traceFields)
			if httpErr.StatusCode == http.StatusInternalServerError {
				_, requestBytes, buildErr := llm.BuildResponsesAPIRequestData(cfg, messages, streamOpts)
				if buildErr != nil {
					requestBytes = nil
				}
				return nil, dumpLLMContext(httpErr.StatusCode, classifyResponsesAPIHTTPError(httpErr.StatusCode, httpErr.Body, endpoint, upstreamModel, cfg.ProviderName), requestBytes, "")
			}
			if next, ok := llm.ConfigAfterThinkingRejection(cfg, httpErr); ok {
				return doSimpleResponsesRequest(ctx, next, messages, client, timeout, requestOpts...)
			}
			return nil, &llmSimpleHTTPError{
				status: httpErr.StatusCode,
				msg:    classifyResponsesAPIHTTPError(httpErr.StatusCode, httpErr.Body, endpoint, upstreamModel, cfg.ProviderName),
			}
		}
		log.Printf("[LLM] done %s model=%s configured_model=%s wire_api=responses simple=true status=error elapsed=%s err=%v %s", endpoint, upstreamModel, cfg.Model, time.Since(startedAt).Round(time.Millisecond), streamErr, traceFields)
		return nil, fmt.Errorf("[%s] %w", endpoint, streamErr)
	}
	log.Printf("[LLM] done %s model=%s configured_model=%s wire_api=responses simple=true status=%d elapsed=%s parse_err=%v %s", endpoint, upstreamModel, cfg.Model, http.StatusOK, time.Since(startedAt).Round(time.Millisecond), nil, traceFields)
	if parsed == nil || len(parsed.Choices) == 0 {
		return nil, fmt.Errorf("no response from model")
	}
	msg := parsed.Choices[0].Message
	if msg.Content == "" && msg.ReasoningContent == "" {
		return nil, fmt.Errorf("no text response from model")
	}
	return finishSimpleLLMTextUsage(msg.Content, msg.ReasoningContent, parsed.Choices[0].FinishReason, parsed.Usage), nil
}

func doSimpleAnthropicRequest(ctx context.Context, cfg corelib.MaclawLLMConfig, messages []interface{}, client *http.Client, timeout time.Duration, requestOpts ...simpleLLMRequestOptions) (*llmSimpleResponse, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if len(requestOpts) > 0 && requestOpts[0].ResponseFormat != nil {
		// Anthropic's Messages API has no response_format analogue.  The tree
		// parser remains the validator and reports a protocol failure if prose
		// is returned; this branch is intentionally not a lexical fallback.
		log.Printf("[LLM] structured simple request uses Anthropic prompt contract only")
	}

	traceFields := llm.RequestTraceLogFields(ctx)
	upstreamModel := cfg.UpstreamModel()
	endpoint := corelib.AnthropicMessagesEndpoint(cfg.URL)
	log.Printf("[LLM] POST %s model=%s configured_model=%s protocol=anthropic simple=true sdk=anthropic-sdk-go %s", endpoint, upstreamModel, cfg.Model, traceFields)
	startedAt := time.Now()
	resp, err := llm.DoAnthropicRequest(ctx, cfg, messages, nil, client)
	if err != nil {
		log.Printf("[LLM] done %s model=%s configured_model=%s protocol=anthropic simple=true status=error elapsed=%s err=%v %s", endpoint, upstreamModel, cfg.Model, time.Since(startedAt).Round(time.Millisecond), err, traceFields)
		return nil, err
	}
	log.Printf("[LLM] done %s model=%s configured_model=%s protocol=anthropic simple=true status=200 elapsed=%s %s", endpoint, upstreamModel, cfg.Model, time.Since(startedAt).Round(time.Millisecond), traceFields)
	if resp == nil || len(resp.Choices) == 0 {
		return nil, fmt.Errorf("no response from model")
	}
	msg := resp.Choices[0].Message
	if msg.Content == "" && msg.ReasoningContent == "" {
		return nil, fmt.Errorf("no text response from model")
	}
	return finishSimpleLLMTextUsage(msg.Content, msg.ReasoningContent, resp.Choices[0].FinishReason, resp.Usage), nil
}
