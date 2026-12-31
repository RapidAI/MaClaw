package botmgmt

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/desktoppool"
)

// A bot's waiting messages. The GUI used to keep this queue. Hub keeps it
// so a full bot, or a person who still has the keyboard, does not lose the
// next message. At most desktopQueueMax items. Waiting intent expires into a
// visible gave_up outcome instead of executing after it has gone stale.

const (
	desktopQueueMax = 20
	// desktopQueueTTL is the backstop for server-started work. A person's
	// interactive instruction has the shorter interactive TTL below: executing
	// it many hours later is not reliability, it is a stale side effect.
	desktopQueueTTL = 6 * time.Hour
	// desktopQueueWaitMemory marks a message parked because the container
	// was over the memory line. It is not inferred from the ack text.
	desktopQueueWaitMemory = "memory"
)

// desktopInteractiveQueueTTL bounds a chat-initiated queued instruction. It
// is deliberately longer than normal busy/memory waits but short enough that
// the page, login, and user intent are still plausibly current when execution
// starts. desktopQueueOutcomeKeep keeps the terminal outcome retrievable after
// expiry so a closed GUI can still learn that the instruction did not run.
var (
	desktopInteractiveQueueTTL = time.Hour
	desktopQueueOutcomeKeep    = 24 * time.Hour
	// desktopQueueDrainEvery is the background reconciliation interval. It is
	// a var so tests can shrink the restart-recovery loop.
	desktopQueueDrainEvery = 30 * time.Second
	// desktopMemoryQueueMax is how long a memory-parked message stays queued.
	// Past it the person gets an outcome and the message is not started.
	desktopMemoryQueueMax = 2 * time.Minute
)

const desktopQueueExpiredOutcome = "排队时间太久，这条消息没有执行。请确认现在仍需要后再发一次。"

// ErrDesktopQueueFull means this bot already has desktopQueueMax messages waiting.
var ErrDesktopQueueFull = errors.New("这个 MBot 排队的事已经满了。")

type desktopQueueItem struct {
	ClientMessageID string `json:"client_message_id"`
	Content         string `json:"content"`
	// Lang is the operator's interface tag the original request carried, so
	// a replayed item answers in the same language it was parked in.
	Lang            string `json:"lang,omitempty"`
	Phase           string `json:"phase,omitempty"`
	ContinueSession string `json:"continue_session,omitempty"`
	Kind            string `json:"kind,omitempty"`
	RunID           string `json:"run_id,omitempty"`
	CommitmentID    string `json:"commitment_id,omitempty"`
	Answer          string `json:"answer,omitempty"`
	Instruction     string `json:"instruction,omitempty"`
	Ack             string `json:"ack,omitempty"`
	// Secrets ride with the queued message in memory only. They are not
	// written into the bot record (json "-"). They live as long as this
	// queued message, which is desktopQueueTTL, and are cleared once the
	// message is dispatched.
	Secrets map[string]string `json:"-"`
	// Continuation is the admit-time mark of a hand-back or resume turn. It
	// is persisted with the item so the replay still admits as one.
	Continuation bool      `json:"continuation,omitempty"`
	EnqueuedAt   time.Time `json:"enqueued_at"`
	Held         bool      `json:"held,omitempty"`
	State        string    `json:"state,omitempty"`
	// WaitKind is why the message is parked. desktopQueueWaitMemory is the
	// memory line. Empty means the ordinary busy or keyboard queue.
	WaitKind string `json:"wait_kind,omitempty"`
	// WaitSince is when the wait became a memory wait. The memory ceiling
	// is measured from here, not from the earlier busy-queue time.
	WaitSince time.Time `json:"wait_since,omitempty"`
	// Surface is who must hear a give-up. desktopQueueSurfaceNeedsUser means
	// the outcome must remain retrievable even if the original relay is gone.
	Surface string `json:"surface,omitempty"`
	// Outcome is the sentence once a memory wait has given up.
	Outcome string `json:"outcome,omitempty"`
	// NoteIDs are the mailbox notes one hub-started turn covers. A wake
	// can claim several; the client message id only names the first.
	NoteIDs []string `json:"note_ids,omitempty"`
	// Delivered means the give-up was shown. A second listing skips it.
	Delivered bool `json:"delivered,omitempty"`
	// queueEpoch is the desktopQueueEpoch of this bot when the item was
	// popped. It is not stored. A write-back after the bot is removed
	// carries the old value and is dropped.
	queueEpoch uint64 `json:"-"`
}

const desktopQueueSurfaceNeedsUser = "needs_user"

type queueSurfaceKey struct{}

func withQueueSurface(ctx context.Context, surface string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, queueSurfaceKey{}, strings.TrimSpace(surface))
}

func queueSurfaceFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	surface, _ := ctx.Value(queueSurfaceKey{}).(string)
	return strings.TrimSpace(surface)
}

// DesktopQueueView is what a relay polls.
type DesktopQueueView struct {
	State    string `json:"state"`
	RunID    string `json:"run_id,omitempty"`
	Held     bool   `json:"held"`
	Position int    `json:"position"`
	Outcome  string `json:"outcome,omitempty"`
}

func desktopQueueKey(tenantID, userID, botID string) string {
	return strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(userID) + "\x00" + strings.TrimSpace(botID)
}

func (s *Service) ensureQueueDrainLoop() {
	if s == nil || s.queueDrainOff {
		return
	}
	s.queueDrainOnce.Do(func() {
		go s.desktopQueueLoop()
	})
}

func (s *Service) done() <-chan struct{} {
	if s == nil {
		return nil
	}
	s.closeMu.Lock()
	if s.closeCh == nil {
		s.closeCh = make(chan struct{})
	}
	ch := s.closeCh
	s.closeMu.Unlock()
	return ch
}

// Close signals background loops (queue drain, dispatch sweep, run watchers)
// to exit cleanly during Hub shutdown. Safe to call multiple times.
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.closeMu.Lock()
	if s.closeCh == nil {
		s.closeCh = make(chan struct{})
	}
	select {
	case <-s.closeCh:
	default:
		close(s.closeCh)
	}
	s.closeMu.Unlock()
}

func (s *Service) sleepOrDone(d time.Duration) bool {
	if d <= 0 {
		select {
		case <-s.done():
			return false
		default:
			return true
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-s.done():
		return false
	}
}

func (s *Service) desktopQueueLoop() {
	t := time.NewTicker(desktopQueueDrainEvery)
	defer t.Stop()
	done := s.done()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			s.drainAllDesktopQueues()
		}
	}
}

func (s *Service) drainAllDesktopQueues() {
	if s == nil {
		return
	}
	s.mu.Lock()
	type pair struct{ tenant, user, bot string }
	var jobs []pair
	for key := range s.desktopQueues {
		parts := strings.Split(key, "\x00")
		if len(parts) != 3 {
			continue
		}
		jobs = append(jobs, pair{parts[0], parts[1], parts[2]})
	}
	s.mu.Unlock()
	for _, j := range jobs {
		s.drainDesktopQueue(j.tenant, j.user, j.bot)
	}
}

// ReleaseNodeQueue sends messages that were waiting on this node as soon as
// its tunnel is back. Bots on another node stay queued.
func (s *Service) ReleaseNodeQueue(tenantID, nodeID string) {
	if s == nil {
		return
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return
	}
	rec, err := s.load(context.Background(), tenantID)
	if err != nil {
		return
	}
	kicked := map[string]bool{}
	for _, bot := range rec.Bots {
		if strings.TrimSpace(bot.NodeID) != nodeID || strings.TrimSpace(bot.OwnerUserID) == "" {
			continue
		}
		s.drainDesktopQueue(tenantID, bot.OwnerUserID, bot.ID)
		if !kicked[bot.OwnerUserID] {
			kicked[bot.OwnerUserID] = true
			s.kickDispatch(tenantID, bot.OwnerUserID)
		}
	}
}

// enqueueDesktopMessage parks one message. A repeat of the same client
// message id returns the position it already has. held means the person
// still has the keyboard.
func (s *Service) enqueueDesktopMessage(tenantID, userID, botID string, item desktopQueueItem) (int, error) {
	if s == nil {
		return 0, ErrSettingsUnavailable
	}
	item.ClientMessageID = strings.TrimSpace(item.ClientMessageID)
	item.Content = strings.TrimSpace(item.Content)
	if item.ClientMessageID == "" || item.Content == "" {
		return 0, ErrInvalidInput
	}
	if item.EnqueuedAt.IsZero() {
		item.EnqueuedAt = s.now()
	}
	if item.Held {
		item.State = "held"
	} else if item.State == "" {
		item.State = "queued"
	}
	key := desktopQueueKey(tenantID, userID, botID)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Removal closes the queue. Creating the same id opens it again.
	// The epoch stays put, so this check is not the epoch.
	if _, closed := s.desktopQueueClosed[key]; closed {
		return 0, ErrNotFound
	}
	s.ensureDesktopHydrated(tenantID)
	expiredChanged := s.dropExpiredQueueLocked(key)
	items := s.desktopQueues[key]
	for i, existing := range items {
		if existing != nil && existing.ClientMessageID == item.ClientMessageID && (existing.State == "queued" || existing.State == "held") {
			if expiredChanged {
				s.persistDesktopState(tenantID)
			}
			return i + 1, nil
		}
	}
	waiting := 0
	for _, existing := range items {
		if existing != nil && (existing.State == "queued" || existing.State == "held") {
			waiting++
		}
	}
	if waiting >= desktopQueueMax {
		return 0, ErrDesktopQueueFull
	}
	if s.desktopQueues == nil {
		s.desktopQueues = map[string][]*desktopQueueItem{}
	}
	copied := item
	s.desktopQueues[key] = append(items, &copied)
	s.persistDesktopState(tenantID)
	s.ensureQueueDrainLoop()
	return waiting + 1, nil
}

// desktopQueuePersistedAlive is the storage retention rule. Active intent may
// stay for the server-side backstop; once it has become a terminal outcome it
// stays only for the delivery window. The shorter interactive expiry is a
// state transition, not a reason to erase evidence of that outcome.
func desktopQueuePersistedAlive(item *desktopQueueItem, now time.Time) bool {
	if item == nil {
		return false
	}
	age := now.Sub(item.EnqueuedAt)
	state := strings.TrimSpace(item.State)
	if state == "gave_up" || state == "done" {
		return age <= desktopQueueOutcomeKeep
	}
	return age <= desktopQueueTTL
}

func desktopQueueItemTTL(item *desktopQueueItem) time.Duration {
	if item == nil {
		return desktopQueueTTL
	}
	// Server-started delegates/wakes are continuation machinery rather than a
	// person's typed instruction. They keep the older long backstop because
	// the mailbox flow owns their user-visible outcome separately.
	if hubStartedTurn(item.ClientMessageID) || len(item.NoteIDs) > 0 {
		return desktopQueueTTL
	}
	return desktopInteractiveQueueTTL
}

// dropExpiredQueueLocked retires stale waiting intent instead of executing it
// much later. The outcome stays in the queue for a bounded delivery window:
// an actively polling GUI reads gave_up, while a GUI that was closed can pick
// the same outcome through pending deliveries after it returns. Only outcomes
// already delivered (or too old to be meaningful) are physically dropped.
// Callers hold s.mu; the return says the persisted queue changed.
func (s *Service) dropExpiredQueueLocked(key string) bool {
	items := s.desktopQueues[key]
	if len(items) == 0 {
		return false
	}
	now := s.now()
	changed := false
	kept := items[:0]
	for _, item := range items {
		if item == nil {
			changed = true
			continue
		}
		age := now.Sub(item.EnqueuedAt)
		state := strings.TrimSpace(item.State)
		if state == "" {
			state = "queued"
		}
		if state == "gave_up" || state == "done" {
			if item.Delivered || age > desktopQueueOutcomeKeep {
				changed = true
				continue
			}
			kept = append(kept, item)
			continue
		}
		// Only waiting intent expires. A running row is just the queue's
		// record of a turn that already started; ageing it into gave_up would
		// falsely tell the caller the started work never ran.
		if (state == "queued" || state == "held") && age > desktopQueueItemTTL(item) {
			item.State = "gave_up"
			item.Outcome = desktopQueueExpiredOutcome
			if item.Surface == "" {
				item.Surface = desktopQueueSurfaceNeedsUser
			}
			changed = true
		}
		kept = append(kept, item)
	}
	if s.desktopQueues == nil {
		s.desktopQueues = map[string][]*desktopQueueItem{}
	}
	s.desktopQueues[key] = kept
	return changed
}

// DesktopQueueStatus reports one parked or recently started message.
func (s *Service) DesktopQueueStatus(tenantID, userID, botID, clientMessageID string) DesktopQueueView {
	clientMessageID = strings.TrimSpace(clientMessageID)
	if s == nil || clientMessageID == "" {
		return DesktopQueueView{State: "missing"}
	}
	key := desktopQueueKey(tenantID, userID, botID)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	expiredChanged := s.dropExpiredQueueLocked(key)
	if expiredChanged || s.expireMemoryQueueLocked(key) {
		s.persistDesktopState(tenantID)
	}
	pos := 0
	for _, item := range s.desktopQueues[key] {
		if item == nil {
			continue
		}
		if item.State == "queued" || item.State == "held" {
			pos++
		}
		if item.ClientMessageID != clientMessageID {
			continue
		}
		state := item.State
		if state == "" {
			state = "queued"
		}
		viewState := state
		runID := item.RunID
		if state == "starting" {
			// Admission is in flight. Before the durable starting row existed
			// the item was already out of the queue at this point and the poll
			// called it running; keep that client-visible meaning.
			viewState = "running"
		}
		if state == "done" {
			// Control/chat/fold intents settle as "done" while still carrying
			// a leftover RunID (the run they steered, or a continuation they
			// folded into). Exposing that id makes the GUI waitDesktopBotRun
			// on a turn this message did not start — hanging on someone
			// else's live run, or replaying a finished result as this turn.
			// Admit-ledger "done" (queueAdmitLocked below) still returns the
			// real run id so a fast-finishing queued admit keeps its result.
			runID = ""
		}
		return DesktopQueueView{State: viewState, RunID: runID, Held: item.Held || state == "held", Position: pos, Outcome: item.Outcome}
	}
	if item := s.desktopStarting[desktopStartingKey(tenantID, userID, botID, clientMessageID)]; item != nil {
		return DesktopQueueView{State: "running", RunID: item.RunID}
	}
	if runID, done := s.queueAdmitLocked(tenantID, userID, botID, clientMessageID); runID != "" {
		state := "running"
		if done {
			state = "done"
		}
		return DesktopQueueView{State: state, RunID: runID}
	}
	return DesktopQueueView{State: "missing"}
}

// CancelDesktopQueueItem removes one still-parked message. An item already
// popped for admission is no longer cancellable here: it is about to have a
// run id, and the caller must cancel that run instead.
func (s *Service) CancelDesktopQueueItem(tenantID, userID, botID, clientMessageID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	clientMessageID = strings.TrimSpace(clientMessageID)
	if clientMessageID == "" {
		return ErrInvalidInput
	}
	key := desktopQueueKey(tenantID, userID, botID)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	expiredChanged := s.dropExpiredQueueLocked(key)
	items := s.desktopQueues[key]
	for i, item := range items {
		if item == nil || item.ClientMessageID != clientMessageID {
			continue
		}
		state := strings.TrimSpace(item.State)
		if state == "" {
			state = "queued"
		}
		if state != "queued" && state != "held" {
			return ErrDesktopBusy
		}
		kept := make([]*desktopQueueItem, 0, len(items)-1)
		kept = append(kept, items[:i]...)
		kept = append(kept, items[i+1:]...)
		if len(kept) == 0 {
			delete(s.desktopQueues, key)
		} else {
			s.desktopQueues[key] = kept
		}
		s.persistDesktopState(tenantID)
		return nil
	}
	if item := s.desktopStarting[desktopStartingKey(tenantID, userID, botID, clientMessageID)]; item != nil {
		return ErrDesktopBusy
	}
	if expiredChanged {
		s.persistDesktopState(tenantID)
	}
	return ErrNotFound
}

func (s *Service) queueAdmitLocked(tenantID, userID, botID, clientMessageID string) (string, bool) {
	prefix := desktopAdmitKey(tenantID, userID, botID, "")
	for key, state := range s.desktopAdmits {
		if state == nil || !strings.HasPrefix(key, prefix) {
			continue
		}
		state.mu.Lock()
		id := strings.TrimSpace(state.clientMessageID)
		runID := strings.TrimSpace(state.runID)
		done := state.done
		state.mu.Unlock()
		if id == clientMessageID && runID != "" {
			return runID, done
		}
	}
	return "", false
}

// expireDesktopQueue advances waiting intent whose lifetime has ended even
// when dispatch cannot currently be attempted (for example because the node
// or memory check returns before popDesktopQueue). Expiry is a state
// transition of its own; it must not depend on a free desktop.
func (s *Service) expireDesktopQueue(tenantID, userID, botID string) {
	if s == nil {
		return
	}
	key := desktopQueueKey(tenantID, userID, botID)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	if s.dropExpiredQueueLocked(key) {
		s.persistDesktopState(tenantID)
	}
}

// drainDesktopQueue starts parked messages whose bot has a free slot and
// whose person does not still have the keyboard. It is safe to call often.
func (s *Service) drainDesktopQueue(tenantID, userID, botID string) {
	if s == nil {
		return
	}
	key := desktopQueueKey(tenantID, userID, botID)
	s.expireDesktopQueue(tenantID, userID, botID)
	s.mu.Lock()
	if s.queueDraining == nil {
		s.queueDraining = map[string]bool{}
	}
	if s.queueDraining[key] {
		s.mu.Unlock()
		return
	}
	s.queueDraining[key] = true
	s.mu.Unlock()
	s.expireMemoryQueue(tenantID, userID, botID)
	s.expireNodeQueue(tenantID, userID, botID)
	noneBot := false
	nodeID := ""
	if rec, err := s.load(context.Background(), tenantID); err == nil {
		if i := indexOf(rec.Bots, botID); i >= 0 {
			noneBot = botNone(rec.Bots[i])
			nodeID = rec.Bots[i].NodeID
		}
	}
	defer func() {
		s.mu.Lock()
		delete(s.queueDraining, key)
		s.mu.Unlock()
	}()
	for {
		// A bot with no desktop does not use the container, so a full
		// desktop must not keep its parked messages waiting.
		if !noneBot {
			pressed, memErr := s.desktopMemoryState(desktoppool.WithComputer(context.Background(), nodeID), tenantID, userID)
			if nodeSessionMissing(memErr) {
				return
			}
			if pressed {
				s.noteQueueBlockedByMemory(tenantID, userID, botID)
				return
			}
		}
		item := s.popDesktopQueue(tenantID, userID, botID)
		if item == nil {
			return
		}
		s.foldItemIntoContinuation(tenantID, userID, botID, item)
		if err := s.dispatchQueuedItem(tenantID, userID, botID, item); err != nil {
			if strings.HasPrefix(strings.TrimSpace(item.ClientMessageID), "xcollab-") && isNonRetryableCollabWakeErr(err) {
				s.giveUpQueuedCollabItem(tenantID, userID, botID, item, err)
				continue
			}
			if err == ErrDesktopMemory {
				s.markItemMemoryWait(item)
			}
			// A queued replay is durable intent, not a best-effort callback.
			// Even an unclassified admission failure goes back to the front:
			// the turn key makes a retry idempotent, and the queue TTL is the
			// bounded terminal path. Dropping it here made the original chat
			// message vanish without either a run or a visible outcome.
			s.pushFrontDesktopQueue(tenantID, userID, botID, item)
			return
		}
	}
}

// nodeWaitKept keeps a message that was parked for a node when the srv
// record disappeared. Any other error still drops the item.
func nodeWaitKept(item *desktopQueueItem, err error) bool {
	if item == nil || item.WaitKind != desktopQueueWaitNode || err == nil {
		return false
	}
	return isNodeMissingSrvErr(err)
}

// giveUpQueuedCollabItem records a terminal gave_up state for a queued xcollab-
// message that failed with a non-retryable error (such as a deleted node
// binding) and posts an explicit failure line back to the collaboration thread
// so neither side stays stuck in an infinite retry loop.
func (s *Service) giveUpQueuedCollabItem(tenantID, userID, botID string, item *desktopQueueItem, cause error) {
	if s == nil || item == nil {
		return
	}
	outcome := collabWakeUnstartedText(cause)
	key := desktopQueueKey(tenantID, userID, botID)
	s.mu.Lock()
	item.State = "gave_up"
	item.Outcome = outcome
	item.Secrets = nil
	if s.desktopQueues == nil {
		s.desktopQueues = make(map[string][]*desktopQueueItem)
	}
	s.desktopQueues[key] = append(s.desktopQueues[key], item)
	s.persistDesktopState(tenantID)
	s.mu.Unlock()
	s.noteCollabWakeCouldNotStart(tenantID, userID, dispatchJob{
		kind:    "wake",
		botID:   botID,
		noteIDs: queueNoteIDs(item),
		key:     strings.TrimSpace(item.ClientMessageID),
	}, cause)
}

// expireNodeQueue marks node-parked messages that have waited out the
// ceiling. They stay in the queue as gave_up so a poll can read the outcome.
func (s *Service) expireNodeQueue(tenantID, userID, botID string) {
	if s == nil {
		return
	}
	key := desktopQueueKey(tenantID, userID, botID)
	s.mu.Lock()
	changed := false
	now := s.now()
	var stalled []desktopQueueItem
	for _, item := range s.desktopQueues[key] {
		if item == nil || item.WaitKind != desktopQueueWaitNode {
			continue
		}
		if item.State != "" && item.State != "queued" && item.State != "held" {
			continue
		}
		start := item.EnqueuedAt
		if !item.WaitSince.IsZero() {
			start = item.WaitSince
		}
		if now.Sub(start) < nodeOfflineQueueMax {
			continue
		}
		item.State = "gave_up"
		item.Outcome = nodeOfflineOutcome
		if item.Surface == "" && !hubStartedTurn(item.ClientMessageID) {
			item.Surface = desktopQueueSurfaceNeedsUser
		}
		changed = true
		if id := strings.TrimSpace(item.ClientMessageID); hubStartedTurn(id) {
			stalled = append(stalled, *item)
		}
	}
	if changed {
		s.persistDesktopState(tenantID)
	}
	s.mu.Unlock()
	for _, item := range stalled {
		s.finishHubStartedNodeWait(tenantID, userID, botID, item.ClientMessageID, item.NoteIDs)
	}
}

func (s *Service) expireMemoryQueue(tenantID, userID, botID string) {
	if s == nil {
		return
	}
	key := desktopQueueKey(tenantID, userID, botID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.expireMemoryQueueLocked(key) {
		s.persistDesktopState(tenantID)
	}
}

func (s *Service) expireMemoryQueueLocked(key string) bool {
	now := s.now()
	changed := false
	for _, item := range s.desktopQueues[key] {
		if item == nil || item.WaitKind != desktopQueueWaitMemory {
			continue
		}
		if item.State != "" && item.State != "queued" && item.State != "held" {
			continue
		}
		start := item.EnqueuedAt
		if !item.WaitSince.IsZero() {
			start = item.WaitSince
		}
		if now.Sub(start) < desktopMemoryQueueMax {
			continue
		}
		item.State = "gave_up"
		item.Outcome = desktop.MemoryBusyOutcome
		if item.Surface == desktopQueueSurfaceNeedsUser {
			item.Outcome = desktop.MemoryResumeOutcome
		}
		if item.Surface == "" {
			item.Surface = desktopQueueSurfaceNeedsUser
		}
		changed = true
	}
	return changed
}

// noteQueueBlockedByMemory starts the memory clock for messages that were
// parked for a busy desktop and are now held because memory is over the line.
func (s *Service) noteQueueBlockedByMemory(tenantID, userID, botID string) {
	if s == nil {
		return
	}
	key := desktopQueueKey(tenantID, userID, botID)
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for _, item := range s.desktopQueues[key] {
		if s.markMemoryWaitLocked(item) {
			changed = true
		}
	}
	if changed {
		s.persistDesktopState(tenantID)
	}
}

func (s *Service) markItemMemoryWait(item *desktopQueueItem) {
	if s == nil || item == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.markMemoryWaitLocked(item) {
		// The caller persists with the queue write that puts the item back.
	}
}

func (s *Service) markMemoryWaitLocked(item *desktopQueueItem) bool {
	if item == nil || item.WaitKind == desktopQueueWaitMemory {
		return false
	}
	if item.State != "" && item.State != "queued" && item.State != "held" {
		return false
	}
	item.WaitKind = desktopQueueWaitMemory
	item.WaitSince = s.now()
	return true
}

// memoryGiveUpDeliveriesLocked lists queued intent outcomes that must remain
// retrievable after the original relay is gone: memory wait give-ups, expired
// interactive instructions, and automatic resumes explicitly marked for the
// person. The caller holds s.mu. The run id is the client message id so an
// ack can retire the same row.
func (s *Service) memoryGiveUpDeliveriesLocked(tenantID, userID string) []DesktopTaskDelivery {
	var out []DesktopTaskDelivery
	for key, items := range s.desktopQueues {
		parts := strings.Split(key, "\x00")
		if len(parts) != 3 || parts[0] != strings.TrimSpace(tenantID) || parts[1] != strings.TrimSpace(userID) {
			continue
		}
		for _, item := range items {
			if item == nil || item.Delivered || item.State != "gave_up" || item.Surface != desktopQueueSurfaceNeedsUser {
				continue
			}
			out = append(out, DesktopTaskDelivery{
				BotID:           parts[2],
				RunID:           item.ClientMessageID,
				Task:            item.Content,
				Status:          "failed",
				ClientMessageID: item.ClientMessageID,
				Session:         item.ContinueSession,
				Continuation:    item.Continuation,
				Reply: Reply{
					Text:        item.Outcome,
					SendToUser:  item.Outcome,
					TaskOutcome: "awaiting_user",
				},
			})
		}
	}
	return out
}

func (s *Service) ackMemoryGiveUpLocked(tenantID, userID, botID, runID string) bool {
	key := desktopQueueKey(tenantID, userID, botID)
	for _, item := range s.desktopQueues[key] {
		if item == nil || item.ClientMessageID != runID || item.State != "gave_up" {
			continue
		}
		item.Delivered = true
		return true
	}
	return false
}

func desktopStartingKey(tenantID, userID, botID, clientMessageID string) string {
	return desktopQueueKey(tenantID, userID, botID) + "" + strings.TrimSpace(clientMessageID)
}

func (s *Service) popDesktopQueue(tenantID, userID, botID string) *desktopQueueItem {
	key := desktopQueueKey(tenantID, userID, botID)
	keyboard := s.personHasBotKeyboard(tenantID, userID, botID)
	s.mu.Lock()
	defer s.mu.Unlock()
	expiredChanged := s.dropExpiredQueueLocked(key)
	items := s.desktopQueues[key]
	var item *desktopQueueItem
	passed := 0
	for len(items) > 0 {
		if passed > len(items) {
			break
		}
		head := items[0]
		items = items[1:]
		if head == nil || head.State == "running" || head.State == "done" {
			continue
		}
		if head.State == "gave_up" || head.State == "starting" {
			items = append(items, head)
			passed++
			continue
		}
		if runID, _ := s.queueAdmitLocked(tenantID, userID, botID, head.ClientMessageID); runID != "" {
			head.State = "running"
			head.RunID = runID
			items = append(items, head)
			continue
		}
		if (head.Held || head.State == "held") && keyboard {
			items = append([]*desktopQueueItem{head}, items...)
			s.desktopQueues[key] = items
			return nil
		}
		// Keep the intent in the durable queue while admission is in flight.
		// Removing it here used to make a Hub crash in the small pop→POST
		// window erase the user's message before MaClawSrv had any run for it.
		head.State = "starting"
		items = append([]*desktopQueueItem{head}, items...)
		item = head
		break
	}
	if s.desktopQueues == nil {
		return item
	}
	s.desktopQueues[key] = items
	if item != nil {
		// Visible before this lock drops. Otherwise a continuation join can
		// observe the item gone and the run not started, and post a second one.
		if s.desktopStarting == nil {
			s.desktopStarting = map[string]*desktopQueueItem{}
		}
		item.queueEpoch = s.desktopQueueEpoch[desktopQueueKey(tenantID, userID, botID)]
		s.desktopStarting[desktopStartingKey(tenantID, userID, botID, item.ClientMessageID)] = item
		s.persistDesktopState(tenantID)
	} else if expiredChanged {
		s.persistDesktopState(tenantID)
	}
	return item
}

func (s *Service) pushFrontDesktopQueue(tenantID, userID, botID string, item *desktopQueueItem) {
	if s == nil || item == nil {
		return
	}
	key := desktopQueueKey(tenantID, userID, botID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.queueItemCurrent(key, item) {
		return
	}
	if item.Held {
		item.State = "held"
	} else {
		item.State = "queued"
	}
	if s.desktopQueues == nil {
		s.desktopQueues = map[string][]*desktopQueueItem{}
	}
	for _, existing := range s.desktopQueues[key] {
		if existing == item {
			s.persistDesktopState(tenantID)
			return
		}
	}
	s.desktopQueues[key] = append([]*desktopQueueItem{item}, s.desktopQueues[key]...)
	s.persistDesktopState(tenantID)
}

// queueItemCurrent reports whether this popped item still belongs to the
// bot. Callers hold s.mu. A removal advances the epoch; the item keeps
// the value it had when it was popped.
func (s *Service) queueItemCurrent(key string, item *desktopQueueItem) bool {
	if s == nil || item == nil {
		return false
	}
	return item.queueEpoch == s.desktopQueueEpoch[key]
}

func (s *Service) parkOfflineNodeMessage(ctx context.Context, admit bool, tenantID, userID, botID, nodeID, clientMessageID, content, phase, continueSession string, continuation bool) (BotAdmission, bool) {
	// A delegate, a teammate wake, or a group-room reply uses an
	// xdel-/xwake-/xroom- key. Those turns wait on the same node queue as a
	// person's message; the dispatch claim stays until the queue actually
	// starts the run.
	if !admit || strings.TrimSpace(nodeID) == "" || desktopReplay(ctx) || desktopQueueSuppressed(ctx) {
		return BotAdmission{}, false
	}
	pos, err := s.enqueueDesktopMessage(tenantID, userID, botID, desktopQueueItem{
		ClientMessageID: clientMessageID,
		Content:         content,
		Lang:            desktopLangOf(ctx),
		Phase:           phase,
		ContinueSession: continueSession,
		Kind:            "new",
		CommitmentID:    desktopCommitmentIDFrom(ctx),
		Instruction:     content,
		Ack:             nodeOfflineAck,
		WaitKind:        desktopQueueWaitNode,
		WaitSince:       s.now(),
		Secrets:         desktopSecretBag(ctx),
		NoteIDs:         dispatchNotes(ctx),
		Continuation:    continuation,
	})
	if err != nil {
		return BotAdmission{}, false
	}
	return BotAdmission{
		Accepted: true, Queued: true, Position: pos, Ack: nodeOfflineAck,
		Kind: "new", ClientMessageID: clientMessageID,
	}, true
}

// nodeOfflineAdmission parks a message when the node dropped during admit.
// parked is true only when the message is now in the queue.
// A recognized drop that is not parked — a replay, a synchronous send, or a
// turn the queue will not take — returns ErrNodeOffline so the person sees
// the same sentence.
func (s *Service) nodeOfflineAdmission(ctx context.Context, admit bool, tenantID, userID, botID, nodeID, clientMessageID, content, phase, continueSession string, continuation bool, err error) (BotAdmission, error, bool) {
	if err == nil || strings.TrimSpace(nodeID) == "" || (!nodeLinkOffline(err) && !nodeLinkUnready(err)) {
		return BotAdmission{}, nil, false
	}
	if !desktopReplay(ctx) {
		if parked, ok := s.parkOfflineNodeMessage(ctx, admit, tenantID, userID, botID, nodeID, clientMessageID, content, phase, continueSession, continuation); ok {
			return parked, nil, true
		}
	}
	// A real tunnel drop that could not be parked (sync send, replay, or a
	// queue that will not take it) reads as the offline sentence. An unready
	// node keeps its own error — "no srv on this node" / "admin secret missing"
	// — so the surface tells the owner to link or configure the node, not that
	// it merely dropped.
	if nodeLinkOffline(err) {
		return BotAdmission{}, ErrNodeOffline, false
	}
	return BotAdmission{}, err, false
}

// failAdmit ends a desktop send that stopped before the message was posted.
// A parked tunnel drop returns the queue ack. Any other tunnel drop gives
// the keyboard back and returns ErrNodeOffline. A replay keeps the same
// queue item and does not touch the keyboard.
func (s *Service) failAdmit(ctx context.Context, admit bool, tenantID, userID, botID, nodeID, clientMessageID, content, phase, continueSession, desktopUser, instanceID string, opened bool, continuation bool, cause error) (BotAdmission, error, bool) {
	if cause == nil {
		return BotAdmission{}, nil, false
	}
	admission, offlineErr, parked := s.nodeOfflineAdmission(ctx, admit, tenantID, userID, botID, nodeID, clientMessageID, content, phase, continueSession, continuation, cause)
	if parked {
		return admission, nil, true
	}
	if offlineErr != nil && desktopReplay(ctx) {
		return BotAdmission{}, offlineErr, true
	}
	s.restoreDesktopKeyboard(tenantID, desktopUser, botID, clientMessageID)
	s.finishDesktopOpen(tenantID, desktopUser, instanceID, opened, true)
	if offlineErr != nil {
		return BotAdmission{}, offlineErr, true
	}
	return BotAdmission{}, cause, true
}

// releaseDesktopStarting drops the in-flight marker for this popped item.
// A removal clears the marker and a later pop of the same id stores a
// different item there. Deleting by key alone would drop that new item.
func (s *Service) releaseDesktopStarting(startKey string, item *desktopQueueItem) {
	if s == nil || item == nil {
		return
	}
	s.mu.Lock()
	if s.desktopStarting[startKey] == item {
		delete(s.desktopStarting, startKey)
	}
	s.mu.Unlock()
}

func (s *Service) dispatchQueuedItem(tenantID, userID, botID string, item *desktopQueueItem) error {
	if item == nil {
		return nil
	}
	startKey := desktopStartingKey(tenantID, userID, botID, item.ClientMessageID)
	s.mu.Lock()
	if !s.queueItemCurrent(desktopQueueKey(tenantID, userID, botID), item) {
		s.mu.Unlock()
		return nil
	}
	if s.desktopStarting == nil {
		s.desktopStarting = map[string]*desktopQueueItem{}
	}
	s.desktopStarting[startKey] = item
	s.mu.Unlock()
	defer s.releaseDesktopStarting(startKey, item)
	kind := strings.TrimSpace(item.Kind)
	if kind == "" {
		kind = "new"
	}
	ctx := contextReplayDesktop(context.Background())
	switch kind {
	case "supplement", "change":
		// Match the live steer path: try Supplement whenever a run id is
		// named. Gate-keeping on runStillLive (local admit ledger only) used
		// to skip live-but-unadmitted runs (timer / Hub-restart survivors) and
		// fall through to kind=new — spawning a parallel task beside the one
		// still running. Transient supplement failures must also retry, not
		// open a second job.
		if item.RunID != "" {
			text := firstNonEmptyString(item.Instruction, item.Content)
			receipt, err := s.SupplementDesktopRun(ctx, tenantID, userID, botID, item.RunID, text)
			if supplementDelivered(receipt, err) {
				s.finishQueued(tenantID, userID, botID, item, "done", item.RunID)
				return nil
			} else if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		if item.CommitmentID != "" {
			if _, answerErr := s.answerWaitingDesktopCommitment(ctx, tenantID, userID, botID, item.CommitmentID, item.Content, item.ClientMessageID); answerErr != nil {
				return answerErr
			}
			// Whether answered==true (waiting on user_input) or false (intake
			// already appended durably to a timer/external commitment), settle
			// without spawning a duplicate new task.
			s.finishQueued(tenantID, userID, botID, item, "done", item.RunID)
			return nil
		}
		kind = "new"
	case "stop":
		if item.CommitmentID != "" {
			// Same as live stop-via-commitment: clear Hub's local pause and
			// record the stop reason for the active run before/after cancel.
			runID := strings.TrimSpace(item.RunID)
			if runID == "" {
				if proj, perr := s.desktopCommitmentProjection(ctx, tenantID, userID, botID, item.CommitmentID); perr == nil {
					runID = strings.TrimSpace(proj.ActiveRunID)
				}
			}
			if err := s.CancelDesktopCommitment(ctx, tenantID, userID, botID, item.CommitmentID); err != nil {
				return err
			}
			s.clearStoppedDesktopRun(tenantID, userID, botID, runID)
			// Match live stop: end takeover so the supervisor does not resume
			// the just-stopped work when the keyboard idle timer fires.
			s.releaseStoppedDesktop(ctx, desktopSteerRequest{TenantID: tenantID, UserID: userID, BotID: botID})
			s.finishQueued(tenantID, userID, botID, item, "done", item.RunID)
			return nil
		}
		if item.RunID != "" {
			err := s.CancelDesktopRunWithReason(ctx, tenantID, userID, botID, item.RunID, DesktopRunStopReason)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		s.releaseStoppedDesktop(ctx, desktopSteerRequest{TenantID: tenantID, UserID: userID, BotID: botID})
		// Never turn a queued stop into a new task when the target run already ended.
		s.finishQueued(tenantID, userID, botID, item, "done", item.RunID)
		return nil
	case "pause":
		if item.CommitmentID != "" {
			if err := s.PauseDesktopCommitment(ctx, tenantID, userID, botID, item.CommitmentID); err != nil {
				return err
			}
			s.finishQueued(tenantID, userID, botID, item, "done", item.RunID)
			return nil
		}
		if item.RunID != "" {
			_, err := s.PauseDesktopRun(ctx, tenantID, userID, botID, item.RunID, "", 0)
			if err != nil && !errors.Is(err, ErrPauseUnsupported) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrRunNotRunning) {
				return err
			}
		}
		// Never turn a queued pause into a new task when the target run already ended.
		s.finishQueued(tenantID, userID, botID, item, "done", item.RunID)
		return nil
	case "continue":
		extra := strings.TrimSpace(item.Instruction)
		if item.CommitmentID != "" {
			projection, err := s.desktopCommitmentProjection(ctx, tenantID, userID, botID, item.CommitmentID)
			if err != nil {
				return err
			}
			if projection.Status == "waiting" && (projection.WaitReason == "user_input" || projection.WaitReason == "manual_review") {
				answer := firstNonEmptyString(strings.TrimSpace(item.Answer), item.Content)
				if err := s.AnswerDesktopCommitment(ctx, tenantID, userID, botID, item.CommitmentID, answer, item.ClientMessageID); err != nil {
					return err
				}
			} else if projection.Status == "waiting" && projection.WaitReason == "recheck" {
				if err := s.ResumeDesktopCommitment(ctx, tenantID, userID, botID, item.CommitmentID); err != nil {
					return err
				}
			} else if projection.Status == "waiting" && projection.WaitReason == "user_pause" {
				if extra != "" && item.RunID != "" {
					if _, err := s.SupplementDesktopRun(ctx, tenantID, userID, botID, item.RunID, extra); err != nil && !errors.Is(err, ErrNotFound) {
						return err
					}
				}
				if err := s.ResumeDesktopCommitment(ctx, tenantID, userID, botID, item.CommitmentID); err != nil {
					return err
				}
				if item.RunID != "" {
					s.runPauses.Delete(runPauseKey(tenantID, userID, botID, item.RunID))
				}
			} else if projection.Status != "waiting" && item.RunID != "" {
				if extra != "" {
					if _, err := s.SupplementDesktopRun(ctx, tenantID, userID, botID, item.RunID, extra); err != nil && !errors.Is(err, ErrNotFound) {
						return err
					}
				}
				if s.desktopRunPaused(tenantID, userID, botID, item.RunID, s.now()) {
					if _, err := s.ResumeDesktopRun(ctx, tenantID, userID, botID, item.RunID); err != nil {
						return err
					}
				}
			}
			// Timer/external waits are already continuing under their wakeups.
			s.finishQueued(tenantID, userID, botID, item, "done", item.RunID)
			return nil
		}
		if item.RunID != "" {
			// Same as live continue: deliver extra instruction even when the
			// run is not in the local admit ledger (SupplementDesktopRun
			// verifies ownership with MaClawSrv). Do not require runStillLive.
			if extra != "" {
				if _, err := s.SupplementDesktopRun(ctx, tenantID, userID, botID, item.RunID, extra); err != nil && !errors.Is(err, ErrNotFound) {
					return err
				} else if err == nil {
					if s.desktopRunPaused(tenantID, userID, botID, item.RunID, s.now()) {
						if _, rerr := s.ResumeDesktopRun(ctx, tenantID, userID, botID, item.RunID); rerr != nil {
							return rerr
						}
					}
					s.finishQueued(tenantID, userID, botID, item, "done", item.RunID)
					return nil
				}
			} else if s.runStillLive(tenantID, userID, botID, item.RunID) || s.desktopRunPaused(tenantID, userID, botID, item.RunID, s.now()) {
				if s.desktopRunPaused(tenantID, userID, botID, item.RunID, s.now()) {
					if _, err := s.ResumeDesktopRun(ctx, tenantID, userID, botID, item.RunID); err != nil {
						return err
					}
				} else {
					_, _ = s.ResumeDesktopRun(ctx, tenantID, userID, botID, item.RunID)
				}
				s.finishQueued(tenantID, userID, botID, item, "done", item.RunID)
				return nil
			}
		}
		if extra == "" {
			// A bare "continue" whose target run already finished must not start
			// a bogus new task named "继续" / "continue".
			s.finishQueued(tenantID, userID, botID, item, "done", "")
			return nil
		}
		kind = "new"
	case "reply", "ask", "status", "schedule", "discuss":
		// An ask naming the same commitment is the same situation as a
		// reply: the person wrote while the commitment was waiting for
		// them, and the live path records those words against it. The
		// replay keeps the same rule, so a parked message cannot wait for
		// an answer that already arrived.
		if (kind == "reply" || kind == "ask") && item.CommitmentID != "" {
			if _, answerErr := s.answerWaitingDesktopCommitment(ctx, tenantID, userID, botID, item.CommitmentID, item.Content, item.ClientMessageID); answerErr != nil {
				return answerErr
			}
		}
		s.finishQueued(tenantID, userID, botID, item, "done", "")
		return nil
	}
	text := firstNonEmptyString(item.Instruction, item.Content)
	// Queue replay skips steerDesktopMessage (which is where the live path
	// parks behind a held keyboard). Without this gate a "new" item would
	// start a parallel run on the same display the person still holds.
	if (kind == "" || kind == "new") && s.personHasBotKeyboard(tenantID, userID, botID) {
		heldAck := desktopHeldReply(item.Lang, item.Content)
		if strings.TrimSpace(item.Ack) != "" {
			heldAck = heldAck + "\n" + strings.TrimSpace(item.Ack)
		}
		s.reparkQueuedAdmission(tenantID, userID, botID, item, BotAdmission{
			Accepted: true, Queued: true, Held: true, Ack: heldAck, Kind: "new",
			Instruction: text,
		})
		return nil
	}
	// The values were taken out of the text before it was queued. Put them
	// back on the replay only, and drop them only once admission succeeds so
	// a transient retry via pushFrontDesktopQueue never loses the secrets.
	ctx = withDesktopSecretBag(ctx, item.Secrets)
	if item.Continuation {
		ctx = WithDesktopContinuation(ctx)
	}
	ctx = withDesktopCommitmentID(ctx, item.CommitmentID)
	admission, err := s.AdmitDesktopMessageAct(ctx, tenantID, userID, botID, text, item.Phase, item.ClientMessageID, item.ContinueSession, "")
	if err != nil {
		return err
	}
	if admission.Queued {
		// Still parked (desktop busy). Keep secrets for the next drain —
		// clearing them here and marking "running" made the poll think work
		// started while the values were gone for the real start.
		s.reparkQueuedAdmission(tenantID, userID, botID, item, admission)
		return nil
	}
	item.Secrets = nil
	s.noteDesktopContinueRunning(tenantID, userID, botID, item.ClientMessageID)
	s.finishQueued(tenantID, userID, botID, item, "running", admission.RunID)
	if strings.HasPrefix(item.ClientMessageID, "xdel-") {
		noteID := strings.TrimPrefix(item.ClientMessageID, "xdel-")
		s.markDelegateRun(tenantID, userID, botID, noteID, firstNonEmptyString(admission.RunID, item.ClientMessageID))
	}
	if hubWakeKey(item.ClientMessageID) {
		// A node wait refunded its teammate-wake slot while it sat in the
		// queue. Count it now, when the turn starts. A group-room reply
		// never took a slot. A busy-desktop teammate wake already took its
		// slot at pick time.
		clientID := strings.TrimSpace(item.ClientMessageID)
		if strings.HasPrefix(clientID, "xwake-") && item.WaitKind == desktopQueueWaitNode {
			s.takeWake(tenantID, userID, botID)
		}
		runID := strings.TrimSpace(admission.RunID)
		if runID != "" {
			s.markWakeRun(tenantID, userID, queueNoteIDs(item), runID)
		}
		if strings.HasPrefix(clientID, "xcollab-") && admission.Settled {
			if runID == "" {
				runID = clientID
				s.markWakeRun(tenantID, userID, queueNoteIDs(item), runID)
			}
			s.reportCollabWakeRunEnd(tenantID, userID, botID, runID, "succeeded", admission.Reply, nil)
		}
	}
	return nil
}

// finishHubStartedNodeWait closes a delegate or a mailbox wake that waited
// out the tunnel. The delegate is reported once, so the main bot hears it.
// Every note in a wake loses its claim, so the tunnel coming back can start
// that wake again.
func (s *Service) finishHubStartedNodeWait(tenantID, userID, botID, clientID string, noteIDs []string) {
	ids := noteIDs
	if len(ids) == 0 {
		ids = queueNoteIDs(&desktopQueueItem{ClientMessageID: clientID})
	}
	switch {
	case strings.HasPrefix(clientID, "xdel-"):
		noteID := ""
		if len(ids) > 0 {
			noteID = ids[0]
		}
		runID := s.markDelegateRun(tenantID, userID, botID, noteID, clientID)
		s.reportDelegateRunEnd(tenantID, userID, botID, runID, "failed", Reply{Text: nodeOfflineOutcome}, ErrNodeOffline)
	case hubWakeKey(clientID):
		s.undoDispatchMark(tenantID, userID, dispatchJob{kind: "wake", noteIDs: ids})
	}
}

type dispatchNotesKey struct{}

func withDispatchNotes(ctx context.Context, ids []string) context.Context {
	if ctx == nil || len(ids) == 0 {
		return ctx
	}
	return context.WithValue(ctx, dispatchNotesKey{}, append([]string(nil), ids...))
}

func dispatchNotes(ctx context.Context) []string {
	if ctx == nil {
		return nil
	}
	ids, _ := ctx.Value(dispatchNotesKey{}).([]string)
	if len(ids) == 0 {
		return nil
	}
	return append([]string(nil), ids...)
}

func queueNoteIDs(item *desktopQueueItem) []string {
	if item == nil {
		return nil
	}
	if len(item.NoteIDs) > 0 {
		return append([]string(nil), item.NoteIDs...)
	}
	id := strings.TrimSpace(item.ClientMessageID)
	for _, prefix := range []string{"xdel-", "xwake-", "xroom-", "xcollab-"} {
		if strings.HasPrefix(id, prefix) {
			return []string{strings.TrimPrefix(id, prefix)}
		}
	}
	return nil
}

func (s *Service) finishQueued(tenantID, userID, botID string, item *desktopQueueItem, state, runID string) {
	if item == nil {
		return
	}
	key := desktopQueueKey(tenantID, userID, botID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.queueItemCurrent(key, item) {
		return
	}
	item.State = state
	if runID != "" {
		item.RunID = runID
	}
	item.Held = false
	if s.desktopQueues == nil {
		s.desktopQueues = map[string][]*desktopQueueItem{}
	}
	found := false
	for _, existing := range s.desktopQueues[key] {
		if existing == item {
			found = true
			break
		}
	}
	// Keep a short record so a poll after the pop still sees running or done.
	if !found {
		s.desktopQueues[key] = append(s.desktopQueues[key], item)
	}
	s.persistDesktopState(tenantID)
}

// reparkQueuedAdmission puts a popped item back into queued/held after Admit
// said the desktop is still unavailable. Secrets stay on the item; State is
// not "running", so a poll does not treat the turn as started.
func (s *Service) reparkQueuedAdmission(tenantID, userID, botID string, item *desktopQueueItem, admission BotAdmission) {
	if s == nil || item == nil {
		return
	}
	key := desktopQueueKey(tenantID, userID, botID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.queueItemCurrent(key, item) {
		return
	}
	if admission.Held || item.Held {
		item.Held = true
		item.State = "held"
	} else {
		item.Held = false
		item.State = "queued"
	}
	if ack := strings.TrimSpace(admission.Ack); ack != "" {
		item.Ack = ack
	}
	if order := strings.TrimSpace(admission.Instruction); order != "" {
		item.Instruction = order
	}
	if s.desktopQueues == nil {
		s.desktopQueues = map[string][]*desktopQueueItem{}
	}
	found := false
	for _, existing := range s.desktopQueues[key] {
		if existing == item {
			found = true
			break
		}
	}
	if !found {
		s.desktopQueues[key] = append([]*desktopQueueItem{item}, s.desktopQueues[key]...)
	}
	s.persistDesktopState(tenantID)
}

// foldItemIntoContinuation rewrites a parked new-task message into a
// supplement of the continuation run already answering this bot's handoff.
// The press that freed the keyboard starts exactly one execution; whatever
// the person typed while they still had the keyboard is input to that same
// piece of work, not independent tasks of its own. Two runs of one bot share
// the browser, the cart and the login, so two parallel executions of one
// intent double the shopping and the payment prompts (the 11-28 incident).
// Continuations and control kinds keep their own dispatch, and with no live
// continuation the item starts on its own exactly as before.
func (s *Service) foldItemIntoContinuation(tenantID, userID, botID string, item *desktopQueueItem) {
	if s == nil || item == nil {
		return
	}
	if kind := strings.TrimSpace(item.Kind); kind != "" && kind != "new" {
		return
	}
	if item.Continuation {
		return
	}
	runID := s.liveContinuationRunID(tenantID, userID, botID, item.ClientMessageID)
	if runID == "" {
		return
	}
	item.Kind = "supplement"
	item.RunID = runID
}

// liveContinuationRunID is the run of this bot's in-flight handoff
// continuation, or empty when there is none. The continuation's own queued
// replay is excluded so it never supplements itself.
func (s *Service) liveContinuationRunID(tenantID, userID, botID, excludeClientMessageID string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	mark, ok := s.desktopContinues[desktopContinueBotKey(tenantID, userID, botID)]
	if !ok || mark.key == "" || mark.key == strings.TrimSpace(excludeClientMessageID) {
		return ""
	}
	state, found := s.desktopContinueStateLocked(tenantID, userID, botID, mark.key)
	if !found || state == nil {
		return ""
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.done {
		return ""
	}
	return strings.TrimSpace(state.runID)
}

func (s *Service) runStillLive(tenantID, userID, botID, runID string) bool {
	runID = strings.TrimSpace(runID)
	if s == nil || runID == "" {
		return false
	}
	s.mu.Lock()
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	s.mu.Unlock()
	if state == nil {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return !state.done && strings.TrimSpace(state.runID) != ""
}

// desktopKeyboardHandoffMax is how long a login/verification/payment
// handoff may hold the keyboard before it is read as abandoned. A handoff is
// a quick human step; one left waiting longer than this blocks every later
// independent task behind a prompt nobody is answering — the deadlock of a
// paused run outliving the page it referred to. The value is a var so tests
// can shrink it.
var desktopKeyboardHandoffMax = 20 * time.Minute

func (s *Service) personHasBotKeyboard(tenantID, userID, botID string) bool {
	if s == nil {
		return false
	}
	// A bot with no computer does not keep the keyboard. A pin left from
	// before that rule is dropped here, so the owner's desktop is not stuck.
	if s.botSkipsDesktop(tenantID, botID) {
		if rec, err := s.load(context.Background(), tenantID); err == nil {
			if i := indexOf(rec.Bots, botID); i >= 0 {
				s.dropDesktopHoldOwnedBy(tenantID, desktopUserForBot(userID, rec.Bots[i]), botID)
			}
		}
		return false
	}
	dUser := strings.TrimSpace(userID)
	botID = strings.TrimSpace(botID)
	if rec, err := s.load(context.Background(), tenantID); err == nil {
		if i := indexOf(rec.Bots, botID); i >= 0 {
			dUser = desktopUserForBot(userID, rec.Bots[i])
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	key := desktopViewKey(tenantID, dUser)
	if !(s.desktopAwaiting[key] && s.desktopHeld[key] == botID) {
		return false
	}
	// A hold without a timestamp predates the abandonment clock; one with an
	// expired timestamp is a handoff the person walked away from. Either way
	// the next independent task is the person's real intent — the stale pin
	// is voided here so a dead pause cannot hold new work hostage forever.
	since, timed := s.desktopAwaitingSince[key]
	stale := !timed || since.IsZero() || s.now().Sub(since) >= desktopKeyboardHandoffMax
	if !stale {
		return true
	}
	delete(s.desktopHeld, key)
	delete(s.desktopAwaiting, key)
	delete(s.desktopAwaitingSince, key)
	delete(s.desktopKeyboardTaken, key)
	delete(s.desktopHoldTurn, key)
	delete(s.desktopKeyboardTurn, key)
	s.persistDesktopState(tenantID)
	return false
}

type desktopNoQueueKey struct{}

func contextWithoutDesktopQueue(ctx context.Context) context.Context {
	return context.WithValue(ctx, desktopNoQueueKey{}, true)
}

func desktopQueueSuppressed(ctx context.Context) bool {
	return ctx != nil && ctx.Value(desktopNoQueueKey{}) != nil
}

type desktopReplayKey struct{}

// contextReplayDesktop admits a message Hub already decided, without asking
// again and without parking it a second time.
func contextReplayDesktop(ctx context.Context) context.Context {
	return context.WithValue(contextWithoutDesktopQueue(ctx), desktopReplayKey{}, true)
}

func desktopReplay(ctx context.Context) bool {
	return ctx != nil && ctx.Value(desktopReplayKey{}) != nil
}
