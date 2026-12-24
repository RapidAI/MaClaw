package guiapp

import (
	"context"
	"errors"
	"net/http"
	"testing"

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
