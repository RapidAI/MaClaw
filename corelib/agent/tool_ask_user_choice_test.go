package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestToolAskUserAllowMultipleBecomesMultiChoice(t *testing.T) {
	raw := ToolAskUser(map[string]interface{}{
		"question":       "InferX 怎么处理?",
		"options":        []interface{}{"继续用 InferX", "换成本地路径"},
		"allow_multiple": true,
	})
	if !strings.Contains(raw, "__ASK_USER__") {
		t.Fatalf("missing marker: %q", raw)
	}
	payload := strings.TrimPrefix(raw, "__ASK_USER__")
	var req AskUserRequest
	if err := json.Unmarshal([]byte(payload), &req); err != nil {
		t.Fatal(err)
	}
	if req.InputType != "multi_choice" {
		t.Fatalf("input_type=%q want multi_choice", req.InputType)
	}
	if !AskUserAllowsMultiple(&req) {
		t.Fatal("AskUserAllowsMultiple false")
	}
	shown := FormatAskUserForDisplay(&req)
	if !strings.Contains(shown, "A. 继续用 InferX") || !strings.Contains(shown, "B. 换成本地路径") {
		t.Fatalf("display missing letters: %q", shown)
	}
}

func TestToolAskUserOptionsDefaultToChoice(t *testing.T) {
	raw := ToolAskUser(map[string]interface{}{
		"question": "选哪条?",
		"options":  []interface{}{"路径 A", "路径 B"},
	})
	payload := strings.TrimPrefix(raw, "__ASK_USER__")
	var req AskUserRequest
	if err := json.Unmarshal([]byte(payload), &req); err != nil {
		t.Fatal(err)
	}
	if req.InputType != "choice" {
		t.Fatalf("input_type=%q want choice", req.InputType)
	}
}

// A handoff ask says its answer set is known: the person did the step on
// the computer, or the step is not theirs to do. The bit rides the stable
// marker, because the host that writes the marker (the desktop runtime) and
// the surface that renders the buttons are different processes.
func TestAskUserMarkerCarriesTheHandoffAnswersBit(t *testing.T) {
	raw := AskUserResultMarker(&AskUserRequest{
		Question:       "这一步需要你在当前桌面的浏览器里完成登录或验证。",
		InputType:      "text",
		Takeover:       true,
		HandoffAnswers: true,
	})
	parsed, ok := ParseAskUserResult(raw)
	if !ok {
		t.Fatalf("marker did not parse: %q", raw)
	}
	if !parsed.HandoffAnswers {
		t.Fatalf("marker lost the handoff bit: %q", raw)
	}
	if !parsed.Takeover {
		t.Fatalf("marker lost the takeover bit: %q", raw)
	}
	// An ordinary ask carries neither bit.
	plain, ok := ParseAskUserResult(AskUserResultMarker(&AskUserRequest{Question: "现在发布，还是先存草稿？", InputType: "text"}))
	if !ok || plain.HandoffAnswers || plain.Takeover {
		t.Fatalf("an ordinary ask claims to be a handoff: %#v", plain)
	}
}

func TestFormatAskUserSelectedReplyJoins(t *testing.T) {
	got := FormatAskUserSelectedReply([]string{"继续用 InferX", " 换成本地路径 ", ""})
	if got != "继续用 InferX；换成本地路径" {
		t.Fatalf("got %q", got)
	}
}

// A desktop handoff ask points at the takeover button instead of a typed
// reply: the person acts on the computer screen, not in this chat.
func TestFormatAskUserTakeoverHint(t *testing.T) {
	shown := FormatAskUserForDisplay(&AskUserRequest{
		Question:  "这一步需要你在当前桌面的浏览器里完成登录或验证。",
		InputType: "text",
		Takeover:  true,
	})
	if !strings.Contains(shown, "请在电脑上完成，或点「接管」继续。") || strings.Contains(shown, "请直接输入您的回复") {
		t.Fatalf("takeover display=%q", shown)
	}
	plain := FormatAskUserForDisplay(&AskUserRequest{Question: "站点密码是多少?", InputType: "text"})
	if !strings.Contains(plain, "请直接输入您的回复") {
		t.Fatalf("plain display=%q", plain)
	}
	// The field rides the stable marker so hosts can tell a handoff ask apart.
	raw := AskUserResultMarker(&AskUserRequest{Question: "q", InputType: "text", Takeover: true})
	parsed, ok := ParseAskUserResult(raw)
	if !ok || !parsed.Takeover {
		t.Fatalf("marker lost takeover: %q", raw)
	}
}

func TestCheckoutApprovalTicketIsHiddenFromAskDisplay(t *testing.T) {
	ask := &AskUserRequest{
		Question: "这一步会提交订单或付款。确认无误就回复确认支付 1.43。",
		Context:  "checkout-approval;0123456789abcdef;",
	}
	shown := FormatAskUserForDisplay(ask)
	if strings.Contains(shown, "checkout-approval") || strings.Contains(shown, "0123456789abcdef") {
		t.Fatalf("display leaked the checkout approval ticket: %s", shown)
	}
	if history := FormatAskedUserHistoryResult(ask); strings.Contains(history, "0123456789abcdef") {
		t.Fatalf("history leaked the checkout approval ticket: %s", history)
	}
}

func TestAutoPayControlTagsAreHiddenFromAskDisplay(t *testing.T) {
	for _, tag := range []string{"autopay-confirm;", "autopay-secret;", "autopay-retention;"} {
		ask := &AskUserRequest{
			Question: "检测到您将在【京东】购物，是否开启本次自动支付？",
			Context:  tag,
		}
		shown := FormatAskUserForDisplay(ask)
		if strings.Contains(shown, "autopay-") {
			t.Fatalf("display leaked %q: %s", tag, shown)
		}
		if history := FormatAskedUserHistoryResult(ask); strings.Contains(history, "autopay-") {
			t.Fatalf("history leaked %q: %s", tag, history)
		}
	}

	secretAsk := &AskUserRequest{
		Question:  "尚未保存【京东】的支付密码，请通过下方安全卡片输入（不会写入聊天记录）：",
		Context:   "autopay-secret;",
		InputType: "secret",
	}
	shown := FormatAskUserForDisplay(secretAsk)
	if strings.Contains(shown, "请直接输入您的回复") {
		t.Fatalf("secret ask must not tell user to type reply directly into chat: %s", shown)
	}
}

func TestAskUserRefusesPaymentSecretCollection(t *testing.T) {
	for _, question := range []string{
		"请输入支付密码",
		"请提供银行卡验证码",
		"请输入收到的短信验证码",
		"payment password required",
	} {
		raw := ToolAskUser(map[string]interface{}{
			"question":    question,
			"input_type":  "secret_fill",
			"secret_name": "PAYMENT_PASSWORD",
		})
		if IsAskUserResult(raw) || !strings.Contains(raw, "不能通过聊天收集") {
			t.Fatalf("payment secret collection was not refused for %q: %s", question, raw)
		}
	}
	raw := ToolAskUser(map[string]interface{}{
		"question":    "请输入这个普通站点登录密码",
		"input_type":  "secret_fill",
		"secret_name": "SITE_PASSWORD",
	})
	if !IsAskUserResult(raw) {
		t.Fatalf("ordinary login secret_fill rejected: %s", raw)
	}
}

func TestAskUserRefusesPaymentSecretCollectionInPlainText(t *testing.T) {
	raw := ToolAskUser(map[string]interface{}{
		"question":   "请直接在聊天里输入支付密码",
		"input_type": "text",
	})
	if IsAskUserResult(raw) || !strings.Contains(raw, "不能通过聊天收集") {
		t.Fatalf("plain-text payment secret collection was not refused: %s", raw)
	}
}

func TestAskUserPaymentSecretNameCannotBypassQuestionCheck(t *testing.T) {
	for _, name := range []string{"PAYMENT_PASSWORD", "BANK_CARD_CVV", "PAYMENT_OTP", "SMS_CODE", "ONE_TIME_CODE"} {
		raw := ToolAskUser(map[string]interface{}{
			"question":    "请输入所需信息",
			"input_type":  "secret_fill",
			"secret_name": name,
		})
		if IsAskUserResult(raw) || !strings.Contains(raw, "不能通过聊天收集") {
			t.Fatalf("payment secret_name %s bypassed the collection gate: %s", name, raw)
		}
	}
}

func TestFormatAskUserForDisplayLangOmitsPlainTextReplyHintForSecretTypes(t *testing.T) {
	for _, inputType := range []string{"secret", "secret_fill"} {
		req := &AskUserRequest{
			Question:  "请输入登录密码",
			InputType: inputType,
		}
		got := FormatAskUserForDisplayLang(req, "zh-Hans")
		if strings.Contains(got, "请直接输入您的回复") {
			t.Fatalf("input_type=%q unexpectedly appended plain-text reply hint: %q", inputType, got)
		}
	}
}
