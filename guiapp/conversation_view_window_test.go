package guiapp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSplitConversationViewKeepsAUserTurnAndOpenCard(t *testing.T) {
	messages := make([]interface{}, 0, 50)
	for i := 0; i < 50; i++ {
		messages = append(messages, map[string]interface{}{
			"id":   fmt.Sprintf("m%d", i),
			"role": "user",
		})
	}
	hot, earlier := splitConversationViewAny(messages)
	if len(hot) != conversationViewHotMessages || len(earlier) != 10 {
		t.Fatalf("hot=%d earlier=%d", len(hot), len(earlier))
	}

	// The cut lands on an assistant row. Walk back to the user row that owns it.
	paired := []interface{}{
		map[string]interface{}{"id": "u", "role": "user"},
		map[string]interface{}{"id": "a", "role": "assistant"},
	}
	for i := 0; i < conversationViewHotMessages-1; i++ {
		paired = append(paired, map[string]interface{}{"id": fmt.Sprintf("x%d", i), "role": "user"})
	}
	hot, earlier = splitConversationViewAny(paired)
	if len(earlier) != 0 || len(hot) != len(paired) {
		t.Fatalf("turn align hot=%d earlier=%d total=%d", len(hot), len(earlier), len(paired))
	}

	withCard := make([]interface{}, 0, conversationViewHotMessages+8)
	for i := 0; i < conversationViewHotMessages+8; i++ {
		message := map[string]interface{}{"id": fmt.Sprintf("c%d", i), "role": "user"}
		if i == conversationViewHotMessages+8-conversationViewHotMessages-4 {
			message["unfinishedSlot"] = map[string]interface{}{"status": "interrupted"}
		}
		withCard = append(withCard, message)
	}
	hot, earlier = splitConversationViewAny(withCard)
	if conversationMessageID(hot[0]) != "c4" {
		t.Fatalf("open card was archived, hot starts at %s", conversationMessageID(hot[0]))
	}
	if len(earlier) != 4 {
		t.Fatalf("earlier=%d, want 4", len(earlier))
	}
}

func TestSavingTheHotTailKeepsTheUIArchive(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	messages := make([]map[string]interface{}, 0, 45)
	for i := 0; i < 45; i++ {
		messages = append(messages, map[string]interface{}{
			"id":      fmt.Sprintf("m%d", i),
			"role":    "user",
			"content": fmt.Sprintf("turn %d", i),
		})
	}
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: messages}); err != nil {
		t.Fatal(err)
	}
	loaded, err := app.LoadAIAssistantUIState()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Messages) != conversationViewHotMessages {
		t.Fatalf("hot=%d", len(loaded.Messages))
	}
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: loaded.Messages}); err != nil {
		t.Fatal(err)
	}
	archived := app.LoadAIAssistantUIArchive()
	if len(archived) != 5 || archived[0]["id"] != "m0" || archived[4]["id"] != "m4" {
		t.Fatalf("archive=%v", conversationViewIDs(mapsToAny(archived)))
	}
	if err := app.ClearAIAssistantUIState(); err != nil {
		t.Fatal(err)
	}
	if again := app.LoadAIAssistantUIArchive(); len(again) != 0 {
		t.Fatalf("clear left %d archived messages", len(again))
	}
	if _, err := os.Stat(app.aiAssistantUIArchivePath()); !os.IsNotExist(err) {
		t.Fatalf("archive file still present: %v", err)
	}
}

func TestProjectTabConversationArchivesThePrefix(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	conversation := make([]interface{}, 0, 45)
	for i := 0; i < 45; i++ {
		conversation = append(conversation, map[string]interface{}{
			"id":      fmt.Sprintf("p%d", i),
			"role":    "user",
			"content": fmt.Sprintf("project %d", i),
		})
	}
	app.SaveProjectTabConversation("tab-window", conversation)
	loaded := app.LoadProjectTabConversation("tab-window")
	if len(loaded) != conversationViewHotMessages {
		t.Fatalf("loaded=%d", len(loaded))
	}
	if conversationMessageID(loaded[0]) != "p5" {
		t.Fatalf("hot starts at %s", conversationMessageID(loaded[0]))
	}
	archived := app.LoadProjectTabConversationArchive("tab-window")
	if len(archived) != 5 || conversationMessageID(archived[0]) != "p0" {
		t.Fatalf("archive=%v", conversationViewIDs(archived))
	}
	if app.ConversationViewArchiveCount("tab:tab-window") != 5 {
		t.Fatalf("count=%d", app.ConversationViewArchiveCount("tab:tab-window"))
	}
	// A later save of only the hot tail must not drop the archive.
	app.SaveProjectTabConversation("tab-window", loaded)
	if again := app.LoadProjectTabConversationArchive("tab-window"); len(again) != 5 {
		t.Fatalf("resave archive=%d", len(again))
	}
	app.SaveProjectTabConversation("tab-window", nil)
	if leftover := app.LoadProjectTabConversationArchive("tab-window"); len(leftover) != 0 {
		t.Fatalf("clear left %d", len(leftover))
	}
}

func TestProjectTabArchiveKeepsFullBodyForCompactedRows(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	conversation := make([]interface{}, 0, 45)
	for i := 0; i < 45; i++ {
		row := map[string]interface{}{
			"id":      fmt.Sprintf("q%d", i),
			"role":    "user",
			"content": fmt.Sprintf("project %d", i),
		}
		if i == 0 {
			row["role"] = "assistant"
			row["content"] = "完整过程\n\n<!--maclaw-tool:run_command-->\n\n完成。"
			row["reasoning"] = "完整思考"
			row["toolCalls"] = []interface{}{map[string]interface{}{"id": "c1", "name": "run_command", "detail": "go test ./..."}}
		}
		conversation = append(conversation, row)
	}
	app.SaveProjectTabConversation("tab-compact", conversation)

	// The frontend compacts q0 and saves the same list again: same ids, the
	// old row replaced by its terminal answer.
	compacted := make([]interface{}, len(conversation))
	copy(compacted, conversation)
	compacted[0] = map[string]interface{}{
		"id":               "q0",
		"role":             "assistant",
		"content":          "",
		"resultText":       "完成。",
		"compactedToolTurn": true,
	}
	app.SaveProjectTabConversation("tab-compact", compacted)

	archived := app.LoadProjectTabConversationArchive("tab-compact")
	var archivedQ0 map[string]interface{}
	for _, raw := range archived {
		if conversationMessageID(raw) == "q0" {
			archivedQ0 = raw.(map[string]interface{})
		}
	}
	if archivedQ0 == nil {
		t.Fatal("q0 left the tab archive")
	}
	if archivedQ0["content"] != conversation[0].(map[string]interface{})["content"] || archivedQ0["reasoning"] != "完整思考" {
		t.Fatalf("archived q0 was overwritten by the compacted copy: %#v", archivedQ0)
	}
	// The hot tail keeps the compacted copy.
	hot := app.LoadProjectTabConversation("tab-compact")
	for _, raw := range hot {
		if conversationMessageID(raw) != "q0" {
			continue
		}
		mapped := raw.(map[string]interface{})
		if mapped["content"] != "" || mapped["compactedToolTurn"] != true {
			t.Fatalf("hot q0 = %#v", mapped)
		}
	}
	// The detail binding resolves the archived full body.
	detail := app.LoadAIAssistantUIMessageDetail("tab:tab-compact", "q0")
	if detail == nil || detail["content"] != conversation[0].(map[string]interface{})["content"] {
		t.Fatalf("tab detail binding returned %#v", detail)
	}
	if app.LoadAIAssistantUIMessageDetail("tab:tab-compact", "missing") != nil {
		t.Fatal("missing tab id resolved")
	}
}

func TestDesktopArchiveKeepsFullBodyForCompactedRows(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	messages := uiArchiveTestMessages(45)
	messages[0]["role"] = "assistant"
	messages[0]["content"] = "完整过程\n\n<!--maclaw-tool:run_command-->\n\n完成。"
	messages[0]["reasoning"] = "完整思考"
	messages[0]["toolCalls"] = []interface{}{map[string]interface{}{"id": "c1", "name": "run_command", "detail": "go test ./..."}}
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: messages}); err != nil {
		t.Fatal(err)
	}
	// The frontend compacts m0 and saves the same list again.
	compacted := make([]map[string]interface{}, len(messages))
	copy(compacted, messages)
	compacted[0] = map[string]interface{}{
		"id":                "m0",
		"role":              "assistant",
		"content":           "",
		"resultText":        "完成。",
		"compactedToolTurn": true,
	}
	if err := app.SaveAIAssistantUIState(AIAssistantUIState{Messages: compacted}); err != nil {
		t.Fatal(err)
	}

	archived := app.LoadAIAssistantUIArchive()
	var archivedM0 map[string]interface{}
	for _, message := range archived {
		if message["id"] == "m0" {
			archivedM0 = message
		}
	}
	if archivedM0 == nil {
		t.Fatal("m0 left the archive")
	}
	if archivedM0["content"] != messages[0]["content"] || archivedM0["reasoning"] != messages[0]["reasoning"] {
		t.Fatalf("archived m0 was overwritten by the compacted copy: %#v", archivedM0)
	}
	detail := app.LoadAIAssistantUIMessageDetail("desktop", "m0")
	if detail == nil || detail["content"] != messages[0]["content"] {
		t.Fatalf("desktop detail binding returned %#v", detail)
	}
	if detail["compactedToolTurn"] == true {
		t.Fatal("desktop detail binding returned the compacted copy")
	}
	if app.LoadAIAssistantUIMessageDetail("desktop", "missing") != nil {
		t.Fatal("missing desktop id resolved")
	}
}

func TestConversationViewArchiveCountReadsStampedCountAndFallsBack(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	rows := []interface{}{
		map[string]interface{}{"id": "a", "role": "user", "content": "x", "sessionKey": "desktop-user"},
		map[string]interface{}{"id": "b", "role": "user", "content": "y", "sessionKey": "tab-1"},
	}
	// A desktop archive written before the count metadata existed must still
	// report the local rows, not 0.
	legacy, err := json.Marshal(conversationViewArchiveDocument{Messages: rows})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(app.aiAssistantUIArchivePath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(app.aiAssistantUIArchivePath(), legacy, 0o644); err != nil {
		t.Fatal(err)
	}
	if count := app.ConversationViewArchiveCount("desktop"); count != 1 {
		t.Fatalf("legacy desktop count=%d", count)
	}
	// A current write stamps the count; the endpoint reports it as before.
	if err := app.writeAIAssistantUIArchiveLocked(rows); err != nil {
		t.Fatal(err)
	}
	if count := app.ConversationViewArchiveCount("desktop"); count != 1 {
		t.Fatalf("stamped desktop count=%d", count)
	}

	// Tab archives fall back the same way, then report the stamped count.
	persist := app.ensureProjectTabSessionPersist()
	path, err := persist.conversationViewArchivePath("tab-count")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, legacy, 0o644); err != nil {
		t.Fatal(err)
	}
	if count := app.ConversationViewArchiveCount("tab:tab-count"); count != 2 {
		t.Fatalf("legacy tab count=%d", count)
	}
	if err := persist.SaveConversationViewArchive("tab-count", rows); err != nil {
		t.Fatal(err)
	}
	if count := app.ConversationViewArchiveCount("tab:tab-count"); count != 2 {
		t.Fatalf("stamped tab count=%d", count)
	}
}

func TestTabMessageDetailFallsBackToPreservedHotRowForCompactedTurn(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	tabID := "tab-hot-compacted"
	full := map[string]interface{}{
		"id":        "m-hot",
		"role":      "assistant",
		"content":   "完整回复正文",
		"reasoning": "完整思考过程",
	}
	app.SaveProjectTabConversation(tabID, []interface{}{full})
	// Frontend compacts the row while it is still inside the hot window.
	compacted := map[string]interface{}{
		"id":                "m-hot",
		"role":              "assistant",
		"content":           "",
		"resultText":        "完整回复正文",
		"compactedToolTurn": true,
	}
	app.SaveProjectTabConversation(tabID, []interface{}{compacted})
	detail := app.LoadAIAssistantUIMessageDetail("tab:"+tabID, "m-hot")
	if detail == nil || detail["content"] != "完整回复正文" || detail["reasoning"] != "完整思考过程" {
		t.Fatalf("expected preserved hot full body, got %#v", detail)
	}
}
