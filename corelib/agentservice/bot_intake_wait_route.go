package agentservice

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// Deterministic reply routing while a commitment waits.
//
// The decision model still decides ordinary messages, but a reply to an open
// question must not depend on it being reachable. These rules are local,
// exact and run before the classifier:
//
//   - a choice card answer (exact option text, a letter/number, an ordinal or
//     a short yes/no mapped to an offered option) answers that commitment;
//   - a self-checking wait (desktop busy, machine away) is resumed when the
//     person says it is done / retry now;
//   - a clear answer to an open question is scored by keyword overlap and
//     recency; a genuinely ambiguous message asks instead of guessing;
//   - the clarify reply carries actionable options ("回复「task」：answer")
//     so clicking one routes the original words to the right task.
//
// Anything that opens its own subject (a new request) is never claimed here;
// it falls through to the classifier as before.

func waitReplyCandidates(commitments []Commitment) []Commitment {
	out := make([]Commitment, 0, len(commitments))
	for _, c := range commitments {
		if c.Status != CommitmentStatusWaiting {
			continue
		}
		if c.WaitReason != CommitmentWaitUserInput && c.WaitReason != CommitmentWaitManualReview {
			continue
		}
		out = append(out, c)
	}
	// Newest first: the bot asked the most recent question last.
	sortNewestFirst(out)
	return out
}

func waitRecheckCandidates(commitments []Commitment) []Commitment {
	out := make([]Commitment, 0, len(commitments))
	for _, c := range commitments {
		if c.Status == CommitmentStatusWaiting && c.WaitReason == CommitmentWaitRecheck {
			out = append(out, c)
		}
	}
	sortNewestFirst(out)
	return out
}

func sortNewestFirst(out []Commitment) {
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
}

func commitmentWaitTitle(c Commitment) string {
	return oneLineRunes(firstNonEmpty(c.Title, c.CurrentSpec, c.OriginalRequest), 40)
}

// stripWaitOptionMarker drops a visible numbering/lettering prefix from a
// reply or an option label: "1. ", "1、", "(2)", "A)", "A." and similar.
func stripWaitOptionMarker(text string) string {
	s := strings.TrimSpace(text)
	if s == "" {
		return s
	}
	// Bracketed marker: (A), （1）, [2], 【三】
	for _, bracket := range [][2]string{{"(", ")"}, {"（", "）"}, {"[", "]"}, {"【", "】"}} {
		if !strings.HasPrefix(s, bracket[0]) {
			continue
		}
		end := strings.Index(s, bracket[1])
		if end <= 0 || end > len(bracket[0])+3 {
			continue
		}
		marker := strings.TrimSpace(s[len(bracket[0]):end])
		if waitOptionMarkerToken(marker) {
			if rest := strings.TrimSpace(s[end+len(bracket[1]):]); rest != "" {
				return rest
			}
		}
	}
	runes := []rune(s)
	limit := len(runes)
	if limit > 4 {
		limit = 4
	}
	for cut := 1; cut <= limit; cut++ {
		marker := strings.TrimSpace(string(runes[:cut]))
		if !waitOptionMarkerToken(marker) {
			continue
		}
		rest := runes[cut:]
		if len(rest) == 0 {
			break
		}
		switch rest[0] {
		case '.', '。', '、', ')', '）', ':', '：', '-', '—':
			if trimmed := strings.TrimSpace(string(rest[1:])); trimmed != "" {
				return trimmed
			}
		}
	}
	return s
}

func waitOptionMarkerToken(marker string) bool {
	marker = strings.ToUpper(strings.TrimSpace(marker))
	if marker == "" || len([]rune(marker)) > 2 {
		return false
	}
	for _, r := range marker {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || (r >= '一' && r <= '十') {
			continue
		}
		return false
	}
	return true
}

var waitOptionOrdinalWords = map[string]int{
	"一": 1, "二": 2, "两": 2, "三": 3, "四": 4, "五": 5,
	"六": 6, "七": 7, "八": 8, "九": 9, "十": 10,
}

var waitOptionEnglishOrdinals = map[string]int{
	"first": 1, "second": 2, "third": 3, "fourth": 4, "fifth": 5,
	"sixth": 6, "seventh": 7, "eighth": 8, "ninth": 9, "tenth": 10,
}

func parseWaitOptionOrdinal(text string) int {
	if n, err := strconv.Atoi(text); err == nil {
		return n
	}
	if n, ok := waitOptionOrdinalWords[text]; ok {
		return n
	}
	if n, ok := waitOptionEnglishOrdinals[strings.ToLower(text)]; ok {
		return n
	}
	if n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(text), "st"), "nd")); err == nil {
		return n
	}
	if n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(text), "rd"), "th")); err == nil {
		return n
	}
	return 0
}

// matchWaitOption maps a reply to one of the choices the bot offered:
// exact option text (with or without a numbering prefix), a single option
// letter (A..Z), a 1-based number, or a Chinese/English ordinal
// (第一个 / first).
func matchWaitOption(content string, options []string) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || len(options) == 0 {
		return ""
	}
	candidates := []string{trimmed}
	if rest := stripWaitOptionMarker(trimmed); rest != "" && rest != trimmed {
		candidates = append(candidates, rest)
	}
	for _, candidate := range candidates {
		for _, option := range options {
			opt := strings.TrimSpace(option)
			if opt == "" {
				continue
			}
			if opt == candidate {
				return opt
			}
			if stripped := stripWaitOptionMarker(opt); stripped != "" && stripped == candidate {
				return opt
			}
		}
	}
	return matchWaitOptionIndex(trimmed, options)
}

func matchWaitOptionIndex(content string, options []string) string {
	norm := strings.TrimSpace(content)
	norm = strings.Trim(norm, `。.!！?？~～,，;；:："'“”‘’()（）[]【】 `)
	if norm == "" {
		return ""
	}
	lower := strings.ToLower(norm)
	for _, prefix := range []string{"选项", "选择", "选", "option", "choice"} {
		if strings.HasPrefix(lower, prefix) {
			if rest := strings.TrimSpace(norm[len(prefix):]); rest != "" {
				norm = rest
				lower = strings.ToLower(norm)
			}
			break
		}
	}
	idx := 0
	if strings.HasPrefix(norm, "第") {
		rest := strings.TrimPrefix(norm, "第")
		for _, suffix := range []string{"个选项", "个", "项", "选项", "个答案"} {
			if strings.HasSuffix(rest, suffix) {
				rest = strings.TrimSuffix(rest, suffix)
				break
			}
		}
		idx = parseWaitOptionOrdinal(strings.TrimSpace(rest))
	} else if n, ok := waitOptionEnglishOrdinals[lower]; ok {
		idx = n
	} else if runes := []rune(lower); len(runes) == 1 && runes[0] >= 'a' && runes[0] <= 'z' {
		idx = int(runes[0]-'a') + 1
	} else if n, err := strconv.Atoi(lower); err == nil {
		idx = n
	}
	if idx < 1 || idx > len(options) {
		return ""
	}
	return strings.TrimSpace(options[idx-1])
}

// waitAffirmativeWords / waitNegativeWords map a short yes/no reply to a
// matching option of a choice or confirm question.
var waitAffirmativeWords = map[string]bool{
	"好": true, "好的": true, "好吧": true, "可以": true, "行": true, "嗯": true, "嗯嗯": true,
	"是": true, "对": true, "对的": true, "确认": true, "确定": true, "没问题": true, "继续": true,
	"ok": true, "okay": true, "yes": true, "yeah": true, "yep": true, "sure": true, "confirm": true, "continue": true,
}

var waitNegativeWords = map[string]bool{
	"不": true, "不要": true, "不行": true, "不用": true, "不是": true, "不对": true, "不可以": true,
	"拒绝": true, "取消": true, "算了": true, "停": true, "停止": true, "先停": true,
	"no": true, "nope": true, "cancel": true, "stop": true, "reject": true,
}

func waitReplyPolarity(text string) string {
	norm := strings.ToLower(strings.TrimSpace(text))
	norm = strings.Trim(norm, `。.!！?？~～,，;；:："'“”‘’ `)
	if waitAffirmativeWords[norm] {
		return "yes"
	}
	if waitNegativeWords[norm] {
		return "no"
	}
	return ""
}

var waitOptionAffirmativePrefixes = []string{
	"确认", "确定", "同意", "允许", "批准", "继续", "执行", "开始", "可以", "好的", "没问题",
	"confirm", "continue", "proceed", "approve", "accept", "agree", "allow", "yes", "okay", "ok",
}

var waitOptionNegativePrefixes = []string{
	"取消", "拒绝", "停止", "放弃", "终止", "撤回", "不要", "不行", "不用", "不是", "不对",
	"不可以", "不同意", "不允许", "不确认", "不批准", "不执行", "不继续", "不保存", "不发送", "不删除", "不修改", "不开启", "不启用",
	"暂不", "先不", "先停", "跳过", "忽略", "算了", "否",
	"cancel", "reject", "stop", "abort", "decline", "deny", "skip", "nope", "no",
}

func isASCIIWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func hasOptionActionPrefix(clause, prefix string) bool {
	if !strings.HasPrefix(clause, prefix) {
		return false
	}
	if len(clause) == len(prefix) {
		return true
	}
	// For ASCII prefixes (e.g. "no", "ok"), require a word boundary so "no"
	// never matches "notebook" and "ok" never matches "okayish"/"oklahoma".
	last := prefix[len(prefix)-1]
	if isASCIIWordChar(last) && isASCIIWordChar(clause[len(prefix)]) {
		return false
	}
	return true
}

func leadingOptionClause(option string) string {
	low := strings.ToLower(strings.TrimSpace(option))
	// Strip parenthetical qualifiers like "继续执行（不覆盖旧文件）" so negative
	// modifiers inside the explanation do not flip the primary action polarity.
	if idx := strings.IndexAny(low, "（(,，:：-—|/"); idx > 0 {
		low = low[:idx]
	}
	return strings.Trim(low, `。.!！?？~～,，;；:："'“”‘’ `)
}

func waitOptionPolarity(option string) string {
	full := strings.Trim(strings.ToLower(strings.TrimSpace(option)), `。.!！?？~～,，;；:："'“”‘’ `)
	if full == "" {
		return ""
	}
	if waitAffirmativeWords[full] {
		return "yes"
	}
	if waitNegativeWords[full] || full == "否" {
		return "no"
	}
	clause := leadingOptionClause(option)
	if clause == "" {
		return ""
	}
	if waitAffirmativeWords[clause] {
		return "yes"
	}
	if waitNegativeWords[clause] || clause == "否" {
		return "no"
	}
	hasYes := false
	for _, prefix := range waitOptionAffirmativePrefixes {
		if hasOptionActionPrefix(clause, prefix) {
			hasYes = true
			break
		}
	}
	hasNo := false
	for _, prefix := range waitOptionNegativePrefixes {
		if hasOptionActionPrefix(clause, prefix) {
			hasNo = true
			break
		}
	}
	if hasYes && hasNo {
		return ""
	}
	if hasYes {
		return "yes"
	}
	if hasNo {
		return "no"
	}
	return ""
}

// matchWaitConfirmOption maps a short yes/no reply (好的 / 可以 / 确认 / 不要)
// to the one offered option that has the same polarity. It only answers when
// exactly one option matches, so 「确认/拒绝」 maps cleanly and an ambiguous
// list asks instead.
func matchWaitConfirmOption(content string, options []string) string {
	polarity := waitReplyPolarity(content)
	if polarity == "" || len(options) == 0 {
		return ""
	}
	matched := ""
	count := 0
	for _, option := range options {
		opt := strings.TrimSpace(option)
		if opt == "" {
			continue
		}
		if waitOptionPolarity(opt) == polarity {
			matched = opt
			count++
		}
	}
	if count == 1 {
		return matched
	}
	return ""
}

// waitLowInfoAcks are bare acknowledgements that carry no content of their
// own. An open-question answer made only of these is too vague to claim.
var waitLowInfoAcks = map[string]bool{
	"好": true, "好的": true, "好吧": true, "嗯": true, "嗯嗯": true, "哦": true,
	"可以": true, "行": true, "知道了": true, "明白了": true, "明白": true,
	"ok": true, "okay": true, "k": true, "yes": true, "sure": true,
}

func waitIsLowInfoReply(content string) bool {
	norm := strings.ToLower(strings.TrimSpace(content))
	norm = strings.Trim(norm, `。.!！?？~～,，;；:："'“”‘’ `)
	return waitLowInfoAcks[norm]
}

// waitConditionClearedWords name the blocking condition itself: the desktop
// was handed back or the machine is back on. They may appear inside a short
// sentence ("用完了，你继续吧").
var waitConditionClearedWords = []string{
	"用完了", "用完桌面", "桌面用完了", "交还桌面", "交还给你", "桌面给你了", "桌面空了", "开着了",
	"机器开了", "机器已经开", "再试一次", "再试试",
}

// waitResumeExactLines are the short "go ahead" replies. They only resume
// when they are the whole message: a new order such as "继续帮我写周报"
// starts its own subject and must not be swallowed by the recheck wait.
var waitResumeExactLines = []string{
	"继续", "继续吧", "继续做", "继续做吧", "继续执行", "可以继续了", "好继续", "好了继续",
	"continue", "carry on", "resume", "go ahead", "try again",
}

var waitConditionClearedEnglish = []string{"done", "finished", "try again"}

func containsLatinWord(text, word string) bool {
	for start := 0; ; {
		idx := strings.Index(text[start:], word)
		if idx < 0 {
			return false
		}
		at := start + idx
		beforeOK := at == 0 || !isASCIILetter(text[at-1])
		end := at + len(word)
		afterOK := end >= len(text) || !isASCIILetter(text[end])
		if beforeOK && afterOK {
			return true
		}
		start = at + 1
	}
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func waitResumeKeyword(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	norm := strings.Trim(lower, `。.!！?？~～,，;；:："'“”‘’ `)
	if norm == "" || len([]rune(norm)) > 24 {
		return false
	}
	for _, line := range waitResumeExactLines {
		if norm == line {
			return true
		}
	}
	for _, word := range waitConditionClearedWords {
		if strings.Contains(norm, word) {
			return true
		}
	}
	for _, word := range waitConditionClearedEnglish {
		if containsLatinWord(norm, word) {
			return true
		}
	}
	return false
}

// waitScoringStopShingles are generic bigrams that must not make one question
// look more relevant than another.
var waitScoringStopShingles = map[string]bool{
	"这个": true, "那个": true, "什么": true, "可以": true, "如果": true, "一个": true,
	"继续": true, "是否": true, "哪个": true, "然后": true, "没有": true, "不是": true,
	"怎么": true, "还是": true, "现在": true, "需要": true, "一下": true, "告诉": true,
}

func waitKeywordOverlapScore(content, question string) int {
	content = strings.ToLower(strings.TrimSpace(content))
	question = strings.ToLower(strings.TrimSpace(question))
	if content == "" || question == "" {
		return 0
	}
	score := 0
	seen := map[string]bool{}
	runes := []rune(content)
	for i := 0; i+1 < len(runes); i++ {
		if !unicode.Is(unicode.Han, runes[i]) || !unicode.Is(unicode.Han, runes[i+1]) {
			continue
		}
		shingle := string(runes[i : i+2])
		if waitScoringStopShingles[shingle] || seen[shingle] {
			continue
		}
		seen[shingle] = true
		if strings.Contains(question, shingle) {
			score += 2
		}
	}
	for _, word := range latinWords(content) {
		if len(word) < 2 || seen[word] {
			continue
		}
		seen[word] = true
		if strings.Contains(question, word) {
			score++
		}
	}
	return score
}

func latinWords(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
	})
}

// splitWaitClarifyTag extracts an optional trailing " [#<id>]" disambiguator
// appended when multiple waiting tasks share the same truncated title.
func splitWaitClarifyTag(label string) (title, idSuffix string) {
	label = strings.TrimSpace(label)
	if idx := strings.LastIndex(label, " [#"); idx > 0 && strings.HasSuffix(label, "]") {
		suf := strings.TrimSpace(label[idx+3 : len(label)-1])
		if suf != "" {
			return strings.TrimSpace(label[:idx]), suf
		}
	}
	return label, ""
}

func waitClarifyIDSuffix(id string) string {
	id = strings.TrimSpace(id)
	if len(id) <= 6 {
		return id
	}
	return id[len(id)-6:]
}

// parseWaitClarifyReply reads the actionable clarify option back:
// 回复「<task>」：<answer> or Reply to "<task>": <answer>.
func parseWaitClarifyReply(content string) (title, answer string, ok bool) {
	text := strings.TrimSpace(content)
	if rest, matched := cutPrefixFold(text, "回复「"); matched {
		if end := strings.Index(rest, "」"); end > 0 {
			title = strings.TrimSpace(rest[:end])
			after := strings.TrimSpace(rest[end+len("」"):])
			after = strings.TrimLeft(after, "：:")
			after = strings.TrimSpace(after)
			if title != "" && after != "" {
				return title, after, true
			}
		}
	}
	if rest, matched := cutPrefixFold(text, "reply to \""); matched {
		if end := strings.Index(rest, "\""); end > 0 {
			title = strings.TrimSpace(rest[:end])
			after := strings.TrimSpace(rest[end+1:])
			after = strings.TrimLeft(after, ":：")
			after = strings.TrimSpace(after)
			if title != "" && after != "" {
				return title, after, true
			}
		}
	}
	return "", "", false
}

// routeWaitingReply decides a message that answers a waiting commitment.
// handled=false leaves the message to the normal intake.
func (s *Service) routeWaitingReply(ctx context.Context, commitments []Commitment, content, lang string) (BotIntake, bool) {
	return s.routeWaitingReplyWithClassifier(ctx, commitments, content, lang, "", nil)
}

func (s *Service) routeWaitingReplyWithClassifier(ctx context.Context, commitments []Commitment, content, lang, persona string, classify BotIntakeClassifier) (BotIntake, bool) {
	return s.routeWaitingReplyWithOptions(ctx, commitments, content, lang, persona, classify, false)
}

func (s *Service) routeWaitingReplyWithOptions(ctx context.Context, commitments []Commitment, content, lang, persona string, classify BotIntakeClassifier, hasOpenDraft bool) (BotIntake, bool) {
	content = strings.TrimSpace(content)
	if content == "" {
		return BotIntake{}, false
	}
	sessionCache := map[string]*Session{}
	loadSession := func(c Commitment) (Session, bool) {
		sid := strings.TrimSpace(c.SessionID)
		if sid == "" || s == nil {
			return Session{}, false
		}
		if cached, hit := sessionCache[sid]; hit {
			if cached == nil {
				return Session{}, false
			}
			return *cached, true
		}
		db, ok := s.store.(*SQLiteStore)
		if !ok || db == nil {
			sessionCache[sid] = nil
			return Session{}, false
		}
		sess, ok := commitmentSession(ctx, db, c.TenantID, c.UserID, sid)
		if !ok {
			sessionCache[sid] = nil
			return Session{}, false
		}
		sessionCache[sid] = &sess
		return sess, true
	}
	filterDispatch := func(list []Commitment) []Commitment {
		if len(list) == 0 {
			return list
		}
		out := make([]Commitment, 0, len(list))
		for _, c := range list {
			if sess, ok := loadSession(c); ok && sessionIsUnaskedHubDispatch(sess) {
				continue
			}
			out = append(out, c)
		}
		return out
	}
	pendingAskFor := func(c Commitment) *SessionPendingAsk {
		if sess, ok := loadSession(c); ok {
			return pendingAskOfSession(sess)
		}
		return nil
	}
	waitQuestionFor := func(c Commitment) string {
		if question := strings.TrimSpace(c.OpenQuestion); question != "" {
			return question
		}
		if ask := pendingAskFor(c); ask != nil {
			return strings.TrimSpace(ask.Question)
		}
		return ""
	}
	rechecks := filterDispatch(waitRecheckCandidates(commitments))
	candidates := filterDispatch(waitReplyCandidates(commitments))
	composeAck := func(c Commitment, userReply string) string {
		return composeContextualAnswerAck(ctx, classify, lang, persona, commitmentWaitTitle(c), waitQuestionFor(c), userReply)
	}
	// A clicked clarify option names the task the original words belong to,
	// or says the words are a new task after all: those start it as written.
	if original, ok := parseWaitClarifyNewTask(content); ok {
		ack := composeContextualAnswerAck(ctx, classify, lang, persona, original, "", original)
		return BotIntake{
			Kind: "new", Instruction: original, Ack: ack, Told: ack, Pace: "direct", Phase: "execute",
			Reason: "clarify new task",
		}, true
	}
	if rawTitle, answer, ok := parseWaitClarifyReply(content); ok {
		title, idSuffix := splitWaitClarifyTag(rawTitle)
		for _, c := range append(append([]Commitment(nil), candidates...), rechecks...) {
			if idSuffix != "" {
				if waitClarifyIDSuffix(c.ID) != idSuffix {
					continue
				}
			} else if commitmentWaitTitle(c) != title {
				continue
			}
			if s.waitClarifyExpired(ctx, c.ID, title, answer) {
				// The clarification card timed out: drop the clarify and keep
				// the original wait. The person's words still travel as written
				// so the message itself is never lost.
				ack := composeContextualAnswerAck(ctx, classify, lang, persona, answer, "", answer)
				return BotIntake{Kind: "new", Instruction: answer, Ack: ack, Told: ack, Pace: "direct", Phase: "execute", Reason: "clarify expired"}, true
			}
			ack := composeAck(c, answer)
			if c.WaitReason == CommitmentWaitRecheck {
				return BotIntake{Kind: "continue", CommitmentID: c.ID, Ack: ack, Told: ack, Pace: "direct", Phase: "execute", Reason: "condition cleared"}, true
			}
			return BotIntake{Kind: "continue", CommitmentID: c.ID, Answer: answer, Ack: ack, Told: ack, Pace: "direct", Phase: "execute", Reason: "answer to a question"}, true
		}
	}
	type optionMatch struct {
		commitment Commitment
		option     string
	}
	matches := make([]optionMatch, 0, 2)
	for _, c := range candidates {
		ask := pendingAskFor(c)
		if ask == nil {
			continue
		}
		option := matchWaitOption(content, ask.Options)
		if option == "" {
			inputType := strings.ToLower(strings.TrimSpace(ask.InputType))
			if inputType == "" || inputType == "choice" || inputType == "confirm" {
				option = matchWaitConfirmOption(content, ask.Options)
			}
		}
		if option != "" {
			matches = append(matches, optionMatch{c, option})
		}
	}
	// An exact option the bot offered is the most explicit reply there is,
	// so it wins over a generic "continue" keyword aimed at a recheck wait.
	if len(matches) == 1 {
		c, option := matches[0].commitment, matches[0].option
		ack := composeAck(c, option)
		return BotIntake{
			Kind: "continue", CommitmentID: c.ID, Answer: option, Ack: ack, Told: ack,
			Pace: "direct", Phase: "execute", Reason: "answer to a question",
		}, true
	}
	if len(matches) > 1 {
		return s.waitReplyClarify(ctx, lang, candidates, content), true
	}
	if len(rechecks) > 0 && waitResumeKeyword(content) {
		if len(rechecks) > 1 {
			// Several condition waits would all accept "done"/"continue";
			// ask which task instead of resuming an arbitrary one.
			return s.waitReplyClarify(ctx, lang, rechecks, content), true
		}
		c := rechecks[0]
		ack := composeAck(c, content)
		return BotIntake{
			Kind: "continue", CommitmentID: c.ID, Ack: ack, Told: ack,
			Pace: "direct", Phase: "execute", Reason: "condition cleared",
		}, true
	}
	if len(candidates) == 0 {
		return BotIntake{}, false
	}
	type answeredCandidate struct {
		commitment Commitment
		question   string
		score      int
	}
	answered := make([]answeredCandidate, 0, len(candidates))
	for _, c := range candidates {
		question := waitQuestionFor(c)
		// When a classifier is available and the waiting commitment has no
		// explicit question (e.g. a blocked/failed run parked without ask_user),
		// do not hijack unrelated free-text messages as an "answer".
		if question == "" && classify != nil {
			continue
		}
		if _, ok := desktopbot.DetectPendingAnswer(content, question); !ok {
			continue
		}
		answered = append(answered, answeredCandidate{commitment: c, question: question, score: waitKeywordOverlapScore(content, question)})
	}
	if len(answered) == 0 {
		return BotIntake{}, false
	}
	sort.SliceStable(answered, func(i, j int) bool {
		if answered[i].score != answered[j].score {
			return answered[i].score > answered[j].score
		}
		return answered[i].commitment.UpdatedAt.After(answered[j].commitment.UpdatedAt)
	})
	routeAnswer := func(c Commitment) (BotIntake, bool) {
		ack := composeAck(c, content)
		return BotIntake{
			Kind: "continue", CommitmentID: c.ID, Answer: content, Ack: ack, Told: ack,
			Pace: "direct", Phase: "execute", Reason: "answer to a question",
		}, true
	}
	if len(answered) == 1 {
		if len(candidates) == 1 && waitIsLowInfoReply(content) {
			// "好的" alone is too vague to claim as the answer to an open
			// question: ask instead of guessing.
			return s.waitReplyClarify(ctx, lang, candidates, content), true
		}
		// When a classifier is available and the free-text message has zero
		// overlap with the waiting question, do not blindly hijack it if the
		// user has an active open draft (e.g. "手机上画面不完整" followed by
		// "这是横屏上") or if the waiting task is stale (>10m) and the message
		// is not an explicit yes/no confirmation — let the LLM intake
		// classifier see the full context and route accurately.
		if classify != nil && answered[0].score == 0 {
			_, explicitConfirm := desktopbot.DangerAnswer(content)
			staleWait := !answered[0].commitment.UpdatedAt.IsZero() && time.Since(answered[0].commitment.UpdatedAt) > 10*time.Minute
			if hasOpenDraft || (staleWait && !explicitConfirm) {
				return BotIntake{}, false
			}
		}
		return routeAnswer(answered[0].commitment)
	}
	// Several candidates accept the message. Only a unique keyword overlap
	// wins; a generic reply asks which task it belongs to.
	if answered[0].score > 0 && answered[0].score > answered[1].score {
		return routeAnswer(answered[0].commitment)
	}
	// When a classifier is available and all tied candidates are stale (>10m)
	// or the user has an active open draft, let the LLM intake classifier
	// inspect full context instead of ambushing the user with a multi-option
	// clarify card for hours-old tasks.
	if classify != nil {
		_, explicitConfirm := desktopbot.DangerAnswer(content)
		allStale := true
		for _, a := range answered {
			if a.commitment.UpdatedAt.IsZero() || time.Since(a.commitment.UpdatedAt) <= 10*time.Minute {
				allStale = false
				break
			}
		}
		if hasOpenDraft || (allStale && !explicitConfirm) {
			return BotIntake{}, false
		}
	}
	ordered := make([]Commitment, 0, len(answered))
	for _, a := range answered {
		ordered = append(ordered, a.commitment)
	}
	return s.waitReplyClarify(ctx, lang, ordered, content), true
}

const maxWaitClarifyOptions = 5

// waitClarifyLabels builds up to maxWaitClarifyOptions unique display labels
// shared by both the clarify prompt text and the clickable option buttons,
// appending " [#<6-char-id-suffix>]" when truncated titles collide.
func waitClarifyLabels(candidates []Commitment) []string {
	titleCount := map[string]int{}
	for _, c := range candidates {
		if t := commitmentWaitTitle(c); t != "" {
			titleCount[t]++
		}
	}
	labels := make([]string, 0, maxWaitClarifyOptions)
	seenIDs := map[string]bool{}
	for _, c := range candidates {
		if len(labels) >= maxWaitClarifyOptions {
			break
		}
		title := commitmentWaitTitle(c)
		if title == "" || seenIDs[c.ID] {
			continue
		}
		seenIDs[c.ID] = true
		label := title
		if titleCount[title] > 1 && strings.TrimSpace(c.ID) != "" {
			label = title + " [#" + waitClarifyIDSuffix(c.ID) + "]"
		}
		labels = append(labels, label)
	}
	return labels
}

// waitClarifyOptions are the actionable choices of a clarify card: clicking
// one sends a message naming a task and carrying the original words, which
// routeWaitingReply recognizes and routes deterministically.
func waitClarifyOptions(lang string, candidates []Commitment, original string) []string {
	original = strings.TrimSpace(original)
	labels := waitClarifyLabels(candidates)
	options := make([]string, 0, len(labels)+1)
	for _, label := range labels {
		if intakePrefersChinese(lang, "") {
			if original != "" {
				options = append(options, "回复「"+label+"」："+original)
			} else {
				options = append(options, "回复「"+label+"」")
			}
		} else if original != "" {
			options = append(options, "Reply to \""+label+"\": "+original)
		} else {
			options = append(options, "Reply to \""+label+"\"")
		}
	}
	// The person may mean neither task. That choice must exist so a wrong
	// guess never has to be made, and it carries the original words so the
	// new task starts from what they actually wrote.
	if intakePrefersChinese(lang, "") {
		if original != "" {
			options = append(options, "都不是，这是新任务："+original)
		} else {
			options = append(options, "都不是，这是新任务")
		}
	} else if original != "" {
		options = append(options, "None of these — it's a new task: "+original)
	} else {
		options = append(options, "None of these — it's a new task")
	}
	return options
}

// parseWaitClarifyNewTask reads the "neither task, it's new" clarify option.
func parseWaitClarifyNewTask(content string) (string, bool) {
	text := strings.TrimSpace(content)
	for _, prefix := range []string{"都不是，这是新任务：", "都不是，这是新任务:", "都不是，这是新任务"} {
		if rest, matched := cutPrefixFold(text, prefix); matched {
			rest = strings.TrimSpace(rest)
			if rest != "" {
				return rest, true
			}
			return "", false
		}
	}
	for _, prefix := range []string{"None of these — it's a new task: ", "None of these — it's a new task:", "None of these — it's a new task"} {
		if rest, matched := cutPrefixFold(text, prefix); matched {
			rest = strings.TrimSpace(rest)
			if rest != "" {
				return rest, true
			}
			return "", false
		}
	}
	return "", false
}

// cutPrefixFold returns the text after prefix when prefix matches without
// case sensitivity. It never slices beyond the matched prefix.
func cutPrefixFold(text, prefix string) (string, bool) {
	if len(text) < len(prefix) || !strings.EqualFold(text[:len(prefix)], prefix) {
		return "", false
	}
	return text[len(prefix):], true
}

// waitReplyClarify records the clarify_for metadata of a new clarification
// card and returns the card. The record is what lets a late click expire
// instead of answering a waiting task by guess after the window passed.
func (s *Service) waitReplyClarify(ctx context.Context, lang string, candidates []Commitment, original string) BotIntake {
	s.recordWaitClarifyIssued(ctx, candidates, original)
	return waitReplyClarifyIntake(lang, candidates, original)
}

func (s *Service) recordWaitClarifyIssued(ctx context.Context, candidates []Commitment, original string) {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || len(candidates) == 0 {
		return
	}
	ids := make([]string, 0, len(candidates))
	titles := make([]string, 0, len(candidates))
	seen := map[string]bool{}
	for _, c := range candidates {
		if id := strings.TrimSpace(c.ID); id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
		if title := commitmentWaitTitle(c); title != "" {
			titles = append(titles, title)
		}
	}
	if len(ids) == 0 {
		return
	}
	payloadMap := map[string]any{
		"clarify_for": ids,
		"titles":      titles,
		"original":    original,
		"expires_at":  time.Now().UTC().Add(commitmentWaitClarifyTTL).Unix(),
	}
	data, err := json.Marshal(payloadMap)
	if err != nil {
		return
	}
	payload := string(data)
	for _, id := range ids {
		_ = db.AppendCommitmentEvent(ctx, id, commitmentEventWaitClarifyIssued, "intake", payload)
	}
}

func (s *Service) waitClarifyExpired(ctx context.Context, commitmentID, title, answer string) bool {
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil || strings.TrimSpace(commitmentID) == "" {
		return false
	}
	wantOriginal := strings.TrimSpace(answer)
	wantTitle := strings.TrimSpace(title)
	rows, err := db.db.QueryContext(ctx, "SELECT payload_json FROM commitment_events WHERE commitment_id=? AND type=? ORDER BY created_at DESC, rowid DESC LIMIT 50", commitmentID, commitmentEventWaitClarifyIssued)
	if err != nil {
		return false
	}
	defer rows.Close()
	now := time.Now().UTC().Unix()
	// A later clarify card on the same duty must not mask whether the card
	// that was actually clicked has expired: match the clicked title and the
	// original words before reading its deadline.
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			continue
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
			continue
		}
		original, _ := decoded["original"].(string)
		if strings.TrimSpace(original) != wantOriginal {
			continue
		}
		if wantTitle != "" {
			matched := false
			if rawTitles, ok := decoded["titles"].([]any); ok {
				for _, value := range rawTitles {
					if candidate, _ := value.(string); strings.TrimSpace(candidate) == wantTitle {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
		}
		switch v := decoded["expires_at"].(type) {
		case float64:
			return now > int64(v)
		case string:
			if expires, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				return now > expires
			}
		}
		return false
	}
	return false
}

func waitReplyClarifyIntake(lang string, candidates []Commitment, original string) BotIntake {
	labels := waitClarifyLabels(candidates)
	names := make([]string, 0, len(labels))
	for _, label := range labels {
		names = append(names, "「"+label+"」")
	}
	var text string
	if intakePrefersChinese(lang, "") {
		switch {
		case len(names) > 2:
			text = "这条消息是在回复 " + strings.Join(names, "、") + " 中的哪一项？点下面的对应选项、点任务里的回复按钮，或者直接说明是哪一项；如果是新任务，请直接说要做什么。"
		case len(names) == 2:
			text = "这条消息是在回复 " + names[0] + " 还是 " + names[1] + "？点下面的对应选项、点任务里的回复按钮，或者直接说明是哪一项；如果是新任务，请直接说要做什么。"
		default:
			text = "这条消息是在回复 " + strings.Join(names, "、") + " 吗？点下面的选项或任务里的回复按钮；如果是新任务，请直接说要做什么。"
		}
	} else {
		switch {
		case len(names) > 2:
			text = "Is this a reply to " + strings.Join(names[:len(names)-1], ", ") + ", or " + names[len(names)-1] + "? Pick the matching option below, pick the reply on the task, or say which one; if it is a new task, tell me what to do."
		case len(names) == 2:
			text = "Is this a reply to " + names[0] + " or " + names[1] + "? Pick the matching option below, pick the reply on the task, or say which one; if it is a new task, tell me what to do."
		default:
			text = "Is this a reply to " + strings.Join(names, " or ") + "? Pick the option below or the reply on the task, or say which one; if it is a new task, tell me what to do."
		}
	}
	return BotIntake{
		Kind: "ask", Instruction: "", Ack: text, Told: text,
		Pace: "ask", Phase: "plan", Reason: "ambiguous waiting reply",
		AskOptions: waitClarifyOptions(lang, candidates, original),
	}
}
