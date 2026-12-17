package guiapp

import (
	"strings"
	"testing"
)

func TestFormatAskUserForDisplayLangHintsFollowInterfaceLanguage(t *testing.T) {
	req := &AskUserRequest{Question: "Deploy now?", InputType: "confirm"}
	zh := FormatAskUserForDisplay(req)
	if !strings.Contains(zh, "请输入：确认 或 取消") {
		t.Fatalf("default (empty lang) must keep the Chinese hint: %s", zh)
	}
	en := FormatAskUserForDisplayLang(req, "en")
	if !strings.Contains(en, "Type: confirm or cancel") {
		t.Fatalf("English interface must get the English hint: %s", en)
	}
	if strings.Contains(en, "请输入") {
		t.Fatalf("English hint leaked Chinese: %s", en)
	}
	tw := FormatAskUserForDisplayLang(req, "zh-Hant")
	if !strings.Contains(tw, "請輸入：確認 或 取消") {
		t.Fatalf("Traditional Chinese interface must get the hant hint: %s", tw)
	}

	choice := &AskUserRequest{Question: "Pick one", InputType: "choice", Options: []string{"a", "b"}}
	if got := FormatAskUserForDisplayLang(choice, "en"); !strings.Contains(got, "Type the option number or its text") {
		t.Fatalf("English choice hint missing: %s", got)
	}

	plain := &AskUserRequest{Question: "Tell me more", InputType: "text"}
	if got := FormatAskUserForDisplayLang(plain, "en"); !strings.Contains(got, "Type your reply directly") {
		t.Fatalf("English text hint missing: %s", got)
	}
	if got := FormatAskUserForDisplay(plain); !strings.Contains(got, "请直接输入您的回复") {
		t.Fatalf("default text hint must stay Chinese: %s", got)
	}
}
