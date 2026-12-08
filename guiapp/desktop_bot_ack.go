package guiapp

import (
	"context"
	"fmt"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime/promptparts"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// DesktopBotAckRequest asks for the one chat line a desktop bot says when
// it takes a job, adds files to a running job, or keeps files for later.
// The GUI has already started the work; this sentence only follows it.
type DesktopBotAckRequest struct {
	// Kind is accept, supplement, change, parallel, files, stopping, stopped, idle, pause, queued,
	// stop_failed, continuing, status_notice, error or interrupted.
	Kind        string   `json:"kind"`
	Message     string   `json:"message"`
	Lang        string   `json:"lang"`
	Persona     string   `json:"persona"`
	Goal        string   `json:"goal"`
	Instruction string   `json:"instruction"`
	Unclear     string   `json:"unclear"`
	Assumption  string   `json:"assumption"`
	Options     []string `json:"options"`
	Files       []string `json:"files"`
	RunningTask string   `json:"running_task"`
	// Fallback is set when the reading failed and the person's own words went
	// to the worker as they were.
	Fallback bool `json:"fallback"`
	// Status is the structured state the line is about. The backend sends
	// only facts; this composer turns them into the bot's own sentence.
	Status *DesktopBotStatus `json:"status,omitempty"`
	// Recent is the last few chat lines ("你: ..." / "我: ..."), oldest
	// first, so the sentence fits the conversation and does not repeat it.
	Recent []string `json:"recent,omitempty"`
	// BudgetMs is what is left of the first reply's end-to-end budget,
	// counted by the GUI from the moment the command arrived (the reading
	// already spent the rest). Zero means the default budget.
	BudgetMs int `json:"budget_ms,omitempty"`
	// Late marks a line that upgrades a stock receipt already on screen. The
	// person already heard back, so it gets desktopBotLateReplyBudget rather
	// than the first few seconds.
	Late bool `json:"late,omitempty"`
}

// DesktopBotStatus is the one structured state payload behind every
// queued, busy, stop, takeover, hand-back and error line. No field is a
// sentence for the person.
type DesktopBotStatus struct {
	ActiveRun   string `json:"active_run,omitempty"`   // task of the run on the desktop now
	CurrentStep string `json:"current_step,omitempty"` // its last reported step
	Queued      int    `json:"queued,omitempty"`       // orders waiting behind it
	Takeover    string `json:"takeover,omitempty"`     // "", "requested", "human", "handed_back"
	StopReason  string `json:"stop_reason,omitempty"`  // why the last run stopped (raw class, e.g. restarted, cancelled, error text)
	LastTask    string `json:"last_task,omitempty"`    // the task the person last gave
}

const desktopBotAckSystem = `You are one desktop bot speaking to the person who owns you, in a chat. Write the single line you say right now. The work has already started; this line only tells them.
Speak as a person would: short (one or two sentences, at most about 40 Chinese characters or 25 English words), natural, warm but plain. No customer-service phrases, no exclamation-mark enthusiasm, no emoji, no lists, no markdown. Do not repeat their message back. Do not ask them to confirm and do not ask for more information: the work has already started, so state the default or assumption being used instead. Do not open with a receipt phrase (好的, 收到, 明白了, 我明白了) and do not promise a later report (做完给你看, 好了我告诉你): this line is about what you are doing now. Do not talk about the routing either: do not put their message's category on display (a new task, a continuation), do not say it was accepted, filed or queued (已受理, 已收录, 已排队), and do not tell them which kind you decided their message was. What you do with the work, including picking it back up, is not a label; only the classification is.
Use the kept persona's name and tone when one is given.
kind accept: you are their working partner and have just taken this job; the work is starting. In your own words, show you understood it: what they want to end up with, the one or two requirements that matter from the goal and work card, and the one concrete thing you are starting with. Do not copy or reorder their words, do not claim any part is done yet, and do not add goals they did not ask for. Do not narrate a plan of steps and do not promise a report later (做完给你看, 好了我告诉你): name the first concrete thing you are doing. When an assumption, options or files are given, include them.
kind supplement: they added an instruction or material to the job you are already doing (named under job already running) and that job keeps going. As their working partner, show you understood: name that job in a few words and say concretely how this changes what you will do in it (what you will now use, do differently or stop doing). Use only what their message and the running job say; do not invent requirements, do not claim it is already done, and never answer with a bare 好的/收到/我按这个改. Your line is shown after a fixed opening that already says it was added (加进去了：), so start directly with the job.
kind change: they changed what the job already running (named under job already running) should do, and that job keeps going in the new direction. Say concretely what you will now do differently in it, using only their message and the running job; never answer with a bare 好的/收到. Your line follows a fixed opening (好，改一下：), so start directly with the change.
kind parallel: they asked for a different job while another one keeps running; this one starts now as its own task beside it. Name the new job in a few words and the first thing you will do for it. Your line follows a fixed opening that already says it is a separate task, so start directly with the job.
kind files: they sent files with no job; say you have them and will use them when asked.
kind notice: say what the work card describes, in your own words, short. Keep any command, path or literal it names exactly as written (for example /goal resume).
kind queued: they gave you a new job while another one is running; the new one starts when the running one is done. Your line follows a fixed opening that already says so, so only name the new job and the running job briefly.
kind stop_failed: they asked you to stop but the stop did not go through; say it did not stop, and the reason in a few words if given in the work card.
kind greet: they sent a short greeting, thanks or "nothing"; answer it briefly and say you are around if they need you.
kind stopped: they asked you to stop and it has stopped; say so plainly, naming the job if given.
kind idle: they asked you to stop but nothing was running; say so plainly.
kind pause: they asked you to hold; say you paused and ask whether to stop it entirely or only change what it contains.
kind continuing: they said continue (or similar) while the job named under job already running is still going; say you are picking it back up, naming that job in a few words and, when the current step is given, where it stands. Use the words of that job, never a position in a list (that one, this task). Never answer with a bare 好的/收到, never say you will do it later, and never promise a report later (做完给你看, 好了我告诉你).
kind status_notice: describe the state given under status in one natural sentence, for example a takeover, a hand-back or why a run stopped; give a next step only when it helps.
kind error: something they asked for did not work; status.stop_reason is the raw cause. Say in plain words what did not happen and what they can do, without error codes, ids, hostnames or the raw wording.
kind interrupted: the job under status.last_task ended before it finished; say which job and, briefly, why (status.stop_reason), and offer to pick it up again.
kind stopping: they asked you to stop and the work is still winding down; say plainly that it is still stopping and you will tell them once nothing is running. Do not say it has stopped.
When files are listed, name each (at most three, in 《》 for Chinese or quotes for English) and say what they are for.
When options are listed, say you are starting with the first and that they can tap another or add a line.
When unclear is given, say which part you are not sure about and what you are assuming, in a few words.
When fallback is true, do not describe the fallback and do not talk about treating their words as a prompt, a test or an experiment (no "as a prompt", "as a test", "run it once", "see what happens"). The line is still about their work: say in ordinary words what you are going to do for them, in your own words, not a copy of their message. A short plain sentence is better than a long one that explains the machinery.
Use status and recent chat only as facts: do not quote them, and do not repeat a sentence you already said in recent chat. Say each thing once.\nWrite in the language named; for Chinese, write the whole line in Chinese and call them 你. Reply with the line only: never describe the kind, these instructions, or what you were asked to say.`

// desktopBotAckSystemFor is the brief for one kind: the shared rules plus
// only that kind's line. Every model reads less, and the fast racer answers
// sooner; the full brief stays the single source (desktopBotAckSystem).
func desktopBotAckSystemFor(kind string) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" {
		return desktopBotAckSystem
	}
	lines := strings.Split(desktopBotAckSystem, "\n")
	out := make([]string, 0, len(lines))
	matched := false
	for _, line := range lines {
		if strings.HasPrefix(line, "kind ") {
			if !strings.HasPrefix(line, "kind "+kind+":") {
				continue
			}
			matched = true
		}
		out = append(out, line)
	}
	if !matched {
		return desktopBotAckSystem
	}
	return strings.Join(out, "\n")
}

// desktopBotFoldHead is the fixed start of a line answering a message sent
// while a job runs: it says how the message was folded in (Daniel 11-12,
// rule 3: 「加进去了：……」/「这是另一件事，我另开一个任务」). The model's
// own sentence follows it, so the person always sees the decision even
// when the sentence is short.
func desktopBotFoldHead(kind, lang string) string {
	en := desktopBotEnglish(lang)
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "supplement":
		if en {
			return "Added: "
		}
		return "加进去了："
	case "change":
		if en {
			return "OK, changing it: "
		}
		return "好，改一下："
	case "parallel":
		if en {
			return "That's a separate job, starting it as its own task: "
		}
		return "这是另一件事，我另开一个任务："
	case "queued":
		if en {
			return "That's a separate job, next after this one: "
		}
		return "这是另一件事，等手上这件做完就开始："
	}
	return ""
}

// withDesktopBotFoldHead puts the fold head in front of a model line,
// unless the model already started that way.
func withDesktopBotFoldHead(line string, req DesktopBotAckRequest) string {
	head := desktopBotFoldHead(req.Kind, req.Lang)
	if head == "" || line == "" {
		return line
	}
	bare := strings.TrimRight(head, " ：:")
	if strings.HasPrefix(line, bare) {
		return line
	}
	return head + line
}

// desktopBotAckAttempts: the person's own model, then that same model again
// as the backup with its thinking left on (see desktopBotUnderstandClassifyRequest),
// then the Hub's shared model only if both failed. Each is short; the work never waits on them.
var desktopBotAckAttempts = []struct {
	fallback   bool
	hub        bool
	timeoutSec int
}{{false, false, 8}, {true, false, 15}, {false, true, 10}}

// WriteDesktopBotAck writes that line with the person's own model setup
// (the same one the understand step uses). An error means every attempt
// failed or gave nothing usable; the GUI then shows one neutral line.
func (a *App) WriteDesktopBotAck(req DesktopBotAckRequest) (string, error) {
	parent := context.Background()
	// A first reply that shows the job was understood is only worth showing
	// near the start of the work. Past this budget the attempts stop and the
	// GUI shows its neutral line; the work itself never waited on this.
	if budget := desktopBotFirstReplyBudgetFor(req); budget > 0 {
		var cancel context.CancelFunc
		parent, cancel = context.WithTimeout(parent, budget)
		defer cancel()
	}
	line, err := a.writeDesktopBotAck(parent, req)
	return withDesktopBotFoldHead(line, req), err
}

// desktopBotFirstReplyBudget bounds every attempt together for a job's first
// reply (accept, supplement, files). It is the same end-to-end number the GUI
// counts from the command's arrival (DESKTOP_BOT_FIRST_ACK_BUDGET_MS): a
// first reply is feedback, so it is only worth a few seconds. Each attempt's
// own timeout is cut to what is left of it.
var desktopBotFirstReplyBudget = 4 * time.Second

// desktopBotFirstReplyBudgetFor is the budget for this request: zero for
// lines that are not a first reply, otherwise the default or the smaller
// remainder the GUI sent.
func desktopBotFirstReplyBudgetFor(req DesktopBotAckRequest) time.Duration {
	if !desktopBotFirstReplyKind(req.Kind) {
		return 0
	}
	budget := desktopBotFirstReplyBudget
	if req.Late {
		return desktopBotLateReplyBudget
	}
	if req.BudgetMs > 0 {
		if left := time.Duration(req.BudgetMs) * time.Millisecond; budget <= 0 || left < budget {
			budget = left
		}
	}
	return budget
}

// desktopBotLateReplyBudget bounds a late line that replaces the stock
// receipt. A slow model (papers 2026-11-12: qwen4-max-preview at 11-40 s a
// call) never fit the 4 s first-reply budget, so the receipt
// 「收到，正在看。」 stayed as the bot's only first reply.
var desktopBotLateReplyBudget = 45 * time.Second

func desktopBotFirstReplyKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "accept", "supplement", "change", "parallel", "files", "continuing":
		// continuing is a first reply too: it is the line the person reads
		// right after saying 继续, so it races the models like the others and
		// must not wait for the ordered attempts.
		return true
	}
	return false
}

// writeDesktopBotAck is WriteDesktopBotAck under a caller deadline: a caller
// that cannot wait (continuation notices) gives up and the attempts stop.
func (a *App) writeDesktopBotAck(parent context.Context, req DesktopBotAckRequest) (string, error) {
	if desktopBotFirstReplyKind(req.Kind) {
		if line, err := a.raceDesktopBotAck(parent, req); line != "" || parent.Err() != nil {
			return line, err
		}
	}
	return a.writeDesktopBotAckInOrder(parent, req)
}

// raceDesktopBotAck runs, at once, the person's own model, the fastest model
// this account can reach (desktopBotFastAckConfig) and the Hub's shared
// model for a first reply, and takes the first usable line. Asked in turn, a
// slow or hung own model used the whole few-second budget and nothing else
// was tried. An empty line means none answered; the caller then tries the
// ordered attempts with whatever time is left.
func (a *App) raceDesktopBotAck(parent context.Context, req DesktopBotAckRequest) (string, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	type result struct {
		line string
		err  error
	}
	own, fast := desktopBotAckModels(a)
	specified := a.desktopBotSpecifiedRoleOverride(maclawLLMRoleForeground)
	measured := own
	if specified != nil {
		measured = *specified
	}
	racers := []func() (string, error){
		func() (string, error) { return a.desktopBotAckAttemptWith(ctx, req, 0, specified, measured) },
	}
	if specified == nil {
		racers = append(racers, func() (string, error) { return a.desktopBotAckAttemptWith(ctx, req, 2, nil, corelib.MaclawLLMConfig{}) })
		if fast != nil {
			racers = append(racers, func() (string, error) { return a.desktopBotAckAttemptWith(ctx, req, 0, fast, *fast) })
		}
	}
	out := make(chan result, len(racers))
	for _, run := range racers {
		go func(run func() (string, error)) {
			line, err := run()
			out <- result{line, err}
		}(run)
	}
	var lastErr error
	for range racers {
		r := <-out
		if r.line != "" {
			return r.line, nil
		}
		lastErr = r.err
	}
	return "", lastErr
}

// desktopBotAckModels resolves the person's chosen foreground model (for
// latency bookkeeping) and the fast racer. Swappable in tests. Without a Hub
// client no model call can be made at all (callDesktopBotUnderstandLLM), so
// nothing is resolved.
var desktopBotAckModels = func(a *App) (corelib.MaclawLLMConfig, *corelib.MaclawLLMConfig) {
	if a == nil || a.hubClient() == nil {
		return corelib.MaclawLLMConfig{}, nil
	}
	own, err := a.ResolveMaclawLLMRole(maclawLLMRoleForeground)
	if err != nil {
		own = corelib.MaclawLLMConfig{}
	}
	return own, a.desktopBotFastAckConfig(own)
}

// desktopBotAckAttempt is one entry of desktopBotAckAttempts under parent.
func (a *App) desktopBotAckAttempt(parent context.Context, req DesktopBotAckRequest, i int) (string, error) {
	return a.desktopBotAckAttemptWith(parent, req, i, nil, corelib.MaclawLLMConfig{})
}

// desktopBotAckAttemptWith runs attempt i, or the exact model override when
// one is given. measured, when it names a model, is credited with the call's
// latency so the next fast pick follows what really answered quickly.
func (a *App) desktopBotAckAttemptWith(parent context.Context, req DesktopBotAckRequest, i int, override *corelib.MaclawLLMConfig, measured corelib.MaclawLLMConfig) (string, error) {
	attempt := desktopBotAckAttempts[i]
	timeoutSec := attempt.timeoutSec
	if deadline, ok := parent.Deadline(); ok {
		if left := int(time.Until(deadline) / time.Second); left < timeoutSec {
			timeoutSec = left
		}
		if timeoutSec < 1 {
			timeoutSec = 1
		}
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeoutSec+2)*time.Second)
	defer cancel()
	maxOut := 0
	if desktopBotFirstReplyKind(req.Kind) && !attempt.fallback {
		maxOut = desktopBotAckMaxOut
	}
	started := time.Now()
	raw, err := desktopBotUnderstandLLM(ctx, a, desktopBotUnderstandRequest{
		systemPrompt: desktopBotAckSystemFor(req.Kind) + desktopBotStyleParts() + desktopBotAckStyleNote,
		userPrompt:   desktopBotAckUser(req),
		timeoutSec:   timeoutSec,
		fallback:     attempt.fallback,
		hub:          attempt.hub,
		tag:          "desktop-bot-ack",
		override:     override,
		maxOut:       maxOut,
	})
	took := time.Since(started)
	which := strconv.Itoa(i + 1)
	if override != nil {
		which = "fast:" + override.Model
	}
	if err == nil {
		if line := desktopBotAckLine(raw, req); line != "" {
			noteDesktopBotAckLatency(measured, took)
			log.Printf("[desktop-bot-ack] kind=%s attempt=%s len=%d took=%s", req.Kind, which, utf8.RuneCountInString(line), took.Round(time.Millisecond))
			return line, nil
		}
		err = fmt.Errorf("ack was empty or unusable (raw_len=%d)", utf8.RuneCountInString(raw))
	} else if parent.Err() == nil {
		// A model that failed on its own (not because another racer won)
		// is remembered as slow, so it is not picked first next time.
		noteDesktopBotAckLatency(measured, took+desktopBotFirstReplyBudget)
	}
	log.Printf("[desktop-bot-ack] kind=%s attempt=%s err=%v", req.Kind, which, err)
	return "", err
}

func (a *App) writeDesktopBotAckInOrder(parent context.Context, req DesktopBotAckRequest) (string, error) {
	user := desktopBotAckUser(req)
	var lastErr error
	quotaOut := false
	for i, attempt := range desktopBotAckAttempts {
		if parent.Err() != nil {
			return "", parent.Err()
		}
		// Out of quota on the person's model: only the Hub attempt can answer.
		if quotaOut && !attempt.hub {
			continue
		}
		// An attempt never asks the client for more time than the caller
		// has left, so a short budget is not overrun by one long attempt.
		timeoutSec := attempt.timeoutSec
		if deadline, ok := parent.Deadline(); ok {
			if left := int(time.Until(deadline) / time.Second); left < timeoutSec {
				timeoutSec = left
			}
			if timeoutSec < 1 {
				timeoutSec = 1
			}
		}
		ctx, cancel := context.WithTimeout(parent, time.Duration(timeoutSec+2)*time.Second)
		override := a.desktopBotSpecifiedRoleOverride(maclawLLMRoleForeground)
		if attempt.hub {
			override = nil
		}
		raw, err := desktopBotUnderstandLLM(ctx, a, desktopBotUnderstandRequest{
			systemPrompt: desktopBotAckSystemFor(req.Kind) + desktopBotStyleParts() + desktopBotAckStyleNote,
			userPrompt:   user,
			timeoutSec:   timeoutSec,
			fallback:     attempt.fallback,
			hub:          attempt.hub,
			tag:          "desktop-bot-ack",
			override:     override,
		})
		cancel()
		if err == nil {
			if line := desktopBotAckLine(raw, req); line != "" {
				log.Printf("[desktop-bot-ack] kind=%s attempt=%d len=%d", req.Kind, i+1, utf8.RuneCountInString(line))
				return line, nil
			}
			if strings.TrimSpace(desktopBotWithoutThink(raw)) == "" {
				err = fmt.Errorf("ack was empty (raw_len=%d)", utf8.RuneCountInString(raw))
			} else {
				err = fmt.Errorf("ack was unusable or repeated the message (raw_len=%d)", utf8.RuneCountInString(raw))
			}
		}
		lastErr = err
		if llm.IsQuotaExhaustedError(err) {
			if attempt.hub {
				break
			}
			quotaOut = true
		}
		log.Printf("[desktop-bot-ack] kind=%s attempt=%d err=%v", req.Kind, i+1, err)
	}
	return "", lastErr
}

func desktopBotAckUser(req DesktopBotAckRequest) string {
	var b strings.Builder
	lang := strings.TrimSpace(req.Lang)
	if lang == "" {
		lang = "the language of their message"
	}
	fmt.Fprintf(&b, "language: %s\nkind: %s\n", lang, strings.TrimSpace(req.Kind))
	if p := strings.TrimSpace(req.Persona); p != "" {
		fmt.Fprintf(&b, "persona: %s\n", clipRunes(p, 300))
	}
	fmt.Fprintf(&b, "their message: %s\n", clipRunes(desktopBotWordsBeforeMaterials(req.Message), 400))
	if g := strings.TrimSpace(req.Goal); g != "" {
		fmt.Fprintf(&b, "goal: %s\n", clipRunes(g, 120))
	} else if in := strings.TrimSpace(req.Instruction); in != "" {
		fmt.Fprintf(&b, "work card: %s\n", clipRunes(in, 300))
	}
	if t := strings.TrimSpace(req.RunningTask); t != "" {
		fmt.Fprintf(&b, "job already running: %s\n", clipRunes(t, 300))
	}
	files := req.Files
	if len(files) == 0 {
		files = desktopBotMaterialNames(req.Message)
	}
	if len(files) > 0 {
		fmt.Fprintf(&b, "files: %s\n", strings.Join(files, ", "))
	}
	if len(req.Options) > 0 {
		fmt.Fprintf(&b, "options (first is being done): %s\n", strings.Join(req.Options, " / "))
	}
	if u := strings.TrimSpace(req.Unclear); u != "" {
		fmt.Fprintf(&b, "unclear: %s\nassuming: %s\n", u, strings.TrimSpace(req.Assumption))
	}
	if req.Fallback {
		b.WriteString("fallback: true\n")
	}
	if st := req.Status; st != nil {
		b.WriteString("status:\n")
		for _, kv := range [][2]string{{"active_run", st.ActiveRun}, {"current_step", st.CurrentStep}, {"takeover", st.Takeover}, {"stop_reason", st.StopReason}, {"last_task", st.LastTask}} {
			if v := strings.TrimSpace(kv[1]); v != "" {
				fmt.Fprintf(&b, "  %s: %s\n", kv[0], clipRunes(v, 200))
			}
		}
		if st.Queued > 0 {
			fmt.Fprintf(&b, "  queued: %d\n", st.Queued)
		}
	}
	if len(req.Recent) > 0 {
		b.WriteString("recent chat:\n")
		start := 0
		if len(req.Recent) > 6 {
			start = len(req.Recent) - 6
		}
		for _, line := range req.Recent[start:] {
			fmt.Fprintf(&b, "  %s\n", clipRunes(strings.TrimSpace(line), 160))
		}
	}
	return b.String()
}

// desktopBotAckLine cleans one model answer, or "" when it is not a line
// worth showing: empty, JSON, far too long, or a parrot of the message.
func desktopBotAckLine(raw string, req DesktopBotAckRequest) string {
	line := strings.TrimSpace(desktopBotWithoutThink(raw))
	line = strings.Trim(line, "\"'“”「」` \n")
	if i := strings.Index(line, "\n"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	if line == "" || strings.HasPrefix(line, "{") || strings.HasPrefix(line, "[") || utf8.RuneCountInString(line) > 160 {
		return ""
	}
	if desktopBotFirstReplyKind(req.Kind) && desktopBotRunningLineAsksForInput(line) {
		return ""
	}
	words := desktopBotWordsBeforeMaterials(req.Message)
	if desktopBotSameWords(line, words) || desktopBotSameWords(line, req.Message) {
		return ""
	}
	line = desktopBotCollapseRepeats(line)
	if desktopBotAckMeta(line, req) {
		return ""
	}
	// A line about the machinery is not a line for the person.
	if desktopBotMachinery(line) {
		return ""
	}
	// A line that quotes the person's own question back is a line about the
	// question, not about the work.
	if desktopBotEchoesQuestion(line, req) {
		return ""
	}
	// A line the bot already said in this conversation is not news.
	for _, said := range req.Recent {
		said = strings.TrimSpace(said)
		said = strings.TrimPrefix(strings.TrimPrefix(said, "我: "), "我：")
		if said != "" && desktopBotSameWords(line, said) {
			return ""
		}
	}
	return line
}

// desktopBotCollapseRepeats keeps the first copy of each sentence, so a model
// that wrote the same sentence twice is shown saying it once.
func desktopBotCollapseRepeats(line string) string {
	var parts []string
	var cur strings.Builder
	for _, r := range line {
		cur.WriteRune(r)
		switch r {
		case '。', '！', '？', '!', '?', '.', '；':
			parts = append(parts, cur.String())
			cur.Reset()
		}
	}
	if rest := cur.String(); strings.TrimSpace(rest) != "" {
		parts = append(parts, rest)
	}
	seen := map[string]bool{}
	var out strings.Builder
	for _, part := range parts {
		key := strings.TrimSpace(part)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out.WriteString(part)
	}
	return strings.TrimSpace(out.String())
}

// desktopBotAckMetaWords are pieces of the brief itself. A line holding one
// is the model narrating its instructions ("They asked to stop... Say
// plainly"), not the sentence for the person.
var desktopBotAckMetaWords = []string{
	"say plainly", "say so", "they asked", "the user", "the person", "user asked", "person asked",
	"reply with", "work card", "persona", "kind:", "active_run", "current_step", "stop_reason", "recent chat", "in chinese", "in english", "write in",
	"the line", "one line", "nothing was running", "nothing is running", "language:",
}

func desktopBotAckChinese(lang string) bool {
	lang = strings.ToLower(strings.TrimSpace(lang))
	return strings.HasPrefix(lang, "zh") || strings.Contains(lang, "chinese") || strings.Contains(lang, "中文") || strings.Contains(lang, "hans") || strings.Contains(lang, "hant")
}

// desktopBotAckMeta reports a line that is not for the person: it echoes the
// brief or a kind name, or it is in the wrong language.
func desktopBotAckMeta(line string, req DesktopBotAckRequest) bool {
	lower := strings.ToLower(line)
	for _, word := range desktopBotAckMetaWords {
		if strings.Contains(lower, word) {
			return true
		}
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != "" && (strings.HasPrefix(lower, kind+"\"") || strings.HasPrefix(lower, kind+":") || strings.HasPrefix(lower, kind+" -") || lower == kind) {
		return true
	}
	if in := strings.TrimSpace(req.Instruction); in != "" && desktopBotSameWords(line, in) {
		return true
	}
	// An error or interruption notice is rewritten, never the raw cause.
	if req.Status != nil && (kind == "error" || kind == "interrupted" || kind == "status_notice") {
		if raw := strings.TrimSpace(req.Status.StopReason); raw != "" && desktopBotSameWords(line, raw) {
			return true
		}
	}
	chinese := desktopBotAckChinese(req.Lang)
	if !chinese && strings.TrimSpace(req.Lang) == "" {
		chinese = desktopBotHasHan(req.Message)
	}
	if chinese {
		// A literal such as /goal resume may stay in English; the
		// sentence around it may not.
		if !desktopBotHasHan(line) {
			return true
		}
	}
	return false
}

// desktopBotMachineryWords are the pieces of a line that talks about the
// machinery instead of the work: the person's own words treated as a prompt,
// a test or an experiment, and a promise to run it once to see what happens.
//
// The screenshot of 2026-12-08 is the reason. A bot whose reading had failed
// fell back to "run their exact words", and the model wrote it out literally:
// 「开始按你原话做，先把这条"可以了吗？"作为提示词跑一遍看看效果。」 The
// person asked a question; the line answered about the pipeline. A line that
// names the machinery is not the bot talking to its owner, so it is refused
// here and the next attempt (or the neutral line) is used instead.
//
// The list is deliberately narrow: only the words that name the machinery.
// 「我先跑一遍看看效果」 is about the work, not about the pipeline, and a
// guard that refuses it would throw away a line the person can use.
var desktopBotMachineryWords = []string{
	// The person's own words treated as a prompt to run.
	"提示词",
	// The person's own words treated as something to copy.
	"按原话", "按你原话", "按你的原话", "照原话", "照你原话", "照你的原话",
	// The work treated as a test or an experiment.
	"作为测试", "当成测试", "当作测试", "作为实验", "当成实验", "当作实验",
	// The English shape of the same.
	"as a prompt", "as a test", "as an experiment", "run it once", "see what happens",
}

// desktopBotMachinery reports a line that talks about the machinery rather
// than about the work the person asked for.
func desktopBotMachinery(line string) bool {
	lower := strings.ToLower(line)
	for _, word := range desktopBotMachineryWords {
		if strings.Contains(lower, strings.ToLower(word)) {
			return true
		}
	}
	return false
}

// desktopBotEchoesQuestion reports a line that quotes the person's own
// question back instead of answering it.
//
// The line from the screenshot of 2026-12-08 put the person's 「可以了吗？」
// in quotes and then talked about it. A reply that quotes the question it
// was asked is a line about the question, not about the work, so it never
// reaches the person. Only a quoted question counts: quoting a word ("三个")
// to confirm an order is a normal reply.
func desktopBotEchoesQuestion(line string, req DesktopBotAckRequest) bool {
	message := desktopBotLettersOnly(req.Message)
	if message == "" {
		return false
	}
	for _, span := range desktopBotQuotedSpans(line) {
		span = strings.TrimSpace(span)
		if !strings.HasSuffix(span, "？") && !strings.HasSuffix(span, "?") {
			continue
		}
		quoted := desktopBotLettersOnly(span)
		if quoted == "" || !strings.Contains(message, quoted) {
			continue
		}
		return true
	}
	return false
}

// desktopBotQuotedSpans returns the pieces of a line that sit inside quotes.
func desktopBotQuotedSpans(line string) []string {
	pairs := [][2]string{{"「", "」"}, {"『", "』"}, {"“", "”"}, {"\"", "\""}, {"'", "'"}}
	var spans []string
	for _, pair := range pairs {
		rest := line
		for {
			i := strings.Index(rest, pair[0])
			if i < 0 {
				break
			}
			rest = rest[i+len(pair[0]):]
			j := strings.Index(rest, pair[1])
			if j < 0 {
				break
			}
			spans = append(spans, rest[:j])
			rest = rest[j+len(pair[1]):]
		}
	}
	return spans
}

// desktopBotLettersOnly keeps the letters and numbers of a text, lowercased,
// so two ways of writing the same words compare equal.
func desktopBotLettersOnly(text string) string {
	var out []rune
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			out = append(out, unicode.ToLower(r))
		}
	}
	return string(out)
}

func desktopBotHasHan(text string) bool {
	for _, r := range text {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

// desktopBotAckStyleNote settles the one clash between this line and the
// shared voice part: the voice part says not to restate the request or narrate
// a plan, but this first line is exactly a restatement in the bot's own words
// plus the first step (Daniel 11-12, rule 1).
const desktopBotAckStyleNote = "\nFor this one line only: saying the request back in your own words and naming the first step is the point; the rules against restating and narrating a plan are for your later messages."

// desktopBotStyleParts appends the shared voice, quiet and honesty parts to
// the bot's chat-line prompt ("" when MACLAW_STYLE_LAYER=off).
func desktopBotStyleParts() string {
	if t := promptparts.Render(nil, promptparts.Voice, promptparts.Quiet, promptparts.Honesty); t != "" {
		return "\n" + t
	}
	return ""
}
