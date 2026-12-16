package main

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// The receipt frame follows the operator's interface tag stamped on the run
// ("bot_lang"): an English interface reads English, a Traditional interface
// reads Traditional, and the empty or Simplified tag keeps today's Chinese
// wording verbatim. The reason clause keeps its source language here — the
// reason vocabulary itself is a separate pass.
func TestDesktopFailedRunReceiptFollowsTheRunLanguage(t *testing.T) {
	cases := []struct {
		lang    string
		want    string
		noHans  bool
	}{
		{"en", "I didn't finish this:", true},
		{"zh-Hant", "這件我沒做完：", false},
		{"zh-Hans", "这件我没做完：", false},
		{"", "这件我没做完：", false},
	}
	for _, c := range cases {
		run := &agentservice.Run{
			ID:       "run_receipt_" + c.lang,
			TenantID: "t", UserID: "u", InstanceID: "i",
			Status:   agentservice.RunStatusFailed,
			Metadata: map[string]string{"bot_lang": c.lang},
		}
		out := desktopFailedRunReceipt(run, "", nil, "", "key-lang-"+c.lang)
		if !strings.Contains(out, c.want) {
			t.Fatalf("receipt lang %q missing %q: %q", c.lang, c.want, out)
		}
		if c.noHans && hasHanExcept(out) {
			t.Fatalf("receipt lang %q still carries Chinese: %q", c.lang, out)
		}
		if strings.Contains(out, "剩下的部分还没做") && c.lang == "en" {
			t.Fatalf("receipt lang %q kept the Chinese closer: %q", c.lang, out)
		}
	}
}

// The status line frame follows the run language too: 「单号 run_x」 reads
// "Run run_x" in an English interface, 「單號」 in a Traditional one.
func TestDesktopRunStatusLineFollowsTheRunLanguage(t *testing.T) {
	cases := []struct {
		lang string
		want string
	}{
		{"en", "Run run_ln1"},
		{"zh-Hant", "單號 run_ln1"},
		{"zh-Hans", "单号 run_ln1"},
		{"", "单号 run_ln1"},
	}
	for _, c := range cases {
		if got := desktopRunStatusLine("run_ln1", c.lang); !strings.HasPrefix(got, c.want) {
			t.Fatalf("status lang %q = %q, want prefix %q", c.lang, got, c.want)
		}
	}
}

func TestDesktopWatchdogWhyTextMatrix(t *testing.T) {
	if got := desktopWatchdogWhyText("stalled", "en"); got != "no measurable progress for a long time" {
		t.Fatalf("en stalled = %q", got)
	}
	if got := desktopWatchdogWhyText("stalled", "zh-Hant"); got != "很久沒有可測的進展" {
		t.Fatalf("zh-Hant stalled = %q", got)
	}
	if got := desktopWatchdogWhyText("stalled", ""); got != "很久没有可测的进展" {
		t.Fatalf("empty stalled = %q", got)
	}
}

// hasHanExcept reports whether the text carries any Han character. The
// receipt's reason clause may still be Chinese this pass, so only the
// frame-localized paths assert with it.
func hasHanExcept(text string) bool {
	for _, r := range text {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}
