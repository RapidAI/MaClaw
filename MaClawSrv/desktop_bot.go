package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// desktopBotMetadataKey is set by Hub on an isolated bot's instance
// (desktop_mode=isolated). That bot drives its own display, so its desktop
// user is the owner plus the bot id; every per-desktop lock, hold, and
// handoff here is then that bot's alone.
const desktopBotMetadataKey = "hub_desktop_bot"

func desktopBotUser(owner string, metadata map[string]string) string {
	bot := strings.TrimSpace(metadata[desktopBotMetadataKey])
	if bot == "" || !desktop.ValidBotID(bot) {
		owner, _ = desktop.SplitDesktopUser(owner)
		return owner
	}
	return desktop.BotDesktopUser(owner, bot)
}

// A takeover only so the person clicks 发布 is not needed once publishing is
// approved for this task: the bot finishes with action=publish itself.
var desktopPublishOnlyTakeoverRe = regexp.MustCompile(`(?i)(亲自|手动|帮忙|自行)?\s*[点按](击|下)?[^。，,.]{0,16}?[「“"']?(发布|发表|发送)|click (the )?(publish|post|submit)`)

// desktopElementMissingRe: a takeover asked because the bot could not find a
// control. 10-31 05:55 Xiaohongshu: 「页面里我拿不到"发布"按钮的元素」 then a
// takeover the person saw as a login prompt, while a site overlay covered the
// button. Missing elements are not a login wall.
var desktopElementMissingRe = regexp.MustCompile(`(?i)找不到|拿不到|定位不到|没找到|未找到|看不到|被(遮挡|挡住|覆盖)|弹窗|浮层|not found|can(no|')t find|could not find|no element|covered|overlay|popup`)

const desktopElementMissingRefusal = "refused: takeover_for_missing_element — a control you cannot find is not a login wall. A site popup or overlay (tips, 效率工具/标签 guide, cookie banner, dialog) often covers it: press Escape, click its 关闭/×/我知道了/跳过 (a #topic or @mention dropdown opened by typing closes with Escape or a click on a blank area), scroll, then probe the CURRENT page again without a filter. Do not navigate or reload; the filled content stays. Ask for a takeover only with positive evidence on the page of a login form, QR code, captcha or verification."

var desktopPublishLoginRe = regexp.MustCompile(`(?i)登录|验证码|扫码|验证|captcha|log ?in|sign ?in|2fa`)

// desktopSystemDialogTakeoverRe recognizes native browser/OS permission or
// authentication dialogs that sit outside the page DOM and therefore cannot be
// dismissed like an in-page website overlay.
var desktopSystemDialogTakeoverRe = regexp.MustCompile(`(?i)系统弹窗|权限弹窗|浏览器(权限)?弹窗|权限请求|本地网络|密钥环|access other apps|local network|permission (prompt|dialog|bubble)|authentication required|keyring|wants to (access|open|use|show|know)`)

const desktopPublishTakeoverRefusal = "refused: takeover_for_publish — publishing is approved for this task, so do not ask the person to click 发布. The editor is open: finish with ONE call action=publish (title, body, and upload/verify params as needed); it fills, clicks publish, confirms and reads the post back. Only ask for a takeover for a login, captcha or verification."

func desktopIsolatedBot(scope agentruntime.Scope) bool {
	_, bot := desktop.SplitDesktopUser(scope.UserID)
	return bot != ""
}

const desktopTakeoverClassifyPrompt = "Classify this desktop takeover request reason into exactly one label: " +
	"login_wall (sign-in/account login needed), " +
	"login_qr (QR code scan login), " +
	"captcha_widget (captcha/slider/human verification), " +
	"mfa (2FA/OTP/SMS verification code), " +
	"payment_confirm (payment/checkout/cashier), " +
	"consent_dialog (native browser permission prompt, OS auth/keyring dialog, or consent/terms prompt), " +
	"publish_click (only asking the human to click a publish/post/submit button with no login/captcha issue), " +
	"missing_element (cannot find a webpage button/element or blocked by an in-page website overlay/popup, NOT a native browser/OS permission dialog or login), " +
	"computer_takeover (any other human desktop action). Answer with that one label and nothing else.\n\nReason: "

// desktopClassifyTakeoverReason classifies a free-text takeover reason using
// the turn's LLM when no structured takeover_kind was provided, avoiding
// brittle language-specific keyword matching. Returns ("", false) when no LLM
// is configured or the call fails. Tests may replace it.
var desktopClassifyTakeoverReason = func(ctx context.Context, scope agentruntime.Scope, reason string) (string, bool) {
	key, err := desktopUserKey(scope)
	if err != nil || key == "" {
		return "", false
	}
	raw, ok := desktopScanVisionConfigs.Load(key)
	if !ok {
		return "", false
	}
	cfg, _ := raw.(corelib.MaclawLLMConfig)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return "", false
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 10 * time.Second}
	messages := []interface{}{map[string]interface{}{
		"role":    "user",
		"content": desktopTakeoverClassifyPrompt + strings.TrimSpace(reason),
	}}
	var resp *llm.Response
	if strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		resp, err = llm.DoAnthropicRequestWithOptions(cctx, cfg, messages, nil, client, llm.AnthropicMessagesRequestOptions{MaxTokens: 16})
	} else {
		resp, err = llm.DoOpenAIRequestWithOptions(cctx, cfg, messages, nil, client, llm.OpenAIChatRequestOptions{
			PassThrough: map[string]interface{}{"max_tokens": 16},
		})
	}
	if err != nil || resp == nil || len(resp.Choices) == 0 {
		return "", false
	}
	ans := strings.ToLower(strings.TrimSpace(resp.Choices[0].Message.Content))
	for _, label := range []string{
		"publish_click", "missing_element",
		"payment_confirm", "captcha_widget", "login_qr", "mfa", "login_wall", "consent_dialog", "computer_takeover",
	} {
		if strings.Contains(ans, label) {
			return label, true
		}
	}
	return "", false
}

// requestDesktopTakeover asks the person to do what the bot must not (log
// in, 2FA, captcha). The bot's display is marked as taken over, so its own
// later actions yield, and the reply carries the usual handoff: the GUI shows
// the noVNC view of this bot's display and a hand back button.
func requestDesktopTakeover(ctx context.Context, scope agentruntime.Scope, reason string) (string, error) {
	return requestDesktopTakeoverWithKind(ctx, scope, reason, "")
}

func requestDesktopTakeoverWithKind(ctx context.Context, scope agentruntime.Scope, reason, kind string) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", fmt.Errorf("request_takeover requires reason")
	}
	// A supplement queued for the next loop iteration means the person has
	// changed the task; taking the desktop over now would act on the stale
	// plan. Let the next iteration re-plan first.
	if desktopSupplementPending(scope) {
		return desktopSupplementGuardNote, nil
	}
	// Prefer the structured takeover_kind contract; when omitted, ask the
	// turn's LLM to classify the reason semantically across any language;
	// fall back to legacy regex/keyword rules only when no LLM is configured.
	kind = strings.ToLower(strings.TrimSpace(kind))
	var class string
	var publishOnly, missingElement bool
	switch {
	case kind != "" && kind != "computer_takeover" && desktopAttentionClassKnown(kind):
		// Explicit non-generic human gates (login_wall, login_qr, captcha_widget,
		// mfa, payment_confirm, consent_dialog) are honored directly without
		// prose-regex second-guessing. Generic "computer_takeover" still runs
		// the publish-only / missing-element check so an approved publish task
		// cannot bypass action=publish by labeling itself computer_takeover.
		class = kind
	default:
		if label, ok := desktopClassifyTakeoverReason(ctx, scope, reason); ok {
			switch label {
			case "publish_click":
				publishOnly = true
				class = "computer_takeover"
			case "missing_element":
				missingElement = true
				class = "computer_takeover"
			default:
				class = label
			}
		} else {
			class = desktopTakeoverAttentionClass(reason)
			publishOnly = desktopPublishOnlyTakeoverRe.MatchString(reason) && !desktopPublishLoginRe.MatchString(reason)
			missingElement = desktopElementMissingRe.MatchString(reason) && !desktopPublishLoginRe.MatchString(reason) && !desktopSystemDialogTakeoverRe.MatchString(reason)
		}
	}
	// A run whose own way is blocked (method blocked, goal blocked or out
	// of budget, last step failed) may always hand the step to the person:
	// refusing that too left run_854d0758 with no permitted way forward. A
	// submit that already went out unconfirmed is still never handed over
	// as "please publish" (that could post twice).
	hardImpaired, _ := desktopRunHardImpaired(desktopOwner(scope))
	if hardImpaired && publishOnly && desktopRunSubmittedUnconfirmed(scope) {
		hardImpaired = false
	}
	if !hardImpaired && publishOnly && desktopPublishAllowed(ctx) {
		return "", fmt.Errorf("%s", desktopPublishTakeoverRefusal)
	}
	if !hardImpaired && missingElement {
		return "", fmt.Errorf("%s", desktopElementMissingRefusal)
	}
	if publishOnly {
		if refusal := desktopLedgerTakeoverRefusal(scope); refusal != "" {
			return "", fmt.Errorf("%s", refusal)
		}
		desktopLedgerAdd(desktopLedgerKey(scope), desktopLedgerEntry{Kind: "publish_takeover", Host: desktopLedgerHost(desktopTaskSpecFor(scope.RunID).EditorURL), Run: scope.RunID, Detail: class})
	}
	// Hand back is automatic now (signed in / published / idle): the person
	// is not told to press 交还.
	reason = strings.TrimSpace(desktopHandBackAskRe.ReplaceAllString(reason, ""))
	if len([]rune(reason)) > 300 {
		reason = string([]rune(reason)[:300])
	}
	if desktopIsolatedBot(scope) {
		if _, err := desktopCtlCall(ctx, scope, "", map[string]any{"op": desktop.CtlTakeoverBegin, "reason": reason}); err != nil {
			return "", fmt.Errorf("request_takeover failed: %w", err)
		}
	}
	// The attention line and the handoff carry the host's own class and
	// the host's own sentence. The model's reason was free text, and it
	// used to become the host's account: Bot 1 (2026-12-10) asked for a
	// takeover because it believed the desktop tool was restricted, the
	// host stored that sentence as the attention the person read, and the
	// same sentence became the run's conclusion.
	desktopEmitNote(scope, "takeover_request", "human", reason)
	noteDesktopAttention(scope.TenantID, scope.UserID, scope.InstanceID, class, scope.RunID)
	// The handoff reason is the attention channel too: the hold the srv
	// sends to Hub carries it as the attention_reason the client reads, so
	// it stays the closed class and not a sentence.
	noteDesktopHandoffReason(scope.TenantID, scope.UserID, scope.InstanceID, class, scope.RunID)
	desktopNoteAskOrTakeover(scope.RunID)
	return "Takeover requested. The person now sees this desktop with your reason: " + reason +
		". Do not use the desktop any more in this turn. End your turn now with one short, friendly sentence in your own voice telling them what to do. Do not tell them to press 交还: the desktop comes back to you by itself once they are signed in, have published, or stop touching it, and you continue then.", nil
}

// desktopQRScanAsker is the MaClaw GUI popup. Production leaves it nil and
// records the request for the GUI poll. Tests set it so a scan request is
// proven not to write a camera frame through desktopd.
var desktopQRScanAsker func(ctx context.Context, scope agentruntime.Scope, reason, direction string) (string, error)

// requestDesktopQRScan asks the MaClaw GUI to open the scan popup. It does
// not write a frame and does not call the Android virtual camera. The person
// chooses a movable screenshot box or this computer's camera; the GUI then
// posts that JPEG. direction=to_gui only asks the GUI to show the bot screen.
// Linux desktops keep request_takeover.
func requestDesktopQRScan(ctx context.Context, scope agentruntime.Scope, reason, direction string) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", fmt.Errorf("request_scan requires reason")
	}
	if desktopSupplementPending(scope) {
		return desktopSupplementGuardNote, nil
	}
	if !desktopIsolatedBot(scope) {
		return "", fmt.Errorf("request_scan is only for an android tablet or phone; a linux desktop uses request_takeover")
	}
	direction = strings.TrimSpace(direction)
	if direction == "" {
		direction = "to_android"
	}
	if direction != "to_android" && direction != "to_gui" {
		return "", fmt.Errorf("request_scan direction must be to_android or to_gui")
	}
	if desktopQRScanAsker != nil {
		return desktopQRScanAsker(ctx, scope, reason, direction)
	}
	noteDesktopScan(scope.TenantID, scope.UserID, scope.InstanceID, reason, direction)
	desktopEmitNote(scope, "qr_scan_request", "human", reason)
	if direction == "to_gui" {
		return "Scan popup opened in MaClaw. The bot screen is shown there so another device can scan it. Android is not choosing the source.", nil
	}
	return "Scan popup opened in MaClaw. The person chooses a movable screenshot box or this computer's camera. Only that chosen frame is sent to the Android virtual camera.", nil
}

func desktopCtlText(out map[string]any) string {
	if out == nil {
		return ""
	}
	for _, key := range []string{"message", "output", "error"} {
		if text, ok := out[key].(string); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
	}
	return ""
}

// desktopBotYield stops an isolated bot's desktop action while the person
// has its display: a takeover is open, or someone typed or clicked there in
// the last seconds (auto-yield).
func desktopBotYield(ctx context.Context, scope agentruntime.Scope) error {
	if !desktopIsolatedBot(scope) {
		return nil
	}
	req := map[string]any{"op": desktop.CtlBotState}
	// The supervisor tags its events with these so they join the run file.
	if _, bot := desktop.SplitDesktopUser(scope.UserID); bot != "" {
		req["srv_bot"] = bot
	}
	if scope.RunID != "" {
		req["srv_run"] = scope.RunID
	}
	out, err := desktopCtlCall(ctx, scope, "", req)
	if err != nil {
		return nil // older supervisor or no display yet: the action itself will tell
	}
	// lease is the supervisor's input lease between the person and the bot
	// ("human" or "bot"); an older supervisor only reports yield.
	lease, _ := out["lease"].(string)
	desktopNoteAutoHandback(scope, out)
	desktopNoteLease(scope, lease, out)
	if yield, _ := out["yield"].(bool); !yield && lease != "human" {
		// The display is free again. A cause recorded while the person
		// held it is over, and a cause that outlives the block would
		// keep the loop from continuing on a later, unrelated failure.
		desktopClearReasonCodeIf(scope.RunID, desktopReasonPersonBusy)
		desktopClearReasonCodeIf(scope.RunID, desktopReasonTakeoverPending)
		return nil
	}
	// The person using the desktop is not a handoff and not a tool
	// restriction: the host records why the step stopped, so the delivery
	// can name the real cause instead of the model's guess. The old text
	// told the model to end the turn and ask the person to press 交还 —
	// the hand back is automatic now, and that instruction is what turned
	// a busy desktop into a handed-back one.
	if takeover, _ := out["takeover"].(bool); takeover {
		desktopNoteReasonCode(scope.RunID, desktopReasonTakeoverPending, "the person has the bot's display")
		return fmt.Errorf("refused: person_busy — 用户正在接管这个桌面，本轮不要再操作它：用一句话告诉用户你在等这个人用完桌面，然后结束本轮。桌面交还是自动的，不要让用户点交还")
	}
	desktopNoteReasonCode(scope.RunID, desktopReasonPersonBusy, "the person just typed on the bot's display")
	return fmt.Errorf("refused: person_busy — 用户刚刚在这个桌面上输入，正在操作；本轮不要再操作桌面：用一句话告诉用户你在等这个人用完桌面，然后结束本轮")
}

var desktopHandBackAskRe = regexp.MustCompile(`[，,。；;、 ]*(完成|弄好|登录|操作|做完|处理)?(后|之后|以后|好了)?(请)?(再)?(点|按|点击)(一下)?(右上角)?(「|“|")?交还(」|”|")?(按钮)?(给我|一下)?[。！!]?`)

// desktopNoteAutoHandback shows in the feed that a human takeover ended by
// itself after the supervisor saw no person input for its idle limit.
func desktopNoteAutoHandback(scope agentruntime.Scope, out map[string]any) {
	if handed, _ := out["auto_handback"].(bool); !handed {
		return
	}
	idle := 0
	if v, ok := out["auto_handback_idle"].(float64); ok {
		idle = int(v)
	}
	trig, _ := out["auto_handback_trigger"].(string)
	desktopLedgerAdd(desktopLedgerKey(scope), desktopLedgerEntry{Kind: "handback", Run: scope.RunID, Detail: trig})
	// Persist where we left the page so a restart/offline stretch does not
	// wipe progress: compute stays in the container; state lives in the ledger.
	if ed := desktopTaskSpecFor(scope.RunID).EditorURL; ed != "" {
		desktopLedgerRememberProgress(scope, ed, "", "", "page_state")
	}
	if trig == "published" {
		desktopLedgerAdd(desktopLedgerKey(scope), desktopLedgerEntry{Kind: "posted", Host: desktopLedgerHost(desktopTaskSpecFor(scope.RunID).EditorURL), Run: scope.RunID, Detail: "seen_after_takeover"})
	}
	if trigger, _ := out["auto_handback_trigger"].(string); trigger == "published" {
		desktopEmitNote(scope, "takeover_auto_handback", "bot", "看到已经发出去了，我来收个尾")
		return
	}
	if trigger, _ := out["auto_handback_trigger"].(string); trigger == "signed_in" {
		log.Printf("[desktop] takeover auto hand back: page shows signed in")
		desktopEmitNote(scope, "takeover_auto_handback", "bot", "看到你已经登录好了，我接着做")
		return
	}
	log.Printf("[desktop] takeover auto hand back after %ds without human input", idle)
	desktopEmitNote(scope, "takeover_auto_handback", "bot", fmt.Sprintf("你有 %d 秒没动桌面了，我先接着做；还要操作的话随时接管", idle))
}

func init() {
	desktopbot.RegisterAskUserGuard(desktopGuardRedundantPublishAsk)
}

const desktopRedundantPublishAskRefusal = "refused: redundant_publish_confirmation — publishing is already explicitly approved by the user in this task. Do not disturb the user to re-confirm publishing; proceed directly with action=publish now. Only call ask_user if there is a genuine blocker (login, captcha, 2FA, payment, or a real ambiguity the user did not answer)."

const desktopRedundantPublishAskPrompt = "You are a strict classifier. The user ALREADY explicitly instructed the agent to publish content in this task. " +
	"Decide whether the agent's follow-up question to the user is ONLY a redundant confirmation asking whether to publish, confirm publishing, or review before publishing (with NO login, captcha, 2FA, payment, account error, or genuine choice of topic/content). " +
	"Reply with ONE token only: REDUNDANT_PUBLISH_CONFIRM or GENUINE_QUESTION.\n"

// desktopRedundantPublishAskFallbackRe / desktopGenuineAskBlockerRe are used
// only when no LLM config is available for semantic classification.
var (
	desktopRedundantPublishAskFallbackRe = regexp.MustCompile(`(?i)(现在|是否|要不要|可以|需要).{0,8}(公开)?(发布|发表|发出|发出去)|确认(公开)?(发布|发表)|点[「“"']?发布|publish\s*(now|it|them|all)?\s*\?|confirm\s+(to\s+)?publish`)
	desktopGenuineAskBlockerRe           = regexp.MustCompile(`(?i)登录|登陆|扫码|验证码|验证|密码|支付|付款|下单|扣款|手机号|账号|失败|报错|错误|异常|选择哪|哪一篇|主题|login|log ?in|sign ?in|captcha|2fa|password|payment|pay|error|failed|which`)
)

// desktopClassifyRedundantPublishAsk uses the turn's LLM to determine whether
// an ask_user question is purely a redundant publish-confirmation prompt when
// publishing was already approved. Returns (redundant, ok). Tests may override.
var desktopClassifyRedundantPublishAsk = func(ctx context.Context, tenantID, userID, botID, question string, options []string) (bool, bool) {
	var cfg corelib.MaclawLLMConfig
	found := false
	for _, candidate := range []string{
		desktopBotUser(userID, map[string]string{desktopBotMetadataKey: botID}),
		userID,
	} {
		scope := agentruntime.Scope{TenantID: tenantID, UserID: candidate}
		if key, err := desktopUserKey(scope); err == nil && key != "" {
			if raw, ok := desktopScanVisionConfigs.Load(key); ok {
				if c, ok := raw.(corelib.MaclawLLMConfig); ok && strings.TrimSpace(c.URL) != "" && strings.TrimSpace(c.Model) != "" {
					cfg = c
					found = true
					break
				}
			}
		}
	}
	if !found {
		return false, false
	}
	var body strings.Builder
	body.WriteString(desktopRedundantPublishAskPrompt)
	body.WriteString("Question: ")
	body.WriteString(strings.TrimSpace(question))
	if len(options) > 0 {
		body.WriteString("\nOptions: ")
		body.WriteString(strings.Join(options, " | "))
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 8 * time.Second}
	messages := []interface{}{map[string]interface{}{
		"role":    "user",
		"content": body.String(),
	}}
	var (
		resp *llm.Response
		err  error
	)
	if strings.EqualFold(strings.TrimSpace(cfg.Protocol), "anthropic") {
		resp, err = llm.DoAnthropicRequestWithOptions(cctx, cfg, messages, nil, client, llm.AnthropicMessagesRequestOptions{MaxTokens: 16})
	} else {
		resp, err = llm.DoOpenAIRequestWithOptions(cctx, cfg, messages, nil, client, llm.OpenAIChatRequestOptions{
			PassThrough: map[string]interface{}{"max_tokens": 16},
		})
	}
	if err != nil || resp == nil || len(resp.Choices) == 0 {
		return false, false
	}
	verdict := strings.ToUpper(strings.TrimSpace(resp.Choices[0].Message.Content))
	switch {
	case strings.Contains(verdict, "REDUNDANT_PUBLISH_CONFIRM"):
		return true, true
	case strings.Contains(verdict, "GENUINE_QUESTION"):
		return false, true
	default:
		return false, false
	}
}

func desktopGuardRedundantPublishAsk(ctx context.Context, tenantID, userID, botID, runID string, args map[string]any) (string, bool) {
	if !desktopIsPublishApprovedForScope(tenantID, userID, botID, runID) {
		return "", false
	}
	if strings.TrimSpace(desktopArg(args, "secret_name")) != "" {
		return "", false
	}
	switch strings.ToLower(strings.TrimSpace(desktopArg(args, "input_type"))) {
	case "secret", "secret_fill":
		return "", false
	}
	if takeover, _ := args["takeover"].(bool); takeover {
		return "", false
	}
	question := strings.TrimSpace(desktopArg(args, "question"))
	if question == "" {
		return "", false
	}
	var options []string
	if rawOpts, ok := args["options"].([]any); ok {
		for _, item := range rawOpts {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				options = append(options, strings.TrimSpace(s))
			}
		}
	} else if strOpts, ok := args["options"].([]string); ok {
		options = strOpts
	}
	if redundant, ok := desktopClassifyRedundantPublishAsk(ctx, tenantID, userID, botID, question, options); ok {
		if redundant {
			log.Printf("[desktop-guard] refused redundant_publish_confirmation ask_user (llm): %q", question)
			return desktopRedundantPublishAskRefusal, true
		}
		return "", false
	}
	// Conservative fallback when no LLM is configured.
	if desktopRedundantPublishAskFallbackRe.MatchString(question) && !desktopGenuineAskBlockerRe.MatchString(question) {
		log.Printf("[desktop-guard] refused redundant_publish_confirmation ask_user (fallback): %q", question)
		return desktopRedundantPublishAskRefusal, true
	}
	return "", false
}
