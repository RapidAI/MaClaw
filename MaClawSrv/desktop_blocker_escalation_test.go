package main

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// personBlockerRun prepares a run that ends on a person blocker and cleans up
// every flag the escalation may leave behind.
func personBlockerRun(t *testing.T, run, tenant, user, instance string) agentservice.Message {
	t.Helper()
	finishRunSteps(t, run)
	t.Cleanup(func() {
		desktopRunsMu.Lock()
		delete(desktopHolds, desktopRunKey(tenant, user))
		desktopRunsMu.Unlock()
		desktopPersonInstance.Delete(desktopRunKey(tenant, user))
		desktopResumeFocus.Delete("instance\x00" + instance)
		desktopResumeUser.Delete(desktopRunKey(tenant, user))
		desktopLoginDocument.Delete(desktopRunKey(tenant, user))
		desktopHandoff.Delete(desktopHandoffKey(tenant, user, instance))
		desktopHandoffRun.Delete(desktopHandoffKey(tenant, user, instance))
		desktopAttention.Delete(desktopHandoffKey(tenant, user, instance))
		desktopAttentionRun.Delete(desktopHandoffKey(tenant, user, instance))
	})
	return agentservice.Message{
		TenantID:   tenant,
		UserID:     user,
		InstanceID: instance,
		Content:    "这一步没能做成。",
		Metadata:   map[string]string{},
	}
}

func TestDesktopPersonBlockerFirstWallDoesNotHandOver(t *testing.T) {
	run := "run-person-first-wall"
	tenant, user, instance := "tenant-person", "alice", "inst-person-first"
	msg := personBlockerRun(t, run, tenant, user, instance)
	desktopNoteRunBlocker(run, "login_wall")

	fin, ok := desktopComposeRunFinish(run, msg, agentservice.TaskOutcomeBlocked, "login wall")
	if !ok {
		t.Fatal("no finish record")
	}
	if fin.Handoff {
		t.Fatal("the first wall handed the desktop over")
	}
	if fin.Blocker != "login" || fin.Next != "ask_user" {
		t.Fatalf("blocker %q next %q", fin.Blocker, fin.Next)
	}
	if msg.Metadata["ask_user_takeover"] != "" || msg.Metadata["ask_user_question"] != "" {
		t.Fatalf("the first wall already asked the person: %v", msg.Metadata)
	}
	if handoff, attention := takeDesktopTurn(tenant, user, instance, run); handoff || attention != "" {
		t.Fatalf("the first wall set the takeover flags: handoff=%v attention=%q", handoff, attention)
	}
}

func TestDesktopPersonBlockerRepeatHandsTheDesktopOver(t *testing.T) {
	run := "run-person-repeat-wall"
	tenant, user, instance := "tenant-person", "alice", "inst-person-repeat"
	msg := personBlockerRun(t, run, tenant, user, instance)
	desktopNoteRunBlocker(run, "login_wall")
	desktopNoteRunBlocker(run, "login_wall")

	fin, ok := desktopComposeRunFinish(run, msg, agentservice.TaskOutcomeBlocked, "login wall")
	if !ok {
		t.Fatal("no finish record")
	}
	if !fin.Handoff {
		t.Fatal("the repeated wall was not handed over")
	}
	if fin.Next != "ask_user" {
		t.Fatalf("next %q", fin.Next)
	}
	if !strings.Contains(fin.Detail, "反复出现") {
		t.Fatalf("the receipt does not name the repeated cause: %q", fin.Detail)
	}
	if !strings.Contains(fin.Sentence(), "需要你接手") {
		t.Fatalf("the receipt does not say a person has to take over: %q", fin.Sentence())
	}
	question := msg.Metadata["ask_user_question"]
	if question == "" || !strings.Contains(question, "人类接管") {
		t.Fatalf("the takeover question does not say what to do: %q", question)
	}
	if msg.Metadata["ask_user_takeover"] != "1" {
		t.Fatalf("the takeover bit is missing: %v", msg.Metadata)
	}
	handoff, attention := takeDesktopTurn(tenant, user, instance, run)
	if !handoff || attention != "login_wall" {
		t.Fatalf("the takeover flags were not written for this run: handoff=%v attention=%q", handoff, attention)
	}
}

func TestDesktopPersonBlockerAlreadyClearedDoesNotHandOver(t *testing.T) {
	run := "run-person-cleared"
	tenant, user, instance := "tenant-person", "alice", "inst-person-cleared"
	msg := personBlockerRun(t, run, tenant, user, instance)
	// The person cleared the wall and the desktop ran on after it.
	scope := agentruntime.Scope{TenantID: tenant, UserID: user, InstanceID: instance, RunID: run}
	desktopRunFor(scope)
	t.Cleanup(func() { desktopTrajRuns.Delete(desktopTrajRunKey(scope)) })
	desktopNoteRunBlocker(run, "login_wall")
	desktopNoteRunBlocker(run, "login_wall")

	fin, ok := desktopComposeRunFinish(run, msg, agentservice.TaskOutcomeBlocked, "login wall")
	if !ok {
		t.Fatal("no finish record")
	}
	if fin.Handoff {
		t.Fatal("a blocker the person already cleared still asked for a takeover")
	}
	if msg.Metadata["ask_user_takeover"] != "" {
		t.Fatalf("the takeover bit was set anyway: %v", msg.Metadata)
	}
	if handoff, _ := takeDesktopTurn(tenant, user, instance, run); handoff {
		t.Fatal("the takeover flags were written anyway")
	}
}

func TestDesktopPersonBlockerPaymentIsNotHandedOver(t *testing.T) {
	run := "run-person-payment"
	tenant, user, instance := "tenant-person", "alice", "inst-person-payment"
	msg := personBlockerRun(t, run, tenant, user, instance)
	desktopNoteRunBlocker(run, "payment_confirm")
	desktopNoteRunBlocker(run, "payment_confirm")

	fin, ok := desktopComposeRunFinish(run, msg, agentservice.TaskOutcomeBlocked, "payment")
	if !ok {
		t.Fatal("no finish record")
	}
	if fin.Handoff {
		t.Fatal("the payment path was taken over twice")
	}
	if fin.Blocker != "payment" {
		t.Fatalf("blocker %q", fin.Blocker)
	}
	if msg.Metadata["ask_user_takeover"] != "" || msg.Metadata["ask_user_question"] != "" {
		t.Fatalf("the payment path asked the person again: %v", msg.Metadata)
	}
	if handoff, attention := takeDesktopTurn(tenant, user, instance, run); handoff || attention != "" {
		t.Fatalf("the payment path set the takeover flags: handoff=%v attention=%q", handoff, attention)
	}
}

func TestDesktopPersonBlockerTriedOnceHandsTheDesktopOver(t *testing.T) {
	run := "run-person-tried"
	tenant, user, instance := "tenant-person", "alice", "inst-person-tried"
	msg := personBlockerRun(t, run, tenant, user, instance)
	// The bot healed the route itself and still hit the same wall.
	desktopNoteRunHeal(run)
	desktopNoteRunBlocker(run, "login_wall")

	fin, ok := desktopComposeRunFinish(run, msg, agentservice.TaskOutcomeBlocked, "login wall")
	if !ok {
		t.Fatal("no finish record")
	}
	if !fin.Handoff {
		t.Fatal("a blocker the bot already tried and failed to clear was not handed over")
	}
	if !fin.Remediated {
		t.Fatal("the receipt does not say the bot tried by itself")
	}
	if msg.Metadata["ask_user_takeover"] != "1" {
		t.Fatalf("the takeover bit is missing: %v", msg.Metadata)
	}
	handoff, attention := takeDesktopTurn(tenant, user, instance, run)
	if !handoff || attention != "login_wall" {
		t.Fatalf("the takeover flags were not written for this run: handoff=%v attention=%q", handoff, attention)
	}
}

func TestDesktopPersonBlockerUnavailableComputerAsksAPerson(t *testing.T) {
	run := "run-person-computer"
	tenant, user, instance := "tenant-person", "alice", "inst-person-computer"
	msg := personBlockerRun(t, run, tenant, user, instance)
	desktopNoteRunBlocker(run, "desktop_unavailable")
	desktopNoteRunBlocker(run, "desktop_unavailable")

	fin, ok := desktopComposeRunFinish(run, msg, agentservice.TaskOutcomeBlocked, "desktop unavailable")
	if !ok {
		t.Fatal("no finish record")
	}
	if !fin.Handoff {
		t.Fatal("the unavailable computer was not handed to a person")
	}
	if fin.Blocker != "computer" {
		t.Fatalf("blocker %q", fin.Blocker)
	}
	if !strings.Contains(fin.Detail, "反复") {
		t.Fatalf("the receipt does not name the repeated cause: %q", fin.Detail)
	}
	question := msg.Metadata["ask_user_question"]
	if !strings.Contains(question, "有桌面服务的节点") {
		t.Fatalf("the takeover question does not say what to do: %q", question)
	}
	handoff, attention := takeDesktopTurn(tenant, user, instance, run)
	// The attention channel speaks in the host's own words: the person must
	// not read a raw class.
	if !handoff || attention == "desktop_unavailable" || !strings.Contains(attention, "电脑") {
		t.Fatalf("the takeover flags were not written for this run: handoff=%v attention=%q", handoff, attention)
	}
}

func TestDesktopPersonBlockerAssessProducesATakeoverMarker(t *testing.T) {
	run := "run-person-marker"
	fact := desktopRunFact{classes: []string{"login_wall"}, hits: map[string]int{"login_wall": 2}}
	pb, ok := desktopPersonBlockerAssess(run, fact, "login_wall", agentservice.Message{Metadata: map[string]string{}})
	if !ok {
		t.Fatal("the repeated wall was not escalated")
	}
	req, parsed := agent.ParseAskUserResult(pb.Marker)
	if !parsed || req == nil {
		t.Fatalf("the escalation did not produce an ask_user marker: %q", pb.Marker)
	}
	if !req.Takeover {
		t.Fatal("the ask_user marker is not a takeover")
	}
	if req.InputType != "text" {
		t.Fatalf("input type %q", req.InputType)
	}
	if !strings.Contains(req.Question, "人类接管") {
		t.Fatalf("the question does not say what the person has to do: %q", req.Question)
	}
}

func TestDesktopBlockerNeedsPersonKeepsThePaymentPathOut(t *testing.T) {
	for _, class := range []string{"login_wall", "mfa", "desktop_unavailable"} {
		if !desktopBlockerNeedsPerson(class) {
			t.Fatalf("%s is not a person blocker", class)
		}
	}
	for _, class := range []string{"payment_confirm", "payment_authorization", "payment_canceled", "infra_timeout", "element_not_found", ""} {
		if desktopBlockerNeedsPerson(class) {
			t.Fatalf("%s was taken over by the person path", class)
		}
	}
}
