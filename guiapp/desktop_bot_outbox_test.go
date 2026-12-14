package guiapp

import (
	"context"
	"testing"
	"time"
)

// resetDesktopBotOutboxForTest isolates the durable outbox store in a temp dir
// and clears it afterwards so one test never sees another's rows.
func resetDesktopBotOutboxForTest(t *testing.T) {
	t.Helper()
	prevDir := desktopBotOutboxDir
	desktopBotOutboxDir = t.TempDir()
	desktopBotOutboxForget()
	t.Cleanup(func() {
		desktopBotOutboxForget()
		desktopBotOutboxDir = prevDir
	})
}

// An admitted turn is terminal: Hub already named its run. A late or stray
// failure report must not downgrade it back to failed, or the page would show
// executed work as undelivered and offer a retry that replays a real run.
func TestDesktopBotOutboxAdmittedIsNotDowngradedByFailure(t *testing.T) {
	resetDesktopBotOutboxForTest(t)
	app := &App{}
	app.desktopBotOutboxSeed("bot_1", "alice", "req-1", "open the site", "execute")
	app.desktopBotOutboxMarkAdmitted("bot_1", "req-1")

	// Both page-facing failure entries must leave an admitted row admitted.
	if err := app.MarkDesktopBotOutboxFailed("req-1", "late transport error"); err != nil {
		t.Fatalf("MarkDesktopBotOutboxFailed: %v", err)
	}
	if err := app.DesktopBotSetOutboxStatus("req-1", "failed", "late transport error"); err != nil {
		t.Fatalf("DesktopBotSetOutboxStatus: %v", err)
	}

	status, _, ok := desktopBotOutboxProbe("req-1")
	if !ok || status != "admitted" {
		t.Fatalf("admitted row was downgraded: status=%q ok=%v", status, ok)
	}
	// And a retry must still refuse: the turn already ran.
	if err := app.RelaunchDesktopBotOutbox("req-1"); err == nil {
		t.Fatal("retrying an admitted turn should be refused")
	}
}

// A sync settle (status / reply / discuss / stop) never receives a Hub RunID,
// so nameAdmittedDesktopRun never fires. finishDesktopBotTask must still mark
// the outbox admitted — otherwise the page keeps 「尚未确认送达」 forever.
func TestDesktopBotOutboxSyncSettleMarksAdmitted(t *testing.T) {
	resetDesktopBotOutboxForTest(t)
	app := &App{}
	app.desktopBotOutboxSeed("bot_1", "alice", "desktop-bot-status", "bot3还在继续吗", "chat")

	desktopBotResultSink = func(*IMAgentResponse) {}
	desktopBotRelayOverride = func(context.Context, string, string, string) (desktopBotRelayResult, error) {
		// Empty DeliveryID / no named run — the sync status path.
		return desktopBotRelayResult{SendToUser: "Bot 3 还在跑。"}, nil
	}
	t.Cleanup(func() {
		desktopBotRelayOverride = nil
		desktopBotResultSink = nil
	})

	app.finishDesktopBotTask("desktop-bot-status", "alice:bot_1", "bot_1", "bot3还在继续吗", "chat")

	status, _, ok := desktopBotOutboxProbe("desktop-bot-status")
	if !ok || status != "admitted" {
		t.Fatalf("sync settle left outbox unadmitted: status=%q ok=%v", status, ok)
	}
}

// The page can heal a pre-fix sync settle that left the durable row queued
// under an already-answered bubble, so 「尚未确认送达」 clears without a
// re-send that would ask Hub the same status question again.
func TestDesktopBotOutboxPageHealMarksAdmitted(t *testing.T) {
	resetDesktopBotOutboxForTest(t)
	app := &App{}
	app.desktopBotOutboxSeed("bot_1", "alice", "req-heal", "bot3还在继续吗", "chat")
	if err := app.DesktopBotSetOutboxStatus("req-heal", "admitted", ""); err != nil {
		t.Fatalf("DesktopBotSetOutboxStatus(admitted): %v", err)
	}
	status, _, ok := desktopBotOutboxProbe("req-heal")
	if !ok || status != "admitted" {
		t.Fatalf("page heal left outbox unadmitted: status=%q ok=%v", status, ok)
	}
}

// A page heal must not clear a real transport failure.
func TestDesktopBotOutboxPageHealSkipsFailed(t *testing.T) {
	resetDesktopBotOutboxForTest(t)
	app := &App{}
	app.desktopBotOutboxSeed("bot_1", "alice", "req-fail", "open", "execute")
	app.desktopBotOutboxMarkFailed("req-fail", "connection reset", true)
	if err := app.DesktopBotSetOutboxStatus("req-fail", "admitted", ""); err != nil {
		t.Fatalf("DesktopBotSetOutboxStatus(admitted): %v", err)
	}
	status, failed, ok := desktopBotOutboxProbe("req-fail")
	if !ok || status != "failed" || failed == "" {
		t.Fatalf("heal cleared a failed row: status=%q failed=%q ok=%v", status, failed, ok)
	}
}

// An empty sync settle is deleted as invisible on the page — admitting it
// would hide the banner and refuse retry with no bubble left.
func TestDesktopBotOutboxEmptySyncSettleStaysQueued(t *testing.T) {
	resetDesktopBotOutboxForTest(t)
	app := &App{}
	app.desktopBotOutboxSeed("bot_1", "alice", "desktop-bot-empty", "?", "chat")
	desktopBotResultSink = func(*IMAgentResponse) {}
	desktopBotRelayOverride = func(context.Context, string, string, string) (desktopBotRelayResult, error) {
		return desktopBotRelayResult{}, nil
	}
	t.Cleanup(func() {
		desktopBotRelayOverride = nil
		desktopBotResultSink = nil
	})
	app.finishDesktopBotTask("desktop-bot-empty", "alice:bot_1", "bot_1", "?", "chat")
	status, _, ok := desktopBotOutboxProbe("desktop-bot-empty")
	if !ok || status != "queued" {
		t.Fatalf("empty sync settle should stay queued: status=%q ok=%v", status, ok)
	}
}

// A retry must keep the original phase. Hard-coding "chat" would send a plan
// turn back through the discuss path.
func TestDesktopBotOutboxRelaunchKeepsPhase(t *testing.T) {
	resetDesktopBotOutboxForTest(t)
	app := &App{}
	app.desktopBotOutboxSeed("bot_1", "alice", "req-plan", "看一下方案", "plan")
	app.desktopBotOutboxMarkFailed("req-plan", "connection reset by peer", true)

	var gotPhase string
	desktopBotRelayOverride = func(_ context.Context, _, _, phase string) (desktopBotRelayResult, error) {
		gotPhase = phase
		return desktopBotRelayResult{SendToUser: "方案如下。"}, nil
	}
	t.Cleanup(func() { desktopBotRelayOverride = nil })

	if err := app.RelaunchDesktopBotOutbox("req-plan"); err != nil {
		t.Fatalf("RelaunchDesktopBotOutbox: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && gotPhase == "" {
		time.Sleep(20 * time.Millisecond)
	}
	if gotPhase != "plan" {
		t.Fatalf("relaunch phase = %q, want plan", gotPhase)
	}
}

// A queued (never admitted) turn that fails stays failed and, when the failure
// is a transport error, is offered for retry — the guard must not block the
// legitimate failure path.
func TestDesktopBotOutboxQueuedFailureStillRetryable(t *testing.T) {
	resetDesktopBotOutboxForTest(t)
	app := &App{}
	app.desktopBotOutboxSeed("bot_1", "alice", "req-2", "open the site", "execute")
	app.desktopBotOutboxMarkFailed("req-2", "connection reset by peer", true)

	status, failed, ok := desktopBotOutboxProbe("req-2")
	if !ok || status != "failed" || failed == "" {
		t.Fatalf("queued failure not recorded: status=%q failed=%q ok=%v", status, failed, ok)
	}
	items := app.ListDesktopBotOutbox()
	if len(items) != 1 || !items[0].Retryable {
		t.Fatalf("transport failure should be retryable: %+v", items)
	}
}

// An admitted row is terminal: neither a stray seed nor a page "queued"
// write may reopen it, or 「重试传送」 would replay work that already ran.
func TestDesktopBotOutboxAdmittedIsNotReopened(t *testing.T) {
	resetDesktopBotOutboxForTest(t)
	app := &App{}
	app.desktopBotOutboxSeed("bot_1", "alice", "req-term", "open the site", "execute")
	app.desktopBotOutboxMarkAdmitted("bot_1", "req-term")

	app.desktopBotOutboxSeed("bot_1", "alice", "req-term", "open the site again", "plan")
	if err := app.DesktopBotSetOutboxStatus("req-term", "queued", ""); err != nil {
		t.Fatalf("DesktopBotSetOutboxStatus(queued): %v", err)
	}

	status, _, ok := desktopBotOutboxProbe("req-term")
	if !ok || status != "admitted" {
		t.Fatalf("admitted row was reopened: status=%q ok=%v", status, ok)
	}
	items := app.ListDesktopBotOutbox()
	if len(items) != 1 || items[0].Phase != "execute" || items[0].Text != "open the site" {
		t.Fatalf("admitted row was rewritten: %+v", items)
	}
}

// A retry while finishDesktopBotTask is still running for the same request
// id must be refused — two concurrent relays race the outbox even when Hub
// would treat the client_message_id as idempotent.
func TestDesktopBotOutboxRelaunchRefusesInFlight(t *testing.T) {
	resetDesktopBotOutboxForTest(t)
	app := &App{}
	app.desktopBotOutboxSeed("bot_1", "alice", "req-live", "open the site", "execute")

	started := make(chan struct{})
	release := make(chan struct{})
	desktopBotRelayOverride = func(context.Context, string, string, string) (desktopBotRelayResult, error) {
		close(started)
		<-release
		return desktopBotRelayResult{SendToUser: "done"}, nil
	}
	t.Cleanup(func() {
		desktopBotRelayOverride = nil
		select {
		case <-release:
		default:
			close(release)
		}
	})

	go app.finishDesktopBotTask("req-live", "alice:bot_1", "bot_1", "open the site", "execute")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("relay did not start")
	}
	if err := app.RelaunchDesktopBotOutbox("req-live"); err == nil {
		t.Fatal("relaunch during in-flight turn should be refused")
	}
	close(release)
}

// After Hub names the run the active entry is re-keyed under runID. In-flight
// detection must still see the RequestID for that waiting finish.
func TestDesktopBotOutboxInFlightSeesRekeyedRun(t *testing.T) {
	resetDesktopBotOutboxForTest(t)
	app := &App{}
	_ = app.registerActiveDesktopRun("bot_1", "req-named", "alice:bot_1", "open", "execute")
	app.setActiveDesktopRunID("bot_1", "req-named", "run_42")
	t.Cleanup(func() { unregisterActiveDesktopRun("bot_1", "req-named", "run_42") })

	if !desktopBotOutboxTurnInFlight("bot_1", "req-named") {
		t.Fatal("re-keyed active run should still count as in flight for its request id")
	}
}

// Aged admitted rows are dropped on init and the pruned map is written back,
// so a quiet session does not keep reloading every historical turn.
func TestDesktopBotOutboxInitPrunesAgedAdmitted(t *testing.T) {
	resetDesktopBotOutboxForTest(t)
	app := &App{}
	app.desktopBotOutboxSeed("bot_1", "alice", "req-old", "old turn", "chat")
	app.desktopBotOutboxMarkAdmitted("bot_1", "req-old")
	app.desktopBotOutboxSeed("bot_1", "alice", "req-live", "live turn", "chat")
	app.desktopBotOutboxMarkAdmitted("bot_1", "req-live")

	desktopBotOutboxMu.Lock()
	if it := desktopBotOutboxItems[desktopBotOutboxKey("req-old")]; it != nil {
		aged := time.Now().Add(-desktopBotOutboxAdmittedKeep - time.Hour).UnixMilli()
		it.Dispatched = aged
		it.UpdatedAt = aged
	}
	app.desktopBotOutboxSave()
	desktopBotOutboxMu.Unlock()

	desktopBotOutboxForget()
	app.desktopBotOutboxInit()

	if _, _, ok := desktopBotOutboxProbe("req-old"); ok {
		t.Fatal("aged admitted row survived init")
	}
	if status, _, ok := desktopBotOutboxProbe("req-live"); !ok || status != "admitted" {
		t.Fatalf("fresh admitted row lost: status=%q ok=%v", status, ok)
	}
	// Re-init from disk must not resurrect the pruned row.
	desktopBotOutboxForget()
	app.desktopBotOutboxInit()
	if _, _, ok := desktopBotOutboxProbe("req-old"); ok {
		t.Fatal("pruned admitted row came back from disk")
	}
}
