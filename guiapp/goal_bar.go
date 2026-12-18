package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/goal"
)

// Session goal bar. The chat checklist stays in the transcript. This API only
// drives the bar above the composer: pause, continue after any stop, or
// delete. A completed goal is hidden. Any other remaining goal stays visible
// until the user deletes it or the goal succeeds.

func (a *App) sessionGoalStore() *goal.Store {
	if a == nil || a.goalContinuation == nil {
		return nil
	}
	return a.goalContinuation.store
}

// goalBarCandidateIDs lists the store keys for one chat session.
// The composer asks with desktop-user:F:/bird2. Windows stores that same
// project as desktop-user:F:\bird2, and the drive letter may differ in case.
// Only separator and drive-letter spelling change. Path cleaning is not
// applied: F:/bird2/../other must not address the goal for F:/other.
func goalBarCandidateIDs(sessionKey string) []string {
	sessionKey = strings.TrimSpace(sessionKey)
	if sessionKey == "" {
		return nil
	}
	seen := map[string]struct{}{}
	ids := make([]string, 0, 4)
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	add(sessionKey)
	flipped := flipProjectSessionSlashes(sessionKey)
	add(flipped)
	add(upperDriveSessionKey(sessionKey))
	add(upperDriveSessionKey(flipped))
	return ids
}

func flipProjectSessionSlashes(sessionKey string) string {
	sessionKey = strings.TrimSpace(sessionKey)
	prefix := desktopUserID + ":"
	if !strings.HasPrefix(sessionKey, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(sessionKey, prefix)
	if strings.HasPrefix(rest, "expert:") || strings.HasPrefix(rest, "acp:") || strings.HasPrefix(rest, "task:") {
		return ""
	}
	switch {
	case strings.Contains(rest, "\\"):
		return prefix + strings.ReplaceAll(rest, "\\", "/")
	case strings.Contains(rest, "/"):
		return prefix + strings.ReplaceAll(rest, "/", "\\")
	default:
		return ""
	}
}

func upperDriveSessionKey(sessionKey string) string {
	sessionKey = strings.TrimSpace(sessionKey)
	prefix := desktopUserID + ":"
	if !strings.HasPrefix(sessionKey, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(sessionKey, prefix)
	if len(rest) < 2 || rest[1] != ':' || rest[0] < 'a' || rest[0] > 'z' {
		return ""
	}
	return prefix + strings.ToUpper(rest[:1]) + rest[1:]
}

// goalBarHit is the row a composer session addresses. The continuation store
// wins when it has any row. A handler-only row still shows the bar.
type goalBarHit struct {
	id    string
	store *goal.Store
	goal  *goal.Goal
}

func (a *App) goalBarStores() []*goal.Store {
	if a == nil {
		return nil
	}
	var stores []*goal.Store
	if store := a.sessionGoalStore(); store != nil {
		stores = append(stores, store)
	}
	if a.imHandler != nil && a.imHandler.goalStore != nil {
		same := false
		for _, store := range stores {
			if store == a.imHandler.goalStore {
				same = true
				break
			}
		}
		if !same {
			stores = append(stores, a.imHandler.goalStore)
		}
	}
	return stores
}

// goalBarHit resolves one composer session to the row the bar should drive.
// Slash and drive spellings share a session, and one store can hold both.
// An active row wins inside that store, then any other unfinished row, then
// a completed row. The same rank keeps the later update, so pausing the live
// row does not fall through to an older twin. The next store is used only
// when this store has none of those rows.
func (a *App) goalBarHit(sessionKey string) goalBarHit {
	ids := goalBarCandidateIDs(sessionKey)
	for _, store := range a.goalBarStores() {
		var best goalBarHit
		for _, id := range ids {
			g := store.Get(id)
			if g == nil {
				continue
			}
			next := goalBarHit{id: id, store: store, goal: g}
			if goalBarPrefer(next, best) {
				best = next
			}
		}
		if best.goal != nil {
			return best
		}
	}
	return goalBarHit{}
}

// goalBarPrefer reports whether next replaces current. Active outranks a
// paused or failed twin. A finished row loses to both.
func goalBarPrefer(next, current goalBarHit) bool {
	if current.goal == nil {
		return next.goal != nil
	}
	if next.goal == nil {
		return false
	}
	nextRank, currentRank := goalBarLiveRank(next.goal), goalBarLiveRank(current.goal)
	if nextRank != currentRank {
		return nextRank > currentRank
	}
	return next.goal.UpdatedAt.After(current.goal.UpdatedAt)
}

func goalBarLiveRank(g *goal.Goal) int {
	if g == nil {
		return 0
	}
	switch g.Status {
	case goal.StatusActive:
		return 3
	case goal.StatusComplete:
		return 1
	default:
		return 2
	}
}

// cancelGoalBarTimers stops a continuation armed under either slash spelling.
// CancelPending also drops a spent plan-miss. Pause and delete want that.
// Continue does not: it uses cancelOtherGoalBarTimers so the chosen row keeps
// the one correction it has already spent.
func (a *App) cancelGoalBarTimers(ids ...string) {
	if a == nil || a.goalContinuation == nil {
		return
	}
	seen := map[string]struct{}{}
	for _, id := range ids {
		for _, candidate := range goalBarCandidateIDs(id) {
			if _, ok := seen[candidate]; ok {
				continue
			}
			seen[candidate] = struct{}{}
			a.goalContinuation.CancelPending(candidate)
		}
	}
}

// eachSameGoal applies one mutation to every store row with this goal id.
// Slash and drive spellings share a session, but an older twin with a
// different goal id is left alone.
func (a *App) eachSameGoal(hit goalBarHit, fn func(store *goal.Store, userID string, g *goal.Goal)) {
	if a == nil || hit.goal == nil || strings.TrimSpace(hit.goal.GoalID) == "" || fn == nil {
		return
	}
	goalID := hit.goal.GoalID
	type rowKey struct {
		store *goal.Store
		id    string
	}
	seen := map[rowKey]struct{}{}
	for _, store := range a.goalBarStores() {
		if store == nil {
			continue
		}
		for _, id := range goalBarCandidateIDs(hit.id) {
			key := rowKey{store, id}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			row := store.Get(id)
			if row == nil || row.GoalID != goalID {
				continue
			}
			fn(store, id, row)
		}
	}
}

// freshPendingAskUserAny reports a waiting question under any spelling of
// this session. The goal row and ask_user state can use different slash or
// drive-letter spellings of the same desktop project.
func (h *IMMessageHandler) freshPendingAskUserAny(userID string) bool {
	if h == nil {
		return false
	}
	for _, id := range goalBarCandidateIDs(userID) {
		if h.freshPendingAskUser(id) {
			return true
		}
	}
	return false
}

// deletePendingAskUserAny releases a waiting question under every spelling of
// this session, so an edited or continued goal cannot leave its twin owning
// the next user message.
func (h *IMMessageHandler) deletePendingAskUserAny(userID string) {
	if h == nil {
		return
	}
	ids := goalBarCandidateIDs(userID)
	if len(ids) == 0 {
		ids = []string{strings.TrimSpace(userID)}
	}
	if store := h.ensurePendingReplyStore(); store != nil {
		h.syncPendingReplyStore(store)
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := h.pendingAskUser.Load(id); !ok {
			continue
		}
		h.deletePendingAskUser(id)
	}
}

// goalBarAnyTurnBlocksContinuation reports any spelling of this session still
// owning a live loop, an in-flight turn, or a pending foreground message.
func (h *IMMessageHandler) goalBarAnyTurnBlocksContinuation(userID string) bool {
	if h == nil {
		return false
	}
	for _, id := range goalBarCandidateIDs(userID) {
		if h.ownerTurnBlocksContinuation(id) {
			return true
		}
	}
	return false
}

// stopGoalBarLoops stops the turn that is carrying this goal.
// It does not fence the next chat message. Pause and delete use it so the
// goal's own continuation does not keep running after the bar has changed
// state. A desktop or chat turn that only shares the session is left running.
func (a *App) stopGoalBarLoops(userID string) {
	if a == nil || a.imHandler == nil {
		return
	}
	for _, id := range goalBarCandidateIDs(userID) {
		a.imHandler.stopGoalBarLoop(id)
	}
}

// turnCarriesGoal reports that this loop is the goal's own continuation.
// An untagged loop is that turn: the bar publishes one without a platform.
// A tagged desktop, weixin, or coding loop is the person's turn unless its
// text is the host continuation contract.
func turnCarriesGoal(ctx *LoopContext, taskText string) bool {
	if ctx == nil {
		return false
	}
	platform := strings.TrimSpace(ctx.Platform)
	if goalContinuationTurn(taskText, platform) {
		return true
	}
	return platform == ""
}

// stopThisTurnForGoal reports that pause or delete should stop this turn.
// A published goal continuation is that turn. So is an unpublished host
// continuation. A person's own message is not, even when it already holds
// the session and has not published a loop. Empty text keeps the bar's
// generation silence: the turn cleared its text, and pause must still quiet
// that generation.
func stopThisTurnForGoal(ctx *LoopContext, taskText string) bool {
	if ctx != nil {
		return turnCarriesGoal(ctx, taskText)
	}
	if strings.TrimSpace(taskText) == "" {
		return true
	}
	return goalContinuationTurn(taskText, "")
}

func (h *IMMessageHandler) stopGoalBarLoop(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	ctx, taskText, _ := h.loopContextForCancel(userID)
	if !stopThisTurnForGoal(ctx, taskText) {
		// This is the person's turn. Leave its steer and question in place,
		// and do not cancel it when it publishes. A question the previous
		// generation is still classifying must not land after the goal stops.
		// The continuation may already have passed cooldown. Invalidate that
		// admit so it does not start beside this turn.
		h.noteGoalBarNoQuestionBeforeCurrent(userID)
		if h.app != nil && h.app.goalContinuation != nil {
			h.app.goalContinuation.revokeContinuationAdmit(userID)
		}
		return
	}
	h.cancelSessionRoundContinuation(userID)
	if ctx != nil && !ctx.IsCancelled() {
		if h.app != nil && h.app.goalContinuation != nil {
			h.app.goalContinuation.noteGoalBarHold(userID)
		}
		ctx.MarkUserCancel()
		ctx.CancelWithSource("goal_bar.stop")
	} else if strings.TrimSpace(taskText) != "" {
		// The turn holds the session but has not published a loop yet.
		// Mark that generation. The turn cancels itself when it builds the
		// loop. The next message is a newer generation and is not fenced.
		h.noteGoalBarStopPending(userID)
	}
	// The generation in flight, or the one that just finished and has not been
	// replaced, must not publish a question after this stop. Note it before
	// dropping the question, so a late commit cannot write the question back.
	// A later message uses a newer generation. This is not a chat fence, and
	// it is not the one-shot unpublished-turn stop.
	h.noteGoalBarNoQuestion(userID)
	// A continuation may already have passed the cooldown check and not yet
	// entered the session. Bump its admit generation so that turn does not
	// start. Continue does not come here, so the next fire can admit again.
	if h.app != nil && h.app.goalContinuation != nil {
		h.app.goalContinuation.revokeContinuationAdmit(userID)
	}
	// The stopped turn does not run another iteration. A steer queued for it,
	// including one still waiting for publish, would be read by the next chat
	// message. The goal row already holds the command the next continuation
	// reads. This does not fence that message.
	h.pendingInjection.Delete(userID)
	h.dropGoalCommandSteer(userID)
	// A question must not keep owning the next message after the goal stops.
	// Every spelling of the session: the question card may be stored under the
	// twin path form, and a fresh card under the other spelling keeps owning
	// the next message exactly like the exact-key leak this series fixes.
	h.deletePendingAskUserAny(userID)
}

// noteGoalBarNoQuestion records the foreground generation a bar stop silences.
// A generation of zero means this session has no turn to silence. The mark
// stays until a newer one replaces it. Continue does not clear it.
func (h *IMMessageHandler) noteGoalBarNoQuestion(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	gen := h.pendingForegroundGen(userID)
	if userID == "" || gen == 0 {
		return
	}
	h.noteGoalBarQuestionCeiling(userID, gen)
}

// noteGoalBarNoQuestionBeforeCurrent silences every generation older than the
// one holding the session. The current generation is the person's message, so
// pause does not quiet it. The ceiling never moves backward.
func (h *IMMessageHandler) noteGoalBarNoQuestionBeforeCurrent(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	gen := h.pendingForegroundGen(userID)
	if userID == "" || gen <= 1 {
		return
	}
	h.noteGoalBarQuestionCeiling(userID, gen-1)
}

func (h *IMMessageHandler) noteGoalBarQuestionCeiling(userID string, gen uint64) {
	if h == nil || userID == "" || gen == 0 {
		return
	}
	h.goalBarQuestionMu.Lock()
	if raw, ok := h.goalBarNoQuestionGen.Load(userID); ok {
		if prev, _ := raw.(uint64); prev >= gen {
			h.goalBarQuestionMu.Unlock()
			return
		}
	}
	h.goalBarNoQuestionGen.Store(userID, gen)
	h.goalBarQuestionMu.Unlock()
}

// goalBarTurnMustNotAsk reports that this foreground generation belongs to
// a turn the bar already stopped. The caller holds goalBarQuestionMu when
// the result decides a write. An unmatched newer generation may ask.
func (h *IMMessageHandler) goalBarTurnMustNotAsk(userID string, gen uint64) bool {
	if h == nil || gen == 0 {
		return false
	}
	raw, ok := h.goalBarNoQuestionGen.Load(strings.TrimSpace(userID))
	if !ok {
		return false
	}
	stopped, _ := raw.(uint64)
	if stopped == 0 {
		return false
	}
	return gen <= stopped
}

// goalBarQuestionBlocked is the locked form of goalBarTurnMustNotAsk.
func (h *IMMessageHandler) goalBarQuestionBlocked(userID string, gen uint64) bool {
	if h == nil {
		return false
	}
	h.goalBarQuestionMu.Lock()
	defer h.goalBarQuestionMu.Unlock()
	return h.goalBarTurnMustNotAsk(userID, gen)
}

// forgetPendingUserReply drops a prose question unless this generation was
// stopped. A stopped turn must not erase a question the goal engine kept.
func (h *IMMessageHandler) forgetPendingUserReply(userID string, turnGen uint64) {
	if h == nil {
		return
	}
	h.goalBarQuestionMu.Lock()
	defer h.goalBarQuestionMu.Unlock()
	if h.goalBarTurnMustNotAsk(userID, turnGen) {
		return
	}
	h.deletePendingUserReply(userID)
}

// rememberPendingUserReply stores a prose question unless this generation
// was stopped. The mark and the store share one lock.
func (h *IMMessageHandler) rememberPendingUserReply(userID string, turnGen uint64, state *pendingUserReplyState) bool {
	if h == nil || state == nil {
		return false
	}
	h.goalBarQuestionMu.Lock()
	defer h.goalBarQuestionMu.Unlock()
	if h.goalBarTurnMustNotAsk(userID, turnGen) {
		return false
	}
	h.storePendingUserReply(userID, state)
	return true
}

// noteGoalBarStopPending marks the foreground generation that is waiting to
// publish a loop. A generation of zero means there is nothing to stop.
func (h *IMMessageHandler) noteGoalBarStopPending(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	gen := h.pendingForegroundGen(userID)
	if userID == "" || gen == 0 {
		return
	}
	h.goalBarStopGen.Store(userID, gen)
}

// takeGoalBarStop reports that this turn's generation was stopped from the
// goal bar. The mark is one shot. A later message has a newer generation and
// is not stopped. ctx is cancelled when present.
func (h *IMMessageHandler) takeGoalBarStop(userID string, ctx *LoopContext) bool {
	if h == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	raw, ok := h.goalBarStopGen.Load(userID)
	if !ok {
		return false
	}
	stopped, _ := raw.(uint64)
	gen := h.pendingForegroundGen(userID)
	if gen == 0 || stopped != gen {
		if gen != stopped {
			h.goalBarStopGen.Delete(userID)
		}
		return false
	}
	h.goalBarStopGen.Delete(userID)
	if ctx != nil && !ctx.IsCancelled() {
		ctx.MarkUserCancel()
		ctx.CancelWithSource("goal_bar.unpublished_turn_stop")
	}
	return true
}

// steerGoalCommand tells the turn that owns the session about a rewritten
// command. No such turn returns false. The next continuation reads the stored
// command either way.
func (h *IMMessageHandler) steerGoalCommand(userID, objective string) bool {
	if h == nil {
		return false
	}
	objective = strings.TrimSpace(objective)
	if objective == "" {
		return false
	}
	note := "[用户补充] 目标命令已改为：" + objective + "\n请按这个新命令继续。已经完成的步骤不要重做。"
	// The stop fence blocks ordinary supplements. A continued goal is still
	// the live loop, so the rewritten command uses the loop path directly.
	// A turn that holds the session before publish keeps the same note and
	// reads it on the first iteration. An idle session does not: the next
	// continuation reads the stored command, and a chat message must not.
	for _, id := range goalBarCandidateIDs(userID) {
		if h.deliverGoalCommandSteer(id, note) {
			return true
		}
	}
	return false
}

// deliverGoalCommandSteer hands the rewritten command to the turn that owns
// this session. A published loop takes it now. A turn that has not published
// yet keeps it until publish. No such turn returns false.
func (h *IMMessageHandler) deliverGoalCommandSteer(userID, note string) bool {
	if h.acceptLiveLoopSteer(userID, note) {
		return true
	}
	return h.holdGoalCommandSteerForPendingTurn(userID, note)
}

// holdGoalCommandSteerForPendingTurn keeps the command for a turn that has
// the session lock and has not published a loop. A stop mark or a chat fence
// means that turn will not start, so the note is not kept for whoever runs next.
func (h *IMMessageHandler) holdGoalCommandSteerForPendingTurn(userID, note string) bool {
	if h == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	note = strings.TrimSpace(note)
	if userID == "" || note == "" {
		return false
	}
	v, ok := h.sessionLoops.Load(userID)
	if !ok {
		return false
	}
	state := v.(*sessionLoopState)
	state.stateMu.Lock()
	if state.loopCtx != nil {
		state.stateMu.Unlock()
		// Published between the first attempt and this lock.
		return h.acceptLiveLoopSteer(userID, note)
	}
	pending := strings.TrimSpace(state.pendingText)
	gen := state.pendingGen
	stopPending := h.goalBarStopMatches(userID, gen)
	fenced := h.hasCancelledTaskBoundary(userID)
	if pending == "" || stopPending || fenced {
		state.stateMu.Unlock()
		return false
	}
	h.goalBarSteer.Store(userID, note)
	state.stateMu.Unlock()
	return true
}

func (h *IMMessageHandler) goalBarStopMatches(userID string, gen uint64) bool {
	if h == nil || gen == 0 {
		return false
	}
	raw, ok := h.goalBarStopGen.Load(strings.TrimSpace(userID))
	if !ok {
		return false
	}
	stopped, _ := raw.(uint64)
	return stopped == gen
}

// adoptGoalCommandSteer moves a command held for the unpublished turn into
// the injection the first loop iteration reads. Caller publishes the loop
// before this, so a later edit takes the live-loop path instead.
func (h *IMMessageHandler) adoptGoalCommandSteer(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	raw, ok := h.goalBarSteer.LoadAndDelete(userID)
	if !ok {
		return
	}
	text, _ := raw.(string)
	if strings.TrimSpace(text) == "" {
		return
	}
	h.accumulateInjection(userID, text)
}

func (h *IMMessageHandler) dropGoalCommandSteer(userID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return
	}
	h.goalBarSteer.Delete(userID)
}

// cancelOtherGoalBarTimers stops a timer armed under the other spelling.
// The chosen id is left alone. scheduleDelayed already replaces that timer,
// refunds an unsent plan correction, and keeps a correction that already ran.
func (a *App) cancelOtherGoalBarTimers(userID string) {
	if a == nil || a.goalContinuation == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	for _, candidate := range goalBarCandidateIDs(userID) {
		if candidate == "" || candidate == userID {
			continue
		}
		a.goalContinuation.CancelPending(candidate)
	}
}

func goalBarHidden(userID string) map[string]interface{} {
	return map[string]interface{}{
		"visible":            false,
		"user_id":            userID,
		"goal_id":            "",
		"objective":          "",
		"status":             "",
		"phase":              "",
		"turns_used":         0,
		"max_turns":          0,
		"summary":            "",
		"awaiting_user":      false,
		"created_at":         int64(0),
		"stopped_at":         int64(0),
		"clock_hold_seconds": int64(0),
	}
}

func (a *App) goalBarSnapshotIn(store *goal.Store, userID string, g *goal.Goal) map[string]interface{} {
	userID = strings.TrimSpace(userID)
	if store == nil || userID == "" {
		return goalBarHidden(userID)
	}
	if g == nil {
		g = store.Get(userID)
	}
	if g == nil || g.Status == goal.StatusComplete {
		return goalBarHidden(userID)
	}
	awaiting := false
	if a.imHandler != nil {
		awaiting = a.imHandler.freshPendingAskUserAny(userID)
	}
	return map[string]interface{}{
		"visible":            true,
		"user_id":            userID,
		"goal_id":            g.GoalID,
		"objective":          g.Objective,
		"status":             string(g.Status),
		"phase":              string(g.EffectivePhase()),
		"turns_used":         g.TurnsUsed,
		"max_turns":          g.MaxTurns,
		"summary":            g.Summary,
		"awaiting_user":      awaiting,
		"created_at":         goalCreatedUnix(g),
		"stopped_at":         goalStoppedUnix(g),
		"clock_hold_seconds": goalClockHoldSeconds(g),
	}
}

// UpdateSessionGoal rewrites the goal command and puts the goal back to work:
// a paused, failed, or budget-stopped goal resumes through the same continue
// path (including the remote-SSH guard), a goal waiting on a user question
// drops that old question and continues, an active goal with no live or queued
// turn is armed again, and a live turn receives the new command as a steer.
// Steps stay. An empty command is ignored. Deleting the goal is CancelSessionGoal.
func (a *App) UpdateSessionGoal(sessionKey, objective string) map[string]interface{} {
	hit := a.goalBarHit(sessionKey)
	userID, store, g := hit.id, hit.store, hit.goal
	objective = strings.TrimSpace(objective)
	if store == nil || userID == "" || g == nil || objective == "" || g.Status == goal.StatusComplete {
		if store == nil || userID == "" || g == nil {
			return goalBarHidden(strings.TrimSpace(sessionKey))
		}
		return a.goalBarSnapshotIn(store, userID, g)
	}
	previous := strings.TrimSpace(g.Objective)
	if !store.UpdateObjective(userID, g.GoalID, objective) {
		return a.goalBarSnapshotIn(store, userID, g)
	}
	a.eachSameGoal(hit, func(other *goal.Store, id string, row *goal.Goal) {
		if other == store && id == userID {
			return
		}
		other.UpdateObjective(id, row.GoalID, objective)
	})
	updated := store.Get(userID)
	// A decomposed goal already has its checklist and session plan. Rewriting
	// those from the new command would drop the steps. Only a goal that is
	// still a single line mirrors the command into the session plan.
	if updated != nil && a.imHandler != nil &&
		strings.TrimSpace(updated.Understanding) == "" && len(updated.Steps) == 0 {
		a.imHandler.syncCodingWorkbenchSessionPlanFromGoal(userID, objective)
	}
	if previous != objective && a.imHandler != nil {
		a.imHandler.steerGoalCommand(userID, objective)
	}
	if updated != nil && updated.Status != goal.StatusComplete && updated.Status != goal.StatusActive {
		// Saving an edited command is a command to run it. Reuse Continue so
		// the clock, remote-SSH guard, and timer rules are the same.
		return a.ContinueSessionGoal(userID)
	}
	if updated != nil && updated.Status == goal.StatusActive && a.imHandler != nil &&
		!a.imHandler.goalBarAnyTurnBlocksContinuation(userID) {
		if a.imHandler.freshPendingAskUserAny(userID) {
			// Editing replaces the goal that question belonged to. Drop the
			// old waiting question and run the new command through the same
			// Continue path (clock hold, remote-SSH guard, timer rules).
			return a.ContinueSessionGoal(userID)
		}
		// A dead remote must pause before arming: otherwise the edit leaves
		// the bar saying the agent is working and spends a doomed turn at the
		// entry guard. Continue and restart resume share this guard.
		if _, blocked := a.imHandler.pauseGoalForUnarmedRemote(userID); blocked {
			return a.goalBarSnapshotIn(store, userID, store.Get(userID))
		}
		// No live or pending turn took the steer (for example a previous
		// continuation was skipped as a user-stop owned session). Arm one so
		// the running bar cannot sit over an idle agent.
		for _, id := range goalBarCandidateIDs(userID) {
			if _, ok := a.imHandler.currentCancelledTaskFence(id); ok {
				a.imHandler.noteGoalContinuePastUserStop(userID)
				break
			}
		}
		a.imHandler.scheduleGoalContinuationUnlessLive(userID, updated.GoalID)
	}
	if a.goalContinuation != nil && updated != nil {
		a.goalContinuation.emitGoalStateChanged(userID, updated)
	}
	return a.goalBarSnapshotIn(store, userID, updated)
}

// GetSessionGoalBar returns the goal bar for one assistant session.
// An empty snapshot means the bar stays hidden.
// The first read of a goal that was still active when this process started
// arms its continuation. The bar is painted from the persisted row, so it
// already says the goal is running; this is what makes the agent start.
func (a *App) GetSessionGoalBar(sessionKey string) map[string]interface{} {
	a.resumeVisibleGoalAfterRestart(sessionKey)
	hit := a.goalBarHit(sessionKey)
	if hit.goal == nil || hit.goal.Status == goal.StatusComplete {
		userID := strings.TrimSpace(sessionKey)
		if hit.goal != nil {
			userID = hit.id
		}
		return goalBarHidden(userID)
	}
	return a.goalBarSnapshotIn(hit.store, hit.id, hit.goal)
}

// PauseSessionGoal stops automatic continuation. The goal stays on the bar.
func (a *App) PauseSessionGoal(sessionKey string) map[string]interface{} {
	hit := a.goalBarHit(sessionKey)
	userID, store, g := hit.id, hit.store, hit.goal
	if store == nil || userID == "" || g == nil {
		return goalBarHidden(strings.TrimSpace(sessionKey))
	}
	if g.Status != goal.StatusActive {
		return a.goalBarSnapshotIn(store, userID, g)
	}
	// Drop a previous continue mark before the status flip. The turn that
	// continue re-armed must not treat this new pause as that continue.
	if a.goalContinuation != nil {
		a.goalContinuation.clearContinueRearmed(userID)
	}
	a.eachSameGoal(hit, func(rowStore *goal.Store, id string, row *goal.Goal) {
		if row.Status != goal.StatusActive {
			return
		}
		rowStore.UpdateStatus(id, row.GoalID, goal.StatusPaused, "用户已暂停")
	})
	a.cancelGoalBarTimers(userID)
	a.stopGoalBarLoops(userID)
	updated := store.Get(userID)
	if a.goalContinuation != nil && updated != nil {
		a.goalContinuation.emitGoalStateChanged(userID, updated)
	}
	return a.goalBarSnapshotIn(store, userID, updated)
}

// ContinueSessionGoal starts the same goal again after any stop other than
// success or an explicit delete. A dead remote SSH session is not run on
// this desktop: the goal stays paused and the bar keeps the reason.
func (a *App) ContinueSessionGoal(sessionKey string) map[string]interface{} {
	hit := a.goalBarHit(sessionKey)
	userID, store, g := hit.id, hit.store, hit.goal
	if store == nil || userID == "" || g == nil {
		return goalBarHidden(strings.TrimSpace(sessionKey))
	}
	if g.Status == goal.StatusComplete {
		return a.goalBarSnapshotIn(store, userID, g)
	}
	if h := a.imHandler; h != nil {
		h.ensurePureCodingArmedForGoalContinuation(userID)
		// An explicit continue or edit replaces the old waiting question even
		// when the remote guard keeps the goal paused: otherwise that question
		// still owns the next message and can run the old work.
		h.deletePendingAskUserAny(userID)
		if _, blocked := h.pauseGoalForUnarmedRemote(userID); blocked {
			return a.goalBarSnapshotIn(store, userID, nil)
		}
		// Record the stop fence before the goal becomes active again.
		// The dying turn then leaves this timer alone.
		h.noteGoalContinuePastUserStop(userID)
	}
	if !store.ReleaseForContinue(userID, g.GoalID) {
		return a.goalBarSnapshotIn(store, userID, nil)
	}
	a.eachSameGoal(hit, func(other *goal.Store, id string, row *goal.Goal) {
		if (other == store && id == userID) || row.Status == goal.StatusComplete {
			return
		}
		other.ReleaseForContinue(id, row.GoalID)
	})
	// The other slash spelling can still hold a timer. Drop that one only.
	// The schedule replaces this id's timer and keeps a plan correction that
	// has already been sent. A live coding turn is the same wait as
	// /goal resume: arming now blocks on the owner lock until it times out.
	// That turn schedules the goal when it ends.
	a.cancelOtherGoalBarTimers(userID)
	if h := a.imHandler; h != nil {
		h.scheduleGoalContinuationUnlessLive(userID, g.GoalID)
	} else if a.goalContinuation != nil {
		a.goalContinuation.scheduleDelayed(userID, g.GoalID)
	}
	updated := store.Get(userID)
	if a.goalContinuation != nil && updated != nil {
		a.goalContinuation.emitGoalStateChanged(userID, updated)
	}
	return a.goalBarSnapshotIn(store, userID, updated)
}

// CancelSessionGoal deletes the goal. The bar hides; a running goal's live
// step checklist retires. The frontend also retires the transcript checklist
// card on the goal-cleared event, so the floating checklist goes with it.
func (a *App) CancelSessionGoal(sessionKey string) map[string]interface{} {
	hit := a.goalBarHit(sessionKey)
	userID := hit.id
	if userID == "" {
		userID = strings.TrimSpace(sessionKey)
	}
	ids := goalBarCandidateIDs(userID)
	// Only a running goal still owns live work. Deleting a paused, failed, or
	// completed row is cleanup and must not retire a plan the user started
	// after that goal stopped. Any active row in either store still owns the
	// checklist the user is dismissing. Decide before the rows are gone.
	activeRow := false
	exists := false
	for _, store := range a.goalBarStores() {
		for _, id := range ids {
			g := store.Get(id)
			if g == nil {
				continue
			}
			exists = true
			if g.Status == goal.StatusActive {
				activeRow = true
				break
			}
		}
		if activeRow {
			break
		}
	}
	// No goal exists for this session. A repeated or stale cancel must be a
	// no-op: the stop below would also drop an unrelated waiting question,
	// injection, or steer that belongs to the person's own turn.
	if !exists {
		return goalBarHidden(userID)
	}
	if a.goalContinuation != nil {
		a.goalContinuation.clearContinueRearmed(userID)
	}
	a.stopGoalBarLoops(userID)
	a.cancelGoalBarTimers(ids...)
	for _, store := range a.goalBarStores() {
		for _, id := range ids {
			store.Clear(id)
		}
	}
	// The dying turn can arm a timer after the first cancel. Drop that one too.
	a.cancelGoalBarTimers(ids...)
	if a.goalContinuation != nil {
		a.goalContinuation.emitGoalCleared(userID)
	}
	if activeRow && a.imHandler != nil {
		a.imHandler.clearGoalFinishedCodingChecklist(userID)
	}
	return goalBarHidden(userID)
}
