package guiapp

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 布宝 says what it will do. The workbench owns the facts; this binding only
// rewrites them into a sentence a person would say. It never decides what
// happens — the host plan stays the truth, and a reply that drops a fact is
// thrown away in favour of the host's own wording.
//
// The turns that wait for a confirmation keep the host's wording: the
// operator has to read that question carefully, and a key can travel in the
// operator's own words.

const (
	// bubaoReplyTimeout bounds the reply model. The host sentence is already
	// on screen, so a slow model costs a call and nothing else.
	bubaoReplyTimeout = 10 * time.Second
	// bubaoReplyMaxRunes keeps the composed line readable in a chat bubble.
	bubaoReplyMaxRunes = 240
	// bubaoReplyGoalMaxRunes bounds the request text sent to the model.
	bubaoReplyGoalMaxRunes = 800
	// bubaoReplyTotalTimeout bounds the whole compose: one model call, plus
	// one more when the first sentence came back as a template.
	bubaoReplyTotalTimeout = 25 * time.Second
	// bubaoReplyRemembered is how many sentences 布宝 said lately stay in
	// memory. The model has no memory of its own: without this list it says
	// the same sentence twice in a row (2026-12-08: 两句一模一样的
	// 「任务已经在您本机建好……」).
	bubaoReplyRemembered = 6
)

// bubaoReplyStockPhrases are the sentences that make 布宝 sound like a form
// instead of a person. They are the exact sentences the operator complained
// about: 「已经安排好了，任务会每10分钟向你汇报一次状态，我这边会盯着它的
// 执行情况。」 The prompt bans them; this list is what makes the ban stick.
var bubaoReplyStockPhrases = []string{
	"已经安排好了",
	"安排好了",
	"我这边盯着",
	"我这边会盯着",
	"我会盯着",
	"这块面板",
	"这块板面",
	"已安排",
	"all set",
	"keep an eye on it",
	"i'll keep an eye",
	"i will keep an eye",
	"i'll let you know",
	"i will let you know",
	"i'll tell you",
	"i will tell you",
	"get back to you",
	"i've put it on",
	"i have put it on",
}

// bubaoReplyPromiseVerbs are the words that turn a reply into a promise to
// come back later. 2026-12-10: 「查完直接回给你」「结果一出来我就给您汇报」
// are the same canned shape the 2026-12-08 fix chased, wearing new clothes —
// and they pass every other guard, because they are polite, they name the
// work, and they say 「你」.
var bubaoReplyPromiseVerbs = []string{
	"告诉你", "告訴你",
	"回你", "回给你", "回給你",
	"跟你说", "跟您说", "跟你說", "跟您說", "跟你讲", "跟你講", "讲给你", "講給你",
	"通知你", "通知您", "同步给你", "同步給你", "跟你同步", "喊你",
	"回话", "回話",
	"汇报", "匯報",
}

// bubaoReplyPromiseFutures put a promise in the future. Without one of them
// 「告诉你」 is a fact, not a promise.
var bubaoReplyPromiseFutures = []string{
	"查完", "做完", "跑完", "写完", "寫完", "弄完", "搞完", "整完",
	"完成", "好了",
	"结果出来", "結果出來", "结果一出来", "出结果", "出結果", "有结果", "有結果",
	"完了", "结束", "結束", "稍后", "稍後", "等会儿", "等會兒", "待会儿", "待會兒",
	"一会儿", "一會兒", "过会儿", "過會兒", "到时候", "到時候",
	"回头", "回頭", "马上", "馬上", "立刻", "会", "會",
}

// bubaoReplyPromiseLandings are the things that make a promise concrete:
// where the result will be, which file, which picture. A reply that names
// one is telling the operator something; a reply that only promises is a
// form.
var bubaoReplyPromiseLandings = []string{
	"文件", "放在", "放哪", "哪儿", "哪裡", "哪里", "在哪", "路径", "路徑",
	"目录", "目錄", "链接", "連結", "截图", "截圖", "附件", "面板", "板上",
	"这儿", "這兒", "这里", "這裡", "桌上", "桌面", "邮件", "郵件",
}

// bubaoReplyMemory holds the sentences 布宝 said lately.
var bubaoReplyMemory = struct {
	mu    sync.Mutex
	lines []string
}{}

// bubaoReplyRemember files one sentence.
func bubaoReplyRemember(line string) {
	text := strings.TrimSpace(line)
	if text == "" {
		return
	}
	bubaoReplyMemory.mu.Lock()
	defer bubaoReplyMemory.mu.Unlock()
	bubaoReplyMemory.lines = append(bubaoReplyMemory.lines, text)
	if len(bubaoReplyMemory.lines) > bubaoReplyRemembered {
		bubaoReplyMemory.lines = bubaoReplyMemory.lines[len(bubaoReplyMemory.lines)-bubaoReplyRemembered:]
	}
}

// bubaoReplyRecent is the sentences said lately, oldest first.
func bubaoReplyRecent() []string {
	bubaoReplyMemory.mu.Lock()
	defer bubaoReplyMemory.mu.Unlock()
	return append([]string(nil), bubaoReplyMemory.lines...)
}

// bubaoReplyNormalize drops spacing and punctuation: two sentences that only
// differ in a comma are the same sentence.
func bubaoReplyNormalize(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// bubaoReplyIsStock reports whether the sentence is one of the canned ones.
//
// A fact the operator wrote wins: if the name of the task carries the phrase
// itself (「已安排的周报」), the reply has to keep it, and the phrase is no
// longer a canned tail. Without this the model can never satisfy the guard
// and the turn falls back to the host wording forever.
func bubaoReplyIsStock(text string, required []string) bool {
	lower := strings.ToLower(text)
	for _, phrase := range bubaoReplyStockPhrases {
		if bubaoReplyRequiredHas(required, phrase) {
			continue
		}
		if strings.Contains(lower, strings.ToLower(phrase)) {
			return true
		}
	}
	return false
}

// bubaoReplyIsPromise reports whether the reply only promises to come back
// later: it says "when it is done I will tell you" and names nothing
// concrete.
//
// Two things have to be there: a future marker somewhere in the reply, and a
// report-back verb in the closing clause — that is where a promise hides, and
// the rest of the sentence may be perfectly good. A reply that names where
// the result lands (「做完告诉你文件放在哪儿」) is telling the operator
// something, and it passes.
//
// The marker has to be a future: 「已经跑完了」 is what happened, so the
// rule looks at the clause and skips the markers a 已经 took past.
func bubaoReplyIsPromise(text string, required []string) bool {
	clause := bubaoReplyClosingClause(text)
	if clause == "" {
		return false
	}
	// A landing anywhere in the reply makes it a statement, not a promise:
	// 「查完告诉你，文件放在桌面」 says where the result lands, and that is
	// what the operator asked for.
	if bubaoReplyHasAny(text, bubaoReplyPromiseLandings) {
		return false
	}
	// The future marker may sit in another clause: a promise is often split
	// in two (「等这个任务跑完，结果我告诉你」). Only the report-back verb
	// has to be in the closing clause — that is where the promise hides.
	if !bubaoReplyHasFuture(text) {
		return false
	}
	for _, verb := range bubaoReplyPromiseVerbs {
		// A fact the operator wrote wins: the reply has to carry it.
		if bubaoReplyRequiredHas(required, verb) {
			continue
		}
		if strings.Contains(clause, verb) {
			return true
		}
	}
	return false
}

// bubaoReplyClauses splits a reply into clauses: the parts a comma or a
// full stop separates.
func bubaoReplyClauses(text string) []string {
	parts := strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '，', ',', '。', '.', '；', ';', '！', '!', '？', '?', '\n', '、':
			return true
		}
		return false
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// bubaoReplyClosingClause is the last clause of a sentence: the part after
// the last comma or full stop.
func bubaoReplyClosingClause(text string) string {
	clauses := bubaoReplyClauses(text)
	if len(clauses) == 0 {
		return ""
	}
	return clauses[len(clauses)-1]
}

// bubaoReplyHasFuture reports whether the reply promises something that has
// not happened yet.
//
// A marker inside a clause that already says 已经 is a fact, not a future:
// 「任务已经跑完了，结果我告诉你」 says what happened, and it must not turn
// into a promise to report back. The marker may sit in any clause — a
// promise is often split in two (「等这个任务跑完，结果我告诉你」).
func bubaoReplyHasFuture(text string) bool {
	for _, clause := range bubaoReplyClauses(text) {
		if strings.Contains(clause, "已经") || strings.Contains(clause, "已經") {
			continue
		}
		if bubaoReplyHasAny(clause, bubaoReplyPromiseFutures) {
			return true
		}
	}
	return false
}

// bubaoReplyHasAny reports whether the text carries one of the words.
func bubaoReplyHasAny(text string, words []string) bool {
	for _, word := range words {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

// bubaoReplyRepeatsRecent reports whether the sentence is the one 布宝 just
// said: the same words again are a template, however well written.
func bubaoReplyRepeatsRecent(text string) bool {
	target := bubaoReplyNormalize(text)
	if target == "" {
		return false
	}
	for _, line := range bubaoReplyRecent() {
		if bubaoReplyNormalize(line) == target {
			return true
		}
	}
	return false
}

// bubaoReplyProblem judges one composed sentence. An empty result means the
// sentence may go on screen; otherwise the result says what is wrong with it.
//
// Three things are judged here, and each of them is something the model can
// be asked to fix: a canned sentence, a sentence that repeats what 布宝 just
// said, and a sentence that never mentions 任务 (the UI speaks in tasks).
//
// 「您」 is judged too: 布宝 talks to the operator as 「你」, and a sentence
// that switches to 「您」 is the same cold form the operator complained about.
// A required fact may carry 「您」 (the operator wrote it that way), and then
// the reply has to keep it — the fact wins.
func bubaoReplyProblem(text string, lang string, required []string) string {
	if bubaoReplyIsStock(text, required) {
		return "像模板，换一种完全不同的说法"
	}
	if bubaoReplyIsPromise(text, required) {
		return "像在许诺将来再回报，换成说结果会落在哪儿"
	}
	if bubaoReplyRepeatsRecent(text) {
		return "和刚说过的话一模一样，换一种完全不同的说法"
	}
	if bubaoReplyIsChinese(lang) {
		term := bubaoReplyTaskWord(bubaoReplyLanguage(lang))
		if !strings.Contains(text, term) {
			// The UI speaks in tasks. A sentence that never says 任务 hides
			// the fact that a task is doing the work.
			return "没提到「" + term + "」，把「" + term + "」写进去"
		}
	}
	if !bubaoReplyRequiredHas(required, "您") && strings.Contains(text, "您") {
		return "称呼用了「您」，用「你」"
	}
	return ""
}

// bubaoReplyRequiredHas reports whether any required fact carries the word.
// The word is matched case-insensitively: the stock list is written in
// lower case and the facts are the operator's own words.
func bubaoReplyRequiredHas(required []string, word string) bool {
	lower := strings.ToLower(word)
	for _, fact := range bubaoRequiredLines(required) {
		if strings.Contains(strings.ToLower(fact), lower) {
			return true
		}
	}
	return false
}

// bubaoReplyNudge tells the model why its first sentence did not count, so
// the second one is a different sentence and not the same one again. The
// problem carries the fix with it (「把「任务」写进去」), because a model
// asked to "改一遍" without being told how answers with the same sentence.
func bubaoReplyNudge(problem string) string {
	return "\n\n上一版不合格：" + problem + "。说这件具体的事，别用套话开头，也别用套话结尾。"
}

// BubaoComposeReplyRequest is the host's fact sheet for one reply.
type BubaoComposeReplyRequest struct {
	// UserText is what the operator typed. It is the task goal as well.
	UserText string `json:"user_text"`
	// Lang is the workbench language: en, zh-Hans, zh-Hant.
	Lang string `json:"lang"`
	// Intent is the steward kind (create_task, schedule, pause, ...).
	Intent string `json:"intent"`
	// TaskName is the board row name for the work being arranged.
	TaskName string `json:"task_name"`
	// Goal is what the task will actually do.
	Goal string `json:"goal"`
	// Files are the attachment names handed to the task.
	Files []string `json:"files"`
	// Schedule is the parsed clock, e.g. 8:30.
	Schedule string `json:"schedule"`
	// Resume lists the open tasks being continued.
	Resume []string `json:"resume"`
	// Place is where the task will run: local, cloud, remote, or mbot.
	Place string `json:"place,omitempty"`
	// Target names the chosen machine, cloud agent, or MBot.
	Target string `json:"target,omitempty"`
	// Required are the fact strings the composed reply must carry verbatim.
	Required []string `json:"required"`
	// Progress is the host-derived progress facts for a status answer
	// (name, step, current activity, elapsed, incidents).
	Progress string `json:"progress,omitempty"`
	// Confirm marks a turn that waits for the operator's confirmation.
	Confirm bool `json:"confirm"`
	// Digest is the P1-3 rolling session summary (session memory only; it
	// never replaces live task facts).
	Digest *BubaoChatDigest `json:"digest,omitempty"`
	// RecentChat is the recent raw chat lines (newest first), kept verbatim
	// so reference questions still point at what was actually said.
	RecentChat []string `json:"recent_chat,omitempty"`
}

// BubaoComposeReplyResult carries the composed sentence. An empty Reply means
// the model did not answer, or its answer did not survive the fact guard, and
// the caller keeps the host's own wording.
type BubaoComposeReplyResult struct {
	Reply  string `json:"reply"`
	Source string `json:"source"`
}

// BubaoComposeReply rewrites one 布宝 reply in 布宝's own voice.
//
// It never fails the turn: any problem returns an empty reply, and the
// workbench keeps the sentence the host wrote.
func (a *App) BubaoComposeReply(req BubaoComposeReplyRequest) BubaoComposeReplyResult {
	if a == nil {
		return BubaoComposeReplyResult{}
	}
	// A confirmation is the operator's to read. It stays exact, and the
	// operator's words may carry a key.
	if req.Confirm {
		return BubaoComposeReplyResult{}
	}
	goal := strings.TrimSpace(req.Goal)
	if goal == "" {
		goal = strings.TrimSpace(req.UserText)
	}
	if goal == "" {
		return BubaoComposeReplyResult{}
	}
	primary, ok := a.bubaoReplyLLMConfig("")
	if !ok {
		return BubaoComposeReplyResult{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), bubaoReplyTotalTimeout)
	defer cancel()
	ask := func(nudge string) (string, error) {
		reply, err := a.bubaoReplyAsk(ctx, primary, req, goal, nudge)
		if err != nil && (isSubAgentRateLimitError(err.Error()) || isSubAgentTransientProviderError(err.Error())) {
			// The pinned model is throttled or down. The settings promise a fall
			// back to MaClaw official auto, so try that once before giving up.
			if fallback, found := a.bubaoReplyLLMConfig("rate_limited"); found && !sameBubaoReplyEndpoint(primary, fallback) {
				log.Printf("[bubao] reply compose falls back to official auto: %v", err)
				reply, err = a.bubaoReplyAsk(ctx, fallback, req, goal, nudge)
			}
		}
		return reply, err
	}
	clean, ok := bubaoReplyCompose(ask, req)
	if !ok {
		return BubaoComposeReplyResult{}
	}
	log.Printf("[bubao] reply composed intent=%s runes=%d", req.Intent, utf8.RuneCountInString(clean))
	bubaoReplyRemember(clean)
	return BubaoComposeReplyResult{Reply: clean, Source: "model"}
}

// bubaoReplyCompose keeps the first sentence that is not a template.
//
// The model is asked at most twice: the second time it is told what was
// wrong with the first answer. When it cannot say it any better, this turn
// keeps the host's own wording — the host sentence at least names the work
// the operator asked for.
func bubaoReplyCompose(ask func(nudge string) (string, error), req BubaoComposeReplyRequest) (string, bool) {
	raw, err := ask("")
	if err != nil {
		log.Printf("[bubao] reply compose failed intent=%s err=%v", req.Intent, err)
		return "", false
	}
	clean, missing := bubaoReplyClean(raw, req.Required)
	if clean == "" {
		log.Printf("[bubao] reply compose rejected intent=%s", req.Intent)
		return "", false
	}
	problem := missing
	if problem == "" {
		problem = bubaoReplyProblem(clean, req.Lang, req.Required)
	}
	if problem == "" {
		return clean, true
	}
	// A template is not a reply. Ask for another sentence once: the model can
	// say the same thing in another way.
	log.Printf("[bubao] reply compose is %s: %q", problem, clean)
	raw, err = ask(bubaoReplyNudge(problem))
	if err != nil {
		log.Printf("[bubao] reply compose retry failed intent=%s err=%v", req.Intent, err)
		return "", false
	}
	second, stillMissing := bubaoReplyClean(raw, req.Required)
	if second == "" {
		log.Printf("[bubao] reply compose retry rejected intent=%s", req.Intent)
		return "", false
	}
	again := stillMissing
	if again == "" {
		again = bubaoReplyProblem(second, req.Lang, req.Required)
	}
	if again != "" {
		log.Printf("[bubao] reply compose gave up intent=%s (%s)", req.Intent, again)
		return "", false
	}
	return second, true
}

// bubaoReplyAsk sends one reply request and returns the raw model text.
func (a *App) bubaoReplyAsk(ctx context.Context, cfg corelib.MaclawLLMConfig, req BubaoComposeReplyRequest, goal string, nudge string) (string, error) {
	systemPrompt := bubaoReplySystemPrompt(req)
	if human := a.profileHumanLayerFor(user.DesktopOwnerID, user.ShadowKindPreferenceOverlay, 300); human != "" {
		systemPrompt += "\n\n用户画像偏好（请顺应沟通方式并避开雷区）：\n" + human
	}
	messages := []interface{}{
		map[string]string{"role": "system", "content": systemPrompt + nudge},
		map[string]string{"role": "user", "content": bubaoReplyFactSheet(req, goal)},
	}
	traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-reply"})
	client := &http.Client{Timeout: bubaoReplyTimeout}
	resp, err := doSimpleLLMRequest(traceCtx, cfg, messages, client, bubaoReplyTimeout)
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", errors.New("bubao reply: empty response")
	}
	return resp.Content, nil
}

// sameBubaoReplyEndpoint tells two configs apart: a fall back that lands on
// the same endpoint is not a retry.
func sameBubaoReplyEndpoint(a, b corelib.MaclawLLMConfig) bool {
	return strings.TrimSpace(a.URL) == strings.TrimSpace(b.URL) &&
		strings.TrimSpace(a.Model) == strings.TrimSpace(b.Model)
}

// bubaoReplyLLMConfig resolves the model 布宝 is bound to. A nil profile stays
// on MaClaw official auto. A provider row that is gone means there is no
// model to call, and the host wording stands.
func (a *App) bubaoReplyLLMConfig(availability string) (corelib.MaclawLLMConfig, bool) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMConfig{}, false
	}
	var profile *corelib.MaclawLLMProfile
	if cfg.MaclawLLMProfiles != nil {
		profile = cfg.MaclawLLMProfiles.Bubao
	}
	// 助手模型优先级：模型搭配 pairing.assistant → 原有 pin → 官方 auto。
	choice := ResolveBubaoPairingAssistantModel(cfg.BubaoModelPairing, profile, cfg.MaclawLLMProviders, availability)
	provider, ok := resolveMaclawLLMProviderByID(cfg.MaclawLLMProviders, choice.ProviderID)
	if !ok {
		return corelib.MaclawLLMConfig{}, false
	}
	resolved := a.materializeMaclawLLMSelection(maclawLLMProfileAssistant, provider, choice.Model)
	if strings.TrimSpace(resolved.URL) == "" || strings.TrimSpace(resolved.Model) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	return attachLightweightHubHint(resolved, llm.TaskFast).WithOwnerModelRoute(), true
}

// bubaoReplySystemPrompt tells the model who it is and what it may not do.
//
// The rules are written so that the sentence lands on the operator's own
// work. A sentence about "this thing" is a form, and the operator said so
// (2026-12-08: 「这件事我交给一个任务去做」and「已经安排好了，任务会每10分钟
// 向你汇报一次状态，我这边会盯着它的执行情况」). The canned sentences are
// named on purpose: a model that is only told what to say reaches for the
// first thing it was given.
func bubaoReplySystemPrompt(req BubaoComposeReplyRequest) string {
	language := bubaoReplyLanguage(req.Lang)
	required := "（无）"
	if lines := bubaoRequiredLines(req.Required); len(lines) > 0 {
		required = strings.Join(lines, "\n")
	}
	return "你是布宝，MaClaw 的管家助手。用户把一件事交给你，你把它变成一个任务去做；你要做的是让用户知道自己托付的事接下来会怎么走。\n\n" +
		"你写给用户看的是一句话回复，规则如下：\n" +
		"- 用" + language + "回答，语气像一个真的管家在回话：具体、亲近、不打官腔。\n" +
		"- 一到两句，越短越好。不要小标题、列表、Markdown、代码块、表情。\n" +
		"- 说这件事本身：把用户交待的那件事讲出来（下面「用户交待的事」那行就是），别拿「这件事」「这活儿」代替内容。\n" +
		"- 不要把用户的话原样抄一遍，用自己的话说这件事是什么。\n" +
		"- 不要用「已经安排好了」「我这边盯着它跑完」这种话，也不要用「我收到了」这种客套开头，更不要许诺「查完我告诉你」「回头我给你」。\n" +
		"- 说这件活现在是什么样：交给谁在做、要做出来的是什么样子；只有真的要产出文件时才提文件落在哪儿，纯查询或问答（比如查天气、查资料）就自然说去查、结果直接贴在这儿，别硬说「落在这台电脑上」。不要保证结果一定如何。\n" +
		"- 换个说法：不要每次都用同一个开头或同一个结尾。\n" +
		"- " + bubaoReplyWarmthRule(language) + "\n" +
		"- " + bubaoReplyTermRule(language) + "\n" +
		"- 下面必须原样保留的句子要一字不改地出现在回复里；别的信息可以换说法。\n" +
		"- 上下文里可能带着「较早对话的摘要」和最近几句原文：只用来回答「刚才说过什么」「之前定的要求是什么」这类会话记忆；摘要不是事实源，任务进度/清单/件数仍以本回合给出的事实为准，用户当前这句话永远优先于摘要。\n" +
		"- 只输出这一句回复本身，不要解释，不要在前后加引号。\n\n" +
		"必须原样保留：\n" + required
}

// bubaoReplyWarmthRule keeps 布宝 on the operator's side of the table: 「您」
// is the form letter of the sentence the operator did not want.
func bubaoReplyWarmthRule(language string) string {
	switch language {
	case "繁體中文":
		return "稱呼用「你」，不要用「您」—— 管家跟主人說話，不是衙門回話。"
	case "English":
		return "Talk to the operator as \"you\", never as a form letter."
	default:
		return "称呼用「你」，不要用「您」—— 管家跟主人说话，不是衙门回话。"
	}
}

// bubaoReplyFactSheet is what the host knows about this turn.
//
// It reads like a note, not like a form: the model turns facts into a
// sentence, and a form invites a sentence that reads like a filled-in field.
func bubaoReplyFactSheet(req BubaoComposeReplyRequest, goal string) string {
	var lines []string
	lines = append(lines, "用户交待的事："+clipBubaoRunes(goal, bubaoReplyGoalMaxRunes))
	if name := strings.TrimSpace(req.TaskName); name != "" {
		lines = append(lines, "这件事的名字："+name)
	}
	lines = append(lines, "安排类型："+bubaoReplyIntentLabel(req.Intent))
	if at := strings.TrimSpace(req.Schedule); at != "" {
		lines = append(lines, "什么时候："+at)
	}
	if len(req.Files) > 0 {
		lines = append(lines, "附件："+strings.Join(req.Files, "、"))
	}
	if len(req.Resume) > 0 {
		lines = append(lines, "接着推进的：")
		lines = append(lines, req.Resume...)
	}
	if place := bubaoReplyPlaceLabel(req.Place); place != "" {
		lines = append(lines, "在哪儿做："+place)
	}
	if target := strings.TrimSpace(req.Target); target != "" {
		lines = append(lines, "交给："+target)
	}
	if progress := strings.TrimSpace(req.Progress); progress != "" {
		lines = append(lines, "任务进度事实："+clipBubaoRunes(progress, 600))
	}
	if digestLines := bubaoChatDigestPromptLines(req.Digest); len(digestLines) > 0 {
		lines = append(lines, "较早对话的摘要（仅作会话记忆，不是事实源；任务状态、进度、清单以本回合事实为准；与用户当前这句话冲突时以当前这句话为准）：")
		lines = append(lines, digestLines...)
	}
	if recentLines := bubaoRecentChatPromptLines(req.RecentChat); len(recentLines) > 0 {
		lines = append(lines, "最近几句原文（从新到旧，保留原话）：")
		lines = append(lines, recentLines...)
	}
	return strings.Join(lines, "\n")
}

// bubaoReplyPlaceLabel names the execution place in the fact sheet.
func bubaoReplyPlaceLabel(place string) string {
	switch strings.TrimSpace(place) {
	case "cloud":
		return "云端 Agent 上"
	case "remote":
		return "远控电脑上"
	case "mbot":
		return "MBot 上"
	case "local":
		return "这台电脑上"
	default:
		return ""
	}
}

// bubaoReplyIntentLabel names the arrangement in a phrase the model can put
// in its own words. A sentence here is a sentence the model will repeat.
func bubaoReplyIntentLabel(intent string) string {
	switch strings.TrimSpace(intent) {
	case "create_task":
		return "一个新任务"
	case "schedule":
		return "一个定时任务"
	case "pause":
		return "让一个任务停下来"
	case "command":
		return "给一个任务补一条命令"
	case "config":
		return "把任务设置调一下"
	case "manage_mbot":
		return "让一个任务照看 MBot"
	case "manage_cloud":
		return "让一个任务照看云端 Agent"
	case "manage_local":
		return "让一个任务照看本机助手"
	case "resume":
		return "接着做没做完的任务"
	default:
		return "一件事"
	}
}

// bubaoReplyTermRule keeps the product term in the reply.
func bubaoReplyTermRule(language string) string {
	switch language {
	case "繁體中文":
		return "提到那件事的时候要說「任務」這兩個字，不要說「事項」。"
	case "English":
		return "Call the work a task: the word task has to be in the reply."
	default:
		return "提到那件事的时候要说「任务」这两个字，不要说「事项」。"
	}
}

// bubaoRequiredLines keeps the facts the reply may not lose.
func bubaoRequiredLines(required []string) []string {
	var out []string
	for _, fact := range required {
		fact = strings.TrimSpace(fact)
		if fact == "" {
			continue
		}
		out = append(out, fact)
	}
	return out
}

// sanitizeBubaoReply is the format guard: markdown, the retired term and a
// sentence that is too long never go on screen.
//
// The facts and the product term are judged by bubaoReplyClean and
// bubaoReplyProblem instead: a sentence that forgot one of them can be asked
// for again, and a whole sentence must not be thrown away for a missing
// word.
func sanitizeBubaoReply(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	if strings.Contains(text, "```") || strings.HasPrefix(text, "#") {
		return ""
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.TrimSpace(text)
	for _, prefix := range []string{"布宝：", "布寶：", "Bubao:", "Bubao："} {
		text = strings.TrimSpace(strings.TrimPrefix(text, prefix))
	}
	if text == "" {
		return ""
	}
	// The UI speaks in tasks. 事项 is the word the product retired.
	if strings.Contains(text, "事项") {
		return ""
	}
	if utf8.RuneCountInString(text) > bubaoReplyMaxRunes {
		return ""
	}
	return text
}

// bubaoReplyClean runs the format guard and reports the fact that did not
// survive.
//
// A missing fact is not fatal: the model is asked again, and told exactly
// which fact to carry ("每10分钟" came back as "每隔10分钟" — the sentence was
// fine, the fact was paraphrased). Markdown, the retired term and a
// too-long sentence stay fatal.
func bubaoReplyClean(raw string, required []string) (string, string) {
	text := sanitizeBubaoReply(raw)
	if text == "" {
		return "", ""
	}
	for _, fact := range bubaoRequiredLines(required) {
		if !strings.Contains(text, fact) {
			return text, "没原样带上「" + fact + "」，把「" + fact + "」原样写进去"
		}
	}
	return text, ""
}

// bubaoReplyLanguage names the language the reply is written in.
func bubaoReplyLanguage(lang string) string {
	normalized := strings.ToLower(strings.TrimSpace(lang))
	switch {
	case strings.Contains(normalized, "hant"), strings.Contains(normalized, "tw"), strings.Contains(normalized, "hk"):
		return "繁體中文"
	case strings.HasPrefix(normalized, "zh"):
		return "简体中文"
	case strings.HasPrefix(normalized, "en"):
		return "English"
	default:
		return "简体中文"
	}
}

// bubaoReplyTaskWord is the product term in that language.
func bubaoReplyTaskWord(language string) string {
	switch language {
	case "繁體中文":
		return "任務"
	case "English":
		return "task"
	default:
		return "任务"
	}
}

// bubaoReplyIsChinese is true for the Chinese locales. The English locale
// keeps the task wording in the prompt without a hard check: the word may
// legitimately read as job there.
func bubaoReplyIsChinese(lang string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh")
}

// clipBubaoRunes bounds a string by rune count.
func clipBubaoRunes(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max])
}
