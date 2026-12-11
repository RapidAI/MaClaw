package main

import (
	"context"
	"errors"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/botlog"
)

// A turn that did not start from HTTP (a background job's watch turn, a
// timer wakeup, the bot's own improvement round) still ends with the same
// three facts an HTTP turn leaves: one receipt the person can read, one
// ledger entry for the run, and one trace line that names the run.
//
// The receipt is not a second implementation: this file calls the one the
// HTTP path uses (desktopEnsureReceipt, persistDesktopReceipt,
// storeDesktopTurnResult). What lives here is the decision of when a
// non-HTTP turn calls it, and under which ledger kind.

// The ledger kinds of a finished non-HTTP turn. They sit beside the
// receipt's own "run_end" entry: that one says the turn ended, this one says
// which kind of turn it was.
const (
	desktopTurnSettleKindRun     = "run_finished"
	desktopTurnSettleKindLongJob = "longjob_finished"
	desktopTurnSettleKindWakeup  = "wakeup_finished"
	desktopTurnSettleKindImprove = "improve_finished"
)

// desktopTurnSettled remembers the runs this process already settled. One
// run, one receipt, one ledger entry, one trace: a repeated finish (a
// retry, a poll that sees the run twice, a watchdog that fires again) must
// not add a second one.
var desktopTurnSettled sync.Map // run id -> ledger kind

// desktopTurnSettleScope is the scope of a non-HTTP turn: the tenant, the
// user and the instance the turn ran for.
func desktopTurnSettleScope(tenantID, userID, instanceID string) agentruntime.Scope {
	return agentruntime.Scope{
		TenantID:   strings.TrimSpace(tenantID),
		UserID:     strings.TrimSpace(userID),
		InstanceID: strings.TrimSpace(instanceID),
	}
}

// desktopTurnSettleBotID is the bot whose log carries the trace. A turn
// without a bot id has no log file to write to, so the instance's own bot is
// the fallback.
func desktopTurnSettleBotID(instanceID, botID string) string {
	if id := strings.TrimSpace(botID); id != "" {
		return id
	}
	return strings.TrimSpace(desktopBotOfInstance(instanceID))
}

// desktopTurnSettleRunBotID is the bot of a run that was watched rather than
// sent: the run keeps the bot id it was stamped with.
func desktopTurnSettleRunBotID(run *agentservice.Run, instanceID string) string {
	if run != nil && run.Metadata != nil {
		if id := strings.TrimSpace(run.Metadata["bot_id"]); id != "" {
			return id
		}
	}
	return desktopTurnSettleBotID(instanceID, "")
}

// desktopTurnSettleFinishHook is the finish slot of a non-HTTP turn. The
// service calls it when the turn ends, with the run, the assistant message
// and the error, so the turn ends with the same three facts an HTTP turn
// leaves.
func desktopTurnSettleFinishHook(svc *agentservice.Service, scope agentruntime.Scope, botID, kind string, noDesktop bool) func(context.Context, *agentservice.Run, *agentservice.Message, error) {
	return func(ctx context.Context, run *agentservice.Run, msg *agentservice.Message, runErr error) {
		if run != nil {
			// The service marked this run's receipt as in flight when the
			// turn was admitted (a turn with a finish slot has one). The
			// receipt write below is what finalizes it.
			defer agentservice.ClearRunReceiptInFlight(run.ID)
		}
		desktopTurnSettleFinish(ctx, svc, scope, botID, kind, run, msg, runErr, noDesktop)
	}
}

// desktopTurnSettleFinish ends a turn that did not come from HTTP. It does
// what the HTTP path does at the end of a turn, in the same order: the flags
// this run owns are taken, the receipt is the one the HTTP path writes, the
// result is stored, the ledger gets one entry for the run, and the trace
// line is written.
//
// One run settles once. A repeated finish finds the run already settled and
// returns without a second receipt, a second ledger entry or a second trace.
func desktopTurnSettleFinish(ctx context.Context, svc *agentservice.Service, scope agentruntime.Scope, botID, kind string, run *agentservice.Run, msg *agentservice.Message, runErr error, noDesktop bool) {
	if run == nil {
		return
	}
	runID := strings.TrimSpace(run.ID)
	if runID == "" {
		return
	}
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = desktopTurnSettleKindRun
	}
	if !desktopTurnSettleClaim(runID, kind, scope) {
		return
	}
	// A reply that asks the person to take the desktop over raises the
	// flag this run owns, exactly like an HTTP turn.
	if runErr == nil && msg != nil && !noDesktop {
		noteDesktopReplyHandoff(scope.TenantID, scope.UserID, scope.InstanceID, msg.Content, runID)
	}
	// The flags belong to the run that set them: a takeover raised by this
	// turn is carried by this turn's receipt, and a flag another run owns
	// stays where it is.
	handoff, attention := takeDesktopTurn(scope.TenantID, scope.UserID, scope.InstanceID, runID)
	// A failed turn keeps one result: the receipt revises the message the
	// service already stored for it.
	if runErr != nil && msg == nil {
		msg = desktopFailedRunMessage(svc, scope.TenantID, scope.UserID, run)
	}
	// A reply that hands the desktop to a person carries the wall itself:
	// the phone renders the screenshot with a takeover button instead of
	// an answer field. The HTTP path attaches it in its finish hook; these
	// turns have no such hook, so the picture is attached here.
	if attention != "" && msg != nil && run != nil && !noDesktop {
		desktopAttachHandoffShot(msg, run.ID)
	}
	receipt := desktopEnsureReceipt(scope, run, msg, runErr, handoff, noDesktop)
	// A timer's round speaks in the model's own words: the receipt above
	// measured what the run reached, and this writes the sentence the person
	// reads from that measurement and from the draft the run left.
	if receipt != nil {
		desktopScheduleReplyRewrite(ctx, svc, scope, run, receipt)
		// The timer's round writes its own sentence after the receipt, so
		// the guards run again on it: the silent token and the model's own
		// notes must not reach the person here either.
		desktopApplyDeliveryGuards(run.ID, receipt)
	}
	// A reply that repeats, word for word, the message the person read just
	// before says nothing new the second time.
	if receipt != nil {
		desktopTurnSettleSilenceRepeat(ctx, svc, scope, run, receipt)
	}
	// The receipt composition can raise a person-blocker takeover, and that
	// happens after the drain above. Take the flags this run raised now, so
	// they do not stay behind for the next run, and put the wall's picture
	// on the receipt the person will read.
	if escalated, escalatedAttention := takeDesktopTurn(scope.TenantID, scope.UserID, scope.InstanceID, runID); escalatedAttention != "" {
		handoff = handoff || escalated
		attention = escalatedAttention
		if receipt != nil && run != nil && !noDesktop {
			desktopAttachHandoffShot(receipt, run.ID)
		}
	}
	persistErr := persistDesktopReceipt(svc, run, receipt)
	if persistErr != nil {
		log.Printf("[desktop-turn-settle] run persist failed: %v", persistErr)
		storeDesktopTurnFailure(run, persistErr)
	} else {
		storeDesktopTurnResult(run, receipt, handoff, attention)
	}
	status := string(run.Status)
	outcome := ""
	if receipt != nil && receipt.Metadata != nil {
		outcome = strings.TrimSpace(receipt.Metadata[agentservice.TaskOutcomeKey])
	}
	textLen := 0
	if receipt != nil {
		textLen = len(receipt.Content)
	}
	detail := status
	if outcome != "" {
		detail += " outcome=" + outcome
	}
	if summary := desktopTurnSettleSummary(receipt); summary != "" {
		detail += " text=" + summary
	}
	if persistErr == nil {
		// The ledger entry is written only for a turn whose result is
		// readable: an entry without a receipt would claim a result nobody
		// can read.
		desktopLedgerAdd(desktopLedgerKey(scope), desktopLedgerEntry{Kind: kind, Run: runID, Detail: detail})
	} else {
		detail += " receipt_failed"
	}
	// The trace is written for a failed turn too: a turn that ended badly
	// is the one an operator looks for afterwards.
	botlog.Write(botID, "srv.desktop_finish", runErr,
		"instance", scope.InstanceID,
		"run", runID,
		"status", status,
		"text_len", strconv.Itoa(textLen),
		"images", "0",
		"files", "0",
		"handoff", strconv.FormatBool(handoff),
		"attention", attention,
		"origin", kind,
	)
}

// desktopTurnSettleClaim reports whether this run still owes its settle. The
// in-process mark stops a repeated finish; the ledger stops a settle that a
// restarted process would repeat.
func desktopTurnSettleClaim(runID, kind string, scope agentruntime.Scope) bool {
	if _, loaded := desktopTurnSettled.LoadOrStore(runID, kind); loaded {
		return false
	}
	key := desktopLedgerKey(scope)
	if key == "" {
		return true
	}
	for _, entry := range desktopLedgerEntries(key) {
		if entry.Run == runID && entry.Kind == kind {
			return false
		}
	}
	return true
}

// desktopTurnSettleSummary is the short result the ledger entry carries.
func desktopTurnSettleSummary(msg *agentservice.Message) string {
	if msg == nil {
		return ""
	}
	text := strings.Join(strings.Fields(strings.ReplaceAll(msg.Content, "\n", " ")), " ")
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > 120 {
		return string(runes[:120]) + "…"
	}
	return text
}

// desktopTurnSettleRunEnded reports whether a run is no longer running.
func desktopTurnSettleRunEnded(run *agentservice.Run) bool {
	if run == nil {
		return false
	}
	return run.Status != agentservice.RunStatusRunning
}

// desktopTurnSettleRunError is the failure of a run that ended badly. A
// cancelled run is answered by the stop itself, so it is not a failure.
func desktopTurnSettleRunError(run *agentservice.Run) error {
	if run == nil {
		return nil
	}
	switch run.Status {
	case agentservice.RunStatusFailed:
		if text := strings.TrimSpace(run.Error); text != "" {
			return errors.New(text)
		}
		return errors.New("run failed")
	case agentservice.RunStatusInterrupted:
		if text := strings.TrimSpace(run.Error); text != "" {
			return errors.New(text)
		}
		return errors.New("run interrupted")
	}
	return nil
}

// The improvement round is started by the shared sender
// (desktopRunContinueSend), which lives in a file this task may not change,
// so that round has no finish slot. The round's run id is read from the map
// the sender fills, and the round is watched here instead.
var (
	desktopTurnSettleImproveEvery = 10 * time.Second
	desktopTurnSettleImproveMax   = 45 * time.Minute
)

// desktopTurnSettleContinueSend starts the bot's own improvement round and
// settles it once it ends.
func desktopTurnSettleContinueSend(ctx context.Context, svc *agentservice.Service, p agentservice.Principal, instanceID, sessionID, parentRunID, status, blocker, plan string) error {
	before := desktopTurnSettleContinueRuns()
	err := desktopRunContinueSend(ctx, svc, p, instanceID, sessionID, parentRunID, status, blocker, plan)
	if err != nil {
		return err
	}
	child := ""
	for id := range desktopTurnSettleContinueRuns() {
		if _, had := before[id]; !had {
			child = id
			break
		}
	}
	if child == "" {
		return nil
	}
	go desktopTurnSettleWatchImprove(context.Background(), svc, p, instanceID, sessionID, child)
	return nil
}

// desktopTurnSettleContinueRuns are the improvement rounds started so far.
func desktopTurnSettleContinueRuns() map[string]bool {
	out := map[string]bool{}
	desktopContinueTried.Range(func(key, _ any) bool {
		if id, ok := key.(string); ok && id != "" {
			out[id] = true
		}
		return true
	})
	return out
}

// desktopTurnSettleWatchImprove waits for the improvement round to end and
// settles it: one receipt, one ledger entry, one trace for that run.
func desktopTurnSettleWatchImprove(ctx context.Context, svc *agentservice.Service, p agentservice.Principal, instanceID, sessionID, runID string) {
	if svc == nil || strings.TrimSpace(runID) == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, desktopTurnSettleImproveMax)
	defer cancel()
	scope := desktopTurnSettleScope(p.TenantID, p.UserID, instanceID)
	for {
		run, err := svc.GetRun(ctx, p, instanceID, runID)
		if err == nil && run != nil && desktopTurnSettleRunEnded(run) {
			botID := desktopTurnSettleRunBotID(run, instanceID)
			msg, msgErr := svc.GetMessage(ctx, p, instanceID, sessionID, run.AssistantMessageID)
			if msgErr == nil && msg != nil {
				desktopTurnSettleFinish(ctx, svc, scope, botID, desktopTurnSettleKindImprove, run, msg, nil, false)
				return
			}
			if strings.TrimSpace(run.AssistantMessageID) == "" {
				// A turn that broke has no stored reply: the receipt is
				// written from the run itself.
				desktopTurnSettleFinish(ctx, svc, scope, botID, desktopTurnSettleKindImprove, run, nil, desktopTurnSettleRunError(run), false)
				return
			}
		}
		select {
		case <-ctx.Done():
			log.Printf("[desktop-turn-settle] improve run %s did not end in time", runID)
			return
		case <-time.After(desktopTurnSettleImproveEvery):
		}
	}
}
