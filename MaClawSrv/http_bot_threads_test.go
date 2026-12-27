package main

import (
	"errors"
	"net/http"
	"testing"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestClipIntakeLogPreviewUTF8Safe(t *testing.T) {
	raw := "第一行中文内容\n第二行中文内容\t第三行中文内容"
	got := clipIntakeLogPreview(raw, 10)
	if !utf8.ValidString(got) {
		t.Fatalf("clipIntakeLogPreview produced invalid UTF-8: %q", got)
	}
	if got != "第一行中文内容 第二…" {
		t.Fatalf("clipIntakeLogPreview = %q, want %q", got, "第一行中文内容 第二…")
	}
	if short := clipIntakeLogPreview("短文本", 10); short != "短文本" {
		t.Fatalf("short clipIntakeLogPreview = %q, want %q", short, "短文本")
	}
}

func TestIsEmptySimpleResponseError(t *testing.T) {
	if !isEmptySimpleResponseError(errors.New("no response from model")) {
		t.Fatal("expected 'no response from model' to match")
	}
	if !isEmptySimpleResponseError(errors.New("no text response from model")) {
		t.Fatal("expected 'no text response from model' to match")
	}
	if isEmptySimpleResponseError(errors.New("context deadline exceeded")) {
		t.Fatal("timeout must not match empty simple response")
	}
	if isEmptySimpleResponseError(nil) {
		t.Fatal("nil error must not match")
	}
}

func TestIsResponseFormatRejectionIncludesToolChoice(t *testing.T) {
	if !isResponseFormatRejection(&llm.HTTPStatusError{StatusCode: http.StatusBadRequest}) {
		t.Fatal("HTTP 400 must match")
	}
	if !isResponseFormatRejection(errors.New("Thinking may not be enabled when tool_choice forces tool use")) {
		t.Fatal("tool_choice error must match")
	}
}
