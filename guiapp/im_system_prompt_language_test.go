package guiapp

import (
	"strings"
	"testing"
)

func TestBuildLightIMSystemPromptCarriesInterfaceLanguage(t *testing.T) {
	profile := ExecutionProfile{
		Layer:         string(executionLayerLight),
		TaskType:      "simple_lookup",
		PromptProfile: "light",
		Confidence:    0.78,
		Reason:        "test",
	}
	prompt := buildLightIMSystemPrompt(IMUserMessage{
		Text: "query the weather info of the capital",
		Lang: "en",
	}, profile, nil, "")
	if !strings.Contains(prompt, "Interface language: English (en)") {
		t.Fatalf("light GUI prompt missing English reply-language contract:\n%s", prompt)
	}
	if strings.Contains(prompt, "Chinese users get Chinese") {
		t.Fatalf("light GUI prompt kept the vague language-inference line:\n%s", prompt)
	}
}

func TestPromptResponseLanguageFollowsTurnThenAppSetting(t *testing.T) {
	h := &IMMessageHandler{app: &App{CurrentLanguage: "en"}}
	if got := h.promptResponseLanguage(nil); got != "en" {
		t.Fatalf("promptResponseLanguage(nil) = %q, want en", got)
	}
	if got := h.promptResponseLanguage(&LoopContext{Lang: "zh-Hant"}); got != "zh-Hant" {
		t.Fatalf("turn Lang must win, got %q", got)
	}
}

func TestFullSystemPromptUsesAppInterfaceLanguage(t *testing.T) {
	en := &IMMessageHandler{app: &App{testHomeDir: t.TempDir(), CurrentLanguage: "en"}}
	enPrompt := en.buildSystemPromptBase(false, "query the weather info of the capital")
	if !strings.Contains(enPrompt, "Interface language: English (en)") {
		t.Fatalf("English UI full prompt missing English reply-language contract")
	}
	if strings.Contains(enPrompt, "Chinese users get Chinese") {
		t.Fatal("full prompt still tells the model to infer language from a guessed user nationality")
	}
	zh := &IMMessageHandler{app: &App{testHomeDir: t.TempDir(), CurrentLanguage: "zh-Hans"}}
	zhPrompt := zh.buildSystemPromptBase(false, "乌兰巴托天气")
	if !strings.Contains(zhPrompt, "界面语言：简体中文（zh-Hans）") {
		t.Fatalf("zh-Hans UI full prompt missing Chinese reply-language contract")
	}
}

func TestEntryPromptUsesTurnLangWhenContextAndAppDiffer(t *testing.T) {
	h := &IMMessageHandler{app: &App{testHomeDir: t.TempDir(), CurrentLanguage: "zh-Hans"}}
	prompt := h.buildIMEntrySystemPrompt(IMUserMessage{
		UserID:   "user-1",
		Platform: "desktop",
		Text:     "query the weather info of the capital",
		Lang:     "en",
	}, nil, nil, false, "", "", "", "")
	if !strings.Contains(prompt, "Interface language: English (en)") {
		t.Fatalf("turn Lang must drive the reply-language contract even without loopCtx:\n%s", prompt)
	}
	if strings.Contains(prompt, "界面语言：简体中文") {
		t.Fatalf("turn Lang en was overridden by the app language setting")
	}
}

func TestCodingSummariesFollowTurnAndAppLanguage(t *testing.T) {
	cb := &codingSubAgentCallbacks{subagent: &CodingSubAgent{loopCtx: &LoopContext{Lang: "en"}}}
	if got := cb.codingResponseLanguage(); got != "en" {
		t.Fatalf("codingResponseLanguage() = %q, want en", got)
	}
	h := &IMMessageHandler{app: &App{testHomeDir: t.TempDir(), CurrentLanguage: "zh-Hans"}}
	cbApp := &codingSubAgentCallbacks{subagent: &CodingSubAgent{handler: h}}
	if got := cbApp.codingResponseLanguage(); got != "zh-Hans" {
		t.Fatalf("codingResponseLanguage() app fallback = %q, want zh-Hans", got)
	}
	sealed := cb.sealCodingSystemPrompt("base coding prompt")
	if !strings.Contains(sealed, "Interface language: English (en)") {
		t.Fatalf("coding prompt missing reply-language contract: %s", sealed)
	}
	if again := cb.sealCodingSystemPrompt(sealed); strings.Count(again, "Interface language: English (en)") != 1 {
		t.Fatalf("coding seal duplicated the reply-language contract: %s", again)
	}
	if !cb.cachedSystemPromptFresh() {
		t.Fatal("cached coding prompt should be fresh while the language is unchanged")
	}
	cb.subagent.loopCtx.Lang = "zh-Hans"
	if cb.cachedSystemPromptFresh() {
		t.Fatal("cached coding prompt must be invalidated after a reply-language change")
	}
	remote := &remoteCodingCallbacks{agent: &RemoteCodingSubAgent{loopCtx: &LoopContext{Lang: "en"}}}
	if got := remote.remoteResponseLanguage(); got != "en" {
		t.Fatalf("remoteResponseLanguage() = %q, want en", got)
	}
}

func TestCodingUnderstandingAndLoopPromptsCarryInterfaceLanguage(t *testing.T) {
	h := &IMMessageHandler{app: &App{CurrentLanguage: "en"}}
	opening := h.codingUnderstandingSystemPrompt(codingOpeningTaskUnderstandingSystemPrompt)
	if !strings.Contains(opening, "Interface language: English (en)") ||
		!strings.Contains(opening, "Never answer in Chinese unless the user writes in Chinese") {
		t.Fatalf("coding opening analysis prompt missing reply-language contract:\n%s", opening)
	}
	cb := &loopCycleCallbacks{parent: &guiLoopCommandCallbacks{handler: h}}
	loopPrompt := cb.BuildSystemPrompt("", false)
	if !strings.Contains(loopPrompt, "Interface language: English (en)") {
		t.Fatalf("coding loop prompt missing reply-language contract:\n%s", loopPrompt)
	}
}

func TestChatTaskDispatchGuidanceDefersToPromptReplyLanguage(t *testing.T) {
	h := &IMMessageHandler{app: &App{testHomeDir: t.TempDir(), CurrentLanguage: "en"}}
	guidance := h.chatTaskDispatchGuidance(desktopUserID)
	if strings.Contains(guidance, "Match the user's language") {
		t.Fatalf("chat guidance still asks the model to guess the reply language:\n%s", guidance)
	}
	if !strings.Contains(guidance, "reply language fixed by the system prompt") {
		t.Fatalf("chat guidance lost the reply-language anchor:\n%s", guidance)
	}
}
