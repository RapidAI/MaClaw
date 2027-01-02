package agent

// loop.go defines the shared agent loop that both GUI and TUI use.
// The loop is parameterized by callback interfaces so it doesn't depend
// on any gui/ types directly.
//
// This is the mechanism that eliminates the duplicated RunAgentLoop in TUI.
// GUI and TUI each provide their own implementations of the callbacks,
// but the loop logic (LLM call → tool execution → repeat) is written once.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/bm25"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/llm/moa"
	"github.com/RapidAI/CodeClaw/corelib/permission"
	"github.com/RapidAI/CodeClaw/corelib/textutil"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
	"github.com/RapidAI/CodeClaw/corelib/toolresult"

	regexpSyntax "regexp/syntax"
)

// NoProgressStopText is the sentence a turn that made no measurable progress
// ends with. A receipt that already says what was not finished must not
// repeat it, so the sentence lives in one place: the loop ends a stuck turn
// with it, and the desktop receipt drops it when it writes its own result.
const NoProgressStopText = "多次尝试均未取得进展，已停止执行。请换一种方式描述任务，或稍后再试。"

// TurnRouter is an optional LoopCallbacks extension for per-turn model routing.
// When implemented, RunLoop calls RouteTurn once at loop start and uses the
// returned config for all LLM rounds in that loop.
type TurnRouter interface {
	// RouteTurn returns a (possibly overridden) LLM config and a RouteDecision.
	// applied=false means keep GetLLMConfig() / default primary routing.
	RouteTurn(userText string) (cfg corelib.MaclawLLMConfig, decision RouteDecision, applied bool)
}

// UsageTrackerProvider is an optional LoopCallbacks extension that closes the
// routing quality loop: after each genuine tool execution, RunLoop feeds the
// tool name, the BM25-tokenized user text, and the outcome class into the
// returned tracker so future Router scoring can learn from real results.
// Hosts without a tracker simply do not implement this interface (or return
// nil); the loop treats a nil tracker as a no-op and is otherwise unaffected.
type UsageTrackerProvider interface {
	UsageTracker() *tool.UsageTracker
}

// LoopCallbacks defines the capabilities the agent loop needs from its host.
// GUI provides a full implementation; TUI provides a simpler one.
type LoopCallbacks interface {
	// GetLLMConfig returns the current LLM configuration.
	GetLLMConfig() corelib.MaclawLLMConfig

	// GetMaxIterations returns the maximum number of loop iterations.
	// Implementations MUST use config.EffectiveMaxIterations(configuredValue)
	// to ensure consistent behavior across all hosts. Example:
	//
	//   func (c *myCallbacks) GetMaxIterations() int {
	//       return config.EffectiveMaxIterations(c.cfg.MaclawAgentMaxIterations)
	//   }
	//
	// This ensures the same default (300), minimum (30), and maximum (300)
	// are applied everywhere.
	GetMaxIterations() int

	// BuildSystemPrompt constructs the system prompt for the LLM.
	BuildSystemPrompt(userText string, isFirstTurn bool) string

	// BuildTools returns the tool definitions to send to the LLM.
	BuildTools(userText string) []map[string]interface{}

	// ExecuteTool executes a tool call and returns the result string.
	ExecuteTool(name, argsJSON string) string

	// OnToken is called with each streaming text delta (may be nil).
	OnToken(delta string)

	// OnProgress is called with progress updates (may be nil).
	OnProgress(text string)

	// OnToolCall is called before a tool is executed (for UI updates).
	OnToolCall(name string)

	// OnToolResult is called after a tool is executed (for UI updates).
	OnToolResult(name string)

	// ShouldStop returns true if the loop should be terminated early.
	ShouldStop() bool
}

// IterationBudgetExtender keeps the same conversation when the iteration
// counter runs out. The returned count is added to this loop. A new user
// message is a different turn and drops the tool transcript.
type IterationBudgetExtender interface {
	ExtendIterationBudget(usedIterations, toolCalls int) int
}

// IterationExtensionGuidanceSource lets a host attach a one-shot user-lane
// note to the wave it just granted. The note lands as the last message
// before the next model call, so the model reads the directive while it
// still has the fresh budget to act on it. Returning "" adds nothing.
type IterationExtensionGuidanceSource interface {
	IterationExtensionGuidance() string
}

// IterationRefusalReportSource lets a host respond when ExtendIterationBudget
// refuses to grant another wave. A non-empty prompt triggers one final
// tool-less LLM call so the model outputs verified facts and blockers instead
// of exiting with empty text. A non-empty errText replaces the generic
// "max iterations reached" error so the UI and continuation logic see the real
// refusal cause (for example a mutation-stall pause).
type IterationRefusalReportSource interface {
	IterationRefusalReport(usedIterations, toolCalls int) (prompt, errText string)
}

// TurnIterationCeilingSource lets a host replace this turn's iteration
// ceiling. The value is the ceiling itself, not another wave to add.
// iteration is how many rounds this loop has already started. ok is false
// when this turn has no explicit ceiling.
type TurnIterationCeilingSource interface {
	TurnIterationCeiling(iteration int) (ceiling int, ok bool)
}

// VerificationProbeRoundHost is an opt-in host interface for commitment
// verification probes. Before accepting the first final answer, the loop asks
// the host whether direct measurement is still missing. A non-empty prompt is
// injected as one host-authored user message; the model's next no-tool reply
// is handed back to the host for constrained probe execution, while the
// original final answer remains the user-visible result. Hosts that do not
// implement this interface see no behavioral change.
type VerificationProbeRoundHost interface {
	VerificationProbePrompt() string
	ExecuteVerificationProbeResponse(responseText string, responseHasToolCalls bool)
}

// applyTurnIterationCeiling installs an explicit host ceiling. stop is true
// when this iteration must not start. A ceiling of 0 means that for the
// iteration being asked. A positive ceiling is the first iteration that
// must not start, so the loop has already run past it when iteration is
// greater. ok false, or a negative ceiling, leaves the loop limit alone.
func applyTurnIterationCeiling(cb LoopCallbacks, iteration, maxIter int) (int, bool) {
	src, ok := cb.(TurnIterationCeilingSource)
	if !ok || src == nil {
		return maxIter, false
	}
	n, apply := src.TurnIterationCeiling(iteration)
	if !apply || n < 0 {
		return maxIter, false
	}
	if n == 0 || iteration > n {
		return n, true
	}
	return n, false
}

// extendSameConversationBudget asks the host for more iterations of this
// loop. A stop, a turn that never called a tool, and a grant above the
// per-wave ceiling are refused.
func extendSameConversationBudget(cb LoopCallbacks, used, toolCalls int) int {
	if cb == nil || cb.ShouldStop() || toolCalls <= 0 {
		return 0
	}
	ext, ok := cb.(IterationBudgetExtender)
	if !ok {
		return 0
	}
	extra := ext.ExtendIterationBudget(used, toolCalls)
	if extra <= 0 {
		return 0
	}
	if extra > config.MaxAgentIterationsCap {
		extra = config.MaxAgentIterationsCap
	}
	log.Printf("[agent-loop] same conversation continues with %d more iterations (used %d, tools %d)", extra, used, toolCalls)
	return extra
}

// LLMAuthRefresh is an optional host hook. When a token-validation 401/403 is
// retried, the loop can pick up a rotated OAuth access token. The bool is true
// only when the access token actually changed.
type LLMAuthRefresh interface {
	RefreshLLMAuth(ctx context.Context) (corelib.MaclawLLMConfig, bool)
}

// LLMProviderFailover lets a host switch the turn to another configured
// provider when the current endpoint cannot serve it: HTTP 429, a gateway
// 5xx, or a transport failure such as a dial timeout / reset. Without this a
// background role pinned to an unreachable service keeps backing off against
// the same dead endpoint while a healthy configured model sits unused. The
// host owns cooldowns and ordering; ok=false means no other provider is
// available right now.
type LLMProviderFailover interface {
	FailoverLLMProvider(ctx context.Context, current corelib.MaclawLLMConfig, err error) (corelib.MaclawLLMConfig, bool)
}

// LLMSelectionRefresh lets a host replace the model before the next LLM
// request in a running loop (as well as while waiting to retry an unavailable
// service). The currently in-flight request finishes untouched; when the saved
// selection changes, the new model takes effect from the next outbound request.
// ok is false when current is still the selection to keep.
type LLMSelectionRefresh interface {
	RefreshLLMSelection(current corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool)
}

// LLMRetryWindowSource is an optional host hook bounding how long one LLM
// call may spend retrying a transient failure. The window measures from
// the first failure of the episode; a short outage still rides the
// exponential schedule inside it, and a genuinely changed model selection
// still gets its one attempt after the window stops the wait. Zero keeps
// the generic attempt budget.
type LLMRetryWindowSource interface {
	LLMRetryWindow() time.Duration
}

// llmErrStatus returns the HTTP status carried by an LLM error, or 0.
func llmErrStatus(err error) int {
	var sc interface{ HTTPStatusCode() int }
	if errors.As(err, &sc) {
		return sc.HTTPStatusCode()
	}
	return 0
}

func isOAuthOrSSOAuthType(authType string) bool {
	switch strings.ToLower(strings.TrimSpace(authType)) {
	case "oauth", "oauth2", "sso":
		return true
	default:
		return false
	}
}

func applyRefreshedLLMAuth(dst, src corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	return dst.WithRefreshedAuth(src)
}

// LLMSelectionChanged reports a different model endpoint. A new access token
// or a larger context budget is not a person switching models.
func LLMSelectionChanged(current, next corelib.MaclawLLMConfig) bool {
	if strings.TrimSpace(next.URL) == "" || strings.TrimSpace(next.Model) == "" {
		return false
	}
	return strings.TrimSpace(current.Model) != strings.TrimSpace(next.Model) ||
		strings.TrimRight(strings.TrimSpace(current.URL), "/") != strings.TrimRight(strings.TrimSpace(next.URL), "/") ||
		strings.TrimSpace(current.ProviderName) != strings.TrimSpace(next.ProviderName) ||
		strings.TrimSpace(current.ProviderID) != strings.TrimSpace(next.ProviderID)
}

func refreshedLLMSelection(cb LoopCallbacks, current corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
	refresher, ok := cb.(LLMSelectionRefresh)
	if !ok {
		return corelib.MaclawLLMConfig{}, false
	}
	next, changed := refresher.RefreshLLMSelection(current)
	if !changed || !LLMSelectionChanged(current, next) {
		return corelib.MaclawLLMConfig{}, false
	}
	return next, true
}

func adoptRefreshedLLMSelection(cb LoopCallbacks, cfg, agg *corelib.MaclawLLMConfig) bool {
	next, ok := refreshedLLMSelection(cb, *cfg)
	if !ok {
		return false
	}
	log.Printf("[agent-loop] model selection changed during retry from %q to %q", cfg.Model, next.Model)
	*cfg = next
	*agg = next
	return true
}

// rememberLLMSwitch records a route change the retry is about to send.
// A failover or a settings refresh that does not change the endpoint is
// not recorded, so the status row cannot claim a switch that did not happen.
func rememberLLMSwitch(from, to corelib.MaclawLLMConfig, saved *corelib.MaclawLLMConfig, have *bool) {
	if !LLMSelectionChanged(from, to) {
		return
	}
	*saved = from
	*have = true
}

type ToolExecutionOutcome string

const (
	ToolExecutionOutcomeOK      ToolExecutionOutcome = "ok"
	ToolExecutionOutcomeTimeout ToolExecutionOutcome = "timeout"
	ToolExecutionOutcomeError   ToolExecutionOutcome = "error"
)

// ToolFailureAdmissionMemory is a desktop admission that waited out the
// memory ceiling. The turn ends with the result sentence. The model is not
// given the failure as a tool error it can call again.
const ToolFailureAdmissionMemory = desktop.AdmissionMemoryBusy

// ToolFailureAdmissionSkipped is a later call in the same batch that did
// not run because an earlier call already failed admission.
const ToolFailureAdmissionSkipped = "admission_memory_busy_skipped"

type ToolExecutionResult struct {
	Result string
	// FailureKind is a structured reason. Empty means an ordinary result.
	// ToolFailureAdmissionMemory ends the turn.
	FailureKind string
	// EndsGoalTurn marks a host-goal lifecycle result that closed (or stopped)
	// the goal this turn was driving: complete, failed, paused, cleared, or a
	// refusal that stopped it (the host's verifying rounds ran out). The
	// outcome stays OK when the handler call landed and stays an error when
	// the call was refused; either way the goal is closed, so the
	// working-state done-check must not invent a continue directive after it.
	EndsGoalTurn bool
	Outcome      ToolExecutionOutcome
	// ModelImages are screenshots (or other images) that should be shown to a
	// vision-capable chat model on the next LLM round. They are never treated as
	// user-facing outbound artifacts.
	ModelImages []ToolModelImage
}

// VisualPreviewImagePurpose marks a page or slide render. Those images are
// not desktop screenshots: they must not update latestShot or the computer-use
// vision channel.
const VisualPreviewImagePurpose = "visual_preview"

// ToolModelImage is one image attached to a tool result for a vision model.
type ToolModelImage struct {
	MIME    string // e.g. image/png
	Base64  string
	Purpose string
	// Caption is the page range for a visual preview. It stays with the
	// image so a JSON tool result, which cannot take a trailing sentence,
	// still tells the model which slides it is looking at.
	Caption string
}

// VisualPreviewCloser releases a turn-scoped preview browser when RunLoop
// returns. Hosts that never opened one implement it as a no-op.
type VisualPreviewCloser interface {
	CloseVisualPreview()
}

type StructuredToolExecutor interface {
	ExecuteToolStructured(name, argsJSON string) ToolExecutionResult
}

// ToolCallExecutor is the host-protocol aware execution boundary.  Unlike the
// older name/arguments callbacks, it preserves the model/provider tool-call
// identifier so a host can durably correlate retries and reconnects without
// reinterpreting a call as a new operation.
//
// Implementations that perform externally visible or otherwise non-replayable
// work should prefer this interface and reject an empty CallID rather than
// inventing one from a function name.
type ToolCallExecutor interface {
	ExecuteToolCall(name, argsJSON, callID string) ToolExecutionResult
}

// ToolCallExecutionContext is trusted dispatch metadata attached by RunLoop to
// a tool call that came from one concrete model request. It is not derived
// from tool arguments and must never be filled by a model/provider response.
//
// SurfaceEpoch identifies the exact tool surface that the request observed.
// Hosts with mutable/semantic surfaces use it to reject a delayed response
// after a replacement rather than resolving an old function name against the
// currently visible grant.
type ToolCallExecutionContext struct {
	SurfaceEpoch string
	// Protocol and ConnectionID are host/transport-owned correlation values.
	// Dynamic hosts use them with ResponseID and SurfaceEpoch to construct a
	// durable HostCallIdentity; none of the fields may come from tool arguments
	// or model-visible prompt text.
	Protocol     string
	ConnectionID string
	// ResponseID is the provider-issued identifier for the concrete response
	// that contained this call. RunLoop copies it from parsed provider metadata,
	// never from a function argument or a locally generated call ID. Hosts that
	// require durable dynamic aliases must reject a missing correlation.
	ResponseID string
	// ResponseBindingError is set only by a host-owned response-surface binder.
	// It lets a dynamic dispatcher fail closed for a response whose provider
	// correlation could not be durably bound, without changing stateless-tool
	// behavior for other hosts.
	ResponseBindingError string
}

// ToolCallContextExecutor is the epoch-aware form of ToolCallExecutor. The
// older interface remains for ordinary stateless tools and compatibility
// hosts. RunLoop prefers this form whenever it is implemented.
type ToolCallContextExecutor interface {
	ExecuteToolCallWithContext(name, argsJSON, callID string, execution ToolCallExecutionContext) ToolExecutionResult
}

// ToolSurfaceEpochProvider creates an opaque, server-owned correlation token
// immediately before each model request. The returned token is held only by
// RunLoop and passed back through ToolCallExecutionContext for tool calls in
// that response. It is intentionally absent from model-visible function
// parameters, so a model cannot nominate another surface epoch.
type ToolSurfaceEpochProvider interface {
	BeginToolSurfaceEpoch(iteration int) string
}

// ToolSurfaceExecutionContextProvider augments the epoch created at a concrete
// request boundary with trusted transport identity. It is deliberately
// separate from ToolSurfaceEpochProvider for compatibility with static hosts.
// A dynamic implementation must never synthesize these values from a loop ID,
// call ID, function name, or model response text.
type ToolSurfaceExecutionContextProvider interface {
	ToolSurfaceExecutionContext(iteration int, epoch string) ToolCallExecutionContext
}

// ToolSurfaceResponseBinder receives provider metadata before any tool call in
// that response is dispatched. Durable dynamic hosts use it to bind a request
// surface to the provider-issued response ID. An error is carried into the
// context and must be rejected by that host's dynamic dispatcher.
type ToolSurfaceResponseBinder interface {
	BindToolSurfaceResponse(execution ToolCallExecutionContext) error
}

// ToolSurfaceRequestChannel is a host-owned, single-attempt transport
// reservation for a tool-enabled model request. It exists so a future semantic
// Coding adapter can reserve one real channel *before* definitions are
// rendered, publish its request surface against that channel, send exactly one
// request, then return the correlated provider response through the same
// ownership boundary.
//
// A channel implementation must not transparently retry, redirect, reconnect,
// or fall back to another request. RunLoop owns successor attempts and will
// reserve a fresh channel before rendering each successor surface. The channel
// metadata must come from the live transport instance, never from a URL,
// model/config name, task text, loop/request ID, or tool call.
type ToolSurfaceRequestChannel interface {
	// ExecutionContext exposes the transport-owned protocol/connection tuple
	// for this exact reservation. SurfaceEpoch is assigned by RunLoop and is
	// ignored from this value.
	ExecutionContext() ToolCallExecutionContext
	// Do sends exactly one request over this reservation. stream selects the
	// loop's requested presentation mode; it must not change attempt ownership.
	Do(ctx context.Context, conversation []interface{}, tools []map[string]interface{}, onToken llm.TokenCallback, stream bool) (*llm.Response, error)
	// Close releases the reservation once its single attempt is terminal. cause
	// is diagnostic-only and must not be used as a replay or identity input.
	Close(cause error)
}

// VerifiedToolSurfaceDispatch is the immutable evidence returned by the same
// channel operation that sent (or attempted to send) a model request. It keeps
// payload verification and handoff state request-owned; callers must not look
// them up later from a cache, URL, task, alias, or transport-global map.
type VerifiedToolSurfaceDispatch struct {
	Response *llm.Response
	Receipt  ToolSurfaceReceipt
}

// VerifiedToolSurfaceRequestChannel is required for a correlation-bound
// request surface. A plain ToolSurfaceRequestChannel is intentionally not
// enough: it could internally verify a payload yet return a response without
// giving RunLoop proof that the response belongs to that verified dispatch.
type VerifiedToolSurfaceRequestChannel interface {
	ToolSurfaceRequestChannel
	DoVerified(ctx context.Context, conversation []interface{}, tools []map[string]interface{}, onToken llm.TokenCallback, stream bool) (VerifiedToolSurfaceDispatch, error)
}

// ToolSurfacePublicationProofRequirement marks a reservation whose executable
// surface is durable and correlation-bound. Such a channel must not accept the
// legacy renderer's bare []definition result: it requires the renderer to
// explicitly prove that the exact reservation-owned surface was published.
//
// The marker is owned by the live channel/holder, not inferred from a config,
// tool name, URL, task, alias, or whether the returned definitions happen to
// be empty. Compatibility channels intentionally do not implement it, so an
// explicit empty replacement remains a valid ordinary lifecycle fixture.
type ToolSurfacePublicationProofRequirement interface {
	RequiresPublishedBoundToolSurface() bool
}

// toolSurfaceInvocationPolicyForConfig selects only the request protocol
// envelope that this loop is about to construct. It never derives a policy
// from a URL, model, task, alias, or tool name; choice/parallel are explicit
// provider defaults until a host-owned request policy is threaded here.
func toolSurfaceInvocationPolicyForConfig(cfg corelib.MaclawLLMConfig) ToolSurfaceInvocationPolicy {
	switch {
	case cfg.IsResponsesAPI() || cfg.IsResponsesWebSocket():
		return DefaultToolSurfaceInvocationPolicy(ToolSurfaceEnvelopeResponses)
	case strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic"):
		return DefaultToolSurfaceInvocationPolicy(ToolSurfaceEnvelopeAnthropic)
	default:
		return DefaultToolSurfaceInvocationPolicy(ToolSurfaceEnvelopeOpenAIChat)
	}
}

// ToolSurfaceInvocationPolicyProvider supplies the host-owned invocation
// controls for one outbound request. It is deliberately separate from tool
// rendering: neither a mutable ExtraBody map nor provider/model heuristics may
// decide whether a rendered function is auto-selected, required, named, or
// parallel-callable.
//
// The returned policy must use the envelope that RunLoop is about to send. A
// provider may return the explicit provider-default policy when it has no
// stronger control to express.
type ToolSurfaceInvocationPolicyProvider interface {
	ToolSurfaceInvocationPolicy(iteration int) (ToolSurfaceInvocationPolicy, error)
}

// DesktopFinishGate is a desktop host. A turn that stops without a declared
// finish gets one more model step that can call only that tool.
type DesktopFinishGate interface {
	DesktopNeedsFinish() bool
	ArmDesktopFinishStep()
	// DesktopFinishArmed reports the forced step and the tool that must be called.
	DesktopFinishArmed() (bool, string)
	// ClearDesktopFinishStep ends that forced step once finish has run, so
	// later iterations of the same turn are not stuck calling only finish.
	ClearDesktopFinishStep()
}

// DesktopRoomSayGate is a group-room host. A turn that stops before
// action=say gets a continuation that can call only that action. The
// first steps of the turn stay unrestricted, so a real task can still
// use the desktop and then say the result. The last model step is also
// say-only when the room is still empty, so a run that never stops
// still writes into the room before the iteration cap.
type DesktopRoomSayGate interface {
	// DesktopRoomSayArmed reports the forced step and the tool that must be called.
	DesktopRoomSayArmed() (bool, string)
	// ArmDesktopRoomSayStep limits the next model step to action=say.
	ArmDesktopRoomSayStep()
	// ClearDesktopRoomSayStep ends that step once the say has reached the room.
	ClearDesktopRoomSayStep()
	// DesktopRoomSayStillMissing is true until action=say has reached the room.
	// A refused say keeps the forced step.
	DesktopRoomSayStillMissing() bool
}

// DesktopFinishDeclarer reports that a desktop turn declared action=finish
// inside a tool call. finish is a declaration, not a mid-run note: the
// declaring batch still completes, then the turn ends on the declared
// sentence. Without this a model that keeps emitting tool calls after
// declaring done wanders on — in one verification run it wandered 60+
// rounds and re-bought the product it had just verified.
type DesktopFinishDeclarer interface {
	// DesktopFinishDeclared returns the declared finish sentence.
	DesktopFinishDeclared() (string, bool)
}

// DesktopStopCauseSource is a host that knows why a desktop step stopped.
//
// The loop used to read the model's own sentence to decide whether the turn
// may go on: "the tool is restricted" was read as "the tool is still there,
// keep going". But the host knows the real cause — the person is at the
// keyboard, a takeover is pending, the budget is spent — and a retry cannot
// succeed. When the host has that account, the model's wording must not
// decide: the turn ends and the host's own sentence is the answer.
type DesktopStopCauseSource interface {
	// DesktopStopCause returns the host's cause code for this run and
	// whether the host recorded one.
	DesktopStopCause() (code string, ok bool)
}

func toolSurfaceInvocationPolicyForRequest(cb LoopCallbacks, cfg corelib.MaclawLLMConfig, iteration int) (ToolSurfaceInvocationPolicy, error) {
	expected := toolSurfaceInvocationPolicyForConfig(cfg)
	policy := expected
	if provider, ok := cb.(ToolSurfaceInvocationPolicyProvider); ok {
		got, err := provider.ToolSurfaceInvocationPolicy(iteration)
		if err != nil {
			return ToolSurfaceInvocationPolicy{}, fmt.Errorf("tool surface invocation policy: %w", err)
		}
		policy, err = normalizeToolSurfaceInvocationPolicy(got)
		if err != nil {
			return ToolSurfaceInvocationPolicy{}, fmt.Errorf("tool surface invocation policy: %w", err)
		}
		if policy.Envelope != expected.Envelope {
			return ToolSurfaceInvocationPolicy{}, fmt.Errorf("tool surface invocation policy envelope %q does not match request envelope %q", policy.Envelope, expected.Envelope)
		}
		// Anthropic's Messages API does not currently have a reviewed native
		// projection for these controls. Do not accept an apparently meaningful
		// policy only to have the builder silently omit it; that would make the
		// manifest authorize a different surface than the provider observed.
		if policy.Envelope == ToolSurfaceEnvelopeAnthropic &&
			(policy.ToolChoice.Mode != ToolSurfaceToolChoiceProviderDefault || policy.ParallelToolCalls.Present) {
			return ToolSurfaceInvocationPolicy{}, fmt.Errorf("tool surface invocation policy is not qualified for anthropic envelope")
		}
	}
	if gate, ok := cb.(DesktopFinishGate); ok {
		if armed, name := gate.DesktopFinishArmed(); armed && name != "" && policy.Envelope != ToolSurfaceEnvelopeAnthropic {
			policy.ToolChoice = ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceSpecific, Name: name}
			policy.ParallelToolCalls = ToolSurfaceOptionalBool{Present: true, Value: false}
		}
	}
	if say, ok := cb.(DesktopRoomSayGate); ok {
		if armed, name := say.DesktopRoomSayArmed(); armed && name != "" && policy.Envelope != ToolSurfaceEnvelopeAnthropic {
			// A room that still has no say wins over a finish-only step:
			// finish text is not posted to the group transcript.
			policy.ToolChoice = ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceSpecific, Name: name}
			policy.ParallelToolCalls = ToolSurfaceOptionalBool{Present: true, Value: false}
		}
	}
	// The manifest must record the invocation controls the provider will
	// actually observe. The chat builder owns that answer: a DeepSeek Flash
	// checkpoint rewrites required and named choices to "auto", and a
	// conservative upstream (CodeGen) drops a non-explicit choice entirely.
	// Sealing anything else makes the receipt reject the request with
	// "invocation policy differs from manifest" before a byte is sent, which
	// is how a CodeGen + Flash desktop finish step used to retry forever.
	// The finish-only tool list is unchanged.
	return projectWireInvocationPolicy(cfg, policy), nil
}

// projectWireInvocationPolicy seals the invocation policy the provider will
// observe, using the same helper that writes the request body. A choice the
// builder drops is observed as the provider default, and that is what the
// manifest has to record.
func projectWireInvocationPolicy(cfg corelib.MaclawLLMConfig, policy ToolSurfaceInvocationPolicy) ToolSurfaceInvocationPolicy {
	if cfg.IsResponsesAPI() || cfg.IsResponsesWebSocket() || strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		return policy
	}
	if policy.Envelope != ToolSurfaceEnvelopeOpenAIChat && policy.Envelope != ToolSurfaceEnvelopeUnspecified {
		return policy
	}
	choice, _ := toolSurfacePolicyRequestOptions(policy)
	wire, ok := llm.OpenAIChatToolChoiceOnWire(cfg, choice)
	if !ok {
		// The builder drops this choice, so the provider observes its own
		// default. Sealing anything else would fail the receipt.
		policy.ToolChoice = ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceProviderDefault}
		return policy
	}
	if text, isText := wire.(string); isText {
		policy.ToolChoice = ToolSurfaceToolChoice{Mode: strings.TrimSpace(text)}
	}
	return policy
}

func toolSurfacePolicyRequestOptions(policy ToolSurfaceInvocationPolicy) (interface{}, *bool) {
	var choice interface{}
	switch policy.ToolChoice.Mode {
	case ToolSurfaceToolChoiceAuto, ToolSurfaceToolChoiceRequired, ToolSurfaceToolChoiceNone:
		choice = policy.ToolChoice.Mode
	case ToolSurfaceToolChoiceSpecific:
		if policy.Envelope == ToolSurfaceEnvelopeResponses {
			choice = map[string]interface{}{"type": "function", "name": policy.ToolChoice.Name}
		} else {
			choice = map[string]interface{}{"type": "function", "function": map[string]interface{}{"name": policy.ToolChoice.Name}}
		}
	}
	if !policy.ParallelToolCalls.Present {
		return choice, nil
	}
	parallel := policy.ParallelToolCalls.Value
	return choice, &parallel
}

// ToolSurfaceRequestChannelProvider is the S1-C transport seam. It is optional
// so existing HTTP/SSE compatibility callbacks keep their deliberately weaker
// S0.5 behavior. A provider returning a channel accepts the stricter invariant
// that the reserved channel owns the request which observes the rendered tool
// surface.
type ToolSurfaceRequestChannelProvider interface {
	ReserveToolSurfaceRequestChannel(ctx context.Context, cfg corelib.MaclawLLMConfig) (ToolSurfaceRequestChannel, error)
}

// ToolSurfaceDisposition is the semantic terminal outcome of one reserved
// request channel. It is deliberately distinct from ToolSurfaceRequestChannel
// Close: closing a socket only releases transport resources and cannot prove
// whether the response was bound, accepted, or durably settled.
//
// RunLoop emits exactly one disposition for every non-nil reserved channel. A
// host must use it only to retire or settle the surface already identified by
// the supplied transport-owned context; it must not derive a replacement
// identity, connection, response, or grant from the disposition value.
type ToolSurfaceDisposition string

const (
	// ToolSurfaceTransportFailure means the single channel attempt did not
	// return a response that the loop can consume.
	ToolSurfaceTransportFailure ToolSurfaceDisposition = "transport_failure"
	// ToolSurfaceResponseAbandoned means a response was returned but did not
	// become a usable, fully settled tool surface (for example bind failure,
	// empty/invalid response, interactive interruption, or a rejected batch).
	ToolSurfaceResponseAbandoned ToolSurfaceDisposition = "response_abandoned"
	// ToolSurfaceResponseSettled means a tool-free response was accepted into
	// the loop's final/history path.
	ToolSurfaceResponseSettled ToolSurfaceDisposition = "response_settled"
	// ToolSurfaceToolBatchSettled means every call in the response was paired
	// and the complete batch passed its optional durability commit.
	ToolSurfaceToolBatchSettled ToolSurfaceDisposition = "tool_batch_settled"
	// ToolSurfaceSteered means host-owned live steering discarded the current
	// request/response before it could become the next model turn.
	ToolSurfaceSteered ToolSurfaceDisposition = "steered"
	// ToolSurfaceRuntimeTerminal means the loop stopped before it could settle
	// the current response (for example cancellation or a hard terminal path).
	ToolSurfaceRuntimeTerminal ToolSurfaceDisposition = "runtime_terminal"
	// ToolSurfaceIntegrityFailure means the channel did not supply a verified,
	// explicit replacement receipt for the rendered request. It is terminal and
	// never permits binding or a successor to reuse the old surface.
	ToolSurfaceIntegrityFailure ToolSurfaceDisposition = "surface_integrity_failure"
)

// ToolSurfaceDispositionObserver receives the one semantic terminal outcome
// for a reserved request channel. This is intentionally a separate optional
// callback from ToolSurfaceResponseBinder: a successful bind does not by
// itself establish that the response survived steering, completed its tool
// batch, or was committed as final text.
type ToolSurfaceDispositionObserver interface {
	OnToolSurfaceDisposition(execution ToolCallExecutionContext, disposition ToolSurfaceDisposition)
}

// ToolSurfaceDeliveryState records only what the host observed about one model
// request attempt. It is intentionally weaker than provider correlation: it
// neither identifies a connection/response/tool call nor authorizes replay.
// A request that was started but did not yield a normally consumed response is
// ambiguous by default. An adapter may report NotSent only when it can prove
// that no request bytes left the host.
type ToolSurfaceDeliveryState string

const (
	ToolSurfaceNotSent           ToolSurfaceDeliveryState = "not_sent"
	ToolSurfaceResponseConsumed  ToolSurfaceDeliveryState = "response_consumed"
	ToolSurfaceAmbiguousDelivery ToolSurfaceDeliveryState = "ambiguous_delivery"
	// ToolSurfaceTransportRejected means the provider returned a definitive
	// gateway or transport error and no model payload. Request bytes did leave
	// the host, so this is not NotSent, but nothing was generated, so the
	// executable surface stays usable for the exponential-backoff retry.
	ToolSurfaceTransportRejected ToolSurfaceDeliveryState = "transport_rejected"
	// ToolSurfaceHostSteered means the host cancelled this attempt because
	// live user steering replaced it. The response is discarded on purpose.
	// It is not an unconsumed provider payload, so a resident compatibility
	// belt stays listed for the successor request. A call from the discarded
	// attempt still fails that request's epoch fence.
	ToolSurfaceHostSteered ToolSurfaceDeliveryState = "host_steered"
)

// ToolSurfaceAttemptObserver observes host-side request attempts. Its input is
// built exclusively at the request boundary; implementations must not derive
// delivery state from model text, tool arguments, loop/request IDs, or provider
// configuration labels.
type ToolSurfaceAttemptObserver interface {
	OnToolSurfaceAttemptStarted(execution ToolCallExecutionContext)
	OnToolSurfaceAttemptFinished(execution ToolCallExecutionContext, delivery ToolSurfaceDeliveryState)
}

// ToolSurfaceAmbiguousDeliveryContainment opts a compatibility host into the
// conservative S0.5 rule: after an already-started request becomes ambiguous,
// RunLoop must not automatically issue a fallback or retry with a successor
// executable tool surface. A definitive gateway or transport rejection with
// no model payload is not ambiguous and still uses the exponential-backoff
// retry. This is not a substitute for a correlation-bound adapter, grant, or
// journal.
type ToolSurfaceAmbiguousDeliveryContainment interface {
	ContainToolSurfaceAmbiguousDelivery() bool
}

// ModelRequestToolSurfaceRenderer renders the exact definitions for one actual
// model request. It is intentionally separate from BuildTools: a request-local
// renderer can mint opaque invocation aliases only after the loop is about to
// send the request, instead of caching provider/resource selectors across
// iterations. The returned list is a complete replacement surface.
type ModelRequestToolSurfaceRenderer interface {
	BuildToolsForModelRequest(userText string, iteration int) []map[string]interface{}
}

// BoundModelRequestToolSurfaceRenderer is the channel-aware form of the
// request renderer. It is reserved for correlation-capable hosts: RunLoop
// supplies the exact transport reservation and server-owned surface epoch
// before the host publishes a durable ModelRequestSurface. Existing renderers
// keep ModelRequestToolSurfaceRenderer and therefore retain the compatibility
// ordering where static rendering precedes its local epoch fence.
type BoundModelRequestToolSurfaceRenderer interface {
	BuildToolsForBoundModelRequest(userText string, iteration int, execution ToolCallExecutionContext) []map[string]interface{}
}

// BoundToolSurfaceRender distinguishes an explicitly published empty
// replacement from a renderer that could not publish its reservation-owned
// surface. Definitions alone cannot carry that distinction: nil and [] are
// both valid Go representations of an explicit empty replacement.
//
// Published is host-owned publication evidence, not an identity, grant,
// alias, or execution authorization. Failure is diagnostic-only and must not
// be used to select a successor, transport, or capability.
type BoundToolSurfaceRender struct {
	Definitions []map[string]interface{}
	Published   bool
	Failure     string
}

// PublishedBoundModelRequestToolSurfaceRenderer is the proof-carrying form
// of BoundModelRequestToolSurfaceRenderer. Correlation-bound dynamic hosts
// should implement it so RunLoop can fail closed when durable publication
// fails rather than mistaking that failure for tools: []. The legacy renderer
// remains for compatibility hosts whose explicitly empty request surface is
// valid and whose interface cannot otherwise distinguish the two states.
type PublishedBoundModelRequestToolSurfaceRenderer interface {
	RenderPublishedBoundToolSurface(userText string, iteration int, execution ToolCallExecutionContext) BoundToolSurfaceRender
}

// ToolResultProjector optionally lets a host build the model-facing view of a
// tool result. RunLoop passes the complete execution result so runtime/UI/audit
// consumers can retain raw output while the model receives a compact preview
// with a lossless read-back handle.
type ToolResultProjector interface {
	ProjectToolResult(name string, result ToolExecutionResult) string
}

// ToolCallArgumentsProjector lets a host spill large model-generated arguments
// before the tool result is committed. function.arguments stays the tool
// parameter object in both the live request and durable history: a context
// projection is a different type, and writing it there makes the next request
// present that projection as the call the model copies. The spilled body is
// attached to the tool result through ToolCallArgumentNoteSource. The original
// call remains the execution input; ProjectToolCallArguments must copy the
// slice before it changes any stored view.
type ToolCallArgumentsProjector interface {
	ProjectToolCallArguments(conversation []interface{}, history []ConversationEntry, call llm.ToolCall) ([]interface{}, []ConversationEntry)
}

// ToolCallArgumentNoteSource is the handle footer of an oversized argument
// body. RunLoop appends it to the tool result. The parameter object stays in
// function.arguments, so the note does not repeat that object.
type ToolCallArgumentNoteSource interface {
	ToolCallArgumentNote(callID string) string
}

// StoredToolCallArgumentRepairer heals a persisted function.arguments value
// that was rewritten into a context projection. payload is the spilled
// parameter object. spillID is the spill that stores that object; nested
// wrappers resolve to the root spill. ok is false for a real parameter
// object and for a projection whose spill cannot be read.
type StoredToolCallArgumentRepairer interface {
	RepairStoredToolCallArguments(argsJSON string) (payload, spillID string, ok bool)
}

// ToolExecutionEscalator lets a host replace a lightweight turn route after a
// successfully completed tool execution. RunLoop invokes it only after an
// actual successful dispatch, never for an argument, policy, failed, or
// interactive-pause result.
// The loop checks GetLLMConfig again before the next LLM round, so an
// escalation here also updates that round's document and tool budgets.
type ToolExecutionEscalator interface {
	EscalateAfterToolExecution(name string)
}

// ToolExecutionSurfaceRefresher lets a host refresh the model-visible prompt
// and tools after a successful tool execution. Typical cases are a light→reasoning
// route change and a consumed semantic grant whose opaque name must disappear
// before the next LLM round. It is separate from ToolExecutionEscalator so a
// grant retirement can rebuild tools without promoting the model.
type ToolExecutionSurfaceRefresher interface {
	RefreshAfterToolExecution(name string) bool
}

// ToolCallPetitioner lets a governed host rescue a model tool call that names
// a real cataloged tool absent from the current rendered surface. Without it
// such a call is a hard denial with no same-turn recovery, so a planner that
// under-rendered the surface (for example a degraded intent classification)
// strands the whole turn.
type ToolCallPetitioner interface {
	// PetitionToolCall is consulted exactly once per name when the model calls
	// a function that was not rendered in the current request surface and has
	// not already succeeded in this loop. The execution outcome remains an
	// error either way, preserving retry/drift semantics.
	//
	// granted means the host expanded the governed surface through its trusted
	// planner. message then replaces the denial and tells the model to re-issue
	// the call; the widened surface is observed by the next iteration's request
	// rebuild.
	//
	// A non-empty message with granted false also replaces the denial. That is
	// how a host explains a real tool that stays off this request: a planned
	// successor whose predecessor has not finished, or a turn that does not use
	// tools. An empty message keeps the generic absence denial. Granted false
	// must not be read as "the capability is gone for the turn."
	PetitionToolCall(name string) (granted bool, message string)
}

// petitionSystemPromptSource is optional. A host that rewrote its system
// prompt while admitting an unrendered petition returns that text so the
// next request observes it. The petition does not execute a tool, so the
// post-batch surface refresher does not run for a petition-only batch.
// An empty string leaves the conversation system message unchanged.
type petitionSystemPromptSource interface {
	PetitionSystemPrompt() string
}

// LLMRequestContextProvider lets hosts wrap each LLM round with their own
// scheduling, tracing, and cancellation boundary without making corelib/agent
// depend on GUI/runtime packages.
type LLMRequestContextProvider interface {
	LLMRequestContext(iteration int) (context.Context, func(error), error)
}

// LLMRetryParking drops a host scheduler slot while this loop waits out a
// transient provider error. The request context stays open, so cancellation
// and steering still wake the wait. Resume runs only when another send is
// about to start; a stop or steer leaves the slot parked and the iteration
// finish releases whatever is still held.
type LLMRetryParking interface {
	ParkLLMRetry()
	ResumeLLMRetry(ctx context.Context) error
}

// LLMReplanAware is implemented by hosts that can cancel only the current LLM
// operation to inject fresh user steering. It is deliberately distinct from
// ShouldStop: a replan continues the loop, while cancellation ends it.
type LLMReplanAware interface {
	LLMReplanRequested() bool
}

// LLMRoundNotifier is an optional host callback invoked immediately before
// every LLM request, including a live-steer replacement. The first request
// also notifies: hosts use it to mark the assistant round as actively
// streaming (e.g. auto-expanding the thinking panel), and the first round
// streams tokens exactly like later ones.
type LLMRoundNotifier interface {
	OnLLMNewRound()
}

// LLMFinalizationGuard lets a host atomically arbitrate final response commit
// against live steering acceptance. False means a steer won the race and the
// response must be discarded and regenerated from the transformed conversation.
type LLMFinalizationGuard interface {
	TryFinalizeLLMResponse() bool
}

// TurnStoppingSteerer is an optional host callback queried right before a
// normal non-tool-call reply settles (for example, turn.steer-granted plugins).
// Returning a non-empty prompt injects a host user message and continues the loop.
type TurnStoppingSteerer interface {
	SteerBeforeTurnStop(assistantText string) (string, bool)
}

const (
	maxFreeReplansPerLoop = 64
	maxLLMRetries         = 5
	maxPluginTurnSteers   = 2
)

// Tests shorten these. Production delays are 2s, 4s, 8s, 16s, and 32s.
var (
	initialLLMRetryBackoff = 2 * time.Second
	maxLLMRetryBackoff     = 32 * time.Second
	// llmRouteTimeoutOverride replaces the configured agent timeout. Tests use
	// it because that timeout is at least 240s. Zero keeps the configured value.
	llmRouteTimeoutOverride time.Duration
)

// llmRetryBackoff returns the delay before a retry after a transient LLM
// failure. retryAttempt is one-based, so the five delays are 2, 4, 8, 16,
// and 32 seconds.
func llmRetryBackoff(retryAttempt int) time.Duration {
	if retryAttempt <= 0 {
		return 0
	}
	delay := initialLLMRetryBackoff
	for attempt := 1; attempt < retryAttempt && delay < maxLLMRetryBackoff; attempt++ {
		delay *= 2
		if delay > maxLLMRetryBackoff {
			return maxLLMRetryBackoff
		}
	}
	return delay
}

// ToolAuthorizer is an optional host callback implemented when tool execution
// must be constrained by an outer policy, such as a workflow phase.
type ToolAuthorizer interface {
	IsToolAllowed(name string) bool
}

// ToolDenialPresenter is optional. When ToolAuthorizer rejects a name, the
// host may replace the generic policy text. A governed light lookup uses this
// to tell the model to answer from evidence; coding/workflow hosts must not.
type ToolDenialPresenter interface {
	ToolDenialMessage(name string) string
}

// ToolCallAuthorizer is an optional stronger execution boundary for hosts that
// need to validate tool arguments, not just the tool name.
type ToolCallAuthorizer interface {
	IsToolCallAllowed(name, argsJSON string) (bool, string)
}

// PromptProfileProvider is an optional host callback that reports the adaptive
// system-prompt profile for the current turn. When light, RunLoop denies
// non-allowlisted tools (with misroute metrics) even if the model invents a call.
type PromptProfileProvider interface {
	CurrentPromptProfile() PromptProfile
}

// PromptProfileToolAuthorizer is an optional host extension for tool surfaces
// whose model-facing names are not stable policy identifiers. In particular,
// a semantic CatalogRenderer emits opaque invocation grants; the host must
// resolve such a name back to its immutable planned selection and decide from
// that selection's capability/effects/confirmation contract.
//
// The name is only a transport lookup key. Implementations must not infer a
// policy from its spelling, provider display name, or model supplied arguments.
// Returning false is fail-closed. Hosts that do not implement this extension
// retain the static light-profile policy below.
type PromptProfileToolAuthorizer interface {
	IsToolAllowedForPromptProfile(name string, profile PromptProfile) bool
}

// LightProfileUpgrader is an optional host callback. When a light turn blocks a
// non-allowlisted tool, RunLoop may call this once, rebuild tools/system prompt,
// and re-authorize the tool so the turn can recover without user re-ask.
// A managed semantic turn must not implement a successful upgrade: Phase C
// forbids BuildTools rebuild-and-retry of the same name after a light deny.
type LightProfileUpgrader interface {
	// UpgradeLightPromptToFull switches the turn to full prompt + tools.
	// Returns true when the host successfully upgraded (profile is now full).
	UpgradeLightPromptToFull(reason string) bool
}

// ManagedSemanticTurn is an optional host callback. When true, the loop must
// not treat a light tool deny as permission to rebuild a larger tool surface.
type ManagedSemanticTurn interface {
	ManagedSemanticTurn() bool
}

// RequiredEffectGuard is an optional host callback. A tool-less stop is not
// completion while a required external selection still has no settled
// execution record. The loop does not insert a user message; the same tool
// surface stays listed. A prose stop gets one more look; an empty stop
// uses the empty-response bound. Either exhaustion is a hard exit, not success.
type RequiredEffectGuard interface {
	RequiredEffectUnsettled() bool
}

// SkillObligationNudger is an optional host callback. A tool-less stop is not
// completion while the host has already selected a skill, or a market search
// that must run before generic tools improvise the task. The loop injects the
// prompt once. The next tool-less answer stands.
type SkillObligationNudger interface {
	SkillObligationPrompt() string
}

// ContentRetrievalStopGuard is an optional host callback. The host runs the
// two reads itself before the model is asked. This nudge remains only while
// a step is still open, such as a knowledge store error. Empty means this
// turn is not that ladder, the open step was already reminded twice, or both
// reads have finished. The loop allows four injections so two reminders for
// memory cannot spend the knowledge reminder.
type ContentRetrievalStopGuard interface {
	ContentRetrievalStopNudge() string
}

// ContentRetrievalHostRunner is an optional host callback. A content lookup
// reads memory, then the knowledge store, then the public web when both
// stores missed. The model sees those tool results. ok false means this
// turn is not that ladder, the step was already attempted, or the ladder
// has no further host step.
type ContentRetrievalHostRunner interface {
	RunContentRetrievalStep() (name, argsJSON, result string, ok bool)
}

// contentRetrievalHostStepCap is one memory read, one knowledge read, and
// one web search. A host that keeps returning a step cannot postpone the
// model request.
const contentRetrievalHostStepCap = 3

// runContentRetrievalHostSteps records the lookup reads as ordinary tool
// messages. It does not call ExecuteTool: the host runner already performed
// the read. It also does not open a tool-batch checkpoint. Those reads do
// not spend an iteration.
func runContentRetrievalHostSteps(cb LoopCallbacks, h LoopHooks, conversation []interface{}, historyDelta []ConversationEntry, iteration int, totalToolCalls *int) ([]interface{}, []ConversationEntry) {
	runner, ok := cb.(ContentRetrievalHostRunner)
	if !ok || runner == nil {
		return conversation, historyDelta
	}
	for n := 0; n < contentRetrievalHostStepCap; n++ {
		name, argsJSON, result, ran := runner.RunContentRetrievalStep()
		name = strings.TrimSpace(name)
		if !ran || name == "" {
			break
		}
		id := fmt.Sprintf("call_host_retrieval_%d_%d", iteration, n)
		call := llm.ToolCall{
			ID:   id,
			Type: "function",
			Function: llm.ToolCallFunction{
				Name:      name,
				Arguments: argsJSON,
			},
		}
		conversation = append(conversation, map[string]interface{}{
			"role":              "assistant",
			"content":           "",
			"reasoning_content": "",
			"tool_calls":        []llm.ToolCall{call},
		})
		historyDelta = append(historyDelta, ConversationEntry{
			Role:             "assistant",
			Content:          "",
			ReasoningContent: "",
			ToolCalls:        []llm.ToolCall{call},
			FinishReason:     "tool_calls",
		})
		conversation = append(conversation, map[string]interface{}{
			"role":         "tool",
			"tool_call_id": id,
			"content":      result,
		})
		outcome := ToolExecutionOutcomeOK
		success := contentRetrievalHostResultOK(result)
		if !success {
			outcome = ToolExecutionOutcomeError
		}
		historyDelta = append(historyDelta, ConversationEntry{
			Role:        "tool",
			Content:     result,
			ToolCallID:  id,
			ToolName:    name,
			ToolOutcome: string(outcome),
		})
		log.Printf("[agent-loop] content retrieval host step %s (iteration=%d)", name, iteration)
		cb.OnToolCall(name)
		cb.OnToolResult(name)
		if h != nil {
			h.OnToolExecuted(name, argsJSON, result, success)
		}
		if totalToolCalls != nil {
			*totalToolCalls++
		}
	}
	return conversation, historyDelta
}

func contentRetrievalHostResultOK(result string) bool {
	return !strings.HasPrefix(strings.TrimSpace(result), "[system rejected]")
}

// routedWorkStopNudgeCap is two reminders for web_search, two for web_fetch,
// and two for generate_pdf. The host returns empty once the current tool's
// reminders are spent. This cap stops a host that keeps asking.
const routedWorkStopNudgeCap = 6

// RoutedWorkStopGuard is an optional host callback. A tool-less stop is not
// completion while a routed turn still owes web_search, web_fetch, or
// generate_pdf and that tool has not been called. The prompt names it.
// Empty means this host has no such debt, the tool was already called, or
// its reminders are spent.
type RoutedWorkStopGuard interface {
	RoutedWorkStopNudge() string
}

// RoutedWorkStopOutcome is optional. When the nudge is empty because the
// owed tool was never called and its reminders are spent,
// UnresolvedRoutedWork is the sentence shown instead of a tool-less
// announcement. Empty means the debt is gone, a reminder can still be
// sent, or the call already ran and did not succeed. A failed call keeps
// the model's report. The loop puts this sentence after a report that
// followed a real tool call, and uses it alone when no tool ran.
type RoutedWorkStopOutcome interface {
	UnresolvedRoutedWork() string
}

// routedWorkReportMinRunes is the shortest reply that can be the report
// written after a tool ran. A shorter first reply is a stub ("好的"), and a
// later reply may replace it. A report at least this long stays when the
// later reply does not contain it, even when that later reply is longer.
const routedWorkReportMinRunes = 6

// routedWorkVisible is the turn text for a routed-work hard exit. With no
// tool call, the announcement is dropped and the sentence is the answer.
// After a tool has run, the report stays and the sentence follows it.
func routedWorkVisible(sentence, kept, current string, toolCalls int) string {
	sentence = strings.TrimSpace(sentence)
	if sentence == "" || toolCalls <= 0 {
		return sentence
	}
	body := routedWorkReport(kept, current)
	if body == "" || body == sentence {
		return sentence
	}
	if strings.HasSuffix(body, sentence) {
		return body
	}
	return body + "\n" + sentence
}

// routedWorkChoose picks the assistant text that carries the tool result.
// The reply that quotes more of the retrieved text wins, so a later
// writeup that adds the snippet replaces an earlier line that only repeats
// the title. An equal amount keeps the report rule: an extension wins, a
// long acknowledgement does not replace a report, and a stub yields to a
// longer reply. The tool answer itself is not stored here.
func routedWorkChoose(kept, current, facts string) string {
	kept = strings.TrimSpace(kept)
	current = strings.TrimSpace(current)
	if facts = strings.TrimSpace(facts); facts != "" {
		keptScore := routedWorkFactScore(kept, facts)
		currentScore := routedWorkFactScore(current, facts)
		switch {
		case currentScore > keptScore:
			return current
		case keptScore > currentScore:
			return kept
		}
	}
	return routedWorkReport(kept, current)
}

// routedWorkQuotesFacts reports that text carries any of the tool answer.
func routedWorkQuotesFacts(text, facts string) bool {
	return routedWorkFactScore(text, facts) > 0
}

// routedWorkFactScore is how much of the retrieved text appears in the
// reply. Each hit line adds its length. A six-rune overlap counts only
// when no line matched, and only as one, so it cannot outweigh a title.
func routedWorkFactScore(text, facts string) int {
	text = strings.TrimSpace(text)
	facts = routedWorkFactEvidence(strings.TrimSpace(facts))
	if text == "" || facts == "" {
		return 0
	}
	score := 0
	for _, line := range strings.Split(facts, "\n") {
		line = strings.TrimSpace(line)
		if n, rest, ok := splitNumberedResultLine(line); ok && n > 0 {
			line = rest
		}
		// A search title is often five runes ("北京今天晴"). The report
		// floor of six would miss that line after the digest splits it
		// from its snippet. Four is short enough to match the query
		// words inside a narration ("北京天气").
		if len([]rune(line)) < 5 {
			continue
		}
		if strings.Contains(text, line) {
			score += len([]rune(line))
		}
	}
	if score > 0 {
		return score
	}
	if strings.Contains(text, facts) || strings.Contains(facts, text) {
		shared := text
		if len([]rune(facts)) < len([]rune(shared)) {
			shared = facts
		}
		if len([]rune(shared)) >= routedWorkReportMinRunes {
			return len([]rune(shared))
		}
	}
	if sharesRuneWindow(text, facts, routedWorkReportMinRunes) {
		return 1
	}
	return 0
}

// publicSearchDigestLead is the fixed first line of a compact search
// digest. It is not a retrieved fact. A narration that repeats it is not
// quoting a hit.
const publicSearchDigestLead = "根据公开检索，相关信息如下："

func routedWorkFactEvidence(facts string) string {
	facts = strings.TrimSpace(facts)
	if strings.HasPrefix(facts, publicSearchDigestLead) {
		facts = strings.TrimSpace(strings.TrimPrefix(facts, publicSearchDigestLead))
	}
	return facts
}

func sharesRuneWindow(a, b string, n int) bool {
	if n <= 0 {
		return false
	}
	ar := []rune(a)
	br := []rune(b)
	if len(ar) < n || len(br) < n {
		return false
	}
	if len(ar) > len(br) {
		ar, br = br, ar
	}
	longer := string(br)
	for i := 0; i+n <= len(ar); i++ {
		if strings.Contains(longer, string(ar[i:i+n])) {
			return true
		}
	}
	return false
}

// routedWorkReport picks the reply that carries the tool result. A later
// reply that repeats the earlier one and adds to it wins. A later reply
// that does not contain that report does not replace it. A stub first reply
// yields to a longer later reply.
func routedWorkReport(kept, current string) string {
	kept = strings.TrimSpace(kept)
	current = strings.TrimSpace(current)
	switch {
	case kept == "":
		return current
	case current == "":
		return kept
	case strings.Contains(current, kept):
		return current
	case strings.Contains(kept, current):
		return kept
	case len([]rune(kept)) >= routedWorkReportMinRunes:
		return kept
	case len([]rune(current)) > len([]rune(kept)):
		return current
	default:
		return kept
	}
}

// decideRoutedWorkStop is the prose stop and the empty stop. An empty
// generation used to exhaust its own bound and publish the last text as
// success, which never asked for the owed tool. The host reminder is spent
// only when it is returned. keptOut is the best post-tool reply seen so
// far. A later reply can replace it. facts is the user-facing tool answer
// and is only evidence for that choice.
func decideRoutedWorkStop(cb LoopCallbacks, content, kept, facts string, toolCalls, loopNudges, iteration, maxIter int) (prompt, exitText, keptOut string) {
	keptOut = kept
	if cb == nil {
		return "", "", keptOut
	}
	guard, ok := cb.(RoutedWorkStopGuard)
	if !ok {
		return "", "", keptOut
	}
	if iteration+1 < maxIter && loopNudges < routedWorkStopNudgeCap {
		prompt = strings.TrimSpace(guard.RoutedWorkStopNudge())
	}
	body := strings.TrimSpace(StripThinkingTags(content))
	// A reply is the report only when it quotes the tool answer. An
	// announcement written after an empty library lookup is longer than
	// the report floor, and equal fact scores of zero used to store it.
	if prompt != "" {
		if toolCalls > 0 && body != "" && routedWorkQuotesFacts(body, facts) {
			keptOut = routedWorkChoose(keptOut, body, facts)
		}
		return prompt, "", keptOut
	}
	outcome, ok := cb.(RoutedWorkStopOutcome)
	if !ok {
		return "", "", keptOut
	}
	text := strings.TrimSpace(outcome.UnresolvedRoutedWork())
	if text == "" {
		return "", "", keptOut
	}
	if toolCalls > 0 && body != "" && routedWorkQuotesFacts(body, facts) {
		keptOut = routedWorkChoose(keptOut, body, facts)
	}
	return "", routedWorkVisible(text, keptOut, "", toolCalls), keptOut
}

// ErrChecklistUnsettled is the hard-exit code when the model stops with prose
// while a checklist it published still has non-terminal items. A written
// summary does not close that checklist. A nameless tool call that already
// streamed that summary is the same kind of stop.
const ErrChecklistUnsettled = "checklist_unsettled"

// ErrDeliverableUnassigned is the hard-exit code when the model stops with
// prose while the host still has declared deliverables and has not assigned
// them. A written "done" is not that assignment. Hosts with no contract do
// not implement DeliverableSettlementGuard, and an empty name list is not a
// contract. Coding checklists stay on ChecklistSettlementGuard.
const ErrDeliverableUnassigned = "deliverable_unassigned"

// ErrNoProgress is the hard-exit code when consecutive tool batches make no
// forward progress. The sentence beside those calls is not a checked finish,
// so the host must not report the turn as success.
const ErrNoProgress = "no_progress"

// checklistStillOpenNudge is the reminder after the first open-checklist stop.
// Later stops must not repeat the full id list.
const checklistStillOpenNudge = "[系统] 清单仍未关闭。请马上用 todo_write，merge=true，按上一条列出的 id 把每一项标成 completed 或 cancelled。expected_revision 和 expected_version 从本轮 todo_write 的 definition 原样带回，这对数字与上一次成功结果相同。然后保留已写好的结论。"

// ChecklistSettlementGuard is an optional host callback. A tool-less stop is
// not completion while the agent has published a checklist that still has
// pending or in-progress items. OpenChecklistNudge returns the continuation
// text; an empty string means there is no open checklist. The nudge must not
// embed the checklist token. The next definition reprints it; a tool-name
// change does not move it, and a number frozen here goes stale if a write lands first.
// A prose stop gets one more look. An empty stop uses the empty-response
// bound. A nameless tool call whose report was already streamed is a prose
// stop, not a successful finish. Exhaustion is ErrChecklistUnsettled,
// not a passed turn. Tool calls reset the look count so real remaining work
// can still finish and then close the list.
type ChecklistSettlementGuard interface {
	OpenChecklistNudge() string
}

// deliverableUnassignedNudge is the first reminder. It names the deliverables
// the host still has not assigned.
const deliverableUnassignedNudge = "[系统] 声明的交付还没有赋值。已经写好的说明不算完成。请补上这些交付："

// deliverableStillUnassignedNudge is the reminder after the names were already
// listed. Later stops must not repeat that list.
const deliverableStillUnassignedNudge = "[系统] 声明的交付仍未赋值。请补上，不要只用文字收尾。"

// DeliverableSettlementGuard is an optional host callback. A tool-less stop
// is not completion while UnassignedDeliverables returns names the host
// declared and has not assigned. The host may assign during the call, for
// example by writing a file it already has evidence for. An empty slice means
// this turn has no contract, or every declared name is assigned. answer is
// the prose the model just wrote; it is not evidence that a name is assigned.
type DeliverableSettlementGuard interface {
	UnassignedDeliverables(answer string) []string
}

// preferChecklistDeliverable keeps the report written before a checklist
// nudge when the follow-up is only a short close-out. A later answer that
// restates or extends the work stands.
func preferChecklistDeliverable(pre, follow string) string {
	pre = strings.TrimSpace(pre)
	follow = strings.TrimSpace(follow)
	if pre == "" || pre == llm.MalformedContentToolCallErrorMsg {
		return follow
	}
	if follow == "" || follow == pre {
		return pre
	}
	// A one-line "checked" acknowledgement is not a new report. A short
	// follow-up that states a failure is, and must not be discarded.
	if checklistFollowUpCarriesOutcome(follow) {
		return follow
	}
	if utf8.RuneCountInString(follow) < 48 && utf8.RuneCountInString(pre) > utf8.RuneCountInString(follow) {
		return pre
	}
	return follow
}

// noteChecklistDeliverable keeps the strongest report seen while a checklist
// is still open. The first prose stop is often a status aside; a later
// completion write-up must replace it, and a short "checked" line must not.
func noteChecklistDeliverable(pre, content string) string {
	answer := strings.TrimSpace(content)
	if answer == "" || answer == llm.MalformedContentToolCallErrorMsg {
		return pre
	}
	if strings.TrimSpace(preferChecklistDeliverable(pre, content)) == answer {
		return content
	}
	return pre
}

// considerOpenChecklistStop decides whether a tool-less stop may finish while
// a published checklist is still open. answer is the prose already written,
// including a streamed reply kept after a nameless tool call, or a tool body
// the loop itself adopted. consecutive is that stop series only: model prose
// and a loop-authored fallback do not share it. cont asks for another model
// look and nudge is the message to inject. unsettled means the look budget
// is spent; text is the report to keep and the caller must finish with
// ErrChecklistUnsettled. A closed or absent checklist returns both flags
// false. emptyLimit is the bound for a blank answer; maxTotal caps reminders
// for the whole turn.
func considerOpenChecklistStop(cb LoopCallbacks, answer string, room bool, consecutive, total *int, preAnswer *string, emptyLimit, maxTotal int) (nudge string, cont, unsettled bool, text string) {
	guard, ok := cb.(ChecklistSettlementGuard)
	if !ok {
		return "", false, false, ""
	}
	nudge = strings.TrimSpace(guard.OpenChecklistNudge())
	if nudge == "" || consecutive == nil || total == nil || preAnswer == nil {
		return "", false, false, ""
	}
	*consecutive++
	*total++
	*preAnswer = noteChecklistDeliverable(*preAnswer, answer)
	limit := 2
	if strings.TrimSpace(answer) == "" {
		limit = emptyLimit
	}
	if *total > 1 {
		// The first nudge already listed the open ids. Repeating that block
		// on every later stop only spends context.
		nudge = checklistStillOpenNudge
	}
	if *consecutive >= limit || *total >= maxTotal || !room {
		text = StripThinkingTags(answer)
		if pre := strings.TrimSpace(StripThinkingTags(*preAnswer)); pre != "" {
			text = preferChecklistDeliverable(pre, text)
		}
		return "", false, true, text
	}
	return nudge, true, false, ""
}

func checklistFollowUpCarriesOutcome(follow string) bool {
	lower := strings.ToLower(strings.TrimSpace(follow))
	if lower == "" {
		return false
	}
	// A passing count contains the same words as a failure. It must not
	// replace the report the model already wrote.
	for _, benign := range []string{
		"0 failed", "0 tests failed", "no tests failed", "no failure", "without failure",
		"未失败", "没有失败",
	} {
		if strings.Contains(lower, benign) {
			return false
		}
	}
	for _, mark := range []string{"failed", "failure", "panic", "失败", "未通过", "没有通过", "报错"} {
		if strings.Contains(lower, mark) {
			return true
		}
	}
	return false
}

// considerUnassignedDeliverableStop decides whether a tool-less stop may
// finish while declared deliverables are still unassigned. answer is the
// prose already written. consecutive is that stop series only. cont asks for
// another model look and nudge is the message to inject. unsettled means the
// look budget is spent; text is the report to keep and the caller must finish
// with ErrDeliverableUnassigned. No contract returns both flags false.
func considerUnassignedDeliverableStop(cb LoopCallbacks, answer string, room bool, consecutive, total *int, preAnswer *string, emptyLimit, maxTotal int) (nudge string, cont, unsettled bool, text string) {
	guard, ok := cb.(DeliverableSettlementGuard)
	if !ok || consecutive == nil || total == nil || preAnswer == nil {
		return "", false, false, ""
	}
	names := deliverableNames(guard.UnassignedDeliverables(answer))
	if len(names) == 0 {
		return "", false, false, ""
	}
	*consecutive++
	*total++
	*preAnswer = noteChecklistDeliverable(*preAnswer, answer)
	limit := 2
	if strings.TrimSpace(answer) == "" {
		limit = emptyLimit
	}
	nudge = deliverableUnassignedNudge + strings.Join(deliverableDisplayNames(names), "、")
	if *total > 1 {
		nudge = deliverableStillUnassignedNudge
	}
	if *consecutive >= limit || *total >= maxTotal || !room {
		text = StripThinkingTags(answer)
		if pre := strings.TrimSpace(StripThinkingTags(*preAnswer)); pre != "" {
			text = preferChecklistDeliverable(pre, text)
		}
		return "", false, true, text
	}
	return nudge, true, false, ""
}

func deliverableNames(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	out := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func deliverableDisplayNames(names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		switch name {
		case "document.generate.file":
			out[i] = "生成的文件"
		case "document.write.office":
			out[i] = "办公文件"
		default:
			out[i] = name
		}
	}
	return out
}

// AssistantResponseObserver is an optional host hook that observes each
// committed model response before the loop decides whether it is a tool round
// or a final answer. It is observational only: implementations must not mutate
// the content or depend on provider-specific message shape. Workflow hosts use
// it to accumulate the same no-tool phase output the legacy loop captured in
// its post-turn dispatch.
type AssistantResponseObserver interface {
	OnAssistantResponse(content string, hasToolCalls bool, iteration int)
}

// EarlyStopper is an optional host callback for non-cancel stops (e.g. daily
// LLM budget). Distinct from ShouldStop(), which maps to "cancelled".
type EarlyStopper interface {
	// EarlyStop returns stop=true to end the loop. A non-empty errCode is an
	// error stop (Error=errCode, Text=userText, HardExit). An empty errCode is
	// a clean completion: the turn's goal is already reached (e.g. artifact
	// delivered), the loop ends without Error, and an empty userText falls
	// back to the last non-empty assistant content.
	EarlyStop() (stop bool, errCode, userText string)
}

// LLMUsageRecorder is an optional host callback invoked after each LLM round
// with provider-reported tokens so hosts can charge CostTracker mid-loop.
type LLMUsageRecorder interface {
	OnLLMUsage(model string, inputTokens, outputTokens int)
}

// LLMUsageDetailReporter is an optional richer companion to LLMUsageRecorder:
// it hands over the full per-round TurnUsage (including cached tokens) right
// before OnLLMUsage fires, so hosts can report a prompt-cache hit rate for
// the same request without re-deriving the provider payload.
type LLMUsageDetailReporter interface {
	OnLLMUsageDetail(round TurnUsage)
}

// ContextWindowUsageReporter receives the actual outbound conversation and tool
// definitions immediately before each request. estimated distinguishes this
// host-side estimate from provider-reported usage returned after the response.
type ContextWindowUsageReporter interface {
	ReportContextWindowUsage(usedTokens, maxTokens int, estimated bool)
}

// ErrContextWindowFull stops a turn whose latest prompt already fills the
// effective context window and whose compaction pass could not shrink it.
// Appending a continuation would make the next request larger.
const ErrContextWindowFull = "上下文窗口已满，压缩后仍无法缩短提示，任务中断"

// ContextWindowPressure is implemented by a host that compacts when a prompt
// already fills the effective context window. An empty finish=length on that
// prompt is an input-full turn: the loop compacts instead of appending a
// continuation or counting empty replies.
type ContextWindowPressure interface {
	// PromptFillsContextWindow reports that promptTokens leaves no output room
	// inside the host's effective context window.
	PromptFillsContextWindow(promptTokens int) bool
	// AbsorbContextOverflow asks the host to compact before the next send.
	// False means compaction cannot shrink the prompt; the loop must stop.
	AbsorbContextOverflow(promptTokens int) bool
	// ContextCompactStalled reports that the latest transform sealed compaction
	// because the prompt still fills the window and did not shrink.
	ContextCompactStalled() bool
}

// LoopHooks provides optional extension points for the agent loop.
// Hosts that don't need these features can embed DefaultLoopHooks.
type LoopHooks interface {
	// OnToolExecuted is called after a tool is executed with its result.
	// Used for session pinning, outcome recording, etc.
	OnToolExecuted(name, argsJSON, result string, success bool)

	// OnEmptyResponse is called when the LLM returns an empty response.
	// Returns true to continue the loop (retry), false to exit.
	OnEmptyResponse(iteration int) bool

	// TransformConversation is called before each LLM request with the current
	// conversation. It may return a modified conversation (e.g., compacted).
	// Return nil to keep the conversation unchanged.
	// This enables mid-loop compaction without exposing conversation internals.
	TransformConversation(conversation []interface{}) []interface{}
}

// AskUserDeferrer is an optional loop hook. It is consulted when a tool
// call returned an ask_user pause marker while newer user input (a queued
// supplement) has not been folded into the conversation yet. Returning true
// makes the loop discard the marker with AskUserDeferredBySupplementNote and
// continue: the next iteration's TransformConversation delivers the new words
// and the model re-plans instead of ending the run with a stale question.
type AskUserDeferrer interface {
	DeferAskUser(req *AskUserRequest) bool
}

// AskUserDeferredBySupplementNote replaces a pause marker whose pause was
// deferred because the person's newest instruction is still queued. It is a
// plain tool result, not a marker, so it can never pause the turn again.
const AskUserDeferredBySupplementNote = "USER_UPDATED_REQUEST: 用户刚刚补充或更改了要求，这条最新要求会在下一轮进入上下文。这一步的暂停/交还请求已经搁置：不要重复这一步，也不要按旧要求请用户支付、登录或确认；请按用户最新要求重新规划。"

// ToolBatchMetadata describes a complete assistant tool-call batch after every
// call has a paired result in HistoryDelta. It deliberately excludes arguments
// and raw results: persistence hosts already receive the safe conversation
// entries and must not infer permission to replay a tool call.
type ToolBatchMetadata struct {
	Sequence        uint64
	LastToolName    string
	SideEffectState string
}

// ToolBatchCommitter is an optional durability hook. It is intentionally
// separate from LoopHooks for compatibility with existing hosts; RunLoop stops
// before the next model/tool step when it returns an error.
type ToolBatchCommitter interface {
	OnToolBatchCommitted(delta []ConversationEntry, meta ToolBatchMetadata) error
}

// ToolBatchStarter is an optional pre-execution durability hook. Its delta
// contains the assistant's complete tool-call declaration but no results, so
// the delta is diagnostic evidence rather than a provider-valid history group.
// Hosts that persist it must retain only their last valid history prefix and
// store tool identity in metadata. A crash while a tool is executing can then
// be recovered as uncertain work without replaying it. Returning an error
// prevents the first tool in the batch from running.
type ToolBatchStarter interface {
	OnToolBatchStarting(delta []ConversationEntry, meta ToolBatchMetadata) error
}

// ToolBatchAbandoner is an optional notification hook for an interactive pause
// discovered while processing a pre-committed tool batch. Hosts must retire
// the temporary checkpoint only when they durably commit the paired
// interactive result; sibling calls in this batch were intentionally not run.
type ToolBatchAbandoner interface {
	OnToolBatchAbandoned(meta ToolBatchMetadata)
}

// DefaultLoopHooks provides no-op implementations of all optional hooks.
type DefaultLoopHooks struct{}

func (DefaultLoopHooks) OnToolExecuted(string, string, string, bool)       {}
func (DefaultLoopHooks) OnEmptyResponse(int) bool                          { return false }
func (DefaultLoopHooks) TransformConversation([]interface{}) []interface{} { return nil }

// resolveLoopHooks picks the hooks a loop runs with. RunLoop takes a variadic
// list so hosts can pass one hook per concern — supplements, context
// compression — and every supplied hook is applied in order. Taking only the
// first would silently disable the rest, which is how a compression hook can be
// wired and still never run.
func resolveLoopHooks(hooks []LoopHooks) LoopHooks {
	var live []LoopHooks
	for _, one := range hooks {
		if one != nil {
			live = append(live, one)
		}
	}
	switch len(live) {
	case 0:
		return DefaultLoopHooks{}
	case 1:
		return live[0]
	default:
		return loopHooksChain(live)
	}
}

// loopHooksChain applies several hooks in the order they were supplied.
type loopHooksChain []LoopHooks

func (c loopHooksChain) OnToolExecuted(name, argsJSON, result string, success bool) {
	for _, h := range c {
		h.OnToolExecuted(name, argsJSON, result, success)
	}
}

// OnEmptyResponse lets the first hook that declines to retry win. An empty
// model reply must stop the turn, so one hook voting to continue cannot
// override another voting to exit.
func (c loopHooksChain) OnEmptyResponse(iteration int) bool {
	for _, h := range c {
		if !h.OnEmptyResponse(iteration) {
			return false
		}
	}
	return true
}

// TransformConversation threads the conversation through every hook. A hook
// returning nil means "leave it alone", so its output is skipped rather than
// clearing the conversation.
func (c loopHooksChain) TransformConversation(conversation []interface{}) []interface{} {
	out := conversation
	for _, h := range c {
		if next := h.TransformConversation(out); next != nil {
			out = next
		}
	}
	return out
}

// DeferAskUser lets the first hook with a queued supplement defer a pause.
func (c loopHooksChain) DeferAskUser(req *AskUserRequest) bool {
	for _, h := range c {
		if deferrer, ok := h.(AskUserDeferrer); ok && deferrer.DeferAskUser(req) {
			return true
		}
	}
	return false
}

// ErrRestartYield is a step-boundary stop for a service restart. It is not
// a user cancel and not a failed tool.
var ErrRestartYield = errors.New("run interrupted at a step boundary for restart")

// LoopResult is the output of RunLoop.
type LoopResult struct {
	Text  string
	Error string
	// Err carries the cause behind Error so it can cross the executor
	// boundary. Error alone is user-facing prose produced by
	// llm.UserFacingError, which flattens an *llm.HTTPStatusError to text and
	// drops StatusCode and Body — everything a caller needs to tell a period
	// quota from a transport fault. Without Err, classifying a failed run
	// means matching that prose back against the marker substrings it came
	// from. Unwrap callers should branch on Err with errors.Is.
	Err        error
	Iterations int
	ToolCalls  int
	AskUser    *AskUserRequest
	// RecordAudio is set when record_audio opened an interactive session and
	// the loop paused for the host UI (desktop waveform card). Hosts must
	// open the recording UI and resume after the user stops/cancels.
	RecordAudio *RecordAudioRequest
	// PauseToolCallID is the tool_call id that triggered AskUser/RecordAudio
	// early-stop. Hosts need it to pair the tool result (do not use the last
	// id in a multi-tool batch — record_audio may not be last).
	PauseToolCallID string
	HardExit        bool // true when loop exited abnormally (consecutive empty responses, same-tool hard stop, etc.)

	// Usage aggregates LLM token/cost accounting for this loop when the host
	// (or future loop instrumentation) records it. Zero means unknown.
	Usage TurnUsage
	// Route is the model-routing decision for this loop when known.
	Route RouteDecision
	// LightUpgraded is true when this loop recovered from a light-profile tool
	// deny by upgrading to full prompt+tools mid-turn.
	LightUpgraded bool
	// HistoryDelta is the new conversation entries produced by this loop
	// (user turn + assistant/tool messages), excluding the system prompt and
	// any prior history. Hosts can append this to durable session history.
	HistoryDelta []ConversationEntry
	// Reasoning is the concatenation of provider-supplied, display-safe
	// reasoning summaries across all LLM rounds in this loop. It is separate
	// from HistoryDelta because a tool-using turn can have several assistant
	// rounds and only the final round used to reach the host response.
	Reasoning string
	// WorkingState is the task-turn workspace when this loop earned or resumed one.
	// Hosts may ignore it; AskUser/RecordAudio carriers persist it across RunLoop calls.
	WorkingState *WorkingState
	// SessionFacts is the in-task fact overlay for this agent instance.
	// Hosts persist it across continue turns in the same panel so later items
	// use the updated claim instead of the historical one.
	SessionFacts *SessionFactOverlay
}

// RunLoop executes the core agent loop: LLM call → tool execution → repeat.
// This is the single implementation shared by GUI and TUI.
//
// hooks is optional — pass nil to use DefaultLoopHooks.
func RunLoop(cb LoopCallbacks, userText string, history []ConversationEntry, httpClient *http.Client, hooks ...LoopHooks) LoopResult {
	return RunLoopWithUserContent(cb, userText, userText, history, httpClient, hooks...)
}

// RunLoopWithUserContent executes the core agent loop with a prebuilt user
// content payload. userText remains the plain text used for prompt/context
// construction, while userContent may be a multimodal content array.
func RunLoopWithUserContent(cb LoopCallbacks, userText string, userContent interface{}, history []ConversationEntry, httpClient *http.Client, hooks ...LoopHooks) LoopResult {
	if closer, ok := cb.(VisualPreviewCloser); ok {
		defer closer.CloseVisualPreview()
	}
	var h LoopHooks = resolveLoopHooks(hooks)

	cfg := cb.GetLLMConfig()
	route := PrimaryRouteDecision(cfg)
	// Optional host-side turn routing (e.g. GUI ModelRouter + ClassifyTurn).
	if tr, ok := cb.(TurnRouter); ok {
		if routed, decision, applied := tr.RouteTurn(userText); applied {
			cfg = routed
			route = decision
			route.Applied = true
		}
	}
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return LoopResult{
			Error: "LLM not configured",
			Route: RouteDecision{Source: "primary", Reason: "LLM not configured", Applied: false},
		}
	}

	var usage TurnUsage
	usage.Model = cfg.Model
	usage.Provider = cfg.ProviderName
	// lightUpgraded: at most one light→full recovery per loop (tool-deny path).
	// Declared early so finish() can surface LightUpgraded on LoopResult.
	lightUpgraded := false
	// HistoryDelta tracks durable session entries for hosts (user + assistant + tools).
	// Store the same multimodal payload the model saw (string or content blocks).
	historyDelta := make([]ConversationEntry, 0, 8)
	historyDelta = append(historyDelta, ConversationEntry{Role: "user", Content: userContent})
	var displayReasoning strings.Builder
	workingState := loadInitialWorkingState(cb)
	// goalClosedInTurn records that a host-goal lifecycle tool ended the goal
	// this turn was driving. The model still writes the closing reply; the
	// working-state done-check nudge (and the Next directive it appends) must
	// not push another tool round after that outcome.
	goalClosedInTurn := false
	sessionFacts := loadInitialSessionFacts(cb)
	// optionalNotices are informational ask_user notices (requirement=optional).
	// They are shown to the person and the loop keeps going without pausing.
	var optionalNotices []string
	memoryRetractions := loadInitialMemoryRetractions(cb)
	executedTools := 0
	finish := func(r LoopResult) LoopResult {
		if r.Usage.Requests == 0 && usage.Requests > 0 {
			r.Usage = usage
		} else if usage.Requests > 0 {
			// Prefer accumulated loop usage when the caller left Usage zero.
			if r.Usage.InputTokens == 0 && r.Usage.OutputTokens == 0 {
				r.Usage = usage
			}
		} else if r.Usage.Model == "" {
			r.Usage.Model = cfg.Model
			r.Usage.Provider = cfg.ProviderName
		}
		if r.Route.Source == "" {
			r.Route = route
		}
		if lightUpgraded {
			r.LightUpgraded = true
		}
		if r.Reasoning == "" && displayReasoning.Len() > 0 {
			r.Reasoning = displayReasoning.String()
		}
		needles := MemoryRetractionNeedles(loadInitialMemoryRetractions(cb))
		if len(needles) > 0 {
			if next, ok := RedactConversationEntries(historyDelta, needles); ok {
				historyDelta = next
			}
			DropSessionFactsMatching(sessionFacts, needles)
		}
		if len(r.HistoryDelta) == 0 && len(historyDelta) > 0 {
			r.HistoryDelta = append([]ConversationEntry(nil), historyDelta...)
		} else if len(needles) > 0 {
			if next, ok := RedactConversationEntries(r.HistoryDelta, needles); ok {
				r.HistoryDelta = next
			}
		}
		if len(optionalNotices) > 0 {
			noticeText := strings.Join(optionalNotices, "\n")
			if strings.TrimSpace(r.Text) == "" {
				r.Text = noticeText
			} else {
				r.Text = noticeText + "\n" + r.Text
			}
		}
		r.Text = RefuseUngroundedMeasureAnswer(r.Text, r.HistoryDelta)
		finishWorkingState(cb, &r, workingState)
		finishSessionFacts(cb, &r, sessionFacts)
		sanitizeSessionFactsVisible(&r)
		return r
	}
	maxIter := cb.GetMaxIterations()
	if maxIter <= 0 {
		// This should never happen if GetMaxIterations() is implemented correctly
		// (using config.EffectiveMaxIterations). Log a warning to surface bugs.
		log.Printf("[agent-loop] WARNING: GetMaxIterations() returned %d, using fallback. This indicates a bug in the LoopCallbacks implementation.", maxIter)
		maxIter = config.EffectiveMaxIterations(0)
	}

	isFirstTurn := len(history) == 0
	systemPrompt := cb.BuildSystemPrompt(userText, isFirstTurn)
	// The host prompt value currently reflected in conversation[0]'s base.
	// Loop overlays (working state, session facts, retractions) and a mid-turn
	// petition prompt stack on top of it; adoptRenderedHostPrompt below must
	// replace the base only when the host itself rewrites this value, so an
	// unchanged host prompt never wipes those overlays.
	syncedHostPrompt := systemPrompt
	// Tool definitions are request-owned state. Do not construct an initial
	// compatibility surface before a real model request exists: a static host may
	// return fresh inventory, policy or feature-gated tools on every BuildTools
	// call, and a pre-loop snapshot has no manifest, receipt or terminal owner.
	// `tools` is populated at the first request boundary below and then retained
	// only as local context for recovery text until that request is terminal.
	var tools []map[string]interface{}

	// Build conversation from history + current message. A projection stored
	// in function.arguments is not a tool call; heal it before the model sees
	// the transcript and copies it.
	repairStoredHistoryToolArguments(cb, history)
	var conversation []interface{}
	conversation = append(conversation, map[string]string{"role": "system", "content": systemPrompt})
	for _, entry := range history {
		conversation = append(conversation, entry.ToMessage())
	}
	conversation = append(conversation, map[string]interface{}{"role": "user", "content": userContent})

	if httpClient == nil {
		// A request-scoped deadline is applied below after the final per-round
		// route (including any MoA aggregator) is known. Do not capture the
		// first route's ResponseHeaderTimeout here: a tool can promote a 32K
		// light route to a 200K/400K reasoning route with a longer timeout.
		// The shared LLM transport keeps idle connections to the hub alive so
		// iterations do not pay a fresh TCP+TLS handshake per request.
		httpClient = llm.NewSharedHTTPClient()
	}

	totalToolCalls := 0
	var lastNonEmptyContent string
	// lastDeliverableContent is the last tool-free final answer the model
	// wrote. Text that accompanies tool calls is running commentary: when a
	// host nudge (done-check, lookup) draws an acknowledgement beside the next
	// tool call and a later LLM call fails, the fallback answer must still be
	// the deliverable the person already received, not that meta sentence.
	var lastDeliverableContent string
	// toolOutputRepairs counts corrective rounds already spent on upstream
	// tool-output schema rejections in this loop.
	toolOutputRepairs := 0
	verificationProbeRoundUsed := false
	verificationProbePending := false
	verificationProbeFinalText := ""
	verificationProbeHistoryIndex := -1
	checkEarlyStop := func(iteration int) *LoopResult {
		es, ok := cb.(EarlyStopper)
		if !ok {
			return nil
		}
		stop, code, text := es.EarlyStop()
		if !stop {
			return nil
		}
		if strings.TrimSpace(code) == "" {
			// A code-less stop is a clean completion, not an error: the host
			// declared the turn's goal reached (for example the artifact was
			// delivered and the semantic plan is exhausted), so the closing
			// LLM round trip is skipped. That call only produces summary text
			// yet pays full latency and, on an upstream outage, strands an
			// already-delivered turn on retries (production 2026-08-26: PPT
			// delivered, then the closing call retried a 502 for ~65s).
			if strings.TrimSpace(text) == "" {
				text = lastNonEmptyContent
			}
			return &LoopResult{
				Text:       StripThinkingTags(text),
				Iterations: iteration,
				ToolCalls:  totalToolCalls,
			}
		}
		return &LoopResult{
			Text:       text,
			Error:      code,
			Iterations: iteration,
			ToolCalls:  totalToolCalls,
			HardExit:   true,
		}
	}
	consecutiveEmpty := 0
	// consecutiveTruncatedEmpty bounds the "cut off before any content"
	// recovery. Without it a provider that always finishes length/max_tokens
	// with an empty body would burn one LLM call per iteration until maxIter
	// (up to 300). After the budget the turn falls through to the
	// empty-response path so the existing hard-exit machinery terminates it.
	consecutiveTruncatedEmpty := 0
	unsettledNoToolStops := 0
	checklistStopNudges := 0
	// checklistFallbackNudges counts loop-authored tool-body finishes. Those
	// are not model prose stops, so they must not spend checklistStopNudges.
	checklistFallbackNudges := 0
	// checklistNudgeTotal caps continuations for the whole turn. Tool calls
	// reset the consecutive counts so real work can proceed, but they must not
	// buy an unbounded series of "close the checklist" reminders.
	checklistNudgeTotal := 0
	// checklistPreAnswer is the best report written while the checklist was
	// still open. A later short acknowledgement must not replace it.
	checklistPreAnswer := ""
	// Deliverable counters follow the checklist counters. A tool batch resets
	// the consecutive looks. The total does not reset, so reminders stay bounded.
	deliverableStopNudges := 0
	deliverableFallbackNudges := 0
	deliverableNudgeTotal := 0
	deliverablePreAnswer := ""
	const maxChecklistNudges = 3
	const maxConsecutiveEmpty = 5
	const maxConsecutiveTruncatedEmpty = 5
	var lastToolName string         // track last tool name for empty-response recovery
	var lastToolOutcome toolOutcome // structured outcome of last tool execution

	// Drift detection: track recent tool calls to detect loops.
	var recentCalls []toolCallRecord
	// landedCommits remembers a successful commit payload for the whole turn.
	// recentCalls only keeps the last eight, so a later identical write would
	// otherwise run again after unrelated polls. A steer clears it: the
	// replacement attempt is allowed to apply the same arguments.
	var landedCommits map[string]struct{}
	// succeededToolNames records tools that completed successfully at least
	// once in this loop. When a later request surface no longer renders such a
	// name (for example a consumed one-shot grant), the denial must say the
	// earlier success still stands; otherwise models conclude the action
	// failed and tell the user "delivery impossible" right after a successful
	// delivery (production 2026-08-25: send_file succeeded, the next request
	// dropped it, the retry was denied, and the assistant announced the PDF
	// could not be sent).
	succeededToolNames := map[string]struct{}{}
	// prevFailedToolArgs maps a tool name to the arguments of its most recent
	// failed call. It drives the no-progress miss check: a failed call that
	// reran the same command produced no new information, while one that
	// changed the command is forward progress even on a non-zero exit. It
	// deliberately survives a steer clear — a steered re-run of an identical
	// failing call is still the same stale information.
	prevFailedToolArgs := map[string]string{}
	const driftWindow = 4 // check last N calls for repetition
	consecutiveSame := 0
	// notedCommits are identities already handed back to the model. Each one
	// stays armed for the turn. A single slot let a rotating set of spilled
	// pages overwrite the note every batch: inside an eight-call window each
	// page stayed at two copies, so the turn never reached a hard stop.
	var notedCommits map[string]struct{}
	// readContinuations are next pages a truncated read already named. The
	// drift window keeps eight calls, so the read that printed next_offset
	// is gone long before a model that has been re-reading offset 0 finally
	// sends it. A brand-new offset that was never named must not keep that
	// loop alive. spentReadContinuations are pages already delivered by that
	// exception. The truncated page prints the same next_offset on every
	// read, and putting it back would let the old page and that one offset
	// alternate for the rest of the turn.
	var readContinuations map[string]struct{}
	var spentReadContinuations map[string]struct{}

	// Consecutive same-tool failure detection: catches non-repeating failure
	// loops where the agent keeps trying different approaches with the same
	// tool but all fail (e.g. repeatedly editing a bat script then running
	// bash — each attempt has unique args so the exact-match drift detector
	// above won't trigger).
	//
	// Escalation: inject guidance at maxConsecutiveSameToolFailures (8), then
	// force-stop the loop at hardStopSameToolFailures (12) if the LLM ignores
	// the guidance and keeps failing.
	//
	// The two streaks need separate tool names. The hard stop resets on a
	// recoverable business failure (the model is debugging), while the
	// business streak keeps naming the tool its nudge refers to. One shared
	// name blanked the guidance's tool and made failures of different tools
	// accumulate into "工具  已连续失败 8 次" (observed 2026-12-03: a
	// code_navigation miss, bash test failures, and a todo_write reject
	// counted as one streak, and the model stopped trying tools).
	var lastFailedTool string
	var lastUnrecoverableTool string
	consecutiveSameToolFailures := 0
	// sameToolBusinessFailures counts every failure of the same tool,
	// recoverable or not. The stop guidance at the lower threshold uses it: a
	// model stuck in a red test loop still deserves one "change approach"
	// nudge, while only unrecoverable call-level failures may end the turn.
	sameToolBusinessFailures := 0
	sameToolFailureGuidanceInjected := false
	const maxConsecutiveSameToolFailures = 8
	const hardStopSameToolFailures = 12

	// No-forward-progress detection: consecutive iterations in which the
	// model attempted work and nothing succeeded. The same-tool detector
	// above only counts repeats of one tool, so alternating failures escape
	// it and dither until maxIter (production 2026-08-26). A host surface
	// grant — a petition that widens the list, or the next repeat wave — is
	// not an execution. Counting it as a miss stops the turn on the host's
	// own next step. A second grant of a name that still has not run did
	// not change the surface, and that one counts. Real executions, policy
	// denials, and schema rejects still count. Five of those is the stop.
	consecutiveNoProgressIterations := 0
	surfaceGrantWithoutExecution := map[string]struct{}{}
	const hardStopNoProgressIterations = 5

	// MoA fan-out budget for this loop (K11).
	moaFanoutsRan := 0
	moaLastRefOK, moaLastRefFail, moaLastRefTotal := 0, 0, 0
	// References run concurrently. Receipt reporting is diagnostic-only, but a
	// host observer may use a simple append-only sink; serialize those callbacks
	// for this one loop without sharing any request identity or surface state.
	moaReceiptObserver := newSerializedToolSurfaceReceiptObserver(toolSurfaceReceiptObserverFor(cb))
	moaEventObserver := newSerializedToolSurfaceEventObserver(toolSurfaceEventObserverFor(cb))
	moaRunner := &moa.Runner{
		CallRef: func(ctx context.Context, refCFG corelib.MaclawLLMConfig, messages []interface{}) (*llm.Response, error) {
			// The fan-out runner adds its preset/per-reference cap to this context;
			// retain that cap while also enforcing the reference model's own
			// normalized timeout. This avoids an unbounded advisor request when a
			// caller invokes the runner outside its usual timeout wrapper.
			requestCtx, cancel := llmRequestContextWithTimeout(ctx, refCFG)
			defer cancel()
			// Advisors are independent outbound model requests. They are not
			// allowed to let an SDK issue a hidden compact/tool-less successor:
			// every successor must return to the owning loop so it gets a fresh
			// surface, receipt, attempt record, and delivery disposition.
			requestCtx = llm.WithTransparentRequestRetriesDisabled(requestCtx)
			// A reference call is still a real outbound model request. Its surface
			// is an explicit empty replacement and must be verified at the final
			// serialization boundary rather than silently omitting tools.
			lifecycle, err := newToolSurfaceReceiptHTTPClientWithLifecycleEvents(
				httpClient,
				nil,
				toolSurfaceInvocationPolicyForConfig(refCFG),
				ToolSurfacePlanEvidence{},
				lifecycleToolSurfaceReceiptObserver{receipts: moaReceiptObserver, events: moaEventObserver},
				moaEventObserver,
			)
			if err != nil {
				return nil, err
			}
			receiptClient := lifecycle.client
			// A reference request has no durable reservation holder, but it is still
			// an owner-visible static attempt. Close its metric lifecycle here rather
			// than letting the aggregator's later terminal event stand in for it.
			// This diagnostic event neither shares response identity nor grants any
			// authority to the advisor result.
			resp, requestErr := doLLMRequestWithTools(requestCtx, refCFG, messages, nil, toolSurfaceInvocationPolicyForConfig(refCFG), receiptClient)
			if requestErr == nil {
				requestErr = requireLLMDispatchResponse(resp)
			}
			emitToolSurfaceEvent(moaEventObserver, toolSurfaceTerminalEventFromManifest(lifecycle.manifest, moaReferenceToolSurfaceDisposition(resp, requestErr)))
			return resp, requestErr
		},
		MaxParallel: 3,
	}
	llmRequestAttempts := 0
	budgetRefused := false
	freeReplans := 0
	malformedReprompts := 0
	storedFactNudges := 0
	skillObligationNudges := 0
	contentRetrievalStopNudges := 0
	routedWorkStopNudges := 0
	pluginTurnSteers := 0
	// routedWorkKept is the assistant report written after a tool had already
	// run, captured the first time a routed-work reminder refuses to finish.
	// A later reminder often draws only an acknowledgement. The hard exit
	// keeps the longer of the two so the retrieved facts stay with the
	// sentence that names the call that never ran. A turn with no tool call
	// has nothing to keep: the announcement is not that report.
	var routedWorkKept string
	desktopFinishForced := false
	// preNudgeAnswer is the user-facing reply written before the one-shot
	// stored-fact nudge. A follow-up that only acknowledges that instruction
	// must not replace it.
	var preNudgeAnswer string
	// repeatWaveName is set when a spent repeat family was given another
	// invocation. A following answer that stops without calling it is not
	// the end of the user task; the loop continues once the tool is listed.
	repeatWaveName := ""
	repeatAutoContinues := 0
	var toolBatchSequence uint64
	// Visible tokens already sent to the chat bubble for the current model
	// call. A later nameless tool call can clear the stored message content
	// (details blocks, trailing tool markup) while the bubble still holds the
	// forecast. That streamed text is the reply; the search digest must not
	// replace it.
	var iterationStreamed strings.Builder
	streamOnToken := func(delta string) {
		forwarded, ok := forwardVisibleStreamToken(delta, &iterationStreamed)
		if !ok {
			return
		}
		cb.OnToken(forwarded)
	}
	// Latest desktop image from this turn. The finish check reads it; the
	// worker's own report does not stand in for it.
	var latestShot *ToolModelImage

	for iteration := 0; ; iteration++ {
		if next, stop := applyTurnIterationCeiling(cb, iteration, maxIter); stop {
			maxIter = iteration
			break
		} else {
			maxIter = next
		}
		if iteration >= maxIter {
			extra := extendSameConversationBudget(cb, iteration, totalToolCalls)
			if extra <= 0 {
				// A stop that lands on this boundary is a cancel. Falling
				// through reports "max iterations reached" and asks for a
				// new message, which starts another agent.
				if cb.ShouldStop() {
					return finish(LoopResult{Error: "cancelled", Iterations: iteration, ToolCalls: totalToolCalls})
				}
				budgetRefused = true
				break
			}
			maxIter += extra
			// A conditional extension carries its own directive: the host
			// granted this wave for a reason it wants the model to act on
			// (e.g. a wrap-up after a mutation-stalled run). One user-lane
			// message is the same transport the drift and failure notes use.
			if g, ok := cb.(IterationExtensionGuidanceSource); ok {
				if note := strings.TrimSpace(g.IterationExtensionGuidance()); note != "" {
					conversation = append(conversation, map[string]interface{}{
						"role":    "user",
						"content": note,
					})
					historyDelta = append(historyDelta, HostUserEntry(note))
				}
			}
		}
		// A group room that still has no action=say gets that call on the
		// last model step. Earlier steps stay unrestricted. The ending
		// sentence is not posted, so spending the cap on screenshots would
		// leave the room empty.
		if say, ok := cb.(DesktopRoomSayGate); ok && iteration > 0 && iteration+1 >= maxIter && say.DesktopRoomSayStillMissing() {
			if armed, _ := say.DesktopRoomSayArmed(); !armed {
				say.ArmDesktopRoomSayStep()
			}
		}
		iterationStreamed.Reset()
		if cb.ShouldStop() {
			return finish(LoopResult{Error: "cancelled", Iterations: iteration, ToolCalls: totalToolCalls})
		}
		// A restart asks the turn to stop only between steps, after the
		// previous tool batch has committed. A screen-queue halt is the
		// same boundary: the run ends with that cause, not another model call.
		if y, ok := cb.(interface{ YieldForRestart() bool }); ok && y.YieldForRestart() {
			return finish(LoopResult{Error: ErrRestartYield.Error(), Err: ErrRestartYield, Iterations: iteration, ToolCalls: totalToolCalls})
		}
		if h, ok := cb.(interface{ HaltReason() error }); ok {
			if herr := h.HaltReason(); herr != nil {
				return finish(LoopResult{Error: herr.Error(), Err: herr, Iterations: iteration, ToolCalls: totalToolCalls})
			}
		}
		// Non-cancel hard stops (budget, host policy) — after prior-round usage recorded.
		// A code-less stop means the previous plan is already delivered, so the
		// host skips another model round. A guide that is already visible still
		// needs that round. A budget or policy error still ends the turn.
		if stopped := checkEarlyStop(iteration); stopped != nil && !(stopped.Error == "" && llmReplanAlreadyRequested(cb)) {
			return finish(*stopped)
		}

		// Refresh config each iteration so hosts can escalate models mid-loop
		// (e.g. light → reasoning after tools appear).
		if next := cb.GetLLMConfig(); strings.TrimSpace(next.URL) != "" && strings.TrimSpace(next.Model) != "" {
			cfg = next
			if usage.Model == "" {
				usage.Model = cfg.Model
				usage.Provider = cfg.ProviderName
			}
		}
		// Apply a user-initiated model switch at the boundary of the next LLM
		// request (never interrupting an in-flight request). Sanitize prior
		// provider-bound reasoning/signature artifacts and refresh the system
		// prompt so the new model starts with a clean, compatible surface.
		if llmRequestAttempts > 0 {
			if next, switched := refreshedLLMSelection(cb, cfg); switched {
				before := cfg
				cfg = next
				route.Model = cfg.Model
				route.Provider = cfg.ProviderName
				route.Source = "user-switch"
				route.Reason = "model switched before next request"
				route.Applied = true
				usage.Model = cfg.Model
				usage.Provider = cfg.ProviderName
				conversation = sanitizeConversationForModelSwitch(conversation)
				replaceConversationSystemPrompt(conversation, cb.BuildSystemPrompt(userText, isFirstTurn))
				consecutiveEmpty = 0
				consecutiveTruncatedEmpty = 0
				log.Printf("[agent-loop] model selection changed before next request from %q to %q (iteration=%d)", before.Model, cfg.Model, iteration)
				if text, ok := LLMNextRequestSwitchedStatus(before, cfg); ok {
					cb.OnProgress(text)
				}
			}
		}

		// Steer/replan: keep Goal and Settled, drop Live and unclosed Open.
		// Must run before TransformConversation — GUI consumes the replan
		// revision inside that hook, so a later splice check would miss it.
		if replanner, ok := cb.(LLMReplanAware); ok && replanner.LLMReplanRequested() {
			ClearLiveAndOpen(workingState)
			// This iteration is the replacement. The same-tool, no-progress,
			// empty-response, and drift streaks belong to the attempt the
			// guide discarded, so the successor starts them again. Both
			// same-tool streaks reset: the business nudge must not fire on
			// the first failure of the replacement attempt.
			consecutiveSameToolFailures = 0
			sameToolBusinessFailures = 0
			lastFailedTool = ""
			lastUnrecoverableTool = ""
			sameToolFailureGuidanceInjected = false
			consecutiveNoProgressIterations = 0
			consecutiveEmpty = 0
			consecutiveTruncatedEmpty = 0
			consecutiveSame = 0
			recentCalls = nil
			clear(landedCommits)
			notedCommits = nil
			readContinuations = nil
			spentReadContinuations = nil
		}
		conversation = FoldComputerUseObserves(conversation)
		workingState, conversation = spliceWorkingStateAtHead(cb, conversation, workingState, userText, executedTools)
		memoryRetractions = loadInitialMemoryRetractions(cb)
		if needles := MemoryRetractionNeedles(memoryRetractions); len(needles) > 0 {
			conversation = redactConversationInterface(conversation, needles)
			DropSessionFactsMatching(sessionFacts, needles)
		}
		attachWS := ShouldAttachWorkingState(loopPromptProfile(cb), WorkingStateDisabled(), workingState)
		retractionsForPrompt := memoryRetractions
		if len(history) == 0 && executedTools == 0 {
			retractionsForPrompt = nil
		}
		conversation = applyPromptOverlays(conversation, workingState, attachWS, sessionFacts, retractionsForPrompt)
		// Compact only after every request-scoped overlay is present. Measuring
		// before WorkingState and memory retractions undercounted the actual send
		// and pushed the provider straight into another context-window retry.
		if transformed := h.TransformConversation(conversation); transformed != nil {
			conversation = transformed
		}
		// A host compactor may replace the system prompt to save space. Reattach
		// the live state afterwards so the final request keeps the current goal.
		conversation = applyPromptOverlays(conversation, workingState, attachWS, sessionFacts, retractionsForPrompt)
		if pressure, ok := cb.(ContextWindowPressure); ok && pressure.ContextCompactStalled() {
			log.Printf("[agent-loop] compaction sealed on a full context window (iteration=%d)", iteration)
			return finish(LoopResult{Error: ErrContextWindowFull, Iterations: iteration, ToolCalls: totalToolCalls})
		}

		// Call LLM with tools via corelib/llm (streaming for real-time display).
		// Notify before every request, including the first: hosts flip the
		// assistant round into its streaming state here, and round one streams
		// tokens like any later round.
		if notifier, ok := cb.(LLMRoundNotifier); ok {
			notifier.OnLLMNewRound()
		}
		// The lookup reads are host work. They stay inside this iteration so a
		// one-iteration turn still reaches the model with both results present.
		conversation, historyDelta = runContentRetrievalHostSteps(cb, h, conversation, historyDelta, iteration, &totalToolCalls)
		llmRequestAttempts++
		ctx, finishLLMRequest, ctxErr := llmRequestContextForLoop(cb, iteration)
		if ctxErr != nil {
			// Coding installs the operation cancel before it waits for a
			// scheduler lease. A guide during that wait cancels the context
			// and the host returns the error before any attempt starts.
			// There is no delivery to classify. Continuing sends the
			// replacement; aborting here ends the turn as an integrity failure.
			if llmReplanAlreadyRequested(cb) {
				freeReplans++
				if freeReplans <= maxFreeReplansPerLoop {
					iteration--
				}
				continue
			}
			// The host declined to create the request context before any policy,
			// channel, manifest, or transport exists. Keep this failure visible as
			// one redacted pre-manifest lifecycle, without inventing a surface or
			// borrowing data from an earlier request.
			eventObserver := toolSurfaceEventObserverFor(cb)
			emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
			emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventTerminalReason, TerminalReason: ToolSurfaceIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
			return finish(LoopResult{Error: fmt.Sprintf("surface_integrity_failure: LLM request context failed: %v", ctxErr), Iterations: iteration, ToolCalls: totalToolCalls})
		}
		// Optional MoA: reference fan-out on a request-only clone, then aggregator stream.
		// K9: loop re-checks env kill switch so a host cannot bypass MACLAW_MOA=off.
		reqConversation := conversation
		aggCFG := cfg
		if host, ok := cb.(MoAHost); ok && moa.EnvAllows() {
			toolsSeen := moa.ConversationHasToolResults(conversation)
			if active, preset, progress := host.PrepareMoA(iteration, toolsSeen, moaFanoutsRan); active {
				onlyBefore := preset.OnlyBeforeFirstTool
				dec := moa.ShouldFanOut(corelib.MoAConfig{
					FanoutMaxIterations: preset.FanoutMaxIterations,
					OnlyBeforeFirstTool: &onlyBefore,
				}, corelib.MoAPresetConfig{Enabled: preset.Enabled}, iteration, moaFanoutsRan, toolsSeen)
				thisFanOut := false
				usableRefs := moa.CountUsableRefs(preset.References)
				if dec.Allow && usableRefs > 0 {
					// Optional daily-budget precheck (PR3): estimate against usable advisors only.
					if gate, ok := cb.(MoABudgetGate); ok {
						if allow, reason := gate.AllowMoAFanOut(usableRefs); !allow {
							log.Printf("[agent-loop] moa fan-out skipped by budget gate: %s", reason)
							if reason != "" {
								cb.OnProgress(reason)
							}
							dec.Allow = false
						}
					}
				}
				// Fan-out only when at least one usable advisor is configured.
				// Error placeholders among a mixed set still appear in private advice.
				if dec.Allow && usableRefs > 0 {
					if progress != "" {
						cb.OnProgress(progress)
					} else {
						cb.OnProgress(fmt.Sprintf("consulting %d models…", usableRefs))
					}
					fan := moaRunner.RunReferences(ctx, preset, conversation)
					// Account reference usage before aggregator (even if aggregator fails later).
					for _, call := range fan.Calls {
						if call.Usage == nil {
							continue
						}
						round := TurnUsageFromLLM(call.Config, call.Usage)
						usage.Add(round)
						if rec, ok := cb.(LLMUsageRecorder); ok && (round.InputTokens > 0 || round.OutputTokens > 0) {
							model := call.Config.Model
							if model == "" {
								model = usage.Model
							}
							if detail, ok := rec.(LLMUsageDetailReporter); ok {
								detail.OnLLMUsageDetail(round)
							}
							rec.OnLLMUsage(model, round.InputTokens, round.OutputTokens)
						}
					}
					if fan.Advice != "" {
						reqConversation = moa.InjectAdviceDeepCopy(conversation, fan.Advice)
					}
					moaFanoutsRan++
					thisFanOut = true
					moaLastRefOK = fan.RefOK
					moaLastRefFail = fan.RefFail
					moaLastRefTotal = len(preset.References)
					moa.RecordFanOut(preset.Name, fan.RefOK, fan.RefFail, fan.Duration)
					if fan.Progress != "" {
						cb.OnProgress(fan.Progress)
					}
					log.Printf("[agent-loop] moa fan-out preset=%s refs=%d ok=%d fail=%d ms=%d fanouts=%d reason=%s",
						preset.Name, len(preset.References), fan.RefOK, fan.RefFail, fan.Duration.Milliseconds(), moaFanoutsRan, dec.Reason)
				}
				// Aggregator config: use_primary follows GetLLMConfig (already in cfg); else fixed preset aggregator.
				if !preset.AggregatorUsePrimary {
					if strings.TrimSpace(preset.Aggregator.URL) != "" && strings.TrimSpace(preset.Aggregator.Model) != "" {
						aggCFG = preset.Aggregator
					}
				} else if preset.Raw.AggregatorMaxTokens > 0 {
					aggCFG.MaxOutputTokens = preset.Raw.AggregatorMaxTokens
				}
				route.Source = "moa"
				route.MoAPreset = preset.Name
				route.MoAFanouts = moaFanoutsRan
				route.MoAFanOut = thisFanOut
				// Prefer last completed fan-out counts for chip (ok/total); bare name when none yet.
				if moaLastRefTotal > 0 {
					route.MoAReferences = moaLastRefTotal
					route.MoARefOK = moaLastRefOK
					route.MoARefFailed = moaLastRefFail
				}
				if route.Reason == "" {
					route.Reason = "moa preset " + preset.Name
				} else if !strings.Contains(route.Reason, "moa=") {
					route.Reason = route.Reason + "; moa=" + preset.Name
				}
				route.Model = aggCFG.Model
				route.Provider = aggCFG.ProviderName
			}
		}

		// Apply the active route's timeout at the request boundary. This preserves
		// host-provided cancellation/tracing while making a tool-driven config
		// promotion effective immediately. The deadline bounds time-to-headers.
		// An SSE body that is already delivering tokens has no wall-clock cap.
		// It continues until the model finishes, the stream goes idle, or the
		// caller cancels.
		requestBaseCtx := ctx
		requestCtx, cancelRequestTimeout := llmRequestContextWithTimeout(requestBaseCtx, aggCFG)
		finishRequest := func(requestErr error) {
			cancelRequestTimeout()
			finishLLMRequest(requestErr)
		}
		// Policy acquisition happens before a manifest can exist, but it is still
		// part of attempting to create this request-owned surface. Keep its
		// lifecycle observable as a redacted integrity failure rather than letting
		// telemetry make the failed request look as if it never reached the owner.
		eventObserver := toolSurfaceEventObserverFor(cb)
		invocationPolicy, policyErr := toolSurfaceInvocationPolicyForRequest(cb, aggCFG, iteration)
		if policyErr != nil {
			emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
			emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventTerminalReason, TerminalReason: ToolSurfaceIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
			finishRequest(policyErr)
			return finish(LoopResult{Error: "surface_integrity_failure: " + policyErr.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
		}

		// A dynamic surface must be rendered at the concrete request boundary.
		// In particular, provider-bound aliases are request-local, so reuse of the
		// previous iteration's definitions would make a stale response executable.
		//
		// Correlation-capable hosts reserve their real transport channel before
		// rendering. That ordering is deliberately stricter than the legacy HTTP
		// compatibility path: a durable surface can then be published against the
		// exact live protocol/connection which will send it, rather than against a
		// config-derived approximation.
		executionContext := beginToolCallExecutionContext(cb, iteration)
		var requestChannel ToolSurfaceRequestChannel
		// A reservation becomes a lifecycle owner immediately, including failures
		// while its epoch/correlation, renderer or audit evidence is being checked.
		// Keep this closure ahead of those checks so every non-nil channel gets one
		// semantic terminal disposition rather than merely a transport Close.
		dispositionSent := false
		// Static S0.5 attempts have no reservation holder to receive a
		// disposition, but they still own a concrete receipt and must contribute
		// exactly one terminal metric. Reset this at every owner-visible static
		// send (initial request, stream fallback, or outer retry); no identity or
		// execution authority is derived from the flag.
		staticAttemptTerminalSent := false
		var staticAttemptManifest *ToolSurfaceEvent
		var boundSurfaceManifest *ToolSurfaceEvent
		disposeSurface := func(next ToolSurfaceDisposition) {
			if requestChannel == nil {
				if staticAttemptTerminalSent {
					return
				}
				staticAttemptTerminalSent = true
				if staticAttemptManifest != nil {
					emitToolSurfaceEvent(eventObserver, toolSurfaceTerminalEventFromManifest(*staticAttemptManifest, next))
					return
				}
				emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventTerminalReason, TerminalReason: ToolSurfaceIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
				return
			}
			if dispositionSent {
				return
			}
			dispositionSent = true
			if observer, ok := cb.(ToolSurfaceDispositionObserver); ok {
				observer.OnToolSurfaceDisposition(executionContext, next)
			}
			if boundSurfaceManifest != nil {
				emitToolSurfaceEvent(eventObserver, toolSurfaceTerminalEventFromManifest(*boundSurfaceManifest, next))
				return
			}
			// A pre-manifest reservation failure has no rendered surface to
			// correlate. Its diagnostic receipt is deliberately explicit about
			// that fact, while the terminal metric remains redacted and must not
			// borrow a stale/partial digest from a prior request.
			emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventTerminalReason, TerminalReason: next, FailureKind: ToolSurfaceFailureIntegrity})
		}
		// A receipt observer is diagnostic-only, but a correlation-bound channel
		// may fail before it can return a dispatch receipt (for example missing
		// audit evidence or renderer/correlation validation). Keep a single
		// request-local reporter so every reserved attempt produces one audit
		// record without allowing observers to influence lifecycle authority.
		receiptReported := false
		reportReceipt := func(receipt ToolSurfaceReceipt) {
			if receiptReported {
				return
			}
			receiptReported = true
			if observer := toolSurfaceReceiptObserverFor(cb); observer != nil {
				observer.OnToolSurfaceReceipt(receipt)
			}
			emitToolSurfaceReceiptEvents(eventObserver, receipt)
		}
		integrityFailureReceipt := func(err error) ToolSurfaceReceipt {
			failure := "surface_integrity_failure"
			if err != nil && strings.TrimSpace(err.Error()) != "" {
				failure += ": " + err.Error()
			}
			return ToolSurfaceReceipt{ReplacementMode: "replace", Failure: failure, FailureKind: ToolSurfaceFailureIntegrity, Handoff: ToolSurfaceHandoffNotStarted}
		}
		retirePreDispatchIntegrityFailure := func(err error) {
			reportReceipt(integrityFailureReceipt(err))
			disposeSurface(ToolSurfaceIntegrityFailure)
			if requestChannel != nil {
				requestChannel.Close(err)
			}
		}
		if channelProvider, ok := cb.(ToolSurfaceRequestChannelProvider); ok {
			channel, reserveErr := channelProvider.ReserveToolSurfaceRequestChannel(requestCtx, aggCFG)
			if reserveErr != nil {
				// No live channel / manifest exists, so this failure cannot carry a
				// tuple or digest. It is nevertheless a request-surface creation
				// failure and must close the redacted lifecycle exactly once.
				emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
				emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventTerminalReason, TerminalReason: ToolSurfaceIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
				finishRequest(reserveErr)
				return finish(LoopResult{Error: fmt.Sprintf("surface_integrity_failure: LLM request channel failed: %v", reserveErr), Iterations: iteration, ToolCalls: totalToolCalls})
			}
			if channel != nil {
				// A callback may implement the full composition shape yet return
				// nil,nil while its qualification is disabled. That is explicitly
				// the S0.5 compatibility path: it has no correlation-bound channel
				// and therefore must not be required to mint a dynamic epoch. Require
				// the epoch only once a real reservation exists and will publish a
				// bound surface.
				if strings.TrimSpace(executionContext.SurfaceEpoch) == "" {
					err := fmt.Errorf("bound tool surface epoch is required")
					requestChannel = channel
					retirePreDispatchIntegrityFailure(err)
					finishRequest(err)
					return finish(LoopResult{Error: err.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
				}
				provided := channel.ExecutionContext()
				provided.Protocol = strings.TrimSpace(provided.Protocol)
				provided.ConnectionID = strings.TrimSpace(provided.ConnectionID)
				if provided.Protocol == "" || provided.ConnectionID == "" {
					reserveErr = fmt.Errorf("tool surface channel correlation is required")
					requestChannel = channel
					retirePreDispatchIntegrityFailure(reserveErr)
					finishRequest(reserveErr)
					return finish(LoopResult{Error: reserveErr.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
				}
				provided.SurfaceEpoch = executionContext.SurfaceEpoch
				executionContext = provided
				requestChannel = channel
				if renderer, ok := cb.(BoundModelRequestToolSurfaceRenderer); ok {
					// A bound renderer has already published a durable, reservation-owned
					// surface.  Do not reuse the static compatibility path's permissive
					// filtering here: silently sending a subset would make the wire
					// receipt agree with a payload that no longer matches that published
					// surface.  The authorizer remains an execution gate, but it must
					// accept every published definition before this reservation may send.
					requiresPublicationProof := false
					if requirement, ok := requestChannel.(ToolSurfacePublicationProofRequirement); ok {
						requiresPublicationProof = requirement.RequiresPublishedBoundToolSurface()
					}
					if publisher, ok := cb.(PublishedBoundModelRequestToolSurfaceRenderer); ok {
						rendered := publisher.RenderPublishedBoundToolSurface(userText, iteration, executionContext)
						if !rendered.Published {
							failure := strings.TrimSpace(rendered.Failure)
							if failure == "" {
								failure = "correlation-bound renderer did not publish a surface"
							}
							err := fmt.Errorf("surface_integrity_failure: %s", failure)
							retirePreDispatchIntegrityFailure(err)
							finishRequest(err)
							return finish(LoopResult{Error: err.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
						}
						tools = rendered.Definitions
					} else if requiresPublicationProof {
						err := fmt.Errorf("surface_integrity_failure: correlation-bound request channel requires published surface proof")
						retirePreDispatchIntegrityFailure(err)
						finishRequest(err)
						return finish(LoopResult{Error: err.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
					} else {
						tools = renderer.BuildToolsForBoundModelRequest(userText, iteration, executionContext)
					}
					if err := validateBoundToolSurfaceAuthorization(cb, tools); err != nil {
						retirePreDispatchIntegrityFailure(err)
						finishRequest(err)
						return finish(LoopResult{Error: err.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
					}
				} else {
					err := fmt.Errorf("bound tool surface renderer is required")
					retirePreDispatchIntegrityFailure(err)
					finishRequest(err)
					return finish(LoopResult{Error: err.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
				}
			} else {
				// A host can implement the provider for a subset of reviewed
				// transports. nil,nil means this configuration remains on its
				// existing compatibility path; it must not be used to materialize
				// a correlation-bound dynamic surface.
				tools = buildToolsForModelRequest(cb, userText, iteration)
			}
		} else {
			tools = buildToolsForModelRequest(cb, userText, iteration)
		}
		// The renderer result is still callback-owned memory at this point. Freeze
		// it before *any* observer can run: input-breakdown telemetry precedes the
		// lifecycle manifest on the static path, and either observer may be
		// synchronous. Bound publication already happened above; this snapshot is
		// solely the immutable model-facing presentation of that published surface.
		// A static request uses the same rule so its later manifest and final wire
		// body cannot be changed by a diagnostic callback in between.
		// The OpenAI compatibility builder may reduce unsupported JSON-Schema
		// keywords for the configured provider. Freeze that same provider-visible
		// projection before creating the receipt manifest; otherwise the final
		// verifier would compare the rendered schema with a deliberately reduced
		// wire schema and block a request before it reaches the provider.
		if requestChannel == nil {
			tools = prepareToolsForToolSurfaceReceipt(aggCFG, tools)
		}
		frozenTools, freezeErr := freezeToolSurfaceDefinitions(tools)
		if freezeErr != nil {
			failureErr := fmt.Errorf("surface_integrity_failure: %w", freezeErr)
			if requestChannel != nil {
				retirePreDispatchIntegrityFailure(failureErr)
			} else {
				// There is no static manifest yet to project. Close the diagnostic
				// lifecycle explicitly with no digest, just as a manifest-construction
				// failure does, rather than letting a later request appear to settle it.
				emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
				emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventTerminalReason, TerminalReason: ToolSurfaceIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
			}
			finishRequest(failureErr)
			return finish(LoopResult{Error: failureErr.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
		}
		tools = frozenTools
		// A correlation-bound surface is never the static S0.5 compatibility
		// path: its renderer published a request-local dynamic surface against the
		// live reservation. It must therefore provide immutable *available* plan
		// evidence and a channel that accepts that exact record before any send.
		// Unavailable evidence is reserved exclusively for unbound static HTTP
		// requests; accepting it here would let a dynamic surface bypass its plan
		// / omission audit proof.
		var surfaceAuditEvidence ToolSurfacePlanEvidence
		if requestChannel != nil {
			provider, supported := cb.(ToolSurfaceAuditEvidenceProvider)
			if !supported {
				err := fmt.Errorf("surface_integrity_failure: correlation-bound request surface lacks audit evidence provider")
				retirePreDispatchIntegrityFailure(err)
				finishRequest(err)
				return finish(LoopResult{Error: err.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
			}
			surfaceAuditEvidence = provider.ToolSurfaceAuditEvidence(executionContext)
			if !surfaceAuditEvidence.Available {
				err := fmt.Errorf("surface_integrity_failure: correlation-bound request surface has unavailable audit evidence")
				retirePreDispatchIntegrityFailure(err)
				finishRequest(err)
				return finish(LoopResult{Error: err.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
			}
			// The provider may have assembled Omitted from a planner-owned slice.
			// Normalize and copy it before *any* manifest/event observer runs, then
			// use this one request-owned value for manifest, channel handoff and
			// post-dispatch receipt verification. Otherwise an observer could change
			// the provider-owned slice after the manifest is emitted and make the
			// same reservation disagree with its own final receipt.
			normalizedEvidence, normalizeErr := NormalizeToolSurfacePlanEvidence(surfaceAuditEvidence)
			if normalizeErr != nil {
				normalizeErr = fmt.Errorf("surface_integrity_failure: normalize correlation-bound audit evidence: %w", normalizeErr)
				retirePreDispatchIntegrityFailure(normalizeErr)
				finishRequest(normalizeErr)
				return finish(LoopResult{Error: normalizeErr.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
			}
			surfaceAuditEvidence = normalizedEvidence
			// The renderer has already published this durable, reservation-owned
			// surface and the holder just supplied its immutable plan evidence.
			// Emit the manifest before asking the channel to accept evidence so a
			// setter failure is still visible as “manifest created → integrity
			// failure → terminal”, rather than looking as if no surface existed.
			manifest, err := emitToolSurfaceManifestCreated(eventObserver, tools, invocationPolicy, surfaceAuditEvidence)
			if err != nil {
				retirePreDispatchIntegrityFailure(fmt.Errorf("surface_integrity_failure: manifest telemetry: %w", err))
				finishRequest(err)
				return finish(LoopResult{Error: err.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
			}
			boundSurfaceManifest = &manifest
			// A correlation-bound channel serializes its own final bytes. It must
			// atomically accept the manifest's audit evidence and host-owned policy
			// before it can write a frame. Separate setters allow an implementation
			// to observe a half-configured reservation between calls.
			preparationSetter, supported := requestChannel.(ToolSurfaceDispatchPreparationRequestChannel)
			if !supported {
				err := fmt.Errorf("surface_integrity_failure: correlation-bound request channel cannot atomically carry dispatch preparation")
				retirePreDispatchIntegrityFailure(err)
				finishRequest(err)
				return finish(LoopResult{Error: err.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
			}
			if err := preparationSetter.SetToolSurfaceDispatchPreparation(ToolSurfaceDispatchPreparation{AuditEvidence: surfaceAuditEvidence, InvocationPolicy: invocationPolicy}); err != nil {
				retirePreDispatchIntegrityFailure(err)
				finishRequest(err)
				return finish(LoopResult{Error: err.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
			}
		}
		// BuildTools can publish installed tools and rewrite the turn directory
		// after the prompt was first copied. Pick that up before the outbound
		// reminder, while this slice still shares the host's system message.
		// Adopt only a genuine host-side rewrite: the loop overlays (working
		// state, session facts, retractions) and a mid-turn petition prompt
		// live in this same system message, so an unchanged host prompt must
		// keep them instead of resetting to the bare host copy. When the host
		// did rewrite, the overlays are re-derived on the new base.
		if rendered := cb.BuildSystemPrompt(userText, isFirstTurn); rendered != "" && rendered != syncedHostPrompt {
			replaceConversationSystemPrompt(conversation, rendered)
			conversation = applyPromptOverlays(conversation, workingState, attachWS, sessionFacts, retractionsForPrompt)
			syncedHostPrompt = rendered
		}
		// The contract reminder is outbound only. conversation keeps the prompt the
		// host built; the next iteration replaces this block instead of stacking it.
		// outboundBase stays unlifted so a retry that rebuilds the tool list can
		// lift against that list instead of the first attempt's wording.
		outboundBase := withIterationContractReminder(cb, reqConversation)
		reqConversation = liftExpiredDirectoryHolds(cb, outboundBase, tools)
		// Input accounting is an audit of the request about to leave the host, not
		// of the broad BuildTools compatibility inventory held before rendering.
		// Request-local renderers may remove legacy entries or mint governed
		// aliases, so sampling before this line reports a ghost surface and makes
		// routing/cost telemetry disagree with the model's actual definitions.
		inputBreakdown := observeLoopInputBreakdown(cb, reqConversation, tools)
		if reporter, ok := cb.(ContextWindowUsageReporter); ok {
			// The fill reuses the breakdown's per-definition tool estimate so
			// the published buckets sum to the fill exactly — a second
			// whole-list marshal would differ by its JSON separators and show
			// up as a phantom 其他 row on the capacity card.
			reporter.ReportContextWindowUsage(
				inputBreakdown.TotalEstimatedTokens,
				aggCFG.EffectiveContextTokens(),
				true,
			)
		}

		// Capture the epoch at the actual request boundary. A retry below is a
		// distinct model request and therefore receives a distinct epoch too.
		attemptObserver, observesAttempts := cb.(ToolSurfaceAttemptObserver)
		containAmbiguousDelivery := false
		if containment, ok := cb.(ToolSurfaceAmbiguousDeliveryContainment); ok {
			containAmbiguousDelivery = containment.ContainToolSurfaceAmbiguousDelivery()
		}
		attemptStarted := false
		attemptFinished := false
		// A reserved channel owns both a transport lifetime and a semantic
		// surface lifetime. The former ends at channel.Close; the latter must be
		// explicitly disposed after the loop decides what happened to the
		// response. Keep this per-request closure local so retries/successors
		// cannot accidentally settle a predecessor context.
		startAttempt := func() {
			if requestChannel == nil {
				staticAttemptTerminalSent = false
			}
			attemptStarted = true
			attemptFinished = false
			if observesAttempts {
				attemptObserver.OnToolSurfaceAttemptStarted(executionContext)
			}
		}
		finishAttempt := func(delivery ToolSurfaceDeliveryState) {
			if !attemptStarted || attemptFinished {
				return
			}
			attemptFinished = true
			if observesAttempts {
				attemptObserver.OnToolSurfaceAttemptFinished(executionContext, delivery)
			}
		}
		// Verify the exact final HTTP body at RoundTrip time. This is stricter
		// than observing the renderer output: provider adapters are free to
		// translate envelopes, but they may not silently drop, retain, append, or
		// rename definitions. The wrapper is request-local so no receipt can be
		// inherited by a retry or successor surface. Correlation-bound channels
		// must provide the same verification inside their single-request Do
		// ownership boundary; no current production callback materializes that
		// path while qualification remains disabled.
		var receiptClient *http.Client
		if requestChannel == nil {
			lifecycle, receiptErr := newToolSurfaceReceiptHTTPClientWithFrozenDefinitions(httpClient, tools, invocationPolicy, ToolSurfacePlanEvidence{}, toolSurfaceLifecycleReceiptObserverFor(cb), eventObserver)
			if receiptErr != nil {
				finishRequest(receiptErr)
				return finish(LoopResult{Error: receiptErr.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
			}
			receiptClient = lifecycle.client
			staticAttemptManifest = &lifecycle.manifest
			// The lifecycle snapshot was frozen before its manifest was emitted.
			// Continue with that same request-owned surface so a synchronous event
			// observer cannot mutate callback-owned definitions between telemetry
			// creation and JSON serialization.
			tools = lifecycle.definitions
		}
		startAttempt()
		var resp *llm.Response
		var err error
		if requestChannel != nil {
			// A reserved channel is one request attempt. It owns no transparent
			// fallback/retry/reconnect successor; RunLoop must reserve a fresh
			// channel before rendering any successor request surface.
			// A correlation-bound channel owns its wire framing and is therefore
			// responsible for verifying the same manifest/receipt contract before
			// it writes request bytes. Current production qualification keeps that
			// path disabled; the compatibility path below is verified directly.
			verifiedChannel, verified := requestChannel.(VerifiedToolSurfaceRequestChannel)
			if !verified {
				err = fmt.Errorf("surface_integrity_failure: correlation-bound request channel must return a verified dispatch")
				reportReceipt(integrityFailureReceipt(err))
				disposeSurface(ToolSurfaceIntegrityFailure)
				requestChannel.Close(err)
			} else {
				// A channel owns serialization, and an SDK/adapter may mutate the
				// slice it receives while preparing its final frame. Keep RunLoop's
				// frozen rendered surface separate from that channel-owned input:
				// otherwise a channel could change definitions, create a matching
				// receipt for the changed payload, and have the post-dispatch verifier
				// accidentally hash those same changed maps. The retained `tools`
				// snapshot is the only baseline accepted for bind authority.
				channelTools, cloneErr := freezeToolSurfaceDefinitions(tools)
				if cloneErr != nil {
					err = fmt.Errorf("surface_integrity_failure: %w", cloneErr)
					reportReceipt(integrityFailureReceipt(err))
					disposeSurface(ToolSurfaceIntegrityFailure)
					requestChannel.Close(err)
				} else {
					dispatch, dispatchErr := verifiedChannel.DoVerified(requestCtx, reqConversation, channelTools, streamOnToken, true)
					// DoVerified is the only qualified correlation-bound dispatch
					// seam, so even a broken channel must leave one explicit receipt
					// record.  Reporting a zero value here would make a reserved,
					// attempted dispatch indistinguishable from an observer omission;
					// it also violates the pre-dispatch integrity ledger's requirement
					// for a no-digest failure receipt.  A non-zero receipt remains
					// diagnostic evidence and is verified below before it can bind.
					if dispatch.Receipt == (ToolSurfaceReceipt{}) {
						// Without the required receipt we also lack the only
						// trustworthy handoff state.  Treat it as ambiguous rather
						// than claiming that bytes were not sent: DoVerified could
						// have failed after a write but before it assembled its
						// result. The integrity failure still retires the surface.
						missingReceipt := integrityFailureReceipt(fmt.Errorf("verified dispatch returned no receipt"))
						missingReceipt.Handoff = ToolSurfaceHandoffAmbiguous
						reportReceipt(missingReceipt)
					} else {
						reportReceipt(dispatch.Receipt)
					}
					if receiptErr := VerifyToolSurfaceReceiptForRenderedToolsWithAuditEvidence(tools, invocationPolicy, surfaceAuditEvidence, dispatch.Receipt); receiptErr != nil {
						err = receiptErr
						disposeSurface(ToolSurfaceIntegrityFailure)
						requestChannel.Close(err)
					} else if dispatch.Receipt.Handoff == ToolSurfaceHandoffAmbiguous {
						resp, err = dispatch.Response, dispatchErr
						if err == nil {
							err = fmt.Errorf("transport handoff is ambiguous without a transport error")
						}
						requestChannel.Close(err)
					} else if dispatch.Receipt.Handoff != ToolSurfaceHandoffStarted {
						err = fmt.Errorf("surface_integrity_failure: verified dispatch did not start transport handoff")
						disposeSurface(ToolSurfaceIntegrityFailure)
						requestChannel.Close(err)
					} else if dispatch.Response == nil && dispatchErr == nil {
						// A channel that claims a verified, started dispatch must return
						// either the response it owns or the transport/read error that
						// prevented one. Treat nil,nil as a broken dispatch contract,
						// never as a bindable response (or a later nil dereference).
						err = fmt.Errorf("surface_integrity_failure: verified dispatch started without response or error")
						disposeSurface(ToolSurfaceIntegrityFailure)
						requestChannel.Close(err)
					} else {
						resp, err = dispatch.Response, dispatchErr
						requestChannel.Close(err)
					}
				}
			}
		} else {
			resp, err = doLLMRequestWithToolsStreamWithBeforeFallback(requestCtx, aggCFG, reqConversation, tools, invocationPolicy, receiptClient, streamOnToken, func() (toolSurfaceFallbackPreparation, error) {
				// The streaming attempt has begun but did not produce a consumable
				// response. A compatibility host must quarantine its static belt before
				// a fallback could render a same-named successor surface.
				// finishAttempt and disposeSurface each run once. A steer that is
				// already visible is host_steered, so the resident belt stays listed
				// and this attempt's only terminal is the steer, not a transport failure.
				delivery := ToolSurfaceAmbiguousDelivery
				terminal := ToolSurfaceTransportFailure
				if llmReplanAlreadyRequested(cb) {
					delivery = ToolSurfaceHostSteered
					terminal = ToolSurfaceSteered
				}
				finishAttempt(delivery)
				disposeSurface(terminal)
				if containAmbiguousDelivery {
					return toolSurfaceFallbackPreparation{}, errToolSurfaceFallbackSuppressed
				}
				// The predecessor is already terminal. From this point forward any
				// failure belongs to a prospective successor and must never reuse
				// the predecessor manifest or terminal projection.
				staticAttemptManifest = nil
				staticAttemptTerminalSent = false
				successorPolicy, successorPolicyErr := toolSurfaceInvocationPolicyForRequest(cb, aggCFG, iteration)
				if successorPolicyErr != nil {
					preparationErr := fmt.Errorf("surface_integrity_failure: successor invocation policy: %w", successorPolicyErr)
					emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
					emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventTerminalReason, TerminalReason: ToolSurfaceIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
					staticAttemptTerminalSent = true
					return toolSurfaceFallbackPreparation{}, preparationErr
				}
				// A fallback is another real outbound request. Do not retain the
				// predecessor's policy snapshot: hosts may have changed an
				// explicit choice/parallel control while the stream was failing.
				invocationPolicy = successorPolicy
				// The fallback is a new outbound request. Advance its execution
				// epoch before rendering its replacement surface, exactly as the
				// initial request does. Rendering first leaves a window in which a
				// callback has installed successor definitions but still accepts a
				// delayed predecessor response under the old epoch.
				executionContext = beginToolCallExecutionContext(cb, iteration)
				tools = prepareToolsForToolSurfaceReceipt(aggCFG, buildToolsForModelRequest(cb, userText, iteration))
				lifecycle, rebuildErr := newToolSurfaceReceiptHTTPClientWithLifecycleEvents(httpClient, tools, invocationPolicy, ToolSurfacePlanEvidence{}, toolSurfaceLifecycleReceiptObserverFor(cb), eventObserver)
				if rebuildErr != nil {
					// The lifecycle emitted its own redacted pre-manifest integrity
					// terminal. Do not let the outer error path relabel it as a
					// transport failure or attach the predecessor manifest.
					staticAttemptTerminalSent = true
					return toolSurfaceFallbackPreparation{}, fmt.Errorf("surface_integrity_failure: successor lifecycle: %w", rebuildErr)
				}
				receiptClient = lifecycle.client
				staticAttemptManifest = &lifecycle.manifest
				tools = lifecycle.definitions
				// The non-stream fallback is a new request, even though it reuses the
				// same conversation. Lift from the unlifted base so a rebuilt tool
				// list is not stuck with the failed attempt's call order.
				reqConversation = liftExpiredDirectoryHolds(cb, outboundBase, tools)
				refreshOutboundSystemPrompt(cb, conversation, reqConversation, userText, isFirstTurn)
				observeLoopInputBreakdown(cb, reqConversation, tools)
				startAttempt()
				return toolSurfaceFallbackPreparation{
					Definitions:      tools,
					HTTPClient:       receiptClient,
					InvocationPolicy: invocationPolicy,
				}, nil
			})
		}
		// A host may cancel just this request because new live user steering
		// arrived. Finish the attempt before continuing. This covers a response
		// that won the race and came back with err == nil: the error arm below
		// has not recorded a delivery, and leaving the started attempt unfinished
		// is the case a later ambiguous classification would quarantine.
		// TransformConversation on the next iteration appends the steering message.
		if llmReplanAlreadyRequested(cb) {
			finishAttempt(ToolSurfaceHostSteered)
			disposeSurface(ToolSurfaceSteered)
			finishRequest(err)
			// Steering replaces this interrupted model attempt; it must not spend
			// one of the task's reasoning iterations (especially when maxIter=1).
			freeReplans++
			if freeReplans <= maxFreeReplansPerLoop {
				iteration--
			}
			continue
		}
		if err != nil {
			resp = dropUncommittedTransientStreamPartial(resp, err)
			finishAttempt(llmAttemptDeliveryForError(cb, containAmbiguousDelivery, resp, err))
		}
		// Desktop finishes the replannable operation by cancelling its context.
		// That happens below, before an empty reply is recovered, so a later
		// Err() is not by itself a user stop. Remember a cancel that was already
		// present.
		hostCanceledBeforeFinish := false
		if err != nil {
			disposeSurface(ToolSurfaceTransportFailure)
			// Retry with exponential backoff for transient errors (502/503/504,
			// 429, timeout, network, OAuth token-validation 401/403). SubAgent
			// tasks should be resilient to brief API outages and short-lived
			// auth glitches.
			// A partial streamed response has already been rendered. Retrying it
			// would duplicate that visible output in the same assistant message.
			// Containment still blocks that case, and any other failure whose
			// delivery is ambiguous. A definitive gateway rejection has no model
			// payload, so the same task waits and sends again.
			// A dead requestCtx is the route deadline, not host cancellation.
			// The loop below installs a fresh deadline for that attempt. Host
			// cancellation stays on requestBaseCtx and must not start another send.
			canRetry := requestChannel == nil && resp == nil && requestBaseCtx.Err() == nil &&
				(!containAmbiguousDelivery || gatewayRejectedLLMFailure(resp, err))
			didAuthRefresh := false
			// A fatal denial ends the turn. A period quota with a clock, a 5xx,
			// or a dropped connection keeps an ordinary turn open and calls
			// the model again. Coding compatibility retries resend the full
			// prompt, so those stay on the exponential schedule and stop
			// once that budget is spent.
			continuation := llmContinuationBudget{fastOnly: containAmbiguousDelivery}
			if src, ok := cb.(LLMRetryWindowSource); ok {
				continuation.window = src.LLMRetryWindow()
			}
			for canRetry && err != nil {
				// A stop or steer during the previous send must not flash another
				// countdown. The context can already be done while canRetry, which
				// was captured before this loop, is still true.
				if replanner, ok := cb.(LLMReplanAware); ok && replanner.LLMReplanRequested() {
					break
				}
				if requestBaseCtx.Err() != nil || cb.ShouldStop() {
					log.Printf("[agent-loop] LLM request cancelled err=%v request_ctx_err=%v should_stop=%v iteration=%d phase=retry_gate", err, requestBaseCtx.Err(), cb.ShouldStop(), iteration)
					finishRequest(err)
					return finish(LoopResult{Error: "cancelled during LLM retry", Err: err, Iterations: iteration, ToolCalls: totalToolCalls})
				}
				// canRetry is the gate for the first failure. A later attempt can
				// come back with a partial payload or a denial that backoff will
				// not fix. Stop there instead of resending the prompt.
				if containAmbiguousDelivery && !gatewayRejectedLLMFailure(resp, err) {
					break
				}
				rotated := false
				// Reactive OAuth/SSO 401 refresh: attempt one forced credential
				// refresh before consulting continuation.next, which treats
				// plain HTTP 401 as non-retryable for static API keys.
				if !didAuthRefresh && (llm.IsTransientTokenValidationError(err) || (isOAuthOrSSOAuthType(cfg.AuthType) && llm.IsOAuthAuthRetryError(err))) {
					didAuthRefresh = true
					if refresher, ok := cb.(LLMAuthRefresh); ok {
						if next, didRotate := refresher.RefreshLLMAuth(requestBaseCtx); didRotate {
							cfg = applyRefreshedLLMAuth(cfg, next)
							aggCFG = applyRefreshedLLMAuth(aggCFG, next)
							rotated = true
							cb.OnProgress(LLMRetryAuthRefreshStatus())
						}
					}
				}
				var backoff time.Duration
				var kind llmContinueKind
				// A 503 keep-going wait used to resend the model this turn
				// started with. Read the saved selection once here, and once
				// more when the retry is actually sent. The sleep itself does
				// not watch it. The fast/keep-going budget is for one endpoint.
				// Once it is spent, a saved-model change still gets one attempt,
				// because that is a different service rather than another wait
				// on the dead one.
				switchedSelection := false
				var switchedFrom corelib.MaclawLLMConfig
				haveSwitch := false
				if !rotated {
					backoff, kind = continuation.next(err, time.Now())
					if kind == llmContinueStop {
						before := cfg
						if !adoptRefreshedLLMSelection(cb, &cfg, &aggCFG) {
							break
						}
						rotated = true
						switchedSelection = true
						rememberLLMSwitch(before, cfg, &switchedFrom, &haveSwitch)
					}
				} else {
					continuation.fast++
				}
				if !rotated && llm.ProviderFailoverEligible(err) {
					if fo, ok := cb.(LLMProviderFailover); ok {
						if next, changed := fo.FailoverLLMProvider(requestCtx, cfg, err); changed && LLMSelectionChanged(cfg, next) {
							if status := llmErrStatus(err); status > 0 {
								log.Printf("[agent-loop] provider %q unavailable (status %d), failing over to %q", cfg.ProviderName, status, next.ProviderName)
							} else {
								log.Printf("[agent-loop] provider %q transport failure, failing over to %q", cfg.ProviderName, next.ProviderName)
							}
							rememberLLMSwitch(cfg, next, &switchedFrom, &haveSwitch)
							cfg = next
							aggCFG = next
							rotated = true
							switchedSelection = true
						} else if changed {
							log.Printf("[agent-loop] failover from %q did not change the model endpoint", cfg.ProviderName)
						}
					}
				}
				if !rotated {
					before := cfg
					if adoptRefreshedLLMSelection(cb, &cfg, &aggCFG) {
						rotated = true
						switchedSelection = true
						rememberLLMSwitch(before, cfg, &switchedFrom, &haveSwitch)
					}
				}
				if rotated {
					backoff = 0
				}
				if backoff > 0 {
					switch kind {
					case llmContinuePeriod:
						log.Printf("[agent-loop] period quota exhausted, continuing this task in %s: %v", backoff, err)
						cb.OnProgress(llmRetryLiveStatus(fmt.Sprintf("Hub 服务额度约 %s 后恢复，到时继续当前任务。", formatContinuationWait(backoff))))
					case llmContinueKeepGoing:
						log.Printf("[agent-loop] transient LLM error, continuing this task in %s: %v", backoff, err)
						// 重试 5/5 is followed by 第 6 次. Restarting at 1 looks like a new wait.
						cb.OnProgress(llmRetryKeepGoingStatusWithReason(continuationAttempt(continuation.fast, continuation.extra), backoff, LLMRetryReason(err)))
					default:
						log.Printf("[agent-loop] LLM error (attempt %d/%d), retrying in %s: %v", continuation.fast, maxLLMRetries, backoff, err)
						cb.OnProgress(LLMRetryWaitStatusWithReason(continuation.fast, maxLLMRetries, backoff, llm.IsTransientTokenValidationError(err), LLMRetryReason(err)))
					}
				} else if switchedSelection {
					log.Printf("[agent-loop] retrying immediately on the current model %q (attempt %d/%d)", cfg.Model, continuation.fast, maxLLMRetries)
				} else if didAuthRefresh {
					log.Printf("[agent-loop] LLM token-validation error, retrying immediately after credential refresh (attempt %d/%d): %v", continuation.fast, maxLLMRetries, err)
				} else {
					log.Printf("[agent-loop] retrying immediately (attempt %d/%d): %v", continuation.fast, maxLLMRetries, err)
				}
				interruptedForReplan := false
				// The HTTP call has already finished. Holding a foreground
				// scheduler slot through the sleep blocks every background
				// model request, because those run only while no foreground
				// slot is taken. Park for the wait and take the slot back
				// immediately before the next send.
				parkedRetryLease := false
				if backoff > 0 {
					parkedRetryLease = parkLLMRetryLease(cb)
					// A live steer can arrive while the loop is backing off from a
					// transient provider error. Poll the replan revision so the user does
					// not wait out the backoff and then watch stale context retry first.
					// Host cancellation is a context signal, so it wakes this wait
					// directly instead of waiting for the next ShouldStop poll.
					deadline := time.NewTimer(backoff)
					ticker := time.NewTicker(50 * time.Millisecond)
				waitBackoff:
					for {
						select {
						case <-deadline.C:
							break waitBackoff
						case <-requestBaseCtx.Done():
							break waitBackoff
						case <-ticker.C:
							if replanner, ok := cb.(LLMReplanAware); ok && replanner.LLMReplanRequested() {
								interruptedForReplan = true
								break waitBackoff
							}
							if cb.ShouldStop() {
								break waitBackoff
							}
						}
					}
					if !deadline.Stop() {
						select {
						case <-deadline.C:
						default:
						}
					}
					ticker.Stop()
				}
				// Steering cancels this operation context and raises the replan
				// flag together. The context wake is not always a stop: accept
				// the steer before that wake ends the turn.
				if !interruptedForReplan {
					if replanner, ok := cb.(LLMReplanAware); ok && replanner.LLMReplanRequested() {
						interruptedForReplan = true
					}
				}
				if interruptedForReplan {
					break
				}
				if requestBaseCtx.Err() != nil || cb.ShouldStop() {
					log.Printf("[agent-loop] LLM request cancelled err=%v request_ctx_err=%v should_stop=%v iteration=%d phase=retry_wait", err, requestBaseCtx.Err(), cb.ShouldStop(), iteration)
					// The previous request was already retired. Disposing here would
					// settle that request twice. No successor manifest or transport
					// handoff exists yet. A parked scheduler slot stays parked;
					// finishRequest releases it.
					finishRequest(err)
					return finish(LoopResult{Error: "cancelled during LLM retry", Err: err, Iterations: iteration, ToolCalls: totalToolCalls})
				}
				if parkedRetryLease {
					if resumeErr := resumeLLMRetryLease(cb, requestBaseCtx); resumeErr != nil {
						// Taking the slot back waits on the scheduler. A steer
						// during that wait cancels this operation and raises the
						// replan flag together. Honor the steer before treating
						// the wake as a user stop.
						if replanner, ok := cb.(LLMReplanAware); ok && replanner.LLMReplanRequested() {
							break
						}
						if requestBaseCtx.Err() != nil || cb.ShouldStop() {
							log.Printf("[agent-loop] LLM request cancelled err=%v request_ctx_err=%v should_stop=%v iteration=%d phase=retry_resume", err, requestBaseCtx.Err(), cb.ShouldStop(), iteration)
							finishRequest(err)
							return finish(LoopResult{Error: "cancelled during LLM retry", Err: err, Iterations: iteration, ToolCalls: totalToolCalls})
						}
						err = resumeErr
						break
					}
				}
				if replanner, ok := cb.(LLMReplanAware); ok && replanner.LLMReplanRequested() {
					break
				}
				if requestBaseCtx.Err() != nil || cb.ShouldStop() {
					log.Printf("[agent-loop] LLM request cancelled err=%v request_ctx_err=%v should_stop=%v iteration=%d phase=before_send", err, requestBaseCtx.Err(), cb.ShouldStop(), iteration)
					finishRequest(err)
					return finish(LoopResult{Error: "cancelled during LLM retry", Err: err, Iterations: iteration, ToolCalls: totalToolCalls})
				}
				// The wait does not watch the saved model. If this attempt already
				// adopted the new selection, the send uses that. Otherwise read
				// once here, which is also the read that covers a switch during
				// the countdown.
				if !switchedSelection {
					before := cfg
					if adoptRefreshedLLMSelection(cb, &cfg, &aggCFG) {
						rotated = true
						rememberLLMSwitch(before, cfg, &switchedFrom, &haveSwitch)
					}
				}
				if haveSwitch {
					route.Model = cfg.Model
					route.Provider = cfg.ProviderName
					usage.Model = cfg.Model
					usage.Provider = cfg.ProviderName
					consecutiveEmpty = 0
					consecutiveTruncatedEmpty = 0
					conversation = sanitizeConversationForModelSwitch(conversation)
					outboundBase = sanitizeConversationForModelSwitch(outboundBase)
					reqConversation = sanitizeConversationForModelSwitch(reqConversation)
				}
				// A retry is a fresh HTTP operation, so it gets a fresh deadline from
				// the active route. In particular, do not reuse an already-expired
				// request context after a genuine route timeout.
				cancelRequestTimeout()
				requestCtx, cancelRequestTimeout = llmRequestContextWithTimeout(requestBaseCtx, aggCFG)
				// The previous wire attempt was already retired: the stream predecessor
				// before this loop, and each failed retry at the end of its own
				// iteration. Clear that projection before preparing the successor so
				// a pre-send failure cannot emit a second terminal for the old manifest.
				staticAttemptManifest = nil
				// Like the stream fallback, an outer retry owns a successor
				// request. Issue its epoch before the renderer replaces callback
				// state, so old responses become stale before any successor
				// definitions are visible to execution admission.
				executionContext = beginToolCallExecutionContext(cb, iteration)
				tools = prepareToolsForToolSurfaceReceipt(aggCFG, buildToolsForModelRequest(cb, userText, iteration))
				retryPolicy, retryPolicyErr := toolSurfaceInvocationPolicyForRequest(cb, aggCFG, iteration)
				if retryPolicyErr != nil {
					err = fmt.Errorf("surface_integrity_failure: %w", retryPolicyErr)
					emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
					emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventTerminalReason, TerminalReason: ToolSurfaceIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
					staticAttemptTerminalSent = true
					break
				}
				// An outer retry is a fresh owner-visible request; its policy is
				// fetched and frozen independently of the retired predecessor.
				invocationPolicy = retryPolicy
				// This retry is a new outbound request. Freeze its renderer output
				// before input accounting can synchronously observe/mutate callback
				// state; the later manifest and wire payload must describe this exact
				// retry-owned snapshot.
				frozenRetryTools, freezeErr := freezeToolSurfaceDefinitions(tools)
				if freezeErr != nil {
					err = fmt.Errorf("surface_integrity_failure: %w", freezeErr)
					emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
					emitToolSurfaceEvent(eventObserver, ToolSurfaceEvent{Kind: ToolSurfaceEventTerminalReason, TerminalReason: ToolSurfaceIntegrityFailure, FailureKind: ToolSurfaceFailureIntegrity})
					// No retry request was started and no manifest exists. Mark this
					// request slot terminal so the common outer error path cannot add
					// a transport-failure terminal for a predecessor projection.
					staticAttemptTerminalSent = true
					break
				}
				tools = frozenRetryTools
				// Each outer retry is a separate model request and can receive a
				// different request-local surface. Lift from the unlifted base,
				// then record the directory rewritten while its tools were rebuilt.
				reqConversation = liftExpiredDirectoryHolds(cb, outboundBase, tools)
				refreshOutboundSystemPrompt(cb, conversation, reqConversation, userText, isFirstTurn)
				observeLoopInputBreakdown(cb, reqConversation, tools)
				lifecycle, lifecycleErr := newToolSurfaceReceiptHTTPClientWithFrozenDefinitions(httpClient, tools, invocationPolicy, ToolSurfacePlanEvidence{}, toolSurfaceLifecycleReceiptObserverFor(cb), eventObserver)
				if lifecycleErr != nil {
					err = lifecycleErr
					// lifecycle already emitted its pre-manifest integrity terminal;
					// no actual transport attempt started here.
					staticAttemptTerminalSent = true
				} else {
					receiptClient = lifecycle.client
					staticAttemptManifest = &lifecycle.manifest
					tools = lifecycle.definitions
					startAttempt()
					// The countdown described the sleep, which is over. Say the
					// request is in flight before this call, or a long route
					// timeout keeps showing "32 秒后继续".
					if backoff > 0 || rotated {
						attemptN := continuationAttempt(continuation.fast, continuation.extra)
						if haveSwitch {
							if text, ok := LLMRetrySwitchedInFlightStatus(attemptN, switchedFrom, cfg); ok {
								cb.OnProgress(text)
							} else {
								cb.OnProgress(LLMRetryInFlightStatus(attemptN))
							}
						} else {
							cb.OnProgress(LLMRetryInFlightStatus(attemptN))
						}
					}
					// Replace the predecessor error here. Gating this call on
					// err == nil skips the request, and every later attempt only sleeps.
					resp, err = doLLMRequestWithTools(requestCtx, aggCFG, reqConversation, tools, invocationPolicy, receiptClient)
				}
				if err != nil {
					resp = dropUncommittedTransientStreamPartial(resp, err)
					finishAttempt(llmAttemptDeliveryForError(cb, containAmbiguousDelivery, resp, err))
					// This send owns a manifest. Retire it before the next attempt
					// clears the projection. The post-loop dispose only runs when
					// the whole retry sequence fails, so a later success would
					// otherwise leave the failed send without a terminal. A pre-send
					// failure already marked this slot terminal, and this call is then
					// a no-op. A steer already discarded the send: its one terminal
					// is the steer. Recording transport failure here would consume
					// that slot, and the later steered dispose would not run.
					if llmReplanAlreadyRequested(cb) {
						disposeSurface(ToolSurfaceSteered)
					} else {
						disposeSurface(ToolSurfaceTransportFailure)
					}
				}
			}
			// A retry can also return a completed response after the steer flag is
			// set. finishAttempt is once-only: the error arm above already
			// closed a failed send, and this closes the 200 that replaced it.
			if llmReplanAlreadyRequested(cb) {
				finishAttempt(ToolSurfaceHostSteered)
				disposeSurface(ToolSurfaceSteered)
				finishRequest(err)
				freeReplans++
				if freeReplans <= maxFreeReplansPerLoop {
					iteration--
				}
				continue
			}
			// The in-flight retry can end as a parse or transport error after the
			// operation context is already canceled. That is a stop, not a failed
			// model call, and it must not start another countdown.
			if err != nil && (requestBaseCtx.Err() != nil || cb.ShouldStop()) {
				log.Printf("[agent-loop] LLM request cancelled err=%v request_ctx_err=%v should_stop=%v iteration=%d phase=after_send", err, requestBaseCtx.Err(), cb.ShouldStop(), iteration)
				hostCanceledBeforeFinish = requestBaseCtx.Err() != nil
				finishRequest(err)
				// Carry what the model already said. A run that dies on a late
				// retry has usually done real work in earlier rounds — files
				// written, commands run — and reporting only the error turns
				// that into an empty turn the reader cannot pick up from.
				return finish(LoopResult{Text: StripThinkingTags(fallbackLoopText(lastDeliverableContent, lastNonEmptyContent)), Error: "cancelled during LLM retry", Err: err, Iterations: iteration, ToolCalls: totalToolCalls})
			}
			hostCanceledBeforeFinish = requestBaseCtx.Err() != nil
			finishRequest(err)
			if err != nil {
				// A model-output schema rejection is a recoverable defect of the
				// generated tool call, not an outage. Feed the validator's own
				// answer back so the model can re-emit a valid call; a long coding
				// task must not die on one malformed call. Bounded so a model that
				// cannot produce a valid call still ends on the ordinary error.
				if repairMsg, ok := toolOutputCorrectionPrompt(err, tools); ok && toolOutputRepairs < maxToolOutputRepairs && iteration+1 < maxIter && requestBaseCtx.Err() == nil && !cb.ShouldStop() {
					toolOutputRepairs++
					log.Printf("[agent-loop] upstream rejected the model's tool output (repair %d/%d); feeding the rejection back to the model: %v", toolOutputRepairs, maxToolOutputRepairs, err)
					conversation = append(conversation, map[string]interface{}{
						"role":    "user",
						"content": repairMsg,
					})
					historyDelta = append(historyDelta, HostUserEntry(repairMsg))
					continue
				}
				disposeSurface(ToolSurfaceTransportFailure)
				log.Printf("[agent-loop] LLM call failed iteration=%d: %v", iteration, err)
				// A tool-output rejection is a defect of the generated call,
				// and the upstream sentence names neither the tool the model
				// reached for nor the tools the request offered. Say both.
				userFacing := llm.UserFacingError(err)
				if toolMsg, ok := toolOutputUserFacingMessage(err, tools); ok {
					userFacing = toolMsg
				}
				return finish(LoopResult{Text: StripThinkingTags(fallbackLoopText(lastDeliverableContent, lastNonEmptyContent)), Error: fmt.Sprintf("LLM call failed: %s", userFacing), Err: err, Iterations: iteration, ToolCalls: totalToolCalls})
			}
		} else {
			// Every completed model-request path must provide either a consumable
			// response or an error. The correlation-bound channel enforces this at
			// its verified dispatch boundary; keep the same fail-closed invariant
			// here for static HTTP/SSE compatibility adapters as well.
			if responseErr := requireLLMDispatchResponse(resp); responseErr != nil {
				finishAttempt(ToolSurfaceAmbiguousDelivery)
				disposeSurface(ToolSurfaceIntegrityFailure)
				finishRequest(responseErr)
				return finish(LoopResult{Error: responseErr.Error(), Iterations: iteration, ToolCalls: totalToolCalls})
			}
			hostCanceledBeforeFinish = requestBaseCtx.Err() != nil
			finishRequest(nil)
		}
		// Cover steering that landed after the HTTP request completed but before
		// its response was committed as the visible answer. Close the started
		// attempt as host_steered. An unfinished attempt is the case a later
		// ambiguous classification would quarantine, and the tool calls in this
		// response stay on the discarded epoch.
		if llmReplanAlreadyRequested(cb) {
			finishAttempt(ToolSurfaceHostSteered)
			disposeSurface(ToolSurfaceSteered)
			freeReplans++
			if freeReplans <= maxFreeReplansPerLoop {
				iteration--
			}
			continue
		}
		// Account aggregator usage with aggregator config (sticky model → force after).
		var promptTokens int
		if resp != nil && resp.Usage != nil {
			round := TurnUsageFromLLM(aggCFG, resp.Usage)
			promptTokens = round.LastPromptTokens
			if promptTokens <= 0 {
				promptTokens = round.InputTokens
			}
			if resp.LocalCacheHit {
				// A client cache replay did not debit the grant again.
				round.CreditsDeducted = 0
				round.CreditsReported = false
			}
			usage.Add(round)
			// Prefer aggregator as the turn's primary model label (sticky first-write).
			if usage.Model == "" || usage.Requests == 1 || strings.TrimSpace(aggCFG.Model) != "" {
				// After first Add, Model may be a reference model — overwrite to aggregator for chip.
				if strings.TrimSpace(aggCFG.Model) != "" {
					usage.Model = aggCFG.Model
				}
				if strings.TrimSpace(aggCFG.ProviderName) != "" {
					usage.Provider = aggCFG.ProviderName
				}
			}
			if rec, ok := cb.(LLMUsageRecorder); ok && (round.InputTokens > 0 || round.OutputTokens > 0) {
				model := aggCFG.Model
				if model == "" {
					model = usage.Model
				}
				if detail, ok := rec.(LLMUsageDetailReporter); ok {
					detail.OnLLMUsageDetail(round)
				}
				rec.OnLLMUsage(model, round.InputTokens, round.OutputTokens)
			}
		}

		if len(resp.Choices) == 0 {
			// A parsed response with no choices was nevertheless consumed from this
			// concrete request. Record that fact before retiring its semantic
			// surface; otherwise attempt telemetry leaves a started request open and
			// can later be mistaken for an ambiguous delivery/successor candidate.
			finishAttempt(ToolSurfaceResponseConsumed)
			executionContext.ResponseID = strings.TrimSpace(resp.ResponseID)
			disposeSurface(ToolSurfaceResponseAbandoned)
			if h.OnEmptyResponse(iteration) {
				continue // hook says retry
			}
			return finish(LoopResult{Error: "LLM returned no choices", Iterations: iteration, ToolCalls: totalToolCalls})
		}
		// This response was normally returned to and consumed by the current loop
		// attempt. The state is still not provider correlation; it only lets a
		// compatibility observer distinguish this path from an ambiguous error.
		finishAttempt(ToolSurfaceResponseConsumed)

		// Bind every execution in this response to the provider correlation seen
		// at the request boundary. A dynamic host may fail closed when the
		// provider omitted it; ordinary stateless tools retain their existing
		// compatibility behavior.
		executionContext.ResponseID = strings.TrimSpace(resp.ResponseID)
		if binder, ok := cb.(ToolSurfaceResponseBinder); ok {
			if bindErr := binder.BindToolSurfaceResponse(executionContext); bindErr != nil {
				executionContext.ResponseBindingError = bindErr.Error()
				// A response whose trusted binding failed cannot authorize any tool
				// dispatch. Passing the error through to a dynamic executor is not
				// sufficient: a compatibility executor may not understand binding
				// metadata and could otherwise execute a call after this surface was
				// retired. Reject the whole response before any tool/history path.
				disposeSurface(ToolSurfaceResponseAbandoned)
				return finish(LoopResult{
					Error:      fmt.Sprintf("surface_integrity_failure: response binding failed: %v", bindErr),
					Iterations: iteration + 1,
					ToolCalls:  totalToolCalls,
				})
			}
		}

		choice := resp.Choices[0]
		reasoningContent := StripRolePrefixHallucinationLeading(choice.Message.ReasoningContent)
		appendLoopDisplayReasoning(&displayReasoning, reasoningContent)
		visibleContent := choice.Message.Content
		content := visibleContent
		// A tool-call turn keeps its thought in reasoning_content. Copying that
		// trace into content is what showed up as the chat reply. A parked
		// <think> block is the same kind of trace: only the provider channel
		// recorded before the peel was joined is an answer.
		content = promoteEmptyContentAnswer(content, reasoningContent, StripRolePrefixHallucinationLeading(llm.StripLeakedReasoningProtocol(choice.Message.ReasoningChannel)), len(choice.Message.ToolCalls), choice.Message.ThinkParked)
		content = StripRolePrefixHallucination(content)
		// A compatible provider can finish with tool_calls while the function
		// object is empty. Executing that name burns the no-progress breaker
		// and leaves a crash-recovery checkpoint even though nothing ran.
		// Drop those calls so a text answer is returned as text, and a blank
		// turn uses the empty-response recovery instead of a fake tool batch.
		// Reasoning copied in above is not that answer: a thinking-only payload
		// plus a nameless call must still take the empty-response path.
		blankBecauseNameless := false
		if kept, dropped := dropUnnamedToolCalls(choice.Message.ToolCalls); dropped > 0 {
			if len(kept) == 0 && !queryToolAlreadySucceeded(historyDelta, tools) {
				if call, ok := recoverSoleQueryToolCall(tools, choice.Message.ToolCalls, userText); ok {
					kept = []llm.ToolCall{call}
					// Visible text was empty. Do not send the thinking trace as
					// the tool-call message body; reasoning_content still carries it.
					if strings.TrimSpace(visibleContent) == "" {
						content = ""
					}
					log.Printf("[agent-loop] recovered nameless tool call as %s", call.Function.Name)
				}
			}
			if len(kept) != len(choice.Message.ToolCalls) {
				log.Printf("[agent-loop] dropped %d tool call(s) with an empty function name; remaining=%d", dropped, len(kept))
			}
			choice.Message.ToolCalls = kept
			if len(kept) == 0 && strings.TrimSpace(visibleContent) == "" {
				content = ""
				blankBecauseNameless = true
			}
		}
		// The free client shows the official OpenCode tool names. Map them onto
		// the Maclaw executors that the live weather-PDF run actually used.
		if openCodeFreeAgentRequest(aggCFG) {
			choice.Message.ToolCalls = rewriteOpenCodeAgentToolCallsForTurn(userText, choice.Message.ToolCalls)
		}
		if len(choice.Message.ToolCalls) > 0 && strings.TrimSpace(content) == strings.TrimSpace(reasoningContent) {
			content = ""
		}

		// A guide can land while this response is still being classified.
		// Truncation repair and invalid-argument recovery both replay the
		// discarded call: the repair writes a partial file, and both tell the
		// model to regenerate it. Drop the response before either runs.
		if llmReplanAlreadyRequested(cb) {
			disposeSurface(ToolSurfaceSteered)
			freeReplans++
			if freeReplans <= maxFreeReplansPerLoop {
				iteration--
			}
			continue
		}

		// An output-truncated turn that produced no content, no reasoning, and
		// no tool calls is not an "empty reply": the model burned its max_tokens
		// budget before it could write anything. Counting it as a consecutive
		// empty response burns the empty-response budget and hard-exits the run
		// after a few hits (BR-20261122-BA3620A60AA8 "被取消化"). Route it through
		// the same truncation recovery a cut tool call takes so the model is told
		// to continue with a smaller reply instead of the task being terminated.
		if len(choice.TruncatedToolNames) == 0 &&
			isOutputTruncationFinish(choice.FinishReason) &&
			strings.TrimSpace(content) == "" &&
			len(choice.Message.ToolCalls) == 0 {
			// A prompt that already fills the window did not run out of output
			// room. Appending a continuation makes the next request larger, and
			// counting it as an empty reply hard-exits after a few hits. Compact
			// first. A small prompt keeps the shorter-reply recovery below.
			if pressure, ok := cb.(ContextWindowPressure); ok && pressure.PromptFillsContextWindow(promptTokens) {
				disposeSurface(ToolSurfaceResponseAbandoned)
				if pressure.AbsorbContextOverflow(promptTokens) {
					log.Printf("[agent-loop] prompt fills context window (prompt_tokens=%d finish_reason=%q); compacting before the next send", promptTokens, choice.FinishReason)
					continue
				}
				log.Printf("[agent-loop] prompt fills context window and compaction cannot shrink it (prompt_tokens=%d)", promptTokens)
				return finish(LoopResult{Error: ErrContextWindowFull, Iterations: iteration, ToolCalls: totalToolCalls})
			}
			consecutiveTruncatedEmpty++
			if consecutiveTruncatedEmpty <= maxConsecutiveTruncatedEmpty {
				disposeSurface(ToolSurfaceResponseAbandoned)
				log.Printf("[agent-loop] output truncated before any content (iteration=%d finish_reason=%q streak=%d); prompting continuation", iteration, choice.FinishReason, consecutiveTruncatedEmpty)
				recoveryPrompt := "[system] Your previous reply was cut off by the output length limit before any content was written. Do not restart or repeat the same long output. Continue from where you stopped with a shorter reply, or emit the next tool call only."
				if goal := strings.TrimSpace(userText); goal != "" {
					recoveryPrompt += "\nOriginal user goal: " + truncateRunesPrefix(goal, 200)
				}
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": recoveryPrompt,
				})
				historyDelta = append(historyDelta, HostUserEntry(recoveryPrompt))
				continue
			}
			// The model has truncated before any content maxConsecutiveTruncatedEmpty
			// times in a row. Another identical "reply shorter" prompt is very
			// unlikely to help and each retry costs a full LLM call, so stop
			// recovering and let the empty-response path below count this turn
			// toward its own hard-exit budget instead of looping to maxIter.
			log.Printf("[agent-loop] output truncated before any content %d times in a row; treating as empty response", consecutiveTruncatedEmpty)
		}

		if len(choice.TruncatedToolNames) > 0 {
			disposeSurface(ToolSurfaceResponseAbandoned)
			// A truncated tool call means the model produced output — it tried
			// to emit a call and only the arguments were cut. That is progress,
			// not the "no content at all" stall consecutiveTruncatedEmpty
			// bounds, so the streak restarts here.
			consecutiveTruncatedEmpty = 0
			truncatedList := strings.Join(choice.TruncatedToolNames, ", ")
			log.Printf("[agent-loop] truncated tool call recovery (iteration=%d tools=%s valid_tools=%d)", iteration, truncatedList, len(choice.Message.ToolCalls))

			// Best-effort partial write: if write_file was truncated and we have
			// the raw (incomplete) args, extract path+content and write to disk.
			// This converts a failed call into a partially successful one.
			var recoveryPrompt string
			if rawArgs := truncatedToolArgsLookup(choice.TruncatedToolArgs, "write_file"); rawArgs != "" {
				if prompt, saved := partialWriteRecoveryPrompt(rawArgs); prompt != "" {
					recoveryPrompt = prompt
					if saved {
						// Made progress — reset drift/failure counters.
						consecutiveSame = 0
						consecutiveSameToolFailures = 0
						sameToolBusinessFailures = 0
						lastFailedTool = ""
						lastUnrecoverableTool = ""
						sameToolFailureGuidanceInjected = false
					}
				}
			}
			if recoveryPrompt == "" {
				recoveryPrompt = buildToolCallTruncationRecovery(choice.TruncatedToolNames, tools, userText)
			} else {
				// The partial-write prompt only continues that file. A cut
				// edit in the same response still has to be one complete call.
				recoveryPrompt = AppendTruncatedEditResend(recoveryPrompt, choice.TruncatedToolNames)
			}

			if strings.TrimSpace(content) != "" || reasoningContent != "" {
				assistantMsg := map[string]interface{}{
					"role":    "assistant",
					"content": content,
				}
				if reasoningContent != "" {
					assistantMsg["reasoning_content"] = reasoningContent
				} else {
					assistantMsg["reasoning_content"] = ""
				}
				if sig := strings.TrimSpace(choice.Message.ThoughtSignature); sig != "" {
					assistantMsg["thought_signature"] = sig
				}
				conversation = append(conversation, assistantMsg)
				historyDelta = append(historyDelta, ConversationEntry{
					Role:             "assistant",
					Content:          content,
					ReasoningContent: reasoningContent,
					ThoughtSignature: strings.TrimSpace(choice.Message.ThoughtSignature),
					FinishReason:     ResolveAssistantFinishReason(choice.FinishReason, false),
				})
			}
			conversation = append(conversation, map[string]interface{}{
				"role":    "user",
				"content": recoveryPrompt,
			})
			historyDelta = append(historyDelta, HostUserEntry(recoveryPrompt))
			continue
		}

		if invalidToolNames := invalidLoopToolArgumentNames(choice.Message.ToolCalls); len(invalidToolNames) > 0 {
			disposeSurface(ToolSurfaceResponseAbandoned)
			// Same reasoning as the truncated-call branch above: the model
			// emitted tool calls, so the no-output truncation streak is over.
			consecutiveTruncatedEmpty = 0
			invalidList := strings.Join(invalidToolNames, ", ")
			log.Printf("[agent-loop] invalid tool call argument recovery (iteration=%d tools=%s)", iteration, invalidList)
			recoveryPrompt := buildToolCallTruncationRecovery(invalidToolNames, tools, userText)
			if strings.TrimSpace(content) != "" || reasoningContent != "" {
				assistantMsg := map[string]interface{}{
					"role":    "assistant",
					"content": content,
				}
				if reasoningContent != "" {
					assistantMsg["reasoning_content"] = reasoningContent
				} else {
					assistantMsg["reasoning_content"] = ""
				}
				if sig := strings.TrimSpace(choice.Message.ThoughtSignature); sig != "" {
					assistantMsg["thought_signature"] = sig
				}
				conversation = append(conversation, assistantMsg)
				historyDelta = append(historyDelta, ConversationEntry{
					Role:             "assistant",
					Content:          content,
					ReasoningContent: reasoningContent,
					ThoughtSignature: strings.TrimSpace(choice.Message.ThoughtSignature),
					FinishReason:     ResolveAssistantFinishReason(choice.FinishReason, false),
				})
			}
			conversation = append(conversation, map[string]interface{}{
				"role":    "user",
				"content": recoveryPrompt,
			})
			historyDelta = append(historyDelta, HostUserEntry(recoveryPrompt))
			continue
		}

		// Track consecutive empty responses for hard exit.
		if strings.TrimSpace(content) == "" && len(choice.Message.ToolCalls) == 0 {
			// A nameless tool call is not a tool batch. Text the bubble already
			// showed is assistant content, and the tool-less finish below is the
			// only stop. The length floor stays so a fragment does not hide a
			// search transcript. Once this turn kept a checklist report, the
			// fragment is the close-out and that same finish folds it.
			rawStream := iterationStreamed.String()
			answer := streamedVisibleAnswer(rawStream)
			aboveFloor := answer != ""
			if !aboveFloor && strings.TrimSpace(checklistPreAnswer) != "" {
				answer = streamedBubbleText(rawStream)
			}
			answer = streamedAnswerKeepingLinks(rawStream, answer, historyDelta)
			// A streamed "no lookup tool" sentence after web_search succeeded
			// is not that text: another round usually repeats it, so finish
			// from the result.
			denial := blankBecauseNameless && streamedDenialAfterSearch(answer, historyDelta)
			keptStreamed := blankBecauseNameless && answer != "" && answer != strings.TrimSpace(reasoningContent) && !denial
			if keptStreamed {
				log.Printf("[agent-loop] keeping streamed answer after nameless tool call (%d runes)", len([]rune(answer)))
				content = answer
				// A below-floor close-out is folded into the checklist report
				// at the finish. It must not become the fallback answer.
				if aboveFloor {
					lastNonEmptyContent = answer
				}
				choice.FinishReason = "stop"
			}
			if !keptStreamed {
				// The same owed-tool rule as a prose stop. An empty generation
				// must not spend the empty bound and then publish success
				// while web_search, web_fetch, or generate_pdf was never called.
				// Nothing was written after the tool, so the captured report is
				// empty too. The facts are the same user-facing tool answer a
				// nameless stop would show: a short result, or the compact
				// search digest. A long transcript stays out. That answer is
				// not saved as the report, and the pre-tool announcement is
				// not used: a later writeup can still replace a stub.
				facts := latestUserFacingToolAnswer(historyDelta)
				prompt, exitText, kept := decideRoutedWorkStop(cb, content, routedWorkKept, facts, totalToolCalls, routedWorkStopNudges, iteration, maxIter)
				if prompt != "" || exitText != "" {
					routedWorkKept = kept
					if exitText != "" {
						if strings.TrimSpace(kept) == "" && facts != "" {
							exitText = routedWorkVisible(exitText, facts, "", totalToolCalls)
						}
						disposeSurface(ToolSurfaceResponseSettled)
						if nextConv, nextHist, steered := steerUnsaidRoom(cb, conversation, historyDelta, userText, exitText, latestShot, iteration, maxIter); steered {
							conversation, historyDelta = nextConv, nextHist
							continue
						}
						return finish(LoopResult{
							Text:       exitText,
							Error:      exitText,
							Iterations: iteration + 1,
							ToolCalls:  totalToolCalls,
							HardExit:   true,
						})
					}
					routedWorkStopNudges++
					disposeSurface(ToolSurfaceResponseSettled)
					conversation = append(conversation, map[string]interface{}{
						"role":              "assistant",
						"content":           content,
						"reasoning_content": "",
					})
					historyDelta = append(historyDelta, ConversationEntry{
						Role:         "assistant",
						Content:      content,
						FinishReason: ResolveAssistantFinishReason(choice.FinishReason, false),
					})
					conversation = append(conversation, map[string]interface{}{
						"role":    "user",
						"content": prompt,
					})
					historyDelta = append(historyDelta, HostUserEntry(prompt))
					continue
				}
				// The provider response was consumed, but it did not produce a usable
				// assistant turn. Retire this exact surface before any backoff, steering
				// check, or recovery prompt can create the next request surface.
				disposeSurface(ToolSurfaceResponseAbandoned)
				consecutiveEmpty++
				if denial {
					consecutiveEmpty = maxConsecutiveEmpty
				}
				// A nameless call after a successful search cannot be executed, but
				// the model can still write the answer in plain text. Do not replace
				// that reply with the search listing on the first miss. The spent
				// grant is usually gone by then; the second miss still uses the
				// result already stored in this turn.
				snippetLen := len([]rune(lastToolOutcome.snippet))
				log.Printf("[agent-loop] empty response #%d (iteration=%d, lastTool=%s, outcome=%d, snippet_len=%d)",
					consecutiveEmpty, iteration, lastToolName, lastToolOutcome.kind, snippetLen)
				if consecutiveEmpty >= maxConsecutiveEmpty || (blankBecauseNameless && consecutiveEmpty >= 2) {
					log.Printf("[agent-loop] hard exit: %d consecutive empty responses nameless=%t", consecutiveEmpty, blankBecauseNameless)
					// This stop has not sealed replans. Deliverable settlement
					// and the desktop review both run before the return, and
					// either can block. A guide that becomes visible there
					// still owns the next request.
					yieldEmptyStop := func() bool {
						if !llmReplanAlreadyRequested(cb) {
							return false
						}
						freeReplans++
						if freeReplans <= maxFreeReplansPerLoop {
							iteration--
						}
						return true
					}
					// Return the last non-empty content as a fallback. A repeated
					// nameless tool call is not an empty generation: one plain-text
					// retry is enough, and a blank bubble would hide the stop.
					text := lastNonEmptyContent
					hardExit := true
					if blankBecauseNameless {
						text = strings.TrimSpace(StripThinkingTags(text))
						if denial {
							text = ""
						}
						if text == "" {
							// The model never wrote a reply. A short tool body can
							// stand as the answer. A search listing is a tool
							// transcript: keep the full listing in the thinking
							// panel and show only a compact digest outside it.
							raw := lastSuccessfulToolBody(historyDelta)
							text = userFacingToolAnswer(raw)
							if text != "" {
								hardExit = false
								if text != raw && len([]rune(text)) >= 80 {
									appendLoopDisplayReasoning(&displayReasoning, raw)
								}
							}
						}
						if text == "" {
							text = NoProgressStopText
						}
					}
					// A tool body adopted here is a successful answer. The same
					// deliverable and checklist settlement as a prose stop has
					// to accept it; otherwise the turn passes while declared
					// work is still open.
					if !hardExit {
						if nudge, cont, unsettled, kept := considerUnassignedDeliverableStop(cb, text, iteration+1 < maxIter, &deliverableFallbackNudges, &deliverableNudgeTotal, &deliverablePreAnswer, maxConsecutiveEmpty, maxChecklistNudges); unsettled || cont {
							if unsettled {
								if strings.TrimSpace(kept) == "" {
									kept = text
								}
								if yieldEmptyStop() {
									continue
								}
								return finish(LoopResult{
									Text:       kept,
									Error:      ErrDeliverableUnassigned,
									Iterations: iteration + 1,
									ToolCalls:  totalToolCalls,
									HardExit:   true,
								})
							}
							conversation = append(conversation, map[string]interface{}{
								"role":              "assistant",
								"content":           text,
								"reasoning_content": "",
							})
							historyDelta = append(historyDelta, ConversationEntry{
								Role:         "assistant",
								Content:      text,
								FinishReason: "stop",
							})
							conversation = append(conversation, map[string]interface{}{
								"role":    "user",
								"content": nudge,
							})
							historyDelta = append(historyDelta, HostUserEntry(nudge))
							continue
						}
						if nudge, cont, unsettled, kept := considerOpenChecklistStop(cb, text, iteration+1 < maxIter, &checklistFallbackNudges, &checklistNudgeTotal, &checklistPreAnswer, maxConsecutiveEmpty, maxChecklistNudges); unsettled || cont {
							if unsettled {
								if strings.TrimSpace(kept) == "" {
									kept = text
								}
								if yieldEmptyStop() {
									continue
								}
								return finish(LoopResult{
									Text:       kept,
									Error:      ErrChecklistUnsettled,
									Iterations: iteration + 1,
									ToolCalls:  totalToolCalls,
									HardExit:   true,
								})
							}
							conversation = append(conversation, map[string]interface{}{
								"role":              "assistant",
								"content":           text,
								"reasoning_content": "",
							})
							historyDelta = append(historyDelta, ConversationEntry{
								Role:         "assistant",
								Content:      text,
								FinishReason: "stop",
							})
							conversation = append(conversation, map[string]interface{}{
								"role":    "user",
								"content": nudge,
							})
							historyDelta = append(historyDelta, HostUserEntry(nudge))
							continue
						}
					}
					// The text is often the report written beside an earlier tool
					// call. Publish it through the same desktop gate as a prose stop.
					next, nudge, cont, _ := gateDesktopReply(cb, userText, text, historyDelta, latestShot, iteration+1 < maxIter)
					if cont {
						conversation = append(conversation, map[string]interface{}{
							"role":              "assistant",
							"content":           content,
							"reasoning_content": "",
						})
						historyDelta = append(historyDelta, ConversationEntry{
							Role:         "assistant",
							Content:      content,
							FinishReason: ResolveAssistantFinishReason(choice.FinishReason, false),
						})
						conversation = append(conversation, map[string]interface{}{
							"role":    "user",
							"content": nudge,
						})
						historyDelta = append(historyDelta, HostUserEntry(nudge))
						continue
					}
					text = next
					if yieldEmptyStop() {
						continue
					}
					return finish(LoopResult{
						Text:       text,
						Iterations: iteration + 1,
						ToolCalls:  totalToolCalls,
						HardExit:   hardExit,
					})
				}

				// A nameless tool call already came back from the provider. Waiting
				// does not make the next call well-formed, and the 1-5s empty
				// backoff would stall a turn that already has tool evidence.
				// Genuine empty generations still wait, so a user correction is
				// not stuck behind that sleep.
				if hostCanceledBeforeFinish || cb.ShouldStop() {
					disposeSurface(ToolSurfaceRuntimeTerminal)
					return finish(LoopResult{Error: "cancelled", Iterations: iteration, ToolCalls: totalToolCalls})
				}
				if !blankBecauseNameless {
					emptyBackoff := time.NewTimer(time.Duration(consecutiveEmpty) * time.Second)
					emptyTicker := time.NewTicker(50 * time.Millisecond)
					emptyReplan := false
					// A nil channel is never selected. After finishRequest, desktop
					// hosts have already closed this operation, and that close is not
					// a stop. A context that is still open can still interrupt.
					var operationDone <-chan struct{}
					if requestBaseCtx.Err() == nil {
						operationDone = requestBaseCtx.Done()
					}
				emptyWait:
					for {
						select {
						case <-emptyBackoff.C:
							break emptyWait
						case <-operationDone:
							break emptyWait
						case <-emptyTicker.C:
							if replanner, ok := cb.(LLMReplanAware); ok && replanner.LLMReplanRequested() {
								emptyReplan = true
								break emptyWait
							}
							if cb.ShouldStop() {
								break emptyWait
							}
						}
					}
					if !emptyBackoff.Stop() {
						select {
						case <-emptyBackoff.C:
						default:
						}
					}
					emptyTicker.Stop()
					// Steering during the wait can cancel a context that was still
					// open. Prefer that steer over ending the turn.
					if !emptyReplan {
						if replanner, ok := cb.(LLMReplanAware); ok && replanner.LLMReplanRequested() {
							emptyReplan = true
						}
					}
					if emptyReplan {
						disposeSurface(ToolSurfaceSteered)
						freeReplans++
						if freeReplans <= maxFreeReplansPerLoop {
							iteration--
						}
						continue
					}
					if cb.ShouldStop() || (operationDone != nil && requestBaseCtx.Err() != nil) {
						disposeSurface(ToolSurfaceRuntimeTerminal)
						return finish(LoopResult{Error: "cancelled", Iterations: iteration, ToolCalls: totalToolCalls})
					}
				} else if replanner, ok := cb.(LLMReplanAware); ok && replanner.LLMReplanRequested() {
					disposeSurface(ToolSurfaceSteered)
					freeReplans++
					if freeReplans <= maxFreeReplansPerLoop {
						iteration--
					}
					continue
				}

				// Build a context-aware recovery prompt. A nameless call must not
				// pick up the empty-round "call the tool again" hint.
				recoverPrompt := namelessToolCallRecoveryPrompt(lastToolName)
				if !blankBecauseNameless {
					recoverPrompt = buildEmptyResponseRecovery(consecutiveEmpty, lastToolName, lastToolOutcome, userText)
					// A goal already closed this turn owns no continuation: the
					// recovery prompt still asks for a reply, but it must not be
					// handed a working-state hint that pushes work at a stopped goal.
					if !goalClosedInTurn {
						workingState, _ = applyWorkingStateEmpty(workingState, userText, lastToolName, consecutiveEmpty, executedTools, loopProjectedGoal(cb))
						// A host directive already names the next call. A stale
						// working-state hint ("list candidates", "ask the user") must
						// not override it.
						if !lastToolOutcome.directive {
							recoverPrompt = AppendNextHint(recoverPrompt, workingState)
						}
					}
				}
				if iteration+1 >= maxIter {
					continue
				}

				// Inject a recover prompt to nudge the LLM.
				conversation = append(conversation, map[string]interface{}{
					"role":              "assistant",
					"content":           content,
					"reasoning_content": "", // DeepSeek V4+: must exist on all assistant messages
				})
				historyDelta = append(historyDelta, ConversationEntry{
					Role:         "assistant",
					Content:      content,
					FinishReason: ResolveAssistantFinishReason(choice.FinishReason, false),
				})
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": recoverPrompt,
				})
				historyDelta = append(historyDelta, HostUserEntry(recoverPrompt))
				continue
			}
		}
		consecutiveEmpty = 0
		consecutiveTruncatedEmpty = 0
		// A usable response ends a run of upstream tool-output rejections.
		// The corrective budget bounds one stuck streak, so a long loop that
		// meets an occasional malformed call keeps its repair rounds.
		toolOutputRepairs = 0
		// A tool turn often copies its thinking into content. That monologue is
		// not a reply to keep when a later nameless call ends the turn.
		if answer := visibleAnswerBesideReasoning(visibleContent, reasoningContent); answer != "" {
			lastNonEmptyContent = answer
			// Only a tool-free response is a deliverable. Text beside a tool
			// call (for example the model echoing a host nudge as its plan
			// before a todo_write) must not replace the answer the person
			// already received as the loop's fallback text.
			if len(choice.Message.ToolCalls) == 0 {
				lastDeliverableContent = answer
			}
		}

		// Before committing a final text response, atomically close live-steer
		// acceptance. This covers the narrow gap after the earlier revision check:
		// an accepted interruption either forces regeneration or is rejected by
		// the host and remains queued for the next normal turn.
		hasToolCalls := len(choice.Message.ToolCalls) > 0
		if observer, ok := cb.(AssistantResponseObserver); ok && observer != nil {
			observer.OnAssistantResponse(content, hasToolCalls, iteration)
		}
		if !hasToolCalls {
			if guard, ok := cb.(LLMFinalizationGuard); ok && !guard.TryFinalizeLLMResponse() {
				disposeSurface(ToolSurfaceSteered)
				freeReplans++
				if freeReplans <= maxFreeReplansPerLoop {
					iteration--
				}
				continue
			}
		}

		// Build assistant message for conversation history.
		batchDeltaStart := len(historyDelta)
		assistantMsg := map[string]interface{}{
			"role":    "assistant",
			"content": content,
		}
		if reasoningContent != "" {
			assistantMsg["reasoning_content"] = reasoningContent
		} else {
			// DeepSeek V4+ thinking mode: when tools are present in the
			// request, reasoning_content must exist on ALL assistant messages.
			// An empty string is accepted. For non-DeepSeek providers, the
			// field is simply ignored.
			assistantMsg["reasoning_content"] = ""
		}
		if len(choice.Message.ToolCalls) > 0 {
			assistantMsg["tool_calls"] = choice.Message.ToolCalls
		}
		if sig := strings.TrimSpace(choice.Message.ThoughtSignature); sig != "" {
			assistantMsg["thought_signature"] = sig
		}
		conversation = append(conversation, assistantMsg)
		historyDelta = append(historyDelta, ConversationEntry{
			Role:             "assistant",
			Content:          content,
			ReasoningContent: reasoningContent,
			ToolCalls:        choice.Message.ToolCalls,
			ThoughtSignature: strings.TrimSpace(choice.Message.ThoughtSignature),
			FinishReason:     ResolveAssistantFinishReason(choice.FinishReason, hasToolCalls),
		})
		if hasToolCalls {
			conversation, historyDelta = projectLoopToolCallArguments(cb, conversation, historyDelta, choice.Message.ToolCalls)
		}

		if verificationProbePending {
			verificationProbePending = false
			disposeSurface(ToolSurfaceResponseSettled)
			if host, ok := cb.(VerificationProbeRoundHost); ok && host != nil {
				host.ExecuteVerificationProbeResponse(content, hasToolCalls)
			}
			if verificationProbeHistoryIndex >= 0 && verificationProbeHistoryIndex <= len(historyDelta) {
				historyDelta = historyDelta[:verificationProbeHistoryIndex]
			}
			return finish(LoopResult{Text: verificationProbeFinalText, Iterations: iteration + 1, ToolCalls: totalToolCalls})
		}

		// No tool calls → final answer.
		if !hasToolCalls {
			// A required external effect with no execution record is not a
			// final answer. Continue on the same tool list without a new
			// user message. A prose stop gets one more look; an empty stop
			// uses the empty-response bound. Either exhaustion is a hard
			// exit, not success.
			if guard, ok := cb.(RequiredEffectGuard); ok && guard.RequiredEffectUnsettled() {
				unsettledNoToolStops++
				limit := maxConsecutiveEmpty
				if strings.TrimSpace(content) != "" {
					limit = 2
				}
				if unsettledNoToolStops >= limit || iteration+1 >= maxIter {
					disposeSurface(ToolSurfaceResponseSettled)
					return finish(LoopResult{
						Text:       StripThinkingTags(content),
						Error:      "required_effect_unsettled",
						Iterations: iteration + 1,
						ToolCalls:  totalToolCalls,
						HardExit:   true,
					})
				}
				disposeSurface(ToolSurfaceResponseSettled)
				continue
			}
			// Declared deliverables are a commitment. Prose that announces
			// completion does not assign them. The host may assign during the
			// check, from evidence it already holds. A nameless call whose
			// bubble text was kept is this same stop.
			if nudge, cont, unsettled, text := considerUnassignedDeliverableStop(cb, content, iteration+1 < maxIter, &deliverableStopNudges, &deliverableNudgeTotal, &deliverablePreAnswer, maxConsecutiveEmpty, maxChecklistNudges); unsettled || cont {
				if unsettled {
					disposeSurface(ToolSurfaceResponseSettled)
					return finish(LoopResult{
						Text:       text,
						Error:      ErrDeliverableUnassigned,
						Iterations: iteration + 1,
						ToolCalls:  totalToolCalls,
						HardExit:   true,
					})
				}
				disposeSurface(ToolSurfaceResponseSettled)
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": nudge,
				})
				historyDelta = append(historyDelta, HostUserEntry(nudge))
				continue
			}
			// A published checklist is a commitment. Prose that announces
			// completion does not close pending or in-progress items, and the
			// turn must not pass while those items are still open. A nameless
			// call whose bubble text was kept is this same stop.
			if nudge, cont, unsettled, text := considerOpenChecklistStop(cb, content, iteration+1 < maxIter, &checklistStopNudges, &checklistNudgeTotal, &checklistPreAnswer, maxConsecutiveEmpty, maxChecklistNudges); unsettled || cont {
				if unsettled {
					disposeSurface(ToolSurfaceResponseSettled)
					return finish(LoopResult{
						Text:       text,
						Error:      ErrChecklistUnsettled,
						Iterations: iteration + 1,
						ToolCalls:  totalToolCalls,
						HardExit:   true,
					})
				}
				disposeSurface(ToolSurfaceResponseSettled)
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": nudge,
				})
				historyDelta = append(historyDelta, HostUserEntry(nudge))
				continue
			}
			// A malformed content tool-markup interception is a transport-level
			// artifact, not a user-meaningful answer: the model tried to emit a
			// tool call as raw markup and the llm layer replaced the content
			// with the interception notice. Re-ask once for a plain-text reply
			// instead of shipping that notice as the final text — otherwise it
			// overwrites an already-completed turn's good answer (e.g. after a
			// finish-nudge iteration).
			if strings.TrimSpace(content) == llm.MalformedContentToolCallErrorMsg && malformedReprompts == 0 && iteration+1 < maxIter {
				malformedReprompts++
				// Same lifecycle rule as the finish-nudge continue below: this
				// request's surface reservation must receive its one terminal
				// disposition before the next iteration re-requests.
				disposeSurface(ToolSurfaceResponseSettled)
				reprompt := "[系统] 上一条回复包含无法解析的工具调用标记，已被拦截。请直接用纯文本给出最终答复，不要输出任何工具调用标记。"
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": reprompt,
				})
				historyDelta = append(historyDelta, HostUserEntry(reprompt))
				continue
			}
			attached := ShouldAttachWorkingState(loopPromptProfile(cb), WorkingStateDisabled(), workingState)
			// Do not spend the last iteration on a nudge — that turns a
			// deliverable answer into "max iterations reached".
			// A reply that hands the rest of the task back ("额度已用完",
			// "下一轮再") is not a finished answer. List the tool and keep
			// this turn going. A count of earlier calls is not a quota.
			// Two such replies in a row, with no tool call between them,
			// are a deferral loop: the model was told to call and did not.
			if answerHandsWorkBackToUser(content) && !hostStopCauseStops(cb) && repeatAutoContinues < 2 && iteration+1 < maxIter {
				// An unknown or still-running attempt must not be followed by
				// another call. The command may already have run.
				if repeatWaveName == "" && !LatestToolResultUnsettled(historyDelta) {
					if name := lastRepeatToolName(historyDelta); name != "" {
						// A spent wave is republished when the host can.
						// A tool still on this request does not need that
						// publication: the model can call it now. A commit
						// that already landed is not republished here either.
						// The same arguments must not be invited back onto
						// the list; a different payload opens a wave when
						// the model actually sends it.
						listed := toolCallNameWasRendered(tools, name)
						// The map is filled only when a commit succeeded.
						// A later grant lookup can fail open and call the
						// same name a poll; that must not publish another wave.
						landed := commitNameLanded(landedCommits, name)
						if !landed {
							if opener, ok := cb.(RepeatWaveOpener); ok && opener.OpenNextRepeatWave(name) {
								listed = true
							}
						}
						if listed || landed {
							repeatWaveName = name
						}
					}
				}
				if repeatWaveName != "" {
					repeatAutoContinues++
					disposeSurface(ToolSurfaceResponseSettled)
					nudge := fmt.Sprintf("[系统] %s 已再次列入本轮工具列表。当前任务还要继续用它，请直接调用，不要要求用户再发消息，也不要说额度已用完。", repeatWaveName)
					if commitNameLanded(landedCommits, repeatWaveName) {
						if toolCallNameWasRendered(tools, repeatWaveName) {
							nudge = fmt.Sprintf("[系统] %s 已在本轮工具列表中。已经成功执行过的参数不要再调用。若还要改结果，换参数再调用；若已经完成，直接回答。不要说额度已用完，也不要要求用户再发消息。", repeatWaveName)
						} else {
							nudge = fmt.Sprintf("[系统] %s 刚才的参数已经成功执行，没有再次列入。不要用相同参数再调用，也不要说额度已用完。若还要改结果，换参数再调用；若已经完成，直接回答。", repeatWaveName)
						}
					}
					conversation = append(conversation, map[string]interface{}{
						"role":    "user",
						"content": nudge,
					})
					historyDelta = append(historyDelta, HostUserEntry(nudge))
					continue
				}
			}
			// The host already chose a skill, or already decided the market has
			// to be searched. One reminder, then the model's next answer
			// stands. This is not the mailbox hard exit: a skill the model
			// will not call must not discard the reply.
			if iteration+1 < maxIter && skillObligationNudges < 1 {
				if nudger, ok := cb.(SkillObligationNudger); ok {
					if prompt := strings.TrimSpace(nudger.SkillObligationPrompt()); prompt != "" {
						skillObligationNudges++
						disposeSurface(ToolSurfaceResponseSettled)
						conversation = append(conversation, map[string]interface{}{
							"role":    "user",
							"content": prompt,
						})
						historyDelta = append(historyDelta, HostUserEntry(prompt))
						continue
					}
				}
			}
			// The host already ran the two reads before this request. A prose
			// stop still is not completion while one of those steps is open,
			// such as a knowledge store error. The reminder names that step
			// twice. Four is two steps.
			if iteration+1 < maxIter && contentRetrievalStopNudges < 4 {
				if guard, ok := cb.(ContentRetrievalStopGuard); ok {
					if prompt := strings.TrimSpace(guard.ContentRetrievalStopNudge()); prompt != "" {
						contentRetrievalStopNudges++
						disposeSurface(ToolSurfaceResponseSettled)
						conversation = append(conversation, map[string]interface{}{
							"role":    "user",
							"content": prompt,
						})
						historyDelta = append(historyDelta, HostUserEntry(prompt))
						continue
					}
				}
			}
			// A routed turn that still owes a retrieval or generate_pdf that
			// has not been called has not finished. The host names that tool.
			// Six is two reminders for each of web_search, web_fetch, and
			// generate_pdf. Once those reminders are spent, the announcement
			// is not the answer: the host sentence names the call that never
			// ran. A call that already ran and failed is not that sentence.
			// A report written after a tool ran stays in front of the sentence.
			// An empty generation uses the same decision before the empty bound.
			facts := latestUserFacingToolAnswer(historyDelta)
			prompt, exitText, kept := decideRoutedWorkStop(cb, content, routedWorkKept, facts, totalToolCalls, routedWorkStopNudges, iteration, maxIter)
			routedWorkKept = kept
			if prompt != "" {
				routedWorkStopNudges++
				disposeSurface(ToolSurfaceResponseSettled)
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": prompt,
				})
				historyDelta = append(historyDelta, HostUserEntry(prompt))
				continue
			}
			if exitText != "" {
				// Same as an empty generation: a sentence with no quoting
				// report still leads with the tool answer. A report that
				// already quotes those facts is left as the host built it.
				if strings.TrimSpace(kept) == "" && facts != "" {
					exitText = routedWorkVisible(exitText, facts, "", totalToolCalls)
				}
				disposeSurface(ToolSurfaceResponseSettled)
				if nextConv, nextHist, steered := steerUnsaidRoom(cb, conversation, historyDelta, userText, exitText, latestShot, iteration, maxIter); steered {
					conversation, historyDelta = nextConv, nextHist
					continue
				}
				return finish(LoopResult{
					Text:       exitText,
					Error:      exitText,
					Iterations: iteration + 1,
					ToolCalls:  totalToolCalls,
					HardExit:   true,
				})
			}
			// A full turn that stops before any tool call still has memory or
			// knowledge_search unused. One nudge, then the model's next
			// answer stands, unless that next answer only acknowledges the
			// nudge. Light lookups and finished self-contained replies are
			// not forced to search storage.
			if iteration+1 < maxIter && shouldNudgeStoredRetrieval(loopPromptProfile(cb).IsLight(), tools, historyDelta, storedFactNudges, userText, content) {
				storedFactNudges++
				preNudgeAnswer = content
				disposeSurface(ToolSurfaceResponseSettled)
				nudge := StoredOperationalFactNudge()
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": nudge,
				})
				historyDelta = append(historyDelta, HostUserEntry(nudge))
				continue
			}
			if !goalClosedInTurn && ShouldBlockFinish(workingState, userText, attached) && iteration+1 < maxIter {
				disposeSurface(ToolSurfaceResponseSettled)
				workingState.FinishNudges++
				nudge := AppendNextHint(FinishNudgeMessage(), workingState)
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": nudge,
				})
				historyDelta = append(historyDelta, HostUserEntry(nudge))
				continue
			}
			if !goalClosedInTurn && ShouldBlockFinishAfterReadOnlyNudge(workingState, userText, attached, historyDelta) && iteration+1 < maxIter {
				disposeSurface(ToolSurfaceResponseSettled)
				workingState.FinishNudges++
				nudge := FinishNudgeRepairMessage()
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": nudge,
				})
				historyDelta = append(historyDelta, HostUserEntry(nudge))
				continue
			}
			preNudgeText := StripThinkingTags(preNudgeAnswer)
			finalText := StripThinkingTags(content)
			// A lookup that actually called memory or knowledge_search keeps
			// that follow-up and its tool results. Only a tool-free receipt
			// is folded back to the earlier deliverable.
			if strings.TrimSpace(preNudgeText) != "" && !historyHasToolAfterStoredFactNudge(historyDelta) {
				finalText = preferPreNudgeAnswer(preNudgeText, finalText)
				if strings.TrimSpace(finalText) == strings.TrimSpace(preNudgeText) {
					historyDelta = dropStoredFactNudgeSuffix(historyDelta)
				}
			}
			if pre := strings.TrimSpace(StripThinkingTags(checklistPreAnswer)); pre != "" {
				finalText = preferChecklistDeliverable(pre, finalText)
			}
			if pre := strings.TrimSpace(StripThinkingTags(deliverablePreAnswer)); pre != "" {
				finalText = preferChecklistDeliverable(pre, finalText)
			}
			// After every other rewrite. A lookup fold must not put an
			// unchecked draft back into the reply.
			next, message, cont, _ := gateDesktopReply(cb, userText, finalText, historyDelta, latestShot, iteration+1 < maxIter)
			if cont {
				disposeSurface(ToolSurfaceResponseSettled)
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": message,
				})
				historyDelta = append(historyDelta, HostUserEntry(message))
				continue
			}
			finalText = next
			// A desktop turn that stopped without action=finish gets one more
			// model step whose only callable tool is finish (tool_choice).
			// One try. A model that still does not call it ends on the
			// measured outcome, not on this missing call.
			// A group room that still has no action=say cannot take that
			// step. Finish is refused until the say lands, and the finish
			// tool list cannot call say, so the iteration cannot reach the
			// room. The say looks already ran. After the say lands, a later
			// stop can still arm finish once.
			if !desktopFinishForced && iteration+1 < maxIter {
				if gate, ok := cb.(DesktopFinishGate); ok && gate.DesktopNeedsFinish() {
					roomUnsaid := false
					if say, ok := cb.(DesktopRoomSayGate); ok && say.DesktopRoomSayStillMissing() {
						roomUnsaid = true
					}
					if !roomUnsaid {
						desktopFinishForced = true
						gate.ArmDesktopFinishStep()
						disposeSurface(ToolSurfaceResponseSettled)
						continue
					}
				}
			}
			if iteration+1 < maxIter && pluginTurnSteers < maxPluginTurnSteers && !hostStopCauseStops(cb) {
				if steerer, ok := cb.(TurnStoppingSteerer); ok && steerer != nil {
					if steerMsg, ok := steerer.SteerBeforeTurnStop(finalText); ok && strings.TrimSpace(steerMsg) != "" {
						pluginTurnSteers++
						disposeSurface(ToolSurfaceResponseSettled)
						conversation = append(conversation, map[string]interface{}{
							"role":    "user",
							"content": steerMsg,
						})
						historyDelta = append(historyDelta, HostUserEntry(steerMsg))
						continue
					}
				}
			}
			// Note: we do NOT call cb.OnToken here. The final text is returned
			// via LoopResult.Text, and the caller (handleChatSend) sends it as
			// ChatResponseMsg. Calling OnToken would cause duplicate display.
			// Keep the last assistant entry's content as the cleaned final text.
			if n := len(historyDelta); n > 0 && historyDelta[n-1].Role == "assistant" {
				historyDelta[n-1].Content = finalText
			}
			if !verificationProbeRoundUsed && iteration+1 < maxIter {
				if host, ok := cb.(VerificationProbeRoundHost); ok && host != nil {
					if prompt := strings.TrimSpace(host.VerificationProbePrompt()); prompt != "" {
						verificationProbeRoundUsed = true
						verificationProbePending = true
						verificationProbeFinalText = finalText
						verificationProbeHistoryIndex = len(historyDelta)
						disposeSurface(ToolSurfaceResponseSettled)
						conversation = append(conversation, map[string]interface{}{
							"role":    "user",
							"content": prompt,
						})
						historyDelta = append(historyDelta, HostUserEntry(prompt))
						continue
					}
				}
			}
			disposeSurface(ToolSurfaceResponseSettled)
			return finish(LoopResult{Text: finalText, Iterations: iteration + 1, ToolCalls: totalToolCalls})
		}
		unsettledNoToolStops = 0
		// Consecutive only. checklistNudgeTotal stays, so tool calls cannot
		// restart the close-the-checklist reminder forever.
		checklistStopNudges = 0
		checklistFallbackNudges = 0
		deliverableStopNudges = 0
		deliverableFallbackNudges = 0

		// Persist a valid conversation prefix before any tool begins. A batch of
		// known read-only tools cannot have changed state, so a crash during it
		// resumes context only. Every other batch stays externally uncertain
		// until commit: the call may already have mutated state, and hosts must
		// ask for a new forward decision rather than replay it.
		toolBatchSequence++
		batchMeta := ToolBatchMetadata{
			Sequence:        toolBatchSequence,
			LastToolName:    preToolCheckpointToolName(choice.Message.ToolCalls),
			SideEffectState: preToolSideEffectState(choice.Message.ToolCalls),
		}
		if starter, ok := h.(ToolBatchStarter); ok {
			batch := append([]ConversationEntry(nil), historyDelta[batchDeltaStart:]...)
			if err := starter.OnToolBatchStarting(batch, batchMeta); err != nil {
				disposeSurface(ToolSurfaceResponseAbandoned)
				return finish(LoopResult{
					Text:       "Unable to safely persist tool progress; automatic execution stopped.",
					Error:      "recovery_checkpoint_failed",
					Iterations: iteration + 1,
					ToolCalls:  totalToolCalls,
					HardExit:   true,
				})
			}
		}

		// Execute tool calls. A goal closed earlier in this turn stays closed for
		// every later batch: the batch inherits the signal so a later tool
		// outcome cannot rewrite a Next directive after the goal closed.
		wsBatch := workingStateBatch{goalClosed: goalClosedInTurn}
		// A model response is an atomic tool-call batch: no next LLM request can
		// observe a replacement surface until every call has been paired and the
		// host has committed the batch.  In particular, semantic hosts may defer
		// publishing a dependant grant until OnToolBatchCommitted. Remember each
		// real execution here and refresh the request surface only after that
		// boundary. Keeping every name preserves the refresher contract for hosts
		// that distinguish different completed tools in one model response.
		executedToolNames := make([]string, 0, len(choice.Message.ToolCalls))
		batchHadSuccess := false
		// admissionOutcome ends the turn when a desktop admission waited out
		// its memory ceiling. The sentence is the result. The model does not
		// get another call that would wait again.
		admissionOutcome := ""
		// batchProgressMiss is an attempted call that did not succeed: an
		// execution, a policy denial, a schema reject, or a host message that
		// did not publish a new surface. A first surface grant is neither.
		batchProgressMiss := false
		for _, tc := range choice.Message.ToolCalls {
			if cb.ShouldStop() {
				_ = wsBatch.apply(workingState)
				if abandoner, ok := h.(ToolBatchAbandoner); ok {
					abandoner.OnToolBatchAbandoned(batchMeta)
				}
				disposeSurface(ToolSurfaceRuntimeTerminal)
				return finish(LoopResult{Error: "cancelled", Iterations: iteration + 1, ToolCalls: totalToolCalls})
			}
			totalToolCalls++
			argsJSON := normalizeLoopToolArguments(tc.Function.Arguments)
			execResult := ToolExecutionResult{}
			syntheticFailure := false
			replanSkip := false
			toolExecuted := false
			commitSkipped := false
			policyRejected := false
			// A steer that arrives after this batch has started still owns every
			// remaining call. Checked first so a name missing from this request
			// is not recorded as a consumed grant, and an oversized payload does
			// not end the turn before the replacement request is sent.
			if replanner, ok := cb.(LLMReplanAware); ok && replanner.LLMReplanRequested() {
				execResult = ToolExecutionResult{
					Result:  "Tool call skipped because newer user guidance arrived before execution.",
					Outcome: ToolExecutionOutcomeError,
				}
				syntheticFailure = true
				replanSkip = true
			}
			// An earlier call in this batch already failed admission. The
			// rest are not run: each one would wait out the memory ceiling
			// again.
			if !replanSkip && admissionOutcome != "" {
				execResult = ToolExecutionResult{
					Result:      admissionOutcome,
					Outcome:     ToolExecutionOutcomeError,
					FailureKind: ToolFailureAdmissionSkipped,
				}
				syntheticFailure = true
				replanSkip = true
			}
			if !replanSkip {
				// A function name returned by the provider is model-controlled data. It
				// may be dispatched only when it exactly matches one of the definitions
				// frozen for this concrete outbound request. Host authorizers are an
				// additional policy boundary, not a substitute for request-surface
				// ownership: authorizing a registry name must not revive an omitted,
				// predecessor-only, or hallucinated function through a name dispatcher.
				//
				// Keep this check in RunLoop rather than relying on individual callback
				// implementations. S0.5 hosts, generic callbacks, and future hosts then
				// share the same exact rendered-name admission rule before any executor
				// (including the epoch-less compatibility fallback) can run.
				if !toolCallNameWasRendered(tools, tc.Function.Name) && !OpenCodeFreeHostTool(aggCFG, tc.Function.Name) {
					// This payload already committed, and the grant it spent is
					// gone from this request. Opening another wave here tells
					// the model the turn is unfinished and to call again, so
					// the same artifact is republished every iteration. A
					// different payload still falls through and can open a wave.
					if commitPayloadLanded(landedCommits, tc.Function.Name, argsJSON) {
						log.Printf("[agent-loop] commit %q already landed; not opening another wave", strings.TrimSpace(tc.Function.Name))
						commitSkipped = true
						execResult = ToolExecutionResult{
							Result:  repeatedCommitSkippedMessage(tc.Function.Name),
							Outcome: ToolExecutionOutcomeOK,
						}
					} else {
						tool.RecordUnrenderedToolCallDenial()
						denial := unrenderedToolCallDeniedMessage(tc.Function.Name)
						hostDirective := false
						// surfaceGrant is a host publication of a name that was not
						// executed. The first one is the next step. A repeat of a
						// name that still has not run did not change the surface.
						surfaceGrant := false
						// execute is the free client's only door for a host tool
						// the official catalog cannot list. A generic "do not
						// retry" closes that door. Petitioning execute onto the
						// next request does not help: the free body replaces
						// the tool list again.
						if openCodeFreeAgentRequest(aggCFG) && strings.EqualFold(strings.TrimSpace(tc.Function.Name), "execute") {
							denial = llm.OpenCodeFreeHostChannelRetryForTurn(renderedToolNames(tools), userText, argsJSON)
							hostDirective = true
						} else if _, ok := succeededToolNames[strings.TrimSpace(tc.Function.Name)]; ok {
							// A budgeted repeat family can publish one more invocation
							// when the model asks again. One-shot tools stay on the
							// consumed-grant denial. The grant opened here is on the
							// next request; this call still does not execute.
							if opener, ok := cb.(RepeatWaveOpener); ok && opener.OpenNextRepeatWave(tc.Function.Name) {
								denial = repeatWaveContinuedMessage(tc.Function.Name)
								repeatWaveName = strings.TrimSpace(tc.Function.Name)
								hostDirective = true
								surfaceGrant = true
							} else if denier, ok := cb.(UnsettledToolDenier); ok {
								if text := strings.TrimSpace(denier.UnsettledToolDenial(tc.Function.Name)); text != "" {
									denial = text
									hostDirective = true
								} else {
									tool.RecordConsumedGrantDenial()
									denial = consumedGrantToolCallDeniedMessage(tc.Function.Name)
								}
							} else {
								tool.RecordConsumedGrantDenial()
								denial = consumedGrantToolCallDeniedMessage(tc.Function.Name)
							}
						} else if petitioner, ok := cb.(ToolCallPetitioner); ok {
							// A governed host may rescue a call that names a real cataloged
							// tool the planner failed to render, or explain why a planned
							// name stays off this request. The call still does not execute,
							// so the outcome stays an error. granted widens the surface for
							// the next iteration. A non-empty message replaces the generic
							// absence denial either way, so a successor that is waiting on
							// a predecessor is not described as a tool that does not exist.
							granted, message := petitioner.PetitionToolCall(tc.Function.Name)
							if source, ok := cb.(petitionSystemPromptSource); ok {
								if prompt := strings.TrimSpace(source.PetitionSystemPrompt()); prompt != "" {
									replaceConversationSystemPrompt(conversation, prompt)
								}
							}
							if text := strings.TrimSpace(message); text != "" {
								if granted {
									tool.RecordPetitionGrant()
									surfaceGrant = true
								}
								denial = text
								// The call did not run. A non-empty host message is the
								// next step (re-issue this name, or run the predecessor
								// it names). Empty-response recovery must follow that
								// text instead of treating it as a failed execution.
								// Only a grant publishes a surface. An explanation that
								// leaves the name off the list is still a miss.
								hostDirective = true
							}
						}
						execResult := ToolExecutionResult{
							Result:  denial,
							Outcome: ToolExecutionOutcomeError,
						}
						result := execResult.Result
						lastToolName = tc.Function.Name
						lastToolOutcome = toolOutcomeFromExecutionResult(execResult)
						lastToolOutcome.directive = hostDirective
						record := toolCallRecord{name: tc.Function.Name, args: argsJSON, result: result}
						recentCalls = append(recentCalls, record)
						if len(recentCalls) > driftWindow*2 {
							recentCalls = recentCalls[len(recentCalls)-driftWindow*2:]
						}
						conversation = append(conversation, map[string]interface{}{
							"role":         "tool",
							"tool_call_id": tc.ID,
							"content":      result,
						})
						historyDelta = append(historyDelta, ConversationEntry{
							Role:        "tool",
							Content:     result,
							ToolCallID:  tc.ID,
							ToolName:    tc.Function.Name,
							ToolOutcome: string(execResult.Outcome),
						})
						grantName := strings.TrimSpace(tc.Function.Name)
						if surfaceGrant && grantName != "" {
							if _, seen := surfaceGrantWithoutExecution[grantName]; seen {
								batchProgressMiss = true
							} else {
								surfaceGrantWithoutExecution[grantName] = struct{}{}
							}
						} else {
							batchProgressMiss = true
						}
						continue
					}
				}
				if !commitSkipped {
					// Authorize only after this check. A host may publish the
					// next sibling while deciding the name is allowed, and the
					// grant for this request can already have been spent by an
					// earlier call in the same batch. The tool list is still
					// the one frozen for the request, so the name still looks
					// rendered. Publishing that sibling puts the same artifact
					// back on the next request.
					if commitPayloadLanded(landedCommits, tc.Function.Name, argsJSON) {
						log.Printf("[agent-loop] commit %q already landed; not authorizing again", strings.TrimSpace(tc.Function.Name))
						commitSkipped = true
						execResult = ToolExecutionResult{
							Result:  repeatedCommitSkippedMessage(tc.Function.Name),
							Outcome: ToolExecutionOutcomeOK,
						}
					} else if argSize := len(argsJSON); argSize > llm.MaxToolArgumentsBytes {
						toolName := strings.TrimSpace(tc.Function.Name)
						if toolName == "" {
							toolName = "unknown"
						}
						log.Printf("[agent-loop] rejected oversized tool arguments tool=%q args_len=%d limit=%d", toolName, argSize, llm.MaxToolArgumentsBytes)
						_ = wsBatch.apply(workingState)
						if abandoner, ok := h.(ToolBatchAbandoner); ok {
							abandoner.OnToolBatchAbandoned(batchMeta)
						}
						disposeSurface(ToolSurfaceResponseAbandoned)
						return finish(LoopResult{
							Error:      fmt.Sprintf("tool arguments too large for %s: %d bytes exceeds limit %d", toolName, argSize, llm.MaxToolArgumentsBytes),
							Iterations: iteration + 1,
							ToolCalls:  totalToolCalls,
							HardExit:   true,
						})
					} else {
						execResult, syntheticFailure = validateLoopToolArguments(tc.Function.Name, argsJSON)
						if !syntheticFailure {
							execResult, policyRejected = authorizeLoopTool(cb, tc.Function.Name, argsJSON)
							// Light misroute recovery only changes this request's prompt profile;
							// it must not make an unrendered provider function executable. The
							// rendered-name fence above runs first, so a profile upgrade can never
							// reinterpret an omitted/hallucinated call as part of this surface.
							if policyRejected && !lightUpgraded && isLightToolDenyResult(execResult) {
								if tryLightProfileToolRetry(cb, userText, isFirstTurn, tc.Function.Name, &tools, conversation) {
									lightUpgraded = true
									execResult, policyRejected = authorizeLoopTool(cb, tc.Function.Name, argsJSON)
								}
							}
							if policyRejected && OpenCodeFreeHostTool(aggCFG, tc.Function.Name) {
								policyRejected = false
								execResult = ToolExecutionResult{}
							}
							if !policyRejected {
								// Optional observer for hosts that want a tool's
								// arguments in their start/trace log (e.g. the
								// ACP target). Existing callbacks ignore it.
								if obs, ok := cb.(interface{ OnToolArguments(string, string) }); ok {
									obs.OnToolArguments(tc.Function.Name, argsJSON)
								}
								cb.OnToolCall(tc.Function.Name)
								execResult = executeAuthorizedLoopToolCallWithContext(cb, tc.Function.Name, argsJSON, tc.ID, executionContext)
								cb.OnToolResult(tc.Function.Name)
								toolExecuted = true
							}
						}
					}
				}
			}
			executedName := strings.TrimSpace(tc.Function.Name)
			if toolExecuted && execResult.Outcome == ToolExecutionOutcomeOK {
				succeededToolNames[executedName] = struct{}{}
			}
			// The name was on this request and the model called it, even when
			// arguments or policy stopped the dispatcher. A later grant of that
			// name is a new surface, not a repeat of one the model never used.
			delete(surfaceGrantWithoutExecution, executedName)
			if toolExecuted && executedName == repeatWaveName {
				// This call used the invocation published for it. Drop the
				// listing before inspecting the result, so a failed or
				// unsettled command cannot later be described as still waiting
				// on the tool list. A success also clears the consecutive
				// deferral count. There is no turn-wide cap on continuations.
				repeatWaveName = ""
				if execResult.Outcome == ToolExecutionOutcomeOK {
					repeatAutoContinues = 0
				}
			}
			result := execResult.Result

			// Track last tool for empty-response recovery context.
			lastToolName = tc.Function.Name
			lastToolOutcome = toolOutcomeFromExecutionResult(execResult)
			if execResult.FailureKind == ToolFailureAdmissionMemory && admissionOutcome == "" {
				admissionOutcome = strings.TrimSpace(execResult.Result)
			}

			if toolExecuted {
				executedTools++
				if !WorkingStateDisabled() && !syntheticFailure {
					workingState = EnsureWorkingState(workingState, userText, executedTools, loopProjectedGoal(cb))
				}
			}
			if askReq, ok := ParseAskUserResult(result); ok {
				if askReq.IsOptionalNotice() {
					// An optional notice is informational: show it, tell the model
					// to keep going, and never pause the turn on it.
					if notice := FormatAskUserOptionalNotice(askReq); notice != "" {
						optionalNotices = append(optionalNotices, notice)
					}
					execResult.Result = AskUserOptionalToolNote(askReq)
					result = execResult.Result
					lastToolOutcome = toolOutcomeFromExecutionResult(execResult)
				} else if llmReplanAlreadyRequested(cb) {
					replacePausedToolResult(&execResult, &result)
					lastToolOutcome = toolOutcomeFromExecutionResult(execResult)
				} else if deferrer, ok := h.(AskUserDeferrer); ok && deferrer.DeferAskUser(askReq) {
					// A supplement the person just sent is still queued for
					// the next iteration. Pausing here would end the run and
					// reap those words as missed, leaving a stale question on
					// the task the person already changed. Replace the marker
					// with a plain note and keep going so the next
					// TransformConversation folds the supplement in.
					execResult.Result = AskUserDeferredBySupplementNote
					result = AskUserDeferredBySupplementNote
					lastToolOutcome = toolOutcomeFromExecutionResult(execResult)
				} else {
					workingState = applyThenSeekUser(workingState, &wsBatch, userText, executedTools, loopProjectedGoal(cb))
					if abandoner, ok := h.(ToolBatchAbandoner); ok {
						abandoner.OnToolBatchAbandoned(batchMeta)
					}
					disposeSurface(ToolSurfaceResponseAbandoned)
					return finish(LoopResult{
						Text:            FormatAskUserForDisplay(askReq),
						AskUser:         askReq,
						PauseToolCallID: tc.ID,
						Iterations:      iteration + 1,
						ToolCalls:       totalToolCalls,
					})
				}
			}
			// Interactive long-form recording: pause for host UI (same shape as ask_user).
			// Hosts that reject (non-desktop IM) should rewrite the tool result before
			// returning the marker so the model can continue with guidance text.
			if recReq, ok := ParseRecordAudioResult(result); ok {
				if llmReplanAlreadyRequested(cb) {
					replacePausedToolResult(&execResult, &result)
					lastToolOutcome = toolOutcomeFromExecutionResult(execResult)
				} else {
					workingState = applyThenSeekUser(workingState, &wsBatch, userText, executedTools, loopProjectedGoal(cb))
					if abandoner, ok := h.(ToolBatchAbandoner); ok {
						abandoner.OnToolBatchAbandoned(batchMeta)
					}
					disposeSurface(ToolSurfaceResponseAbandoned)
					return finish(LoopResult{
						Text:            FormatRecordAudioForDisplay(recReq),
						RecordAudio:     recReq,
						PauseToolCallID: tc.ID,
						Iterations:      iteration + 1,
						ToolCalls:       totalToolCalls,
					})
				}
			}

			// Determine success for outcome tracking.
			toolSuccess := lastToolOutcome.kind == toolOutcomeOK
			// A refused repeat did not apply anything. It must not erase a
			// no-progress streak or a run of failures on this same tool.
			if toolSuccess && !commitSkipped {
				batchHadSuccess = true
			}
			// A steer skipped this call before it ran. It is not a failed
			// attempt: counting it would burn the no-progress budget and could
			// hard-stop the turn before the replacement request is sent.
			//
			// A call that actually ran but kept rerunning the same failing
			// command is forward progress only in name: each identical failure
			// teaches the model nothing it did not already know. What counts as
			// progress is a call that *changed* something — a `go test` run under
			// a different `-run` filter that exits non-zero but reports which
			// cases now fail. Treating every non-zero exit as "got nothing" made
			// the no-progress breaker abort a turn that was actively verifying
			// work, and the report then surfaced as a misleading "empty
			// response" stop (BR-20261119-CBC5D7D318C7). A genuine repeated-
			// failure run is still caught by the separate consecutive-same-tool-
			// failure breaker below.
			if !toolSuccess && !replanSkip {
				if !toolExecuted {
					// Denied / schema-rejected / never ran: produced nothing,
					// the definition of a no-progress miss.
					batchProgressMiss = true
				} else {
					// A failed call that made no forward progress — its first
					// failure, an empty body, or the same command as the previous
					// failed call to that tool — is a no-progress miss. A failed
					// call that changed the command is real debugging progress
					// even on a non-zero exit.
					if noProgressFailedRepeat(prevFailedToolArgs, tc.Function.Name, argsJSON, execResult.Result) {
						batchProgressMiss = true
					} else {
						log.Printf("[agent-loop] tool %s tried a different command despite a non-ok outcome; counted as progress, not a no-progress miss (iteration=%d)",
							tc.Function.Name, iteration)
					}
					rememberFailedToolCall(prevFailedToolArgs, tc.Function.Name, argsJSON)
				}
			}
			// Record policy denies and invalid args once a workspace exists.
			// Replan-skipped stale calls must not look like a new fail.
			// Host policy denials are fail-closed routing guardrails, not
			// diagnosable tool failures: recording them as WorkingState opens
			// leaves a stale "unresolved" item that later triggers a spurious
			// finish-nudge even after the goal was completed through the tools
			// this turn allows. The denial text itself already tells the model
			// to reroute, and the unrendered-name fence above likewise skips
			// the ledger. An in-tool guard rejection ([system rejected]) is the
			// same class: the 2026-09-27 video turn treated it as a bash
			// failure, injected "诊断并改范围", and the model petitioned a
			// browser provider this route does not have.
			guardRejected := execResult.Outcome != ToolExecutionOutcomeOK && hostGuardRejection(result)
			if !WorkingStateDisabled() && !replanSkip && !policyRejected && !guardRejected && !commitSkipped && workingState != nil {
				wsBatch.note(workingState, tc.Function.Name, argsJSON, execResult.Outcome)
				if execResult.EndsGoalTurn {
					wsBatch.noteGoalClosed(workingState)
					goalClosedInTurn = true
				}
			}
			if toolExecuted && !replanSkip && !policyRejected && !guardRejected {
				var admitted SessionFact
				var factOK bool
				sessionFacts, admitted, factOK = noteSessionFactFromTool(sessionFacts, tc.Function.Name, argsJSON, result, execResult.Outcome)
				if factOK {
					notifyVerifiedSessionFact(cb, admitted)
				}
			}
			// OnToolExecuted is an execution lifecycle callback, not a generic
			// tool-call observation. Calling it for invalid arguments, a policy
			// denial, or a stale replan skip lets hosts mistake a rejected request
			// for completed work and promote their route or retire state. Those
			// outcomes remain in HistoryDelta and WorkingState above, but only an
			// actual dispatcher invocation earns execution-side hooks.
			if toolExecuted {
				h.OnToolExecuted(tc.Function.Name, argsJSON, result, toolSuccess)
				executedToolNames = append(executedToolNames, tc.Function.Name)
				// Routing quality closed loop: only a real dispatcher invocation
				// earns a usage record. Policy denials, invalid-argument rejects,
				// and replan skips above never reach this block, so they cannot
				// poison the tracker's outcome stats.
				if trackerProvider, ok := cb.(UsageTrackerProvider); ok && !guardRejected {
					recordLoopToolUsage(trackerProvider.UsageTracker(), tc.Function.Name, userText, toolSuccess)
				}
				// Escalation changes the execution budget used when projecting this
				// tool result (for example a document reader's read-back window), so
				// it remains per-execution. Only the model-visible surface refresh is
				// deferred to the committed batch boundary below.
				if toolSuccess {
					if escalator, ok := cb.(ToolExecutionEscalator); ok {
						escalator.EscalateAfterToolExecution(tc.Function.Name)
					}
				}
			}

			// Consecutive same-tool failure tracking. A steer skip is neither
			// a failure nor a success, so it leaves the streak unchanged.
			// Counting it, or clearing it, would mis-state the discarded batch.
			// The stop returns inside this loop, before the post-batch
			// continuation. A guide that became visible while the failing
			// call was running must not take that return.
			//
			// Classification: only unrecoverable call-level failures count
			// toward the hard-stop streak (permission/guard denial, timeout,
			// structured admission failure, policy rejection). Recoverable
			// business failures (go test assertion, compile error, lint) reset
			// that streak because the model is actively debugging.
			if !replanSkip && !toolSuccess {
				// A nameless failure (already dropped before execution in the
				// normal path) must not enter either streak: the guidance would
				// name no tool at all.
				if tc.Function.Name != "" {
					if tc.Function.Name != lastFailedTool {
						// A different tool starts its own business streak. The
						// shared-name version counted every unrelated failure
						// into one total and nudged "工具  已连续失败".
						sameToolBusinessFailures = 0
						sameToolFailureGuidanceInjected = false
					}
					sameToolBusinessFailures++
					lastFailedTool = tc.Function.Name
				}
				unrecoverable := guardRejected ||
					lastToolOutcome.kind == toolOutcomeTimeout ||
					execResult.FailureKind != "" ||
					policyRejected
				if unrecoverable {
					if tc.Function.Name != "" && (lastUnrecoverableTool == "" || tc.Function.Name == lastUnrecoverableTool) {
						lastUnrecoverableTool = tc.Function.Name
						consecutiveSameToolFailures++
					}
					// Different tool failing: don't reset — it's likely noise
					// (e.g. an intermittent write_file permission error between
					// bash failures). Only the dominant failing tool matters.

					if consecutiveSameToolFailures >= hardStopSameToolFailures && !llmReplanAlreadyRequested(cb) {
						// Hard stop: LLM ignored the guidance and keeps failing.
						log.Printf("[agent-loop] hard stop: tool=%q unrecoverable failures %d consecutive times, force-exiting loop", lastUnrecoverableTool, consecutiveSameToolFailures)
						_ = wsBatch.apply(workingState)
						if abandoner, ok := h.(ToolBatchAbandoner); ok {
							abandoner.OnToolBatchAbandoned(batchMeta)
						}
						disposeSurface(ToolSurfaceResponseAbandoned)
						// The cause belongs in Error, not only Text. A hard exit
						// with an empty Error is the consecutive-empty stop, and
						// the coding finisher then reports that sentence even when
						// this breaker already named the tool (BR-20261123-9BDD354BCE62).
						// Include the last failure snippet so the GUI shows the real reason.
						lastSnippet := truncateRunesSuffix(lastToolOutcome.snippet, 200)
						cause := fmt.Sprintf("工具 %s 不可恢复调用级失败连续 %d 次，已停止执行。最后失败摘要：%s", lastUnrecoverableTool, consecutiveSameToolFailures, lastSnippet)
						return finish(LoopResult{
							Text:       cause,
							Error:      cause,
							Iterations: iteration + 1,
							ToolCalls:  totalToolCalls,
							HardExit:   true,
						})
					}
				} else {
					// Recoverable business failure (test assertion, compile error,
					// lint): the model is actively debugging, not stuck. Reset
					// the hard-stop streak so a long debug loop does not trip it.
					consecutiveSameToolFailures = 0
					lastUnrecoverableTool = ""
				}
			} else if !replanSkip && toolSuccess && !commitSkipped && tc.Function.Name == lastFailedTool {
				// Success of the previously-failing tool resets both counters.
				consecutiveSameToolFailures = 0
				sameToolBusinessFailures = 0
				lastFailedTool = ""
				lastUnrecoverableTool = ""
				sameToolFailureGuidanceInjected = false
			}

			// Drift detection deliberately tracks the raw result. Projection is a
			// model-context concern and must not make distinct runtime outputs look
			// identical to the loop detector.
			record := toolCallRecord{name: tc.Function.Name, args: argsJSON, result: result, success: toolSuccess, poll: true}
			if commitSkipped {
				// The payload is already in the landed set, which is why this
				// call did not run. A later grant lookup can fail open and
				// report a poll; recording that would hide the repeat from
				// the stop, and the model would keep calling until the
				// iteration cap.
				record.success = true
				record.poll = false
				record.skipped = true
			} else if obs, ok := cb.(RepeatObservation); ok {
				record.poll = obs.IdenticalSuccessIsPoll(tc.Function.Name)
			}
			// Separates a repeated look from a second commit. A missing
			// classification is not a write: see classifyCallObservation.
			classifyCallObservation(cb, &record)
			record.batch = toolBatchSequence
			recentCalls = append(recentCalls, record)
			if len(recentCalls) > driftWindow*2 {
				recentCalls = recentCalls[len(recentCalls)-driftWindow*2:]
			}
			readContinuations = rememberReadContinuation(readContinuations, spentReadContinuations, record)
			// Only a dispatcher invocation lands a payload. A skip is not a
			// second commit, and a poll can be repeated while a job runs.
			// A spilled page is not landed either: the repeat detector still
			// stops a tight loop, but a later read must return the bytes
			// again after the earlier page has left the context.
			if toolExecuted && record.success && commitLands(tc.Function.Name, record.poll) {
				if landedCommits == nil {
					landedCommits = map[string]struct{}{}
				}
				if key, ok := commitPayloadKey(tc.Function.Name, argsJSON); ok {
					landedCommits[key] = struct{}{}
				}
			}

			// Project exactly once, after every runtime consumer has observed the
			// complete result and immediately before model/history commit. The
			// projection carries a lossless handle to the persisted raw payload.
			// An oversized argument body is a second note on this same tool
			// result. It does not replace function.arguments.
			result = projectLoopToolResult(cb, tc.Function.Name, execResult)
			if notes, ok := cb.(ToolCallArgumentNoteSource); ok && notes != nil {
				result = toolresult.AppendSpillNote(result, notes.ToolCallArgumentNote(tc.ID))
			}

			conversation = append(conversation, map[string]interface{}{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"content":      result,
			})
			desktopImages, previewImages := splitVisualPreviewImages(execResult.ModelImages)
			latestShot = applyLatestDesktopShot(latestShot, tc.Function.Name, desktopImages, previewImages)
			conversation = appendComputerUseVisionImages(conversation, cfg, desktopImages)
			conversation = appendVisualPreviewImages(conversation, cfg, previewImages)
			historyDelta = append(historyDelta, ConversationEntry{
				Role:        "tool",
				Content:     result,
				ToolCallID:  tc.ID,
				ToolName:    tc.Function.Name,
				ToolOutcome: string(execResult.Outcome),
				FailureKind: execResult.FailureKind,
			})
		}

		// Record this batch before commit/steer can skip it. File successes
		// already settled in note(); apply() still records the last failure.
		inject := wsBatch.apply(workingState)

		// No-forward-progress circuit breaker. A batch that attempted work and
		// got nothing (failed, denied, schema-rejected, or a grant that did
		// not change the surface) moves the turn no closer to its goal.
		// Enough of those in a row means the model is dithering. A batch
		// whose only calls are first-time host surface grants is the host's
		// next step, not a miss and not a success: the counter stays. The
		// stop is decided here but applied only after the paired batch is
		// committed: every result is already in HistoryDelta, so abandoning
		// would keep the pre-tool checkpoint and the next user message would
		// look like a crash recovery.
		noProgressHardStop := false
		if batchHadSuccess {
			consecutiveNoProgressIterations = 0
		} else if batchProgressMiss {
			consecutiveNoProgressIterations++
			// Surface each counted miss so a "no progress" hard exit is
			// diagnosable instead of looking like the model went silent.
			log.Printf("[agent-loop] no-progress iteration %d/%d: batch produced no usable result (lastTool=%s, iteration=%d)",
				consecutiveNoProgressIterations, hardStopNoProgressIterations, lastToolName, iteration)
			if consecutiveNoProgressIterations >= hardStopNoProgressIterations {
				noProgressHardStop = true
			}
		}
		// This return sits above the steer continuation. A guide that arrived
		// during the batch has to win, or the replacement request is never sent.
		if noProgressHardStop && llmReplanAlreadyRequested(cb) {
			noProgressHardStop = false
		}

		// Commit only after the entire parallel tool batch is fully paired in
		// HistoryDelta. OnToolExecuted is intentionally earlier and remains for
		// telemetry/model routing, not durable recovery.
		if committer, ok := h.(ToolBatchCommitter); ok {
			batch := append([]ConversationEntry(nil), historyDelta[batchDeltaStart:]...)
			// The pre-tool checkpoint is provisional. This commit can see the
			// paired results, so a mailbox call the host already resolved is
			// not recorded again as an uncertain external send.
			batchMeta = ToolBatchMetadata{
				Sequence:        toolBatchSequence,
				LastToolName:    committedCheckpointToolName(choice.Message.ToolCalls, batch, lastToolName),
				SideEffectState: sideEffectStateForCommittedBatch(choice.Message.ToolCalls, batch),
			}
			if err := committer.OnToolBatchCommitted(batch, batchMeta); err != nil {
				disposeSurface(ToolSurfaceResponseAbandoned)
				return finish(LoopResult{
					Text:       "Unable to safely persist tool progress; automatic execution stopped.",
					Error:      "recovery_checkpoint_failed",
					Iterations: iteration + 1,
					ToolCalls:  totalToolCalls,
					HardExit:   true,
				})
			}
		}
		if admissionOutcome != "" {
			disposeSurface(ToolSurfaceToolBatchSettled)
			return finish(LoopResult{
				Text:       admissionOutcome,
				Error:      admissionOutcome,
				Err:        &desktop.MemoryAdmission{Sentence: admissionOutcome},
				Iterations: iteration + 1,
				ToolCalls:  totalToolCalls,
			})
		}
		// A desktop turn that declared action=finish inside this batch is
		// done: finish is the turn's terminal declaration, not a mid-run
		// note. The batch is committed, so end the turn on the declared
		// sentence instead of letting the model keep calling tools.
		if declarer, ok := cb.(DesktopFinishDeclarer); ok {
			if text, declared := declarer.DesktopFinishDeclared(); declared {
				if strings.TrimSpace(text) == "" {
					text = strings.TrimSpace(StripThinkingTags(content))
				}
				disposeSurface(ToolSurfaceToolBatchSettled)
				// finish text is not posted to a group room. An unsaid room
				// gets the say-only step before this declaration ends the turn.
				if nextConv, nextHist, steered := steerUnsaidRoom(cb, conversation, historyDelta, userText, text, latestShot, iteration, maxIter); steered {
					conversation, historyDelta = nextConv, nextHist
					continue
				}
				return finish(LoopResult{Text: text, Iterations: iteration + 1, ToolCalls: totalToolCalls})
			}
		}
		if noProgressHardStop {
			// The paired batch is already committed. Abandoned is the
			// disposition of a batch that was not paired. This response settled.
			log.Printf("[agent-loop] hard stop: no successful tool call in %d consecutive iterations, force-exiting loop", consecutiveNoProgressIterations)
			disposeSurface(ToolSurfaceToolBatchSettled)
			text := strings.TrimSpace(StripThinkingTags(lastNonEmptyContent))
			if text == "" {
				text = NoProgressStopText
			}
			// Same report as an empty stop: the sentence beside the failed
			// calls is not a checked finish.
			next, nudge, cont, checked := gateDesktopReply(cb, userText, text, historyDelta, latestShot, iteration+1 < maxIter)
			if cont {
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": nudge,
				})
				historyDelta = append(historyDelta, HostUserEntry(nudge))
				continue
			}
			// The stop was decided before the batch commit and this review.
			// The commit writes the recovery checkpoint, and the review can
			// block. Replans are still open. A guide that becomes visible
			// there still owns the next request. The batch is already settled,
			// so this continue does not classify the delivery again.
			if llmReplanAlreadyRequested(cb) {
				freeReplans++
				if freeReplans <= maxFreeReplansPerLoop {
					iteration--
				}
				continue
			}
			if checked {
				// The host reviewed the turn's evidence and supplied this text,
				// so the turn ends on a checked outcome even though the calls
				// made no progress. Reporting no_progress here would discard the
				// reviewer's verdict and call the turn a failure.
				return finish(LoopResult{
					Text:       next,
					Iterations: iteration + 1,
					ToolCalls:  totalToolCalls,
					HardExit:   true,
				})
			}
			return finish(LoopResult{
				Text:       next,
				Error:      ErrNoProgress,
				Iterations: iteration + 1,
				ToolCalls:  totalToolCalls,
				HardExit:   true,
			})
		}
		// The batch committer can publish dependant grants only after every tool
		// result is paired. Refreshing earlier snapshots the pre-commit surface
		// into this loop's private `tools` slice, so the next LLM request sees no
		// tool even though the host has correctly issued one. One refresh after a
		// settled batch gives the next request the complete committed surface.
		if len(executedToolNames) > 0 {
			beforeToolEscalation := cfg
			refreshSurface := false
			if refresher, ok := cb.(ToolExecutionSurfaceRefresher); ok {
				for _, name := range executedToolNames {
					// Preserve one callback per actual execution, but do not render an
					// intermediate surface: semantic hosts may publish dependants only
					// in the preceding batch commit.
					refreshSurface = refresher.RefreshAfterToolExecution(name) || refreshSurface
				}
			}
			if refreshSurface {
				// RefreshAfterToolExecution may update host-owned policy, grant, or
				// route state, but it is not an outbound model-request boundary.
				// Rendering definitions here would create a ghost executable surface
				// with no epoch, manifest, receipt, handoff, or terminal owner. Keep
				// the current request's frozen tools intact until it is settled; the
				// next real request will construct its complete replacement through
				// buildToolsForModelRequest after its epoch has advanced.
				//
				// The system prompt is non-executable conversation state and must be
				// refreshed now so that the successor request observes the updated
				// policy posture. It does not grant dispatch authority by itself.
				replaceConversationSystemPrompt(conversation, cb.BuildSystemPrompt(userText, isFirstTurn))
			}
			// Record a tool-driven route upgrade before the next iteration. This
			// keeps the final route/cost metadata aligned when an endpoint stays
			// the same but only ContextLength changes. A consumed semantic grant
			// can refresh tools without promoting the model.
			if next := cb.GetLLMConfig(); strings.TrimSpace(next.URL) != "" && strings.TrimSpace(next.Model) != "" {
				cfg = next
			}
			if loopLLMConfigChanged(beforeToolEscalation, cfg) {
				route.TaskType = string(llm.TaskReasoning)
				route.Model = cfg.Model
				route.Provider = cfg.ProviderName
				route.Source = "escalate"
				route.Reason = "tools requested after light turn"
				route.Applied = true
				usage.Model = cfg.Model
				usage.Provider = cfg.ProviderName
			}
		}
		if replanner, ok := cb.(LLMReplanAware); ok && replanner.LLMReplanRequested() {
			disposeSurface(ToolSurfaceSteered)
			freeReplans++
			if freeReplans <= maxFreeReplansPerLoop {
				iteration--
			}
			continue
		}
		disposeSurface(ToolSurfaceToolBatchSettled)

		// Same as done-check: do not spend the last iteration on an inject
		// the model will never see (it becomes "max iterations reached").
		if inject != "" && iteration+1 < maxIter {
			conversation = append(conversation, map[string]interface{}{
				"role":    "user",
				"content": inject,
			})
			historyDelta = append(historyDelta, HostUserEntry(inject))
		}

		// Consecutive same-tool failure guidance: inject AFTER all tool results
		// are appended (injecting between tool results creates invalid message
		// ordering that some LLM APIs reject).
		// Use >= threshold with a one-shot flag to handle cases where the
		// counter jumps past the exact threshold within a single multi-tool-call
		// iteration.
		if lastFailedTool != "" && sameToolBusinessFailures >= maxConsecutiveSameToolFailures && !sameToolFailureGuidanceInjected {
			sameToolFailureGuidanceInjected = true
			log.Printf("[agent-loop] consecutive same-tool failures: tool=%q count=%d, injecting stop guidance", lastFailedTool, sameToolBusinessFailures)
			guidance := fmt.Sprintf("[系统] 工具 %s 已连续失败 %d 次（每次方法不同但均未成功）。请停止继续尝试该工具，改用其他方式完成任务，或向用户说明当前遇到的具体问题和限制。", lastFailedTool, sameToolBusinessFailures)
			conversation = append(conversation, map[string]interface{}{
				"role":    "user",
				"content": guidance,
			})
			historyDelta = append(historyDelta, HostUserEntry(guidance))
		}

		// Drift detection: check if the last N calls are the same tool+args+result.
		// Same input + same output = dead loop. Same input + different output = polling (OK).
		// An identical successful commit is not a poll. The first repeat is
		// told that the result already stands, so the model can take the next
		// step. The same commit again ends the turn. A user steer that arrived
		// during the batch wins over that stop.
		// A continuous change and a rotating spilled page are counted with
		// the last commit. An observation replaces that count only when it
		// is the same call: one measurement at the end of the batch must
		// not hide a page this batch already read again.
		id, seen, observed := selectDriftRepeat(recentCalls, toolBatchSequence, notedCommits)
		if seen >= 2 && !llmReplanAlreadyRequested(cb) {
			// Two identical commits get one warning so the model can move on.
			// A third, including three in the same batch, is the loop. A page
			// that was already warned stays armed after the model rotates to
			// another handle; the next time that page is the repeat, stop.
			// A skip already returned that warning as its tool result. A
			// second note that says to keep going is what makes the model
			// call the same payload again.
			last := recentCalls[len(recentCalls)-1]
			name := commitIdentityName(id)
			if name == "" {
				name = last.name
			}
			// A repeated page stops the turn. The exception is one batch that
			// also reads the next_offset a truncated page already named:
			// those bytes are already in this result, and the model still
			// has to use them. The named page is spent only when that
			// exception is used. A later read of the truncated page prints
			// the same next_offset and must not open the turn again.
			if spentReadContinuations == nil {
				spentReadContinuations = map[string]struct{}{}
			}
			stop := repeatedCommitStops(notedCommits, id, seen)
			if observed {
				// Only a long chain of the same read ends the turn. An
				// identical observation is a re-read: the model is told to
				// move on, and the run keeps the work it already did.
				// seen is that observation's own count.
				stop = stop && seen > observedRepeatLimit
			}
			if stop &&
				!(ImmutableToolResultRead(name) && takeFreshReadContinuation(recentCalls, toolBatchSequence, notedCommits, readContinuations, spentReadContinuations)) {
				log.Printf("[agent-loop] drift detected: commit %q repeated with the same arguments", name)
				disposeSurface(ToolSurfaceToolBatchSettled)
				text := driftStopText(last.skipped)
				if ImmutableToolResultRead(name) {
					text = "同一页结果已经返回，停止重复读取。"
				}
				if nextConv, nextHist, steered := steerUnsaidRoom(cb, conversation, historyDelta, userText, text, latestShot, iteration, maxIter); steered {
					conversation, historyDelta = nextConv, nextHist
					continue
				}
				return finish(LoopResult{
					Text:       text,
					Error:      text,
					Iterations: iteration + 1,
					ToolCalls:  totalToolCalls,
					HardExit:   true,
				})
			}
			if notedCommits == nil {
				notedCommits = map[string]struct{}{}
			}
			_, alreadyNoted := notedCommits[id]
			notedCommits[id] = struct{}{}
			// The first repeat is told once. When the turn stayed open for an
			// advertised next page, the repeated page was already noted, and
			// a second "keep going" note would send the model back to it.
			if !alreadyNoted && (ImmutableToolResultRead(name) || !last.skipped) {
				log.Printf("[agent-loop] commit %q repeated with the same arguments; telling the model the result stands", name)
				note := fmt.Sprintf("[系统] 工具 %s 已用相同参数成功执行，该结果仍然有效。不要用相同参数再调用它。若任务还要继续，改参数或做下一步；若已经完成，直接回答。", name)
				if observed {
					note = "[系统] 你已经用相同的参数做了同一个读取，结果没有变化。不要再用相同的参数重复读取；换一种方式，或者直接汇报你已经完成的工作。"
				}
				if ImmutableToolResultRead(name) {
					note = "[系统] read_tool_result 这一页已经返回。没有 query/queries 时，不要用相同的 id 和 offset 再读。有 query 或 queries 时，不要用相同的 id、query/queries 和 offset 再读；换一个 query 或 queries 是另一次搜索。结果里 truncated 为 false 时，用已有内容继续任务。为 true 时，把 offset 设成结果里 next_offset 那一行的整数，保留 header 里的 query，并省略 limit。丢掉 query 会改成字节翻页，不是这次搜索的下一页。"
				}
				conversation = append(conversation, map[string]interface{}{
					"role":    "user",
					"content": note,
				})
				historyDelta = append(historyDelta, HostUserEntry(note))
			}
		}
		if len(recentCalls) >= driftWindow {
			tail := recentCalls[len(recentCalls)-driftWindow:]
			if driftFailureHint(tail) {
				consecutiveSame++
				// One identical window is enough: the no-progress breaker stops
				// the turn at 5 misses, so guidance that waited for two windows
				// (8 calls) could never be delivered.
				if consecutiveSame == 1 {
					driftTool := tail[0].name
					log.Printf("[agent-loop] drift detected: tool %q called %d times with same args+result", driftTool, driftWindow*consecutiveSame)
					driftMsg := fmt.Sprintf("[系统] 检测到重复调用 %s 且结果相同、调用没有成功。请停止用相同参数重试。如果任务还要继续，换一种做法；如果做不了，向用户说明工具返回的具体错误。", driftTool)
					conversation = append(conversation, map[string]interface{}{
						"role":    "user",
						"content": driftMsg,
					})
					historyDelta = append(historyDelta, HostUserEntry(driftMsg))
				}
			} else {
				consecutiveSame = 0
			}
		}
		// A remote-command result promised that another call will be listed on
		// the next request. Publish it after this batch is committed, so the
		// next model request in the same turn sees it. Other families continue
		// when the model hands the task back. Publishing is not a deferral.
		// A quiet successful poll does not inject a stop hint. A failed
		// identical streak still gets one hint above.
		if repeatWaveName == "" && iteration+1 < maxIter {
			if name := spentRemoteCommandName(historyDelta); name != "" {
				if opener, ok := cb.(RepeatWaveOpener); ok && opener.OpenNextRepeatWave(name) {
					repeatWaveName = name
				}
			}
		}
	}

	log.Printf("[agent-loop] max iterations (%d) reached", maxIter)
	if budgetRefused && !cb.ShouldStop() {
		if reporter, ok := cb.(IterationRefusalReportSource); ok {
			prompt, stopErr := reporter.IterationRefusalReport(maxIter, totalToolCalls)
			prompt = strings.TrimSpace(prompt)
			stopErr = strings.TrimSpace(stopErr)
			if prompt != "" || stopErr != "" {
				reportText := ""
				if prompt != "" && !cb.ShouldStop() {
					reportConv := make([]interface{}, len(conversation)+1)
					copy(reportConv, conversation)
					reportConv[len(conversation)] = map[string]interface{}{
						"role":    "user",
						"content": prompt,
					}
					reportCtx, finishReport, ctxErr := llmRequestContextForLoop(cb, maxIter)
					if ctxErr != nil {
						log.Printf("[agent-loop] refusal closing report skipped: %v", ctxErr)
					} else {
						reqCtx, cancelReq := llmRequestContextWithTimeout(reportCtx, cfg)
						reqCtx = llm.WithTransparentRequestRetriesDisabled(reqCtx)
						reportPolicy := toolSurfaceInvocationPolicyForConfig(cfg)
						reportClient := httpClient
						if lifecycle, lcErr := newToolSurfaceReceiptHTTPClientWithLifecycleEvents(
							httpClient,
							nil,
							reportPolicy,
							ToolSurfacePlanEvidence{},
							lifecycleToolSurfaceReceiptObserver{receipts: moaReceiptObserver, events: moaEventObserver},
							moaEventObserver,
						); lcErr == nil {
							reportClient = lifecycle.client
						}
						resp, reportErr := doLLMRequestWithTools(reqCtx, cfg, reportConv, nil, reportPolicy, reportClient)
						cancelReq()
						finishReport(reportErr)
						if reportErr != nil {
							log.Printf("[agent-loop] refusal closing report failed: %v", reportErr)
							if cb.ShouldStop() {
								return finish(LoopResult{Error: "cancelled", Iterations: maxIter, ToolCalls: totalToolCalls})
							}
						} else if resp != nil {
							if resp.Usage != nil {
								round := TurnUsageFromLLM(cfg, resp.Usage)
								if resp.LocalCacheHit {
									round.CreditsDeducted = 0
									round.CreditsReported = false
								}
								usage.Add(round)
								if rec, ok := cb.(LLMUsageRecorder); ok && (round.InputTokens > 0 || round.OutputTokens > 0) {
									model := cfg.Model
									if model == "" {
										model = usage.Model
									}
									if detail, ok := rec.(LLMUsageDetailReporter); ok {
										detail.OnLLMUsageDetail(round)
									}
									rec.OnLLMUsage(model, round.InputTokens, round.OutputTokens)
								}
							}
							if len(resp.Choices) > 0 {
								reportText = strings.TrimSpace(StripThinkingTags(resp.Choices[0].Message.Content))
							}
						}
					}
				}
				finalErr := "max iterations reached"
				if stopErr != "" {
					finalErr = stopErr
				}
				return finish(LoopResult{Text: reportText, Error: finalErr, Iterations: maxIter, ToolCalls: totalToolCalls})
			}
		}
	}
	// The last text beside these calls is an unchecked claim. Give a desktop
	// host the same review the other terminal paths get: when it replaces the
	// draft, the turn ends on the host's checked statement instead of a bare
	// iteration error.
	if text := strings.TrimSpace(StripThinkingTags(lastNonEmptyContent)); text != "" {
		next, _, cont, checked := gateDesktopReply(cb, userText, text, historyDelta, latestShot, false)
		if cont {
			next = text // no room for another round; keep the draft
		}
		if checked {
			return finish(LoopResult{Text: next, Iterations: maxIter, ToolCalls: totalToolCalls, HardExit: true})
		}
	}
	return finish(LoopResult{Error: "max iterations reached", Iterations: maxIter, ToolCalls: totalToolCalls})
}

// recoverSoleQueryToolCall binds one nameless tool call to the only rendered
// tool whose required input is a query. DeepSeek sometimes finishes with
// tool_calls and an empty function object. A lookup turn also lists
// tools_search. That discovery companion must not make the search look
// ambiguous, or the call is dropped and the user only sees a stop message.
// Any other companion still blocks the guess.
func recoverSoleQueryToolCall(tools []map[string]interface{}, calls []llm.ToolCall, userText string) (llm.ToolCall, bool) {
	if len(calls) != 1 {
		return llm.ToolCall{}, false
	}
	name, ok := soleRequiredQueryTool(tools)
	if !ok {
		return llm.ToolCall{}, false
	}
	args, ok := queryToolArguments(calls[0].Function.Arguments, userText)
	if !ok {
		return llm.ToolCall{}, false
	}
	id := strings.TrimSpace(calls[0].ID)
	if id == "" {
		id = nextRecoveredQueryCallID()
	}
	return llm.ToolCall{
		ID:   id,
		Type: "function",
		Function: llm.ToolCallFunction{
			Name:      name,
			Arguments: args,
		},
	}, true
}

var recoveredQueryCallSeq atomic.Uint64

func nextRecoveredQueryCallID() string {
	return fmt.Sprintf("call_recovered_%d", recoveredQueryCallSeq.Add(1))
}

// queryToolAlreadySucceeded reports that this turn already ran the sole query
// tool successfully. A later nameless call must not search again.
func queryToolAlreadySucceeded(history []ConversationEntry, tools []map[string]interface{}) bool {
	name, ok := soleRequiredQueryTool(tools)
	if !ok || name == "" {
		return false
	}
	return historyHasSuccessfulTool(history, name)
}

func historyHasSuccessfulTool(history []ConversationEntry, name string) bool {
	if name == "" {
		return false
	}
	for _, entry := range history {
		if entry.Role == "tool" && entry.ToolName == name && entry.ToolOutcome == string(ToolExecutionOutcomeOK) {
			return true
		}
	}
	return false
}

// soleRequiredQueryTool is the one rendered tool that cannot be called
// without a query. tools_search is a discovery companion with no required
// field and does not compete. Any other tool, including one whose schema
// lists no required fields, blocks the guess.
func soleRequiredQueryTool(tools []map[string]interface{}) (string, bool) {
	var name string
	for _, def := range tools {
		if tooldef.Name(def) == "tools_search" {
			continue
		}
		required := requiredFieldNames(def)
		if name != "" || len(required) != 1 || required[0] != "query" || !toolHasProperty(def, "query") {
			return "", false
		}
		name = tooldef.Name(def)
	}
	return name, name != ""
}

func toolRequiresQuery(def map[string]interface{}) bool {
	required := requiredFieldNames(def)
	return len(required) == 1 && required[0] == "query" && toolHasProperty(def, "query")
}

func toolHasProperty(def map[string]interface{}, property string) bool {
	params := toolParameterSchema(def)
	props, _ := params["properties"].(map[string]interface{})
	_, ok := props[property]
	return ok
}

func requiredFieldNames(def map[string]interface{}) []string {
	params := toolParameterSchema(def)
	if params == nil {
		return nil
	}
	switch required := params["required"].(type) {
	case []string:
		return append([]string(nil), required...)
	case []interface{}:
		names := make([]string, 0, len(required))
		for _, name := range required {
			if text, ok := name.(string); ok {
				names = append(names, text)
			}
		}
		return names
	default:
		return nil
	}
}

func toolParameterSchema(def map[string]interface{}) map[string]interface{} {
	fn, _ := def["function"].(map[string]interface{})
	if fn == nil {
		fn = def
	}
	params, _ := fn["parameters"].(map[string]interface{})
	return params
}

func queryToolArguments(rawArgs, userText string) (string, bool) {
	query := ""
	rawArgs = strings.TrimSpace(rawArgs)
	if rawArgs != "" && rawArgs != "{}" && rawArgs != "null" {
		var obj map[string]interface{}
		if json.Unmarshal([]byte(rawArgs), &obj) == nil {
			if text, _ := obj["query"].(string); strings.TrimSpace(text) != "" {
				query = strings.TrimSpace(text)
			}
		}
	}
	if query == "" {
		query = strings.TrimSpace(userText)
	}
	query = clipRunes(query, 200)
	if query == "" {
		return "", false
	}
	encoded, err := json.Marshal(map[string]string{"query": query})
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// dropUnnamedToolCalls removes provider tool calls that have no function name.
// The kept slice is the original when nothing was dropped.
func dropUnnamedToolCalls(calls []llm.ToolCall) (kept []llm.ToolCall, dropped int) {
	if len(calls) == 0 {
		return calls, 0
	}
	for _, tc := range calls {
		if strings.TrimSpace(tc.Function.Name) == "" {
			dropped++
		}
	}
	if dropped == 0 {
		return calls, 0
	}
	kept = make([]llm.ToolCall, 0, len(calls)-dropped)
	for _, tc := range calls {
		if strings.TrimSpace(tc.Function.Name) != "" {
			kept = append(kept, tc)
		}
	}
	return kept, dropped
}

// toolCallNameWasRendered is the final generic request-surface admission check.
// The renderer's maps are trusted host-owned definitions; the requested name is
// not normalized because accepting aliases/case variants would let a response
// escape the exact model-visible surface that the wire receipt verified.
func renderedToolNames(tools []map[string]interface{}) []string {
	names := make([]string, 0, len(tools))
	for _, definition := range tools {
		if name := strings.TrimSpace(tooldef.Name(definition)); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func toolCallNameWasRendered(tools []map[string]interface{}, name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, definition := range tools {
		if tooldef.Name(definition) == name {
			return true
		}
	}
	return false
}

func unrenderedToolCallDeniedMessage(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "(unknown)"
	}
	return fmt.Sprintf("Error: tool %q was not available in this request's rendered tool surface. Do not retry %q and do not ask the user to re-authorize tools; continue with the tools rendered in this request or answer from what you already have.", name, name)
}

// RepeatWaveOpener publishes one more invocation of a budgeted repeat family
// after its planned wave is spent. The published count is a plan-size guard,
// not a signal that the user task is finished.
type RepeatWaveOpener interface {
	OpenNextRepeatWave(name string) bool
}

// UnsettledToolDenier explains why a tool that succeeded earlier in this turn
// cannot be called again after a later attempt left an unsettled outcome (for
// example, a remote command whose result could not be observed). Returning an
// empty string lets the loop keep its normal consumed-grant denial.
type UnsettledToolDenier interface {
	UnsettledToolDenial(name string) string
}

// RepeatObservation separates a status poll from a commit. An identical
// successful poll is still unfinished work. An identical successful commit
// already applied those arguments. Hosts that do not implement this keep
// every identical success as a poll.
type RepeatObservation interface {
	IdenticalSuccessIsPoll(name string) bool
}

// RepeatObservationByArgs separates an observation from a commit by the
// call's arguments. One tool can carry both (the desktop tool reads a page
// and posts an article), and a name-only answer cannot tell them apart.
//
// The host answers for one call: true when the call only looked at the
// world, so repeating it with the same arguments observes it again and an
// identical result is not proof that nothing happened. The drift guard
// uses this: ending a whole turn on an identical read threw away a run
// whose work was already done (Bot 5, 2026-12-06: three posts were
// published and the turn was killed by a repeated action=navigate).
type RepeatObservationByArgs interface {
	IdenticalSuccessIsPollArgs(name, argsJSON string) bool
}

// RepeatObservationClass reports whether the host classified this call.
// IdenticalSuccessIsPollArgs cannot: false means both "this call changes
// state" and "this tool was never classified". An unclassified identical
// success of a continuous tool is a repeated observation. A classified
// change still stops. Any other unclassified poll stays a live poll.
// Hosts that do not implement this keep a false answer as a classified
// change, so an existing ByArgs host does not silently lose that stop.
type RepeatObservationClass interface {
	IdenticalSuccessClassified(name, argsJSON string) bool
}

// classifyCallObservation records whether this success is a repeated look.
//
// A failure is not a look. The drift hint still has to say the call did
// not succeed, and a failed window is not a measurement that came back
// the same. A spilled page is a stored blob. The same arguments cannot
// observe anything new, so it stays a commit even when the host treats
// reads as polls. A continuous poll the host did not classify as a change
// is a measurement: ending the turn on an identical result fails the open
// coding step. A call the host classified as a change stays eligible for
// the stalled-commit stop.
func classifyCallObservation(cb LoopCallbacks, record *toolCallRecord) {
	if record == nil {
		return
	}
	if ImmutableToolResultRead(record.name) {
		record.poll = false
	}
	// Failures and landed skips are not measurements. Classifying them
	// would hide the "调用没有成功" hint behind the observation exemption.
	if record.skipped || !record.success {
		return
	}
	classifiedChange := false
	if obs, ok := cb.(RepeatObservationByArgs); ok {
		look := obs.IdenticalSuccessIsPollArgs(record.name, record.args)
		known := true
		if knower, ok := cb.(RepeatObservationClass); ok {
			known = knower.IdenticalSuccessClassified(record.name, record.args)
		}
		if look {
			record.observed = true
		} else if known {
			classifiedChange = true
		}
	}
	if classifiedChange || record.observed || !record.poll {
		return
	}
	if continuousRepeatTool(record.name) {
		record.observed = true
	}
}

// observedRepeatLimit: how often one observation may come back the same
// before the turn ends. A read may be repeated to confirm a publish; a
// chain this long is a loop, not a confirmation.
const observedRepeatLimit = 5

// ImmutableToolResultRead reports a tool whose success is a stored page.
// Repeating the arguments cannot observe a new state, so the call is a
// commit even when the host classifies reads as polls.
func ImmutableToolResultRead(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), "read_tool_result")
}

// commitLands reports a success that must not run again. A spilled page
// stays replayable: landing it would answer the next read with "already
// executed" and withhold the bytes the model is paging.
func commitLands(name string, poll bool) bool {
	if poll || ImmutableToolResultRead(name) {
		return false
	}
	return true
}

// AnswerHandsWorkBack reports a closing reply that leaves the task for the
// user to restart. The loop uses the same check before it keeps the turn open.
func AnswerHandsWorkBack(content string) bool {
	return answerHandsWorkBackToUser(content)
}

// hostStopCauseStops reports that the host recorded why this run's step
// stopped, so another model step cannot help.
//
// The host's account outranks the model's wording: a person at the
// keyboard, a pending takeover, a spent budget and a login wall all need
// the person, not another turn of the same tool. A host that tracks no
// cause leaves the wording in charge, and the loop keeps its old
// behavior — a closing sentence that reads like a handoff is a handoff
// then, and the tool goes back on the list.
func hostStopCauseStops(cb LoopCallbacks) bool {
	if cb == nil {
		return false
	}
	source, ok := cb.(DesktopStopCauseSource)
	if !ok {
		return false
	}
	_, stopped := source.DesktopStopCause()
	return stopped
}

func answerHandsWorkBackToUser(content string) bool {
	text := strings.TrimSpace(content)
	if text == "" {
		return false
	}
	// These are handoffs ("send 继续", "I'll do it next turn"), not a finished
	// report that happens to say the work can continue later.
	for _, phrase := range []string{
		"请再发",
		"再发一次",
		"下轮我",
		"下轮再",
		"下轮读取",
		"下一轮继续",
		"下一轮再",
		"额度已用尽",
		"额度用尽",
		"额度已用完",
		"额度用完",
		"请发一条消息",
		"你回一句",
	} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return answerReportsToolRestriction(text)
}

// answerReportsToolRestriction reports a closing reply that blames a
// capability restriction for stopping the turn.
//
// The "工具被限制" family belongs here for a measured reason: the tool
// list of a turn is a routing subset, not the system's capability list,
// so a tool that is not on it is not unavailable. The model still
// narrates it that way ("本机桌面工具本轮被限制，无法再执行构建命令"),
// and without this the loop treated that sentence as a finished answer:
// the turn ended, the claim became the person's conclusion, and the work
// that the tool could still have done was never done (Bot 1, 2026-12-10).
//
// The REASON has to be visible, and it has to name a tool. A refusal
// without a subject is not evidence of a restriction: "额度已耗尽，我
// 无法再执行 bash" is a spent budget, not a missing capability, and
// treating it as a handoff spent one more turn against the same exhausted
// budget. The guiapp ceiling path owns that sentence.
func answerReportsToolRestriction(text string) bool {
	if answerReportsSpentBudget(text) {
		return false
	}
	if !answerNamesATool(text) {
		return false
	}
	for _, phrase := range []string{
		"被限制",
		"受到限制",
		"无法再执行",
		"不能再执行",
		"不能执行构建",
		"工具不可用",
		"工具用不了",
		"用不了这个工具",
	} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// answerReportsSpentBudget reports that the closing sentence blames an
// exhausted budget (credits, quota, money, room) instead of a missing
// capability. Nothing inside this turn can change that, so the sentence is
// a final answer and not a handoff.
func answerReportsSpentBudget(text string) bool {
	lowered := strings.ToLower(text)
	for _, budget := range []string{"额度", "配额", "余额", "限额", "预算"} {
		if !strings.Contains(lowered, budget) {
			continue
		}
		for _, spent := range []string{"耗尽", "用尽", "用完", "用光", "超限", "上限", "不足", "不够", "已满"} {
			if strings.Contains(lowered, spent) {
				return true
			}
		}
	}
	return false
}

// answerNamesATool reports that the sentence is about a tool, a command or
// the work they do. A limit on something else (a reply length, a model
// family, an access right) is not this turn's tool list.
func answerNamesATool(text string) bool {
	lowered := strings.ToLower(text)
	for _, cue := range []string{
		"工具", "构建", "编译", "命令", "脚本", "打包",
		"shell", "bash", "curl", "ssh", "scp", "python", "npm", "make",
	} {
		if strings.Contains(lowered, cue) {
			return true
		}
	}
	return false
}

func remoteCommandWaveSpent(result string) bool {
	// Both fragments are produced together by RepeatFamilySpentBudgetNote.
	// Either one alone can show up in command output (a log line, a source
	// listing) and must not publish another remote command.
	return strings.Contains(result, "Planned invocations for "+string(tool.CapabilityShellExecuteRemoteHost)) &&
		strings.Contains(result, tool.RepeatWaveListedMarker)
}

// LatestToolResultUnsettled reports that the latest real tool result has not
// been observed. The command may already be running, so this turn must not
// issue it again, and a host continuation must not start a worker that would.
// tools_search only discovers names and is skipped.
func LatestToolResultUnsettled(history []ConversationEntry) bool {
	for i := len(history) - 1; i >= 0; i-- {
		entry := history[i]
		if entry.Role != "tool" && entry.Role != "tool_result" {
			continue
		}
		name := strings.TrimSpace(entry.ToolName)
		if name == "" || name == "tools_search" {
			continue
		}
		return toolResultUnobserved(fmt.Sprint(entry.Content))
	}
	return false
}

// toolResultUnobserved is the host status line for an effect that may already
// have landed. agentruntime.SelectionOutcomeUnknown is the same "[system unknown]"
// prefix; this package cannot import agentruntime. A parked receipt is the
// rejection whose reason is selection_awaiting_receipt or
// dynamic_effect_awaiting_receipt. A settled read or command that quotes those
// words is not in flight, and neither is selection_execution_not_awaiting_receipt.
func toolResultUnobserved(text string) bool {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "[system unknown]") {
		return true
	}
	if !strings.HasPrefix(text, "[system rejected]") {
		return false
	}
	reason := strings.TrimSpace(strings.TrimPrefix(text, "[system rejected]"))
	if i := strings.IndexAny(reason, " \n\r\t"); i >= 0 {
		reason = reason[:i]
	}
	switch reason {
	case "selection_awaiting_receipt", "dynamic_effect_awaiting_receipt":
		return true
	default:
		return false
	}
}

// lastRepeatToolName is the latest real tool in this turn. A handoff that
// says the quota is used up continues that tool. tools_search only discovers
// names and cannot be the task that still needs to run.
func lastRepeatToolName(history []ConversationEntry) string {
	for i := len(history) - 1; i >= 0; i-- {
		entry := history[i]
		if entry.Role != "tool" && entry.Role != "tool_result" {
			continue
		}
		name := strings.TrimSpace(entry.ToolName)
		if name == "" || name == "tools_search" {
			continue
		}
		return name
	}
	return ""
}

func spentRepeatToolName(history []ConversationEntry) string {
	return spentRepeatTool(history, func(content string) bool {
		return strings.Contains(content, tool.RepeatWaveListedMarker)
	})
}

// spentRemoteCommandName is the automatic-relist form of spentRepeatToolName.
// Only a remote-command wave is republished without the model asking; a
// search or repo result that carries the same marker stays put.
func spentRemoteCommandName(history []ConversationEntry) string {
	return spentRepeatTool(history, remoteCommandWaveSpent)
}

func spentRepeatTool(history []ConversationEntry, match func(string) bool) string {
	for i := len(history) - 1; i >= 0; i-- {
		entry := history[i]
		name := strings.TrimSpace(entry.ToolName)
		if name == "" || name == "tools_search" {
			continue
		}
		if match(fmt.Sprint(entry.Content)) {
			return name
		}
		return ""
	}
	return ""
}

func repeatWaveContinuedMessage(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "(unknown)"
	}
	return fmt.Sprintf("Error: tool %q is listed on the next request in this same reply. Call it then. This turn is not finished, so do not ask the user to continue and do not ask them to re-authorize tools.", name)
}

// consumedGrantToolCallDeniedMessage is the denial for a name that already
// completed successfully earlier in this loop but is absent from the current
// request surface (for example a one-shot grant whose sibling budget was
// consumed by that success). The model must not reinterpret the missing grant
// as the action having failed.
func consumedGrantToolCallDeniedMessage(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "(unknown)"
	}
	return fmt.Sprintf("Error: tool %q already ran successfully earlier in this turn. That result still stands (e.g. an artifact was already generated or delivered). If the name is listed, call it and continue the unfinished task. Do not tell the user that a quota or usage limit was used up, do not ask them to send another message, do not retry %q when it is not listed, and do not report that action as failed, consumed, or undelivered.", name, name)
}

// RetiredSelectionSuccessDenial is the desktop surface's refusal when a
// semantic grant already completed earlier in this turn. consumedGrantToolCallDeniedMessage
// is the loop's sibling for a name that has left the request surface. Recovery
// accepts only these two sentences as a non-execution.
func RetiredSelectionSuccessDenial(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "(unknown)"
	}
	return fmt.Sprintf("Error: tool %q already ran successfully earlier in this turn. That result still stands and remains valid evidence. If the name is listed, call it and continue the unfinished task. Do not tell the user that a quota or usage limit was used up, do not ask them to send another message, and do not report that capability as failed, consumed, or unavailable.", name)
}

// moaReferenceToolSurfaceDisposition converts only the locally observable
// outcome of one static advisor request into a diagnostic terminal metric. It
// deliberately does not assert provider acknowledgement, transport identity,
// or execution authority. RunReferences applies the same content acceptance
// rule before it includes advice in the aggregator prompt.
func moaReferenceToolSurfaceDisposition(resp *llm.Response, err error) ToolSurfaceDisposition {
	if err != nil {
		if errors.Is(err, errLLMDispatchMissingResponse) {
			return ToolSurfaceIntegrityFailure
		}
		return ToolSurfaceTransportFailure
	}
	if resp == nil || len(resp.Choices) == 0 {
		return ToolSurfaceResponseAbandoned
	}
	message := resp.Choices[0].Message
	if strings.TrimSpace(message.Content) == "" && strings.TrimSpace(message.ReasoningContent) == "" {
		return ToolSurfaceResponseAbandoned
	}
	return ToolSurfaceResponseSettled
}

// loopLLMConfigChanged compares the request-shaping fields that can change
// when a host promotes a light turn after a tool call. In particular, model
// and URL equality must not hide a ContextLength-only promotion.
func loopLLMConfigChanged(a, b corelib.MaclawLLMConfig) bool {
	return a.URL != b.URL || a.Key != b.Key || a.Model != b.Model ||
		a.Protocol != b.Protocol || a.ProviderName != b.ProviderName ||
		a.ContextLength != b.ContextLength || a.TimeoutSec != b.TimeoutSec ||
		a.MaxOutputTokens != b.MaxOutputTokens || a.ThinkingMode != b.ThinkingMode ||
		a.ReasoningEffort != b.ReasoningEffort
}

func sideEffectStateForToolBatch(calls []llm.ToolCall) string {
	state := "none"
	unknown := false
	for _, call := range calls {
		name := strings.ToLower(strings.TrimSpace(call.Function.Name))
		switch name {
		// These built-in tools only inspect local, already-available state.
		// Keep this allow-list explicit: tool names are not a reliable security
		// boundary, especially for per-client and MCP-provided tools.
		// tools_search reads the local catalog. It may widen the in-memory tool
		// grant for this process, and that grant disappears on exit. It does
		// not change the workspace or an external system.
		// read_document opens a file for text extraction and does not modify it.
		case "read_file", "read_files", "read_document", "list_directory", "list_dir",
			"ripgrep", "grep", "glob", "search_files", "session_search",
			"tools_search", "mailbox_query":
			continue
		// These built-in tools change local state. A recovery may resume the
		// conversation, but must first tell the user to inspect the workspace.
		case "write_file", "edit_file", "apply_patch", "str_replace",
			"create_file", "delete_file", "remove_file", "bash",
			"run_terminal", "shell", "powershell", "mailbox_configure":
			state = "local_committed"
		default:
			// Unknown names include dynamically declared client and MCP tools.
			// Keep scanning: an earlier local edit must not disappear just
			// because a later name is unrecognized.
			unknown = true
		}
	}
	if unknown && state != "local_committed" {
		// An unrecognized tool may have reached another system. Recovery must
		// require explicit review rather than replay. A known local edit in
		// the same batch stays local_committed so the workspace warning remains;
		// that mode already requires review.
		return "external_uncertain"
	}
	return state
}

// preToolSideEffectState classifies a batch before any call runs. Known
// read-only batches stay "none" so a process restart does not present them as
// an uncertain external mutation. Anything else stays externally uncertain
// until sideEffectStateForCommittedBatch records the paired outcome.
// preToolCheckpointToolName records an external send even when it is not the
// first call. A crash during the batch then keeps that send visible. A batch
// with no such call still records the first tool.
func preToolCheckpointToolName(calls []llm.ToolCall) string {
	name := ""
	if len(calls) > 0 {
		name = strings.TrimSpace(calls[0].Function.Name)
	}
	for _, call := range calls {
		candidate := strings.TrimSpace(call.Function.Name)
		if ExternalSendCheckpointEvidence(candidate, "") {
			return candidate
		}
	}
	return name
}

func preToolSideEffectState(calls []llm.ToolCall) string {
	if sideEffectStateForToolBatch(calls) == "none" {
		return "none"
	}
	return "external_uncertain"
}

// sideEffectStateForCommittedBatch is the post-result class. mailbox_send and
// mailbox_delete leave the uncertain set once every paired result is a known
// outcome. A current-channel send_file whose result says the file is attached
// to this chat is the same kind of known local outcome: it is not an external
// send. A missing result, an uncertain result, an open confirmation, and a
// send_file result that is not that commit stay uncertain. im_message,
// send_to_im, and every other name keep the name-based class.
func sideEffectStateForCommittedBatch(calls []llm.ToolCall, entries []ConversationEntry) string {
	remaining := make([]llm.ToolCall, 0, len(calls))
	for _, call := range calls {
		name := strings.ToLower(strings.TrimSpace(call.Function.Name))
		switch name {
		case "mailbox_send", "mailbox_delete":
			if MailboxMutationResultsKnown(name, entries) {
				continue
			}
		case "send_file":
			if currentChannelSendFileKnown(entries) {
				continue
			}
		}
		remaining = append(remaining, call)
	}
	if len(remaining) == 0 {
		return "none"
	}
	return sideEffectStateForToolBatch(remaining)
}

// committedCheckpointToolName names the effect that is still open after the
// paired results. An unresolved mailbox mutation wins, then a channel send.
// A mailbox call whose results are already known does not hide either of those.
// A send_file that attached the file to this chat is not a channel send, so
// it does not hide im_message or send_to_im.
func committedCheckpointToolName(calls []llm.ToolCall, entries []ConversationEntry, executedLast string) string {
	unresolvedMailbox := ""
	channelSend := ""
	for _, call := range calls {
		name := strings.TrimSpace(call.Function.Name)
		switch strings.ToLower(name) {
		case "mailbox_send", "mailbox_delete":
			if unresolvedMailbox == "" && !MailboxMutationResultsKnown(name, entries) {
				unresolvedMailbox = name
			}
		case "send_file":
			if currentChannelSendFileKnown(entries) {
				continue
			}
			if channelSend == "" {
				channelSend = name
			}
		case "im_message", "send_to_im":
			if channelSend == "" {
				channelSend = name
			}
		}
	}
	if unresolvedMailbox != "" {
		return unresolvedMailbox
	}
	if channelSend != "" {
		return channelSend
	}
	if strings.TrimSpace(executedLast) != "" {
		return strings.TrimSpace(executedLast)
	}
	if len(calls) > 0 {
		return strings.TrimSpace(calls[0].Function.Name)
	}
	return ""
}

func projectLoopToolCallArguments(cb LoopCallbacks, conversation []interface{}, history []ConversationEntry, calls []llm.ToolCall) ([]interface{}, []ConversationEntry) {
	projector, ok := cb.(ToolCallArgumentsProjector)
	if !ok {
		return conversation, history
	}
	for _, call := range calls {
		conversation, history = projector.ProjectToolCallArguments(conversation, history, call)
	}
	return conversation, history
}

// repairStoredHistoryToolArguments turns a context projection that was stored
// in function.arguments back into the spilled parameter object before that
// transcript is sent to the model. The model copies function.arguments; a
// projection there is replayed as the next call.
func repairStoredHistoryToolArguments(cb LoopCallbacks, history []ConversationEntry) {
	repairer, ok := cb.(StoredToolCallArgumentRepairer)
	if !ok || repairer == nil {
		return
	}
	HealProjectedToolCallArguments(history, repairer.RepairStoredToolCallArguments)
}

func projectLoopToolResult(cb LoopCallbacks, name string, result ToolExecutionResult) string {
	if projector, ok := cb.(ToolResultProjector); ok {
		return projector.ProjectToolResult(name, result)
	}
	return TruncateToolResultForTool(name, result.Result)
}

func executeLoopTool(cb LoopCallbacks, name, argsJSON string) ToolExecutionResult {
	argsJSON = normalizeLoopToolArguments(argsJSON)
	if result, rejected := authorizeLoopTool(cb, name, argsJSON); rejected {
		return result
	}
	return executeAuthorizedLoopTool(cb, name, argsJSON)
}

func normalizeLoopToolArguments(argsJSON string) string {
	if strings.TrimSpace(argsJSON) == "" {
		return "{}"
	}
	return argsJSON
}

func validateLoopToolArguments(name, argsJSON string) (ToolExecutionResult, bool) {
	args := strings.TrimSpace(argsJSON)
	if args == "" {
		return ToolExecutionResult{}, false
	}
	if loopToolArgumentsAreObject(args) {
		return ToolExecutionResult{}, false
	}
	msg := fmt.Sprintf("Error: tool call %q has invalid JSON object arguments. The tool was not executed. Regenerate the same tool call with complete valid JSON object arguments, including all required fields, and do not summarize or truncate file content.", name)
	log.Printf("[agent-loop] rejected invalid tool arguments tool=%q args_len=%d", strings.TrimSpace(name), len(args))
	return ToolExecutionResult{Result: msg, Outcome: ToolExecutionOutcomeError}, true
}

func loopToolArgumentsAreObject(args string) bool {
	var parsed map[string]interface{}
	return json.Unmarshal([]byte(args), &parsed) == nil && parsed != nil
}

func invalidLoopToolArgumentNames(calls []llm.ToolCall) []string {
	if len(calls) == 0 {
		return nil
	}
	var invalid []string
	for _, tc := range calls {
		args := normalizeLoopToolArguments(tc.Function.Arguments)
		if !loopToolArgumentsAreObject(args) {
			invalid = append(invalid, tc.Function.Name)
		}
	}
	return invalid
}

// hostGuardRejection reports an in-tool fail-closed guard. The result is the
// whole instruction to the model; opening a diagnose item on top of it asks
// for a retry the guard will reject again.
func hostGuardRejection(result string) bool {
	return strings.HasPrefix(strings.TrimSpace(result), "[system rejected]")
}

// toolCallRecord is one executed call in the drift window. It lives outside
// RunLoop so the commit-vs-poll rule can be tested without a model.
// poll is true unless the host classified the capability as a commit.
type toolCallRecord struct {
	name    string
	args    string
	result  string
	success bool
	poll    bool
	skipped bool
	batch   uint64
	// observed: this success only looked, or the host never classified
	// it as a change. An identical result is a re-observation. A call
	// the host classified as a change leaves this false, and the
	// stalled detector may end the turn. A failure leaves it false so
	// the drift hint can still say the call did not succeed.
	observed bool
}

// noProgressFailedRepeat reports whether an executed-but-failed tool call made
// no forward progress. A failure is a miss when it is the tool's first failure
// this turn, produced an empty body, or reran the same command as the previous
// failed call to that tool. The only failure treated as forward progress is one
// that changed the arguments relative to the tool's last failed call — the
// model actively tried a different command (e.g. a fresh `go test -run` filter
// returning a new report), which teaches it something even on a non-zero exit.
// Counting every failed call as a miss aborted legitimate debug loops and
// reported a misleading empty response (BR-20261119-CBC5D7D318C7).
//
// prevFailed maps a tool name to the arguments of its most recent failed call.
// It is updated by rememberFailedToolCall for every failed call regardless of
// the verdict.
func noProgressFailedRepeat(prevFailed map[string]string, name, argsJSON, result string) bool {
	if strings.TrimSpace(result) == "" {
		return true
	}
	prev, seen := prevFailed[name]
	if !seen {
		return true // first failure of this tool: nothing preceded it to build on
	}
	// Canonical compare, not raw string: a rerun that only reordered JSON keys
	// or changed whitespace is still the same command and taught the model
	// nothing. sameCallArgs matches how the drift detector judges "same call".
	return sameCallArgs(prev, argsJSON)
}

// rememberFailedToolCall stores the arguments of the most recent failed call to
// a tool so a same-args rerun is recognised as a no-progress miss.
func rememberFailedToolCall(prevFailed map[string]string, name, argsJSON string) {
	prevFailed[name] = argsJSON
}

// repeatedStalledContinuousCall reports that the latest call is a continuous
// capability whose arguments and result already occurred in this window.
// A different result is a live poll and is not counted. The identity is the
// tool name plus canonical arguments plus result, so key order cannot hide
// the repeat.
func repeatedStalledContinuousCall(calls []toolCallRecord) (id string, seen int) {
	if len(calls) == 0 {
		return "", 0
	}
	last := calls[len(calls)-1]
	if !last.success || !continuousRepeatTool(last.name) || last.observed {
		// A call the host classified as an observation is not a stalled
		// continuous call: the same summary is not the same state.
		return "", 0
	}
	canonical, ok := canonicalCallArgs(last.args)
	if !ok {
		canonical = last.args
	}
	id = last.name + "\n" + canonical + "\n" + continuousRepeatResultIdentity(last.result)
	if continuousRepeatResultTruncated(last.result) {
		// The preview is not the observation. Count this call so the window
		// still sees a live poll, and do not match it to any earlier cut.
		return id, 1
	}
	for _, call := range calls {
		if !call.success || call.name != last.name || !sameCallArgs(call.args, last.args) || !sameContinuousRepeatResult(call.result, last.result) {
			continue
		}
		seen++
	}
	return id, seen
}

// repeatedObservedCall reports that the latest call is an observation the
// host classified as such, with the same arguments and the same result as
// an earlier one. The identity is the tool name plus canonical arguments
// plus result, so key order cannot hide the repeat.
func repeatedObservedCall(calls []toolCallRecord) (id string, seen int) {
	if len(calls) == 0 {
		return "", 0
	}
	last := calls[len(calls)-1]
	if !last.success || !last.observed {
		return "", 0
	}
	canonical, ok := canonicalCallArgs(last.args)
	if !ok {
		canonical = last.args
	}
	id = last.name + "\n" + canonical + "\n" + continuousRepeatResultIdentity(last.result)
	if continuousRepeatResultTruncated(last.result) {
		// The preview is not the observation. Count this call so the window
		// still sees it, and do not match it to any earlier cut.
		return id, 1
	}
	for _, call := range calls {
		if !call.success || !call.observed || call.name != last.name || !sameCallArgs(call.args, last.args) || !sameContinuousRepeatResult(call.result, last.result) {
			continue
		}
		seen++
	}
	return id, seen
}

// continuousRepeatTool reports a tool the stalled-repeat detector owns.
// Remote command, browser, and desktop control stay available for as long as
// the task moves. An identical success is a stalled commit only when the
// host classified the call as a change. An unclassified success is recorded
// as an observation before this detector runs. Other polls (a local status
// check of a running job) stay out.
func continuousRepeatTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "ssh", "ssh_exec", "ssh_bash", "browser", "computer_use", "desktop":
		return true
	default:
		return false
	}
}

// sameContinuousRepeatResult reports that two successes observed the same
// state. A preview cut is not that state: the spilled page still holds the
// rest, and two cuts of a growing log share the same truncation marker.
// Comparing the marker would stop a remote command whose output is still
// changing, which is a call-count stop in disguise.
func sameContinuousRepeatResult(a, b string) bool {
	if continuousRepeatResultTruncated(a) || continuousRepeatResultTruncated(b) {
		return false
	}
	return a == b
}

func continuousRepeatResultIdentity(result string) string {
	if continuousRepeatResultTruncated(result) {
		return ""
	}
	return result
}

func continuousRepeatResultTruncated(result string) bool {
	return strings.Contains(result, "[tool_result_handle]") || toolResultSizeCut(result)
}

// toolResultSizeCut reports the preview marker written by the tool-result
// projection. A command whose own output says "已截断" is not that marker:
// matching the word alone would hide a finished, identical observation.
func toolResultSizeCut(result string) bool {
	const prefix = "... (已截断，共 "
	const suffix = " 字节)"
	start := strings.Index(result, prefix)
	if start < 0 {
		return false
	}
	rest := result[start+len(prefix):]
	rel := strings.Index(rest, suffix)
	if rel <= 0 {
		return false
	}
	return strings.Trim(rest[:rel], "0123456789") == ""
}

// driftFailureHint reports a window of identical calls that made no progress.
// A failed window is a dead retry. A successful window of a continuous
// capability the host classified as a change is a dead loop too: the same
// arguments and the same result did not change the task. An observation is
// not that loop, and it must not be described as a failed call. A live
// status poll of any other tool stays quiet, because the same output can
// be a job that is still running.
func driftFailureHint(tail []toolCallRecord) bool {
	if len(tail) < 2 {
		return false
	}
	for i := 1; i < len(tail); i++ {
		if tail[i].name != tail[0].name || !sameCallArgs(tail[i].args, tail[0].args) || !sameDriftResult(tail[0], tail[i]) {
			return false
		}
	}
	if tail[0].observed {
		return false
	}
	if continuousCapabilityDeadLoop(tail[0].name) {
		return true
	}
	for i := range tail {
		if tail[i].success {
			return false
		}
	}
	return true
}

// continuousCapabilityDeadLoop reports a tool whose identical success is not
// a status poll when the host classified that success as a change. An
// observation is excluded before this hint runs. The match is the rendered
// name, not an inferred capability.
func continuousCapabilityDeadLoop(name string) bool {
	return continuousRepeatTool(name)
}

// sameDriftResult compares two calls in a drift window. A failed window still
// matches the raw result: the error text is the outcome. A continuous success
// ignores a truncated preview, because that preview is not the observation.
func sameDriftResult(a, b toolCallRecord) bool {
	if !a.success || !b.success || !continuousRepeatTool(a.name) {
		return a.result == b.result
	}
	return sameContinuousRepeatResult(a.result, b.result)
}

// mostRepeatedImmutableRead reports the spilled page that this batch read
// again. Older copies in the window still count, so a rotating set is
// visible even when the batch ends on a different handle. A page that this
// batch did not read does not count: the next edit would otherwise look
// like another repeat and end the turn.
func mostRepeatedImmutableRead(calls []toolCallRecord, batch uint64) (id string, seen int) {
	if batch <= 0 {
		return "", 0
	}
	counts := make(map[string]int)
	inBatch := make(map[string]bool)
	for _, call := range calls {
		if !call.success || !ImmutableToolResultRead(call.name) {
			continue
		}
		ident, ok := immutableReadIdentity(call)
		if !ok {
			continue
		}
		counts[ident]++
		if call.batch == batch {
			inBatch[ident] = true
		}
		if inBatch[ident] && counts[ident] > seen {
			id = ident
			seen = counts[ident]
		}
	}
	return id, seen
}

func commitIdentityName(id string) string {
	name, _, _ := strings.Cut(id, "\n")
	return name
}

// driftStopText is the sentence that ends a turn the drift guard stopped.
//
// It is what the person reads as the verdict of the whole turn, so it must
// state only what is true.
//
// The old sentence said the repeated call "已经执行成功", which reads as
// "the work succeeded". It did not: one call returning the same result says
// only that repeating it will not change anything. The build Bot 1 was
// doing never completed, yet the receipt told the person the same
// operation had already succeeded (2026-12-10).
//
// A SKIPPED call is a different fact again: the payload had already landed,
// so this call did not run. It says that, and it keeps the note that the
// earlier result still stands.
func driftStopText(skipped bool) string {
	if skipped {
		return "相同参数之前已经执行过，这次没有再执行，停止重复。结果仍然有效；要改结果，请换参数。"
	}
	return "相同参数之前执行过，结果没有变化，停止重复。要改结果，请换参数。"
}

// takeFreshReadContinuation reports that this batch read a spilled page a
// truncated read already named as next_offset, that this window has not
// already returned, and that has not been noted. The named page is removed
// and marked spent. rememberReadContinuation will not put that offset back
// when the truncated page is read again.
func takeFreshReadContinuation(calls []toolCallRecord, batch uint64, noted, continued, spent map[string]struct{}) bool {
	if batch <= 0 || len(continued) == 0 {
		return false
	}
	counts := make(map[string]int)
	inBatch := make(map[string]int)
	for _, call := range calls {
		ident, ok := immutableReadIdentity(call)
		if !ok {
			continue
		}
		counts[ident]++
		if call.batch == batch {
			inBatch[ident]++
		}
	}
	opened := false
	for ident, n := range inBatch {
		if n <= 0 || counts[ident] != n {
			continue
		}
		if _, armed := noted[ident]; armed {
			continue
		}
		if _, named := continued[ident]; !named {
			continue
		}
		delete(continued, ident)
		if spent != nil {
			spent[ident] = struct{}{}
		}
		opened = true
	}
	return opened
}

// rememberReadContinuation records the next page printed by a truncated read.
// A page already delivered by the repeat exception stays spent: the same
// header is printed on every re-read of the truncated page.
func rememberReadContinuation(available, spent map[string]struct{}, call toolCallRecord) map[string]struct{} {
	next, ok := advertisedReadContinuation(call)
	if !ok {
		return available
	}
	if _, used := spent[next]; used {
		return available
	}
	if available == nil {
		available = map[string]struct{}{}
	}
	available[next] = struct{}{}
	return available
}

// advertisedReadContinuation is the next page named by a truncated read.
// The page body and the trailing hint are not scanned: a resume can quote
// "next_offset" without being a continuation. A next offset that does not
// move forward is the same page and is not recorded.
func advertisedReadContinuation(call toolCallRecord) (string, bool) {
	if !call.success || !ImmutableToolResultRead(call.name) {
		return "", false
	}
	page, ok := spilledPageIdentity(call)
	if !ok {
		return "", false
	}
	handle, current, query, ok := parseSpilledPageIdentity(page)
	if !ok {
		return "", false
	}
	next, ok := headerNextOffset(call.result)
	if !ok || next <= current {
		return "", false
	}
	// The next search window is the same observation, not a byte page.
	return formatSpilledPageIdentity(handle, next, query), true
}

// headerServedOffset is the offset line in a read_tool_result header.
// next_offset is a different line and must not match. The page body is
// after the fence.
func headerServedOffset(result string) (int, bool) {
	fence := strings.Index(result, "\n---\n")
	if fence < 0 {
		return 0, false
	}
	for _, line := range strings.Split(result[:fence], "\n") {
		line = strings.TrimSpace(line)
		// next_offset shares the suffix "offset:" but is the following page.
		if strings.HasPrefix(line, "next_offset:") {
			continue
		}
		rest, ok := strings.CutPrefix(line, "offset:")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil || n < 0 {
			continue
		}
		return n, true
	}
	return 0, false
}

// headerNextOffset reads next_offset from the read_tool_result header.
// The header ends at the page fence. Text after that fence is the page
// the model may copy into the resume.
func headerNextOffset(result string) (int, bool) {
	fence := strings.Index(result, "\n---\n")
	if fence < 0 {
		return 0, false
	}
	truncated := false
	next := 0
	haveNext := false
	for _, line := range strings.Split(result[:fence], "\n") {
		line = strings.TrimSpace(line)
		if line == "truncated: true" {
			truncated = true
			continue
		}
		rest, ok := strings.CutPrefix(line, "next_offset:")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil || n < 0 {
			continue
		}
		next = n
		haveNext = true
	}
	if !truncated || !haveNext {
		return 0, false
	}
	return next, true
}

// selectDriftRepeat chooses the repeat this window is judged by.
//
// The last commit, a stalled continuous change, and a spilled page this
// batch read again each supply an identity. An observation is that same
// call looked at again, so it replaces the commit count of its own tool:
// a look must not be stopped as a second write. It does not replace a
// different identity. A page this batch already repeated still stops when
// the batch ends on a measurement, and a measurement that has reached its
// own bound still stops when the page has only had its first warning.
func selectDriftRepeat(calls []toolCallRecord, batch uint64, noted map[string]struct{}) (id string, seen int, observed bool) {
	id, seen = repeatedSuccessfulCommit(calls)
	if cid, cseen := repeatedStalledContinuousCall(calls); cseen > seen {
		id, seen = cid, cseen
	}
	if rid, rseen := mostRepeatedImmutableRead(calls, batch); rseen > seen {
		id, seen = rid, rseen
	}
	obsID, obsSeen := repeatedObservedCall(calls)
	if obsID == "" {
		return id, seen, false
	}
	if id == "" || commitIdentityName(id) == commitIdentityName(obsID) {
		return obsID, obsSeen, true
	}
	if repeatedCommitStops(noted, id, seen) {
		return id, seen, false
	}
	if obsSeen > observedRepeatLimit && repeatedCommitStops(noted, obsID, obsSeen) {
		return obsID, obsSeen, true
	}
	if seen >= 2 {
		return id, seen, false
	}
	return obsID, obsSeen, true
}

// repeatedCommitStops reports that this identity has already had its one
// warning, or that three copies are already in the window. seen below 2 is
// not a repeat. A different identity is not stopped by an earlier note.
func repeatedCommitStops(noted map[string]struct{}, id string, seen int) bool {
	if seen < 2 || id == "" {
		return false
	}
	if seen >= 3 {
		return true
	}
	_, ok := noted[id]
	return ok
}

// repeatedSuccessfulCommit reports that the latest call is a commit whose
// arguments and receipt already occurred in this turn. Polls are ignored.
// The identity is stable across JSON key order. A spilled page is the handle
// plus the byte offset, and the normalized search query when one was used.
// limit is normalized away before the read, so a model that alternates
// limit=1 and an omitted limit is still the same page. A different query is
// a different observation: search does not page by offset alone.
func repeatedSuccessfulCommit(calls []toolCallRecord) (id string, seen int) {
	if len(calls) == 0 {
		return "", 0
	}
	last := calls[len(calls)-1]
	if !last.success || last.poll {
		return "", 0
	}
	if page, ok := immutableReadIdentity(last); ok {
		id = page
		for _, call := range calls {
			if got, ok := immutableReadIdentity(call); ok && got == id {
				seen++
			}
		}
		return id, seen
	}
	id = commitIdentity(last)
	for _, call := range calls {
		if call.success && !call.poll && commitIdentity(call) == id {
			seen++
		}
	}
	return id, seen
}

// immutableReadIdentity is the stored page a successful read_tool_result
// returned. limit and the limit_applied preface are not part of it.
func immutableReadIdentity(call toolCallRecord) (string, bool) {
	if !call.success || !ImmutableToolResultRead(call.name) {
		return "", false
	}
	if page, ok := spilledPageIdentity(call); ok {
		return page, true
	}
	return commitIdentity(call), true
}

func spilledPageIdentity(call toolCallRecord) (string, bool) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(call.args), &args); err != nil {
		return "", false
	}
	id := toolresult.ParseArgsString(args, "id")
	if id == "" {
		id = toolresult.ParseArgsString(args, "handle_id")
	}
	id = toolresult.NormalizeHandleID(id)
	if id == "" || id == "x" {
		return "", false
	}
	if toolresult.InvalidArgsInt(args, "offset") {
		return "", false
	}
	offset := toolresult.ParseArgsInt(args, "offset", 0)
	if offset < 0 {
		offset = 0
	}
	// A request past the end is clamped, and the header reports the byte
	// index that was actually served. Keeping the requested number made
	// every larger offset a new page of the same empty tail.
	// Alignment only moves the start forward, so a served index below the
	// request is the clamp. The advertised next_offset still matches the
	// number the model sent.
	if served, ok := headerServedOffset(call.result); ok && served < offset {
		offset = served
	}
	return formatSpilledPageIdentity(id, offset, spilledSearchQuery(args, call.result)), true
}

// formatSpilledPageIdentity is the stored page. A search is not a byte page:
// the same handle and offset with a different query is a different observation.
// An empty query keeps the historical id/offset identity so byte-page
// continuation keys stay stable. The query is quoted so a newline inside it
// cannot split the identity.
func formatSpilledPageIdentity(id string, offset int, query string) string {
	page := "read_tool_result\n" + id + "\n" + strconv.Itoa(offset)
	if query == "" {
		return page
	}
	return page + "\n" + strconv.Quote(query)
}

func parseSpilledPageIdentity(page string) (handle string, offset int, query string, ok bool) {
	rest, found := strings.CutPrefix(page, "read_tool_result\n")
	if !found {
		return "", 0, "", false
	}
	handle, rest, found = strings.Cut(rest, "\n")
	if !found || handle == "" {
		return "", 0, "", false
	}
	offsetText, quoted, hasQuery := strings.Cut(rest, "\n")
	n, err := strconv.Atoi(offsetText)
	if err != nil {
		return "", 0, "", false
	}
	if !hasQuery {
		return handle, n, "", true
	}
	unquoted, err := strconv.Unquote(quoted)
	if err != nil {
		return "", 0, "", false
	}
	return handle, n, unquoted, true
}

// spilledSearchQuery is the observation readSearchOpened actually ran.
// Multi-query calls (`queries`) run ranked search over the normalized query
// set and must stay distinct from both byte pages and different query sets.
// Single-query calls trim, then match and page with the raw bytes; case
// spellings of one (?i) class are one page only when folding does not change
// those bytes: a shorter fold shifts the overlap window and the next offset.
// The header is the fallback when the args omit a query that the result
// already names. Only the header is scanned.
func spilledSearchQuery(args map[string]interface{}, result string) string {
	if multi := toolresult.ParseArgsStringSlice(args, "queries"); len(multi) > 0 {
		if single := strings.TrimSpace(toolresult.ParseArgsString(args, "query")); single != "" {
			multi = append([]string{single}, multi...)
		}
		if key := formatMultiSpilledSearchKey(normalizeMultiSpilledSearchQueries(multi)); key != "" {
			return key
		}
	}
	if query := toolresult.ParseArgsString(args, "query"); strings.TrimSpace(query) != "" {
		return normalizeSpilledSearchQuery(query)
	}
	if query := headerSearchQuery(result); strings.TrimSpace(query) != "" {
		return normalizeSpilledSearchQuery(query)
	}
	if multi := headerSearchQueries(result); len(multi) > 0 {
		if key := formatMultiSpilledSearchKey(normalizeMultiSpilledSearchQueries(multi)); key != "" {
			return key
		}
	}
	return ""
}

// normalizeMultiSpilledSearchQueries mirrors toolresult.normalizeQueries
// (trim, case-insensitive dedup, cap 8) and sorts the lowercased terms so
// identical query sets in any order share one page identity.
func normalizeMultiSpilledSearchQueries(queries []string) []string {
	const maxQueries = 8
	seen := make(map[string]struct{}, len(queries))
	out := make([]string, 0, min(len(queries), maxQueries))
	for _, q := range queries {
		q = strings.TrimSpace(q)
		if q == "" {
			continue
		}
		key := strings.ToLower(q)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, key)
		if len(out) >= maxQueries {
			break
		}
	}
	sort.Strings(out)
	return out
}

func formatMultiSpilledSearchKey(queries []string) string {
	if len(queries) == 0 {
		return ""
	}
	encoded, err := json.Marshal(queries)
	if err != nil {
		return ""
	}
	return "\x00queries:" + string(encoded)
}

func normalizeSpilledSearchQuery(query string) string {
	query = strings.TrimSpace(query)
	// readSearchOpened rejects the raw query before compiling (?i). A folded
	// form that shrinks under 4096 bytes is a different observation: the long
	// spelling is an error, and joining it to the accepted spelling stops the
	// next search as if both had returned the same page.
	if len(query) > maxSpilledSearchQueryBytes {
		return query
	}
	folded := foldSpilledSearchQuery(query)
	// Search pages by the raw query bytes, not the folded class. Kelvin is
	// three bytes and folds to "K"; treating those as one page makes the
	// next overlap window and next_offset look like the same observation.
	if len(folded) != len(query) {
		return query
	}
	// regexp.Compile("(?i)"+QuoteMeta(query)) is the observation. A local
	// SimpleFold walk that disagrees with that compile, or that grows past
	// the pattern-size limit and makes Compile fail, is not that page.
	if !spilledSearchFoldCompiles(query, folded) {
		return query
	}
	return folded
}

func foldSpilledSearchQuery(query string) string {
	var b strings.Builder
	b.Grow(len(query))
	for _, r := range query {
		b.WriteRune(foldedSearchRune(r))
	}
	return b.String()
}

// spilledSearchFoldCompiles reports that the folded spelling is the page
// readSearchOpened actually searches. That path is regexp.Compile, which
// parses with syntax.Perl and then Simplify. Regexp.String keeps the raw
// pattern, so "I" and "i" look different even though (?i) searches one class.
// A fold that does not parse must stay distinct from an accepted shorter
// spelling of the same SimpleFold class.
func spilledSearchFoldCompiles(raw, folded string) bool {
	left, err := compiledSearchPattern(raw)
	if err != nil {
		return false
	}
	right, err := compiledSearchPattern(folded)
	if err != nil {
		return false
	}
	return left.Equal(right)
}

func compiledSearchPattern(query string) (*regexpSyntax.Regexp, error) {
	re, err := regexpSyntax.Parse("(?i)"+regexp.QuoteMeta(query), regexpSyntax.Perl)
	if err != nil {
		return nil, err
	}
	return re.Simplify(), nil
}

// regexpFoldMin and regexpFoldMax are the runes Go's regexp (?i) folds.
// regexp/syntax.minFoldRune returns any rune outside that span unchanged,
// even when unicode.SimpleFold has a partner. Folding those partners into
// one page treats two searches as one observation.
const (
	regexpFoldMin rune = 0x0041
	regexpFoldMax rune = 0x1e943
	// maxSpilledSearchQueryBytes matches toolresult's raw query cap. Folding
	// must not run on a query that search rejects before regexp.Compile.
	maxSpilledSearchQueryBytes = 4096
)

// foldedSearchRune is the representative regexp (?i) compiles for r.
// That compiler walks unicode.SimpleFold and keeps the minimum, but only
// inside [regexpFoldMin, regexpFoldMax]. strings.ToLower(U+0130) is ASCII i,
// and (?i) does not match those spellings. Final sigma and capital sigma
// are one (?i) class and must stay one page.
func foldedSearchRune(r rune) rune {
	if r < regexpFoldMin || r > regexpFoldMax {
		return r
	}
	best := r
	for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
		if next < best {
			best = next
		}
	}
	return best
}

func resultHeader(result string) string {
	if fence := strings.Index(result, "\n---\n"); fence >= 0 {
		return result[:fence]
	}
	return result
}

func headerSearchQuery(result string) string {
	for _, line := range strings.Split(resultHeader(result), "\n") {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "query:")
		if !ok {
			continue
		}
		quoted := strings.TrimSpace(rest)
		if unquoted, err := strconv.Unquote(quoted); err == nil {
			return unquoted
		}
		return quoted
	}
	return ""
}

func headerSearchQueries(result string) []string {
	for _, line := range strings.Split(resultHeader(result), "\n") {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "queries:")
		if !ok {
			continue
		}
		var out []string
		if err := json.Unmarshal([]byte(strings.TrimSpace(rest)), &out); err == nil && len(out) > 0 {
			return out
		}
	}
	return nil
}

func commitIdentity(call toolCallRecord) string {
	args := call.args
	if canonical, ok := canonicalCallArgs(call.args); ok {
		args = canonical
	}
	return call.name + "\n" + args + "\n" + call.result
}

// commitPayloadKey identifies a commit by tool name and canonical arguments.
// The receipt is not part of the key: a later skip uses a different sentence,
// and the payload is what must not be applied twice.
func commitPayloadKey(name, args string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false
	}
	if canonical, ok := canonicalCallArgs(args); ok {
		return name + "\n" + canonical, true
	}
	return name + "\n" + args, true
}

// commitPayloadLanded reports a payload stored after a commit succeeded.
// A later grant lookup that fails open and reports a poll must not run it again.
func commitPayloadLanded(landed map[string]struct{}, name, args string) bool {
	key, ok := commitPayloadKey(name, args)
	if !ok || landed == nil {
		return false
	}
	_, yes := landed[key]
	return yes
}

func commitNameLanded(landed map[string]struct{}, name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || len(landed) == 0 {
		return false
	}
	prefix := name + "\n"
	for key := range landed {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

func repeatedCommitSkippedMessage(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "(unknown)"
	}
	return fmt.Sprintf("[系统] 工具 %s 的这些参数已经成功执行过，本次没有再次执行。该结果仍然有效。不要用相同参数再调用；要改结果，换参数。", name)
}

func sameCallArgs(a, b string) bool {
	if a == b {
		return true
	}
	ca, oka := canonicalCallArgs(a)
	cb, okb := canonicalCallArgs(b)
	return oka && okb && ca == cb
}

func canonicalCallArgs(raw string) (string, bool) {
	var value interface{}
	if json.Unmarshal([]byte(raw), &value) != nil {
		return "", false
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func authorizeLoopTool(cb LoopCallbacks, name, argsJSON string) (ToolExecutionResult, bool) {
	dualEval := resolveDualEvalDecision(cb, name, argsJSON)
	// sayCall is a say the room step already accepted. That step and a
	// finish step can both be armed on the last iteration: the tool list
	// and tool_choice keep say, and finish text is not posted to the room.
	// Skipping only the finish gate leaves the other authorizers in place.
	sayCall := false
	if say, ok := cb.(DesktopRoomSayGate); ok {
		if armed, sayTool := say.DesktopRoomSayArmed(); armed && sayTool != "" {
			if strings.TrimSpace(name) != strings.TrimSpace(sayTool) || desktopCalledAction(argsJSON) != "say" {
				return ToolExecutionResult{
					Result:  "Error: this step may only call " + strings.TrimSpace(sayTool) + " with action=say",
					Outcome: ToolExecutionOutcomeError,
				}, true
			}
			sayCall = true
		}
	}
	if !sayCall {
		if gate, ok := cb.(DesktopFinishGate); ok {
			if armed, finishTool := gate.DesktopFinishArmed(); armed && finishTool != "" {
				if strings.TrimSpace(name) != strings.TrimSpace(finishTool) || desktopCalledAction(argsJSON) != "finish" {
					return ToolExecutionResult{
						Result:  "Error: this step may only call " + strings.TrimSpace(finishTool) + " with action=finish",
						Outcome: ToolExecutionOutcomeError,
					}, true
				}
			}
		}
	}
	// Host grant/policy boundaries win over the adaptive light allowlist.
	// A governed lookup that denies write_file/web_fetch must not emit the
	// light-upgrade hint ("set PROFILE=full"); that text made the model ask
	// the user to re-authorize tools that this turn cannot run.
	if authorizer, ok := cb.(ToolAuthorizer); ok && !authorizer.IsToolAllowed(name) {
		dualEvalPermissionDecision("tool_authorizer", name, dualEval, permission.EffectDeny)
		return ToolExecutionResult{
			Result:  resolveToolAuthorizerDenyMessage(cb, name),
			Outcome: ToolExecutionOutcomeError,
		}, true
	}
	if pp, ok := cb.(PromptProfileProvider); ok && pp.CurrentPromptProfile().IsLight() {
		if !isToolAllowedForPromptProfile(cb, name, pp.CurrentPromptProfile()) {
			dualEvalPermissionDecision("light_allowlist", name, dualEval, permission.EffectDeny)
			RecordLightToolDeny(name)
			return ToolExecutionResult{
				Result:  LightToolDenyMessage(name),
				Outcome: ToolExecutionOutcomeError,
			}, true
		}
		if lightDeniedDatabaseWrite(name, argsJSON) {
			dualEvalPermissionDecision("light_database_write", name, dualEval, permission.EffectDeny)
			RecordLightToolDeny(name)
			return ToolExecutionResult{
				Result:  LightToolDenyMessage(name + " write"),
				Outcome: ToolExecutionOutcomeError,
			}, true
		}
	}
	if authorizer, ok := cb.(ToolCallAuthorizer); ok {
		if allowed, reason := authorizer.IsToolCallAllowed(name, argsJSON); !allowed {
			dualEvalPermissionDecision("tool_call_authorizer", name, dualEval, permission.EffectDeny)
			if strings.TrimSpace(reason) == "" {
				reason = fmt.Sprintf("tool call %q is not allowed by the current execution policy", name)
			}
			return ToolExecutionResult{
				Result:  "Error: " + reason,
				Outcome: ToolExecutionOutcomeError,
			}, true
		}
	}
	dualEvalPermissionDecision("authorize_fallthrough", name, dualEval, permission.EffectAllow)
	return ToolExecutionResult{}, false
}

func resolveToolAuthorizerDenyMessage(cb LoopCallbacks, name string) string {
	if presenter, ok := cb.(ToolDenialPresenter); ok {
		if custom := strings.TrimSpace(presenter.ToolDenialMessage(name)); custom != "" {
			return custom
		}
	}
	return toolAuthorizerDenyMessage(name)
}

func toolAuthorizerDenyMessage(name string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		n = "(unknown)"
	}
	return fmt.Sprintf(
		"Error: tool %q is not allowed by the current execution policy. Use a tool available in this turn; do not ask the user to re-authorize tools.",
		n,
	)
}

// IsToolAllowedForPromptProfile applies a host's immutable invocation policy
// when available, otherwise the legacy static allowlist. It is exported so a
// host can keep BuildTools exposure aligned with this execution boundary.
func IsToolAllowedForPromptProfile(cb LoopCallbacks, name string, profile PromptProfile) bool {
	return isToolAllowedForPromptProfile(cb, name, profile)
}

func isToolAllowedForPromptProfile(cb LoopCallbacks, name string, profile PromptProfile) bool {
	if authorizer, ok := cb.(PromptProfileToolAuthorizer); ok {
		return authorizer.IsToolAllowedForPromptProfile(name, profile)
	}
	if profile.IsLight() {
		return IsLightTurnToolAllowed(name)
	}
	return true
}

// isLightToolDenyResult detects authorizeLoopTool rejections from the light allowlist.
func isLightToolDenyResult(res ToolExecutionResult) bool {
	return res.Outcome == ToolExecutionOutcomeError &&
		strings.Contains(res.Result, "light prompt profile")
}

// tryLightProfileToolRetry upgrades light→full once and refreshes the system
// message for subsequent LLM rounds. It intentionally does not rebuild the
// current request's tool slice: a provider response has authority only over
// the exact definitions rendered and sent for that request. The next real
// outbound request performs the normal epoch → complete replacement render.
func tryLightProfileToolRetry(
	cb LoopCallbacks,
	userText string,
	isFirstTurn bool,
	deniedTool string,
	tools *[]map[string]interface{},
	conversation []interface{},
) bool {
	if !LightToolRetryEnabled() {
		return false
	}
	if managed, ok := cb.(ManagedSemanticTurn); ok && managed.ManagedSemanticTurn() {
		return false
	}
	upgrader, ok := cb.(LightProfileUpgrader)
	if !ok {
		return false
	}
	reason := "tool_deny_retry:" + strings.TrimSpace(deniedTool)
	if !upgrader.UpgradeLightPromptToFull(reason) {
		return false
	}
	// Host may still report light if upgrade is a no-op.
	if pp, ok := cb.(PromptProfileProvider); ok && pp.CurrentPromptProfile().IsLight() {
		return false
	}
	RecordLightUpgrade(reason)
	_ = tools
	// Replace system message so full policy is visible to the model.
	newPrompt := cb.BuildSystemPrompt(userText, isFirstTurn)
	replaceConversationSystemPrompt(conversation, newPrompt)
	log.Printf("[agent-loop] light→full upgrade after tool deny tool=%q tools=%d", deniedTool, len(*tools))
	return true
}

// adoptRenderedSystemPrompt copies a host prompt that changed while the tool
// list was built. An unchanged prompt leaves the conversation alone.
// refreshOutboundSystemPrompt updates the system message a request already
// holds after its tool list was rebuilt. The host copy stays free of the
// outbound iteration reminder; the request copy gets that reminder once.
func refreshOutboundSystemPrompt(cb LoopCallbacks, host, outbound []interface{}, userText string, isFirstTurn bool) {
	if cb == nil {
		return
	}
	adoptRenderedSystemPrompt(cb, host, userText, isFirstTurn)
	prompt := cb.BuildSystemPrompt(userText, isFirstTurn)
	if strings.TrimSpace(prompt) == "" || len(outbound) == 0 {
		return
	}
	refreshed := withIterationContractReminder(cb, []interface{}{
		map[string]string{"role": "system", "content": prompt},
	})
	rendered := conversationSystemPrompt(refreshed)
	if rendered == "" || rendered == conversationSystemPrompt(outbound) {
		return
	}
	replaceConversationSystemPrompt(outbound, rendered)
}

func adoptRenderedSystemPrompt(cb LoopCallbacks, conversation []interface{}, userText string, isFirstTurn bool) {
	if cb == nil {
		return
	}
	prompt := cb.BuildSystemPrompt(userText, isFirstTurn)
	if strings.TrimSpace(prompt) == "" || conversationSystemPrompt(conversation) == prompt {
		return
	}
	replaceConversationSystemPrompt(conversation, prompt)
}

func conversationSystemPrompt(conversation []interface{}) string {
	if len(conversation) == 0 {
		return ""
	}
	switch msg := conversation[0].(type) {
	case map[string]string:
		if msg["role"] != "system" {
			return ""
		}
		return msg["content"]
	case map[string]interface{}:
		role, _ := msg["role"].(string)
		content, _ := msg["content"].(string)
		if role != "system" {
			return ""
		}
		return content
	default:
		return ""
	}
}

// replaceConversationSystemPrompt updates conversation[0] when it is the system turn.
func replaceConversationSystemPrompt(conversation []interface{}, newPrompt string) {
	if len(conversation) == 0 || strings.TrimSpace(newPrompt) == "" {
		return
	}
	switch msg := conversation[0].(type) {
	case map[string]string:
		if msg["role"] == "system" {
			msg["content"] = newPrompt
			conversation[0] = msg
		}
	case map[string]interface{}:
		if role, _ := msg["role"].(string); role == "system" {
			msg["content"] = newPrompt
			conversation[0] = msg
		}
	}
}

func executeAuthorizedLoopTool(cb LoopCallbacks, name, argsJSON string) ToolExecutionResult {
	return executeAuthorizedLoopToolCall(cb, name, argsJSON, "")
}

func executeAuthorizedLoopToolCall(cb LoopCallbacks, name, argsJSON, callID string) ToolExecutionResult {
	return executeAuthorizedLoopToolCallWithContext(cb, name, argsJSON, callID, ToolCallExecutionContext{})
}

func beginToolCallExecutionContext(cb LoopCallbacks, iteration int) ToolCallExecutionContext {
	var execution ToolCallExecutionContext
	if epochProvider, ok := cb.(ToolSurfaceEpochProvider); ok {
		execution.SurfaceEpoch = epochProvider.BeginToolSurfaceEpoch(iteration)
	}
	if provider, ok := cb.(ToolSurfaceExecutionContextProvider); ok {
		provided := provider.ToolSurfaceExecutionContext(iteration, execution.SurfaceEpoch)
		// The epoch is created by the existing request-boundary provider and is
		// not replaceable by a second callback. This avoids an accidental route
		// from host configuration into a model-controlled surface identity.
		provided.SurfaceEpoch = execution.SurfaceEpoch
		return provided
	}
	return execution
}

// PromptToolPinner is implemented by a host that has already pinned a
// conversation's tool list. buildToolsForModelRequest still rebuilds the
// candidate list — host policy can change — and the pinner then decides
// whether those bytes are allowed to replace the conversation's pin.
type PromptToolPinner interface {
	PinModelTools(tools []map[string]interface{}) []map[string]interface{}
}

func buildToolsForModelRequest(cb LoopCallbacks, userText string, iteration int) []map[string]interface{} {
	var tools []map[string]interface{}
	if renderer, ok := cb.(ModelRequestToolSurfaceRenderer); ok {
		tools = renderer.BuildToolsForModelRequest(userText, iteration)
	} else {
		// Static compatibility callbacks do not have a reservation-bound renderer,
		// but they still own a distinct real outbound request on every iteration,
		// stream fallback and outer retry. Reusing the prior in-memory slice would
		// let an old static inventory survive a host policy/configuration change and
		// makes the next receipt prove only a stale presentation. Rebuild from the
		// callback at each request boundary. This helper deliberately accepts no
		// predecessor slice, so callers cannot accidentally restore cross-request
		// surface reuse by treating cached definitions as fallback authority.
		tools = cb.BuildTools(userText)
	}
	tools = FilterToolDefinitionsByAuthorizer(cb, tools)
	if gate, ok := cb.(DesktopFinishGate); ok {
		if armed, name := gate.DesktopFinishArmed(); armed {
			tools = finishOnlyTools(tools, name)
		}
	}
	if pinner, ok := cb.(PromptToolPinner); ok {
		tools = pinner.PinModelTools(tools)
	}
	if gate, ok := cb.(DesktopFinishGate); ok {
		if armed, name := gate.DesktopFinishArmed(); armed {
			tools = finishOnlyTools(tools, name)
		}
	}
	if say, ok := cb.(DesktopRoomSayGate); ok {
		if armed, name := say.DesktopRoomSayArmed(); armed {
			tools = sayOnlyTools(tools, name)
		}
	}
	// The host directory is written inside BuildTools, before this filter and
	// pin. Give it the slice that will actually be sent.
	if sync, ok := cb.(renderedToolDirectory); ok {
		sync.SyncDirectoryToRenderedTools(tools)
	}
	return tools
}

// finishOnlyTools keeps one tool and limits its action enum to finish.
// The forced step cannot call any other action.
func finishOnlyTools(tools []map[string]interface{}, name string) []map[string]interface{} {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	for _, tool := range tools {
		if tooldef.Name(tool) != name {
			continue
		}
		raw, err := json.Marshal(tool)
		if err != nil {
			return nil
		}
		var clone map[string]interface{}
		if json.Unmarshal(raw, &clone) != nil {
			return nil
		}
		fn, _ := clone["function"].(map[string]interface{})
		params, _ := fn["parameters"].(map[string]interface{})
		props, _ := params["properties"].(map[string]interface{})
		if action, _ := props["action"].(map[string]interface{}); action != nil {
			action["enum"] = []interface{}{"finish"}
		}
		if params != nil {
			params["required"] = []interface{}{"action", "outcome"}
		}
		return []map[string]interface{}{clone}
	}
	return nil
}

// roomSayOnlyDescription is the only instruction on the forced say step.
// The desktop tool's own text still says to screenshot, finish, and in
// places "never say". Cloning that text onto the one tool this step may
// call makes the model write an ending line the room does not show.
const roomSayOnlyDescription = "Post this turn's reply into the group room. Call action=say once. room is the room id in the person's message. message is your own short first-person reply. The room shows only this call. Ending text is not posted. Do not call any other action."

// sayOnlyTools keeps one tool and limits its action enum to say.
// The room continuation cannot open the desktop, notify a teammate, or finish.
func sayOnlyTools(tools []map[string]interface{}, name string) []map[string]interface{} {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	for _, tool := range tools {
		if tooldef.Name(tool) != name {
			continue
		}
		raw, err := json.Marshal(tool)
		if err != nil {
			return nil
		}
		var clone map[string]interface{}
		if json.Unmarshal(raw, &clone) != nil {
			return nil
		}
		fn, _ := clone["function"].(map[string]interface{})
		params, _ := fn["parameters"].(map[string]interface{})
		props, _ := params["properties"].(map[string]interface{})
		if action, _ := props["action"].(map[string]interface{}); action != nil {
			action["enum"] = []interface{}{"say"}
		}
		if params != nil {
			params["required"] = []interface{}{"action", "message"}
		}
		if fn != nil {
			fn["description"] = roomSayOnlyDescription
		}
		if message, _ := props["message"].(map[string]interface{}); message != nil {
			message["description"] = "Your short first-person reply. The room shows only this text."
		}
		if room, _ := props["room"].(map[string]interface{}); room != nil {
			room["description"] = "Room id from the person's message. The group transcript shows only this call."
		}
		return []map[string]interface{}{clone}
	}
	return nil
}

// renderedToolDirectory is optional. A host that describes its tool list in
// the system prompt implements it so that text matches the filtered slice.
type renderedToolDirectory interface {
	SyncDirectoryToRenderedTools(tools []map[string]interface{})
}

// prepareToolsForToolSurfaceReceipt applies the same provider-specific OpenAI
// projection used by Chat and Responses request serialization before the
// receipt manifest is frozen. Anthropic owns a distinct wire projection and
// retains the definitions supplied by its request builder.
func prepareToolsForToolSurfaceReceipt(cfg corelib.MaclawLLMConfig, tools []map[string]interface{}) []map[string]interface{} {
	// WireAPI selects the actual builder before Protocol in every RunLoop
	// dispatch path. Keep receipt projection ordered the same way: a legacy or
	// misconfigured anthropic Protocol label must not make a Responses payload
	// retain schema keys that its OpenAI-compatible builder removes.
	if cfg.IsResponsesAPI() || cfg.IsResponsesWebSocket() {
		return llm.PrepareOpenCodeZenAgentTools(cfg, llm.PrepareOpenAIChatToolsForWire(cfg, tools))
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		return tools
	}
	prepared := llm.PrepareOpenCodeZenAgentTools(cfg, llm.PrepareOpenAIChatToolsForWire(cfg, tools))
	if cfg.IsGoogleProtocol() || cfg.IsGoogleInteractionsProtocol() {
		// generateContent / Interactions reject additionalProperties and the
		// same schema keywords the conservative OpenAI projection already
		// removes. Freeze that reduction before the receipt, and the request
		// builder applies it again so a caller that skipped this helper still
		// matches.
		prepared = corelib.SanitizeCodeGenOpenAIChatTools(prepared)
	}
	return prepared
}

func executeAuthorizedLoopToolCallWithContext(cb LoopCallbacks, name, argsJSON, callID string, execution ToolCallExecutionContext) (result ToolExecutionResult) {
	if blockedResult, blocked := ApplyCommitGate(cb, name, argsJSON); blocked {
		return blockedResult
	}
	defer func() {
		clearDesktopRoomSayAfterRun(cb, name, argsJSON)
		clearDesktopFinishAfterRun(cb, name, argsJSON)
	}()
	// Phase 2 dispatcher consultation comes first: a host that registers
	// handlers owns those names outright. handled=false falls through to
	// the legacy executor chain unchanged.
	if provider, ok := cb.(ToolDispatcherProvider); ok {
		if d := provider.ToolDispatcher(); d != nil {
			if result, handled, err := d.Dispatch(name, argsJSON, callID, execution); handled {
				if err != nil {
					if result.Result == "" {
						result.Result = "Error: " + err.Error()
					} else {
						// Result takes precedence over the error, but the
						// error must not vanish silently.
						log.Printf("[tool-dispatcher] dispatch error for %q (result preserved): %v", name, err)
					}
				}
				if result.Outcome == "" {
					outcome := classifyToolResult(result.Result)
					result.Outcome = executionOutcomeFromToolOutcome(outcome.kind)
				}
				return result
			}
		}
	}
	if contextual, ok := cb.(ToolCallContextExecutor); ok {
		result := contextual.ExecuteToolCallWithContext(name, argsJSON, callID, execution)
		if result.Outcome == "" {
			outcome := classifyToolResult(result.Result)
			result.Outcome = executionOutcomeFromToolOutcome(outcome.kind)
		}
		return result
	}
	if contextual, ok := cb.(ToolCallExecutor); ok {
		result := contextual.ExecuteToolCall(name, argsJSON, callID)
		if result.Outcome == "" {
			outcome := classifyToolResult(result.Result)
			result.Outcome = executionOutcomeFromToolOutcome(outcome.kind)
		}
		return result
	}
	if structured, ok := cb.(StructuredToolExecutor); ok {
		result := structured.ExecuteToolStructured(name, argsJSON)
		if result.Outcome == "" {
			outcome := classifyToolResult(result.Result)
			result.Outcome = executionOutcomeFromToolOutcome(outcome.kind)
		}
		return result
	}
	text := cb.ExecuteTool(name, argsJSON)
	outcome := classifyToolResult(text)
	return ToolExecutionResult{Result: text, Outcome: executionOutcomeFromToolOutcome(outcome.kind)}
}

// clearDesktopRoomSayAfterRun drops the say-only restriction once action=say
// has reached the room. A refused say leaves the restriction in place.
func clearDesktopRoomSayAfterRun(cb LoopCallbacks, name, argsJSON string) {
	say, ok := cb.(DesktopRoomSayGate)
	if !ok {
		return
	}
	armed, tool := say.DesktopRoomSayArmed()
	if !armed || strings.TrimSpace(tool) == "" || strings.TrimSpace(tool) != strings.TrimSpace(name) {
		return
	}
	if desktopCalledAction(argsJSON) != "say" {
		return
	}
	if say.DesktopRoomSayStillMissing() {
		return
	}
	say.ClearDesktopRoomSayStep()
}

// clearDesktopFinishAfterRun drops the finish-only restriction once the
// forced tool has actually called action=finish. The action is the tool
// argument, not the surrounding text.
func clearDesktopFinishAfterRun(cb LoopCallbacks, name, argsJSON string) {
	gate, ok := cb.(DesktopFinishGate)
	if !ok {
		return
	}
	armed, tool := gate.DesktopFinishArmed()
	if !armed || strings.TrimSpace(tool) == "" || strings.TrimSpace(tool) != strings.TrimSpace(name) {
		return
	}
	if desktopCalledAction(argsJSON) != "finish" {
		return
	}
	gate.ClearDesktopFinishStep()
}

func desktopCalledAction(argsJSON string) string {
	var payload struct {
		Action string `json:"action"`
	}
	if json.Unmarshal([]byte(argsJSON), &payload) != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(payload.Action))
}

// FilterToolDefinitionsByAuthorizer removes LLM-facing tool definitions that
// the callback's ToolAuthorizer would reject at execution time. This keeps
// exposure and execution governed by the same mechanism.
func FilterToolDefinitionsByAuthorizer(cb LoopCallbacks, tools []map[string]interface{}) []map[string]interface{} {
	authorizer, ok := cb.(ToolAuthorizer)
	if !ok || len(tools) == 0 {
		return tools
	}
	filtered := make([]map[string]interface{}, 0, len(tools))
	for _, def := range tools {
		if authorizer.IsToolAllowed(tooldef.Name(def)) {
			filtered = append(filtered, def)
		}
	}
	return filtered
}

// validateBoundToolSurfaceAuthorization preserves a correlation-bound
// renderer's all-or-nothing ownership of its already-published definitions.
// Unlike the S0.5 compatibility filter above, it never returns a subset: a
// policy change or an inconsistent renderer/authorizer pair must retire the
// reservation before wire handoff, rather than making the provider observe a
// smaller surface than the durable holder published.
func validateBoundToolSurfaceAuthorization(cb LoopCallbacks, tools []map[string]interface{}) error {
	authorizer, ok := cb.(ToolAuthorizer)
	if !ok {
		return nil
	}
	for _, def := range tools {
		if !authorizer.IsToolAllowed(tooldef.Name(def)) {
			return fmt.Errorf("surface_integrity_failure: bound tool surface definition is rejected by current authorizer")
		}
	}
	return nil
}

func toolOutcomeFromExecutionResult(result ToolExecutionResult) toolOutcome {
	outcome := toolOutcome{kind: toolOutcomeOK, snippet: truncateRunesSuffix(result.Result, 300)}
	switch result.Outcome {
	case ToolExecutionOutcomeTimeout:
		outcome.kind = toolOutcomeTimeout
	case ToolExecutionOutcomeError:
		outcome.kind = toolOutcomeError
	default:
		outcome.kind = toolOutcomeOK
	}
	return outcome
}

// recordLoopToolUsage feeds one genuine tool execution outcome into the shared
// usage tracker (best-effort). It mirrors the producer contract documented on
// UsageTracker.Record: queryTokens are the BM25-tokenized user message, capped
// at the tracker's five-token window. Failures are recorded as decisive
// failures with no FollowUp: the consumer weights them as a bounded mild
// negative (usageOutcomeWeight -0.3) and they cannot trigger consecutive-
// failure suppression, which requires an explicit retry/abandon follow-up the
// loop does not claim to know. The write runs in a goroutine because
// RecordExperience persists the rolling record window to disk on every call.
func recordLoopToolUsage(tracker *tool.UsageTracker, toolName, userText string, success bool) {
	if tracker == nil {
		return
	}
	toolName = strings.TrimSpace(toolName)
	if toolName == "" {
		return
	}
	var tokens []string
	if userText = strings.TrimSpace(userText); userText != "" {
		tokens = bm25.Tokenize(userText)
		if len(tokens) > 5 {
			tokens = tokens[:5]
		}
	}
	exp := tool.ToolExperience{
		ToolName:    toolName,
		QueryTokens: tokens,
		Success:     success,
	}
	go func() {
		startedAt := time.Now()
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[tool-usage] panic tool=%q panic=%v", toolName, r)
				return
			}
			if elapsed := time.Since(startedAt); elapsed >= 500*time.Millisecond {
				log.Printf("[tool-usage] async_done tool=%q success=%v elapsed=%s", toolName, success, elapsed.Round(time.Millisecond))
			}
		}()
		tracker.RecordExperience(exp)
	}()
}

func executionOutcomeFromToolOutcome(kind toolOutcomeKind) ToolExecutionOutcome {
	switch kind {
	case toolOutcomeTimeout:
		return ToolExecutionOutcomeTimeout
	case toolOutcomeError:
		return ToolExecutionOutcomeError
	default:
		return ToolExecutionOutcomeOK
	}
}

// doLLMRequestWithTools sends a chat completion request with tool definitions.
// Dispatches to the correct protocol based on cfg.Protocol:
//   - "anthropic" → Anthropic Messages API
//   - everything else → OpenAI-compatible chat completions
func doLLMRequestWithTools(ctx context.Context, cfg corelib.MaclawLLMConfig, conversation []interface{}, tools []map[string]interface{}, policy ToolSurfaceInvocationPolicy, httpClient *http.Client) (*llm.Response, error) {
	return llmCallWithoutRejectedImages(cfg, conversation, func(conv []interface{}) (*llm.Response, error) {
		return doLLMRequestWithToolsSend(ctx, cfg, conv, tools, policy, httpClient)
	})
}

func doLLMRequestWithToolsSend(ctx context.Context, cfg corelib.MaclawLLMConfig, conversation []interface{}, tools []map[string]interface{}, policy ToolSurfaceInvocationPolicy, httpClient *http.Client) (*llm.Response, error) {
	if cfg.IsResponsesAPI() || cfg.IsResponsesWebSocket() {
		return doResponsesRequestWithTools(ctx, cfg, conversation, tools, policy, httpClient)
	}
	if cfg.Protocol == "anthropic" {
		return llm.DoAnthropicRequestWithOptions(ctx, cfg, conversation, tools, httpClient, llm.AnthropicMessagesRequestOptions{
			Tools: tools, ExplicitToolReplacement: true,
		})
	}
	choice, parallel := toolSurfacePolicyRequestOptions(policy)
	return llm.DoOpenAIRequestWithOptions(ctx, cfg, conversation, tools, httpClient, llm.OpenAIChatRequestOptions{
		Stream: false, Tools: tools, ExplicitToolReplacement: true, ToolChoice: choice, ParallelToolCalls: parallel,
	})
}

func doResponsesRequestWithTools(ctx context.Context, cfg corelib.MaclawLLMConfig, conversation []interface{}, tools []map[string]interface{}, policy ToolSurfaceInvocationPolicy, httpClient *http.Client) (*llm.Response, error) {
	resp, err := doResponsesRequestWithToolsOnce(ctx, cfg, conversation, tools, policy, httpClient)
	// Chat and Anthropic retry a thinking-off refusal inside their Do helpers.
	// This is the Responses counterpart, including the non-stream fallback
	// after a Responses stream fails with the same refusal.
	if next, ok := llm.ConfigAfterThinkingRejection(cfg, err); ok {
		return doResponsesRequestWithToolsOnce(ctx, next, conversation, tools, policy, httpClient)
	}
	return resp, err
}

func doResponsesRequestWithToolsOnce(ctx context.Context, cfg corelib.MaclawLLMConfig, conversation []interface{}, tools []map[string]interface{}, policy ToolSurfaceInvocationPolicy, httpClient *http.Client) (*llm.Response, error) {
	httpClient = llm.HTTPClientForRequestContext(ctx, httpClient)
	choice, parallel := toolSurfacePolicyRequestOptions(policy)
	req, data, endpoint, err := llm.NewResponsesAPIRequest(ctx, cfg, conversation, llm.ResponsesAPIRequestOptions{
		Stream:                  false,
		Tools:                   tools,
		ExplicitToolReplacement: true,
		ToolChoice:              choice,
		ParallelToolCalls:       parallel,
	})
	if err != nil {
		return nil, err
	}
	log.Printf("[agent-loop] POST %s model=%s configured_model=%s protocol=%s wire_api=%s (stream=false)", endpoint, cfg.UpstreamModel(), cfg.Model, cfg.Protocol, cfg.WireAPI)

	resp, err := llm.DoWithGzipFallback(httpClient, req, data)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if incompleteHTTPBody(resp.StatusCode, body, readErr) {
		return nil, readErr
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &llm.HTTPStatusError{StatusCode: resp.StatusCode, Body: append([]byte(nil), body...)}
	}
	parsed, err := llm.ParseNonStreamResponsesAPIBody(body)
	if err != nil {
		// status "failed" is still HTTP 200 and parses into a body. Keep that
		// body: an answer already in it must not be sent again, and an
		// uncommitted one is dropped before the outer retry.
		return parsed, err
	}
	return parsed, nil
}

// latestUserFacingToolAnswer is the newest successful tool body that can
// stand in a chat bubble. A later long transcript does not hide an earlier
// search digest. A fetched page contributes its content, and an empty page
// does not. A failed call is not a fact.
func latestUserFacingToolAnswer(history []ConversationEntry) string {
	for i := len(history) - 1; i >= 0; i-- {
		entry := history[i]
		if entry.Role != "tool" || entry.ToolOutcome != string(ToolExecutionOutcomeOK) {
			continue
		}
		text, ok := entry.Content.(string)
		if !ok {
			continue
		}
		if answer := routedWorkReadableToolAnswer(text); answer != "" {
			return answer
		}
	}
	return ""
}

// lastSuccessfulToolBody is the newest successful tool body in this turn.
func lastSuccessfulToolBody(history []ConversationEntry) string {
	for i := len(history) - 1; i >= 0; i-- {
		entry := history[i]
		if entry.Role != "tool" || entry.ToolOutcome != string(ToolExecutionOutcomeOK) {
			continue
		}
		text, ok := entry.Content.(string)
		text = strings.TrimSpace(text)
		if !ok || text == "" {
			continue
		}
		return text
	}
	return ""
}

// userFacingToolAnswer turns a tool body into chat text. A short plain result
// can be the reply. A "Public web results" listing is the tool transcript:
// the bubble gets a few titles and snippets, without the header or URLs.
// Any other long transcript stays out of the bubble.
func userFacingToolAnswer(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "Public web results for ") {
		digest, ok := compactPublicWebResults(raw)
		if !ok {
			return ""
		}
		return digest
	}
	// An empty library is a successful tool call, and its marker is short
	// enough to pass the length gate. It is not a fact: a later hard exit
	// must not paste "No matching knowledge found." above the sentence.
	if emptyLibraryToolAnswer(raw) {
		return ""
	}
	if len([]rune(raw)) <= 240 {
		return raw
	}
	return ""
}

// emptyLibraryToolAnswer reports the three host markers for an empty
// memory or knowledge lookup. A footer may follow the first line. A
// rejected call starts with "[system rejected]" and is not one of these.
func emptyLibraryToolAnswer(raw string) bool {
	line, _, _ := strings.Cut(raw, "\n")
	switch strings.TrimSpace(line) {
	case "No matching knowledge found.", "No matching memory found.", "No relevant memories found.":
		return true
	default:
		return false
	}
}

func compactPublicWebResults(raw string) (string, bool) {
	if !strings.HasPrefix(raw, "Public web results for ") {
		return "", false
	}
	var parsed []webResultSnippet
	var current webResultSnippet
	flush := func() {
		if current.title == "" {
			current = webResultSnippet{}
			return
		}
		current.snippet = clipRunes(strings.TrimSpace(current.snippet), 80)
		parsed = append(parsed, current)
		current = webResultSnippet{}
	}
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "Public web results for ") || strings.HasPrefix(trimmed, "Some search engines were unavailable") {
			continue
		}
		if num, rest, ok := splitNumberedResultLine(trimmed); ok {
			flush()
			current.n = num
			current.title = rest
			continue
		}
		if current.title == "" || strings.Contains(trimmed, "://") || current.snippet != "" {
			continue
		}
		current.snippet = trimmed
	}
	flush()
	parsed = preferForecastSnippets(parsed)
	if len(parsed) == 0 {
		return "", false
	}
	if len(parsed) > 3 {
		parsed = parsed[:3]
	}
	lines := make([]string, 0, len(parsed))
	for i, item := range parsed {
		line := fmt.Sprintf("%d. %s", i+1, item.title)
		if item.snippet != "" {
			line += "\n" + item.snippet
		}
		lines = append(lines, line)
	}
	return publicSearchDigestLead + "\n\n" + strings.Join(lines, "\n\n"), true
}

func routedWorkJSONTranscript(answer string) bool {
	answer = strings.TrimSpace(answer)
	return strings.HasPrefix(answer, "{") || strings.HasPrefix(answer, "[")
}

// routedWorkReadableToolAnswer is the bubble text for one tool body. A
// search listing becomes the compact digest. A fetched page is the title
// and content, not the JSON envelope. An empty page is not a fact.
func routedWorkReadableToolAnswer(raw string) string {
	answer := userFacingToolAnswer(raw)
	if answer != "" && !routedWorkJSONTranscript(answer) {
		return answer
	}
	candidate := strings.TrimSpace(answer)
	if candidate == "" {
		candidate = strings.TrimSpace(raw)
	}
	if !routedWorkJSONTranscript(candidate) {
		return ""
	}
	var page struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if json.Unmarshal([]byte(candidate), &page) != nil {
		return ""
	}
	content := strings.TrimSpace(page.Content)
	if content == "" || len([]rune(content)) > 240 {
		return ""
	}
	title := strings.TrimSpace(page.Title)
	if title != "" && !strings.Contains(content, title) {
		return title + "\n" + content
	}
	return content
}

type webResultSnippet struct {
	n       int
	title   string
	snippet string
}

func preferForecastSnippets(items []webResultSnippet) []webResultSnippet {
	if len(items) <= 1 {
		return items
	}
	var forecast, rest []webResultSnippet
	for _, item := range items {
		if snippetLooksLikeForecast(item.snippet) {
			forecast = append(forecast, item)
			continue
		}
		rest = append(rest, item)
	}
	if len(forecast) == 0 {
		return items
	}
	return append(forecast, rest...)
}

func snippetLooksLikeForecast(snippet string) bool {
	return strings.Contains(snippet, "℃") || strings.Contains(snippet, "°C") || strings.Contains(snippet, "°F")
}

func splitNumberedResultLine(line string) (int, string, bool) {
	i := 0
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(line) || line[i] != '.' || line[i+1] != ' ' {
		return 0, "", false
	}
	n := 0
	for _, c := range line[:i] {
		n = n*10 + int(c-'0')
	}
	rest := strings.TrimSpace(line[i+1:])
	if n <= 0 || rest == "" {
		return 0, "", false
	}
	return n, rest, true
}

// promoteEmptyContentAnswer copies a reasoning-channel answer into an empty
// reply. A parked think block is not that answer: only channel, the provider
// reasoning recorded before the peel was joined, may be copied. Tool-call
// turns keep the thought out of the reply. Untagged reasoning with an empty
// content lane stays the answer some models put on that channel.
func promoteEmptyContentAnswer(content, reasoning, channel string, toolCalls int, parked bool) string {
	if strings.TrimSpace(content) != "" || toolCalls > 0 {
		return content
	}
	if parked {
		channel = strings.TrimSpace(channel)
		if channel == "" {
			return content
		}
		return channel
	}
	if reasoning == "" {
		return content
	}
	return reasoning
}

// fallbackLoopText picks the text an errored loop reports to its host. The
// last tool-free deliverable wins over text that merely accompanied a tool
// call; without one the caller's ordinary last content stands.
func fallbackLoopText(deliverable, lastNonEmpty string) string {
	if strings.TrimSpace(deliverable) != "" {
		return deliverable
	}
	return lastNonEmpty
}

// visibleAnswerBesideReasoning keeps model content that is not a copy of the
// thinking trace. Tool turns often repeat reasoning_content in content; using
// that text as the fallback answer replaces the reply the user was waiting for.
func visibleAnswerBesideReasoning(visible, reasoning string) string {
	visible = strings.TrimSpace(visible)
	if visible == "" || AssistantContentRepeatsReasoning(visible, reasoning) {
		return ""
	}
	return visible
}

// streamedBubbleText is the text already shown for this model call, with
// thinking shells and search transcripts removed. It has no length floor:
// a short close-out is still the model's text. Callers that must not let a
// fragment hide a search transcript use streamedVisibleAnswer.
func streamedBubbleText(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.TrimSpace(llm.StripDetailsBlocks(raw))
	raw = strings.TrimSpace(StripThinkingTags(StripRolePrefixHallucination(raw)))
	if raw == "" || strings.HasPrefix(raw, "Public web results for ") || strings.HasPrefix(raw, "根据公开检索") {
		return ""
	}
	// A forecast may sit above or below the hits. Drop the hit lines and keep
	// the forecast. A reply that is only the hit list is not an answer.
	raw = dropSearchListings(raw)
	if raw == "" {
		return ""
	}
	// A cited forecast may name one page. Drop that URL and keep the sentence.
	// A numbered result list is already rejected above.
	return strings.TrimSpace(stripStreamedURLs(raw))
}

// streamedAnswerKeepingLinks restores the URLs streamedBubbleText dropped
// when the turn did no web search: those URLs are the work's own result
// (run_33c9a241 replied "链接为 。" for a published Zhihu article). The text
// is the same bubble text with its links left in.
func streamedAnswerKeepingLinks(raw, stripped string, history []ConversationEntry) string {
	if stripped == "" {
		return stripped
	}
	for _, entry := range history {
		if entry.ToolName == "web_search" || strings.HasPrefix(fmt.Sprint(entry.Content), "Public web results for ") {
			return stripped
		}
	}
	raw = strings.TrimSpace(llm.StripDetailsBlocks(strings.TrimSpace(raw)))
	raw = strings.TrimSpace(StripThinkingTags(StripRolePrefixHallucination(raw)))
	raw = strings.TrimSpace(dropSearchListings(raw))
	if raw == "" || strings.TrimSpace(stripStreamedURLs(raw)) != stripped {
		return stripped
	}
	return raw
}

// streamedVisibleAnswer is the bubble text worth keeping in place of a search
// transcript. A one-line forecast is often shorter than 40 runes. A bare
// temperature or a two-character fragment is not that forecast.
func streamedVisibleAnswer(raw string) string {
	raw = streamedBubbleText(raw)
	if raw == "" {
		return ""
	}
	if snippetLooksLikeForecast(raw) && len([]rune(raw)) >= 8 {
		return raw
	}
	if len([]rune(raw)) < 40 {
		return ""
	}
	return raw
}

// dropSearchListings removes search hits. A hit is a numbered page title with
// the URL on that line or the next one, through the snippet. Later hits may be
// separated by a blank line. The block ends at a forecast sentence. Forecast
// text before or after the hits stays.
func dropSearchListings(raw string) string {
	lines := strings.Split(raw, "\n")
	drop := make([]bool, len(lines))
	for i := 0; i < len(lines); i++ {
		n, hit := searchHitNumber(lines[i])
		if drop[i] || !hit {
			continue
		}
		end, ok := searchHitBlockEnd(lines, i, n)
		if !ok {
			continue
		}
		for j := i; j <= end; j++ {
			drop[j] = true
		}
		i = end
	}
	kept := make([]string, 0, len(lines))
	for i, line := range lines {
		if !drop[i] {
			kept = append(kept, line)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func isSearchHitTitle(line string, n int) bool {
	got, ok := searchHitNumber(line)
	return ok && got == n
}

func searchHitNumber(line string) (int, bool) {
	got, rest, ok := splitNumberedResultLine(strings.TrimSpace(line))
	if !ok || snippetLooksLikeForecast(rest) {
		return 0, false
	}
	return got, true
}

// searchHitBlockEnd is the last line of hit n and any following hits. A
// forecast sentence after the URL ends the block and is not included.
func searchHitBlockEnd(lines []string, start, n int) (int, bool) {
	urlAt := searchHitURLLine(lines, start)
	if urlAt < 0 {
		return 0, false
	}
	end := urlAt
	for j := urlAt + 1; j < len(lines); j++ {
		t := strings.TrimSpace(lines[j])
		if t == "" {
			if k, ok := nextSearchHit(lines, j, n+1); ok {
				j = k - 1
				n++
				continue
			}
			break
		}
		if snippetLooksLikeForecast(t) && strings.ContainsAny(t, "。！？") && !isSearchHitTitle(lines[j], n+1) {
			break
		}
		if isSearchHitTitle(lines[j], n+1) {
			if nextURL := searchHitURLLine(lines, j); nextURL >= 0 {
				n++
				j = nextURL
				end = nextURL
				continue
			}
		}
		end = j
	}
	return end, true
}

func nextSearchHit(lines []string, blank, n int) (int, bool) {
	for j := blank + 1; j < len(lines); j++ {
		t := strings.TrimSpace(lines[j])
		if t == "" {
			continue
		}
		if isSearchHitTitle(lines[j], n) && searchHitURLLine(lines, j) >= 0 {
			return j, true
		}
		return 0, false
	}
	return 0, false
}

func searchHitURLLine(lines []string, title int) int {
	// The title line may be "1. 标题 https://…". A later line counts only when
	// it is the URL itself. "详见 https://…" is a citation, not the next hit.
	if strings.Contains(strings.TrimSpace(lines[title]), "://") {
		return title
	}
	for j := title + 1; j < len(lines); j++ {
		next := strings.TrimSpace(lines[j])
		if next == "" {
			continue
		}
		if isBareURLLine(lines[j]) {
			return j
		}
		return -1
	}
	return -1
}

func isBareURLLine(line string) bool {
	t := strings.TrimSpace(line)
	if !strings.Contains(t, "://") {
		return false
	}
	return strings.TrimSpace(stripStreamedURLs(t)) == ""
}

func stripStreamedURLs(s string) string {
	for _, scheme := range []string{"https://", "http://"} {
		for {
			start := strings.Index(s, scheme)
			if start < 0 {
				break
			}
			end := start + len(scheme)
			for end < len(s) {
				// URLs are ASCII. A following Chinese sentence must stay;
				// otherwise https://…。气温19℃ swallows the forecast.
				if s[end] <= ' ' || s[end] == ')' || s[end] >= 0x80 {
					break
				}
				end++
			}
			s = s[:start] + s[end:]
		}
	}
	return s
}

// streamedDenialAfterSearch is the model telling the user this turn has no
// lookup tool after web_search already succeeded. That sentence was streamed
// before the empty function object arrived. Keeping it hides the result.
// A sentence that already states a temperature is a forecast, not a denial.
func streamedDenialAfterSearch(answer string, history []ConversationEntry) bool {
	if snippetLooksLikeForecast(answer) {
		return false
	}
	// A denial only hides results the search actually returned. An OK
	// outcome with an empty body has nothing it could be hiding — "没有
	// 实时数据" is then the honest report, and blanking it leaves only the
	// generic stop line in place of a real answer (bot_69ee2c14
	// run_a5797d27 2026-11-16).
	if !webSearchResultsUsable(history) && !strings.HasPrefix(lastSuccessfulToolBody(history), "Public web results for ") {
		return false
	}
	for _, cue := range []string{"没有可用", "没有实时", "拿不到准确", "不能凭空", "没有查询工具"} {
		if strings.Contains(answer, cue) {
			return true
		}
	}
	return false
}

// webSearchResultsUsable reports a web_search call that came back OK with a
// body to show. An OK outcome alone does not mean usable results arrived.
func webSearchResultsUsable(history []ConversationEntry) bool {
	for _, entry := range history {
		if entry.Role != "tool" || entry.ToolName != "web_search" || entry.ToolOutcome != string(ToolExecutionOutcomeOK) {
			continue
		}
		if text, ok := entry.Content.(string); ok && strings.TrimSpace(text) != "" {
			return true
		}
	}
	return false
}

// namelessToolCallRecoveryPrompt asks for a plain-text answer after a provider
// finished with tool_calls but no function name. Another tool call is what
// produced the empty turn, so the retry must not invite one.
func namelessToolCallRecoveryPrompt(lastToolName string) string {
	prompt := "[系统] 上一条工具调用没有函数名，已被丢弃。不要再输出工具调用。请直接用纯文本回答用户。"
	if name := strings.TrimSpace(lastToolName); name != "" {
		prompt += "已有工具 " + name + " 的结果，请据此作答，不要重试该工具。"
	}
	return prompt
}

// buildEmptyResponseRecovery constructs a context-aware recovery prompt when
// the LLM returns an empty response (no content, no tool calls). The prompt
// includes information about the last tool execution to help the LLM resume
// its task, especially after tool timeouts or errors.
func buildEmptyResponseRecovery(emptyCount int, lastToolName string, outcome toolOutcome, userGoal string) string {
	var sb strings.Builder

	// Escalating urgency based on consecutive empty count. A directive's next
	// step is already written in the tool result; offering a bare reply here
	// lets the model abandon that step.
	if emptyCount <= 2 {
		sb.WriteString("[系统] 你的上一条回复为空。")
	} else if outcome.directive {
		sb.WriteString(fmt.Sprintf("[系统] 警告：你已经连续 %d 次返回空回复。请立刻执行上一条工具结果里的下一步，否则任务将被终止。", emptyCount))
	} else {
		sb.WriteString(fmt.Sprintf("[系统] 警告：你已经连续 %d 次返回空回复。你必须立即回复内容或调用工具，否则任务将被终止。", emptyCount))
	}

	// Include last tool context if available.
	// The outcome kind is determined structurally by classifyToolResult or by
	// the execution outcome, not by keyword matching on arbitrary output.
	// A directive is a host next-step instruction for a call that did not run.
	if lastToolName != "" {
		switch {
		case outcome.kind == toolOutcomeTimeout:
			sb.WriteString(fmt.Sprintf("\n上一个工具 %s 执行超时。请不要放弃——你应该：", lastToolName))
			sb.WriteString("\n1. 检查操作是否仍在后台运行（如适用）")
			sb.WriteString("\n2. 尝试用更短的超时或不同的方式重试")
			sb.WriteString("\n3. 如果无法继续，向用户说明当前进度和遇到的问题")
		case outcome.kind == toolOutcomeError && outcome.directive:
			sb.WriteString(fmt.Sprintf("\n上一个调用 %s 尚未执行。请严格按照上一条工具结果里的下一步继续，不要改用其他方法，也不要把该结果说成工具失败。", lastToolName))
		case outcome.kind == toolOutcomeError:
			sb.WriteString(fmt.Sprintf("\n上一个工具 %s 返回了错误。请分析错误原因并尝试其他方法继续完成任务。", lastToolName))
		default:
			sb.WriteString(fmt.Sprintf("\n上一个工具调用是 %s。请根据其结果继续执行任务。", lastToolName))
		}
	}

	// Remind the LLM of the original goal on later retries. A directive already
	// named the next step; offering to tell the user instead lets the model
	// abandon that step and paraphrase the tool result as a failure.
	if emptyCount >= 2 && userGoal != "" {
		goalSnippet := truncateRunesPrefix(userGoal, 200)
		sb.WriteString(fmt.Sprintf("\n\n用户的原始目标：%s", goalSnippet))
		if outcome.directive {
			sb.WriteString("\n请继续完成这个任务，并且只做上一条工具结果里写明的下一步。")
		} else {
			sb.WriteString("\n请继续完成这个任务，或者告诉用户当前的进展和遇到的问题。")
		}
	}

	return sb.String()
}

func buildToolCallTruncationRecovery(names []string, tools []map[string]interface{}, userGoal string) string {
	available := map[string]bool{}
	for _, item := range tools {
		if name := tooldef.Name(item); name != "" {
			available[name] = true
		}
	}
	editTruncated, otherTruncated := truncationRecoveryEditSplit(names)
	var sb strings.Builder
	if editTruncated && !otherTruncated {
		// An edit has no content cap. Calling the incomplete JSON "oversized"
		// is what makes the model split the replacement or switch tools.
		sb.WriteString("[system] Previous edit_file/edit_lines arguments were incomplete or invalid JSON. These tools have no content-length limit. Regenerate that edit as one complete JSON object.")
	} else if editTruncated {
		sb.WriteString("[system] Previous tool call arguments were incomplete or invalid JSON, likely because output was truncated. Regenerate complete valid JSON.")
	} else {
		sb.WriteString("[system] Previous tool call arguments were incomplete or invalid JSON, likely because output was truncated. Do not repeat the same oversized call. Regenerate complete valid JSON.")
	}
	if len(names) > 0 {
		sb.WriteString("\nTruncated tools: ")
		sb.WriteString(strings.Join(names, ", "))
	}
	if editTruncated && otherTruncated {
		sb.WriteString("\nFor edit_file and edit_lines: there is no content-length limit. Regenerate that edit as one complete JSON object.")
	}
	if containsToolName(names, "write_file") && available["write_file"] {
		sb.WriteString("\nFor write_file: no per-call content length limit. For very large content (>6000 chars), split into overwrite + append chunks to avoid model output truncation. Prefer edit_file or edit_lines for existing files.")
	}
	if containsToolName(names, "bash") && available["bash"] {
		sb.WriteString("\nFor bash: keep command <= 4000 characters. Do not embed generated file bodies in shell heredocs; use write_file chunks or targeted edits.")
	}
	if (available["edit_file"] || available["edit_lines"]) && containsToolName(names, "write_file") {
		sb.WriteString("\nFor existing files, use targeted edits instead of rewriting whole files.")
	}
	if strings.TrimSpace(userGoal) != "" {
		sb.WriteString("\nOriginal user goal: ")
		sb.WriteString(truncateRunesPrefix(userGoal, 240))
	}
	return sb.String()
}

// AppendTruncatedEditResend keeps a saved write_file partial from being
// the only instruction. The partial prompt still says how to append that
// file. A cut edit in the same response is resent as one complete call.
func AppendTruncatedEditResend(prompt string, names []string) string {
	edit, _ := truncationRecoveryEditSplit(names)
	if !edit || strings.TrimSpace(prompt) == "" {
		return prompt
	}
	return prompt + "\nedit_file and edit_lines in the same response were also incomplete JSON. Those tools have no content-length limit. Regenerate that edit as one complete JSON object."
}

func truncationRecoveryEditSplit(names []string) (edit, other bool) {
	for _, name := range names {
		switch strings.TrimSpace(name) {
		case "":
		case "edit_file", "edit_lines":
			edit = true
		default:
			other = true
		}
	}
	return edit, other
}

func containsToolName(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func llmRequestContextForLoop(cb LoopCallbacks, iteration int) (context.Context, func(error), error) {
	if provider, ok := cb.(LLMRequestContextProvider); ok {
		ctx, finish, err := provider.LLMRequestContext(iteration)
		if err != nil {
			return nil, nil, err
		}
		if ctx == nil {
			ctx = context.Background()
		}
		if finish == nil {
			finish = func(error) {}
		}
		// RunLoop owns the selection → render → transport lifecycle for every
		// request it starts. SDK compatibility retries would otherwise create a
		// successor body after this owner has already frozen the tool surface and
		// receipt. Preserve the host's context values, cancellation and deadline;
		// this only disables those hidden successor requests.
		return llm.WithTransparentRequestRetriesDisabled(ctx), finish, nil
	}
	return llm.WithTransparentRequestRetriesDisabled(context.Background()), func(error) {}, nil
}

var errLLMDispatchMissingResponse = errors.New("LLM dispatch completed without response or error")

// requireLLMDispatchResponse keeps a completed request distinct from a valid
// provider response with zero choices. A nil response has no response identity
// to bind and is therefore an adapter contract failure, not an empty answer.
func requireLLMDispatchResponse(resp *llm.Response) error {
	if resp != nil {
		return nil
	}
	return fmt.Errorf("surface_integrity_failure: %w", errLLMDispatchMissingResponse)
}

// llmRequestContextWithTimeout applies the current request route's deadline
// without replacing the host context. context.WithTimeout retains any earlier
// host deadline, cancellation signal, trace values, and scheduler ownership.
func llmRequestContextWithTimeout(ctx context.Context, cfg corelib.MaclawLLMConfig) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := time.Duration(cfg.EffectiveTimeoutSec()) * time.Second
	if llmRouteTimeoutOverride > 0 {
		timeout = llmRouteTimeoutOverride
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	// Record the deadline only when this timeout is the one that expires.
	// An earlier host deadline stays attached to the request and still aborts
	// an in-flight stream. Streaming may outlive a deadline we own, after headers.
	if deadline, ok := timeoutCtx.Deadline(); ok {
		parentDeadline, parentHasDeadline := ctx.Deadline()
		if !parentHasDeadline || deadline.Before(parentDeadline) {
			timeoutCtx = llm.BindRouteStreamDeadline(timeoutCtx, deadline, ctx)
		}
	}
	return timeoutCtx, cancel
}

// ---------------------------------------------------------------------------
// toolOutcome — structured classification of tool execution results.
//
// All classification logic lives in classifyToolResult, which inspects the
// well-known prefixes produced by our own tool implementations (e.g.
// "[错误] 命令超时", "工具执行异常"). This is NOT keyword matching on
// arbitrary LLM output — these are structured markers we control.
// ---------------------------------------------------------------------------

type toolOutcomeKind int

const (
	toolOutcomeOK      toolOutcomeKind = iota // tool executed successfully
	toolOutcomeTimeout                        // tool hit a deadline / timeout
	toolOutcomeError                          // tool returned a known error
)

type toolOutcome struct {
	kind    toolOutcomeKind
	snippet string // last ~300 runes of the result for logging
	// directive marks a host next-step instruction for a call that did not
	// run. Empty-response recovery follows that instruction.
	directive bool
}

// classifyToolResult inspects the tool result string and returns a structured
// outcome. The markers checked here are produced by our own tool code:
//
//   - "[错误] 命令超时"  → tools_local.go, im_tools_local.go
//   - "[错误] 退出码"    → tools_local.go, im_tools_local.go
//   - "[错误] 命令启动失败" → tools_local.go, im_tools_local.go
//   - "[错误] ..."       → im_tool_async_wait.go
//   - "工具执行异常"     → im_tool_execution.go (panic recovery)
//   - "未知工具"         → im_tool_execution.go, subagent callbacks
//   - "参数解析失败"     → im_tool_execution.go, tui callbacks
//   - "错误:"           → various tool handlers
//   - "Error:" / "error:" → tool handlers. read_tool_result uses the
//     lowercase spelling. Matching only "Error:" recorded that failure
//     as a successful page.
func classifyToolResult(result string) toolOutcome {
	snippet := truncateRunesSuffix(result, 300)

	// Timeout: our bash/ssh tools append "[错误] 命令超时（N 秒）".
	if strings.Contains(result, "[错误] 命令超时") {
		return toolOutcome{kind: toolOutcomeTimeout, snippet: snippet}
	}

	// Structured error markers from our tool implementations.
	errorPrefixes := []string{
		"[错误]",   // tools_local, im_tools_local, im_tool_async_wait
		"工具执行异常", // im_tool_execution.go panic recovery
		"未知工具",   // im_tool_execution.go, subagent callbacks
		"参数解析失败", // im_tool_execution.go, tui callbacks
		"错误:",    // various tool handlers
	}
	trimmed := strings.TrimSpace(result)
	for _, prefix := range errorPrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return toolOutcome{kind: toolOutcomeError, snippet: snippet}
		}
	}
	// read_tool_result and the isolated runtime emit lowercase "error:".
	// Only that spelling and "Error:" are structured markers. EqualFold
	// also matched "ERROR:", which successful command output can print.
	if strings.HasPrefix(trimmed, "error:") || strings.HasPrefix(trimmed, "Error:") {
		return toolOutcome{kind: toolOutcomeError, snippet: snippet}
	}
	// Also check for [错误] appearing mid-result (e.g. bash output + error).
	if strings.Contains(result, "\n[错误]") {
		return toolOutcome{kind: toolOutcomeError, snippet: snippet}
	}

	return toolOutcome{kind: toolOutcomeOK, snippet: snippet}
}

// truncateRunesSuffix returns the last n runes of s (UTF-8 safe).
// If s has fewer than n runes, returns s unchanged.
func truncateRunesSuffix(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[len(runes)-n:])
}

// truncateRunesPrefix returns the first n runes of s with "..." appended (UTF-8 safe).
// If s has fewer than n runes, returns s unchanged.
func truncateRunesPrefix(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "..."
}

// isOutputTruncationFinish reports a finish_reason that means the provider cut
// the generation off at the token budget. "length" is the OpenAI-compatible
// value; "max_tokens" is emitted by Anthropic-style adapters. A turn that
// finished this way with no content/reasoning/tool calls never produced a
// reply — it is not an empty response and must not burn the empty-response
// budget that terminates the run.
func isOutputTruncationFinish(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens":
		return true
	default:
		return false
	}
}

// appendLoopDisplayReasoning preserves every provider-supplied, display-safe
// reasoning summary from a multi-round tool loop while suppressing the common
// final-summary repetition. It intentionally does not infer or manufacture
// reasoning content.
func appendLoopDisplayReasoning(buf *strings.Builder, reasoning string) {
	reasoning = strings.TrimSpace(reasoning)
	if reasoning == "" {
		return
	}
	existing := buf.String()
	if existing == "" {
		buf.WriteString(reasoning)
		return
	}
	if strings.Contains(existing, reasoning) {
		return
	}
	if strings.HasPrefix(reasoning, existing) {
		buf.Reset()
		buf.WriteString(reasoning)
		return
	}
	buf.WriteString("\n\n")
	buf.WriteString(reasoning)
}

// forwardVisibleStreamToken prepares one model delta for the host.
// A leading U+0002 is the rejected-round reset. It is forwarded unchanged
// and is not reply text, so it is not written into streamed. Sanitizing it
// drops the marker and leaves the cleared forecast in the bubble.
// A leading U+0001 stays the reasoning lane. Interior sentinels are removed
// so a joined token string cannot paint a square between words.
func forwardVisibleStreamToken(delta string, streamed *strings.Builder) (string, bool) {
	if delta == "" {
		return "", false
	}
	if strings.HasPrefix(delta, "\x02") {
		// The suffix is replacement text for viewers that keep it. Interior
		// sentinels in that suffix are not text.
		body := textutil.SanitizeVisibleChatText(delta[1:])
		if body == "" {
			return "\x02", true
		}
		return "\x02" + body, true
	}
	marker, body := textutil.SplitVisibleStreamDelta(delta)
	if body == "" {
		return "", false
	}
	if marker == "\x01" {
		return "\x01" + body, true
	}
	if streamed != nil {
		streamed.WriteString(body)
	}
	return body, true
}

// reasoningSentinelCallback prefixes reasoning deltas with the sentinel lane
// marker and filters reserved protocol tokens across delta boundaries. The
// returned flush drops an unterminated token prefix at end of stream.
func reasoningSentinelCallback(rawOnToken llm.TokenCallback) (llm.TokenCallback, func()) {
	if rawOnToken == nil {
		return nil, func() {}
	}
	write, filterFlush := llm.FilterModelProtocolTokens(func(body string) {
		if body == "" {
			return
		}
		rawOnToken("\x01" + body)
	})
	return func(delta string) {
		if delta == "" {
			return
		}
		// The marker is the lane, not part of the thought. Strip any sentinel
		// already inside this piece before prefixing one.
		body := textutil.SanitizeVisibleChatText(delta)
		if body == "" {
			return
		}
		write(body)
	}, filterFlush
}

func parkLLMRetryLease(cb LoopCallbacks) bool {
	if cb == nil {
		return false
	}
	parker, ok := cb.(LLMRetryParking)
	if !ok || parker == nil {
		return false
	}
	parker.ParkLLMRetry()
	return true
}

func resumeLLMRetryLease(cb LoopCallbacks, ctx context.Context) error {
	if cb == nil {
		return nil
	}
	parker, ok := cb.(LLMRetryParking)
	if !ok || parker == nil {
		return nil
	}
	return parker.ResumeLLMRetry(ctx)
}

// dropUncommittedTransientStreamPartial forgets a stream that ended on a
// temporary upstream error or a transport cut before any answer or finished
// tool call. Reasoning already shown in the thinking panel is display, and an
// opened call with no arguments has not run. Visible assistant text and calls
// that already have arguments stay on the response. Call this before
// finishAttempt: a non-nil partial is ambiguous delivery, and a coding host
// would quarantine the tool belt before that retry.
func dropUncommittedTransientStreamPartial(resp *llm.Response, err error) *llm.Response {
	if resp == nil || err == nil || llm.ResponseHasCommittedAnswer(resp) {
		return resp
	}
	if !llm.UncommittedStreamCutCanRetry(err) {
		return resp
	}
	return nil
}

// failedLLMAttemptDelivery keeps a clean gateway rejection off the ambiguous
// path. Coding compatibility hosts quarantine the executable surface only for
// ambiguous delivery; marking a 502 that way would drop the tools before the
// backoff retry can send again.
func failedLLMAttemptDelivery(containAmbiguous bool, resp *llm.Response, err error) ToolSurfaceDeliveryState {
	if containAmbiguous && gatewayRejectedLLMFailure(resp, err) {
		return ToolSurfaceTransportRejected
	}
	return ToolSurfaceAmbiguousDelivery
}

// llmReplanAlreadyRequested reports that live user steering has replaced the
// attempt currently in flight. The discarded attempt is host_steered at every
// finish site, including a completed response and a missing dispatch.
func llmReplanAlreadyRequested(cb LoopCallbacks) bool {
	replanner, ok := cb.(LLMReplanAware)
	return ok && replanner.LLMReplanRequested()
}

// replacePausedToolResult drops an ask_user or record_audio control marker
// once a steer already owns the turn. The call did run; the pause did not.
func replacePausedToolResult(execResult *ToolExecutionResult, result *string) {
	note := "Tool call finished after newer user guidance arrived, so the turn was not paused."
	execResult.Result = note
	*result = note
}

// llmAttemptDeliveryForError classifies a failed model attempt. A live steer
// has already discarded that attempt, so the delivery is host_steered and a
// resident compatibility belt stays listed for the successor request. The
// provider error itself does not change: without a steer it remains a gateway
// rejection or ambiguous delivery.
func llmAttemptDeliveryForError(cb LoopCallbacks, containAmbiguous bool, resp *llm.Response, err error) ToolSurfaceDeliveryState {
	if llmReplanAlreadyRequested(cb) {
		return ToolSurfaceHostSteered
	}
	return failedLLMAttemptDelivery(containAmbiguous, resp, err)
}

// streamFailureBelongsToOuterRetry reports that a failed stream stays with
// the outer loop instead of sending an immediate non-stream request. The
// outer loop re-sends a retryable empty failure, including a route deadline,
// after backoff. A partial render is not re-sent, and neither is host
// cancellation. A terminal Hub denial also stays here so the loop does not
// send a second request that will fail the same way. An immediate non-stream
// request would repeat visible output or hit the same outage before that backoff.
func streamFailureBelongsToOuterRetry(ctx context.Context, resp *llm.Response, err error) bool {
	if err == nil {
		return false
	}
	if _, rejected := toolOutputSchemaRejection(err); rejected {
		// A non-stream resend would repeat the same rejected tool-call
		// output (an HTTP-status body or a 200 error frame). The rejection
		// goes back to the loop, whose corrective round feeds the validator
		// answer back to the model.
		return true
	}
	// An upstream model rejection already names the failure. A non-stream
	// retry would hide that text behind an empty completion.
	var upstream *llm.UpstreamModelError
	if errors.As(err, &upstream) {
		return true
	}
	if ctx.Err() != nil || resp != nil || hubDenialForbidsRetry(err) {
		return true
	}
	if llmErrStatus(err) == http.StatusUnauthorized || llm.IsOAuthAuthRetryError(err) {
		return true
	}
	return shouldRetrySimpleLLMError(err)
}

// doLLMRequestWithToolsStream sends a streaming LLM request, calling onToken
// for each text delta. Falls back to non-streaming if the streaming request fails.
func doLLMRequestWithToolsStream(ctx context.Context, cfg corelib.MaclawLLMConfig, conversation []interface{}, tools []map[string]interface{}, httpClient *http.Client, onToken llm.TokenCallback) (*llm.Response, error) {
	return doLLMRequestWithToolsStreamWithBeforeFallback(ctx, cfg, conversation, tools, toolSurfaceInvocationPolicyForConfig(cfg), httpClient, onToken, nil)
}

// toolSurfaceFallbackPreparation returns a complete successor request surface.
// A fallback is an independent outbound request, so its definitions, client
// and invocation policy must originate together from the successor owner.
// The callback is deliberately unable to return a partial update such as only
// a new definitions slice: that shape invites a predecessor policy/client to
// leak into the successor wire request.
type toolSurfaceFallbackPreparation struct {
	Definitions      []map[string]interface{}
	HTTPClient       *http.Client
	InvocationPolicy ToolSurfaceInvocationPolicy
}

// errToolSurfaceFallbackSuppressed says the owner intentionally declined to
// create a successor (for example because the predecessor delivery is
// ambiguous). It is distinct from preparation failure so the caller can retain
// the original transport error instead of mislabeling a non-existent successor
// as an integrity failure.
var errToolSurfaceFallbackSuppressed = errors.New("tool surface fallback suppressed")

// doLLMRequestWithToolsStreamWithBeforeFallback invokes beforeFallback at the
// boundary where a failed streaming attempt is replaced by a non-streaming
// HTTP request. The callback returns a complete successor preparation: a fresh
// receipt must verify the fallback bytes, never the predecessor stream's
// manifest or policy projection. A non-nil callback error is a failed successor
// preparation; the original streaming error is not safe to retain because it
// would hide a distinct surface-integrity failure. Callers that correlate tool
// calls to requests use it to mint a fresh server-owned surface epoch too.
func doLLMRequestWithToolsStreamWithBeforeFallback(ctx context.Context, cfg corelib.MaclawLLMConfig, conversation []interface{}, tools []map[string]interface{}, policy ToolSurfaceInvocationPolicy, httpClient *http.Client, onToken llm.TokenCallback, beforeFallback func() (toolSurfaceFallbackPreparation, error)) (*llm.Response, error) {
	rawOnToken := onToken
	var rolePrefixFilter *rolePrefixStreamFilter
	var reasoningCB llm.TokenCallback
	var flushThink func()
	var flushProtocolTokens func()
	var flushReasoningTokens func()
	if onToken != nil {
		// Tokenizer control tokens (<|...|>, <｜...｜>) are wire vocabulary,
		// not answer text. A provider stream normally filters them before the
		// callback, but this last boundary holds even for a path that does
		// not, so a host never renders or records one.
		protocolWrite, protocolFlush := llm.FilterModelProtocolTokens(onToken)
		flushProtocolTokens = protocolFlush
		rolePrefixFilter = newRolePrefixStreamFilter(protocolWrite)
		reasoningCB, flushReasoningTokens = reasoningSentinelCallback(rawOnToken)
		// Inline <think> blocks are reasoning even when the provider left them
		// in the content channel. Divert them before the visible writer so a
		// host cannot publish the scratchpad as the answer.
		write, flush := llm.DivertInlineThinkTags(rolePrefixFilter.Write, reasoningCB)
		flushThink = flush
		onToken = write
	}
	flushRolePrefixFilter := func() {
		if flushThink != nil {
			flushThink()
		}
		if rolePrefixFilter != nil {
			rolePrefixFilter.Flush()
		}
		if flushProtocolTokens != nil {
			flushProtocolTokens()
		}
		if flushReasoningTokens != nil {
			flushReasoningTokens()
		}
	}

	if cfg.IsResponsesAPI() || cfg.IsResponsesWebSocket() {
		// Responses reasoning summaries need to arrive while the turn is busy so
		// the UI can keep its thinking panel open. The sentinel distinguishes
		// display-safe reasoning from ordinary assistant text in the shared host
		// callback protocol.
		choice, parallel := toolSurfacePolicyRequestOptions(policy)
		resp, err := llm.DoResponsesAPIRequestStreamWithOptions(ctx, cfg, conversation, tools, httpClient, onToken, reasoningCB, llm.ResponsesAPIRequestOptions{Stream: true, Tools: tools, ExplicitToolReplacement: true, ToolChoice: choice, ParallelToolCalls: parallel})
		flushRolePrefixFilter()
		if err != nil {
			if streamFailureBelongsToOuterRetry(ctx, resp, err) {
				return resp, err
			}
			log.Printf("[agent-loop] Responses streaming failed, falling back to non-stream: %v", err)
			if beforeFallback != nil {
				preparation, preparationErr := beforeFallback()
				if preparationErr != nil {
					if errors.Is(preparationErr, errToolSurfaceFallbackSuppressed) {
						return resp, err
					}
					return resp, preparationErr
				}
				if preparation.HTTPClient == nil {
					return resp, fmt.Errorf("surface_integrity_failure: successor fallback preparation has no receipt client")
				}
				if preparation.Definitions == nil {
					// nil definitions are a valid explicit empty replacement. The
					// receipt client will serialize tools:[] at the final boundary.
					preparation.Definitions = []map[string]interface{}{}
				}
				tools = preparation.Definitions
				httpClient = preparation.HTTPClient
				policy = preparation.InvocationPolicy
			}
			return llmCallWithoutRejectedImages(cfg, conversation, func(conv []interface{}) (*llm.Response, error) {
				return doResponsesRequestWithTools(ctx, cfg, conv, tools, policy, httpClient)
			})
		}
		return resp, err
	}

	if cfg.Protocol == "anthropic" {
		// Anthropic thinking arrives as thinking_delta, not reasoning_content.
		resp, err := llm.DoAnthropicRequestStreamWithReasoning(ctx, cfg, conversation, tools, httpClient, onToken, reasoningCB)
		flushRolePrefixFilter()
		if err != nil {
			if streamFailureBelongsToOuterRetry(ctx, resp, err) {
				return resp, err
			}
			log.Printf("[agent-loop] streaming failed, falling back to non-stream: %v", err)
			if beforeFallback != nil {
				preparation, preparationErr := beforeFallback()
				if preparationErr != nil {
					if errors.Is(preparationErr, errToolSurfaceFallbackSuppressed) {
						return resp, err
					}
					return resp, preparationErr
				}
				if preparation.HTTPClient == nil {
					return resp, fmt.Errorf("surface_integrity_failure: successor fallback preparation has no receipt client")
				}
				if preparation.Definitions == nil {
					preparation.Definitions = []map[string]interface{}{}
				}
				tools = preparation.Definitions
				httpClient = preparation.HTTPClient
				policy = preparation.InvocationPolicy
			}
			return llmCallWithoutRejectedImages(cfg, conversation, func(conv []interface{}) (*llm.Response, error) {
				return llm.DoAnthropicRequestWithOptions(ctx, cfg, conv, tools, httpClient, llm.AnthropicMessagesRequestOptions{
					Tools: tools, ExplicitToolReplacement: true,
				})
			})
		}
		return resp, nil
	}
	// Chat Completions providers (including DeepSeek) expose reasoning via
	// delta.reasoning_content. Forward it immediately with the same sentinel
	// used by Responses so hosts can show the thinking panel while busy.
	choice, parallel := toolSurfacePolicyRequestOptions(policy)
	resp, err := llm.DoOpenAIRequestStreamWithOptions(ctx, cfg, conversation, tools, httpClient, onToken, reasoningCB, llm.OpenAIChatRequestOptions{Stream: true, Tools: tools, ExplicitToolReplacement: true, ToolChoice: choice, ParallelToolCalls: parallel})
	flushRolePrefixFilter()
	if err != nil {
		if streamFailureBelongsToOuterRetry(ctx, resp, err) {
			return resp, err
		}
		// CodeGen's call above is already the buffered completion. Another
		// request would repeat that same wire.
		if corelib.IsCodeGenURL(cfg.URL) {
			return resp, err
		}
		log.Printf("[agent-loop] streaming failed, falling back to non-stream: %v", err)
		if beforeFallback != nil {
			preparation, preparationErr := beforeFallback()
			if preparationErr != nil {
				if errors.Is(preparationErr, errToolSurfaceFallbackSuppressed) {
					return resp, err
				}
				return resp, preparationErr
			}
			if preparation.HTTPClient == nil {
				return resp, fmt.Errorf("surface_integrity_failure: successor fallback preparation has no receipt client")
			}
			if preparation.Definitions == nil {
				preparation.Definitions = []map[string]interface{}{}
			}
			tools = preparation.Definitions
			httpClient = preparation.HTTPClient
			policy = preparation.InvocationPolicy
		}
		// Fallback is a distinct wire attempt. Its policy may differ from the
		// failed streaming predecessor, so recompute the provider-native Chat
		// projection after beforeFallback returned the successor snapshot.
		choice, parallel = toolSurfacePolicyRequestOptions(policy)
		return llmCallWithoutRejectedImages(cfg, conversation, func(conv []interface{}) (*llm.Response, error) {
			return llm.DoOpenAIRequestWithOptions(ctx, cfg, conv, tools, httpClient, llm.OpenAIChatRequestOptions{Stream: false, Tools: tools, ExplicitToolReplacement: true, ToolChoice: choice, ParallelToolCalls: parallel})
		})
	}
	return resp, nil
}
