package guiapp

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestRemoteSessionManagerHasActiveSessionsForProjectIsScoped(t *testing.T) {
	manager := &RemoteSessionManager{sessions: map[string]*RemoteSession{
		"other": {ID: "other", ProjectPath: `D:\tasks\other`, Status: SessionRunning},
		"done":  {ID: "done", ProjectPath: `D:\tasks\current`, Status: SessionExited},
	}}

	if !manager.HasActiveSessions() {
		t.Fatal("expected global active session")
	}
	if manager.HasActiveSessionsForProject(`D:\tasks\current`) {
		t.Fatal("inactive session in current project must not count as active")
	}
	if !manager.HasActiveSessionsForProject(`D:\tasks\other`) {
		t.Fatal("active session in matching project should be detected")
	}
	if manager.HasActiveSessionsForProject("") {
		t.Fatal("projectless local AI request must not inherit active project sessions")
	}
}

func TestBuildGuideLaunchInjectionMarksReferenceOnly(t *testing.T) {
	got := buildGuideLaunchInjection(" saved context ")
	if !strings.Contains(got, "saved context") || !strings.Contains(got, "引导发射参考") {
		t.Fatalf("reference injection missing marker or content: %q", got)
	}
	if !strings.Contains(got, "不要把它当作新的用户回合") {
		t.Fatalf("reference injection should prevent treating context as user input: %q", got)
	}
	if buildGuideLaunchInjection("   ") != "" {
		t.Fatalf("empty guide launch text should not create an injection")
	}
}

func TestBuildGuideLaunchInjectionIncludesSteeringContract(t *testing.T) {
	got := buildGuideLaunchInjection("pivot to Beijing weather")
	if !strings.Contains(got, "live user steering") || !strings.Contains(got, "fired guidance wins") {
		t.Fatalf("guide launch injection should force replanning under user steering: %q", got)
	}
	if !strings.Contains(got, "re-evaluate the current plan, tool choice, and answer direction") {
		t.Fatalf("guide launch injection should require plan and tool re-evaluation: %q", got)
	}
	if !strings.Contains(got, "next visible assistant response") || !strings.Contains(got, "Do not emit a canned receipt") {
		t.Fatalf("guide launch injection should require a natural, non-formulaic response: %q", got)
	}
}

func TestGuideLaunchReferenceDetectionAcceptsLegacyInstruction(t *testing.T) {
	legacyInstruction := guideLaunchReferenceInstructionPrefix + " Treat it as live user steering for the next agent loop: re-evaluate the current plan, tool choice, and answer direction under this guidance before continuing. If it conflicts with stale reasoning or an in-flight tool decision, the fired guidance wins for the next step. Do not treat it as an independent new chat turn, and do not finalize solely because this directive arrived. \u4e0d\u8981\u628a\u5b83\u5f53\u4f5c\u65b0\u7684\u7528\u6237\u56de\u5408\u3002"
	legacy := guideLaunchReferenceMarker + "\n" + legacyInstruction + "\nold pending guide"
	if !isGuideLaunchReferenceInjection(legacy) {
		t.Fatalf("legacy guide launch injection should still be recognized")
	}
	if got := stripInjectionPrefix(legacy); got != "old pending guide" {
		t.Fatalf("stripInjectionPrefix(legacy) = %q, want fired text only", got)
	}
}

func TestGuideLaunchReferenceDetectionToleratesInstructionRevision(t *testing.T) {
	revised := guideLaunchReferenceMarker + "\n" + guideLaunchReferenceInstructionPrefix + " Revised steering wording.\nfuture pending guide"
	if !isGuideLaunchReferenceInjection(revised) {
		t.Fatalf("revised guide launch instruction should still be recognized")
	}
	if got := stripInjectionPrefix(revised); got != "future pending guide" {
		t.Fatalf("stripInjectionPrefix(revised) = %q, want fired text only", got)
	}
}

func TestNormalizeAIAssistantSessionUserID(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "empty falls back", input: " ", want: ""},
		{name: "local", input: desktopUserID, want: desktopUserID},
		{name: "project", input: desktopUserID + ":D:/work/project", want: projectSessionOwnerID("D:/work/project")},
		{name: "project path is trimmed", input: desktopUserID + ":  D:/work/project  ", want: projectSessionOwnerID("D:/work/project")},
		{name: "project path is normalized", input: desktopUserID + `:d:\work\project\.`, want: projectSessionOwnerID(`d:\work\project\.`)},
		{name: "empty project rejected", input: desktopUserID + ":", wantErr: true},
		{name: "foreign user rejected", input: "weixin:user", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeAIAssistantSessionUserID(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("normalizeAIAssistantSessionUserID() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestActiveAIAssistantLoopUserIDIgnoresNonDesktopUsers(t *testing.T) {
	h := &IMMessageHandler{lastUserID: "weixin:user"}
	if got := activeAIAssistantLoopUserID(h); got != desktopUserID {
		t.Fatalf("activeAIAssistantLoopUserID() = %q, want %q", got, desktopUserID)
	}

	h.lastUserID = desktopUserID + ":D:/work/project"
	if got := activeAIAssistantLoopUserID(h); got != desktopUserID {
		t.Fatalf("legacy activeAIAssistantLoopUserID() = %q, want desktop fallback", got)
	}
}

func TestCancelAIAssistantSessionDoesNotCancelIMLoop(t *testing.T) {
	weixinLoop := NewLoopContext("weixin", 3, nil)
	h := &IMMessageHandler{lastUserID: "weixin:user", currentLoopCtx: weixinLoop}
	h.setSessionLoopCtx("weixin:user", weixinLoop)

	if _, err := cancelAIAssistantSessionForHandler(h, ""); err == nil {
		t.Fatal("desktop AI cancel should fail when only an IM loop is active")
	}
	if weixinLoop.IsCancelled() {
		t.Fatal("desktop AI cancel must not cancel IM loop selected by legacy lastUserID")
	}
}

func TestCancelAIAssistantSessionTargetsDesktopLoop(t *testing.T) {
	desktopLoop := NewLoopContext("desktop", 3, nil)
	h := &IMMessageHandler{lastUserID: desktopUserID, currentLoopCtx: desktopLoop}
	h.setSessionLoopCtx(desktopUserID, desktopLoop)
	go func() {
		<-desktopLoop.CancelC
		desktopLoop.Done()
	}()

	if _, err := cancelAIAssistantSessionForHandler(h, ""); err != nil {
		t.Fatalf("desktop AI cancel error = %v", err)
	}
	if !desktopLoop.IsCancelled() {
		t.Fatal("desktop AI cancel should cancel active desktop loop")
	}
}

func TestCancelAIAssistantSessionWithoutUserIDDoesNotCancelProjectLoop(t *testing.T) {
	projectUserID := desktopUserID + ":D:/work/project"
	projectLoop := NewLoopContext("project", 3, nil)
	h := &IMMessageHandler{lastUserID: projectUserID, currentLoopCtx: projectLoop}
	h.setSessionLoopCtx(projectUserID, projectLoop)

	if _, err := cancelAIAssistantSessionForHandler(h, ""); err == nil {
		t.Fatal("legacy desktop cancel without session id should target local desktop, not project tab")
	}
	if projectLoop.IsCancelled() {
		t.Fatal("legacy desktop cancel leaked into project tab loop")
	}
}

func TestInjectGuideReferenceTargetsOnlyExplicitActiveSession(t *testing.T) {
	h := &IMMessageHandler{}
	projectUserID := desktopUserID + ":D:/work/project"

	if h.InjectGuideReference(projectUserID, "project guide") {
		t.Fatalf("inactive project session should reject guide reference")
	}
	h.setSessionLoopCtx(desktopUserID, NewLoopContext("local", 1, nil))
	if !h.InjectGuideReference(desktopUserID, "local guide") {
		t.Fatalf("active local session should accept guide reference")
	}
	if h.InjectGuideReference(projectUserID, "project guide") {
		t.Fatalf("inactive project session should still reject guide reference")
	}

	h.setSessionLoopCtx(projectUserID, NewLoopContext("project", 1, nil))
	if !h.InjectGuideReference(projectUserID, "project guide") {
		t.Fatalf("active project session should accept guide reference")
	}

	localRaw, ok := h.pendingInjection.Load(desktopUserID)
	if !ok || !strings.Contains(localRaw.(string), "local guide") || strings.Contains(localRaw.(string), "project guide") {
		t.Fatalf("local pending injection not isolated: %#v", localRaw)
	}
	projectRaw, ok := h.pendingInjection.Load(projectUserID)
	if !ok || !strings.Contains(projectRaw.(string), "project guide") || strings.Contains(projectRaw.(string), "local guide") {
		t.Fatalf("project pending injection not isolated: %#v", projectRaw)
	}
}

func TestInjectGuideReferenceRequestsReplanForActiveSession(t *testing.T) {
	h := &IMMessageHandler{}
	ctx := NewLoopContext("guide-replan", 10, nil)
	h.setSessionLoopCtx(desktopUserID, ctx)
	opCtx, end, revision := ctx.BeginReplannableOperation(context.Background())
	defer end()

	if !h.InjectGuideReference(desktopUserID, "pivot to Beijing weather") {
		t.Fatal("active session should accept guide reference")
	}
	if ctx.IsCancelled() {
		t.Fatal("guide reference should not cancel whole loop")
	}
	if !ctx.ReplanRequestedSince(revision) {
		t.Fatal("guide reference should request replanning")
	}
	select {
	case <-opCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("guide reference did not cancel active operation")
	}
}

func TestInjectGuideReferenceWithIDIsIdempotent(t *testing.T) {
	h := &IMMessageHandler{}
	ctx := NewLoopContext("guide-idempotent", 10, nil)
	h.setSessionLoopCtx(desktopUserID, ctx)

	if !h.InjectGuideReferenceWithID(desktopUserID, "pivot once", "buf-123") {
		t.Fatal("first guide launch should be accepted")
	}
	first, ok := h.pendingInjection.Load(desktopUserID)
	if !ok {
		t.Fatal("first guide launch should be queued")
	}
	if !h.InjectGuideReferenceWithID(desktopUserID, "pivot once", "buf-123") {
		t.Fatal("retry of an accepted guide launch should report success")
	}
	second, ok := h.pendingInjection.Load(desktopUserID)
	if !ok || second != first {
		t.Fatalf("retry duplicated or changed pending injection: first=%#v second=%#v", first, second)
	}
	if !h.InjectGuideReferenceWithID(desktopUserID, "another pivot", "buf-456") {
		t.Fatal("a distinct guide launch ID should be accepted")
	}
	third := mustPendingInjectionString(t, h, desktopUserID)
	if strings.Count(third, guideLaunchReferenceMarker) != 2 {
		t.Fatalf("distinct launch should append exactly once, got %#v", third)
	}
}

func TestInjectGuideReferenceWithIDConcurrentRetriesInjectOnce(t *testing.T) {
	h := &IMMessageHandler{}
	h.setSessionLoopCtx(desktopUserID, NewLoopContext("guide-concurrent-idempotent", 10, nil))
	const attempts = 16
	results := make(chan bool, attempts)
	for i := 0; i < attempts; i++ {
		go func() {
			results <- h.InjectGuideReferenceWithID(desktopUserID, "one concurrent pivot", "buf-concurrent")
		}()
	}
	for i := 0; i < attempts; i++ {
		if !<-results {
			t.Fatal("all retries of the accepted launch should report success")
		}
	}
	pending := mustPendingInjectionString(t, h, desktopUserID)
	if strings.Count(pending, guideLaunchReferenceMarker) != 1 {
		t.Fatalf("concurrent retries injected more than once: %#v", pending)
	}
}

func TestInjectGuideReferenceWithIDRejectedAttemptCanRetryLater(t *testing.T) {
	h := &IMMessageHandler{}
	if h.InjectGuideReferenceWithID(desktopUserID, "retry when active", "buf-rejected") {
		t.Fatal("inactive loop should reject the first attempt")
	}
	h.setSessionLoopCtx(desktopUserID, NewLoopContext("guide-retry-after-reject", 10, nil))
	if !h.InjectGuideReferenceWithID(desktopUserID, "retry when active", "buf-rejected") {
		t.Fatal("a rejected ID must not be cached as permanently rejected")
	}
	pending := mustPendingInjectionString(t, h, desktopUserID)
	if strings.Count(pending, guideLaunchReferenceMarker) != 1 {
		t.Fatalf("retry after rejection should inject exactly once: %#v", pending)
	}
}

func TestInjectGuideReferenceWithIDPrunesExpiredAcceptance(t *testing.T) {
	h := &IMMessageHandler{}
	expiredKey := desktopUserID + "\x00buf-expired"
	expired := &guideLaunchAcceptance{
		done:       make(chan struct{}),
		accepted:   true,
		acceptedAt: time.Now().Add(-guideLaunchAcceptanceTTL - time.Second),
	}
	close(expired.done)
	h.acceptedGuideLaunchIDs.Store(expiredKey, expired)
	h.setSessionLoopCtx(desktopUserID, NewLoopContext("guide-expired-id", 10, nil))

	if !h.InjectGuideReferenceWithID(desktopUserID, "fresh after expiry", "buf-expired") {
		t.Fatal("expired acceptance should not suppress a fresh guide launch")
	}
	pending := mustPendingInjectionString(t, h, desktopUserID)
	if strings.Count(pending, guideLaunchReferenceMarker) != 1 || !strings.Contains(pending, "fresh after expiry") {
		t.Fatalf("fresh launch after expiry was not injected exactly once: %#v", pending)
	}
	actual, ok := h.acceptedGuideLaunchIDs.Load(expiredKey)
	if !ok || actual == expired {
		t.Fatal("expired acceptance should be replaced by the fresh result")
	}
}

func TestInjectGuideReferenceWithIDRejectsSameIDDifferentText(t *testing.T) {
	h := &IMMessageHandler{}
	h.setSessionLoopCtx(desktopUserID, NewLoopContext("guide-id-collision", 10, nil))
	if !h.InjectGuideReferenceWithID(desktopUserID, "original instruction", "buf-collision") {
		t.Fatal("original guide should be accepted")
	}
	if h.InjectGuideReferenceWithID(desktopUserID, "different instruction", "buf-collision") {
		t.Fatal("same ID with different text must not claim acceptance")
	}
	pending := mustPendingInjectionString(t, h, desktopUserID)
	if strings.Count(pending, guideLaunchReferenceMarker) != 1 || strings.Contains(pending, "different instruction") {
		t.Fatalf("ID collision changed the accepted instruction: %#v", pending)
	}
}

func TestHasAcceptedGuideReferenceIsReadOnly(t *testing.T) {
	h := &IMMessageHandler{}
	h.setSessionLoopCtx(desktopUserID, NewLoopContext("guide-status", 10, nil))
	if !h.InjectGuideReferenceWithID(desktopUserID, "status check", "buf-status") {
		t.Fatal("guide should be accepted before status check")
	}
	before := mustPendingInjectionString(t, h, desktopUserID)
	if !h.HasAcceptedGuideReference(desktopUserID, "status check", "buf-status") {
		t.Fatal("status check should find the accepted guide")
	}
	after := mustPendingInjectionString(t, h, desktopUserID)
	if after != before {
		t.Fatalf("read-only status check changed pending injection: before=%#v after=%#v", before, after)
	}
	if h.HasAcceptedGuideReference(desktopUserID, "different text", "buf-status") {
		t.Fatal("status check must bind the ID to identical text")
	}
	if h.HasAcceptedGuideReference(desktopUserID, "status check", "missing-id") {
		t.Fatal("unknown guide ID must not report accepted")
	}
}

func mustPendingInjectionString(t *testing.T, h *IMMessageHandler, userID string) string {
	t.Helper()
	raw, ok := h.pendingInjection.Load(userID)
	if !ok {
		t.Fatal("expected pending injection")
	}
	text, ok := raw.(string)
	if !ok {
		t.Fatalf("pending injection has unexpected type %T", raw)
	}
	return text
}

func TestInjectGuideReferenceRejectsCancelledLoopWhileItUnwinds(t *testing.T) {
	h := &IMMessageHandler{}
	ctx := NewLoopContext("cancelled-guide", 10, nil)
	h.setSessionLoopCtx(desktopUserID, ctx)
	ctx.Cancel()

	if h.InjectGuideReference(desktopUserID, "must not be stranded") {
		t.Fatal("cancelled loop must reject guide reference even before runtime cleanup")
	}
	if _, ok := h.pendingInjection.Load(desktopUserID); ok {
		t.Fatal("rejected guide must remain in the client queue, not the backend injection bag")
	}
}

func TestInjectGuideReferenceRejectsRecentLoopEndWithoutConsumer(t *testing.T) {
	h := &IMMessageHandler{}
	state := h.getSessionLoop(desktopUserID)
	state.stateMu.Lock()
	state.endedAt = time.Now()
	state.stateMu.Unlock()

	if h.InjectGuideReference(desktopUserID, "late guide") {
		t.Fatalf("finished desktop session must not acknowledge a guide without a consumer")
	}
	if _, ok := h.pendingPreLoopGuide.Load(desktopUserID); ok {
		t.Fatalf("rejected late guide must remain in the client queue, not the pre-loop bag")
	}
}

func TestInjectGuideReferenceRejectsUnpublishedLoopStartingWindow(t *testing.T) {
	h := &IMMessageHandler{}
	state := h.getSessionLoop(desktopUserID)
	state.mu.Lock()
	defer state.mu.Unlock()
	if h.InjectGuideReference(desktopUserID, "starting guide") {
		t.Fatalf("unpublished starting work must not claim an LLM consumer")
	}
	raw, ok := h.pendingPreLoopGuide.Load(desktopUserID)
	if ok {
		t.Fatalf("rejected guide must not be stranded in pre-loop storage: %#v", raw)
	}
}

func TestInjectGuideReferenceRejectsUnmarkedSessionMutexOwner(t *testing.T) {
	h := &IMMessageHandler{}
	state := h.getSessionLoop(desktopUserID)
	state.mu.Lock()
	defer state.mu.Unlock()

	if h.InjectGuideReference(desktopUserID, "must not be stranded") {
		t.Fatal("mutex ownership without an explicit loop start must not accept guide input")
	}
	if _, ok := h.pendingPreLoopGuide.Load(desktopUserID); ok {
		t.Fatal("rejected guide must remain in the durable client queue")
	}
}

func TestInjectGuideReferenceRejectsStaleLoopEnd(t *testing.T) {
	h := &IMMessageHandler{}
	state := h.getSessionLoop(desktopUserID)
	state.stateMu.Lock()
	state.endedAt = time.Now().Add(-3 * time.Minute)
	state.stateMu.Unlock()

	if h.InjectGuideReference(desktopUserID, "stale guide") {
		t.Fatalf("stale finished desktop session should reject guide reference")
	}
}

func TestLoopCleanupPreservesLateGuideReference(t *testing.T) {
	h := &IMMessageHandler{}
	cleanup := h.beginAgentLoopRuntime(NewLoopContext("late-guide", 1, nil), desktopUserID, "task", desktopPlatform)
	h.accumulateInjection(desktopUserID, buildGuideLaunchInjection("arrived after final pass"))

	cleanup()

	raw, ok := h.pendingInjection.Load(desktopUserID)
	if !ok || !strings.Contains(raw.(string), "arrived after final pass") {
		t.Fatalf("cleanup should preserve late guide reference, got %#v", raw)
	}
}

func TestLoopCleanupClearsLateSupplementary(t *testing.T) {
	h := &IMMessageHandler{}
	cleanup := h.beginAgentLoopRuntime(NewLoopContext("late-supplement", 1, nil), desktopUserID, "task", desktopPlatform)
	h.accumulateInjection(desktopUserID, "[用户补充] ordinary late supplement")

	cleanup()

	if raw, ok := h.pendingInjection.Load(desktopUserID); ok {
		t.Fatalf("cleanup should clear late ordinary supplement, got %#v", raw)
	}
}

func TestLoopCleanupKeepsOnlyLateGuideWhenMixedWithSupplementary(t *testing.T) {
	h := &IMMessageHandler{}
	cleanup := h.beginAgentLoopRuntime(NewLoopContext("mixed-late-guide", 1, nil), desktopUserID, "task", desktopPlatform)
	h.accumulateInjection(desktopUserID, "[用户补充] ordinary late supplement")
	h.accumulateInjection(desktopUserID, buildGuideLaunchInjection("late guide survives"))

	cleanup()

	raw, ok := h.pendingInjection.Load(desktopUserID)
	if !ok {
		t.Fatal("cleanup should preserve late guide reference")
	}
	text := raw.(string)
	if !strings.Contains(text, "late guide survives") || strings.Contains(text, "ordinary late supplement") {
		t.Fatalf("cleanup should keep only guide reference, got %#v", text)
	}
}

func TestLoopCleanupDropsSupplementaryAfterLateGuide(t *testing.T) {
	h := &IMMessageHandler{}
	cleanup := h.beginAgentLoopRuntime(NewLoopContext("guide-then-supplement", 1, nil), desktopUserID, "task", desktopPlatform)
	h.accumulateInjection(desktopUserID, buildGuideLaunchInjection("late guide first"))
	h.accumulateInjection(desktopUserID, "[用户补充] ordinary late supplement")

	cleanup()

	raw, ok := h.pendingInjection.Load(desktopUserID)
	if !ok {
		t.Fatal("cleanup should preserve late guide reference")
	}
	text := raw.(string)
	if !strings.Contains(text, "late guide first") || strings.Contains(text, "ordinary late supplement") {
		t.Fatalf("cleanup should drop supplementary after guide, got %#v", text)
	}
}

func TestStripInjectionPrefixKeepsOnlyGuideLaunchUserText(t *testing.T) {
	injected := buildGuideLaunchInjection("use ssh next")
	if got := stripInjectionPrefix(injected); got != "use ssh next" {
		t.Fatalf("stripInjectionPrefix() = %q, want fired text only", got)
	}

	combined := buildGuideLaunchInjection("use ssh next") + "\n" + buildGuideLaunchInjection("then inspect logs")
	if got := stripInjectionPrefix(combined); got != "use ssh next\nthen inspect logs" {
		t.Fatalf("stripInjectionPrefix() = %q, want both fired texts only", got)
	}

	literalMarker := guideLaunchReferenceMarker + "\nkeep this user text"
	if got := stripInjectionPrefix(literalMarker); got != literalMarker {
		t.Fatalf("stripInjectionPrefix() = %q, want literal user marker preserved", got)
	}
}

func TestGuideLaunchPendingReferenceExtendsFinalizationBoundary(t *testing.T) {
	if got := extendEffectiveMaxForPendingGuideReference(3, 3, true); got != 4 {
		t.Fatalf("extendEffectiveMaxForPendingGuideReference() = %d, want 4", got)
	}
	if got := extendEffectiveMaxForPendingGuideReference(2, 3, true); got != 3 {
		t.Fatalf("early guide reference should not change effective max, got %d", got)
	}
	if got := extendEffectiveMaxForPendingGuideReference(3, 3, false); got != 3 {
		t.Fatalf("without guide reference effective max changed to %d", got)
	}
}

func TestGuideLaunchBoundaryExtensionDoesNotPersistToLoopContext(t *testing.T) {
	h := &IMMessageHandler{}
	ctx := NewLoopContext("guide-boundary", 3, nil)
	h.accumulateInjection(desktopUserID, buildGuideLaunchInjection("steer next round"))

	if got := h.applyAgentLoopBoundaryExtensions(ctx, desktopUserID, 3, 3); got != 4 {
		t.Fatalf("guide boundary extension = %d, want 4", got)
	}
	if got := ctx.MaxIterations(); got != 3 {
		t.Fatalf("guide extension should stay transient; ctx max = %d, want 3", got)
	}
}

func TestPendingGuideReferenceDetectionRequiresInstructionWrapper(t *testing.T) {
	h := &IMMessageHandler{}
	h.accumulateInjection(desktopUserID, buildGuideLaunchInjection("steer next round"))
	if !h.hasPendingGuideReferenceInjection(desktopUserID) {
		t.Fatal("expected pending guide reference to be detected")
	}

	h.pendingInjection.Delete(desktopUserID)
	h.accumulateInjection(desktopUserID, guideLaunchReferenceMarker+"\nliteral user text")
	if h.hasPendingGuideReferenceInjection(desktopUserID) {
		t.Fatal("literal marker without instruction wrapper should not be treated as guide reference")
	}
}

func TestPendingGuideReferenceContinuesBeforeNoToolFinalization(t *testing.T) {
	for _, tc := range []struct {
		name  string
		phase *agentLoopPhase
	}{
		{name: "with phase", phase: &agentLoopPhase{}},
		{name: "without phase", phase: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &IMMessageHandler{}
			h.accumulateInjection(desktopUserID, buildGuideLaunchInjection("answer this before finishing"))

			result := h.handleAgentLoopNoToolPath(agentLoopNoToolPathOptions{
				UserID:         desktopUserID,
				UserText:       "original task",
				MessageContent: "final-looking answer",
				Phase:          tc.phase,
				Choice: llm.Choice{Message: llm.Message{
					Role:    "assistant",
					Content: "final-looking answer",
				}},
				LengthContinuationBuffer: &strings.Builder{},
			})

			if !result.ContinueLoop {
				t.Fatal("expected pending guide reference to continue loop before no-tool finalization")
			}
			if result.Response != nil {
				t.Fatalf("expected no final response while guide reference is pending, got %#v", result.Response)
			}
		})
	}
}

type fakePTYSession struct {
	pid         int
	startErr    error
	outputCh    chan []byte
	exitCh      chan PTYExit
	writes      [][]byte
	interrupted bool
	killed      bool
}

func newFakePTYSession(pid int) *fakePTYSession {
	return &fakePTYSession{
		pid:      pid,
		outputCh: make(chan []byte, 8),
		exitCh:   make(chan PTYExit, 1),
	}
}

func (f *fakePTYSession) Start(cmd CommandSpec) (int, error) {
	if f.startErr != nil {
		return 0, f.startErr
	}
	return f.pid, nil
}
func (f *fakePTYSession) Write(data []byte) error {
	copied := append([]byte(nil), data...)
	f.writes = append(f.writes, copied)
	return nil
}
func (f *fakePTYSession) Interrupt() error            { f.interrupted = true; return nil }
func (f *fakePTYSession) Kill() error                 { f.killed = true; return nil }
func (f *fakePTYSession) Resize(cols, rows int) error { return nil }
func (f *fakePTYSession) Close() error                { return nil }
func (f *fakePTYSession) Output() <-chan []byte       { return f.outputCh }
func (f *fakePTYSession) Exit() <-chan PTYExit        { return f.exitCh }

type fakeExecutionStrategy struct {
	handle   ExecutionHandle
	startErr error
}

func (f *fakeExecutionStrategy) Start(cmd CommandSpec) (ExecutionHandle, error) {
	if f.startErr != nil {
		return nil, f.startErr
	}
	return f.handle, nil
}

type fakeExecutionHandle struct {
	pid            int
	outputCh       chan []byte
	exitCh         chan PTYExit
	writes         [][]byte
	interruptCalls int
	killCalls      int
	closeOnce      sync.Once
}

func newFakeExecutionHandle(pid int) *fakeExecutionHandle {
	return &fakeExecutionHandle{
		pid:      pid,
		outputCh: make(chan []byte, 8),
		exitCh:   make(chan PTYExit, 1),
	}
}

func (f *fakeExecutionHandle) PID() int { return f.pid }
func (f *fakeExecutionHandle) Write(data []byte) error {
	copied := append([]byte(nil), data...)
	f.writes = append(f.writes, copied)
	return nil
}
func (f *fakeExecutionHandle) Interrupt() error      { f.interruptCalls++; return nil }
func (f *fakeExecutionHandle) Kill() error           { f.killCalls++; f.close(); return nil }
func (f *fakeExecutionHandle) Output() <-chan []byte { return f.outputCh }
func (f *fakeExecutionHandle) Exit() <-chan PTYExit  { return f.exitCh }
func (f *fakeExecutionHandle) Close() error          { f.close(); return nil }
func (f *fakeExecutionHandle) close() {
	f.closeOnce.Do(func() {
		close(f.outputCh)
		close(f.exitCh)
	})
}

type fakeWorkspacePreparer struct {
	workspace    *PreparedWorkspace
	prepareErr   error
	prepareCalls int
	lastSpec     LaunchSpec
}

func (f *fakeWorkspacePreparer) Prepare(sessionID string, spec LaunchSpec) (*PreparedWorkspace, error) {
	f.prepareCalls++
	f.lastSpec = spec
	if f.prepareErr != nil {
		return nil, f.prepareErr
	}
	if f.workspace == nil {
		return &PreparedWorkspace{
			ProjectPath: spec.ProjectPath,
			RootPath:    spec.ProjectPath,
			Mode:        WorkspaceModeDirect,
		}, nil
	}
	return f.workspace, nil
}

type stubPreviewBuffer struct {
	delta *SessionPreviewDelta
}

func (s *stubPreviewBuffer) Append(sessionID string, lines []string) *SessionPreviewDelta {
	if s.delta == nil {
		return nil
	}
	clone := *s.delta
	clone.SessionID = sessionID
	return &clone
}

type stubEventExtractor struct {
	events []ImportantEvent
}

func (s *stubEventExtractor) Consume(session *RemoteSession, lines []string) []ImportantEvent {
	out := make([]ImportantEvent, len(s.events))
	copy(out, s.events)
	for i := range out {
		out[i].SessionID = session.ID
	}
	return out
}

type stubSummaryReducer struct {
	summary SessionSummary
}

func (s *stubSummaryReducer) Apply(current SessionSummary, events []ImportantEvent, lines []string) SessionSummary {
	out := s.summary
	out.SessionID = current.SessionID
	return out
}

func waitForCondition(t *testing.T, timeout time.Duration, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !check() {
		t.Fatal("condition not met before timeout")
	}
}

func TestRemoteSessionManagerInterruptCancelsBackgroundAISession(t *testing.T) {
	manager := NewRemoteSessionManager(&App{})
	loopCtx := NewBackgroundLoopContext("bg-1", SlotKindScheduled, "ai task", 4, nil, nil)
	session := manager.CreateAIBackgroundSession("AI task", `D:\workprj\demo`, loopCtx)
	if session == nil {
		t.Fatal("expected background AI session")
	}
	if err := manager.Interrupt(session.ID); err != nil {
		t.Fatalf("Interrupt() error = %v", err)
	}
	select {
	case <-loopCtx.CancelC:
	default:
		t.Fatal("expected loop context to be cancelled")
	}
}

func TestRemoteSessionManagerCreateAIBackgroundSessionStoresMetadata(t *testing.T) {
	manager := NewRemoteSessionManager(&App{})
	loopCtx := NewLoopContext("bg-2", 4, nil)
	loopCtx.JobID = "job-1"
	loopCtx.RunID = "run-1"
	session := manager.CreateAIBackgroundSession("Summarize repo", `D:\workprj\demo`, loopCtx)
	if session == nil {
		t.Fatal("expected session")
	}
	if session.LaunchSource != RemoteLaunchSourceAI {
		t.Fatalf("launch source = %q, want %q", session.LaunchSource, RemoteLaunchSourceAI)
	}
	if session.AgentLoop != loopCtx {
		t.Fatal("expected agent loop to be stored on session")
	}
	if session.Summary.Status != string(SessionBusy) {
		t.Fatalf("summary status = %q, want %q", session.Summary.Status, SessionBusy)
	}
	if session.JobID != "job-1" || session.RunID != "run-1" {
		t.Fatalf("trace ids = (%q, %q), want (job-1, run-1)", session.JobID, session.RunID)
	}
}
func TestShouldCreatePendingResumeSlotRequiresIncompleteCompletion(t *testing.T) {
	session := &RemoteSession{
		ResumeContext:   &SessionResumeContext{OriginalTask: "resume me"},
		CompletionLevel: CompletionCompleted,
	}
	if shouldCreatePendingResumeSlot(session) {
		t.Fatal("shouldCreatePendingResumeSlot() = true, want false for completed sessions")
	}

	session.CompletionLevel = CompletionIncomplete
	if !shouldCreatePendingResumeSlot(session) {
		t.Fatal("shouldCreatePendingResumeSlot() = false, want true for incomplete sessions")
	}
}

func TestBuildRecoverableSessionPayload(t *testing.T) {
	session := &RemoteSession{
		ID:          "sess-1",
		Tool:        "claude",
		Title:       "Resume Task",
		ProjectPath: "D:/work/project",
		Status:      SessionExited,
		Summary: SessionSummary{
			CurrentTask:     "继续 Daily Paper",
			ProgressSummary: "还差最后一轮整理",
		},
		ResumeContext: &SessionResumeContext{
			ProjectPath:     "D:/work/project",
			Tool:            "claude",
			ExitReason:      "token_limit",
			ResumeSessionID: "resume-123",
			ResumeCount:     2,
			LastProgress:    "还差最后一轮整理",
		},
	}

	payload := buildRecoverableSessionPayload(session)
	if payload == nil {
		t.Fatal("expected payload")
	}
	if payload.SessionID != "sess-1" {
		t.Fatalf("SessionID = %q, want sess-1", payload.SessionID)
	}
	if payload.ResumeSessionID != "resume-123" {
		t.Fatalf("ResumeSessionID = %q, want resume-123", payload.ResumeSessionID)
	}
	if payload.Tool != "claude" {
		t.Fatalf("Tool = %q, want claude", payload.Tool)
	}
	if len(payload.Actions) == 0 || payload.Actions[0].Command != "__resume_session__ sess-1" {
		t.Fatalf("Actions = %#v, want resume-session action", payload.Actions)
	}

	zhPayload := buildRecoverableSessionPayloadWithLang(session, "zh-Hans")
	if zhPayload == nil || len(zhPayload.Actions) != 2 {
		t.Fatalf("zhPayload actions = %#v, want two localized actions", zhPayload)
	}
	if zhPayload.Actions[0].Label != "恢复会话" || zhPayload.Actions[1].Label != "忽略会话" {
		t.Fatalf("zhPayload actions not localized: %#v", zhPayload.Actions)
	}
}

func TestBuildSessionInitEvent(t *testing.T) {
	session := &RemoteSession{
		ID:          "sess-1",
		Tool:        "claude",
		ProjectPath: `D:\workprj\demo`,
	}

	event := buildSessionInitEvent(session)
	if event.Type != "session.init" {
		t.Fatalf("event.Type = %q, want %q", event.Type, "session.init")
	}
	if event.Count != 1 {
		t.Fatalf("event.Count = %d, want 1", event.Count)
	}
	if event.Title != "Session started" {
		t.Fatalf("event.Title = %q, want %q", event.Title, "Session started")
	}
	if event.SessionID != session.ID {
		t.Fatalf("event.SessionID = %q, want %q", event.SessionID, session.ID)
	}
}

func TestBuildSessionFailedEvent(t *testing.T) {
	session := &RemoteSession{ID: "sess-1"}

	event := buildSessionFailedEvent(session, fmt.Errorf("launch failed"))
	if event.Type != "session.failed" {
		t.Fatalf("event.Type = %q, want %q", event.Type, "session.failed")
	}
	if event.Summary != "launch failed" {
		t.Fatalf("event.Summary = %q, want %q", event.Summary, "launch failed")
	}
	if event.Count != 1 {
		t.Fatalf("event.Count = %d, want 1", event.Count)
	}
}

func TestBuildSessionClosedEventWithError(t *testing.T) {
	session := &RemoteSession{ID: "sess-1"}

	event := buildSessionClosedEvent(session, PTYExit{Err: fmt.Errorf("pty disconnected")})
	if event.Type != "session.closed" {
		t.Fatalf("event.Type = %q, want %q", event.Type, "session.closed")
	}
	if event.Severity != "error" {
		t.Fatalf("event.Severity = %q, want %q", event.Severity, "error")
	}
	if event.Title != "Session crashed" {
		t.Fatalf("event.Title = %q, want %q", event.Title, "Session crashed")
	}
	if event.Count != 1 {
		t.Fatalf("event.Count = %d, want 1", event.Count)
	}
}

func TestOutputPipelineDedupesRepeatedEvents(t *testing.T) {
	pipeline := NewOutputPipeline()
	events := []ImportantEvent{
		{Type: "command.started", Command: "go test ./...", Summary: "Running go test ./..."},
		{Type: "command.started", Command: "go test ./...", Summary: "Running go test ./..."},
		{Type: "file.change", RelatedFile: "main.go", Summary: "Modified main.go"},
		{Type: "file.change", RelatedFile: "main.go", Summary: "Modified main.go"},
	}

	filtered := pipeline.filterDuplicateEvents(events)
	if len(filtered) != 2 {
		t.Fatalf("filtered event count = %d, want 2", len(filtered))
	}
	if filtered[0].Type != "command.started" {
		t.Fatalf("filtered[0].Type = %q, want %q", filtered[0].Type, "command.started")
	}
	if filtered[1].Type != "file.change" {
		t.Fatalf("filtered[1].Type = %q, want %q", filtered[1].Type, "file.change")
	}
}

func TestOutputPipelineCoalescesFileChangeEvents(t *testing.T) {
	pipeline := NewOutputPipeline()
	events := []ImportantEvent{
		{Type: "file.change", RelatedFile: "a.go", Summary: "Modified a.go"},
		{Type: "file.change", RelatedFile: "b.go", Summary: "Modified b.go"},
		{Type: "file.change", RelatedFile: "c.go", Summary: "Modified c.go"},
		{Type: "command.started", Command: "go test ./...", Summary: "Running go test ./..."},
	}

	merged := pipeline.coalesceEvents(events)
	if len(merged) != 2 {
		t.Fatalf("merged event count = %d, want 2", len(merged))
	}
	if merged[0].Type != "file.change" {
		t.Fatalf("merged[0].Type = %q, want %q", merged[0].Type, "file.change")
	}
	if merged[0].Title != "Changed 3 files" {
		t.Fatalf("merged[0].Title = %q, want %q", merged[0].Title, "Changed 3 files")
	}
	if !merged[0].Grouped || merged[0].Count != 3 {
		t.Fatalf("merged[0] grouped/count = %v/%d, want true/3", merged[0].Grouped, merged[0].Count)
	}
	if merged[1].Type != "command.started" {
		t.Fatalf("merged[1].Type = %q, want %q", merged[1].Type, "command.started")
	}
}

func TestOutputPipelineCoalescesFileReadEvents(t *testing.T) {
	pipeline := NewOutputPipeline()
	events := []ImportantEvent{
		{Type: "file.read", RelatedFile: "a.go", Summary: "Read a.go"},
		{Type: "file.read", RelatedFile: "b.go", Summary: "Read b.go"},
	}

	merged := pipeline.coalesceEvents(events)
	if len(merged) != 1 {
		t.Fatalf("merged event count = %d, want 1", len(merged))
	}
	if merged[0].Title != "Inspected 2 files" {
		t.Fatalf("merged[0].Title = %q, want %q", merged[0].Title, "Inspected 2 files")
	}
	if !merged[0].Grouped || merged[0].Count != 2 {
		t.Fatalf("merged[0] grouped/count = %v/%d, want true/2", merged[0].Grouped, merged[0].Count)
	}
}

func TestOutputPipelineCoalescesFileChangesAcrossChunks(t *testing.T) {
	pipeline := NewOutputPipeline()
	session := &RemoteSession{ID: "session-1"}

	first := pipeline.coalesceAcrossBursts(session, []ImportantEvent{
		{Type: "file.change", RelatedFile: "a.go", Summary: "Modified a.go"},
	})
	second := pipeline.coalesceAcrossBursts(session, []ImportantEvent{
		{Type: "file.change", RelatedFile: "b.go", Summary: "Modified b.go"},
	})

	if len(first) != 1 {
		t.Fatalf("first event count = %d, want 1", len(first))
	}
	if len(second) != 1 {
		t.Fatalf("second event count = %d, want 1", len(second))
	}
	if second[0].Title != "Changed 2 files" {
		t.Fatalf("second[0].Title = %q, want %q", second[0].Title, "Changed 2 files")
	}
	if !second[0].Grouped || second[0].Count != 2 {
		t.Fatalf("second[0] grouped/count = %v/%d, want true/2", second[0].Grouped, second[0].Count)
	}
}

func TestOutputPipelineSuppressesDuplicateBurstFiles(t *testing.T) {
	pipeline := NewOutputPipeline()
	session := &RemoteSession{ID: "session-1"}

	first := pipeline.coalesceAcrossBursts(session, []ImportantEvent{
		{Type: "file.read", RelatedFile: "a.go", Summary: "Read a.go"},
	})
	second := pipeline.coalesceAcrossBursts(session, []ImportantEvent{
		{Type: "file.read", RelatedFile: "a.go", Summary: "Read a.go"},
	})

	if len(first) != 1 {
		t.Fatalf("first event count = %d, want 1", len(first))
	}
	if len(second) != 0 {
		t.Fatalf("second event count = %d, want 0", len(second))
	}
}

func TestOutputPipelineSuppressesDuplicateCommandsAcrossChunks(t *testing.T) {
	pipeline := NewOutputPipeline()
	session := &RemoteSession{ID: "session-1"}

	first := pipeline.coalesceAcrossBursts(session, []ImportantEvent{
		{Type: "command.started", Command: "go test ./...", Summary: "Running go test ./..."},
	})
	second := pipeline.coalesceAcrossBursts(session, []ImportantEvent{
		{Type: "command.started", Command: "go test ./...", Summary: "Running go test ./..."},
	})
	third := pipeline.coalesceAcrossBursts(session, []ImportantEvent{
		{Type: "command.started", Command: "go build ./...", Summary: "Running go build ./..."},
	})

	if len(first) != 1 {
		t.Fatalf("first event count = %d, want 1", len(first))
	}
	if len(second) != 0 {
		t.Fatalf("second event count = %d, want 0", len(second))
	}
	if len(third) != 1 {
		t.Fatalf("third event count = %d, want 1", len(third))
	}
	if third[0].Command != "go build ./..." {
		t.Fatalf("third[0].Command = %q, want %q", third[0].Command, "go build ./...")
	}
}

func TestAppendRecentEventsKeepsLatestItems(t *testing.T) {
	events := []ImportantEvent{
		{Type: "session.init", Summary: "Session started"},
		{Type: "file.read", Summary: "Read a.go"},
	}

	for i := 0; i < 5; i++ {
		events = appendRecentEvents(events, ImportantEvent{
			Type:    "command.started",
			Summary: fmt.Sprintf("Run %d", i),
		}, 5)
	}

	if len(events) != 5 {
		t.Fatalf("event count = %d, want 5", len(events))
	}
	if events[0].Summary != "Run 0" {
		t.Fatalf("events[0].Summary = %q, want %q", events[0].Summary, "Run 0")
	}
	if events[4].Summary != "Run 4" {
		t.Fatalf("events[4].Summary = %q, want %q", events[4].Summary, "Run 4")
	}
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func TestCreateUserSessionRefusesExternalProgrammingTools(t *testing.T) {
	manager := NewRemoteSessionManager(&App{})
	session, err := manager.CreateUserSession(LaunchSpec{Tool: "claude", ProjectPath: t.TempDir()})
	if session != nil || err == nil || !strings.Contains(err.Error(), "external programming tools are disabled") {
		t.Fatalf("session=%v err=%v", session, err)
	}
}
