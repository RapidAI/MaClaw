package guiapp

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestConversationStorageKeyBaseIDKeepsHashInMessageIDs(t *testing.T) {
	if id, ok := conversationStorageKeyBaseID("id:msg#123"); !ok || id != "msg#123" {
		t.Fatalf("base id with hash = %q ok=%v, want msg#123", id, ok)
	}
	if id, ok := conversationStorageKeyBaseID("id:msg#123#dup:2"); !ok || id != "msg#123" {
		t.Fatalf("duplicate base id = %q ok=%v, want msg#123", id, ok)
	}
	if _, ok := conversationStorageKeyBaseID("anon:abc"); ok {
		t.Fatal("anonymous key was reported as an id key")
	}
}

func TestClearLegacySessionAdvancesVersionedEmptyState(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const tabID = "tab-clear-legacy"
	raw, err := json.Marshal([]interface{}{
		map[string]interface{}{"id": "old", "role": "user", "content": "old turn"},
	})
	if err != nil {
		t.Fatal(err)
	}
	persist := app.ensureProjectTabSessionPersist()
	now := time.Now().UTC().Format(time.RFC3339)
	if err := persist.withSessionDB(func(db *sql.DB) error {
		_, err := db.Exec(`INSERT INTO tab_sessions(tab_id, project_path, working_dir, conversation_json, conversation_count, conversation_cleared_at, scroll_top, input_text, created_at, last_active_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			tabID, "", "", string(raw), 1, 0, 0, "", now, now, time.Now().UnixNano())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := persist.ClearSessionConversation(tabID); err != nil {
		t.Fatal(err)
	}
	version, err := persist.ConversationVersion(tabID)
	if err != nil {
		t.Fatal(err)
	}
	if version <= 0 {
		t.Fatalf("clear legacy session version = %d, want > 0", version)
	}
	session, err := persist.LoadSession(tabID)
	if err != nil || session == nil || len(session.Conversation) != 0 || session.ConversationClearedAt == 0 {
		t.Fatalf("cleared legacy session = %+v err=%v", session, err)
	}
}

func TestSyncProjectTabConversationVersionedIncrementalLifecycle(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const tabID = "tab-sync-lifecycle"
	conversation := make([]interface{}, 0, 45)
	for i := 0; i < 45; i++ {
		message := map[string]interface{}{
			"id":        fmt.Sprintf("p%d", i),
			"role":      "user",
			"content":   fmt.Sprintf("turn %d", i),
			"timestamp": i + 1,
		}
		if i == 0 {
			message["role"] = "assistant"
			message["codingTimeline"] = []interface{}{map[string]interface{}{"id": "search-1", "kind": "progress"}}
		}
		conversation = append(conversation, message)
	}
	app.SaveProjectTabConversation(tabID, conversation)
	initial := app.LoadProjectTabConversationVersioned(tabID)
	version, ok := initial["version"].(int64)
	if !ok || version <= 0 {
		t.Fatalf("initial version = %#v", initial["version"])
	}
	initialMessages, _ := initial["messages"].([]interface{})
	if len(initialMessages) != conversationViewHotMessages {
		t.Fatalf("initial hot len = %d, want %d", len(initialMessages), conversationViewHotMessages)
	}
	if count, _ := initial["archive_count"].(int); count != 5 {
		t.Fatalf("initial archive count = %#v, want 5", initial["archive_count"])
	}

	manifest := make([]string, 0, 46)
	for i := 0; i < 46; i++ {
		manifest = append(manifest, fmt.Sprintf("p%d", i))
	}
	appended := map[string]interface{}{
		"id":        "p45",
		"role":      "assistant",
		"content":   "new turn",
		"timestamp": 46,
	}
	response := app.SyncProjectTabConversation(tabID, version, manifest, []interface{}{appended}, false)
	if okValue, _ := response["ok"].(bool); !okValue {
		t.Fatalf("incremental sync failed: %#v", response)
	}
	nextVersion, _ := response["version"].(int64)
	if nextVersion != version+1 {
		t.Fatalf("version after one sync = %d, want %d", nextVersion, version+1)
	}
	if count, _ := response["archive_count"].(int); count != 6 {
		t.Fatalf("archive count after p45 = %d, want 6", count)
	}
	hot := app.LoadProjectTabConversation(tabID)
	if len(hot) != conversationViewHotMessages || conversationMessageID(hot[len(hot)-1]) != "p45" {
		t.Fatalf("hot after sync = %d messages, last=%q", len(hot), conversationMessageID(hot[len(hot)-1]))
	}
	archive := app.LoadProjectTabConversationArchive(tabID)
	if len(archive) != 6 || conversationMessageID(archive[0]) != "p0" || conversationMessageID(archive[5]) != "p5" {
		t.Fatalf("archive after sync = %#v", conversationViewIDs(archive))
	}

	// Updating only the tail sends one upsert and keeps the rest of the
	// transcript/payload rows untouched.
	appended["content"] = "new turn updated"
	response = app.SyncProjectTabConversation(tabID, nextVersion, manifest, []interface{}{appended}, false)
	if okValue, _ := response["ok"].(bool); !okValue {
		t.Fatalf("tail update failed: %#v", response)
	}
	tailVersion, _ := response["version"].(int64)
	if tailVersion != nextVersion+1 {
		t.Fatalf("version after tail update = %d, want %d", tailVersion, nextVersion+1)
	}
	hot = app.LoadProjectTabConversation(tabID)
	if got := conversationContentList(hot); got[len(got)-1] != "new turn updated" {
		t.Fatalf("tail content after update = %#v", got[len(got)-1])
	}

	// A stale base version is rejected with the canonical hot snapshot.
	conflict := app.SyncProjectTabConversation(tabID, nextVersion, manifest, nil, false)
	if conflictValue, _ := conflict["conflict"].(bool); !conflictValue {
		t.Fatalf("stale base did not conflict: %#v", conflict)
	}
	conflictMessages, _ := conflict["messages"].([]interface{})
	if len(conflictMessages) != conversationViewHotMessages {
		t.Fatalf("conflict snapshot len = %d, want %d", len(conflictMessages), conversationViewHotMessages)
	}

	// Explicit clear advances the version and fences stale snapshots.
	cleared := app.SyncProjectTabConversation(tabID, 0, nil, nil, true)
	if okValue, _ := cleared["ok"].(bool); !okValue {
		t.Fatalf("clear failed: %#v", cleared)
	}
	clearVersion, _ := cleared["version"].(int64)
	if clearVersion <= tailVersion {
		t.Fatalf("clear version = %d, want > %d", clearVersion, tailVersion)
	}
	if count := app.ConversationViewArchiveCount("tab:" + tabID); count != 0 {
		t.Fatalf("archive count after clear = %d, want 0", count)
	}
	stale := app.SyncProjectTabConversation(tabID, tailVersion, manifest, []interface{}{appended}, false)
	if conflictValue, _ := stale["conflict"].(bool); !conflictValue {
		t.Fatalf("stale snapshot after clear did not conflict: %#v", stale)
	}
	if staleVersion, _ := stale["version"].(int64); staleVersion != clearVersion {
		t.Fatalf("stale snapshot conflict version = %d, want clear version %d", staleVersion, clearVersion)
	}
	if staleMessages, _ := stale["messages"].([]interface{}); len(staleMessages) != 0 {
		t.Fatalf("stale snapshot conflict leaked messages: %#v", staleMessages)
	}
	if got := app.LoadProjectTabConversation(tabID); len(got) != 0 {
		t.Fatalf("cleared tab resurrected %d messages", len(got))
	}
}

func TestSyncProjectTabConversationRestoresArchivedTimelineWithoutFullSnapshot(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const tabID = "tab-sync-timeline"
	timeline := []interface{}{map[string]interface{}{"id": "search-1", "kind": "progress"}}
	conversation := make([]interface{}, 0, 45)
	for i := 0; i < 45; i++ {
		message := map[string]interface{}{
			"id":        fmt.Sprintf("p%d", i),
			"role":      "user",
			"content":   fmt.Sprintf("turn %d", i),
			"timestamp": i + 1,
		}
		if i == 0 {
			message["role"] = "assistant"
			message["codingTimeline"] = timeline
		}
		conversation = append(conversation, message)
	}
	app.SaveProjectTabConversation(tabID, conversation)
	loaded := app.LoadProjectTabConversationVersioned(tabID)
	version, _ := loaded["version"].(int64)
	manifest := make([]string, 0, 45)
	for i := 0; i < 45; i++ {
		manifest = append(manifest, fmt.Sprintf("p%d", i))
	}
	// The client snapshot lost the archived turn's coding timeline; only that
	// one thin payload is sent, while the archive still holds the original.
	thinP0 := map[string]interface{}{
		"id":        "p0",
		"role":      "assistant",
		"content":   "turn 0",
		"timestamp": 1,
	}
	response := app.SyncProjectTabConversation(tabID, version, manifest, []interface{}{thinP0}, false)
	if okValue, _ := response["ok"].(bool); !okValue {
		t.Fatalf("timeline sync failed: %#v", response)
	}
	archive := app.LoadProjectTabConversationArchive(tabID)
	if len(archive) == 0 || firstCodingTimelineID(archive[0]) != "search-1" {
		t.Fatalf("archive timeline after incremental sync = %#v", archive)
	}
}

func TestSyncProjectTabConversationMigratesLegacyJSONWithUnchangedManifest(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const tabID = "tab-sync-legacy-json"
	legacy := []interface{}{
		map[string]interface{}{"id": "u1", "role": "user", "content": "legacy question", "timestamp": 1},
		map[string]interface{}{"id": "a1", "role": "assistant", "content": "legacy answer", "timestamp": 2},
	}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	persist := app.ensureProjectTabSessionPersist()
	now := time.Now().UTC().Format(time.RFC3339)
	if err := persist.withSessionDB(func(db *sql.DB) error {
		_, err := db.Exec(`INSERT INTO tab_sessions(tab_id, project_path, working_dir, conversation_json, conversation_count, conversation_cleared_at, scroll_top, input_text, created_at, last_active_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			tabID, "", "", string(raw), len(legacy), 0, 0, "", now, now, time.Now().UnixNano())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	loaded := app.LoadProjectTabConversationVersioned(tabID)
	if version, _ := loaded["version"].(int64); version != 0 {
		t.Fatalf("legacy JSON version = %#v, want 0", loaded["version"])
	}
	// The client has the same two messages it loaded, so the delta carries no
	// upserts; the backend must resolve both payloads from the legacy row.
	response := app.SyncProjectTabConversation(tabID, 0, []string{"u1", "a1"}, nil, false)
	if okValue, _ := response["ok"].(bool); !okValue {
		t.Fatalf("legacy unchanged-manifest sync failed: %#v", response)
	}
	version, _ := response["version"].(int64)
	if version <= 0 {
		t.Fatalf("migrated legacy version = %d, want > 0", version)
	}
	got := app.LoadProjectTabConversation(tabID)
	if len(got) != 2 || conversationMessageID(got[0]) != "u1" || conversationMessageID(got[1]) != "a1" {
		t.Fatalf("migrated legacy conversation = %#v", got)
	}
	var conversationJSON string
	if err := persist.withSessionDB(func(db *sql.DB) error {
		return db.QueryRow(`SELECT conversation_json FROM tab_sessions WHERE tab_id = ?`, tabID).Scan(&conversationJSON)
	}); err != nil {
		t.Fatal(err)
	}
	if conversationJSON != "[]" {
		t.Fatalf("legacy conversation_json after migration = %q, want []", conversationJSON)
	}
}

func TestLoadProjectTabConversationVersionedKeepsWideHotWindowStable(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const tabID = "tab-sync-wide-hot"
	conversation := make([]interface{}, 0, 45)
	for i := 0; i < 45; i++ {
		message := map[string]interface{}{
			"id":        fmt.Sprintf("p%d", i),
			"role":      "user",
			"content":   fmt.Sprintf("turn %d", i),
			"timestamp": i + 1,
		}
		if i == 4 {
			message["unfinishedSlot"] = map[string]interface{}{"status": "interrupted"}
		}
		conversation = append(conversation, message)
	}
	app.SaveProjectTabConversation(tabID, conversation)
	first := app.LoadProjectTabConversationVersioned(tabID)
	messages, _ := first["messages"].([]interface{})
	if len(messages) != 41 {
		t.Fatalf("wide hot window len = %d, want 41", len(messages))
	}
	firstVersion, _ := first["version"].(int64)
	second := app.LoadProjectTabConversationVersioned(tabID)
	secondVersion, _ := second["version"].(int64)
	if secondVersion != firstVersion {
		t.Fatalf("read-only versioned load changed version from %d to %d", firstVersion, secondVersion)
	}
	secondMessages, _ := second["messages"].([]interface{})
	if len(secondMessages) != 41 {
		t.Fatalf("second wide hot window len = %d, want 41", len(secondMessages))
	}
}

func TestLoadProjectTabConversationVersionedFoldsUnwindowedSessionState(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const tabID = "tab-versioned-unfolded"
	persist := app.ensureProjectTabSessionPersist()
	conversation := make([]interface{}, 0, 45)
	for i := 0; i < 45; i++ {
		conversation = append(conversation, map[string]interface{}{
			"id":        fmt.Sprintf("u%d", i),
			"role":      "user",
			"content":   fmt.Sprintf("turn %d", i),
			"timestamp": i + 1,
		})
	}
	if err := persist.SaveSession(&TabSessionData{
		TabID:        tabID,
		Conversation: conversation,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	loaded := app.LoadProjectTabConversationVersioned(tabID)
	messages, _ := loaded["messages"].([]interface{})
	if len(messages) != conversationViewHotMessages {
		t.Fatalf("unwindowed versioned load len = %d, want %d", len(messages), conversationViewHotMessages)
	}
	if count, _ := loaded["archive_count"].(int); count != 5 {
		t.Fatalf("unwindowed archive count = %#v, want 5", loaded["archive_count"])
	}
	firstVersion, _ := loaded["version"].(int64)
	again := app.LoadProjectTabConversationVersioned(tabID)
	againMessages, _ := again["messages"].([]interface{})
	if len(againMessages) != conversationViewHotMessages {
		t.Fatalf("repeat load len = %d, want %d", len(againMessages), conversationViewHotMessages)
	}
	if againVersion, _ := again["version"].(int64); againVersion != firstVersion {
		t.Fatalf("repeat load changed version from %d to %d", firstVersion, againVersion)
	}
}

func TestLoadProjectTabConversationVersionedNewSessionStartsVersionedAndSyncApplies(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const tabID = "tab-sync-legacy"
	// CreateProjectTabSession persists metadata and an empty normalized state.
	app.CreateProjectTabSession(tabID, "D:/tasks/tab-sync-new")
	loaded := app.LoadProjectTabConversationVersioned(tabID)
	baseVersion, _ := loaded["version"].(int64)
	if loaded["version"] == nil {
		t.Fatalf("missing initial version: %#v", loaded)
	}
	message := map[string]interface{}{"id": "m1", "role": "user", "content": "first"}
	response := app.SyncProjectTabConversation(tabID, baseVersion, []string{"m1"}, []interface{}{message}, false)
	if okValue, _ := response["ok"].(bool); !okValue {
		t.Fatalf("initial sync failed: %#v", response)
	}
	version, _ := response["version"].(int64)
	if version != baseVersion+1 {
		t.Fatalf("version after sync = %d, want %d", version, baseVersion+1)
	}
	got := app.LoadProjectTabConversation(tabID)
	if len(got) != 1 || conversationMessageID(got[0]) != "m1" {
		t.Fatalf("migrated conversation = %#v", got)
	}
}
