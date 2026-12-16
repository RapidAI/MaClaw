package agent

import (
	"strings"
	"testing"
)

func TestToolAskUserParsesRequirement(t *testing.T) {
	raw := ToolAskUser(map[string]interface{}{
		"question":    "我先按这个方向继续处理。",
		"input_type":  "text",
		"requirement": "optional",
	})
	parsed, ok := ParseAskUserResult(raw)
	if !ok {
		t.Fatalf("marker did not parse: %q", raw)
	}
	if parsed.Requirement != AskUserRequirementOptional {
		t.Fatalf("requirement = %q, want optional", parsed.Requirement)
	}
	if !parsed.IsOptionalNotice() {
		t.Fatal("a safe optional ask must be an optional notice")
	}
}

func TestAskUserOptionalSafetyGate(t *testing.T) {
	safe := &AskUserRequest{Question: "我先按默认路径继续处理。", InputType: "text", Requirement: AskUserRequirementOptional}
	if !safe.IsOptionalNotice() {
		t.Fatal("safe optional ask rejected")
	}
	cases := []struct {
		name string
		req  *AskUserRequest
	}{
		{name: "payment", req: &AskUserRequest{Question: "现在支付吗？", Options: []string{"支付", "取消"}, InputType: "choice", Requirement: "optional"}},
		{name: "delete", req: &AskUserRequest{Question: "要删除这个目录吗？", Options: []string{"删除", "保留"}, InputType: "choice", Requirement: "optional"}},
		{name: "publish", req: &AskUserRequest{Question: "现在发布吗？", Options: []string{"发布", "先存草稿"}, InputType: "choice", Requirement: "optional"}},
		{name: "secret input", req: &AskUserRequest{Question: "请输入站点密码", InputType: "secret", SecretName: "SITE_PASSWORD", Requirement: "optional"}},
		{name: "multi choice", req: &AskUserRequest{Question: "用哪几个？", Options: []string{"A", "B"}, InputType: "multi_choice", Requirement: "optional"}},
		{name: "takeover", req: &AskUserRequest{Question: "请点接管继续", InputType: "text", Takeover: true, Requirement: "optional"}},
		{name: "handoff", req: &AskUserRequest{Question: "完成后告诉我", InputType: "text", HandoffAnswers: true, Requirement: "optional"}},
		{name: "secret name", req: &AskUserRequest{Question: "填一下", InputType: "text", SecretName: "TOKEN", Requirement: "optional"}},
	}
	for _, tc := range cases {
		if tc.req.IsOptionalNotice() {
			t.Errorf("%s: unsafe ask was accepted as an optional notice", tc.name)
		}
	}
	required := &AskUserRequest{Question: "我先按默认路径继续处理。", InputType: "text", Requirement: "required"}
	if required.IsOptionalNotice() {
		t.Fatal("a required ask is not an optional notice")
	}
	var nilReq *AskUserRequest
	if nilReq.IsOptionalNotice() {
		t.Fatal("nil ask is not an optional notice")
	}
}

func TestFormatAskUserOptionalNotice(t *testing.T) {
	withDefault := FormatAskUserOptionalNotice(&AskUserRequest{Question: "用哪个？", Options: []string{"继续用 InferX", "先观察"}, DefaultOption: "继续用 InferX", Requirement: "optional"})
	if !strings.Contains(withDefault, "我先按「继续用 InferX」继续了") {
		t.Fatalf("notice = %q", withDefault)
	}
	plain := FormatAskUserOptionalNotice(&AskUserRequest{Question: "我先整理一下目录结构。", Requirement: "optional"})
	if !strings.Contains(plain, "我先整理一下目录结构。") || !strings.Contains(plain, "我先按这个方向继续处理") {
		t.Fatalf("plain notice = %q", plain)
	}
	if FormatAskUserOptionalNotice(nil) != "" {
		t.Fatal("nil notice must be empty")
	}
	note := AskUserOptionalToolNote(&AskUserRequest{Question: "我先整理一下。", Requirement: "optional"})
	if !strings.Contains(note, "无需等待回复") || !strings.Contains(note, "继续完成任务") {
		t.Fatalf("tool note = %q", note)
	}
}

func TestToolAskUserConfirmDefaultSurvivesAutoOptions(t *testing.T) {
	raw := ToolAskUser(map[string]interface{}{
		"question":       "继续吗？",
		"input_type":     "confirm",
		"default_option": "确认",
	})
	parsed, ok := ParseAskUserResult(raw)
	if !ok {
		t.Fatalf("marker did not parse: %q", raw)
	}
	if len(parsed.Options) != 2 || parsed.Options[0] != "确认" || parsed.Options[1] != "取消" {
		t.Fatalf("confirm options = %#v, want the automatic 确认/取消 pair", parsed.Options)
	}
	if parsed.DefaultOption != "确认" {
		t.Fatalf("default_option = %q, want 确认 to match the automatic confirm options", parsed.DefaultOption)
	}
	missing := ToolAskUser(map[string]interface{}{
		"question":       "继续吗？",
		"input_type":     "confirm",
		"default_option": "好的",
	})
	parsedMissing, ok := ParseAskUserResult(missing)
	if !ok {
		t.Fatalf("marker did not parse: %q", missing)
	}
	if parsedMissing.DefaultOption != "" {
		t.Fatalf("default_option = %q, want a value not among the choices to be dropped", parsedMissing.DefaultOption)
	}
}
