package agentservice

import (
	"context"
	"testing"
)

// A commitment recovery turn is an ordinary turn: it drives the desktop, it
// ends with a receipt, and it can hand the desktop back to the person.
// Without the host's reply slot it had none of that, so a payment ask inside
// the recovery produced a sentence nobody could act on: no receipt, no ledger
// entry, and a takeover flag nobody could receive.
func TestRecoveryTurnInstallsTheHostReplySlot(t *testing.T) {
	svc, store, p, inst, _ := setupCommitmentVerificationService(t, &verificationTestExecutor{})
	defer store.Close()
	prepared, finished := 0, 0
	svc.ResumeExecutionHooks = func(_ Principal, got Instance, _ string) (func(context.Context) context.Context, func(context.Context, *Run, *Message, error)) {
		if got.ID != inst.ID {
			t.Errorf("the reply slot got instance %q, want %q", got.ID, inst.ID)
		}
		return func(ctx context.Context) context.Context {
			prepared++
			return ctx
		}, func(context.Context, *Run, *Message, error) {
			finished++
		}
	}
	in := PostMessageInput{Content: "继续", Metadata: map[string]string{"bot_id": "bot_1"}}
	svc.installRecoveryExecutionHooks(p, inst.ID, &in)
	if in.PrepareExecution == nil || in.FinishExecution == nil {
		t.Fatal("the recovery turn did not get the host reply slot")
	}
	in.PrepareExecution(context.Background())
	in.FinishExecution(context.Background(), &Run{ID: "run_1"}, &Message{Role: "assistant"}, nil)
	if prepared != 1 || finished != 1 {
		t.Fatalf("the reply slot ran prepare %d times and finish %d times", prepared, finished)
	}
}

// A host that installs no reply slot keeps the old behaviour: nothing is
// added to the recovery turn.
func TestRecoveryTurnWithoutHostReplySlotIsUnchanged(t *testing.T) {
	svc, store, p, inst, _ := setupCommitmentVerificationService(t, &verificationTestExecutor{})
	defer store.Close()
	svc.ResumeExecutionHooks = nil
	in := PostMessageInput{Content: "继续"}
	svc.installRecoveryExecutionHooks(p, inst.ID, &in)
	if in.PrepareExecution != nil || in.FinishExecution != nil {
		t.Fatal("a reply slot was installed without a host hook")
	}
}
