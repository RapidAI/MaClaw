package main

import (
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

func paymentEpisodeScope(runID string) agentruntime.Scope {
	return agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: runID, InstanceID: "inst-episode"}
}

// A verifying episode whose payment never happened must be re-armed as a
// manual step, otherwise the hand-back inference treats the person's second
// return as a chat answer and verification never moves forward.
func TestManualEpisodeRearmsAVerifyingEpisode(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-verify")
		desktopLedgerRunKeys.Delete("run-rearm")
	})

	verifyScope := paymentEpisodeScope("run-verify")
	desktopStorePaymentEpisode(verifyScope, desktopPaymentEpisode{
		State:       desktopPaymentVerifying,
		UserStep:    desktopPaymentStepManual,
		OriginRunID: "run-origin",
	})
	rearmScope := paymentEpisodeScope("run-rearm")
	desktopBeginManualPaymentEpisode(rearmScope)
	episode, ok := desktopPaymentEpisodeFor(rearmScope)
	if !ok {
		t.Fatal("the verifying episode disappeared instead of being re-armed")
	}
	if episode.State != desktopPaymentAwaitingUser || episode.UserStep != desktopPaymentStepManual {
		t.Fatalf("the verifying episode was not re-armed as a manual step: %+v", episode)
	}
	if episode.OriginRunID != "run-rearm" {
		t.Fatalf("the re-armed episode does not belong to the run that asked: %+v", episode)
	}
}

// An episode that is already the manual step keeps its origin run: a second
// takeover must not re-open the cooldown for a question that is still open.
func TestManualEpisodeKeepsAnOpenManualEpisode(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-open")
		desktopLedgerRunKeys.Delete("run-again")
	})

	openScope := paymentEpisodeScope("run-open")
	desktopStorePaymentEpisode(openScope, desktopPaymentEpisode{
		State:       desktopPaymentAwaitingUser,
		UserStep:    desktopPaymentStepManual,
		OriginRunID: "run-open",
	})
	againScope := paymentEpisodeScope("run-again")
	desktopBeginManualPaymentEpisode(againScope)
	episode, ok := desktopPaymentEpisodeFor(againScope)
	if !ok {
		t.Fatal("the open episode disappeared")
	}
	if episode.OriginRunID != "run-open" {
		t.Fatalf("an open manual episode was re-armed by another run: %+v", episode)
	}
}

// A closed episode is history: a later boundary must not rewrite it.
func TestManualEpisodeDoesNotRewriteATerminalEpisode(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-done")
		desktopLedgerRunKeys.Delete("run-late")
	})

	doneScope := paymentEpisodeScope("run-done")
	desktopStorePaymentEpisode(doneScope, desktopPaymentEpisode{
		State:       desktopPaymentSucceeded,
		UserStep:    desktopPaymentStepManual,
		OriginRunID: "run-done",
		Evidence:    "order_success page flag",
	})
	lateScope := paymentEpisodeScope("run-late")
	desktopBeginManualPaymentEpisode(lateScope)
	episode, ok := desktopPaymentEpisodeFor(lateScope)
	if !ok {
		t.Fatal("the closed episode disappeared")
	}
	if episode.State != desktopPaymentSucceeded || episode.Evidence != "order_success page flag" {
		t.Fatalf("a closed episode was rewritten: %+v", episode)
	}
}
