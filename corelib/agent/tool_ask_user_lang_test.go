package agent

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

	multi := &AskUserRequest{Question: "Pick tags", InputType: "multi_choice", Options: []string{"a", "b"}}
	if got := FormatAskUserForDisplayLang(multi, "en"); !strings.Contains(got, "separated by semicolons") {
		t.Fatalf("English multi_choice hint missing: %s", got)
	}
	if got := FormatAskUserForDisplay(multi); !strings.Contains(got, "中文分号") {
		t.Fatalf("default multi_choice hint must stay Chinese: %s", got)
	}

	handoff := &AskUserRequest{Question: "Log in on the desktop", Takeover: true}
	if got := FormatAskUserForDisplayLang(handoff, "en"); !strings.Contains(got, "Finish this on the computer") {
		t.Fatalf("English takeover hint missing: %s", got)
	}
	if got := FormatAskUserForDisplay(handoff); !strings.Contains(got, "接管") {
		t.Fatalf("default takeover hint must stay Chinese: %s", got)
	}
}

func TestOptionalNoticeAndRecordAudioFollowInterfaceLanguage(t *testing.T) {
	opt := &AskUserRequest{Question: "Organizing the folder.", Requirement: "optional"}
	zh := FormatAskUserOptionalNotice(opt)
	if !strings.Contains(zh, "我先按这个方向继续处理") {
		t.Fatalf("default optional notice must stay Chinese: %s", zh)
	}
	en := FormatAskUserOptionalNoticeLang(opt, "en")
	if !strings.Contains(en, "I'll keep going in this direction") {
		t.Fatalf("English optional notice missing: %s", en)
	}
	if strings.Contains(en, "继续处理") {
		t.Fatalf("English optional notice leaked Chinese: %s", en)
	}
	if got := AskUserOptionalToolNoteLang(opt, "en"); !strings.Contains(got, "Notice sent to the user") {
		t.Fatalf("English tool note missing: %s", got)
	}

	rec := &RecordAudioRequest{Title: "Meeting"}
	recZh := FormatRecordAudioForDisplay(rec)
	if !strings.Contains(recZh, "录音中") || !strings.Contains(recZh, "暂停/停止") {
		t.Fatalf("default record-audio status must stay Chinese: %s", recZh)
	}
	recEn := FormatRecordAudioForDisplayLang(rec, "en")
	if !strings.Contains(recEn, "Recording") || !strings.Contains(recEn, "pause/stop") {
		t.Fatalf("English record-audio status missing: %s", recEn)
	}
	if strings.Contains(recEn, "录音中") {
		t.Fatalf("English record-audio status leaked Chinese: %s", recEn)
	}
	recNilEn := FormatRecordAudioForDisplayLang(nil, "en")
	if !strings.Contains(recNilEn, "Recording…") {
		t.Fatalf("English nil record-audio status missing: %s", recNilEn)
	}
}
