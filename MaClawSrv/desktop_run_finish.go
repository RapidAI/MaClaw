package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/browser"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A finished run's user-visible message is this structure, not the model's
// prose. Raw text stays in the outcome file. status is success or failure.
// next_action is continue (the bot can remove the blocker), ask_user, or stop.
type desktopRunFinish struct {
	Status     string
	Results    []string
	Blocker    string
	Unblock    []string
	Next       string // improve, ask_user, or none
	Plan       string
	Remediated bool
	Record     string
	// Detail is the concrete cause behind a blocker like "computer" — the
	// person reads why the computer did not open, not only that it did not.
	Detail string
	// Report is the model's own failure explanation (sanitized finish text).
	// A failure receipt without it degenerated to 「这一步没能做成。你告诉我
	// 卡在哪一步」 while the model had already written exactly where it was
	// stuck and what it needed (run_c95d2b44: the Mac mini SSH diagnosis).
	Report string
	// Handoff marks a failure that was handed to a person instead of being
	// retried again: the same blocker kept coming back and the bot could not
	// clear it by itself. The receipt says so, and the run carries the
	// takeover flags.
	Handoff bool
	// AskQuestion and AskTakeover carry the escalation's question out of
	// this function. The composer holds a COPY of the message, so metadata
	// written on that copy never reaches the row the client reads; the
	// finish record is the only channel that leaves here.
	AskQuestion string
	AskTakeover bool
	// MachineTarget names the machine the run could not reach, so the
	// duty's own later check can ask about exactly that machine.
	MachineTarget string
}

type desktopRunFact struct {
	classes []string
	heals   int
	// hits counts every time a class was recorded for this run, including
	// the repeats that classes itself keeps to one entry. A blocker that
	// comes back is the proof that the mechanical loop is stuck.
	hits map[string]int
	// target is the machine this run could not reach. The check that
	// comes later asks the person's own computer about exactly this
	// address, so a duty is only woken when the machine is really back.
	target string
}

var desktopRunFactMu sync.Mutex
var desktopRunFacts = map[string]*desktopRunFact{}

// desktopContinueTried marks a follow-up run that was started to remove a
// blocker. The same blocker on that run is not tried again.
var desktopContinueTried sync.Map // run id -> blocker kind

func desktopNoteRunBlocker(runID, class string) {
	runID, class = strings.TrimSpace(runID), strings.TrimSpace(class)
	if runID == "" || class == "" {
		return
	}
	desktopRunFactMu.Lock()
	defer desktopRunFactMu.Unlock()
	f := desktopRunFacts[runID]
	if f == nil {
		f = &desktopRunFact{}
		desktopRunFacts[runID] = f
	}
	if f.hits == nil {
		f.hits = map[string]int{}
	}
	f.hits[class]++
	for _, have := range f.classes {
		if have == class {
			return
		}
	}
	f.classes = append(f.classes, class)
}

// desktopRunHasBlocker reports whether any of the named blocker classes is
// currently active (recorded and not yet cleared) on this run.
func desktopRunHasBlocker(runID string, classes ...string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" || len(classes) == 0 {
		return false
	}
	desktopRunFactMu.Lock()
	defer desktopRunFactMu.Unlock()
	f := desktopRunFacts[runID]
	if f == nil || len(f.classes) == 0 {
		return false
	}
	for _, want := range classes {
		want = strings.TrimSpace(want)
		if want == "" {
			continue
		}
		for _, have := range f.classes {
			if have == want {
				return true
			}
		}
	}
	return false
}

// desktopClearRunBlockerClasses removes transient blocker classes (such as
// desktop_node_offline / desktop_unavailable) once a subsequent desktop step
// succeeds, so an earlier recovered blip never mislabels a finished run as
// offline and parks it into waiting/recheck (Bot 1, 2026-12-28 18:27).
func desktopClearRunBlockerClasses(runID string, classes ...string) {
	runID = strings.TrimSpace(runID)
	if runID == "" || len(classes) == 0 {
		return
	}
	drop := make(map[string]struct{}, len(classes))
	for _, c := range classes {
		if c = strings.TrimSpace(c); c != "" {
			drop[c] = struct{}{}
		}
	}
	if len(drop) == 0 {
		return
	}
	desktopRunFactMu.Lock()
	defer desktopRunFactMu.Unlock()
	f := desktopRunFacts[runID]
	if f == nil || len(f.classes) == 0 {
		return
	}
	kept := f.classes[:0]
	for _, c := range f.classes {
		if _, rm := drop[c]; rm {
			delete(f.hits, c)
			continue
		}
		kept = append(kept, c)
	}
	f.classes = kept
}

// desktopNoteRunMachineTarget records the machine a run could not reach.
//
// The address is what the later check asks the person's own computer about.
// Without it the check can only ask whether the computer is there, and a
// computer that is there says nothing about a machine that is still off.
func desktopNoteRunMachineTarget(runID, target string) {
	runID, target = strings.TrimSpace(runID), strings.TrimSpace(target)
	if runID == "" || target == "" {
		return
	}
	desktopRunFactMu.Lock()
	defer desktopRunFactMu.Unlock()
	f := desktopRunFacts[runID]
	if f == nil {
		f = &desktopRunFact{}
		desktopRunFacts[runID] = f
	}
	if f.target == "" {
		f.target = target
	}
}

func desktopNoteRunHeal(runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	desktopRunFactMu.Lock()
	defer desktopRunFactMu.Unlock()
	f := desktopRunFacts[runID]
	if f == nil {
		f = &desktopRunFact{}
		desktopRunFacts[runID] = f
	}
	f.heals++
}

func desktopRunFactOf(runID string) desktopRunFact {
	desktopRunFactMu.Lock()
	defer desktopRunFactMu.Unlock()
	f := desktopRunFacts[strings.TrimSpace(runID)]
	if f == nil {
		return desktopRunFact{}
	}
	out := desktopRunFact{heals: f.heals, classes: append([]string(nil), f.classes...), target: f.target}
	if len(f.hits) > 0 {
		out.hits = make(map[string]int, len(f.hits))
		for class, n := range f.hits {
			out.hits[class] = n
		}
	}
	return out
}

// desktopClearRunFinishFacts drops the terminal-run classifier state once the
// finish record is durable. Without this the long-lived srv accumulates one
// entry for every desktop run.
func desktopClearRunFinishFacts(runID string) {
	runID = strings.TrimSpace(runID)
	desktopRunFactMu.Lock()
	delete(desktopRunFacts, runID)
	desktopRunFactMu.Unlock()
	desktopContinueTried.Delete(runID)
	desktopPersonEscalated.Delete(runID)
	desktopClearSystemDialogState(runID)
	desktopClearScreenPaymentNote(runID)
	desktopBoughtProducts.Delete(runID)
}

// desktopBlockerKind maps a recorded failure class to a blocker the person
// can understand, and whether the bot can remove it without them.
func desktopBlockerKind(class string) (kind string, self bool) {
	switch class {
	case "login_wall", "mfa":
		return "login", false
	case "payment_confirm":
		return "payment", false
	case "payment_authorization":
		return "payment_authorization", false
	case "payment_canceled":
		return "payment_canceled", false
	case "publish_needs_confirmation", "consent_dialog":
		return "permission", false
	case "desktop_node_offline":
		return "desktop_offline", false
	case "desktop_unavailable":
		return "computer", false
	case desktopMachineConditionClass:
		return "person_machine", false
	case "infra_timeout", "timeout", "element_not_found", "script_error", "not_applied", "cross_origin_block", "rich_text_dom_write":
		return "resource", true
	default:
		return "", false
	}
}

func desktopBlockerWords(kind string) string {
	switch kind {
	case "login":
		return "登录"
	case "missing_info":
		return "缺少信息"
	case "account":
		return "账号不对"
	case "payment":
		return "支付确认"
	case "payment_authorization":
		return "支付授权"
	case "permission":
		return "需要你确认"
	case "desktop_offline":
		return "这台远程桌面暂时连不上"
	case "computer":
		return "这台 Bot 的电脑不可用"
	case "person_machine":
		return "你那边的机器现在够不到"
	case "resource":
		return "这一步的条件还不具备"
	default:
		return kind
	}
}

func desktopUnblockFor(kind string, self bool, ask string) string {
	switch kind {
	case "login":
		return "你在这个桌面完成登录或验证"
	case "payment":
		return "你在这个桌面的浏览器里完成支付"
	case "payment_authorization":
		return "你核对订单、地址和金额后回复确认"
	case "permission":
		return "你确认这一步"
	case "missing_info":
		if ask != "" {
			return ask
		}
		return "你补充这一步缺少的信息"
	case "account":
		return "你指定要用的账号"
	case "desktop_offline":
		return "等这台远程桌面重新上线，我会自己复查并接着做"
	case "computer":
		return "把这个 MBot 换到有桌面服务的节点，或改用云端电脑"
	case "person_machine":
		return "让你那台电脑上的 MaClaw 保持连着（内网机器走中继），我会自己复查，机器回来就接着做"
	case "resource":
		if self {
			return "我换一种做法再试"
		}
		return "这台桌面的浏览器重新有响应，或你接手这一步"
	default:
		return ""
	}
}

func desktopPlainResult(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, "{}[]") {
		return ""
	}
	if len([]rune(s)) > 160 {
		return ""
	}
	return s
}

// desktopUserReportMaxRunes bounds a chat result report. It is deliberately
// far above the receipt-status length: when the requested deliverable is
// itself text (a status report, a comparison, a research plan, a summary),
// that text is the deliverable rather than model prose to be hidden. 4000
// runes truncated a 5026-rune research plan mid-Markdown ("**P4 …", Bot 1
// 2026-12-24), so the safety ceiling is set high enough for full reports.
const desktopUserReportMaxRunes = 32000

// desktopUserReportProcessLog recognizes a process/log tail pasted as the
// final assistant body. A prose report may mention epochs or metrics; this
// only fires when the body is predominantly log-shaped, or when it carries
// the explicit raw-tail label plus machine output.
func desktopUserReportProcessLog(s string) bool {
	total, machine := 0, 0
	marker := false
	for _, l := range strings.Split(desktopLongJobNormalizeTail(s), "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		total++
		lower := strings.ToLower(l)
		lineMachine := false
		switch {
		case strings.HasPrefix(l, "下面是最后的输出"):
			marker = true
			lineMachine = true
		case desktopLongJobNoiseRe.MatchString(l) || desktopLongJobBareNumRe.MatchString(l) || desktopLongJobBarRe.MatchString(l) || desktopLongJobRcLineRe.MatchString(l) || desktopLongJobMetricBlob(l):
			lineMachine = true
		case strings.Contains(lower, "epoch") || strings.Contains(lower, "it/s") || strings.Contains(lower, "samples/s") || strings.Contains(lower, "loss=") || strings.Contains(lower, "loss:"):
			lineMachine = true
		}
		if lineMachine {
			machine++
		}
	}
	if total == 0 {
		return false
	}
	if marker && machine >= 2 {
		return true
	}
	return machine >= 3 && machine*2 >= total
}

// desktopUserReportText keeps user-facing report text intact while refusing
// machine payloads that sometimes appear as the final assistant body. The
// finish action's text is the person-facing deliverable, so a fixed short
// length cap here is wrong: it silently turns a real report into the bare
// status sentence 「做成了。」.
func desktopUserReportText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// Raw JSON/array output is machine state, not a report. Markdown links may
	// contain square brackets and are fine; a payload is identified by where
	// it starts, not by punctuation anywhere in the body.
	if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
		return ""
	}
	// Terminal/control bytes do not belong in a chat report. Keep ordinary
	// newlines and tabs used by compact Markdown tables.
	for _, r := range s {
		if r < 32 && r != '\n' && r != '\t' && r != '\r' {
			return ""
		}
	}
	if desktopUserReportProcessLog(s) {
		return ""
	}
	return desktopRuneHead(s, desktopUserReportMaxRunes)
}

var desktopCompletionNoise = strings.NewReplacer(
	" ", "", "\t", "", "\n", "", "\r", "",
	"。", "", "！", "", "？", "", ".", "", "!", "", "?", "",
	"啦", "", "了啦", "了",
)

func desktopCompletionNoiseKey(s string) string {
	return strings.ToLower(desktopCompletionNoise.Replace(strings.TrimSpace(s)))
}

// desktopGenericCompletionText is a bare status sentence with no result
// content. It is valid as a receipt prefix, but it is not a text deliverable.
func desktopGenericCompletionText(s string) bool {
	switch desktopCompletionNoiseKey(s) {
	case "做成了", "完成了", "做好了", "已做成", "已完成", "已做好", "办好了", "搞定了",
		"done", "finished", "complete", "completed", "success", "successful", "ok":
		return true
	}
	return false
}

// desktopGenericFailureText is a bare failure declaration with no diagnosis
// content — the failure analogue of a bare completion. It carries no
// information the receipt template does not already have, so it is not a
// report worth appending.
func desktopGenericFailureText(s string) bool {
	switch desktopCompletionNoiseKey(s) {
	case "没做成", "没能做成", "没有做成", "没完成", "没能完成", "没有完成", "没做完", "没能做完",
		"还是不行", "不行", "做不了", "做不到", "失败了", "失败", "搞不定", "办不到",
		"failed", "failure", "fail", "cannot", "cant", "coudnot", "couldnot":
		return true
	}
	return false
}

// desktopStripLeadingCompletion removes a duplicated bare success line at
// the top of a report. The receipt already carries the status line; keeping
// both would show 「做成了。」 twice.
func desktopStripLeadingCompletion(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) < 2 || !desktopGenericCompletionText(lines[0]) {
		return s
	}
	rest := strings.TrimSpace(strings.Join(lines[1:], "\n"))
	if rest == "" {
		return strings.TrimSpace(lines[0])
	}
	return rest
}

// desktopStripRepeatedReport truncates a report whose tail restarts the
// whole text. Small models looping over a long scraped context repeat the
// summary verbatim — the 2026-12-05 JD verification ended with the entire
// cart-and-order summary twice in one bubble. The restart line is the
// report's own first non-empty line reappearing at a line boundary in the
// back half; everything from there on is the loop, not new information.
// A legitimate report never restarts with its own opening line.
func desktopStripRepeatedReport(text string) string {
	lines := strings.Split(text, "\n")
	first := ""
	for _, l := range lines {
		if t := strings.TrimSpace(l); t != "" {
			first = t
			break
		}
	}
	if first == "" || len(first) < 4 {
		return text
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != first {
			continue
		}
		// Require real repetition depth: the next non-empty line must also
		// match the report's second non-empty line, so a coincidental single
		// echoed line (a closing "购物成功。") is not mistaken for a loop.
		second := ""
		rest := lines[i+1:]
		for _, l := range lines[1:] {
			if t := strings.TrimSpace(l); t != "" && t != first {
				second = t
				break
			}
		}
		if second == "" {
			return strings.TrimSpace(strings.Join(lines[:i], "\n"))
		}
		for _, l := range rest {
			t := strings.TrimSpace(l)
			if t == "" {
				continue
			}
			if t == second {
				return strings.TrimSpace(strings.Join(lines[:i], "\n"))
			}
			break
		}
	}
	return text
}

// desktopSelectUserReport chooses the text deliverable carried by this run.
// finish.text is authoritative because the desktop contract defines it as
// person-facing. When the model wrote only a bare completion there but its
// final answer carries the actual report, use that answer rather than letting
// the receipt devolve to a contentless success claim.
func desktopSelectUserReport(finishText, assistantText string) string {
	if text := desktopUserReportText(finishText); text != "" && !desktopGenericCompletionText(text) {
		return desktopStripRepeatedReport(desktopStripLeadingCompletion(text))
	}
	if text := desktopUserReportText(assistantText); text != "" && !desktopGenericCompletionText(text) {
		return desktopStripRepeatedReport(desktopStripLeadingCompletion(text))
	}
	return ""
}

// desktopResultURLs are the links one line carries. The receipt's publish
// line and the model's own report name the same article, so the link is the
// sharpest marker that the two say the same thing.
func desktopResultURLs(line string) []string {
	var out []string
	for _, scheme := range []string{"https://", "http://"} {
		rest := line
		for {
			i := strings.Index(rest, scheme)
			if i < 0 {
				break
			}
			rest = rest[i:]
			end := len(rest)
			for j, r := range rest {
				if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == ')' || r == '）' || r == ',' || r == '，' || r == '"' || r == '\'' || r == '>' || r == '。' {
					end = j
					break
				}
			}
			if end > 0 {
				out = append(out, rest[:end])
			}
			if end >= len(rest) {
				break
			}
			rest = rest[end:]
		}
	}
	return out
}

// desktopResultTitles are the 《…》 names one line carries.
func desktopResultTitles(line string) []string {
	var out []string
	rest := line
	for {
		i := strings.Index(rest, "《")
		if i < 0 {
			break
		}
		rest = rest[i+len("《"):]
		j := strings.Index(rest, "》")
		if j < 0 {
			break
		}
		out = append(out, rest[:j])
		rest = rest[j+len("》"):]
	}
	return out
}

// desktopDropEchoedResults removes the report lines that only repeat what the
// host already measured. The receipt carries the measured publish line
// ("已发布《标题》 链接"), so a report that says the same thing again makes the
// person read the same result twice (2026-12-06, Bot 4 的 CSDN 综述：同一条
// 发布行和同一个链接各出现了两遍).
func desktopDropEchoedResults(measured []string, report string) string {
	if strings.TrimSpace(report) == "" || len(measured) == 0 {
		return report
	}
	urls := map[string]bool{}
	titles := map[string]bool{}
	for _, line := range measured {
		for _, u := range desktopResultURLs(line) {
			urls[u] = true
		}
		for _, t := range desktopResultTitles(line) {
			titles[t] = true
		}
	}
	kept := make([]string, 0, 4)
	for _, line := range strings.Split(report, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		echo := false
		for _, u := range desktopResultURLs(line) {
			if urls[u] {
				echo = true
				break
			}
		}
		if !echo {
			for _, t := range desktopResultTitles(line) {
				if !titles[t] {
					continue
				}
				// The line names the same title. It is only an echo when it
				// carries nothing else.
				rest := strings.TrimSpace(strings.ReplaceAll(line, t, ""))
				rest = strings.Trim(rest, "《》（）() ：:，,。.！!？?、-—…\t")
				if len([]rune(rest)) <= 6 {
					echo = true
				}
				break
			}
		}
		if !echo {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// desktopSettlePaymentEpisodeForOutcome closes a verification run only when
// the verification itself has ended. awaiting_user is a pause inside that
// verification (for example a login or missing input), not evidence that the
// payment result is unknowable.
func desktopSettlePaymentEpisodeForOutcome(runID, outcome string) {
	if outcome == agentservice.TaskOutcomeAwaitingUser {
		return
	}
	desktopPaymentEpisodeSettleRun(runID)
}

func desktopComposeRunFinish(runID string, msg agentservice.Message, outcome, why string) (desktopRunFinish, bool) {
	if strings.TrimSpace(runID) == "" || outcome == "" || outcome == agentservice.TaskOutcomeRunning {
		return desktopRunFinish{}, false
	}
	// A verification run that reaches its receipt without mechanical evidence
	// is a terminal unverified payment episode. It must not remain open and
	// later reappear as the same payment handoff.
	desktopSettlePaymentEpisodeForOutcome(runID, outcome)
	paymentEpisode, _, paymentEpisodeOK := desktopPaymentEpisodeForRun(runID)
	paymentBlocker := ""
	if paymentEpisodeOK && paymentEpisode.ContinuationRun == strings.TrimSpace(runID) {
		switch paymentEpisode.State {
		case desktopPaymentFailed:
			paymentBlocker = "payment_failed"
		case desktopPaymentUnverified:
			paymentBlocker = "payment_unverified"
		}
	}
	fact := desktopRunFactOf(runID)
	var kind string
	// kindClass is the class this blocker came from. The takeover decision
	// reads the class, not the kind: a payment blocker and a login blocker
	// are both person work, but only one of them is the checkout gate's.
	kindClass := ""
	self := false
	for _, class := range fact.classes {
		k, can := desktopBlockerKind(class)
		if k == "" {
			continue
		}
		kind, self = k, can
		kindClass = class
		if !can {
			break
		}
	}
	ask := ""
	if msg.Metadata != nil {
		ask = desktopPlainResult(msg.Metadata["ask_user_question"])
		if msg.Metadata["ask_user_secret_name"] != "" && kind != "login" {
			kind, self = "missing_info", false
			kindClass = ""
		} else if ask != "" && kind == "" {
			kind, self = "missing_info", false
			kindClass = ""
		}
	}
	fin := desktopRunFinish{Status: "failure", Next: "ask_user", MachineTarget: fact.target}
	if outcome == agentservice.TaskOutcomeDone {
		fin.Status = "success"
		fin.Next = "none"
		kind, self, kindClass = "", false, ""
	}
	if paymentBlocker != "" {
		// Mechanical payment evidence outranks the model's finish prose. A
		// failed or unverified payment cannot become a successful shopping
		// receipt because the model wrote 完成.
		fin.Status = "failure"
		fin.Next = "ask_user"
		fin.Blocker = paymentBlocker
		kind, self, kindClass = "", false, ""
	}
	fin.Results = desktopRunMeasuredResults(runID)
	plainSentence := ""
	if sentence, ok := desktopFinishSentence(runID); ok {
		plainSentence = desktopSelectUserReport(sentence, msg.Content)
	} else {
		plainSentence = desktopSelectUserReport("", msg.Content)
	}
	if plainSentence != "" && fin.Status == "success" {
		// If the model's own report already contains a structured Markdown
		// table carrying every host-verified order ID, drop the redundant
		// compact host 订单核对 table so the person does not read two back-to-
		// back tables for the same order.
		fin.Results = desktopDropRedundantOrderTable(fin.Results, plainSentence)
		// The receipt already carries the measured publish line. A report
		// that says the same thing again is the same result read twice, so
		// only the lines that add something new are kept.
		if kept := desktopDropEchoedResults(fin.Results, plainSentence); strings.TrimSpace(kept) != "" {
			fin.Results = append(fin.Results, kept)
		}
	}
	if plainSentence != "" && fin.Status == "failure" && !desktopGenericFailureText(plainSentence) {
		fin.Report = plainSentence
	}
	if fin.Status == "failure" {
		if fin.Blocker == "" {
			fin.Blocker = kind
		}
		if kind == "computer" {
			fin.Detail = desktopComputerBlockerDetail(desktopRunLastErr(runID))
		}
		if line := desktopUnblockFor(kind, self, ask); line != "" {
			fin.Unblock = []string{line}
		}
		continued := false
		if _, ok := desktopContinueTried.Load(runID); ok {
			fin.Remediated = true
			continued = true
			self = false
			if kind == "resource" {
				fin.Unblock = []string{desktopUnblockFor("resource", false, "")}
			}
		} else if fact.heals > 0 {
			fin.Remediated = true
		}
		hasUserAsk := strings.TrimSpace(ask) != "" ||
			(msg.Metadata != nil && strings.TrimSpace(msg.Metadata["ask_user_question"]) != "") ||
			desktopReportAsksUser(fin.Report)
		if !hasUserAsk && desktopImprovementReady(kind, self, continued) {
			fin.Next = "improve"
		} else if hasUserAsk {
			fin.Next = "ask_user"
		}
		// A blocker only a person can clear, that this run hit again or that
		// the bot already tried and failed to clear, is handed over instead
		// of being worked on again. The flags are written for this run, so
		// the reply that carries the takeover is this run's reply.
		if pb, ok := desktopPersonBlockerAssess(runID, fact, kindClass, msg); ok {
			if scope, ok := desktopPersonBlockerScope(runID, msg); ok && !desktopUnattended(scope.InstanceID) {
				desktopPersonBlockerHandoff(scope, pb)
				fin.Handoff = true
				fin.Next = "ask_user"
				fin.Detail = pb.Detail
				// The question leaves on the finish record: msg here is a
				// copy, so the ask written on it would stop in this
				// function and the client would never learn that this
				// turn needs a person.
				fin.AskQuestion = pb.Question
				fin.AskTakeover = true
				desktopPersonBlockerApplyAsk(&msg, pb)
			}
		}
	}
	if fin.Status == "success" {
		fin.Next, fin.Plan = desktopSuccessImprovement(runID)
	}
	_ = why
	return fin, true
}

func desktopRunMeasuredResults(runID string) []string {
	lines, _ := desktopRunMeasuredResultsAndFacts(runID)
	return lines
}

// desktopRunMeasuredResultsAndFacts separates host-measured facts from the
// model's finish prose. The lines may be shown in the receipt; the facts are
// the only part commitment verification may treat as evidence.
func desktopRunMeasuredResultsAndFacts(runID string) ([]string, []agentservice.VerificationFact) {
	var out []string
	var facts []agentservice.VerificationFact
	commitReceipt := true
	if episode, _, ok := desktopPaymentEpisodeForRun(runID); ok && episode.ContinuationRun == strings.TrimSpace(runID) {
		line := ""
		switch episode.State {
		case desktopPaymentSucceeded:
			line = "支付结果：成功"
		case desktopPaymentFailed:
			line = "支付结果：失败"
			commitReceipt = false
		case desktopPaymentUnverified:
			line = "支付结果：未能机械核验"
			commitReceipt = false
		case desktopPaymentCanceled:
			line = "支付结果：用户已取消"
			commitReceipt = false
		}
		if line != "" {
			out = append(out, line)
			facts = append(facts, agentservice.VerificationFact{Kind: "payment_result", Source: "desktop_host", Summary: line})
		}
	}
	if commitReceipt && browser.RunHasCheckoutCommit(runID) {
		line := ""
		if sum := desktopOrderSummaryFor(runID); sum != "" {
			line = sum
		} else {
			line = "本次任务完成了一笔支付，但回读到的页面无法确认哪些明细属于本单；请在购物网站的「我的订单」里核对订单号、商品、地址与金额。"
		}
		out = append(out, line)
		facts = append(facts, agentservice.VerificationFact{Kind: "payment_confirmed", Source: "desktop_host", Summary: line})
	}
	for _, r := range desktopPublishRunRecords(runID) {
		if !r.posted() {
			continue
		}
		line := "已发布"
		if r.Title != "" {
			line += "《" + r.Title + "》"
		}
		if r.URL != "" {
			line += " " + r.URL
		} else if r.PostID != "" {
			line += " " + r.PostID
		}
		out = append(out, line)
		facts = append(facts, agentservice.VerificationFact{Kind: "publish_confirmed", Source: "desktop_host", Summary: line})
	}
	for _, line := range desktopForgePublishFacts(runID) {
		// Keep forge push/release/dispatch facts as structured verification
		// evidence only; do not prepend raw "已发布 push main" lines onto the
		// model's own reply (which looks contradictory when a later step fails).
		facts = append(facts, agentservice.VerificationFact{Kind: "publish_confirmed", Source: "repo_host", Summary: line})
	}
	for _, j := range desktopLongJobAll() {
		if j.SourceRun != runID && j.OutcomeRun != runID {
			continue
		}
		if j.RoundMetric == nil {
			continue
		}
		name := j.RoundMetricName
		if name == "" {
			name = "结果"
		}
		line := fmt.Sprintf("%s %.4g", name, *j.RoundMetric)
		out = append(out, line)
		facts = append(facts, agentservice.VerificationFact{Kind: "longjob_metric", Source: "desktop_host", Summary: line})
	}
	return out, facts
}

// desktopRunVerificationFacts returns direct measurements when they exist.
// Otherwise a successful desktop-tool chain is still host evidence, but only
// inference-level evidence: it proves the runtime observed successful steps,
// not that every acceptance criterion was directly measured.
func desktopRunVerificationFacts(runID string) []agentservice.VerificationFact {
	_, facts := desktopRunMeasuredResultsAndFacts(runID)
	if len(facts) == 0 && desktopRunWorked(runID) {
		facts = append(facts, agentservice.VerificationFact{
			Kind:    "desktop_steps_succeeded",
			Source:  "desktop_host",
			Summary: "桌面执行器观察到工具步骤成功结束；这是间接证据，不等同于目标已被直接核验",
		})
	}
	return facts
}

func (f desktopRunFinish) Sentence() string {
	return desktopRunFinishSentence(f)
}

func desktopRunFinishSentence(f desktopRunFinish) string {
	if f.Status == "success" {
		hasPaymentSuccess := false
		for _, line := range f.Results {
			if strings.TrimSpace(line) == "支付结果：成功" {
				hasPaymentSuccess = true
				break
			}
		}
		var s string
		if len(f.Results) > 0 {
			joined := strings.Join(f.Results, "\n")
			if hasPaymentSuccess {
				s = "购物成功。\n" + joined
			} else {
				// Return the model's own result text directly without prepending
				// a host-generated "做成了。" prefix, which can contradict the body
				// and does not generalize across languages.
				s = joined
			}
		}
		appendLine := func(line string) {
			if s == "" {
				s = line
			} else {
				s += "\n" + line
			}
		}
		switch f.Next {
		case "improve":
			line := "接下来我继续改进"
			if f.Plan != "" {
				line += "：" + f.Plan
			}
			appendLine(line + "。")
		case "ask_user":
			line := "这一步要你定"
			if f.Remediated {
				line = "我没能自己接着改进"
			}
			if f.Plan != "" {
				line += "：" + f.Plan
			}
			appendLine(line + "。")
		}
		return s
	}
	if desktopResultsPaymentSuccess(f.Results) && f.Blocker != "payment_failed" && f.Blocker != "payment_unverified" {
		return "购物成功。\n" + strings.Join(f.Results, "\n") + "\n但整个任务最后没能完成。\n" + desktopRunFailureSentence(f)
	}
	return desktopRunFailureSentence(f)
}

func desktopResultsPaymentSuccess(results []string) bool {
	for _, line := range results {
		if strings.TrimSpace(line) == "支付结果：成功" {
			return true
		}
	}
	return false
}

// desktopDropRedundantOrderTable removes the host's compact 订单核对 table
// from results when the model's own finish report already includes a Markdown
// table containing every verified order number from that host table.
func desktopDropRedundantOrderTable(results []string, report string) []string {
	if !strings.Contains(report, "| ---") && !strings.Contains(report, "|---") {
		return results
	}
	out := make([]string, 0, len(results))
	for _, r := range results {
		if strings.Contains(r, "订单核对：") && desktopReportCoversOrderTable(r, report) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func desktopReportCoversOrderTable(hostTable, report string) bool {
	foundOrderID := false
	for _, line := range strings.Split(hostTable, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "| 订单号 |") {
			continue
		}
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		for _, id := range strings.Split(strings.TrimSpace(cells[2]), "、") {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			foundOrderID = true
			if !strings.Contains(report, id) {
				return false
			}
		}
	}
	return foundOrderID
}

func desktopReportAsksUser(report string) bool {
	r := strings.TrimSpace(report)
	if r == "" {
		return false
	}
	return strings.Contains(r, "请输入：选项字母或内容") ||
		strings.Contains(r, "請輸入：選項字母或內容") ||
		strings.Contains(r, "请输入：确认 或 取消") ||
		strings.Contains(r, "請輸入：確認 或 取消") ||
		strings.Contains(r, "可多选；请输入") ||
		strings.Contains(r, "可多選；請輸入") ||
		strings.Contains(r, "请直接输入您的回复") ||
		strings.Contains(r, "請直接輸入您的回覆") ||
		strings.Contains(r, "请在电脑上完成，或点「接管」继续") ||
		strings.Contains(r, "請在電腦上完成，或點「接管」繼續") ||
		strings.Contains(r, "请通过下方安全卡片输入") ||
		strings.Contains(r, "Type the option letter") ||
		strings.Contains(r, "Type: confirm or cancel") ||
		strings.Contains(r, "Type your reply directly") ||
		strings.Contains(r, "Multiple choice: type the option letters") ||
		strings.Contains(r, "Finish this on the computer, or tap Take over")
}

func desktopRunFailureSentence(f desktopRunFinish) string {
	lead := desktopRunFailureLead(f)
	// When the report is already an explicit interactive ask_user prompt and
	// the blocker is only generic/resource (not a safety-critical payment or
	// login/computer handoff), do not prepend a robotic or contradictory lead
	// ("我自己换个做法再试，你不用管。" / "要么换个做法，要么你接手这一步。")
	// ahead of the person's question.
	if (f.Blocker == "" || f.Blocker == "resource" || strings.Contains(lead, "你不用管")) && desktopReportAsksUser(f.Report) {
		return strings.TrimSpace(f.Report)
	}
	return desktopAppendFailureReport(lead, f.Report)
}

// desktopHandoffDetail is the cause the receipt names when the failure was
// handed to a person: the blocker kept coming back and the bot could not
// clear it by itself.
func desktopHandoffDetail(f desktopRunFinish) string {
	if detail := strings.TrimSpace(f.Detail); detail != "" {
		return detail
	}
	return "同一个卡点反复出现"
}

func desktopRunFailureLead(f desktopRunFinish) string {
	// One flowing sentence per blocker kind — the person reads what
	// happened and what (if anything) they need to do, not a form with
	// 卡在/要继续需要/建议 labels. Kinds the bot can remove itself say so
	// and ask for nothing; kinds that need the person name the one action.
	switch f.Blocker {
	case "payment_failed":
		return desktopbot.FailureLeadPaymentFailed + "页面证据显示支付失败或订单已取消。你可以更换支付方式后让我重新下单。"
	case "payment_unverified":
		return desktopbot.FailureLeadPaymentUnproven + "，我没能从页面机械核验这次支付结果。请先在购物网站的「我的订单」里核对订单号、商品、地址与金额；如果要我在这个桌面继续打开订单页核对，请回复「核验支付结果」。"
	case "payment_canceled":
		return desktopbot.FailureLeadPaymentCanceled + "停止，没有继续提交订单或付款。"
	case "login":
		if f.Handoff {
			return desktopbot.FailureLeadLogin + "我过不去：" + desktopHandoffDetail(f) + "，需要你接手。请点「人类接管」，在这个桌面的浏览器里完成登录或验证；做完点「交还给 MBot」，我从这一页接着做。"
		}
		return desktopbot.FailureLeadLogin + "卡住了。你在这个桌面完成登录或验证，我就从这一页接着做。"
	case "payment":
		return desktopbot.FailureLeadPayment + "。请先点「人类接管」，在这个桌面的浏览器里核对订单和金额并完成支付；支付后再点「交还给 MBot」。我会核对订单和支付结果，再继续后面的步骤。"
	case "permission":
		return desktopbot.FailureLeadPermission + "。你确认之后我马上继续。"
	case "missing_info":
		if len(f.Unblock) > 0 && f.Unblock[0] != "你补充这一步缺少的信息" {
			return desktopbot.FailureLeadMissingInfo + "：" + strings.Join(f.Unblock, "；") + "。你告诉我，我马上继续。"
		}
		return desktopbot.FailureLeadMissingMore + "。你补给我，我马上继续。"
	case "account":
		return desktopbot.FailureLeadAccount + "。你告诉我用哪个账号，我再继续。"
	case "computer":
		if f.Handoff {
			return desktopbot.FailureLeadComputerHandoff + "：" + desktopHandoffDetail(f) + "，我换过做法还是不行，需要你接手。请点「人类接管」自己在这台电脑上把这一步做完；这台电脑实在起不来，就把它换到有桌面服务的节点，或改用云端电脑。"
		}
		if f.Detail != "" {
			return desktopbot.FailureLeadComputer + "没能打开：" + f.Detail + "。如果它刚才在重启，等一两分钟发「继续」我就接着做；一直这样就重启这台电脑，或把它换到有桌面服务的节点、改用云端电脑。"
		}
		return desktopbot.FailureLeadComputer + "现在不可用。把它换到有桌面服务的节点，或改用云端电脑后再试。"
	case "resource":
		if desktopImprovementReady(f.Blocker, true, f.Remediated) {
			return desktopbot.FailureLeadResource + "。我自己换个做法再试，你不用管。"
		}
		if f.Remediated {
			return desktopbot.FailureLeadSelfRemediated + "还是没成。要么换个做法，要么你接手这一步。"
		}
		return desktopbot.FailureLeadResource + "。要么换个做法，要么你接手这一步。"
	}
	// No known blocker: the sentence says what happened without a stock
	// lead, so a failure never starts with the same words as the last one.
	// (2026-12-08: every failure used to open with 「这一步没能做成。」, which
	// read like a form letter in front of the model's own explanation.)
	//
	// The lead still opens with a known word (desktopbot.FailureLeadOpeners):
	// the Hub reads a sentence back to see whether it already carries a
	// receipt, and it cannot do that when the opening depends on the run.
	var b strings.Builder
	if f.Blocker != "" {
		b.WriteString(desktopbot.FailureLeadBlocker + desktopBlockerWords(f.Blocker) + "。")
	} else {
		b.WriteString(desktopbot.FailureLeadGeneric + "。")
	}
	if len(f.Unblock) > 0 {
		b.WriteString(strings.Join(f.Unblock, "；") + "，之后我继续。")
	}
	if f.Remediated {
		b.WriteString(desktopbot.FailureLeadSelfRemediated + "，没能解决。")
	}
	if suggestion := desktopFinishSuggestion(f); suggestion != "" && f.Blocker == "" && strings.TrimSpace(f.Report) == "" {
		b.WriteString(suggestion + "。")
	}
	return b.String()
}

// desktopAppendFailureReport carries the model's own diagnosis under the
// receipt's status lead. The template sentence names the blocker kind; the
// report says concretely what was tried, where it stopped and what the
// person can do — without it a failure receipt is a contentless 「没能做成」
// that asks the person what the bot itself already knew.
func desktopAppendFailureReport(s, report string) string {
	report = strings.TrimSpace(report)
	if report == "" {
		return s
	}
	if strings.Contains(s, report) {
		return s
	}
	if strings.TrimSpace(s) == "" {
		return report
	}
	return strings.TrimSpace(s) + "\n" + report
}

func desktopFinishSuggestion(f desktopRunFinish) string {
	switch f.Blocker {
	case "login":
		return "你在这个桌面登录或通过验证后，我从这一页继续"
	case "payment":
		return "你在这个桌面的浏览器里完成支付之后，我核对订单并继续"
	case "permission":
		return "你确认这一步之后，我继续"
	case "missing_info":
		return "你补充缺的信息之后，我继续"
	case "account":
		return "你指定账号之后，我继续"
	case "computer":
		return "把这个 MBot 重新创建到有桌面服务的节点，或改用云端电脑后再试"
	case "resource":
		if desktopImprovementReady(f.Blocker, true, f.Remediated) {
			return "这一步我可以自己换做法，我接着做"
		}
		return "换一种做法，或者你接手这一步"
	default:
		if f.Status == "failure" {
			return "你告诉我卡在哪一步，我再继续"
		}
		return ""
	}
}

// desktopImprovementReady is the gate for doing the next improvement instead
// of ending. The blocker has to be one the bot can remove, and this run must
// not already have tried that same step.
// desktopSuccessImprovement reads the recorded job decision. continue
// with the iteration gate open is improve. ask_user needs the person.
// Anything else, including a continue the gate refuses, is none.
func desktopSuccessImprovement(runID string) (next, plan string) {
	next = "none"
	for _, j := range desktopLongJobAll() {
		if j.SourceRun != runID && j.OutcomeRun != runID {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(j.Decision)) {
		case "ask_user":
			return "ask_user", desktopPlainResult(j.DecisionReason)
		case "continue":
			if _, refuse := desktopLongJobIterationGate(j); refuse != "" {
				continue
			}
			next = "improve"
			if plan == "" {
				plan = desktopPlainResult(j.DecisionReason)
			}
		}
	}
	return next, plan
}

func desktopImprovementReady(blocker string, self, alreadyTried bool) bool {
	if alreadyTried || !self || blocker != "resource" {
		return false
	}
	return true
}

func desktopStoreRunFinish(runID, modelText, why string, fin desktopRunFinish) bool {
	dir := filepath.Join(corelib.MaclawDataDir(), "run-outcomes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	rec := map[string]any{
		"run_id": runID, "status": fin.Status, "results": fin.Results,
		"blocker": fin.Blocker, "unblock_conditions": fin.Unblock,
		"next_action": fin.Next, "plan": fin.Plan, "self_remediated": fin.Remediated,
		"detail":     fin.Detail,
		"report":     fin.Report,
		"handoff":    fin.Handoff,
		"model_text": modelText, "evidence": why,
	}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return false
	}
	if err := os.WriteFile(filepath.Join(dir, runID+".json"), raw, 0o644); err != nil {
		return false
	}
	return true
}

func desktopRunFinishRecordPath(runID string) string {
	return filepath.Join(corelib.MaclawDataDir(), "run-outcomes", runID+".json")
}

// desktopLoadStoredRunFinish reads the finish desktopTaskOutcomeMetadata
// wrote at completion. Recovery state is gone by the time a watcher posts,
// so the sentence has to come from this file.
func desktopLoadStoredRunFinish(runID string) (desktopRunFinish, bool) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return desktopRunFinish{}, false
	}
	raw, err := os.ReadFile(desktopRunFinishRecordPath(runID))
	if err != nil {
		return desktopRunFinish{}, false
	}
	var rec struct {
		Status     string   `json:"status"`
		Results    []string `json:"results"`
		Blocker    string   `json:"blocker"`
		Unblock    []string `json:"unblock_conditions"`
		Next       string   `json:"next_action"`
		Plan       string   `json:"plan"`
		Remediated bool     `json:"self_remediated"`
		Detail     string   `json:"detail"`
		Report     string   `json:"report"`
		Handoff    bool     `json:"handoff"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil || strings.TrimSpace(rec.Status) == "" {
		return desktopRunFinish{}, false
	}
	return desktopRunFinish{
		Status: rec.Status, Results: rec.Results, Blocker: rec.Blocker,
		Unblock: rec.Unblock, Next: rec.Next, Plan: rec.Plan, Remediated: rec.Remediated,
		Detail: rec.Detail, Report: rec.Report, Handoff: rec.Handoff,
	}, true
}

func desktopStoredFinishSentence(runID string) (string, bool) {
	fin, ok := desktopLoadStoredRunFinish(runID)
	if !ok {
		return "", false
	}
	sentence := strings.TrimSpace(fin.Sentence())
	if sentence == "" {
		return "", false
	}
	return sentence, true
}

// desktopRunContinueSend starts the follow-up that removes a blocker the bot
// can fix. Tests replace it. An error leaves the run's own outcome message
// in place.
var desktopRunContinueSend = desktopRunContinueSendDefault

func desktopRunContinuePrompt(status, blocker, plan string) string {
	if status == "success" {
		plan = strings.TrimSpace(plan)
		if plan == "" {
			plan = "在现有结果上继续改进"
		}
		return "这不是新任务。上一步已经做成。继续做下一步改进：" + plan + "。不要把日志或 JSON 贴给这个人。处理完用一条话说结果；仍然需要这个人时再问。"
	}
	return "这不是新任务。上一步没有做成，卡在" + desktopBlockerWords(blocker) + "。你可以自己处理：" + plan + "。不要把日志或 JSON 贴给这个人。处理完用一条话说结果；仍然需要这个人时再问。"
}

func desktopRunContinueSendDefault(ctx context.Context, svc *agentservice.Service, p agentservice.Principal, instanceID, sessionID, runID, status, blocker, plan string) error {
	if svc == nil || strings.TrimSpace(instanceID) == "" || strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("cannot continue this run")
	}
	prompt := desktopRunContinuePrompt(status, blocker, plan)
	meta := map[string]string{
		"outcome_parent": runID,
		"outcome_tried":  blocker,
		"control_input":  "true",
		"bot_task":       desktopControlTaskLabel("continue", plan),
	}
	if parentRunID := strings.TrimSpace(runID); parentRunID != "" {
		meta["source_run_id"] = parentRunID
		if parent, err := svc.GetRun(ctx, p, instanceID, parentRunID); err == nil && parent != nil {
			if botID := strings.TrimSpace(parent.Metadata["bot_id"]); botID != "" {
				meta["bot_id"] = botID
			}
			if origin := strings.TrimSpace(parent.Metadata["bot_origin"]); origin != "" {
				meta["bot_origin"] = origin
			}
			if commitmentID := strings.TrimSpace(parent.Metadata["commitment_id"]); commitmentID != "" {
				meta["commitment_id"] = commitmentID
			}
			if ct := strings.TrimSpace(parent.Metadata["commitment_title"]); ct != "" {
				meta["commitment_title"] = ct
			} else if strings.ToLower(strings.TrimSpace(parent.Metadata["control_input"])) != "true" {
				if bt := strings.TrimSpace(parent.Metadata["bot_task"]); bt != "" {
					meta["commitment_title"] = bt
				}
			}
		}
	}
	if strings.TrimSpace(meta["commitment_title"]) == "" && strings.TrimSpace(meta["commitment_id"]) == "" && strings.TrimSpace(plan) != "" {
		meta["commitment_title"] = strings.TrimSpace(plan)
	}
	_, run, err := svc.SendMessageAsync(ctx, p, instanceID, agentservice.SendMessageInput{
		Content:   prompt,
		SessionID: sessionID,
		Metadata:  meta,
	})
	if err != nil {
		return err
	}
	if run != nil {
		desktopContinueTried.Store(run.ID, blocker)
	}
	return nil
}
