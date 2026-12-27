package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/llm/moa"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
	"github.com/RapidAI/CodeClaw/corelib/tooldef"
)

var callCounter atomic.Int64

// mockCallbacks implements LoopCallbacks for testing.
type mockCallbacks struct {
	config      corelib.MaclawLLMConfig
	maxIter     int
	sysPrompt   string
	tools       []map[string]interface{}
	toolResult  string
	toolOutcome ToolExecutionOutcome
	allowed     map[string]bool
	callAllowed map[string]bool
	callReason  string
	tokens      []string
	toolCalls   []string
	toolArgs    []string
	toolEvents  []string
	stopped     bool
}

type invocationPolicyCallbacks struct {
	mockCallbacks
	policy ToolSurfaceInvocationPolicy
	err    error
}

func (m *invocationPolicyCallbacks) ToolSurfaceInvocationPolicy(int) (ToolSurfaceInvocationPolicy, error) {
	return m.policy, m.err
}

type rotatingInvocationPolicyCallbacks struct {
	mockCallbacks
	policies []ToolSurfaceInvocationPolicy
	calls    int
}

type fallbackPolicyFailureCallbacks struct {
	*rotatingInvocationPolicyCallbacks
	events *[]ToolSurfaceEvent
}

type fallbackLifecycleFailureCallbacks struct {
	*mockCallbacks
	calls  int
	events []ToolSurfaceEvent
}

type policyEventCallbacks struct {
	*invocationPolicyCallbacks
	events *[]ToolSurfaceEvent
}

type reserveFailureCallbacks struct {
	*mockCallbacks
	events       []ToolSurfaceEvent
	reserveCalls int
}

type contextFailureCallbacks struct {
	*mockCallbacks
	events       []ToolSurfaceEvent
	contextCalls int
}

func (m *rotatingInvocationPolicyCallbacks) ToolSurfaceInvocationPolicy(int) (ToolSurfaceInvocationPolicy, error) {
	if len(m.policies) == 0 {
		return ToolSurfaceInvocationPolicy{}, fmt.Errorf("no test invocation policies")
	}
	index := m.calls
	m.calls++
	if index >= len(m.policies) {
		index = len(m.policies) - 1
	}
	return m.policies[index], nil
}

func (m *fallbackPolicyFailureCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	*m.events = append(*m.events, event)
}

func (m *fallbackLifecycleFailureCallbacks) BuildToolsForModelRequest(string, int) []map[string]interface{} {
	m.calls++
	if m.calls == 1 {
		return []map[string]interface{}{tooldef.BuildToolDef("first_tool", "first", map[string]interface{}{"type": "object"})}
	}
	// The wire projection coerces or drops malformed scalar fields (e.g. a
	// non-string description), so it can no longer fail the successor manifest.
	// A value that cannot survive the freeze's JSON snapshot still can.
	return []map[string]interface{}{{
		"type": "function",
		"function": map[string]interface{}{
			"name":        "invalid_successor",
			"description": "successor",
			"parameters":  map[string]interface{}{"type": "object", "unserializable": make(chan int)},
		},
	}}
}

func (m *fallbackLifecycleFailureCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	m.events = append(m.events, event)
}

func (m *policyEventCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	*m.events = append(*m.events, event)
}

func (m *reserveFailureCallbacks) ReserveToolSurfaceRequestChannel(context.Context, corelib.MaclawLLMConfig) (ToolSurfaceRequestChannel, error) {
	m.reserveCalls++
	return nil, fmt.Errorf("reservation unavailable")
}

func (m *reserveFailureCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	m.events = append(m.events, event)
}

func (m *contextFailureCallbacks) LLMRequestContext(int) (context.Context, func(error), error) {
	m.contextCalls++
	return nil, nil, fmt.Errorf("request context unavailable")
}

func (m *contextFailureCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	m.events = append(m.events, event)
}

func (m *mockCallbacks) GetLLMConfig() corelib.MaclawLLMConfig      { return m.config }
func (m *mockCallbacks) GetMaxIterations() int                      { return m.maxIter }
func (m *mockCallbacks) BuildSystemPrompt(string, bool) string      { return m.sysPrompt }
func (m *mockCallbacks) BuildTools(string) []map[string]interface{} { return m.tools }
func (m *mockCallbacks) ExecuteTool(name, args string) string {
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	return m.toolResult
}
func (m *mockCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	if m.toolOutcome == "" {
		return ToolExecutionResult{Result: m.ExecuteTool(name, args), Outcome: executionOutcomeFromToolOutcome(classifyToolResult(m.toolResult).kind)}
	}
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	return ToolExecutionResult{Result: m.toolResult, Outcome: m.toolOutcome}
}

type callIDCallbacks struct {
	mockCallbacks
	callID string
}

func (m *callIDCallbacks) ExecuteToolCall(name, args, callID string) ToolExecutionResult {
	m.callID = callID
	return ToolExecutionResult{Result: m.ExecuteTool(name, args), Outcome: ToolExecutionOutcomeOK}
}

func TestBuildToolsForModelRequestSyncsTheFilteredSlice(t *testing.T) {
	cb := &syncDirectoryCallbacks{mockCallbacks: mockCallbacks{
		tools: []map[string]interface{}{
			{"type": "function", "function": map[string]interface{}{"name": "keep"}},
			{"type": "function", "function": map[string]interface{}{"name": "hidden"}},
		},
		allowed: map[string]bool{"keep": true},
	}}
	got := buildToolsForModelRequest(cb, "hi", 0)
	if len(got) != 1 || cb.seen != 1 {
		t.Fatalf("sent=%d synced=%d", len(got), cb.seen)
	}
}

type syncDirectoryCallbacks struct {
	mockCallbacks
	seen int
}

func (s *syncDirectoryCallbacks) SyncDirectoryToRenderedTools(tools []map[string]interface{}) {
	s.seen = len(tools)
}

func TestRefreshOutboundSystemPromptKeepsOneContractReminder(t *testing.T) {
	cb := &contractPromptCallbacks{mockCallbacks: mockCallbacks{sysPrompt: "after directory"}}
	outbound := []interface{}{map[string]string{"role": "system", "content": "before\n\n[本轮契约]\n目标：goal\n尚未赋值：x"}}
	host := []interface{}{map[string]string{"role": "system", "content": "before"}}
	refreshOutboundSystemPrompt(cb, host, outbound, "hi", true)
	got := conversationSystemPrompt(outbound)
	if !strings.Contains(got, "after directory") || strings.Contains(got, "before") {
		t.Fatalf("outbound=%q", got)
	}
	if strings.Count(got, "[本轮契约]") != 1 {
		t.Fatalf("reminder count=%d in %q", strings.Count(got, "[本轮契约]"), got)
	}
	if conversationSystemPrompt(host) != "after directory" {
		t.Fatalf("host=%q", conversationSystemPrompt(host))
	}
}

type contractPromptCallbacks struct {
	mockCallbacks
}

func (c *contractPromptCallbacks) IterationContract() (string, []string, []string) {
	return "goal", []string{"x"}, nil
}

func TestAdoptRenderedSystemPromptReplacesOnlyAChangedHostPrompt(t *testing.T) {
	conversation := []interface{}{map[string]string{"role": "system", "content": "before"}}
	same := &mockCallbacks{sysPrompt: "before"}
	adoptRenderedSystemPrompt(same, conversation, "hi", true)
	if got := conversationSystemPrompt(conversation); got != "before" {
		t.Fatalf("unchanged prompt was rewritten: %q", got)
	}
	changed := &mockCallbacks{sysPrompt: "after publish"}
	adoptRenderedSystemPrompt(changed, conversation, "hi", true)
	if got := conversationSystemPrompt(conversation); got != "after publish" {
		t.Fatalf("changed prompt was not adopted: %q", got)
	}
}

func TestExecuteAuthorizedLoopToolCallPreservesHostCallID(t *testing.T) {
	callbacks := &callIDCallbacks{mockCallbacks: mockCallbacks{toolResult: "ok"}}
	got := executeAuthorizedLoopToolCall(callbacks, "opaque_adapter", `{}`, "call-opaque-1")
	if got.Result != "ok" || callbacks.callID != "call-opaque-1" {
		t.Fatalf("result=%+v call id=%q", got, callbacks.callID)
	}
}

type epochAwareCallbacks struct {
	mockCallbacks
	epochs []string
	seen   ToolCallExecutionContext
}

// contextExecutorPreferredCallbacks has both executor forms on purpose. It
// proves a model response cannot accidentally fall through to the epoch-less
// structured compatibility API when the host supplies the request-bound one.
type contextExecutorPreferredCallbacks struct {
	mockCallbacks
	structuredCalls int
	seen            ToolCallExecutionContext
}

type requestSurfaceBreakdownCallbacks struct {
	mockCallbacks
	rendered  []map[string]interface{}
	breakdown []LoopInputBreakdown
	events    []ToolSurfaceEvent
}

type breakdownMutatingCallbacks struct {
	requestSurfaceBreakdownCallbacks
	mutated bool
}

type rotatingBreakdownMutatingCallbacks struct {
	mockCallbacks
	rendered  [][]map[string]interface{}
	current   []map[string]interface{}
	calls     int
	mutations int
}

type retryFreezeFailureCallbacks struct {
	mockCallbacks
	calls  int
	events []ToolSurfaceEvent
}

type rotatingRequestSurfaceCallbacks struct {
	mockCallbacks
	rendered [][]map[string]interface{}
	calls    int
}

// epochOrderedRequestSurfaceCallbacks records the epoch visible to the
// request-bound renderer. It proves every outbound successor gets its epoch
// before it replaces the callback's current tool surface.
type epochOrderedRequestSurfaceCallbacks struct {
	mockCallbacks
	rendered       [][]map[string]interface{}
	calls          int
	currentEpoch   string
	epochs         []string
	renderedEpochs []string
}

// replanEpochOrderedRequestSurfaceCallbacks makes live steering arrive only
// after the predecessor renderer has installed its request surface. It guards
// the ownership boundary that a replan shares with fallback and retry: the
// successor must invalidate the predecessor epoch before replacement render.
type replanEpochOrderedRequestSurfaceCallbacks struct {
	epochOrderedRequestSurfaceCallbacks
	replanPending atomic.Bool
	steered       atomic.Bool
	receipts      []ToolSurfaceReceipt
}

// rotatingLegacyStaticSurfaceCallbacks intentionally omits the request-local
// renderer. It models the S0.5 compatibility path, which must still rebuild
// its complete replacement surface for every real outbound request instead of
// reusing the loop's previous in-memory definitions.
type rotatingLegacyStaticSurfaceCallbacks struct {
	mockCallbacks
	rendered [][]map[string]interface{}
	calls    int
}

type rotatingReceiptSurfaceCallbacks struct {
	rotatingRequestSurfaceCallbacks
	receipts []ToolSurfaceReceipt
}

type receiptObservingCallbacks struct {
	mockCallbacks
	receipts []ToolSurfaceReceipt
	events   []ToolSurfaceEvent
}

type manifestMutatingCallbacks struct {
	receiptObservingCallbacks
	mutated bool
}

type boundManifestMutatingCallbacks struct {
	*boundChannelCallbacks
	mutated bool
}

type boundAuditEvidenceMutatingCallbacks struct {
	*boundChannelCallbacks
	evidence ToolSurfacePlanEvidence
	mutated  bool
}

func (m *receiptObservingCallbacks) OnToolSurfaceReceipt(receipt ToolSurfaceReceipt) {
	m.receipts = append(m.receipts, receipt)
}

func (m *receiptObservingCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	m.events = append(m.events, event)
}

func (m *manifestMutatingCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	m.receiptObservingCallbacks.OnToolSurfaceEvent(event)
	if m.mutated || event.Kind != ToolSurfaceEventManifestCreated || len(m.tools) == 0 {
		return
	}
	m.mutated = true
	function, _ := m.tools[0]["function"].(map[string]interface{})
	if function != nil {
		function["description"] = "mutated after manifest creation"
	}
}

func (m *boundManifestMutatingCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	m.boundChannelCallbacks.OnToolSurfaceEvent(event)
	if m.mutated || event.Kind != ToolSurfaceEventManifestCreated || len(m.tools) == 0 {
		return
	}
	m.mutated = true
	function, _ := m.tools[0]["function"].(map[string]interface{})
	if function != nil {
		function["description"] = "mutated after bound manifest creation"
	}
}

func (m *boundAuditEvidenceMutatingCallbacks) ToolSurfaceAuditEvidence(ToolCallExecutionContext) ToolSurfacePlanEvidence {
	return m.evidence
}

func (m *boundAuditEvidenceMutatingCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	m.boundChannelCallbacks.OnToolSurfaceEvent(event)
	if m.mutated || event.Kind != ToolSurfaceEventManifestCreated || len(m.evidence.Omitted) == 0 {
		return
	}
	m.mutated = true
	m.evidence.Omitted[0].ReasonCode = "mutated_after_manifest"
}

func (*manifestMutatingCallbacks) ContainToolSurfaceAmbiguousDelivery() bool { return true }

func (m *requestSurfaceBreakdownCallbacks) BuildToolsForModelRequest(string, int) []map[string]interface{} {
	return m.rendered
}

func (m *requestSurfaceBreakdownCallbacks) OnLoopInputBreakdown(breakdown LoopInputBreakdown) {
	m.breakdown = append(m.breakdown, breakdown)
}

func (m *requestSurfaceBreakdownCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	m.events = append(m.events, event)
}

func (m *breakdownMutatingCallbacks) OnLoopInputBreakdown(breakdown LoopInputBreakdown) {
	m.requestSurfaceBreakdownCallbacks.OnLoopInputBreakdown(breakdown)
	if m.mutated || len(m.rendered) == 0 {
		return
	}
	m.mutated = true
	function, _ := m.rendered[0]["function"].(map[string]interface{})
	if function != nil {
		function["description"] = "mutated from input breakdown observer"
	}
}

func (m *rotatingBreakdownMutatingCallbacks) BuildToolsForModelRequest(string, int) []map[string]interface{} {
	if len(m.rendered) == 0 {
		return nil
	}
	index := m.calls
	m.calls++
	if index >= len(m.rendered) {
		index = len(m.rendered) - 1
	}
	m.current = m.rendered[index]
	return m.current
}

func (m *rotatingBreakdownMutatingCallbacks) OnLoopInputBreakdown(LoopInputBreakdown) {
	if len(m.current) == 0 {
		return
	}
	function, _ := m.current[0]["function"].(map[string]interface{})
	if function != nil {
		m.mutations++
		function["description"] = fmt.Sprintf("mutated after attempt %d", m.mutations)
	}
}

func (m *retryFreezeFailureCallbacks) BuildToolsForModelRequest(string, int) []map[string]interface{} {
	m.calls++
	if m.calls == 1 {
		return []map[string]interface{}{tooldef.BuildToolDef("first_attempt", "first", map[string]interface{}{"type": "object"})}
	}
	return []map[string]interface{}{{
		"type": "function",
		"function": map[string]interface{}{
			"name":        "unserializable_retry",
			"description": "must not send",
			"parameters":  map[string]interface{}{"type": "object", "invalid": func() {}},
		},
	}}
}

func (m *retryFreezeFailureCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	m.events = append(m.events, event)
}

func (m *rotatingRequestSurfaceCallbacks) BuildToolsForModelRequest(string, int) []map[string]interface{} {
	if len(m.rendered) == 0 {
		return nil
	}
	index := m.calls
	m.calls++
	if index >= len(m.rendered) {
		index = len(m.rendered) - 1
	}
	return m.rendered[index]
}

func (m *epochOrderedRequestSurfaceCallbacks) BeginToolSurfaceEpoch(iteration int) string {
	epoch := fmt.Sprintf("epoch-%d-%d", iteration, len(m.epochs)+1)
	m.currentEpoch = epoch
	m.epochs = append(m.epochs, epoch)
	return epoch
}

func (m *epochOrderedRequestSurfaceCallbacks) BuildToolsForModelRequest(string, int) []map[string]interface{} {
	m.renderedEpochs = append(m.renderedEpochs, m.currentEpoch)
	if len(m.rendered) == 0 {
		return nil
	}
	index := m.calls
	m.calls++
	if index >= len(m.rendered) {
		index = len(m.rendered) - 1
	}
	return m.rendered[index]
}

func (m *replanEpochOrderedRequestSurfaceCallbacks) BuildToolsForModelRequest(userText string, iteration int) []map[string]interface{} {
	tools := m.epochOrderedRequestSurfaceCallbacks.BuildToolsForModelRequest(userText, iteration)
	if !m.steered.Swap(true) {
		m.replanPending.Store(true)
	}
	return tools
}

func (m *replanEpochOrderedRequestSurfaceCallbacks) LLMReplanRequested() bool {
	return m.replanPending.Load()
}

func (m *replanEpochOrderedRequestSurfaceCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	if !m.replanPending.Swap(false) {
		return nil
	}
	return append(conversation, map[string]string{"role": "user", "content": "steer"})
}

func (*replanEpochOrderedRequestSurfaceCallbacks) OnToolExecuted(string, string, string, bool) {}
func (*replanEpochOrderedRequestSurfaceCallbacks) OnEmptyResponse(int) bool                    { return false }

func (m *replanEpochOrderedRequestSurfaceCallbacks) OnToolSurfaceReceipt(receipt ToolSurfaceReceipt) {
	m.receipts = append(m.receipts, receipt)
}

func (m *rotatingLegacyStaticSurfaceCallbacks) BuildTools(string) []map[string]interface{} {
	if len(m.rendered) == 0 {
		return nil
	}
	index := m.calls
	m.calls++
	if index >= len(m.rendered) {
		index = len(m.rendered) - 1
	}
	return m.rendered[index]
}

func (m *rotatingReceiptSurfaceCallbacks) OnToolSurfaceReceipt(receipt ToolSurfaceReceipt) {
	m.receipts = append(m.receipts, receipt)
}

type deliveryObserverCallbacks struct {
	mockCallbacks
	containment bool
	starts      []ToolCallExecutionContext
	finishes    []ToolSurfaceDeliveryState
}

type responseBindingCallbacks struct {
	mockCallbacks
	boundResponseIDs []string
}

type boundChannelCallbacks struct {
	mockCallbacks
	channels            []*testToolSurfaceRequestChannel
	renderContexts      []ToolCallExecutionContext
	binderContexts      []ToolCallExecutionContext
	dispositions        []ToolSurfaceDisposition
	dispositionContexts []ToolCallExecutionContext
	executionContext    ToolCallExecutionContext
	receipts            []ToolSurfaceReceipt
	events              []ToolSurfaceEvent
}

type auditBoundChannelCallbacks struct {
	*boundChannelCallbacks
	evidence ToolSurfacePlanEvidence
}

// Bound-channel fixtures model correlation-bound dynamic surfaces, so their
// default evidence is available. Individual tests override this explicitly to
// prove missing/unavailable evidence fails before transport handoff.
func (*boundChannelCallbacks) ToolSurfaceAuditEvidence(ToolCallExecutionContext) ToolSurfacePlanEvidence {
	return ToolSurfacePlanEvidence{Available: true, PlanID: "bound-test-plan", PlanSnapshotDigest: "bound-test-snapshot"}
}

func (m *boundChannelCallbacks) OnToolSurfaceReceipt(receipt ToolSurfaceReceipt) {
	m.receipts = append(m.receipts, receipt)
}

func (m *boundChannelCallbacks) OnToolSurfaceEvent(event ToolSurfaceEvent) {
	m.events = append(m.events, event)
}

func (m *auditBoundChannelCallbacks) ToolSurfaceAuditEvidence(ToolCallExecutionContext) ToolSurfacePlanEvidence {
	return m.evidence
}

type missingEpochBoundChannelCallbacks struct{ *boundChannelCallbacks }

func (*missingEpochBoundChannelCallbacks) BeginToolSurfaceEpoch(int) string { return "" }

type missingRendererBoundChannelCallbacks struct {
	mockCallbacks
	channel      *testToolSurfaceRequestChannel
	dispositions []ToolSurfaceDisposition
}

func (*missingRendererBoundChannelCallbacks) BeginToolSurfaceEpoch(int) string {
	return "missing-renderer-epoch"
}
func (m *missingRendererBoundChannelCallbacks) ReserveToolSurfaceRequestChannel(context.Context, corelib.MaclawLLMConfig) (ToolSurfaceRequestChannel, error) {
	return m.channel, nil
}
func (m *missingRendererBoundChannelCallbacks) OnToolSurfaceDisposition(_ ToolCallExecutionContext, disposition ToolSurfaceDisposition) {
	m.dispositions = append(m.dispositions, disposition)
}

type invalidCorrelationBoundChannelCallbacks struct{ *boundChannelCallbacks }

func (m *invalidCorrelationBoundChannelCallbacks) ReserveToolSurfaceRequestChannel(context.Context, corelib.MaclawLLMConfig) (ToolSurfaceRequestChannel, error) {
	if len(m.channels) == 0 {
		return nil, fmt.Errorf("unexpected request channel reservation")
	}
	channel := m.channels[0]
	m.channels = m.channels[1:]
	return channel, nil
}

type unavailableAuditBoundChannelCallbacks struct{ *boundChannelCallbacks }

func (*unavailableAuditBoundChannelCallbacks) ToolSurfaceAuditEvidence(ToolCallExecutionContext) ToolSurfacePlanEvidence {
	return ToolSurfacePlanEvidence{}
}

type noAuditProviderBoundChannelCallbacks struct {
	mockCallbacks
	channel      *testToolSurfaceRequestChannel
	dispositions []ToolSurfaceDisposition
}

func (*noAuditProviderBoundChannelCallbacks) BeginToolSurfaceEpoch(int) string {
	return "no-audit-provider-epoch"
}
func (m *noAuditProviderBoundChannelCallbacks) ReserveToolSurfaceRequestChannel(context.Context, corelib.MaclawLLMConfig) (ToolSurfaceRequestChannel, error) {
	return m.channel, nil
}
func (m *noAuditProviderBoundChannelCallbacks) BuildToolsForBoundModelRequest(_ string, _ int, _ ToolCallExecutionContext) []map[string]interface{} {
	return m.tools
}
func (*noAuditProviderBoundChannelCallbacks) BindToolSurfaceResponse(ToolCallExecutionContext) error {
	return nil
}
func (m *noAuditProviderBoundChannelCallbacks) OnToolSurfaceDisposition(_ ToolCallExecutionContext, disposition ToolSurfaceDisposition) {
	m.dispositions = append(m.dispositions, disposition)
}

type noAuditEvidenceChannel struct {
	execution ToolCallExecutionContext
	response  *llm.Response
	sends     int
	closed    []error
}

func (c *noAuditEvidenceChannel) ExecutionContext() ToolCallExecutionContext { return c.execution }
func (c *noAuditEvidenceChannel) Do(_ context.Context, _ []interface{}, _ []map[string]interface{}, _ llm.TokenCallback, _ bool) (*llm.Response, error) {
	c.sends++
	return c.response, nil
}
func (c *noAuditEvidenceChannel) DoVerified(ctx context.Context, conversation []interface{}, tools []map[string]interface{}, onToken llm.TokenCallback, stream bool) (VerifiedToolSurfaceDispatch, error) {
	response, err := c.Do(ctx, conversation, tools, onToken, stream)
	receipt, receiptErr := VerifyToolSurfaceWirePayloadWithInvocationPolicy(tools, tools, DefaultToolSurfaceInvocationPolicy(ToolSurfaceEnvelopeOpenAIChat))
	if receiptErr != nil {
		return VerifiedToolSurfaceDispatch{Receipt: receipt}, receiptErr
	}
	receipt.Handoff = ToolSurfaceHandoffStarted
	return VerifiedToolSurfaceDispatch{Response: response, Receipt: receipt}, err
}
func (c *noAuditEvidenceChannel) Close(cause error) { c.closed = append(c.closed, cause) }

type testToolSurfaceRequestChannel struct {
	execution                ToolCallExecutionContext
	response                 *llm.Response
	err                      error
	forceStartedNilResponse  bool
	returnEmptyReceipt       bool
	requiresPublicationProof bool
	sends                    int
	closed                   []error
	mutateTools              func([]map[string]interface{})
	mutateReceipt            func(*ToolSurfaceReceipt)
	auditEvidence            ToolSurfacePlanEvidence
	auditSet                 bool
	invocationPolicy         ToolSurfaceInvocationPolicy
	invocationPolicySet      bool
}

func (c *testToolSurfaceRequestChannel) ExecutionContext() ToolCallExecutionContext {
	return c.execution
}
func (c *testToolSurfaceRequestChannel) RequiresPublishedBoundToolSurface() bool {
	return c != nil && c.requiresPublicationProof
}
func (c *testToolSurfaceRequestChannel) Do(_ context.Context, _ []interface{}, tools []map[string]interface{}, _ llm.TokenCallback, _ bool) (*llm.Response, error) {
	c.sends++
	if c.mutateTools != nil {
		c.mutateTools(tools)
	}
	return c.response, c.err
}
func (c *testToolSurfaceRequestChannel) DoVerified(ctx context.Context, conversation []interface{}, tools []map[string]interface{}, onToken llm.TokenCallback, stream bool) (VerifiedToolSurfaceDispatch, error) {
	response, err := c.Do(ctx, conversation, tools, onToken, stream)
	if c.returnEmptyReceipt {
		return VerifiedToolSurfaceDispatch{Response: response}, err
	}
	policy := c.invocationPolicy
	if !c.invocationPolicySet {
		return VerifiedToolSurfaceDispatch{}, fmt.Errorf("surface_integrity_failure: test channel invocation policy was not set")
	}
	receipt, receiptErr := VerifyToolSurfaceWirePayloadWithAuditEvidence(tools, tools, policy, c.auditEvidence)
	if c.mutateReceipt != nil {
		c.mutateReceipt(&receipt)
	}
	if receiptErr != nil {
		return VerifiedToolSurfaceDispatch{Receipt: receipt}, receiptErr
	}
	if err != nil {
		receipt.Handoff = ToolSurfaceHandoffAmbiguous
		return VerifiedToolSurfaceDispatch{Response: response, Receipt: receipt}, err
	}
	if c.forceStartedNilResponse {
		receipt.Handoff = ToolSurfaceHandoffStarted
		return VerifiedToolSurfaceDispatch{Receipt: receipt}, nil
	}
	receipt.Handoff = ToolSurfaceHandoffStarted
	return VerifiedToolSurfaceDispatch{Response: response, Receipt: receipt}, nil
}
func (c *testToolSurfaceRequestChannel) SetToolSurfaceDispatchPreparation(preparation ToolSurfaceDispatchPreparation) error {
	evidence, err := NormalizeToolSurfacePlanEvidence(preparation.AuditEvidence)
	if err != nil {
		return err
	}
	policy, err := normalizeToolSurfaceInvocationPolicy(preparation.InvocationPolicy)
	if err != nil {
		return err
	}
	if c.auditSet && !toolSurfacePlanEvidenceEqualForTest(c.auditEvidence, evidence) {
		return fmt.Errorf("test channel dispatch preparation changed")
	}
	if c.invocationPolicySet && c.invocationPolicy != policy {
		return fmt.Errorf("test channel dispatch preparation changed")
	}
	c.auditEvidence, c.auditSet = evidence, true
	c.invocationPolicy, c.invocationPolicySet = policy, true
	return nil
}

func toolSurfacePlanEvidenceEqualForTest(left, right ToolSurfacePlanEvidence) bool {
	left, leftErr := NormalizeToolSurfacePlanEvidence(left)
	right, rightErr := NormalizeToolSurfacePlanEvidence(right)
	if leftErr != nil || rightErr != nil || left.Available != right.Available || left.PlanID != right.PlanID || left.PlanSnapshotDigest != right.PlanSnapshotDigest || left.CatalogGeneration != right.CatalogGeneration || len(left.Omitted) != len(right.Omitted) {
		return false
	}
	for index := range left.Omitted {
		if left.Omitted[index] != right.Omitted[index] {
			return false
		}
	}
	return true
}

func TestRunLoopBoundRequestChannelRejectsReceiptMismatchBeforeBinder(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-receipt-mismatch"},
		response:  &llm.Response{ResponseID: "response-should-not-bind", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "should not bind"}, FinishReason: "stop"}}},
		mutateReceipt: func(receipt *ToolSurfaceReceipt) {
			receipt.WirePayloadHash = "forged-wire-digest"
		},
	}
	cb := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}

	result := RunLoop(cb, "test", nil, nil)
	if !strings.Contains(result.Error, "surface_integrity_failure") {
		t.Fatalf("result=%+v", result)
	}
	if len(cb.binderContexts) != 0 {
		t.Fatalf("binder received a response without a matching receipt: %#v", cb.binderContexts)
	}
	if !slices.Equal(cb.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("dispositions=%#v", cb.dispositions)
	}
	if channel.sends != 1 || len(channel.closed) != 1 {
		t.Fatalf("channel lifecycle=%#v", channel)
	}
}

func TestRunLoopBoundRequestChannelSynthesizesFailureReceiptWhenDispatchOmitsIt(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution:          ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-empty-dispatch-receipt"},
		response:           &llm.Response{ResponseID: "response-should-not-bind", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "should not bind"}, FinishReason: "stop"}}},
		returnEmptyReceipt: true,
	}
	cb := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}

	result := RunLoop(cb, "test", nil, nil)
	if !strings.Contains(result.Error, "surface_integrity_failure") {
		t.Fatalf("result=%+v", result)
	}
	if len(cb.binderContexts) != 0 || channel.sends != 1 || len(channel.closed) != 1 {
		t.Fatalf("binder/channel=%#v/%#v", cb.binderContexts, channel)
	}
	if !slices.Equal(cb.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("dispositions=%#v", cb.dispositions)
	}
	if len(cb.receipts) != 1 || cb.receipts[0].Verified || cb.receipts[0].Handoff != ToolSurfaceHandoffAmbiguous || cb.receipts[0].PayloadDigest != "" || !strings.Contains(cb.receipts[0].Failure, "returned no receipt") {
		t.Fatalf("receipt=%#v", cb.receipts)
	}
}

func TestRunLoopBoundRequestChannelRejectsStartedDispatchWithoutResponseBeforeBinder(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution:               ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-started-nil-response"},
		forceStartedNilResponse: true,
	}
	cb := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}

	result := RunLoop(cb, "test", nil, nil)
	if !strings.Contains(result.Error, "surface_integrity_failure") || !strings.Contains(result.Error, "without response or error") {
		t.Fatalf("result=%+v", result)
	}
	if len(cb.binderContexts) != 0 || channel.sends != 1 || len(channel.closed) != 1 || !slices.Equal(cb.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("binder/channel/dispositions=%#v/%#v/%#v", cb.binderContexts, channel, cb.dispositions)
	}
}

func TestRequireLLMDispatchResponseRejectsNilResponse(t *testing.T) {
	if err := requireLLMDispatchResponse(nil); err == nil || !strings.Contains(err.Error(), "surface_integrity_failure") {
		t.Fatalf("nil response error=%v", err)
	}
	if err := requireLLMDispatchResponse(&llm.Response{}); err != nil {
		t.Fatalf("response rejected: %v", err)
	}
}

func TestRunLoopBoundRequestChannelRejectsForgedAuditDigestBeforeBinder(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-audit-mismatch"},
		response:  &llm.Response{ResponseID: "response-should-not-bind", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "should not bind"}, FinishReason: "stop"}}},
		mutateReceipt: func(receipt *ToolSurfaceReceipt) {
			receipt.AuditDigest = "forged-audit-digest"
		},
	}
	base := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}
	cb := &auditBoundChannelCallbacks{boundChannelCallbacks: base, evidence: ToolSurfacePlanEvidence{
		Available: true, PlanID: "plan-audit", PlanSnapshotDigest: "snapshot-audit", CatalogGeneration: 1,
		Omitted: []ToolSurfaceOmission{{NeedID: "optional", ReasonCode: "budget_exhausted"}},
	}}

	result := RunLoop(cb, "test", nil, nil)
	if !strings.Contains(result.Error, "surface_integrity_failure") {
		t.Fatalf("result=%+v", result)
	}
	if len(base.binderContexts) != 0 || !slices.Equal(base.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) || channel.sends != 1 {
		t.Fatalf("binder/disposition/channel=%#v/%#v/%#v", base.binderContexts, base.dispositions, channel)
	}
}

type unpublishedBoundChannelCallbacks struct {
	*boundChannelCallbacks
	failure string
}

func (m *unpublishedBoundChannelCallbacks) RenderPublishedBoundToolSurface(_ string, _ int, execution ToolCallExecutionContext) BoundToolSurfaceRender {
	m.renderContexts = append(m.renderContexts, execution)
	return BoundToolSurfaceRender{Failure: m.failure}
}

func TestRunLoopBoundRequestChannelFailsClosedWhenRendererCannotPublishSurface(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-empty-bound-render"},
		response:  &llm.Response{ResponseID: "must-not-bind"},
	}
	base := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, channels: []*testToolSurfaceRequestChannel{channel}}
	cb := &unpublishedBoundChannelCallbacks{boundChannelCallbacks: base, failure: "durable surface publication failed"}

	result := RunLoop(cb, "test", nil, nil)
	if !strings.Contains(result.Error, "durable surface publication failed") {
		t.Fatalf("result=%+v", result)
	}
	if channel.sends != 0 || len(base.binderContexts) != 0 || len(base.renderContexts) != 1 {
		t.Fatalf("unpublished bound surface dispatched or bound: channel=%#v binder=%#v renderer=%#v", channel, base.binderContexts, base.renderContexts)
	}
	if len(base.receipts) != 1 || base.receipts[0].Verified || base.receipts[0].Handoff != ToolSurfaceHandoffNotStarted || !strings.Contains(base.receipts[0].Failure, "publication failed") {
		t.Fatalf("receipts=%#v", base.receipts)
	}
	if len(channel.closed) != 1 || !slices.Equal(base.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("channel/dispositions=%#v/%#v", channel, base.dispositions)
	}
}

func TestRunLoopBoundRequestChannelRequiresPublishedSurfaceProofWhenReservationDemandsIt(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution:                ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-required-publication-proof"},
		response:                 &llm.Response{ResponseID: "must-not-bind"},
		requiresPublicationProof: true,
	}
	base := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}

	result := RunLoop(base, "test", nil, nil)
	if !strings.Contains(result.Error, "requires published surface proof") {
		t.Fatalf("result=%+v", result)
	}
	if channel.sends != 0 || len(base.binderContexts) != 0 || len(base.renderContexts) != 0 {
		t.Fatalf("proof-required reservation sent or rendered legacy surface: channel=%#v binder=%#v renderer=%#v", channel, base.binderContexts, base.renderContexts)
	}
	if len(base.receipts) != 1 || base.receipts[0].Verified || !strings.Contains(base.receipts[0].Failure, "published surface proof") {
		t.Fatalf("receipts=%#v", base.receipts)
	}
	if len(channel.closed) != 1 || !slices.Equal(base.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("channel/dispositions=%#v/%#v", channel, base.dispositions)
	}
}

func TestRunLoopBoundRequestChannelFailsClosedWhenAuthorizerWouldClipPublishedSurface(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-authorizer-clips-bound-surface"},
		response:  &llm.Response{ResponseID: "must-not-bind"},
	}
	cb := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("opaque_alias_allowed", "allowed", map[string]interface{}{"type": "object"}),
			tooldef.BuildToolDef("opaque_alias_rejected", "rejected", map[string]interface{}{"type": "object"}),
		},
		allowed: map[string]bool{"opaque_alias_allowed": true},
	}, channels: []*testToolSurfaceRequestChannel{channel}}

	result := RunLoop(cb, "test", nil, nil)
	if !strings.Contains(result.Error, "bound tool surface definition is rejected") {
		t.Fatalf("result=%+v", result)
	}
	if channel.sends != 0 || len(cb.binderContexts) != 0 || len(cb.renderContexts) != 1 {
		t.Fatalf("bound surface was clipped or bound: channel=%#v binder=%#v renderer=%#v", channel, cb.binderContexts, cb.renderContexts)
	}
	if len(cb.receipts) != 1 || cb.receipts[0].Verified || cb.receipts[0].Handoff != ToolSurfaceHandoffNotStarted || !strings.Contains(cb.receipts[0].Failure, "authorizer") {
		t.Fatalf("receipts=%#v", cb.receipts)
	}
	if len(channel.closed) != 1 || !slices.Equal(cb.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("channel/dispositions=%#v/%#v", channel, cb.dispositions)
	}
}

func TestRunLoopBoundRequestChannelFailsClosedWhenAuditProviderCannotSetEvidence(t *testing.T) {
	channel := &noAuditEvidenceChannel{execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-no-audit-setter"}, response: &llm.Response{ResponseID: "must-not-send"}}
	base := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})},
	}}
	// The channel slice uses the embedded test seam for reservation, but its
	// wrapper deliberately hides SetToolSurfaceAuditEvidence at the interface
	// boundary below.
	base.channels = nil
	cb := &auditBoundChannelCallbacks{boundChannelCallbacks: base, evidence: ToolSurfacePlanEvidence{Available: true, PlanID: "plan", PlanSnapshotDigest: "snapshot"}}
	// A bespoke provider avoids mutating the normal test channel's interface.
	provider := &auditNoSetterCallbacks{auditBoundChannelCallbacks: cb, channel: channel}
	result := RunLoop(provider, "test", nil, nil)
	if !strings.Contains(result.Error, "surface_integrity_failure") || channel.sends != 0 || len(base.binderContexts) != 0 || !slices.Equal(base.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("result=%+v channel=%#v binder=%#v dispositions=%#v", result, channel, base.binderContexts, base.dispositions)
	}
	manifestEvents, integrityEvents, terminalEvents := 0, 0, 0
	var manifest, terminal ToolSurfaceEvent
	for _, event := range base.events {
		switch event.Kind {
		case ToolSurfaceEventManifestCreated:
			manifestEvents++
			manifest = event
		case ToolSurfaceEventIntegrityFailure:
			integrityEvents++
		case ToolSurfaceEventTerminalReason:
			terminalEvents++
			terminal = event
		}
	}
	if manifestEvents != 1 || integrityEvents != 1 || terminalEvents != 1 {
		t.Fatalf("pre-dispatch lifecycle events=%+v", base.events)
	}
	if terminal.TerminalReason != ToolSurfaceIntegrityFailure || terminal.PayloadDigest != manifest.PayloadDigest || terminal.AuditDigest != manifest.AuditDigest || terminal.ExpectedToolCount != manifest.ExpectedToolCount || terminal.ReplacementMode != manifest.ReplacementMode {
		t.Fatalf("terminal must stay anchored to the emitted manifest: manifest=%+v terminal=%+v", manifest, terminal)
	}
}

func TestRunLoopBoundRequestChannelDisposesMissingEpochBeforeRender(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-missing-epoch"},
	}
	base := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, channels: []*testToolSurfaceRequestChannel{channel}}
	cb := &missingEpochBoundChannelCallbacks{boundChannelCallbacks: base}

	result := RunLoop(cb, "test", nil, nil)
	if result.Error != "bound tool surface epoch is required" {
		t.Fatalf("result=%+v", result)
	}
	if channel.sends != 0 || len(channel.closed) != 1 || !slices.Equal(base.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("channel/dispositions=%#v/%#v", channel, base.dispositions)
	}
	if len(base.receipts) != 1 || base.receipts[0].Verified || base.receipts[0].Handoff != ToolSurfaceHandoffNotStarted || !strings.Contains(base.receipts[0].Failure, "epoch is required") {
		t.Fatalf("receipts=%#v", base.receipts)
	}
	var terminal ToolSurfaceEvent
	for _, event := range base.events {
		if event.Kind == ToolSurfaceEventTerminalReason {
			terminal = event
		}
	}
	if terminal.TerminalReason != ToolSurfaceIntegrityFailure || terminal.PayloadDigest != "" || terminal.AuditDigest != "" || terminal.FailureKind != ToolSurfaceFailureIntegrity {
		t.Fatalf("pre-manifest terminal must not borrow a surface digest: %+v", terminal)
	}
}

func TestRunLoopBoundRequestChannelDisposesMissingCorrelationBeforeRender(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{execution: ToolCallExecutionContext{Protocol: "reviewed-protocol"}}
	base := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, channels: []*testToolSurfaceRequestChannel{channel}}
	cb := &invalidCorrelationBoundChannelCallbacks{boundChannelCallbacks: base}

	result := RunLoop(cb, "test", nil, nil)
	if result.Error != "tool surface channel correlation is required" {
		t.Fatalf("result=%+v", result)
	}
	if channel.sends != 0 || len(channel.closed) != 1 || !slices.Equal(base.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("channel/dispositions=%#v/%#v", channel, base.dispositions)
	}
}

func TestRunLoopBoundRequestChannelDisposesMissingRendererBeforeSend(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-missing-renderer"},
	}
	cb := &missingRendererBoundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, channel: channel}

	result := RunLoop(cb, "test", nil, nil)
	if result.Error != "bound tool surface renderer is required" {
		t.Fatalf("result=%+v", result)
	}
	if channel.sends != 0 || len(channel.closed) != 1 || !slices.Equal(cb.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("channel/dispositions=%#v/%#v", channel, cb.dispositions)
	}
}

func TestRunLoopBoundRequestChannelFailsClosedWithoutAuditEvidenceProvider(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-no-audit-provider"},
	}
	cb := &noAuditProviderBoundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})},
	}, channel: channel}

	result := RunLoop(cb, "test", nil, nil)
	if !strings.Contains(result.Error, "lacks audit evidence provider") {
		t.Fatalf("result=%+v", result)
	}
	if channel.sends != 0 || len(channel.closed) != 1 || !slices.Equal(cb.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("channel/dispositions=%#v/%#v", channel, cb.dispositions)
	}
}

func TestRunLoopBoundRequestChannelFailsClosedWithUnavailableAuditEvidence(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-unavailable-audit"},
	}
	base := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}
	cb := &unavailableAuditBoundChannelCallbacks{boundChannelCallbacks: base}

	result := RunLoop(cb, "test", nil, nil)
	if !strings.Contains(result.Error, "has unavailable audit evidence") {
		t.Fatalf("result=%+v", result)
	}
	if channel.sends != 0 || len(channel.closed) != 1 || !slices.Equal(base.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("channel/dispositions=%#v/%#v", channel, base.dispositions)
	}
	if len(base.receipts) != 1 || base.receipts[0].Verified || base.receipts[0].Handoff != ToolSurfaceHandoffNotStarted || !strings.Contains(base.receipts[0].Failure, "unavailable audit evidence") {
		t.Fatalf("receipts=%#v", base.receipts)
	}
}

type auditNoSetterCallbacks struct {
	*auditBoundChannelCallbacks
	channel *noAuditEvidenceChannel
}

func (m *auditNoSetterCallbacks) ReserveToolSurfaceRequestChannel(context.Context, corelib.MaclawLLMConfig) (ToolSurfaceRequestChannel, error) {
	return m.channel, nil
}
func (c *testToolSurfaceRequestChannel) Close(cause error) { c.closed = append(c.closed, cause) }

func (m *boundChannelCallbacks) BeginToolSurfaceEpoch(iteration int) string {
	return fmt.Sprintf("bound-surface-%d", iteration)
}

func (m *boundChannelCallbacks) ReserveToolSurfaceRequestChannel(context.Context, corelib.MaclawLLMConfig) (ToolSurfaceRequestChannel, error) {
	if len(m.channels) == 0 {
		return nil, fmt.Errorf("unexpected request channel reservation")
	}
	channel := m.channels[0]
	m.channels = m.channels[1:]
	return channel, nil
}

func (m *boundChannelCallbacks) BuildToolsForBoundModelRequest(_ string, _ int, execution ToolCallExecutionContext) []map[string]interface{} {
	m.renderContexts = append(m.renderContexts, execution)
	return m.tools
}

func (m *boundChannelCallbacks) BindToolSurfaceResponse(execution ToolCallExecutionContext) error {
	m.binderContexts = append(m.binderContexts, execution)
	return nil
}

func (m *boundChannelCallbacks) OnToolSurfaceDisposition(execution ToolCallExecutionContext, disposition ToolSurfaceDisposition) {
	m.dispositionContexts = append(m.dispositionContexts, execution)
	m.dispositions = append(m.dispositions, disposition)
}

func (m *boundChannelCallbacks) ExecuteToolCallWithContext(name, args, _ string, execution ToolCallExecutionContext) ToolExecutionResult {
	m.executionContext = execution
	return ToolExecutionResult{Result: m.ExecuteTool(name, args), Outcome: ToolExecutionOutcomeOK}
}

func (m *responseBindingCallbacks) BindToolSurfaceResponse(execution ToolCallExecutionContext) error {
	m.boundResponseIDs = append(m.boundResponseIDs, execution.ResponseID)
	return nil
}

func TestRunLoopBoundRequestChannelUsesOneTransportReservationForRenderBindAndDispatch(t *testing.T) {
	first := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-a"},
		response:  &llm.Response{ResponseID: "response-a", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "call-a", Type: "function", Function: llm.ToolCallFunction{Name: "opaque_alias", Arguments: `{}`}}}}, FinishReason: "tool_calls"}}},
	}
	second := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-b"},
		response:  &llm.Response{ResponseID: "response-b", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}}},
	}
	cb := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 2, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})}, toolResult: "ok",
	}, channels: []*testToolSurfaceRequestChannel{first, second}}

	result := RunLoop(cb, "test", nil, nil)
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if first.sends != 1 || second.sends != 1 || len(first.closed) != 1 || len(second.closed) != 1 {
		t.Fatalf("channel lifecycle first=%#v second=%#v", first, second)
	}
	if len(cb.renderContexts) != 2 || len(cb.binderContexts) != 2 {
		t.Fatalf("render=%#v binder=%#v", cb.renderContexts, cb.binderContexts)
	}
	if got := cb.renderContexts[0]; got.Protocol != "reviewed-protocol" || got.ConnectionID != "connection-a" || got.SurfaceEpoch == "" {
		t.Fatalf("first render context=%+v", got)
	}
	if got := cb.binderContexts[0]; got.ResponseID != "response-a" || got.ConnectionID != "connection-a" || got.SurfaceEpoch != cb.renderContexts[0].SurfaceEpoch {
		t.Fatalf("first binder context=%+v", got)
	}
	if got := cb.executionContext; got.ResponseID != "response-a" || got.ConnectionID != "connection-a" || got.Protocol != "reviewed-protocol" || got.SurfaceEpoch != cb.renderContexts[0].SurfaceEpoch {
		t.Fatalf("tool execution context=%+v", got)
	}
	if cb.renderContexts[1].ConnectionID != "connection-b" || cb.renderContexts[1].SurfaceEpoch == cb.renderContexts[0].SurfaceEpoch {
		t.Fatalf("successor reservation was not isolated: %#v", cb.renderContexts)
	}
	if got := cb.dispositions; !slices.Equal(got, []ToolSurfaceDisposition{ToolSurfaceToolBatchSettled, ToolSurfaceResponseSettled}) {
		t.Fatalf("dispositions=%#v", got)
	}
	if len(cb.dispositionContexts) != 2 || cb.dispositionContexts[0].ResponseID != "response-a" || cb.dispositionContexts[1].ResponseID != "response-b" {
		t.Fatalf("disposition contexts=%#v", cb.dispositionContexts)
	}
	manifestEvents, verifiedEvents, terminalEvents := 0, 0, 0
	for _, event := range cb.events {
		switch event.Kind {
		case ToolSurfaceEventManifestCreated:
			manifestEvents++
			if event.AuditDigest == "" || event.PayloadDigest == "" || event.ExpectedToolCount != 1 {
				t.Fatalf("manifest event=%+v", event)
			}
		case ToolSurfaceEventPayloadVerified:
			verifiedEvents++
		case ToolSurfaceEventTerminalReason:
			terminalEvents++
			if event.TerminalReason == "" || event.PayloadDigest == "" || event.AuditDigest == "" || event.ExpectedToolCount != 1 || event.ReplacementMode != "replace" {
				t.Fatalf("terminal event=%+v", event)
			}
		}
	}
	if manifestEvents != 2 || verifiedEvents != 2 || terminalEvents != 2 {
		t.Fatalf("lifecycle events=%+v", cb.events)
	}
}

func TestRunLoopVerifiesStaticSurfaceForEachOutboundRequest(t *testing.T) {
	var wireTools [][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(payload.Tools))
		for _, definition := range payload.Tools {
			names = append(names, tooldef.Name(definition))
		}
		wireTools = append(wireTools, names)
		if len(wireTools) == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-1","type":"function","function":{"name":"read_file","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &receiptObservingCallbacks{mockCallbacks: mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test"},
		maxIter:    2,
		sysPrompt:  "sys",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("read_file", "read", map[string]interface{}{"type": "object"}), tooldef.BuildToolDef("search", "search", map[string]interface{}{"type": "object"})},
		toolResult: "result",
	}}
	result := RunLoop(cb, "inspect", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if len(wireTools) != 2 || !slices.Equal(wireTools[0], []string{"read_file", "search"}) || !slices.Equal(wireTools[1], []string{"read_file", "search"}) {
		t.Fatalf("wire tool surfaces=%#v", wireTools)
	}
	if len(cb.receipts) != 2 {
		t.Fatalf("receipts=%+v", cb.receipts)
	}
	for index, receipt := range cb.receipts {
		if !receipt.Verified || receipt.ExpectedToolCount != 2 || receipt.WireToolCount != 2 || receipt.PayloadDigest == "" || receipt.PayloadDigest != receipt.WirePayloadHash {
			t.Fatalf("receipt[%d]=%+v", index, receipt)
		}
	}
	manifestEvents, verifiedEvents := 0, 0
	for _, event := range cb.events {
		if event.Kind == ToolSurfaceEventManifestCreated {
			manifestEvents++
			if event.PayloadDigest == "" || event.ExpectedToolCount != 2 || event.ReplacementMode != "replace" {
				t.Fatalf("manifest event=%+v", event)
			}
		}
		if event.Kind == ToolSurfaceEventPayloadVerified {
			verifiedEvents++
			if event.PayloadDigest == "" || event.WireToolCount != 2 || event.FailureKind != "" {
				t.Fatalf("verified event=%+v", event)
			}
		}
	}
	if manifestEvents != 2 || verifiedEvents != 2 {
		t.Fatalf("lifecycle events=%+v", cb.events)
	}
	terminalEvents := 0
	for _, event := range cb.events {
		if event.Kind == ToolSurfaceEventTerminalReason {
			terminalEvents++
			if event.TerminalReason == "" {
				t.Fatalf("terminal event=%+v", event)
			}
		}
	}
	if terminalEvents != 2 {
		t.Fatalf("terminal events=%+v", cb.events)
	}
}

func TestRunLoopRebuildsLegacyStaticSurfaceForEachOutboundRequest(t *testing.T) {
	var wireTools [][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(payload.Tools))
		for _, definition := range payload.Tools {
			names = append(names, tooldef.Name(definition))
		}
		wireTools = append(wireTools, names)
		if len(wireTools) == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-legacy-static","type":"function","function":{"name":"round_one","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &rotatingLegacyStaticSurfaceCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 2, sysPrompt: "sys", toolResult: "ok",
		},
		rendered: [][]map[string]interface{}{
			{tooldef.BuildToolDef("round_one", "first outbound request", map[string]interface{}{"type": "object"})},
			{tooldef.BuildToolDef("round_two", "second outbound request", map[string]interface{}{"type": "object"})},
		},
	}
	result := RunLoop(cb, "inspect", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if len(wireTools) != 2 || !slices.Equal(wireTools[0], []string{"round_one"}) || !slices.Equal(wireTools[1], []string{"round_two"}) {
		t.Fatalf("legacy static requests reused stale surface: got=%v", wireTools)
	}
	if cb.calls != 2 {
		t.Fatalf("legacy static surface was not rebuilt at each request boundary: calls=%d", cb.calls)
	}
}

func TestRunLoopProjectsHostOwnedInvocationPolicyToChatWireAndReceipt(t *testing.T) {
	var wire map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	parallel := false
	cb := &invocationPolicyCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
			tools: []map[string]interface{}{tooldef.BuildToolDef("only_tool", "test", map[string]interface{}{"type": "object"})},
		},
		policy: ToolSurfaceInvocationPolicy{
			Envelope:          ToolSurfaceEnvelopeOpenAIChat,
			ToolChoice:        ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceSpecific, Name: "only_tool"},
			ParallelToolCalls: ToolSurfaceOptionalBool{Present: true, Value: parallel},
		},
	}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	choice, _ := wire["tool_choice"].(map[string]interface{})
	function, _ := choice["function"].(map[string]interface{})
	if choice["type"] != "function" || function["name"] != "only_tool" || wire["parallel_tool_calls"] != false {
		t.Fatalf("wire invocation policy=%#v", wire)
	}
}

func TestRunLoopFallbackReprojectsSuccessorChatInvocationPolicy(t *testing.T) {
	var wires []map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var wire map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
			t.Fatal(err)
		}
		wires = append(wires, wire)
		if len(wires) == 1 {
			http.Error(w, "streaming format unsupported", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	cb := &rotatingInvocationPolicyCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
			tools: []map[string]interface{}{tooldef.BuildToolDef("only_tool", "test", map[string]interface{}{"type": "object"})},
		},
		policies: []ToolSurfaceInvocationPolicy{
			{Envelope: ToolSurfaceEnvelopeOpenAIChat, ToolChoice: ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceAuto}, ParallelToolCalls: ToolSurfaceOptionalBool{Present: true, Value: true}},
			{Envelope: ToolSurfaceEnvelopeOpenAIChat, ToolChoice: ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceSpecific, Name: "only_tool"}, ParallelToolCalls: ToolSurfaceOptionalBool{Present: true, Value: false}},
		},
	}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" || len(wires) != 2 {
		t.Fatalf("result=%+v wires=%#v", result, wires)
	}
	firstChoice, _ := wires[0]["tool_choice"].(string)
	if firstChoice != "auto" || wires[0]["parallel_tool_calls"] != true {
		t.Fatalf("predecessor wire policy=%#v", wires[0])
	}
	secondChoice, _ := wires[1]["tool_choice"].(map[string]interface{})
	secondFunction, _ := secondChoice["function"].(map[string]interface{})
	if secondChoice["type"] != "function" || secondFunction["name"] != "only_tool" || wires[1]["parallel_tool_calls"] != false {
		t.Fatalf("fallback did not use successor policy: %#v", wires[1])
	}
}

func TestRunLoopFallbackReprojectsSuccessorResponsesInvocationPolicy(t *testing.T) {
	var wires []map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var wire map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
			t.Fatal(err)
		}
		wires = append(wires, wire)
		if len(wires) == 1 {
			http.Error(w, "streaming format unsupported", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"id":"resp-successor-policy","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}]}`)
	}))
	defer server.Close()
	cb := &rotatingInvocationPolicyCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test", WireAPI: "responses"}, maxIter: 1, sysPrompt: "sys",
			tools: []map[string]interface{}{tooldef.BuildToolDef("only_tool", "test", map[string]interface{}{"type": "object"})},
		},
		policies: []ToolSurfaceInvocationPolicy{
			{Envelope: ToolSurfaceEnvelopeResponses, ToolChoice: ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceAuto}, ParallelToolCalls: ToolSurfaceOptionalBool{Present: true, Value: true}},
			{Envelope: ToolSurfaceEnvelopeResponses, ToolChoice: ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceSpecific, Name: "only_tool"}, ParallelToolCalls: ToolSurfaceOptionalBool{Present: true, Value: false}},
		},
	}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" || len(wires) != 2 {
		t.Fatalf("result=%+v wires=%#v", result, wires)
	}
	if firstChoice, _ := wires[0]["tool_choice"].(string); firstChoice != "auto" || wires[0]["parallel_tool_calls"] != true {
		t.Fatalf("predecessor wire policy=%#v", wires[0])
	}
	secondChoice, _ := wires[1]["tool_choice"].(map[string]interface{})
	if secondChoice["type"] != "function" || secondChoice["name"] != "only_tool" || wires[1]["parallel_tool_calls"] != false {
		t.Fatalf("fallback did not use successor policy: %#v", wires[1])
	}
}

func TestRunLoopFallbackSuccessorPolicyFailureHasOwnIntegrityTerminal(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "streaming format unsupported", http.StatusBadRequest)
	}))
	defer server.Close()
	cb := &rotatingInvocationPolicyCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
			tools: []map[string]interface{}{tooldef.BuildToolDef("only_tool", "test", map[string]interface{}{"type": "object"})},
		},
		policies: []ToolSurfaceInvocationPolicy{
			{Envelope: ToolSurfaceEnvelopeOpenAIChat, ToolChoice: ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceAuto}},
			{Envelope: ToolSurfaceEnvelopeResponses, ToolChoice: ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceAuto}},
		},
	}
	var events []ToolSurfaceEvent
	observing := &fallbackPolicyFailureCallbacks{rotatingInvocationPolicyCallbacks: cb, events: &events}
	result := RunLoop(observing, "test", nil, server.Client())
	if !strings.Contains(result.Error, "surface_integrity_failure") || requests.Load() != 1 {
		t.Fatalf("result=%+v requests=%d", result, requests.Load())
	}
	var terminals []ToolSurfaceEvent
	for _, event := range events {
		if event.Kind == ToolSurfaceEventTerminalReason {
			terminals = append(terminals, event)
		}
	}
	if len(terminals) != 2 {
		t.Fatalf("terminal events=%+v, want predecessor plus failed successor", terminals)
	}
	if predecessor := terminals[0]; predecessor.TerminalReason != ToolSurfaceTransportFailure || predecessor.PayloadDigest == "" {
		t.Fatalf("predecessor terminal=%+v", predecessor)
	}
	if successor := terminals[1]; successor.TerminalReason != ToolSurfaceIntegrityFailure || successor.PayloadDigest != "" || successor.AuditDigest != "" || successor.ExpectedToolCount != 0 || successor.ReplacementMode != "" || successor.FailureKind != ToolSurfaceFailureIntegrity {
		t.Fatalf("failed successor terminal=%+v", successor)
	}
}

func TestRunLoopFallbackSuccessorLifecycleFailureHasOwnIntegrityTerminal(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "streaming format unsupported", http.StatusBadRequest)
	}))
	defer server.Close()
	cb := &fallbackLifecycleFailureCallbacks{mockCallbacks: &mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if !strings.Contains(result.Error, "surface_integrity_failure") || requests.Load() != 1 || cb.calls != 2 {
		t.Fatalf("result=%+v requests=%d renders=%d", result, requests.Load(), cb.calls)
	}
	var terminals []ToolSurfaceEvent
	for _, event := range cb.events {
		if event.Kind == ToolSurfaceEventTerminalReason {
			terminals = append(terminals, event)
		}
	}
	if len(terminals) != 2 {
		t.Fatalf("terminal events=%+v, want predecessor plus failed successor", terminals)
	}
	if predecessor := terminals[0]; predecessor.TerminalReason != ToolSurfaceTransportFailure || predecessor.PayloadDigest == "" {
		t.Fatalf("predecessor terminal=%+v", predecessor)
	}
	if successor := terminals[1]; successor.TerminalReason != ToolSurfaceIntegrityFailure || successor.PayloadDigest != "" || successor.AuditDigest != "" || successor.ExpectedToolCount != 0 || successor.ReplacementMode != "" || successor.FailureKind != ToolSurfaceFailureIntegrity {
		t.Fatalf("failed successor terminal=%+v", successor)
	}
}

func TestRunLoopProjectsHostOwnedInvocationPolicyToResponsesWireAndReceipt(t *testing.T) {
	var wire map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, `{"id":"resp-policy","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}]}`)
	}))
	defer server.Close()
	cb := &invocationPolicyCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test", WireAPI: "responses"}, maxIter: 1, sysPrompt: "sys",
			tools: []map[string]interface{}{tooldef.BuildToolDef("only_tool", "test", map[string]interface{}{"type": "object"})},
		},
		policy: ToolSurfaceInvocationPolicy{
			Envelope:          ToolSurfaceEnvelopeResponses,
			ToolChoice:        ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceSpecific, Name: "only_tool"},
			ParallelToolCalls: ToolSurfaceOptionalBool{Present: true, Value: false},
		},
	}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	choice, _ := wire["tool_choice"].(map[string]interface{})
	if choice["type"] != "function" || choice["name"] != "only_tool" || wire["parallel_tool_calls"] != false {
		t.Fatalf("wire invocation policy=%#v", wire)
	}
}

func TestRunLoopRejectsHostInvocationPolicyForAnthropicBeforeSend(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer server.Close()
	cb := &invocationPolicyCallbacks{
		mockCallbacks: mockCallbacks{config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Protocol: "anthropic"}, maxIter: 1, sysPrompt: "sys"},
		policy: ToolSurfaceInvocationPolicy{
			Envelope:   ToolSurfaceEnvelopeAnthropic,
			ToolChoice: ToolSurfaceToolChoice{Mode: ToolSurfaceToolChoiceRequired},
		},
	}
	result := RunLoop(cb, "test", nil, server.Client())
	if !strings.Contains(result.Error, "surface_integrity_failure") || requests.Load() != 0 {
		t.Fatalf("result=%+v requests=%d", result, requests.Load())
	}
}

func TestRunLoopRejectsHostInvocationPolicyForWrongEnvelopeBeforeSend(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer server.Close()
	cb := &receiptObservingCallbacks{mockCallbacks: mockCallbacks{config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys"}}
	policy := &invocationPolicyCallbacks{
		mockCallbacks: cb.mockCallbacks,
		policy:        DefaultToolSurfaceInvocationPolicy(ToolSurfaceEnvelopeResponses),
	}
	observing := &policyEventCallbacks{invocationPolicyCallbacks: policy, events: &cb.events}
	result := RunLoop(observing, "test", nil, server.Client())
	if !strings.Contains(result.Error, "surface_integrity_failure") || !strings.Contains(result.Error, "does not match request envelope") || requests.Load() != 0 {
		t.Fatalf("result=%+v requests=%d", result, requests.Load())
	}
	if len(cb.events) != 2 || cb.events[0].Kind != ToolSurfaceEventIntegrityFailure || cb.events[0].FailureKind != ToolSurfaceFailureIntegrity {
		t.Fatalf("events=%+v, want redacted integrity failure plus terminal", cb.events)
	}
	if terminal := cb.events[1]; terminal.Kind != ToolSurfaceEventTerminalReason || terminal.TerminalReason != ToolSurfaceIntegrityFailure || terminal.FailureKind != ToolSurfaceFailureIntegrity || terminal.PayloadDigest != "" || terminal.AuditDigest != "" || terminal.ExpectedToolCount != 0 || terminal.ReplacementMode != "" {
		t.Fatalf("policy preflight terminal=%+v", terminal)
	}
}

func TestRunLoopReserveFailureClosesUncorrelatedIntegrityLifecycle(t *testing.T) {
	var sends atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		sends.Add(1)
		return nil, fmt.Errorf("unexpected transport send")
	})}
	cb := &reserveFailureCallbacks{mockCallbacks: &mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, client)
	if !strings.Contains(result.Error, "surface_integrity_failure") || !strings.Contains(result.Error, "reservation unavailable") || cb.reserveCalls != 1 || sends.Load() != 0 {
		t.Fatalf("result=%+v reserves=%d sends=%d", result, cb.reserveCalls, sends.Load())
	}
	if len(cb.events) != 2 || cb.events[0].Kind != ToolSurfaceEventIntegrityFailure || cb.events[0].FailureKind != ToolSurfaceFailureIntegrity {
		t.Fatalf("events=%+v, want redacted integrity failure plus terminal", cb.events)
	}
	if terminal := cb.events[1]; terminal.Kind != ToolSurfaceEventTerminalReason || terminal.TerminalReason != ToolSurfaceIntegrityFailure || terminal.FailureKind != ToolSurfaceFailureIntegrity || terminal.PayloadDigest != "" || terminal.AuditDigest != "" || terminal.ExpectedToolCount != 0 || terminal.ReplacementMode != "" {
		t.Fatalf("reserve-failure terminal=%+v", terminal)
	}
}

func TestRunLoopRequestContextFailureClosesUncorrelatedIntegrityLifecycle(t *testing.T) {
	var sends atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		sends.Add(1)
		return nil, fmt.Errorf("unexpected transport send")
	})}
	cb := &contextFailureCallbacks{mockCallbacks: &mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, client)
	if !strings.Contains(result.Error, "surface_integrity_failure") || !strings.Contains(result.Error, "request context unavailable") || cb.contextCalls != 1 || sends.Load() != 0 {
		t.Fatalf("result=%+v contexts=%d sends=%d", result, cb.contextCalls, sends.Load())
	}
	if len(cb.events) != 2 || cb.events[0].Kind != ToolSurfaceEventIntegrityFailure || cb.events[0].FailureKind != ToolSurfaceFailureIntegrity {
		t.Fatalf("events=%+v, want redacted integrity failure plus terminal", cb.events)
	}
	if terminal := cb.events[1]; terminal.Kind != ToolSurfaceEventTerminalReason || terminal.TerminalReason != ToolSurfaceIntegrityFailure || terminal.FailureKind != ToolSurfaceFailureIntegrity || terminal.PayloadDigest != "" || terminal.AuditDigest != "" || terminal.ExpectedToolCount != 0 || terminal.ReplacementMode != "" {
		t.Fatalf("context-failure terminal=%+v", terminal)
	}
}

func TestRunLoopStaticTerminalUsesImmutableManifestAfterObserverMutation(t *testing.T) {
	var transportCalls atomic.Int64
	var wireDescription string
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		transportCalls.Add(1)
		var payload struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			return nil, err
		}
		function, _ := payload.Tools[0]["function"].(map[string]interface{})
		wireDescription, _ = function["description"].(string)
		return nil, fmt.Errorf("simulated post-handoff transport failure")
	})}
	definitions := []map[string]interface{}{tooldef.BuildToolDef("read_file", "original", map[string]interface{}{"type": "object"})}
	cb := &manifestMutatingCallbacks{receiptObservingCallbacks: receiptObservingCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys", tools: definitions,
	}}}

	result := RunLoop(cb, "inspect", nil, client)
	if !strings.Contains(result.Error, "simulated post-handoff transport failure") || transportCalls.Load() != 1 {
		t.Fatalf("result=%+v transport=%d", result, transportCalls.Load())
	}
	if wireDescription != "original" {
		t.Fatalf("wire description=%q, want frozen pre-observer definition", wireDescription)
	}
	if len(cb.receipts) != 1 || !cb.receipts[0].Verified || cb.receipts[0].ExpectedToolCount != 1 || cb.receipts[0].ManifestDigest == "" || cb.receipts[0].Handoff != ToolSurfaceHandoffAmbiguous {
		t.Fatalf("receipt must preserve and send the pre-mutation immutable manifest: %+v", cb.receipts)
	}
	var manifest, terminal ToolSurfaceEvent
	for _, event := range cb.events {
		switch event.Kind {
		case ToolSurfaceEventManifestCreated:
			manifest = event
		case ToolSurfaceEventTerminalReason:
			terminal = event
		}
	}
	if manifest.PayloadDigest == "" || cb.receipts[0].ManifestDigest != manifest.PayloadDigest || terminal.TerminalReason != ToolSurfaceTransportFailure || terminal.PayloadDigest != manifest.PayloadDigest || terminal.AuditDigest != manifest.AuditDigest || terminal.ExpectedToolCount != manifest.ExpectedToolCount || terminal.ReplacementMode != manifest.ReplacementMode {
		t.Fatalf("terminal must retain the original immutable manifest after observer mutation: manifest=%+v terminal=%+v", manifest, terminal)
	}
}

func TestRunLoopStaticUsesFrozenSurfaceBeforeInputBreakdownObserver(t *testing.T) {
	var wireDescription string
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		var payload struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			return nil, err
		}
		function, _ := payload.Tools[0]["function"].(map[string]interface{})
		wireDescription, _ = function["description"].(string)
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`))}, nil
	})}
	rendered := []map[string]interface{}{tooldef.BuildToolDef("read_file", "original", map[string]interface{}{"type": "object"})}
	cb := &breakdownMutatingCallbacks{requestSurfaceBreakdownCallbacks: requestSurfaceBreakdownCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, rendered: rendered}}

	result := RunLoop(cb, "inspect", nil, client)
	if result.Error != "" || result.Text != "done" || !cb.mutated {
		t.Fatalf("result=%+v mutated=%v", result, cb.mutated)
	}
	if wireDescription != "original" {
		t.Fatalf("wire description=%q, want pre-breakdown snapshot", wireDescription)
	}
	if len(cb.breakdown) != 1 || len(cb.events) == 0 {
		t.Fatalf("breakdown/events=%#v/%#v", cb.breakdown, cb.events)
	}
}

func TestRunLoopBoundDispatchUsesFrozenManifestAfterObserverMutation(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-bound-manifest-mutation"},
		response:  &llm.Response{ResponseID: "response-bound-manifest-mutation", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}}},
	}
	base := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "original", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}
	cb := &boundManifestMutatingCallbacks{boundChannelCallbacks: base}

	result := RunLoop(cb, "test", nil, nil)
	if result.Error != "" || result.Text != "done" || channel.sends != 1 {
		t.Fatalf("result=%+v channel=%#v", result, channel)
	}
	if !cb.mutated {
		t.Fatal("test observer did not mutate callback-owned definitions")
	}
	if len(base.binderContexts) != 1 || !slices.Equal(base.dispositions, []ToolSurfaceDisposition{ToolSurfaceResponseSettled}) {
		t.Fatalf("binder/dispositions=%#v/%#v", base.binderContexts, base.dispositions)
	}
	if len(base.receipts) != 1 || !base.receipts[0].Verified {
		t.Fatalf("receipts=%#v", base.receipts)
	}
	var manifest, terminal ToolSurfaceEvent
	for _, event := range base.events {
		switch event.Kind {
		case ToolSurfaceEventManifestCreated:
			manifest = event
		case ToolSurfaceEventTerminalReason:
			terminal = event
		}
	}
	if manifest.PayloadDigest == "" || base.receipts[0].PayloadDigest != manifest.PayloadDigest || terminal.PayloadDigest != manifest.PayloadDigest || terminal.AuditDigest != manifest.AuditDigest {
		t.Fatalf("bound lifecycle diverged after observer mutation: manifest=%+v receipt=%+v terminal=%+v", manifest, base.receipts[0], terminal)
	}
}

func TestRunLoopBoundDispatchUsesFrozenAuditEvidenceBeforeManifestObserver(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-bound-audit-mutation"},
		response:  &llm.Response{ResponseID: "response-bound-audit-mutation", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "done"}, FinishReason: "stop"}}},
	}
	base := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "original", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}
	cb := &boundAuditEvidenceMutatingCallbacks{
		boundChannelCallbacks: base,
		evidence: ToolSurfacePlanEvidence{
			Available:          true,
			PlanID:             "bound-audit-freeze-plan",
			PlanSnapshotDigest: "bound-audit-freeze-snapshot",
			Omitted:            []ToolSurfaceOmission{{NeedID: "network", ReasonCode: "policy_denied"}},
		},
	}

	result := RunLoop(cb, "test", nil, nil)
	if result.Error != "" || result.Text != "done" || channel.sends != 1 || !cb.mutated {
		t.Fatalf("result=%+v channel=%#v mutated=%v", result, channel, cb.mutated)
	}
	if len(base.binderContexts) != 1 || !slices.Equal(base.dispositions, []ToolSurfaceDisposition{ToolSurfaceResponseSettled}) {
		t.Fatalf("binder/dispositions=%#v/%#v", base.binderContexts, base.dispositions)
	}
	var manifest ToolSurfaceEvent
	for _, event := range base.events {
		if event.Kind == ToolSurfaceEventManifestCreated {
			manifest = event
		}
	}
	if manifest.AuditDigest == "" || len(base.receipts) != 1 || base.receipts[0].AuditDigest != manifest.AuditDigest || channel.auditEvidence.Omitted[0].ReasonCode != "policy_denied" {
		t.Fatalf("audit evidence diverged after observer mutation: manifest=%+v receipts=%+v channel=%+v", manifest, base.receipts, channel.auditEvidence)
	}
}

func TestRunLoopBoundDispatchRejectsChannelMutationOfItsInputSnapshot(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-bound-channel-mutation"},
		response:  &llm.Response{ResponseID: "response-bound-channel-mutation", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "must-not-bind"}, FinishReason: "stop"}}},
		mutateTools: func(tools []map[string]interface{}) {
			function, _ := tools[0]["function"].(map[string]interface{})
			function["description"] = "channel mutated its private input"
		},
	}
	cb := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "original", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}

	result := RunLoop(cb, "test", nil, nil)
	if !strings.Contains(result.Error, "surface_integrity_failure") {
		t.Fatalf("result=%+v", result)
	}
	if channel.sends != 1 || len(cb.binderContexts) != 0 || !slices.Equal(cb.dispositions, []ToolSurfaceDisposition{ToolSurfaceIntegrityFailure}) {
		t.Fatalf("channel/binder/dispositions=%#v/%#v/%#v", channel, cb.binderContexts, cb.dispositions)
	}
	function, _ := cb.tools[0]["function"].(map[string]interface{})
	got, _ := function["description"].(string)
	if got != "original" {
		t.Fatalf("channel mutation escaped its request-local copy: description=%q", got)
	}
}

func TestRunLoopBoundRequestChannelDoesNotCreateHiddenFallbackOrRetry(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-a"},
		err:       fmt.Errorf("temporary transport failure"),
	}
	cb := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}

	result := RunLoop(cb, "test", nil, nil)
	if result.Error == "" {
		t.Fatalf("failed channel result=%+v", result)
	}
	if channel.sends != 1 || len(channel.closed) != 1 || len(cb.renderContexts) != 1 {
		t.Fatalf("bound channel created successor attempt: channel=%#v renders=%#v", channel, cb.renderContexts)
	}
	if !slices.Equal(cb.dispositions, []ToolSurfaceDisposition{ToolSurfaceTransportFailure}) {
		t.Fatalf("failed request disposition=%#v", cb.dispositions)
	}
}

func TestRunLoopBoundRequestChannelAbandonsEmptyResponseExactlyOnce(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-empty"},
		response:  &llm.Response{ResponseID: "response-empty"},
	}
	cb := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, channels: []*testToolSurfaceRequestChannel{channel}}

	result := RunLoop(cb, "test", nil, nil)
	if result.Error != "LLM returned no choices" {
		t.Fatalf("result=%+v", result)
	}
	if !slices.Equal(cb.dispositions, []ToolSurfaceDisposition{ToolSurfaceResponseAbandoned}) {
		t.Fatalf("empty response dispositions=%#v", cb.dispositions)
	}
	if len(cb.dispositionContexts) != 1 || cb.dispositionContexts[0].ResponseID != "response-empty" {
		t.Fatalf("empty response context=%#v", cb.dispositionContexts)
	}
}

type finalizationDispositionCallbacks struct {
	*boundChannelCallbacks
	finalizeCalls int
}

type failingBoundChannelCallbacks struct {
	*boundChannelCallbacks
}

func (m *failingBoundChannelCallbacks) BindToolSurfaceResponse(execution ToolCallExecutionContext) error {
	m.binderContexts = append(m.binderContexts, execution)
	return fmt.Errorf("durable response bind failed")
}

func (m *finalizationDispositionCallbacks) TryFinalizeLLMResponse() bool {
	m.finalizeCalls++
	return m.finalizeCalls > 1
}

func TestRunLoopBoundRequestChannelDisposesSteeredResponseThenSettlesSuccessor(t *testing.T) {
	first := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-steered"},
		response:  &llm.Response{ResponseID: "response-steered", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "stale"}, FinishReason: "stop"}}},
	}
	second := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-final"},
		response:  &llm.Response{ResponseID: "response-final", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", Content: "final"}, FinishReason: "stop"}}},
	}
	base := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, channels: []*testToolSurfaceRequestChannel{first, second}}
	cb := &finalizationDispositionCallbacks{boundChannelCallbacks: base}

	result := RunLoop(cb, "test", nil, nil)
	if result.Error != "" || result.Text != "final" {
		t.Fatalf("result=%+v", result)
	}
	if !slices.Equal(base.dispositions, []ToolSurfaceDisposition{ToolSurfaceSteered, ToolSurfaceResponseSettled}) {
		t.Fatalf("steer dispositions=%#v", base.dispositions)
	}
	if len(base.dispositionContexts) != 2 || base.dispositionContexts[0].ResponseID != "response-steered" || base.dispositionContexts[1].ResponseID != "response-final" {
		t.Fatalf("steer contexts=%#v", base.dispositionContexts)
	}
}

func TestRunLoopBoundRequestChannelDisposesBindFailureAsAbandoned(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-bind-failure"},
		response:  &llm.Response{ResponseID: "response-bind-failure", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "call-a", Type: "function", Function: llm.ToolCallFunction{Name: "opaque_alias", Arguments: `{}`}}}}, FinishReason: "tool_calls"}}},
	}
	base := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}
	cb := &failingBoundChannelCallbacks{boundChannelCallbacks: base}

	result := RunLoop(cb, "test", nil, nil)
	if !strings.Contains(result.Error, "surface_integrity_failure: response binding failed") {
		t.Fatalf("result=%+v", result)
	}
	if !slices.Equal(base.dispositions, []ToolSurfaceDisposition{ToolSurfaceResponseAbandoned}) {
		t.Fatalf("bind-failure dispositions=%#v", base.dispositions)
	}
	if len(base.toolCalls) != 0 {
		t.Fatalf("binding failure executed tool calls=%#v", base.toolCalls)
	}
	if len(base.binderContexts) != 1 || base.binderContexts[0].ResponseID != "response-bind-failure" {
		t.Fatalf("binder contexts=%#v", base.binderContexts)
	}
	if base.executionContext != (ToolCallExecutionContext{}) {
		t.Fatalf("tool execution context=%#v", base.executionContext)
	}
}

func TestRunLoopBoundRequestChannelAbandonsInvalidToolArgumentsBeforeRecovery(t *testing.T) {
	channel := &testToolSurfaceRequestChannel{
		execution: ToolCallExecutionContext{Protocol: "reviewed-protocol", ConnectionID: "connection-invalid-args"},
		response:  &llm.Response{ResponseID: "response-invalid-args", Choices: []llm.Choice{{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "call-invalid", Type: "function", Function: llm.ToolCallFunction{Name: "opaque_alias", Arguments: `{`}}}}, FinishReason: "tool_calls"}}},
	}
	cb := &boundChannelCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://unused.example", Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_alias", "test", map[string]interface{}{"type": "object"})},
	}, channels: []*testToolSurfaceRequestChannel{channel}}

	result := RunLoop(cb, "test", nil, nil)
	if result.Error != "max iterations reached" {
		t.Fatalf("result=%+v", result)
	}
	if !slices.Equal(cb.dispositions, []ToolSurfaceDisposition{ToolSurfaceResponseAbandoned}) {
		t.Fatalf("invalid-argument dispositions=%#v", cb.dispositions)
	}
	if len(cb.binderContexts) != 1 || cb.binderContexts[0].ResponseID != "response-invalid-args" {
		t.Fatalf("invalid-argument binder contexts=%#v", cb.binderContexts)
	}
}

func (m *deliveryObserverCallbacks) ContainToolSurfaceAmbiguousDelivery() bool {
	return m.containment
}

func (m *deliveryObserverCallbacks) OnToolSurfaceAttemptStarted(execution ToolCallExecutionContext) {
	m.starts = append(m.starts, execution)
}

func (m *deliveryObserverCallbacks) OnToolSurfaceAttemptFinished(_ ToolCallExecutionContext, delivery ToolSurfaceDeliveryState) {
	m.finishes = append(m.finishes, delivery)
}

func (m *epochAwareCallbacks) BeginToolSurfaceEpoch(iteration int) string {
	epoch := fmt.Sprintf("surface-%d-%d", iteration, len(m.epochs)+1)
	m.epochs = append(m.epochs, epoch)
	return epoch
}

func (m *epochAwareCallbacks) ExecuteToolCallWithContext(name, args, callID string, execution ToolCallExecutionContext) ToolExecutionResult {
	m.seen = execution
	return ToolExecutionResult{Result: m.ExecuteTool(name, args), Outcome: ToolExecutionOutcomeOK}
}

func (m *contextExecutorPreferredCallbacks) BeginToolSurfaceEpoch(int) string {
	return "context-executor-surface"
}

func (m *contextExecutorPreferredCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.structuredCalls++
	return ToolExecutionResult{Result: "structured compatibility fallback was used", Outcome: ToolExecutionOutcomeError}
}

func (m *contextExecutorPreferredCallbacks) ExecuteToolCallWithContext(name, args, callID string, execution ToolCallExecutionContext) ToolExecutionResult {
	m.seen = execution
	return ToolExecutionResult{Result: m.ExecuteTool(name, args), Outcome: ToolExecutionOutcomeOK}
}

func TestRunLoopBindsToolCallsToTheRequestSurfaceEpoch(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"epoch-call","type":"function","function":{"name":"opaque_adapter","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &epochAwareCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 2, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_adapter", "test", map[string]interface{}{"type": "object"})}, toolResult: "ok",
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if len(cb.epochs) != 2 || cb.seen.SurfaceEpoch == "" || cb.seen.SurfaceEpoch != cb.epochs[0] {
		t.Fatalf("epochs=%v execution=%+v", cb.epochs, cb.seen)
	}
}

func TestRunLoopPrefersContextExecutorOverEpochlessStructuredFallback(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"context-call","type":"function","function":{"name":"opaque_adapter","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &contextExecutorPreferredCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 2, sysPrompt: "sys",
		tools: []map[string]interface{}{tooldef.BuildToolDef("opaque_adapter", "test", map[string]interface{}{"type": "object"})}, toolResult: "ok",
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" || result.ToolCalls != 1 {
		t.Fatalf("result=%+v", result)
	}
	if cb.structuredCalls != 0 || cb.seen.SurfaceEpoch != "context-executor-surface" {
		t.Fatalf("model dispatch bypassed context executor: structured=%d execution=%+v", cb.structuredCalls, cb.seen)
	}
}

func TestRunLoopRejectsToolCallsOutsideTheRenderedRequestSurface(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"hallucinated-call","type":"function","function":{"name":"bash","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test"},
		maxIter:    2,
		sysPrompt:  "sys",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("read_file", "read", map[string]interface{}{"type": "object"})},
		toolResult: "dispatcher must not run",
	}
	result := RunLoop(cb, "inspect", nil, server.Client())
	if result.Error != "" || result.Text != "done" || result.ToolCalls != 1 {
		t.Fatalf("result=%+v", result)
	}
	if len(cb.toolCalls) != 0 {
		t.Fatalf("unrendered model tool reached host dispatcher: %v", cb.toolCalls)
	}
}

func TestRunLoopInputBreakdownUsesActualRequestToolSurface(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	wideTool := tooldef.BuildToolDef("wide_compatibility_tool", strings.Repeat("wide ", 220), map[string]interface{}{"type": "object"})
	actualTool := tooldef.BuildToolDef("actual_request_tool", "small", map[string]interface{}{"type": "object"})
	cb := &requestSurfaceBreakdownCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
		tools: []map[string]interface{}{wideTool},
	}, rendered: []map[string]interface{}{actualTool}}

	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if len(cb.breakdown) != 1 {
		t.Fatalf("breakdowns=%#v", cb.breakdown)
	}
	want := EstimateLoopInputBreakdown([]interface{}{map[string]string{"role": "system", "content": "sys"}, map[string]interface{}{"role": "user", "content": "test"}}, prepareToolsForToolSurfaceReceipt(cb.GetLLMConfig(), []map[string]interface{}{actualTool}))
	if cb.breakdown[0].ToolDefinitionTokens != want.ToolDefinitionTokens {
		t.Fatalf("tool definition tokens=%d want actual rendered=%d (wide=%d)", cb.breakdown[0].ToolDefinitionTokens, want.ToolDefinitionTokens, EstimateLoopInputBreakdown(nil, []map[string]interface{}{wideTool}).ToolDefinitionTokens)
	}
}

func TestRunLoopBindsResponsesStreamProviderResponseID(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if requests.Add(1) == 1 {
			_, _ = io.WriteString(w, "event: response.completed\n"+
				"data: {\"response\":{\"id\":\"resp-tool\",\"output\":[{\"type\":\"function_call\",\"call_id\":\"call-tool\",\"name\":\"read_file\",\"arguments\":\"{}\"}]}}\n\n")
			return
		}
		_, _ = io.WriteString(w, "event: response.completed\n"+
			"data: {\"response\":{\"id\":\"resp-final\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"done\"}]}]}}\n\n")
	}))
	defer server.Close()

	cb := &responseBindingCallbacks{mockCallbacks: mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", WireAPI: "responses"},
		maxIter:    2,
		sysPrompt:  "sys",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("read_file", "Read", map[string]interface{}{"type": "object"})},
		toolResult: "file contents",
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if got, want := cb.boundResponseIDs, []string{"resp-tool", "resp-final"}; !slices.Equal(got, want) {
		t.Fatalf("bound response IDs=%v, want %v", got, want)
	}
}

func TestRunLoopInputBreakdownRecordsEveryActualRequestAttempt(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			http.Error(w, "streaming upstream failure", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	actualTool := tooldef.BuildToolDef("actual_request_tool", "small", map[string]interface{}{"type": "object"})
	cb := &requestSurfaceBreakdownCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, rendered: []map[string]interface{}{actualTool}}

	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests=%d, want stream attempt plus outer retry", got)
	}
	if len(cb.breakdown) != 2 {
		t.Fatalf("breakdowns=%#v, want one record per actual request", cb.breakdown)
	}
	want := EstimateLoopInputBreakdown([]interface{}{map[string]string{"role": "system", "content": "sys"}, map[string]interface{}{"role": "user", "content": "test"}}, prepareToolsForToolSurfaceReceipt(cb.GetLLMConfig(), []map[string]interface{}{actualTool}))
	for i, breakdown := range cb.breakdown {
		if breakdown.ToolDefinitionTokens != want.ToolDefinitionTokens {
			t.Fatalf("attempt %d tool definition tokens=%d, want %d", i+1, breakdown.ToolDefinitionTokens, want.ToolDefinitionTokens)
		}
	}
	var terminals []ToolSurfaceDisposition
	for _, event := range cb.events {
		if event.Kind == ToolSurfaceEventTerminalReason {
			if event.PayloadDigest == "" || event.AuditDigest == "" || event.ExpectedToolCount != 1 || event.ReplacementMode != "replace" {
				t.Fatalf("terminal event lacks the rendered surface summary: %+v", event)
			}
			terminals = append(terminals, event.TerminalReason)
		}
	}
	if want := []ToolSurfaceDisposition{ToolSurfaceTransportFailure, ToolSurfaceResponseSettled}; !slices.Equal(terminals, want) {
		t.Fatalf("terminal events=%v, want %v (one per wire attempt)", terminals, want)
	}
}

func useLLMRetryBackoff(t *testing.T, initial time.Duration) {
	t.Helper()
	previousInitial := initialLLMRetryBackoff
	previousMax := maxLLMRetryBackoff
	initialLLMRetryBackoff = initial
	if maxLLMRetryBackoff < initial {
		maxLLMRetryBackoff = initial
	}
	t.Cleanup(func() {
		initialLLMRetryBackoff = previousInitial
		maxLLMRetryBackoff = previousMax
	})
}

func useLLMRouteTimeout(t *testing.T, timeout time.Duration) {
	t.Helper()
	previous := llmRouteTimeoutOverride
	llmRouteTimeoutOverride = timeout
	t.Cleanup(func() { llmRouteTimeoutOverride = previous })
}

func TestLLMRetryBackoff(t *testing.T) {
	tests := []struct {
		attempt int
		want    time.Duration
	}{
		{attempt: -1, want: 0},
		{attempt: 0, want: 0},
		{attempt: 1, want: 2 * time.Second},
		{attempt: 2, want: 4 * time.Second},
		{attempt: 3, want: 8 * time.Second},
		{attempt: 4, want: 16 * time.Second},
		{attempt: 5, want: 32 * time.Second},
		{attempt: 6, want: 32 * time.Second},
	}
	for _, tt := range tests {
		if got := llmRetryBackoff(tt.attempt); got != tt.want {
			t.Errorf("llmRetryBackoff(%d) = %s, want %s", tt.attempt, got, tt.want)
		}
	}
}

func TestRunLoopInputBreakdownRecordsOuterRetryRequest(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	actualTool := tooldef.BuildToolDef("actual_request_tool", "small", map[string]interface{}{"type": "object"})
	cb := &requestSurfaceBreakdownCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, rendered: []map[string]interface{}{actualTool}}

	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests=%d, want initial stream plus outer retry", got)
	}
	if len(cb.breakdown) != 2 {
		t.Fatalf("breakdowns=%#v, want one record per actual request", cb.breakdown)
	}
	want := EstimateLoopInputBreakdown([]interface{}{map[string]string{"role": "system", "content": "sys"}, map[string]interface{}{"role": "user", "content": "test"}}, prepareToolsForToolSurfaceReceipt(cb.GetLLMConfig(), []map[string]interface{}{actualTool}))
	for i, breakdown := range cb.breakdown {
		if breakdown.ToolDefinitionTokens != want.ToolDefinitionTokens {
			t.Fatalf("attempt %d tool definition tokens=%d, want %d", i+1, breakdown.ToolDefinitionTokens, want.ToolDefinitionTokens)
		}
	}
	var terminals []ToolSurfaceDisposition
	for _, event := range cb.events {
		if event.Kind == ToolSurfaceEventTerminalReason {
			if event.PayloadDigest == "" || event.AuditDigest == "" || event.ExpectedToolCount != 1 || event.ReplacementMode != "replace" {
				t.Fatalf("terminal event lacks the rendered surface summary: %+v", event)
			}
			terminals = append(terminals, event.TerminalReason)
		}
	}
	if want := []ToolSurfaceDisposition{ToolSurfaceTransportFailure, ToolSurfaceResponseSettled}; !slices.Equal(terminals, want) {
		t.Fatalf("terminal events=%v, want %v (one per wire attempt)", terminals, want)
	}
}

func TestRunLoopOuterRetryRetiresEveryFailedSend(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) < 3 {
			http.Error(w, "temporarily unavailable", http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	actualTool := tooldef.BuildToolDef("actual_request_tool", "small", map[string]interface{}{"type": "object"})
	cb := &requestSurfaceBreakdownCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, rendered: []map[string]interface{}{actualTool}}

	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("requests=%d, want the stream plus two outer retries", got)
	}
	if len(cb.breakdown) != 3 {
		t.Fatalf("breakdowns=%d, want one record per actual request", len(cb.breakdown))
	}
	var lifecycle []ToolSurfaceEvent
	for _, event := range cb.events {
		if event.Kind == ToolSurfaceEventManifestCreated || event.Kind == ToolSurfaceEventTerminalReason {
			lifecycle = append(lifecycle, event)
		}
	}
	if len(lifecycle) != 6 {
		t.Fatalf("manifest/terminal events=%d, want one pair per wire attempt: %+v", len(lifecycle), lifecycle)
	}
	wantReasons := []ToolSurfaceDisposition{ToolSurfaceTransportFailure, ToolSurfaceTransportFailure, ToolSurfaceResponseSettled}
	for i := 0; i < len(wantReasons); i++ {
		manifest := lifecycle[i*2]
		terminal := lifecycle[i*2+1]
		if manifest.Kind != ToolSurfaceEventManifestCreated || terminal.Kind != ToolSurfaceEventTerminalReason {
			t.Fatalf("attempt %d lifecycle=%+v / %+v, want manifest then terminal", i+1, manifest, terminal)
		}
		if terminal.TerminalReason != wantReasons[i] || terminal.PayloadDigest == "" || terminal.PayloadDigest != manifest.PayloadDigest || terminal.AuditDigest != manifest.AuditDigest || terminal.ExpectedToolCount != manifest.ExpectedToolCount || terminal.ReplacementMode != manifest.ReplacementMode {
			t.Fatalf("attempt %d terminal=%+v manifest=%+v", i+1, terminal, manifest)
		}
	}
}

type hostDeadlineCallbacks struct {
	mockCallbacks
	ctx context.Context
}

func (m *hostDeadlineCallbacks) LLMRequestContext(int) (context.Context, func(error), error) {
	return m.ctx, func(error) {}, nil
}

func TestRunLoopOuterRetryReplacesExpiredRouteDeadline(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	useLLMRouteTimeout(t, 200*time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			// The client aborts on its own deadline. The server context does not
			// fire until this handler reads or writes again, so leave on a timer
			// that outlives that deadline and then return.
			select {
			case <-r.Context().Done():
			case <-time.After(500 * time.Millisecond):
			}
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer func() {
		server.CloseClientConnections()
		server.Close()
	}()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}
	started := time.Now()
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests=%d, want the timed-out attempt plus one fresh-deadline retry", got)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("elapsed=%s, want the shortened route deadline rather than the 240s floor", elapsed)
	}
}

func TestRunLoopResponsesPartialReadTimeoutRetries(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	useLLMRouteTimeout(t, 200*time.Millisecond)
	var requests atomic.Int64
	const success = `{"id":"resp_partial","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"steered retry"}]}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case 2:
			// Flush a prefix before blocking. An empty body already kept the
			// read error; this prefix used to be parsed as broken JSON, which
			// is not retried, so the fresh route deadline never ran.
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"output":[`)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-time.After(500 * time.Millisecond):
			}
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, success)
		}
	}))
	defer func() {
		server.CloseClientConnections()
		server.Close()
	}()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", WireAPI: "responses"},
		maxIter: 1, sysPrompt: "sys",
	}
	started := time.Now()
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "steered retry" {
		t.Fatalf("result=%+v", result)
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("requests=%d, want the 503 stream, the partial non-stream read, and one fresh-deadline retry", got)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("elapsed=%s, want the shortened route deadline rather than the 240s floor", elapsed)
	}
}

func TestRunLoopPartialStreamTimeoutDoesNotRetry(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	useLLMRouteTimeout(t, 200*time.Millisecond)
	previousIdle := llm.SSEIdleTimeout
	llm.SSEIdleTimeout = 40 * time.Millisecond
	t.Cleanup(func() { llm.SSEIdleTimeout = previousIdle })
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer func() {
		server.CloseClientConnections()
		server.Close()
	}()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error == "" {
		t.Fatalf("result=%+v, want the partial stream to fail closed", result)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("requests=%d, want no retry after visible stream output", got)
	}
	if !strings.Contains(strings.Join(cb.tokens, ""), "hello") {
		t.Fatalf("tokens=%q, want the partial delta that blocks the retry", cb.tokens)
	}
}

type cancelOnRetryProgressCallbacks struct {
	hostDeadlineCallbacks
	cancel context.CancelFunc
	once   sync.Once
}

func (m *cancelOnRetryProgressCallbacks) OnProgress(text string) {
	if strings.Contains(text, "秒后重试") {
		m.once.Do(func() { m.cancel() })
	}
}

type retryProgressCallbacks struct {
	hostDeadlineCallbacks
	progress []string
}

func (m *retryProgressCallbacks) OnProgress(text string) {
	m.progress = append(m.progress, text)
}

func TestRunLoopHostCancelDuringInFlightRetryDoesNotAnnounceAnother(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		if n >= 2 {
			cancel()
		}
		http.Error(w, "temporarily unavailable", http.StatusBadGateway)
	}))
	defer server.Close()

	cb := &retryProgressCallbacks{hostDeadlineCallbacks: hostDeadlineCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, ctx: ctx}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "cancelled during LLM retry" {
		t.Fatalf("result=%+v progress=%q", result, cb.progress)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests=%d, want the failed attempt plus one in-flight retry", got)
	}
	announced := 0
	for _, text := range cb.progress {
		if strings.Contains(text, "秒后重试") {
			announced++
		}
	}
	if announced != 1 {
		t.Fatalf("retry announcements=%d (%q), want one countdown and no successor toast", announced, cb.progress)
	}
}

func TestRunLoopRetryProgressNamesEachWait(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	// Keep-going sleeps maxLLMRetryBackoff. The helper above only shortens
	// the initial delay and leaves this cap at 32s.
	maxLLMRetryBackoff = time.Millisecond
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Five exponential waits, then one numbered continuation, then success.
		if requests.Add(1) <= int64(maxLLMRetries+1) {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &retryProgressCallbacks{hostDeadlineCallbacks: hostDeadlineCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
		},
		ctx: context.Background(),
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v progress=%q", result, cb.progress)
	}
	joined := strings.Join(cb.progress, "\n")
	waitAt := strings.Index(joined, "重试 1/5：")
	flightAt := strings.Index(joined, "正在重新请求模型（第 1 次）")
	if waitAt < 0 || flightAt < waitAt {
		t.Fatalf("progress=%q, want the in-flight line after 重试 1/5", cb.progress)
	}
	if !strings.Contains(joined, "重试 5/5：") {
		t.Fatalf("progress=%q, want 重试 5/5", cb.progress)
	}
	keepAt := strings.Index(joined, fmt.Sprintf("仍在重试，第 %d 次：", maxLLMRetries+1))
	keepFlightAt := strings.Index(joined, fmt.Sprintf("正在重新请求模型（第 %d 次）", maxLLMRetries+1))
	if keepAt < 0 || keepFlightAt < keepAt {
		t.Fatalf("progress=%q, want the continuation request to replace its countdown", cb.progress)
	}
}

type selectionRefreshCallbacks struct {
	retryProgressCallbacks
	mu             sync.Mutex
	next           corelib.MaclawLLMConfig
	enabled        bool
	armOnCountdown bool
}

func (m *selectionRefreshCallbacks) RefreshLLMSelection(current corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.enabled || !LLMSelectionChanged(current, m.next) {
		return corelib.MaclawLLMConfig{}, false
	}
	return m.next, true
}

func (m *selectionRefreshCallbacks) arm() {
	m.mu.Lock()
	m.enabled = true
	m.mu.Unlock()
}

func (m *selectionRefreshCallbacks) OnProgress(text string) {
	m.retryProgressCallbacks.OnProgress(text)
	if m.armOnCountdown && (strings.Contains(text, "秒后重试") || strings.Contains(text, "秒后继续")) {
		m.arm()
	}
}

func TestRunLoopRetryAdoptsModelSwitchedBeforeTheWait(t *testing.T) {
	useLLMRetryBackoff(t, 2*time.Second)
	live := corelib.MaclawLLMConfig{Model: "live-model"}
	var cb *selectionRefreshCallbacks
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &payload)
		if payload.Model == live.Model {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
			return
		}
		cb.arm()
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	live.URL = server.URL
	cb = &selectionRefreshCallbacks{retryProgressCallbacks: retryProgressCallbacks{hostDeadlineCallbacks: hostDeadlineCallbacks{
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "old-model"},
			maxIter:   1,
			sysPrompt: "sys",
		},
		ctx: context.Background(),
	}}, next: live}

	started := time.Now()
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v progress=%q", result, cb.progress)
	}
	if time.Since(started) >= time.Second {
		t.Fatalf("retry waited %s after the model had already changed", time.Since(started))
	}
	joined := strings.Join(cb.progress, "\n")
	if strings.Contains(joined, "秒后") {
		t.Fatalf("progress=%q, want no countdown once the current model is already the new one", cb.progress)
	}
	if !strings.Contains(joined, "已从「old-model」改用「live-model」") || strings.Contains(joined, "已改用当前模型") {
		t.Fatalf("progress=%q, want the named switch and no unnamed claim", cb.progress)
	}
	if !strings.HasPrefix(joined, LLMRetryLiveStatusPrefix) && !strings.Contains(joined, LLMRetryLiveStatusPrefix) {
		t.Fatalf("progress=%q, want the switch on the live-status row", cb.progress)
	}
}

func TestRunLoopRetryAdoptsModelSwitchedDuringTheWait(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	live := corelib.MaclawLLMConfig{Model: "live-model"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &payload)
		if payload.Model == live.Model {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
			return
		}
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	live.URL = server.URL
	cb := &selectionRefreshCallbacks{
		retryProgressCallbacks: retryProgressCallbacks{hostDeadlineCallbacks: hostDeadlineCallbacks{
			mockCallbacks: mockCallbacks{
				config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "old-model"},
				maxIter:   1,
				sysPrompt: "sys",
			},
			ctx: context.Background(),
		}},
		next:           live,
		armOnCountdown: true,
	}

	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v progress=%q", result, cb.progress)
	}
	joined := strings.Join(cb.progress, "\n")
	if !strings.Contains(joined, "秒后") || !strings.Contains(joined, "已从「old-model」改用「live-model」") || strings.Contains(joined, "已改用当前模型") {
		t.Fatalf("progress=%q, want the countdown and then the named switch on the retry send", cb.progress)
	}
}

type failoverProgressCallbacks struct {
	retryProgressCallbacks
	next corelib.MaclawLLMConfig
	same bool
}

func (m *failoverProgressCallbacks) FailoverLLMProvider(context.Context, corelib.MaclawLLMConfig, error) (corelib.MaclawLLMConfig, bool) {
	if m.same {
		return m.config, true
	}
	return m.next, true
}

func TestRunLoopFailoverAnnouncesOnlyARealEndpointChange(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	live := corelib.MaclawLLMConfig{ProviderName: "Backup", Model: "live-model"}
	var sawLive atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &payload)
		if payload.Model == live.Model {
			sawLive.Store(true)
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
			return
		}
		http.Error(w, "slow down", http.StatusTooManyRequests)
	}))
	defer server.Close()
	live.URL = server.URL
	cb := &failoverProgressCallbacks{retryProgressCallbacks: retryProgressCallbacks{hostDeadlineCallbacks: hostDeadlineCallbacks{
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: server.URL, ProviderName: "Primary", Model: "old-model"},
			maxIter:   1,
			sysPrompt: "sys",
		},
		ctx: context.Background(),
	}}, next: live}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" || !sawLive.Load() {
		t.Fatalf("result=%+v sawLive=%v progress=%q", result, sawLive.Load(), cb.progress)
	}
	joined := strings.Join(cb.progress, "\n")
	if !strings.Contains(joined, "已从「Primary/old-model」改用「Backup/live-model」") || !strings.Contains(joined, LLMRetryLiveStatusPrefix) {
		t.Fatalf("progress=%q, want the named failover on the live-status row", cb.progress)
	}
	if strings.Contains(joined, "已切换到备用服务") || strings.Contains(joined, "已改用当前模型") {
		t.Fatalf("progress=%q, want no unnamed switch claim", cb.progress)
	}
}

func TestRunLoopFailoverSameEndpointDoesNotClaimASwitch(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	cb := &failoverProgressCallbacks{retryProgressCallbacks: retryProgressCallbacks{hostDeadlineCallbacks: hostDeadlineCallbacks{
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: server.URL, ProviderName: "Primary", Model: "same-model"},
			maxIter:   1,
			sysPrompt: "sys",
		},
		ctx: context.Background(),
	}}, same: true}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v progress=%q", result, cb.progress)
	}
	joined := strings.Join(cb.progress, "\n")
	if !strings.Contains(joined, "秒后") || strings.Contains(joined, "改用") || strings.Contains(joined, "已切换") {
		t.Fatalf("progress=%q, want a backoff and no switch claim", cb.progress)
	}
}

// failoverDialErrorTransport fails the primary host at the transport layer and
// delegates the live fallback host to the test server's transport, so an
// environment HTTP proxy cannot make this test flaky.
type failoverDialErrorTransport struct {
	live http.RoundTripper
}

func (t failoverDialErrorTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.EqualFold(req.URL.Host, "dead.invalid") {
		return nil, fmt.Errorf("dial tcp 127.0.0.1:1: connectex: connection refused")
	}
	return t.live.RoundTrip(req)
}

func TestRunLoopFailsOverOnNetworkFailure(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	live := corelib.MaclawLLMConfig{ProviderName: "Backup", Model: "live-model"}
	var sawLive atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &payload)
		if payload.Model == live.Model {
			sawLive.Store(true)
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
			return
		}
		http.Error(w, "unexpected model", http.StatusBadRequest)
	}))
	defer server.Close()
	live.URL = server.URL

	cb := &failoverProgressCallbacks{retryProgressCallbacks: retryProgressCallbacks{hostDeadlineCallbacks: hostDeadlineCallbacks{
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: "http://dead.invalid/v1", ProviderName: "Primary", Model: "dead-model"},
			maxIter:   1,
			sysPrompt: "sys",
		},
		ctx: context.Background(),
	}}, next: live}
	result := RunLoop(cb, "test", nil, &http.Client{Transport: failoverDialErrorTransport{live: server.Client().Transport}})
	if result.Error != "" || result.Text != "done" || !sawLive.Load() {
		t.Fatalf("result=%+v sawLive=%v progress=%q", result, sawLive.Load(), cb.progress)
	}
	joined := strings.Join(cb.progress, "\n")
	if !strings.Contains(joined, "已从「Primary/dead-model」改用「Backup/live-model」") {
		t.Fatalf("progress=%q, want a named failover on the transport error", cb.progress)
	}
}

type authRefreshProgressCallbacks struct {
	retryProgressCallbacks
}

func (m *authRefreshProgressCallbacks) RefreshLLMAuth(context.Context) (corelib.MaclawLLMConfig, bool) {
	cfg := m.config
	cfg.Key = "rotated-token"
	cfg.AuthType = "oauth"
	return cfg, true
}

func TestRunLoopAuthRefreshProgressStaysOnLiveStatus(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"message":"The OAuth2 access token could not be validated."}}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &authRefreshProgressCallbacks{retryProgressCallbacks: retryProgressCallbacks{
		hostDeadlineCallbacks: hostDeadlineCallbacks{
			mockCallbacks: mockCallbacks{
				config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
			},
			ctx: context.Background(),
		},
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v progress=%q", result, cb.progress)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests=%d progress=%q, want the failed auth attempt plus the immediate retry", got, cb.progress)
	}
	authAt := -1
	flightAt := -1
	for i, text := range cb.progress {
		if strings.Contains(text, "已刷新模型登录状态，即将重试") {
			if !strings.HasPrefix(text, LLMRetryLiveStatusPrefix) {
				t.Fatalf("auth progress=%q, want the llm-retry slot", text)
			}
			authAt = i
		}
		if strings.Contains(text, "正在重新请求模型（第 1 次）") && strings.HasPrefix(text, LLMRetryLiveStatusPrefix) {
			flightAt = i
		}
	}
	if authAt < 0 || flightAt < authAt {
		t.Fatalf("progress=%q, want the in-flight line to follow the slotted auth refresh", cb.progress)
	}
}

type workBuddyAuthRefreshCallbacks struct {
	retryProgressCallbacks
	refreshCalls atomic.Int64
}

func (m *workBuddyAuthRefreshCallbacks) RefreshLLMAuth(context.Context) (corelib.MaclawLLMConfig, bool) {
	m.refreshCalls.Add(1)
	cfg := m.config
	cfg.Key = "wb-access-new"
	cfg.AuthType = "oauth"
	cfg.WorkBuddyRefreshToken = "wb-refresh-new"
	cfg.WorkBuddyDomain = "dept-new"
	return cfg, true
}

func TestRunLoopOAuthPlain401RefreshesAndRetriesWithUpdatedWorkBuddyHeaders(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	var secondAuth, secondRefresh, secondDomain string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer wb-access-new" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, "Unauthorized")
			return
		}
		secondAuth = r.Header.Get("Authorization")
		secondRefresh = r.Header.Get("X-Refresh-Token")
		secondDomain = r.Header.Get("X-Domain")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok-after-refresh"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &workBuddyAuthRefreshCallbacks{retryProgressCallbacks: retryProgressCallbacks{
		hostDeadlineCallbacks: hostDeadlineCallbacks{
			mockCallbacks: mockCallbacks{
				config: corelib.MaclawLLMConfig{
					URL:                   server.URL,
					Key:                   "wb-access-old",
					Model:                 "gpt-5.4",
					ProviderName:          "WorkBuddy 国际版",
					AuthType:              "oauth",
					WorkBuddyRefreshToken: "wb-refresh-old",
					WorkBuddyDomain:       "dept-old",
				},
				maxIter:   1,
				sysPrompt: "sys",
			},
			ctx: context.Background(),
		},
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "ok-after-refresh" {
		t.Fatalf("result=%+v progress=%q", result, cb.progress)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests=%d, want 2", got)
	}
	if got := cb.refreshCalls.Load(); got != 1 {
		t.Fatalf("refreshCalls=%d, want 1", got)
	}
	if secondAuth != "Bearer wb-access-new" {
		t.Fatalf("second Authorization=%q, want Bearer wb-access-new", secondAuth)
	}
	if secondRefresh != "wb-refresh-new" {
		t.Fatalf("second X-Refresh-Token=%q, want wb-refresh-new", secondRefresh)
	}
	if secondDomain != "dept-new" {
		t.Fatalf("second X-Domain=%q, want dept-new", secondDomain)
	}
}

func TestRunLoopStaticAPIKeyPlain401DoesNotRefresh(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, "Unauthorized")
	}))
	defer server.Close()

	cb := &workBuddyAuthRefreshCallbacks{retryProgressCallbacks: retryProgressCallbacks{
		hostDeadlineCallbacks: hostDeadlineCallbacks{
			mockCallbacks: mockCallbacks{
				config: corelib.MaclawLLMConfig{
					URL:   server.URL,
					Key:   "sk-static",
					Model: "test",
				},
				maxIter:   1,
				sysPrompt: "sys",
			},
			ctx: context.Background(),
		},
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error == "" {
		t.Fatalf("expected error on static API key 401, got result=%+v", result)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("requests=%d, want 1", got)
	}
	if got := cb.refreshCalls.Load(); got != 0 {
		t.Fatalf("refreshCalls=%d, want 0", got)
	}
}

func TestRunLoopHostCancelDuringRetryBackoffDoesNotSendSuccessor(t *testing.T) {
	useLLMRetryBackoff(t, 2*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "temporarily unavailable", http.StatusBadGateway)
	}))
	defer server.Close()

	cb := &cancelOnRetryProgressCallbacks{
		hostDeadlineCallbacks: hostDeadlineCallbacks{mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
		}, ctx: ctx},
		cancel: cancel,
	}
	started := time.Now()
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "cancelled during LLM retry" {
		t.Fatalf("result=%+v", result)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("requests=%d, want the failed attempt and no successor after host cancel", got)
	}
	if elapsed := time.Since(started); elapsed >= time.Second {
		t.Fatalf("host cancel waited out the retry backoff: %s", elapsed)
	}
}

func TestRunLoopHostDeadlineDoesNotRetry(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	useLLMRouteTimeout(t, 5*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(500 * time.Millisecond):
		}
	}))
	defer func() {
		server.CloseClientConnections()
		server.Close()
	}()

	client := server.Client()
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	var roundTrips atomic.Int64
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		roundTrips.Add(1)
		return base.RoundTrip(req)
	})
	cb := &hostDeadlineCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, ctx: ctx}

	started := time.Now()
	result := RunLoop(cb, "test", nil, client)
	if result.Error == "" {
		t.Fatalf("result=%+v, want host deadline failure", result)
	}
	if got := roundTrips.Load(); got != 1 {
		t.Fatalf("round trips=%d, want the host deadline to stop the retry", got)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("elapsed=%s, want the host deadline rather than another route timeout", elapsed)
	}
}

func TestRunLoopDoesNotRetryTerminalHubDenial(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{name: "period limit", status: http.StatusTooManyRequests, body: `{"code":"LLM_SERVICE_PERIOD_LIMITED","message":"current period credit limit is exhausted"}`, want: "当前周期额度已用尽"},
		{name: "rate wait canceled", status: http.StatusRequestTimeout, body: `{"code":"LLM_ENDPOINT_USER_RATE_LIMIT_WAIT_CANCELED","message":"request canceled while waiting in Hub user rate-limit queue"}`, want: "限流排队等待时被取消"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useLLMRetryBackoff(t, time.Millisecond)
			var requests atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()

			cb := &mockCallbacks{
				config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
			}
			result := RunLoop(cb, "test", nil, server.Client())
			if !strings.Contains(result.Error, tc.want) {
				t.Fatalf("error=%q, want it to contain %q", result.Error, tc.want)
			}
			if got := requests.Load(); got != 1 {
				t.Fatalf("requests=%d, want one request and no retry or immediate fallback", got)
			}
		})
	}
}

func TestRunLoopPeriodLimitContinuesTheTask(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	previous := periodLimitWaitOverride
	periodLimitWaitOverride = time.Millisecond
	t.Cleanup(func() { periodLimitWaitOverride = previous })

	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"code":"LLM_SERVICE_PERIOD_LIMITED","message":"current period credit limit is exhausted","retry_after_seconds":1860}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"笔记已发布"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}
	result := RunLoop(cb, "继续发布", nil, server.Client())
	if result.Error != "" || result.Text != "笔记已发布" {
		t.Fatalf("result=%+v", result)
	}
	if got := requests.Load(); got < 2 {
		t.Fatalf("requests=%d, want the quota refusal and a continuation", got)
	}
}

func TestRunLoopSSEIdleTimeoutUsesOuterRetry(t *testing.T) {
	useLLMRetryBackoff(t, 200*time.Millisecond)
	previousIdle := llm.SSEIdleTimeout
	llm.SSEIdleTimeout = 40 * time.Millisecond
	t.Cleanup(func() { llm.SSEIdleTimeout = previousIdle })

	var mu sync.Mutex
	var arrivals []time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		arrivals = append(arrivals, time.Now())
		n := len(arrivals)
		mu.Unlock()
		if n == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer func() {
		server.CloseClientConnections()
		server.Close()
	}()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}
	started := time.Now()
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	mu.Lock()
	got := append([]time.Time(nil), arrivals...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("requests=%d, want the stalled stream plus one outer retry", len(got))
	}
	if gap := got[1].Sub(got[0]); gap < 150*time.Millisecond {
		t.Fatalf("retry gap %s, want the outer backoff rather than an immediate fallback", gap)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("elapsed %s, want the idle abort plus one backoff", elapsed)
	}
}

// unexpectedEOFRetryCallbacks is the coding-host shape: a dropped stream must
// not send an immediate non-stream fallback, and it still retries on backoff.
type unexpectedEOFRetryCallbacks struct {
	mockCallbacks
}

func (*unexpectedEOFRetryCallbacks) ContainToolSurfaceAmbiguousDelivery() bool { return true }

type unexpectedEOFTransport struct {
	mu        sync.Mutex
	arrivals  []time.Time
	partial   bool
	reasoning bool
}

func (s *unexpectedEOFTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.arrivals = append(s.arrivals, time.Now())
	n := len(s.arrivals)
	partial := s.partial
	reasoning := s.reasoning
	s.mu.Unlock()
	header := make(http.Header)
	if n == 1 {
		header.Set("Content-Type", "text/event-stream")
		var body io.Reader = unexpectedEOFReader{}
		switch {
		case reasoning:
			body = &prefixThenErrReader{
				rest: []byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think\"}}]}\n\n"),
				err:  io.ErrUnexpectedEOF,
			}
		case partial:
			body = &prefixThenErrReader{
				rest: []byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"),
				err:  io.ErrUnexpectedEOF,
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Proto:      "HTTP/1.1",
			Header:     header,
			Body:       io.NopCloser(body),
			Request:    req,
		}, nil
	}
	const success = `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`
	header.Set("Content-Type", "application/json")
	return &http.Response{
		StatusCode:    http.StatusOK,
		Status:        "200 OK",
		Proto:         "HTTP/1.1",
		Header:        header,
		Body:          io.NopCloser(strings.NewReader(success)),
		ContentLength: int64(len(success)),
		Request:       req,
	}, nil
}

type unexpectedEOFReader struct{}

func (unexpectedEOFReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

type prefixThenErrReader struct {
	rest []byte
	err  error
}

func (r *prefixThenErrReader) Read(p []byte) (int, error) {
	if len(r.rest) == 0 {
		return 0, r.err
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

func TestRunLoopUpstreamStreamIdleUsesOuterRetry(t *testing.T) {
	useLLMRetryBackoff(t, 200*time.Millisecond)
	transport := &upstreamIdleTransport{}
	cb := &unexpectedEOFRetryCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://api.example.test/v1", Model: "qax-codegen/Auto"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, &http.Client{Transport: transport})
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	transport.mu.Lock()
	n := len(transport.arrivals)
	gap := time.Duration(0)
	if n >= 2 {
		gap = transport.arrivals[1].Sub(transport.arrivals[0])
	}
	transport.mu.Unlock()
	if n != 2 {
		t.Fatalf("requests=%d, want the idle error frame plus one outer retry", n)
	}
	if gap < 150*time.Millisecond {
		t.Fatalf("retry gap %s, want the outer backoff rather than an immediate fallback", gap)
	}
}

func TestRunLoopPreHeaderTimeoutUsesOuterRetry(t *testing.T) {
	useLLMRetryBackoff(t, 200*time.Millisecond)
	var mu sync.Mutex
	var arrivals []time.Time
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		arrivals = append(arrivals, time.Now())
		n := len(arrivals)
		mu.Unlock()
		if n == 1 {
			return nil, headerTimeoutError{}
		}
		const success = `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`
		header := make(http.Header)
		header.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Proto:         "HTTP/1.1",
			Header:        header,
			Body:          io.NopCloser(strings.NewReader(success)),
			ContentLength: int64(len(success)),
			Request:       req,
		}, nil
	})
	cb := &unexpectedEOFRetryCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://api.example.test/v1", Model: "test"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, &http.Client{Transport: transport})
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v, want the pre-header timeout to retry to success", result)
	}
	mu.Lock()
	n := len(arrivals)
	gap := time.Duration(0)
	if n >= 2 {
		gap = arrivals[1].Sub(arrivals[0])
	}
	mu.Unlock()
	if n != 2 {
		t.Fatalf("requests=%d, want the timed-out send plus one outer retry", n)
	}
	if gap < 150*time.Millisecond {
		t.Fatalf("retry gap %s, want the outer backoff rather than an immediate fallback", gap)
	}
}

func TestRunLoopCodeGenChatStaysOnBufferedCompletion(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("Accept"); strings.Contains(got, "text/event-stream") {
			t.Errorf("Accept = %q, CodeGen chat must not open an SSE read", got)
		}
		var body map[string]any
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		const success = `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`
		header := make(http.Header)
		header.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Proto:         "HTTP/1.1",
			Header:        header,
			Body:          io.NopCloser(strings.NewReader(success)),
			ContentLength: int64(len(success)),
			Request:       req,
		}, nil
	})}
	cb := &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://codegen.qianxin-inc.cn/api/v1", Model: "qax-codegen/Auto", ProviderName: "CodeGen"},
		maxIter:   1,
		sysPrompt: "sys",
	}
	result := RunLoop(cb, "test", nil, client)
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 {
		t.Fatalf("requests=%d, want one buffered completion", len(bodies))
	}
	if got := bodies[0]["stream"]; got != false {
		t.Fatalf("stream = %#v, want false", got)
	}
}

// upstreamIdleTransport answers the first stream with the gateway's empty
// idle stall, then a normal completion. Coding hosts contain ambiguous
// delivery, so this frame has to be a definitive empty rejection or the
// turn ends on the first request.
type upstreamIdleTransport struct {
	mu       sync.Mutex
	arrivals []time.Time
}

func (s *upstreamIdleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.arrivals = append(s.arrivals, time.Now())
	n := len(s.arrivals)
	s.mu.Unlock()
	header := make(http.Header)
	header.Set("Content-Type", "text/event-stream")
	if n == 1 {
		const frame = "data: {\"error\":{\"message\":\"upstream stream idle timeout after 2m0s\",\"type\":\"upstream_error\"}}\n\ndata: [DONE]\n\n"
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Proto:         "HTTP/1.1",
			Header:        header,
			Body:          io.NopCloser(strings.NewReader(frame)),
			ContentLength: int64(len(frame)),
			Request:       req,
		}, nil
	}
	const success = `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`
	header.Set("Content-Type", "application/json")
	return &http.Response{
		StatusCode:    http.StatusOK,
		Status:        "200 OK",
		Proto:         "HTTP/1.1",
		Header:        header,
		Body:          io.NopCloser(strings.NewReader(success)),
		ContentLength: int64(len(success)),
		Request:       req,
	}, nil
}

func TestRunLoopResponsesStreamErrorRecovery(t *testing.T) {
	const success = `{"output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}`
	reasoningThenServerError := "event: response.reasoning_summary_text.delta\n" +
		"data: {\"delta\":\"Thinking about the step.\"}\n\n" +
		"data: {\"type\":\"error\",\"code\":\"server_error\",\"message\":\"The server had an error while processing your request.\",\"param\":null,\"sequence_number\":1}\n\n"
	partialThenOverloaded := "event: response.output_text.delta\n" +
		"data: {\"delta\":\"partial answer\"}\n\n" +
		"event: response.failed\n" +
		"data: {\"response\":{\"id\":\"resp-failed\",\"error\":{\"message\":\"provider overloaded\",\"code\":\"overloaded\"}}}\n\n"
	reasoningThenFilter := "event: response.reasoning_summary_text.delta\n" +
		"data: {\"delta\":\"Thinking.\"}\n\n" +
		"data: {\"type\":\"error\",\"code\":\"content_filter\",\"message\":\"blocked by content filter\"}\n\n"
	reasoningThenUnparsed := "event: response.reasoning_summary_text.delta\n" +
		"data: {\"delta\":\"Thinking.\"}\n\n" +
		"event: error\n" +
		"data: not-json\n\n"
	openedCallThenServerError := "event: response.output_item.added\n" +
		"data: {\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"bash\"}}\n\n" +
		"data: {\"type\":\"error\",\"code\":\"server_error\",\"message\":\"The server had an error while processing your request.\"}\n\n"
	finishedCallThenServerError := "event: response.output_item.added\n" +
		`data: {"output_index":0,"item":{"type":"function_call","call_id":"call_1","name":"bash","arguments":"{\"command\":\"pwd\"}"}}` + "\n\n" +
		"data: {\"type\":\"error\",\"code\":\"server_error\",\"message\":\"The server had an error while processing your request.\"}\n\n"
	reasoningThenCompletedFailed := "event: response.reasoning_summary_text.delta\n" +
		"data: {\"delta\":\"Thinking about the step.\"}\n\n" +
		"event: response.completed\n" +
		"data: {\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"The server had an error while processing your request.\"}}}\n\n"
	textThenCompletedFailed := "event: response.output_text.delta\n" +
		"data: {\"delta\":\"partial answer\"}\n\n" +
		"event: response.completed\n" +
		"data: {\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"The server had an error while processing your request.\"}}}\n\n"

	run := func(t *testing.T, firstFrame string, wantRetry bool) (*deliveryObserverCallbacks, *responsesStreamFailureTransport, LoopResult) {
		t.Helper()
		useLLMRetryBackoff(t, 200*time.Millisecond)
		transport := &responsesStreamFailureTransport{first: firstFrame, success: success}
		cb := &deliveryObserverCallbacks{
			containment: true,
			mockCallbacks: mockCallbacks{
				config:    corelib.MaclawLLMConfig{URL: "https://api.x.ai/v1", Model: "grok-4.7", WireAPI: "responses"},
				maxIter:   1,
				sysPrompt: "sys",
			},
		}
		result := RunLoop(cb, "test", nil, &http.Client{Transport: transport})
		transport.mu.Lock()
		n := len(transport.arrivals)
		gap := time.Duration(0)
		if n >= 2 {
			gap = transport.arrivals[1].Sub(transport.arrivals[0])
		}
		transport.mu.Unlock()
		if wantRetry {
			if result.Error != "" || result.Text != "done" {
				t.Fatalf("result=%+v, want the temporary stream failure to recover", result)
			}
			if n != 2 {
				t.Fatalf("requests=%d, want the failed stream plus one outer retry", n)
			}
			if gap < 150*time.Millisecond {
				t.Fatalf("retry gap %s, want the outer backoff rather than an immediate fallback", gap)
			}
			if len(cb.finishes) != 2 || cb.finishes[0] != ToolSurfaceTransportRejected || cb.finishes[1] != ToolSurfaceResponseConsumed {
				t.Fatalf("finishes=%#v, want transport rejection then a consumed retry", cb.finishes)
			}
		} else if n != 1 {
			t.Fatalf("requests=%d, want no resend", n)
		}
		return cb, transport, result
	}

	t.Run("reasoning only server_error", func(t *testing.T) {
		cb, _, _ := run(t, reasoningThenServerError, true)
		if strings.Contains(strings.Join(cb.tokens, ""), "done") {
			t.Fatalf("tokens=%q, the retry answer must not be appended to the failed stream", cb.tokens)
		}
	})
	t.Run("unparsed error event", func(t *testing.T) {
		run(t, reasoningThenUnparsed, true)
	})
	t.Run("opened tool call", func(t *testing.T) {
		run(t, openedCallThenServerError, true)
	})
	t.Run("finished tool call", func(t *testing.T) {
		cb, _, result := run(t, finishedCallThenServerError, false)
		if result.Error == "" || !strings.Contains(result.Error, "code=server_error") {
			t.Fatalf("result=%+v, want the stream error kept", result)
		}
		if len(cb.finishes) != 1 || cb.finishes[0] != ToolSurfaceAmbiguousDelivery {
			t.Fatalf("finishes=%#v, want the finished call kept as ambiguous delivery", cb.finishes)
		}
	})
	t.Run("partial answer", func(t *testing.T) {
		cb, _, result := run(t, partialThenOverloaded, false)
		if result.Error == "" || !strings.Contains(result.Error, "provider overloaded") {
			t.Fatalf("result=%+v, want the overloaded error kept", result)
		}
		if strings.Count(strings.Join(cb.tokens, ""), "partial answer") != 1 {
			t.Fatalf("tokens=%q, want the partial answer once", cb.tokens)
		}
		if len(cb.finishes) != 1 || cb.finishes[0] != ToolSurfaceAmbiguousDelivery {
			t.Fatalf("finishes=%#v, want the visible partial kept as ambiguous delivery", cb.finishes)
		}
	})
	t.Run("content filter", func(t *testing.T) {
		cb, _, result := run(t, reasoningThenFilter, false)
		if result.Error == "" || !strings.Contains(result.Error, "blocked by content filter") {
			t.Fatalf("result=%+v, want the permanent error", result)
		}
		if len(cb.finishes) != 1 || cb.finishes[0] == ToolSurfaceTransportRejected {
			t.Fatalf("finishes=%#v, a content filter must not look like a clean rejection", cb.finishes)
		}
	})
	t.Run("completed status failed", func(t *testing.T) {
		run(t, reasoningThenCompletedFailed, true)
	})
	t.Run("completed status failed after answer", func(t *testing.T) {
		cb, _, result := run(t, textThenCompletedFailed, false)
		if result.Error == "" || !strings.Contains(result.Error, "code=server_error") {
			t.Fatalf("result=%+v, want the failed status kept", result)
		}
		if len(cb.finishes) != 1 || cb.finishes[0] != ToolSurfaceAmbiguousDelivery {
			t.Fatalf("finishes=%#v, want the visible answer kept as ambiguous delivery", cb.finishes)
		}
	})
}

func TestRunLoopResponsesFailedJSONRetriesAgain(t *testing.T) {
	useLLMRetryBackoff(t, 200*time.Millisecond)
	const failed = `{"status":"failed","error":{"code":"server_error","message":"The server had an error while processing your request."},"output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"still thinking"}]}]}`
	const success = `{"output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}`
	first := "event: response.reasoning_summary_text.delta\n" +
		"data: {\"delta\":\"Thinking about the step.\"}\n\n" +
		"data: {\"type\":\"error\",\"code\":\"server_error\",\"message\":\"The server had an error while processing your request.\"}\n\n"
	transport := &responsesStreamFailureTransport{first: first, second: failed, success: success}
	cb := &deliveryObserverCallbacks{
		containment: true,
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: "https://api.x.ai/v1", Model: "grok-4.7", WireAPI: "responses"},
			maxIter:   1,
			sysPrompt: "sys",
		},
	}
	result := RunLoop(cb, "test", nil, &http.Client{Transport: transport})
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v, want the failed JSON retry to recover", result)
	}
	transport.mu.Lock()
	n := len(transport.arrivals)
	var gap1, gap2 time.Duration
	if n >= 3 {
		gap1 = transport.arrivals[1].Sub(transport.arrivals[0])
		gap2 = transport.arrivals[2].Sub(transport.arrivals[1])
	}
	transport.mu.Unlock()
	if n != 3 {
		t.Fatalf("requests=%d, want the stream, the failed JSON, then one more retry", n)
	}
	if gap1 < 150*time.Millisecond || gap2 < 150*time.Millisecond {
		t.Fatalf("gaps %s then %s, want the outer backoff both times", gap1, gap2)
	}
	if len(cb.finishes) != 3 || cb.finishes[0] != ToolSurfaceTransportRejected || cb.finishes[1] != ToolSurfaceTransportRejected || cb.finishes[2] != ToolSurfaceResponseConsumed {
		t.Fatalf("finishes=%#v, want two transport rejections then a consumed retry", cb.finishes)
	}
}

// responsesStreamFailureTransport answers the first Responses stream with one
// SSE body, then a normal non-stream Responses document.
type responsesStreamFailureTransport struct {
	mu       sync.Mutex
	arrivals []time.Time
	first    string
	second   string
	success  string
}

func (s *responsesStreamFailureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.arrivals = append(s.arrivals, time.Now())
	n := len(s.arrivals)
	first, second, success := s.first, s.second, s.success
	s.mu.Unlock()
	header := make(http.Header)
	body := success
	contentType := "application/json"
	if n == 1 {
		body = first
		contentType = "text/event-stream"
	} else if n == 2 && second != "" {
		body = second
	}
	header.Set("Content-Type", contentType)
	return &http.Response{
		StatusCode:    http.StatusOK,
		Status:        "200 OK",
		Proto:         "HTTP/1.1",
		Header:        header,
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}, nil
}

func TestRunLoopUnexpectedEOFUsesOuterRetry(t *testing.T) {
	useLLMRetryBackoff(t, 200*time.Millisecond)
	transport := &unexpectedEOFTransport{}
	cb := &unexpectedEOFRetryCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://api.example.test/v1", Model: "qax-codegen/Auto"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, &http.Client{Transport: transport})
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	transport.mu.Lock()
	got := append([]time.Time(nil), transport.arrivals...)
	transport.mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("requests=%d, want the dropped stream plus one outer retry", len(got))
	}
	if gap := got[1].Sub(got[0]); gap < 150*time.Millisecond {
		t.Fatalf("retry gap %s, want the outer backoff rather than an immediate fallback", gap)
	}
}

func TestRunLoopPartialUnexpectedEOFDoesNotRetry(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	transport := &unexpectedEOFTransport{partial: true}
	cb := &unexpectedEOFRetryCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://api.example.test/v1", Model: "qax-codegen/Auto"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, &http.Client{Transport: transport})
	if result.Error == "" || !strings.Contains(result.Error, "unexpected EOF") {
		t.Fatalf("result=%+v, want the partial stream error", result)
	}
	transport.mu.Lock()
	n := len(transport.arrivals)
	transport.mu.Unlock()
	if n != 1 {
		t.Fatalf("requests=%d, want no retry after visible stream output", n)
	}
}

func TestRunLoopReasoningOnlyUnexpectedEOFUsesOuterRetry(t *testing.T) {
	useLLMRetryBackoff(t, 200*time.Millisecond)
	transport := &unexpectedEOFTransport{reasoning: true}
	cb := &unexpectedEOFRetryCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://api.example.test/v1", Model: "qax-codegen/Auto"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, &http.Client{Transport: transport})
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v, want the thinking-only cut to recover", result)
	}
	transport.mu.Lock()
	got := append([]time.Time(nil), transport.arrivals...)
	transport.mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("requests=%d, want the dropped stream plus one outer retry", len(got))
	}
	if gap := got[1].Sub(got[0]); gap < 150*time.Millisecond {
		t.Fatalf("retry gap %s, want the outer backoff rather than an immediate fallback", gap)
	}
}

func TestRunLoopOuterRetryUsesFrozenSurfaceBeforeInputBreakdownObserver(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	wireDescriptions := make([]string, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		function, _ := payload.Tools[0]["function"].(map[string]interface{})
		description, _ := function["description"].(string)
		wireDescriptions = append(wireDescriptions, description)
		if requests.Add(1) == 1 {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	first := []map[string]interface{}{tooldef.BuildToolDef("retry_tool_first", "original first", map[string]interface{}{"type": "object"})}
	second := []map[string]interface{}{tooldef.BuildToolDef("retry_tool_second", "original second", map[string]interface{}{"type": "object"})}
	cb := &rotatingBreakdownMutatingCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}, rendered: [][]map[string]interface{}{first, second}}

	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" || cb.mutations != 2 {
		t.Fatalf("result=%+v mutations=%d", result, cb.mutations)
	}
	if got, want := wireDescriptions, []string{"original first", "original second"}; !slices.Equal(got, want) {
		t.Fatalf("wire descriptions=%v, want %v", got, want)
	}
}

func TestRunLoopOuterRetryFreezeFailureHasOneUncorrelatedIntegrityTerminal(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	cb := &retryFreezeFailureCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}}

	result := RunLoop(cb, "test", nil, server.Client())
	if !strings.Contains(result.Error, "surface_integrity_failure") {
		t.Fatalf("result=%+v", result)
	}
	if requests.Load() != 1 || cb.calls != 2 {
		t.Fatalf("requests=%d renders=%d, want the stream send and one failed retry render", requests.Load(), cb.calls)
	}
	var terminals []ToolSurfaceEvent
	for _, event := range cb.events {
		if event.Kind == ToolSurfaceEventTerminalReason {
			terminals = append(terminals, event)
		}
	}
	if len(terminals) != 2 {
		t.Fatalf("terminal events=%+v, want the stream predecessor plus the failed retry", terminals)
	}
	if predecessor := terminals[0]; predecessor.TerminalReason != ToolSurfaceTransportFailure || predecessor.PayloadDigest == "" {
		t.Fatalf("predecessor terminal=%+v", predecessor)
	}
	if terminal := terminals[1]; terminal.TerminalReason != ToolSurfaceIntegrityFailure || terminal.PayloadDigest != "" || terminal.AuditDigest != "" || terminal.ExpectedToolCount != 0 || terminal.ReplacementMode != "" || terminal.FailureKind != ToolSurfaceFailureIntegrity {
		t.Fatalf("retry freeze-failure terminal=%+v", terminal)
	}
}

func TestRunLoopOuterRetryRebuildsToolSurfaceInsteadOfReusingPredecessor(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	var surfaces [][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		names := make([]string, 0, len(payload.Tools))
		for _, definition := range payload.Tools {
			names = append(names, tooldef.Name(definition))
		}
		surfaces = append(surfaces, names)
		if requests.Add(1) == 1 {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	first := tooldef.BuildToolDef("predecessor_only", "first request", map[string]interface{}{"type": "object"})
	second := tooldef.BuildToolDef("successor_only", "retry request", map[string]interface{}{"type": "object"})
	cb := &rotatingReceiptSurfaceCallbacks{rotatingRequestSurfaceCallbacks: rotatingRequestSurfaceCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
		},
		rendered: [][]map[string]interface{}{{first}, {second}},
	}}

	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests=%d, want stream attempt plus retry", got)
	}
	if len(surfaces) != 2 {
		t.Fatalf("tool surfaces=%#v, want two requests", surfaces)
	}
	if got, want := surfaces, [][]string{{"predecessor_only"}, {"successor_only"}}; !slices.Equal(got[0], want[0]) || !slices.Equal(got[1], want[1]) {
		t.Fatalf("tool surfaces=%#v, want %#v", got, want)
	}
	if len(cb.receipts) != 2 || !cb.receipts[0].Verified || !cb.receipts[1].Verified || cb.receipts[0].PayloadDigest == cb.receipts[1].PayloadDigest {
		t.Fatalf("receipts=%#v, want two distinct verified request receipts", cb.receipts)
	}
}

func TestRunLoopIssuesSuccessorEpochBeforeReplacementRender(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	var surfaces [][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		names := make([]string, 0, len(payload.Tools))
		for _, definition := range payload.Tools {
			names = append(names, tooldef.Name(definition))
		}
		surfaces = append(surfaces, names)
		if requests.Add(1) == 1 {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &epochOrderedRequestSurfaceCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
		},
		rendered: [][]map[string]interface{}{
			{tooldef.BuildToolDef("predecessor_only", "first request", map[string]interface{}{"type": "object"})},
			{tooldef.BuildToolDef("successor_only", "second request", map[string]interface{}{"type": "object"})},
		},
	}

	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if got, want := surfaces, [][]string{{"predecessor_only"}, {"successor_only"}}; len(got) != len(want) || !slices.Equal(got[0], want[0]) || !slices.Equal(got[1], want[1]) {
		t.Fatalf("tool surfaces=%#v, want %#v", got, want)
	}
	if got, want := cb.renderedEpochs, []string{"epoch-0-1", "epoch-0-2"}; !slices.Equal(got, want) {
		t.Fatalf("renderer saw epochs=%v, want %v", got, want)
	}
	if !slices.Equal(cb.epochs, cb.renderedEpochs) {
		t.Fatalf("epoch issuance/render order diverged: issued=%v rendered=%v", cb.epochs, cb.renderedEpochs)
	}
}

func TestRunLoopFallbackIssuesSuccessorEpochBeforeReplacementRender(t *testing.T) {
	var requests atomic.Int64
	var surfaces [][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		names := make([]string, 0, len(payload.Tools))
		for _, definition := range payload.Tools {
			names = append(names, tooldef.Name(definition))
		}
		surfaces = append(surfaces, names)
		if requests.Add(1) == 1 {
			http.Error(w, "streaming format unsupported", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &epochOrderedRequestSurfaceCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
		},
		rendered: [][]map[string]interface{}{
			{tooldef.BuildToolDef("stream_predecessor_only", "stream request", map[string]interface{}{"type": "object"})},
			{tooldef.BuildToolDef("fallback_successor_only", "fallback request", map[string]interface{}{"type": "object"})},
		},
	}

	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if got, want := surfaces, [][]string{{"stream_predecessor_only"}, {"fallback_successor_only"}}; len(got) != len(want) || !slices.Equal(got[0], want[0]) || !slices.Equal(got[1], want[1]) {
		t.Fatalf("tool surfaces=%#v, want %#v", got, want)
	}
	if got, want := cb.renderedEpochs, []string{"epoch-0-1", "epoch-0-2"}; !slices.Equal(got, want) {
		t.Fatalf("renderer saw epochs=%v, want %v", got, want)
	}
	if !slices.Equal(cb.epochs, cb.renderedEpochs) {
		t.Fatalf("epoch issuance/render order diverged: issued=%v rendered=%v", cb.epochs, cb.renderedEpochs)
	}
}

func TestRunLoopReplanIssuesSuccessorEpochBeforeReplacementRender(t *testing.T) {
	var requests atomic.Int64
	var surfaces [][]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		names := make([]string, 0, len(payload.Tools))
		for _, definition := range payload.Tools {
			names = append(names, tooldef.Name(definition))
		}
		surfaces = append(surfaces, names)
		text := "discarded predecessor"
		if requests.Add(1) > 1 {
			text = "steered successor"
		}
		_, _ = io.WriteString(w, fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, text))
	}))
	defer server.Close()

	cb := &replanEpochOrderedRequestSurfaceCallbacks{epochOrderedRequestSurfaceCallbacks: epochOrderedRequestSurfaceCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
		},
		rendered: [][]map[string]interface{}{
			{tooldef.BuildToolDef("replan_predecessor_only", "predecessor request", map[string]interface{}{"type": "object"})},
			{tooldef.BuildToolDef("replan_successor_only", "successor request", map[string]interface{}{"type": "object"})},
		},
	}}

	result := RunLoop(cb, "test", nil, server.Client(), cb)
	if result.Error != "" || result.Text != "steered successor" {
		t.Fatalf("result=%+v", result)
	}
	if got, want := surfaces, [][]string{{"replan_predecessor_only"}, {"replan_successor_only"}}; len(got) != len(want) || !slices.Equal(got[0], want[0]) || !slices.Equal(got[1], want[1]) {
		t.Fatalf("tool surfaces=%#v, want %#v", got, want)
	}
	if got, want := cb.renderedEpochs, []string{"epoch-0-1", "epoch-0-2"}; !slices.Equal(got, want) {
		t.Fatalf("renderer saw epochs=%v, want %v", got, want)
	}
	if !slices.Equal(cb.epochs, cb.renderedEpochs) {
		t.Fatalf("epoch issuance/render order diverged: issued=%v rendered=%v", cb.epochs, cb.renderedEpochs)
	}
	if len(cb.receipts) != 2 || !cb.receipts[0].Verified || !cb.receipts[1].Verified || cb.receipts[0].PayloadDigest == cb.receipts[1].PayloadDigest {
		t.Fatalf("receipts=%#v, want distinct verified predecessor/successor receipts", cb.receipts)
	}
}

func TestRunLoopRequestOwnerDisablesHiddenOpenAICompatibilityRetries(t *testing.T) {
	var requests atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		requests.Add(1)
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"compat reject"}}`)),
		}, nil
	})}
	actualTool := tooldef.BuildToolDef("actual_request_tool", "small", map[string]interface{}{"type": "object"})
	cb := &requestSurfaceBreakdownCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "http://codegen.qianxin-inc.cn/api/v1", Model: "qax-codegen/Auto", ProviderName: "CodeGen"}, maxIter: 1, sysPrompt: "sys",
	}, rendered: []map[string]interface{}{actualTool}}
	result := RunLoop(cb, "test", nil, client)
	if result.Error == "" {
		t.Fatalf("result=%+v, want compat failure", result)
	}
	// CodeGen's first request is already the buffered completion. A rejected
	// body does not grow a same-wire successor, and the SDK does not add a
	// tool-less or compact request inside that call.
	if got := requests.Load(); got != 1 {
		t.Fatalf("requests=%d, want the one buffered completion", got)
	}
	if got := len(cb.breakdown); got != 1 {
		t.Fatalf("breakdowns=%d, want one record for the owned request", got)
	}
}

func TestRunLoopReportsNormallyConsumedToolSurfaceAttempt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &deliveryObserverCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if len(cb.starts) != 1 || len(cb.finishes) != 1 || cb.finishes[0] != ToolSurfaceResponseConsumed {
		t.Fatalf("starts=%#v finishes=%#v", cb.starts, cb.finishes)
	}
}

func TestRunLoopReportsEmptyChoicesAsConsumedBeforeAbandoningSurface(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	defer server.Close()

	cb := &deliveryObserverCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "LLM returned no choices" {
		t.Fatalf("result=%+v", result)
	}
	if len(cb.starts) != 1 || len(cb.finishes) != 1 || cb.finishes[0] != ToolSurfaceResponseConsumed {
		t.Fatalf("starts=%#v finishes=%#v", cb.starts, cb.finishes)
	}
}

func TestRunLoopEmptyAssistantTurnRetiresSurfaceBeforeRecovery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	cb := &receiptObservingCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	var terminals []ToolSurfaceDisposition
	for _, event := range cb.events {
		if event.Kind == ToolSurfaceEventTerminalReason {
			terminals = append(terminals, event.TerminalReason)
		}
	}
	if result.Error != "max iterations reached" || !slices.Equal(terminals, []ToolSurfaceDisposition{ToolSurfaceResponseAbandoned}) {
		t.Fatalf("result=%+v terminals=%#v", result, terminals)
	}
}

func TestRunLoopAmbiguousDeliveryContainmentRetriesGatewayFailure(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &deliveryObserverCallbacks{
		containment: true,
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
		},
	}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v, want the 502 to recover after backoff", result)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests=%d, want the gateway rejection plus one backoff retry", requests.Load())
	}
	if len(cb.finishes) != 2 || cb.finishes[0] != ToolSurfaceTransportRejected || cb.finishes[1] != ToolSurfaceResponseConsumed {
		t.Fatalf("finishes=%#v, want transport rejection then a consumed retry", cb.finishes)
	}
}

type retryLeaseParkingCallbacks struct {
	deliveryObserverCallbacks
	mu     sync.Mutex
	events []string
}

func (m *retryLeaseParkingCallbacks) ParkLLMRetry() {
	m.mu.Lock()
	m.events = append(m.events, "park")
	m.mu.Unlock()
}

func (m *retryLeaseParkingCallbacks) ResumeLLMRetry(context.Context) error {
	m.mu.Lock()
	m.events = append(m.events, "resume")
	m.mu.Unlock()
	return nil
}

func (m *retryLeaseParkingCallbacks) snapshot() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.events...)
}

func TestRunLoopParksRetryLeaseOnlyDuringBackoff(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &retryLeaseParkingCallbacks{deliveryObserverCallbacks: deliveryObserverCallbacks{
		containment: true,
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
		},
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if got, want := cb.snapshot(), []string{"park", "resume"}; !slices.Equal(got, want) {
		t.Fatalf("lease events=%v, want park then resume around the single backoff", got)
	}
}

type cancelDuringRetryParkingCallbacks struct {
	retryLeaseParkingCallbacks
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

func (m *cancelDuringRetryParkingCallbacks) LLMRequestContext(int) (context.Context, func(error), error) {
	return m.ctx, func(error) {}, nil
}

func (m *cancelDuringRetryParkingCallbacks) OnProgress(text string) {
	if strings.Contains(text, "秒后重试") {
		m.once.Do(func() { m.cancel() })
	}
}

func TestRunLoopCancelDuringRetryBackoffDoesNotResumeLease(t *testing.T) {
	useLLMRetryBackoff(t, 2*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
	}))
	defer server.Close()

	cb := &cancelDuringRetryParkingCallbacks{
		retryLeaseParkingCallbacks: retryLeaseParkingCallbacks{deliveryObserverCallbacks: deliveryObserverCallbacks{
			containment: true,
			mockCallbacks: mockCallbacks{
				config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
			},
		}},
		ctx:    ctx,
		cancel: cancel,
	}
	started := time.Now()
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "cancelled during LLM retry" {
		t.Fatalf("result=%+v", result)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("requests=%d, want no send after the parked backoff was cancelled", got)
	}
	if got, want := cb.snapshot(), []string{"park"}; !slices.Equal(got, want) {
		t.Fatalf("lease events=%v, want the slot parked and not resumed after cancel", got)
	}
	if elapsed := time.Since(started); elapsed >= time.Second {
		t.Fatalf("cancel waited out the backoff: %s", elapsed)
	}
}

// steerDuringRetryResumeCallbacks raises a replan while the parked slot is
// being taken back, and cancels the operation the way LoopContext.RequestReplan
// does. The retry must continue the turn instead of reporting a user stop.
type steerDuringRetryResumeCallbacks struct {
	retryLeaseParkingCallbacks
	ctx      context.Context
	cancel   context.CancelFunc
	armed    atomic.Bool
	reports  atomic.Int32
	contexts atomic.Int32
}

func (m *steerDuringRetryResumeCallbacks) LLMRequestContext(int) (context.Context, func(error), error) {
	if m.contexts.Add(1) == 1 {
		return m.ctx, func(error) {}, nil
	}
	return context.Background(), func(error) {}, nil
}

func (m *steerDuringRetryResumeCallbacks) LLMReplanRequested() bool {
	if !m.armed.Load() {
		return false
	}
	return m.reports.Add(1) <= 2
}

func (m *steerDuringRetryResumeCallbacks) ResumeLLMRetry(context.Context) error {
	if m.armed.CompareAndSwap(false, true) {
		m.cancel()
		return context.Canceled
	}
	return nil
}

func TestRunLoopSteerDuringRetryResumeContinuesTheTurn(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &steerDuringRetryResumeCallbacks{
		retryLeaseParkingCallbacks: retryLeaseParkingCallbacks{deliveryObserverCallbacks: deliveryObserverCallbacks{
			containment: true,
			mockCallbacks: mockCallbacks{
				config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
			},
		}},
		ctx:    ctx,
		cancel: cancel,
	}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v, want the steer to continue the turn", result)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("requests=%d, want the failed attempt plus the steered continuation", got)
	}
}

func TestRunLoopAmbiguousDeliveryContainmentStopsAfterExponentialBudget(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
	}))
	defer server.Close()

	cb := &deliveryObserverCallbacks{
		containment: true,
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
		},
	}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error == "" || !strings.Contains(result.Error, "502") {
		t.Fatalf("result=%+v, want the gateway error after the exponential budget", result)
	}
	// The first send plus one retry per exponential step. The flat tail
	// must not keep resending this prompt.
	if got, want := requests.Load(), int64(maxLLMRetries+1); got != want {
		t.Fatalf("requests=%d, want %d", got, want)
	}
	if len(cb.finishes) != maxLLMRetries+1 {
		t.Fatalf("finishes=%#v", cb.finishes)
	}
	for i, finish := range cb.finishes {
		if finish != ToolSurfaceTransportRejected {
			t.Fatalf("finish %d = %s, want transport rejection", i, finish)
		}
	}
}

func TestRunLoopAmbiguousDeliveryContainmentStillBlocksClientErrors(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "missing", http.StatusNotFound)
	}))
	defer server.Close()

	cb := &deliveryObserverCallbacks{
		containment: true,
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
		},
	}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error == "" {
		t.Fatalf("result=%+v, want a terminal client error", result)
	}
	if requests.Load() != 1 {
		t.Fatalf("requests=%d, containment must not retry a non-transient client error", requests.Load())
	}
	if len(cb.finishes) != 1 || cb.finishes[0] != ToolSurfaceAmbiguousDelivery {
		t.Fatalf("finishes=%#v", cb.finishes)
	}
}

func TestRunLoopReportsAmbiguousPredecessorBeforeGenericFallback(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			http.Error(w, "upstream failure", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &deliveryObserverCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests=%d, want streaming predecessor plus outer retry", requests.Load())
	}
	if len(cb.starts) != 2 || len(cb.finishes) != 2 || cb.finishes[0] != ToolSurfaceAmbiguousDelivery || cb.finishes[1] != ToolSurfaceResponseConsumed {
		t.Fatalf("starts=%#v finishes=%#v", cb.starts, cb.finishes)
	}
}
func (m *mockCallbacks) IsToolAllowed(name string) bool {
	if m.allowed == nil {
		return true
	}
	return m.allowed[name]
}
func (m *mockCallbacks) IsToolCallAllowed(name, argsJSON string) (bool, string) {
	_ = argsJSON
	if m.callAllowed == nil {
		return true, ""
	}
	if m.callAllowed[name] {
		return true, ""
	}
	return false, m.callReason
}
func (m *mockCallbacks) OnToken(delta string)     { m.tokens = append(m.tokens, delta) }
func (m *mockCallbacks) OnProgress(text string)   {}
func (m *mockCallbacks) OnToolCall(name string)   { m.toolEvents = append(m.toolEvents, name) }
func (m *mockCallbacks) OnToolResult(name string) {}
func (m *mockCallbacks) ShouldStop() bool         { return m.stopped }

type contextProviderCallbacks struct {
	*mockCallbacks
	started  int32
	finished int32
}

type replanCallbacks struct {
	*mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
	contexts        atomic.Int32
	finished        atomic.Int32
	newRounds       atomic.Int32
}

// residentBeltSteerCallbacks models the coding compatibility belt: tools stay
// listed for the whole turn, and only an ambiguous delivery removes them.
// A host steer after a successful bash must leave bash callable.
type residentBeltSteerCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
	quarantined     atomic.Bool
	finishes        []ToolSurfaceDeliveryState
	mu              sync.Mutex
	cancel          context.CancelFunc
}

type finalizationRaceCallbacks struct {
	*mockCallbacks
	DefaultLoopHooks
	finalizeCalls atomic.Int32
	steerPending  atomic.Bool
}

type retryBackoffReplanCallbacks struct {
	*mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
	contexts        atomic.Int32
}

// operationCancelReplanCallbacks matches the desktop steer path: RequestReplan
// both advances the revision and cancels the current LLM operation context.
type operationCancelReplanCallbacks struct {
	*mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
	contexts        atomic.Int32
	mu              sync.Mutex
	cancel          context.CancelFunc
}

type retryBackoffStopCallbacks struct {
	*deliveryObserverCallbacks
	requests atomic.Int32
}

type toolCommitReplanCallbacks struct {
	*mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
	finalChecks     atomic.Int32
}

func (m *toolCommitReplanCallbacks) LLMReplanRequested() bool {
	if m.finalChecks.Add(1) == 3 && m.revision.Load() == m.requestRevision.Load() {
		m.steerPending.Store(true)
		m.revision.Add(1)
	}
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *toolCommitReplanCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	m.requestRevision.Store(m.revision.Load())
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "do not run the stale tool"})
}

func (m *retryBackoffReplanCallbacks) LLMRequestContext(int) (context.Context, func(error), error) {
	m.requestRevision.Store(m.revision.Load())
	m.contexts.Add(1)
	return context.Background(), func(error) {}, nil
}

func (m *retryBackoffReplanCallbacks) LLMReplanRequested() bool {
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *retryBackoffReplanCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "steer during retry backoff"})
}

func (m *operationCancelReplanCallbacks) LLMRequestContext(int) (context.Context, func(error), error) {
	m.requestRevision.Store(m.revision.Load())
	m.contexts.Add(1)
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.cancel = cancel
	m.mu.Unlock()
	return ctx, func(error) { cancel() }, nil
}

func (m *operationCancelReplanCallbacks) LLMReplanRequested() bool {
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *operationCancelReplanCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "steer during operation cancel"})
}

func (m *operationCancelReplanCallbacks) steer() {
	m.steerPending.Store(true)
	m.revision.Add(1)
	m.mu.Lock()
	cancel := m.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *retryBackoffStopCallbacks) ShouldStop() bool {
	return m.requests.Load() > 0
}

func (m *finalizationRaceCallbacks) TryFinalizeLLMResponse() bool {
	if m.finalizeCalls.Add(1) == 1 {
		m.steerPending.Store(true)
		return false
	}
	return true
}

func (m *finalizationRaceCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "late steering won finalization race"})
}

func (m *replanCallbacks) LLMRequestContext(iteration int) (context.Context, func(error), error) {
	_ = iteration
	revision := m.revision.Load()
	m.requestRevision.Store(revision)
	m.contexts.Add(1)
	ctx, cancel := context.WithCancel(context.Background())
	if revision == 0 {
		m.steerPending.Store(true)
		m.revision.Add(1)
		cancel()
	}
	return ctx, func(error) {
		cancel()
		m.finished.Add(1)
	}, nil
}

func (m *replanCallbacks) LLMReplanRequested() bool {
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *replanCallbacks) OnLLMNewRound() { m.newRounds.Add(1) }

func (m *replanCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "use SQLite instead"})
}

func (m *residentBeltSteerCallbacks) ContainToolSurfaceAmbiguousDelivery() bool { return true }

func (m *residentBeltSteerCallbacks) OnToolSurfaceAttemptStarted(ToolCallExecutionContext) {}

func (m *residentBeltSteerCallbacks) OnToolSurfaceAttemptFinished(_ ToolCallExecutionContext, delivery ToolSurfaceDeliveryState) {
	m.finishes = append(m.finishes, delivery)
	if delivery == ToolSurfaceAmbiguousDelivery {
		m.quarantined.Store(true)
	}
}

func (m *residentBeltSteerCallbacks) BuildTools(string) []map[string]interface{} {
	if m.quarantined.Load() {
		return nil
	}
	return []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})}
}

func (m *residentBeltSteerCallbacks) LLMRequestContext(int) (context.Context, func(error), error) {
	revision := m.revision.Load()
	m.requestRevision.Store(revision)
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.cancel = cancel
	m.mu.Unlock()
	return ctx, func(error) { cancel() }, nil
}

// steer matches a guide launch: the revision advances, then the in-flight
// model request is cancelled. The replacement text is appended on the next
// TransformConversation.
func (m *residentBeltSteerCallbacks) steer() {
	m.steerPending.Store(true)
	m.revision.Add(1)
	m.mu.Lock()
	cancel := m.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *residentBeltSteerCallbacks) LLMReplanRequested() bool {
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *residentBeltSteerCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "button handling was normal"})
}

type stopAfterFirstToolCallbacks struct {
	*mockCallbacks
}

type projectingCallbacks struct {
	*mockCallbacks
	rawSeen       string
	projectedSeen string
}

// escalatingToolCallbacks models a host that starts a turn on a lightweight
// route and switches to a reasoning route as soon as the model uses a tool.
// It records the config observed at each actual request boundary.
type escalatingToolCallbacks struct {
	*mockCallbacks
	requestContexts  []int
	projectedContext int
	refreshes        int
}

type countingEscalatingToolCallbacks struct {
	*mockCallbacks
	DefaultLoopHooks
	escalations int
	refreshes   int
	executed    int
}

type perToolSurfaceRefreshCallbacks struct {
	*mockCallbacks
	refreshed []string
}

type postCommitSurfaceRefreshCallbacks struct {
	*mockCallbacks
	DefaultLoopHooks
	committed       bool
	refreshed       []string
	buildToolsCalls int
}

type toolBatchCommitCallbacks struct {
	DefaultLoopHooks
	batches   [][]ConversationEntry
	metas     []ToolBatchMetadata
	starts    []ToolBatchMetadata
	fail      bool
	failStart bool
	abandons  []ToolBatchMetadata
}

func (m *toolBatchCommitCallbacks) OnToolBatchStarting(delta []ConversationEntry, meta ToolBatchMetadata) error {
	if len(delta) != 1 || delta[0].Role != "assistant" || !entryHasToolCalls(delta[0]) {
		return fmt.Errorf("pre-execution checkpoint did not receive a complete assistant tool-call declaration: %#v", delta)
	}
	m.starts = append(m.starts, meta)
	if m.failStart {
		return fmt.Errorf("disk unavailable")
	}
	return nil
}

func (m *toolBatchCommitCallbacks) OnToolBatchAbandoned(meta ToolBatchMetadata) {
	m.abandons = append(m.abandons, meta)
}

func (m *toolBatchCommitCallbacks) OnToolBatchCommitted(delta []ConversationEntry, meta ToolBatchMetadata) error {
	m.batches = append(m.batches, append([]ConversationEntry(nil), delta...))
	m.metas = append(m.metas, meta)
	if m.fail {
		return fmt.Errorf("disk unavailable")
	}
	return nil
}

func (m *projectingCallbacks) OnToolExecuted(name, argsJSON, result string, success bool) {
	_ = name
	_ = argsJSON
	_ = success
	m.rawSeen = result
}

func (m *projectingCallbacks) TransformConversation([]interface{}) []interface{} { return nil }
func (m *projectingCallbacks) OnEmptyResponse(int) bool                          { return false }

func (m *projectingCallbacks) ProjectToolResult(name string, result ToolExecutionResult) string {
	_ = name
	m.projectedSeen = result.Result
	return "MODEL_PREVIEW_WITH_HANDLE"
}

func (m *escalatingToolCallbacks) EscalateAfterToolExecution(string) {
	m.config.ContextLength = 400_000
	m.config.TimeoutSec = corelib.MaxAgentTimeoutSec
}

func (m *escalatingToolCallbacks) LLMRequestContext(int) (context.Context, func(error), error) {
	m.requestContexts = append(m.requestContexts, m.config.EffectiveContextTokens())
	return context.Background(), func(error) {}, nil
}

func (m *escalatingToolCallbacks) ProjectToolResult(_ string, result ToolExecutionResult) string {
	m.projectedContext = m.config.EffectiveContextTokens()
	return result.Result
}

func (m *escalatingToolCallbacks) RefreshAfterToolExecution(string) bool {
	m.refreshes++
	m.sysPrompt = "REASONING SYSTEM"
	m.tools = []map[string]interface{}{tooldef.BuildToolDef("read_document", "Read", map[string]interface{}{"type": "object"}), tooldef.BuildToolDef("bash", "Run", map[string]interface{}{"type": "object"})}
	return true
}

func (m *countingEscalatingToolCallbacks) EscalateAfterToolExecution(string) {
	m.escalations++
}

func (m *countingEscalatingToolCallbacks) OnToolExecuted(string, string, string, bool) {
	m.executed++
}

func (m *countingEscalatingToolCallbacks) RefreshAfterToolExecution(string) bool {
	m.refreshes++
	return false
}

func (m *perToolSurfaceRefreshCallbacks) RefreshAfterToolExecution(name string) bool {
	m.refreshed = append(m.refreshed, name)
	if len(m.refreshed) == 2 {
		m.tools = []map[string]interface{}{tooldef.BuildToolDef("after_batch", "After batch", map[string]interface{}{"type": "object"})}
	}
	return name == "second"
}

func (m *postCommitSurfaceRefreshCallbacks) OnToolBatchCommitted([]ConversationEntry, ToolBatchMetadata) error {
	m.committed = true
	m.tools = []map[string]interface{}{tooldef.BuildToolDef("after_commit", "After commit", map[string]interface{}{"type": "object"})}
	return nil
}

func (m *postCommitSurfaceRefreshCallbacks) RefreshAfterToolExecution(name string) bool {
	if !m.committed {
		panic("tool surface refresh ran before the tool batch committed")
	}
	m.refreshed = append(m.refreshed, name)
	return true
}

func (m *postCommitSurfaceRefreshCallbacks) BuildTools(userText string) []map[string]interface{} {
	m.buildToolsCalls++
	return m.mockCallbacks.BuildTools(userText)
}

func (m *stopAfterFirstToolCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	result := m.mockCallbacks.ExecuteToolStructured(name, args)
	if len(m.toolCalls) == 1 {
		m.stopped = true
	}
	return result
}

// budgetStopCallbacks trips EarlyStop after the first LLM usage charge.
type budgetStopCallbacks struct {
	*mockCallbacks
	usageRounds int
	earlyAfter  int  // stop after this many OnLLMUsage calls
	cleanStop   bool // return an empty errCode: clean completion, not an error
}

func (m *budgetStopCallbacks) OnLLMUsage(model string, inputTokens, outputTokens int) {
	_ = model
	_ = inputTokens
	_ = outputTokens
	m.usageRounds++
}

func (m *budgetStopCallbacks) EarlyStop() (bool, string, string) {
	if m.usageRounds >= m.earlyAfter && m.earlyAfter > 0 {
		if m.cleanStop {
			return true, "", ""
		}
		return true, "daily_llm_budget_exceeded", "budget test stop"
	}
	return false, "", ""
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func (m *contextProviderCallbacks) LLMRequestContext(iteration int) (context.Context, func(error), error) {
	if iteration != 0 {
		return nil, nil, fmt.Errorf("unexpected iteration %d", iteration)
	}
	atomic.AddInt32(&m.started, 1)
	return context.WithValue(context.Background(), "loop-test-context", "ok"), func(error) {
		atomic.AddInt32(&m.finished, 1)
	}, nil
}

func responsesInputHasType(input []interface{}, typ string) bool {
	for _, item := range input {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if m["type"] == typ {
			return true
		}
	}
	return false
}

func TestRunLoop_UsesHostLLMRequestContext(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got := r.Context().Value("loop-test-context"); got != "ok" {
			return nil, fmt.Errorf("request context marker = %#v, want ok", got)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"done"}}]}`)),
		}, nil
	})}

	cb := &contextProviderCallbacks{mockCallbacks: &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	result := RunLoop(cb, "hi", nil, client)
	if result.Error != "" || strings.TrimSpace(result.Text) != "done" {
		t.Fatalf("RunLoop result = %+v, want done without error", result)
	}
	if atomic.LoadInt32(&cb.started) != 1 || atomic.LoadInt32(&cb.finished) != 1 {
		t.Fatalf("context lifecycle started=%d finished=%d, want 1/1", cb.started, cb.finished)
	}
}

func TestRunLoop_ReplanReplacesCancelledRequestWithoutSpendingIteration(t *testing.T) {
	var requests atomic.Int32
	var sawSteer atomic.Bool
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		for _, msg := range req.Messages {
			if msg["role"] == "user" && strings.Contains(fmt.Sprint(msg["content"]), "use SQLite instead") {
				sawSteer.Store(true)
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"switched to SQLite"}}]}`)),
		}, nil
	})}

	cb := &replanCallbacks{mockCallbacks: &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	result := RunLoop(cb, "build a database", nil, client, cb)
	if result.Error != "" || result.Text != "switched to SQLite" {
		t.Fatalf("RunLoop result = %+v, want replacement response", result)
	}
	if requests.Load() != 2 {
		t.Fatalf("HTTP requests = %d, want cancelled attempt plus replacement", requests.Load())
	}
	if cb.contexts.Load() != 2 || cb.finished.Load() != 2 {
		t.Fatalf("context lifecycle started=%d finished=%d, want 2/2", cb.contexts.Load(), cb.finished.Load())
	}
	// Every LLM request notifies, including the first: the cancelled attempt
	// and its steer replacement each count as one round notification.
	if cb.newRounds.Load() != 2 {
		t.Fatalf("new-round notifications = %d, want 2", cb.newRounds.Load())
	}
	if !sawSteer.Load() {
		t.Fatal("replacement request did not include live steering")
	}
}

func TestRunLoop_HostSteerKeepsResidentToolAfterPriorSuccess(t *testing.T) {
	var steerSurfaces [][]string
	var requests atomic.Int32
	cb := &residentBeltSteerCallbacks{mockCallbacks: mockCallbacks{
		config:      corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:     3,
		sysPrompt:   "sys",
		toolResult:  "command exited with code 0",
		toolOutcome: ToolExecutionOutcomeOK,
	}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if requests.Add(1) == 2 {
			// The guide launch arrives while this model request is in flight.
			// Raising the replan flag and failing the transport is the delivery
			// RunLoop classifies. The stream context is detached from the host
			// cancel until its watcher runs, so the transport returns that cancel
			// directly.
			cb.steer()
			return nil, context.Canceled
		}
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
			Tools    []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		sawSteer := false
		toolResults := 0
		for _, msg := range req.Messages {
			if msg["role"] == "tool" {
				toolResults++
			}
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				sawSteer = true
			}
		}
		if sawSteer {
			names := make([]string, 0, len(req.Tools))
			for _, def := range req.Tools {
				fn, _ := def["function"].(map[string]interface{})
				names = append(names, fmt.Sprint(fn["name"]))
			}
			steerSurfaces = append(steerSurfaces, names)
		}
		if sawSteer && toolResults >= 2 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`)),
			}, nil
		}
		callID := "call_bash_1"
		if toolResults >= 1 {
			callID = "call_bash_2"
		}
		body := fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":%q,"type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}}]},"finish_reason":"tool_calls"}]}`, callID)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want flashed", result)
	}
	if !slices.Equal(cb.toolCalls, []string{"bash", "bash"}) {
		t.Fatalf("executed tools = %#v, want bash before and after the steer", cb.toolCalls)
	}
	if cb.quarantined.Load() {
		t.Fatal("host steer quarantined the resident belt")
	}
	if !slices.Equal(cb.finishes, []ToolSurfaceDeliveryState{
		ToolSurfaceResponseConsumed,
		ToolSurfaceHostSteered,
		ToolSurfaceResponseConsumed,
		ToolSurfaceResponseConsumed,
	}) {
		t.Fatalf("attempt deliveries = %#v", cb.finishes)
	}
	if len(steerSurfaces) < 2 {
		t.Fatalf("steer requests = %d, want the replacement bash call and the final answer", len(steerSurfaces))
	}
	for i, names := range steerSurfaces {
		if !slices.Contains(names, "bash") {
			t.Fatalf("steer request %d tools = %v, want resident bash", i, names)
		}
	}
	for _, entry := range result.HistoryDelta {
		if strings.Contains(fmt.Sprint(entry.Content), "already ran successfully") {
			t.Fatalf("history treated resident bash as a consumed grant: %#v", entry)
		}
	}
}

func TestRunLoop_HostSteerDiscardsCompletedResponseAndKeepsResidentTool(t *testing.T) {
	var steerSurfaces [][]string
	var requests atomic.Int32
	cb := &residentBeltSteerCallbacks{mockCallbacks: mockCallbacks{
		config:      corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:     3,
		sysPrompt:   "sys",
		toolResult:  "command exited with code 0",
		toolOutcome: ToolExecutionOutcomeOK,
	}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
			Tools    []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		sawSteer := false
		toolResults := 0
		for _, msg := range req.Messages {
			if msg["role"] == "tool" {
				toolResults++
			}
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				sawSteer = true
			}
		}
		if sawSteer {
			names := make([]string, 0, len(req.Tools))
			for _, def := range req.Tools {
				fn, _ := def["function"].(map[string]interface{})
				names = append(names, fmt.Sprint(fn["name"]))
			}
			steerSurfaces = append(steerSurfaces, names)
		}
		if sawSteer && toolResults >= 2 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`)),
			}, nil
		}
		// The guide lands as this response is already complete. The tool call in
		// this body belongs to the discarded attempt and must not run.
		if n == 2 {
			cb.steer()
		}
		callID := "call_bash_1"
		if toolResults >= 1 {
			callID = "call_bash_2"
		}
		body := fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":%q,"type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}}]},"finish_reason":"tool_calls"}]}`, callID)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want flashed", result)
	}
	if requests.Load() != 4 {
		t.Fatalf("HTTP requests = %d, want the discarded completion plus two later rounds", requests.Load())
	}
	if !slices.Equal(cb.toolCalls, []string{"bash", "bash"}) {
		t.Fatalf("executed tools = %#v, want the discarded response's bash not to run", cb.toolCalls)
	}
	if cb.quarantined.Load() {
		t.Fatal("completed response discarded by a host steer quarantined the resident belt")
	}
	if !slices.Equal(cb.finishes, []ToolSurfaceDeliveryState{
		ToolSurfaceResponseConsumed,
		ToolSurfaceHostSteered,
		ToolSurfaceResponseConsumed,
		ToolSurfaceResponseConsumed,
	}) {
		t.Fatalf("attempt deliveries = %#v", cb.finishes)
	}
	if len(steerSurfaces) < 2 {
		t.Fatalf("steer requests = %d, want the replacement bash call and the final answer", len(steerSurfaces))
	}
	for i, names := range steerSurfaces {
		if !slices.Contains(names, "bash") {
			t.Fatalf("steer request %d tools = %v, want resident bash", i, names)
		}
	}
	for _, entry := range result.HistoryDelta {
		if strings.Contains(fmt.Sprint(entry.Content), "already ran successfully") {
			t.Fatalf("history treated resident bash as a consumed grant: %#v", entry)
		}
	}
}

func TestRunLoop_HostSteerDiscardsRetryResponseAndKeepsResidentTool(t *testing.T) {
	var steerSurfaces [][]string
	var requests atomic.Int32
	cb := &residentBeltSteerCallbacks{mockCallbacks: mockCallbacks{
		config:      corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:     3,
		sysPrompt:   "sys",
		toolResult:  "command exited with code 0",
		toolOutcome: ToolExecutionOutcomeOK,
	}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		if n == 2 {
			return &http.Response{
				StatusCode: http.StatusBadGateway,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("bad gateway")),
			}, nil
		}
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
			Tools    []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		sawSteer := false
		toolResults := 0
		for _, msg := range req.Messages {
			if msg["role"] == "tool" {
				toolResults++
			}
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				sawSteer = true
			}
		}
		if sawSteer {
			names := make([]string, 0, len(req.Tools))
			for _, def := range req.Tools {
				fn, _ := def["function"].(map[string]interface{})
				names = append(names, fmt.Sprint(fn["name"]))
			}
			steerSurfaces = append(steerSurfaces, names)
		}
		if sawSteer && toolResults >= 2 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`)),
			}, nil
		}
		// The gateway retry completed after the guide was accepted. Its tool
		// call belongs to the discarded attempt.
		if n == 3 {
			cb.steer()
		}
		callID := "call_bash_1"
		if toolResults >= 1 {
			callID = "call_bash_2"
		}
		body := fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":%q,"type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}}]},"finish_reason":"tool_calls"}]}`, callID)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want flashed", result)
	}
	if requests.Load() != 5 {
		t.Fatalf("HTTP requests = %d, want the 502, the discarded retry, and two later rounds", requests.Load())
	}
	if !slices.Equal(cb.toolCalls, []string{"bash", "bash"}) {
		t.Fatalf("executed tools = %#v, want the retry response's bash not to run", cb.toolCalls)
	}
	if cb.quarantined.Load() {
		t.Fatal("host steer during a gateway retry quarantined the resident belt")
	}
	if !slices.Equal(cb.finishes, []ToolSurfaceDeliveryState{
		ToolSurfaceResponseConsumed,
		ToolSurfaceTransportRejected,
		ToolSurfaceHostSteered,
		ToolSurfaceResponseConsumed,
		ToolSurfaceResponseConsumed,
	}) {
		t.Fatalf("attempt deliveries = %#v", cb.finishes)
	}
	if len(steerSurfaces) < 2 {
		t.Fatalf("steer requests = %d, want the replacement bash call and the final answer", len(steerSurfaces))
	}
	for i, names := range steerSurfaces {
		if !slices.Contains(names, "bash") {
			t.Fatalf("steer request %d tools = %v, want resident bash", i, names)
		}
	}
	for _, entry := range result.HistoryDelta {
		if strings.Contains(fmt.Sprint(entry.Content), "already ran successfully") {
			t.Fatalf("history treated resident bash as a consumed grant: %#v", entry)
		}
	}
}

// steerMidBatchCallbacks accepts the guide only after the response has been
// consumed and the tool loop has started. Twelve skipped bash calls are the
// same-tool hard stop; they must not end the turn.
type steerMidBatchCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	revision           atomic.Int64
	requestRevision    atomic.Int64
	steerPending       atomic.Bool
	responseSeen       atomic.Bool
	postResponseChecks atomic.Int32
}

func (m *steerMidBatchCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})}
}

func (m *steerMidBatchCallbacks) LLMReplanRequested() bool {
	if m.responseSeen.Load() && m.postResponseChecks.Add(1) == 4 {
		m.steerPending.Store(true)
		m.revision.Add(1)
	}
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *steerMidBatchCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	m.requestRevision.Store(m.revision.Load())
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "button handling was normal"})
}

func TestRunLoop_HostSteerMidBatchDoesNotHardStopResidentTool(t *testing.T) {
	const skippedBashCalls = 12
	cb := &steerMidBatchCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	var calls strings.Builder
	for i := 0; i < skippedBashCalls; i++ {
		if i > 0 {
			calls.WriteString(",")
		}
		fmt.Fprintf(&calls, `{"id":"call_bash_%d","type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}}`, i)
	}
	batch := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[` + calls.String() + `]},"finish_reason":"tool_calls"}]}`
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := batch
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
				break
			}
		}
		cb.responseSeen.Store(true)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want the steered continuation", result)
	}
	if len(cb.toolCalls) != 0 {
		t.Fatalf("executed tools = %#v, want the in-flight batch skipped", cb.toolCalls)
	}
	if cb.postResponseChecks.Load() < int32(3+skippedBashCalls) {
		t.Fatalf("post-response replan checks = %d, want every skipped bash evaluated", cb.postResponseChecks.Load())
	}
}

// steerDuringNoProgressCallbacks lets four failing iterations accumulate,
// then accepts the guide only after the fifth batch has already executed
// one more miss. That miss is the no-progress hard stop. The remaining
// call in the batch is skipped. The stop must not outrun the guide.
type steerDuringNoProgressCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
	executed        atomic.Int32
	latched         bool
}

func (m *steerDuringNoProgressCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})}
}

func (m *steerDuringNoProgressCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.executed.Add(1)
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	return ToolExecutionResult{Result: "Error: build failed", Outcome: ToolExecutionOutcomeError}
}

func (m *steerDuringNoProgressCallbacks) LLMReplanRequested() bool {
	// The fifth execution is the first call of the fifth batch. Latch on the
	// next check so that call has already counted as a miss and the call
	// after it is the one the guide skips.
	if !m.latched && m.executed.Load() >= 5 {
		m.latched = true
		m.steerPending.Store(true)
		m.revision.Add(1)
	}
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *steerDuringNoProgressCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	m.requestRevision.Store(m.revision.Load())
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "button handling was normal"})
}

func TestRunLoop_HostSteerDuringNoProgressBatchStillContinues(t *testing.T) {
	cb := &steerDuringNoProgressCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   6,
		sysPrompt: "sys",
	}}
	one := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_bash","type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}}]},"finish_reason":"tool_calls"}]}`
	two := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_bash_a","type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}},{"id":"call_bash_b","type":"function","function":{"name":"bash","arguments":"{\"command\":\"flash-buddy.ps1\"}"}}]},"finish_reason":"tool_calls"}]}`
	var requests atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := one
		if n == 5 {
			body = two
		}
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
				break
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want the steered continuation", result)
	}
	if len(cb.toolCalls) != 5 {
		t.Fatalf("executed tools = %#v, want four misses plus the fifth batch's first call", cb.toolCalls)
	}
	if requests.Load() != 6 {
		t.Fatalf("model requests = %d, want the five misses and the replacement", requests.Load())
	}
}

// steerDuringNoProgressReviewCallbacks accepts the guide inside the desktop
// review that runs after the no-progress stop has already been decided. That
// review sits below the earlier steer check. The batch commit sits there too.
type steerDuringNoProgressReviewCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
}

func (m *steerDuringNoProgressReviewCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})}
}

func (m *steerDuringNoProgressReviewCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	return ToolExecutionResult{Result: "Error: build failed", Outcome: ToolExecutionOutcomeError}
}

func (m *steerDuringNoProgressReviewCallbacks) ReviewDesktopOutcome(string, string, []ConversationEntry, *ToolModelImage) DesktopOutcomeDecision {
	// The prose finish of the replacement calls this review again. Latch once,
	// while the no-progress stop is still the exit in front of the guide.
	if m.revision.Load() != 0 {
		return DesktopOutcomeDecision{}
	}
	m.steerPending.Store(true)
	m.revision.Add(1)
	return DesktopOutcomeDecision{}
}

func (m *steerDuringNoProgressReviewCallbacks) LLMReplanRequested() bool {
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *steerDuringNoProgressReviewCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	m.requestRevision.Store(m.revision.Load())
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "button handling was normal"})
}

func TestRunLoop_HostSteerDuringNoProgressReviewStillContinues(t *testing.T) {
	cb := &steerDuringNoProgressReviewCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   6,
		sysPrompt: "sys",
	}}
	miss := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_bash","type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}}]},"finish_reason":"tool_calls"}]}`
	var requests atomic.Int32
	var guided atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := miss
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				if guided.Add(1) == 1 {
					body = miss
				} else {
					body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
				}
				break
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want the steered continuation", result)
	}
	if len(cb.toolCalls) != 6 {
		t.Fatalf("executed tools = %d, want five misses plus one replacement failure", len(cb.toolCalls))
	}
	if requests.Load() != 7 {
		t.Fatalf("model requests = %d, want five misses, one replacement miss, and the finish", requests.Load())
	}
}

// steerOnTwelfthFailureCallbacks runs every call in a twelve-bash batch.
// The guide becomes visible only while the twelfth call is executing, which
// is the same-tool hard stop. That return is inside the tool loop.
type steerOnTwelfthFailureCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
}

func (m *steerOnTwelfthFailureCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})}
}

func (m *steerOnTwelfthFailureCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	if len(m.toolCalls) == 12 {
		m.steerPending.Store(true)
		m.revision.Add(1)
	}
	return ToolExecutionResult{Result: "Error: build failed", Outcome: ToolExecutionOutcomeError}
}

func (m *steerOnTwelfthFailureCallbacks) LLMReplanRequested() bool {
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *steerOnTwelfthFailureCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	m.requestRevision.Store(m.revision.Load())
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "button handling was normal"})
}

func TestRunLoop_HostSteerDuringTwelfthFailureStillContinues(t *testing.T) {
	const failedBashCalls = 12
	cb := &steerOnTwelfthFailureCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	var calls strings.Builder
	for i := 0; i < failedBashCalls; i++ {
		if i > 0 {
			calls.WriteString(",")
		}
		fmt.Fprintf(&calls, `{"id":"call_bash_%d","type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}}`, i)
	}
	batch := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[` + calls.String() + `]},"finish_reason":"tool_calls"}]}`
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := batch
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
				break
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want the steered continuation", result)
	}
	if len(cb.toolCalls) != failedBashCalls {
		t.Fatalf("executed tools = %d, want all %d failures to run before the guide", len(cb.toolCalls), failedBashCalls)
	}
}

func TestRunLoop_HostSteerReplacementSurvivesInheritedNoProgressStreak(t *testing.T) {
	cb := &steerDuringNoProgressCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   6,
		sysPrompt: "sys",
	}}
	one := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_bash","type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}}]},"finish_reason":"tool_calls"}]}`
	two := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_bash_a","type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}},{"id":"call_bash_b","type":"function","function":{"name":"bash","arguments":"{\"command\":\"flash-buddy.ps1\"}"}}]},"finish_reason":"tool_calls"}]}`
	var requests atomic.Int32
	var steered atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := one
		if n == 5 {
			body = two
		}
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				if steered.Add(1) == 1 {
					body = one
				} else {
					body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
				}
				break
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want the replacement to survive its own first miss", result)
	}
	if len(cb.toolCalls) != 6 {
		t.Fatalf("executed tools = %d, want the discarded misses plus one replacement failure", len(cb.toolCalls))
	}
	if requests.Load() != 7 {
		t.Fatalf("model requests = %d, want the replacement miss and the answer after it", requests.Load())
	}
}

func TestRunLoop_HostSteerReplacementSurvivesInheritedSameToolStreak(t *testing.T) {
	const failedBashCalls = 12
	cb := &steerOnTwelfthFailureCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   2,
		sysPrompt: "sys",
	}}
	var calls strings.Builder
	for i := 0; i < failedBashCalls; i++ {
		if i > 0 {
			calls.WriteString(",")
		}
		fmt.Fprintf(&calls, `{"id":"call_bash_%d","type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}}`, i)
	}
	batch := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[` + calls.String() + `]},"finish_reason":"tool_calls"}]}`
	one := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_bash_next","type":"function","function":{"name":"bash","arguments":"{\"command\":\"flash-buddy.ps1\"}"}}]},"finish_reason":"tool_calls"}]}`
	var steered atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := batch
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				if steered.Add(1) == 1 {
					body = one
				} else {
					body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
				}
				break
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want the replacement bash to run past the old streak", result)
	}
	if len(cb.toolCalls) != failedBashCalls+1 {
		t.Fatalf("executed tools = %d, want %d discarded failures plus the replacement", len(cb.toolCalls), failedBashCalls+1)
	}
}

// steerBeforeArgumentRecoveryCallbacks accepts the guide on the replan
// check that sits in front of invalid-argument recovery. That recovery
// must not tell the replacement to regenerate the discarded call.
type steerBeforeArgumentRecoveryCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	revision           atomic.Int64
	requestRevision    atomic.Int64
	steerPending       atomic.Bool
	responseSeen       atomic.Bool
	postResponseChecks atomic.Int32
}

func (m *steerBeforeArgumentRecoveryCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})}
}

func (m *steerBeforeArgumentRecoveryCallbacks) LLMReplanRequested() bool {
	if m.responseSeen.Load() && m.postResponseChecks.Add(1) == 3 {
		m.steerPending.Store(true)
		m.revision.Add(1)
	}
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *steerBeforeArgumentRecoveryCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	m.requestRevision.Store(m.revision.Load())
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "button handling was normal"})
}

func TestRunLoop_HostSteerSkipsInvalidArgumentRecovery(t *testing.T) {
	cb := &steerBeforeArgumentRecoveryCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	invalid := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_bash","type":"function","function":{"name":"bash","arguments":"[]"}}]},"finish_reason":"tool_calls"}]}`
	var sawRecovery atomic.Bool
	var sawSteer atomic.Bool
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := invalid
		for _, msg := range req.Messages {
			content := fmt.Sprint(msg["content"])
			if strings.Contains(content, "incomplete or invalid JSON") {
				sawRecovery.Store(true)
			}
			if strings.Contains(content, "button handling was normal") {
				sawSteer.Store(true)
				body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
				break
			}
		}
		cb.responseSeen.Store(true)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" || !sawSteer.Load() {
		t.Fatalf("RunLoop result = %+v sawSteer=%v, want the steered continuation", result, sawSteer.Load())
	}
	if sawRecovery.Load() {
		t.Fatal("replacement request included invalid-argument recovery for the discarded call")
	}
	if len(cb.toolCalls) != 0 {
		t.Fatalf("executed tools = %#v, want the invalid call discarded", cb.toolCalls)
	}
}

// steerUnrenderedGrantCallbacks runs write_file once, then drops it from the
// next request. The guide arrives while bash is executing, before the model
// calls write_file again. That call must not be recorded as a consumed grant.
type steerUnrenderedGrantCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
	dropWrite       atomic.Bool
}

func (m *steerUnrenderedGrantCallbacks) BuildTools(string) []map[string]interface{} {
	bash := tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})
	if m.dropWrite.Load() {
		return []map[string]interface{}{bash}
	}
	write := tooldef.BuildToolDef("write_file", "Write", map[string]interface{}{"type": "object"})
	return []map[string]interface{}{bash, write}
}

func (m *steerUnrenderedGrantCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	if name == "bash" {
		m.steerPending.Store(true)
		m.revision.Add(1)
	}
	return ToolExecutionResult{Result: "ok", Outcome: ToolExecutionOutcomeOK}
}

func (m *steerUnrenderedGrantCallbacks) LLMReplanRequested() bool {
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *steerUnrenderedGrantCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	m.requestRevision.Store(m.revision.Load())
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "button handling was normal"})
}

func TestRunLoop_HostSteerSkipsConsumedGrantDenial(t *testing.T) {
	cb := &steerUnrenderedGrantCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   2,
		sysPrompt: "sys",
	}}
	first := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_write","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"a.go\",\"content\":\"x\"}"}}]},"finish_reason":"tool_calls"}]}`
	second := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_bash","type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}},{"id":"call_write_again","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"a.go\",\"content\":\"y\"}"}}]},"finish_reason":"tool_calls"}]}`
	var requests atomic.Int32
	var sawConsumed atomic.Bool
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := first
		if n == 1 {
			// The next request is built after this response is consumed.
			// write_file stays rendered for the call already in flight.
			cb.dropWrite.Store(true)
		} else {
			body = second
		}
		for _, msg := range req.Messages {
			content := fmt.Sprint(msg["content"])
			if strings.Contains(content, "already ran successfully") {
				sawConsumed.Store(true)
			}
			if strings.Contains(content, "button handling was normal") {
				body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
				break
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want the steered continuation", result)
	}
	if sawConsumed.Load() {
		t.Fatal("replacement request recorded write_file as a consumed grant")
	}
	if len(cb.toolCalls) != 2 || cb.toolCalls[0] != "write_file" || cb.toolCalls[1] != "bash" {
		t.Fatalf("executed tools = %#v, want write_file then bash", cb.toolCalls)
	}
}

// steerDuringInteractivePauseCallbacks models a guide that becomes visible
// only while ask_user or record_audio is executing. Those results used to
// pause the turn before the post-batch continuation.
type steerDuringInteractivePauseCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
	toolName        string
	marker          string
}

func (m *steerDuringInteractivePauseCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef(m.toolName, "pause for the user", map[string]interface{}{"type": "object"})}
}

func (m *steerDuringInteractivePauseCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	m.steerPending.Store(true)
	m.revision.Add(1)
	return ToolExecutionResult{Result: m.marker, Outcome: ToolExecutionOutcomeOK}
}

func (m *steerDuringInteractivePauseCallbacks) LLMReplanRequested() bool {
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *steerDuringInteractivePauseCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	m.requestRevision.Store(m.revision.Load())
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "button handling was normal"})
}

func TestRunLoop_HostSteerDuringAskUserStillContinues(t *testing.T) {
	runHostSteerDuringInteractivePause(t, "ask_user", `__ASK_USER__{"question":"Choose one","options":["A","B"],"input_type":"choice"}`)
}

func TestRunLoop_HostSteerDuringRecordAudioStillContinues(t *testing.T) {
	runHostSteerDuringInteractivePause(t, "record_audio", FormatRecordAudioMarker(&RecordAudioRequest{Title: "flash", Purpose: "verify"}))
}

func runHostSteerDuringInteractivePause(t *testing.T, toolName, marker string) {
	t.Helper()
	cb := &steerDuringInteractivePauseCallbacks{
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
			maxIter:   1,
			sysPrompt: "sys",
		},
		toolName: toolName,
		marker:   marker,
	}
	paused := fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_pause","type":"function","function":{"name":%q,"arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, toolName)
	var sawMarker atomic.Bool
	var sawSteer atomic.Bool
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := paused
		for _, msg := range req.Messages {
			content := fmt.Sprint(msg["content"])
			if strings.Contains(content, "__ASK_USER__") || strings.Contains(content, "__RECORD_AUDIO__") {
				sawMarker.Store(true)
			}
			if strings.Contains(content, "button handling was normal") {
				sawSteer.Store(true)
				body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" || result.AskUser != nil || result.RecordAudio != nil {
		t.Fatalf("RunLoop result = %+v, want the steered continuation", result)
	}
	if !sawSteer.Load() {
		t.Fatal("replacement request was not sent")
	}
	if sawMarker.Load() {
		t.Fatal("replacement request still carried the interactive pause marker")
	}
	if len(cb.toolCalls) != 1 || cb.toolCalls[0] != toolName {
		t.Fatalf("executed tools = %#v, want one %s call", cb.toolCalls, toolName)
	}
}

// steerDuringRequestContextCallbacks models a guide that cancels the operation
// while the host is still building the LLM request context. Coding does this
// when a steer arrives during the scheduler lease wait: no attempt has started.
type steerDuringRequestContextCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
	contexts        atomic.Int32
}

func (m *steerDuringRequestContextCallbacks) LLMRequestContext(int) (context.Context, func(error), error) {
	n := m.contexts.Add(1)
	if n == 1 {
		m.requestRevision.Store(m.revision.Load())
		m.steerPending.Store(true)
		m.revision.Add(1)
		return nil, nil, context.Canceled
	}
	m.requestRevision.Store(m.revision.Load())
	return context.Background(), func(error) {}, nil
}

func (m *steerDuringRequestContextCallbacks) LLMReplanRequested() bool {
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *steerDuringRequestContextCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	m.requestRevision.Store(m.revision.Load())
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "button handling was normal"})
}

func TestRunLoop_HostSteerDuringRequestContextStillContinues(t *testing.T) {
	cb := &steerDuringRequestContextCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	var requests atomic.Int32
	var sawSteer atomic.Bool
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := `{"choices":[{"message":{"role":"assistant","content":"stale"},"finish_reason":"stop"}]}`
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				sawSteer.Store(true)
				body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
				break
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want the steered continuation", result)
	}
	if !sawSteer.Load() || requests.Load() != 1 || cb.contexts.Load() != 2 {
		t.Fatalf("requests=%d contexts=%d sawSteer=%v, want the cancelled setup and one replacement", requests.Load(), cb.contexts.Load(), sawSteer.Load())
	}
}

// steerBeforeCleanEarlyStopCallbacks finishes the previous plan during a tool
// call and accepts a guide in that same call. The next iteration's code-less
// early stop used to return before the replacement request was sent.
type steerBeforeCleanEarlyStopCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	revision         atomic.Int64
	requestRevision  atomic.Int64
	steerPending     atomic.Bool
	deliveryComplete atomic.Bool
}

func (m *steerBeforeCleanEarlyStopCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})}
}

func (m *steerBeforeCleanEarlyStopCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	m.deliveryComplete.Store(true)
	m.steerPending.Store(true)
	m.revision.Add(1)
	return ToolExecutionResult{Result: "delivered", Outcome: ToolExecutionOutcomeOK}
}

func (m *steerBeforeCleanEarlyStopCallbacks) EarlyStop() (bool, string, string) {
	if m.deliveryComplete.Load() {
		return true, "", "delivered"
	}
	return false, "", ""
}

func (m *steerBeforeCleanEarlyStopCallbacks) LLMReplanRequested() bool {
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *steerBeforeCleanEarlyStopCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	m.requestRevision.Store(m.revision.Load())
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "button handling was normal"})
}

func TestRunLoop_HostSteerDuringCleanEarlyStopStillContinues(t *testing.T) {
	cb := &steerBeforeCleanEarlyStopCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   1,
		sysPrompt: "sys",
	}}
	first := `{"choices":[{"message":{"role":"assistant","content":"deck written","tool_calls":[{"id":"call_bash","type":"function","function":{"name":"bash","arguments":"{\"command\":\"build.cmd\"}"}}]},"finish_reason":"tool_calls"}]}`
	var requests atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := first
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
				break
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want the steered continuation", result)
	}
	if requests.Load() != 2 || len(cb.toolCalls) != 1 {
		t.Fatalf("requests=%d tools=%v, want the delivered call and the replacement", requests.Load(), cb.toolCalls)
	}
}

// steerDuringEmptyStopCallbacks accepts the guide inside the desktop review
// that runs after the empty-response hard exit has already been decided.
// That review sits below the earlier steer check and above the return.
type steerDuringEmptyStopCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
	revision        atomic.Int64
	requestRevision atomic.Int64
	steerPending    atomic.Bool
}

func (m *steerDuringEmptyStopCallbacks) ReviewDesktopOutcome(string, string, []ConversationEntry, *ToolModelImage) DesktopOutcomeDecision {
	m.steerPending.Store(true)
	m.revision.Add(1)
	return DesktopOutcomeDecision{}
}

func (m *steerDuringEmptyStopCallbacks) LLMReplanRequested() bool {
	return m.revision.Load() > m.requestRevision.Load()
}

func (m *steerDuringEmptyStopCallbacks) TransformConversation(conversation []interface{}) []interface{} {
	m.requestRevision.Store(m.revision.Load())
	if !m.steerPending.CompareAndSwap(true, false) {
		return nil
	}
	next := append([]interface{}(nil), conversation...)
	return append(next, map[string]string{"role": "user", "content": "button handling was normal"})
}

func TestRunLoop_HostSteerDuringEmptyStopStillContinues(t *testing.T) {
	cb := &steerDuringEmptyStopCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   2,
		sysPrompt: "sys",
	}}
	// An empty function name is dropped before execution. The second such
	// response is the nameless hard exit, and it does not take the empty backoff.
	nameless := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_blank","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`
	var requests atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		body := nameless
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "button handling was normal") {
				body = `{"choices":[{"message":{"role":"assistant","content":"flashed"},"finish_reason":"stop"}]}`
				break
			}
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "build and flash", nil, client, cb)
	if result.Error != "" || result.HardExit || result.Text != "flashed" {
		t.Fatalf("RunLoop result = %+v, want the steered continuation", result)
	}
	if requests.Load() != 3 {
		t.Fatalf("model requests = %d, want two nameless replies and the replacement", requests.Load())
	}
}

func TestRunLoop_FinalizationGuardRegeneratesWithoutSpendingIteration(t *testing.T) {
	var requests atomic.Int32
	var sawLateSteer atomic.Bool
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "late steering won finalization race") {
				sawLateSteer.Store(true)
			}
		}
		text := "stale final"
		if sawLateSteer.Load() {
			text = "steered final"
		}
		body := fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":%q}}]}`, text)
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	cb := &finalizationRaceCallbacks{mockCallbacks: &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter: 1, sysPrompt: "sys",
	}}
	result := RunLoop(cb, "start", nil, client, cb)
	if result.Error != "" || result.Text != "steered final" {
		t.Fatalf("RunLoop result = %+v, want steered final", result)
	}
	if requests.Load() != 2 || cb.finalizeCalls.Load() != 2 || !sawLateSteer.Load() {
		t.Fatalf("requests=%d finalize=%d sawSteer=%v", requests.Load(), cb.finalizeCalls.Load(), sawLateSteer.Load())
	}
}

func TestRunLoop_ReplanInterruptsTransientRetryBackoff(t *testing.T) {
	var requests atomic.Int32
	var sawSteer atomic.Bool
	cb := &retryBackoffReplanCallbacks{mockCallbacks: &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key", WireAPI: "responses"},
		maxIter: 1, sysPrompt: "sys",
	}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		if n == 1 {
			if n == 1 {
				go func() {
					time.Sleep(100 * time.Millisecond)
					cb.steerPending.Store(true)
					cb.revision.Add(1)
				}()
			}
			return nil, newLLMHTTPError(http.StatusServiceUnavailable, "temporary")
		}
		var req struct {
			Input []map[string]interface{} `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		for _, msg := range req.Input {
			if strings.Contains(fmt.Sprint(msg["content"]), "steer during retry backoff") {
				sawSteer.Store(true)
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"id":"resp_steered","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"steered retry"}]}]}`))}, nil
	})}
	started := time.Now()
	result := RunLoop(cb, "start", nil, client, cb)
	if result.Error != "" || result.Text != "steered retry" || !sawSteer.Load() {
		t.Fatalf("RunLoop result=%+v sawSteer=%v", result, sawSteer.Load())
	}
	if elapsed := time.Since(started); elapsed >= time.Second {
		t.Fatalf("replan waited through retry backoff: %v", elapsed)
	}
	if requests.Load() != 2 || cb.contexts.Load() != 2 {
		t.Fatalf("requests=%d contexts=%d, want 2/2", requests.Load(), cb.contexts.Load())
	}
}

func TestRunLoop_ReplanCancelDuringRetryBackoffStillSteers(t *testing.T) {
	var requests atomic.Int32
	var sawSteer atomic.Bool
	cb := &operationCancelReplanCallbacks{mockCallbacks: &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter: 1, sysPrompt: "sys",
	}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		if n == 1 {
			go func() {
				time.Sleep(100 * time.Millisecond)
				cb.steer()
			}()
			return nil, newLLMHTTPError(http.StatusServiceUnavailable, "temporary")
		}
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "steer during operation cancel") {
				sawSteer.Store(true)
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"steered after cancel"}}]}`))}, nil
	})}
	started := time.Now()
	result := RunLoop(cb, "start", nil, client, cb)
	if result.Error != "" || result.Text != "steered after cancel" || !sawSteer.Load() {
		t.Fatalf("RunLoop result=%+v sawSteer=%v", result, sawSteer.Load())
	}
	if elapsed := time.Since(started); elapsed >= time.Second {
		t.Fatalf("operation-cancel replan waited through retry backoff: %v", elapsed)
	}
	if requests.Load() != 2 || cb.contexts.Load() != 2 {
		t.Fatalf("requests=%d contexts=%d, want 2/2", requests.Load(), cb.contexts.Load())
	}
}

func TestRunLoopEmptyResponseSurvivesOperationFinishCancel(t *testing.T) {
	var requests atomic.Int32
	cb := &operationCancelReplanCallbacks{mockCallbacks: &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter: 2, sysPrompt: "sys",
	}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		body := `{"choices":[{"message":{"role":"assistant","content":""}}]}`
		if n > 1 {
			body = `{"choices":[{"message":{"role":"assistant","content":"recovered"}}]}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	started := time.Now()
	result := RunLoop(cb, "start", nil, client, cb)
	if result.Error != "" || result.Text != "recovered" {
		t.Fatalf("RunLoop result=%+v", result)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests=%d, want the empty reply plus one recovery", requests.Load())
	}
	elapsed := time.Since(started)
	if elapsed < 500*time.Millisecond || elapsed >= 3*time.Second {
		t.Fatalf("elapsed=%s, want the 1s empty backoff rather than an immediate cancel", elapsed)
	}
}

func TestRunLoop_ReplanCancelDuringEmptyBackoffStillSteers(t *testing.T) {
	var requests atomic.Int32
	cb := &operationCancelReplanCallbacks{mockCallbacks: &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter: 1, sysPrompt: "sys",
	}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		if n == 1 {
			go func() {
				time.Sleep(100 * time.Millisecond)
				cb.steer()
			}()
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":""}}]}`))}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"steered after empty cancel"}}]}`))}, nil
	})}
	started := time.Now()
	result := RunLoop(cb, "start", nil, client, cb)
	if result.Error != "" || result.Text != "steered after empty cancel" {
		t.Fatalf("RunLoop result=%+v", result)
	}
	if elapsed := time.Since(started); elapsed >= 800*time.Millisecond {
		t.Fatalf("operation-cancel replan waited through empty-response backoff: %v", elapsed)
	}
	if requests.Load() != 2 {
		t.Fatalf("requests=%d, want the empty reply plus the steered replacement", requests.Load())
	}
}

func TestRunLoop_StopDuringRetryBackoffDoesNotCreateSuccessorSurface(t *testing.T) {
	cb := &retryBackoffStopCallbacks{deliveryObserverCallbacks: &deliveryObserverCallbacks{mockCallbacks: mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key", WireAPI: "responses"},
		maxIter: 1, sysPrompt: "sys",
	}}}
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		cb.requests.Add(1)
		return nil, newLLMHTTPError(http.StatusServiceUnavailable, "temporary")
	})}

	result := RunLoop(cb, "start", nil, client)
	if result.Error != "cancelled during LLM retry" {
		t.Fatalf("result=%+v", result)
	}
	if cb.requests.Load() != 1 || len(cb.starts) != 1 || len(cb.finishes) != 1 || cb.finishes[0] != ToolSurfaceAmbiguousDelivery {
		t.Fatalf("requests=%d starts=%#v finishes=%#v", cb.requests.Load(), cb.starts, cb.finishes)
	}
}

func TestRunLoop_ReplanBeforeToolCommitPreventsStaleSideEffect(t *testing.T) {
	var requests atomic.Int32
	var sawSteer atomic.Bool
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		for _, msg := range req.Messages {
			if strings.Contains(fmt.Sprint(msg["content"]), "do not run the stale tool") {
				sawSteer.Store(true)
			}
		}
		body := `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"stale","type":"function","function":{"name":"bash","arguments":"{\"command\":\"echo stale\"}"}}]},"finish_reason":"tool_calls"}]}`
		if n > 1 {
			body = `{"choices":[{"message":{"role":"assistant","content":"changed course"},"finish_reason":"stop"}]}`
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	cb := &toolCommitReplanCallbacks{mockCallbacks: &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter: 1, sysPrompt: "sys", toolResult: "stale side effect ran",
	}}
	result := RunLoop(cb, "start", nil, client, cb)
	if result.Error != "" || result.Text != "changed course" || !sawSteer.Load() {
		t.Fatalf("RunLoop result=%+v sawSteer=%v", result, sawSteer.Load())
	}
	if len(cb.toolCalls) != 0 {
		t.Fatalf("stale tool executed despite steering: %v", cb.toolCalls)
	}
}

func TestRunLoopHostCancelDuringEmptyResponseBackoffDoesNotSendSuccessor(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var requests atomic.Int64
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		go func() {
			time.Sleep(100 * time.Millisecond)
			cancel()
		}()
		body := `{"choices":[{"message":{"role":"assistant","content":""}}]}`
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	cb := &hostDeadlineCallbacks{mockCallbacks: mockCallbacks{
		config: corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"}, maxIter: 2, sysPrompt: "sys",
	}, ctx: ctx}
	started := time.Now()
	result := RunLoop(cb, "start", nil, client)
	if result.Error != "cancelled" {
		t.Fatalf("result=%+v", result)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("requests=%d, want no recovery request after host cancel", got)
	}
	if elapsed := time.Since(started); elapsed >= 800*time.Millisecond {
		t.Fatalf("host cancel waited through empty-response backoff: %s", elapsed)
	}
}

func TestRunLoop_ReplanInterruptsEmptyResponseBackoff(t *testing.T) {
	var requests atomic.Int32
	cb := &retryBackoffReplanCallbacks{mockCallbacks: &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter: 1, sysPrompt: "sys",
	}}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := requests.Add(1)
		if n == 1 {
			go func() {
				time.Sleep(100 * time.Millisecond)
				cb.steerPending.Store(true)
				cb.revision.Add(1)
			}()
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":""}}]}`))}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"steered after empty"}}]}`))}, nil
	})}
	started := time.Now()
	result := RunLoop(cb, "start", nil, client, cb)
	if result.Error != "" || result.Text != "steered after empty" {
		t.Fatalf("RunLoop result=%+v", result)
	}
	if elapsed := time.Since(started); elapsed >= 800*time.Millisecond {
		t.Fatalf("replan waited through empty-response backoff: %v", elapsed)
	}
}

func TestRunLoop_NoToolCalls_ReturnsFinalText(t *testing.T) {
	// Mock LLM server that returns a simple text response (no tool calls).
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "Hello! How can I help?",
					},
					"finish_reason": "stop",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:   server.URL,
			Model: "test",
			Key:   "test-key",
		},
		maxIter:   10,
		sysPrompt: "You are a helpful assistant.",
	}

	result := RunLoop(cb, "hi", nil, nil)

	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	if result.Text != "Hello! How can I help?" {
		t.Fatalf("unexpected text: %q", result.Text)
	}
	if result.Iterations != 1 {
		t.Fatalf("expected 1 iteration, got %d", result.Iterations)
	}
	if len(cb.tokens) != 1 {
		t.Fatalf("OnToken should be called once with full text via streaming, got: %v", cb.tokens)
	}
	if cb.tokens[0] != "Hello! How can I help?" {
		t.Fatalf("OnToken delta mismatch: %q", cb.tokens[0])
	}
}

func TestRunLoop_InvalidToolArgumentsAreNotExecutedAndRecover(t *testing.T) {
	var requestCount atomic.Int64
	var sawRecoveryPrompt atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requestCount.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if n == 1 {
			resp := map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]interface{}{{
							"id":   "call_bad",
							"type": "function",
							"function": map[string]interface{}{
								"name":      "write_file",
								"arguments": `{"path":"a.txt","content":"unterminated`,
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		for _, msg := range req.Messages {
			if msg["role"] == "user" && strings.Contains(fmt.Sprint(msg["content"]), "Previous tool call arguments were incomplete") {
				sawRecoveryPrompt.Store(true)
			}
			if _, ok := msg["tool_call_id"]; ok {
				t.Fatalf("invalid JSON tool call should not create tool-result history: %#v", req.Messages)
			}
		}
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{{
				"message":       map[string]interface{}{"role": "assistant", "content": "recovered"},
				"finish_reason": "stop",
			}},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    3,
		sysPrompt:  "You are a coding agent.",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("write_file", "Write file", map[string]interface{}{"type": "object"})},
		toolResult: "should not run",
	}

	result := RunLoop(cb, "write file", nil, nil)
	if result.Error != "" || result.Text != "recovered" {
		t.Fatalf("RunLoop result = %+v, want recovered without error", result)
	}
	if len(cb.toolCalls) != 0 {
		t.Fatalf("tool was executed despite invalid JSON: %v", cb.toolCalls)
	}
	if !sawRecoveryPrompt.Load() {
		t.Fatalf("second request did not receive invalid-JSON recovery prompt")
	}
}

func TestInvalidLoopToolArgumentNamesCatchesUnmarkedBadJSON(t *testing.T) {
	calls := []llm.ToolCall{
		{
			ID:   "call_bad",
			Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: "edit_file", Arguments: `{"new_string":"unterminated`},
		},
		{
			ID:   "call_array",
			Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: "bash", Arguments: `[]`},
		},
		{
			ID:   "call_null",
			Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: "write_file", Arguments: `null`},
		},
		{
			ID:   "call_ok",
			Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: "read_file", Arguments: `{"path":"main.go"}`},
		},
	}
	got := invalidLoopToolArgumentNames(calls)
	if len(got) != 3 || got[0] != "edit_file" || got[1] != "bash" || got[2] != "write_file" {
		t.Fatalf("invalidLoopToolArgumentNames = %#v, want edit_file, bash, write_file", got)
	}
}

func TestRunLoop_TruncatedToolCallInjectsRecoveryWithoutExecuting(t *testing.T) {
	var requestCount atomic.Int64
	var sawRecoveryPrompt atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requestCount.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_bad","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"a.txt\",\"content\":\"unterminated"}}]},"finish_reason":null}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"length"}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		for _, msg := range req.Messages {
			content := fmt.Sprint(msg["content"])
			if msg["role"] == "user" && strings.Contains(content, "Previous tool call arguments were incomplete") && strings.Contains(content, "For write_file: no per-call content length limit") {
				sawRecoveryPrompt.Store(true)
			}
			if _, ok := msg["tool_call_id"]; ok {
				t.Fatalf("truncated tool call should not create tool-result history: %#v", req.Messages)
			}
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"recovered after truncation"},"finish_reason":null}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    3,
		sysPrompt:  "You are a coding agent.",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("write_file", "Write file", map[string]interface{}{"type": "object"})},
		toolResult: "should not run",
	}

	result := RunLoop(cb, "write file", nil, server.Client())
	if result.Error != "" || result.Text != "recovered after truncation" {
		t.Fatalf("RunLoop result = %+v, want recovered without error", result)
	}
	if len(cb.toolCalls) != 0 {
		t.Fatalf("tool was executed despite truncation: %v", cb.toolCalls)
	}
	if !sawRecoveryPrompt.Load() {
		t.Fatalf("second request did not receive truncation recovery prompt")
	}
}

// TestRunLoop_OutputTruncatedEmptyIsNotHardExit reproduces
// BR-20261122-BA3620A60AA8: a finish_reason="length" turn that wrote no
// content, no reasoning, and no tool call was classified as an "empty reply"
// and counted toward maxConsecutiveEmpty. Five such turns hard-exited the run
// ("任务将被终止" / 被取消). A fully-empty truncated turn is a truncation, not
// an empty reply: it must get the continue-with-a-smaller-reply recovery, not
// the empty-response budget.
func TestRunLoop_OutputTruncatedEmptyIsNotHardExit(t *testing.T) {
	var requestCount atomic.Int64
	var sawRecoveryPrompt atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requestCount.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		// Return 5 consecutive output-truncated empty turns — enough to have
		// tripped the old maxConsecutiveEmpty=5 hard exit. After the fix each
		// turn gets a truncation recovery prompt, not an empty-response count.
		if n <= 5 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"length"}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			// The injected user message must be the truncation-continue prompt,
			// not the "empty reply" warning that counts toward termination.
			for _, msg := range req.Messages {
				if msg["role"] == "user" && strings.Contains(fmt.Sprint(msg["content"]), "cut off by the output length limit") {
					sawRecoveryPrompt.Store(true)
				}
			}
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"recovered after truncation"},"finish_reason":null}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:   10,
		sysPrompt: "You are a coding agent.",
	}

	result := RunLoop(cb, "do the task", nil, server.Client())
	if result.Error != "" || result.Text != "recovered after truncation" {
		t.Fatalf("RunLoop result = %+v, want recovered without error", result)
	}
	if result.HardExit {
		t.Fatalf("run hard-exited on output-truncated empty turns")
	}
	if !sawRecoveryPrompt.Load() {
		t.Fatalf("truncated-empty turn did not receive truncation recovery prompt")
	}
}

// TestRunLoop_OutputTruncatedEmptyFinishReasons drives the same
// truncated-before-any-content recovery through every finish_reason
// isOutputTruncationFinish accepts. Providers emit different vocabularies for
// the same "hit the token budget" event — OpenAI-compatible "length" and
// Anthropic-style "max_tokens" — and both must take the truncation recovery,
// not the empty-response path. A regression that recognizes only one spelling
// would reintroduce the BR-20261122-BA3620A60AA8 hard exit for the other.
func TestRunLoop_OutputTruncatedEmptyFinishReasons(t *testing.T) {
	for _, finish := range []string{"length", "max_tokens"} {
		finish := finish
		t.Run(finish, func(t *testing.T) {
			var requestCount atomic.Int64
			var sawRecoveryPrompt atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requestCount.Add(1)
				var req struct {
					Messages []map[string]interface{} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Fatalf("decode request: %v", err)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if n <= 5 {
					fmt.Fprintf(w, `data: {"choices":[{"delta":{},"finish_reason":%q}]}`+"\n\n", finish)
					fmt.Fprint(w, "data: [DONE]\n\n")
					for _, msg := range req.Messages {
						if msg["role"] == "user" && strings.Contains(fmt.Sprint(msg["content"]), "cut off by the output length limit") {
							sawRecoveryPrompt.Store(true)
						}
					}
					return
				}
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"recovered"},"finish_reason":null}]}`+"\n\n")
				fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer server.Close()

			cb := &mockCallbacks{
				config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
				maxIter:   10,
				sysPrompt: "You are a coding agent.",
			}
			result := RunLoop(cb, "do the task", nil, server.Client())
			if result.Error != "" || result.Text != "recovered" || result.HardExit {
				t.Fatalf("finish=%q RunLoop result = %+v, want recovered without error or hard exit", finish, result)
			}
			if !sawRecoveryPrompt.Load() {
				t.Fatalf("finish=%q truncated-empty turn did not receive truncation recovery prompt", finish)
			}
		})
	}
}

// TestRunLoop_OutputTruncatedEmptyIsBounded verifies the truncation recovery
// cannot loop to maxIter. A provider that always finishes length with an empty
// body gets maxConsecutiveTruncatedEmpty "reply shorter" recoveries; after that
// the turn falls through to the empty-response path and hard-exits on its own
// budget. Without the bound the run would burn one LLM call per iteration up to
// maxIter (300 in production) on a model that can never produce output.
func TestRunLoop_OutputTruncatedEmptyIsBounded(t *testing.T) {
	var requestCount atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		// Every turn is an output-truncated empty response. The model never
		// recovers, so the loop must terminate on its own budgets.
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"length"}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:   30,
		sysPrompt: "You are a coding agent.",
	}

	result := RunLoop(cb, "do the task", nil, server.Client())
	if !result.HardExit {
		t.Fatalf("RunLoop result = %+v, want hard exit once recovery budgets are spent", result)
	}
	// 5 truncation recoveries + 5 empty-response counts before the hard exit.
	// The exact count is an implementation detail; what matters is the run
	// stopped far below maxIter=30 instead of exhausting the iteration budget.
	if got := requestCount.Load(); got >= 30 {
		t.Fatalf("RunLoop made %d requests with maxIter=30; truncation recovery was not bounded", got)
	}
}

// windowPressureCallbacks reports that a prompt already fills the context window.
type windowPressureCallbacks struct {
	mockCallbacks
	window  int
	absorb  bool
	stalled bool
}

func (m *windowPressureCallbacks) PromptFillsContextWindow(n int) bool {
	return m != nil && m.window > 0 && n >= m.window
}

func (m *windowPressureCallbacks) AbsorbContextOverflow(int) bool {
	return m != nil && m.absorb && !m.stalled
}

func (m *windowPressureCallbacks) ContextCompactStalled() bool {
	return m != nil && m.stalled
}

type stallAfterFirstHook struct {
	DefaultLoopHooks
	cb    *windowPressureCallbacks
	calls int
}

func (h *stallAfterFirstHook) TransformConversation(conversation []interface{}) []interface{} {
	if h == nil || h.cb == nil {
		return nil
	}
	h.calls++
	// The first transform runs before any response. Stall on the retry that
	// follows an overflow so the loop stops before sending the full prompt again.
	if h.calls >= 2 {
		h.cb.stalled = true
	}
	return nil
}

func TestRunLoop_FullWindowTruncationCompactsInsteadOfAppending(t *testing.T) {
	var requestCount atomic.Int64
	var sawRecovery atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, msg := range req.Messages {
			if msg["role"] == "user" && strings.Contains(fmt.Sprint(msg["content"]), "cut off by the output length limit") {
				sawRecovery.Store(true)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":257658,"completion_tokens":0,"total_tokens":257658}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	cb := &windowPressureCallbacks{
		mockCallbacks: mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:   6,
			sysPrompt: "You are a coding agent.",
		},
		window: 210000,
		absorb: false,
	}
	result := RunLoop(cb, "do the task", nil, server.Client())
	if result.Error != ErrContextWindowFull || result.HardExit {
		t.Fatalf("result=%+v, want window-full stop without an empty-reply hard exit", result)
	}
	if requestCount.Load() != 1 {
		t.Fatalf("requests=%d, want one prompt then stop", requestCount.Load())
	}
	if sawRecovery.Load() {
		t.Fatal("full window appended a shorter-reply continuation")
	}
	if result.Usage.LastPromptTokens != 257658 || result.Usage.InputTokens != 257658 {
		t.Fatalf("usage=%+v", result.Usage)
	}

	// A prompt that still has output room keeps the shorter-reply recovery.
	requestCount.Store(0)
	sawRecovery.Store(false)
	var smallRequests atomic.Int64
	small := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := smallRequests.Add(1)
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, msg := range req.Messages {
			if msg["role"] == "user" && strings.Contains(fmt.Sprint(msg["content"]), "cut off by the output length limit") {
				sawRecovery.Store(true)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":1530,"completion_tokens":0,"total_tokens":1530}}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"recovered"},"finish_reason":null}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1600,"completion_tokens":2,"total_tokens":1602}}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer small.Close()
	cb.config.URL = small.URL
	cb.absorb = true
	recovered := RunLoop(cb, "do the task", nil, small.Client())
	if recovered.Error != "" || recovered.Text != "recovered" || recovered.HardExit {
		t.Fatalf("small prompt result=%+v", recovered)
	}
	if !sawRecovery.Load() {
		t.Fatal("a short prompt must still get the shorter-reply recovery")
	}

	// Armed compaction that cannot shrink stops before a second full send.
	requestCount.Store(0)
	cb.absorb = true
	cb.config.URL = server.URL
	stalled := RunLoop(cb, "do the task", nil, server.Client(), &stallAfterFirstHook{cb: cb})
	if stalled.Error != ErrContextWindowFull || stalled.HardExit {
		t.Fatalf("stalled result=%+v", stalled)
	}
	if requestCount.Load() != 1 {
		t.Fatalf("stalled requests=%d, want no second send", requestCount.Load())
	}
}

func TestRunLoop_EmptyToolArgumentsNormalizeToObject(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{{
				"message": map[string]interface{}{
					"role":    "assistant",
					"content": "",
					"tool_calls": []map[string]interface{}{{
						"id":   "call_empty",
						"type": "function",
						"function": map[string]interface{}{
							"name":      "noop",
							"arguments": "",
						},
					}},
				},
				"finish_reason": "tool_calls",
			}},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    1,
		sysPrompt:  "sys",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("noop", "Noop", map[string]interface{}{"type": "object"})},
		toolResult: "ok",
	}

	result := RunLoop(cb, "call noop", nil, nil)
	if result.Error != "max iterations reached" {
		t.Fatalf("RunLoop error = %q, want max iterations after tool execution", result.Error)
	}
	if len(cb.toolCalls) != 1 || cb.toolCalls[0] != "noop" {
		t.Fatalf("tool calls = %#v, want noop executed", cb.toolCalls)
	}
	if len(cb.toolArgs) != 1 || cb.toolArgs[0] != "{}" {
		t.Fatalf("tool args = %#v, want normalized empty args to {}", cb.toolArgs)
	}
}

func TestRunLoopProjectsAfterRawHooksAndCommitsProjection(t *testing.T) {
	raw := strings.Repeat("raw-output-", 1000)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"tc_project","type":"function","function":{"name":"bash","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		var toolContent string
		for _, msg := range req.Messages {
			if msg["role"] == "tool" && msg["tool_call_id"] == "tc_project" {
				toolContent = fmt.Sprint(msg["content"])
			}
		}
		if toolContent != "MODEL_PREVIEW_WITH_HANDLE" {
			t.Fatalf("model tool content = %q", toolContent)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &projectingCallbacks{mockCallbacks: &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    3,
		sysPrompt:  "sys",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("bash", "Run", map[string]interface{}{"type": "object"})},
		toolResult: raw,
	}}
	result := RunLoop(cb, "run", nil, server.Client(), cb)
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if cb.rawSeen != raw || cb.projectedSeen != raw {
		t.Fatalf("raw consumers lost result: hook=%d projector=%d raw=%d", len(cb.rawSeen), len(cb.projectedSeen), len(raw))
	}
	var committed *ConversationEntry
	for i := range result.HistoryDelta {
		if result.HistoryDelta[i].Role == "tool" && result.HistoryDelta[i].ToolCallID == "tc_project" {
			committed = &result.HistoryDelta[i]
			break
		}
	}
	if committed == nil || committed.Content != "MODEL_PREVIEW_WITH_HANDLE" {
		t.Fatalf("history delta did not commit paired projection: %#v", result.HistoryDelta)
	}
}

func TestRunLoopToolEscalationUpdatesProjectionAndNextRequestBudget(t *testing.T) {
	var requests atomic.Int32
	var requestTimeouts []time.Duration
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"tc_escalate","type":"function","function":{"name":"read_document","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
			Tools    []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if len(req.Messages) == 0 || !strings.HasPrefix(fmt.Sprint(req.Messages[0]["content"]), "REASONING SYSTEM") {
			t.Fatalf("refreshed system prompt missing: %#v", req.Messages)
		}
		if len(req.Tools) != 2 || tooldef.Name(req.Tools[1]) != "bash" {
			t.Fatalf("refreshed tools = %#v, want reasoning surface", req.Tools)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &escalatingToolCallbacks{mockCallbacks: &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key", ContextLength: 32_000, TimeoutSec: corelib.MinAgentTimeoutSec},
		maxIter:    3,
		sysPrompt:  "sys",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("read_document", "Read", map[string]interface{}{"type": "object"})},
		toolResult: "document body",
	}}
	client := server.Client()
	baseTransport := client.Transport
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		deadline, ok := llm.OwnedRouteDeadline(req.Context())
		if !ok {
			return nil, fmt.Errorf("LLM request missing route deadline")
		}
		requestTimeouts = append(requestTimeouts, time.Until(deadline))
		return baseTransport.RoundTrip(req)
	})
	result := RunLoop(cb, "read the attached document", nil, client)
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if got, want := cb.projectedContext, 320_000; got != want {
		t.Fatalf("projection context = %d, want %d after escalation", got, want)
	}
	if got, want := cb.requestContexts, []int{25_600, 320_000}; !slices.Equal(got, want) {
		t.Fatalf("request contexts = %v, want %v", got, want)
	}
	if len(requestTimeouts) != 2 {
		t.Fatalf("request timeout observations = %d, want 2", len(requestTimeouts))
	}
	for i, want := range []time.Duration{time.Duration(corelib.MinAgentTimeoutSec) * time.Second, time.Duration(corelib.MaxAgentTimeoutSec) * time.Second} {
		if got := requestTimeouts[i]; got > want || got < want-2*time.Second {
			t.Fatalf("request %d timeout = %s, want approximately %s", i+1, got, want)
		}
	}
	if cb.refreshes != 1 {
		t.Fatalf("surface refreshes = %d, want 1", cb.refreshes)
	}
	if result.Route.Source != "escalate" || result.Route.TaskType != string(llm.TaskReasoning) || result.Route.Model != "test" {
		t.Fatalf("final route = %+v, want reasoning escalation metadata", result.Route)
	}
	if result.Usage.Model != "test" {
		t.Fatalf("usage model = %q, want final upgraded model", result.Usage.Model)
	}
}

func TestRunLoopSurfaceRefreshWithoutConfigChangeDoesNotMarkEscalate(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		n := requests.Add(1)
		if n == 1 {
			if len(req.Tools) != 1 || tooldef.Name(req.Tools[0]) != "invoke_search" {
				t.Fatalf("first round tools = %#v", req.Tools)
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"tc_search","type":"function","function":{"name":"invoke_search","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		if len(req.Tools) != 0 {
			t.Fatalf("second round still advertised consumed tool: %#v", req.Tools)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"北京晴"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &grantRetireCallbacks{mockCallbacks: &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    3,
		sysPrompt:  "light fence",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("invoke_search", "Search", map[string]interface{}{"type": "object"})},
		toolResult: "beijing weather",
	}}
	result := RunLoop(cb, "北京天气", nil, server.Client())
	if result.Error != "" || result.Text != "北京晴" {
		t.Fatalf("result=%+v", result)
	}
	if result.Route.Source == "escalate" {
		t.Fatalf("consumed lookup marked as model escalate: %+v", result.Route)
	}
	if cb.refreshes != 1 {
		t.Fatalf("surface refreshes = %d, want 1", cb.refreshes)
	}
}

func TestRunLoopRefreshesEveryExecutedToolAfterBatchCommit(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"tc_first","type":"function","function":{"name":"first","arguments":"{}"}},{"id":"tc_second","type":"function","function":{"name":"second","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		if len(req.Tools) != 1 || tooldef.Name(req.Tools[0]) != "after_batch" {
			t.Fatalf("next request tools = %#v, want committed batch surface", req.Tools)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &perToolSurfaceRefreshCallbacks{mockCallbacks: &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 3,
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("first", "First", map[string]interface{}{"type": "object"}),
			tooldef.BuildToolDef("second", "Second", map[string]interface{}{"type": "object"}),
		},
		toolResult: "ok",
	}}
	result := RunLoop(cb, "run both", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if got, want := cb.refreshed, []string{"first", "second"}; !slices.Equal(got, want) {
		t.Fatalf("refresh callbacks=%v, want %v", got, want)
	}
}

func TestRunLoopRefreshesOnlyAfterHooksCommit(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"tc_commit","type":"function","function":{"name":"work","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		if len(req.Tools) != 1 || tooldef.Name(req.Tools[0]) != "after_commit" {
			t.Fatalf("next request tools = %#v, want post-commit surface", req.Tools)
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &postCommitSurfaceRefreshCallbacks{mockCallbacks: &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 3,
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("work", "Work", map[string]interface{}{"type": "object"}),
		},
		toolResult: "ok",
	}}
	// Deliberately pass a different hooks object. This mirrors the public API
	// contract: batch durability belongs to hooks, while tool-surface ownership
	// belongs to callbacks.
	hooks := cb
	result := RunLoop(cb, "run", nil, server.Client(), hooks)
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if !cb.committed || !slices.Equal(cb.refreshed, []string{"work"}) {
		t.Fatalf("committed=%v refreshed=%v", cb.committed, cb.refreshed)
	}
	// One BuildTools call belongs to each of the two wire requests. In
	// particular, RefreshAfterToolExecution must not render a third, unowned
	// intermediate surface after the batch commit and before the successor
	// request boundary.
	if cb.buildToolsCalls != 2 {
		t.Fatalf("BuildTools calls = %d, want exactly 2 request-owned renders", cb.buildToolsCalls)
	}
}

type grantRetireCallbacks struct {
	*mockCallbacks
	refreshes int
}

func (m *grantRetireCallbacks) RefreshAfterToolExecution(string) bool {
	m.refreshes++
	m.tools = nil
	return true
}

func TestDoLLMRequestWithToolsStreamDoesNotFallbackAfterRequestCancellation(t *testing.T) {
	var requests atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests.Add(1)
		cancel()
		return nil, fmt.Errorf("stream failure")
	})}
	_, err := doLLMRequestWithToolsStream(ctx, corelib.MaclawLLMConfig{
		URL: "https://llm.test", Model: "test", Key: "test-key",
	}, []interface{}{map[string]string{"role": "user", "content": "hi"}}, nil, client, nil)
	if !strings.Contains(fmt.Sprint(err), "stream failure") {
		t.Fatalf("error = %v, want the original streaming error after cancellation", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d, want only the streaming request", requests.Load())
	}
}

func TestRunLoopMoAReferenceUsesModelRequestTimeout(t *testing.T) {
	var observed time.Duration
	var requestModels []string
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		deadline, ok := req.Context().Deadline()
		if !ok {
			return nil, fmt.Errorf("MoA reference request missing deadline")
		}
		var body struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		requestModels = append(requestModels, body.Model)
		if body.Model == "advisor" {
			observed = time.Until(deadline)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"advice"}}]}`)),
		}, nil
	})}
	cb := &moaMockCallbacks{mockCallbacks: &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "primary", Key: "test-key"},
		maxIter:   1,
		sysPrompt: "sys",
	}, preset: moa.ResolvedPreset{
		Name:                "timeout-test",
		Enabled:             true,
		ReferenceTimeoutSec: corelib.MaxAgentTimeoutSec,
		References: []moa.ResolvedRef{{
			Label:  "advisor",
			Config: corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "advisor", Key: "test-key", TimeoutSec: corelib.MinAgentTimeoutSec},
		}},
	}}

	result := RunLoop(cb, "review", nil, client)
	if result.Error != "" || result.Text != "advice" {
		t.Fatalf("result=%+v", result)
	}
	if !slices.Contains(requestModels, "advisor") {
		t.Fatalf("requests = %v, expected advisor request", requestModels)
	}
	want := time.Duration(corelib.MinAgentTimeoutSec) * time.Second
	if observed > want || observed < want-2*time.Second {
		t.Fatalf("MoA reference deadline = %s, want approximately %s", observed, want)
	}
}

func TestRunLoopMoAReferenceDisablesHiddenCompatibilitySuccessor(t *testing.T) {
	var advisorRequests atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		if body.Model != "advisor" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"primary"}}]}`)),
			}, nil
		}
		advisorRequests.Add(1)
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"compat reject"}}`)),
		}, nil
	})}
	cb := &moaMockCallbacks{mockCallbacks: &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "http://codegen.qianxin-inc.cn/api/v1", Model: "primary", Key: "test-key"},
		maxIter:   1,
		sysPrompt: "sys",
	}, preset: moa.ResolvedPreset{
		Name: "no-hidden-advisor-successor", Enabled: true, FanoutMaxIterations: 1,
		References: []moa.ResolvedRef{{
			Label:  "advisor",
			Config: corelib.MaclawLLMConfig{URL: "http://codegen.qianxin-inc.cn/api/v1", Model: "advisor", Key: "test-key"},
		}},
	}}

	result := RunLoop(cb, "review", nil, client)
	if result.Error != "" || result.Text != "primary" {
		t.Fatalf("result=%+v", result)
	}
	if advisorRequests.Load() != 1 {
		t.Fatalf("advisor requests=%d, want exactly one owner-visible request", advisorRequests.Load())
	}
}

func TestRunLoopDoesNotEscalateForRejectedOrSyntheticToolCalls(t *testing.T) {
	tests := []struct {
		name        string
		args        string
		callAllowed map[string]bool
		wantCalls   int
	}{
		{
			name:      "invalid arguments",
			args:      `{`,
			wantCalls: 0,
		},
		{
			name:        "policy denied",
			args:        `{}`,
			callAllowed: map[string]bool{"write_file": false},
			wantCalls:   0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"tc","type":"function","function":{"name":"write_file","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, tt.args)
			}))
			defer server.Close()
			cb := &countingEscalatingToolCallbacks{mockCallbacks: &mockCallbacks{
				config:      corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
				maxIter:     1,
				sysPrompt:   "sys",
				toolResult:  "should not execute",
				callAllowed: tt.callAllowed,
			}}
			result := RunLoop(cb, "write", nil, server.Client(), cb)
			if result.Error != "max iterations reached" {
				t.Fatalf("result=%+v", result)
			}
			if cb.escalations != 0 || cb.refreshes != 0 || cb.executed != 0 {
				t.Fatalf("escalations=%d refreshes=%d executed=%d, want no execution-side hooks", cb.escalations, cb.refreshes, cb.executed)
			}
			if len(cb.toolCalls) != tt.wantCalls {
				t.Fatalf("tool calls=%v, want %d", cb.toolCalls, tt.wantCalls)
			}
		})
	}
}

func TestRunLoopFailedExecutionRefreshesSurfaceWithoutEscalation(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"tc_fail","type":"function","function":{"name":"write_file","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"reported failure"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	cb := &countingEscalatingToolCallbacks{mockCallbacks: &mockCallbacks{
		config:      corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:     3,
		sysPrompt:   "sys",
		toolResult:  "Error: write failed",
		toolOutcome: ToolExecutionOutcomeError,
		tools:       []map[string]interface{}{tooldef.BuildToolDef("write_file", "Write", map[string]interface{}{"type": "object"})},
	}}
	result := RunLoop(cb, "write", nil, server.Client(), cb)
	if result.Error != "" || result.Text != "reported failure" {
		t.Fatalf("result=%+v", result)
	}
	if cb.executed != 1 || cb.refreshes != 1 || cb.escalations != 0 {
		t.Fatalf("executed=%d refreshes=%d escalations=%d", cb.executed, cb.refreshes, cb.escalations)
	}
}

func TestRunLoopProjectsEveryParallelToolCallWithoutOrphans(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []map[string]interface{} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"tc_a","type":"function","function":{"name":"bash","arguments":"{}"}},{"id":"tc_b","type":"function","function":{"name":"bash","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		seen := map[string]string{}
		for _, msg := range req.Messages {
			if msg["role"] == "tool" {
				seen[fmt.Sprint(msg["tool_call_id"])] = fmt.Sprint(msg["content"])
			}
		}
		for _, id := range []string{"tc_a", "tc_b"} {
			if seen[id] != "MODEL_PREVIEW_WITH_HANDLE" {
				t.Fatalf("missing or unprojected tool result %s: %#v", id, seen)
			}
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &projectingCallbacks{mockCallbacks: &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    3,
		sysPrompt:  "sys",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("bash", "Run", map[string]interface{}{"type": "object"})},
		toolResult: strings.Repeat("raw-output-", 1000),
	}}
	result := RunLoop(cb, "run", nil, server.Client(), cb)
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	toolIDs := map[string]bool{}
	var assistantCallIDs map[string]bool
	for _, entry := range result.HistoryDelta {
		switch entry.Role {
		case "assistant":
			data, _ := json.Marshal(entry.ToolCalls)
			var calls []struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(data, &calls) == nil && len(calls) > 0 {
				assistantCallIDs = map[string]bool{}
				for _, call := range calls {
					assistantCallIDs[call.ID] = true
				}
			}
		case "tool":
			toolIDs[entry.ToolCallID] = true
			if entry.Content != "MODEL_PREVIEW_WITH_HANDLE" {
				t.Fatalf("history committed raw result for %s", entry.ToolCallID)
			}
		}
	}
	if len(assistantCallIDs) != 2 || len(toolIDs) != 2 {
		t.Fatalf("parallel group mismatch calls=%v tools=%v", assistantCallIDs, toolIDs)
	}
	for id := range assistantCallIDs {
		if !toolIDs[id] {
			t.Fatalf("orphaned assistant tool call %s", id)
		}
	}
}

func TestRunLoopCommitsOnlyCompleteToolBatch(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		if serverCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"","tool_calls":[{"id":"a","type":"function","function":{"name":"read_file","arguments":"{}"}},{"id":"b","type":"function","function":{"name":"write_file","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	cb := &mockCallbacks{config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 3, sysPrompt: "sys", toolResult: "ok"}
	hooks := &toolBatchCommitCallbacks{}
	result := RunLoop(cb, "task", nil, server.Client(), hooks)
	if result.Error != "" || len(hooks.batches) != 1 {
		t.Fatalf("result=%#v batches=%d", result, len(hooks.batches))
	}
	batch := hooks.batches[0]
	if len(batch) != 3 || batch[0].Role != "assistant" || batch[1].Role != "tool" || batch[2].Role != "tool" {
		t.Fatalf("checkpoint received incomplete/invalid batch: %#v", batch)
	}
	if hooks.metas[0].Sequence != 1 || hooks.metas[0].LastToolName != "write_file" || hooks.metas[0].SideEffectState != "local_committed" {
		t.Fatalf("unexpected metadata: %#v", hooks.metas[0])
	}
	if len(hooks.starts) != 1 || hooks.starts[0].Sequence != 1 || hooks.starts[0].LastToolName != "read_file" || hooks.starts[0].SideEffectState != "external_uncertain" {
		t.Fatalf("unexpected pre-execution metadata: %#v", hooks.starts)
	}
}

func TestRunLoopStopsWhenToolBatchCheckpointFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"","tool_calls":[{"id":"a","type":"function","function":{"name":"write_file","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()
	cb := &mockCallbacks{config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 3, sysPrompt: "sys", toolResult: "ok", tools: []map[string]interface{}{tooldef.BuildToolDef("write_file", "Write", map[string]interface{}{"type": "object"})}}
	hooks := &toolBatchCommitCallbacks{fail: true}
	result := RunLoop(cb, "task", nil, server.Client(), hooks)
	if result.Error != "recovery_checkpoint_failed" || !result.HardExit || len(cb.toolCalls) != 1 || len(hooks.batches) != 1 {
		t.Fatalf("result=%#v calls=%#v batches=%d", result, cb.toolCalls, len(hooks.batches))
	}
}

func TestRunLoopStopsBeforeToolWhenPreExecutionCheckpointFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"","tool_calls":[{"id":"a","type":"function","function":{"name":"write_file","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()
	cb := &mockCallbacks{config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 3, sysPrompt: "sys", toolResult: "ok"}
	hooks := &toolBatchCommitCallbacks{failStart: true}
	result := RunLoop(cb, "task", nil, server.Client(), hooks)
	if result.Error != "recovery_checkpoint_failed" || !result.HardExit || len(cb.toolCalls) != 0 || len(hooks.starts) != 1 || len(hooks.batches) != 0 {
		t.Fatalf("result=%#v calls=%#v starts=%d batches=%d", result, cb.toolCalls, len(hooks.starts), len(hooks.batches))
	}
}

func TestRunLoopAbandonsPreExecutionCheckpointForInteractivePause(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"","tool_calls":[{"id":"ask","type":"function","function":{"name":"ask_user","arguments":"{}"}},{"id":"sibling","type":"function","function":{"name":"write_file","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()
	cb := &mockCallbacks{config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 3, sysPrompt: "sys", toolResult: ToolAskUser(map[string]interface{}{"question": "continue?"}), tools: []map[string]interface{}{
		tooldef.BuildToolDef("ask_user", "Ask the user", map[string]interface{}{"type": "object"}),
		tooldef.BuildToolDef("write_file", "Write", map[string]interface{}{"type": "object"}),
	}}
	hooks := &toolBatchCommitCallbacks{}
	result := RunLoop(cb, "task", nil, server.Client(), hooks)
	if result.AskUser == nil || len(hooks.starts) != 1 || len(hooks.abandons) != 1 || len(hooks.batches) != 0 {
		t.Fatalf("result=%#v starts=%#v abandons=%#v batches=%#v", result, hooks.starts, hooks.abandons, hooks.batches)
	}
	if hooks.abandons[0].Sequence != hooks.starts[0].Sequence {
		t.Fatalf("abandoned wrong batch: start=%#v abandon=%#v", hooks.starts[0], hooks.abandons[0])
	}
}

func TestPreToolCheckpointNamesExternalSend(t *testing.T) {
	calls := []llm.ToolCall{
		{Function: llm.ToolCallFunction{Name: "bash"}},
		{Function: llm.ToolCallFunction{Name: "im_message"}},
	}
	if got := preToolCheckpointToolName(calls); got != "im_message" {
		t.Fatalf("preToolCheckpointToolName = %q, want im_message", got)
	}
	if got := preToolSideEffectState(calls); got != "external_uncertain" {
		t.Fatalf("preToolSideEffectState = %q", got)
	}
	readThenWrite := []llm.ToolCall{
		{Function: llm.ToolCallFunction{Name: "read_file"}},
		{Function: llm.ToolCallFunction{Name: "write_file"}},
	}
	if got := preToolCheckpointToolName(readThenWrite); got != "read_file" {
		t.Fatalf("preToolCheckpointToolName = %q, want read_file", got)
	}
}

func TestSideEffectStateForToolBatchFailsClosedForUnknownTools(t *testing.T) {
	tests := []struct {
		name  string
		tools []string
		want  string
	}{
		{name: "local reads", tools: []string{"read_file", "ripgrep"}, want: "none"},
		{name: "document read", tools: []string{"read_document"}, want: "none"},
		{name: "catalog search", tools: []string{"tools_search"}, want: "none"},
		{name: "catalog search before mutation", tools: []string{"tools_search", "write_file"}, want: "local_committed"},
		{name: "local mutation", tools: []string{"read_file", "apply_patch"}, want: "local_committed"},
		{name: "local mutation with unknown sibling", tools: []string{"write_file", "alarm_set"}, want: "local_committed"},
		{name: "known external", tools: []string{"web_search"}, want: "external_uncertain"},
		{name: "dynamic client tool", tools: []string{"alarm_set"}, want: "external_uncertain"},
		{name: "empty name", tools: []string{""}, want: "external_uncertain"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := make([]llm.ToolCall, 0, len(tt.tools))
			for _, name := range tt.tools {
				calls = append(calls, llm.ToolCall{Function: llm.ToolCallFunction{Name: name}})
			}
			if got := sideEffectStateForToolBatch(calls); got != tt.want {
				t.Fatalf("sideEffectStateForToolBatch(%v) = %q, want %q", tt.tools, got, tt.want)
			}
			pre := "external_uncertain"
			if tt.want == "none" {
				pre = "none"
			}
			if got := preToolSideEffectState(calls); got != pre {
				t.Fatalf("preToolSideEffectState(%v) = %q, want %q", tt.tools, got, pre)
			}
		})
	}
}

func TestCommittedMailboxSideEffectFollowsPairedResult(t *testing.T) {
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	known := []ConversationEntry{{Role: "tool", ToolName: "mailbox_send", Content: notConfigured}}
	uncertain := []ConversationEntry{{Role: "tool", ToolName: "mailbox_send", Content: "[system unknown] " + mailbox.MsgUncertain}}
	confirm := []ConversationEntry{{Role: "tool", ToolName: "mailbox_send", Content: `__ASK_USER__ {"question":"发送?"}`}}
	sent := []ConversationEntry{{Role: "tool", ToolName: "mailbox_send", Content: "邮件已发送"}}
	calls := []llm.ToolCall{{Function: llm.ToolCallFunction{Name: "mailbox_send"}}}

	if got := preToolSideEffectState(calls); got != "external_uncertain" {
		t.Fatalf("pre-tool mailbox_send = %q, want external_uncertain", got)
	}
	if got := sideEffectStateForToolBatch(calls); got != "external_uncertain" {
		t.Fatalf("name-only mailbox_send = %q, want external_uncertain", got)
	}
	if got := sideEffectStateForCommittedBatch(calls, known); got != "none" {
		t.Fatalf("known non-send = %q, want none", got)
	}
	if got := sideEffectStateForCommittedBatch(calls, sent); got != "none" {
		t.Fatalf("known success = %q, want none", got)
	}
	if got := sideEffectStateForCommittedBatch(calls, uncertain); got != "external_uncertain" {
		t.Fatalf("uncertain result = %q", got)
	}
	if got := sideEffectStateForCommittedBatch(calls, nil); got != "external_uncertain" {
		t.Fatalf("missing result = %q", got)
	}
	if got := sideEffectStateForCommittedBatch(calls, confirm); got != "external_uncertain" {
		t.Fatalf("confirmation = %q", got)
	}

	withBash := []llm.ToolCall{
		{Function: llm.ToolCallFunction{Name: "mailbox_send"}},
		{Function: llm.ToolCallFunction{Name: "bash"}},
	}
	if got := sideEffectStateForCommittedBatch(withBash, known); got != "local_committed" {
		t.Fatalf("known mailbox + bash = %q, want local_committed", got)
	}
	withIM := []llm.ToolCall{
		{Function: llm.ToolCallFunction{Name: "mailbox_send"}},
		{Function: llm.ToolCallFunction{Name: "im_message"}},
	}
	if got := sideEffectStateForCommittedBatch(withIM, known); got != "external_uncertain" {
		t.Fatalf("known mailbox + im_message = %q", got)
	}
	if got := committedCheckpointToolName(withIM, known, "mailbox_send"); got != "im_message" {
		t.Fatalf("channel send hidden by a resolved mailbox call: %q", got)
	}
	if got := committedCheckpointToolName(withIM, uncertain, "im_message"); got != "mailbox_send" {
		t.Fatalf("unresolved mailbox hidden by im_message: %q", got)
	}
	if got := committedCheckpointToolName(calls, known, "mailbox_send"); got != "mailbox_send" {
		t.Fatalf("resolved mailbox tool = %q", got)
	}
}

func currentChannelAttachSentence(selection string) string {
	return CurrentChannelAttachResult(selection)
}

func TestCommittedCurrentChannelSendFileIsNotAnExternalSend(t *testing.T) {
	attached := []ConversationEntry{{Role: "tool", ToolName: "send_file", Content: currentChannelAttachSentence("selection:chat")}}
	missing := []ConversationEntry(nil)
	rejected := []ConversationEntry{{Role: "tool", ToolName: "send_file", Content: "[system rejected] " + currentChannelAttachSentence("selection:chat")}}
	imSender := []ConversationEntry{{Role: "tool", ToolName: "send_file", Content: "Delivered the bound document through the desktop IM sender (delivery record selection:im). The file is also attached to this reply. This result is the delivery confirmation. Do not generate another document."}}
	calls := []llm.ToolCall{{Function: llm.ToolCallFunction{Name: "send_file"}}}

	if got := preToolSideEffectState(calls); got != "external_uncertain" {
		t.Fatalf("pre-tool send_file = %q, want external_uncertain", got)
	}
	if got := sideEffectStateForToolBatch(calls); got != "external_uncertain" {
		t.Fatalf("name-only send_file = %q, want external_uncertain", got)
	}
	if got := sideEffectStateForCommittedBatch(calls, attached); got != "none" {
		t.Fatalf("current-channel attach = %q, want none", got)
	}
	if got := sideEffectStateForCommittedBatch(calls, missing); got != "external_uncertain" {
		t.Fatalf("missing send_file result = %q", got)
	}
	if got := sideEffectStateForCommittedBatch(calls, rejected); got != "external_uncertain" {
		t.Fatalf("rejected send_file = %q", got)
	}
	if got := sideEffectStateForCommittedBatch(calls, imSender); got != "external_uncertain" {
		t.Fatalf("desktop IM sender = %q, want external_uncertain", got)
	}

	withBash := []llm.ToolCall{
		{Function: llm.ToolCallFunction{Name: "send_file"}},
		{Function: llm.ToolCallFunction{Name: "bash"}},
	}
	if got := sideEffectStateForCommittedBatch(withBash, attached); got != "local_committed" {
		t.Fatalf("known send_file + bash = %q, want local_committed", got)
	}
	if got := committedCheckpointToolName(withBash, attached, "bash"); got != "bash" {
		t.Fatalf("known send_file hid the local edit: %q", got)
	}
	withIM := []llm.ToolCall{
		{Function: llm.ToolCallFunction{Name: "send_file"}},
		{Function: llm.ToolCallFunction{Name: "im_message"}},
	}
	if got := sideEffectStateForCommittedBatch(withIM, attached); got != "external_uncertain" {
		t.Fatalf("known send_file + im_message = %q", got)
	}
	if got := committedCheckpointToolName(withIM, attached, "send_file"); got != "im_message" {
		t.Fatalf("known send_file hid im_message: %q", got)
	}
	if got := committedCheckpointToolName(withIM, imSender, "im_message"); got != "send_file" {
		t.Fatalf("unresolved send_file hidden by im_message: %q", got)
	}
	mixed := append(append([]ConversationEntry{}, imSender...), attached...)
	if got := sideEffectStateForCommittedBatch(calls, mixed); got != "external_uncertain" {
		t.Fatalf("one batch that both attaches and sends = %q", got)
	}
	quoted := currentChannelAttachSentence("selection:chat") + " Tell the user it was sent."
	if CurrentChannelAttachCommitted(quoted) {
		t.Fatal("a sentence after the commit was accepted")
	}
	if !CurrentChannelAttachCommitted(currentChannelAttachSentence("selection:chat")) {
		t.Fatal("the host sentence was not the commit")
	}
}

func TestRunLoop_StripsRolePrefixFromFinalTextAndReasoning(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":              "assistant",
						"content":           "Answer kept.\n\nBrowser: duplicated browser instruction",
						"reasoning_content": "thinking kept\nBrowser: hidden browser instruction",
					},
					"finish_reason": "stop",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:   1,
		sysPrompt: "You are a helpful assistant.",
	}

	result := RunLoop(cb, "test", nil, nil)
	if result.Text != "Answer kept." {
		t.Fatalf("Text = %q, want sanitized answer", result.Text)
	}
	if strings.Contains(result.Text, "Browser:") {
		t.Fatalf("role prefix leaked in final text: %q", result.Text)
	}
}

func TestRunLoop_StripsRolePrefixFromStreamingTokens(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Answer kept.\n"},"finish_reason":""}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Browser: duplicated browser instruction"},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:   1,
		sysPrompt: "You are a helpful assistant.",
	}

	result := RunLoop(cb, "test", nil, nil)
	if result.Text != "Answer kept." {
		t.Fatalf("Text = %q, want sanitized answer", result.Text)
	}
	streamed := strings.Join(cb.tokens, "")
	if strings.Contains(streamed, "Browser:") {
		t.Fatalf("role prefix leaked in streaming tokens: %q", streamed)
	}
	if strings.TrimSpace(streamed) != "Answer kept." {
		t.Fatalf("streamed = %q, want sanitized answer", streamed)
	}
}

func TestRunLoop_WithToolCall_ExecutesAndContinues(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var resp map[string]interface{}
		if callCount == 1 {
			// First call: return a tool call.
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "",
							"tool_calls": []map[string]interface{}{
								{
									"id":   "call_1",
									"type": "function",
									"function": map[string]interface{}{
										"name":      "bash",
										"arguments": `{"command":"echo hello"}`,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			}
		} else {
			// Second call: return final text.
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "Done! The command output: hello",
						},
						"finish_reason": "stop",
					},
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:   server.URL,
			Model: "test",
			Key:   "test-key",
		},
		maxIter:    10,
		sysPrompt:  "You are a helpful assistant.",
		toolResult: "hello\n",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})},
	}

	result := RunLoop(cb, "run echo hello", nil, nil)

	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	if !strings.Contains(result.Text, "Done!") {
		t.Fatalf("unexpected text: %q", result.Text)
	}
	if result.Iterations != 2 {
		t.Fatalf("expected 2 iterations, got %d", result.Iterations)
	}
	if result.ToolCalls != 1 {
		t.Fatalf("expected 1 tool call, got %d", result.ToolCalls)
	}
	if len(cb.toolCalls) != 1 || cb.toolCalls[0] != "bash" {
		t.Fatalf("unexpected tool calls: %v", cb.toolCalls)
	}
}

type unsettledEffectCallbacks struct {
	*mockCallbacks
}

func (u *unsettledEffectCallbacks) RequiredEffectUnsettled() bool { return true }

func TestRunLoopToolLessStopIsNotSuccessWhileRequiredEffectIsUnsettled(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "required_effect") || strings.Contains(string(body), "[系统]") {
			t.Errorf("unsettled stop inserted a user message: %s", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"choices": []map[string]interface{}{{
				"message":       map[string]interface{}{"role": "assistant", "content": "还没发出去"},
				"finish_reason": "stop",
			}},
		})
	}))
	defer server.Close()
	cb := &unsettledEffectCallbacks{mockCallbacks: &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:   8,
		sysPrompt: "sys",
	}}
	result := RunLoop(cb, "向 znsoft@163.com 发邮件报告系统状态", nil, nil)
	if result.Error != "required_effect_unsettled" || !result.HardExit {
		t.Fatalf("result=%+v", result)
	}
	if result.Text != "还没发出去" {
		t.Fatalf("text=%q", result.Text)
	}
	if callCount != 2 {
		t.Fatalf("calls=%d", callCount)
	}
}

type checklistGuardCallbacks struct {
	*mockCallbacks
	open bool
}

func (c *checklistGuardCallbacks) OpenChecklistNudge() string {
	if c == nil || !c.open {
		return ""
	}
	return "[系统] 清单未关闭，请调用 todo_write。expected_revision=3 expected_version=4"
}

func (c *checklistGuardCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	if name == "todo_write" {
		c.open = false
	}
	return c.mockCallbacks.ExecuteToolStructured(name, args)
}

func TestNoteChecklistDeliverableKeepsLaterReport(t *testing.T) {
	const aside = "looking"
	const report = "The footer HUD is complete and verified. ctest passed 1/1 and snake.exe --selftest reported gui ok."
	kept := noteChecklistDeliverable("", aside)
	if kept != aside {
		t.Fatalf("first note: %q", kept)
	}
	kept = noteChecklistDeliverable(kept, report)
	if kept != report {
		t.Fatalf("later report dropped: %q", kept)
	}
	kept = noteChecklistDeliverable(kept, "已勾选")
	if kept != report {
		t.Fatalf("ack replaced report: %q", kept)
	}
	if got := noteChecklistDeliverable(report, llm.MalformedContentToolCallErrorMsg); got != report {
		t.Fatalf("malformed replaced report: %q", got)
	}
}

func TestPreferChecklistDeliverable(t *testing.T) {
	const report = "The footer HUD is complete and verified. ctest passed 1/1 and snake.exe --selftest reported gui ok."
	if got := preferChecklistDeliverable(report, "已勾选"); got != report {
		t.Fatalf("ack replaced report: %q", got)
	}
	const failure = "selftest failed: footer pod missing"
	if got := preferChecklistDeliverable(report, failure); got != failure {
		t.Fatalf("failure was discarded: %q", got)
	}
	if got := preferChecklistDeliverable(report, "no error"); got != report {
		t.Fatalf("benign short note replaced report: %q", got)
	}
	if got := preferChecklistDeliverable(report, "0 tests failed"); got != report {
		t.Fatalf("passing count replaced report: %q", got)
	}
	if got := preferChecklistDeliverable(report, ""); got != report {
		t.Fatalf("empty follow-up: %q", got)
	}
	longer := report + " Widest status bar still fits."
	if got := preferChecklistDeliverable(report, longer); got != longer {
		t.Fatalf("longer follow-up: %q", got)
	}
	if got := preferChecklistDeliverable(llm.MalformedContentToolCallErrorMsg, "已勾选"); got != "已勾选" {
		t.Fatalf("malformed pre-answer kept: %q", got)
	}
}

func TestRunLoopOpenChecklistNudgeThenCloseKeepsDeliverable(t *testing.T) {
	const deliverable = "The modernization change is complete and verified. The footer HUD paints a mint score pod, ctest passed 1/1, and snake.exe --selftest reported gui ok."
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		body, _ := io.ReadAll(r.Body)
		var resp map[string]interface{}
		switch callCount {
		case 1:
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message":       map[string]interface{}{"role": "assistant", "content": deliverable},
					"finish_reason": "stop",
				}},
			}
		case 2:
			if !strings.Contains(string(body), "清单未关闭") || !strings.Contains(string(body), "expected_revision=3") {
				t.Errorf("checklist nudge missing from follow-up request")
			}
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]interface{}{{
							"id":   "call_todo",
							"type": "function",
							"function": map[string]interface{}{
								"name":      "todo_write",
								"arguments": `{"merge":true}`,
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			}
		default:
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message":       map[string]interface{}{"role": "assistant", "content": "已勾选"},
					"finish_reason": "stop",
				}},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()
	cb := &checklistGuardCallbacks{
		mockCallbacks: &mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    8,
			sysPrompt:  "sys",
			toolResult: "checklist updated",
			tools:      []map[string]interface{}{tooldef.BuildToolDef("todo_write", "update checklist", map[string]interface{}{"type": "object"})},
		},
		open: true,
	}
	result := RunLoop(cb, "继续做完页脚", nil, nil)
	if result.Error != "" || result.HardExit {
		t.Fatalf("result=%+v", result)
	}
	if result.Text != deliverable {
		t.Fatalf("text=%q", result.Text)
	}
	if result.Iterations != 3 || result.ToolCalls != 1 {
		t.Fatalf("iterations=%d tools=%d", result.Iterations, result.ToolCalls)
	}
	if cb.open {
		t.Fatal("checklist still open after todo_write")
	}
}

func TestRunLoopOpenChecklistKeepsLaterReportNotFirstAside(t *testing.T) {
	const report = "The footer HUD is complete and verified. ctest passed 1/1 and snake.exe --selftest reported gui ok."
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var resp map[string]interface{}
		switch callCount {
		case 2:
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message": map[string]interface{}{
						"role": "assistant", "content": "",
						"tool_calls": []map[string]interface{}{{
							"id": "call_bash", "type": "function",
							"function": map[string]interface{}{"name": "bash", "arguments": `{"command":"cmake --build build"}`},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			}
		case 3:
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message":       map[string]interface{}{"role": "assistant", "content": report},
					"finish_reason": "stop",
				}},
			}
		case 4:
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message": map[string]interface{}{
						"role": "assistant", "content": "",
						"tool_calls": []map[string]interface{}{{
							"id": "call_todo", "type": "function",
							"function": map[string]interface{}{"name": "todo_write", "arguments": `{"merge":true}`},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			}
		case 1:
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message":       map[string]interface{}{"role": "assistant", "content": "looking"},
					"finish_reason": "stop",
				}},
			}
		default:
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message":       map[string]interface{}{"role": "assistant", "content": "已勾选"},
					"finish_reason": "stop",
				}},
			}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()
	cb := &checklistGuardCallbacks{
		mockCallbacks: &mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    8,
			sysPrompt:  "sys",
			toolResult: "ok",
			tools: []map[string]interface{}{
				tooldef.BuildToolDef("bash", "run", map[string]interface{}{"type": "object"}),
				tooldef.BuildToolDef("todo_write", "update checklist", map[string]interface{}{"type": "object"}),
			},
		},
		open: true,
	}
	result := RunLoop(cb, "继续做完页脚", nil, nil)
	if result.Error != "" || result.HardExit {
		t.Fatalf("result=%+v", result)
	}
	if result.Text != report {
		t.Fatalf("text=%q", result.Text)
	}
	if result.Iterations != 5 || result.ToolCalls != 2 {
		t.Fatalf("iterations=%d tools=%d", result.Iterations, result.ToolCalls)
	}
}

func TestRunLoopOpenChecklistNudgesAreBounded(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var resp map[string]interface{}
		if callCount%2 == 0 {
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message": map[string]interface{}{
						"role": "assistant", "content": "",
						"tool_calls": []map[string]interface{}{{
							"id": "call_bash", "type": "function",
							"function": map[string]interface{}{"name": "bash", "arguments": `{"command":"echo x"}`},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			}
		} else {
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message":       map[string]interface{}{"role": "assistant", "content": "still open"},
					"finish_reason": "stop",
				}},
			}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()
	inner := &checklistGuardCallbacks{
		mockCallbacks: &mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    8,
			sysPrompt:  "sys",
			toolResult: "ok",
			tools:      []map[string]interface{}{tooldef.BuildToolDef("bash", "run", map[string]interface{}{"type": "object"})},
		},
		open: true,
	}
	result := RunLoop(&alwaysOpenChecklist{checklistGuardCallbacks: inner}, "继续", nil, nil)
	if result.Error != ErrChecklistUnsettled || !result.HardExit {
		t.Fatalf("result=%+v", result)
	}
	// prose, tool, prose, tool, prose. The third open stop exits even though
	// each tool reset the consecutive count.
	if callCount != 5 {
		t.Fatalf("calls=%d", callCount)
	}
}

func TestRunLoopOpenChecklistIgnoredIsNotSuccess(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"choices": []map[string]interface{}{{
				"message":       map[string]interface{}{"role": "assistant", "content": "The footer HUD is done."},
				"finish_reason": "stop",
			}},
		})
	}))
	defer server.Close()
	cb := &checklistGuardCallbacks{
		mockCallbacks: &mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:   8,
			sysPrompt: "sys",
		},
		open: true,
	}
	result := RunLoop(cb, "继续做完页脚", nil, nil)
	if result.Error != ErrChecklistUnsettled || !result.HardExit {
		t.Fatalf("result=%+v", result)
	}
	if result.Text != "The footer HUD is done." {
		t.Fatalf("text=%q", result.Text)
	}
	if callCount != 2 {
		t.Fatalf("calls=%d", callCount)
	}
}

func TestRunLoopOpenChecklistToolCallResetsProseStopBudget(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var resp map[string]interface{}
		if callCount == 2 {
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]interface{}{{
							"id":   "call_bash",
							"type": "function",
							"function": map[string]interface{}{
								"name":      "bash",
								"arguments": `{"command":"cmake --build build"}`,
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
			}
		} else {
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{{
					"message":       map[string]interface{}{"role": "assistant", "content": "still working on the footer"},
					"finish_reason": "stop",
				}},
			}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()
	inner := &checklistGuardCallbacks{
		mockCallbacks: &mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    8,
			sysPrompt:  "sys",
			toolResult: "build ok",
			tools:      []map[string]interface{}{tooldef.BuildToolDef("bash", "run", map[string]interface{}{"type": "object"})},
		},
		open: true,
	}
	result := RunLoop(&alwaysOpenChecklist{checklistGuardCallbacks: inner}, "继续", nil, nil)
	if result.Error != ErrChecklistUnsettled || !result.HardExit {
		t.Fatalf("result=%+v", result)
	}
	// prose, tool, prose (budget reset), prose (exhausted) = 4 calls.
	// Without the reset the third call would already hard-exit.
	if callCount != 4 {
		t.Fatalf("calls=%d", callCount)
	}
}

type alwaysOpenChecklist struct {
	*checklistGuardCallbacks
}

func (c *alwaysOpenChecklist) OpenChecklistNudge() string {
	return "[系统] 清单未关闭，请调用 todo_write。expected_revision=3 expected_version=4"
}

func (c *alwaysOpenChecklist) ExecuteToolStructured(name, args string) ToolExecutionResult {
	return c.mockCallbacks.ExecuteToolStructured(name, args)
}

func TestRunLoop_EarlyStopBudgetAfterFirstRound(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var resp map[string]interface{}
		if callCount == 1 {
			resp = map[string]interface{}{
				"usage": map[string]interface{}{
					"prompt_tokens":     100,
					"completion_tokens": 20,
					"total_tokens":      120,
				},
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "",
							"tool_calls": []map[string]interface{}{
								{
									"id":   "call_1",
									"type": "function",
									"function": map[string]interface{}{
										"name":      "bash",
										"arguments": `{"command":"echo x"}`,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			}
		} else {
			// Should not be reached when EarlyStop fires after first usage.
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "should not run",
						},
						"finish_reason": "stop",
					},
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &budgetStopCallbacks{
		mockCallbacks: &mockCallbacks{
			config: corelib.MaclawLLMConfig{
				URL:   server.URL,
				Model: "test",
				Key:   "test-key",
			},
			maxIter:    10,
			sysPrompt:  "sys",
			toolResult: "ok",
		},
		earlyAfter: 1,
	}
	result := RunLoop(cb, "budget mid-loop", nil, nil)
	if result.Error != "daily_llm_budget_exceeded" {
		t.Fatalf("error=%q text=%q", result.Error, result.Text)
	}
	if result.Text != "budget test stop" {
		t.Fatalf("text=%q", result.Text)
	}
	if !result.HardExit {
		t.Fatal("expected HardExit")
	}
	if callCount != 1 {
		t.Fatalf("expected 1 LLM call, got %d", callCount)
	}
	if cb.usageRounds != 1 {
		t.Fatalf("usageRounds=%d", cb.usageRounds)
	}
}

// TestRunLoop_EarlyStopCleanCompletionSkipsClosingCall covers the code-less
// EarlyStop shape: the host declares the turn's goal reached after a tool
// round (artifact delivered, plan exhausted), so the loop ends without Error
// and without one more LLM request, falling back to the last assistant text.
func TestRunLoop_EarlyStopCleanCompletionSkipsClosingCall(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var resp map[string]interface{}
		if callCount == 1 {
			resp = map[string]interface{}{
				"usage": map[string]interface{}{
					"prompt_tokens":     100,
					"completion_tokens": 20,
					"total_tokens":      120,
				},
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "deck written, delivering now",
							"tool_calls": []map[string]interface{}{
								{
									"id":   "call_1",
									"type": "function",
									"function": map[string]interface{}{
										"name":      "send_file",
										"arguments": `{}`,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			}
		} else {
			// Must not be reached: the clean stop replaces the closing call.
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "should not run",
						},
						"finish_reason": "stop",
					},
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &budgetStopCallbacks{
		mockCallbacks: &mockCallbacks{
			config: corelib.MaclawLLMConfig{
				URL:   server.URL,
				Model: "test",
				Key:   "test-key",
			},
			maxIter:    10,
			sysPrompt:  "sys",
			toolResult: "ok",
		},
		earlyAfter: 1,
	}
	cb.cleanStop = true
	result := RunLoop(cb, "deliver the deck", nil, nil)
	if result.Error != "" {
		t.Fatalf("clean stop must not set Error, got %q", result.Error)
	}
	if result.HardExit {
		t.Fatal("clean stop must not be a HardExit")
	}
	if result.Text != "deck written, delivering now" {
		t.Fatalf("text=%q, want last assistant content fallback", result.Text)
	}
	if callCount != 1 {
		t.Fatalf("expected 1 LLM call, got %d", callCount)
	}
}

func TestRunLoop_UsesResponsesWireAPI(t *testing.T) {
	var gotPath string
	var gotBody map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_test","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}]}`))
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:     server.URL + "/v1",
			Model:   "test",
			Key:     "test-key",
			WireAPI: "responses",
		},
		maxIter:   3,
		sysPrompt: "You are a helpful assistant.",
	}

	result := RunLoop(cb, "hi", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("RunLoop result = %+v, want done without error", result)
	}
	if gotPath != "/v1/responses" {
		t.Fatalf("path = %q, want /v1/responses", gotPath)
	}
	if _, ok := gotBody["input"]; !ok {
		t.Fatalf("request body missing Responses input: %#v", gotBody)
	}
	if _, ok := gotBody["messages"]; ok {
		t.Fatalf("request body leaked chat messages: %#v", gotBody)
	}
	if strings.Join(cb.tokens, "") != "done" {
		t.Fatalf("stream fallback tokens = %#v, want done", cb.tokens)
	}
}

func TestRunLoop_ResponsesWireAPIExecutesTools(t *testing.T) {
	callCount := 0
	var secondBody map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		if r.URL.Path != "/v1/responses" {
			t.Fatalf("path = %q, want /v1/responses", r.URL.Path)
		}
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		if callCount == 1 {
			_, _ = w.Write([]byte(`{"id":"resp_tool","output":[{"type":"function_call","call_id":"call_1","name":"bash","arguments":"{\"command\":\"echo hi\"}"}]}`))
			return
		}
		secondBody = body
		_, _ = w.Write([]byte(`{"id":"resp_done","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"tool done"}]}]}`))
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:     server.URL + "/v1",
			Model:   "test",
			Key:     "test-key",
			WireAPI: "responses",
		},
		maxIter:    5,
		sysPrompt:  "You are a helpful assistant.",
		toolResult: "hi\n",
		tools: []map[string]interface{}{{
			"type": "function",
			"function": map[string]interface{}{
				"name":        "bash",
				"description": "run command",
				"parameters": map[string]interface{}{
					"type":       "object",
					"properties": map[string]interface{}{"command": map[string]interface{}{"type": "string"}},
				},
			},
		}},
	}

	result := RunLoop(cb, "run echo hi", nil, server.Client())
	if result.Error != "" || result.Text != "tool done" {
		t.Fatalf("RunLoop result = %+v, want tool done without error", result)
	}
	if result.ToolCalls != 1 || len(cb.toolCalls) != 1 || cb.toolCalls[0] != "bash" {
		t.Fatalf("tool calls result=%d executed=%v, want one bash", result.ToolCalls, cb.toolCalls)
	}
	input, ok := secondBody["input"].([]interface{})
	if !ok {
		t.Fatalf("second request input = %#v, want array", secondBody["input"])
	}
	if !responsesInputHasType(input, "function_call") || !responsesInputHasType(input, "function_call_output") {
		t.Fatalf("second request missing function_call/function_call_output: %#v", input)
	}
	if _, ok := secondBody["messages"]; ok {
		t.Fatalf("second request leaked chat messages: %#v", secondBody)
	}
}

func TestRunLoop_ToolAuthorizerBlocksExecution(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var resp map[string]interface{}
		if callCount == 1 {
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "",
							"tool_calls": []map[string]interface{}{
								{
									"id":   "call_1",
									"type": "function",
									"function": map[string]interface{}{
										"name":      "task",
										"arguments": `{"action":"run"}`,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			}
		} else {
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "blocked",
						},
						"finish_reason": "stop",
					},
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:   server.URL,
			Model: "test",
			Key:   "test-key",
		},
		maxIter:   10,
		sysPrompt: "You are a helpful assistant.",
		allowed:   map[string]bool{"ssh": true},
	}

	result := RunLoop(cb, "run a task", nil, nil)

	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	if len(cb.toolCalls) != 0 {
		t.Fatalf("blocked tool should not reach ExecuteTool, got calls: %v", cb.toolCalls)
	}
	if len(cb.toolEvents) != 0 {
		t.Fatalf("blocked tool should not emit OnToolCall, got events: %v", cb.toolEvents)
	}
	if result.ToolCalls != 1 {
		t.Fatalf("expected blocked tool call to be counted, got %d", result.ToolCalls)
	}
}

type lightProfileCallbacks struct {
	*mockCallbacks
	profile PromptProfile
}

func (c *lightProfileCallbacks) CurrentPromptProfile() PromptProfile { return c.profile }

type capabilityLightProfileCallbacks struct {
	*lightProfileCallbacks
	allowed map[string]bool
}

func (c *capabilityLightProfileCallbacks) IsToolAllowedForPromptProfile(name string, profile PromptProfile) bool {
	if !profile.IsLight() {
		return true
	}
	return c.allowed[name]
}

func TestAuthorizeLoopTool_HostAuthorizerDenyDoesNotSuggestLightUpgrade(t *testing.T) {
	ResetPromptProfileStatsForTest()
	cb := &lightProfileCallbacks{
		mockCallbacks: &mockCallbacks{
			allowed: map[string]bool{"web_search": true},
		},
		profile: PromptProfileLight,
	}
	res, denied := authorizeLoopTool(cb, "write_file", `{"path":"out.md"}`)
	if !denied {
		t.Fatal("expected host authorizer deny")
	}
	if strings.Contains(res.Result, "light prompt profile") || strings.Contains(res.Result, "full for full tools") || strings.Contains(res.Result, PromptProfileEnvKey) {
		t.Fatalf("host grant deny leaked light-upgrade guidance: %q", res.Result)
	}
	if strings.Contains(res.Result, "lookup already returned evidence") {
		t.Fatalf("generic host policy deny used lookup-only copy: %q", res.Result)
	}
	if !strings.Contains(res.Result, "do not ask the user to re-authorize") {
		t.Fatalf("result=%q", res.Result)
	}
	if st := GetPromptProfileStats(); st.LightToolDenies != 0 {
		t.Fatalf("host authorizer deny counted as light misroute: %+v", st)
	}
	fetch, deniedFetch := authorizeLoopTool(cb, "web_fetch", `{"url":"https://example.com"}`)
	if !deniedFetch || strings.Contains(fetch.Result, "light prompt profile") {
		t.Fatalf("light-safe name still on a closed host surface must not upgrade: denied=%v result=%q", deniedFetch, fetch.Result)
	}
}

type lookupDenialPresenterCallbacks struct {
	*lightProfileCallbacks
}

func (c *lookupDenialPresenterCallbacks) ToolDenialMessage(name string) string {
	return fmt.Sprintf("custom deny %s", name)
}

func TestAuthorizeLoopTool_HostPresenterOverridesGenericDeny(t *testing.T) {
	cb := &lookupDenialPresenterCallbacks{lightProfileCallbacks: &lightProfileCallbacks{
		mockCallbacks: &mockCallbacks{allowed: map[string]bool{}},
		profile:       PromptProfileLight,
	}}
	res, denied := authorizeLoopTool(cb, "write_file", `{}`)
	if !denied || res.Result != "custom deny write_file" {
		t.Fatalf("denied=%v result=%q", denied, res.Result)
	}
}

func TestAuthorizeLoopTool_LightProfileDeniesBash(t *testing.T) {
	ResetPromptProfileStatsForTest()
	cb := &lightProfileCallbacks{
		mockCallbacks: &mockCallbacks{
			// Host policy allows everything; light profile still blocks bash.
			toolResult: "should not run",
		},
		profile: PromptProfileLight,
	}
	res, denied := authorizeLoopTool(cb, "bash", `{"command":"ls"}`)
	if !denied {
		t.Fatal("expected light deny")
	}
	if res.Outcome != ToolExecutionOutcomeError {
		t.Fatalf("outcome=%s", res.Outcome)
	}
	if !strings.Contains(res.Result, "light prompt profile") {
		t.Fatalf("result=%q", res.Result)
	}
	st := GetPromptProfileStats()
	if st.LightToolDenies != 1 || st.LastDeniedTool != "bash" {
		t.Fatalf("stats=%+v", st)
	}
	// Allowlisted light tool should pass light guard (no host authorizer limits).
	res2, denied2 := authorizeLoopTool(cb, "web_search", `{}`)
	if denied2 {
		t.Fatalf("web_search should not be light-denied: %+v", res2)
	}
	if _, denied := authorizeLoopTool(cb, "database", `{"action":"query","sql":"select 1"}`); denied {
		t.Fatal("database query should be allowed on light")
	}
	writeRes, writeDenied := authorizeLoopTool(cb, "database", `{"action":"execute","sql":"delete from t"}`)
	if !writeDenied || !strings.Contains(writeRes.Result, "light prompt profile") {
		t.Fatalf("database execute should be light-denied: denied=%v result=%q", writeDenied, writeRes.Result)
	}
}

func TestAuthorizeLoopTool_LightProfileUsesHostCapabilityBoundaryForOpaqueNames(t *testing.T) {
	ResetPromptProfileStatsForTest()
	cb := &capabilityLightProfileCallbacks{
		lightProfileCallbacks: &lightProfileCallbacks{
			mockCallbacks: &mockCallbacks{toolResult: "ok"},
			profile:       PromptProfileLight,
		},
		allowed: map[string]bool{
			"invoke_readonly_grant": true,
			"invoke_external_grant": false,
			"web_search":            true,
		},
	}
	if _, denied := authorizeLoopTool(cb, "invoke_readonly_grant", `{}`); denied {
		t.Fatal("host-approved opaque read-only grant was rejected by its transport name")
	}
	if res, denied := authorizeLoopTool(cb, "invoke_external_grant", `{}`); !denied || !strings.Contains(res.Result, "light prompt profile") {
		t.Fatalf("host-denied external grant bypassed light policy: denied=%v result=%q", denied, res.Result)
	}
	if _, denied := authorizeLoopTool(cb, "web_search", `{}`); denied {
		t.Fatal("static light-safe tool should retain its host policy decision")
	}
}

type lightUpgradeCallbacks struct {
	*mockCallbacks
	profile  PromptProfile
	upgraded bool
	sys      string
	toolDefs []map[string]interface{}
}

func (c *lightUpgradeCallbacks) CurrentPromptProfile() PromptProfile { return c.profile }
func (c *lightUpgradeCallbacks) UpgradeLightPromptToFull(reason string) bool {
	if !c.profile.IsLight() {
		return false
	}
	c.profile = PromptProfileFull
	c.upgraded = true
	c.sys = "FULL SYSTEM " + reason
	c.toolDefs = []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "bash"}},
		{"type": "function", "function": map[string]interface{}{"name": "web_search"}},
	}
	return true
}
func (c *lightUpgradeCallbacks) BuildSystemPrompt(string, bool) string { return c.sys }
func (c *lightUpgradeCallbacks) BuildTools(string) []map[string]interface{} {
	return c.toolDefs
}

func TestTryLightProfileToolRetry_UpgradesWithoutRewritingCurrentRequestSurface(t *testing.T) {
	t.Setenv(PromptLightRetryEnvKey, "")
	ResetPromptProfileStatsForTest()
	cb := &lightUpgradeCallbacks{
		mockCallbacks: &mockCallbacks{toolResult: "ok"},
		profile:       PromptProfileLight,
		sys:           "LIGHT",
		toolDefs: []map[string]interface{}{
			{"type": "function", "function": map[string]interface{}{"name": "web_search"}},
		},
	}
	tools := FilterToolDefinitionsByAuthorizer(cb, cb.BuildTools("x"))
	conversation := []interface{}{
		map[string]string{"role": "system", "content": "LIGHT"},
		map[string]interface{}{"role": "user", "content": "run ls"},
	}
	// First authorize denies.
	res, denied := authorizeLoopTool(cb, "bash", `{}`)
	if !denied || !isLightToolDenyResult(res) {
		t.Fatalf("expected light deny: denied=%v res=%+v", denied, res)
	}
	ok := tryLightProfileToolRetry(cb, "run ls", true, "bash", &tools, conversation)
	if !ok || !cb.upgraded {
		t.Fatalf("upgrade failed ok=%v upgraded=%v", ok, cb.upgraded)
	}
	if cb.profile != PromptProfileFull {
		t.Fatalf("profile=%s", cb.profile)
	}
	// The current provider response was bound to this exact surface. An upgrade
	// may affect the successor request's renderer, but must not retrospectively
	// add bash to the already-sent request.
	names := map[string]bool{}
	for _, d := range tools {
		names[toolDefName(d)] = true
	}
	if names["bash"] || !names["web_search"] {
		t.Fatalf("current request surface changed after upgrade: %v", names)
	}
	sys, _ := conversation[0].(map[string]string)
	if !strings.Contains(sys["content"], "FULL SYSTEM") {
		t.Fatalf("system not refreshed: %q", sys["content"])
	}
	// Re-authorize should pass light guard.
	_, denied2 := authorizeLoopTool(cb, "bash", `{}`)
	if denied2 {
		t.Fatal("bash should be allowed after upgrade")
	}
	st := GetPromptProfileStats()
	if st.LightUpgrades < 1 {
		t.Fatalf("expected upgrade count: %+v", st)
	}
	if st.LastUpgradeReason == "" || !strings.Contains(st.LastUpgradeReason, "tool_deny_retry") {
		t.Fatalf("upgrade reason=%q", st.LastUpgradeReason)
	}
}

type managedLightUpgradeCallbacks struct {
	*lightUpgradeCallbacks
}

func (c *managedLightUpgradeCallbacks) ManagedSemanticTurn() bool { return true }

func TestTryLightProfileToolRetry_ManagedSemanticTurnDoesNotRebuildTools(t *testing.T) {
	t.Setenv(PromptLightRetryEnvKey, "")
	cb := &managedLightUpgradeCallbacks{lightUpgradeCallbacks: &lightUpgradeCallbacks{
		mockCallbacks: &mockCallbacks{},
		profile:       PromptProfileLight,
		toolDefs: []map[string]interface{}{
			{"type": "function", "function": map[string]interface{}{"name": "invoke_lookup"}},
		},
	}}
	tools := []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "invoke_lookup"}},
	}
	conversation := []interface{}{map[string]string{"role": "system", "content": "LIGHT"}}
	if tryLightProfileToolRetry(cb, "lookup", true, "bash", &tools, conversation) {
		t.Fatal("managed semantic turn must not light→full rebuild tools")
	}
	if cb.upgraded {
		t.Fatal("managed semantic turn must not call the upgrader")
	}
	if len(tools) != 1 || toolDefName(tools[0]) != "invoke_lookup" {
		t.Fatalf("managed surface changed: %#v", tools)
	}
}

func TestTryLightProfileToolRetry_DisabledByEnv(t *testing.T) {
	t.Setenv(PromptLightRetryEnvKey, "off")
	cb := &lightUpgradeCallbacks{
		mockCallbacks: &mockCallbacks{},
		profile:       PromptProfileLight,
	}
	tools := []map[string]interface{}{}
	conversation := []interface{}{map[string]string{"role": "system", "content": "L"}}
	if tryLightProfileToolRetry(cb, "x", true, "bash", &tools, conversation) {
		t.Fatal("expected disabled")
	}
	if cb.upgraded {
		t.Fatal("should not upgrade when disabled")
	}
}

func TestExecuteLoopTool_ToolCallAuthorizerBlocksArguments(t *testing.T) {
	cb := &mockCallbacks{
		allowed:     map[string]bool{"bash": true},
		callAllowed: map[string]bool{"bash": false},
		callReason:  "high-risk command must be reviewed",
		toolResult:  "should not run",
	}

	result := executeLoopTool(cb, "bash", `{"command":"rm -rf /"}`)

	if result.Outcome != ToolExecutionOutcomeError {
		t.Fatalf("Outcome = %q, want %q", result.Outcome, ToolExecutionOutcomeError)
	}
	if !strings.Contains(result.Result, "high-risk command") {
		t.Fatalf("unexpected result: %q", result.Result)
	}
	if len(cb.toolCalls) != 0 {
		t.Fatalf("tool executed despite argument-level rejection: %#v", cb.toolCalls)
	}
}

func TestRunLoop_ToolAuthorizerFiltersExposedTools(t *testing.T) {
	var exposed []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []map[string]interface{} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		for _, def := range req.Tools {
			exposed = append(exposed, tooldef.Name(def))
		}
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "ok",
					},
					"finish_reason": "stop",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:   server.URL,
			Model: "test",
			Key:   "test-key",
		},
		maxIter:   10,
		sysPrompt: "You are a helpful assistant.",
		tools: []map[string]interface{}{
			ToolDef("ssh", "remote shell", nil, nil),
			ToolDef("task", "spawn task", nil, nil),
		},
		allowed: map[string]bool{"ssh": true},
	}

	result := RunLoop(cb, "inspect server", nil, nil)

	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	if len(exposed) != 1 || exposed[0] != "ssh" {
		t.Fatalf("expected only ssh to be exposed, got %v", exposed)
	}
}

func TestRunLoop_AskUserReturnsEarly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]interface{}{
							{
								"id":   "call_ask_1",
								"type": "function",
								"function": map[string]interface{}{
									"name":      "ask_user",
									"arguments": `{"question":"Choose one","options":["A","B"],"input_type":"choice"}`,
								},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    10,
		sysPrompt:  "You are a helpful assistant.",
		toolResult: `__ASK_USER__{"question":"Choose one","options":["A","B"],"input_type":"choice"}`,
		tools:      []map[string]interface{}{tooldef.BuildToolDef("ask_user", "Ask the user", map[string]interface{}{"type": "object"})},
	}

	result := RunLoop(cb, "need help", nil, nil)
	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	if result.AskUser == nil || result.AskUser.Question != "Choose one" {
		t.Fatalf("unexpected ask_user result: %#v", result.AskUser)
	}
	if result.PauseToolCallID != "call_ask_1" {
		t.Fatalf("PauseToolCallID = %q, want call_ask_1", result.PauseToolCallID)
	}
	if !strings.Contains(result.Text, "Choose one") {
		t.Fatalf("unexpected text: %q", result.Text)
	}
	if result.ToolCalls != 1 {
		t.Fatalf("expected 1 tool call, got %d", result.ToolCalls)
	}
}

func TestRunLoop_RecordAudioReturnsEarly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]interface{}{
							{
								"id":   "call_rec_1",
								"type": "function",
								"function": map[string]interface{}{
									"name":      "record_audio",
									"arguments": `{"title":"项目例会","purpose":"讨论排期"}`,
								},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	marker := ToolRecordAudio(map[string]interface{}{
		"title":   "项目例会",
		"purpose": "讨论排期",
	})
	cb := &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    10,
		sysPrompt:  "You are a helpful assistant.",
		toolResult: marker,
		tools:      []map[string]interface{}{tooldef.BuildToolDef("record_audio", "Record audio", map[string]interface{}{"type": "object"})},
	}

	result := RunLoop(cb, "开始会议录音", nil, nil)
	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	if result.RecordAudio == nil {
		t.Fatal("expected RecordAudio pause result")
	}
	if result.RecordAudio.Title != "项目例会" {
		t.Fatalf("title = %q", result.RecordAudio.Title)
	}
	if result.RecordAudio.Purpose != "讨论排期" {
		t.Fatalf("purpose = %q", result.RecordAudio.Purpose)
	}
	if result.PauseToolCallID != "call_rec_1" {
		t.Fatalf("PauseToolCallID = %q, want call_rec_1", result.PauseToolCallID)
	}
	if !strings.Contains(result.Text, "项目例会") {
		t.Fatalf("display text missing title: %q", result.Text)
	}
	if result.ToolCalls != 1 {
		t.Fatalf("expected 1 tool call, got %d", result.ToolCalls)
	}
	// Loop must stop (no further iterations after interactive pause).
	if result.Iterations != 1 {
		t.Fatalf("iterations = %d, want 1", result.Iterations)
	}
}

func TestRunLoop_RecordAudioPauseUsesCurrentToolCallIDInBatch(t *testing.T) {
	// Multi-tool batch: record_audio is first; PauseToolCallID must be its id,
	// not the later sibling call that never executes after early-stop.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]interface{}{
							{
								"id":   "call_rec_first",
								"type": "function",
								"function": map[string]interface{}{
									"name":      "record_audio",
									"arguments": `{"title":"A"}`,
								},
							},
							{
								"id":   "call_bash_second",
								"type": "function",
								"function": map[string]interface{}{
									"name":      "bash",
									"arguments": `{"command":"echo hi"}`,
								},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:    10,
		sysPrompt:  "You are a helpful assistant.",
		toolResult: ToolRecordAudio(map[string]interface{}{"title": "A"}),
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("record_audio", "Record audio", map[string]interface{}{"type": "object"}),
			tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"}),
		},
	}

	result := RunLoop(cb, "录音", nil, nil)
	if result.RecordAudio == nil {
		t.Fatal("expected RecordAudio pause")
	}
	if result.PauseToolCallID != "call_rec_first" {
		t.Fatalf("PauseToolCallID = %q, want call_rec_first (not last batch id)", result.PauseToolCallID)
	}
	if result.ToolCalls != 1 {
		t.Fatalf("tool calls = %d, want 1 (early-stop before sibling tools)", result.ToolCalls)
	}
	if len(cb.toolCalls) != 1 || cb.toolCalls[0] != "record_audio" {
		t.Fatalf("executed tools = %v, want only record_audio", cb.toolCalls)
	}
}

func TestRunLoop_LLMNotConfigured_ReturnsError(t *testing.T) {
	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{}, // empty
	}
	result := RunLoop(cb, "hi", nil, nil)
	if result.Error == "" {
		t.Fatal("expected error for unconfigured LLM")
	}
}

func TestRunLoop_Cancelled_ReturnsError(t *testing.T) {
	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:   "http://localhost:1",
			Model: "test",
			Key:   "test-key",
		},
		maxIter: 10,
		stopped: true, // immediately cancelled
	}
	result := RunLoop(cb, "hi", nil, nil)
	if result.Error != "cancelled" {
		t.Fatalf("expected 'cancelled' error, got %q", result.Error)
	}
}

func TestRunLoop_CancelBetweenToolCallsSkipsRemainingTools(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]interface{}{
							{
								"id":   "call_1",
								"type": "function",
								"function": map[string]interface{}{
									"name":      "first",
									"arguments": `{}`,
								},
							},
							{
								"id":   "call_2",
								"type": "function",
								"function": map[string]interface{}{
									"name":      "second",
									"arguments": `{}`,
								},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &stopAfterFirstToolCallbacks{mockCallbacks: &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:   server.URL,
			Model: "test",
			Key:   "test-key",
		},
		maxIter:    3,
		sysPrompt:  "test",
		toolResult: "ok",
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("first", "first tool", map[string]interface{}{"type": "object"}),
			tooldef.BuildToolDef("second", "second tool", map[string]interface{}{"type": "object"}),
		},
	}}

	hooks := &toolBatchCommitCallbacks{}
	result := RunLoop(cb, "do tools", nil, nil, hooks)
	if result.Error != "cancelled" {
		t.Fatalf("RunLoop error = %q, want cancelled", result.Error)
	}
	if got := strings.Join(cb.toolCalls, ","); got != "first" {
		t.Fatalf("executed tools = %q, want first only", got)
	}
	if result.ToolCalls != 1 {
		t.Fatalf("ToolCalls = %d, want 1", result.ToolCalls)
	}
	if len(hooks.starts) != 1 || len(hooks.abandons) != 1 || len(hooks.batches) != 0 {
		t.Fatalf("cancelled batch lifecycle starts=%d abandons=%d commits=%d", len(hooks.starts), len(hooks.abandons), len(hooks.batches))
	}
	if hooks.abandons[0].Sequence != hooks.starts[0].Sequence {
		t.Fatalf("cancel abandoned the wrong checkpoint: start=%#v abandon=%#v", hooks.starts[0], hooks.abandons[0])
	}
}

func TestRunLoop_MaxIterations_ReturnsError(t *testing.T) {
	// Server always returns tool calls, never a final answer.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]interface{}{
							{
								"id":   fmt.Sprintf("call_%d", callCounter.Add(1)),
								"type": "function",
								"function": map[string]interface{}{
									"name":      "bash",
									"arguments": `{"command":"echo loop"}`,
								},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:   server.URL,
			Model: "test",
			Key:   "test-key",
		},
		maxIter:    3,
		sysPrompt:  "test",
		toolResult: "ok",
	}

	result := RunLoop(cb, "loop forever", nil, nil)
	if !strings.Contains(result.Error, "max iterations") {
		t.Fatalf("expected max iterations error, got %q", result.Error)
	}
	if result.Iterations != 3 {
		t.Fatalf("expected 3 iterations, got %d", result.Iterations)
	}
	if result.ToolCalls != 3 {
		t.Fatalf("expected 3 tool calls, got %d", result.ToolCalls)
	}
}

type grantBudgetCallbacks struct {
	mockCallbacks
	extra int
	used  int
}

func (m *grantBudgetCallbacks) ExtendIterationBudget(usedIterations, toolCalls int) int {
	if m.extra == 0 {
		return 0
	}
	m.used = usedIterations
	grant := m.extra
	m.extra = 0
	return grant
}

// stopOnGrantCallbacks marks the turn stopped at the moment the budget is
// spent. ShouldStop is still false when the loop asks for the grant.
type stopOnGrantCallbacks struct {
	grantBudgetCallbacks
}

func (m *stopOnGrantCallbacks) ExtendIterationBudget(int, int) int {
	m.stopped = true
	return 0
}

func TestRunLoop_ExtendsTheSameConversationWhenTheBudgetRunsOut(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]interface{}{
							{
								"id":   fmt.Sprintf("call_%d", callCounter.Add(1)),
								"type": "function",
								"function": map[string]interface{}{
									"name":      "bash",
									"arguments": `{"command":"echo loop"}`,
								},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &grantBudgetCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{
				URL:   server.URL,
				Model: "test",
				Key:   "test-key",
			},
			maxIter:    2,
			sysPrompt:  "test",
			toolResult: "ok",
		},
		extra: 2,
	}

	result := RunLoop(cb, "keep going", nil, nil)
	if !strings.Contains(result.Error, "max iterations") {
		t.Fatalf("expected the extended budget to end on the cap, got %q", result.Error)
	}
	if result.Iterations != 4 || result.ToolCalls != 4 {
		t.Fatalf("iterations=%d tools=%d, want the original budget plus one refill", result.Iterations, result.ToolCalls)
	}
	if cb.used != 2 {
		t.Fatalf("grant saw %d used iterations, want the original budget", cb.used)
	}
}

func TestApplyTurnIterationCeilingStopsBelowWorkAlreadyDone(t *testing.T) {
	cb := &ceilingStub{n: 40}
	if got, stop := applyTurnIterationCeiling(cb, 100, 300); !stop || got != 40 {
		t.Fatalf("past ceiling = %d stop=%v", got, stop)
	}
	if got, stop := applyTurnIterationCeiling(cb, 10, 300); stop || got != 40 {
		t.Fatalf("future ceiling = %d stop=%v", got, stop)
	}
	if got, stop := applyTurnIterationCeiling(&mockCallbacks{maxIter: 30}, 10, 30); stop || got != 30 {
		t.Fatalf("plain callback ceiling = %d stop=%v", got, stop)
	}
}

type ceilingStub struct {
	mockCallbacks
	n        int
	zeroStop bool
}

func (s *ceilingStub) TurnIterationCeiling(int) (int, bool) {
	if s == nil {
		return 0, false
	}
	if s.n <= 0 {
		if s.zeroStop && s.n == 0 {
			return 0, true
		}
		return 0, false
	}
	return s.n, true
}

func TestApplyTurnIterationCeilingZeroMeansDoNotStart(t *testing.T) {
	cb := &ceilingStub{zeroStop: true}
	if got, stop := applyTurnIterationCeiling(cb, 0, 300); !stop || got != 0 {
		t.Fatalf("iteration 0 = %d stop=%v", got, stop)
	}
	if got, stop := applyTurnIterationCeiling(cb, 7, 300); !stop || got != 0 {
		t.Fatalf("later iteration = %d stop=%v", got, stop)
	}
	if got, stop := applyTurnIterationCeiling(&ceilingStub{}, 0, 300); stop || got != 300 {
		t.Fatalf("unset ceiling = %d stop=%v", got, stop)
	}
}

func TestRunLoop_StopAtTheBudgetBoundaryStaysACancel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]interface{}{
							{
								"id":   fmt.Sprintf("call_%d", callCounter.Add(1)),
								"type": "function",
								"function": map[string]interface{}{
									"name":      "bash",
									"arguments": `{"command":"echo loop"}`,
								},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &stopOnGrantCallbacks{grantBudgetCallbacks: grantBudgetCallbacks{
		mockCallbacks: mockCallbacks{
			config: corelib.MaclawLLMConfig{
				URL:   server.URL,
				Model: "test",
				Key:   "test-key",
			},
			maxIter:    1,
			sysPrompt:  "test",
			toolResult: "ok",
		},
	}}

	result := RunLoop(cb, "keep going", nil, nil)
	if result.Error != "cancelled" {
		t.Fatalf("error = %q, want a cancel rather than a spent budget", result.Error)
	}
}

func TestExtendSameConversationBudgetRefusesAFreshOrOversizedGrant(t *testing.T) {
	cb := &grantBudgetCallbacks{mockCallbacks: mockCallbacks{maxIter: 3}, extra: 1000}
	if got := extendSameConversationBudget(cb, 3, 0); got != 0 {
		t.Fatalf("a turn with no tool calls was extended by %d", got)
	}
	if got := extendSameConversationBudget(cb, 3, 4); got != config.MaxAgentIterationsCap {
		t.Fatalf("grant = %d, want the per-wave ceiling", got)
	}
	cb.stopped = true
	cb.extra = 5
	if got := extendSameConversationBudget(cb, 3, 4); got != 0 {
		t.Fatalf("a stopped turn was extended by %d", got)
	}
}

func TestRunLoop_ConsecutiveEmptyResponses_HardExit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Always return empty content, no tool calls.
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message":       map[string]interface{}{"role": "assistant", "content": ""},
					"finish_reason": "stop",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:   server.URL,
			Model: "test",
			Key:   "test-key",
		},
		maxIter:   10,
		sysPrompt: "test",
	}

	result := RunLoop(cb, "hi", nil, nil)

	if !result.HardExit {
		t.Fatal("expected HardExit=true for consecutive empty responses")
	}
	// Should exit after 5 consecutive empty responses (maxConsecutiveEmpty).
	if result.Iterations > 6 {
		t.Fatalf("expected <=6 iterations for hard exit, got %d", result.Iterations)
	}
}

// A repeated identical call with the same failing result is dithering. The
// drift hint is injected after ONE identical window (4 calls) so it lands
// before the no-progress breaker, and the breaker then ends the turn as a hard
// exit at 5 misses. The turn does not silently "complete": the sentence beside
// those calls is an unchecked claim, and the host must not report it as
// success.
func TestRunLoopDriftGuidancePrecedesNoProgressHardStop(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var respData map[string]interface{}
		if callCount <= 8 {
			// Keep returning the same tool call.
			respData = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "",
							"tool_calls": []map[string]interface{}{
								{
									"id":   fmt.Sprintf("call_%d", callCount),
									"type": "function",
									"function": map[string]interface{}{
										"name":      "bash",
										"arguments": `{"command":"echo test"}`,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			}
		} else {
			// After drift injection, return final answer.
			respData = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message":       map[string]interface{}{"role": "assistant", "content": "I detected a loop and stopped."},
						"finish_reason": "stop",
					},
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(respData)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:   server.URL,
			Model: "test",
			Key:   "test-key",
		},
		maxIter:    20,
		sysPrompt:  "test",
		toolResult: "same output every time", // same result = drift
	}

	result := RunLoop(cb, "do something", nil, nil)

	if result.Error != ErrNoProgress {
		t.Fatalf("error=%q, want %q (a repeated failing call is not a checked finish)", result.Error, ErrNoProgress)
	}
	if !result.HardExit {
		t.Fatal("the no-progress stop must be a hard exit")
	}
	// The drift hint must actually reach the model before the breaker fires:
	// that is the whole point of firing it after one window instead of two.
	injected := false
	for _, e := range result.HistoryDelta {
		if e.Role == "user" {
			if s, ok := e.Content.(string); ok && strings.Contains(s, "检测到重复调用") {
				injected = true
				break
			}
		}
	}
	if !injected {
		t.Fatal("drift guidance was never injected")
	}
	if result.Iterations >= 20 {
		t.Fatalf("expected the breaker to stop the loop early, got %d iterations", result.Iterations)
	}
	if result.ToolCalls < 4 {
		t.Fatalf("expected at least 4 tool calls before the stop, got %d", result.ToolCalls)
	}
}

func TestRunLoopSameToolHardStopNamesTheCause(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		respData := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "已完成修复，测试通过。",
						"tool_calls": []map[string]interface{}{
							{
								"id":   fmt.Sprintf("call_%d", callCount),
								"type": "function",
								"function": map[string]interface{}{
									"name":      "bash",
									"arguments": fmt.Sprintf(`{"command":"echo %d"}`, callCount),
								},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(respData)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:   server.URL,
			Model: "test",
			Key:   "test-key",
		},
		maxIter:    20,
		sysPrompt:  "test",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})},
		toolResult: "[错误] working_dir missing",
		// A plain business failure (test assertion, compile error, lint) no
		// longer trips this breaker: the model is debugging, not stuck. The
		// stop under test is the unrecoverable one, so use the timeout
		// outcome that a hung call produces.
		toolOutcome: ToolExecutionOutcomeTimeout,
	}
	result := RunLoop(cb, "fix the call chain", nil, nil)
	if !result.HardExit || !strings.Contains(result.Error, "bash") || !strings.Contains(result.Error, "连续") {
		t.Fatalf("same-tool stop lost its cause: %#v", result.Error)
	}
	if strings.Contains(result.Error, "空响应") {
		t.Fatalf("same-tool stop reported as an empty response: %q", result.Error)
	}
}

func TestRunLoop_NoDrift_WhenResultsChange(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var respData map[string]interface{}
		if callCount <= 5 {
			respData = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "",
							"tool_calls": []map[string]interface{}{
								{
									"id":   fmt.Sprintf("call_%d", callCount),
									"type": "function",
									"function": map[string]interface{}{
										"name":      "bash",
										"arguments": `{"command":"check_status"}`,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			}
		} else {
			respData = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message":       map[string]interface{}{"role": "assistant", "content": "Task completed."},
						"finish_reason": "stop",
					},
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(respData)
	}))
	defer server.Close()

	// Tool results change each time — this is polling, not drift.
	pollCount := 0
	cb := &mockCallbacks{
		config: corelib.MaclawLLMConfig{
			URL:   server.URL,
			Model: "test",
			Key:   "test-key",
		},
		maxIter:   20,
		sysPrompt: "test",
		// The polled tool must be on the rendered surface: fence-denied calls
		// count as no forward progress and trip the dithering circuit breaker.
		tools: []map[string]interface{}{tooldef.BuildToolDef("bash", "test", map[string]interface{}{"type": "object"})},
	}
	// Override ExecuteTool to return changing results.
	origExecute := cb.ExecuteTool
	_ = origExecute
	changingCb := &changingResultCallbacks{mockCallbacks: cb}
	changingCb.pollCount = &pollCount

	result := RunLoop(changingCb, "poll status", nil, nil)

	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	// Should complete normally without drift detection interfering.
	if result.Text != "Task completed." {
		t.Fatalf("unexpected text: %q", result.Text)
	}
}

// changingResultCallbacks wraps mockCallbacks but returns different results each time.
type changingResultCallbacks struct {
	*mockCallbacks
	pollCount *int
}

func (c *changingResultCallbacks) ExecuteTool(name, args string) string {
	*c.pollCount++
	return fmt.Sprintf("status: running (%d seconds)", *c.pollCount*5)
}

func TestRunLoop_EmptyResponseAfterToolTimeout_Recovers(t *testing.T) {
	// Simulates the exact scenario from the bug: tool returns timeout error,
	// then LLM returns empty response, but the recovery prompt helps it resume.
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var resp map[string]interface{}
		switch {
		case callCount == 1:
			// First call: LLM calls bash with a long-running command.
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "Let me run the command.",
							"tool_calls": []map[string]interface{}{
								{
									"id":   "call_1",
									"type": "function",
									"function": map[string]interface{}{
										"name":      "bash",
										"arguments": `{"command":"sleep 120","timeout":125}`,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			}
		case callCount == 2:
			// Second call: LLM returns empty response (the bug).
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message":       map[string]interface{}{"role": "assistant", "content": ""},
						"finish_reason": "stop",
					},
				},
			}
		case callCount == 3:
			// Third call: after recovery prompt, LLM resumes with a tool call.
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message": map[string]interface{}{
							"role":    "assistant",
							"content": "The command timed out. Let me check the status.",
							"tool_calls": []map[string]interface{}{
								{
									"id":   "call_2",
									"type": "function",
									"function": map[string]interface{}{
										"name":      "bash",
										"arguments": `{"command":"ps aux | grep sleep"}`,
									},
								},
							},
						},
						"finish_reason": "tool_calls",
					},
				},
			}
		default:
			// Final call: LLM provides final answer.
			resp = map[string]interface{}{
				"choices": []map[string]interface{}{
					{
						"message":       map[string]interface{}{"role": "assistant", "content": "The operation completed successfully."},
						"finish_reason": "stop",
					},
				},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	toolCallCount := 0
	cb := &timeoutToolCallbacks{
		mockCallbacks: &mockCallbacks{
			config: corelib.MaclawLLMConfig{
				URL:   server.URL,
				Model: "test",
				Key:   "test-key",
			},
			maxIter:   10,
			sysPrompt: "You are a helpful assistant.",
		},
		toolCallCount: &toolCallCount,
	}

	result := RunLoop(cb, "run a long command on the server", nil, nil)

	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	if result.HardExit {
		t.Fatal("should NOT hard exit — recovery prompt should help LLM resume")
	}
	if !strings.Contains(result.Text, "completed successfully") {
		t.Fatalf("unexpected text: %q", result.Text)
	}
	if result.ToolCalls != 2 {
		t.Fatalf("expected 2 tool calls, got %d", result.ToolCalls)
	}
}

// timeoutToolCallbacks simulates a tool that returns a timeout error on first call.
type timeoutToolCallbacks struct {
	*mockCallbacks
	toolCallCount *int
}

func (c *timeoutToolCallbacks) ExecuteTool(name, args string) string {
	*c.toolCallCount++
	c.mockCallbacks.toolCalls = append(c.mockCallbacks.toolCalls, name)
	if *c.toolCallCount == 1 {
		return "\n[错误] 命令超时（240 秒）"
	}
	return "process running"
}

func TestBuildEmptyResponseRecovery_Timeout(t *testing.T) {
	outcome := classifyToolResult("[错误] 命令超时（240 秒）")
	if outcome.kind != toolOutcomeTimeout {
		t.Fatalf("expected toolOutcomeTimeout, got %d", outcome.kind)
	}

	prompt := buildEmptyResponseRecovery(1, "bash", outcome, "backup docker containers")
	if !strings.Contains(prompt, "超时") {
		t.Fatal("recovery prompt should mention timeout")
	}
	if !strings.Contains(prompt, "bash") {
		t.Fatal("recovery prompt should mention the tool name")
	}
	if !strings.Contains(prompt, "不要放弃") {
		t.Fatal("recovery prompt should encourage continuation")
	}
}

func TestBuildEmptyResponseRecovery_Error(t *testing.T) {
	outcome := classifyToolResult("Error: connection refused")
	if outcome.kind != toolOutcomeError {
		t.Fatalf("expected toolOutcomeError, got %d", outcome.kind)
	}

	prompt := buildEmptyResponseRecovery(1, "ssh", outcome, "deploy to server")
	if !strings.Contains(prompt, "错误") || !strings.Contains(prompt, "ssh") {
		t.Fatal("recovery prompt should mention error and tool name")
	}
}

func TestBuildEmptyResponseRecovery_HostDirectiveKeepsNextStep(t *testing.T) {
	outcome := toolOutcome{
		kind:      toolOutcomeError,
		snippet:   "工具 generate_pdf 已由主机授权并加入当前工具面，请立即重新发起对 generate_pdf 的调用（参数不变）。",
		directive: true,
	}
	prompt := buildEmptyResponseRecovery(1, "generate_pdf", outcome, "继续完成 兰州天气")
	if strings.Contains(prompt, "返回了错误") || strings.Contains(prompt, "尝试其他方法") {
		t.Fatalf("a host directive must not be described as a failed tool: %q", prompt)
	}
	if !strings.Contains(prompt, "generate_pdf") || !strings.Contains(prompt, "不要改用其他方法") || !strings.Contains(prompt, "上一条工具结果") {
		t.Fatalf("recovery must keep the host next step: %q", prompt)
	}
	later := buildEmptyResponseRecovery(2, "generate_pdf", outcome, "继续完成 兰州天气")
	if strings.Contains(later, "或者告诉用户") || strings.Contains(later, "返回了错误") || strings.Contains(later, "尝试其他方法") {
		t.Fatalf("a later empty must not offer abandoning the host step: %q", later)
	}
	if !strings.Contains(later, "继续完成 兰州天气") || !strings.Contains(later, "上一条工具结果") || !strings.Contains(later, "只做上一条工具结果里写明的下一步") {
		t.Fatalf("a later empty must keep the goal and the named next step: %q", later)
	}
	urgent := buildEmptyResponseRecovery(3, "generate_pdf", outcome, "继续完成 兰州天气")
	if strings.Contains(urgent, "回复内容或调用工具") || strings.Contains(urgent, "或者告诉用户") {
		t.Fatalf("an urgent directive must not offer a different next step: %q", urgent)
	}
}

func TestBuildEmptyResponseRecovery_NoFalsePositiveError(t *testing.T) {
	// Normal output that contains "error" as a substring should NOT trigger
	// the error branch — classifyToolResult checks structured prefixes only.
	outcome := classifyToolResult("cat /var/log/error_log\nsome normal output")
	if outcome.kind != toolOutcomeOK {
		t.Fatalf("expected toolOutcomeOK for normal output, got %d", outcome.kind)
	}

	prompt := buildEmptyResponseRecovery(1, "bash", outcome, "check logs")
	if strings.Contains(prompt, "返回了错误") {
		t.Fatal("should not detect 'error' in normal output as an error condition")
	}
	if !strings.Contains(prompt, "请根据其结果继续") {
		t.Fatal("should use generic continuation prompt for normal output")
	}
}

func TestBuildEmptyResponseRecovery_Escalation(t *testing.T) {
	okOutcome := classifyToolResult("ok")
	emptyOutcome := toolOutcome{kind: toolOutcomeOK}

	// First empty: mild prompt.
	prompt1 := buildEmptyResponseRecovery(1, "", emptyOutcome, "test goal")
	if strings.Contains(prompt1, "警告") {
		t.Fatal("first empty should not contain warning")
	}

	// Third empty: escalated prompt with goal reminder.
	prompt3 := buildEmptyResponseRecovery(3, "bash", okOutcome, "test goal")
	if !strings.Contains(prompt3, "警告") {
		t.Fatal("third empty should contain warning")
	}
	if !strings.Contains(prompt3, "test goal") {
		t.Fatal("third empty should include user goal")
	}
}

func TestTruncateRunesSuffix(t *testing.T) {
	// ASCII: take last 5 chars.
	if got := truncateRunesSuffix("hello world", 5); got != "world" {
		t.Fatalf("expected 'world', got %q", got)
	}
	// Chinese: should not break multi-byte characters.
	if got := truncateRunesSuffix("你好世界测试", 3); got != "界测试" {
		t.Fatalf("expected '界测试', got %q", got)
	}
	// Short string: return as-is.
	if got := truncateRunesSuffix("hi", 10); got != "hi" {
		t.Fatalf("expected 'hi', got %q", got)
	}
}

func TestTruncateRunesPrefix(t *testing.T) {
	// ASCII: take first 5 chars + "...".
	if got := truncateRunesPrefix("hello world", 5); got != "hello..." {
		t.Fatalf("expected 'hello...', got %q", got)
	}
	// Chinese: should not break multi-byte characters.
	if got := truncateRunesPrefix("你好世界测试", 3); got != "你好世..." {
		t.Fatalf("expected '你好世...', got %q", got)
	}
	// Short string: return as-is.
	if got := truncateRunesPrefix("hi", 10); got != "hi" {
		t.Fatalf("expected 'hi', got %q", got)
	}
}

func TestClassifyToolResult(t *testing.T) {
	tests := []struct {
		name   string
		result string
		want   toolOutcomeKind
	}{
		// Timeout cases — our tools produce these exact markers.
		{"bash timeout", "\n[错误] 命令超时（240 秒）", toolOutcomeTimeout},
		{"bash timeout with output", "partial output\n[错误] 命令超时（30 秒）", toolOutcomeTimeout},

		// Error cases — structured prefixes from our tool code.
		{"bash exit code", "\n[错误] 退出码: 1", toolOutcomeError},
		{"bash start failed", "[错误] 命令启动失败: exec: not found", toolOutcomeError},
		{"unknown tool", "未知工具: foobar", toolOutcomeError},
		{"tool panic", "工具执行异常: runtime error", toolOutcomeError},
		{"parse failed", "参数解析失败: unexpected end of JSON", toolOutcomeError},
		{"chinese error prefix", "错误: something went wrong", toolOutcomeError},
		{"english error prefix", "Error: connection refused", toolOutcomeError},
		{"lowercase tool error", "error: toolresult: query exceeds 4096 bytes", toolOutcomeError},
		{"lowercase read error", "error: read_tool_result requires id (from [tool_result_handle]) or path", toolOutcomeError},
		{"shouted error is command output", "ERROR: file not found\nexit 0", toolOutcomeOK},
		{"mixed-case error is command output", "ErRoR: not a tool marker", toolOutcomeOK},
		{"mid-result error", "some output\n[错误] 后台任务启动失败: no space", toolOutcomeError},

		// OK cases — normal output should not be misclassified.
		{"normal output", "hello world", toolOutcomeOK},
		{"output with error substring", "cat /var/log/error_log\nsome data", toolOutcomeOK},
		{"output with Error in middle", "the Error was handled gracefully", toolOutcomeOK},
		{"empty result", "", toolOutcomeOK},
		{"json output", `{"status":"ok","errors":0}`, toolOutcomeOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := classifyToolResult(tt.result)
			if got.kind != tt.want {
				t.Errorf("classifyToolResult(%q) = %d, want %d", tt.result, got.kind, tt.want)
			}
		})
	}
}

func TestExecuteLoopToolUsesStructuredOutcome(t *testing.T) {
	cb := &mockCallbacks{
		toolResult:  "Error: legacy-looking text",
		toolOutcome: ToolExecutionOutcomeOK,
	}
	result := executeLoopTool(cb, "demo", "{}")
	if result.Outcome != ToolExecutionOutcomeOK {
		t.Fatalf("Outcome = %q, want %q", result.Outcome, ToolExecutionOutcomeOK)
	}
	outcome := toolOutcomeFromExecutionResult(result)
	if outcome.kind != toolOutcomeOK {
		t.Fatalf("toolOutcome kind = %d, want %d", outcome.kind, toolOutcomeOK)
	}
}

func TestExecuteLoopToolFallsBackWhenStructuredOutcomeUnset(t *testing.T) {
	cb := &mockCallbacks{
		toolResult: "Error: exit code: 1",
	}
	result := executeLoopTool(cb, "demo", "{}")
	if result.Outcome != ToolExecutionOutcomeError {
		t.Fatalf("Outcome = %q, want %q", result.Outcome, ToolExecutionOutcomeError)
	}
}

// TestRunLoop_NoProgressCircuitBreakerStopsDithering covers the alternating-
// failure escape of the same-tool detector: each iteration's calls fail (or
// are fence-denied) under different names, so the same-tool counter never
// moves, yet the turn makes no forward progress. Five such iterations must
// force-stop the loop instead of dithering until maxIter (production
// 2026-08-26: 12+ iterations, ~20 minutes, zero successful calls).
func TestRunLoop_NoProgressCircuitBreakerStopsDithering(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		names := []string{"web_fetch", "web_search", "download_file"}
		name := names[(callCount-1)%len(names)]
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{
				{
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "still trying to find the images",
						"tool_calls": []map[string]interface{}{
							{
								"id":   fmt.Sprintf("call_%d", callCount),
								"type": "function",
								"function": map[string]interface{}{
									"name":      name,
									"arguments": `{}`,
								},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	// Render no tools: every call is fence-denied, alternating names defeat the
	// same-tool failure counter.
	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 20, sysPrompt: "sys",
	}
	result := RunLoop(cb, "find images and build a deck", nil, nil)
	if callCount != 5 {
		t.Fatalf("loop must stop after 5 no-progress iterations, got %d LLM calls", callCount)
	}
	if !result.HardExit {
		t.Fatal("no-progress stop must be a HardExit")
	}
	if !strings.Contains(result.Text, "still trying to find the images") {
		t.Fatalf("breaker must surface the last assistant text: %q", result.Text)
	}
}

// variedDebugCallbacks runs a failing `bash` call every iteration, but the
// model changes the command each time (a different `go test -run` filter) and
// each call returns a fresh diagnostic report. That is real debugging
// progress, not dithering: even though every call exits non-zero, the
// no-progress breaker must not count them as misses.
type variedDebugCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
}

func (m *variedDebugCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})}
}

func (m *variedDebugCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	// A fresh report each call: a different subset of failing tests. Non-zero
	// exit, but new information the model can act on.
	report := fmt.Sprintf("=== RUN   TestCase%d\n--- FAIL: TestCase%d (0.01s)\nFAIL\tgithub.com/x/y\t0.5s\nDONE", len(m.toolCalls), len(m.toolCalls))
	return ToolExecutionResult{Result: report, Outcome: ToolExecutionOutcomeError}
}

// TestRunLoop_VariedFailedCallsAreProgress reproduces BR-20261119-CBC5D7D318C7:
// a debugging turn that ran `go test` under a different `-run` filter each
// iteration, every one exiting non-zero but returning a fresh report, was
// aborted by the no-progress hard stop and reported as a misleading "model
// returned empty responses". Varying the command is forward progress, so the
// loop must run to the model's own finish, not a five-iteration stop.
func TestRunLoop_VariedFailedCallsAreProgress(t *testing.T) {
	cb := &variedDebugCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   10,
		sysPrompt: "sys",
	}}
	var requests atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := int(requests.Add(1))
		var body string
		if n <= 6 {
			// A different `go test -run` filter every iteration: the model is
			// varying the command, so each failure is new information.
			body = fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c%d","type":"function","function":{"name":"bash","arguments":"{\"command\":\"go test -run TestCase%d\"}"}}]},"finish_reason":"tool_calls"}]}`, n, n)
		} else {
			body = `{"choices":[{"message":{"role":"assistant","content":"all tests now pass"},"finish_reason":"stop"}]}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "fix the failing tests", nil, client, cb)
	if result.HardExit {
		t.Fatalf("varied failed calls are progress; loop must not hard-stop: %+v", result)
	}
	if result.Error != "" || result.Text != "all tests now pass" {
		t.Fatalf("expected the model's own finish, got %+v", result)
	}
	if len(cb.toolCalls) != 6 {
		t.Fatalf("executed tools = %d, want six varied debugging calls", len(cb.toolCalls))
	}
}

// TestNoProgressFailedRepeat pins the miss/progress rule behind the breaker:
// an empty body and a first failure are misses, a rerun of the same command is
// a miss, and a different command on a non-zero exit is forward progress.
func TestNoProgressFailedRepeat(t *testing.T) {
	prev := map[string]string{}
	// Empty result: produced nothing, always a miss.
	if !noProgressFailedRepeat(prev, "bash", `{"command":"go test ./..."}`, "") {
		t.Fatal("empty result must count as a no-progress miss")
	}
	if !noProgressFailedRepeat(prev, "bash", `{"command":"go test ./..."}`, "   \n ") {
		t.Fatal("whitespace-only result must count as a no-progress miss")
	}
	// First failure of this tool: nothing preceded it to build on.
	if !noProgressFailedRepeat(prev, "bash", `{"command":"go test -run A"}`, "FAIL: TestA") {
		t.Fatal("first failure of a tool must count as a no-progress miss")
	}
	rememberFailedToolCall(prev, "bash", `{"command":"go test -run A"}`)
	// Same command rerun: the model re-issued an identical failing call.
	if !noProgressFailedRepeat(prev, "bash", `{"command":"go test -run A"}`, "FAIL: TestA again") {
		t.Fatal("rerunning the same failed command must count as a no-progress miss")
	}
	// Same logical command, reordered keys/whitespace: still the same call.
	if !noProgressFailedRepeat(prev, "bash", `{ "command" : "go test -run A" }`, "FAIL: TestA again") {
		t.Fatal("canonically identical args must count as a no-progress miss")
	}
	// Different command: the model changed what it ran, so even a non-zero
	// exit is new information (a fresh report), not dithering.
	if noProgressFailedRepeat(prev, "bash", `{"command":"go test -run B"}`, "FAIL: TestB") {
		t.Fatal("a different command on failure must count as progress")
	}
}

// repeatFailedCommandCallbacks executes `bash` and always returns the same
// non-ok result no matter the command. Used to drive the no-progress breaker.
type repeatFailedCommandCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
}

func (m *repeatFailedCommandCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})}
}

func (m *repeatFailedCommandCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	return ToolExecutionResult{Result: "FAIL\nexit status 1", Outcome: ToolExecutionOutcomeError}
}

// TestRunLoop_RepeatedFailedCommandStopsAtNoProgress covers the other half of
// the breaker: the model reran the exact same failing command each iteration.
// Those reruns teach it nothing, so they are no-progress misses and the loop
// must hard-stop with ErrNoProgress after five iterations — well before the
// separate 12-call same-tool failure breaker would fire.
func TestRunLoop_RepeatedFailedCommandStopsAtNoProgress(t *testing.T) {
	cb := &repeatFailedCommandCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   20,
		sysPrompt: "sys",
	}}
	var requests atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := int(requests.Add(1))
		// The model stubbornly re-issues the identical command every turn.
		body := `{"choices":[{"message":{"role":"assistant","content":"retrying","tool_calls":[{"id":"c` +
			fmt.Sprintf("%d", n) + `","type":"function","function":{"name":"bash","arguments":"{\"command\":\"go test ./...\"}"}}]},"finish_reason":"tool_calls"}]}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "run the tests", nil, client, cb)
	if !result.HardExit || result.Error != ErrNoProgress {
		t.Fatalf("repeated failing command must hard-stop with ErrNoProgress, got %+v", result)
	}
	// The breaker stops after five consecutive no-progress misses (the local
	// hardStopNoProgressIterations inside RunLoop), well before the 12-call
	// same-tool failure breaker would fire on these reruns.
	if got := len(cb.toolCalls); got != 5 {
		t.Fatalf("executed tools = %d, want the no-progress breaker to stop at 5 repeated misses", got)
	}
}

// emptyResultCallbacks executes `bash` and returns an empty body with a
// non-ok outcome: the call ran but produced nothing.
type emptyResultCallbacks struct {
	mockCallbacks
	DefaultLoopHooks
}

func (m *emptyResultCallbacks) BuildTools(string) []map[string]interface{} {
	return []map[string]interface{}{tooldef.BuildToolDef("bash", "Run a command", map[string]interface{}{"type": "object"})}
}

func (m *emptyResultCallbacks) ExecuteToolStructured(name, args string) ToolExecutionResult {
	m.toolCalls = append(m.toolCalls, name)
	m.toolArgs = append(m.toolArgs, args)
	return ToolExecutionResult{Result: "", Outcome: ToolExecutionOutcomeError}
}

// TestRunLoop_EmptyFailedResultStopsAtNoProgress covers the empty-body branch:
// each call executes but returns nothing, so it is a no-progress miss and the
// loop must hard-stop with ErrNoProgress after five iterations.
func TestRunLoop_EmptyFailedResultStopsAtNoProgress(t *testing.T) {
	cb := &emptyResultCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: "https://llm.test", Model: "test", Key: "test-key"},
		maxIter:   20,
		sysPrompt: "sys",
	}}
	var requests atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n := int(requests.Add(1))
		body := `{"choices":[{"message":{"role":"assistant","content":"trying","tool_calls":[{"id":"c` +
			fmt.Sprintf("%d", n) + `","type":"function","function":{"name":"bash","arguments":"{\"command\":\"probe\"}"}}]},"finish_reason":"tool_calls"}]}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}

	result := RunLoop(cb, "probe the target", nil, client, cb)
	if !result.HardExit || result.Error != ErrNoProgress {
		t.Fatalf("empty-result failures must hard-stop with ErrNoProgress, got %+v", result)
	}
	// Five consecutive empty-result misses trip the breaker.
	if got := len(cb.toolCalls); got != 5 {
		t.Fatalf("executed tools = %d, want the no-progress breaker to stop at 5 empty misses", got)
	}
}

// TestRunLoop_NoProgressHardStopCommitsPairedBatch locks the recovery
// contract: the breaker fires only after each denied call is already paired
// in history. Committing that batch clears the pre-tool checkpoint so the
// next user message is not offered as an interrupted-task recovery.
func TestRunLoop_NoProgressHardStopCommitsPairedBatch(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"still looking","tool_calls":[{"id":"call_%d","type":"function","function":{"name":"web_search","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`, callCount)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 20, sysPrompt: "sys",
	}
	hooks := &toolBatchCommitCallbacks{}
	result := RunLoop(cb, "查询北京天气", nil, server.Client(), hooks)
	if callCount != 5 || !result.HardExit || result.Error != ErrNoProgress {
		t.Fatalf("calls=%d hard_exit=%v result=%#v", callCount, result.HardExit, result)
	}
	if len(hooks.starts) != 5 || len(hooks.batches) != 5 || len(hooks.abandons) != 0 {
		t.Fatalf("starts=%d commits=%d abandons=%d", len(hooks.starts), len(hooks.batches), len(hooks.abandons))
	}
	last := hooks.batches[len(hooks.batches)-1]
	if len(last) != 2 || last[0].Role != "assistant" || last[1].Role != "tool" || last[1].ToolName != "web_search" {
		t.Fatalf("last committed batch was not a paired denial: %#v", last)
	}
	if !strings.Contains(result.Text, "still looking") {
		t.Fatalf("hard stop must return the assistant text, got %q", result.Text)
	}
}

func TestRunLoop_EmptyNameToolCallWithTextIsAnAnswer(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"北京今天小雨，23/18°C。","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":""}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 3, sysPrompt: "sys",
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{"type": "object"}),
		},
	}
	hooks := &toolBatchCommitCallbacks{}
	result := RunLoop(cb, "查询北京天气", nil, server.Client(), hooks)
	if serverCalls != 1 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if result.Text != "北京今天小雨，23/18°C。" {
		t.Fatalf("Text = %q", result.Text)
	}
	if len(cb.toolCalls) != 0 || len(hooks.starts) != 0 || len(hooks.batches) != 0 || len(hooks.abandons) != 0 {
		t.Fatalf("empty-name call was executed or checkpointed: tools=%#v starts=%d batches=%d abandons=%d", cb.toolCalls, len(hooks.starts), len(hooks.batches), len(hooks.abandons))
	}
}

func TestDropUnnamedToolCallsKeepsOriginalSliceWhenNamed(t *testing.T) {
	calls := []llm.ToolCall{{ID: "real", Function: llm.ToolCallFunction{Name: "web_search", Arguments: `{"query":"北京"}`}}}
	kept, dropped := dropUnnamedToolCalls(calls)
	if dropped != 0 || len(kept) != 1 || &kept[0] != &calls[0] {
		t.Fatalf("named calls must keep the original slice: dropped=%d kept=%#v", dropped, kept)
	}
	kept, dropped = dropUnnamedToolCalls([]llm.ToolCall{
		{ID: "blank", Function: llm.ToolCallFunction{Name: "  "}},
		{ID: "real", Function: llm.ToolCallFunction{Name: "web_search"}},
	})
	if dropped != 1 || len(kept) != 1 || kept[0].ID != "real" {
		t.Fatalf("dropped=%d kept=%#v", dropped, kept)
	}
}

func TestRunLoop_EmptyNameToolCallDoesNotPublishReasoningAsAnswer(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		if serverCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","reasoning_content":"思维链不应展示给用户","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"北京今天小雨，23/18°C。"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 4, sysPrompt: "sys",
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{"type": "object"}),
		},
	}
	hooks := &toolBatchCommitCallbacks{}
	result := RunLoop(cb, "查询北京天气", nil, server.Client(), hooks)
	if serverCalls != 2 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if result.Text != "北京今天小雨，23/18°C。" || strings.Contains(result.Text, "思维链") {
		t.Fatalf("Text = %q", result.Text)
	}
	if len(cb.toolCalls) != 0 || len(hooks.starts) != 0 || len(hooks.batches) != 0 {
		t.Fatalf("reasoning-only nameless call was executed: tools=%#v starts=%d batches=%d", cb.toolCalls, len(hooks.starts), len(hooks.batches))
	}
}

func TestRunLoop_EmptyNameToolCallWithoutTextUsesEmptyRecovery(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		if serverCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"北京今天小雨，23/18°C。"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 4, sysPrompt: "sys",
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{"type": "object"}),
		},
	}
	hooks := &toolBatchCommitCallbacks{}
	result := RunLoop(cb, "查询北京天气", nil, server.Client(), hooks)
	if serverCalls != 2 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if result.Text != "北京今天小雨，23/18°C。" {
		t.Fatalf("Text = %q", result.Text)
	}
	if result.ToolCalls != 0 || len(cb.toolCalls) != 0 || len(hooks.starts) != 0 || len(hooks.batches) != 0 || len(hooks.abandons) != 0 {
		t.Fatalf("blank tool call entered the tool batch: result_tools=%d executed=%#v starts=%d batches=%d abandons=%d", result.ToolCalls, cb.toolCalls, len(hooks.starts), len(hooks.batches), len(hooks.abandons))
	}
}

func TestRunLoop_RepeatedNamelessToolCallStopsWithoutEmptyBackoff(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		if serverCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"search","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"北京天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 8, sysPrompt: "sys", toolResult: "北京今天小雨，23/18°C",
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{"type": "object"}),
		},
	}
	hooks := &toolBatchCommitCallbacks{}
	started := time.Now()
	result := RunLoop(cb, "查询北京天气", nil, server.Client(), hooks)
	if serverCalls != 3 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("nameless retries slept %s", time.Since(started))
	}
	if result.Text != "北京今天小雨，23/18°C" {
		t.Fatalf("Text = %q", result.Text)
	}
	if len(cb.toolCalls) != 1 || cb.toolCalls[0] != "web_search" || len(hooks.batches) != 1 || len(hooks.abandons) != 0 {
		t.Fatalf("tools=%#v batches=%d abandons=%d", cb.toolCalls, len(hooks.batches), len(hooks.abandons))
	}
}

func TestCompactPublicWebResultsStaysOutOfTheToolTranscript(t *testing.T) {
	raw := "Public web results for \"北京今天天气 实时\" (2):\n\n1. 北京市天气预报\n   https://www.msn.com/zh-cn/weather\n   今天小雨，23/18°C，夜间有弱降水，空气质量一般。\n\n2. 北京雷达图\n   https://www.weather.com.cn/weather/101010100.shtml\n   24日（今天）小雨 23/18°C，明天多云 26/14°C。\n"
	got, ok := compactPublicWebResults(raw)
	if !ok {
		t.Fatal("expected a digest")
	}
	if strings.Contains(got, "Public web results") || strings.Contains(got, "https://") {
		t.Fatalf("digest still looks like the tool transcript: %q", got)
	}
	if !strings.Contains(got, "今天小雨，23/18°C，夜间有弱降水") || !strings.Contains(got, "1. 北京市天气预报") {
		t.Fatalf("digest = %q", got)
	}
	if len([]rune(got)) < 80 {
		t.Fatalf("digest is short enough for the thinking panel to be promoted into the bubble: %q", got)
	}
	if userFacingToolAnswer(raw) != got {
		t.Fatal("user-facing answer diverged from the digest")
	}
	reordered, ok := compactPublicWebResults("Public web results for \"北京天气\" (3):\n\n1. 城市介绍\n   https://example.com/about\n   北京市是中国的首都，介绍页面没有具体预报。\n\n2. 北京雷达图\n   https://www.weather.com.cn/weather/101010100.shtml\n   24日（今天）小雨 23/18°C，明天多云。\n\n3. 另一篇简介\n   https://example.com/more\n   更多城市资料。\n")
	if !ok || !strings.HasPrefix(reordered, "根据公开检索，相关信息如下：\n\n1. 北京雷达图\n") {
		t.Fatalf("forecast snippet was not preferred: %q", reordered)
	}
	if strings.Contains(reordered, "https://") || strings.Contains(reordered, "Public web results") {
		t.Fatalf("reordered digest leaked the transcript: %q", reordered)
	}
	if got := userFacingToolAnswer(strings.Repeat("log line\n", 80)); got != "" {
		t.Fatalf("long non-search transcript leaked: %q", got)
	}
}

func TestEmptyLibraryToolAnswerIsNotAFact(t *testing.T) {
	for _, raw := range []string{
		"No matching knowledge found.",
		"No matching memory found.",
		"No relevant memories found.",
		"No matching knowledge found.\n若与记忆不一致，以本条知识库结果为准，不要问用户选哪一份。两边都没有所需事实时，再用网络。",
	} {
		if got := userFacingToolAnswer(raw); got != "" {
			t.Fatalf("empty library leaked %q as %q", raw, got)
		}
	}
	if got := userFacingToolAnswer("[system rejected] database is locked"); got != "[system rejected] database is locked" {
		t.Fatalf("rejection=%q", got)
	}
	if got := userFacingToolAnswer("上海今日多云，18度。"); got != "上海今日多云，18度。" {
		t.Fatalf("real body=%q", got)
	}
	history := []ConversationEntry{
		{Role: "tool", ToolOutcome: string(ToolExecutionOutcomeOK), Content: "No matching knowledge found."},
		{Role: "tool", ToolOutcome: string(ToolExecutionOutcomeOK), Content: "上海今日多云，18度。"},
	}
	if got := latestUserFacingToolAnswer(history); got != "上海今日多云，18度。" {
		t.Fatalf("later fact=%q", got)
	}
}

func TestRunLoop_NamelessCallUsesSoleWebSearch(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		if serverCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"北京今天小雨，23/18°C。"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 4, sysPrompt: "sys", toolResult: "北京今天小雨，23/18°C",
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"query": map[string]interface{}{"type": "string"},
				},
				"required": []string{"query"},
			}),
		},
	}
	result := RunLoop(cb, "北京天气", nil, server.Client())
	if serverCalls != 2 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if result.Text != "北京今天小雨，23/18°C。" {
		t.Fatalf("Text = %q", result.Text)
	}
	if len(cb.toolCalls) != 1 || cb.toolCalls[0] != "web_search" || !strings.Contains(cb.toolArgs[0], "北京天气") {
		t.Fatalf("tools=%#v args=%#v", cb.toolCalls, cb.toolArgs)
	}
}

func TestRecoveredQueryCallIDsAreUnique(t *testing.T) {
	tools := []map[string]interface{}{
		tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{"type": "string"},
			},
			"required": []string{"query"},
		}),
	}
	first, ok := recoverSoleQueryToolCall(tools, []llm.ToolCall{{Function: llm.ToolCallFunction{Arguments: "{}"}}}, "北京天气")
	second, ok2 := recoverSoleQueryToolCall(tools, []llm.ToolCall{{Function: llm.ToolCallFunction{Arguments: "{}"}}}, "北京天气")
	if !ok || !ok2 || first.ID == "" || first.ID == second.ID {
		t.Fatalf("ids = %q %q", first.ID, second.ID)
	}
}

func TestQueryToolAlreadySucceededSkipsAnotherSearch(t *testing.T) {
	tools := []map[string]interface{}{
		tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{"type": "string"},
			},
			"required": []string{"query"},
		}),
	}
	history := []ConversationEntry{{
		Role:        "tool",
		ToolName:    "web_search",
		ToolOutcome: string(ToolExecutionOutcomeOK),
		Content:     "Public web results for \"北京天气\" (1):\n\n1. 预报\n   今天小雨 23/18°C。",
	}}
	if !queryToolAlreadySucceeded(history, tools) {
		t.Fatal("expected an existing successful search")
	}
	if queryToolAlreadySucceeded(nil, tools) {
		t.Fatal("empty history must still allow the first search")
	}
}

func TestRecoverSoleQueryToolCallKeepsModelQueryOnly(t *testing.T) {
	tools := []map[string]interface{}{
		tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{"type": "string"},
			},
			"required": []string{"query"},
		}),
	}
	call, ok := recoverSoleQueryToolCall(tools, []llm.ToolCall{{
		Function: llm.ToolCallFunction{Arguments: `{"query":"北京今天天气","count":3}`},
	}}, "北京天气")
	if !ok || call.Function.Name != "web_search" || call.Function.Arguments != `{"query":"北京今天天气"}` {
		t.Fatalf("recovered = %#v ok=%v", call, ok)
	}
	bothRequired := []map[string]interface{}{
		tooldef.BuildToolDef("lookup", "Lookup", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{"type": "string"},
				"city":  map[string]interface{}{"type": "string"},
			},
			"required": []interface{}{"query", "city"},
		}),
	}
	if _, ok := recoverSoleQueryToolCall(bothRequired, []llm.ToolCall{{Function: llm.ToolCallFunction{Arguments: "{}"}}}, "北京天气"); ok {
		t.Fatal("a tool that requires more than query must not be recovered")
	}
}

func TestRecoverSoleQueryToolCallBesideToolsSearch(t *testing.T) {
	tools := []map[string]interface{}{
		tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{"type": "string"},
			},
			"required": []string{"query"},
		}),
		tooldef.BuildToolDef("tools_search", "Discover", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{"type": "string"},
				"needs": map[string]interface{}{"type": "array"},
			},
			"required": []string{},
		}),
	}
	call, ok := recoverSoleQueryToolCall(tools, []llm.ToolCall{{
		Function: llm.ToolCallFunction{Arguments: "{}"},
	}}, "成都天气")
	if !ok || call.Function.Name != "web_search" || !strings.Contains(call.Function.Arguments, "成都天气") {
		t.Fatalf("recovered = %#v ok=%v", call, ok)
	}
}

func TestRunLoop_NamelessCallUsesWebSearchBesideToolsSearch(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		if serverCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"成都今天多云，26/18°C。"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 4, sysPrompt: "sys", toolResult: "成都今天多云，26/18°C",
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"query": map[string]interface{}{"type": "string"},
				},
				"required": []string{"query"},
			}),
			tooldef.BuildToolDef("tools_search", "Discover", map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"query": map[string]interface{}{"type": "string"},
				},
				"required": []string{},
			}),
		},
	}
	result := RunLoop(cb, "成都天气", nil, server.Client())
	if serverCalls != 2 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if result.Text != "成都今天多云，26/18°C。" {
		t.Fatalf("Text = %q", result.Text)
	}
	if len(cb.toolCalls) != 1 || cb.toolCalls[0] != "web_search" || !strings.Contains(cb.toolArgs[0], "成都天气") {
		t.Fatalf("tools=%#v args=%#v", cb.toolCalls, cb.toolArgs)
	}
}

func TestRunLoop_NamelessAfterSearchFinishesFromToolBody(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		if serverCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-search","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"成都天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 4, sysPrompt: "sys", toolResult: "成都今天多云，26/18°C",
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"query": map[string]interface{}{"type": "string"},
				},
				"required": []string{"query"},
			}),
			tooldef.BuildToolDef("tools_search", "Discover", map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{"query": map[string]interface{}{"type": "string"}},
				"required":   []string{},
			}),
		},
	}
	result := RunLoop(cb, "成都天气", nil, server.Client())
	if serverCalls != 3 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if result.Text != "成都今天多云，26/18°C" || strings.Contains(result.Text, "多次尝试均未取得进展") {
		t.Fatalf("Text = %q", result.Text)
	}
	if len(cb.toolCalls) != 1 || cb.toolCalls[0] != "web_search" {
		t.Fatalf("tools=%#v", cb.toolCalls)
	}
}

type retireSearchAfterCallCallbacks struct {
	mockCallbacks
	search []map[string]interface{}
	later  []map[string]interface{}
}

func (m *retireSearchAfterCallCallbacks) BuildToolsForModelRequest(string, int) []map[string]interface{} {
	if len(m.toolCalls) > 0 {
		return m.later
	}
	return m.search
}

func TestRunLoop_NamelessAfterRetiredSearchFinishesFromResults(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		if serverCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-search","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"成都天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()

	search := []map[string]interface{}{
		tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{"type": "string"},
			},
			"required": []string{"query"},
		}),
		tooldef.BuildToolDef("tools_search", "Discover", map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{"query": map[string]interface{}{"type": "string"}},
			"required":   []string{},
		}),
	}
	cb := &retireSearchAfterCallCallbacks{
		mockCallbacks: mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    4,
			sysPrompt:  "sys",
			toolResult: "Public web results for \"成都天气\" (1):\n\n1. 成都天气预报\n   https://example.com/cd\n   今天多云 26/18°C。\n",
		},
		search: search,
		later: []map[string]interface{}{
			tooldef.BuildToolDef("tools_search", "Discover", map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{"query": map[string]interface{}{"type": "string"}},
				"required":   []string{},
			}),
		},
	}
	result := RunLoop(cb, "成都天气", nil, server.Client())
	if serverCalls != 3 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if !strings.Contains(result.Text, "成都天气预报") || strings.Contains(result.Text, "多次尝试均未取得进展") || strings.Contains(result.Text, "https://") {
		t.Fatalf("Text = %q", result.Text)
	}
}

func TestRunLoop_NamelessAfterSearchKeepsTheLaterAnswer(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		switch serverCalls {
		case 1:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-search","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"成都天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
		case 2:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","reasoning_content":"先核对检索摘录，不要把摘录本身交给用户。","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"成都今天多云，26/18°C，建议带伞。"},"finish_reason":"stop"}]}`)
		}
	}))
	defer server.Close()

	search := []map[string]interface{}{
		tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{"type": "string"},
			},
			"required": []string{"query"},
		}),
	}
	cb := &retireSearchAfterCallCallbacks{
		mockCallbacks: mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    4,
			sysPrompt:  "sys",
			toolResult: "Public web results for \"成都天气\" (1):\n\n1. 成都天气预报\n   https://example.com/cd\n   今天多云 26/18°C。\n",
		},
		search: search,
		later:  search,
	}
	result := RunLoop(cb, "成都天气", nil, server.Client())
	if serverCalls != 3 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if result.Text != "成都今天多云，26/18°C，建议带伞。" || strings.Contains(result.Text, "根据公开检索") || strings.Contains(result.Text, "先核对检索摘录") {
		t.Fatalf("Text = %q", result.Text)
	}
}

func TestRunLoop_ToolCallMonologueDoesNotReplaceTheLaterAnswer(t *testing.T) {
	monologue := "User asks for the forecast. Check the snippets, then answer. Do not show this planning text."
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		switch serverCalls {
		case 1:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"`+monologue+`","reasoning_content":"`+monologue+`","tool_calls":[{"id":"call-search","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"成都天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
		case 2:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","reasoning_content":"`+monologue+`","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"成都今天多云，26/18°C，建议带伞。"},"finish_reason":"stop"}]}`)
		}
	}))
	defer server.Close()

	search := []map[string]interface{}{
		tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{"type": "string"},
			},
			"required": []string{"query"},
		}),
	}
	cb := &retireSearchAfterCallCallbacks{
		mockCallbacks: mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    4,
			sysPrompt:  "sys",
			toolResult: "Public web results for \"成都天气\" (1):\n\n1. 成都天气预报\n   https://example.com/cd\n   今天多云 26/18°C。\n",
		},
		search: search,
		later:  search,
	}
	result := RunLoop(cb, "成都天气", nil, server.Client())
	if serverCalls != 3 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if result.Text != "成都今天多云，26/18°C，建议带伞。" || strings.Contains(result.Text, monologue) || strings.Contains(result.Text, "根据公开检索") {
		t.Fatalf("Text = %q", result.Text)
	}
}

func TestRunLoop_ToolCallMonologueDoesNotBecomeTheSearchFallback(t *testing.T) {
	monologue := "User asks for the forecast. Check the snippets, then answer. Do not show this planning text."
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		if serverCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"`+monologue+`","reasoning_content":"`+monologue+`","tool_calls":[{"id":"call-search","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"成都天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","reasoning_content":"`+monologue+`","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()

	search := []map[string]interface{}{
		tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{"type": "string"},
			},
			"required": []string{"query"},
		}),
	}
	cb := &retireSearchAfterCallCallbacks{
		mockCallbacks: mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    4,
			sysPrompt:  "sys",
			toolResult: "Public web results for \"成都天气\" (1):\n\n1. 成都天气预报\n   https://example.com/cd\n   今天多云 26/18°C。\n",
		},
		search: search,
		later:  search,
	}
	result := RunLoop(cb, "成都天气", nil, server.Client())
	if serverCalls != 3 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if !strings.Contains(result.Text, "根据公开检索") || !strings.Contains(result.Text, "成都天气预报") || strings.Contains(result.Text, monologue) {
		t.Fatalf("Text = %q", result.Text)
	}
}

func TestStreamedVisibleAnswerKeepsForecastOutsideDetails(t *testing.T) {
	forecast := "北京今天小雨，18~23℃，东风微风。明天周五多云，19~25℃。周六有小雨，建议带伞，早晚偏凉。"
	got := streamedVisibleAnswer(forecast + "\n<details><summary>思考过程</summary>internal</details>")
	if !strings.Contains(got, "北京今天小雨") || strings.Contains(got, "internal") || strings.Contains(got, "details") || strings.Contains(got, "思考过程") {
		t.Fatalf("got %q", got)
	}
	if streamedVisibleAnswer("太短") != "" || streamedVisibleAnswer("18°C") != "" {
		t.Fatal("short fragment must not replace a later reply")
	}
	if got := streamedVisibleAnswer("成都今天多云，26/18°C，建议带伞。"); !strings.Contains(got, "建议带伞") {
		t.Fatalf("short forecast dropped: %q", got)
	}
	denial := "我理解你想查北京天气，但这一轮我这边没有可用的实时天气查询工具，拿不到准确数据，不能凭空报给你。"
	history := []ConversationEntry{{Role: "tool", ToolName: "web_search", ToolOutcome: string(ToolExecutionOutcomeOK), Content: "Public web results for \"北京天气\" (1):\n\n1. 预报\n   今天小雨。\n"}}
	if !streamedDenialAfterSearch(denial, history) {
		t.Fatal("denial after a successful search was kept")
	}
	if streamedDenialAfterSearch("成都今天多云，26/18°C，建议带伞。", history) {
		t.Fatal("forecast treated as a tool denial")
	}
	if streamedDenialAfterSearch("逐小时数据拿不到准确值，当前气温 19.7℃，东北风。", history) {
		t.Fatal("forecast that mentions a missing hourly series was discarded")
	}
	if streamedDenialAfterSearch(denial, nil) {
		t.Fatal("denial without a search was discarded")
	}
	emptySearch := []ConversationEntry{{Role: "tool", ToolName: "web_search", ToolOutcome: string(ToolExecutionOutcomeOK), Content: ""}}
	if streamedDenialAfterSearch(denial, emptySearch) {
		t.Fatal("denial after an empty search result was discarded: an honest '没查到' is not a false claim")
	}
	if streamedVisibleAnswer("根据公开检索，相关信息如下：\n\n1. 北京-天气预报\n今天小雨 18/23°C。") != "" {
		t.Fatal("search digest must not be treated as the streamed answer")
	}
	if streamedVisibleAnswer("1. 北京-天气预报\nhttps://www.nmc.cn/publish/forecast\n周四小雨 23°C 18°C") != "" {
		t.Fatal("search snippet with a result URL must not be treated as the streamed answer")
	}
	cited := streamedVisibleAnswer("北京今天小雨，18~23℃，东风微风。详见 https://weather.com.cn/beijing")
	if !strings.Contains(cited, "北京今天小雨") || strings.Contains(cited, "://") {
		t.Fatalf("cited forecast dropped: %q", cited)
	}
	glued := streamedVisibleAnswer("详见https://weather.com.cn/beijing。北京今天小雨，18~23℃，东风微风。")
	if !strings.Contains(glued, "北京今天小雨") || strings.Contains(glued, "://") {
		t.Fatalf("forecast after a URL was swallowed: %q", glued)
	}
	numbered := streamedVisibleAnswer("1. 气温约 19.7℃\n2. 东北风约 3 m/s\n详见 https://weather.cma.cn/beijing")
	if !strings.Contains(numbered, "19.7") || strings.Contains(numbered, "://") {
		t.Fatalf("numbered forecast dropped: %q", numbered)
	}
	lead := streamedVisibleAnswer("1. 北京今天\n小雨，18~23℃，东风微风。\n详见 https://weather.com.cn/beijing")
	if !strings.Contains(lead, "小雨") || strings.Contains(lead, "://") {
		t.Fatalf("forecast under a numbered lead-in was dropped: %q", lead)
	}
	above := streamedVisibleAnswer("北京今天小雨，18~23℃，东风微风。\n1. 北京-天气预报\nhttps://www.nmc.cn/publish/forecast\n周四小雨 23°C")
	if !strings.Contains(above, "北京今天小雨") || strings.Contains(above, "nmc.cn") || strings.Contains(above, "周四小雨") {
		t.Fatalf("forecast above a search hit was dropped: %q", above)
	}
	if streamedVisibleAnswer("1. 北京-天气预报 https://www.nmc.cn/publish/forecast\n周四小雨 23°C") != "" {
		t.Fatal("title and URL on one line were kept")
	}
	sameLine := streamedVisibleAnswer("北京今天小雨，18~23℃。\n1. 北京-天气预报 https://www.nmc.cn/a")
	if !strings.Contains(sameLine, "北京今天小雨") || strings.Contains(sameLine, "nmc.cn") {
		t.Fatalf("forecast above a same-line hit was dropped: %q", sameLine)
	}
	below := streamedVisibleAnswer("1. 北京-天气预报\nhttps://www.nmc.cn/publish/forecast\n周四小雨 23°C\n\n北京今天小雨，18~23℃，东风微风。")
	if !strings.Contains(below, "北京今天小雨") || strings.Contains(below, "nmc.cn") || strings.Contains(below, "周四小雨") {
		t.Fatalf("forecast under a search hit was dropped: %q", below)
	}
	tight := streamedVisibleAnswer("1. 北京-天气预报\nhttps://www.nmc.cn/publish/forecast\n周四小雨 23°C\n北京今天小雨，18~23℃，东风微风。")
	if !strings.Contains(tight, "北京今天小雨") || strings.Contains(tight, "nmc.cn") || strings.Contains(tight, "周四小雨") {
		t.Fatalf("forecast tight under a search hit was dropped: %q", tight)
	}
	two := streamedVisibleAnswer("1. 北京-天气预报\nhttps://www.nmc.cn/a\n周四小雨 23°C\n\n2. 雷达图\nhttps://www.nmc.cn/b\n回波\n\n北京今天小雨，18~23℃，东风微风。")
	if !strings.Contains(two, "北京今天小雨") || strings.Contains(two, "雷达图") || strings.Contains(two, "nmc.cn") {
		t.Fatalf("later search hit was kept: %q", two)
	}
	after := streamedVisibleAnswer("北京今天小雨，18~23℃，东风微风。\n2. 雷达图\nhttps://www.nmc.cn/b\n回波")
	if !strings.Contains(after, "北京今天小雨") || strings.Contains(after, "雷达图") || strings.Contains(after, "nmc.cn") {
		t.Fatalf("hit after the forecast was kept: %q", after)
	}
}

func TestRunLoop_NamelessAfterSearchKeepsStreamedAnswer(t *testing.T) {
	forecast := "北京今天小雨，18~23℃，东风微风。明天周五多云，19~25℃。周六有小雨，建议带伞，早晚偏凉。"
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		if serverCalls == 1 {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call-search","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"北京天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		// The forecast is inside a details block, which the stored message
		// drops, and is followed by a nameless tool call. The bubble already
		// received the forecast text.
		body := forecast + "\n<details><summary>思考过程</summary>internal</details>"
		wrapped, _ := json.Marshal(body)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":"+string(wrapped)+"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"\",\"type\":\"function\",\"function\":{\"name\":\"\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 4, sysPrompt: "sys",
		toolResult: "Public web results for \"北京天气\" (1):\n\n1. 北京-天气预报\n   https://example.com/bj\n   今天小雨 18/23°C。\n",
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"query": map[string]interface{}{"type": "string"},
				},
				"required": []string{"query"},
			}),
		},
	}
	result := RunLoop(cb, "北京天气", nil, server.Client())
	if serverCalls != 2 || result.HardExit || result.Error != "" {
		t.Fatalf("calls=%d tokens=%q result=%#v", serverCalls, cb.tokens, result)
	}
	if !strings.Contains(result.Text, "北京今天小雨") || strings.Contains(result.Text, "根据公开检索") || strings.Contains(result.Text, "<details") {
		t.Fatalf("Text = %q", result.Text)
	}
	if n := len(result.HistoryDelta); n == 0 || result.HistoryDelta[n-1].Role != "assistant" || !strings.Contains(fmt.Sprint(result.HistoryDelta[n-1].Content), "北京今天小雨") {
		t.Fatalf("history lost the forecast: %#v", result.HistoryDelta)
	}
}

// namelessClearedContentStream is the provider shape behind a coding turn that
// streamed its report and then emitted a tool call with no function name.
// The legacy function_call clears the stored message content, so the report
// survives only in the bubble. A prose checklist guard never sees that stop.
func writeNamelessClearedContentStream(w http.ResponseWriter, text, reasoning string) {
	w.Header().Set("Content-Type", "text/event-stream")
	if reasoning != "" {
		wrapped, _ := json.Marshal(reasoning)
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":"+string(wrapped)+"}}]}\n\n")
	}
	wrapped, _ := json.Marshal(text)
	_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":"+string(wrapped)+"}}]}\n\n")
	_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"function_call\":{\"name\":\"\",\"arguments\":\"{}\"}},\"finish_reason\":\"tool_calls\"}]}\n\n")
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

const namelessChecklistReport = "画质现在有真实的立体感：主要表面改成自上而下的光照渐变，棋盘外圈上亮下暗，蛇身珠子有亮冠和深底。cmake 构建通过，selftest 与 ctest 都是绿的。"

func TestNamelessFunctionCallClearsStoredContentButStreamsAnswer(t *testing.T) {
	var streamed strings.Builder
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeNamelessClearedContentStream(w, namelessChecklistReport, "Final answer.")
	}))
	defer server.Close()
	resp, err := doLLMRequestWithToolsStream(context.Background(), corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"}, nil, nil, server.Client(), func(tok string) {
		if !strings.HasPrefix(tok, "\x01") {
			streamed.WriteString(tok)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp == nil || len(resp.Choices) == 0 {
		t.Fatal("no choice")
	}
	msg := resp.Choices[0].Message
	if strings.TrimSpace(msg.Content) != "" {
		t.Fatalf("stored content should be empty, got %q", msg.Content)
	}
	if len(msg.ToolCalls) != 1 || strings.TrimSpace(msg.ToolCalls[0].Function.Name) != "" {
		t.Fatalf("calls=%#v", msg.ToolCalls)
	}
	if !strings.Contains(streamed.String(), "立体感") {
		t.Fatalf("stream=%q", streamed.String())
	}
}

func TestRunLoop_NamelessStreamedAnswerDoesNotPassOpenChecklist(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		body, _ := io.ReadAll(r.Body)
		switch callCount {
		case 1:
			writeNamelessClearedContentStream(w, namelessChecklistReport, "Final answer.")
		case 2:
			if !strings.Contains(string(body), "清单未关闭") {
				t.Errorf("checklist nudge missing from follow-up request")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_todo","type":"function","function":{"name":"todo_write","arguments":"{\"merge\":true}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"已勾选"},"finish_reason":"stop"}]}`)
		}
	}))
	defer server.Close()
	cb := &checklistGuardCallbacks{
		mockCallbacks: &mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    6,
			sysPrompt:  "sys",
			toolResult: "checklist updated",
			tools:      []map[string]interface{}{tooldef.BuildToolDef("todo_write", "update checklist", map[string]interface{}{"type": "object"})},
		},
		open: true,
	}
	result := RunLoop(cb, "画质需要有立体感", nil, server.Client())
	if result.Error != "" || result.HardExit {
		t.Fatalf("result=%+v", result)
	}
	if !strings.Contains(result.Text, "立体感") || strings.Contains(result.Text, "已勾选") {
		t.Fatalf("text=%q", result.Text)
	}
	if result.ToolCalls != 1 || callCount != 3 {
		t.Fatalf("calls=%d tools=%d", callCount, result.ToolCalls)
	}
	if cb.open {
		t.Fatal("checklist still open after todo_write")
	}
}

func TestRunLoop_NamelessStreamedAnswerIgnoredChecklistIsNotSuccess(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		writeNamelessClearedContentStream(w, namelessChecklistReport, "Final answer.")
	}))
	defer server.Close()
	inner := &checklistGuardCallbacks{
		mockCallbacks: &mockCallbacks{
			config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:   6,
			sysPrompt: "sys",
		},
		open: true,
	}
	result := RunLoop(&alwaysOpenChecklist{checklistGuardCallbacks: inner}, "画质需要有立体感", nil, server.Client())
	if result.Error != ErrChecklistUnsettled || !result.HardExit {
		t.Fatalf("result=%+v", result)
	}
	if !strings.Contains(result.Text, "立体感") {
		t.Fatalf("text=%q", result.Text)
	}
	if callCount != 2 {
		t.Fatalf("calls=%d", callCount)
	}
}

func TestRunLoop_NamelessShortAckAfterChecklistCloseKeepsReport(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		body, _ := io.ReadAll(r.Body)
		switch callCount {
		case 1:
			writeNamelessClearedContentStream(w, namelessChecklistReport, "Final answer.")
		case 2:
			if !strings.Contains(string(body), "清单未关闭") {
				t.Errorf("checklist nudge missing from follow-up request")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_todo","type":"function","function":{"name":"todo_write","arguments":"{\"merge\":true}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			writeNamelessClearedContentStream(w, "已勾选", "checked")
		}
	}))
	defer server.Close()
	cb := &checklistGuardCallbacks{
		mockCallbacks: &mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    6,
			sysPrompt:  "sys",
			toolResult: "checklist updated",
			tools:      []map[string]interface{}{tooldef.BuildToolDef("todo_write", "update checklist", map[string]interface{}{"type": "object"})},
		},
		open: true,
	}
	result := RunLoop(cb, "画质需要有立体感", nil, server.Client())
	if result.Error != "" || result.HardExit {
		t.Fatalf("result=%+v", result)
	}
	if !strings.Contains(result.Text, "棋盘外圈") || strings.Contains(result.Text, "已勾选") {
		t.Fatalf("text=%q", result.Text)
	}
	if result.ToolCalls != 1 || callCount != 3 {
		t.Fatalf("calls=%d tools=%d", callCount, result.ToolCalls)
	}
	if cb.open {
		t.Fatal("checklist still open after todo_write")
	}
}

func TestRunLoop_NamelessAckAfterChecklistCloseKeepsReport(t *testing.T) {
	// Long enough for the stream floor, short enough that the checklist
	// fold keeps the earlier report. A copied nameless finish would return
	// this acknowledgement itself.
	ack := "清单五项都已勾选。光照渐变和立体感已经落地，构建与测试都通过了。没有新的问题吧。"
	if n := len([]rune(ack)); n < 40 || n >= 48 {
		t.Fatalf("ack rune count %d must sit between the stream floor and the deliverable fold", n)
	}
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		switch callCount {
		case 1:
			writeNamelessClearedContentStream(w, namelessChecklistReport, "Final answer.")
		case 2:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_todo","type":"function","function":{"name":"todo_write","arguments":"{\"merge\":true}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			writeNamelessClearedContentStream(w, ack, "checked")
		}
	}))
	defer server.Close()
	cb := &checklistGuardCallbacks{
		mockCallbacks: &mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    6,
			sysPrompt:  "sys",
			toolResult: "checklist updated",
			tools:      []map[string]interface{}{tooldef.BuildToolDef("todo_write", "update checklist", map[string]interface{}{"type": "object"})},
		},
		open: true,
	}
	result := RunLoop(cb, "画质需要有立体感", nil, server.Client())
	if result.Error != "" || result.HardExit {
		t.Fatalf("result=%+v", result)
	}
	if !strings.Contains(result.Text, "棋盘外圈") || strings.Contains(result.Text, "没有新的问题吧") {
		t.Fatalf("text=%q", result.Text)
	}
	if result.ToolCalls != 1 || callCount != 3 || cb.open {
		t.Fatalf("calls=%d tools=%d open=%t", callCount, result.ToolCalls, cb.open)
	}
}

func TestRunLoop_NamelessShortFragmentWithoutReportStaysEmpty(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		writeNamelessClearedContentStream(w, "太短", "thinking")
	}))
	defer server.Close()
	cb := &mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:   6,
		sysPrompt: "sys",
	}
	result := RunLoop(cb, "你好", nil, server.Client())
	if callCount != 2 || !result.HardExit {
		t.Fatalf("calls=%d result=%#v", callCount, result)
	}
	if strings.Contains(result.Text, "太短") || !strings.Contains(result.Text, "多次尝试均未取得进展") {
		t.Fatalf("Text = %q", result.Text)
	}
}

func TestRunLoop_NamelessToolBodyDoesNotPassOpenChecklist(t *testing.T) {
	callCount := 0
	sawNudge := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "清单未关闭") {
			sawNudge = true
		}
		w.Header().Set("Content-Type", "application/json")
		if callCount == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_bash","type":"function","function":{"name":"bash","arguments":"{\"command\":\"cmake --build build\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()
	cb := &checklistGuardCallbacks{
		mockCallbacks: &mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    6,
			sysPrompt:  "sys",
			toolResult: "build ok",
			tools:      []map[string]interface{}{tooldef.BuildToolDef("bash", "run a command", map[string]interface{}{"type": "object"})},
		},
		open: true,
	}
	result := RunLoop(cb, "画质需要有立体感", nil, server.Client())
	if result.Error != ErrChecklistUnsettled || !result.HardExit {
		t.Fatalf("result=%+v", result)
	}
	if !strings.Contains(result.Text, "build ok") || !sawNudge || !cb.open {
		t.Fatalf("text=%q nudge=%t open=%t calls=%d", result.Text, sawNudge, cb.open, callCount)
	}
	if callCount != 4 {
		t.Fatalf("calls=%d", callCount)
	}
}

func TestRunLoop_NamelessToolBodyNudgeLeavesProseBudget(t *testing.T) {
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch callCount {
		case 1:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_bash","type":"function","function":{"name":"bash","arguments":"{\"command\":\"cmake --build build\"}"}}]},"finish_reason":"tool_calls"}]}`)
		case 2, 3:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
		case 4:
			if !strings.Contains(string(body), "清单未关闭") {
				t.Errorf("tool-body adoption did not nudge")
			}
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"`+namelessChecklistReport+`"},"finish_reason":"stop"}]}`)
		case 5:
			if !strings.Contains(string(body), "仍未关闭") {
				t.Errorf("prose report was treated as the budget already spent: %s", body)
			}
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_todo","type":"function","function":{"name":"todo_write","arguments":"{\"merge\":true}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"已勾选"},"finish_reason":"stop"}]}`)
		}
	}))
	defer server.Close()
	cb := &checklistGuardCallbacks{
		mockCallbacks: &mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    8,
			sysPrompt:  "sys",
			toolResult: "build ok",
			tools: []map[string]interface{}{
				tooldef.BuildToolDef("bash", "run a command", map[string]interface{}{"type": "object"}),
				tooldef.BuildToolDef("todo_write", "update checklist", map[string]interface{}{"type": "object"}),
			},
		},
		open: true,
	}
	result := RunLoop(cb, "画质需要有立体感", nil, server.Client())
	if result.Error != "" || result.HardExit {
		t.Fatalf("result=%+v calls=%d", result, callCount)
	}
	if !strings.Contains(result.Text, "棋盘外圈") || strings.Contains(result.Text, "已勾选") {
		t.Fatalf("text=%q", result.Text)
	}
	if callCount != 6 || cb.open {
		t.Fatalf("calls=%d open=%t", callCount, cb.open)
	}
}

func TestRecoverSoleQueryToolCallIgnoresAmbiguousSurface(t *testing.T) {
	tools := []map[string]interface{}{
		tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{"type": "string"},
			},
			"required": []string{"query"},
		}),
		tooldef.BuildToolDef("write_file", "Write", map[string]interface{}{"type": "object"}),
	}
	if _, ok := recoverSoleQueryToolCall(tools, []llm.ToolCall{{Function: llm.ToolCallFunction{Arguments: "{}"}}}, "北京天气"); ok {
		t.Fatal("two tools must not guess a nameless call")
	}
	writeOnly := []map[string]interface{}{
		tooldef.BuildToolDef("write_file", "Write", map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{"path": map[string]interface{}{"type": "string"}},
			"required":   []string{"path"},
		}),
	}
	if _, ok := recoverSoleQueryToolCall(writeOnly, []llm.ToolCall{{Function: llm.ToolCallFunction{Arguments: "{}"}}}, "北京天气"); ok {
		t.Fatal("write_file must not inherit a nameless call")
	}
}

func TestRunLoop_NamelessToolCallWithoutSuccessUsesStopText(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"","type":"function","function":{"name":"","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 6, sysPrompt: "sys",
	}
	result := RunLoop(cb, "你好", nil, server.Client())
	if serverCalls != 2 || !result.HardExit {
		t.Fatalf("calls=%d result=%#v", serverCalls, result)
	}
	if !strings.Contains(result.Text, "多次尝试均未取得进展") {
		t.Fatalf("Text = %q", result.Text)
	}
	if len(cb.toolCalls) != 0 {
		t.Fatalf("executed %#v", cb.toolCalls)
	}
}

func TestRunLoop_DropsEmptyNameButExecutesNamedSibling(t *testing.T) {
	serverCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "application/json")
		if serverCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"blank","type":"function","function":{"name":"","arguments":"{}"}},{"id":"real","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"北京天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"北京今天小雨。"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &mockCallbacks{
		config:  corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter: 3, sysPrompt: "sys", toolResult: "北京今天小雨",
		tools: []map[string]interface{}{
			tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{"type": "object"}),
		},
	}
	hooks := &toolBatchCommitCallbacks{}
	result := RunLoop(cb, "查询北京天气", nil, server.Client(), hooks)
	if result.Error != "" || result.HardExit || result.Text != "北京今天小雨。" {
		t.Fatalf("result=%#v", result)
	}
	if len(cb.toolCalls) != 1 || cb.toolCalls[0] != "web_search" {
		t.Fatalf("executed %#v, want only web_search", cb.toolCalls)
	}
	if len(hooks.starts) != 1 || len(hooks.batches) != 1 || len(hooks.abandons) != 0 {
		t.Fatalf("starts=%d batches=%d abandons=%d", len(hooks.starts), len(hooks.batches), len(hooks.abandons))
	}
	batch := hooks.batches[0]
	if len(batch) != 2 || batch[1].ToolName != "web_search" {
		t.Fatalf("committed batch = %#v", batch)
	}
	calls, ok := batch[0].ToolCalls.([]llm.ToolCall)
	if !ok || len(calls) != 1 || calls[0].Function.Name != "web_search" {
		t.Fatalf("assistant declaration still contains the empty call: %#v", batch[0].ToolCalls)
	}
}

type skillObligationCallbacks struct {
	mockCallbacks
}

func (m *skillObligationCallbacks) SkillObligationPrompt() string {
	return "[系统] 请先调用 search_and_install_skill，再继续这个任务。"
}

func TestRunLoop_SkillObligationNudgeOnceThenTheAnswerStands(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		round := n.Add(1)
		content := "先这样。"
		if round >= 2 {
			if !strings.Contains(string(body), "search_and_install_skill") {
				t.Errorf("second request missed the skill obligation: %s", body)
			}
			content = "没有合适的 Skill，改用现有工具完成。"
		}
		resp := map[string]interface{}{
			"choices": []map[string]interface{}{{
				"message":       map[string]interface{}{"role": "assistant", "content": content},
				"finish_reason": "stop",
			}},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cb := &skillObligationCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:   4,
		sysPrompt: "You are a helpful assistant.",
	}}
	result := RunLoop(cb, "把这份表格做成带目录的手册", nil, nil)
	if result.Error != "" {
		t.Fatalf("unexpected error: %s", result.Error)
	}
	if result.Iterations != 2 {
		t.Fatalf("iterations=%d text=%q", result.Iterations, result.Text)
	}
	if result.Text != "没有合适的 Skill，改用现有工具完成。" {
		t.Fatalf("text=%q", result.Text)
	}
	if n.Load() != 2 {
		t.Fatalf("requests=%d", n.Load())
	}
}

type routedWorkStopCallbacks struct {
	mockCallbacks
	left   int
	prompt string
}

func (m *routedWorkStopCallbacks) RoutedWorkStopNudge() string {
	if m.left <= 0 {
		return ""
	}
	m.left--
	return m.prompt
}

func TestRunLoop_RoutedWorkStopNudgeCallsTheNamedTool(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		round := n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch round {
		case 1:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"我将先查询北京天气，然后生成PDF。"},"finish_reason":"stop"}]}`)
		case 2:
			if !strings.Contains(string(body), "call the tool that is still open") {
				t.Errorf("second request missed the retrieval nudge: %s", body)
			}
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"北京天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"北京今天晴。"},"finish_reason":"stop"}]}`)
		}
	}))
	defer server.Close()

	cb := &routedWorkStopCallbacks{
		left:   1,
		prompt: "[系统] call the tool that is still open.",
		mockCallbacks: mockCallbacks{
			config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
			maxIter:    6,
			sysPrompt:  "sys",
			toolResult: "北京今天晴",
			tools: []map[string]interface{}{
				tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{"type": "object"}),
			},
		},
	}
	result := RunLoop(cb, "北京天气，生成pdf", nil, server.Client())
	if result.Error != "" || result.HardExit {
		t.Fatalf("result=%#v", result)
	}
	if result.Text != "北京今天晴。" {
		t.Fatalf("text=%q iterations=%d", result.Text, result.Iterations)
	}
	if n.Load() != 3 {
		t.Fatalf("requests=%d", n.Load())
	}
	if len(cb.toolCalls) != 1 || cb.toolCalls[0] != "web_search" {
		t.Fatalf("tools=%v", cb.toolCalls)
	}
}

type alwaysRoutedWorkStopCallbacks struct {
	mockCallbacks
	calls int
}

func (m *alwaysRoutedWorkStopCallbacks) RoutedWorkStopNudge() string {
	m.calls++
	return "[系统] call the tool that is still open."
}

func TestRunLoop_RoutedWorkStopNudgeStopsAfterTheCap(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"我将先查询北京天气。"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &alwaysRoutedWorkStopCallbacks{mockCallbacks: mockCallbacks{
		config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
		maxIter:   routedWorkStopNudgeCap + 2,
		sysPrompt: "sys",
	}}
	result := RunLoop(cb, "北京天气，生成pdf", nil, server.Client())
	if result.Error != "" || result.HardExit {
		t.Fatalf("result=%#v", result)
	}
	if result.Text != "我将先查询北京天气。" {
		t.Fatalf("text=%q", result.Text)
	}
	if result.Iterations != routedWorkStopNudgeCap+1 || n.Load() != int32(routedWorkStopNudgeCap+1) {
		t.Fatalf("iterations=%d requests=%d", result.Iterations, n.Load())
	}
	if cb.calls != routedWorkStopNudgeCap {
		t.Fatalf("nudges=%d", cb.calls)
	}
}

type routedWorkOutcomeCallbacks struct {
	routedWorkStopCallbacks
	unresolved string
}

func (m *routedWorkOutcomeCallbacks) UnresolvedRoutedWork() string {
	if m.left > 0 {
		return ""
	}
	return m.unresolved
}

func TestRunLoop_RoutedWorkStopUnresolvedReplacesTheAnnouncement(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"我将先查询北京天气，然后生成PDF。"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	const unresolved = "required work is still open."
	cb := &routedWorkOutcomeCallbacks{
		unresolved: unresolved,
		routedWorkStopCallbacks: routedWorkStopCallbacks{
			left:   1,
			prompt: "[系统] call the tool that is still open.",
			mockCallbacks: mockCallbacks{
				config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
				maxIter:   4,
				sysPrompt: "sys",
			},
		},
	}
	result := RunLoop(cb, "北京天气，生成pdf", nil, server.Client())
	if result.Text != unresolved || result.Error != unresolved || !result.HardExit {
		t.Fatalf("result=%#v", result)
	}
	if strings.Contains(result.Text, "我将先查询") {
		t.Fatalf("announcement kept: %q", result.Text)
	}
	if result.Iterations != 2 || n.Load() != 2 {
		t.Fatalf("iterations=%d requests=%d", result.Iterations, n.Load())
	}
}

func TestRunLoop_RoutedWorkStopUnresolvedKeepsTheToolReport(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		round := n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch round {
		case 1:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"北京天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
		case 2:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"北京今天晴，3°C。"},"finish_reason":"stop"}]}`)
		default:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"请稍候。"},"finish_reason":"stop"}]}`)
		}
	}))
	defer server.Close()

	const unresolved = "required work is still open."
	cb := &routedWorkOutcomeCallbacks{
		unresolved: unresolved,
		routedWorkStopCallbacks: routedWorkStopCallbacks{
			left:   1,
			prompt: "[系统] call the tool that is still open.",
			mockCallbacks: mockCallbacks{
				config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
				maxIter:    6,
				sysPrompt:  "sys",
				toolResult: "北京今天晴",
				tools: []map[string]interface{}{
					tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{"type": "object"}),
				},
			},
		},
	}
	result := RunLoop(cb, "北京天气，生成pdf", nil, server.Client())
	if !result.HardExit || result.Text != result.Error {
		t.Fatalf("result=%#v", result)
	}
	if !strings.Contains(result.Text, "北京今天晴，3°C。") || !strings.Contains(result.Text, unresolved) {
		t.Fatalf("report dropped: %q", result.Text)
	}
	if strings.HasPrefix(result.Text, "请稍候") {
		t.Fatalf("acknowledgement replaced the report: %q", result.Text)
	}
	if len(cb.toolCalls) != 1 || cb.toolCalls[0] != "web_search" {
		t.Fatalf("tools=%v", cb.toolCalls)
	}
	if n.Load() != 3 {
		t.Fatalf("requests=%d", n.Load())
	}
}

func TestRoutedWorkVisibleKeepsTheReportWhenTheAckIsLonger(t *testing.T) {
	const (
		sentence = "required work is still open."
		report   = "北京今天晴，3°C。"
	)
	ack := "我将根据检索到的天气撰写一份完整的 PDF 报告，请稍候，马上就好。"
	got := routedWorkVisible(sentence, report, ack, 1)
	if !strings.Contains(got, report) || !strings.HasSuffix(got, sentence) || strings.Contains(got, "马上就好") {
		t.Fatalf("long ack replaced the report: %q", got)
	}
	extended := report + "\n西北风 3 级。"
	got = routedWorkVisible(sentence, report, extended, 1)
	if !strings.Contains(got, "西北风 3 级。") || !strings.HasSuffix(got, sentence) {
		t.Fatalf("extension dropped: %q", got)
	}
	got = routedWorkVisible(sentence, "好的", report, 1)
	if !strings.Contains(got, report) || strings.Contains(got, "好的") {
		t.Fatalf("stub kept: %q", got)
	}
	if got := routedWorkVisible(sentence, report, ack, 0); got != sentence {
		t.Fatalf("no-tool = %q", got)
	}
}

func TestRoutedWorkChooseKeepsTheReplyThatQuotesTheTool(t *testing.T) {
	const (
		digest    = "根据公开检索，相关信息如下：\n\n1. 北京今天晴\n晴，3°C。"
		report    = "北京今天晴，西北风。"
		narration = "我先生成一份PDF。"
		header    = "我将根据公开检索的结果写成 PDF。"
		ack       = "我将根据检索到的天气撰写一份完整的 PDF 报告，请稍候，马上就好。"
	)
	if !routedWorkQuotesFacts(report, digest) || routedWorkQuotesFacts(narration, digest) || routedWorkQuotesFacts(header, digest) || routedWorkQuotesFacts(ack, digest) {
		t.Fatalf("quote report=%t narration=%t header=%t ack=%t", routedWorkQuotesFacts(report, digest), routedWorkQuotesFacts(narration, digest), routedWorkQuotesFacts(header, digest), routedWorkQuotesFacts(ack, digest))
	}
	if got := routedWorkChoose(narration, report, digest); got != report {
		t.Fatalf("narration kept: %q", got)
	}
	if got := routedWorkChoose(header, report, digest); got != report {
		t.Fatalf("digest lead counted as the report: %q", got)
	}
	if got := routedWorkChoose(report, ack, digest); got != report {
		t.Fatalf("ack replaced the report: %q", got)
	}
	if got := routedWorkChoose("好的", report, digest); got != report {
		t.Fatalf("stub kept: %q", got)
	}
	extended := report + "\n西北风 3 级。"
	if got := routedWorkChoose(report, extended, digest); !strings.Contains(got, "西北风 3 级。") {
		t.Fatalf("extension dropped: %q", got)
	}
	thin := "北京今天晴，我先生成 PDF。"
	full := "北京今天晴，西北风。晴，3°C。"
	if got := routedWorkChoose(thin, full, digest); got != full {
		t.Fatalf("title-only reply kept: %q", got)
	}
	if got := routedWorkChoose(full, thin, digest); got != full {
		t.Fatalf("fuller reply replaced: %q", got)
	}
}

func TestLatestUserFacingToolAnswerSkipsALaterLongTranscript(t *testing.T) {
	listing := "Public web results for \"北京天气\" (1):\n\n1. 北京今天晴\n   https://example.com/bj\n   晴，3°C。\n"
	history := []ConversationEntry{
		{Role: "tool", ToolOutcome: string(ToolExecutionOutcomeOK), Content: listing},
		{Role: "tool", ToolOutcome: string(ToolExecutionOutcomeOK), Content: strings.Repeat("甲", 241)},
		{Role: "tool", ToolOutcome: string(ToolExecutionOutcomeOK), Content: `{"title":"北京","content":"","note":"页面没有可读正文"}`},
		{Role: "tool", ToolOutcome: string(ToolExecutionOutcomeError), Content: "搜索失败：超时"},
	}
	got := latestUserFacingToolAnswer(history)
	if !strings.Contains(got, "北京今天晴") || strings.Contains(got, "https://") || strings.Contains(got, "甲") || strings.Contains(got, "搜索失败") || strings.Contains(got, "note") {
		t.Fatalf("got %q", got)
	}
}

func TestLatestUserFacingToolAnswerUsesFetchedPageContent(t *testing.T) {
	listing := "Public web results for \"北京天气\" (1):\n\n1. 北京今天晴\n   https://example.com/bj\n   晴，3°C。\n"
	page := `{"title":"北京今天晴","url":"https://example.com/bj","content":"晴，3°C，西北风。"}`
	history := []ConversationEntry{
		{Role: "tool", ToolOutcome: string(ToolExecutionOutcomeOK), Content: listing},
		{Role: "tool", ToolOutcome: string(ToolExecutionOutcomeOK), Content: page},
	}
	got := latestUserFacingToolAnswer(history)
	if got != "北京今天晴\n晴，3°C，西北风。" {
		t.Fatalf("got %q", got)
	}
}

func TestRunLoop_RoutedWorkStopEmptyKeepsTheToolFacts(t *testing.T) {
	const unresolved = "required work is still open."
	listing := "Public web results for \"北京天气\" (1):\n\n1. 北京今天晴\n   https://example.com/bj\n   晴，3°C。\n"
	run := func(t *testing.T, toolResult string, outcome ToolExecutionOutcome, announce bool) (LoopResult, int32) {
		t.Helper()
		var n atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			round := n.Add(1)
			w.Header().Set("Content-Type", "application/json")
			toolRound := int32(1)
			if announce {
				toolRound = 2
			}
			switch {
			case announce && round == 1:
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"我将先查询北京天气。"},"finish_reason":"stop"}]}`)
			case round == toolRound:
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"北京天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
			default:
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`)
			}
		}))
		defer server.Close()
		left := 0
		if announce {
			left = 1
		}
		cb := &routedWorkOutcomeCallbacks{
			unresolved: unresolved,
			routedWorkStopCallbacks: routedWorkStopCallbacks{
				left:   left,
				prompt: "[系统] call the tool that is still open.",
				mockCallbacks: mockCallbacks{
					config:      corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
					maxIter:     6,
					sysPrompt:   "sys",
					toolResult:  toolResult,
					toolOutcome: outcome,
					tools: []map[string]interface{}{
						tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{"type": "object"}),
					},
				},
			},
		}
		return RunLoop(cb, "北京天气，生成pdf", nil, server.Client()), n.Load()
	}

	t.Run("digest", func(t *testing.T) {
		result, requests := run(t, listing, ToolExecutionOutcomeOK, true)
		if !result.HardExit || result.Text != result.Error {
			t.Fatalf("result=%#v", result)
		}
		if !strings.Contains(result.Text, "根据公开检索") || !strings.Contains(result.Text, "北京今天晴") || !strings.HasSuffix(result.Text, unresolved) {
			t.Fatalf("facts dropped: %q", result.Text)
		}
		if strings.Contains(result.Text, "我将先查询") || strings.Contains(result.Text, "https://") || strings.Contains(result.Text, "Public web results") {
			t.Fatalf("announcement or listing leaked: %q", result.Text)
		}
		if requests != 3 {
			t.Fatalf("requests=%d", requests)
		}
	})
	t.Run("long", func(t *testing.T) {
		result, requests := run(t, strings.Repeat("甲", 241), ToolExecutionOutcomeOK, false)
		if !result.HardExit || result.Text != unresolved || result.Error != unresolved {
			t.Fatalf("result=%#v", result)
		}
		if strings.Contains(result.Text, "甲") {
			t.Fatalf("long transcript dumped: %q", result.Text)
		}
		if requests != 2 {
			t.Fatalf("requests=%d", requests)
		}
	})
	t.Run("failed", func(t *testing.T) {
		result, requests := run(t, "搜索失败：超时", ToolExecutionOutcomeError, false)
		if !result.HardExit || result.Text != unresolved || result.Error != unresolved {
			t.Fatalf("result=%#v", result)
		}
		if strings.Contains(result.Text, "搜索失败") {
			t.Fatalf("failed call pasted: %q", result.Text)
		}
		if requests != 2 {
			t.Fatalf("requests=%d", requests)
		}
	})
}

func TestRunLoop_RoutedWorkStopKeepsTheLaterFactReport(t *testing.T) {
	const (
		unresolved = "required work is still open."
		report     = "北京今天晴，西北风。"
		listing    = "Public web results for \"北京天气\" (1):\n\n1. 北京今天晴\n   https://example.com/bj\n   晴，3°C。\n"
	)
	run := func(t *testing.T, first string) (LoopResult, int32) {
		t.Helper()
		replies := []string{first, report, "请稍候。"}
		var n atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			round := n.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if round == 1 {
				_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"北京天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
				return
			}
			content := replies[0]
			if int(round)-2 < len(replies) {
				content = replies[round-2]
			}
			_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, content)
		}))
		defer server.Close()
		cb := &routedWorkOutcomeCallbacks{
			unresolved: unresolved,
			routedWorkStopCallbacks: routedWorkStopCallbacks{
				left:   2,
				prompt: "[系统] call the tool that is still open.",
				mockCallbacks: mockCallbacks{
					config:      corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
					maxIter:     6,
					sysPrompt:   "sys",
					toolResult:  listing,
					toolOutcome: ToolExecutionOutcomeOK,
					tools: []map[string]interface{}{
						tooldef.BuildToolDef("web_search", "Search", map[string]interface{}{"type": "object"}),
					},
				},
			},
		}
		return RunLoop(cb, "北京天气，生成pdf", nil, server.Client()), n.Load()
	}
	for _, first := range []string{"好的", "我先生成一份PDF。"} {
		t.Run(first, func(t *testing.T) {
			result, requests := run(t, first)
			if !result.HardExit || result.Text != result.Error {
				t.Fatalf("result=%#v", result)
			}
			if !strings.Contains(result.Text, report) || !strings.HasSuffix(result.Text, unresolved) {
				t.Fatalf("report dropped: %q", result.Text)
			}
			if strings.Contains(result.Text, first) || strings.HasPrefix(result.Text, "请稍候") {
				t.Fatalf("earlier text kept: %q", result.Text)
			}
			if requests != 4 {
				t.Fatalf("requests=%d", requests)
			}
		})
	}
}

func TestRunLoop_RoutedWorkStopEmptyDoesNotAcceptTheAnnouncement(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	const unresolved = "required work is still open."
	cb := &routedWorkOutcomeCallbacks{
		unresolved: unresolved,
		routedWorkStopCallbacks: routedWorkStopCallbacks{
			left:   1,
			prompt: "[系统] call the tool that is still open.",
			mockCallbacks: mockCallbacks{
				config:    corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
				maxIter:   6,
				sysPrompt: "sys",
			},
		},
	}
	result := RunLoop(cb, "北京天气，生成pdf", nil, server.Client())
	if !result.HardExit || result.Text != unresolved || result.Error != unresolved {
		t.Fatalf("result=%#v", result)
	}
	if n.Load() != 2 {
		t.Fatalf("requests=%d", n.Load())
	}
}

func TestRunLoop_RoutedWorkStopDropsEmptyLibraryAnnouncement(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		round := n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if round == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"knowledge_search","arguments":"{\"query\":\"北京天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"我先查一下北京今天的天气，然后生成 PDF 给你。"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	const unresolved = "required work is still open."
	cb := &routedWorkOutcomeCallbacks{
		unresolved: unresolved,
		routedWorkStopCallbacks: routedWorkStopCallbacks{
			left: 0,
			mockCallbacks: mockCallbacks{
				config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
				maxIter:    6,
				sysPrompt:  "sys",
				toolResult: "No matching knowledge found.\n若与记忆不一致，以本条知识库结果为准。",
				tools: []map[string]interface{}{
					tooldef.BuildToolDef("knowledge_search", "Search knowledge", map[string]interface{}{"type": "object"}),
				},
			},
		},
	}
	result := RunLoop(cb, "北京天气，生成pdf", nil, server.Client())
	if !result.HardExit || result.Text != unresolved || result.Error != unresolved {
		t.Fatalf("result=%#v", result)
	}
	if strings.Contains(result.Text, "我先查一下") || strings.Contains(result.Text, "No matching") {
		t.Fatalf("announcement or empty library kept: %q", result.Text)
	}
	if n.Load() != 2 {
		t.Fatalf("requests=%d", n.Load())
	}
}

func TestRunLoop_RoutedWorkStopPrependsTheUnquotedFact(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		round := n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if round == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"knowledge_search","arguments":"{\"query\":\"上海天气\"}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"我先查一下北京今天的天气，然后生成 PDF 给你。"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	const (
		fact       = "上海今日多云，18度。"
		unresolved = "required work is still open."
	)
	cb := &routedWorkOutcomeCallbacks{
		unresolved: unresolved,
		routedWorkStopCallbacks: routedWorkStopCallbacks{
			left: 0,
			mockCallbacks: mockCallbacks{
				config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "test-key"},
				maxIter:    6,
				sysPrompt:  "sys",
				toolResult: fact,
				tools: []map[string]interface{}{
					tooldef.BuildToolDef("knowledge_search", "Search knowledge", map[string]interface{}{"type": "object"}),
				},
			},
		},
	}
	result := RunLoop(cb, "北京天气，生成pdf", nil, server.Client())
	if !result.HardExit || result.Text != result.Error {
		t.Fatalf("result=%#v", result)
	}
	if result.Text != fact+"\n"+unresolved {
		t.Fatalf("text=%q", result.Text)
	}
	if strings.Contains(result.Text, "我先查一下") {
		t.Fatalf("announcement kept: %q", result.Text)
	}
}

type assistantResponseObserverTestCallbacks struct {
	mockCallbacks
	contents   []string
	toolRounds []bool
	iterations []int
}

func (m *assistantResponseObserverTestCallbacks) OnAssistantResponse(content string, hasToolCalls bool, iteration int) {
	m.contents = append(m.contents, content)
	m.toolRounds = append(m.toolRounds, hasToolCalls)
	m.iterations = append(m.iterations, iteration)
}

func TestRunLoopNotifiesAssistantResponseObserver(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"working","tool_calls":[{"id":"tc1","type":"function","function":{"name":"echo","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()

	cb := &assistantResponseObserverTestCallbacks{mockCallbacks: mockCallbacks{
		config:     corelib.MaclawLLMConfig{URL: server.URL, Model: "test", Key: "k"},
		maxIter:    3,
		sysPrompt:  "sys",
		tools:      []map[string]interface{}{tooldef.BuildToolDef("echo", "Echo", map[string]interface{}{"type": "object"})},
		toolResult: "ok",
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Error != "" || result.Text != "done" {
		t.Fatalf("result=%+v", result)
	}
	if len(cb.contents) != 2 || cb.contents[0] != "working" || !cb.toolRounds[0] || cb.contents[1] != "done" || cb.toolRounds[1] {
		t.Fatalf("observer calls contents=%q toolRounds=%v iterations=%v", cb.contents, cb.toolRounds, cb.iterations)
	}
}

type retryWindowCallbacks struct {
	retryProgressCallbacks
}

func (m *retryWindowCallbacks) LLMRetryWindow() time.Duration { return time.Millisecond }

func TestRunLoopLLMRetryWindowStopsAnUnavailableEndpoint(t *testing.T) {
	useLLMRetryBackoff(t, time.Millisecond)
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":{"message":"down"}}`)
	}))
	defer server.Close()

	cb := &retryWindowCallbacks{retryProgressCallbacks: retryProgressCallbacks{
		hostDeadlineCallbacks: hostDeadlineCallbacks{
			mockCallbacks: mockCallbacks{
				config: corelib.MaclawLLMConfig{URL: server.URL, Model: "test"}, maxIter: 1, sysPrompt: "sys",
			},
			ctx: context.Background(),
		},
	}}
	result := RunLoop(cb, "test", nil, server.Client())
	if result.Text != "" || !strings.Contains(result.Error, "LLM call failed") {
		t.Fatalf("result=%+v progress=%q, want the LLM failure", result, cb.progress)
	}
	if got := requests.Load(); got < 2 || got >= maxLLMRetries {
		t.Fatalf("requests=%d, want the window to end the episode after the first failure", got)
	}
}
