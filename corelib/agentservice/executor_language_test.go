package agentservice

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestServiceSystemPromptCarriesInterfaceLanguage(t *testing.T) {
	en := serviceSystemPrompt(ExecuteRequest{Config: corelib.AppConfig{Language: "en"}})
	if !strings.Contains(en, "Interface language: English (en)") {
		t.Fatalf("service prompt missing English reply-language contract:\n%s", en)
	}
	zh := serviceSystemPrompt(ExecuteRequest{Config: corelib.AppConfig{Language: "zh-Hans"}})
	if !strings.Contains(zh, "界面语言：简体中文（zh-Hans）") {
		t.Fatalf("service prompt missing zh-Hans reply-language contract:\n%s", zh)
	}
}
