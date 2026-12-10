package desktopbot

import (
	"strings"
	"testing"
)

// The drift stop has two causes and the receipt must not claim the task
// succeeded for either of them (Bot 1, 2026-12-10).
func TestFailReceiptWhyDoesNotClaimTheTaskSucceeded(t *testing.T) {
	got := FailReceiptWhy("相同参数之前执行过，结果没有变化，停止重复。要改结果，请换参数。")
	if strings.Contains(got, "已经成功过了") {
		t.Fatalf("the receipt claimed a success that never happened: %q", got)
	}
	if !strings.Contains(got, "重复") {
		t.Fatalf("the repeat is not named: %q", got)
	}
}

// A skipped call means an earlier attempt landed and this one did not run.
// The receipt says that, not "the same thing succeeded just now".
func TestFailReceiptWhyNamesASkippedRepeat(t *testing.T) {
	got := FailReceiptWhy("相同参数之前已经执行过，这次没有再执行，停止重复。结果仍然有效；要改结果，请换参数。")
	if strings.Contains(got, "已经成功过了") {
		t.Fatalf("a skipped repeat was reported as a fresh success: %q", got)
	}
	if !strings.Contains(got, "没有再执行") {
		t.Fatalf("the skip is not named: %q", got)
	}
}

// A repeat that really did succeed keeps its old receipt.
func TestFailReceiptWhyKeepsTheSucceededRepeatWording(t *testing.T) {
	got := FailReceiptWhy("相同参数已经执行成功，停止重复。要改结果，请换参数。")
	if !strings.Contains(got, "已经成功过了") {
		t.Fatalf("a real success lost its wording: %q", got)
	}
}
