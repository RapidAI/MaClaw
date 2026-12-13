package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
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

// desktopIntakeReasonAnswer marks the decision for a message that answers
// a question one run asked. The srv sends it, and it is what tells Hub
// that the named run is the one the answer belongs to.
const desktopIntakeReasonAnswer = "answer to a question"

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
	RunID string
	Task  string
}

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
	Admit           bool
	NoDesktop       bool
	// AskRun is the run id of the plan-phase question this message
	// answers, when the client named one.
	AskRun    string
	NodeID    string
	Rec       *record
	TokenRec  *record
	Token     *string
	HaveToken bool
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
	// The run this message answers may not be in the live list: the ask
	// and the answer travel as two posts, and the ask's run can already
	// be settled while its question is still open. The answer belongs to
	// that run, so it is not downgraded to a new task here. Any other
	// kind still is: a continue that names a run nobody is running has
	// nothing to continue.
	if decision.RunID != "" && decision.CommitmentID == "" && !briefHas(running, decision.RunID) && decision.Reason != desktopIntakeReasonAnswer {
		switch decision.Kind {
		case "stop", "pause":
			// The named work is already gone. A stop that finds nothing to
			// stop is answered, not restarted: handing the person's own
			// words to the bot as a work order would start the very thing
			// they asked to end.
			decision.RunID = ""
		case "continue":
			if cat, bare := desktopbot.DetectBareConfirmation(content); bare && cat == desktopbot.BareConfirmationContinue {
				decision.RunID = ""
			} else {
				decision.Kind = "new"
				decision.RunID = ""
				if strings.TrimSpace(decision.Instruction) == "" {
					decision.Instruction = content
				}
			}
		default:
			decision.Kind = "new"
			decision.RunID = ""
			if strings.TrimSpace(decision.Instruction) == "" {
				decision.Instruction = content
			}
		}
	}
	if strings.TrimSpace(decision.Phase) != "plan" {
		decision.Phase = "execute"
	}
	// Persist in-conversation persona/preference changes decided by Intake so
	// future turns on every client remember them instead of silently dropping
	// decision.Persona.
	decision.Persona = strings.TrimSpace(decision.Persona)
	if decision.Persona != "" {
		if decision.Persona == "-" {
			if err := s.WithdrawBotPreference(ctx, in.TenantID, in.UserID, in.BotID); err != nil {
				log.Printf("[botmgmt] withdraw persona bot=%s: %v", in.BotID, err)
			}
		} else {
			if err := s.SaveBotPreference(ctx, in.TenantID, in.UserID, in.BotID, decision.Persona); err != nil {
				log.Printf("[botmgmt] save persona bot=%s: %v", in.BotID, err)
			}
		}
	}
	base := BotAdmission{
		Kind:            decision.Kind,
		Ack:             decision.Ack,
		Phase:           decision.Phase,
		RunID:           decision.RunID,
		CommitmentID:    decision.CommitmentID,
		ClientMessageID: in.ClientMessageID,
		Instruction:     strings.TrimSpace(decision.Instruction),
		Persona:         decision.Persona,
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
		if err == nil {
			base.Settled = true
			base.Reply.Text = decision.Ack
			return content, base, true, nil
		}
		if errors.Is(err, ErrPauseUnsupported) {
			base.Settled = true
			base.Reply.Text = "当前服务暂不支持暂停运行中的任务；如果需要中止，请告诉我停止。"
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
			// The message answers a question this run asked. It is
			// delivered to that run, so the work continues with the
			// person's answer instead of waiting for them. A bare
			// 「继续」 with nothing to say is only a resume: it carries
			// no words the run has not heard.
			category, bare := desktopbot.DetectBareConfirmation(content)
			bareContinue := bare && category == desktopbot.BareConfirmationContinue
			if strings.TrimSpace(content) != "" && (decision.Reason == desktopIntakeReasonAnswer || !bareContinue) {
				if _, err := s.SupplementDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID, content); err == nil {
					base.Settled = true
					base.Reply.Text = decision.Ack
					base.RunID = decision.RunID
					return content, base, true, nil
				}
			}
			if _, err := s.ResumeDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID); err != nil {
				base.Settled = true
				base.Reply.Text = "未能恢复该任务，请稍后重试或重新下达指令。"
				return content, base, true, nil
			}
			base.Settled = true
			base.Reply.Text = decision.Ack
			return content, base, true, nil
		}
		// Nothing to continue: no run and no commitment. A 「继续」
		// with nothing behind it asks for no work, so it is a chat
		// line. Falling through would run the person's own words as an
		// order and open a task named 「继续」.
		base.Settled = true
		base.Reply.Text = desktopbot.NothingRunningReply()
		base.RunID = ""
		base.Instruction = ""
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
			base.Settled = true
			base.Reply.Text = text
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
		// A question the bot could not put into words is still a question:
		// it asks for nothing to be started. Falling through here would
		// run the person's own words as an order.
		base.Settled = true
		base.Reply.Text = desktopbot.AskFallbackReply()
		base.RunID = ""
		return content, base, true, nil
	case "discuss":
		// The decision never arrived, so the message stays a discussion:
		// no run, and the person is told that nothing was started.
		base.Settled = true
		base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told)
		if strings.TrimSpace(base.Reply.Text) == "" {
			base.Reply.Text = desktopbot.UndecidedChatReply()
		}
		base.RunID = ""
		base.Instruction = ""
		return content, base, true, nil
	case "status":
		text, _, err := s.DesktopTaskQuery(ctx, in.TenantID, in.UserID, in.BotID, firstNonEmptyString(decision.Instruction, content), detectDesktopMessageLang(content))
		if err != nil || strings.TrimSpace(text) == "" {
			// The status could not be read. A question about running work
			// still asks for no new work, so it is answered with the
			// plain truth and settles here. Falling through would run the
			// person's own question as an order and start a second job
			// beside the one they asked about.
			text = desktopbot.StatusQuestionReply()
		}
		base.Settled = true
		base.Reply.Text = text
		base.RunID = ""
		return content, base, true, nil
	case "schedule":
		if decision.Schedule != nil {
			base.Settled = true
			base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told)
			base.RunID = ""
			return content, base, true, nil
		}
	}
	next := strings.TrimSpace(decision.Instruction)
	if next == "" {
		next = content
	}
	base.Kind = "new"
	base.RunID = ""
	return next, base, false, nil
}

// desktopPendingAnswerBudget is how long Hub waits for the server's open
// commitment list while settling a message it could not decide.
//
// The person has already waited for the decision that timed out. This read
// is one row on the server's own store, so it answers in moments; the cap
// only keeps a server that cannot answer from holding the person a second
// time. Without the row the fallback falls back to its old behavior, which
// is worse but not worse than an extra wait.
const desktopPendingAnswerBudget = 4 * time.Second

// desktopPendingAnswer is the open commitment that is waiting for this
// person's answer, as Hub can read it.
//
// It is the one whose wait is on the person: a question the bot asked and
// nobody answered yet. A timer wait, an external wait and a resource wait
// are not answers — those keep their own wakeup, and a reply to them is an
// ordinary message.
type desktopPendingAnswer struct {
	ID           string
	OpenQuestion string
}

// pendingDesktopAnswer is the newest open commitment waiting on this person.
//
// Hub reads this from the server's own projection, so the answer lands on
// the same card the person sees. The newest one is the question they are
// answering: the bot asked the most recent question last.
func (s *Service) pendingDesktopAnswer(ctx context.Context, in desktopSteerRequest) *desktopPendingAnswer {
	if s == nil {
		return nil
	}
	// The person is already waiting on the decision that timed out. This read
	// is a local row on the server, so it answers in moments — but a server
	// that cannot answer must not hold the person a second time. The wait is
	// short on purpose: without the row the fallback behaves as it did
	// before, and the person still gets their words read as an order.
	ctx, cancel := context.WithTimeout(ctx, desktopPendingAnswerBudget)
	defer cancel()
	items, err := s.srvOpenCommitments(ctx, in.TenantID, in.UserID, in.NodeID)
	if err != nil {
		return nil
	}
	var found *desktopPendingAnswer
	for _, c := range items {
		if strings.TrimSpace(c.Status) != "waiting" {
			continue
		}
		wait := strings.TrimSpace(c.WaitReason)
		if wait != "user_input" && wait != "manual_review" {
			continue
		}
		if c.BotID != in.BotID {
			continue
		}
		candidate := &desktopPendingAnswer{ID: strings.TrimSpace(c.ID), OpenQuestion: strings.TrimSpace(c.OpenQuestion)}
		if candidate.ID == "" {
			continue
		}
		if found == nil {
			found = candidate
			continue
		}
		// srv returns them newest first; the first match is the newest.
		break
	}
	return found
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
		out = append(out, desktopRunBrief{RunID: runID, Task: task})
	}
	return out
}

// desktopFallbackIntake is the decision Hub makes when the server's decision never arrived.
//
// A greeting is still a greeting. Handing the person a work order for their
// own hello is the one thing this must not do: on 2026-12-11 the bot on
// hub3 answered "你不好" with "收到「你不好」，这就开始做。" and opened a
// desktop run for it, because the decision had timed out twice.
//
// A question about running work is still a question, for the same reason.
//
// What is left is the message that may be an order. The decision never
// arrived, so the words are not known to be one, and starting them would
// open a task the person never asked for and take the keyboard for it. So
// the message stays a discussion. Two exceptions keep the useful cases
// working:
//
//   - an answer to a question the bot asked belongs to the run that asked,
//     and that run id came with the message. It is checked here, without a
//     model, because a live run is the one fact that can still be read.
//   - an explicit execute is the person pressing the control that starts
//     the work. Those words are the order the moment the decision is gone.
func desktopFallbackIntake(in desktopSteerRequest, running []desktopRunBrief, reason string) desktopIntake {
	return desktopFallbackIntakeWithPending(in, running, reason, nil)
}

// desktopFallbackIntakeWithPending is the fallback with the open commitment
// that is waiting for this person's answer.
//
// pending is nil when there is no such commitment. It is not read from the
// network here: the caller passes what it already has, and the fallback
// stays a local decision.
func desktopFallbackIntakeWithPending(in desktopSteerRequest, running []desktopRunBrief, reason string, pending *desktopPendingAnswer) desktopIntake {
	content := strings.TrimSpace(in.Content)
	if st, ok := desktopbot.DetectSmallTalk(content); ok {
		reply := desktopbot.SmallTalkReply(st.Category)
		return desktopIntake{Kind: "reply", Ack: reply, Told: reply, Pace: "reply", Phase: "execute", Reason: "small talk"}
	}
	// A question about work that is already running is not a work order.
	// The decision never arrived, so the person would otherwise get their
	// own question back as an order and a second job would start. The same
	// table srv reads decides this, so the two cannot drift apart.
	if _, ok := desktopbot.DetectStatusQuestion(content); ok {
		return desktopIntake{Kind: "status", Instruction: content, Pace: "status", Phase: "execute", Reason: "status question"}
	}
	// A reply to the question that is open belongs to that question. It
	// settles the wait, so the work continues instead of waiting for an
	// answer that already arrived, and it never opens a task of its own.
	//
	// The same table srv reads decides this, so the two cannot drift apart.
	if pending != nil {
		if _, ok := desktopbot.DetectPendingAnswer(content, pending.OpenQuestion); ok {
			line := desktopbot.PendingAnswerReply()
			return desktopIntake{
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
	}
	// The answer to a question the bot asked belongs to the run that
	// asked. The run id travels with the message, so this route survives
	// a missing decision.
	askRun := strings.TrimSpace(in.AskRun)
	if askRun != "" && briefHas(running, askRun) {
		return desktopIntake{Kind: "continue", RunID: askRun, Instruction: "", Pace: "direct", Phase: "execute", Reason: desktopIntakeReasonAnswer}
	}
	// A bare confirmation names no work of its own: it is an answer to
	// something the bot asked, or a request to go on. It never opens a
	// task, not even with the phase that starts one — 「确认」 must not
	// become a job called 「确认」 (hub3, 2026-12-12, six times over).
	if _, ok := desktopbot.DetectBareConfirmation(content); ok {
		line := desktopbot.BareConfirmationReply(content)
		if line == "" {
			line = desktopbot.UndecidedChatReply()
		}
		return desktopIntake{Kind: "discuss", Ack: line, Told: line, Pace: "reply", Phase: "execute", Reason: reason}
	}
	// The person pressed the control that starts the work. Those words
	// are the order, and the missing decision must not swallow it.
	if strings.EqualFold(strings.TrimSpace(in.Phase), "execute") {
		return desktopIntake{Kind: "new", Instruction: content, Pace: "direct", Phase: "execute", Reason: reason}
	}
	// A work order is not thrown away. The decision never arrived, but the
	// words still name work, and a request that names work is work: on
	// 2026-12-12 a person on hub3 asked for a Flutter game with 3D, the
	// decision timed out twice, and the request was dropped instead of
	// started.
	//
	// The table that decides this is the same one srv's fallback reads, so
	// the two cannot drift apart: a greeting, a question about running work
	// and a bare confirmation were settled above, and a marker alone is
	// not an order.
	if _, ok := desktopbot.DetectWorkOrder(content); ok {
		return desktopIntake{Kind: "new", Instruction: content, Pace: "direct", Phase: "execute", Reason: reason}
	}
	// Nothing said this is work, so nothing is started. The person is told
	// that plainly instead of being handed a receipt for a task.
	line := desktopbot.UndecidedChatReply()
	return desktopIntake{Kind: "discuss", Ack: line, Told: line, Pace: "reply", Phase: "execute", Reason: reason}
}

func (s *Service) fetchDesktopIntake(ctx context.Context, in desktopSteerRequest, running []desktopRunBrief) (desktopIntake, error) {
	if s == nil || strings.TrimSpace(in.InstanceID) == "" {
		// There is no server to ask and no server to deliver to. The
		// words go out as they did before, so the failure surfaces
		// where it belongs instead of becoming a quiet chat line.
		return desktopIntake{Kind: "new", Instruction: strings.TrimSpace(in.Content), Pace: "direct", Phase: "execute", Reason: "no instance"}, nil
	}
	rec := in.TokenRec
	token := in.Token
	if !in.HaveToken || rec == nil || token == nil || strings.TrimSpace(*token) == "" {
		fresh, tk, err := s.tokenForBot(ctx, in.TenantID, in.UserID, in.BotID)
		if err != nil {
			if nodeLinkOffline(err) {
				return desktopFallbackIntake(in, running, "fallback"), err
			}
			// No token means the server could not be asked at all. The
			// words go out as they did before, so the failure surfaces.
			return desktopIntake{Kind: "new", Instruction: strings.TrimSpace(in.Content), Pace: "direct", Phase: "execute", Reason: "no token"}, nil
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
	// The ask this message answers, when the client named one. The srv
	// decision needs it: a reply to a question is a word, not a work
	// order, and running it as its own task starts a second job.
	if askRun := strings.TrimSpace(in.AskRun); askRun != "" {
		body["ask_run"] = askRun
	}
	if in.NoDesktop {
		body["no_desktop"] = true
	}
	if len(running) > 0 {
		rows := make([]map[string]string, 0, len(running))
		for _, r := range running {
			rows = append(rows, map[string]string{"run_id": r.RunID, "task": r.Task})
		}
		body["running"] = rows
	}
	if earlier := s.earlierDesktopLines(ctx, in.TenantID, in.UserID, in.BotID, in.Content); len(earlier) > 0 {
		body["earlier"] = earlier
	}
	if lang := detectDesktopMessageLang(in.Content); lang != "" {
		body["lang"] = lang
	}
	personaRec := in.Rec
	if personaRec == nil {
		personaRec = rec
	}
	if persona := s.intakePersonaForBot(personaRec, in.BotID); persona != "" {
		body["persona"] = persona
	}
	var out desktopIntake
	path := "/api/v1/instances/" + url.PathEscape(in.InstanceID) + "/bot-intake"
	step := time.Now()
	err := s.authAsOwner(rctx, in.TenantID, in.UserID, rec, token, http.MethodPost, path, body, &out)
	if err != nil || strings.TrimSpace(out.Kind) == "" {
		if nodeLinkOffline(err) {
			return desktopFallbackIntake(in, running, "fallback"), err
		}
		reason := "fallback"
		if rctx.Err() != nil {
			reason = "timeout"
		}
		// The fallback decides the first sentence the person reads. Logging
		// why the decision never arrived — timeout, transport error, or an
		// empty answer — is what separates a slow model from a dead one;
		// without this line both look like the canned ack in the chat.
		timedOut := rctx.Err() != nil
		traceBot(in.BotID, "intake_fell_back", err,
			"reason", reason,
			"timeout", traceYes(timedOut),
			"dur_ms", traceMS(time.Since(step)),
		)
		var statusErr *upstream.StatusError
		if !timedOut && errors.As(err, &statusErr) {
			// A legacy server (404) or transient 5xx on /bot-intake still
			// protects clear greetings, status questions, and pending answers
			// from opening bogus tasks, while forwarding other inputs to the
			// direct message path so genuine upstream outages (e.g. 502 down)
			// surface instead of being swallowed as undecided chat.
			if st, ok := desktopbot.DetectSmallTalk(in.Content); ok {
				reply := desktopbot.SmallTalkReply(st.Category)
				return desktopIntake{Kind: "reply", Ack: reply, Told: reply, Pace: "reply", Phase: "execute", Reason: "small talk"}, nil
			}
			if _, ok := desktopbot.DetectStatusQuestion(in.Content); ok {
				return desktopIntake{Kind: "status", Instruction: strings.TrimSpace(in.Content), Pace: "status", Phase: "execute", Reason: "status question"}, nil
			}
			if pending := s.pendingDesktopAnswer(ctx, in); pending != nil {
				if _, ok := desktopbot.DetectPendingAnswer(strings.TrimSpace(in.Content), pending.OpenQuestion); ok {
					line := desktopbot.PendingAnswerReply()
					return desktopIntake{
						Kind:         "continue",
						CommitmentID: pending.ID,
						Ack:          line,
						Told:         line,
						Pace:         "direct",
						Phase:        "execute",
						Reason:       "answer to an open question",
					}, nil
				}
			}
			return desktopIntake{Kind: "new", Instruction: strings.TrimSpace(in.Content), Pace: "direct", Phase: "execute", Reason: "no decision"}, nil
		}
		// Timeout or transport error: settle locally with pending-answer
		// awareness so greetings, status questions, and open-question answers
		// never open bogus tasks.
		return desktopFallbackIntakeWithPending(in, running, reason, s.pendingDesktopAnswer(ctx, in)), nil
	}
	out.Kind = strings.ToLower(strings.TrimSpace(out.Kind))
	out.RunID = strings.TrimSpace(out.RunID)
	out.CommitmentID = strings.TrimSpace(out.CommitmentID)
	if strings.TrimSpace(out.Phase) != "plan" {
		out.Phase = "execute"
	}
	traceBot(in.BotID, "intake_decided", nil,
		"kind", out.Kind,
		"run_id", out.RunID,
		"ack", traceYes(strings.TrimSpace(out.Ack) != ""),
		"dur_ms", traceMS(time.Since(step)),
	)
	return out, nil
}

func detectDesktopMessageLang(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	var han, latin int
	for _, r := range text {
		switch {
		case r >= 0x4e00 && r <= 0x9fff:
			han++
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin++
		}
	}
	if han > 0 {
		return "zh-Hans"
	}
	if latin > 0 {
		return "en"
	}
	return ""
}

func (s *Service) intakePersonaForBot(rec *record, botID string) string {
	if rec == nil || strings.TrimSpace(botID) == "" {
		return ""
	}
	style := botStyleMeta(rec, botID)
	if len(style) == 0 {
		return ""
	}
	var parts []string
	if soul := strings.TrimSpace(style["bot_style_soul"]); soul != "" {
		parts = append(parts, clipDesktopRunes(soul, 240))
	}
	if mem := strings.TrimSpace(style["bot_style_memory"]); mem != "" {
		parts = append(parts, clipDesktopRunes(mem, 240))
	}
	return strings.Join(parts, "；")
}

// earlierDesktopLines is the recent chat Intake should see with the new
// message. The line that is the new message itself is left out. Only the
// last few lines are sent.
func (s *Service) earlierDesktopLines(ctx context.Context, tenantID, userID, botID, current string) []string {
	if s == nil {
		return nil
	}
	entries, err := s.readLatestConversation(ctx, tenantID, userID, botID, 40)
	if err != nil || len(entries) == 0 {
		return nil
	}
	current = strings.TrimSpace(current)
	type parsedMsg struct {
		role    string
		content string
	}
	msgs := make([]parsedMsg, 0, len(entries))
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
		if content == "" {
			continue
		}
		msgs = append(msgs, parsedMsg{role: msg.Role, content: content})
	}
	// Only omit the current message itself if it was already appended as the
	// trailing user turn, rather than deleting every older identical line.
	if n := len(msgs); n > 0 && current != "" && msgs[n-1].role == "user" && msgs[n-1].content == current {
		msgs = msgs[:n-1]
	}
	lines := make([]string, 0, len(msgs))
	for _, msg := range msgs {
		who := "助手"
		if msg.role == "user" {
			who = "用户"
		}
		content := msg.content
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
