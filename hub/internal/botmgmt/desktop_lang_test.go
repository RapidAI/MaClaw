package botmgmt

import (
	"strings"
	"testing"
)

// The canned fallback replies follow the operator's interface tag first and
// the message script second: an English interface with a Chinese 继续 in
// the composer reads English, a Traditional interface reads Traditional,
// and no tag keeps today's script-detected wording.
func TestDesktopCannedRepliesFollowTheInterfaceTag(t *testing.T) {
	cases := []struct {
		lang    string
		content string
		want    string
	}{
		{"en", "继续", "Got it, continuing."},
		{"zh-Hant", "继续", "好的，繼續處理。"},
		{"zh-Hans", "继续", "好的，继续处理。"},
		{"", "继续", "好的，继续处理。"},
		{"", "go ahead", "Got it, continuing."},
	}
	for _, c := range cases {
		if got := desktopContinuedReply(c.lang, c.content); got != c.want {
			t.Fatalf("desktopContinuedReply(%q, %q) = %q, want %q", c.lang, c.content, got, c.want)
		}
	}
	if got := desktopSupplementReply("en", "顺便把昨天的数据也加上"); !strings.Contains(got, "updated") || strings.Contains(got, "更新") {
		t.Fatalf("en tag with Chinese content kept Chinese: %q", got)
	}
	if got := desktopStoppedReply("zh-TW", "停下"); got != desktopStoppedAckHant {
		t.Fatalf("zh-Hant stop = %q, want %q", got, desktopStoppedAckHant)
	}
	if got := desktopNothingRunningReply("en", "继续"); strings.Contains(got, "Nothing is running right now.") {
		t.Fatalf("en nothing-running kept the retired hub wording: %q", got)
	}
}

// The queued ack names the person's command in the interface language.
func TestDesktopQueuedAckFollowsTheInterfaceTag(t *testing.T) {
	if got := desktopQueuedAck("en", "查一下北京天气"); !strings.Contains(got, "查一下北京天气") || strings.Contains(got, "收到") {
		t.Fatalf("en queued ack = %q", got)
	}
	if got := desktopQueuedAck("zh-Hant", "查一下北京天气"); !strings.Contains(got, "先排著") {
		t.Fatalf("zh-Hant queued ack = %q", got)
	}
	if got := desktopQueuedAck("", "北京天气，生成pdf"); got != "收到「北京天气，生成pdf」，先排着，忙完就接着做。" {
		t.Fatalf("empty-tag queued ack = %q", got)
	}
}

// The interface tag rides through to the srv intake call: the explicit tag
// wins over the script hint (which caps at zh-Hans and never sends en).
func TestDesktopIntakeLangPrefersTheInterfaceTag(t *testing.T) {
	in := desktopSteerRequest{Content: "继续", Lang: "en"}
	if got := desktopIntakeLang(in); got != "en" {
		t.Fatalf("explicit tag = %q, want en", got)
	}
	in.Lang = ""
	if got := desktopIntakeLang(in); got != "zh-Hans" {
		t.Fatalf("script fallback = %q, want zh-Hans", got)
	}
}
