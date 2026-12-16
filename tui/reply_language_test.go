package main

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestBuildSystemPromptDepsCarriesUILanguage(t *testing.T) {
	en := &TUIApp{appConfig: corelib.AppConfig{Language: "en"}}
	if got := en.buildSystemPromptDeps().Config.OutputLanguage; got != "en" {
		t.Fatalf("TUI deps OutputLanguage = %q, want en", got)
	}
	zh := &TUIApp{appConfig: corelib.AppConfig{}}
	if got := zh.buildSystemPromptDeps().Config.OutputLanguage; got != "zh" {
		t.Fatalf("TUI deps default OutputLanguage = %q, want zh", got)
	}
}

func TestTUIHandBuiltPromptsCarryInterfaceLanguage(t *testing.T) {
	app := &TUIApp{appConfig: corelib.AppConfig{Language: "en"}}
	btw := buildTuiBtwSystemPrompt(app, "latest news")
	if !strings.Contains(btw, "Interface language: English (en)") {
		t.Fatalf("TUI btw prompt missing reply-language contract:\n%s", btw)
	}
	rpc := (&rpcCallbacks{app: app}).BuildSystemPrompt("", false)
	if !strings.Contains(rpc, "Interface language: English (en)") {
		t.Fatalf("TUI RPC prompt missing reply-language contract:\n%s", rpc)
	}
	loop := (&tuiLoopCycleCallbacks{parent: &tuiLoopCommandCallbacks{app: app}}).BuildSystemPrompt("", false)
	if !strings.Contains(loop, "Interface language: English (en)") {
		t.Fatalf("TUI loop prompt missing reply-language contract:\n%s", loop)
	}
}
