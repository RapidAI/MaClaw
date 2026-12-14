package desktopbot

import (
	"strings"
	"testing"
)

// A bare word names no target, so it cannot start a task. These are the
// words that were read as work on hub3 (2026-12-12).
func TestDetectBareConfirmationKnowsItsCategory(t *testing.T) {
	for _, text := range []string{"确认", "确认。", "好的", "可以", "行", "嗯", "ok", "OK", "yes"} {
		category, ok := DetectBareConfirmation(text)
		if !ok {
			t.Fatalf("%q was not read as a bare confirmation", text)
		}
		if category != BareConfirmationAgree {
			t.Fatalf("%q category = %q, want %q", text, category, BareConfirmationAgree)
		}
	}
	for _, text := range []string{"继续", "继续吧", "接着", "continue", "go on"} {
		category, ok := DetectBareConfirmation(text)
		if !ok {
			t.Fatalf("%q was not read as a bare confirmation", text)
		}
		if category != BareConfirmationContinue {
			t.Fatalf("%q category = %q, want %q", text, category, BareConfirmationContinue)
		}
	}
}

// A line with an order in it is an order. It must never be read as a bare
// word, or the work in it would be lost.
func TestDetectBareConfirmationLeavesAnOrderAlone(t *testing.T) {
	for _, text := range []string{"确认，开始吧", "继续做导出订单", "好的，去装一下", "确认用这个方案", "没问题就按这个来"} {
		if _, ok := DetectBareConfirmation(text); ok {
			t.Fatalf("%q was read as a bare confirmation", text)
		}
	}
	if _, ok := DetectBareConfirmation(""); ok {
		t.Fatal("an empty message was read as a bare confirmation")
	}
}

// The two categories get different lines: a request to go on needs the
// truth about what is running, an agreement does not.
func TestBareConfirmationReplyFitsTheCategory(t *testing.T) {
	continueLine := BareConfirmationReply("继续")
	if continueLine == "" {
		t.Fatal("a bare 继续 got no line")
	}
	if !strings.Contains(continueLine, "没有正在进行的任务") {
		t.Fatalf("the 继续 line does not say what is running: %q", continueLine)
	}
	agreeLine := BareConfirmationReply("确认")
	if agreeLine == "" {
		t.Fatal("a bare 确认 got no line")
	}
	if agreeLine == continueLine {
		t.Fatalf("both categories got the same line: %q", agreeLine)
	}
	if strings.Contains(agreeLine, "这就开始做") || strings.Contains(agreeLine, "收到") {
		t.Fatalf("the line reads like a task receipt: %q", agreeLine)
	}
	if BareConfirmationReply("帮我导出订单") != "" {
		t.Fatal("an order got a bare-confirmation line")
	}
}
