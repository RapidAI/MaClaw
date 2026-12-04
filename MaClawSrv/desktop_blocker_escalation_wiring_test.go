package main

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// The escalation's question must LEAVE the composer: the composer holds a
// copy of the message, so metadata written on that copy stops there and the
// client never learns that this turn needs a person.
func TestDesktopPersonBlockerQuestionLeavesTheComposer(t *testing.T) {
	run := "run-person-ask-out"
	tenant, user, instance := "tenant-person", "alice", "inst-person-ask-out"
	msg := personBlockerRun(t, run, tenant, user, instance)
	desktopNoteRunBlocker(run, "login_wall")
	desktopNoteRunBlocker(run, "login_wall")

	fin, ok := desktopComposeRunFinish(run, msg, agentservice.TaskOutcomeBlocked, "login wall")
	if !ok {
		t.Fatal("no finish record")
	}
	if strings.TrimSpace(fin.AskQuestion) == "" {
		t.Fatal("the escalation did not carry its question out of the composer")
	}
	if !fin.AskTakeover {
		t.Fatal("the escalation did not mark its ask as a takeover")
	}
	meta := desktopEscalationAskMetadata(fin)
	if meta["ask_user_question"] != fin.AskQuestion {
		t.Fatalf("the reply metadata does not carry the question: %v", meta)
	}
	if meta["ask_user_takeover"] != "1" {
		t.Fatalf("the reply metadata does not carry the takeover bit: %v", meta)
	}
	if meta["send_to_user_kind"] != "ask" {
		t.Fatalf("the reply metadata is not an ask: %v", meta)
	}
}

// The flags the escalation raises belong to the run that raised them: this
// run drains them, another run must not see them. A flag left behind would
// hand the desktop over in a later turn — the leak P0-2 exists to prevent.
func TestDesktopPersonBlockerFlagsStayWithTheirRun(t *testing.T) {
	run := "run-person-flags"
	tenant, user, instance := "tenant-person", "alice", "inst-person-flags"
	msg := personBlockerRun(t, run, tenant, user, instance)
	desktopNoteRunBlocker(run, "login_wall")
	desktopNoteRunBlocker(run, "login_wall")

	if _, ok := desktopComposeRunFinish(run, msg, agentservice.TaskOutcomeBlocked, "login wall"); !ok {
		t.Fatal("no finish record")
	}
	if handoff, attention := takeDesktopTurn(tenant, user, instance, "run-person-other"); handoff || attention != "" {
		t.Fatalf("the takeover flags leaked to another run: handoff=%v attention=%q", handoff, attention)
	}
	handoff, attention := takeDesktopTurn(tenant, user, instance, run)
	if !handoff || attention == "" {
		t.Fatalf("the escalating run did not take its own flags: handoff=%v attention=%q", handoff, attention)
	}
}

// The escalation must reach the reply the client reads. The outcome
// metadata IS what the assistant message carries, so the takeover bit and
// the question have to be in it — a bit written on a copy of the message
// stops inside the composer and the person never gets the button.
func TestDesktopPersonBlockerEscalationReachesTheReplyMetadata(t *testing.T) {
	run := "run-person-reply-meta"
	tenant, user, instance := "tenant-person", "alice", "inst-person-reply-meta"
	msg := personBlockerRun(t, run, tenant, user, instance)
	msg.Content = "这一步没能做成。"
	desktopNoteRunBlocker(run, "login_wall")
	desktopNoteRunBlocker(run, "login_wall")
	// The turn declared itself blocked: that is what puts a blocker in the
	// finish record the escalation reads.
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "failed", "text": "这一步没能做成。"}); err != nil {
		t.Fatal(err)
	}

	out := desktopTaskOutcomeMetadata(run, msg)
	if out == nil {
		t.Fatal("no outcome metadata")
	}
	if out["ask_user_takeover"] != "1" {
		t.Fatalf("the takeover bit did not reach the reply metadata: %v", out)
	}
	if strings.TrimSpace(out["ask_user_question"]) == "" {
		t.Fatalf("the question did not reach the reply metadata: %v", out)
	}
	if out["send_to_user_kind"] != "ask" {
		t.Fatalf("the reply is not an ask: %v", out)
	}
	// The flags belong to the run that raised them: the reply path takes
	// them for that run, and another run must not see them.
	if handoff, attention := takeDesktopTurn(tenant, user, instance, "run-person-other"); handoff || attention != "" {
		t.Fatalf("the takeover flags leaked to another run: handoff=%v attention=%q", handoff, attention)
	}
	handoff, attention := takeDesktopTurn(tenant, user, instance, run)
	if !handoff || attention == "" {
		t.Fatalf("the reply path did not take the takeover flags: handoff=%v attention=%q", handoff, attention)
	}
}

func TestDesktopLongJobFollowDropsALateTakeover(t *testing.T) {
	run := "run-late-takeover"
	tenant, user, instance := "tenant-person", "alice", "inst-late-takeover"
	msg := personBlockerRun(t, run, tenant, user, instance)
	// The watcher turn hit the same person blocker twice and declared
	// itself failed.
	desktopNoteRunBlocker(run, "login_wall")
	desktopNoteRunBlocker(run, "login_wall")
	if _, err := desktopFinishTurn(agentruntime.Scope{RunID: run}, map[string]any{"outcome": "failed", "text": "这一步没能做成。"}); err != nil {
		t.Fatal(err)
	}

	// The watcher recomposes the finish AFTER the receipt was written:
	// there is no receipt left that could carry a takeover.
	sentence := desktopLongJobDeliveredOutcome(run, msg)
	if !strings.Contains(sentence, "需要你接手") {
		t.Fatalf("the late composition did not announce the takeover: %q", sentence)
	}
	if _, ok := desktopPersonEscalated.Load(run); !ok {
		t.Fatal("the late composition did not escalate")
	}
	// The takeover it composed must not stay behind: a flag left over
	// would hand the desktop over in an unrelated later turn.
	if handoff, attention := takeDesktopTurn(tenant, user, instance, run); handoff || attention != "" {
		t.Fatalf("the late takeover stayed behind: handoff=%v attention=%q", handoff, attention)
	}
}
