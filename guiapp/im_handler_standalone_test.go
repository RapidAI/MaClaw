package guiapp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	corememory "github.com/RapidAI/CodeClaw/corelib/memory"
)

type staticTaskClassifier string

func (s staticTaskClassifier) Classify(_, _ string, _ int) (string, error) {
	return string(s), nil
}

type taskClassifierFunc func(systemPrompt, userMessage string, timeoutSec int) (string, error)

func (f taskClassifierFunc) Classify(systemPrompt, userMessage string, timeoutSec int) (string, error) {
	return f(systemPrompt, userMessage, timeoutSec)
}

func TestStandaloneWebSearchUsesInjectedStrategyWithoutApp(t *testing.T) {
	strategy := corelib.WebSearchStrategy{
		Version: corelib.WebSearchStrategyVersion,
		Preset:  corelib.WebSearchPresetCustom,
		Mode:    corelib.WebSearchModePriority,
		Engines: []corelib.WebSearchEngineConfig{{
			ID: "bing_cn", Enabled: false, Priority: 1,
		}},
		BrowserFallbackEnabled:  false,
		BrowserFallbackEngineID: "bing_cn",
		MinResultsBeforeHedge:   3,
	}
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		WebSearchStrategyFunc: func() corelib.WebSearchStrategy { return strategy },
	})
	defer h.memory.Stop()

	got := h.toolWebSearch(map[string]interface{}{"query": "standalone regression"})
	if !strings.Contains(got, "no enabled web search engines") {
		t.Fatalf("toolWebSearch() = %q, want deterministic disabled-engine error", got)
	}
}

func TestStandaloneWebSearchStrategyDefaultsToMainland(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{})
	defer h.memory.Stop()

	strategy := h.getWebSearchStrategy()
	if strategy.Preset != corelib.WebSearchPresetMainland {
		t.Fatalf("preset = %q, want %q", strategy.Preset, corelib.WebSearchPresetMainland)
	}
	want := []string{"bing_cn", "baidu", "duckduckgo", "google", "yuanbao"}
	if len(strategy.Engines) < len(want) {
		t.Fatalf("engines = %#v", strategy.Engines)
	}
	for i, id := range want {
		engine := strategy.Engines[i]
		if engine.ID != id || (id == "yuanbao" && engine.Enabled) {
			t.Fatalf("engine %d = %#v, want %s", i, engine, id)
		}
	}
}

func TestNewIMMessageHandlerStandalone_MinimalConfig(t *testing.T) {
	// Minimal config — only LLM config is truly required for the agent to function.
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{
				URL:   "http://localhost:8080/v1",
				Model: "test-model",
				Key:   "test-key",
			}
		},
	})
	defer h.memory.Stop()

	if h == nil {
		t.Fatal("expected non-nil handler")
	}
	if h.app != nil {
		t.Fatal("standalone handler should have nil app")
	}
	if h.registry == nil {
		t.Fatal("expected non-nil tool registry")
	}
	if h.memory == nil {
		t.Fatal("expected non-nil conversation memory")
	}
	if h.client == nil {
		t.Fatal("expected non-nil HTTP client")
	}
}

func TestNewIMMessageHandlerStandalone_DefaultResponseHeaderTimeout(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: "http://test", Model: "m", Key: "k"}
		},
	})
	defer h.memory.Stop()

	transport, ok := h.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("client transport = %T, want *http.Transport", h.client.Transport)
	}
	want := time.Duration(corelib.DefaultLLMTimeoutSec) * time.Second
	if transport.ResponseHeaderTimeout != want {
		t.Fatalf("ResponseHeaderTimeout = %s, want %s", transport.ResponseHeaderTimeout, want)
	}
}

func TestNewIMMessageHandlerStandalone_AccessorsWork(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: "http://test", Model: "m", Key: "k"}
		},
		MaxIterationsFunc: func() int { return 50 },
	})
	defer h.memory.Stop()

	// LLM config accessor
	cfg := h.getMaclawLLMConfig()
	if cfg.URL != "http://test" {
		t.Errorf("expected URL=http://test, got %q", cfg.URL)
	}

	// LLM configured check
	if !h.isMaclawLLMConfigured() {
		t.Error("expected LLM to be configured")
	}

	// Max iterations
	if n := h.getMaclawAgentMaxIterations(); n != 50 {
		t.Errorf("expected 50 iterations, got %d", n)
	}

	// Pro mode defaults to true
	if !h.isProMode() {
		t.Error("expected pro mode to default to true")
	}

	// Nil optional accessors should return nil gracefully (not panic).
	if h.getUnifiedClassifier() == nil {
		t.Error("expected default unified classifier")
	}
	if h.getSkillExecutor() != nil {
		t.Error("expected nil skill executor")
	}
	if h.getAuditLog() != nil {
		t.Error("expected nil audit log")
	}
}

func TestEnsureSSHManagerIsPerHandler(t *testing.T) {
	newHandler := func() *IMMessageHandler {
		h := NewIMMessageHandlerStandalone(StandaloneConfig{
			LLMConfigFunc: func() corelib.MaclawLLMConfig {
				return corelib.MaclawLLMConfig{URL: "http://test", Model: "m", Key: "k"}
			},
		})
		t.Cleanup(h.memory.Stop)
		return h
	}

	h1 := newHandler()
	h2 := newHandler()
	m1 := h1.ensureSSHManager()
	m2 := h2.ensureSSHManager()

	if m1 == nil || m2 == nil {
		t.Fatal("expected both handlers to initialize SSH managers")
	}
	if m1 == m2 {
		t.Fatal("SSH manager should be scoped to each handler")
	}
	if h1.bgTaskMgr == nil || h2.bgTaskMgr == nil {
		t.Fatal("expected SSH background task managers to initialize with SSH managers")
	}
}

func TestHandleMemoryStatusCommandUsesStandaloneMemoryStore(t *testing.T) {
	store, err := corememory.NewStore(filepath.Join(t.TempDir(), "memories.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	t.Cleanup(store.Stop)
	if err := store.Save(corememory.Entry{
		Content:  "project uses memory status command",
		Category: corememory.CategoryProjectKnowledge,
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	h := &IMMessageHandler{memoryStore: store}
	resp := h.handleMemoryStatusCommand()
	if resp == nil {
		t.Fatal("expected response")
	}
	if strings.Contains(resp.Text, "未初始化") {
		t.Fatalf("expected standalone memory store to be used, got %q", resp.Text)
	}
	if !strings.Contains(resp.Text, "项目知识") || !strings.Contains(resp.Text, "1条") {
		t.Fatalf("expected memory status summary, got %q", resp.Text)
	}
}

func TestHandleIMMessageHelpIncludesMemoryCommand(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: "http://test", Model: "m", Key: "k"}
		},
	})
	defer h.memory.Stop()

	resp := h.HandleIMMessage(IMUserMessage{UserID: "tui-user", Platform: "tui", Text: "/help", Lang: "zh"})
	if resp == nil {
		t.Fatal("expected response")
	}
	if !strings.Contains(resp.Text, "/memory") || !strings.Contains(resp.Text, "记忆状态") {
		t.Fatalf("expected /help to include /memory, got %q", resp.Text)
	}
}

func TestHandleIMMessageClearUsesCurrentChineseLanguage(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: "http://test", Model: "m", Key: "k"}
		},
	})
	defer h.memory.Stop()
	h.app = &App{CurrentLanguage: "zh-Hans"}

	resp := h.HandleIMMessage(IMUserMessage{UserID: "desktop-user", Platform: "desktop", Text: "/clear"})
	if resp == nil {
		t.Fatal("expected response")
	}
	if resp.Text != "\u5bf9\u8bdd\u5df2\u91cd\u7f6e\u3002" {
		t.Fatalf("/clear response = %q", resp.Text)
	}
	if !resp.ClearUI {
		t.Fatalf("expected ClearUI for /clear, got %+v", resp)
	}
}

func TestNewIMMessageHandlerStandalone_ShortChitChat(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: "http://test", Model: "m", Key: "k"}
		},
	})
	defer h.memory.Stop()

	// Short chit-chat should return a direct reply without calling LLM.
	resp := h.HandleIMMessage(IMUserMessage{
		UserID:   "tui-user",
		Platform: "tui",
		Text:     "没事",
		Lang:     "zh",
	})
	if resp == nil {
		t.Fatal("expected response")
	}
	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}
	if resp.Text == "" {
		t.Fatal("expected non-empty text for chit-chat")
	}
}

func TestNewIMMessageHandlerStandalone_CurrentTimeDirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":` + strconvQuote("当前日期时间：2026-08-25 12:30:00") + `},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		// With a classifier available the deterministic-clock shortcut is
		// deliberately bypassed (tryImmediateCurrentTimeDirect): the query
		// travels the governed capability-managed path to current_datetime.
		UnifiedClassifier: intent.New(intent.Config{LLMFunc: func(systemPrompt, userText string) (string, error) {
			return `{"top":[{"skill":"current_time","score":0.98}]}`, nil
		}}),
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
	})
	defer h.memory.Stop()

	resp := h.HandleIMMessage(IMUserMessage{
		UserID:   "tui-time-user",
		Platform: "tui",
		Text:     "\u73b0\u5728\u51e0\u70b9\uff1f",
		Lang:     "zh",
	})
	if resp == nil {
		t.Fatal("expected response")
	}
	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}
	if !strings.Contains(resp.Text, "\u5f53\u524d\u65e5\u671f\u65f6\u95f4") {
		t.Fatalf("response text = %q, want current date/time", resp.Text)
	}
}

func TestHandleIMMessage_StoppedRunKeepsTaskConversation(t *testing.T) {
	var sawOldTask atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "旧任务：推荐一个大模型") {
			sawOldTask.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":` + strconvQuote("继续原来的任务") + `},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()
	// A classifier that would call this a new task must not get a vote.
	// Stopping the run is not a conversation boundary.
	h.taskContextManager = agent.NewTaskContextManager(agent.TaskContextConfig{
		MaxArchivedTasks:         10,
		ActiveConversationWindow: -time.Second,
		LLMTimeout:               2 * time.Second,
	}, staticTaskClassifier("new"))
	h.memory.Save("u-clear", []agent.ConversationEntry{
		{Role: "user", Content: "旧任务：推荐一个大模型"},
		{Role: "assistant", Content: "建议部署 Qwen3.5-122B-A10B"},
	})
	h.markTaskCancelledByUser("u-clear")

	resp := h.HandleIMMessage(IMUserMessage{
		UserID:   "u-clear",
		Platform: "desktop",
		Text:     "请开始一个完全不同的新话题，介绍 OmniRoute 更新发布流程",
	})
	if resp == nil {
		t.Fatal("expected response")
	}
	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}
	if resp.ClearUI {
		t.Fatalf("stopping a run must not clear the task transcript: %+v", resp)
	}
	if !sawOldTask.Load() {
		t.Fatal("model request did not include the stopped task")
	}
	kept := false
	for _, entry := range h.memory.Load("u-clear") {
		text, _ := entry.Content.(string)
		if strings.Contains(text, "旧任务：推荐一个大模型") {
			kept = true
			break
		}
	}
	if !kept {
		t.Fatal("stopped task conversation was dropped from memory")
	}
}

func TestTaskContextContinueBindsUnfinishedSlotWithoutPrompt(t *testing.T) {
	userID := "u-semantic-slot"
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: "http://127.0.0.1:1", Model: "test-model", Protocol: "openai"}
		},
	})
	defer h.memory.Stop()
	h.taskContextManager = agent.NewTaskContextManager(agent.TaskContextConfig{
		MaxArchivedTasks:         10,
		ActiveConversationWindow: -time.Second,
		LLMTimeout:               2 * time.Second,
	}, staticTaskClassifier("continue"))

	entries := []agent.ConversationEntry{
		{Role: "user", Content: "搜索长江学者申报材料"},
		{Role: "assistant", Content: "已经整理了材料清单"},
	}
	slot := &agent.UnfinishedTaskSlot{
		SlotID:   "slot-semantic",
		UserID:   userID,
		LastTask: "搜索长江学者申报材料",
		Source:   agent.UnfinishedTaskSlotSourceInFlightRecovery,
	}
	h.memory.UpsertUnfinishedSlot(userID, slot)

	askContext, freshTask, clearUI := h.applyUnifiedTaskContextDecision(
		IMUserMessage{UserID: userID, Text: "可以给一份更详细的材料大纲吗"},
		"可以给一份更详细的材料大纲吗",
		explicitTaskSlotDecision{},
		entries,
		&slot,
		"",
		false,
		false,
		false,
	)
	if askContext != "" || freshTask || clearUI {
		t.Fatalf("unexpected context decision: ask=%q fresh=%v clear=%v", askContext, freshTask, clearUI)
	}
	if slot != nil {
		t.Fatalf("unfinished slot pointer = %#v, want nil so hint gate is skipped", slot)
	}
	if active := h.memory.ActiveUnfinishedSlot(userID); active == nil || active.SlotID != "slot-semantic" {
		t.Fatalf("active unfinished slot = %#v, want slot-semantic", active)
	}
}

// A pending recovery card stays on screen until the user clicks a button or
// types. The typed message is a classifier decision: wording such as "继续"
// does not resume, and a continuation that never uses that word still does.
func TestTypedRecoveryChoiceFollowsClassifierNotWording(t *testing.T) {
	history := []agent.ConversationEntry{
		{Role: "user", Content: "把演讲稿做成 PPT"},
		{Role: "assistant", Content: "正在生成幻灯片"},
	}
	newHandler := func(t *testing.T, verdict string) *IMMessageHandler {
		t.Helper()
		h := NewIMMessageHandlerStandalone(StandaloneConfig{
			LLMConfigFunc: func() corelib.MaclawLLMConfig {
				return corelib.MaclawLLMConfig{URL: "http://127.0.0.1:1", Model: "test-model", Protocol: "openai"}
			},
		})
		t.Cleanup(h.memory.Stop)
		h.taskContextManager = agent.NewTaskContextManager(agent.TaskContextConfig{
			MaxArchivedTasks:         10,
			ActiveConversationWindow: -time.Second,
			LLMTimeout:               2 * time.Second,
		}, staticTaskClassifier(verdict))
		return h
	}
	newSlot := func(t *testing.T, userID, slotID string) *agent.UnfinishedTaskSlot {
		t.Helper()
		return &agent.UnfinishedTaskSlot{
			SlotID:      slotID,
			UserID:      userID,
			ProjectPath: filepath.Join(t.TempDir(), "recorded-default"),
			Status:      agent.UnfinishedTaskSlotStatusInterrupted,
			Source:      agent.UnfinishedTaskSlotSourceInFlightRecovery,
			LastTask:    "把演讲稿做成 PPT",
		}
	}

	t.Run("continue", func(t *testing.T) {
		userID := expertSessionUserID("builtin-pptx-maker")
		h := newHandler(t, "continue")
		slot := newSlot(t, userID, "slot-typed-continue")
		h.memory.UpsertUnfinishedSlot(userID, slot)
		held := h.memory.GetUnfinishedSlot(userID)
		msg := IMUserMessage{UserID: userID, Text: "把剩下的页补上"}
		_, fresh, _ := h.applyUnifiedTaskContextDecision(msg, msg.Text, explicitTaskSlotDecision{}, history, &held, "", false, false, false)
		if fresh || held != nil {
			t.Fatalf("classifier continue did not take over the card: fresh=%v held=%#v", fresh, held)
		}
		resp, handled := h.maybeReturnUnfinishedSlotHint(msg, msg.Text, fresh, explicitTaskSlotDecision{}, held)
		if handled || resp != nil {
			t.Fatalf("typed continuation was swallowed by the card: handled=%v resp=%#v", handled, resp)
		}
		if active := h.memory.ActiveUnfinishedSlot(userID); active == nil || active.Status != agent.UnfinishedTaskSlotStatusResumed {
			t.Fatalf("typed continuation was not bound: %#v", active)
		}
	})

	t.Run("new", func(t *testing.T) {
		userID := expertSessionUserID("builtin-pptx-maker")
		h := newHandler(t, "new")
		slot := newSlot(t, userID, "slot-typed-new")
		h.memory.UpsertUnfinishedSlot(userID, slot)
		held := h.memory.GetUnfinishedSlot(userID)
		msg := IMUserMessage{UserID: userID, Text: "继续"}
		_, fresh, _ := h.applyUnifiedTaskContextDecision(msg, msg.Text, explicitTaskSlotDecision{}, history, &held, "", false, false, false)
		if !fresh {
			t.Fatal("classifier new was ignored because the text said 继续")
		}
		if got := h.memory.GetUnfinishedSlot(userID); got != nil {
			t.Fatalf("new task left the recovery slot pending: %#v", got)
		}
		resp, handled := h.maybeReturnUnfinishedSlotHint(msg, msg.Text, fresh, explicitTaskSlotDecision{}, held)
		if handled || resp != nil {
			t.Fatalf("a classified new task was turned back into the recovery card: handled=%v resp=%#v", handled, resp)
		}
	})
}

func TestTaskContextContinueDoesNotAutoBindSessionExitSlot(t *testing.T) {
	userID := "u-semantic-session-exit"
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: "http://127.0.0.1:1", Model: "test-model", Protocol: "openai"}
		},
	})
	defer h.memory.Stop()
	h.taskContextManager = agent.NewTaskContextManager(agent.TaskContextConfig{
		MaxArchivedTasks:         10,
		ActiveConversationWindow: -time.Second,
		LLMTimeout:               2 * time.Second,
	}, staticTaskClassifier("continue"))

	slot := &agent.UnfinishedTaskSlot{
		SlotID:   "slot-session-exit",
		UserID:   userID,
		LastTask: "外部会话退出前的任务",
		Source:   agent.UnfinishedTaskSlotSourceSessionExit,
	}
	h.memory.UpsertUnfinishedSlot(userID, slot)

	_, freshTask, clearUI := h.applyUnifiedTaskContextDecision(
		IMUserMessage{UserID: userID, Text: "继续细化一下"},
		"继续细化一下",
		explicitTaskSlotDecision{},
		[]agent.ConversationEntry{
			{Role: "user", Content: "搜索长江学者申报材料"},
			{Role: "assistant", Content: "已经整理了材料清单"},
		},
		&slot,
		"",
		false,
		false,
		false,
	)
	if freshTask || clearUI {
		t.Fatalf("unexpected task switch: fresh=%v clear=%v", freshTask, clearUI)
	}
	if slot == nil {
		t.Fatal("session-exit slot pointer was cleared")
	}
	if active := h.memory.ActiveUnfinishedSlot(userID); active != nil {
		t.Fatalf("active unfinished slot = %#v, want nil for session-exit source", active)
	}
}

func TestTaskContextFallbackContinueDoesNotAutoBindUnfinishedSlot(t *testing.T) {
	userID := "u-semantic-fallback"
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: "http://127.0.0.1:1", Model: "test-model", Protocol: "openai"}
		},
	})
	defer h.memory.Stop()
	h.taskContextManager = agent.NewTaskContextManager(agent.TaskContextConfig{
		MaxArchivedTasks:         10,
		ActiveConversationWindow: -time.Second,
		LLMTimeout:               2 * time.Second,
	}, nil)

	slot := &agent.UnfinishedTaskSlot{
		SlotID:   "slot-fallback",
		UserID:   userID,
		LastTask: "搜索长江学者申报材料",
		Source:   agent.UnfinishedTaskSlotSourceInFlightRecovery,
	}
	h.memory.UpsertUnfinishedSlot(userID, slot)

	_, freshTask, clearUI := h.applyUnifiedTaskContextDecision(
		IMUserMessage{UserID: userID, Text: "可以给一份更详细的材料大纲吗"},
		"可以给一份更详细的材料大纲吗",
		explicitTaskSlotDecision{},
		[]agent.ConversationEntry{
			{Role: "user", Content: "搜索长江学者申报材料"},
			{Role: "assistant", Content: "已经整理了材料清单"},
		},
		&slot,
		"",
		false,
		false,
		false,
	)
	if freshTask || clearUI {
		t.Fatalf("unexpected task switch: fresh=%v clear=%v", freshTask, clearUI)
	}
	if slot == nil {
		t.Fatal("fallback continuation cleared unfinished slot pointer")
	}
	if active := h.memory.ActiveUnfinishedSlot(userID); active != nil {
		t.Fatalf("active unfinished slot = %#v, want nil for fallback continuation", active)
	}
}

func TestTaskContextInvalidLLMContinueDoesNotAutoBindUnfinishedSlot(t *testing.T) {
	userID := "u-semantic-invalid-llm"
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: "http://127.0.0.1:1", Model: "test-model", Protocol: "openai"}
		},
	})
	defer h.memory.Stop()
	h.taskContextManager = agent.NewTaskContextManager(agent.TaskContextConfig{
		MaxArchivedTasks:         10,
		ActiveConversationWindow: -time.Second,
		LLMTimeout:               2 * time.Second,
	}, staticTaskClassifier("maybe continue, not sure"))

	slot := &agent.UnfinishedTaskSlot{
		SlotID:   "slot-invalid-llm",
		UserID:   userID,
		LastTask: "搜索长江学者申报材料",
		Source:   agent.UnfinishedTaskSlotSourceInFlightRecovery,
	}
	h.memory.UpsertUnfinishedSlot(userID, slot)

	_, freshTask, clearUI := h.applyUnifiedTaskContextDecision(
		IMUserMessage{UserID: userID, Text: "可以给一份更详细的材料大纲吗"},
		"可以给一份更详细的材料大纲吗",
		explicitTaskSlotDecision{},
		[]agent.ConversationEntry{
			{Role: "user", Content: "搜索长江学者申报材料"},
			{Role: "assistant", Content: "已经整理了材料清单"},
		},
		&slot,
		"",
		false,
		false,
		false,
	)
	if freshTask || clearUI {
		t.Fatalf("unexpected task switch: fresh=%v clear=%v", freshTask, clearUI)
	}
	if slot == nil {
		t.Fatal("invalid LLM continuation cleared unfinished slot pointer")
	}
	if active := h.memory.ActiveUnfinishedSlot(userID); active != nil {
		t.Fatalf("active unfinished slot = %#v, want nil for invalid LLM continuation", active)
	}
}

func TestTaskContextInvalidRecallDoesNotAutoBindUnfinishedSlot(t *testing.T) {
	userID := "u-invalid-recall-slot"
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: "http://127.0.0.1:1", Model: "test-model", Protocol: "openai"}
		},
	})
	defer h.memory.Stop()
	h.taskContextManager = agent.NewTaskContextManager(agent.TaskContextConfig{
		MaxArchivedTasks:         10,
		ActiveConversationWindow: -time.Second,
		LLMTimeout:               2 * time.Second,
	}, staticTaskClassifier("recall:missing-task"))

	slot := &agent.UnfinishedTaskSlot{
		SlotID:   "slot-invalid-recall",
		UserID:   userID,
		LastTask: "搜索长江学者申报材料",
		Source:   agent.UnfinishedTaskSlotSourceInFlightRecovery,
	}
	h.memory.UpsertUnfinishedSlot(userID, slot)

	_, freshTask, clearUI := h.applyUnifiedTaskContextDecision(
		IMUserMessage{UserID: userID, Text: "继续那个归档任务"},
		"继续那个归档任务",
		explicitTaskSlotDecision{},
		[]agent.ConversationEntry{
			{Role: "user", Content: "搜索长江学者申报材料"},
			{Role: "assistant", Content: "已经整理了材料清单"},
		},
		&slot,
		"",
		false,
		false,
		false,
	)
	if freshTask || clearUI {
		t.Fatalf("unexpected task switch: fresh=%v clear=%v", freshTask, clearUI)
	}
	if slot == nil {
		t.Fatal("invalid recall cleared unfinished slot pointer")
	}
	if active := h.memory.ActiveUnfinishedSlot(userID); active != nil {
		t.Fatalf("active unfinished slot = %#v, want nil for invalid recall", active)
	}
}

func TestTaskContextRecallRestoreFailurePreservesCurrentTask(t *testing.T) {
	userID := "u-recall-race"
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: "http://127.0.0.1:1", Model: "test-model", Protocol: "openai"}
		},
	})
	defer h.memory.Stop()
	if h.taskArchive == nil {
		h.taskArchive = agent.NewTaskArchive("", 10)
	}
	h.taskArchive.Archive(agent.ArchivedTask{
		ID:        "task-race",
		UserID:    userID,
		Summary:   "旧任务",
		Status:    agent.ArchivedTaskStatusSwitched,
		CreatedAt: time.Now(),
	})
	h.taskContextManager = agent.NewTaskContextManager(agent.TaskContextConfig{
		MaxArchivedTasks:         10,
		ActiveConversationWindow: -time.Second,
		LLMTimeout:               2 * time.Second,
	}, taskClassifierFunc(func(_, _ string, _ int) (string, error) {
		h.taskArchive.Remove(userID, "task-race")
		return "recall:task-race", nil
	}))

	entries := []agent.ConversationEntry{
		{Role: "user", Content: "搜索长江学者申报材料"},
		{Role: "assistant", Content: "已经整理了材料清单"},
	}
	h.memory.Save(userID, entries)

	askContext, freshTask, clearUI := h.applyUnifiedTaskContextDecision(
		IMUserMessage{UserID: userID, Text: "继续上次那个任务"},
		"继续上次那个任务",
		explicitTaskSlotDecision{},
		entries,
		nil,
		"",
		false,
		false,
		false,
	)
	if askContext != "" || freshTask || clearUI {
		t.Fatalf("unexpected recall failure decision: ask=%q fresh=%v clear=%v", askContext, freshTask, clearUI)
	}
	if got := h.memory.Load(userID); len(got) != len(entries) {
		t.Fatalf("conversation entries length = %d, want %d", len(got), len(entries))
	}
}

func TestHandleIMMessage_SemanticContinuationSkipsUnfinishedSlotHint(t *testing.T) {
	userID := "u-semantic-hint"
	var calls int32
	var requestBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		body, _ := io.ReadAll(r.Body)
		requestBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"已继续细化材料大纲"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()
	h.taskContextManager = agent.NewTaskContextManager(agent.TaskContextConfig{
		MaxArchivedTasks:         10,
		ActiveConversationWindow: -time.Second,
		LLMTimeout:               2 * time.Second,
	}, staticTaskClassifier("continue"))
	h.memory.Save(userID, []agent.ConversationEntry{
		{Role: "user", Content: "搜索长江学者申报材料"},
		{Role: "assistant", Content: "已经整理了材料清单"},
	})
	h.memory.UpsertUnfinishedSlot(userID, &agent.UnfinishedTaskSlot{
		SlotID:   "slot-semantic-hint",
		UserID:   userID,
		LastTask: "搜索长江学者申报材料",
		Source:   agent.UnfinishedTaskSlotSourceInFlightRecovery,
	})

	resp := h.HandleIMMessage(IMUserMessage{
		UserID:   userID,
		Platform: "desktop",
		Text:     "可以给一份更详细的材料大纲吗",
		Lang:     "zh-Hans",
	})
	if resp == nil {
		t.Fatal("expected response")
	}
	if resp.Error != "" {
		t.Fatalf("unexpected error: %s", resp.Error)
	}
	if atomic.LoadInt32(&calls) == 0 {
		t.Fatal("expected request to reach LLM instead of being intercepted by unfinished-slot hint")
	}
	if strings.Contains(resp.Text, "检测到未完成任务") || resp.UnfinishedTask != nil || resp.UnfinishedSlot != nil {
		t.Fatalf("got unfinished-slot hint response: text=%q unfinished=%#v", resp.Text, resp.UnfinishedSlot)
	}
	if !strings.Contains(requestBody, "Explicit unfinished task resume") && !strings.Contains(requestBody, "显式恢复未完成任务") {
		t.Fatalf("LLM request did not include unfinished-task resume context: %s", requestBody)
	}
}

func TestHandleIMMessage_PlainTextReplyUsesCurrentBoundQuestionContext(t *testing.T) {
	var requestBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "pending question") && !strings.Contains(string(body), "Assistant message:") {
			requestBody = string(body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"deploying recommended model"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-pending-text"
	boundHistory := []agent.ConversationEntry{
		{Role: "user", Content: "install-server-task: install an inference server"},
		{Role: "assistant", Content: "Which model should I deploy? I recommend qwen-server-model."},
	}
	h.pendingUserReply.Store(userID, &pendingUserReplyState{
		Question:  "Which model should I deploy? I recommend qwen-server-model.",
		History:   cloneConversationEntries(boundHistory),
		Timestamp: time.Now(),
	})
	h.pendingReplyAnswerClassifier = func(question, answer string) (bool, error) {
		return question == "Which model should I deploy? I recommend qwen-server-model." && answer != "", nil
	}
	h.memory.Save(userID, cloneConversationEntries(boundHistory))

	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "\u6309\u4f60\u7684\u5efa\u8bae\u90e8\u7f72"})
	if resp == nil || resp.Error != "" {
		t.Fatalf("expected successful response, got %+v", resp)
	}
	if !strings.Contains(requestBody, "install-server-task") {
		t.Fatalf("expected current server-install context in LLM request, got %s", requestBody)
	}
}

func TestHandleIMMessage_PlainTextReplyAcceptsCurrentHistoryExtension(t *testing.T) {
	var requestBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "pending question") && !strings.Contains(string(body), "Assistant message:") {
			requestBody = string(body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"deploying recommended model"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-pending-text-extended"
	boundHistory := []agent.ConversationEntry{
		{Role: "user", Content: "install-server-task: install an inference server"},
		{Role: "assistant", Content: "Which model should I deploy? I recommend qwen-server-model."},
	}
	h.pendingUserReply.Store(userID, &pendingUserReplyState{
		Question:  "Which model should I deploy? I recommend qwen-server-model.",
		History:   cloneConversationEntries(boundHistory),
		Timestamp: time.Now(),
	})
	h.pendingReplyAnswerClassifier = func(question, answer string) (bool, error) { return true, nil }
	currentHistory := append(cloneConversationEntries(boundHistory), agent.ConversationEntry{Role: "tool", Content: "post-question tool note"})
	h.memory.Save(userID, currentHistory)

	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "\u6309\u4f60\u7684\u5efa\u8bae\u90e8\u7f72"})
	if resp == nil || resp.Error != "" {
		t.Fatalf("expected successful response, got %+v", resp)
	}
	if resp.ClearUI {
		t.Fatalf("current history extension should not be restored or clear UI, got %+v", resp)
	}
	if !strings.Contains(requestBody, "install-server-task") || !strings.Contains(requestBody, "post-question tool note") {
		t.Fatalf("expected extended current context in LLM request, got %s", requestBody)
	}
}
func TestHandleIMMessage_PendingReplyRejectsPrefixWithLaterUserTask(t *testing.T) {
	var requestBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "pending question") && !strings.Contains(string(body), "Assistant message:") {
			requestBody = string(body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"running current game"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-pending-prefix-later-user"
	boundHistory := []agent.ConversationEntry{
		{Role: "user", Content: "server-task: check A100 status"},
		{Role: "assistant", Content: "Should I check the A100 server now?"},
	}
	h.pendingUserReply.Store(userID, &pendingUserReplyState{
		Question:  "Should I check the A100 server now?",
		History:   cloneConversationEntries(boundHistory),
		Timestamp: time.Now(),
	})
	h.pendingReplyAnswerClassifier = func(question, answer string) (bool, error) { return true, nil }
	currentHistory := append(cloneConversationEntries(boundHistory),
		agent.ConversationEntry{Role: "user", Content: "game-task: create snake2 in D:\\workprj\\snake2"},
		agent.ConversationEntry{Role: "assistant", Content: "Run it with .\\build\\Release\\snake2.exe"},
	)
	h.memory.Save(userID, currentHistory)

	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "\u8fd0\u884c\u4e0b"})
	if resp == nil || resp.Error != "" {
		t.Fatalf("expected successful response, got %+v", resp)
	}
	if strings.Contains(requestBody, "Should I check the A100 server now?") {
		t.Fatalf("prefix stale pending reply leaked into LLM request: %s", requestBody)
	}
	if !strings.Contains(requestBody, "game-task: create snake2") || !strings.Contains(requestBody, "\u8fd0\u884c\u4e0b") {
		t.Fatalf("expected current game context and run request, got %s", requestBody)
	}
}
func TestHandleIMMessage_StalePlainTextReplyDoesNotRestoreOldTask(t *testing.T) {
	var requestBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "pending question") && !strings.Contains(string(body), "Assistant message:") {
			requestBody = string(body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"running current game"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-stale-pending-text"
	h.pendingUserReply.Store(userID, &pendingUserReplyState{
		Question: "Should I check the A100 server now?",
		History: []agent.ConversationEntry{
			{Role: "user", Content: "server-task: check A100 status"},
			{Role: "assistant", Content: "Should I check the A100 server now?"},
		},
		Timestamp: time.Now(),
	})
	h.pendingReplyAnswerClassifier = func(question, answer string) (bool, error) { return true, nil }
	h.memory.Save(userID, []agent.ConversationEntry{
		{Role: "user", Content: "game-task: create snake2 in D:\\workprj\\snake2"},
		{Role: "assistant", Content: "Run it with .\\build\\Release\\snake2.exe"},
	})

	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "\u8fd0\u884c\u4e0b"})
	if resp == nil || resp.Error != "" {
		t.Fatalf("expected successful response, got %+v", resp)
	}
	if strings.Contains(requestBody, "server-task: check A100 status") {
		t.Fatalf("stale server task leaked into LLM request: %s", requestBody)
	}
	if !strings.Contains(requestBody, "game-task: create snake2") || !strings.Contains(requestBody, "\u8fd0\u884c\u4e0b") {
		t.Fatalf("expected current game context and run request, got %s", requestBody)
	}
}

func TestHandleIMMessage_StaleAskUserReplyDoesNotForceContinueOldTask(t *testing.T) {
	var requestBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "Assistant message:") {
			requestBody = string(body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"running current game"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-stale-ask-user"
	h.pendingAskUser.Store(userID, &pendingAskUserState{
		Question: "Check A100 server status?",
		History: []agent.ConversationEntry{
			{Role: "user", Content: "server-task: check A100 status"},
			{Role: "assistant", Content: "Check A100 server status?"},
		},
		Timestamp: time.Now(),
	})
	h.memory.Save(userID, []agent.ConversationEntry{
		{Role: "user", Content: "game-task: create snake2 in D:\\workprj\\snake2"},
		{Role: "assistant", Content: "Run it with .\\build\\Release\\snake2.exe"},
	})

	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "\u8fd0\u884c\u4e0b"})
	if resp == nil || resp.Error != "" {
		t.Fatalf("expected successful response, got %+v", resp)
	}
	if strings.Contains(requestBody, "Check A100 server status?") || strings.Contains(requestBody, "server-task: check A100 status") {
		t.Fatalf("stale ask_user context leaked into LLM request: %s", requestBody)
	}
	if !strings.Contains(requestBody, "game-task: create snake2") || !strings.Contains(requestBody, "\u8fd0\u884c\u4e0b") {
		t.Fatalf("expected current game context and run request, got %s", requestBody)
	}
}

func TestHandleIMMessage_UnboundPlainTextReplyDoesNotRestoreOldTask(t *testing.T) {
	var requestBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "pending question") && !strings.Contains(string(body), "Assistant message:") {
			requestBody = string(body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"running current game"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-unbound-pending-text"
	h.pendingUserReply.Store(userID, &pendingUserReplyState{
		Question:  "Should I check the A100 server now?",
		Timestamp: time.Now(),
	})
	h.pendingReplyAnswerClassifier = func(question, answer string) (bool, error) { return true, nil }
	h.memory.Save(userID, []agent.ConversationEntry{
		{Role: "user", Content: "game-task: create snake2 in D:\\workprj\\snake2"},
		{Role: "assistant", Content: "Run it with .\\build\\Release\\snake2.exe"},
	})

	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "\u8fd0\u884c\u4e0b"})
	if resp == nil || resp.Error != "" {
		t.Fatalf("expected successful response, got %+v", resp)
	}
	if strings.Contains(requestBody, "Should I check the A100 server now?") {
		t.Fatalf("unbound pending reply leaked into LLM request: %s", requestBody)
	}
	if !strings.Contains(requestBody, "game-task: create snake2") || !strings.Contains(requestBody, "\u8fd0\u884c\u4e0b") {
		t.Fatalf("expected current game context and run request, got %s", requestBody)
	}
}

func TestHandleIMMessage_UnboundAskUserDoesNotSuppressShortChitChatWithCurrentTask(t *testing.T) {
	var llmCalled atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		llmCalled.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"should not be called"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-unbound-ask-user-chitchat"
	h.pendingAskUser.Store(userID, &pendingAskUserState{
		Question:  "Check A100 server status?",
		Timestamp: time.Now(),
	})
	h.memory.Save(userID, []agent.ConversationEntry{
		{Role: "user", Content: "game-task: create snake2 in D:\\workprj\\snake2"},
		{Role: "assistant", Content: "Run it with .\\build\\Release\\snake2.exe"},
	})

	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "\u6ca1\u4e8b", Lang: "zh"})
	if resp == nil || resp.Error != "" || resp.Text == "" {
		t.Fatalf("expected direct chit-chat response, got %+v", resp)
	}
	if llmCalled.Load() {
		t.Fatal("unbound stale ask_user should not suppress short chit-chat and call LLM")
	}
}
func TestHandleIMMessage_StaleAskUserDoesNotSuppressShortChitChat(t *testing.T) {
	var llmCalled atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		llmCalled.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"should not be called"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-stale-ask-user-chitchat"
	h.pendingAskUser.Store(userID, &pendingAskUserState{
		Question: "Check A100 server status?",
		History: []agent.ConversationEntry{
			{Role: "user", Content: "server-task: check A100 status"},
			{Role: "assistant", Content: "Check A100 server status?"},
		},
		Timestamp: time.Now(),
	})
	h.memory.Save(userID, []agent.ConversationEntry{
		{Role: "user", Content: "game-task: create snake2 in D:\\workprj\\snake2"},
		{Role: "assistant", Content: "Run it with .\\build\\Release\\snake2.exe"},
	})

	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "\u6ca1\u4e8b", Lang: "zh"})
	if resp == nil || resp.Error != "" || resp.Text == "" {
		t.Fatalf("expected direct chit-chat response, got %+v", resp)
	}
	if llmCalled.Load() {
		t.Fatal("stale ask_user should not suppress short chit-chat and call LLM")
	}
}
func TestImmediateCommandPendingAskUserWithTwinSpellingDoesNotSwallowShortReply(t *testing.T) {
	asked := `desktop-user:C:/work/bird2`
	stored := `desktop-user:C:\work\bird2`
	history := []agent.ConversationEntry{{Role: "assistant", Content: "半径用 10 还是 20？"}}
	h := &IMMessageHandler{memory: agent.NewConversationMemory()}
	defer h.memory.Stop()
	h.memory.Save(asked, history)
	h.pendingAskUser.Store(stored, &pendingAskUserState{
		Question:  "半径用 10 还是 20？",
		History:   history,
		Timestamp: time.Now(),
	})
	if !h.freshPendingAskUserAny(asked) {
		t.Fatal("test fixture should see the twin-spelling question")
	}

	resp, handled := h.handleImmediateIMCommand(IMUserMessage{UserID: asked, Platform: "desktop", Text: "没事", Lang: "zh"}, "没事", nil, nil)
	if handled {
		t.Fatalf("twin-spelling pending ask must not swallow the short reply: %+v", resp)
	}
}

func TestHandleIMMessage_PlainTextStartAnswerKeepsPreviousTaskContext(t *testing.T) {
	var requestBody string
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requestCount++
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(body), "pending question") {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}]}`))
			return
		}
		if !strings.Contains(string(body), "Assistant message:") {
			requestBody = string(body)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"starting implementation"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-start-answer"
	boundHistory := []agent.ConversationEntry{
		{Role: "user", Content: "flight-game-task: create a C++ graphical airplane shooting game in D:\\workprj\\test2"},
		{Role: "assistant", Content: "I will use C++ with a graphical UI. If this is okay, tell me to start."},
	}
	h.pendingUserReply.Store(userID, &pendingUserReplyState{
		Question:  "I will use C++ with a graphical UI. If this is okay, tell me to start.",
		History:   cloneConversationEntries(boundHistory),
		Timestamp: time.Now(),
	})
	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "\u5f00\u5de5"})
	if resp == nil || resp.Error != "" {
		t.Fatalf("expected successful response, got %+v", resp)
	}
	if requestCount < 1 {
		t.Fatalf("expected agent request, got %d request(s)", requestCount)
	}
	if !strings.Contains(requestBody, "flight-game-task") {
		t.Fatalf("expected previous airplane game context in LLM request, got %s", requestBody)
	}
	if strings.Contains(requestBody, "今天要做什么项目") {
		t.Fatalf("assistant lost task context and asked for a new project: %s", requestBody)
	}
}

func TestPendingUserReplyIntentClassifiersDriveBinding(t *testing.T) {
	h := &IMMessageHandler{}
	h.pendingReplyPromptClassifier = func(assistantText string) (bool, error) {
		return strings.Contains(assistantText, "deploy"), nil
	}
	h.pendingReplyAnswerClassifier = func(question, answer string) (bool, error) {
		return strings.Contains(question, "deploy") && strings.Contains(answer, "recommendation"), nil
	}

	if !h.classifyPendingUserReplyPrompt("desktop-user", "Which model should I deploy? I recommend qwen-server-model.") {
		t.Fatal("expected classifier-approved assistant question to create pending reply state")
	}
	if h.classifyPendingUserReplyPrompt("desktop-user", "Task completed. Let me know if you need anything else.") {
		t.Fatal("classifier-rejected closing text must not create pending reply state")
	}
	if ok, classified := h.classifyPendingUserReplyAnswer("desktop-user", "Which model should I deploy?", "use your recommendation"); !classified || !ok {
		t.Fatal("expected classifier-approved answer to continue pending reply")
	}
	if ok, classified := h.classifyPendingUserReplyAnswer("desktop-user", "Which model should I deploy?", "deploy nginx to the server"); !classified || ok {
		t.Fatal("classifier-rejected fresh task must not be treated as a pending reply")
	}
}

func TestClassifyPendingUserReplyAnswerUsesFastLLMWithBoundedDeadline(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
	})
	defer h.memory.Stop()

	startedAt := time.Now()
	if answer, classified := h.classifyPendingUserReplyAnswer("desktop-user", "Which model should I deploy?", "use your recommendation"); !answer || !classified {
		t.Fatalf("unhooked pending-reply answer = (%v, %v), want (true, true)", answer, classified)
	}
	if elapsed := time.Since(startedAt); elapsed > 1500*time.Millisecond {
		t.Fatalf("fast pending-reply classification took %s", elapsed)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("pending-reply entry classification made %d LLM calls, want 1", got)
	}
}

func TestClassifyPendingUserReplyAnswerTimeoutDoesNotBlockEntryPath(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
	})
	defer h.memory.Stop()

	startedAt := time.Now()
	answer, classified := h.classifyPendingUserReplyAnswer("desktop-user", "Which model should I deploy?", "use your recommendation")
	if answer || classified {
		t.Fatalf("timed-out pending-reply answer = (%v, %v), want (false, false)", answer, classified)
	}
	if elapsed := time.Since(startedAt); elapsed > 2*time.Second {
		t.Fatalf("pending-reply timeout blocked entry for %s", elapsed)
	}
	select {
	case <-started:
	default:
		t.Fatal("expected fast classifier request to start")
	}
}

func TestClassifyPendingUserReplyAnswerSkipsHubRoundTrip(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"new"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai", HubManaged: true}
		},
	})
	defer h.memory.Stop()

	startedAt := time.Now()
	answer, classified := h.classifyPendingUserReplyAnswer("desktop-user", "Which model should I deploy?", "use your recommendation")
	if answer || classified {
		t.Fatalf("hub pending-reply answer = (%v, %v), want unclassified", answer, classified)
	}
	if elapsed := time.Since(startedAt); elapsed > 200*time.Millisecond {
		t.Fatalf("hub pending-reply classify blocked entry for %s", elapsed)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("hub pending-reply classify made %d LLM calls, want 0", got)
	}
}

func TestClassifyPendingUserReplyPromptUsesFastLLMWithBoundedDeadline(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"pending"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
	})
	defer h.memory.Stop()

	startedAt := time.Now()
	if !h.classifyPendingUserReplyPrompt("desktop-user", "Which model should I deploy?") {
		t.Fatal("fast prompt classifier did not recognize pending reply")
	}
	if elapsed := time.Since(startedAt); elapsed > 1500*time.Millisecond {
		t.Fatalf("fast pending-reply prompt classification took %s", elapsed)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("pending-reply prompt classification made %d LLM calls, want 1", got)
	}
}

func TestPendingUserReplyPromptCandidateFiltersClosingStatements(t *testing.T) {
	if looksLikePendingUserReplyPromptCandidate("Task completed. Let me know if you need anything else.") {
		t.Fatal("generic closing statement should not require pending reply classification")
	}
	if !looksLikePendingUserReplyPromptCandidate("Please confirm before I deploy this change.") {
		t.Fatal("explicit confirmation request should be a pending reply candidate")
	}
	if !looksLikePendingUserReplyPromptCandidate("Which model should I deploy?") {
		t.Fatal("question should be a pending reply candidate")
	}
}

func TestPendingUserReplySkipsBrowserDebugInstructions(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{})
	defer h.memory.Stop()
	h.pendingReplyPromptClassifier = func(text string) (bool, error) {
		return true, nil
	}

	debugPrompt := "Browser: 伯伯，您当前的 Chrome 还没有开启远程调试功能。请在 Chrome 地址栏输入 chrome://inspect/#remote-debugging，然后勾选 Allow remote debugging。"
	if got := sanitizePendingUserReplyQuestion(debugPrompt); strings.Contains(got, "Browser:") {
		t.Fatalf("role prefix not sanitized: %q", got)
	}
	if h.classifyPendingUserReplyPrompt("desktop-user", debugPrompt) {
		t.Fatal("browser remote-debugging instructions must not become pending reply context")
	}
}

func TestBuildAgentLoopAssistantTurnKeepsMidTextRolePrefixInReasoning(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{})
	defer h.memory.Stop()

	turn := h.buildAgentLoopAssistantTurn(nil, llm.Choice{Message: llm.Message{
		Role:             "assistant",
		Content:          "Visible answer.",
		ReasoningContent: "thinking kept\nBrowser: hidden browser instruction",
	}})

	// A mid-text "Browser:"/"Tool:" line is legitimate reasoning about tool
	// usage — only a prefix at the very start of the reasoning is stripped,
	// so the full reasoning must survive here.
	want := "thinking kept\nBrowser: hidden browser instruction"
	if turn.Reasoning != want {
		t.Fatalf("reasoning = %q, want full reasoning %q", turn.Reasoning, want)
	}
	if turn.HistoryEntry.ReasoningContent != want {
		t.Fatalf("history reasoning = %q, want full reasoning %q", turn.HistoryEntry.ReasoningContent, want)
	}
}

func TestBuildAgentLoopAssistantTurnExtractsThinkTagsIntoReasoning(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{})
	defer h.memory.Stop()

	turn := h.buildAgentLoopAssistantTurn(nil, llm.Choice{Message: llm.Message{
		Role:    "assistant",
		Content: "<think>checking official path</think>Visible answer.",
	}})

	if turn.Content != "Visible answer." {
		t.Fatalf("content = %q, want visible answer only", turn.Content)
	}
	if turn.Reasoning != "checking official path" {
		t.Fatalf("reasoning = %q, want extracted think content", turn.Reasoning)
	}
	if turn.HistoryEntry.ReasoningContent != "checking official path" {
		t.Fatalf("history reasoning = %q, want extracted think content", turn.HistoryEntry.ReasoningContent)
	}
}

func TestBuildAgentLoopAssistantTurnFinishReason(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{})
	defer h.memory.Stop()

	// Empty finish reason + tools → tool_calls
	withTools := h.buildAgentLoopAssistantTurn(nil, llm.Choice{
		Message: llm.Message{
			Role: "assistant",
			ToolCalls: []llm.ToolCall{{
				ID: "c1", Type: "function",
				Function: llm.ToolCallFunction{Name: "bash", Arguments: `{}`},
			}},
		},
	})
	if withTools.HistoryEntry.FinishReason != "tool_calls" {
		t.Fatalf("tools default finish_reason = %q, want tool_calls", withTools.HistoryEntry.FinishReason)
	}

	// Empty finish reason + no tools → stop
	final := h.buildAgentLoopAssistantTurn(nil, llm.Choice{
		Message: llm.Message{Role: "assistant", Content: "done"},
	})
	if final.HistoryEntry.FinishReason != "stop" {
		t.Fatalf("final default finish_reason = %q, want stop", final.HistoryEntry.FinishReason)
	}

	// Provider-supplied value is preserved
	length := h.buildAgentLoopAssistantTurn(nil, llm.Choice{
		FinishReason: "length",
		Message:      llm.Message{Role: "assistant", Content: "truncated"},
	})
	if length.HistoryEntry.FinishReason != "length" {
		t.Fatalf("preserved finish_reason = %q, want length", length.HistoryEntry.FinishReason)
	}
}

func TestPendingUserReplyBindingSurvivesTranscriptReconciliation(t *testing.T) {
	question := "请查看并确认需求是否准确，或提出修改意见。确认后我将进入技术设计阶段。"
	pendingHistory := []agent.ConversationEntry{
		{Role: "user", Content: "在 d:\\workprj\\testprj 下开发一个打地鼠游戏。"},
		{Role: "assistant", Content: "# 打地鼠游戏 - 需求文档\n" + question},
	}
	currentHistory := []agent.ConversationEntry{
		{Role: "user", Content: "北京天气"},
		{Role: "assistant", Content: "天气结果"},
		{Role: "user", Content: "在 d:\\workprj\\testprj 下开发一个打地鼠游戏。"},
		{Role: "assistant", Content: "# 打地鼠游戏 - 需求文档\n" + question},
	}

	pending, fresh := pendingUserReplyForCurrentHistory(&pendingUserReplyState{
		Question:  question,
		History:   pendingHistory,
		Timestamp: time.Now(),
	}, currentHistory)
	if pending == nil || !fresh {
		t.Fatal("pending reply should remain bound after client transcript reconciliation prepends older entries")
	}
}

func TestPendingUserReplyBindingRejectsQuestionWithLaterUserMessage(t *testing.T) {
	question := "Should I check the A100 server now?"
	currentHistory := []agent.ConversationEntry{
		{Role: "user", Content: "server-task: check A100 status"},
		{Role: "assistant", Content: question},
		{Role: "user", Content: "game-task: create snake2 in D:\\workprj\\snake2"},
		{Role: "assistant", Content: "Run it with .\\build\\Release\\snake2.exe"},
	}

	_, fresh := pendingUserReplyForCurrentHistory(&pendingUserReplyState{
		Question:  question,
		History:   []agent.ConversationEntry{{Role: "user", Content: "server-task: check A100 status"}, {Role: "assistant", Content: question}},
		Timestamp: time.Now(),
	}, currentHistory)
	if fresh {
		t.Fatal("pending reply must not bind after a later user message starts another task")
	}
}

func TestPendingUserReplyBindingRejectsShortSubstringMatch(t *testing.T) {
	currentHistory := []agent.ConversationEntry{
		{Role: "user", Content: "current task"},
		{Role: "assistant", Content: "ongoing work is complete"},
	}

	_, fresh := pendingUserReplyForCurrentHistory(&pendingUserReplyState{
		Question:  "go",
		Timestamp: time.Now(),
	}, currentHistory)
	if fresh {
		t.Fatal("short pending question must not bind by substring match")
	}
}

func TestPendingUserReplyAnswerAmbiguousIntentBindsByFreshPending(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"probably answering"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-pending-ambiguous"
	pending := &pendingUserReplyState{
		Question:  "Which option should I use?",
		History:   []agent.ConversationEntry{{Role: "user", Content: "choose option"}},
		Timestamp: time.Now(),
	}
	h.pendingUserReply.Store(userID, pending)

	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "go"})
	if resp == nil || resp.Error != "" {
		t.Fatalf("expected successful response, got %+v", resp)
	}
	// The auxiliary answer classifier returned garbage (unclassified). The
	// fresh pending question must bind the reply anyway — parking it costs
	// the turn its task context and lets a short answer classify standalone
	// (production 2026-08-27: 16-rune answer → coding surface). Downstream
	// arbitration (a confident bare verdict) still protects a real switch.
	if _, ok := h.pendingUserReply.Load(userID); ok {
		t.Fatal("unclassified fresh answer must bind to the pending question, not park it")
	}
	if entries := h.memory.Load(userID); len(entries) == 0 {
		t.Fatal("binding must restore the bound question context into memory")
	}
}

func TestHandleIMMessage_StalePlainTextReplyDoesNotSignalClearUI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-pending-clear"
	h.pendingUserReply.Store(userID, &pendingUserReplyState{
		Question: "Which model should I deploy?",
		History: []agent.ConversationEntry{
			{Role: "user", Content: "install server"},
			{Role: "assistant", Content: "Which model should I deploy?"},
		},
		Timestamp: time.Now(),
	})
	h.pendingReplyAnswerClassifier = func(question, answer string) (bool, error) { return true, nil }
	h.memory.Save(userID, []agent.ConversationEntry{{Role: "user", Content: "stale task"}})

	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "go ahead"})
	if resp == nil || resp.Error != "" {
		t.Fatalf("expected successful response, got %+v", resp)
	}
	if resp.ClearUI {
		t.Fatalf("stale pending reply must not restore old context or clear UI, got %+v", resp)
	}
}

func TestHandleIMMessage_PendingTextReplyDoesNotCaptureFreshDeploymentTask(t *testing.T) {
	var requestBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "Assistant message:") {
			requestBody = string(body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"starting nginx deployment"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		LLMConfigFunc: func() corelib.MaclawLLMConfig {
			return corelib.MaclawLLMConfig{URL: server.URL, Model: "test-model", Protocol: "openai"}
		},
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-pending-fresh-task"
	h.pendingUserReply.Store(userID, &pendingUserReplyState{
		Question: "Which model should I deploy?",
		History: []agent.ConversationEntry{
			{Role: "user", Content: "install-server-task: choose model"},
			{Role: "assistant", Content: "Which model should I deploy?"},
		},
		Timestamp: time.Now(),
	})
	h.pendingReplyAnswerClassifier = func(question, answer string) (bool, error) { return false, nil }
	h.memory.Save(userID, []agent.ConversationEntry{
		{Role: "user", Content: "current task context"},
		{Role: "assistant", Content: "ready"},
	})

	resp := h.HandleIMMessage(IMUserMessage{UserID: userID, Platform: "desktop", Text: "\u90e8\u7f72 nginx \u5230\u670d\u52a1\u5668"})
	if resp == nil || resp.Error != "" {
		t.Fatalf("expected successful response, got %+v", resp)
	}
	if strings.Contains(requestBody, "install-server-task: choose model") {
		t.Fatalf("pending question context captured a fresh deployment task: %s", requestBody)
	}
	if !strings.Contains(requestBody, "\u90e8\u7f72 nginx \u5230\u670d\u52a1\u5668") {
		t.Fatalf("expected fresh deployment request in LLM request, got %s", requestBody)
	}
}

func TestGoalContinuationDoesNotBindPendingUserReply(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-goal-cont-pending"
	question := "DrawEllipse takes center x,y, but which radius?"
	h.pendingUserReply.Store(userID, &pendingUserReplyState{
		Question: question,
		History: []agent.ConversationEntry{
			{Role: "user", Content: "[系统续接][execute] 当前步骤 4"},
			{Role: "assistant", Content: question},
		},
		Timestamp: time.Now(),
	})
	classified := make(chan struct{}, 1)
	h.pendingReplyAnswerClassifier = func(_, _ string) (bool, error) {
		classified <- struct{}{}
		return true, nil
	}
	entries := []agent.ConversationEntry{
		{Role: "user", Content: "[系统续接][execute] 当前步骤 4"},
		{Role: "assistant", Content: question},
	}
	var slot *agent.UnfinishedTaskSlot
	for _, msg := range []IMUserMessage{
		{UserID: userID, Platform: "goal-continuation", Text: "[系统续接][execute] 当前步骤 4. 物理系统集成与调参"},
		{UserID: userID, Platform: "desktop", Text: "[系统续接][plan] 分解目标"},
	} {
		ctx, bound := h.bindPendingUserReplyAnswer(msg, strings.TrimSpace(msg.Text), &entries, &slot)
		if bound || ctx != "" {
			t.Fatalf("goal continuation must not bind as a user answer: platform=%s ctx=%q", msg.Platform, ctx)
		}
	}
	raw, ok := h.pendingUserReply.Load(userID)
	if !ok {
		t.Fatal("goal continuation must leave the pending question for a real user reply")
	}
	pending, _ := raw.(*pendingUserReplyState)
	if pending == nil || pending.Question != question {
		t.Fatalf("pending question changed: %+v", raw)
	}
	select {
	case <-classified:
		t.Fatal("goal continuation must not classify the pending answer")
	default:
	}
}

func TestGoalContinuationTurnDoesNotStorePendingUserReply(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-goal-pending-store"
	h.pendingUserReply.Store(userID, &pendingUserReplyState{
		Question:  "older question?",
		Timestamp: time.Now(),
	})
	classified := make(chan string, 1)
	h.pendingReplyPromptClassifier = func(text string) (bool, error) {
		classified <- text
		return true, nil
	}
	history := []agent.ConversationEntry{
		{Role: "user", Content: "设计并实现一个愤怒的小鸟游戏"},
		{Role: "assistant", Content: "older question?"},
		{Role: "user", Content: "[系统续接][execute] 当前步骤 4. 物理系统集成与调参"},
		{Role: "assistant", Content: "先看依赖"},
		{Role: "tool", Content: "ok"},
		{Role: "user", Content: buildLiveSteerUserMessage("看一下椭圆")},
		{Role: "system", Content: "[system] 本轮还没结束"},
		{Role: "assistant", Content: "半径用哪个？"},
	}
	if got := turnOpeningUserText(history); !isGoalSystemContinuation(got) {
		t.Fatalf("turn opener = %q", got)
	}
	h.updatePendingUserReplyFromHistory(userID, history, &IMAgentResponse{Text: "半径用哪个？"})
	select {
	case text := <-classified:
		t.Fatalf("goal continuation must not classify the essay as a user question: %q", text)
	case <-time.After(300 * time.Millisecond):
	}
	raw, ok := h.pendingUserReply.Load(userID)
	if !ok {
		t.Fatal("older pending reply must remain")
	}
	pending, _ := raw.(*pendingUserReplyState)
	if pending == nil || pending.Question != "older question?" {
		t.Fatalf("pending question changed: %+v", raw)
	}

	userID = "u-goal-pending-real-user"
	real := []agent.ConversationEntry{
		{Role: "user", Content: "[系统续接][execute] 上一轮"},
		{Role: "assistant", Content: "步骤已记录"},
		{Role: "user", Content: "半径用 10 还是 20？"},
		{Role: "user", Content: buildLiveSteerUserMessage("用 10")},
		{Role: "assistant", Content: "你确认用 10 吗？"},
	}
	if got := turnOpeningUserText(real); got != "半径用 10 还是 20？" {
		t.Fatalf("real turn opener = %q", got)
	}
	h.updatePendingUserReplyFromHistory(userID, real, &IMAgentResponse{Text: "你确认用 10 吗？"})
	select {
	case text := <-classified:
		if !strings.Contains(text, "你确认用 10 吗") {
			t.Fatalf("classified the wrong turn: %q", text)
		}
	case <-time.After(time.Second):
		t.Fatal("a real user turn after an older continuation must still classify")
	}
	deadline := time.Now().Add(time.Second)
	for {
		raw, ok = h.pendingUserReply.Load(userID)
		if ok {
			if pending, _ = raw.(*pendingUserReplyState); pending != nil && strings.Contains(pending.Question, "你确认用 10 吗") {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("a real user turn must store the pending question")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestGoalContinuationDoesNotConsumePendingAskUser(t *testing.T) {
	h := NewIMMessageHandlerStandalone(StandaloneConfig{
		MaxIterationsFunc: func() int { return 1 },
	})
	defer h.memory.Stop()

	userID := "u-goal-ask-user"
	question := "半径用 10 还是 20？"
	history := []agent.ConversationEntry{
		{Role: "user", Content: "[系统续接][execute] 当前步骤 4"},
		{Role: "assistant", Content: question},
	}
	h.pendingAskUser.Store(userID, &pendingAskUserState{
		Question:  question,
		History:   history,
		Timestamp: time.Now(),
	})

	ctx, ws, consumed, settled := h.consumePendingAskUserAnswer(userID, "[系统续接][execute] 当前步骤 4. 物理系统集成与调参", history)
	if consumed || settled || ctx != "" || ws != nil {
		t.Fatalf("goal continuation consumed ask_user: ctx=%q consumed=%v settled=%v", ctx, consumed, settled)
	}
	raw, ok := h.pendingAskUser.Load(userID)
	if !ok {
		t.Fatal("goal continuation must leave ask_user waiting for the person")
	}
	pending, _ := raw.(*pendingAskUserState)
	if pending == nil || pending.Question != question {
		t.Fatalf("ask_user question changed: %+v", raw)
	}
}

func TestGoalContinuationKeepsPendingQuestionFresh(t *testing.T) {
	question := "半径用 10 还是 20？"
	pendingHistory := []agent.ConversationEntry{
		{Role: "user", Content: "设计并实现一个愤怒的小鸟游戏"},
		{Role: "assistant", Content: question},
	}
	afterContinuation := append(append([]agent.ConversationEntry{}, pendingHistory...),
		agent.ConversationEntry{Role: "user", Content: "[系统续接][execute] 当前步骤 4. 物理系统集成与调参"},
		agent.ConversationEntry{Role: "assistant", Content: "先核对物理循环。"},
	)
	pending, fresh := pendingUserReplyForCurrentHistory(&pendingUserReplyState{
		Question:  question,
		History:   pendingHistory,
		Timestamp: time.Now(),
	}, afterContinuation)
	if pending == nil || !fresh {
		t.Fatal("a saved goal continuation must leave the question waiting for the person")
	}

	afterRealUser := append(append([]agent.ConversationEntry{}, afterContinuation...),
		agent.ConversationEntry{Role: "user", Content: "用 10"},
		agent.ConversationEntry{Role: "assistant", Content: "好"},
	)
	if _, fresh := pendingUserReplyForCurrentHistory(&pendingUserReplyState{
		Question:  question,
		History:   pendingHistory,
		Timestamp: time.Now(),
	}, afterRealUser); fresh {
		t.Fatal("a real user message after the question must retire the pending reply")
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
