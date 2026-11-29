package agentservice

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Server-side routing of a new message to one of a bot's conversations.
// Clients only display the decision and forward explicit picks; the
// decision itself is made here (content) and in Hub (explicit hints and the
// sticky windows Hub keeps for the conversation that just finished or
// asked).

// BotRouteInput is one message to route.
type BotRouteInput struct {
	BotID   string `json:"bot_id"`
	Content string `json:"content"`
	// StickySession is the conversation Hub's sticky window holds, if any.
	// It wins over content; this call then only names it.
	StickySession string `json:"sticky_session,omitempty"`
	// NoDesktop marks a bot created with desktop_mode=none, so the routing
	// prompt does not describe a desktop assistant the bot is not.
	NoDesktop bool `json:"no_desktop,omitempty"`
}

// BotRouteCandidate is one recent task the router may mean. It carries only
// short display/task text; never results, attachments, secrets, or page data.
type BotRouteCandidate struct {
	Session string `json:"session"`
	Title   string `json:"title,omitempty"`
	Goal    string `json:"goal,omitempty"`
}

// BotRoute is the decision. Session "" or the bot id means main.
type BotRoute struct {
	Session    string              `json:"session"`
	Title      string              `json:"title,omitempty"`
	Via        string              `json:"via"` // sticky, content, main, clarify
	Confidence float64             `json:"confidence,omitempty"`
	Reason     string              `json:"reason,omitempty"`
	Ambiguous  bool                `json:"ambiguous,omitempty"`
	Candidates []BotRouteCandidate `json:"candidates,omitempty"`
}

// BotRouteClassifier answers the routing prompt with the model's raw text.
type BotRouteClassifier func(ctx context.Context, system, user string) (string, error)

const (
	botRouteMinConfidence = 0.75
	botRouteMaxCandidates = 5
	botRouteCandidateAge  = 24 * time.Hour
)

// BotRouteBudget bounds the classification; on timeout the message goes to
// main.
var BotRouteBudget = 1500 * time.Millisecond

const botRouteSystem = `You route a user's new message for a desktop AI assistant. The assistant recently worked on the numbered tasks below. Decide whether the new message continues one of them (asks to change, extend, fix, redo, send or otherwise act on that task's work or result) or is a new, independent matter.
Choose a task only when the message clearly refers to that task's subject or result. Greetings, general questions and clearly new jobs are "new". If two or more tasks could fit, or a bare continuation such as "continue" does not identify one task, answer "ambiguous" and list the plausible task numbers. Never guess when the referent is ambiguous.
Return JSON only: {"status":"continue|new|ambiguous","task": <task number, or 0 for new/ambiguous>, "confidence": <0..1>, "candidates": [<plausible task numbers for ambiguous>], "reason": "<short>"}`

// botRouteNoDesktopClause names the real surface where the shared prompt
// says "a desktop AI assistant".
const botRouteNoDesktopClause = "\n\nThis assistant has no computer and no desktop. Wherever this prompt says \"a desktop AI assistant\", it means a chat assistant that answers, searches, fetches pages, uses ssh, knowledge, mailbox, and timers."

func botRouteSystemFor(noDesktop bool) string {
	if !noDesktop {
		return botRouteSystem
	}
	return botRouteSystem + botRouteNoDesktopClause
}

// RouteBotMessage decides which of the bot's conversations a message with
// no explicit hint belongs to.
func (s *Service) RouteBotMessage(ctx context.Context, p Principal, instanceID string, in BotRouteInput, classify BotRouteClassifier) (BotRoute, error) {
	bot := strings.TrimSpace(in.BotID)
	main := BotRoute{Session: bot, Via: "main"}
	inst, err := s.store.GetInstance(p.TenantID, p.UserID, instanceID)
	if err != nil {
		return BotRoute{}, err
	}
	noDesktop := in.NoDesktop ||
		strings.TrimSpace(inst.Metadata["hub_bot_desktop"]) == desktop.BotDesktopModeNone
	if bot == "" || botOfClientSessionKey(bot) != bot {
		return BotRoute{}, ErrBotThreadsBadBot
	}
	now := s.now()
	if sticky := strings.TrimSpace(in.StickySession); sticky != "" && botOfClientSessionKey(sticky) == bot {
		route := BotRoute{Session: sticky, Via: "sticky"}
		for _, t := range s.botThreads(p, instanceID, bot, BotThreadQuery{}, now) {
			if t.Session == sticky {
				route.Title = t.Title
				break
			}
		}
		return route, nil
	}
	content := strings.TrimSpace(in.Content)
	candidates := s.botThreads(p, instanceID, bot, BotThreadQuery{MaxAge: botRouteCandidateAge, Limit: botRouteMaxCandidates, ExcludeRunning: true, ThreadsOnly: true}, now)
	if content == "" || len(candidates) == 0 || classify == nil {
		return main, nil
	}
	var b strings.Builder
	for i, c := range candidates {
		fmt.Fprintf(&b, "%d. title: %s\n", i+1, oneLineRunes(c.Title, 120))
		if c.Goal != "" {
			fmt.Fprintf(&b, "   latest request: %s\n", oneLineRunes(c.Goal, 200))
		}
		if c.Result != "" {
			fmt.Fprintf(&b, "   result: %s\n", oneLineRunes(c.Result, 240))
		}
	}
	user := fmt.Sprintf("recent tasks:\n%s\nnew message:\n%s", b.String(), oneLineRunes(content, 500))
	cctx, cancel := context.WithTimeout(ctx, BotRouteBudget)
	defer cancel()
	type answer struct {
		raw string
		err error
	}
	done := make(chan answer, 1)
	go func() {
		raw, err := classify(cctx, botRouteSystemFor(noDesktop), user)
		done <- answer{raw, err}
	}()
	var got answer
	select {
	case got = <-done:
	case <-cctx.Done():
		if botRouteBareContinuation(content) && len(candidates) > 1 {
			return clarifyBotRoute(main, candidates, nil, 0, "timeout"), nil
		}
		main.Reason = "timeout"
		return main, nil
	}
	if got.err != nil {
		if botRouteBareContinuation(content) && len(candidates) > 1 {
			return clarifyBotRoute(main, candidates, nil, 0, "classifier unavailable"), nil
		}
		main.Reason = "classifier unavailable"
		return main, nil
	}
	verdict, ok := parseBotRouteVerdict(got.raw)
	if ok && verdict.Status == "ambiguous" {
		return clarifyBotRoute(main, candidates, verdict.Candidates, verdict.Confidence, verdict.Reason), nil
	}
	if ok && verdict.Task >= 1 && verdict.Task <= len(candidates) && verdict.Confidence >= botRouteMinConfidence && verdict.Status != "new" {
		pick := candidates[verdict.Task-1]
		return BotRoute{Session: pick.Session, Title: pick.Title, Via: "content", Confidence: verdict.Confidence, Reason: verdict.Reason}, nil
	}
	// A bare "continue" is not a new independent task when several recent tasks
	// could be meant. If the classifier did not confidently select exactly one,
	// the only honest route is clarification in main.
	if botRouteBareContinuation(content) && len(candidates) > 1 {
		var indexes []int
		if ok {
			indexes = verdict.Candidates
		}
		return clarifyBotRoute(main, candidates, indexes, verdict.Confidence, verdict.Reason), nil
	}
	if ok {
		main.Confidence, main.Reason = verdict.Confidence, verdict.Reason
	} else {
		main.Reason = "unparseable classifier answer"
	}
	return main, nil
}

type botRouteVerdict struct {
	Task       int
	Confidence float64
	Reason     string
	Status     string
	Candidates []int
}

func parseBotRouteVerdict(raw string) (botRouteVerdict, bool) {
	start, end := strings.Index(raw, "{"), strings.LastIndex(raw, "}")
	if start < 0 || end <= start {
		return botRouteVerdict{}, false
	}
	var v struct {
		Task       *int     `json:"task"`
		Confidence *float64 `json:"confidence"`
		Reason     string   `json:"reason"`
		Status     string   `json:"status"`
		Candidates []int    `json:"candidates"`
	}
	if json.Unmarshal([]byte(raw[start:end+1]), &v) != nil || v.Task == nil || v.Confidence == nil {
		return botRouteVerdict{}, false
	}
	return botRouteVerdict{
		Task:       *v.Task,
		Confidence: *v.Confidence,
		Reason:     oneLineRunes(v.Reason, 120),
		Status:     strings.ToLower(strings.TrimSpace(v.Status)),
		Candidates: append([]int(nil), v.Candidates...),
	}, true
}

// clarifyBotRoute keeps the turn in main but carries the few tasks the bot may
// mean. Execution uses these to ask a concrete question instead of silently
// opening or continuing the wrong task.
func clarifyBotRoute(main BotRoute, threads []BotThread, indexes []int, confidence float64, reason string) BotRoute {
	main.Via = "clarify"
	main.Ambiguous = true
	main.Confidence = confidence
	main.Reason = oneLineRunes(reason, 120)
	main.Candidates = botRouteClarificationCandidates(threads, indexes)
	return main
}

func botRouteClarificationCandidates(threads []BotThread, indexes []int) []BotRouteCandidate {
	const maxClarificationCandidates = 3
	seen := map[int]bool{}
	var ordered []int
	for _, idx := range indexes {
		if idx >= 1 && idx <= len(threads) && !seen[idx] {
			seen[idx] = true
			ordered = append(ordered, idx)
		}
	}
	if len(ordered) == 0 {
		for idx := 1; idx <= len(threads) && len(ordered) < maxClarificationCandidates; idx++ {
			ordered = append(ordered, idx)
		}
	}
	if len(ordered) > maxClarificationCandidates {
		ordered = ordered[:maxClarificationCandidates]
	}
	out := make([]BotRouteCandidate, 0, len(ordered))
	for _, idx := range ordered {
		t := threads[idx-1]
		out = append(out, BotRouteCandidate{
			Session: strings.TrimSpace(t.Session),
			Title:   oneLineRunes(t.Title, 120),
			Goal:    oneLineRunes(t.Goal, 200),
		})
	}
	return out
}

// botRouteBareContinuation recognizes only object-less continuation speech.
// A phrase that names its object ("继续发布知乎") is not bare and stays on the
// normal classifier path.
func botRouteBareContinuation(content string) bool {
	s := strings.ToLower(strings.TrimSpace(content))
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\r', ',', '.', '!', '?', '~', '，', '。', '！', '？', '…', '、':
			return -1
		default:
			return r
		}
	}, s)
	switch s {
	case "继续", "请继续", "继续吧", "继续做", "继续完成", "继续往下做", "接着", "接着做", "接着做吧", "接着继续", "接着往下做", "continue", "goon", "goahead", "carryon", "keepgoing":
		return true
	default:
		return false
	}
}
