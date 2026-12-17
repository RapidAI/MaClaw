package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/meetingminutes"
)

func TestMeetingMinutesPromptsFollowInterfaceLanguage(t *testing.T) {
	for name, base := range map[string]string{
		"map":        meetingminutes.MapSystemPrompt,
		"reduce":     meetingminutes.ReduceSystemPrompt,
		"singlepass": meetingminutes.SinglePassSystemPrompt,
	} {
		if strings.Contains(base, "中文") {
			t.Fatalf("%s prompt hardcodes Chinese: %s", name, base)
		}
		got := meetingMinutesSystemPrompt(base, "en")
		if !strings.Contains(got, "## Reply language (highest priority)") ||
			!strings.Contains(got, "Interface language: English (en)") {
			t.Fatalf("%s prompt missing English reply-language contract: %s", name, got)
		}
		if strings.Count(got, "## Reply language") != 1 {
			t.Fatalf("%s prompt duplicated the reply-language contract: %s", name, got)
		}
	}
	en := &App{CurrentLanguage: "en"}
	if got := meetingMinutesReplyLanguage(en); got != "en" {
		t.Fatalf("meetingMinutesReplyLanguage() = %q, want en", got)
	}
	if got := meetingMinutesReplyLanguage(nil); got != "" {
		t.Fatalf("nil app language = %q, want empty", got)
	}
	zh := meetingMinutesSystemPrompt(meetingminutes.SinglePassSystemPrompt, "zh-Hans")
	if !strings.Contains(zh, "## 回复语言（最高优先级）") {
		t.Fatalf("zh-Hans prompt missing Chinese reply-language contract: %s", zh)
	}
}
