package guiapp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

func TestBubaoCasualChatForceModeRepliesDirectly(t *testing.T) {
	origCfg := bubaoCasualChatConfig
	origAsk := bubaoCasualChatAskLLM
	t.Cleanup(func() {
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatAskLLM = origAsk
	})

	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://example.invalid", Model: "test"}, true
	}
	var gotMessages []interface{}
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, messages []interface{}, _ *http.Client) (string, error) {
		gotMessages = messages
		return "你好呀！我在呢，今天有什么想聊的或者要安排的事？", nil
	}

	app := &App{}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "你好呀",
		Lang:      "zh-Hans",
		ForceChat: true,
		History: []BubaoCasualChatTurn{
			{Role: "user", Text: "早"},
			{Role: "assistant", Text: "早安！"},
		},
	})
	if !res.Handled {
		t.Fatalf("expected Handled=true, got %+v", res)
	}
	if res.Source != "model" {
		t.Fatalf("expected Source=model, got %+v", res)
	}
	if res.Reply == "" {
		t.Fatalf("expected non-empty reply, got %+v", res)
	}
	// system + 2 history + current user
	if len(gotMessages) != 4 {
		t.Fatalf("expected 4 messages with history, got %d", len(gotMessages))
	}
}

func TestBubaoCasualChatForceModeFallsBackWithoutModel(t *testing.T) {
	origCfg := bubaoCasualChatConfig
	t.Cleanup(func() { bubaoCasualChatConfig = origCfg })

	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, false
	}

	app := &App{}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "你好呀",
		ForceChat: true,
	})
	if !res.Handled || res.Source != "fallback" {
		t.Fatalf("expected Handled=true fallback when ForceChat=true without model, got %+v", res)
	}
}

func TestBubaoCasualChatDecideModeAcceptsChatAndRejectsTask(t *testing.T) {
	origCfg := bubaoCasualChatConfig
	origAsk := bubaoCasualChatAskLLM
	t.Cleanup(func() {
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatAskLLM = origAsk
	})

	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://example.invalid", Model: "test"}, true
	}

	app := &App{}

	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return "```json\n{\"chat\":true,\"reply\":\"辛苦啦，先歇五分钟喝口水吧。\"}\n```", nil
	}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "今天好累啊",
		ForceChat: false,
	})
	if !res.Handled || res.Source != "model" || res.Reply != "辛苦啦，先歇五分钟喝口水吧。" {
		t.Fatalf("expected casual chat reply, got %+v", res)
	}

	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return `{"chat":false,"reply":""}`, nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "帮我查一下今天的黄金价格",
		ForceChat: false,
	})
	if res.Handled {
		t.Fatalf("expected Handled=false for actionable task, got %+v", res)
	}

	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return "", errors.New("timeout")
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "随便聊聊",
		ForceChat: false,
	})
	if res.Handled {
		t.Fatalf("expected Handled=false on model error when ForceChat=false, got %+v", res)
	}
}

func TestBubaoCasualChatDecideModeHandlesCorrectionFollowUpPrompt(t *testing.T) {
	origCfg := bubaoCasualChatConfig
	origAsk := bubaoCasualChatAskLLM
	t.Cleanup(func() {
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatAskLLM = origAsk
	})

	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://example.invalid", Model: "test"}, true
	}
	var gotSystem string
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, messages []interface{}, _ *http.Client) (string, error) {
		if len(messages) > 0 {
			if m, ok := messages[0].(map[string]string); ok {
				gotSystem = m["content"]
			}
		}
		return `{"chat":false,"reply":""}`, nil
	}

	app := &App{}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "总共有多少任凭国？\n任务？",
		ForceChat: false,
	})
	if res.Handled {
		t.Fatalf("expected Handled=false for corrected task query, got %+v", res)
	}
	for _, want := range []string{"纠正", "补充说明", "查任务"} {
		if !strings.Contains(gotSystem, want) {
			t.Fatalf("expected decide prompt to mention %q, got: %s", want, gotSystem)
		}
	}
}

func TestBubaoCasualChatInjectsClockAndAntiHallucinationRules(t *testing.T) {
	origCfg := bubaoCasualChatConfig
	origAsk := bubaoCasualChatAskLLM
	origNow := bubaoCasualChatNow
	t.Cleanup(func() {
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatAskLLM = origAsk
		bubaoCasualChatNow = origNow
	})

	bubaoCasualChatNow = func() time.Time {
		return time.Date(2026, 12, 26, 18, 20, 0, 0, time.FixedZone("CST", 8*3600))
	}
	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://example.invalid", Model: "test"}, true
	}

	var gotSystem string
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, messages []interface{}, _ *http.Client) (string, error) {
		if len(messages) > 0 {
			if m, ok := messages[0].(map[string]string); ok {
				gotSystem = m["content"]
			}
		}
		return "我在呢！现在是冬天了，北京实时天气我这边看不到，需要的话我可以帮你查一下。", nil
	}

	app := &App{}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{Text: "你好呀，北京最近怎样？", ForceChat: true})
	if !res.Handled {
		t.Fatalf("expected Handled=true, got %+v", res)
	}
	for _, want := range []string{"2026-12-26 18:20", "星期六", "不要编造", "没有联网或工具权限"} {
		if !strings.Contains(gotSystem, want) {
			t.Fatalf("expected force prompt to contain %q, got: %s", want, gotSystem)
		}
	}

	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, messages []interface{}, _ *http.Client) (string, error) {
		if len(messages) > 0 {
			if m, ok := messages[0].(map[string]string); ok {
				gotSystem = m["content"]
			}
		}
		return `{"chat":true,"reply":"你好呀！现在是12月底了，北京实时天气我这边看不到，需要的话我可以帮你查。"}`, nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "你好呀，北京最近怎样？", ForceChat: false})
	if !res.Handled {
		t.Fatalf("expected Handled=true, got %+v", res)
	}
	for _, want := range []string{"2026-12-26 18:20", "星期六", "不要编造实时天气"} {
		if !strings.Contains(gotSystem, want) {
			t.Fatalf("expected decide prompt to contain %q, got: %s", want, gotSystem)
		}
	}
}

func TestBubaoCasualChatLightSearchAndQuickAnswer(t *testing.T) {
	origCfg := bubaoCasualChatConfig
	origAsk := bubaoCasualChatAskLLM
	origSearch := bubaoCasualChatWebSearch
	origNow := bubaoCasualChatNow
	t.Cleanup(func() {
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatAskLLM = origAsk
		bubaoCasualChatWebSearch = origSearch
		bubaoCasualChatNow = origNow
	})

	bubaoCasualChatNow = func() time.Time {
		return time.Date(2026, 12, 26, 18, 20, 0, 0, time.FixedZone("CST", 8*3600))
	}
	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://example.invalid", Model: "test"}, true
	}

	app := &App{}

	// 1. quick_answer returns directly without spawning a task or web search.
	searchCalled := false
	bubaoCasualChatWebSearch = func(_ context.Context, _ *App, _ string, _ int) (websearch.SearchResponse, error) {
		searchCalled = true
		return websearch.SearchResponse{}, nil
	}
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return `{"mode":"quick_answer","reply":"「Hello world」中文是「你好，世界」。"}`, nil
	}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{Text: "翻译一下 Hello world"})
	if !res.Handled || res.Source != "quick_answer" || searchCalled {
		t.Fatalf("expected quick_answer without search, got res=%+v searchCalled=%v", res, searchCalled)
	}

	// 2. search runs background web search and synthesizes a natural concise reply.
	callCount := 0
	var gotQuery string
	bubaoCasualChatWebSearch = func(_ context.Context, _ *App, query string, _ int) (websearch.SearchResponse, error) {
		gotQuery = query
		return websearch.SearchResponse{
			Results: []websearch.SearchResult{
				{Title: "南京今日天气", Snippet: "南京今天晴转多云，气温 1℃～8℃，东北风 2 级。"},
			},
		}, nil
	}
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		callCount++
		if callCount == 1 {
			return `{"mode":"search","reply":"","query":"南京今日天气"}`, nil
		}
		return "南京今天晴转多云，1℃到8℃，风不算大，出门记得多穿点。", nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "是查南京天气"})
	if !res.Handled || res.Source != "search" || gotQuery != "南京今日天气" {
		t.Fatalf("expected light search result, got res=%+v query=%q", res, gotQuery)
	}
	if !strings.Contains(res.Reply, "1℃到8℃") {
		t.Fatalf("unexpected search reply: %q", res.Reply)
	}

	// 3. search skips empty leading entries and clips overlong queries.
	callCount = 0
	longQuery := strings.Repeat("南京天气", 40)
	bubaoCasualChatWebSearch = func(_ context.Context, _ *App, query string, _ int) (websearch.SearchResponse, error) {
		gotQuery = query
		return websearch.SearchResponse{
			Results: []websearch.SearchResult{
				{Title: "   ", Snippet: ""},
				{Title: "南京天气预报", Snippet: "南京今天多云转晴，2℃～9℃。"},
			},
		}, nil
	}
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		callCount++
		if callCount == 1 {
			return `{"mode":"search","reply":"","query":"` + longQuery + `"}`, nil
		}
		return "南京今天多云转晴，2℃到9℃。", nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "南京天气"})
	if !res.Handled || res.Source != "search" {
		t.Fatalf("expected search to skip empty leading entry, got %+v", res)
	}
	if len([]rune(gotQuery)) > bubaoCasualChatMaxQueryRunes {
		t.Fatalf("expected query to be clipped to %d runes, got %d", bubaoCasualChatMaxQueryRunes, len([]rune(gotQuery)))
	}

	// 4. search error gracefully falls back to Handled=false so the request is never lost.
	callCount = 0
	bubaoCasualChatWebSearch = func(_ context.Context, _ *App, _ string, _ int) (websearch.SearchResponse, error) {
		return websearch.SearchResponse{}, errors.New("network down")
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "是查南京天气"})
	if res.Handled {
		t.Fatalf("expected Handled=false when light search fails, got %+v", res)
	}
}
