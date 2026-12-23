package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

func TestBotEventsHandlerStreamsInitialAndLiveConversationEvents(t *testing.T) {
	settings := &botSettingsMem{}
	svc := botmgmt.NewService(settings)
	ctx := context.Background()
	tenantID := "default"
	userID := "alice"

	// Seed a grant and bot so user access is enabled.
	recJSON := `{"grants":[{"id":"g1","scope":"user","target_id":"alice"}],"bots":[{"id":"bot_1","name":"Alpha","instance_id":"inst_1","owner_user_id":"alice","desktop_mode":"none"}]}`
	if err := settings.Set(ctx, botmgmt.SettingsKey, recJSON); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/bots/events", BotEventsHandler(svc, convAuth{"tok-alice": userID}))
	server := httptest.NewServer(mux)
	defer server.Close()

	// Unauthenticated request returns 401.
	resp401, err := server.Client().Get(server.URL + "/api/v1/bots/events")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp401.Body.Close()
	if resp401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", resp401.StatusCode)
	}

	streamCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, server.URL+"/api/v1/bots/events?bot_id=bot_1&include_runs=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok-alice")
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}

	type sseEvent struct {
		name string
		data string
	}
	events := make(chan sseEvent, 16)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		var curName string
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "event: ") {
				curName = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				events <- sseEvent{name: curName, data: strings.TrimPrefix(line, "data: ")}
				curName = ""
			}
		}
		close(events)
	}()

	gotReady := false
	gotOverview := false
	gotFeatures := false
	deadline := time.After(3 * time.Second)
	for !(gotReady && gotOverview && gotFeatures) {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("SSE stream closed before initial events")
			}
			switch ev.name {
			case "ready":
				gotReady = true
			case "overview":
				gotOverview = true
			case "features":
				gotFeatures = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for initial events (ready=%v overview=%v features=%v)", gotReady, gotOverview, gotFeatures)
		}
	}

	// Write a live conversation message and verify SSE pushes it immediately.
	_, err = svc.SaveConversation(ctx, tenantID, userID, "cli-1", []botmgmt.ConversationWrite{
		{
			BotID: "bot_1",
			ID:    "m1",
			Kind:  "message",
			Data:  json.RawMessage(`{"role":"user","text":"hello sse"}`),
		},
	})
	if err != nil {
		t.Fatalf("SaveConversation: %v", err)
	}

	gotConv := false
	deadline2 := time.After(3 * time.Second)
	for !gotConv {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("SSE stream closed before live conversation event")
			}
			if ev.name == "conversation" && strings.Contains(ev.data, "hello sse") {
				gotConv = true
			}
		case <-deadline2:
			t.Fatal("timed out waiting for live SSE conversation event")
		}
	}
}

func TestParseBotEventIDsDeduplicatesAndCaps(t *testing.T) {
	got := parseBotEventIDs("bot_1", "bot_2, bot_1, , bot_3,bot_4,bot_5,bot_6,bot_7,bot_8,bot_9")
	if len(got) != botEventsMaxBotIDs {
		t.Fatalf("len(got) = %d, want %d (%v)", len(got), botEventsMaxBotIDs, got)
	}
	if got[0] != "bot_1" || got[1] != "bot_2" || got[7] != "bot_8" {
		t.Fatalf("unexpected bot_ids order: %v", got)
	}
}
