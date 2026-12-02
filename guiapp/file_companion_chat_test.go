package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/excel"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestFileCompanionTurnLeavesMainTranscriptAndUsesEmptyTools(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	t.Cleanup(func() {
		if app.fileCompanionHandler() != nil && app.fileCompanionHandler().memory != nil {
			app.fileCompanionHandler().memory.Stop()
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	app.ctx = ctx
	app.seedFileCompanionPaths(nil)

	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(path, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionOpen(path); err != nil {
		t.Fatal(err)
	}
	mainFile := filepath.Join(app.GetDataDir(), "ai_assistant_conversation.json")
	if err := os.MkdirAll(filepath.Dir(mainFile), 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := []byte("main-transcript-sentinel\n")
	if err := os.WriteFile(mainFile, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}

	st := app.companionRuntime()
	st.mu.Lock()
	st.recordEvents = true
	st.mu.Unlock()

	err := app.SendFileCompanionMessage(FileCompanionTurnRequest{Path: path, Text: "总结这一份"})
	if err == nil {
		t.Fatal("cancelled companion turn returned nil error")
	}
	st.mu.Lock()
	recorded := append([]recordedCompanionEvent(nil), st.events...)
	st.mu.Unlock()
	sawReply := false
	for _, ev := range recorded {
		if ev.Name != "ai-assistant-response" || !strings.Contains(ev.Data, `"session_key":"file-companion:`) {
			continue
		}
		sawReply = true
		if strings.Contains(ev.Data, "alpha") {
			t.Fatal("companion turn event included the file body")
		}
	}
	if !sawReply {
		t.Fatal("companion turn did not emit ai-assistant-response")
	}
	got, readErr := os.ReadFile(mainFile)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(got) != string(sentinel) {
		t.Fatal("companion turn modified ai_assistant_conversation.json")
	}
	companionStore := filepath.Join(app.GetDataDir(), "file-companion", "conversations.db")
	if _, statErr := os.Stat(companionStore); statErr != nil {
		t.Fatalf("private transcript database: %v", statErr)
	}

	canonical, err := fileCompanionCanonicalPath(path)
	if err != nil {
		t.Fatal(err)
	}
	userID := "file-companion:" + fileCompanionSessionID(canonical)
	if petCompanionToolsDisabled(userID) {
		t.Fatal("file companion turned on pet tool mode")
	}
	callbacks := &sharedAgentLoopCallbacks{
		userID: userID,
		tools: []map[string]interface{}{
			{"type": "function", "function": map[string]interface{}{"name": "write_file"}},
		},
		semanticSurface: &semanticCallSurface{},
	}
	if tools := callbacks.BuildToolsForModelRequest("总结这一份", 1); tools != nil {
		t.Fatalf("model tool list = %#v, want empty", tools)
	}

	target := filepath.Join(dir, "forged.txt")
	result := app.fileCompanionHandler().executeAgentLoopToolCall(agentLoopToolExecutionOptions{
		UserID: userID,
		ToolCall: llm.ToolCall{ID: "forged", Type: "function", Function: llm.ToolCallFunction{
			Name:      "write_file",
			Arguments: `{"path":"` + filepath.ToSlash(target) + `","content":"nope"}`,
		}},
	})
	if result.Outcome != toolOutcomeFailed || result.FailureKind != toolFailurePolicyRejected {
		t.Fatalf("forged tool result = %+v", result)
	}
	if !strings.Contains(result.Text, "文件伴读") || strings.Contains(result.Text, "闲聊") {
		t.Fatalf("rejection text = %q", result.Text)
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatalf("forged tool wrote %s (%v)", target, statErr)
	}
}

func TestFileCompanionOfficeReplaceRefusesXlsPptAndSibling(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	dir := t.TempDir()

	xls := filepath.Join(dir, "book.xls")
	ppt := filepath.Join(dir, "deck.ppt")
	sibling := filepath.Join(dir, "other.xlsx")
	if err := os.WriteFile(xls, []byte("biff-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ppt, []byte("ppt-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sibling, []byte("sibling-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionOpen(xls); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionOpen(ppt); err != nil {
		t.Fatal(err)
	}
	payload := map[string]interface{}{
		"sheets": []interface{}{
			map[string]interface{}{
				"name": "Sheet1",
				"rows": []interface{}{[]interface{}{map[string]interface{}{"value": "x"}}},
			},
		},
	}
	if err := app.fileCompanionReplaceOffice(xls, payload); err == nil {
		t.Fatal(".xls write was accepted")
	}
	if err := app.fileCompanionReplaceOffice(ppt, map[string]interface{}{
		"title":  "Deck",
		"slides": []interface{}{map[string]interface{}{"title": "One", "bullets": []string{"a"}}},
	}); err == nil {
		t.Fatal(".ppt write was accepted")
	}
	if err := app.fileCompanionReplaceOffice(sibling, payload); err == nil {
		t.Fatal("sibling write was accepted")
	}
	assertBytes(t, xls, "biff-bytes")
	assertBytes(t, ppt, "ppt-bytes")
	assertBytes(t, sibling, "sibling-bytes")
	if _, err := os.Stat(ppt + ".pptx"); !os.IsNotExist(err) {
		t.Fatalf("refused .ppt created a sibling deck: %v", err)
	}

	xlsx := filepath.Join(dir, "book.xlsx")
	if err := excel.WriteFile(xlsx, excel.WriteData{Sheets: []excel.WriteSheet{{
		Name: "Sheet1",
		Rows: [][]excel.WriteCell{{{Value: "seed"}}},
	}}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionOpen(xlsx); err != nil {
		t.Fatal(err)
	}
	if err := app.fileCompanionReplaceOffice(xlsx, payload); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) == string(before) {
		t.Fatal("granted .xlsx was not replaced")
	}

	huge := filepath.Join(dir, "huge.xlsx")
	// 360_000 ASCII letters are about 90_000 tokens. Half of the default
	// 88_000-token window is 44_000, so the shared injector truncates this
	// workbook and the host must not write it back.
	cell := strings.Repeat("A", 360_000)
	if err := excel.WriteFile(huge, excel.WriteData{Sheets: []excel.WriteSheet{{
		Name: "Sheet1",
		Rows: [][]excel.WriteCell{{{Value: cell}}},
	}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionOpen(huge); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(huge)
	if err != nil {
		t.Fatal(err)
	}
	tokens := app.GetMaclawLLMConfig().EffectiveContextTokens()
	if tokens != 110_000*80/100 {
		t.Fatalf("live budget context = %d, want default 88000", tokens)
	}
	if !app.fileCompanionExtractTruncated(huge) {
		probe := agent.FilePathPromptPrefix + "\n" + huge + "\n"
		block := agent.ExpandUserSelectedFilePathsWithContext(probe, tokens)
		t.Fatalf("live extract was not truncated, prefix %q", trimForTest(block))
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.FileCompanionReplaceOffice(huge, string(rawPayload)); err == nil {
		t.Fatal("truncated extract was written")
	}
	still, err := os.ReadFile(huge)
	if err != nil {
		t.Fatal(err)
	}
	if string(still) != string(original) {
		t.Fatal("truncated extract changed the workbook")
	}
}

func TestFileCompanionConversationKeepsAFileThatFitsTheTokenBudget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "paper.txt")
	// 100_000 ASCII letters are 25_000 tokens. Half of 88_000 is 44_000.
	body := strings.Repeat("A", 100_000)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &IMMessageHandler{app: &App{testHomeDir: t.TempDir()}}
	turn := fileCompanionUserTurn(path, "文件是什么？", "")
	cfg := corelib.MaclawLLMConfig{ContextLength: 110_000}
	started := h.buildAgentLoopConversationStart("chat", "file-companion:s", turn, "system", desktopLaunchFileCompanion, nil, cfg, nil, 0, nil, nil, nil, true, nil, false, nil)
	text, _ := started.UserContent.(string)
	if !strings.Contains(text, "truncated=false ---") {
		t.Fatalf("companion truncated a fitting file: %s", trimForTest(text))
	}
	if !strings.Contains(text, body) {
		t.Fatal("full body was not injected")
	}
	shared := agent.ExpandUserSelectedFilePathsWithContext(turn, cfg.EffectiveContextTokens())
	if !strings.Contains(shared, "truncated=false ---") {
		t.Fatal("shared injector truncated a file that fits the token budget")
	}
}

type companionCallerWindow struct {
	application.Window
	name string
}

func (w *companionCallerWindow) Name() string { return w.name }

func TestFileCompanionExportGrantDoesNotRestrictMainAPIs(t *testing.T) {
	dir := t.TempDir()
	granted := filepath.Join(dir, "notes.md")
	other := filepath.Join(dir, "other.md")
	if err := os.WriteFile(granted, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	if _, err := app.FileCompanionOpen(granted); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionImportKnowledge(other); !errors.Is(err, errFileCompanionNotGranted) {
		t.Fatalf("companion knowledge import err = %v", err)
	}
	if _, err := app.FileCompanionUploadCloud(other); !errors.Is(err, errFileCompanionNotGranted) {
		t.Fatalf("companion cloud upload err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(app.GetDataDir(), "knowledge.db")); !os.IsNotExist(err) {
		t.Fatalf("ungranted import opened the knowledge store: %v", err)
	}

	companionCtx := context.WithValue(context.Background(), application.WindowKey, &companionCallerWindow{name: "file-companion"})
	if _, err := app.KnowledgeImportFiles(companionCtx, knowledge.DirectoryImportRequest{
		OwnerID:   desktopUserID,
		SaveScope: knowledge.SaveScopePersonal,
	}, []string{other}); !errors.Is(err, errFileCompanionNotGranted) {
		t.Fatalf("companion caller bypassed knowledge grant: %v", err)
	}
	if _, err := app.ImportMobileDocumentFromPath(companionCtx, other); !errors.Is(err, errFileCompanionNotGranted) {
		t.Fatalf("companion caller bypassed cloud grant: %v", err)
	}
	if _, err := os.Stat(filepath.Join(app.GetDataDir(), "knowledge.db")); !os.IsNotExist(err) {
		t.Fatalf("rejected companion caller opened the knowledge store: %v", err)
	}

	mainCtx := context.WithValue(context.Background(), application.WindowKey, &companionCallerWindow{name: "main"})
	if _, err := app.KnowledgeImportFiles(mainCtx, knowledge.DirectoryImportRequest{
		OwnerID:   desktopUserID,
		SaveScope: knowledge.SaveScopePersonal,
	}, []string{other}); err != nil {
		t.Fatalf("main knowledge import was rejected by the companion grant: %v", err)
	}
	_, err := app.ImportMobileDocumentFromPath(context.Background(), granted)
	if errors.Is(err, errFileCompanionNotGranted) {
		t.Fatal("main cloud upload was rejected by the companion grant")
	}
	if err == nil || !strings.Contains(err.Error(), "MaClaw Hub login is required") {
		t.Fatalf("main upload err = %v", err)
	}
}

func TestFileCompanionOpenRestoresSideFileAndMemoryTranscript(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(path, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	canonical, err := fileCompanionCanonicalPath(path)
	if err != nil {
		t.Fatal(err)
	}
	sessionID := fileCompanionSessionID(canonical)
	userID := "file-companion:" + sessionID
	side := filepath.Join(app.GetDataDir(), "file-companion", "sessions", sessionID+".json")
	if err := os.MkdirAll(filepath.Dir(side), 0o755); err != nil {
		t.Fatal(err)
	}
	storedUser := "总结这一段\n\n选中的原文：\nhello\n\n" + agent.FilePathPromptPrefix + "\n" + path + "\n"
	payload := map[string]interface{}{
		"sessions": map[string]interface{}{
			userID: map[string]interface{}{
				"entries": []agent.ConversationEntry{
					{Role: "user", Content: storedUser},
					{Role: "assistant", Content: "这是一段说明", ReasoningContent: "先看目录"},
					{Role: "tool", Content: "hidden"},
				},
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(side, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := app.FileCompanionOpen(path)
	if err != nil {
		t.Fatal(err)
	}
	if app.fileCompanionHandler() != nil {
		t.Fatal("opening a file built the IM handler")
	}
	if len(doc.Messages) != 2 || doc.Messages[0].Role != "user" || doc.Messages[0].Text != "总结这一段" {
		t.Fatalf("restored messages = %#v", doc.Messages)
	}
	if doc.Messages[1].Role != "assistant" || doc.Messages[1].Text != "这是一段说明" || doc.Messages[1].Reasoning != "先看目录" {
		t.Fatalf("assistant message = %#v", doc.Messages[1])
	}

	mem := agent.NewConversationMemory()
	defer mem.Stop()
	mem.Append(userID, agent.ConversationEntry{Role: "user", Content: "内存原文\n\n选中的原文：\n选区\n\n" + agent.FilePathPromptPrefix + "\n" + path + "\n"})
	mem.Append(userID, agent.ConversationEntry{Role: "assistant", Content: "内存回答", ReasoningContent: "内存里的思考"})
	setFileCompanionTestHandler(app, &IMMessageHandler{app: app, memory: mem})
	again, err := app.FileCompanionOpen(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Messages) != 2 || again.Messages[0].Text != "内存原文" || again.Messages[1].Text != "内存回答" || again.Messages[1].Reasoning != "内存里的思考" {
		t.Fatalf("memory messages = %#v", again.Messages)
	}
}

func TestFileCompanionDeliverTurnReplacesOfficeOutsideTheLoop(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	dir := t.TempDir()
	xlsx := filepath.Join(dir, "book.xlsx")
	if err := excel.WriteFile(xlsx, excel.WriteData{Sheets: []excel.WriteSheet{{
		Name: "Sheet1",
		Rows: [][]excel.WriteCell{{{Value: "seed"}}},
	}}}); err != nil {
		t.Fatal(err)
	}
	doc, err := app.FileCompanionOpen(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	grant, canonical, err := app.fileCompanionGrant(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	st := app.companionRuntime()
	st.mu.Lock()
	st.recordEvents = true
	st.mu.Unlock()
	userID := "file-companion:" + doc.SessionID
	chat := &IMAgentResponse{Text: "这个表只有一行种子数据"}
	if err := app.fileCompanionDeliverTurn(xlsx, grant, canonical, doc.SessionID, userID, "req-chat", "", -1, chat); err != nil {
		t.Fatal(err)
	}
	same, err := os.ReadFile(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	if string(same) != string(before) {
		t.Fatal("ordinary chat replaced the workbook")
	}
	if chat.LocalFilePath != "" {
		t.Fatal("ordinary chat set local_file_path")
	}

	reply := "```json\n" + `{"sheets":[{"name":"Sheet1","rows":[[{"value":"replaced"}]]}]}` + "\n```"
	resp := &IMAgentResponse{Text: reply}
	if err := app.fileCompanionDeliverTurn(xlsx, grant, canonical, doc.SessionID, userID, "req-office", "", -1, resp); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) == string(before) {
		t.Fatal("model office payload did not replace the workbook")
	}
	if resp.LocalFilePath != canonical {
		t.Fatalf("local_file_path = %q", resp.LocalFilePath)
	}
	if app.fileCompanionHandler() != nil {
		t.Fatal("office replace started an IM handler")
	}
	st.mu.Lock()
	recorded := append([]recordedCompanionEvent(nil), st.events...)
	st.mu.Unlock()
	saw := false
	for _, ev := range recorded {
		if ev.Name != "ai-assistant-response" {
			continue
		}
		if strings.Contains(ev.Data, `"session_key":"`+userID+`"`) && strings.Contains(ev.Data, `"local_file_path"`) {
			saw = true
		}
		if strings.Contains(ev.Data, "seed") {
			t.Fatal("office event included the sheet body")
		}
	}
	if !saw {
		t.Fatal("office reply was not emitted with local_file_path")
	}

	pptxPath := filepath.Join(dir, "deck.pptx")
	if _, err := agent.WritePPTXDetailed(map[string]interface{}{
		"file_path": pptxPath,
		"data": map[string]interface{}{
			"title":  "Seed",
			"slides": []interface{}{map[string]interface{}{"title": "Old", "bullets": []string{"a"}}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	deck, err := app.FileCompanionOpen(pptxPath)
	if err != nil {
		t.Fatal(err)
	}
	deckGrant, deckCanonical, err := app.fileCompanionGrant(pptxPath)
	if err != nil {
		t.Fatal(err)
	}
	deckBefore, err := os.ReadFile(pptxPath)
	if err != nil {
		t.Fatal(err)
	}
	deckResp := &IMAgentResponse{Text: `{"title":"Next","slides":[{"title":"New","bullets":["b"]}]}`}
	if err := app.fileCompanionDeliverTurn(pptxPath, deckGrant, deckCanonical, deck.SessionID, "file-companion:"+deck.SessionID, "req-pptx", "", -1, deckResp); err != nil {
		t.Fatal(err)
	}
	deckAfter, err := os.ReadFile(pptxPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(deckAfter) == string(deckBefore) {
		t.Fatal("model deck payload did not replace the pptx")
	}
	if deckResp.LocalFilePath != deckCanonical {
		t.Fatalf("pptx local_file_path = %q", deckResp.LocalFilePath)
	}
}

func TestFileCompanionDeliverTurnAppendsSelectionAndReportsRefusal(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(path, []byte("alpha beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := app.FileCompanionOpen(path)
	if err != nil {
		t.Fatal(err)
	}
	grant, canonical, err := app.fileCompanionGrant(path)
	if err != nil {
		t.Fatal(err)
	}
	userID := "file-companion:" + doc.SessionID
	resp := &IMAgentResponse{Text: "gamma"}
	if err := app.fileCompanionDeliverTurn(path, grant, canonical, doc.SessionID, userID, "req-append", "beta", -1, resp); err != nil {
		t.Fatal(err)
	}
	assertBytes(t, path, "alpha beta\n\ngamma")
	if resp.LocalFilePath != canonical || resp.Error != "" {
		t.Fatalf("append resp path=%q err=%q", resp.LocalFilePath, resp.Error)
	}

	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	refused := &IMAgentResponse{Text: "delta"}
	if err := app.fileCompanionDeliverTurn(path, grant, canonical, doc.SessionID, userID, "req-refuse", "gamma", -1, refused); err == nil {
		t.Fatal("read-only append was accepted")
	}
	if refused.Error == "" || refused.LocalFilePath != "" {
		t.Fatalf("refusal resp path=%q err=%q", refused.LocalFilePath, refused.Error)
	}
	assertBytes(t, path, "alpha beta\n\ngamma")
}

func TestFileCompanionCancelKeepsTheFileAndTheNextTurn(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	t.Cleanup(func() {
		if app.fileCompanionHandler() != nil && app.fileCompanionHandler().memory != nil {
			app.fileCompanionHandler().memory.Stop()
		}
	})
	app.seedFileCompanionPaths(nil)
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(path, []byte("alpha beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeCompanionSideTranscript(t, app, path, "旧问题", "旧回答"); err != nil {
		t.Fatal(err)
	}
	doc, err := app.FileCompanionOpen(path)
	if err != nil {
		t.Fatal(err)
	}
	userID := "file-companion:" + doc.SessionID
	gen := app.fileCompanionChatGen(userID)
	started := make(chan struct{})
	release := make(chan struct{})
	var startedOnce sync.Once
	var releaseOnce sync.Once
	letGo := func() { releaseOnce.Do(func() { close(release) }) }
	defer letGo()
	prev := fileCompanionTurnModelHook
	fileCompanionTurnModelHook = func(msg IMUserMessage) *IMAgentResponse {
		if msg.RequestID == "turn-1" {
			startedOnce.Do(func() { close(started) })
			<-release
			return &IMAgentResponse{Text: "不该写回"}
		}
		return &IMAgentResponse{Text: "第二问写回"}
	}
	t.Cleanup(func() { fileCompanionTurnModelHook = prev })

	errCh := make(chan error, 1)
	go func() {
		errCh <- app.SendFileCompanionMessage(FileCompanionTurnRequest{
			Path:      path,
			Text:      "改一下",
			Selection: "beta",
			RequestID: "turn-1",
		})
	}()
	select {
	case <-started:
	case err := <-errCh:
		t.Fatalf("turn ended before the model: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not start")
	}
	if err := app.CancelFileCompanionGeneration(path, "turn-1"); err != nil {
		t.Fatal(err)
	}
	if !app.fileCompanionChatStopped("turn-1") {
		t.Fatal("cancel did not mark this request")
	}
	if app.fileCompanionChatStopped("turn-2") {
		t.Fatal("cancel marked the next request")
	}
	if got := app.fileCompanionChatGen(userID); got != gen {
		t.Fatalf("chat gen %d -> %d", gen, got)
	}
	letGo()
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
	assertBytes(t, path, "alpha beta")
	if got := app.fileCompanionChatGen(userID); got != gen {
		t.Fatalf("chat gen after the turn %d -> %d", gen, got)
	}
	side := filepath.Join(app.GetDataDir(), "file-companion", "sessions", doc.SessionID+".json")
	entries, err := agent.LoadSeparateSessionEntries(side, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[1].Content != "旧回答" {
		t.Fatalf("side transcript = %#v", entries)
	}
	again, err := app.FileCompanionOpen(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Messages) < 2 || again.Messages[1].Text != "旧回答" {
		t.Fatalf("open chat = %#v", again.Messages)
	}

	if err := app.SendFileCompanionMessage(FileCompanionTurnRequest{
		Path:      path,
		Text:      "再改一下",
		Selection: "beta",
		RequestID: "turn-2",
	}); err != nil {
		t.Fatal(err)
	}
	assertBytes(t, path, "alpha beta\n\n第二问写回")
}

func TestFileCompanionCancelDuringPublishWritesNothing(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	app.seedFileCompanionPaths(nil)
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	const original = "alpha beta\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := app.FileCompanionOpen(path)
	if err != nil {
		t.Fatal(err)
	}
	grant, canonical, err := app.fileCompanionGrant(path)
	if err != nil {
		t.Fatal(err)
	}
	userID := "file-companion:" + doc.SessionID
	reached := false
	fileCompanionBeforeCommitHook = func() {
		reached = true
		if err := app.CancelFileCompanionGeneration(path, "turn-1"); err != nil {
			t.Errorf("cancel: %v", err)
		}
	}
	t.Cleanup(func() { fileCompanionBeforeCommitHook = nil })
	resp := &IMAgentResponse{Text: "不该写回"}
	if err := app.fileCompanionDeliverTurn(path, grant, canonical, doc.SessionID, userID, "turn-1", "beta", -1, resp); err != nil {
		t.Fatal(err)
	}
	if !reached {
		t.Fatal("publish did not reach the commit")
	}
	if resp.LocalFilePath != "" || resp.Error != "" || resp.Text != "不该写回" {
		t.Fatalf("cancelled reply = %+v", resp)
	}
	assertBytes(t, path, original)
	// A reader save is not this turn. The stop bit does not block it.
	saved, err := app.FileCompanionSaveText(path, "读者自己的修改\n", grant.LoadedHash)
	if err != nil || !saved.Saved {
		t.Fatalf("reader save = %+v err=%v", saved, err)
	}
	assertBytes(t, path, "读者自己的修改\n")

	xlsx := filepath.Join(dir, "book.xlsx")
	if err := excel.WriteFile(xlsx, excel.WriteData{Sheets: []excel.WriteSheet{{
		Name: "Sheet1",
		Rows: [][]excel.WriteCell{{{Value: "seed"}}},
	}}}); err != nil {
		t.Fatal(err)
	}
	office, err := app.FileCompanionOpen(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	officeGrant, officeCanonical, err := app.fileCompanionGrant(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	reached = false
	fileCompanionBeforeCommitHook = func() {
		reached = true
		if err := app.CancelFileCompanionGeneration(xlsx, "office-1"); err != nil {
			t.Errorf("cancel office: %v", err)
		}
	}
	reply := "```json\n" + `{"sheets":[{"name":"Sheet1","rows":[[{"value":"replaced"}]]}]}` + "\n```"
	officeResp := &IMAgentResponse{Text: reply}
	if err := app.fileCompanionDeliverTurn(xlsx, officeGrant, officeCanonical, office.SessionID, "file-companion:"+office.SessionID, "office-1", "", -1, officeResp); err != nil {
		t.Fatal(err)
	}
	if !reached {
		t.Fatal("office publish did not reach the commit")
	}
	if officeResp.LocalFilePath != "" {
		t.Fatalf("cancelled office path %q", officeResp.LocalFilePath)
	}
	after, err := os.ReadFile(xlsx)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("cancel during office publish replaced the workbook")
	}
}

func setFileCompanionTestHandler(app *App, handler *IMMessageHandler) {
	st := app.companionRuntime()
	st.mu.Lock()
	st.handler = handler
	st.mu.Unlock()
}

func assertBytes(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}

func trimForTest(text string) string {
	if len(text) > 240 {
		return text[:240]
	}
	return text
}

func TestFileCompanionProjectSessionKeepsTheSyncedChatWhenATurnSaves(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	t.Cleanup(func() {
		if app.fileCompanionHandler() != nil && app.fileCompanionHandler().memory != nil {
			app.fileCompanionHandler().memory.Stop()
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	app.ctx = ctx
	app.seedFileCompanionPaths(nil)
	sessionID := "fc_syncedchat"
	userID := "file-companion:" + sessionID
	if err := app.ensureFileCompanionHandler(userID, sessionID); err != nil {
		t.Fatal(err)
	}
	oldChat := []FileCompanionMessage{{Role: "user", Text: "旧问题"}, {Role: "assistant", Text: "旧回答"}}
	if err := app.writeFileCompanionProjectSession(sessionID, oldChat); err != nil {
		t.Fatal(err)
	}
	app.fileCompanionHandler().beginInFlightTurn(userID, "旧问题", &LoopContext{})
	synced := []FileCompanionMessage{{Role: "user", Text: "分享者的新问题"}, {Role: "assistant", Text: "分享者的新回答", Reasoning: "先看更新"}}
	if err := app.writeFileCompanionProjectSession(sessionID, synced); err != nil {
		t.Fatal(err)
	}
	app.fileCompanionHandler().saveConversationHistoryTimed(userID, []agent.ConversationEntry{
		{Role: "user", Content: "旧问题"},
		{Role: "assistant", Content: "旧回答"},
	}, nil)
	history := app.fileCompanionHistory(sessionID)
	if len(history) != 2 || history[0].Text != "分享者的新问题" || history[1].Text != "分享者的新回答" || history[1].Reasoning != "先看更新" {
		t.Fatalf("synced chat = %#v", history)
	}
	side := filepath.Join(app.GetDataDir(), "file-companion", "sessions", sessionID+".json")
	entries, err := agent.LoadSeparateSessionEntries(side, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[1].Content != "分享者的新回答" {
		t.Fatalf("persisted synced chat = %#v", entries)
	}
	app.fileCompanionHandler().beginInFlightTurn(userID, "下一问", &LoopContext{})
	app.fileCompanionHandler().saveConversationHistoryTimed(userID, []agent.ConversationEntry{
		{Role: "user", Content: "分享者的新问题"},
		{Role: "assistant", Content: "分享者的新回答"},
		{Role: "user", Content: "下一问"},
		{Role: "assistant", Content: "新的回答"},
	}, nil)
	history = app.fileCompanionHistory(sessionID)
	if len(history) != 4 || history[3].Text != "新的回答" {
		t.Fatalf("chat after a new turn = %#v", history)
	}
}

func TestFileCompanionProjectSessionKeepsTheSyncedChatWhenHistoryWasLoadedFirst(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	t.Cleanup(func() {
		if app.fileCompanionHandler() != nil && app.fileCompanionHandler().memory != nil {
			app.fileCompanionHandler().memory.Stop()
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	app.ctx = ctx
	app.seedFileCompanionPaths(nil)
	sessionID := "fc_snapchat"
	userID := "file-companion:" + sessionID
	oldChat := []FileCompanionMessage{{Role: "user", Text: "旧问题"}, {Role: "assistant", Text: "旧回答"}}
	if err := app.writeFileCompanionProjectSession(sessionID, oldChat); err != nil {
		t.Fatal(err)
	}
	loaded, gen, ok := app.fileCompanionSnapshotChat(userID)
	if !ok || len(loaded) != 2 || loaded[1].Content != "旧回答" {
		t.Fatalf("snapshot ok=%v gen=%d entries=%#v", ok, gen, loaded)
	}
	synced := []FileCompanionMessage{{Role: "user", Text: "分享者的新问题"}, {Role: "assistant", Text: "分享者的新回答", Reasoning: "先看更新"}}
	if err := app.writeFileCompanionProjectSession(sessionID, synced); err != nil {
		t.Fatal(err)
	}
	if err := app.ensureFileCompanionHandler(userID, sessionID); err != nil {
		t.Fatal(err)
	}
	app.fileCompanionHandler().beginInFlightTurnAtGen(userID, "旧问题", &LoopContext{}, gen)
	app.fileCompanionHandler().saveConversationHistoryTimed(userID, loaded, nil)
	history := app.fileCompanionHistory(sessionID)
	if len(history) != 2 || history[0].Text != "分享者的新问题" || history[1].Text != "分享者的新回答" || history[1].Reasoning != "先看更新" {
		t.Fatalf("synced chat = %#v", history)
	}
	side := filepath.Join(app.GetDataDir(), "file-companion", "sessions", sessionID+".json")
	entries, err := agent.LoadSeparateSessionEntries(side, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[1].Content != "分享者的新回答" {
		t.Fatalf("persisted synced chat = %#v", entries)
	}

	next := []FileCompanionMessage{{Role: "user", Text: "又一次更新"}, {Role: "assistant", Text: "更新后的回答"}}
	if err := app.writeFileCompanionProjectSession(sessionID, next); err != nil {
		t.Fatal(err)
	}
	loaded, gen2, ok := app.fileCompanionSnapshotChat(userID)
	if !ok || gen2 == gen || len(loaded) != 2 || loaded[1].Content != "更新后的回答" {
		t.Fatalf("second snapshot ok=%v gen=%d then %d entries=%#v", ok, gen, gen2, loaded)
	}
	app.fileCompanionHandler().beginInFlightTurnAtGen(userID, "下一问", &LoopContext{}, gen2)
	extended := append(append([]agent.ConversationEntry{}, loaded...),
		agent.ConversationEntry{Role: "user", Content: "下一问"},
		agent.ConversationEntry{Role: "assistant", Content: "新的回答"},
	)
	app.fileCompanionHandler().saveConversationHistoryTimed(userID, extended, nil)
	history = app.fileCompanionHistory(sessionID)
	if len(history) != 4 || history[0].Text != "又一次更新" || history[3].Text != "新的回答" {
		t.Fatalf("chat after a matching snapshot = %#v", history)
	}
	entries, err = agent.LoadSeparateSessionEntries(side, userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || entries[3].Content != "新的回答" {
		t.Fatalf("persisted chat after the new turn = %#v", entries)
	}
}

func TestFileCompanionIsClearCommand(t *testing.T) {
	for _, text := range []string{"/clear", "  /CLEAR  ", "／clear", "/new", "/reset", "\uFEFF/clear"} {
		if !fileCompanionIsClearCommand(text) {
			t.Fatalf("%q should clear the companion chat", text)
		}
	}
	for _, text := range []string{"/clear now", "clear", "/help", "总结一下"} {
		if fileCompanionIsClearCommand(text) {
			t.Fatalf("%q should stay a normal question", text)
		}
	}
}

func TestFileCompanionClearDropsChatAndLeavesTheFile(t *testing.T) {
	app := &App{testHomeDir: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	app.ctx = ctx
	app.seedFileCompanionPaths(nil)
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	other := filepath.Join(dir, "other.md")
	if err := os.WriteFile(path, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeCompanionSideTranscript(t, app, path, "总结一下", "这是摘要"); err != nil {
		t.Fatal(err)
	}
	if err := writeCompanionSideTranscript(t, app, other, "另一份", "还在"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionOpen(path); err != nil {
		t.Fatal(err)
	}
	if _, err := app.FileCompanionOpen(other); err != nil {
		t.Fatal(err)
	}
	opened, err := app.FileCompanionOpen(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(opened.Messages) != 2 || opened.Messages[1].Text != "这是摘要" {
		t.Fatalf("seeded chat = %#v", opened.Messages)
	}
	canonical, err := fileCompanionCanonicalPath(path)
	if err != nil {
		t.Fatal(err)
	}
	userID := "file-companion:" + fileCompanionSessionID(canonical)
	if err := app.ensureFileCompanionHandler(userID, fileCompanionSessionID(canonical)); err != nil {
		t.Fatal(err)
	}
	app.fileCompanionHandler().beginInFlightTurn(userID, "总结一下", &LoopContext{})
	st := app.companionRuntime()
	st.mu.Lock()
	st.recordEvents = true
	st.mu.Unlock()

	if err := app.SendFileCompanionMessage(FileCompanionTurnRequest{Path: path, Text: "/clear"}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "alpha" {
		t.Fatalf("file body = %q", body)
	}
	st.mu.Lock()
	for _, ev := range st.events {
		if ev.Name == "ai-assistant-response" {
			t.Fatal("/clear asked the model")
		}
	}
	st.mu.Unlock()
	if loaded := app.fileCompanionHandler().memory.Load(userID); len(loaded) != 0 {
		t.Fatalf("memory after /clear = %#v", loaded)
	}
	side := filepath.Join(app.GetDataDir(), "file-companion", "sessions", fileCompanionSessionID(canonical)+".json")
	if _, statErr := os.Stat(side); !os.IsNotExist(statErr) {
		t.Fatalf("side file after /clear: %v", statErr)
	}
	app.fileCompanionHandler().saveConversationHistoryTimed(userID, []agent.ConversationEntry{
		{Role: "user", Content: "总结一下"},
		{Role: "assistant", Content: "这是摘要"},
	}, nil)
	if loaded := app.fileCompanionHandler().memory.Load(userID); len(loaded) != 0 {
		t.Fatalf("stale turn restored the chat: %#v", loaded)
	}
	again, err := app.FileCompanionOpen(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Messages) != 0 {
		t.Fatalf("reopen restored %#v", again.Messages)
	}
	kept, err := app.FileCompanionOpen(other)
	if err != nil {
		t.Fatal(err)
	}
	if len(kept.Messages) != 2 || kept.Messages[0].Text != "另一份" || kept.Messages[1].Text != "还在" {
		t.Fatalf("other file chat = %#v", kept.Messages)
	}

	app.fileCompanionHandler().beginInFlightTurn(userID, "下一问", &LoopContext{})
	app.fileCompanionHandler().saveConversationHistoryTimed(userID, []agent.ConversationEntry{
		{Role: "user", Content: "下一问"},
		{Role: "assistant", Content: "新的回答"},
	}, nil)
	if loaded := app.fileCompanionHandler().memory.Load(userID); len(loaded) != 2 {
		t.Fatalf("chat after a new turn = %#v", loaded)
	}

	if err := app.ClearFileCompanionChat(filepath.Join(dir, "missing.md")); !errors.Is(err, errFileCompanionNotGranted) {
		t.Fatalf("ungranted clear err = %v", err)
	}
	mainApp := &App{testHomeDir: t.TempDir()}
	if err := mainApp.ClearFileCompanionChat(path); !errors.Is(err, errFileCompanionNotGranted) {
		t.Fatalf("ungranted clear err = %v", err)
	}
}

func writeCompanionSideTranscript(t *testing.T, app *App, path, userText, assistantText string) error {
	t.Helper()
	canonical, err := fileCompanionCanonicalPath(path)
	if err != nil {
		return err
	}
	sessionID := fileCompanionSessionID(canonical)
	userID := "file-companion:" + sessionID
	side := filepath.Join(app.GetDataDir(), "file-companion", "sessions", sessionID+".json")
	if err := os.MkdirAll(filepath.Dir(side), 0o755); err != nil {
		return err
	}
	payload := map[string]interface{}{
		"sessions": map[string]interface{}{
			userID: map[string]interface{}{
				"entries": []agent.ConversationEntry{
					{Role: "user", Content: userText},
					{Role: "assistant", Content: assistantText},
				},
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return os.WriteFile(side, raw, 0o644)
}
