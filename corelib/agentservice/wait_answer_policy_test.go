package agentservice

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeAnswerRequirementAllowsOnlySafeExplicitDefaults(t *testing.T) {
	options := []string{"继续用 InferX", "先观察"}
	req, def, after := NormalizeAnswerRequirement("choice", "这次用哪个路径？", options, "继续用 InferX", false, false, "", 0)
	if req != AnswerRequirementDefaultable || def != "继续用 InferX" || after != commitmentDefaultAnswerAfter {
		t.Fatalf("safe default = (%q,%q,%v), want defaultable with the named option", req, def, after)
	}

	cases := []struct {
		name       string
		inputType  string
		question   string
		options    []string
		def        string
		takeover   bool
		handoff    bool
		secretName string
	}{
		{name: "no default", inputType: "choice", question: "用哪个？", options: options, def: ""},
		{name: "no options", inputType: "text", question: "继续吗？", options: nil, def: "继续"},
		{name: "default not offered", inputType: "choice", question: "用哪个？", options: options, def: "换成本地路径"},
		{name: "secret ask", inputType: "choice", question: "用哪个？", options: options, def: "先观察", secretName: "SITE_PASSWORD"},
		{name: "takeover ask", inputType: "choice", question: "用哪个？", options: options, def: "先观察", takeover: true},
		{name: "handoff ask", inputType: "choice", question: "用哪个？", options: options, def: "先观察", handoff: true},
		{name: "multi choice", inputType: "multi_choice", question: "用哪几个？", options: options, def: "先观察"},
		{name: "secret input", inputType: "secret", question: "用哪个？", options: options, def: "先观察"},
		{name: "payment words", inputType: "choice", question: "现在支付还是先看看？", options: []string{"现在支付", "先看看"}, def: "先看看"},
		{name: "publish words", inputType: "choice", question: "现在发布，还是先存草稿？", options: []string{"现在发布", "先存草稿"}, def: "先存草稿"},
		{name: "delete words", inputType: "choice", question: "要删除这个目录吗？", options: []string{"删除", "保留"}, def: "保留"},
		{name: "login words", inputType: "choice", question: "现在登录吗？", options: []string{"登录", "稍后"}, def: "稍后"},
	}
	for _, tc := range cases {
		req, def, _ := NormalizeAnswerRequirement(tc.inputType, tc.question, tc.options, tc.def, tc.takeover, tc.handoff, tc.secretName, 0)
		if req != AnswerRequirementRequired || def != "" {
			t.Errorf("%s: got (%q,%q), want required with no default", tc.name, req, def)
		}
	}

	_, _, short := NormalizeAnswerRequirement("choice", "用哪个？", options, "先观察", false, false, "", 10)
	if short != commitmentDefaultAnswerMinAfter {
		t.Fatalf("short window = %v, want the 1m floor", short)
	}
	_, _, long := NormalizeAnswerRequirement("choice", "用哪个？", options, "先观察", false, false, "", 48*3600)
	if long != commitmentDefaultAnswerMaxAfter {
		t.Fatalf("long window = %v, want the 24h ceiling", long)
	}
	_, _, custom := NormalizeAnswerRequirement("choice", "用哪个？", options, "先观察", false, false, "", 180)
	if custom != 3*time.Minute {
		t.Fatalf("custom window = %v, want 3m", custom)
	}
}

func TestAnswerRequirementOrDefaultFoldsUnknownToRequired(t *testing.T) {
	if got := AnswerRequirementOrDefault(""); got != AnswerRequirementRequired {
		t.Fatalf("empty = %q", got)
	}
	if got := AnswerRequirementOrDefault("DEFAULTABLE"); got != AnswerRequirementDefaultable {
		t.Fatalf("defaultable = %q", got)
	}
	if got := AnswerRequirementOrDefault("optional"); got != AnswerRequirementOptional {
		t.Fatalf("optional = %q", got)
	}
	if got := AnswerRequirementOrDefault("weird"); got != AnswerRequirementRequired {
		t.Fatalf("unknown = %q", got)
	}
}

func TestMatchWaitOption(t *testing.T) {
	options := []string{"继续用 InferX", "换成本地路径", "先观察"}
	cases := map[string]string{
		"继续用 InferX": "继续用 InferX",
		" A ":        "继续用 InferX",
		"b":          "换成本地路径",
		"2":          "换成本地路径",
		"3":          "先观察",
		"9":          "",
		"随便吧":        "",
		"":           "",
	}
	for input, want := range cases {
		if got := matchWaitOption(input, options); got != want {
			t.Errorf("matchWaitOption(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestWaitResumeKeywordDoesNotSwallowNewOrders(t *testing.T) {
	resume := []string{"用完了", "桌面用完了，你继续吧", "交还桌面", "机器开了", "再试一次", "继续", "继续吧", "可以继续了", "done", "I'm done!", "resume"}
	for _, text := range resume {
		if !waitResumeKeyword(text) {
			t.Errorf("waitResumeKeyword(%q) = false, want true", text)
		}
	}
	notResume := []string{"继续帮我写一篇周报", "继续写周报", "continue writing the report", "abandoned", "这个任务继续优化一下性能", "继续帮我分析这批数据里的异常"}
	for _, text := range notResume {
		if waitResumeKeyword(text) {
			t.Errorf("waitResumeKeyword(%q) = true, want false: a new order must not resume a recheck wait", text)
		}
	}
}

func TestNormalizeAnswerRequirementForOptionalSafety(t *testing.T) {
	options := []string{"继续用 InferX", "先观察"}
	req, def, _ := NormalizeAnswerRequirementFor("choice", "这次用哪个路径？", options, AnswerRequirementOptional, "", false, false, "", 0)
	if req != AnswerRequirementOptional || def != "" {
		t.Fatalf("safe optional = (%q,%q), want optional with no default", req, def)
	}
	if req, def, _ := NormalizeAnswerRequirementFor("choice", "这次用哪个路径？", options, AnswerRequirementRequired, "继续用 InferX", false, false, "", 0); req != AnswerRequirementRequired || def != "" {
		t.Fatalf("required with default = (%q,%q), want required with no default", req, def)
	}
	unsafe := []struct {
		name       string
		inputType  string
		question   string
		options    []string
		takeover   bool
		handoff    bool
		secretName string
	}{
		{name: "payment", inputType: "choice", question: "现在支付吗？", options: []string{"支付", "先看看"}},
		{name: "publish", inputType: "choice", question: "现在发布，还是先存草稿？", options: []string{"发布", "先存草稿"}},
		{name: "delete", inputType: "choice", question: "要删除这个目录吗？", options: []string{"删除", "保留"}},
		{name: "multi choice", inputType: "multi_choice", question: "用哪几个？", options: []string{"A", "B"}},
		{name: "secret input", inputType: "secret", question: "请输入站点密码", secretName: "SITE_PASSWORD"},
		{name: "takeover", inputType: "text", question: "这一步请在电脑上完成", takeover: true},
		{name: "handoff", inputType: "text", question: "完成后点这里", handoff: true},
	}
	for _, tc := range unsafe {
		req, def, _ := NormalizeAnswerRequirementFor(tc.inputType, tc.question, tc.options, AnswerRequirementOptional, "", tc.takeover, tc.handoff, tc.secretName, 0)
		if req != AnswerRequirementRequired || def != "" {
			t.Errorf("%s: optional normalized to (%q,%q), want required with no default", tc.name, req, def)
		}
	}
}

func TestAnswerDefaultVisibleNote(t *testing.T) {
	note := AnswerDefaultVisibleNote("继续用 InferX", 10*time.Minute)
	if !strings.Contains(note, "按默认「继续用 InferX」") || !strings.Contains(note, "10 分钟") {
		t.Fatalf("note = %q", note)
	}
	if AnswerDefaultVisibleNote("", 10*time.Minute) != "" {
		t.Fatal("empty default must have no note")
	}
	if !strings.Contains(note, "约 10 分钟后") || strings.Contains(note, "分钟 后") {
		t.Fatalf("note has a stray space before 后: %q", note)
	}
	if long := AnswerDefaultVisibleNote("先观察", 90*time.Minute); !strings.Contains(long, "1 小时 30 分钟后") || strings.Contains(long, "分钟 后") {
		t.Fatalf("long note = %q", long)
	}
}

func TestFormatApproxWaitHasNoTrailingSpace(t *testing.T) {
	cases := map[time.Duration]string{
		10 * time.Minute: "10 分钟",
		2 * time.Hour:    "2 小时",
		90 * time.Minute: "1 小时 30 分钟",
		30 * time.Second: "1 分钟",
	}
	for d, want := range cases {
		if got := formatApproxWait(d); got != want {
			t.Errorf("formatApproxWait(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestMatchWaitOptionMarkersAndConfirmPolarity(t *testing.T) {
	options := []string{"继续用 InferX", "换成本地路径", "先观察"}
	cases := map[string]string{
		"第一个":   "继续用 InferX",
		"A)":    "继续用 InferX",
		"(2)":   "换成本地路径",
		"（3）":   "先观察",
		"选B":    "换成本地路径",
		"选项2":   "换成本地路径",
		"first": "继续用 InferX",
		"第2个":   "换成本地路径",
	}
	for input, want := range cases {
		if got := matchWaitOption(input, options); got != want {
			t.Errorf("matchWaitOption(%q) = %q, want %q", input, got, want)
		}
	}
	confirmOptions := []string{"确认", "取消"}
	for input, want := range map[string]string{"好的": "确认", "ok": "确认", "不要": "取消", "算了": "取消"} {
		if got := matchWaitConfirmOption(input, confirmOptions); got != want {
			t.Errorf("matchWaitConfirmOption(%q) = %q, want %q", input, got, want)
		}
	}
	if got := matchWaitConfirmOption("好的", []string{"继续A", "继续B"}); got != "" {
		t.Fatalf("ambiguous confirm mapped to %q, want empty", got)
	}
}
