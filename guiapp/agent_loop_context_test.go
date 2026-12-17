package guiapp

import (
	"context"
	"math/rand"
	"sync"
	"testing"
	"testing/quick"
	"time"
)

// ---------------------------------------------------------------------------
// Property 1: Loop Context 隔离
// Modifying one LoopContext's MaxIterations/Iteration does NOT affect others.
// ---------------------------------------------------------------------------

func TestProperty1_LoopContextIsolation(t *testing.T) {
	f := func(n uint8, maxA, maxB uint16, iterA, iterB uint16) bool {
		count := int(n)%5 + 2 // 2..6 contexts
		contexts := make([]*LoopContext, count)
		for i := range contexts {
			contexts[i] = NewLoopContext(
				"ctx-"+string(rune('A'+i)),
				int(maxA)+1,
				nil,
			)
			contexts[i].SetIteration(int(iterA))
		}

		// Mutate only the first context
		contexts[0].SetMaxIterations(int(maxB) + 100)
		contexts[0].SetIteration(int(iterB) + 100)

		// All other contexts must be unchanged
		for i := 1; i < count; i++ {
			if contexts[i].MaxIterations() != int(maxA)+1 {
				return false
			}
			if contexts[i].Iteration() != int(iterA) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 200}); err != nil {
		t.Error(err)
	}
}

// ---------------------------------------------------------------------------
// Property 3: Continue Signal 正确传递
// Sending N additional rounds via ContinueC increases MaxIterations by N.
// ---------------------------------------------------------------------------

func TestProperty3_ContinueSignal(t *testing.T) {
	f := func(initial uint16, additional uint16) bool {
		initMax := int(initial)%100 + 10
		addRounds := int(additional)%50 + 1

		statusC := make(chan StatusEvent, 32)
		ctx := NewBackgroundLoopContext("bg-test", SlotKindCoding, "test", initMax, nil, statusC)

		// Simulate background loop receiving continue signal
		go func() {
			ctx.ContinueC <- addRounds
		}()

		received := <-ctx.ContinueC
		ctx.AddMaxIterations(received)

		return ctx.MaxIterations() == initMax+addRounds
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 200}); err != nil {
		t.Error(err)
	}
}

// ---------------------------------------------------------------------------
// Property 4: Graceful Shutdown on Channel Close
// Closing ContinueC does not panic and the loop can detect it.
// ---------------------------------------------------------------------------

func TestProperty4_GracefulShutdownOnClose(t *testing.T) {
	f := func(seed uint8) bool {
		statusC := make(chan StatusEvent, 32)
		ctx := NewBackgroundLoopContext("bg-close", SlotKindScheduled, "test", 20, nil, statusC)

		// Close ContinueC to signal "user declined"
		close(ctx.ContinueC)

		// Reading from closed channel should return zero value immediately
		val, ok := <-ctx.ContinueC
		if ok {
			return false // should be closed
		}
		if val != 0 {
			return false
		}

		// Should be able to set state without panic
		ctx.SetState("stopped")
		return ctx.State() == "stopped"
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 200}); err != nil {
		t.Error(err)
	}
}

// ---------------------------------------------------------------------------
// Property 5: Timeout Expiry
// If no Continue_Signal within timeout, the loop can detect it via select.
// ---------------------------------------------------------------------------

func TestProperty5_TimeoutExpiry(t *testing.T) {
	f := func(seed uint8) bool {
		statusC := make(chan StatusEvent, 32)
		ctx := NewBackgroundLoopContext("bg-timeout", SlotKindAuto, "test", 20, nil, statusC)

		timeout := 50 * time.Millisecond
		timedOut := false

		select {
		case _, ok := <-ctx.ContinueC:
			if !ok {
				// channel closed — also acceptable
				return true
			}
			// received a signal — not a timeout
			return false
		case <-time.After(timeout):
			timedOut = true
		}

		return timedOut
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 100}); err != nil {
		t.Error(err)
	}
}

// ---------------------------------------------------------------------------
// Concurrent access safety for LoopContext fields
// ---------------------------------------------------------------------------

func TestLoopContext_ConcurrentAccess(t *testing.T) {
	ctx := NewLoopContext("concurrent", 100, nil)
	var wg sync.WaitGroup

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			// math/rand.Rand is not safe for concurrent use. Keep a deterministic
			// generator per worker so this test exercises LoopContext, not rand.
			rng := rand.New(rand.NewSource(int64(42 + id)))
			for j := 0; j < 100; j++ {
				ctx.SetMaxIterations(rng.Intn(200))
				_ = ctx.MaxIterations()
				ctx.IncrementIteration()
				_ = ctx.Iteration()
				ctx.SetState("running")
				_ = ctx.State()
			}
		}(i)
	}
	wg.Wait()
	// No race detector failures = pass
}

func TestLoopContext_Cancel(t *testing.T) {
	ctx := NewLoopContext("cancel-test", 10, nil)
	if ctx.IsCancelled() {
		t.Fatal("should not be cancelled initially")
	}
	ctx.Cancel()
	if !ctx.IsCancelled() {
		t.Fatal("should be cancelled after Cancel()")
	}
	// Double cancel should not panic
	ctx.Cancel()
}

func TestLoopContextNilReceiverIsCancelledDoesNotPanic(t *testing.T) {
	var ctx *LoopContext
	if ctx.IsCancelled() {
		t.Fatal("nil loop context is not cancelled")
	}
}

func TestLoopContextNilReceiverContextDoesNotPanic(t *testing.T) {
	var ctx *LoopContext
	requestCtx, cancel := ctx.Context()
	defer cancel()
	if requestCtx.Err() != nil {
		t.Fatalf("fresh nil-receiver context should be usable: %v", requestCtx.Err())
	}
	cancel()
	<-requestCtx.Done()
}

func TestLoopContextAcceptSupplementDoesNotInterruptOperation(t *testing.T) {
	ctx := NewLoopContext("supplement-test", 10, nil)
	opCtx, end, revision := ctx.BeginReplannableOperation(context.Background())
	defer end()

	enqueued := false
	suppRev, accepted := ctx.TryAcceptSupplement(func() { enqueued = true })
	if !accepted || suppRev != 1 {
		t.Fatalf("TryAcceptSupplement = (%d, %v), want (1, true)", suppRev, accepted)
	}
	if !enqueued {
		t.Fatal("supplement enqueue did not run")
	}
	if ctx.IsCancelled() {
		t.Fatal("additive supplement must not cancel the loop")
	}
	if ctx.ReplanRequestedSince(revision) {
		t.Fatal("additive supplement must not request an interruptive replan")
	}
	select {
	case <-opCtx.Done():
		t.Fatal("additive supplement must not cancel the in-flight operation")
	default:
	}
	if ctx.ReplanRevision() != 0 || ctx.SupplementRevision() != 1 || ctx.SteerRevision() != 1 {
		t.Fatalf("revisions = replan %d supplement %d steer %d, want 0/1/1",
			ctx.ReplanRevision(), ctx.SupplementRevision(), ctx.SteerRevision())
	}
	if ctx.TrySealReplans(revision) {
		t.Fatal("final response sealed before the supplement was incorporated")
	}
	if !ctx.TrySealReplans(ctx.SteerRevision()) {
		t.Fatal("final response did not seal after the supplement revision was consumed")
	}
	called := false
	if _, ok := ctx.TryAcceptSupplement(func() { called = true }); ok || called {
		t.Fatal("sealed loop accepted a late supplement")
	}
	if _, ok := ctx.TryAcceptSupplement(nil); ok {
		t.Fatal("sealed loop accepted a late supplement without enqueue")
	}
}

func TestLoopContextRejectsSteeringAfterLoopDone(t *testing.T) {
	ctx := NewLoopContext("done-test", 10, nil)
	if !ctx.AcceptingReplans() {
		t.Fatal("fresh loop should accept replans")
	}
	close(ctx.DoneC)
	if ctx.AcceptingReplans() {
		t.Fatal("finished loop still reports accepting replans")
	}
	called := false
	if rev, ok := ctx.TryAcceptSupplement(func() { called = true }); ok || called || rev != 0 {
		t.Fatalf("finished loop accepted supplement: rev=%d ok=%v enqueued=%v", rev, ok, called)
	}
	if rev, ok := ctx.TryRequestReplan(func() { called = true }); ok || called || rev != 0 {
		t.Fatalf("finished loop accepted replan: rev=%d ok=%v enqueued=%v", rev, ok, called)
	}
	if ctx.ReplanRevision() != 0 || ctx.SupplementRevision() != 0 || ctx.SteerRevision() != 0 {
		t.Fatalf("finished loop advanced revisions: replan %d supplement %d steer %d",
			ctx.ReplanRevision(), ctx.SupplementRevision(), ctx.SteerRevision())
	}
	if _, ok := ctx.TryAcceptSupplement(nil); ok {
		t.Fatal("finished loop accepted supplement without enqueue")
	}
}

func TestLoopContextRequestReplanCancelsOperationWithoutCancellingLoop(t *testing.T) {
	ctx := NewLoopContext("replan-test", 10, nil)
	opCtx, end, revision := ctx.BeginReplannableOperation(context.Background())
	defer end()

	if ctx.ReplanRequestedSince(revision) {
		t.Fatal("replan should not be requested before RequestReplan")
	}
	ctx.RequestReplan()
	if ctx.IsCancelled() {
		t.Fatal("RequestReplan should not cancel the whole loop")
	}
	if !ctx.ReplanRequestedSince(revision) {
		t.Fatal("RequestReplan should advance replan revision")
	}
	select {
	case <-opCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("RequestReplan did not cancel active operation")
	}
}

func TestLoopContextCancelCancelsOperationWithoutAdvancingReplan(t *testing.T) {
	ctx := NewLoopContext("cancel-op-test", 10, nil)
	opCtx, end, revision := ctx.BeginReplannableOperation(context.Background())
	defer end()

	ctx.Cancel()
	if !ctx.IsCancelled() {
		t.Fatal("Cancel should cancel the loop")
	}
	if ctx.ReplanRequestedSince(revision) {
		t.Fatal("Cancel should not advance replan revision")
	}
	select {
	case <-opCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("Cancel did not cancel active operation")
	}
}

func TestLoopContextReplacementCancelsOnlyPriorSemanticTurnWork(t *testing.T) {
	ctx := NewLoopContext("replacement-op-test", 10, nil)
	oldCtx, oldCancel := context.WithCancel(context.Background())
	removeOld, current := ctx.RegisterSemanticTurnReplacementCancel(ctx.SemanticTurnGeneration(), oldCancel)
	if !current {
		t.Fatal("current turn registration rejected")
	}
	defer removeOld()

	ctx.ReplaceSemanticTurn()
	select {
	case <-oldCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("replacement did not cancel prior semantic turn work")
	}
	if ctx.IsCancelled() {
		t.Fatal("replacement must not terminally cancel reusable loop")
	}

	newCtx, newCancel := context.WithCancel(context.Background())
	removeNew, current := ctx.RegisterSemanticTurnReplacementCancel(ctx.SemanticTurnGeneration(), newCancel)
	if !current {
		t.Fatal("replacement generation rejected new work")
	}
	defer removeNew()
	select {
	case <-newCtx.Done():
		t.Fatal("replacement cancelled new generation work")
	default:
	}
}

func TestLoopContextSemanticTurnContextComposesReplacementAndLoopCancellation(t *testing.T) {
	ctx := NewLoopContext("semantic-turn-context", 10, nil)
	turnCtx, cleanup, current := ctx.SemanticTurnContext(ctx.SemanticTurnGeneration())
	if !current {
		t.Fatal("initial semantic turn context rejected")
	}
	defer cleanup()
	ctx.ReplaceSemanticTurn()
	select {
	case <-turnCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("replacement did not cancel SemanticTurnContext")
	}
	if ctx.IsCancelled() {
		t.Fatal("replacement must not close terminal loop cancellation")
	}

	freshCtx, freshCleanup, current := ctx.SemanticTurnContext(ctx.SemanticTurnGeneration())
	if !current {
		t.Fatal("fresh replacement generation rejected")
	}
	defer freshCleanup()
	ctx.Cancel()
	select {
	case <-freshCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("terminal loop cancellation did not cancel SemanticTurnContext")
	}
}

func TestNewBackgroundLoopContext_Defaults(t *testing.T) {
	statusC := make(chan StatusEvent, 32)
	ctx := NewBackgroundLoopContext("bg-1", SlotKindCoding, "write snake game", 30, nil, statusC)

	if ctx.Kind != LoopKindBackground {
		t.Errorf("expected LoopKindBackground, got %d", ctx.Kind)
	}
	if ctx.SlotKind != SlotKindCoding {
		t.Errorf("expected SlotKindCoding, got %d", ctx.SlotKind)
	}
	if ctx.MaxIterations() != 30 {
		t.Errorf("expected 30, got %d", ctx.MaxIterations())
	}
	if ctx.State() != "running" {
		t.Errorf("expected running, got %s", ctx.State())
	}
	if ctx.Description != "write snake game" {
		t.Errorf("expected description, got %s", ctx.Description)
	}
}

func TestSlotKind_String(t *testing.T) {
	tests := []struct {
		kind SlotKind
		want string
	}{
		{SlotKindCoding, "coding"},
		{SlotKindScheduled, "scheduled"},
		{SlotKindAuto, "auto"},
		{SlotKind(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.kind.String(); got != tt.want {
			t.Errorf("SlotKind(%d).String() = %q, want %q", tt.kind, got, tt.want)
		}
	}
}

func TestLoopContextCodingKnowledgeRecallTracksSemanticTurn(t *testing.T) {
	loop := NewLoopContext("knowledge-recall-test", 1, nil)
	generation := loop.SemanticTurnGeneration()
	loop.noteCodingKnowledgeRecallIDs(generation, []string{"a", "b", "a"})
	got := loop.snapshotCodingKnowledgeRecallIDs()
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("snapshot = %v, want [a b]", got)
	}

	// A late result from the replaced turn must be dropped, not appended to
	// the new turn.
	loop.ReplaceSemanticTurn()
	loop.noteCodingKnowledgeRecallIDs(generation, []string{"stale"})
	if got := loop.snapshotCodingKnowledgeRecallIDs(); len(got) != 0 {
		t.Fatalf("snapshot after stale note = %v, want empty", got)
	}

	loop.noteCodingKnowledgeRecallIDs(loop.SemanticTurnGeneration(), []string{"c"})
	// A delegation that started in the replaced turn must not consume the new
	// turn's evidence.
	if got := loop.takeCodingKnowledgeRecallIDsForGeneration(generation); len(got) != 0 {
		t.Fatalf("stale-generation take = %v, want empty", got)
	}
	if got := loop.snapshotCodingKnowledgeRecallIDs(); len(got) != 1 || got[0] != "c" {
		t.Fatalf("new-turn snapshot = %v, want [c]", got)
	}
	taken := loop.takeCodingKnowledgeRecallIDs()
	if len(taken) != 1 || taken[0] != "c" {
		t.Fatalf("take = %v, want [c]", taken)
	}
	if got := loop.snapshotCodingKnowledgeRecallIDs(); len(got) != 0 {
		t.Fatalf("snapshot after take = %v, want empty", got)
	}
}

func TestCodingKnowledgeRecallContextRoundTrip(t *testing.T) {
	loop := NewLoopContext("knowledge-recall-context", 1, nil)
	ctx := withCodingKnowledgeRecallContext(context.Background(), loop)
	if got := codingKnowledgeRecallLoopContext(ctx); got != loop {
		t.Fatalf("context loop = %p, want %p", got, loop)
	}
	if got := codingKnowledgeRecallGeneration(ctx); got != loop.SemanticTurnGeneration() {
		t.Fatalf("context generation = %d, want %d", got, loop.SemanticTurnGeneration())
	}
	if got := codingKnowledgeRecallLoopContext(context.Background()); got != nil {
		t.Fatalf("background context loop = %p, want nil", got)
	}
}
