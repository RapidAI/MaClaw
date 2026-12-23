package agentservice

import (
	"strings"
	"testing"
)

func TestWaitOptionPolarityDoesNotMisclassifyNegativeSubstrings(t *testing.T) {
	cases := []struct {
		option string
		want   string
	}{
		// Positive options containing "不" or "no" in qualifiers/words must NOT be classified as "no".
		{option: "继续执行（不覆盖旧文件）", want: "yes"},
		{option: "确认保存（不发送通知）", want: "yes"},
		{option: "Notebook 模式", want: ""},
		{option: "Token 刷新", want: ""},
		{option: "确认", want: "yes"},
		{option: "继续执行", want: "yes"},
		{option: "Confirm and proceed", want: "yes"},
		{option: "Yes, continue", want: "yes"},
		// Unambiguous negative options.
		{option: "拒绝", want: "no"},
		{option: "不同意", want: "no"},
		{option: "不允许访问", want: "no"},
		{option: "取消任务", want: "no"},
		{option: "不要继续", want: "no"},
		{option: "暂不执行", want: "no"},
		{option: "否", want: "no"},
		{option: "Cancel", want: "no"},
		{option: "No, stop here", want: "no"},
		// Ambiguous / neutral options must stay empty so the system asks instead of guessing.
		{option: "不再询问，直接执行", want: ""},
		{option: "方案 A", want: ""},
	}
	for _, tc := range cases {
		if got := waitOptionPolarity(tc.option); got != tc.want {
			t.Errorf("waitOptionPolarity(%q) = %q, want %q", tc.option, got, tc.want)
		}
	}
}

func TestWaitClarifyOptionsSupportsMoreThanTwoAndDisambiguatesDuplicateTitles(t *testing.T) {
	sharedTitle := strings.Repeat("甲", 45)
	candidates := []Commitment{
		{ID: "cmt_000001", Title: sharedTitle + " 版本一"},
		{ID: "cmt_000002", Title: sharedTitle + " 版本二"},
		{ID: "cmt_000003", Title: "整理周报"},
		{ID: "cmt_000004", Title: "部署测试环境"},
	}
	opts := waitClarifyOptions("zh-CN", candidates, "好的")
	// 4 tasks + 1 "none of these" option = 5 options total.
	if len(opts) != 5 {
		t.Fatalf("len(waitClarifyOptions) = %d, want 5; opts=%v", len(opts), opts)
	}
	if !strings.Contains(opts[0], "[#000001]") || !strings.Contains(opts[1], "[#000002]") {
		t.Fatalf("duplicate truncated titles were not disambiguated with ID suffix: %v", opts[:2])
	}
	// Unique titles keep clean formatting without an ID suffix.
	if strings.Contains(opts[2], "[#") {
		t.Fatalf("unique title should not carry ID suffix: %q", opts[2])
	}
	rawTitle, answer, ok := parseWaitClarifyReply(opts[1])
	if !ok || answer != "好的" {
		t.Fatalf("parseWaitClarifyReply(%q) = (%q, %q, %v)", opts[1], rawTitle, answer, ok)
	}
	_, suffix := splitWaitClarifyTag(rawTitle)
	if suffix != "000002" {
		t.Fatalf("splitWaitClarifyTag(%q) suffix = %q, want 000002", rawTitle, suffix)
	}
	intake := waitReplyClarifyIntake("zh-CN", candidates, "好的")
	if !strings.Contains(intake.Ack, "[#000001]") || !strings.Contains(intake.Ack, "[#000002]") ||
		!strings.Contains(intake.Ack, "整理周报") || !strings.Contains(intake.Ack, "部署测试环境") {
		t.Fatalf("waitReplyClarifyIntake() Ack omitted candidates or disambiguation tags: %q", intake.Ack)
	}
}
