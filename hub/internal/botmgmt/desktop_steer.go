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
var desktopIntakeBudget = 22 * time.Second

// desktopStoppedAck and desktopPausedAck answer a stop or a pause that
// found nothing running. The model's own ack is used when it wrote one;
// these lines only fill a silence, because a person who stopped something
// and got no answer cannot tell whether it stopped.
//
// They say that nothing is running rather than claiming a stop that did not
// happen: the person asked for work to end, and the honest answer is that
// there was none.
const (
	desktopStoppedAck     = "当前没有正在进行的任务，这条已经停下。"
	desktopPausedAck      = "当前没有正在进行的任务，这条已经暂停。"
	desktopStoppedAckHant = "當前沒有正在進行的任務，這條已經停下。"
	desktopPausedAckHant  = "當前沒有正在進行的任務，這條已經暫停。"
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
	RunOrigin    string           `json:"run_origin,omitempty"`
	CommitmentID string           `json:"commitment_id"`
	Answer       string           `json:"answer"`
	Instruction  string           `json:"instruction"`
	Ack          string           `json:"ack"`
	Pace         string           `json:"pace"`
	Told         string           `json:"told"`
	Persona      string           `json:"persona"`
	Schedule     *DesktopSchedule `json:"schedule"`
	Reason       string           `json:"reason"`
	Phase        string           `json:"phase"`
	Spec         bool             `json:"spec"`
	Undecided    bool             `json:"undecided"`
	AskOptions   []string         `json:"ask_options"`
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
	AskRun string
	// Lang is the operator's interface language tag ("en" / "zh-Hans" /
	// "zh-Hant" / "mn"), carried from the HTTP request. Empty means the
	// client offered no tag and the message script decides.
	Lang      string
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
	if decision.RunID != "" && decision.CommitmentID == "" && !briefHas(running, decision.RunID) && decision.Reason != desktopIntakeReasonAnswer && !s.srvHasRunningRun(ctx, in, decision.RunID) {
		switch decision.Kind {
		case "stop", "pause":
			// The named work is already gone. A stop that finds nothing to
			// stop is answered, not restarted: handing the person's own
			// words to the bot as a work order would start the very thing
			// they asked to end.
			decision.RunID = ""
		case "continue":
			// Without a concrete rewritten work order, a continue that names a
			// vanished run has nothing to continue; keep it on the continue
			// settlement path and clear the stale ack that assumed the run was
			// still live so Hub reports plainly that nothing is running.
			if strings.TrimSpace(decision.Instruction) == "" {
				decision.RunID = ""
				decision.Ack = ""
				decision.Told = ""
			} else {
				decision.Kind = "new"
				decision.RunID = ""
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
		Pace:            decision.Pace,
		Phase:           decision.Phase,
		Spec:            decision.Spec,
		Undecided:       decision.Undecided,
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
		heldAck := desktopHeldReply(in.Lang, content)
		if strings.TrimSpace(decision.Ack) != "" {
			heldAck = heldAck + "\n" + strings.TrimSpace(decision.Ack)
		}
		pos, err := s.enqueueDesktopMessage(in.TenantID, in.UserID, in.BotID, desktopQueueItem{
			ClientMessageID: in.ClientMessageID,
			Content:         content,
			Lang:            in.Lang,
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
	supersededScheduleRun := false
	switch decision.Kind {
	case "supplement", "change":
		if decision.Kind == "change" && (strings.EqualFold(strings.TrimSpace(decision.RunOrigin), "schedule") || strings.HasPrefix(strings.TrimSpace(decision.CommitmentID), "commitment_schedule_")) {
			// A user's direction change ("使用c++开发") must not be injected
			// into a running scheduled check (bot_origin="schedule"), where
			// the old prompt still orders delivering obsolete artifacts.
			// Cancel the obsolete scheduled firing and launch a clean
			// interactive run with the updated work order instead.
			runID := strings.TrimSpace(decision.RunID)
			if runID == "" && decision.CommitmentID != "" {
				if proj, perr := s.desktopCommitmentProjection(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID); perr == nil {
					runID = strings.TrimSpace(proj.ActiveRunID)
				}
			}
			if runID != "" {
				if err := s.CancelDesktopRunWithReason(ctx, in.TenantID, in.UserID, in.BotID, runID, DesktopRunStopReason); err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrRunNotRunning) {
					log.Printf("[botmgmt] cancel scheduled run on change bot=%s run=%s: %v", in.BotID, runID, err)
				} else {
					s.noteDesktopRunFailure(in.TenantID, in.UserID, in.BotID, runID, in.InstanceID, "cancelled", DesktopRunStopReason, true)
					s.clearStoppedDesktopRun(in.TenantID, in.UserID, in.BotID, runID)
				}
			}
			decision.RunID = ""
			decision.CommitmentID = ""
			base.RunID = ""
			base.CommitmentID = ""
			base.Kind = "new"
			supersededScheduleRun = true
			break
		}
		text := firstNonEmptyString(decision.Instruction, content)
		if decision.RunID != "" {
			receipt, err := s.SupplementDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID, text)
			if supplementDelivered(receipt, err) {
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopSupplementReply(in.Lang, content))
				return content, base, true, nil
			} else if err != nil && !errors.Is(err, ErrNotFound) {
				// A transport/5xx miss must not open a parallel new task
				// beside the run that may still be live. Retry the turn.
				return content, base, true, err
			}
		}
		if decision.CommitmentID != "" {
			// When the live run ended (or there was no live run) and the
			// commitment is waiting on user input, record the answer so
			// MaClawSrv schedules its question_answered wakeup instead of
			// leaving the card parked on waiting forever.
			answered, err := s.answerWaitingDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID, firstNonEmptyString(strings.TrimSpace(decision.Answer), content), in.ClientMessageID)
			if err != nil {
				return content, base, true, err
			}
			if answered {
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopSupplementReply(in.Lang, content))
				return content, base, true, nil
			}
			if proj, perr := s.desktopCommitmentProjection(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID); perr == nil {
				if proj.Status == "completed" || proj.Status == "closed" {
					// The target commitment already finished before the
					// supplement landed. Do not settle with an ack that will
					// never execute; fall through to start a fresh run.
					decision.RunID = ""
					decision.CommitmentID = ""
					base.RunID = ""
					base.CommitmentID = ""
					base.Kind = "new"
					break
				}
				if proj.Status == "waiting" && proj.WaitReason == "recheck" {
					if rerr := s.ResumeDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID); rerr != nil {
						return content, base, true, rerr
					}
				}
			}
			// Intake already appended the supplement to the commitment spec. A
			// timer/external wait or live commitment must not turn this
			// supplement into a duplicate new task.
			base.Settled = true
			base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopSupplementReply(in.Lang, content))
			return content, base, true, nil
		}
	case "stop":
		if decision.CommitmentID != "" {
			// Capture the active run before cancel clears it on MaClawSrv:
			// Hub's local pause marker and stop reason live under that run id,
			// and CancelDesktopCommitment alone never touches them (unlike
			// CancelDesktopRunWithReason). Leaving the pause makes the task
			// list say "paused" while the work is already stopped.
			runID := strings.TrimSpace(decision.RunID)
			if runID == "" {
				if proj, perr := s.desktopCommitmentProjection(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID); perr == nil {
					runID = strings.TrimSpace(proj.ActiveRunID)
				}
			}
			if err := s.CancelDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID); err != nil {
				return content, base, true, err
			}
			s.clearStoppedDesktopRun(in.TenantID, in.UserID, in.BotID, runID)
			s.releaseStoppedDesktop(ctx, in)
			base.Settled = true
			base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopStoppedReply(in.Lang, content))
			return content, base, true, nil
		}
		if decision.RunID != "" {
			err := s.CancelDesktopRunWithReason(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID, DesktopRunStopReason)
			if err == nil {
				s.releaseStoppedDesktop(ctx, in)
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopStoppedReply(in.Lang, content))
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
		base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopStoppedReply(in.Lang, content))
		base.RunID = ""
		return content, base, true, nil
	case "pause":
		if decision.CommitmentID != "" {
			if err := s.PauseDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID); err != nil {
				return content, base, true, err
			}
			base.Settled = true
			base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopPausedReply(in.Lang, content))
			return content, base, true, nil
		}
		if decision.RunID != "" {
			_, err := s.PauseDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID, "", 0)
			if err == nil {
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopPausedReply(in.Lang, content))
				return content, base, true, nil
			}
			if errors.Is(err, ErrPauseUnsupported) {
				base.Settled = true
				base.Reply.Text = desktopPauseUnsupportedReply(in.Lang, content)
				return content, base, true, nil
			}
			if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrRunNotRunning) {
				// The pause itself failed while the run may still be active.
				// Surface the error instead of claiming the task was paused.
				return content, base, true, err
			}
		}
		// There is no run to pause. A pause is not a work order: the
		// person's words must not start something new here.
		base.Settled = true
		base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopPausedReply(in.Lang, content))
		base.RunID = ""
		return content, base, true, nil
	case "continue":
		if decision.CommitmentID != "" {
			projection, err := s.desktopCommitmentProjection(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID)
			if err != nil {
				return content, base, true, err
			}
			if projection.Status == "waiting" && (projection.WaitReason == "user_input" || projection.WaitReason == "manual_review") {
				answer := firstNonEmptyString(strings.TrimSpace(decision.Answer), content)
				if err := s.AnswerDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID, answer, in.ClientMessageID); err != nil {
					return content, base, true, err
				}
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopContinuedReply(in.Lang, answer))
				return content, base, true, nil
			}
			if projection.Status == "waiting" && projection.WaitReason == "recheck" {
				// The duty is waiting on a condition that clears by itself,
				// and the person just told us it cleared. Resume now instead
				// of waiting for the next scheduled check.
				if err := s.ResumeDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID); err != nil {
					return content, base, true, err
				}
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopContinuedReply(in.Lang, content))
				return content, base, true, nil
			}
			if projection.Status == "waiting" && projection.WaitReason == "user_pause" {
				if extra := strings.TrimSpace(decision.Instruction); extra != "" && decision.RunID != "" {
					if _, err := s.SupplementDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID, extra); err != nil && !errors.Is(err, ErrNotFound) {
						// Keep the extra instruction: a 502 must not settle as
						// "continued" while the words never reached the run.
						return content, base, true, err
					}
				}
				if err := s.ResumeDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID); err != nil {
					return content, base, true, err
				}
				if decision.RunID != "" {
					s.runPauses.Delete(runPauseKey(in.TenantID, in.UserID, in.BotID, decision.RunID))
				}
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopContinuedReply(in.Lang, content))
				return content, base, true, nil
			}
			// If the commitment itself is still in_progress (not waiting) while
			// its active run was paused at the run gate or asked a question,
			// resume or deliver the answer to that live run before settling.
			if projection.Status != "waiting" && decision.RunID != "" {
				extra := strings.TrimSpace(decision.Instruction)
				answersRun := decision.Reason == desktopIntakeReasonAnswer ||
					(strings.TrimSpace(in.AskRun) != "" && strings.TrimSpace(in.AskRun) == decision.RunID)
				if answersRun || extra != "" {
					msg := firstNonEmptyString(extra, content)
					receipt, err := s.SupplementDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID, msg)
					if supplementDelivered(receipt, err) {
						if s.desktopRunPaused(in.TenantID, in.UserID, in.BotID, decision.RunID, s.now()) {
							if _, rerr := s.ResumeDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID); rerr != nil {
								base.Settled = true
								base.Reply.Text = desktopResumeFailedReply(in.Lang, content)
								return content, base, true, nil
							}
						}
						base.Settled = true
						base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopContinuedReply(in.Lang, content))
						base.RunID = decision.RunID
						return content, base, true, nil
					} else if err != nil && !errors.Is(err, ErrNotFound) {
						return content, base, true, err
					}
				}
				if s.desktopRunPaused(in.TenantID, in.UserID, in.BotID, decision.RunID, s.now()) {
					if _, err := s.ResumeDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID); err != nil {
						base.Settled = true
						base.Reply.Text = desktopResumeFailedReply(in.Lang, content)
						return content, base, true, nil
					}
				}
			}
			// A timer/external/resource wait is already continuing under its durable
			// wakeup. "继续" is then an acknowledgement, not a reason to start a new
			// task or to fire a second execution beside that wait.
			base.Settled = true
			base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopContinuedReply(in.Lang, content))
			return content, base, true, nil
		} else if decision.RunID != "" {
			// When the message answers a question this run asked (indicated
			// structurally by AskRun or Reason), or carries concrete
			// continuation detail, deliver it to the run via
			// SupplementDesktopRun; if the run is also paused, resume it too
			// so the extra instruction actually executes.
			extra := strings.TrimSpace(decision.Instruction)
			answersRun := decision.Reason == desktopIntakeReasonAnswer ||
				(strings.TrimSpace(in.AskRun) != "" && strings.TrimSpace(in.AskRun) == decision.RunID)
			if answersRun || extra != "" {
				msg := firstNonEmptyString(extra, content)
				receipt, err := s.SupplementDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID, msg)
				if supplementDelivered(receipt, err) {
					if s.desktopRunPaused(in.TenantID, in.UserID, in.BotID, decision.RunID, s.now()) {
						if _, rerr := s.ResumeDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID); rerr != nil {
							base.Settled = true
							base.Reply.Text = desktopResumeFailedReply(in.Lang, content)
							return content, base, true, nil
						}
					}
					base.Settled = true
					base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopContinuedReply(in.Lang, content))
					base.RunID = decision.RunID
					return content, base, true, nil
				} else if err != nil && !errors.Is(err, ErrNotFound) {
					// An answer / extra instruction that never reached the run
					// must not settle as "continued" — the person would think
					// the words landed while the run never heard them.
					return content, base, true, err
				}
			}
			if _, err := s.ResumeDesktopRun(ctx, in.TenantID, in.UserID, in.BotID, decision.RunID); err != nil {
				base.Settled = true
				base.Reply.Text = desktopResumeFailedReply(in.Lang, content)
				return content, base, true, nil
			}
			base.Settled = true
			base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopContinuedReply(in.Lang, content))
			return content, base, true, nil
		}
		// Nothing to continue: no run and no commitment. Preserve the model's
		// own multilingual reply when present instead of overwriting it with
		// a hardcoded Chinese fallback.
		base.Settled = true
		base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopNothingRunningReply(in.Lang, content))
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
			answered, answerErr := s.answerWaitingDesktopCommitment(ctx, in.TenantID, in.UserID, in.BotID, decision.CommitmentID, firstNonEmptyString(strings.TrimSpace(decision.Answer), content), in.ClientMessageID)
			if answerErr != nil {
				return content, base, true, answerErr
			}
			if answered {
				base.Settled = true
				base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopContinuedReply(in.Lang, content))
				base.RunID = ""
				return content, base, true, nil
			}
		}
		text := firstNonEmptyString(decision.Told, decision.Ack)
		if text != "" {
			base.Settled = true
			base.Reply.Text = text
			base.RunID = ""
			if len(decision.AskOptions) > 0 {
				if data, err := json.Marshal(decision.AskOptions); err == nil {
					base.Reply.AskUserQuestion = text
					base.Reply.AskUserInputType = "choice"
					base.Reply.AskUserOptionsJSON = string(data)
				}
			}
			return content, base, true, nil
		}
		if decision.Kind == "reply" {
			// A reply that carries no line is still a reply. Falling through
			// here would hand the person a work order for a message that
			// asked for none.
			base.Settled = true
			base.Reply.Text = desktopSmallTalkFallbackReply(in.Lang, content)
			base.RunID = ""
			return content, base, true, nil
		}
		// A question the bot could not put into words is still a question:
		// it asks for nothing to be started. Falling through here would
		// run the person's own words as an order.
		base.Settled = true
		base.Reply.Text = desktopAskFallbackReply(in.Lang, content)
		base.RunID = ""
		return content, base, true, nil
	case "discuss":
		// The decision never arrived, so the message stays a discussion:
		// no run, and the person is told that nothing was started.
		base.Settled = true
		base.Reply.Text = firstNonEmptyString(decision.Ack, decision.Told, desktopUndecidedReply(in.Lang, content))
		base.RunID = ""
		base.Instruction = ""
		return content, base, true, nil
	case "status":
		// Pass the model-extracted target topic directly: an empty instruction
		// means "all / general status" across every language without needing
		// language-specific stopword stripping on raw user prose.
		hint := strings.TrimSpace(decision.Instruction)
		lang := desktopSteerLang(in.Lang, content)
		text, _, err := s.DesktopTaskQuery(ctx, in.TenantID, in.UserID, in.BotID, hint, lang)
		if err == nil && desktopTaskHint(hint) != "" && !desktopTaskHintIsScheduleToken(hint) && !desktopTaskHintAsksSchedules(hint) && text == desktopTaskIdleSentence(lang) {
			// The task table is empty and has no record of this specific
			// non-schedule topic (e.g. a follow-up question about already
			// delivered work). Let the worker handle the original message
			// with conversation history and workspace instead of replying
			// that nothing is running.
			traceBot(in.BotID, "status_miss_to_worker", nil, "hint", hint)
			decision.Instruction = ""
			break
		}
		if err != nil || strings.TrimSpace(text) == "" {
			// The status could not be read. A question about running work
			// still asks for no new work, so it is answered with the
			// plain truth and settles here. Falling through would run the
			// person's own question as an order and start a second job
			// beside the one they asked about.
			text = desktopStatusFallbackReply(in.Lang, content)
		}
		base.Settled = true
		base.Reply.Text = text
		base.RunID = ""
		return content, base, true, nil
	case "schedule":
		if decision.Schedule != nil {
			base.Settled = true
			text := firstNonEmptyString(decision.Ack, decision.Told)
			if text == "" {
				text = desktopScheduleUpdatedReply(in.Lang, content)
			}
			base.Reply.Text = text
			base.RunID = ""
			return content, base, true, nil
		}
	}
	next := strings.TrimSpace(decision.Instruction)
	next = strings.TrimSpace(strings.TrimPrefix(next, "【改变做法】"))
	if next == "" {
		next = content
	}
	if supersededScheduleRun {
		next += "\n（原定时跟进任务正在执行的旧方案已被中止；如果对应的定时跟进任务已过时，请先调用 bot_schedule 取消它，不要再交付旧方案产物。）"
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
		if !commitmentOwnedByBot(c, in.BotID, in.InstanceID) {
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

// clearStoppedDesktopRun drops Hub-local stop state for a run that ended
// through a commitment cancel (which does not go through
// CancelDesktopRunWithReason). Without this, a prior PauseDesktopRun leaves
// runPauses set and the task list keeps saying "paused" after the stop.
func (s *Service) clearStoppedDesktopRun(tenantID, userID, botID, runID string) {
	runID = strings.TrimSpace(runID)
	if s == nil || runID == "" {
		return
	}
	s.noteDesktopRunReason(tenantID, userID, botID, runID, DesktopRunStopReason)
	s.runPauses.Delete(runPauseKey(tenantID, userID, botID, runID))
}

// releaseStoppedDesktop gives the display back to the person after they
// stopped the work on it.
//
// A takeover that is left open expires on its own idle timer, and the
// supervisor then resumes the bot on that display: the task the person just
// stopped would be picked up again, and the chat would say the bot is going
// on while nobody asked for it. Ending the takeover takes that path away.
//
// DesktopUser may be empty (queued stop has no steer request): the bot's own
// desktop user is resolved from the record so queue and live stop share one
// cleanup path.
func (s *Service) releaseStoppedDesktop(ctx context.Context, in desktopSteerRequest) {
	if s == nil {
		return
	}
	botID := strings.TrimSpace(in.BotID)
	if botID == "" {
		return
	}
	desktopUser := strings.TrimSpace(in.DesktopUser)
	if bot, ok := s.findOwnedBot(ctx, in.TenantID, strings.TrimSpace(in.UserID), botID); ok {
		if desktopUser == "" {
			desktopUser = desktopUserForBot(in.UserID, bot)
		}
		if err := s.endDesktopTakeover(ctx, in.TenantID, desktopUser, bot); err != nil {
			log.Printf("[bot-desktop] stop: end takeover for %s: %v", botID, err)
		}
	}
	s.releaseDesktopKeyboard(in.TenantID, desktopUser, botID)
}

func briefHas(running []desktopRunBrief, runID string) bool {
	for _, r := range running {
		if r.RunID == runID {
			return true
		}
	}
	return false
}

// srvHasRunningRun checks MaClawSrv's live runs when /bot-intake named a
// run_id that is not in Hub's local desktopAdmits (e.g. a timer/schedule run
// or a run that survived a Hub restart). Only called on the rare mismatch path.
func (s *Service) srvHasRunningRun(ctx context.Context, in desktopSteerRequest, runID string) bool {
	if s == nil || strings.TrimSpace(in.InstanceID) == "" || strings.TrimSpace(runID) == "" {
		return false
	}
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := s.srvRunningRuns(qctx, in.TenantID, in.UserID, in.InstanceID, in.NodeID)
	if err != nil {
		return false
	}
	for _, r := range rows {
		if strings.TrimSpace(r.ID) != runID {
			continue
		}
		if owner := strings.TrimSpace(r.Metadata["bot_id"]); owner != "" && owner != strings.TrimSpace(in.BotID) {
			continue
		}
		return true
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
func desktopFallbackIntakeWithPending(in desktopSteerRequest, running []desktopRunBrief, reason string, _ *desktopPendingAnswer) desktopIntake {
	// Structural routing only when the LLM classifier is unreachable — never
	// guess intent from language-specific keyword tables, and never blindly
	// open a task on phase="execute" (ordinary chat/status messages carry
	// phase="execute" on the wire).
	//
	// 1. An explicit answer to a question the bot asked carries AskRun.
	askRun := strings.TrimSpace(in.AskRun)
	if askRun != "" && briefHas(running, askRun) {
		return desktopIntake{Kind: "continue", RunID: askRun, Instruction: "", Pace: "direct", Phase: "execute", Reason: desktopIntakeReasonAnswer}
	}
	// 2. Otherwise fail safe as a non-task discussion so unreachable intake
	// never launches an unverified desktop task out of chat or a status query
	// in any language.
	line := desktopUndecidedReply(in.Lang, in.Content)
	return desktopIntake{Kind: "discuss", Ack: line, Told: line, Pace: "reply", Phase: "execute", Reason: reason, Undecided: true}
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
		// Write back to caller's pointers so subsequent route/deliver steps
		// reuse the same token without an extra auth round-trip.
		if in.TokenRec != nil && in.Token != nil {
			*in.TokenRec = fresh
			*in.Token = tk
			rec = in.TokenRec
			token = in.Token
		} else {
			rec = &fresh
			token = &tk
		}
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
	if lang := desktopIntakeLang(in); lang != "" {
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
			// A legacy server (404, no /bot-intake route) or gateway outage
			// (502/503/504) forwards to the direct message path (preserving
			// explicit AskRun routing) so legacy servers work and genuine
			// upstream outages surface instead of being swallowed as chat.
			// A 500 inside /bot-intake itself fails safe via structural
			// fallback so casual chat never opens a bogus desktop task.
			switch statusErr.Status {
			case http.StatusNotFound, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				if askRun := strings.TrimSpace(in.AskRun); askRun != "" && briefHas(running, askRun) {
					return desktopIntake{Kind: "continue", RunID: askRun, Instruction: "", Pace: "direct", Phase: "execute", Reason: desktopIntakeReasonAnswer}, nil
				}
				return desktopIntake{Kind: "new", Instruction: strings.TrimSpace(in.Content), Pace: "direct", Phase: "execute", Reason: "no decision"}, nil
			}
		}
		// Timeout, 5xx, or transport error: settle via structural rules only.
		return desktopFallbackIntakeWithPending(in, running, reason, nil), nil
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
	var han, kana, hangul, cyrillic, arabic, latin int
	for _, r := range text {
		switch {
		case (r >= 0x3040 && r <= 0x30ff) || (r >= 0x31f0 && r <= 0x31ff):
			kana++
		case (r >= 0xac00 && r <= 0xd7af) || (r >= 0x1100 && r <= 0x11ff) || (r >= 0x3130 && r <= 0x318f):
			hangul++
		case r >= 0x0400 && r <= 0x04ff:
			cyrillic++
		case r >= 0x0600 && r <= 0x06ff:
			arabic++
		case r >= 0x4e00 && r <= 0x9fff:
			han++
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin++
		}
	}
	// Check Japanese kana before Han so Japanese sentences containing Kanji
	// are never mislabelled as Chinese.
	if kana > 0 {
		return "ja"
	}
	if hangul > 0 {
		return "ko"
	}
	if han > 0 {
		return "zh-Hans"
	}
	if cyrillic > 0 {
		return "ru"
	}
	if arabic > 0 {
		return "ar"
	}
	if latin > 0 {
		return "en"
	}
	return ""
}

// detectDesktopIntakeLangHint returns a language hint for the LLM intake
// prompt ONLY when the script unambiguously identifies the language (Japanese
// Kana, Korean Hangul, Chinese Han). Latin/Cyrillic/Arabic scripts are shared
// across many languages (French, German, Spanish, English, Ukrainian, Persian,
// etc.), so returning "" lets the LLM match the user's exact message language
// instead of forcing English.
func detectDesktopIntakeLangHint(text string) string {
	lang := detectDesktopMessageLang(text)
	switch lang {
	case "ja", "ko", "zh-Hans":
		return lang
	default:
		return ""
	}
}

// The canned fallback replies. Each one picks its wording by the operator's
// interface tag first and the message script second, so an English
// interface with a Chinese 继续 in the composer still reads English, and a
// Traditional interface reads Traditional. The shared desktopbot canonicals
// keep hub's fallback and srv's intake on one wording for the same message.

func desktopScheduleUpdatedReply(lang, content string) string {
	return desktopbot.HostPickForContent(lang, content,
		"已按要求更新定时任务。",
		"已按要求更新定時任務。",
		"Schedule updated.")
}

func desktopSupplementReply(lang, content string) string {
	return desktopbot.HostPickForContent(lang, content,
		"已按你的补充更新正在进行的任务。",
		"已按你的補充更新正在進行的任務。",
		"Got it — I've updated the running task.")
}

func desktopHeldReply(lang, content string) string {
	return desktopbot.HostPickForContent(lang, content, desktopHeldAck, desktopHeldAckHant,
		"You still have keyboard control of this desktop. Hand it back when you're ready and I'll run this next.")
}

func desktopSmallTalkFallbackReply(lang, content string) string {
	return desktopbot.SmallTalkReplyForLang(lang, content, "")
}

func desktopAskFallbackReply(lang, content string) string {
	return desktopbot.AskFallbackReplyForLang(lang, content)
}

func desktopStoppedReply(lang, content string) string {
	return desktopbot.HostPickForContent(lang, content, desktopStoppedAck, desktopStoppedAckHant, "Stopped.")
}

func desktopPausedReply(lang, content string) string {
	return desktopbot.HostPickForContent(lang, content, desktopPausedAck, desktopPausedAckHant, "Paused.")
}

func desktopContinuedReply(lang, content string) string {
	return desktopbot.HostPickForContent(lang, content,
		"好的，继续处理。",
		"好的，繼續處理。",
		"Got it, continuing.")
}

func desktopNothingRunningReply(lang, content string) string {
	return desktopbot.NothingRunningReplyForLang(lang, content)
}

func desktopUndecidedReply(lang, content string) string {
	return desktopbot.UndecidedChatReplyForLang(lang, content)
}

func desktopStatusFallbackReply(lang, content string) string {
	return desktopbot.HostPickForContent(lang, content,
		desktopbot.StatusQuestionReply(),
		"現在還沒有正在進行的任務，可以直接說要做什麼。",
		"I couldn't read the task status right now. No new task was started.")
}

func desktopPauseUnsupportedReply(lang, content string) string {
	return desktopbot.HostPickForContent(lang, content,
		"当前服务暂不支持暂停运行中的任务；如果需要中止，请告诉我停止。",
		"當前服務暫不支援暫停執行中的任務；如果需要中止，請告訴我停止。",
		"Pausing a running task is not supported on this service right now; tell me to stop if you want to cancel it.")
}

func desktopResumeFailedReply(lang, content string) string {
	return desktopbot.HostPickForContent(lang, content,
		"未能恢复该任务，请稍后重试或重新下达指令。",
		"未能恢復該任務，請稍後重試或重新下達指令。",
		"Could not resume that task. Please try again or resend the instruction.")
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
			Role      string `json:"role"`
			Content   string `json:"content"`
			Deleted   bool   `json:"deleted"`
			Retracted bool   `json:"retracted"`
		}
		if json.Unmarshal(entry.Data, &msg) != nil || msg.Deleted || msg.Retracted {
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
		content := clipEarlierDesktopLine(msg.content)
		lines = append(lines, who+": "+content)
	}
	if len(lines) > 8 {
		lines = lines[len(lines)-8:]
	}
	return lines
}

// clipEarlierDesktopLine keeps both the opening topic and the closing question
// of long messages so a follow-up question at the end of a progress report is
// never chopped off before Intake sees it.
func clipEarlierDesktopLine(s string) string {
	const (
		maxRunes  = 300
		headRunes = 130
		tailRunes = 165
	)
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return string(rs[:headRunes]) + " … " + string(rs[len(rs)-tailRunes:])
}
