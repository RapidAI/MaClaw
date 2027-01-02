package botmgmt

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
)

// desktopAdmitState is one accepted desktop command whose reply is not the
// admitting HTTP call. The watcher fills it when the run finishes.
type desktopAdmitState struct {
	mu           sync.Mutex
	done         bool
	delivered    bool
	reply        Reply
	err          error
	finished     time.Time
	task         string
	status       string
	userID       string
	botID        string
	runID        string
	instanceID   string
	phase        string
	started      time.Time
	mediaFetched bool
	mediaNext    time.Time
	// clientMessageID is the caller's turn key. A repeat of this key is the
	// same execute, not a second one. It is persisted only once a real run id
	// exists, so a restart can still replay that run.
	clientMessageID string
	// continuation is the admitted follow's mark: this run is a hand-back or
	// resume turn, so its task is control text rather than a request.
	continuation bool
	// controlInput is the machine-injected mark: the run's input is an
	// engine instruction, so its result never quotes that input back at the
	// person. Unlike a continuation it keeps its own label in status answers.
	controlInput bool
	// posting is how many message posts are still in flight for an empty-run
	// reserve. The reserve stays while this is above zero. The last post to
	// leave deletes it.
	posting int
	// abandoned is when the last post left this empty reserve behind. A sweep
	// drops it after desktopAdmitAbandonAfter. A post still in flight does not
	// set this.
	abandoned time.Time
	// activity is the step MaClawSrv last reported for this run. It is not
	// persisted: a restart learns it again from the next run read. Empty
	// means the run has not named a step.
	activity string
	// scanReason and scanDirection are the pending GUI scan popup. Empty
	// means the app is not asking the person to scan.
	scanReason    string
	scanDirection string
	// statusLine is MaClawSrv's live status for the bot's status area (run
	// id, step, latest progress, background job, next check). Not persisted.
	statusLine string
	process    []string
	// seen is the last time the watcher read this run as still going. Not
	// persisted. A run nobody has been able to read for a while is not taken
	// as driving the desktop (see botDesktopInUse), so a dead MaClawSrv does
	// not keep the 电脑 tab live.
	seen time.Time
	// progress is the last PROGRESS.md copy the run published. A later read
	// with empty sections keeps this copy.
	progressWhere string
	progressNext  string
	progressOpen  string
	// desktopUser is the desktop resolved when this run was admitted.
	desktopUser string
	// session is the srv conversation this post/run uses: the bot's main
	// one (the bot id) or a per-run thread (see desktopThreadSession).
	session string
}

// desktopAskOwner is the conversation a later message may continue: a run
// that ended with a question, or any recently finished task thread.
type desktopAskOwner struct {
	session string
	at      time.Time
	// asks is true when the run ended by asking the person; that keeps the
	// next message for longer than a finished thread that did not ask.
	asks bool
}

// desktopAskOwnerFor is how long a question keeps the next message.
const desktopAskOwnerFor = 6 * time.Hour

// desktopRecentThreadFor is how long a finished task thread stays sticky
// for a follow-up that does not name the conversation itself.
const desktopRecentThreadFor = 30 * time.Minute

// desktopThreadSession is a per-run conversation of one bot. Runs that go
// beside the main conversation get one, so their histories do not interleave.
func desktopThreadSession(botID, clientMessageID string) string {
	return strings.TrimSpace(botID) + "#t-" + strings.TrimSpace(clientMessageID)
}

// desktopSessionBelongsToBot reports a srv conversation of this bot: the
// main one (the bot id) or a thread this bot opened (bot#…).
func desktopSessionBelongsToBot(botID, session string) bool {
	botID = strings.TrimSpace(botID)
	session = strings.TrimSpace(session)
	return botID != "" && session != "" && (session == botID || strings.HasPrefix(session, botID+"#"))
}

// desktopSessionIsThread reports a per-run conversation of this bot, not
// the bot's main one.
func desktopSessionIsThread(botID, session string) bool {
	botID = strings.TrimSpace(botID)
	session = strings.TrimSpace(session)
	return botID != "" && session != botID && strings.HasPrefix(session, botID+"#")
}

// desktopCanonicalContinue is a continue_session the caller named, if it
// is a conversation of this bot. Anything else is ignored.
func desktopCanonicalContinue(botID, session string) string {
	session = strings.TrimSpace(session)
	if !desktopSessionBelongsToBot(botID, session) {
		return ""
	}
	return session
}

// desktopTurnOf names a turn for hold ownership.
func desktopTurnOf(clientMessageID, runID string) string {
	if id := strings.TrimSpace(clientMessageID); id != "" {
		return id
	}
	if id := strings.TrimSpace(runID); id != "" {
		return "run:" + id
	}
	return ""
}

// desktopClaim is what claimDesktopTurn decided for one post.
type desktopClaim struct {
	// siblings is how many other runs of this bot are live.
	siblings int
	// session is the srv conversation for this post.
	session string
}

// desktopRunActivityText keeps a working-row phrase. The closed set lives in
// desktopbot.ActivityPhrase, so a typed password or a tool name cannot become
// the label here either.
func desktopRunActivityText(raw string) string {
	return desktopbot.ActivityPhrase(raw)
}

// desktopAdmitAbandonAfter is how long an empty-run reserve may sit after its
// post has been given up. A post that is still waiting is not abandoned.
const desktopAdmitAbandonAfter = 30 * time.Second

// botPreferenceWithdrawRounds bounds how many list-and-delete passes one
// withdrawal performs. The list answers one page at a time, so clearing a long
// history takes several; this caps them so the loop always terminates even if
// the store keeps returning entries.
const botPreferenceWithdrawRounds = 20

// admittedDesktopFollow is the desktop bookkeeping that has to wait for the
// background run. It does not carry the caller's request context: that
// request has already returned.
type admittedDesktopFollow struct {
	TenantID   string
	UserID     string
	BotID      string
	InstanceID string
	Novnc      string
	RunID      string
	Phase      string
	Task       string
	Opened     bool
	Isolated   bool
	// Continuation marks a hand-back or resume turn: its task text is the
	// control instruction, not a request, so a delivery must not quote it.
	Continuation    bool
	Started         time.Time
	ClientMessageID string
	// Session is the srv conversation the run is in (bot id or a thread).
	Session string
	// DesktopUser is the desktop resolved at admission.
	DesktopUser string
}

type desktopRunView struct {
	ID              string   `json:"id"`
	Status          string   `json:"status"`
	Error           string   `json:"error"`
	DesktopReady    bool     `json:"desktop_ready"`
	DesktopHandoff  bool     `json:"desktop_handoff"`
	AttentionReason string   `json:"attention_reason"`
	ScanReason      string   `json:"scan_reason,omitempty"`
	ScanDirection   string   `json:"scan_direction,omitempty"`
	Activity        string   `json:"activity,omitempty"`
	StatusLine      string   `json:"status_line,omitempty"`
	Process         []string `json:"process,omitempty"`
	ProgressWhere   string     `json:"progress_where,omitempty"`
	ProgressNext    string     `json:"progress_next,omitempty"`
	ProgressOpen    string     `json:"progress_open,omitempty"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
	// Metadata is the run's own metadata (task_outcome lives there too).
	Metadata map[string]string `json:"metadata,omitempty"`
	Message  struct {
		Content     string            `json:"content"`
		Metadata    map[string]string `json:"metadata"`
		Attachments []replyAttachment `json:"attachments"`
	} `json:"message"`
}

func desktopAdmitKey(tenantID, userID, botID, runID string) string {
	return strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(userID) + "\x00" + strings.TrimSpace(botID) + "\x00" + strings.TrimSpace(runID)
}

// desktopReserveKey is the empty-run reserve of one message post. Each post
// has its own, so several posts to one bot can be in flight together (Daniel
// 11-12: one bot runs several tasks in parallel). The \x01 mark keeps it apart
// from any run id; prefix scans on desktopAdmitKey(..., "") still see it. A
// post without a turn key keeps the old single per-bot reserve.
func desktopReserveKey(tenantID, userID, botID, clientMessageID string) string {
	clientMessageID = strings.TrimSpace(clientMessageID)
	if clientMessageID == "" {
		return desktopAdmitKey(tenantID, userID, botID, "")
	}
	return desktopAdmitKey(tenantID, userID, botID, "") + "\x01" + clientMessageID
}

// defaultBotParallelRuns is how many runs one bot may have going at once.
// Screen work is one shared browser/session even though the screen lease
// prevents simultaneous clicks: interleaving two tasks on that browser is a
// major source of nondeterministic failure. Operators can still opt into
// parallel runs explicitly with Service.BotParallelRuns or the env var.
const defaultBotParallelRuns = 1

// botParallelRuns is the per-bot cap: Service.BotParallelRuns, else
// MACLAW_BOT_PARALLEL_RUNS, else the conservative desktop-safe default.
func (s *Service) botParallelRuns() int {
	if s != nil && s.BotParallelRuns > 0 {
		return s.BotParallelRuns
	}
	if raw := strings.TrimSpace(os.Getenv("MACLAW_BOT_PARALLEL_RUNS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			if n > 10 {
				n = 10
			}
			return n
		}
	}
	return defaultBotParallelRuns
}

// desktopReserveAbandoned reports an empty-run reserve whose post is no longer
// waiting and has been sitting longer than desktopAdmitAbandonAfter. Callers
// hold state.mu. A post still in flight is never abandoned.
func desktopReserveAbandoned(state *desktopAdmitState, now time.Time) bool {
	if state == nil || strings.TrimSpace(state.runID) != "" || state.done || state.posting > 0 {
		return false
	}
	stamp := state.abandoned
	if stamp.IsZero() {
		stamp = state.started
	}
	if stamp.IsZero() {
		return false
	}
	return now.Sub(stamp) > desktopAdmitAbandonAfter
}

// dropAbandonedDesktopReserves removes empty-run reserves this user has given
// up on. Callers hold s.mu. An empty botID sweeps every bot of the user; a
// bot id sweeps only that bot. A post that is still waiting stays, and it
// still counts as a running admit.
func (s *Service) dropAbandonedDesktopReserves(tenantID, userID, botID string, now time.Time) {
	if s == nil || len(s.desktopAdmits) == 0 {
		return
	}
	prefix := desktopTenantPrefix(tenantID) + strings.TrimSpace(userID) + "\x00"
	if strings.TrimSpace(botID) != "" {
		prefix = desktopAdmitKey(tenantID, userID, botID, "")
	}
	for key, state := range s.desktopAdmits {
		if state == nil || !strings.HasPrefix(key, prefix) {
			continue
		}
		state.mu.Lock()
		drop := desktopReserveAbandoned(state, now)
		state.mu.Unlock()
		if drop {
			delete(s.desktopAdmits, key)
		}
	}
}

// claimDesktopTurn reserves this user's desktop for one message post.
//
// The lock covers only the ledger. openDesktop, the owner token, and the
// message post happen after it returns. The same client message does not
// reserve a second time and is not refused: MaClawSrv replays that key.
// Another bot's non-terminal admit on the same desktop refuses the post; this
// bot's own runs refuse it only at the per-bot cap (botParallelRuns). The returned
// function drops the empty reserve when the post ends without a real run id.
func (s *Service) claimDesktopTurn(tenantID, userID, botID, clientMessageID, task, phase string) (func(), error) {
	release, _, err := s.claimDesktopTurnFor(tenantID, userID, botID, clientMessageID, task, phase)
	return release, err
}

// claimDesktopTurnFor is claimDesktopTurnPref with no continue session.
func (s *Service) claimDesktopTurnFor(tenantID, userID, botID, clientMessageID, task, phase string) (func(), desktopClaim, error) {
	return s.claimDesktopTurnPref(tenantID, userID, botID, clientMessageID, task, phase, "")
}

// claimDesktopTurnPref is claimDesktopTurn that also says how many sibling
// runs are live and which conversation the post goes to:
//   - the same turn key again keeps the conversation it had;
//   - a continue_session the caller named (the conversation they are
//     looking at or replying in) is used when it belongs to this bot; the
//     bot id itself means a new, independent message (main, or a new thread
//     if main is already busy);
//   - otherwise a recently finished task thread stays sticky for a short
//     window, and a run that ended with a question keeps that window longer,
//     so a follow-up goes back to that thread even when it did not ask;
//   - otherwise the bot's main conversation, unless a live run is already in
//     it, in which case the post gets its own thread.
//
// Hub-started turns (delegates, wakes) keep their own threads as before.
func (s *Service) claimDesktopTurnPref(tenantID, userID, botID, clientMessageID, task, phase, preferSession string) (func(), desktopClaim, error) {
	noop := func() {}
	if s == nil {
		return noop, desktopClaim{}, ErrSettingsUnavailable
	}
	s.ensureTaskPatrol()
	clientMessageID = strings.TrimSpace(clientMessageID)
	botID = strings.TrimSpace(botID)
	userID = strings.TrimSpace(userID)
	// An isolated bot drives its own display, so only admits on the same
	// desktop (same desktop user) make this one busy. Read the bots before
	// taking s.mu; load does not lock.
	desktopOf := s.botDesktopUsers(tenantID, userID)
	mine := desktopOf(botID)
	// Router/Worker: the account primary must stay free to answer and route
	// while a teammate holds a long desktop run. Worker admits still exclude
	// each other on a shared desktop.
	primaryID := s.primaryBotOf(tenantID, userID)
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	if s.botRuntimeClosedLocked(tenantID, userID, botID) {
		s.mu.Unlock()
		return noop, desktopClaim{}, ErrNotFound
	}
	if s.desktopAdmits == nil {
		s.desktopAdmits = map[string]*desktopAdmitState{}
	}
	now := s.now()
	s.dropAbandonedDesktopReserves(tenantID, userID, "", now)
	userPrefix := desktopTenantPrefix(tenantID) + userID + "\x00"
	botPrefix := desktopAdmitKey(tenantID, userID, botID, "")
	reserveKey := desktopReserveKey(tenantID, userID, botID, clientMessageID)
	var sameEmpty *desktopAdmitState
	sameReal := false
	sameSession := ""
	otherLive := false
	ownLive := 0
	mainBusy := false
	for key, state := range s.desktopAdmits {
		if state == nil || !strings.HasPrefix(key, userPrefix) {
			continue
		}
		state.mu.Lock()
		live := !state.done
		id := strings.TrimSpace(state.clientMessageID)
		runID := strings.TrimSpace(state.runID)
		session := strings.TrimSpace(state.session)
		state.mu.Unlock()
		if !live {
			continue
		}
		sameBot := strings.HasPrefix(key, botPrefix)
		sameKey := clientMessageID != "" && id == clientMessageID && sameBot
		if sameKey && runID == "" {
			sameEmpty = state
			sameSession = session
			continue
		}
		if sameKey {
			sameReal = true
			sameSession = session
			continue
		}
		if sameBot {
			ownLive++ // this bot's other runs count toward its cap
			if session == "" || session == botID {
				mainBusy = true
			}
			continue
		}
		if desktopOf(desktopAdmitBot(key, userPrefix)) != mine {
			continue // another bot's own desktop
		}
		otherBot := desktopAdmitBot(key, userPrefix)
		if primaryID != "" && botID == primaryID && otherBot != primaryID {
			continue // workers must not block the router
		}
		otherLive = true
	}
	if otherLive || (!sameReal && sameEmpty == nil && ownLive >= s.botParallelRuns()) {
		s.mu.Unlock()
		return noop, desktopClaim{}, ErrDesktopBusy
	}
	claim := desktopClaim{siblings: ownLive, session: sameSession}
	if claim.session == "" && (sameReal || sameEmpty != nil) {
		claim.session = desktopSessionKey(botID, clientMessageID)
	}
	if claim.session == "" {
		switch {
		case hubStartedTurn(clientMessageID):
			claim.session = desktopSessionKey(botID, clientMessageID)
		default:
			prefer := desktopCanonicalContinue(botID, preferSession)
			switch {
			case prefer == botID:
				// A clearly new message: do not follow the sticky thread.
				if mainBusy && clientMessageID != "" {
					claim.session = desktopThreadSession(botID, clientMessageID)
				} else {
					claim.session = botID
				}
				delete(s.desktopAskSession, botPrefix)
			case prefer != "":
				claim.session = prefer
			default:
				if sticky, ok := s.stickyDesktopSession(botPrefix, now); ok {
					claim.session = sticky
				} else if mainBusy && clientMessageID != "" {
					claim.session = desktopThreadSession(botID, clientMessageID)
				} else {
					claim.session = botID
				}
			}
		}
	}
	hold := false
	if sameEmpty != nil {
		sameEmpty.mu.Lock()
		sameEmpty.posting++
		sameEmpty.abandoned = time.Time{}
		sameEmpty.mu.Unlock()
		hold = true
	} else if !sameReal {
		s.desktopAdmits[reserveKey] = &desktopAdmitState{
			task:            clipDesktopRunes(task, 500),
			status:          "running",
			userID:          userID,
			botID:           botID,
			clientMessageID: clientMessageID,
			phase:           strings.TrimSpace(phase),
			posting:         1,
			started:         now,
			session:         claim.session,
		}
		hold = true
	}
	s.mu.Unlock()
	return func() { s.releaseDesktopTurn(reserveKey, clientMessageID, hold) }, claim, nil
}

// releaseDesktopTurn drops the empty reserve this post was holding. A real
// run id is a different key and is left alone. The last in-flight post
// deletes the reserve immediately, so a failed send does not keep the desktop
// busy for the abandon window.
func (s *Service) releaseDesktopTurn(key, clientMessageID string, hold bool) {
	if s == nil || !hold {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.desktopAdmits[key]
	if state == nil {
		return
	}
	state.mu.Lock()
	if strings.TrimSpace(state.runID) != "" || strings.TrimSpace(state.clientMessageID) != strings.TrimSpace(clientMessageID) {
		state.mu.Unlock()
		return
	}
	if state.posting > 0 {
		state.posting--
	}
	left := state.posting
	state.mu.Unlock()
	if left <= 0 {
		delete(s.desktopAdmits, key)
	}
}

func (s *Service) admitPollWait() time.Duration {
	if s != nil && s.admitPollInterval > 0 {
		return s.admitPollInterval
	}
	return time.Second
}

const (
	// admitPollFastWindow is how long a run polls at the base interval before
	// the gap starts stretching. Most runs finish well inside it, so they never
	// pay for the backoff at all.
	admitPollFastWindow = 30 * time.Second
	// admitPollBackoffEvery is how much longer a run waits before the gap
	// doubles again.
	admitPollBackoffEvery = 20 * time.Second
	// admitPollBackoffMaxSteps caps the stretch at base x 2^3. Keeping the
	// ceiling relative to the configured interval is what lets a test run at a
	// 10ms interval without inheriting a production-length wait.
	admitPollBackoffMaxSteps = 3
	// admitPollMaxWait is the hard ceiling whatever the base interval is.
	admitPollMaxWait = 30 * time.Second
)

// admitPollBackoff stretches the gap between polls as a run drags on.
//
// A fixed one-second interval suits a run that answers in seconds, but it
// spends thousands of round trips on one that takes an hour: a 51-minute run
// polled roughly two thousand times, each poll repeating the owner-token and
// run-read round trip to learn "still running". Most of that is noise — the
// status it is waiting on cannot change second to second.
//
// It keys off elapsed time rather than the poll count because the count means
// nothing on its own: a short interval burns through hundreds of polls in the
// time a long one spends on a handful, so backing off by count would slow
// exactly the runs that were never slow. Time also keeps the stretch off runs
// that finish quickly, which is where an extra delay would actually be felt.
//
// The stretch is paid for in how late a finished run is noticed, so it stays
// bounded: at the default interval the gap tops out at 8s.
func admitPollBackoff(base time.Duration, elapsed time.Duration) time.Duration {
	if base <= 0 {
		base = time.Second
	}
	if base > admitPollMaxWait {
		base = admitPollMaxWait
	}
	if elapsed < admitPollFastWindow {
		return base
	}
	steps := int((elapsed - admitPollFastWindow) / admitPollBackoffEvery)
	if steps > admitPollBackoffMaxSteps {
		steps = admitPollBackoffMaxSteps
	}
	wait := base
	for i := 0; i < steps; i++ {
		wait *= 2
		if wait >= admitPollMaxWait {
			return admitPollMaxWait
		}
	}
	return wait
}

func (s *Service) admitReadyWait() time.Duration {
	if s != nil && s.admitReadyGrace > 0 {
		return s.admitReadyGrace
	}
	return 3 * time.Second
}

// admitReceiptWait is how long a terminal run may stay unreadied while
// MaClawSrv still has receipt_pending set. The server waits up to
// desktopContractWait (5s, MaClawSrv/desktop_watchdog.go) for an extraction
// that already started, then writes the receipt. This bound is longer than
// that wait, and it is still a bound: a receipt that never becomes ready
// is settled as not done.
const admitReceiptWait = 8 * time.Second

// admitUnreadyWait is the grace for one terminal read that is not
// desktop_ready yet. A receipt_pending mark means the finish hook is still
// writing the outcome, so the short grace would settle a pre-receipt body.
func (s *Service) admitUnreadyWait(view desktopRunView) time.Duration {
	wait := s.admitReadyWait()
	if strings.TrimSpace(view.Metadata["receipt_pending"]) != "1" {
		return wait
	}
	long := admitReceiptWait
	if s != nil && s.admitReceiptGrace > 0 {
		long = s.admitReceiptGrace
	}
	if long > wait {
		return long
	}
	return wait
}

// desktopRunUnseenFailAfter is the backstop for a watcher that can no longer
// read a run at all. It is intentionally much longer than an ordinary proxy
// or deploy interruption, but it is still finite: without it one missing
// instance/token can keep the bot's admit capacity occupied forever.
var desktopRunUnseenFailAfter = 2 * time.Hour

func desktopRunReadPermanent(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrSrvNotFound) {
		return true
	}
	var statusErr *upstream.StatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
			return true
		}
	}
	return false
}

const (
	desktopRunErrUnreachable = "桌面服务长时间不可达，任务状态无法确认"
	desktopRunErrLostRecord  = "桌面服务上的运行记录已经不存在，任务结果无法恢复"
	desktopRunErrAuthDenied  = "桌面服务拒绝了任务状态读取授权，任务结果无法恢复"
)

func desktopRunUnreadableOutcome(err error) string {
	if errors.Is(err, ErrSrvNotFound) {
		return desktopRunErrLostRecord
	}
	var statusErr *upstream.StatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Status {
		case http.StatusUnauthorized, http.StatusForbidden:
			return desktopRunErrAuthDenied
		case http.StatusNotFound, http.StatusGone:
			return desktopRunErrLostRecord
		}
	}
	return desktopRunErrUnreachable
}

// isDesktopInfraUnreadableFailure reports whether a failure text or error is
// one of Hub's own synthesized infrastructure-unreadable outcomes (e.g.
// MaClawSrv restarted or was transiently unreachable during polling). These
// are host/service transport glitches, not actionable task blockers or help
// requests from a worker bot.
func isDesktopInfraUnreadableFailure(text string, err error) bool {
	check := func(s string) bool {
		if s == "" {
			return false
		}
		return strings.Contains(s, desktopRunErrUnreachable) ||
			strings.Contains(s, desktopRunErrLostRecord) ||
			strings.Contains(s, desktopRunErrAuthDenied)
	}
	if check(text) {
		return true
	}
	if err != nil && check(err.Error()) {
		return true
	}
	return false
}

func desktopRunTerminal(status string) bool {
	switch strings.TrimSpace(status) {
	// paused is terminal on MaClawSrv (the run stopped to wait for the
	// person). It is not finished work, but it is finished running — the
	// watcher must settle it and stop polling or the goroutine spins until
	// the claim is dropped for good.
	case "succeeded", "failed", "cancelled", "paused":
		return true
	default:
		return false
	}
}

// desktopTerminalMiss is the error a failed or cancelled run settles with.
// A recorded reason stays that reason. A handoff is a result: the person
// still has the desktop. Assistant prose that is only a filler — 「无变化」
// and the same family — is not a result, so it settles like an empty body.
// The sentence names the run and its status and is itself a filler, so the
// bubble stays quiet. It must not say the server could not be reached: a
// quota cutoff used to be wrapped that way, and the reader re-sent work
// that had already finished.
func desktopTerminalMiss(runID, status, text, recorded string, handoff bool) error {
	if status != "failed" && status != "cancelled" {
		return nil
	}
	if reason := strings.TrimSpace(recorded); reason != "" {
		return fmt.Errorf("%s", reason)
	}
	if handoff || (strings.TrimSpace(text) != "" && !desktopbot.Filler(text)) {
		return nil
	}
	return fmt.Errorf("run %s ended as %s without a result", strings.TrimSpace(runID), strings.TrimSpace(status))
}

func (s *Service) admittedDesktopUser(tenantID, userID, botID, runID string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	s.mu.Unlock()
	if state == nil {
		return ""
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.desktopUser
}

func (s *Service) followAdmittedDesktopRun(job admittedDesktopFollow) {
	if s == nil || strings.TrimSpace(job.RunID) == "" {
		return
	}
	state := newRunningDesktopTask(job)
	key := desktopAdmitKey(job.TenantID, job.UserID, job.BotID, job.RunID)
	s.mu.Lock()
	s.ensureDesktopHydrated(job.TenantID)
	if s.botRuntimeClosedLocked(job.TenantID, job.UserID, job.BotID) {
		s.mu.Unlock()
		return
	}
	if s.desktopAdmits == nil {
		s.desktopAdmits = map[string]*desktopAdmitState{}
	}
	now := s.now()
	for id, item := range s.desktopAdmits {
		if item == nil {
			delete(s.desktopAdmits, id)
			continue
		}
		item.mu.Lock()
		drop := desktopTaskExpired(item.done, item.delivered, item.finished, now)
		item.mu.Unlock()
		if drop {
			delete(s.desktopAdmits, id)
		}
	}
	// The empty reserve and the real run change hands under this same lock.
	// A gap would let a second execute through, and leaving the empty key
	// would keep the desktop busy after the run id is known.
	for _, emptyKey := range []string{
		desktopReserveKey(job.TenantID, job.UserID, job.BotID, job.ClientMessageID),
		desktopAdmitKey(job.TenantID, job.UserID, job.BotID, ""),
	} {
		empty := s.desktopAdmits[emptyKey]
		if empty == nil {
			continue
		}
		empty.mu.Lock()
		dropEmpty := strings.TrimSpace(empty.runID) == "" &&
			(job.ClientMessageID == "" || empty.clientMessageID == "" || empty.clientMessageID == job.ClientMessageID)
		empty.mu.Unlock()
		if dropEmpty {
			delete(s.desktopAdmits, emptyKey)
		}
	}
	// Adopting is a claim, not an upsert. One run gets one watcher, because
	// that watcher settles it — it hands back the keyboard, clears the hold,
	// and closes the desktop open. Two watchers for the same run run that
	// whole sequence twice, and whichever finishes second is settling a run
	// that is already done. A second caller adopts nothing; it reads the
	// entry the first one claimed.
	claimed := false
	if _, exists := s.desktopAdmits[key]; !exists {
		s.desktopAdmits[key] = state
		claimed = true
		s.persistDesktopState(job.TenantID)
	}
	s.mu.Unlock()
	if !claimed {
		return
	}
	go s.watchAdmittedDesktopRun(job, state)
}

// noteDesktopRunTask records the name the task list shows for a run this Hub
// rebuilt from MaClawSrv. The rebuild paths used to leave the name empty, so
// a status question could not match the run: the answer fell back to the run
// id and the person read "我没对上你说的那件" plus a row of ids (2026-12-07,
// Bot 9 asked about a game build and was told about the weather).
func (s *Service) noteDesktopRunTask(tenantID, userID, botID, runID, task string) {
	task = strings.TrimSpace(task)
	if s == nil || task == "" || strings.TrimSpace(runID) == "" {
		return
	}
	key := desktopAdmitKey(tenantID, userID, botID, runID)
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.desktopAdmits[key]
	if state == nil {
		return
	}
	state.mu.Lock()
	if strings.TrimSpace(state.task) != "" {
		state.mu.Unlock()
		return
	}
	state.task = clipDesktopRunes(task, 500)
	state.mu.Unlock()
	s.persistDesktopState(tenantID)
}

// noteDesktopRunFailure keeps the ledger entry of a run that ended without a
// result, and carries the reason.
//
// A run that ended as failed or cancelled has no result text, so settling it
// fails; the failed settle used to drop the entry, and the next poll read
// MaClawSrv again for the same answer — 123 times for Bot 2's cancelled test
// run (2026-12-07). Keeping the entry ends that loop, and the reason on it
// is what the person and the bot that delegated the work are told.
//
// quiet marks a stop the person asked for: the person already knows, so it
// must not become a new bubble.
func (s *Service) noteDesktopRunFailure(tenantID, userID, botID, runID, instanceID, status, reason string, quiet bool) {
	reason = strings.TrimSpace(reason)
	if s == nil || strings.TrimSpace(runID) == "" {
		return
	}
	key := desktopAdmitKey(tenantID, userID, botID, runID)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	state := s.desktopAdmits[key]
	if state == nil {
		state = &desktopAdmitState{
			userID:     strings.TrimSpace(userID),
			botID:      strings.TrimSpace(botID),
			runID:      strings.TrimSpace(runID),
			instanceID: strings.TrimSpace(instanceID),
		}
		s.desktopAdmits[key] = state
	}
	state.mu.Lock()
	state.done = true
	if quiet && strings.TrimSpace(reason) != "" {
		// A stop the person asked for delivered nothing: the poll must
		// not go back to MaClawSrv for media this run never had. A run
		// that failed with a reason may still have files, and those are
		// fetched on demand.
		state.mediaFetched = true
	}
	if trimmed := strings.TrimSpace(status); trimmed != "" {
		state.status = trimmed
	}
	if state.finished.IsZero() {
		state.finished = s.now()
	}
	if reason != "" {
		state.err = taskStatusError(clipDesktopRunes(reason, 500))
		if !quiet {
			// A partial result that is already there is the run's own
			// words; the reason joins it, it does not replace it.
			if strings.TrimSpace(state.reply.Text) == "" {
				state.reply.Text = reason
			}
			if strings.TrimSpace(state.reply.SendToUser) == "" {
				state.reply.SendToUser = reason
			}
		}
	}
	if quiet {
		state.delivered = true
	}
	state.mu.Unlock()
	s.persistDesktopState(tenantID)
}

// desktopRunResultWaitStep is how long the wait between two reads of the
// admit ledger is. The watcher polls the run itself; this only reads what
// the watcher settled, so the step can be coarse.
const desktopRunResultWaitStep = 700 * time.Millisecond

// waitAdmittedDesktopReply waits for a run this Hub follows to finish, and
// returns what it said.
//
// The watcher owns the run: it polls MaClawSrv, settles the turn and
// delivers the answer. This reads the ledger the watcher writes, so a caller
// that waits here gets the same answer the watcher settled, and a caller that
// goes away does not stop the work — the run is no longer tied to that
// request, which is what keeps a lost connection from cancelling a task that
// is still running.
func (s *Service) waitAdmittedDesktopReply(ctx context.Context, tenantID, userID, botID, runID string) (Reply, error) {
	for {
		reply, done, err := s.DesktopRunResult(ctx, tenantID, userID, botID, runID)
		if err != nil {
			return Reply{}, err
		}
		if done {
			// The synchronous caller is receiving the full reply right now.
			// Acknowledge the delivery so sayUnfetchedResultLater does not
			// post a duplicate copy 2 minutes later. If the caller disconnects
			// before done==true, we return ctx.Err() without acking so the
			// safeguard still delivers the finished result into the chat.
			_ = s.AckDesktopTask(ctx, tenantID, userID, botID, runID)
			return reply, nil
		}
		select {
		case <-ctx.Done():
			return Reply{}, ctx.Err()
		case <-time.After(desktopRunResultWaitStep):
		}
	}
}

// DesktopRunStopReason is the reason a stop the person asked for leaves
// behind. Such a stop must stay quiet: the person already knows.
const DesktopRunStopReason = "用户要求停止这轮任务"

// desktopRunFailureIsQuiet reports whether a run's reason says nothing the
// reader did not already know. A stop the person asked for is quiet; a reason
// with a cause in it is what somebody has to act on.
func desktopRunFailureIsQuiet(reason string) bool {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return true
	}
	if strings.Contains(reason, DesktopRunStopReason) {
		return true
	}
	return strings.EqualFold(reason, "run cancelled")
}

// desktopRunOwnErrorIsBare reports whether the run's own error says nothing
// beyond "it stopped". MaClawSrv records that bare wording when a cancel
// arrives without a cause, and it leaves the reader nothing to act on.
func desktopRunOwnErrorIsBare(own string) bool {
	own = strings.TrimSpace(own)
	if own == "" {
		return true
	}
	return strings.EqualFold(own, "run cancelled") || strings.EqualFold(own, "run canceled")
}

// desktopRunEffectiveReason is the reason a stopped run is reported with. The
// reason this Hub already knows wins when the run's own error says nothing
// more than "it stopped"; when the run's own error says more, both are kept,
// so a stop is never the whole story.
func desktopRunEffectiveReason(recorded, own string) string {
	recorded = strings.TrimSpace(recorded)
	own = strings.TrimSpace(own)
	switch {
	case recorded == "":
		return own
	case desktopRunOwnErrorIsBare(own):
		return recorded
	case own == recorded:
		return own
	case strings.Contains(own, recorded):
		// The run's own error already names it ("run cancelled: <reason>").
		// The reason alone reads better than the prefix around it.
		return recorded
	default:
		return own + "：" + recorded
	}
}

// noteDesktopRunReason records why a run is being stopped, on the entry the
// run still holds. Nothing else changes: the run has not ended yet.
func (s *Service) noteDesktopRunReason(tenantID, userID, botID, runID, reason string) {
	reason = strings.TrimSpace(reason)
	if s == nil || reason == "" || strings.TrimSpace(runID) == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	if state == nil {
		return
	}
	state.mu.Lock()
	if state.err == nil {
		state.err = taskStatusError(clipDesktopRunes(reason, 500))
	}
	state.mu.Unlock()
	// The reason is kept on disk as well: a Hub that restarts between the
	// stop and the run's end must still be able to say why it stopped.
	s.persistDesktopState(tenantID)
}

// desktopRunRecordedReason is the reason this Hub already knows about a run,
// if any. It is read before a settle, because a failed settle drops the
// entry that holds it.
func (s *Service) desktopRunRecordedReason(tenantID, userID, botID, runID string) string {
	s.mu.Lock()
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	s.mu.Unlock()
	if state == nil {
		return ""
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.err == nil {
		return ""
	}
	return strings.TrimSpace(state.err.Error())
}

// desktopReadmitLimit caps how often one run is read back from MaClawSrv
// with no ledger entry to answer from.
const desktopReadmitLimit = 5

// noteDesktopReadmit counts one read-back and reports whether the cap is
// reached.
func (s *Service) noteDesktopReadmit(tenantID, userID, botID, runID string) bool {
	key := desktopAdmitKey(tenantID, userID, botID, runID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.desktopReadmitCounts == nil {
		s.desktopReadmitCounts = map[string]int{}
	}
	if len(s.desktopReadmitCounts) > 512 {
		// The counters only exist to stop a loop; a stale one must never
		// grow without bound.
		s.desktopReadmitCounts = map[string]int{}
	}
	s.desktopReadmitCounts[key]++
	return s.desktopReadmitCounts[key] > desktopReadmitLimit
}

// readmitKnownReply answers a run this Hub has already read back too often.
// The run is not read again; the answer is what the ledger already knows.
func (s *Service) readmitKnownReply(tenantID, userID, botID, runID string) (Reply, bool, error) {
	s.mu.Lock()
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	s.mu.Unlock()
	if state == nil {
		return Reply{}, false, nil
	}
	state.mu.Lock()
	reply := state.reply
	err := state.err
	done := state.done
	state.mu.Unlock()
	return reply, done, err
}

// settleAdmittedDesktopRun records a run that had already finished when this
// Hub was asked about it, once. It exists because settling has side effects
// that do not repeat cleanly — the keyboard goes back, the hold clears, the
// desktop open closes — and a client polls for the reply more than once.
//
// The first caller settles and keeps the reply; every later read of the same
// run answers that same reply instead of settling again. settle runs outside
// the lock because it reaches into desktop bookkeeping that takes s.mu itself.
func (s *Service) settleAdmittedDesktopRun(tenantID, userID, botID, runID string, settle func() (Reply, error)) (Reply, bool, error) {
	return s.settleAdmittedDesktopRunWithOptions(tenantID, userID, botID, runID, "", false, settle)
}

func (s *Service) settleAdmittedDesktopRunWithOptions(tenantID, userID, botID, runID, clientMessageID string, delivered bool, settle func() (Reply, error)) (Reply, bool, error) {
	if s == nil || strings.TrimSpace(runID) == "" {
		reply, err := settle()
		return reply, true, err
	}
	key := desktopAdmitKey(tenantID, userID, botID, runID)
	s.mu.Lock()
	if s.botRuntimeClosedLocked(tenantID, userID, botID) {
		s.mu.Unlock()
		reply, err := settle()
		return reply, true, err
	}
	if s.desktopAdmits == nil {
		s.desktopAdmits = map[string]*desktopAdmitState{}
	}
	if existing, ok := s.desktopAdmits[key]; ok {
		s.mu.Unlock()
		existing.mu.Lock()
		defer existing.mu.Unlock()
		if !existing.done {
			// Another caller is still settling it. Answer that it is not
			// finished yet rather than guessing at a second settlement.
			return Reply{}, false, nil
		}
		return existing.reply, true, existing.err
	}
	state := &desktopAdmitState{
		userID:          strings.TrimSpace(userID),
		botID:           strings.TrimSpace(botID),
		runID:           strings.TrimSpace(runID),
		clientMessageID: strings.TrimSpace(clientMessageID),
		delivered:       delivered,
	}
	s.desktopAdmits[key] = state
	s.mu.Unlock()

	reply, err := settle()
	state.mu.Lock()
	state.reply = reply
	state.err = err
	if delivered {
		state.delivered = true
	}
	state.done = true
	state.finished = time.Now()
	state.mediaFetched = true
	state.mu.Unlock()
	if keepErr := s.keepDesktopRunMedia(tenantID, userID, botID, runID, reply.Images, reply.Files); keepErr != nil {
		// A failed keep must not lose the reply: the client that settled the
		// run carries the same bytes back through /desktop-file, which then
		// keeps them under a name that does not depend on the run id.
		log.Printf("[desktop-run-media] keep run=%s: %v", runID, keepErr)
	}
	if err != nil {
		// Keeping the claim after a failed settle would answer every later
		// read with "still going" forever and strand the run for good, which
		// is the same dead end this whole fallback removes. Drop the claim
		// so the next poll can try again; settling did not take effect.
		s.mu.Lock()
		if current, ok := s.desktopAdmits[key]; ok && current == state {
			delete(s.desktopAdmits, key)
		}
		s.mu.Unlock()
	}
	return reply, true, err
}

func (s *Service) watchAdmittedDesktopRun(job admittedDesktopFollow, state *desktopAdmitState) {
	path := "/api/v1/instances/" + url.PathEscape(job.InstanceID) + "/runs/" + url.PathEscape(job.RunID)
	var firstTerminal time.Time
	polls := 0
	// started anchors the poll backoff: the gap stretches with how long this
	// run has been running, not with how many times we have asked.
	started := time.Now()
	lastSeen := started
	// WriteOnce ignores the fields, so a running line hides the later
	// waiting line for the whole repeat window. A changed state is written
	// immediately. An unchanged state stays one line per window.
	lastState := ""
	writePoll := func(state string, err error, kv ...string) {
		if state != lastState {
			traceBot(job.BotID, "run_poll", err, kv...)
			lastState = state
			return
		}
		traceBotOnce(job.BotID, "run_poll", err, kv...)
	}
	for {
		// Removal already dropped this bot's admits, ask, and run media.
		// A watcher started before that must not open the desktop or write
		// them back when the run later ends.
		if s.botRuntimeClosed(job.TenantID, job.UserID, job.BotID) {
			return
		}
		polls++
		view, err := s.readAdmittedDesktopRun(job, path)
		if err == nil {
			lastSeen = time.Now()
		}
		if err != nil {
			permanent := desktopRunReadPermanent(err)
			unseen := time.Since(lastSeen) >= desktopRunUnseenFailAfter
			if permanent || unseen {
				// A missing run/instance/token is not a retryable read. Settle
				// through the normal terminal path so the keyboard, capacity,
				// continuation bookkeeping, and queued messages are released
				// exactly once instead of being held by an endless watcher.
				writePoll("lost", err,
					"instance", job.InstanceID,
					"run", job.RunID,
					"permanent", traceYes(permanent),
					"polls", strconv.Itoa(polls),
				)
				view = desktopRunView{Status: "failed", Error: desktopRunUnreadableOutcome(err), DesktopReady: true}
				err = nil
			}
		}
		if err != nil || !desktopRunTerminal(view.Status) {
			if err == nil {
				firstTerminal = time.Time{}
				s.noteDesktopRunSeen(state)
				s.rememberDesktopRunActivity(state, view.Activity)
				s.rememberDesktopScan(state, view.ScanReason, view.ScanDirection)
				s.rememberDesktopRunStatusLine(state, view.StatusLine)
				s.rememberDesktopRunProcess(state, view.Process)
				s.rememberDesktopRunProgress(state, view)
				writePoll("status:"+view.Status, nil,
					"instance", job.InstanceID,
					"run", job.RunID,
					"status", view.Status,
					"ready", traceYes(view.DesktopReady),
					"polls", strconv.Itoa(polls),
				)
			} else {
				writePoll("retry", err,
					"instance", job.InstanceID,
					"run", job.RunID,
					"retry", "yes",
					"polls", strconv.Itoa(polls),
				)
			}
			if !s.sleepOrDone(admitPollBackoff(s.admitPollWait(), time.Since(started))) {
				return
			}
			continue
		}
		if s.botRuntimeClosed(job.TenantID, job.UserID, job.BotID) {
			return
		}
		if !view.DesktopReady {
			if firstTerminal.IsZero() {
				firstTerminal = time.Now()
			}
			if time.Since(firstTerminal) < s.admitUnreadyWait(view) {
				writePoll("waiting", nil,
					"instance", job.InstanceID,
					"run", job.RunID,
					"status", view.Status,
					"ready", "no",
					"waiting", "yes",
					"polls", strconv.Itoa(polls),
				)
				if !s.sleepOrDone(admitPollBackoff(s.admitPollWait(), time.Since(started))) {
					return
				}
				continue
			}
			traceBot(job.BotID, "run_poll", nil,
				"instance", job.InstanceID,
				"run", job.RunID,
				"status", view.Status,
				"ready", "no",
				"waiting", "expired",
				"polls", strconv.Itoa(polls),
			)
		} else {
			traceBot(job.BotID, "run_poll", nil,
				"instance", job.InstanceID,
				"run", job.RunID,
				"status", view.Status,
				"ready", "yes",
				"text_len", strconv.Itoa(len(view.Message.Content)),
				"attachments", strconv.Itoa(len(view.Message.Attachments)),
				"handoff", traceYes(view.DesktopHandoff),
				"attention", view.AttentionReason,
				"polls", strconv.Itoa(polls),
			)
		}
		s.rememberDesktopRunProgress(state, view)
		bodyErr := view.Error
		if strings.EqualFold(strings.TrimSpace(view.Status), "cancelled") {
			bodyErr = ""
		}
		body := desktopCommandBody{
			Text:        view.Message.Content,
			Error:       bodyErr,
			Handoff:     view.DesktopHandoff,
			Attention:   view.AttentionReason,
			Metadata:    desktopSettleMeta(view.Message.Metadata, view.Metadata),
			Attachments: view.Message.Attachments,
			Waiting:     strings.TrimSpace(job.ClientMessageID) != "",
			Turn:        desktopTurnOf(job.ClientMessageID, job.RunID),
		}
		// The run is terminal and the receipt is still pending. The body Hub
		// can see is the pre-receipt save: task_outcome may already say done,
		// and the message may be absent. That is not a finished task and not
		// a quiet success.
		if !view.DesktopReady && strings.TrimSpace(view.Metadata["receipt_pending"]) == "1" {
			if body.Metadata == nil {
				body.Metadata = map[string]string{}
			}
			if o := desktopTaskOutcome(body.Metadata[desktopTaskOutcomeKey]); o == "" || o == "done" {
				body.Metadata[desktopTaskOutcomeKey] = "unverified"
			}
			if strings.TrimSpace(body.Text) == "" && len(body.Attachments) == 0 {
				body.Waiting = true
			}
		}
		if view.DesktopHandoff && !job.Isolated && !job.Opened && strings.TrimSpace(job.Novnc) == "" {
			if url, did, openErr := s.openDesktop(context.Background(), job.TenantID, job.UserID, job.InstanceID, job.BotID); openErr == nil {
				job.Novnc, job.Opened = url, did
			}
		}
		// A stop this Hub was told about is the reason the reader needs:
		// the run's own error only says that it stopped. The reason is read
		// before the settle, because the settle overwrites it.
		recorded := s.desktopRunRecordedReason(job.TenantID, job.UserID, job.BotID, job.RunID)
		body.CallErr = desktopTerminalMiss(job.RunID, view.Status, body.Text, desktopRunEffectiveReason(recorded, bodyErr), body.Handoff)
		body.DesktopUser = job.DesktopUser
		// A delegated worker run or hub-started internal wake (xdel-, xroom-,
		// xwake-, xcollab-) was not asked in the 1:1 human chat. Mark it
		// delivered atomically with done so a GUI pending-delivery poll or
		// sayUnfetchedResultLater can never leak an internal/group-room turn
		// into the 1:1 chat. Also clear Waiting when such a wake succeeded
		// cleanly without a 1:1 DM text (it answered via notify_main/say), so
		// settleDesktopCommand treats it as a quiet success instead of a
		// bogus "run ended without a result" failure.
		isDelegated := strings.HasPrefix(strings.TrimSpace(job.ClientMessageID), "xdel-") || s.desktopRunBelongsToDelegate(job.TenantID, job.UserID, job.BotID, job.RunID)
		isHubInternal := isDelegated || hubStartedTurn(job.ClientMessageID)
		if isHubInternal && body.CallErr == nil && strings.TrimSpace(body.Error) == "" && strings.EqualFold(strings.TrimSpace(view.Status), "succeeded") {
			body.Waiting = false
		}
		reply, settleErr := s.settleDesktopCommand(job.TenantID, job.UserID, job.BotID, job.InstanceID, job.Novnc, job.Opened, body)
		state.mu.Lock()
		state.reply = reply
		state.err = settleErr
		state.done = true
		if isHubInternal {
			state.delivered = true
		}
		state.finished = time.Now()
		state.mediaFetched = true
		state.status = strings.TrimSpace(view.Status)
		if state.status == "" {
			state.status = "succeeded"
		}
		runStatus := state.status
		session := state.session
		state.mu.Unlock()
		s.runPauses.Delete(runPauseKey(job.TenantID, job.UserID, job.BotID, job.RunID))
		if keepErr := s.keepDesktopRunMedia(job.TenantID, job.UserID, job.BotID, job.RunID, reply.Images, reply.Files); keepErr != nil {
			log.Printf("[desktop-run-media] keep run=%s: %v", job.RunID, keepErr)
		}
		if settleErr != nil {
			// The client acks this result and the admit record is deleted.
			// The continuation mark has to remember the failure itself, or
			// the next 继续 is told the handoff already finished.
			s.noteDesktopContinueFailed(job.TenantID, job.UserID, job.BotID, job.ClientMessageID)
		}
		s.noteDesktopAskOwner(job.TenantID, job.UserID, job.BotID, session, reply)
		s.persistDesktopTasks(job.TenantID)
		s.reportDelegateRunEnd(job.TenantID, job.UserID, job.BotID, job.RunID, runStatus, reply, settleErr)
		// The desktop is free again: start the next queued delegate or wake,
		// and any message this bot was holding for a free slot.
		s.kickDispatch(job.TenantID, job.UserID)
		s.drainDesktopQueue(job.TenantID, job.UserID, job.BotID)
		// Cover the normal xdel- key, hub-started internal wakes, and the
		// readmit path (empty ClientMessageID) that still belongs to a
		// delegate note.
		if isHubInternal {
			_ = s.AckDesktopTask(context.Background(), job.TenantID, job.UserID, job.BotID, job.RunID)
		} else {
			s.sayUnfetchedResultLater(job.TenantID, job.UserID, job.BotID, job.RunID, reply)
		}
		traceBot(job.BotID, "post_end", settleErr,
			"instance", job.InstanceID,
			"run", job.RunID,
			"phase", job.Phase,
			"text_len", fmt.Sprintf("%d", len(reply.Text)),
			"images", fmt.Sprintf("%d", len(reply.Images)),
			"handoff", traceYes(reply.Handoff),
			"attention", reply.AttentionReason,
			"ask", traceYes(reply.AskUserQuestion != "" || reply.AskUserSecretName != ""),
			"dur_ms", traceMS(time.Since(job.Started)),
		)
		return
	}
}

// rememberDesktopRunActivity keeps the latest step phrase for the GUI poll.
// The watcher already reads the run, so this does not add a request. An
// empty or rejected phrase clears the previous one.
func (s *Service) rememberDesktopRunProgress(state *desktopAdmitState, view desktopRunView) {
	if state == nil {
		return
	}
	where := strings.TrimSpace(view.ProgressWhere)
	next := strings.TrimSpace(view.ProgressNext)
	open := strings.TrimSpace(view.ProgressOpen)
	if where == "" && next == "" && open == "" {
		return
	}
	state.mu.Lock()
	state.progressWhere = where
	state.progressNext = next
	state.progressOpen = open
	state.mu.Unlock()
}

// noteDesktopRunSeen records that the watcher just read this run as still going.
func (s *Service) noteDesktopRunSeen(state *desktopAdmitState) {
	if state == nil {
		return
	}
	now := s.now()
	state.mu.Lock()
	state.seen = now
	state.mu.Unlock()
}

func (s *Service) rememberDesktopScan(state *desktopAdmitState, reason, direction string) {
	if state == nil {
		return
	}
	reason = strings.TrimSpace(reason)
	direction = strings.TrimSpace(direction)
	if direction != "to_android" && direction != "to_gui" {
		reason, direction = "", ""
	}
	state.mu.Lock()
	state.scanReason = reason
	state.scanDirection = direction
	state.mu.Unlock()
}

func (s *Service) rememberDesktopRunActivity(state *desktopAdmitState, activity string) {
	if state == nil {
		return
	}
	activity = desktopRunActivityText(activity)
	state.mu.Lock()
	state.activity = activity
	state.mu.Unlock()
}

// desktopRunStatusLineMax bounds the status text kept for a run.
const desktopRunStatusLineMax = 300

func (s *Service) rememberDesktopRunStatusLine(state *desktopAdmitState, line string) {
	if state == nil {
		return
	}
	line = strings.Join(strings.Fields(line), " ")
	if r := []rune(line); len(r) > desktopRunStatusLineMax {
		line = string(r[:desktopRunStatusLineMax])
	}
	state.mu.Lock()
	state.statusLine = line
	state.mu.Unlock()
}

func (s *Service) rememberDesktopRunProcess(state *desktopAdmitState, lines []string) {
	if state == nil {
		return
	}
	var kept []string
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		if r := []rune(line); len(r) > desktopRunStatusLineMax {
			line = string(r[:desktopRunStatusLineMax])
		}
		kept = append(kept, line)
		if len(kept) == 40 {
			break
		}
	}
	state.mu.Lock()
	state.process = kept
	state.mu.Unlock()
}

func (s *Service) DesktopRunProcess(tenantID, userID, botID, runID string) []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	s.mu.Unlock()
	if state == nil {
		return nil
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.done || len(state.process) == 0 {
		return nil
	}
	return append([]string(nil), state.process...)
}

// DesktopRunStatusLine is the live status cached for a run still going.
func (s *Service) DesktopRunStatusLine(tenantID, userID, botID, runID string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	s.mu.Unlock()
	if state == nil {
		return ""
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.done {
		return ""
	}
	return state.statusLine
}

// DesktopRunActivity is the step phrase cached for a run that is still going.
// A finished run answers with its reply instead, so this is empty then.
func (s *Service) DesktopRunActivity(tenantID, userID, botID, runID string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	s.mu.Unlock()
	if state == nil {
		return ""
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.done {
		return ""
	}
	return state.activity
}

// DesktopRunScan is the pending GUI scan popup for a run that is still going.
func (s *Service) DesktopRunScan(tenantID, userID, botID, runID string) (string, string) {
	if s == nil {
		return "", ""
	}
	s.mu.Lock()
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	s.mu.Unlock()
	if state == nil {
		return "", ""
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return strings.TrimSpace(state.scanReason), strings.TrimSpace(state.scanDirection)
}

func (s *Service) readAdmittedDesktopRun(job admittedDesktopFollow, path string) (desktopRunView, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	fresh, token, err := s.tokenForBot(ctx, job.TenantID, job.UserID, job.BotID)
	if err != nil {
		return desktopRunView{}, err
	}
	var view desktopRunView
	if err := s.authAsOwner(ctx, job.TenantID, job.UserID, &fresh, &token, http.MethodGet, path, nil, &view); err != nil {
		return desktopRunView{}, err
	}
	return view, nil
}

// SupplementDesktopRun forwards supplementary input to a run MaClawSrv still
// reports as running.
//
// Ownership is resolved here, from the caller's own record, and the run is
// named explicitly: nothing about the request body can choose which run
// receives it. A run that already finished is reported as such instead of
// quietly accepting text nobody will read.
func (s *Service) SupplementDesktopRun(ctx context.Context, tenantID, userID, botID, runID, content string) (SupplementResult, error) {
	if s == nil {
		return SupplementResult{}, ErrSettingsUnavailable
	}
	runID = strings.TrimSpace(runID)
	content = strings.TrimSpace(content)
	if runID == "" {
		return SupplementResult{}, ErrNotFound
	}
	if content == "" {
		return SupplementResult{}, fmt.Errorf("%w: supplement is required", ErrInvalidInput)
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return SupplementResult{}, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return SupplementResult{}, ErrNotFound
	}
	botID = rec.Bots[index].ID
	instanceID := strings.TrimSpace(rec.Bots[index].InstanceID)
	if instanceID == "" {
		return SupplementResult{}, ErrNotFound
	}
	// Prefer the local admit ledger, but also allow live runs MaClawSrv is
	// driving for this bot (such as timer/schedule runs or runs that survived
	// a Hub restart) once verified under the owner's principal and bot_id.
	s.mu.Lock()
	_, admitted := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, rec.Bots[index].NodeID)
	if err != nil {
		return SupplementResult{}, err
	}
	if !admitted {
		var view desktopRunView
		runPath := "/api/v1/instances/" + url.PathEscape(instanceID) + "/runs/" + url.PathEscape(runID)
		if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, runPath, nil, &view); err != nil {
			return SupplementResult{}, ErrNotFound
		}
		if owner := strings.TrimSpace(view.Metadata["bot_id"]); owner != "" && owner != botID {
			return SupplementResult{}, ErrNotFound
		}
		if desktopRunTerminal(view.Status) {
			return SupplementResult{}, ErrNotFound
		}
	}
	var raw struct {
		SupplementResult
		Accepted *bool `json:"accepted"`
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID) + "/runs/" + url.PathEscape(runID) + "/supplement"
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodPost, path, map[string]string{"content": content}, &raw); err != nil {
		if !admitted {
			return SupplementResult{}, ErrNotFound
		}
		return SupplementResult{}, err
	}
	out := raw.SupplementResult
	if raw.Accepted != nil {
		out.Accepted = *raw.Accepted
	} else {
		// Older servers/mocks return 200 OK {"ok":true} without an explicit
		// "accepted" field; treat those as accepted unless state is "missed".
		out.Accepted = !strings.EqualFold(strings.TrimSpace(out.State), "missed")
	}
	return out, nil
}

func supplementDelivered(res SupplementResult, err error) bool {
	return err == nil && res.Accepted && !strings.EqualFold(strings.TrimSpace(res.State), "missed")
}

// DesktopRunSupplement is one supplementary instruction's final state as
// MaClawSrv recorded it. State is queued, applied, or missed, and Content is
// kept so the client can offer the exact words again when the run ended
// before they were used (design doc §3.1d 问题 6). The content travels in the
// response only; it is never written to a log or durable store.
type DesktopRunSupplement struct {
	ID      string `json:"id"`
	RunID   string `json:"run_id"`
	State   string `json:"state"`
	Content string `json:"content"`
}

// DesktopRunSupplements reports the final state of the supplements recorded
// for one run, so the client can tell the person which reached the loop and
// which arrived too late.
//
// Ownership resolves from the caller's own bot record, not from the desktop
// admit ledger: the question is asked after the run has finished, exactly when
// the admit record is being swept away. Scoping is still strict — the run id
// is resolved inside MaClawSrv against the same tenant, user and instance, so
// another principal's run answers not-found and reveals nothing.
func (s *Service) DesktopRunSupplements(ctx context.Context, tenantID, userID, botID, runID string) ([]DesktopRunSupplement, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, ErrNotFound
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return nil, ErrNotFound
	}
	instanceID := strings.TrimSpace(rec.Bots[index].InstanceID)
	if instanceID == "" {
		return nil, ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, rec.Bots[index].NodeID)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []DesktopRunSupplement `json:"items"`
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID) + "/runs/" + url.PathEscape(runID) + "/supplements"
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// CancelDesktopRun stops a run MaClawSrv still reports as running.
//
// Ownership is resolved exactly as it is for a supplement: the caller's own
// record names the instance, the run is named explicitly, and this service must
// have admitted it for this bot. Without this route a person could start desktop
// work but never stop it, which is why it travels with the supplement route
// rather than behind it.
func (s *Service) CancelDesktopRun(ctx context.Context, tenantID, userID, botID, runID string) error {
	return s.CancelDesktopRunWithReason(ctx, tenantID, userID, botID, runID, "")
}

// CancelDesktopRunWithReason stops a run and records why it stopped. The
// reason is what the person and the bot that delegated the work are told: a
// run that stops without one leaves them with nothing to act on (2026-12-07,
// Bot 2's cancelled test run reached nobody).
func (s *Service) CancelDesktopRunWithReason(ctx context.Context, tenantID, userID, botID, runID, reason string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ErrNotFound
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return ErrNotFound
	}
	botID = rec.Bots[index].ID
	instanceID := strings.TrimSpace(rec.Bots[index].InstanceID)
	if instanceID == "" {
		return ErrNotFound
	}
	s.mu.Lock()
	_, admitted := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, rec.Bots[index].NodeID)
	if err != nil {
		return err
	}
	var out struct {
		Status string `json:"status"`
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID) + "/runs/" + url.PathEscape(runID) + "/cancel"
	// The reason goes to MaClawSrv as well. The run's own record is where
	// the stop is read back from, and a bare "run cancelled" there leaves
	// every reader — this Hub included — with nothing to act on.
	var body map[string]string
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		body = map[string]string{"reason": trimmed}
	}
	err = s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodPost, path, body, &out)
	if err != nil && !admitted {
		// A run this Hub does not follow (left running by a restart) is
		// closed on MaClawSrv under the owner's own principal and the bot's
		// own instance. Anything MaClawSrv refuses is not this bot's run.
		return ErrNotFound
	}
	if err == nil {
		// Only the reason is recorded here. The cancel is a request: the
		// run has not ended yet, and it ends when MaClawSrv says so.
		// Marking it done at request time would swallow the real result
		// — the ledger would claim the run is finished and delivered
		// while it is still running, and the result would never reach
		// anybody.
		s.noteDesktopRunReason(tenantID, userID, botID, runID, reason)
		s.runPauses.Delete(runPauseKey(tenantID, userID, botID, runID))
	}
	return err
}

// SaveBotPreference stores a durable preference on the user's own instance.
//
// Desktop work runs on the server, so the executor only ever reads the copy
// there; keeping a preference on the client would leave future tasks unaware
// of it. The write is a no-op for a bot with no instance rather than an error,
// because a preference is a hint and must never break a turn that is trying to
// record one.
func (s *Service) SaveBotPreference(ctx context.Context, tenantID, userID, botID, content string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return ErrNotFound
	}
	instanceID := strings.TrimSpace(rec.Bots[index].InstanceID)
	if instanceID == "" {
		return ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, rec.Bots[index].NodeID)
	if err != nil {
		return err
	}
	var out struct {
		ID string `json:"id"`
	}
	// The preference belongs to this bot: it is filed in the bot's own
	// memory scope, so the account's other bots do not answer with it.
	body := map[string]string{"content": content, "category": "preference", "bot_id": botID}
	return s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodPost, "/api/v1/memory", body, &out)
}

// WithdrawBotPreference removes the durable preferences recorded for this
// person's instance.
//
// It exists because a preference is withdrawn in conversation — a persona of
// "-" — and the server copy is the one the worker reads. A withdrawal that
// cleared only the client would leave future work honouring something the
// person had already taken back, with nothing on screen to explain it.
//
// Removal is by category rather than by id because the client never kept the
// server's entry ids. An instance with none to remove is a no-op.
func (s *Service) WithdrawBotPreference(ctx context.Context, tenantID, userID, botID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return ErrNotFound
	}
	instanceID := strings.TrimSpace(rec.Bots[index].InstanceID)
	if instanceID == "" {
		return ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, rec.Bots[index].NodeID)
	if err != nil {
		return err
	}
	// Deleting shifts later entries into earlier pages, so each round reads the
	// head of the list again and stops when nothing is left. The bound is a
	// guard against a store that keeps answering with something: a preference is
	// a hint, and it must not turn into an unbounded delete loop.
	var listed struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	for rounds := 0; rounds < botPreferenceWithdrawRounds; rounds++ {
		listed.Items = nil
		// Only this bot's own preferences are withdrawn: the account's
		// other bots keep theirs.
		listPath := "/api/v1/memory?category=preference&bot_id=" + url.QueryEscape(botID)
		if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, listPath, nil, &listed); err != nil {
			return err
		}
		if len(listed.Items) == 0 {
			return nil
		}
		for _, item := range listed.Items {
			id := strings.TrimSpace(item.ID)
			if id == "" {
				continue
			}
			deletePath := "/api/v1/memory/" + url.PathEscape(id) + "?bot_id=" + url.QueryEscape(botID)
			if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodDelete, deletePath, nil, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// SupplementResult is MaClawSrv's answer to one supplementary instruction.
type SupplementResult struct {
	SupplementID string `json:"supplement_id"`
	Accepted     bool   `json:"accepted"`
	State        string `json:"state"`
	Detail       string `json:"detail"`
	RunID        string `json:"run_id,omitempty"`
}

// DesktopRunResult is the reply for a run AdmitDesktopMessage already accepted.
// done is false while that run is still going. A missing run is not found.
//
// The admit ledger is in memory, so a Hub that restarted mid-run has no
// entry for work MaClawSrv is still driving. Rather than answer "bot not
// found" — which stranded the reply of a run that was very much alive — the
// miss asks MaClawSrv directly: a finished run is settled from its recorded
// result, a running one is adopted back into the ledger and watched, and
// only a run MaClawSrv does not know either is not found.
func (s *Service) DesktopRunResult(ctx context.Context, tenantID, userID, botID, runID string) (Reply, bool, error) {
	if s == nil {
		return Reply{}, false, ErrSettingsUnavailable
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return Reply{}, false, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return Reply{}, false, ErrNotFound
	}
	botID = rec.Bots[index].ID
	instanceID := strings.TrimSpace(rec.Bots[index].InstanceID)
	s.mu.Lock()
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	s.mu.Unlock()
	if state == nil {
		if instanceID == "" {
			return Reply{}, false, ErrNotFound
		}
		return s.readmitDesktopRun(ctx, tenantID, userID, botID, instanceID, runID)
	}
	state.mu.Lock()
	if !state.done {
		state.mu.Unlock()
		return Reply{}, false, nil
	}
	// A reply restored from the text pin keeps no media bytes; MaClawSrv
	// still holds them until the run is reaped. Refill on demand, the same
	// read the pending-delivery path performs — a journal line that only
	// carried attachment ids relies on this fetch.
	if !state.mediaFetched && state.instanceID != "" &&
		len(state.reply.Images) == 0 && len(state.reply.Files) == 0 &&
		desktopMediaDue(state.mediaNext, s.now()) {
		instanceID := state.instanceID
		state.mu.Unlock()
		if s.refillDesktopRunMedia(ctx, tenantID, userID, state, instanceID, runID) {
			s.persistDesktopTasks(tenantID)
		}
		state.mu.Lock()
	}
	defer state.mu.Unlock()
	return state.reply, true, state.err
}

// readmitDesktopRun answers one run the admit ledger no longer holds, from
// MaClawSrv itself. A finished run settles from its recorded result; a
// running one is adopted back so the watcher this Hub does have finishes
// it. An unreachable MaClawSrv is reported as the error it is — the run may
// still be going, and the caller's poll already treats that as "ask again".
func (s *Service) readmitDesktopRun(ctx context.Context, tenantID, userID, botID, instanceID, runID string) (Reply, bool, error) {
	view, err := s.readDesktopRunFromSrv(ctx, tenantID, userID, botID, instanceID, runID)
	if err != nil {
		if errors.Is(err, ErrSrvNotFound) {
			return Reply{}, false, ErrNotFound
		}
		// MaClawSrv could not be asked, so nothing was learned about the run.
		// A Hub that restarted has no ledger entry for work that may still be
		// driving the desktop, and the only evidence is absent — not negative.
		// Reporting the transport failure here would end the caller's poll and
		// strand that run the same way the 404 did, so this Hub answers "still
		// running" and lets the next poll look again. The caller's own read
		// budget is what ends a run nobody can verify, not a fabricated reply.
		traceBot(botID, "run_readmit_unverified", err,
			"instance", instanceID,
			"run", runID,
		)
		return Reply{}, false, nil
	}
	if !desktopRunTerminal(view.Status) {
		novnc, _, watchErr := s.DesktopWatch(ctx, tenantID, userID, botID)
		if watchErr != nil {
			novnc = ""
		}
		desktopUser, _ := s.desktopUserOf(tenantID, userID, botID)
		s.followAdmittedDesktopRun(admittedDesktopFollow{
			TenantID:    tenantID,
			UserID:      userID,
			BotID:       botID,
			InstanceID:  instanceID,
			Novnc:       novnc,
			RunID:       runID,
			Task:        clipDesktopRunes(desktopServerRunTaskMeta(view.Metadata), 500),
			Started:     time.Now(),
			DesktopUser: desktopUser,
		})
		traceBot(botID, "run_readmit", nil,
			"instance", instanceID,
			"run", runID,
			"status", view.Status,
		)
		return Reply{}, false, nil
	}
	// A run this Hub keeps reading back without a ledger entry to answer
	// from is a loop: the same terminal state, read again and again. It ran
	// 123 times for Bot 2's cancelled test run (2026-12-07), once every
	// eleven seconds. Past the cap the run is not read again, and the
	// answer is what the ledger already knows.
	//
	// Only a terminal read counts. A read that failed teaches this Hub
	// nothing about the run, and counting it would let a MaClawSrv that is
	// briefly unreachable burn the cap — five flaky reads would then strand
	// a run whose result was never looked at.
	if s.noteDesktopReadmit(tenantID, userID, botID, runID) {
		return s.readmitKnownReply(tenantID, userID, botID, runID)
	}
	novnc, _, watchErr := s.DesktopWatch(ctx, tenantID, userID, botID)
	if watchErr != nil {
		novnc = ""
	}
	bodyErr := view.Error
	if strings.EqualFold(strings.TrimSpace(view.Status), "cancelled") {
		bodyErr = ""
	}
	body := desktopCommandBody{
		Text:        view.Message.Content,
		Error:       bodyErr,
		Handoff:     view.DesktopHandoff,
		Attention:   view.AttentionReason,
		Metadata:    desktopSettleMeta(view.Message.Metadata, view.Metadata),
		Attachments: view.Message.Attachments,
		Waiting:     strings.TrimSpace(view.Message.Metadata["client_message_id"]) != "",
		Turn:        desktopTurnOf(view.Message.Metadata["client_message_id"], runID),
	}
	body.CallErr = desktopTerminalMiss(runID, view.Status, body.Text, bodyErr, body.Handoff)
	body.DesktopUser = s.admittedDesktopUser(tenantID, userID, botID, runID)
	// Settling is claimed, not repeated. The caller polls again whenever the
	// answer was lost, and the desktop bookkeeping inside settle does not
	// survive being run twice.
	// The reason this Hub already knows about this run, if any. It is read
	// before the settle, because a failed settle drops the entry that holds
	// it.
	recorded := s.desktopRunRecordedReason(tenantID, userID, botID, runID)
	clientMessageID := desktopServerRunClientMessageID(view.Message.Metadata, view.Metadata)
	// Suppress 1:1 DM pending-delivery re-injection when the readmitted run is
	// a hub-started internal/group-room wake (xroom-, xwake-, xdel-, xcollab-),
	// a run this Hub already acked/claimed earlier, or a historical run whose
	// completed_at is older than the recent-delivery window. The direct caller
	// of DesktopRunResult still receives the reply, while
	// PendingDesktopDeliveries will never resurrect a stale/internal turn into
	// the human chat.
	staleTerminal := view.CompletedAt != nil && !view.CompletedAt.IsZero() && s.now().Sub(*view.CompletedAt) > desktopServerRunRecent
	suppressDelivery := hubStartedTurn(clientMessageID) ||
		s.desktopRunBelongsToDelegate(tenantID, userID, botID, runID) ||
		s.desktopServerRunKnown(tenantID, userID, runID) ||
		staleTerminal
	reply, settled, settleErr := s.settleAdmittedDesktopRunWithOptions(tenantID, userID, botID, runID, clientMessageID, suppressDelivery, func() (Reply, error) {
		return s.settleDesktopCommand(tenantID, userID, botID, instanceID, novnc, false, body)
	})
	if settled {
		s.noteDesktopTaskStatus(tenantID, userID, botID, instanceID, runID, view.Status)
	}
	if settleErr != nil && desktopRunTerminal(view.Status) {
		// The run is over and it says why. Settling it fails because a
		// terminal run has no result text, and a failed settle drops the
		// entry — so the next poll reads MaClawSrv again for the same
		// answer, forever. The entry is kept, with the reason on it: that
		// ends the loop, and the reason is what the person and the bot
		// that delegated the work are told (2026-12-07, Bot 2).
		// This Hub may know why the run was stopped, and the run's own
		// error may say only that it stopped. The reader needs the reason,
		// and both when the run's own error says more.
		reason := desktopRunEffectiveReason(recorded, view.Error)
		if reason != "" {
			quiet := desktopRunFailureIsQuiet(reason)
			s.noteDesktopRunFailure(tenantID, userID, botID, runID, instanceID, view.Status, reason, quiet)
			if !quiet {
				// The reason is the answer: the run is over and it says
				// why. A stop the person asked for keeps the bare wording
				// and stays quiet.
				reply = Reply{Text: reason, SendToUser: reason}
				settleErr = nil
				settled = true
			}
		}
	}
	// The name the task list shows is recorded on the entry that survives:
	// a failed settle drops the entry and the failure block builds a new one,
	// so this has to come after it. An entry without a name cannot be matched
	// by a status question, which is the symptom this whole chain exists to
	// remove (2026-12-07, Bot 9).
	s.noteDesktopRunTask(tenantID, userID, botID, runID, desktopServerRunTaskMeta(view.Metadata))
	traceBot(botID, "run_readmit", settleErr,
		"instance", instanceID,
		"run", runID,
		"status", view.Status,
		"settled", traceYes(settled),
		"text_len", fmt.Sprintf("%d", len(reply.Text)),
	)
	return reply, settled, settleErr
}

// readDesktopRunFromSrv reads one run straight from MaClawSrv, the way the
// watcher does, for a run this Hub never admitted.
func (s *Service) readDesktopRunFromSrv(ctx context.Context, tenantID, userID, botID, instanceID, runID string) (desktopRunView, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, err := s.tokenForBot(ctx, tenantID, userID, botID)
	if err != nil {
		return desktopRunView{}, err
	}
	var view desktopRunView
	path := "/api/v1/instances/" + url.PathEscape(instanceID) + "/runs/" + url.PathEscape(runID)
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, path, nil, &view); err != nil {
		return desktopRunView{}, err
	}
	return view, nil
}

// desktopAdmitBot is the bot id inside an admit key under userPrefix.
func desktopAdmitBot(key, userPrefix string) string {
	rest := strings.TrimPrefix(key, userPrefix)
	if i := strings.Index(rest, "\x00"); i >= 0 {
		return rest[:i]
	}
	return rest
}

// primaryBotOf is this user's main/router bot id (empty when none).
func (s *Service) primaryBotOf(tenantID, userID string) string {
	if s == nil {
		return ""
	}
	rec, err := s.load(context.Background(), tenantID)
	if err != nil {
		return ""
	}
	return primaryBotID(rec, userID)
}

// botDesktopUsers maps a bot id to the desktop user its commands drive:
// the owner for shared bots, owner+bot for isolated ones.
func (s *Service) botDesktopUsers(tenantID, userID string) func(string) string {
	bots := map[string]string{}
	if rec, err := s.load(context.Background(), tenantID); err == nil {
		for _, b := range rec.Bots {
			if botNone(b) {
				// A bot with no desktop must not share the owner's admit
				// lock, and nothing here is sent to desktopd.
				bots[b.ID] = "none\x00" + b.ID
				continue
			}
			bots[b.ID] = desktopUserForBot(userID, b)
		}
	}
	owner, _ := desktop.SplitDesktopUser(userID)
	return func(botID string) string {
		if u, ok := bots[strings.TrimSpace(botID)]; ok {
			return u
		}
		return owner
	}
}

// noteDesktopAskOwner remembers the conversation a later message may
// continue. A run that ended asking the person keeps the next message for
// desktopAskOwnerFor. A finished task thread stays sticky for
// desktopRecentThreadFor, even when it did not ask, so a follow-up about
// that work goes back to the same thread. A finish in the main conversation
// that did not ask leaves a recent thread's claim alone.
func (s *Service) noteDesktopAskOwner(tenantID, userID, botID, session string, reply Reply) {
	session = strings.TrimSpace(session)
	botID = strings.TrimSpace(botID)
	if s == nil || session == "" {
		return
	}
	asks := strings.TrimSpace(reply.AskUserQuestion) != "" || strings.TrimSpace(reply.AskUserSecretName) != "" ||
		desktopTaskChoiceLine(reply.AskUserOptionsJSON) != ""
	key := desktopAdmitKey(tenantID, userID, botID, "")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.botRuntimeClosedLocked(tenantID, userID, botID) {
		return
	}
	if s.desktopAskSession == nil {
		s.desktopAskSession = map[string]desktopAskOwner{}
	}
	if asks {
		s.desktopAskSession[key] = desktopAskOwner{session: session, at: s.now(), asks: true}
		s.ensureDesktopHydrated(tenantID)
		s.persistDesktopState(tenantID)
		return
	}
	if desktopSessionIsThread(botID, session) {
		s.desktopAskSession[key] = desktopAskOwner{session: session, at: s.now(), asks: false}
		s.ensureDesktopHydrated(tenantID)
		s.persistDesktopState(tenantID)
		return
	}
	if owner, ok := s.desktopAskSession[key]; ok && owner.session == session {
		delete(s.desktopAskSession, key)
		s.ensureDesktopHydrated(tenantID)
		s.persistDesktopState(tenantID)
	}
}

// stickyDesktopSession is the conversation still holding the next message
// of this bot, if its window has not run out. Callers hold s.mu.
func (s *Service) stickyDesktopSession(botPrefix string, now time.Time) (string, bool) {
	if s == nil {
		return "", false
	}
	owner, ok := s.desktopAskSession[botPrefix]
	if !ok || strings.TrimSpace(owner.session) == "" {
		return "", false
	}
	window := desktopRecentThreadFor
	if owner.asks {
		window = desktopAskOwnerFor
	}
	if now.Sub(owner.at) > window {
		delete(s.desktopAskSession, botPrefix)
		return "", false
	}
	return owner.session, true
}
