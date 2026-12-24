package guiapp

import (
	"context"
	"errors"
	"testing"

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
