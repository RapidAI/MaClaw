package main

import (
	"regexp"
	"strings"
	"sync"
	"time"
)

// The host's own reasons for stopping a desktop step.
//
// A refusal reaches the model as a tool error, and the model is free to
// summarize it in its own words. That summary used to become the host's
// own account of what happened: the request_takeover tool's reason was
// stored as the attention line the person reads, and the model's sentence
// ("本机桌面工具本轮被限制，无法继续执行命令") became the run's
// conclusion — while the host knew the real cause all along (the person
// was using the bot's desktop).
//
// So the cause is a closed code written by the host, and the sentence the
// person reads is the host's own sentence. The model's words stay in the
// human channel (the takeover note) and never become the host's account.
const (
	desktopReasonPersonBusy      = "person_busy"
	desktopReasonTakeoverPending = "takeover_pending"
	desktopReasonRouteSubset     = "route_subset"
	desktopReasonBudgetSpent     = "budget_spent"
	desktopReasonLoginWall       = "login_wall"
)

// desktopReasonCodes is the closed set of causes. Nothing outside it may
// reach the person as the host's account of why a step stopped.
var desktopReasonCodes = map[string]bool{
	desktopReasonPersonBusy:      true,
	desktopReasonTakeoverPending: true,
	desktopReasonRouteSubset:     true,
	desktopReasonBudgetSpent:     true,
	desktopReasonLoginWall:       true,
}

// desktopReasonSentence is the host's own account of a cause, in the
// person's language. It is written here, never by the model.
func desktopReasonSentence(code string) string {
	switch code {
	case desktopReasonPersonBusy:
		return "看到你正在操作桌面，我先暂停一下，等你用完我再接着处理。"
	case desktopReasonTakeoverPending:
		return "桌面控制权已经交给你了，处理完点一下交还，我立刻接着往下做。"
	case desktopReasonRouteSubset:
		return "这一轮暂时无法操作桌面，稍后重试或告诉我你想怎么处理。"
	case desktopReasonBudgetSpent:
		return "这一轮操作次数已到上限，我先停在当前进度，说一声我继续。"
	case desktopReasonLoginWall:
		return "这边需要登录或验证一下，麻烦在浏览器里操作下，完成后我继续。"
	default:
		return ""
	}
}

// desktopReasonRecord is the cause the host recorded for one run.
type desktopReasonRecord struct {
	Code   string
	Detail string
	At     time.Time
}

// desktopReasonByRun keeps the cause of every run that hit one. The
// record is the host's own memory of why the step stopped: the model's
// summary of the same event never overwrites it.
var desktopReasonByRun sync.Map // run id -> desktopReasonRecord

// desktopReasonTTL is how long a recorded cause stays readable. A run that
// ended long ago does not need its cause any more, and the srv is a
// long-lived process.
const desktopReasonTTL = 3 * time.Hour

// desktopNoteReasonCode records the cause of a refused step.
func desktopNoteReasonCode(runID, code, detail string) {
	runID = strings.TrimSpace(runID)
	code = strings.TrimSpace(code)
	if runID == "" || !desktopReasonCodes[code] {
		return
	}
	desktopPruneReasonCodes()
	desktopReasonByRun.Store(runID, desktopReasonRecord{Code: code, Detail: strings.TrimSpace(detail), At: time.Now()})
}

// desktopReasonCodeOf is the cause the host recorded for a run.
func desktopReasonCodeOf(runID string) (code, detail string) {
	v, ok := desktopReasonByRun.Load(strings.TrimSpace(runID))
	if !ok {
		return "", ""
	}
	r, _ := v.(desktopReasonRecord)
	return r.Code, r.Detail
}

// desktopClearReasonCode drops the record with the run's other facts.
func desktopClearReasonCode(runID string) {
	desktopReasonByRun.Delete(strings.TrimSpace(runID))
}

// desktopStopCauseForRun is the host's account of why this run's desktop
// step stopped, and whether it still stops the turn.
//
// The loop must not keep a turn open on the model's wording when the host
// knows the cause: a person at the keyboard, a pending takeover, a spent
// budget and a login wall all need the person, not another model step
// (Bot 1, 2026-12-10). A route subset is not one of them: the tool was
// simply not offered this turn, and re-listing it is exactly what the
// loop's continuation does.
func desktopStopCauseForRun(runID string) (string, bool) {
	code, _ := desktopReasonCodeOf(runID)
	switch code {
	case desktopReasonPersonBusy, desktopReasonTakeoverPending, desktopReasonBudgetSpent, desktopReasonLoginWall:
		return code, true
	}
	return "", false
}

// desktopClearReasonCodeIf drops the recorded cause when it is the one the
// host just observed to be over. The record must not outlive the block it
// describes: a cause that stayed after the person left the desktop would
// keep the loop from continuing on a later, unrelated failure.
func desktopClearReasonCodeIf(runID, code string) {
	runID = strings.TrimSpace(runID)
	code = strings.TrimSpace(code)
	if runID == "" || code == "" {
		return
	}
	if current, _ := desktopReasonCodeOf(runID); current != code {
		return
	}
	desktopReasonByRun.Delete(runID)
}

// desktopReasonPruneMu guards the sweep below, and desktopReasonPrunedAt
// is when it last ran. The sweep walks every recorded cause, so it does not
// run on every refusal: once a minute is plenty for a three hour window.
var (
	desktopReasonPruneMu  sync.Mutex
	desktopReasonPrunedAt time.Time
)

// desktopPruneReasonCodes drops the causes of runs that ended long ago.
func desktopPruneReasonCodes() {
	desktopReasonPruneMu.Lock()
	defer desktopReasonPruneMu.Unlock()
	now := time.Now()
	if now.Sub(desktopReasonPrunedAt) < time.Minute {
		return
	}
	desktopReasonPrunedAt = now
	desktopReasonByRun.Range(func(key, value any) bool {
		r, _ := value.(desktopReasonRecord)
		if now.Sub(r.At) > desktopReasonTTL {
			desktopReasonByRun.Delete(key)
		}
		return true
	})
}

// desktopCause is a cause as the model's own text names it. It is not the
// host's code: it is what the model believes happened, and it is compared
// with the host's code to catch a wrong account.
type desktopCause string

const (
	desktopCauseNone           desktopCause = ""
	desktopCauseToolRestricted desktopCause = "tool_restricted"
	desktopCausePersonBusy     desktopCause = "person_busy"
	desktopCauseRouteSubset    desktopCause = "route_subset"
	desktopCauseBudgetSpent    desktopCause = "budget_spent"
	desktopCauseLoginWall      desktopCause = "login_wall"
)

// The words that name a cause. They are the model's own words, read
// against the host's codes: "工具被限制" is the model's guess, "额度用完"
// and "你在用这个桌面" are causes the host itself knows.
var (
	// A claim is a claim about the blocked thing itself. The patterns keep
	// the subject and the restriction close together, because a sentence
	// may name both without claiming anything: "桌面没法截图，我换用页面
	// 脚本读内容" reports a screenshot failure, it does not say the tools
	// are restricted.
	desktopCauseToolClaim   = regexp.MustCompile(`(?i)(工具|命令|脚本|tool|command)[^。！？\n]{0,12}(被限制|受限|不可用|被禁用|被拦|被关掉)|(工具|命令|脚本|tool|command)[^。！？\n]{0,4}(没法|无法|不能)(再)?(执行|运行|调用|用|跑|做)|本轮[^。！？\n]{0,10}(被限制|受限|不可用)`)
	desktopCauseBudgetClaim = regexp.MustCompile(`(?i)(额度|配额|余额|限额|预算|quota|credit)[^。！？\n]{0,8}(耗尽|用完|用尽|用光|超限|上限|不够|已满|exhausted|spent)`)
	desktopCauseRouteClaim  = regexp.MustCompile(`(?i)不在本轮|本轮路由|本轮不可用|这轮没有(这个)?工具|这一轮可用工具里没有|没有列入|没列进|工具清单`)
	// A report that the wall is already past is not a claim that it is
	// there: 「账号已经登录好了，我接着做」 is the other way round.
	desktopCauseDoneWords  = []string{"已经登录", "已登录", "登录成功", "登录好了", "扫码成功", "已通过扫码"}
	desktopCauseLoginClaim = regexp.MustCompile(`(?i)(要|需要|请|去|还没|未)登录|登录(不上|失败|墙)|验证码|人机验证|扫码登录|需要扫码|请扫码|二维码登录|\bmfa\b`)
	// The person words are the host's own refusal sentences: the model
	// repeats them when it tells the person why it stopped.
	desktopCausePersonWords = []string{
		"用户正在接管这个桌面", "用户刚刚在这个桌面上输入", "你正在用这个桌面", "你在用这个桌面",
		"你正在操作这个桌面", "你在操作这个桌面", "人正在用这个桌面", "你占着这个桌面",
	}
)

// desktopContainsAny reports whether a text carries one of the words.
func desktopContainsAny(text string, words []string) bool {
	t := strings.ToLower(text)
	for _, w := range words {
		if w == "" {
			continue
		}
		if strings.Contains(t, strings.ToLower(w)) {
			return true
		}
	}
	return false
}

// desktopCauseOf reads the cause a piece of text names. A text that names
// no cause names none: the host's own account is only replaced where the
// model actually made a claim.
func desktopCauseOf(text string) desktopCause {
	t := strings.TrimSpace(text)
	if t == "" {
		return desktopCauseNone
	}
	switch {
	case desktopContainsAny(t, desktopCausePersonWords):
		return desktopCausePersonBusy
	case desktopCauseBudgetClaim.MatchString(t):
		return desktopCauseBudgetSpent
	case desktopCauseRouteClaim.MatchString(t):
		return desktopCauseRouteSubset
	case desktopCauseLoginClaim.MatchString(t) && !desktopContainsAny(t, desktopCauseDoneWords):
		return desktopCauseLoginWall
	case desktopCauseToolClaim.MatchString(t):
		return desktopCauseToolRestricted
	default:
		return desktopCauseNone
	}
}

// desktopCauseMatchesCode reports whether the model's claim and the host's
// code are about the same thing.
//
// tool_restricted matches nothing: the host has no "the tool is restricted"
// cause. A model that claims the tools are restricted is always wrong
// about the cause — the host knows why the step stopped, and it is never
// that.
func desktopCauseMatchesCode(claim desktopCause, code string) bool {
	switch claim {
	case desktopCausePersonBusy:
		return code == desktopReasonPersonBusy || code == desktopReasonTakeoverPending
	case desktopCauseRouteSubset:
		return code == desktopReasonRouteSubset
	case desktopCauseBudgetSpent:
		return code == desktopReasonBudgetSpent
	case desktopCauseLoginWall:
		return code == desktopReasonLoginWall
	default:
		return false
	}
}

// desktopReasonNextSentence splits off the first sentence of a text.
func desktopReasonNextSentence(text string) (sentence, rest string) {
	for i, r := range text {
		switch r {
		case '。', '！', '!', '？', '?', '\n':
			return text[:i+len(string(r))], text[i+len(string(r)):]
		}
	}
	return text, ""
}

// desktopReasonRewriteDelivery replaces the model's own account of a cause
// with the host's where the two disagree.
//
// The run's delivery is the one place a wrong cause becomes the person's
// understanding of what happened: "桌面工具本轮被限制，没法再跑核验命令"
// told the person the tools were restricted, while the host knew the
// person was using the desktop (Bot 1, 2026-12-10). The sentence that
// names a cause the host did not record is replaced with the host's own
// sentence; every other sentence stays, because it may carry the truth
// about what was done.
func desktopReasonRewriteDelivery(runID, text string) string {
	code, _ := desktopReasonCodeOf(runID)
	host := desktopReasonSentence(code)
	if host == "" || strings.TrimSpace(text) == "" {
		return text
	}
	var b strings.Builder
	rest := text
	for rest != "" {
		seg, tail := desktopReasonNextSentence(rest)
		claim := desktopCauseOf(seg)
		if claim != desktopCauseNone && !desktopCauseMatchesCode(claim, code) {
			b.WriteString(host)
		} else {
			b.WriteString(seg)
		}
		rest = tail
	}
	return b.String()
}

// The words that name what a takeover request is about. The class is the
// host's own reading of what the person has to do.
var (
	desktopTakeoverPaymentWords  = []string{"支付", "付款", "付钱", "收银", "下单", "支付密码", "payment", "pay now", "paypal"}
	desktopTakeoverCaptchaWords  = []string{"验证码", "人机验证", "滑块", "captcha"}
	desktopTakeoverQRWords       = []string{"扫码", "二维码"}
	desktopTakeoverMFAWords      = []string{"mfa", "二次验证", "动态口令", "动态密码", "双因素"}
	desktopTakeoverLoginWords    = []string{"登录", "登陆", "账号", "sign in", "log in", "signin", "login"}
	desktopTakeoverConsentWords  = []string{"同意授权", "同意条款", "点同意", "勾选同意", "允许访问", "系统弹窗", "权限弹窗", "浏览器弹窗", "access other apps", "local network", "wants to access", "wants to open", "cookie", "consent"}
	desktopAttentionKnownClasses = []string{
		"login_wall", "captcha_widget", "mfa", "login_qr", "payment_confirm",
		"consent_dialog", "computer_takeover", "login",
	}
)

// desktopTakeoverAttentionClass is the class of a takeover request. The
// attention line the person reads is this class, never the model's reason:
// the reason is the model's own account, and the account of a request the
// host understands must be the host's.
func desktopTakeoverAttentionClass(reason string) string {
	t := strings.TrimSpace(reason)
	switch {
	case desktopContainsAny(t, desktopTakeoverPaymentWords):
		return "payment_confirm"
	case desktopContainsAny(t, desktopTakeoverCaptchaWords):
		return "captcha_widget"
	case desktopContainsAny(t, desktopTakeoverQRWords) && !desktopContainsAny(t, desktopCauseDoneWords):
		return "login_qr"
	case desktopContainsAny(t, desktopTakeoverMFAWords):
		return "mfa"
	case desktopContainsAny(t, desktopTakeoverLoginWords) && !desktopContainsAny(t, desktopCauseDoneWords):
		return "login_wall"
	case desktopContainsAny(t, desktopTakeoverConsentWords):
		return "consent_dialog"
	default:
		return "computer_takeover"
	}
}

// desktopAttentionClassKnown reports whether a value is one of the closed
// attention classes the clients know.
func desktopAttentionClassKnown(value string) bool {
	value = strings.TrimSpace(value)
	for _, name := range desktopAttentionKnownClasses {
		if value == name {
			return true
		}
	}
	return false
}

// desktopAttentionValue is what the attention channel carries: a machine
// class the clients know, or the host's own sentence.
//
// The attention line is the host's account of what the person has to do. It
// used to be whatever the model wrote, and that is how a wrong cause became
// the host's voice (Bot 1, 2026-12-10: the model asked for a takeover
// because it believed the desktop tool was restricted, and the host stored
// that sentence as the attention the person read). Free text never enters
// this channel.
func desktopAttentionValue(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ""
	}
	if desktopAttentionClassKnown(reason) {
		return reason
	}
	switch reason {
	case "desktop_unavailable":
		// The bot's computer service is down: there is no screen for the
		// person to take over, so this is a sentence, not a takeover.
		return "这台 Bot 的电脑连不上桌面服务，这一步得你来处理。"
	case desktopMachineConditionClass:
		// A machine that is not there yet: the duty checks it itself, so
		// this is a sentence and not a takeover.
		return "你那边的机器现在够不到，这一步我会自己复查，机器回来了接着做。"
	}
	// A free text reason becomes the host's own reading of what the person
	// has to do.
	return desktopTakeoverAttentionClass(reason)
}
