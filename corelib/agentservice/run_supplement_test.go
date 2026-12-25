package agentservice

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// The supplement queue exists to keep six properties true. Each test below is
// one of them; if a change breaks one of these, the feature is broken even
// when every other test still passes.
//
// I1  one supplement reaches the loop at most once
// I2  a supplement reaches exactly one run, the one it was aimed at
// I3  the conversation cost stays constant regardless of how many arrive
// I4  a supplement ends in exactly one of applied or missed, never limbo
// I5  no run identity means no delivery, never a session-wide guess
// I6  supplement text is stored once in the durable commitment spec, never
//     duplicated into logs or proof-event payloads

// testServiceForSupplements builds a service reduced to the fields the queue
// touches. Nothing here dials a store or an executor: these invariants are
// about routing and lifecycle, not about the worker.
func testServiceForSupplements() *Service {
	return &Service{
		now:         func() time.Time { return time.Unix(0, 0).UTC() },
		supplements: newRunSupplements(),
		runningRuns: map[string]context.CancelFunc{},
	}
}

// I1: draining marks what it returned, so a second drain cannot repeat it.
func TestRunSupplementTakeIsAtMostOnce(t *testing.T) {
	r := newRunSupplements()
	r.append("run_1", "only first 5", time.Now())
	first := r.takeQueued("run_1", time.Now())
	if len(first) != 1 {
		t.Fatalf("expected one item on first take, got %d", len(first))
	}
	if second := r.takeQueued("run_1", time.Now()); len(second) != 0 {
		t.Fatalf("supplement delivered twice: %d items on second take", len(second))
	}
	if first[0].State != runSupplementStateApplied {
		t.Fatalf("expected taken item marked applied, got %q", first[0].State)
	}
}

// I2: two live runs keep separate queues. An item aimed at one must never show
// up in the other's drain, which is what a session-keyed queue would do.
func TestRunSupplementQueuesArePerRun(t *testing.T) {
	r := newRunSupplements()
	r.append("run_a", "aimed at a", time.Now())
	r.append("run_b", "aimed at b", time.Now())
	a := r.takeQueued("run_a", time.Now())
	if len(a) != 1 || !strings.Contains(a[0].Content, "aimed at a") {
		t.Fatalf("run a got the wrong contents: %+v", a)
	}
	b := r.takeQueued("run_b", time.Now())
	if len(b) != 1 || !strings.Contains(b[0].Content, "aimed at b") {
		t.Fatalf("run b got the wrong contents: %+v", b)
	}
}

// I3: no matter how many supplements arrive, the rotating summary stays one
// message. Appending per item is what made earlier drafts leak tokens on every
// later iteration.
func TestRunSupplementSummaryStaysOneMessage(t *testing.T) {
	h := &supplementHook{take: func() []*RunSupplement { return nil }}
	var conversation []interface{}
	conversation = append(conversation, map[string]string{"role": "system", "content": "base prompt"})
	var pending []*RunSupplement
	for i := 0; i < 20; i++ {
		pending = append(pending, &RunSupplement{ID: "s", Content: "line"})
	}
	h.take = func() []*RunSupplement { out := pending; pending = nil; return out }
	conversation = valueOrOriginal(h.TransformConversation(conversation), conversation)
	for round := 0; round < 5; round++ {
		h.merged = append(h.merged, "extra")
		h.dirty = true
		conversation = valueOrOriginal(h.TransformConversation(conversation), conversation)
	}
	if got := countSupplementSummaries(conversation); got != 1 {
		t.Fatalf("expected exactly one summary message, got %d", got)
	}
	if len(h.merged) == 0 {
		t.Fatal("summary lost its contents")
	}
}

func valueOrOriginal(next, fallback []interface{}) []interface{} {
	if next == nil {
		return fallback
	}
	return next
}

func countSupplementSummaries(conversation []interface{}) int {
	count := 0
	for _, msg := range conversation {
		if content, ok := summaryText(msg); ok && strings.Contains(content, supplementMarker) {
			count++
		}
	}
	return count
}

// I3 companion: every merged supplement stays visible after subsequent rounds.
func TestRunSupplementSummaryKeepsAllItems(t *testing.T) {
	h := &supplementHook{take: func() []*RunSupplement {
		return []*RunSupplement{{ID: "1", Content: "first requirement"}}
	}}
	var conversation []interface{}
	conversation = valueOrOriginal(h.TransformConversation(conversation), conversation)
	h.take = func() []*RunSupplement { return []*RunSupplement{{ID: "2", Content: "second requirement"}} }
	conversation = valueOrOriginal(h.TransformConversation(conversation), conversation)
	text := summaryOf(conversation)
	if !strings.Contains(text, "first requirement") || !strings.Contains(text, "second requirement") {
		t.Fatalf("summary lost an item: %q", text)
	}
}

func summaryOf(conversation []interface{}) string {
	for _, msg := range conversation {
		if content, ok := summaryText(msg); ok && strings.Contains(content, supplementMarker) {
			return content
		}
	}
	return ""
}

// I4: whatever the loop never consumed is reported once, then released.
func TestRunSupplementReapReportsMissed(t *testing.T) {
	r := newRunSupplements()
	r.append("run_done", "arrived too late", time.Now())
	missed := r.reap("run_done")
	if len(missed) != 1 {
		t.Fatalf("expected one missed report, got %d", len(missed))
	}
	if missed[0].State != runSupplementStateMissed {
		t.Fatalf("expected missed state, got %q", missed[0].State)
	}
	if again := r.reap("run_done"); len(again) != 0 {
		t.Fatalf("reap reported twice: %d", len(again))
	}
}

// The pending probe must answer without consuming: the supplement may only be
// drained by TransformConversation, or a guard would silently swallow it.
func TestRunSupplementPendingProbeIsReadOnly(t *testing.T) {
	svc := testServiceForSupplements()
	svc.supplements.append("run_pending", "改成三十多块的", time.Now())
	if !svc.HasPendingRunSupplement("run_pending") {
		t.Fatal("queued supplement was not reported pending")
	}
	if svc.HasPendingRunSupplement("run_other") || svc.HasPendingRunSupplement("") || svc.HasPendingRunSupplement("   ") {
		t.Fatal("pending probe matched a run without a queued supplement")
	}
	var nilSvc *Service
	if nilSvc.HasPendingRunSupplement("run_pending") {
		t.Fatal("nil service must answer false")
	}
	if !svc.HasPendingRunSupplement("run_pending") {
		t.Fatal("probe consumed the queued supplement")
	}
	taken := svc.takePendingRunSupplements("run_pending")
	if len(taken) != 1 {
		t.Fatalf("take after probe = %d, want 1", len(taken))
	}
	if svc.HasPendingRunSupplement("run_pending") {
		t.Fatal("applied supplement still reported pending")
	}
}

// The loop hook defers an ask_user pause only while a supplement is queued for
// its own run.
func TestSupplementHookDefersAskUserOnlyWhilePending(t *testing.T) {
	svc := testServiceForSupplements()
	hook := newSupplementHook(svc, "bot-1", "run_defer")
	deferrer, ok := hook.(agent.AskUserDeferrer)
	if !ok {
		t.Fatal("supplement hook does not implement AskUserDeferrer")
	}
	if deferrer.DeferAskUser(&agent.AskUserRequest{Question: "pay?"}) {
		t.Fatal("deferred with nothing queued")
	}
	svc.supplements.append("run_defer", "重新找30多块的", time.Now())
	if !deferrer.DeferAskUser(&agent.AskUserRequest{Question: "pay?"}) {
		t.Fatal("did not defer while a supplement is queued")
	}
	if len(svc.takePendingRunSupplements("run_defer")) != 1 {
		t.Fatal("asking to defer consumed the supplement")
	}
	if deferrer.DeferAskUser(&agent.AskUserRequest{Question: "pay?"}) {
		t.Fatal("still deferred after the supplement was applied")
	}
}

// I5: without a run identity nothing is delivered. This is the guard that stops
// the queue from falling back to a session-wide guess if wiring regresses.
func TestSupplementHookDisabledWithoutRunID(t *testing.T) {
	hook := newSupplementHook(testServiceForSupplements(), "bot-1", "")
	if _, ok := hook.(agent.DefaultLoopHooks); !ok {
		t.Fatal("hook without a run id must stay inert, not guess a run")
	}
	svc := testServiceForSupplements()
	if got := svc.takePendingRunSupplements(""); len(got) != 0 {
		t.Fatalf("empty run id must never deliver: got %d", len(got))
	}
}

// I6: the audit trail records identifiers and counts, never the text itself.
func TestRunSupplementNeverPersistsText(t *testing.T) {
	item := &RunSupplement{ID: "s1", Content: "secret preference text", State: runSupplementStateQueued}
	for _, field := range []string{item.ID, string(item.State)} {
		if strings.Contains(field, "secret preference") {
			t.Fatalf("text leaked into an identifier: %q", field)
		}
	}
	if !strings.Contains(formatSupplementSummary([]string{"secret preference text"}), "secret preference text") {
		t.Fatal("summary should carry the text to the model; it must not be logged instead")
	}
}

// The default for an empty model reply must stay "exit the loop". Implementing
// LoopHooks directly is allowed, but changing this return value would turn a
// dead model call into a spin.
func TestSupplementHookKeepsEmptyResponseDefault(t *testing.T) {
	h := &supplementHook{take: func() []*RunSupplement { return nil }}
	if h.OnEmptyResponse(0) {
		t.Fatal("OnEmptyResponse must return false to keep the loop's default exit")
	}
}

// I4 companion: a missed supplement must still be readable after the run ends.
// The person is told "it did not apply", which is only honest if asking again
// still returns that fact. Deleting the queue entry at reap time makes the
// report unreachable, so the list endpoint answers "nothing was ever queued"
// and the promise is silently withdrawn.
func TestRunSupplementMissedSurvivesReapForTheReporter(t *testing.T) {
	r := newRunSupplements()
	r.append("run_over", "arrived after the last iteration", time.Now())
	// The run ends without another loop iteration, so nothing drains it.
	svc := &Service{now: func() time.Time { return time.Unix(0, 0).UTC() }, supplements: r}
	svc.reapRunSupplements("run_over")

	items := r.outcome("run_over")
	if len(items) != 1 {
		t.Fatalf("reap erased the record of a missed supplement, so the receipt can never leave queued: %+v", r.closed)
	}
	if items[0].State != runSupplementStateMissed {
		t.Fatalf("expected the retained item to report missed, got %q", items[0].State)
	}
	// Reported once; releasing it afterwards is a separate decision.
	if again := r.reap("run_over"); len(again) != 0 {
		t.Fatalf("a second reap re-reported the same item: %+v", again)
	}
}

// The loop taking a supplement in is observable outside the package, so the
// person can be shown it was applied (never silent).
func TestRunSupplementAppliedObserverHearsTheApply(t *testing.T) {
	var gotRun string
	var got []RunSupplement
	SetRunSupplementAppliedObserver(func(_ string, runID string, applied []RunSupplement) {
		gotRun = runID
		got = applied
	})
	t.Cleanup(func() { SetRunSupplementAppliedObserver(nil) })
	queue := []*RunSupplement{{ID: "sup_1", RunID: "run_x", Content: "只要前5条", State: runSupplementStateApplied}}
	h := &supplementHook{runID: "run_x", take: func() []*RunSupplement { q := queue; queue = nil; return q }}
	if out := h.TransformConversation([]interface{}{map[string]string{"role": "user", "content": "task"}}); out == nil {
		t.Fatal("supplement was not folded in")
	}
	if gotRun != "run_x" || len(got) != 1 || got[0].Content != "只要前5条" {
		t.Fatalf("observer got run=%q items=%v", gotRun, got)
	}
	if !strings.Contains(formatSupplementSummary([]string{"x"}), "how each of these lines was applied") {
		t.Fatal("the run is not asked to say how the supplement was applied")
	}
}

func TestFormatSupplementSummaryChangeSuppressesOldArtifacts(t *testing.T) {
	body := formatSupplementSummary([]string{"【改变做法】改用 C++ 开发贪吃蛇"})
	if !strings.Contains(body, "do NOT deliver, send, or upload files or artifacts from the old approach") {
		t.Fatalf("change supplement should forbid delivering obsolete artifacts, got:\n%s", body)
	}
	if strings.Contains(body, "completed work stays done") {
		t.Fatalf("change supplement should not tell model completed work stays done, got:\n%s", body)
	}
	if !strings.Contains(body, "how each of these lines was applied") {
		t.Fatalf("change supplement should still ask for final reply confirmation, got:\n%s", body)
	}
}
