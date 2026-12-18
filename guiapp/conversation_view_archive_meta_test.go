package guiapp

import (
	"fmt"
	"testing"
)

func uiArchiveTestMessages(n int) []map[string]interface{} {
	messages := make([]map[string]interface{}, 0, n)
	for i := 0; i < n; i++ {
		messages = append(messages, map[string]interface{}{
			"id":      fmt.Sprintf("m%d", i),
			"role":    "user",
			"content": fmt.Sprintf("turn %d", i),
		})
	}
	return messages
}

func uiArchiveIDsOf(messages []map[string]interface{}) []string {
	ids := make([]string, len(messages))
	for i, message := range messages {
		id, _ := message["id"].(string)
		ids[i] = id
	}
	return ids
}

func assertIDsEqual(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("ids len = %d, want %d (got=%v want=%v)", len(got), len(want), got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("ids[%d] = %q, want %q (got=%v want=%v)", i, got[i], want[i], got, want)
		}
	}
}

func TestConversationViewArchiveMetadataWindowMatchesFullSplit(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	messages := uiArchiveTestMessages(130)
	// A pending unfinished-task card in the lookback band must stay hot, and a
	// project-scoped row in the archive must not count as a local archived row.
	messages[70]["unfinishedSlot"] = map[string]interface{}{"status": "pending"}
	messages[80]["sessionKey"] = "tab-other"
	messages[10]["sessionKey"] = "tab-archived"
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: messages}); err != nil {
		t.Fatal(err)
	}
	anyMessages := make([]interface{}, len(messages))
	for i, message := range messages {
		anyMessages[i] = message
	}
	wantHot, wantEarlier := splitConversationViewAny(anyMessages)
	wantEarlier = capConversationViewArchive(wantEarlier)
	wantArchive := make([]interface{}, 0, len(wantEarlier))
	for _, raw := range wantEarlier {
		if conversationViewIsLocal(raw) {
			wantArchive = append(wantArchive, raw)
		}
	}

	loaded, err := app.LoadAIAssistantUIState()
	if err != nil {
		t.Fatal(err)
	}
	assertIDsEqual(t, uiArchiveIDsOf(loaded.Messages), conversationViewIDs(wantHot))
	archived := app.LoadAIAssistantUIArchive()
	assertIDsEqual(t, uiArchiveIDsOf(archived), conversationViewIDs(wantArchive))
	if loaded.ArchivedCount != conversationViewLocalCount(wantEarlier) {
		t.Fatalf("archived count = %d, want %d", loaded.ArchivedCount, conversationViewLocalCount(wantEarlier))
	}
	for i, message := range archived {
		if message["content"] != wantArchive[i].(map[string]interface{})["content"] {
			t.Fatalf("archived[%d] content = %#v", i, message["content"])
		}
	}
	// The hot card survived with its extra field intact.
	foundCard := false
	for _, message := range loaded.Messages {
		if slot, ok := message["unfinishedSlot"].(map[string]interface{}); ok && len(slot) > 0 {
			foundCard = true
		}
	}
	if !foundCard {
		t.Fatal("pending unfinished-slot card was dropped from the hot tail")
	}
}

func TestConversationViewArchiveMetadataHotSavesAppendStably(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	total := uiArchiveTestMessages(45)
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: total}); err != nil {
		t.Fatal(err)
	}
	for step := 0; step < 6; step++ {
		loaded, err := app.LoadAIAssistantUIState()
		if err != nil {
			t.Fatal(err)
		}
		next := map[string]interface{}{
			"id":      fmt.Sprintf("m%d", len(total)),
			"role":    "user",
			"content": fmt.Sprintf("turn %d", len(total)),
		}
		total = append(total, next)
		loaded.Messages = append(loaded.Messages, next)
		if err := app.SaveAIAssistantUIState(loaded); err != nil {
			t.Fatal(err)
		}
		archived := app.LoadAIAssistantUIArchive()
		wantArchive := len(total) - conversationViewHotMessages
		if len(archived) != wantArchive {
			t.Fatalf("step %d archive = %d, want %d", step, len(archived), wantArchive)
		}
		if archived[len(archived)-1]["id"] != fmt.Sprintf("m%d", wantArchive-1) {
			t.Fatalf("step %d last archived = %v", step, archived[len(archived)-1]["id"])
		}
		reloaded, err := app.LoadAIAssistantUIState()
		if err != nil {
			t.Fatal(err)
		}
		if len(reloaded.Messages) != conversationViewHotMessages || reloaded.ArchivedCount != wantArchive {
			t.Fatalf("step %d hot=%d archivedCount=%d", step, len(reloaded.Messages), reloaded.ArchivedCount)
		}
		if store := app.aiAssistantUIStateDB; store != nil {
			if _, ok := store.messageSignatures[aiAssistantUIArchiveLocation]; ok {
				t.Fatal("full archive signature cache was retained in memory")
			}
		}
	}
	archived := app.LoadAIAssistantUIArchive()
	for position, message := range archived {
		if message["id"] != fmt.Sprintf("m%d", position) {
			t.Fatalf("archive[%d] = %v", position, message["id"])
		}
	}
}

func TestConversationViewArchiveMetadataRestoresCodingTimelineFromArchive(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	messages := uiArchiveTestMessages(45)
	timeline := []interface{}{map[string]interface{}{"step": "understand"}}
	messages[0]["codingTimeline"] = timeline
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: messages}); err != nil {
		t.Fatal(err)
	}
	// Re-send the archived first row without its timeline alongside no other
	// rows; it moves to the hot tail via the newer snapshot and must recover
	// the timeline from the archived copy.
	withoutTimeline := map[string]interface{}{
		"id":      "m0",
		"role":    "user",
		"content": "turn 0",
	}
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: []map[string]interface{}{withoutTimeline}}); err != nil {
		t.Fatal(err)
	}
	loaded, err := app.LoadAIAssistantUIState()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, message := range loaded.Messages {
		if message["id"] != "m0" {
			continue
		}
		found = true
		got := codingTimelineValue(message)
		if got == nil || len(got.([]interface{})) != 1 {
			t.Fatalf("restored timeline = %#v", got)
		}
	}
	if !found {
		t.Fatal("re-sent row m0 is missing from the hot tail")
	}
}

func TestConversationViewArchiveMetadataTrimsOldestRowsAndKeepsPositions(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	messages := uiArchiveTestMessages(conversationViewHotMessages + conversationViewArchiveMax + 15)
	firstArchived := len(messages) - conversationViewHotMessages - conversationViewArchiveMax
	messages[firstArchived+1]["reasoning"] = "kept-extra-field"
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: messages}); err != nil {
		t.Fatal(err)
	}
	archived := app.LoadAIAssistantUIArchive()
	if len(archived) != conversationViewArchiveMax {
		t.Fatalf("initial archive = %d, want %d", len(archived), conversationViewArchiveMax)
	}
	if archived[0]["id"] != fmt.Sprintf("m%d", firstArchived) {
		t.Fatalf("initial oldest archived = %v, want m%d", archived[0]["id"], firstArchived)
	}
	// One more turn pushes the oldest archived row out and shifts every
	// retained archive row one position earlier.
	loaded, err := app.LoadAIAssistantUIState()
	if err != nil {
		t.Fatal(err)
	}
	next := map[string]interface{}{
		"id":      fmt.Sprintf("m%d", len(messages)),
		"role":    "user",
		"content": fmt.Sprintf("turn %d", len(messages)),
	}
	loaded.Messages = append(loaded.Messages, next)
	if err := app.SaveAIAssistantUIState(loaded); err != nil {
		t.Fatal(err)
	}
	archived = app.LoadAIAssistantUIArchive()
	if len(archived) != conversationViewArchiveMax {
		t.Fatalf("archive after trim = %d", len(archived))
	}
	if archived[0]["id"] == fmt.Sprintf("m%d", firstArchived) {
		t.Fatal("oldest archived row was not trimmed")
	}
	for i, message := range archived {
		wantID := fmt.Sprintf("m%d", firstArchived+1+i)
		if message["id"] != wantID {
			t.Fatalf("archive[%d] = %v, want %s", i, message["id"], wantID)
		}
	}
	if archived[0]["reasoning"] != "kept-extra-field" {
		t.Fatalf("shifted row lost extra field: %#v", archived[0]["reasoning"])
	}
}

func TestConversationViewArchiveMetadataMovesArchivedRowsBackToHot(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	messages := uiArchiveTestMessages(45)
	messages[0]["reasoning"] = "archived-extra-field"
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: messages}); err != nil {
		t.Fatal(err)
	}
	// A short stored hot tail (the load path passes includeDisk=false) folds
	// every archive row back into the hot window.
	loadedHot, err := app.LoadAIAssistantUIState()
	if err != nil {
		t.Fatal(err)
	}
	hotTail := loadedHot.Messages[len(loadedHot.Messages)-3:]
	aiAssistantUIStateMu.Lock()
	state := AIAssistantUIState{Messages: append([]map[string]interface{}(nil), hotTail...)}
	err = app.windowAIAssistantUIStateLocked(&state, false)
	aiAssistantUIStateMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Messages) != 8 {
		t.Fatalf("windowed hot = %d, want 8", len(state.Messages))
	}
	archived := app.LoadAIAssistantUIArchive()
	if len(archived) != 0 {
		t.Fatalf("archive after fold = %d", len(archived))
	}
	loaded, err := app.LoadAIAssistantUIState()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 8 || loaded.ArchivedCount != 0 {
		t.Fatalf("loaded hot=%d archived=%d", len(loaded.Messages), loaded.ArchivedCount)
	}
	if loaded.Messages[0]["id"] != "m0" || loaded.Messages[0]["reasoning"] != "archived-extra-field" {
		t.Fatalf("moved row = %#v", loaded.Messages[0])
	}
}

func TestConversationViewArchiveMetadataKeepsPendingConfirmationHot(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	messages := uiArchiveTestMessages(45)
	messages[3]["confirmation"] = map[string]interface{}{"status": "pending", "title": "run?"}
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: messages}); err != nil {
		t.Fatal(err)
	}
	loaded, err := app.LoadAIAssistantUIState()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != 42 || loaded.ArchivedCount != 3 {
		t.Fatalf("hot=%d archived=%d, want 42/3", len(loaded.Messages), loaded.ArchivedCount)
	}
	if loaded.Messages[0]["id"] != "m3" {
		t.Fatalf("hot starts at %v, want m3", loaded.Messages[0]["id"])
	}
	confirmation, _ := loaded.Messages[0]["confirmation"].(map[string]interface{})
	if confirmation["status"] != "pending" {
		t.Fatalf("moved confirmation = %#v", loaded.Messages[0]["confirmation"])
	}
}

func TestConversationViewArchiveMetadataHotMergePreservesCodingTimeline(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	messages := uiArchiveTestMessages(45)
	timeline := []interface{}{map[string]interface{}{"step": "verify"}}
	messages[44]["codingTimeline"] = timeline
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: messages}); err != nil {
		t.Fatal(err)
	}
	// Re-save only the last row without its timeline; merging with the stored
	// hot tail must restore the previous timeline for the same id.
	stripped := map[string]interface{}{
		"id":      "m44",
		"role":    "user",
		"content": "turn 44",
	}
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: []map[string]interface{}{stripped}}); err != nil {
		t.Fatal(err)
	}
	loaded, err := app.LoadAIAssistantUIState()
	if err != nil {
		t.Fatal(err)
	}
	last := loaded.Messages[len(loaded.Messages)-1]
	if last["id"] != "m44" {
		t.Fatalf("last hot id = %v", last["id"])
	}
	got := codingTimelineValue(last)
	if got == nil || len(got.([]interface{})) != 1 {
		t.Fatalf("timeline after hot merge = %#v", got)
	}
}

func TestConversationViewArchiveMetadataArbitraryReorderKeepsFields(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	messages := uiArchiveTestMessages(45)
	messages[3]["reasoning"] = "m3-extra"
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: messages}); err != nil {
		t.Fatal(err)
	}
	// Re-sending an archived row in the middle makes the retained archive
	// positions shift by mixed deltas (the fallback reorder path).
	resent := map[string]interface{}{"id": "m2", "role": "user", "content": "turn 2"}
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: []map[string]interface{}{resent}}); err != nil {
		t.Fatal(err)
	}
	archived := app.LoadAIAssistantUIArchive()
	assertIDsEqual(t, uiArchiveIDsOf(archived), []string{"m0", "m1", "m3", "m4", "m5"})
	if archived[2]["reasoning"] != "m3-extra" {
		t.Fatalf("reordered row lost extra field: %#v", archived[2]["reasoning"])
	}
	loaded, err := app.LoadAIAssistantUIState()
	if err != nil {
		t.Fatal(err)
	}
	last := loaded.Messages[len(loaded.Messages)-1]
	if last["id"] != "m2" || last["content"] != "turn 2" {
		t.Fatalf("resent row = %#v", last)
	}
}
