package guiapp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestStampTurnElapsedRecordsWallClockOnce(t *testing.T) {
	started := time.Unix(1700000000, 0)
	resp := &IMAgentResponse{}
	stampTurnElapsed(resp, started, started.Add(8420*time.Millisecond))
	if resp.ElapsedMS != 8420 {
		t.Fatalf("ElapsedMS = %d, want 8420", resp.ElapsedMS)
	}
	// A later call must not overwrite the settled duration.
	stampTurnElapsed(resp, started, started.Add(20*time.Second))
	if resp.ElapsedMS != 8420 {
		t.Fatalf("ElapsedMS overwritten: %d", resp.ElapsedMS)
	}
}

func TestStampTurnElapsedIgnoresNilAndUnstarted(t *testing.T) {
	stampTurnElapsed(nil, time.Now(), time.Now())
	resp := &IMAgentResponse{}
	stampTurnElapsed(resp, time.Time{}, time.Now())
	now := time.Now()
	stampTurnElapsed(resp, now, now)
	if resp.ElapsedMS != 0 {
		t.Fatalf("ElapsedMS = %d, want 0", resp.ElapsedMS)
	}
}

func TestBackendInitiatedRoundStartSuppliesElapsedOnce(t *testing.T) {
	app := &App{}
	app.emitAIAssistantStreamEvent("ai-assistant-foreground-round-started", AIAssistantStreamEvent{
		RequestID: "req-goal-1", SessionKey: "desktop-user", Text: "go",
	})
	started := app.consumeTurnStartedAt("req-goal-1")
	if started.IsZero() {
		t.Fatal("round-started announcement did not record a turn start")
	}
	// The entry is consumed once so a replay cannot reuse it.
	if again := app.consumeTurnStartedAt("req-goal-1"); !again.IsZero() {
		t.Fatalf("turn start consumed twice: %v", again)
	}
	if unknown := app.consumeTurnStartedAt("req-unknown"); !unknown.IsZero() {
		t.Fatalf("unknown request returned a start time: %v", unknown)
	}
	// A terminal response without its own stamp inherits the recorded start.
	resp := &IMAgentResponse{}
	stampTurnElapsed(resp, started, started.Add(3200*time.Millisecond))
	if resp.ElapsedMS != 3200 {
		t.Fatalf("ElapsedMS = %d, want 3200", resp.ElapsedMS)
	}
}

func TestBackendInitiatedRoundReplayKeepsOriginalStart(t *testing.T) {
	app := &App{}
	original := time.Unix(1700000000, 0)
	app.turnStartedAt.Store("req-replay", original)
	app.emitAIAssistantStreamEvent("ai-assistant-foreground-round-started", AIAssistantStreamEvent{
		RequestID: "req-replay", SessionKey: "desktop-user", Text: "go",
	})
	// The pending round is re-announced once the frontend subscribes; that
	// replay must not restart the turn's clock.
	app.replayPendingForegroundRounds()
	got := app.consumeTurnStartedAt("req-replay")
	if !got.Equal(original) {
		t.Fatalf("replay replaced the recorded start: got %v want %v", got, original)
	}
}

func TestRememberTurnStartedAtPrunesAbandonedRounds(t *testing.T) {
	app := &App{}
	app.turnStartedAt.Store("req-stale", time.Now().Add(-(turnStartedAtTTL + time.Minute)))
	app.rememberTurnStartedAt("req-fresh")
	if _, ok := app.turnStartedAt.Load("req-stale"); ok {
		t.Fatal("abandoned round start was not pruned")
	}
	if _, ok := app.turnStartedAt.Load("req-fresh"); !ok {
		t.Fatal("fresh round start missing")
	}
	// An existing entry keeps its original time.
	first, _ := app.turnStartedAt.Load("req-fresh")
	app.rememberTurnStartedAt("req-fresh")
	second, _ := app.turnStartedAt.Load("req-fresh")
	if !first.(time.Time).Equal(second.(time.Time)) {
		t.Fatalf("repeated start overwrote the recorded time: %v -> %v", first, second)
	}
}

func TestTerminalFromResponseCarriesElapsed(t *testing.T) {
	resp := IMAgentResponse{
		SessionKey: "desktop-user", RequestID: "r1",
		InputTokens: 33200, OutputTokens: 1800, TotalTokens: 35000, ElapsedMS: 12400,
	}
	term := terminalFromResponse(resp)
	if term.ElapsedMS != 12400 {
		t.Fatalf("terminal elapsed = %d, want 12400", term.ElapsedMS)
	}
	raw, err := json.Marshal(term)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"elapsed_ms":12400`) {
		t.Fatalf("terminal json missing elapsed_ms: %s", raw)
	}
	// The terminal response event payload carries the same figure.
	ev, _ := viewerEventFromResponse("r1", &resp)
	if ev.Terminal == nil || ev.Terminal.ElapsedMS != 12400 {
		t.Fatalf("viewer event terminal elapsed = %+v", ev.Terminal)
	}
	if !strings.Contains(string(ev.Response), `"elapsed_ms":12400`) {
		t.Fatalf("viewer response json missing elapsed_ms: %s", ev.Response)
	}
}
