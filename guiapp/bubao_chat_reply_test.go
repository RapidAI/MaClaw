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
	origFallback := bubaoCasualChatFallbackConfig
	t.Cleanup(func() {
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatFallbackConfig = origFallback
	})

	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, false
	}
	bubaoCasualChatFallbackConfig = func(_ *App, _ corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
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
		return `{"answered":true,"reply":"南京今天晴转多云，1℃到8℃，风不算大，出门记得多穿点。"}`, nil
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
		return `<think>snippets have exact forecast</think>{"answered":true,"reply":"南京今天多云转晴，2℃到9℃。"}`, nil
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

	// 5. search snippets lacking a concrete answer escalate to a background task (Handled=false)
	// instead of swallowing the turn with an apology.
	callCount = 0
	bubaoCasualChatWebSearch = func(_ context.Context, _ *App, _ string, _ int) (websearch.SearchResponse, error) {
		return websearch.SearchResponse{
			Results: []websearch.SearchResult{
				{Title: "北京寒潮预警", Snippet: "昨天北京发布寒潮蓝色预警，全天冰点以下。"},
			},
		}, nil
	}
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		callCount++
		if callCount == 1 {
			return `{"mode":"search","reply":"","query":"北京天气 2026年12月27日"}`, nil
		}
		return `{"answered":false,"reply":"抱歉没找到今天的具体温度"}`, nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "好，帮我查下北京天气"})
	if res.Handled || res.Reason != "light search unanswered" {
		t.Fatalf("expected Handled=false with unanswered reason when snippets lack concrete answer, got %+v", res)
	}

	// 6. non-JSON / malformed synth output also fails closed to a background task.
	callCount = 0
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		callCount++
		if callCount == 1 {
			return `{"mode":"search","reply":"","query":"北京天气 2026年12月27日"}`, nil
		}
		return "抱歉，我没查到具体数字。", nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "好，帮我查下北京天气"})
	if res.Handled || res.Reason != "light search unanswered" {
		t.Fatalf("expected Handled=false on non-JSON synth output, got %+v", res)
	}

	// 7. code-fenced JSON with stray braces still parses, and answered=true with empty reply fails closed.
	reply, ok := parseBubaoLightSearchSynth("note {ignored} ```json\n{\"answered\":true,\"reply\":\"北京今天晴，-4℃～3℃。\"}\n```")
	if !ok || reply != "北京今天晴，-4℃～3℃。" {
		t.Fatalf("expected fenced JSON with stray braces to parse, got ok=%v reply=%q", ok, reply)
	}
	if reply, ok := parseBubaoLightSearchSynth(`{"answered":true,"reply":"   "}`); ok || reply != "" {
		t.Fatalf("expected empty reply with answered=true to fail closed, got ok=%v reply=%q", ok, reply)
	}
}

func TestBubaoCasualChatDecidePromptRequiresConcreteTaskAndSupportsClarifyMode(t *testing.T) {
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
		return `{"mode":"clarify","reply":"我这边挺好的呀！你是随便聊聊，还是想让我帮你查下天气或今天的安排？"}`, nil
	}

	app := &App{}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "今天怎样？",
		ForceChat: false,
		History: []BubaoCasualChatTurn{
			{Role: "user", Text: "你好呀"},
			{Role: "assistant", Text: "早安呀！今天有什么特别安排吗？"},
		},
	})
	if !res.Handled || res.Source != "model" {
		t.Fatalf("expected clarify mode to be handled conversationally, got %+v", res)
	}
	for _, want := range []string{"所有语言", "对话连续性", "必须包含明确、具体、可执行的目标", "绝不能新建后台任务"} {
		if !strings.Contains(gotSystem, want) {
			t.Fatalf("expected decide prompt to contain %q, got: %s", want, gotSystem)
		}
	}
	if strings.Contains(gotSystem, "拿不准且风险较大时判为 task") {
		t.Fatalf("decide prompt must not bias uncertain conversational turns toward task")
	}
}

func TestBubaoCasualChatStripsThinkBlocksAndReportsParseError(t *testing.T) {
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

	// 1. <think> block containing braces must not corrupt JSON decision parsing.
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return "<think>Consider {\"mode\":\"task\"} vs chat. User is greeting in Japanese.</think>\n{\"mode\":\"chat\",\"reply\":\"おはようございます！今日はどんなご予定ですか？\"}", nil
	}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{Text: "今日はどう？", ForceChat: false})
	if !res.Handled || res.Source != "model" || res.Reply != "おはようございます！今日はどんなご予定ですか？" {
		t.Fatalf("expected think block to be stripped before JSON parse, got %+v", res)
	}

	// 2. <think> block in force-chat reply must not leak into user-visible text,
	// including when preceded by Unicode characters whose lowercase changes byte length (e.g. Turkish İ).
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return "İstanbul <THINK>internal reasoning</THINK> harika!", nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "hey", ForceChat: true})
	if !res.Handled || res.Reply != "İstanbul  harika!" {
		t.Fatalf("expected think block stripped safely with multibyte Unicode, got %+v", res)
	}

	// 3. Extra braces in surrounding prose must not break JSON object extraction.
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return `{"mode":"chat","reply":"挺好的呀，今天想聊点什么？"} (note: {chat} mode)`, nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "今天怎样？", ForceChat: false})
	if !res.Handled || res.Source != "model" || res.Reply != "挺好的呀，今天想聊点什么？" {
		t.Fatalf("expected JSON extraction to tolerate trailing braces, got %+v", res)
	}

	// 4. Malformed non-JSON output reports parse error rather than silently claiming not_chat.
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return "not json at all", nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "hello", ForceChat: false})
	if res.Handled || res.Reason != "parse error" {
		t.Fatalf("expected parse error reason on malformed output, got %+v", res)
	}
}

func TestBubaoCasualChatFailsOverOnPrimaryTimeoutToBackupEndpoint(t *testing.T) {
	origCfg := bubaoCasualChatConfig
	origFallback := bubaoCasualChatFallbackConfig
	origDoReq := bubaoCasualChatDoRequest
	origLocal := bubaoCasualChatLocalIsChat
	origNow := bubaoCasualChatNow
	primaryCfg := corelib.MaclawLLMConfig{URL: "https://hub.example.invalid/v1", Model: "auto"}
	clearBubaoCasualChatPrimaryCooldown(primaryCfg)
	t.Cleanup(func() {
		clearBubaoCasualChatPrimaryCooldown(primaryCfg)
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatFallbackConfig = origFallback
		bubaoCasualChatDoRequest = origDoReq
		bubaoCasualChatLocalIsChat = origLocal
		bubaoCasualChatNow = origNow
	})

	now := time.Date(2026, 12, 27, 9, 45, 0, 0, time.UTC)
	bubaoCasualChatNow = func() time.Time { return now }
	bubaoCasualChatLocalIsChat = func(_ *App, _ string, _ []BubaoCasualChatTurn) bool { return false }
	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return primaryCfg, true
	}
	bubaoCasualChatFallbackConfig = func(_ *App, _ corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "https://primary.example.invalid/v1", Model: "gemini-helium"}, true
	}

	var calls []string
	primaryFails := true
	bubaoCasualChatDoRequest = func(ctx context.Context, cfg corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client, _ time.Duration) (*llmSimpleResponse, error) {
		calls = append(calls, cfg.Model)
		if cfg.Model == "auto" && primaryFails {
			return nil, context.DeadlineExceeded
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return &llmSimpleResponse{Content: `{"mode":"chat","reply":"我在呢！今天想聊点什么？"}`}, nil
	}

	app := &App{}
	// Turn 1: primary times out -> fails over to backup and arms cooldown.
	res := app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "你好唠点",
		ForceChat: false,
	})
	if !res.Handled || res.Source != "model" || res.Reply != "我在呢！今天想聊点什么？" {
		t.Fatalf("expected failover to backup model to succeed, got %+v", res)
	}
	if len(calls) != 2 || calls[0] != "auto" || calls[1] != "gemini-helium" {
		t.Fatalf("expected primary then fallback calls, got %v", calls)
	}

	// Turn 2 (within cooldown): skips slow primary directly to backup.
	calls = nil
	now = now.Add(30 * time.Second)
	res = app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "最近挺忙的",
		ForceChat: false,
	})
	if !res.Handled || res.Source != "model" {
		t.Fatalf("expected cooldown turn to succeed via backup, got %+v", res)
	}
	if len(calls) != 1 || calls[0] != "gemini-helium" {
		t.Fatalf("expected cooldown to skip primary and call backup directly, got %v", calls)
	}

	// Turn 3 (after cooldown): probes primary again and recovers when healthy.
	calls = nil
	primaryFails = false
	now = now.Add(bubaoCasualChatFailoverCooldown)
	res = app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "讲个笑话",
		ForceChat: false,
	})
	if !res.Handled || res.Source != "model" {
		t.Fatalf("expected post-cooldown turn to succeed, got %+v", res)
	}
	if len(calls) != 1 || calls[0] != "auto" {
		t.Fatalf("expected primary to be probed again after cooldown, got %v", calls)
	}
}

func TestBubaoCasualChatLocalHeadPreventsTaskFallbackOnModelErrorOnly(t *testing.T) {
	origCfg := bubaoCasualChatConfig
	origAsk := bubaoCasualChatAskLLM
	origLocal := bubaoCasualChatLocalIsChat
	t.Cleanup(func() {
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatAskLLM = origAsk
		bubaoCasualChatLocalIsChat = origLocal
	})

	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://example.invalid", Model: "auto"}, true
	}
	bubaoCasualChatLocalIsChat = func(_ *App, _ string, _ []BubaoCasualChatTurn) bool {
		return true
	}

	app := &App{}

	// 1. Model error + high-confidence local chat -> Handled=true fallback (never dumps into create_task).
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return "", context.DeadlineExceeded
	}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{Text: "你好唠点", ForceChat: false})
	if !res.Handled || res.Source != "fallback" {
		t.Fatalf("expected local chat fallback on model error, got %+v", res)
	}

	// 2. Parse error + high-confidence local chat -> Handled=true fallback.
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return "garbled output", nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "你好唠点", ForceChat: false})
	if !res.Handled || res.Source != "fallback" {
		t.Fatalf("expected local chat fallback on parse error, got %+v", res)
	}

	// 3. Explicit LLM mode="task" is still respected even when local head says chat.
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return `{"mode":"task","reply":""}`, nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "帮我查一下任务列表", ForceChat: false})
	if res.Handled {
		t.Fatalf("expected explicit LLM task decision to win over local head, got %+v", res)
	}

	// 4. Explicit LLM mode="chat" with empty reply stays handled as fallback instead of creating a task.
	bubaoCasualChatLocalIsChat = func(_ *App, _ string, _ []BubaoCasualChatTurn) bool { return false }
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return `{"mode":"chat","reply":""}`, nil
	}
	res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "今天怎样？", ForceChat: false})
	if !res.Handled || res.Source != "fallback" {
		t.Fatalf("expected mode=chat with empty reply to fall back conversationally, got %+v", res)
	}
}

func TestBubaoCasualChatUsesFallbackConfigWhenBubaoConfigUnavailable(t *testing.T) {
	origCfg := bubaoCasualChatConfig
	origFallback := bubaoCasualChatFallbackConfig
	origAsk := bubaoCasualChatAskLLM
	t.Cleanup(func() {
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatFallbackConfig = origFallback
		bubaoCasualChatAskLLM = origAsk
	})

	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, false
	}
	bubaoCasualChatFallbackConfig = func(_ *App, _ corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "https://primary.example.invalid/v1", Model: "gemini-helium"}, true
	}
	var gotModel string
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, cfg corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		gotModel = cfg.Model
		return `{"mode":"chat","reply":"我在呢，直接用主模型陪你聊！"}`, nil
	}

	app := &App{}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{Text: "今天怎样？", ForceChat: false})
	if !res.Handled || res.Source != "model" || gotModel != "gemini-helium" {
		t.Fatalf("expected fallback primary model to answer when Bubao config missing, got res=%+v model=%q", res, gotModel)
	}
}
