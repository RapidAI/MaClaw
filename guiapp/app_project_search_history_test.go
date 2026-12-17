package guiapp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
)

func TestForkRecentTaskReturnsAfterConversationCopy(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.CreateRecentTask("Forked history is available immediately")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}

	mgr := NewRemoteSessionManager(app)
	hubClient := NewRemoteHubClient(app, mgr)
	handler := &IMMessageHandler{memory: app.ensureConversationMemory()}
	hubClient.imHandler = handler
	mgr.SetHubClient(hubClient)
	app.remoteSessions = mgr

	handler.memory.Save(projectSessionOwnerID(source.ProjectPath), []agent.ConversationEntry{
		{Role: "user", Content: "show my previous conversation"},
		{Role: "assistant", Content: "Here is the restored answer."},
	})

	forked := app.ForkRecentTask(source.ProjectPath)
	if forked.ProjectPath == "" || forked.ProjectPath == source.ProjectPath {
		t.Fatalf("ForkRecentTask ProjectPath = %q, source = %q", forked.ProjectPath, source.ProjectPath)
	}

	history := app.LoadProjectConversationHistory(forked.ProjectPath)
	if len(history) != 2 {
		t.Fatalf("LoadProjectConversationHistory(%q) len = %d, want 2", forked.ProjectPath, len(history))
	}
	if history[0].Role != "user" || history[0].Content != "show my previous conversation" {
		t.Fatalf("history[0] = %+v, want copied user message", history[0])
	}
	if history[1].Role != "assistant" || history[1].Content != "Here is the restored answer." {
		t.Fatalf("history[1] = %+v, want copied assistant message", history[1])
	}
}

func TestSaveCurrentChatAsTaskCopiesMainConversation(t *testing.T) {
	app := newProjectSearchTestApp(t)
	mgr := NewRemoteSessionManager(app)
	hubClient := NewRemoteHubClient(app, mgr)
	handler := &IMMessageHandler{memory: app.ensureConversationMemory()}
	hubClient.imHandler = handler
	mgr.SetHubClient(hubClient)
	app.remoteSessions = mgr

	handler.memory.Save(desktopUserID, []agent.ConversationEntry{
		{Role: "user", Content: "Generate a Beijing celebration PPT"},
		{Role: "assistant", Content: "I will create the deck."},
	})

	saved := app.SaveCurrentChatAsTask("Beijing celebration PPT")
	if saved.ProjectPath == "" {
		t.Fatalf("SaveCurrentChatAsTask returned empty project path: %+v", saved)
	}
	if len(app.ListTasks(20)) != 1 {
		t.Fatalf("ListTasks did not include exactly the saved task")
	}
	history := app.LoadProjectConversationHistory(saved.ProjectPath)
	if len(history) != 2 {
		t.Fatalf("LoadProjectConversationHistory(%q) len = %d, want 2", saved.ProjectPath, len(history))
	}
	if history[0].Content != "Generate a Beijing celebration PPT" || history[1].Content != "I will create the deck." {
		t.Fatalf("history = %+v, want saved main conversation", history)
	}
}

func TestLoadProjectConversationHistoryFallsBackToPersistedTabSession(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Restore durable tab history")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}

	// Do not seed the project-scoped in-memory conversation. This matches a
	// restarted app, where the history task still has its durable tab snapshot.
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:       "history-tab",
		ProjectPath: saved.ProjectPath,
		Conversation: []interface{}{
			map[string]interface{}{"id": "old-user", "role": "user", "content": "Please reopen my saved task"},
			map[string]interface{}{"id": "old-assistant", "role": "assistant", "content": "Here is the historical answer", "reasoning": "Recovered from tab storage"},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	history := app.LoadProjectConversationHistory(saved.ProjectPath)
	if len(history) != 2 {
		t.Fatalf("LoadProjectConversationHistory len = %d, want 2: %+v", len(history), history)
	}
	if history[0].Role != "user" || history[0].Content != "Please reopen my saved task" {
		t.Fatalf("history[0] = %+v, want persisted user turn", history[0])
	}
	if history[1].Role != "assistant" || history[1].Content != "Here is the historical answer" || history[1].ReasoningContent != "Recovered from tab storage" {
		t.Fatalf("history[1] = %+v, want persisted assistant turn", history[1])
	}
}

func TestClearProjectHistoryAlsoClearsPersistedTabSnapshots(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Clear durable tab history")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:       "clear-history-tab",
		ProjectPath: saved.ProjectPath,
		Conversation: []interface{}{
			map[string]interface{}{"role": "user", "content": "history that must remain cleared"},
			map[string]interface{}{"role": "assistant", "content": "old answer that must remain cleared"},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	if err := app.ClearAIAssistantHistoryForSession(projectSessionOwnerID(saved.ProjectPath)); err != nil {
		t.Fatalf("ClearAIAssistantHistoryForSession: %v", err)
	}
	if history := app.LoadProjectConversationHistory(saved.ProjectPath); len(history) != 0 {
		t.Fatalf("history after clear = %+v, want no restored turns", history)
	}
	if session, err := persist.LoadSession("clear-history-tab"); err != nil {
		t.Fatal(err)
	} else if session == nil || len(session.Conversation) != 0 {
		t.Fatalf("persisted session after clear = %+v, want empty conversation", session)
	}
}

func TestClearSlashCommandClearsPersistedTabSnapshots(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Clear durable tab history via /clear")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:       "slash-clear-tab",
		ProjectPath: saved.ProjectPath,
		Conversation: []interface{}{
			map[string]interface{}{"role": "user", "content": "history that /clear must drop"},
			map[string]interface{}{"role": "assistant", "content": "old answer that /clear must drop"},
		},
	}); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	handler := &IMMessageHandler{app: app, memory: app.ensureConversationMemory()}
	owner := projectSessionOwnerID(saved.ProjectPath)
	handler.memory.Save(owner, []agent.ConversationEntry{
		{Role: "user", Content: "history that /clear must drop"},
		{Role: "assistant", Content: "old answer that /clear must drop"},
	})
	resp := handler.HandleIMMessage(IMUserMessage{
		UserID:   owner,
		Platform: "desktop",
		Text:     "/clear",
		Lang:     "zh-Hans",
	})
	if resp == nil {
		t.Fatal("expected /clear response")
	}
	if !resp.ClearUI {
		t.Fatalf("expected ClearUI for /clear, got %+v", resp)
	}
	if got := handler.memory.Load(owner); len(got) != 0 {
		t.Fatalf("in-memory history after /clear = %+v, want empty", got)
	}
	if history := app.LoadProjectConversationHistory(saved.ProjectPath); len(history) != 0 {
		t.Fatalf("history after /clear = %+v, want no restored turns", history)
	}
	if session, err := persist.LoadSession("slash-clear-tab"); err != nil {
		t.Fatal(err)
	} else if session == nil || len(session.Conversation) != 0 {
		t.Fatalf("persisted session after /clear = %+v, want empty conversation", session)
	}
}

func TestSaveProjectTabConversationEmptyDoesNotCreateUnknownSession(t *testing.T) {
	app := newProjectSearchTestApp(t)
	app.SaveProjectTabConversation("unknown-tab", []interface{}{})
	if session, err := app.ensureProjectTabSessionPersist().LoadSession("unknown-tab"); err != nil {
		t.Fatal(err)
	} else if session != nil {
		t.Fatalf("empty save created an unknown session: %+v", session)
	}
}

func TestSaveProjectTabConversationRecordsPathFromSessionKey(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Archive paper transcript")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	app.SaveProjectTabConversation("proj-archive", []interface{}{
		map[string]interface{}{
			"role":       "user",
			"content":    "old paper",
			"sessionKey": projectSessionOwnerID(saved.ProjectPath),
		},
	})
	persist := app.ensureProjectTabSessionPersist()
	session, err := persist.LoadSession("proj-archive")
	if err != nil {
		t.Fatal(err)
	}
	if session == nil || normalizeProjectSessionPath(session.ProjectPath) != normalizeProjectSessionPath(saved.ProjectPath) {
		t.Fatalf("saved project path = %#v, want %s", session, saved.ProjectPath)
	}
	latest, err := persist.LoadLatestSessionForProject(saved.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if latest == nil || latest.TabID != "proj-archive" {
		t.Fatalf("latest session for paper = %+v, want proj-archive", latest)
	}
}

func TestMergeConversationSnapshotsKeepsRepeatedText(t *testing.T) {
	merged := mergeConversationSnapshots(
		[]interface{}{
			map[string]interface{}{"id": "a", "role": "user", "content": "继续"},
			map[string]interface{}{"id": "b", "role": "user", "content": "继续"},
			map[string]interface{}{"role": "assistant", "content": "already shown"},
		},
		[]interface{}{
			map[string]interface{}{"id": "b", "role": "user", "content": "继续", "sessionKey": "desktop-user:D:/paper"},
			map[string]interface{}{"id": "c", "role": "assistant", "content": "already shown", "sessionKey": "desktop-user:D:/paper"},
			map[string]interface{}{"id": "d", "role": "user", "content": "tail"},
		},
	)
	got := strings.Join(conversationContentList(merged), "|")
	if got != "继续|继续|already shown|tail" {
		t.Fatalf("merged = %q, want both identical turns plus the tail", got)
	}
}

func TestMergeConversationSnapshotsKeepsProcessList(t *testing.T) {
	olderList := []interface{}{map[string]interface{}{"id": "search-old", "kind": "progress"}}
	newerList := []interface{}{map[string]interface{}{"id": "search-new", "kind": "progress"}}
	merged := mergeConversationSnapshots(
		[]interface{}{
			map[string]interface{}{"id": "a", "role": "assistant", "content": "结论", "codingTimeline": olderList},
			map[string]interface{}{"id": "b", "role": "assistant", "content": "第二轮", "codingTimeline": olderList},
		},
		[]interface{}{
			map[string]interface{}{"id": "b", "role": "assistant", "content": "第二轮"},
			map[string]interface{}{"id": "c", "role": "user", "content": "再问"},
			map[string]interface{}{"id": "a", "role": "assistant", "content": "结论", "codingTimeline": newerList},
		},
	)
	byID := map[string]string{}
	for _, raw := range merged {
		byID[conversationMessageID(raw)] = firstCodingTimelineID(raw)
	}
	if byID["b"] != "search-old" || byID["a"] != "search-new" || byID["c"] != "" {
		t.Fatalf("process lists = %#v, want the dropped list restored and the newer list kept", byID)
	}
}

func TestSaveProjectTabConversationKeepsArchivedProcessList(t *testing.T) {
	app := newProjectSearchTestApp(t)
	timeline := []interface{}{map[string]interface{}{"id": "search-1", "kind": "progress"}}
	conversation := make([]interface{}, 0, 45)
	for i := 0; i < 45; i++ {
		message := map[string]interface{}{
			"id":      fmt.Sprintf("p%d", i),
			"role":    "user",
			"content": fmt.Sprintf("turn %d", i),
		}
		if i == 0 {
			message["role"] = "assistant"
			message["codingTimeline"] = timeline
		}
		conversation = append(conversation, message)
	}
	app.SaveProjectTabConversation("tab-timeline", conversation)
	again := make([]interface{}, len(conversation))
	for i, raw := range conversation {
		message := raw.(map[string]interface{})
		next := make(map[string]interface{}, len(message))
		for key, value := range message {
			if key == "codingTimeline" {
				continue
			}
			next[key] = value
		}
		again[i] = next
	}
	app.SaveProjectTabConversation("tab-timeline", again)
	archive := app.LoadProjectTabConversationArchive("tab-timeline")
	if len(archive) == 0 || firstCodingTimelineID(archive[0]) != "search-1" {
		t.Fatalf("archive = %#v, want the process list on the folded turn", archive)
	}
}

func TestSaveProjectTabConversationMergesUnflushedArchiveTurns(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Paper with an unflushed tail")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:       expertTaskArchiveTabID(saved.ProjectPath),
		ProjectPath: saved.ProjectPath,
		Conversation: []interface{}{
			map[string]interface{}{"id": "m1", "role": "user", "content": "already on disk"},
			map[string]interface{}{"id": "m2", "role": "assistant", "content": "already on disk too"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	owner := projectSessionOwnerID(saved.ProjectPath)
	app.SaveProjectTabConversation("proj-archive", []interface{}{
		map[string]interface{}{"id": "m2", "role": "assistant", "content": "already on disk too", "sessionKey": owner},
		map[string]interface{}{"id": "m3", "role": "user", "content": "unflushed tail", "sessionKey": owner},
	})
	latest, err := persist.LoadLatestSessionForProject(saved.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if latest == nil || latest.TabID != "proj-archive" {
		t.Fatalf("latest session = %+v, want the UI copy", latest)
	}
	got := conversationContentList(latest.Conversation)
	want := []string{"already on disk", "already on disk too", "unflushed tail"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("merged transcript = %#v, want %#v", got, want)
	}

	app.SaveProjectTabConversation(expertTabSessionID(builtinLatexExpertID), []interface{}{
		map[string]interface{}{"id": "e1", "role": "user", "content": "new paper", "sessionKey": expertSessionUserID(builtinLatexExpertID)},
	})
	expert, err := persist.LoadSession(expertTabSessionID(builtinLatexExpertID))
	if err != nil {
		t.Fatal(err)
	}
	if expert == nil || strings.TrimSpace(expert.ProjectPath) != "" || len(expert.Conversation) != 1 {
		t.Fatalf("expert session absorbed the paper archive: %+v", expert)
	}

	app.SaveProjectTabConversation("proj-archive", []interface{}{})
	cleared, err := persist.LoadSession("proj-archive")
	if err != nil || cleared == nil || cleared.ConversationClearedAt == 0 {
		t.Fatalf("clear did not fence the paper tab: %+v err=%v", cleared, err)
	}
	app.SaveProjectTabConversation("proj-archive", []interface{}{
		map[string]interface{}{
			"id": "n1", "role": "user", "content": "after clear",
			"timestamp": cleared.ConversationClearedAt + 1, "sessionKey": owner,
		},
	})
	latest, err = persist.LoadLatestSessionForProject(saved.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := conversationContentList(latest.Conversation); strings.Join(got, "|") != "after clear" {
		t.Fatalf("clear resurrected the archive: %#v", got)
	}
}

func conversationContentList(conversation []interface{}) []string {
	out := make([]string, 0, len(conversation))
	for _, raw := range conversation {
		data, err := json.Marshal(raw)
		if err != nil {
			continue
		}
		var entry struct {
			Content string `json:"content"`
		}
		if json.Unmarshal(data, &entry) != nil {
			continue
		}
		out = append(out, entry.Content)
	}
	return out
}

func TestClearProjectHistoryPreventsStaleTabSnapshotSave(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Fence stale tab save")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:        "stale-save-tab",
		ProjectPath:  saved.ProjectPath,
		Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "old durable turn"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Hold the same lock used by ordinary tab saves. The clear must wait for
	// this stale write and then clear its result, rather than allowing a late
	// debounced snapshot to resurrect the old task transcript.
	app.tabWorkingDirMu.Lock()
	clearDone := make(chan error, 1)
	go func() {
		clearDone <- app.ClearAIAssistantHistoryForSession(projectSessionOwnerID(saved.ProjectPath))
	}()
	// The session-store write models the deferred save that has already reached
	// persistence while the app-level lifecycle lock is held by its caller.
	// The clear queued behind that lock must still erase this newer snapshot.
	if err := persist.SaveSession(&TabSessionData{
		TabID:       "stale-save-tab",
		ProjectPath: saved.ProjectPath,
		Conversation: []interface{}{
			map[string]interface{}{"role": "user", "content": "stale deferred turn"},
		},
	}); err != nil {
		app.tabWorkingDirMu.Unlock()
		t.Fatalf("SaveSession: %v", err)
	}
	app.tabWorkingDirMu.Unlock()
	if err := <-clearDone; err != nil {
		t.Fatalf("ClearAIAssistantHistoryForSession: %v", err)
	}

	if history := app.LoadProjectConversationHistory(saved.ProjectPath); len(history) != 0 {
		t.Fatalf("history after clear race = %+v, want no restored turns", history)
	}
}

func TestPreserveCodingProcessRows(t *testing.T) {
	first := []interface{}{map[string]interface{}{"id": "search-1", "kind": "progress"}}
	second := []interface{}{map[string]interface{}{"id": "search-2", "kind": "progress"}}
	stored := []interface{}{
		map[string]interface{}{"id": "user-1", "role": "user", "content": "本程序现在支持哪些指令集"},
		map[string]interface{}{"id": "assistant-1", "role": "assistant", "content": "结论：支持 AVX512", "codingTimeline": first},
		map[string]interface{}{"id": "user-2", "role": "user", "content": "继续"},
		map[string]interface{}{"id": "assistant-2", "role": "assistant", "content": "第二轮", "codingTimeline": second},
	}

	tail := []interface{}{
		map[string]interface{}{"id": "restored-0", "role": "user", "content": "继续"},
		map[string]interface{}{"id": "restored-1", "role": "assistant", "content": "第二轮"},
	}
	got, changed := preserveCodingProcessRows(stored, tail)
	if !changed || firstCodingTimelineID(got[1]) != "search-2" {
		t.Fatalf("hot tail process list = %q changed=%v, want search-2", firstCodingTimelineID(got[1]), changed)
	}

	fresh := []interface{}{
		map[string]interface{}{"id": "new-user", "role": "user", "content": "继续"},
		map[string]interface{}{"id": "new-assistant", "role": "assistant", "content": "第二轮"},
	}
	if _, changed := preserveCodingProcessRows(stored, fresh); changed {
		t.Fatal("same words with a new id are a different turn")
	}

	sameID := []interface{}{
		map[string]interface{}{"id": "assistant-1", "role": "assistant", "content": "结论：支持 AVX512"},
	}
	got, changed = preserveCodingProcessRows(stored, sameID)
	if !changed || firstCodingTimelineID(got[0]) != "search-1" {
		t.Fatalf("same id process list = %q changed=%v, want search-1", firstCodingTimelineID(got[0]), changed)
	}

	updated := []interface{}{
		map[string]interface{}{"id": "assistant-1", "role": "assistant", "content": "结论：支持 AVX512", "codingTimeline": second},
	}
	got, changed = preserveCodingProcessRows(stored, updated)
	if changed || firstCodingTimelineID(got[0]) != "search-2" {
		t.Fatalf("newer process list = %q changed=%v, want search-2 left in place", firstCodingTimelineID(got[0]), changed)
	}

	// "继续" plus a different answer is a new turn. The old process list stays put.
	partial := []interface{}{
		map[string]interface{}{"id": "restored-0", "role": "user", "content": "继续"},
		map[string]interface{}{"id": "restored-1", "role": "assistant", "content": "完全不同的新答案"},
	}
	if got, changed = preserveCodingProcessRows(stored, partial); changed || firstCodingTimelineID(got[1]) != "" {
		t.Fatalf("partial overlap copied a process list: %#v changed=%v", got[1], changed)
	}

	// The same pair occurs twice. The full match is the later one.
	repeated := []interface{}{
		map[string]interface{}{"id": "user-a", "role": "user", "content": "继续"},
		map[string]interface{}{"id": "assistant-a", "role": "assistant", "content": "旧答案", "codingTimeline": first},
		map[string]interface{}{"id": "user-b", "role": "user", "content": "继续"},
		map[string]interface{}{"id": "assistant-b", "role": "assistant", "content": "新答案", "codingTimeline": second},
	}
	again := []interface{}{
		map[string]interface{}{"id": "restored-0", "role": "user", "content": "继续"},
		map[string]interface{}{"id": "restored-1", "role": "assistant", "content": "新答案"},
	}
	got, changed = preserveCodingProcessRows(repeated, again)
	if !changed || firstCodingTimelineID(got[1]) != "search-2" {
		t.Fatalf("repeated pair = %q changed=%v, want the later process list", firstCodingTimelineID(got[1]), changed)
	}

	// One line that exists twice has no unique turn to attach to.
	ambiguous := []interface{}{
		map[string]interface{}{"id": "restored-0", "role": "assistant", "content": "好的"},
	}
	twoOk := []interface{}{
		map[string]interface{}{"id": "a1", "role": "assistant", "content": "好的", "codingTimeline": first},
		map[string]interface{}{"id": "u1", "role": "user", "content": "下一句"},
		map[string]interface{}{"id": "a2", "role": "assistant", "content": "好的", "codingTimeline": second},
	}
	if got, changed = preserveCodingProcessRows(twoOk, ambiguous); changed || firstCodingTimelineID(got[0]) != "" {
		t.Fatalf("ambiguous line copied a process list: %#v changed=%v", got[0], changed)
	}

	onlySecond := []interface{}{
		map[string]interface{}{"id": "restored-0", "role": "assistant", "content": "第二轮"},
	}
	got, changed = preserveCodingProcessRows(stored, onlySecond)
	if !changed || firstCodingTimelineID(got[0]) != "search-2" {
		t.Fatalf("unique line = %q changed=%v, want search-2", firstCodingTimelineID(got[0]), changed)
	}

	plain := []interface{}{
		map[string]interface{}{"id": "user-1", "role": "user", "content": "继续"},
		map[string]interface{}{"id": "assistant-1", "role": "assistant", "content": "第二轮"},
	}
	if _, changed = preserveCodingProcessRows(plain, tail); changed {
		t.Fatal("a transcript with no process list was rewritten")
	}
}

func TestSaveProjectTabConversationKeepsCodingProcessRows(t *testing.T) {
	app := newProjectSearchTestApp(t)
	timeline := []interface{}{map[string]interface{}{"id": "search-1", "kind": "progress"}}
	app.SaveProjectTabConversation("proj-process", []interface{}{
		map[string]interface{}{"id": "user-1", "role": "user", "content": "本程序现在支持哪些指令集"},
		map[string]interface{}{"id": "assistant-1", "role": "assistant", "content": "结论：支持 AVX512", "codingTimeline": timeline},
	})
	app.SaveProjectTabConversation("proj-process", []interface{}{
		map[string]interface{}{"id": "restored-0", "role": "user", "content": "本程序现在支持哪些指令集"},
		map[string]interface{}{"id": "restored-1", "role": "assistant", "content": "结论：支持 AVX512", "reasoning": "先把各段思考拼在一起"},
		map[string]interface{}{"id": "restored-2", "role": "user", "content": "再问一句"},
	})
	session, err := app.ensureProjectTabSessionPersist().LoadSession("proj-process")
	if err != nil || session == nil {
		t.Fatalf("LoadSession: %v %v", session, err)
	}
	if len(session.Conversation) != 3 {
		t.Fatalf("conversation = %+v, want the projection plus the later turn", session.Conversation)
	}
	if conversationMessageID(session.Conversation[1]) != "restored-1" || firstCodingTimelineID(session.Conversation[1]) != "search-1" {
		t.Fatalf("assistant = %#v, want the restored id and the stored process list", session.Conversation[1])
	}
	if got := conversationContentList(session.Conversation); len(got) != 3 || got[2] != "再问一句" {
		t.Fatalf("contents = %#v", got)
	}

	app.SaveProjectTabConversation("proj-process-new", []interface{}{
		map[string]interface{}{"id": "user-1", "role": "user", "content": "继续"},
		map[string]interface{}{"id": "assistant-1", "role": "assistant", "content": "第二轮", "codingTimeline": timeline},
	})
	app.SaveProjectTabConversation("proj-process-new", []interface{}{
		map[string]interface{}{"id": "other-user", "role": "user", "content": "继续"},
		map[string]interface{}{"id": "other-assistant", "role": "assistant", "content": "第二轮"},
	})
	replaced, err := app.ensureProjectTabSessionPersist().LoadSession("proj-process-new")
	if err != nil || replaced == nil {
		t.Fatalf("LoadSession new turn: %v %v", replaced, err)
	}
	if firstCodingTimelineID(replaced.Conversation[1]) != "" {
		t.Fatalf("new turn inherited a process list: %#v", replaced.Conversation[1])
	}
}

func firstCodingTimelineID(raw interface{}) string {
	timeline := codingTimelineValue(raw)
	items, _ := timeline.([]interface{})
	if len(items) == 0 {
		return ""
	}
	item, _ := items[0].(map[string]interface{})
	if item == nil {
		return ""
	}
	id, _ := item["id"].(string)
	return id
}

func TestSaveProjectTabConversationRejectsSnapshotOlderThanClearFence(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Reject stale snapshot")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:        "clear-fence-tab",
		ProjectPath:  saved.ProjectPath,
		Conversation: []interface{}{map[string]interface{}{"role": "user", "content": "old", "timestamp": time.Now().Add(-time.Hour).UnixMilli()}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.ClearAIAssistantHistoryForSession(projectSessionOwnerID(saved.ProjectPath)); err != nil {
		t.Fatal(err)
	}
	session, err := persist.LoadSession("clear-fence-tab")
	if err != nil || session == nil || session.ConversationClearedAt == 0 {
		t.Fatalf("cleared session = %+v err=%v, want clear fence", session, err)
	}

	app.SaveProjectTabConversation("clear-fence-tab", []interface{}{
		map[string]interface{}{"role": "user", "content": "stale", "timestamp": session.ConversationClearedAt - 1},
	})
	if session, err = persist.LoadSession("clear-fence-tab"); err != nil || len(session.Conversation) != 0 {
		t.Fatalf("stale save restored conversation: session=%+v err=%v", session, err)
	}

	app.SaveProjectTabConversation("clear-fence-tab", []interface{}{
		map[string]interface{}{"role": "user", "content": "new", "timestamp": session.ConversationClearedAt + 1},
	})
	if session, err = persist.LoadSession("clear-fence-tab"); err != nil || len(session.Conversation) != 1 {
		t.Fatalf("new save did not persist: session=%+v err=%v", session, err)
	}
}

func TestClearProjectHistoryWritesFenceForAlreadyEmptySnapshot(t *testing.T) {
	app := newProjectSearchTestApp(t)
	saved := app.CreateRecentTask("Fence an already empty snapshot")
	if saved.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned an empty project path")
	}
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:        "empty-clear-fence-tab",
		ProjectPath:  saved.ProjectPath,
		Conversation: []interface{}{},
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.ClearAIAssistantHistoryForSession(projectSessionOwnerID(saved.ProjectPath)); err != nil {
		t.Fatal(err)
	}
	session, err := persist.LoadSession("empty-clear-fence-tab")
	if err != nil || session == nil || session.ConversationClearedAt == 0 {
		t.Fatalf("cleared empty session = %+v err=%v, want clear fence", session, err)
	}
	app.SaveProjectTabConversation("empty-clear-fence-tab", []interface{}{
		map[string]interface{}{"role": "user", "content": "stale", "timestamp": session.ConversationClearedAt - 1},
	})
	if session, err = persist.LoadSession("empty-clear-fence-tab"); err != nil || len(session.Conversation) != 0 {
		t.Fatalf("stale save restored empty-cleared conversation: session=%+v err=%v", session, err)
	}
}

func TestSaveCurrentChatAsTaskPersistsCurrentWorkingDirectory(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := t.TempDir()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	cfg.Projects = []corelib.ProjectConfig{{Id: "ppt", Name: "PPT workspace", Path: workingDir}}
	cfg.CurrentProject = "ppt"
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	mgr := NewRemoteSessionManager(app)
	hubClient := NewRemoteHubClient(app, mgr)
	handler := &IMMessageHandler{memory: app.ensureConversationMemory()}
	hubClient.imHandler = handler
	mgr.SetHubClient(hubClient)
	app.remoteSessions = mgr
	handler.memory.Save(desktopUserID, []agent.ConversationEntry{{Role: "user", Content: "Continue this PPT work later"}})

	saved := app.SaveCurrentChatAsTask("Continue PPT workspace")
	if saved.ProjectPath == "" {
		t.Fatalf("SaveCurrentChatAsTask returned empty project path: %+v", saved)
	}
	wantDir := filepath.Clean(workingDir)
	if saved.WorkingDir != wantDir {
		t.Fatalf("saved.WorkingDir = %q, want %q", saved.WorkingDir, wantDir)
	}
	if got := app.recentTaskWorkingDir(saved.ProjectPath); got != wantDir {
		t.Fatalf("recentTaskWorkingDir = %q, want %q", got, wantDir)
	}
	if got := app.recentTaskExecutionProjectPath(saved.ProjectPath); got != wantDir {
		t.Fatalf("recentTaskExecutionProjectPath = %q, want %q", got, wantDir)
	}
	executionEntries := handler.memory.Load(projectSessionOwnerID(wantDir))
	if len(executionEntries) != 0 {
		t.Fatalf("execution project conversation = %+v, want no task history stored under shared working directory", executionEntries)
	}
	taskEntries := handler.memory.Load(projectSessionOwnerID(saved.ProjectPath))
	handler.memory.Save(projectSessionOwnerID(saved.ProjectPath), append(taskEntries, agent.ConversationEntry{Role: "assistant", Content: "Continuing from the restored PPT workspace."}))
	history := app.LoadProjectConversationHistory(saved.ProjectPath)
	if len(history) != 2 {
		t.Fatalf("LoadProjectConversationHistory(%q) len = %d, want 2 from isolated task session", saved.ProjectPath, len(history))
	}
	if history[1].Content != "Continuing from the restored PPT workspace." {
		t.Fatalf("history[1] = %+v, want task-session continuation", history[1])
	}
}

func TestSavedTasksSharingWorkingDirectoryKeepSeparateConversations(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workingDir := t.TempDir()
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	cfg.Projects = []corelib.ProjectConfig{{Id: "shared", Name: "Shared workspace", Path: workingDir}}
	cfg.CurrentProject = "shared"
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	mgr := NewRemoteSessionManager(app)
	hubClient := NewRemoteHubClient(app, mgr)
	handler := &IMMessageHandler{memory: app.ensureConversationMemory()}
	hubClient.imHandler = handler
	mgr.SetHubClient(hubClient)
	app.remoteSessions = mgr

	handler.memory.Save(desktopUserID, []agent.ConversationEntry{{Role: "user", Content: "First task context"}})
	first := app.SaveCurrentChatAsTask("First shared task")
	handler.memory.Save(desktopUserID, []agent.ConversationEntry{{Role: "user", Content: "Second task context"}})
	second := app.SaveCurrentChatAsTask("Second shared task")
	if first.ProjectPath == "" || second.ProjectPath == "" || first.ProjectPath == second.ProjectPath {
		t.Fatalf("saved task paths first=%q second=%q", first.ProjectPath, second.ProjectPath)
	}
	if first.WorkingDir != filepath.Clean(workingDir) || second.WorkingDir != filepath.Clean(workingDir) {
		t.Fatalf("working dirs first=%q second=%q want %q", first.WorkingDir, second.WorkingDir, filepath.Clean(workingDir))
	}

	firstHistory := app.LoadProjectConversationHistory(first.ProjectPath)
	secondHistory := app.LoadProjectConversationHistory(second.ProjectPath)
	if len(firstHistory) != 1 || firstHistory[0].Content != "First task context" {
		t.Fatalf("first history = %+v, want first task context only", firstHistory)
	}
	if len(secondHistory) != 1 || secondHistory[0].Content != "Second task context" {
		t.Fatalf("second history = %+v, want second task context only", secondHistory)
	}
	if entries := handler.memory.Load(projectSessionOwnerID(filepath.Clean(workingDir))); len(entries) != 0 {
		t.Fatalf("shared working directory session has task history: %+v", entries)
	}
}

func TestForkRecentTaskConcurrentCallsReturnCopiedConversation(t *testing.T) {
	app := newProjectSearchTestApp(t)
	source := app.CreateRecentTask("Concurrent fork returns copied conversation")
	if source.ProjectPath == "" {
		t.Fatal("CreateRecentTask returned empty project path")
	}

	mgr := NewRemoteSessionManager(app)
	hubClient := NewRemoteHubClient(app, mgr)
	handler := &IMMessageHandler{memory: app.ensureConversationMemory()}
	hubClient.imHandler = handler
	mgr.SetHubClient(hubClient)
	app.remoteSessions = mgr

	handler.memory.Save(projectSessionOwnerID(source.ProjectPath), []agent.ConversationEntry{
		{Role: "user", Content: "copied under concurrency"},
		{Role: "assistant", Content: "concurrent answer"},
	})

	const workers = 6
	results := make([]ProjectSearchResult, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx] = app.ForkRecentTask(source.ProjectPath)
		}(i)
	}
	close(start)
	wg.Wait()

	forkPath := ""
	for i, result := range results {
		if result.ProjectPath == "" {
			t.Fatalf("result[%d].ProjectPath empty", i)
		}
		if forkPath == "" {
			forkPath = result.ProjectPath
			continue
		}
		if result.ProjectPath != forkPath {
			t.Fatalf("result[%d].ProjectPath = %q, want reused fork %q", i, result.ProjectPath, forkPath)
		}
	}

	history := app.LoadProjectConversationHistory(forkPath)
	if len(history) != 2 {
		t.Fatalf("LoadProjectConversationHistory(%q) len = %d, want 2", forkPath, len(history))
	}
	if history[0].Content != "copied under concurrency" || history[1].Content != "concurrent answer" {
		t.Fatalf("history = %+v, want copied conversation", history)
	}
}

func TestReopenProjectTabRestoresTranscriptIntoTheAgentSession(t *testing.T) {
	app := newProjectSearchTestApp(t)
	projectPath := filepath.Join(t.TempDir(), "npu-task")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatal(err)
	}
	persist := app.ensureProjectTabSessionPersist()
	olderAt := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	if err := persist.SaveSession(&TabSessionData{
		TabID:        "proj-old",
		ProjectPath:  projectPath,
		LastActiveAt: olderAt,
		Conversation: []interface{}{
			map[string]interface{}{"role": "user", "content": "检查本机 NPU"},
			map[string]interface{}{"role": "assistant", "content": "NPU 空闲"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	if msg := app.CreateProjectTabSession("proj-new", projectPath); strings.TrimSpace(msg) == "" {
		t.Fatal("CreateProjectTabSession returned empty")
	}
	opened, err := persist.LoadSession("proj-new")
	if err != nil || opened == nil || !sessionSnapshotHasUserTurn(opened.Conversation) {
		t.Fatalf("reopened tab = %+v err=%v, want the existing transcript", opened, err)
	}

	memory := agent.NewConversationMemory()
	defer memory.Stop()
	handler := &IMMessageHandler{memory: memory}
	owner := projectSessionOwnerID(projectPath)
	app.restoreProjectAgentSession(handler, owner, projectPath)
	loaded := memory.Load(owner)
	if len(loaded) < 2 || loaded[0].Content != "检查本机 NPU" {
		t.Fatalf("agent session = %#v, want the opened transcript", loaded)
	}

	memory.Save(owner, []agent.ConversationEntry{{Role: "user", Content: "live turn"}})
	app.restoreProjectAgentSession(handler, owner, projectPath)
	if again := memory.Load(owner); len(again) != 1 || again[0].Content != "live turn" {
		t.Fatalf("live session = %#v, want it kept", again)
	}
}

func TestRestoreProjectAgentSessionKeepsRequestFoldedOutOfTheHotTail(t *testing.T) {
	app := newProjectSearchTestApp(t)
	projectPath := filepath.Join(t.TempDir(), "npu-task")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatal(err)
	}
	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:       "proj-hot",
		ProjectPath: projectPath,
		Conversation: []interface{}{
			map[string]interface{}{"role": "assistant", "content": "还在看字体"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := persist.SaveConversationViewArchive("proj-hot", []interface{}{
		map[string]interface{}{"role": "user", "content": "检查本机 NPU"},
	}); err != nil {
		t.Fatal(err)
	}

	memory := agent.NewConversationMemory()
	defer memory.Stop()
	handler := &IMMessageHandler{memory: memory}
	owner := projectSessionOwnerID(projectPath)
	app.restoreProjectAgentSession(handler, owner, projectPath)
	loaded := memory.Load(owner)
	if len(loaded) < 2 || loaded[0].Content != "检查本机 NPU" {
		t.Fatalf("agent session = %#v, want the request that was folded out of the hot tail", loaded)
	}

	if err := persist.SaveSession(&TabSessionData{
		TabID:                 "proj-cleared",
		ProjectPath:           projectPath,
		ConversationClearedAt: time.Now().UnixMilli(),
		Conversation:          []interface{}{},
	}); err != nil {
		t.Fatal(err)
	}
	if err := persist.SaveConversationViewArchive("proj-cleared", []interface{}{
		map[string]interface{}{"role": "user", "content": "检查本机 NPU"},
	}); err != nil {
		t.Fatal(err)
	}
	clearedMemory := agent.NewConversationMemory()
	defer clearedMemory.Stop()
	app.restoreProjectAgentSession(&IMMessageHandler{memory: clearedMemory}, owner, projectPath)
	if again := clearedMemory.Load(owner); len(again) != 0 {
		t.Fatalf("cleared session restored %#v", again)
	}
}

func TestProjectContinuationWithoutHistoryFailsClosed(t *testing.T) {
	app := newProjectSearchTestApp(t)
	projectPath := filepath.Join(t.TempDir(), "npu-task")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatal(err)
	}
	memory := agent.NewConversationMemory()
	defer memory.Stop()
	handler := &IMMessageHandler{memory: memory}
	owner := projectSessionOwnerID(projectPath)
	req := AIAssistantSendRequest{RequestID: "req-continue", Text: "继续", Lang: "zh-Hans"}
	if !projectContinuationHistoryMissing(req, handler, owner, projectPath) {
		t.Fatal("bare continuation without recoverable history was allowed to execute")
	}
	resp := projectContinuationHistoryMissingResponse(req, owner)
	if resp.RequestID != req.RequestID || resp.SessionKey != owner || resp.ResponseSource != "project_continuation_history_missing" || !strings.Contains(resp.Text, "补充要继续的任务内容") {
		t.Fatalf("missing-history response = %#v", resp)
	}

	persist := app.ensureProjectTabSessionPersist()
	if err := persist.SaveSession(&TabSessionData{
		TabID:       "npu-history",
		ProjectPath: projectPath,
		Conversation: []interface{}{
			map[string]interface{}{"role": "user", "content": "检查本机 NPU"},
			map[string]interface{}{"role": "assistant", "content": "NPU 空闲"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	app.restoreProjectAgentSession(handler, owner, projectPath)
	if projectContinuationHistoryMissing(req, handler, owner, projectPath) {
		t.Fatal("continuation remained blocked after its own history was restored")
	}

	memory.Clear(owner)
	for _, test := range []struct {
		name    string
		req     AIAssistantSendRequest
		owner   string
		project string
	}{
		{name: "explicit new task", req: AIAssistantSendRequest{Text: "继续", StartNewTask: true}, owner: owner, project: projectPath},
		{name: "recovery action", req: AIAssistantSendRequest{Text: "继续", ResumeSlotID: "slot-1"}, owner: owner, project: projectPath},
		{name: "new request", req: AIAssistantSendRequest{Text: "检查本机 NPU"}, owner: owner, project: projectPath},
		{name: "named continuation", req: AIAssistantSendRequest{Text: "继续做 NPU 检查"}, owner: owner, project: projectPath},
		{name: "local chat", req: AIAssistantSendRequest{Text: "继续"}, owner: desktopUserID},
	} {
		t.Run(test.name, func(t *testing.T) {
			if projectContinuationHistoryMissing(test.req, handler, test.owner, test.project) {
				t.Fatal("non-continuation or explicitly scoped request was blocked")
			}
		})
	}

	memory.UpsertUnfinishedSlot(owner, &agent.UnfinishedTaskSlot{
		SlotID:   "npu-recovery",
		UserID:   owner,
		Status:   agent.UnfinishedTaskSlotStatusInterrupted,
		LastTask: "检查本机 NPU",
		Source:   agent.UnfinishedTaskSlotSourceInFlightRecovery,
	})
	if projectContinuationHistoryMissing(req, handler, owner, projectPath) {
		t.Fatal("durable recovery state should allow continuation without a text transcript")
	}
}

func TestSaveProjectTabConversationSerializesOnlyItsOwnTabStripe(t *testing.T) {
	app := newProjectSearchTestApp(t)
	const busyTab = "stripe-busy"
	busyLock := app.tabConversationLock(busyTab)
	otherTab := ""
	for i := 0; i < 4096; i++ {
		candidate := fmt.Sprintf("stripe-other-%d", i)
		if app.tabConversationLock(candidate) != busyLock {
			otherTab = candidate
			break
		}
	}
	if otherTab == "" {
		t.Fatal("could not find a tab on another conversation-lock stripe")
	}
	// Hold one tab's stripe as an in-flight read-modify-write would. A save for
	// a different tab must still complete instead of queueing behind it.
	busyLock.Lock()
	done := make(chan struct{})
	go func() {
		app.SaveProjectTabConversation(otherTab, []interface{}{
			map[string]interface{}{"id": "u1", "role": "user", "content": "other tab"},
		})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		busyLock.Unlock()
		t.Fatal("save for another tab blocked behind a held tab stripe")
	}
	busyLock.Unlock()
	if session, err := app.ensureProjectTabSessionPersist().LoadSession(otherTab); err != nil || session == nil || len(session.Conversation) != 1 {
		t.Fatalf("other tab session = %+v err=%v", session, err)
	}
}
