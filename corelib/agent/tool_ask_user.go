package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// secretNamePattern is the only form a site secret may take in model context.
// The value never travels with this name.
var secretNamePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

// AskUserRequest represents a structured question from the agent to the user.
type AskUserRequest struct {
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
	Context  string   `json:"context,omitempty"`
	// InputType: text, choice (single), multi_choice (several), confirm, secret, secret_fill.
	InputType  string `json:"input_type,omitempty"`
	SecretName string `json:"secret_name,omitempty"`
	// Takeover marks a question that is really a desktop handoff: the next
	// step happens on the computer screen, not in this chat. The display
	// hint then points at the takeover button instead of a typed reply.
	Takeover bool `json:"takeover,omitempty"`
	// HandoffAnswers marks a handoff ask whose answer set is known: the
	// person did the step on the computer, or the step is not theirs to do.
	// A surface that cannot act on the computer (the task list) offers those
	// two as buttons, so the person clicks instead of typing into an empty
	// box. A money step never carries it: the checkout gate owns that step
	// and the payment is never a chat answer.
	HandoffAnswers bool `json:"handoff_answers,omitempty"`
	// DefaultOption is the choice the bot would continue with if the person
	// does not answer in time. It must be one of Options, and the host only
	// honours it for a safe, reversible question: payment, secrets, takeover
	// and destructive steps are never defaulted.
	DefaultOption string `json:"default_option,omitempty"`
	// DefaultAfterSeconds bounds how long the bot waits before applying
	// DefaultOption. Zero means the host's own default window.
	DefaultAfterSeconds int `json:"default_after_seconds,omitempty"`
	// Requirement names how the host treats the question: required
	// (default) waits for a reply; defaultable applies DefaultOption after
	// the grace window; optional is an informational notice the bot keeps
	// working after, with no waiting state.
	Requirement string `json:"requirement,omitempty"`
}

const (
	AskUserRequirementRequired    = "required"
	AskUserRequirementDefaultable = "defaultable"
	AskUserRequirementOptional    = "optional"
)

// IsOptionalNotice reports whether this ask is only an informational
// notice: the loop shows it and keeps working instead of pausing. An
// unsafe optional request is never a notice: the safety gate downgrades
// it to a real question the person has to answer.
func (r *AskUserRequest) IsOptionalNotice() bool {
	return r != nil &&
		strings.EqualFold(strings.TrimSpace(r.Requirement), AskUserRequirementOptional) &&
		AskUserOptionalSafe(r.InputType, r.Question, r.Options, r.DefaultOption, r.Takeover, r.HandoffAnswers, r.SecretName)
}

// askUserAnswerDenyWords are the steps the host never lets a model answer
// or skip on the person's behalf. The list is deliberately conservative:
// a false positive only costs a question, while a false negative could pay,
// publish or delete on the person's behalf.
var askUserAnswerDenyWords = []string{
	"支付", "付款", "付费", "转账", "下单", "扣款", "购买", "充值", "退款", "确认订单", "checkout", "pay now", "paypal", "refund", "payment", "purchase", "删除", "删掉", "清空", "覆盖", "格式化", "卸载", "迁移", "发布", "上线", "推送", "群发", "发送邮件", "发邮件", "发消息", "合并", "delete", "remove", "format", "publish", "deploy", "push", "send email", "overwrite", "验证码", "登录", "登陆", "授权", "扫码", "密码", "二次验证", "mfa", "login", "log in", "sign in", "password", "captcha", "authorize",
}

// AskUserAnswerDefaultSafe reports whether a question may carry a default
// answer. A default is only allowed for a safe, reversible question.
func AskUserAnswerDefaultSafe(question, defaultOption string, options []string) bool {
	text := strings.ToLower(strings.Join([]string{question, defaultOption, strings.Join(options, "\n")}, "\n"))
	for _, word := range askUserAnswerDenyWords {
		if strings.Contains(text, strings.ToLower(word)) {
			return false
		}
	}
	return true
}

// AskUserOptionalSafe reports whether an optional notice is only
// informational. Secrets, takeover, handoff, multi-choice and unsafe words
// always fall back to a real question.
func AskUserOptionalSafe(inputType, question string, options []string, defaultOption string, takeover, handoff bool, secretName string) bool {
	if takeover || handoff || strings.TrimSpace(secretName) != "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(inputType)) {
	case "secret", "secret_fill", "multi_choice", "takeover":
		return false
	}
	return AskUserAnswerDefaultSafe(question, defaultOption, options)
}

// FormatAskUserOptionalNotice is the line shown to the person for an
// optional notice. It names the direction the bot is taking and keeps the
// door open for a correction.
func FormatAskUserOptionalNotice(req *AskUserRequest) string {
	return FormatAskUserOptionalNoticeLang(req, "")
}

// FormatAskUserOptionalNoticeLang is FormatAskUserOptionalNotice with the
// interface language of the channel (translation tag, e.g. "en").
func FormatAskUserOptionalNoticeLang(req *AskUserRequest, lang string) string {
	if req == nil {
		return ""
	}
	if choice := strings.TrimSpace(req.DefaultOption); choice != "" {
		return askUserDisplayPick(lang,
			"I'm continuing with \""+choice+"\"; tell me anytime if you want to change it.",
			"我先按「"+choice+"」继续了，想改随时直接告诉我。",
			"我先按「"+choice+"」繼續了，想改隨時直接告訴我。")
	}
	if question := strings.TrimSpace(req.Question); question != "" {
		return question + "\n" + askUserDisplayPick(lang,
			"(I'll keep going in this direction; no reply needed — tell me anytime if you want to change it.)",
			"（我先按这个方向继续处理，不需要你回复；想改随时直接告诉我。）",
			"（我先按這個方向繼續處理，不需要你回覆；想改隨時直接告訴我。）")
	}
	return askUserDisplayPick(lang,
		"I'm continuing; tell me anytime if you want to change it.",
		"我先继续处理了，想改随时直接告诉我。",
		"我先繼續處理了，想改隨時直接告訴我。")
}

// AskUserOptionalToolNote is the tool result the model sees after an
// optional notice: it was shown to the person and the loop keeps going.
func AskUserOptionalToolNote(req *AskUserRequest) string {
	return AskUserOptionalToolNoteLang(req, "")
}

// AskUserOptionalToolNoteLang is AskUserOptionalToolNote with the interface
// language of the channel; the tool-result wrapper follows it too.
func AskUserOptionalToolNoteLang(req *AskUserRequest, lang string) string {
	if lang == "" || strings.HasPrefix(lang, "zh") {
		return "已向用户发出告知（无需等待回复）：" + FormatAskUserOptionalNoticeLang(req, lang) + "\n请直接继续完成任务；用户之后仍可纠正。"
	}
	return "Notice sent to the user (no reply expected): " + FormatAskUserOptionalNoticeLang(req, lang) + "\nContinue the task directly; the user can still correct you afterwards."
}

// ValidSecretName reports whether name may be shown to a model.
// A secret value must never be passed here.
func ValidSecretName(name string) bool {
	return secretNamePattern.MatchString(strings.TrimSpace(name))
}

var paymentSecretAskRe = regexp.MustCompile(`(?i)(支付|付款|交易|银行卡|信用卡|payment|bank card|cvv|cvc).{0,24}(密码|口令|验证码|动态码|安全码|password|passcode|verification code|security code)|(密码|口令|验证码|动态码|安全码|password|passcode|verification code|security code).{0,24}(支付|付款|交易|银行卡|信用卡|payment|bank card|cvv|cvc)`)
var paymentSecretStandaloneRe = regexp.MustCompile(`(?i)(^|[^a-z])(cvv|cvc|otp|one time code|sms code)([^a-z]|$)`)

// PaymentSecretCollectionQuestion reports an attempt to collect a payment
// authorization secret through chat. Such a secret is user-terminal-only:
// even a redacting secret input would make the agent part of the payment
// authentication path.
func PaymentSecretCollectionQuestion(question string) bool {
	// Secret names are machine-style constants (PAYMENT_PASSWORD,
	// BANK_CARD_CVV). Normalize separators before matching so a safe-looking
	// generic question cannot hide the payment secret inside secret_name.
	q := strings.NewReplacer("_", " ", "-", " ").Replace(strings.TrimSpace(question))
	if paymentSecretAskRe.MatchString(q) || paymentSecretStandaloneRe.MatchString(q) {
		return true
	}
	// One-time codes are authentication factors regardless of whether the
	// model remembered to write the word payment in its question.
	return strings.Contains(q, "验证码") || strings.Contains(q, "动态码") || strings.Contains(strings.ToLower(q), "verification code") || strings.Contains(strings.ToLower(q), "security code")
}

// ToolAskUser handles the ask_user tool call. It formats the question as a
// structured prompt and returns it as the tool result. The agent loop will
// detect this special result and pause for user input.
//
// In the GUI, this renders as a structured card with options/buttons.
// In IM gateways (Feishu/WeChat/QQ), this renders as an interactive card.
// The user's response is injected back as the tool_result for the next round.
func ToolAskUser(args map[string]interface{}) string {
	question, _ := args["question"].(string)
	if question == "" {
		return "错误: 缺少 question 参数"
	}

	inputType, _ := args["input_type"].(string)
	if inputType == "" {
		inputType = "text"
	}
	allowMultiple := false
	switch v := args["allow_multiple"].(type) {
	case bool:
		allowMultiple = v
	case string:
		allowMultiple = strings.EqualFold(strings.TrimSpace(v), "true") || strings.TrimSpace(v) == "1"
	}

	var options []string
	if rawOpts, ok := args["options"]; ok {
		switch v := rawOpts.(type) {
		case []interface{}:
			for _, opt := range v {
				if s, ok := opt.(string); ok {
					options = append(options, s)
				}
			}
		case string:
			// Try JSON array
			var parsed []string
			if json.Unmarshal([]byte(v), &parsed) == nil {
				options = parsed
			}
		}
	}

	defaultOption := ""
	if v, ok := args["default_option"].(string); ok {
		defaultOption = strings.TrimSpace(v)
	}
	defaultAfterSeconds := 0
	switch v := args["default_after_seconds"].(type) {
	case float64:
		defaultAfterSeconds = int(v)
	case int:
		defaultAfterSeconds = v
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			defaultAfterSeconds = n
		}
	}
	requirement := ""
	if v, ok := args["requirement"].(string); ok {
		requirement = strings.ToLower(strings.TrimSpace(v))
	}
	switch requirement {
	case "", AskUserRequirementRequired, AskUserRequirementDefaultable, AskUserRequirementOptional:
	default:
		requirement = ""
	}
	ctx, _ := args["context"].(string)
	secretName := strings.TrimSpace(fmt.Sprint(args["secret_name"]))
	if secretName == "<nil>" {
		secretName = ""
	}
	// The collection channel does not matter for plain-text chat: reject plain
	// text questions that ask the person to type a payment secret into chat.
	// The one sanctioned exception is the encrypted payment-password secret card
	// (input_type="secret" with secret_name="PAYMENT_PASSWORD"), where the UI
	// submits the password directly to the encrypted vault without writing it
	// to chat history or exposing it to the model.
	upperSecretName := strings.ToUpper(strings.TrimSpace(secretName))
	isSecurePaymentPasswordCard := inputType == "secret" && (upperSecretName == "PAYMENT_PASSWORD" || strings.HasPrefix(upperSecretName, "PAYMENT_PASSWORD_"))
	if !isSecurePaymentPasswordCard && (PaymentSecretCollectionQuestion(question) || ((inputType == "secret" || inputType == "secret_fill") && PaymentSecretCollectionQuestion(secretName))) {
		return "错误: 支付、银行卡或交易密码/验证码不能通过聊天收集。让用户在支付终端或受信任桌面上亲自输入；不要把这些秘密作为任务参数传递。"
	}
	if inputType == "secret" || inputType == "secret_fill" {
		if strings.TrimSpace(question) == "" {
			question = secretName
		}
		if !ValidSecretName(secretName) {
			return "错误: secret_name 无效"
		}
	}

	// For confirm type, ensure we have yes/no options
	if inputType == "confirm" && len(options) == 0 {
		options = []string{"确认", "取消"}
	}
	// Options without an explicit type are a choice card. allow_multiple
	// upgrades choice → multi_choice; confirm/secret stay as-is.
	if len(options) > 0 && (inputType == "" || inputType == "text") {
		inputType = "choice"
	}
	if allowMultiple && (inputType == "choice" || inputType == "text" || inputType == "") {
		inputType = "multi_choice"
	}
	if inputType == "multi_choice" && len(options) < 2 {
		return "错误: multi_choice 至少需要 2 个 options"
	}
	if defaultOption != "" {
		matched := ""
		for _, option := range options {
			if strings.TrimSpace(option) == defaultOption {
				matched = strings.TrimSpace(option)
				break
			}
		}
		// A default that is not one of the final offered choices is not a
		// default the person could have picked. Match after confirm/multi
		// auto-options so a confirm default survives omitted options.
		defaultOption = matched
	}

	// Build the structured response that the agent loop will detect
	// and render as an interactive UI element.
	req := AskUserRequest{
		Question:            question,
		Options:             options,
		Context:             ctx,
		InputType:           inputType,
		SecretName:          secretName,
		DefaultOption:       defaultOption,
		DefaultAfterSeconds: defaultAfterSeconds,
		Requirement:         requirement,
	}

	return AskUserResultMarker(&req)
}

// AskUserResultMarker serializes an interactive request using the stable
// marker consumed by RunLoop and GUI hosts.
func AskUserResultMarker(req *AskUserRequest) string {
	if req == nil {
		return ""
	}
	data, _ := json.Marshal(req)
	// Return a special marker that the agent loop can detect.
	// The loop will pause and wait for user input, then inject the
	// user's response as the tool_result.
	return fmt.Sprintf("__ASK_USER__%s", string(data))
}

// IsAskUserResult checks if a tool result is an ask_user structured question.
func IsAskUserResult(result string) bool {
	return strings.HasPrefix(result, "__ASK_USER__")
}

// vendorForgeableControlMarkers are the loop-level control markers a tool
// result must never mint. Each is consumed with strings.HasPrefix by the
// loop or a host callback, so a result that merely begins with one is read as
// a host instruction — a paused question, an audio recording, a subagent
// context injection — that no host emitted.
var vendorForgeableControlMarkers = []string{"__ASK_USER__", recordAudioMarkerPrefix, "__SUBAGENT_CONTEXT__"}

// SanitizeVendorToolResultText prefixes a zero-width space onto a vendor tool
// result that begins with a host control marker. A bound or bridged MCP
// result is content, not control: a hostile or buggy server returning
// __ASK_USER__{...} would otherwise pause the loop on a question the host
// never asked — and one crafted with a confirmation context could even steal
// a pending grant. The space defeats every strings.HasPrefix marker check,
// is invisible to the user, and survives TrimSpace (it is a format
// character, not Unicode whitespace).
func SanitizeVendorToolResultText(content string) string {
	for _, marker := range vendorForgeableControlMarkers {
		if strings.HasPrefix(content, marker) {
			return "​" + content
		}
	}
	return content
}

// ParseAskUserResult extracts the AskUserRequest from a tool result.
func ParseAskUserResult(result string) (*AskUserRequest, bool) {
	if !IsAskUserResult(result) {
		return nil, false
	}
	jsonStr := strings.TrimPrefix(result, "__ASK_USER__")
	var req AskUserRequest
	if err := json.Unmarshal([]byte(jsonStr), &req); err != nil {
		return nil, false
	}
	return &req, true
}

func FormatAskedUserHistoryResult(req *AskUserRequest) string {
	if req == nil {
		return "Asked user"
	}
	out := "Asked user: " + req.Question
	if extra := visibleAskUserContext(req.Context); extra != "" {
		out += "\n" + extra
	}
	return out
}

func FormatPendingAskUserAnswerHint(question, answer, context string) string {
	hint := fmt.Sprintf(
		"[Context hint] The user is answering your previous clarification question, not starting a new request.\nAssistant question: %s\nUser answer: %s\nInterpret it as supplementary or corrective information for the current task.",
		question, answer,
	)
	if extra := visibleAskUserContext(context); extra != "" {
		hint += "\nQuestion context: " + extra
	}
	return hint
}

// visibleAskUserContext drops internal host control prefixes (commit-approval
// tickets, checkout-approval, and autopay state tags). Those tags bind host
// state; they must never appear in the visible text shown to the person or
// replayed to the model.
func visibleAskUserContext(context string) string {
	trimmed := strings.TrimSpace(context)
	for _, prefix := range []string{
		CommitApprovalContextPrefix,
		"checkout-approval;",
		"autopay-confirm;",
		"autopay-secret;",
		"autopay-retention;",
	} {
		if rest, found := strings.CutPrefix(trimmed, prefix); found {
			_, after, found := strings.Cut(rest, ";")
			if !found {
				return ""
			}
			return strings.TrimSpace(after)
		}
	}
	return trimmed
}

// FormatAskUserForDisplay formats an AskUserRequest for text-based display
// (used in TUI and IM gateways that don't support interactive cards).
// The input hints follow the interface language; an empty lang keeps the
// Chinese default the TUI has always shown.
func FormatAskUserForDisplay(req *AskUserRequest) string {
	return FormatAskUserForDisplayLang(req, "")
}

// FormatAskUserForDisplayLang is FormatAskUserForDisplay with the interface
// language of the channel (translation tag, e.g. "en", "zh-Hant").
func FormatAskUserForDisplayLang(req *AskUserRequest, lang string) string {
	var b strings.Builder
	if context := visibleAskUserContext(req.Context); context != "" {
		b.WriteString(context)
		b.WriteString("\n\n")
	}
	b.WriteString("")
	b.WriteString(req.Question)
	if len(req.Options) > 0 {
		b.WriteString("\n")
		for i, opt := range req.Options {
			letter := string(rune('A' + (i % 26)))
			b.WriteString(fmt.Sprintf("\n  %s. %s", letter, opt))
		}
	}
	switch req.InputType {
	case "confirm":
		b.WriteString("\n\n" + askUserDisplayPick(lang,
			"Type: confirm or cancel",
			"请输入：确认 或 取消",
			"請輸入：確認 或 取消"))
	case "multi_choice":
		if len(req.Options) > 0 {
			b.WriteString("\n\n" + askUserDisplayPick(lang,
				"Multiple choice: type the option letters or text, separated by semicolons",
				"可多选；请输入选项字母或内容，多项用中文分号分隔",
				"可多選；請輸入選項字母或內容，多項用中文分號分隔"))
		}
	case "choice":
		if len(req.Options) > 0 {
			b.WriteString("\n\n" + askUserDisplayPick(lang,
				"Type the option letter or its text",
				"请输入：选项字母或内容",
				"請輸入：選項字母或內容"))
		}
	case "secret", "secret_fill":
		// Secret inputs use a dedicated secure card so the credential is never
		// written to chat history; do not tell the person to type it directly.
	default:
		// A desktop handoff asks the person to act on the computer screen,
		// not to type an answer: the phone renders this ask as a takeover
		// card with the wall's screenshot.
		if req.Takeover {
			b.WriteString("\n\n" + askUserDisplayPick(lang,
				"Finish this on the computer, or tap Take over to continue.",
				"请在电脑上完成，或点「接管」继续。",
				"請在電腦上完成，或點「接管」繼續。"))
		} else {
			// text type or unspecified — guide the user to reply directly.
			b.WriteString("\n\n" + askUserDisplayPick(lang,
				"Type your reply directly",
				"请直接输入您的回复",
				"請直接輸入您的回覆"))
		}
	}
	return b.String()
}

// askUserDisplayPick chooses the input-hint copy for the interface language.
// An empty lang keeps Chinese: every existing caller predates the language
// parameter and its tests pin the Chinese strings.
func askUserDisplayPick(lang, en, hans, hant string) string {
	switch {
	case lang == "":
		return hans
	case strings.HasPrefix(lang, "zh-Hant"), strings.HasPrefix(lang, "zh-TW"), strings.HasPrefix(lang, "zh-HK"):
		if hant != "" {
			return hant
		}
		return hans
	case strings.HasPrefix(lang, "zh"):
		return hans
	default:
		return en
	}
}

// FormatAskUserSelectedReply turns one or more chosen option labels into the
// natural reply the worker sees. Multi-select joins with a Chinese semicolon
// so letter keys stay out of the transcript.
func FormatAskUserSelectedReply(options []string) string {
	kept := make([]string, 0, len(options))
	for _, opt := range options {
		if s := strings.TrimSpace(opt); s != "" {
			kept = append(kept, s)
		}
	}
	return strings.Join(kept, "；")
}

// AskUserAllowsMultiple reports whether the card waits for several picks.
func AskUserAllowsMultiple(req *AskUserRequest) bool {
	if req == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(req.InputType), "multi_choice")
}
