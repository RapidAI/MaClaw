package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// desktopIntakeBudget bounds the srv decision. The ack is part of that
// answer. On timeout or error the message is a new task. The LLM behind
// srv's /bot-intake is thinking-by-default (effort low after the chain
// coerces it), so even a fast decision costs several seconds on this prompt
// size; this wait stays generous because a slow ack is better than dropping
// the first sentence every time. The mobile and desktop clients already
// allow a long POST (the mobile caps at 60s), so the extra wait is invisible
// to them.
//
// The window has to cover srv's two passes: its own intake budget and the
// late one it makes when the first did not come back. A late answer that
// arrives after this deadline is a decision nobody reads, so the wait is
// wider than the sum of both passes.
var desktopIntakeBudget = 15 * time.Second

// desktopStoppedAck and desktopPausedAck answer a stop or a pause that
// found nothing running. The model's own ack is used when it wrote one;
// these lines only fill a silence, because a person who stopped something
// and got no answer cannot tell whether it stopped.
//
// They say that nothing is running rather than claiming a stop that did not
// happen: the person asked for work to end, and the honest answer is that
// there was none.
const (
	desktopStoppedAck = "当前没有正在进行的任务，这条已经停下。"
	desktopPausedAck  = "当前没有正在进行的任务，这条已经暂停。"
)

// DesktopSchedule is a timer MaClawSrv decided and armed on its own clock
// during bot-intake. Hub returns it so the GUI can show the ack. Hub does
// not keep a second clock, and the GUI must not start the turn.
type DesktopSchedule struct {
	Name            string `json:"name,omitempty"`
	Mode            string `json:"mode,omitempty"`
	IntervalMinutes int    `json:"interval_minutes,omitempty"`
	Hour            *int   `json:"hour,omitempty"`
	Minute          *int   `json:"minute,omitempty"`
	DayOfWeek       *int   `json:"day_of_week,omitempty"`
}

type desktopIntake struct {
	Kind         string           `json:"kind"`
	RunID        string           `json:"run_id"`
	CommitmentID string           `json:"commitment_id"`
	Instruction  string           `json:"instruction"`
	Ack          string           `json:"ack"`
	Pace         string           `json:"pace"`
	Told         string           `json:"told"`
	Persona      string           `json:"persona"`
	Schedule     *DesktopSchedule `json:"schedule"`
	Reason       string           `json:"reason"`
	Phase        string           `json:"phase"`
}

type desktopRunBrief struct {
	RunID    string
	Task     string
	Status   string
	Progress string
}

// desktopResumeWindow is how long a cancelled, failed, or interrupted run
// stays available for "继续".
const desktopResumeWindow = 30 * time.Minute

type desktopSteerRequest struct {
	TenantID        string
	UserID          string
	DesktopUser     string
	BotID           string
	InstanceID      string
	Content         string
	Phase           string
	ClientMessageID string
	ContinueSession string
	Action          string
	Button          bool
	Admit           bool
	NoDesktop       bool
	NodeID          string
	Rec             *record
	TokenRec        *record
	Token           *string
	HaveToken       bool
}

// steerDesktopMessage applies the server decision. handled means the caller
// returns admission and does not start a run. Otherwise content is what the
// run should be given (the model's order, or the person's words). A tunnel
// drop while asking for that decision is returned so the message can queue.
func (s *Service) steerDesktopMessage(ctx context.Context, in desktopSteerRequest) (string, BotAdmission, bool, error) {
	content := strings.TrimSpace(in.Content)
	if s == nil || content == "" || desktopReplay(ctx) || hubStartedTurn(in.ClientMessageID) {
		return content, BotAdmission{}, false, nil
	}
	defer s.rememberDesktopTalk(in.TenantID, in.UserID, in.BotID, content)
	explicitNew := desktopCanonicalContinue(in.BotID, in.ContinueSession) == strings.TrimSpace(in.BotID)
	actionReturn := strings.EqualFold(strings.TrimSpace(in.Action), "return")
	continuation, _ := desktopContinuation(ctx, in.Action, content)
	running := s.desktopLiveRunBriefs(in.TenantID, in.UserID, in.BotID)
	decision := desktopIntake{Kind: "new", Instruction: content, Pace: "direct", Reason: "explicit"}
	if !explicitNew && !actionReturn {
		var intakeErr error
		decision, intakeErr = s.fetchDesktopIntake(ctx, in, running)
		if nodeLinkOffline(intakeErr) {
			admission, offlineErr, parked := s.nodeOfflineAdmission(ctx, in.Admit, in.TenantID, in.UserID, in.BotID, in.NodeID, in.ClientMessageID, content, in.Phase, in.ContinueSession, continuation, intakeErr)
			if parked {
				return content, admission, true, nil
			}
			if offlineErr != nil {
				return content, BotAdmission{}, false, offlineErr
			}
		}
	}
	if supplementOff() && (decision.Kind == "supplement" || decision.Kind == "change") {
		decision.Kind = "new"
		if strings.TrimSpace(decision.Instruction) == "" {
			decision.Instruction = content
		}
		decision.RunID = ""
	}
	if decision.RunID != "" && decision.CommitmentID == "" && !briefHas(running, decision.RunID) {
		switch decision.Kind {
		case "stop", "pause":
			// The named work is already gone. A stop that finds nothing to
			// stop is answered, not restarted: handing the person's own
			// words to the bot as a work order would start the very thing
			// they asked to end.
			decision.RunID = ""
		default:
			decision.Kind = "new"
			decision.RunID = ""
			if strings.TrimSpace(decision.Instruction) == "" {
				decision.Instruction = content
			}
		}
	}
	if decision.Kind == "new" && strings.TrimSpace(decision.Phase) != "plan" && !in.Button && !actionReturn {
		decision.Kind = "discuss"
		decision.Pace = "discuss"
		if decision.Plan == nil && strings.TrimSpace(decision.Instruction) != "" {
			goal := strings.TrimSpace(decision.Instruction)
			decision.Plan = &DesktopPlan{Goal: goal}
		}
		decision.Instruction = ""
		decision.Phase = ""
	}
	if in.Button && !desktopIntakeFailed(decision.Reason) && (decision.Kind == "discuss" || decision.Kind == "plan_amend") {
		decision.Kind = "new"
		decision.Phase = "execute"
		if strings.TrimSpace(decision.Instruction) == "" {
			decision.Instruction = content
		}
	}
	// A caller that already named plan or execute is the existing run
	// control. A classifier failure there still carries those words.
	// A message with no phase stays a discussion: failure must not start work.
	if desktopIntakeFailed(decision.Reason) && strings.TrimSpace(in.Phase) != "" {
		decision.Kind = "new"
		decision.Phase = "execute"
		decision.Pace = "direct"
		if strings.TrimSpace(decision.Instruction) == "" {
			decision.Instruction = content
		}
	}
	if strings.TrimSpace(decision.Phase) != "plan" && decision.Kind == "new" {
		decision.Phase = "execute"
	}
	base := BotAdmission{
		Kind:            decision.Kind,
		Ack:             decision.Ack,
		Phase:           decision.Phase,
		RunID:           decision.RunID,
		CommitmentID:    decision.CommitmentID,
		ClientMessageID: in.ClientMessageID,
		Instruction:     strings.TrimSpace(decision.Instruction),
		Schedule:        decision.Schedule,
	}
	if in.Admit && !actionReturn && decision.Kind == "new" && s.personHasBotKeyboard(in.TenantID, in.UserID, in.BotID) {
		order := firstNonEmptyString(strings.TrimSpace(decision.Instruction), content)
		phase := strings.TrimSpace(decision.Phase)
		if phase == "" {
			phase = in.Phase
		}
		// A held message must say so. Answering with the task ack here reads
		// as "I started" while nothing runs — the person cannot tell the
		// desktop is still theirs to finish, or what unblocks this message.
		heldAck := desktopHeldAck
		if strings.TrimSpace(decision.Ack) != "" {
			heldAck = desktopHeldAck + "\n" + strings.TrimSpace(decision.Ack)
		}
		pos, err := s.enqueueDesktopMessage(in.TenantID, in.UserID, in.BotID, desktopQueueItem{
			ClientMessageID: in.ClientMessageID,
			Content:         content,
			Phase:           phase,
			ContinueSession: in.ContinueSession,
			Kind:            "new",
			CommitmentID:    decision.CommitmentID,
			Instruction:     order,
			Ack:             heldAck,
			Held:            true,
			Secrets:         desktopSecretBag(ctx),
			Continuation:    continuation,
		})
		if err == nil {
			base.Accepted = true
			base.Queued = true
			base.Held = true
			base.Position = pos
			base.Kind = "new"
			base.Ack = heldAck
			return content, base, true, nil
		}
	}
	switch decision.Kind {
	case "supplement", "change":
		text := firstNonEmptyString(decision.Instruction, content)
		if decision.RunID != "" {
			if _, err := s.SupplementDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID, text); err == nil {
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told)
				return content, base, true, nil
			}
			if decision.CommitmentID != "" {
				// The requirement was already appended durably at intake. A race with
				// the live run ending must not turn the user's supplement into a new task.
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told)
				return content, base, true, nil
			}
		} else if decision.CommitmentID != "" {
			answered, err := s.answerWaitingDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID, content, in.ClientMessageID)
			if err != nil {
				return content, base, true, err
			}
			if answered {
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told)
				return content, base, true, nil
			}
			if !answered {
				// Intake already appended the supplement to the commitment spec. A
				// timer/external wait has no live run queue to receive the same words.
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told)
				return content, base, true, nil
			}
		}
	case "stop":
		if decision.CommitmentID != "" {
			if err := s.CancelDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID); err != nil {
				return content, base, true, err
			}
			s.releaseStoppedDesktop(ctx, in)
			base.Settled = true
			base.Reply.Text = decision.Ack
			return content, base, true, nil
		}
		if decision.RunID != "" {
			err := s.CancelDesktopRunWithReason(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID, DesktopRunStopReason)
			if err == nil {
				s.releaseStoppedDesktop(ctx, in)
				base.Settled = true
				base.Reply.Text = decision.Ack
				return content, base, true, nil
			}
			if !errors.Is(err, ErrNotFound) {
				// The cancel itself failed. Say so: a stop that quietly
				// did nothing leaves the person believing it stopped.
				return content, base, true, err
			}
			// The run is gone. Nothing is running that this could stop.
		}
		// Nothing is running that this could stop. The person asked for
		// work to end; starting their words as a task would do the exact
		// opposite of what they asked for.
		base.Settled = true
		base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told)
		if strings.TrimSpace(base.Reply.Text) == "" {
			base.Reply.Text = desktopStoppedAck
		}
		base.RunID = ""
		return content, base, true, nil
	case "pause":
		if decision.CommitmentID != "" {
			if err := s.PauseDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID); err != nil {
				return content, base, true, err
			}
			base.Settled = true
			base.Reply.Text = decision.Ack
			return content, base, true, nil
		}
		_, err := s.PauseDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID, "", 0)
		if err == nil || err == ErrPauseUnsupported {
			settleDesktopWords(&base, decision.Ack)
			return content, base, true, nil
		}
		// There is no run to pause. A pause is not a work order: the
		// person's words must not start something new here.
		base.Settled = true
		base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told)
		if strings.TrimSpace(base.Reply.Text) == "" {
			base.Reply.Text = desktopPausedAck
		}
		base.RunID = ""
		return content, base, true, nil
	case "continue":
		if decision.CommitmentID != "" {
			projection, err := s.desktopCommitmentProjection(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID)
			if err != nil {
				return content, base, true, err
			}
			if projection.Status == "waiting" && (projection.WaitReason == "user_input" || projection.WaitReason == "manual_review") {
				if err := s.AnswerDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID, content, in.ClientMessageID); err != nil {
					return content, base, true, err
				}
				base.Settled = true
				base.Reply.Text = decision.Ack
				return content, base, true, nil
			}
			if projection.Status == "waiting" && projection.WaitReason == "user_pause" {
				if err := s.ResumeDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID); err != nil {
					return content, base, true, err
				}
			}
			// A timer/external/resource wait is already continuing under its durable
			// wakeup. "继续" is then an acknowledgement, not a reason to start a new
			// task or to fire a second execution beside that wait.
			base.Settled = true
			base.Reply.Text = decision.Ack
			return content, base, true, nil
		} else if decision.RunID != "" {
			_, _ = s.ResumeDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID)
			settleDesktopWords(&base, decision.Ack)
			return content, base, true, nil
		}
	case "discuss", "plan_amend":
		view, err := s.recordDesktopDiscussion(ctx, in, session, content, firstNonEmptyString(decision.Ack, decision.Told), decision.Persona, decision.Plan)
		if err != nil {
			// A discussion that cannot be written still must not start a run.
			base.Settled = true
			base.Kind = decision.Kind
			base.RunID = ""
			base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told)
			return content, base, true, nil
		}
		base.Settled = true
		base.Kind = decision.Kind
		base.Ack = decision.Ack
		base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told)
		base.RunID = ""
		base.Session = session
		base.Discuss = &view
		return content, base, true, nil
	case "reply", "ask":
		if decision.CommitmentID != "" {
			// The message may be the answer to the question the bot asked
			// inside that commitment. A reply is the obvious case; an ask
			// naming the same commitment is the same situation, because the
			// person wrote while the commitment was waiting for them.
			// Recording those words is what lets the commitment resume
			// instead of waiting forever for an answer that already arrived.
			answered, answerErr := s.answerWaitingDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID, content, in.ClientMessageID)
			if answerErr != nil {
				return content, base, true, answerErr
			}
			if answered {
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told)
				base.RunID = ""
				return content, base, true, nil
			}
		}
		text := firstNonEmptyString(decision.Told, decision.Ack)
		if text != "" {
			settleDesktopWords(&base, text)
			base.RunID = ""
			return content, base, true, nil
		}
		if decision.Kind == "reply" {
			// A reply that carries no line is still a reply. Falling through
			// here would hand the person a work order for a message that
			// asked for none.
			base.Settled = true
			base.Reply.Text = desktopbot.SmallTalkReply("")
			base.RunID = ""
			return content, base, true, nil
		}
	case "status":
		text, _, err := s.DesktopTaskQuery(ctx, in.TenantID, in.UserID, in.BotID, firstNonEmptyString(decision.Instruction, content), "")
		if err == nil && strings.TrimSpace(text) != "" {
			settleDesktopWords(&base, text)
			base.RunID = ""
			return content, base, true, nil
		}
	case "schedule":
		if decision.Schedule != nil {
			settleDesktopWords(&base, firstNonEmptyString(decision.Ack, decision.Told))
			base.RunID = ""
			return content, base, true, nil
		}
	}
	next := strings.TrimSpace(decision.Instruction)
	if next == "" {
		next = content
	}
	next = agentservice.FoldEarlierIntoInstruction(next, earlier)
	if content != "" && !strings.Contains(next, content) {
		next += "\n原话：" + content
	}
	base.Kind = "new"
	base.RunID = ""
	return next, base, false, nil
}

// answerWaitingDesktopCommitment records the person's words as the answer when
// the target commitment is explicitly waiting for user input. It returns
// handled=false for timer/external waits so those commitments keep their own
// wakeup responsibility.
func (s *Service) answerWaitingDesktopCommitment(ctx context.Context, tenantID, userID, botID, commitmentID, answer, messageID string) (bool, error) {
	projection, err := s.desktopCommitmentProjection(ctx, tenantID, userID, botID, commitmentID)
	if err != nil {
		return false, err
	}
	if projection.Status != "waiting" || (projection.WaitReason != "user_input" && projection.WaitReason != "manual_review") {
		return false, nil
	}
	if err := s.AnswerDesktopCommitment(ctx, tenantID, userID, botID, commitmentID, answer, messageID); err != nil {
		return true, err
	}
	return true, nil
}

func supplementOff() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SUPPLEMENT")), "off")
}

// releaseStoppedDesktop gives the display back to the person after they
// stopped the work on it.
//
// A takeover that is left open expires on its own idle timer, and the
// supervisor then resumes the bot on that display: the task the person just
// stopped would be picked up again, and the chat would say the bot is going
// on while nobody asked for it. Ending the takeover takes that path away.
func (s *Service) releaseStoppedDesktop(ctx context.Context, in desktopSteerRequest) {
	if s == nil {
		return
	}
	botID := strings.TrimSpace(in.BotID)
	if botID == "" {
		return
	}
	if bot, ok := s.findOwnedBot(ctx, in.TenantID, strings.TrimSpace(in.UserID), botID); ok {
		if err := s.endDesktopTakeover(ctx, in.TenantID, in.DesktopUser, bot); err != nil {
			log.Printf("[bot-desktop] stop: end takeover for %s: %v", botID, err)
		}
	}
	s.releaseDesktopKeyboard(in.TenantID, in.DesktopUser, botID)
}

func briefHas(running []desktopRunBrief, runID string) bool {
	for _, r := range running {
		if r.RunID == runID {
			return true
		}
	}
	return false
}

func (s *Service) botHasLiveRun(tenantID, userID, botID string) bool {
	return len(s.desktopLiveRunBriefs(tenantID, userID, botID)) > 0
}

func (s *Service) desktopLiveRunBriefs(tenantID, userID, botID string) []desktopRunBrief {
	if s == nil {
		return nil
	}
	prefix := desktopAdmitKey(tenantID, userID, botID, "")
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []desktopRunBrief
	for key, state := range s.desktopAdmits {
		if state == nil || !strings.HasPrefix(key, prefix) {
			continue
		}
		state.mu.Lock()
		done := state.done
		runID := strings.TrimSpace(state.runID)
		task := state.task
		state.mu.Unlock()
		if done || runID == "" {
			continue
		}
		status := "running"
		if s.runPauseStatus(tenantID, userID, botID, runID) == "paused" {
			status = "paused"
		}
		out = append(out, desktopRunBrief{RunID: runID, Task: task, Status: status})
	}
	return out
}

// desktopFallbackIntake is the decision Hub makes when the server's decision never arrived.
//
// A greeting is still a greeting. Handing the person a work order for their
// own hello is the one thing this must not do: on 2026-12-11 the bot on
// hub3 answered "你不好" with "收到「你不好」，这就开始做。" and opened a
// desktop run for it, because the decision had timed out twice. Everything
// else keeps the old shape — the person's own words start their own task.
func desktopFallbackIntake(content, reason string) desktopIntake {
	if st, ok := desktopbot.DetectSmallTalk(content); ok {
		reply := desktopbot.SmallTalkReply(st.Category)
		return desktopIntake{Kind: "reply", Ack: reply, Told: reply, Pace: "reply", Phase: "execute", Reason: "small talk"}
	}
	return desktopIntake{Kind: "new", Instruction: strings.TrimSpace(content), Pace: "direct", Phase: "execute", Reason: reason}
}

func (s *Service) fetchDesktopIntake(ctx context.Context, in desktopSteerRequest, running []desktopRunBrief) (desktopIntake, error) {
	if s == nil || strings.TrimSpace(in.InstanceID) == "" {
		return desktopFallbackIntake(in.Content, "fallback"), nil
	}
	rec := in.TokenRec
	token := in.Token
	if !in.HaveToken || rec == nil || token == nil || strings.TrimSpace(*token) == "" {
		fresh, tk, err := s.tokenForBot(ctx, in.TenantID, in.UserID, in.BotID)
		if err != nil {
			if nodeLinkOffline(err) {
				return desktopFallbackIntake(in.Content, "fallback"), err
			}
			return desktopFallbackIntake(in.Content, "no token"), nil
		}
		rec = &fresh
		token = &tk
	}
	budget := desktopIntakeBudget
	if s.messageTimeout > 0 && s.messageTimeout/4 < budget {
		budget = s.messageTimeout / 4
	}
	rctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	body := map[string]any{
		"bot_id":  in.BotID,
		"content": in.Content,
		"phase":   in.Phase,
	}
	if in.NoDesktop {
		body["no_desktop"] = true
	}
	if len(running) > 0 {
		rows := make([]map[string]string, 0, len(running))
		for _, r := range running {
			row := map[string]string{"run_id": r.RunID, "task": r.Task}
			if r.Status != "" {
				row["status"] = r.Status
			}
			if r.Progress != "" {
				row["progress"] = r.Progress
			}
			rows = append(rows, row)
		}
		body["running"] = rows
	}
	if earlier := s.earlierDesktopLines(ctx, in.TenantID, in.UserID, in.BotID, in.Content); len(earlier) > 0 {
		body["earlier"] = earlier
	}
	var out desktopIntake
	path := "/api/v1/instances/" + url.PathEscape(in.InstanceID) + "/bot-intake"
	step := time.Now()
	err := s.authAsOwner(rctx, in.TenantID, in.UserID, rec, token, http.MethodPost, path, body, &out)
	if err != nil || strings.TrimSpace(out.Kind) == "" {
		if nodeLinkOffline(err) {
			return desktopFallbackIntake(in.Content, "fallback"), err
		}
		reason := "fallback"
		if rctx.Err() != nil {
			reason = "timeout"
		}
		// The fallback decides the first sentence the person reads. Logging
		// why the decision never arrived — timeout, transport error, or an
		// empty answer — is what separates a slow model from a dead one;
		// without this line both look like the canned ack in the chat.
		traceBot(in.BotID, "intake_fell_back", err,
			"reason", reason,
			"timeout", traceYes(rctx.Err() != nil),
			"dur_ms", traceMS(time.Since(step)),
		)
		return desktopFallbackIntake(in.Content, reason), nil
	}
	out.Kind = strings.ToLower(strings.TrimSpace(out.Kind))
	out.RunID = strings.TrimSpace(out.RunID)
	out.CommitmentID = strings.TrimSpace(out.CommitmentID)
	if strings.TrimSpace(out.Phase) != "plan" {
		out.Phase = "execute"
	}
	traceBot(in.BotID, "intake_decided", nil,
		"kind", out.Kind,
		"ack", traceYes(strings.TrimSpace(out.Ack) != ""),
		"dur_ms", traceMS(time.Since(step)),
	)
	return out, nil
}

// earlierDesktopLines is the recent chat Intake should see with the new
// message. The line that is the new message itself is left out. Only the
// last few lines are sent.
func (s *Service) earlierDesktopLines(ctx context.Context, tenantID, userID, botID, current string) []string {
	if s == nil {
		return nil
	}
	page, err := s.ReadConversation(ctx, tenantID, userID, botID, 0, convPageMax, 0)
	if err != nil || len(page.Entries) == 0 {
		return nil
	}
	current = strings.TrimSpace(current)
	entries := append([]ConversationEntry(nil), page.Entries...)
	sort.SliceStable(entries, func(i, j int) bool {
		return convDisplaySeq(entries[i]) < convDisplaySeq(entries[j])
	})
	var lines []string
	for _, entry := range entries {
		if entry.Kind != convKindMessage || len(entry.Data) == 0 {
			continue
		}
		var msg struct {
			Role    string `json:"role"`
			Content string `json:"content"`
			Deleted bool   `json:"deleted"`
		}
		if json.Unmarshal(entry.Data, &msg) != nil || msg.Deleted {
			continue
		}
		content := strings.TrimSpace(msg.Content)
		if content == "" || content == current {
			continue
		}
		who := "助手"
		if msg.Role == "user" {
			who = "用户"
		}
		rs := []rune(content)
		if len(rs) > 200 {
			content = string(rs[:200])
		}
		lines = append(lines, who+": "+content)
	}
	if len(lines) > 8 {
		lines = lines[len(lines)-8:]
	}
	return lines
}
