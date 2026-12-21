package guiapp

import (
	"testing"

	v2 "github.com/RapidAI/CodeClaw/corelib/workflow/v2"
)

// A wave that wrote nothing on an implementation task must not buy another
// full wave of the same rotation. The first stalled boundary is converted
// into the one-shot wrap-up wave with a directive; the next stalled boundary
// gets nothing. Regression for the 2026-12-21 incident: five consecutive
// mutation-free waves (1,600+ iterations of git status / rg / read_file
// variants) all passed ExtendIterationBudget because every call succeeded.
func TestCodingSubAgentBudgetRefusesAMutationFreeWave(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 3, Title: "修复可处理的已知问题", Kind: v2.TaskKindImplement},
	}

	extra := cb.ExtendIterationBudget(300, 250)
	if extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("stalled first wave extension = %d, want the wrap-up wave %d", extra, codingSubAgentWrapUpWaveIterations)
	}
	directive := cb.IterationExtensionGuidance()
	if directive == "" {
		t.Fatalf("wrap-up wave must carry a change-or-report directive")
	}
	if cb.IterationExtensionGuidance() != "" {
		t.Fatalf("directive must be one-shot, got a second read")
	}

	if again := cb.ExtendIterationBudget(308, 258); again != 0 {
		t.Fatalf("second stalled extension = %d, want 0", again)
	}
}

// A wave that wrote something keeps the normal refill, and the next boundary
// judges only the work done since that wave.
func TestCodingSubAgentBudgetContinuesAfterAMutatingWave(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 1, Title: "implement", Kind: v2.TaskKindImplement},
	}
	cb.trackFile("src/main.go")

	extra := cb.ExtendIterationBudget(80, 60)
	if extra != codingSubAgentPerTaskMaxIterations {
		t.Fatalf("mutating wave extension = %d, want the normal wave %d", extra, codingSubAgentPerTaskMaxIterations)
	}
	if got := cb.IterationExtensionGuidance(); got != "" {
		t.Fatalf("a mutating wave must not carry the wrap-up directive, got %q", got)
	}

	cb.trackFile("src/other.go")
	if extra := cb.ExtendIterationBudget(160, 140); extra != codingSubAgentPerTaskMaxIterations {
		t.Fatalf("second mutating wave extension = %d, want %d", extra, codingSubAgentPerTaskMaxIterations)
	}
}

// Read-only contracts legitimately finish without touching a file; the gate
// never judges them. Verify joins explore and review: a verification step
// runs tests and builds and can spend a whole wave without one edit.
func TestCodingSubAgentBudgetNeverGatesReadOnlyKinds(t *testing.T) {
	for _, kind := range []string{v2.TaskKindExplore, v2.TaskKindReview, v2.TaskKindVerify} {
		cb := &codingSubAgentCallbacks{
			subagent: &CodingSubAgent{projectPath: t.TempDir()},
			task:     &TaskItem{Index: 2, Title: "review the tree", Kind: kind},
		}
		if extra := cb.ExtendIterationBudget(300, 250); extra != codingSubAgentPerTaskMaxIterations {
			t.Fatalf("kind %q stalled extension = %d, want the normal wave %d", kind, extra, codingSubAgentPerTaskMaxIterations)
		}
	}
}

// A model that heeds the wrap-up directive and writes something is back on
// the normal refill path: the fence is per-stall, not a life sentence.
func TestCodingSubAgentBudgetRecoversWhenWrapUpWaveMutates(t *testing.T) {
	cb := &codingSubAgentCallbacks{
		subagent: &CodingSubAgent{projectPath: t.TempDir()},
		task:     &TaskItem{Index: 4, Title: "implement", Kind: v2.TaskKindImplement},
	}

	if extra := cb.ExtendIterationBudget(300, 250); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("stalled wave extension = %d, want %d", extra, codingSubAgentWrapUpWaveIterations)
	}
	cb.IterationExtensionGuidance()

	// The model edits inside the wrap-up wave; the next boundary is judged
	// against work done since that grant.
	cb.trackCreatedFile("docs/finding.md")
	if extra := cb.ExtendIterationBudget(308, 258); extra != codingSubAgentPerTaskMaxIterations {
		t.Fatalf("post-wrap-up mutating extension = %d, want %d", extra, codingSubAgentPerTaskMaxIterations)
	}
}

// TestRemoteCodingBudgetMirrorGateOnRootWorkerWaves pins the remote mirror of
// the gate: a root worker wave without a remote write gets the one-shot
// wrap-up, then refusal; read-only contracts and nested children stay exempt.
func TestRemoteCodingBudgetMirrorGateOnRootWorkerWaves(t *testing.T) {
	mk := func(role codingSubAgentRole, nestDepth int) *remoteCodingCallbacks {
		return &remoteCodingCallbacks{
			agent: &RemoteCodingSubAgent{role: role, nestDepth: nestDepth},
		}
	}

	cb := mk(codingRoleWorker, 0)
	if extra := cb.ExtendIterationBudget(300, 250); extra != codingSubAgentWrapUpWaveIterations {
		t.Fatalf("remote stalled wave extension = %d, want the wrap-up wave %d", extra, codingSubAgentWrapUpWaveIterations)
	}
	if cb.IterationExtensionGuidance() == "" {
		t.Fatalf("remote wrap-up wave must carry the directive")
	}
	if again := cb.ExtendIterationBudget(308, 258); again != 0 {
		t.Fatalf("remote second stalled extension = %d, want 0", again)
	}

	// A mutating wave continues on the normal refill and advances the
	// watermark: only work done since the boundary is judged next time.
	mutating := mk(codingRoleWorker, 0)
	mutating.trackRemoteFileChanged("src/main.go", false)
	if extra := mutating.ExtendIterationBudget(300, 250); extra != mutating.GetMaxIterations() {
		t.Fatalf("remote mutating wave extension = %d, want the normal refill", extra)
	}
	if mutating.IterationExtensionGuidance() != "" {
		t.Fatalf("a mutating wave must not carry the wrap-up directive")
	}

	// Read-only contracts and nested children keep their documented budgets.
	for _, exempt := range []*remoteCodingCallbacks{
		mk(codingRoleExplorer, 0),
		mk(codingRoleReviewer, 0),
		mk(codingRoleWorker, 1),
	} {
		if extra := exempt.ExtendIterationBudget(300, 250); extra != exempt.GetMaxIterations() {
			t.Fatalf("exempt remote wave extension = %d, want the normal refill", extra)
		}
	}
}
