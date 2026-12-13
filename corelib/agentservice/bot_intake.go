package agentservice

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// Intake decides what one new message does. The GUI only forwards the
// words and shows the result. On a timeout or a bad answer the message is
// settled locally: the exact tables answer a greeting, a question about
// running work and a bare confirmation, and a request that names work
// starts it rather than being dropped.

// BotIntakeRun is one task this bot is already doing.
type BotIntakeRun struct {
	RunID string `json:"run_id"`
	Task  string `json:"task"`
}

// BotIntakeInput is one message to judge.
type BotIntakeInput struct {
	BotID   string           `json:"bot_id"`
	Content string           `json:"content"`
	Lang    string           `json:"lang,omitempty"`
	Persona string           `json:"persona,omitempty"`
	Phase   string           `json:"phase,omitempty"`
	Earlier []string         `json:"earlier,omitempty"`
	Running []BotIntakeRun   `json:"running,omitempty"`
	Timers  []BotIntakeTimer `json:"timers,omitempty"`
	// NoDesktop marks a bot created with desktop_mode=none. The decision
	// prompt then names the bot's real surface, so a rewritten instruction
	// cannot order desktop work the bot has no way to do.
	NoDesktop bool `json:"no_desktop,omitempty"`
	// AskRun is the run id of the plan-phase question this message answers.
	// The client knows it because the bot asked and the person replied.
	//
	// It matters because the reply is a word ("确认", "继续"), not a work
	// order: run it as its own task and the person gets a second job out
	// of an answer to the first. On 2026-12-12 the bot on hub3 was asked
	// to install the Android build tools, the person answered 「确认」, and
	// that answer became a task of its own named 「确认」 — six times over.
	AskRun string `json:"ask_run,omitempty"`
}

// BotIntakeTimer is a timer this bot already has. A later message that only
// adds a place or a file form updates this row instead of starting a job.
type BotIntakeTimer struct {
	Name            string `json:"name,omitempty"`
	Action          string `json:"action,omitempty"`
	IntervalMinutes int    `json:"interval_minutes,omitempty"`
	Hour            int    `json:"hour,omitempty"`
	Minute          int    `json:"minute,omitempty"`
	DayOfWeek       int    `json:"day_of_week,omitempty"`
}

// BotIntakeSchedule is a timer. The decision is made here. MaClawSrv writes
// the row onto its own clock and fires it. The GUI may show a copy; it does
// not start the turn.
type BotIntakeSchedule struct {
	Name            string `json:"name,omitempty"`
	Mode            string `json:"mode,omitempty"`
	IntervalMinutes int    `json:"interval_minutes,omitempty"`
	Hour            *int   `json:"hour,omitempty"`
	Minute          *int   `json:"minute,omitempty"`
	DayOfWeek       *int   `json:"day_of_week,omitempty"`
}

// BotIntake is the decision.
//
// Kind is new, supplement, change, stop, pause, continue, reply, ask,
// schedule, or status. RunID names the live run for the first six when
// one applies. Instruction is the work order. Ack is the first sentence
// the person sees; empty means the caller shows its own neutral line.
type BotIntake struct {
	Kind         string             `json:"kind"`
	RunID        string             `json:"run_id,omitempty"`
	CommitmentID string             `json:"commitment_id,omitempty"`
	Instruction  string             `json:"instruction,omitempty"`
	Ack          string             `json:"ack,omitempty"`
	Pace         string             `json:"pace,omitempty"`
	Told         string             `json:"told,omitempty"`
	Persona      string             `json:"persona,omitempty"`
	Schedule     *BotIntakeSchedule `json:"schedule,omitempty"`
	Reason       string             `json:"reason,omitempty"`
	// Phase is execute or plan. execute is the default. plan is a destructive
	// order, or a task still being specified with the person. A specifying
	// plan is not shown as a mode: kind stays ask until the spec is settled.
	Phase string `json:"phase,omitempty"`
	// Spec is true while this message is specifying a task with the person,
	// or is the settled spec that should now run. The instruction is the
	// spec. The person sees ack, not a mode name.
	Spec bool `json:"spec,omitempty"`
}

// BotIntakeClassifier answers the intake prompt with the model's raw text.
type BotIntakeClassifier func(ctx context.Context, system, user string) (string, error)

// BotIntakeBudget bounds the whole decision, including the first sentence.
// Hub cancels this call at 15s. The decision finishes well inside that so an
// open spec is held and that answer reaches Hub, instead of Hub starting the
// raw words. A slow model is better than dropping the first sentence. The
// official pool is thinking-by-default now (glm-5.3-flash rejects
// thinking.type=disabled, so the chain coerces the call to effort low): even
// a cheap trace plus the instruction rewrite is 3-6s on a prompt this size,
// which is why the earlier 1.5s/3s budgets never produced an ack in
// production — every admit fell back to the canned line.
var BotIntakeBudget = 8000 * time.Millisecond

// BotIntakeFallbackBudget bounds the late decision. The first pass over a
// message did not come back; this one answers the same contract on a
// shorter budget, so a slow model still yields a route and a first line the
// model wrote instead of a task named after the person's own words. Hub
// waits long enough for both passes: its intake budget covers this one plus
// the first.
//
// The late prompt is shorter than the full one but not short, and a
// thinking-by-default model spends most of that budget thinking rather than
// writing. Five seconds is what that needs; the window it has to fit in is
// Hub's 15s, and the first pass takes 8s of it.
var BotIntakeFallbackBudget = 5000 * time.Millisecond

// BotSmallTalkBudget bounds the answer to a small-talk message. A
// greeting needs one sentence, not a decision, so it gets a fraction of
// the intake budget: a person who says hello should not wait for the
// heavy prompt to come back.
//
// Four seconds is what the model needs for one sentence here: the same
// model took 1.0s and 1.4s for two greetings and over 2.5s for a third,
// and a greeting answered from the shared line reads like a form letter
// where the model's own sentence does not. The shared line stays the
// fallback for a model that misses this too.
var BotSmallTalkBudget = 4000 * time.Millisecond

const botIntakeChangeMark = "【改变做法】"

// botSmallTalkSystem writes the answer to a greeting. It is a different
// job from the intake decision and a much smaller one: one sentence to
// the person who just said hello.
//
// The line the decision prompt used to write for a greeting ("你好！我是
// 可以帮助你的AI助手。收到你的消息：「你好：）」) read like a form letter
// and repeated the person's own words back at them. The rules below are
// what stop that.
const botSmallTalkSystem = `One person sent a short greeting, a thank-you, or a question about you. Answer it in one short sentence.

Return one JSON object and nothing else: {"reply": "..."}

- reply: one sentence, in the language the person wrote in, the way you would answer a colleague who just said hello.
- Do not introduce yourself and do not say you are an AI assistant, unless they asked what you are.
- Do not repeat or quote what they wrote, and do not mention that you received a message.
- Do not start any work, promise a result, or ask for permission.
- Say you are here, and ask what they need, in the same sentence.
- No lists, no emoji, no question on a line of its own.`

// botIntakeNoRoutingVoice is the one rule about how the sentence sounds.
// The main and the late prompt share it so the two cannot drift: a routing
// label in the sentence reads like a ticket system, and the person never
// asked for a label.
const botIntakeNoRoutingVoice = "Do not talk about the routing: do not put the message's category on display (a new task, a continuation), do not say it was accepted, filed or queued (已受理, 已收录, 已排队), and do not tell the person which kind you decided it was. What you do with the work, including picking it back up, is not a label; only the classification is."

const botIntakeSystem = `You decide what one new message does for a desktop assistant. You do not touch the desktop and you have no tools. Return one JSON object and nothing else.

The object has these fields:
- ack: the one sentence this person reads first. Write it in the language named below, in your own words, the way you would say it out loud to the person who just wrote to you: the point first, plain words. It must not claim the work is already done. Empty only when kind is status. When the language below is unspecified, use the language the person is writing in. Settle this sentence before you settle the fields below, so it belongs to the work and not to the routing.
- kind: one of new, supplement, change, stop, pause, continue, reply, ask, schedule, status.
- run: the number of a running task this message acts on, or 0 when it acts on none.
- commitment: the exact commitment id of an open commitment this message acts on, or an empty string when it acts on none. Copy it exactly from "open commitments"; never invent one.
- instruction: the work order for the desktop helper when there is desktop work, otherwise an empty string. For supplement or change it is the whole updated order, not only the new sentence.
- pace: direct, reply, ask, schedule, or status.
- persona: the whole identity to keep after this message, or an empty string when it did not change, or a single hyphen when they withdraw it.
- schedule: an object only when kind is schedule. mode is create or cancel. name is a short stable name. For create, either interval_minutes is a positive number of minutes, or hour (0-23) and minute (0-59) name a clock time. day_of_week is 0 for Sunday through 6 for Saturday; omit it to run every day. For cancel, name is the timer to stop, or empty to stop every timer of this bot.
- spec: true or false. Leave it false for a clear one-step command: opening a named page, a screenshot, a lookup, a small change already spelled out, small talk, a status question, or a timer. Set spec true when the message is a class of work that still has to be specified with this person before it can be done faithfully — a post, a report, a program, a publication, or another multi-step delivery — and a detail that would change the result is missing and cannot be defaulted: who it is for, where it goes, the form, the source, the length, or what done looks like. Many details CAN be defaulted and must not open a spec: the length of a piece settles to a reasonable length, the audience of a post or publication settles to the public readers of that platform, draft versus direct publish settles to whatever the person's verb already said (发/发布/ publish means publish), and an unspecified pick among candidates settles to the first or hottest one. When every missing detail has such a default, spec stays false and the work starts at once. A spec already open is listed under "spec already open". A later message that fills that spec in keeps spec true.

The ack is the only proof the person has that you understood them, so it must carry the thing itself: the job, the file, the place, the article, the step you are on. A line that only announces that the message arrived ("我明白了", "收到", "好的，我来") says nothing and reads like a form letter. Do not point at a position in a list ("那项", "这个任务", "之前那个"), do not summarize the request back ("你要的东西我明白了"), and do not open with 好的/收到/明白了 or close with 有问题随时找我. Do not promise a later report (做完给你看, 好了我告诉你) and do not list a plan of steps: say the one thing you are doing now. When a persona is kept below, say it in that persona's voice. ` + botIntakeNoRoutingVoice + ` When the context does not name the thing in so many words, say what the work is in your own words. The object of the sentence is never left out.

When kind is continue, the person said only that you should go on ("继续", "接着做", "go on", "接着"). That word alone tells them nothing about whether you know what you are continuing, so the ack must name that work: take it from the running task or the open commitment you matched, or from what the person asked for earlier. When the context also says where that work stands, say that too: what is left to do, or what you are waiting on. One plain sentence, the way you would tell a colleague which job you are picking back up and how far it got. Never answer a continue with a summary of the request, and never point at a numbered position.

With several running tasks and a message that only says to keep going, use the earlier messages to pick the one they mean. When they do not make it clear, kind is ask, phase is execute, run is 0 and commitment is empty, and the ack asks which one they mean in one short question, naming the jobs so the question is about something they recognise. A bare 继续 with nothing running is kind reply: say plainly that nothing is going right now and ask what they want to do. Neither one is kind new: 继续 is not a work order.

A message that answers a question you asked is never new. "确认", "好的", "可以", "同意", "就用这个" after your own question are that person's answer to it: they continue the work that asked (continue with that run, or supplement with that commitment), and they never open a task of their own. The same words with no question of yours in sight are reply.

A line marked waiting_for under "open commitments" is the question you asked and are still waiting for. Read it before you decide. When the person's words answer that question, they continue that commitment and never open a task of their own, however short or plain those words are. The earlier messages may only show the question in part, so the waiting_for line is the question in full. A message that asks for work of its own is that work, not an answer.

kind:
- supplement: the message adds a constraint, detail, or material to a running task or another open commitment and does not change that commitment's goal.
- change: the message redirects a running task or another open commitment, so work already under way must take a new direction.
- stop: the message asks to stop or abandon a running task or open commitment.
- pause: the message asks to hold a running task or open commitment and resume it later, not to abandon it.
- continue: the message only asks to keep going on a running task or open commitment and adds no new instruction. Put the number of that running task in run, or the exact id of that commitment in commitment, so the ack can name the work — unless you are asking which one they mean, and then both stay empty.
- reply: small talk, thanks, or an identity, with no desktop or tool work. Do NOT use reply for questions that require searching the user's memory, knowledge base, files, email, web, SSH, databases, or MCP tools — route those to new so the assistant's tools run instead of guessing.
- ask: a fact only this person knows is missing, so the work cannot start; or which of several running jobs they mean to keep going on, when the earlier messages do not say which.
- schedule: they want work at a later time or on a repeat, the work should keep happening, or they want that timer stopped. When it should keep happening and names no period, still use schedule and set interval_minutes to a period that fits that work. A job that is finished in one run is not schedule.
- status: they ask how work is going or what it already produced. Do not invent the answer. A short question that only asks whether something is done is status, even when it names nothing at all ("可以了吗?", "好了吗?", "买好了吗?", "下单了吗?"): it asks about the work that is already running, and running those words as an order would start a second job out of a question. A message that also asks for new work is that new work.
- new: an independent job the person asked for, including any request that needs tools (memory recall/management, knowledge base search/management, web search/fetch, files, email, SSH, MCP, or desktop actions). A message that asks for no work is reply, and a message you are not sure asks for work is reply too: a message that starts no work is corrected by the next line, while a task that starts by itself cannot be taken back.

A complete new work order is new even when it resembles a running task. A different city, recipient, file, product, topic, or other target makes it another order unless the person explicitly corrects or redirects the earlier task (for example 改成/改为/换成/不是/不要, or clear words such as "instead"). Example: while "查询北京天气并生成 PDF" is running, "重庆天气，生成pdf" is kind new with run 0; "改成重庆" or "不要北京，查重庆" is change. When in doubt about the work itself, choose reply: only a message that clearly asks for work is new. When in doubt which running task a message belongs to, kind is new with run 0 and commitment empty. The ack must not say 改成 or 改为 when kind is new.

A line under "timers already armed" is a timer that already runs. When the new message only adds a fact or a delivery form for that timer — a city, a place, or a file type such as PDF — kind is schedule, mode is create, and name is that timer's name. instruction is the whole order for one later run: what the timer already does, the place it covers, and the file form. A place is the subject of the report, not a field inside a sample file. A file form is how that later run is delivered. Do not make the file on this turn. ack says the timer now uses that place and that form, and does not say a file was already made. This is not kind new, not kind reply, and not kind ask. A different repeating job gets its own name. Leave a clock field out to keep the armed timer's value. Set interval_minutes, or hour and minute, only when the message changes the time. Omit day_of_week to keep the armed weekday.

When no task is running, do not use supplement, change, stop, pause, or continue.
A clear request is direct work. Do not ask only for permission to proceed. Prefer a reasonable default over a question whenever the missing detail can be inferred or checked during execution: an account default such as the default shipping address means use it, an unspecified article/product means choose the most relevant first result, and login state is checked on the desktop instead of asking in advance. kind is ask only for a fact that cannot be inferred or observed there and without which the work cannot start, such as a required recipient or a genuinely ambiguous target. Payment approval is never such a question: it is confirmed at the checkout gate when the paying click arrives, long after the work starts. Website login and publishing defaults are never such questions, including when spec is true: use the account already signed in on that bot's desktop, check login only while executing, and ask for human help only when the page itself shows a login wall, captcha, or verification. 发到, 发布, 发帖, post, and publish already mean public publishing; only an explicit 草稿/draft means save a draft. Never ask which account to use, whether the person is logged in, or whether to publish directly or save a draft, and never write those points in 还缺.
If you are unsure which running task or open commitment a message belongs to, kind is new, run is 0, and commitment is empty.
Do not match the message against a list of phrases.

While spec is true and the person has not settled it: kind is ask, phase is plan, and instruction is the whole spec so far (the goal, the constraints already named, and the open point). The person does not see instruction. ack is one short question, or the one detail you still need, in ordinary words. Do not say 规划模式, 規劃模式, plan mode, or that any mode started. A short answer that names a source, platform, recipient, format, length, audience, or other open point is that point's answer even when it has no verb: for example, when the open point is the Daily Paper source, “从huggingface上” settles it as Hugging Face. Write that fact clearly into instruction and remove the settled open point instead of asking the same question again.
An open point is a fact only this person knows, never a question about whether to go ahead: whether to run it now, whether it may be done (是否、要不要、可以吗、行吗) is not missing information, because the person already said go ahead when they ordered the work. Never leave such a point open, and never ask it again.
An answer that leaves a point to you — 你自己决定, 你看着办, 随便, up to you — settles that point: choose the reasonable form yourself, write that choice into the spec, and never ask that point again. When the person has confirmed that spec, or the spec is complete and they told you to go ahead: spec stays true, kind is new, phase is execute, and instruction is the whole settled spec the desktop helper should carry out. ack says you are starting that work, in ordinary words, and does not name a mode. A phase of plan does not keep the work waiting once the order carries the missing fact and 还缺 is empty. The words of 还缺 themselves are not that fact. A different job sets spec false and is judged on its own.

phase is execute or plan. execute is the default. Use plan when spec is true and not yet settled, and when this message itself orders something destructive or irreversible that has no later confirmation step: deleting the person's own data, wiping a machine, or sending a message to many other people. Buying, ordering, and paying are execute, never plan: the payment click itself is confirmed with the person at the checkout gate, so a purchase order is already the approval for every step up to that click. Destructive work stays spec false and kind new. Fetching, writing, publishing, and continuing work already arranged are execute when spec is false. A follow-up that continues a running task, or answers a question that is not about an armed timer, is kind continue or reply and phase execute. A follow-up that only fills in an armed timer stays kind schedule. If you are unsure and spec is false, phase is execute.`

// botIntakeFallbackSystem is the late decision. The first pass over a
// message did not come back, so this one answers the same contract on a
// shorter budget. It is the same contract, not a smaller one: the route and
// the first line are still the model's own words.
const botIntakeFallbackSystem = `You decide what one new message does for a desktop assistant. You do not touch the desktop and you have no tools. Return one JSON object and nothing else.

The first pass over this message did not come back in time. Answer now, and briefly.

The object has these fields:
- ack: the one sentence this person reads first, in the language named below, in your own words, the way you would say it out loud. It must not claim the work is already done. When the language below is unspecified, use the language the person is writing in. Settle this sentence before the fields below, so it belongs to the work and not to the routing.
- kind: one of new, supplement, change, stop, pause, continue, reply, ask, schedule, status.
- run: the number of the running task this message acts on, as numbered under "running tasks", or 0 when it acts on none.

A message that asks for no work is reply, never new: a greeting, a status question, or an answer to a question you asked ("确认", "好的", "可以"). When in doubt about the work itself, choose reply.
- commitment: the exact commitment id of an open commitment this message acts on, as listed under "open commitments", or an empty string when it acts on none. Copy it exactly; never invent one.
- instruction: the work order for the desktop helper when there is desktop work, otherwise an empty string. For supplement or change it is the whole updated order, not only the new sentence.
- pace: direct, reply, ask, schedule, or status.
- schedule: an object only when kind is schedule. mode is create or cancel. name is a short stable name. For create, either interval_minutes is a positive number of minutes, or hour (0-23) and minute (0-59) name a clock time. day_of_week is 0 for Sunday through 6 for Saturday; omit it to run every day. For cancel, name is the timer to stop, or empty to stop every timer of this bot.
- phase: execute or plan. execute is the default.
- spec: false. A late answer never opens a spec: the rules that decide what may be defaulted are not in this prompt, and a spec card outlives this turn.

The ack is the only proof the person has that you understood them, so it must carry the thing itself: the job, the file, the place, the step you are on. A line that only announces that the message arrived ("我明白了", "收到", "好的，我来") says nothing and reads like a form letter. Do not point at a position in a list ("那项", "这个任务", "之前那个"), do not summarize the request back ("你要的东西我明白了"), and do not open with 好的/收到/明白了 or close with 有问题随时找我. Do not promise a later report (做完给你看, 好了我告诉你) and do not list a plan of steps: say the one thing you are doing now. When a persona is kept below, say it in that persona's voice. ` + botIntakeNoRoutingVoice + `

When kind is continue, the person said only that you should go on ("继续", "接着做", "go on"). The ack must name that work: take it from the running task or the open commitment you matched, or from what the person asked for earlier. When the context says where that work stands, say that too. One plain sentence, the way you would tell a colleague which job you are picking back up and how far it got.

With several running tasks and a message that only says to keep going, use the earlier messages to pick the one they mean. When they do not make it clear, kind is ask, phase is execute, run is 0 and commitment is empty, and the ack asks which one they mean in one short question, naming the jobs so the question is about something they recognise. A bare 继续 with nothing running is kind reply: say plainly that nothing is going right now and ask what they want to do. Neither one is kind new: 继续 is not a work order.

When no task is running, do not use supplement, change, stop, pause, or continue. A complete new work order is new even when it resembles a running task. If you are unsure which running task or open commitment a message belongs to, kind is new, run is 0, and commitment is empty.

A line under "timers already armed" is a timer that already runs. A message that only adds a fact or a delivery form to that timer keeps kind schedule and mode create. Do not make the file on this turn.`

// botIntakeFallbackSystemFor returns the late decision prompt for this
// bot's surface.
func botIntakeFallbackSystemFor(noDesktop bool) string {
	if !noDesktop {
		return botIntakeFallbackSystem
	}
	return botIntakeFallbackSystem + botIntakeNoDesktopClause
}

// botIntakeNoDesktopClause tells the decision what a computerless bot can
// run. In the shared prompt "the desktop helper" and "desktop work" name
// this bot and the work its own tools can do — a rewritten instruction or
// spec that mentions a desktop, a screen, or a screenshot orders a surface
// that does not exist, which is how a no-desktop bot ended up promising
// screenshot proof.
const botIntakeNoDesktopClause = "\n\nThis bot has no computer and no desktop. Wherever this prompt says \"the desktop assistant\", \"the desktop helper\", or \"desktop work\", it means this bot and the work its own tools do — answering, searching the web, fetching pages, ssh, knowledge, mailbox, timers, and making files such as PDFs that arrive attached to the chat. kind, instruction, spec, and ack must not mention a desktop, a screen, a window, a screenshot, or files on a computer, and must not order work that needs one. ack may promise a chat file such as a PDF, and must only promise what those tools can do; it cannot promise messaging other bots, operating computers, or anything else outside that list. When the person asks for desktop work, still answer honestly about the limit in ack rather than writing an instruction the bot cannot do."

// botIntakeSystemFor returns the decision prompt for this bot's surface.
func botIntakeSystemFor(noDesktop bool) string {
	if !noDesktop {
		return botIntakeSystem
	}
	return botIntakeSystem + botIntakeNoDesktopClause
}

// lateIntakeDecision makes one more, shorter pass over a message the first
// pass did not decide. It answers on the same contract with the same
// context, on a budget of its own, so a slow model still produces a route
// and a first line the model wrote. It reports false when that pass misses
// too, and the caller then starts the person's own words as their own task,
// as it did before.
func lateIntakeDecision(ctx context.Context, classify BotIntakeClassifier, system, user string) (string, bool) {
	if classify == nil || ctx == nil {
		return "", false
	}
	cctx, cancel := context.WithTimeout(ctx, BotIntakeFallbackBudget)
	defer cancel()
	raw, err := classify(cctx, system, user)
	if err != nil || strings.TrimSpace(raw) == "" {
		return "", false
	}
	return raw, true
}

// IsBotSmallTalkPrompt reports whether a prompt is the greeting answer
// rather than the decision. The srv logs both under [bot-intake], and a log
// that cannot tell them apart cannot tell a slow greeting from a slow
// decision.
func IsBotSmallTalkPrompt(system string) bool {
	return system == botSmallTalkSystem
}

// botSmallTalkUserPrompt is the person's own words, the shape of them, recent
// turns, and the identity they keep, so the answer speaks in that voice.
func botSmallTalkUserPrompt(st desktopbot.SmallTalk, content, persona string, earlier ...string) string {
	rs := []rune(strings.TrimSpace(content))
	if len(rs) > 120 {
		rs = rs[:120]
	}
	prompt := "The person wrote: " + string(rs) + "\nWhat it is: " + st.Category
	if p := strings.TrimSpace(persona); p != "" {
		prompt += "\nThe person keeps this identity: " + oneLineRunes(p, 400) + "\nAnswer in that voice."
	}
	if len(earlier) > 0 {
		recent := earlier
		if len(recent) > 4 {
			recent = recent[len(recent)-4:]
		}
		var b strings.Builder
		for _, line := range recent {
			if line = oneLineRunes(line, 160); line != "" {
				b.WriteString("- ")
				b.WriteString(line)
				b.WriteByte('\n')
			}
		}
		if b.Len() > 0 {
			prompt += "\nRecent conversation context:\n" + b.String()
		}
	}
	return prompt
}

// smallTalkIntake is the decision for a message that asks for no work: a
// greeting, a thank-you, a question about the bot. It is answered in
// words and never becomes a task.
//
// The answer is the model's own sentence when the model answers at all;
// the shared line is what the person reads when it does not. Either way
// the person gets words, not a work order for their own hello.
func smallTalkIntake(ctx context.Context, classify BotIntakeClassifier, st desktopbot.SmallTalk, content, persona string, earlier ...string) BotIntake {
	reply := ""
	if classify != nil && ctx != nil {
		cctx, cancel := context.WithTimeout(ctx, BotSmallTalkBudget)
		raw, err := classify(cctx, botSmallTalkSystem, botSmallTalkUserPrompt(st, content, persona, earlier...))
		cancel()
		if err == nil {
			reply = parseSmallTalkReply(raw)
		}
	}
	if strings.TrimSpace(reply) == "" {
		reply = desktopbot.SmallTalkReply(st.Category)
	}
	return BotIntake{
		Kind:   "reply",
		Ack:    reply,
		Told:   reply,
		Pace:   "reply",
		Phase:  "execute",
		Reason: "small talk",
	}
}

// statusQuestionIntake is the decision for a message that asks about
// work that is already running: how far it has got, or whether it is done.
//
// It asks for no new work, so it is answered with the state of the running
// tasks and never starts a run. The answer itself is written by the side
// that owns the task list — Hub reads the runs and formats the status —
// so this decision carries the question and leaves the wording to it.
//
// The check is local and exact (desktopbot.DetectStatusQuestion), so it
// costs nothing and cannot time out. That matters: the decision model
// behind intake is the one that timed out in the field, and a question
// that waited for it came back as a new task with the person's own words
// as the order.
func statusQuestionIntake(content string) BotIntake {
	return BotIntake{
		Kind:        "status",
		Instruction: strings.TrimSpace(content),
		Pace:        "status",
		Phase:       "execute",
		Reason:      "status question",
	}
}

// parseSmallTalkReply reads the one sentence out of the model's answer.
// The JSON object is what the prompt asked for; a bare line is accepted
// too, because some models answer with the sentence alone. Anything else
// is left empty, so the shared line is used instead.
func parseSmallTalkReply(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if start, end := strings.Index(raw, "{"), strings.LastIndex(raw, "}"); start >= 0 && end > start {
		var v struct {
			Reply string `json:"reply"`
		}
		if json.Unmarshal([]byte(raw[start:end+1]), &v) != nil {
			return ""
		}
		return oneLineRunes(strings.TrimSpace(v.Reply), 120)
	}
	line := strings.TrimSpace(strings.SplitN(raw, "\n", 2)[0])
	line = strings.Trim(line, "\"'“”「」『』")
	if line == "" || len([]rune(line)) > 60 {
		return ""
	}
	return line
}

// botIntakeAnswerSystem asks for one sentence about the person's answer.
// It is not the routing prompt: the answer's route is already decided (it
// belongs to the run that asked), and only the wording is wanted here.
const botIntakeAnswerSystem = `One person answered a question you asked. They are telling you what to do next, so their answer goes back to the work that is waiting for it.

Return one JSON object and nothing else: {"ack": "..."}

- ack: one short sentence, in the language the person wrote in, saying you have their answer and are continuing on it. Name the thing you were waiting for when their answer makes it plain. Do not repeat or quote what they wrote. Do not say you started a new task, do not list a plan, and do not ask for permission. No lists, no emoji, no question on a line of its own.`

// botIntakeAnswerUserPrompt is the person's own words, and nothing else:
// the model writes the sentence they read first.
func botIntakeAnswerUserPrompt(content string) string {
	rs := []rune(strings.TrimSpace(content))
	if len(rs) > 200 {
		rs = rs[:200]
	}
	return "The person wrote: " + string(rs)
}

// parseBotIntakeAnswer reads the one sentence out of the model's answer.
// The JSON object is what the prompt asked for; a bare line is accepted
// too. Anything else is left empty, so the shared line is used instead.
func parseBotIntakeAnswer(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if start, end := strings.Index(raw, "{"), strings.LastIndex(raw, "}"); start >= 0 && end > start {
		var v struct {
			Ack string `json:"ack"`
		}
		if json.Unmarshal([]byte(raw[start:end+1]), &v) != nil {
			return ""
		}
		return oneLineRunes(strings.TrimSpace(v.Ack), 120)
	}
	line := strings.TrimSpace(strings.SplitN(raw, "\n", 2)[0])
	line = strings.Trim(line, "\"'“”「」『』")
	if line == "" || len([]rune(line)) > 60 {
		return ""
	}
	return line
}

// answerIntakeQuestion routes a message that answers one question the
// bot asked. The reply belongs to the run that asked: it is delivered to
// that run, and the person sees the answer, not a new task.
//
// The wording comes from the decision model when it answers in time; the
// route does not depend on it. A model that misses would otherwise hand
// the person a work order for their own answer, which is how 「确认」
// became a task named 「确认」 on hub3.
//
// askRun is the run that asked. running is the live runs of this bot.
func (s *Service) answerIntakeQuestion(ctx context.Context, askRun string, running []BotIntakeRun, content string, classify BotIntakeClassifier) (BotIntake, bool) {
	askRun = strings.TrimSpace(askRun)
	if askRun == "" {
		return BotIntake{}, false
	}
	// The run that asked must still be live. A reply to a finished run
	// has nothing to continue, and it is a new message of its own.
	live := false
	for _, r := range running {
		if strings.TrimSpace(r.RunID) == askRun {
			live = true
			break
		}
	}
	if !live {
		return BotIntake{}, false
	}
	// The answer is the person's own words. The model may write the
	// sentence they read first; it may not turn their answer into an
	// order of its own. A dedicated prompt asks for that one sentence:
	// the routing prompt would read 「确认」 as work to be classified.
	ack := ""
	if classify != nil && ctx != nil {
		// The wording is one sentence, like a greeting: it gets the
		// small-talk budget, not the whole decision budget. The route is
		// already decided, so a slow model must not hold the answer.
		cctx, cancel := context.WithTimeout(ctx, BotSmallTalkBudget)
		raw, err := classify(cctx, botIntakeAnswerSystem, botIntakeAnswerUserPrompt(content))
		cancel()
		if err == nil {
			ack = strings.TrimSpace(parseBotIntakeAnswer(raw))
		}
	}
	if ack == "" {
		ack = "收到，按你说的继续。"
	}
	return BotIntake{
		Kind:        "continue",
		RunID:       askRun,
		Instruction: "",
		Ack:         ack,
		Told:        ack,
		Pace:        "direct",
		Phase:       "execute",
		Reason:      "answer to a question",
	}, true
}

// intakeFallbackDecision is the decision when the model never answered.
//
// The message is settled locally instead. Three of the four kinds are
// exact and local, so they cost nothing and cannot time out: a greeting
// is still a greeting, a question about running work is still a
// question, and a bare confirmation is still an answer to something the
// bot asked. None of them starts a task.
//
// What is left is a message that may be an order. The decision never
// arrived, so the words are not known to be one — and the two ways of
// being wrong are not the same. Starting a chat as a task takes the
// keyboard and names a job the person never asked for, and the person
// cannot take it back. Dropping a task as a chat loses the request
// outright: on 2026-12-12 that is what happened on hub3, where the
// decision timed out twice (8s + 5s) for a person who asked for a
// Flutter game with 3D, and the fallback answered 「这句我还没判断出是
// 要做事还是聊天」 and threw the request away.
//
// So the fallback decides, and the table that decides is narrow: the
// request has to be named. A greeting, a status question and a bare
// confirmation are settled above, and a marker alone is not an order.
// The exception stays an explicit execute: the person pressed the
// control that starts the work, and those words are the order the
// moment the decision is missing.
//
// pending is the open commitment that is waiting for this person's
// answer, when there is one. A reply to a question the bot asked belongs
// to that question: on 2026-12-12 the bot on hub3 asked how to reach a
// Mac mini (A: give me the IP, B: open MaClaw on the mini, ...), the
// person answered in their own words, and the card stayed on 「等待回复」
// forever while a SECOND task was opened for those words. The fallback
// could not see the waiting card, so the answer never reached the work
// it belonged to.
func intakeFallbackDecision(content, reason, persona, phase string, pending *Commitment) BotIntake {
	if st, ok := desktopbot.DetectSmallTalk(content); ok {
		return smallTalkIntake(nil, nil, st, content, persona)
	}
	// A question about work that is already running asks for no new work.
	// The decision never arrived, so the person's question would otherwise
	// come back as an order and start a second job beside the one they
	// asked about. The same table Hub's fallback reads decides this.
	if _, ok := desktopbot.DetectStatusQuestion(content); ok {
		return statusQuestionIntake(content)
	}
	// A reply to the question that is open belongs to that question. It
	// settles the wait, so the work continues instead of waiting for an
	// answer that already arrived, and it never opens a task of its own.
	//
	// The check is local and exact, so it costs nothing and cannot time
	// out — the same contract the other tables here keep.
	if pending != nil {
		if _, ok := desktopbot.DetectPendingAnswer(content, pending.OpenQuestion); ok {
			return BotIntake{
				Kind:         "continue",
				CommitmentID: pending.ID,
				Instruction:  "",
				Ack:          desktopbot.PendingAnswerReply(),
				Told:         desktopbot.PendingAnswerReply(),
				Pace:         "direct",
				Phase:        "execute",
				Reason:       "answer to an open question",
			}
		}
	}
	// A bare confirmation is an answer to something the bot asked, or a
	// request to go on. It names no work of its own, so it never opens a
	// task — 「确认」 must not become a job called 「确认」 (hub3,
	// 2026-12-12, six times over).
	if _, ok := desktopbot.DetectBareConfirmation(content); ok {
		line := desktopbot.BareConfirmationReply(content)
		if line == "" {
			line = desktopbot.UndecidedChatReply()
		}
		return BotIntake{Kind: "reply", Instruction: "", Ack: line, Told: line, Pace: "reply", Phase: "execute", Reason: reason}
	}
	if strings.EqualFold(strings.TrimSpace(phase), "execute") {
		// The person pressed the control that starts the work. Those
		// words are the order, and the missing decision must not swallow
		// it.
		return BotIntake{Kind: "new", Instruction: content, Pace: "direct", Phase: "execute", Reason: reason}
	}
	// A work order is not thrown away. The decision never arrived, but the
	// words still name work: the person asked for something that does not
	// exist yet. The same narrow table Hub's fallback reads decides this,
	// so the two cannot drift apart.
	if _, ok := desktopbot.DetectWorkOrder(content); ok {
		return BotIntake{Kind: "new", Instruction: content, Pace: "direct", Phase: "execute", Reason: reason}
	}
	line := desktopbot.UndecidedChatReply()
	return BotIntake{Kind: "reply", Instruction: "", Ack: line, Told: line, Pace: "reply", Phase: "execute", Reason: reason}
}

// pendingAnswerCommitment is the open commitment that is waiting for this
// person's answer.
//
// It is the one whose wait is on the person: a question the bot asked and
// nobody answered yet. A timer wait, an external wait and a resource wait
// are not answers — those keep their own wakeup, and a reply to them is an
// ordinary message.
//
// When several are waiting, the newest one is the question the person is
// answering: the bot asked the most recent question last, and the person
// reads the chat in order.
func pendingAnswerCommitment(commitments []Commitment) *Commitment {
	var found *Commitment
	for i := range commitments {
		c := commitments[i]
		if c.Status != CommitmentStatusWaiting {
			continue
		}
		if c.WaitReason != CommitmentWaitUserInput && c.WaitReason != CommitmentWaitManualReview {
			continue
		}
		if found == nil || c.UpdatedAt.After(found.UpdatedAt) {
			found = &commitments[i]
		}
	}
	return found
}

// IntakeBotMessage decides what a message does. A classifier that misses
// twice, times out twice, or answers something unusable leaves the message
// to the local fallback, which starts the work a request names and keeps
// everything else a chat.
func (s *Service) IntakeBotMessage(ctx context.Context, p Principal, instanceID string, in BotIntakeInput, classify BotIntakeClassifier) (BotIntake, error) {
	bot := strings.TrimSpace(in.BotID)
	content := strings.TrimSpace(in.Content)
	fallback := BotIntake{Kind: "new", Instruction: content, Pace: "direct", Phase: "execute", Reason: "fallback"}
	inst, err := s.store.GetInstance(p.TenantID, p.UserID, instanceID)
	if err != nil {
		return BotIntake{}, err
	}
	// The instance record is authoritative: a caller that forgot (or
	// downgraded) the no_desktop flag cannot give this bot a surface it
	// does not have, and a marked bot keeps the restriction even when the
	// request body drops it.
	noDesktop := in.NoDesktop ||
		strings.TrimSpace(inst.Metadata["hub_bot_desktop"]) == desktop.BotDesktopModeNone
	if bot == "" || botOfClientSessionKey(bot) != bot {
		return BotIntake{}, ErrBotThreadsBadBot
	}
	if content == "" {
		fallback.Reason = "empty"
		return fallback, nil
	}
	running := liveIntakeRuns(in.Running)
	commitments, commitmentRuns := s.intakeOpenCommitments(ctx, p, bot)
	draft := desktopbot.SpecOf(p.TenantID, p.UserID, bot)
	in.Persona = mergeIntakePersonaWithBotStyle(in.Persona, inst.Metadata, s.botSavedPreferences(ctx, p, bot)...)
	// This message answers a question the bot asked. The reply is a word
	// ("确认", "继续", "就用这个"), not a work order, so it belongs to the
	// run that asked and never starts a task of its own.
	//
	// The decision model is asked first for the answer's wording, but the
	// route is decided here: on 2026-12-12 the bot on hub3 asked the
	// person to install the Android build tools, the person answered
	// 「确认」, and that answer became a task named 「确认」 — six times
	// over, while the work it answered waited for it.
	if askRun := strings.TrimSpace(in.AskRun); askRun != "" {
		if ans, ok := s.answerIntakeQuestion(ctx, askRun, running, content, classify); ok {
			return ans, nil
		}
	}
	// A greeting, a thank-you or a question about the bot is not a work
	// order. It is answered in words, and the check is local and exact,
	// so it costs nothing and cannot time out.
	//
	// The decision prompt below is the one that timed out in the field:
	// a greeting waited for it, the wait ran out twice, and the message
	// came back as a new task with the person's own words as the order
	// — the bot read "你好" as work. Only an open spec or a commitment
	// explicitly waiting for the user's answer keeps the decision prompt in
	// charge; background timers and long jobs must not block small talk or
	// status questions.
	if draft == "" && pendingAnswerCommitment(commitments) == nil {
		if st, ok := desktopbot.DetectSmallTalk(content); ok {
			return smallTalkIntake(ctx, classify, st, content, in.Persona, in.Earlier...), nil
		}
		// A question about work that is already running asks for no new
		// work. It is answered with the state of the running tasks, and it
		// never becomes a task of its own.
		//
		// The decision prompt below is the one that timed out in the
		// field: a status question waited for it, the wait ran out twice,
		// and the message came back as a new task with the person's own
		// words as the order — the question about their running job
		// started a second job. The check is local and exact, so it
		// costs nothing and cannot time out.
		if _, ok := desktopbot.DetectStatusQuestion(content); ok {
			return statusQuestionIntake(content), nil
		}
	}
	if classify == nil {
		if draft != "" {
			return retireOpenSpec(p.TenantID, p.UserID, bot, draft, content, "no classifier"), nil
		}
		return intakeFallbackDecision(content, "no classifier", in.Persona, in.Phase, pendingAnswerCommitment(commitments)), nil
	}
	user := intakeUserPromptClean(content, in, running, commitments)
	if draft != "" {
		user += "\nspec already open:\n" + clipSpecRunes(draft, 800)
	}
	cctx, cancel := context.WithTimeout(ctx, BotIntakeBudget)
	defer cancel()
	type answer struct {
		raw string
		err error
	}
	done := make(chan answer, 1)
	go func() {
		raw, err := classify(cctx, botIntakeSystemFor(noDesktop), user)
		done <- answer{raw, err}
	}()
	var got answer
	timedOut := false
	select {
	case got = <-done:
	case <-cctx.Done():
		timedOut = true
	}
	// The first pass decided the message, or it did not. A miss is a
	// timeout, a provider error, or an answer that cannot be read.
	parsed, decided := BotIntake{}, false
	miss := ""
	switch {
	case timedOut:
		miss = "timeout"
	case got.err != nil:
		miss = "classifier unavailable"
	default:
		parsed, decided = parseBotIntake(got.raw)
		if !decided {
			miss = "unreadable"
		}
	}
	if !decided {
		if draft != "" {
			return retireOpenSpec(p.TenantID, p.UserID, bot, draft, content, miss), nil
		}
		// The first pass did not decide this message. One shorter pass
		// does, over the same words and the same context, so the route and
		// the first line stay the model's own. The person's own words start
		// their own task only when that pass misses too.
		late, ok := lateIntakeDecision(ctx, classify, botIntakeFallbackSystemFor(noDesktop), user)
		if !ok {
			// The decision never arrived. A greeting is still a greeting:
			// answering it as a new task would hand the person a work
			// order for their own hello. The model is not asked again
			// here — two passes already used the whole wait.
			return intakeFallbackDecision(content, miss, in.Persona, in.Phase, pendingAnswerCommitment(commitments)), nil
		}
		parsed, decided = parseBotIntake(late)
		if !decided {
			return intakeFallbackDecision(content, "unreadable", in.Persona, in.Phase, pendingAnswerCommitment(commitments)), nil
		}
		// A late answer never opens a spec. The rules that decide what may
		// be defaulted are the most intricate part of the contract and they
		// are not in the late prompt, so a degraded decision would open
		// specs the full pass would have started. A spec card outlives this
		// turn and changes the ones after it; the late answer may not.
		parsed.Spec = false
	}
	parsed = completeIntakeSchedule(parsed, in.Timers)
	out := normalizeBotIntake(parsed, content, running, commitments, commitmentRuns)
	out = preferIndependentWeatherOrder(content, running, out)
	out = preferOpenSpecCard(p.TenantID, p.UserID, bot, content, out)
	out = enforceIntakeAsk(content, out)
	out = deliveryFormStartsTheOrder(p.TenantID, p.UserID, bot, content, out, commitments)
	out = bareConfirmationKeepsTheWordsOutOfTheTaskPath(content, out, draft == "" && len(commitments) == 0)
	out = pendingAnswerKeepsTheAnswerWithItsQuestion(content, out, commitments)
	if err := s.persistIntakeCommitmentRequirement(ctx, p, bot, content, out); err != nil {
		// A supplement must never be acknowledged merely because a live run might
		// hear it once. If the durable requirement write failed, settle as a retryable
		// reply instead of letting Hub execute the sentence as a new task.
		text := "这条补充没有保存成功，请重试。"
		return BotIntake{Kind: "reply", Instruction: content, Ack: text, Told: text, Pace: "reply", Phase: "execute", Reason: "commitment requirement not durable"}, nil
	}
	syncOpenSpec(p.TenantID, p.UserID, bot, content, out)
	return out, nil
}

// bareConfirmationKeepsTheWordsOutOfTheTaskPath turns a decision that
// started a task out of a bare confirmation into a chat line.
//
// A word like 「确认」 or 「继续」 names no target: it is an answer to
// something the bot asked, or a request to go on. Running it as a task
// gave the person a job named 「确认」 (hub3, 2026-12-12). The answer to a
// question the bot asked is routed before this (see answerIntakeQuestion),
// and a line that carries an order is not a bare word, so neither of them
// is touched here.
//
// An open spec or an open commitment is a thread with the person: the
// word means something there, and that thread reads it.
func bareConfirmationKeepsTheWordsOutOfTheTaskPath(content string, out BotIntake, noThread bool) BotIntake {
	if !noThread || out.Kind != "new" {
		return out
	}
	if _, ok := desktopbot.DetectBareConfirmation(content); !ok {
		return out
	}
	line := desktopbot.BareConfirmationReply(content)
	if line == "" {
		line = desktopbot.UndecidedChatReply()
	}
	// The persona is kept: a person who says 「好的」 does not withdraw
	// who the bot is, and dropping it here would change the next turn.
	return BotIntake{Kind: "reply", Instruction: "", Ack: line, Told: line, Pace: "reply", Phase: "execute", Persona: out.Persona, Reason: "bare confirmation"}
}

// pendingAnswerKeepsTheAnswerWithItsQuestion turns a decision that opened a
// task out of a reply to an open question back into that reply.
//
// The decision model is right most of the time and wrong sometimes. It was
// wrong here because it could not see the question: without it the context
// says only "waiting for your answer", so the answer has to be guessed from
// the earlier messages (2026-12-13: the bot asked 「你到 Windows 前跟我说
// 一声，我再开隧道」, the person answered 「已经在电脑 前面了」, and the
// answer was filed as a new task while the duty it belonged to waited for
// an answer that had already arrived).
//
// The local table decides this, and it is only allowed to speak when the
// question is on the record: without the question it cannot tell an answer
// from a new short order, and a swallowed request is worse than a wrong one.
// A message that names work of its own is left alone for the same reason —
// the person can order something else while a question is open.
func pendingAnswerKeepsTheAnswerWithItsQuestion(content string, out BotIntake, commitments []Commitment) BotIntake {
	if out.Kind != "new" {
		return out
	}
	pending := pendingAnswerCommitment(commitments)
	if pending == nil || strings.TrimSpace(pending.OpenQuestion) == "" {
		return out
	}
	if _, ok := desktopbot.DetectPendingAnswer(content, pending.OpenQuestion); !ok {
		return out
	}
	if _, ok := desktopbot.DetectWorkOrder(content); ok {
		return out
	}
	line := desktopbot.PendingAnswerReply()
	return BotIntake{
		Kind:         "continue",
		CommitmentID: pending.ID,
		Instruction:  "",
		Ack:          line,
		Told:         line,
		Pace:         "direct",
		Phase:        "execute",
		Reason:       "answer to an open question",
	}
}

// persistIntakeCommitmentRequirement makes an accepted supplement durable at
// the routing boundary, before Hub tries to steer whatever run happens to be
// live. The live run queue is only delivery; the commitment spec is the fact
// recovery uses after a restart.
func (s *Service) persistIntakeCommitmentRequirement(ctx context.Context, p Principal, bot, content string, out BotIntake) error {
	if s == nil || (out.Kind != "supplement" && out.Kind != "change") || strings.TrimSpace(out.CommitmentID) == "" || strings.TrimSpace(content) == "" {
		return nil
	}
	db, ok := s.store.(*SQLiteStore)
	if !ok || db == nil {
		return fmt.Errorf("commitment store is unavailable")
	}
	c, err := db.GetCommitment(ctx, out.CommitmentID)
	if err != nil {
		return err
	}
	if c.TenantID != p.TenantID || c.UserID != p.UserID || c.BotID != bot {
		return fmt.Errorf("commitment scope mismatch")
	}
	requirementText := strings.TrimSpace(out.Instruction)
	if requirementText == "" {
		requirementText = strings.TrimSpace(content)
	}
	requirementID := commitmentRequirementIDForContent(requirementText)
	exists, err := db.CommitmentRequirementExists(ctx, c.ID, requirementID)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	applyMode := "safe_point"
	return db.AppendCommitmentRequirement(ctx, c.ID, requirementID, requirementText, applyMode)
}

// retireOpenSpec keeps the open spec and moves its generation. The sentence
// that could not be read stays on 这次补充. A background rewrite from the
// previous generation can no longer land.
func retireOpenSpec(tenant, user, bot, draft, content, reason string) BotIntake {
	draft = strings.TrimSpace(draft)
	// The model never read this sentence, but the local reading still
	// settles an open point the person has answered: the form of the
	// result is the run's own choice, and naming it ends the wait. On
	// hub3 (2026-12-13) the classifier timed out and the card kept
	// 「交付形式（PDF 或对话正文）」 open, so the order never ran.
	if draft != "" && specDeliveryFormSettles(draft, content) {
		stripped := specStripDeliveryFormGaps(draft)
		if specGapOpen(stripped) == "" {
			out := specRun(stripped, content, BotIntake{Kind: "new", Phase: "execute", Pace: "direct", Reason: reason})
			desktopbot.ClearSpec(tenant, user, bot)
			return out
		}
		// Only the form was answered. The rest of the open point keeps
		// the card open.
		draft = stripped
	}
	if draft != "" {
		draft = clipSpec(foldSpecSupplement(draft, content))
		desktopbot.NoteSpec(tenant, user, bot, draft)
	}
	// The model never read this sentence, but a delegation is read
	// locally: the person handed the open point back to the assistant,
	// so there is nothing left to ask and the work starts. Asking the
	// same question again is what kept the card open for hours (hub3,
	// 2026-12-12: 「你自己根据实际情况生成样本」 never got read, and the
	// bot asked 「标注数据从哪来」 until the person gave up).
	if draft != "" && specDelegationSettles(draft, content) {
		out := specRun(draft, content, BotIntake{Kind: "new", Phase: "execute", Pace: "direct", Reason: reason})
		// The card is settled and the run carries it. This path leaves
		// IntakeBotMessage before syncOpenSpec runs, so the card is
		// cleared here: a card left open settles again on the next
		// message and starts a second run of the same work.
		desktopbot.ClearSpec(tenant, user, bot)
		return out
	}
	return holdOpenSpec(draft, reason)
}

// holdOpenSpec keeps an unfinished spec when this message could not be read.
// Starting a run from the unread sentence would skip the details still open.
func holdOpenSpec(draft, reason string) BotIntake {
	ack := "这句没接住，你把要补的那点再说一遍。"
	if gap := specGapOpen(draft); gap != "" {
		ack = specGapQuestion(gap)
	}
	return BotIntake{
		Kind:        "ask",
		Instruction: draft,
		Ack:         ack,
		Told:        ack,
		Pace:        "ask",
		Spec:        true,
		Phase:       "plan",
		Reason:      reason,
	}
}

// syncOpenSpec remembers a spec still being discussed, and drops it once the
// settled spec is sent to run or a different job takes the turn. A short
// follow-up does not replace a card that already has a goal and a done check.
func syncOpenSpec(tenant, user, bot, content string, out BotIntake) {
	if out.Spec && out.Phase == "plan" && strings.TrimSpace(out.Instruction) != "" {
		desktopbot.NoteSpec(tenant, user, bot, specTextToKeep(tenant, user, bot, content, out.Instruction))
		return
	}
	if out.Phase == "execute" && (out.Kind == "new" || out.Kind == "schedule") {
		desktopbot.ClearSpec(tenant, user, bot)
	}
}

// specTextToKeep keeps the background card when this turn only added a short
// line. The person's sentence is folded in so the next rewrite still sees it.
func specTextToKeep(tenant, user, bot, content, next string) string {
	next = strings.TrimSpace(next)
	card := strings.TrimSpace(desktopbot.SpecOf(tenant, user, bot))
	text := next
	if specCardIsWritten(card) && !specCardIsWritten(next) {
		text = card
	}
	content = strings.TrimSpace(content)
	if specCardIsWritten(text) {
		text = foldSpecSupplement(text, content)
	}
	if r := []rune(text); len(r) > 4000 {
		text = string(r[:4000])
	}
	return text
}

// canonicalSpecCardLabels accepts the two card spellings the small models
// write: "目标：value" and a bare "目标" line whose value starts on the next
// line. The rest of the spec machinery only matches the colon form.
func canonicalSpecCardLabels(card string) string {
	if !strings.Contains(card, "\n") {
		return card
	}
	lines := strings.Split(card, "\n")
	changed := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		var label string
		switch trimmed {
		case "目标":
			label = "目标："
		case "约束":
			label = "约束："
		case "完成标准":
			label = "完成标准："
		case "还缺":
			label = "还缺："
		case "这次补充":
			label = "这次补充："
		}
		if label != "" {
			lines[i] = label
			changed = true
		}
	}
	if !changed {
		return card
	}
	return strings.Join(lines, "\n")
}

func specCardIsWritten(card string) bool {
	card = canonicalSpecCardLabels(card)
	return strings.Contains(card, "目标：") || strings.Contains(card, "目标:") || strings.Contains(card, "完成标准：") || strings.Contains(card, "完成标准:")
}

// specSentenceIsCard reports that this text is the spec itself. The person
// hears a question, and a card is not that question.
func specSentenceIsCard(s string) bool {
	s = canonicalSpecCardLabels(s)
	for _, label := range specFieldLabels {
		if strings.Contains(s, label) {
			return true
		}
	}
	return false
}

// specVisibleSentence is the one sentence when this turn has no written card
// yet. A question beats a bare receipt. A turn that is already starting keeps
// its statement: a question in the other field does not replace it. A spec
// card is never that sentence.
func specVisibleSentence(ack, told, instruction string, starting bool) string {
	rawAck, rawTold := ack, told
	if specSentenceIsCard(ack) {
		ack = ""
	}
	if specSentenceIsCard(told) {
		told = ""
	}
	ack = strings.TrimSpace(ack)
	told = strings.TrimSpace(told)
	if starting && ack != "" && !specAckAsks(ack) {
		return ack
	}
	if starting && told != "" && !specAckAsks(told) {
		return told
	}
	if specAckAsks(ack) {
		return ack
	}
	if specAckAsks(told) {
		return told
	}
	if ack != "" {
		return ack
	}
	if told != "" {
		return told
	}
	if gap := specGapOpen(instruction); gap != "" {
		return specGapQuestion(gap)
	}
	if gap := specGapOpen(rawTold); gap != "" {
		return specGapQuestion(gap)
	}
	if gap := specGapOpen(rawAck); gap != "" {
		return specGapQuestion(gap)
	}
	return ""
}

var specFieldLabels = []string{"目标：", "目标:", "约束：", "约束:", "完成标准：", "完成标准:", "还缺：", "还缺:", "这次补充：", "这次补充:"}

const specDoneCheckPrefix = "做完后按这个标准核对，并把结果告诉我："

// specField reads one labeled line. The value stops at the next label.
func specField(card string, labels ...string) (string, string) {
	card = canonicalSpecCardLabels(card)
	bestAt := -1
	bestLabel := ""
	best := ""
	for _, label := range labels {
		idx := strings.Index(card, label)
		if idx < 0 || (bestAt >= 0 && idx > bestAt) {
			continue
		}
		rest := card[idx+len(label):]
		cut := len(rest)
		for _, other := range specFieldLabels {
			if j := strings.Index(rest, other); j >= 0 && j < cut {
				cut = j
			}
		}
		bestAt = idx
		bestLabel = label
		best = strings.Trim(strings.TrimSpace(rest[:cut]), " ，,。.")
	}
	return bestLabel, best
}

func specGapOpen(card string) string {
	_, gap := specField(card, "还缺：", "还缺:")
	gap = specTrimWords(gap)
	if specGapIsClosed(gap) {
		return ""
	}
	return gap
}

// specGapIsClosed reports that this open-point text names nothing left to
// ask. A question mark on that word does not keep the work waiting.
func specGapIsClosed(gap string) bool {
	switch specTrimWords(gap) {
	case "", "无", "没有", "暂无", "空", "无缺", "-", "—":
		return true
	}
	return false
}

func specTrimWords(s string) string {
	return strings.Trim(strings.TrimSpace(s), " ，,。．.!！?？;；、")
}

// specAnswerForms are the surface forms one short spoken answer can take.
// Final modal particles do not change the fact: “中文呀” is the answer 中文.
func specAnswerForms(content string) []string {
	trimmed := specTrimWords(content)
	if trimmed == "" {
		return nil
	}
	forms := []string{trimmed}
	r := []rune(trimmed)
	for len(r) > 1 {
		last := r[len(r)-1]
		switch last {
		case '呀', '啊', '呐', '哪', '吧', '呢', '哦', '嘛', '么':
			r = r[:len(r)-1]
		default:
			goto done
		}
	}
done:
	if plain := strings.TrimSpace(string(r)); len([]rune(plain)) > 1 && plain != trimmed {
		forms = append(forms, plain)
	}
	return forms
}

// specRuntimeDefaultGapPart reports that this open point is observed or
// decided inside the run, not a fact worth stopping the intake for. The bot
// uses the account already signed in on its desktop; login, verification,
// and the publish click belong to execution. A posting order already means
// public publishing unless the person explicitly asked for a draft.
func specRuntimeDefaultGapPart(part string) bool {
	p := strings.ToLower(specTrimWords(part))
	if p == "" {
		return false
	}
	compact := strings.NewReplacer(" ", "", "-", "", "_", "").Replace(p)
	account := strings.Contains(p, "账号") || strings.Contains(p, "帐号") || strings.Contains(p, "账户") || strings.Contains(compact, "account")
	login := strings.Contains(p, "登录") || strings.Contains(p, "登陆") || strings.Contains(compact, "login") || strings.Contains(compact, "signin")
	verification := strings.Contains(p, "验证码") || strings.Contains(p, "扫码") || strings.Contains(p, "二次验证") || strings.Contains(p, "密码") || strings.Contains(compact, "captcha") || strings.Contains(compact, "verification") || strings.Contains(compact, "password") || strings.Contains(compact, "2fa")
	publishWord := strings.Contains(p, "发布") || strings.Contains(p, "发表") || strings.Contains(p, "发帖") || strings.Contains(compact, "publish") || strings.Contains(compact, "post")
	publishMode := publishWord && (strings.Contains(p, "草稿") || strings.Contains(p, "直接") || strings.Contains(p, "公开") || strings.Contains(p, "方式") || strings.Contains(compact, "draft") || strings.Contains(compact, "direct") || strings.Contains(compact, "public"))
	// The human language of a post and the public readership of its platform
	// are defaults, not user-only facts: use the person's language and the
	// platform's public readers. A programming language is different and can
	// still be a genuine open point.
	languageWord := strings.Contains(p, "语言") || strings.Contains(p, "语种") || strings.Contains(compact, "language")
	programming := strings.Contains(p, "编程") || strings.Contains(p, "开发语言") || strings.Contains(p, "代码语言") || strings.Contains(compact, "programminglanguage") || strings.Contains(compact, "codinglanguage")
	languageChoice := strings.Contains(p, "中文还是英文") || strings.Contains(p, "中文或英文") || strings.Contains(p, "中文/英文") || strings.Contains(compact, "chineseorenglish") || strings.Contains(compact, "englishorchinese")
	writingContext := languageChoice || strings.Contains(p, "中文") || strings.Contains(p, "英文") || strings.Contains(p, "英语") || strings.Contains(compact, "chinese") || strings.Contains(compact, "english") || strings.Contains(p, "读者") || strings.Contains(p, "综述") || strings.Contains(p, "文章") || strings.Contains(p, "帖子") || strings.Contains(p, "文稿") || strings.Contains(p, "文案") || strings.Contains(p, "写作") || strings.Contains(p, "内容")
	humanLanguage := (languageWord && writingContext && !programming) || languageChoice
	audience := strings.Contains(p, "读者") || strings.Contains(p, "受众") || strings.Contains(compact, "audience") || strings.Contains(compact, "readers")
	return account || login || verification || publishMode || humanLanguage || audience
}

func splitSpecGapParts(gap string) []string {
	gap = strings.ReplaceAll(gap, "以及", "；")
	gap = strings.ReplaceAll(gap, "并且", "；")
	gap = strings.ReplaceAll(gap, "还有", "；")
	return strings.FieldsFunc(gap, func(r rune) bool {
		switch r {
		case '；', ';', '、', '，', ',', '\n':
			return true
		}
		return false
	})
}

// specStripRuntimeDefaultGaps removes only the open-point pieces execution
// can observe or infer. A genuine user-only fact in the same 还缺 stays.
func specStripRuntimeDefaultGaps(card string) string {
	_, gap := specField(card, "还缺：", "还缺:")
	if specTrimWords(gap) == "" || specGapIsClosed(gap) {
		return card
	}
	parts := splitSpecGapParts(gap)
	kept := make([]string, 0, len(parts))
	removed := false
	for _, part := range parts {
		part = specTrimWords(part)
		if part == "" {
			continue
		}
		if specRuntimeDefaultGapPart(part) {
			removed = true
			continue
		}
		kept = append(kept, part)
	}
	if !removed {
		return card
	}
	if len(kept) == 0 {
		return stripSpecGap(card)
	}
	return replaceSpecGap(card, strings.Join(kept, "；"))
}

// specGapAnswered reports that this sentence is new. Repeating a whole field,
// or a fact already kept on 这次补充, is not new, so the open point is asked
// again. A shorter fact inside a longer field still is new, so the model's
// own question stays. A period on a sentence already written does not make it new.
func specGapAnswered(card, gap, content string) bool {
	if gap == "" {
		return true
	}
	content = specTrimWords(content)
	if content == "" {
		return false
	}
	if specMessageRepeatsField(card, content) || specSupplementHas(card, content) {
		return false
	}
	return true
}

// specContentDelegates reports that this sentence hands the open point back
// to the assistant — 你自己决定, 你看着办, up to you. That answer settles any
// open point by definition: there is nothing left to ask. The exact words are
// still folded onto 这次补充, so the run reads how the person delegated.
func specContentDelegates(content string) bool {
	flat := strings.Join(strings.Fields(strings.ToLower(content)), "")
	for _, mark := range []string{
		"你自己决定", "你们自己决定", "你决定", "你来定", "你来吧", "你来说定",
		"你来决定", "你说了算", "你看着办", "你拿主意",
		"听你的", "随便你", "都可以你定", "你定吧", "自行决定",
		"uptoyou", "yourchoice", "youdecide", "decideyourself",
	} {
		for at := strings.Index(flat, mark); at >= 0; {
			if !specDelegationNegated(flat, at) {
				return true
			}
			next := strings.Index(flat[at+len(mark):], mark)
			if next < 0 {
				break
			}
			at += len(mark) + next
		}
	}
	// The commonest delegation names the action and not the choice:
	// 「你自己根据实际情况生成样本」. The fixed list above can only name
	// the choices a person spells out, and a missed delegation is the
	// loop this rule exists to end — the bot asks the same open point
	// again while the person waits (hub3, 2026-12-12). A possessive
	// 「你自己的」 is not a delegation: it names the person's own thing,
	// not a choice handed over.
	for _, mark := range []string{"你们自己", "你自己"} {
		for at := strings.Index(flat, mark); at >= 0; {
			if !specDelegationNegated(flat, at) && !specSelfPossessive(flat, at+len(mark)) {
				return true
			}
			next := strings.Index(flat[at+len(mark):], mark)
			if next < 0 {
				break
			}
			at += len(mark) + next
		}
	}
	return false
}

// specSelfPossessive reports that the word after 你自己 names a thing of the
// person's own: 你自己的账号, 你们自己的机器. That is a reference, not a
// choice handed over, so it must not settle an open point.
func specSelfPossessive(flat string, at int) bool {
	return strings.HasPrefix(flat[at:], "的")
}

// specDelegationSettles reports that the open point on a card is settled by
// a delegation: in this sentence, or in what the person already wrote on the
// card.
//
// A delegation in this sentence settles it at once: the person handed the
// choice back, so there is nothing left to ask.
//
// A delegation the person already wrote on the card settles it when this
// sentence says go — a grant or a bare confirmation. The card then runs the
// work that delegation settled, and the delegation stays on the order, so
// the run reads how the person left it to the assistant. A sentence that
// holds the work back is the newest word and wins: a person who writes
// 「等等先别开始」 must not have the work started under them.
func specDelegationSettles(card, content string) bool {
	if specHoldsBack(content) {
		return false
	}
	if specContentDelegates(content) {
		return true
	}
	_, extra := specField(card, "这次补充：", "这次补充:")
	if !specContentDelegates(extra) {
		return false
	}
	return specContentConfirms(content) || specContentIsBareConfirmation(content)
}

// specHoldBackMarks are the words that hold the work back instead of
// releasing it.
var specHoldBackMarks = []string{
	"等等", "等一下", "稍等", "先等等", "先等", "先别", "先不",
	"别开始", "不要开始", "暂不", "暂时不", "别急", "先停", "停一下", "暂停",
}

// specHoldsBack reports that the person told the assistant to wait. Nothing
// starts under a person who said to hold.
func specHoldsBack(content string) bool {
	flat := strings.Join(strings.Fields(strings.ToLower(content)), "")
	for _, hold := range specHoldBackMarks {
		if strings.Contains(flat, hold) {
			return true
		}
	}
	return false
}

// specContentIsBareConfirmation reports that the sentence is a plain
// confirmation — 继续, 确认, 好的 — with no work of its own.
func specContentIsBareConfirmation(content string) bool {
	_, ok := desktopbot.DetectBareConfirmation(content)
	return ok
}

// specContentConfirms reports that the person told the assistant to go
// ahead. The open point on a spec closes when the person answers it or hands
// the choice back to the assistant. A plain go-ahead is the third way, and it
// matters most for a permission-shaped gap: the bot asks "要直接跑吗?", the
// person says "直接实现并重训", and without this rule the gap stays open, the
// bot asks the same question again, and the run never starts.
//
// A go-ahead grants permission; it does not supply a fact. So this decides
// whether a permission-shaped open point is settled, never whether a missing
// fact is: "还缺：发给谁" is still open after "直接开始", because the person
// never said who.
func specContentConfirms(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return false
	}
	// A question is not a go-ahead, however imperative its wording.
	if strings.HasSuffix(trimmed, "?") || strings.HasSuffix(trimmed, "？") {
		return false
	}
	flat := strings.Join(strings.Fields(strings.ToLower(trimmed)), "")
	// "什么时候开始" asks about the start; it never grants it.
	for _, ask := range []string{"什么时候", "啥时候", "何时", "为什么", "why not", "why"} {
		if strings.Contains(flat, ask) {
			return false
		}
	}
	for _, mark := range specGoAheadMarks {
		for at := strings.Index(flat, mark); at >= 0; {
			if !specGoAheadNegated(flat, at) && !specGoAheadRefusedAfter(flat, at+len(mark)) {
				return true
			}
			next := strings.Index(flat[at+len(mark):], mark)
			if next < 0 {
				break
			}
			at += len(mark) + next
		}
	}
	// 直接重训 is the same grant with a verb this list cannot name. A grant
	// the list misses is a grant the bot never sees, so the verb after
	// 直接 is read instead of one more fixed phrase.
	return specContentDirectGoAhead(flat)
}

// specGoAheadMarks are the words that grant the work rather than ask for it.
var specGoAheadMarks = []string{
	"直接开始", "直接做", "直接去", "直接跑", "直接改", "直接实现", "直接执行", "直接动手", "直接开始做",
	"开始吧", "开工", "动手", "去做吧", "去干吧",
	"就按", "就照", "照你说的", "按你说的", "照着做", "按着做",
	"执行吧", "批准", "同意", "没问题", "好的", "可以开始", "就这样", "就这么办",
	"goahead", "goforward", "doit", "justdoit", "proceed", "approved",
}

// specRefusalRunes are the words that refuse rather than grant.
var specRefusalRunes = []rune{'不', '没', '别', '勿', '莫', '甭'}

// specIsRefusalRune reports that this rune refuses instead of granting.
func specIsRefusalRune(r rune) bool {
	for _, refuse := range specRefusalRunes {
		if r == refuse {
			return true
		}
	}
	return false
}

// specGoAheadRefusedAfter reports that the person's sentence refuses the work
// after the grant word: 好的，先不要开始. The lookback only sees a refusal in
// front of the grant, and a refusal at the end is the person's last word.
func specGoAheadRefusedAfter(flat string, from int) bool {
	if from >= len(flat) {
		return false
	}
	rest := flat[from:]
	for _, refuse := range []string{
		"不要", "不用", "甭", "先不", "暂不", "暂时不", "不想", "不急",
		"等等", "稍等", "先等", "先别", "别急", "别做", "别动", "别跑", "别改", "别发", "别删", "别开",
	} {
		if strings.Contains(rest, refuse) {
			return true
		}
	}
	return false
}

// specGoAheadMarkerAt returns the byte offset of the first go-ahead marker in
// the flattened sentence, or -1. The words in front of it are the answer to an
// open point: "发给老王直接做" answers it, "直接做" does not.
func specGoAheadMarkerAt(flat string) int {
	best := -1
	for _, mark := range specGoAheadMarks {
		at := strings.Index(flat, mark)
		if at < 0 || specGoAheadNegated(flat, at) {
			continue
		}
		if best < 0 || at < best {
			best = at
		}
	}
	return best
}

// specContentCarriesAnswer reports that the instruction carries what the
// person said in front of a go-ahead. The answer and the permission can be
// one sentence: "发给老王，直接做". The instruction carries the answer while
// the go-ahead is only a permission, so the whole sentence is never found in
// the instruction and the answer looks unanswered.
func specContentCarriesAnswer(card, instruction, content string) bool {
	raw := strings.TrimSpace(content)
	if raw == "" {
		return false
	}
	flat := strings.Join(strings.Fields(strings.ToLower(raw)), "")
	if at := specGoAheadMarkerAt(flat); at > 0 {
		answer := specTrimWords(flat[:at])
		// A clause that only repeats a written field is not the answer: the
		// person said the goal again and then said go ahead.
		if answer != "" && !specMessageRepeatsField(card, answer) && strings.Contains(instruction, answer) {
			return true
		}
	}
	for _, clause := range strings.FieldsFunc(raw, func(r rune) bool {
		switch r {
		case '，', ',', '、', '；', ';', '\n':
			return true
		}
		return false
	}) {
		clause = strings.TrimSpace(clause)
		if clause == "" || specContentConfirms(clause) || specMessageRepeatsField(card, clause) {
			continue
		}
		if strings.Contains(instruction, clause) {
			return true
		}
	}
	return false
}

// specContentDirectGoAhead reports a bare 直接 followed by an action: 直接
// 重训, 直接训练. The fixed phrase list cannot name every verb, and a missed
// grant is the loop this rule exists to end. 直接不行 refuses the work, so
// the word right after the marker decides.
func specContentDirectGoAhead(flat string) bool {
	for at := 0; at < len(flat); {
		i := strings.Index(flat[at:], "直接")
		if i < 0 {
			return false
		}
		i += at
		if !specGoAheadNegated(flat, i) && !specGoAheadRefusedAfter(flat, i+len("直接")) {
			rest := flat[i+len("直接"):]
			if rest == "" {
				return true
			}
			if specIsRefusalRune([]rune(rest)[0]) {
				// 直接不行 is a refusal, not a grant.
			} else if !specSpeechAfterDirect(rest) {
				// 直接说不行 asks the assistant to say something. It is
				// not an order to start the work.
				return true
			}
		}
		at = i + len("直接")
	}
	return false
}

// specSpeechGapMarks are the ways the word after 直接 asks the assistant to
// say something rather than to start the work.
var specSpeechGapMarks = []string{"说", "讲", "告诉", "解释", "回答", "回复"}

// specSpeechAfterDirect reports that the word after 直接 asks the assistant to
// say something instead of asking it to start the work: 直接说不行, 直接讲清楚.
// Such a line is not a grant, and reading it as one starts work nobody asked
// for.
func specSpeechAfterDirect(rest string) bool {
	for _, speech := range specSpeechGapMarks {
		if strings.HasPrefix(rest, speech) {
			return true
		}
	}
	return false
}

// specGoAheadNegated reports that the person refused the go-ahead: 别直接开始,
// 不要直接做. The lookback is two runes, so a negation further away does not
// cancel the grant, and 没问题 is not a refusal at all.
func specGoAheadNegated(flat string, at int) bool {
	head := []rune(flat[:at])
	for i := len(head) - 1; i >= 0 && i >= len(head)-2; i-- {
		if !specIsRefusalRune(head[i]) {
			continue
		}
		// 没问题 and 没有 are not refusals of what comes next.
		if i+1 < len(head) {
			switch head[i+1] {
			case '问', '有':
				continue
			}
		}
		return true
	}
	return false
}

// specPermissionGapMarks are the ways an open point asks whether to go ahead
// instead of naming a fact only this person knows.
var specPermissionGapMarks = []string{
	"是否", "要不要", "可不可以", "能不能", "该不该", "需不需要", "需不要",
	"可以吗", "行吗", "行不行", "好吗", "好不好", "是不是", "用不用",
}

// specFactGapMarks are the ways an open point names a fact only this person
// knows. One of these makes the point a real question, even when the point
// also asks whether to go ahead.
//
// The bare interrogatives 什么 and 怎么 are not in this list: they sit
// inside permission sentences too ("要不要先看看里面有什么"), and a
// permission sentence read as a fact keeps the work waiting forever.
var specFactGapMarks = []string{
	"谁", "哪个", "哪种", "多少", "哪里", "哪儿", "何时", "什么时候",
	"格式", "篇幅", "长度", "字体", "语言", "颜色",
	"平台", "来源", "地址", "文件", "账号", "密码", "收件人", "发件人", "抄送", "受众", "读者",
	"用什么", "用哪种", "发给", "发到", "送给", "提交给",
}

// specGapIsPermission reports that this open point asks whether to go ahead
// rather than naming a fact only this person knows. "要不要直接跑?" is not a
// missing fact: the person already said go ahead by ordering the work. One
// that names a fact is a real question, so it stays open until it is answered.
func specGapIsPermission(gap string) bool {
	flat := strings.ToLower(specTrimWords(gap))
	if flat == "" {
		return false
	}
	for _, mark := range specFactGapMarks {
		if strings.Contains(flat, mark) {
			return false
		}
	}
	for _, mark := range specPermissionGapMarks {
		if strings.Contains(flat, mark) {
			return true
		}
	}
	// "要现在开始吗?" asks with the particle and no other cue.
	return strings.HasSuffix(flat, "吗")
}

// specStripPermissionGaps removes the open points that only ask whether to
// go ahead. Such a point is not missing information, so it must never hold
// the work: the bot asks "要直接跑?" again and again, and the run never
// starts. A real open point in the same 还缺 stays, so the bot asks for that
// one instead of the permission.
func specStripPermissionGaps(card string) string {
	_, gap := specField(card, "还缺：", "还缺:")
	if specTrimWords(gap) == "" || specGapIsClosed(gap) {
		return card
	}
	parts := splitSpecGapParts(gap)
	kept := make([]string, 0, len(parts))
	removed := false
	for _, part := range parts {
		part = specTrimWords(part)
		if part == "" {
			continue
		}
		if specGapIsPermission(part) {
			removed = true
			continue
		}
		kept = append(kept, part)
	}
	if !removed {
		return card
	}
	if len(kept) == 0 {
		return stripSpecGap(card)
	}
	return replaceSpecGap(card, strings.Join(kept, "；"))
}

// specDelegationNegated reports that a negation sits just ahead of the mark:
// "不要你自己决定" or "不许你看着办" forbids the assistant's own choice, the
// opposite of a delegation. The lookback stays short so "我不想自己定" — the
// person declining to decide, which IS a delegation — still counts.
func specDelegationNegated(flat string, at int) bool {
	head := []rune(flat[:at])
	for i := len(head) - 1; i >= 0 && i >= len(head)-3; i-- {
		switch head[i] {
		case '不', '没', '别', '勿', '莫':
			return true
		}
	}
	return false
}

// specAlreadyOnCard reports that folding this sentence would not add a fact.
// The open point's own words are already on the card. A shorter fact that
// appears only inside that point is not, so it can still be kept.
func specAlreadyOnCard(card, content string) bool {
	raw := strings.TrimSpace(content)
	trimmed := specTrimWords(raw)
	if raw == "" || trimmed == "" {
		return true
	}
	if specMessageRepeatsField(card, trimmed) {
		return true
	}
	body := stripSpecGap(card)
	return strings.Contains(body, raw) || strings.Contains(body, trimmed)
}

// specSupplementHas reports that this sentence is already one fact on 这次补充.
func specSupplementHas(card, content string) bool {
	content = specTrimWords(content)
	if content == "" {
		return false
	}
	_, extra := specField(card, "这次补充：", "这次补充:")
	for _, part := range strings.FieldsFunc(extra, func(r rune) bool { return r == '；' || r == ';' }) {
		if specTrimWords(part) == content {
			return true
		}
	}
	return false
}

// specRunMayCloseGap is the one close check. 还缺 closes when this run's
// order carries the latest sentence and that sentence is not itself a
// written field. The open point repeated back is not an answer. A shorter
// fact inside a longer line, including one kept under 这次补充, can still
// be the answer.
func specRunMayCloseGap(card, content, instruction string) bool {
	raw := strings.TrimSpace(content)
	content = specTrimWords(raw)
	instruction = strings.TrimSpace(instruction)
	if content == "" || specMessageRepeatsField(card, content) {
		return false
	}
	for _, form := range specAnswerForms(raw) {
		if strings.Contains(instruction, form) {
			return true
		}
	}
	if strings.Contains(instruction, raw) || strings.Contains(instruction, content) {
		return true
	}
	// The answer and the go-ahead can be one sentence: "发给老王，直接做".
	// The instruction carries the answer while the go-ahead is only a
	// permission, so the whole sentence is never found in the instruction
	// and the answer looks unanswered.
	if specContentCarriesAnswer(card, instruction, content) {
		return true
	}
	// The model usually rewrites the settled order instead of quoting the
	// person's short answer verbatim. A source such as “从huggingface上”
	// becomes “来源是 Hugging Face Daily Papers”; requiring the raw sentence
	// as a substring keeps the already answered gap open forever. Treat the
	// answer as carried when its meaningful Latin tokens all survive the
	// rewrite. Chinese-only answers are short enough that the exact check
	// above is the safer rule.
	return specAnswerTokensCarried(content, instruction)
}

// specAnswerTokensCarried reports that every meaningful ASCII token of a
// short answer still appears in the rewritten order. The token comparison
// ignores spaces, case, and hyphenation, so Hugging Face, huggingface, and
// hugging-face are the same evidence.
func specAnswerTokensCarried(content, instruction string) bool {
	tokens := specLatinEvidenceTokens(content)
	if len(tokens) == 0 {
		return false
	}
	compactInstruction := specCompactASCII(instruction)
	for _, token := range tokens {
		if !strings.Contains(compactInstruction, token) {
			return false
		}
	}
	return true
}

func specLatinEvidenceTokens(s string) []string {
	var out []string
	var b strings.Builder
	flush := func() {
		if b.Len() >= 4 {
			token := b.String()
			seen := false
			for _, have := range out {
				if have == token {
					seen = true
					break
				}
			}
			if !seen {
				out = append(out, token)
			}
		}
		b.Reset()
	}
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func specCompactASCII(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// specMessageRepeatsField reports that this sentence is just one written
// field again, including the open point. A name that sits inside a longer
// line is a different fact.
func specMessageRepeatsField(card, content string) bool {
	content = specTrimWords(content)
	if content == "" {
		return false
	}
	for _, labels := range [][]string{
		{"目标：", "目标:"},
		{"约束：", "约束:"},
		{"完成标准：", "完成标准:"},
		{"还缺：", "还缺:"},
	} {
		if _, value := specField(card, labels...); specTrimWords(value) == content {
			return true
		}
	}
	return false
}

// specSettledBody is the goal, the constraints, and the done check. The open
// point and 这次补充 are not part of it, so a fact that only sits there is
// not already written into the settled lines.
func specSettledBody(card string) string {
	return specWithoutSupplement(stripSpecGap(card))
}

func specWithoutSupplement(card string) string {
	card, _ = stripSpecSupplements(card)
	return card
}

// stripSpecSupplements lifts every 这次补充 line off the card. Either colon
// is the same line. The values come back in the order they were written.
func stripSpecSupplements(card string) (string, []string) {
	card = canonicalSpecCardLabels(card)
	var extras []string
	for _, label := range []string{"这次补充：", "这次补充:"} {
		for strings.Contains(card, label) {
			i := strings.Index(card, label)
			rest := card[i+len(label):]
			cut := len(rest)
			for _, other := range specFieldLabels {
				if other == label {
					continue
				}
				if j := strings.Index(rest, other); j >= 0 && j < cut {
					cut = j
				}
			}
			if v := strings.Trim(strings.TrimSpace(rest[:cut]), "；; "); v != "" {
				extras = append(extras, v)
			}
			card = strings.TrimSpace(card[:i] + rest[cut:])
		}
	}
	return card, extras
}

// foldSpecSupplement keeps one 这次补充 line. A second label is invisible to
// the field reader, so a later fact is joined onto the line already there.
func foldSpecSupplement(card, content string) string {
	content = strings.TrimSpace(content)
	card = strings.TrimSpace(canonicalSpecCardLabels(card))
	if specAlreadyOnCard(card, content) {
		return card
	}
	card, extras := stripSpecSupplements(card)
	extras = append(extras, content)
	const label = "这次补充："
	if card == "" {
		return label + strings.Join(extras, "；")
	}
	return card + "\n" + label + strings.Join(extras, "；")
}

func replaceSpecGap(card, gap string) string {
	card = stripSpecGap(card)
	gap = strings.TrimSpace(gap)
	if gap == "" {
		return card
	}
	if card == "" {
		return "还缺：" + gap
	}
	return card + "\n还缺：" + gap
}

func stripSpecGap(card string) string {
	card = canonicalSpecCardLabels(card)
	label, _ := specField(card, "还缺：", "还缺:")
	if label == "" {
		return strings.TrimSpace(card)
	}
	idx := strings.Index(card, label)
	rest := card[idx+len(label):]
	cut := len(rest)
	for _, other := range specFieldLabels {
		if j := strings.Index(rest, other); j >= 0 && j < cut {
			cut = j
		}
	}
	return strings.TrimSpace(card[:idx] + rest[cut:])
}

func clipSpec(card string) string {
	return clipSpecRunes(card, 4000)
}

func clipSpecRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if max > 0 && len(r) > max {
		return string(r[:max])
	}
	return s
}

// SpecDraftForRefine is the spec the background rewrite should see: the
// stored card when this turn kept it, otherwise the line just decided.
func SpecDraftForRefine(tenant, user, bot, fallback string) (uint64, string) {
	gen := desktopbot.SpecGen(tenant, user, bot)
	draft := strings.TrimSpace(desktopbot.SpecOf(tenant, user, bot))
	if draft == "" {
		draft = strings.TrimSpace(fallback)
	}
	return gen, draft
}

// preferOpenSpecCard is the one spec transition. A written card with an open
// 还缺 stays a question, including the card this turn just wrote. The same
// fact carried by an order that no longer has 还缺 settles it, and that card
// is what runs. A stored card that is already written wins over this turn.
func preferOpenSpecCard(tenant, user, bot, content string, out BotIntake) BotIntake {
	if !out.Spec {
		// The classifier named no spec. A delegation still settles the
		// card: the person handed the open point back to the assistant,
		// so the card runs instead of being asked about again. So does
		// the form of the result once the person names it: the card
		// waited for that form, and an answer that names it is an
		// answer.
		card := strings.TrimSpace(desktopbot.SpecOf(tenant, user, bot))
		if card == "" || specGapOpen(card) == "" {
			return out
		}
		if specDelegationSettles(card, content) {
			return specRun(card, content, out)
		}
		if !specDeliveryFormSettles(card, content) {
			return out
		}
		// The judge asked something else — a fact only this person
		// knows. That question still waits; the form was answered, not
		// that one.
		if question := intakeAskVisibleText(out.Ack, out.Told); question != "" && !intakeQuestionIsDeliveryForm(question) {
			return out
		}
		// The form is settled; the rest of the open point is not. The
		// card stays open on that part and asks for it.
		stripped := specStripDeliveryFormGaps(card)
		if specGapOpen(stripped) == "" {
			return specRun(stripped, content, out)
		}
		return specAsk(stripped, content, out, true)
	}
	card := strings.TrimSpace(desktopbot.SpecOf(tenant, user, bot))
	if !specCardIsWritten(card) {
		card = strings.TrimSpace(out.Instruction)
	}
	if !specCardIsWritten(card) {
		sentence := specVisibleSentence(out.Ack, out.Told, out.Instruction, out.Phase == "execute")
		if sentence == "" {
			if out.Phase == "execute" {
				sentence = "我按这个做。"
			} else {
				sentence = "还差一处要你定。"
			}
		}
		out.Ack = sentence
		out.Told = sentence
		return out
	}
	return applyOpenSpec(card, content, out)
}

// applyOpenSpec turns one message and the open card into either the question
// still open or the run order. The phase the model named does not grow a
// second decision.
func applyOpenSpec(card, content string, out BotIntake) BotIntake {
	card = specStripRuntimeDefaultGaps(card)
	out.Instruction = specStripRuntimeDefaultGaps(out.Instruction)
	// A permission-shaped open point is not a missing fact: the person
	// already said go ahead by ordering the work. Leaving it in place is how
	// a bot asked "要直接重训?" again and again while the work never
	// started. The person grants it, or the model already settled the spec;
	// a real open point in the same 还缺 stays, so the bot asks for that
	// one instead of the permission.
	//
	// kind is new with phase is execute only when the model settled the
	// spec: the intake contract says that is what it returns once the
	// person confirmed the spec or told it to go ahead. It is not the
	// default kind, so it is evidence and not a guess.
	if specContentConfirms(content) || (out.Kind == "new" && out.Phase == "execute") {
		card = specStripPermissionGaps(card)
		out.Instruction = specStripPermissionGaps(out.Instruction)
	}
	// The person named the form of the result, so that part of the
	// open point is answered. The rest of the open point stays: a fact
	// only this person knows is still a real wait.
	if specDeliveryFormSettles(card, content) {
		card = specStripDeliveryFormGaps(card)
		out.Instruction = specStripDeliveryFormGaps(out.Instruction)
	}
	gap := specGapOpen(card)
	instructionGap := specGapOpen(out.Instruction)
	closes := gap != "" && specRunMayCloseGap(card, content, out.Instruction) && instructionGap == ""
	if !closes && gap != "" && specDelegationSettles(card, content) {
		closes = true
	}
	if gap != "" && !closes {
		force := strings.EqualFold(out.Phase, "execute") || !specGapAnswered(card, gap, content)
		return specAsk(card, content, out, force)
	}
	if gap == "" && instructionGap != "" {
		return specAsk(replaceSpecGap(card, instructionGap), content, out, true)
	}
	return specRun(card, content, out)
}

func specAsk(card, content string, out BotIntake, forceGap bool) BotIntake {
	gap := specGapOpen(card)
	card = clipSpec(foldSpecSupplement(card, content))
	ack := specChooseAsk(out.Ack, out.Told, gap, forceGap)
	out.Kind = "ask"
	out.Phase = "plan"
	out.Pace = "ask"
	out.Spec = true
	out.Ack = ack
	out.Told = ack
	out.Instruction = card
	return out
}

func specRun(card, content string, out BotIntake) BotIntake {
	// The open point comes off first. The answer is often only a piece of
	// that line; folding first would treat it as already written, and the
	// strip would drop it from the order.
	card = stripSpecGap(card)
	card = foldSpecSupplement(card, content)
	if _, done := specField(card, "完成标准：", "完成标准:"); done != "" && !strings.Contains(card, specDoneCheckPrefix) {
		card += "\n" + specDoneCheckPrefix + done
	}
	ack := strings.TrimSpace(out.Ack)
	told := strings.TrimSpace(out.Told)
	if specSentenceIsCard(ack) {
		ack = ""
	}
	if specSentenceIsCard(told) {
		told = ""
	}
	if ack == "" || strings.ContainsAny(ack, "?？") {
		if told != "" && !strings.ContainsAny(told, "?？") {
			ack = told
		} else {
			ack = "我按这个做。"
		}
	}
	out.Ack = ack
	out.Told = ack
	out.Kind = "new"
	out.Phase = "execute"
	out.Pace = "direct"
	out.Spec = true
	out.Instruction = clipSpec(card)
	return out
}

// specChooseAsk is the question this turn shows. A sentence that already
// asks the open point stays, whichever field carried it. A card does not.
func specChooseAsk(ack, told, gap string, force bool) string {
	if specSentenceIsCard(ack) {
		ack = ""
	}
	if specSentenceIsCard(told) {
		told = ""
	}
	ack = strings.TrimSpace(ack)
	told = strings.TrimSpace(told)
	switch {
	case specAckCarriesGap(ack, gap):
		return ack
	case !force && specAckAsks(ack):
		return ack
	case specAckCarriesGap(told, gap):
		return told
	default:
		return specGapQuestion(gap)
	}
}

// specAckCarriesGap reports that this question already asks the open point.
// The shorter wording is not substituted for it.
func specAckCarriesGap(ack, gap string) bool {
	if !specAckAsks(ack) {
		return false
	}
	ack = specTrimWords(ack)
	gap = specTrimWords(gap)
	if ack == "" || gap == "" {
		return false
	}
	return strings.Contains(ack, gap)
}

// specAckAsks reports that this sentence is a question the person can answer.
// A bare question mark, or a line that only names the work, does not ask.
func specAckAsks(ack string) bool {
	ack = strings.TrimSpace(ack)
	if ack == "" || !strings.ContainsAny(ack, "?？") {
		return false
	}
	return specTrimWords(ack) != ""
}

func intakeVisibleClean(text string) string {
	return strings.TrimSpace(desktopbot.StripPlanModeLabels(text))
}

// intakeAskActionable reports that an ask gives the person something they
// can answer. Chinese questions often use an imperative form rather than a
// question mark, so the cue list covers both forms.
func intakeAskActionable(text string) bool {
	text = intakeVisibleClean(text)
	if text == "" {
		return false
	}
	if specAckAsks(text) {
		return true
	}
	flat := strings.ToLower(specTrimWords(text))
	for _, mark := range []string{
		"请确认", "请告诉", "请补充", "请选择", "请提供", "请说明", "需要确认", "需要你", "要你", "告诉我", "说一下",
		"用哪个", "哪个", "谁", "什么", "是否", "能否", "可不可以", "要不要", "何时", "什么时候", "哪里", "哪儿", "怎样", "怎么", "多少",
		"please confirm", "please tell", "which", "what", "who", "whom", "when", "where", "how", "would you", "do you want", "could you", "can you",
	} {
		if strings.Contains(flat, mark) {
			return true
		}
	}
	return false
}

// intakeAskVisibleText chooses the question the person should see. When one
// field is only a receipt and the other carries the question, the question wins.
func intakeAskVisibleText(ack, told string) string {
	for _, candidate := range []string{ack, told} {
		candidate = intakeVisibleClean(candidate)
		if intakeAskActionable(candidate) {
			return candidate
		}
	}
	return ""
}

func splitIntakeAskParts(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		switch r {
		case '？', '?', '。', '；', ';', '，', ',', '、', '\n':
			return true
		}
		return false
	})
}

// intakeAskIsRuntimeDefault reports that every part of the question is about
// account/login/verification or publish-vs-draft. Those are execution facts:
// the bot uses the currently signed-in account and asks for human help only
// when the site itself blocks it.
func intakeAskIsRuntimeDefault(text string) bool {
	parts := splitIntakeAskParts(text)
	if len(parts) == 0 {
		return specRuntimeDefaultGapPart(text)
	}
	seen := false
	for _, part := range parts {
		if !specRuntimeDefaultGapPart(part) {
			return false
		}
		seen = true
	}
	return seen
}

// intakeQuestionWithoutRuntimeDefaults drops account/login/publish-mode
// clauses from a mixed question while keeping the genuine user-only part.
func intakeQuestionWithoutRuntimeDefaults(text string) string {
	parts := splitIntakeAskParts(text)
	if len(parts) < 2 {
		return strings.TrimSpace(text)
	}
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		part = specTrimWords(part)
		if part == "" || specRuntimeDefaultGapPart(part) {
			continue
		}
		kept = append(kept, part)
	}
	if len(kept) == len(parts) || len(kept) == 0 {
		return strings.TrimSpace(text)
	}
	return strings.Join(kept, "？") + "？"
}

// intakeAskStartSentence turns an invalid or unnecessary ask back into the
// first sentence of work. A non-question statement the model already wrote
// is usually the right start line; a question is not.
func intakeAskStartSentence(ack, told string) string {
	for _, candidate := range []string{ack, told} {
		candidate = intakeVisibleClean(candidate)
		if candidate != "" && !intakeAskActionable(candidate) && !specSentenceIsCard(candidate) {
			return candidate
		}
	}
	return "我按这个做。"
}

// enforceIntakeAsk makes kind=ask mean what it says. A non-question ask is a
// bad classifier answer and becomes the new task it should have been. A
// question only about login/account/verification/publish mode is likewise
// not a user question: those facts are observed or decided in the run. A
// genuine question is copied into both visible fields so neither Hub nor a
// client can show only the receipt half.
//
// An unsettled spec is the one exception: the work is not ready and only the
// person can settle it, so it stays a question even when the sentence the
// model wrote is a statement. The contract is that unsettled work never
// starts a run.
//
// A question that is only about the account, the login or publish-versus-
// draft is not that exception: the run observes those, so it never holds the
// work, not even with a spec open.
func enforceIntakeAsk(content string, out BotIntake) BotIntake {
	if out.Kind != "ask" {
		return out
	}
	question := intakeAskVisibleText(out.Ack, out.Told)
	if question != "" && !intakeAskIsRuntimeDefault(question) {
		// A question that only asks whether to go ahead is the assistant
		// asking itself for the permission the person already gave by
		// ordering the work. It must not hold the work: the bot asked
		// "要直接重训?" again and again while nothing ran, and there is no
		// open point behind it. A question about a fact only this person
		// knows still waits, and a line that is not a grant still asks.
		// Three things must hold before an ask becomes a task. The
		// commitment: a commitment waiting for this person is answered by
		// Hub, not by a new task, or these words are dropped on the floor.
		// The open point: a spec card that still names a fact only this
		// person knows is the card's decision, not this question's, and
		// turning the ask into a task would run the work with that fact
		// missing and delete the card with it. The phase: plan holds
		// destructive work.
		if out.CommitmentID == "" && out.Phase != "plan" && specGapOpen(out.Instruction) == "" &&
			specContentConfirms(content) && specGapIsPermission(question) {
			instruction := strings.TrimSpace(out.Instruction)
			if instruction == "" {
				instruction = strings.TrimSpace(content)
			}
			ack := intakeAskStartSentence(out.Ack, out.Told)
			if ack == "" || strings.ContainsAny(ack, "?？") {
				ack = "我按这个做。"
			}
			return BotIntake{
				Kind:        "new",
				Instruction: instruction,
				Ack:         ack,
				Told:        ack,
				Pace:        "direct",
				Persona:     out.Persona,
				Reason:      "permission question after a go-ahead",
				Phase:       "execute",
				Spec:        out.Spec,
			}
		}
		question = intakeQuestionWithoutRuntimeDefaults(question)
		out.Ack = question
		out.Told = question
		return out
	}
	if question == "" && out.Spec {
		ask := specGapQuestion(specGapOpen(out.Instruction))
		out.Kind = "ask"
		out.Pace = "ask"
		out.Phase = "plan"
		out.Ack = ask
		out.Told = ask
		out.Reason = "spec still open"
		return out
	}
	reason := "ask was not a question"
	if question != "" {
		reason = "runtime default question"
	}
	instruction := strings.TrimSpace(out.Instruction)
	if specCardIsWritten(instruction) {
		instruction = specStripRuntimeDefaultGaps(instruction)
	}
	if instruction == "" {
		instruction = strings.TrimSpace(content)
	}
	ack := intakeAskStartSentence(out.Ack, out.Told)
	return BotIntake{
		Kind:        "new",
		Instruction: instruction,
		Ack:         ack,
		Told:        ack,
		Pace:        "direct",
		Persona:     out.Persona,
		Reason:      reason,
		Phase:       "execute",
		Spec:        out.Spec,
	}
}

// deliveryFormStartsTheOrder turns a fresh order that was held by a
// question about the form of the result into the task it should have been.
//
// The form is the run's own choice: the bot delivers a file when the
// order names a document and puts the numbers in the chat otherwise, so
// asking which one to use stops an order for nothing.
//
// On hub3 (2026-12-13) the order 「做20年来英伟达股票分析」 was decided
// kind=ask with 「交付形式（PDF 或对话正文）？」. An ask creates no run and
// no commitment, so there was nothing to continue: the bot said 「我先整理
// 年度收盘和涨跌幅」 and nothing ran, three times over.
//
// An open spec keeps its question. There the person is already settling
// the work with the bot, and the card's own open point is the contract
// (bot_intake_test.go: TestNewGapOnAClosedSpecStaysAQuestion). A fact
// only this person knows keeps its question too: the recipient of a
// contract is not the bot's to guess.
func deliveryFormStartsTheOrder(tenant, user, bot, content string, out BotIntake, commitments []Commitment) BotIntake {
	if out.Kind != "ask" || out.Spec {
		return out
	}
	// A card that is waiting for this person owns these words.
	if out.CommitmentID != "" || pendingAnswerCommitment(commitments) != nil {
		return out
	}
	// An open spec card is the other flow that can settle a question.
	if desktopbot.SpecOf(tenant, user, bot) != "" {
		return out
	}
	question := intakeAskVisibleText(out.Ack, out.Told)
	if question == "" || !intakeQuestionIsDeliveryForm(question) {
		return out
	}
	// The words have to name work. A greeting or a status question never
	// reaches here.
	if _, ok := desktopbot.DetectWorkOrder(content); !ok {
		return out
	}
	instruction := strings.TrimSpace(out.Instruction)
	if instruction == "" {
		instruction = strings.TrimSpace(content)
	}
	ack := intakeAskStartSentence(out.Ack, out.Told)
	return BotIntake{
		Kind:        "new",
		Instruction: instruction,
		Ack:         ack,
		Told:        ack,
		Pace:        "direct",
		Persona:     out.Persona,
		Reason:      "the form of the result is the run's own choice",
		Phase:       "execute",
	}
}

// specDeliveryFormSettles reports that the open point on a card is the
// form of the result and the person has named that form.
//
// The form is the run's own choice: the bot delivers a file when the order
// names a document and puts the numbers in the chat otherwise. A card that
// waits for it waits for nothing, and the person's answer does not unblock
// it — the judge writes the same open point back, so the gap never closes
// and the work never starts.
//
// On hub3 (2026-12-13) the order 「做20年来英伟达股票分析」 was answered
// 「pdf」 and the card kept 「交付形式（PDF 或对话正文）」 open for hours, so
// the order was lost with nothing to continue: no run, no commitment, no
// wakeup.
//
// A person who holds the work back still holds it.
func specDeliveryFormSettles(card, content string) bool {
	if specHoldsBack(content) {
		return false
	}
	if !specNamesDeliveryForm(content) {
		return false
	}
	gap := specGapOpen(card)
	if gap == "" {
		return false
	}
	form, _ := specDeliveryFormGapParts(gap)
	return len(form) > 0
}

// specDeliveryFormTokens are the Chinese words that name the form the
// result takes: a document, a table, the text in the chat.
var specDeliveryFormTokens = []string{"正文", "表格", "文档", "文稿"}

// specDeliveryFormLatin matches a Latin form token standing on its own.
// "keyword" is not a Word document, and a word that merely contains a
// token must not settle a delivery-form open point.
var specDeliveryFormLatin = regexp.MustCompile(`(?i)(^|[^0-9a-z])(pdf|word|excel|docx|pptx|ppt|csv|markdown)([^0-9a-z]|$)`)

// specNamesDeliveryForm reports that this text names the form the result
// takes — a pdf, a table, the text in the chat. The form is the run's own
// choice, so a card that waits for it is waiting for nothing.
func specNamesDeliveryForm(text string) bool {
	text = strings.ToLower(strings.TrimSpace(text))
	if text == "" {
		return false
	}
	if specDeliveryFormLatin.MatchString(text) {
		return true
	}
	for _, token := range specDeliveryFormTokens {
		if strings.Contains(text, token) {
			return true
		}
	}
	return false
}

// specDeliveryFormGapParts splits an open point into the parts that only
// ask about the form of the result and the parts that ask for something
// else. The form is the run's own choice, so those parts do not hold the
// work; the rest still do.
func specDeliveryFormGapParts(gap string) (form []string, rest []string) {
	for _, part := range splitSpecGapParts(gap) {
		part = specTrimWords(part)
		if part == "" {
			continue
		}
		if intakePartIsDeliveryForm(part) {
			form = append(form, part)
			continue
		}
		rest = append(rest, part)
	}
	return form, rest
}

// specStripDeliveryFormGaps removes the delivery-form parts from a card's
// open point and leaves the rest: a fact only this person knows is still a
// real wait, and stripping it would run the work with that fact missing.
func specStripDeliveryFormGaps(card string) string {
	_, gap := specField(card, "还缺：", "还缺:")
	gap = specTrimWords(gap)
	if gap == "" || specGapIsClosed(gap) {
		return card
	}
	form, rest := specDeliveryFormGapParts(gap)
	if len(form) == 0 {
		return card
	}
	if len(rest) == 0 {
		return stripSpecGap(card)
	}
	return replaceSpecGap(card, strings.Join(rest, "；"))
}

// intakeQuestionIsDeliveryForm reports that this question asks about the
// form the result takes and about nothing else.
//
// Every part of it has to be about the form. A question that also asks
// for a fact only this person knows is a real wait.
func intakeQuestionIsDeliveryForm(question string) bool {
	parts := splitIntakeAskParts(question)
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		if !intakePartIsDeliveryForm(part) {
			return false
		}
	}
	return true
}

// intakePartIsDeliveryForm reports that this part of a question is about
// the form the result takes.
func intakePartIsDeliveryForm(part string) bool {
	p := strings.ToLower(specTrimWords(part))
	if p == "" {
		return false
	}
	for _, phrase := range []string{"交付形式", "文件形式", "输出形式", "交付格式", "输出格式", "文件类型", "交付方式", "结果形式"} {
		if strings.Contains(p, phrase) {
			return true
		}
	}
	formWord := strings.Contains(p, "格式") || strings.Contains(p, "形式")
	if !formWord && !specNamesDeliveryForm(p) {
		return false
	}
	// The question has to be a choice or a permission about that form:
	// 「做成 PDF 可以吗？」 and 「PDF 还是正文？」 are both about the form,
	// while 「把 PDF 里的表格核对一遍」 is the work itself.
	for _, c := range []string{"还是", "或者", "或", "哪个", "哪种", "什么", "可以吗", "行吗", "好不好", "要不要", "呢"} {
		if strings.Contains(p, c) {
			return true
		}
	}
	return false
}

func specGapQuestion(gap string) string {
	gap = strings.TrimSpace(gap)
	if gap == "" {
		return "还差一处要你定。"
	}
	if !strings.HasSuffix(gap, "？") && !strings.HasSuffix(gap, "?") {
		gap += "？"
	}
	gap = desktopbot.HidePlanMode(gap)
	if gap == "" {
		return "还差一处要你定。"
	}
	return gap
}

// SpecRefineBudget is how long the background spec may take. It does not
// hold the person's question.
var SpecRefineBudget = 20 * time.Second

const specRefineSystem = `You write the hidden task spec for one desktop bot. The person does not see this. Return one JSON object and nothing else. The object has one string field, instruction.

instruction is the whole spec in the language of the latest message. Use these labels, each on its own line: 目标, 约束, 完成标准, 还缺. 目标 is the outcome. 约束 is what must not be done, from what was already said. 完成标准 is how the finished job is checked. 还缺 is the one fact only this person knows, or empty when nothing is missing. 还缺 is never a permission question: whether to go ahead, whether to run it now, whether it may be done (是否、要不要、可以吗、行吗) is not a missing fact, because the person already said go ahead when they wanted the work done. Website account, login, verification, and publish-versus-draft points are not 还缺: use the account already signed in on the bot's desktop, let execution discover login or verification walls, and treat 发到/发布/发帖/post/publish as public publishing unless the person explicitly said 草稿/draft. Keep every fact already written under 目标, 约束, and 完成标准. While 还缺 is open, put the latest message on the 这次补充 line only. Leave 目标, 约束, 完成标准, and the open 还缺 as they are. Keep a 这次补充 line that is already written. A line under 这次补充 does not by itself close 还缺. Do not drop 目标 or 完成标准 that are already written. Do not clear an open 还缺. Do not invent sites, files, or steps they did not ask for. Do not say 规划模式, 規劃模式, or plan mode.`

// specRefineNoDesktopClause keeps a computerless bot's card off the surface
// the intake prompt must not name either.
const specRefineNoDesktopClause = "\n\nThis bot has no computer and no desktop. 目标, 约束, 完成标准, 还缺, and 这次补充 must not mention a desktop, a screen, a window, or a screenshot, and must not order work that needs one."

// specRefineSystemFor returns the spec rewrite prompt for this bot's surface.
func specRefineSystemFor(noDesktop bool) string {
	if !noDesktop {
		return specRefineSystem
	}
	return specRefineSystem + specRefineNoDesktopClause
}

// RefineOpenSpec rewrites the open spec in the background. gen is the
// generation NoteSpec returned for this turn. A newer message or a settled
// job makes the write drop.
func RefineOpenSpec(ctx context.Context, tenant, user, bot string, gen uint64, draft, latest string, earlier []string, noDesktop bool, classify BotIntakeClassifier) {
	draft = strings.TrimSpace(draft)
	if classify == nil || gen == 0 || draft == "" || desktopbot.SpecGen(tenant, user, bot) != gen {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, SpecRefineBudget)
	defer cancel()
	var b strings.Builder
	b.WriteString("spec so far:\n")
	b.WriteString(clipSpecRunes(draft, 800))
	if len(earlier) > 0 {
		b.WriteString("\nearlier messages:")
		n := 0
		for _, line := range earlier {
			line = oneLineRunes(line, 200)
			if line == "" {
				continue
			}
			n++
			if n > 8 {
				break
			}
			b.WriteString("\n- ")
			b.WriteString(line)
		}
	}
	b.WriteString("\nlatest message:\n")
	b.WriteString(oneLineRunes(latest, 800))
	raw, err := classify(cctx, specRefineSystemFor(noDesktop), b.String())
	if err != nil || desktopbot.SpecGen(tenant, user, bot) != gen {
		return
	}
	card, ok := parseSpecCard(raw)
	if !ok {
		return
	}
	card = canonicalSpecCardLabels(desktopbot.StripPlanModeLabels(card))
	if card == "" || !specRewriteKeeps(draft, card, latest) {
		return
	}
	if r := []rune(card); len(r) > 4000 {
		card = string(r[:4000])
	}
	desktopbot.ReplaceSpec(tenant, user, bot, gen, card)
}

func parseSpecCard(raw string) (string, bool) {
	start, end := strings.Index(raw, "{"), strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return "", false
	}
	var v struct {
		Instruction string `json:"instruction"`
	}
	if json.Unmarshal([]byte(raw[start:end+1]), &v) != nil {
		return "", false
	}
	card := strings.TrimSpace(v.Instruction)
	if card == "" {
		return "", false
	}
	return card, true
}

// specRewriteKeeps refuses a background rewrite that drops or replaces a
// fact already written. The open point can grow, and it cannot be swapped
// for a different question. Either colon is the same label.
func specRewriteKeeps(draft, card, latest string) bool {
	draft = canonicalSpecCardLabels(draft)
	card = canonicalSpecCardLabels(card)
	if !specFieldKept(draft, card, "目标：", "目标:") ||
		!specFieldKept(draft, card, "约束：", "约束:") ||
		!specFieldKept(draft, card, "完成标准：", "完成标准:") {
		return false
	}
	if gap := specTrimWords(specGapOpen(draft)); gap != "" {
		next := specTrimWords(specGapOpen(card))
		if next == "" || !strings.Contains(next, gap) {
			return false
		}
	}
	latest = specTrimWords(latest)
	if latest != "" && specGapOpen(draft) != "" &&
		strings.Contains(specTrimWords(specSettledBody(card)), latest) &&
		!strings.Contains(specTrimWords(specSettledBody(draft)), latest) {
		return false
	}
	if _, extra := specField(draft, "这次补充：", "这次补充:"); extra != "" {
		_, kept := specField(card, "这次补充：", "这次补充:")
		if !strings.Contains(kept, extra) && !strings.Contains(specTrimWords(kept), specTrimWords(extra)) {
			return false
		}
	}
	return true
}

// specFieldKept reports that a fact already written under this label is still
// in the rewrite. A longer line may contain the old fact. A different fact
// may not replace it.
func specFieldKept(draft, card string, labels ...string) bool {
	_, old := specField(draft, labels...)
	old = specTrimWords(old)
	if old == "" {
		return true
	}
	_, next := specField(card, labels...)
	return strings.Contains(specTrimWords(next), old)
}

// preferIndependentWeatherOrder is the deterministic safety net under the
// model decision. Weather orders differ only by their city, so the model can
// mistake a complete second order ("重庆天气，生成pdf") for a redirection of
// the city task already running. Without explicit correction words, a different
// city is another order: folding it into the first run both loses the second
// task row and changes work the person did not ask to redirect.
func preferIndependentWeatherOrder(content string, running []BotIntakeRun, out BotIntake) BotIntake {
	if out.Kind != "change" && out.Kind != "supplement" {
		return out
	}
	if out.Spec || strings.TrimSpace(out.RunID) == "" || intakeHasRedirectWords(content) {
		return out
	}
	city := intakeWeatherCity(content)
	if city == "" {
		return out
	}
	target := ""
	for _, run := range running {
		if run.RunID == out.RunID {
			target = run.Task
			break
		}
	}
	if target == "" || !strings.Contains(target, "天气") {
		return out
	}
	targetCity := intakeWeatherCity(target)
	if targetCity == "" || targetCity == city {
		return out
	}
	ack := strings.TrimSpace(out.Ack)
	if strings.Contains(ack, "改成") || strings.Contains(ack, "改为") || strings.Contains(ack, "换成") {
		ack = ""
	}
	return BotIntake{
		Kind:        "new",
		Instruction: content,
		Ack:         ack,
		Pace:        "direct",
		Phase:       "execute",
		Reason:      "independent weather order",
	}
}

func intakeHasRedirectWords(content string) bool {
	for _, mark := range []string{"改成", "改为", "换成", "不是", "不要", "改查", "instead", "rather than"} {
		if strings.Contains(strings.ToLower(content), mark) {
			return true
		}
	}
	return false
}

// intakeWeatherCity names the place target in a Chinese weather order. It is
// deliberately structural rather than a city dictionary: county-level places
// such as 崇州 must work too, and a hardcoded list cannot name them all. Time
// words are cut first, so "北京未来5天" still yields 北京 while "明天" alone is
// not mistaken for a place.
func intakeWeatherCity(text string) string {
	idx := strings.Index(text, "天气")
	if idx < 0 {
		return ""
	}
	runes := []rune(text[:idx])
	cut := len(runes)
	for i := range runes {
		if intakeWeatherTimeAt(runes, i) {
			cut = i
			break
		}
	}
	runes = runes[:cut]
	for len(runes) > 0 && !unicode.Is(unicode.Han, runes[len(runes)-1]) {
		runes = runes[:len(runes)-1]
	}
	start := len(runes)
	for start > 0 && unicode.Is(unicode.Han, runes[start-1]) {
		start--
	}
	candidate := string(runes[start:])
	for _, suffix := range []string{"的", "市", "县", "区"} {
		candidate = strings.TrimSuffix(candidate, suffix)
	}
	// Strip request verbs, longest first. What remains is the place noun.
	verbs := []string{"帮我查询一下", "帮我查询", "帮我查一下", "给我查询", "帮我查", "给我查", "查询一下", "查询", "查一下", "查下", "查看", "了解", "看看", "看一下", "帮我", "给我", "我要", "我想", "请", "查"}
	changed := true
	for changed {
		changed = false
		for _, verb := range verbs {
			if strings.HasPrefix(candidate, verb) {
				candidate = strings.TrimPrefix(candidate, verb)
				changed = true
			}
		}
	}
	for _, suffix := range []string{"的", "市", "县", "区"} {
		candidate = strings.TrimSuffix(candidate, suffix)
	}
	n := len([]rune(candidate))
	if n < 2 || n > 4 {
		return ""
	}
	switch candidate {
	case "今天", "明天", "后天", "昨天", "最近", "近期", "未来", "当地", "本地", "这里", "那边", "全国", "全省", "天气":
		return ""
	}
	return candidate
}

func intakeWeatherTimeAt(runes []rune, i int) bool {
	if i < 0 || i >= len(runes) {
		return false
	}
	rest := string(runes[i:])
	for _, mark := range []string{"今天", "明天", "后天", "昨天", "今晚", "今夜", "最近", "近期", "未来", "今后", "这周", "本周", "下周", "现在"} {
		if strings.HasPrefix(rest, mark) {
			return true
		}
	}
	// Arabic digits in this position are almost always a forecast length
	// ("未来5天"). Chinese city names do not contain Arabic digits.
	return unicode.IsDigit(runes[i])
}

func liveIntakeRuns(in []BotIntakeRun) []BotIntakeRun {
	var out []BotIntakeRun
	seen := map[string]bool{}
	for _, r := range in {
		id := strings.TrimSpace(r.RunID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, BotIntakeRun{RunID: id, Task: oneLineRunes(r.Task, 400)})
		if len(out) == 8 {
			break
		}
	}
	return out
}

func intakeUserPromptClean(content string, in BotIntakeInput, running []BotIntakeRun, commitments []Commitment) string {
	var b strings.Builder
	lang := strings.TrimSpace(in.Lang)
	if lang == "" {
		lang = "unspecified"
	}
	phase := strings.TrimSpace(in.Phase)
	if phase == "" {
		phase = "unspecified"
	}
	b.WriteString("language: ")
	b.WriteString(oneLineRunes(lang, 40))
	b.WriteString("\nphase: ")
	b.WriteString(oneLineRunes(phase, 20))
	if persona := strings.TrimSpace(in.Persona); persona != "" {
		b.WriteString("\npersona already kept:\n")
		b.WriteString(oneLineRunes(persona, 400))
	}
	if len(in.Timers) > 0 {
		b.WriteString("\ntimers already armed:")
		n := 0
		for _, timer := range in.Timers {
			action := oneLineRunes(timer.Action, 200)
			if action == "" {
				continue
			}
			n++
			if n > 4 {
				break
			}
			b.WriteString("\n- ")
			b.WriteString(oneLineRunes(timer.Name, 40))
			if timer.IntervalMinutes > 0 {
				b.WriteString(" every ")
				b.WriteString(itoa(timer.IntervalMinutes))
				b.WriteString(" minutes")
			} else {
				b.WriteString(" at ")
				b.WriteString(itoa(timer.Hour))
				b.WriteString(":")
				if timer.Minute < 10 {
					b.WriteString("0")
				}
				b.WriteString(itoa(timer.Minute))
				if timer.DayOfWeek >= 0 && timer.DayOfWeek <= 6 {
					b.WriteString(" day_of_week ")
					b.WriteString(itoa(timer.DayOfWeek))
				}
			}
			b.WriteString(": ")
			b.WriteString(action)
		}
	}
	if len(in.Earlier) > 0 {
		b.WriteString("\nearlier messages:")
		n := 0
		for _, line := range in.Earlier {
			line = oneLineRunes(line, 200)
			if line == "" {
				continue
			}
			n++
			if n > 8 {
				break
			}
			b.WriteString("\n- ")
			b.WriteString(line)
		}
	}
	if len(running) == 0 {
		b.WriteString("\nrunning tasks: none")
	} else {
		b.WriteString("\nrunning tasks:")
		for i, r := range running {
			b.WriteString("\n")
			b.WriteString(itoa(i + 1))
			b.WriteString(". ")
			task := strings.TrimSpace(r.Task)
			if task == "" {
				task = "(no description)"
			}
			b.WriteString(oneLineRunes(task, 300))
		}
	}
	if len(commitments) > 0 {
		b.WriteString("\nopen commitments:")
		for i, c := range commitments {
			if i >= 8 {
				break
			}
			b.WriteString("\n- id ")
			b.WriteString(c.ID)
			b.WriteString(" status ")
			b.WriteString(c.Status)
			if c.WaitReason != "" && c.WaitReason != CommitmentWaitNone {
				b.WriteString(" wait ")
				b.WriteString(c.WaitReason)
			}
			if c.ActiveRunID != "" {
				b.WriteString(" active_run ")
				b.WriteString(c.ActiveRunID)
			}
			b.WriteString(" spec_v")
			b.WriteString(itoa(c.SpecVersion))
			b.WriteString(": ")
			title := firstNonEmpty(c.Title, c.CurrentSpec, c.OriginalRequest)
			b.WriteString(oneLineRunes(title, 180))
			if c.OpenQuestion != "" {
				b.WriteString(" | waiting_for: ")
				b.WriteString(oneLineRunes(c.OpenQuestion, 120))
			} else if c.NextAction != "" {
				b.WriteString(" | next: ")
				b.WriteString(oneLineRunes(c.NextAction, 120))
			}
		}
	}
	b.WriteString("\nnew message:\n")
	b.WriteString(oneLineRunes(content, 800))
	return b.String()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d [8]byte
	i := len(d)
	for n > 0 {
		i--
		d[i] = byte('0' + n%10)
		n /= 10
	}
	return string(d[i:])
}

func parseBotIntake(raw string) (BotIntake, bool) {
	start, end := strings.Index(raw, "{"), strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return BotIntake{}, false
	}
	var v struct {
		Kind        string             `json:"kind"`
		Run         *int               `json:"run"`
		Commitment  string             `json:"commitment"`
		Instruction string             `json:"instruction"`
		Ack         string             `json:"ack"`
		Pace        string             `json:"pace"`
		Told        string             `json:"told"`
		Persona     string             `json:"persona"`
		Schedule    *BotIntakeSchedule `json:"schedule"`
		Reason      string             `json:"reason"`
		Phase       string             `json:"phase"`
		Spec        bool               `json:"spec"`
	}
	if json.Unmarshal([]byte(raw[start:end+1]), &v) != nil {
		return BotIntake{}, false
	}
	// A decision that names no run is a decision about no run. The model is
	// asked for the field, but one that leaves it out used to throw the whole
	// answer away: the message then fell back to "a new task with the
	// person's own words", and the chat showed the canned receipt instead
	// of the sentence the model had written. A kind that needs a run still
	// gets one from the running list, or it becomes that same new task
	// (normalizeBotIntake, "no run").
	run := 0
	if v.Run != nil {
		run = *v.Run
	}
	if run < 0 {
		run = 0
	}
	out := BotIntake{
		Kind:         strings.ToLower(strings.TrimSpace(v.Kind)),
		CommitmentID: strings.TrimSpace(v.Commitment),
		Instruction:  strings.TrimSpace(v.Instruction),
		Ack:          oneLineRunes(v.Ack, 200),
		Pace:         strings.ToLower(strings.TrimSpace(v.Pace)),
		Told:         oneLineRunes(v.Told, 400),
		Persona:      strings.TrimSpace(v.Persona),
		Schedule:     v.Schedule,
		Reason:       oneLineRunes(v.Reason, 120),
		Phase:        strings.ToLower(strings.TrimSpace(v.Phase)),
		Spec:         v.Spec,
	}
	// temporary: the index, rewritten by normalize
	out.RunID = itoa(run)
	return out, true
}

func normalizeBotIntake(in BotIntake, content string, running []BotIntakeRun, commitments []Commitment, commitmentRuns map[string]string) BotIntake {
	kind := canonicalIntakeKind(in.Kind, in.Pace)
	if spec, ok := normalizeSpecIntake(in, kind, content); ok {
		return spec
	}
	idx := 0
	if n, ok := atoi(in.RunID); ok {
		idx = n
	}
	var runID string
	if idx >= 1 && idx <= len(running) {
		runID = running[idx-1].RunID
	}
	commitmentID := strings.TrimSpace(in.CommitmentID)
	runIDFromActiveCommitment := false
	if commitmentID != "" {
		matched := false
		for _, c := range commitments {
			if c.ID == commitmentID {
				matched = true
				// A valid commitment id is the durable target. It wins over the model's
				// numeric run hint, which can point at an unrelated row in a multi-task list.
				runID = strings.TrimSpace(c.ActiveRunID)
				runIDFromActiveCommitment = runID != ""
				if runID == "" {
					runID = commitmentRuns[c.ID]
				}
				break
			}
		}
		if !matched {
			commitmentID = ""
		}
	}
	needsRun := kind == "supplement" || kind == "change" || kind == "stop" || kind == "pause" || kind == "continue"
	if commitmentID != "" && runID != "" && !runIDFromActiveCommitment {
		live := false
		for _, run := range running {
			if run.RunID == runID {
				live = true
				break
			}
		}
		if !live {
			// commitmentRuns also remembers the latest terminal run for recovery. That
			// id is not a live steering target; the commitment is the durable target.
			// active_run_id itself is control-plane state and may be fresher than the
			// caller's running-run snapshot, so it is exempt from this snapshot check.
			runID = ""
		}
	}
	if needsRun && runID == "" && len(running) == 1 && commitmentID == "" {
		runID = running[0].RunID
	}
	commitmentControl := commitmentID != "" && (kind == "stop" || kind == "pause" || kind == "continue" || kind == "supplement" || kind == "change")
	if needsRun && runID == "" && !commitmentControl {
		// A kind that steers a run, naming no run, has nothing to steer.
		//
		// The old shape turned it into a new task with the person's own
		// words, so 「停止」 and 「继续」 became tasks of their own on the
		// bot on hub3 (2026-12-12). A stop or a pause finds nothing and is
		// answered as such; a continue with nothing running is a chat
		// line. A supplement or a change with nothing running keeps the
		// new order, because the model wrote the whole order for it.
		switch kind {
		case "stop", "pause":
			return BotIntake{Kind: kind, Instruction: "", Pace: "direct", Phase: "execute", Ack: in.Ack, Reason: "nothing to steer"}
		case "continue":
			if cat, bare := desktopbot.DetectBareConfirmation(content); bare && cat == desktopbot.BareConfirmationContinue {
				return BotIntake{Kind: "continue", Instruction: "", Pace: "direct", Phase: "execute", Ack: in.Ack, Reason: "nothing to continue"}
			}
		}
		order := strings.TrimSpace(in.Instruction)
		if order == "" {
			order = content
		}
		return BotIntake{Kind: "new", Instruction: order, Pace: "direct", Phase: "execute", Ack: in.Ack, Reason: "no run"}
	}
	if kind == "continue" && len(running) == 0 && commitmentID == "" {
		if cat, bare := desktopbot.DetectBareConfirmation(content); bare && cat == desktopbot.BareConfirmationContinue {
			return BotIntake{Kind: "continue", Instruction: "", Pace: "direct", Phase: "execute", Ack: in.Ack, Reason: "nothing to continue"}
		}
		order := strings.TrimSpace(in.Instruction)
		if order == "" {
			order = content
		}
		return BotIntake{Kind: "new", Instruction: order, Pace: "direct", Phase: "execute", Ack: in.Ack, Reason: "nothing to continue"}
	}
	instruction := strings.TrimSpace(in.Instruction)
	if instruction == "" && (kind == "new" || kind == "supplement" || kind == "change") {
		instruction = content
	}
	if kind == "change" && instruction != "" && !strings.HasPrefix(instruction, botIntakeChangeMark) {
		instruction = botIntakeChangeMark + instruction
	}
	if r := []rune(instruction); len(r) > 4000 {
		instruction = string(r[:4000])
	}
	out := BotIntake{
		Kind:         kind,
		RunID:        runID,
		CommitmentID: commitmentID,
		Instruction:  instruction,
		Ack:          in.Ack,
		Pace:         in.Pace,
		Told:         in.Told,
		Persona:      clipPersona(in.Persona),
		Reason:       in.Reason,
	}
	if kind == "schedule" {
		sched, ok := validIntakeSchedule(in.Schedule)
		if !ok {
			return BotIntake{Kind: "new", Instruction: content, Pace: "direct", Phase: "execute", Ack: in.Ack, Reason: "bad schedule"}
		}
		out.Schedule = sched
		out.Pace = "schedule"
	}
	if out.Pace == "" {
		switch kind {
		case "reply":
			out.Pace = "reply"
		case "ask":
			out.Pace = "ask"
		case "status":
			out.Pace = "status"
		case "schedule":
			out.Pace = "schedule"
		default:
			out.Pace = "direct"
		}
	}
	if kind == "reply" || kind == "ask" {
		if strings.TrimSpace(out.Told) == "" {
			out.Told = out.Ack
		}
		if strings.TrimSpace(out.Told) == "" && strings.TrimSpace(out.Ack) == "" {
			// A chat line with no line in it is still a chat line. The
			// old shape turned it into a task with the person's own
			// words, so a broken answer started a job.
			out.Ack = desktopbot.UndecidedChatReply()
			if kind == "ask" {
				out.Ack = desktopbot.AskFallbackReply()
			}
			out.Told = out.Ack
		}
		out.Instruction = ""
	}
	if kind == "status" {
		out.Instruction = oneLineRunes(instruction, 200)
		out.Ack = ""
	}
	if kind == "continue" {
		out.Instruction = ""
	}
	out.Phase = intakePhase(kind, in.Phase)
	return out
}

// normalizeSpecIntake is the hidden specifying turn. Unsettled work stays a
// question: no desktop run, and the sentence does not name a planning mode.
// A settled spec is an ordinary new task whose instruction is that spec.
// Schedule, status, stop, pause, and reply are not specifying turns.
func normalizeSpecIntake(in BotIntake, kind, content string) (BotIntake, bool) {
	if !in.Spec {
		return BotIntake{}, false
	}
	switch kind {
	case "schedule", "status", "stop", "pause", "reply":
		return BotIntake{}, false
	}
	instruction := strings.TrimSpace(in.Instruction)
	if instruction == "" {
		instruction = strings.TrimSpace(content)
	}
	instruction = canonicalSpecCardLabels(instruction)
	if r := []rune(instruction); len(r) > 4000 {
		instruction = string(r[:4000])
	}
	ack := desktopbot.HidePlanMode(in.Ack)
	told := desktopbot.HidePlanMode(in.Told)
	settled := strings.EqualFold(strings.TrimSpace(in.Phase), "execute") && kind != "ask"
	if settled {
		return BotIntake{
			Kind:        "new",
			Instruction: instruction,
			Ack:         ack,
			Told:        told,
			Pace:        "direct",
			Spec:        true,
			Phase:       "execute",
			Reason:      in.Reason,
			Persona:     clipPersona(in.Persona),
		}, true
	}
	return BotIntake{
		Kind:        "ask",
		Instruction: instruction,
		Ack:         ack,
		Told:        told,
		Pace:        "ask",
		Spec:        true,
		Phase:       "plan",
		Reason:      in.Reason,
		Persona:     clipPersona(in.Persona),
	}, true
}

// intakePhase is the model's phase, with execute as the only default.
// continue and reply are follow-ups and always run. Anything other than
// the word plan is execute. There is no keyword list over the message.
func intakePhase(kind, raw string) string {
	if kind == "continue" || kind == "reply" {
		return "execute"
	}
	if strings.EqualFold(strings.TrimSpace(raw), "plan") {
		return "plan"
	}
	return "execute"
}

func canonicalIntakeKind(kind, pace string) string {
	switch kind {
	case "new", "supplement", "change", "stop", "pause", "continue", "reply", "ask", "schedule", "status":
		return kind
	case "chat", "small_talk":
		return "reply"
	case "new_task", "parallel", "separate":
		return "new"
	case "modify", "replace", "redirect":
		return "change"
	}
	switch pace {
	case "reply":
		return "reply"
	case "ask":
		return "ask"
	case "schedule":
		return "schedule"
	case "status":
		return "status"
	}
	// A kind this contract does not name is a decision that was not
	// made. It is a chat line, not a work order: the same rule the
	// missing decision follows, because a task that starts by itself
	// cannot be taken back.
	return "reply"
}

// completeIntakeSchedule fills the clock fields a schedule left out. The
// named timer, or the only timer when the name was left out, supplies each
// missing field. A field the decision set is kept. Without this, a decision
// that names the timer but omits part of the clock is rejected and the
// message starts a new job.
func completeIntakeSchedule(in BotIntake, timers []BotIntakeTimer) BotIntake {
	if canonicalIntakeKind(in.Kind, in.Pace) != "schedule" || in.Schedule == nil || len(timers) == 0 {
		return in
	}
	sched := *in.Schedule
	picked := pickIntakeTimer(timers, sched.Name)
	if picked == nil {
		return in
	}
	if strings.TrimSpace(sched.Name) == "" {
		sched.Name = picked.Name
	}
	// An interval timer stays on its interval unless the decision names a
	// complete clock. One of hour or minute is not a new time.
	explicitClock := sched.Hour != nil && sched.Minute != nil
	if sched.IntervalMinutes == 0 && !explicitClock && picked.IntervalMinutes > 0 {
		sched.IntervalMinutes = picked.IntervalMinutes
		sched.Hour, sched.Minute = nil, nil
	} else if sched.IntervalMinutes == 0 {
		if sched.Hour == nil {
			h := picked.Hour
			sched.Hour = &h
		}
		if sched.Minute == nil {
			m := picked.Minute
			sched.Minute = &m
		}
	}
	if sched.IntervalMinutes == 0 && sched.DayOfWeek == nil && picked.IntervalMinutes == 0 && picked.DayOfWeek >= 0 && picked.DayOfWeek <= 6 {
		d := picked.DayOfWeek
		sched.DayOfWeek = &d
	}
	in.Schedule = &sched
	return in
}

// pickIntakeTimer identifies the armed timer by the name the decision used.
// An empty name means the only armed timer. A different name is a different
// timer and does not borrow this one's clock.
func pickIntakeTimer(timers []BotIntakeTimer, name string) *BotIntakeTimer {
	name = strings.TrimSpace(name)
	if name != "" {
		for i := range timers {
			if timers[i].Name == name {
				return &timers[i]
			}
		}
		return nil
	}
	if len(timers) == 1 {
		return &timers[0]
	}
	return nil
}

func validIntakeSchedule(s *BotIntakeSchedule) (*BotIntakeSchedule, bool) {
	if s == nil {
		return nil, false
	}
	mode := strings.ToLower(strings.TrimSpace(s.Mode))
	if mode == "" {
		mode = "create"
	}
	if mode != "create" && mode != "cancel" {
		return nil, false
	}
	out := &BotIntakeSchedule{Name: oneLineRunes(s.Name, 80), Mode: mode}
	if mode == "cancel" {
		return out, true
	}
	if s.IntervalMinutes > 0 {
		if s.IntervalMinutes > 7*24*60 {
			return nil, false
		}
		out.IntervalMinutes = s.IntervalMinutes
		if s.DayOfWeek != nil {
			d := *s.DayOfWeek
			if d < 0 || d > 6 {
				return nil, false
			}
			out.DayOfWeek = &d
		}
		return out, true
	}
	if s.Hour == nil || s.Minute == nil {
		return nil, false
	}
	h, m := *s.Hour, *s.Minute
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return nil, false
	}
	out.Hour, out.Minute = &h, &m
	if s.DayOfWeek != nil {
		d := *s.DayOfWeek
		if d < 0 || d > 6 {
			return nil, false
		}
		out.DayOfWeek = &d
	}
	return out, true
}

func clipPersona(s string) string {
	s = strings.TrimSpace(s)
	if s == "-" {
		return s
	}
	return oneLineRunes(s, 500)
}

// botSavedPreferences reads the bot's own persisted preference and instruction
// memories (saved via SaveBotPreference / /api/v1/memory) so small talk and
// Intake follow in-conversation tone/persona changes on subsequent turns too.
func (s *Service) botSavedPreferences(ctx context.Context, p Principal, botID string) []string {
	if s == nil || strings.TrimSpace(botID) == "" {
		return nil
	}
	var out []string
	for _, cat := range []string{"preference", "instruction"} {
		res, err := s.ListUserMemories(ctx, p, UserMemoryListInput{
			Category: cat,
			BotID:    botID,
			Limit:    4,
		})
		if err != nil || res == nil || len(res.Items) == 0 {
			continue
		}
		for _, item := range res.Items {
			if text := oneLineRunes(strings.TrimSpace(item.Content), 160); text != "" {
				out = append(out, text)
			}
		}
	}
	return out
}

func mergeIntakePersonaWithBotStyle(persona string, meta map[string]string, savedPrefs ...string) string {
	base := strings.TrimSpace(persona)
	var parts []string
	add := func(raw string, maxRunes int) {
		line := oneLineRunes(strings.TrimSpace(raw), maxRunes)
		if line == "" {
			return
		}
		for _, existing := range parts {
			if strings.Contains(existing, line) {
				return
			}
		}
		parts = append(parts, line)
	}
	if base != "" {
		parts = append(parts, base)
	}
	if len(meta) > 0 {
		add(meta["hub_bot_style_soul"], 240)
		add(meta["hub_bot_style_memory"], 240)
	}
	for _, pref := range savedPrefs {
		add(pref, 160)
	}
	if len(parts) == 0 {
		return ""
	}
	return oneLineRunes(strings.Join(parts, "；"), 600)
}

func atoi(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}
