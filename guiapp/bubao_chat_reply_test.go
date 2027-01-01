package guiapp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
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

func TestBubaoCasualChatQuickAnswerAndSearchEscalatesToTask(t *testing.T) {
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

	app := &App{}

	// 1. quick_answer returns directly without spawning a task.
	var gotSystem string
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, messages []interface{}, _ *http.Client) (string, error) {
		if len(messages) > 0 {
			if m, ok := messages[0].(map[string]string); ok {
				gotSystem = m["content"]
			}
		}
		return `{"mode":"quick_answer","reply":"「Hello world」中文是「你好，世界」。"}`, nil
	}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{Text: "翻译一下 Hello world"})
	if !res.Handled || res.Source != "quick_answer" {
		t.Fatalf("expected quick_answer, got res=%+v", res)
	}
	if strings.Contains(gotSystem, `mode="search"`) {
		t.Fatalf("decide prompt must not advertise removed search mode, got:\n%s", gotSystem)
	}

	// 2. Web lookups (even if a model still emits search/web_search/lookup) go straight to background tasks
	// in a single LLM call with no light-search delay.
	for _, mode := range []string{"search", "web_search", "lookup"} {
		callCount := 0
		bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
			callCount++
			return `{"mode":"` + mode + `","reply":"不应直接回复","query":"北京天气"}`, nil
		}
		res = app.BubaoCasualChat(BubaoCasualChatRequest{Text: "好，帮我查下北京天气"})
		if res.Handled || res.Reason != "not chat" || callCount != 1 {
			t.Fatalf("mode=%q: expected immediate escalation to task in 1 LLM call, got res=%+v callCount=%d", mode, res, callCount)
		}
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
	origFallback := bubaoCasualChatFallbackConfig
	origAsk := bubaoCasualChatAskLLM
	t.Cleanup(func() {
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatFallbackConfig = origFallback
		bubaoCasualChatAskLLM = origAsk
	})

	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://example.invalid", Model: "test"}, true
	}
	bubaoCasualChatFallbackConfig = func(_ *App, _ corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, false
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
	origFallback := bubaoCasualChatFallbackConfig
	origAsk := bubaoCasualChatAskLLM
	origLocal := bubaoCasualChatLocalIsChat
	t.Cleanup(func() {
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatFallbackConfig = origFallback
		bubaoCasualChatAskLLM = origAsk
		bubaoCasualChatLocalIsChat = origLocal
	})

	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://example.invalid", Model: "auto"}, true
	}
	bubaoCasualChatFallbackConfig = func(_ *App, _ corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{}, false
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

func TestBubaoCasualChatDecideModeIsolatesPlainTextHistory(t *testing.T) {
	origCfg := bubaoCasualChatConfig
	origAsk := bubaoCasualChatAskLLM
	t.Cleanup(func() {
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatAskLLM = origAsk
	})

	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://example.invalid", Model: "auto"}, true
	}

	var gotMessages []interface{}
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, messages []interface{}, _ *http.Client) (string, error) {
		gotMessages = messages
		return `{"mode":"chat","reply":"哎呀对，今天确实是元旦节！刚说顺嘴了，新年快乐呀。"}`, nil
	}

	app := &App{}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "今天不是元旦节吗？",
		ForceChat: false,
		History: []BubaoCasualChatTurn{
			{Role: "user", Text: "你好唠点"},
			{Role: "assistant", Text: "嗨！2027年1月1日，新年好呀。今天星期五，新年第一个工作日，感觉咋样？"},
		},
	})
	if !res.Handled || res.Source != "model" {
		t.Fatalf("expected multi-turn follow-up to stay in chat, got %+v", res)
	}
	if len(gotMessages) != 2 {
		t.Fatalf("expected system + single user message in decide mode, got %d messages", len(gotMessages))
	}
	for _, msg := range gotMessages {
		if m, ok := msg.(map[string]string); ok && m["role"] == "assistant" {
			t.Fatalf("decide mode must not include raw plain-text assistant turn, got %+v", gotMessages)
		}
	}
	userMsg, ok := gotMessages[1].(map[string]string)
	if !ok {
		t.Fatalf("expected user message map, got %T", gotMessages[1])
	}
	for _, want := range []string{"<conversation_history>", "你好唠点", "新年好呀", "<latest_user_message>", "今天不是元旦节吗？"} {
		if !strings.Contains(userMsg["content"], want) {
			t.Fatalf("expected decide user prompt to contain %q, got:\n%s", want, userMsg["content"])
		}
	}
}

func TestBubaoCasualChatStripsExtendedReasoningTags(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "thinking tag",
			raw:  "<thinking>draft {\"mode\":\"task\"}</thinking>\n{\"mode\":\"chat\",\"reply\":\"对呀，元旦快乐！\"}",
			want: "对呀，元旦快乐！",
		},
		{
			name: "reasoning tag",
			raw:  "<reasoning>context check</reasoning>\n{\"mode\":\"chat\",\"reply\":\"新年好呀！\"}",
			want: "新年好呀！",
		},
	}
	for _, tc := range cases {
		d := parseBubaoCasualChatDecision(tc.raw)
		if d.ParseFailed || d.Mode != "chat" || d.Reply != tc.want {
			t.Fatalf("%s: expected chat reply %q, got %+v", tc.name, tc.want, d)
		}
	}
}

func TestBubaoCasualChatRetriesFallbackOnParseError(t *testing.T) {
	origCfg := bubaoCasualChatConfig
	origFallback := bubaoCasualChatFallbackConfig
	origAsk := bubaoCasualChatAskLLM
	origDoReq := bubaoCasualChatDoRequest
	origLocal := bubaoCasualChatLocalIsChat
	primaryCfg := corelib.MaclawLLMConfig{URL: "https://hub.example.invalid/v1", Model: "auto"}
	clearBubaoCasualChatPrimaryCooldown(primaryCfg)
	t.Cleanup(func() {
		clearBubaoCasualChatPrimaryCooldown(primaryCfg)
		bubaoCasualChatConfig = origCfg
		bubaoCasualChatFallbackConfig = origFallback
		bubaoCasualChatAskLLM = origAsk
		bubaoCasualChatDoRequest = origDoReq
		bubaoCasualChatLocalIsChat = origLocal
	})

	bubaoCasualChatLocalIsChat = func(_ *App, _ string, _ []BubaoCasualChatTurn) bool { return false }
	bubaoCasualChatConfig = func(_ *App, _ string) (corelib.MaclawLLMConfig, bool) {
		return primaryCfg, true
	}
	bubaoCasualChatFallbackConfig = func(_ *App, _ corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "https://primary.example.invalid/v1", Model: "deepseek-flash"}, true
	}
	bubaoCasualChatAskLLM = func(_ context.Context, _ *App, _ corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client) (string, error) {
		return "嗨，对呀，今天确实是元旦节！", nil
	}
	fallbackCalls := 0
	bubaoCasualChatDoRequest = func(_ context.Context, cfg corelib.MaclawLLMConfig, _ []interface{}, _ *http.Client, _ time.Duration) (*llmSimpleResponse, error) {
		fallbackCalls++
		if cfg.Model != "deepseek-flash" {
			t.Fatalf("expected fallback model deepseek-flash, got %q", cfg.Model)
		}
		return &llmSimpleResponse{Content: `{"mode":"chat","reply":"对呀，今天是元旦节！刚嘴瓢了，新年快乐～"}`}, nil
	}

	app := &App{}
	res := app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "今天不是元旦节吗？",
		ForceChat: false,
	})
	if fallbackCalls != 1 {
		t.Fatalf("expected exactly 1 fallback endpoint retry on parse error, got %d", fallbackCalls)
	}
	if !res.Handled || res.Source != "model" || res.Reply != "对呀，今天是元旦节！刚嘴瓢了，新年快乐～" {
		t.Fatalf("expected retry on fallback to handle chat turn, got %+v", res)
	}
	if !isBubaoCasualChatPrimaryCoolingDown(primaryCfg) {
		t.Fatalf("expected successful parse_failed failover to arm primary cooldown")
	}

	// While cooling down (meaning bubaoCasualChatAskLLM already targeted fallback),
	// a parse error must not double-call fallback.
	fallbackCalls = 0
	res = app.BubaoCasualChat(BubaoCasualChatRequest{
		Text:      "今天不是元旦节吗？",
		ForceChat: false,
	})
	if res.Handled || res.Reason != "parse error" {
		t.Fatalf("expected parse error without double-calling fallback during cooldown, got %+v", res)
	}
	if fallbackCalls != 0 {
		t.Fatalf("expected 0 extra fallback retries during cooldown, got %d", fallbackCalls)
	}
}
