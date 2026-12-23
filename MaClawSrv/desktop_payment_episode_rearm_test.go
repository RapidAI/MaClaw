package main

import (
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

func paymentEpisodeScope(runID string) agentruntime.Scope {
	return agentruntime.Scope{TenantID: "tenant-a", UserID: "alice", RunID: runID, InstanceID: "inst-episode"}
}

// A verifying episode is the post-hand-back state: residual cashier text is
// evidence the verification run must read, not a new payment boundary. It is
// never re-armed into awaiting_user merely because that page still exists; a
// verification that finds no success evidence settles unverified instead of
// handing the same payment step back again.
func TestManualEpisodeDoesNotRearmAVerifyingEpisode(t *testing.T) {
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
		t.Fatal("the verifying episode disappeared")
	}
	if episode.State != desktopPaymentVerifying {
		t.Fatalf("the verifying episode was re-armed as a fresh payment step: %+v", episode)
	}
	if episode.OriginRunID != "run-origin" {
		t.Fatalf("the verifying episode changed owners: %+v", episode)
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

// A brand-new shopping run that actively picked/bought a product starts a
// fresh awaiting_user manual episode even when an older run left a terminal
// episode (unverified/succeeded) on disk. Without this, handoff-keepalive
// sees the old terminal state and kills the new takeover scene 30s later.
func TestManualEpisodeStartsFreshForNewPurchaseAfterTerminalEpisode(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-old")
		desktopLedgerRunKeys.Delete("run-new-buy")
		desktopBoughtProducts.Delete("run-new-buy")
	})

	oldScope := paymentEpisodeScope("run-old")
	desktopStorePaymentEpisode(oldScope, desktopPaymentEpisode{
		State:       desktopPaymentUnverified,
		UserStep:    desktopPaymentStepManual,
		OriginRunID: "run-old",
		Evidence:    "verification run ended without order/payment evidence",
	})
	newScope := paymentEpisodeScope("run-new-buy")
	desktopStorePurchaseExpectations(newScope.RunID, []desktopPurchaseExpectation{
		{Title: "可口可乐汽水330ml*24听", Price: "¥75.02", Bought: true},
	})
	desktopBeginManualPaymentEpisode(newScope)
	episode, ok := desktopPaymentEpisodeFor(newScope)
	if !ok {
		t.Fatal("new payment episode was not stored")
	}
	if episode.State != desktopPaymentAwaitingUser || episode.UserStep != desktopPaymentStepManual || episode.OriginRunID != "run-new-buy" {
		t.Fatalf("new purchase did not start fresh awaiting_user manual episode: %+v", episode)
	}
}

// The hub pre-claim is stable across a retry of the same client turn but
// exclusive across the independent fan-in paths. Once the winning run binds
// the claim, it owns verification; an unstarted claim can be rolled back so
// a post failure does not strand the episode forever.
func TestPaymentHandBackClaimSingleFlightAdoptAndRelease(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-claim-a")
		desktopLedgerRunKeys.Delete("run-claim-b")
	})
	origin := paymentEpisodeScope("run-claim-origin")
	desktopBeginManualPaymentEpisode(origin)

	claimed, episode := desktopClaimPaymentHandBack(origin, "turn-button-a")
	if !claimed || !episode {
		t.Fatalf("first claim did not win: claimed=%v episode=%v", claimed, episode)
	}
	if claimed, _ = desktopClaimPaymentHandBack(origin, "handback-auto-1"); claimed {
		t.Fatal("a different fan-in key claimed the same episode")
	}
	if claimed, _ = desktopClaimPaymentHandBack(origin, "turn-button-a"); !claimed {
		t.Fatal("a retry of the same client turn key was not idempotent")
	}

	winner := paymentEpisodeScope("run-claim-a")
	loser := paymentEpisodeScope("run-claim-b")
	if desktopAdoptPaymentHandBackClaim(loser, "handback-auto-1") {
		t.Fatal("a different fan-in claim adopted the episode")
	}
	if !desktopAdoptPaymentHandBackClaim(winner, "turn-button-a") {
		t.Fatal("the winning continuation did not adopt its claim")
	}
	if !desktopPaymentVerificationOpen(winner) {
		t.Fatal("the winning run is not the open verification owner")
	}
	if desktopReleasePaymentHandBackClaim(origin, "turn-button-a") {
		t.Fatal("an adopted claim was rolled back")
	}

	unstarted := paymentEpisodeScope("run-claim-origin-2")
	desktopStorePaymentEpisode(unstarted, desktopPaymentEpisode{State: desktopPaymentAwaitingUser, UserStep: desktopPaymentStepManual, OriginRunID: unstarted.RunID})
	if claimed, _ = desktopClaimPaymentHandBack(unstarted, "turn-button-never-posted"); !claimed {
		t.Fatal("setup claim did not win")
	}
	if !desktopReleasePaymentHandBackClaim(unstarted, "turn-button-never-posted") {
		t.Fatal("the unstarted claim was not rolled back")
	}
	if claimed, _ = desktopClaimPaymentHandBack(unstarted, "turn-button-retry"); !claimed {
		t.Fatal("the rolled-back episode did not accept a retry claim")
	}
}

// A closed episode is history, not an active hand-back gate. Terminal
// episodes deliberately stay in the ledger as purchase context, so without
// this narrowing every later non-payment hand-back on the same desktop — a
// login, a captcha — would be mistaken for a duplicate payment verification
// forever after the first episode closed.
func TestPaymentHandBackClaimTreatsTerminalEpisodeAsNoActiveEpisode(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() { desktopLedgerDir = oldLedger })

	origin := paymentEpisodeScope("run-terminal-origin")
	desktopStorePaymentEpisode(origin, desktopPaymentEpisode{
		State:       desktopPaymentSucceeded,
		UserStep:    desktopPaymentStepManual,
		OriginRunID: origin.RunID,
		Evidence:    "order_success page flag",
	})
	for _, state := range []desktopPaymentEpisodeState{desktopPaymentSucceeded, desktopPaymentFailed, desktopPaymentUnverified, desktopPaymentCanceled} {
		episode, _ := desktopPaymentEpisodeFor(origin)
		episode.State = state
		desktopStorePaymentEpisode(origin, episode)
		claimed, episodeExists := desktopClaimPaymentHandBack(origin, "turn-login-handback")
		if episodeExists {
			t.Fatalf("terminal state %s gated a hand-back as an active episode", state)
		}
		if claimed {
			t.Fatalf("terminal state %s was claimed for verification", state)
		}
	}
	episode, ok := desktopPaymentEpisodeFor(origin)
	if !ok || episode.State != desktopPaymentCanceled {
		t.Fatalf("the terminal episode itself was rewritten by the claims: %#v", episode)
	}
}

// The pre-claim is a lease, not a lock: the continuation binds it within
// seconds of posting, so an unadopted claim older than the lease means the
// winner never started (a crash or a lost admission). The next hand-back
// must be allowed to claim again instead of the desktop waiting for the
// two-hour episode abandonment.
func TestPaymentHandBackClaimExpiresAnUnadoptedClaim(t *testing.T) {
	oldLedger := desktopLedgerDir
	ledgerDir := t.TempDir()
	desktopLedgerDir = func() string { return ledgerDir }
	t.Cleanup(func() {
		desktopLedgerDir = oldLedger
		desktopLedgerRunKeys.Delete("run-expire-recovery")
	})

	origin := paymentEpisodeScope("run-expire-origin")
	desktopBeginManualPaymentEpisode(origin)
	if claimed, _ := desktopClaimPaymentHandBack(origin, "turn-first"); !claimed {
		t.Fatal("setup claim did not win")
	}
	if claimed, _ := desktopClaimPaymentHandBack(origin, "turn-second"); claimed {
		t.Fatal("a live unadopted claim was stolen by another fan-in key")
	}
	recovery := paymentEpisodeScope("run-expire-recovery")
	if desktopAdoptPaymentVerification(recovery) {
		t.Fatal("a live claim let an unrelated run adopt verification")
	}

	// Age the claim past its lease. The store layer stamps UpdatedAt=now on
	// every write, so the aging goes into the file directly.
	episode, ok := desktopPaymentEpisodeFor(origin)
	if !ok {
		t.Fatal("episode missing")
	}
	episode.UpdatedAt = time.Now().Add(-(desktopPaymentHandBackClaimTTL + time.Minute))
	episode.CreatedAt = episode.UpdatedAt
	writePaymentEpisodeAged(t, origin, episode)

	if !desktopAdoptPaymentVerification(recovery) {
		t.Fatal("an expired unadopted claim still fenced verification recovery")
	}
	if episode, ok = desktopPaymentEpisodeFor(origin); !ok || episode.ContinuationRun != recovery.RunID {
		t.Fatalf("recovery adoption did not bind: %#v", episode)
	}

	// Re-seed for the re-claim path: an expired claim also accepts a fresh
	// claim from the next hand-back signal.
	desktopStorePaymentEpisode(origin, desktopPaymentEpisode{State: desktopPaymentAwaitingUser, UserStep: desktopPaymentStepManual, OriginRunID: origin.RunID})
	if claimed, _ := desktopClaimPaymentHandBack(origin, "turn-first"); !claimed {
		t.Fatal("setup re-claim did not win")
	}
	episode, _ = desktopPaymentEpisodeFor(origin)
	episode.UpdatedAt = time.Now().Add(-(desktopPaymentHandBackClaimTTL + time.Minute))
	episode.CreatedAt = episode.UpdatedAt
	writePaymentEpisodeAged(t, origin, episode)
	if claimed, _ := desktopClaimPaymentHandBack(origin, "turn-second"); !claimed {
		t.Fatal("an expired claim did not accept the next hand-back")
	}
	if episode, _ = desktopPaymentEpisodeFor(origin); episode.HandBackClaim != "turn-second" {
		t.Fatalf("the expired claim was not re-keyed: %#v", episode)
	}
}
