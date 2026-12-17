package guiapp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/hopjit"
	"github.com/RapidAI/CodeClaw/corelib/hopspec"
)

func TestHopJITModelCallsFollowInterfaceReplyLanguage(t *testing.T) {
	var systems []string
	caller := &guiHopJITCaller{
		lang: "en",
		invoke: func(_ context.Context, messages []interface{}, _ bool) (string, error) {
			if len(messages) == 0 {
				t.Fatal("empty messages")
			}
			msg, _ := messages[0].(map[string]interface{})
			system, _ := msg["content"].(string)
			systems = append(systems, system)
			return `{"report":"done"}`, nil
		},
	}
	if _, err := caller.ExecuteStep(context.Background(), hopjit.StepReady{
		StepType:     hopspec.StepReason,
		Summary:      "整理笔记",
		OutputSchema: []hopspec.VariableDecl{{Name: "report", Type: "text"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := caller.compileText(context.Background(), []interface{}{
		map[string]interface{}{"role": "system", "content": "把用户任务编译成 HopSpec v3 Markdown。"},
		map[string]interface{}{"role": "user", "content": "整理笔记"},
	}); err != nil {
		t.Fatal(err)
	}
	if len(systems) != 2 {
		t.Fatalf("systems=%d", len(systems))
	}
	for _, system := range systems {
		if !strings.Contains(system, "## Reply language (highest priority)") ||
			!strings.Contains(system, "Interface language: English (en)") {
			t.Fatalf("system missing English reply-language contract: %s", system)
		}
	}
	if !strings.Contains(systems[0], "只返回 JSON 对象") || !strings.Contains(systems[1], "HopSpec v3 Markdown") {
		t.Fatalf("original prompt content lost: %v", systems)
	}
}

func TestHopJITReplyLanguageRuleIsSplicedAndIdempotent(t *testing.T) {
	caller := &guiHopJITCaller{lang: "zh-Hans"}
	once := caller.messagesWithReplyLanguage([]interface{}{
		map[string]interface{}{"role": "user", "content": "你好"},
	})
	if len(once) != 2 {
		t.Fatalf("messages=%d", len(once))
	}
	system, _ := once[0].(map[string]interface{})["content"].(string)
	if !strings.Contains(system, "## 回复语言（最高优先级）") {
		t.Fatalf("system=%s", system)
	}
	twice := caller.messagesWithReplyLanguage(once)
	if len(twice) != 2 {
		t.Fatalf("duplicate system message: %v", twice)
	}
	again, _ := twice[0].(map[string]interface{})["content"].(string)
	if strings.Count(again, "## 回复语言") != 1 {
		t.Fatalf("reply-language rule duplicated: %s", again)
	}
}

func TestHopJITActFreePromptsCarryInterfaceReplyLanguage(t *testing.T) {
	toolsSystem := (&hopJITActFreeCallbacks{task: "天气", lang: "en"}).BuildSystemPrompt("", false)
	if !strings.Contains(toolsSystem, "Interface language: English (en)") {
		t.Fatalf("tools system missing English rule: %s", toolsSystem)
	}
	now := time.Date(2026, 11, 7, 8, 56, 0, 0, time.FixedZone("CST", 8*3600))
	answerSystem := (&hopJITActFreeCallbacks{answerFromEvidence: true, task: "天气", now: now, lang: "en"}).BuildSystemPrompt("", false)
	if !strings.Contains(answerSystem, "Interface language: English (en)") || !strings.Contains(answerSystem, "提问时刻是 2026-11-07 08:56 星期六") {
		t.Fatalf("answer system=%s", answerSystem)
	}
	zhSystem := (&hopJITActFreeCallbacks{answerFromEvidence: true, lang: "zh-Hans"}).BuildSystemPrompt("", false)
	if !strings.Contains(zhSystem, "## 回复语言（最高优先级）") {
		t.Fatalf("zh system=%s", zhSystem)
	}
	var nilCallbacks *hopJITActFreeCallbacks
	if got := nilCallbacks.BuildSystemPrompt("", false); !strings.Contains(got, "## Reply language") {
		t.Fatalf("nil callbacks lost neutral rule: %s", got)
	}
}

func TestHopJITCallerReplyLanguageFollowsHandlerApp(t *testing.T) {
	caller := &guiHopJITCaller{handler: &IMMessageHandler{app: &App{CurrentLanguage: "en"}}}
	if got := caller.replyLanguage(); got != "en" {
		t.Fatalf("replyLanguage() = %q, want en", got)
	}
	explicit := &guiHopJITCaller{lang: "zh-Hant", handler: &IMMessageHandler{app: &App{CurrentLanguage: "en"}}}
	if got := explicit.replyLanguage(); got != "zh-Hant" {
		t.Fatalf("explicit replyLanguage() = %q, want zh-Hant", got)
	}
}
