package guiapp

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestBubaoSelectDeleteTargetsWhitelistAndMultilingual(t *testing.T) {
	origCfg := bubaoDeleteSelectConfig
	origAsk := bubaoDeleteSelectAskLLM
	defer func() {
		bubaoDeleteSelectConfig = origCfg
		bubaoDeleteSelectAskLLM = origAsk
	}()

	bubaoDeleteSelectConfig = func(a *App) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{Model: "test"}, true
	}
	bubaoDeleteSelectAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, sys, user string) (string, error) {
		// 模拟模型同时返回合法 ID、重复 ID 和一个编造的 ID。
		return `{"ids":["t1","t3","t1","invented-999"],"summary":"天気"}`, nil
	}

	app := &App{}
	res := app.BubaoSelectDeleteTargets(BubaoDeleteSelectRequest{
		Text: "天気のタスクを全部消して",
		Lang: "ja",
		Candidates: []BubaoDeleteCandidate{
			{ID: "t1", Name: "上海天气", Status: "已完成"},
			{ID: "t2", Name: "写一段致辞", Status: "已完成"},
			{ID: "t3", Name: "Beijing Weather PDF", Status: "已完成"},
		},
	})
	if !res.Used {
		t.Fatalf("expected used=true, got %+v", res)
	}
	if len(res.IDs) != 2 || res.IDs[0] != "t1" || res.IDs[1] != "t3" {
		t.Fatalf("whitelist filtering failed: got %+v", res.IDs)
	}
	if res.Summary != "天気" {
		t.Fatalf("unexpected summary: %q", res.Summary)
	}
}

func TestBubaoSelectDeleteTargetsFallbackOnModelFailure(t *testing.T) {
	origCfg := bubaoDeleteSelectConfig
	origAsk := bubaoDeleteSelectAskLLM
	defer func() {
		bubaoDeleteSelectConfig = origCfg
		bubaoDeleteSelectAskLLM = origAsk
	}()

	bubaoDeleteSelectConfig = func(a *App) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{Model: "test"}, true
	}
	bubaoDeleteSelectAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, sys, user string) (string, error) {
		return "", errors.New("502 bad gateway")
	}

	app := &App{}
	res := app.BubaoSelectDeleteTargets(BubaoDeleteSelectRequest{
		Text:       "delete all weather tasks",
		Candidates: []BubaoDeleteCandidate{{ID: "t1", Name: "上海天气"}},
	})
	if res.Used || len(res.IDs) != 0 {
		t.Fatalf("expected graceful fallback used=false, got %+v", res)
	}
}

func TestBubaoSelectDeleteTargetsEnrichesChatCountsAndMetadata(t *testing.T) {
	origCfg := bubaoDeleteSelectConfig
	origAsk := bubaoDeleteSelectAskLLM
	origNow := bubaoDeleteSelectNow
	defer func() {
		bubaoDeleteSelectConfig = origCfg
		bubaoDeleteSelectAskLLM = origAsk
		bubaoDeleteSelectNow = origNow
	}()

	bubaoDeleteSelectNow = func() time.Time {
		return time.Date(2026, 12, 25, 19, 40, 0, 0, time.Local)
	}

	tmpDir := t.TempDir()
	persist := NewProjectTabSessionPersistForBaseDir(tmpDir)
	defer persist.Close()

	emptyPath := normalizeProjectSessionPath(filepath.Join(tmpDir, "tasks", "empty-task"))
	chatPath := normalizeProjectSessionPath(filepath.Join(tmpDir, "tasks", "chat-task"))

	if err := persist.SaveSession(&TabSessionData{
		TabID:       "tab-empty",
		ProjectPath: emptyPath,
		Conversation: []interface{}{},
	}); err != nil {
		t.Fatalf("SaveSession empty failed: %v", err)
	}
	if err := persist.SaveSession(&TabSessionData{
		TabID:       "tab-chat",
		ProjectPath: chatPath,
		Conversation: []interface{}{
			map[string]interface{}{"role": "user", "content": "北京天气"},
			map[string]interface{}{"role": "assistant", "content": "晴天 12°C"},
		},
	}); err != nil {
		t.Fatalf("SaveSession chat failed: %v", err)
	}

	counts, err := persist.ProjectMessageCounts()
	if err != nil {
		t.Fatalf("ProjectMessageCounts failed: %v", err)
	}
	if counts[emptyPath] != 0 || counts[chatPath] != 2 {
		t.Fatalf("unexpected counts: %+v", counts)
	}

	var capturedUserPrompt string
	bubaoDeleteSelectConfig = func(a *App) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{Model: "test"}, true
	}
	bubaoDeleteSelectAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, sys, user string) (string, error) {
		capturedUserPrompt = user
		return `{"ids":["0"],"summary":"空任务"}`, nil
	}

	app := &App{projectTabSessionPersist: persist}
	res := app.BubaoSelectDeleteTargets(BubaoDeleteSelectRequest{
		Text: "帮我删除一些空任务（没有聊天记录的任务）",
		Lang: "zh",
		Candidates: []BubaoDeleteCandidate{
			{
				ID:           "0",
				Name:         "新建任务",
				Status:       "待处理",
				ProjectPath:  emptyPath,
				CreatedAt:    "2026-12-20T10:00:00Z",
				WorkingDir:   filepath.Join(tmpDir, "my-secret-parent", "aicoder"),
				Pinned:       false,
			},
			{
				ID:           "1",
				Name:         "北京天气",
				Status:       "已完成",
				ProjectPath:  chatPath,
				LastActivity: "2026-12-25T11:00:00Z",
				Pinned:       true,
			},
		},
	})
	if !res.Used || len(res.IDs) != 1 || res.IDs[0] != "0" {
		t.Fatalf("expected empty task 0 to be selected, got %+v", res)
	}
	if res.Summary != "空任务" {
		t.Fatalf("unexpected summary: %q", res.Summary)
	}
	for _, want := range []string{
		"Current time: 2026-12-25 19:40",
		"messages=0 | empty_chat=true",
		"messages=2 | empty_chat=false",
		"project=aicoder",
		"pinned=true",
	} {
		if !strings.Contains(capturedUserPrompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, capturedUserPrompt)
		}
	}
	if strings.Contains(capturedUserPrompt, "my-secret-parent") {
		t.Fatalf("prompt leaked absolute parent path:\n%s", capturedUserPrompt)
	}
}

func TestBubaoSelectDeleteTargetsMovesSentenceSummaryToNote(t *testing.T) {
	origCfg := bubaoDeleteSelectConfig
	origAsk := bubaoDeleteSelectAskLLM
	defer func() {
		bubaoDeleteSelectConfig = origCfg
		bubaoDeleteSelectAskLLM = origAsk
	}()

	bubaoDeleteSelectConfig = func(a *App) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{Model: "test"}, true
	}
	bubaoDeleteSelectAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, sys, user string) (string, error) {
		return `{"ids":[],"summary":"无法从任务列表中识别空任务，因为缺少聊天记录数据。"}`, nil
	}

	app := &App{}
	res := app.BubaoSelectDeleteTargets(BubaoDeleteSelectRequest{
		Text:       "帮我删除一些空任务",
		Candidates: []BubaoDeleteCandidate{{ID: "0", Name: "北京天气"}},
	})
	if !res.Used || len(res.IDs) != 0 {
		t.Fatalf("expected empty matched ids, got %+v", res)
	}
	if res.Summary != "" {
		t.Fatalf("expected sentence summary to be cleared, got %q", res.Summary)
	}
	if !strings.Contains(res.Note, "无法从任务列表中识别空任务") {
		t.Fatalf("expected explanation moved to note, got %q", res.Note)
	}
}

func TestBubaoBoardIntentFactSheetRowMetaAvoidsDuplicateRows(t *testing.T) {
	zero := 0
	two := 2
	sheet := bubaoBoardIntentFactSheet(BubaoBoardIntentRequest{
		Text: "有几个空任务？",
		Lang: "zh",
		Rows: []string{"新建任务", "北京天气"},
		RowMeta: []BubaoBoardRowMeta{
			{Name: "新建任务", Status: "待处理", MessageCount: &zero},
			{Name: "北京天气", Status: "已完成", MessageCount: &two, Pinned: true},
		},
	})
	if !strings.Contains(sheet, `"row_meta"`) || !strings.Contains(sheet, `"empty_chat":true`) {
		t.Fatalf("expected row_meta with empty_chat in fact sheet: %s", sheet)
	}
	if strings.Contains(sheet, `"rows":[`) {
		t.Fatalf("expected duplicate rows array to be omitted when row_meta is present: %s", sheet)
	}
}
